package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestStoredFormatCharactersNeverReachTheJSON: a record edited to hold a
// reason with a bidirectional override (U+202E) and a tag character
// (U+E0041) still reads, and neither show --json nor check --json prints
// either character, raw or escaped; the rest of the reason comes through.
func TestStoredFormatCharactersNeverReachTheJSON(t *testing.T) {
	w := newShowWorkspace(t, checkPolicy)
	inst := w.instance(t, "ws-1")
	rec := showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR)
	rec.Grant[0].Reason = authority.GrantReason{Text: "lands\u202e reviewed\U000E0041 PRs", Source: authority.ReasonDispatch}
	writeShowRecord(t, inst, rec)
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)

	for name, args := range map[string][]string{
		"show":  {"show", "--json"},
		"check": {"check", "--json", "--session", showSessionA, "-C", inst},
	} {
		out := runAuthorityCmd(t, inst, args...).mustSucceed(t).stdout
		for _, bad := range []string{"\u202e", "\U000E0041", `\u202e`, `\U000E0041`, `\udb40`} {
			if strings.Contains(strings.ToLower(out), strings.ToLower(bad)) {
				t.Errorf("%s --json carries %q:\n%s", name, bad, out)
			}
		}
		var doc struct {
			Grant []struct {
				Reason       string `json:"reason"`
				ReasonSource string `json:"reason_source"`
			} `json:"grant"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Grant) != 1 {
			t.Fatalf("%s --json (%v):\n%s", name, err, out)
		}
		if doc.Grant[0].Reason != "lands reviewed PRs" || doc.Grant[0].ReasonSource != "dispatch" {
			t.Errorf("%s --json reason = %q (%s), want the cleaned reason", name, doc.Grant[0].Reason, doc.Grant[0].ReasonSource)
		}
	}
}
