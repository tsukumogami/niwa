package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/config"
)

// ReadPlaces is the one list of what a review or document session may read.
// The read guard's command and the sandbox's read lists are both written from
// it. The staged record keeps it, so a later check compares a session's
// settings with the list it was staged with, whatever this shell's PATH says.
type ReadPlaces struct {
	// Allow are the folders and files the session may read, with everything
	// under them. A "*" component stands for one name; the sandbox's list goes
	// without such a place.
	Allow []string `json:"allow"`
	// Refuse are files inside an allowed place it may not read: the settings
	// file at the instance root, which can hold the model credential. No other
	// settings file keeps one (WithholdReviewSecrets).
	Refuse []string `json:"refuse"`
	// Search is the folder a refused Grep points to: the pull request's clone,
	// or a document session's repository. Empty when there is none to name.
	Search string `json:"search,omitempty"`
	// Closed are the folders the sandbox closes to Bash before it opens
	// Allow again. Empty without the sandbox, where there is no Bash.
	Closed []string `json:"closed,omitempty"`
	// KotoHome is the developer's koto home when a document session was staged.
	KotoHome string `json:"koto_home,omitempty"`
}

// ReadPlacesInput is what NewReadPlaces builds the list from.
type ReadPlacesInput struct {
	Instance, WorkspaceRoot, Home string
	Sandbox                       bool
	Getenv                        func(string) string
	// GoDirs are the Go root, module cache and build cache, as go reports them.
	GoDirs []string
	// Store and PluginDir are a document session's, nil and "" for a review.
	Store     *KotoStore
	PluginDir string
	// Search is ReadPlaces.Search.
	Search string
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
	p := &ReadPlaces{Search: in.Search}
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
	tmp := in.Getenv("CLAUDE_CODE_TMPDIR")
	if tmp == "" {
		tmp = "/tmp"
	}
	if !filepath.IsAbs(tmp) {
		return nil, errors.New("CLAUDE_CODE_TMPDIR isn't an absolute path, so niwa can't name the session's temporary folder. Set it to one, or unset it, then run the command again")
	}
	// The session's stored tool results and task output. Its id isn't known
	// before the launch, and the folder above it is this instance's alone.
	for _, inst := range spellings(in.Instance) {
		slug := claudeconfig.EncodeProjectDir(inst)
		for _, dir := range append(spellings(filepath.Join(claudeDir, "projects")), spellings(filepath.Join(tmp, fmt.Sprintf("claude-%d", os.Getuid())))...) {
			p.add(filepath.Join(dir, slug, "*", "tool-results"), filepath.Join(dir, slug, "*", "tasks"))
		}
	}
	guarded := []string{in.Home, in.WorkspaceRoot, claudeDir, DeveloperKotoHome(in.Getenv, in.Home)}
	for _, name := range []string{".niwa", ".ssh", ".aws", ".gnupg", ".config", ".cargo"} {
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
	p.Refuse = spellings(rootSettingsPath(in.Instance))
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

// covers reports whether target, a resolved path, is an allowed place or lies
// in one. It matches exactly, or by file identity where a volume has more than
// one spelling of a name. A place with a "*" is a pattern and no folder of its
// own, so it matches by name alone.
func (p *ReadPlaces) covers(target string) bool {
	parts := strings.Split(target, string(os.PathSeparator))
	for _, place := range p.Allow {
		want := strings.Split(place, string(os.PathSeparator))
		if len(parts) >= len(want) && slices.EqualFunc(want, parts[:len(want)], func(w, g string) bool { return w == g || w == "*" }) {
			return true
		}
		if !strings.Contains(place, "*") && sameOrAbove(place, target) {
			return true
		}
	}
	return false
}

// sameOrAbove reports whether dir is path, or a folder above it, by file
// identity.
func sameOrAbove(dir, path string) bool {
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for {
		if fi, err := os.Stat(path); err == nil && os.SameFile(want, fi) {
			return true
		}
		if path == filepath.Dir(path) {
			return false
		}
		path = filepath.Dir(path)
	}
}

// refuses reports whether target is a refused file, by name in any case or by
// file identity, or, for a search of contents, a folder that holds one with
// something in it to keep from the session (holdsEnv).
func (p *ReadPlaces) refuses(target string, contents bool) bool {
	fi, err := os.Stat(target)
	for _, f := range p.Refuse {
		if withinFold(target, f) || contents && (withinFold(f, target) || sameOrAbove(target, f)) && holdsEnv(f) {
			return true
		}
		if rf, rerr := os.Stat(f); err == nil && rerr == nil && os.SameFile(fi, rf) {
			return true
		}
	}
	return false
}

// holdsEnv reports whether the settings file at path has an env entry but
// NIWA_BIN right now. One that can't be read or parsed counts as having one; a
// missing file has none.
func holdsEnv(path string) bool {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	var settings map[string]any
	if err != nil || json.Unmarshal(data, &settings) != nil {
		return true
	}
	names, ok := settingsEnvNames(settings)
	return !ok || len(names) > 0
}

// guardArgs are the read guard's flags for the list.
func (p *ReadPlaces) guardArgs() string {
	var b strings.Builder
	for _, d := range p.Allow {
		b.WriteString(" --allow " + shellQuote(d))
	}
	for _, f := range p.Refuse {
		b.WriteString(" --refuse " + shellQuote(f))
	}
	if p.Search != "" {
		b.WriteString(" --search " + shellQuote(p.Search))
	}
	return b.String()
}

// sandboxStanza is the whole sandbox block of a session: no network, no way
// out of the sandbox, the read lists, the write lists (a document session's
// koto store besides the instance) and the model credentials kept out of
// Bash's environment. The instance's settings and the launch's --settings
// both carry it, since read lists in the launch's can win over the instance's.
func (p *ReadPlaces) sandboxStanza(instancePath string, store *KotoStore) map[string]any {
	stanza := noEgressSandboxStanza()
	files := reviewFilesystemStanza(instancePath)
	if store != nil {
		files = store.filesystemStanza(instancePath)
	}
	files["denyRead"] = append(slices.Clone(p.Closed), p.Refuse...)
	// A place with a "*" is for the read tools alone.
	files["allowRead"] = slices.DeleteFunc(slices.Clone(p.Allow), func(d string) bool { return strings.Contains(d, "*") })
	stanza["filesystem"] = files
	var creds []any
	for _, name := range config.ModelCredentialEnvNames {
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
// without the sandbox closes nothing, so it can't serve a sandboxed session.
func (p *ReadPlaces) usable(sandbox bool) bool {
	return p != nil && (!sandbox || len(p.Closed) > 0)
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

// CheckOwnSandboxSettings refuses a settings file of the person's own, or the
// host's managed one, that lets a sandboxed session's commands out of the
// sandbox. Claude Code merges these with what niwa passes, and nothing niwa
// passes takes them back. A missing file passes; one that can't be read or
// parsed doesn't.
func CheckOwnSandboxSettings(files ...string) error {
	for _, path := range files {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var doc struct {
			Sandbox struct {
				ExcludedCommands          any
				EnableWeakerNestedSandbox any
				Filesystem                struct{ Disabled any }
			}
		}
		if err != nil || json.Unmarshal(data, &doc) != nil {
			return fmt.Errorf("%s can't be read, so niwa can't tell whether it lets commands out of the sandbox", path)
		}
		var keys []string
		for _, k := range []struct {
			name string
			v    any
		}{
			{"sandbox.excludedCommands", doc.Sandbox.ExcludedCommands},
			{"sandbox.enableWeakerNestedSandbox", doc.Sandbox.EnableWeakerNestedSandbox},
			{"sandbox.filesystem.disabled", doc.Sandbox.Filesystem.Disabled},
		} {
			list, isList := k.v.([]any)
			if k.v != nil && k.v != false && (!isList || len(list) > 0) {
				keys = append(keys, k.name)
			}
		}
		if len(keys) > 0 {
			return fmt.Errorf("%s sets %s, which Claude Code applies to every session on this machine: a sandboxed review can't start with it, since it lets commands out of the sandbox. Take it out of that file, then run the command again", path, strings.Join(keys, ", "))
		}
	}
	return nil
}
