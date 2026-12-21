package gate

import (
	"strings"
	"testing"
)

// Every documented failure value reaches the hook document unchanged, and
// anything else reads as panic; every failure document denies.
func TestFailureDocKeepsEveryDocumentedFailure(t *testing.T) {
	for _, f := range []string{FailureTimeout, FailurePanic, FailureInternal, FailurePolicy, FailurePayload} {
		doc := FailureDoc(f)
		if doc.Failure != f || doc.Verdict != VerdictDeny || doc.Schema != HookSchemaV1 {
			t.Errorf("FailureDoc(%q) = failure %q verdict %q schema %q, want failure %q verdict deny",
				f, doc.Failure, doc.Verdict, doc.Schema, f)
		}
	}
	if doc := FailureDoc("something else"); doc.Failure != FailurePanic || doc.Verdict != VerdictDeny {
		t.Errorf("unknown failure: failure %q verdict %q, want panic and deny", doc.Failure, doc.Verdict)
	}
}

// A policy failure's reason stays short: a hook that shows a person only the
// start of the reason must still reach the fix, and the cause, which names
// the key, has its own field.
func TestPolicyFailureReasonIsShort(t *testing.T) {
	const max = 120
	r := FailureDoc(FailurePolicy).Reason
	if len(r) > max {
		t.Errorf("policy failure reason is %d bytes, want at most %d: %q", len(r), max, r)
	}
	// niwa apply alone doesn't fix a bad [gate] entry: the config is fixed
	// first, so the reason says so.
	for _, want := range []string{"fix it, then niwa apply", "niwa gate explain", "cause"} {
		if !strings.Contains(r, want) {
			t.Errorf("policy failure reason %q doesn't name %q", r, want)
		}
	}
}
