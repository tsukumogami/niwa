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
// per live-agent scenario saying whether it ran -- and the skip record -- one
// line per reason any other scenario skipped for -- and returns the problems
// the run must fail on, each naming its scenario.

// exemption is a scenario allowed not to run on a host that lacks what it
// needs. Feature is the path as godog reports it in Scenario.Uri; Reason says
// what the scenario needs, then "runs in:" and the CI job that runs it, or
// "none". RequiredEnv, when set, names a variable that a command meant to run
// the scenario sets to say it must run: with the variable set, anything but
// "ran" fails the run. make test-functional-claude-integration, a hand-run
// target, sets the one in use.
type exemption struct {
	Feature     string
	Scenario    string
	Reason      string
	RequiredEnv string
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
		Feature:     "features/workspace-imports.feature",
		Scenario:    "claude sees workspace context from workspace root but not from sub-repo",
		Reason:      "needs the claude CLI and a Claude login or API key; runs in: none",
		RequiredEnv: "NIWA_TEST_REQUIRE_CLAUDE",
	},
}

// expectedSkip declares that a scenario that isn't exempt may skip on one
// operating system, for one reason. A skip matches only when the feature, the
// scenario, the GOOS and the reason text all match, so a different skip
// inside a declared scenario is still undeclared. Outline rows are keyed by
// the row's scenario name, with the example's values filled in.
type expectedSkip struct {
	Feature  string
	Scenario string
	GOOS     string
	Reason   string
}

// expectedSkips is every skip the Linux CI job and the macOS CI shards may
// see. In CI, a skip that no entry declares fails the run, so a gate that
// starts skipping where it used to run can't pass quietly. A full-suite run
// fails on an entry whose scenario no longer exists.
var expectedSkips = []expectedSkip{
	// The cron and systemd drivers are Linux's; macOS refuses install.
	{
		Feature:  "features/watch-schedule.feature",
		Scenario: "install with cron against a fake crontab, then status and remove",
		GOOS:     "darwin",
		Reason:   "the cron scheduler driver runs only on linux",
	},
	{
		Feature:  "features/watch-schedule.feature",
		Scenario: "install refuses when Claude Code gives no readable version, and leaves the crontab as it was",
		GOOS:     "darwin",
		Reason:   "the cron scheduler driver runs only on linux",
	},
	{
		Feature:  "features/observe-at-login.feature",
		Scenario: "on, status and off with cron, beside a watch schedule",
		GOOS:     "darwin",
		Reason:   "the cron scheduler driver runs only on linux",
	},
	// Without the stand-in crontab a broken refusal would install a real
	// launch agent; TestAtLogin_OnAndOffRefuseAnAgentSession runs on macOS.
	{
		Feature:  "features/observe-at-login.feature",
		Scenario: "a dispatched session can't turn the login item on or off",
		GOOS:     "darwin",
		Reason:   "the cron scheduler driver runs only on linux",
	},
	// macOS ships no timeout command; the background-job row covers the bound.
	{
		Feature:  "features/authority-gate-contract.feature",
		Scenario: "a lookup that hangs is cut off at the gate's bound by timeout",
		GOOS:     "darwin",
		Reason:   "no timeout command on this host",
	},
	// The CI runners' git is 2.45 or later; the unit tests fake an older one.
	{
		Feature:  "features/reap-config-refusal.feature",
		Scenario: "a partial clone keeps the unit on a git older than 2.45",
		GOOS:     "linux",
		Reason:   "this host's git honors GIT_NO_LAZY_FETCH, so the partial-clone keep doesn't apply",
	},
	{
		Feature:  "features/reap-config-refusal.feature",
		Scenario: "a partial clone keeps the unit on a git older than 2.45",
		GOOS:     "darwin",
		Reason:   "this host's git honors GIT_NO_LAZY_FETCH, so the partial-clone keep doesn't apply",
	},
	// CI doesn't run as root; the unit tests cover ownership through fakes.
	{
		Feature:  "features/reap-config-refusal.feature",
		Scenario: "a repository git refuses for its ownership keeps the unit with git's refusal line",
		GOOS:     "linux",
		Reason:   "a repository owned by a second uid can't be made without root",
	},
	{
		Feature:  "features/reap-config-refusal.feature",
		Scenario: "a repository git refuses for its ownership keeps the unit with git's refusal line",
		GOOS:     "darwin",
		Reason:   "a repository owned by a second uid can't be made without root",
	},
	{
		Feature:  "features/session-job-dir-vet.feature",
		Scenario: "niwa reap keeps a clean unit whose listed session's job directory another uid owns",
		GOOS:     "linux",
		Reason:   "giving a directory to another uid needs root",
	},
	{
		Feature:  "features/session-job-dir-vet.feature",
		Scenario: "niwa reap keeps a clean unit whose listed session's job directory another uid owns",
		GOOS:     "darwin",
		Reason:   "giving a directory to another uid needs root",
	},
	// Linux has no hdiutil to attach another filesystem without root.
	{
		Feature:  "features/session-job-dir-vet.feature",
		Scenario: "niwa reap keeps a clean unit whose listed session's job directory is on another device",
		GOOS:     "linux",
		Reason:   "no hdiutil on this host, so no other filesystem can be attached without root",
	},
	{
		Feature:  "features/kept-set.feature",
		Scenario: "a reap moves a named file into a kept set on another volume",
		GOOS:     "linux",
		Reason:   "no hdiutil on this host, so no other filesystem can be attached without root",
	},
	{
		Feature:  "features/kept-set.feature",
		Scenario: "a kept set on a volume attached read-only keeps the unit with nothing moved",
		GOOS:     "linux",
		Reason:   "no hdiutil on this host, so no other filesystem can be attached without root",
	},
	{
		Feature:  "features/kept-set.feature",
		Scenario: "a move that would leave the kept set's volume under the free-disk floor keeps the unit with nothing moved",
		GOOS:     "linux",
		Reason:   "no hdiutil on this host, so no other filesystem can be attached without root",
	},
	// macOS has no network namespaces; the Linux job runs the offline reads
	// in one, through sudo where an unprivileged one is refused.
	{
		Feature:  "features/watch-session-roles.feature",
		Scenario: "the listing, the review listing and the draft read the same with no network",
		GOOS:     "darwin",
		Reason:   "network namespaces exist only on linux",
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
// newRunRecord so tests can pass their own tables.
type runRecord struct {
	exemptions []exemption
	expected   []expectedSkip

	mu        sync.Mutex
	order     []string // scenario keys in the order first seen
	scenarios map[string]*scenarioRecord
}

func newRunRecord(ex []exemption, expected []expectedSkip) *runRecord {
	return &runRecord{exemptions: ex, expected: expected, scenarios: map[string]*scenarioRecord{}}
}

// reportOptions is what report needs to know about the run. full is a run
// with no path or tag filter, the only kind that can tell a stale entry from
// one that wasn't selected. ci turns an undeclared skip into a problem. goos
// picks the declarations that apply. getenv reads an exemption's RequiredEnv
// and, for a run that selected nothing, the filters it was given.
type reportOptions struct {
	full   bool
	ci     bool
	goos   string
	getenv func(string) string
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

// report prints the exemption record and the skip record to w and returns the
// problems that fail the run:
//
//   - an undefined step, and a pending step in a scenario that isn't exempt
//     (Strict already fails those through godog; the problems name them once
//     more after the suite, where a long log is read);
//   - in CI, a skip no declaration covers for opts.goos;
//   - in a full run, an exemption or a declaration whose scenario wasn't
//     selected, which means it no longer exists under that name;
//   - an exemption whose RequiredEnv is set and whose scenario didn't run;
//   - a run that selected no scenario at all, in any run mode. godog passes
//     such a run, so a path, line or tag that matches nothing would
//     otherwise look like a green suite.
func (r *runRecord) report(w io.Writer, opts reportOptions) []string {
	getenv := opts.getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var problems []string

	r.mu.Lock()
	selected := len(r.order)
	r.mu.Unlock()
	if selected == 0 {
		problems = append(problems, nothingSelected(getenv))
	}

	exempt := map[string]bool{}
	for _, e := range r.exemptions {
		exempt[scenarioKey(e.Feature, e.Scenario)] = true
		sr, ok := r.lookup(e.Feature, e.Scenario)
		status := exemptStatus(sr, ok)
		fmt.Fprintf(w, "exempt: %s: %q: %s: %s\n", e.Feature, e.Scenario, status, e.Reason)
		if opts.full && !ok {
			problems = append(problems, fmt.Sprintf("stale exemption: %s: %q", e.Feature, e.Scenario))
		}
		if e.RequiredEnv != "" && getenv(e.RequiredEnv) != "" && status != "ran" {
			problems = append(problems, fmt.Sprintf("required exempt scenario did not run: %s: %q", e.Feature, e.Scenario))
		}
	}

	if opts.full {
		for _, x := range r.expected {
			if _, ok := r.lookup(x.Feature, x.Scenario); !ok {
				problems = append(problems, fmt.Sprintf("stale skip expectation: %s: %q on %s", x.Feature, x.Scenario, x.GOOS))
			}
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range r.order {
		sr := r.scenarios[key]
		feature, scenario, _ := strings.Cut(key, "\x00")
		switch {
		case sr.outcome == outcomeUndefined:
			problems = append(problems, fmt.Sprintf("undefined scenario: %s: %q: %s", feature, scenario, strings.Join(sr.reasons, "; ")))
		case sr.outcome == outcomePending && !exempt[key]:
			problems = append(problems, fmt.Sprintf("pending scenario: %s: %q: %s", feature, scenario, strings.Join(sr.reasons, "; ")))
		case sr.outcome == outcomeSkipped && !exempt[key]:
			for _, reason := range sr.reasons {
				if r.declared(feature, scenario, opts.goos, reason) {
					fmt.Fprintf(w, "skipped: %s: %q: %s (expected on %s)\n", feature, scenario, reason, opts.goos)
					continue
				}
				fmt.Fprintf(w, "skipped: %s: %q: %s (not declared)\n", feature, scenario, reason)
				if opts.ci {
					problems = append(problems, fmt.Sprintf("undeclared skip in CI: %s: %q: %s", feature, scenario, reason))
				}
			}
		}
	}
	return problems
}

// nothingSelected is the problem for a run that selected no scenario. It names
// the filters the run was given, so a misspelt tag or path shows in the
// failure. The values are printed raw rather than with %q, which would escape
// some of them; the quotes around them only mark where each one ends.
func nothingSelected(getenv func(string) string) string {
	msg := "no scenario selected"
	sep := ": "
	for _, name := range []string{"NIWA_TEST_TAGS", "NIWA_TEST_PATHS"} {
		if v := getenv(name); v != "" {
			msg += sep + name + "='" + v + "'"
			sep = " "
		}
	}
	return msg
}

// parseFeaturePaths turns a NIWA_TEST_PATHS value into godog paths. The value
// is a colon-joined list, and a godog line filter also uses a colon, so a
// segment made only of digits is the line of the path before it:
// "features/a.feature:12:features/b.feature" is "features/a.feature:12" and
// "features/b.feature". Every value without a line parses as a plain split.
// An empty segment, a line with no path before it and two lines in a row
// ("a.feature:12:34") are errors naming the value.
func parseFeaturePaths(value string) ([]string, error) {
	var paths []string
	lastWasLine := false
	for _, seg := range strings.Split(value, ":") {
		switch {
		case seg == "":
			return nil, fmt.Errorf("%q: empty entry; join feature paths with a single ':'", value)
		case !isDigits(seg):
			paths = append(paths, seg)
			lastWasLine = false
		case len(paths) == 0:
			return nil, fmt.Errorf("%q: line %s has no feature path before it", value, seg)
		case lastWasLine:
			return nil, fmt.Errorf("%q: line %s follows another line; a path takes one line", value, seg)
		default:
			paths[len(paths)-1] += ":" + seg
			lastWasLine = true
		}
	}
	return paths, nil
}

func isDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

// declared reports whether a declaration covers this exact skip.
func (r *runRecord) declared(feature, scenario, goos, reason string) bool {
	for _, x := range r.expected {
		if x.Feature == feature && x.Scenario == scenario && x.GOOS == goos && x.Reason == reason {
			return true
		}
	}
	return false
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
	r := newRunRecord(table, nil)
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
	problems := r.report(&out, reportOptions{goos: "linux"})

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

// TestExpectedSkipsAreWellFormed checks each declaration names an operating
// system CI runs on and a reason, and that none repeats or covers an exempt
// scenario, whose skips the exemption record reports instead.
func TestExpectedSkipsAreWellFormed(t *testing.T) {
	exempt := map[string]bool{}
	for _, e := range exemptions {
		exempt[scenarioKey(e.Feature, e.Scenario)] = true
	}
	seen := map[expectedSkip]bool{}
	for _, x := range expectedSkips {
		if x.GOOS != "linux" && x.GOOS != "darwin" {
			t.Errorf("expected skip %s: %q: GOOS %q, want linux or darwin", x.Feature, x.Scenario, x.GOOS)
		}
		if strings.TrimSpace(x.Reason) == "" || x.Feature == "" || x.Scenario == "" {
			t.Errorf("expected skip %+v: feature, scenario and reason must all be set", x)
		}
		if exempt[scenarioKey(x.Feature, x.Scenario)] {
			t.Errorf("expected skip %s: %q: the scenario is exempt", x.Feature, x.Scenario)
		}
		if seen[x] {
			t.Errorf("duplicate expected skip: %+v", x)
		}
		seen[x] = true
	}
}

// skipRecordFixture is a record holding one skip of each kind the skip
// record tells apart, for TestSkipRecord's cases.
func skipRecordFixture() *runRecord {
	ex := []exemption{
		{Feature: "features/a.feature", Scenario: "exempt one", Reason: "needs x; runs in: none"},
		{Feature: "features/a.feature", Scenario: "required one", Reason: "needs y; runs in: Job", RequiredEnv: "NEED_Y"},
	}
	expected := []expectedSkip{
		{Feature: "features/b.feature", Scenario: "declared", GOOS: "darwin", Reason: "no tool on this host"},
		{Feature: "features/b.feature", Scenario: "wrong reason", GOOS: "darwin", Reason: "the declared reason"},
	}
	r := newRunRecord(ex, expected)
	r.record(scenarioKey("features/a.feature", "exempt one"), outcomeSkipped, "no x here")
	r.record(scenarioKey("features/a.feature", "required one"), outcomeSkipped, "no y here")
	r.record(scenarioKey("features/b.feature", "declared"), outcomeSkipped, "no tool on this host")
	r.record(scenarioKey("features/b.feature", "wrong reason"), outcomeSkipped, "another reason")
	r.record(scenarioKey("features/b.feature", "undeclared"), outcomeSkipped, "a new reason")
	r.record(scenarioKey("features/b.feature", "plain pass"), outcomePassed, "")
	return r
}

func TestSkipRecord(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(k string) string { return vars[k] }
	}
	darwinLines := []string{
		`exempt: features/a.feature: "exempt one": skipped: needs x; runs in: none`,
		`exempt: features/a.feature: "required one": skipped: needs y; runs in: Job`,
		`skipped: features/b.feature: "declared": no tool on this host (expected on darwin)`,
		`skipped: features/b.feature: "wrong reason": another reason (not declared)`,
		`skipped: features/b.feature: "undeclared": a new reason (not declared)`,
	}
	cases := []struct {
		name         string
		opts         reportOptions
		wantLines    []string
		wantProblems []string
	}{
		{
			name:      "outside CI an undeclared skip prints and fails nothing",
			opts:      reportOptions{goos: "darwin"},
			wantLines: darwinLines,
		},
		{
			name:      "in CI an undeclared skip fails, and a declared one with another reason is undeclared",
			opts:      reportOptions{ci: true, goos: "darwin"},
			wantLines: darwinLines,
			wantProblems: []string{
				`undeclared skip in CI: features/b.feature: "wrong reason": another reason`,
				`undeclared skip in CI: features/b.feature: "undeclared": a new reason`,
			},
		},
		{
			name: "a declaration for another operating system doesn't cover the skip",
			opts: reportOptions{ci: true, goos: "linux"},
			wantLines: []string{
				darwinLines[0],
				darwinLines[1],
				`skipped: features/b.feature: "declared": no tool on this host (not declared)`,
				darwinLines[3],
				darwinLines[4],
			},
			wantProblems: []string{
				`undeclared skip in CI: features/b.feature: "declared": no tool on this host`,
				`undeclared skip in CI: features/b.feature: "wrong reason": another reason`,
				`undeclared skip in CI: features/b.feature: "undeclared": a new reason`,
			},
		},
		{
			name:         "a required exempt scenario that skipped fails",
			opts:         reportOptions{goos: "darwin", getenv: env(map[string]string{"NEED_Y": "1"})},
			wantLines:    darwinLines,
			wantProblems: []string{`required exempt scenario did not run: features/a.feature: "required one"`},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			problems := skipRecordFixture().report(&out, c.opts)
			if got := strings.TrimRight(out.String(), "\n"); got != strings.Join(c.wantLines, "\n") {
				t.Errorf("records:\n%s\nwant:\n%s", got, strings.Join(c.wantLines, "\n"))
			}
			if strings.Join(problems, "\n") != strings.Join(c.wantProblems, "\n") {
				t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(problems, "\n"), strings.Join(c.wantProblems, "\n"))
			}
		})
	}
}

// TestRequiredExemptScenario checks the RequiredEnv rule across the statuses
// an exemption line can print: only "ran" satisfies it, and only while the
// variable is set.
func TestRequiredExemptScenario(t *testing.T) {
	ex := []exemption{{Feature: "features/w.feature", Scenario: "live", Reason: "needs z; runs in: Job", RequiredEnv: "NEED_Z"}}
	set := func(k string) string {
		if k == "NEED_Z" {
			return "1"
		}
		return ""
	}
	want := `required exempt scenario did not run: features/w.feature: "live"`
	cases := []struct {
		name   string
		record func(r *runRecord)
		getenv func(string) string
		fails  bool
	}{
		{"ran", func(r *runRecord) { r.record(scenarioKey("features/w.feature", "live"), outcomePassed, "") }, set, false},
		{"skipped", func(r *runRecord) { r.record(scenarioKey("features/w.feature", "live"), outcomeSkipped, "no z") }, set, true},
		{"pending", func(r *runRecord) {
			r.record(scenarioKey("features/w.feature", "live"), outcomePending, "pending step: z")
		}, set, true},
		{"not selected", func(r *runRecord) {}, set, true},
		{"skipped without the variable", func(r *runRecord) { r.record(scenarioKey("features/w.feature", "live"), outcomeSkipped, "no z") }, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRunRecord(ex, nil)
			c.record(r)
			problems := r.report(io.Discard, reportOptions{goos: "linux", getenv: c.getenv})
			got := false
			for _, p := range problems {
				if p == want {
					got = true
				}
			}
			if got != c.fails {
				t.Errorf("problems = %q; want the required-scenario problem: %v", problems, c.fails)
			}
		})
	}
}

// TestStaleEntries checks that a full run fails on an exemption or a
// declaration whose scenario wasn't selected, and a filtered run doesn't.
func TestStaleEntries(t *testing.T) {
	ex := []exemption{
		{Feature: "features/a.feature", Scenario: "still here", Reason: "needs x; runs in: none"},
		{Feature: "features/a.feature", Scenario: "renamed away", Reason: "needs x; runs in: none"},
	}
	expected := []expectedSkip{
		{Feature: "features/b.feature", Scenario: "still here", GOOS: "darwin", Reason: "r"},
		{Feature: "features/b.feature", Scenario: "gone", GOOS: "linux", Reason: "r"},
	}
	r := newRunRecord(ex, expected)
	r.record(scenarioKey("features/a.feature", "still here"), outcomeSkipped, "no x")
	r.record(scenarioKey("features/b.feature", "still here"), outcomePassed, "")

	full := r.report(io.Discard, reportOptions{full: true, ci: true, goos: "linux"})
	want := []string{
		`stale exemption: features/a.feature: "renamed away"`,
		`stale skip expectation: features/b.feature: "gone" on linux`,
	}
	if strings.Join(full, "\n") != strings.Join(want, "\n") {
		t.Errorf("full run problems:\n%s\nwant:\n%s", strings.Join(full, "\n"), strings.Join(want, "\n"))
	}
	if filtered := r.report(io.Discard, reportOptions{ci: true, goos: "linux"}); len(filtered) != 0 {
		t.Errorf("filtered run problems = %q, want none", filtered)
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
	r := newRunRecord(nil, nil)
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
	problems := r.report(&out, reportOptions{goos: "linux"})
	want := `pending scenario: canary.feature: "canary goes pending": pending step: the canary step is pending`
	if len(problems) != 1 || problems[0] != want {
		t.Errorf("problems = %q, want exactly %q", problems, want)
	}
	for _, p := range problems {
		t.Logf("problem line: %s", p)
	}
	wantSkip := `skipped: canary.feature: "canary skips": the canary needs nothing it has (not declared)`
	if strings.TrimRight(out.String(), "\n") != wantSkip {
		t.Errorf("skip record:\n%s\nwant:\n%s", out.String(), wantSkip)
	}
}

// TestParseFeaturePaths covers the NIWA_TEST_PATHS forms in use (a single
// path and the Makefile's colon-joined lists, which must parse as a plain
// split), the godog line filter, and each rejected form.
func TestParseFeaturePaths(t *testing.T) {
	authority := "features/authority-policy.feature:features/dispatch-authority.feature:features/authority-read.feature:features/authority-gate-contract.feature:features/authority-check.feature:features/authority-check-capture.feature:features/authority-never-wider.feature"
	mirror := "features/mirror-repair.feature:features/mirror-remote-identity.feature:features/mirror-retention.feature:features/mirror-network-env.feature"
	cases := []struct {
		name    string
		value   string
		want    []string
		wantErr string
	}{
		{name: "single path", value: "features/install-integration.feature", want: []string{"features/install-integration.feature"}},
		{name: "authority list", value: authority, want: strings.Split(authority, ":")},
		{name: "mirror-repair list", value: mirror, want: strings.Split(mirror, ":")},
		{name: "path and line", value: "features/a.feature:12", want: []string{"features/a.feature:12"}},
		{name: "line then another path", value: "features/a.feature:12:features/b.feature", want: []string{"features/a.feature:12", "features/b.feature"}},
		{name: "a line on each path", value: "features/a.feature:12:features/b.feature:7", want: []string{"features/a.feature:12", "features/b.feature:7"}},
		{name: "empty value", value: "", wantErr: `"": empty entry`},
		{name: "empty segment", value: "features/a.feature::features/b.feature", wantErr: `"features/a.feature::features/b.feature": empty entry`},
		{name: "trailing colon", value: "features/a.feature:", wantErr: `"features/a.feature:": empty entry`},
		{name: "leading line", value: "12:features/a.feature", wantErr: `"12:features/a.feature": line 12 has no feature path before it`},
		{name: "two lines in a row", value: "a.feature:12:34", wantErr: `"a.feature:12:34": line 34 follows another line`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseFeaturePaths(c.value)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("parseFeaturePaths(%q) = %q, %v; want an error containing %q", c.value, got, err, c.wantErr)
				}
				if got != nil {
					t.Errorf("parseFeaturePaths(%q) returned paths %q with its error", c.value, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseFeaturePaths(%q): %v", c.value, err)
			}
			if len(got) != len(c.want) || strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("parseFeaturePaths(%q) = %q, want %q", c.value, got, c.want)
			}
		})
	}
}

// TestNoScenarioSelected checks that a record with nothing selected fails in
// every run mode, and that one selected scenario, whatever its outcome, is
// enough to clear it.
func TestNoScenarioSelected(t *testing.T) {
	const want = "no scenario selected"
	has := func(problems []string) bool {
		for _, p := range problems {
			if p == want {
				return true
			}
		}
		return false
	}
	modes := []struct {
		name string
		opts reportOptions
	}{
		{"full", reportOptions{full: true, goos: "linux"}},
		{"filtered", reportOptions{goos: "linux"}},
		{"ci", reportOptions{ci: true, goos: "darwin"}},
	}
	for _, m := range modes {
		if problems := newRunRecord(exemptions, expectedSkips).report(io.Discard, m.opts); !has(problems) {
			t.Errorf("%s run with nothing selected: problems = %q, want %q", m.name, problems, want)
		}
		for _, o := range []outcome{outcomePassed, outcomeSkipped, outcomeFailed} {
			r := newRunRecord(nil, nil)
			r.record(scenarioKey("features/a.feature", "one"), o, "")
			if problems := r.report(io.Discard, m.opts); has(problems) {
				t.Errorf("%s run with one selected scenario (outcome %d): problems = %q, want no %q", m.name, o, problems, want)
			}
		}
	}
}

// TestNoScenarioSelectedNamesTheFilter checks that the problem names the tag
// expression and the paths the run was given, exactly as given, and leaves out
// a variable that is unset or empty.
func TestNoScenarioSelectedNamesTheFilter(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"neither", nil, "no scenario selected"},
		{"both empty", map[string]string{"NIWA_TEST_TAGS": "", "NIWA_TEST_PATHS": ""}, "no scenario selected"},
		{"tags", map[string]string{"NIWA_TEST_TAGS": "@a && ~@b"},
			`no scenario selected: NIWA_TEST_TAGS='@a && ~@b'`},
		// godog has no || and no parentheses, so this never selects anything.
		{"tags in a form godog doesn't read", map[string]string{"NIWA_TEST_TAGS": "(@a || @b) && ~@c"},
			`no scenario selected: NIWA_TEST_TAGS='(@a || @b) && ~@c'`},
		{"tags with extra spaces", map[string]string{"NIWA_TEST_TAGS": " @a  && @b "},
			`no scenario selected: NIWA_TEST_TAGS=' @a  && @b '`},
		{"tags holding quotes and a backslash", map[string]string{"NIWA_TEST_TAGS": `@it's && ~@"b"\n`},
			`no scenario selected: NIWA_TEST_TAGS='@it's && ~@"b"\n'`},
		{"paths", map[string]string{"NIWA_TEST_PATHS": "features/a.feature:9:features/b.feature"},
			`no scenario selected: NIWA_TEST_PATHS='features/a.feature:9:features/b.feature'`},
		{"both", map[string]string{"NIWA_TEST_TAGS": "@a", "NIWA_TEST_PATHS": "features/a.feature"},
			`no scenario selected: NIWA_TEST_TAGS='@a' NIWA_TEST_PATHS='features/a.feature'`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			getenv := func(k string) string { return c.env[k] }
			problems := newRunRecord(nil, nil).report(io.Discard, reportOptions{goos: "linux", getenv: getenv})
			if len(problems) != 1 || problems[0] != c.want {
				t.Errorf("problems = %q, want only %q", problems, c.want)
			}
		})
	}
}
