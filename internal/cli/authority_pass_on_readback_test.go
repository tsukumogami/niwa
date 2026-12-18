package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// sessionA is the carrier's session in the read-back tests.
const sessionA = "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"

var mergeRight = []authority.PassOnEntry{{Authority: authority.MergePR, Since: "2026-12-16T00:00:00Z"}}

// passOnCarrier is a carrier A dispatched from the workspace root with an
// empty grant, bound to sessionA in instance ws-a. inInstance and inRoot say
// which copies of its record carry the pass-on right for merge-pr.
func passOnCarrier(t *testing.T, inInstance, inRoot bool) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, policyBefore)
	inst := w.instance(t, "ws-a")
	rec := showRecord(dispatchA, authority.Autonomous, authority.LayerWorkspace)
	if inInstance {
		rec.PassOn = mergeRight
	}
	writeShowRecord(t, inst, rec)
	root := showRecord(dispatchA, authority.Autonomous, authority.LayerWorkspace)
	if inRoot {
		root.PassOn = mergeRight
	}
	writeCopy(t, w.root, root)
	writeEntry(t, w.root, dispatchA, "ws-a", noLink, noLink)
	checkMapping(t, w.root, sessionA, inst, workspace.MappingOriginDispatch, dispatchA)
	return w, inst
}

// checkJSON runs check --json --point merge-pr for sessionA and decodes it.
func checkJSON(t *testing.T, inst string) (string, map[string]any) {
	t.Helper()
	r := runAuthorityCmd(t, inst, "check", "--json", "--session", sessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	var doc map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("check printed no document: %v\n%s", err, r.stdout)
	}
	return r.stdout, doc
}

func TestCheckReportsTheLivePassableSet(t *testing.T) {
	_, inst := passOnCarrier(t, true, true)
	out, doc := checkJSON(t, inst)
	if got, _ := json.Marshal(doc["pass_on"]); string(got) != `["merge-pr"]` {
		t.Errorf("pass_on = %s, want [\"merge-pr\"]\n%s", got, out)
	}
	if g, _ := doc["grant"].([]any); len(g) != 0 {
		t.Errorf("the carrier's grant isn't empty\n%s", out)
	}
	p := doc["points"].([]any)[0].(map[string]any)
	if p["may_pass_on"] != true || p["decider"] != "person" || p["author_exclusion"] != "on" || !strings.HasSuffix(p["source"].(string), "needs merge-pr") {
		t.Errorf("point = %v, want may_pass_on and the not-held answer", p)
	}

	text := runAuthorityCmd(t, inst, "check", "--session", sessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t).stdout
	if !strings.Contains(text, "grant: none\n") {
		t.Errorf("plain check shows a grant\n%s", text)
	}
	if !strings.Contains(text, "point merge-pr: may pass merge-pr on to the sessions it dispatches, and doesn't hold it\n") {
		t.Errorf("plain check has no pass-on line\n%s", text)
	}
}

// The check decides from the root copy, so a right written into the
// instance copy alone changes nothing: the answer is the one a carrier with
// no right anywhere gets, with no pass_on member.
func TestCheckReadsARightInTheInstanceCopyOnlyAsNone(t *testing.T) {
	_, plain := passOnCarrier(t, false, false)
	want, _ := checkJSON(t, plain)
	_, inst := passOnCarrier(t, true, false)
	out, _ := checkJSON(t, inst)
	if out != want {
		t.Errorf("check with the right in the instance copy only =\n%s\nwant the answer with no right\n%s", out, want)
	}
	if strings.Contains(out, "pass_on") {
		t.Errorf("a right in the instance copy only reads a pass_on member\n%s", out)
	}
	if strings.Contains(out, "may_pass_on") {
		t.Errorf("a point carries may_pass_on\n%s", out)
	}
	text := runAuthorityCmd(t, inst, "check", "--session", sessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t).stdout
	if strings.Contains(text, "may pass") {
		t.Errorf("plain check names a right that doesn't count\n%s", text)
	}
}

func TestCheckWithoutTheRightHasNoPassOnMember(t *testing.T) {
	_, inst := passOnCarrier(t, false, false)
	out, _ := checkJSON(t, inst)
	if strings.Contains(out, "pass_on") {
		t.Errorf("a session with no right reads a pass_on member\n%s", out)
	}
}

func TestShowPrintsMayPassOnApartFromTheGrant(t *testing.T) {
	_, inst := passOnCarrier(t, true, true)
	text := runAuthorityCmd(t, inst, "show").mustSucceed(t).stdout
	if !strings.Contains(text, "grant: none\n") || !strings.Contains(text, "\nMay pass on: merge-pr\n") {
		t.Errorf("show reads\n%s\nwant an empty grant and a May pass on line", text)
	}
	if strings.Contains(text, "held now") {
		t.Errorf("show printed a held-now line for a record with no change or pass-on entry\n%s", text)
	}
	out := runAuthorityCmd(t, inst, "show", "--json").mustSucceed(t).stdout
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(doc["may_pass_on"]); string(got) != `["merge-pr"]` {
		t.Errorf("may_pass_on = %s\n%s", got, out)
	}
}

func TestShowLeavesOutMayPassOnWithoutALiveRight(t *testing.T) {
	t.Run("instance copy only", func(t *testing.T) {
		_, inst := passOnCarrier(t, true, false)
		text := runAuthorityCmd(t, inst, "show").mustSucceed(t).stdout
		if strings.Contains(text, "May pass on") {
			t.Errorf("show names a right that doesn't count\n%s", text)
		}
		out := runAuthorityCmd(t, inst, "show", "--json").mustSucceed(t).stdout
		if !strings.Contains(out, `"may_pass_on": []`) {
			t.Errorf("show --json lacks an empty may_pass_on\n%s", out)
		}
	})
	t.Run("no right", func(t *testing.T) {
		_, inst := passOnCarrier(t, false, false)
		text := runAuthorityCmd(t, inst, "show").mustSucceed(t).stdout
		if strings.Contains(text, "May pass on") {
			t.Errorf("show has a May pass on line\n%s", text)
		}
		out := runAuthorityCmd(t, inst, "show", "--json").mustSucceed(t).stdout
		rec, _, err := workspace.ReadAuthorityRecord(inst)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := rec.MarshalJSON()
		if out != string(want)+"\n" {
			t.Errorf("show --json differs from the record document\n%s\nwant\n%s", out, want)
		}
	})
}

// A worker B the carrier A dispatched with --grant merge-pr, its entry
// sourced pass-on:dispatcher, reads a held-now line from show though nobody
// changed it, and the line drops merge-pr once A's root copy loses the right.
func TestShowHeldNowFollowsTheCarriersRight(t *testing.T) {
	w, _ := passOnCarrier(t, true, true)
	inst := w.instance(t, "ws-b")
	b := showRecord(dispatchB, authority.Autonomous, authority.LayerWorkspace)
	b.ParentDispatchID, b.ParentDispatchSource = dispatchA, authority.ParentSourceCwd
	b.Grant = []authority.GrantEntry{{Authority: authority.MergePR, Sources: []authority.Source{authority.SourcePassOnDispatcher}}}
	writeShowRecord(t, inst, b)
	writeCopy(t, w.root, b)
	writeEntry(t, w.root, dispatchB, "ws-b", noLink, lineage.Link{ID: dispatchA, Source: lineage.SourceObserved})

	text := runAuthorityCmd(t, inst, "show").mustSucceed(t).stdout
	if !strings.Contains(text, "\nheld now: merge-pr (pass-on dispatcher)\n") {
		t.Errorf("show reads\n%s\nwant a held-now line holding merge-pr", text)
	}

	a := showRecord(dispatchA, authority.Autonomous, authority.LayerWorkspace)
	writeCopy(t, w.root, a)
	text = runAuthorityCmd(t, inst, "show").mustSucceed(t).stdout
	if !strings.Contains(text, "\nheld now: none\n") {
		t.Errorf("show reads\n%s\nwant held now: none once the carrier lost the right", text)
	}
}
