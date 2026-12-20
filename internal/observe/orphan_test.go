package observe

import (
	"slices"
	"testing"
	"time"
)

var orphanNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

const (
	parentA   = "11111111-1111-4111-8111-111111111111"
	parentB   = "22222222-2222-4222-8222-222222222222"
	ancestorA = "33333333-3333-4333-8333-333333333333"
)

// orphanAnswer is a question-owner function that answers a and counts its
// calls.
func orphanAnswer(a OwnerAnswer, calls *int) func(string, time.Time) OwnerAnswer {
	return func(string, time.Time) OwnerAnswer {
		*calls++
		return a
	}
}

func TestDecideOrphanTable(t *testing.T) {
	gone := orphanNow.Add(-OrphanWait)
	kept := &OrphanNote{Decision: DecisionLeave, Reason: WhyParentGoneWaiting, Parent: parentA, GoneSince: gone}
	absent := ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent}
	orphaned := OwnerAnswer{Answer: OwnerOrphaned, Identities: []string{parentA + "/d1"}, Answers: []string{"question-owner=orphaned"}}
	for _, c := range []struct {
		name      string
		parent    ParentFacts
		kept      *OrphanNote
		owner     *OwnerAnswer
		ancestors *AncestorFacts
		want      Decision
		reason    DecisionReason
		asked     bool
		walked    bool
	}{
		{"lineage unreadable", ParentFacts{}, nil, nil, nil, DecisionCantTell, WhyLineageUnreadable, false, false},
		{"no parent", ParentFacts{OK: true}, nil, nil, nil, DecisionLeave, WhyParentUnknown, false, false},
		{"parent live", ParentFacts{OK: true, SessionID: parentA, Presence: PresencePresent}, kept, &orphaned, nil, DecisionLeave, WhyParentLive, false, false},
		{"parent unreadable", ParentFacts{OK: true, SessionID: parentA, Presence: PresenceUnknown}, kept, &orphaned, nil, DecisionCantTell, WhyParentCantTell, false, false},
		{"first absent", absent, nil, &orphaned, nil, DecisionLeave, WhyParentGoneWaiting, false, false},
		{"absent nine minutes", absent, &OrphanNote{Parent: parentA, GoneSince: orphanNow.Add(-9 * time.Minute)}, &orphaned, nil, DecisionLeave, WhyParentGoneWaiting, false, false},
		{"a new parent restarts the wait", ParentFacts{OK: true, SessionID: parentB, Presence: PresenceAbsent}, kept, &orphaned, nil, DecisionLeave, WhyParentGoneWaiting, false, false},
		{"no command", absent, kept, nil, &AncestorFacts{}, DecisionLeave, WhyQuestionOwnerUnconfigured, false, false},
		{"command unconfigured", absent, kept, &OwnerAnswer{Fail: WhyQuestionOwnerUnconfigured}, &AncestorFacts{}, DecisionLeave, WhyQuestionOwnerUnconfigured, true, false},
		{"command failed", absent, kept, &OwnerAnswer{Fail: WhyAnswerFailed, Command: "q", Detail: "boom"}, &AncestorFacts{}, DecisionCantTell, WhyAnswerFailed, true, false},
		{"answer unreadable", absent, kept, &OwnerAnswer{Fail: WhyAnswerUnreadable}, &AncestorFacts{}, DecisionCantTell, WhyAnswerUnreadable, true, false},
		{"undecided", absent, kept, &OwnerAnswer{Fail: WhyAnswerUndecided}, &AncestorFacts{}, DecisionCantTell, WhyAnswerUndecided, true, false},
		{"no question", absent, kept, &OwnerAnswer{Answer: OwnerNone}, &AncestorFacts{}, DecisionLeave, WhyNoOpenQuestion, true, false},
		{"handed over", absent, kept, &OwnerAnswer{Answer: OwnerOwned, Owners: []string{parentB}}, &AncestorFacts{}, DecisionLeave, WhyOwnerLive, true, false},
		{"an unknown word", absent, kept, &OwnerAnswer{Answer: "maybe"}, &AncestorFacts{}, DecisionCantTell, WhyAnswerUnreadable, true, false},
		{"ancestor live", absent, kept, &orphaned, &AncestorFacts{Live: ancestorA}, DecisionLeave, WhyAncestorLive, true, true},
		{"ancestor unreadable", absent, kept, &orphaned, &AncestorFacts{Unknown: ancestorA}, DecisionCantTell, WhyAncestorCantTell, true, true},
		{"no walk", absent, kept, &orphaned, nil, DecisionCantTell, WhyAncestorCantTell, true, false},
		{"orphaned", absent, kept, &orphaned, &AncestorFacts{}, DecisionWouldAct, WhyOrphaned, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var asked, walked int
			in := OrphanInput{Parent: c.parent, Kept: c.kept, Now: orphanNow}
			if c.owner != nil {
				in.Owner = orphanAnswer(*c.owner, &asked)
			}
			if c.ancestors != nil {
				in.Ancestors = func(string) AncestorFacts { walked++; return *c.ancestors }
			}
			r := DecideOrphan(in)
			if r.Decision != c.want || r.Reason != c.reason {
				t.Fatalf("got %s/%s, want %s/%s", r.Decision, r.Reason, c.want, c.reason)
			}
			if (asked > 0) != c.asked || (walked > 0) != c.walked {
				t.Fatalf("asked %d, walked %d; want asked %v, walked %v", asked, walked, c.asked, c.walked)
			}
			if (r.Request != nil) != (c.reason == WhyOrphaned) {
				t.Fatalf("request = %+v for %s", r.Request, c.reason)
			}
		})
	}
}

func TestDecideOrphanKeepsAndClearsTheGoneTime(t *testing.T) {
	since := orphanNow.Add(-3 * time.Minute)
	kept := &OrphanNote{Decision: DecisionLeave, Reason: WhyParentGoneWaiting, Parent: parentA, GoneSince: since}
	for _, c := range []struct {
		name     string
		presence Presence
		want     time.Time
	}{
		{"absent keeps it", PresenceAbsent, since},
		{"unknown keeps it", PresenceUnknown, since},
		{"present clears it", PresencePresent, time.Time{}},
	} {
		r := DecideOrphan(OrphanInput{Parent: ParentFacts{OK: true, SessionID: parentA, Presence: c.presence}, Kept: kept, Now: orphanNow})
		if !r.GoneSince.Equal(c.want) {
			t.Errorf("%s: gone since %v, want %v", c.name, r.GoneSince, c.want)
		}
	}
	// An unknown reading with nothing kept doesn't start the wait.
	if r := DecideOrphan(OrphanInput{Parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceUnknown}, Now: orphanNow}); !r.GoneSince.IsZero() || r.Reason != WhyParentCantTell {
		t.Fatalf("unknown with no note: %+v", r)
	}
	// A gone time in the future, as after the clock went back, starts again.
	future := &OrphanNote{Parent: parentA, GoneSince: orphanNow.Add(time.Hour)}
	r := DecideOrphan(OrphanInput{Parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent}, Kept: future, Now: orphanNow})
	if !r.GoneSince.Equal(orphanNow) || r.Reason != WhyParentGoneWaiting {
		t.Fatalf("future gone time: %+v", r)
	}
}

func TestDecideOrphanBuildsTheRequestTheLineCarries(t *testing.T) {
	gone := orphanNow.Add(-time.Hour)
	ids := []string{parentA + "/d1", parentA + "/d2"}
	var asked int
	r := DecideOrphan(OrphanInput{
		Parent:    ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
		Kept:      &OrphanNote{Parent: parentA, GoneSince: gone},
		Now:       orphanNow,
		Owner:     orphanAnswer(OwnerAnswer{Answer: OwnerOrphaned, Identities: ids, Answers: []string{"question-owner=orphaned"}}, &asked),
		Ancestors: func(string) AncestorFacts { return AncestorFacts{} },
	})
	want := ReturnRequest{Parent: parentA, GoneSince: gone, Identities: ids, Message: MessageOrphanReturn}
	if r.Request == nil || r.Request.Parent != want.Parent || !r.Request.GoneSince.Equal(gone) || !slices.Equal(r.Request.Identities, ids) || r.Request.Message != want.Message {
		t.Fatalf("request = %+v, want %+v", r.Request, want)
	}
	l := r.line(Marker{SessionID: sessA}, 0, orphanNow)
	if l.Decision != DecisionWouldAct || l.Reason != WhyOrphaned || l.Parent != parentA || l.Message != MessageOrphanReturn ||
		!slices.Equal(l.Identities, ids) || !slices.Equal(l.Answers, []string{"question-owner=orphaned"}) || l.Class != ClassTurnEndedIdle {
		t.Fatalf("line = %+v", l)
	}
}

// TestOrphanReturnMessageWordForWord holds the message to the design's text,
// so a change to what niwa would tell a worker is a change someone reviews.
func TestOrphanReturnMessageWordForWord(t *testing.T) {
	const want = "This turn was started by niwa, not by a person. The session you sent your question to is gone, and no session above it is left to own the question. The decision is yours again. Read the question back from where you recorded it. Decide it within your own authority and carry on, or record it as open to a person and ask it. Nothing was answered, approved or withdrawn on your behalf."
	if OrphanReturnMessage != want {
		t.Fatalf("message = %q", OrphanReturnMessage)
	}
	got, err := ReturnMessage(MessageOrphanReturn)
	if err != nil || got != want {
		t.Fatalf("ReturnMessage(%q) = %q, %v", MessageOrphanReturn, got, err)
	}
	for _, name := range []string{"", "orphan-return ", "Orphan-Return", want} {
		if text, err := ReturnMessage(name); err == nil || text != "" {
			t.Errorf("ReturnMessage(%q) = %q, %v; want a refusal", name, text, err)
		}
	}
}

func TestOrphanLinesChangeOnly(t *testing.T) {
	waiting := OrphanResult{Decision: DecisionLeave, Reason: WhyParentGoneWaiting, Parent: parentA, GoneSince: orphanNow}
	live := OrphanResult{Decision: DecisionLeave, Reason: WhyParentLive, Parent: parentA}
	unknown := OrphanResult{Decision: DecisionLeave, Reason: WhyParentUnknown}
	if live.changedFrom(nil) || unknown.changedFrom(nil) {
		t.Fatal("a quiet result with no note is a change")
	}
	if live.note() != nil {
		t.Fatal("a quiet result keeps a note")
	}
	if !waiting.changedFrom(nil) {
		t.Fatal("a first waiting result isn't a change")
	}
	n := waiting.note()
	later := waiting
	later.GoneSince = orphanNow.Add(time.Minute)
	if later.changedFrom(n) {
		t.Fatal("a moved gone time alone is a change")
	}
	if !live.changedFrom(n) {
		t.Fatal("a return to a live parent from a note isn't a change")
	}
	other := waiting
	other.Identities = []string{"x/y"}
	if !other.changedFrom(n) {
		t.Fatal("new identities aren't a change")
	}
}
