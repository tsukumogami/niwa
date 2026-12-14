package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/watch"
)

func init() {
	configSetCmd.AddCommand(configSetWatchSandboxCmd)
	configSetCmd.AddCommand(configSetWatchMaxStagedCmd)
	configSetCmd.AddCommand(configSetWatchDailyStageLimitCmd)
	configUnsetCmd.AddCommand(configUnsetWatchSandboxCmd)
	configUnsetCmd.AddCommand(configUnsetWatchMaxStagedCmd)
	configUnsetCmd.AddCommand(configUnsetWatchDailyStageLimitCmd)
}

// The setters below validate a value by handing it to the function a watch
// pass reads it with (resolveSandboxMode, resolveMaxStaged), on a config that
// holds only that value. So a value the setter writes is one a pass accepts,
// and the two can't drift apart.

var configSetWatchSandboxCmd = &cobra.Command{
	Use:     "watch-sandbox <required|off>",
	Aliases: []string{"watch_sandbox"},
	Short:   "Set whether niwa watch review sessions run in the OS sandbox",
	Long: `Set [global].watch_sandbox in your personal niwa config
(~/.config/niwa/config.toml, or $XDG_CONFIG_HOME/niwa/config.toml).

  required   apply the OS no-egress sandbox to every review session that
             "niwa watch --once" stages, and refuse to stage when it can't be
             enforced on this host (the default)
  off        stage review sessions with no sandbox (the trusted path)

"niwa config unset watch-sandbox" goes back to the default, required.
See docs/guides/watch-reviews.md.`,
	Args: cobra.ExactArgs(1),
	RunE: runConfigSetWatchSandbox,
}

func runConfigSetWatchSandbox(cmd *cobra.Command, args []string) error {
	raw := args[0]
	// A blank value would read as unset, which is required. A scripted
	// `niwa config set watch-sandbox "$MODE"` with MODE empty shouldn't
	// report success for a value nobody typed.
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("niwa config set watch-sandbox needs a value: required or off. To go back to the default, run: niwa config unset watch-sandbox")
	}
	mode, err := resolveSandboxMode(&config.GlobalConfig{Global: config.GlobalSettings{WatchSandbox: raw}})
	if err != nil {
		return err
	}

	globalCfg, cfgPath, err := loadGlobalConfigForWrite()
	if err != nil {
		return err
	}
	globalCfg.Global.WatchSandbox = mode
	if err := config.SaveGlobalConfigTo(cfgPath, globalCfg); err != nil {
		return fmt.Errorf("saving global config: %w", err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "watch_sandbox set to %s in %s\n", mode, cfgPath)
	return nil
}

var configSetWatchMaxStagedCmd = &cobra.Command{
	Use:     "watch-max-staged <n>",
	Aliases: []string{"watch_max_staged"},
	Short:   "Cap how many niwa watch review sessions may be live at once",
	Long: fmt.Sprintf(`Set [global].watch_max_staged in your personal niwa config
(~/.config/niwa/config.toml, or $XDG_CONFIG_HOME/niwa/config.toml).

It caps how many staged review sessions "niwa watch --once" lets be live at
once, across runs. 0 means the default of %d; a negative number is refused.
Whatever the cap, one pass stages at most %d new reviews.

"niwa config unset watch-max-staged" goes back to the default.
See docs/guides/watch-reviews.md.`, watch.DefaultMaxStaged, watch.DefaultPerRunBound),
	Args: cobra.ExactArgs(1),
	RunE: runConfigSetWatchMaxStaged,
}

func runConfigSetWatchMaxStaged(cmd *cobra.Command, args []string) error {
	raw := strings.TrimSpace(args[0])
	if raw == "" {
		return fmt.Errorf("niwa config set watch-max-staged needs a whole number (0 means the default of %d). To go back to the default, run: niwa config unset watch-max-staged", watch.DefaultMaxStaged)
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("invalid watch_max_staged %q (want a whole number >= 0; 0 means the default of %d)", raw, watch.DefaultMaxStaged)
	}
	effective, err := resolveMaxStaged(&config.GlobalConfig{Global: config.GlobalSettings{WatchMaxStaged: n}})
	if err != nil {
		return err
	}

	globalCfg, cfgPath, err := loadGlobalConfigForWrite()
	if err != nil {
		return err
	}
	globalCfg.Global.WatchMaxStaged = n
	if err := config.SaveGlobalConfigTo(cfgPath, globalCfg); err != nil {
		return fmt.Errorf("saving global config: %w", err)
	}
	if n == 0 {
		// 0 means the default at the use site, so say which number that is.
		fmt.Fprintf(cmd.OutOrStdout(), "watch_max_staged set to the default of %d in %s\n", effective, cfgPath)
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "watch_max_staged set to %d in %s\n", n, cfgPath)
	return nil
}

var configSetWatchDailyStageLimitCmd = &cobra.Command{
	Use:     "watch-daily-stage-limit <n>",
	Aliases: []string{"watch_daily_stage_limit"},
	Short:   "Cap how many niwa watch reviews are staged in any rolling 24 hours",
	Long: `Set [global].watch_daily_stage_limit in your personal niwa config
(~/.config/niwa/config.toml, or $XDG_CONFIG_HOME/niwa/config.toml).

It caps how many new review sessions "niwa watch --once" stages across every
workspace on this host in any rolling 24 hours, counted in
~/.niwa/watch-ledger.json. A pass holds the requests past the limit and says
when the next place frees. 0 holds every new staging; a negative number is
refused. Continuing a staged review never counts.

"niwa config unset watch-daily-stage-limit" removes the limit.
See docs/guides/watch-reviews.md.`,
	Args: cobra.ExactArgs(1),
	RunE: runConfigSetWatchDailyStageLimit,
}

func runConfigSetWatchDailyStageLimit(cmd *cobra.Command, args []string) error {
	raw := strings.TrimSpace(args[0])
	if raw == "" {
		return fmt.Errorf("niwa config set watch-daily-stage-limit needs a whole number >= 0 (0 holds every new staging). To remove the limit, run: niwa config unset watch-daily-stage-limit")
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("invalid watch_daily_stage_limit %q (want a whole number >= 0; 0 holds every new staging)", raw)
	}
	if _, err := resolveDailyStageLimit(&config.GlobalConfig{Global: config.GlobalSettings{WatchDailyStageLimit: &n}}); err != nil {
		return err
	}

	globalCfg, cfgPath, err := loadGlobalConfigForWrite()
	if err != nil {
		return err
	}
	globalCfg.Global.WatchDailyStageLimit = &n
	if err := config.SaveGlobalConfigTo(cfgPath, globalCfg); err != nil {
		return fmt.Errorf("saving global config: %w", err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "watch_daily_stage_limit set to %d in %s\n", n, cfgPath)
	return nil
}

var configUnsetWatchDailyStageLimitCmd = &cobra.Command{
	Use:     "watch-daily-stage-limit",
	Aliases: []string{"watch_daily_stage_limit"},
	Short:   "Remove watch_daily_stage_limit, so niwa watch has no daily staging limit",
	Long:    `Remove [global].watch_daily_stage_limit from your personal niwa config. A pass then stages with no daily limit and doesn't read or write the staging ledger.`,
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return unsetGlobalWatchKey(cmd, "watch_daily_stage_limit", "no daily staging limit",
			func(g *config.GlobalSettings) bool { return g.WatchDailyStageLimit != nil },
			func(g *config.GlobalSettings) { g.WatchDailyStageLimit = nil })
	},
}

var configUnsetWatchSandboxCmd = &cobra.Command{
	Use:     "watch-sandbox",
	Aliases: []string{"watch_sandbox"},
	Short:   "Remove watch_sandbox, so niwa watch requires the OS sandbox",
	Long:    `Remove [global].watch_sandbox from your personal niwa config. A pass then uses the default, required.`,
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		// The raw value is checked, not the resolved one: unset is the way
		// out of an invalid hand-edited value, so it must not refuse one.
		return unsetGlobalWatchKey(cmd, "watch_sandbox", "required",
			func(g *config.GlobalSettings) bool { return g.WatchSandbox != "" },
			func(g *config.GlobalSettings) { g.WatchSandbox = "" })
	},
}

var configUnsetWatchMaxStagedCmd = &cobra.Command{
	Use:     "watch-max-staged",
	Aliases: []string{"watch_max_staged"},
	Short:   "Remove watch_max_staged, so niwa watch uses the default cap",
	Long:    fmt.Sprintf(`Remove [global].watch_max_staged from your personal niwa config. A pass then uses the default cap of %d.`, watch.DefaultMaxStaged),
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		// The TOML encoder writes an int's zero value whatever omitempty
		// says, so the file keeps watch_max_staged = 0 after this. A pass
		// reads 0 as the default, which is what unset means.
		return unsetGlobalWatchKey(cmd, "watch_max_staged", fmt.Sprintf("the default of %d", watch.DefaultMaxStaged),
			func(g *config.GlobalSettings) bool { return g.WatchMaxStaged != 0 },
			func(g *config.GlobalSettings) { g.WatchMaxStaged = 0 })
	},
}

// unsetGlobalWatchKey removes one [global] watch key, saying so when it was
// not set and leaving the file alone then.
func unsetGlobalWatchKey(cmd *cobra.Command, key, fallback string, isSet func(*config.GlobalSettings) bool, clear func(*config.GlobalSettings)) error {
	globalCfg, cfgPath, err := loadGlobalConfigForWrite()
	if err != nil {
		return err
	}
	if !isSet(&globalCfg.Global) {
		fmt.Fprintf(cmd.OutOrStdout(), "No %s set; niwa watch uses %s.\n", key, fallback)
		return nil
	}
	clear(&globalCfg.Global)
	if err := config.SaveGlobalConfigTo(cfgPath, globalCfg); err != nil {
		return fmt.Errorf("saving global config: %w", err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s removed; niwa watch uses %s.\n", key, fallback)
	return nil
}
