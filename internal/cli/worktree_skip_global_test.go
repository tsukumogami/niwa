package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// `niwa init --skip-global` leaves the personal config out, and a worktree
// follows the choice its instance's state holds. `niwa create` copies it there;
// these tests make no instance with it, so they write the state themselves.
// Every config here is made up and is under the fixture's temporary home.

const (
	skipGlobalState = `{"instance_name":"inst","skip_global":true}`
	followsState    = `{"instance_name":"inst"}`
)

// newEnvFixture is newVerdictFixture with an env file configured for the repo,
// and present in its clone under names. The fixture turns Claude off for the
// repo, and its env files with it, so this turns it on.
func newEnvFixture(t *testing.T, extra string, names ...string) *verdictFixture {
	t.Helper()
	f := newVerdictFixture(t, "\n[env.vars]\nPLAIN = \"yes\"\n"+extra)
	path := sessionlist.WorkspaceConfigPath(f.ws)
	ws, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, path, strings.Replace(string(ws), "enabled = false", "enabled = true", 1))
	for _, name := range names {
		putFile(t, filepath.Join(f.repoPath, name), "PLAIN=yes\n")
	}
	return f
}

func (f *verdictFixture) putState(t *testing.T, state string) {
	t.Helper()
	putFile(t, filepath.Join(f.root, ".niwa", "instance.json"), state)
}

func hasFile(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// The personal config names .env.local, nothing else names an env file, and
// `niwa create --skip-global` wrote the clone's under the default name.
func TestWorktreeSetup_SkipGlobalLeavesThePersonalEnvOutputOut(t *testing.T) {
	for _, route := range worktreeRoutes {
		t.Run(route.name, func(t *testing.T) {
			f := newEnvFixture(t, "", ".local.env")
			f.putState(t, skipGlobalState)
			setUp := route.ready(t, f)
			putFile(t, personalConfigPath(os.Getenv("HOME")), "[global]\nenv_output = \".env.local\"\n")

			_, stderr, err := setUp()
			if err != nil {
				t.Fatalf("%v\nstderr:\n%s", err, stderr)
			}
			wt := onlyWorktree(t, f).WorktreePath
			if !hasFile(t, filepath.Join(wt, ".local.env")) {
				t.Error("the worktree has no .local.env")
			}
			if hasFile(t, filepath.Join(wt, ".env.local")) {
				t.Error("the worktree has the .env.local only the personal config names")
			}
		})
	}
}

// Reading a personal config that can't be used gives a warning, so no warning
// also shows that the file wasn't read.
func TestWorktreeSetup_SkipGlobalSaysNothingOfABrokenPersonalConfig(t *testing.T) {
	for _, route := range worktreeRoutes {
		for _, tc := range brokenPersonalConfigs {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				f := newVerdictFixture(t, "")
				f.putState(t, skipGlobalState)
				setUp := route.ready(t, f)
				tc.put(t, personalConfigPath(os.Getenv("HOME")))

				stdout, stderr, err := setUp()
				if err != nil {
					t.Fatalf("%v\nstderr:\n%s", err, stderr)
				}
				for _, part := range []string{"niwa.toml", "personal config", "env_output", personalKey, personalValue} {
					if strings.Contains(stdout+stderr, part) {
						t.Errorf("the output holds %q\nstdout:\n%s\nstderr:\n%s", part, stdout, stderr)
					}
				}
			})
		}
	}
}

// Without the choice, the personal env_output is the one a worktree uses.
func TestWorktreeSetup_UsesThePersonalEnvOutputWithoutSkipGlobal(t *testing.T) {
	for _, route := range worktreeRoutes {
		t.Run(route.name, func(t *testing.T) {
			f := newEnvFixture(t, "", ".env.local")
			f.putState(t, followsState)
			putFile(t, personalConfigPath(os.Getenv("HOME")), "[global]\nenv_output = \".env.local\"\n")

			_, stderr, err := route.ready(t, f)()
			if err != nil {
				t.Fatalf("%v\nstderr:\n%s", err, stderr)
			}
			wt := onlyWorktree(t, f).WorktreePath
			if !hasFile(t, filepath.Join(wt, ".env.local")) {
				t.Error("the worktree has no .env.local")
			}
			if hasFile(t, filepath.Join(wt, ".local.env")) {
				t.Error("the worktree has an env file under the default name")
			}
		})
	}
}

// The machine config is another file, and the choice isn't about it: its
// host-local layer reaches the worktree's Claude session env all the same.
func TestWorktreeSetup_SkipGlobalKeepsTheHostLayer(t *testing.T) {
	for _, route := range worktreeRoutes {
		t.Run(route.name, func(t *testing.T) {
			f := newEnvFixture(t, "\n[claude.env.vars]\nCLEARED = \"workspace\"\nCHANGED = \"workspace\"\nKEPT = \"workspace\"\n", ".local.env")
			f.putState(t, skipGlobalState)
			setUp := route.ready(t, f)
			putFile(t, machineConfigPath(t), "[claude.env]\nunset = [\"CLEARED\"]\n[claude.env.vars]\nCHANGED = \"host\"\n")

			_, stderr, err := setUp()
			if err != nil {
				t.Fatalf("%v\nstderr:\n%s", err, stderr)
			}
			data, err := os.ReadFile(filepath.Join(onlyWorktree(t, f).WorktreePath, ".claude", "settings.local.json"))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Env map[string]string `json:"env"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			if _, ok := doc.Env["CLEARED"]; ok || doc.Env["CHANGED"] != "host" || doc.Env["KEPT"] != "workspace" {
				t.Errorf("the worktree's session env = %v, want the host layer applied", doc.Env)
			}
		})
	}
}

// unreadableStates are instance states niwa can't read a choice from.
var unreadableStates = map[string]string{
	"written by a newer niwa": `{"schema_version":9999,"instance_name":"inst","skip_global":true}`,
	"not JSON":                `{"instance_name":`,
}

// Without the state niwa can't tell whether the choice was made, so it leaves
// the personal config out and says that its env_output wasn't used.
func TestWorktreeSetup_LeavesThePersonalConfigOutWhenTheStateCannotBeRead(t *testing.T) {
	for _, route := range worktreeRoutes {
		for name, state := range unreadableStates {
			t.Run(route.name+"/"+name, func(t *testing.T) {
				f := newEnvFixture(t, "", ".local.env")
				setUp := route.ready(t, f)
				path := personalConfigPath(os.Getenv("HOME"))
				putFile(t, path, "[global]\nenv_output = \".env.local\"\n[global.env.vars]\n"+personalKey+" = \""+personalValue+"\"\n")
				f.putState(t, state)

				stdout, stderr, err := setUp()
				if err != nil {
					t.Fatalf("%v\nstderr:\n%s", err, stderr)
				}
				wt := onlyWorktree(t, f).WorktreePath
				if !hasFile(t, filepath.Join(wt, ".local.env")) || hasFile(t, filepath.Join(wt, ".env.local")) {
					t.Error("the worktree's env file isn't the default one")
				}
				want := "niwa: warning: " + path + ": the personal config was left out, because without the instance's state niwa can't tell whether --skip-global was chosen; " +
					"its env_output, if it has one, wasn't used for this worktree"
				if got := personalWarnings(stderr); len(got) != 1 || got[0] != want {
					t.Errorf("warnings about the personal config:\n%s\nwant only:\n%s", strings.Join(got, "\n"), want)
				}
				if strings.Contains(stdout+stderr, personalKey) || strings.Contains(stdout+stderr, personalValue) {
					t.Errorf("the output quotes the file\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
				}
				if route.pathOnly && stdout != wt+"\n" {
					t.Errorf("stdout = %q, want only the worktree's path", stdout)
				}
			})
		}
	}
}

// The set-up can stop on the env file only the personal config named. The
// warning above the error is what says why.
func TestWorktreeCreate_NamesTheUnreadableStateBehindAMissingEnvFile(t *testing.T) {
	f := newEnvFixture(t, "", ".env.local")
	putFile(t, personalConfigPath(os.Getenv("HOME")), "[global]\nenv_output = \".env.local\"\n")
	f.putState(t, unreadableStates["written by a newer niwa"])
	_, stderr, err := f.run(t, f.repoPath, "worktree", "create", f.repo, "try")
	if err == nil || !strings.Contains(err.Error(), "no materialized env output at ") {
		t.Fatalf("worktree create = %v, want the missing env file named", err)
	}
	if got := personalWarnings(stderr); len(got) != 1 || !strings.HasSuffix(got[0], "wasn't used for this worktree") {
		t.Errorf("warnings about the personal config:\n%s", strings.Join(got, "\n"))
	}
}

// With no personal niwa.toml there is nothing to leave out.
func TestWorktreeCreate_SaysNothingOfAPersonalConfigThatIsNotThere(t *testing.T) {
	for name, state := range unreadableStates {
		t.Run(name, func(t *testing.T) {
			f := newVerdictFixture(t, "")
			f.putState(t, state)
			if _, stderr, _ := createWorktree(t, f); len(personalWarnings(stderr)) != 0 {
				t.Errorf("stderr is about the personal config:\n%s", stderr)
			}
		})
	}
}
