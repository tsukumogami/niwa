package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// deliverer hands a worker the core classified its next task. Accepts can only
// narrow what the core proceeds on: the core asks it only about a state it
// already classified as one it can act on, so no deliverer can make the core
// wake a worker the core refused.
type deliverer interface {
	Accepts(state workerState, callerKind string) bool
	// Deliver sends the agent's standard error to stderr (nil discards it).
	Deliver(ctx context.Context, s workerSnapshot, prompt string, stderr io.Writer) error
}

// retaskWakeFunc runs the wake: bin with args, from dir, with env, its
// standard error going to stderr (nil discards it). A seam so a test can see
// the wake without a binary; the retask tests use the real one against the
// copy-rule stub on PATH.
var retaskWakeFunc = realRetaskWake

// defaultRetaskDeliverer returns the deliverer an agent declares, or nil.
func defaultRetaskDeliverer(spec agentplan.LaunchSpec) deliverer {
	if spec.RetaskDelivery == agentplan.RetaskFlaglessWake {
		return resumeWakeDeliverer{spec: spec}
	}
	return nil
}

// resumeWakeDeliverer is the flagless wake: the agent's leading arguments, its
// resume-launch arguments, the session id, a bare "--" and the prompt, run from
// the directory the session's transcript belongs to (the instance root, or the
// worktree Claude Code moved it to), and nothing else. Claude Code keeps a
// stopped background session's launch options with its job and re-applies them on this wake; any
// flag of niwa's own would make it start a copy instead. So the argv is built
// through reentryResumeArgs with only the session id, the instance and the
// prompt set, never through a launch path that adds flags.
type resumeWakeDeliverer struct {
	spec agentplan.LaunchSpec
}

// Accepts takes a live idle or live waiting worker (which the core stops and
// settles first) or a stopped worker whose job entry is listed, for any of
// every caller. For the observer a stopped worker is how a wake whose stop
// already happened is finished, so no stop runs first. A live busy worker is
// the CLI's alone: niwa authority change never interrupts a turn to tell a
// session of a change, so a busy session refuses and its notice stays
// pending for the next wake, and a review follow-up never interrupts a
// review's turn.
func (d resumeWakeDeliverer) Accepts(state workerState, callerKind string) bool {
	switch callerKind {
	case retaskCallerCLI, retaskCallerWatch, retaskCallerObserve, retaskCallerAuthorityChange, retaskCallerReviewFollowup:
	case retaskCallerWake:
		// The wake pass delivers to a stopped worker. A live idle one is
		// accepted so the wake's PreStop sees it under the lock: it holds it
		// running and refuses it, unless the switch's terms let the core stop
		// an idle session with nothing in flight (wakeStopIdleRefusal).
		// A live waiting one is accepted so the wake can clear a settled
		// need's dialog: its PreStop decides which, and the core stops one
		// only on an armed host.
		return state == stoppedWithEntry || state == liveIdle || state == liveWaiting
	default:
		return false
	}
	if state == liveBusy {
		// Only the CLI's --interrupt stops a worker mid-turn.
		return callerKind == retaskCallerCLI
	}
	return state == liveIdle || state == liveWaiting || state == stoppedWithEntry
}

// Deliver runs the wake. The prompt it is given is the task the core
// composed: the caller's prompt, behind the decline block when calls were
// declined, and behind the worktree note (worktreeNote) when the worker's
// last turns ran in a niwa worktree. The wake is the only command it runs:
// nothing approves, denies or answers a call the session left open.
func (d resumeWakeDeliverer) Deliver(ctx context.Context, s workerSnapshot, prompt string, stderr io.Writer) error {
	// The woken session gets its authority block ahead of the task: an agent
	// with no hook to hand it back renders it from the launch record, and
	// Claude Code, which fires no SessionStart hook on this wake, gets the
	// block its instance-root hook would print on a resume.
	if d.spec.AuthorityInPrompt {
		prompt = authorityWakePrompt(d.spec, s.View.Root, s.View.InstancePath, wakeDispatchID(s.View), wakePermissionMode(s.View), prompt)
	} else {
		prompt = claudeWakePrompt(ctx, s.View.Root, s.View.InstancePath, s.View.running(), s.Transcript, prompt)
	}
	if len(prompt) > maxArgStringBytes {
		return fmt.Errorf("the task with the authority block ahead of it is %d bytes, over the %d one argument carries", len(prompt), maxArgStringBytes)
	}
	// A session its agent resumed under a new id is continued under that id:
	// its transcript is there, and its first id's is the conversation as it
	// stood before that resume.
	argv := resumeWakeArgs(d.spec, s.View.running(), s.wakeDir(), prompt)
	if argv == nil {
		return errors.New("the agent declares no way to wake a session")
	}
	bin, err := lookAgentBinary(d.spec.Binary)
	if err != nil {
		return fmt.Errorf("%s binary not found in PATH", d.spec.Binary)
	}
	// The process environment is the caller's, less the names a dispatch
	// keeps from a worker. The worker's own environment is the one Claude
	// Code saved with the job.
	recorded := wakeRecordedEnv(s.View)
	unset := s.View.Unset
	switch m, present, ok := savedModel(s.Options); {
	case ok:
		// A wake that continues the session in place keeps its saved --model
		// whatever this says, but one Claude Code turns into a copy takes the
		// model from ANTHROPIC_MODEL ahead of the machine default (observed
		// on Claude Code 2.1.336). The saved value overrides any the caller's
		// own environment holds.
		if recorded == nil {
			recorded = map[string]string{}
		}
		recorded[retaskModelEnv] = m
	case !present:
		// A worker saved with no --model runs on the machine default in
		// place, so a copy must too: the caller's own ANTHROPIC_MODEL is
		// left out of the wake.
		unset = append(slices.Clone(unset), retaskModelEnv)
	}
	shape := launchplan.EnvShape{Unset: unset, KotoDispatcher: true, WithholdCredentials: s.View.WithholdCredentials, WakeWatcherOn: launchplan.WakeWatcherOnPath()}
	env := launchplan.ResumeEnvShaped(os.Environ(), shape, recorded)
	if s.Sending != nil {
		// Taken from the arguments themselves, whose last is the prompt, so
		// nothing put around the task later is missed.
		s.Sending(argv[len(argv)-1])
	}
	return retaskWakeFunc(ctx, bin, argv, s.wakeDir(), env, stderr)
}

// retaskModelEnv is the environment variable that decides the model of a
// session Claude Code starts as a copy.
const retaskModelEnv = "ANTHROPIC_MODEL"

// savedModel reads the saved --model ("--model X" or "--model=X"). present
// reports whether any --model is saved. ok reports whether the wake can pin
// it: exactly one, with the shape a launch record's model may have
// (launchplan.RecordModelRe, at most launchplan.MaxRecordTokenLen bytes).
// A saved --model the wake can't pin is refused, since a copy would then run
// on another model; a worker saved with none has nothing to pin.
func savedModel(opts []string) (value string, present, ok bool) {
	found, value := 0, ""
	for i := 0; i < len(opts); i++ {
		switch {
		case opts[i] == "--model":
			found++
			value = ""
			if i+1 < len(opts) {
				i++
				value = opts[i]
			}
		case strings.HasPrefix(opts[i], "--model="):
			found++
			value = strings.TrimPrefix(opts[i], "--model=")
		}
	}
	if found != 1 || len(value) > launchplan.MaxRecordTokenLen || !launchplan.RecordModelRe.MatchString(value) {
		return "", found > 0, false
	}
	return value, true, true
}

// wakeRecordedEnv is what a wake puts back from the worker's launch record on
// top of the caller's shaped environment: the dispatch mode it was launched
// with, and its purpose when it had one. The saved settings document carries
// the same values (the core refuses a wake whose saved --settings differs from
// the record), so the wake's process environment and the saved settings env
// agree, and the caller's own NIWA_DISPATCH_MODE and NIWA_DISPATCH_PURPOSE,
// which launchplan.ShapeEnv drops, can't stand in for them. A record with no mode
// (written before dispatch set one) and a watch-staged worker put back
// no mode or purpose. Tying the purpose to the mode check is deliberate: every
// record that carries a purpose was written by a dispatch that also set a
// mode, so a record without one predates both.
//
// The worker's koto dispatcher, KOTO_DISPATCHER_ANCHOR and, beside it,
// KOTO_DISPATCHER_PREFIX, comes back from the record whatever its age:
// launchplan.ResumeEnv drops the caller's values, so a session Claude Code starts as a
// copy opens its koto anchor under the dispatcher the record names, never
// under the shell that ran the retask.
func wakeRecordedEnv(v workerView) map[string]string {
	if v.Record == nil {
		return nil
	}
	env := map[string]string{}
	if config.ValidDispatchMode(v.Record.DispatchMode) {
		env[config.DispatchModeEnv] = v.Record.DispatchMode
		if p := v.Record.Env[config.DispatchPurposeEnv]; lineage.ValidPurpose(p) {
			env[config.DispatchPurposeEnv] = p
		}
	}
	for k, val := range recordedKotoDispatcher(v.Record.Env) {
		env[k] = val
	}
	// The session-state directory, as resume sets it: the recorded value, or
	// the workspace's directory for a record that predates the name. Only
	// the process environment carries it for such a record; the saved
	// settings stay as they were, so the wake finds no drift.
	if dir, ok := launchplan.RecordedEnv(v.Root, v.Record.Env)[config.SessionStateDirEnv]; ok {
		env[config.SessionStateDirEnv] = dir
	}
	if len(env) == 0 {
		return nil
	}
	return env
}

// resumeWakeArgs is the wake's argv after the binary.
func resumeWakeArgs(spec agentplan.LaunchSpec, sessionID, workdir, prompt string) []string {
	return reentryResumeArgs(spec, resumeLaunch{
		SessionID: sessionID,
		Workdir:   workdir,
		Prompt:    prompt,
	})
}

// realRetaskWake runs the agent's binary, which backgrounds the session and
// exits, and reads its exit status. The outcome is read from the listing, not
// the output. Standard output is dropped; standard error goes to stderr, since
// that is where Claude Code says why it started a copy. The output could echo
// the saved options, so whatever shows it scrubs it first (wakeTail).
func realRetaskWake(ctx context.Context, bin string, args []string, dir string, env []string, stderr io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, removalpass.ClaudeRemoveTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	said := newWakeTail()
	if stderr != nil {
		scrubbed := childoutput.NewWriter(childoutput.Handed(ctx, cmd), stderr)
		defer scrubbed.Close()
		cmd.Stderr = io.MultiWriter(said, scrubbed)
	}
	cmd.WaitDelay = wakeStderrWaitDelay
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrWaitDelay) {
			return nil
		}
		return childoutput.Said(fmt.Errorf("%s exited: %w", filepath.Base(bin), err), said.String())
	}
	return nil
}

// wakeTailBytes bounds what wakeTail keeps of the wake's standard error, and
// wakeNoteMax what a refusal prints of it.
const (
	wakeTailBytes = 4096
	wakeNoteMax   = 600
)

// wakeStderrWaitDelay bounds how long the wake's standard error is read after
// the wake exits, so a backgrounded session that kept the stream open can't
// hold retask until the timeout.
const wakeStderrWaitDelay = 2 * time.Second

// wakeTail keeps the last wakeTailBytes of the wake's standard error, where
// Claude Code explains a copy ("session ... is already running in the
// background, so this started a copy as ..."). Writes are locked, since one
// can still arrive after a WaitDelay expiry.
type wakeTail struct {
	removalpass.TailBuffer
}

func newWakeTail() *wakeTail {
	return &wakeTail{removalpass.TailBuffer{Max: wakeTailBytes}}
}

// longHexRun is a run of 32 or more hex digits, a token shape ScrubEvidence
// leaves alone when it has no upper case.
var longHexRun = regexp.MustCompile(`[0-9a-fA-F]{32,}`)

// note is what a refusal after the wake prints of it: a first line the tail
// cut into dropped, scrubbed of escape sequences, control and bidirectional
// characters and credentials, as the removal gate scrubs a unit's output,
// long hex runs redacted, cut to its last wakeNoteMax characters (Claude
// Code's reason comes last), and quoted, so it reads as data and can't pass
// for niwa's own text. "" on a nil tail (no wake has run), and when nothing
// was written or nothing is left once scrubbed.
func (w *wakeTail) note() string {
	if w == nil {
		return ""
	}
	raw := w.String()
	if len(raw) >= wakeTailBytes {
		if i := strings.IndexByte(raw, '\n'); i >= 0 {
			raw = raw[i+1:]
		}
	}
	text := strings.TrimSpace(removalpass.ScrubGateText(raw, wakeTailBytes))
	text = longHexRun.ReplaceAllString(text, "[redacted]")
	if text == "" {
		return ""
	}
	if r := []rune(text); len(r) > wakeNoteMax {
		text = "..." + string(r[len(r)-wakeNoteMax:])
	}
	return fmt.Sprintf(" Claude Code printed on the wake, quoted as data: %q.", text)
}
