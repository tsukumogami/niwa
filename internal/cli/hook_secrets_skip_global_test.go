package cli

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// A personal config with nothing wrong is left out too: the command gets the
// workspace's value, not the personal one.
func TestCleanupUsesNoPersonalValueWithSkipGlobal(t *testing.T) {
	const personalValue = "fake-mine"
	for _, skip := range []bool{true, false} {
		t.Run(fmt.Sprintf("skip-global %t", skip), func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			useTwoVaults(t, "[global.env.secrets]\nSTORE_ACCESS_KEY = \""+personalValue+"\"\n")
			if err := workspace.SaveState(f.root, &workspace.InstanceState{SkipGlobal: skip}); err != nil {
				t.Fatal(err)
			}
			body, log := lengthsGate(t)
			appendConfigText(t, f.root, teamVaultDecls)
			appendBeforeRemoveConfig(t, f.root, body)

			if out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
				t.Fatalf("cleanup failed: %v\n%s%s", err, out, errOut)
			}
			first := len(personalValue)
			if skip {
				first = len(teamSecretValue)
			}
			if got, want := readCleanupLog(t, log), fmt.Sprintf("%d %d\n", first, len(teamSecretValue)); got != want {
				t.Errorf("the command saw secrets of lengths %q, want %q", got, want)
			}
		})
	}
}

// When the state that holds the choice can't be read, niwa can't tell whether
// the personal config counts, so no listed name gets a value.
func TestHookSecretsRequestWithAnUnreadableStateFindsNoPersonalConfig(t *testing.T) {
	root := setupHookWorkspace(t, true)
	cfg, err := loadWorkspaceConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, workspace.StateDir, workspace.StateFile), "{")
	req := hookSecretsRequest(root, cfg, nil, 0)
	if req.GlobalConfigErr == nil || req.GlobalConfigDir != "" {
		t.Errorf("dir %q, error %v; want an error and no directory", req.GlobalConfigDir, req.GlobalConfigErr)
	}
}

// `niwa init --skip-global` leaves the personal config out of a workspace, for
// a removal command's secrets as for apply: whatever is wrong with it, the
// command gets the workspace's values. Without the flag the same config keeps
// the instance.
func TestCleanupReadsThePersonalConfigOnlyWhereApplyDoes(t *testing.T) {
	for _, c := range personalCases {
		for _, skip := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, skip-global %t", c.name, skip), func(t *testing.T) {
				f := newCleanupFixture(t)
				f.seed(t, tgtAlpha)
				useTwoVaults(t, c.personal)
				if err := workspace.SaveState(f.root, &workspace.InstanceState{SkipGlobal: skip}); err != nil {
					t.Fatal(err)
				}
				body, log := lengthsGate(t)
				appendConfigText(t, f.root, teamVaultDecls)
				appendBeforeRemoveConfig(t, f.root, body)

				out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
				if !skip {
					assertCommandNotStarted(t, log)
					assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
					assertCleanupKeptAll(t, f, tgtAlpha)
					return
				}
				if err != nil {
					t.Fatalf("cleanup failed: %v\n%s%s", err, out, errOut)
				}
				if got, want := readCleanupLog(t, log), fmt.Sprintf("%d %d\n", len(teamSecretValue), len(teamSecretValue)); got != want {
					t.Errorf("the command saw secrets of lengths %q, want %q", got, want)
				}
				assertNoTeamValue(t, out, errOut)
			})
		}
	}
}
