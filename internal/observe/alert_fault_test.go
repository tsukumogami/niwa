package observe

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// TestSendFaultsLogOncePerKind holds a route that keeps failing to one log
// line per fault kind, however many passes hit it, with the send left due
// until the route works again.
func TestSendFaultsLogOncePerKind(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	send := &recordingSend{fault: FaultUnreachable}
	w, _ := alertWatcher(t, home, []runner.Row{questionRow(sessU, "/p", "")}, send, map[string]string{sessU: questionTranscript})
	var log strings.Builder
	w.cfg.Log = &log
	runPasses(t, w, 3)
	send.mu.Lock()
	send.fault = FaultRefused
	send.mu.Unlock()
	runPasses(t, w, 3)
	if got := strings.Count(log.String(), "couldn't be sent: unreachable"); got != 1 {
		t.Errorf("unreachable logged %d times:\n%s", got, log.String())
	}
	if got := strings.Count(log.String(), "couldn't be sent: refused"); got != 1 {
		t.Errorf("refused logged %d times:\n%s", got, log.String())
	}
	for _, leaked := range []string{alertURL, "ntfy.example.test", "tk_secret"} {
		if strings.Contains(log.String(), leaked) {
			t.Errorf("the log holds %q", leaked)
		}
	}
	send.mu.Lock()
	send.fault = FaultNone
	send.mu.Unlock()
	before := len(send.sent())
	runPasses(t, w, 2)
	if got := send.sent()[before:]; len(got) != 1 || got[0].Kind != AlertFirst {
		t.Errorf("once the route works the sends were %+v, want the one first alert", got)
	}
}

// silentSend never answers: it returns only when its context ends.
type silentSend struct {
	mu    sync.Mutex
	calls int
	each  []time.Duration
}

func (s *silentSend) send(ctx context.Context, _ Alert) Fault {
	start := time.Now()
	<-ctx.Done()
	s.mu.Lock()
	s.calls++
	s.each = append(s.each, time.Since(start))
	s.mu.Unlock()
	return FaultTimedOut
}

// TestSendStepKeepsToItsBudget times twenty due alerts against a route
// that never answers: the step ends within its budget and every send
// within its share, after the pass's record lines are written. The budget
// is scaled down from ten seconds and five so the test runs fast; the
// constants are checked against the design's figures.
func TestSendStepKeepsToItsBudget(t *testing.T) {
	if AlertSendBudget != 10*time.Second || AlertSendMax != 5*time.Second {
		t.Fatalf("budget %v and per-send %v, want 10s and 5s", AlertSendBudget, AlertSendMax)
	}
	home := testHome(t)
	setTestRoute(t, home, false)
	var rows []runner.Row
	for i := 0; i < 20; i++ {
		rows = append(rows, questionRow(fmt.Sprintf("%08x-0000-4000-8000-%012x", 0xd0000000+i, i), "/p", ""))
	}
	s := &silentSend{}
	w, _ := alertWatcher(t, home, rows, &recordingSend{}, nil)
	w.cfg.Send = s.send
	w.alertBudget, w.alertSendMax = 400*time.Millisecond, 200*time.Millisecond
	start := time.Now()
	runPasses(t, w, 1)
	if d := time.Since(start); d > time.Second {
		t.Errorf("the pass took %v with a 400ms send budget", d)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls == 0 {
		t.Fatal("nothing was sent")
	}
	for _, d := range s.each {
		if d > 300*time.Millisecond {
			t.Errorf("a send ran %v past its 200ms share", d)
		}
	}
	if n := len(recordLines(t, home)); n != 21 {
		t.Errorf("the record holds %d lines, want the pass line and 20 session lines", n)
	}
}
