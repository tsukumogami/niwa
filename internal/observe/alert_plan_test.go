package observe

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// planStep is one pass the planner table drives: the minutes since the
// first pass, whether the listing was readable, each session's reading, and
// the sends expected, as "kind:short id".
type planStep struct {
	at       int
	readable bool
	reads    []alertEntry
	want     []string
	// fail makes every send of this pass fail.
	fail bool
}

func pp(session string) alertEntry {
	return alertEntry{session: session, class: ClassPermissionPrompt, callID: "call-1"}
}

func withCall(e alertEntry, id string) alertEntry { e.callID = id; return e }

func qd(session string) alertEntry {
	return alertEntry{session: session, class: ClassQuestionDialog}
}

func cls(session string, c Class) alertEntry { return alertEntry{session: session, class: c} }

// runPlan drives planAlerts the way sendAlerts does, accepting every due
// send unless the step fails them, and returns each step's sends.
func runPlan(t *testing.T, steps []planStep) map[string]AlertState {
	t.Helper()
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	kept := map[string]AlertState{}
	for i, s := range steps {
		now := start.Add(time.Duration(s.at) * time.Minute)
		var got []string
		if s.readable {
			due, next := planAlerts(s.reads, kept, now)
			for _, d := range due {
				got = append(got, fmt.Sprintf("%s:%s", d.kind, shortID(d.session)))
				if s.fail {
					continue
				}
				if st, keep := accept(next[d.session], d, now); keep {
					next[d.session] = st
				} else {
					delete(next, d.session)
				}
			}
			kept = next
		}
		if !reflect.DeepEqual(got, s.want) && !(len(got) == 0 && len(s.want) == 0) {
			t.Fatalf("step %d (minute %d): sent %v, want %v", i, s.at, got, s.want)
		}
	}
	return kept
}

func TestPlanAlerts(t *testing.T) {
	a, u := sessA, sessU
	A, U := shortID(a), shortID(u)
	cases := map[string][]planStep{
		"first alert, then repeats at 15, 30 and 45 minutes and no more": {
			{at: 0, readable: true, reads: []alertEntry{pp(a)}, want: []string{"first:" + A}},
			{at: 2, readable: true, reads: []alertEntry{pp(a)}},
			{at: 14, readable: true, reads: []alertEntry{pp(a)}},
			{at: 15, readable: true, reads: []alertEntry{pp(a)}, want: []string{"repeat:" + A}},
			{at: 17, readable: true, reads: []alertEntry{pp(a)}},
			{at: 31, readable: true, reads: []alertEntry{pp(a)}, want: []string{"repeat:" + A}},
			{at: 45, readable: true, reads: []alertEntry{pp(a)}, want: []string{"repeat:" + A}},
			{at: 60, readable: true, reads: []alertEntry{pp(a)}},
			{at: 120, readable: true, reads: []alertEntry{pp(a)}},
		},
		"a wait that ends after its alert sends one cleared message": {
			{at: 0, readable: true, reads: []alertEntry{qd(a)}, want: []string{"first:" + A}},
			{at: 2, readable: true, reads: []alertEntry{cls(a, ClassWorking)}, want: []string{"cleared:" + A}},
			{at: 4, readable: true, reads: []alertEntry{cls(a, ClassWorking)}},
		},
		"a session gone from a readable listing ends its wait": {
			{at: 0, readable: true, reads: []alertEntry{qd(u)}, want: []string{"first:" + U}},
			{at: 2, readable: true, want: []string{"cleared:" + U}},
			{at: 4, readable: true},
		},
		"a wait whose first alert never went out ends with no cleared message": {
			{at: 0, readable: true, reads: []alertEntry{qd(a)}, want: []string{"first:" + A}, fail: true},
			{at: 2, readable: true, reads: []alertEntry{cls(a, ClassTurnEndedIdle)}},
		},
		"a failed first alert is sent again next pass": {
			{at: 0, readable: true, reads: []alertEntry{qd(a)}, want: []string{"first:" + A}, fail: true},
			{at: 2, readable: true, reads: []alertEntry{qd(a)}, want: []string{"first:" + A}},
			{at: 4, readable: true, reads: []alertEntry{qd(a)}},
		},
		"a failed cleared message is sent again next pass": {
			{at: 0, readable: true, reads: []alertEntry{qd(a)}, want: []string{"first:" + A}},
			{at: 2, readable: true, reads: []alertEntry{cls(a, ClassWorking)}, want: []string{"cleared:" + A}, fail: true},
			{at: 4, readable: true, reads: []alertEntry{cls(a, ClassWorking)}, want: []string{"cleared:" + A}},
			{at: 6, readable: true, reads: []alertEntry{cls(a, ClassWorking)}},
		},
		"cleared first, then first alerts, then repeats": {
			{at: 0, readable: true, reads: []alertEntry{qd(a), pp(u)}, want: []string{"first:" + A, "first:" + U}},
			{at: 15, readable: true, reads: []alertEntry{cls(a, ClassWorking), pp(u), qd(sessB)},
				want: []string{"cleared:" + A, "first:" + shortID(sessB), "repeat:" + U}},
		},
		"can't tell and an unreadable listing hold the wait, and a repeat due meanwhile goes out once it is seen": {
			{at: 0, readable: true, reads: []alertEntry{pp(a)}, want: []string{"first:" + A}},
			{at: 10, readable: true, reads: []alertEntry{cls(a, ClassCantTell)}},
			{at: 16, readable: true, reads: []alertEntry{cls(a, ClassCantTell)}},
			{at: 18, readable: false},
			{at: 20, readable: true, reads: []alertEntry{pp(a)}, want: []string{"repeat:" + A}},
			{at: 22, readable: true, reads: []alertEntry{pp(a)}},
		},
		"several repeats due at once send one": {
			{at: 0, readable: true, reads: []alertEntry{pp(a)}, want: []string{"first:" + A}},
			{at: 5, readable: true, reads: []alertEntry{cls(a, ClassCantTell)}},
			{at: 40, readable: true, reads: []alertEntry{pp(a)}, want: []string{"repeat:" + A}},
			{at: 44, readable: true, reads: []alertEntry{pp(a)}},
			{at: 45, readable: true, reads: []alertEntry{pp(a)}, want: []string{"repeat:" + A}},
		},
		"an unreadable listing starts no wait": {
			{at: 0, readable: false},
			{at: 2, readable: true, reads: []alertEntry{cls(a, ClassWorking)}},
		},
		"a new pending call is a new wait, with no cleared message for the old one": {
			{at: 0, readable: true, reads: []alertEntry{pp(a)}, want: []string{"first:" + A}},
			{at: 2, readable: true, reads: []alertEntry{withCall(pp(a), "call-2")}, want: []string{"first:" + A}},
			{at: 4, readable: true, reads: []alertEntry{withCall(pp(a), "call-2")}},
		},
		"a prompt turning into a question dialog is a new wait": {
			{at: 0, readable: true, reads: []alertEntry{pp(a)}, want: []string{"first:" + A}},
			{at: 2, readable: true, reads: []alertEntry{qd(a)}, want: []string{"first:" + A}},
		},
		"a prompt whose call id couldn't be read keeps its wait when the id is read": {
			{at: 0, readable: true, reads: []alertEntry{withCall(pp(a), "")}, want: []string{"first:" + A}},
			{at: 2, readable: true, reads: []alertEntry{pp(a)}},
			{at: 4, readable: true, reads: []alertEntry{withCall(pp(a), "")}},
			{at: 6, readable: true, reads: []alertEntry{withCall(pp(a), "call-9")}, want: []string{"first:" + A}},
		},
		"a wait after a cleared one starts fresh": {
			{at: 0, readable: true, reads: []alertEntry{qd(a)}, want: []string{"first:" + A}},
			{at: 2, readable: true, reads: []alertEntry{cls(a, ClassWorking)}, want: []string{"cleared:" + A}},
			{at: 4, readable: true, reads: []alertEntry{qd(a)}, want: []string{"first:" + A}},
		},
	}
	for name, steps := range cases {
		t.Run(name, func(t *testing.T) { runPlan(t, steps) })
	}
}

// TestAlertsSurviveARestart holds a restarted watcher to the store: no
// second first alert, the repeat clock kept, and an owed cleared message
// sent once.
func TestAlertsSurviveARestart(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	rows := []runner.Row{questionRow(sessU, "/p", "")}
	w, _ := alertWatcher(t, home, rows, send, map[string]string{sessU: questionTranscript})
	runPasses(t, w, 1)
	if n := len(send.sent()); n != 1 {
		t.Fatalf("first pass sent %d", n)
	}

	// A new watcher on the same home, its clock 16 minutes on: one repeat.
	w2, _ := alertWatcher(t, home, rows, send, map[string]string{sessU: questionTranscript})
	w2.cfg.Now = (&fakeClock{t: time.Date(2026, 12, 1, 9, 16, 0, 0, time.UTC)}).now
	runPasses(t, w2, 2)
	got := send.sent()
	if len(got) != 2 || got[1].Kind != AlertRepeat {
		t.Fatalf("after a restart sent %+v, want one repeat", got)
	}

	// The wait ends while the route refuses: the clear is owed. A restart
	// then sends it once.
	send.mu.Lock()
	send.fault = FaultRefused
	send.mu.Unlock()
	w2.cfg.Reader.(*fakeReader).set(runner.Listing{}, nil)
	runPasses(t, w2, 1)
	st, bad := ReadAlertStates(home)
	if len(bad) != 0 || !st[sessU].ClearOwed {
		t.Fatalf("store after a refused clear = %+v, %v", st, bad)
	}
	send.mu.Lock()
	send.fault = FaultNone
	send.mu.Unlock()
	w3, _ := alertWatcher(t, home, nil, send, nil)
	runPasses(t, w3, 2)
	var cleared int
	for _, a := range send.sent() {
		if a.Kind == AlertCleared {
			cleared++
			if !strings.Contains(a.Body, "no longer waiting") {
				t.Errorf("cleared body = %q", a.Body)
			}
		}
	}
	if cleared != 2 { // the refused one and the accepted one
		t.Errorf("cleared sends = %d, want the refused one and one accepted", cleared)
	}
	if st, _ := ReadAlertStates(home); len(st) != 0 {
		t.Errorf("the store kept %+v after the clear", st)
	}
}

// TestSendsRunAfterTheRecordIsWritten holds the send step to after the
// pass's lines are on the record.
func TestSendsRunAfterTheRecordIsWritten(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	var linesAtSend int
	w, _ := alertWatcher(t, home, []runner.Row{questionRow(sessU, "/p", "")}, &recordingSend{}, map[string]string{sessU: questionTranscript})
	w.cfg.Send = func(context.Context, Alert) Fault {
		linesAtSend = len(recordLines(t, home))
		return FaultNone
	}
	runPasses(t, w, 1)
	if linesAtSend != 2 {
		t.Errorf("the record held %d lines at the send, want the pass's 2", linesAtSend)
	}
}
