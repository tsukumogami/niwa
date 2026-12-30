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
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	RemoveStepReap         = "reap"
	RemoveStepReapBackstop = "reap-backstop"
	RemoveStepDestroy      = "destroy"
	// RemoveStepTrim is the pass's trim of one idle build tree in a unit
	// it keeps; the path is the build tree's.
	RemoveStepTrim = "trim"
)

const (
	// MaxRemovalGateReasonBytes bounds the reason a spare line quotes.
	MaxRemovalGateReasonBytes = 200
	// maxRemovalGateOutputBytes bounds how much of a run's output is kept to
	// find the reason in.
	maxRemovalGateOutputBytes = 4096
)

// DefaultRemovalGateBudget is the wall time one pass's runs may take, counted
// from the start of the pass's first run. A run that would start after it is
// spent keeps its path without running. A variable so a test can shorten it;
// each gate copies it when it is built.
var DefaultRemovalGateBudget = 30 * time.Second

// RemovalGateNow is the clock a gate's budget is counted on. A variable so a
// test can spend the budget without the host's load deciding how fast. A run's
// own timeout and the pass's deadline stay on the real clock.
var RemovalGateNow = time.Now

// RemovalGate is one removal pass's pre-removal runs. It loads
// [session.before_remove] once, on the first question that needs it, and holds
// the pass's budget. Each pass builds its own, so each has its own budget and
// its own step name.
type RemovalGate struct {
	workspaceRoot string
	step          string
	Budget        time.Duration
	// out takes every spare line ask prints. The command's own output never
	// goes here.
	out io.Writer

	Loaded bool
	cfg    config.SessionBeforeRemoveConfig
	CfgErr error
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
	Deadline time.Time
	// ctx is the pass's, for the caller's context it may carry (callerOf).
	// Its own end stops no run. nil in a pass that carries none.
	ctx context.Context
}

func NewRemovalGate(workspaceRoot, step string, out io.Writer) *RemovalGate {
	return &RemovalGate{workspaceRoot: workspaceRoot, step: step, Budget: DefaultRemovalGateBudget, out: out}
}

// load reads [session.before_remove] once. A configuration that can't be read
// is an error, and every ask in the pass keeps its path on it. A missing file
// is one too: whatever can go on to remove something needs that file, so the
// file went since (a refresh moves it aside for a moment) or the command found
// its instance without it (niwa reset with no name), and either way what the
// workspace declares isn't known.
func (g *RemovalGate) load() {
	if g.Loaded {
		return
	}
	g.Loaded = true
	cfg, err := sessionlist.LoadWorkspaceConfig(g.workspaceRoot)
	if err != nil {
		g.CfgErr = err
		return
	}
	g.cfg = cfg.Session.BeforeRemove
	g.wsCfg = cfg
}

// cfgErrReason says why the declaration couldn't be read. The root is empty
// when niwa destroy runs inside an instance whose workspace has no
// configuration file: destroy finds the instance by its own marker and no
// workspace above it. Nothing was declared that niwa could read, so it keeps.
func (g *RemovalGate) cfgErrReason() string {
	const table = "could not read [session.before_remove]"
	path := ScrubGateText(sessionlist.WorkspaceConfigPath(g.workspaceRoot), 400)
	switch {
	case !errors.Is(g.CfgErr, fs.ErrNotExist):
		return fmt.Sprintf("%s from %s: %s", table, path, ScrubGateText(g.CfgErr.Error(), 400))
	case g.workspaceRoot == "":
		return fmt.Sprintf("%s: no workspace root was found; restore its %s", table, path)
	default:
		return table + ": " + MissingConfigReason(g.workspaceRoot)
	}
}

// MissingConfigReason says that root's configuration file is missing and what
// to do: niwa list puts back the copy an interrupted refresh left aside, and
// a file that is gone for good has to be restored. It names niwa list because
// not every command that prints this looks for that copy: niwa reset with no
// name finds its instance by the instance's own marker and never does.
func MissingConfigReason(root string) string {
	return ScrubGateText(sessionlist.WorkspaceConfigPath(root), 400) +
		" is missing; run niwa list from inside the workspace, which puts back a copy an interrupted refresh left aside, then run the command again, or restore the file"
}

// active reports whether asking can do anything but allow: a command is
// declared, or the declaration couldn't be read. A caller uses it to skip
// work it only does for the gate.
func (g *RemovalGate) Active() bool {
	g.load()
	return g.CfgErr != nil || strings.TrimSpace(g.cfg.Command) != ""
}

// ConfirmsSession reports whether the configuration the gate read has niwa
// cleanup confirm the session it removes ([session.removal] confirm_session).
// It is false for one that couldn't be read: the gate then refuses the
// removal itself, naming the file, so the setting never reads as off.
func (g *RemovalGate) ConfirmsSession() bool {
	g.load()
	return g.wsCfg != nil && g.wsCfg.Session.Removal.ConfirmsSession()
}

// check runs the command for one path and returns whether the removal may go
// ahead and, when it may not, why, in the words the spare line uses after the
// instance name. It prints nothing, for a caller that reports reasons its own
// way (destroy lists every reason an instance is kept before it refuses). With
// no command declared it allows without starting anything.
func (g *RemovalGate) Check(path string, sessionIDs []string) (allowed bool, reason string) {
	return g.CheckEnded(path, sessionIDs, false)
}

// checkEnded is check with the sessions-ended bit the command is told as
// NIWA_REMOVE_SESSIONS_ENDED. Reap, retire, cleanup and destroy pass it, each
// from its own reading for this removal (SessionsEnded, ReadSessionsEnded);
// every other step goes through check, which passes false.
func (g *RemovalGate) CheckEnded(path string, sessionIDs []string, ended bool) (allowed bool, reason string) {
	g.lastCouldNotCheck = false
	if !g.Active() {
		return true, ""
	}
	if g.CfgErr != nil {
		g.lastCouldNotCheck = true
		return false, g.cfgErrReason()
	}

	// Before the time checks: a secret found missing earlier in the pass is
	// still the reason for a later path, not the time that has since run out.
	if reason := g.missingSecrets(); reason != "" {
		return false, reason
	}

	if g.started.IsZero() {
		g.started = RemovalGateNow()
	}
	remaining := g.Budget - RemovalGateNow().Sub(g.started)
	if remaining <= 0 {
		g.lastCouldNotCheck = true
		return false, fmt.Sprintf("this step's %s before_remove time ran out before it could ask", g.Budget)
	}
	if !g.Deadline.IsZero() {
		left := time.Until(g.Deadline)
		if left <= 0 {
			g.lastCouldNotCheck = true
			return false, "the pass's time ran out before before_remove could ask"
		}
		if left < remaining {
			remaining = left
		}
	}
	settings := settingNames(g.cfg.Env)
	if len(g.cfg.Secrets)+len(g.cfg.OptionalSecrets)+len(settings) > 0 && !g.secrets.done {
		// Resolving happens once per pass and comes out of the gate's budget,
		// never out of the command's own timeout.
		g.secrets.required = true
		g.secrets.get(callerOf(g.ctx), g.workspaceRoot, g.wsCfg, g.cfg.Secrets, g.cfg.OptionalSecrets, settings, remaining, "before_remove", func(line string) {
			fmt.Fprintln(g.out, line)
		})
		if reason := g.missingSecrets(); reason != "" {
			if g.secrets.noSettings != "" {
				if g.CfgErr = configGone(g.workspaceRoot); g.CfgErr != nil {
					return false, g.cfgErrReason()
				}
			}
			return false, reason
		}
		remaining = g.Budget - RemovalGateNow().Sub(g.started)
		if !g.Deadline.IsZero() {
			remaining = min(remaining, time.Until(g.Deadline))
		}
		if remaining <= 0 {
			g.lastCouldNotCheck = true
			return false, "this step's before_remove time ran out while its secrets and settings were looked up"
		}
	}
	if reason := g.secrets.givenReason(g.workspaceRoot, path); reason != "" {
		g.lastCouldNotCheck = true
		return false, reason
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
// read as a refusal. Without an optional one that has a value niwa couldn't
// get, it could allow a removal on half of what it should look at. Without its
// settings it would look in another place (chooseSettings). So it isn't started,
// and the gate couldn't check.
func (g *RemovalGate) missingSecrets() string {
	reason := g.secrets.missingReason()
	if reason != "" {
		g.lastCouldNotCheck = true
	}
	return reason
}

// ask is check for a caller that only needs the answer: when the path is
// kept it prints the one spare line naming the instance and why. The name
// passes ScrubGateText here; the reason is niwa's own words with every part
// that came from the command or the configuration scrubbed where check built
// it, since scrubbing the whole reason again would reach into the quoted
// line.
func (g *RemovalGate) Ask(path string, sessionIDs []string) bool {
	return g.askEnded(path, sessionIDs, false)
}

// askEnded is ask with the sessions-ended bit, as checkEnded.
func (g *RemovalGate) askEnded(path string, sessionIDs []string, ended bool) bool {
	allowed, reason := g.CheckEnded(path, sessionIDs, ended)
	if !allowed {
		fmt.Fprintf(g.out, "niwa: kept %s: %s\n", ScrubGateText(filepath.Base(path), 80), reason)
	}
	return allowed
}

// exec runs command once through runConfiguredCommand. It returns true when
// the command exited 0, and otherwise false with the reason the spare line
// prints. Stdin is /dev/null, and stdout and stderr share one bounded tail.
func (g *RemovalGate) exec(command string, timeout time.Duration, path string, sessionIDs []string, ended bool) (bool, string) {
	output := &TailBuffer{Max: maxRemovalGateOutputBytes}
	redact := secretsRedactor(g.secrets.secrets)
	env := g.secrets.commandEnv(func(declared []string) []string {
		return removalGateEnv(declared, path, g.step, sessionIDs, ended, ConfiguredCommandPATH(g.workspaceRoot))
	}, g.cfg.Env, slices.Concat(g.cfg.Secrets, g.cfg.OptionalSecrets))
	scrubbed := childoutput.NewWriter(childoutput.HideEnv(hideSecrets(context.Background(), g.secrets.secrets), env), output)
	run := runConfiguredCommand(configuredCommand{
		Caller:  callerOf(g.ctx),
		Dir:     g.workspaceRoot,
		Command: command,
		Env:     env,
		Timeout: timeout,
		Stdout:  scrubbed,
		Stderr:  scrubbed,
	})
	scrubbed.Close()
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
			if line := LastLine(output.redactedString(redact)); line != "" {
				return false, "before_remove was ended by a signal: " + strconv.Quote(ScrubGateText(line, MaxRemovalGateReasonBytes))
			}
			return false, "before_remove was ended by a signal before it answered"
		}
		if code := exitErr.ExitCode(); code == 126 || code == 127 {
			// The shell couldn't run the command (not executable, or not
			// found): it never answered, so nothing was found.
			g.lastCouldNotCheck = true
			return false, fmt.Sprintf("before_remove could not run: the shell exited with status %d", code)
		}
		if line := LastLine(output.redactedString(redact)); line != "" {
			return false, "reason from before_remove: " + strconv.Quote(ScrubGateText(line, MaxRemovalGateReasonBytes))
		}
		return false, fmt.Sprintf("before_remove exited with status %d", exitErr.ExitCode())
	default:
		g.lastCouldNotCheck = true
		msg := err.Error()
		if redact != nil {
			msg = redact(msg)
		}
		return false, "before_remove could not start: " + ScrubGateText(msg, MaxRemovalGateReasonBytes)
	}
}

// removalGateEnv is the command's whole environment: commandPATH (from
// ConfiguredCommandPATH) as PATH, HOME from niwa's, the three values that say
// what is about to be removed and by which step, and each declared name that is
// set in niwa's environment (commandEnv adds what the configuration gives).
// Nothing else from niwa's environment reaches it. PATH goes first, so a PATH
// the workspace lists is dropped as already seen. NIWA_SESSION_IDS carries only
// ids that are well-formed session ids, space-separated, and is empty when niwa
// maps no session to the path. NIWA_VERSION is this niwa's own version, and
// NIWA_REMOVE_SESSIONS_ENDED is "1" when ended and empty otherwise; both are
// added before the declared names, so a value of the same name in niwa's own
// environment never reaches the command.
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
	add("NIWA_VERSION", enginebase.Version())
	endedValue := ""
	if ended {
		endedValue = "1"
	}
	add(config.BeforeRemoveSessionsEndedEnv, endedValue)
	for _, name := range declared {
		if v, ok := enginebase.LookupChildEnv(name); ok {
			add(name, v)
		}
	}
	return env
}

// SanitizeRemovalGateText is SanitizeOnReapText with Unicode's bidirectional
// controls also turned into spaces. unicode.IsControl covers the C0 and C1
// ranges but not these, and an override would let a command's text print in
// an order other than the one it was written in. The control removal is the
// one removal.ScrubEvidence uses, so the two can't drift.
func SanitizeRemovalGateText(text string, max int) string {
	return removal.CutText(removal.StripControls(removal.StripBidi(text)), max)
}

// ScrubGateText is what the gate prints of a unit-sourced string: whole
// escape sequences and credentials removed by removal.ScrubEvidence, then
// SanitizeRemovalGateText's byte bound, so a line stays within max bytes as
// well as max characters.
func ScrubGateText(text string, max int) string {
	return SanitizeRemovalGateText(removal.ScrubEvidence(text, max), max)
}

// SessionIDsByInstance groups the session ids of mappings by instance path, for
// the NIWA_SESSION_IDS a removal hands the gate.
func SessionIDsByInstance(mappings []workspace.SessionMapping) map[string][]string {
	byPath := make(map[string][]string, len(mappings))
	for _, m := range mappings {
		if m.InstancePath != "" {
			byPath[m.InstancePath] = append(byPath[m.InstancePath], m.SessionID)
		}
	}
	return byPath
}

// commandSessionIDs is the NIWA_SESSION_IDS a pass or a retire hands one of the
// workspace's commands for instance, whose lock the caller holds, read right
// before the command is asked. With a why the command isn't asked and the
// instance stays: the store can't be read, or a damaged record in it may name
// the instance. Both come from one reading, so a record repaired since an
// earlier look is either among the ids or still a reason to keep.
func (a *PassActor) commandSessionIDs(instance string) (ids []string, why KeepWhy) {
	mappings, unread, err := workspace.ReadSessionStore(a.Root)
	if err != nil {
		a.storeFailed(instance)
		return nil, FailedWhy("the instance's sessions couldn't be read: " + err.Error())
	}
	if damaged := damagedWhy(mappings, unread, instance, anywhereInPass); damaged != "" {
		return nil, openUntold(damaged)
	}
	return SessionIDsByInstance(mappings)[instance], KeepWhy{}
}
