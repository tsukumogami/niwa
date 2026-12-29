package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"testing"
)

// holdAsk is one place where niwa asks whether a program that hosts Claude Code
// holds an instance or a session, or has it open in a process, before it removes
// the one or starts or stops the other: the function in, as "<file>:<function>",
// calls call exactly n times. The first letter of call is lower case (passName).
type holdAsk struct {
	in, call string
	n        int
}

// holdAsker is one entry of holdAskers or sessionHoldAskers: where a function
// that removes, starts or stops asks for a hold, or why it asks nowhere. An entry
// with both says why it relies on those places.
type holdAsker struct {
	asks []holdAsk
	why  string
}

// holdAskers names every function that deletes an instance or part of one
// (deletesOfInstance), as "<file>:<function>", with where it asks for a hold.
var holdAskers = map[string]holdAsker{
	"../removalpass/pass_act.go:TakeUnit":       {asks: []holdAsk{{"../removalpass/pass_act.go:TakeUnit", "openHold", 1}}},
	"../removalpass/pass_act.go:actReap":        {asks: []holdAsk{{"../removalpass/pass_act.go:actReap", "openHold", 1}}},
	"../removalpass/pass_act.go:finishLeftover": {asks: []holdAsk{{"../removalpass/pass_act.go:finishLeftover", "openHold", 1}}},
	"../removalpass/pass_trim.go:trimTree":      {asks: []holdAsk{{"../removalpass/pass_trim.go:trimTree", "openHold", 1}}},
	"destroy.go:runDestroyInstance":             {asks: []holdAsk{{"destroy.go:runDestroyInstance", "refuseProgramHold", 1}}},
	"destroy.go:runDestroyEmptyWorkspace":       {asks: []holdAsk{{"destroy.go:runDestroyEmptyWorkspace", "refuseWorkspaceHold", 1}}},
	"destroy.go:runDestroyWorkspace":            {asks: []holdAsk{{"destroy.go:runDestroyWorkspace", "refuseWorkspaceHold", 1}}},
	"reset.go:runReset":                         {asks: []holdAsk{{"reset.go:runReset", "refuseProgramHold", 1}}},
	"cleanup.go:cleanupSession":                 {asks: []holdAsk{{"cleanup.go:cleanupSession", "refuseWorkerHold", 1}}},
	"watch_discard.go:discardWhy": {asks: []holdAsk{
		{"watch_discard.go:discardWhy", "programHoldFunc", 1},
		{"watch_discard_settle.go:openBeforeStop", "openHold", 1},
		{"watch_discard_settle.go:settle", "settleSession", 1},
		{"watch_discard_settle.go:goneReviewHold", "goneReviewHold", 1},
	}, why: "it also asks for an open session in openBeforeStop, settleBeforeRm, settleBeforeDestroy and goneReviewHold, steps of it under the same lock"},
	"reap_worktrees.go:sweepHookWorktreesIn": {asks: []holdAsk{
		{"reap_worktrees.go:sweepHookWorktreesIn", "programHoldFunc", 1},
		{"reap_worktrees.go:sweepHookWorktreesIn", "worktreeOpen", 2},
		{"reap_worktrees.go:sweepHookWorktreesIn", "openHold", 1},
	}},
	"watch.go:discardStagedRecord": {asks: []holdAsk{
		{"watch.go:discardStagedRecord", "keptByProgram", 1},
		{"watch.go:discardStagedRecord", "keptUnitsByRule", 1},
	}},

	"cleanup.go:cleanupInstance": {asks: []holdAsk{{"cleanup.go:cleanupSession", "refuseWorkerHold", 1}},
		why: "only cleanupSession calls it, under the same lock"},
	"watch.go:pruneStagedRecord":     {asks: []holdAsk{{"watch.go:pruneStagedRecord", "keptByProgram", 1}}},
	"watch.go:pruneStagedDocument":   {asks: []holdAsk{{"watch.go:pruneStagedDocument", "keptByProgram", 1}}},
	"watch_open.go:openStagedReview": {asks: []holdAsk{{"watch_open.go:openStagedReview", "stagedOpenHold", 1}}},
	"watch_documents.go:settleLaunching": {asks: []holdAsk{{"watch.go:discardStagedRecord", "keptByProgram", 1}},
		why: "it takes back a document whose staging was cut short before its session started, and discardStagedRecord asks for it"},
	"watch.go:endStagedDocument": {asks: []holdAsk{
		{"watch.go:pruneStagedDocument", "keptByProgram", 1},
		{"watch_open.go:openStagedReview", "stagedOpenHold", 1},
	}, why: "only these two call it, under the same lock"},
	"watch.go:pruneDecidedDocument": {asks: []holdAsk{{"watch.go:pruneStagedDocument", "keptByProgram", 1}},
		why: "only pruneStagedDocument calls it, under the same lock"},
	"watch.go:discardDecidedDraft": {asks: []holdAsk{
		{"watch.go:pruneStagedDocument", "keptByProgram", 1},
		{"watch.go:discardDecidedDraft", "keptByProgram", 1},
	}, why: "only pruneDecidedDocument, a step of pruneStagedDocument, calls it, under the same lock"},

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

// sessionHoldAskers names every function that starts, stops, wakes, attaches to or
// removes a session (startsOrStops), the same way.
var sessionHoldAskers = map[string]holdAsker{
	"resume.go:runResume": {asks: []holdAsk{
		{"resume.go:runResume", "refuseHeldStart", 1},
		{"resume_rekey.go:settleRekey", "refuseHeldStart", 1},
	}, why: "it asks about the recorded id, and settleRekey, a step of it under the same lock, about the id it settles on"},
	"retask.go:retaskCore": {asks: []holdAsk{{"retask.go:retaskCore", "refuseHeldStart", 1}}},

	"resume.go:withdrawResumedJob": {asks: []holdAsk{{"resume.go:runResume", "refuseHeldStart", 1}},
		why: "only runResume calls it, under the same lock"},
	"retask.go:checkAfterWake": {asks: []holdAsk{{"retask.go:retaskCore", "refuseHeldStart", 1}},
		why: "a step of retaskCore, under the same lock"},
	"retask.go:removeCopy": {asks: []holdAsk{{"retask.go:retaskCore", "refuseHeldStart", 1}},
		why: "a step of retaskCore, under the same lock"},

	"retask.go:runRetask":                     {why: "retaskCore asks"},
	"authority_change.go:authorityChangeWake": {why: "retaskCore asks"},
	"observe_unstick.go:observerUnstick":      {why: "retaskCore asks"},
	"review_followup.go:reviewFollowupCore":   {why: "retaskCore asks"},
	"wake.go:deliverWake":                     {why: "retaskCore asks"},
	"watch_continue.go:continueReview":        {why: "retaskCore asks"},

	"stop.go:stopSessionLocked": {asks: []holdAsk{
		{"stop.go:stopSession", "refuseWorkerHold", 1},
		{"reset.go:runReset", "refuseProgramHold", 1},
	}, why: "niwa stop and a forced reset call it, under the same lock"},
	"cleanup.go:cleanupClaudeRm": {asks: []holdAsk{{"cleanup.go:cleanupSession", "refuseWorkerHold", 1}},
		why: "a step of cleanupInstance, under the same lock"},
	"destroy_session.go:removeOwningSessionsListed": {asks: []holdAsk{
		{"destroy.go:runDestroyInstance", "refuseProgramHold", 1},
		{"destroy.go:runDestroyWorkspace", "refuseWorkspaceHold", 1},
	}, why: "a step of the two destroys"},
	"watch_discard.go:removeSession": {asks: []holdAsk{{"watch_discard.go:discardWhy", "programHoldFunc", 1}},
		why: "a step of discardWhy, under the same lock"},
	"../removalpass/pass_marked.go:removeMarkedSessions": {asks: []holdAsk{{"../removalpass/pass_act.go:actReap", "openHold", 1}},
		why: "only actReap calls it, under the same lock"},
	"../removalpass/jobdir_left.go:RemoveSession": {why: "its caller removeMarkedSessions is listed here"},

	"dispatch.go:runDispatch":         {why: "it starts the session of the instance this call made, which no program was given, and attaches to it"},
	"watch.go:stageReview":            {why: "it starts the session of the instance this call made, which no program was given"},
	"watch_documents.go:Stage":        {why: "it starts the session of the instance this call made, which no program was given"},
	"watch.go:launchContainedSession": {why: "its callers are listed here"},

	"watch_open.go:openStagedReview": {asks: []holdAsk{{"watch_open.go:openStagedReview", "stagedOpenHold", 1}},
		why: "it asks when the session is gone. It doesn't ask yet before it attaches to a review whose job entry is still there, which can start a second process: niwa#1713"},
	"watch_decide.go:stop":                        {why: "it doesn't ask yet before it stops the session the staged document was made in: niwa#2137"},
	"session_attach_register.go:runSessionAttach": {why: "it can't start a session today: nothing writes the conversation id it resumes on (niwa#265)"},
}

// holdWrappers is where the functions the two lists name as asks reach the
// question itself.
var holdWrappers = []holdAsk{
	{"program_hold.go:refuseProgramHold", "programHoldFunc", 1},
	{"program_hold.go:refuseWorkerHold", "programHoldFunc", 1},
	{"program_hold.go:refuseHeldStart", "refuseWorkerHold", 2},
	{"program_hold.go:refuseHeldStart", "goneInstanceHold", 1},
	{"program_hold.go:refuseWorkspaceHold", "anyProgramHold", 1},
	{"watch.go:keptByProgram", "stagedOpenHold", 1},
	{"watch.go:stagedOpenHold", "openHold", 1},
	{"rollback_rule.go:keptByRule", "keptUnitsByRule", 1},
	{"rollback_rule.go:keptUnitsByRule", "judgeByRule", 1},
	{"rollback_rule.go:judgeByRule", "judgeByRule", 1},
	{"../removalpass/rollback_rule.go:JudgeByRule", "hold", 2},
	{"../removalpass/rollback_rule.go:JudgeByRule", "heldByProgram", 1},
	{"../removalpass/rollback_rule.go:JudgeByRule", "openHold", 1},
	{"../removalpass/pass_act.go:openHold", "openHold", 1},
}

// deletesOfInstance reports whether fun deletes an instance or part of one: what
// isRemovalCall matches, the same removals called from inside internal/workspace,
// a build tree's, a worktree's, a staged record's with or without its instance,
// and the prelude that finishes an earlier removal.
// A new function that deletes belongs here.
func deletesOfInstance(fun ast.Expr) bool {
	if isRemovalCall(fun) {
		return true
	}
	switch passName(fun) {
	case "destroyInstance", "destroyWorkspace", "trimTreeFunc", "removalPrelude", "discardStagedRecord", "deleteStagedRecordFunc", "endStagedDocument":
		return true
	}
	f, ok := fun.(*ast.SelectorExpr)
	return ok && (f.Sel.Name == "RemoveWorktree" || f.Sel.Name == "RemoveChecked" || f.Sel.Name == "DeleteStagedRecord")
}

// startsOrStops reports whether fun starts, stops or wakes a Claude Code session,
// attaches to one or removes one from Claude Code: the stop and removal seams,
// retask's core under each of its names, its delivery, and the launches and
// attaches. A new function that does one of these belongs here.
func startsOrStops(fun ast.Expr) bool {
	switch passName(fun) {
	case "stopSessionFunc", "removeClaudeSessionFunc",
		"retaskCore", "observeRetaskCore", "wakeRetaskCore",
		"dispatchLaunch", "launchContainedSession", "resumeLaunchFunc",
		"dispatchAttach", "watchOpenAttachFunc":
		return true
	}
	f, ok := fun.(*ast.SelectorExpr)
	return ok && (f.Sel.Name == "Deliver" || f.Sel.Name == "RemoveSession" || f.Sel.Name == "AttachRun")
}

// Every function that deletes an instance or part of one asks first whether a
// program holds it, or says why it doesn't.
func TestRemovalCallers_EveryOneAsksForAHold(t *testing.T) {
	files := append(commandSources(t), sourceFiles(t, "../workspace")...)
	files = append(files, sourceFiles(t, "../..")...)
	checkHoldAskers(t, files, holdList{
		name: "holdAskers", askers: holdAskers, match: deletesOfInstance,
		does: "deletes an instance or part of one", before: "before anything is deleted",
	})
}

// Every function that starts, stops or wakes a session, attaches to one or
// removes one asks first whether a program holds it, or says why it doesn't.
func TestSessionCallers_EveryOneAsksForAHold(t *testing.T) {
	checkHoldAskers(t, append(commandSources(t), sourceFiles(t, "../..")...), holdList{
		name: "sessionHoldAskers", askers: sessionHoldAskers, match: startsOrStops,
		does: "starts, stops or removes a session", before: "before a session is touched",
	})
}

// holdList is one list of functions and what puts a function on it.
type holdList struct {
	name   string
	askers map[string]holdAsker
	match  func(ast.Expr) bool
	// does is what a matching call does, and before is when its function asks.
	does, before string
}

// functionsOf is the bodies of file's functions by name, methods of two types
// that share one together, and the values of its package variables, some of
// which are functions.
func functionsOf(file *ast.File) map[string][]ast.Node {
	bodies := map[string][]ast.Node{}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				bodies[d.Name.Name] = append(bodies[d.Name.Name], d.Body)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				v, ok := spec.(*ast.ValueSpec)
				if !ok || len(v.Values) != len(v.Names) {
					continue
				}
				for i, name := range v.Names {
					bodies[name.Name] = append(bodies[name.Name], v.Values[i])
				}
			}
		}
	}
	return bodies
}

// askName is passName, and the name of removalpass's one method that asks for a
// hold, which passName leaves out as it does every method.
func askName(fun ast.Expr) string {
	if f, ok := fun.(*ast.SelectorExpr); ok && f.Sel.Name == "openHold" {
		return f.Sel.Name
	}
	return passName(fun)
}

// checkHoldAskers holds the functions of files to l: each one with a call l
// matches is listed, and asks where its entry says.
func checkHoldAskers(t *testing.T, files []string, l holdList) {
	t.Helper()
	todo := "call removalpass.OpenHold, or HeldByProgram or ProgramHold in a command a person gives, under the instance's lock, " + l.before + ", and leave the instance alone when it gives a reason"

	fset := token.NewFileSet()
	acts := map[string]token.Pos{}               // the first matching call in each function
	calls := map[string]map[string][]token.Pos{} // every named call in each function
	for _, name := range files {
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for in, bodies := range functionsOf(file) {
			key := name + ":" + in
			count := func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if p, seen := acts[key]; l.match(call.Fun) && (!seen || call.Pos() < p) {
					acts[key] = call.Pos()
				}
				if called := askName(call.Fun); called != "" {
					if calls[key] == nil {
						calls[key] = map[string][]token.Pos{}
					}
					calls[key][called] = append(calls[key][called], call.Pos())
				}
				return true
			}
			for _, body := range bodies {
				ast.Inspect(body, count)
			}
		}
	}

	var problems []string
	say := func(problem string) { problems = append(problems, problem) }
	check := func(a holdAsk) {
		if got := len(calls[a.in][a.call]); got != a.n {
			t.Errorf("%s calls %s %d times, want %d: %s or holdWrappers relies on it to ask for a hold. Put the call back, or if it moved, %s, and correct the list", a.in, a.call, got, a.n, l.name, todo)
		}
	}
	for key := range acts {
		if _, listed := l.askers[key]; !listed {
			say(key + " " + l.does + " and isn't in " + l.name + ": " + todo + "; then list it there with that place, or with why it doesn't ask")
		}
	}
	for key, asker := range l.askers {
		first, there := acts[key]
		if !there {
			say(key + " is in " + l.name + " and no longer " + l.does + ": take it out, and list the function that does now")
			continue
		}
		if len(asker.asks) == 0 && asker.why == "" {
			say(key + " is in " + l.name + " with neither a place where it asks nor a reason: " + todo)
		}
		for _, a := range asker.asks {
			check(a)
			for i, at := range calls[key][a.call] {
				if a.in == key && i == 0 && at > first {
					say(key + " asks for a hold with " + a.call + " only after it " + l.does + ": " + todo)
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
