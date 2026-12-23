package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// removalCaller is one entry of removalCallers: whether the caller asks the
// pre-removal gate before it removes anything, and why.
type removalCaller struct {
	gated bool
	why   string
}

// removalCallers names every non-test function in this package that calls a
// removal isRemovalCall matches, as "<file>:<function>".
//
// A new removal path has to be added here on purpose, which is the moment to
// decide whether it asks the pre-removal gate. Each entry says which way it
// went and why.
var removalCallers = map[string]removalCaller{
	// Gated: niwa removes these on its own judgment that nothing needs them,
	// so the workspace's command gets the last word.
	"pass_act.go:actReap": {true,
		"the reap removes a unit in place, after the flip, after asking the gate: with step reap and the instance's mapped session ids for a mapped unit, with step reap-backstop and no session ids for an unmapped dispatch instance the backstop found, with the step reapOneUnit is given (retire) for one named unit; a unit on its mark treats a refusal as a disagreement with the mark"},
	// Ungated: it finishes a directory a removal already began that holds
	// nothing but an empty .niwa/, so no work is judged and none can be lost.
	"pass_act.go:finishLeftover": {false,
		"the reap finishes a half-removed directory holding only an empty .niwa/ (the marker and every entry already gone), under its lock; nothing is judged, nothing a person made is there to remove"},
	"watch.go:discardStagedRecord": {true,
		"a pass's discard of a staged review asks with step watch-discard before it destroys the instance; a kept review keeps its instance and its record"},
	"watch.go:discardDecidedDraft": {true,
		"niwa watch's discard of a draft its decider discarded asks with step watch-discard; a kept draft keeps its instance and its record"},
	"watch_discard.go:discardWhy": {true,
		"niwa watch discard asks with step watch-discard after the instance lock and before it stops or removes the session or destroys the instance; the removal rule is asked after the gate and before removeSession too; a review or document session kept before removeSession keeps its session, instance and record; one kept after it (by the rule asked again, or a document's recorded or unreadable decision) keeps its instance and record, its session already stopped and removed"},
	"destroy.go:runDestroyInstance": {true,
		"niwa destroy asks through refuseStillNeeded with step destroy before any prompt; --force overrides a refusal and names it"},
	"reset.go:runReset": {true,
		"an unforced niwa reset asks through checkReset with step destroy, as niwa destroy does, since it deletes the same directory; --force doesn't ask"},
	"destroy.go:runDestroyWorkspace": {true,
		"niwa destroy --workspace asks through destroyPreflight with step destroy-workspace for every instance before the confirmation"},
	"cleanup.go:cleanupInstance": {true,
		"niwa cleanup asks the gate with step destroy, as niwa destroy does, before it removes the session's instance; a refusal keeps everything"},

	"reap_worktrees.go:sweepHookWorktreesIn": {true,
		"the worktree sweep asks with step worktree-sweep and the worktree's recorded Claude session id before it removes an unchanged hook-made worktree"},

	// Deliberately ungated.
	"destroy.go:runDestroyEmptyWorkspace": {false,
		"niwa destroy --workspace on a workspace with no instances: there is no instance path to ask about"},
	"dispatch.go:runDispatch": {false,
		"the rollback after a failed dispatch removes the instance this same call created, which no session has used"},
	"resume.go:runResume": {false,
		"the rollback after a failed resume launch removes only an instance this same call restored, before the session started in it"},
	"watch.go:stageReview": {false,
		"the rollback after a failed watch launch removes the review instance this same call created"},
	"watch_documents.go:Stage": {false,
		"the rollback after a failed document launch removes the instance this same call created"},
	"session_lifecycle_cmd.go:destroyOneWorktree": {false,
		"niwa session destroy / niwa worktree destroy on a named worktree: a person names the target"},
	"worktree_destroy_resolve.go:destroySessionWorktrees": {false,
		"niwa session destroy / niwa worktree destroy on a named session: a person names the target, and each worktree keeps its own dirty and lock guards"},
	"session_from_hook_cmd.go:teardownHookSession": {false,
		"WorktreeRemove and SubagentStop: the agent that owns the worktree is leaving it, and the dirty guard stays armed"},
	"session_from_hook_cmd.go:reconcileFailedHookCreate": {false,
		"the rollback after a failed hook worktree create, under the same dirty guard"},
	"instance_from_hook.go:destroyInstanceWarningTo": {false,
		"the production body of destroyInstanceFunc; whether to ask is its callers' decision, each listed here"},
}

// TestRemovalCallers_EveryCallerIsAccountedFor fails when a non-test function
// in this package calls a removal isRemovalCall matches and isn't named in
// removalCallers, when a named one no longer does, or when one marked gated
// no longer reaches the gate.
func TestRemovalCallers_EveryCallerIsAccountedFor(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	// The first removal and the first gate ask in each function, by position,
	// so a gated entry is held to asking before it removes.
	found := map[string]token.Pos{}
	asks := map[string]token.Pos{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				key := name + ":" + fn.Name.Name
				if isRemovalCall(call.Fun) {
					if p, ok := found[key]; !ok || call.Pos() < p {
						found[key] = call.Pos()
					}
				}
				if isGateCall(call.Fun) {
					if p, ok := asks[key]; !ok || call.Pos() < p {
						asks[key] = call.Pos()
					}
				}
				return true
			})
		}
	}

	var unlisted, stale []string
	for k := range found {
		if _, ok := removalCallers[k]; !ok {
			unlisted = append(unlisted, k)
		}
	}
	for k := range removalCallers {
		if _, ok := found[k]; !ok {
			stale = append(stale, k)
		}
	}
	var ungated, unmarked []string
	for k, c := range removalCallers {
		removal, removes := found[k]
		ask, asked := asks[k]
		switch {
		case !removes:
		case c.gated && (!asked || ask > removal):
			ungated = append(ungated, k)
		case !c.gated && asked:
			unmarked = append(unmarked, k)
		}
	}
	sort.Strings(unlisted)
	sort.Strings(stale)
	sort.Strings(ungated)
	sort.Strings(unmarked)
	if len(unlisted) > 0 {
		t.Errorf("removal callers not in removalCallers (decide whether each asks the pre-removal gate, then list it): %v", unlisted)
	}
	if len(stale) > 0 {
		t.Errorf("removalCallers names functions that no longer remove anything: %v", stale)
	}
	if len(ungated) > 0 {
		t.Errorf("removalCallers marks these gated, but they no longer ask the gate before they remove: %v", ungated)
	}
	if len(unmarked) > 0 {
		t.Errorf("removalCallers marks these ungated, but they ask the gate (mark them gated): %v", unmarked)
	}
}

// isGateCall reports whether fun asks the pre-removal gate: a removalGate's
// ask, check, askEnded or checkEnded, called on a value or field named gate, or destroy's preflight,
// which asks it for every instance, called directly or through the check
// destroy and reset share (refuseStillNeeded, and checkReset over it).
func isGateCall(fun ast.Expr) bool {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name == "destroyPreflight" || f.Name == "refuseStillNeeded" || f.Name == "checkReset"
	case *ast.SelectorExpr:
		switch f.Sel.Name {
		case "ask", "check", "askEnded", "checkEnded":
		default:
			return false
		}
		switch recv := f.X.(type) {
		case *ast.Ident:
			return recv.Name == "gate"
		case *ast.SelectorExpr:
			return recv.Sel.Name == "gate"
		}
	}
	return false
}

// isRemovalCall reports whether fun is destroyInstanceFunc,
// removeInstanceFunc (the reap's in-place removal of a unit),
// worktree.DestroySession or worktree.DestroySessionProving (the same removal,
// proving the session branch before it deletes it), or one of the workspace
// removals they and niwa destroy reach: workspace.DestroyInstance and
// workspace.DestroyWorkspace.
func isRemovalCall(fun ast.Expr) bool {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name == "destroyInstanceFunc" || f.Name == "removeInstanceFunc"
	case *ast.SelectorExpr:
		pkg, ok := f.X.(*ast.Ident)
		if !ok {
			return false
		}
		switch pkg.Name {
		case "worktree":
			return f.Sel.Name == "DestroySession" || f.Sel.Name == "DestroySessionProving"
		case "workspace":
			return f.Sel.Name == "DestroyInstance" || f.Sel.Name == "DestroyWorkspace"
		}
	}
	return false
}
