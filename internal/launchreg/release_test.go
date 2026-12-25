package launchreg

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
)

// Without a whole list of the processes nothing says that none of the session's
// runs, so the hold stays. An empty list says it.
func TestEndHoldNeedsAListOfTheProcesses(t *testing.T) {
	root := fixture(t)
	h, err := Register(heldA(root))
	if err != nil {
		t.Fatal(err)
	}
	r := Release{Root: root, Instance: h.Instance, SessionID: h.SessionID, Program: h.Program, CopyID: h.CopyID, ClaudeDir: h.ClaudeDir}
	before := tree(t, root)
	was := listProcesses
	t.Cleanup(func() { listProcesses = was })
	for name, list := range map[string]*removal.Listing{
		"no list":            nil,
		"a list that failed": {Procs: []removal.Process{}, Err: errors.New("a planted failure")},
	} {
		listProcesses = func(context.Context, string) *removal.Listing { return list }
		err := EndHold(t.Context(), r)
		wantReason(t, name, err, "state-unknown")
		if list != nil && !strings.Contains(err.Error(), "a planted failure") {
			t.Errorf("%s: the message lacks the cause: %v", name, err)
		}
		if !maps.Equal(before, tree(t, root)) {
			t.Errorf("%s: the refusal changed the workspace", name)
		}
	}
	listProcesses = func(context.Context, string) *removal.Listing { return &removal.Listing{} }
	if err := EndHold(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if held, _ := removal.DispatchRetained(h.Instance); held {
		t.Error("the instance is still held")
	}
}
