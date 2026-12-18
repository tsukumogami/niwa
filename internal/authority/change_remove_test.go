package authority

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// twoRoles is a policy where reviewer grants merge-pr and closer grants
// close-issue, under a ceiling of all three.
func twoRoles() Policy {
	ceiling := []Authority{MergePR, CloseIssue, CutRelease}
	return Policy{
		BaseCeiling: &ceiling,
		Roles: map[string][]Authority{
			"reviewer": {MergePR},
			"closer":   {CloseIssue},
		},
	}
}

// heldByTwoRoles is a record dispatched with --role reviewer --role closer
// and --grant cut-release.
func heldByTwoRoles() Record {
	r := goldenRecord()
	r.Roles = []string{"closer", "reviewer"}
	r.Grant = []GrantEntry{
		{Authority: MergePR, Sources: []Source{"role:reviewer"}},
		{Authority: CloseIssue, Sources: []Source{"role:closer"}},
		{Authority: CutRelease, Sources: []Source{SourceDispatch}},
	}
	return r
}

func heldNames(grant []GrantEntry) []Authority { return HeldAuthorities(grant) }

// A removal keeps the dispatch reason on every other authority, in the
// grant and in the dispatched snapshot, and both survive a write and a read.
func TestApply_RemovalKeepsOtherReasons(t *testing.T) {
	rec := heldByTwoRoles()
	given := GrantReason{Text: "ships the weekly build", Source: ReasonDispatch}
	rec.Grant[2].Reason = given
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{MergePR}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseRecord(b)
	if err != nil {
		t.Fatal(err)
	}
	reasonOf := func(grant []GrantEntry, a Authority) GrantReason {
		for _, g := range grant {
			if g.Authority == a {
				return g.Reason
			}
		}
		return GrantReason{}
	}
	if got := reasonOf(back.Grant, CutRelease); got != given {
		t.Errorf("grant reason for cut-release = %+v, want %+v", got, given)
	}
	if back.Change == nil || back.Change.Dispatched == nil {
		t.Fatal("no dispatched snapshot after the change")
	}
	if got := reasonOf(back.Change.Dispatched.Grant, CutRelease); got != given {
		t.Errorf("snapshot reason for cut-release = %+v, want %+v", got, given)
	}
}

func TestApply_RemovalHoldsAgainstEverySource(t *testing.T) {
	p := twoRoles()
	rec := heldByTwoRoles()
	entry, err := Apply(&rec, ChangeRequest{Remove: []Authority{MergePR}}, changeAt, personAtTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(entry.Removed, []Authority{MergePR}) || len(entry.Added) != 0 || entry.Level != nil {
		t.Errorf("entry = %+v", entry)
	}
	if !reflect.DeepEqual(rec.Change.Withheld, []Authority{MergePR}) {
		t.Errorf("withheld = %v", rec.Change.Withheld)
	}
	if !reflect.DeepEqual(rec.Change.Roles, []string{"closer", "reviewer"}) {
		t.Errorf("change roles = %v, want both kept", rec.Change.Roles)
	}
	// The projection: no top-level roles, role sources scrubbed, the
	// withheld entry gone, so an older niwa holds only cut-release.
	if len(rec.Roles) != 0 {
		t.Errorf("top-level roles = %v, want none while anything is withheld", rec.Roles)
	}
	want := []GrantEntry{{Authority: CutRelease, Sources: []Source{SourceDispatch}}}
	if !reflect.DeepEqual(rec.Grant, want) {
		t.Errorf("grant = %+v, want %+v", rec.Grant, want)
	}
	if got := heldNames(CurrentGrant(p, rec, nil)); !reflect.DeepEqual(got, []Authority{CloseIssue, CutRelease}) {
		t.Errorf("held = %v, want close-issue and cut-release", got)
	}
	// The config moves merge-pr to closer, another role the session holds:
	// it stays not held.
	p.Roles = map[string][]Authority{"reviewer": {}, "closer": {MergePR, CloseIssue}}
	if got := heldNames(CurrentGrant(p, rec, nil)); !reflect.DeepEqual(got, []Authority{CloseIssue, CutRelease}) {
		t.Errorf("after the config move held = %v, want merge-pr still withheld", got)
	}
	// Removing a --grant authority deletes its entry too.
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{CutRelease}}, changeAt.Add(time.Minute), personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if len(rec.Grant) != 0 {
		t.Errorf("grant = %+v, want empty", rec.Grant)
	}
	if !reflect.DeepEqual(rec.Change.Withheld, []Authority{MergePR, CutRelease}) {
		t.Errorf("withheld = %v, want R3 order", rec.Change.Withheld)
	}
	if got := heldNames(CurrentGrant(p, rec, nil)); !reflect.DeepEqual(got, []Authority{CloseIssue}) {
		t.Errorf("held = %v, want close-issue", got)
	}
}

func TestApply_RemovesARootShareEntry(t *testing.T) {
	rec := grantedMergePR()
	rec.Grant = append(rec.Grant, GrantEntry{Authority: CloseIssue, Sources: []Source{"root-share:declared"}})
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{CloseIssue}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if grantHas(rec.Grant, CloseIssue) {
		t.Errorf("grant = %+v, want the root-share entry gone", rec.Grant)
	}
}

func TestApply_RemovesWhatTheLiveResolverHolds(t *testing.T) {
	// A role gained cut-release after dispatch: the record's grant lacks
	// it, but the session holds it, so removing it withholds it.
	rec := heldByTwoRoles()
	rec.Grant = rec.Grant[:2]
	req := ChangeRequest{Remove: []Authority{CutRelease}, Held: []Authority{MergePR, CloseIssue, CutRelease}}
	if _, err := Apply(&rec, req, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.Change.Withheld, []Authority{CutRelease}) {
		t.Errorf("withheld = %v", rec.Change.Withheld)
	}
}

func TestApply_MovesTheLevelBothWays(t *testing.T) {
	rec := grantedMergePR()
	rec.Level, rec.LevelSource = Strict, LayerFlag
	auto, strict := Autonomous, Strict
	entry, err := Apply(&rec, ChangeRequest{Level: &auto}, changeAt, personAtTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Level != Autonomous || rec.LevelSource != LayerChange {
		t.Errorf("level = %s from %s, want autonomous from change", rec.Level, rec.LevelSource)
	}
	if entry.Level == nil || entry.Level.From != Strict || entry.Level.To != Autonomous {
		t.Errorf("entry level = %+v", entry.Level)
	}
	if rec.Change.Dispatched.Level != Strict || rec.Change.Dispatched.LevelSource != LayerFlag {
		t.Errorf("dispatched = %+v, want strict from flag", rec.Change.Dispatched)
	}
	if !reflect.DeepEqual(rec.Grant, grantedMergePR().Grant) {
		t.Errorf("a level move changed the grant: %+v", rec.Grant)
	}
	if _, err := Apply(&rec, ChangeRequest{Level: &strict}, changeAt.Add(time.Minute), personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if rec.Level != Strict || len(rec.Change.History) != 2 {
		t.Errorf("level = %s, history %d", rec.Level, len(rec.Change.History))
	}
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseRecord(b)
	if err != nil {
		t.Fatal(err)
	}
	if back.LevelSource != LayerChange || back.Change.History[1].Level.To != Strict {
		t.Errorf("round trip: level source %s, history %+v", back.LevelSource, back.Change.History)
	}
}

func TestApply_NothingToChange(t *testing.T) {
	strict := Strict
	for name, req := range map[string]ChangeRequest{
		"removal not held":          {Remove: []Authority{CloseIssue}},
		"same level":                {Level: &strict},
		"held add and same level":   {Add: []Authority{MergePR}, Level: &strict},
		"removal of a withheld one": {Remove: []Authority{CutRelease}},
	} {
		t.Run(name, func(t *testing.T) {
			rec := grantedMergePR()
			rec.Level = Strict
			if name == "removal of a withheld one" {
				rec.Grant = append(rec.Grant, GrantEntry{Authority: CutRelease, Sources: []Source{SourceDispatch}})
				if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{CutRelease}}, changeAt, personAtTerminal); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := rec.MarshalJSON()
			if _, err := Apply(&rec, req, changeAt, personAtTerminal); !errors.Is(err, ErrNoChange) {
				t.Fatalf("err = %v, want ErrNoChange", err)
			}
			after, _ := rec.MarshalJSON()
			if string(before) != string(after) {
				t.Errorf("a no-op changed the record:\n%s\n%s", before, after)
			}
		})
	}
}

func TestApply_AMixedRequestListsOnlyWhatChanged(t *testing.T) {
	rec := grantedMergePR()
	auto := Autonomous
	entry, err := Apply(&rec, ChangeRequest{Add: []Authority{MergePR, CloseIssue}, Remove: []Authority{CutRelease}, Level: &auto}, changeAt, personAtTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(entry.Added, []Authority{CloseIssue}) || len(entry.Removed) != 0 || entry.Level != nil {
		t.Errorf("entry = %+v, want only close-issue added", entry)
	}
}

func TestApply_ReAddingRestoresTheRoles(t *testing.T) {
	p := twoRoles()
	rec := heldByTwoRoles()
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{MergePR}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(&rec, ChangeRequest{Add: []Authority{MergePR}}, changeAt.Add(time.Minute), personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.Roles, []string{"closer", "reviewer"}) || len(rec.Change.Withheld) != 0 {
		t.Errorf("roles = %v withheld = %v", rec.Roles, rec.Change.Withheld)
	}
	if got := heldNames(CurrentGrant(p, rec, nil)); !reflect.DeepEqual(got, []Authority{MergePR, CloseIssue, CutRelease}) {
		t.Errorf("held = %v", got)
	}
}

func TestRecordedHeld(t *testing.T) {
	p := twoRoles()
	rec := heldByTwoRoles()
	if got := RecordedHeld(p, rec); !reflect.DeepEqual(got, HeldAuthorities(rec.Grant)) {
		t.Errorf("unchanged record: %v, want the stored grant", got)
	}
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{CutRelease}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	// The top level lost its role sources; the roles still count.
	if got := RecordedHeld(p, rec); !reflect.DeepEqual(got, []Authority{MergePR, CloseIssue}) {
		t.Errorf("changed record: %v, want merge-pr and close-issue", got)
	}
}

func TestChangeText(t *testing.T) {
	rec := heldByTwoRoles()
	if strings.Contains(rec.Text(""), "changes, oldest first") {
		t.Error("an unchanged record prints a history")
	}
	auto := Autonomous
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{MergePR}, Reason: "handed to the coordinator"}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	by := Actor{Kind: ActorSession, SessionID: "11111111-1111-4111-8111-111111111111", DispatchID: testParentID, Via: ViaCallerKey}
	if _, err := Apply(&rec, ChangeRequest{Level: &auto}, changeAt.Add(time.Minute), by); err != nil {
		t.Fatal(err)
	}
	rec.Change.Dropped = 3
	text := rec.Text("close-issue (role closer)")
	for _, want := range []string{
		"held now: close-issue (role closer)\n",
		"roles held: closer, reviewer\n",
		"withheld: merge-pr\n",
		"as dispatched: level strict from flag, roles closer, reviewer",
		"changes, oldest first:\n  3 earlier change(s) dropped from the history\n",
		"  2026-12-15T18:00:00Z by a person via terminal: removed merge-pr; reason \"handed to the coordinator\"\n",
		"  2026-12-15T18:01:00Z by session 11111111-1111-4111-8111-111111111111 (dispatch " + testParentID + ") via caller-key: level strict -> autonomous\n",
		"changes the session hasn't been told of: 5\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("show text lacks %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "18:00:00Z") > strings.Index(text, "18:01:00Z") {
		t.Error("history isn't oldest first")
	}
}

func TestNotice_NamesWhatARoleGrants(t *testing.T) {
	p := twoRoles()
	rec := heldByTwoRoles()
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{MergePR}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	// The record alone lost close-issue's role source; the live answer,
	// which the caller passes, still holds it.
	text := Notice(rec, HeldAuthorities(CurrentGrant(p, rec, nil)), nil)
	for _, want := range []string{
		"Roles: closer, reviewer\n",
		"Authorities held now: close-issue, cut-release\n",
		"removed merge-pr; your next attempt at it will be refused",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("notice lacks %q:\n%s", want, text)
		}
	}
}
