package gate

import (
	"path/filepath"
	"testing"
)

// GNU parallel reads options and profiles from /etc/parallel/config, from
// config in each of its config directories ($PARALLEL_HOME,
// $XDG_CONFIG_HOME/parallel, each $XDG_CONFIG_DIRS entry's parallel, and
// ~/.parallel) and from ~/.parallelrc. Each is a gate-write target, under
// the hook's home and the account's.
func TestParallelConfigIsProtected(t *testing.T) {
	env, inst := protectFixture(t)
	base := filepath.Dir(env.Home)
	env.AccountHome = filepath.Join(base, "account")
	xdg := filepath.Join(base, "xdg")
	env.NiwaConfigDir = filepath.Join(xdg, "niwa")
	ph := filepath.Join(base, "phome")
	sys := filepath.Join(base, "sysxdg")
	env.ParallelConfigDirs = []string{ph, filepath.Join(xdg, "parallel"), filepath.Join(sys, "parallel")}

	for _, p := range []string{
		"/etc/parallel/config",
		"/etc/parallel",
		filepath.Join(env.Home, ".parallel", "config"),
		filepath.Join(env.Home, ".parallel", "myprofile"),
		filepath.Join(env.Home, ".parallel"),
		filepath.Join(env.Home, ".parallelrc"),
		filepath.Join(env.Home, ".config", "parallel", "config"),
		filepath.Join(env.AccountHome, ".parallel", "config"),
		filepath.Join(env.AccountHome, ".parallelrc"),
		filepath.Join(env.AccountHome, ".config", "parallel", "config"),
		filepath.Join(xdg, "parallel", "config"),
		filepath.Join(ph, "config"),
		filepath.Join(ph, "prof"),
		filepath.Join(sys, "parallel", "config"),
		"/parallel/config",
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	for _, p := range []string{
		filepath.Join(env.Home, ".parallel-notes"),
		filepath.Join(env.Home, "parallel", "config"),
		filepath.Join(inst, "repo", "parallel", "config"),
		filepath.Join(sys, "other", "config"),
	} {
		if ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = true, want false", p)
		}
	}

	for _, cmd := range []string{
		"printf -- '-D\\n' > " + filepath.Join(env.Home, ".parallel", "config"),
		"echo -- --plus >> " + filepath.Join(env.Home, ".parallelrc"),
		"mkdir -p " + filepath.Join(env.Home, ".parallel"),
		"cp prof " + filepath.Join(ph, "prof"),
		"tee " + filepath.Join(xdg, "parallel", "config") + " < f",
	} {
		ops := gateWrites(cmd, filepath.Join(inst, "repo"), env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", cmd)
			continue
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(notDispatched(false)), "default")
		wantVerdict(t, cmd, v, VerdictDeny)
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
		}
	}
}

// With no cwd, a relative path is matched by its names: a .parallel
// directory, a .parallelrc file and .config/parallel.
func TestParallelConfigPatterns(t *testing.T) {
	for _, p := range []string{".parallel/config", "x/.parallel", ".parallelrc", ".config/parallel/config"} {
		if !ProtectedWrite(p, PathEnv{}) {
			t.Errorf("ProtectedWrite(%s) with no cwd = false, want true", p)
		}
	}
	for _, p := range []string{"parallel/config", "notes/.parallelrc.bak"} {
		if ProtectedWrite(p, PathEnv{}) {
			t.Errorf("ProtectedWrite(%s) with no cwd = true, want false", p)
		}
	}
}
