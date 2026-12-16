package cli

import (
	"fmt"
	"path/filepath"
)

// A plugin copy from an instance's launch plugin list reaches a launch as a
// plugin directory, so the session it launches loads its skills and hooks.
// niwa dispatch (mergeDeclaredPlugins) and a niwa watch document session
// (documentPluginDir) check each copy with checkLaunchPluginCopy before it
// reaches a command line. Each passes the areas its own session can write;
// the rest of the sequence is the same for both.

// writableArea is a directory a launched session can write, and how a
// refusal names it.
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
	// into one is refused.
	writable []writableArea
	// writer names the session in a refusal: "the session", "the worker".
	writer string
	// exempt, when set, is one resolved path a copy may resolve to even
	// inside a writable area.
	exempt string
}

// checkLaunchPluginCopy checks c and returns the directory the launch is to
// name: the copy with every link resolved, never the listed path. A link
// inside the instance is the session's to replace, so the launch mustn't go
// through it.
//
// In order, the listed path must be a clean absolute path (checkEnvironmentEntry),
// lie under the instance or in the workspace root's managed copy of one of
// the instance's repos, both judged as written (underInstance,
// underManagedMarketplace); with its links resolved it must lie in no
// writable area unless it is the exempt path; and the resolved directory
// must be one no one else can write (checkEnvironmentDir), with a manifest
// naming the plugin.
//
// The error completes a sentence about the plugin, starting "its copy"; the
// caller says which plugin and why it was being checked.
func checkLaunchPluginCopy(c launchPluginCopy) (string, error) {
	if err := checkEnvironmentEntry("root", c.root); err != nil {
		return "", fmt.Errorf("its copy: %v", err)
	}
	if !underInstance(c.instancePath, c.root) && !underManagedMarketplace(c.instancePath, c.root, c.instanceRepos) {
		return "", fmt.Errorf("its copy %s is outside the instance and the workspace's managed copies of its repos", quoteEntry(c.root))
	}
	resolved, err := filepath.EvalSymlinks(c.root)
	if err != nil {
		return "", fmt.Errorf("its copy %s can't be resolved: %v", quoteEntry(c.root), err)
	}
	if c.exempt == "" || resolved != c.exempt {
		if area, ok := inWritableArea(c.writable, resolved); ok {
			return "", fmt.Errorf("its copy %s resolves to %s, inside %s, where %s can write it; the copy has to live outside the instance, as a repo: marketplace's copy at the workspace root does in a workspace of several instances", quoteEntry(c.root), quoteEntry(resolved), area, c.writer)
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
	return resolved, nil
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
