package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// A session the watcher stopped and couldn't wake is owed its wake. These
// tests run the real pass on an armed throwaway home, with a mode command that
// has final_say. The act is a stand-in that stops the session on its first
// call without waking it, and from then on runs the act's own mode re-check
// (actMode) and reports the wake as delivered when that lets it through.

// owedWakeFixture is an answerFixture on an armed host.
type owedWakeFixture struct {
	*answerFixture
	listing listingRunner
	// stopping is closed once the act has stopped the session.
	stopping chan struct{}
	stopped  bool
	tries    []observe.UnstickRequest
	woken    bool
}

func newOwedWakeFixture(t *testing.T) *owedWakeFixture {
	t.Helper()
	f := &owedWakeFixture{answerFixture: newAnswerFixture(t, ""), stopping: make(chan struct{})}
	armThrowawayHome(t, f.home, f.now)
	log := filepath.Join(f.home, "daemon.log")
	line := "[2026-12-12T03:30:00.000Z] [bg] bg settled " + answerTestSession[:8] + " (killed)\n"
	if err := os.WriteFile(log, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := f.config()
	f.listing = cfg.Reader.(listingRunner)
	cfg.Reader = f
	cfg.DaemonLog = log
	cfg.Trees = func(context.Context, []observe.TreeQuery) map[string]observe.TreeReading {
		return map[string]observe.TreeReading{answerTestSession: {Tree: observe.TreeQuiet}}
	}
	cfg.WakeLedgered = func(observe.Marker, time.Time, time.Time) (bool, bool) { return true, true }
	cfg.Unstick = f.act
	f.w = observe.NewWatcher(cfg, "v")
	return f
}

// armThrowawayHome arms the temporary home on a record of finished stops.
func armThrowawayHome(t *testing.T, home string, now time.Time) {
	t.Helper()
	day := now.AddDate(0, 0, -1)
	var b strings.Builder
	for i := range observe.MinStops {
		fmt.Fprintf(&b, `{"t":%q,"kind":"session","session":"%08x-1111-4000-8000-000000000000","watched":true,"class":"finished","reason":"seeded"}`+"\n",
			day.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano), i)
	}
	path := filepath.Join(hostdir.ObserverRecordDir(home), day.Format("2006-01-02")+".jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	by := observe.ArmedBy{User: "arming-user", Attribution: attribution.Attribution{Kind: attribution.Person, Evidence: "test"}}
	if _, err := observe.Arm(home, true, by, nil, now); err != nil {
		t.Fatal(err)
	}
}

// List shows the session on its dialog until the act stopped it.
func (f *owedWakeFixture) List(ctx context.Context) (runner.Listing, error) {
	if f.stopped {
		return runner.Listing{Rows: []runner.Row{{ID: answerTestSession[:8], SessionID: answerTestSession, State: "stopped"}}}, nil
	}
	return f.listing.List(ctx)
}

func (f *owedWakeFixture) Version(ctx context.Context) (string, error) { return f.listing.Version(ctx) }

// act is the watcher's acting function.
func (f *owedWakeFixture) act(_ context.Context, m observe.Marker, req observe.UnstickRequest) observe.UnstickResult {
	if !req.Finish {
		defer close(f.stopping)
		return observe.UnstickResult{State: "wake-failed", Stopped: true, StoppedAt: f.now, TurnID: "turn-1"}
	}
	f.tries = append(f.tries, req)
	a, err := actMode(newActAnswerGate(f.home, true), m, req, f.now)
	if err != nil {
		var hr *retaskHookRefusal
		if !errors.As(err, &hr) {
			return observe.UnstickResult{State: "unexpected: " + err.Error()}
		}
		return observe.UnstickResult{State: hr.Reason, Reason: hr.Reason, Question: hr.Question, Command: hr.Command, Detail: hr.Detail, Answers: a.Answers}
	}
	mode := f.facts.Mode.Value
	if a.Decides() {
		mode = a.Mode
	}
	if mode != observe.ModeAuto {
		return observe.UnstickResult{State: string(observe.WhyInteractive), Reason: string(observe.WhyInteractive), Answers: a.Answers}
	}
	f.woken = true
	return observe.UnstickResult{State: observe.OutcomeDelivered, Sent: true}
}

// tick runs passes at one time until the act one of them started, if any, is
// settled, then moves the clock on by d. It returns the reasons of the
// session's decision lines the passes wrote.
func (f *owedWakeFixture) tick(t *testing.T, d time.Duration) []string {
	t.Helper()
	before := len(f.decisionLines(t))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := f.w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		if f.state(t).InFlight.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the act never settled")
		}
		time.Sleep(time.Millisecond)
	}
	var out []string
	for _, l := range f.decisionLines(t)[before:] {
		out = append(out, fmt.Sprintf("%v %v", l["decision"], l["reason"]))
	}
	f.now = f.now.Add(d)
	return out
}

// stopUnwoken runs the pass whose act stops the session. The next pass settles
// that act, and from then on the session is owed its wake.
func (f *owedWakeFixture) stopUnwoken(t *testing.T) {
	t.Helper()
	if err := f.w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.stopping:
	case <-time.After(5 * time.Second):
		t.Fatalf("the pass started no act: %v", f.decisionLines(t))
	}
	f.stopped = true
	f.now = f.now.Add(2 * time.Minute)
}

// wantWoken runs a pass every half hour until the session is woken, and fails
// with what the passes said when a day goes by without it.
func (f *owedWakeFixture) wantWoken(t *testing.T) {
	t.Helper()
	var said []string
	for range 49 {
		said = append(said, f.tick(t, 30*time.Minute)...)
		if f.woken {
			return
		}
	}
	t.Fatalf("the session was never woken: %d tries refused; the passes said %s", len(f.tries), counted(said))
}

// counted is each run of equal strings with its length.
func counted(ss []string) string {
	var out []string
	for i := 0; i < len(ss); {
		j := i
		for j < len(ss) && ss[j] == ss[i] {
			j++
		}
		out = append(out, fmt.Sprintf("%s x%d", ss[i], j-i))
		i = j
	}
	return strings.Join(out, ", ")
}

func autoFrom(at time.Time) string { return `,"since":"` + at.Format(time.RFC3339) + `"` }

func TestOwedWakeIsSentAfterTheModeTurnedAutoAgain(t *testing.T) {
	t.Run("interactive and then auto", func(t *testing.T) {
		f := newOwedWakeFixture(t)
		f.writeConfig(t, modeFinalSay(f.script(t, "word.sh", wordScript)))
		f.setWord(t, "mode", "auto")
		f.setExtra(t, "mode", oldSince)
		f.stopUnwoken(t)

		f.setWord(t, "mode", "interactive")
		said := f.tick(t, 30*time.Minute)
		if f.woken || f.state(t).PendingWake == nil {
			t.Fatalf("woken %v, owed %+v: %s", f.woken, f.state(t).PendingWake, counted(said))
		}
		f.setWord(t, "mode", "auto")
		f.setExtra(t, "mode", autoFrom(f.now))
		f.wantWoken(t)
	})

	t.Run("set to auto by hand", func(t *testing.T) {
		f := newOwedWakeFixture(t)
		f.writeConfig(t, modeFinalSay(f.script(t, "word.sh", wordScript)))
		f.setWord(t, "mode", "auto")
		f.setExtra(t, "mode", oldSince)
		f.stopUnwoken(t)

		ownModeFacts(t, clidoc.ModeFact{Value: observe.ModeAuto, SetBy: clidoc.ModeSetByPerson, SetAt: f.now.Format(time.RFC3339)})
		f.wantWoken(t)
	})

	t.Run("final_say turned on after the stop", func(t *testing.T) {
		f := newOwedWakeFixture(t)
		cmd := f.script(t, "word.sh", wordScript)
		f.writeConfig(t, answersTable("mode", cmd))
		f.setWord(t, "mode", "auto")
		f.setExtra(t, "mode", oldSince)
		f.stopUnwoken(t)

		f.writeConfig(t, modeFinalSay(cmd))
		f.wantWoken(t)
	})
}

func TestOwedWakeFollowsTheCommandOverAnInteractiveRecord(t *testing.T) {
	f := newOwedWakeFixture(t)
	f.facts.Mode.Value = observe.ModeInteractive
	f.writeConfig(t, modeFinalSay(f.script(t, "word.sh", wordScript)))
	f.setWord(t, "mode", "auto")
	f.setExtra(t, "mode", oldSince)
	f.stopUnwoken(t)
	f.wantWoken(t)
}

// With the mode as it was at the stop, the first pass after it sends the wake.
func TestOwedWakeIsSentWhileTheModeStaysAuto(t *testing.T) {
	f := newOwedWakeFixture(t)
	f.writeConfig(t, modeFinalSay(f.script(t, "word.sh", wordScript)))
	f.setWord(t, "mode", "auto")
	f.setExtra(t, "mode", oldSince)
	f.stopUnwoken(t)
	f.wantWoken(t)
	if len(f.tries) != 1 {
		t.Errorf("%d tries, want 1", len(f.tries))
	}
}
