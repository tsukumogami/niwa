package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// With no role reason in the policy and no --grant-reason on the request, the
// reason seam returns none for every authority of the resolved grant.
func TestGrantReasonsSeamReturnsNone(t *testing.T) {
	ceiling := []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease}
	policy := authority.Policy{BaseCeiling: &ceiling, Roles: map[string][]authority.Authority{"coordinator": {authority.MergePR, authority.CloseIssue}}}
	req := authority.Request{Grants: []authority.Authority{authority.CutRelease}, Roles: []string{"coordinator"}}
	resolved, err := authority.Resolve(policy, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.Grant) != 3 {
		t.Fatalf("resolved grant = %+v, want three entries", resolved.Grant)
	}
	got := grantReasons(policy, req, resolved.Grant)
	if len(got) != len(resolved.Grant) {
		t.Fatalf("seam answered %d authorities, want %d", len(got), len(resolved.Grant))
	}
	for _, g := range resolved.Grant {
		r, ok := got[g.Authority]
		if !ok {
			t.Errorf("seam has no answer for %s", g.Authority)
			continue
		}
		if r.SourceText() != string(authority.ReasonNone) || r.ReasonText() != "" {
			t.Errorf("%s: reason %+v, want none with an empty reason", g.Authority, r)
		}
	}
}

// A dispatch record carries the seam's answer on every grant entry, and show
// reports it in JSON and text without changing what is held.
func TestDispatchRecordCarriesSeamReasons(t *testing.T) {
	w := newShowWorkspace(t, "")
	inst := w.instance(t, "ws+one")
	base := showRecord("", authority.Supervised, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue)
	auth := &dispatchAuthority{parentSrc: authority.ParentSourceNone, reasons: grantReasons(authority.Policy{}, authority.Request{}, base.Grant)}
	rec := stampDispatchRecord(base, auth, showDispatchA, showSessionA)
	if got, want := authority.HeldAuthorities(rec.Grant), authority.HeldAuthorities(base.Grant); len(got) != len(want) {
		t.Fatalf("held %v, want %v", got, want)
	}
	writeShowRecord(t, inst, rec)

	out := runAuthorityCmd(t, inst, "show", "--json").mustSucceed(t)
	for _, e := range jsonGrantEntries(t, out.stdout) {
		if e["reason"] != "" || e["reason_source"] != "none" {
			t.Errorf("show --json entry %v, want reason \"\" and reason_source none", e)
		}
	}
	text := runAuthorityCmd(t, inst, "show").mustSucceed(t).stdout
	if want := "grant: merge-pr (dispatch), close-issue (dispatch)\nreason merge-pr: not given (none)\nreason close-issue: not given (none)\n"; !strings.Contains(text, want) {
		t.Errorf("show text lacks\n%s\nin\n%s", want, text)
	}
}

// check resolves reasons live from the record: a reason stored as given on
// the dispatch stays, while a role reason is read from the policy as it
// stands now, which gives none, so a stale stored role reason isn't carried.
// show prints the record as stored.
func TestCheckResolvesGrantReasonsLive(t *testing.T) {
	w := newShowWorkspace(t, policyBefore)
	inst := w.instance(t, "ws-c")
	rec := coordinatorRecord(dispatchC, "", authority.ParentSourceNone, authority.MergePR)
	rec.Grant = authority.WithReasons(rec.Grant, map[authority.Authority]authority.GrantReason{
		authority.MergePR:    {Text: "lands reviewed pull requests", Source: authority.ReasonDispatch},
		authority.CloseIssue: {Text: "a reason the role no longer gives", Source: authority.ReasonRole},
	})
	writeShowRecord(t, inst, rec)
	writeEntry(t, w.root, dispatchC, "ws-c", noLink, noLink)
	checkMapping(t, w.root, sessionC, inst, "dispatch", dispatchC)

	out := runAuthorityCmd(t, inst, "check", "--json", "--session", sessionC, "-C", inst).mustSucceed(t)
	got := jsonGrantEntries(t, out.stdout)
	want := []map[string]any{
		{"authority": "merge-pr", "sources": []any{"dispatch", "role:coordinator"}, "reason": "lands reviewed pull requests", "reason_source": "dispatch"},
		{"authority": "close-issue", "sources": []any{"role:coordinator"}, "reason": "", "reason_source": "none"},
	}
	if len(got) != len(want) {
		t.Fatalf("check grant = %v, want %v", got, want)
	}
	for i := range want {
		for k, v := range want[i] {
			if k == "sources" {
				continue
			}
			if got[i][k] != v {
				t.Errorf("check entry %d %s = %v, want %v", i, k, got[i][k], v)
			}
		}
	}
	text := runAuthorityCmd(t, inst, "check", "--session", sessionC, "-C", inst).mustSucceed(t).stdout
	if want := "reason merge-pr: \"lands reviewed pull requests\" (dispatch)\nreason close-issue: not given (none)\n"; !strings.Contains(text, want) {
		t.Errorf("check text lacks\n%s\nin\n%s", want, text)
	}
	shown := runAuthorityCmd(t, inst, "show").mustSucceed(t).stdout
	if want := "reason close-issue: \"a reason the role no longer gives\" (role)\n"; !strings.Contains(shown, want) {
		t.Errorf("show text lacks the stored reason %q:\n%s", want, shown)
	}
}

func jsonGrantEntries(t *testing.T, s string) []map[string]any {
	t.Helper()
	var d struct {
		Grant []map[string]any `json:"grant"`
	}
	if err := json.Unmarshal([]byte(s), &d); err != nil {
		t.Fatalf("%v\n%s", err, s)
	}
	return d.Grant
}
