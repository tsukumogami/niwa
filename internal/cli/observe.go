package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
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
	cfg := observerConfig(home, pathEnv, log)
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

// observerConfig is the watcher's configuration without its runner: the
// readers package observe may not reach itself, supplied from here. Trees is
// removal's tree verdict through removal.ReadLiveness, the reading reap uses;
// Transcript names a session's transcript the way attach names it.
func observerConfig(home, pathEnv string, log io.Writer) observe.Config {
	return observe.Config{
		Home:  home,
		PID:   os.Getpid(),
		Log:   log,
		Trees: observerTrees(home, pathEnv),
		Transcript: func(m observe.Marker) string {
			return sessionattach.TranscriptPath(home, m.Instance, m.SessionID)
		},
	}
}

// observerTrees reads the tree of every session a pass asks about. It takes
// one process listing for the whole pass, through the same hook the reap's
// pass takes its listing through, and only when some session needs a tree;
// then it reads each session's liveness against that one listing.
//
// The listing's environment resolves PATH and lsof only, filtered against
// the watcher's own directory as the runner's binary is. Every watched
// session is one niwa dispatched to Claude Code, since dispatch hands no
// other agent's session to the watcher.
func observerTrees(home, pathEnv string) func(context.Context, []observe.TreeQuery) map[string]observe.Tree {
	return func(ctx context.Context, queries []observe.TreeQuery) map[string]observe.Tree {
		if len(queries) == 0 {
			return nil
		}
		procs := listProcessesFunc(ctx, removal.NewProcessEnv(pathEnv, hostdir.ObserverDir(home)))
		env := livenessEnv(filepath.Join(home, ".claude", "jobs"), time.Now())
		out := make(map[string]observe.Tree, len(queries))
		for _, q := range queries {
			r := removal.ReadLiveness(ctx, env, removal.LivenessUnit{
				Agent:        string(agent.AgentClaude),
				SessionID:    q.Session,
				InstancePath: q.Instance,
			}, procs)
			out[q.Session] = observeTree(r.Tree)
		}
		return out
	}
}

// observeTree is removal's tree reading in the watcher's words.
func observeTree(t removal.Tree) observe.Tree {
	switch t {
	case removal.TreeQuiet:
		return observe.TreeQuiet
	case removal.TreeBusy:
		return observe.TreeBusy
	default:
		return observe.TreeUnreadable
	}
}
