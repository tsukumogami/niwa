package removalpass

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The over seam: [session.over] in the workspace configuration, asked by the
// removal pass whether a stopped unit's work is over.
//
// niwa hands the command the instance path and the unit's session ids and
// reads the exit status back. Exit 0 is over, and niwa writes the unit's
// retire mark with its ledger entry; exit 1 is not over; anything else (any
// other exit, a signal, a command that can't start, the deadline) is
// unknown. The last non-empty line of standard output is the reason. An
// over answer removes nothing on its own: the marked unit still goes
// through the removal rule.
//
// After any answer but over, a mark dated since the call began is removed,
// whoever wrote it, so a command that writes its own mark and then answers
// anything else leaves none. The question and that clean-up run under the
// instance's lock, which the caller holds.

// OverKillWait is how long the command's process group has between SIGTERM
// and SIGKILL once its deadline passes, and how long the wait gives a pipe a
// leftover process still holds once the shell has exited. A variable so a
// test can shorten it.
var OverKillWait = 2 * time.Second

// MaxOverReasonChars bounds the reason kept from the command's output.
const MaxOverReasonChars = 200

// overAnswer is what the over command said.
type overAnswer uint8

const (
	OverUnknown overAnswer = iota
	OverYes
	OverNo
)

func (a overAnswer) String() string {
	switch a {
	case OverYes:
		return "over"
	case OverNo:
		return "not_over"
	}
	return "unknown"
}

// overResult is one question's outcome.
type overResult struct {
	Answer overAnswer
	// Exit is the command's exit status, or -1 when it has none: it was
	// killed, timed out or never started.
	Exit int
	// Reason is the command's last non-empty line of standard output,
	// scrubbed and cut to 200 characters.
	Reason string
	// Note is niwa's own word on an unknown answer: a timeout, a caller that
	// gave up, a signal, a start failure, or no time left to ask.
	Note string
	// AskedAt is when the command started.
	AskedAt time.Time
	// Mark is the mark an over answer writes, or would write in the ask
	// form. MarkErr is why it couldn't be built or written.
	Mark    *removal.Mark
	MarkErr string
	// MarkWritten is true once the mark and its ledger entry are in place.
	MarkWritten bool
	// RemovedMark is true when a mark written during the call was removed.
	RemovedMark bool
}

// OverSeam asks one pass's over questions.
type OverSeam struct {
	WorkspaceRoot string
	Cfg           config.SessionOverConfig
	Ledger        removal.LedgerStore
	// deadline, when set, is the end of the pass: no run gets time past it.
	Deadline time.Time
	// branches reads the instance's branches for the mark's basis.
	Branches func(ctx context.Context, instance string) ([]removal.BasisBranch, error)
	Version  string
}

// newOverSeam builds the seam for a workspace whose [session.over] is cfg.
func newOverSeam(workspaceRoot string, cfg config.SessionOverConfig, ledger removal.LedgerStore, env *removal.Env) *OverSeam {
	return &OverSeam{
		WorkspaceRoot: workspaceRoot,
		Cfg:           cfg,
		Ledger:        ledger,
		Branches:      env.ReadBranches,
		Version:       enginebase.Version(),
	}
}

// ask runs the command for the instance and returns the answer and, on
// over, the mark it would write. It writes no mark and no ledger entry, and
// removes any mark dated since the call began. The caller holds the
// instance's lock.
func (s *OverSeam) Ask(ctx context.Context, instancePath string, sessionIDs []string) overResult {
	r := s.question(ctx, instancePath, sessionIDs)
	if r.Answer == OverYes {
		s.buildMark(ctx, &r, instancePath, sessionIDs, removal.WriterOver)
	}
	s.cleanUp(&r, instancePath)
	return r
}

// act runs the command for the instance and, on over, writes the mark with
// its ledger entry. After any other answer it removes a mark dated since
// the call began. The caller holds the instance's lock.
func (s *OverSeam) Act(ctx context.Context, instancePath string, sessionIDs []string) overResult {
	r := s.question(ctx, instancePath, sessionIDs)
	if r.Answer != OverYes {
		s.cleanUp(&r, instancePath)
		return r
	}
	if !s.buildMark(ctx, &r, instancePath, sessionIDs, removal.WriterOver) {
		// No mark can be written, so none written during the call stands.
		s.cleanUp(&r, instancePath)
		return r
	}
	if err := removal.WriteMark(s.Ledger, instancePath, *r.Mark); err != nil {
		r.MarkErr = "the mark could not be written: " + err.Error()
		s.cleanUp(&r, instancePath)
		return r
	}
	r.MarkWritten = true
	return r
}

// buildMark fills r.Mark with the mark an over answer writes, reading the
// instance's branches for its basis. It reports whether it could.
func (s *OverSeam) buildMark(ctx context.Context, r *overResult, instancePath string, sessionIDs []string, writer removal.LedgerWriter) bool {
	if s.Branches == nil {
		r.MarkErr = "the branches could not be read: git can't be run for this pass"
		return false
	}
	branches, err := s.Branches(ctx, instancePath)
	if err != nil {
		r.MarkErr = "the branches could not be read: " + err.Error()
		return false
	}
	m, err := removal.NewMark(instancePath, writer, s.Version, ValidSessionIDs(sessionIDs), branches, time.Now())
	if err != nil {
		r.MarkErr = "the mark could not be built: " + err.Error()
		return false
	}
	r.Mark = &m
	return true
}

// cleanUp removes a mark dated since the call began.
func (s *OverSeam) cleanUp(r *overResult, instancePath string) {
	if r.AskedAt.IsZero() {
		return
	}
	removed, _ := removal.RemoveMarkWrittenSince(s.Ledger, instancePath, r.AskedAt)
	r.RemovedMark = removed
}

// question runs the command once, within its timeout capped by the pass's
// deadline.
func (s *OverSeam) question(ctx context.Context, instancePath string, sessionIDs []string) overResult {
	timeout := s.Cfg.TimeoutDuration()
	if !s.Deadline.IsZero() {
		left := time.Until(s.Deadline)
		if left <= 0 {
			return overResult{Exit: -1, Note: "the pass's time ran out before the over command could ask"}
		}
		if left < timeout {
			timeout = left
		}
	}
	if ctx.Err() != nil {
		return overResult{Exit: -1, Note: "the pass's time ran out before the over command could ask"}
	}
	return s.exec(callerOf(ctx), strings.TrimSpace(s.Cfg.Command), timeout, instancePath, sessionIDs)
}

// exec runs command under sh -c from the workspace root, in its own process
// group, with stdin at /dev/null and the fixed environment. On the deadline,
// and when the caller's context ends, the group gets SIGTERM, then SIGKILL
// OverKillWait later. Once the run is over, anything left in the group is
// killed.
func (s *OverSeam) exec(caller context.Context, command string, timeout time.Duration, instancePath string, sessionIDs []string) overResult {
	r := overResult{Exit: -1, AskedAt: time.Now()}
	out := &TailBuffer{Max: maxRemovalGateOutputBytes}
	cmd := exec.Command(OnReapShell, "-c", command)
	cmd.Dir = s.WorkspaceRoot
	cmd.Env = overEnv(s.Cfg.Env, instancePath, sessionIDs)
	scrubbed := childoutput.NewWriter(childoutput.Handed(context.Background(), cmd), out)
	cmd.Stdout = scrubbed
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = OverKillWait
	if err := cmd.Start(); err != nil {
		r.Note = "the over command could not start: " + ScrubGateText(err.Error(), MaxOverReasonChars)
		return r
	}
	pgid := cmd.Process.Pid
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var err error
	stopped := "" // why niwa ended the run, empty when it ended by itself
	stop := func(why string) {
		stopped = why
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case err = <-done:
		case <-time.After(OverKillWait):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			err = <-done
		}
	}
	select {
	case err = <-done:
	case <-timer.C:
		stop(fmt.Sprintf("the over command timed out after %s", timeout))
	case <-caller.Done():
		stop("the over command was stopped because its caller gave up on the answer")
	}
	// Whatever the command left running in its group goes with it.
	_ = syscall.Kill(-pgid, syscall.SIGKILL)

	scrubbed.Close()
	if line := LastLine(out.String()); line != "" {
		r.Reason = ScrubGateText(line, MaxOverReasonChars)
	}
	st := cmd.ProcessState
	switch {
	case stopped != "":
		r.Note = stopped
	case st == nil:
		r.Note = "the over command could not be waited for: " + ScrubGateText(fmt.Sprint(err), MaxOverReasonChars)
	case !st.Exited():
		r.Note = "the over command was killed by a signal"
	default:
		r.Exit = st.ExitCode()
		switch r.Exit {
		case 0:
			r.Answer = OverYes
		case 1:
			r.Answer = OverNo
		default:
			r.Note = fmt.Sprintf("the over command exited with status %d", r.Exit)
		}
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) && r.Answer != OverUnknown {
		// An exit status came back, so the wait's error is the status.
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			r.Answer, r.Note = OverUnknown, "the over command could not be waited for: "+ScrubGateText(err.Error(), MaxOverReasonChars)
		}
	}
	return r
}

// overEnv is the over command's whole environment: PATH and HOME from
// niwa's, NIWA_REMOVE_PATH, NIWA_SESSION_IDS and NIWA_VERSION, and each name
// the workspace lists that is set in niwa's environment. NIWA_SESSION_IDS
// carries only well-formed session ids, space-separated. NIWA_VERSION is this
// niwa's own version, never a value from its environment.
func overEnv(declared []string, path string, sessionIDs []string) []string {
	var env []string
	seen := map[string]bool{}
	add := func(name, value string) {
		if seen[name] || strings.ContainsRune(value, 0) {
			return
		}
		seen[name] = true
		env = append(env, name+"="+value)
	}
	for _, name := range []string{"PATH", "HOME"} {
		if v, ok := os.LookupEnv(name); ok {
			add(name, v)
		}
	}
	add("NIWA_REMOVE_PATH", path)
	add("NIWA_SESSION_IDS", strings.Join(ValidSessionIDs(sessionIDs), " "))
	add("NIWA_VERSION", enginebase.Version())
	for _, name := range declared {
		if v, ok := enginebase.LookupChildEnv(name); ok {
			add(name, v)
		}
	}
	return env
}

// ValidSessionIDs keeps the well-formed session ids of ids, in order.
func ValidSessionIDs(ids []string) []string {
	out := []string{}
	for _, id := range ids {
		if workspace.ValidSessionID(id) {
			out = append(out, id)
		}
	}
	return out
}
