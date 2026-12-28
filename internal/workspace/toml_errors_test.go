package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testutil/brokentoml"
	"github.com/tsukumogami/niwa/internal/vault"
)

func checkBrokenText(t *testing.T, got, want, value string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("got %q, want it to say %q", got, want)
	}
	if strings.Contains(got, value) {
		t.Errorf("the text repeats the file's %q: %s", value, got)
	}
}

// Each read of a file that isn't TOML names it and the line, and repeats
// nothing from it.
func TestEachReadOfABrokenFileNamesItAndQuotesNothing(t *testing.T) {
	reads := map[string]struct {
		file string
		want string
		read func(dir string) string
	}{
		"credentials": {"provider-auth.toml", "provider-auth.toml, line 2: not valid TOML;", func(dir string) string {
			_, err := LoadProviderAuth(dir)
			return errorText(err)
		}},
		"provenance marker": {ProvenanceFile, ProvenanceFile + ", line 2: not valid TOML;", func(dir string) string {
			_, err := ReadProvenance(dir)
			return errorText(err)
		}},
		"personal config, for a hook's secrets": {GlobalConfigOverrideFile, "the personal config could not be parsed (line 2)", func(dir string) string {
			return ResolveHookSecrets(t.Context(), HookSecretsRequest{
				Names: []string{"n"}, Config: &config.WorkspaceConfig{}, GlobalConfigDir: dir,
				Registry: vault.NewRegistry(), SkipCredentialSync: true,
			}).Problem
		}},
	}
	for _, tc := range brokentoml.Cases {
		for name, r := range reads {
			t.Run(tc.Name+"/"+name, func(t *testing.T) {
				isolateHookEnv(t)
				dir := t.TempDir()
				path := filepath.Join(dir, r.file)
				if err := os.WriteFile(path, []byte(tc.Content), 0o600); err != nil {
					t.Fatal(err)
				}
				checkBrokenText(t, r.read(dir), r.want, tc.Value)
			})
		}
		t.Run(tc.Name+"/vault entry", func(t *testing.T) {
			at := "vault-sourced provider-auth body at " + CredentialSyncPathPrefix + "infisical/" + credentialSyncProjectKeyPrefix + "some-id"
			_, err := parseProviderAuthBody("infisical", "some-id", []byte(tc.Content))
			checkBrokenText(t, errorText(err), at+" is malformed: line 2: not valid TOML;", tc.Value)
		})
	}
}

// The warnings about the developer's own Codex config say where it is broken,
// once, and the config stays as it is.
func TestABrokenCodexConfigIsLeftAsItIs(t *testing.T) {
	for _, tc := range brokentoml.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			home, configPath := trustScratch(t)
			repoDir, _ := trustRepo(t, t.TempDir(), "alpha")
			if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(configPath, []byte(tc.Content), 0o600); err != nil {
				t.Fatal(err)
			}
			res, err := EnsureCodexTrust(t.Context(), CodexTrustRequest{DeveloperHome: home, RepoRoots: []string{repoDir}})
			if err != nil {
				t.Fatal(err)
			}
			if got := readTrustConfig(t, configPath); got != tc.Content {
				t.Errorf("the config changed to %q", got)
			}
			if len(res.Warnings) != 1 {
				t.Fatalf("Warnings = %q, want one", res.Warnings)
			}
			_, warning := ReadDeclaredMCPNames(t.Context(), home, agentplan.For(agent.AgentCodex).MCPCollisionSpec())
			for _, got := range []string{res.Warnings[0], warning} {
				checkBrokenText(t, got, configPath+", line 2: not valid TOML;", tc.Value)
				if strings.Count(got, configPath) != 1 {
					t.Errorf("%q names the config more than once", got)
				}
			}
		})
	}
}
