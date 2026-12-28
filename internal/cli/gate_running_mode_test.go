package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// seenPayload is a payload for one Bash call in mode that the gate gives a
// verdict on, with extra top-level members.
func seenPayload(t *testing.T, inst, mode string, extra map[string]any) string {
	t.Helper()
	p := map[string]any{
		"session_id": showSessionA, "tool_name": "Bash", "tool_input": map[string]any{"command": "gh pr merge 1"},
		"permission_mode": mode, "cwd": inst,
	}
	for k, v := range extra {
		p[k] = v
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantSeen(t *testing.T, root, what, mode string) {
	t.Helper()
	rec, err := workspace.ReadRunningMode(root, showSessionA)
	if mode == "" {
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: recorded %+v (%v), want nothing", what, rec, err)
		}
		return
	}
	if err != nil || rec.Mode != mode || rec.Unsettled {
		t.Errorf("%s: recorded %+v (%v), want %s", what, rec, err, mode)
	}
}

// wideAfterVerdictLimit gives what the hook writes after the verdict a minute,
// so a busy machine can't cut it off in a test that isn't about the limit.
func wideAfterVerdictLimit(t *testing.T) {
	t.Helper()
	prev := afterVerdictLimit
	afterVerdictLimit = time.Minute
	t.Cleanup(func() { afterVerdictLimit = prev })
}

func TestGateHookKeepsTheSessionsMode(t *testing.T) {
	gateTestEnv(t)
	wideAfterVerdictLimit(t)
	w, inst := gateWorkspace(t, authority.Autonomous)
	for _, tc := range []struct{ mode, want string }{
		{"bypassPermissions", "bypassPermissions"},
		{"default", "default"},
		{"", "default"}, // a payload that names no mode changes nothing
		{"bypassPermissions", "bypassPermissions"},
		{"somethingNew", workspace.RunningModeUnrecognized},
	} {
		hookDoc(t, inst, seenPayload(t, inst, tc.mode, nil))
		wantSeen(t, w.root, "after a call in "+tc.mode, tc.want)
	}
}

// The hook writes only when the mode has changed.
func TestGateHookWritesTheModeOnlyOnChange(t *testing.T) {
	gateTestEnv(t)
	wideAfterVerdictLimit(t)
	w, inst := gateWorkspace(t, authority.Autonomous)
	path := filepath.Join(workspace.RunningModeDir(w.root), showSessionA+".json")
	hookDoc(t, inst, seenPayload(t, inst, "auto", nil))
	first, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	hookDoc(t, inst, seenPayload(t, inst, "auto", nil))
	second, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(first, second) || !first.ModTime().Equal(second.ModTime()) {
		t.Error("the hook wrote a mode that hadn't changed")
	}
}

// A payload that may be a subagent's isn't counted, whatever form agent_id
// has, and the gate decides it as it decides the same call without one.
func TestGateHookLeavesOutASubagentsMode(t *testing.T) {
	gateTestEnv(t)
	wideAfterVerdictLimit(t)
	w, inst := gateWorkspace(t, authority.Autonomous)
	want := hookDoc(t, inst, seenPayload(t, inst, "", nil))
	for name, extra := range map[string]map[string]any{
		"a string":      {"agent_id": "a1b2"},
		"a number":      {"agent_id": 7},
		"an object":     {"agent_id": map[string]any{"id": "a1b2"}},
		"null":          {"agent_id": nil},
		"another case":  {"Agent_ID": "a1b2"},
		"both spelled":  {"agent_id": "a1b2", "AGENT_ID": "c3d4"},
		"an empty text": {"agent_id": ""},
	} {
		got := hookDoc(t, inst, seenPayload(t, inst, "bypassPermissions", extra))
		if got.Verdict != want.Verdict || got.Reason != want.Reason || got.Failure != want.Failure {
			t.Errorf("%s: the verdict is %+v, want %+v", name, got, want)
		}
		wantSeen(t, w.root, name, "")
	}
	hookDoc(t, inst, seenPayload(t, inst, "bypassPermissions", map[string]any{"agent_type": "reviewer"}))
	wantSeen(t, w.root, "agent_type alone, which --agent sets", "bypassPermissions")
}

// An instance no dispatch made keeps no modes, and neither does explain.
func TestGateHookKeepsNoModeOutsideADispatch(t *testing.T) {
	gateTestEnv(t)
	wideAfterVerdictLimit(t)
	w := newShowWorkspace(t, checkPolicy)
	inst := w.instance(t, "ws-1")
	hookDoc(t, inst, seenPayload(t, inst, "default", nil))
	wantSeen(t, w.root, "an instance with no authority record", "")

	w, inst = gateWorkspace(t, authority.Autonomous)
	runGate(t, "", "explain", "-C", inst, "--session", showSessionA, "--command", "gh pr merge 1")
	wantSeen(t, w.root, "gate explain", "")
}

// A record that fails, panics or stalls leaves the verdict alone, and the
// verdict is out before the record is tried.
func TestGateHookRecordNeverChangesTheVerdict(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	want := hookDoc(t, inst, seenPayload(t, inst, "default", nil))
	if want.Verdict != gate.VerdictDeny {
		t.Fatalf("the call is no test of a verdict: %+v", want)
	}
	prev, prevLimit := recordRunningMode, afterVerdictLimit
	t.Cleanup(func() { recordRunningMode, afterVerdictLimit = prev, prevLimit })
	release := make(chan struct{})
	defer close(release)
	for name, record := range map[string]func(string, string, string, time.Time) error{
		"fails":  func(string, string, string, time.Time) error { return errors.New("no space left") },
		"panics": func(string, string, string, time.Time) error { panic("in the store") },
		"stalls": func(string, string, string, time.Time) error { <-release; return nil },
	} {
		t.Run(name, func(t *testing.T) {
			called := make(chan struct{}, 1)
			recordRunningMode = func(root, id, mode string, at time.Time) error {
				called <- struct{}{}
				return record(root, id, mode, at)
			}
			start := time.Now()
			got := hookDoc(t, inst, seenPayload(t, inst, "default", nil))
			if waited := time.Since(start); waited > 20*time.Second {
				t.Errorf("the call was held for %v", waited)
			}
			<-called
			if got.Verdict != want.Verdict || got.Reason != want.Reason || got.Failure != want.Failure {
				t.Errorf("the verdict is %+v, want %+v", got, want)
			}
		})
	}
	t.Run("comes after the verdict", func(t *testing.T) {
		var out bytes.Buffer
		var printed string
		recordRunningMode = func(string, string, string, time.Time) error { printed = out.String(); return nil }
		afterVerdictLimit = time.Minute
		cmd := newGateHookCmd()
		cmd.SetIn(strings.NewReader(seenPayload(t, inst, "default", nil)))
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"-C", inst})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if printed == "" || printed != out.String() {
			t.Errorf("when the record was tried, the hook had printed %q of %q", printed, out.String())
		}
	})
	if prevLimit != 100*time.Millisecond || !strings.Contains(newGateHookCmd().Long, "waits at most 100 ms") {
		t.Errorf("the hook waits %v after the verdict; it and its help should say 100 ms", prevLimit)
	}
}

// The writes given to writeAfterVerdict have one limit in common: two that both
// stall hold the call for one limit, not for two, and a write beside a stalled
// one is still made. It returns when all are done, not when the first is.
func TestGateHookAfterVerdictWritesShareOneLimit(t *testing.T) {
	prev := afterVerdictLimit
	afterVerdictLimit = 3 * time.Second
	t.Cleanup(func() { afterVerdictLimit = prev })
	release := make(chan struct{})
	defer close(release)
	stalled := func() { <-release }

	start := time.Now()
	writeAfterVerdict(stalled, stalled)
	if waited := time.Since(start); waited < afterVerdictLimit || waited >= 2*afterVerdictLimit {
		t.Errorf("two stalled writes held the call for %v, want one limit of %v", waited, afterVerdictLimit)
	}

	afterVerdictLimit = prev
	made := make(chan struct{})
	writeAfterVerdict(stalled, func() { close(made) })
	select {
	case <-made:
	case <-time.After(20 * time.Second):
		t.Error("the write beside a stalled one wasn't made")
	}

	afterVerdictLimit = time.Minute
	slower := make(chan struct{})
	writeAfterVerdict(func() {}, func() { time.Sleep(100 * time.Millisecond); close(slower) })
	select {
	case <-slower:
	default:
		t.Error("the hook went on when the first of two writes was done")
	}
}

// A call that doesn't get the store's lock marks the change it missed, so the
// mode on record stays and dispatch says that it may be old.
func TestGateHookMarksAChangeWhileTheLockIsHeld(t *testing.T) {
	gateTestEnv(t)
	wideAfterVerdictLimit(t)
	w, inst := gateWorkspace(t, authority.Autonomous)
	hookDoc(t, inst, seenPayload(t, inst, "bypassPermissions", nil))
	release, err := filelock.WaitFileLock(t.Context(), filepath.Join(workspace.RunningModeDir(w.root), ".lock"), "test", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	hookDoc(t, inst, seenPayload(t, inst, "default", nil))
	rec, err := workspace.ReadRunningMode(w.root, showSessionA)
	if err != nil || rec.Mode != "bypassPermissions" || !rec.Unsettled {
		t.Errorf("recorded %+v (%v), want bypassPermissions marked as out of date", rec, err)
	}
}
