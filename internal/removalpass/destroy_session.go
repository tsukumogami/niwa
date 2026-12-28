package removalpass

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ClaudeSessionRow is the subset of one `claude agents --json --all` row that
// destroy reads. ID is the short id Claude Code's verbs (rm, stop, attach)
// take; SessionID is the full id a session mapping records.
//
// PID and Status are present only while the session's process is alive, so
// either one set means the session is running. State is not consulted: Claude
// Code reports "done" for a session that finished its task whether or not its
// process has exited, and a finished session can sit at done/idle with a live
// process.
//
// Cwd is the directory the session runs in. Absent decodes to "", which roots
// the session nowhere.
//
// WaitingFor is the dialog a waiting session stands on, in Claude Code's word,
// and WaitingForUnreadable when the listing holds no word there.
type ClaudeSessionRow struct {
	ID         string `json:"id"`
	SessionID  string `json:"sessionId"`
	Cwd        string `json:"cwd"`
	PID        int    `json:"pid"`
	Status     string `json:"status"`
	WaitingFor string `json:"waitingFor"`
}

// WaitingForUnreadable is a row's WaitingFor when the listing's isn't a string.
const WaitingForUnreadable = "unreadable"

func (r ClaudeSessionRow) Running() bool {
	return r.PID != 0 || r.Status != ""
}

// SessionsRootedAtInstance returns the rows rooted at instancePath other than
// the mapped session. A row is rooted at the instance when its cwd, made
// canonical (workspace.CanonicalPath), equals the canonical instance path or
// lies under it at a path-separator boundary, so a session working in a
// repo or worktree inside the instance counts and "<parent>/inst-2" is not
// under "<parent>/inst". A row with an empty or relative cwd is rooted nowhere.
//
// The mapped session is excluded only by its full session id, never by path
// or short id, so a different session that happens to share a short id or a
// directory is still reported. An empty mappedSessionID excludes nothing.
func SessionsRootedAtInstance(rows []ClaudeSessionRow, instancePath, mappedSessionID string) []ClaudeSessionRow {
	if instancePath == "" {
		return nil
	}
	instance := workspace.CanonicalPath(instancePath)
	var rooted []ClaudeSessionRow
	for _, r := range rows {
		if mappedSessionID != "" && r.SessionID == mappedSessionID {
			continue
		}
		if r.Cwd == "" || !filepath.IsAbs(r.Cwd) {
			continue
		}
		if PathWithin(workspace.CanonicalPath(r.Cwd), instance) {
			rooted = append(rooted, r)
		}
	}
	return rooted
}

// RunningSession is one session Claude Code lists as running that an instance
// is held for. Mapping is the session mapping that names the instance under
// the row's id, with only SessionID set when there is none.
type RunningSession struct {
	Row     ClaudeSessionRow
	Mapping workspace.SessionMapping
}

// candidate is r as the stop niwa stop runs takes it. The agent is the one
// whose listing the row came from: a session running under a new id has no
// mapping of its own to name it.
func (r RunningSession) Candidate(workspaceRoot, instanceDir string) sessionlist.Candidate {
	return sessionlist.Candidate{
		SessionID:     r.Row.SessionID,
		ShortID:       r.Row.ID,
		SessionName:   r.Mapping.SessionName,
		InstanceName:  filepath.Base(instanceDir),
		InstancePath:  instanceDir,
		WorkspaceRoot: workspaceRoot,
		Agent:         string(agent.AgentClaude),
	}
}

// RunningSessionsIn returns the sessions in rows that are running in the
// instance: each of mapped, the mappings that name the instance, whose session
// is running wherever it works, then every other running session rooted at the
// instance. The second part is what finds a session Claude Code resumed under
// a new id, since its mapping still names the first one. Each session id comes
// back once; a row without one always comes back. An instance with no running
// session, or one whose session has stopped, gives none.
func RunningSessionsIn(rows []ClaudeSessionRow, instancePath string, mapped []workspace.SessionMapping) []RunningSession {
	byID := make(map[string]ClaudeSessionRow, len(rows))
	for _, row := range rows {
		if row.SessionID != "" {
			byID[row.SessionID] = row
		}
	}
	var out []RunningSession
	seen := map[string]bool{}
	for _, m := range mapped {
		if row, listed := byID[m.SessionID]; listed && row.Running() && !seen[m.SessionID] {
			seen[m.SessionID] = true
			out = append(out, RunningSession{Row: row, Mapping: m})
		}
	}
	for _, row := range SessionsRootedAtInstance(rows, instancePath, "") {
		if row.Running() && !seen[row.SessionID] {
			seen[row.SessionID] = row.SessionID != ""
			out = append(out, RunningSession{Row: row, Mapping: workspace.SessionMapping{SessionID: row.SessionID}})
		}
	}
	return out
}

// Seams over the two claude invocations, so tests never reach a real Claude
// Code install. Production wires them to the real binary.
var (
	ListClaudeSessionsFunc  = RealListClaudeSessions
	RemoveClaudeSessionFunc = RealRemoveClaudeSession
)

// ClaudeSessionLister lists Claude Code's background sessions.
type ClaudeSessionLister func(context.Context) ([]ClaudeSessionRow, error)

const (
	ClaudeListTimeout   = 30 * time.Second
	ClaudeRemoveTimeout = 60 * time.Second
	// ClaudeVetTimeout bounds one job-directory vet. A caller's earlier
	// deadline, the pass's, bounds it further.
	ClaudeVetTimeout = 10 * time.Second
)

// ClaudeCalls is what the claude calls on the removal paths (the pass,
// destroy and retask) run with: the environment that resolves claude from
// the filtered PATH and gives the checked empty directory each call runs
// from, and the jobs root removal.ResolveJobsRoot gives, which the
// job-directory vet checks.
//
// It travels on the context, so the two claude seams keep their signatures:
// a call whose context carries none lists the old way (resume and the watch
// read the listing outside the removal paths) and removes nothing.
type ClaudeCalls struct {
	Home     string
	JobsRoot string
	// jobsErr is why the jobs root couldn't be resolved; every vet fails
	// with it.
	JobsErr error

	// root is the workspace root newClaudeCalls was given; its environment
	// is made on the first claude call, so a command that makes none
	// creates no scratch directory.
	Root    string
	envOnce sync.Once
	env     *removal.Env
	// owned is set when close should remove env's scratch directory.
	Owned bool
}

type claudeCallsKey struct{}

// WithClaudeCalls returns ctx carrying cc.
func WithClaudeCalls(ctx context.Context, cc *ClaudeCalls) context.Context {
	return context.WithValue(ctx, claudeCallsKey{}, cc)
}

// ClaudeCallsFrom returns the ClaudeCalls ctx carries, nil when none.
func ClaudeCallsFrom(ctx context.Context) *ClaudeCalls {
	cc, _ := ctx.Value(claudeCallsKey{}).(*ClaudeCalls)
	return cc
}

type removalSessionKey struct{}

// removalSession is the session a removal is for: the id niwa recorded for it,
// which its job directory and job record keep, and the id Claude Code lists it
// under. They differ only for a session Claude Code continued under a new id.
type removalSession struct{ recorded, running string }

// WithRemovalSession returns ctx naming sessionID, the full session id of
// the session the caller chose to pass to claude rm under its short id.
// RealRemoveClaudeSession refuses a call whose context names none, and one
// whose fresh listing holds the short id under another full id.
func WithRemovalSession(ctx context.Context, sessionID string) context.Context {
	return WithContinuedRemovalSession(ctx, sessionID, sessionID)
}

// WithContinuedRemovalSession is WithRemovalSession for a session Claude Code
// may list under another id than the recorded one: running, which the caller
// has tied to recorded (ResumedRunningID). The fresh listing has to hold the
// short id under running. The job directory is looked up under recorded, and
// JobDirFinisher keeps it while either id is listed.
func WithContinuedRemovalSession(ctx context.Context, recorded, running string) context.Context {
	return context.WithValue(ctx, removalSessionKey{}, removalSession{recorded: recorded, running: running})
}

// RemovalSessionFrom returns the full session id ctx names, the recorded one,
// empty when none.
func RemovalSessionFrom(ctx context.Context) string {
	s, _ := ctx.Value(removalSessionKey{}).(removalSession)
	return s.recorded
}

// runningSessionFrom returns the id Claude Code lists the session recorded as
// sessionID under: the running id ctx names for it, else sessionID itself.
func runningSessionFrom(ctx context.Context, sessionID string) string {
	if s, _ := ctx.Value(removalSessionKey{}).(removalSession); s.recorded == sessionID && s.running != "" {
		return s.running
	}
	return sessionID
}

// NewClaudeEnvFunc resolves the claude environment for destroy and retask.
// A variable so a test can point it at a fake claude.
var NewClaudeEnvFunc = func(root, home, pathEnv string) *removal.Env {
	return removal.NewClaudeEnv(root, home, pathEnv)
}

// passClaudeCalls is the pass's ClaudeCalls: its environment and its jobs
// root, both already resolved for the pass, which closes the environment
// itself. root is the workspace root.
func passClaudeCalls(env *removal.Env, root, jobsRoot string) *ClaudeCalls {
	cc := &ClaudeCalls{env: env, Home: enginebase.HomeDir(), Root: root, JobsRoot: jobsRoot}
	cc.envOnce.Do(func() {})
	return cc
}

// environment returns the environment claude calls run with, making it on
// the first call.
func (cc *ClaudeCalls) environment() *removal.Env {
	cc.envOnce.Do(func() {
		cc.env = NewClaudeEnvFunc(cc.Root, cc.Home, os.Getenv("PATH"))
	})
	return cc.env
}

// command builds one claude call through the environment.
func (cc *ClaudeCalls) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	return cc.environment().ClaudeCommand(ctx, args...)
}

// close removes the scratch directory newClaudeCalls made, when a claude
// call made one.
func (cc *ClaudeCalls) Close() {
	if cc == nil || !cc.Owned {
		return
	}
	cc.envOnce.Do(func() {})
	cc.env.Close()
}

// vet runs the job-directory vet on the job directory of the session with
// full id sessionID, which claude rm is given as rmID, under its own
// 10-second context, cut shorter by ctx's deadline. It ends with a look for a
// process that uses the directory, which has the listing's own time limit and
// which no flag waives. A directory whose only fault is entries niwa cleanup
// can clear gets the look too, since those may be the process's own.
func (cc *ClaudeCalls) Vet(ctx context.Context, sessionID, rmID string) error {
	if cc.JobsErr != nil {
		return cc.JobsErr
	}
	vetCtx, cancel := context.WithTimeout(ctx, ClaudeVetTimeout)
	defer cancel()
	err := removal.VetJobDir(vetCtx, cc.JobsRoot, cc.Home, sessionID, rmID)
	if err != nil && !removal.VetClearable(err) {
		return err
	}
	if used := cc.vetProcesses(ctx, sessionID); used != nil {
		return used
	}
	return err
}

// RealListClaudeSessions reads every background session Claude Code knows
// about, finished ones included. With ClaudeCalls on ctx, claude runs by
// its absolute path from the filtered PATH, from the checked empty
// directory; without, as found on PATH from niwa's own directory.
func RealListClaudeSessions(ctx context.Context) ([]ClaudeSessionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, ClaudeListTimeout)
	defer cancel()
	var cmd *exec.Cmd
	if cc := ClaudeCallsFrom(ctx); cc != nil {
		c, err := cc.command(ctx, "agents", "--json", "--all")
		if err != nil {
			return nil, fmt.Errorf("listing Claude Code's sessions: %w", err)
		}
		cmd = c
	} else {
		bin, err := exec.LookPath("claude")
		if err != nil {
			return nil, errors.New("claude binary not found in PATH")
		}
		cmd = exec.CommandContext(ctx, bin, "agents", "--json", "--all")
	}
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("listing Claude Code's sessions timed out after %s", ClaudeListTimeout)
		}
		return nil, fmt.Errorf("listing Claude Code's sessions: %w", err)
	}
	return DecodeClaudeRows(out)
}

// DecodeClaudeRows decodes claude agents --json --all output strictly,
// through runner.DecodeObjects, the reading the session watcher's decoder
// goes through too: one JSON array of objects, no null row, nothing after
// it. Each field niwa reads is matched by its exact key and must be of its
// expected type; absent and null are the zero value. Anything else is an
// error, which no caller reads as an empty listing. Only waitingFor of another
// type isn't one: no removal reads it, so it mustn't stop them. Values are kept as
// given: RealRemoveClaudeSession checks an id before using it.
func DecodeClaudeRows(out []byte) ([]ClaudeSessionRow, error) {
	objs, err := runner.DecodeObjects(out)
	if err != nil {
		return nil, err
	}
	rows := make([]ClaudeSessionRow, 0, len(objs))
	for i, o := range objs {
		var row ClaudeSessionRow
		var ferr error
		for _, f := range []struct {
			name string
			to   *string
		}{{"id", &row.ID}, {"sessionId", &row.SessionID}, {"cwd", &row.Cwd}, {"status", &row.Status}} {
			if *f.to, ferr = o.String(f.name); ferr != nil {
				break
			}
		}
		if ferr == nil {
			row.PID, ferr = o.Int("pid")
		}
		if ferr != nil {
			return nil, fmt.Errorf("reading Claude Code's session listing: row %d: %w", i, ferr)
		}
		if row.WaitingFor, ferr = o.String("waitingFor"); ferr != nil {
			row.WaitingFor = WaitingForUnreadable
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// RealRemoveClaudeSession runs `claude rm <id>` and returns its combined
// output. It is the only place niwa issues claude rm, and it runs only with
// ClaudeCalls on ctx. Right before the call it lists Claude Code's sessions
// again and refuses a session that now reads running, one the listing no
// longer holds or holds more than once under id, one it holds under a full
// session id other than the one ctx names (WithRemovalSession, or the
// running id of WithContinuedRemovalSession), a call
// whose ctx names none, and any listing that can't be read, since an
// earlier listing can be stale by then (destroy's waits on its
// confirmation prompt). It then vets the session's own job directory, the
// look for a process that uses it included, and on a failure makes no call
// and returns the failing path as the reason. claude runs by its absolute
// path from the filtered PATH, from the checked empty directory. It never
// passes --discard-unpushed or --force-remove-worktree: when Claude Code refuses to delete a session's
// worktree, that refusal stands and is reported, rather than niwa
// overriding it. A call that exits non-zero or times out returns an error
// with Claude Code's message, and the caller keeps what it would have
// removed. A call that reports success is checked: it returns a
// *JobDirLeftError when the session's job directory is still there. Every
// caller gets that error, since none may report a plain removal then.
// Cleanup, destroy and the pass go on to remove the directory themselves
// (JobDirFinisher). Watch discard, retask and resume don't. Watch discard
// treats it as a removal that failed, although the agent's entry is gone.
// Retask and resume count the session as removed once Claude Code no longer
// lists it, and name the directory for a person to delete.
func RealRemoveClaudeSession(ctx context.Context, id string) (string, error) {
	cc := ClaudeCallsFrom(ctx)
	if cc == nil {
		return "", errors.New("no checked directory to run Claude Code's removal from")
	}
	if !watch.IsSafeHandle(id) {
		return "", fmt.Errorf("claude reported an unusable id %q", id)
	}
	if cc.JobsErr != nil {
		return "", cc.JobsErr
	}
	if _, err := StoppedSessionRow(ctx, id); err != nil {
		return "", err
	}
	// The job directory is found by the recorded session id, the id the
	// rule's walk uses, whatever id the row has; the vet then checks that the
	// path the short id claude rm takes names that same directory.
	recorded := RemovalSessionFrom(ctx)
	if err := cc.Vet(ctx, recorded, id); err != nil {
		return "", err
	}
	callCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, ClaudeRemoveTimeout)
	defer cancel()
	cmd, err := cc.command(ctx, "rm", id)
	if err != nil {
		return "", err
	}
	printed, err := cmd.CombinedOutput()
	out := childoutput.Scrub(childoutput.Handed(ctx, cmd), string(printed))
	if err != nil {
		msg := FirstLine(out, err)
		if ctx.Err() != nil {
			msg = fmt.Sprintf("timed out after %s", ClaudeRemoveTimeout)
		}
		return out, fmt.Errorf("Claude Code's removal of session %s: %s", id, msg)
	}
	if err := jobDirLeft(callCtx, cc.JobsRoot, ClaudeSessionRow{ID: id, SessionID: recorded}); err != nil {
		// Without Claude Code's output: it says removed, and a caller that
		// prints its first line would leave out the directory err names.
		return "", err
	}
	return out, nil
}

// StoppedSessionRow lists Claude Code's sessions through ctx's ClaudeCalls
// and returns the one row listed under id, refusing when ctx names no full
// session id, the listing can't be read, holds no row or more than one
// under id, the row reads running, or the row's full session id isn't the
// one ctx names: the running one, for a session continued under a new id.
func StoppedSessionRow(ctx context.Context, id string) (ClaudeSessionRow, error) {
	want := RemovalSessionFrom(ctx)
	if want == "" {
		return ClaudeSessionRow{}, fmt.Errorf("Claude session %s: no full session id was given for its removal", id)
	}
	want = runningSessionFrom(ctx, want)
	rows, err := ListClaudeSessionsFunc(ctx)
	if err != nil {
		return ClaudeSessionRow{}, &ClaudeRemovalRefusal{
			Msg:   fmt.Sprintf("Claude session %s: Claude Code's sessions could not be listed right before its removal: %v", id, err),
			Cause: ClaudeRemovalCause(id, "listing"),
		}
	}
	var found []ClaudeSessionRow
	for _, r := range rows {
		if r.ID == id {
			found = append(found, r)
		}
	}
	switch {
	case len(found) == 0:
		return ClaudeSessionRow{}, &ClaudeRemovalRefusal{Msg: fmt.Sprintf("Claude Code no longer lists session %s right before its removal", id), Cause: ClaudeRemovalCause(id, "unlisted")}
	case len(found) > 1:
		return ClaudeSessionRow{}, &ClaudeRemovalRefusal{Msg: fmt.Sprintf("Claude Code lists more than one session under %s right before its removal", id), Cause: ClaudeRemovalCause(id, "ambiguous")}
	case found[0].Running():
		return ClaudeSessionRow{}, &ClaudeRemovalRefusal{Msg: fmt.Sprintf("Claude session %s is still running right before its removal", id), Cause: ClaudeRemovalCause(id, "running")}
	case found[0].SessionID != want:
		return ClaudeSessionRow{}, &ClaudeRemovalRefusal{Msg: fmt.Sprintf("Claude Code lists session %s under full id %s right before its removal, not %s", id, found[0].SessionID, want), Cause: ClaudeRemovalCause(id, "other-id")}
	}
	return found[0], nil
}

// ClaudeRemovalRefusal is niwa declining to run Claude Code's removal of a
// session because its own check right before the call failed. Error is the
// message removal's callers print; cause is the same refusal in niwa's own
// words alone, for a refusal that must not quote Claude Code.
type ClaudeRemovalRefusal struct {
	Msg, Cause string
}

func (e *ClaudeRemovalRefusal) Error() string { return e.Msg }

// ClaudeRemovalCause is, in niwa's own words, why niwa didn't run the
// removal of short id id: kind is the check StoppedSessionRow failed
// ("unlisted", "ambiguous", "running", "other-id"), and any other kind is a
// listing that couldn't be read.
func ClaudeRemovalCause(id, kind string) string {
	switch kind {
	case "unlisted":
		return "Claude Code no longer listed the session right before its removal, so niwa didn't run the removal"
	case "ambiguous":
		return fmt.Sprintf("Claude Code listed more than one session under short id %s right before its removal, so niwa didn't run the removal", id)
	case "running":
		return fmt.Sprintf("the session was running again right before its removal, so niwa didn't run the removal; stop it first with niwa stop %s", id)
	case "other-id":
		return fmt.Sprintf("Claude Code listed short id %s under a different full session id right before its removal, so niwa didn't run the removal", id)
	}
	return "Claude Code's sessions couldn't be listed right before its removal, so niwa didn't run the removal"
}

// ListedRemovals is the sessions among owners that a removal will pass to
// claude rm: each one rows lists, by its full session id. A listed session
// that is running, or that Claude Code lists under an id niwa won't pass to
// a command, is returned in refused with why, and is passed to no claude
// rm. A session absent from the listing is in neither.
func ListedRemovals(owners []workspace.SessionMapping, rows []ClaudeSessionRow) (remove []ClaudeSessionRow, refused []string) {
	byID := make(map[string]ClaudeSessionRow, len(rows))
	for _, r := range rows {
		if r.SessionID != "" {
			byID[r.SessionID] = r
		}
	}
	seen := map[string]bool{}
	for _, m := range owners {
		row, listed := byID[m.SessionID]
		if !listed || seen[m.SessionID] {
			continue
		}
		seen[m.SessionID] = true
		switch {
		case !watch.IsSafeHandle(row.ID):
			refused = append(refused, fmt.Sprintf("Claude session %s: claude reported an unusable id %q", m.SessionID, row.ID))
		case row.Running():
			refused = append(refused, fmt.Sprintf("Claude session %s is still running", row.ID))
		default:
			remove = append(remove, row)
		}
	}
	return remove, refused
}

// VetBeforeRemoval is the job-directory vet of every session a removal will
// pass to claude rm, run before its first removal step. It returns the
// first failure, naming the session and the path. Each job directory is
// found by the full session id, as the rule's walk finds it, and must be the
// one the short id claude rm takes names.
func VetBeforeRemoval(ctx context.Context, cc *ClaudeCalls, sessions []ClaudeSessionRow) error {
	for _, s := range sessions {
		if err := cc.Vet(ctx, s.SessionID, s.ID); err != nil {
			return fmt.Errorf("the job directory of Claude session %s failed its check: %w", s.ID, err)
		}
	}
	return nil
}

// VetRemedy is the way out a failed job-directory vet names, as a sentence
// to append after the failure's text, or "" when it names none. A caller
// that bounds the failure's text with removal.ScrubEvidence appends this
// after the bound, so a long path can't cut the way out off.
func VetRemedy(err error) string { return RemedySentence(removal.VetRemedy(err)) }

// RemedySentence is the way out r as VetRemedy gives it.
func RemedySentence(r string) string {
	if r != "" {
		return ". " + removal.StripControls(removal.StripBidi(r))
	}
	return ""
}

// VetAnswer is the removal answer a failed job-directory vet gives: held when
// the vet found something, could-not-check when it couldn't finish or the
// jobs root couldn't be listed after it.
func VetAnswer(err error) string {
	var kept *JobDirKeptError
	if errors.As(err, &kept) {
		return kept.Answer
	}
	var unlisted *JobsRootUnlistedError
	if errors.As(err, &unlisted) || removal.VetClass(err) == removal.KeepCouldNotCheck {
		return clidoc.AnswerCouldNotCheck
	}
	return clidoc.AnswerHeld
}

// ClaudeOwners returns the Claude session mappings among mappings that name
// one of instanceDirs.
func ClaudeOwners(mappings []workspace.SessionMapping, instanceDirs []string) []workspace.SessionMapping {
	dirs := make(map[string]bool, len(instanceDirs))
	for _, d := range instanceDirs {
		dirs[filepath.Clean(d)] = true
	}
	var owners []workspace.SessionMapping
	for _, m := range mappings {
		if !dirs[filepath.Clean(m.InstancePath)] {
			continue
		}
		if ag, err := agent.ParseAgent(m.Agent); err != nil || ag != agent.AgentClaude {
			continue
		}
		owners = append(owners, m)
	}
	return owners
}

func FirstLine(out string, err error) string {
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return err.Error()
}
