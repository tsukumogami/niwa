package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/reviewdraft"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The sessions of a callerWorld besides callerSessionID and
// forgedTargetSessionID, which dispatch started with a caller key each.
const (
	keylessSessionID = "d4d4d4d4-4444-4444-8444-d4d4d4d4d4d4" // dispatched before caller keys
	reviewSessionID  = "e5e5e5e5-5555-4555-8555-e5e5e5e5e5e5" // a niwa watch review's own
	hookedSessionID  = "b6b6b6b6-6666-4666-8666-b6b6b6b6b6b6" // provisioned by the hook
	chatSessionID    = "c7c7c7c7-7777-4777-8777-c7c7c7c7c7c7" // a person's own chat
	keylessDispatch  = "8a8a8a8a-8a8a-4a8a-8a8a-8a8a8a8a8a8a"
)

// unknownTestKey has the form dispatch mints and matches no mapping.
var unknownTestKey = strings.Repeat("d", 64)

// callerWorld is a workspace with one instance of each kind a caller can
// stand in, and every session's records already written.
type callerWorld struct {
	root     string
	at       map[string]string // place name to directory
	records  map[string]string // record name to CLAUDE_JOB_DIR value
	pids     map[string]int    // process name to the pid whose record names it
	sessions string            // Claude Code's sessions directory
}

func newCallerWorld(t *testing.T) callerWorld {
	t.Helper()
	root := setupDispatchWorkspace(t)
	other := twoDispatchedSessions(t, root)
	w := callerWorld{root: root, sessions: filepath.Join(t.TempDir(), "sessions"), pids: map[string]int{"none": 0, "unreadable": 0}}

	rec, err := authority.Resolve(authority.Policy{}, authority.Request{})
	if err != nil {
		t.Fatal(err)
	}
	rec.DispatchID = keylessDispatch
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteAuthorityCopy(root, rec); err != nil {
		t.Fatal(err)
	}
	own := rec
	own.DispatchID = parentDispatchID
	if err := workspace.WriteAuthorityCopy(root, own); err != nil {
		t.Fatal(err)
	}
	w.at = map[string]string{
		"root":    root,
		"own":     filepath.Join(root, "test-ws-caller"),
		"other":   other,
		"keyless": installedInstance(t, root, "test-ws-keyless", string(b)),
		"review":  installedInstance(t, root, "test-ws-review", ""),
		"hooked":  installedInstance(t, root, "test-ws-hooked", ""),
		"plain":   installedInstance(t, root, "test-ws-plain", ""),
	}
	for _, m := range []workspace.SessionMapping{
		{SessionID: keylessSessionID, InstancePath: w.at["keyless"], Origin: workspace.MappingOriginDispatch, DispatchID: keylessDispatch, Ephemeral: true},
		{SessionID: reviewSessionID, InstancePath: w.at["review"], Origin: workspace.MappingOriginWatch},
		{SessionID: hookedSessionID, InstancePath: w.at["hooked"]},
	} {
		m.InstanceName = filepath.Base(m.InstancePath)
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID: keylessDispatch, SessionID: keylessSessionID, Agent: string(agent.AgentClaude), InstanceName: "test-ws-keyless",
		WrittenAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(w.sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	pid := 7100
	process := func(name, session string) {
		pid++
		w.pids[name] = pid
		if session == "" {
			return
		}
		body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/somewhere","kind":"interactive","procStart":%q}`, pid, session, callerplace.StubRecordProcStart())
		if err := os.WriteFile(filepath.Join(w.sessions, fmt.Sprintf("%d.json", pid)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.records = map[string]string{
		"":          "",
		"forged":    forgedRecordDir(t, callerSessionID, w.at["own"]),
		"missing":   filepath.Join(testCallerRecordsRoot(t), "job-gone"),
		"resumed":   resumedRecordDir(t, callerSessionID, resumedSessionID, w.at["own"]),
		"unrelated": callerRecordDir(t, otherChatSessionID, root),

		"keyless resumed": resumedRecordDir(t, keylessSessionID, resumedSessionID, w.at["keyless"]),
	}
	for name, id := range map[string]string{"own": callerSessionID, "other": forgedTargetSessionID, "keyless": keylessSessionID, "review": reviewSessionID, "hooked": hookedSessionID, "chat": chatSessionID} {
		w.records[name] = callerRecordDir(t, id, root)
		process(name, id)
	}
	process("resumed", resumedSessionID)
	process("no record", "")
	process("no start", "")
	body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/somewhere","kind":"interactive"}`, pid, callerSessionID)
	if err := os.WriteFile(filepath.Join(w.sessions, fmt.Sprintf("%d.json", pid)), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return w
}

// otherChatSessionID is a chat no test calls from.
const otherChatSessionID = "c8c8c8c8-8888-4888-8888-c8c8c8c8c8c8"

// caller is one caller of niwa watch decide or niwa watch review: where it
// stands and everything niwa can read about it.
type caller struct {
	at         string // callerWorld.at
	marker     bool   // CLAUDECODE
	session    string // CLAUDE_CODE_SESSION_ID
	key        string // NIWA_CALLER_KEY
	record     string // callerWorld.records, CLAUDE_JOB_DIR
	process    string // callerWorld.pids: the claude process above niwa; "" is none
	noTerminal bool
}

func (c caller) String() string {
	return fmt.Sprintf("at=%s marker=%v session=%.4s key=%.4s record=%s process=%s noTerminal=%v", c.at, c.marker, c.session, c.key, c.record, c.process, c.noTerminal)
}

// become makes this test process the caller c.
func (w callerWorld) become(t *testing.T, c caller) (cwd string) {
	t.Helper()
	plainTerminalEnv(t)
	set := func(name, value string) {
		t.Setenv(name, value)
		if value == "" {
			os.Unsetenv(name)
		}
	}
	set(config.CallerKeyEnv, c.key)
	set("CLAUDE_CODE_SESSION_ID", c.session)
	set("CLAUDE_JOB_DIR", w.records[c.record])
	if c.marker {
		set("CLAUDECODE", "1")
	}
	process := c.process
	if process == "" {
		process = "none"
	}
	pid, ok := w.pids[process]
	if !ok {
		t.Fatalf("no process %q", process)
	}
	anc := callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
	switch {
	case process == "unreadable":
		anc = callerplace.AncestryVerdict{Verdict: callerplace.AncestryUnknown, Detail: "process 12 can't be read"}
	case pid > 0:
		anc = callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: fmt.Sprintf("process %d is claude", pid)}
	}
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict { return anc }))
	t.Cleanup(callerplace.StubSessionRecord(pid, w.sessions))
	if c.noTerminal {
		noTerminal(t)
	}
	return w.at[c.at]
}

// The answers settled gives besides a session id.
const (
	asDeveloper = "the developer"
	asRefused   = "refused"
)

// settled names who niwa took the caller for: the developer, a session, the
// reason a caller that decides nothing gets, or refused for an error.
func settled(ans decideCallerAnswer, err error) string {
	switch {
	case err != nil:
		return asRefused
	case ans.State == authority.StateNotDispatched && ans.Reason == authority.ReasonNoMapping:
		return asDeveloper
	case ans.State == authority.StateBound:
		return ans.SessionID
	case ans.Reason != "":
		return ans.Reason
	}
	return string(ans.State)
}

// TestDecideCallerPeople: a person at a terminal is the developer at the
// workspace root and inside an instance. So is a person's own chat, except an
// interactive one at the root, which has no session record there to check.
func TestDecideCallerPeople(t *testing.T) {
	w := newCallerWorld(t)
	for _, tc := range []struct {
		name string
		c    caller
		want string
	}{
		{"a terminal at the root", caller{at: "root"}, asDeveloper},
		{"a terminal in an instance nothing dispatched", caller{at: "plain"}, asDeveloper},
		{"a terminal in a dispatched instance", caller{at: "own"}, asDeveloper},
		{"a background chat in an instance", caller{at: "plain", marker: true, session: chatSessionID, record: "chat", process: "chat"}, asDeveloper},
		{"an interactive chat in an instance", caller{at: "plain", marker: true, session: chatSessionID, process: "chat"}, asDeveloper},
		{"an interactive chat in a dispatched instance", caller{at: "own", marker: true, session: chatSessionID, process: "chat"}, asDeveloper},
		{"a background chat at the root", caller{at: "root", marker: true, session: chatSessionID, record: "chat", process: "chat"}, asDeveloper},
		{"an interactive chat at the root", caller{at: "root", marker: true, session: chatSessionID, process: "chat"}, asRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ans, err := realDecideCallerAuthority(w.root, w.become(t, tc.c))
			if got := settled(ans, err); got != tc.want {
				t.Fatalf("settled as %s (%v), want %s", got, err, tc.want)
			}
		})
	}
}

// TestDecideCallerScheduled: a caller with no terminal is the developer only
// when the account's machine config lists watch decide, at the workspace
// root and inside an instance.
func TestDecideCallerScheduled(t *testing.T) {
	w := newCallerWorld(t)
	for _, at := range []string{"root", "plain"} {
		for _, tc := range []struct {
			name, machine, want string
		}{
			{"listed", "[global]\nunattended_person_commands = [\"watch decide\"]\n", asDeveloper},
			{"not listed", "[global]\n", asRefused},
		} {
			t.Run(at+" "+tc.name, func(t *testing.T) {
				unattendedMachine(t, tc.machine)
				ans, err := realDecideCallerAuthority(w.root, w.become(t, caller{at: at, noTerminal: true}))
				if got := settled(ans, err); got != tc.want {
					t.Fatalf("settled as %s (%v), want %s", got, err, tc.want)
				}
			})
		}
	}
}

// TestDecideCallerSessions: a session is settled as itself when what niwa
// reads about it agrees, at the root and inside its instance, and the
// eligible coordinator among them decides.
func TestDecideCallerSessions(t *testing.T) {
	w := newCallerWorld(t)
	for _, tc := range []struct {
		name string
		c    caller
		want string
	}{
		{"by its key at the root", caller{at: "root", marker: true, session: callerSessionID, key: callerTestKey, record: "own"}, callerSessionID},
		{"by its key in its instance", caller{at: "own", marker: true, session: callerSessionID, key: callerTestKey, record: "own"}, callerSessionID},
		{"by its key and variable in its instance", caller{at: "own", session: callerSessionID, key: callerTestKey}, callerSessionID},
		{"started before keys, at the root", caller{at: "root", marker: true, session: keylessSessionID, record: "keyless", process: "keyless"}, keylessSessionID},
		{"started before keys, in its instance", caller{at: "keyless", marker: true, session: keylessSessionID, record: "keyless", process: "keyless"}, keylessSessionID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ans, err := realDecideCallerAuthority(w.root, w.become(t, tc.c))
			if got := settled(ans, err); got != tc.want {
				t.Fatalf("settled as %s (%v), want %s", got, err, tc.want)
			}
			who, err := classifyDecideCaller(ans, err, &watch.EligibleCoordinator{SessionID: tc.want, DispatchID: parentDispatchID})
			if err != nil || who.Coordinator == nil {
				t.Fatalf("the eligible coordinator is refused: %v", err)
			}
		})
	}
	// Resumed sessions carry the new id beside the one their mapping names.
	for _, c := range []caller{
		{at: "root", marker: true, session: resumedSessionID, key: callerTestKey, record: "resumed"},
		{at: "root", marker: true, session: resumedSessionID, record: "resumed", process: "resumed"},
		{at: "own", marker: true, session: resumedSessionID, key: callerTestKey, record: "resumed"},
		{at: "own", marker: true, session: resumedSessionID, record: "resumed", process: "resumed"},
		{at: "root", marker: true, session: resumedSessionID, record: "keyless resumed", process: "resumed"},
		{at: "keyless", marker: true, session: resumedSessionID, record: "keyless resumed", process: "resumed"},
	} {
		t.Run("resumed "+c.String(), func(t *testing.T) {
			ans, err := realDecideCallerAuthority(w.root, w.become(t, c))
			if err != nil || ans.State != authority.StateBound {
				t.Fatalf("a resumed session is settled as %s (%v)", settled(ans, err), err)
			}
		})
	}
}

// TestUnsettledCallersAreToldWhy: decide and niwa watch review refuse a caller
// niwa can't settle, and the whole line each prints says why and that the
// command works from a plain terminal.
func TestUnsettledCallersAreToldWhy(t *testing.T) {
	realCallerCheck(t)
	w := newCallerWorld(t)
	unattendedMachine(t, "[global]\n")
	for _, tc := range []struct {
		name string
		c    caller
		says string
	}{
		{"no key, record or process names the session, in an instance", caller{at: "own", session: callerSessionID}, "no caller key, session record or agent process shows"},
		{"no terminal and an agent process, at the root", caller{at: "root", process: "own", noTerminal: true}, "is claude"},
		{"no terminal and an agent process, in an instance", caller{at: "plain", process: "own", noTerminal: true}, "is claude"},
		{"no terminal and processes that can't be read, at the root", caller{at: "root", process: "unreadable", noTerminal: true}, "process 12 can't be read"},
		{"no terminal and processes that can't be read, in an instance", caller{at: "plain", process: "unreadable", noTerminal: true}, "process 12 can't be read"},
		{"no terminal and a key that names no session, at the root", caller{at: "root", key: unknownTestKey, noTerminal: true}, "caller key"},
		{"no terminal and a session variable, in an instance", caller{at: "plain", session: chatSessionID, noTerminal: true}, "no controlling terminal"},
		{"no terminal and a session variable, at the root", caller{at: "root", session: chatSessionID, noTerminal: true}, "no controlling terminal"},
		{"an agent process and no variables, at the root", caller{at: "root", process: "own"}, "is claude"},
		{"an agent process and no variables, in an instance", caller{at: "own", process: "own"}, "is claude"},
		{"no variables and processes that can't be read, at the root", caller{at: "root", process: "unreadable"}, "process 12 can't be read"},
		{"no variables and processes that can't be read, in an instance", caller{at: "own", process: "unreadable"}, "process 12 can't be read"},
		{"a key dispatch doesn't mint, at the root", caller{at: "root", marker: true, session: callerSessionID, key: "short", record: "own"}, "caller key"},
		{"the key names no session, at the root", caller{at: "root", marker: true, session: callerSessionID, key: unknownTestKey, record: "own"}, "caller key"},
		{"the key and the record name different sessions, in an instance", caller{at: "own", marker: true, key: callerTestKey, record: "unrelated"}, "caller key"},
		{"resumed, started before keys and no claude process, at the root", caller{at: "root", marker: true, session: resumedSessionID, record: "keyless resumed"}, "no claude process"},
		{"resumed, started before keys and no claude process, in its instance", caller{at: "keyless", marker: true, session: resumedSessionID, record: "keyless resumed"}, "no claude process"},
		{"the key names another session, in an instance", caller{at: "own", marker: true, session: callerSessionID, key: otherTestKey, record: "own"}, "caller key"},
		{"the key names a session and the variable a chat", caller{at: "own", marker: true, session: chatSessionID, key: callerTestKey}, "caller key"},
		{"the key names no session, in an instance", caller{at: "own", marker: true, session: callerSessionID, key: unknownTestKey, record: "own"}, "caller key"},
		{"the record names another session, in an instance", caller{at: "own", marker: true, session: callerSessionID, record: "unrelated", process: "own"}, "don't agree"},
		{"the record is outside the agent's own, in an instance", caller{at: "own", marker: true, session: callerSessionID, record: "forged", process: "own"}, "don't agree"},
		{"the record is gone, in an instance", caller{at: "own", marker: true, session: callerSessionID, record: "missing", process: "own"}, "don't agree"},
		{"another session's process, in an instance", caller{at: "own", marker: true, session: callerSessionID, record: "own", process: "other"}, "another session"},
		{"another session's process, at the root", caller{at: "root", marker: true, session: callerSessionID, record: "own", process: "other"}, "another session"},
		{"no claude process, in an instance", caller{at: "own", marker: true, session: callerSessionID, record: "own"}, "no claude process"},
		{"no claude process, at the root", caller{at: "root", marker: true, session: callerSessionID, record: "own"}, "no claude process"},
		{"an interactive chat at the root", caller{at: "root", marker: true, session: chatSessionID, process: "chat"}, "no session record"},
		{"a process with no record, in an instance", caller{at: "own", marker: true, session: callerSessionID, record: "own", process: "no record"}, "no claude process"},
		{"a process whose record has no start, in an instance", caller{at: "own", marker: true, session: callerSessionID, record: "own", process: "no start"}, "has no procStart field"},
		{"a key and no session id, in an instance", caller{at: "own", marker: true, key: callerTestKey}, "whose id niwa can't read"},
		{"processes that can't be read, in an instance", caller{at: "own", marker: true, session: callerSessionID, record: "own", process: "unreadable"}, "process 12 can't be read"},
		{"processes that can't be read, at the root", caller{at: "root", marker: true, session: callerSessionID, record: "own", process: "unreadable"}, "process 12 can't be read"},
		{"a chat whose processes can't be read, in an instance", caller{at: "plain", marker: true, session: chatSessionID, process: "unreadable"}, "process 12 can't be read"},
		{"a chat whose processes can't be read, at the root", caller{at: "root", marker: true, session: chatSessionID, record: "chat", process: "unreadable"}, "process 12 can't be read"},
		{"a chat under another session's process, in an instance", caller{at: "own", marker: true, session: chatSessionID, process: "own"}, "another session"},
		{"a chat under another session's process, at the root", caller{at: "root", marker: true, session: chatSessionID, record: "chat", process: "own"}, "another session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cwd := w.become(t, tc.c)
			ans, err := realDecideCallerAuthority(w.root, cwd)
			if err == nil {
				t.Fatalf("settled as %s, want a refusal", settled(ans, err))
			}
			_, err = classifyDecideCaller(ans, err, &watch.EligibleCoordinator{SessionID: callerSessionID, DispatchID: parentDispatchID})
			if decideWord(err) != decideNotEligible {
				t.Fatalf("decide's answer is %v, want not-eligible", err)
			}
			toldWhy(t, err, "niwa watch decide: not-eligible: ", tc.says, "decide works from a plain terminal outside any agent session")
			err = refuseStagedReviewCaller([]string{w.root}, cwd)
			refused(t, err, clidoc.ReasonCallerUnplaced)
			toldWhy(t, err, "niwa: error: ", tc.says, reviewWorksFrom, draftFromAChat)
		})
	}
}

// TestSettledCallersAreToldWhereToDecide: a caller niwa can place, but that
// may not decide, is told where decide works.
func TestSettledCallersAreToldWhereToDecide(t *testing.T) {
	coord := &watch.EligibleCoordinator{SessionID: callerSessionID, DispatchID: parentDispatchID}
	for _, tc := range []struct {
		name  string
		ans   decideCallerAnswer
		coord *watch.EligibleCoordinator
		says  string
	}{
		{"another session than the coordinator", decideCallerAnswer{State: authority.StateBound, SessionID: forgedTargetSessionID}, coord, "isn't the eligible coordinator"},
		{"a session and no coordinator", decideCallerAnswer{State: authority.StateBound, SessionID: callerSessionID}, nil, "a niwa launch started"},
		{"a session whose record can't be used", decideCallerAnswer{State: authority.StateRecordUnusable}, coord, "a niwa launch started"},
		{"a hook-provisioned session", decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonHookMapping}, coord, "provisioned an instance"},
		{"a review's own session", decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonWatchMapping}, coord, "a niwa watch review session"},
		{"any other answer", decideCallerAnswer{State: "unknown"}, coord, "answered unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := classifyDecideCaller(tc.ans, nil, tc.coord)
			if decideWord(err) != decideNotEligible {
				t.Fatalf("decide's answer is %v, want not-eligible", err)
			}
			toldWhy(t, err, "niwa watch decide: not-eligible: ", tc.says, "decide works from a plain terminal outside any agent session")
		})
	}
}

// TestUnreadableStagedCheckSaysWhereToRun: when niwa can't read what rules a
// staged session out, decide and niwa watch review say why. They send the
// caller to a plain terminal only when that would help: a working directory or
// a staged record that can't be read is refused there too.
func TestUnreadableStagedCheckSaysWhereToRun(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root string) (cwd string)
		says  string
		helps bool // a plain terminal gets past it
	}{
		{"ancestors", func(t *testing.T, root string) string {
			decideStagedAncestry = func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: callerplace.AncestryUnknown, Detail: "process 12 can't be read"}
			}
			return root
		}, "process 12 can't be read", true},
		{"working directory", func(t *testing.T, root string) string { return filepath.Join(root, "gone") }, "working directory can't be resolved", false},
		{"staged record", func(t *testing.T, root string) string {
			dir := filepath.Join(root, ".niwa", "watch")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "watch_acme_other_1.json"), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			return root
		}, "watch_acme_other_1 can't be read", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			realCallerCheck(t)
			plainTerminalEnv(t)
			root := setupDispatchWorkspace(t)
			cwd := tc.setup(t, root)
			_, err := decideCallerCheck(root, cwd, nil)
			if decideWord(err) != decideNotEligible {
				t.Fatalf("decide's answer is %v, want not-eligible", err)
			}
			reviewErr := refuseStagedReviewCaller([]string{root}, cwd)
			refused(t, reviewErr, clidoc.ReasonCallerInStagedInstance)
			if tc.helps {
				toldWhy(t, err, "niwa watch decide: not-eligible: ", tc.says, "decide works from a plain terminal outside any agent session")
				toldWhy(t, reviewErr, "niwa: error: ", tc.says, reviewWorksFrom, draftFromAChat)
				return
			}
			toldWhy(t, err, "niwa watch decide: not-eligible: ", tc.says)
			toldWhy(t, reviewErr, "niwa: error: ", tc.says)
			for _, e := range []error{err, reviewErr} {
				if strings.Contains(e.Error(), "plain terminal") {
					t.Errorf("the refusal %q sends the caller to a terminal that is refused too", e)
				}
			}
		})
	}
}

// What niwa watch review's refusal of a caller says to do.
const (
	reviewWorksFrom = "niwa watch review open and edit work from a plain terminal outside any agent session"
	draftFromAChat  = "niwa watch draft <name> still shows a review's draft from a chat"
)

// toldWhy checks the whole line a refusal prints: how it starts, what it has
// to say, and that it carries none of a dispatch's advice.
func toldWhy(t *testing.T, err error, prefix string, says ...string) {
	t.Helper()
	line := err.Error()
	if !strings.HasPrefix(line, prefix) || strings.Contains(line, "\n") {
		t.Errorf("the refusal %q isn't one line starting %q", line, prefix)
	}
	for _, s := range says {
		if !strings.Contains(line, s) {
			t.Errorf("the refusal %q doesn't say %q", line, s)
		}
	}
	if strings.Contains(line, "--grant") {
		t.Errorf("the refusal %q gives a dispatch's advice", line)
	}
}

// realCallerCheck runs the caller checks for real, with no staged session
// above this process.
func realCallerCheck(t *testing.T) {
	t.Helper()
	prevAuth, prevAnc := decideCallerAuthority, decideStagedAncestry
	t.Cleanup(func() { decideCallerAuthority, decideStagedAncestry = prevAuth, prevAnc })
	decideCallerAuthority = realDecideCallerAuthority
	decideStagedAncestry = func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
	}
}

// TestWatchDraftChecksNoCaller: niwa watch draft prints a review's draft to a
// chat niwa watch review refuses, at the workspace root and in an instance.
func TestWatchDraftChecksNoCaller(t *testing.T) {
	realCallerCheck(t)
	w := newCallerWorld(t)
	inst := installedInstance(t, w.root, "test-ws-drafted", "")
	rec := reviewRowRecord(inst)
	writeReviewDraft(t, inst, "Looks good.\n", time.Now())
	if err := watch.SaveStagedRecord(w.root, rec); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"root", "plain"} {
		t.Run(at, func(t *testing.T) {
			cwd := w.become(t, caller{at: at, marker: true, session: chatSessionID, process: "no record"})
			t.Chdir(cwd)
			refused(t, refuseStagedReviewCaller([]string{w.root}, cwd), clidoc.ReasonCallerUnplaced, draftFromAChat)
			out, _, err := runWatchDraftFor(t, false, []string{w.root}, rec.Handle)
			if err != nil || out != "Looks good.\n" {
				t.Fatalf("watch draft printed %q (%v)", out, err)
			}
		})
	}
}

// TestCallerCheckAnswers: who niwa watch decide takes each kind of caller for,
// and whether niwa watch review lets that caller open or edit a draft.
func TestCallerCheckAnswers(t *testing.T) {
	realCallerCheck(t)
	w := newCallerWorld(t)
	unattendedMachine(t, "[global]\n")
	const letIn, refuses = true, false
	for _, tc := range []struct {
		name   string
		c      caller
		decide string
		review bool
	}{
		{"a terminal at the root", caller{at: "root"}, asDeveloper, letIn},
		{"a terminal in an instance", caller{at: "own"}, asDeveloper, letIn},
		{"no terminal and not listed, at the root", caller{at: "root", noTerminal: true}, asRefused, letIn},
		{"no terminal and not listed, in an instance", caller{at: "plain", noTerminal: true}, asRefused, letIn},
		{"an agent process and no variables, at the root", caller{at: "root", process: "own"}, asRefused, refuses},
		{"an agent process and no variables, in an instance", caller{at: "own", process: "own"}, asRefused, refuses},
		{"a background chat at the root", caller{at: "root", marker: true, session: chatSessionID, record: "chat", process: "chat"}, asDeveloper, letIn},
		{"an interactive chat at the root", caller{at: "root", marker: true, session: chatSessionID, process: "chat"}, asRefused, refuses},
		{"an interactive chat in an instance", caller{at: "plain", marker: true, session: chatSessionID, process: "chat"}, asDeveloper, letIn},
		{"a dispatched session at the root", caller{at: "root", marker: true, session: callerSessionID, key: callerTestKey, record: "own"}, callerSessionID, letIn},
		{"a dispatched session in its instance", caller{at: "own", marker: true, session: callerSessionID, key: callerTestKey, record: "own"}, callerSessionID, letIn},
		{"a dispatched session with no key, at the root", caller{at: "root", marker: true, session: keylessSessionID, record: "keyless", process: "keyless"}, keylessSessionID, letIn},
		{"a dispatched session with no key, in its instance", caller{at: "keyless", marker: true, session: keylessSessionID, record: "keyless", process: "keyless"}, keylessSessionID, letIn},
		{"a dispatched session's variable alone", caller{at: "own", session: callerSessionID}, asRefused, refuses},
		{"an unknown key at the root", caller{at: "root", marker: true, session: callerSessionID, key: unknownTestKey, record: "own"}, asRefused, refuses},
		{"an unknown key in an instance", caller{at: "own", marker: true, session: callerSessionID, key: unknownTestKey, record: "own"}, asRefused, refuses},
		{"a session id that isn't one", caller{at: "own", marker: true, session: "not-an-id", process: "own"}, asRefused, refuses},
		{"a hook-provisioned session at the root", caller{at: "root", marker: true, session: hookedSessionID, record: "hooked", process: "hooked"}, authority.ReasonHookMapping, letIn},
		{"a hook-provisioned session in its instance", caller{at: "hooked", marker: true, session: hookedSessionID, record: "hooked", process: "hooked"}, authority.ReasonHookMapping, letIn},
		{"a review's own session at the root", caller{at: "root", marker: true, session: reviewSessionID, record: "review", process: "review"}, authority.ReasonWatchMapping, refuses},
		{"a review's own session in its instance", caller{at: "review", marker: true, session: reviewSessionID, record: "review", process: "review"}, authority.ReasonWatchMapping, refuses},
		{"a review's own session under another process", caller{at: "root", marker: true, session: reviewSessionID, record: "review", process: "own"}, authority.ReasonWatchMapping, refuses},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cwd := w.become(t, tc.c)
			ans, err := realDecideCallerAuthority(w.root, cwd)
			if got := settled(ans, err); got != tc.decide {
				t.Errorf("decide takes the caller for %s (%v), want %s", got, err, tc.decide)
			}
			err = refuseStagedReviewCaller([]string{w.root}, cwd)
			if tc.review == letIn && err != nil {
				t.Errorf("review refuses the caller: %v", err)
			}
			if tc.review == refuses {
				word := clidoc.ReasonCallerUnplaced
				if tc.decide == authority.ReasonWatchMapping {
					word = clidoc.ReasonCallerInStagedInstance
				}
				refused(t, err, word)
				toldWhy(t, err, "niwa: error: ", reviewWorksFrom, draftFromAChat)
			}
		})
	}
}

// TestReviewRefusesACallerThatCantBeSettled: an error from the caller check
// refuses niwa watch review open and edit, with the error in the refusal.
func TestReviewRefusesACallerThatCantBeSettled(t *testing.T) {
	broken := func(string, string) (decideCallerAnswer, error) {
		return decideCallerAnswer{}, errors.New("the caller can't be told")
	}
	t.Run("open", func(t *testing.T) {
		f := setupReviewOpen(t)
		decideCallerAuthority = broken
		_, err := f.open(false)
		refused(t, err, clidoc.ReasonCallerUnplaced, "the caller can't be told", reviewWorksFrom, draftFromAChat)
		if f.stored(t) {
			t.Fatal("captured for a caller niwa can't settle")
		}
	})
	t.Run("edit", func(t *testing.T) {
		f, before := setupReviewEdit(t)
		decideCallerAuthority = broken
		_, err := f.edit(reviewEdit{Stdin: errReader{errors.New("stdin was read")}})
		refused(t, err, clidoc.ReasonCallerUnplaced, "the caller can't be told", reviewWorksFrom, draftFromAChat)
		if f.load(t).Approval().Digest() != before.Digest {
			t.Fatal("the store changed")
		}
	})
}

// TestReviewCallerAcrossWorkspaces: niwa watch review looks in every
// registered workspace. A caller key one of them knows settles the caller
// whichever comes first, a key none knows refuses, and a review's own
// session refuses whichever workspace holds its mapping, key or no key.
func TestReviewCallerAcrossWorkspaces(t *testing.T) {
	realCallerCheck(t)
	w := newCallerWorld(t)
	empty := setupDispatchWorkspace(t)
	broken := setupDispatchWorkspace(t)
	// A sessions path that isn't a directory: the mappings can't be listed.
	if err := os.WriteFile(filepath.Join(broken, ".niwa", "sessions"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	const letIn = ""
	for _, tc := range []struct {
		name  string
		c     caller
		other string
		says  string
	}{
		{"a terminal", caller{at: "root"}, empty, letIn},
		{"a program with no terminal", caller{at: "root", noTerminal: true}, empty, letIn},
		{"a key one knows, at the root", caller{at: "root", marker: true, session: callerSessionID, key: callerTestKey, record: "own"}, empty, letIn},
		{"a key one knows, in its instance", caller{at: "own", marker: true, session: callerSessionID, key: callerTestKey, record: "own"}, empty, letIn},
		{"a key one knows and the other's mappings unreadable", caller{at: "root", marker: true, session: callerSessionID, key: callerTestKey, record: "own"}, broken, "can't tell whether"},
		{"a key neither knows", caller{at: "root", marker: true, session: callerSessionID, key: unknownTestKey, record: "own"}, empty, "caller key"},
		{"a key that isn't one", caller{at: "root", marker: true, session: callerSessionID, key: "short", record: "own"}, empty, "caller key"},
		{"a review's own session", caller{at: "root", marker: true, session: reviewSessionID, record: "review", process: "review"}, empty, "review's own session"},
		{"a review's own session under no claude process", caller{at: "root", marker: true, session: reviewSessionID, record: "review"}, empty, "review's own session"},
		{"a review's own session with a key one knows", caller{at: "root", marker: true, session: reviewSessionID, key: callerTestKey, record: "review"}, empty, "review's own session"},
		{"a review's own session with a key neither knows", caller{at: "root", marker: true, session: reviewSessionID, key: unknownTestKey, record: "review"}, empty, "review's own session"},
	} {
		for i, roots := range [][]string{{w.root, tc.other}, {tc.other, w.root}} {
			t.Run(fmt.Sprintf("%s, order %d", tc.name, i+1), func(t *testing.T) {
				err := refuseStagedReviewCaller(roots, w.become(t, tc.c))
				if tc.says == letIn {
					if err != nil {
						t.Fatalf("refused: %v", err)
					}
					return
				}
				word := clidoc.ReasonCallerUnplaced
				if tc.says == "review's own session" {
					word = clidoc.ReasonCallerInStagedInstance
				}
				refused(t, err, word, tc.says)
			})
		}
	}
}

// TestReviewSaysStagedInAnyWorkspaceOrder: a caller in a staged instance is
// told so whichever registered workspace comes first, when no workspace can
// settle it.
func TestReviewSaysStagedInAnyWorkspaceOrder(t *testing.T) {
	f := setupReviewOpen(t)
	decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
		return decideCallerAnswer{}, errors.New("the caller can't be told")
	}
	other := setupDispatchWorkspace(t)
	for i, roots := range [][]string{{f.root, other}, {other, f.root}} {
		t.Run(fmt.Sprintf("order %d", i+1), func(t *testing.T) {
			refused(t, refuseStagedReviewCaller(roots, f.inst), clidoc.ReasonCallerInStagedInstance, "inside the staged instance")
			refused(t, refuseStagedReviewCaller(roots, other), clidoc.ReasonCallerUnplaced, "the caller can't be told")
		})
	}
}

// TestReviewFromAProgramWithNoTerminal: niwa watch review open and edit run
// for a program marked only by having no terminal, with nothing listed in the
// machine config. decide refuses the same program. An agent above it,
// processes that can't be read and a staged instance each refuse it.
func TestReviewFromAProgramWithNoTerminal(t *testing.T) {
	none := callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
	agentAbove := callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "process 12 is claude"}
	unreadable := callerplace.AncestryVerdict{Verdict: callerplace.AncestryUnknown, Detail: "process 12 can't be read"}
	for _, tc := range []struct {
		name   string
		above  callerplace.AncestryVerdict // agents among the processes above
		staged callerplace.AncestryVerdict // staged sessions among them
		inside bool                        // run from the staged instance
		word   string                      // empty: let through
		says   string
	}{
		{name: "alone", above: none, staged: none},
		{name: "an agent above it", above: agentAbove, staged: none, word: clidoc.ReasonCallerUnplaced, says: "process 12 is claude"},
		{name: "a staged session above it", above: none, staged: agentAbove, word: clidoc.ReasonCallerInStagedInstance, says: "process 12 is claude"},
		{name: "processes that can't be read", above: unreadable, staged: unreadable, word: clidoc.ReasonCallerInStagedInstance, says: "process 12 can't be read"},
		{name: "processes only the agent check can't read", above: unreadable, staged: none, word: clidoc.ReasonCallerUnplaced, says: "process 12 can't be read"},
		{name: "in the staged instance", above: none, staged: none, inside: true, word: clidoc.ReasonCallerInStagedInstance, says: "inside the staged instance"},
	} {
		become := func(t *testing.T, f *openFixture) {
			if err := os.WriteFile(filepath.Join(f.root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"ws\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			prev := unattendedAccountHome
			t.Cleanup(func() { unattendedAccountHome = prev })
			unattendedAccountHome = func() (string, error) { return f.home, nil }
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict { return tc.above }))
			noTerminal(t)
			decideCallerAuthority = realDecideCallerAuthority
			decideStagedAncestry = func() callerplace.AncestryVerdict { return tc.staged }
			if tc.inside {
				chdirTo(t, f.inst)
			}
			if _, err := decideCallerCheck(f.root, f.root, nil); decideWord(err) != decideNotEligible {
				t.Errorf("decide's answer is %v, want not-eligible", err)
			}
		}
		t.Run("open, "+tc.name, func(t *testing.T) {
			f := setupReviewOpen(t)
			become(t, f)
			_, err := f.open(false)
			if tc.word == "" {
				if err != nil || !f.stored(t) {
					t.Fatalf("open captured nothing: %v", err)
				}
				return
			}
			refused(t, err, tc.word, tc.says)
			if f.stored(t) {
				t.Fatal("captured for a refused caller")
			}
		})
		t.Run("edit, "+tc.name, func(t *testing.T) {
			f, before := setupReviewEdit(t)
			become(t, f)
			doc, err := f.edit(reviewEdit{Stdin: strings.NewReader(editedDraft(reviewdraft.VerdictApprove, "Edited."))})
			changed := f.load(t).Approval().Digest() != before.Digest
			if tc.word == "" {
				if err != nil || !changed || doc.Body != "Edited." {
					t.Fatalf("edit stored nothing: %v", err)
				}
				return
			}
			refused(t, err, tc.word, tc.says)
			if changed {
				t.Fatal("the store changed")
			}
		})
	}
}
