package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"testing"
)

// holdAsk is one place where a removal asks whether a program that hosts Claude
// Code holds the instance: the function in, as "<file>:<function>", calls call
// exactly n times. The first letter of call is lower case (passName).
type holdAsk struct {
	in, call string
	n        int
}

// holdAsker is one entry of holdAskers: where a removal asks for a hold, or why
// it asks nowhere.
type holdAsker struct {
	asks []holdAsk
	why  string
}

// holdAskers names every function that deletes an instance or part of one
// (deletesOfInstance), as "<file>:<function>", with where it asks for a hold.
var holdAskers = map[string]holdAsker{
	"../removalpass/pass_act.go:TakeUnit":       {asks: []holdAsk{{"../removalpass/pass_act.go:TakeUnit", "heldByProgram", 1}}},
	"../removalpass/pass_act.go:actReap":        {asks: []holdAsk{{"../removalpass/pass_act.go:actReap", "heldByProgram", 1}}},
	"../removalpass/pass_act.go:finishLeftover": {asks: []holdAsk{{"../removalpass/pass_act.go:finishLeftover", "heldByProgram", 1}}},
	"../removalpass/pass_trim.go:trimTree":      {asks: []holdAsk{{"../removalpass/pass_trim.go:trimTree", "heldByProgram", 1}}},
	"destroy.go:runDestroyInstance":             {asks: []holdAsk{{"destroy.go:runDestroyInstance", "refuseProgramHold", 1}}},
	"destroy.go:runDestroyEmptyWorkspace":       {asks: []holdAsk{{"destroy.go:runDestroyEmptyWorkspace", "refuseWorkspaceHold", 1}}},
	"destroy.go:runDestroyWorkspace":            {asks: []holdAsk{{"destroy.go:runDestroyWorkspace", "refuseWorkspaceHold", 1}}},
	"reset.go:runReset":                         {asks: []holdAsk{{"reset.go:runReset", "refuseProgramHold", 1}}},
	"cleanup.go:cleanupSession":                 {asks: []holdAsk{{"cleanup.go:cleanupSession", "refuseWorkerHold", 1}}},
	"watch_discard.go:discardWhy":               {asks: []holdAsk{{"watch_discard.go:discardWhy", "programHoldFunc", 1}}},
	"reap_worktrees.go:sweepHookWorktreesIn":    {asks: []holdAsk{{"reap_worktrees.go:sweepHookWorktreesIn", "programHoldFunc", 1}}},
	"watch.go:discardStagedRecord": {asks: []holdAsk{
		{"watch.go:discardStagedRecord", "keptUnitsByRule", 1},
		{"watch.go:discardStagedRecord", "keptByRule", 1},
	}},

	"cleanup.go:cleanupInstance": {asks: []holdAsk{{"cleanup.go:cleanupSession", "refuseWorkerHold", 1}},
		why: "only cleanupSession calls it, under the same lock"},
	"watch.go:discardDecidedDraft": {asks: []holdAsk{{"watch.go:pruneStagedDocument", "keptByProgram", 1}},
		why: "only pruneStagedDocument calls it, under the same lock"},

	"../removalpass/destroy_worktrees.go:RemoveChecked": {why: "its callers ask, each listed here"},
	"../removalpass/destroy_worktrees.go:remove":        {why: "RemoveChecked with a look before it, which no command calls"},
	"../worktree/worktree.go:destroySession":            {why: "the body of worktree.DestroySession, whose callers are listed here"},
	"instance_from_hook.go:destroyInstanceWarningTo":    {why: "the body of destroyInstanceFunc, whose callers are listed here"},

	"dispatch.go:runDispatch":                         {why: "it takes back the instance this call made, which no program was given"},
	"resume.go:runResume":                             {why: "it takes back the instance this call restored, which no program was given"},
	"watch.go:stageReview":                            {why: "it takes back the instance this call made, which no program was given"},
	"watch_documents.go:Stage":                        {why: "it takes back the instance this call made, which no program was given"},
	"../../prepare.go:remove":                         {why: "it takes back an instance this call made and gave nobody"},
	"../workspace/create_steps.go:removeFailedCreate": {why: "it takes back the instance of a create that failed, which no program was given"},

	"session_lifecycle_cmd.go:destroyOneWorktree":         {why: "a person names the one worktree, which a hold doesn't keep"},
	"worktree_destroy_resolve.go:destroySessionWorktrees": {why: "a person names the session whose worktrees go, which a hold doesn't keep"},
	"session_from_hook_cmd.go:teardownHookSession":        {why: "the agent that has the worktree is leaving it"},
	"session_from_hook_cmd.go:reconcileFailedHookCreate":  {why: "it takes back the worktree this call made"},
}

// holdWrappers is where the functions holdAskers names as asks reach the
// question itself.
var holdWrappers = []holdAsk{
	{"program_hold.go:refuseProgramHold", "programHoldFunc", 1},
	{"program_hold.go:refuseWorkerHold", "programHoldFunc", 1},
	{"program_hold.go:refuseWorkspaceHold", "anyProgramHold", 1},
	{"watch.go:keptByProgram", "programHoldFunc", 1},
	{"rollback_rule.go:keptByRule", "keptUnitsByRule", 1},
	{"rollback_rule.go:keptUnitsByRule", "judgeByRule", 1},
	{"rollback_rule.go:judgeByRule", "judgeByRule", 1},
	{"../removalpass/rollback_rule.go:JudgeByRule", "heldByProgram", 2},
}

// deletesOfInstance reports whether fun deletes an instance or part of one: what
// isRemovalCall matches, the same removals called from inside internal/workspace,
// a build tree's, a worktree's, and the prelude that finishes an earlier removal.
// A new function that deletes belongs here.
func deletesOfInstance(fun ast.Expr) bool {
	if isRemovalCall(fun) {
		return true
	}
	switch passName(fun) {
	case "destroyInstance", "destroyWorkspace", "trimTreeFunc", "removalPrelude":
		return true
	}
	f, ok := fun.(*ast.SelectorExpr)
	return ok && (f.Sel.Name == "RemoveWorktree" || f.Sel.Name == "RemoveChecked")
}

// Every function that deletes an instance or part of one asks first whether a
// program holds it, or says why it doesn't.
func TestRemovalCallers_EveryOneAsksForAHold(t *testing.T) {
	const todo = "call removalpass.HeldByProgram or ProgramHold under the instance's lock, before anything is deleted, and leave the instance alone when it gives a reason"

	files := append(commandSources(t), sourceFiles(t, "../workspace")...)
	files = append(files, sourceFiles(t, "../..")...)
	fset := token.NewFileSet()
	deletes := map[string]token.Pos{}            // the first deletion in each function
	calls := map[string]map[string][]token.Pos{} // every named call in each function
	for _, name := range files {
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			key := name + ":" + fn.Name.Name
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if p, seen := deletes[key]; deletesOfInstance(call.Fun) && (!seen || call.Pos() < p) {
					deletes[key] = call.Pos()
				}
				if called := passName(call.Fun); called != "" {
					if calls[key] == nil {
						calls[key] = map[string][]token.Pos{}
					}
					calls[key][called] = append(calls[key][called], call.Pos())
				}
				return true
			})
		}
	}

	var problems []string
	say := func(problem string) { problems = append(problems, problem) }
	check := func(a holdAsk) {
		if got := len(calls[a.in][a.call]); got != a.n {
			t.Errorf("%s calls %s %d times, want %d: a removal relies on it to ask for a hold. Put the call back, or if it moved, %s, and correct holdAskers or holdWrappers", a.in, a.call, got, a.n, todo)
		}
	}
	for key := range deletes {
		if _, listed := holdAskers[key]; !listed {
			say(key + " deletes an instance or part of one and isn't in holdAskers: " + todo + "; then list it there with that place, or with why no program can hold what it deletes")
		}
	}
	for key, asker := range holdAskers {
		first, there := deletes[key]
		if !there {
			say(key + " is in holdAskers and deletes nothing any more: take it out, and list the function that deletes now")
			continue
		}
		if len(asker.asks) == 0 && asker.why == "" {
			say(key + " is in holdAskers with neither a place where it asks nor a reason: " + todo)
		}
		for _, a := range asker.asks {
			check(a)
			for i, at := range calls[key][a.call] {
				if a.in == key && i == 0 && at > first {
					say(key + " asks for a hold with " + a.call + " only after it deletes: " + todo)
				}
			}
		}
	}
	for _, a := range holdWrappers {
		check(a)
	}
	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}
