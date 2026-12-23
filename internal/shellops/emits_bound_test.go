package shellops

import (
	"fmt"
	"strings"
	"testing"
)

// TestEmitsStayBounded: a function that calls the one before it twice,
// twenty levels deep, doubles what each body writes at every level. A
// body's text already kept isn't kept again, so the call's Emits stays
// the size of the innermost body's text and still holds it.
func TestEmitsStayBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString(`f0() { echo "niwa authority b$Y"; }; `)
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "f%d() { f%d; f%d; }; ", i, i-1, i-1)
	}
	b.WriteString(`f20 > "$F"; sh "$F"`)
	r := Classify(b.String(), testOpts())
	found := false
	for _, c := range r.Commands {
		if len(c.Emits) > 200 {
			t.Errorf("%s: Emits holds %d bytes", c.Argv[0], len(c.Emits))
		}
		if strings.Contains(c.Emits, "authority") {
			found = true
		}
	}
	if !found {
		t.Errorf("no command's Emits holds the innermost body's text")
	}
}

// TestEmitsPastTheBudgetAreUnresolved: distinct text at every level, each
// body calling the one before it, makes the kept text grow with the
// square of the line. It's charged to the walk's expansion budget, and a
// line past it is unresolved for the limit rather than read short.
func TestEmitsPastTheBudgetAreUnresolved(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&b, "g%d() { g%d; echo %d%s; }; ", i, i-1, i, strings.Repeat("w", 4000))
	}
	b.WriteString(`g59 > "$F"; sh "$F"`)
	if b.Len() > MaxInput {
		t.Fatalf("the line holds %d bytes, past MaxInput", b.Len())
	}
	r := Classify(b.String(), testOpts())
	limited := false
	for _, op := range r.Operations {
		if !op.Resolved() && op.Reason == ReasonLimit {
			limited = true
		}
	}
	if !limited {
		t.Errorf("a line whose kept text passes the expansion budget isn't unresolved for the limit")
	}
}
