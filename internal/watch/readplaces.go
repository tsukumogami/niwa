package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// ReadPlaces is the one list of what a review or document session may read.
// The sandbox's read lists are written from it. The staged record keeps it, so
// a later check compares a session's settings with the list it was staged
// with, whatever this shell's PATH says.
type ReadPlaces struct {
	// Allow are the folders and files the session may read, with everything
	// under them.
	Allow []string `json:"allow"`
	// Refuse are files it may not read whatever place is open: the settings
	// file at the instance root, and the one it is launched with (Settings).
	Refuse []string `json:"refuse"`
	// Closed are the folders the sandbox closes to Bash before it opens
	// Allow again. Empty without the sandbox.
	Closed []string `json:"closed,omitempty"`
	// KotoHome is the developer's koto home when a document session was staged.
	KotoHome string `json:"koto_home,omitempty"`
	// Withheld are the variables the sandbox keeps from the session's commands
	// besides the model credentials, by name.
	Withheld []string `json:"withheld,omitempty"`
	// Keys are the rules that deny Claude Code's own reads where the user keeps
	// keys and logins, none of them over or in a place in Allow.
	Keys []string `json:"keys,omitempty"`
	// Settings is the file the session's launch passes with --settings, and
	// SettingsSum the SHA-256 of what niwa wrote there (WriteLaunchSettings).
	Settings    string `json:"settings"`
	SettingsSum string `json:"settings_sum"`
	// Guard is the path the hooks in that file name niwa by, and Plugin the
	// one plugin whose skills they let a document session use.
	Guard  string `json:"guard"`
	Plugin string `json:"plugin,omitempty"`
}

// ReadPlacesInput is what NewReadPlaces builds the list from.
type ReadPlacesInput struct {
	Instance, WorkspaceRoot, Home string
	Sandbox                       bool
	Getenv                        func(string) string
	Withheld                      []string // as in ReadPlaces
	// GoDirs are the Go root, module cache and build cache, as go reports them.
	GoDirs []string
	// Store, PluginDir and Plugin, the plugin's name, are a document session's,
	// nil and "" for a review.
	Store             *KotoStore
	PluginDir, Plugin string
}

// readRootDir is the top of the file system and readOS the platform; variables
// only for tests.
var readRootDir, readOS = "/", runtime.GOOS

// systemEntries matches the top-level entries a build reads, and kernelEntries
// the ones the sandbox handles itself. Every other entry is closed.
var (
	systemEntries = map[string]*regexp.Regexp{
		"linux":  regexp.MustCompile(`^(usr|bin|sbin|lib[a-z0-9]*|etc)$`),
		"darwin": regexp.MustCompile(`^(usr|bin|sbin|etc|Library)$`), // and most of System (topEntries)
	}
	kernelEntries = regexp.MustCompile(`^(dev|proc|sys)$`)
)

// topEntries sorts what is at the top of the file system, folders, files and
// links alike, into the entries left open and the ones to close. macOS keeps
// its volumes, the one with the homes among them, in /System/Volumes, so
// /System is sorted entry by entry. Its Cryptexes leads to disk images of the
// system's own on one of those volumes, by itself or by the links in it.
func topEntries() (open, closed []string, err error) {
	system := systemEntries[readOS]
	if system == nil {
		return nil, nil, fmt.Errorf("read places: niwa has no list of system folders for %s", readOS)
	}
	entries, err := os.ReadDir(readRootDir)
	if err != nil {
		return nil, nil, fmt.Errorf("read places: %w", err)
	}
	for _, e := range entries {
		path := filepath.Join(readRootDir, e.Name())
		switch {
		case readOS == "darwin" && e.Name() == "System":
			parts, err := os.ReadDir(path)
			if err != nil {
				return nil, nil, fmt.Errorf("read places: %w", err)
			}
			for _, part := range parts {
				sub := filepath.Join(path, part.Name())
				if part.Name() == "Volumes" {
					closed = append(closed, sub)
					continue
				}
				open = append(open, sub)
				if part.Name() == "Cryptexes" {
					images, _ := os.ReadDir(sub)
					for _, image := range images {
						open = append(open, filepath.Join(sub, image.Name()))
					}
				}
			}
		case system.MatchString(e.Name()):
			open = append(open, path)
		case !kernelEntries.MatchString(e.Name()):
			closed = append(closed, path)
		}
	}
	return open, closed, nil
}

// CheckTop refuses to run a sandboxed session again when the top of the file
// system holds an entry the list doesn't close, such as a disk mounted since
// the session was staged.
func (p *ReadPlaces) CheckTop() error {
	if p == nil || len(p.Closed) == 0 {
		return nil // no Bash
	}
	_, closed, err := topEntries()
	if err != nil {
		return err
	}
	for _, path := range closed {
		if !slices.Contains(p.Closed, path) {
			return fmt.Errorf("%s wasn't there when the session was staged, so its sandbox doesn't close it. If it can go, such as a disk mounted since, take it away and try again", path)
		}
	}
	return nil
}

// NewReadPlaces lists what a session may read. A place every session needs is
// an error when it can't be used; a build folder that can't be is left out.
func NewReadPlaces(in ReadPlacesInput) (*ReadPlaces, error) {
	p := &ReadPlaces{Guard: guardBinPath(), Plugin: in.Plugin}
	need := []string{in.Instance}
	if in.Store != nil {
		need = append(need, in.Store.Live, in.PluginDir)
	}
	for _, dir := range need {
		if err := p.allow(dir); err != nil {
			return nil, err
		}
	}
	claudeDir := claudeconfig.Dir(in.Home, in.Getenv)
	// Claude Code gives the session's commands a temporary folder below it.
	if tmp := in.Getenv("CLAUDE_CODE_TMPDIR"); tmp != "" && !filepath.IsAbs(tmp) {
		return nil, errors.New("CLAUDE_CODE_TMPDIR isn't an absolute path, so niwa can't name the session's temporary folder. Set it to one, or unset it, then run the command again")
	}
	guarded := []string{in.Home, in.WorkspaceRoot, claudeDir, DeveloperKotoHome(in.Getenv, in.Home)}
	for _, name := range []string{".niwa", ".ssh", ".aws", ".gnupg", ".config", ".cargo", ".cargo/credentials.toml", ".cargo/credentials", ".netrc", ".git-credentials", ".npmrc", ".docker/config.json"} {
		guarded = append(guarded, filepath.Join(in.Home, name))
	}
	if in.Sandbox {
		for _, dir := range buildDirs(in) {
			if holds(dir, guarded) == "" {
				_ = p.allow(dir)
			}
		}
		open, closed, err := topEntries()
		if err != nil {
			return nil, err
		}
		for _, dir := range open {
			// Left out, it would fail builds without a reason.
			if g := holds(dir, guarded); g != "" {
				return nil, fmt.Errorf("%s has to stay closed to the session, and the system folder %s, which a session under the sandbox reads, holds it or lies in it. Put the first one somewhere else, then stage again", g, dir)
			}
			p.add(spellings(dir)...)
		}
		p.Closed = closed
		// Named too, in case one lies inside a place that is open.
		for _, dir := range append(spellings(in.Home), spellings(in.WorkspaceRoot)...) {
			if !slices.Contains(p.Closed, dir) {
				p.Closed = append(p.Closed, dir)
			}
		}
		if in.Store != nil {
			p.KotoHome = in.Store.KotoHome
			p.Closed = append(p.Closed, in.Store.KotoHome, in.Store.StoresRoot)
		}
	}
	p.Settings = hostdir.WatchSettingsPath(in.Home, in.WorkspaceRoot, filepath.Base(in.Instance))
	p.Refuse = append(spellings(rootSettingsPath(in.Instance)), spellings(p.Settings)...)
	p.Withheld = in.Withheld
	// A deny rule wins over an open place, for Bash too.
	for _, path := range append(guarded[2:], filepath.Join(claudeDir, ".credentials.json"), filepath.Dir(p.Settings)) {
		if holds(path, p.Allow) == "" {
			for _, s := range spellings(path) {
				p.Keys = append(p.Keys, "Read(/"+s+")", "Read(/"+s+"/**)")
			}
		}
	}
	return p, nil
}

// buildTools are the programs whose own folders a build needs. Go's come from
// go itself (ReadPlacesInput.GoDirs).
var buildTools = []string{"cargo", "rustc", "rustdoc", "node", "npm", "npx"}

// buildDirs are the folders a build under the sandbox reads outside the
// instance. Of a tool's own folder only the parts that hold no credential.
func buildDirs(in ReadPlacesInput) []string {
	path := filepath.SplitList(in.Getenv("PATH"))
	dirs := append(slices.Clone(path), in.GoDirs...)
	for _, rel := range []string{".cargo/registry", ".cargo/git", ".cargo/bin", ".rustup/toolchains", ".rustup/settings.toml", ".npm/_cacache"} {
		dirs = append(dirs, filepath.Join(in.Home, filepath.FromSlash(rel)))
	}
	// Homebrew's bin holds links into the Cellar beside it, and its programs
	// load libraries through opt. Without a Cellar, opt is some other folder.
	for _, dir := range path {
		prefix := filepath.Dir(filepath.Clean(dir))
		if _, err := os.Stat(filepath.Join(prefix, "Cellar")); err == nil && filepath.Base(dir) == "bin" {
			dirs = append(dirs, filepath.Join(prefix, "Cellar"), filepath.Join(prefix, "opt"))
		}
	}
	// tsuku puts its tools/current on the PATH. It holds links and start
	// scripts for the tools beside it, which load libraries from libs. The rest
	// of tsuku's folder can hold credentials and stays closed.
	for _, dir := range path {
		tools := filepath.Dir(filepath.Clean(dir))
		if filepath.Base(dir) == "current" && filepath.Base(tools) == "tools" {
			dirs = append(dirs, tools, filepath.Join(filepath.Dir(tools), "libs"))
		}
	}
	// Claude Code's sandbox may start a command through Claude Code's own
	// program, so that stays readable. Its installer keeps one file per version
	// in a folder; installed any other way, the file alone is opened.
	for _, dir := range path {
		real, err := filepath.EvalSymlinks(filepath.Join(dir, "claude"))
		if err != nil || !filepath.IsAbs(dir) {
			continue
		}
		if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
			continue
		}
		if own := filepath.Dir(real); filepath.Base(own) == "versions" {
			real = own
		}
		dirs = append(dirs, real)
		break
	}
	// A tool in a PATH folder can be a link into a folder of its own. It needs
	// the program's folder there and the libraries beside it, or its package.
	for _, tool := range buildTools {
		for _, dir := range path {
			real, err := filepath.EvalSymlinks(filepath.Join(dir, tool))
			if err != nil || !filepath.IsAbs(dir) {
				continue
			}
			own := filepath.Dir(real)
			dirs = append(dirs, own, filepath.Join(filepath.Dir(own), "lib"))
			if _, err := os.Stat(filepath.Join(filepath.Dir(own), "package.json")); err == nil {
				dirs = append(dirs, filepath.Dir(own))
			}
			break
		}
	}
	return dirs
}

// allow adds dir, as written and resolved, or says why it can't be a place.
func (p *ReadPlaces) allow(dir string) error {
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "*?[") {
		return fmt.Errorf("read places: %q must be an absolute path with no wildcard", dir)
	}
	if _, err := filepath.EvalSymlinks(dir); err != nil {
		return fmt.Errorf("read places: %q can't be resolved", dir)
	}
	p.add(spellings(dir)...)
	return nil
}

func (p *ReadPlaces) add(dirs ...string) {
	for _, d := range dirs {
		if !slices.Contains(p.Allow, d) {
			p.Allow = append(p.Allow, d)
		}
	}
}

// spellings is dir cleaned and, when that differs, resolved.
func spellings(dir string) []string {
	out := []string{filepath.Clean(dir)}
	if real, ok := resolveDeepestExisting(out[0]); ok && real != out[0] {
		out = append(out, real)
	}
	return out
}

// holds returns the guarded folder that dir is, or lies above, or lies in when
// that one isn't the home or the workspace root (the first two), and "" when
// there is none. ~/.cargo is let through below itself, since its parts are
// named.
func holds(dir string, guarded []string) string {
	for _, d := range spellings(dir) {
		for i, folder := range guarded {
			for _, g := range spellings(folder) {
				if withinFold(g, d) || i > 1 && filepath.Base(g) != ".cargo" && withinFold(d, g) {
					return folder
				}
			}
		}
	}
	return ""
}

// sandboxStanza is the whole sandbox block of a session: no network, no way
// out of the sandbox, the read lists, the write lists (a document session's
// koto store besides the instance), and credentials, Withheld too, kept out of
// Bash's environment. The instance's settings and the launch's --settings
// both carry it, since read lists in the launch's can win over the instance's.
func (p *ReadPlaces) sandboxStanza(instancePath string, store *KotoStore) map[string]any {
	stanza := noEgressSandboxStanza()
	files := reviewFilesystemStanza(instancePath)
	if store != nil {
		files = store.filesystemStanza(instancePath)
	}
	files["denyRead"] = append(slices.Clone(p.Closed), p.Refuse...)
	files["allowRead"] = slices.Clone(p.Allow)
	stanza["filesystem"] = files
	var creds []any
	for _, name := range slices.Concat(config.ModelCredentialEnvNames, p.Withheld) {
		creds = append(creds, map[string]any{"name": name, "mode": "deny"})
	}
	stanza["credentials"] = map[string]any{"envVars": creds}
	return stanza
}

// errNoReadPlaces is the check's refusal for a session staged before the
// record held its read places.
var errNoReadPlaces = errors.New("review settings check: no list of read places was recorded when the session was staged")

// OtherKotoHome is the koto home a document session was staged under when it
// isn't store's, and "" when it is.
func (p *ReadPlaces) OtherKotoHome(store KotoStore) string {
	if p == nil || p.KotoHome == store.KotoHome {
		return ""
	}
	return p.KotoHome
}

// usable reports whether the list can hold a session to its places. One made
// without the sandbox closes nothing, so it can't serve a sandboxed session,
// and one that names no settings file wasn't made by NewReadPlaces.
func (p *ReadPlaces) usable(sandbox bool) bool {
	return p != nil && p.Settings != "" && (!sandbox || len(p.Closed) > 0)
}

// sameJSON reports whether two values encode to the same document.
func sameJSON(a, b any) bool {
	var out [2]any
	for i, v := range []any{a, b} {
		data, err := json.Marshal(v)
		if err != nil || json.Unmarshal(data, &out[i]) != nil {
			return false
		}
	}
	return reflect.DeepEqual(out[0], out[1])
}

// CheckOwnSandboxSettings refuses a Claude Code settings file, the person's own
// or a managed one of the host's, that loosens what niwa holds a session to.
//
// In any of them that's a key that lets commands out of the sandbox, or adds a
// place they can write or a way they can reach something. Claude Code merges
// these with what niwa passes, and nothing niwa passes takes them back. It
// also adds the paths of Edit allow rules to the write list and the hosts of
// WebFetch ones to the network's. An allowRead passes; the guide says what it
// does.
//
// A key with one value isn't merged: niwa's wins over the person's, and a
// managed one wins over niwa's. So a managed file is also refused for a value
// that turns off the sandbox, niwa's hooks or its permission rules.
//
// A missing file passes; one that can't be read or parsed doesn't. It returns
// the names in the files' env, which Claude Code gives every session, and no
// value.
func CheckOwnSandboxSettings(person string, managed ...string) (env []string, err error) {
	for i, path := range append([]string{person}, managed...) {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var doc struct {
			Env     map[string]json.RawMessage
			Sandbox struct {
				ExcludedCommands             any
				EnableWeakerNestedSandbox    any
				EnableWeakerNetworkIsolation any
				AllowAppleEvents             any
				Enabled, FailIfUnavailable   any
				AllowUnsandboxedCommands     any
				AllowNestedUserNamespaces    any
				AllowNewRepositories         any
				Credentials                  struct{ Files []struct{ Mode any } }
				Filesystem                   struct{ Disabled, AllowWrite, Ask any }
				Network                      struct {
					AllowedDomains, AllowUnixSockets, AllowAllUnixSockets any
					AllowLocalBinding, AllowMachLookup                    any
					HTTPProxyPort, SocksProxyPort, StrictAllowlist        any
				}
			}
			DisableAllHooks                 any
			AllowManagedHooksOnly           any
			AllowManagedPermissionRulesOnly any
			StrictPluginOnlyCustomization   any
			Permissions                     struct {
				Allow                 []string
				AdditionalDirectories any
			}
		}
		if err != nil || json.Unmarshal(data, &doc) != nil {
			return nil, fmt.Errorf("%s can't be read, so niwa can't tell whether it loosens what niwa holds a session to", path)
		}
		var keys []string
		for _, k := range []struct {
			name string
			v    any
		}{
			{"sandbox.excludedCommands", doc.Sandbox.ExcludedCommands},
			{"sandbox.enableWeakerNestedSandbox", doc.Sandbox.EnableWeakerNestedSandbox},
			{"sandbox.filesystem.disabled", doc.Sandbox.Filesystem.Disabled},
			{"sandbox.filesystem.allowWrite", doc.Sandbox.Filesystem.AllowWrite},
			{"sandbox.network.allowedDomains", doc.Sandbox.Network.AllowedDomains},
			{"sandbox.network.allowUnixSockets", doc.Sandbox.Network.AllowUnixSockets},
			{"sandbox.network.allowAllUnixSockets", doc.Sandbox.Network.AllowAllUnixSockets},
			{"sandbox.network.allowLocalBinding", doc.Sandbox.Network.AllowLocalBinding},
			{"sandbox.network.allowMachLookup", doc.Sandbox.Network.AllowMachLookup},
			{"sandbox.network.httpProxyPort", doc.Sandbox.Network.HTTPProxyPort},
			{"sandbox.network.socksProxyPort", doc.Sandbox.Network.SocksProxyPort},
			{"sandbox.enableWeakerNetworkIsolation", doc.Sandbox.EnableWeakerNetworkIsolation},
			{"sandbox.allowAppleEvents", doc.Sandbox.AllowAppleEvents},
			{"sandbox.allowNestedUserNamespaces", doc.Sandbox.AllowNestedUserNamespaces},
			{"sandbox.allowNewRepositories", doc.Sandbox.AllowNewRepositories},
			{"sandbox.filesystem.ask", doc.Sandbox.Filesystem.Ask},
			// Masking a file can open the rest of its folder to reads.
			{"a mask entry in sandbox.credentials.files", slices.ContainsFunc(doc.Sandbox.Credentials.Files, func(f struct{ Mode any }) bool { return f.Mode == "mask" })},
			{"permissions.additionalDirectories", doc.Permissions.AdditionalDirectories},
			{"an Edit rule in permissions.allow", hasRule(doc.Permissions.Allow, "Edit(")},
			{"a WebFetch rule in permissions.allow", hasRule(doc.Permissions.Allow, "WebFetch(")},
		} {
			list, isList := k.v.([]any)
			if k.v != nil && k.v != false && (!isList || len(list) > 0) {
				keys = append(keys, k.name)
			}
		}
		for _, k := range []struct {
			name string
			v    any
			safe bool
		}{
			{"sandbox.enabled", doc.Sandbox.Enabled, true},
			{"sandbox.failIfUnavailable", doc.Sandbox.FailIfUnavailable, true},
			{"sandbox.allowUnsandboxedCommands", doc.Sandbox.AllowUnsandboxedCommands, false},
			{"sandbox.network.strictAllowlist", doc.Sandbox.Network.StrictAllowlist, true},
			{"disableAllHooks", doc.DisableAllHooks, false},
			{"allowManagedHooksOnly", doc.AllowManagedHooksOnly, false},
			{"allowManagedPermissionRulesOnly", doc.AllowManagedPermissionRulesOnly, false},
			{"strictPluginOnlyCustomization", pluginHooksOnly(doc.StrictPluginOnlyCustomization), false},
		} {
			if i > 0 && k.v != nil && k.v != k.safe {
				keys = append(keys, k.name)
			}
		}
		if len(keys) > 0 {
			return nil, fmt.Errorf("%s sets %s, which Claude Code applies to every session on this machine: a sandboxed review can't start with it, since it loosens what niwa holds the session to. Take it out of that file, then run the command again", path, strings.Join(keys, ", "))
		}
		env = slices.AppendSeq(env, maps.Keys(doc.Env))
	}
	return env, nil
}

// pluginHooksOnly reports whether a strictPluginOnlyCustomization value keeps
// Claude Code to the hooks of plugins and managed settings: true does, and so
// does a list that names hooks. A value of another form counts too.
func pluginHooksOnly(v any) bool {
	if list, ok := v.([]any); ok {
		return slices.Contains(list, any("hooks"))
	}
	return v != nil && v != false
}

// hasRule reports whether a permission rule starts with prefix.
func hasRule(rules []string, prefix string) bool {
	return slices.ContainsFunc(rules, func(r string) bool { return strings.HasPrefix(strings.TrimSpace(r), prefix) })
}
