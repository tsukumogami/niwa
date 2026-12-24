package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Clock is the time install's proof and remove's lock wait read, so tests
// can run both without sleeping.
type Clock interface {
	Now() time.Time
	Sleep(time.Duration)
}

// RealClock is the wall clock.
type RealClock struct{}

func (RealClock) Now() time.Time        { return time.Now() }
func (RealClock) Sleep(d time.Duration) { time.Sleep(d) }

// ProofWait is how long install waits for the proof pass's outcome record.
const ProofWait = 90 * time.Second

// proofPoll is how often install reads the outcome record while it waits.
const proofPoll = time.Second

// Verdict is what the proof pass showed.
type Verdict string

const (
	// VerdictOK is a pass that completed.
	VerdictOK Verdict = "ok"
	// VerdictWaiting is a pass that found Claude Code not running (exit 75).
	VerdictWaiting Verdict = "waiting"
	// VerdictFailed is a pass that failed, a preflight exit 78 included.
	VerdictFailed Verdict = "failed"
	// VerdictNone is no new outcome record within ProofWait: a pass already
	// held the lock, or the proof pass is still running.
	VerdictNone Verdict = "none"
	// VerdictSkipped is an install told not to run the proof pass.
	VerdictSkipped Verdict = "skipped"
)

// InstallResult is how an install's proof came out.
type InstallResult struct {
	Verdict Verdict
	// Status is the proof pass's outcome record; nil for VerdictNone and
	// VerdictSkipped.
	Status *watch.PassStatus
}

// Installer runs the install sequence for one driver: note the time, Load,
// Prove, wait for an outcome record that started at or after the noted time,
// then Arm, or roll back with Unload and the record files. SkipProof leaves
// out Prove and the wait. The caller has
// already written the install record (the cron proof pass reads it) and,
// for a driver with a log, created the log.
type Installer struct {
	Driver Driver
	Clock  Clock
	// ReadStatus reads the workspace's outcome record; nil when there is
	// none yet.
	ReadStatus func() (*watch.PassStatus, error)
	// Wait overrides ProofWait when positive.
	Wait time.Duration
	// SkipProof arms without Prove and without a wait, for a proof pass the
	// caller knows would be refused. It isn't for launchd, where Load starts
	// the proof pass.
	SkipProof bool
}

// ProofFailedError is a proof whose outcome ReadStatus gave as failed: a
// watch pass's record, or the login item's exit code from launchd. A login
// item that fails under systemd or cron fails inside Prove, so it comes back
// as Prove's own error. Install has rolled back either way.
type ProofFailedError struct {
	Status *watch.PassStatus
	// run is what the job calls its proof.
	run string
}

func (e *ProofFailedError) Error() string {
	msg := "the " + e.run + " failed"
	if e.Status != nil && e.Status.Error != "" {
		msg += ": " + watch.SanitizeErrorLine(e.Status.Error)
	}
	return msg
}

// Install runs the sequence. On any error, a failed proof included, it has
// rolled back: Unload, then the record files the key names. A rollback that
// itself fails is joined to the error.
func (in Installer) Install(ctx context.Context, spec Spec) (InstallResult, error) {
	clock := in.Clock
	if clock == nil {
		clock = RealClock{}
	}
	// Noted before Load: on launchd Load itself starts the proof pass, and
	// an outcome record from before this install must never count.
	since := clock.Now()
	if err := in.Driver.Load(ctx, spec); err != nil {
		return InstallResult{}, in.rollback(ctx, spec, fmt.Errorf("loading the %s unit: %w", in.Driver.Name(), err))
	}
	res := InstallResult{Verdict: VerdictSkipped}
	if !in.SkipProof {
		if err := in.Driver.Prove(ctx, spec); err != nil {
			return InstallResult{}, in.rollback(ctx, spec, fmt.Errorf("starting the %s: %w", spec.firstRun(), err))
		}
		res = in.waitForVerdict(clock, since)
	}
	if res.Verdict == VerdictFailed {
		return res, in.rollback(ctx, spec, &ProofFailedError{Status: res.Status, run: spec.firstRun()})
	}
	if err := in.Driver.Arm(ctx, spec); err != nil {
		return res, in.rollback(ctx, spec, fmt.Errorf("arming the %s %s: %w", in.Driver.Name(), spec.noun(), err))
	}
	return res, nil
}

// waitForVerdict reads the outcome record until one whose last_start is at
// or after since appears, or the wait runs out.
func (in Installer) waitForVerdict(clock Clock, since time.Time) InstallResult {
	wait := in.Wait
	if wait <= 0 {
		wait = ProofWait
	}
	for {
		if st, err := in.ReadStatus(); err == nil && st != nil && !st.LastStart.Before(since) {
			switch st.Outcome {
			case watch.OutcomeOK:
				return InstallResult{Verdict: VerdictOK, Status: st}
			case watch.OutcomeWaiting:
				return InstallResult{Verdict: VerdictWaiting, Status: st}
			default:
				return InstallResult{Verdict: VerdictFailed, Status: st}
			}
		}
		if clock.Now().Sub(since) >= wait {
			return InstallResult{Verdict: VerdictNone}
		}
		clock.Sleep(proofPoll)
	}
}

// rollback undoes what install did, so a re-run trips on nothing: the
// driver's Unload, then the install record, the log and the outcome record.
// crontab.bak stays.
func (in Installer) rollback(ctx context.Context, spec Spec, cause error) error {
	var errs []error
	if err := in.Driver.Unload(ctx, spec); err != nil {
		errs = append(errs, fmt.Errorf("removing the unit: %w", err))
	}
	if err := spec.removeRecordFiles(); err != nil {
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return cause
	}
	return fmt.Errorf("%w (and the rollback left something behind: %v)", cause, errors.Join(errs...))
}
