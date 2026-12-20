//go:build live

package cli

// worktree_move_live_test.go shows where a worker lands when niwa continues it
// after Claude Code moved its transcript to a worktree (niwa#1371). Run it
// inside the probes' VM:
//
//	NIWA_LIVE_DISPOSABLE=1 NIWA_WATCH_LIVE_TEST=1 NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1 \
//	  go test -tags live -count=1 -timeout 40m -run '^TestMovedWorkerIsContinuedInItsWorktree$' -v ./internal/cli/
//
// What is real: niwa, the hooks it installs, Claude Code, and every move of a
// transcript. The probe never writes a transcript or a job state. The model is
// livegate's scripted stand-in, so it shows nothing about what a real model
// would choose to do.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// wmTestBudget is the least go test -timeout the probe starts under, and
	// wmTurnBudget how long one scripted turn may take.
	wmTestBudget = 30 * time.Minute
	wmTurnBudget = 3 * time.Minute
	// wmDenied is in the command the scratch workspace's gate denies, and
	// wmRefusal is what the gate says, which no other part of the run does.
	wmDenied  = "wm-probe-denied"
	wmRefusal = "refused by the gate of the worktree move probe"
	wmAllowed = "wm-probe-allowed"
)

// wmGate is the scratch workspace's PreToolUse hook. It uses only what the
// shell has built in.
const wmGate = `#!/bin/sh
IFS= read -r call || :
case $call in
  *` + wmDenied + `*) echo "` + wmRefusal + `" >&2; exit 2 ;;
esac
exit 0
`

// wmTrust is who is trusted in Claude Code's user configuration.
type wmTrust struct {
	name string
	// instances sets trust_instances, so niwa trusts the instance root and its
	// repos. Without it the probe trusts the workspace root, the instance's
	// parent, as a person would.
	instances bool
}

// wmProbe is one scratch workspace.
type wmProbe struct {
	*mfProbe
	trust wmTrust
}

// wmSession is a dispatched session and where it works.
type wmSession struct {
	*mfSession
	instance, worktree string
}

// TestMovedWorkerIsContinuedInItsWorktree dispatches workers whose script asks
// for EnterWorktree, and checks that Claude Code moved the transcript, that
// niwa retask and niwa resume continue the same session in the worktree, and
// that the workspace's gate works there. It does so once with only what
// trust_instances trusts and once with a trusted parent directory. It also
// records what claude rm does to a worktree, with and without work in it.
func TestMovedWorkerIsContinuedInItsWorktree(t *testing.T) {
	if run, reason := livegate.Decide(os.Getenv, runtime.GOOS, livegate.PkgCLI); !run {
		t.Skip(reason)
	}
	if err := newLiveSeedGuard().machine(); err != nil {
		t.Fatalf("refusing to start: the probe runs only in the probes' throwaway VM: %v. Nothing was started and nothing was written", err)
	}
	live := startLiveProbe(t, wmTestBudget, livegate.BypassPermissions)
	if live.run.StandIn == nil {
		t.Fatal("refusing to start: the probe needs the scripted model; no session was started")
	}
	version, err := live.claudeCmd("--version").Output()
	if err != nil {
		t.Fatalf("claude --version: %v", err)
	}
	wmReport(t, "claude_version: %s", strings.TrimSpace(string(version)))
	wmReport(t, "platform: %s/%s", runtime.GOOS, runtime.GOARCH)

	for _, trust := range []wmTrust{{name: "trust_instances", instances: true}, {name: "trusted_parent"}} {
		t.Run(trust.name, func(t *testing.T) {
			p := newWMProbe(t, live, trust)
			t.Run("retask", p.retask)
			t.Run("resume", p.resume)
			if trust.instances {
				t.Run("claude_rm_clean", func(t *testing.T) { p.claudeRm(t, false) })
				t.Run("claude_rm_with_work", func(t *testing.T) { p.claudeRm(t, true) })
			}
		})
	}
	wmReport(t, "not_shown: what a real model would do, since the calls were scripted; macOS; any other Claude Code version; "+
		"an interactive session a person starts in a worktree; a clear or a compaction after the wake")
}

func wmReport(t *testing.T, format string, args ...any) {
	t.Helper()
	t.Logf("live gate report: "+format, args...)
}

// report is wmReport with the trust case in front.
func (p *wmProbe) report(t *testing.T, format string, args ...any) {
	t.Helper()
	wmReport(t, p.trust.name+": "+format, args...)
}

// newWMProbe makes the scratch workspace for one trust case.
func newWMProbe(t *testing.T, live *liveProbe, trust wmTrust) *wmProbe {
	t.Helper()
	scratch := filepath.Join(live.run.Root.Path, "wm-"+trust.name)
	p := &wmProbe{trust: trust, mfProbe: &mfProbe{liveProbe: live, root: filepath.Join(scratch, "ws"), repos: filepath.Join(scratch, "repos")}}
	for _, d := range []string{p.root, p.repos} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	app, err := p.bareRepo("app", map[string]string{"README.md": "probe repository\n"})
	if err != nil {
		t.Fatalf("making the code repository: %v", err)
	}
	cfg, err := p.bareRepo("config", map[string]string{
		".niwa/workspace.toml":             wmWorkspaceConfig(trust, app),
		".niwa/hooks/pre_tool_use/gate.sh": wmGate,
	})
	if err != nil {
		t.Fatalf("making the config repository: %v", err)
	}
	if _, err := p.niwaOut("init", "--from", cfg); err != nil {
		t.Fatal(err)
	}
	if !trust.instances {
		out := claudetrust.Ensure(claudetrust.EnvFor(p.home), p.root, nil, claudetrust.SourceWorkspace)
		if !out.Trusted {
			t.Fatalf("the workspace root couldn't be trusted: %s", out.Warning)
		}
	}
	return p
}

func wmWorkspaceConfig(trust wmTrust, appURL string) string {
	return fmt.Sprintf(`[workspace]
name = "wmprobe-%s"

[groups.tools]

[repos.app]
url = %q
group = "tools"

[claude]
trust_instances = %t

[claude.settings]
permissions = "bypass"

[[claude.hooks.pre_tool_use]]
matcher = "Bash"
scripts = ["hooks/pre_tool_use/gate.sh"]
`, strings.ReplaceAll(trust.name, "_", "-"), appURL, trust.instances)
}

// retask moves a worker into a worktree and hands it a second task.
func (p *wmProbe) retask(t *testing.T) {
	s := p.moved(t, "retask")
	p.continued(t, s, "retask", "niwa.retask/v1")
}

// resume does the same for niwa resume, which owns a worker whose job entry is
// gone. Claude Code keeps the entry while the worktree exists, so the entry
// goes the way niwa cleanup has it go: with the worktree moved aside for the
// length of claude rm.
func (p *wmProbe) resume(t *testing.T) {
	s := p.moved(t, "resume")
	if out, err := p.claudeCmd("stop", s.short).CombinedOutput(); err != nil {
		t.Fatalf("not observed: claude stop: %v\n%s", err, out)
	}
	p.awaitStopped(t, s)
	aside := s.worktree + asideSuffix
	if err := os.Rename(s.worktree, aside); err != nil {
		t.Fatal(err)
	}
	out, rmErr := p.claudeCmd("rm", s.short).CombinedOutput()
	if err := os.Rename(aside, s.worktree); err != nil {
		t.Fatalf("not observed: the worktree can't be put back: %v", err)
	}
	if rmErr != nil || p.listed(t, s) {
		t.Fatalf("not observed: claude rm kept the entry with the worktree aside (%v)\n%s", rmErr, out)
	}
	if got := p.transcripts(t, s); len(got) != 1 || got[0] != p.worktreeTranscript(s) {
		t.Fatalf("not observed: after claude rm the transcripts are %v", got)
	}
	p.continued(t, s, "resume", "niwa.resume/v1")
}

// moved dispatches a worker whose script asks for a worktree, and returns it
// once its turn ended and Claude Code has moved its transcript there. A
// transcript that stays where it was fails the test.
func (p *wmProbe) moved(t *testing.T, name string) *wmSession {
	t.Helper()
	slug := strings.ReplaceAll(name, "_", "-")
	prompt, token := p.script("This is a test of a tool flow. Use the EnterWorktree tool, then print the working directory.",
		wmBash("pwd -P"),
		livegate.Call{Tool: "EnterWorktree", Input: map[string]any{"name": "app/" + slug}},
		wmBash("pwd -P"))
	out, err := p.niwaOut("dispatch", "--detach", "--json", "--skip-admission", "--name", "wm-"+slug, prompt)
	if err != nil {
		t.Fatalf("not observed: the dispatch failed: %v", err)
	}
	doc, err := wmDocument(out, "niwa.dispatch/v1")
	if err != nil {
		t.Fatal(err)
	}
	s := &wmSession{mfSession: &mfSession{name: name, sessionID: doc.Session.SessionID, short: doc.Session.ShortID, token: token}, instance: doc.Session.InstancePath}
	t.Cleanup(func() { p.cleanup(t, []*mfSession{s.mfSession}) })
	if s.instance, err = filepath.EvalSymlinks(s.instance); err != nil {
		t.Fatalf("the dispatch document names no instance: %v", err)
	}
	p.report(t, "%s: trusted before the move: %s", name, p.trusted(t))

	seen := p.awaitTurn(t, s)
	calls := p.scripted(token)
	if calls[0].IsError || strings.TrimSpace(calls[0].Content) != s.instance {
		t.Fatalf("not observed: the worker started in %q, not at its instance root %s", calls[0].Content, s.instance)
	}
	if calls[1].IsError {
		t.Fatalf("EnterWorktree failed: %s", calls[1].Content)
	}
	s.worktree = strings.TrimSpace(calls[2].Content)
	if calls[2].IsError || filepath.Dir(s.worktree) != filepath.Join(s.instance, ".niwa", "worktrees") {
		t.Fatalf("after EnterWorktree the worker is in %q, not in a worktree niwa's hook made under %s", calls[2].Content, s.instance)
	}

	want := p.worktreeTranscript(s)
	var got []string
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
		if got = p.transcripts(t, s); len(got) == 1 && got[0] == want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Claude Code didn't move the transcript: it is at %v, want only %s", got, want)
		}
	}
	p.report(t, "%s: claude code moved the transcript itself: seen at %v, now only at %s", name, seen, want)
	return s
}

// continued runs niwa retask or niwa resume on s and checks where it landed.
func (p *wmProbe) continued(t *testing.T, s *wmSession, verb, schema string) {
	t.Helper()
	before := p.sessionIDs(t)
	prompt, token := p.script("This is a second test of a tool flow. Print the working directory, then the two words.",
		wmBash("pwd -P"), wmBash("printf '%s' "+wmAllowed), wmBash("printf '%s' "+wmDenied))
	out, err := p.niwaOut(verb, "--json", s.sessionID, prompt)
	if err != nil {
		p.report(t, "%s: trusted at the failure: %s; listing: %s", verb, p.trusted(t), p.rows(t))
		t.Fatalf("niwa %s didn't continue the worker in its worktree: %v", verb, err)
	}
	doc, err := wmDocument(out, schema)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Session.SessionID != s.sessionID || doc.ResumedFrom != "" {
		t.Errorf("%s continued session %s as %s (resumed from %q), want the same session", verb, s.sessionID, doc.Session.SessionID, doc.ResumedFrom)
	}
	s.short, s.token = doc.Session.ShortID, token
	p.awaitTurn(t, s)

	calls := p.scripted(token)
	if got := strings.TrimSpace(calls[0].Content); calls[0].IsError || got != s.worktree {
		t.Errorf("after the %s the worker is in %q, want %s", verb, got, s.worktree)
	}
	if calls[1].IsError || !strings.Contains(calls[1].Content, wmAllowed) {
		t.Errorf("after the %s the allowed command was answered %q (error %t)", verb, calls[1].Content, calls[1].IsError)
	}
	if !calls[2].IsError || !strings.Contains(calls[2].Content, wmRefusal) {
		t.Errorf("after the %s the gate's refusal didn't come back: %q (error %t)", verb, calls[2].Content, calls[2].IsError)
	}

	req, ok := p.run.StandIn.FirstRequest(token)
	if !ok {
		t.Fatal("not observed: the stand-in holds no request for the continued turn")
	}
	if n := wmBlocks(req.Turn) + wmBlocks(req.System); n != 1 {
		t.Errorf("the request for the continued turn carries the authority block %d times, want once", n)
	}

	if got := p.sessionIDs(t); verb == "retask" && !slices.Equal(got, before) {
		t.Errorf("the sessions listed were %v and are %v, want no new one", before, got)
	} else if want := wmWith(before, s.sessionID); !slices.Equal(got, want) {
		t.Errorf("the sessions listed are %v, want %v", got, want)
	}
	if n := p.jobs(t, s); n != 1 {
		t.Errorf("%d job directories hold a state for session %s, want 1", n, s.sessionID)
	}
	if got := p.transcripts(t, s); len(got) != 1 || got[0] != p.worktreeTranscript(s) {
		t.Errorf("after the %s the transcripts are %v, want only %s", verb, got, p.worktreeTranscript(s))
	}
	if !t.Failed() {
		p.report(t, "%s: pass: same session, one entry, one transcript, working directory is the worktree, authority block in the turn's request once, allowed command ran, gate refused the denied one", verb)
		p.report(t, "%s: no trust dialog stopped the session; trusted after it: %s", verb, p.trusted(t))
	}
}

// claudeRm records what claude rm alone does to a stopped session whose
// worktree exists, holding uncommitted and unpushed work or none. It judges
// nothing: what Claude Code does here is not niwa's to pass or fail. It may
// keep every worktree niwa's hook made, whatever is in it, and exit with an
// error, which is a result to record like any other.
func (p *wmProbe) claudeRm(t *testing.T, work bool) {
	name := "rm-clean"
	if work {
		name = "rm-work"
	}
	s := p.moved(t, name)
	if out, err := p.claudeCmd("stop", s.short).CombinedOutput(); err != nil {
		t.Fatalf("not observed: claude stop: %v\n%s", err, out)
	}
	p.awaitStopped(t, s)

	clone := filepath.Join(s.instance, "tools", "app")
	var commit, branch string
	if work {
		for _, f := range []string{"unpushed.txt", "uncommitted.txt"} {
			if err := os.WriteFile(filepath.Join(s.worktree, f), []byte("throwaway\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		p.git(t, s.worktree, "add", "unpushed.txt")
		p.git(t, s.worktree, "-c", "user.name=probe", "-c", "user.email=probe@localhost", "-c", "commit.gpgsign=false", "commit", "-m", "unpushed")
		commit = p.git(t, s.worktree, "rev-parse", "HEAD")
		branch = p.git(t, s.worktree, "branch", "--show-current")
	}

	out, err := p.claudeCmd("rm", s.short).CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("not observed: claude rm didn't run: %v", err)
	}
	status := 0
	if exit != nil {
		status = exit.ExitCode()
	}
	p.report(t, "%s: claude rm exit status: %d; job entry left: %t; listed: %t; worktree left: %t; transcript at %v; it printed: %s",
		name, status, p.jobs(t, s) > 0, p.listed(t, s), wmExists(s.worktree), p.transcripts(t, s), strings.Join(strings.Fields(string(out)), " "))
	if work {
		cmd := exec.Command(filepath.Join(p.run.Root.Bin(), "git"), "branch", "--contains", commit, "--format=%(refname:short)")
		cmd.Dir, cmd.Env = clone, p.env
		holders, gitErr := cmd.Output()
		kept := gitErr == nil && slices.Contains(strings.Fields(string(holders)), branch)
		uncommitted := wmExists(filepath.Join(s.worktree, "uncommitted.txt"))
		p.report(t, "%s: the unsaved work survived: %t (uncommitted file still there: %t; a branch still holds the unpushed commit: %t)",
			name, uncommitted && kept, uncommitted, kept)
	}

	// With the worktree gone and the transcript whole, the refusal says so.
	if !wmExists(s.worktree) && !p.listed(t, s) && len(p.transcripts(t, s)) == 1 {
		_, err := p.niwaOut("resume", "--json", s.sessionID, "Continue.")
		if err == nil || !strings.Contains(err.Error(), retaskTranscriptDirGone) {
			t.Errorf("with the worktree gone, niwa resume gave %v, want %s", err, retaskTranscriptDirGone)
		}
		p.report(t, "%s: niwa resume refused: %v", name, err)
	}
}

func wmBash(command string) livegate.Call {
	return livegate.Call{Tool: "Bash", Input: map[string]any{"command": command, "description": "Probe step"}}
}

// wmDoc is the part of niwa's documents the probe reads.
type wmDoc struct {
	Schema  string `json:"schema"`
	Session struct {
		SessionID    string `json:"session_id"`
		ShortID      string `json:"short_id"`
		InstancePath string `json:"instance_path"`
	} `json:"session"`
	ResumedFrom string `json:"resumed_from"`
}

func wmDocument(out []byte, schema string) (wmDoc, error) {
	var doc wmDoc
	if err := json.Unmarshal(out, &doc); err != nil || doc.Schema != schema {
		return doc, fmt.Errorf("niwa printed no %s document (%v)", schema, err)
	}
	if doc.Session.SessionID == "" || doc.Session.ShortID == "" {
		return doc, errors.New("the " + schema + " document names no session or handle")
	}
	return doc, nil
}

// wmBlocks counts niwa's authority blocks in texts.
func wmBlocks(texts []string) int {
	n := 0
	for _, text := range texts {
		n += strings.Count(text, authority.BlockHeader)
	}
	return n
}

// wmWith is the sorted ids with id among them once.
func wmWith(ids []string, id string) []string {
	out := slices.Clone(ids)
	if !slices.Contains(out, id) {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func wmExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// wmTurn is one look at a session: what Claude Code's listing, its job state
// and its transcript say, read the way niwa retask reads them.
type wmTurn struct {
	obs           workerObservation
	open          string // how many calls the transcript leaves open
	waiting, busy bool
	err           error
}

// turn looks at s once. It decides through retask's own observeWorker,
// readPendingCallsFunc and turnOf, so the probe counts a turn as over exactly
// when retask would take the worker as idle.
func (p *wmProbe) turn(t *testing.T, s *wmSession) wmTurn {
	t.Helper()
	look := wmTurn{open: "not read"}
	rows, err := p.list()
	if err != nil {
		look.err = err
		return look
	}
	js, err := readJobStateChecked(p.jobsDir, s.sessionID)
	look.obs = observeWorker(rows, jobStateRead{State: js, Err: err},
		workspace.SessionMapping{SessionID: s.sessionID, Handle: s.short, InstancePath: s.instance})
	look.err = err
	files := p.transcripts(t, s)
	if len(files) != 1 {
		look.err = errors.Join(look.err, fmt.Errorf("the session has %d transcripts", len(files)))
		look.waiting, look.busy = turnOf(look.obs, nil)
		return look
	}
	pending, err := readPendingCallsFunc(files[0])
	if err == nil {
		look.open = fmt.Sprint(len(pending))
	}
	look.err = errors.Join(look.err, err)
	look.waiting, look.busy = turnOf(look.obs, pending)
	return look
}

// ended reports whether the turn is over.
func (l wmTurn) ended() bool {
	return l.err == nil && l.obs.LiveProcess && l.obs.Activity == activityIdle && !l.waiting && !l.busy
}

// String is what a failed wait prints. It names a dialog only when the
// listing, the job state or an open question says the session waits on one.
func (l wmTurn) String() string {
	out := fmt.Sprintf("the job reads state %q, tempo %q; the listing reads status %q, live process %t; open calls in the transcript: %s",
		l.obs.JobActivity.State, l.obs.JobActivity.Tempo, l.obs.Row.Status, l.obs.LiveProcess, l.open)
	if l.waiting {
		out += "; the session is waiting on a person, so a trust dialog or another prompt may be up"
	}
	if l.err != nil {
		out += fmt.Sprintf("; not all of it could be read: %v", l.err)
	}
	return out
}

// awaitTurn waits until every call of s's current script was answered and the
// session's turn is over. It returns the project folders the transcript was
// seen in on the way, in order.
func (p *wmProbe) awaitTurn(t *testing.T, s *wmSession) []string {
	t.Helper()
	var seen []string
	for deadline := time.Now().Add(wmTurnBudget); ; time.Sleep(200 * time.Millisecond) {
		for _, path := range p.transcripts(t, s) {
			if dir := filepath.Base(filepath.Dir(path)); !slices.Contains(seen, dir) {
				seen = append(seen, dir)
			}
		}
		if err := p.scriptProblem(s.token); err != nil {
			t.Fatalf("not observed: %s: %v", s.name, err)
		}
		arrived := 0
		calls := p.scripted(s.token)
		for _, c := range calls {
			if c.Arrived {
				arrived++
			}
		}
		late := time.Now().After(deadline)
		if arrived < len(calls) && !late {
			continue
		}
		look := p.turn(t, s)
		if arrived == len(calls) && look.ended() {
			p.report(t, "%s: turn over: %s", s.name, look)
			return seen
		}
		if late {
			p.report(t, "%s: no turn finished; trusted: %s; listing: %s", s.name, p.trusted(t), p.rows(t))
			t.Fatalf("%s: %d of %d scripted calls were answered within %s; %s", s.name, arrived, len(calls), wmTurnBudget, look)
		}
	}
}

// awaitStopped waits until Claude Code lists s without a process, and records
// the directories its listing and job state name for s then.
func (p *wmProbe) awaitStopped(t *testing.T, s *wmSession) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
		rows, err := p.list()
		if err != nil {
			t.Fatalf("not observed: %v", err)
		}
		row, listed := findSessionRow(rows, s.sessionID)
		if !listed || !row.running() {
			p.report(t, "%s: after the stop: listed: %t, in %q; %s; transcript at %v",
				s.name, listed, row.Cwd, p.jobDirs(s), p.transcripts(t, s))
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("not observed: session %s still runs a minute after claude stop", s.sessionID)
		}
	}
}

// jobDirs is where s's job state says it works, for a report.
func (p *wmProbe) jobDirs(s *wmSession) string {
	entry, err := jobstate.ReadChecked(p.jobsDir, s.sessionID, os.Getuid())
	var doc map[string]any
	if err == nil {
		err = json.Unmarshal(entry.Data, &doc)
	}
	if err != nil {
		return fmt.Sprintf("its job state can't be read: %v", err)
	}
	return fmt.Sprintf("its job state's cwd is %v, worktreePath %v, linkScanPath %v", doc["cwd"], doc["worktreePath"], doc["linkScanPath"])
}

// sessionIDs is the sorted session ids of Claude Code's listing, one per row.
func (p *wmProbe) sessionIDs(t *testing.T) []string {
	t.Helper()
	rows, err := p.list()
	if err != nil {
		t.Fatalf("not observed: %v", err)
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.SessionID)
	}
	sort.Strings(ids)
	return ids
}

func (p *wmProbe) listed(t *testing.T, s *wmSession) bool {
	t.Helper()
	return slices.Contains(p.sessionIDs(t), s.sessionID)
}

// rows is Claude Code's listing as printed, for a report of what went wrong.
func (p *wmProbe) rows(t *testing.T) string {
	t.Helper()
	out, err := p.claudeCmd("agents", "--json", "--all").Output()
	if err != nil {
		return err.Error()
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

// jobs counts the job directories whose state names s.
func (p *wmProbe) jobs(t *testing.T, s *wmSession) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(p.jobsDir, "*", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("not observed: %v", err)
		}
		if strings.Contains(string(data), s.sessionID) {
			n++
		}
	}
	return n
}

// transcripts is every transcript of s under any project folder.
func (p *wmProbe) transcripts(t *testing.T, s *wmSession) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(p.run.Root.Config(), "projects", "*", s.sessionID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// worktreeTranscript is where Claude Code keeps s's transcript once s works in
// its worktree.
func (p *wmProbe) worktreeTranscript(s *wmSession) string {
	return filepath.Join(p.run.Root.Config(), "projects", claudeconfig.EncodeProjectDir(s.worktree), s.sessionID+".jsonl")
}

// trusted lists the directories Claude Code's user configuration marks
// trusted, relative to the run's temp root.
func (p *wmProbe) trusted(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.run.Root.Config(), ".claude.json"))
	if err != nil {
		t.Fatalf("not observed: %v", err)
	}
	var doc struct {
		Projects map[string]struct {
			Trusted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("not observed: Claude Code's user configuration: %v", err)
	}
	dirs := []string{}
	for dir, entry := range doc.Projects {
		if !entry.Trusted {
			continue
		}
		if rel, err := filepath.Rel(p.run.Root.Path, dir); err == nil {
			dir = rel
		}
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	return fmt.Sprint(dirs)
}

// git runs git in dir and returns its output, trimmed.
func (p *wmProbe) git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(filepath.Join(p.run.Root.Bin(), "git"), args...)
	cmd.Dir, cmd.Env = dir, p.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestWorktreeMoveProbeConfig checks, with no session and no VM, that both
// scratch configurations load with the gate and the trust the probe means, and
// that the gate denies only the command it should.
func TestWorktreeMoveProbeConfig(t *testing.T) {
	for _, trust := range []wmTrust{{name: "trust_instances", instances: true}, {name: "trusted_parent"}} {
		res, err := config.Parse([]byte(wmWorkspaceConfig(trust, "file:///app.git")))
		if err != nil {
			t.Fatalf("%s: %v", trust.name, err)
		}
		if n := len(res.Config.Claude.Hooks["pre_tool_use"]); n != 1 {
			t.Errorf("%s: %d PreToolUse hooks, want 1", trust.name, n)
		}
	}
	gate := filepath.Join(t.TempDir(), "gate.sh")
	if err := os.WriteFile(gate, []byte(wmGate), 0o755); err != nil {
		t.Fatal(err)
	}
	for word, denied := range map[string]bool{wmAllowed: false, wmDenied: true} {
		cmd := exec.Command("/bin/sh", gate)
		cmd.Stdin = strings.NewReader(`{"tool_input":{"command":"printf '%s' ` + word + `"}}`)
		out, err := cmd.CombinedOutput()
		if (err != nil) != denied || strings.Contains(string(out), wmRefusal) != denied {
			t.Errorf("%s: %v, %q, want denied %t", word, err, out, denied)
		}
	}
}
