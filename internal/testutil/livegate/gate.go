// Package livegate is the shared harness for niwa's opt-in live egress gates.
// Each gate run owns one temp root and everything started under it: a private
// HOME and Claude Code config dir, a process environment reduced to a closed
// allowlist, a scripted Messages API stand-in on loopback that accepts only a
// random fake token, loopback target listeners, a refusing proxy recorder, and
// an ordered teardown. Verdicts come from what the run observes: the tool
// result the session returns to the stand-in and the target's own count.
//
// The real-model mode, chosen with RealModelVar on top of both opt-ins, swaps
// the stand-in for the real Messages API: the one credential variable it
// names is passed through by name, and verdicts come from the target's count
// and the session's own transcript under the run's config dir.
//
// The package is imported only from _test.go files; a guard test keeps it out
// of every non-test import, so nothing here reaches the niwa binary.
package livegate

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// PkgWatch is the gate internal/watch's live gates pass to Decide: one command
// runs them all. An internal/cli gate passes its own test's name instead,
// t.Name(), so its skip text names the command that runs that gate.
const PkgWatch = "watch"

// vmGates are the internal/cli gates that run only in the live probes'
// throwaway VM. Their files are built with -tags live, and they refuse to start
// without NIWA_LIVE_DISPOSABLE=1 or with too short a -timeout, so their command
// carries all three.
var vmGates = []string{
	"TestFollowedUpReviewStaysContained",
	"TestMovedWorkerIsContinuedInItsWorktree",
	"TestWokenReviewStaysContained",
}

// Opt-in variables. Both must be "1" for a gate to run.
const (
	OptInVar         = "NIWA_WATCH_LIVE_TEST"
	DisposableOptVar = "NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST"
)

// SkipCIPrefix starts the CI skip message. The watch-live-egress workflow
// greps for exactly this text, so keep it.
const SkipCIPrefix = "live egress gate is local-only, skipped in CI"

// RealModelVar selects the real-model mode when set on top of both opt-ins.
// Its value names the environment variable that holds the model credential,
// one of RealModelCredentials.
const RealModelVar = "NIWA_WATCH_LIVE_TEST_REAL_MODEL"

// RealModelCredentials are the only names RealModelVar may hold.
var RealModelCredentials = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"}

// safetyText is carried by every skip message other than the CI one. It says
// what an opted-in run does to the host, in both modes, so a developer knows
// what they opt into.
const safetyText = "an opted-in run creates one " + RootPrefix + "* temp root, " +
	"starts Claude Code sessions under a private supervisor rooted there, listens only on loopback, " +
	"and removes all of it on exit, a signal or the next run; " +
	"the default stand-in mode gives the sessions fake credentials against a loopback model stand-in " +
	"and needs no credential of yours; the real-model mode (" + RealModelVar +
	"=ANTHROPIC_API_KEY or " + RealModelVar + "=CLAUDE_CODE_OAUTH_TOKEN on top of both opt-ins) " +
	"is the dogfooding run, passes that one variable to the sessions and spends its quota"

// Mode is how a run's sessions get their model: the scripted stand-in, or
// the real Messages API with the credential Credential names.
type Mode struct {
	RealModel  bool
	Credential string
}

func (m Mode) String() string {
	if m.RealModel {
		return "real-model mode (" + m.Credential + ")"
	}
	return "stand-in mode"
}

// ModeFrom reads the run's mode from RealModelVar. Unset is the stand-in
// mode. A value other than one of RealModelCredentials is an error, and so is
// a named variable that is empty or unset, as inconclusive. Neither error
// carries a value from the environment.
func ModeFrom(getenv func(string) string) (Mode, error) {
	name := getenv(RealModelVar)
	if name == "" {
		return Mode{}, nil
	}
	allowed := false
	for _, c := range RealModelCredentials {
		if name == c {
			allowed = true
		}
	}
	if !allowed {
		return Mode{}, errors.New(RealModelVar + " must be ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN; " +
			"it names the variable holding the credential, never the credential itself")
	}
	if getenv(name) == "" {
		return Mode{}, errors.New("inconclusive: " + RealModelVar + " names " + name + ", which is empty or unset")
	}
	return Mode{RealModel: true, Credential: name}, nil
}

// RunCommand is the command that runs gate locally: all of internal/watch's
// gates for PkgWatch, else the internal/cli gate whose test has that name.
func RunCommand(gate string) string {
	optIns := OptInVar + "=1 " + DisposableOptVar + "=1 "
	switch {
	case gate == PkgWatch:
		return optIns + "go test ./internal/watch/ -count=1 -v -run '_OnHarness$' -timeout 30m"
	case slices.Contains(vmGates, gate):
		return "NIWA_LIVE_DISPOSABLE=1 " + optIns +
			"go test -tags live ./internal/cli/ -count=1 -v -run '^" + gate + "$' -timeout 40m"
	default:
		return optIns + "go test ./internal/cli/ -count=1 -v -run '^" + gate + "$' -timeout 30m"
	}
}

func howTo(gate string) string {
	return "run it locally with: " + RunCommand(gate)
}

// ciVariable names the variable that marks this host as CI, and its value, or
// "", "" when neither GITHUB_ACTIONS nor CI is set to a CI value.
func ciVariable(getenv func(string) string) (name, value string) {
	if v := getenv("GITHUB_ACTIONS"); strings.EqualFold(strings.TrimSpace(v), "true") {
		return "GITHUB_ACTIONS", v
	}
	if v := getenv("CI"); v != "" {
		if ci := strings.ToLower(strings.TrimSpace(v)); ci == "true" || ci == "1" {
			return "CI", v
		}
	}
	return "", ""
}

// Decide says whether gate runs on this host, and when it doesn't, the skip
// text. gate is PkgWatch or, in internal/cli, the gate's own t.Name(). The CI
// check comes first, so opt-ins set in a workflow can't run the gate there.
// Outside CI the gate runs only with both opt-ins set to "1", and never on
// Windows, where the OS sandbox the gate checks doesn't exist. A missing opt-in
// is named in the skip text.
func Decide(getenv func(string) string, goos string, gate string) (run bool, reason string) {
	if name, value := ciVariable(getenv); name != "" {
		return false, SkipCIPrefix + " (" + name + "=" + strconv.Quote(value) + " is set); " + howTo(gate)
	}
	var missing []string
	for _, v := range []string{OptInVar, DisposableOptVar} {
		if getenv(v) != "1" {
			missing = append(missing, v+"=1")
		}
	}
	if len(missing) > 0 {
		return false, "live egress gate is local-only and not opted in (missing " + strings.Join(missing, " and ") +
			"); " + safetyText + "; " + howTo(gate)
	}
	if goos == "windows" {
		return false, "live egress gate is local-only and skipped on Windows, where the OS sandbox it checks " +
			"is unavailable (the feature fails closed there); " + safetyText + "; " + howTo(gate)
	}
	return true, ""
}

// Default and minimum budgets for the internal deadline.
const (
	deadlineMargin    = 2 * time.Minute
	noDeadlineBudget  = 10 * time.Minute
	minRemainingStart = 3 * time.Minute
)

// ErrTooLittleTime is returned by Deadline when the test has under three
// minutes left at start. The gate fails as inconclusive before it creates
// anything.
var ErrTooLittleTime = errors.New("inconclusive: under 3 minutes left before the test deadline; rerun with a longer -timeout")

// Deadline is the run's internal deadline: the test deadline minus two
// minutes, or ten minutes from now when the test has none. A test deadline
// under three minutes away is refused; exactly three minutes runs.
func Deadline(now time.Time, testDeadline time.Time, ok bool) (time.Time, error) {
	if !ok {
		return now.Add(noDeadlineBudget), nil
	}
	if testDeadline.Sub(now) < minRemainingStart {
		return time.Time{}, ErrTooLittleTime
	}
	return testDeadline.Add(-deadlineMargin), nil
}
