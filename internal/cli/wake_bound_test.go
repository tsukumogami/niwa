package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The pass's bound: at most eight wakes at once, never two at once for one
// instance, the rest deferred and sent first by the next pass.

// boundSession is the n-th session of the bound tests.
func boundSession(n int) string { return fmt.Sprintf("4b1c0000-5555-4555-8555-0000000000%02d", n) }

// boundFixture is a pass fixture whose waits command answers each session
// listed in the workspace's ats file with wait w-1, one met time item at the
// listed time, and every other session with no wait.
type boundFixture struct {
	*wakePassFixture
	insts map[string]string // session id to instance path

	mu        sync.Mutex
	active    int
	maxActive int
	perInst   map[string]int
	clash     string // an instance two wakes ran in at once
	// gather, when above zero, holds each delivery until that many run at
	// once, or a second passes.
	gather int
	// delay holds a session's delivery that long before its hooks run.
	delay map[string]time.Duration
	// refuse makes retaskCore refuse a session before its hooks run.
	refuse map[string]bool
}

const boundWaitsScript = `sid=$(sed -n 's/.*"session_id": *"\([^"]*\)".*/\1/p')
at=$(grep "^$sid " ats | cut -d' ' -f2)
if [ -z "$at" ]; then echo '{"v":1,"wait":null}'; exit 0; fi
printf '{"v":1,"wait":{"id":"w-1","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"%s","met":true}],"ended_at":null}}\n' "$sid" "$at"
`

func newBoundFixture(t *testing.T) *boundFixture {
	t.Helper()
	b := &boundFixture{wakePassFixture: newWakePassFixture(t), insts: map[string]string{}, perInst: map[string]int{}}
	b.writeConfig(t, answersTable("waits", b.script(t, "waits.sh", boundWaitsScript)))
	b.turnOn(t)
	wakeResolve = func(root, sid string) (workerView, error) {
		v := workerView{SessionID: sid, InstancePath: b.insts[sid], Root: root}
		if v.InstancePath == "" {
			v.InstancePath = b.inst
		}
		if sid != passNoRecordSession {
			v.Record = &workspace.LaunchRecord{DispatchID: "d-answer-test"}
		}
		return v, nil
	}
	inner := wakeRetaskCore
	wakeRetaskCore = func(ctx context.Context, v workerView, c retaskCaller) (retaskResult, error) {
		b.mu.Lock()
		b.active++
		b.maxActive = max(b.maxActive, b.active)
		b.perInst[v.InstancePath]++
		if b.perInst[v.InstancePath] > 1 {
			b.clash = v.InstancePath
		}
		b.mu.Unlock()
		defer func() {
			b.mu.Lock()
			b.active--
			b.perInst[v.InstancePath]--
			b.mu.Unlock()
		}()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			b.mu.Lock()
			enough := b.active >= b.gather
			b.mu.Unlock()
			if enough {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		// Long enough that a second wake in the same instance, run at the
		// same time, would overlap this one.
		time.Sleep(20 * time.Millisecond)
		time.Sleep(b.delay[v.SessionID])
		if b.refuse[v.SessionID] {
			return retaskResult{Outcome: retaskRefused, State: retaskConcurrency}, errors.New("another niwa command holds the instance lock")
		}
		return inner(ctx, v, c)
	}
	return b
}

// add gives sessions from..to a mapping, an instance from instOf, and a met
// time item at at.
func (b *boundFixture) add(t *testing.T, from, to int, at time.Time, instOf func(n int) string) {
	t.Helper()
	path := filepath.Join(b.root, "ats")
	lines, _ := os.ReadFile(path)
	for n := from; n <= to; n++ {
		sid := boundSession(n)
		b.insts[sid] = filepath.Join(b.root, instOf(n))
		writeFillInMapping(t, b.root, sid, b.insts[sid], workspace.MappingOriginDispatch)
		lines = append(lines, []byte(sid+" "+at.UTC().Format(time.RFC3339)+"\n")...)
	}
	if err := os.WriteFile(path, lines, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (b *boundFixture) state(t *testing.T, sid string) string {
	t.Helper()
	rec, err := wake.ReadRecord(b.home, sid)
	if os.IsNotExist(err) {
		return "none"
	}
	if err != nil {
		t.Fatal(err)
	}
	return rec.State
}

// deferredLines are the sessions the log has a deferred pass-full line for,
// in log order.
func deferredLines(t *testing.T, home string) []string {
	t.Helper()
	entries, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.Event == wake.EventDeferred {
			if e.Reason != wakeReasonPassFull || e.WaitID != passWait {
				t.Fatalf("deferred line = %+v", e)
			}
			out = append(out, e.SessionID)
		}
	}
	return out
}

// Nine due wakes in nine instances: eight are sent at once and the ninth is
// logged deferred. On the next pass it is sent first, ahead of eight newer
// sessions whose met items are older, and one of those is deferred.
func TestWakePassSendsEightAtOnceAndDefersTheRest(t *testing.T) {
	b := newBoundFixture(t)
	b.gather = wakeDeliveriesPerPass
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	b.add(t, 1, 9, at, func(n int) string { return fmt.Sprintf("ws-b%d", n) })

	out := b.run(t)
	if b.sent != 8 || b.maxActive != 8 {
		t.Fatalf("sent %d with at most %d at once; want 8 sent all at once", b.sent, b.maxActive)
	}
	if b.state(t, boundSession(9)) != "none" {
		t.Fatalf("the ninth session has a record: %s", b.state(t, boundSession(9)))
	}
	if got := deferredLines(t, b.home); !reflect.DeepEqual(got, []string{boundSession(9)}) {
		t.Fatalf("deferred lines = %v", got)
	}
	if want := boundSession(9) + ": deferred for wait w-1: pass-full"; !strings.Contains(out, want) {
		t.Fatalf("pass output = %q, want a line %q", out, want)
	}

	b.add(t, 10, 17, at.Add(-time.Hour), func(n int) string { return fmt.Sprintf("ws-b%d", n) })
	b.run(t)
	if b.sent != 16 {
		t.Fatalf("sent %d in all, want 16", b.sent)
	}
	if got := b.state(t, boundSession(9)); got != wake.StateDelivered {
		t.Fatalf("the deferred session is %s after the next pass, want it sent first", got)
	}
	// The seven sends left go in the pass's order, so the last of the eight
	// newer sessions by it, session 17, is the one deferred.
	if got := b.state(t, boundSession(17)); got != "none" {
		t.Fatalf("session 17 is %s, want it deferred", got)
	}
	if got := deferredLines(t, b.home); !reflect.DeepEqual(got, []string{boundSession(9), boundSession(17)}) {
		t.Fatalf("deferred lines = %v", got)
	}
	// The pass after that sends session 17 first.
	b.run(t)
	if got := b.state(t, boundSession(17)); got != wake.StateDelivered {
		t.Fatalf("session 17 is %s after the next pass, want it sent", got)
	}
}

// A held wake before a sendable one in the pass's order takes no slot: of
// nine due wakes whose first is held, the eight after it are all sent.
func TestWakePassAnEarlierHoldLeavesItsSlot(t *testing.T) {
	b := newBoundFixture(t)
	wakeStoppedOnPurpose = func(s workerSnapshot) (bool, error) { return s.View.SessionID == boundSession(1), nil }
	b.add(t, 1, 9, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), func(n int) string { return fmt.Sprintf("ws-b%d", n) })
	b.run(t)
	if b.sent != 8 {
		t.Fatalf("sent %d, want the eight after the held one", b.sent)
	}
	if got := b.state(t, boundSession(1)); got != wake.StateHeld {
		t.Fatalf("session 1 is %s, want held", got)
	}
	for n := 2; n <= 9; n++ {
		if got := b.state(t, boundSession(n)); got != wake.StateDelivered {
			t.Fatalf("session %d is %s, want delivered", n, got)
		}
	}
	if got := deferredLines(t, b.home); len(got) != 0 {
		t.Fatalf("deferred lines = %v", got)
	}
}

// The earliest wake in order gets its slot even when it reaches PreDeliver
// last: with nine sendable and the first slow, the first is sent and the
// ninth, last in order, is deferred.
func TestWakePassASlowEarliestWakeKeepsItsSlot(t *testing.T) {
	b := newBoundFixture(t)
	b.delay = map[string]time.Duration{boundSession(1): 300 * time.Millisecond}
	b.add(t, 1, 9, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), func(n int) string { return fmt.Sprintf("ws-b%d", n) })
	b.run(t)
	if got := b.state(t, boundSession(1)); got != wake.StateDelivered {
		t.Fatalf("the slow earliest session is %s, want it sent", got)
	}
	if got := deferredLines(t, b.home); !reflect.DeepEqual(got, []string{boundSession(9)}) {
		t.Fatalf("deferred lines = %v, want session 9's", got)
	}
}

// Held wakes take no send: of nine due wakes, three of sessions stopped
// with niwa stop are held under that reason and the six others are all
// sent, with no deferred line.
func TestWakePassHeldWakesTakeNoSend(t *testing.T) {
	b := newBoundFixture(t)
	held := map[string]bool{boundSession(1): true, boundSession(4): true, boundSession(7): true}
	wakeStoppedOnPurpose = func(s workerSnapshot) (bool, error) { return held[s.View.SessionID], nil }
	b.add(t, 1, 9, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), func(n int) string { return fmt.Sprintf("ws-b%d", n) })
	b.run(t)
	if b.sent != 6 {
		t.Fatalf("sent %d, want the six sessions not held", b.sent)
	}
	for n := 1; n <= 9; n++ {
		rec, err := wake.ReadRecord(b.home, boundSession(n))
		if err != nil {
			t.Fatal(err)
		}
		want, reason := wake.StateDelivered, ""
		if held[boundSession(n)] {
			want, reason = wake.StateHeld, wakeReasonStoppedOnPurpose
		}
		if rec.State != want || rec.Reason != reason {
			t.Fatalf("session %d's record = %+v, want %s %s", n, rec, want, reason)
		}
	}
	if got := deferredLines(t, b.home); len(got) != 0 {
		t.Fatalf("deferred lines = %v", got)
	}
}

// With the switch off, twelve due wakes are all held switch-off and none is
// deferred: a hold takes no send.
func TestWakePassSwitchOffHoldsEveryDueWake(t *testing.T) {
	b := newBoundFixture(t)
	if err := wake.TurnOff(b.home); err != nil {
		t.Fatal(err)
	}
	b.add(t, 1, 12, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), func(n int) string { return fmt.Sprintf("ws-b%d", n) })
	b.run(t)
	if b.sent != 0 {
		t.Fatalf("sent %d with the switch off", b.sent)
	}
	for n := 1; n <= 12; n++ {
		rec, err := wake.ReadRecord(b.home, boundSession(n))
		if err != nil {
			t.Fatalf("session %d: %v", n, err)
		}
		if rec.State != wake.StateHeld || rec.Reason != wakeReasonSwitchOff {
			t.Fatalf("session %d's record = %+v, want held switch-off", n, rec)
		}
	}
	if got := deferredLines(t, b.home); len(got) != 0 {
		t.Fatalf("deferred lines = %v", got)
	}
}

// Sessions of one instance are never woken at once: eight due wakes in three
// instances are all sent, at most three at a time.
func TestWakePassNeverWakesTwoAtOnceInOneInstance(t *testing.T) {
	b := newBoundFixture(t)
	b.add(t, 1, 8, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), func(n int) string { return fmt.Sprintf("ws-c%d", n%3) })
	b.run(t)
	if b.clash != "" {
		t.Fatalf("two wakes ran at once in %s", b.clash)
	}
	if b.sent != 8 || b.maxActive < 2 || b.maxActive > 3 {
		t.Fatalf("sent %d, at most %d at once; want 8 sent, more than one and at most three at once", b.sent, b.maxActive)
	}
	if got := deferredLines(t, b.home); len(got) != 0 {
		t.Fatalf("deferred lines = %v", got)
	}
}

// A wake retaskCore refuses before its hooks run still resolves its place
// in the order: the wakes after it go on, and the first refused leaves its
// slot to the ninth.
func TestWakePassARefusalBeforeTheHooksResolvesItsPlace(t *testing.T) {
	b := newBoundFixture(t)
	b.refuse = map[string]bool{boundSession(1): true}
	b.add(t, 1, 9, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), func(n int) string { return fmt.Sprintf("ws-b%d", n) })
	start := time.Now()
	b.run(t)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the pass took %v; the wakes after the refused one waited on it", d)
	}
	if b.sent != 8 || b.state(t, boundSession(9)) != wake.StateDelivered {
		t.Fatalf("sent %d, session 9 %s; want the eight after the refused one sent", b.sent, b.state(t, boundSession(9)))
	}
}

// The slots are handed out in index order: a take waits for every earlier
// index to resolve, by taking a slot or by ending without one; a slot given
// back goes to the next take; and a wait past wakeSlotWait finds no slot.
func TestWakeSlotsGoInIndexOrder(t *testing.T) {
	s := &wakeSlots{left: 1}
	got := make(chan bool)
	go func() { got <- s.take(1) }()
	select {
	case <-got:
		t.Fatal("index 1 took a slot before index 0 resolved")
	case <-time.After(50 * time.Millisecond):
	}
	if !s.take(0) {
		t.Fatal("index 0 found no slot")
	}
	if <-got {
		t.Fatal("index 1 took a slot index 0 had")
	}

	s = &wakeSlots{left: 1}
	go func() { got <- s.take(1) }()
	s.resolve(0)
	if !<-got {
		t.Fatal("index 1 found no slot after index 0 ended without one")
	}

	s = &wakeSlots{left: 1}
	if !s.take(0) {
		t.Fatal("index 0 found no slot")
	}
	s.give()
	if !s.take(1) {
		t.Fatal("the slot given back didn't go to index 1")
	}

	old := wakeSlotWait
	t.Cleanup(func() { wakeSlotWait = old })
	wakeSlotWait = 50 * time.Millisecond
	s = &wakeSlots{left: 8}
	if s.take(1) {
		t.Fatal("index 1 took a slot while index 0 never resolved")
	}
	s.resolve(0)
	if !s.take(2) {
		t.Fatal("index 2 found no slot once index 0 resolved and index 1's wait ran out")
	}
}

// The order: a deferred line for the same wait first, oldest first; then the
// earliest met time item; then waits with no met time item, by session id. A
// deferred line for another wait counts for nothing.
func TestWakeOrderDue(t *testing.T) {
	home := t.TempDir()
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	logLine := func(sid, wait string, at time.Time) {
		if err := wake.AppendLog(home, wake.Entry{At: at, Event: wake.EventDeferred, WaitID: wait, SessionID: sid, Reason: wakeReasonPassFull}); err != nil {
			t.Fatal(err)
		}
	}
	logLine("d-new", "w-1", t0.Add(time.Minute))
	logLine("d-old", "w-1", t0)
	logLine("d-other", "w-0", t0)
	timed := func(sid string, at time.Time) dueWake {
		return dueWake{c: wakeCandidate{SessionID: sid}, a: wake.Answer{WaitID: "w-1"}, metAt: &at}
	}
	plain := func(sid string) dueWake {
		return dueWake{c: wakeCandidate{SessionID: sid}, a: wake.Answer{WaitID: "w-1"}}
	}
	due := []dueWake{
		plain("p-b"), plain("p-a"),
		timed("t-late", t0.Add(time.Hour)), timed("t-early", t0.Add(-time.Hour)),
		timed("d-other", t0.Add(2*time.Hour)),
		timed("d-new", t0.Add(3*time.Hour)), plain("d-old"),
	}
	orderDue(home, due)
	var got []string
	for _, d := range due {
		got = append(got, d.c.SessionID)
	}
	want := []string{"d-old", "d-new", "t-early", "t-late", "d-other", "p-a", "p-b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

// The earliest met time item is the one the order reads; a time item not
// met, or one that doesn't parse, doesn't count.
func TestWakeEarliestMetTime(t *testing.T) {
	a := wake.Answer{Kind: wake.InEffect, WaitID: "w-1", Items: []wake.Item{
		{Kind: "time", At: "2026-12-18T08:00:00Z"},
		{Kind: "time", At: "not a time", Met: true},
		{Kind: "time", At: "2026-12-18T10:00:00Z", Met: true},
		{Kind: "time", At: "2026-12-18T09:00:00Z", Met: true},
		{Kind: "checks", Met: true},
	}}
	got := earliestMetTime(a)
	if got == nil || !got.Equal(time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("earliest = %v", got)
	}
	if earliestMetTime(wake.Answer{Items: []wake.Item{{Kind: "checks", Met: true}}}) != nil {
		t.Fatal("a wait with no met time item has an earliest time")
	}
}
