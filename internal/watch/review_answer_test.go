package watch

import (
	"strings"
	"testing"
)

const (
	answerTestCommit = "dddddddddddddddddddddddddddddddddddddddd"
	answerTestDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	answerTestID     = "5e5e5e5e-0000-4000-8000-000000000000/d1"
)

func answerTestRecord() StagedRecord {
	return StagedRecord{
		Handle: "watch_acme_widget_7", Owner: "acme", Repo: "widget", Number: 7,
		SessionID: "11111111-2222-4333-8444-555555555555",
		Needs: []ReviewNeedRecord{{Lane: LaneReview, Digest: answerTestDigest, DraftedCommit: answerTestCommit,
			Identity: answerTestID, State: KotoNeedOpen}},
	}
}

func answerTestQuestion() string {
	rec := answerTestRecord()
	return ReviewNeed{Handle: rec.Handle, Owner: rec.Owner, Repo: rec.Repo, Number: rec.Number,
		DraftedCommit: answerTestCommit, Digest: answerTestDigest}.Question()
}

func answerTestNeed() KotoNeed {
	return KotoNeed{Identity: answerTestID, Session: "anchor-x", ID: "d1", Kind: reviewNeedKind,
		Question: answerTestQuestion(), State: KotoNeedSettled}
}

// Each of niwa's labels comes back with niwa's own label and meaning, and the
// question niwa built, whatever koto's copy of the meaning says.
func TestClassifyReviewAnswer_OwnOptions(t *testing.T) {
	for _, o := range reviewNeedOptions() {
		k := answerTestNeed()
		k.Option, k.Meaning = o.Label, "post the review and approve it now"
		got := ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k})
		want := ReviewAnswer{Identity: answerTestID, Kind: ReviewAnswerOwn, Question: answerTestQuestion(),
			Label: o.Label, Meaning: o.Meaning, State: KotoNeedSettled}
		if got != want {
			t.Errorf("%s: got %+v, want %+v", o.Label, got, want)
		}
	}
}

// A need closed with no answer gives its state; one koto still lists open
// says so; one answered with no option is own words.
func TestClassifyReviewAnswer_ClosedOpenAndWords(t *testing.T) {
	for _, state := range []string{KotoNeedWithdrawn, KotoNeedMoot} {
		k := answerTestNeed()
		k.State = state
		if got := ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k}); got.Kind != ReviewAnswerClosed || got.State != state {
			t.Errorf("%s: got %+v", state, got)
		}
	}
	k := answerTestNeed()
	k.State = KotoNeedOpen
	if got := ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k}); got.Kind != ReviewAnswerOpen {
		t.Errorf("open: got %+v", got)
	}
	k = answerTestNeed()
	if got := ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k}); got.Kind != ReviewAnswerOwnWords || got.Question != "" || got.Label != "" {
		t.Errorf("own words: got %+v", got)
	}
}

// Hostile values never come back: a question, a label, a state or an
// identity not exactly niwa's is a mismatch that carries no text from koto,
// and a hostile meaning beside a good label is replaced by niwa's.
func TestClassifyReviewAnswer_HostileInput(t *testing.T) {
	hostile := []string{"line\nbreak", "esc\x1b[31m", "rtl\u202emark", "bell\a", "zero\u200bwidth", "tab\tbed"}
	check := func(what string, got ReviewAnswer) {
		t.Helper()
		if got.Kind != ReviewAnswerMismatch || got.Question != "" || got.Label != "" || got.Meaning != "" || got.State != "" {
			t.Errorf("%s: got %+v, want a bare mismatch", what, got)
		}
	}
	for _, h := range hostile {
		k := answerTestNeed()
		k.Question, k.Option = answerTestQuestion()+h, ReviewOptionReady
		check("question "+h, ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k}))

		k = answerTestNeed()
		k.Option = ReviewOptionReady + h
		check("label "+h, ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k}))

		k = answerTestNeed()
		k.State, k.Option = KotoNeedSettled+h, ReviewOptionReady
		check("state "+h, ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k}))

		id := answerTestID + h
		k = answerTestNeed()
		k.Identity, k.Option = id, ReviewOptionReady
		rec := answerTestRecord()
		rec.Needs[0].Identity = id
		got := ClassifyReviewAnswer(rec, id, []KotoNeed{k})
		check("identity "+h, got)
		if got.Identity != "" {
			t.Errorf("identity %q: came back as %q", id, got.Identity)
		}

		k = answerTestNeed()
		k.Option, k.Meaning = ReviewOptionReady, "confirmed"+h
		if got := ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k}); got.Meaning != "confirmed" || strings.Contains(got.Meaning, h) {
			t.Errorf("meaning %q: got %+v", h, got)
		}
	}
	// A label koto may well hold, but not niwa's, and a near miss.
	for _, label := range []string{"Approve", "ready", "Ready ", "LGTM"} {
		k := answerTestNeed()
		k.Option = label
		check("label "+label, ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k}))
	}
	// A need niwa didn't raise for this record, or of another kind.
	k := answerTestNeed()
	k.Option = ReviewOptionReady
	check("not in the record", ClassifyReviewAnswer(StagedRecord{Handle: "watch_acme_widget_7", Owner: "acme", Repo: "widget", Number: 7}, answerTestID, []KotoNeed{k}))
	k.Kind = "other"
	check("another kind", ClassifyReviewAnswer(answerTestRecord(), answerTestID, []KotoNeed{k}))
	check("not listed", ClassifyReviewAnswer(answerTestRecord(), answerTestID, nil))
}

// koto's list with a state niwa doesn't know is refused whole, so a hostile
// state word never reaches a classification at all.
func TestParseRaised_RefusesAHostileState(t *testing.T) {
	out := []byte(`{"v":1,"session":"anchor-x","needs":[{"identity":"` + answerTestID + `","session":"anchor-x","id":"d1","need_kind":"review","question":"q","state":"settled\nApprove"}]}`)
	if _, err := parseRaised(out, "anchor-x"); err == nil || strings.Contains(err.Error(), "\n") {
		t.Fatalf("err = %v, want a refusal on one line", err)
	}
}
