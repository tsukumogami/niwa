package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// The pass's error names every source failure: the review source's own error
// first and wrapped, then the review launches Claude Code refused, then the
// refused launches the pass only waited on, then the document stagings it only
// waited on, then the document source's failure. With nothing failed it is
// nil, and a document failure alone is the document sentinel.
func TestPassFailure(t *testing.T) {
	if err := passFailure(nil, nil, nil, nil, false); err != nil {
		t.Fatalf("no failure: got %v", err)
	}
	if err := passFailure(nil, nil, nil, nil, true); !errors.Is(err, errDocumentSourceFailed) {
		t.Fatalf("document failure alone: got %v, want the document sentinel", err)
	}

	refused := passFailure(nil, []string{"acme/app#7"}, nil, nil, false)
	if refused == nil || !strings.Contains(refused.Error(), "refused 1 review launch(es): acme/app#7") {
		t.Fatalf("refused launch: got %v", refused)
	}

	refusedAndDoc := passFailure(nil, []string{"acme/app#7"}, nil, nil, true)
	if refusedAndDoc == nil || !strings.Contains(refusedAndDoc.Error(), "acme/app#7") ||
		!strings.Contains(refusedAndDoc.Error(), "document source also reported a failure") {
		t.Fatalf("refused and document: got %v", refusedAndDoc)
	}

	last := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	waits := []refusalWait{{name: "acme/app#9", failure: watch.LaunchFailure{Head: "abc", Attempts: 2, FirstAt: last, LastAt: last}}}
	waiting := passFailure(nil, nil, waits, nil, false)
	if waiting == nil || !strings.Contains(waiting.Error(), "still refuses the review launch for 1 PR(s) at the same head: acme/app#9 (refused 2 time(s)") {
		t.Fatalf("waiting only: got %v", waiting)
	}

	docWaits := []docWait{{name: "acme/docs:docs/briefs/BRIEF-x.md", failure: watch.LaunchFailure{Head: "def", Attempts: 3, FirstAt: last, LastAt: last}}}
	docWaiting := passFailure(nil, nil, nil, docWaits, false)
	if docWaiting == nil || !strings.Contains(docWaiting.Error(), "staging still fails for 1 document(s) at the same accepted commit: acme/docs:docs/briefs/BRIEF-x.md (failed 3 time(s)") {
		t.Fatalf("document waits only: got %v", docWaiting)
	}

	reviewErr := errors.New("staging acme/app#3: boom")
	all := passFailure(reviewErr, []string{"acme/app#7"}, waits, docWaits, true)
	if !errors.Is(all, reviewErr) {
		t.Fatalf("all five: %v doesn't wrap the review error", all)
	}
	msg := all.Error()
	for _, want := range []string{"staging acme/app#3: boom", "acme/app#7", "acme/app#9", "BRIEF-x.md", "document source also reported a failure"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("all five: %q is missing %q", msg, want)
		}
	}
	if strings.Index(msg, "boom") > strings.Index(msg, "acme/app#7") ||
		strings.Index(msg, "acme/app#7") > strings.Index(msg, "acme/app#9") ||
		strings.Index(msg, "acme/app#9") > strings.Index(msg, "BRIEF-x.md") {
		t.Fatalf("all five: the review error, the refusals, the review waits, then the document waits: %q", msg)
	}
}
