package watch

import (
	"reflect"
	"testing"
)

const needStateIdentity = "9a8b7c6d-0000-4000-8000-000000000001/d1"

// needStateRecord is a review record with every need field set as the pass
// writes it.
func needStateRecord() StagedRecord {
	return StagedRecord{
		Handle: "watch_acme_widget_7", Owner: "acme", Repo: "widget", Number: 7,
		SessionID: needTestSession, KotoSession: ReviewAnchor(needTestSession),
		Needs: []ReviewNeedRecord{{Lane: LaneReview, Digest: needTestDigest, DraftedCommit: needTestCommit,
			Identity: needStateIdentity, State: KotoNeedOpen}},
		WaitNames:    []string{needStateIdentity},
		WaitID:       "w-3f9a1c2b",
		PendingRaise: &PendingRaise{Digest: needTestDigest2},
		LastAttempt:  &NeedAttempt{At: "2026-12-20T10:00:00Z", Outcome: NeedOutcomeWaitFailed},
		NeedNote:     &NeedNote{Cause: NoteCauseReplace, WaitID: "w-3f9a1c2b", Need: needStateIdentity, At: "2026-12-20T10:00:00Z"},
	}
}

func TestValidateReviewNeedFields(t *testing.T) {
	if err := ValidateReviewNeedFields(StagedRecord{Handle: "h"}); err != nil {
		t.Fatalf("a record with no need fields: %v", err)
	}
	if err := ValidateReviewNeedFields(needStateRecord()); err != nil {
		t.Fatalf("a record as the pass writes it: %v", err)
	}
	for name, mutate := range map[string]func(*StagedRecord){
		"no session id":            func(r *StagedRecord) { r.SessionID = "" },
		"session id not a UUID":    func(r *StagedRecord) { r.SessionID = "sess-1"; r.KotoSession = ReviewAnchor("sess-1") },
		"another anchor":           func(r *StagedRecord) { r.KotoSession = ReviewAnchor("0f0e0d0c-0b0a-4908-8706-050403020101") },
		"anchor with a suffix":     func(r *StagedRecord) { r.KotoSession += "x" },
		"needs with no anchor":     func(r *StagedRecord) { r.KotoSession = "" },
		"bad identity":             func(r *StagedRecord) { r.Needs[0].Identity = "--x" },
		"a need twice":             func(r *StagedRecord) { r.Needs = append(r.Needs, r.Needs[0]) },
		"unknown state":            func(r *StagedRecord) { r.Needs[0].State = "paused" },
		"unknown lane":             func(r *StagedRecord) { r.Needs[0].Lane = "other" },
		"review need no digest":    func(r *StagedRecord) { r.Needs[0].Digest = "" },
		"review need bad commit":   func(r *StagedRecord) { r.Needs[0].DraftedCommit = "HEAD" },
		"prompt need with digest":  func(r *StagedRecord) { r.Needs[0].Lane = LanePrompt },
		"bad wait name":            func(r *StagedRecord) { r.WaitNames = []string{"a b"} },
		"bad wait id":              func(r *StagedRecord) { r.WaitID = "../w" },
		"names with no wait":       func(r *StagedRecord) { r.WaitID = "" },
		"pending raise bad digest": func(r *StagedRecord) { r.PendingRaise.Digest = "draft text" },
		"unknown outcome":          func(r *StagedRecord) { r.LastAttempt.Outcome = "fine" },
		"attempt time not UTC":     func(r *StagedRecord) { r.LastAttempt.At = "2026-12-20T10:00:00+01:00" },
		"unknown note cause":       func(r *StagedRecord) { r.NeedNote.Cause = "other" },
		"note with no need":        func(r *StagedRecord) { r.NeedNote.Need = "" },
		"only a note, no session":  func(r *StagedRecord) { *r = StagedRecord{NeedNote: r.NeedNote} },
	} {
		rec := CloneReviewNeedFields(needStateRecord())
		mutate(&rec)
		if err := ValidateReviewNeedFields(rec); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A clone shares nothing the caller can change through it.
func TestCloneReviewNeedFields(t *testing.T) {
	orig := needStateRecord()
	c := CloneReviewNeedFields(orig)
	if !reflect.DeepEqual(c, orig) {
		t.Fatalf("clone = %+v", c)
	}
	c.Needs[0].State = KotoNeedSettled
	c.WaitNames[0] = "x/y"
	c.PendingRaise.Digest = "a"
	c.LastAttempt.Outcome = "b"
	c.NeedNote.Cause = "c"
	if !reflect.DeepEqual(orig, needStateRecord()) {
		t.Fatalf("changing the clone changed the original: %+v", orig)
	}
}

// The need fields survive a save and a load.
func TestReviewNeedFieldsRoundTrip(t *testing.T) {
	ws := t.TempDir()
	rec := needStateRecord()
	if err := SaveStagedRecord(ws, rec); err != nil {
		t.Fatal(err)
	}
	got, err := LoadStagedRecord(ws, rec.Handle)
	if err != nil || !reflect.DeepEqual(got, rec) {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
}
