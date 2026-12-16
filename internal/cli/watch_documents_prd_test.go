package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// docPassPRD is a PRD's path in the pass fixtures' repository.
func docPassPRD(topic string) string { return "docs/prds/PRD-" + topic + ".md" }

// A PRD that moves from Draft to Accepted on the default branch stages one
// document session, as a BRIEF does: the pass after the baseline prints the
// staged line for the PRD's path, and its entry is staged with a record.
func TestDocumentPass_AcceptedPRDStagesSession(t *testing.T) {
	e := newDocPassEnv(t, 1)
	e.forge.set(docPassRepo, docPassPRD("alpha"), docPassBody("Draft"))
	if out := e.mustRun(t); !strings.Contains(out, "recorded the baseline for "+docPassRepo) {
		t.Fatalf("the first pass recorded no baseline:\n%s", out)
	}

	e.forge.set(docPassRepo, docPassPRD("alpha"), docPassBody("Accepted"))
	out := e.mustRun(t)
	var staged []string
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, "niwa watch: staged document session for "); ok {
			path, _, _ := strings.Cut(rest, " ")
			staged = append(staged, path)
		}
	}
	if want := []string{docPassRepo + ":" + docPassPRD("alpha")}; !slices.Equal(staged, want) {
		t.Fatalf("staged = %v; want %v\n%s", staged, want, out)
	}
	st, err := watch.LoadDocState(e.root)
	if err != nil || st == nil {
		t.Fatalf("loading the document state: %v", err)
	}
	en := st.Documents[watch.DocKey(docPassRepo, docPassPRD("alpha"))]
	if en == nil || en.State != watch.DocStaged || en.Handle == "" {
		t.Fatalf("PRD entry = %+v; want staged with a handle", en)
	}
	if _, err := watch.LoadStagedRecord(e.root, en.Handle); err != nil {
		t.Errorf("no staged record for the PRD: %v", err)
	}
}
