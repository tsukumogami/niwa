package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/tomlread"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// A personal niwa.toml that can't be used is named in one warning on standard
// error each time a worktree is set up, and the set-up goes on without it.
// Every personal config here is made up and is under the fixture's temporary
// home.

const (
	personalKey   = "MADE_UP_KEY"
	personalValue = "made-up-value-5150"
)

// personalConfigPath is where niwa looks for the personal config of home.
func personalConfigPath(home string) string {
	return filepath.Join(home, ".config", "niwa", "global", "niwa.toml")
}

// personalWarnings are the lines of stderr about the personal config.
func personalWarnings(stderr string) []string {
	var out []string
	for _, line := range strings.Split(stderr, "\n") {
		if strings.Contains(line, "personal config") {
			out = append(out, line)
		}
	}
	return out
}

// checkPersonalWarning fails unless stderr has exactly one line about the
// personal config, the one that says problem of the file at path, and neither
// stream holds the made-up key or value.
func checkPersonalWarning(t *testing.T, path, problem, stdout, stderr string) {
	t.Helper()
	want := "niwa: warning: " + path + ": the personal config " + problem +
		"; its env_output, if it has one, wasn't used for this worktree"
	switch got := personalWarnings(stderr); {
	case len(got) == 0:
		t.Errorf("niwa can't use %s and says nothing; stderr:\n%s", path, stderr)
	case len(got) > 1 || got[0] != want:
		t.Errorf("warnings about the personal config:\n%s\nwant only:\n%s", strings.Join(got, "\n"), want)
	}
	for _, secret := range []string{personalKey, personalValue} {
		if strings.Contains(stdout+stderr, secret) {
			t.Errorf("the output holds %q from the file\nstdout:\n%s\nstderr:\n%s", secret, stdout, stderr)
		}
	}
}

// brokenPersonalConfigs are the ways a personal niwa.toml can be there and not
// be usable. put makes the file at path.
var brokenPersonalConfigs = []struct {
	name    string
	put     func(t *testing.T, path string)
	problem string
}{
	{
		name: "not TOML",
		put: func(t *testing.T, path string) {
			putFile(t, path, "[global]\nenv_output = \".env.local\"\n[global.env.vars]\n"+personalKey+" = \""+personalValue+"\n")
		},
		problem: "could not be parsed (line 4)",
	},
	{
		name: "a value of the wrong type",
		put: func(t *testing.T, path string) {
			putFile(t, path, "[global]\nenv_output = \".env.local\"\nenv = \""+personalValue+"\"\n")
		},
		problem: "could not be parsed (line 3)",
	},
	{
		// The parse error's own text names the key.
		name: "a variable that isn't a string",
		put: func(t *testing.T, path string) {
			putFile(t, path, "[global]\nenv_output = \".env.local\"\n[global.env.vars]\n"+personalKey+" = [\""+personalValue+"\"]\n")
		},
		problem: "could not be parsed (line 3)",
	},
	{
		// The parser accepts this one; niwa's own check refuses it, with an
		// error that quotes both the key and the value.
		name: "a value niwa refuses",
		put: func(t *testing.T, path string) {
			putFile(t, path, "[global]\nenv_output = \".env.local\"\n[global.files]\n"+personalKey+" = \"../"+personalValue+"\"\n")
		},
		problem: "could not be loaded",
	},
	{
		name: "a file that can't be opened",
		put: func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root opens a file whatever its mode")
			}
			putFile(t, path, personalKey+" = \""+personalValue+"\"\n")
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
		},
		problem: "could not be read: permission denied",
	},
	{
		name: "a directory in the file's place",
		put: func(t *testing.T, path string) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		problem: "could not be read: is a directory",
	},
}

// createWorktree runs `niwa worktree create` and returns its output and the
// one worktree it leaves.
func createWorktree(t *testing.T, f *verdictFixture) (stdout, stderr string, st worktree.SessionLifecycleState) {
	t.Helper()
	stdout, stderr, err := f.run(t, f.repoPath, "worktree", "create", f.repo, "try")
	if err != nil {
		t.Fatalf("worktree create: %v\nstderr:\n%s", err, stderr)
	}
	return stdout, stderr, onlyWorktree(t, f)
}

func onlyWorktree(t *testing.T, f *verdictFixture) worktree.SessionLifecycleState {
	t.Helper()
	states, err := worktree.ListSessionLifecycleStates(f.sessionsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 {
		t.Fatalf("%d worktrees recorded, want 1", len(states))
	}
	if _, err := os.Stat(filepath.Join(states[0].WorktreePath, ".git")); err != nil {
		t.Fatalf("the worktree isn't there: %v", err)
	}
	return states[0]
}

func TestWorktreeCreate_NamesABrokenPersonalConfig(t *testing.T) {
	for _, tc := range brokenPersonalConfigs {
		t.Run(tc.name, func(t *testing.T) {
			f := newVerdictFixture(t, "")
			path := personalConfigPath(os.Getenv("HOME"))
			tc.put(t, path)
			stdout, stderr, _ := createWorktree(t, f)
			checkPersonalWarning(t, path, tc.problem, stdout, stderr)
		})
	}
}

// Standard output is the path Claude Code reads as the working directory, and
// nothing else.
func TestWorktreeFromHook_NamesABrokenPersonalConfigOnStderrOnly(t *testing.T) {
	for _, tc := range brokenPersonalConfigs {
		t.Run(tc.name, func(t *testing.T) {
			f := newVerdictFixture(t, "")
			path := personalConfigPath(os.Getenv("HOME"))
			tc.put(t, path)
			stdout, stderr, err := runFromHook(t, f.repoPath, mustHookJSON(t, map[string]any{
				"hook_event_name": "WorktreeCreate",
				"session_id":      "claude-sid-123",
				"cwd":             f.repoPath,
				"name":            "try",
			}))
			if err != nil {
				t.Fatalf("from-hook create: %v\nstderr:\n%s", err, stderr)
			}
			if want := onlyWorktree(t, f).WorktreePath + "\n"; stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
			checkPersonalWarning(t, path, tc.problem, stdout, stderr)
		})
	}
}

// Both ways to re-sync one worktree warn too.
func TestWorktreeApply_NamesABrokenPersonalConfig(t *testing.T) {
	f := newVerdictFixture(t, "")
	_, _, st := createWorktree(t, f)
	broken := brokenPersonalConfigs[0]
	path := personalConfigPath(os.Getenv("HOME"))
	broken.put(t, path)

	t.Run("worktree apply", func(t *testing.T) {
		stdout, stderr, err := f.run(t, f.root, "worktree", "apply", st.SessionID)
		if err != nil {
			t.Fatalf("worktree apply: %v\nstderr:\n%s", err, stderr)
		}
		checkPersonalWarning(t, path, broken.problem, stdout, stderr)
	})
	t.Run("apply in the worktree", func(t *testing.T) {
		var out, errOut bytes.Buffer
		applyCmd.SetOut(&out)
		applyCmd.SetErr(&errOut)
		defer func() { applyCmd.SetOut(nil); applyCmd.SetErr(nil) }()
		scope := &workspace.ApplyScope{Worktree: workspace.WorktreeTarget{WorktreePath: st.WorktreePath, InstanceRoot: f.root}}
		if err := runApplyWorktreeScope(applyCmd, scope); err != nil {
			t.Fatalf("apply: %v\nstderr:\n%s", err, errOut.String())
		}
		checkPersonalWarning(t, path, broken.problem, out.String(), errOut.String())
	})
}

// When only the personal config named the clone's env file, going on without it
// leaves nothing to inherit and the set-up fails, as it did before there was a
// warning. The warning is what says why.
func TestWorktreeCreate_NamesTheBrokenPersonalConfigBehindAMissingEnvFile(t *testing.T) {
	f := newVerdictFixture(t, "\n[env.vars]\nPLAIN = \"yes\"\n")
	// The fixture turns Claude off for the repo, and its env files with it.
	wsPath := sessionlist.WorkspaceConfigPath(f.ws)
	ws, err := os.ReadFile(wsPath)
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, wsPath, strings.Replace(string(ws), "enabled = false", "enabled = true", 1))
	putFile(t, filepath.Join(f.repoPath, ".env.local"), "PLAIN=yes\n")
	path := personalConfigPath(os.Getenv("HOME"))
	putFile(t, path, "[global]\nenv_output = \".env.local\"\n")
	if _, stderr, err := f.run(t, f.repoPath, "worktree", "create", f.repo, "before"); err != nil {
		t.Fatalf("worktree create with a valid file: %v\nstderr:\n%s", err, stderr)
	}

	broken := brokenPersonalConfigs[0]
	broken.put(t, path)
	stdout, stderr, err := f.run(t, f.repoPath, "worktree", "create", f.repo, "after")
	if err == nil || !strings.Contains(err.Error(), "no materialized env output at ") {
		t.Fatalf("worktree create = %v, want the missing env file named", err)
	}
	checkPersonalWarning(t, path, broken.problem, stdout, stderr+err.Error())
}

func TestWorktreeCreate_SaysNothingWithNoBrokenPersonalConfig(t *testing.T) {
	cases := map[string]func(t *testing.T, path string){
		"no folder": func(*testing.T, string) {},
		"no niwa.toml in the folder": func(t *testing.T, path string) {
			putFile(t, filepath.Join(filepath.Dir(path), "README.md"), "mine\n")
		},
		"a valid file": func(t *testing.T, path string) {
			putFile(t, path, "[global]\nenv_output = \".env.local\"\n")
		},
	}
	for name, put := range cases {
		t.Run(name, func(t *testing.T) {
			f := newVerdictFixture(t, "")
			path := personalConfigPath(os.Getenv("HOME"))
			put(t, path)
			_, stderr, _ := createWorktree(t, f)
			if got := personalWarnings(stderr); len(got) != 0 || strings.Contains(stderr, "env_output") {
				t.Errorf("stderr is about the personal config:\n%s", stderr)
			}
		})
	}
}

// A file past niwa's size limit is the one problem whose text names the file
// itself.
func TestWorktreeCreate_NamesAPersonalConfigThatIsTooLarge(t *testing.T) {
	f := newVerdictFixture(t, "")
	path := personalConfigPath(os.Getenv("HOME"))
	putFile(t, path, "# "+personalValue+strings.Repeat("x", tomlread.MaxBytes))
	stdout, stderr, _ := createWorktree(t, f)
	got := personalWarnings(stderr)
	if len(got) != 1 || !strings.HasPrefix(got[0], "niwa: warning: "+path+": the personal config could not be parsed: ") ||
		!strings.Contains(got[0], "is too large") {
		t.Errorf("warnings about the personal config:\n%s", strings.Join(got, "\n"))
	}
	if strings.Contains(stdout+stderr, personalValue) {
		t.Errorf("the output holds the file's text:\n%.2000s", stdout+stderr)
	}
}

// With neither HOME nor XDG_CONFIG_HOME, niwa can't tell whether there is a
// personal config, so it says that rather than that there is none.
func TestWorktreeCreate_SaysThePersonalConfigCouldNotBeLookedFor(t *testing.T) {
	f := newVerdictFixture(t, "")
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	_, stderr, _ := createWorktree(t, f)
	got := personalWarnings(stderr)
	if len(got) != 1 || !strings.HasPrefix(got[0], "niwa: warning: the personal config could not be looked for: ") ||
		!strings.HasSuffix(got[0], "; its env_output, if it has one, wasn't used for this worktree") {
		t.Errorf("warnings about the personal config:\n%s\nstderr:\n%s", strings.Join(got, "\n"), stderr)
	}
}
