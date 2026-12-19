package cli

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/gate"
)

// The gate takes GNU parallel's config directories from the environment it
// runs with: $PARALLEL_HOME, $XDG_CONFIG_HOME/parallel and each
// $XDG_CONFIG_DIRS entry's parallel, so a directory the session inherited is
// a gate-write target.
func TestGatePathEnvParallelConfigDirs(t *testing.T) {
	base := t.TempDir()
	ph := filepath.Join(base, "phome")
	xdg := filepath.Join(base, "xdg")
	s1, s2 := filepath.Join(base, "s1"), filepath.Join(base, "s2")
	t.Setenv("PARALLEL_HOME", ph)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_CONFIG_DIRS", s1+":"+s2)
	env := (&gateContext{}).pathEnv(base)
	want := []string{ph, filepath.Join(xdg, "parallel"), filepath.Join(s1, "parallel"), filepath.Join(s2, "parallel")}
	if !slices.Equal(env.ParallelConfigDirs, want) {
		t.Errorf("ParallelConfigDirs = %v, want %v", env.ParallelConfigDirs, want)
	}
	for _, p := range []string{filepath.Join(ph, "config"), filepath.Join(xdg, "parallel", "config"), filepath.Join(s2, "parallel", "prof")} {
		if !gate.ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}

	// Unset or empty, and a relative entry, add nothing.
	t.Setenv("PARALLEL_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CONFIG_DIRS", "rel::")
	if env := (&gateContext{}).pathEnv(base); len(env.ParallelConfigDirs) != 0 {
		t.Errorf("ParallelConfigDirs = %v, want none", env.ParallelConfigDirs)
	}
}
