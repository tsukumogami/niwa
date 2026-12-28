package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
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
	return owedWakeError("nothing was "+v.Past, items, owedWakeWay(workspaceRoot, []string{instanceDir}, items))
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

// unpushedToo goes with each command that removes an instance despite an owed wake.
const unpushedToo = ", which deletes unpushed work in it too, so push or copy that out first"

// repairFirst is the way on from a wake that can't be told because of something a
// person can repair.
const repairFirst = "repair or make readable what is named above, and then run the same command again"

// repairWholeFirst is repairFirst for a destroy of the whole workspace. A reason
// can name a removal of its own, so it says that the repair comes before that. For
// where nothing can be repaired it names, for the instances owing, the niwa destroy
// that says more, and for one whose own state can't be read and for the directories
// loose, which niwa doesn't list, moving them away.
func repairWholeFirst(workspaceRoot string, owing, loose []string) string {
	var inside, unread []string
	for _, dir := range owing {
		name := removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80)
		if removalpass.WaysOnFromWake(workspaceRoot, dir, false).Remove == "" {
			unread = append(unread, name)
		} else {
			inside = append(inside, name)
		}
	}
	// With one of them gone, the next run would ask for these.
	stateless, unlisted := mayBeNext(workspaceRoot, owing, loose)
	next := append(slices.Clone(unlisted), stateless...)
	away := append(slices.Clone(unread), loose...)
	var way string
	if len(away) == 0 {
		way = "before anything is removed, " + repairWith(nil)
	} else {
		way = "before anything is removed, " + repairWith(append(unread, stateless...))
	}
	if len(inside) > 0 {
		way += "; where that can't be done, niwa destroy inside the folder " + strings.Join(inside, " or ") + " says what else there is to do"
	}
	if len(away) == 0 {
		return way + askedNext(inside, next)
	}
	return way + "; where that can't be done, " + moveOut(append(slices.Clone(away), next...)) + "; and then run the same command again" + mayHaveWorkedIn(away, next)
}

// repairWith is repairFirst that also asks for the instance state of names, which
// niwa can't use and no reason mentions.
func repairWith(names []string) string {
	if len(names) == 0 {
		return repairFirst
	}
	what, then, _ := strings.Cut(repairFirst, ", ")
	return what + " and the instance state of " + strings.Join(names, " and ") + ", which niwa can't read or won't follow a link to, " + then
}

// moveOut is the way on for the directories names while niwa can't tell what is
// owed for them and nothing can be repaired. No command removes them, and nobody is
// told to delete one that may hold the work a session was stopped in. With the folder
// away, a later pass can drop the session's record, and destroy --workspace does.
func moveOut(names []string) string {
	return "a person can move " + strings.Join(names, " and ") + " out of the workspace root, which deletes nothing but gives up waking or resuming a session there" + cloneAdvice
}

// mayBeNext are the folders under the root that may be the one a session worked in as
// far as niwa can tell, once that one is gone: stateless are the instances whose own
// state doesn't say where they were made, and unlisted the directories niwa doesn't
// list, by the names onDisk gives them. Half-removed ones are left out, and so are
// the instances owing and the names told, which the refusal has already. Both are
// empty when they can't be listed, which destroy --workspace refuses for by itself.
func mayBeNext(workspaceRoot string, owing, told []string) (stateless, unlisted []string) {
	add := func(names []string, dir string) []string {
		if name := onDisk(dir); !workspace.IsLeftoverShape(dir) && !slices.Contains(told, name) {
			names = append(names, name)
		}
		return names
	}
	instances, _ := workspace.EnumerateInstances(workspaceRoot)
	for _, dir := range instances {
		if st, err := workspace.LoadState(dir); (err != nil || st.Root == "") && !slices.Contains(owing, dir) {
			stateless = add(stateless, dir)
		}
	}
	dirs, _ := workspace.UnlistedDirs(workspaceRoot)
	for _, dir := range dirs {
		unlisted = add(unlisted, dir)
	}
	return stateless, unlisted
}

// mayHaveWorkedIn says why the folders next matter once those named gone are away.
func mayHaveWorkedIn(gone, next []string) string {
	if len(gone) == 0 || len(next) == 0 {
		return ""
	}
	return "; with " + strings.Join(gone, " or ") + " gone, niwa can't tell whether the session worked in " + strings.Join(next, " or ")
}

// askedNext is mayHaveWorkedIn for a way on that removes the instances named gone and
// leaves the folders next to the run after it.
func askedNext(gone, next []string) string {
	why := mayHaveWorkedIn(gone, next)
	if why == "" {
		return ""
	}
	return why + ", so the next run can ask about that too"
}

// folderNames are the names of the instances dirs, for a message.
func folderNames(dirs []string) []string {
	var names []string
	for _, dir := range dirs {
		names = append(names, removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80))
	}
	return names
}

// onDisk is the name of the directory at, for somebody who has to find it. One that
// a destroy has under a holding name gets its own back when that destroy stops, and
// keeps the holding one after a crash, so both are given.
func onDisk(at string) string {
	base := removalpass.SanitizeRemovalGateText(filepath.Base(at), 80)
	if name, ok := workspace.ParseHoldingName(filepath.Base(at)); ok {
		return removalpass.SanitizeRemovalGateText(name, 80) + " (or " + base + ", if it has that name)"
	}
	return base
}

// repairable reports whether one of items names something a person can repair.
func repairable(items []removalpass.PreflightItem) bool {
	return slices.ContainsFunc(items, func(it removalpass.PreflightItem) bool { return it.Repair })
}

// owedWakeWay names the ways on from an owed wake for each of instanceDirs, as
// removalpass.WaysOnFromWake decides them: how the session's work goes on, or the
// one command that goes past the wake. An instance whose state can't be read or is
// a link has neither, and a person removes it by hand. items are the reasons the
// text before it gives. What one of them says can be repaired comes first, and an
// instance that would have to go by hand is moved away then instead (moveOut).
func owedWakeWay(workspaceRoot string, instanceDirs []string, items []removalpass.PreflightItem) string {
	repair := repairable(items)
	var resumes, byHand []string
	removes := map[string][]string{}
	for _, dir := range instanceDirs {
		w := removalpass.WaysOnFromWake(workspaceRoot, dir, len(items) > 1)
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
		ways = append(ways, "a person can "+resume+", or remove the instance anyway with "+strings.Join(removes[resume], " and ")+unpushedToo)
	}
	if len(byHand) > 0 && !repair {
		ways = append(ways, "niwa can't read the instance state of "+strings.Join(byHand, " and ")+", or won't follow a link to it; repair that and run the same command again, or a person can copy out what the directory holds and remove it by hand"+cloneAdvice)
	}
	if repair {
		way := repairWith(byHand)
		if len(byHand) > 0 {
			ways = append(ways, moveOut(byHand))
		}
		if len(ways) > 0 {
			way += "; if that can't be done, " + strings.Join(ways, "; ")
		}
		return way
	}
	return strings.Join(ways, "; ")
}

// wakesOwed is which of the reasons k was kept for are owed wakes, one for each
// session. It goes by the check's name: the owed wakes are the only items of the
// preflight that carry CheckHold, so another kind of hold added there needs a
// mark of its own here.
func wakesOwed(k removalpass.DestroyKept) []removalpass.PreflightItem {
	var owed []removalpass.PreflightItem
	for _, it := range k.Items {
		if it.Check == removal.CheckHold {
			owed = append(owed, it)
		}
	}
	return owed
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
	// loose has the unlisted directories by the names the reasons give, and looseAt
	// as onDisk gives them.
	var owing, loose, looseAt, ways []string
	for _, inst := range instances {
		if ask("", inst, inst) {
			owing = append(owing, inst)
		}
	}
	if len(owing) > 0 {
		ways = append(ways, owedWakeWay(workspaceRoot, owing, items))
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
			looseAt = append(looseAt, onDisk(at))
		}
	}
	if inUnlisted {
		ways = append(ways, unlistedWakeWay(loose))
	}
	if len(owing) > 0 {
		stateless, others := mayBeNext(workspaceRoot, owing, looseAt)
		ways[0] += askedNext(folderNames(owing), append(others, stateless...))
	}
	if len(items) == 0 {
		return nil
	}
	// The whole workspace names no removal while a repair can tell more: what it
	// would remove may be the one the wake belongs to.
	if repairable(items) {
		if !inUnlisted {
			looseAt = nil
		}
		ways = []string{repairWholeFirst(workspaceRoot, owing, looseAt)}
	}
	return owedWakeError("nothing was destroyed", items, strings.Join(ways, "; "))
}

// unlistedWakeWay is the way out for the directories names, which niwa doesn't list
// as instances.
func unlistedWakeWay(names []string) string {
	if len(names) == 1 {
		return "niwa doesn't list the directory " + names[0] + " as an instance, so a person can read or copy out what it holds and remove it by hand" + cloneAdvice + "; and then run the same command again"
	}
	return "niwa doesn't list these directories as instances: " + strings.Join(names, " and ") + "; a person can read or copy out what they hold and remove them by hand" + cloneAdvice + "; and then run the same command again"
}

// owedWakeWayUnheld is what a refused --workspace says about the instances owing,
// each kept for an owed wake. For one a program that hosts Claude Code holds as
// well it names what ends the hold, which --force doesn't go past, and for the
// others owedWakeWay, or only the repair when one of the reasons names one.
func owedWakeWayUnheld(workspaceRoot string, owing []removalpass.DestroyKept) string {
	var free, ways []string
	var items []removalpass.PreflightItem
	for _, k := range owing {
		inst := k.Instance
		if why := programHoldFunc(workspaceRoot, inst, ""); why.Reason != "" {
			ways = append(ways, "--force doesn't go past what holds "+removalpass.SanitizeRemovalGateText(filepath.Base(inst), 80)+": "+programHoldText(why))
			continue
		}
		free = append(free, inst)
		items = append(items, wakesOwed(k)...)
	}
	if repairable(items) {
		ways = append(ways, repairWholeFirst(workspaceRoot, free, nil))
	} else if len(free) > 0 {
		stateless, others := mayBeNext(workspaceRoot, free, nil)
		ways = append(ways, "for a session niwa owes a wake, one by one, before --workspace: "+owedWakeWay(workspaceRoot, free, items)+askedNext(folderNames(free), append(others, stateless...)))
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
