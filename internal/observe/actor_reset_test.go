package observe

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// setClock is a clock that stands still until the test moves it.
type setClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *setClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *setClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

// resetHarness is an act harness whose clock the test sets, whose session
// has no kept state yet, and whose job state says the session asked nothing,
// so an idle row is a turn that ended with nothing waiting on a person.
type resetHarness struct {
	*actHarness
	clk *setClock
}

func newResetHarness(t *testing.T) *resetHarness {
	t.Helper()
	h := &resetHarness{actHarness: newActHarness(t, delivered, nil), clk: &setClock{t: armAt}}
	h.w.cfg.Now = h.clk.now
	if err := RemoveUnstickState(h.home, sessA); err != nil {
		t.Fatal(err)
	}
	jobs := t.TempDir()
	dir := filepath.Join(jobs, sessA[:8])
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"sessionId":"`+sessA+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.w.cfg.JobsDir = jobs
	return h
}

func (h *resetHarness) dialog() {
	h.r.listing = runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "sandbox request")}}
}

func (h *resetHarness) working() {
	h.r.listing = runner.Listing{Rows: []runner.Row{{ID: sessA[:8], SessionID: sessA, PID: 4243, Status: "busy", State: "working"}}}
}

func (h *resetHarness) idle() {
	h.r.listing = runner.Listing{Rows: []runner.Row{{ID: sessA[:8], SessionID: sessA, PID: 4243, Status: "idle", State: "working"}}}
}

// passAt runs a pass at armAt plus at.
func (h *resetHarness) passAt(t *testing.T, at time.Duration) {
	t.Helper()
	h.clk.set(armAt.Add(at))
	pass(t, h.w)
}

// actFrom stands the session on a prompt from at, lets it stand past the
// wait, and waits for the act that starts then. The act's outcome is drained
// on the caller's next pass.
func (h *resetHarness) actFrom(t *testing.T, at time.Duration) {
	t.Helper()
	h.dialog()
	h.passAt(t, at)
	h.passAt(t, at+DialogWait+time.Minute)
	h.waitAct(t)
}

// actCounts are the attempt counts of the session's act lines, in order.
func actCounts(t *testing.T, home string) []float64 {
	t.Helper()
	var out []float64
	for _, l := range decisionLines(t, home, sessA) {
		if l["decision"] == string(DecisionAct) {
			out = append(out, l["attempts"].(float64))
		}
	}
	return out
}

// twoAttempts runs two delivered acts, each settled on a pass that classes
// the session as working, and returns when the second was settled (at 25m).
func (h *resetHarness) twoAttempts(t *testing.T) {
	t.Helper()
	h.actFrom(t, 0)
	h.working()
	h.passAt(t, 12*time.Minute)
	h.actFrom(t, 13*time.Minute)
	h.working()
	h.passAt(t, 25*time.Minute)
	if got := actCounts(t, h.home); len(got) != 2 || got[1] != 2 {
		t.Fatalf("act lines after two attempts = %v", got)
	}
}

func TestWorkingRightAfterAWakeKeepsTheAttemptCount(t *testing.T) {
	h := newResetHarness(t)
	h.twoAttempts(t)
	h.actFrom(t, 26*time.Minute)
	h.working()
	h.passAt(t, 38*time.Minute)
	h.dialog()
	h.passAt(t, 39*time.Minute)
	h.passAt(t, 50*time.Minute)
	if got := actCounts(t, h.home); len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("act attempt counts = %v, want 1, 2, 3", got)
	}
	lines := decisionLines(t, h.home, sessA)
	if l := lines[len(lines)-1]; l["decision"] != string(DecisionLeave) || l["reason"] != string(WhyAttemptsUsed) {
		t.Fatalf("after three attempts: %v", l)
	}
	if n := len(h.f.requests()); n != 3 {
		t.Fatalf("acts = %d, want 3", n)
	}
}

func TestTheAttemptCountResets(t *testing.T) {
	t.Run("a turn that ended with nothing waiting", func(t *testing.T) {
		h := newResetHarness(t)
		h.twoAttempts(t)
		h.idle()
		h.passAt(t, 27*time.Minute)
		h.actFrom(t, 28*time.Minute)
		h.working()
		h.passAt(t, 40*time.Minute)
		if got := actCounts(t, h.home); got[len(got)-1] != 1 {
			t.Fatalf("no attempt-count reset after an ended turn: act attempt counts = %v, want the last 1", got)
		}
	})
	t.Run("person activity", func(t *testing.T) {
		h := newResetHarness(t)
		h.w.cfg.Facts = func(_ Marker, now time.Time) SessionFacts {
			f := readFacts()
			if at := armAt.Add(27 * time.Minute); !now.Before(at) {
				f.LastPersonActivity.Value = at
			}
			return f
		}
		h.twoAttempts(t)
		h.dialog()
		h.passAt(t, 26*time.Minute)
		h.passAt(t, 60*time.Minute)
		h.waitAct(t)
		h.working()
		h.passAt(t, 61*time.Minute)
		if got := actCounts(t, h.home); got[len(got)-1] != 1 {
			t.Fatalf("no attempt-count reset after person activity: act attempt counts = %v, want the last 1", got)
		}
	})
	// An unattributed turn holds the session, but it never resets the count:
	// a reset would only let the observer act more.
	t.Run("not an unattributed turn", func(t *testing.T) {
		h := newResetHarness(t)
		h.w.cfg.Facts = func(_ Marker, now time.Time) SessionFacts {
			f := readFacts()
			if at := armAt.Add(27 * time.Minute); !now.Before(at) {
				f.LastUnattributedActivity.Value = at
			}
			return f
		}
		h.twoAttempts(t)
		h.dialog()
		h.passAt(t, 26*time.Minute)
		h.passAt(t, 60*time.Minute)
		h.waitAct(t)
		h.working()
		h.passAt(t, 61*time.Minute)
		if got := actCounts(t, h.home); got[len(got)-1] != 3 {
			t.Fatalf("an unattributed turn reset the attempt count: act attempt counts = %v, want the last 3", got)
		}
	})
	t.Run("30 minutes with no dialog", func(t *testing.T) {
		h := newResetHarness(t)
		h.twoAttempts(t)
		h.passAt(t, 30*time.Minute)
		h.passAt(t, 50*time.Minute)
		h.actFrom(t, 55*time.Minute)
		h.working()
		h.passAt(t, 67*time.Minute)
		if got := actCounts(t, h.home); got[len(got)-1] != 1 {
			t.Fatalf("no attempt-count reset after 30 minutes: act attempt counts = %v, want the last 1", got)
		}
	})
	t.Run("the daily limit still holds", func(t *testing.T) {
		h := newResetHarness(t)
		var wakes []time.Time
		for i := 1; i <= DailyWakes; i++ {
			wakes = append(wakes, armAt.Add(-time.Duration(i)*time.Hour))
		}
		if err := WriteUnstickState(h.home, sessA, UnstickState{Attempts: 2, LastAttempt: armAt.Add(-time.Hour), Wakes: wakes, Updated: armAt}); err != nil {
			t.Fatal(err)
		}
		h.dialog()
		h.passAt(t, 0)
		lines := decisionLines(t, h.home, sessA)
		if l := lines[len(lines)-1]; l["reason"] != string(WhyDailyLimit) || l["attempts"] != 0.0 {
			t.Fatalf("no attempt-count reset kept the daily limit: %v, want daily-limit with 0 attempts", l)
		}
		if st := h.state(t); st.Attempts != 0 || len(st.Wakes) != DailyWakes {
			t.Fatalf("state = %+v, want the count reset and the wakes kept", st)
		}
	})
}

func TestAnOutcomeDrainedWhileTheStoreCantBeReadIsSettledLater(t *testing.T) {
	h := newResetHarness(t)
	h.actFrom(t, 0)
	dir := UnstickDir(h.home)
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	h.working()
	h.passAt(t, 12*time.Minute)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	h.passAt(t, 13*time.Minute)
	for _, l := range decisionLines(t, h.home, sessA) {
		if l["reason"] == string(WhyOutcomeLost) {
			t.Fatalf("settleAct leaves in_flight set when the store is unreadable: %v", l)
		}
	}
	l := lineWithOutcome(t, h.home)
	if l["decision"] != string(DecisionAct) || l["attempts"] != 1.0 {
		t.Fatalf("outcome line = %v", l)
	}
	if st := h.state(t); st.Attempts != 1 || !st.InFlight.IsZero() || len(st.Wakes) != 1 {
		t.Fatalf("state = %+v, want the outcome settled", st)
	}
}
