package cli

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// Writing a parallel config file with a file tool or from Bash gets the
// refusal that names parallel's configuration, and under the hook's home the
// key a role would lift it by; the citation marker and a repo's own
// .parallel directory get none.
func TestGateParallelConfigRefusal(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	write := func(p string) gate.HookDoc {
		return hookDoc(t, inst, gatePayloadJSON(t, showSessionA, "Write", map[string]any{"file_path": p, "content": "x"}, "bypassPermissions", inst))
	}
	const want = "[authority.roles.<name>] writes"
	conf := filepath.Join(home, ".parallel", "config")
	wantVerdict(t, "Write config", write(conf), gate.VerdictDeny, "GNU parallel's configuration", want)
	wantVerdict(t, "echo > config", bash(t, inst, showSessionA, "echo x > "+conf, "bypassPermissions"), gate.VerdictDeny, "GNU parallel's configuration", want)
	for _, p := range []string{filepath.Join(home, ".parallel", "will-cite"), filepath.Join(inst, "repo", ".parallel", "config")} {
		wantVerdict(t, "Write "+p, write(p), gate.VerdictNone)
		wantVerdict(t, "echo > "+p, bash(t, inst, showSessionA, "echo x > "+p, "bypassPermissions"), gate.VerdictNone)
	}
	// -J would read the marker as a profile, so a run that names one isn't
	// let through unread.
	for _, c := range []string{"parallel -J will-cite echo ::: a", "parallel --profile will-cite echo ::: a"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
}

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
