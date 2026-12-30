package cli

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// wakeModeWakes marks a pair both commands bring back in the recorded mode.
const wakeModeWakes = "wakes"

// wakeModeRow is one recorded mode against every mode current policy can
// give. A cell is wakeModeWakes, or the mode resume brings the worker back in
// where retask refuses it.
type wakeModeRow struct {
	recorded string
	cells    map[string]string
}

// wakeModeTable is every pair, written out by hand so that it can disagree
// with the rule. "" is a worker with no recorded mode, or no policy.
var wakeModeTable = []wakeModeRow{
	{"", map[string]string{
		"": wakeModeWakes, "default": wakeModeWakes, "plan": "plan", "acceptEdits": wakeModeWakes,
		"auto": wakeModeWakes, "dontAsk": wakeModeWakes, "bypassPermissions": wakeModeWakes,
	}},
	{"default", map[string]string{
		"": wakeModeWakes, "default": wakeModeWakes, "plan": "plan", "acceptEdits": wakeModeWakes,
		"auto": wakeModeWakes, "dontAsk": wakeModeWakes, "bypassPermissions": wakeModeWakes,
	}},
	{"plan", map[string]string{
		"": wakeModeWakes, "default": wakeModeWakes, "plan": wakeModeWakes, "acceptEdits": wakeModeWakes,
		"auto": wakeModeWakes, "dontAsk": wakeModeWakes, "bypassPermissions": wakeModeWakes,
	}},
	{"acceptEdits", map[string]string{
		"": "default", "default": "default", "plan": "plan", "acceptEdits": wakeModeWakes,
		"auto": "default", "dontAsk": "default", "bypassPermissions": wakeModeWakes,
	}},
	{"auto", map[string]string{
		"": "default", "default": "default", "plan": "plan", "acceptEdits": "default",
		"auto": wakeModeWakes, "dontAsk": "default", "bypassPermissions": wakeModeWakes,
	}},
	{"dontAsk", map[string]string{
		"": "default", "default": "default", "plan": "plan", "acceptEdits": "default",
		"auto": "default", "dontAsk": wakeModeWakes, "bypassPermissions": wakeModeWakes,
	}},
	{"bypassPermissions", map[string]string{
		"": "default", "default": "default", "plan": "plan", "acceptEdits": "acceptEdits",
		"auto": "auto", "dontAsk": "dontAsk", "bypassPermissions": wakeModeWakes,
	}},
}

// eachWakeMode runs f on every pair of the table, as a subtest named by both
// modes. A mode Claude Code gains later fails here until it has a row and a
// column.
func eachWakeMode(t *testing.T, f func(t *testing.T, recorded, current, cell string)) {
	t.Helper()
	modes := append([]string{""}, config.DispatchPermissionModes...)
	if len(wakeModeTable) != len(modes) {
		t.Fatalf("the table has %d rows, want one for each of %q", len(wakeModeTable), modes)
	}
	for _, row := range wakeModeTable {
		if !slices.Contains(modes, row.recorded) {
			t.Fatalf("the table has a row for %q, which isn't a mode", row.recorded)
		}
		for _, current := range modes {
			cell, ok := row.cells[current]
			if !ok {
				t.Fatalf("the row for %q has no cell for %q", row.recorded, current)
			}
			t.Run("recorded "+wakeModeName(row.recorded)+" policy "+wakeModeName(current), func(t *testing.T) {
				f(t, row.recorded, current, cell)
			})
		}
	}
}

func wakeModeName(mode string) string {
	if mode == "" {
		return "none"
	}
	return mode
}

// newWakeModeFixture is a retask fixture with a stopped worker, launched and
// recorded in recorded, on a machine set to current.
func newWakeModeFixture(t *testing.T, recorded, current string) *retaskFixture {
	t.Helper()
	return newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		stoppedWorker(rf, s)
		s.Record.PermissionMode = recorded
		if current != "" {
			rf.setHostMode(t, current)
		}
	})
}

// TestRetask_EveryRecordedModeUnderEveryPolicy: retask wakes the worker, with
// no flag, exactly where the table says so. Elsewhere it stops nothing and its
// refusal names both modes, the mode resume uses, and the commands to run.
func TestRetask_EveryRecordedModeUnderEveryPolicy(t *testing.T) {
	eachWakeMode(t, func(t *testing.T, recorded, current, cell string) {
		rf := newWakeModeFixture(t, recorded, current)
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		if cell == wakeModeWakes {
			if err != nil {
				t.Fatalf("retask: %v, want the worker woken", err)
			}
			assertOneWake(t, rf)
			return
		}
		msg := assertRefusal(t, err, resumeTestInstance, retaskPolicyTightened)
		for _, want := range []string{
			"the worker runs in permission mode " + displayMode(recorded),
			"current policy gives a new dispatch " + displayMode(current),
			"bring it back in " + cell,
			"claude rm " + retaskTestShort,
			"niwa stop " + resumeTestInstance,
			"niwa resume " + resumeTestInstance + " <prompt>",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("the refusal lacks %q: %s", want, msg)
			}
		}
		rf.assertNoAction(t)
		rf.assertStoresUnchanged(t)
	})
}

// TestResume_EveryRecordedModeUnderEveryPolicy: resume brings every worker
// back, in the recorded mode where the table says it wakes and else in the
// mode the table names, and the launch record then holds that mode.
func TestResume_EveryRecordedModeUnderEveryPolicy(t *testing.T) {
	eachWakeMode(t, func(t *testing.T, recorded, current, cell string) {
		launched, record, stderr := resumeUnderPolicy(t, recorded, current)
		want := cell
		if cell == wakeModeWakes {
			want = recorded
			if recorded == "" && (current == "auto" || current == "dontAsk") {
				// With no flag Claude Code would take the mode its own
				// settings name.
				want = "default"
			}
		}
		if launched != want {
			t.Errorf("resume launched in %q, want %q\n%s", launched, want, stderr)
		}
		if record != want {
			t.Errorf("the launch record reads %q after the resume, want %q", record, want)
		}
		changed := strings.Contains(stderr, "launching with --permission-mode "+want)
		if changed != (want != recorded) {
			t.Errorf("a line about the mode was printed: %v, want %v\n%s", changed, want != recorded, stderr)
		}
	})
}

// resumeUnderPolicy resumes a worker recorded in recorded on a machine set to
// current. It returns the mode the launch passed, "" for none, the mode the
// launch record holds afterwards, and what was printed.
func resumeUnderPolicy(t *testing.T, recorded, current string) (launched, record, stderr string) {
	t.Helper()
	f := newResumeFixture(t, "")
	rec := f.record()
	rec.PermissionMode = recorded
	f.writeRecord(t, rec)
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	if current != "" {
		f.setHostMode(t, current)
	}
	_, stderr, err := runResumeCmd(t, resumeTestInstance)
	if err != nil {
		t.Fatalf("resume: %v, want the worker back\n%s", err, stderr)
	}
	calls := f.calls(t)
	if len(calls) != 1 {
		t.Fatalf("stub claude called %d times, want once: %q", len(calls), calls)
	}
	args := argsOf(calls[0])
	if i := slices.Index(args, "--permission-mode"); i >= 0 && i+1 < len(args) {
		launched = args[i+1]
	}
	after, err := workspace.ReadLaunchRecord(f.root, rec.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	return launched, after.PermissionMode, stderr
}

// notLooserThan lists, for each mode, the modes in which a worker does nothing
// without a person's yes that it wouldn't do in that mode. It is written out
// by hand and asks none of niwa's own rules. default asks a person for
// whatever auto would decide for itself and dontAsk would deny.
var notLooserThan = map[string][]string{
	"plan":              {"plan"},
	"default":           {"plan", "default"},
	"acceptEdits":       {"plan", "default", "acceptEdits"},
	"auto":              {"plan", "default", "auto"},
	"dontAsk":           {"plan", "default", "dontAsk"},
	"bypassPermissions": {"plan", "default", "acceptEdits", "auto", "dontAsk", "bypassPermissions"},
}

// TestWake_NeverLooserThanTheRecordOrThePolicy: whichever command brings a
// worker back, the mode it ends in is no looser than the one it was recorded
// in and no looser than the one current policy gives.
func TestWake_NeverLooserThanTheRecordOrThePolicy(t *testing.T) {
	orDefault := func(mode string) string {
		if mode == "" {
			return "default"
		}
		return mode
	}
	check := func(t *testing.T, verb, ended, recorded, current string) {
		t.Helper()
		for what, limit := range map[string]string{"recorded mode": recorded, "current policy": current} {
			if !slices.Contains(notLooserThan[orDefault(limit)], orDefault(ended)) {
				t.Errorf("%s ends in %s, looser than the %s %s", verb, orDefault(ended), what, orDefault(limit))
			}
		}
	}
	eachWakeMode(t, func(t *testing.T, recorded, current, _ string) {
		launched, _, _ := resumeUnderPolicy(t, recorded, current)
		check(t, "resume", launched, recorded, current)

		// A retask passes no mode, so a worker it wakes keeps the saved one.
		rf := newWakeModeFixture(t, recorded, current)
		if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err == nil {
			check(t, "retask", recorded, recorded, current)
		}
	})
}

// TestWake_EveryCallerTakesAnAutoWorker: each command and pass that wakes a
// worker through retask's lookup takes one recorded in auto or dontAsk on a
// machine set to the same mode, and refuses it where policy can't be ranked
// against it.
func TestWake_EveryCallerTakesAnAutoWorker(t *testing.T) {
	core := func(kind string) func(*testing.T, *retaskFixture) error {
		return func(t *testing.T, rf *retaskFixture) error {
			v, err := resolveRetaskTarget(rf.root, resumeTestSessionID)
			if err != nil {
				return err
			}
			_, err = retaskCore(context.Background(), v, retaskCaller{Kind: kind, Prompt: retaskTestPrompt})
			return err
		}
	}
	for _, c := range []struct {
		name string
		wake func(*testing.T, *retaskFixture) error
	}{
		{"niwa retask", func(t *testing.T, rf *retaskFixture) error {
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			return err
		}},
		{"niwa wake", core(retaskCallerWake)},
		{"the observer", core(retaskCallerObserve)},
		{"niwa authority change", func(t *testing.T, rf *retaskFixture) error {
			writeChangedRecord(t, rf)
			_, err := authorityChangeWake(context.Background(), rf.root, resumeTestSessionID)
			return err
		}},
	} {
		for _, mode := range []string{"auto", "dontAsk"} {
			t.Run(c.name+" "+mode, func(t *testing.T) {
				rf := newWakeModeFixture(t, mode, mode)
				if err := c.wake(t, rf); err != nil {
					t.Fatalf("%v, want the worker woken", err)
				}
				assertOneWake(t, rf)
			})
			t.Run(c.name+" "+mode+" under acceptEdits", func(t *testing.T) {
				rf := newWakeModeFixture(t, mode, "acceptEdits")
				err := c.wake(t, rf)
				if err == nil || refusalWord(err) != retaskPolicyTightened {
					t.Errorf("got %v, want a refusal as %s", err, retaskPolicyTightened)
				}
				rf.assertNoAction(t)
			})
		}
	}
}

// TestObserverUnstick_TakesAnAutoWorker: the observer's own entry point, which
// reads the session's facts before it calls retask, takes the worker too.
func TestObserverUnstick_TakesAnAutoWorker(t *testing.T) {
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		permissionPrompt(rf, s)
		s.Record.PermissionMode = "auto"
		rf.setHostMode(t, "auto")
	})
	withAuthority(t, rf, authority.Autonomous)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	m := unstickMarker(rf)
	res := observerUnstick(context.Background(), m, rf.standOn(t, m, observe.UnstickRequest{
		Class: observe.ClassPermissionPrompt, CallID: "toolu_01act", StillArmed: armedNow,
	}))
	if !res.Stopped || !res.Sent || res.State != observe.OutcomeDelivered {
		t.Errorf("the observer didn't move the worker: %+v", res)
	}
}
