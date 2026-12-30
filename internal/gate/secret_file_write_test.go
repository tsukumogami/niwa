package gate

import (
	"os"
	"path/filepath"
	"testing"
)

// SecretFileWrite picks the reason by the file a path names, through a link
// and in any case too, and leaves files of the same names elsewhere alone.
func TestSecretFileWrite(t *testing.T) {
	env, inst := protectFixture(t)
	base := filepath.Dir(env.Home)
	env.ClaudeConfigDir = filepath.Join(base, "claude-config")
	env.AccountHome = filepath.Join(base, "account")
	link := filepath.Join(inst, "link.json")
	if err := os.Symlink(filepath.Join(inst, ".claude", "settings.json"), link); err != nil {
		t.Fatal(err)
	}
	unplaced := env
	unplaced.Cwd = ""
	for _, tc := range []struct {
		path string
		env  PathEnv
		want string
	}{
		{".claude/settings.json", env, ReasonSettingsFile},
		{".claude/settings.local.json", env, ReasonSettingsFile},
		{".claude/Settings.JSON", env, ReasonSettingsFile},
		{".claude/remote-settings.json", env, ReasonSettingsFile},
		{link, env, ReasonSettingsFile},
		{filepath.Join(env.ClaudeConfigDir, "settings.json"), env, ReasonSettingsFile},
		{".claude/settings.json", unplaced, ReasonSettingsFile},
		{".mcp.json", unplaced, ReasonServersFile},
		{"repo/.mcp.json", env, ReasonServersFile},
		{".niwa/launch-settings.json", env, ReasonSettingsFile},
		{filepath.Join(env.Home, ".config", "niwa", "config.toml"), env, ReasonSecretsFile},
		{filepath.Join(env.AccountHome, ".config", "niwa", "provider-auth.toml"), env, ReasonSecretsFile},
		{filepath.Join(env.Home, ".claude.json"), env, ReasonSecretsFile},
		{filepath.Join(env.ClaudeConfigDir, ".claude.json"), env, ReasonSecretsFile},
		{filepath.Join(env.Home, ".config", "gh"), env, ReasonSecretsFile},
		{filepath.Join(env.Home, ".config", "gh", "hosts.yml"), env, ReasonSecretsFile},

		{"repo/.claude.json", env, ""},
		{filepath.Join(env.Home, ".config", "git", "config"), env, ""},
		{filepath.Join(env.Home, ".config", "gh-other", "hosts.yml"), env, ""},
		{"", env, ""},
		{"settings.json", unplaced, ""},
		{"repo/settings.json", env, ""},
		{"repo/config.toml", env, ""},
		{"repo/launch-settings.json", env, ""},
		{".claude/skills/settings.json", env, ""},
		{".claude/hooks/pre_tool_use/gate-online.sh", env, ""},
		{".claude", env, ""},
		{filepath.Join(env.Home, ".config", "niwa"), env, ""},
	} {
		if got := SecretFileWrite(tc.path, tc.env); got != tc.want {
			t.Errorf("SecretFileWrite(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}
