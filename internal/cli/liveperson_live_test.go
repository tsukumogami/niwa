//go:build live

package cli

// liveperson_live_test.go holds what the live probes share about the person
// they run as. internal/cli's TestMain gives every test throwaway HOME and XDG
// directories, so a probe that started the real claude with the test's own
// environment would run it without the person's login, and a check of
// Claude Code's listing would read an empty home and always pass. The probes
// build their child processes' environment and their home from preStubEnv
// instead, and refuse when that home holds no Claude Code login.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// livePersonEnv is the environment the real claude and niwa run with: the
// person's, as the test binary found it, with the PATH it started on.
func livePersonEnv() []string {
	var env []string
	for _, kv := range preStubEnv {
		if !strings.HasPrefix(kv, "PATH=") {
			env = append(env, kv)
		}
	}
	return append(env, "PATH="+preStubPath)
}

// livePersonHome is the person's home directory, from preStubEnv. It refuses
// one that is empty, relative or the suite's own throwaway home, and one
// with no Claude Code login in it.
func livePersonHome() (string, error) {
	home := preStubGetenv("HOME")
	switch {
	case home == "" || !filepath.IsAbs(home):
		return "", fmt.Errorf("the HOME the test binary started with (%q) isn't an absolute path", home)
	case home == os.Getenv("HOME"):
		return "", errors.New("the HOME the test binary started with is the suite's throwaway one, so the person's can't be told")
	}
	if err := liveClaudeLogin(home); err != nil {
		return "", err
	}
	return home, nil
}

// liveClaudeLogin reports whether home holds a Claude Code login, without
// reading any credential: a non-empty credentials file in Claude Code's
// config directory, an oauthAccount in its global config, or a key or token
// variable in the person's environment. It checks only that one is there.
func liveClaudeLogin(home string) error {
	for _, k := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if preStubGetenv(k) != "" {
			return nil
		}
	}
	if fi, err := os.Stat(filepath.Join(home, ".claude", ".credentials.json")); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
		return nil
	}
	if data, err := os.ReadFile(filepath.Join(home, ".claude.json")); err == nil {
		var cfg struct {
			OAuthAccount json.RawMessage `json:"oauthAccount"`
		}
		if json.Unmarshal(data, &cfg) == nil && len(cfg.OAuthAccount) > 0 && string(cfg.OAuthAccount) != "null" {
			return nil
		}
	}
	return fmt.Errorf("%s holds no Claude Code login (no %s, no oauthAccount in %s, and neither ANTHROPIC_API_KEY nor CLAUDE_CODE_OAUTH_TOKEN is set); log Claude Code in as this user first",
		home, filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, ".claude.json"))
}
