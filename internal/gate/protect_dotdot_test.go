package gate

import (
	"os"
	"path/filepath"
	"testing"
)

// linkTo makes name a link to target, with name's directory.
func linkTo(t *testing.T, target, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

// The system goes up from where a link leads, so <link>/.. isn't the
// directory the link is in. A path is protected when either reading of its
// .. is.
func TestDotDotAfterALink(t *testing.T) {
	env, inst := protectFixture(t)
	pd := filepath.Join(env.Home, ".parallel")
	writeFile(t, filepath.Join(pd, "config"), "\n")
	writeFile(t, filepath.Join(pd, "tmp", "x"), "")
	writeFile(t, filepath.Join(pd, "semaphores", "id-x", "1"), "")
	writeFile(t, filepath.Join(env.Home, "work", "a"), "")
	repo := filepath.Join(inst, "repo")
	linkTo(t, "../semaphores", filepath.Join(pd, "tmp", "l"))
	linkTo(t, filepath.Join(env.Home, "work"), filepath.Join(repo, "w"))
	linkTo(t, filepath.Join(env.Home, "work"), filepath.Join(pd, "tmp", "out"))
	// A link whose own target goes up from another link.
	linkTo(t, "l/../config", filepath.Join(pd, "tmp", "through"))

	for _, p := range []string{
		pd + "/tmp/l/../config",
		pd + "/tmp/l/id-x/../../config",
		pd + "/tmp/l/..",
		pd + "/tmp/out/../.zshrc",
		pd + "/tmp/through",
		repo + "/w/../.zshrc",
		repo + "/w/../.config/niwa/config.toml",
		repo + "/w/..",
		"repo/w/../.zshrc",
		// Going up by name reaches these, whatever the link leads to.
		repo + "/w/../../.niwa/authority.json",
		pd + "/tmp/out/../../config",
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	for _, c := range []string{
		"echo x > " + pd + "/tmp/l/../config",
		"cp x " + pd + "/tmp/l/../config",
		"rm -f " + pd + "/tmp/l/../config",
		"tee " + pd + "/tmp/l/../config < x",
		"rm -f " + pd + "/tmp/l/../conf*",
		"cd " + pd + "/tmp/l && echo x > ../config",
		"cd " + pd + "/tmp/l && rm -f ../conf*",
		"cd " + pd + "/tmp && echo x > l/../config",
		// rsync reads a relative backup directory from its destination.
		"rsync -b --backup-dir=../config x " + pd + "/tmp/l",
		"echo x > " + repo + "/w/../.zshrc",
		"cd repo/w && echo x > ../.zshrc",
		"rm -f repo/w/../.zsh*",
	} {
		// The glob's file has to be there to match.
		writeFile(t, filepath.Join(env.Home, ".zshrc"), "\n")
		if ops := gateWrites(c, inst, env); len(ops) == 0 {
			t.Errorf("%s: no gate-write", c)
		}
	}
}

// A .. through a link that leads to neither reading's protected file stays
// writable.
func TestDotDotAfterAnOrdinaryLink(t *testing.T) {
	env, inst := protectFixture(t)
	pd := filepath.Join(env.Home, ".parallel")
	writeFile(t, filepath.Join(pd, "tmp", "a", "b", "f"), "")
	writeFile(t, filepath.Join(env.Home, "work", "a", "f"), "")
	repo := filepath.Join(inst, "repo")
	writeFile(t, filepath.Join(repo, "pkg", "sub", "f"), "")
	linkTo(t, "pkg/sub", filepath.Join(repo, "s"))
	linkTo(t, filepath.Join(env.Home, "work", "a"), filepath.Join(repo, "w"))
	linkTo(t, "a/b", filepath.Join(pd, "tmp", "l"))
	for _, p := range []string{
		repo + "/s/../f",
		repo + "/s/../../main.go",
		repo + "/w/../notes",
		repo + "/pkg/../main.go",
		repo + "/missing/../f",
		pd + "/tmp/l/../f",
		pd + "/tmp/a/../f",
	} {
		if ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = true, want false", p)
		}
	}
	for _, c := range []string{
		"echo x > " + repo + "/s/../f",
		"cd repo/s && echo x > ../f",
		"cd repo/s && rm -f ../f*",
		"cd " + pd + "/tmp/l && echo x > ../f",
		"rm -f " + pd + "/tmp/l/../*",
		// Making the link is itself a write among parallel's working files.
		"cd " + pd + "/tmp && ln -s ../semaphores k",
	} {
		if ops := gateWrites(c, inst, env); len(ops) != 0 {
			t.Errorf("%s: %+v, want no gate-write", c, ops)
		}
	}
}

// The wording follows the same readings: the wake pass's files, and a
// directory refused for what it holds.
func TestDotDotAfterALinkReasons(t *testing.T) {
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(env.Home, ".niwa", "wake", "on"), "")
	writeFile(t, filepath.Join(env.Home, ".niwa", "wake", "sessions", "s"), "")
	writeFile(t, filepath.Join(env.Home, "work", "a"), "")
	repo := filepath.Join(inst, "repo")
	linkTo(t, filepath.Join(env.Home, ".niwa", "wake", "sessions"), filepath.Join(repo, "r"))
	linkTo(t, filepath.Join(env.Home, "work"), filepath.Join(repo, "w"))
	if !WakeWrite(repo+"/r/../on", env) {
		t.Error("WakeWrite(repo/r/../on) = false, want true")
	}
	ops := gateWrites("echo x > repo/r/../on", inst, env)
	if len(ops) != 1 || ops[0].Reason != ReasonWakeFiles {
		t.Errorf("a wake file after a link's ..: %+v, want the wake reason", ops)
	}
	if !enclosesProtected(repo+"/w/..", env) {
		t.Error("enclosesProtected(repo/w/..) = false, want true: it is the home directory")
	}
	if enclosesProtected(repo+"/r/..", env) {
		t.Error("enclosesProtected(repo/r/..) = true, want false: it is ~/.niwa/wake")
	}
}
