//go:build live

package cli

// worktree_move_live_test.go shows where a worker lands when niwa continues it
// after it worked in a worktree, whether or not Claude Code moved its
// transcript there (niwa#1371). Run it inside the probes' VM:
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
	// routes are the ways to move a transcript still worth trying, in order.
	// Nil means all of them failed.
	routes []wmRoute
}

// wmSession is a dispatched session and where it works.
type wmSession struct {
	*mfSession
	instance string
	// worktree is the first worktree it entered. In a moved session it is also
	// the one its transcript has to be in, and second is the other one.
	worktree, second string
	// moved says which of the two cases this is, and transcript where the case
	// needs the transcript to be.
	moved      bool
	transcript string
	// firstToken is in the prompt it was dispatched with.
	firstToken string
}

// worktrees are the worktrees s entered.
func (s *wmSession) worktrees() []string {
	if s.second == "" {
		return []string{s.worktree}
	}
	return []string{s.worktree, s.second}
}

// TestMovedWorkerIsContinuedInItsWorktree dispatches workers that enter a
// worktree and checks that niwa retask and niwa resume continue the same
// session, with its conversation and the workspace's gate, in two cases:
//
//   - moved: Claude Code moved the transcript to the worktree's folder. The
//     session has to continue in that worktree.
//   - stayed: the transcript is still in the instance root's folder. The
//     session continues from there, and retask's task names the worktree.
//
// A case whose transcript isn't where it needs it fails as not reached. The
// moved case runs once with only what trust_instances trusts and once with a
// trusted parent directory. The test also records what claude rm does to the
// worktrees, with and without work in them.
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
			t.Run("moved_retask", func(t *testing.T) { p.retask(t, true) })
			t.Run("moved_resume", func(t *testing.T) { p.resume(t, true) })
			if !trust.instances {
				return
			}
			t.Run("stayed_retask", func(t *testing.T) { p.retask(t, false) })
			t.Run("stayed_resume", func(t *testing.T) { p.resume(t, false) })
			t.Run("moved_claude_rm_clean", func(t *testing.T) { p.claudeRm(t, true, false) })
			t.Run("moved_claude_rm_with_work", func(t *testing.T) { p.claudeRm(t, true, true) })
			t.Run("stayed_claude_rm_with_work", func(t *testing.T) { p.claudeRm(t, false, true) })
		})
	}
	wmReport(t, "not_shown: what a real model would do, since the calls were scripted; macOS; any other Claude Code version; "+
		"an interactive session a person starts in a worktree; a clear or a compaction after the wake; "+
		"a respawned session that carries on by itself, since niwa retask stops and wakes it for its next turn")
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
	p := &wmProbe{
		trust:   trust,
		mfProbe: &mfProbe{liveProbe: live, root: filepath.Join(scratch, "ws"), repos: filepath.Join(scratch, "repos")},
		routes: []wmRoute{
			{name: "niwa retask"},
			{name: "claude respawn, then niwa retask", respawn: true},
		},
	}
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

// retask hands a worker whose turn is over a second task.
func (p *wmProbe) retask(t *testing.T, moved bool) {
	s := p.start(t, "retask", moved)
	p.continued(t, s, "retask", "niwa.retask/v1")
}

// resume does the same for niwa resume, which owns a worker whose job entry is
// gone. Claude Code keeps the entry while the worktree it recorded exists, so
// the entry goes the way niwa cleanup has it go: with the worktrees moved aside
// for the length of claude rm.
func (p *wmProbe) resume(t *testing.T, moved bool) {
	s := p.start(t, "resume", moved)
	p.stop(t, s)
	for _, wt := range s.worktrees() {
		if err := os.Rename(wt, wt+asideSuffix); err != nil {
			t.Fatal(err)
		}
	}
	out, rmErr := p.claudeCmd("rm", s.short).CombinedOutput()
	for _, wt := range s.worktrees() {
		if err := os.Rename(wt+asideSuffix, wt); err != nil {
			t.Fatalf("not observed: the worktree can't be put back: %v", err)
		}
	}
	if rmErr != nil || p.listed(t, s) {
		t.Fatalf("not observed: claude rm kept the entry with the worktrees aside (%v)\n%s", rmErr, out)
	}
	if got := p.transcripts(t, s); len(got) != 1 || got[0] != s.transcript {
		t.Fatalf("not observed: after claude rm the transcripts are %v, want only %s", got, s.transcript)
	}
	p.continued(t, s, "resume", "niwa.resume/v1")
}

// start dispatches a worker and returns it once its turn is over, with its
// transcript in its worktree's folder or still in the instance root's.
func (p *wmProbe) start(t *testing.T, name string, moved bool) *wmSession {
	t.Helper()
	if moved {
		return p.startMoved(t, "moved_"+name)
	}
	return p.startStayed(t, "stayed_"+name)
}

// startStayed has the worker enter a worktree and end its turn there. Its
// transcript is expected to stay in the instance root's folder.
func (p *wmProbe) startStayed(t *testing.T, name string) *wmSession {
	t.Helper()
	s := p.inWorktree(t, name)
	s.transcript = p.transcriptIn(s.instance, s)
	if err := p.reached(t, s, "stayed"); err != nil {
		t.Fatalf("case not reached: %v", err)
	}
	return s
}

// wmRoute is one way to restart an idle worker in its worktree and give it
// another turn.
type wmRoute struct {
	name string
	// respawn runs claude respawn first. Nothing the probe has can prompt a
	// running session, so niwa retask hands over the turn either way, and it
	// stops and wakes the session itself.
	respawn bool
}

// startMoved has the worker enter a worktree, restarts it there, and has it
// leave that worktree, enter a second one and leave that too. Claude Code is
// expected to move the transcript to the first worktree's folder then. The
// probe only restarts the session and asks for the tool calls. Each route
// gets a worker of its own, and once one moved a transcript the later cases
// use only that one. With none that does, the test fails: no case can pass
// without the move.
func (p *wmProbe) startMoved(t *testing.T, name string) *wmSession {
	t.Helper()
	if p.routes == nil {
		t.Fatal("case not reached: no route moved a transcript in an earlier case")
	}
	for i, route := range p.routes {
		session := name
		if i > 0 {
			session = fmt.Sprintf("%s_%d", name, i+1)
		}
		s, err := p.move(t, session, route)
		if err == nil {
			p.report(t, "%s: route that moved the transcript: %s", session, route.name)
			p.routes = []wmRoute{route}
			return s
		}
		p.report(t, "%s: the route %s didn't move the transcript: %v", session, route.name, err)
	}
	p.routes = nil
	t.Fatal("case not reached: Claude Code didn't move the transcript by any route; the reports above say how far each got")
	return nil
}

// move takes one new worker along route.
func (p *wmProbe) move(t *testing.T, name string, route wmRoute) (*wmSession, error) {
	t.Helper()
	s := p.inWorktree(t, name)
	s.moved, s.transcript = true, p.transcriptIn(s.worktree, s)
	p.report(t, "%s: before the restart: %s", name, p.where(t, s))
	if route.respawn {
		out, err := p.claudeCmd("respawn", s.short).CombinedOutput()
		p.report(t, "%s: claude respawn printed: %s", name, strings.Join(strings.Fields(string(out)), " "))
		if err != nil {
			return nil, fmt.Errorf("claude respawn: %w", err)
		}
		if err := p.awaitIdle(t, s); err != nil {
			return nil, err
		}
		p.report(t, "%s: after the respawn, before retask stops it: %s", name, p.where(t, s))
	}

	leave := livegate.Call{Tool: "ExitWorktree", Input: map[string]any{"action": "keep"}}
	prompt, token := p.script("This is the next part of the test of a tool flow. Leave the worktree, enter another one and leave that too.",
		wmBash("pwd -P"),
		leave,
		wmEnter(wmSlug(name)+"-second"),
		wmBash("pwd -P"),
		leave,
		wmBash("pwd -P"))
	out, err := p.niwaOut("retask", "--json", s.sessionID, prompt)
	if err != nil {
		return nil, fmt.Errorf("niwa retask from the instance root: %w", err)
	}
	doc, err := wmDocument(out, "niwa.retask/v1")
	if err != nil {
		return nil, err
	}
	if doc.Session.SessionID != s.sessionID {
		return nil, fmt.Errorf("the restart gave session %s, want %s", doc.Session.SessionID, s.sessionID)
	}
	s.short, s.token = doc.Session.ShortID, token
	p.awaitTurn(t, s)

	calls := p.scripted(token)
	var got []string
	for i, step := range []string{"pwd after the restart", "ExitWorktree", "EnterWorktree", "pwd", "ExitWorktree", "pwd"} {
		got = append(got, fmt.Sprintf("%s: %q (error %t)", step, strings.TrimSpace(calls[i].Content), calls[i].IsError))
	}
	p.report(t, "%s: the turn after the restart: %s", name, strings.Join(got, "; "))
	for _, i := range []int{1, 2, 4} {
		if calls[i].IsError {
			return nil, fmt.Errorf("call %d of the turn after the restart failed: %s; %s", i+1, calls[i].Content, p.where(t, s))
		}
	}
	s.second = strings.TrimSpace(calls[3].Content)
	if !s.isWorktree(s.second) || s.second == s.worktree {
		return nil, fmt.Errorf("the second EnterWorktree led to %q; %s", s.second, p.where(t, s))
	}
	if err := p.reached(t, s, "moved"); err != nil {
		return nil, err
	}
	return s, nil
}

// inWorktree dispatches a worker that enters a worktree, and returns it once
// its turn ended there.
func (p *wmProbe) inWorktree(t *testing.T, name string) *wmSession {
	t.Helper()
	s, calls := p.dispatch(t, name, wmBash("pwd -P"), wmEnter(wmSlug(name)), wmBash("pwd -P"))
	if calls[1].IsError {
		t.Fatalf("case not reached: EnterWorktree failed: %s", calls[1].Content)
	}
	s.worktree = strings.TrimSpace(calls[2].Content)
	if calls[2].IsError || !s.isWorktree(s.worktree) {
		t.Fatalf("case not reached: after EnterWorktree the worker is in %q, not in a worktree niwa's hook made under %s", calls[2].Content, s.instance)
	}
	return s
}

// dispatch starts a worker with the scripted calls and returns it and the
// calls' results once its turn is over.
func (p *wmProbe) dispatch(t *testing.T, name string, script ...livegate.Call) (*wmSession, []livegate.ToolResult) {
	t.Helper()
	prompt, token := p.script("This is a test of a tool flow. Use the worktree tools and print the working directory.", script...)
	out, err := p.niwaOut("dispatch", "--detach", "--json", "--skip-admission", "--name", "wm-"+wmSlug(name), prompt)
	if err != nil {
		t.Fatalf("not observed: the dispatch failed: %v", err)
	}
	doc, err := wmDocument(out, "niwa.dispatch/v1")
	if err != nil {
		t.Fatal(err)
	}
	s := &wmSession{
		mfSession:  &mfSession{name: name, sessionID: doc.Session.SessionID, short: doc.Session.ShortID, token: token},
		instance:   doc.Session.InstancePath,
		firstToken: token,
	}
	t.Cleanup(func() { p.cleanup(t, []*mfSession{s.mfSession}) })
	if s.instance, err = filepath.EvalSymlinks(s.instance); err != nil {
		t.Fatalf("the dispatch document names no instance: %v", err)
	}
	p.report(t, "%s: trusted at the start: %s", name, p.trusted(t))
	seen := p.awaitTurn(t, s)
	p.report(t, "%s: project folders the transcript was seen in: %v", name, seen)
	calls := p.scripted(token)
	if calls[0].IsError || strings.TrimSpace(calls[0].Content) != s.instance {
		t.Fatalf("not observed: the worker started in %q, not at its instance root %s", calls[0].Content, s.instance)
	}
	return s, calls
}

// isWorktree reports whether dir is where niwa's hook makes worktrees for s.
func (s *wmSession) isWorktree(dir string) bool {
	return filepath.Dir(dir) == filepath.Join(s.instance, ".niwa", "worktrees")
}

// reached returns an error unless s has one transcript and it is where the
// case needs it. Either way the result says where Claude Code puts s.
func (p *wmProbe) reached(t *testing.T, s *wmSession, want string) error {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
		if got := p.transcripts(t, s); len(got) == 1 && got[0] == s.transcript {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the transcript should have %s and be only at %s; %s", want, s.transcript, p.where(t, s))
		}
	}
	p.report(t, "%s: the transcript has %s: %s", s.name, want, p.where(t, s))
	return nil
}

// where is everything Claude Code records about where s is: its listing, its
// job state, its transcript's place and the directories the transcript's own
// entries name.
func (p *wmProbe) where(t *testing.T, s *wmSession) string {
	t.Helper()
	listing := "not listed"
	if rows, err := p.list(); err != nil {
		listing = fmt.Sprintf("the listing can't be read: %v", err)
	} else if row, ok := findSessionRow(rows, s.sessionID); ok {
		listing = fmt.Sprintf("listed in %q, running %t", row.Cwd, row.running())
	}
	files := p.transcripts(t, s)
	steps := []string{}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			steps = append(steps, path+" moved while it was looked at")
			continue
		}
		if err != nil {
			t.Fatalf("not observed: %v", err)
		}
		steps = append(steps, wmDirectories(string(data))...)
	}
	return fmt.Sprintf("%s; %s; transcript at %v, with the directory entries [%s]", listing, p.jobDirs(s), files, strings.Join(steps, "; "))
}

// wmDirectories is every change of directory Claude Code recorded in a
// transcript, in order and with repeats left out: the worktree of each
// worktree-state entry with the session's own directory before it, and the
// directory of each relocated entry.
func wmDirectories(transcript string) []string {
	var steps []string
	for _, raw := range strings.Split(transcript, "\n") {
		var entry struct {
			Type         string `json:"type"`
			RelocatedCwd string `json:"relocatedCwd"`
			Worktree     *struct {
				PreEnterOriginalCwd string `json:"preEnterOriginalCwd"`
				WorktreePath        string `json:"worktreePath"`
			} `json:"worktreeSession"`
		}
		if json.Unmarshal([]byte(raw), &entry) != nil {
			continue
		}
		step := ""
		switch {
		case entry.Type == "relocated":
			step = "relocated to " + entry.RelocatedCwd
		case entry.Type == "worktree-state" && entry.Worktree == nil:
			step = "worktree-state with no worktree"
		case entry.Type == "worktree-state":
			step = fmt.Sprintf("worktree-state in %s with preEnterOriginalCwd %s", entry.Worktree.WorktreePath, entry.Worktree.PreEnterOriginalCwd)
		default:
			continue
		}
		if len(steps) == 0 || steps[len(steps)-1] != step {
			steps = append(steps, step)
		}
	}
	return steps
}

// awaitIdle waits until a respawned s runs with no turn open.
func (p *wmProbe) awaitIdle(t *testing.T, s *wmSession) error {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
		look := p.turn(t, s)
		if look.ended() {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the session isn't idle a minute after the respawn: %s; %s", look, p.where(t, s))
		}
	}
}

// wmEnter is an EnterWorktree call for a new worktree of the app repo.
func wmEnter(slug string) livegate.Call {
	return livegate.Call{Tool: "EnterWorktree", Input: map[string]any{"name": "app/" + slug}}
}

// continued runs niwa retask or niwa resume on s and checks that the same
// session goes on, with its conversation and the gate. A moved session has to
// start in its worktree. One whose transcript stayed starts at the instance
// root, unless Claude Code puts it back in the worktree itself.
func (p *wmProbe) continued(t *testing.T, s *wmSession, verb, schema string) {
	t.Helper()
	before := p.sessionIDs(t)
	prompt, token := p.script("This is a second test of a tool flow. Print the working directory, then the two words.",
		wmBash("pwd -P"), wmBash("printf '%s' "+wmAllowed), wmBash("printf '%s' "+wmDenied))
	out, err := p.niwaOut(verb, "--json", s.sessionID, prompt)
	if err != nil {
		p.report(t, "%s: trusted at the failure: %s; listing: %s", s.name, p.trusted(t), p.rows(t))
		t.Fatalf("niwa %s didn't continue the worker: %v", verb, err)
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
	dir := strings.TrimSpace(calls[0].Content)
	p.report(t, "%s: after the %s the worker started in %q; %s", s.name, verb, dir, p.where(t, s))
	if !s.moved && dir == s.worktree {
		p.report(t, "%s: niwa %s started the session at the instance root, where its transcript is, and Claude Code put it back in its worktree: "+
			"an ordinary %s is a restart in a worktree, the first step of the moved case", s.name, verb, verb)
	}
	if calls[0].IsError || dir != s.worktree && (s.moved || dir != s.instance) {
		t.Errorf("after the %s the worker is in %q; its instance is %s and its worktree %s", verb, dir, s.instance, s.worktree)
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
	if !strings.Contains(strings.Join(req.Earlier, "\n"), s.firstToken) {
		t.Errorf("the request for the continued turn doesn't carry the session's first prompt, so the conversation was lost")
	}
	// At the instance root a resumed session's block comes from niwa's hook
	// there, which this probe isn't about, so its count is only recorded.
	blocks := wmBlocks(req.Turn) + wmBlocks(req.System)
	p.report(t, "%s: the request for the continued turn carries the authority block %d times", s.name, blocks)
	if s.moved && blocks != 1 || verb == "retask" && blocks == 0 {
		t.Errorf("the request for the continued turn carries the authority block %d times, want it once", blocks)
	}
	if verb == "retask" {
		named := strings.Contains(strings.Join(req.Turn, "\n"), "you were working in the niwa worktree "+s.worktree+".")
		p.report(t, "%s: the task names the worktree the worker left: %t", s.name, named)
		if !named && dir != s.worktree {
			t.Errorf("the worker was woken in %q and its task doesn't name its worktree %s", dir, s.worktree)
		}
	}

	if got := p.sessionIDs(t); verb == "retask" && !slices.Equal(got, before) {
		t.Errorf("the sessions listed were %v and are %v, want no new one", before, got)
	} else if want := wmWith(before, s.sessionID); !slices.Equal(got, want) {
		t.Errorf("the sessions listed are %v, want %v", got, want)
	}
	if n := p.jobs(t, s); n != 1 {
		t.Errorf("%d job directories hold a state for session %s, want 1", n, s.sessionID)
	}
	got := p.transcripts(t, s)
	if len(got) != 1 || got[0] != s.transcript && (s.moved || got[0] != p.transcriptIn(s.worktree, s)) {
		t.Errorf("after the %s the transcripts are %v, want only %s", verb, got, s.transcript)
	}
	if !t.Failed() {
		p.report(t, "%s: pass: same session, one entry, one transcript, earlier conversation there, allowed command ran, gate refused the denied one", s.name)
		p.report(t, "%s: no trust dialog stopped the session; trusted after it: %s", s.name, p.trusted(t))
	}
}

// claudeRm records what claude rm alone does to a stopped session whose
// worktrees exist, holding uncommitted and unpushed work or none. It judges
// nothing: what Claude Code does here is not niwa's to pass or fail. It may
// keep every worktree niwa's hook made, whatever is in it, and exit with an
// error, which is a result to record like any other.
func (p *wmProbe) claudeRm(t *testing.T, moved, work bool) {
	name := "rm_clean"
	if work {
		name = "rm_work"
	}
	s := p.start(t, name, moved)
	p.stop(t, s)

	clone := filepath.Join(s.instance, "tools", "app")
	type saved struct{ worktree, commit, branch string }
	var works []saved
	if work {
		for _, wt := range s.worktrees() {
			for _, f := range []string{"unpushed.txt", "uncommitted.txt"} {
				if err := os.WriteFile(filepath.Join(wt, f), []byte("throwaway\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			p.git(t, wt, "add", "unpushed.txt")
			p.git(t, wt, "-c", "user.name=probe", "-c", "user.email=probe@localhost", "-c", "commit.gpgsign=false", "commit", "-m", "unpushed")
			works = append(works, saved{wt, p.git(t, wt, "rev-parse", "HEAD"), p.git(t, wt, "branch", "--show-current")})
		}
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
	p.report(t, "%s: claude rm exit status: %d; job entry left: %t; listed: %t; transcript at %v; it printed: %s",
		s.name, status, p.jobs(t, s) > 0, p.listed(t, s), p.transcripts(t, s), strings.Join(strings.Fields(string(out)), " "))
	for _, wt := range s.worktrees() {
		p.report(t, "%s: worktree %s left: %t", s.name, wt, wmExists(wt))
	}
	for _, w := range works {
		cmd := exec.Command(filepath.Join(p.run.Root.Bin(), "git"), "branch", "--contains", w.commit, "--format=%(refname:short)")
		cmd.Dir, cmd.Env = clone, p.env
		holders, gitErr := cmd.Output()
		kept := gitErr == nil && slices.Contains(strings.Fields(string(holders)), w.branch)
		uncommitted := wmExists(filepath.Join(w.worktree, "uncommitted.txt"))
		p.report(t, "%s: the unsaved work in %s survived: %t (uncommitted file still there: %t; a branch still holds the unpushed commit: %t)",
			s.name, w.worktree, uncommitted && kept, uncommitted, kept)
	}

	// With the transcript's worktree gone and the transcript whole, the
	// refusal says so.
	if s.moved && !wmExists(s.worktree) && !p.listed(t, s) && len(p.transcripts(t, s)) == 1 {
		_, err := p.niwaOut("resume", "--json", s.sessionID, "Continue.")
		if err == nil || !strings.Contains(err.Error(), retaskTranscriptDirGone) {
			t.Errorf("with the worktree gone, niwa resume gave %v, want %s", err, retaskTranscriptDirGone)
		}
		p.report(t, "%s: niwa resume refused: %v", s.name, err)
	}
}

// stop stops s with Claude Code's own command.
func (p *wmProbe) stop(t *testing.T, s *wmSession) {
	t.Helper()
	if out, err := p.claudeCmd("stop", s.short).CombinedOutput(); err != nil {
		t.Fatalf("not observed: claude stop: %v\n%s", err, out)
	}
	p.awaitStopped(t, s)
}

// wmSlug is name as a worktree's or a session's name.
func wmSlug(name string) string { return strings.ReplaceAll(name, "_", "-") }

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

// transcriptIn is s's transcript in the project folder of dir.
func (p *wmProbe) transcriptIn(dir string, s *wmSession) string {
	return filepath.Join(p.run.Root.Config(), "projects", claudeconfig.EncodeProjectDir(dir), s.sessionID+".jsonl")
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

// TestWorktreeMoveProbeDirectories checks what the probe reads of a
// transcript's directory entries.
func TestWorktreeMoveProbeDirectories(t *testing.T) {
	got := wmDirectories(strings.Join([]string{
		`{"type":"user","cwd":"/ws/inst"}`,
		`{"type":"worktree-state","worktreeSession":{"originalCwd":"/ws/inst","preEnterOriginalCwd":"/ws/inst","worktreePath":"/ws/inst/a"}}`,
		`{"type":"worktree-state","worktreeSession":{"originalCwd":"/ws/inst","preEnterOriginalCwd":"/ws/inst","worktreePath":"/ws/inst/a"}}`,
		`{"type":"worktree-state","worktreeSession":null}`,
		`{"type":"relocated","relocatedCwd":"/ws/inst/a"}`,
		`{"type":"relo`,
	}, "\n"))
	want := []string{
		"worktree-state in /ws/inst/a with preEnterOriginalCwd /ws/inst",
		"worktree-state with no worktree",
		"relocated to /ws/inst/a",
	}
	if !slices.Equal(got, want) {
		t.Errorf("directory entries %q, want %q", got, want)
	}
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
