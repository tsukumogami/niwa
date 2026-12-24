package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A session that isn't one niwa dispatch started: no origin on its record.
const listTestPlain = "eeeeeeee-1111-4222-8333-444444444444"

// permissionAnswer is the tool result entry Claude Code writes after a
// permission prompt, with the decision source given.
func permissionAnswer(ts, source string) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"x"}]},"permissionDecision":{"decision":"accept","source":%q}}`+"\n", ts, source)
}

func (f *modeFixture) addPlain(t *testing.T) {
	t.Helper()
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:    listTestPlain,
		InstanceName: "inst-plain",
		InstancePath: filepath.Join(f.root, "inst-plain"),
		Agent:        "claude",
		Created:      modeTestWrittenAt,
	})
}

// listLine is the text listing's line for the session whose id starts id.
func listLine(t *testing.T, out, id string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, id) {
			return l
		}
	}
	t.Fatalf("no line for %s in:\n%s", id, out)
	return ""
}

// Every dispatched row carries the mode and activity niwa sessions <target>
// --json reports for it; a row that isn't a dispatched session's carries
// neither member. The text listing shows them in MODE and ACTIVE.
func TestSessionsListCarriesModeAndActivity(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.addOtherDispatched(t)
	f.addPlain(t)
	if out, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
		t.Fatalf("mode set: %v (%s)", err, out)
	}
	typed := f.typedTranscript(t)

	doc, raw, _ := sessionsList(t)
	for _, id := range []string{modeTestSession, modeTestOther} {
		row := sessionsRow(t, doc, id)
		facts, _ := f.facts(t, id)
		if row.Mode == nil || !reflect.DeepEqual(*row.Mode, facts.Mode) {
			t.Errorf("%s: list mode %+v, facts mode %+v", id, row.Mode, facts.Mode)
		}
		if row.Activity == nil || *row.Activity != facts.Activity {
			t.Errorf("%s: list activity %+v, facts activity %+v", id, row.Activity, facts.Activity)
		}
	}
	if m := sessionsRow(t, doc, modeTestSession).Mode; m.Value != "interactive" || m.SetBy != clidoc.ModeSetByPerson {
		t.Errorf("switched session's mode = %+v", m)
	}
	if a := sessionsRow(t, doc, modeTestSession).Activity; a.State != clidoc.ActivityAt || a.At != typed.Format(time.RFC3339) {
		t.Errorf("activity = %+v, want at %s", a, typed.Format(time.RFC3339))
	}
	if m := sessionsRow(t, doc, modeTestOther).Mode; m.SetBy != clidoc.ModeSetByNotRecorded {
		t.Errorf("session with no launch record: mode = %+v, want not recorded", m)
	}
	for _, r := range raw {
		s, _ := r["session"].(map[string]any)
		if s["session_id"] != listTestPlain {
			continue
		}
		if _, ok := r["mode"]; ok {
			t.Errorf("a session dispatch didn't start has mode: %v", r)
		}
		if _, ok := r["activity"]; ok {
			t.Errorf("a session dispatch didn't start has activity: %v", r)
		}
		if _, ok := s["mode"]; ok {
			t.Errorf("the session object gained mode: %v", s)
		}
	}

	out, _, err := runSessionsCommand(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "MODE") || !strings.Contains(out, "ACTIVE") {
		t.Fatalf("no MODE and ACTIVE columns:\n%s", out)
	}
	if l := listLine(t, out, modeTestSession); !strings.Contains(l, " interactive ") || !strings.Contains(l, typed.Format(time.RFC3339)) {
		t.Errorf("switched session's line: %q", l)
	}
	if l := listLine(t, out, modeTestOther); !strings.Contains(l, "interactive (not recorded)") || !strings.Contains(l, "unknown") {
		t.Errorf("unrecorded session's line: %q", l)
	}
	if l := listLine(t, out, listTestPlain); strings.Contains(l, "interactive") || strings.Contains(l, "auto") {
		t.Errorf("plain session's line has a mode: %q", l)
	}
	if strings.Contains(out, inSessionMarker) || strings.Contains(out, sessionlist.ModeNotRecordedReason) {
		t.Errorf("listing prints message text or a reason:\n%s", out)
	}
}

// A state file that can't be read marks its own row's mode unreadable, and
// hides which of its turns were niwa's; the other rows read as before.
func TestSessionsListUnreadableStateIsItsRowsOnly(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.addOtherDispatched(t)
	f.typedTranscript(t)
	if err := os.MkdirAll(workspace.SessionStateDir(f.root), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.statePath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, _, _ := sessionsList(t)
	row := sessionsRow(t, doc, modeTestSession)
	if row.Mode == nil || !row.Mode.Unreadable {
		t.Errorf("mode = %+v, want unreadable", row.Mode)
	}
	if row.Activity == nil || row.Activity.Reason != clidoc.ActivityReasonAmbiguousClaim {
		t.Errorf("activity = %+v, want ambiguous-claim", row.Activity)
	}
	if other := sessionsRow(t, doc, modeTestOther); other.Mode == nil || other.Mode.Unreadable {
		t.Errorf("other row's mode = %+v", other.Mode)
	}
	out, _, err := runSessionsCommand(t)
	if err != nil {
		t.Fatal(err)
	}
	if l := listLine(t, out, modeTestSession); !strings.Contains(l, "unreadable") || !strings.Contains(l, "unknown") {
		t.Errorf("line: %q", l)
	}
}

// With no dispatched session in the listing, it reads as it always has.
func TestSessionsListNoDispatchedRowsNoColumns(t *testing.T) {
	sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	sessionsMapping(t, root, workspace.SessionMapping{
		SessionID:    listTestPlain,
		InstanceName: "inst-plain",
		InstancePath: filepath.Join(root, "inst-plain"),
		Agent:        "claude",
		Created:      modeTestWrittenAt,
	})
	out, _, err := runSessionsCommand(t)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "MODE") || strings.Contains(out, "ACTIVE") {
		t.Errorf("columns shown with no dispatched session:\n%s", out)
	}
}

// A person answering a permission prompt is activity; a setting's or a
// hook's answer isn't. The list and the facts agree.
func TestSessionsActivityCountsAPersonsPermissionAnswer(t *testing.T) {
	f := newModeFixture(t, "auto")
	typed := f.typedTranscript(t)
	byConfig := typed.Add(time.Minute)
	f.appendTranscript(t, permissionAnswer(byConfig.Format(time.RFC3339Nano), "config")+
		permissionAnswer(byConfig.Add(time.Second).Format(time.RFC3339Nano), "hook"))
	facts, _ := f.facts(t, modeTestSession)
	if facts.Activity.At != typed.Format(time.RFC3339) {
		t.Errorf("a setting's or hook's answer moved activity: %+v", facts.Activity)
	}

	byPerson := typed.Add(2 * time.Minute)
	f.appendTranscript(t, permissionAnswer(byPerson.Format(time.RFC3339Nano), "user_temporary"))
	facts, _ = f.facts(t, modeTestSession)
	want := clidoc.Activity{State: clidoc.ActivityAt, At: byPerson.Format(time.RFC3339)}
	if facts.Activity != want {
		t.Errorf("activity = %+v, want %+v", facts.Activity, want)
	}
	doc, _, _ := sessionsList(t)
	if a := sessionsRow(t, doc, modeTestSession).Activity; a == nil || *a != want {
		t.Errorf("list activity = %+v, want %+v", a, want)
	}

	// A claimed typed turn followed by an approval is still no person's
	// turn for mode set: answering a prompt isn't typing one.
	f.appendLedger(t, workspace.LedgerKindRetask, typed.Add(-3*time.Second))
	facts, _ = f.facts(t, modeTestSession)
	if facts.Activity != want {
		t.Errorf("after the claim, activity = %+v, want %+v", facts.Activity, want)
	}
	f.inSession(t)
	f.assertAgentTurn(t)
}

// With the state file unreadable, a person's answer newer than every
// human-labelled turn still reads at its time.
func TestSessionsActivityAnswerWithUnreadableState(t *testing.T) {
	f := newModeFixture(t, "auto")
	typed := f.typedTranscript(t)
	byPerson := typed.Add(time.Minute)
	f.appendTranscript(t, permissionAnswer(byPerson.Format(time.RFC3339Nano), "user_reject"))
	if err := os.MkdirAll(workspace.SessionStateDir(f.root), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.statePath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	facts, _ := f.facts(t, modeTestSession)
	// The human-labelled turns before the answer could have been resumed
	// ones, which the unreadable ledger can't tell.
	if want := (clidoc.Activity{State: clidoc.ActivityAt, At: byPerson.Format(time.RFC3339), UnattributedReason: clidoc.ActivityReasonAmbiguousClaim}); facts.Activity != want {
		t.Errorf("activity = %+v, want %+v", facts.Activity, want)
	}
	// A human-labelled turn after the answer can't be told from niwa's.
	f.appendTranscript(t, transcriptTurn(byPerson.Add(time.Minute).Format(time.RFC3339Nano), "human", "later"))
	facts, _ = f.facts(t, modeTestSession)
	if facts.Activity.Reason != clidoc.ActivityReasonAmbiguousClaim {
		t.Errorf("activity = %+v, want ambiguous-claim", facts.Activity)
	}
}
