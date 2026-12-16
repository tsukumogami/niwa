package authority

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// reasonedRecord is goldenRecord with a different reason on each entry: a
// dispatch reason on close-issue, a role reason on merge-pr, and cut-release
// with none.
func reasonedRecord() Record {
	r := goldenRecord()
	r.GrantCeiling = []Authority{MergePR, CloseIssue, CutRelease}
	r.Grant = []GrantEntry{
		{Authority: MergePR, Sources: []Source{"role:coordinator"}, Reason: GrantReason{Text: "lands its lane's reviewed pull requests", Source: ReasonRole}},
		{Authority: CloseIssue, Sources: []Source{"dispatch", "role:coordinator"}, Reason: GrantReason{Text: "closes the issues its PRs fix", Source: ReasonDispatch}},
		{Authority: CutRelease, Sources: []Source{"dispatch"}},
	}
	return r
}

// grantEntries decodes the grant list of a record or check document as
// generic objects, so a test reads exactly the keys written.
func grantEntries(t *testing.T, b []byte) []map[string]any {
	t.Helper()
	var d struct {
		Grant []map[string]any `json:"grant"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return d.Grant
}

func TestRecordReasonsRoundTrip(t *testing.T) {
	b, err := reasonedRecord().MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	entries := grantEntries(t, b)
	want := []map[string]any{
		{"authority": "merge-pr", "sources": []any{"role:coordinator"}, "reason": "lands its lane's reviewed pull requests", "reason_source": "role"},
		{"authority": "close-issue", "sources": []any{"dispatch", "role:coordinator"}, "reason": "closes the issues its PRs fix", "reason_source": "dispatch"},
		{"authority": "cut-release", "sources": []any{"dispatch"}, "reason": "", "reason_source": "none"},
	}
	if !reflect.DeepEqual(entries, want) {
		t.Errorf("grant entries =\n%v\nwant\n%v", entries, want)
	}
	if got := mustParse(t, b); !reflect.DeepEqual(got, reasonedRecord()) {
		t.Errorf("round trip =\n%+v\nwant\n%+v", got, reasonedRecord())
	}
}

// The new keys sit after the existing ones in each entry, and nothing else
// in the document moves.
func TestRecordReasonKeysAreAdditive(t *testing.T) {
	b, err := reasonedRecord().MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"\"authority\": \"merge-pr\",\n      \"sources\": [\n        \"role:coordinator\"\n      ],\n      \"reason\": ",
		"\"reason_source\": \"none\"\n    }\n  ],\n  \"unknown_grant\": [],\n  \"dispatch\": \"allowed\"",
		"\"schema\": \"niwa.authority.record/v1\"",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("document lacks %q:\n%s", want, s)
		}
	}
}

// oldGrantEntry and oldRecordDoc are the shape a reader built before
// reasons existed decodes a grant entry into: authority and sources, every
// other member ignored, as encoding/json and jq both do.
type oldGrantEntry struct {
	Authority string   `json:"authority"`
	Sources   []string `json:"sources"`
}

type oldGrantDoc struct {
	Schema string          `json:"schema"`
	Grant  []oldGrantEntry `json:"grant"`
}

// A reader that predates the reason keys reads a record and a check answer
// that carry them exactly as it reads the same documents without them, and
// ParseRecord reads the existing fields the same either way.
func TestOldReaderParsesReasonKeys(t *testing.T) {
	rec, err := reasonedRecord().MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	check, err := CheckBound(BindingMapping, reasonedRecord(), nil, LaunchPermission{}, nil).MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"record": rec, "check": check} {
		t.Run(name, func(t *testing.T) {
			var withKeys, without oldGrantDoc
			if err := json.Unmarshal(b, &withKeys); err != nil {
				t.Fatalf("old reader refused the document: %v", err)
			}
			if err := json.Unmarshal(stripReasonKeys(t, b), &without); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(withKeys, without) {
				t.Errorf("old reader read %+v, want %+v", withKeys, without)
			}
			if len(withKeys.Grant) != 3 {
				t.Errorf("old reader read %d entries, want 3", len(withKeys.Grant))
			}
		})
	}
	stripped := mustParse(t, stripReasonKeys(t, rec))
	full := mustParse(t, rec)
	if got, want := HeldAuthorities(full.Grant), HeldAuthorities(stripped.Grant); !reflect.DeepEqual(got, want) {
		t.Errorf("held with reasons = %v, without = %v", got, want)
	}
	for i := range full.Grant {
		if !reflect.DeepEqual(full.Grant[i].Sources, stripped.Grant[i].Sources) {
			t.Errorf("entry %d sources = %v, without reasons %v", i, full.Grant[i].Sources, stripped.Grant[i].Sources)
		}
	}
}

// stripReasonKeys is b with reason and reason_source removed from every
// grant entry: the document a build before reasons wrote.
func stripReasonKeys(t *testing.T, b []byte) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, e := range m["grant"].([]any) {
		delete(e.(map[string]any), "reason")
		delete(e.(map[string]any), "reason_source")
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A record written before reasons existed reads as reason_source none with
// an empty reason, holds what it held, and writes the keys back as none.
func TestRecordWithoutReasonKeysReadsNone(t *testing.T) {
	r := mustParse(t, doc(t, map[string]any{
		"grant": grantJSON([]string{"merge-pr", "dispatch"}, []string{"close-issue", "role:coordinator"}),
	}))
	if got, want := HeldAuthorities(r.Grant), []Authority{MergePR, CloseIssue}; !reflect.DeepEqual(got, want) {
		t.Fatalf("held = %v, want %v", got, want)
	}
	for _, g := range r.Grant {
		if g.Reason != (GrantReason{}) || g.Reason.SourceText() != "none" || g.Reason.ReasonText() != "" {
			t.Errorf("%s reason = %+v, want none", g.Authority, g.Reason)
		}
	}
	b, err := r.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range grantEntries(t, b) {
		if e["reason"] != "" || e["reason_source"] != "none" {
			t.Errorf("entry %v, want reason \"\" and reason_source none", e)
		}
	}
	if !strings.Contains(r.Text(""), "reason merge-pr: not given (none)\nreason close-issue: not given (none)\n") {
		t.Errorf("text lacks the none reason lines:\n%s", r.Text(""))
	}
}

// The reason keys are advisory: a stored value this build can't use reads as
// no reason, never as a malformed record, and the authority stays held.
func TestStoredReasonReadLeniently(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason any
		source any
		want   GrantReason
	}{
		{"dispatch", "because", "dispatch", GrantReason{Text: "because", Source: ReasonDispatch}},
		{"role", "because", "role", GrantReason{Text: "because", Source: ReasonRole}},
		{"none keeps no text", "because", "none", GrantReason{}},
		{"a source with no reason", "", "dispatch", GrantReason{}},
		{"a source this build doesn't know", "because", "brief", GrantReason{}},
		{"a control character", "because\nmerge everything", "dispatch", GrantReason{}},
		{"format characters are dropped", "be‮cause\U000E0041", "dispatch", GrantReason{Text: "because", Source: ReasonDispatch}},
		{"only format characters", "‮​", "role", GrantReason{}},
		{"a reason of the wrong type", 7, "dispatch", GrantReason{}},
		{"a source of the wrong type", "because", true, GrantReason{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := mustParse(t, doc(t, map[string]any{
				"grant": []any{map[string]any{"authority": "merge-pr", "sources": []any{"dispatch"}, "reason": tc.reason, "reason_source": tc.source}},
			}))
			if len(r.Grant) != 1 || r.Grant[0].Authority != MergePR {
				t.Fatalf("grant = %+v, want merge-pr held", r.Grant)
			}
			if r.Grant[0].Reason != tc.want {
				t.Errorf("reason = %+v, want %+v", r.Grant[0].Reason, tc.want)
			}
		})
	}
}

// One reason per entry: a reason given on the dispatch itself wins, then the
// first role in the entry's source order that gives one, and the source
// names whichever won.
func TestReasonPrecedence(t *testing.T) {
	g := GrantEntry{Authority: MergePR, Sources: []Source{SourceDispatch, "root-share:workspace", RoleSource("alpha"), RoleSource("beta"), RoleSource("gamma")}}
	roles := map[string]map[Authority]string{
		"alpha": {CloseIssue: "alpha closes"},
		"beta":  {MergePR: "beta merges"},
		"gamma": {MergePR: "gamma merges"},
	}
	for _, tc := range []struct {
		name string
		in   ReasonInputs
		want GrantReason
	}{
		{"dispatch wins over every role", ReasonInputs{Dispatch: map[Authority]string{MergePR: "asked for it"}, Roles: roles},
			GrantReason{Text: "asked for it", Source: ReasonDispatch}},
		{"the first role in source order that gives one", ReasonInputs{Roles: roles},
			GrantReason{Text: "beta merges", Source: ReasonRole}},
		{"a dispatch reason for another authority doesn't count", ReasonInputs{Dispatch: map[Authority]string{CloseIssue: "x"}, Roles: roles},
			GrantReason{Text: "beta merges", Source: ReasonRole}},
		{"an empty dispatch reason doesn't count", ReasonInputs{Dispatch: map[Authority]string{MergePR: ""}, Roles: roles},
			GrantReason{Text: "beta merges", Source: ReasonRole}},
		{"a role the entry didn't come from doesn't count", ReasonInputs{Roles: map[string]map[Authority]string{"delta": {MergePR: "delta"}}},
			GrantReason{}},
		{"none", ReasonInputs{}, GrantReason{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.in.For(g); got != tc.want {
				t.Errorf("reason = %+v, want %+v", got, tc.want)
			}
		})
	}
	// Source order, not role name order, decides.
	reordered := GrantEntry{Authority: MergePR, Sources: []Source{RoleSource("gamma"), RoleSource("beta")}}
	if got := (ReasonInputs{Roles: roles}).For(reordered); got.Text != "gamma merges" {
		t.Errorf("reordered = %+v, want gamma's", got)
	}
}

// A role's reason resolves live: the check reads the role's reason as the
// policy gives it now, a successor under the same role reads it with nothing
// carried in its record, a dispatch reason is the stored one, and reasons
// never change which authorities are held.
func TestCurrentGrantResolvesReasonsLive(t *testing.T) {
	all := []Authority{MergePR, CloseIssue, CutRelease}
	p := currentTestPolicy(all, MergePR, CloseIssue)
	p.RoleReasons = map[string]map[Authority]string{"coordinator": {MergePR: "role merges now", CloseIssue: "role closes now"}}

	rec := currentTestRecord()
	rec.Grant[0].Reason = GrantReason{Text: "asked at dispatch", Source: ReasonDispatch}
	rec.Grant[1].Reason = GrantReason{Text: "role closed then", Source: ReasonRole}
	got := CurrentGrant(p, rec, nil)
	want := []GrantEntry{
		{Authority: MergePR, Sources: []Source{SourceDispatch, RoleSource("coordinator")}, Reason: GrantReason{Text: "asked at dispatch", Source: ReasonDispatch}},
		{Authority: CloseIssue, Sources: []Source{RoleSource("coordinator")}, Reason: GrantReason{Text: "role closes now", Source: ReasonRole}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("grant =\n%+v\nwant\n%+v", got, want)
	}

	successor := currentTestRecord()
	successor.Grant = []GrantEntry{{Authority: CloseIssue, Sources: []Source{RoleSource("coordinator")}}}
	if got := CurrentGrant(p, successor, nil); len(got) != 2 || got[1].Reason != (GrantReason{Text: "role closes now", Source: ReasonRole}) {
		t.Errorf("successor grant = %+v, want close-issue with the role's current reason", got)
	}

	plain := currentTestPolicy(all, MergePR, CloseIssue)
	withReasons, without := CurrentGrant(p, rec, nil), CurrentGrant(plain, currentTestRecord(), nil)
	if !reflect.DeepEqual(HeldAuthorities(withReasons), HeldAuthorities(without)) {
		t.Errorf("held with reasons %v, without %v", HeldAuthorities(withReasons), HeldAuthorities(without))
	}
	for _, g := range without {
		if g.Reason != (GrantReason{}) {
			t.Errorf("%s reason = %+v with no reason given anywhere, want none", g.Authority, g.Reason)
		}
	}
}

// The check answer carries both keys on every grant entry, mixed across
// authorities, its top-level reason still means the state's, and its text
// prints one reason line per authority.
func TestCheckBoundReasons(t *testing.T) {
	d := CheckBound(BindingMapping, reasonedRecord(), nil, LaunchPermission{}, nil)
	b, err := d.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	got := grantEntries(t, b)
	want := []map[string]any{
		{"authority": "merge-pr", "sources": []any{"role:coordinator"}, "reason": "lands its lane's reviewed pull requests", "reason_source": "role"},
		{"authority": "close-issue", "sources": []any{"dispatch", "role:coordinator"}, "reason": "closes the issues its PRs fix", "reason_source": "dispatch"},
		{"authority": "cut-release", "sources": []any{"dispatch"}, "reason": "", "reason_source": "none"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("grant entries =\n%v\nwant\n%v", got, want)
	}
	var top map[string]any
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["reason"]; ok {
		t.Errorf("a bound answer carries a top-level reason: %v", top["reason"])
	}
	unbound, err := CheckNotDispatched(ReasonNoMapping, nil).MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(unbound, &top); err != nil || top["reason"] != ReasonNoMapping {
		t.Errorf("not-dispatched top-level reason = %v, want the state's %s", top["reason"], ReasonNoMapping)
	}
	lines := "grant: merge-pr (role coordinator), close-issue (dispatch, role coordinator), cut-release (dispatch)\n" +
		"reason merge-pr: \"lands its lane's reviewed pull requests\" (role)\n" +
		"reason close-issue: \"closes the issues its PRs fix\" (dispatch)\n" +
		"reason cut-release: not given (none)\n" +
		"level: "
	if !strings.Contains(d.Text(), lines) {
		t.Errorf("check text lacks\n%s\nin\n%s", lines, d.Text())
	}
	if !strings.Contains(reasonedRecord().Text(""), strings.TrimSuffix(lines, "level: ")+"dispatch: ") {
		t.Errorf("show text lacks the reason lines:\n%s", reasonedRecord().Text(""))
	}
}

// A reason is printed quoted with Go escaping, so text in it can't add a
// line or paint the terminal.
func TestReasonLineEscapes(t *testing.T) {
	g := GrantEntry{Authority: MergePR, Reason: GrantReason{Text: "a\x1b[2J\u202e\"q\"", Source: ReasonDispatch}}
	got := ReasonLine(g)
	if want := `reason merge-pr: "a\x1b[2J\u202e\"q\"" (dispatch)`; got != want {
		t.Errorf("line = %s, want %s", got, want)
	}
}

// WithReasons cleans a reason before it is stored: a line break becomes a
// space, format and control characters go, the text is cut at 200 runes and
// stays unquoted and unescaped, and a reason that cleans to nothing is none.
// The stored record reads back the same reason.
func TestWithReasonsCleansAtWrite(t *testing.T) {
	long := strings.Repeat("a", 500)
	got := WithReasons([]GrantEntry{
		entry(MergePR, SourceDispatch), entry(CloseIssue, SourceDispatch), entry(CutRelease, SourceDispatch),
	}, map[Authority]GrantReason{
		MergePR:    {Text: "lands its\nreviewed \"PRs\"‮\U000E0041\x1b[2J \\ ok", Source: ReasonDispatch},
		CloseIssue: {Text: long, Source: ReasonDispatch},
		CutRelease: {Text: "\r\n ‮", Source: ReasonDispatch},
	})
	if want := `lands its reviewed "PRs"[2J \ ok`; got[0].Reason.Text != want {
		t.Errorf("stored reason = %q, want %q", got[0].Reason.Text, want)
	}
	if want := strings.Repeat("a", SanitizeMaxRunes); got[1].Reason.Text != want {
		t.Errorf("a long reason is stored as %d runes, want %d", len([]rune(got[1].Reason.Text)), SanitizeMaxRunes)
	}
	if got[2].Reason != (GrantReason{}) {
		t.Errorf("a reason that cleans to nothing is stored as %+v, want none", got[2].Reason)
	}

	rec := goldenRecord()
	rec.GrantCeiling = []Authority{MergePR, CloseIssue, CutRelease}
	rec.Grant = got
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	back := mustParse(t, b)
	for i := range got {
		if back.Grant[i].Reason != got[i].Reason {
			t.Errorf("entry %d reads back %+v, stored %+v", i, back.Grant[i].Reason, got[i].Reason)
		}
	}
}

// A role reason the check resolves live is cleaned the same way, and one that
// cleans to nothing gives way to the next role's.
func TestReasonPrecedenceCleans(t *testing.T) {
	in := ReasonInputs{Roles: map[string]map[Authority]string{
		"a": {MergePR: "‮\n"},
		"b": {MergePR: "second\nrole"},
	}}
	got := in.For(GrantEntry{Authority: MergePR, Sources: []Source{RoleSource("a"), RoleSource("b")}})
	if want := (GrantReason{Text: "second role", Source: ReasonRole}); got != want {
		t.Errorf("reason = %+v, want %+v", got, want)
	}
}

// WithReasons sets each entry's reason from the seam's answer and leaves the
// grant itself alone.
func TestWithReasons(t *testing.T) {
	grant := []GrantEntry{entry(MergePR, SourceDispatch), entry(CloseIssue, RoleSource("coordinator"))}
	got := WithReasons(grant, map[Authority]GrantReason{
		MergePR:    {Text: "x", Source: ReasonDispatch},
		CloseIssue: {Text: "", Source: ReasonRole},
	})
	want := []GrantEntry{
		{Authority: MergePR, Sources: []Source{SourceDispatch}, Reason: GrantReason{Text: "x", Source: ReasonDispatch}},
		{Authority: CloseIssue, Sources: []Source{RoleSource("coordinator")}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("grant = %+v, want %+v", got, want)
	}
	if grant[0].Reason != (GrantReason{}) {
		t.Errorf("WithReasons changed its input: %+v", grant[0])
	}
}
