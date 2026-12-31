//go:build unix

package workspace

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
)

const (
	secretModesDirEnv   = "NIWA_TEST_SECRET_MODES_DIR"
	secretModesUmaskEnv = "NIWA_TEST_SECRET_MODES_UMASK"

	// secretModesValue stands in for a resolved secret.
	secretModesValue = "made-up-value-for-the-mode-test"
)

// TestSecretFilesStayPrivateUnderLooseUmask runs niwa's own writers of
// resolved secrets under a umask that takes nothing or little away, and checks
// that each file comes out 0600.
//
// Its limit: niwa writes the mode the plan names. Nothing in the executor
// knows that a file holds a secret, so such a file stays private only because
// each writer of secrets names 0600 itself. This test pins that for the
// writers it runs and for no other. A new writer of secrets needs its own row.
//
// It covers files niwa creates. A file that already exists keeps the mode it
// has, even when that is looser than 0600; niwa#334 tracks that.
//
// The umask belongs to the whole process and this package has parallel tests,
// so it is set in a helper process, as in applyplan_mode_unix_test.go.
func TestSecretFilesStayPrivateUnderLooseUmask(t *testing.T) {
	if dir := os.Getenv(secretModesDirEnv); dir != "" {
		umask, err := strconv.ParseUint(os.Getenv(secretModesUmaskEnv), 8, 32)
		if err != nil {
			t.Fatalf("reading the umask: %v", err)
		}
		syscall.Umask(int(umask))
		writeSecretModeFiles(t, dir)
		return
	}

	for _, umask := range []os.FileMode{0o000, 0o022} {
		t.Run(fmt.Sprintf("umask %03o", umask), func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestSecretFilesStayPrivateUnderLooseUmask$")
			cmd.Env = append(os.Environ(),
				secretModesDirEnv+"="+dir,
				fmt.Sprintf("%s=%03o", secretModesUmaskEnv, umask),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("umask helper: %v\n%s", err, out)
			}

			for _, tc := range []struct {
				name string
				path string
			}{
				{"settings document", "repo/.claude/settings.local.json"},
				{"Claude Code MCP servers", "instance/.mcp.json"},
				{"Codex session environment", "repo/.codex/config.toml"},
				{"env file", "repo/.local.env"},
				{"env file copied to a worktree", "worktree/.local.env"},
				{"distributed file", "instance/tokens.json"},
			} {
				path := filepath.Join(dir, filepath.FromSlash(tc.path))
				data, err := os.ReadFile(path)
				if err != nil {
					t.Errorf("%s: %v", tc.name, err)
					continue
				}
				if !strings.Contains(string(data), secretModesValue) {
					t.Errorf("%s: %s doesn't hold the value, so its mode proves nothing:\n%s", tc.name, tc.path, data)
				}
				assertFileMode(t, path, 0o600)
			}

			// The loose neighbours, from the same plan as the settings
			// document and the two generated configurations.
			assertFileMode(t, filepath.Join(dir, "repo", "notes.md"), 0o644)
			assertFileMode(t, filepath.Join(dir, "repo", "hook.sh"), 0o755)

			// The executor sets a new file's mode whatever the umask, so the
			// neighbours alone don't show which umask was in force. A plain
			// write does.
			assertFileMode(t, filepath.Join(dir, "probe"), 0o666&^umask)
		})
	}
}

func assertFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Errorf("stat: %v", err)
		return
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %04o, want %04o", path, got, want)
	}
}

// writeSecretModeFiles is the helper process's work: it writes one file through
// each writer under dir, with the umask already set.
func writeSecretModeFiles(t *testing.T, dir string) {
	t.Helper()
	repo := filepath.Join(dir, "repo")
	instance := filepath.Join(dir, "instance")
	worktree := filepath.Join(dir, "worktree")
	configDir := filepath.Join(dir, "config")
	for _, d := range []string{repo, instance, worktree, configDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "probe"), nil, 0o666); err != nil {
		t.Fatal(err)
	}

	resolved := config.MaybeSecret{
		Secret: secret.New([]byte(secretModesValue), secret.Origin{Key: "API_TOKEN"}),
	}
	vars := config.EnvVarsTable{Values: map[string]config.MaybeSecret{"API_TOKEN": resolved}}
	ctx := &MaterializeContext{
		Effective: EffectiveConfig{
			Claude: config.ClaudeConfig{Env: config.ClaudeEnvConfig{Vars: vars}},
			Env:    config.EnvConfig{Secrets: vars},
		},
		RepoDir:   repo,
		ConfigDir: configDir,
	}

	// The settings document, both generated configurations and two loose
	// neighbours, in one plan.
	env, _, err := resolveClaudeEnvVars(ctx)
	if err != nil {
		t.Fatalf("resolving the session environment: %v", err)
	}
	doc, err := buildSettingsDoc(BuildSettingsConfig{ResolvedEnvVars: env, BaseDir: repo})
	if err != nil {
		t.Fatalf("building the settings document: %v", err)
	}
	settings, err := agentplan.SettingsPlan(agentplan.SettingsInputs{
		Scope: agentplan.SettingsInRepo,
		Dir:   repo,
		Doc:   doc,
	})
	if err != nil {
		t.Fatalf("SettingsPlan: %v", err)
	}
	servers, _ := MCPServersFromConfig(mcpConfigOf("files", config.MCPServerConfig{
		Command: "server",
		Env:     map[string]config.MaybeSecret{"API_TOKEN": resolved},
	}))
	claude, err := agentplan.For(agent.AgentClaude).PayloadPlan(agentplan.PayloadInputs{
		Scope:   agentplan.PayloadAtInstanceRoot,
		Dir:     instance,
		Servers: servers,
	})
	if err != nil {
		t.Fatalf("PayloadPlan for Claude Code: %v", err)
	}
	codex, err := agentplan.For(agent.AgentCodex).PayloadPlan(agentplan.PayloadInputs{
		Scope: agentplan.PayloadInRepo,
		Dir:   repo,
		Env:   env,
	})
	if err != nil {
		t.Fatalf("PayloadPlan for Codex: %v", err)
	}
	script := newPlanEntry(agentplan.OpWriteFile, filepath.Join(repo, "hook.sh"), "#!/bin/sh\n")
	script.Mode = 0o755
	entries := []agentplan.Entry{
		newPlanEntry(agentplan.OpWriteFile, filepath.Join(repo, "notes.md"), "notes\n"),
		script,
	}
	entries = append(entries, settings.Entries...)
	entries = append(entries, claude.Entries...)
	entries = append(entries, codex.Entries...)
	if _, _, err := applyPlan(&agentplan.Plan{Entries: entries}); err != nil {
		t.Fatalf("applyPlan: %v", err)
	}

	// The env file, and the copy a worktree of the repository gets.
	if _, err := (&EnvMaterializer{}).Materialize(ctx); err != nil {
		t.Fatalf("writing the env file: %v", err)
	}
	cfg, effectiveEnv := envConfiguredCfg("app", nil)
	if _, _, err := inheritEnvOutputs(repo, worktree, cfg, "app", nil, effectiveEnv, nil); err != nil {
		t.Fatalf("copying the env file to the worktree: %v", err)
	}

	// A distributed file, which goes through writeManagedFile. niwa copies it
	// byte for byte, so the value is already in the source.
	source := filepath.Join(configDir, "tokens.json")
	if err := os.WriteFile(source, []byte(`{"token":"`+secretModesValue+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	files := &MaterializeContext{ConfigDir: configDir, RepoDir: instance}
	if _, err := materializeVerbatimFiles(files, map[string]string{"tokens.json": "tokens.json"}); err != nil {
		t.Fatalf("distributing a file: %v", err)
	}
}
