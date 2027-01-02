package launchplan

import (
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

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/plugin"
	"github.com/tsukumogami/niwa/internal/pluginstore"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// MaxPluginManifestBytes is the most a plugin manifest read takes.
const MaxPluginManifestBytes = 64 << 10

// MaxQuotedEntryRunes is how much of a rejected value a message quotes. A
// rejected value is the text most likely to hold something a terminal would
// act on, so it is escaped and cut rather than printed as given.
const MaxQuotedEntryRunes = 80

// PluginManifestPath is where a plugin directory names its plugin, relative
// to the directory.
var PluginManifestPath = filepath.Join(".claude-plugin", "plugin.json")

// Environment is a checked --environment: the PATH directories and the
// plugin directories, each the string the caller wrote, and the plugin name
// each plugin directory's manifest gives, in the same order.
type Environment struct {
	PathDirs    []string
	PluginDirs  []string
	PluginNames []string
}

// UnusableError is every refusal of a launch environment. Its reason
// word is environment-unusable, so a --json refusal names it with no change
// to the refusal path.
//
// Err holds the problem alone. Error() puts the flag in front of it, which is
// what dispatch prints; resume and retask, which check a recorded environment
// the user never passed a flag for, quote Problem() instead.
type UnusableError struct {
	Err error
	// Prefix replaces EnvironmentErrorPrefix in Error() when set, for a
	// refusal of something other than the caller's --environment.
	Prefix string
}

func (e *UnusableError) Error() string {
	if e.Prefix != "" {
		return e.Prefix + e.Err.Error()
	}
	return EnvironmentErrorPrefix + e.Err.Error()
}

func (e *UnusableError) Unwrap() error { return e.Err }

// Problem is the refusal without the flag in front of it.
func (e *UnusableError) Problem() string { return e.Err.Error() }

// RefusalReason is the word a niwa.refusal/v1 document carries.
func (e *UnusableError) RefusalReason() string {
	return clidoc.ReasonEnvironmentUnusable
}

// EnvironmentErrorPrefix starts every dispatch refusal of a launch
// environment.
const EnvironmentErrorPrefix = "niwa: error: --environment: "

// DeclaredPluginsErrorPrefix starts a dispatch refusal of the declared
// plugins a leave_user_config workspace hands its worker.
const DeclaredPluginsErrorPrefix = "niwa: error: declared plugins: "

// EnvironmentUnusable builds a refusal of a launch environment.
func EnvironmentUnusable(format string, args ...any) error {
	return &UnusableError{Err: fmt.Errorf(format, args...)}
}

// declaredPluginsUnusable builds a refusal of the declared plugins. It is an
// *UnusableError, so it carries the same reason word.
func declaredPluginsUnusable(format string, args ...any) error {
	return &UnusableError{Err: fmt.Errorf(format, args...), Prefix: DeclaredPluginsErrorPrefix}
}

// MergeDeclaredPlugins adds the plugin list apply wrote for a
// leave_user_config instance to the caller's launch environment: the
// caller's plugin directories first, then each listed plugin whose name the
// caller didn't already supply, niwa's own last as the list holds it. The
// caller's PATH directories pass through as they are. It returns callerEnv
// itself when the list adds nothing.
//
// Each listed copy is checked by CheckPluginCopy, the check a staged
// document session's copy gets, as DeclaredCopyCheck sets it up: listed
// under the instance, or in the workspace root's managed copy of one of the
// instance's repos, where a repo: marketplace's plugins live (see
// underManagedMarketplace; instanceRepos is nil when the instance state
// can't be read, and then no managed copy is accepted), both judged on the
// clean path as written. Then every link is resolved. A copy under the
// instance reached through a link must resolve into the host plugin store
// under ~/.niwa, which is how a shared marketplace appears in an instance,
// and never into the instance itself, where the worker could write it
// (workerWritableAreas). A copy named niwa inside the instance must
// be niwa's own tree where apply extracts it (NiwaOwnTreeResolved). The
// resolved directory must not be writable by everyone and must hold a
// manifest naming that plugin. The merged list, and so the launch and its
// record, carries each copy's path as listed: resume and retask run the same
// check on it again, so a copy apply has since replaced is followed and one
// whose link now leads somewhere the worker can write is refused. A list
// that is missing, can't be trusted, or holds an unresolved plugin the
// caller doesn't supply refuses the launch, naming the plugin where there is
// one. Every refusal is an *UnusableError.
func MergeDeclaredPlugins(callerEnv *Environment, instancePath string, instanceRepos map[string]bool) (*Environment, error) {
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
			quoted = append(quoted, QuoteEntry(name))
		}
	}
	if len(quoted) > 0 {
		return nil, declaredPluginsUnusable("no copy of the plugin %s was found when the instance was prepared, so the worker can't be given it. Run niwa apply to see why", strings.Join(quoted, ", "))
	}

	var dirs, names []string
	seen := make(map[string]bool, len(lp.Plugins))
	for _, p := range lp.Plugins {
		if strings.TrimSpace(p.Name) == "" {
			return nil, declaredPluginsUnusable("the launch plugin list holds a plugin with no name")
		}
		if seen[p.Name] {
			return nil, declaredPluginsUnusable("the launch plugin list names the plugin %s more than once", QuoteEntry(p.Name))
		}
		seen[p.Name] = true
		if supplied[p.Name] {
			continue
		}
		if _, err := CheckPluginCopy(DeclaredCopyCheck(p.Name, p.Root, instancePath, instanceRepos)); err != nil {
			return nil, declaredPluginsUnusable("plugin %s: %v", QuoteEntry(p.Name), err)
		}
		dirs = append(dirs, p.Root)
		names = append(names, p.Name)
	}
	if len(dirs) == 0 {
		return callerEnv, nil
	}

	merged := &Environment{}
	if callerEnv != nil {
		merged.PathDirs = callerEnv.PathDirs
		merged.PluginDirs = append(merged.PluginDirs, callerEnv.PluginDirs...)
		merged.PluginNames = append(merged.PluginNames, callerEnv.PluginNames...)
	}
	merged.PluginDirs = append(merged.PluginDirs, dirs...)
	merged.PluginNames = append(merged.PluginNames, names...)
	return merged, nil
}

// DeclaredCopyCheck is the check a declared plugin's copy gets for a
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
func DeclaredCopyCheck(name, root, instancePath string, instanceRepos map[string]bool) PluginCopy {
	c := PluginCopy{
		Name:          name,
		Root:          root,
		InstancePath:  instancePath,
		InstanceRepos: instanceRepos,
		Writable:      workerWritableAreas(instancePath),
		LinkedOnly:    name != agentplan.NiwaPluginTreeName,
		LinkTarget:    &WritableArea{"the workspace's host plugin store", HostPluginStoreDir(instancePath)},
		Writer:        "the worker",
	}
	if name == agentplan.NiwaPluginTreeName && root == workspace.NiwaPluginTreeRoot(instancePath) {
		c.Exempt = NiwaOwnTreeResolved(instancePath)
		c.MatchEmbedded = true
	}
	return c
}

// HostPluginStoreDir is the workspace's host plugin store,
// ~/.niwa/w-<key>/plugins, where apply holds a shared marketplace's release
// and links each instance to it. It is empty when the home can't be found,
// and then no link inside the instance is accepted. The home comes from the
// enginebase.HomeDir seam, so a test that points it at a fixture home finds the
// store there.
func HostPluginStoreDir(instancePath string) string {
	home := enginebase.HomeDir()
	if home == "" {
		return ""
	}
	return pluginstore.Dir(home, filepath.Dir(filepath.Clean(instancePath)))
}

// workerWritableAreas is where a dispatched worker can write, for the
// check on a declared plugin's copy: its instance. The worker runs there, and
// Claude Code's edit permissions cover it by default. niwa gives a
// dispatched worker no sandbox, write guard or koto store, so there is no
// narrower or wider list niwa itself enforces; a worker given
// bypassPermissions can write beyond the instance, and this check doesn't
// claim otherwise.
func workerWritableAreas(instancePath string) []WritableArea {
	return []WritableArea{{"the instance", instancePath}}
}

// NiwaOwnTreeResolved is the one path inside the instance a declared copy
// may resolve to: niwa's own plugin tree where apply extracts it, under the
// instance with the instance's own links resolved. Refusing it would refuse
// every leave_user_config dispatch, since apply always places it there. It
// is empty when the instance can't be resolved, which exempts nothing.
func NiwaOwnTreeResolved(instancePath string) string {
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
	if WithinDir(filepath.Clean(instancePath), path) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(instancePath)
	return err == nil && WithinDir(resolved, path)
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
	return resolved != checkouts && WithinDir(checkouts, resolved)
}

// WithinDir reports whether path is dir or lies below it, both clean.
func WithinDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// QuoteEntry escapes s and cuts it to its last MaxQuotedEntryRunes, so a
// message can name a rejected value without printing a control character or
// repeating a long input. The end is kept because the values it quotes are
// mostly paths, and a path's last element is the one that names it.
func QuoteEntry(s string) string {
	r := []rune(s)
	if len(r) > MaxQuotedEntryRunes {
		return "..." + strconv.Quote(string(r[len(r)-MaxQuotedEntryRunes:]))
	}
	return strconv.Quote(s)
}

// CheckEnvironmentEntry refuses a directory entry that is empty, relative, or
// holds a ':' (the PATH separator), a NUL or another control character.
func CheckEnvironmentEntry(field, entry string) error {
	switch {
	case entry == "":
		return fmt.Errorf("%s holds an empty entry", field)
	case !filepath.IsAbs(entry):
		return fmt.Errorf("%s entry %s must be an absolute path", field, QuoteEntry(entry))
	case strings.ContainsRune(entry, ':'):
		return fmt.Errorf("%s entry %s must not contain ':'", field, QuoteEntry(entry))
	case strings.IndexFunc(entry, IsEnvironmentControl) >= 0:
		return fmt.Errorf("%s entry %s must not contain a NUL or control character", field, QuoteEntry(entry))
	}
	return nil
}

// IsEnvironmentControl reports the characters no entry may hold: every
// control character unicode.IsControl names (NUL, U+0001 to U+001F, U+007F
// and U+0080 to U+009F). It is the check resume makes on a recorded value, so
// dispatch never records an entry resume would then refuse.
func IsEnvironmentControl(r rune) bool {
	return unicode.IsControl(r)
}

// CheckEnvironmentDir refuses a path that, following symlinks, isn't a
// directory, is writable by everyone, or can't be opened and listed. The
// error completes a sentence that starts with the directory's name.
func CheckEnvironmentDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("doesn't exist")
		}
		return fmt.Errorf("can't be read: %v", PathErrCause(err))
	}
	if !info.IsDir() {
		return errors.New("is not a directory")
	}
	if info.Mode().Perm()&0o002 != 0 {
		return errors.New("is writable by everyone")
	}
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("can't be opened: %v", PathErrCause(err))
	}
	defer f.Close()
	if _, err := f.ReadDir(1); err != nil && err != io.EOF {
		return fmt.Errorf("can't be listed: %v", err)
	}
	return nil
}

// PathErrCause is the cause inside a path error, so a message that already
// names the path doesn't print it twice. Any other error is returned as is.
func PathErrCause(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) && pe.Err != nil {
		return pe.Err
	}
	return err
}

// ReadPluginName reads the name a plugin directory's manifest gives.
func ReadPluginName(dir string) (string, error) {
	path := filepath.Join(dir, PluginManifestPath)
	// Open first, without blocking, and check the open handle, so a FIFO
	// swapped in after a check can't hang the launch.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("has no %s", PluginManifestPath)
		}
		return "", fmt.Errorf("%s can't be read: %v", PluginManifestPath, PathErrCause(err))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("%s can't be read: %v", PluginManifestPath, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", PluginManifestPath)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxPluginManifestBytes+1))
	if err != nil {
		return "", fmt.Errorf("%s can't be read: %v", PluginManifestPath, err)
	}
	if len(data) > MaxPluginManifestBytes {
		return "", fmt.Errorf("%s is larger than %d bytes", PluginManifestPath, MaxPluginManifestBytes)
	}
	var manifest struct {
		Name any `json:"name"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("%s is not a JSON object", PluginManifestPath)
	}
	name, ok := manifest.Name.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("%s gives no name", PluginManifestPath)
	}
	return name, nil
}

// PluginDirArgs returns the agent's plugin directory flag and one directory
// as two discrete elements, once per directory, in order. A launch adds them
// after the settings document. No directories give nil. ok is false when there
// are directories and the agent declares no flag for them: dropping one would
// launch a worker without a plugin it was asked to load.
func PluginDirArgs(spec agentplan.LaunchSpec, dirs []string) (args []string, ok bool) {
	if len(dirs) == 0 {
		return nil, true
	}
	if spec.Flags.PluginDir == "" {
		return nil, false
	}
	args = make([]string, 0, 2*len(dirs))
	for _, dir := range dirs {
		args = append(args, spec.Flags.PluginDir, dir)
	}
	return args, true
}

// WritableArea is a directory a launched session can write, or the one place
// a link may lead, and how a refusal names it.
type WritableArea struct {
	Desc string
	Dir  string
}

// A plugin copy from an instance's launch plugin list reaches a launch as a
// plugin directory, so the session it launches loads its skills and hooks.
// niwa dispatch (MergeDeclaredPlugins), niwa resume and niwa retask
// (CheckRecordedCopies) and a niwa watch document session (internal/cli's
// documentPluginDir) check each copy with CheckPluginCopy before it reaches a
// command line. Each passes the areas its own session can write and says how
// strictly they apply; the rest of the sequence is the same for all.

// PluginCopy is one copy to check.
type PluginCopy struct {
	// Name is the plugin the copy must hold, by its manifest.
	Name string
	// Root is the copy's path as the launch plugin list gives it.
	Root string
	// InstancePath is the instance the session runs in.
	InstancePath string
	// InstanceRepos names the instance's repos; nil accepts no managed
	// copy at the workspace root (see underManagedMarketplace).
	InstanceRepos map[string]bool
	// Writable is every area the session can write. A copy that resolves
	// into one is refused, except as LinkedOnly says.
	Writable []WritableArea
	// LinkedOnly limits the writable test to a copy reached through a link:
	// a copy under the instance that is a real directory at the path apply
	// listed passes it. Dispatch sets it, so a layout that worked with no
	// link involved keeps working; a watch document session doesn't.
	LinkedOnly bool
	// LinkTarget, when set, is the one place a link inside the instance may
	// lead: a copy under the instance reached through a link must resolve
	// into it.
	LinkTarget *WritableArea
	// Writer names the session in a refusal: "the session", "the worker".
	Writer string
	// Exempt, when set, is one resolved path a copy may resolve to even
	// inside a writable area.
	Exempt string
	// MatchEmbedded holds the copy to the plugin tree this niwa binary
	// embeds, file for file (plugin.EmbeddedTreeDifferences). It is set for
	// niwa's own tree, the one copy Exempt lets through inside the instance:
	// where the worker can write a copy, only what it holds can be checked,
	// and the embed is the one reference the worker can't rewrite.
	MatchEmbedded bool
}

// maxNamedDifferences is how many of the differences from the embedded tree
// a refusal names before it counts the rest.
const maxNamedDifferences = 3

// CheckPluginCopy checks c as the copy stands now and returns the
// directory it resolves to. A caller that launches through the listed path
// (dispatch, resume, retask) runs it again at every launch; one that launches
// the returned path (a watch document session) never goes through the link.
//
// In order, the listed path must be a clean absolute path (CheckEnvironmentEntry),
// lie under the instance or in the workspace root's managed copy of one of
// the instance's repos, both judged as written (underInstance,
// underManagedMarketplace); with its links resolved it must lie in no
// writable area, unless it is the exempt path or LinkedOnly lets a real
// directory through; a copy under the instance reached through a link must
// resolve into LinkTarget when one is given; and the resolved directory must
// be one no one else can write (CheckEnvironmentDir), with a manifest naming
// the plugin; under MatchEmbedded, it must then hold exactly the tree this
// niwa embeds.
//
// The error completes a sentence about the plugin; the caller says which
// plugin and why it was being checked.
func CheckPluginCopy(c PluginCopy) (string, error) {
	if err := CheckEnvironmentEntry("root", c.Root); err != nil {
		return "", fmt.Errorf("its copy: %v", err)
	}
	inInstance := underInstance(c.InstancePath, c.Root)
	if !inInstance && !underManagedMarketplace(c.InstancePath, c.Root, c.InstanceRepos) {
		return "", fmt.Errorf("its copy %s is outside the instance and the workspace's managed copies of its repos", QuoteEntry(c.Root))
	}
	resolved, err := filepath.EvalSymlinks(c.Root)
	if err != nil {
		return "", fmt.Errorf("its copy %s can't be resolved: %v", QuoteEntry(c.Root), err)
	}
	linked := inInstance && ReachedThroughLink(c.InstancePath, c.Root, resolved)
	realDirPasses := c.LinkedOnly && inInstance && !linked
	if !realDirPasses && (c.Exempt == "" || resolved != c.Exempt) {
		if area, ok := InWritableArea(c.Writable, resolved); ok {
			return "", fmt.Errorf("its copy %s resolves to %s, inside %s, where %s can write it; the copy has to live outside the instance, as a repo: marketplace's copy at the workspace root does in a workspace of several instances", QuoteEntry(c.Root), QuoteEntry(resolved), area, c.Writer)
		}
	}
	if linked && c.LinkTarget != nil {
		if _, ok := InWritableArea([]WritableArea{*c.LinkTarget}, resolved); !ok {
			return "", fmt.Errorf("its copy %s is a link inside the instance that resolves to %s, outside %s, the one place apply links a shared marketplace to", QuoteEntry(c.Root), QuoteEntry(resolved), c.LinkTarget.Desc)
		}
	}
	if err := CheckEnvironmentDir(resolved); err != nil {
		return "", fmt.Errorf("its copy %s %v", QuoteEntry(resolved), err)
	}
	manifestName, err := ReadPluginName(resolved)
	if err != nil {
		return "", fmt.Errorf("its copy %s: %v", QuoteEntry(resolved), err)
	}
	if manifestName != c.Name {
		return "", fmt.Errorf("the manifest in its copy %s names the plugin %s", QuoteEntry(resolved), QuoteEntry(manifestName))
	}
	if c.MatchEmbedded {
		if diffs := plugin.EmbeddedTreeDifferences(resolved); len(diffs) > 0 {
			return "", fmt.Errorf("its copy %s differs from niwa's own plugin as this niwa carries it: %s. Something changed it after apply placed it there, or a different niwa placed it; niwa apply in the instance puts niwa's own copy back", QuoteEntry(resolved), NamedDifferences(diffs))
		}
	}
	return resolved, nil
}

// NamedDifferences names the first few differences and counts the rest.
func NamedDifferences(diffs []string) string {
	if len(diffs) <= maxNamedDifferences {
		return strings.Join(diffs, "; ")
	}
	return fmt.Sprintf("%s; and %d more", strings.Join(diffs[:maxNamedDifferences], "; "), len(diffs)-maxNamedDifferences)
}

// ReachedThroughLink reports whether root, a clean path under the instance,
// resolves somewhere other than the same place under the instance with the
// instance's own links resolved: that is, whether a link below the instance
// was followed. A link above the instance, such as a temp directory reached
// through one, doesn't count.
func ReachedThroughLink(instancePath, root, resolved string) bool {
	inst, err := filepath.EvalSymlinks(instancePath)
	if err != nil {
		return true
	}
	base := filepath.Clean(instancePath)
	if !WithinDir(base, root) {
		base = inst
	}
	rel, err := filepath.Rel(base, root)
	if err != nil {
		return true
	}
	return filepath.Join(inst, rel) != resolved
}

// InWritableArea reports whether resolved, a path with its links resolved,
// lies in one of areas. Each area is compared as written and with its own
// links resolved, so a link in the area's path doesn't hide the overlap. It
// returns the area's description.
func InWritableArea(areas []WritableArea, resolved string) (string, bool) {
	for _, a := range areas {
		if a.Dir == "" {
			continue
		}
		dir := filepath.Clean(a.Dir)
		if WithinDir(dir, resolved) {
			return a.Desc, true
		}
		if r, err := filepath.EvalSymlinks(dir); err == nil && WithinDir(r, resolved) {
			return a.Desc, true
		}
	}
	return "", false
}
