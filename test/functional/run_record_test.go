package functional

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/cucumber/godog"
)

// The run record is how the suite tells "passed" apart from "didn't run".
//
// godog without Strict lets an undefined or pending step through, and even
// with Strict it counts a skipped scenario as passed. TestFeatures turns
// Strict on, so undefined and pending steps fail the scenario that holds them,
// and feeds a runRecord from godog's scenario Before hook and step After hook.
// After the suite returns, the record prints the exemption record -- one line
// per live-agent scenario saying whether it ran -- and returns the problems
// the run must fail on, each naming its scenario.

// exemption is a scenario allowed not to run on a host that lacks what it
// needs. Feature is the path as godog reports it in Scenario.Uri; Reason says
// what the scenario needs, then "runs in:" and the CI job that runs it, or
// "none".
type exemption struct {
	Feature  string
	Scenario string
	Reason   string
}

// exemptions is the exact list of scenarios that may skip because a live agent
// is missing. Their gates skip with a reason rather than going pending, so
// Strict never trips on them; the list exists so every run prints what became
// of each one. TestExemptionsHoldExactlyFive pins its length: adding a sixth
// is a decision, not a convenience.
var exemptions = []exemption{
	{
		Feature:  "features/codex-agent.feature",
		Scenario: "a live Codex session writes a file on its first attempt",
		Reason:   "needs the codex CLI, a Codex login and unprivileged user namespaces; runs in: none",
	},
	{
		Feature:  "features/codex-agent.feature",
		Scenario: "a live interactive Codex session starts clean from the root and from a nested directory",
		Reason:   "needs the codex CLI and a Codex login; runs in: none",
	},
	{
		Feature:  "features/codex-agent.feature",
		Scenario: "a live Codex session at the instance root resolves the skills delivered there",
		Reason:   "needs the codex CLI; runs in: none",
	},
	{
		Feature:  "features/codex-agent.feature",
		Scenario: "a dispatched Codex worker keeps its granted posture across a resume",
		Reason:   "needs a codex CLI recent enough to record turn postures; runs in: none",
	},
	{
		Feature:  "features/workspace-imports.feature",
		Scenario: "claude sees workspace context from workspace root but not from sub-repo",
		Reason:   "needs the claude CLI, and ANTHROPIC_API_KEY in CI; runs in: Claude integration tests",
	},
}

// skipBecause is how a step skips its scenario: godog.ErrSkip wrapped with a
// reason the run record keeps. Pass a string literal that says what's missing,
// never a probe's output or an environment value, since the reason is printed.
func skipBecause(reason string) error {
	return fmt.Errorf("%s: %w", reason, godog.ErrSkip)
}

// outcome is how a scenario ended, ordered so a larger value is worse. Outline
// rows share a scenario key, and the worst row decides what the record shows.
type outcome int

const (
	outcomePassed outcome = iota
	outcomeSkipped
	outcomePending
	outcomeUndefined
	outcomeFailed
)

// scenarioRecord is what the record knows about one scenario key. reasons
// holds the distinct texts of the skip, pending or undefined steps that
// decided it; a failed step's error is never kept.
type scenarioRecord struct {
	outcome outcome
	reasons []string
}

// runRecord collects every selected scenario's outcome. Build it with
// newRunRecord so tests can pass their own exemption table.
type runRecord struct {
	exemptions []exemption

	mu        sync.Mutex
	order     []string // scenario keys in the order first seen
	scenarios map[string]*scenarioRecord
}

func newRunRecord(ex []exemption) *runRecord {
	return &runRecord{exemptions: ex, scenarios: map[string]*scenarioRecord{}}
}

func scenarioKey(feature, scenario string) string {
	return feature + "\x00" + scenario
}

// runRecordScenarioKey carries the scenario key from the Before hook to the
// step After hook, which godog gives the step but not its scenario.
type runRecordScenarioKey struct{}

// runRecordDecided marks a scenario run (one pickle) whose outcome is already
// set. godog reports every step after the first non-passing one as skipped
// with no error, so only the first non-passing step may decide; the flag lives
// in the pickle's context so one outline row can't settle another.
type runRecordDecided struct{ done bool }

// hooks registers the record's Before and step After hooks. TestFeatures
// calls it first in the scenario initializer, so a scenario whose other
// Before hooks fail is still counted.
func (r *runRecord) hooks(sc *godog.ScenarioContext) {
	sc.Before(func(ctx context.Context, s *godog.Scenario) (context.Context, error) {
		key := scenarioKey(s.Uri, s.Name)
		r.mu.Lock()
		if _, ok := r.scenarios[key]; !ok {
			r.scenarios[key] = &scenarioRecord{outcome: outcomePassed}
			r.order = append(r.order, key)
		}
		r.mu.Unlock()
		ctx = context.WithValue(ctx, runRecordScenarioKey{}, key)
		return context.WithValue(ctx, runRecordDecided{}, &runRecordDecided{}), nil
	})
	sc.StepContext().After(func(ctx context.Context, st *godog.Step, status godog.StepResultStatus, err error) (context.Context, error) {
		key, _ := ctx.Value(runRecordScenarioKey{}).(string)
		decided, _ := ctx.Value(runRecordDecided{}).(*runRecordDecided)
		if key == "" || decided == nil || decided.done || status == godog.StepPassed {
			return ctx, err
		}
		decided.done = true
		var o outcome
		var reason string
		switch status {
		case godog.StepSkipped:
			o = outcomeSkipped
			reason = skipReason(err)
		case godog.StepPending:
			o = outcomePending
			reason = "pending step: " + st.Text
		case godog.StepUndefined:
			o = outcomeUndefined
			reason = "undefined step: " + st.Text
		default:
			o = outcomeFailed
		}
		r.record(key, o, reason)
		return ctx, err
	})
}

// skipReason is the text a skipBecause error carries before godog's own
// suffix, or a fixed note when the skip gave none.
func skipReason(err error) string {
	if err == nil {
		return "skipped without a reason"
	}
	msg := err.Error()
	suffix := ": " + godog.ErrSkip.Error()
	if errors.Is(err, godog.ErrSkip) && strings.HasSuffix(msg, suffix) {
		return strings.TrimSuffix(msg, suffix)
	}
	if msg == godog.ErrSkip.Error() {
		return "skipped without a reason"
	}
	return msg
}

func (r *runRecord) record(key string, o outcome, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sr, ok := r.scenarios[key]
	if !ok {
		sr = &scenarioRecord{}
		r.scenarios[key] = sr
		r.order = append(r.order, key)
	}
	if o > sr.outcome {
		sr.outcome = o
	}
	if reason == "" {
		return
	}
	for _, have := range sr.reasons {
		if have == reason {
			return
		}
	}
	sr.reasons = append(sr.reasons, reason)
}

// lookup returns what the record holds for a scenario, if it was selected.
func (r *runRecord) lookup(feature, scenario string) (scenarioRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sr, ok := r.scenarios[scenarioKey(feature, scenario)]
	if !ok {
		return scenarioRecord{}, false
	}
	return scenarioRecord{outcome: sr.outcome, reasons: append([]string(nil), sr.reasons...)}, true
}

// exemptStatus is the status word an exemption line prints, one of ran,
// pending, skipped or not selected. A scenario that passed or failed ran;
// godog reports the failure itself. An undefined step prints as pending: its
// step has no code yet either way, and report names it as a problem anyway.
func exemptStatus(sr scenarioRecord, selected bool) string {
	if !selected {
		return "not selected"
	}
	switch sr.outcome {
	case outcomeSkipped:
		return "skipped"
	case outcomePending, outcomeUndefined:
		return "pending"
	default:
		return "ran"
	}
}

// report prints the exemption record to w and returns the problems that fail
// the run: any undefined step, and a pending step in a scenario that isn't
// exempt. Strict already fails those scenarios through godog; the problems
// name them once more after the suite, where a long log is read.
func (r *runRecord) report(w io.Writer) []string {
	exempt := map[string]bool{}
	for _, e := range r.exemptions {
		exempt[scenarioKey(e.Feature, e.Scenario)] = true
		sr, ok := r.lookup(e.Feature, e.Scenario)
		fmt.Fprintf(w, "exempt: %s: %q: %s: %s\n", e.Feature, e.Scenario, exemptStatus(sr, ok), e.Reason)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	var problems []string
	for _, key := range r.order {
		sr := r.scenarios[key]
		feature, scenario, _ := strings.Cut(key, "\x00")
		switch {
		case sr.outcome == outcomeUndefined:
			problems = append(problems, fmt.Sprintf("undefined scenario: %s: %q: %s", feature, scenario, strings.Join(sr.reasons, "; ")))
		case sr.outcome == outcomePending && !exempt[key]:
			problems = append(problems, fmt.Sprintf("pending scenario: %s: %q: %s", feature, scenario, strings.Join(sr.reasons, "; ")))
		}
	}
	return problems
}

// TestExemptionsHoldExactlyFive pins the exemption table to the five
// live-agent scenarios. A sixth entry would let one more scenario not run
// without anyone deciding it should; change this number only with that
// decision.
func TestExemptionsHoldExactlyFive(t *testing.T) {
	if len(exemptions) != 5 {
		t.Fatalf("exemptions holds %d entries, want exactly 5", len(exemptions))
	}
	seen := map[string]bool{}
	for _, e := range exemptions {
		key := scenarioKey(e.Feature, e.Scenario)
		if seen[key] {
			t.Errorf("duplicate exemption: %s: %q", e.Feature, e.Scenario)
		}
		seen[key] = true
		need, runsIn, ok := strings.Cut(e.Reason, "; runs in: ")
		if !ok || strings.TrimSpace(need) == "" || strings.TrimSpace(runsIn) == "" {
			t.Errorf("exemption %s: %q: reason %q must say what it needs, then \"; runs in: <job or none>\"", e.Feature, e.Scenario, e.Reason)
		}
	}
}

func TestRunRecordReport(t *testing.T) {
	table := []exemption{
		{Feature: "features/a.feature", Scenario: "exempt skipped", Reason: "needs x; runs in: none"},
		{Feature: "features/a.feature", Scenario: "exempt ran", Reason: "needs y; runs in: Job"},
		{Feature: "features/a.feature", Scenario: "exempt pending", Reason: "needs z; runs in: none"},
		{Feature: "features/a.feature", Scenario: "exempt absent", Reason: "needs w; runs in: none"},
		{Feature: "features/a.feature", Scenario: "exempt undefined", Reason: "needs v; runs in: none"},
	}
	r := newRunRecord(table)
	r.record(scenarioKey("features/a.feature", "exempt undefined"), outcomeUndefined, "undefined step: v")
	r.record(scenarioKey("features/a.feature", "exempt skipped"), outcomeSkipped, "no x here")
	r.record(scenarioKey("features/a.feature", "exempt ran"), outcomePassed, "")
	r.record(scenarioKey("features/a.feature", "exempt pending"), outcomePending, "pending step: z")
	r.record(scenarioKey("features/b.feature", "plain pass"), outcomePassed, "")
	r.record(scenarioKey("features/b.feature", "plain pending"), outcomePending, "pending step: p")
	r.record(scenarioKey("features/b.feature", "plain undefined"), outcomeUndefined, "undefined step: u")
	// Two outline rows share a key: the worse row decides.
	r.record(scenarioKey("features/b.feature", "outline"), outcomePassed, "")
	r.record(scenarioKey("features/b.feature", "outline"), outcomePending, "pending step: row two")
	r.record(scenarioKey("features/b.feature", "outline"), outcomeSkipped, "row three skipped")

	var out bytes.Buffer
	problems := r.report(&out)

	wantLines := []string{
		`exempt: features/a.feature: "exempt skipped": skipped: needs x; runs in: none`,
		`exempt: features/a.feature: "exempt ran": ran: needs y; runs in: Job`,
		`exempt: features/a.feature: "exempt pending": pending: needs z; runs in: none`,
		`exempt: features/a.feature: "exempt absent": not selected: needs w; runs in: none`,
		`exempt: features/a.feature: "exempt undefined": pending: needs v; runs in: none`,
	}
	if got := strings.Split(strings.TrimRight(out.String(), "\n"), "\n"); strings.Join(got, "\n") != strings.Join(wantLines, "\n") {
		t.Errorf("exemption record:\n%s\nwant:\n%s", out.String(), strings.Join(wantLines, "\n"))
	}

	wantProblems := []string{
		`undefined scenario: features/a.feature: "exempt undefined": undefined step: v`,
		`pending scenario: features/b.feature: "plain pending": pending step: p`,
		`undefined scenario: features/b.feature: "plain undefined": undefined step: u`,
		`pending scenario: features/b.feature: "outline": pending step: row two; row three skipped`,
	}
	if strings.Join(problems, "\n") != strings.Join(wantProblems, "\n") {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(problems, "\n"), strings.Join(wantProblems, "\n"))
	}
}

func TestSkipReason(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{skipBecause("no hdiutil on this host"), "no hdiutil on this host"},
		{godog.ErrSkip, "skipped without a reason"},
		{nil, "skipped without a reason"},
	}
	for _, c := range cases {
		if got := skipReason(c.err); got != c.want {
			t.Errorf("skipReason(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

// runRecordCanaryFeature has one scenario of each kind the record must tell
// apart. The steps are defined in TestRunRecordCanary.
const runRecordCanaryFeature = `Feature: run record canary

  Scenario: canary passes
    Given the canary step passes

  Scenario: canary goes pending
    Given the canary step passes
    And the canary step is pending
    And the canary step passes

  Scenario: canary skips
    Given the canary step skips
    And the canary step passes
`

// TestRunRecordCanary runs a small feature through godog with the record's
// real hooks, the way TestFeatures does. It is the guard on what the record
// assumes about godog: that the Before hook sees every scenario, and that the
// step After hook sees a pending step and a skip together with the skip's
// error. If a godog upgrade changes either, this fails instead of the record
// quietly reporting every scenario as passed.
func TestRunRecordCanary(t *testing.T) {
	const feature = "canary.feature"
	r := newRunRecord(nil)
	var godogOut bytes.Buffer
	suite := godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			r.hooks(sc)
			sc.Step(`^the canary step passes$`, func() error { return nil })
			sc.Step(`^the canary step is pending$`, func() error { return godog.ErrPending })
			sc.Step(`^the canary step skips$`, func() error { return skipBecause("the canary needs nothing it has") })
		},
		Options: &godog.Options{
			Format:          "progress",
			Output:          &godogOut,
			Strict:          true,
			FeatureContents: []godog.Feature{{Name: feature, Contents: []byte(runRecordCanaryFeature)}},
		},
	}
	if code := suite.Run(); code == 0 {
		t.Errorf("a strict run with a pending scenario returned 0; godog output:\n%s", godogOut.String())
	}

	if sr, ok := r.lookup(feature, "canary passes"); !ok || sr.outcome != outcomePassed {
		t.Errorf("canary passes: selected=%v outcome=%v, want passed", ok, sr.outcome)
	}
	sr, ok := r.lookup(feature, "canary skips")
	if !ok || sr.outcome != outcomeSkipped || strings.Join(sr.reasons, "; ") != "the canary needs nothing it has" {
		t.Errorf("canary skips: selected=%v outcome=%v reasons=%q, want skipped with its reason", ok, sr.outcome, sr.reasons)
	} else {
		t.Logf("skip reason the record kept: %s", sr.reasons[0])
	}

	var out bytes.Buffer
	problems := r.report(&out)
	want := `pending scenario: canary.feature: "canary goes pending": pending step: the canary step is pending`
	if len(problems) != 1 || problems[0] != want {
		t.Errorf("problems = %q, want exactly %q", problems, want)
	}
	for _, p := range problems {
		t.Logf("problem line: %s", p)
	}
}
