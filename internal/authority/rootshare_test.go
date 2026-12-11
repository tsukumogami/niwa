package authority

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestValidateConfig_Root(t *testing.T) {
	p, _, err := ValidateConfig(RawLayer{Root: map[string]any{"level": "strict", "grant": []any{"close-issue"}}}, RawLayer{}, RawLayer{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.RootDeclared || p.RootLevel == nil || *p.RootLevel != Strict || p.RootGrant == nil || !reflect.DeepEqual(*p.RootGrant, []Authority{CloseIssue}) {
		t.Errorf("got declared %v level %v grant %v", p.RootDeclared, p.RootLevel, p.RootGrant)
	}

	p, _, err = ValidateConfig(RawLayer{Root: map[string]any{}}, RawLayer{}, RawLayer{})
	if err != nil || !p.RootDeclared || p.RootLevel != nil || p.RootGrant != nil {
		t.Errorf("empty table: declared %v level %v grant %v err %v", p.RootDeclared, p.RootLevel, p.RootGrant, err)
	}

	p, _, err = ValidateConfig(RawLayer{}, RawLayer{}, RawLayer{})
	if err != nil || p.RootDeclared {
		t.Errorf("no table read as declared (%v, %v)", p.RootDeclared, err)
	}

	cases := map[string]struct {
		root any
		want string
	}{
		"not a table":    {"strict", `invalid [authority.root] "strict"`},
		"bad level":      {map[string]any{"level": "boss"}, `invalid [authority.root] level "boss"`},
		"bad grant":      {map[string]any{"grant": "merge-pr"}, `invalid [authority.root] grant "merge-pr"`},
		"bad grant name": {map[string]any{"grant": []any{"Merge"}}, `invalid [authority.root] grant "Merge"`},
		"unknown key":    {map[string]any{"ceiling": []any{}}, `invalid [authority.root] key "ceiling"; accepted values are level, grant`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p, _, err := ValidateConfig(RawLayer{Root: c.root}, RawLayer{}, RawLayer{})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want it to contain %s", err, c.want)
			}
			if !p.RootDeclared {
				t.Error("an invalid table must still read as declared, never as the default")
			}
		})
	}
}

func TestEffectiveRootShare(t *testing.T) {
	cases := []struct {
		name       string
		p          Policy
		wantSource string
		wantLevel  Level
		wantGrant  []Authority
	}{
		{"default is the ceilings", Policy{BaseLevel: lvl(Supervised), BaseCeiling: ceil(MergePR, CloseIssue)},
			RootShareDefault, Supervised, []Authority{MergePR, CloseIssue}},
		{"default with nothing declared", Policy{}, RootShareDefault, Autonomous, []Authority{}},
		{"declared narrower", Policy{BaseLevel: lvl(Autonomous), BaseCeiling: ceil(all...), RootDeclared: true, RootLevel: lvl(Strict), RootGrant: ceil(CloseIssue)},
			RootShareWorkspace, Strict, []Authority{CloseIssue}},
		{"declared wider narrows to the ceilings", Policy{BaseLevel: lvl(Supervised), BaseCeiling: ceil(CloseIssue), RootDeclared: true, RootLevel: lvl(Autonomous), RootGrant: ceil(all...)},
			RootShareWorkspace, Supervised, []Authority{CloseIssue}},
		{"machine narrows a declared share", Policy{BaseCeiling: ceil(all...), MachineCeiling: ceil(MergePR), RootDeclared: true, RootGrant: ceil(MergePR, CloseIssue)},
			RootShareWorkspace, Autonomous, []Authority{MergePR}},
		{"keys left out take the default", Policy{BaseLevel: lvl(Supervised), BaseCeiling: ceil(MergePR), RootDeclared: true},
			RootShareWorkspace, Supervised, []Authority{MergePR}},
		{"declared empty grant", Policy{BaseCeiling: ceil(all...), RootDeclared: true, RootGrant: ceil()},
			RootShareWorkspace, Autonomous, []Authority{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := EffectiveRootShare(c.p)
			if s.Source != c.wantSource || s.Level != c.wantLevel || !reflect.DeepEqual(s.Grant, c.wantGrant) {
				t.Errorf("got %+v, want source %s level %s grant %v", s, c.wantSource, c.wantLevel, c.wantGrant)
			}
		})
	}
}

// A session niwa watch starts holds the root share, with every source
// naming it, and the record says watch applied it.
func TestRootRecord(t *testing.T) {
	p := Policy{BaseLevel: lvl(Autonomous), BaseCeiling: ceil(all...), RootDeclared: true, RootLevel: lvl(Supervised), RootGrant: ceil(CloseIssue)}
	rec := RootRecord(p)
	rec.DispatchID = "0b1f7c2e-4d5a-4f6b-8c7d-9e0f1a2b3c4d"
	if rec.Level != Supervised || rec.LevelSource != LayerRootShare {
		t.Errorf("level %s from %s", rec.Level, rec.LevelSource)
	}
	wantGrant := []GrantEntry{{Authority: CloseIssue, Sources: []Source{"root-share:workspace"}}}
	if !reflect.DeepEqual(rec.Grant, wantGrant) {
		t.Errorf("grant %v", rec.Grant)
	}
	if rec.LevelCeiling != Autonomous || !reflect.DeepEqual(rec.GrantCeiling, all) {
		t.Errorf("ceilings %s %v", rec.LevelCeiling, rec.GrantCeiling)
	}
	want := &RootShareDoc{AppliedBy: "watch", Source: "workspace", Level: "supervised", Grant: []string{"close-issue"}}
	if !reflect.DeepEqual(rec.RootShare, want) {
		t.Errorf("root share %+v", rec.RootShare)
	}

	// It round-trips through the reader as written.
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	back := mustParse(t, b)
	if !reflect.DeepEqual(back.Grant, rec.Grant) || !reflect.DeepEqual(back.RootShare, rec.RootShare) || back.LevelSource != LayerRootShare {
		t.Errorf("round trip: %+v", back)
	}
	text := back.Text()
	for _, line := range []string{
		"level: supervised from root-share\n",
		"grant: close-issue (root-share workspace)\n",
		"root share: workspace root share applied by watch (level supervised, grant close-issue)\n",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("text lacks %q:\n%s", line, text)
		}
	}
}

func TestRootRecord_Default(t *testing.T) {
	rec := RootRecord(Policy{BaseLevel: lvl(Supervised), BaseCeiling: ceil(MergePR)})
	if rec.RootShare == nil || rec.RootShare.Source != RootShareDefault || rec.LevelSource != LayerRootShare {
		t.Fatalf("root share %+v from %s", rec.RootShare, rec.LevelSource)
	}
	if !reflect.DeepEqual(rec.Grant, []GrantEntry{{Authority: MergePR, Sources: []Source{"root-share:default"}}}) {
		t.Errorf("grant %v", rec.Grant)
	}
	rec.DispatchID = "0b1f7c2e-4d5a-4f6b-8c7d-9e0f1a2b3c4d"
	if text := rec.Text(); !strings.Contains(text, "root share: default root share applied by watch (level supervised, grant merge-pr)\n") {
		t.Errorf("text:\n%s", text)
	}
}

func TestCapByRootShare(t *testing.T) {
	p := Policy{BaseLevel: lvl(Autonomous), BaseCeiling: ceil(all...), RootDeclared: true, RootLevel: lvl(Supervised), RootGrant: ceil(CloseIssue),
		Roles: map[string][]Authority{"coordinator": {MergePR, CloseIssue}, "closer": {CloseIssue}}}
	share := EffectiveRootShare(p)

	// No flags: the root share's narrower level, no grant.
	resolved, err := Resolve(p, Request{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := CapByRootShare(resolved, Request{}, share)
	if err != nil {
		t.Fatal(err)
	}
	if got.Level != Supervised || got.LevelSource != LayerRootShare || len(got.Grant) != 0 {
		t.Errorf("no flags: %s from %s, grant %v", got.Level, got.LevelSource, got.Grant)
	}
	if got.RootShare == nil || got.RootShare.AppliedBy != RootAppliedDispatch || got.RootShare.Source != RootShareWorkspace {
		t.Errorf("root share %+v", got.RootShare)
	}

	// Inside the share: kept as requested.
	req := Request{Level: lvl(Strict), Roles: []string{"closer"}}
	resolved, _ = Resolve(p, req)
	got, err = CapByRootShare(resolved, req, share)
	if err != nil {
		t.Fatal(err)
	}
	if got.Level != Strict || got.LevelSource != LayerFlag || !reflect.DeepEqual(HeldAuthorities(got.Grant), []Authority{CloseIssue}) {
		t.Errorf("inside: %s from %s, grant %v", got.Level, got.LevelSource, got.Grant)
	}

	// Wider: refused, every offender named.
	req = Request{Level: lvl(Autonomous), Roles: []string{"coordinator"}}
	resolved, _ = Resolve(p, req)
	_, err = CapByRootShare(resolved, req, share)
	var wider *WiderThanRootShareError
	if !errors.As(err, &wider) {
		t.Fatalf("err = %v", err)
	}
	msg := err.Error()
	for _, want := range []string{
		"--level autonomous is wider than the workspace's root share ([authority.root]) level supervised",
		"authority merge-pr (requested by role coordinator) is outside the workspace's root share ([authority.root]) grant: close-issue",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}

	// The default share leaves a dispatch as it was: the ceiling level
	// with its own source, and any grant inside the ceiling.
	dp := Policy{BaseLevel: lvl(Supervised), BaseCeiling: ceil(all...), Roles: p.Roles}
	req = Request{Roles: []string{"coordinator"}}
	resolved, _ = Resolve(dp, req)
	got, err = CapByRootShare(resolved, req, EffectiveRootShare(dp))
	if err != nil {
		t.Fatal(err)
	}
	if got.Level != Supervised || got.LevelSource != LayerWorkspace || len(got.Grant) != 2 || got.RootShare.Source != RootShareDefault {
		t.Errorf("default: %s from %s grant %v share %+v", got.Level, got.LevelSource, got.Grant, got.RootShare)
	}
}

func TestParseRecord_RootShare(t *testing.T) {
	r := mustParse(t, doc(t, nil))
	if r.RootShare != nil {
		t.Errorf("a record with no root_share read as %+v", r.RootShare)
	}
	good := map[string]any{"applied_by": "dispatch", "source": "default", "level": "strict", "grant": []any{"merge-pr"}}
	r = mustParse(t, doc(t, map[string]any{"root_share": good}))
	if r.RootShare == nil || r.RootShare.AppliedBy != "dispatch" || r.RootShare.Level != "strict" {
		t.Errorf("read %+v", r.RootShare)
	}
	// Advisory: anything unreadable is unrecorded, never malformed.
	for name, v := range map[string]any{
		"string":          "watch",
		"unknown applier": map[string]any{"applied_by": "cron", "source": "default", "level": "strict", "grant": []any{}},
		"unknown source":  map[string]any{"applied_by": "watch", "source": "overlay", "level": "strict", "grant": []any{}},
		"unknown level":   map[string]any{"applied_by": "watch", "source": "default", "level": "boss", "grant": []any{}},
		"unknown grant":   map[string]any{"applied_by": "watch", "source": "default", "level": "strict", "grant": []any{"deploy"}},
	} {
		if r := mustParse(t, doc(t, map[string]any{"root_share": v})); r.RootShare != nil {
			t.Errorf("%s: read %+v, want unrecorded", name, r.RootShare)
		}
	}
}

// A root-share source is held by this build and kept in unknown_grant by
// any source kind it doesn't know; an unknown origin is not held.
func TestParseRecord_RootShareSources(t *testing.T) {
	r := mustParse(t, doc(t, map[string]any{"grant": grantJSON([]string{"close-issue", "root-share:default"})}))
	if !reflect.DeepEqual(r.Grant, []GrantEntry{{Authority: CloseIssue, Sources: []Source{"root-share:default"}}}) {
		t.Errorf("grant %v", r.Grant)
	}
	r = mustParse(t, doc(t, map[string]any{"grant": grantJSON([]string{"close-issue", "root-share:overlay"})}))
	if len(r.Grant) != 0 || len(r.UnknownGrant) != 1 {
		t.Errorf("unknown origin: grant %v unknown %v", r.Grant, r.UnknownGrant)
	}
}

// What a watch-started session holds now follows a narrowed root share and
// never a widened one.
func TestCurrentGrant_RootShare(t *testing.T) {
	p := Policy{BaseCeiling: ceil(all...), RootDeclared: true, RootGrant: ceil(MergePR, CloseIssue)}
	rec := RootRecord(p)
	if got := HeldAuthorities(CurrentGrant(p, rec, nil)); !reflect.DeepEqual(got, []Authority{MergePR, CloseIssue}) {
		t.Errorf("unchanged policy holds %v", got)
	}
	narrowed := p
	narrowed.RootGrant = ceil(CloseIssue)
	if got := HeldAuthorities(CurrentGrant(narrowed, rec, nil)); !reflect.DeepEqual(got, []Authority{CloseIssue}) {
		t.Errorf("narrowed root share holds %v", got)
	}
	widened := p
	widened.RootGrant = ceil(all...)
	if got := HeldAuthorities(CurrentGrant(widened, rec, nil)); !reflect.DeepEqual(got, []Authority{MergePR, CloseIssue}) {
		t.Errorf("widened root share holds %v", got)
	}
}

func TestRecordMarshalJSON_NoRootShareKeyOnChild(t *testing.T) {
	b, err := goldenRecord().MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["root_share"]; ok {
		t.Error("a record the root share didn't apply to carries root_share")
	}
}
