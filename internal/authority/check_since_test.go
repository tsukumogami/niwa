package authority

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	old "github.com/tsukumogami/niwa/internal/authority/testdata/v0560"
)

// dispatchedAt is the dispatch time the since-when tests' launch record
// carries: before every change they make.
var dispatchedAt = time.Date(2026, 12, 15, 17, 0, 0, 0, time.UTC)

func sinceText0(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// sinceOf is the since-when the check answer gives authority a, failing the
// test when the grant doesn't hold it.
func sinceOf(t *testing.T, d CheckDoc, a Authority) (string, bool) {
	t.Helper()
	for _, g := range d.Grant {
		if g.Authority == string(a) {
			return g.Since, g.SinceAtOrBefore
		}
	}
	t.Fatalf("the answer doesn't hold %s: %+v", a, d.Grant)
	return "", false
}

func mustApply(t *testing.T, rec *Record, req ChangeRequest, at time.Time) {
	t.Helper()
	if _, err := Apply(rec, req, at, personAtTerminal); err != nil {
		t.Fatal(err)
	}
}

func boundAt(rec Record) CheckDoc {
	return CheckBound(BindingMapping, rec, nil, LaunchPermission{DispatchedAt: dispatchedAt}, []string{"merge-pr", "close-issue"})
}

func TestCheckSinceNobodyChanged(t *testing.T) {
	d := boundAt(checkTestRecord())
	for _, a := range []Authority{MergePR, CloseIssue} {
		if since, before := sinceOf(t, d, a); since != sinceText0(dispatchedAt) || before {
			t.Errorf("%s since %q (at or before %v), want the dispatch time", a, since, before)
		}
	}
	if d.LevelSince != sinceText0(dispatchedAt) || d.LevelSinceAtOrBefore {
		t.Errorf("level since %q, want the dispatch time", d.LevelSince)
	}
	// The plain answer is the one before since-when existed.
	if strings.Contains(d.Text(), "since") {
		t.Errorf("an unchanged session's plain answer says since when:\n%s", d.Text())
	}
	// With no launch record there is nothing to date the dispatch.
	d = CheckBound(BindingMapping, checkTestRecord(), nil, LaunchPermission{}, nil)
	b, err := d.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "since") {
		t.Errorf("an answer with no dispatch time carries a since member:\n%s", b)
	}
}

func TestCheckSinceAdditionAndLevelMove(t *testing.T) {
	rec := checkTestRecord()
	rec.Grant = rec.Grant[:1] // merge-pr through the role
	t1, t2 := changeAt, changeAt.Add(time.Hour)
	mustApply(t, &rec, ChangeRequest{Add: []Authority{CloseIssue}}, t1)
	strict := Strict
	mustApply(t, &rec, ChangeRequest{Level: &strict}, t2)

	d := boundAt(rec)
	if since, _ := sinceOf(t, d, MergePR); since != sinceText0(dispatchedAt) {
		t.Errorf("merge-pr since %q, want the dispatch time", since)
	}
	if since, _ := sinceOf(t, d, CloseIssue); since != sinceText0(t1) {
		t.Errorf("close-issue since %q, want the addition's time %s", since, sinceText0(t1))
	}
	if d.LevelSince != sinceText0(t2) {
		t.Errorf("level since %q, want the move's time %s", d.LevelSince, sinceText0(t2))
	}
	text := d.Text()
	for _, line := range []string{
		"level: strict from change, since " + sinceText0(t2),
		"point close-issue: decider person, author exclusion on (change); held since " + sinceText0(t1),
		"point merge-pr: decider person, author exclusion on (change); held since " + sinceText0(dispatchedAt),
	} {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("plain answer lacks %q:\n%s", line, text)
		}
	}
}

func TestCheckSinceRemovedAndAddedBack(t *testing.T) {
	rec := checkTestRecord()
	t1, t2, t3 := changeAt, changeAt.Add(time.Minute), changeAt.Add(2*time.Minute)
	mustApply(t, &rec, ChangeRequest{Remove: []Authority{CloseIssue}}, t1)
	mustApply(t, &rec, ChangeRequest{Add: []Authority{CloseIssue}}, t2)
	// merge-pr comes through the role, which the projection drops once
	// anything is withheld, so the live held set says what is held.
	mustApply(t, &rec, ChangeRequest{Remove: []Authority{MergePR}, Held: []Authority{MergePR, CloseIssue}}, t3)
	d := boundAt(rec)
	if since, _ := sinceOf(t, d, CloseIssue); since != sinceText0(t2) {
		t.Errorf("close-issue since %q, want the re-add's time %s", since, sinceText0(t2))
	}
	for _, g := range d.Grant {
		if g.Authority == string(MergePR) {
			t.Errorf("a removed authority is in the grant: %+v", g)
		}
	}
	if d.LevelSince != sinceText0(dispatchedAt) {
		t.Errorf("level since %q, want the dispatch time: no change moved it", d.LevelSince)
	}
}

// Once entries are dropped, an authority no kept entry added reads as held
// since the oldest kept entry or earlier, and the document says so.
func TestCheckSinceTrimmedHistory(t *testing.T) {
	rec := checkTestRecord()
	rec.Grant = rec.Grant[:1]
	at := changeAt
	// The first change adds close-issue; MaxHistory level moves after it
	// push that entry out.
	mustApply(t, &rec, ChangeRequest{Add: []Authority{CloseIssue}}, at)
	levels := []Level{Strict, Supervised}
	for i := 0; i < MaxHistory; i++ {
		at = at.Add(time.Minute)
		l := levels[i%2]
		mustApply(t, &rec, ChangeRequest{Level: &l}, at)
	}
	if rec.Change.Dropped != 1 {
		t.Fatalf("dropped %d, want 1", rec.Change.Dropped)
	}
	oldest := rec.Change.History[0].At
	d := boundAt(rec)
	for _, a := range []Authority{MergePR, CloseIssue} {
		since, before := sinceOf(t, d, a)
		if since != sinceText0(oldest) || !before {
			t.Errorf("%s since %q (at or before %v), want %s at or before", a, since, before, sinceText0(oldest))
		}
	}
	if d.LevelSince != sinceText0(at) || d.LevelSinceAtOrBefore {
		t.Errorf("level since %q (at or before %v), want the last move %s exactly", d.LevelSince, d.LevelSinceAtOrBefore, sinceText0(at))
	}
	b, err := d.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Grant []map[string]json.RawMessage `json:"grant"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	for _, g := range doc.Grant {
		if string(g["since_at_or_before"]) != "true" {
			t.Errorf("a grant entry lacks since_at_or_before: %s", b)
		}
	}
	if !strings.Contains(d.Text(), "held since "+sinceText0(oldest)+" or earlier") {
		t.Errorf("plain answer doesn't say or earlier:\n%s", d.Text())
	}
}

// The widest record step 6 pins, and a record restored byte for byte, give
// a since-when for every held authority, and the frozen v0.56.0 reader still
// reads both.
func TestCheckSinceReadsTheWidestAndARestoredRecord(t *testing.T) {
	rec := widestRecord(t, widestActors["a session"])
	b := marshalRecord(t, rec)
	// A restore copies the root copy's bytes unchanged, so the restored
	// record is these bytes read back.
	restored, err := ParseRecord(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ParseRecord(b); err != nil {
		t.Fatalf("the frozen reader can't read the widest record: %v", err)
	}
	for name, r := range map[string]Record{"widest": rec, "restored": restored} {
		d := boundAt(r)
		if len(d.Grant) == 0 {
			t.Fatalf("%s: holds nothing", name)
		}
		for _, g := range d.Grant {
			if g.Since == "" {
				t.Errorf("%s: %s has no since-when", name, g.Authority)
			}
		}
		if d.LevelSince == "" {
			t.Errorf("%s: the level has no since-when", name)
		}
	}
}

func TestCheckSetOperations(t *testing.T) {
	d := boundAt(checkTestRecord())
	d.SetOperations(0, []CheckOperation{
		{Operation: "pr-merge", Refused: true, Source: "[gate.operations] pr-merge", Reason: "pr-merge is mapped to deny"},
	})
	d.SetOperations(1, []CheckOperation{
		{Operation: "pr-close"},
		{Operation: "issue-close", Refused: true, Source: "[gate.operations] issue-close", Reason: "issue-close is mapped to deny"},
	})
	merge, closeIssue := d.Points[0], d.Points[1]
	if want := (CheckPoint{Point: "merge-pr", Decider: "person", AuthorExclusion: "on", Source: "pr-merge is mapped to deny", Refused: true}); merge != want {
		t.Errorf("fully denied point = %+v, want %+v", merge, want)
	}
	if want := (CheckPoint{Point: "close-issue", Decider: "session", AuthorExclusion: "off", Source: "workspace"}); closeIssue != want {
		t.Errorf("partly denied point = %+v, want %+v", closeIssue, want)
	}
	ops, _ := d.Operations(1)
	if ops[0].Decider != "session" || ops[1].Decider != "" || !ops[1].Refused {
		t.Errorf("operations = %+v", ops)
	}
	text := d.Text()
	for _, line := range []string{
		"point merge-pr: refused, decider person, author exclusion on (pr-merge is mapped to deny)",
		"point close-issue: decider session, author exclusion off (workspace); refused issue-close (issue-close is mapped to deny)",
	} {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("plain answer lacks %q:\n%s", line, text)
		}
	}
	// No operations at all is not a refusal.
	d.SetOperations(1, nil)
	if d.Points[1].Refused {
		t.Error("a point with no operations reads as refused")
	}
}
