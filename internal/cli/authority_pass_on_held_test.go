package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// sessionW is the worker's session in the tests of a carrier that also holds
// what it passes on.
const sessionW = "b3b3b3b3-b3b3-4b3b-8b3b-b3b3b3b3b3b3"

// heldReads is every read of what the worker in inst holds: the held-now
// line of show, the grant line of the plain check, and the per-point
// document the gate's answer comes from.
type heldReads struct {
	show, check, decider, grant, doc string
}

func readHeld(t *testing.T, inst string) heldReads {
	t.Helper()
	line := func(text, prefix string) string {
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, prefix) {
				return strings.TrimPrefix(l, prefix)
			}
		}
		t.Fatalf("no %q line in\n%s", prefix, text)
		return ""
	}
	var out heldReads
	out.show = line(runAuthorityCmd(t, inst, "show").mustSucceed(t).stdout, "held now: ")
	out.check = line(runAuthorityCmd(t, inst, "check", "--session", sessionW, "-C", inst).mustSucceed(t).stdout, "grant: ")
	out.doc = runAuthorityCmd(t, inst, "check", "--json", "--session", sessionW, "-C", inst, "--point", "merge-pr").mustSucceed(t).stdout
	var doc struct {
		Grant []struct {
			Authority string   `json:"authority"`
			Sources   []string `json:"sources"`
		} `json:"grant"`
		Points []struct {
			Decider string `json:"decider"`
		} `json:"points"`
	}
	if err := json.Unmarshal([]byte(out.doc), &doc); err != nil {
		t.Fatalf("check printed no document: %v\n%s", err, out.doc)
	}
	for _, g := range doc.Grant {
		out.grant += g.Authority + "(" + strings.Join(g.Sources, ",") + ")"
	}
	if len(doc.Points) == 1 {
		out.decider = doc.Points[0].Decider
	}
	return out
}

// A worker holds merge-pr through its carrier's right to pass it on. The
// carrier then comes to hold merge-pr itself and keeps the right: the worker
// still holds it, and show, the plain check and the per-point check the gate
// uses say so alike. Taking the right away still takes the grant away.
func TestPassedGrantHoldsWhenTheCarrierAlsoHoldsTheAuthority(t *testing.T) {
	merge := []authority.Authority{authority.MergePR}
	const passed = "merge-pr (pass-on dispatcher)"
	for _, tc := range []struct {
		name        string
		carrierHeld []authority.Authority
		right       []authority.Authority
		holds       bool
	}{
		{"the carrier only passes it on", nil, merge, true},
		{"the carrier passes it on and holds it", merge, merge, true},
		{"the carrier holds it without the right", merge, nil, false},
		{"the carrier has neither", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newShowWorkspace(t, policyBefore)
			passOnDispatch(t, w, dispatchK, "ws-k", "", authority.SourceDispatch, tc.carrierHeld, tc.right...)
			passOnDispatch(t, w, dispatchW, "ws-w", dispatchK, authority.SourcePassOnDispatcher, merge)
			inst := filepath.Join(w.root, "ws-w")
			checkMapping(t, w.root, sessionW, inst, workspace.MappingOriginDispatch, dispatchW)

			got := readHeld(t, inst)
			wantText, wantGrant, wantDecider := "none", "", "person"
			if tc.holds {
				wantText, wantGrant, wantDecider = passed, "merge-pr(pass-on:dispatcher)", "session"
			}
			if got.show != wantText || got.check != wantText {
				t.Errorf("show reads held now %q and the plain check %q, want %q from both", got.show, got.check, wantText)
			}
			if got.grant != wantGrant || got.decider != wantDecider {
				t.Errorf("the per-point check grants %q with decider %q, want %q and %q\n%s", got.grant, got.decider, wantGrant, wantDecider, got.doc)
			}
		})
	}
}

// Both dispatchers of a child hold merge-pr, and the one its parent link
// names also has the right to pass it on: the child's passed grant holds. A
// right only the other dispatcher has is never the child's, so with that
// alone it holds nothing.
func TestPassedGrantHoldsWhenBothDispatchersHoldTheAuthority(t *testing.T) {
	merge := []authority.Authority{authority.MergePR}
	for _, tc := range []struct {
		name           string
		kRight, hRight []authority.Authority
		want           []string
	}{
		{"the parent has the right", merge, nil, []string{"merge-pr(pass-on:dispatcher)"}},
		{"only the calling session has the right", nil, merge, nil},
		{"neither has the right", nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newShowWorkspace(t, policyBefore)
			passOnDispatch(t, w, dispatchK, "ws-k", "", authority.SourceDispatch, merge, tc.kRight...)
			passOnDispatch(t, w, dispatchH, "ws-h", "", authority.SourceDispatch, merge, tc.hRight...)
			checkMapping(t, w.root, sessionH, filepath.Join(w.root, "ws-h"), workspace.MappingOriginDispatch, dispatchH)
			rec := showRecord(dispatchC, authority.Autonomous, authority.LayerWorkspace)
			rec.ParentDispatchID, rec.ParentDispatchSource = dispatchK, authority.ParentSourceAnchor
			rec.ParentSessionID = sessionH
			rec.Grant = []authority.GrantEntry{{Authority: authority.MergePR, Sources: []authority.Source{authority.SourcePassOnDispatcher}}}
			writeShowRecord(t, w.instance(t, "ws-c"), rec)
			writeCopy(t, w.root, rec)
			writeEntry(t, w.root, dispatchC, "ws-c", lineage.Link{ID: sessionH, Source: lineage.SourceHanded}, lineage.Link{ID: dispatchK, Source: lineage.SourceObserved})

			if got := grantSources(passOnResolver(t, w), rec); !sameStrings(got, tc.want) {
				t.Errorf("the child holds %v, want %v", got, tc.want)
			}
		})
	}
}

// A dispatcher that holds an authority and may pass it on gives it outright:
// an addition to its child is recorded with the dispatch source, as before,
// and its share still names what it holds and what it passes on.
func TestAdditionFromACarrierThatHoldsTheAuthorityIsADispatchGrant(t *testing.T) {
	merge := []authority.Authority{authority.MergePR}
	w := newShowWorkspace(t, policyBefore)
	passOnDispatch(t, w, dispatchK, "ws-k", "", authority.SourceDispatch, merge, authority.MergePR)
	worker := passOnDispatch(t, w, dispatchW, "ws-w", dispatchK, authority.SourceDispatch, nil)
	if got := authority.AdditionSources(merge, passOnResolver(t, w).DispatcherShare(worker)); len(got) != 0 {
		t.Errorf("the addition is recorded with sources %v, want the dispatch source", got)
	}
}
