package observe

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// The tests in this file cover an act that was refused before it stopped or
// woke anything: what it leaves in the host's hourly history, and when its
// session is tried again.

// passClock is a clock that only moves when a test moves it, so the time
// between two passes is the test's to choose.
type passClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *passClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *passClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// passEvery is the time between two passes in these tests.
const passEvery = 2 * time.Minute

// passAndSettle makes one pass and, when it began an act for session, waits
// for the act to end, so the next pass settles it.
func (h *actHarness) passAndSettle(t *testing.T, session string) {
	t.Helper()
	pass(t, h.w)
	st, err := ReadUnstickState(h.home, session)
	if err != nil {
		t.Fatal(err)
	}
	if !st.InFlight.IsZero() {
		h.waitAct(t)
	}
}

// TestARefusedActLeavesRoomInTheHourlyLimit has one session's act refused
// no-authority over ten passes, on a host that began two other acts in the
// same hour. Nothing was stopped or woken, so the host still has room for
// another session's dialog, which the next pass acts on.
func TestARefusedActLeavesRoomInTheHourlyLimit(t *testing.T) {
	const sessC = "cccccccc-3333-4333-8333-333333333333"
	h := newActHarness(t, delivered, nil)
	clock := &passClock{t: armAt.Add(time.Minute)}
	h.w.cfg.Now = clock.now
	refused := UnstickResult{State: string(WhyNoAuthority), Reason: string(WhyNoAuthority)}
	acted := make(chan struct{}, 1)
	h.w.cfg.Unstick = func(ctx context.Context, m Marker, req UnstickRequest) UnstickResult {
		if m.SessionID == sessA {
			return refused
		}
		signal(acted)
		return h.f.unstick(ctx, m, req)
	}
	earlier := []time.Time{armAt.Add(-2 * time.Minute), armAt.Add(-time.Minute)}
	if err := WriteUnstickHost(h.home, UnstickHost{Acts: earlier}, armAt); err != nil {
		t.Fatal(err)
	}

	for range 10 {
		h.passAndSettle(t, sessA)
		clock.add(passEvery)
	}
	if n := len(decisionLines(t, h.home, sessA)); n == 0 {
		t.Fatal("no line for the refused session")
	}

	other := testMarker(sessC)
	other.DispatchID = "d-0003"
	if err := WriteMarker(hostdir.ObserverWatchedDir(h.home), other); err != nil {
		t.Fatal(err)
	}
	seen := armAt.Add(-time.Hour)
	if err := WriteUnstickState(h.home, sessC, UnstickState{Class: ClassPermissionPrompt, FirstSeen: seen, Updated: seen}); err != nil {
		t.Fatal(err)
	}
	h.r.listing = runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "sandbox request"), waitingRowFor(sessC, "sandbox request")}}
	pass(t, h.w)

	if got := lineWords(decisionLines(t, h.home, sessC)); len(got) != 0 {
		t.Fatalf("the other session's lines = %v, want its act begun; the host's history holds %d of %d acts", got, hostActs(t, h.home), HostActs)
	}
	select {
	case <-acted:
	case <-time.After(5 * time.Second):
		t.Fatal("the other session's act never ran")
	}
}
