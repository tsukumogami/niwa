package cli

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/observe"
)

// The observer's acting function run against the retask fixture: the marker
// names the fixture's worker the way a dispatch marker would, and the facts
// the hooks read are set by each test.

func unstickMarker(rf *retaskFixture) observe.Marker {
	return observe.Marker{SessionID: resumeTestSessionID, WorkspaceRoot: rf.root, Instance: rf.instancePath()}
}

// autoFacts are an auto session's facts with no hold, no person's turn and
// no unattributed turn.
func autoFacts() observe.SessionFacts {
	return observe.SessionFacts{
		Mode:                     observe.Fact[string]{Value: observe.ModeAuto, OK: true},
		Wait:                     observe.Fact[bool]{OK: true},
		LastPersonActivity:       observe.Fact[time.Time]{OK: true},
		LastUnattributedActivity: observe.Fact[time.Time]{OK: true},
	}
}

// withAuthority writes the fixture's instance an authority record for its
// dispatch at level, so the authority check binds the worker.
func withAuthority(t *testing.T, rf *retaskFixture, level authority.Level) {
	t.Helper()
	writeShowRecord(t, rf.instancePath(), showRecord(resumeTestDispatchID, level, authority.LayerWorkspace))
}

// withFacts makes the hooks read facts.
func withFacts(t *testing.T, facts func() observe.SessionFacts) {
	t.Helper()
	prev := observeFactsNow
	observeFactsNow = func(observe.Marker) observe.SessionFacts { return facts() }
	t.Cleanup(func() { observeFactsNow = prev })
}

// TestTheWakeTellsOfLostWork holds the wake's text to saying that the stop may
// have ended a background command, a monitor, a timer or a loop, before it allows
// the session to end its turn: a session waiting on one would otherwise sleep on
// with nobody noticing. The session looks at what is still there first, so nothing
// that came back or never ended is started twice.
func TestTheWakeTellsOfLostWork(t *testing.T) {
	at := 0
	for _, part := range []string{
		"Don't retry the declined call",
		"may also have ended background commands, monitors, timers, scheduled tasks or a self-paced loop",
		"If you had any, first check what is still running and list your scheduled tasks.",
		"Start again only what is missing, still needed and safe to repeat.",
		"end your turn if you can't",
	} {
		i := strings.Index(observeUnstickPrompt[at:], part)
		if i < 0 {
			t.Fatalf("the text doesn't say %q after its first %d bytes:\n%s", part, at, observeUnstickPrompt)
		}
		at += i
	}
}

func TestObserverUnstickWakesAsTheObserver(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	withAuthority(t, rf, authority.Autonomous)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	m := unstickMarker(rf)
	before := time.Now()
	res := observerUnstick(context.Background(), m, rf.standOn(t, m, observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow}))
	if res.State != observe.OutcomeDelivered || !res.Sent || !res.Stopped || res.Reason != "" {
		t.Fatalf("result = %+v, want delivered after a stop", res)
	}
	if res.TurnID != "turn-2" || res.StoppedAt.Before(before) {
		t.Errorf("stop noted at %v on turn %q", res.StoppedAt, res.TurnID)
	}
	if task := wakeTask(t, rf); !strings.HasSuffix(task, observeUnstickPrompt) {
		t.Errorf("the wake's task doesn't end on the fixed message:\n%s", task)
	}
	if found, ok := observerWakeLedgered(m, before, time.Now()); !found || !ok {
		t.Errorf("ledger read = %v, %v; want an observe entry within the act", found, ok)
	}
	if found, ok := observerWakeLedgered(m, before.Add(-time.Hour), before.Add(-time.Minute)); found || !ok {
		t.Errorf("ledger read outside the act = %v, %v; want none found", found, ok)
	}
	// Nothing the run left behind decides a call as a person would.
	for _, p := range []string{sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "user_") || strings.Contains(string(data), "permissionDecision") {
			t.Errorf("%s holds a permission decision:\n%s", p, data)
		}
	}
	for _, call := range rf.stubCalls(t) {
		if s := strings.Join(call, " "); strings.Contains(s, "user_") || strings.Contains(s, "permissionDecision") {
			t.Errorf("a runner call carries a permission decision: %s", s)
		}
	}
}

func TestObserverUnstickRefusesOnTheFactsItReadsAgain(t *testing.T) {
	for _, tc := range []struct {
		name  string
		class observe.Class
		facts func(*observe.SessionFacts)
		want  observe.DecisionReason
	}{
		{"mode unreadable", observe.ClassPermissionPrompt, func(f *observe.SessionFacts) { f.Mode.OK = false }, observe.WhyModeUnreadable},
		{"hold unreadable", observe.ClassPermissionPrompt, func(f *observe.SessionFacts) { f.Wait.OK = false }, observe.WhyHoldUnreadable},
		{"activity unreadable", observe.ClassPermissionPrompt, func(f *observe.SessionFacts) { f.LastPersonActivity.OK = false }, observe.WhyActivityUnreadable},
		{"interactive", observe.ClassPermissionPrompt, func(f *observe.SessionFacts) { f.Mode.Value = "interactive" }, observe.WhyInteractive},
		{"held question", observe.ClassQuestionDialog, func(f *observe.SessionFacts) { f.Wait.Value = true }, observe.WhyHeld},
		{"person active", observe.ClassPermissionPrompt, func(f *observe.SessionFacts) { f.LastPersonActivity.Value = time.Now().Add(-time.Minute) }, observe.WhyPersonActive},
		{"unattributed unreadable", observe.ClassPermissionPrompt, func(f *observe.SessionFacts) { f.LastUnattributedActivity.OK = false }, observe.WhyUnattributedUnreadable},
		{"unattributed active", observe.ClassPermissionPrompt, func(f *observe.SessionFacts) {
			f.LastUnattributedActivity.Value = time.Now().Add(-time.Minute)
		}, observe.WhyUnattributedActive},
		{"unattributed active on a question dialog", observe.ClassQuestionDialog, func(f *observe.SessionFacts) {
			f.LastUnattributedActivity.Value = time.Now().Add(-time.Minute)
		}, observe.WhyUnattributedActive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, permissionPrompt)
			withAuthority(t, rf, authority.Autonomous)
			rf.writeTranscriptLines(t, promptLines()...)
			withFacts(t, func() observe.SessionFacts { f := autoFacts(); tc.facts(&f); return f })
			res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: tc.class, StillArmed: armedNow})
			if res.Reason != string(tc.want) || res.State != string(tc.want) || res.Sent || res.Stopped {
				t.Fatalf("result = %+v, want a refusal with %s and no stop", res, tc.want)
			}
			if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 0 {
				t.Errorf("a refused act made %d stop and %d wake calls", stops, wakes)
			}
			if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 0 {
				t.Errorf("a refused act wrote the ledger: %+v", got)
			}
		})
	}
}

// A person who turns up between the stop and the wake stops the wake: the
// result says the session was stopped and wasn't woken.
func TestObserverUnstickRefusesAWakeAPersonTurnedUpFor(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	withAuthority(t, rf, authority.Autonomous)
	rf.writeTranscriptLines(t, promptLines()...)
	reads := 0
	withFacts(t, func() observe.SessionFacts {
		reads++
		f := autoFacts()
		if reads > 1 {
			f.LastPersonActivity.Value = time.Now()
		}
		return f
	})
	res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow}))
	if res.Reason != string(observe.WhyPersonActive) || !res.Stopped || res.Sent || res.TurnID != "turn-2" {
		t.Fatalf("result = %+v, want person-active after a stop, with its turn id", res)
	}
}

// armedNow is a host that stays armed.
func armedNow() bool { return true }

// A host disarmed before the stop refuses the act with no stop and no wake;
// one disarmed between the stop and the wake stops the session and doesn't
// wake it. A request with no armed check is never armed.
func TestObserverUnstickRefusesOnADisarmedHost(t *testing.T) {
	for _, tc := range []struct {
		name        string
		armed       func(reads int) bool
		noCheck     bool
		wantStopped bool
	}{
		{"before the stop", func(int) bool { return false }, false, false},
		{"between the stop and the wake", func(reads int) bool { return reads == 1 }, false, true},
		{"no armed check", nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, permissionPrompt)
			withAuthority(t, rf, authority.Autonomous)
			rf.writeTranscriptLines(t, promptLines()...)
			withFacts(t, autoFacts)
			req := observe.UnstickRequest{Class: observe.ClassPermissionPrompt}
			if !tc.noCheck {
				reads := 0
				req.StillArmed = func() bool { reads++; return tc.armed(reads) }
			}
			res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), req))
			if res.Reason != string(observe.WhyDisarmed) || res.Sent || res.Stopped != tc.wantStopped {
				t.Fatalf("result = %+v, want disarmed with stopped=%v and no wake", res, tc.wantStopped)
			}
			if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 0 {
				t.Errorf("a disarmed act made %d wake calls", wakes)
			}
			if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 0 {
				t.Errorf("a disarmed act wrote the ledger: %+v", got)
			}
		})
	}
}

func TestObserverUnstickFinishesOnlyTheWakeItOwes(t *testing.T) {
	t.Run("on the same turn", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		withAuthority(t, rf, authority.Autonomous)
		withFacts(t, autoFacts)
		id := lastTurn(t, rf)
		res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow, Finish: true, StoppedAt: time.Now(), TurnID: id})
		if res.State != observe.OutcomeDelivered {
			t.Fatalf("result = %+v, want delivered", res)
		}
	})
	t.Run("on a later turn", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		withAuthority(t, rf, authority.Autonomous)
		withFacts(t, autoFacts)
		res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow, Finish: true, StoppedAt: time.Now(), TurnID: "an-older-turn"})
		if res.Reason != string(observe.WhyWakeStale) {
			t.Fatalf("result = %+v, want wake-stale", res)
		}
		if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 0 {
			t.Errorf("a stale wake was sent")
		}
	})
	t.Run("on a running session", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		withAuthority(t, rf, authority.Autonomous)
		withFacts(t, autoFacts)
		res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow, Finish: true, StoppedAt: time.Now(), TurnID: lastTurn(t, rf)})
		if res.Reason != string(observe.WhyWakeStale) || res.Stopped {
			t.Fatalf("result = %+v, want wake-stale with no stop", res)
		}
	})
	t.Run("on a gone instance", func(t *testing.T) {
		m := observe.Marker{SessionID: resumeTestSessionID, WorkspaceRoot: t.TempDir(), Instance: filepath.Join(t.TempDir(), "gone")}
		res := observerUnstick(context.Background(), m, observe.UnstickRequest{Finish: true, TurnID: "x", StillArmed: armedNow})
		if res.Reason != string(observe.WhyWakeStale) {
			t.Fatalf("result = %+v, want wake-stale", res)
		}
	})
}

// lastTurn is the fixture transcript's last turn id.
func lastTurn(t *testing.T, rf *retaskFixture) string {
	t.Helper()
	rf.writeTranscriptLines(t,
		tLine(map[string]any{"type": "user", "uuid": "turn-1", "message": map[string]any{"role": "user", "content": "first task"}}),
		tLine(map[string]any{"type": "assistant", "uuid": "turn-9", "message": map[string]any{"model": guardModel, "stop_reason": "end_turn", "content": []any{}}}),
	)
	return "turn-9"
}

// The observer reaches retask through one function only: observerUnstick is
// the only file outside retask's own that names the observe caller, and
// observerConfig is the only place that hands it to the watcher.
func TestTheObserverReachesRetaskThroughOneFunction(t *testing.T) {
	fset := token.NewFileSet()
	for _, name := range commandSources(t) {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			switch id.Name {
			case "retaskCallerObserve", "observeUnstickPrompt":
				if !strings.HasPrefix(name, "retask") && name != "observe_unstick.go" {
					t.Errorf("%s names %s", fset.Position(id.Pos()), id.Name)
				}
			case "observerUnstick":
				if name != "observe_unstick.go" && name != "observe.go" {
					t.Errorf("%s names %s", fset.Position(id.Pos()), id.Name)
				}
			}
			return true
		})
	}
}
