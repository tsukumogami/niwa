package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
)

const (
	wakeTestSession  = "sess-1"
	wakeTestInstance = "/w/inst-1"
	wakeTestWait     = "w-3f9a1c2b7d4e"
)

// wakeTestRun is a wakeRun whose switch is on and whose waits read answers
// with one met time item of wakeTestWait, unless the test changes either.
func wakeTestRun(t *testing.T) (*wakeRun, string) {
	t.Helper()
	home := t.TempDir()
	w := newWakeRun(home, wakeTarget{Root: "/w", SessionID: wakeTestSession, DispatchID: "d-1", WaitID: wakeTestWait})
	w.now = func() time.Time { return time.Date(2026, 12, 18, 10, 6, 0, 0, time.UTC) }
	w.readSw = func(string) (wake.Switch, error) {
		return wake.Switch{OnBy: wake.OnBy{User: "u", Attribution: attribution.Attribution{Kind: attribution.Person}}}, nil
	}
	w.asks = func(observe.Marker) wake.Answer { return metTimeAnswer(wakeTestWait) }
	return w, home
}

func metTimeAnswer(id string) wake.Answer {
	return wake.Answer{Kind: wake.InEffect, WaitID: id, Items: []wake.Item{{Kind: "time", At: "2026-12-18T10:05:00Z", Met: true}}}
}

func wakeTestSnapshot(state workerState) workerSnapshot {
	return workerSnapshot{View: workerView{SessionID: wakeTestSession, InstancePath: wakeTestInstance}, State: state}
}

func hookReason(t *testing.T, err error) string {
	t.Helper()
	var hr *retaskHookRefusal
	if !errors.As(err, &hr) {
		t.Fatalf("hook error = %v, want a *retaskHookRefusal", err)
	}
	return hr.Reason
}

func assertNoRecord(t *testing.T, home string) {
	t.Helper()
	if _, err := wake.ReadRecord(home, wakeTestSession); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a wake record exists: %v", err)
	}
}

func TestWakePreStopRefusals(t *testing.T) {
	ctx := context.Background()

	t.Run("switch off", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonSwitchOff {
			t.Fatalf("reason = %q", got)
		}
		assertNoRecord(t, home)
	})

	t.Run("live idle", func(t *testing.T) {
		w, home := wakeTestRun(t)
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(liveIdle))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
		assertNoRecord(t, home)
	})

	t.Run("already woken", func(t *testing.T) {
		w, home := wakeTestRun(t)
		rec := wake.Record{SessionID: wakeTestSession, WaitID: wakeTestWait, Instance: wakeTestInstance, State: wake.StateDelivered}
		if err := wake.WriteRecord(home, wake.HeldInstanceLock(wakeTestInstance), rec); err != nil {
			t.Fatal(err)
		}
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonAlreadyWoken {
			t.Fatalf("reason = %q", got)
		}
	})

	t.Run("not met", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.asks = func(observe.Marker) wake.Answer {
			return wake.Answer{Kind: wake.InEffect, WaitID: wakeTestWait, Items: []wake.Item{{Kind: "time", At: "2027-01-01T00:00:00Z"}}}
		}
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonNotMet {
			t.Fatalf("reason = %q", got)
		}
		assertNoRecord(t, home)
	})

	t.Run("passes a stopped session with a met wait", func(t *testing.T) {
		w, home := wakeTestRun(t)
		if err := w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry)); err != nil {
			t.Fatal(err)
		}
		assertNoRecord(t, home)
	})
}

func TestWakePreDeliverRefusesAChangedWait(t *testing.T) {
	w, home := wakeTestRun(t)
	w.asks = func(observe.Marker) wake.Answer { return metTimeAnswer("w-other") }
	if got := hookReason(t, w.preDeliver(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonWaitChanged {
		t.Fatalf("reason = %q", got)
	}
	assertNoRecord(t, home)
}

func TestWakeClaimThenDelivered(t *testing.T) {
	ctx := context.Background()
	w, home := wakeTestRun(t)
	snap := wakeTestSnapshot(stoppedWithEntry)
	if err := w.preDeliver(ctx, snap); err != nil {
		t.Fatal(err)
	}
	rec, err := wake.ReadRecord(home, wakeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateClaimed || rec.WaitID != wakeTestWait {
		t.Fatalf("record after the claim = %+v", rec)
	}
	if err := w.postCommit(ctx, snap, retaskResult{Outcome: retaskDelivered}); err != nil {
		t.Fatal(err)
	}
	rec, err = wake.ReadRecord(home, wakeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateDelivered || rec.SettledAt == nil {
		t.Fatalf("record after delivery = %+v", rec)
	}
	log, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 1 || log[0].Event != wake.EventDelivered || log[0].WaitID != wakeTestWait {
		t.Fatalf("log = %+v", log)
	}
	// A second run for the same wait refuses before it stops anything.
	w2, _ := wakeTestRun(t)
	w2.home = home
	if got := hookReason(t, w2.preStop(ctx, snap)); got != wakeReasonAlreadyWoken {
		t.Fatalf("second run's reason = %q", got)
	}
}

func TestWakeRefusedAfterClaimRestoresTheRecord(t *testing.T) {
	ctx := context.Background()
	w, home := wakeTestRun(t)
	snap := wakeTestSnapshot(stoppedWithEntry)
	if err := w.preDeliver(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := w.postCommit(ctx, snap, retaskResult{Outcome: retaskRefused, State: retaskBusy}); err != nil {
		t.Fatal(err)
	}
	assertNoRecord(t, home)
	log, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 1 || log[0].Event != wake.EventRefused || log[0].Reason != retaskBusy {
		t.Fatalf("log = %+v", log)
	}
}

func TestWakeUnconfirmedIsNeverSentAgain(t *testing.T) {
	ctx := context.Background()
	w, home := wakeTestRun(t)
	snap := wakeTestSnapshot(stoppedWithEntry)
	if err := w.preDeliver(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := w.postCommit(ctx, snap, retaskResult{Outcome: retaskUnconfirmed, State: retaskWakeUnconfirmed}); err != nil {
		t.Fatal(err)
	}
	rec, err := wake.ReadRecord(home, wakeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateSentUnconfirmed || !wake.Woken(rec.State) {
		t.Fatalf("record = %+v", rec)
	}
}

// The wake's caller kind is accepted for a stopped worker, and for a live
// idle one only so its PreStop can refuse it; never for one busy or waiting.
func TestWakeDelivererAccepts(t *testing.T) {
	var d resumeWakeDeliverer
	for state, want := range map[workerState]bool{
		stoppedWithEntry: true, liveIdle: true, liveBusy: false, liveWaiting: false,
	} {
		if got := d.Accepts(state, retaskCallerWake); got != want {
			t.Errorf("Accepts(%v, wake) = %v, want %v", state, got, want)
		}
	}
}

func TestWakeRetaskKind(t *testing.T) {
	if !runsOptionChecks(retaskCallerWake) {
		t.Error("the wake kind skips the launch option checks")
	}
	if got := retaskLockCommand(retaskCallerWake); got != "wake" {
		t.Errorf("lock holder = %q", got)
	}
}

// cliSources are the non-test Go files of this package, by name.
func cliSources(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[f] = string(b)
	}
	return out
}

// Only the wake's retask hooks, which run under the instance lock retaskCore
// holds, may build the lock proof or write a wake record.
func TestWakeRecordWritesOnlyInTheHooks(t *testing.T) {
	writes := regexp.MustCompile(`wake\.(HeldInstanceLock|WriteRecord|RemoveRecord)\(`)
	for name, src := range cliSources(t) {
		if name == "wake_hooks.go" {
			continue
		}
		if m := writes.FindString(src); m != "" {
			t.Errorf("%s calls %s; wake records are written only by wake_hooks.go's hooks", name, m)
		}
	}
}

// Every wake is delivered through retaskCore, never around it: the wake files
// reach no deliverer, launch or wake function of their own, and the one send
// the pass makes is wakeRetaskCore, which is retaskCore.
func TestWakeDeliversOnlyThroughRetaskCore(t *testing.T) {
	if reflect.ValueOf(wakeRetaskCore).Pointer() != reflect.ValueOf(retaskCore).Pointer() {
		t.Fatal("wakeRetaskCore is not retaskCore")
	}
	around := regexp.MustCompile(`\b(retaskWakeFunc|realRetaskWake|defaultRetaskDeliverer|resumeWakeDeliverer|resumeWakeArgs|\.Deliver\(|exec\.Command|os/exec|syscall\.Exec)`)
	src := cliSources(t)
	for _, name := range []string{"wake.go", "wake_hooks.go", "answers_waits.go"} {
		body, ok := src[name]
		if !ok {
			t.Fatalf("%s is missing", name)
		}
		if m := around.FindString(body); m != "" {
			t.Errorf("%s names %s: a wake must be delivered through retaskCore", name, m)
		}
	}
	calls := regexp.MustCompile(`\bwakeRetaskCore\(|\bretaskCore\(`)
	if n := len(calls.FindAllString(src["wake.go"], -1)); n != 1 {
		t.Errorf("wake.go calls retaskCore %d times, want exactly 1", n)
	}
	if calls.MatchString(src["wake_hooks.go"]) {
		t.Error("wake_hooks.go calls retaskCore; its hooks run inside it")
	}
}
