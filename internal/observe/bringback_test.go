package observe

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// dueInput is a bring-back every row lets through: a cause that is due,
// nothing that keeps the session down, and nobody holding it.
func dueInput() bringBackInput {
	return bringBackInput{
		Cause: stopCause{Cause: CauseUsageLimit, Reason: WhyUsageLimit, Due: limitAt, Wait: WhyBeforeReset},
		Facts: readFacts(), Over: OverNo, StateOK: true, HostOK: true, Holder: HolderNone, Now: limitAt,
	}
}

// actsAt is n acts, the latest a minute before now and each a minute before
// the next.
func actsAt(now time.Time, n int) []time.Time {
	var acts []time.Time
	for i := range n {
		acts = append(acts, now.Add(-time.Duration(i+1)*time.Minute))
	}
	return acts
}

// bringBackRows are the table's rows in its order: what makes each apply, and
// what it answers.
var bringBackRows = []struct {
	name     string
	edit     func(in *bringBackInput)
	decision Decision
	reason   DecisionReason
}{
	{"over mark unreadable", func(in *bringBackInput) { in.Over = OverUnreadable }, DecisionCantTell, WhyOverUnreadable},
	{"a mode command that can't answer", func(in *bringBackInput) { in.ModeFail = WhyAnswerTimeout }, DecisionCantTell, WhyAnswerTimeout},
	{"mode unreadable", func(in *bringBackInput) { in.Facts.Mode.OK = false }, DecisionCantTell, WhyModeUnreadable},
	{"wait record unreadable", func(in *bringBackInput) { in.Facts.Wait.OK = false }, DecisionCantTell, WhyHoldUnreadable},
	{"kept state unreadable", func(in *bringBackInput) { in.StateOK = false }, DecisionCantTell, WhyAttemptsUnreadable},
	{"host history unreadable", func(in *bringBackInput) { in.HostOK = false }, DecisionCantTell, WhyAttemptsUnreadable},
	{"person activity unreadable", func(in *bringBackInput) { in.Facts.LastPersonActivity.OK = false }, DecisionCantTell, WhyActivityUnreadable},
	{"unattributed turn unreadable", func(in *bringBackInput) { in.Facts.LastUnattributedActivity.OK = false }, DecisionCantTell, WhyUnattributedUnreadable},
	{"marked over", func(in *bringBackInput) {
		if in.Over != OverUnreadable {
			in.Over = OverYes
		}
	}, DecisionLeave, WhyOver},
	{"interactive", func(in *bringBackInput) { in.Facts.Mode.Value = ModeInteractive }, DecisionLeave, WhyInteractive},
	{"no mode", func(in *bringBackInput) {
		if in.Facts.Mode.Value == ModeAuto {
			in.Facts.Mode.Value = ""
		}
	}, DecisionLeave, WhyInteractive},
	{"a cause never brought back", func(in *bringBackInput) {
		in.Cause = never(CauseStoppedOnPurpose, DecisionLeave, WhyStoppedOnPurpose)
	}, DecisionLeave, WhyStoppedOnPurpose},
	{"held", func(in *bringBackInput) { in.Facts.Wait.Value = true }, DecisionLeave, WhyHeld},
	{"a wake of the wake pass's", func(in *bringBackInput) { in.WakeOwns = true }, DecisionLeave, WhyWakeOwned},
	{"three attempts", func(in *bringBackInput) { in.Attempts = MaxAttempts }, DecisionLeave, WhyAttemptsUsed},
	{"three undelivered in a row", func(in *bringBackInput) { in.Undelivered = MaxAttempts }, DecisionLeave, WhyGaveUp},
	{"one undelivered lately", func(in *bringBackInput) {
		in.LastUndelivered = in.Now.Add(-AttemptLapse + time.Second)
	}, DecisionLeave, WhyRetryWait},
	{"six wakes in a day", func(in *bringBackInput) { in.Wakes = actsAt(in.Now, DailyWakes) }, DecisionLeave, WhyDailyLimit},
	{"twelve acts on the host in an hour", func(in *bringBackInput) { in.HostActs = actsAt(in.Now, HostActs) }, DecisionLeave, WhyHostLimit},
	{"a person active", func(in *bringBackInput) {
		in.Facts.LastPersonActivity.Value = in.Now.Add(-PersonWindow + time.Second)
	}, DecisionLeave, WhyPersonActive},
	{"an unattributed turn", func(in *bringBackInput) {
		in.Facts.LastUnattributedActivity.Value = in.Now.Add(-PersonWindow + time.Second)
	}, DecisionLeave, WhyUnattributedActive},
	{"waiting for something to happen", func(in *bringBackInput) {
		if !in.Cause.Never {
			in.Cause.NotYet, in.Cause.Wait = DecisionLeave, WhyNoWork
		}
	}, DecisionLeave, WhyNoWork},
	{"not due yet", func(in *bringBackInput) {
		if !in.Cause.Never {
			in.Cause.Due = in.Now.Add(time.Second)
		}
	}, DecisionLeave, WhyBeforeReset},
	{"holder unreadable", func(in *bringBackInput) { in.Holder = HolderUnreadable }, DecisionCantTell, WhyHolderUnreadable},
	{"held elsewhere", func(in *bringBackInput) {
		if in.Holder != HolderUnreadable {
			in.Holder = HolderHeld
		}
	}, DecisionLeave, WhyHeldElsewhere},
}

// TestBringBackTakesTheFirstRowThatApplies gives each row alone, and then
// with every later row applying too, which none of may change its answer.
func TestBringBackTakesTheFirstRowThatApplies(t *testing.T) {
	if d, why := decideBringBack(dueInput()); d != DecisionWouldAct || why != WhyUsageLimit {
		t.Fatalf("with nothing in the way: %s %s", d, why)
	}
	for i, row := range bringBackRows {
		alone := dueInput()
		row.edit(&alone)
		if d, why := decideBringBack(alone); d != row.decision || why != row.reason {
			t.Errorf("%s alone: %s %s, want %s %s", row.name, d, why, row.decision, row.reason)
		}
		all := dueInput()
		for _, later := range bringBackRows[i:] {
			later.edit(&all)
		}
		if d, why := decideBringBack(all); d != row.decision || why != row.reason {
			t.Errorf("%s with every later row: %s %s, want %s %s", row.name, d, why, row.decision, row.reason)
		}
	}
}

// TestTheCountsStopAtTheirBounds takes each count one short of its row and
// each time exactly at its window's end, both of which let the session
// through, and the smallest step past them that doesn't.
func TestTheCountsStopAtTheirBounds(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(in *bringBackInput)
		want DecisionReason
	}{
		"two attempts":            {func(in *bringBackInput) { in.Attempts = 2 }, WhyUsageLimit},
		"four attempts":           {func(in *bringBackInput) { in.Attempts = 4 }, WhyAttemptsUsed},
		"two undelivered":         {func(in *bringBackInput) { in.Undelivered = 2 }, WhyUsageLimit},
		"undelivered 30 min ago":  {func(in *bringBackInput) { in.LastUndelivered = in.Now.Add(-30 * time.Minute) }, WhyUsageLimit},
		"undelivered just now":    {func(in *bringBackInput) { in.LastUndelivered = in.Now }, WhyRetryWait},
		"five wakes in a day":     {func(in *bringBackInput) { in.Wakes = actsAt(in.Now, 5) }, WhyUsageLimit},
		"five and one in flight":  {func(in *bringBackInput) { in.Wakes, in.InFlight = actsAt(in.Now, 5), in.Now }, WhyDailyLimit},
		"four and one in flight":  {func(in *bringBackInput) { in.Wakes, in.InFlight = actsAt(in.Now, 4), in.Now }, WhyUsageLimit},
		"six, the oldest a day":   {func(in *bringBackInput) { in.Wakes = append(actsAt(in.Now, 5), in.Now.Add(-24*time.Hour)) }, WhyUsageLimit},
		"eleven acts on the host": {func(in *bringBackInput) { in.HostActs = actsAt(in.Now, 11) }, WhyUsageLimit},
		"twelve, one an hour old": {func(in *bringBackInput) { in.HostActs = append(actsAt(in.Now, 11), in.Now.Add(-time.Hour)) }, WhyUsageLimit},
	} {
		in := dueInput()
		tc.edit(&in)
		if _, why := decideBringBack(in); why != tc.want {
			t.Errorf("%s: %s, want %s", name, why, tc.want)
		}
	}
}

// TestBringBackNeverActs answers would-act at most, whatever the input, since
// nothing is wired to act.
func TestBringBackNeverActs(t *testing.T) {
	in := dueInput()
	in.Facts.LastPersonActivity.Value = in.Now.Add(-PersonWindow)
	in.Facts.LastUnattributedActivity.Value = in.Now.Add(-PersonWindow)
	if d, _ := decideBringBack(in); d != DecisionWouldAct {
		t.Fatalf("at the window's end: %s, want would-act", d)
	}
}

// TestOnlyThreeSettlesRuleOutAStop reads each word the daemon log's last line
// can give on its own, with no earlier end remembered beside it, and then with
// one: the log reader sets both for a kill, and each has to keep the session
// down without the other.
func TestOnlyThreeSettlesRuleOutAStop(t *testing.T) {
	for word, want := range map[sources.DaemonEvent]bool{
		sources.DaemonCrashed: true, sources.DaemonRetired: true, sources.DaemonRunning: true,
		sources.DaemonKilled: false, sources.DaemonDone: false, sources.DaemonRetiring: false,
		sources.DaemonUnknownSettle: false, sources.DaemonNone: false, sources.DaemonUnreadable: false,
		"a word this niwa doesn't know": false,
	} {
		if got := nobodyStopped("failed", sources.DaemonJob{Event: word, Claimed: claimedAt}); got != want {
			t.Errorf("settle %q rules out a stop: %v, want %v", word, got, want)
		}
		for _, end := range []sources.DaemonEvent{sources.DaemonKilled, sources.DaemonUnknownSettle, sources.DaemonDone} {
			if nobodyStopped("failed", sources.DaemonJob{Event: word, Claimed: claimedAt, OpenEnd: end}) {
				t.Errorf("settle %q after %q rules out a stop", word, end)
			}
		}
		if nobodyStopped("stopped", sources.DaemonJob{Event: word, Claimed: claimedAt}) {
			t.Errorf("settle %q of a job listed stopped rules out a stop", word)
		}
		if nobodyStopped("failed", sources.DaemonJob{Event: word}) {
			t.Errorf("settle %q of a job whose start wasn't read rules out a stop", word)
		}
	}
}

// TestACantTellStopIsNeverALimit takes a stop niwa can't tell about whose
// transcript ends on a usage limit, with every row above letting it through.
func TestACantTellStopIsNeverALimit(t *testing.T) {
	r := stopReading{
		Reading: Reading{Class: ClassCantTell, Reason: ReasonNoCleanTurnEnd, Sources: Sources{State: "failed", TurnEnd: sources.TurnEndRateLimit, ErrorAt: limitAt, LimitResets: limitResets}},
		Job:     sources.DaemonJob{Event: sources.DaemonCrashed, Claimed: claimedAt},
		Record:  nobodyAsked,
		Now:     limitResets,
	}
	facts := StopFacts{StopNote: NoteFact{Kind: NoteNone}, Over: OverNo}
	if c := causeOf(r, facts, BringBackState{}); !c.Never || c.Cause != CauseUnknown || c.Reason != WhyCauseUnknown {
		t.Errorf("cause = %+v, want one niwa can't tell", c)
	}
	r.Reading.Class = ClassUsageLimit
	if c := causeOf(r, facts, BringBackState{}); c.Cause != CauseUsageLimit {
		t.Errorf("the same stop, told: %+v", c)
	}
}

// TestWhichReadingsAreStops sorts readings with and without a live process.
// One the runner relaunched, one that may still be running and one with no row
// are neither a stop nor a live session.
func TestWhichReadingsAreStops(t *testing.T) {
	live := Sources{PID: 7, Status: "idle"}
	for name, tc := range map[string]struct {
		r    Reading
		want stopKind
	}{
		"working":                       {Reading{Class: ClassWorking, Sources: live}, stopLive},
		"live, can't tell":              {Reading{Class: ClassCantTell, Reason: ReasonTranscriptUnreadable, Sources: live}, stopLive},
		"live, on a usage limit":        {Reading{Class: ClassUsageLimit, Sources: live}, stopStalled},
		"live, on a failed request":     {Reading{Class: ClassFailedRequest, Sources: live}, stopStalled},
		"relaunched by the runner":      {Reading{Class: ClassCantTell, Reason: ReasonRunnerRelaunched, Sources: live}, stopNeither},
		"died":                          {Reading{Class: ClassProcessDied}, stopDown},
		"no live process, can't tell":   {Reading{Class: ClassCantTell, Reason: ReasonNoLiveProcess}, stopDown},
		"its process may still run":     {Reading{Class: ClassCantTell, Reason: ReasonPIDLive}, stopNeither},
		"its process can't be read":     {Reading{Class: ClassCantTell, Reason: ReasonProcessUnreadable}, stopNeither},
		"work of its own still runs":    {Reading{Class: ClassCantTell, Reason: ReasonTreeBusy}, stopNeither},
		"no row, but something runs":    {Reading{Class: ClassCantTell, Reason: ReasonNoRowLive}, stopNeither},
		"no longer listed":              {Reading{Class: ClassGone, Reason: ReasonRemovalGone}, stopNeither},
		"finished":                      {Reading{Class: ClassFinished}, stopNeither},
		"listed twice":                  {Reading{Class: ClassCantTell, Reason: ReasonDuplicateRows}, stopTwice},
		"listed twice, one row running": {Reading{Class: ClassCantTell, Reason: ReasonDuplicateRows, Sources: live}, stopTwice},
	} {
		if got := stopKindOf(tc.r); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}

// TestTheZeroFactsKeepASessionDown reads a watcher with nothing wired in as
// one that can't tell.
func TestTheZeroFactsKeepASessionDown(t *testing.T) {
	r := stopReading{Reading: Reading{Class: ClassUsageLimit}, Now: limitAt}
	if c := causeOf(r, StopFacts{}, BringBackState{}); !c.Never || c.Reason != WhyStopNoteUnreadable {
		t.Errorf("cause = %+v", c)
	}
	if d, why := decideBringBack(bringBackInput{}); d != DecisionCantTell || why != WhyOverUnreadable {
		t.Errorf("decision = %s %s", d, why)
	}
}

// TestOwnStopsNeedEveryPart takes a stop a bring-back made and confirmed as
// niwa's own, and as anybody's once a single part of the proof is missing.
func TestOwnStopsNeedEveryPart(t *testing.T) {
	note := limitAt.Add(time.Hour)
	reading := stopReading{
		Reading: Reading{Class: ClassUsageLimit, Sources: Sources{State: stateStopped, TurnEnd: sources.TurnEndRateLimit, ErrorAt: limitAt, LimitResets: limitResets}},
		Job:     sources.DaemonJob{Event: sources.DaemonKilled, Claimed: claimedAt, SettledAt: note.Add(time.Second), OpenEnd: sources.DaemonKilled},
		Record:  nobodyAsked,
		Now:     note.Add(time.Minute),
	}
	facts := StopFacts{StopNote: NoteFact{Kind: NoteRetask, WrittenAt: note, ByObserver: true}, Over: OverNo}
	kept := func() BringBackState {
		return BringBackState{StartedAt: note.Add(-time.Minute), ConfirmedStop: &ConfirmedStop{StoppedAt: note.Add(time.Second), NoteAt: note}}
	}
	if c := causeOf(reading, facts, kept()); c.Cause != CauseUsageLimit || c.Never {
		t.Fatalf("a confirmed stop of niwa's own: %+v", c)
	}
	for name, edit := range map[string]func(*stopReading, *StopFacts, *BringBackState){
		"somebody else's note":          func(_ *stopReading, f *StopFacts, _ *BringBackState) { f.StopNote.ByObserver = false },
		"a turn it can't rule out":      func(_ *stopReading, f *StopFacts, _ *BringBackState) { f.StopNote.TurnUnknown = true },
		"no note":                       func(_ *stopReading, f *StopFacts, _ *BringBackState) { f.StopNote = NoteFact{Kind: NoteNone} },
		"no bring-back on record":       func(_ *stopReading, _ *StopFacts, k *BringBackState) { k.StartedAt = time.Time{} },
		"no confirmed stop":             func(_ *stopReading, _ *StopFacts, k *BringBackState) { k.ConfirmedStop = nil },
		"another note's stop":           func(_ *stopReading, _ *StopFacts, k *BringBackState) { k.ConfirmedStop.NoteAt = note.Add(-time.Hour) },
		"no start in the log":           func(r *stopReading, _ *StopFacts, _ *BringBackState) { r.Job.Claimed = time.Time{} },
		"started again since the note":  func(r *stopReading, _ *StopFacts, _ *BringBackState) { r.Job.Claimed = note.Add(time.Second) },
		"settled before the note":       func(r *stopReading, _ *StopFacts, _ *BringBackState) { r.Job.SettledAt = note.Add(-time.Second) },
		"a settle with no time to read": func(r *stopReading, _ *StopFacts, _ *BringBackState) { r.Job.SettledAt = time.Time{} },
	} {
		r, f, k := reading, facts, kept()
		edit(&r, &f, &k)
		if c := causeOf(r, f, k); !c.Never {
			t.Errorf("%s: %+v, want a stop niwa leaves down", name, c)
		}
	}
}

// TestCauseTableNamesEveryConstant lists every Cause constant once, and
// nothing else, in the table the guide prints.
func TestCauseTableNamesEveryConstant(t *testing.T) {
	listed := map[string]bool{}
	for _, r := range causeTable {
		if listed[string(r.cause)] || r.meaning == "" || r.back == "" {
			t.Errorf("cause %q is listed twice or has an empty column", r.cause)
		}
		listed[string(r.cause)] = true
	}
	if want := typedConstants(t, "Cause"); !maps.Equal(listed, want) {
		t.Errorf("the cause table lists %v, the code declares %v", slices.Sorted(maps.Keys(listed)), slices.Sorted(maps.Keys(want)))
	}
}

// otherLineReasons are the reasons only a dialog's, an idle worker's or a
// disarmed host's line carries.
var otherLineReasons = []DecisionReason{
	WhyTurnInDoubt, WhyPromptOwned, WhyPromptOwnerUnreadable, WhyAgeUnknown, WhyNeedsUnreadable, WhyBlockingNeed,
	WhyQuestionOpen, WhyQuestionRecorded, WhySandboxRequest, WhyJobStateUnreadable, WhyOpenCallsUnreadable,
	WhySubagentBesideCall, WhyNoOpenCall, WhyStatusRecordUndecided, WhyTerminalAttached,
	WhyDialogChanged, WhyWaitWordUnknown,
	WhyNobodyThere, WhyOutcomeLost, WhyWakeStale, WhyDisarmed, WhyNoAuthority, WhyAuthorityUnreadable,
	WhyTranscriptUndecided, WhyModeChanged, WhyCaseChanged, WhyLineageUnreadable,
	WhyParentUnknown, WhyParentLive, WhyParentCantTell, WhyParentGoneWaiting, WhyQuestionOwnerUnconfigured,
	WhyNoOpenQuestion, WhyOwnerLive, WhyAncestorLive, WhyAncestorCantTell, WhyOrphaned, WhyStateUnreadable,
}

// TestTheReferenceListsTheWords holds internal/clidoc's copies to the code:
// the same causes in the same order, and every reason of the code's but those
// in otherLineReasons, whether or not a row gives it yet. A new reason fails
// here until it is in one list or the other.
func TestTheReferenceListsTheWords(t *testing.T) {
	var causes, documented []string
	for _, r := range causeTable {
		causes = append(causes, string(r.cause))
	}
	for _, r := range clidoc.StopCauses() {
		documented = append(documented, r.Word)
	}
	if !slices.Equal(causes, documented) {
		t.Errorf("internal/clidoc lists the causes %v, the code %v", documented, causes)
	}

	reasons := map[string]bool{}
	for _, r := range clidoc.StopReasons() {
		if reasons[r.Word] {
			t.Errorf("internal/clidoc lists the reason %q twice", r.Word)
		}
		reasons[r.Word] = true
	}
	want := map[string]bool{}
	for _, r := range decisionReasons {
		if !slices.Contains(otherLineReasons, r.reason) {
			want[string(r.reason)] = true
		}
	}
	if !maps.Equal(reasons, want) {
		t.Errorf("internal/clidoc lists the reasons %v, the code %v", slices.Sorted(maps.Keys(reasons)), slices.Sorted(maps.Keys(want)))
	}
	given := []DecisionReason{WhyReleaseUnknown, WhyStopNoteUnreadable, WhyStopNotRuledOut}
	for _, row := range bringBackRows {
		given = append(given, row.reason)
	}
	for _, why := range given {
		if !reasons[string(why)] {
			t.Errorf("a stop's line can carry %q, which internal/clidoc doesn't list", why)
		}
	}
	// A cause is also the reason of its own line.
	for _, c := range causes {
		if !reasons[c] {
			t.Errorf("internal/clidoc doesn't list the cause %q as a reason", c)
		}
	}
}
