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

// wakesHidden goes before a repair that a destroy of the whole workspace asks for: a
// file niwa can't read may name a session that is owed a wake, or be its state.
const wakesHidden = "niwa can tell every wake it owes only once it can read what is named above; "

// repairFirst is the package's repairFirst for a destroy of the whole workspace. A
// reason can name a removal of its own, so it says that the repair comes before that,
// after what else niwa can't read. For where nothing can be repaired it names, for
// the instances owing, the niwa destroy that says more, and for one whose own state
// can't be read and for the directories loose, which niwa doesn't list, moving them
// away. An instance a program holds is only repaired.
func (w wholeWakes) repairFirst() string {
	workspaceRoot, loose := w.root, w.loose.at
	var inside, unread, heldUnread []string
	for _, dir := range w.held {
		if _, err := workspace.LoadState(dir); err != nil {
			heldUnread = append(heldUnread, removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80))
		}
	}
	for _, dir := range w.owing {
		name := removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80)
		if removalpass.WaysOnFromWake(workspaceRoot, dir, false).Remove == "" {
			unread = append(unread, name)
		} else {
			inside = append(inside, name)
		}
	}
	// With one of them gone, the next run would ask for these.
	nextUnread, others := mayBeNext(workspaceRoot, w.stopping(), loose)
	next := append(others, nextUnread...)
	away := append(slices.Clone(unread), loose...)
	way := alsoUnread(w.unread) + wakesHidden
	if w.hidden {
		// Nothing past the repair helps: niwa would refuse for every directory again.
		return way + "before anything is removed, " + repairWith(slices.Concat(unread, nextUnread, heldUnread))
	}
	if len(away) == 0 {
		way += "before anything is removed, " + repairWith(heldUnread)
	} else {
		way += "before anything is removed, " + repairWith(slices.Concat(unread, nextUnread, heldUnread))
	}
	if len(inside) > 0 {
		way += "; where that can't be done, niwa destroy inside the folder " + strings.Join(inside, " or ") + " says what else there is to do"
	}
	if len(away) == 0 {
		return way + askedNext(append(inside, folderNames(w.held)...), next)
	}
	return way + "; where that can't be done, " + moveOut(append(slices.Clone(away), next...)) + "; and then run the same command again" + mayHaveWorkedIn(away, next)
}

// alsoUnread names the items, which no reason given before it does.
func alsoUnread(items []removalpass.PreflightItem) string {
	if len(items) == 0 {
		return ""
	}
	reasons := make([]string, len(items))
	for i, it := range items {
		reasons[i] = it.Reason
	}
	return "niwa can't read this either, and the next run could stop at it: " + strings.Join(reasons, "; ") + "; "
}

// unreadBeside is what else in the workspace a look for owed wakes can stop at, apart
// from what the reasons of items name.
func unreadBeside(workspaceRoot string, items ...[]removalpass.PreflightItem) []removalpass.PreflightItem {
	var told []string
	for _, it := range slices.Concat(items...) {
		told = append(told, it.Reason)
	}
	return removalpass.OwedWakesUnread(workspaceRoot, told)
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
// far as niwa can tell, once that one is gone: unread are the instances whose own
// state can't be read, and others those whose state doesn't say where they were made
// and the directories niwa doesn't list, by the names onDisk gives them. Half-removed
// ones are left out, and so are the instances owing and the names told, which the
// refusal has already. Both are empty when they can't be listed, which destroy
// --workspace refuses for by itself.
func mayBeNext(workspaceRoot string, owing, told []string) (unread, others []string) {
	add := func(names []string, dir string) []string {
		if name := onDisk(dir); !workspace.IsLeftoverShape(dir) && !slices.Contains(told, name) {
			names = append(names, name)
		}
		return names
	}
	dirs, _ := workspace.UnlistedDirs(workspaceRoot)
	for _, dir := range dirs {
		others = add(others, dir)
	}
	instances, _ := workspace.EnumerateInstances(workspaceRoot)
	for _, dir := range instances {
		if slices.Contains(owing, dir) {
			continue
		}
		if st, err := workspace.LoadState(dir); err != nil {
			unread = add(unread, dir)
		} else if st.Root == "" {
			others = add(others, dir)
		}
	}
	return unread, others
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
			told := []removalpass.PreflightItem{{Reason: "the session store"}}
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: the session store can't be read, so whether niwa owes a session a wake can't be told: %w; make it readable; %s%s%s", err, alsoUnread(unreadBeside(workspaceRoot, told)), wakesHidden, repairFirst), clidoc.AnswerCouldNotCheck)
		}
		if err := removalpass.StatesUnlisted(); err != nil {
			told := []removalpass.PreflightItem{{Reason: removal.ScrubEvidence(err.Error(), removalpass.VerdictEvidenceMax)}}
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: whether niwa owes a session a wake can't be told: %w; %s%s%s", err, alsoUnread(unreadBeside(workspaceRoot, told)), wakesHidden, repairFirst), clidoc.AnswerCouldNotCheck)
		}
	}
	var items []removalpass.PreflightItem
	var owing []string
	for _, inst := range instances {
		if found := removalpass.OwedWakeItemsAt(workspaceRoot, inst, inst); len(found) > 0 {
			items = append(items, namedFirst("", inst, found)...)
			owing = append(owing, inst)
		}
	}
	loose := unlistedWakes(workspaceRoot, unlisted)
	if len(items)+len(loose.items) == 0 {
		return nil
	}
	whole := wholeWakes{root: workspaceRoot, owing: owing, items: items, loose: loose, unread: unreadBeside(workspaceRoot, items, loose.items)}
	return owedWakeError("nothing was destroyed", append(slices.Clone(items), loose.items...), whole.way(""))
}

// namedFirst is found, the reasons about dir, with its name before the first.
func namedFirst(what, dir string, found []removalpass.PreflightItem) []removalpass.PreflightItem {
	found[0].Reason = what + removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80) + ": " + found[0].Reason
	return found
}

// looseWakes are the wakes owed for directories niwa doesn't list. When there is
// one, names has every directory that is in the way, by the names the reasons give,
// and at has them as onDisk gives them.
type looseWakes struct {
	items     []removalpass.PreflightItem
	names, at []string
}

// unlistedWakes asks for the owed wakes of the directories unlisted.
func unlistedWakes(workspaceRoot string, unlisted []string) looseWakes {
	var found looseWakes
	for _, at := range unlisted {
		dir := at
		if name, ok := workspace.ParseHoldingName(filepath.Base(at)); ok {
			dir = filepath.Join(workspaceRoot, name)
		}
		items := removalpass.OwedWakeItemsAt(workspaceRoot, dir, at)
		if len(items) > 0 {
			found.items = append(found.items, namedFirst("directory ", dir, items)...)
		}
		// A half-removed instance blocks only while something is owed for it.
		if len(items) > 0 || !workspace.IsLeftoverShape(at) {
			found.names = append(found.names, removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80))
			found.at = append(found.at, onDisk(at))
		}
	}
	if len(found.items) == 0 {
		return looseWakes{}
	}
	return found
}

// wholeWakes is what a destroy of the whole workspace at root is refused for: items
// are the reasons for the instances owing, and heldItems for those a program holds,
// held. loose are the directories niwa doesn't list, and unread is what no reason
// names and the next look for owed wakes could stop at.
type wholeWakes struct {
	root                     string
	owing, held              []string
	items, heldItems, unread []removalpass.PreflightItem
	loose                    looseWakes
	// hidden is whether niwa can't look for owed wakes at all: it can't read the
	// session store or can't list the watcher's state files.
	hidden bool
}

// stopping are the listed instances the refusal is for.
func (w wholeWakes) stopping() []string { return slices.Concat(w.owing, w.held) }

// way names the ways on. lead goes before the one for the instances. It names no
// removal while a repair can tell more: what it would remove may be the one the wake
// belongs to. Otherwise it ends with the folders the next run can ask about once
// these are gone.
func (w wholeWakes) way(lead string) string {
	if w.hidden || repairable(w.items) || repairable(w.heldItems) || repairable(w.loose.items) || repairable(w.unread) {
		return w.repairFirst()
	}
	var ways []string
	if len(w.owing) > 0 {
		ways = append(ways, lead+owedWakeWay(w.root, w.owing, w.items))
	}
	if len(w.loose.items) > 0 {
		ways = append(ways, unlistedWakeWay(w.loose.names))
	}
	unread, others := mayBeNext(w.root, w.stopping(), w.loose.at)
	next := askedNext(append(folderNames(w.stopping()), w.loose.at...), append(others, unread...))
	if len(ways) == 0 {
		return strings.TrimPrefix(next, "; ")
	}
	return strings.Join(ways, "; ") + next
}

// unlistedWakeWay is the way out for the directories names, which niwa doesn't list
// as instances.
func unlistedWakeWay(names []string) string {
	if len(names) == 1 {
		return "niwa doesn't list the directory " + names[0] + " as an instance, so a person can read or copy out what it holds and remove it by hand" + cloneAdvice + "; and then run the same command again"
	}
	return "niwa doesn't list these directories as instances: " + strings.Join(names, " and ") + "; a person can read or copy out what they hold and remove them by hand" + cloneAdvice + "; and then run the same command again"
}

// owedWakeWayUnheld is what a refused --workspace says about the instances of kept
// that an owed wake keeps, and about what nothing before it named: the wakes owed for
// directories niwa doesn't list, and what else niwa can't read. For an instance a
// program that hosts Claude Code holds as well it names what ends the hold, which
// --force doesn't go past, and for the others wholeWakes.way. It is empty when no
// wake is owed and niwa can read what says so.
func owedWakeWayUnheld(workspaceRoot string, kept []removalpass.DestroyKept) string {
	var ways []string
	var told []removalpass.PreflightItem
	// Without the store the preflight didn't ask for the wakes.
	_, _, storeErr := workspace.ReadSessionStore(workspaceRoot)
	whole := wholeWakes{root: workspaceRoot, hidden: storeErr != nil || removalpass.StatesUnlisted() != nil}
	for _, k := range kept {
		told = append(told, k.Items...)
		owed := wakesOwed(k)
		if len(owed) == 0 && !whole.hidden {
			continue
		}
		inst := k.Instance
		if why := programHoldFunc(workspaceRoot, inst, ""); why.Reason != "" {
			ways = append(ways, "--force doesn't go past what holds "+removalpass.SanitizeRemovalGateText(filepath.Base(inst), 80)+": "+programHoldText(why))
			whole.held = append(whole.held, inst)
			whole.heldItems = append(whole.heldItems, owed...)
			continue
		}
		if len(owed) == 0 {
			continue
		}
		whole.owing = append(whole.owing, inst)
		whole.items = append(whole.items, owed...)
	}
	// Directories that can't be listed are a refusal of their own, later.
	unlisted, _ := workspace.UnlistedDirs(workspaceRoot)
	whole.loose = unlistedWakes(workspaceRoot, unlisted)
	for _, it := range whole.loose.items {
		ways = append(ways, it.Reason)
	}
	if !whole.hidden && len(whole.items)+len(whole.heldItems)+len(whole.loose.items) == 0 {
		return ""
	}
	whole.unread = unreadBeside(workspaceRoot, told, whole.loose.items)
	if way := whole.way("for a session niwa owes a wake, one by one, before --workspace: "); way != "" {
		ways = append(ways, way)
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
