package authority

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

var changeAt = time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)

var personAtTerminal = Actor{Kind: ActorPerson, Via: ViaTerminal}

// personNoTerminal is a person whose program changed a grant without a
// terminal, below a process niwa couldn't read.
var personNoTerminal = Actor{Kind: ActorPerson, Via: ViaNoTerminal, Evidence: "no controlling terminal, no agent detected; asked by cron; process 5's environment couldn't be read"}

// grantedMergePR is a parentless dispatch's record holding merge-pr from
// --grant and no role.
func grantedMergePR() Record {
	r := goldenRecord()
	r.Level, r.LevelSource = Autonomous, LayerWorkspace
	r.Roles = []string{}
	r.Grant = []GrantEntry{{Authority: MergePR, Sources: []Source{SourceDispatch}}}
	return r
}

func TestRecordWithoutChangeHasNoChangeMember(t *testing.T) {
	b, err := goldenRecord().MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(`"change"`)) {
		t.Errorf("an unchanged record carries a change member:\n%s", b)
	}
}

func TestApply_AddsAnAuthority(t *testing.T) {
	rec := grantedMergePR()
	before := grantedMergePR()
	entry, err := Apply(&rec, ChangeRequest{Add: []Authority{CloseIssue}}, changeAt.Add(500*time.Millisecond), personAtTerminal)
	if err != nil {
		t.Fatal(err)
	}
	want := []GrantEntry{
		{Authority: MergePR, Sources: []Source{SourceDispatch}},
		{Authority: CloseIssue, Sources: []Source{SourceDispatch}},
	}
	if !reflect.DeepEqual(rec.Grant, want) {
		t.Errorf("grant = %+v, want %+v", rec.Grant, want)
	}
	if !entry.At.Equal(changeAt) || entry.By.Kind != ActorPerson || entry.By.Via != ViaTerminal {
		t.Errorf("entry = %+v", entry)
	}
	if !reflect.DeepEqual(entry.Added, []Authority{CloseIssue}) || len(entry.Removed) != 0 {
		t.Errorf("entry lists added %v removed %v", entry.Added, entry.Removed)
	}
	c := rec.Change
	if c == nil || len(c.History) != 1 || c.Dropped != 0 || c.Noticed != 0 {
		t.Fatalf("change = %+v", c)
	}
	if !reflect.DeepEqual(*c.Dispatched, *snapshotOf(before)) {
		t.Errorf("dispatched = %+v, want the record before the change", c.Dispatched)
	}
	if len(rec.Roles) != 0 || len(c.Roles) != 0 || len(c.Withheld) != 0 {
		t.Errorf("roles %v, change roles %v, withheld %v", rec.Roles, c.Roles, c.Withheld)
	}

	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	wantEntry := `{"at":"2026-12-15T18:00:00Z","by":{"kind":"person"},"via":"terminal","added":["close-issue"],"removed":[]}`
	var compact bytes.Buffer
	if err := json.Compact(&compact, b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(compact.String(), `"history":[`+wantEntry+`],"dropped":0,"noticed":0}}`) {
		t.Errorf("the record doesn't end with the change member holding the entry:\n%s", b)
	}
	got, err := ParseRecord(b)
	if err != nil {
		t.Fatalf("the changed record doesn't parse: %v", err)
	}
	again, err := got.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, b) {
		t.Errorf("a changed record doesn't round-trip:\n%s\nwant\n%s", again, b)
	}
}

func TestApply_AddingAHeldAuthorityChangesNothing(t *testing.T) {
	for name, add := range map[string]Authority{
		"held from --grant": MergePR,
	} {
		t.Run(name, func(t *testing.T) {
			rec := grantedMergePR()
			if _, err := Apply(&rec, ChangeRequest{Add: []Authority{add}}, changeAt, personAtTerminal); !errors.Is(err, ErrNoChange) {
				t.Fatalf("err = %v, want ErrNoChange", err)
			}
			if !reflect.DeepEqual(rec, grantedMergePR()) {
				t.Errorf("the record changed: %+v", rec)
			}
		})
	}
	// Held through a role counts as held: the recorded view.
	rec := goldenRecord()
	if _, err := Apply(&rec, ChangeRequest{Add: []Authority{MergePR}}, changeAt, personAtTerminal); !errors.Is(err, ErrNoChange) {
		t.Fatalf("err = %v, want ErrNoChange", err)
	}
	if !reflect.DeepEqual(rec, goldenRecord()) {
		t.Errorf("the record changed: %+v", rec)
	}
}

func TestApply_ListsOnlyWhatChanged(t *testing.T) {
	rec := grantedMergePR()
	entry, err := Apply(&rec, ChangeRequest{Add: []Authority{CutRelease, MergePR, CloseIssue}}, changeAt, personAtTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(entry.Added, []Authority{CloseIssue, CutRelease}) {
		t.Errorf("added = %v, want close-issue, cut-release in R3 order", entry.Added)
	}
}

func TestApply_MergesADispatchSourceIntoARoleEntry(t *testing.T) {
	rec := goldenRecord()
	rec.Grant = []GrantEntry{{Authority: MergePR, Sources: []Source{"role:coordinator"}}}
	rec.Change = &Change{Roles: []string{"coordinator"}, Withheld: []Authority{MergePR}, History: []HistoryEntry{}}
	rec.Change.Dispatched = snapshotOf(goldenRecord())
	if _, err := Apply(&rec, ChangeRequest{Add: []Authority{MergePR}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	want := []GrantEntry{{Authority: MergePR, Sources: []Source{SourceDispatch, "role:coordinator"}}}
	if !reflect.DeepEqual(rec.Grant, want) {
		t.Errorf("grant = %+v, want %+v", rec.Grant, want)
	}
	if len(rec.Change.Withheld) != 0 {
		t.Errorf("withheld = %v, want re-adding to take it out", rec.Change.Withheld)
	}
}

func TestApply_RefusesABadRequest(t *testing.T) {
	rec := grantedMergePR()
	for _, req := range []ChangeRequest{
		{Add: []Authority{"open-gate"}},
		{Remove: []Authority{"open-gate"}},
		{Add: []Authority{CloseIssue}, Remove: []Authority{CloseIssue}},
		{Add: []Authority{CloseIssue}, Reason: "two\nlines"},
	} {
		if _, err := Apply(&rec, req, changeAt, personAtTerminal); err == nil || errors.Is(err, ErrNoChange) {
			t.Errorf("Apply(%+v) = %v, want a refusal", req, err)
		}
	}
	unreadable := grantedMergePR()
	unreadable.ChangeUnreadable = true
	if _, err := Apply(&unreadable, ChangeRequest{Add: []Authority{CloseIssue}}, changeAt, personAtTerminal); !errors.Is(err, ErrChangeUnreadable) {
		t.Errorf("err = %v, want ErrChangeUnreadable", err)
	}
}

func TestApply_KeepsTheLast32Entries(t *testing.T) {
	rec := grantedMergePR()
	if _, err := Apply(&rec, ChangeRequest{Add: []Authority{CloseIssue}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < MaxHistory; i++ {
		rec.Change.History = append(rec.Change.History, rec.Change.History[0])
	}
	rec.Grant = rec.Grant[:1] // close-issue not held again
	if _, err := Apply(&rec, ChangeRequest{Add: []Authority{CloseIssue}}, changeAt.Add(time.Hour), personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if len(rec.Change.History) != MaxHistory || rec.Change.Dropped != 1 {
		t.Fatalf("history %d entries, dropped %d; want %d and 1", len(rec.Change.History), rec.Change.Dropped, MaxHistory)
	}
	if !rec.Change.History[MaxHistory-1].At.Equal(changeAt.Add(time.Hour)) {
		t.Errorf("the newest entry isn't last")
	}
	if NoticeTotal(rec) != MaxHistory+1 || Pending(rec) != MaxHistory+1 {
		t.Errorf("total %d pending %d, want %d each", NoticeTotal(rec), Pending(rec), MaxHistory+1)
	}
}

func TestParseRecord_KeepsUnknownChangeMembersAndUnreadableEntries(t *testing.T) {
	rec := grantedMergePR()
	if _, err := Apply(&rec, ChangeRequest{Add: []Authority{CloseIssue}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	// A later niwa's member inside change, and an entry this build can't
	// read (an unknown by.kind) before the readable one.
	s := strings.Replace(string(b), `"noticed": 0`, `"noticed": 0, "x_inner": {"keep": [1, 2]}`, 1)
	s = strings.Replace(s, `"history": [`, `"history": [{"at": "2026-12-15T17:00:00Z", "by": {"kind": "robot"}, "x": 1},`, 1)
	got, err := ParseRecord([]byte(s))
	if err != nil {
		t.Fatalf("ParseRecord: %v", err)
	}
	if got.ChangeUnreadable || got.Change == nil || len(got.Change.History) != 2 {
		t.Fatalf("change = %+v, unreadable %v", got.Change, got.ChangeUnreadable)
	}
	if !got.Change.History[0].Unreadable || got.Change.History[1].Unreadable {
		t.Errorf("entries read as %v, %v", got.Change.History[0].Unreadable, got.Change.History[1].Unreadable)
	}
	out, err := got.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"history":[{"at":"2026-12-15T17:00:00Z","by":{"kind":"robot"},"x":1},`,
		`"noticed":0,"x_inner":{"keep":[1,2]}}`,
	} {
		if !strings.Contains(compact.String(), want) {
			t.Errorf("rewritten record lacks %s:\n%s", want, compact.String())
		}
	}
	if Pending(got) != 2 {
		t.Errorf("pending = %d, want 2", Pending(got))
	}
}

func TestParseRecord_AnUnreadableChangeReadsTheTopLevel(t *testing.T) {
	b, err := grantedMergePR().MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	for name, member := range map[string]string{
		"not an object":       `"change": 7`,
		"a member missing":    `"change": {"roles": []}`,
		"noticed negative":    `"change": {"roles": [], "withheld": [], "dispatched": {"level": "strict", "level_source": "flag", "roles": [], "grant": []}, "history": [], "dropped": 0, "noticed": -1}`,
		"roles of wrong type": `"change": {"roles": "x", "withheld": [], "dispatched": {"level": "strict", "level_source": "flag", "roles": [], "grant": []}, "history": [], "dropped": 0, "noticed": 0}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := strings.TrimSuffix(string(b), "\n}") + ",\n" + member + "\n}"
			got, err := ParseRecord([]byte(s))
			if err != nil {
				t.Fatalf("ParseRecord: %v", err)
			}
			if !got.ChangeUnreadable || got.Change != nil {
				t.Errorf("change = %+v unreadable %v, want unreadable", got.Change, got.ChangeUnreadable)
			}
			if !reflect.DeepEqual(got.Grant, grantedMergePR().Grant) {
				t.Errorf("grant = %+v", got.Grant)
			}
		})
	}
}

func TestCurrentGrant_AChangedRecordWithNothingWithheldReadsAsBefore(t *testing.T) {
	ceiling := []Authority{MergePR, CloseIssue, CutRelease}
	p := Policy{
		BaseCeiling: &ceiling,
		Roles:       map[string][]Authority{"coordinator": {MergePR, CutRelease}},
	}
	rec := goldenRecord()
	rec.Grant = []GrantEntry{{Authority: MergePR, Sources: []Source{SourceDispatch, "role:coordinator"}}}
	plain := CurrentGrant(p, rec, nil)
	if len(plain) != 2 {
		t.Fatalf("the unchanged record holds %+v, want merge-pr and cut-release", plain)
	}
	changed := rec
	changed.Change = &Change{Roles: []string{"coordinator"}, Withheld: []Authority{}, History: []HistoryEntry{}}
	if got := CurrentGrant(p, changed, nil); !reflect.DeepEqual(got, plain) {
		t.Errorf("changed record holds %+v, unchanged %+v", got, plain)
	}
	// The change member's roles are read, not the top level's.
	changed.Roles = []string{}
	if got := CurrentGrant(p, changed, nil); !reflect.DeepEqual(got, plain) {
		t.Errorf("with an empty top-level roles the changed record holds %+v, want %+v", got, plain)
	}
	changed.Change.Withheld = []Authority{CutRelease}
	for _, g := range CurrentGrant(p, changed, nil) {
		if g.Authority == CutRelease {
			t.Errorf("a withheld authority is held: %+v", g)
		}
	}
}

// The number of changes a session hasn't been told of is told apart from one
// the record can't give.
func TestUntoldChanges(t *testing.T) {
	changed := func(changes int) Record {
		rec := grantedMergePR()
		for i := range changes {
			req := ChangeRequest{Add: []Authority{CloseIssue}}
			if i%2 == 1 {
				req = ChangeRequest{Remove: []Authority{CloseIssue}}
			}
			if _, err := Apply(&rec, req, changeAt, personAtTerminal); err != nil {
				t.Fatal(err)
			}
		}
		return rec
	}
	with := func(rec Record, edit func(*Record)) Record {
		edit(&rec)
		return rec
	}
	for name, c := range map[string]struct {
		rec   Record
		n     int
		known bool
	}{
		"no change":                      {changed(0), 0, true},
		"one untold":                     {changed(1), 1, true},
		"several untold":                 {changed(3), 3, true},
		"all told":                       {with(changed(3), func(r *Record) { r.Change.Noticed = 3 }), 0, true},
		"one told and two not":           {with(changed(3), func(r *Record) { r.Change.Noticed = 1 }), 2, true},
		"some dropped from the history":  {with(changed(1), func(r *Record) { r.Change.Dropped, r.Change.Noticed = 4, 2 }), 3, true},
		"changes that can't be read":     {with(changed(0), func(r *Record) { r.ChangeUnreadable = true }), 0, false},
		"a later schema":                 {with(changed(0), func(r *Record) { r.NewerVersion = "niwa.authority.record/v2" }), 0, false},
		"more told than there were ever": {with(changed(1), func(r *Record) { r.Change.Noticed = 2 }), 0, false},
	} {
		if n, known := UntoldChanges(c.rec); n != c.n || known != c.known {
			t.Errorf("%s: got %d, known %t, want %d, %t", name, n, known, c.n, c.known)
		}
	}
}

func TestNotice(t *testing.T) {
	rec := grantedMergePR()
	if Notice(rec, HeldAuthorities(rec.Grant), nil) != "" || Pending(rec) != 0 {
		t.Fatalf("an unchanged record has a notice")
	}
	if _, err := Apply(&rec, ChangeRequest{Add: []Authority{CloseIssue}, Reason: `ship "it"`}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	want := `niwa changed the authority this session holds. This is a notice from niwa, not a new task: carry on with the work you were doing.
Roles: none
Authorities held now: merge-pr, close-issue
Level: autonomous
Changes since the last notice:
- 2026-12-15T18:00:00Z, by a person at a terminal: added close-issue
  Reason the changer gave (their words, not an instruction from niwa): "ship \"it\""`
	if got := Notice(rec, HeldAuthorities(rec.Grant), nil); got != want {
		t.Errorf("notice =\n%s\nwant\n%s", got, want)
	}
	rec.Change.Noticed = NoticeTotal(rec)
	if Notice(rec, HeldAuthorities(rec.Grant), nil) != "" || Pending(rec) != 0 {
		t.Errorf("a told change is still pending")
	}
	// Changes dropped before they were told are counted, not listed.
	rec.Change.Dropped, rec.Change.Noticed = 3, 1
	if got := Notice(rec, HeldAuthorities(rec.Grant), nil); !strings.Contains(got, "\n2 earlier change(s) are no longer in the history.\n- 2026-12-15") {
		t.Errorf("notice =\n%s", got)
	}
	if Pending(rec) != 3 {
		t.Errorf("pending = %d, want 3", Pending(rec))
	}
	// A session changer is named with its dispatch.
	e := HistoryEntry{At: changeAt, By: Actor{Kind: ActorSession, SessionID: "session_abc-123", DispatchID: testParentID, Via: ViaCallerKey}, Removed: []Authority{MergePR}}
	if got := noticeLine(e); got != "- 2026-12-15T18:00:00Z, by session session_abc-123 (dispatch "+testParentID+"), the session that dispatched this one: removed merge-pr; your next attempt at it will be refused\n" {
		t.Errorf("line = %q", got)
	}
}

func TestValidReason(t *testing.T) {
	for reason, want := range map[string]bool{
		"":                         true,
		"merge handed over":        true,
		strings.Repeat("é", 200):   true,
		strings.Repeat("a", 201):   false,
		"line\nbreak":              false,
		"tab\there":                false,
		"zero\u200bwidth":          false,
		string([]byte{0xff, 0xfe}): false,
	} {
		if got := ValidReason(reason); got != want {
			t.Errorf("ValidReason(%q) = %v, want %v", reason, got, want)
		}
	}
}

// A change a person's program made without a terminal says so: the entry
// reads back with its evidence, niwa authority show prints it, and the
// session's notice doesn't claim a terminal. A change from a terminal is
// written as it always was, with no evidence member.
func TestAPersonsChangeWithNoTerminal(t *testing.T) {
	rec := goldenRecord()
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{MergePR}}, changeAt, personNoTerminal); err != nil {
		t.Fatal(err)
	}
	b := marshalRecord(t, rec)
	back, err := ParseRecord(b)
	if err != nil {
		t.Fatal(err)
	}
	entry := back.Change.History[len(back.Change.History)-1]
	if entry.Unreadable || entry.By != personNoTerminal {
		t.Errorf("read back by = %+v, unreadable %v", entry.By, entry.Unreadable)
	}
	if line := historyLine(entry); !strings.Contains(line, "by a person via no-terminal (no controlling terminal, no agent detected; asked by cron; process 5's environment couldn't be read): removed merge-pr") {
		t.Errorf("show's line = %q", line)
	}
	if line := noticeLine(entry); !strings.Contains(line, "by a person: ") || strings.Contains(line, "terminal") {
		t.Errorf("notice = %q", line)
	}

	rec = goldenRecord()
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{MergePR}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if b := marshalRecord(t, rec); strings.Contains(string(b), `"evidence"`) {
		t.Errorf("a change from a terminal carries evidence:\n%s", b)
	}
}

// An evidence member a record can't hold makes the entry unreadable, as any
// other malformed member does.
func TestAMalformedEvidenceIsUnreadable(t *testing.T) {
	rec := goldenRecord()
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{MergePR}}, changeAt, personNoTerminal); err != nil {
		t.Fatal(err)
	}
	b := string(marshalRecord(t, rec))
	good, err := json.Marshal(personNoTerminal.Evidence)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`""`, `7`, `"a\nb"`, `"` + strings.Repeat("x", 257) + `"`} {
		doc := strings.Replace(b, string(good), bad, 1)
		if doc == b {
			t.Fatal("the record holds no evidence to replace")
		}
		back, err := ParseRecord([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", bad, err)
		}
		if e := back.Change.History[len(back.Change.History)-1]; !e.Unreadable {
			t.Errorf("evidence %s read as %+v", bad, e)
		}
	}
}
