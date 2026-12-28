package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
)

// pastTOMLLimits is content past each limit, with a value no error may quote,
// and the words the error has for it.
var pastTOMLLimits = map[string]struct{ content, words string }{
	"too deep":  {"secret = \"hunter2\"\na = " + strings.Repeat("[", 64) + strings.Repeat("]", 64) + "\n", " is nested too deeply: niwa reads TOML of at most 64 levels"},
	"too large": {"secret = \"hunter2\"\n#" + strings.Repeat("x", 16<<20) + "\n", " is too large: niwa reads TOML of at most 16 MiB"},
}

func TestEachFileReadRefusesContentPastALimit(t *testing.T) {
	reads := map[string]struct {
		file string
		read func(dir string) string
	}{
		"credentials": {"provider-auth.toml", func(dir string) string {
			_, err := LoadProviderAuth(dir)
			return errorText(err)
		}},
		"provenance marker": {ProvenanceFile, func(dir string) string {
			_, err := ReadProvenance(dir)
			return errorText(err)
		}},
		"personal config, for a hook's secrets": {GlobalConfigOverrideFile, func(dir string) string {
			_, err := resolveHookSecretLayers(t.Context(), time.Now().Add(time.Minute), HookSecretsRequest{Config: &config.WorkspaceConfig{}, GlobalConfigDir: dir}, []string{"n"}, false, secret.NewRedactor(), nil)
			return errorText(err)
		}},
	}
	for limit, tc := range pastTOMLLimits {
		for name, r := range reads {
			t.Run(limit+"/"+name, func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, r.file)
				if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
				checkLimitText(t, r.read(dir), path+tc.words)
			})
		}
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func checkLimitText(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("got %q, want it to say %q", got, want)
	}
	if strings.Contains(got, "hunter2") {
		t.Errorf("the error quotes the content: %s", got)
	}
}

// A vault entry is refused in the same words, named by its key path. Its size
// has a smaller limit of its own.
func TestAVaultEntryPastALimitIsRefused(t *testing.T) {
	at := "vault-sourced provider-auth body at " + CredentialSyncPathPrefix + "infisical/" + credentialSyncProjectKeyPrefix + "some-id"
	_, err := parseProviderAuthBody("infisical", "some-id", []byte(pastTOMLLimits["too deep"].content))
	checkLimitText(t, errorText(err), at+" is nested too deeply: niwa reads TOML of at most 64 levels")
	_, err = parseProviderAuthBody("infisical", "some-id", []byte("secret = \"hunter2\"\n#"+strings.Repeat("x", maxProviderAuthBodyBytes)))
	checkLimitText(t, errorText(err), at+" is too large: it exceeds 8192 bytes")
}

// The developer's own Codex config is read twice, and rewritten once. Past a
// limit it stays as it is, and the warning names it.
func TestACodexConfigPastALimitIsLeftAsItIs(t *testing.T) {
	for limit, tc := range pastTOMLLimits {
		t.Run(limit, func(t *testing.T) {
			home, configPath := trustScratch(t)
			repoDir, _ := trustRepo(t, t.TempDir(), "alpha")
			if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(configPath, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}

			res, err := EnsureCodexTrust(t.Context(), CodexTrustRequest{DeveloperHome: home, RepoRoots: []string{repoDir}})
			if err != nil {
				t.Fatal(err)
			}
			if got := readTrustConfig(t, configPath); got != tc.content {
				t.Errorf("the config changed: %d bytes, was %d", len(got), len(tc.content))
			}
			if len(res.Warnings) != 1 {
				t.Fatalf("Warnings = %q, want one", res.Warnings)
			}
			_, warning := ReadDeclaredMCPNames(t.Context(), home, agentplan.For(agent.AgentCodex).MCPCollisionSpec())
			for _, got := range []string{res.Warnings[0], warning} {
				checkLimitText(t, got, configPath+tc.words)
				if strings.Count(got, configPath) != 1 {
					t.Errorf("%q names the config more than once", got)
				}
			}
		})
	}
}

// A header at the depth limit is still a header: withdrawing the entry above
// it must not take it along.
func TestWithdrawingATrustEntryKeepsAHeaderAtTheLimit(t *testing.T) {
	deep := "[" + strings.Repeat("a.", 63) + "a]\n"
	entry := "[projects.\"/r\"]\ntrust_level = \"trusted\"\n"
	got, ok := removeTrustEntry([]byte(entry+deep), "/r")
	if !ok || string(got) != deep {
		t.Errorf("removed: %v, left %q, want %q", ok, got, deep)
	}
}
