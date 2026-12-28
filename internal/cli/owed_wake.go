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
// destroy --force on the instance goes past it, so that is the way out it
// names whatever v is, a forced reset included.
func owedWakeRefusal(v removalpass.InstanceVerb, workspaceRoot, instanceDir string) error {
	items := removalpass.OwedWakeItems(workspaceRoot, instanceDir)
	if len(items) == 0 {
		return nil
	}
	return owedWakeError("nothing was "+v.Past, items, owedWakeWay([]string{instanceDir}))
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

// owedWakeWay names the two ways on from an owed wake: to resume the session,
// which keeps its work, or the one command that goes past the wake, for each of
// instanceDirs.
func owedWakeWay(instanceDirs []string) string {
	ways := make([]string, len(instanceDirs))
	for i, dir := range instanceDirs {
		name := filepath.Base(dir)
		if cmd, ok := removalpass.DestroyPasteCommand(name, "--force"); ok {
			ways[i] = cmd
			continue
		}
		ways[i] = "niwa destroy --force, naming " + removalpass.SanitizeRemovalGateText(name, 80) + " (" + removalpass.NoCommandNote + ")"
	}
	return "a person can resume the session so that its work goes on, or remove the instance anyway with " + strings.Join(ways, " and ")
}

// owesWake reports whether one of the reasons k was kept for is an owed wake.
// It goes by the check's name: the owed wakes are the only items of the
// preflight that carry CheckHold, so another kind of hold added there needs a
// mark of its own here.
func owesWake(k removalpass.DestroyKept) bool {
	for _, it := range k.Items {
		if it.Check == removal.CheckHold {
			return true
		}
	}
	return false
}

// owedWakesInWorkspace is owedWakeRefusal for a destroy of the whole workspace,
// over every instance it is about to remove and every directory under the root
// that niwa doesn't list. Such a directory is asked about under its own name,
// also while it has a holding one: the session's records name it that way.
func owedWakesInWorkspace(workspaceRoot string, instances []string) error {
	unlisted, err := workspace.UnlistedDirs(workspaceRoot)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %w", err), clidoc.AnswerCouldNotCheck)
	}
	var items []removalpass.PreflightItem
	ask := func(what, dir string) bool {
		found := removalpass.OwedWakeItems(workspaceRoot, dir)
		if len(found) == 0 {
			return false
		}
		found[0].Reason = what + removalpass.SanitizeRemovalGateText(filepath.Base(dir), 80) + ": " + found[0].Reason
		items = append(items, found...)
		return true
	}
	var owing, ways []string
	for _, inst := range instances {
		if ask("", inst) {
			owing = append(owing, inst)
		}
	}
	if len(owing) > 0 {
		ways = append(ways, owedWakeWay(owing))
	}
	inUnlisted := false
	for _, dir := range unlisted {
		if name, ok := workspace.ParseHoldingName(filepath.Base(dir)); ok {
			dir = filepath.Join(workspaceRoot, name)
		}
		inUnlisted = ask("directory ", dir) || inUnlisted
	}
	if inUnlisted {
		ways = append(ways, "for a directory niwa doesn't list, a person can resume the session so that its work goes on, or "+unlistedNextStep)
	}
	if len(items) == 0 {
		return nil
	}
	return owedWakeError("nothing was destroyed", items, strings.Join(ways, "; "))
}

// owedWakeWayUnheld is what a refused --workspace says about the instances owing,
// each kept for an owed wake. For one a program that hosts Claude Code holds as
// well it names what ends the hold, which --force doesn't go past, and for the
// others owedWakeWay.
func owedWakeWayUnheld(workspaceRoot string, owing []string) string {
	var free, ways []string
	for _, inst := range owing {
		if why := programHoldFunc(workspaceRoot, inst, ""); why.Reason != "" {
			ways = append(ways, "--force doesn't go past what holds "+removalpass.SanitizeRemovalGateText(filepath.Base(inst), 80)+": "+programHoldText(why))
			continue
		}
		free = append(free, inst)
	}
	if len(free) > 0 {
		ways = append(ways, "for a session niwa owes a wake, "+owedWakeWay(free)+", one by one, before --workspace")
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
