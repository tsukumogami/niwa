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
	observeCmd.AddCommand(observeCorrectCmd)
	observeCmd.AddCommand(observePlantCmd)
	observeCmd.AddCommand(observeSummaryCmd)
	observeLogCmd.Flags().StringVar(&observeLogSession, "session", "",
		"show only this session (its full id or a leading part of it)")
	observeLogCmd.Flags().StringVar(&observeLogSince, "since", "",
		"show only passes at or after this time (RFC 3339, or a date for the start of that UTC day)")
	observeLogCmd.Flags().StringVar(&observeLogUntil, "until", "",
		"show only passes at or before this time (RFC 3339, or a date for the whole of that UTC day)")
	observeCorrectCmd.Flags().StringVar(&observeCorrectAt, "at", "",
		"the t of the session line that started the stop, as the log prints it")
	observeCorrectCmd.Flags().StringVar(&observeCorrectClass, "class", "",
		"the class the stop should have had")
	observeCorrectCmd.Flags().StringVar(&observeCorrectNote, "note", "",
		"why the stop was wrongly classed, kept on the correction line (optional)")
	observePlantCmd.Flags().StringVar(&observePlantClass, "class", "",
		"the class the planted session's first stop should get")
	observeSummaryCmd.Flags().BoolVar(&observeSummaryJSON, "json", false,
		"print the summary as one JSON object")
	for _, c := range []*cobra.Command{observeCorrectCmd, observePlantCmd} {
		_ = c.MarkFlagRequired("class")
	}
	_ = observeCorrectCmd.MarkFlagRequired("at")
}

var (
	observeLogSession   string
	observeLogSince     string
	observeLogUntil     string
	observeCorrectAt    string
	observeCorrectClass string
	observeCorrectNote  string
	observePlantClass   string
	observeSummaryJSON  bool
)

// observeHome is the home directory the record lives under, or an error
// saying it can't be found.
func observeHome() (string, error) {
	home := userHomeDir()
	if home == "" {
		return "", errors.New("can't find your home directory, where the session watcher's record lives")
	}
	return home, nil
}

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
names the source that fell short.

The watcher records dispatched sessions only; a session niwa didn't
dispatch, a niwa watch review among them, gets no line and never keeps it
running. Every session line also says whether the session waits on a person
(waiting_on_person): a permission prompt its transcript confirms, a question
dialog, an open question, or a job state that holds it for a person or says
it needs one. An alert reads lines where kind is "session" and
waiting_on_person is true.`
}

var observeLogCmd = &cobra.Command{
	Use:   "log",
	Short: "Print the session watcher's record as JSON Lines",
	Long: `Print the session watcher's record as JSON Lines.

Each pass prints its pass line followed by the reading of every session it
watched, rebuilt from the record. With --session, only the passes that
watched that session are printed, each with that session's reading alone.
--since and --until keep only the passes inside that span, each end
included; each takes an RFC 3339 time or a date, which is a UTC day.

The record keeps thirty days, and stays within 64 MiB by dropping the pass
lines of its oldest days first, so an old day may print no passes.

The record names projects and paths, so log refuses a record directory or
file anyone but you can read or write.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		filter := observe.LogFilter{Session: observeLogSession}
		if observeLogSince != "" {
			if filter.Since, err = observe.ParseLogTime(observeLogSince, false); err != nil {
				return fmt.Errorf("--since: %w", err)
			}
		}
		if observeLogUntil != "" {
			if filter.Until, err = observe.ParseLogTime(observeLogUntil, true); err != nil {
				return fmt.Errorf("--until: %w", err)
			}
		}
		if !filter.Since.IsZero() && !filter.Until.IsZero() && filter.Until.Before(filter.Since) {
			return fmt.Errorf("--until %s is before --since %s", observeLogUntil, observeLogSince)
		}
		entries, err := observe.ReadLog(home, filter)
		if err != nil {
			return err
		}
		return observe.WriteLog(cmd.OutOrStdout(), entries)
	},
}

var observeCorrectCmd = &cobra.Command{
	Use:   "correct <session> --at <time> --class <class> [--note <text>]",
	Short: "Mark a recorded stop as wrongly classed",
	Long: `Mark a recorded stop as wrongly classed.

A stop is a dispatched session leaving working, named by its session and
the t of the session line that started it, as niwa observe log prints it.
correct appends one line beside the record naming the stop, the class it
was recorded with and the class you give, which niwa observe summary
counts. --note keeps your reason on the line, up to 1024 bytes. It refuses a
time that starts no stop of that session, a class the watcher doesn't
record and a longer note, and then writes nothing.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		at, err := time.Parse(time.RFC3339Nano, observeCorrectAt)
		if err != nil {
			return fmt.Errorf("--at %q isn't an RFC 3339 time: give the t of the stop's session line as niwa observe log prints it", observeCorrectAt)
		}
		line, err := observe.Correct(home, args[0], at, observe.Class(observeCorrectClass), observeCorrectNote, time.Now())
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "corrected the stop of %s at %s from %q to %q\n",
			line.Session, line.At.Format(time.RFC3339Nano), line.Recorded, line.Class)
		return nil
	},
}

var observePlantCmd = &cobra.Command{
	Use:   "plant <session> --class <class>",
	Short: "Register a planted case for the accuracy summary",
	Long: `Register a planted case for the accuracy summary.

A planted case is a session you ran into a known stop on purpose. plant
appends one line beside the record naming the session's full id and the
class its first stop should get; niwa observe summary lists the case with
the class it got. The session needn't have run yet.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		line, err := observe.Plant(home, args[0], observe.Class(observePlantClass), time.Now())
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "planted %s: its first stop should be %q\n", line.Session, line.Class)
		return nil
	},
}

var observeSummaryCmd = &cobra.Command{
	Use:   "summary",
	Short: "Score the record against the accuracy bar",
	Long: `Score the session watcher's record against the accuracy bar.

summary counts the stops of dispatched sessions: a session leaving working,
counted once under the class it first got. A pass whose listing couldn't be
read neither starts nor ends a stop, and the lines an older watcher wrote
for sessions niwa didn't dispatch count toward none. It prints the stops, the can't-tell and corrected counts
with their shares, each planted case with the class it should get and the
class it got, and the four conditions, each pass or fail:

  at least 200 stops
  every planted case classed as planted
  fewer than 1 in 100 stops corrected
  no more than 1 in 5 stops can't tell

The record passes only when all four do. --json prints the same as one
JSON object.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		s, err := observe.ReadSummary(home)
		if err != nil {
			return err
		}
		if observeSummaryJSON {
			return observe.WriteSummaryJSON(cmd.OutOrStdout(), s)
		}
		return observe.WriteSummary(cmd.OutOrStdout(), s)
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
