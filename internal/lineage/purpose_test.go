package lineage

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMarshal_PurposeIsOptional(t *testing.T) {
	b, err := Marshal(sampleEntry())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "purpose") {
		t.Errorf("an entry with no purpose writes the member: %s", b)
	}
	e := sampleEntry()
	e.Purpose = &Purpose{Value: PurposeDelivery, Source: PurposeFlag}
	b, err = Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(b), `,"purpose":{"value":"delivery","source":"flag"}}`) {
		t.Errorf("Marshal = %s", b)
	}
	p, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if p.Entry.Purpose == nil || *p.Entry.Purpose != *e.Purpose || p.Unknown != nil {
		t.Errorf("Parse = %+v", p)
	}
}

// TestParse_KeepsAPurposeValueItDoesntKnow: a later niwa may add a value or
// a source; one of the name-value shape is read and kept, one of another
// shape refuses the entry, as every other name value does.
func TestParse_KeepsAPurposeValueItDoesntKnow(t *testing.T) {
	b, _ := Marshal(sampleEntry())
	base := strings.TrimSuffix(string(b), "}")
	p, err := Parse([]byte(base + `,"purpose":{"value":"rehearsal","source":"policy"}}`))
	if err != nil || p.Entry.Purpose == nil || p.Entry.Purpose.Value != "rehearsal" || p.Entry.Purpose.Source != "policy" {
		t.Fatalf("Parse = %+v, %v", p, err)
	}
	for _, bad := range []string{
		`{"value":"Delivery!","source":"flag"}`,
		`{"value":"delivery","source":""}`,
		`{"value":"","source":"flag"}`,
		`"delivery"`,
	} {
		if _, err := Parse([]byte(base + `,"purpose":` + bad + `}`)); err == nil {
			t.Errorf("Parse accepted purpose %s", bad)
		}
	}
}

// entryBeforePurpose is the v1 entry as niwa read it before the purpose
// member existed.
type entryBeforePurpose struct {
	Schema         string    `json:"schema"`
	DispatchID     string    `json:"dispatch_id"`
	Instance       string    `json:"instance"`
	Agent          string    `json:"agent"`
	Origin         string    `json:"origin"`
	WrittenAt      string    `json:"written_at"`
	SessionID      string    `json:"session_id,omitempty"`
	ParentSession  Link      `json:"parent_session"`
	ParentDispatch Link      `json:"parent_dispatch"`
	Principal      Principal `json:"principal"`
}

// TestParse_OlderReaderReadsAnEntryWithAPurpose reads an entry that carries
// the purpose member through the v1 reader path as a niwa that predates the
// member runs it: "purpose" isn't among its known members, so Parse keeps it
// as an unknown member, byte for byte, and its entry type decodes the rest.
// The entry stays readable, and the session id completion keeps the member.
func TestParse_OlderReaderReadsAnEntryWithAPurpose(t *testing.T) {
	e := sampleEntry()
	e.Purpose = &Purpose{Value: PurposeEvaluation, Source: PurposeInherited}
	b, err := Marshal(e)
	if err != nil {
		t.Fatal(err)
	}

	delete(knownMembers, "purpose")
	t.Cleanup(func() { knownMembers["purpose"] = true })
	p, err := Parse(b)
	if err != nil {
		t.Fatalf("a reader that doesn't know purpose refused the entry: %v", err)
	}
	if p.LaterVersion || string(p.Unknown["purpose"]) != `{"value":"evaluation","source":"inherited"}` || len(p.Unknown) != 1 {
		t.Errorf("unknown = %q, later version %v", p.Unknown, p.LaterVersion)
	}
	var old entryBeforePurpose
	if err := json.Unmarshal(b, &old); err != nil {
		t.Fatalf("the earlier entry type can't decode the entry: %v", err)
	}
	if old.DispatchID != testDispatchID || old.Principal != e.Principal || old.Schema != SchemaEntryV1 {
		t.Errorf("decoded %+v", old)
	}

	completed, err := SetSessionID(b, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(completed), `"purpose":{"value":"evaluation","source":"inherited"}`) {
		t.Errorf("completion dropped the purpose: %s", completed)
	}
}

func TestResolvePurpose(t *testing.T) {
	const parentID = "7f1d2c3b-9a8e-4d6c-b5a4-0e1f2a3b4c5d"
	parentWith := func(value string) *Entry {
		e := sampleEntry()
		e.DispatchID = parentID
		if value != "" {
			e.Purpose = &Purpose{Value: value, Source: PurposeFlag}
		}
		return &e
	}
	linked := Link{ID: parentID, Source: SourceObserved}
	cases := []struct {
		name       string
		requested  string
		parent     *Entry
		link       Link
		want       *Purpose
		overridden bool
	}{
		{name: "no flag, no parent", link: Link{Source: SourceNone}},
		{name: "no flag, parent without purpose", parent: parentWith(""), link: linked},
		{name: "no flag, delivery parent", parent: parentWith(PurposeDelivery), link: linked,
			want: &Purpose{PurposeDelivery, PurposeInherited}},
		{name: "no flag, evaluation parent through a mapped link", parent: parentWith(PurposeEvaluation), link: Link{ID: parentID, Source: SourceMapped},
			want: &Purpose{PurposeEvaluation, PurposeInherited}},
		{name: "no flag, a parent value this niwa doesn't know", parent: parentWith("rehearsal"), link: linked},
		{name: "no flag, the entry isn't the linked parent's", parent: parentWith(PurposeDelivery), link: Link{ID: testDispatchID, Source: SourceObserved}},
		{name: "no flag, no parent link", parent: parentWith(PurposeDelivery), link: Link{Source: SourceNone}},
		{name: "delivery, no parent", requested: PurposeDelivery, link: Link{Source: SourceNone},
			want: &Purpose{PurposeDelivery, PurposeFlag}},
		{name: "evaluation, no parent", requested: PurposeEvaluation, link: Link{Source: SourceNone},
			want: &Purpose{PurposeEvaluation, PurposeFlag}},
		{name: "delivery under delivery", requested: PurposeDelivery, parent: parentWith(PurposeDelivery), link: linked,
			want: &Purpose{PurposeDelivery, PurposeFlag}},
		{name: "evaluation under delivery", requested: PurposeEvaluation, parent: parentWith(PurposeDelivery), link: linked,
			want: &Purpose{PurposeEvaluation, PurposeFlag}},
		{name: "evaluation under evaluation", requested: PurposeEvaluation, parent: parentWith(PurposeEvaluation), link: linked,
			want: &Purpose{PurposeEvaluation, PurposeFlag}},
		{name: "delivery under evaluation is kept evaluation", requested: PurposeDelivery, parent: parentWith(PurposeEvaluation), link: linked,
			want: &Purpose{PurposeEvaluation, PurposeInherited}, overridden: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, overridden := ResolvePurpose(tc.requested, tc.parent, tc.link)
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) || overridden != tc.overridden {
				t.Errorf("ResolvePurpose = %+v, %v; want %+v, %v", got, overridden, tc.want, tc.overridden)
			}
		})
	}
}
