package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
)

// LaunchPluginsFile is the name of the plugin list apply writes under the
// instance's .niwa directory when [claude] leave_user_config is on, and in
// every instance niwa watch stages a session in.
const LaunchPluginsFile = "launch-plugins.json"

// LaunchPluginsSchema is the schema the plugin list carries.
const LaunchPluginsSchema = "niwa.launch-plugins/v1"

// maxLaunchPluginsBytes caps what a reader takes from the plugin list. A list
// of a few dozen plugins is a few kilobytes; anything near this is not a file
// niwa wrote.
const maxLaunchPluginsBytes = 64 * 1024

// LaunchPlugins is the plugin list a dispatch reads under leave_user_config.
// With the setting on, niwa installs nothing into the person's Claude Code
// configuration, so the declared plugins and niwa's own reach a worker as
// plugin directories instead, and this list says where each copy is.
type LaunchPlugins struct {
	Schema string `json:"schema"`
	// Plugins holds the resolved plugins in the order the config declares
	// them, with niwa's own last.
	Plugins []LaunchPlugin `json:"plugins"`
	// Unresolved names each declared plugin whose copy apply couldn't find.
	// A dispatch refuses while it holds anything, since a worker launched
	// without a plugin it was declared has no way to notice.
	Unresolved []string `json:"unresolved"`
}

// LaunchPlugin is one plugin in the list: its name and the absolute path of
// its tree.
type LaunchPlugin struct {
	Name string `json:"name"`
	Root string `json:"root"`
}

// LaunchPluginsPath returns where the plugin list lives in an instance.
func LaunchPluginsPath(instanceRoot string) string {
	return filepath.Join(instanceRoot, StateDir, LaunchPluginsFile)
}

// buildLaunchPlugins puts the plugin list together. entries are the config's
// plugin entries in their declared order; trees are what ResolvePluginTrees
// returned, which it sorts by name, so the order is rebuilt from entries.
// niwaRoot is the path of niwa's own tree, or empty when it couldn't be
// materialized, in which case niwa's own is listed as unresolved.
//
// A name is listed once. A declared plugin that is itself named "niwa" takes
// the place of niwa's own, which matches how a caller's plugin of the same
// name wins at dispatch.
func buildLaunchPlugins(entries []string, trees []agentplan.PluginTree, niwaRoot string) LaunchPlugins {
	roots := make(map[string]string, len(trees))
	for _, t := range trees {
		if _, ok := roots[t.Name]; !ok {
			roots[t.Name] = t.Root
		}
	}

	lp := LaunchPlugins{
		Schema:     LaunchPluginsSchema,
		Plugins:    []LaunchPlugin{},
		Unresolved: []string{},
	}
	seen := make(map[string]bool, len(entries)+1)
	for _, entry := range entries {
		name, _ := splitPluginEntry(entry)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if root, ok := roots[name]; ok {
			lp.Plugins = append(lp.Plugins, LaunchPlugin{Name: name, Root: root})
		} else {
			lp.Unresolved = append(lp.Unresolved, name)
		}
	}

	if !seen[agentplan.NiwaPluginTreeName] {
		if niwaRoot != "" {
			lp.Plugins = append(lp.Plugins, LaunchPlugin{Name: agentplan.NiwaPluginTreeName, Root: niwaRoot})
		} else {
			lp.Unresolved = append(lp.Unresolved, agentplan.NiwaPluginTreeName)
		}
	}
	return lp
}

// syncLaunchPlugins brings an instance's plugin list in line with the
// effective config. With leave_user_config on, or for an instance niwa watch
// stages a session in (review), it materializes niwa's own tree in the
// instance and writes the list from the config's plugin entries and the trees
// apply resolved; a tree that couldn't be materialized is a warning and its
// name goes under unresolved, which a dispatch then refuses on. Otherwise it
// removes a list an earlier apply left.
//
// A review instance gets the list whatever leave_user_config says because a
// staged document session's prompt runs a plugin's command, and the launch
// has to carry that plugin itself: what Claude Code installs from the
// instance's enabledPlugins is best effort and can arrive after the prompt
// runs. The list is still kept off other instances: when dispatch can't read
// an instance's state file, it takes a list it finds there as the setting
// being on.
//
// Nothing here writes outside the instance, so unlike deliverNiwaPlugin it
// doesn't wait on a developer home.
func (a *Applier) syncLaunchPlugins(instanceRoot string, cfg *config.WorkspaceConfig, review bool, entries []string, trees []agentplan.PluginTree, writes *retryWrites, warnings *[]string) error {
	defer writes.begin(LaunchPluginsPath(instanceRoot))()
	if !cfg.LeavesUserConfig() && !review {
		return removeLaunchPlugins(instanceRoot)
	}
	tree := NiwaPluginTreeRoot(instanceRoot)
	done := writes.begin(tree, tree+".staging")
	niwaRoot, err := ensureNiwaPluginTree(instanceRoot)
	done()
	if err != nil {
		*warnings = append(*warnings, fmt.Sprintf("niwa's own plugin tree couldn't be placed in the instance, so a dispatch here is refused until an apply places it: %v", err))
		niwaRoot = ""
	}
	return writeLaunchPlugins(instanceRoot, buildLaunchPlugins(entries, trees, niwaRoot))
}

// writeLaunchPlugins writes the plugin list atomically at mode 0600: a
// temporary file in the same directory, then a rename onto the list, so a
// dispatch reading it never sees half a file.
func writeLaunchPlugins(instanceRoot string, lp LaunchPlugins) error {
	dir := filepath.Join(instanceRoot, StateDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("writing the launch plugin list: %w", err)
	}
	data, err := json.MarshalIndent(lp, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the launch plugin list: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, LaunchPluginsFile+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing the launch plugin list: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the launch plugin list: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the launch plugin list: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the launch plugin list: %w", err)
	}
	if err := os.Rename(tmpName, LaunchPluginsPath(instanceRoot)); err != nil {
		return fmt.Errorf("finalizing the launch plugin list: %w", err)
	}
	return nil
}

// removeLaunchPlugins removes a plugin list an earlier apply left, for an
// apply with the setting off. A list that isn't there is not an error.
func removeLaunchPlugins(instanceRoot string) error {
	if err := os.Remove(LaunchPluginsPath(instanceRoot)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing the launch plugin list: %w", err)
	}
	return nil
}

// ReadLaunchPlugins reads an instance's plugin list the way a dispatch about
// to act on it must. The file is opened without following a symlink and
// without blocking on a special file, and the open handle must be a regular
// file the current user owns at mode 0600: what the list names is put on a
// worker's command line, so a list someone else could have written is
// refused rather than read. The schema must match and no member niwa doesn't
// write may appear. A list that isn't there returns an error wrapping
// os.ErrNotExist.
func ReadLaunchPlugins(instanceRoot string) (LaunchPlugins, error) {
	f, err := os.OpenFile(LaunchPluginsPath(instanceRoot), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LaunchPlugins{}, fmt.Errorf("the launch plugin list is missing: %w", err)
		}
		return LaunchPlugins{}, fmt.Errorf("the launch plugin list can't be opened: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return LaunchPlugins{}, fmt.Errorf("the launch plugin list can't be read: %w", err)
	}
	if !info.Mode().IsRegular() {
		return LaunchPlugins{}, errors.New("the launch plugin list is not a regular file")
	}
	if err := checkOwnerMode(info, 0o600); err != nil {
		return LaunchPlugins{}, fmt.Errorf("the launch plugin list can't be trusted: %v", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLaunchPluginsBytes+1))
	if err != nil {
		return LaunchPlugins{}, fmt.Errorf("the launch plugin list can't be read: %w", err)
	}
	if len(data) > maxLaunchPluginsBytes {
		return LaunchPlugins{}, fmt.Errorf("the launch plugin list is larger than %d bytes", maxLaunchPluginsBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var lp LaunchPlugins
	if err := dec.Decode(&lp); err != nil {
		return LaunchPlugins{}, errors.New("the launch plugin list is malformed")
	}
	if lp.Schema != LaunchPluginsSchema {
		// The value found isn't echoed: a tampered list could make it long.
		return LaunchPlugins{}, fmt.Errorf("the launch plugin list's schema isn't %q", LaunchPluginsSchema)
	}
	return lp, nil
}
