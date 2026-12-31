package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/buildinfo"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/onboard"
	"github.com/tsukumogami/niwa/internal/workspace"
)

var (
	// noProgress disables the TTY status-line animations when set. When true
	// the Reporter is constructed in non-TTY mode regardless of the actual
	// terminal state. Set by --no-progress on the root command.
	noProgress bool

	// noColor is true when the NO_COLOR environment variable is non-empty.
	// It is populated in PersistentPreRunE and available to all subcommands.
	// NO_COLOR does not affect progress/status-line behavior.
	noColor bool
)

var rootCmd = &cobra.Command{
	Use:   "niwa",
	Short: "Declarative workspace manager for AI-assisted development",
	Long: `niwa manages multi-repo workspaces with layered Claude Code configuration.

It clones repositories into a structured workspace directory, generates
CLAUDE.md files at each level of the hierarchy, and keeps everything
in sync when configuration changes.`,
	// Issue 10 / cobra UX cleanup: SilenceErrors and SilenceUsage suppress
	// cobra's auto-printing of errors and the usage banner on every
	// RunE failure. These settings inherit to children (cobra walks the
	// parent chain), so individual commands no longer need to set them.
	// Execute() below prints the error exactly once on stderr — the
	// single source of truth for error output. Commands that *do* want
	// the usage banner on user-input errors can set SilenceUsage:false
	// on themselves.
	SilenceErrors:     true,
	SilenceUsage:      true,
	PersistentPreRunE: rootPersistentPreRun,
}

// rootPersistentPreRun is the process-wide setup every command needs.
//
// It is a named function rather than a closure because any command that
// declares its own persistent pre-run shadows this one: cobra walks up the
// parent chain and stops at the first hook it finds unless
// EnableTraverseRunHooks is set, which niwa does not set. A command with its
// own hook must therefore call this explicitly -- see sessionCmd, where
// forgetting to do so silently disabled the shell navigation protocol for the
// whole worktree command group (#281).
func rootPersistentPreRun(cmd *cobra.Command, args []string) error {
	// NIWA_RESPONSE_FILE is the shell-wrapper/CLI protocol channel for
	// landing-path delivery. Capture its value into a package-level cache
	// and unset the environment variable so subprocesses (git, gh, hook
	// scripts, etc.) don't inherit it -- a buggy or malicious child that
	// writes to the response file would redirect the shell wrapper's cd
	// target. See docs/designs/current/DESIGN-shell-navigation-protocol.md.
	if err := captureNiwaResponseFile(); err != nil {
		return err
	}
	// The session watcher stops here: it needs the response file out of its
	// environment, so the runner it starts can't write to it, and nothing
	// else. Setup added below for the commands that act on workspaces must
	// not run in it. The check for a missing watcher below is the case in
	// point: run by a watcher still waiting for the lock, it would find the
	// lock free and start another copy of itself. This is a branch rather
	// than a hook of its own on observe run so that the root's hook stays the
	// only one in the tree that needn't chain.
	if cmd == observeRunCmd {
		return nil
	}
	// observe ensure is the check below as a command: its own run makes it
	// once and reports how it went, so the hook doesn't make it first. The
	// notice below is for a person at a workspace, and the scheduler runs this.
	if cmd == observeEnsureCmd {
		return nil
	}
	// The gate stops here too. It runs before every tool call, so it skips
	// the setup below: no watcher restart, no notices, nothing printed but
	// its document.
	if isGateCommand(cmd) {
		return nil
	}
	// So do the guards, for the same reason. A session reads what a refusing
	// guard prints, so nothing but the refusal may be there.
	if isWatchGuardCommand(cmd) {
		return nil
	}
	noColor = os.Getenv("NO_COLOR") != ""
	home := enginebase.HomeDir()
	// observe at-login on proves its item by the item's own check. Made here
	// first, the check would start the watcher, or fail and hold off the next
	// one, and the item's run would pass having done nothing. observe folders
	// set and clear change what a start goes by and then make it themselves.
	//
	// niwa sessions leaves the check out because it is a plain read: people and
	// programs list sessions with it, and its help promises that it starts no
	// watcher. The command itself is compared, not its name, so another command
	// called sessions still makes the check. The notice below stays: it only
	// reads.
	if cmd != observeAtLoginOnCmd && cmd != observeFoldersSetCmd && cmd != observeFoldersClearCmd && cmd != sessionsCmd {
		restartWatcher(cmd.ErrOrStderr(), home, foldersVoiceOf(cmd))
	}
	// After the observe run return, like the restart check: the watcher must
	// neither read the watch records nor print into its own log.
	if cwd, err := watchNoticeCwd(); err == nil {
		printWatchFailureNotice(cmd.ErrOrStderr(), home, cwd)
	}
	return nil
}

func init() {
	rootCmd.Version = buildinfo.Version()
	// gate is a top-level command, so an older niwa answers "unknown
	// command" (exit 1) to a shim that calls it rather than printing help.
	rootCmd.AddCommand(gateCmd)
	rootCmd.PersistentFlags().BoolVar(&noProgress, "no-progress", false,
		"disable TTY status-line animations; use append-only output regardless of terminal state")
}

// Execute runs the root command.
//
// Most errors propagate through cobra's default handling: print to stderr
// and exit 1. Commands that need a specific exit code (currently
// `niwa session attach` and `niwa session detach`) return a
// *sessionattach.ExitCodeError; we type-assert here, print the message if
// present, and use the Code field for os.Exit. This lets scripts wrap the
// commands and read exit codes per the PRD's Exit Code Mapping table.
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		var ece *sessionattach.ExitCodeError
		if errors.As(err, &ece) {
			if ece.Msg != "" {
				fmt.Fprintln(os.Stderr, ece.Msg)
			}
			os.Exit(ece.Code)
		}
		// PRD R23: *workspace.InitConflictError carries an ExitCode
		// field populated by the bootstrap classifier and the R25/R9/R13
		// dispatch paths. Print the error's rendered text (the display
		// wrapper produces the legacy "Detail\n  Suggestion" shape) and
		// exit with the typed code. ExitCode == 0 means the field was
		// not populated by the caller; fall back to the default exit 1
		// so older code paths constructing InitConflictError without an
		// explicit code keep their historical behavior.
		var ice *workspace.InitConflictError
		if errors.As(err, &ice) && ice.ExitCode > 0 {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(ice.ExitCode)
		}
		// *onboard.ExitCodeError carries niwa onboard's own exit-code
		// vocabulary (Decision 2): a third errors.As arm, same shape as
		// the sessionattach arm above.
		var oce *onboard.ExitCodeError
		if errors.As(err, &oce) {
			if oce.Msg != "" {
				fmt.Fprintln(os.Stderr, oce.Msg)
			}
			os.Exit(oce.Code)
		}
		// *exitCodeError carries the niwa authority group's exit codes (2
		// for usage, 1 for a config error).
		var xe *exitCodeError
		if errors.As(err, &xe) {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(xe.code)
		}
		// *watchExitError carries a scheduled watch pass's own exit codes:
		// 75 while waiting for Claude Code, which has already said so and
		// prints nothing more, and 78 for a preflight failure.
		var wxe *watchExitError
		if errors.As(err, &wxe) {
			if wxe.err != nil {
				fmt.Fprintln(os.Stderr, wxe.err)
			}
			os.Exit(wxe.code)
		}
		// A dispatch, workspace make or workspace retry a signal stopped
		// has run its failure path by the time its error gets here; niwa
		// then ends by that signal, as it did before they handled it.
		var die *dispatchInterruptedError
		if errors.As(err, &die) {
			fmt.Fprintln(os.Stderr, err)
			die.exit()
		}
		// A refused dispatch's error carries the dispatch line, which
		// follows the refusal.
		fmt.Fprint(os.Stderr, errorText(err))
		os.Exit(1)
	}
}
