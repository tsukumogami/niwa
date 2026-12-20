package gate

import (
	"os"
	"path/filepath"
	"testing"
)

// parallel keeps its own working files in ~/.parallel/tmp and
// ~/.parallel/semaphores, and people clean them up, so neither they nor what
// they hold is protected. Directories of those names anywhere else in
// parallel's configuration are.
func TestParallelWorkDirsAreNotProtected(t *testing.T) {
	env, inst := protectFixture(t)
	ph := filepath.Join(filepath.Dir(env.Home), "phome")
	env.ParallelConfigDirs = []string{ph}
	pd := filepath.Join(env.Home, ".parallel")
	writeFile(t, filepath.Join(pd, "config"), "\n")
	writeFile(t, filepath.Join(pd, "tmp", "host", "load"), "")
	writeFile(t, filepath.Join(pd, "semaphores", "id-x", "1"), "")
	for p, want := range map[string]bool{
		filepath.Join(pd, "tmp"):                     false,
		filepath.Join(pd, "tmp", "host", "load"):     false,
		filepath.Join(pd, "tmp", "new"):              false,
		filepath.Join(pd, "semaphores"):              false,
		filepath.Join(pd, "semaphores", "id-x", "1"): false,
		pd:                               true,
		filepath.Join(pd, "tmpx"):        true,
		filepath.Join(pd, "prof", "tmp"): true,
		pd + "/tmp/../config":            true,
		filepath.Join(ph, "tmp", "x"):    true,
		filepath.Join(env.Home, ".config", "parallel", "tmp"):  true,
		filepath.Join("/etc", "parallel", "semaphores", "x"):   true,
		filepath.Join(env.Home, ".parallel", "will-cite", "x"): true,
	} {
		if got := ProtectedWrite(p, env); got != want {
			t.Errorf("ProtectedWrite(%s) = %v, want %v", p, got, want)
		}
	}
	for _, c := range []string{
		"rm -rf " + pd + "/tmp",
		"rm -rf " + pd + "/tmp " + pd + "/semaphores",
		"rm -rf " + pd + "/tmp/*",
		"rm " + pd + "/semaphores/id-x/1",
		"echo x > " + pd + "/tmp/new",
		`cd "$D" && rm -rf .parallel/tmp .parallel/semaphores/id-x`,
	} {
		if ops := gateWrites(c, inst, env); len(ops) != 0 {
			t.Errorf("%s: %+v, want no gate-write", c, ops)
		}
	}
	for _, c := range []string{
		"rm -rf " + pd + "/tmp/../config",
		"rm -rf " + pd + "/*",
		`cd "$D" && rm -rf .parallel`,
		`cd "$D" && echo x > .config/parallel/tmp/x`,
	} {
		if ops := gateWrites(c, inst, env); len(ops) == 0 {
			t.Errorf("%s: no gate-write", c)
		}
	}
}

// A link inside parallel's working directories that leads to protected
// files, or a hard link to one, is still protected, and so is a
// PARALLEL_HOME set inside them.
func TestParallelWorkDirsLeadingOut(t *testing.T) {
	env, inst := protectFixture(t)
	pd := filepath.Join(env.Home, ".parallel")
	conf := filepath.Join(pd, "config")
	writeFile(t, conf, "\n")
	writeFile(t, filepath.Join(pd, "tmp", "x"), "")
	for name, to := range map[string]string{
		"up":   pd,
		"conf": conf,
		"hook": filepath.Join(inst, ".claude", "hooks"),
	} {
		if err := os.Symlink(to, filepath.Join(pd, "tmp", name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(conf, filepath.Join(pd, "tmp", "hard")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pd, filepath.Join(pd, "semaphores")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"tmp/up/config", "tmp/conf", "tmp/hook/h.sh", "tmp/hard", "semaphores/config"} {
		if !ProtectedWrite(filepath.Join(pd, p), env) {
			t.Errorf("ProtectedWrite(~/.parallel/%s) = false, want true", p)
		}
	}
	env.ParallelConfigDirs = []string{filepath.Join(pd, "tmp", "ph")}
	for _, p := range []string{"tmp/ph/config", "tmp/ph", "tmp"} {
		if !ProtectedWrite(filepath.Join(pd, p), env) {
			t.Errorf("ProtectedWrite(~/.parallel/%s) with PARALLEL_HOME inside tmp = false, want true", p)
		}
	}
}

// With ~/.parallel a link to a dotfiles directory, its working directories
// are open under both names and its config under neither.
func TestParallelWorkDirsThroughALinkedHome(t *testing.T) {
	env, _ := protectFixture(t)
	real := filepath.Join(env.Home, "dotfiles", "par")
	writeFile(t, filepath.Join(real, "config"), "\n")
	writeFile(t, filepath.Join(real, "tmp", "x"), "")
	if err := os.Symlink(real, filepath.Join(env.Home, ".parallel")); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(env.Home, ".parallel"), real} {
		if ProtectedWrite(filepath.Join(d, "tmp", "x"), env) {
			t.Errorf("ProtectedWrite(%s/tmp/x) = true, want false", d)
		}
		if !ProtectedWrite(filepath.Join(d, "config"), env) {
			t.Errorf("ProtectedWrite(%s/config) = false, want true", d)
		}
	}
}

// A hard link to one of parallel's working files isn't protected: the file
// isn't configuration under either name.
func TestParallelWorkFileHardLink(t *testing.T) {
	env, inst := protectFixture(t)
	f := filepath.Join(env.Home, ".parallel", "tmp", "x")
	writeFile(t, f, "")
	linked := filepath.Join(inst, "repo", "x")
	if err := os.Link(f, linked); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{f, linked} {
		if ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = true, want false", p)
		}
	}
}
