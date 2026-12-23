package observe

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// orphanFacts are the facts an orphan test's watcher reads, which the test
// changes between passes, and how often each was asked.
type orphanFacts struct {
	parent    ParentFacts
	owner     *OwnerAnswer // nil: no question-owner command
	ancestors AncestorFacts
	asked     int
	walked    int
	goneSince []time.Time
}

func (f *orphanFacts) config(cfg *Config) {
	cfg.Parent = func(Marker) ParentFacts { return f.parent }
	cfg.Ancestors = func(Marker, string) AncestorFacts { f.walked++; return f.ancestors }
	cfg.Owner = func(_ Marker, _ string, goneSince, _ time.Time) OwnerAnswer {
		f.asked++
		f.goneSince = append(f.goneSince, goneSince)
		if f.owner == nil {
			return OwnerAnswer{Fail: WhyQuestionOwnerUnconfigured}
		}
		return *f.owner
	}
}

var orphanStart = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

// idleJobs is a jobs directory where sessA's entry holds no question for a
// person, so a pass classes its idle row as idle.
func idleJobs(t *testing.T) string {
	t.Helper()
	jobs := t.TempDir()
	dir := filepath.Join(jobs, sessA[:8])
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"sessionId":"`+sessA+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return jobs
}

// orphanWatcher watches sessA idle, with f's facts, its clock a minute a
// pass from at.
func orphanWatcher(t *testing.T, home, jobs string, r *fakeReader, f *orphanFacts, at time.Time, edit func(*Config)) *Watcher {
	t.Helper()
	clock := &fakeClock{t: at.Add(-time.Minute)}
	cfg := Config{Home: home, Reader: r, PID: 77, Now: clock.now, JobsDir: jobs}
	f.config(&cfg)
	if edit != nil {
		edit(&cfg)
	}
	return NewWatcher(cfg, "v")
}

func idleReader() *fakeReader {
	return &fakeReader{listing: runner.Listing{Rows: []runner.Row{{ID: sessA[:8], SessionID: sessA, PID: 11, Status: "idle", State: "working"}}}}
}

func passes(t *testing.T, w *Watcher, n int) {
	t.Helper()
	for range n {
		pass(t, w)
	}
}

func lineWords(lines []map[string]any) []string {
	var out []string
	for _, l := range lines {
		out = append(out, l["decision"].(string)+"/"+l["reason"].(string))
	}
	return out
}

// TestOrphanRemovedCoordinatorRecordsAWouldSend is the first evidence case: a
// worker whose coordinator was removed, with nothing above it, gets one
// would-act / orphaned line once the coordinator has been gone 10 minutes,
// and nothing is sent.
func TestOrphanRemovedCoordinatorRecordsAWouldSend(t *testing.T) {
	home := testHome(t, sessA)
	ids := []string{parentA + "/d1"}
	f := &orphanFacts{
		parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
		owner:  &OwnerAnswer{Answer: OwnerOrphaned, Identities: ids, Answers: []string{"question-owner=orphaned"}},
	}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, nil)
	passes(t, w, 15)
	lines := decisionLines(t, home, sessA)
	if got := lineWords(lines); strings.Join(got, ",") != "leave/parent-gone-waiting,would-act/orphaned" {
		t.Fatalf("lines = %v", got)
	}
	if lines[0]["parent"] != parentA {
		t.Fatalf("waiting line = %v", lines[0])
	}
	l := lines[1]
	if l["class"] != string(ClassTurnEndedIdle) || l["parent"] != parentA || l["message"] != MessageOrphanReturn {
		t.Fatalf("would-send line = %v", l)
	}
	if got, _ := l["identities"].([]any); len(got) != 1 || got[0] != ids[0] {
		t.Fatalf("identities = %v", l["identities"])
	}
	if at, _ := time.Parse(time.RFC3339Nano, l["t"].(string)); at.Sub(orphanStart) != OrphanWait {
		t.Fatalf("the would-send came at %v, want %v after the first absent pass", at, OrphanWait)
	}
	// The command is asked every pass from then on, and the gone time it's
	// given is the first absent pass's.
	if f.asked != 5 || !f.goneSince[0].Equal(orphanStart) {
		t.Fatalf("asked %d times, gone since %v", f.asked, f.goneSince)
	}
	if strings.Contains(recordText(t, home), "The decision is yours again") {
		t.Fatal("the message's text reached the record")
	}
	st, err := ReadUnstickState(home, sessA)
	if err != nil || st.Orphan == nil || st.Orphan.Reason != WhyOrphaned || !st.Orphan.GoneSince.Equal(orphanStart) {
		t.Fatalf("note = %+v, %v", st.Orphan, err)
	}
}

// TestOrphanRunningCoordinatorWritesNothing is the second evidence case: a
// worker whose coordinator is still running gets no line, no kept state but
// what it was last seen doing, and no command run.
func TestOrphanRunningCoordinatorWritesNothing(t *testing.T) {
	home := testHome(t, sessA)
	f := &orphanFacts{
		parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresencePresent},
		owner:  &OwnerAnswer{Answer: OwnerOrphaned},
	}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, nil)
	passes(t, w, 15)
	if lines := decisionLines(t, home, sessA); len(lines) != 0 {
		t.Fatalf("lines = %v", lineWords(lines))
	}
	if f.asked != 0 || f.walked != 0 {
		t.Fatalf("asked %d, walked %d", f.asked, f.walked)
	}
	st, err := ReadUnstickState(home, sessA)
	if err != nil {
		t.Fatal(err)
	}
	live := st.BringBack
	if live == nil || live.LastLive == nil || !reflect.DeepEqual(*live, BringBackState{LastLive: live.LastLive}) {
		t.Fatalf("bring-back state = %+v, want the last live class alone", live)
	}
	if want := (UnstickState{Schema: UnstickSchema, Updated: st.Updated, BringBack: live}); !reflect.DeepEqual(st, want) {
		t.Fatalf("state = %+v, want nothing but the last live class", st)
	}
}

// TestOrphanHandedOverNamesTheSuccessor is the third evidence case: the
// coordinator handed over to a successor, so the command answers owned and
// the line names who owns the question now.
func TestOrphanHandedOverNamesTheSuccessor(t *testing.T) {
	home := testHome(t, sessA)
	f := &orphanFacts{
		parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
		owner:  &OwnerAnswer{Answer: OwnerOwned, Owners: []string{parentB}, Answers: []string{"question-owner=owned"}},
	}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, nil)
	passes(t, w, 15)
	lines := decisionLines(t, home, sessA)
	if got := lineWords(lines); strings.Join(got, ",") != "leave/parent-gone-waiting,leave/owner-live" {
		t.Fatalf("lines = %v", got)
	}
	if got, _ := lines[1]["owners"].([]any); len(got) != 1 || got[0] != parentB {
		t.Fatalf("owner-live line = %v", lines[1])
	}
	if f.walked != 0 {
		t.Fatalf("walked the lineage %d times for an owned question", f.walked)
	}
}

// TestOrphanNoRecordedQuestionIsLeftAlone is the fourth evidence case: a
// worker that recorded no question is never covered.
func TestOrphanNoRecordedQuestionIsLeftAlone(t *testing.T) {
	home := testHome(t, sessA)
	f := &orphanFacts{
		parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
		owner:  &OwnerAnswer{Answer: OwnerNone, Answers: []string{"question-owner=none"}},
	}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, nil)
	passes(t, w, 15)
	if got := lineWords(decisionLines(t, home, sessA)); strings.Join(got, ",") != "leave/parent-gone-waiting,leave/no-open-question" {
		t.Fatalf("lines = %v", got)
	}
}

// TestOrphanWithoutKotoNeverSends is a workspace with no question-owner
// command, as one without koto: niwa's own record holds no question, so the
// worker is left alone, whatever happened to its parent.
func TestOrphanWithoutKotoNeverSends(t *testing.T) {
	for name, edit := range map[string]func(*Config){
		"no command configured": nil,
		"no owner function":     func(c *Config) { c.Owner = nil },
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			f := &orphanFacts{parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent}}
			w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, edit)
			passes(t, w, 30)
			if got := lineWords(decisionLines(t, home, sessA)); strings.Join(got, ",") != "leave/parent-gone-waiting,leave/question-owner-unconfigured" {
				t.Fatalf("lines = %v", got)
			}
			if f.walked != 0 {
				t.Fatalf("walked the lineage %d times", f.walked)
			}
		})
	}
}

// TestOrphanLiveAncestorVetoes is niwa's walk overriding koto's orphaned: a
// session above the parent still has its job entry.
func TestOrphanLiveAncestorVetoes(t *testing.T) {
	home := testHome(t, sessA)
	f := &orphanFacts{
		parent:    ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
		owner:     &OwnerAnswer{Answer: OwnerOrphaned, Identities: []string{parentA + "/d1"}},
		ancestors: AncestorFacts{Live: ancestorA},
	}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, nil)
	passes(t, w, 15)
	lines := decisionLines(t, home, sessA)
	if got := lineWords(lines); strings.Join(got, ",") != "leave/parent-gone-waiting,leave/ancestor-live" || lines[1]["ancestor"] != ancestorA {
		t.Fatalf("lines = %v", lines)
	}
}

// TestOrphanWaitSurvivesARestart keeps the first absent reading's time in the
// kept state, so a watcher that restarts doesn't start the 10 minutes again.
func TestOrphanWaitSurvivesARestart(t *testing.T) {
	home := testHome(t, sessA)
	jobs, r := idleJobs(t), idleReader()
	f := &orphanFacts{
		parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
		owner:  &OwnerAnswer{Answer: OwnerOrphaned, Identities: []string{parentA + "/d1"}},
	}
	pass(t, orphanWatcher(t, home, jobs, r, f, orphanStart, nil))
	pass(t, orphanWatcher(t, home, jobs, r, f, orphanStart.Add(OrphanWait), nil))
	if got := lineWords(decisionLines(t, home, sessA)); strings.Join(got, ",") != "leave/parent-gone-waiting,would-act/orphaned" {
		t.Fatalf("lines = %v", got)
	}
}

// TestOrphanReturnsToQuietAndDropsItsNote: a parent that comes back writes
// one parent-live line and drops the note, so a later absence waits again.
func TestOrphanReturnsToQuietAndDropsItsNote(t *testing.T) {
	home := testHome(t, sessA)
	f := &orphanFacts{parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent}}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, nil)
	passes(t, w, 2)
	f.parent.Presence = PresenceUnknown
	passes(t, w, 2)
	f.parent.Presence = PresencePresent
	passes(t, w, 3)
	if got := lineWords(decisionLines(t, home, sessA)); strings.Join(got, ",") != "leave/parent-gone-waiting,cant-tell/parent-cant-tell,leave/parent-live" {
		t.Fatalf("lines = %v", got)
	}
	st, err := ReadUnstickState(home, sessA)
	if err != nil || st.Orphan != nil {
		t.Fatalf("note = %+v, %v", st.Orphan, err)
	}
}

// TestOrphanUnknownKeepsTheGoneTime: a pass that can't read the parent's
// entry neither starts nor resets the wait.
func TestOrphanUnknownKeepsTheGoneTime(t *testing.T) {
	home := testHome(t, sessA)
	f := &orphanFacts{
		parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
		owner:  &OwnerAnswer{Answer: OwnerNone},
	}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, nil)
	pass(t, w)
	f.parent.Presence = PresenceUnknown
	passes(t, w, 9)
	f.parent.Presence = PresenceAbsent
	pass(t, w)
	if got := lineWords(decisionLines(t, home, sessA)); strings.Join(got, ",") != "leave/parent-gone-waiting,cant-tell/parent-cant-tell,leave/no-open-question" {
		t.Fatalf("lines = %v", got)
	}
}

// TestOrphanLeavingTheIdleClassDropsTheNote: a worker that starts working
// again drops its note.
func TestOrphanLeavingTheIdleClassDropsTheNote(t *testing.T) {
	home := testHome(t, sessA)
	r := idleReader()
	f := &orphanFacts{parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent}}
	w := orphanWatcher(t, home, idleJobs(t), r, f, orphanStart, nil)
	pass(t, w)
	r.listing = runner.Listing{Rows: []runner.Row{{ID: sessA[:8], SessionID: sessA, PID: 11, Status: "busy", State: "working"}}}
	pass(t, w)
	st, err := ReadUnstickState(home, sessA)
	if err != nil || st.Orphan != nil {
		t.Fatalf("note = %+v, %v", st.Orphan, err)
	}
}

// TestOrphanCantTellDropsTheNote: a can't tell pass is a class other than
// idle, so it drops the note too, and the next idle spell starts its own wait.
func TestOrphanCantTellDropsTheNote(t *testing.T) {
	home := testHome(t, sessA)
	r := idleReader()
	f := &orphanFacts{parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent}}
	w := orphanWatcher(t, home, idleJobs(t), r, f, orphanStart, nil)
	pass(t, w)
	if st, err := ReadUnstickState(home, sessA); err != nil || st.Orphan == nil {
		t.Fatalf("no note after the first idle pass: %+v, %v", st.Orphan, err)
	}
	idle := r.listing
	r.listing = runner.Listing{Rows: []runner.Row{
		{ID: sessA[:8], SessionID: sessA, PID: 11, Status: "busy", State: "working"},
		{ID: sessA[:8], SessionID: sessA, PID: 12, Status: "busy", State: "working"},
	}}
	pass(t, w)
	st, err := ReadUnstickState(home, sessA)
	if err != nil || st.Orphan != nil {
		t.Fatalf("note after a can't tell pass = %+v, %v", st.Orphan, err)
	}
	r.listing = idle
	pass(t, w)
	if st, err := ReadUnstickState(home, sessA); err != nil || st.Orphan == nil {
		t.Fatalf("no new note when idle again: %+v, %v", st.Orphan, err)
	}
}

// TestOrphanUnreadableStateIsSaidOnce: a kept state that can't be read writes
// one state-unreadable line per run and is left as it is.
func TestOrphanUnreadableStateIsSaidOnce(t *testing.T) {
	home := testHome(t, sessA)
	if err := os.MkdirAll(UnstickDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(UnstickDir(home), sessA+".json")
	if err := os.WriteFile(path, []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &orphanFacts{parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent}}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, nil)
	passes(t, w, 3)
	if got := lineWords(decisionLines(t, home, sessA)); strings.Join(got, ",") != "cant-tell/state-unreadable" {
		t.Fatalf("lines = %v", got)
	}
	if data, _ := os.ReadFile(path); string(data) != "not json\n" {
		t.Fatalf("the state file was touched: %q", data)
	}
}

// TestOrphanStartsNoActOnAnArmedHost: on a host that is armed and has an
// acting function, a would-send stays a would-act line and nothing calls the
// acting function.
func TestOrphanStartsNoActOnAnArmedHost(t *testing.T) {
	home := testHome(t, sessA)
	seedRecord(t, home, orphanStart.Add(-time.Hour), 0)
	if _, err := Arm(home, true, testArmedBy, nil, orphanStart.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	var acts atomic.Int32
	f := &orphanFacts{
		parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
		owner:  &OwnerAnswer{Answer: OwnerOrphaned, Identities: []string{parentA + "/d1"}},
	}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, func(c *Config) {
		c.Unstick = func(context.Context, Marker, UnstickRequest) UnstickResult {
			acts.Add(1)
			return UnstickResult{}
		}
	})
	passes(t, w, 15)
	if !isArmed(home) {
		t.Fatal("the host isn't armed, so the test proves nothing")
	}
	if got := lineWords(decisionLines(t, home, sessA)); strings.Join(got, ",") != "leave/parent-gone-waiting,would-act/orphaned" {
		t.Fatalf("lines = %v", got)
	}
	if n := acts.Load(); n != 0 {
		t.Fatalf("the acting function was called %d times", n)
	}
}

// TestOrphanNoParentFunctionWritesNothing keeps a watcher without the orphan
// path's facts, as in every other test, writing nothing for an idle worker.
func TestOrphanNoParentFunctionWritesNothing(t *testing.T) {
	home := testHome(t, sessA)
	f := &orphanFacts{}
	w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, func(c *Config) { c.Parent = nil })
	passes(t, w, 15)
	if lines := decisionLines(t, home, sessA); len(lines) != 0 || f.asked != 0 {
		t.Fatalf("lines = %v, asked %d", lineWords(lines), f.asked)
	}
}
