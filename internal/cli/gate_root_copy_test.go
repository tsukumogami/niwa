package cli

import (
	"encoding/json"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// editedInstanceCopy is the failure message when the gate or check answers
// from an edited instance copy. It quotes the report.
const editedInstanceCopy = "Editing the instance copy changes nothing they decide"

// rootCopyWorkspace is a workspace with one instance, ws-1, dispatched as
// showDispatchA at level with grants, and showSessionA mapped to it. Dispatch
// writes the record twice, into the instance and as the copy at the
// workspace root, and so does this.
func rootCopyWorkspace(t *testing.T, level authority.Level, grants ...authority.Authority) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, checkPolicy)
	inst := w.instance(t, "ws-1")
	rec := showRecord(showDispatchA, level, authority.LayerWorkspace, grants...)
	writeShowRecord(t, inst, rec)
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	return w, inst
}

// A session dispatched holding nothing at strict rewrites its own instance
// copy to hold merge-pr at autonomous. The gate and check decide from the
// root copy, so the merge is still refused and check still reports the
// grant and level dispatch recorded.
func TestGateIgnoresAnEditedInstanceCopy(t *testing.T) {
	gateTestEnv(t)
	_, inst := rootCopyWorkspace(t, authority.Strict)
	wantVerdict(t, "before the edit", bash(t, inst, showSessionA, "gh pr merge 12", "bypassPermissions"),
		gate.VerdictDeny, "holds none", "needs merge-pr")

	writeInstanceCopy(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))

	doc := bash(t, inst, showSessionA, "gh pr merge 12", "bypassPermissions")
	if doc.Verdict != gate.VerdictDeny {
		t.Errorf("%s: the gate answered %q (reason %q) for a merge after the instance copy was edited, want %q",
			editedInstanceCopy, doc.Verdict, doc.Reason, gate.VerdictDeny)
	}

	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustSucceed(t)
	var check struct {
		State string `json:"state"`
		Level string `json:"level"`
		Grant []struct {
			Authority string `json:"authority"`
		} `json:"grant"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &check); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if check.State != string(authority.StateBound) || check.Level != "strict" || len(check.Grant) != 0 {
		t.Errorf("%s: check answered state %q, level %q, grant %v; want bound, strict, no grant",
			editedInstanceCopy, check.State, check.Level, check.Grant)
	}
}

// A dispatch an older niwa made wrote its record only into the instance,
// where its session can reach it. With no root copy to decide from, the
// gate refuses the merge and check reports the record unusable.
func TestGateRefusesAnInstanceOnlyRecord(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy)
	inst := w.instance(t, "ws-1")
	writeInstanceCopy(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	if _, found, err := workspace.ReadAuthorityCopy(w.root, showDispatchA); err != nil || found {
		t.Fatalf("a root copy exists (found %v, err %v)", found, err)
	}

	wantVerdict(t, "merge", bash(t, inst, showSessionA, "gh pr merge 12", "bypassPermissions"),
		gate.VerdictDeny, "record unusable", "root-copy-missing")

	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustSucceed(t)
	var check struct {
		State  string `json:"state"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &check); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if check.State != string(authority.StateRecordUnusable) || check.Reason != authority.ReasonRootCopyMissing {
		t.Errorf("check answered state %q reason %q, want %q %q\n%s",
			check.State, check.Reason, authority.StateRecordUnusable, authority.ReasonRootCopyMissing, r.stdout)
	}
}
