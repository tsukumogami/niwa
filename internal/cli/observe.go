package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/buildinfo"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	rootCmd.AddCommand(observeCmd)
	observeCmd.AddCommand(observeLogCmd)
	observeCmd.AddCommand(observeRunCmd)
	observeCmd.AddCommand(observeCorrectCmd)
	observeCmd.AddCommand(observePlantCmd)
	observeCmd.AddCommand(observeSummaryCmd)
	observeCmd.AddCommand(observeArmCmd)
	observeCmd.AddCommand(observeDisarmCmd)
	observeArmCmd.Flags().BoolVar(&observeArmGuard, "guard-reads-wake-record", false,
		"state that shirabe's question guard on this host reads niwa's wake record (niwa doesn't verify it)")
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
	observePlantCmd.Flags().StringVar(&observePlantRetire, "retire", "",
		"retire the planted case of this session (its full id or a leading part of it) instead of planting one")
	observePlantCmd.Flags().StringVar(&observePlantReason, "reason", "",
		"why the case is retired, kept on the retired line (required with --retire)")
	observeSummaryCmd.Flags().BoolVar(&observeSummaryJSON, "json", false,
		"print the summary as one JSON object")
	_ = observeCorrectCmd.MarkFlagRequired("class")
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
	observePlantRetire  string
	observePlantReason  string
	observeSummaryJSON  bool
	observeArmGuard     bool
)

// observeHome is the home directory the record lives under, or an error
// saying it can't be found.
func observeHome() (string, error) {
	home := enginebase.HomeDir()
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
and records the result under ~/.niwa/observer/record/. It changes nothing,
with one exception: on a host a person armed (niwa observe arm), it gets an
auto session standing on a dialog with nobody there moving again through
niwa retask's stop and wake, with a fixed message, and records what came
of it. Everywhere else the record says what it would have done.

Most niwa commands that find a watched session and no watcher start one and
say so in one line, so a watcher that was killed comes back with the next of
them. niwa sessions starts none, and niwa observe ensure makes this check and
does nothing else. The watcher stops by itself once every session it watched
is finished or gone, and writes a final pass line before it goes.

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
watched, rebuilt from the record, then a decision line (kind "decision")
for each session it found standing on a permission prompt or question
dialog: the decision, its reason word and the attempt count. On an armed
host an act's line also carries retask's outcome. A session that stopped or
stalled gets a decision line too, when the decision, its reason or the reset
time changed: what stopped it, and whether it would be brought back. With
--session, only the passes that watched that session are printed, each with
that session's reading alone.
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
	Use:   "plant <session> --class <class> | plant --retire <session> --reason <text>",
	Short: "Register or retire a planted case for the accuracy summary",
	Long: `Register or retire a planted case for the accuracy summary.

A planted case is a session you ran into a known stop on purpose. plant
appends one line beside the record naming the session's full id and the
class its first stop should get; niwa observe summary lists the case with
the class it got. The session needn't have run yet.

--retire takes a planted case out of the summary's planted condition, for a
case whose verdict no longer says anything about the watcher: one planted
before a fix, or one whose first stop wasn't the stop it was planted for.
It appends a retired line with --reason, up to 1024 bytes, and leaves the
earlier lines as they are; summary lists the case as retired with that
reason. It takes the session's full id or a leading part that names one
planted case, and refuses a case that isn't planted or is already retired.
Planting the session again puts the case back.`,
	Args: func(cmd *cobra.Command, args []string) error {
		if observePlantRetire != "" {
			return cobra.NoArgs(cmd, args)
		}
		return cobra.ExactArgs(1)(cmd, args)
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		if observePlantRetire != "" {
			if observePlantClass != "" {
				return errors.New("--retire takes no --class: it retires the case as it was planted")
			}
			line, err := observe.Retire(home, observePlantRetire, observePlantReason, time.Now())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "retired the planted case of %s: %s\n", line.Session, line.Reason)
			return nil
		}
		if observePlantReason != "" {
			return errors.New("--reason goes with --retire")
		}
		if observePlantClass == "" {
			return errors.New("give the class the planted session's first stop should get with --class")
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
class it got, each retired case with its reason, and the four conditions,
each pass or fail:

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

var observeArmCmd = &cobra.Command{
	Use:   "arm --guard-reads-wake-record",
	Short: "Turn the session watcher's acting on for this host",
	Long: `Turn the session watcher's acting on for this host.

Arming is a person's decision. arm refuses, writing nothing, unless niwa
places its caller as a person at a terminal, outside every agent session.
An agent that wants the watcher armed asks a person to arm it.

arm scores the record once, as niwa observe summary does, and refuses
unless all four accuracy conditions hold, naming each one that fails. It
also refuses without --guard-reads-wake-record, your statement that
shirabe's question guard on this host reads niwa's wake record. niwa
doesn't verify that statement. Don't arm before the guard reads the wake
record, and disarm if it stops reading it: a woken worker could otherwise
open a question the guard lets through as a typed turn. On a host whose
dispatched workers run without sandbox write restrictions, a worker can
rewrite the wake ledger and clear its own limit history; arm doesn't
refuse such a host, so decide whether that risk is acceptable first.

When the record and the flag pass, arm shows a code on the controlling
terminal and goes on only once you type it. Then it writes
~/.niwa/observer/armed, readable by you only, naming who armed the host:
your operating-system user, the principal niwa's global config declares,
when it declares one, and that niwa placed you as a person. arm refuses
when it can't name the user. Every pass reads the marker, and one that
doesn't record a person (a marker written before niwa recorded who armed
it as a person among them) leaves acting off until a person arms the host
again. Once a day the watcher scores the record again: when a
condition no longer holds it removes the marker itself and records a
decision line with reason "disarmed" naming the condition.

Killing the watcher doesn't switch acting off: a later niwa command starts
it again, and it reads the same marker. To switch acting off, run niwa
observe disarm. arm says so on the terminal before it shows the code.

Once armed, where the decision table ends in acting the watcher stops the
session and wakes it in place through niwa retask's path, as the observer:
every open call is declined, nothing is approved or answered, and the wake
carries a fixed message. Its wake is recorded in the session's delivery
ledger as kind observe; a delivered wake the ledger doesn't show turns
acting off again, with a disarmed line naming "ledger-missing".

Before it stops or wakes a session, the watcher asks niwa's authority check
about the session (the point observe-unstick) and acts only on a session
bound to its instance's record whose level leaves the point to the session
itself. A supervised or strict session, or one the check can't bind, is
left alone. Every act's decision line and ledger entry name the watcher and
who armed the host.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		place := observeArmPlace()
		if err := armRefusalFor(place); err != nil {
			return err
		}
		by, err := observeArmedBy()
		if err != nil {
			return err
		}
		by.Attribution = place
		a, err := observe.Arm(home, observeArmGuard, by, confirmArm, time.Now())
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "armed at %s on a record of %d stops\n", a.ArmedAt.Format(time.RFC3339), a.Summary.Stops)
		return nil
	},
}

var observeDisarmCmd = &cobra.Command{
	Use:   "disarm",
	Short: "Turn the session watcher's acting off for this host",
	Long: `Turn the session watcher's acting off for this host.

disarm removes ~/.niwa/observer/armed. The next pass records would-act
where it would have acted, or mode-not-asked where the workspace configures
a command it would have asked first. A host that isn't armed is left as it is.

The watcher starts nothing new from then on. A stop or a wake it is already
carrying out still finishes. When that is a stop, the wake after it is
refused and the session stays stopped. To get a session the watcher left
stopped going again, run niwa retask <name> "<what to do next>".

Unlike arm, disarm is open to every caller, an agent session included,
since turning acting off only holds sessions where they are.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		if err := observe.Disarm(home); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "disarmed: acting is off on this host")
		return nil
	},
}

// observeRunCmd is the watcher process dispatch starts, and most other commands
// restart when they find a watched session with no watcher. It is hidden
// because no one runs it by hand: it is started detached, and a second one
// exits once its wait for the host's lock runs out.
var observeRunCmd = &cobra.Command{
	Use:    "run",
	Short:  "Run the session watcher (started by niwa dispatch and restarted by most niwa commands)",
	Hidden: true,
	Args:   cobra.NoArgs,
	// No hook of its own: rootPersistentPreRun runs for it and returns right
	// after taking the response file out of the environment, so the watcher
	// gets none of the setup meant for commands that act on workspaces.
	RunE: func(cmd *cobra.Command, _ []string) error {
		home := enginebase.HomeDir()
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
	// Each pass finds claude again, with Resolve's checks, so a runner that
	// upgrades while the watcher runs is read at its new version, and one
	// whose old version was removed doesn't leave every pass unreadable.
	cfg.Resolve = func() (runner.Reader, string, error) {
		r, err := runner.New(pathEnv, hostdir.ObserverDir(home))
		if err != nil {
			return nil, "", err
		}
		return r, r.Path(), nil
	}
	return observe.Run(ctx, cfg)
}

// observerConfig is the watcher's configuration without its runner: the
// readers package observe may not reach itself, supplied from here. Trees is
// removal's reading through removal.ReadLiveness, the reading reap uses;
// Transcript finds a session's transcript (sessionlist.TranscriptPathFor); JobsDir
// and DaemonLog are the runner's files in Claude Code's config directory,
// under CLAUDE_CONFIG_DIR when it is set. Unstick is
// the watcher's one route to retask.
func observerConfig(home, pathEnv string, log io.Writer) observe.Config {
	host, _ := os.Hostname()
	answers := &observerAnswers{home: home, log: log}
	jobsDir := jobsDirFor(home)
	orphan := newOrphanFacts(home, jobsDir)
	transcripts := newTranscriptMemory()
	return observe.Config{
		Home:          home,
		Host:          host,
		OwnDispatchID: observerOwnDispatchID,
		PID:           os.Getpid(),
		// The version file a newer niwa reads to tell this watcher is
		// older (observe_replace.go).
		NiwaVersion: buildinfo.Version(),
		Log:         log,
		Trees:       observerTrees(home, pathEnv),
		Transcript: func(m observe.Marker) string {
			// Not Deep: this runs for every session on every pass, so it
			// never lists Claude Code's project folders. The watcher makes
			// its own checks on the path it gets.
			return sessionlist.TranscriptPathFor(sessiontranscript.Query{ClaudeDir: claudeconfig.Dir(home, os.Getenv), Instance: m.Instance, SessionID: m.SessionID, JobID: m.Recorded()})
		},
		JobsDir:     jobsDir,
		SessionsDir: statusRecordsDirFor(home),
		// Tells a subagent's open call from one an earlier stop cut off.
		ProcessStart: processStart,
		DaemonLog:    runner.DaemonLog(home, os.Getenv),
		BootTime:     removal.BootTime,
		CurrentID:    observerCurrentID(home),
		// Whether the session's instance was removed and another made at its
		// path since.
		InstanceRetaken: observerInstanceRetaken,
		// Whether another instance the session was put in is there
		// (observe_other_instance.go).
		OtherInstance: observerOtherInstance,
		FillIn:        observerFillIn(home),
		Facts:         observerFacts,
		// The same facts by the same rule, for a stopped or stalled session.
		// They and StopFacts share one memory of the transcripts they read;
		// Facts and StopStanding, asked about a dialog, scan the transcript
		// each time.
		BringBackFacts: observerBringBackFacts(transcripts),
		// Whether a PermissionRequest hook among the session's recorded
		// plugin directories owns its dialogs (observe_prompt_owner.go).
		PromptOwner: observerPromptOwner,
		// Whether a niwa stop of the session still stands (stop_standing.go).
		StopStanding: observerStopStanding,
		// What the decision about a stopped or stalled session needs of its
		// stop note, its unit's over mark and the wake pass's record
		// (observe_bringback.go). Holder stays unset: niwa has no way yet to
		// tell whether another program holds a session, so none is ever
		// recorded as one niwa would bring back.
		StopFacts: observerStopFacts(home, transcripts),
		// The acting function and the ledger read behind it
		// (observe_unstick.go). The watcher calls Unstick only on an armed
		// host.
		Unstick:      observerUnstick,
		WakeLedgered: observerWakeLedgered,
		// The workspace's answering commands (removalpass.AnswerGate), asked only
		// about a session the table would get moving, and only while acting is
		// on. Unasked says from the configuration alone that one went unasked.
		Answers: answers.decide,
		Unasked: answers.unasked,
		Mode:    answers.mode,
		// BringBackMode stays unset until something brings a stopped session
		// back: with nothing to act on the answer, no command is started for
		// one, on an armed host either. answers.bringBackMode is the function
		// for it (answers_bringback.go).
		// The workspace's needs read, asked before the table about a
		// session whose mode reads auto (answers_needs.go).
		Needs:          answers.needs,
		NeedsConnected: answers.needsConnected,
		PassBegin:      answers.begin,
		PassEnd: func() {
			answers.end()
			transcripts.endPass()
		},
		// The orphan path's facts for an idle worker (observe_orphan.go)
		// and the workspace's question-owner command (removalpass.AnswerGate). They
		// only read: the orphan path records what it would send and sends
		// nothing.
		Parent:    orphan.parent,
		Owner:     answers.owner,
		Ancestors: orphan.ancestors,
		// The alert sender (observe_alert.go). It reads the route at each
		// send; with no route the watcher never calls it.
		Send: observerSend(home),
	}
}

// observeArmPlace places the caller of niwa observe arm. Arming is a host's
// act, not a workspace's, so it names no workspace root: arm needs only
// whether the caller is a person, and any caller key places an agent whether
// or not a mapping identifies its session. A variable so a test can place
// its caller.
var observeArmPlace = func() attribution.Attribution { return callerplace.Place("") }

// armRefusalFor is the refusal for a caller that isn't a person, or nil for a
// person. The text names what placed the caller and, for an agent, tells it
// to ask a person; it doesn't describe how a caller would read as one.
func armRefusalFor(a attribution.Attribution) error {
	switch a.Kind {
	case attribution.Person:
		return nil
	case attribution.Agent:
		return fmt.Errorf("acting stays off: arming the session watcher is a person's decision, and this runs in an agent session (%s); ask a person to arm it; nothing was written", a.Evidence)
	}
	return fmt.Errorf("acting stays off: arming the session watcher is a person's decision, and niwa can't place this caller as a person at a terminal (%s); nothing was written", a.Evidence)
}

// armTerms is what arm shows on the terminal before it asks for the code:
// what arming turns on, and how to switch it off again.
const armTerms = "arming turns the session watcher's acting on for this host: where its decision table ends in acting, it stops and wakes dispatched sessions.\n" +
	"\n" +
	"Killing the watcher doesn't switch this off: a later niwa command starts it again. " +
	"To switch it off, run `niwa observe disarm`. " +
	"It starts nothing new from then on; a session it had already stopped may stay stopped until you run `niwa retask <name> \"<what to do next>\"`.\n" +
	"\n"

// confirmArm shows armTerms and asks the person at the controlling terminal
// to type the code before the marker is written.
func confirmArm() error {
	switch err := confirmOnTerminal(armTerms, "arm the session watcher"); {
	case err == nil:
		return nil
	case errors.Is(err, errNoTerminal):
		return errors.New("acting stays off: arming needs a code typed at the terminal, and there is no controlling terminal; nothing was written")
	case errors.Is(err, errNotConfirmed):
		return errors.New("acting stays off: the code typed didn't match; nothing was written")
	default:
		return fmt.Errorf("acting stays off: %w", err)
	}
}

// observeArmedBy names who is arming the host: the operating-system user, from
// the account database or else $USER, and the principal niwa's global config
// declares. A global config that can't be read, or declares an invalid
// principal, refuses the arm rather than arming under no principal.
var observeArmedBy = func() (observe.ArmedBy, error) {
	var by observe.ArmedBy
	if u, err := user.Current(); err == nil {
		by.User = u.Username
	}
	if by.User == "" {
		by.User = os.Getenv("USER")
	}
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return by, fmt.Errorf("acting stays off: niwa's global config can't be read to name the principal arming the host: %w", err)
	}
	if by.Principal, err = gc.Principal(); err != nil {
		return by, fmt.Errorf("acting stays off: %w", err)
	}
	return by, nil
}

// observerFacts reads the facts of a watched session from its
// niwa.session.facts/v1 document, the one niwa sessions prints, built from
// the marker's workspace the same way, as of now, the pass's time, with the
// activity that document doesn't carry (observedFacts). It takes no lock and
// writes nothing. A session the workspace's records don't resolve as a
// dispatched session reads every fact as unreadable.
//
// These are the facts a dialog is decided on, and a wake still owed to a
// session a dialog's act stopped, in the pass and again right before an act.
// observerBringBackFacts gives a stopped or stalled session's by the same rule
// (observedTurns), and differs in how it reads the transcript and in that no
// wake is owed there (wakeOwed).
func observerFacts(m observe.Marker, now time.Time) observe.SessionFacts {
	c, ok := observedCandidate(m)
	if !ok {
		return observe.SessionFacts{}
	}
	return observedFacts(c, m, now, wakeOwed(m))
}

// wakeOwed reports whether the watcher owes m's session a wake, or can't tell
// because the state it keeps for the session can't be read.
func wakeOwed(m observe.Marker) bool {
	st, err := observe.ReadUnstickState(enginebase.HomeDir(), m.SessionID)
	return err != nil || st.PendingWake != nil
}

// observedFacts are the facts of m's session, c in niwa's records, as of now:
// its session-facts document's, and the time a person may have been active at
// that the document doesn't carry (countPossible). The time m's session left an
// id whose transcript isn't read any more (observe.Marker.IDLeftAt) is one: a
// person may have typed there right before.
//
// With owed, no turn in doubt ends (observedActivity): an owed wake isn't sent
// while a turn is in doubt.
func observedFacts(c sessionlist.Candidate, m observe.Marker, now time.Time, owed bool) observe.SessionFacts {
	person, unattributed, doubts := observedActivity(c, m, now, owed)
	facts := factsFromDocument(sessionFactsWith(c, sessionlist.ActivityDoc(person, unattributed)))
	facts.TurnInDoubt, facts.PersonDoubt, facts.UnattributedDoubt = doubts.owed, doubts.person, doubts.unattributed
	if m.IDLeftAt.After(person.MaybeAt) {
		person.MaybeAt = m.IDLeftAt
	}
	return countPossible(facts, person, now)
}

// countPossible is f with an entry niwa can't place (person.MaybeAt: a line it
// can't read or date, a command nothing says who sent, an id left) counted as an
// unattributed turn, at the latest time it may have been written, for as long
// as it is less than observe.PersonWindow old at now. A later unattributed turn
// keeps its own time. It is no part of the session-facts document or of a mode
// request, whose times are of turns niwa found.
//
// While such an entry holds the session, and only then, a person's activity
// that is unknown only because the read didn't reach far enough back reads as
// none: whatever lies there, the session is held, and the entry says until
// when. One unknown for any other reason stays unreadable, and the line names
// it. An unattributed activity gives way to the entry whatever made it unknown:
// the entry holds the session by itself, and once it is past the window the
// activity reads as unknown again.
func countPossible(f observe.SessionFacts, person activity.Activity, now time.Time) observe.SessionFacts {
	at := person.MaybeAt
	if at.IsZero() || now.Sub(at) >= observe.PersonWindow {
		return f
	}
	if last := f.LastUnattributedActivity; !last.OK || at.After(last.Value) {
		f.LastUnattributedActivity = observe.Fact[time.Time]{Value: at, OK: true}
	}
	if person.State == activity.StateUnknown && person.Reason == activity.ReasonBeyondRead {
		f.LastPersonActivity = observe.Fact[time.Time]{OK: true}
	}
	return f
}

// observerCurrentID is observe.Config's CurrentID: the id niwa's records name
// m's session by now, and the one it runs under.
//
// The recorded id is the one in the launch record of m's dispatch, which niwa
// resume rewrites, or, where there is no such record, the one m holds. A
// marker that names no dispatch has none, so a niwa resume of its session
// isn't followed; observerOwnDispatchID gives such a marker its dispatch's id
// at the watcher's start where it can. The recorded id's session mapping has
// to be dispatch's and name m's instance. The running id is what Claude Code's
// own record of that session names (removalpass.ObservedRunningID). Any read
// that fails leaves the ids uncertain, as does a niwa resume that has
// rewritten only one of the two records so far. The answer then has no running
// id, and gives the recorded one (movedRecordedID) only where niwa's records
// name another than m does.
func observerCurrentID(home string) func(observe.Marker) observe.CurrentIDs {
	return func(m observe.Marker) observe.CurrentIDs { return currentIDs(home, m) }
}

// observerRecordsRoot is where the watcher looks for an agent's session
// records: the directories it reads the listing's job states from, under home
// or where the agent's own variable puts them (jobsDirFor). It is for
// removalpass.ObservedRunningID, whose comment says why no other caller may
// pass it a root of its own.
func observerRecordsRoot(home string) removalpass.RecordsRoot {
	return func(r agentplan.SessionRecords) string {
		return removal.RecordStoreRoot(r, home, os.Getenv)
	}
}

func currentIDs(home string, m observe.Marker) observe.CurrentIDs {
	recorded := m.Recorded()
	if authority.ValidDispatchID(m.DispatchID) {
		switch rec, err := workspace.ReadLaunchRecordChecked(m.WorkspaceRoot, m.DispatchID); {
		case err == nil && rec.SessionID != "":
			recorded = rec.SessionID
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return observe.CurrentIDs{Recorded: movedRecordedID(m, "")}
		}
	}
	if _, ok := watchedMapping(m, recorded); !ok {
		return observe.CurrentIDs{Recorded: movedRecordedID(m, recorded)}
	}
	running, certain := removalpass.ObservedRunningID(recorded, m.Instance, m.WorkspaceRoot, observerRecordsRoot(home))
	return observe.CurrentIDs{Running: running, Recorded: recorded, Certain: certain}
}

// observerInstanceRetaken is observe.Config's InstanceRetaken. It compares the
// dispatch m names with the one the instance's authority record names, never
// session ids: a dispatch keeps its id when Claude Code or niwa resume gives
// its session a new one, resume and reset put the same dispatch's record back,
// and a dispatch writes its own into the new instance it makes. A record that is
// missing, can't be read or names no dispatch says nothing, and neither does a
// marker that names none.
func observerInstanceRetaken(m observe.Marker) bool {
	if !authority.ValidDispatchID(m.DispatchID) {
		return false
	}
	rec, found, err := workspace.ReadAuthorityRecord(m.Instance)
	return err == nil && found && rec.DispatchID != m.DispatchID
}

// movedRecordedID is the id niwa's records have m's session by when they don't
// agree, and "" when that is the one m holds or none names it. launched is the
// id the launch record gives, or "" when it can't be read. The session mapping
// goes before it: niwa resume writes the new mapping, removes the old one and
// only then rewrites the launch record, a write that can fail.
func movedRecordedID(m observe.Marker, launched string) string {
	id := dispatchMappingID(m)
	if id == "" {
		id = launched
	}
	if id == m.Recorded() {
		return ""
	}
	return id
}

// dispatchMappingID is the id of the one session mapping of m's dispatch, which
// has to name m's instance, and "" when there is none or more than one.
func dispatchMappingID(m observe.Marker) string {
	if !authority.ValidDispatchID(m.DispatchID) {
		return ""
	}
	mappings, err := workspace.ListSessionMappings(m.WorkspaceRoot)
	if err != nil {
		return ""
	}
	found := ""
	for _, mapping := range mappings {
		if mapping.DispatchID != m.DispatchID {
			continue
		}
		if _, ok := watchedMapping(m, mapping.SessionID); !ok || found != "" {
			return ""
		}
		found = mapping.SessionID
	}
	return found
}

// watchedMapping is the session mapping m's workspace holds for recorded, when
// dispatch wrote it and it names m's instance.
func watchedMapping(m observe.Marker, recorded string) (workspace.SessionMapping, bool) {
	mapping, err := removalpass.AuthorityReadSessionMapping(m.WorkspaceRoot, recorded)
	if err != nil || mapping.Origin != workspace.MappingOriginDispatch ||
		!removalpass.MappingNamesInstance(mapping, workspace.CanonicalPath(m.Instance)) {
		return workspace.SessionMapping{}, false
	}
	return mapping, true
}

// observerOwnDispatchID is observe.Config's OwnDispatchID: the dispatch id m
// lacks. An earlier niwa filled markers in with fillInDispatchID where the
// session's mapping had the id, and without it a niwa resume of the session
// can't be followed. It is "" for a marker that names its dispatch already,
// and where the mapping isn't dispatch's, names another session or instance,
// or holds no valid dispatch id.
func observerOwnDispatchID(m observe.Marker) string {
	if authority.ValidDispatchID(m.DispatchID) {
		return ""
	}
	mapping, ok := watchedMapping(m, m.Recorded())
	if !ok || mapping.SessionID != m.Recorded() || !authority.ValidDispatchID(mapping.DispatchID) {
		return ""
	}
	return mapping.DispatchID
}

// observedCandidate is m's session as niwa's records hold it, under the id
// they name it by. ok is false when they don't resolve that id to it.
func observedCandidate(m observe.Marker) (sessionlist.Candidate, bool) {
	id := m.Recorded()
	c, err := resolveDispatchedSession(m.WorkspaceRoot, verbObserve, id)
	return c, err == nil && c.SessionID == id
}

// observedActivity is when a person was last active in m's session, c in
// niwa's records, and when its last unattributed turn was. The transcript and
// the ledger are those of the id the session runs under. One that has gone on
// under a new id has a second transcript, under the id niwa's records name,
// and the later time of the two counts: a person may have typed right before
// the change. Where either can't be told, neither can the whole; a transcript
// under the recorded id that doesn't exist says nothing. The dispatch prompt
// is in the first transcript, so the second one's opening turn counts as any
// other does. The later of the two transcripts' entries niwa can't place
// (Activity.MaybeAt) goes with the person's, whichever that is.
//
// In a session that never changed its id, an unattributed turn niwa can't tell
// from another counts at the latest time it may have been (Activity.DoubtAt)
// once a turn or answer that is a person's came after it. Without a later one
// it stays unknown. That holds also where niwa's entries claim every turn in
// doubt, so that the person's own activity reads as an earlier one, and where
// one of them claims a turn after the person's, which may be a person's too.
//
// A turn without a readable time is no turn in doubt, and keeps none open. It
// counts as no later than the next dated one after it in the file, because the
// file is only ever added to. So a person's later turn covers it, and one after
// that turn holds the session by itself for a while (countPossible).
//
// After a changed id it stays unknown whatever came later: the turns are spread
// over two transcripts, or one isn't read any more (observe.Marker.IDLeftAt), and
// niwa can't be sure there that no person was cut off. It also stays unknown
// while a wake is owed, and doubts.owed then says that this is why.
func observedActivity(c sessionlist.Candidate, m observe.Marker, now time.Time, owed bool) (person, unattributed activity.Activity, doubts turnDoubts) {
	if c.SessionID == m.SessionID {
		person, unattributed = observedTurns(c, now)
		doubt := unattributed.DoubtAt
		again := person.State == activity.StateAt && person.At.After(doubt)
		if !doubt.IsZero() && again && !owed && m.IDLeftAt.IsZero() {
			unattributed = activity.Activity{State: activity.StateAt, At: doubt}
		}
		return person, unattributed, doubtsOf(owed, person, unattributed, nil, nil)
	}
	first := c
	c.SessionID = m.SessionID
	c.ScanTranscript = countOpening(c.ScanTranscript)
	person, unattributed = observedTurns(c, now)
	if transcriptMissing(first) {
		return person, unattributed, doubtsOf(owed, person, unattributed, nil, nil)
	}
	p, u := observedTurns(first, now)
	doubts = doubtsOf(owed, person, unattributed, &p, &u)
	return laterActivity(person, p), laterActivity(unattributed, u), doubts
}

// turnDoubts are the turns in doubt behind a session's two activities, for a
// decision line's detail. owed says that a wake is owed and one of the
// unattributed turns is in doubt.
type turnDoubts struct {
	owed                 bool
	person, unattributed observe.Doubt
}

// doubtsOf are the turns in doubt behind person and unattributed, read under
// the id the session runs under, and behind oldPerson and oldUnattributed, read
// under the one it had before, nil when nothing was. With owed, a doubtful
// unattributed turn alone keeps the wake from being sent, so it's named
// whatever the other transcript reads.
func doubtsOf(owed bool, person, unattributed activity.Activity, oldPerson, oldUnattributed *activity.Activity) turnDoubts {
	d := turnDoubts{person: doubtBehind(person, oldPerson), unattributed: doubtBehind(unattributed, oldUnattributed)}
	if !owed {
		return d
	}
	switch {
	case oldUnattributed != nil && !oldUnattributed.DoubtAt.IsZero():
		d.owed, d.unattributed = true, observe.DoubtOldID
	case !unattributed.DoubtAt.IsZero():
		d.owed, d.unattributed = true, observe.DoubtTurn
	}
	return d
}

// doubtBehind is the turn in doubt that makes an activity unknown, a under the
// id the session runs under and old under the one before. A doubt under the old
// id goes first, since only that one never ends. There is none where either
// can't be read for another reason, which a turn in doubt would hide. A read
// that only didn't reach far enough back is no such reason.
func doubtBehind(a activity.Activity, old *activity.Activity) observe.Doubt {
	inDoubt := func(a activity.Activity) bool {
		return a.State == activity.StateUnknown && a.Reason == activity.ReasonAmbiguousClaim && !a.LedgerUnread
	}
	unreadable := func(a activity.Activity) bool {
		return a.State == activity.StateUnknown && a.Reason != activity.ReasonBeyondRead && !inDoubt(a)
	}
	switch {
	case unreadable(a) || old != nil && unreadable(*old):
		return ""
	case old != nil && inDoubt(*old):
		return observe.DoubtOldID
	case inDoubt(a):
		return observe.DoubtTurn
	}
	return ""
}

// countOpening is scan, or the usual one when it's nil, for a transcript that
// doesn't begin with the session's dispatch prompt: its opening turn is a turn
// like any other, and so is a command it opens with.
func countOpening(scan func(string) (activity.Result, error)) func(string) (activity.Result, error) {
	return func(path string) (activity.Result, error) {
		if scan == nil {
			scan = func(path string) (activity.Result, error) { return activity.Scan(path, activity.MaxRead) }
		}
		res, err := scan(path)
		res.Continued = true
		// A transcriptMemory may keep the scan, so its entries stay as they are.
		res.Possible = slices.Clone(res.Possible)
		for i := range res.Possible {
			res.Possible[i].Opening = false
		}
		return res, err
	}
}

// observedTurns is the person's activity and the unattributed one that c's
// own transcript and ledger show. It is the observer's one rule for whether
// somebody is there: for a dialog and for a stopped or stalled session, in the
// pass and right before an act.
//
// A turn that could only sit before the part of a long transcript the read
// reached is no turn here once it can't be newer than observe.PersonWindow
// (activity.QuietBeyondRead): the window is all a turn holds a session for.
// Otherwise a long session nobody types in could never be got moving. Such an
// activity has no time, and no MaybeAt either, which would be past the window.
func observedTurns(c sessionlist.Candidate, now time.Time) (person, unattributed activity.Activity) {
	person, unattributed, res := sessionlist.ScanPersonTurn(c, now)
	for _, a := range []*activity.Activity{&person, &unattributed} {
		if activity.QuietBeyondRead(res, *a, now, observe.PersonWindow) {
			*a = activity.Activity{State: activity.StateNone}
		}
	}
	return person, unattributed
}

// transcriptMissing reports whether nothing at all is there as c's
// transcript. A file of its name that wasn't accepted is something.
func transcriptMissing(c sessionlist.Candidate) bool {
	_, err := sessiontranscript.Find(sessiontranscript.Query{
		ClaudeDir: claudeconfig.Dir(enginebase.HomeDir(), os.Getenv),
		Instance:  c.InstancePath,
		SessionID: c.SessionID,
		Deep:      true,
	})
	var none *sessiontranscript.NotFoundError
	return errors.As(err, &none) && len(none.Rejected) == 0
}

// laterActivity is the later of two activities, and unknown when either is.
// It has the later MaybeAt of the two, whichever it is. Of two unknown ones it
// is the one that isn't merely beyond the read, since that is the only reason
// countPossible settles.
func laterActivity(a, b activity.Activity) activity.Activity {
	maybe := a.MaybeAt
	if b.MaybeAt.After(maybe) {
		maybe = b.MaybeAt
	}
	later := a
	switch {
	case a.State == activity.StateUnknown:
		if b.State == activity.StateUnknown && a.Reason == activity.ReasonBeyondRead {
			later = b
		}
	case b.State == activity.StateUnknown,
		b.State == activity.StateAt && (a.State != activity.StateAt || b.At.After(a.At)):
		later = b
	}
	later.MaybeAt = maybe
	return later
}

// observerBringBackFacts is observerFacts for the decision about a stopped or
// stalled session. The transcript is read through transcripts, nil for a fresh
// read each time. These facts are recorded and nothing acts on them; an act has
// to read them again without it.
func observerBringBackFacts(transcripts *transcriptMemory) func(observe.Marker, time.Time) observe.SessionFacts {
	return func(m observe.Marker, now time.Time) observe.SessionFacts {
		c, ok := observedCandidate(m)
		if !ok {
			return observe.SessionFacts{}
		}
		c.ScanTranscript = transcripts.scan
		return observedFacts(c, m, now, false)
	}
}

// verbObserve names the observer in the refusals a facts read can build; none
// of them is shown.
const verbObserve = "observe"

// factsFromDocument maps a session-facts document onto the observer's facts.
// The mode is the document's value, so a session whose launch record holds no
// mode (set_by not-recorded) reads interactive, and an unreadable mode reads
// unreadable. A wait of null is no hold, an object a hold, and an unreadable
// one unreadable. Activity at a time gives that time, none gives the zero
// time, and unknown, for any reason, reads unreadable. The last unattributed
// turn reads the same way (unattributedFact).
func factsFromDocument(d clidoc.SessionFacts) observe.SessionFacts {
	var f observe.SessionFacts
	if !d.Mode.Unreadable && d.Mode.Value != "" {
		f.Mode = observe.Fact[string]{Value: d.Mode.Value, OK: true}
	}
	switch {
	case d.Wait == nil:
		f.Wait = observe.Fact[bool]{OK: true}
	case !d.Wait.Unreadable:
		f.Wait = observe.Fact[bool]{Value: true, OK: true}
	}
	switch d.Activity.State {
	case clidoc.ActivityNone:
		f.LastPersonActivity = observe.Fact[time.Time]{OK: true}
	case clidoc.ActivityAt:
		if at, err := time.Parse(time.RFC3339, d.Activity.At); err == nil {
			f.LastPersonActivity = observe.Fact[time.Time]{Value: at, OK: true}
		}
	}
	f.LastUnattributedActivity = unattributedFact(d.Activity)
	return f
}

// unattributedFact is the observer's form of a session's last unattributed
// turn. A reason means niwa couldn't tell, and a time that doesn't parse
// can't be trusted: both read unreadable, which gives cant-tell. Neither
// field means the read found no unattributed turn.
func unattributedFact(a clidoc.Activity) observe.Fact[time.Time] {
	switch {
	case a.UnattributedReason != "":
		return observe.Fact[time.Time]{}
	case a.LastUnattributedAt == "":
		return observe.Fact[time.Time]{OK: true}
	}
	at, err := time.Parse(time.RFC3339, a.LastUnattributedAt)
	if err != nil {
		return observe.Fact[time.Time]{}
	}
	return observe.Fact[time.Time]{Value: at, OK: true}
}

// fillInDispatchID is the dispatch id a filled-in marker carries when neither
// its session's mapping nor a lineage entry in its workspace names one.
const fillInDispatchID = "fill-in"

// fillInMappingMax bounds a session mapping read at start-up. A real one is
// well under a kilobyte.
const fillInMappingMax = 64 << 10

// observerFillIn finds, for the watcher's start, every live dispatched
// session in every registered workspace. It reads the global config's
// registry, skips a root that no longer exists, and reads each root's
// .niwa/sessions mappings. A mapping is kept when its origin is dispatch,
// its instance directory exists inside the workspace root, and the listing
// holds a row for its session other than a done job with no process, under the
// mapping's id or the one Claude Code has gone on with it under
// (removalpass.ObservedRunningID); each kept one becomes a marker under the id
// the listing has, carrying the mapping's creation time and its dispatch id.
// That is the mapping's own, else the one the workspace's lineage entry for
// the session has, else fillInDispatchID.
//
// A mapping that can't be read or doesn't parse comes back as an error naming
// its file and the kind of fault, never what the file holds. It starts no
// program and opens no connection: everything it reads is a local file.
func observerFillIn(home string) func(context.Context, runner.Listing) ([]observe.Marker, []error) {
	return func(ctx context.Context, listing runner.Listing) ([]observe.Marker, []error) {
		gc, err := config.LoadGlobalConfigFrom(removalpass.GlobalConfigPathUnder(home))
		if err != nil {
			return nil, []error{errors.New("the workspace registry couldn't be read")}
		}
		// A row whose job is done with no process left is a session that
		// already ended: the watcher that saw it finish removed its marker,
		// and filling it in again would record the same stop at every start.
		listed := map[string]bool{}
		for _, r := range listing.Rows {
			if r.State == "done" && (r.PID <= 0 || r.Status == "") {
				continue
			}
			listed[r.SessionID] = true
		}
		var markers []observe.Marker
		var errs []error
		seen := map[string]bool{}
		for _, name := range gc.RegisteredNames() {
			if err := ctx.Err(); err != nil {
				errs = append(errs, fmt.Errorf("stopped before every workspace was read: %w", err))
				break
			}
			ms, es := fillInWorkspace(ctx, home, gc.Registry[name].Root, listed)
			errs = append(errs, es...)
			for _, m := range ms {
				if !seen[m.SessionID] {
					seen[m.SessionID] = true
					markers = append(markers, m)
				}
			}
		}
		return markers, errs
	}
}

// fillInWorkspace returns the markers for one registered root's live
// dispatched sessions. A root that isn't an absolute path or no longer exists
// gives none, and no error.
func fillInWorkspace(ctx context.Context, home, root string, listed map[string]bool) ([]observe.Marker, []error) {
	if !filepath.IsAbs(root) {
		return nil, nil
	}
	root = filepath.Clean(root)
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, nil
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, nil
	}
	dir := workspace.SessionsDir(root)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []error{fmt.Errorf("the session mappings in %s couldn't be listed", dir)}
	}
	var lineage map[string]string
	var markers []observe.Marker
	var errs []error
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			errs = append(errs, fmt.Errorf("stopped before every session mapping in %s was read: %w", dir, err))
			break
		}
		stem, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !workspace.ValidSessionID(stem) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		m, err := readFillInMapping(path)
		if err != nil {
			errs = append(errs, fmt.Errorf("skipping the session mapping %s: %w", path, err))
			continue
		}
		if m.SessionID != stem {
			errs = append(errs, fmt.Errorf("skipping the session mapping %s: it names another session than its file name", path))
			continue
		}
		if m.Origin != workspace.MappingOriginDispatch || !instanceInside(m.InstancePath, realRoot) {
			continue
		}
		running := m.SessionID
		if !listed[running] {
			id, ok := removalpass.ObservedRunningID(m.SessionID, m.InstancePath, root, observerRecordsRoot(home))
			if !ok || !listed[id] {
				continue
			}
			running = id
		}
		id := m.DispatchID
		if !runner.BareName(id) {
			if lineage == nil {
				lineage = lineageDispatchIDs(root)
			}
			id = lineage[m.SessionID]
		}
		if id == "" {
			id = fillInDispatchID
		}
		marker := observe.Marker{
			SessionID:     running,
			DispatchID:    id,
			WorkspaceRoot: root,
			Instance:      filepath.Clean(m.InstancePath),
			DispatchedAt:  m.Created.UTC(),
		}
		if running != m.SessionID {
			marker.RecordedID = m.SessionID
		}
		markers = append(markers, marker)
	}
	return markers, errs
}

// readFillInMapping reads one session mapping without following a symlink or
// blocking on a FIFO, within fillInMappingMax. Its errors name the kind of
// fault only, never what the file holds.
func readFillInMapping(path string) (workspace.SessionMapping, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return workspace.SessionMapping{}, errors.New("it can't be opened (only a regular file is read, never through a symlink)")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return workspace.SessionMapping{}, errors.New("it is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, fillInMappingMax+1))
	if err != nil {
		return workspace.SessionMapping{}, errors.New("it can't be read")
	}
	if len(data) > fillInMappingMax {
		return workspace.SessionMapping{}, fmt.Errorf("it is larger than %d bytes", fillInMappingMax)
	}
	var m workspace.SessionMapping
	if err := json.Unmarshal(data, &m); err != nil {
		return workspace.SessionMapping{}, errors.New("it doesn't parse as a session mapping")
	}
	return m, nil
}

// instanceInside reports whether instance is an absolute path to an existing
// directory that lies inside realRoot once symlinks are resolved, and isn't
// the root itself.
func instanceInside(instance, realRoot string) bool {
	if !filepath.IsAbs(instance) {
		return false
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(instance))
	if err != nil {
		return false
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return false
	}
	rel, err := filepath.Rel(realRoot, real)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// lineageDispatchIDs maps each session id the root's lineage entries name to
// the dispatch id of the first such entry, in file-name order. An entry that
// can't be read, or is of a later version, names nothing.
func lineageDispatchIDs(root string) map[string]string {
	out := map[string]string{}
	results, err := workspace.ListLineageEntries(root)
	if err != nil {
		return out
	}
	for _, r := range results {
		if r.Err != nil || r.Entry.Parsed.LaterVersion {
			continue
		}
		sid := r.Entry.Parsed.Entry.SessionID
		if sid == "" || !runner.BareName(r.DispatchID) {
			continue
		}
		if _, ok := out[sid]; !ok {
			out[sid] = r.DispatchID
		}
	}
	return out
}

// observerTrees reads removal's reading of every session a pass asks about.
// It takes one process listing for the whole pass, through the same hook the
// reap's pass takes its listing through, and only when some session needs a
// reading; then it reads each session's liveness against that one listing,
// one removal.ReadLiveness call per session, and carries out its verdict and
// its tree. Whether a row's pid lives is read from the same listing, so the
// pass still takes one listing and calls removal once per session.
//
// Each reading also says whether the session's instance directory is gone,
// from an Lstat of its path that never follows a symlink and opens nothing
// inside it, and, when the listing failed, which kind of fault it was
// (observeListFailure), so the watcher can let go of a gone instance's
// session without a listing and log each kind of fault once.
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
		procs := removalpass.ListProcessesFunc(ctx, removal.NewProcessEnv(pathEnv, hostdir.ObserverDir(home)))
		env := sessionlist.LivenessEnv(jobsDirFor(home), time.Now(), idleGraceWarning)
		failure := observeListFailure(procs)
		out := make(map[string]observe.TreeReading, len(queries))
		for _, q := range queries {
			r := removal.ReadLiveness(ctx, env, removal.LivenessUnit{
				Agent:        sessionlist.ObservedAgent,
				SessionID:    q.Session,
				InstancePath: q.Instance,
			}, procs)
			out[q.Session] = observe.TreeReading{
				Tree:         observeTree(r.Tree),
				Liveness:     observeLiveness(r.Liveness),
				Process:      observeProcess(procs, q.PID),
				InstanceGone: instanceGone(q.Instance),
				ListFailure:  failure,
			}
		}
		return out
	}
}

// instanceGone reports whether the instance directory at path doesn't exist.
// An empty path, or an Lstat that fails any other way, is not gone: only a
// missing directory lets the watcher read a tree without a listing.
func instanceGone(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// observeListFailure is the kind of fault behind a failed process listing:
// missing when the program can't be found, denied on a permission error,
// failed otherwise, and "" when the listing was read. No listing at all is
// failed.
func observeListFailure(procs *removal.Listing) string {
	switch {
	case procs == nil:
		return runner.FaultFailed
	case procs.Err == nil:
		return ""
	default:
		return runner.FaultKind(procs.Err)
	}
}

// observeLiveness is removal's verdict in the watcher's words.
func observeLiveness(l removal.Liveness) observe.Liveness {
	switch l {
	case removal.LivenessGone:
		return observe.LivenessGone
	case removal.LivenessLive, removal.LivenessStopped:
		// A stopped session is still listed: to the watcher it is there.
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
