package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A large GNU parallel directory doesn't crowd Claude Code's files out of
// the hard-link check: a second name for a hook in CLAUDE_CONFIG_DIR is still
// protected with more files under ~/.parallel than the check reads.
func TestParallelDirDoesNotCrowdOutHardLinks(t *testing.T) {
	env, inst := protectFixture(t)
	ccd := filepath.Join(filepath.Dir(env.Home), "ccd")
	env.ClaudeConfigDir = ccd
	hook := filepath.Join(ccd, "hooks", "h.sh")
	writeFile(t, hook, "#!/bin/sh\n")
	linked := filepath.Join(inst, "repo", "h.sh")
	if err := os.Link(hook, linked); err != nil {
		t.Fatal(err)
	}
	sem := filepath.Join(env.Home, ".parallel", "semaphores")
	for i := 0; i < maxAnchorFiles+100; i++ {
		writeFile(t, filepath.Join(sem, fmt.Sprintf("id-%04d", i)), "")
	}
	if !ProtectedWrite(linked, env) {
		t.Errorf("ProtectedWrite(hard link to a CLAUDE_CONFIG_DIR hook) = false with a full ~/.parallel, want true")
	}
	if why := LinkUnread(linked, env); why != "" {
		t.Errorf("the hook's other name is refused only as one niwa can't place (%s)", why)
	}
}

// A hard link to a parallel config file is protected, as one to any other
// protected file is.
func TestParallelConfigHardLink(t *testing.T) {
	env, inst := protectFixture(t)
	conf := filepath.Join(env.Home, ".parallel", "config")
	writeFile(t, conf, "\n")
	linked := filepath.Join(inst, "repo", "c")
	if err := os.Link(conf, linked); err != nil {
		t.Fatal(err)
	}
	if !ProtectedWrite(linked, env) {
		t.Errorf("ProtectedWrite(hard link to ~/.parallel/config) = false, want true")
	}
}

// parallel's citation marker isn't configuration, so writing it is no
// gate-write; a name below it, or a marker in a directory protected for
// another reason, still is.
func TestParallelWillCiteIsNotProtected(t *testing.T) {
	env, _ := protectFixture(t)
	ph := filepath.Join(filepath.Dir(env.Home), "phome")
	env.ParallelConfigDirs = []string{ph, filepath.Join(env.Home, ".niwa")}
	for p, want := range map[string]bool{
		filepath.Join(env.Home, ".parallel", "will-cite"):      false,
		filepath.Join(ph, "will-cite"):                         false,
		filepath.Join(env.Home, ".parallel", "will-cite", "x"): true,
		filepath.Join(env.Home, ".parallel", "will-cite2"):     true,
		filepath.Join(env.Home, ".niwa", "will-cite"):          true,
	} {
		if got := ProtectedWrite(p, env); got != want {
			t.Errorf("ProtectedWrite(%s) = %v, want %v", p, got, want)
		}
	}
	if ProtectedWrite(".parallel/will-cite", PathEnv{}) {
		t.Error("ProtectedWrite(.parallel/will-cite) with no cwd = true, want false")
	}
}

// parallel reads nothing from a repo's own .parallel, .parallelrc or
// .config/parallel, so those are ordinary files wherever the directory is
// known.
func TestParallelNamesInARepoAreNotProtected(t *testing.T) {
	env, inst := protectFixture(t)
	repo := filepath.Join(inst, "repo")
	for _, p := range []string{
		filepath.Join(repo, ".parallel", "config"),
		filepath.Join(repo, ".parallel"),
		filepath.Join(repo, ".parallelrc"),
		filepath.Join(repo, ".config", "parallel", "config"),
		"repo/.parallel/config",
	} {
		if ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = true, want false", p)
		}
	}
	env.Cwd = env.Home
	if !ProtectedWrite(".parallel/config", env) {
		t.Error("ProtectedWrite(.parallel/config) from home = false, want true")
	}
}

// A write protected only because it reaches parallel's configuration has its
// own operation reason and text, not the gate's-own-files one. Under the
// hook's home, where a role's ~/ entry may lift it, the text names the key
// that would, and a glob there says to name the files; elsewhere it says
// nothing lifts it.
func TestParallelConfigReason(t *testing.T) {
	env, inst := protectFixture(t)
	repo := filepath.Join(inst, "repo")
	writeFile(t, filepath.Join(env.Home, ".parallel", "config"), "\n")
	nothing := []string{"GNU parallel's configuration", "later parallel runs", "ask a person to change it", "nothing lifts that for a session"}
	liftable := []string{"GNU parallel's configuration", "[authority.roles.<name>] writes"}
	for _, c := range []struct {
		cmd      string
		parallel bool
		want     []string
	}{
		{"echo x > " + filepath.Join(env.Home, ".parallel", "config"), true, liftable},
		{"rm -rf " + filepath.Join(env.Home, ".parallel"), true, liftable},
		{"rm " + filepath.Join(env.Home, ".parallel") + "/*", true, []string{"a glob (name the files)"}},
		{`cd "$D" && echo x > .parallel/config`, true, nothing},
		{"cp x /etc", true, nothing},
		{"echo x > " + filepath.Join(env.Home, ".gitconfig"), false, nil},
		{"rm -rf " + env.Home, false, nil},
	} {
		ops := gateWrites(c.cmd, repo, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", c.cmd)
			continue
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(notDispatched(false)), "default")
		wantVerdict(t, c.cmd, v, VerdictDeny)
		if got := ops[0].Reason == "parallel-config"; got != c.parallel {
			t.Errorf("%s: operation reason %q, want parallel-config %v", c.cmd, ops[0].Reason, c.parallel)
		}
		if !c.parallel && strings.Contains(v.Reason, "GNU parallel's configuration") {
			t.Errorf("%s: reason %q names GNU parallel's configuration", c.cmd, v.Reason)
		}
		for _, want := range c.want {
			if !strings.Contains(v.Reason, want) {
				t.Errorf("%s: reason %q doesn't say %q", c.cmd, v.Reason, want)
			}
		}
		if c.parallel && strings.Contains(v.Reason, "is a file or folder the gate protects") {
			t.Errorf("%s: reason %q names a protected file in general", c.cmd, v.Reason)
		}
	}
}
