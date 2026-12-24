package cli

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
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
	prevCwd, prevPPID, prevProcs, prevEnum, prevRead := guardGetwd, guardParentPID, removalpass.ListProcessesFunc, guardInstances, guardReadProc
	t.Cleanup(func() {
		guardGetwd, guardParentPID, removalpass.ListProcessesFunc, guardInstances, guardReadProc = prevCwd, prevPPID, prevProcs, prevEnum, prevRead
	})
	// A process the listing leaves out can't be read either, so the walk
	// can't account for it.
	guardReadProc = func(int) (callerplace.ProcInfo, error) { return callerplace.ProcInfo{}, errors.New("no such process") }
	guardGetwd = func() (string, error) { return filepath.Dir(root), nil }
	guardParentPID = func() int { return 700 }
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{{PID: 700, PPID: 1, Cwd: "/"}}}
	}
	return root, inst
}

// The guard release add and withdraw use refuses inside any instance, and
// refuses whatever it can't read.
func TestInsideInstanceStrictFailsClosed(t *testing.T) {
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
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 700, PPID: 701, Cwd: "/"}, {PID: 701, PPID: 1, Cwd: inst}}}
			}
		}, inside: true},
		{name: "listing error", setup: func(*testing.T, string, string) {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Err: errors.New("no listing")}
			}
		}, unreadable: true},
		{name: "no listing", setup: func(*testing.T, string, string) {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return nil }
		}, unreadable: true},
		{name: "instances unlisted", setup: func(*testing.T, string, string) {
			guardInstances = func(string) ([]string, error) { return nil, errors.New("unreadable root") }
		}, unreadable: true},
		{name: "working directory unreadable", setup: func(*testing.T, string, string) {
			guardGetwd = func() (string, error) { return "", errors.New("gone") }
		}, unreadable: true},
		// A parent the listing doesn't hold, and that can't be read, breaks
		// the walk: the guard can't place the run.
		{name: "parent missing from the listing", setup: func(*testing.T, string, string) {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 9, PPID: 1, Cwd: "/"}}}
			}
		}, unreadable: true},
		{name: "grandparent missing from the listing", setup: func(*testing.T, string, string) {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 700, PPID: 701, Cwd: "/"}}}
			}
		}, unreadable: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, inst := guardWorkspace(t)
			tc.setup(t, root, inst)
			strict, why := insideInstanceStrict(context.Background(), root)
			if want := tc.inside || tc.unreadable; strict != want {
				t.Errorf("insideInstanceStrict = %v (%s), want %v", strict, why, want)
			}
			if strict && why == "" {
				t.Error("insideInstanceStrict refused without a reason")
			}
		})
	}
}
