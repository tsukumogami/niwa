package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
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
	Long:  observeHelp(),
}

// observeHelp is observe's long help: what the watcher does, then the class
// table rendered from package observe's one table, so the help can't drift
// from the classes the record carries.
func observeHelp() string {
	return `Read what the session watcher has recorded about dispatched sessions.

niwa dispatch starts one session watcher per host. It reads the runner's
session listing every two minutes, classifies each session niwa dispatched,
and records the result under ~/.niwa/observer/record/. It changes nothing:
the record says what it would have done, and nothing acts on that.

Any niwa command that finds a watched session and no watcher starts one and
says so in one line, so a watcher that was killed comes back with the next
command. The watcher
stops by itself once every session it watched is finished or gone, and
writes a final pass line before it goes.

Each session line carries one of these classes, the state it lines up
with, and the action acting work would have taken (WOULD):

` + observe.RenderClassTable() + `
A session the sources don't settle is "can't tell", and its line's reason
names the source that fell short.`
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

// observeRunCmd is the watcher process dispatch starts, and any other command
// restarts when it finds a watched session with no watcher. It is hidden
// because no one runs it by hand: it is started detached, and a second one
// exits once its wait for the host's lock runs out.
var observeRunCmd = &cobra.Command{
	Use:    "run",
	Short:  "Run the session watcher (started by niwa dispatch and restarted by any niwa command)",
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
// removal's reading through removal.ReadLiveness, the reading reap uses;
// Transcript names a session's transcript the way attach names it; JobsDir
// and DaemonLog are the runner's files under the home directory.
func observerConfig(home, pathEnv string, log io.Writer) observe.Config {
	return observe.Config{
		Home:  home,
		PID:   os.Getpid(),
		Log:   log,
		Trees: observerTrees(home, pathEnv),
		Transcript: func(m observe.Marker) string {
			return sessionattach.TranscriptPath(home, m.Instance, m.SessionID)
		},
		JobsDir:   jobsDirUnder(home),
		DaemonLog: runner.DaemonLog(home),
	}
}

// observerTrees reads removal's reading of every session a pass asks about.
// It takes one process listing for the whole pass, through the same hook the
// reap's pass takes its listing through, and only when some session needs a
// reading; then it reads each session's liveness against that one listing,
// one removal.ReadLiveness call per session, and carries out its verdict and
// its tree. Whether a row's pid lives is read from the same listing, so the
// pass still takes one listing and calls removal once per session.
//
// The listing's environment resolves PATH and lsof only, filtered against
// the watcher's own directory as the runner's binary is. Every watched
// session is one niwa dispatched to Claude Code, since dispatch hands no
// other agent's session to the watcher.
func observerTrees(home, pathEnv string) func(context.Context, []observe.TreeQuery) map[string]observe.TreeReading {
	return func(ctx context.Context, queries []observe.TreeQuery) map[string]observe.TreeReading {
		if len(queries) == 0 {
			return nil
		}
		procs := listProcessesFunc(ctx, removal.NewProcessEnv(pathEnv, hostdir.ObserverDir(home)))
		env := livenessEnv(jobsDirUnder(home), time.Now())
		out := make(map[string]observe.TreeReading, len(queries))
		for _, q := range queries {
			r := removal.ReadLiveness(ctx, env, removal.LivenessUnit{
				Agent:        observedAgent,
				SessionID:    q.Session,
				InstancePath: q.Instance,
			}, procs)
			out[q.Session] = observe.TreeReading{
				Tree:     observeTree(r.Tree),
				Liveness: observeLiveness(r.Liveness),
				Process:  observeProcess(procs, q.PID),
			}
		}
		return out
	}
}

// observeLiveness is removal's verdict in the watcher's words.
func observeLiveness(l removal.Liveness) observe.Liveness {
	switch l {
	case removal.LivenessGone:
		return observe.LivenessGone
	case removal.LivenessLive:
		return observe.LivenessLive
	default:
		return observe.LivenessUnreadable
	}
}

// observeProcess says whether pid is a process in procs: unread for no pid,
// unreadable when the listing failed.
func observeProcess(procs *removal.Listing, pid int) observe.Process {
	switch {
	case pid <= 0:
		return observe.ProcessUnread
	case procs == nil || procs.Err != nil:
		return observe.ProcessUnreadable
	}
	for _, p := range procs.Procs {
		if p.PID == pid {
			return observe.ProcessLive
		}
	}
	return observe.ProcessGone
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
