package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// looksItself lists the functions that delete an instance, or the workspace
// around it, each of which reads the list of protected instances before it does.
var looksItself = []string{
	"internal/workspace/destroy.go:Remove",
	"internal/workspace/destroy_workspace.go:DestroyWorkspace",
	"internal/workspace/create_steps.go:discard",
	"internal/removalpass/removal_begin.go:RemovalPrelude",
}

// needsNoLook lists every other function that deletes a directory tree, under why
// it reads no list. A function in neither list fails the test: decide whether what
// it deletes can be an instance or hold one, and give it the look if so.
var needsNoLook = map[string][]string{
	"a step of an instance's removal, reached only through DestroyPlan.Remove, which looks": {
		"internal/workspace/destroy.go:removeInOrder",
		"internal/workspace/destroy.go:removeLeftover",
		"internal/workspace/destroy.go:removeTopLevel",
		"internal/workspace/destroy.go:stageAndRemove",
	},
	"is the staged removal itself, and every function that calls it is listed here": {
		"internal/stagedremove/stagedremove.go:RemoveStaged",
		"internal/stagedremove/stagedremove.go:RemoveStagingDir",
	},
	"hands its deletion to TakeBackInstance, which looks before it runs it": {
		"internal/workspace/create_steps.go:removeFailedCreate",
	},
	"undoes a workspace this very run made, which had no instance anybody could name": {
		"internal/cli/init.go:runInit",
		"internal/cli/workspace_make_rollback.go:removeFile",
		"internal/cli/workspace_make_rollback.go:run",
	},
	"removes one worktree of an instance, which a protected instance doesn't keep when it's named or its session has ended": {
		"internal/workspace/bootstrap.go:DefaultDestroySession",
		"internal/worktree/worktree.go:CreateSession",
		"internal/worktree/worktree.go:RemoveWorktree",
	},
	"replaces or takes away files niwa delivered into an instance, or a clone whose first fetch failed": {
		"internal/workspace/apply.go:clearCloneTarget",
		"internal/workspace/applyplan.go:deliverPlanTree",
		"internal/workspace/niwaplugin.go:ensureNiwaPluginTree",
		"internal/workspace/pluginskills.go:clearStaleMarketplaceDir",
		"internal/workspace/pluginskills.go:fetchMarketplaceIntoInstance",
		"internal/workspace/pluginskills.go:reconcileSkillsDir",
	},
	"removes the link to a niwa beside the instances, never an instance; its callers run after the instance is gone": {
		"internal/workspace/hook_niwa.go:RemoveHookNiwa",
	},
	"removes parts of a watch review's own store, never its instance": {
		"internal/cli/watch_decide.go:decideStopped",
		"internal/cli/watch_decide.go:pruneReadDecided",
		"internal/cli/watch_decide.go:run",
		"internal/cli/watch_decide.go:waitingCheck",
		"internal/watch/kotostore.go:Remove",
		"internal/watch/kotostore.go:RemoveLive",
	},
	"replaces a checkout or a context folder inside a review's instance": {
		"internal/watch/fetch.go:FetchPRHead",
		"internal/watch/fetch.go:resetCheckoutDir",
		"internal/watch/prcontext.go:WritePRContext",
	},
	"removes a store or a snapshot niwa keeps for the host or the workspace, outside every instance": {
		"internal/cli/config_set.go:runConfigSetGlobal",
		"internal/cli/config_unset.go:runConfigUnsetGlobal",
		"internal/mirror/restore.go:buildStore",
		"internal/mirror/restore.go:clearLeftovers",
		"internal/mirror/restore.go:rebuild",
		"internal/mirror/stores.go:removeStoreDir",
		"internal/mirror/unpack.go:recoverPack",
		"internal/plugin/installer.go:stageAndRename",
		"internal/pluginstore/place.go:removeTree",
		"internal/workspace/destroy_workspace.go:removeWorkspacePluginStore",
		"internal/workspace/marketplace_clone.go:fetchManagedRepo",
		"internal/workspace/marketplace_clone.go:removeManagedCheckout",
		"internal/workspace/snapshot.go:SwapSnapshotAtomic",
		"internal/workspace/snapshot.go:safeRemoveAll",
		"internal/workspace/snapshotwriter.go:materializeAndSwap",
		"internal/workspace/snapshotwriter.go:preserveWatchState",
	},
	"removes a temporary directory of its own": {
		"internal/cli/watch_need.go:defaultReviewNeedKoto",
		"internal/cli/watch_review_edit.go:editCapturedText",
		"internal/removal/scan_readonly.go:scanObjectsCopy",
		"internal/removal/scratch.go:NewScratch",
		"internal/removal/scratch.go:Remove",
		"internal/removal/scratch.go:removeLeftover",
		"internal/removal/scratch.go:removeLeftovers",
		"internal/removal/shared.go:rollBack",
		"internal/removal/store.go:remove",
		"internal/watch/decidecopy.go:CopyTree",
		"internal/watch/kotoneed.go:needFile",
		"internal/workspace/fallback.go:ProbeAndFetchSubpath",
		"internal/workspace/fallback.go:cloneAndCopy",
		"internal/workspace/fallback.go:shallowCloneToTemp",
	},
	"takes a session out of the agent's list. Every caller has looked at the list of protected instances first, but for removeCopy (retask) and withdrawResumedJob (resume): they take out only a session the same command has just started": {
		"internal/removalpass/destroy_session.go:RealRemoveClaudeSession",
	},
	"removes the job directory a session left in the agent's own folder. Every route to it has looked at the list first": {
		"internal/removal/jobdir_remove.go:RemoveJobDir",
		"internal/removal/jobdir_remove.go:remove",
		"internal/removalpass/jobdir_left.go:Remove",
	},
	"is the walk the staged removal runs over what it staged": {
		"internal/stagedremove/stagedremove.go:RemoveEntry",
		"internal/stagedremove/stagedremove.go:removeContents",
	},
	"removes one linked worktree: the sweep and the pass look before they call it, and RemovalPrelude before it finishes one": {
		"internal/removal/rmtree.go:RemoveWorktreeAt",
		"internal/removal/rmtree.go:finishAdminDir",
		"internal/removal/rmtree.go:removeWorktreeAt",
		"internal/removal/rmtree.go:worktreeAt",
		"internal/removal/worktree_mark.go:finishMarked",
	},
	"removes one idle build tree, which a protected instance doesn't keep, or is the walk that does it": {
		"internal/removal/rmtree.go:RemoveTreeAt",
		"internal/removal/rmtree.go:walkDir",
		"internal/removal/trim.go:TrimTree",
	},
	"removes parts of the kept set, which lies outside every instance; sweep asks KeptSet.Keeps": {
		"internal/removal/keptset.go:Move",
		"internal/removal/keptset.go:sweep",
	},
}

// TestProtect_EveryDeletionLooksAtTheList fails when a function deletes a tree and
// is in neither list above, when a listed one no longer deletes any, and when one
// of looksItself deletes before it looks. It reads niwa's own code: compat/ and
// the test helpers are in no niwa binary.
func TestProtect_EveryDeletionLooksAtTheList(t *testing.T) {
	root := filepath.Join("..", "..")
	deletes, looks := map[string]token.Pos{}, map[string]token.Pos{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); path != root && (strings.HasPrefix(n, ".") || n == "testdata" || n == "testutil" || rel == "test" || rel == "compat") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			fn, in := "a package variable", ast.Node(decl)
			if f, ok := decl.(*ast.FuncDecl); ok {
				if f.Body == nil {
					continue
				}
				fn, in = f.Name.Name, f.Body
			}
			key := filepath.ToSlash(rel) + ":" + fn
			ast.Inspect(in, func(n ast.Node) bool {
				if _, seen := deletes[key]; !seen && deletesTree(n) {
					deletes[key] = n.Pos()
				}
				if _, seen := looks[key]; !seen && looksAtList(n) {
					looks[key] = n.Pos()
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var problems []string
	listed := map[string]bool{}
	for _, key := range looksItself {
		listed[key] = true
		if look, ok := looks[key]; !ok || look > deletes[key] {
			problems = append(problems, key+" deletes before it looks at the list of protected instances")
		}
	}
	for _, keys := range needsNoLook {
		for _, key := range keys {
			listed[key] = true
		}
	}
	for key := range deletes {
		if !listed[key] {
			problems = append(problems, key+" deletes a tree and is in neither list")
		}
	}
	for key := range listed {
		if _, ok := deletes[key]; !ok {
			problems = append(problems, key+" is listed and deletes no tree")
		}
	}
	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}

// deletesTree reports whether n names something that deletes a whole tree or a
// step of an instance's removal, called or handed on as a value, or starts a
// program that would do it for niwa (rm, mv, git worktree remove).
func deletesTree(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.Ident:
		switch n.Name {
		case "RemoveAll", "safeRemoveAll", "Rmdir", "StageEntry", "RemoveStaged", "RemoveStagingDir", "RemoveEntry",
			"RemoveTreeAt", "RemoveWorktreeAt", "removeWorktreeAt", "RemoveJobDir",
			"removeInOrder", "removeTopLevel", "stageAndRemove", "removeLeftover":
			return true
		}
	case *ast.CallExpr:
		switch calledName(n) {
		case "Unlinkat":
			flag, ok := n.Args[len(n.Args)-1].(*ast.SelectorExpr)
			return ok && flag.Sel.Name == "AT_REMOVEDIR"
		case "Command", "CommandContext", "command":
		default:
			return false
		}
		for i, arg := range n.Args {
			switch literal(arg) {
			case "rm", "mv":
				return i <= 1
			case "worktree":
				return i+1 < len(n.Args) && literal(n.Args[i+1]) == "remove"
			}
		}
	}
	return false
}

func looksAtList(n ast.Node) bool {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return false
	}
	name := calledName(call)
	return name == "CheckProtected" || name == "CheckNewProtected" || name == "CheckWorkspaceProtected"
}

func calledName(call *ast.CallExpr) string {
	switch f := call.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

func literal(e ast.Expr) string {
	if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
		return strings.Trim(l.Value, "\"`")
	}
	return ""
}
