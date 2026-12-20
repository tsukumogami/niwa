package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestBuiltAnchorsKeepTheParallelReason: the protected places built once for
// a line hold GNU parallel's configuration, so the reading that leaves it
// out can't take them, or a write there reads as one to the gate's own
// files.
func TestBuiltAnchorsKeepTheParallelReason(t *testing.T) {
	env, inst := protectFixture(t)
	profile := filepath.Join(env.Home, ".parallel", "config")
	own := filepath.Join(inst, ".niwa", "authority.json")
	env.built = newAnchors(env)
	if !ParallelConfigWrite(profile, env) {
		t.Errorf("%s with the list built: not read as parallel's configuration", profile)
	}
	if ParallelConfigWrite(own, env) {
		t.Errorf("%s with the list built: read as parallel's configuration", own)
	}

	// On one line, whichever comes first.
	env.built = nil
	for _, ws := range [][]shellops.WriteTarget{
		{{Path: profile}, {Path: own}},
		{{Path: own}, {Path: profile}},
	} {
		ops := ResolveWrites(ws, nil, env)
		if len(ops) != len(ws) {
			t.Fatalf("%v gave %v, want an operation each", ws, ops)
		}
		for i, w := range ws {
			want := ""
			if w.Path == profile {
				want = ReasonParallelConfig
			}
			if ops[i].Reason != want {
				t.Errorf("%v: %s has reason %q, want %q", ws, w.Path, ops[i].Reason, want)
			}
		}
	}
}
