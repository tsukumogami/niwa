package cli

import (
	"errors"
	"strings"
	"testing"
)

// The pass's error names every source failure: the review source's own error
// first and wrapped, then the review launches Claude Code refused, then the
// document source's failure. With nothing failed it is nil, and a document
// failure alone is the document sentinel.
func TestPassFailure(t *testing.T) {
	if err := passFailure(nil, nil, false); err != nil {
		t.Fatalf("no failure: got %v", err)
	}
	if err := passFailure(nil, nil, true); !errors.Is(err, errDocumentSourceFailed) {
		t.Fatalf("document failure alone: got %v, want the document sentinel", err)
	}

	refused := passFailure(nil, []string{"acme/app#7"}, false)
	if refused == nil || !strings.Contains(refused.Error(), "refused 1 review launch(es): acme/app#7") {
		t.Fatalf("refused launch: got %v", refused)
	}

	refusedAndDoc := passFailure(nil, []string{"acme/app#7"}, true)
	if refusedAndDoc == nil || !strings.Contains(refusedAndDoc.Error(), "acme/app#7") ||
		!strings.Contains(refusedAndDoc.Error(), "document source also reported a failure") {
		t.Fatalf("refused and document: got %v", refusedAndDoc)
	}

	reviewErr := errors.New("staging acme/app#3: boom")
	all := passFailure(reviewErr, []string{"acme/app#7"}, true)
	if !errors.Is(all, reviewErr) {
		t.Fatalf("all three: %v doesn't wrap the review error", all)
	}
	msg := all.Error()
	for _, want := range []string{"staging acme/app#3: boom", "acme/app#7", "document source also reported a failure"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("all three: %q is missing %q", msg, want)
		}
	}
	if strings.Index(msg, "boom") > strings.Index(msg, "acme/app#7") {
		t.Fatalf("all three: the review error should come first: %q", msg)
	}
}
