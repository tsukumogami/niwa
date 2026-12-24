package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/plugin"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ownPluginErrorPrefix starts a dispatch refusal of niwa's own plugin as an
// agent reads it out of a skills directory.
const ownPluginErrorPrefix = "niwa: error: niwa's own plugin: "

// checkDeliveredNiwaPlugin checks niwa's own plugin where an agent that
// reads skills out of a delivered tree will load it, before a launch of that
// agent in the instance at instancePath. It is the Codex counterpart of the
// check a Claude Code launch's plugin directory gets (launchplan.DeclaredCopyCheck), and
// refuses the same way.
//
// Apply delivers the tree to such an agent in the instance root's skills
// directory (.codex/skills/niwa for Codex), from the tree it extracts at
// .niwa/plugin/niwa. Where it can, it places a link to that tree; where it
// can't (a host that prefers a copy, or a filesystem that refuses the link),
// it places a real copy carrying its owner sentinel. Everything sits in the
// instance, which the worker can write, so the delivery is checked as it
// stands now, whichever of the two it is, and held to the tree this niwa
// binary embeds: never to the extracted tree, a stored hash or anything
// else on disk the worker could rewrite.
//
// A link must resolve to niwa's own tree in this instance, which then gets
// the check a Claude Code launch gives it: a real directory, not open to
// everyone, with a manifest naming niwa, holding exactly the embedded tree.
// A real directory must be apply's copy: reached through no link inside the
// instance, carrying the sentinel apply writes for this delivery, and then
// held to the same check, with the sentinel the one file allowed beside the
// embedded ones, holding exactly the bytes apply writes. Anything else is
// refused. Each refusal names what repairs it: apply replaces its own link
// or copy, and leaves anything it doesn't recognize at the path alone, so
// that has to be removed first.
//
// An agent that takes no delivered tree (Claude Code, whose skills come
// through its own plugin system) is checked for nothing here. Neither is an
// instance with nothing at the delivery path, since the agent then loads no
// copy of niwa's plugin from it. Every refusal is an *launchplan.UnusableError.
func checkDeliveredNiwaPlugin(ag agent.Agent, instancePath string) error {
	tree := workspace.NiwaPluginTreeRoot(instancePath)
	plan, err := agentplan.For(ag).NiwaPluginPlan(agentplan.NiwaPluginInputs{Dir: instancePath, Source: tree})
	if err != nil {
		return ownPluginUnusable("%v", err)
	}
	for _, e := range plan.Entries {
		if err := checkNiwaPluginDelivery(e.Path, e.Owner, tree, instancePath); err != nil {
			return ownPluginUnusable("plugin %s: %v", launchplan.QuoteEntry(agentplan.NiwaPluginTreeName), err)
		}
	}
	return nil
}

// checkNiwaPluginDelivery checks one delivery path: absent; a link that
// resolves to niwa's own tree in the instance, which then passes the check
// on that tree; or apply's copy for owner, which passes the check on the
// copy (checkNiwaPluginCopy). The error completes a sentence about the
// plugin.
func checkNiwaPluginDelivery(path, owner, tree, instancePath string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("its delivery %s can't be read: %v", launchplan.QuoteEntry(path), err)
	case info.IsDir():
		return checkNiwaPluginCopy(path, owner, instancePath)
	case info.Mode()&fs.ModeSymlink == 0:
		return fmt.Errorf("its delivery %s is neither the link nor the copy apply places there, so nothing vouches for what it holds, and niwa apply leaves it alone; remove it, then run niwa apply in the instance", launchplan.QuoteEntry(path))
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("its delivery %s can't be resolved: %v", launchplan.QuoteEntry(path), err)
	}
	own := launchplan.NiwaOwnTreeResolved(instancePath)
	if own == "" || resolved != own {
		return fmt.Errorf("its delivery %s leads to %s, not to niwa's own copy in the instance; niwa apply in the instance puts the link back", launchplan.QuoteEntry(path), launchplan.QuoteEntry(resolved))
	}
	_, err = launchplan.CheckPluginCopy(launchplan.DeclaredCopyCheck(agentplan.NiwaPluginTreeName, tree, instancePath, nil))
	return err
}

// checkNiwaPluginCopy checks a real directory at the delivery path as the
// copy apply writes where it can't place a link. The copy must sit where
// apply put it, reached through no link inside the instance, and carry the
// sentinel apply writes for owner: apply replaces a directory with that
// sentinel on its next run and refuses to touch any other, so the sentinel
// decides which advice is true. It then gets the checks launchplan.CheckPluginCopy
// gives the link's target: a directory nobody else can write, a manifest
// naming niwa, and exactly the tree this niwa binary embeds, the sentinel
// being the one file allowed beside it, holding exactly the bytes apply
// writes. launchplan.CheckPluginCopy itself doesn't fit: it refuses a copy that
// resolves inside the instance unless it is the extracted tree. The copy is never compared with the extracted tree
// or a hash on disk, which the worker could rewrite along with it.
func checkNiwaPluginCopy(path, owner, instancePath string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("its delivery %s can't be resolved: %v", launchplan.QuoteEntry(path), err)
	}
	if launchplan.ReachedThroughLink(instancePath, path, resolved) {
		return fmt.Errorf("its delivery %s is reached through a link inside the instance, to %s, not where apply places its copy; remove that link, then run niwa apply in the instance", launchplan.QuoteEntry(path), launchplan.QuoteEntry(resolved))
	}
	if !workspace.DeliveredTreeCopyIsNiwas(resolved, owner) {
		return fmt.Errorf("its delivery %s is a directory without the sentinel apply writes into its copy, so nothing vouches for what it holds, and niwa apply leaves it alone; remove it, then run niwa apply in the instance", launchplan.QuoteEntry(path))
	}
	if err := launchplan.CheckEnvironmentDir(resolved); err != nil {
		return fmt.Errorf("its copy %s %v; niwa apply in the instance writes niwa's own copy again", launchplan.QuoteEntry(resolved), err)
	}
	manifestName, err := launchplan.ReadPluginName(resolved)
	if err != nil {
		return fmt.Errorf("its copy %s: %v; niwa apply in the instance writes niwa's own copy again", launchplan.QuoteEntry(resolved), err)
	}
	if manifestName != agentplan.NiwaPluginTreeName {
		return fmt.Errorf("the manifest in its copy %s names the plugin %s; niwa apply in the instance writes niwa's own copy again", launchplan.QuoteEntry(resolved), launchplan.QuoteEntry(manifestName))
	}
	sentinel := map[string][]byte{agentplan.TreeMarkerFileName(): workspace.DeliveredTreeSentinel(owner)}
	if diffs := plugin.EmbeddedTreeDifferencesWith(resolved, sentinel); len(diffs) > 0 {
		return fmt.Errorf("its copy %s differs from niwa's own plugin as this niwa carries it: %s. Something changed it after apply placed it there, or a different niwa placed it; niwa apply in the instance writes niwa's own copy again", launchplan.QuoteEntry(resolved), launchplan.NamedDifferences(diffs))
	}
	return nil
}

// ownPluginUnusable builds a refusal of niwa's own plugin as an agent reads
// it from a skills directory. It carries the environment-unusable reason
// word, as the refusal of a Claude Code launch's copy does.
func ownPluginUnusable(format string, args ...any) error {
	return &launchplan.UnusableError{Err: fmt.Errorf(format, args...), Prefix: ownPluginErrorPrefix}
}
