package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// slowTestSession is a second session, which a pass decides before the
// fixture's own.
const slowTestSession = "0a1c0000-3333-4111-8111-111111111111"

// owedAskFixture is an owedWakeFixture whose session can also be opened by a
// person or held by a niwa stop, with a second session beside it.
type owedAskFixture struct {
	*owedWakeFixture
	// opened has a person's program holding the session again.
	opened bool
	// standing is why a niwa stop holds the session, "" for none.
	standing observe.DecisionReason
	// recheck runs before the act of each try at the owed wake.
	recheck func()
	// slow lists slowTestSession as a stopped session.
	slow bool
	// settled is set once the line of the stop itself was read.
	settled bool
	// slowWoken gets the act on slowTestSession, whose wake is delivered.
	slowWoken chan observe.UnstickRequest
}

func newOwedAskFixture(t *testing.T) *owedAskFixture {
	t.Helper()
	f := &owedAskFixture{owedWakeFixture: newOwedWakeFixture(t), slowWoken: make(chan observe.UnstickRequest, 1)}
	log := filepath.Join(f.home, "daemon.log")
	var body strings.Builder
	for _, id := range []string{answerTestSession, slowTestSession} {
		fmt.Fprintf(&body, "[2026-12-12T03:30:00.000Z] [bg] bg settled %s (killed)\n", id[:8])
	}
	if err := os.WriteFile(log, []byte(body.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := f.config()
	cfg.Reader = f
	cfg.DaemonLog = log
	cfg.Trees = func(context.Context, []observe.TreeQuery) map[string]observe.TreeReading {
		return map[string]observe.TreeReading{answerTestSession: {Tree: observe.TreeQuiet}, slowTestSession: {Tree: observe.TreeQuiet}}
	}
	cfg.StopStanding = func(m observe.Marker, _ time.Time) observe.DecisionReason {
		if m.SessionID != answerTestSession {
			return ""
		}
		return f.standing
	}
	cfg.WakeLedgered = func(observe.Marker, time.Time, time.Time) (bool, bool) { return true, true }
	cfg.Unstick = func(ctx context.Context, m observe.Marker, req observe.UnstickRequest) observe.UnstickResult {
		if m.SessionID == slowTestSession {
			f.slowWoken <- req
			return observe.UnstickResult{State: observe.OutcomeDelivered, Sent: true}
		}
		if req.Finish && f.recheck != nil {
			f.recheck()
		}
		return f.act(ctx, m, req)
	}
	f.w = observe.NewWatcher(cfg, "v")
	return f
}

// newOwedWake is an owedAskFixture whose mode command, with final_say,
// answered auto when the session was stopped, and has been asked nothing since.
func newOwedWake(t *testing.T) *owedAskFixture {
	t.Helper()
	f := newOwedAskFixture(t)
	f.writeConfig(t, modeFinalSay(f.script(t, "word.sh", wordScript)))
	f.setWord(t, "mode", "auto")
	f.setExtra(t, "mode", oldSince)
	f.stopUnwoken(t)
	f.asked(t)
	return f
}

// oweSlow has slowTestSession stopped a minute ago and owed its wake too.
func (f *owedAskFixture) oweSlow(t *testing.T) {
	t.Helper()
	m := observe.Marker{SessionID: slowTestSession, DispatchID: "d-slow-test", WorkspaceRoot: f.root, Instance: f.inst, DispatchedAt: f.now().Add(-time.Hour)}
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(f.home), m); err != nil {
		t.Fatal(err)
	}
	st := observe.UnstickState{Updated: f.now(), PendingWake: &observe.PendingWake{StoppedAt: f.now().Add(-time.Minute), TurnID: "turn-9", Class: observe.ClassQuestionDialog}}
	if err := observe.WriteUnstickState(f.home, slowTestSession, st); err != nil {
		t.Fatal(err)
	}
	transcript, err := os.ReadFile(sessionattach.TranscriptPath(f.home, f.inst, answerTestSession))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionattach.TranscriptPath(f.home, f.inst, slowTestSession), transcript, 0o600); err != nil {
		t.Fatal(err)
	}
	f.slow = true
}

func (f *owedAskFixture) List(ctx context.Context) (runner.Listing, error) {
	l, err := f.owedWakeFixture.List(ctx)
	if f.opened {
		l.Rows = []runner.Row{{ID: answerTestSession[:8], SessionID: answerTestSession, PID: 4244, Status: "busy", State: "working"}}
	}
	if f.slow {
		l.Rows = append(l.Rows, runner.Row{ID: slowTestSession[:8], SessionID: slowTestSession, State: "stopped"})
	}
	return l, err
}

// said is what tick returns, less the line of the stop itself, which the first
// tick after it settles.
func (f *owedAskFixture) said(t *testing.T, d time.Duration) []string {
	t.Helper()
	said := f.tick(t, d)
	if !f.settled {
		f.settled = true
		if len(said) == 0 || said[0] != "cant-tell wake-failed" {
			t.Fatalf("the passes said %q, want the stop's line first", counted(said))
		}
		said = said[1:]
	}
	return said
}

// wantSaid fails unless the passes wrote exactly these runs of lines.
func wantSaid(t *testing.T, said []string, want string) {
	t.Helper()
	if got := counted(said); got != want {
		t.Fatalf("the passes said %q, want %q", got, want)
	}
}

// wantOwed fails unless the session is still owed its wake and no try was
// made at it.
func (f *owedAskFixture) wantOwed(t *testing.T) {
	t.Helper()
	if len(f.tries) != 0 || f.state(t).PendingWake == nil {
		t.Fatalf("%d tries, owed %+v; want none and a wake still owed", len(f.tries), f.state(t).PendingWake)
	}
}

// Every pass writes a line while an owed wake isn't sent, as for a dialog, and
// the line names the command that decided. Once the command says auto, the 10
// minutes count from the time it gives.
func TestOwedWakeWaitsFromWhenTheModeTurnedAuto(t *testing.T) {
	f := newOwedWake(t)
	f.setWord(t, "mode", "interactive")
	said := append(f.said(t, 5*time.Minute), f.said(t, 5*time.Minute)...)
	wantSaid(t, said, "leave interactive x2")
	f.wantOwed(t)
	lines := f.decisionLines(t)
	wantLine(t, lines[len(lines)-1], map[string]any{"command": ".niwa/answers/word.sh", "answers": "[mode=interactive]", "mode_source": "workspace"})

	since := f.now()
	f.setWord(t, "mode", "auto")
	f.setExtra(t, "mode", autoFrom(since))
	said = append(f.said(t, 5*time.Minute), f.said(t, 5*time.Minute)...)
	wantSaid(t, said, "leave too-soon x2")
	f.wantOwed(t)
	if got := f.state(t).AutoSince; !got.Equal(since) {
		t.Errorf("auto_since = %v, want %v", got, since)
	}
	f.said(t, 0)
	if !f.woken || len(f.tries) != 1 {
		t.Errorf("woken %v after %d tries, want one try 10 minutes after the mode turned auto", f.woken, len(f.tries))
	}
}

// A command that can't answer sends nothing and costs nothing: the wake stays
// owed, the kept auto time stays, and the wake goes out once it answers.
func TestOwedWakeStaysOwedWhileTheCommandCantAnswer(t *testing.T) {
	for name, c := range map[string]struct{ script, reason string }{
		"it fails":         {"echo no backend >&2\nexit 1\n", "answer-failed"},
		"it doesn't know":  {modeAnswerScript(`"answer":"undecided"`), "answer-undecided"},
		"it gives no time": {modeAnswerScript(`"answer":"auto"`), "answer-unreadable"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOwedWake(t)
			kept := f.state(t).AutoSince
			f.script(t, "word.sh", c.script)
			said := append(f.said(t, 5*time.Minute), f.said(t, 5*time.Minute)...)
			wantSaid(t, said, "cant-tell "+c.reason+" x2")
			f.wantOwed(t)
			if got := f.state(t).AutoSince; !got.Equal(kept) || got.IsZero() {
				t.Errorf("auto_since = %v, want it left at %v", got, kept)
			}
			f.script(t, "word.sh", wordScript)
			f.wantWoken(t)
		})
	}
}

// hostActs is the times of the acts the host's file counts toward its hour.
func hostActs(t *testing.T, home string) []time.Time {
	t.Helper()
	h, err := observe.ReadUnstickHost(home)
	if err != nil {
		t.Fatal(err)
	}
	return h.Acts
}

// A command that gives a later since at every ask never lets the wait end: no
// wake, no act counted, and the wake is dropped a day after the stop.
func TestOwedWakeOfAMovingSinceGoesStale(t *testing.T) {
	f := newOwedWake(t)
	before := hostActs(t, f.home)
	var said []string
	for range 49 {
		f.setExtra(t, "mode", autoFrom(f.now()))
		said = append(said, f.said(t, 30*time.Minute)...)
	}
	wantSaid(t, said, "leave too-soon x48, cant-tell wake-stale x1")
	after := hostActs(t, f.home)
	if len(f.tries) != 0 || len(before) != 1 || !slices.Equal(after, before) {
		t.Errorf("%d tries, the host's acts went from %v to %v; want none counted", len(f.tries), before, after)
	}
}

// A mode that turns auto between the pass's ask and the act's still refuses
// the act, and the next pass decides from the new time.
func TestOwedWakeRefusedAtTheRecheckIsDecidedFromTheNewTime(t *testing.T) {
	f := newOwedWake(t)
	since := f.now()
	f.recheck = func() { f.setExtra(t, "mode", autoFrom(since)) }
	wantSaid(t, f.said(t, 9*time.Minute), "cant-tell mode-changed x1, leave too-soon x1")
	if len(f.tries) != 1 || f.woken {
		t.Fatalf("%d tries, woken %v; want one refused", len(f.tries), f.woken)
	}
	wantSaid(t, f.said(t, time.Minute), "leave too-soon x1")
	if got := f.state(t).AutoSince; !got.Equal(since) {
		t.Errorf("auto_since = %v, want %v", got, since)
	}
	f.said(t, 0)
	if !f.woken {
		t.Error("the wake wasn't sent 10 minutes after the new time")
	}
}

// A command that always answers "auto since 15 minutes ago" lets every pass
// try the wake, and gives every act a later since than its pass read. The
// wake is then tried at most once in 10 minutes and none of the tries counts
// toward the host's hour, so another session's wake still goes out.
func TestOwedWakeOfASlidingSinceLeavesTheHostItsActs(t *testing.T) {
	f := newOwedWake(t)
	before := hostActs(t, f.home)
	f.recheck = func() { f.setExtra(t, "mode", autoFrom(f.now().Add(-15*time.Minute+time.Second))) }
	var at []time.Time
	for range 25 {
		f.setExtra(t, "mode", autoFrom(f.now().Add(-15*time.Minute)))
		now, tried := f.now(), len(f.tries)
		f.said(t, 2*time.Minute)
		for range f.tries[tried:] {
			at = append(at, now)
		}
	}
	if len(at) != 5 || f.woken {
		t.Errorf("tried at %v, woken %v; want 5 refused tries in 50 minutes", at, f.woken)
	}
	for i := 1; i < len(at); i++ {
		if at[i].Sub(at[i-1]) < observe.RefusedWait {
			t.Errorf("tried at %v and again at %v, less than %v later", at[i-1], at[i], observe.RefusedWait)
		}
	}
	if after := hostActs(t, f.home); len(before) != 1 || !slices.Equal(after, before) {
		t.Errorf("the host's acts went from %v to %v; want none of the tries counted", before, after)
	}

	f.oweSlow(t)
	f.setExtra(t, "mode", autoFrom(f.now().Add(-15*time.Minute)))
	f.said(t, 0)
	select {
	case <-f.slowWoken:
	case <-time.After(5 * time.Second):
		t.Errorf("the other session's wake wasn't sent: %v", f.linesFor(t, slowTestSession))
	}
}

// The pass and the act ask the command about an owed wake in the same words:
// the kind of the dialog the stop was for, no call and no first-seen time.
func TestOwedWakeIsAskedAboutInTheActsWords(t *testing.T) {
	f := newOwedWake(t)
	last := filepath.Join(f.root, ".niwa", "answers", "last-mode.json")
	if err := os.Remove(last); err != nil {
		t.Fatal(err)
	}
	var byPass []byte
	f.recheck = func() {
		byPass, _ = os.ReadFile(last)
		_ = os.Remove(last)
	}
	f.wantWoken(t)
	byAct, err := os.ReadFile(last)
	if err != nil {
		t.Fatal(err)
	}
	if string(byPass) != string(byAct) {
		t.Errorf("the pass asked\n%s\nthe act asked\n%s", byPass, byAct)
	}
	if want := `"dialog":{"kind":"question","call_id":"","first_seen":"0001-01-01T00:00:00Z"}`; !strings.Contains(string(byPass), want) {
		t.Errorf("the pass asked %s, want %s in it", byPass, want)
	}
}

// What drops an owed wake does so before the command is asked.
func TestOwedWakeThatIsDroppedAsksNothing(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*owedAskFixture)
		said   string
	}{
		"opened by a person":     {func(f *owedAskFixture) { f.opened = true }, "cant-tell wake-stale x1"},
		"stopped with niwa stop": {func(f *owedAskFixture) { f.standing = observe.WhyStoppedOnPurpose }, "leave stopped-on-purpose x1"},
		"a day old":              {func(f *owedAskFixture) { f.advance(observe.PendingWakeMaxAge) }, "cant-tell wake-stale x1"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOwedWake(t)
			c.change(f)
			wantSaid(t, f.said(t, 0), c.said)
			if asked := f.asked(t); len(asked) != 0 {
				t.Errorf("the command was asked %v", asked)
			}
			if f.state(t).PendingWake != nil || len(f.tries) != 0 {
				t.Errorf("owed %+v after %d tries, want it dropped", f.state(t).PendingWake, len(f.tries))
			}
		})
	}
}

// Without final_say niwa's own record decides about an owed wake, and the pass
// doesn't ask the command.
func TestOwedWakeWithoutFinalSayAsksNothing(t *testing.T) {
	for _, mode := range []string{observe.ModeAuto, observe.ModeInteractive} {
		t.Run(mode, func(t *testing.T) {
			f := newOwedAskFixture(t)
			f.writeConfig(t, answersTable("mode", f.script(t, "word.sh", wordScript)))
			f.setWord(t, "mode", "auto")
			f.setExtra(t, "mode", oldSince)
			f.stopUnwoken(t)
			f.asked(t)
			f.facts.Mode.Value = mode
			// The act has a check of its own, so the pass's asks are read
			// before it runs.
			asked := []string{"nothing read"}
			f.recheck = func() { asked = f.asked(t) }
			said := f.said(t, 0)
			if mode == observe.ModeInteractive {
				wantSaid(t, said, "leave interactive x1")
				asked = f.asked(t)
			}
			if len(asked) != 0 {
				t.Errorf("the pass asked the command %v", asked)
			}
			if want := mode == observe.ModeAuto; f.woken != want {
				t.Errorf("woken %v, want %v: %s", f.woken, want, counted(said))
			}
			if st := f.state(t); !st.AutoSince.IsZero() {
				t.Errorf("auto_since = %v, want none", st.AutoSince)
			}
		})
	}
}

// Owed wakes and dialogs share a pass's time for commands. A command that uses
// it all up on one owed wake doesn't keep the session after it waiting for
// good: the next pass asks about that one first.
func TestASlowAnswerOnAnOwedWakeLetsTheOthersGoFirstNext(t *testing.T) {
	// addSlow puts a second session beside the fixture's that is owed a wake
	// too and is decided before it, and has every answer cost a whole pass's
	// time from then on.
	addSlow := func(t *testing.T, f *owedAskFixture) {
		t.Helper()
		f.oweSlow(t)
		// The second session reads interactive, so nothing is sent to it.
		// Its answer is in the script, since an act asks while a pass does.
		cmd := f.script(t, "slow.sh", "if [ \"$NIWA_SESSION_ID\" = "+slowTestSession+" ]; then\n"+modeAnswerScript(`"answer":"interactive"`)+"exit\nfi\n"+wordScript)
		f.setWord(t, "mode", "auto")
		f.writeConfig(t, modeFinalSay(cmd))
		f.setExtra(t, "mode", oldSince)
		costEachRun(t, answerPassBudget)
	}
	// passSkips runs a pass that has no time left for the fixture's session.
	passSkips := func(t *testing.T, f *owedAskFixture) {
		t.Helper()
		if err := f.w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		slow, lines := f.linesFor(t, slowTestSession), f.decisionLines(t)
		if len(slow) != 1 || len(lines) == 0 {
			t.Fatalf("lines = %v for the first session and %v for the other", slow, lines)
		}
		wantLine(t, slow[0], map[string]any{"decision": "leave", "reason": "interactive", "answers": "[mode=interactive]"})
		wantLine(t, lines[len(lines)-1], map[string]any{"decision": "cant-tell", "reason": "answer-timeout", "detail": "pass budget spent"})
		f.advance(2 * time.Minute)
	}

	t.Run("another owed wake", func(t *testing.T) {
		f := newOwedWake(t)
		addSlow(t, f)
		passSkips(t, f)
		f.wantOwed(t)
		if said := f.tick(t, 0); !f.woken {
			t.Errorf("the second pass didn't send the other wake: %s", counted(said))
		}
	})
	t.Run("a dialog", func(t *testing.T) {
		f := newOwedAskFixture(t)
		addSlow(t, f)
		passSkips(t, f)
		// The second pass acts on the dialog.
		f.stopUnwoken(t)
	})
}
