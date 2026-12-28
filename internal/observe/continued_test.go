package observe

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// sessFirst is the id niwa's records name a continued session by, in tests
// whose session runs under sessA.
const sessFirst = "ffffffff-6666-4666-8666-666666666666"

// continueAct has the runner's sessA be a continuation of sessFirst, whose job
// entry keeps that id. Removal answers for the recorded id alone.
func continueAct(t *testing.T, h *actHarness) {
	t.Helper()
	m := testMarker(sessA)
	m.RecordedID = sessFirst
	if err := WriteMarker(hostdir.ObserverWatchedDir(h.home), m); err != nil {
		t.Fatal(err)
	}
	h.w.cfg.Trees = func(context.Context, []TreeQuery) map[string]TreeReading {
		return map[string]TreeReading{sessFirst: {Tree: TreeQuiet}}
	}
	if h.w.cfg.CurrentID == nil {
		h.w.cfg.CurrentID = func(Marker) CurrentIDs {
			return CurrentIDs{Running: sessA, Recorded: sessFirst, Certain: true}
		}
	}
	remove(t, h.jobFile(sessA))
	h.promptRecords.write(h.jobFile(sessFirst), `{"sessionId":"`+sessFirst+`","resumeSessionId":"`+sessA+`",`+noneInFlight+`}`)
}

func hostActs(t *testing.T, home string) int {
	t.Helper()
	host, err := ReadUnstickHost(home)
	if err != nil {
		t.Fatal(err)
	}
	return len(host.Acts)
}

// TestAContinuedSessionsDialogIsActedOn stops and wakes a session the runner
// continued once, as any other: the acting function is given both ids, and the
// attempt and the wake are counted under the id the session runs under.
func TestAContinuedSessionsDialogIsActedOn(t *testing.T) {
	var given []Marker
	h := newActHarness(t, delivered, nil)
	continueAct(t, h)
	h.w.cfg.Unstick = func(ctx context.Context, m Marker, req UnstickRequest) UnstickResult {
		given = append(given, m)
		return h.f.unstick(ctx, m, req)
	}
	pass(t, h.w)
	h.waitAct(t)
	pass(t, h.w)

	if len(given) != 1 || given[0].SessionID != sessA || given[0].Recorded() != sessFirst {
		t.Fatalf("acted on %+v, want one act with both ids", given)
	}
	l := lineWithOutcome(t, h.home)
	if l["decision"] != string(DecisionAct) || l["outcome"] != OutcomeDelivered || l["attempts"] != 1.0 {
		t.Fatalf("line = %v", l)
	}
	if st := h.state(t); st.Attempts != 1 || len(st.Wakes) != 1 || !st.InFlight.IsZero() || st.PendingWake != nil {
		t.Fatalf("state = %+v", st)
	}
	if n := hostActs(t, h.home); n != 1 {
		t.Fatalf("the host's history holds %d acts, want 1", n)
	}
}

// TestAContinuedSessionWhoseIDsDontTieIsLeft records the acting function's
// state-unknown as a line, and counts no attempt and no wake.
func TestAContinuedSessionWhoseIDsDontTieIsLeft(t *testing.T) {
	h := newActHarness(t, func(UnstickRequest) UnstickResult { return UnstickResult{State: OutcomeStateUnknown} }, nil)
	continueAct(t, h)
	pass(t, h.w)
	h.waitAct(t)
	pass(t, h.w)
	if l := lineWithOutcome(t, h.home); l["decision"] != string(DecisionCantTell) || l["reason"] != OutcomeStateUnknown {
		t.Fatalf("line = %v", l)
	}
	if st := h.state(t); st.Attempts != 0 || len(st.Wakes) != 0 || st.PendingWake != nil {
		t.Fatalf("state = %+v", st)
	}
}

// TestAContinuedSessionsLineOnAnUnarmedHost says what an armed host would do.
func TestAContinuedSessionsLineOnAnUnarmedHost(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	continueAct(t, h)
	if err := Disarm(h.home); err != nil {
		t.Fatal(err)
	}
	pass(t, h.w)
	if got := lineWords(decisionLines(t, h.home, sessA)); !reflect.DeepEqual(got, []string{"would-act/nobody-there"}) {
		t.Fatalf("lines = %v", got)
	}
	if n := len(h.f.requests()); n != 0 {
		t.Fatalf("%d requests on an unarmed host", n)
	}
}

// TestASessionResumeMovedIsActedOn acts on a session whose two ids are the
// same again, as niwa resume leaves them.
func TestASessionResumeMovedIsActedOn(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	m := testMarker(sessA)
	m.RecordedID, m.PreviousID = sessA, sessFirst
	if err := WriteMarker(hostdir.ObserverWatchedDir(h.home), m); err != nil {
		t.Fatal(err)
	}
	pass(t, h.w)
	h.waitAct(t)
	pass(t, h.w)
	if st := h.state(t); st.Attempts != 1 || len(st.Wakes) != 1 {
		t.Fatalf("state = %+v", st)
	}
}

// TestAnOwedWakeOfAContinuedSession is sent once by itself, and dropped as
// stale once its day is over, as any other session's is.
func TestAnOwedWakeOfAContinuedSession(t *testing.T) {
	for name, tc := range map[string]struct {
		at       time.Time
		requests int
		line     string
	}{
		"a minute old": {armAt, 1, "act/nobody-there"},
		"a day old":    {armAt.Add(PendingWakeMaxAge), 0, "cant-tell/" + string(WhyWakeStale)},
	} {
		t.Run(name, func(t *testing.T) {
			h := newActHarness(t, delivered, nil)
			continueAct(t, h)
			if err := WriteUnstickState(h.home, sessA, UnstickState{
				Class: ClassPermissionPrompt, FirstSeen: armAt.Add(-time.Hour), Updated: armAt,
				PendingWake: &PendingWake{StoppedAt: armAt, TurnID: "turn-1", Class: ClassPermissionPrompt},
			}); err != nil {
				t.Fatal(err)
			}
			h.stop()
			h.restart(delivered, tc.at)
			pass(t, h.w)
			if tc.requests > 0 {
				h.waitAct(t)
			}
			for range 3 {
				pass(t, h.w)
			}
			reqs := h.f.requests()
			if len(reqs) != tc.requests || (len(reqs) == 1 && (!reqs[0].Finish || reqs[0].TurnID != "turn-1")) {
				t.Fatalf("requests = %+v, want %d finishing", reqs, tc.requests)
			}
			if got := lineWords(decisionLines(t, h.home, sessA)); len(got) == 0 || got[0] != tc.line {
				t.Fatalf("lines = %v, want %s first", got, tc.line)
			}
			if st := h.state(t); st.PendingWake != nil || len(st.Wakes) != tc.requests {
				t.Fatalf("state = %+v", st)
			}
		})
	}
}

// TestRemovalIsAskedUnderTheRecordedID asks removal's reading of a continued
// session by the id niwa's records name, and takes the answer given for it.
func TestRemovalIsAskedUnderTheRecordedID(t *testing.T) {
	r := newMoveRig(t)
	var asked []string
	r.cfg = func(cfg *Config) {
		cfg.Trees = func(_ context.Context, queries []TreeQuery) map[string]TreeReading {
			for _, q := range queries {
				asked = append(asked, q.Session)
			}
			return map[string]TreeReading{sessA: {Tree: TreeBusy}, sessB: {Tree: TreeQuiet}}
		}
	}
	r.restart()
	r.goesOn(continued)
	r.pass()
	r.reader.set(runner.Listing{Rows: []runner.Row{{ID: sessA[:8], SessionID: sessB, State: "stopped"}}}, nil)
	r.pass()
	if !reflect.DeepEqual(asked, []string{sessA}) {
		t.Fatalf("removal was asked about %v", asked)
	}
	if l := lastReading(t, r.home, sessB); l["reason"] != ReasonTreeBusy {
		t.Fatalf("line = %v, want the recorded id's busy tree", l)
	}
}

// TestTheDaemonsSettleIsReadAfterAMove reads how a continued session ended
// from the daemon's lines about its row's short id, which stays the first one.
func TestTheDaemonsSettleIsReadAfterAMove(t *testing.T) {
	r := newMoveRig(t)
	log := filepath.Join(t.TempDir(), "daemon.log")
	if err := os.WriteFile(log, []byte("[2026-12-07T12:30:00.000Z] [bg] bg settled "+sessA[:8]+" (killed)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	transcript := cleanTranscript(t)
	r.cfg = func(cfg *Config) {
		cfg.DaemonLog = log
		cfg.Transcript = func(Marker) string { return transcript }
		cfg.Trees = func(context.Context, []TreeQuery) map[string]TreeReading {
			return map[string]TreeReading{sessA: {Tree: TreeQuiet}}
		}
	}
	r.restart()
	r.goesOn(continued)
	r.pass()
	r.reader.set(runner.Listing{Rows: []runner.Row{{ID: sessA[:8], SessionID: sessB, State: "stopped"}}}, nil)
	r.pass()
	if l := lastReading(t, r.home, sessB); l["class"] != string(ClassStoppedOnPurpose) || l["reason"] != ReasonStoppedKilled {
		t.Fatalf("line = %v", l)
	}
}

// TestFillInGivesNoSecondMarker leaves a session alone that has a marker under
// either of its ids or beside another running id, and writes the others'.
func TestFillInGivesNoSecondMarker(t *testing.T) {
	with := func(session, recorded string) Marker {
		m := testMarker(session)
		m.RecordedID = recorded
		return m
	}
	const third = "cccccccc-3333-4333-8333-333333333333"
	for name, c := range map[string]struct {
		there *Marker
		found Marker
		want  []string
	}{
		"no marker":                     {nil, with(sessB, sessA), []string{sessB}},
		"one under the first id":        {ptrTo(testMarker(sessA)), with(sessB, sessA), []string{sessA}},
		"one under the same running id": {ptrTo(testMarker(sessB)), with(sessB, sessA), []string{sessB}},
		"one under an earlier new id":   {ptrTo(with(third, sessA)), with(sessB, sessA), []string{third}},
		"one of another session":        {ptrTo(testMarker(third)), with(sessB, sessA), []string{sessB, third}},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			dir := hostdir.ObserverWatchedDir(home)
			if c.there != nil {
				if err := WriteMarker(dir, *c.there); err != nil {
					t.Fatal(err)
				}
			}
			var log bytes.Buffer
			fillIn(context.Background(), Config{Home: home, Reader: &fakeReader{}, Log: &log, FillInTimeout: time.Second,
				FillIn: func(context.Context, runner.Listing) ([]Marker, []error) { return []Marker{c.found}, nil }})
			ms, bad := ReadMarkers(dir)
			var got []string
			for _, m := range ms {
				got = append(got, m.SessionID)
				if c.there != nil && m.SessionID == c.there.SessionID && m != *c.there {
					t.Fatalf("the marker that was there reads %+v", m)
				}
			}
			if len(bad) != 0 || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("markers %v (bad %v), want %v; log %s", got, bad, c.want, log.String())
			}
		})
	}
}

// TestNameDispatches writes the id it is given into the marker and changes
// nothing else in it, in both markers of a move that was cut short too, and
// leaves the marker it is given none for as it is.
func TestNameDispatches(t *testing.T) {
	home := testHome(t)
	dir := hostdir.ObserverWatchedDir(home)
	old, next, own := testMarker(sessA), testMarker(sessB), testMarker(sessFirst)
	old.DispatchID, next.DispatchID = "fill-in", "fill-in"
	next.RecordedID, next.PreviousID = sessA, sessA
	for _, m := range []Marker{old, next, own} {
		if err := WriteMarker(dir, m); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	cfg := Config{Home: home, Log: &log, OwnDispatchID: func(m Marker) string {
		if m.DispatchID == "fill-in" && m.Recorded() == sessA {
			return "d-0002"
		}
		return ""
	}}
	nameDispatches(cfg)
	old.DispatchID, next.DispatchID = "d-0002", "d-0002"
	ms, bad := ReadMarkers(dir)
	if want := []Marker{old, next, own}; len(bad) != 0 || !reflect.DeepEqual(ms, want) {
		t.Fatalf("markers = %+v (bad %v), want %+v", ms, bad, want)
	}
	if log.Len() != 0 {
		t.Fatalf("log = %s", log.String())
	}
	cfg.OwnDispatchID = func(Marker) string { return "../x" }
	nameDispatches(cfg)
	if after, _ := ReadMarkers(dir); !reflect.DeepEqual(after, ms) || !strings.Contains(log.String(), "its dispatch id is not a bare name") {
		t.Fatalf("markers = %+v, log %s, want them kept and the refusal logged", after, log.String())
	}
}

// TestFillInLeavesAMarkerItCantRead writes none beside a file under the first
// id that doesn't read as a marker.
func TestFillInLeavesAMarkerItCantRead(t *testing.T) {
	home := testHome(t)
	dir := hostdir.ObserverWatchedDir(home)
	if err := os.WriteFile(filepath.Join(dir, sessA+markerSuffix), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := testMarker(sessB)
	m.RecordedID = sessA
	fillIn(context.Background(), Config{Home: home, Reader: &fakeReader{}, Log: &bytes.Buffer{}, FillInTimeout: time.Second,
		FillIn: func(context.Context, runner.Listing) ([]Marker, []error) { return []Marker{m}, nil }})
	if exists(filepath.Join(dir, sessB+markerSuffix)) {
		t.Fatal("a second marker was written")
	}
}

func ptrTo[T any](v T) *T { return &v }

// TestALaterSpellOfUnreadableStateIsSaidAgain writes the line once for each
// spell in which the kept state can't be read, whatever the passes between
// them had to write.
func TestALaterSpellOfUnreadableStateIsSaidAgain(t *testing.T) {
	r := newStopRig(t)
	at := func(min int) { r.at(limitAt.Add(time.Duration(min) * time.Minute)) }
	at(10)
	path := filepath.Join(UnstickDir(r.home), sessA+".json")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const unreadable = "usage-limit/cant-tell/attempts-unreadable"
	r.write(path, "{broken")
	at(12)
	at(14)
	r.want(beforeReset, unreadable)
	r.write(path, string(good))
	at(16)
	between := r.words()
	r.write(path, "{broken")
	at(18)
	at(20)
	if got, want := r.words(), append(between, unreadable); !reflect.DeepEqual(got, want) {
		t.Fatalf("stop lines = %v, want %v", got, want)
	}
}

// continuedRig is a stopRig whose sessA continues sessFirst: its job entry,
// its row and the daemon log go by the first id, and removal answers for it
// alone.
func continuedRig(t *testing.T) *stopRig {
	t.Helper()
	r := newStopRig(t)
	if err := os.RemoveAll(filepath.Join(r.jobs, sessA[:8])); err != nil {
		t.Fatal(err)
	}
	m := testMarker(sessA)
	m.RecordedID = sessFirst
	if err := WriteMarker(hostdir.ObserverWatchedDir(r.home), m); err != nil {
		t.Fatal(err)
	}
	r.rows(runner.Row{ID: sessFirst[:8], SessionID: sessA, State: "failed"})
	r.log("claimed-spare "+sessFirst[:8]+" (shell)", "settled "+sessFirst[:8]+" (crashed): exit 1")
	r.holder = nobodyHolds
	r.w.cfg.Trees = func(context.Context, []TreeQuery) map[string]TreeReading {
		return map[string]TreeReading{sessFirst: {Tree: TreeQuiet, Process: ProcessGone}}
	}
	r.w.cfg.CurrentID = func(m Marker) CurrentIDs {
		return CurrentIDs{Running: m.SessionID, Recorded: m.Recorded(), Certain: true}
	}
	return r
}

// entry writes a job state filed under first that names resumed, with fields
// after the two.
func (r *stopRig) entry(first, resumed, fields string) {
	r.t.Helper()
	dir := filepath.Join(r.jobs, first[:8])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	r.write(filepath.Join(dir, "state.json"), `{"sessionId":"`+first+`","resumeSessionId":"`+resumed+`"`+fields+`}`)
}

// TestAContinuedSessionsStopIsDecidedOnItsOwnEntry decides a continued
// session's stop on the job entry filed under its first id, and brings back
// none whose entry niwa can't be certain of, on an armed host as well.
func TestAContinuedSessionsStopIsDecidedOnItsOwnEntry(t *testing.T) {
	const queued = `,"inFlight":{"queued":0}`
	const asked = queued + `,"needsAsk":{"id":"q1"}`
	const other = "eeeeeeee-5555-4555-8555-555555555555"
	uncertain := func(ids CurrentIDs) func(*stopRig) {
		return func(r *stopRig) {
			r.entry(sessFirst, sessA, queued)
			r.w.cfg.CurrentID = func(Marker) CurrentIDs { return ids }
		}
	}
	for name, tc := range map[string]struct {
		set  func(r *stopRig)
		want string
	}{
		"nothing asked":              {func(r *stopRig) { r.entry(sessFirst, sessA, queued) }, limitDue},
		"a question open":            {func(r *stopRig) { r.entry(sessFirst, sessA, asked) }, onPerson},
		"a question, no error":       {func(r *stopRig) { r.entry(sessFirst, sessA, asked); r.transcript = cleanTranscript(r.t) }, forPerson},
		"no entry":                   {func(*stopRig) {}, causeUnknown},
		"under another first id":     {func(r *stopRig) { r.entry(other, sessA, queued) }, causeUnknown},
		"two entries":                {func(r *stopRig) { r.entry(sessFirst, sessA, queued); r.entry(other, sessA, queued) }, causeUnknown},
		"the entry names another id": {func(r *stopRig) { r.entry(sessFirst, other, queued) }, causeUnknown},
		"the ids aren't certain":     {uncertain(CurrentIDs{Running: sessA, Recorded: sessFirst}), causeUnknown},
		"the ids can't be told":      {uncertain(CurrentIDs{}), causeUnknown},
		"a niwa stop after the change": {func(r *stopRig) {
			r.entry(sessFirst, sessA, queued)
			r.w.cfg.StopFacts = func(m Marker, _ time.Time) StopFacts {
				if m.SessionID == sessA && m.Recorded() == sessFirst {
					r.stop.StopNote.Kind = NoteStanding
				}
				return r.stop
			}
		}, "stopped-on-purpose/leave/stopped-on-purpose"},
	} {
		for _, armed := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", armed"}[armed], func(t *testing.T) {
				r := continuedRig(t)
				tc.set(r)
				if armed {
					seedRecord(t, r.home, armAt, 0)
					if _, err := Arm(r.home, true, testArmedBy, nil, armAt); err != nil {
						t.Fatal(err)
					}
				}
				r.at(limitResets.Add(time.Hour))
				r.want(tc.want)
				if armed && !isArmed(r.home) {
					t.Fatal("the pass disarmed the host")
				}
				if n := hostActs(t, r.home); n != 0 {
					t.Fatalf("the host's history holds %d acts", n)
				}
			})
		}
	}
}

// TestAContinuedWorkersParentWaitGoesOn changes an idle worker's id while its
// parent is gone: it still reads idle from the entry under its first id, the
// parent and the time it went are the same, and no line is written again.
func TestAContinuedWorkersParentWaitGoesOn(t *testing.T) {
	home := testHome(t, sessA)
	jobs := idleJobs(t)
	reader := idleReader()
	f := &orphanFacts{
		parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
		owner:  &OwnerAnswer{Answer: OwnerOrphaned, Identities: []string{parentA + "/d1"}, Answers: []string{"question-owner=orphaned"}},
	}
	changed := false
	var askedAs, walkedAs []string
	w := orphanWatcher(t, home, jobs, reader, f, orphanStart, func(cfg *Config) {
		cfg.CurrentID = func(m Marker) CurrentIDs {
			if changed {
				return continued
			}
			return CurrentIDs{Running: m.SessionID, Recorded: m.Recorded(), Certain: true}
		}
		cfg.Parent = func(m Marker) ParentFacts {
			askedAs = append(askedAs, m.DispatchID)
			return f.parent
		}
		cfg.Ancestors = func(m Marker, parent string) AncestorFacts {
			walkedAs = append(walkedAs, m.DispatchID+"/"+parent)
			return f.ancestors
		}
	})
	passes(t, w, 5)
	changed = true
	reader.listing.Rows[0].SessionID = sessB
	if err := os.WriteFile(filepath.Join(jobs, sessA[:8], "state.json"), []byte(`{"sessionId":"`+sessA+`","resumeSessionId":"`+sessB+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	passes(t, w, 10)

	if got := lineWords(decisionLines(t, home, sessA)); !reflect.DeepEqual(got, []string{"leave/parent-gone-waiting"}) {
		t.Fatalf("lines before the change = %v", got)
	}
	after := decisionLines(t, home, sessB)
	if got := lineWords(after); !reflect.DeepEqual(got, []string{"would-act/orphaned"}) {
		t.Fatalf("lines after the change = %v", got)
	}
	if after[0]["parent"] != parentA {
		t.Fatalf("line = %v", after[0])
	}
	if at, _ := time.Parse(time.RFC3339Nano, after[0]["t"].(string)); at.Sub(orphanStart) != OrphanWait {
		t.Fatalf("the would-send came at %v, want %v after the first absent pass", at, OrphanWait)
	}
	for _, d := range askedAs {
		if d != testMarker(sessA).DispatchID {
			t.Fatalf("the parent was asked for as %v", askedAs)
		}
	}
	if len(walkedAs) == 0 {
		t.Fatal("no ancestor was asked for")
	}
	for _, d := range walkedAs {
		if d != testMarker(sessA).DispatchID+"/"+parentA {
			t.Fatalf("the ancestors were asked for as %v", walkedAs)
		}
	}
	if l := lastReading(t, home, sessB); l["class"] != string(ClassTurnEndedIdle) {
		t.Fatalf("line = %v", l)
	}
}
