package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// facts runs niwa sessions <target> --json against the fixture's workspace
// and returns the document and its raw members.
func (f *modeFixture) facts(t *testing.T, target string) (clidoc.SessionFacts, map[string]json.RawMessage) {
	t.Helper()
	out, _, err := runSessionsCommand(t, target, "--workspace", f.root, "--json")
	if err != nil {
		t.Fatalf("sessions %s: %v", target, err)
	}
	if !strings.HasPrefix(out, `{"schema":"niwa.session.facts/v1",`) {
		t.Fatalf("not a facts document with schema first: %q", out)
	}
	var doc clidoc.SessionFacts
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	return doc, raw
}

func TestSessionFactsAfterDispatch(t *testing.T) {
	f := newModeFixture(t, "auto")
	doc, raw := f.facts(t, modeTestSession)
	want := clidoc.ModeFact{Value: "auto", SetBy: "dispatch", SetAt: modeTestWrittenAt.Format(time.RFC3339)}
	if doc.Mode != want {
		t.Errorf("mode = %+v, want %+v", doc.Mode, want)
	}
	if string(raw["wait"]) != "null" {
		t.Errorf("wait = %s, want null", raw["wait"])
	}
	if doc.Activity != (clidoc.Activity{State: "unknown", Reason: "no-transcript", UnattributedReason: "no-transcript"}) {
		t.Errorf("activity = %+v", doc.Activity)
	}
	if doc.Session.SessionID != modeTestSession || doc.Session.HeldForPerson != nil {
		t.Errorf("session = %+v", doc.Session)
	}
}

func TestSessionFactsNotRecordedMode(t *testing.T) {
	f := newModeFixture(t, "")
	doc, _ := f.facts(t, modeTestSession)
	if doc.Mode.Value != "interactive" || doc.Mode.SetBy != "not-recorded" || doc.Mode.Reason == "" {
		t.Errorf("mode = %+v, want interactive, not-recorded, with a reason", doc.Mode)
	}
}

func TestSessionFactsWait(t *testing.T) {
	f := newModeFixture(t, "auto")
	if _, err := workspace.WriteHold(f.root, modeTestSession, "needs a decision"); err != nil {
		t.Fatal(err)
	}
	doc, _ := f.facts(t, modeTestSession)
	if doc.Wait == nil || doc.Wait.Reason != "needs a decision" || doc.Wait.SetAt == "" {
		t.Errorf("wait = %+v", doc.Wait)
	}
	if err := os.WriteFile(filepath.Join(workspace.HoldDir(f.root), modeTestSession+".json"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, raw := f.facts(t, modeTestSession)
	if string(raw["wait"]) != `{"unreadable":true}` {
		t.Errorf("wait = %s, want unreadable", raw["wait"])
	}
}

func TestSessionFactsAfterASwitch(t *testing.T) {
	f := newModeFixture(t, "auto")
	if _, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
		t.Fatal(err)
	}
	doc, _ := f.facts(t, modeTestSession)
	if doc.Mode.Value != "interactive" || doc.Mode.SetBy != "person" || doc.Mode.Via != "outside" || doc.Mode.SetAt == "" {
		t.Errorf("mode = %+v", doc.Mode)
	}
	out, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "mode:     interactive, set by person (outside) at ") {
		t.Errorf("text = %q", out)
	}
	if !strings.Contains(out, "wait:     none") || !strings.Contains(out, "activity: unknown (no-transcript)") {
		t.Errorf("text = %q", out)
	}
}

func TestSessionFactsUnreadableState(t *testing.T) {
	f := newModeFixture(t, "auto")
	if _, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
		t.Fatal(err)
	}
	const marker = "MARKER-5e1f0c"
	if err := os.WriteFile(f.statePath(), []byte(`{"schema":"`+marker+`"`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, raw := f.facts(t, modeTestSession)
	if string(raw["mode"]) != `{"unreadable":true}` {
		t.Errorf("mode = %s, want exactly unreadable", raw["mode"])
	}
	text, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root)
	if err != nil {
		t.Fatalf("text read: %v", err)
	}
	if !strings.Contains(text, "can't be read") {
		t.Errorf("text = %q", text)
	}
	list, _, err := runSessionsCommand(t, "--json")
	if err != nil {
		t.Fatalf("listing: %v", err)
	}
	doc, _, _ := sessionsList(t)
	sessionsRow(t, doc, modeTestSession)
	for _, out := range []string{text, list, string(raw["mode"])} {
		if strings.Contains(out, marker) {
			t.Errorf("output carries the state file's contents: %q", out)
		}
	}
}

// The facts read only looks: it writes and creates nothing.
func TestSessionFactsWritesNothing(t *testing.T) {
	f := newModeFixture(t, "auto")
	snapshot := func() []string {
		var out []string
		_ = filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			info, _ := d.Info()
			data := ""
			if d.Type().IsRegular() {
				b, _ := os.ReadFile(p)
				data = string(b)
			}
			out = append(out, p+"|"+info.Mode().String()+"|"+data)
			return nil
		})
		sort.Strings(out)
		return out
	}
	before := snapshot()
	f.facts(t, modeTestSession)
	if _, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root); err != nil {
		t.Fatal(err)
	}
	after := snapshot()
	if strings.Join(before, "\n") != strings.Join(after, "\n") {
		t.Error("the facts read changed the workspace")
	}
	if _, err := os.Stat(workspace.SessionStateDir(f.root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the read created the state store: %v", err)
	}
}

func TestSessionFactsRefusals(t *testing.T) {
	f := newModeFixture(t, "auto")
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:    modeTestOther,
		InstanceName: "inst-hook",
		InstancePath: filepath.Join(f.root, "inst-hook"),
		Agent:        "claude",
		Created:      modeTestWrittenAt,
	})
	for target, word := range map[string]string{
		"no-such-id":  "unknown-target",
		modeTestOther: clidoc.ReasonNotDispatched,
	} {
		out, _, err := runSessionsCommand(t, target, "--workspace", f.root, "--json")
		if err == nil {
			t.Fatalf("%s: no refusal", target)
		}
		doc := decodeRefusal(t, []byte(out))
		if doc.Command != verbSessions || doc.Reason != word || doc.Request["target"] != target {
			t.Errorf("%s: refusal = %+v, want %s", target, doc, word)
		}
	}
}
