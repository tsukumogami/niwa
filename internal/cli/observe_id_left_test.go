package cli

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// The tests here are about a session that left an id whose transcript the
// watcher then no longer reads (observe.Marker.IDLeftAt).

// passOver has one pass of the watcher read the fixture's session, listed
// under id, and returns the one marker it leaves.
func (rf *retaskFixture) passOver(t *testing.T, id string) observe.Marker {
	t.Helper()
	cfg := observerConfig(rf.home, "", &strings.Builder{})
	cfg.Reader = &fillInReader{listing: listed(id)}
	cfg.Trees = func(context.Context, []observe.TreeQuery) map[string]observe.TreeReading { return nil }
	if err := observe.NewWatcher(cfg, "v").Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	ms, bad := observe.ReadMarkers(hostdir.ObserverWatchedDir(rf.home))
	if len(bad) != 0 || len(ms) != 1 || ms[0].SessionID != id {
		t.Fatalf("markers = %+v (unreadable %v), want one under %s", ms, bad, id)
	}
	return ms[0]
}

// watched writes m as the session's marker, for passes on this home.
func (rf *retaskFixture) watched(t *testing.T, m observe.Marker) {
	t.Helper()
	if err := hostdir.EnsureObserverTree(rf.home); err != nil {
		t.Fatal(err)
	}
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(rf.home), m); err != nil {
		t.Fatal(err)
	}
}

// leftSecondID is a session continued a second time, a minute after a person
// typed under its second id, and its marker after the pass that noticed.
func leftSecondID(t *testing.T, mods ...func(*retaskFixture, *retaskSetup)) (*retaskFixture, observe.Marker) {
	t.Helper()
	rf := continuedAct(t, append(mods, func(_ *retaskFixture, s *retaskSetup) { s.Session.SessionID = thirdID })...)
	anyAuthority(t)
	m := continuedMarker(rf)
	m.PreviousID, m.DispatchedAt = "", time.Now().Add(-5*time.Hour)
	rf.watched(t, m)
	rf.writeTranscriptOf(t, retaskResumedSID, turnAt("typed", time.Now().Add(-time.Minute)))
	old := time.Now().Add(-2 * time.Hour)
	rf.writeTranscriptOf(t, thirdID, turnAt("turn-1", old), callAt("turn-2", old, "Bash"))

	before := time.Now()
	m = rf.passOver(t, thirdID)
	if m.IDLeftAt.Before(before) || m.IDLeftAt.After(time.Now()) || m.Recorded() != resumeTestSessionID {
		t.Fatalf("marker = %+v, want the second id left just now", m)
	}
	return rf, m
}

// TestAPersonUnderAnIDTheSessionLeft holds the session for 30 minutes from
// when the watcher noticed that nothing reads its second id's transcript any
// more: in the pass, before a stop, and before a wake it is owed.
func TestAPersonUnderAnIDTheSessionLeft(t *testing.T) {
	rf, m := leftSecondID(t)
	// Another watcher process reads the same time.
	if again := rf.passOver(t, thirdID); !again.IDLeftAt.Equal(m.IDLeftAt) {
		t.Fatalf("left at %v, and at %v after a restart", m.IDLeftAt, again.IDLeftAt)
	}
	now := time.Now()
	for place, facts := range presenceReads(m, now) {
		if d, why := decideDialog(facts, now); d != observe.DecisionLeave || why != observe.WhyUnattributedActive {
			t.Errorf("%s: Decide = %s, %s; want leave, unattributed-active", place, d, why)
		}
		if got := facts.LastPersonActivity; !got.OK || time.Since(got.Value) < time.Hour {
			t.Errorf("%s: person = %+v, want no newer turn than the ones read", place, got)
		}
	}
	if res := observerUnstick(context.Background(), m, promptRequest()); res.State != string(observe.WhyUnattributedActive) || res.Stopped || res.Sent {
		t.Errorf("a stop: %+v, want unattributed-active and nothing done", res)
	}

	m.IDLeftAt = time.Now().Add(-observe.PersonWindow)
	now = time.Now()
	for place, facts := range presenceReads(m, now) {
		if d, why := decideDialog(facts, now); d == observe.DecisionLeave || why != observe.WhyNobodyThere {
			t.Errorf("%s, 30 minutes later: Decide = %s, %s; want nobody-there", place, d, why)
		}
	}
	if res := observerUnstick(context.Background(), m, rf.standOn(t, m, promptRequest())); res.State != observe.OutcomeDelivered || !res.Stopped {
		t.Errorf("30 minutes later: %+v, want delivered after a stop", res)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
		t.Errorf("%d stops and %d wakes, want one of each", stops, wakes)
	}

	rf, m = leftSecondID(t, stoppedWorker)
	owed := promptRequest()
	owed.Finish, owed.StoppedAt, owed.TurnID = true, time.Now(), "turn-2"
	if res := observerUnstick(context.Background(), m, owed); res.State != string(observe.WhyUnattributedActive) || res.Sent {
		t.Errorf("an owed wake: %+v, want unattributed-active and nothing sent", res)
	}
	m.IDLeftAt = time.Now().Add(-observe.PersonWindow)
	ranOn := owed
	ranOn.TurnID = "typed"
	if res := observerUnstick(context.Background(), m, ranOn); res.State != string(observe.WhyWakeStale) || res.Sent {
		t.Errorf("an owed wake, stopped on the second id's last turn: %+v, want wake-stale and nothing sent", res)
	}
	if res := observerUnstick(context.Background(), m, owed); res.State != observe.OutcomeDelivered || !res.Sent {
		t.Errorf("an owed wake, 30 minutes later: %+v, want delivered", res)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 1 {
		t.Errorf("an owed wake: %d stops and %d wakes, want one wake", stops, wakes)
	}
}

// TestAFirstMoveHoldsNothing continues a session once. Both transcripts are
// read from then on, so its move starts no hold.
func TestAFirstMoveHoldsNothing(t *testing.T) {
	rf := continuedAct(t)
	rf.watched(t, observe.Marker{SessionID: resumeTestSessionID, DispatchID: resumeTestDispatchID,
		WorkspaceRoot: rf.root, Instance: rf.instancePath(), DispatchedAt: time.Now()})
	m := rf.passOver(t, retaskResumedSID)
	if !m.IDLeftAt.IsZero() || m.Recorded() != resumeTestSessionID {
		t.Fatalf("marker = %+v, want both ids and none left", m)
	}
	if res := observerUnstick(context.Background(), m, rf.standOn(t, m, promptRequest())); res.State != observe.OutcomeDelivered || !res.Stopped {
		t.Errorf("result = %+v, want delivered after a stop", res)
	}
}

// TestALaterEntryBesideAnIDLeft keeps the later of the time an id was left and
// an entry niwa can't place, whichever that is.
func TestALaterEntryBesideAnIDLeft(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ten, twenty := now.Add(-10*time.Minute), now.Add(-20*time.Minute)
	for name, tc := range map[string]struct{ command, left time.Time }{
		"the entry is later": {ten, twenty},
		"the id left later":  {twenty, ten},
	} {
		rf := newRetaskFixture(t, resumedRetaskSetup(t))
		writeTestFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID), labelledTurn(now.Add(-5*time.Hour), "human"))
		writeTestFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), retaskResumedSID), commandLine(tc.command)+transcriptReply(tc.command))
		m := continuedMarker(rf)
		m.IDLeftAt = tc.left
		for place, facts := range presenceReads(m, now) {
			if got := facts.LastUnattributedActivity; !got.OK || !got.Value.Equal(ten) {
				t.Errorf("%s, %s: unattributed = %+v, want %v", name, place, got, ten)
			}
		}
	}
}

// TestAnActWithoutTheFirstTranscript acts on a continued session whose first
// transcript is gone, and leaves one alone whose first is there and can't be
// read.
func TestAnActWithoutTheFirstTranscript(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(path string) error
		want  string
		acts  int
	}{
		"gone": {func(string) error { return nil }, observe.OutcomeDelivered, 1},
		"a folder in its place": {func(p string) error { return os.Mkdir(p, 0o700) },
			string(observe.WhyActivityUnreadable), 0},
	} {
		t.Run(name, func(t *testing.T) {
			rf := continuedAct(t)
			p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := tc.spoil(p); err != nil {
				t.Fatal(err)
			}
			if res := observerUnstick(context.Background(), continuedMarker(rf), rf.standOn(t, continuedMarker(rf), promptRequest())); res.State != tc.want {
				t.Errorf("result = %+v, want %s", res, tc.want)
			}
			if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != tc.acts || wakes != tc.acts {
				t.Errorf("%d stops and %d wakes, want %d of each", stops, wakes, tc.acts)
			}
		})
	}
}
