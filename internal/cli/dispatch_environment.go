package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/pluginstore"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The caller's launch environment.
//
// `niwa dispatch --environment <file|->` hands a worker PATH directories, put
// first on its PATH, and plugin directories, loaded with the agent's plugin
// directory flag. resolveLaunchEnvironment reads and checks the document
// before dispatch creates anything, so every input niwa can't use is refused
// while there is still nothing to roll back.

// maxEnvironmentBytes is the most an --environment read takes. A document
// larger than this is refused rather than cut.
const maxEnvironmentBytes = 64 << 10

// maxPluginManifestBytes is the most a plugin manifest read takes.
const maxPluginManifestBytes = 64 << 10

// maxQuotedEntryRunes is how much of a rejected value a message quotes. A
// rejected value is the text most likely to hold something a terminal would
// act on, so it is escaped and cut rather than printed as given.
const maxQuotedEntryRunes = 80

// pluginManifestPath is where a plugin directory names its plugin, relative
// to the directory.
var pluginManifestPath = filepath.Join(".claude-plugin", "plugin.json")

// The document's two fields, as they appear in messages.
const (
	environmentPathField   = "path"
	environmentPluginField = "plugin_dirs"
)

// launchEnvironment is a checked --environment: the PATH directories and the
// plugin directories, each the string the caller wrote, and the plugin name
// each plugin directory's manifest gives, in the same order.
type launchEnvironment struct {
	PathDirs    []string
	PluginDirs  []string
	PluginNames []string
}

// environmentDocument is the --environment document's shape. The decoder
// refuses any other field.
type environmentDocument struct {
	Path       []string `json:"path"`
	PluginDirs []string `json:"plugin_dirs"`
}

// errEnvironmentUnusable is every refusal of a launch environment. Its reason
// word is environment-unusable, so a --json refusal names it with no change
// to the refusal path.
//
// err holds the problem alone. Error() puts the flag in front of it, which is
// what dispatch prints; resume and retask, which check a recorded environment
// the user never passed a flag for, quote Problem() instead.
type errEnvironmentUnusable struct {
	err error
	// prefix replaces environmentErrorPrefix in Error() when set, for a
	// refusal of something other than the caller's --environment.
	prefix string
}

// environmentErrorPrefix starts every dispatch refusal of a launch
// environment.
const environmentErrorPrefix = "niwa: error: --environment: "

// declaredPluginsErrorPrefix starts a dispatch refusal of the declared
// plugins a leave_user_config workspace hands its worker.
const declaredPluginsErrorPrefix = "niwa: error: declared plugins: "

func (e *errEnvironmentUnusable) Error() string {
	if e.prefix != "" {
		return e.prefix + e.err.Error()
	}
	return environmentErrorPrefix + e.err.Error()
}

func (e *errEnvironmentUnusable) Unwrap() error { return e.err }

// Problem is the refusal without the flag in front of it.
func (e *errEnvironmentUnusable) Problem() string { return e.err.Error() }

// RefusalReason is the word a niwa.refusal/v1 document carries.
func (e *errEnvironmentUnusable) RefusalReason() string {
	return clidoc.ReasonEnvironmentUnusable
}

// environmentUnusable builds a refusal of a launch environment.
func environmentUnusable(format string, args ...any) error {
	return &errEnvironmentUnusable{err: fmt.Errorf(format, args...)}
}

// declaredPluginsUnusable builds a refusal of the declared plugins. It is an
// *errEnvironmentUnusable, so it carries the same reason word.
func declaredPluginsUnusable(format string, args ...any) error {
	return &errEnvironmentUnusable{err: fmt.Errorf(format, args...), prefix: declaredPluginsErrorPrefix}
}

// mergeDeclaredPlugins adds the plugin list apply wrote for a
// leave_user_config instance to the caller's launch environment: the
// caller's plugin directories first, then each listed plugin whose name the
// caller didn't already supply, niwa's own last as the list holds it. The
// caller's PATH directories pass through as they are. It returns callerEnv
// itself when the list adds nothing.
//
// Each listed copy is checked by checkLaunchPluginCopy, the check a staged
// document session's copy gets, as declaredCopyCheck sets it up: listed
// under the instance, or in the workspace root's managed copy of one of the
// instance's repos, where a repo: marketplace's plugins live (see
// underManagedMarketplace; instanceRepos is nil when the instance state
// can't be read, and then no managed copy is accepted), both judged on the
// clean path as written. Then every link is resolved. A copy under the
// instance reached through a link must resolve into the host plugin store
// under ~/.niwa, which is how a shared marketplace appears in an instance,
// and never into the instance itself, where the worker could write it
// (dispatchWorkerWritableAreas). A copy named niwa inside the instance must
// be niwa's own tree where apply extracts it (niwaOwnTreeResolved). The
// resolved directory must not be writable by everyone and must hold a
// manifest naming that plugin. The merged list, and so the launch and its
// record, carries each copy's path as listed: resume and retask run the same
// check on it again, so a copy apply has since replaced is followed and one
// whose link now leads somewhere the worker can write is refused. A list
// that is missing, can't be trusted, or holds an unresolved plugin the
// caller doesn't supply refuses the launch, naming the plugin where there is
// one. Every refusal is an *errEnvironmentUnusable.
func mergeDeclaredPlugins(callerEnv *launchEnvironment, instancePath string, instanceRepos map[string]bool) (*launchEnvironment, error) {
	lp, err := workspace.ReadLaunchPlugins(instancePath)
	if err != nil {
		return nil, declaredPluginsUnusable("%v", err)
	}
	supplied := make(map[string]bool)
	if callerEnv != nil {
		for _, name := range callerEnv.PluginNames {
			supplied[name] = true
		}
	}

	// An unresolved plugin the caller supplies needs no copy of niwa's: the
	// caller's wins, as it does over a resolved one.
	var quoted []string
	for _, name := range lp.Unresolved {
		if !supplied[name] {
			quoted = append(quoted, quoteEntry(name))
		}
	}
	if len(quoted) > 0 {
		return nil, declaredPluginsUnusable("no copy of the plugin %s was found when the instance was prepared, so the worker can't be given it", strings.Join(quoted, ", "))
	}

	var dirs, names []string
	seen := make(map[string]bool, len(lp.Plugins))
	for _, p := range lp.Plugins {
		if strings.TrimSpace(p.Name) == "" {
			return nil, declaredPluginsUnusable("the launch plugin list holds a plugin with no name")
		}
		if seen[p.Name] {
			return nil, declaredPluginsUnusable("the launch plugin list names the plugin %s more than once", quoteEntry(p.Name))
		}
		seen[p.Name] = true
		if supplied[p.Name] {
			continue
		}
		if _, err := checkLaunchPluginCopy(declaredCopyCheck(p.Name, p.Root, instancePath, instanceRepos)); err != nil {
			return nil, declaredPluginsUnusable("plugin %s: %v", quoteEntry(p.Name), err)
		}
		dirs = append(dirs, p.Root)
		names = append(names, p.Name)
	}
	if len(dirs) == 0 {
		return callerEnv, nil
	}

	merged := &launchEnvironment{}
	if callerEnv != nil {
		merged.PathDirs = callerEnv.PathDirs
		merged.PluginDirs = append(merged.PluginDirs, callerEnv.PluginDirs...)
		merged.PluginNames = append(merged.PluginNames, callerEnv.PluginNames...)
	}
	merged.PluginDirs = append(merged.PluginDirs, dirs...)
	merged.PluginNames = append(merged.PluginNames, names...)
	return merged, nil
}

// declaredCopyCheck is the check a declared plugin's copy gets for a
// dispatched worker, at dispatch and again at every resume and retask: the
// worker can write its instance, but only a copy reached through a link is
// judged by that, since a real directory the worker could write was accepted
// before resolving links was part of the check and still is. A link inside
// the instance must lead into the workspace's host plugin store, where apply
// links a shared marketplace. niwa's own name is held to more: a copy named
// niwa inside the instance passes only as the real directory apply extracts
// at .niwa/plugin/niwa, and only while it holds exactly the tree this niwa
// binary embeds. The worker can write that directory, so its place proves
// nothing about its content; the embed is the reference because the worker
// can't change the running binary, where a copy, manifest or hash on disk
// would be the worker's to rewrite along with the tree.
func declaredCopyCheck(name, root, instancePath string, instanceRepos map[string]bool) launchPluginCopy {
	c := launchPluginCopy{
		name:          name,
		root:          root,
		instancePath:  instancePath,
		instanceRepos: instanceRepos,
		writable:      dispatchWorkerWritableAreas(instancePath),
		linkedOnly:    name != agentplan.NiwaPluginTreeName,
		linkTarget:    &writableArea{"the workspace's host plugin store", hostPluginStoreDir(instancePath)},
		writer:        "the worker",
	}
	if name == agentplan.NiwaPluginTreeName && root == workspace.NiwaPluginTreeRoot(instancePath) {
		c.exempt = niwaOwnTreeResolved(instancePath)
		c.matchEmbedded = true
	}
	return c
}

// hostPluginStoreDir is the workspace's host plugin store,
// ~/.niwa/w-<key>/plugins, where apply holds a shared marketplace's release
// and links each instance to it. It is empty when the home can't be found,
// and then no link inside the instance is accepted. The home comes from the
// enginebase.HomeDir seam, so a test that points it at a fixture home finds the
// store there.
func hostPluginStoreDir(instancePath string) string {
	home := enginebase.HomeDir()
	if home == "" {
		return ""
	}
	return pluginstore.Dir(home, filepath.Dir(filepath.Clean(instancePath)))
}

// dispatchWorkerWritableAreas is where a dispatched worker can write, for the
// check on a declared plugin's copy: its instance. The worker runs there, and
// Claude Code's edit permissions cover it by default. niwa gives a
// dispatched worker no sandbox, write guard or koto store, so there is no
// narrower or wider list niwa itself enforces; a worker given
// bypassPermissions can write beyond the instance, and this check doesn't
// claim otherwise.
func dispatchWorkerWritableAreas(instancePath string) []writableArea {
	return []writableArea{{"the instance", instancePath}}
}

// niwaOwnTreeResolved is the one path inside the instance a declared copy
// may resolve to: niwa's own plugin tree where apply extracts it, under the
// instance with the instance's own links resolved. Refusing it would refuse
// every leave_user_config dispatch, since apply always places it there. It
// is empty when the instance can't be resolved, which exempts nothing.
func niwaOwnTreeResolved(instancePath string) string {
	inst, err := filepath.EvalSymlinks(instancePath)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(filepath.Clean(instancePath), workspace.NiwaPluginTreeRoot(instancePath))
	if err != nil {
		return ""
	}
	return filepath.Join(inst, rel)
}

// underInstance reports whether path sits under the instance, compared as
// written or against the instance's own path with its links resolved. The
// path must be clean as written: apply writes clean roots, and a "." or ".."
// element would let a link inside the instance stand for its target's
// parent. The path itself is never resolved, so a copy that is a link into
// the host plugin store still counts as under the instance it appears in.
func underInstance(instancePath, path string) bool {
	if path != filepath.Clean(path) {
		return false
	}
	if withinDir(filepath.Clean(instancePath), path) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(instancePath)
	return err == nil && withinDir(resolved, path)
}

// underManagedMarketplace reports whether path is in the workspace root's
// managed copy of one of the instance's repos. Apply lists a repo:
// marketplace's plugins there, since niwa keeps one copy of each such repo
// for the whole workspace rather than one per instance. Every condition must
// hold:
//
//   - the instance's parent is a workspace root, whose managed copies live
//     under <root>/.niwa/marketplaces;
//   - path is clean as written, so no "." or ".." element and no doubled
//     separator;
//   - as written, path is <root>/.niwa/marketplaces/<repo>/current or below
//     it, with <repo> one of instanceRepos;
//   - with every link resolved, path lies inside that repo's own checkouts
//     directory, <root>/.niwa/marketplaces/<repo>/checkouts, resolved too, so
//     neither the current link nor anything below it can lead elsewhere.
func underManagedMarketplace(instancePath, path string, instanceRepos map[string]bool) bool {
	root := workspace.InstanceManagedMarketplacesRoot(filepath.Clean(instancePath))
	if root == "" || path != filepath.Clean(path) {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 || parts[1] != workspace.ManagedMarketplaceCurrentLink {
		return false
	}
	repo := parts[0]
	if repo == "." || repo == ".." || !instanceRepos[repo] {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	checkouts, err := filepath.EvalSymlinks(filepath.Join(root, repo, workspace.ManagedMarketplaceCheckoutsDir))
	if err != nil {
		return false
	}
	return resolved != checkouts && withinDir(checkouts, resolved)
}

// withinDir reports whether path is dir or lies below it, both clean.
func withinDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// quoteEntry escapes s and cuts it to its last maxQuotedEntryRunes, so a
// message can name a rejected value without printing a control character or
// repeating a long input. The end is kept because the values it quotes are
// mostly paths, and a path's last element is the one that names it.
func quoteEntry(s string) string {
	r := []rune(s)
	if len(r) > maxQuotedEntryRunes {
		return "..." + strconv.Quote(string(r[len(r)-maxQuotedEntryRunes:]))
	}
	return strconv.Quote(s)
}

// quoteMessage is quoteEntry for a message rather than a path: it keeps the
// first maxQuotedEntryRunes, where a message says what went wrong.
func quoteMessage(s string) string {
	r := []rune(s)
	if len(r) > maxQuotedEntryRunes {
		return strconv.Quote(string(r[:maxQuotedEntryRunes])) + "..."
	}
	return strconv.Quote(s)
}

// resolveLaunchEnvironment reads and checks the --environment document named
// by source, a file path or "-" for stdin, for a worker of agent ag launched
// by spec. It returns nil when source is empty, or when the document names no
// directory at all and the agent can carry an environment, so such a launch is
// the one it was before the flag existed; an agent that can't is refused even
// for an empty document. Every refusal is an *errEnvironmentUnusable.
//
// The checks run in a fixed order: the read, the decode, the agent's
// capability, each entry's shape, duplicates within each list, then the
// filesystem and the plugin manifests (checkEnvironmentDirs).
func resolveLaunchEnvironment(source string, stdin io.Reader, ag agent.Agent, spec agentplan.LaunchSpec) (*launchEnvironment, error) {
	if source == "" {
		return nil, nil
	}
	data, err := readEnvironmentSource(source, stdin)
	if err != nil {
		return nil, err
	}
	doc, err := decodeEnvironmentDocument(data)
	if err != nil {
		return nil, err
	}

	decl, err := agentplan.Lookup(agentplan.DispatchLaunchEnvironment, ag)
	if err != nil {
		return nil, environmentUnusable("%v", err)
	}
	if decl.State != agentplan.StateImplemented {
		return nil, environmentUnusable("the %q agent can't carry a launch environment: %s", ag, decl.Reason)
	}
	if spec.Flags.Settings == "" || spec.Flags.PluginDir == "" {
		return nil, environmentUnusable("the %q agent declares no flag to carry a launch environment with", ag)
	}

	if len(doc.Path) == 0 && len(doc.PluginDirs) == 0 {
		return nil, nil
	}
	for _, list := range []struct {
		field   string
		entries []string
	}{
		{environmentPathField, doc.Path},
		{environmentPluginField, doc.PluginDirs},
	} {
		seen := make(map[string]bool, len(list.entries))
		for _, entry := range list.entries {
			if err := checkEnvironmentEntry(list.field, entry); err != nil {
				return nil, environmentUnusable("%v", err)
			}
			if seen[entry] {
				return nil, environmentUnusable("%s entry %s is listed more than once", list.field, quoteEntry(entry))
			}
			seen[entry] = true
		}
	}

	names, err := checkEnvironmentDirs(doc.Path, doc.PluginDirs)
	if err != nil {
		return nil, err
	}
	return &launchEnvironment{
		PathDirs:    doc.Path,
		PluginDirs:  doc.PluginDirs,
		PluginNames: names,
	}, nil
}

// readEnvironmentSource reads the document from source, refusing anything
// that isn't a regular file (or stdin for "-"), an empty document and one
// over maxEnvironmentBytes. A named file is opened without blocking, so a
// FIFO is refused instead of waited on.
func readEnvironmentSource(source string, stdin io.Reader) ([]byte, error) {
	var r io.Reader
	if source == "-" {
		if stdin == nil {
			return nil, environmentUnusable("standard input can't be read")
		}
		r = stdin
	} else {
		f, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, environmentUnusable("can't read %s: %v", quoteEntry(source), pathErrCause(err))
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, environmentUnusable("can't read %s: %v", quoteEntry(source), err)
		}
		if !info.Mode().IsRegular() {
			return nil, environmentUnusable("%s is not a regular file", quoteEntry(source))
		}
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, maxEnvironmentBytes+1))
	if err != nil {
		return nil, environmentUnusable("reading the document: %v", err)
	}
	if len(data) > maxEnvironmentBytes {
		return nil, environmentUnusable("the document is larger than %d bytes", maxEnvironmentBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, environmentUnusable("the document is empty")
	}
	return data, nil
}

// decodeEnvironmentDocument decodes one JSON object holding only path and
// plugin_dirs, each a list of strings. A message never repeats the document.
func decodeEnvironmentDocument(data []byte) (environmentDocument, error) {
	var doc environmentDocument
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return doc, environmentUnusable("the document must be a JSON object holding %s and %s", environmentPathField, environmentPluginField)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return environmentDocument{}, environmentUnusable("the document must be a JSON object holding only %s and %s, each a list of strings: %s",
			environmentPathField, environmentPluginField, quoteMessage(err.Error()))
	}
	if _, err := dec.Token(); err != io.EOF {
		return environmentDocument{}, environmentUnusable("the document holds more than one JSON value")
	}
	if err := checkEnvironmentKeys(trimmed); err != nil {
		return environmentDocument{}, err
	}
	return doc, nil
}

// checkEnvironmentKeys refuses a document whose keys encoding/json accepted
// but a reader would take differently: a key that matches a field only when
// case is ignored (encoding/json's matching), or a key given twice (it keeps
// the last). data has already decoded as one object.
func checkEnvironmentKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		return environmentUnusable("the document can't be read: %v", err)
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return environmentUnusable("the document can't be read: %v", err)
		}
		key, _ := tok.(string)
		if key != environmentPathField && key != environmentPluginField {
			return environmentUnusable("the document's key %s must be spelled exactly %s or %s", quoteEntry(key), environmentPathField, environmentPluginField)
		}
		if seen[key] {
			return environmentUnusable("the document gives %s more than once", key)
		}
		seen[key] = true
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return environmentUnusable("the document can't be read: %v", err)
		}
	}
	return nil
}

// checkEnvironmentEntry refuses a directory entry that is empty, relative, or
// holds a ':' (the PATH separator), a NUL or another control character.
func checkEnvironmentEntry(field, entry string) error {
	switch {
	case entry == "":
		return fmt.Errorf("%s holds an empty entry", field)
	case !filepath.IsAbs(entry):
		return fmt.Errorf("%s entry %s must be an absolute path", field, quoteEntry(entry))
	case strings.ContainsRune(entry, ':'):
		return fmt.Errorf("%s entry %s must not contain ':'", field, quoteEntry(entry))
	case strings.IndexFunc(entry, isEnvironmentControl) >= 0:
		return fmt.Errorf("%s entry %s must not contain a NUL or control character", field, quoteEntry(entry))
	}
	return nil
}

// isEnvironmentControl reports the characters no entry may hold: every
// control character unicode.IsControl names (NUL, U+0001 to U+001F, U+007F
// and U+0080 to U+009F). It is the check resume makes on a recorded value, so
// dispatch never records an entry resume would then refuse.
func isEnvironmentControl(r rune) bool {
	return unicode.IsControl(r)
}

// checkEnvironmentDirs checks every directory against the filesystem, then
// reads each plugin directory's manifest, and returns the plugin names in
// order. Dispatch runs it before anything is created; it takes only paths so
// a later check of a recorded environment can run it again.
func checkEnvironmentDirs(pathDirs, pluginDirs []string) ([]string, error) {
	for _, list := range []struct {
		field string
		dirs  []string
	}{
		{environmentPathField, pathDirs},
		{environmentPluginField, pluginDirs},
	} {
		for _, dir := range list.dirs {
			if err := checkEnvironmentDir(dir); err != nil {
				return nil, environmentUnusable("%s directory %s %v", list.field, quoteEntry(dir), err)
			}
		}
	}
	names := make([]string, 0, len(pluginDirs))
	owner := make(map[string]string, len(pluginDirs))
	for _, dir := range pluginDirs {
		name, err := readPluginName(dir)
		if err != nil {
			return nil, environmentUnusable("%s directory %s: %v", environmentPluginField, quoteEntry(dir), err)
		}
		if prev, dup := owner[name]; dup {
			return nil, environmentUnusable("%s directories %s and %s both name the plugin %s", environmentPluginField, quoteEntry(prev), quoteEntry(dir), quoteEntry(name))
		}
		owner[name] = dir
		names = append(names, name)
	}
	return names, nil
}

// checkEnvironmentDir refuses a path that, following symlinks, isn't a
// directory, is writable by everyone, or can't be opened and listed. The
// error completes a sentence that starts with the directory's name.
func checkEnvironmentDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("doesn't exist")
		}
		return fmt.Errorf("can't be read: %v", pathErrCause(err))
	}
	if !info.IsDir() {
		return errors.New("is not a directory")
	}
	if info.Mode().Perm()&0o002 != 0 {
		return errors.New("is writable by everyone")
	}
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("can't be opened: %v", pathErrCause(err))
	}
	defer f.Close()
	if _, err := f.ReadDir(1); err != nil && err != io.EOF {
		return fmt.Errorf("can't be listed: %v", err)
	}
	return nil
}

// pathErrCause is the cause inside a path error, so a message that already
// names the path doesn't print it twice. Any other error is returned as is.
func pathErrCause(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) && pe.Err != nil {
		return pe.Err
	}
	return err
}

// readPluginName reads the name a plugin directory's manifest gives.
func readPluginName(dir string) (string, error) {
	path := filepath.Join(dir, pluginManifestPath)
	// Open first, without blocking, and check the open handle, so a FIFO
	// swapped in after a check can't hang the launch.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("has no %s", pluginManifestPath)
		}
		return "", fmt.Errorf("%s can't be read: %v", pluginManifestPath, pathErrCause(err))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("%s can't be read: %v", pluginManifestPath, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", pluginManifestPath)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPluginManifestBytes+1))
	if err != nil {
		return "", fmt.Errorf("%s can't be read: %v", pluginManifestPath, err)
	}
	if len(data) > maxPluginManifestBytes {
		return "", fmt.Errorf("%s is larger than %d bytes", pluginManifestPath, maxPluginManifestBytes)
	}
	var manifest struct {
		Name any `json:"name"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("%s is not a JSON object", pluginManifestPath)
	}
	name, ok := manifest.Name.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("%s gives no name", pluginManifestPath)
	}
	return name, nil
}
