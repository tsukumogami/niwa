package cli

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
		"auto": wakeModeWakes, "dontAsk": "dontAsk", "bypassPermissions": wakeModeWakes,
	}},
	{"default", map[string]string{
		"": wakeModeWakes, "default": wakeModeWakes, "plan": "plan", "acceptEdits": wakeModeWakes,
		"auto": wakeModeWakes, "dontAsk": "dontAsk", "bypassPermissions": wakeModeWakes,
	}},
	{"plan", map[string]string{
		"": wakeModeWakes, "default": wakeModeWakes, "plan": wakeModeWakes, "acceptEdits": wakeModeWakes,
		"auto": wakeModeWakes, "dontAsk": wakeModeWakes, "bypassPermissions": wakeModeWakes,
	}},
	{"acceptEdits", map[string]string{
		"": "default", "default": "default", "plan": "plan", "acceptEdits": wakeModeWakes,
		"auto": "default", "dontAsk": "dontAsk", "bypassPermissions": wakeModeWakes,
	}},
	{"auto", map[string]string{
		"": "default", "default": "default", "plan": "plan", "acceptEdits": "default",
		"auto": wakeModeWakes, "dontAsk": "dontAsk", "bypassPermissions": wakeModeWakes,
	}},
	{"dontAsk", map[string]string{
		"": wakeModeWakes, "default": wakeModeWakes, "plan": "plan", "acceptEdits": wakeModeWakes,
		"auto": wakeModeWakes, "dontAsk": wakeModeWakes, "bypassPermissions": wakeModeWakes,
	}},
	{"bypassPermissions", map[string]string{
		"": "default", "default": "default", "plan": "plan", "acceptEdits": "acceptEdits",
		"auto": "auto", "dontAsk": "dontAsk", "bypassPermissions": wakeModeWakes,
	}},
}

// wakeModeRelation is what the texts say of current policy against a recorded
// mode it doesn't let stand, by hand like the table.
func wakeModeRelation(recorded, current string) string {
	switch {
	case current == "dontAsk" && recorded != "bypassPermissions":
		return "which never asks"
	case recorded == "acceptEdits" && current == "auto", recorded == "auto" && current == "acceptEdits":
		return "which niwa can't rank against " + recorded
	}
	return "which is stricter"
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
// refusal names both modes, says to continue the work with a new dispatch, and
// names no command.
func TestRetask_EveryRecordedModeUnderEveryPolicy(t *testing.T) {
	eachWakeMode(t, func(t *testing.T, recorded, current, cell string) {
		rf := newWakeModeFixture(t, recorded, current)
		trees := []string{rf.instancePath(), filepath.Join(rf.home, ".claude")}
		before := treeBytes(t, trees...)
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		if cell == wakeModeWakes {
			if err != nil {
				t.Fatalf("retask: %v, want the worker woken", err)
			}
			assertOneWake(t, rf)
			return
		}
		msg := assertRefusal(t, err, resumeTestInstance, retaskPolicyTightened)
		want := "the worker runs in permission mode " + displayMode(recorded) +
			" and current policy gives a new dispatch " + displayMode(current) + ", " + wakeModeRelation(recorded, current) +
			"; a wake keeps the recorded mode, so retask won't wake it. Continue its work with a new dispatch"
		if !strings.HasSuffix(msg, want) {
			t.Errorf("the refusal is\n%s\nwant it to end\n%s", msg, want)
		}
		rf.assertNoAction(t)
		rf.assertStoresUnchanged(t)
		if after := treeBytes(t, trees...); !maps.Equal(before, after) {
			t.Errorf("the refused retask changed the instance or Claude Code's files:\n before %q\n after  %q", before, after)
		}
	})
}

// treeBytes is every path under the roots, with a file's content.
func treeBytes(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			out[p] = d.Type().String()
			if d.Type().IsRegular() {
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				out[p] += string(data)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// TestResume_GivesRetasksReasonForAListedWorker: resume sends a worker whose
// job is still listed to retask, except where retask refuses it for its mode.
// There it passes on retask's reason, which says to start a new dispatch.
func TestResume_GivesRetasksReasonForAListedWorker(t *testing.T) {
	rf := newWakeModeFixture(t, "auto", "acceptEdits")
	_, stderr, err := runResumeCmd(t, resumeTestInstance)
	if err == nil {
		t.Fatalf("resume took a worker that is still listed\n%s", stderr)
	}
	for _, want := range []string{
		"still lists the job entry of session " + resumeTestSessionID,
		"niwa retask doesn't take the session as it is now either: ",
		"the worker runs in permission mode auto and current policy gives a new dispatch acceptEdits",
		"Continue its work with a new dispatch",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
	rf.assertNoAction(t)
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
			if recorded == "" && current == "auto" {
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
		if cell != wakeModeWakes {
			relation := wakeModeRelation(recorded, current)
			why := " instead of the recorded " + displayMode(recorded) + ", because current policy gives " +
				displayMode(current) + ", " + relation
			if relation == "which is stricter" {
				why = ", the mode current policy gives, instead of the recorded " + displayMode(recorded) + ", which is more permissive"
			}
			if !strings.Contains(stderr, "niwa resume: launching with --permission-mode "+want+why+"\n") {
				t.Errorf("the line about the mode lacks %q\n%s", why, stderr)
			}
		}
	})
}

// resumeUnderPolicy resumes a worker recorded in recorded on a machine set to
// current. It returns the mode the launch passed, "" for none, the mode the
// launch record holds afterwards, and what was printed.
func resumeUnderPolicy(t *testing.T, recorded, current string) (launched, record, stderr string) {
	t.Helper()
	f := newResumeFixture(t, "")
	// The stub lists no session, so the id capture always runs to its bound,
	// and nothing here reads what it captures.
	resumeCaptureTimeout = 10 * time.Millisecond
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

// notLooserThan lists, for each mode, the modes a worker held to it may end
// in. It is written out by hand and asks none of niwa's own rules. default
// asks a person for whatever auto would decide for itself. dontAsk denies
// whatever default would ask about, so it is no looser than any mode but plan.
// default isn't under dontAsk, since a machine set never to ask takes no
// worker that stops at a prompt.
var notLooserThan = map[string][]string{
	"plan":              {"plan"},
	"default":           {"plan", "default", "dontAsk"},
	"acceptEdits":       {"plan", "default", "acceptEdits", "dontAsk"},
	"auto":              {"plan", "default", "auto", "dontAsk"},
	"dontAsk":           {"plan", "dontAsk"},
	"bypassPermissions": {"plan", "default", "acceptEdits", "auto", "dontAsk", "bypassPermissions"},
}

// TestWake_NeverLooserThanTheRecordOrThePolicy: whichever command brings a
// worker back, the mode it ends in is no looser than the one it was recorded
// in and no looser than the one current policy gives.
//
// A launch that passed no mode counts as default here, which is all niwa knows:
// a worker with no recorded mode, resumed under a policy of none, default or
// acceptEdits, is launched with no mode too, and takes the one Claude Code's
// own settings name. The guide names that case.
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

		// A worker with no recorded mode is left out for retask. Its wake
		// passes no mode, since a flag would make Claude Code start a copy, so
		// the worker takes the mode Claude Code's own settings name, and niwa
		// doesn't know which that is. The guide says so, and names resume.
		if recorded == "" {
			return
		}
		// Any other worker a retask wakes keeps the mode saved with its job,
		// which retask has checked is the recorded one.
		rf := newWakeModeFixture(t, recorded, current)
		if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err == nil {
			check(t, "retask", recorded, recorded, current)
		}
	})
}

// TestWake_EveryCallerTakesAnAutoWorker: each command and pass that wakes a
// worker through retask's lookup takes one recorded in auto or dontAsk on a
// machine set to the same mode, and refuses it under a policy that doesn't let
// it keep that mode.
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
		for mode, refusedUnder := range map[string]string{"auto": "acceptEdits", "dontAsk": "plan"} {
			t.Run(c.name+" "+mode, func(t *testing.T) {
				rf := newWakeModeFixture(t, mode, mode)
				if err := c.wake(t, rf); err != nil {
					t.Fatalf("%v, want the worker woken", err)
				}
				assertOneWake(t, rf)
			})
			t.Run(c.name+" "+mode+" under "+refusedUnder, func(t *testing.T) {
				rf := newWakeModeFixture(t, mode, refusedUnder)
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
