package observe

import (
	"context"
	"testing"
	"time"
)

// gatedUnstick is an acting function that stays in the act until release is
// closed, or its context ends.
type gatedUnstick struct {
	started chan struct{}
	release chan struct{}
	cut     chan struct{}
}

func newGatedUnstick() *gatedUnstick {
	return &gatedUnstick{started: make(chan struct{}, 1), release: make(chan struct{}), cut: make(chan struct{}, 1)}
}

func (g *gatedUnstick) unstick(ctx context.Context, _ Marker, _ UnstickRequest) UnstickResult {
	g.started <- struct{}{}
	select {
	case <-g.release:
		return delivered(UnstickRequest{})
	case <-ctx.Done():
		g.cut <- struct{}{}
		return UnstickResult{State: "interrupted"}
	}
}

func startGatedAct(t *testing.T, drain time.Duration) (*actHarness, *gatedUnstick, context.CancelFunc) {
	t.Helper()
	h := newActHarness(t, delivered, nil)
	g := newGatedUnstick()
	h.w.cfg.Unstick = g.unstick
	h.w.cfg.ActDrain = drain
	ctx, cancel := context.WithCancel(context.Background())
	h.w.Pass(ctx)
	select {
	case <-g.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the act never started")
	}
	return h, g, cancel
}

// A watcher told to stop while it acts doesn't cut the act off: the act
// keeps its context, the watcher waits for it, and its outcome is settled
// into the session's state and the record before the watcher is gone.
func TestAStoppingWatcherWaitsForTheActInFlight(t *testing.T) {
	h, g, cancel := startGatedAct(t, time.Minute)
	cancel() // what SIGTERM does to Run's context
	done := make(chan struct{})
	go func() { h.w.finishActs(); close(done) }()
	select {
	case <-done:
		t.Fatal("the watcher stopped with its act still running")
	case <-g.cut:
		t.Fatal("the act was cut off")
	case <-time.After(200 * time.Millisecond):
	}
	close(g.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never stopped after its act ended")
	}
	if st := h.state(t); !st.InFlight.IsZero() || st.Attempts != 1 {
		t.Fatalf("state = %+v, want the act settled", st)
	}
	if l := lineWithOutcome(t, h.home); l["outcome"] != OutcomeDelivered {
		t.Fatalf("outcome line = %v", l)
	}
	for _, l := range recordLines(t, h.home) {
		if l["kind"] == kindUnfinished {
			t.Fatalf("a finished act wrote a stop line: %v", l)
		}
	}
}

// Once ActDrain runs out the act is stopped through its context, and a
// stop line names its session, its class and how long the watcher waited.
func TestAStoppingWatcherStopsAnActPastItsBound(t *testing.T) {
	h, g, cancel := startGatedAct(t, 100*time.Millisecond)
	cancel()
	h.w.finishActs()
	select {
	case <-g.cut:
	case <-time.After(5 * time.Second):
		t.Fatal("the act's context never ended")
	}
	var stop map[string]any
	for _, l := range recordLines(t, h.home) {
		if l["kind"] == kindUnfinished {
			stop = l
		}
	}
	if stop == nil || stop["session"] != sessA || stop["class"] != string(ClassPermissionPrompt) || stop["pid"] != 77.0 || stop["waited"] == "" {
		t.Fatalf("stop line = %v", stop)
	}
}

// A stopping watcher starts no act it had queued.
func TestAStoppingWatcherStartsNoQueuedAct(t *testing.T) {
	ran := make(chan struct{}, 2)
	a := startActor(context.Background(), func(context.Context, Marker, UnstickRequest) UnstickResult {
		ran <- struct{}{}
		return UnstickResult{}
	}, time.Now)
	if job := a.stop(); job != nil {
		t.Fatalf("an idle actor had an act running: %+v", job)
	}
	a.enqueue(Marker{SessionID: sessA}, UnstickRequest{}, time.Now())
	select {
	case <-ran:
		t.Fatal("a stopping actor started a queued act")
	case <-time.After(100 * time.Millisecond):
	}
}
