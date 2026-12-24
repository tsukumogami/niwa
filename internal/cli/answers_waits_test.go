package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/wake"
)

func (f *answerFixture) waitsMarker() observe.Marker {
	return observe.Marker{SessionID: answerTestSession, DispatchID: "d-answer-test", WorkspaceRoot: f.root, Instance: f.inst}
}

func waitsTestDoc(session string) string {
	return `{"v":1,"wait":{"id":"w-1","harness_session":"` + session + `","activity_hook":"seen","items":[{"kind":"time","at":"2026-12-18T10:05:00Z","met":true}],"ended_at":null}}`
}

func TestWaitsRead(t *testing.T) {
	f := newAnswerFixture(t, "")
	g := newAnswerGate(f.home, removalpass.AnswerActBudget)
	if g.WaitsConnected(f.root) {
		t.Fatal("a workspace with no waits table reads connected")
	}
	cmd := f.script(t, "waits.sh", "cat > .niwa/answers/waits-request\nprintf '%s\\n' '"+waitsTestDoc(answerTestSession)+"'\n")
	f.writeConfig(t, answersTable("waits", cmd))
	g = newAnswerGate(f.home, removalpass.AnswerActBudget)
	if !g.WaitsConnected(f.root) {
		t.Fatal("a workspace with a waits table reads unconnected")
	}
	a := g.Waits(f.waitsMarker())
	if a.Kind != wake.InEffect || a.WaitID != "w-1" || len(a.MetItems()) != 1 {
		t.Fatalf("answer = %+v", a)
	}
	data, err := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "waits-request"))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`"question":"waits"`, `"session_id":"` + answerTestSession + `"`} {
		if !strings.Contains(string(data), w) {
			t.Errorf("request lacks %s: %s", w, data)
		}
	}
}

// Every way the waits read can't be used is can't tell, never no wait.
func TestWaitsReadFailuresCantTell(t *testing.T) {
	for _, c := range []struct{ name, script string }{
		{"a failed run", "cat >/dev/null\necho 'store is down' >&2\nexit 2\n"},
		{"not JSON", "cat >/dev/null\necho 'no waits'\n"},
		{"another session", "cat >/dev/null\necho '" + waitsTestDoc("other") + "'\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newAnswerFixture(t, "")
			f.writeConfig(t, answersTable("waits", f.script(t, "waits.sh", c.script)))
			a := newAnswerGate(f.home, removalpass.AnswerActBudget).Waits(f.waitsMarker())
			if a.Kind != wake.CantTell || a.Reason == "" {
				t.Fatalf("answer = %+v, want can't tell with a reason", a)
			}
		})
	}
}
