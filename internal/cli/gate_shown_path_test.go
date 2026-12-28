package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// A refused write's path is in the answer the session reads, from the hook
// and from explain, for a Bash call and an edit tool, and never in the log.
func TestGateLogHoldsNoRefusedPath(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	const name = "zzsecret"
	line := "echo x > .niwa/" + name
	show := func(what, verdict, reason string) {
		t.Helper()
		if verdict != gate.VerdictDeny || !strings.Contains(reason, `.niwa/`+name+`"`) {
			t.Errorf("%s: %q with %q, want a deny showing the path", what, verdict, reason)
		}
	}
	doc := bash(t, inst, showSessionA, line, "default")
	show("the hook", doc.Verdict, doc.Reason)
	doc = hookDoc(t, inst, gatePayloadJSON(t, showSessionA, "Write",
		map[string]any{"file_path": filepath.Join(inst, ".niwa", name), "content": "x"}, "default", inst))
	show("the hook, an edit tool", doc.Verdict, doc.Reason)
	got := explainResults(t, inst, showSessionA, line)[0]
	show("explain", got.Verdict, got.Reason)

	// A path in a directory known only when the line runs.
	t.Setenv("ZZDIR", "zzvalue")
	doc = bash(t, inst, showSessionA, `cd "$ZZDIR"; cd .niwa; rm -f `+name, "default")
	if doc.Verdict != gate.VerdictDeny || !strings.Contains(doc.Reason, `"`+name+`"`) || strings.Contains(doc.Reason, "zzvalue") {
		t.Errorf("a path by directory: %+v, want a deny showing it and no value", doc)
	}

	log, err := os.ReadFile(filepath.Join(home, ".niwa", gateLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "gate-write: this path is a file or folder"); n != 3 {
		t.Errorf("%d log lines give the reason with no path, want 3:\n%s", n, log)
	}
	if strings.Contains(string(log), name) || strings.Contains(string(log), "zzvalue") {
		t.Errorf("the log holds the path:\n%s", log)
	}
}
