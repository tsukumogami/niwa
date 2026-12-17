package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ownPluginErrorPrefix starts a dispatch refusal of niwa's own plugin as an
// agent reads it out of a skills directory.
const ownPluginErrorPrefix = "niwa: error: niwa's own plugin: "

// checkDeliveredNiwaPlugin checks niwa's own plugin where an agent that
// reads skills out of a delivered tree will load it, before a launch of that
// agent in the instance at instancePath. It is the Codex counterpart of the
// check a Claude Code launch's plugin directory gets (declaredCopyCheck), and
// refuses the same way.
//
// Apply delivers the tree to such an agent as a link in the instance root's
// skills directory (.codex/skills/niwa for Codex) to the tree it extracts at
// .niwa/plugin/niwa. Both sit in the instance, which the worker can write, so
// two things are checked, as they stand now. The delivery must be that link
// and nothing else: resolved, it has to lead to niwa's own tree in this
// instance. A real directory there is refused too, since nothing but the
// link's target is held to the embedded tree. Then the tree itself gets the
// check a Claude Code launch gives it: a real directory, not open to
// everyone, with a manifest naming niwa, holding exactly the tree this niwa
// binary embeds.
//
// An agent that takes no delivered tree (Claude Code, whose skills come
// through its own plugin system) is checked for nothing here. Neither is an
// instance with nothing at the delivery path, since the agent then loads no
// copy of niwa's plugin from it. Every refusal is an *errEnvironmentUnusable.
func checkDeliveredNiwaPlugin(ag agent.Agent, instancePath string) error {
	tree := workspace.NiwaPluginTreeRoot(instancePath)
	plan, err := agentplan.For(ag).NiwaPluginPlan(agentplan.NiwaPluginInputs{Dir: instancePath, Source: tree})
	if err != nil {
		return ownPluginUnusable("%v", err)
	}
	for _, e := range plan.Entries {
		if err := checkNiwaPluginDelivery(e.Path, tree, instancePath); err != nil {
			return ownPluginUnusable("plugin %s: %v", quoteEntry(agentplan.NiwaPluginTreeName), err)
		}
	}
	return nil
}

// checkNiwaPluginDelivery checks one delivery path: absent, or a link that
// resolves to niwa's own tree in the instance, which then passes the check
// on that tree. The error completes a sentence about the plugin.
func checkNiwaPluginDelivery(path, tree, instancePath string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("its delivery %s can't be read: %v", quoteEntry(path), err)
	case info.Mode()&fs.ModeSymlink == 0:
		return fmt.Errorf("its delivery %s is not the link apply places there, so nothing vouches for what it holds; niwa apply in the instance puts the link back", quoteEntry(path))
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("its delivery %s can't be resolved: %v", quoteEntry(path), err)
	}
	own := niwaOwnTreeResolved(instancePath)
	if own == "" || resolved != own {
		return fmt.Errorf("its delivery %s leads to %s, not to niwa's own copy in the instance; niwa apply in the instance puts the link back", quoteEntry(path), quoteEntry(resolved))
	}
	_, err = checkLaunchPluginCopy(declaredCopyCheck(agentplan.NiwaPluginTreeName, tree, instancePath, nil))
	return err
}

// ownPluginUnusable builds a refusal of niwa's own plugin as an agent reads
// it from a skills directory. It carries the environment-unusable reason
// word, as the refusal of a Claude Code launch's copy does.
func ownPluginUnusable(format string, args ...any) error {
	return &errEnvironmentUnusable{err: fmt.Errorf(format, args...), prefix: ownPluginErrorPrefix}
}
