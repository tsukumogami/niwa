package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// launchRequest is everything one launch needs: which agent, which process
// model, where, with what prompt, and where its output goes when the developer
// is the one reading it.
//
// Mode is a field rather than something read off the spec because the process
// model is not a property of the agent alone: the spec says what the agent's
// runner is, and the caller resolves that against the invocation's --detach
// (agentplan.RunnerKind.ModeFor). A launcher that went back to the declaration
// for it could not see the flag.
type launchRequest struct {
	// Spec is the launched agent's declaration.
	Spec agentplan.LaunchSpec

	// Mode is the process model for THIS invocation, resolved from the spec's
	// runner and the invocation's --detach.
	Mode agentplan.LaunchMode

	// InstanceDir is the instance the worker is rooted in, and cmd.Dir.
	InstanceDir string

	// Prefix is niwa-authored prompt text; Body is the developer's task. They
	// are kept apart all the way into the exec layer -- see below.
	Prefix string
	Body   string

	// Passthrough are the developer's own flags, already split into discrete
	// argv elements by the caller.
	Passthrough []string

	// Env is the worker's environment. A nil Env means the worker inherits the
	// full parent environment (os.Environ()); a non-nil Env is used verbatim.
	// Every launch niwa makes, dispatch and watch alike, sets it through
	// applyLaunchEnv: the parent environment with the declared unset names
	// removed, and the lineage value and the reap key set. The nil case is
	// left for a test or a future caller; a new launch path should go
	// through applyLaunchEnv too, or its worker inherits the shell's
	// NIWA_REAP_KEY and the names the workspace asked to keep out.
	Env []string

	// Stdout and Stderr are where a foreground worker's output goes: the
	// caller's own streams, so the developer watches the turn as it happens.
	// They are unused by the other two modes, which either background the
	// worker themselves or write its output into the instance. A nil pair on a
	// foreground launch falls back to this process's own streams.
	Stdout io.Writer
	Stderr io.Writer
}

// dispatchLaunch is the package-level launcher seam. Production wires it to
// realDispatchLaunch; tests substitute a fake to assert the constructed argv
// and cmd.Dir without spawning a real worker. It launches a worker rooted in
// the request's instance directory.
var dispatchLaunch = realDispatchLaunch

// realDispatchLaunch runs the launched agent's worker binary with cmd.Dir set
// to the instance directory, forwarding the pass-through as already-split
// discrete argv elements. The prompt is passed as a single argv element --
// never shell-interpolated -- so quotes, newlines, and metacharacters in it
// cannot inject a command (D8). That holds for every process model: it is a
// property of how the argv is built, not of how the process is started.
//
// Which of the three models runs is req.Mode, and nothing here re-derives it.
//
// The prompt arrives in two pieces. Body is the developer's text and is the
// only part a spill may move to a file; Prefix is niwa-authored text (the
// authority block, and the keep-alive arming instruction when armed) that
// always rides the argv element. They
// are kept apart all the way down to here because the caller cannot know
// whether a spill will happen -- that depends on the composed length -- and
// once concatenated the distinction cannot be recovered without the exec layer
// knowing about the keep-alive feature.
//
// A launch with nothing to send is rejected before any exec. An empty Body is
// a dispatch with no prompt text, which dispatch allows: its Prefix carries
// the authority block, so the worker still gets niwa's own lines. Only a
// request with neither half is refused.
func realDispatchLaunch(ctx context.Context, req launchRequest) error {
	spec, instanceDir, prefix, body := req.Spec, req.InstanceDir, req.Prefix, req.Body
	if prefix == "" && body == "" {
		return fmt.Errorf("dispatch: empty prompt")
	}
	// The spill runs BEFORE the assertions below, and this order is the whole
	// point. Reversed, an oversized prompt would be refused at the guard
	// instead of spilled, reinstating the wall on exactly the path this exists
	// to keep open.
	//
	// Two things trigger it. Length is the obvious one. A NUL is the other: an
	// argv element cannot carry one, so such a prompt dies at exec with an
	// opaque "invalid argument", and it is one paste away since the capture
	// preserves raw control bytes deliberately. Either way a prompt argv
	// cannot carry changes vehicle rather than failing, and the file takes raw
	// bytes, so the NUL survives where the developer put it.
	prompt := prefix + body
	if len(prompt) > maxArgStringBytes || strings.ContainsRune(body, 0) {
		token, err := spillToken()
		if err != nil {
			return fmt.Errorf("dispatch: %w", err)
		}
		path, err := spillPrompt(instanceDir, token, body)
		if err != nil {
			return fmt.Errorf("dispatch: %w", err)
		}
		prompt = composeSpillPointer(prefix, path, body, token)
	}

	// Assertions, not user-facing checks. Under the spill above neither is
	// reachable in normal operation, which is the point: they guard against a
	// future prepend that forgets the spill decision.
	if len(prompt) > maxArgStringBytes {
		return fmt.Errorf("dispatch: prompt is %d bytes, over the %d-byte single-argument exec limit", len(prompt), maxArgStringBytes)
	}
	if i := strings.IndexByte(prompt, 0); i >= 0 {
		return fmt.Errorf("dispatch: prompt contains a NUL byte at offset %d; an argv element cannot carry one", i)
	}

	bin, err := exec.LookPath(spec.Binary)
	if err != nil {
		return launchBinaryNotFound(spec.Binary)
	}

	args := buildLaunchArgs(spec, req.Mode, instanceDir, prompt, req.Passthrough)
	// The parent environment by default, so the worker sees the same context
	// the supervisor does; a non-nil req.Env replaces it wholesale. See
	// launchRequest.Env.
	worker := os.Environ()
	if req.Env != nil {
		worker = req.Env
	}

	switch req.Mode {
	case agentplan.LaunchDetached:
		return startDetachedWorker(spec, bin, args, instanceDir, worker)
	case agentplan.LaunchForeground:
		return runForegroundWorker(spec, bin, args, instanceDir, worker, req.Stdout, req.Stderr)
	case agentplan.LaunchBackgrounded:
		// The binary backgrounds its own worker and exits, so the process
		// started here is the hand-off rather than the work. Waiting for it
		// costs the hand-off and its exit status says whether that happened.
		// Its error stream is kept so a refused hand-off says why: Claude Code,
		// for one, refuses a directory it doesn't trust and says so only there.
		// A worker the hand-off leaves running may still hold that stream, so
		// the wait for it is bounded, and a hand-off that exited 0 is a launch
		// whether or not the stream had closed by then.
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = instanceDir
		cmd.Env = worker
		errOut := &removalpass.TailBuffer{Max: maxLaunchStderrTailBytes}
		cmd.Stderr = errOut
		cmd.WaitDelay = launchStderrWaitDelay
		if err := cmd.Run(); err != nil {
			if errors.Is(err, exec.ErrWaitDelay) {
				return nil
			}
			var launchErr error
			if reason := launchFailureReason(errOut.String()); reason != "" {
				launchErr = fmt.Errorf("dispatch: launching %s: %w: %s", spec.Binary, err, reason)
			} else {
				launchErr = fmt.Errorf("dispatch: launching %s: %w", spec.Binary, err)
			}
			if handOffSetupFailure(ctx, err) {
				return &launchSetupError{err: launchErr}
			}
			return launchErr
		}
		return nil
	default:
		// Named rather than folded into the backgrounded branch. A caller that
		// forgets to set Mode would otherwise land there silently and run a
		// foreground agent's whole turn under cmd.Run() with no stdout or
		// stderr wired: every byte discarded, the command blocking for the
		// length of the task with nothing on screen.
		return fmt.Errorf("dispatch: launch mode %d is not a process model this launcher implements", req.Mode)
	}
}

// launchSetupError is a launch the host's own setup stopped before the agent
// could hand off a session or refuse one: the binary isn't on PATH, or the
// hand-off process couldn't be started, was killed by a signal, or exited
// with the shell's 126 (found but can't run) or 127 (not found), as a wrapper
// whose interpreter is missing does. Nothing in it came from the agent, so
// retrying it on a schedule can't help until the host is fixed. Every other
// launch error stays plain: a non-zero exit, with or without a reason on
// stderr, is how Claude Code refuses a launch ("Workspace not trusted"), and
// an exit that isn't clearly the host's is read as a refusal too.
//
// Its text is the wrapped error's, word for word, so a caller that prints
// the launch error (niwa dispatch does) prints what it always printed.
type launchSetupError struct {
	err error
}

func (e *launchSetupError) Error() string { return e.err.Error() }
func (e *launchSetupError) Unwrap() error { return e.err }

// launchBinaryNotFound is the setup error for a launch binary that isn't on
// PATH. The launcher and the watch stages' preflight both return it, so a
// missing binary reads the same whichever of them finds it.
func launchBinaryNotFound(binary string) *launchSetupError {
	return &launchSetupError{err: fmt.Errorf("dispatch: %s binary not found in PATH", binary)}
}

// lookLaunchBinary is the seam the watch stages' preflight finds the launch
// binary through. Production wires it to exec.LookPath; a test that stands in
// for the launcher stands in for this lookup too, since a test host need not
// have claude on PATH.
var lookLaunchBinary = exec.LookPath

// preflightLaunchBinary is the check a watch stage makes before it
// provisions anything: the launch binary has to be on PATH, or the stage
// fails with the setup error the launch itself would return, with nothing on
// disk to roll back. The launcher keeps its own check, since PATH can change
// between the two.
func preflightLaunchBinary(spec agentplan.LaunchSpec) error {
	if _, err := lookLaunchBinary(spec.Binary); err != nil {
		return launchBinaryNotFound(spec.Binary)
	}
	return nil
}

// handOffSetupFailure reports whether runErr, from running the backgrounded
// hand-off, is the host's setup rather than the agent's answer. A context
// that is done explains any error, the kill it sends included, so nothing
// after a cancel is the host's.
func handOffSetupFailure(ctx context.Context, runErr error) bool {
	if ctx.Err() != nil {
		return false
	}
	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) {
		// The process never started: a binary that can't be executed, a
		// missing interpreter, a bad format.
		return true
	}
	switch exitErr.ExitCode() {
	case -1: // killed by a signal
		return true
	case 126, 127:
		return true
	}
	return false
}

// runForegroundWorker runs the worker's whole turn in the caller's terminal and
// does not return until it ends. For a runner that executes the turn in the
// foreground natively, this is what attaching to the session would have been:
// the developer watches the work rather than being told where to find it.
//
// Two things carry over from the detached path, and both are what an
// implementation that reaches for "inherit stdio and be done" drops.
//
// Stdin is /dev/null, even here. The measured hang is on stdin specifically: an
// agent that reads it in addition to its prompt blocks on an inherited one --
// twenty seconds with no output, no session record, and no request made.
// Attaching the terminal's stdout and stderr does not require attaching its
// stdin, and a foreground worker that hangs is a worse outcome than the
// detached one it replaces.
//
// And the exit status is not read as task success. A read-only sandbox failure
// exits 0, so a run that ended is all this can honestly report: an exit code is
// returned to the caller as "the turn ended", never as "it worked". A process
// that could not be started at all is a different thing and is reported as an
// error, because then no turn ran.
//
// What differs from the detached path is deliberate on both counts. The context
// is not passed to the command, for the reason startDetachedWorker gives: it is
// cancelled when the dispatch returns, and here the dispatch does not return
// until the worker is done anyway. And there is no Setsid: the worker shares
// the caller's process group, so Ctrl-C reaches it. That is what a developer
// expects of a command running in front of them, and it is the exact property
// Setsid takes away from the detached one.
func runForegroundWorker(spec agentplan.LaunchSpec, bin string, args []string, instanceDir string, env []string, stdout, stderr io.Writer) error {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDONLY, 0)
	if err != nil {
		return fmt.Errorf("dispatch: opening %s for the worker's stdin: %w", os.DevNull, err)
	}
	defer devNull.Close()

	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}

	cmd := exec.Command(bin, args...)
	cmd.Dir = instanceDir
	cmd.Env = env
	cmd.Stdin = devNull
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// The turn ran and ended non-zero. That is not a failed launch and
			// it is not a failed task either -- this agent's exit code says
			// neither -- and treating it as a launch failure would roll the
			// instance back out from under work that may well have happened.
			// The developer watched the run; whatever it said is on their
			// terminal already.
			return nil
		}
		return fmt.Errorf("dispatch: launching %s: %w", spec.Binary, err)
	}
	return nil
}

// startDetachedWorker starts a worker that runs its whole turn in the
// foreground, and lets go of it.
//
// Three things here are load-bearing rather than tidy, and each was measured.
//
// The context is not passed to the command. A context cancelled when the
// dispatch returns -- which is every dispatch -- would kill the worker the
// instant the launch finished. The backgrounded path can use it precisely
// because the process it starts is not the worker.
//
// Stdin is /dev/null. An agent that reads stdin in addition to its prompt
// blocks forever on an inherited or open one: measured at twenty seconds with
// no output, no session record, and no request made, which is a hang with
// nothing on disk to diagnose it by.
//
// The worker gets its own session (Setsid), so a signal sent to whatever
// process group the dispatch was started in does not reach it. That is what
// makes it survive the terminal it was launched from.
//
// Its output goes to files inside the instance rather than to a pipe nobody
// drains or a terminal that will not be there. A worker that could not do its
// work leaves a diagnosable trail either way, and the stream stays separated:
// merging stderr into a structured stdout would corrupt it, and a healthy run
// writes to both.
func startDetachedWorker(spec agentplan.LaunchSpec, bin string, args []string, instanceDir string, env []string) error {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDONLY, 0)
	if err != nil {
		return fmt.Errorf("dispatch: opening %s for the worker's stdin: %w", os.DevNull, err)
	}
	defer devNull.Close()

	stdout, err := openWorkerLog(instanceDir, spec.Binary, "out")
	if err != nil {
		return err
	}
	defer stdout.Close()
	stderr, err := openWorkerLog(instanceDir, spec.Binary, "err")
	if err != nil {
		return err
	}
	defer stderr.Close()

	cmd := exec.Command(bin, args...)
	cmd.Dir = instanceDir
	cmd.Env = env
	cmd.Stdin = devNull
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("dispatch: launching %s: %w", spec.Binary, err)
	}
	// Release rather than Wait: the worker outlives this process by design, and
	// nothing here is waiting to learn anything from its exit status -- which
	// for at least one agent does not report whether the work succeeded anyway.
	return cmd.Process.Release()
}

const (
	// maxLaunchStderrTailBytes is how much of a backgrounded hand-off's error
	// stream is kept: its end, where a refusal says why.
	maxLaunchStderrTailBytes = 4096

	// maxLaunchFailureReasonBytes bounds the reason a launch refusal quotes.
	maxLaunchFailureReasonBytes = 300

	// launchStderrWaitDelay bounds how long a backgrounded hand-off's error
	// stream is read after the hand-off exits.
	launchStderrWaitDelay = 2 * time.Second
)

// launchFailureReason is what a launch refusal quotes of a refused hand-off's
// error stream: its last non-blank line, through removalpass.ScrubGateText, so escape
// sequences, control and bidi characters and credential-shaped text don't
// reach the terminal or the refusal document, and it stays one bounded line.
// An empty stream gives "".
func launchFailureReason(stderr string) string {
	line := removalpass.LastLine(stderr)
	if line == "" {
		return ""
	}
	return removalpass.ScrubGateText(line, maxLaunchFailureReasonBytes)
}

// maxWorkerLogTailLines bounds how much of a failed worker's own output is
// echoed. Enough to carry a startup error and the line before it; short enough
// that a worker which failed after producing real output does not bury the
// error that follows.
const maxWorkerLogTailLines = 12

// readWorkerLogTail returns the tail of a detached worker's own output, for the
// one moment it is about to be unavailable: a capture failure rolls the
// instance back, and the log lives inside the instance.
//
// It prefers the error stream, because a worker that died before writing a
// session record died at startup and said so there, and falls back to the
// standard stream for a worker that failed later with something structured to
// say. An agent whose launch is not detached keeps no such log and gets an
// empty string, which the caller renders as nothing rather than as an absence.
func readWorkerLogTail(instanceDir, binary string) string {
	for _, stream := range []string{"err", "out"} {
		path := filepath.Join(instanceDir, ".niwa", fmt.Sprintf("dispatch-%s.%s", binary, stream))
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if len(lines) == 1 && lines[0] == "" {
			continue
		}
		if len(lines) > maxWorkerLogTailLines {
			lines = lines[len(lines)-maxWorkerLogTailLines:]
		}
		return "  " + strings.Join(lines, "\n  ")
	}
	return ""
}

// openWorkerLog opens one of a detached worker's output files inside the
// instance, truncating any earlier one. The name carries the binary rather than
// a fixed string so two agents' logs could never be confused for each other,
// and so this function names no agent.
func openWorkerLog(instanceDir, binary, stream string) (*os.File, error) {
	dir := filepath.Join(instanceDir, ".niwa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("dispatch: preparing the worker's log directory: %w", err)
	}
	path := filepath.Join(dir, fmt.Sprintf("dispatch-%s.%s", binary, stream))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("dispatch: opening the worker's %s log: %w", stream, err)
	}
	return f, nil
}

// buildLaunchArgs builds the discrete argv (excluding the binary) for a launch.
// Order: the agent's own leading arguments, then the arguments that ride the
// detached path only, then the grant for the working directory if it declares
// one, then the pass-through flags (already split into discrete elements by the
// caller), then an optional bare "--" for an agent whose parser would otherwise
// read a prompt beginning with a dash as a flag, then the prompt as the final
// single element.
//
// The mode reaches in for one reason: an argument that exists so niwa can parse
// a log nobody is watching has no business on a run the developer is watching.
// Everything else is identical across the modes -- the policy flags, the grant,
// the separator, the prompt -- because everything else is about what the agent
// needs to do the work rather than about who reads the output.
//
// The grant comes before the pass-through so that a developer who asks for a
// posture explicitly gets the last word on it.
//
// Returning each value as its own slice element -- and never concatenating into
// a command line -- is what prevents a crafted prompt or pass-through value from
// smuggling in an extra flag (D8, security note 1).
func buildLaunchArgs(spec agentplan.LaunchSpec, mode agentplan.LaunchMode, workdir, prompt string, passthrough []string) []string {
	args := make([]string, 0, len(spec.LeadingArgs)+len(spec.DetachedArgs)+len(spec.WorkdirGrantArgs)+len(passthrough)+2)
	args = append(args, spec.LeadingArgs...)
	if mode == agentplan.LaunchDetached {
		args = append(args, spec.DetachedArgs...)
	}
	args = append(args, formatWorkdirGrant(spec, workdir)...)
	args = append(args, passthrough...)
	if spec.PromptSeparator {
		args = append(args, "--")
	}
	args = append(args, prompt)
	return args
}

// pluginDirArgs returns the agent's plugin directory flag and one directory
// as two discrete elements, once per directory, in order. A launch adds them
// after the settings document. No directories give nil. ok is false when there
// are directories and the agent declares no flag for them: dropping one would
// launch a worker without a plugin it was asked to load.
func pluginDirArgs(spec agentplan.LaunchSpec, dirs []string) (args []string, ok bool) {
	if len(dirs) == 0 {
		return nil, true
	}
	if spec.Flags.PluginDir == "" {
		return nil, false
	}
	args = make([]string, 0, 2*len(dirs))
	for _, dir := range dirs {
		args = append(args, spec.Flags.PluginDir, dir)
	}
	return args, true
}

// formatWorkdirGrant renders the arguments that grant this invocation the
// posture niwa intends for a directory it owns, substituting the working
// directory into the single verb the declaration leaves for it. An agent that
// declares no grant gets nothing, and an empty working directory gets nothing
// either -- a grant naming no directory would either fail to parse or grant
// something nobody asked for.
func formatWorkdirGrant(spec agentplan.LaunchSpec, workdir string) []string {
	if len(spec.WorkdirGrantArgs) == 0 || workdir == "" {
		return nil
	}
	out := slices.Clone(spec.WorkdirGrantArgs)
	last := len(out) - 1
	out[last] = fmt.Sprintf(out[last], workdir)
	return out
}
