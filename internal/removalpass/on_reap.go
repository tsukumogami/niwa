package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The on-reap command: [session.on_reap] in the workspace configuration, run
// once for each session niwa removes.
//
// It runs where niwa removes a session and nowhere else: the mapped reap
// (which `niwa reap` runs, and `niwa dispatch`, `niwa create` and `niwa watch`
// run first, idle-grace reclaim included) and its walk over stored mappings,
// `niwa destroy` when it removes a session or finds it already gone,
// `niwa watch`'s discard of a staged review whose session is gone, and
// `niwa retire` when something keeps the instance of a stopped session it
// marked over (see endRetiredSessions): the session is over though its files
// stay, so the command runs then without settling the mapping, and again when
// a later reap removes the instance. Not
// `niwa reset`, `niwa destroy --keep-session`, the reap of an unmapped
// instance, or a failed dispatch's rollback: none of those removes a session
// niwa knows by id.
//
// A run never changes the outcome of the step it runs in. A failure, a
// timeout, a skip or a run cut short prints one warning line and keeps the
// session's mapping, so the next reap that finds the session gone runs the
// command again. Only a run that started and failed counts toward
// OnReapFailureLimit: a skip (no time left, a key that isn't a plain
// identifier, a configuration that can't be read, a shell that couldn't be
// started) leaves the count as it was, and so does a run cut short: the
// command started, but niwa's clock (the step's 30-second budget, the pass's
// end or the stored records' share) stopped it before its own timeout. So a
// mapping dropped at the limit is always one whose command ran and failed
// that many times. After OnReapFailureLimit such runs the mapping is dropped
// with a final warning.
// When the mapping can't be written back, the raised count is held in the
// workspace's host directory instead (heldOnReapFailures), so a command that
// keeps failing still reaches the limit. A held count belongs to the mapping
// it was held for, known by its Created time: a fresh mapping written later
// under the same session id, as resume writes one, starts from its own count.

const (
	// onReapHeldCountDir is the directory, under the workspace's host
	// directory (~/.niwa/w-<key>), that holds a failure count the mapping
	// store couldn't take: one file per session id, holding the count in
	// decimal and the Created time of the mapping it was held for. niwa
	// destroy --workspace removes it with the root.
	onReapHeldCountDir = hostdir.OnReapFailuresDirName

	// OnReapFailureLimit is the failed run that drops a mapping: it is kept
	// through the first nine and dropped, with a final warning, on the tenth.
	OnReapFailureLimit = 10

	// onReapWaitDelay bounds how long a run waits, once its shell has exited
	// or been killed, for the pipes a leftover grandchild may hold open. It is
	// what keeps a run within its timeout plus one second.
	onReapWaitDelay = 500 * time.Millisecond

	// MaxOnReapReasonBytes bounds the reason a warning line prints.
	MaxOnReapReasonBytes = 200

	// maxOnReapStderrBytes bounds how much of a run's stderr is kept to quote
	// in its warning.
	maxOnReapStderrBytes = 4096
)

// OnReapStepBudget is the wall time all of one step's runs may take together.
// A run the budget can't start is skipped. A variable so a test can shorten it.
var OnReapStepBudget = 30 * time.Second

// OnReapShell is the shell the command runs under, by absolute path so the
// PATH niwa runs with can't substitute another one.
var OnReapShell = "/bin/sh"

// ReapKeyFor recomputes a session's reap key from its mapping: the reap key a
// niwa watch review's mapping carries, else the dispatch id when the mapping
// has one, else the session id. It is the value the session was given at
// launch or by its SessionStart hook.
func ReapKeyFor(m workspace.SessionMapping) string {
	if m.ReapKey != "" {
		return m.ReapKey
	}
	if m.DispatchID != "" {
		return m.DispatchID
	}
	return m.SessionID
}

// RemovedSession is what the on-reap command is told about one session.
// Mapped and Failures never reach the command: Mapped says the run settles a
// session record, which a failed run keeps for a later reap, and Failures is
// the failed runs that record already counts. The warning for a failed run
// reads both to say whether a later reap runs it again.
type RemovedSession struct {
	SessionID    string
	ReapKey      string
	InstancePath string
	Mapped       bool
	Failures     int
}

// onReapFailedNext is what a failed run's warning adds: the session is
// already removed and only the command is left, so it says what finishes
// that and how the caller sees it is done. prior is the failed runs counted
// before this one; the run that reaches OnReapFailureLimit is the last, and
// settle's own warning says the record was dropped.
func onReapFailedNext(prior int) string {
	if prior+1 >= OnReapFailureLimit {
		return fmt.Sprintf("; the session itself is removed; this was run %d of %d, the last, so no later reap runs it again", OnReapFailureLimit, OnReapFailureLimit)
	}
	return fmt.Sprintf("; the session itself is removed and only this command is left: a later niwa reap runs it again (failed run %d of %d), and niwa sessions lists the session until a run succeeds", prior+1, OnReapFailureLimit)
}

// OnReapStep is one niwa step's on-reap runs. It loads [session.on_reap] once,
// on the first run that needs it, and holds the step's budget.
type OnReapStep struct {
	WorkspaceRoot string
	// out takes the command's standard output and every warning line.
	Out io.Writer

	loaded bool
	cfg    config.SessionOnReapConfig
	cfgErr error
	// wsCfg is the whole workspace config, which the secrets list resolves
	// against.
	wsCfg *config.WorkspaceConfig
	// secrets holds the listed secrets once the first run resolved them.
	secrets stepSecrets

	started time.Time
	// Ran is whether any run got as far as starting its command.
	Ran bool
	// RootGoes says the workspace root is meant to go after this step (niwa
	// destroy --workspace), and the kept session records with it, so the
	// warning for a missing configuration, or for settings that can't be had,
	// promises no later run.
	RootGoes bool
	// deadline, when set, is the end of the pass the step runs within; no
	// run gets time past it, whatever is left of the step's own budget.
	Deadline time.Time
	// deadlineReason is what a run skipped at deadline says ran out; empty
	// reads as the pass's time.
	deadlineReason string

	// lastWarning is the scrubbed reason of the last warning a run printed,
	// for a caller that reports a run's outcome in its own result.
	LastWarning string
}

func NewOnReapStep(workspaceRoot string, out io.Writer) *OnReapStep {
	return &OnReapStep{WorkspaceRoot: workspaceRoot, Out: out}
}

// load reads [session.on_reap] once. A configuration that can't be read, a
// missing file included, is an error, and no run in the step starts its
// command: the step's workspace was found by that file, so what it declares
// isn't known, and a record dropped now would lose the command's run for good.
func (s *OnReapStep) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	cfg, err := sessionlist.LoadWorkspaceConfig(s.WorkspaceRoot)
	if err != nil {
		s.cfgErr = err
		return
	}
	s.cfg = cfg.Session.OnReap
	s.wsCfg = cfg
}

// declared reports whether the workspace declares an on-reap command. A
// configuration that can't be read reports true: a run would fail on it with
// a warning rather than succeed with nothing to do.
func (s *OnReapStep) Declared() bool {
	s.load()
	return s.cfgErr != nil || strings.TrimSpace(s.cfg.Command) != ""
}

// warn prints the one warning line a run that didn't succeed gets. The
// session id comes from a mapping and the reason can carry the command's
// stderr or a configuration error, so both pass ScrubOnReapText.
func (s *OnReapStep) Warn(sessionID, reason string) {
	s.warnNext(sessionID, reason, "")
}

// warnNext is warn with next, niwa's own text on what happens now, after the
// scrubbed reason. next is never cut by the reason's bound, so a long stderr
// line can't hide what finishes the removal.
func (s *OnReapStep) warnNext(sessionID, reason, next string) {
	if redact := secretsRedactor(s.secrets.secrets); redact != nil {
		reason = redact(reason)
	}
	s.LastWarning = ScrubOnReapText(reason, MaxOnReapReasonBytes)
	fmt.Fprintf(s.Out, "niwa: warning: on-reap for session %s: %s%s\n",
		ScrubOnReapText(sessionID, 80), ScrubOnReapText(reason, MaxOnReapReasonBytes), next)
}

// warnWhole is warn for a reason that is niwa's own words and listed names only.
// It isn't cut, so that it names every setting.
func (s *OnReapStep) warnWhole(sessionID, reason string) {
	s.LastWarning = reason
	fmt.Fprintf(s.Out, "niwa: warning: on-reap for session %s: %s\n", ScrubOnReapText(sessionID, 80), reason)
}

// onReapOutcome is how one on-reap run went, as settle needs to know it.
type onReapOutcome int

const (
	// OnReapSucceeded: the command ran and exited 0, or the workspace
	// declares no command.
	OnReapSucceeded onReapOutcome = iota
	// OnReapFailed: the command started and didn't succeed: a non-zero exit,
	// or a kill at the end of its own full configured timeout. Only this
	// outcome counts toward OnReapFailureLimit.
	OnReapFailed
	// OnReapNotStarted: the command never started, so nothing about it
	// failed: no time was left, a value it would be given isn't a plain
	// identifier, the configuration couldn't be read, its settings couldn't be
	// had from one side (chooseSettings), or the shell couldn't be started. The
	// failure count stays as it was.
	OnReapNotStarted
	// onReapCutShort: the command started, but the time it was given was
	// less than its configured timeout (the step's budget or the pass's
	// deadline was nearer), and it was killed when that shorter time ran
	// out. niwa's clock stopped it, not its own timeout, so it says nothing
	// about the command and the failure count stays as it was.
	onReapCutShort
)

// rootGoesNext ends the warning for a command that wasn't started when no later
// run can come.
const rootGoesNext = "; once the workspace is removed the session's record is gone too, and nothing runs the command"

// run runs the command for one removed session and reports how it went. A
// workspace that declares no command succeeds without running anything.
// Anything else that keeps the command from succeeding has printed its
// warning line by the time this returns.
func (s *OnReapStep) Run(r RemovedSession) onReapOutcome {
	s.load()
	if s.cfgErr != nil {
		// The path comes last, and once: a long one is cut, and the cause isn't.
		cause := s.cfgErr
		var perr *fs.PathError
		if errors.As(cause, &perr) {
			cause = perr.Err
		}
		next := ""
		if r.Mapped && errors.Is(s.cfgErr, fs.ErrNotExist) {
			next = "; the session's record is kept, and a niwa reap runs the command once the file is back"
			if s.RootGoes {
				next = rootGoesNext
			}
		}
		s.warnNext(r.SessionID, fmt.Sprintf("could not read [session.on_reap]: %v (%s)", cause, sessionlist.WorkspaceConfigPath(s.WorkspaceRoot)), next)
		return OnReapNotStarted
	}
	command := strings.TrimSpace(s.cfg.Command)
	if command == "" {
		return OnReapSucceeded
	}
	// Both values reach the command's environment, and a command is free to
	// put them on a command line of its own, so each is checked here, at
	// reap, whatever was checked when it was written.
	if !ValidReapKey(r.ReapKey) {
		s.Warn(r.SessionID, "its reap key is not a plain identifier, so the command was not run")
		return OnReapNotStarted
	}
	if !ValidReapKey(r.SessionID) {
		s.Warn(r.SessionID, "its session id is not a plain identifier, so the command was not run")
		return OnReapNotStarted
	}

	if s.started.IsZero() {
		s.started = time.Now()
	}
	settings := settingNames(s.cfg.Env)
	if len(s.cfg.Secrets)+len(s.cfg.OptionalSecrets)+len(settings) > 0 && !s.secrets.done {
		// Resolving happens once per step and comes out of the step's budget
		// and the pass's time, never out of the command's own timeout.
		left := OnReapStepBudget - time.Since(s.started)
		if !s.Deadline.IsZero() {
			left = min(left, time.Until(s.Deadline))
		}
		s.secrets.get(context.Background(), s.WorkspaceRoot, s.wsCfg, s.cfg.Secrets, s.cfg.OptionalSecrets, settings, left, "on-reap", func(line string) {
			fmt.Fprintln(s.Out, line)
		})
	}
	if s.secrets.noSettings != "" {
		// Run in the wrong place it could settle a record nothing was closed for.
		if s.cfgErr = configGone(s.WorkspaceRoot); s.cfgErr != nil {
			return s.Run(r)
		}
		next := "; a later reap runs it"
		switch {
		case s.RootGoes:
			next = rootGoesNext
		case !r.Mapped:
			// niwa retire's record is still there, a discarded review's isn't.
			next += " if the session's record is still there"
		}
		s.warnWhole(r.SessionID, "the command was not started: "+s.secrets.noSettings+next)
		return OnReapNotStarted
	}
	remaining := OnReapStepBudget - time.Since(s.started)
	if remaining <= 0 {
		s.Warn(r.SessionID, fmt.Sprintf("skipped: this step's %s on-reap budget is spent; a later reap runs it", OnReapStepBudget))
		return OnReapNotStarted
	}
	// limiter names what bounds remaining, for the warning of a run that
	// limit cuts short.
	limiter := fmt.Sprintf("this step's %s on-reap budget ran out", OnReapStepBudget)
	if !s.Deadline.IsZero() {
		what := s.deadlineReason
		if what == "" {
			what = "the pass's time ran out"
		}
		left := time.Until(s.Deadline)
		if left <= 0 {
			s.Warn(r.SessionID, "skipped: "+what+"; a later reap runs it")
			return OnReapNotStarted
		}
		if left < remaining {
			remaining = left
			limiter = what
		}
	}
	timeout := s.cfg.TimeoutDuration()
	// cutBy is empty when the command gets its whole configured timeout; a
	// kill then is its own timeout and counts. Otherwise it names the limit
	// that shortened the run, and a kill is that limit's, not the command's.
	cutBy := ""
	if timeout > remaining {
		timeout = remaining
		cutBy = limiter
	}

	outcome, reason := s.exec(command, timeout, cutBy, r)
	switch {
	case outcome == OnReapFailed && r.Mapped:
		s.warnNext(r.SessionID, reason, onReapFailedNext(r.Failures))
	case outcome != OnReapSucceeded:
		s.Warn(r.SessionID, reason)
	}
	return outcome
}

// exec runs command once and returns its outcome, with the reason when it
// didn't succeed.
//
// The command runs under sh -c from the workspace root, in its own process
// group, with stdin at /dev/null. On timeout the whole group is killed. Its
// standard output goes to s.out a line at a time, each line through
// removal.ScrubEvidence, since what the command prints about a session can
// carry what the session's unit holds, and under a label naming the session,
// so the line can't be read as output of the command whose reap ran it (a
// dispatch, say); its standard error is kept, bounded,
// so the warning can quote its last line. cmd.WaitDelay stops Wait from
// waiting on a pipe a grandchild still holds, including one that left the
// group with setsid and so outlived the kill.
//
// cutBy is empty when timeout is the command's whole configured timeout, and
// otherwise names the step budget or pass deadline that shortened it: a kill
// at a shortened timeout is onReapCutShort, not OnReapFailed.
func (s *OnReapStep) exec(command string, timeout time.Duration, cutBy string, r RemovedSession) (onReapOutcome, string) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	stdout := NewScrubLineWriter(s.Out, 400)
	stdout.prefix = fmt.Sprintf("niwa: on-reap for session %s: ", ScrubOnReapText(r.SessionID, 80))
	redact := secretsRedactor(s.secrets.secrets)
	stdout.redact = redact
	defer stdout.Flush()
	stderr := &TailBuffer{Max: maxOnReapStderrBytes}
	cmd := exec.CommandContext(ctx, OnReapShell, "-c", command)
	cmd.Dir = s.WorkspaceRoot
	cmd.Env = s.secrets.commandEnv(func(declared []string) []string {
		return onReapEnv(declared, r, ConfiguredCommandPATH(s.WorkspaceRoot))
	}, s.cfg.Env, slices.Concat(s.cfg.Secrets, s.cfg.OptionalSecrets))
	// What the command was given and inherited goes before either is cut.
	handed := childoutput.Handed(hideSecrets(ctx, s.secrets.secrets), cmd)
	out, errOut := childoutput.NewWriter(handed, stdout), childoutput.NewWriter(handed, stderr)
	cmd.Stdout = out
	cmd.Stderr = errOut
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The group id is the shell's pid (Setpgid with Pgid 0).
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = onReapWaitDelay

	if err := cmd.Start(); err != nil {
		// No process, so nothing ran and nothing failed: the count stays.
		return OnReapNotStarted, fmt.Sprintf("could not start: %v; a later reap runs it", err)
	}
	s.Ran = true
	err := cmd.Wait()
	out.Close()
	errOut.Close()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return OnReapSucceeded, ""
	case ctx.Err() != nil && cutBy != "":
		return onReapCutShort, fmt.Sprintf("cut short after %s, before its own timeout, because %s; not counted as a failure; a later reap runs it again", timeout, cutBy)
	case ctx.Err() != nil:
		return OnReapFailed, fmt.Sprintf("timed out after %s", timeout)
	case errors.Is(err, exec.ErrWaitDelay):
		// The shell exited 0 and something it started kept a pipe open.
		return OnReapSucceeded, ""
	case errors.As(err, &exitErr):
		reason := fmt.Sprintf("exited with status %d", exitErr.ExitCode())
		if line := LastLine(stderr.redactedString(redact)); line != "" {
			reason += ": " + line
		}
		return OnReapFailed, reason
	default:
		return OnReapFailed, fmt.Sprintf("failed: %v", err)
	}
}

// onReapEnv is the command's whole environment: commandPATH (from
// ConfiguredCommandPATH) as PATH, HOME from niwa's, the three values that name
// the removed session, and each declared name that is set in niwa's environment
// (commandEnv adds what the configuration gives). Nothing else from niwa's
// environment reaches it. PATH goes first, so a PATH the workspace lists is
// dropped as already seen.
func onReapEnv(declared []string, r RemovedSession, commandPATH string) []string {
	var env []string
	seen := map[string]bool{}
	add := func(name, value string) {
		if seen[name] || strings.ContainsRune(value, 0) {
			return
		}
		seen[name] = true
		env = append(env, name+"="+value)
	}
	add("PATH", commandPATH)
	if v, ok := os.LookupEnv("HOME"); ok {
		add("HOME", v)
	}
	add(config.ReapKeyEnv, r.ReapKey)
	add("NIWA_SESSION_ID", r.SessionID)
	add("NIWA_INSTANCE_PATH", r.InstancePath)
	for _, name := range declared {
		if v, ok := enginebase.LookupChildEnv(name); ok {
			add(name, v)
		}
	}
	return env
}

// settle runs the command for a removed session's mapping and settles the
// mapping: deleted when the run succeeds, kept as it is when the command
// never started or was cut short (it started, but niwa's clock stopped it
// before its own timeout), kept with its failure count raised when it started
// and failed, and dropped with a final warning once that count reaches
// OnReapFailureLimit.
//
// A mapping already at the limit, which an earlier settle gave up on but
// couldn't remove, gets no run: only its removal is tried again.
//
// A session that was registered in another instance since m was read isn't
// removed, so nothing is run for it and its mapping stays. Such a registration
// takes the lock of m's instance, so none comes in between while the caller has
// it.
func (s *OnReapStep) Settle(m workspace.SessionMapping) {
	if now, err := workspace.ReadSessionMapping(s.WorkspaceRoot, m.SessionID); err == nil &&
		m.InstancePath != "" && now.InstancePath != "" && filepath.Clean(now.InstancePath) != filepath.Clean(m.InstancePath) {
		return
	}
	if s.pastOnReapLimit(m) {
		s.giveUp(m)
		return
	}
	s.settleMapping(m, s.Run(RemovedSession{SessionID: m.SessionID, ReapKey: ReapKeyFor(m), InstancePath: m.InstancePath, Mapped: true, Failures: max(m.OnReapFailures, s.heldOnReapFailures(m))}))
}

// pastOnReapLimit reports whether m's failure count, the mapping's or the one
// held for it, has reached OnReapFailureLimit.
func (s *OnReapStep) pastOnReapLimit(m workspace.SessionMapping) bool {
	return max(m.OnReapFailures, s.heldOnReapFailures(m)) >= OnReapFailureLimit
}

// giveUp removes a mapping whose command failed OnReapFailureLimit times,
// with a final warning. When the removal fails too (the store that refused
// the count refuses the delete), the limit is held for the mapping, so later
// reaps run no command for it and only try the removal again.
func (s *OnReapStep) giveUp(m workspace.SessionMapping) {
	sessionID := m.SessionID
	if err := workspace.DeleteSessionMapping(s.WorkspaceRoot, sessionID); err != nil {
		s.Warn(sessionID, fmt.Sprintf("gave up after %d failed runs; its command ran each time and never succeeded; could not drop its session record, so later reaps only retry the removal", OnReapFailureLimit))
		fmt.Fprintf(s.Out, "niwa: warning: deleting session mapping %s: %s\n",
			ScrubOnReapText(sessionID, 80), ScrubOnReapText(err.Error(), 400))
		m.OnReapFailures = OnReapFailureLimit
		if err := s.holdOnReapFailures(m); err != nil {
			fmt.Fprintf(s.Out, "niwa: warning: holding the failed on-reap run count for session %s: %s\n",
				ScrubOnReapText(sessionID, 80), ScrubOnReapText(err.Error(), 400))
		}
		return
	}
	s.Warn(sessionID, fmt.Sprintf("gave up after %d failed runs; its command ran each time and never succeeded; dropped its session record", OnReapFailureLimit))
	s.dropHeldOnReapFailures(sessionID)
	s.removeLaunchNotes(sessionID)
}

// settleMapping settles a removed session's mapping once settle knows how
// its on-reap run went: deleted when it succeeded, left exactly as it is
// (count, held count and all) when the command never started or was cut short
// (it started, but niwa's clock, that is the step's budget, the pass's end or
// the stored records' share, stopped it before its own timeout), kept with its
// failure count raised when it started and failed, and dropped with a final
// warning once that count reaches OnReapFailureLimit.
//
// The count starts from the larger of the mapping's and the one held for
// this mapping, since a held count is one an earlier settle couldn't write
// back. A mapping write that fails holds the raised count; one that succeeds
// removes the held copy.
func (s *OnReapStep) settleMapping(m workspace.SessionMapping, outcome onReapOutcome) {
	switch outcome {
	case OnReapSucceeded:
		s.DeleteMapping(m.SessionID)
		return
	case OnReapNotStarted, onReapCutShort:
		// Nothing ran, or niwa's clock stopped it before its own timeout, so
		// nothing about the command failed: the warning line already promised
		// a later reap, and the record stays for it unchanged.
		return
	}
	if held := s.heldOnReapFailures(m); held > m.OnReapFailures {
		m.OnReapFailures = held
	}
	m.OnReapFailures++
	if m.OnReapFailures >= OnReapFailureLimit {
		s.giveUp(m)
		return
	}
	if err := workspace.WriteSessionMapping(s.WorkspaceRoot, m); err != nil {
		fmt.Fprintf(s.Out, "niwa: warning: recording the failed on-reap run for session %s: %s\n",
			ScrubOnReapText(m.SessionID, 80), ScrubOnReapText(err.Error(), 400))
		if err := s.holdOnReapFailures(m); err != nil {
			fmt.Fprintf(s.Out, "niwa: warning: holding the failed on-reap run count for session %s: %s\n",
				ScrubOnReapText(m.SessionID, 80), ScrubOnReapText(err.Error(), 400))
		}
		return
	}
	s.dropHeldOnReapFailures(m.SessionID)
}

func (s *OnReapStep) DeleteMapping(sessionID string) {
	if err := workspace.DeleteSessionMapping(s.WorkspaceRoot, sessionID); err != nil {
		fmt.Fprintf(s.Out, "niwa: warning: deleting session mapping %s: %s\n",
			ScrubOnReapText(sessionID, 80), ScrubOnReapText(err.Error(), 400))
		return
	}
	// The held count belongs to the mapping: it goes with it, so nothing is
	// left to read as an earlier count.
	s.dropHeldOnReapFailures(sessionID)
	s.removeLaunchNotes(sessionID)
}

// heldOnReapFailuresPath is the file that holds sessionID's failure count
// when its mapping can't be written: ~/.niwa/w-<key>/on-reap-failures/<id>.
// It returns the directory too. The id is validated before any path is
// built, and a home directory that can't be resolved yields no path.
func (s *OnReapStep) heldOnReapFailuresPath(sessionID string) (dir, path string, err error) {
	if !workspace.ValidSessionID(sessionID) {
		return "", "", fmt.Errorf("invalid session id %q", sessionID)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	dir = filepath.Join(hostdir.WorkspaceDir(home, s.WorkspaceRoot), onReapHeldCountDir)
	return dir, filepath.Join(dir, sessionID), nil
}

// heldOnReapFailures reads the failure count held for m. The file holds the
// count and the Created time of the mapping it was held for, and a count held
// for another mapping with the same session id (one a resume has since
// replaced, say) is not m's. No file, a count held for another mapping, or a
// file that doesn't hold a non-negative number and a time is zero.
func (s *OnReapStep) heldOnReapFailures(m workspace.SessionMapping) int {
	_, path, err := s.heldOnReapFailuresPath(m.SessionID)
	if err != nil {
		return 0
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 || fields[1] != heldOnReapCreated(m) {
		return 0
	}
	n, err := strconv.Atoi(fields[0])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// heldOnReapCreated is how a held count names the mapping it was held for:
// the mapping's Created time, in UTC to the nanosecond, as the mapping store
// keeps it.
func heldOnReapCreated(m workspace.SessionMapping) string {
	return m.Created.UTC().Format(time.RFC3339Nano)
}

// holdOnReapFailures writes m's failure count as the count held for it,
// with its Created time: into a 0700 directory the user owns, through a temp
// file renamed into place.
func (s *OnReapStep) holdOnReapFailures(m workspace.SessionMapping) error {
	dir, path, err := s.heldOnReapFailuresPath(m.SessionID)
	if err != nil {
		return err
	}
	keyDir := filepath.Dir(dir)
	if err := os.MkdirAll(filepath.Dir(keyDir), 0o700); err != nil {
		return err
	}
	if err := hostdir.EnsurePrivateDir(keyDir); err != nil {
		return err
	}
	if err := hostdir.EnsurePrivateDir(dir); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(m.OnReapFailures)+" "+heldOnReapCreated(m)+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// dropHeldOnReapFailures removes the count held for sessionID, once the
// mapping holds the count again or is gone. A file that isn't there is no
// error, and a removal that fails leaves a count the next settle reads as
// the floor, never as more failures than there were.
func (s *OnReapStep) dropHeldOnReapFailures(sessionID string) {
	_, path, err := s.heldOnReapFailuresPath(sessionID)
	if err != nil {
		return
	}
	_ = os.Remove(path)
}

// removeLaunchNotes removes the session's hold, its stop note, its running
// mode record and its state file with its lock file, the per-session files
// niwa keeps in the launch store, once the session's mapping is gone. Reap and
// destroy both end a session through deleteMapping, so both clear them here; a
// session that is gone can't lift its own hold, a stop note left behind would
// outlive the stop it describes, and a state file left behind would give a
// later resume of the same launch record a mode it didn't start with. A running
// mode left behind would count for such a resume until its gate hook records
// one; it is removed without the hook's lock, on purpose (RemoveRunningMode). A
// file that is already gone is no error.
func (s *OnReapStep) removeLaunchNotes(sessionID string) {
	if _, err := workspace.RemoveHold(s.WorkspaceRoot, sessionID); err != nil {
		fmt.Fprintf(s.Out, "niwa: warning: removing the hold of session %s: %s\n",
			ScrubOnReapText(sessionID, 80), ScrubOnReapText(err.Error(), 400))
	}
	if err := workspace.RemoveStopNote(s.WorkspaceRoot, sessionID); err != nil {
		fmt.Fprintf(s.Out, "niwa: warning: removing the stop note of session %s: %s\n",
			ScrubOnReapText(sessionID, 80), ScrubOnReapText(err.Error(), 400))
	}
	if err := workspace.RemoveRunningMode(s.WorkspaceRoot, sessionID); err != nil {
		fmt.Fprintf(s.Out, "niwa: warning: removing the running mode of session %s: %s\n",
			ScrubOnReapText(sessionID, 80), ScrubOnReapText(err.Error(), 400))
	}
	if err := workspace.RemoveSessionState(s.WorkspaceRoot, sessionID); err != nil {
		fmt.Fprintf(s.Out, "niwa: warning: removing the session state of session %s: %s\n",
			ScrubOnReapText(sessionID, 80), ScrubOnReapText(err.Error(), 400))
	}
}

// SanitizeOnReapText makes text safe for one terminal line: invalid UTF-8 and
// control characters become spaces, runs of spaces collapse, and the result
// is cut to at most max bytes, with "..." marking a cut.
func SanitizeOnReapText(text string, max int) string {
	return removal.CutText(removal.StripControls(text), max)
}

// ScrubOnReapText is what an on-reap warning prints of a unit-sourced
// string: removal.ScrubEvidence first, then SanitizeOnReapText's byte bound.
func ScrubOnReapText(text string, max int) string {
	return SanitizeOnReapText(removal.ScrubEvidence(text, max), max)
}

// LastLine returns the last non-blank line of s.
func LastLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// TailBuffer keeps the last max bytes written to it. It is written from the
// copying goroutine exec starts, so it locks.
type TailBuffer struct {
	mu  sync.Mutex
	Max int
	buf []byte
	// cut is set once the front of what was written has been dropped.
	cut bool
}

func (t *TailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.Max; over > 0 {
		t.buf = t.buf[over:]
		t.cut = true
	}
	return len(p), nil
}

// redactedString is String for a command that received workspace secrets:
// redact runs over whole lines only. When the front was dropped, the first
// line held may be the back half of a value redact can no longer recognise,
// so that line is left out, and with no line break held, everything is.
func (t *TailBuffer) redactedString(redact func(string) string) string {
	s := t.String()
	if redact == nil {
		return s
	}
	t.mu.Lock()
	cut := t.cut
	t.mu.Unlock()
	if cut {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			return ""
		}
		s = s[i+1:]
	}
	return redact(s)
}

func (t *TailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
