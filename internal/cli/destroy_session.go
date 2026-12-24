package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// claudeSessionRow is the subset of one `claude agents --json --all` row that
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
type claudeSessionRow struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	PID       int    `json:"pid"`
	Status    string `json:"status"`
}

func (r claudeSessionRow) running() bool {
	return r.PID != 0 || r.Status != ""
}

// sessionsRootedAtInstance returns the rows rooted at instancePath other than
// the mapped session. A row is rooted at the instance when its cwd, made
// canonical (workspace.CanonicalPath), equals the canonical instance path or
// lies under it at a path-separator boundary, so a session working in a
// repo or worktree inside the instance counts and "<parent>/inst-2" is not
// under "<parent>/inst". A row with an empty or relative cwd is rooted nowhere.
//
// The mapped session is excluded only by its full session id, never by path
// or short id, so a different session that happens to share a short id or a
// directory is still reported. An empty mappedSessionID excludes nothing.
func sessionsRootedAtInstance(rows []claudeSessionRow, instancePath, mappedSessionID string) []claudeSessionRow {
	if instancePath == "" {
		return nil
	}
	instance := workspace.CanonicalPath(instancePath)
	var rooted []claudeSessionRow
	for _, r := range rows {
		if mappedSessionID != "" && r.SessionID == mappedSessionID {
			continue
		}
		if r.Cwd == "" || !filepath.IsAbs(r.Cwd) {
			continue
		}
		if pathWithin(workspace.CanonicalPath(r.Cwd), instance) {
			rooted = append(rooted, r)
		}
	}
	return rooted
}

// runningSession is one session Claude Code lists as running that an instance
// is held for. Mapping is the session mapping that names the instance under
// the row's id, with only SessionID set when there is none.
type runningSession struct {
	Row     claudeSessionRow
	Mapping workspace.SessionMapping
}

// candidate is r as the stop niwa stop runs takes it. The agent is the one
// whose listing the row came from: a session running under a new id has no
// mapping of its own to name it.
func (r runningSession) candidate(workspaceRoot, instanceDir string) sessionCandidate {
	return sessionCandidate{
		SessionID:     r.Row.SessionID,
		ShortID:       r.Row.ID,
		SessionName:   r.Mapping.SessionName,
		InstanceName:  filepath.Base(instanceDir),
		InstancePath:  instanceDir,
		WorkspaceRoot: workspaceRoot,
		Agent:         string(agent.AgentClaude),
	}
}

// runningSessionsIn returns the sessions in rows that are running in the
// instance: each of mapped, the mappings that name the instance, whose session
// is running wherever it works, then every other running session rooted at the
// instance. The second part is what finds a session Claude Code resumed under
// a new id, since its mapping still names the first one. Each session id comes
// back once; a row without one always comes back. An instance with no running
// session, or one whose session has stopped, gives none.
func runningSessionsIn(rows []claudeSessionRow, instancePath string, mapped []workspace.SessionMapping) []runningSession {
	byID := make(map[string]claudeSessionRow, len(rows))
	for _, row := range rows {
		if row.SessionID != "" {
			byID[row.SessionID] = row
		}
	}
	var out []runningSession
	seen := map[string]bool{}
	for _, m := range mapped {
		if row, listed := byID[m.SessionID]; listed && row.running() && !seen[m.SessionID] {
			seen[m.SessionID] = true
			out = append(out, runningSession{Row: row, Mapping: m})
		}
	}
	for _, row := range sessionsRootedAtInstance(rows, instancePath, "") {
		if row.running() && !seen[row.SessionID] {
			seen[row.SessionID] = row.SessionID != ""
			out = append(out, runningSession{Row: row, Mapping: workspace.SessionMapping{SessionID: row.SessionID}})
		}
	}
	return out
}

// Seams over the two claude invocations, so tests never reach a real Claude
// Code install. Production wires them to the real binary.
var (
	listClaudeSessionsFunc  = realListClaudeSessions
	removeClaudeSessionFunc = realRemoveClaudeSession
)

// claudeSessionLister lists Claude Code's background sessions.
type claudeSessionLister func(context.Context) ([]claudeSessionRow, error)

// listClaudeSessionsOnce returns a lister that asks listClaudeSessionsFunc on
// its first call and hands every later call the same answer, error included,
// so one destroy lists Claude Code's sessions at most once. The call carries
// cc, so claude runs from cc's checked empty directory.
func listClaudeSessionsOnce(cc *claudeCalls) claudeSessionLister {
	var (
		done bool
		rows []claudeSessionRow
		err  error
	)
	return func(ctx context.Context) ([]claudeSessionRow, error) {
		if !done {
			done = true
			if cc != nil {
				ctx = withClaudeCalls(ctx, cc)
			}
			rows, err = listClaudeSessionsFunc(ctx)
		}
		return rows, err
	}
}

const (
	claudeListTimeout   = 30 * time.Second
	claudeRemoveTimeout = 60 * time.Second
	// claudeVetTimeout bounds one job-directory vet. A caller's earlier
	// deadline, the pass's, bounds it further.
	claudeVetTimeout = 10 * time.Second
)

// claudeCalls is what the claude calls on the removal paths (the pass,
// destroy and retask) run with: the environment that resolves claude from
// the filtered PATH and gives the checked empty directory each call runs
// from, and the jobs root removal.ResolveJobsRoot gives, which the
// job-directory vet checks.
//
// It travels on the context, so the two claude seams keep their signatures:
// a call whose context carries none lists the old way (resume and the watch
// read the listing outside the removal paths) and removes nothing.
type claudeCalls struct {
	home     string
	jobsRoot string
	// jobsErr is why the jobs root couldn't be resolved; every vet fails
	// with it.
	jobsErr error

	// root is the workspace root newClaudeCalls was given; its environment
	// is made on the first claude call, so a command that makes none
	// creates no scratch directory.
	root    string
	envOnce sync.Once
	env     *removal.Env
	// owned is set when close should remove env's scratch directory.
	owned bool
}

type claudeCallsKey struct{}

// withClaudeCalls returns ctx carrying cc.
func withClaudeCalls(ctx context.Context, cc *claudeCalls) context.Context {
	return context.WithValue(ctx, claudeCallsKey{}, cc)
}

// claudeCallsFrom returns the claudeCalls ctx carries, nil when none.
func claudeCallsFrom(ctx context.Context) *claudeCalls {
	cc, _ := ctx.Value(claudeCallsKey{}).(*claudeCalls)
	return cc
}

type removalSessionKey struct{}

// withRemovalSession returns ctx naming sessionID, the full session id of
// the session the caller chose to pass to claude rm under its short id.
// realRemoveClaudeSession refuses a call whose context names none, and one
// whose fresh listing holds the short id under another full id.
func withRemovalSession(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, removalSessionKey{}, sessionID)
}

// removalSessionFrom returns the full session id ctx names, empty when
// none.
func removalSessionFrom(ctx context.Context) string {
	id, _ := ctx.Value(removalSessionKey{}).(string)
	return id
}

// newClaudeEnvFunc resolves the claude environment for destroy and retask.
// A variable so a test can point it at a fake claude.
var newClaudeEnvFunc = func(root, home, pathEnv string) *removal.Env {
	return removal.NewClaudeEnv(root, home, pathEnv)
}

// newClaudeCalls makes the claudeCalls for one destroy or retask in the
// workspace at root: the jobs root resolved once through
// removal.ResolveJobsRoot, and, on the first claude call, its own scratch
// directory under ~/.niwa/w-<key>/scratch/. close removes that directory.
func newClaudeCalls(root string) *claudeCalls {
	home, homeErr := os.UserHomeDir()
	cc := &claudeCalls{home: home, root: root, owned: true}
	if homeErr != nil {
		cc.jobsErr = fmt.Errorf("the home directory can't be resolved: %v", homeErr)
	} else {
		cc.jobsRoot, cc.jobsErr = removal.ResolveJobsRoot(os.LookupEnv, home)
	}
	return cc
}

// passClaudeCalls is the pass's claudeCalls: its environment and its jobs
// root, both already resolved for the pass, which closes the environment
// itself.
func passClaudeCalls(env *removal.Env, jobsRoot string) *claudeCalls {
	cc := &claudeCalls{env: env, home: userHomeDir(), jobsRoot: jobsRoot}
	cc.envOnce.Do(func() {})
	return cc
}

// environment returns the environment claude calls run with, making it on
// the first call.
func (cc *claudeCalls) environment() *removal.Env {
	cc.envOnce.Do(func() {
		cc.env = newClaudeEnvFunc(cc.root, cc.home, os.Getenv("PATH"))
	})
	return cc.env
}

// command builds one claude call through the environment.
func (cc *claudeCalls) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	return cc.environment().ClaudeCommand(ctx, args...)
}

// close removes the scratch directory newClaudeCalls made, when a claude
// call made one.
func (cc *claudeCalls) close() {
	if cc == nil || !cc.owned {
		return
	}
	cc.envOnce.Do(func() {})
	cc.env.Close()
}

// vet runs the job-directory vet on the job directory of the session with
// full id sessionID, which claude rm is given as rmID, under its own
// 10-second context, cut shorter by ctx's deadline.
func (cc *claudeCalls) vet(ctx context.Context, sessionID, rmID string) error {
	if cc.jobsErr != nil {
		return cc.jobsErr
	}
	ctx, cancel := context.WithTimeout(ctx, claudeVetTimeout)
	defer cancel()
	return removal.VetJobDir(ctx, cc.jobsRoot, cc.home, sessionID, rmID)
}

// realListClaudeSessions reads every background session Claude Code knows
// about, finished ones included. With claudeCalls on ctx, claude runs by
// its absolute path from the filtered PATH, from the checked empty
// directory; without, as found on PATH from niwa's own directory.
func realListClaudeSessions(ctx context.Context) ([]claudeSessionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, claudeListTimeout)
	defer cancel()
	var cmd *exec.Cmd
	if cc := claudeCallsFrom(ctx); cc != nil {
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
			return nil, fmt.Errorf("listing Claude Code's sessions timed out after %s", claudeListTimeout)
		}
		return nil, fmt.Errorf("listing Claude Code's sessions: %w", err)
	}
	return decodeClaudeRows(out)
}

// decodeClaudeRows decodes claude agents --json --all output strictly,
// through runner.DecodeObjects, the reading the session watcher's decoder
// goes through too: one JSON array of objects, no null row, nothing after
// it. Each field niwa reads is matched by its exact key and must be of its
// expected type; absent and null are the zero value. Anything else is an
// error, which no caller reads as an empty listing. Values are kept as
// given: realRemoveClaudeSession checks an id before using it.
func decodeClaudeRows(out []byte) ([]claudeSessionRow, error) {
	objs, err := runner.DecodeObjects(out)
	if err != nil {
		return nil, err
	}
	rows := make([]claudeSessionRow, 0, len(objs))
	for i, o := range objs {
		var row claudeSessionRow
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
		rows = append(rows, row)
	}
	return rows, nil
}

// realRemoveClaudeSession runs `claude rm <id>` and returns its combined
// output. It is the only place niwa issues claude rm, and it runs only with
// claudeCalls on ctx. Right before the call it lists Claude Code's sessions
// again and refuses a session that now reads running, one the listing no
// longer holds or holds more than once under id, one it holds under a full
// session id other than the one ctx names (withRemovalSession), a call
// whose ctx names none, and any listing that can't be read, since an
// earlier listing can be stale by then (destroy's waits on its
// confirmation prompt). It then vets the session's own job
// directory, and on a failure makes no call and returns the failing path as
// the reason. claude runs by its absolute path from the filtered PATH, from
// the checked empty directory. It never passes --discard-unpushed or
// --force-remove-worktree: when Claude Code refuses to delete a session's
// worktree, that refusal stands and is reported, rather than niwa
// overriding it. A call that exits non-zero or times out returns an error
// with Claude Code's message, and the caller keeps what it would have
// removed.
func realRemoveClaudeSession(ctx context.Context, id string) (string, error) {
	cc := claudeCallsFrom(ctx)
	if cc == nil {
		return "", errors.New("no checked directory to run Claude Code's removal from")
	}
	if !watch.IsSafeHandle(id) {
		return "", fmt.Errorf("claude reported an unusable id %q", id)
	}
	if cc.jobsErr != nil {
		return "", cc.jobsErr
	}
	row, err := stoppedSessionRow(ctx, id)
	if err != nil {
		return "", err
	}
	// The job directory is found by the full session id, the id the rule's
	// walk uses; the vet then checks that the path the short id claude rm
	// takes names that same directory.
	if err := cc.vet(ctx, row.SessionID, id); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, claudeRemoveTimeout)
	defer cancel()
	cmd, err := cc.command(ctx, "rm", id)
	if err != nil {
		return "", err
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := firstLine(string(out), err)
		if ctx.Err() != nil {
			msg = fmt.Sprintf("timed out after %s", claudeRemoveTimeout)
		}
		return string(out), fmt.Errorf("Claude Code's removal of session %s: %s", id, msg)
	}
	return string(out), nil
}

// stoppedSessionRow lists Claude Code's sessions through ctx's claudeCalls
// and returns the one row listed under id, refusing when ctx names no full
// session id, the listing can't be read, holds no row or more than one
// under id, the row reads running, or the row's full session id isn't the
// one ctx names.
func stoppedSessionRow(ctx context.Context, id string) (claudeSessionRow, error) {
	want := removalSessionFrom(ctx)
	if want == "" {
		return claudeSessionRow{}, fmt.Errorf("Claude session %s: no full session id was given for its removal", id)
	}
	rows, err := listClaudeSessionsFunc(ctx)
	if err != nil {
		return claudeSessionRow{}, &claudeRemovalRefusal{
			msg:   fmt.Sprintf("Claude session %s: Claude Code's sessions could not be listed right before its removal: %v", id, err),
			cause: claudeRemovalCause(id, "listing"),
		}
	}
	var found []claudeSessionRow
	for _, r := range rows {
		if r.ID == id {
			found = append(found, r)
		}
	}
	switch {
	case len(found) == 0:
		return claudeSessionRow{}, &claudeRemovalRefusal{msg: fmt.Sprintf("Claude Code no longer lists session %s right before its removal", id), cause: claudeRemovalCause(id, "unlisted")}
	case len(found) > 1:
		return claudeSessionRow{}, &claudeRemovalRefusal{msg: fmt.Sprintf("Claude Code lists more than one session under %s right before its removal", id), cause: claudeRemovalCause(id, "ambiguous")}
	case found[0].running():
		return claudeSessionRow{}, &claudeRemovalRefusal{msg: fmt.Sprintf("Claude session %s is still running right before its removal", id), cause: claudeRemovalCause(id, "running")}
	case found[0].SessionID != want:
		return claudeSessionRow{}, &claudeRemovalRefusal{msg: fmt.Sprintf("Claude Code lists session %s under full id %s right before its removal, not %s", id, found[0].SessionID, want), cause: claudeRemovalCause(id, "other-id")}
	}
	return found[0], nil
}

// claudeRemovalRefusal is niwa declining to run Claude Code's removal of a
// session because its own check right before the call failed. Error is the
// message removal's callers print; cause is the same refusal in niwa's own
// words alone, for a refusal that must not quote Claude Code.
type claudeRemovalRefusal struct {
	msg, cause string
}

func (e *claudeRemovalRefusal) Error() string { return e.msg }

// claudeRemovalCause is, in niwa's own words, why niwa didn't run the
// removal of short id id: kind is the check stoppedSessionRow failed
// ("unlisted", "ambiguous", "running", "other-id"), and any other kind is a
// listing that couldn't be read.
func claudeRemovalCause(id, kind string) string {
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

// listedRemovals is the sessions among owners that a removal will pass to
// claude rm: each one rows lists, by its full session id. A listed session
// that is running, or that Claude Code lists under an id niwa won't pass to
// a command, is returned in refused with why, and is passed to no claude
// rm. A session absent from the listing is in neither.
func listedRemovals(owners []workspace.SessionMapping, rows []claudeSessionRow) (remove []claudeSessionRow, refused []string) {
	byID := make(map[string]claudeSessionRow, len(rows))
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
		case row.running():
			refused = append(refused, fmt.Sprintf("Claude session %s is still running", row.ID))
		default:
			remove = append(remove, row)
		}
	}
	return remove, refused
}

// vetBeforeRemoval is the job-directory vet of every session a removal will
// pass to claude rm, run before its first removal step. It returns the
// first failure, naming the session and the path. Each job directory is
// found by the full session id, as the rule's walk finds it, and must be the
// one the short id claude rm takes names.
func vetBeforeRemoval(ctx context.Context, cc *claudeCalls, sessions []claudeSessionRow) error {
	for _, s := range sessions {
		if err := cc.vet(ctx, s.SessionID, s.ID); err != nil {
			return fmt.Errorf("the job directory of Claude session %s failed its check: %w", s.ID, err)
		}
	}
	return nil
}

// vetRemedy is the way out a failed job-directory vet names, as a sentence
// to append after the failure's text, or "" when it names none. A caller
// that bounds the failure's text with removal.ScrubEvidence appends this
// after the bound, so a long path can't cut the way out off.
func vetRemedy(err error) string { return remedySentence(removal.VetRemedy(err)) }

// remedySentence is the way out r as vetRemedy gives it.
func remedySentence(r string) string {
	if r != "" {
		return ". " + removal.StripControls(removal.StripBidi(r))
	}
	return ""
}

// vetAnswer is the removal answer a failed job-directory vet gives: held when
// the vet found something, could-not-check when it couldn't finish or the
// jobs root couldn't be listed after it.
func vetAnswer(err error) string {
	var unlisted *jobsRootUnlistedError
	if errors.As(err, &unlisted) || removal.VetClass(err) == removal.KeepCouldNotCheck {
		return clidoc.AnswerCouldNotCheck
	}
	return clidoc.AnswerHeld
}

// destroyVetRefusal is the error destroy stops with when a job directory
// fails its vet: the failure's text, bounded, then the way out it names.
func destroyVetRefusal(err error) error {
	return fmt.Errorf("nothing was destroyed: %s%s", removal.ScrubEvidence(err.Error(), 400), vetRemedy(err))
}

// destroySessions is the sessions destroy will pass to claude rm: every
// mapped Claude session of instanceDirs that the listing holds, stopped. A
// listing or a session store that can't be read passes no session to claude
// rm, so it gives none; removeOwningSessionsListed reports it.
func destroySessions(ctx context.Context, workspaceRoot string, instanceDirs []string, list claudeSessionLister) []claudeSessionRow {
	remove, _ := destroySessionsByInstance(ctx, workspaceRoot, instanceDirs, list)
	return remove
}

// destroySessionsByInstance is destroySessions, and the same sessions again
// under the cleaned path of the instance each is mapped to. Both come from one
// read of the session store, so every session is under one of instanceDirs. A
// second read for one instance could fail, and an instance whose sessions
// can't be read looks like one that has none.
func destroySessionsByInstance(ctx context.Context, workspaceRoot string, instanceDirs []string, list claudeSessionLister) ([]claudeSessionRow, map[string][]claudeSessionRow) {
	owners := owningClaudeMappings(workspace.NewReporter(io.Discard), workspaceRoot, instanceDirs)
	if len(owners) == 0 {
		return nil, nil
	}
	rows, err := list(ctx)
	if err != nil {
		return nil, nil
	}
	remove, _ := listedRemovals(owners, rows)
	dirs := make(map[string]string, len(owners))
	for _, m := range owners {
		dirs[m.SessionID] = filepath.Clean(m.InstancePath)
	}
	byInstance := make(map[string][]claudeSessionRow, len(instanceDirs))
	for _, s := range remove {
		dir := dirs[s.SessionID]
		byInstance[dir] = append(byInstance[dir], s)
	}
	return remove, byInstance
}

// destroySessionsUnchanged refuses unless the sessions destroy would pass to
// claude rm are still chosen, the ones whose job directories it judged. It
// runs after the last judgment and before the first removal, --force
// included: the mappings are read again and, when a session is to go, Claude
// Code's sessions are listed again too. list is the listing chosen came from.
func destroySessionsUnchanged(ctx context.Context, workspaceRoot string, instanceDirs []string, list claudeSessionLister, chosen []claudeSessionRow) error {
	changed := func() error {
		return withAnswer(errors.New("nothing was destroyed: the sessions to remove changed while destroy ran; run niwa destroy again"), clidoc.AnswerHeld)
	}
	if !sameSessions(chosen, destroySessions(ctx, workspaceRoot, instanceDirs, list)) {
		return changed()
	}
	if len(chosen) == 0 {
		return nil
	}
	rows, err := listClaudeSessionsFunc(ctx)
	if err != nil {
		return withAnswer(fmt.Errorf("nothing was destroyed: Claude Code's sessions could not be listed again before the first removal: %s; run niwa destroy again", removal.ScrubEvidence(err.Error(), 400)), clidoc.AnswerCouldNotCheck)
	}
	fresh := func(context.Context) ([]claudeSessionRow, error) { return rows, nil }
	if !sameSessions(chosen, destroySessions(ctx, workspaceRoot, instanceDirs, fresh)) {
		return changed()
	}
	return nil
}

// sameSessions reports whether a and b hold the same sessions under the same
// short ids, in any order. Neither holds a session twice.
func sameSessions(a, b []claudeSessionRow) bool {
	if len(a) != len(b) {
		return false
	}
	for _, s := range a {
		if !holdsSession(b, s) {
			return false
		}
	}
	return true
}

// holdsSession reports whether rows holds s's session under s's short id.
func holdsSession(rows []claudeSessionRow, s claudeSessionRow) bool {
	return slices.ContainsFunc(rows, func(r claudeSessionRow) bool { return r.SessionID == s.SessionID && r.ID == s.ID })
}

// removeOwningSessions removes the Claude Code background sessions that own
// the given instances, so destroying an instance doesn't leave its session
// listed in the agents view against a directory that no longer exists.
//
// An instance's owners are the sessions the workspace's session store maps to
// it (written by the SessionStart hook and by dispatch). Every mapping that
// names the instance counts, not only the newest: each dispatch into an
// instance writes one, and an older session is just as stale a row once the
// directory is gone. A session started by hand inside an instance has no
// mapping and is never touched.
//
// This lives here rather than in workspace.DestroyInstance because it needs
// the workspace root, for the session store, and because the reaper calls
// DestroyInstance too: the reaper only reclaims an instance once its session
// is already gone, so it has nothing for this step to do.
//
// For each owner:
//   - gone from `claude agents` already: the workspace's on-reap command runs
//     for it, and its mapping is deleted once that succeeds;
//   - still running (a live process): it is kept, with its mapping, and the
//     line says how to remove it once it stops. destroy never stops a
//     session, and runs no command for one it kept;
//   - otherwise: `claude rm <id>` removes it, then the on-reap command runs
//     and the mapping is deleted once that succeeds. Claude Code keeps the
//     transcript, so the line names the resume command. A failed removal runs
//     no command and keeps the mapping.
//
// A failed or timed-out on-reap run keeps the mapping, and the next reap that
// finds the session gone runs the command again (see on_reap.go).
//
// Every failure is reported and swallowed, the same contract as destroy's
// plugin-record and trust cleanup: by the time this runs the user has asked
// for the instance to go and niwa's unpushed-work check has passed, so a
// leftover session never blocks the teardown. Callers run it before the
// instance directory is removed. Destroying one instance runs it after the
// worktrees inside the instance are removed: they go first, through the
// no-follow walk, so a session is never removed ahead of a worktree removal
// that could still stop the destroy.
func removeOwningSessions(reporter *workspace.Reporter, workspaceRoot string, instanceDirs []string) {
	ctx := context.Background()
	list := listClaudeSessionsOnce(nil)
	chosen := destroySessions(ctx, workspaceRoot, instanceDirs, list)
	_, settle := removeOwningSessionsListed(ctx, reporter, workspaceRoot, instanceDirs, list, chosen, false)
	settleRemovedSessions(workspaceRoot, reporter.Writer(), settle)
}

// settleRemovedSessions runs the workspace's on-reap command for each session
// whose agent entry is gone and then settles its record: the record is
// deleted once the command succeeds, and a failed command keeps it for the
// next reap. It runs after the instance's directory is removed, on every
// route, so a command that looks at the instance's path sees it gone.
//
// It reports whether a command was run, which is false when the workspace
// declares none.
func settleRemovedSessions(workspaceRoot string, out io.Writer, mappings []workspace.SessionMapping) bool {
	if len(mappings) == 0 {
		return false
	}
	onReap := newOnReapStep(workspaceRoot, out)
	for _, m := range mappings {
		onReap.settle(m)
	}
	return !onReap.started.IsZero()
}

// removeOwningSessionsListed is removeOwningSessions reading the sessions
// through list, so a destroy whose preflight already listed them doesn't ask
// Claude Code twice. Each claude rm gets ctx, which carries the claudeCalls
// it runs with; a failure, the job-directory vet's included, is reported
// with its reason scrubbed and keeps the session and its mapping.
//
// judged is the sessions whose job directories destroy judged. One mapped
// since is kept with its mapping: its job directory goes with it, and nothing
// read what it holds.
//
// The on-reap command and the record's deletion are not run here: the sessions
// whose agent entry is gone are returned in settle, and the caller runs
// settleRemovedSessions once the instance directory is gone.
//
// rootGoes says the workspace root is meant to go after this step (niwa
// destroy --workspace), which would take the kept mappings and the on-reap
// configuration with it. Whether it does go is known only once the root's
// removal has run, so for a running session kept here nothing is said about
// its on-reap command: its id is returned instead, and the caller tells
// each one with reportKeptOnReap once it knows.
func removeOwningSessionsListed(ctx context.Context, reporter *workspace.Reporter, workspaceRoot string, instanceDirs []string, list claudeSessionLister, judged []claudeSessionRow, rootGoes bool) (keptRunning []string, settle []workspace.SessionMapping) {
	owners := owningClaudeMappings(reporter, workspaceRoot, instanceDirs)
	if len(owners) == 0 {
		return nil, nil
	}

	rows, err := list(ctx)
	if err != nil {
		reporter.Warn("could not check the Claude sessions these instances own (%v); left them in place", err)
		return nil, nil
	}
	byID := make(map[string]claudeSessionRow, len(rows))
	for _, r := range rows {
		if r.SessionID != "" {
			byID[r.SessionID] = r
		}
	}

	// The on-reap command runs from the workspace root, which outlives the
	// instance directory, after each removal that succeeded and for each
	// session already gone. The mapping is deleted only once it succeeds; a
	// failed run keeps it for the next reap. destroy itself never retries one.
	onReap := newOnReapStep(workspaceRoot, reporter.Writer())
	for _, m := range owners {
		row, listed := byID[m.SessionID]
		if !listed {
			// Already deleted from the agents view; only the mapping is left.
			settle = append(settle, m)
			continue
		}
		// The id comes from another program's output and becomes an argv
		// element, so a value that could read as a flag is refused.
		if !watch.IsSafeHandle(row.ID) {
			reporter.Warn("could not remove Claude session %s: claude reported an unusable id %q", m.SessionID, row.ID)
			continue
		}
		if row.running() {
			reporter.Log("kept Claude session %s: it is still running; stop it with niwa stop %s, then remove it with niwa cleanup %s", row.ID, row.ID, row.ID)
			// The command never runs for a live session. The mapping stays,
			// so a later reap that finds the session removed runs it
			// (settleStoredMapping), unless the workspace root goes with
			// this destroy; stopping first lets destroy run it.
			switch {
			case !onReap.declared():
			case rootGoes:
				keptRunning = append(keptRunning, row.ID)
			default:
				reportKeptOnReap(reporter, row.ID, false)
			}
			continue
		}
		if !holdsSession(judged, row) {
			reporter.Warn("kept Claude session %s: it was mapped to the instance after destroy read what its sessions hold; niwa cleanup %s removes it", row.ID, row.ID)
			continue
		}
		out, err := removeClaudeSessionFunc(withRemovalSession(ctx, row.SessionID), row.ID)
		if err != nil {
			reporter.Warn("could not remove Claude session %s: %s; niwa cleanup %s retries the removal", row.ID, removal.ScrubEvidence(firstLine(out, err), 400), row.ID)
			continue
		}
		reporter.Log("removed Claude session %s; its transcript is kept: niwa resume %s", row.ID, m.SessionID)
		settle = append(settle, m)
	}
	return keptRunning, settle
}

// reportKeptOnReap tells when the on-reap command runs for a running session
// destroy kept. rootGone is true only once the workspace root has actually
// been removed, taking the session's record and the configuration with it;
// a root that was kept leaves the record for a later reap, as any other
// destroy does.
func reportKeptOnReap(reporter *workspace.Reporter, id string, rootGone bool) {
	if rootGone {
		reporter.Log("on-reap will not run for session %s: its record went with the workspace root; to have destroy run it, stop the session first with niwa stop %s, then destroy", id, id)
		return
	}
	reporter.Log("on-reap runs for session %s at a later niwa reap, once it is removed; to have destroy run it, stop the session first with niwa stop %s, then destroy", id, id)
}

// settleSessionRecord is niwa cleanup's settle of the one session record it
// removes, after the session's agent entry and its instance are gone: the
// workspace's on-reap command runs for it, and the record is deleted once
// that succeeds, as destroy settles each session it removes. It reports
// whether the record is gone afterwards; a record kept for a later reap
// reads false. out takes the command's output and every warning line.
func settleSessionRecord(workspaceRoot string, out io.Writer, m workspace.SessionMapping) bool {
	newOnReapStep(workspaceRoot, out).settle(m)
	_, err := workspace.ReadSessionMapping(workspaceRoot, m.SessionID)
	return errors.Is(err, fs.ErrNotExist)
}

// owningClaudeMappings returns the Claude session mappings that name one of
// instanceDirs. Mappings for another agent are left out: only Claude Code has
// the background-session row this removes.
func owningClaudeMappings(reporter *workspace.Reporter, workspaceRoot string, instanceDirs []string) []workspace.SessionMapping {
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		reporter.Warn("could not read the session store (%v); left any Claude sessions these instances own in place", err)
		return nil
	}
	return claudeOwners(mappings, instanceDirs)
}

// claudeOwners returns the Claude session mappings among mappings that name
// one of instanceDirs.
func claudeOwners(mappings []workspace.SessionMapping, instanceDirs []string) []workspace.SessionMapping {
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

// firstLine returns the first non-empty line of a command's output, falling
// back to the error when the command printed nothing.
// claudeRemovalFailed is, in niwa's own words, why a call to Claude Code's
// removal failed: niwa's job-directory vet, which stopped it before any
// call; niwa's own refusal to make the call; or the exit status the call
// ended with. Claude Code's output and error text are never quoted, since
// either can carry what the session held.
func claudeRemovalFailed(err error) string {
	var ve *removal.VetError
	if errors.As(err, &ve) {
		return "niwa's check of its job directory refused it, so Claude Code's removal didn't run: " + removal.ScrubEvidence(ve.Reason, 400)
	}
	var rr *claudeRemovalRefusal
	if errors.As(err, &rr) {
		return rr.cause
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() >= 0 {
		return fmt.Sprintf("Claude Code's removal failed on it, exiting with status %d", ee.ExitCode())
	}
	return "Claude Code's removal failed on it"
}

func firstLine(out string, err error) string {
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return err.Error()
}
