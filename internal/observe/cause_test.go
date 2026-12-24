package observe

import (
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// nobodyAsked is the job state of a session that waits for nobody.
var nobodyAsked = sources.JobRecord{Ask: sources.AskNone, Block: sources.JobBlockNone}

// causeInput is everything causeOf reads.
type causeInput struct {
	r    stopReading
	stop StopFacts
	kept BringBackState
}

// diedInput is a session whose process died, as the second pass that sees it
// finds it: every row of the cause table but the death's own lets it through.
func diedInput() causeInput {
	return causeInput{
		r: stopReading{
			Reading: Reading{Class: ClassProcessDied, Reason: ReasonSettledCrashed, Sources: Sources{State: "failed", TurnEnd: sources.TurnEndNotClean}},
			Job:     sources.DaemonJob{Event: sources.DaemonCrashed, Claimed: claimedAt},
			Record:  sources.JobRecord{Ask: sources.AskNone, Block: sources.JobBlockNone, Queued: sources.Queued{Known: true, Count: 1}},
			Now:     limitAt,
		},
		stop: StopFacts{StopNote: NoteFact{Kind: NoteNone}, Over: OverNo, WakeRecord: WakeFact{Known: true}},
		kept: BringBackState{Cause: CauseProcessDied, FirstSeen: limitAt.Add(-2 * time.Minute), LastLive: &LastLive{What: LiveWorking}},
	}
}

// onError makes in's last turn an error of the runner's.
func (in *causeInput) onError(end sources.TurnEnd, kind string) {
	src := &in.r.Reading.Sources
	src.TurnEnd, src.ErrorKind, src.ErrorAt = end, kind, limitAt
}

// causeRowsInOrder are the checks causeOf makes, in the order the PRD gives
// them: what makes each apply, and the cause and reason it gives. A due cause
// gives its own word.
var causeRowsInOrder = []struct {
	name   string
	edit   func(in *causeInput)
	cause  Cause
	reason DecisionReason
}{
	{"a niwa stop stands", func(in *causeInput) { in.stop.StopNote.Kind = NoteStanding }, CauseStoppedOnPurpose, WhyStoppedOnPurpose},
	{"a niwa stop may be released", func(in *causeInput) { in.stop.StopNote.Kind = NoteReleaseUnknown }, CauseStoppedOnPurpose, WhyReleaseUnknown},
	{"the stop note is unreadable", func(in *causeInput) { in.stop.StopNote.Kind = NoteUnreadable }, CauseUnknown, WhyStopNoteUnreadable},
	{"listed twice", func(in *causeInput) {
		in.r.Reading.Class, in.r.Reading.Reason = ClassCantTell, ReasonDuplicateRows
	}, CauseUnknown, WhyCauseUnknown},
	{"a retask stopped it", func(in *causeInput) { in.stop.StopNote.Kind = NoteRetask }, CauseRetaskStopped, WhyRetaskStopped},
	{"the runner's own stop", func(in *causeInput) { in.r.Job.OpenEnd = sources.DaemonKilled }, CauseUnknown, WhyStopNotRuledOut},
	{"can't tell", func(in *causeInput) {
		in.r.Reading.Class, in.r.Reading.Reason = ClassCantTell, ReasonNoCleanTurnEnd
	}, CauseUnknown, WhyCauseUnknown},
	{"an answer owed, on an error", func(in *causeInput) {
		in.r.Record.Ask = sources.AskAsked
		in.r.Reading.Class = ClassProcessDied
		in.onError(sources.TurnEndRateLimit, "")
	}, CauseStalledOnPerson, WhyStalledOnPerson},
	{"an answer owed, on no error", func(in *causeInput) {
		in.r.Record.Ask = sources.AskAsked
		in.r.Reading.Class = ClassProcessDied
		in.r.Reading.Sources.TurnEnd = sources.TurnEndNotClean
	}, CauseWaitingOnPerson, WhyWaitingOnPerson},
	{"an answer that can't be told", func(in *causeInput) { in.r.Record.Ask = sources.AskUnreadable }, CauseUnknown, WhyCauseUnknown},
	{"a last turn that can't be read", func(in *causeInput) {
		in.r.Reading.Sources.TurnEnd = sources.TurnEndUnreadable
	}, CauseUnknown, WhyCauseUnknown},
	{"a usage limit", func(in *causeInput) {
		in.onError(sources.TurnEndRateLimit, "")
		in.r.Reading.Sources.LimitResets = limitResets
	}, CauseUsageLimit, WhyUsageLimit},
	{"a usage limit with no reset", func(in *causeInput) {
		in.onError(sources.TurnEndRateLimit, "")
		in.r.Reading.Sources.LimitResets = time.Time{}
	}, CauseResetUnknown, WhyResetUnknown},
	{"a server error", func(in *causeInput) { in.onError(sources.TurnEndRequestError, "server_error") }, CauseRequestFailed, WhyRequestFailed},
	{"a failed sign-in", func(in *causeInput) { in.onError(sources.TurnEndRequestError, "authentication_failed") }, CauseNeedsPerson, WhyNeedsPerson},
	{"a refused request", func(in *causeInput) { in.onError(sources.TurnEndRequestError, "invalid_request") }, CauseNeedsPerson, WhyNeedsPerson},
	{"a failed request of no kind", func(in *causeInput) { in.onError(sources.TurnEndRequestError, "") }, CauseUnknown, WhyCauseUnknown},
	{"an error nobody knows", func(in *causeInput) { in.onError(sources.TurnEndUnknownError, "model_not_found") }, CauseUnknown, WhyCauseUnknown},
	{"a host restart at work", func(in *causeInput) {
		in.r.Reading.Class, in.r.Reading.Reason = ClassProcessDied, ReasonStoppedByReboot
		in.r.Reading.Sources.TurnEnd = sources.TurnEndNotClean
		in.kept.LastLive = &LastLive{What: LiveWorking}
	}, CauseHostRestarted, WhyHostRestarted},
	{"a host restart of nobody knows what", func(in *causeInput) {
		in.r.Reading.Class, in.r.Reading.Reason = ClassProcessDied, ReasonStoppedByReboot
		in.kept.LastLive = nil
	}, CauseUnknown, WhyCauseUnknown},
	{"retired while idle", func(in *causeInput) {
		in.r.Reading.Class, in.r.Reading.Reason = ClassRetired, ReasonRetiredThenDone
	}, CauseIdleRetired, WhyIdleRetired},
	{"died", func(in *causeInput) { in.r.Reading.Class = ClassProcessDied }, CauseProcessDied, WhyProcessDied},
	{"anything else", func(in *causeInput) { in.r.Reading.Class = "a class nobody knows" }, CauseUnknown, WhyCauseUnknown},
}

// TestTheFirstCauseThatAppliesIsTheCause reaches each row of the cause table
// with every row above it letting the session through, alone and then with
// every row below it applying too, which none of may change the answer.
func TestTheFirstCauseThatAppliesIsTheCause(t *testing.T) {
	for i, row := range causeRowsInOrder {
		alone := diedInput()
		row.edit(&alone)
		all := diedInput()
		for j := len(causeRowsInOrder) - 1; j >= i; j-- {
			// The row's own edit comes last, so it wins over a later one of
			// the same field.
			causeRowsInOrder[j].edit(&all)
		}
		for how, in := range map[string]causeInput{"alone": alone, "with every later row": all} {
			c := causeOf(in.r, in.stop, in.kept)
			if c.Cause != row.cause || c.Reason != row.reason {
				t.Errorf("%s %s: %s %s, want %s %s", row.name, how, c.Cause, c.Reason, row.cause, row.reason)
			}
		}
	}
}

// TestEveryCauseButTwoIsReached holds the rows above to the table the guide
// prints: handover and context-full are the only causes nothing can give yet.
func TestEveryCauseButTwoIsReached(t *testing.T) {
	reached := map[Cause]bool{CauseHandover: true, CauseContextFull: true}
	for _, row := range causeRowsInOrder {
		if row.cause == CauseHandover || row.cause == CauseContextFull {
			t.Errorf("%s gives %s, which nothing can tell yet", row.name, row.cause)
		}
		reached[row.cause] = true
	}
	for _, row := range causeTable {
		if !reached[row.cause] {
			t.Errorf("no row gives %s", row.cause)
		}
	}
}

// TestTheWakeWordsAreTheWakePasses holds the words the observer reads in a
// wake record to the ones the wake pass writes. This package can't import the
// record's, so its state words are read from the source.
func TestTheWakeWordsAreTheWakePasses(t *testing.T) {
	holds, refusals := map[string]bool{}, map[string]bool{}
	for _, r := range clidoc.WakeHoldReasons() {
		holds[r.Word] = true
		if wakeHolds[r.Word] == 0 {
			t.Errorf("wakeHolds has no %s, so a wake held for it would never let the session go", r.Word)
		}
	}
	for _, r := range clidoc.Reasons() {
		refusals[r.Word] = true
	}
	for word := range wakeHolds {
		if !holds[word] && !refusals[word] {
			t.Errorf("wakeHolds has %s, which no wake record carries", word)
		}
	}
	src, err := os.ReadFile("../wake/record.go")
	if err != nil {
		t.Fatal(err)
	}
	for name, word := range map[string]string{"StateClaimed": wakeClaimed, "StateHeld": wakeHeld} {
		if !regexp.MustCompile(`\b` + name + `\s+= "` + word + `"`).Match(src) {
			t.Errorf("the wake record's %s isn't %q", name, word)
		}
	}
}

// TestWhenAnAnswerIsOwed reads the job state with what the session was last
// doing. A stated need alone says nothing by itself, since the runner writes
// one for a session its usage limit stopped.
func TestWhenAnAnswerIsOwed(t *testing.T) {
	none, needs := nobodyAsked, sources.JobRecord{Ask: sources.AskNone, Block: sources.JobBlockNeeds}
	live := func(what, before LiveWord) *LastLive { return &LastLive{What: what, Before: before} }
	for name, tc := range map[string]struct {
		job  sources.JobRecord
		last *LastLive
		want answerOwed
	}{
		"nothing asked, never seen":        {none, nil, answerNotOwed},
		"nothing asked, last at work":      {none, live(LiveWorking, ""), answerNotOwed},
		"only the word blocked":            {sources.JobRecord{Ask: sources.AskNone, Block: sources.JobBlockStateBlocked}, nil, answerNotOwed},
		"an open question":                 {sources.JobRecord{Ask: sources.AskAsked, Block: sources.JobBlockNone}, live(LiveWorking, ""), answerIsOwed},
		"a question, the block unreadable": {sources.JobRecord{Ask: sources.AskAsked, Block: sources.JobBlockUnreadable}, nil, answerIsOwed},
		"a block record":                   {sources.JobRecord{Ask: sources.AskNone, Block: sources.JobBlockRecord}, live(LiveWorking, ""), answerIsOwed},
		"last on a dialog":                 {none, live(LiveDialog, ""), answerIsOwed},
		"last asked":                       {none, live(LiveAsked, ""), answerIsOwed},
		"on a dialog before it stalled":    {none, live(LiveStalled, LiveDialog), answerIsOwed},
		"asked before it stalled":          {none, live(LiveStalled, LiveAsked), answerIsOwed},
		"at work before it stalled":        {none, live(LiveStalled, LiveWorking), answerNotOwed},
		"a need, at work before":           {needs, live(LiveStalled, LiveWorking), answerNotOwed},
		"a need, idle before":              {needs, live(LiveIdle, ""), answerNotOwed},
		"a need, never seen":               {needs, nil, answerUnknown},
		"a need, stalled when first seen":  {needs, live(LiveStalled, ""), answerUnknown},
		"a need, nobody could tell before": {needs, live(LiveCantTell, ""), answerUnknown},
		"nobody read the job state":        {sources.JobRecord{}, live(LiveWorking, ""), answerUnknown},
		"no job state":                     {sources.JobRecord{Ask: sources.AskNoEntry, Block: sources.JobBlockNoEntry}, live(LiveWorking, ""), answerUnknown},
		"the question can't be read":       {sources.JobRecord{Ask: sources.AskUnreadable, Block: sources.JobBlockNone}, live(LiveWorking, ""), answerUnknown},
		"the block can't be read":          {sources.JobRecord{Ask: sources.AskNone, Block: sources.JobBlockUnreadable}, live(LiveWorking, ""), answerUnknown},
	} {
		if got := owedAnswer(tc.job, tc.last); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}

// TestWhatClearsTheCounts puts the attempt counts back only for a turn that
// ended normally, and ends a run of undelivered bring-backs for that or for
// work, keeping when the last of them ended.
func TestWhatClearsTheCounts(t *testing.T) {
	last := limitAt.Add(-10 * time.Minute)
	for name, tc := range map[string]struct {
		class         Class
		end           sources.TurnEnd
		attempts, run bool
	}{
		"a turn that ended normally": {ClassTurnEndedIdle, sources.TurnEndClean, false, false},
		"one that asked":             {ClassTurnEndedAsked, sources.TurnEndClean, false, false},
		"at work":                    {ClassWorking, sources.TurnEndUnread, true, false},
		"on a dialog":                {ClassPermissionPrompt, sources.TurnEndNotClean, true, true},
		"a turn nobody could read":   {ClassTurnEndedIdle, sources.TurnEndUnreadable, true, true},
		"a turn that didn't end":     {ClassTurnEndedIdle, sources.TurnEndNotClean, true, true},
		"an error nobody knows":      {ClassTurnEndedIdle, sources.TurnEndUnknownError, true, true},
		"can't tell":                 {ClassCantTell, sources.TurnEndClean, true, true},
	} {
		b := BringBackState{Attempts: map[Cause]int{CauseUsageLimit: 2}, Undelivered: []time.Time{last.Add(-time.Hour), last}}
		b.sawLive(stopReading{Reading: Reading{Class: tc.class}, TurnEnd: tc.end, Record: nobodyAsked, Now: limitAt}, false)
		if got := b.Attempts[CauseUsageLimit] == 2; got != tc.attempts {
			t.Errorf("%s: attempts kept %v, want %v", name, got, tc.attempts)
		}
		if got := len(b.Undelivered) == 2; got != tc.run {
			t.Errorf("%s: undelivered kept %v, want %v", name, got, tc.run)
		}
		if got := b.lastUndelivered(); !got.Equal(last) {
			t.Errorf("%s: last undelivered %v, want %v", name, got, last)
		}
	}
}

// TestAStallChangesNoCount leaves every count as it was for a session seen
// standing on its error.
func TestAStallChangesNoCount(t *testing.T) {
	b := BringBackState{Cause: CauseUsageLimit, FirstSeen: limitAt, Attempts: map[Cause]int{CauseUsageLimit: 2}, Undelivered: []time.Time{limitAt}}
	b.sawLive(stopReading{Reading: Reading{Class: ClassUsageLimit}, TurnEnd: sources.TurnEndRateLimit, Now: limitAt}, true)
	if b.Attempts[CauseUsageLimit] != 2 || len(b.Undelivered) != 1 || b.Cause != CauseUsageLimit || !b.FirstSeen.Equal(limitAt) {
		t.Fatalf("kept = %+v", b)
	}
}
