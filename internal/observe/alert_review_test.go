package observe

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// TestARouteFlippedToWithholdMidStepSendsNoText sets a route that includes
// text, then switches it to withhold between the watcher's read (which
// builds the alert) and the sender's (which sends it), the way the sender
// in package cli reads it. The alert built with text is refused, stays due,
// and the next pass sends it withheld.
func TestARouteFlippedToWithholdMidStepSendsNoText(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	var mu sync.Mutex
	var sent []Alert
	flipped := false
	send := func(_ context.Context, a Alert) Fault {
		mu.Lock()
		defer mu.Unlock()
		if !flipped {
			flipped = true
			setTestRoute(t, home, true)
		}
		r, err := ReadAlertRoute(home)
		if err != nil {
			return FaultCredentialMissing
		}
		if r.WithholdText && !a.Withheld {
			return FaultRouteChanged
		}
		sent = append(sent, a)
		return FaultNone
	}
	w, _ := alertWatcher(t, home, []runner.Row{questionRow(sessU, "/home/dev/payroll", "payroll")}, &recordingSend{}, map[string]string{sessU: questionTranscript})
	w.cfg.Send = send
	runPasses(t, w, 1)
	mu.Lock()
	if len(sent) != 0 {
		t.Fatalf("the first pass sent %+v after the route turned to withhold", sent)
	}
	mu.Unlock()
	runPasses(t, w, 1)
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 || !sent[0].Withheld || sent[0].Kind != AlertFirst {
		t.Fatalf("the second pass sent %+v, want one withheld first alert", sent)
	}
	if text := sent[0].Title + sent[0].Body; strings.Contains(text, "payroll") {
		t.Errorf("the withheld alert holds the label: %q", text)
	}
}

// TestEachAcceptedSendIsStoredBeforeTheNext has two first alerts due in one
// pass; when the second is sent, the first's state is already on disk, so a
// watcher killed between them never sends the first again.
func TestEachAcceptedSendIsStoredBeforeTheNext(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	const other = "eeeeeeee-5555-4555-8555-555555555555"
	var calls int
	var storedBeforeSecond bool
	send := func(_ context.Context, a Alert) Fault {
		calls++
		if calls == 2 {
			kept, _ := ReadAlertStates(home)
			storedBeforeSecond = len(kept) == 1
		}
		return FaultNone
	}
	rows := []runner.Row{questionRow(sessU, "/p", ""), questionRow(other, "/q", "")}
	w, _ := alertWatcher(t, home, rows, &recordingSend{}, map[string]string{sessU: questionTranscript, other: questionTranscript})
	w.cfg.Send = send
	runPasses(t, w, 1)
	if calls != 2 {
		t.Fatalf("sent %d alerts, want 2", calls)
	}
	if !storedBeforeSecond {
		t.Error("the first accepted alert wasn't stored before the second send")
	}
	if kept, _ := ReadAlertStates(home); len(kept) != 2 {
		t.Errorf("the store holds %d states after the pass, want 2", len(kept))
	}
}

// TestSessionReportsArePrunedWithTheSession logs a message about a session,
// then runs a pass that no longer reads it: what was logged for it is
// forgotten, so the set never outgrows the sessions read.
func TestSessionReportsArePrunedWithTheSession(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	w, r := alertWatcher(t, home, []runner.Row{questionRow(sessU, "/p", "")}, &recordingSend{}, map[string]string{sessU: questionTranscript})
	runPasses(t, w, 1)
	w.reportSession(sessU, "a test message about "+sessU)
	w.reportSession("ffffffff-6666-4666-8666-666666666666", "a message about a session no pass read")
	r.set(runner.Listing{Rows: []runner.Row{}}, nil)
	runPasses(t, w, 1)
	if len(w.sessionReported) != 0 {
		t.Errorf("sessionReported after the session went = %v", w.sessionReported)
	}
}
