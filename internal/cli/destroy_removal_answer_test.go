package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// runDestroyJSON runs an unforced destroy of alpha with --json and returns
// the document printed, the error and the instance's survival.
func runDestroyJSON(t *testing.T) (map[string]json.RawMessage, error) {
	t.Helper()
	prev := destroyJSON
	destroyJSON = true
	t.Cleanup(func() { destroyJSON = prev })
	var out bytes.Buffer
	cmd := destroyCmd
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	err := runDestroy(cmd, []string{"alpha"})
	var doc map[string]json.RawMessage
	if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil {
		t.Fatalf("decode %q: %v (error %v)", out.String(), jerr, err)
	}
	return doc, err
}

func answerOf(t *testing.T, doc map[string]json.RawMessage) string {
	t.Helper()
	var a string
	if err := json.Unmarshal(doc["removal_answer"], &a); err != nil {
		t.Fatalf("removal_answer in %v: %v", doc, err)
	}
	return a
}

// destroy --json answers removed on success, held for unpushed work and
// could-not-check for a remote it couldn't reach, and the exit status of
// each refusal is the error runDestroy returns.
func TestDestroyJSONAnswers(t *testing.T) {
	inst, repo, wt := noUpstreamFixture(t)

	// Could not check: the remote is gone.
	restore := withoutRemote(t, repo)
	doc, err := runDestroyJSON(t)
	if err == nil {
		t.Fatal("destroy removed an instance whose remote it couldn't reach")
	}
	if got := answerOf(t, doc); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("removal_answer = %q, want could-not-check", got)
	}
	if _, ok := doc["checks"]; !ok {
		t.Errorf("a could-not-check refusal lacks checks: %v", doc)
	}
	restore()

	// Held: a commit the remote doesn't hold.
	if err := os.WriteFile(filepath.Join(wt, "work.txt"), []byte("w\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunForCLITest(t, wt, "add", "work.txt")
	gitRunForCLITest(t, wt, "commit", "-q", "-m", "local work")
	doc, err = runDestroyJSON(t)
	if err == nil {
		t.Fatal("destroy removed an instance holding unpushed work")
	}
	if got := answerOf(t, doc); got != clidoc.AnswerHeld {
		t.Errorf("removal_answer = %q, want held", got)
	}
	if _, err := os.Stat(inst); err != nil {
		t.Fatalf("a refused destroy removed the instance: %v", err)
	}
}

func TestDestroyJSONAnswersRemovedOnSuccess(t *testing.T) {
	inst, _, _ := noUpstreamFixture(t)
	doc, err := runDestroyJSON(t)
	if err != nil {
		t.Fatalf("destroy refused: %v", err)
	}
	if got := answerOf(t, doc); got != clidoc.AnswerRemoved {
		t.Errorf("removal_answer = %q, want removed", got)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance should be removed; Stat err = %v", err)
	}
}
