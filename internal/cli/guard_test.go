package cli

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
)

// guardWorkspace is a workspace root holding one instance, with the guard's
// seams put back when the test ends and the command placed outside the
// instance with no dispatch variables set and a readable, empty process
// listing.
func guardWorkspace(t *testing.T) (root, inst string) {
	t.Helper()
	root = filepath.Join(canonicalTempDir(t), "ws")
	inst = makeReapInstance(t, root, "ws-1")
	t.Setenv("NIWA_DISPATCH_ID", "")
	t.Setenv("NIWA_REAP_KEY", "")
	prevCwd, prevPPID, prevProcs, prevEnum := guardGetwd, guardParentPID, listProcessesFunc, guardEnumerate
	t.Cleanup(func() {
		guardGetwd, guardParentPID, listProcessesFunc, guardEnumerate = prevCwd, prevPPID, prevProcs, prevEnum
	})
	guardGetwd = func() (string, error) { return filepath.Dir(root), nil }
	guardParentPID = func() int { return 700 }
	listProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{{PID: 700, PPID: 1, Cwd: "/"}}}
	}
	return root, inst
}

// What the guard can't read decides nothing for retire's form, and refuses
// in the fail-closed form release add and withdraw use; what it can read
// decides the same in both.
func TestInsideInstanceFailsOpenAndStrictFailsClosed(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, root, inst string)
		// inside is the verdict when the guard reads everything it needs;
		// unreadable marks a case where it couldn't.
		inside, unreadable bool
	}{
		{name: "outside", setup: func(*testing.T, string, string) {}},
		{name: "dispatch id", setup: func(t *testing.T, _, _ string) { t.Setenv("NIWA_DISPATCH_ID", "d-1") }, inside: true},
		{name: "reap key", setup: func(t *testing.T, _, _ string) { t.Setenv("NIWA_REAP_KEY", "k") }, inside: true},
		{name: "working directory", setup: func(_ *testing.T, _, inst string) {
			guardGetwd = func() (string, error) { return filepath.Join(inst, "tools"), nil }
		}, inside: true},
		{name: "ancestor", setup: func(_ *testing.T, _, inst string) {
			listProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 700, PPID: 701, Cwd: "/"}, {PID: 701, PPID: 1, Cwd: inst}}}
			}
		}, inside: true},
		{name: "listing error", setup: func(*testing.T, string, string) {
			listProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Err: errors.New("no listing")}
			}
		}, unreadable: true},
		{name: "no listing", setup: func(*testing.T, string, string) {
			listProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return nil }
		}, unreadable: true},
		{name: "instances unlisted", setup: func(*testing.T, string, string) {
			guardEnumerate = func(string) ([]string, error) { return nil, errors.New("unreadable root") }
		}, unreadable: true},
		{name: "working directory unreadable", setup: func(*testing.T, string, string) {
			guardGetwd = func() (string, error) { return "", errors.New("gone") }
		}, unreadable: true},
		// A parent the listing doesn't hold breaks the walk: retire's guard
		// stops there, the strict one can't place the run.
		{name: "parent missing from the listing", setup: func(*testing.T, string, string) {
			listProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 9, PPID: 1, Cwd: "/"}}}
			}
		}, unreadable: true},
		{name: "grandparent missing from the listing", setup: func(*testing.T, string, string) {
			listProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 700, PPID: 701, Cwd: "/"}}}
			}
		}, unreadable: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, inst := guardWorkspace(t)
			tc.setup(t, root, inst)
			ctx := context.Background()
			open, why := insideInstance(ctx, root)
			if open != tc.inside {
				t.Errorf("insideInstance = %v (%s), want %v", open, why, tc.inside)
			}
			strict, why := insideInstanceStrict(ctx, root)
			if want := tc.inside || tc.unreadable; strict != want {
				t.Errorf("insideInstanceStrict = %v (%s), want %v", strict, why, want)
			}
			if strict && why == "" {
				t.Error("insideInstanceStrict refused without a reason")
			}
		})
	}
}
