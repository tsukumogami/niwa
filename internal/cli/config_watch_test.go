package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/watch"
)

// runConfigWatch runs one watch config subcommand against an isolated
// command so its output can be read.
func runConfigWatch(t *testing.T, run func(*cobra.Command, []string) error, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := run(cmd, args)
	return out.String(), err
}

// seedWatchHostConfig seeds ~/.config/niwa/config.toml under a fresh
// XDG_CONFIG_HOME and returns its path.
func seedWatchHostConfig(t *testing.T, body string) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, err := config.GlobalConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if body == "" {
		return path
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func loadWatchHostConfig(t *testing.T) *config.GlobalConfig {
	t.Helper()
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		t.Fatalf("loading the host config back: %v", err)
	}
	return gc
}

// readWatchHostConfig reads a file, returning "" when it doesn't exist, so a test can
// compare the before and after of a refused write.
func readWatchHostConfig(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestConfigSetWatchSandbox_WritesWhatAPassAccepts(t *testing.T) {
	for _, mode := range []string{"required", "off"} {
		t.Run(mode, func(t *testing.T) {
			path := seedWatchHostConfig(t, "")
			out, err := runConfigWatch(t, runConfigSetWatchSandbox, mode)
			if err != nil {
				t.Fatalf("config set watch-sandbox %s: %v", mode, err)
			}
			if !strings.Contains(out, path) {
				t.Errorf("output doesn't name the file it wrote (%s):\n%s", path, out)
			}
			gc := loadWatchHostConfig(t)
			if gc.Global.WatchSandbox != mode {
				t.Fatalf("watch_sandbox = %q, want %q", gc.Global.WatchSandbox, mode)
			}
			// What a pass reads back is the value written.
			got, err := resolveSandboxMode(gc)
			if err != nil || got != mode {
				t.Fatalf("resolveSandboxMode = %q, %v; want %q", got, err, mode)
			}
		})
	}
}

// The setter refuses exactly what a pass refuses, and a refused value leaves
// the file as it was.
func TestConfigSetWatchSandbox_RefusesWithoutWriting(t *testing.T) {
	for _, arg := range []string{"", "  ", "Required", "OFF", "on", "true", " off"} {
		t.Run(strconv.Quote(arg), func(t *testing.T) {
			path := seedWatchHostConfig(t, "[global]\nwatch_sandbox = \"off\"\n")
			before := readWatchHostConfig(t, path)
			if _, err := runConfigWatch(t, runConfigSetWatchSandbox, arg); err == nil {
				t.Fatalf("config set watch-sandbox %q succeeded, want a refusal", arg)
			}
			if after := readWatchHostConfig(t, path); after != before {
				t.Fatalf("a refused value changed the file:\nbefore: %s\nafter:  %s", before, after)
			}
			// A non-blank value refused here is refused by a pass too.
			if strings.TrimSpace(arg) != "" {
				if _, err := resolveSandboxMode(&config.GlobalConfig{Global: config.GlobalSettings{WatchSandbox: arg}}); err == nil {
					t.Fatalf("a pass accepts %q, which the setter refused", arg)
				}
			}
		})
	}
}

func TestConfigSetWatchMaxStaged_WritesWhatAPassAccepts(t *testing.T) {
	for _, n := range []int{1, 8, 50} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			path := seedWatchHostConfig(t, "")
			out, err := runConfigWatch(t, runConfigSetWatchMaxStaged, strconv.Itoa(n))
			if err != nil {
				t.Fatalf("config set watch-max-staged %d: %v", n, err)
			}
			if !strings.Contains(out, path) {
				t.Errorf("output doesn't name the file it wrote (%s):\n%s", path, out)
			}
			gc := loadWatchHostConfig(t)
			got, err := resolveMaxStaged(gc)
			if err != nil || got != n {
				t.Fatalf("resolveMaxStaged = %d, %v; want %d", got, err, n)
			}
		})
	}
}

// 0 means the default, as it does at the use site, and clears a value set
// before.
func TestConfigSetWatchMaxStaged_ZeroIsTheDefault(t *testing.T) {
	seedWatchHostConfig(t, "[global]\nwatch_max_staged = 8\n")
	out, err := runConfigWatch(t, runConfigSetWatchMaxStaged, "0")
	if err != nil {
		t.Fatalf("config set watch-max-staged 0: %v", err)
	}
	if !strings.Contains(out, "default of "+strconv.Itoa(watch.DefaultMaxStaged)) {
		t.Errorf("output doesn't say 0 is the default:\n%s", out)
	}
	gc := loadWatchHostConfig(t)
	if gc.Global.WatchMaxStaged != 0 {
		t.Fatalf("watch_max_staged = %d, want 0", gc.Global.WatchMaxStaged)
	}
	if got, _ := resolveMaxStaged(gc); got != watch.DefaultMaxStaged {
		t.Fatalf("resolveMaxStaged = %d, want the default %d", got, watch.DefaultMaxStaged)
	}
}

func TestConfigSetWatchMaxStaged_RefusesWithoutWriting(t *testing.T) {
	for _, arg := range []string{"", " ", "-1", "-20", "three", "2.5", "0x5"} {
		t.Run(strconv.Quote(arg), func(t *testing.T) {
			path := seedWatchHostConfig(t, "[global]\nwatch_max_staged = 8\n")
			before := readWatchHostConfig(t, path)
			if _, err := runConfigWatch(t, runConfigSetWatchMaxStaged, arg); err == nil {
				t.Fatalf("config set watch-max-staged %q succeeded, want a refusal", arg)
			}
			if after := readWatchHostConfig(t, path); after != before {
				t.Fatalf("a refused value changed the file:\nbefore: %s\nafter:  %s", before, after)
			}
		})
	}
	// A negative number is refused by a pass too.
	if _, err := resolveMaxStaged(&config.GlobalConfig{Global: config.GlobalSettings{WatchMaxStaged: -1}}); err == nil {
		t.Fatal("a pass accepts -1, which the setter refused")
	}
}

func TestConfigUnsetWatchKeys_Remove(t *testing.T) {
	path := seedWatchHostConfig(t, "[global]\nwatch_sandbox = \"off\"\nwatch_max_staged = 8\ndispatch_model = \"opus\"\n")

	if _, err := runConfigWatch(t, configUnsetWatchSandboxCmd.RunE); err != nil {
		t.Fatalf("config unset watch-sandbox: %v", err)
	}
	if _, err := runConfigWatch(t, configUnsetWatchMaxStagedCmd.RunE); err != nil {
		t.Fatalf("config unset watch-max-staged: %v", err)
	}

	// watch_sandbox leaves the file. The encoder writes an int's zero value
	// whatever omitempty says, so watch_max_staged comes back as 0, which a
	// pass reads as the default; the cap is checked below.
	if body := readWatchHostConfig(t, path); strings.Contains(body, "watch_sandbox") {
		t.Errorf("watch_sandbox still in the file after unset:\n%s", body)
	}
	gc := loadWatchHostConfig(t)
	if gc.Global.WatchMaxStaged != 0 {
		t.Errorf("watch_max_staged = %d after unset, want 0", gc.Global.WatchMaxStaged)
	}
	if gc.Global.DispatchModel != "opus" {
		t.Errorf("unset touched another key: dispatch_model = %q", gc.Global.DispatchModel)
	}
	if mode, _ := resolveSandboxMode(gc); mode != "required" {
		t.Errorf("after unset, a pass's sandbox mode = %q, want required", mode)
	}
	if n, _ := resolveMaxStaged(gc); n != watch.DefaultMaxStaged {
		t.Errorf("after unset, a pass's cap = %d, want %d", n, watch.DefaultMaxStaged)
	}
}

// Unset is the way out of a hand-edited value a pass refuses, so it clears
// one rather than refusing it.
func TestConfigUnsetWatchKeys_ClearAnInvalidValue(t *testing.T) {
	path := seedWatchHostConfig(t, "[global]\nwatch_sandbox = \"maybe\"\nwatch_max_staged = -3\n")
	if _, err := runConfigWatch(t, configUnsetWatchSandboxCmd.RunE); err != nil {
		t.Fatalf("config unset watch-sandbox on an invalid value: %v", err)
	}
	if _, err := runConfigWatch(t, configUnsetWatchMaxStagedCmd.RunE); err != nil {
		t.Fatalf("config unset watch-max-staged on an invalid value: %v", err)
	}
	if body := readWatchHostConfig(t, path); strings.Contains(body, "watch_sandbox") {
		t.Fatalf("an invalid watch_sandbox survived unset:\n%s", body)
	}
	gc := loadWatchHostConfig(t)
	if _, err := resolveSandboxMode(gc); err != nil {
		t.Errorf("a pass still refuses the config after unset: %v", err)
	}
	if _, err := resolveMaxStaged(gc); err != nil {
		t.Errorf("a pass still refuses the config after unset: %v", err)
	}
}

func TestConfigUnsetWatchKeys_NothingSet(t *testing.T) {
	path := seedWatchHostConfig(t, "")
	out, err := runConfigWatch(t, configUnsetWatchSandboxCmd.RunE)
	if err != nil {
		t.Fatalf("config unset watch-sandbox with nothing set: %v", err)
	}
	if !strings.Contains(out, "No watch_sandbox set") {
		t.Errorf("output = %q, want it to say nothing was set", out)
	}
	out, err = runConfigWatch(t, configUnsetWatchMaxStagedCmd.RunE)
	if err != nil {
		t.Fatalf("config unset watch-max-staged with nothing set: %v", err)
	}
	if !strings.Contains(out, "No watch_max_staged set") {
		t.Errorf("output = %q, want it to say nothing was set", out)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unset with nothing set created %s", path)
	}
}

// The subcommands are reachable under both spellings, as the other
// [global] setters are.
func TestConfigWatchSubcommandsRegistered(t *testing.T) {
	for _, parent := range []*cobra.Command{configSetCmd, configUnsetCmd} {
		for _, name := range []string{"watch-sandbox", "watch_sandbox", "watch-max-staged", "watch_max_staged", "watch-daily-stage-limit", "watch_daily_stage_limit"} {
			found := false
			for _, c := range parent.Commands() {
				if c.Name() == name || slices.Contains(c.Aliases, name) {
					found = true
				}
			}
			if !found {
				t.Errorf("niwa config %s has no %s subcommand", parent.Name(), name)
			}
		}
	}
}

func TestConfigSetWatchDailyStageLimit_WritesWhatAPassAccepts(t *testing.T) {
	for _, n := range []int{0, 2, 40} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			path := seedWatchHostConfig(t, "")
			out, err := runConfigWatch(t, runConfigSetWatchDailyStageLimit, strconv.Itoa(n))
			if err != nil {
				t.Fatalf("config set watch-daily-stage-limit %d: %v", n, err)
			}
			if !strings.Contains(out, "watch_daily_stage_limit set to "+strconv.Itoa(n)) {
				t.Errorf("output %q doesn't name the value", out)
			}
			if !strings.Contains(readWatchHostConfig(t, path), "watch_daily_stage_limit = "+strconv.Itoa(n)) {
				t.Errorf("the file doesn't hold watch_daily_stage_limit = %d:\n%s", n, readWatchHostConfig(t, path))
			}
			got, err := resolveDailyStageLimit(loadWatchHostConfig(t))
			if err != nil || got == nil || *got != n {
				t.Fatalf("resolveDailyStageLimit = %v, %v; want %d", got, err, n)
			}
		})
	}
}

func TestConfigSetWatchDailyStageLimit_RefusesNamingTheKey(t *testing.T) {
	for _, arg := range []string{"-1", "two", "1.5", " "} {
		t.Run(arg, func(t *testing.T) {
			path := seedWatchHostConfig(t, "[global]\nwatch_max_staged = 4\n")
			before := readWatchHostConfig(t, path)
			_, err := runConfigWatch(t, runConfigSetWatchDailyStageLimit, arg)
			if err == nil {
				t.Fatalf("config set watch-daily-stage-limit %q succeeded, want a refusal", arg)
			}
			if !strings.Contains(err.Error(), "watch_daily_stage_limit") && !strings.Contains(err.Error(), "watch-daily-stage-limit") {
				t.Errorf("refusal %q doesn't name the key", err)
			}
			if after := readWatchHostConfig(t, path); after != before {
				t.Errorf("a refused set changed the file:\n%s", after)
			}
		})
	}
	n := -1
	if _, err := resolveDailyStageLimit(&config.GlobalConfig{Global: config.GlobalSettings{WatchDailyStageLimit: &n}}); err == nil || !strings.Contains(err.Error(), "watch_daily_stage_limit") {
		t.Fatalf("a pass reading a negative limit: err = %v, want a refusal naming the key", err)
	}
}

func TestConfigUnsetWatchDailyStageLimit_RemovesTheKey(t *testing.T) {
	path := seedWatchHostConfig(t, "[global]\nwatch_daily_stage_limit = 0\n")
	out, err := runConfigWatch(t, configUnsetWatchDailyStageLimitCmd.RunE)
	if err != nil {
		t.Fatalf("config unset watch-daily-stage-limit: %v", err)
	}
	if !strings.Contains(out, "watch_daily_stage_limit removed") {
		t.Errorf("output %q", out)
	}
	if strings.Contains(readWatchHostConfig(t, path), "watch_daily_stage_limit") {
		t.Errorf("the key is still in the file:\n%s", readWatchHostConfig(t, path))
	}
	if got, err := resolveDailyStageLimit(loadWatchHostConfig(t)); err != nil || got != nil {
		t.Fatalf("after unset resolveDailyStageLimit = %v, %v; want no limit", got, err)
	}
	out, err = runConfigWatch(t, configUnsetWatchDailyStageLimitCmd.RunE)
	if err != nil {
		t.Fatalf("second unset: %v", err)
	}
	if !strings.Contains(out, "No watch_daily_stage_limit set") {
		t.Errorf("second unset output %q", out)
	}
}
