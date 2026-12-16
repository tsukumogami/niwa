package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// documentPluginErrorPrefix starts every refusal documentPluginDir returns,
// so a person reading a pass's output sees at once which plugin the staged
// session would have lacked.
const documentPluginErrorPrefix = "a staged document session needs the workflow plugin"

// errDocumentPluginUnavailable is a refusal to stage a document session
// because the workflow plugin its prompt runs can't be given to it.
type errDocumentPluginUnavailable struct {
	plugin string
	cause  error
}

func (e *errDocumentPluginUnavailable) Error() string {
	return fmt.Sprintf("%s %s, which provides its /%s:%s command, but %v",
		documentPluginErrorPrefix, quoteEntry(e.plugin), e.plugin, watch.DocumentCommand, e.cause)
}

func (e *errDocumentPluginUnavailable) Unwrap() error { return e.cause }

// documentPluginDir returns the copy of the workflow plugin a staged document
// session is launched with, as a plugin directory. The copy is the one apply
// listed for the instance in its launch plugin list (apply writes that list
// for every instance niwa watch provisions), and it gets the checks dispatch
// gives a declared plugin's copy before it reaches a command line
// (mergeDeclaredPlugins): a clean absolute path under the instance or the
// workspace's managed copy of one of the instance's repos, a directory no
// one else can write, and a manifest naming the plugin. It must also hold the
// command the prompt runs, as a skill or a command file.
//
// The session reads the copy and must not be able to write it, since it
// works on an untrusted document and a rewritten skill or hook would run in
// its next turn. Its Bash sandbox and write guard let it write the instance
// and its koto store's live directory, so the copy, with every link
// resolved, must lie outside both the instance and the koto stores root
// (storesRoot, KotoStore.StoresRoot). The workspace root's managed copy of a
// repo: marketplace does, and so does an in-instance marketplace entry that
// links into Claude Code's plugin store; a marketplace fetched into the
// instance as a real directory doesn't, and is refused. The path returned is
// the resolved one these checks ran on, never the listed one: a link inside
// the instance is the session's to replace, so the launch mustn't go through
// it. Nothing here changes the instance's settings or what the sandbox
// allows.
//
// Only this one plugin is passed. Every failure is an
// *errDocumentPluginUnavailable naming the plugin, and the caller refuses
// the stage before anything launches.
func documentPluginDir(instancePath, storesRoot string) (string, error) {
	name := watch.DocumentPlugin
	refuse := func(format string, args ...any) (string, error) {
		return "", &errDocumentPluginUnavailable{plugin: name, cause: fmt.Errorf(format, args...)}
	}

	lp, err := workspace.ReadLaunchPlugins(instancePath)
	if err != nil {
		return refuse("%v", err)
	}
	for _, u := range lp.Unresolved {
		if u == name {
			return refuse("no copy of it was found when the instance was prepared; check that the workspace config declares it and its marketplace can be reached")
		}
	}
	var root string
	found := 0
	for _, p := range lp.Plugins {
		if p.Name == name {
			root = p.Root
			found++
		}
	}
	switch found {
	case 0:
		return refuse("the workspace config doesn't declare it in [claude] plugins")
	case 1:
	default:
		return refuse("the launch plugin list names it more than once")
	}

	if err := checkEnvironmentEntry("root", root); err != nil {
		return refuse("its copy: %v", err)
	}
	var instanceRepos map[string]bool
	if state, err := workspace.LoadState(instancePath); err == nil {
		instanceRepos = make(map[string]bool, len(state.Repos))
		for repo := range state.Repos {
			instanceRepos[repo] = true
		}
	}
	if !underInstance(instancePath, root) && !underManagedMarketplace(instancePath, root, instanceRepos) {
		return refuse("its copy %s is outside the instance and the workspace's managed copies of its repos", quoteEntry(root))
	}
	if storesRoot == "" {
		return refuse("the session's koto stores root is unknown, so its copy %s can't be checked against what the session can write", quoteEntry(root))
	}
	// From here on only the resolved path is used: the listed one may run
	// through a link inside the instance, which the session could replace
	// after this check with a directory of its own.
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return refuse("its copy %s can't be resolved: %v", quoteEntry(root), err)
	}
	if area, ok := sessionWritableArea(instancePath, storesRoot, resolved); ok {
		return refuse("its copy %s resolves to %s, inside %s, where the session can write it; the copy has to live outside the instance, as a repo: marketplace's copy at the workspace root does in a workspace of several instances", quoteEntry(root), quoteEntry(resolved), area)
	}
	root = resolved
	if err := checkEnvironmentDir(root); err != nil {
		return refuse("its copy %s %v", quoteEntry(root), err)
	}
	manifestName, err := readPluginName(root)
	if err != nil {
		return refuse("its copy %s: %v", quoteEntry(root), err)
	}
	if manifestName != name {
		return refuse("the manifest in its copy %s names the plugin %s", quoteEntry(root), quoteEntry(manifestName))
	}
	if !pluginHasCommand(root, watch.DocumentCommand) {
		return refuse("its copy %s has no %s command", quoteEntry(root), watch.DocumentCommand)
	}
	return root, nil
}

// sessionWritableArea reports whether resolved, a path with its links
// resolved, lies in an area a staged document session can write: the
// instance, or the koto stores root its live directory sits in. Each area is
// compared as written and with its own links resolved, so a link in the
// area's path doesn't hide the overlap. It returns the area's description.
func sessionWritableArea(instancePath, storesRoot, resolved string) (string, bool) {
	for _, a := range []struct{ desc, dir string }{
		{"the instance", instancePath},
		{"the koto stores", storesRoot},
	} {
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

// pluginHasCommand reports whether a plugin tree provides command, as a
// skill (skills/<command>/SKILL.md) or a command file (commands/<command>.md),
// the two places Claude Code reads a plugin's slash commands from.
func pluginHasCommand(root, command string) bool {
	for _, rel := range []string{
		filepath.Join("skills", command, "SKILL.md"),
		filepath.Join("commands", command+".md"),
	} {
		if info, err := os.Stat(filepath.Join(root, rel)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}
