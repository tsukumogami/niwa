package cli

import (
	"context"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The wake's alerts: what the pass sends a person after its deliveries, the
// marks it keeps of them, and what niwa wake status says of each.

// alertRecorder stands in for the shared send: it keeps every alert it is
// handed and answers with the next of faults, then with fault.
type alertRecorder struct {
	mu     sync.Mutex
	alerts []observe.Alert
	faults []observe.Fault
	fault  observe.Fault
	delay  time.Duration
	// before, when set, runs at each send, before it answers.
	before func()
}

func (r *alertRecorder) install(t *testing.T) {
	t.Helper()
	old, oldHost := wakeAlertSend, wakeAlertHost
	t.Cleanup(func() { wakeAlertSend, wakeAlertHost = old, oldHost })
	wakeAlertHost = func() string { return "build-1" }
	wakeAlertSend = func(string) func(context.Context, observe.Alert) observe.Fault {
		return func(_ context.Context, a observe.Alert) observe.Fault {
			if r.before != nil {
				r.before()
			}
			if r.delay > 0 {
				time.Sleep(r.delay)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			r.alerts = append(r.alerts, a)
			if len(r.faults) > 0 {
				f := r.faults[0]
				r.faults = r.faults[1:]
				return f
			}
			return r.fault
		}
	}
}

func (r *alertRecorder) sent() []observe.Alert {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]observe.Alert(nil), r.alerts...)
}

const (
	wakeAlertTestURL   = "https://ntfy.example.test/niwa-wake-topic-z7k"
	wakeAlertTestToken = "tk_wakealert_z7k"
)

// setWakeAlertRoute sets a route for home.
func setWakeAlertRoute(t *testing.T, home string) {
	t.Helper()
	if err := observe.WriteAlertRoute(home, observe.AlertRoute{Kind: observe.AlertKindNtfy, URL: wakeAlertTestURL, Token: wakeAlertTestToken, WithholdText: true}); err != nil {
		t.Fatal(err)
	}
}

// newAlertPassFixture is the pass fixture with the wake switch on, since the
// overdue and wake-limit alerts go out only while it is.
func newAlertPassFixture(t *testing.T) *wakePassFixture {
	t.Helper()
	f := newWakePassFixture(t)
	f.turnOn(t)
	return f
}

// writePassRecord writes rec as session's record in f's instance.
func writePassRecord(t *testing.T, f *wakePassFixture, session string, rec wake.Record) {
	t.Helper()
	rec.SessionID, rec.Instance = session, f.inst
	if err := wake.WriteRecord(f.home, wake.HeldInstanceLock(f.inst), rec); err != nil {
		t.Fatal(err)
	}
}

// alertedLines are the log's alerted lines, as session:kind:wait:outcome.
func alertedLines(t *testing.T, home string) []string {
	t.Helper()
	entries, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.Event == wake.EventAlerted {
			out = append(out, e.SessionID[:8]+":"+e.Reason+":"+e.WaitID+":"+e.Outcome)
		}
	}
	return out
}

func passStatus(t *testing.T, f *wakePassFixture) string {
	t.Helper()
	var out strings.Builder
	if err := printWakeStatus(f.home, &out, os.Stderr); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

var wakeLimitSince = time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)

// alertCases set up the pass fixture so its pass leaves a record making one
// kind of alert due for answerTestSession.
var alertCases = []struct {
	kind  string
	key   string
	setup func(t *testing.T, f *wakePassFixture)
}{
	{observe.WakeAlertRunningOverdue, passWait, func(t *testing.T, f *wakePassFixture) {
		since := time.Now().Add(-7 * time.Minute).UTC()
		writePassRecord(t, f, answerTestSession, wake.Record{WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonRunning, Met: []string{"time"}, HeldSince: &since})
		f.state = liveIdle
	}},
	{observe.WakeAlertWakeLimit, wakeLimitSince.Format(time.RFC3339), func(t *testing.T, f *wakePassFixture) {
		since := wakeLimitSince
		writePassRecord(t, f, answerTestSession, wake.Record{WaitID: "w-0", State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &since})
	}},
	{observe.WakeAlertOutcomeLost, passWait, func(t *testing.T, f *wakePassFixture) {
		at := time.Now().Add(-time.Minute).UTC()
		writePassRecord(t, f, answerTestSession, wake.Record{WaitID: passWait, State: wake.StateClaimed, Met: []string{"time"}, ClaimedAt: &at})
	}},
	{observe.WakeAlertKeptUpOverdue, passWait, func(t *testing.T, f *wakePassFixture) {
		since := time.Now().Add(-7 * time.Minute).UTC()
		writePassRecord(t, f, answerTestSession, wake.Record{WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonKeptUp, Met: []string{"time"}, HeldSince: &since})
		f.refusal = errors.New("the session is busy")
		f.refusalState = retaskBusy
		f.keptUp = true
	}},
	{observe.WakeAlertAttachedOverdue, attachHoldSince.Format(time.RFC3339), func(t *testing.T, f *wakePassFixture) {
		writeAttachOverdue(t, f, wakeReasonAttachedOverdue, attachHoldSince)
	}},
	{observe.WakeAlertAttachUnknownOverdue, attachHoldSince.Format(time.RFC3339), func(t *testing.T, f *wakePassFixture) {
		writeAttachOverdue(t, f, wakeReasonAttachUnknownOverdue, attachHoldSince)
	}},
}

var attachHoldSince = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

// writeAttachOverdue leaves an attach overdue hold that began at since, and
// has the pass refuse the session as busy so the record stands as written.
func writeAttachOverdue(t *testing.T, f *wakePassFixture, reason string, since time.Time) {
	t.Helper()
	writePassRecord(t, f, answerTestSession, wake.Record{WaitID: passWait, State: wake.StateHeld, Reason: reason, Met: []string{"time"}, HeldSince: &since})
	f.refusal = errors.New("the session is busy")
	f.refusalState = retaskBusy
}

// An attach overdue alert goes out once per hold: passes over the same hold
// send nothing more, and a later hold for the same wait, with a new
// held_since, sends one more.
func TestWakeAlertAttachOverdueOncePerHold(t *testing.T) {
	for _, reason := range []string{wakeReasonAttachedOverdue, wakeReasonAttachUnknownOverdue} {
		t.Run(reason, func(t *testing.T) {
			f := newAlertPassFixture(t)
			rec := &alertRecorder{}
			rec.install(t)
			setWakeAlertRoute(t, f.home)
			writeAttachOverdue(t, f, reason, attachHoldSince)
			f.run(t)
			f.run(t)
			if n := len(rec.sent()); n != 1 {
				t.Fatalf("%d alerts over one hold, want 1", n)
			}
			writeAttachOverdue(t, f, reason, attachHoldSince.Add(time.Hour))
			f.run(t)
			f.run(t)
			sent := rec.sent()
			if len(sent) != 2 {
				t.Fatalf("%d alerts after a later hold, want 2", len(sent))
			}
			if sent[1].Title != sent[0].Title {
				t.Errorf("the later hold's alert = %q, want the same kind as %q", sent[1].Title, sent[0].Title)
			}
		})
	}
}

// Each kind is sent once, after the pass's deliveries, withheld and naming
// the short id, the host and the wait; the next pass sends no second one,
// and status says it was sent.
func TestWakeAlertEachKindOnce(t *testing.T) {
	for _, tc := range alertCases {
		t.Run(tc.kind, func(t *testing.T) {
			f := newAlertPassFixture(t)
			rec := &alertRecorder{}
			rec.install(t)
			setWakeAlertRoute(t, f.home)
			tc.setup(t, f)
			f.run(t)
			sent := rec.sent()
			if len(sent) != 1 {
				t.Fatalf("%d alerts sent, want 1", len(sent))
			}
			a := sent[0]
			if !a.Withheld || !strings.Contains(a.Title, answerTestSession[:8]) || !strings.Contains(a.Title, "build-1") || !strings.Contains(a.Body, passWait) {
				t.Fatalf("alert = %+v", a)
			}
			if f.sent != 0 {
				t.Fatalf("%d turns sent", f.sent)
			}
			marks, err := wake.ReadAlertMarks(f.home, answerTestSession)
			if err != nil {
				t.Fatal(err)
			}
			if m := marks.Marks[tc.kind]; m.State != wake.AlertSent || m.Key != tc.key || m.Tries != 1 {
				t.Fatalf("mark = %+v", m)
			}
			// The wake-limit hold names the wait the pass read, though its
			// count began under an earlier one.
			want := []string{answerTestSession[:8] + ":" + tc.kind + ":" + passWait + ":sent"}
			if got := alertedLines(t, f.home); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("alerted lines = %v, want %v", got, want)
			}
			if st := passStatus(t, f); !strings.Contains(st, "; alert sent at ") {
				t.Fatalf("status = %q, want the alert sent", st)
			}

			f.run(t)
			if n := len(rec.sent()); n != 1 {
				t.Fatalf("%d alerts after a second pass, want 1", n)
			}
			if got := alertedLines(t, f.home); len(got) != 1 {
				t.Fatalf("alerted lines after a second pass = %v", got)
			}
		})
	}
}

// With the switch off, a record that would make an overdue or wake-limit
// alert due sends nothing and marks nothing, and status says the pass is
// off; a lost wake, claimed while the switch was on, still alerts.
func TestWakeAlertSwitchOffSendsOnlyALostWake(t *testing.T) {
	since := time.Now().Add(-7 * time.Minute).UTC()
	off := map[string]wake.Record{
		observe.WakeAlertRunningOverdue:       {WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonRunningOverdue, Met: []string{"time"}, HeldSince: &since},
		observe.WakeAlertKeptUpOverdue:        {WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonKeptUpOverdue, Met: []string{"time"}, HeldSince: &since},
		observe.WakeAlertAttachedOverdue:      {WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonAttachedOverdue, Met: []string{"time"}, HeldSince: &since},
		observe.WakeAlertAttachUnknownOverdue: {WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonAttachUnknownOverdue, Met: []string{"time"}, HeldSince: &since},
		observe.WakeAlertWakeLimit:            {WaitID: "w-0", State: wake.StateHeld, Reason: wakeReasonWakeLimit, Wakes: wakeLimit, WakesSince: &wakeLimitSince, HeldSince: &since},
	}
	for kind, r := range off {
		t.Run(kind, func(t *testing.T) {
			f := newWakePassFixture(t)
			rec := &alertRecorder{}
			rec.install(t)
			setWakeAlertRoute(t, f.home)
			writePassRecord(t, f, passNoRecordSession, r)
			f.run(t)
			if n := len(rec.sent()); n != 0 {
				t.Fatalf("%d alerts sent with the switch off, want none", n)
			}
			if marks, err := wake.ReadAlertMarks(f.home, passNoRecordSession); err == nil && len(marks.Marks) != 0 {
				t.Fatalf("marks = %+v, want none", marks.Marks)
			}
			if got := wakeAlertStatus(f.home, passNoRecordSession, r); got != "; no alert sent: the wake pass is off on this host" {
				t.Fatalf("alert status = %q", got)
			}
		})
	}
	t.Run(observe.WakeAlertOutcomeLost, func(t *testing.T) {
		f := newWakePassFixture(t)
		rec := &alertRecorder{}
		rec.install(t)
		setWakeAlertRoute(t, f.home)
		at := time.Now().Add(-time.Minute).UTC()
		writePassRecord(t, f, answerTestSession, wake.Record{WaitID: passWait, State: wake.StateClaimed, Met: []string{"time"}, ClaimedAt: &at})
		f.run(t)
		if n := len(rec.sent()); n != 1 {
			t.Fatalf("%d alerts sent for a lost wake with the switch off, want 1", n)
		}
	})
}

// A wake-limit alert covers one run of ten wakes: after a person's turn
// starts the count again and ten more wakes reach the limit, a second one
// goes out.
func TestWakeAlertWakeLimitAgainAfterAPersonsTurn(t *testing.T) {
	f := newAlertPassFixture(t)
	rec := &alertRecorder{}
	rec.install(t)
	setWakeAlertRoute(t, f.home)
	first := wakeLimitSince
	writePassRecord(t, f, answerTestSession, wake.Record{WaitID: "w-0", State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &first})
	f.run(t)
	f.run(t)
	if n := len(rec.sent()); n != 1 {
		t.Fatalf("%d alerts for the first run of wakes, want 1", n)
	}
	// A person typed, and the count started again at that turn and reached
	// ten more.
	second := first.Add(3 * time.Hour)
	writePassRecord(t, f, answerTestSession, wake.Record{WaitID: "w-0", State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &second})
	f.run(t)
	if n := len(rec.sent()); n != 2 {
		t.Fatalf("%d alerts after ten more wakes, want 2", n)
	}
	marks, err := wake.ReadAlertMarks(f.home, answerTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if m := marks.Marks[observe.WakeAlertWakeLimit]; m.Key != second.Format(time.RFC3339) || m.State != wake.AlertSent {
		t.Fatalf("mark = %+v", m)
	}
}

// With no route set nothing is sent or marked and status says why; the
// first pass after a route is set sends it, while the hold stands.
func TestWakeAlertNoRouteThenARoute(t *testing.T) {
	f := newAlertPassFixture(t)
	rec := &alertRecorder{}
	rec.install(t)
	alertCases[0].setup(t, f)
	f.run(t)
	if n := len(rec.sent()); n != 0 {
		t.Fatalf("%d alerts sent with no route", n)
	}
	if _, err := wake.ReadAlertMarks(f.home, answerTestSession); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marks with no route: %v", err)
	}
	if got := alertedLines(t, f.home); len(got) != 0 {
		t.Fatalf("alerted lines with no route = %v", got)
	}
	if st := passStatus(t, f); !strings.Contains(st, "held (running-overdue)") || !strings.Contains(st, "; no alert sent: no alert route is set") {
		t.Fatalf("status = %q", st)
	}
	setWakeAlertRoute(t, f.home)
	if st := passStatus(t, f); !strings.Contains(st, "; alert not sent yet: the next pass sends it") {
		t.Fatalf("status with a route and no send yet = %q", st)
	}
	f.run(t)
	if n := len(rec.sent()); n != 1 {
		t.Fatalf("%d alerts once a route was set, want 1", n)
	}
}

// A send that ends unreachable or timed out is tried again on later passes,
// three tries in all, and then marked failed: no fourth try, and status
// shows the fault.
func TestWakeAlertRetriesThenFails(t *testing.T) {
	for _, fault := range []observe.Fault{observe.FaultUnreachable, observe.FaultTimedOut} {
		t.Run(string(fault), func(t *testing.T) {
			f := newAlertPassFixture(t)
			rec := &alertRecorder{fault: fault}
			rec.install(t)
			setWakeAlertRoute(t, f.home)
			alertCases[2].setup(t, f)
			for try := 1; try <= 2; try++ {
				f.run(t)
				st := passStatus(t, f)
				want := "; alert to be tried again (" + string(rune('0'+try)) + " of 3 tries, " + string(fault) + ")"
				if !strings.Contains(st, want) {
					t.Fatalf("status after try %d = %q, want %q", try, st, want)
				}
			}
			f.run(t)
			marks, err := wake.ReadAlertMarks(f.home, answerTestSession)
			if err != nil {
				t.Fatal(err)
			}
			if m := marks.Marks[observe.WakeAlertOutcomeLost]; m.State != wake.AlertFailed || m.Tries != 3 || m.Fault != string(fault) {
				t.Fatalf("mark after three tries = %+v", m)
			}
			if st := passStatus(t, f); !strings.Contains(st, "; alert failed ("+string(fault)+")") {
				t.Fatalf("status = %q", st)
			}
			f.run(t)
			f.run(t)
			if n := len(rec.sent()); n != 3 {
				t.Fatalf("%d tries, want 3", n)
			}
			lines := alertedLines(t, f.home)
			if len(lines) != 3 {
				t.Fatalf("alerted lines = %v", lines)
			}
			for _, l := range lines {
				if !strings.HasSuffix(l, ":"+string(fault)) {
					t.Errorf("alerted line %q doesn't end with the fault", l)
				}
			}
		})
	}
}

// Any other fault fails the alert at once: no later pass tries it again, and
// status shows the fault.
func TestWakeAlertOtherFaultFailsAtOnce(t *testing.T) {
	for _, fault := range []observe.Fault{observe.FaultRefused, observe.FaultCredentialMissing} {
		t.Run(string(fault), func(t *testing.T) {
			f := newAlertPassFixture(t)
			rec := &alertRecorder{fault: fault}
			rec.install(t)
			setWakeAlertRoute(t, f.home)
			alertCases[1].setup(t, f)
			f.run(t)
			f.run(t)
			if n := len(rec.sent()); n != 1 {
				t.Fatalf("%d tries, want 1", n)
			}
			marks, err := wake.ReadAlertMarks(f.home, answerTestSession)
			if err != nil {
				t.Fatal(err)
			}
			if m := marks.Marks[observe.WakeAlertWakeLimit]; m.State != wake.AlertFailed || m.Fault != string(fault) || m.Tries != 1 {
				t.Fatalf("mark = %+v", m)
			}
			if st := passStatus(t, f); !strings.Contains(st, "; alert failed ("+string(fault)+")") {
				t.Fatalf("status = %q", st)
			}
			if got := alertedLines(t, f.home); len(got) != 1 || !strings.HasSuffix(got[0], ":"+string(fault)) {
				t.Fatalf("alerted lines = %v", got)
			}
		})
	}
}

// The budget bounds the phase: once it is spent no more sends start, and the
// rest go out on the next pass.
func TestWakeAlertBudgetCutsTheRest(t *testing.T) {
	f := newAlertPassFixture(t)
	rec := &alertRecorder{delay: 60 * time.Millisecond}
	rec.install(t)
	oldBudget, oldMax := wakeAlertBudget, wakeAlertSendMax
	t.Cleanup(func() { wakeAlertBudget, wakeAlertSendMax = oldBudget, oldMax })
	wakeAlertBudget, wakeAlertSendMax = 30*time.Millisecond, 30*time.Millisecond
	setWakeAlertRoute(t, f.home)
	alertCases[1].setup(t, f)
	since := time.Now().Add(-time.Hour).UTC()
	writePassRecord(t, f, passNoRecordSession, wake.Record{WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonRunningOverdue, HeldSince: &since})
	f.run(t)
	if got := alertedLines(t, f.home); len(got) != 1 || !strings.HasPrefix(got[0], answerTestSession[:8]) {
		t.Fatalf("first pass's alerted lines = %v, want only the first in order", got)
	}
	f.run(t)
	got := alertedLines(t, f.home)
	if len(got) != 2 || !strings.HasPrefix(got[1], passNoRecordSession[:8]+":running-overdue") {
		t.Fatalf("alerted lines after the next pass = %v", got)
	}
}

// The alerts go after the deliveries: by the first send, the pass's wake has
// been delivered and settled.
func TestWakeAlertAfterDelivery(t *testing.T) {
	f := newAlertPassFixture(t)
	f.turnOn(t)
	rec := &alertRecorder{}
	var stateAtSend string
	rec.before = func() {
		r, err := wake.ReadRecord(f.home, answerTestSession)
		if err == nil {
			stateAtSend = r.State
		}
	}
	rec.install(t)
	setWakeAlertRoute(t, f.home)
	since := time.Now().Add(-time.Hour).UTC()
	writePassRecord(t, f, passNoRecordSession, wake.Record{WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonRunningOverdue, HeldSince: &since})
	f.run(t)
	if f.sent != 1 || len(rec.sent()) != 1 {
		t.Fatalf("sent %d turns and %d alerts, want 1 and 1", f.sent, len(rec.sent()))
	}
	if stateAtSend != wake.StateDelivered {
		t.Fatalf("the woken session's record read %q at the send, want delivered", stateAtSend)
	}
}

// The send runs outside every instance lock: with each wake's run holding
// its instance's real lock file, as retaskCore does, the woken session's
// lock is free to take at the send.
func TestWakeAlertSendsOutsideTheInstanceLock(t *testing.T) {
	f := newAlertPassFixture(t)
	f.turnOn(t)
	lockPath := workspace.InstanceLockPath(f.home, f.inst)
	inner := wakeRetaskCore
	wakeRetaskCore = func(ctx context.Context, v workerView, c retaskCaller) (retaskResult, error) {
		release, err := workspace.TryFileLock(workspace.InstanceLockPath(f.home, v.InstancePath), "wake test")
		if err != nil {
			return retaskResult{Outcome: retaskRefused, State: retaskConcurrency}, err
		}
		defer release()
		return inner(ctx, v, c)
	}
	rec := &alertRecorder{}
	var probeErr error
	probed := false
	rec.before = func() {
		release, err := workspace.TryFileLock(lockPath, "another niwa command")
		probeErr, probed = err, true
		if err == nil {
			release()
		}
	}
	rec.install(t)
	setWakeAlertRoute(t, f.home)
	since := time.Now().Add(-time.Hour).UTC()
	writePassRecord(t, f, passNoRecordSession, wake.Record{WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonRunningOverdue, HeldSince: &since})
	f.run(t)
	if f.sent != 1 || !probed {
		t.Fatalf("sent %d turns, probed %v; want one turn and a send", f.sent, probed)
	}
	if probeErr != nil {
		t.Fatalf("the instance lock was held at the send: %v", probeErr)
	}
}

// Through the real send to a local ntfy stand-in: neither the log nor status
// holds the route's URL or token.
func TestWakeAlertNamesNoURLOrToken(t *testing.T) {
	f := newAlertPassFixture(t)
	oldHost := wakeAlertHost
	t.Cleanup(func() { wakeAlertHost = oldHost })
	wakeAlertHost = func() string { return "build-1" }
	r, posts := ntfyStandIn(t, http.StatusOK)
	r.WithholdText = true
	if err := observe.WriteAlertRoute(f.home, r); err != nil {
		t.Fatal(err)
	}
	alertCases[0].setup(t, f)
	f.run(t)
	if *posts != 1 {
		t.Fatalf("the stand-in got %d posts, want 1", *posts)
	}
	log, err := os.ReadFile(wake.LogPath(f.home))
	if err != nil {
		t.Fatal(err)
	}
	st := passStatus(t, f)
	host := strings.TrimPrefix(r.URL, "https://")
	host = host[:strings.Index(host, "/")]
	for _, secret := range []string{"q9z", host, r.Token} {
		if strings.Contains(string(log), secret) || strings.Contains(st, secret) {
			t.Errorf("the log or status names %q", secret)
		}
	}
	if got := alertedLines(t, f.home); len(got) != 1 || !strings.HasSuffix(got[0], ":sent") {
		t.Fatalf("alerted lines = %v", got)
	}
}

// A pass that couldn't take the pass lock sends nothing and marks nothing.
func TestWakeAlertUnlockedPassSendsNothing(t *testing.T) {
	f := newAlertPassFixture(t)
	rec := &alertRecorder{}
	rec.install(t)
	old := wakeTryPassLock
	t.Cleanup(func() { wakeTryPassLock = old })
	wakeTryPassLock = func(string, string) (func(), error) { return nil, filelock.ErrLockUnsupported }
	setWakeAlertRoute(t, f.home)
	alertCases[0].setup(t, f)
	f.run(t)
	if n := len(rec.sent()); n != 0 {
		t.Fatalf("%d alerts sent by an unlocked pass", n)
	}
	if _, err := wake.ReadAlertMarks(f.home, answerTestSession); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marks written by an unlocked pass: %v", err)
	}
}

// Marks that can't be read send nothing, since niwa can't tell whether the
// alert went out, and status says so.
func TestWakeAlertUnreadableMarks(t *testing.T) {
	f := newAlertPassFixture(t)
	rec := &alertRecorder{}
	rec.install(t)
	setWakeAlertRoute(t, f.home)
	alertCases[0].setup(t, f)
	if err := wake.EnsureTree(f.home); err != nil {
		t.Fatal(err)
	}
	path, _ := wake.AlertMarksPath(f.home, answerTestSession)
	if err := os.WriteFile(path, []byte("not marks"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.run(t)
	if n := len(rec.sent()); n != 0 {
		t.Fatalf("%d alerts sent over unreadable marks", n)
	}
	if st := passStatus(t, f); !strings.Contains(st, "; niwa can't tell whether the alert was sent: its alert marks can't be read") {
		t.Fatalf("status = %q", st)
	}
}

// A record that makes no alert due adds nothing to its status line.
func TestWakeAlertStatusOnlyForTheThreeKinds(t *testing.T) {
	f := newAlertPassFixture(t)
	since := time.Now().UTC()
	for _, r := range []wake.Record{
		{WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonRunning, HeldSince: &since},
		{WaitID: passWait, State: wake.StateHeld, Reason: wakeReasonSwitchOff, HeldSince: &since},
		{WaitID: passWait, State: wake.StateDelivered, SettledAt: &since},
	} {
		if got := wakeAlertStatus(f.home, answerTestSession, r); got != "" {
			t.Errorf("%s %s: alert status = %q, want none", r.State, r.Reason, got)
		}
	}
}

// Only the pass, once it holds the pass lock, builds the lock's proof, and
// only the alert phase writes alert marks.
func TestWakeAlertMarksWrittenOnlyUnderThePassLock(t *testing.T) {
	proof := regexp.MustCompile(`wake\.HeldPassLock\(`)
	writes := regexp.MustCompile(`wake\.WriteAlertMarks\(`)
	for name, src := range cliSources(t) {
		if name != "wake.go" && proof.MatchString(src) {
			t.Errorf("%s builds the pass lock's proof; only runWakePass does, once it holds the lock", name)
		}
		if name != "wake_alerts.go" && writes.MatchString(src) {
			t.Errorf("%s writes alert marks; only the wake's alert phase does", name)
		}
	}
	if n := len(proof.FindAllString(cliSources(t)["wake.go"], -1)); n != 1 {
		t.Errorf("wake.go builds the pass lock's proof %d times, want 1", n)
	}
}
