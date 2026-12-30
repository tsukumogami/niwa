package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
)

// setRootTrust has Claude Code's user configuration say trust about every
// workspace root.
func setRootTrust(t *testing.T, trust rootTrust) {
	t.Helper()
	prev := workspaceRootTrust
	workspaceRootTrust = func(string) rootTrust { return trust }
	t.Cleanup(func() { workspaceRootTrust = prev })
}

// writeClaudeTable gives the workspace at root a [claude] table with body.
func writeClaudeTable(t *testing.T, root, body string) {
	t.Helper()
	text := "[workspace]\nname = \"test-ws\"\n\n[claude]\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(root, config.ConfigDir, config.ConfigFile), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestDispatch_WorkspaceTrust checks which dispatches the trust check refuses
// before anything is provisioned, and that every other goes on.
func TestDispatch_WorkspaceTrust(t *testing.T) {
	const byConfig = "trust_instances = true"
	for _, tc := range []struct {
		name    string
		trust   rootTrust
		claude  string
		overlay string
		refused bool
		// offersKey: the refusal offers trust_instances too.
		offersKey bool
		note      bool
	}{
		{name: "untrusted", trust: rootUntrusted, refused: true, offersKey: true},
		{name: "untrusted, the setting off", trust: rootUntrusted, claude: "trust_instances = false", refused: true, offersKey: true},
		{name: "untrusted, niwa kept out of the user config", trust: rootUntrusted, claude: "leave_user_config = true", refused: true},
		{name: "untrusted, the setting on", trust: rootUntrusted, claude: byConfig},
		{name: "untrusted, the setting on in the overlay", trust: rootUntrusted, overlay: "[claude]\n" + byConfig + "\n"},
		{name: "untrusted, the workspace refuses the overlay's", trust: rootUntrusted, claude: "trust_instances = false", overlay: "[claude]\n" + byConfig + "\n", refused: true, offersKey: true},
		{name: "trusted", trust: rootTrusted},
		{name: "no configuration yet", trust: rootTrustNoConfig},
		{name: "unreadable", trust: rootTrustUnknown, note: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := setupDispatchWorkspace(t)
			chdir(t, root)
			f := installDispatchFakes(t, root)
			dispatchDetach = true
			setHostConfig(t, "")
			if tc.overlay != "" {
				registerSource(t, "test-ws", "")
				plantConventionOverlay(t, "test-ws", tc.overlay)
			}
			writeClaudeTable(t, root, tc.claude)
			setRootTrust(t, tc.trust)

			_, stderr, err := runDispatchCmd(t, "do a thing")
			if got := strings.Contains(stderr, "couldn't read Claude Code's user configuration"); got != tc.note {
				t.Errorf("unreadable note printed = %v, want %v; stderr:\n%s", got, tc.note, stderr)
			}
			if !tc.refused {
				if err != nil || f.launchCalled != 1 {
					t.Fatalf("err %v, launched %d times; want the dispatch to go on", err, f.launchCalled)
				}
				return
			}
			var dr *dispatchRefusal
			if !errors.As(err, &dr) || dr.reason != clidoc.ReasonWorkspaceUntrusted {
				t.Fatalf("err = %v, want a %s refusal", err, clidoc.ReasonWorkspaceUntrusted)
			}
			if !strings.Contains(err.Error(), "cd "+root+" && claude") {
				t.Errorf("the refusal doesn't give the command for the root: %v", err)
			}
			if got := strings.Contains(err.Error(), "trust_instances = true"); got != tc.offersKey {
				t.Errorf("offers trust_instances = %v, want %v: %v", got, tc.offersKey, err)
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d and launched %d, want nothing created", f.provisionCalled, f.launchCalled)
			}
		})
	}
}

// TestDispatch_WorkspaceTrustIsClaudeCodes checks a Codex dispatch doesn't ask
// Claude Code's configuration.
func TestDispatch_WorkspaceTrustIsClaudeCodes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchDetach = true
	dispatchHarness = "codex"
	setRootTrust(t, rootUntrusted)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil || f.launchCalled != 1 {
		t.Fatalf("err %v, launched %d times; stderr:\n%s", err, f.launchCalled, stderr)
	}
}

// TestDispatch_LaunchRefusedForTrustNamesTheRoot checks a launch Claude Code
// refuses for trust says to trust the workspace root, unless the root already
// is, and that another failure is left as it was.
func TestDispatch_LaunchRefusedForTrustNamesTheRoot(t *testing.T) {
	untrusted := childoutput.Said(errors.New("exit status 1"), "Workspace not trusted. Run claude in /ws/test-ws+x first")
	for _, tc := range []struct {
		name  string
		err   error
		trust rootTrust
		want  bool
	}{
		{"refused for trust", untrusted, rootTrustNoConfig, true},
		{"the root is trusted", untrusted, rootTrusted, false},
		{"another failure", errors.New("boom"), rootTrustNoConfig, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := setupDispatchWorkspace(t)
			chdir(t, root)
			f := installDispatchFakes(t, root)
			dispatchDetach = true
			setRootTrust(t, tc.trust)
			dispatchLaunch = func(context.Context, launchRequest) error { return tc.err }

			_, _, err := runDispatchCmd(t, "do a thing")
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want it to wrap the launch's", err)
			}
			if got := strings.Contains(err.Error(), "what needs trust is the workspace root, "+root); got != tc.want {
				t.Errorf("names the root = %v, want %v: %v", got, tc.want, err)
			}
			if f.destroyCalled != 1 {
				t.Errorf("destroyed %d instances, want the rollback's one", f.destroyCalled)
			}
		})
	}
}

// TestWorkspaceRootTrust reads each answer from a user configuration.
func TestWorkspaceRootTrust(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	key, err := claudetrust.Key(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		want       rootTrust
	}{
		{"none", "", rootTrustNoConfig},
		{"another directory trusted", `{"projects":{"/elsewhere":{"hasTrustDialogAccepted":true}}}`, rootUntrusted},
		{"the parent trusted", `{"projects":{"` + filepath.Dir(key) + `":{"hasTrustDialogAccepted":true}}}`, rootTrusted},
		{"not JSON", "{", rootTrustUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.body != "" {
				if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(tc.body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := workspaceRootTrust(root); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

// TestInitTrustNote checks init says a dispatch won't start only where one
// wouldn't.
func TestInitTrustNote(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		trust      rootTrust
		want       bool
	}{
		{"untrusted", "", rootUntrusted, true},
		{"no configuration yet", "", rootTrustNoConfig, true},
		{"unreadable", "", rootTrustUnknown, false},
		{"trusted", "", rootTrusted, false},
		{"the setting on", "[claude]\ntrust_instances = true\n", rootUntrusted, false},
		{"Codex by default", "default_agent = \"codex\"\n", rootUntrusted, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setupDispatchWorkspace(t)
			t.Setenv("NIWA_DISPATCH_HARNESS", "")
			setHostConfig(t, "")
			setRootTrust(t, tc.trust)
			text := "[workspace]\nname = \"test-ws\"\n" + tc.body
			if err := os.WriteFile(filepath.Join(root, config.ConfigDir, config.ConfigFile), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			note := initTrustNote(root)
			if got := strings.Contains(note, "cd "+root+" && claude"); got != tc.want || (note != "") != tc.want {
				t.Errorf("note = %q, want one: %v", note, tc.want)
			}
		})
	}
}
