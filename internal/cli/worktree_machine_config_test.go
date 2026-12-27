package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testutil/brokentoml"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The machine config, ~/.config/niwa/config.toml, has the last word on a
// Claude session's env, in a worktree too. One that fails to load is reported
// the way apply reports it, and the worktree is set up without that layer.
// Every config here is made up and is under the fixture's temporary home.

// machineConfigPath is where niwa looks for the machine config of the test's
// home.
func machineConfigPath(t *testing.T) string {
	t.Helper()
	path, err := config.GlobalConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// worktreeRoutes are the ways niwa sets up a worktree's content. ready makes
// what has to be there first (for a re-sync, the worktree itself) and returns
// the set-up under test.
var worktreeRoutes = []struct {
	name  string
	ready func(t *testing.T, f *verdictFixture) func() (stdout, stderr string, err error)
	// pathOnly says the route's stdout is the worktree's path and nothing else.
	pathOnly bool
}{
	{name: "worktree create", ready: func(t *testing.T, f *verdictFixture) func() (string, string, error) {
		return func() (string, string, error) {
			return f.run(t, f.repoPath, "worktree", "create", f.repo, "try")
		}
	}},
	{name: "worktree apply", ready: func(t *testing.T, f *verdictFixture) func() (string, string, error) {
		_, _, st := createWorktree(t, f)
		return func() (string, string, error) {
			return f.run(t, f.root, "worktree", "apply", st.SessionID)
		}
	}},
	{name: "apply in the worktree", ready: func(t *testing.T, f *verdictFixture) func() (string, string, error) {
		_, _, st := createWorktree(t, f)
		return func() (string, string, error) {
			var out, errOut bytes.Buffer
			applyCmd.SetOut(&out)
			applyCmd.SetErr(&errOut)
			defer func() { applyCmd.SetOut(nil); applyCmd.SetErr(nil) }()
			err := runApplyWorktreeScope(applyCmd, &workspace.ApplyScope{
				Worktree: workspace.WorktreeTarget{WorktreePath: st.WorktreePath, InstanceRoot: f.root},
			})
			return out.String(), errOut.String(), err
		}
	}},
	{name: "WorktreeCreate hook", pathOnly: true, ready: func(t *testing.T, f *verdictFixture) func() (string, string, error) {
		return func() (string, string, error) {
			return runFromHook(t, f.repoPath, mustHookJSON(t, map[string]any{
				"hook_event_name": "WorktreeCreate",
				"session_id":      "claude-sid-123",
				"cwd":             f.repoPath,
				"name":            "try",
			}))
		}
	}},
}

// linesWith are the lines of text that hold part.
func linesWith(text, part string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, part) {
			out = append(out, line)
		}
	}
	return out
}

const hostLayerNotApplied = "host-local env layer not applied"

func TestWorktreeSetup_ReportsAMachineConfigThatFailsToLoad(t *testing.T) {
	for _, route := range worktreeRoutes {
		for _, tc := range brokentoml.Cases {
			t.Run(route.name+"/"+tc.Name, func(t *testing.T) {
				f := newVerdictFixture(t, "")
				setUp := route.ready(t, f)
				putFile(t, machineConfigPath(t), tc.Content)
				_, loadErr := config.LoadGlobalConfig()
				if loadErr == nil {
					t.Fatal("the made-up machine config loads")
				}

				stdout, stderr, err := setUp()
				if err != nil {
					t.Fatalf("%v\nstderr:\n%s", err, stderr)
				}
				st := onlyWorktree(t, f)
				want := "niwa: warning: " + hostLayerNotApplied + ": " + loadErr.Error()
				if got := linesWith(stderr, hostLayerNotApplied); len(got) != 1 || got[0] != want {
					t.Errorf("warnings:\n%s\nwant only:\n%s\nstderr:\n%s", strings.Join(got, "\n"), want, stderr)
				}
				if !strings.Contains(want, "config.toml, line 2: ") {
					t.Errorf("%q doesn't name the file and the line", want)
				}
				if strings.Contains(stdout+stderr, tc.Value) {
					t.Errorf("the output holds %q from the file\nstdout:\n%s\nstderr:\n%s", tc.Value, stdout, stderr)
				}
				if route.pathOnly && stdout != st.WorktreePath+"\n" {
					t.Errorf("stdout = %q, want only the worktree's path", stdout)
				}
			})
		}
	}
}

// A machine config that loads but declares something niwa can't apply stops the
// set-up, as it stops an apply, and the error doesn't quote the value.
func TestWorktreeSetup_StopsOnAHostLayerItCannotApply(t *testing.T) {
	for _, route := range worktreeRoutes {
		t.Run(route.name, func(t *testing.T) {
			f := newVerdictFixture(t, "")
			setUp := route.ready(t, f)
			putFile(t, machineConfigPath(t), "[claude.env.vars]\nMADE_UP_KEY = \"vault://made-up-value\"\n")

			_, stderr, err := setUp()
			if err == nil || !strings.Contains(err.Error(), "machine config host-local env: [claude.env.vars] MADE_UP_KEY: ") {
				t.Fatalf("set-up = %v, want the refused key named", err)
			}
			if strings.Contains(stderr+err.Error(), "made-up-value") {
				t.Errorf("the value is quoted: %v\nstderr:\n%s", err, stderr)
			}
			if got := linesWith(stderr, hostLayerNotApplied); len(got) != 0 {
				t.Errorf("the refusal is also a warning: %q", got)
			}
		})
	}
}
