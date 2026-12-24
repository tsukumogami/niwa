package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removal"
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
// timeout or a skip prints one warning line and keeps the session's mapping,
// so the next reap that finds the session gone runs the command again. Only a
// run that started and failed counts toward onReapFailureLimit: a skip (no
// time left, a key that isn't a plain identifier, a configuration that can't
// be read, a shell that couldn't be started) leaves the count as it was, so a
// mapping dropped at the limit is always one whose command ran and failed
// that many times. After onReapFailureLimit such runs the mapping is dropped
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

	// onReapFailureLimit is the failed run that drops a mapping: it is kept
	// through the first nine and dropped, with a final warning, on the tenth.
	onReapFailureLimit = 10

	// onReapWaitDelay bounds how long a run waits, once its shell has exited
	// or been killed, for the pipes a leftover grandchild may hold open. It is
	// what keeps a run within its timeout plus one second.
	onReapWaitDelay = 500 * time.Millisecond

	// maxOnReapReasonBytes bounds the reason a warning line prints.
	maxOnReapReasonBytes = 200

	// maxOnReapStderrBytes bounds how much of a run's stderr is kept to quote
	// in its warning.
	maxOnReapStderrBytes = 4096
)

// onReapStepBudget is the wall time all of one step's runs may take together.
// A run the budget can't start is skipped. A variable so a test can shorten it.
var onReapStepBudget = 30 * time.Second

// onReapShell is the shell the command runs under, by absolute path so the
// PATH niwa runs with can't substitute another one.
var onReapShell = "/bin/sh"

// workspaceConfigPath is the workspace configuration niwa reads at dispatch
// and at reap.
func workspaceConfigPath(workspaceRoot string) string {
	return filepath.Join(workspaceRoot, workspace.StateDir, workspace.WorkspaceConfigFile)
}

// loadWorkspaceConfig loads the workspace configuration under workspaceRoot.
// A missing file returns an error that satisfies errors.Is(err,
// fs.ErrNotExist), which a caller may read as "nothing declared". One that
// doesn't parse is reported by line only: callers print and record the error.
func loadWorkspaceConfig(workspaceRoot string) (*config.WorkspaceConfig, error) {
	res, err := config.Load(workspaceConfigPath(workspaceRoot))
	if err != nil {
		return nil, config.ParseProblem(workspace.WorkspaceConfigFile, err)
	}
	return res.Config, nil
}

// reapKeyFor recomputes a session's reap key from its mapping: the reap key a
// niwa watch review's mapping carries, else the dispatch id when the mapping
// has one, else the session id. It is the value the session was given at
// launch or by its SessionStart hook.
func reapKeyFor(m workspace.SessionMapping) string {
	if m.ReapKey != "" {
		return m.ReapKey
	}
	if m.DispatchID != "" {
		return m.DispatchID
	}
	return m.SessionID
}

// removedSession is what the on-reap command is told about one session.
// Mapped and Failures never reach the command: Mapped says the run settles a
// session record, which a failed run keeps for a later reap, and Failures is
// the failed runs that record already counts. The warning for a failed run
// reads both to say whether a later reap runs it again.
type removedSession struct {
	SessionID    string
	ReapKey      string
	InstancePath string
	Mapped       bool
	Failures     int
}

// onReapFailedNext is what a failed run's warning adds: the session is
// already removed and only the command is left, so it says what finishes
// that and how the caller sees it is done. prior is the failed runs counted
// before this one; the run that reaches onReapFailureLimit is the last, and
// settle's own warning says the record was dropped.
func onReapFailedNext(prior int) string {
	if prior+1 >= onReapFailureLimit {
		return fmt.Sprintf("; the session itself is removed; this was run %d of %d, the last, so no later reap runs it again", onReapFailureLimit, onReapFailureLimit)
	}
	return fmt.Sprintf("; the session itself is removed and only this command is left: a later niwa reap runs it again (failed run %d of %d), and niwa sessions lists the session until a run succeeds", prior+1, onReapFailureLimit)
}

// onReapStep is one niwa step's on-reap runs. It loads [session.on_reap] once,
// on the first run that needs it, and holds the step's budget.
type onReapStep struct {
	workspaceRoot string
	// out takes the command's standard output and every warning line.
	out io.Writer

	loaded bool
	cfg    config.SessionOnReapConfig
	cfgErr error
	// wsCfg is the whole workspace config, which the secrets list resolves
	// against.
	wsCfg *config.WorkspaceConfig
	// secrets holds the listed secrets once the first run resolved them.
	secrets stepSecrets

	started time.Time
	// ran is whether any run got as far as starting its command.
	ran bool
	// deadline, when set, is the end of the pass the step runs within; no
	// run gets time past it, whatever is left of the step's own budget.
	deadline time.Time
	// deadlineReason is what a run skipped at deadline says ran out; empty
	// reads as the pass's time.
	deadlineReason string

	// lastWarning is the scrubbed reason of the last warning a run printed,
	// for a caller that reports a run's outcome in its own result.
	lastWarning string
}

func newOnReapStep(workspaceRoot string, out io.Writer) *onReapStep {
	return &onReapStep{workspaceRoot: workspaceRoot, out: out}
}

// load reads [session.on_reap] once. A workspace with no configuration file
// at all declares no command. A file that exists and can't be read or parsed
// is an error, and every run in the step fails on it.
func (s *onReapStep) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	cfg, err := loadWorkspaceConfig(s.workspaceRoot)
	switch {
	case err == nil:
		s.cfg = cfg.Session.OnReap
		s.wsCfg = cfg
	case errors.Is(err, fs.ErrNotExist):
		// No configuration, so no command.
	default:
		s.cfgErr = err
	}
}

// declared reports whether the workspace declares an on-reap command. A
// configuration that can't be read reports true: a run would fail on it with
// a warning rather than succeed with nothing to do.
func (s *onReapStep) declared() bool {
	s.load()
	return s.cfgErr != nil || strings.TrimSpace(s.cfg.Command) != ""
}

// warn prints the one warning line a run that didn't succeed gets. The
// session id comes from a mapping and the reason can carry the command's
// stderr or a configuration error, so both pass scrubOnReapText.
func (s *onReapStep) warn(sessionID, reason string) {
	s.warnNext(sessionID, reason, "")
}

// warnNext is warn with next, niwa's own text on what happens now, after the
// scrubbed reason. next is never cut by the reason's bound, so a long stderr
// line can't hide what finishes the removal.
func (s *onReapStep) warnNext(sessionID, reason, next string) {
	if redact := secretsRedactor(s.secrets.secrets); redact != nil {
		reason = redact(reason)
	}
	s.lastWarning = scrubOnReapText(reason, maxOnReapReasonBytes)
	fmt.Fprintf(s.out, "niwa: warning: on-reap for session %s: %s%s\n",
		scrubOnReapText(sessionID, 80), scrubOnReapText(reason, maxOnReapReasonBytes), next)
}

// onReapOutcome is how one on-reap run went, as settle needs to know it.
type onReapOutcome int

const (
	// onReapSucceeded: the command ran and exited 0, or the workspace
	// declares no command.
	onReapSucceeded onReapOutcome = iota
	// onReapFailed: the command started and didn't succeed: a non-zero exit,
	// or a kill at the end of its own full configured timeout. Only this
	// outcome counts toward onReapFailureLimit.
	onReapFailed
	// onReapNotStarted: the command never started, so nothing about it
	// failed: no time was left, a value it would be given isn't a plain
	// identifier, the configuration couldn't be read, or the shell couldn't
	// be started. The failure count stays as it was.
	onReapNotStarted
	// onReapCutShort: the command started, but the time it was given was
	// less than its configured timeout (the step's budget or the pass's
	// deadline was nearer), and it was killed when that shorter time ran
	// out. niwa's clock stopped it, not its own timeout, so it says nothing
	// about the command and the failure count stays as it was.
	onReapCutShort
)

// run runs the command for one removed session and reports how it went. A
// workspace that declares no command succeeds without running anything.
// Anything else that keeps the command from succeeding has printed its
// warning line by the time this returns.
func (s *onReapStep) run(r removedSession) onReapOutcome {
	s.load()
	if s.cfgErr != nil {
		// The path comes last, and once: a long one is cut, and the cause isn't.
		cause := s.cfgErr
		var perr *fs.PathError
		if errors.As(cause, &perr) {
			cause = perr.Err
		}
		s.warn(r.SessionID, fmt.Sprintf("could not read [session.on_reap]: %v (%s)", cause, workspaceConfigPath(s.workspaceRoot)))
		return onReapNotStarted
	}
	command := strings.TrimSpace(s.cfg.Command)
	if command == "" {
		return onReapSucceeded
	}
	// Both values reach the command's environment, and a command is free to
	// put them on a command line of its own, so each is checked here, at
	// reap, whatever was checked when it was written.
	if !validReapKey(r.ReapKey) {
		s.warn(r.SessionID, "its reap key is not a plain identifier, so the command was not run")
		return onReapNotStarted
	}
	if !validReapKey(r.SessionID) {
		s.warn(r.SessionID, "its session id is not a plain identifier, so the command was not run")
		return onReapNotStarted
	}

	if s.started.IsZero() {
		s.started = time.Now()
	}
	if len(s.cfg.Secrets) > 0 && !s.secrets.done {
		// Resolving happens once per step and comes out of the step's budget
		// and the pass's time, never out of the command's own timeout.
		left := onReapStepBudget - time.Since(s.started)
		if !s.deadline.IsZero() {
			left = min(left, time.Until(s.deadline))
		}
		s.secrets.get(s.workspaceRoot, s.wsCfg, s.cfg.Secrets, left, "on-reap", func(line string) {
			fmt.Fprintln(s.out, line)
		})
	}
	remaining := onReapStepBudget - time.Since(s.started)
	if remaining <= 0 {
		s.warn(r.SessionID, fmt.Sprintf("skipped: this step's %s on-reap budget is spent; a later reap runs it", onReapStepBudget))
		return onReapNotStarted
	}
	// limiter names what bounds remaining, for the warning of a run that
	// limit cuts short.
	limiter := fmt.Sprintf("this step's %s on-reap budget ran out", onReapStepBudget)
	if !s.deadline.IsZero() {
		what := s.deadlineReason
		if what == "" {
			what = "the pass's time ran out"
		}
		left := time.Until(s.deadline)
		if left <= 0 {
			s.warn(r.SessionID, "skipped: "+what+"; a later reap runs it")
			return onReapNotStarted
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
	case outcome == onReapFailed && r.Mapped:
		s.warnNext(r.SessionID, reason, onReapFailedNext(r.Failures))
	case outcome != onReapSucceeded:
		s.warn(r.SessionID, reason)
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
// at a shortened timeout is onReapCutShort, not onReapFailed.
func (s *onReapStep) exec(command string, timeout time.Duration, cutBy string, r removedSession) (onReapOutcome, string) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	stdout := newScrubLineWriter(s.out, 400)
	stdout.prefix = fmt.Sprintf("niwa: on-reap for session %s: ", scrubOnReapText(r.SessionID, 80))
	redact := secretsRedactor(s.secrets.secrets)
	stdout.redact = redact
	defer stdout.Flush()
	stderr := &tailBuffer{max: maxOnReapStderrBytes}
	cmd := exec.CommandContext(ctx, onReapShell, "-c", command)
	cmd.Dir = s.workspaceRoot
	cmd.Env = withSecrets(onReapEnv(s.cfg.Env, r, configuredCommandPATH(s.workspaceRoot)), s.secrets.secrets, s.cfg.Secrets)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The group id is the shell's pid (Setpgid with Pgid 0).
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = onReapWaitDelay

	if err := cmd.Start(); err != nil {
		// No process, so nothing ran and nothing failed: the count stays.
		return onReapNotStarted, fmt.Sprintf("could not start: %v; a later reap runs it", err)
	}
	s.ran = true
	err := cmd.Wait()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return onReapSucceeded, ""
	case ctx.Err() != nil && cutBy != "":
		return onReapCutShort, fmt.Sprintf("cut short after %s, before its own timeout, because %s; not counted as a failure; a later reap runs it again", timeout, cutBy)
	case ctx.Err() != nil:
		return onReapFailed, fmt.Sprintf("timed out after %s", timeout)
	case errors.Is(err, exec.ErrWaitDelay):
		// The shell exited 0 and something it started kept a pipe open.
		return onReapSucceeded, ""
	case errors.As(err, &exitErr):
		reason := fmt.Sprintf("exited with status %d", exitErr.ExitCode())
		if line := lastLine(stderr.redactedString(redact)); line != "" {
			reason += ": " + line
		}
		return onReapFailed, reason
	default:
		return onReapFailed, fmt.Sprintf("failed: %v", err)
	}
}

// onReapEnv is the command's whole environment: commandPATH (from
// configuredCommandPATH) as PATH, HOME from niwa's, the three values that name
// the removed session, and each name the workspace lists that is set in
// niwa's environment. Nothing else from niwa's environment reaches it. PATH
// goes first, so a PATH the workspace lists is dropped as already seen.
func onReapEnv(declared []string, r removedSession, commandPATH string) []string {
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
		if v, ok := os.LookupEnv(name); ok {
			add(name, v)
		}
	}
	return env
}

// settle runs the command for a removed session's mapping and settles the
// mapping: deleted when the run succeeds, kept as it is when the command
// never started, kept with its failure count raised when it started and
// failed, and dropped with a final warning once that count reaches
// onReapFailureLimit.
//
// A mapping already at the limit, which an earlier settle gave up on but
// couldn't remove, gets no run: only its removal is tried again.
func (s *onReapStep) settle(m workspace.SessionMapping) {
	if s.pastOnReapLimit(m) {
		s.giveUp(m)
		return
	}
	s.settleMapping(m, s.run(removedSession{SessionID: m.SessionID, ReapKey: reapKeyFor(m), InstancePath: m.InstancePath, Mapped: true, Failures: max(m.OnReapFailures, s.heldOnReapFailures(m))}))
}

// pastOnReapLimit reports whether m's failure count, the mapping's or the one
// held for it, has reached onReapFailureLimit.
func (s *onReapStep) pastOnReapLimit(m workspace.SessionMapping) bool {
	return max(m.OnReapFailures, s.heldOnReapFailures(m)) >= onReapFailureLimit
}

// giveUp removes a mapping whose command failed onReapFailureLimit times,
// with a final warning. When the removal fails too (the store that refused
// the count refuses the delete), the limit is held for the mapping, so later
// reaps run no command for it and only try the removal again.
func (s *onReapStep) giveUp(m workspace.SessionMapping) {
	sessionID := m.SessionID
	if err := workspace.DeleteSessionMapping(s.workspaceRoot, sessionID); err != nil {
		s.warn(sessionID, fmt.Sprintf("gave up after %d failed runs; its command ran each time and never succeeded; could not drop its session record, so later reaps only retry the removal", onReapFailureLimit))
		fmt.Fprintf(s.out, "niwa: warning: deleting session mapping %s: %s\n",
			scrubOnReapText(sessionID, 80), scrubOnReapText(err.Error(), 400))
		m.OnReapFailures = onReapFailureLimit
		if err := s.holdOnReapFailures(m); err != nil {
			fmt.Fprintf(s.out, "niwa: warning: holding the failed on-reap run count for session %s: %s\n",
				scrubOnReapText(sessionID, 80), scrubOnReapText(err.Error(), 400))
		}
		return
	}
	s.warn(sessionID, fmt.Sprintf("gave up after %d failed runs; its command ran each time and never succeeded; dropped its session record", onReapFailureLimit))
	s.dropHeldOnReapFailures(sessionID)
	s.removeLaunchNotes(sessionID)
}

// settleMapping settles a removed session's mapping once settle knows how
// its on-reap run went: deleted when it succeeded, left exactly as it is
// (count, held count and all) when the command never started, kept with its
// failure count raised when it started and failed, and dropped with a final
// warning once that count reaches onReapFailureLimit.
//
// The count starts from the larger of the mapping's and the one held for
// this mapping, since a held count is one an earlier settle couldn't write
// back. A mapping write that fails holds the raised count; one that succeeds
// removes the held copy.
func (s *onReapStep) settleMapping(m workspace.SessionMapping, outcome onReapOutcome) {
	switch outcome {
	case onReapSucceeded:
		s.deleteMapping(m.SessionID)
		return
	case onReapNotStarted, onReapCutShort:
		// Nothing ran, or niwa's clock stopped it before its own timeout, so
		// nothing about the command failed: the warning line already promised
		// a later reap, and the record stays for it unchanged.
		return
	}
	if held := s.heldOnReapFailures(m); held > m.OnReapFailures {
		m.OnReapFailures = held
	}
	m.OnReapFailures++
	if m.OnReapFailures >= onReapFailureLimit {
		s.giveUp(m)
		return
	}
	if err := workspace.WriteSessionMapping(s.workspaceRoot, m); err != nil {
		fmt.Fprintf(s.out, "niwa: warning: recording the failed on-reap run for session %s: %s\n",
			scrubOnReapText(m.SessionID, 80), scrubOnReapText(err.Error(), 400))
		if err := s.holdOnReapFailures(m); err != nil {
			fmt.Fprintf(s.out, "niwa: warning: holding the failed on-reap run count for session %s: %s\n",
				scrubOnReapText(m.SessionID, 80), scrubOnReapText(err.Error(), 400))
		}
		return
	}
	s.dropHeldOnReapFailures(m.SessionID)
}

func (s *onReapStep) deleteMapping(sessionID string) {
	if err := workspace.DeleteSessionMapping(s.workspaceRoot, sessionID); err != nil {
		fmt.Fprintf(s.out, "niwa: warning: deleting session mapping %s: %s\n",
			scrubOnReapText(sessionID, 80), scrubOnReapText(err.Error(), 400))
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
func (s *onReapStep) heldOnReapFailuresPath(sessionID string) (dir, path string, err error) {
	if !workspace.ValidSessionID(sessionID) {
		return "", "", fmt.Errorf("invalid session id %q", sessionID)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	dir = filepath.Join(hostdir.WorkspaceDir(home, s.workspaceRoot), onReapHeldCountDir)
	return dir, filepath.Join(dir, sessionID), nil
}

// heldOnReapFailures reads the failure count held for m. The file holds the
// count and the Created time of the mapping it was held for, and a count held
// for another mapping with the same session id (one a resume has since
// replaced, say) is not m's. No file, a count held for another mapping, or a
// file that doesn't hold a non-negative number and a time is zero.
func (s *onReapStep) heldOnReapFailures(m workspace.SessionMapping) int {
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
func (s *onReapStep) holdOnReapFailures(m workspace.SessionMapping) error {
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
func (s *onReapStep) dropHeldOnReapFailures(sessionID string) {
	_, path, err := s.heldOnReapFailuresPath(sessionID)
	if err != nil {
		return
	}
	_ = os.Remove(path)
}

// removeLaunchNotes removes the session's hold, its stop note and its state
// file with its lock file, the per-session files niwa keeps in the launch
// store, once the session's mapping is gone. Reap and destroy both end a
// session through deleteMapping, so both clear them here; a session that is
// gone can't lift its own hold, a stop note left behind would outlive the stop
// it describes, and a state file left behind would give a later resume of the
// same launch record a mode it didn't start with. A file that is already gone
// is no error.
func (s *onReapStep) removeLaunchNotes(sessionID string) {
	if _, err := workspace.RemoveHold(s.workspaceRoot, sessionID); err != nil {
		fmt.Fprintf(s.out, "niwa: warning: removing the hold of session %s: %s\n",
			scrubOnReapText(sessionID, 80), scrubOnReapText(err.Error(), 400))
	}
	if err := workspace.RemoveStopNote(s.workspaceRoot, sessionID); err != nil {
		fmt.Fprintf(s.out, "niwa: warning: removing the stop note of session %s: %s\n",
			scrubOnReapText(sessionID, 80), scrubOnReapText(err.Error(), 400))
	}
	if err := workspace.RemoveSessionState(s.workspaceRoot, sessionID); err != nil {
		fmt.Fprintf(s.out, "niwa: warning: removing the session state of session %s: %s\n",
			scrubOnReapText(sessionID, 80), scrubOnReapText(err.Error(), 400))
	}
}

// sanitizeOnReapText makes text safe for one terminal line: invalid UTF-8 and
// control characters become spaces, runs of spaces collapse, and the result
// is cut to at most max bytes, with "..." marking a cut.
func sanitizeOnReapText(text string, max int) string {
	return removal.CutText(removal.StripControls(text), max)
}

// scrubOnReapText is what an on-reap warning prints of a unit-sourced
// string: removal.ScrubEvidence first, then sanitizeOnReapText's byte bound.
func scrubOnReapText(text string, max int) string {
	return sanitizeOnReapText(removal.ScrubEvidence(text, max), max)
}

// lastLine returns the last non-blank line of s.
func lastLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// tailBuffer keeps the last max bytes written to it. It is written from the
// copying goroutine exec starts, so it locks.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
	// cut is set once the front of what was written has been dropped.
	cut bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = t.buf[over:]
		t.cut = true
	}
	return len(p), nil
}

// redactedString is String for a command that received workspace secrets:
// redact runs over whole lines only. When the front was dropped, the first
// line held may be the back half of a value redact can no longer recognise,
// so that line is left out, and with no line break held, everything is.
func (t *tailBuffer) redactedString(redact func(string) string) string {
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

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
