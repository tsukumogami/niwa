package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The removal gate: [session.before_remove] in the workspace configuration,
// run immediately before niwa removes a path a session may still need.
//
// It is how something outside niwa -- a workflow engine that knows which runs
// are bound under a directory -- keeps that directory on disk, without niwa
// learning anything about the engine. niwa hands the command the path and the
// sessions it maps there and reads one thing back: the exit status. Exit 0
// lets the removal go ahead. Any other exit, a run past its timeout, a command
// that can't start, or a configuration that can't be read keeps the path for
// this removal, and niwa prints one line naming the instance and why. The
// mapping is left exactly as it was, so the next removal pass asks again.
//
// Every failure keeps the path on purpose. A gate that removed when it couldn't
// get an answer would delete exactly the directories it exists to keep; a gate
// that keeps on failure can at worst keep directories until it is fixed, and
// says so on every pass.
//
// The command's output never reaches niwa's own streams. Both are captured,
// bounded, and only the last non-empty line is printed, sanitized and quoted,
// so a command can't put terminal escapes or text that reads like niwa's own
// words into niwa's output.

// Step names, which the command reads as NIWA_REMOVE_STEP. One per removal
// pass that asks the gate.
const (
	removeStepReap             = "reap"
	removeStepReapBackstop     = "reap-backstop"
	removeStepDestroy          = "destroy"
	removeStepDestroyWorkspace = "destroy-workspace"
	removeStepWatchDiscard     = "watch-discard"
	removeStepWorktreeSweep    = "worktree-sweep"
	// removeStepRetire is a person's retire of one unit, through
	// reapOneUnit.
	removeStepRetire = "retire"
	// removeStepTrim is the pass's trim of one idle build tree in a unit
	// it keeps; the path is the build tree's.
	removeStepTrim = "trim"
)

const (
	// maxRemovalGateReasonBytes bounds the reason a spare line quotes.
	maxRemovalGateReasonBytes = 200
	// maxRemovalGateOutputBytes bounds how much of a run's output is kept to
	// find the reason in.
	maxRemovalGateOutputBytes = 4096
)

// defaultRemovalGateBudget is the wall time one pass's runs may take, counted
// from the start of the pass's first run. A run that would start after it is
// spent keeps its path without running. A variable so a test can shorten it;
// each gate copies it when it is built.
var defaultRemovalGateBudget = 30 * time.Second

// removalGateNow is the clock a gate's budget is counted on. A variable so a
// test can spend the budget without the host's load deciding how fast. A run's
// own timeout and the pass's deadline stay on the real clock.
var removalGateNow = time.Now

// removalGate is one removal pass's pre-removal runs. It loads
// [session.before_remove] once, on the first question that needs it, and holds
// the pass's budget. Each pass builds its own, so each has its own budget and
// its own step name.
type removalGate struct {
	workspaceRoot string
	step          string
	budget        time.Duration
	// out takes every spare line ask prints. The command's own output never
	// goes here.
	out io.Writer

	loaded bool
	cfg    config.SessionBeforeRemoveConfig
	cfgErr error
	// wsCfg is the whole workspace config, which the secrets list resolves
	// against.
	wsCfg *config.WorkspaceConfig
	// secrets holds the listed secrets once the first ask resolved them.
	secrets stepSecrets

	// lastCouldNotCheck says the last refusal check or exec gave was the gate
	// failing to answer (time, setting or start) rather than the command
	// refusing.
	lastCouldNotCheck bool

	started time.Time
	// deadline, when set, is the end of the pass the gate asks within; no
	// run gets time past it, whatever is left of the gate's own budget.
	deadline time.Time
}

func newRemovalGate(workspaceRoot, step string, out io.Writer) *removalGate {
	return &removalGate{workspaceRoot: workspaceRoot, step: step, budget: defaultRemovalGateBudget, out: out}
}

// load reads [session.before_remove] once. A workspace with no configuration
// file declares no command. A file that exists and can't be read or parsed is
// an error, and every ask in the pass keeps its path on it.
func (g *removalGate) load() {
	if g.loaded {
		return
	}
	g.loaded = true
	cfg, err := loadWorkspaceConfig(g.workspaceRoot)
	switch {
	case err == nil:
		g.cfg = cfg.Session.BeforeRemove
		g.wsCfg = cfg
	case errors.Is(err, fs.ErrNotExist):
		// No configuration, so no command.
	default:
		g.cfgErr = err
	}
}

// active reports whether asking can do anything but allow: a command is
// declared, or the declaration couldn't be read. A caller uses it to skip
// work it only does for the gate.
func (g *removalGate) active() bool {
	g.load()
	return g.cfgErr != nil || strings.TrimSpace(g.cfg.Command) != ""
}

// check runs the command for one path and returns whether the removal may go
// ahead and, when it may not, why, in the words the spare line uses after the
// instance name. It prints nothing, for a caller that reports reasons its own
// way (destroy lists every reason an instance is kept before it refuses). With
// no command declared it allows without starting anything.
func (g *removalGate) check(path string, sessionIDs []string) (allowed bool, reason string) {
	return g.checkEnded(path, sessionIDs, false)
}

// checkEnded is check with the sessions-ended bit the command is told as
// NIWA_REMOVE_SESSIONS_ENDED. Reap, retire, cleanup and destroy pass it, each
// from its own reading for this removal (sessionsEnded, readSessionsEnded);
// every other step goes through check, which passes false.
func (g *removalGate) checkEnded(path string, sessionIDs []string, ended bool) (allowed bool, reason string) {
	g.lastCouldNotCheck = false
	if !g.active() {
		return true, ""
	}
	if g.cfgErr != nil {
		g.lastCouldNotCheck = true
		return false, fmt.Sprintf("could not read [session.before_remove] from %s: %s",
			scrubGateText(workspaceConfigPath(g.workspaceRoot), 400), scrubGateText(g.cfgErr.Error(), 400))
	}

	// Before the time checks: a secret found missing earlier in the pass is
	// still the reason for a later path, not the time that has since run out.
	if reason := g.missingSecrets(); reason != "" {
		return false, reason
	}

	if g.started.IsZero() {
		g.started = removalGateNow()
	}
	remaining := g.budget - removalGateNow().Sub(g.started)
	if remaining <= 0 {
		g.lastCouldNotCheck = true
		return false, fmt.Sprintf("this step's %s before_remove time ran out before it could ask", g.budget)
	}
	if !g.deadline.IsZero() {
		left := time.Until(g.deadline)
		if left <= 0 {
			g.lastCouldNotCheck = true
			return false, "the pass's time ran out before before_remove could ask"
		}
		if left < remaining {
			remaining = left
		}
	}
	if len(g.cfg.Secrets) > 0 && !g.secrets.done {
		// Resolving happens once per pass and comes out of the gate's budget,
		// never out of the command's own timeout.
		g.secrets.required = true
		g.secrets.get(g.workspaceRoot, g.wsCfg, g.cfg.Secrets, remaining, "before_remove", func(line string) {
			fmt.Fprintln(g.out, line)
		})
		if reason := g.missingSecrets(); reason != "" {
			return false, reason
		}
		remaining = g.budget - removalGateNow().Sub(g.started)
		if !g.deadline.IsZero() {
			remaining = min(remaining, time.Until(g.deadline))
		}
		if remaining <= 0 {
			g.lastCouldNotCheck = true
			return false, "this step's before_remove time ran out while its secrets were resolved"
		}
	}
	timeout := g.cfg.TimeoutDuration()
	if timeout > remaining {
		timeout = remaining
	}
	return g.exec(strings.TrimSpace(g.cfg.Command), timeout, path, sessionIDs, ended)
}

// missingSecrets is why the command can't be asked once its secrets were
// resolved and some have no value, or empty. A command that lists a secret
// can't answer without it: started anyway, it would fail and its failure would
// read as a refusal. So it isn't started, and the gate couldn't check.
func (g *removalGate) missingSecrets() string {
	reason := g.secrets.missingReason("[session.before_remove]")
	if reason != "" {
		g.lastCouldNotCheck = true
	}
	return reason
}

// ask is check for a caller that only needs the answer: when the path is
// kept it prints the one spare line naming the instance and why. The name
// passes scrubGateText here; the reason is niwa's own words with every part
// that came from the command or the configuration scrubbed where check built
// it, since scrubbing the whole reason again would reach into the quoted
// line.
func (g *removalGate) ask(path string, sessionIDs []string) bool {
	return g.askEnded(path, sessionIDs, false)
}

// askEnded is ask with the sessions-ended bit, as checkEnded.
func (g *removalGate) askEnded(path string, sessionIDs []string, ended bool) bool {
	allowed, reason := g.checkEnded(path, sessionIDs, ended)
	if !allowed {
		fmt.Fprintf(g.out, "niwa: kept %s: %s\n", scrubGateText(filepath.Base(path), 80), reason)
	}
	return allowed
}

// exec runs command once through runConfiguredCommand. It returns true when
// the command exited 0, and otherwise false with the reason the spare line
// prints. Stdin is /dev/null, and stdout and stderr share one bounded tail.
func (g *removalGate) exec(command string, timeout time.Duration, path string, sessionIDs []string, ended bool) (bool, string) {
	output := &tailBuffer{max: maxRemovalGateOutputBytes}
	redact := secretsRedactor(g.secrets.secrets)
	run := runConfiguredCommand(configuredCommand{
		Dir:     g.workspaceRoot,
		Command: command,
		Env:     withSecrets(removalGateEnv(g.cfg.Env, path, g.step, sessionIDs, ended, configuredCommandPATH(g.workspaceRoot)), g.secrets.secrets, g.cfg.Secrets),
		Timeout: timeout,
		Stdout:  output,
		Stderr:  output,
	})
	err := run.Err
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return true, ""
	case run.TimedOut:
		g.lastCouldNotCheck = true
		return false, fmt.Sprintf("before_remove timed out after %s", timeout)
	case exitedZeroHoldingPipe(err):
		// The shell exited 0 and something it started kept a pipe open. The
		// answer is the exit status, and it was 0: the command finished
		// deciding before the wait gave up on the pipe, so this is an allow,
		// not a failure to answer. Keeping here would let a command that
		// leaves a background helper behind keep every path forever.
		return true, ""
	case errors.As(err, &exitErr):
		if exitErr.ExitCode() < 0 {
			// A signal ended the command (a crash, or a kill from outside):
			// it never answered, so nothing was found.
			g.lastCouldNotCheck = true
			if line := lastLine(output.redactedString(redact)); line != "" {
				return false, "before_remove was ended by a signal: " + strconv.Quote(scrubGateText(line, maxRemovalGateReasonBytes))
			}
			return false, "before_remove was ended by a signal before it answered"
		}
		if code := exitErr.ExitCode(); code == 126 || code == 127 {
			// The shell couldn't run the command (not executable, or not
			// found): it never answered, so nothing was found.
			g.lastCouldNotCheck = true
			return false, fmt.Sprintf("before_remove could not run: the shell exited with status %d", code)
		}
		if line := lastLine(output.redactedString(redact)); line != "" {
			return false, "reason from before_remove: " + strconv.Quote(scrubGateText(line, maxRemovalGateReasonBytes))
		}
		return false, fmt.Sprintf("before_remove exited with status %d", exitErr.ExitCode())
	default:
		g.lastCouldNotCheck = true
		msg := err.Error()
		if redact != nil {
			msg = redact(msg)
		}
		return false, "before_remove could not start: " + scrubGateText(msg, maxRemovalGateReasonBytes)
	}
}

// removalGateEnv is the command's whole environment: commandPATH (from
// configuredCommandPATH) as PATH, HOME from niwa's, the three values that say
// what is about to be removed and by which step, and each name the workspace
// lists that is set in niwa's environment. Nothing else from niwa's
// environment reaches it. PATH goes first, so a PATH the workspace lists is
// dropped as already seen. NIWA_SESSION_IDS carries only ids that are
// well-formed session ids, space-separated, and is empty when niwa maps no
// session to the path. NIWA_REMOVE_SESSIONS_ENDED is "1" when ended
// and empty otherwise; it is added before the declared names, so a value of
// the same name in niwa's own environment never reaches the command.
func removalGateEnv(declared []string, path, step string, sessionIDs []string, ended bool, commandPATH string) []string {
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
	var ids []string
	for _, id := range sessionIDs {
		if workspace.ValidSessionID(id) {
			ids = append(ids, id)
		}
	}
	add("NIWA_REMOVE_PATH", path)
	add("NIWA_REMOVE_STEP", step)
	add("NIWA_SESSION_IDS", strings.Join(ids, " "))
	endedValue := ""
	if ended {
		endedValue = "1"
	}
	add(config.BeforeRemoveSessionsEndedEnv, endedValue)
	for _, name := range declared {
		if v, ok := os.LookupEnv(name); ok {
			add(name, v)
		}
	}
	return env
}

// sanitizeRemovalGateText is sanitizeOnReapText with Unicode's bidirectional
// controls also turned into spaces. unicode.IsControl covers the C0 and C1
// ranges but not these, and an override would let a command's text print in
// an order other than the one it was written in. The control removal is the
// one removal.ScrubEvidence uses, so the two can't drift.
func sanitizeRemovalGateText(text string, max int) string {
	return removal.CutText(removal.StripControls(removal.StripBidi(text)), max)
}

// scrubGateText is what the gate prints of a unit-sourced string: whole
// escape sequences and credentials removed by removal.ScrubEvidence, then
// sanitizeRemovalGateText's byte bound, so a line stays within max bytes as
// well as max characters.
func scrubGateText(text string, max int) string {
	return sanitizeRemovalGateText(removal.ScrubEvidence(text, max), max)
}

// sessionIDsByInstance groups the workspace's mapped session ids by instance
// path, for the NIWA_SESSION_IDS a removal hands the gate.
func sessionIDsByInstance(workspaceRoot string) map[string][]string {
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return nil
	}
	byPath := make(map[string][]string, len(mappings))
	for _, m := range mappings {
		if m.InstancePath != "" {
			byPath[m.InstancePath] = append(byPath[m.InstancePath], m.SessionID)
		}
	}
	return byPath
}
