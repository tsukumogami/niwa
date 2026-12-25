package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/observe"
)

// Whether a session's permission prompts have another owner. A session
// dispatched with `niwa dispatch --environment` plugin_dirs loads each of those
// plugins, and a plugin whose hooks install a PermissionRequest hook gets
// every permission request the session raises before a person in the session
// sees it. A tool that dispatches sessions that way (a desktop app holding
// each request open on a card, say) owns those prompts, and the observer must
// never stop the session under it. No plugin is recognised by name: any
// PermissionRequest hook in any recorded plugin directory counts.

// permissionRequestEvent is the hook event a prompt's owner installs.
const permissionRequestEvent = "PermissionRequest"

// pluginHooksDefault is where a plugin keeps its hooks when its manifest names
// none, relative to the plugin directory.
var pluginHooksDefault = filepath.Join("hooks", "hooks.json")

// pluginRootVar is the variable a plugin's manifest may start a hooks path
// with, standing for the plugin directory.
const pluginRootVar = "${CLAUDE_PLUGIN_ROOT}"

// maxPluginHooksBytes bounds a hooks document read. A real one is a few
// kilobytes.
const maxPluginHooksBytes = 1 << 20

// observerPromptOwner reads whether m's session's permission prompts have
// another owner, from the plugin directories its launch record holds, found
// under the id niwa's records name. A session whose launch record can't be
// found or read, or any of whose plugin directories can't be read, reads
// unreadable, so the observer leaves it alone.
func observerPromptOwner(m observe.Marker) observe.PromptOwner {
	rec, ok := launchRecordForSession(m.WorkspaceRoot, m.Recorded())
	if !ok {
		return observe.PromptOwnerUnreadable
	}
	owned, err := pluginDirsHoldPermissionHook(launchplan.RecordedPluginDirs(rec))
	switch {
	case err != nil:
		return observe.PromptOwnerUnreadable
	case owned:
		return observe.PromptOwnerOther
	}
	return observe.PromptOwnerNone
}

// pluginDirsHoldPermissionHook reports whether any of dirs installs a
// PermissionRequest hook. It reads every directory, so an error in one after
// another that holds a hook still reports the hook: owned settles the
// question either way.
func pluginDirsHoldPermissionHook(dirs []string) (bool, error) {
	var errs []error
	for _, dir := range dirs {
		owned, err := pluginHoldsPermissionHook(dir)
		if owned {
			return true, nil
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return false, errors.Join(errs...)
}

// pluginHoldsPermissionHook reports whether the plugin at dir installs a
// PermissionRequest hook, reading its hooks where the harness reads them:
// hooks/hooks.json when it exists, and whatever the manifest's hooks field
// names, a path, a list of paths or an inline document. The manifest must
// exist and parse, as dispatch required. A hooks path outside dir, a file
// that isn't a regular file, a document that doesn't parse or a value of a
// shape the harness doesn't take is an error.
func pluginHoldsPermissionHook(dir string) (bool, error) {
	data, err := readBoundedRegularFile(filepath.Join(dir, launchplan.PluginManifestPath), launchplan.MaxPluginManifestBytes)
	if err != nil {
		return false, fmt.Errorf("plugin %s: %w", dir, err)
	}
	var manifest struct {
		Hooks json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return false, fmt.Errorf("plugin %s: %s is not a JSON object", dir, launchplan.PluginManifestPath)
	}
	var docs [][]byte
	switch data, err := readBoundedRegularFile(filepath.Join(dir, pluginHooksDefault), maxPluginHooksBytes); {
	case err == nil:
		docs = append(docs, data)
	case !errors.Is(err, os.ErrNotExist):
		return false, fmt.Errorf("plugin %s: %w", dir, err)
	}
	named, inline, err := manifestHooks(manifest.Hooks)
	if err != nil {
		return false, fmt.Errorf("plugin %s: %w", dir, err)
	}
	if inline != nil {
		docs = append(docs, inline)
	}
	for _, p := range named {
		path, err := pluginHooksPath(dir, p)
		if err != nil {
			return false, fmt.Errorf("plugin %s: %w", dir, err)
		}
		data, err := readBoundedRegularFile(path, maxPluginHooksBytes)
		if err != nil {
			return false, fmt.Errorf("plugin %s: %w", dir, err)
		}
		docs = append(docs, data)
	}
	for _, doc := range docs {
		owned, err := hooksDocumentHoldsPermission(doc)
		if err != nil {
			return false, fmt.Errorf("plugin %s: %w", dir, err)
		}
		if owned {
			return true, nil
		}
	}
	return false, nil
}

// maxManifestHooksPaths bounds the hooks paths a manifest may name. A
// manifest naming more is read as unreadable, so the session is left alone
// rather than costing a pass an unbounded number of file reads.
const maxManifestHooksPaths = 16

// manifestHooks splits a manifest's hooks field into the paths it names and
// the inline document it holds. An absent or null field names nothing, and
// more than maxManifestHooksPaths paths is an error.
func manifestHooks(raw json.RawMessage) (paths []string, inline []byte, err error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil, nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}, nil, nil
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		if len(many) > maxManifestHooksPaths {
			return nil, nil, fmt.Errorf("%s names %d hooks paths, more than the %d read", launchplan.PluginManifestPath, len(many), maxManifestHooksPaths)
		}
		return many, nil, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		return nil, raw, nil
	}
	return nil, nil, fmt.Errorf("%s holds a hooks value that is neither a path, a list of paths nor an object", launchplan.PluginManifestPath)
}

// pluginHooksPath resolves a hooks path a manifest names against the plugin
// directory, refusing one that leaves it.
func pluginHooksPath(dir, p string) (string, error) {
	if rest, ok := strings.CutPrefix(p, pluginRootVar); ok {
		p = "." + rest
	}
	if p == "" || filepath.IsAbs(p) {
		return "", fmt.Errorf("%s names a hooks path %q outside the plugin", launchplan.PluginManifestPath, p)
	}
	rel := filepath.Clean(p)
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s names a hooks path %q outside the plugin", launchplan.PluginManifestPath, p)
	}
	return filepath.Join(dir, rel), nil
}

// hooksDocumentHoldsPermission reports whether a hooks document installs a
// PermissionRequest hook: the event under its hooks object, as hooks.json
// holds it, or at its top level, as an inline manifest value may. A
// PermissionRequest entry of any value counts, so a hook the harness would
// read in a way niwa doesn't expect still leaves the session alone.
func hooksDocumentHoldsPermission(data []byte) (bool, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return false, errors.New("a hooks document is not a JSON object")
	}
	if _, ok := doc[permissionRequestEvent]; ok {
		return true, nil
	}
	raw, ok := doc["hooks"]
	if !ok {
		return false, nil
	}
	var events map[string]json.RawMessage
	if err := json.Unmarshal(raw, &events); err != nil {
		return false, errors.New("a hooks document's hooks value is not a JSON object")
	}
	_, ok = events[permissionRequestEvent]
	return ok, nil
}

// readBoundedRegularFile reads the regular file at path, at most limit bytes.
// It opens without blocking and checks the open handle, so a FIFO put in its
// place can't hang the pass. A file that doesn't exist wraps os.ErrNotExist.
func readBoundedRegularFile(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, limit)
	}
	return data, nil
}
