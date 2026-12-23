package cli

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/plugin"
)

// A plugin copy from an instance's launch plugin list reaches a launch as a
// plugin directory, so the session it launches loads its skills and hooks.
// niwa dispatch (mergeDeclaredPlugins), niwa resume and niwa retask
// (checkRecordedDeclaredCopies) and a niwa watch document session
// (documentPluginDir) check each copy with checkLaunchPluginCopy before it
// reaches a command line. Each passes the areas its own session can write and
// says how strictly they apply; the rest of the sequence is the same for all.

// writableArea is a directory a launched session can write, or the one place
// a link may lead, and how a refusal names it.
type writableArea struct {
	desc string
	dir  string
}

// launchPluginCopy is one copy to check.
type launchPluginCopy struct {
	// name is the plugin the copy must hold, by its manifest.
	name string
	// root is the copy's path as the launch plugin list gives it.
	root string
	// instancePath is the instance the session runs in.
	instancePath string
	// instanceRepos names the instance's repos; nil accepts no managed
	// copy at the workspace root (see underManagedMarketplace).
	instanceRepos map[string]bool
	// writable is every area the session can write. A copy that resolves
	// into one is refused, except as linkedOnly says.
	writable []writableArea
	// linkedOnly limits the writable test to a copy reached through a link:
	// a copy under the instance that is a real directory at the path apply
	// listed passes it. Dispatch sets it, so a layout that worked with no
	// link involved keeps working; a watch document session doesn't.
	linkedOnly bool
	// linkTarget, when set, is the one place a link inside the instance may
	// lead: a copy under the instance reached through a link must resolve
	// into it.
	linkTarget *writableArea
	// writer names the session in a refusal: "the session", "the worker".
	writer string
	// exempt, when set, is one resolved path a copy may resolve to even
	// inside a writable area.
	exempt string
	// matchEmbedded holds the copy to the plugin tree this niwa binary
	// embeds, file for file (plugin.EmbeddedTreeDifferences). It is set for
	// niwa's own tree, the one copy exempt lets through inside the instance:
	// where the worker can write a copy, only what it holds can be checked,
	// and the embed is the one reference the worker can't rewrite.
	matchEmbedded bool
}

// maxNamedDifferences is how many of the differences from the embedded tree
// a refusal names before it counts the rest.
const maxNamedDifferences = 3

// checkLaunchPluginCopy checks c as the copy stands now and returns the
// directory it resolves to. A caller that launches through the listed path
// (dispatch, resume, retask) runs it again at every launch; one that launches
// the returned path (a watch document session) never goes through the link.
//
// In order, the listed path must be a clean absolute path (checkEnvironmentEntry),
// lie under the instance or in the workspace root's managed copy of one of
// the instance's repos, both judged as written (underInstance,
// underManagedMarketplace); with its links resolved it must lie in no
// writable area, unless it is the exempt path or linkedOnly lets a real
// directory through; a copy under the instance reached through a link must
// resolve into linkTarget when one is given; and the resolved directory must
// be one no one else can write (checkEnvironmentDir), with a manifest naming
// the plugin; under matchEmbedded, it must then hold exactly the tree this
// niwa embeds.
//
// The error completes a sentence about the plugin; the caller says which
// plugin and why it was being checked.
func checkLaunchPluginCopy(c launchPluginCopy) (string, error) {
	if err := checkEnvironmentEntry("root", c.root); err != nil {
		return "", fmt.Errorf("its copy: %v", err)
	}
	inInstance := underInstance(c.instancePath, c.root)
	if !inInstance && !underManagedMarketplace(c.instancePath, c.root, c.instanceRepos) {
		return "", fmt.Errorf("its copy %s is outside the instance and the workspace's managed copies of its repos", quoteEntry(c.root))
	}
	resolved, err := filepath.EvalSymlinks(c.root)
	if err != nil {
		return "", fmt.Errorf("its copy %s can't be resolved: %v", quoteEntry(c.root), err)
	}
	linked := inInstance && reachedThroughLink(c.instancePath, c.root, resolved)
	realDirPasses := c.linkedOnly && inInstance && !linked
	if !realDirPasses && (c.exempt == "" || resolved != c.exempt) {
		if area, ok := inWritableArea(c.writable, resolved); ok {
			return "", fmt.Errorf("its copy %s resolves to %s, inside %s, where %s can write it; the copy has to live outside the instance, as a repo: marketplace's copy at the workspace root does in a workspace of several instances", quoteEntry(c.root), quoteEntry(resolved), area, c.writer)
		}
	}
	if linked && c.linkTarget != nil {
		if _, ok := inWritableArea([]writableArea{*c.linkTarget}, resolved); !ok {
			return "", fmt.Errorf("its copy %s is a link inside the instance that resolves to %s, outside %s, the one place apply links a shared marketplace to", quoteEntry(c.root), quoteEntry(resolved), c.linkTarget.desc)
		}
	}
	if err := checkEnvironmentDir(resolved); err != nil {
		return "", fmt.Errorf("its copy %s %v", quoteEntry(resolved), err)
	}
	manifestName, err := readPluginName(resolved)
	if err != nil {
		return "", fmt.Errorf("its copy %s: %v", quoteEntry(resolved), err)
	}
	if manifestName != c.name {
		return "", fmt.Errorf("the manifest in its copy %s names the plugin %s", quoteEntry(resolved), quoteEntry(manifestName))
	}
	if c.matchEmbedded {
		if diffs := plugin.EmbeddedTreeDifferences(resolved); len(diffs) > 0 {
			return "", fmt.Errorf("its copy %s differs from niwa's own plugin as this niwa carries it: %s. Something changed it after apply placed it there, or a different niwa placed it; niwa apply in the instance puts niwa's own copy back", quoteEntry(resolved), namedDifferences(diffs))
		}
	}
	return resolved, nil
}

// namedDifferences names the first few differences and counts the rest.
func namedDifferences(diffs []string) string {
	if len(diffs) <= maxNamedDifferences {
		return strings.Join(diffs, "; ")
	}
	return fmt.Sprintf("%s; and %d more", strings.Join(diffs[:maxNamedDifferences], "; "), len(diffs)-maxNamedDifferences)
}

// reachedThroughLink reports whether root, a clean path under the instance,
// resolves somewhere other than the same place under the instance with the
// instance's own links resolved: that is, whether a link below the instance
// was followed. A link above the instance, such as a temp directory reached
// through one, doesn't count.
func reachedThroughLink(instancePath, root, resolved string) bool {
	inst, err := filepath.EvalSymlinks(instancePath)
	if err != nil {
		return true
	}
	base := filepath.Clean(instancePath)
	if !withinDir(base, root) {
		base = inst
	}
	rel, err := filepath.Rel(base, root)
	if err != nil {
		return true
	}
	return filepath.Join(inst, rel) != resolved
}

// inWritableArea reports whether resolved, a path with its links resolved,
// lies in one of areas. Each area is compared as written and with its own
// links resolved, so a link in the area's path doesn't hide the overlap. It
// returns the area's description.
func inWritableArea(areas []writableArea, resolved string) (string, bool) {
	for _, a := range areas {
		if a.dir == "" {
			continue
		}
		dir := filepath.Clean(a.dir)
		if withinDir(dir, resolved) {
			return a.desc, true
		}
		if r, err := filepath.EvalSymlinks(dir); err == nil && withinDir(r, resolved) {
			return a.desc, true
		}
	}
	return "", false
}
