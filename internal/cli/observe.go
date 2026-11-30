package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

func init() {
	rootCmd.AddCommand(observeCmd)
	observeCmd.AddCommand(observeLogCmd)
	observeCmd.AddCommand(observeRunCmd)
	observeLogCmd.Flags().StringVar(&observeLogSession, "session", "",
		"show only this session (its full id or a leading part of it)")
}

var observeLogSession string

var observeCmd = &cobra.Command{
	Use:   "observe",
	Short: "Read what the session watcher has recorded",
	Long: `Read what the session watcher has recorded about dispatched sessions.

niwa dispatch starts one session watcher per host. It reads the runner's
session listing every two minutes, classifies each session niwa dispatched,
and records the result under ~/.niwa/observer/record/. It changes nothing:
the record says what it would have done, and nothing acts on that.`,
}

var observeLogCmd = &cobra.Command{
	Use:   "log",
	Short: "Print the session watcher's record as JSON Lines",
	Long: `Print the session watcher's record as JSON Lines.

Each pass prints its pass line followed by the reading of every session it
watched, rebuilt from the record. With --session, only the passes that
watched that session are printed, each with that session's reading alone.

The record names projects and paths, so log refuses a record directory or
file anyone but you can read or write.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home := userHomeDir()
		if home == "" {
			return errors.New("can't find your home directory, where the session watcher's record lives")
		}
		entries, err := observe.ReadLog(home, observeLogSession)
		if err != nil {
			return err
		}
		return observe.WriteLog(cmd.OutOrStdout(), entries)
	},
}

// observeRunCmd is the watcher process dispatch starts. It is hidden because
// no one runs it by hand: dispatch starts it detached, and a second one exits
// at once while the first holds the host's lock.
var observeRunCmd = &cobra.Command{
	Use:    "run",
	Short:  "Run the session watcher (started by niwa dispatch)",
	Hidden: true,
	Args:   cobra.NoArgs,
	// No hook of its own: rootPersistentPreRun runs for it and returns right
	// after taking the response file out of the environment, so the watcher
	// gets none of the setup meant for commands that act on workspaces.
	RunE: func(cmd *cobra.Command, _ []string) error {
		home := userHomeDir()
		if home == "" {
			return errors.New("can't find your home directory, where the session watcher keeps its record")
		}
		parent := cmd.Context()
		if parent == nil {
			parent = context.Background()
		}
		ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		return runObserver(ctx, home, os.Getenv("PATH"), cmd.ErrOrStderr())
	},
}

// runObserver resolves the runner and runs the watcher until ctx ends. When
// no trusted runner binary resolves, the watcher still runs and records every
// pass as unreadable, so the record shows why it saw nothing.
func runObserver(ctx context.Context, home, pathEnv string, log io.Writer) error {
	cfg := observe.Config{Home: home, PID: os.Getpid(), Log: log}
	r, err := runner.New(pathEnv, hostdir.ObserverDir(home))
	if err != nil {
		fmt.Fprintf(log, "niwa observe: %v\n", err)
		cfg.Reader = runner.Unavailable(err)
	} else {
		cfg.Reader = r
		cfg.RunnerPath = r.Path()
	}
	return observe.Run(ctx, cfg)
}
