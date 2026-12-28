package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// owedWakeRefusal refuses for v while niwa owes a session of the instance a
// wake, gave up on waking one it stopped in the middle of its work, or can't
// tell (removalpass.OwedWakeItems, read afresh by every call). Only niwa
// destroy --force on the instance goes past it, so owedWakeWay names that
// whatever v is, a forced reset included.
func owedWakeRefusal(v removalpass.InstanceVerb, workspaceRoot, instanceDir string) error {
	items := removalpass.OwedWakeItems(workspaceRoot, instanceDir)
	if len(items) == 0 {
		return nil
	}
	return owedWakeError("nothing was "+v.Past, items, owedWakeWay(workspaceRoot, []string{instanceDir}, len(items)))
}

// owedWakeError is the refusal that starts with lead, gives every reason of
// items and ends with way, the ways on.
func owedWakeError(lead string, items []removalpass.PreflightItem, way string) error {
	reasons, answers := make([]string, len(items)), make([]string, len(items))
	for i, it := range items {
		reasons[i], answers[i] = it.Reason, it.Answer
	}
	return removalpass.WithAnswer(fmt.Errorf("%s: %s; %s", lead, strings.Join(reasons, "; "), way), removalpass.CombineAnswers(answers...))
}

// cloneAdvice goes with each advice to copy a directory out: the workspace's
// mirrors go with the workspace, and with them what a clone borrows from them.
const cloneAdvice = "; a git clone there may borrow its history from this workspace, and niwa's guide reference-clones.md says how to make it independent first"

// owedWakeWay names the ways on from an owed wake for each of instanceDirs, as
// removalpass.WaysOnFromWake decides them: how the session's work goes on, or the
// one command that goes past the wake. An instance whose state can't be read or is
// a link has neither, and a person removes it by hand. sessions is how many the
// text before it names.
func owedWakeWay(workspaceRoot string, instanceDirs []string, sessions int) string {
	var resumes, byHand []string
	removes := map[string][]string{}
	for _, dir := range instanceDirs {
		w := removalpass.WaysOnFromWake(workspaceRoot, dir, sessions > 1)
		if w.Remove == "" {
			byHand = append(byHand, removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80))
			continue
		}
		if removes[w.Resume] == nil {
			resumes = append(resumes, w.Resume)
		}
		removes[w.Resume] = append(removes[w.Resume], w.Remove)
	}
	var ways []string
	for _, resume := range resumes {
		ways = append(ways, "a person can "+resume+", or remove the instance anyway with "+strings.Join(removes[resume], " and "))
	}
	if len(byHand) > 0 {
		ways = append(ways, "niwa can't read the instance state of "+strings.Join(byHand, " and ")+", or won't follow a link to it, so a person can copy out what the directory holds and remove it by hand"+cloneAdvice)
	}
	return strings.Join(ways, "; ")
}

// wakesOwed is how many of the reasons k was kept for are owed wakes, one for each
// session. It goes by the check's name: the owed wakes are the only items of the
// preflight that carry CheckHold, so another kind of hold added there needs a
// mark of its own here.
func wakesOwed(k removalpass.DestroyKept) int {
	n := 0
	for _, it := range k.Items {
		if it.Check == removal.CheckHold {
			n++
		}
	}
	return n
}

// owedWakesInWorkspace is owedWakeRefusal for a destroy of the whole workspace,
// over every instance it is about to remove and every directory under the root
// that niwa doesn't list. Such a directory is asked about under its own name,
// also while it has a holding one: the session's records name it that way. Once one
// of them is gone, a wake owed for work in it keeps the others, so the way out
// names them all.
func owedWakesInWorkspace(workspaceRoot string, instances []string) error {
	unlisted, err := workspace.UnlistedDirs(workspaceRoot)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %w", err), clidoc.AnswerCouldNotCheck)
	}
	// Without the store or the watcher's state files nothing can be told of any
	// directory, so the way out is to repair them and not to remove one.
	if len(instances)+len(unlisted) > 0 {
		if _, _, err := workspace.ReadSessionStore(workspaceRoot); err != nil {
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: the session store can't be read, so whether niwa owes a session a wake can't be told: %w; make it readable, and then run the same command again", err), clidoc.AnswerCouldNotCheck)
		}
		if err := removalpass.StatesUnlisted(); err != nil {
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: whether niwa owes a session a wake can't be told: %w; and then run the same command again", err), clidoc.AnswerCouldNotCheck)
		}
	}
	var items []removalpass.PreflightItem
	ask := func(what, dir, at string) bool {
		found := removalpass.OwedWakeItemsAt(workspaceRoot, dir, at)
		if len(found) == 0 {
			return false
		}
		found[0].Reason = what + removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80) + ": " + found[0].Reason
		items = append(items, found...)
		return true
	}
	var owing, loose, ways []string
	for _, inst := range instances {
		if ask("", inst, inst) {
			owing = append(owing, inst)
		}
	}
	if len(owing) > 0 {
		ways = append(ways, owedWakeWay(workspaceRoot, owing, len(items)))
	}
	inUnlisted := false
	for _, at := range unlisted {
		dir := at
		if name, ok := workspace.ParseHoldingName(filepath.Base(at)); ok {
			dir = filepath.Join(workspaceRoot, name)
		}
		owes := ask("directory ", dir, at)
		inUnlisted = inUnlisted || owes
		// A half-removed instance blocks only while something is owed for it.
		if owes || !workspace.IsLeftoverShape(at) {
			loose = append(loose, removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80))
		}
	}
	if inUnlisted {
		ways = append(ways, unlistedWakeWay(loose))
	}
	if len(items) == 0 {
		return nil
	}
	return owedWakeError("nothing was destroyed", items, strings.Join(ways, "; "))
}

// unlistedWakeWay is the way out for the directories names, which niwa doesn't list
// as instances.
func unlistedWakeWay(names []string) string {
	if len(names) == 1 {
		return "niwa doesn't list the directory " + names[0] + " as an instance, so a person can read or copy out what it holds and remove it by hand, and then run the same command again" + cloneAdvice
	}
	return "niwa doesn't list these directories as instances: " + strings.Join(names, " and ") + "; a person can read or copy out what they hold and remove them by hand, and then run the same command again" + cloneAdvice
}

// owedWakeWayUnheld is what a refused --workspace says about the instances owing,
// each kept for an owed wake. For one a program that hosts Claude Code holds as
// well it names what ends the hold, which --force doesn't go past, and for the
// others owedWakeWay.
func owedWakeWayUnheld(workspaceRoot string, owing []removalpass.DestroyKept) string {
	var free, ways []string
	sessions := 0
	for _, k := range owing {
		inst := k.Instance
		if why := programHoldFunc(workspaceRoot, inst, ""); why.Reason != "" {
			ways = append(ways, "--force doesn't go past what holds "+removalpass.SanitizeRemovalGateText(filepath.Base(inst), 80)+": "+programHoldText(why))
			continue
		}
		free = append(free, inst)
		sessions += wakesOwed(k)
	}
	if len(free) > 0 {
		ways = append(ways, "for a session niwa owes a wake, one by one, before --workspace: "+owedWakeWay(workspaceRoot, free, sessions))
	}
	return strings.Join(ways, "; ")
}

// warnNewOwedWakes names what a forced destroy finds right before its first
// removal that before, its first reading, didn't hold.
func warnNewOwedWakes(w io.Writer, workspaceRoot, instanceDir string, before []removalpass.PreflightItem) {
	seen := map[string]bool{}
	for _, it := range before {
		seen[it.Reason] = true
	}
	for _, it := range removalpass.OwedWakeItems(workspaceRoot, instanceDir) {
		if !seen[it.Reason] {
			fmt.Fprintf(w, "niwa: warning: --force removes %s anyway: %s\n", removalpass.SanitizeRemovalGateText(filepath.Base(instanceDir), 80), it.Reason)
		}
	}
}
