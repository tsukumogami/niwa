package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// checkGatePoint is one point of a check --json answer with the gate
// operations listed under it.
type checkGatePoint struct {
	authority.CheckPoint
	Operations *[]authority.CheckOperation `json:"operations"`
}

// gateTableWorkspace is a workspace declaring checkPolicy and the [gate]
// table gateTable ("" for none), with showSessionA bound to a record holding
// merge-pr and close-issue at autonomous.
func gateTableWorkspace(t *testing.T, gateTable string) string {
	t.Helper()
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+gateTable)
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue))
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	return inst
}

// checkGateAnswer runs check --json for the points and returns the document's
// gate_table member and its points.
func checkGateAnswer(t *testing.T, inst string, points ...string) (string, []checkGatePoint) {
	t.Helper()
	args := []string{"check", "--json", "--session", showSessionA, "-C", inst}
	for _, p := range points {
		args = append(args, "--point", p)
	}
	r := runAuthorityCmd(t, inst, args...).mustSucceed(t)
	var doc struct {
		GateTable string           `json:"gate_table"`
		Points    []checkGatePoint `json:"points"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if len(doc.Points) != len(points) {
		t.Fatalf("%d points for %d asked:\n%s", len(doc.Points), len(points), r.stdout)
	}
	return doc.GateTable, doc.Points
}

func operations(t *testing.T, p checkGatePoint) []authority.CheckOperation {
	t.Helper()
	if p.Operations == nil {
		t.Fatalf("point %s lists no operations", p.Point)
	}
	return *p.Operations
}

// A point with one operation denied keeps its decider and lists the denied
// one as refused, with the reason the gate gives when it refuses it.
func TestCheckListsAPartlyDeniedPoint(t *testing.T) {
	inst := gateTableWorkspace(t, "\n[gate.operations]\nissue-close = \"deny\"\n")
	table, points := checkGateAnswer(t, inst, "close-issue", "merge-pr")
	if table != "" {
		t.Errorf("gate_table = %q for a table that reads", table)
	}
	closeIssue := points[0]
	if closeIssue.Refused || closeIssue.Decider != "session" || closeIssue.AuthorExclusion != "off" || closeIssue.Source != "workspace" {
		t.Errorf("a partly denied point lost its answer: %+v", closeIssue.CheckPoint)
	}
	reason := gate.FixedReason(shellops.IssueClose, gate.Deny)
	want := []authority.CheckOperation{
		{Operation: "pr-close", Decider: "session"},
		{Operation: "issue-close", Refused: true, Source: "[gate.operations] issue-close", Reason: reason},
	}
	if got := operations(t, closeIssue); !slices.Equal(got, want) {
		t.Errorf("close-issue operations = %+v, want %+v", got, want)
	}
	if got := operations(t, points[1]); !slices.Equal(got, []authority.CheckOperation{{Operation: "pr-merge", Decider: "session"}}) {
		t.Errorf("merge-pr operations = %+v", got)
	}

	// The gate refuses the issue close in the same words and lets the pull
	// request close through, as the point's decider says.
	doc := bash(t, inst, showSessionA, "gh issue close 34", "bypassPermissions")
	wantVerdict(t, "issue close", doc, gate.VerdictDeny)
	if doc.Reason != reason {
		t.Errorf("the gate refuses an issue close with %q, check says %q", doc.Reason, reason)
	}
	wantVerdict(t, "pr close", bash(t, inst, showSessionA, "gh pr close 12", "bypassPermissions"), gate.VerdictNone)

	r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "close-issue").mustSucceed(t)
	if want := "point close-issue: decider session, author exclusion off (workspace); refused issue-close (" + reason + ")"; !hasLine(r.stdout, want) {
		t.Errorf("plain answer lacks %q:\n%s", want, r.stdout)
	}
}

// A point whose every operation is denied reads as refused, and the reason
// check gives for the operation is the one the gate hook prints for it.
func TestCheckListsAFullyDeniedPoint(t *testing.T) {
	inst := gateTableWorkspace(t, "\n[gate.operations]\npr-merge = \"deny\"\n")
	_, points := checkGateAnswer(t, inst, "merge-pr", "merge")
	reason := gate.FixedReason(shellops.PRMerge, gate.Deny)
	for _, p := range points {
		want := authority.CheckPoint{Point: p.Point, Decider: "person", AuthorExclusion: "on", Source: reason, Refused: true}
		if p.CheckPoint != want {
			t.Errorf("point %s = %+v, want %+v", p.Point, p.CheckPoint, want)
		}
		ops := operations(t, p)
		if len(ops) != 1 || ops[0] != (authority.CheckOperation{Operation: "pr-merge", Refused: true, Source: "[gate.operations] pr-merge", Reason: reason}) {
			t.Errorf("point %s operations = %+v", p.Point, ops)
		}
	}
	doc := bash(t, inst, showSessionA, "gh pr merge 12 --squash", "bypassPermissions")
	wantVerdict(t, "merge", doc, gate.VerdictDeny)
	if doc.Reason != reason {
		t.Errorf("the gate refuses a merge with %q, check says %q", doc.Reason, reason)
	}
	r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	if want := "point merge-pr: refused, decider person, author exclusion on (" + reason + ")"; !hasLine(r.stdout, want) {
		t.Errorf("plain answer lacks %q:\n%s", want, r.stdout)
	}
}

// With no [gate] table the floor stands: every point lists its operations
// and none is denied, and the plain answer is the one before operations
// were listed.
func TestCheckWithNoGateTableListsNoDenies(t *testing.T) {
	inst := gateTableWorkspace(t, "")
	table, points := checkGateAnswer(t, inst, "merge-pr", "close-issue", "cut-release", "teardown")
	if table != "" {
		t.Errorf("gate_table = %q", table)
	}
	want := map[string][]string{
		"merge-pr":    {"pr-merge"},
		"close-issue": {"pr-close", "issue-close"},
		"cut-release": {"release-create", "release-workflow", "tag-push"},
	}
	for _, p := range points {
		if p.Refused {
			t.Errorf("point %s refused with no table", p.Point)
		}
		if p.Point == "teardown" {
			if p.Operations != nil {
				t.Errorf("teardown names no authority but lists %+v", *p.Operations)
			}
			continue
		}
		var names []string
		for _, op := range operations(t, p) {
			if op.Refused {
				t.Errorf("point %s: %s refused with no table", p.Point, op.Operation)
			}
			names = append(names, op.Operation)
		}
		if !slices.Equal(names, want[p.Point]) {
			t.Errorf("point %s lists %v, want %v", p.Point, names, want[p.Point])
		}
	}
	r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	if strings.Contains(r.stdout, "refused") || strings.Contains(r.stdout, "gate table") {
		t.Errorf("plain answer with no table changed:\n%s", r.stdout)
	}
}

// A [gate] table that can't be read leaves the answer as it was and says so.
func TestCheckWithAnInvalidGateTableAnswersAsBefore(t *testing.T) {
	inst := gateTableWorkspace(t, "\n[gate.operations]\npr-merge = \"sometimes\"\n")
	table, points := checkGateAnswer(t, inst, "merge-pr")
	if table != authority.GateTableUnreadable {
		t.Errorf("gate_table = %q, want %q", table, authority.GateTableUnreadable)
	}
	if want := (authority.CheckPoint{Point: "merge-pr", Decider: "session", AuthorExclusion: "off", Source: "workspace"}); points[0].CheckPoint != want || points[0].Operations != nil {
		t.Errorf("point = %+v (operations %v), want %+v and none", points[0].CheckPoint, points[0].Operations, want)
	}
	r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	if !hasLine(r.stdout, "gate table: unreadable, so no operation is listed") {
		t.Errorf("plain answer doesn't say the table couldn't be read:\n%s", r.stdout)
	}
	if !hasLine(r.stdout, "point merge-pr: decider session, author exclusion off (workspace)") {
		t.Errorf("plain answer's point changed:\n%s", r.stdout)
	}
}
