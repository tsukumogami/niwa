package shellops

import (
	"slices"
	"testing"
)

// A query the classifier can't read could be any mutation the recogniser
// knows, so its could_be must hold every kind the mutation tables name. A
// table entry added later is covered without touching the list.
func TestGraphQLInputKindsCoverMutationTables(t *testing.T) {
	got := gqlInputKinds()
	for name, k := range gqlMutations {
		if !slices.Contains(got, k) {
			t.Errorf("unreadable query could be %v; lacks %s (mutation %s)", got, k, name)
		}
	}
	for name, k := range gqlConditional {
		if !slices.Contains(got, k) {
			t.Errorf("unreadable query could be %v; lacks %s (mutation %s)", got, k, name)
		}
	}
	// createRef and updateRef can move a branch.
	if !slices.Contains(got, ProtectedPush) {
		t.Errorf("unreadable query could be %v; lacks %s", got, ProtectedPush)
	}
}
