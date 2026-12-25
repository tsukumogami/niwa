package watch

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// stubReadRoot makes a made-up top of the file system, with folders for the
// names that end in a slash, links for those that end in "@" and files for the
// rest, and has niwa read it as platform.
func stubReadRoot(t *testing.T, platform string, names ...string) string {
	t.Helper()
	top := resolvedTempDir(t)
	for _, name := range names {
		addTopEntry(t, top, name)
	}
	prevRoot, prevOS := readRootDir, readOS
	readRootDir, readOS = top, platform
	t.Cleanup(func() { readRootDir, readOS = prevRoot, prevOS })
	return top
}

func addTopEntry(t *testing.T, top, name string) {
	t.Helper()
	var err error
	switch path := filepath.Join(top, strings.Trim(name, "/@")); {
	case strings.HasSuffix(name, "/"):
		err = os.Mkdir(path, 0o700)
	case strings.HasSuffix(name, "@"):
		err = os.Symlink("/no-such-target", path)
	default:
		err = os.WriteFile(path, nil, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func under(top string, names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = filepath.Join(top, n)
	}
	return out
}

// Everything at the top of the file system is closed, files and links too,
// unless it is on the platform's short list of system folders.
func TestTopEntries(t *testing.T) {
	for _, tc := range []struct {
		platform             string
		entries, open, close []string
	}{
		{
			platform: "linux",
			entries: []string{"usr/", "bin@", "sbin@", "lib@", "lib64@", "etc/", "dev/", "proc/", "sys/",
				"home/", "root/", "mnt/", "data@", "swapfile", "System/", "lib-old/", "user/"},
			open:  []string{"bin", "etc", "lib", "lib64", "sbin", "usr"},
			close: []string{"System", "data", "home", "lib-old", "mnt", "root", "swapfile", "user"},
		},
		{
			platform: "darwin",
			entries:  []string{"usr/", "bin/", "sbin/", "etc@", "System/", "Library/", "dev/", "Users/", "Volumes/", "private/", "tmp@", ".file", "lib/"},
			open: []string{"Library", "System/Cryptexes", "System/Cryptexes/App", "System/Cryptexes/OS", "System/Library", "System/iOSSupport",
				"bin", "etc", "sbin", "usr"},
			close: []string{".file", "System/Volumes", "Users", "Volumes", "lib", "private", "tmp"},
		},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			top := stubReadRoot(t, tc.platform, tc.entries...)
			for _, dir := range []string{"Library", "Volumes", "Cryptexes", "iOSSupport", "Cryptexes/App", "Cryptexes/OS"} {
				mkdirs(t, filepath.Join(top, "System", dir))
			}
			open, closed, err := topEntries()
			if err != nil {
				t.Fatal(err)
			}
			if want := under(top, tc.open...); !slices.Equal(open, want) {
				t.Errorf("open = %v, want %v", open, want)
			}
			if want := under(top, tc.close...); !slices.Equal(closed, want) {
				t.Errorf("closed = %v, want %v", closed, want)
			}
		})
	}
}

// On macOS the other volumes hang below /System, so only its other entries are
// on the list, with the place the system's own disk images resolve to.
func TestSystemVolumesStayClosed(t *testing.T) {
	h := newReadPlacesHost(t)
	readOS = "darwin"
	system := filepath.Join(h.top, "System")
	images := filepath.Join(system, "Volumes", "Preboot", "Cryptexes")
	mkdirs(t, filepath.Join(system, "Library"), filepath.Join(system, "Cryptexes"), filepath.Join(images, "OS"), filepath.Join(system, "Volumes", "Data", "Users"))
	if err := os.Symlink(filepath.Join(images, "OS"), filepath.Join(system, "Cryptexes", "OS")); err != nil {
		t.Fatal(err)
	}
	p := h.places(t)
	sameSet(t, "Allow", p.Allow, append(h.always(), filepath.Join(h.top, "usr"), filepath.Join(system, "Library"),
		filepath.Join(system, "Cryptexes"), filepath.Join(system, "Cryptexes", "OS"), filepath.Join(images, "OS")))
	if volumes := filepath.Join(system, "Volumes"); !slices.Contains(p.Closed, volumes) {
		t.Errorf("Closed %v lacks %s", p.Closed, volumes)
	}
	if err := p.CheckTop(); err != nil {
		t.Errorf("the top as it was staged: %v", err)
	}

	// The images' folder can be the link itself.
	if err := os.RemoveAll(filepath.Join(system, "Cryptexes")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(images, filepath.Join(system, "Cryptexes")); err != nil {
		t.Fatal(err)
	}
	sameSet(t, "Allow through the link", h.places(t).Allow, append(h.always(), filepath.Join(h.top, "usr"), filepath.Join(system, "Library"),
		filepath.Join(system, "Cryptexes"), images, filepath.Join(system, "Cryptexes", "OS"), filepath.Join(images, "OS")))
	if err := os.RemoveAll(system); err != nil {
		t.Fatal(err)
	}
	addTopEntry(t, h.top, "System")
	if _, err := NewReadPlaces(h.in); err == nil {
		t.Error("a system folder that can't be listed got a list")
	}
}

// A folder that has to stay closed can't lie in a system folder, or hold one:
// the refusal names both. Without the sandbox no system folder is on the list.
func TestNewReadPlacesRefusesAFolderInASystemFolder(t *testing.T) {
	for name, move := range map[string]func(h *readPlacesHost, dir string){
		"the home":          func(h *readPlacesHost, dir string) { h.in.Home = dir },
		"the workspace":     func(h *readPlacesHost, dir string) { h.in.WorkspaceRoot = dir },
		"the configuration": func(h *readPlacesHost, dir string) { h.env["CLAUDE_CONFIG_DIR"] = dir },
		"the koto home":     func(h *readPlacesHost, dir string) { h.env["KOTO_HOME"] = dir },
	} {
		t.Run(name, func(t *testing.T) {
			h := newReadPlacesHost(t)
			usr := filepath.Join(h.top, "usr")
			dir := filepath.Join(usr, "local", "own")
			mkdirs(t, dir)
			link := filepath.Join(h.base, "own")
			if err := os.Symlink(dir, link); err != nil {
				t.Fatal(err)
			}
			for _, d := range []string{dir, usr, link} {
				move(h, d)
				_, err := NewReadPlaces(h.in)
				if err == nil || !strings.Contains(err.Error(), d) || !strings.Contains(err.Error(), usr) {
					t.Errorf("%s: err = %v, want a refusal naming it and %s", d, err, usr)
				}
			}
			h.in.Sandbox = false
			if _, err := NewReadPlaces(h.in); err != nil {
				t.Errorf("without the sandbox: %v", err)
			}
		})
	}
}

// Homebrew's bin folder holds links into Cellar, which lies beside it with opt.
// Where there is no Cellar, opt is some other folder.
func TestNewReadPlacesHomebrew(t *testing.T) {
	h := newReadPlacesHost(t)
	base := func(p string) string { return filepath.Join(h.base, p) }
	mkdirs(t, base("brew/bin"), base("brew/Cellar"), base("brew/opt"), base("brew/var"),
		base("half/bin"), base("half/Cellar"), base("other/bin"), base("other/opt"),
		base("tap/tools"), base("tap/Cellar"),
		filepath.Join(h.home, ".config", "bin"), filepath.Join(h.home, ".config", "Cellar"))
	h.env["PATH"] = strings.Join([]string{base("brew/bin"), base("half/bin/"), base("other/bin"), base("tap/tools"), filepath.Join(h.home, ".config", "bin")}, string(os.PathListSeparator))
	sameSet(t, "Allow", h.places(t).Allow, append(h.always(), filepath.Join(h.top, "usr"),
		base("brew/bin"), base("brew/Cellar"), base("brew/opt"), base("half/bin"), base("half/Cellar"), base("other/bin"), base("tap/tools")))

	h.env["PATH"] = "/bin"
	if p := h.places(t); slices.Contains(p.Allow, "/opt") || slices.Contains(p.Allow, "/") {
		t.Errorf("/bin on the PATH opened /opt: %v", p.Allow)
	}
}

// tsuku's tools/current holds links and start scripts for the tools beside it,
// which load libraries from libs. The rest of tsuku's folder stays closed, and
// so does a place outside it that a tool there links to.
func TestNewReadPlacesTsuku(t *testing.T) {
	h := newReadPlacesHost(t)
	base := func(p string) string { return filepath.Join(h.base, p) }
	mkdirs(t, base("tsuku/tools/current"), base("tsuku/tools/jq-1.0/bin"), base("tsuku/tools/node-2.0/bin"),
		base("tsuku/libs/zlib-1.0/lib"), base("tsuku/data"), base("tsuku/bin"), base("elsewhere/bin"),
		base("bare/tools/current"), base("other/tools/bin"), base("other/libs"), base("apps/current"), base("apps/libs"))
	for path, body := range map[string]string{
		"tsuku/env.local": "", "tsuku/config.toml": "", "tsuku/state.json": "{}",
		"tsuku/tools/jq-1.0/bin/jq": "", "tsuku/tools/node-2.0/bin/node": "", "elsewhere/bin/own": "",
		"tsuku/tools/current/node": "#!/bin/sh\nexec " + base("tsuku/tools/node-2.0/bin/node") + "\n",
	} {
		if err := os.WriteFile(base(path), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for tool, target := range map[string]string{"jq": "tsuku/tools/jq-1.0/bin/jq", "own": "elsewhere/bin/own"} {
		if err := os.Symlink(base(target), base("tsuku/tools/current/"+tool)); err != nil {
			t.Fatal(err)
		}
	}
	h.env["PATH"] = strings.Join([]string{base("tsuku/tools/current/"), base("bare/tools/current"), base("other/tools/bin"),
		base("apps/current"), "tools/current"}, string(os.PathListSeparator))
	p := h.places(t)
	sameSet(t, "Allow", p.Allow, append(h.always(), filepath.Join(h.top, "usr"),
		base("tsuku/tools/current"), base("tsuku/tools"), base("tsuku/libs"),
		base("bare/tools/current"), base("bare/tools"), base("other/tools/bin"), base("apps/current")))

	open := func(path string) bool {
		return slices.ContainsFunc(p.Allow, func(dir string) bool { return withinFold(path, dir) })
	}
	for _, path := range []string{"tsuku/tools/current/node", "tsuku/tools/node-2.0/bin/node", "tsuku/tools/jq-1.0/bin/jq", "tsuku/libs/zlib-1.0/lib"} {
		if !open(base(path)) {
			t.Errorf("%s is closed", path)
		}
	}
	for _, path := range []string{"tsuku", "tsuku/env.local", "tsuku/config.toml", "tsuku/state.json", "tsuku/data", "tsuku/bin", "elsewhere/bin/own"} {
		if open(base(path)) {
			t.Errorf("%s is open", path)
		}
	}
}

// A tsuku folder that is or holds a folder that has to stay closed isn't
// opened by its tools being on the PATH.
func TestNewReadPlacesTsukuKeepsGuardedFoldersClosed(t *testing.T) {
	h := newReadPlacesHost(t)
	current := filepath.Join(h.base, "x", "tools", "current")
	config := filepath.Join(h.base, "x", "tools", "claude")
	mkdirs(t, current, config)
	if err := os.Symlink(h.home, filepath.Join(h.base, "x", "libs")); err != nil {
		t.Fatal(err)
	}
	h.env["PATH"], h.env["CLAUDE_CONFIG_DIR"] = current, config
	sameSet(t, "Allow", h.places(t).Allow, append(h.always(), filepath.Join(h.top, "usr"), current))
}

// Claude Code's own program is opened with the folder of its versions, and
// alone when it is installed another way. Nothing above it is opened.
func TestNewReadPlacesClaude(t *testing.T) {
	for name, tc := range map[string]struct{ real, open string }{
		"in a folder of versions":     {"share/claude/versions/1.2.3", "share/claude/versions"},
		"installed another way":       {"modules/claude-code/cli.js", "modules/claude-code/cli.js"},
		"below a folder of versions":  {"versions/v1/bin/claude", "versions/v1/bin/claude"},
		"in the configuration folder": {"home/.claude/local/claude", ""},
		"in the home":                 {"home/claude-1.2.3", "home/claude-1.2.3"},
		"in versions of the home":     {"home/.config/versions/claude", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newReadPlacesHost(t)
			bin, later := filepath.Join(h.base, "bin"), filepath.Join(h.base, "later")
			real := filepath.Join(h.base, filepath.FromSlash(tc.real))
			mkdirs(t, bin, later, filepath.Dir(real), filepath.Join(h.base, "folder"))
			if err := os.WriteFile(real, nil, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, filepath.Join(bin, "claude")); err != nil {
				t.Fatal(err)
			}
			// The first one on the PATH is the one that runs.
			if err := os.Symlink(filepath.Join(h.base, "folder"), filepath.Join(later, "claude")); err != nil {
				t.Fatal(err)
			}
			h.env["PATH"] = strings.Join([]string{"relative", bin, later}, string(os.PathListSeparator))
			want := append(h.always(), filepath.Join(h.top, "usr"), bin, later)
			if tc.open != "" {
				want = append(want, filepath.Join(h.base, filepath.FromSlash(tc.open)))
			}
			sameSet(t, "Allow", h.places(t).Allow, want)

			// A folder with that name isn't the program.
			h.env["PATH"] = later
			sameSet(t, "Allow with a folder", h.places(t).Allow, append(h.always(), filepath.Join(h.top, "usr"), later))
		})
	}
}

// A temporary folder that isn't absolute names no place, so it stops the stage.
func TestNewReadPlacesRefusesARelativeTemporaryFolder(t *testing.T) {
	h := newReadPlacesHost(t)
	for _, sandbox := range []bool{true, false} {
		h.in.Sandbox = sandbox
		h.env["CLAUDE_CODE_TMPDIR"] = "tmp"
		if _, err := NewReadPlaces(h.in); err == nil || !strings.Contains(err.Error(), "CLAUDE_CODE_TMPDIR") {
			t.Errorf("sandbox %v: err = %v, want a refusal naming the variable", sandbox, err)
		}
	}
}

// A platform niwa has no list for, or a top it can't list, closes nothing it
// knows of, so it is an error rather than an empty list.
func TestTopEntriesRefusesWhatItCantList(t *testing.T) {
	inst := resolvedTempDir(t)
	in := ReadPlacesInput{Instance: inst, Home: "/no-such-home", WorkspaceRoot: "/no-such-home/ws", Sandbox: true, Getenv: noEnv}
	stubReadRoot(t, "plan9", "usr/")
	if _, err := NewReadPlaces(in); err == nil {
		t.Error("an unknown platform got a list")
	}
	readOS, readRootDir = "linux", filepath.Join(inst, "none")
	if _, err := NewReadPlaces(in); err == nil {
		t.Error("a top that can't be listed got a list")
	}
}

func noEnv(string) string { return "" }

// An entry that appeared at the top since the staging isn't closed by the
// session's sandbox, so the session isn't run again.
func TestCheckTop(t *testing.T) {
	top := stubReadRoot(t, "linux", "usr/", "home/")
	p := &ReadPlaces{Closed: under(top, "home")}
	if err := p.CheckTop(); err != nil {
		t.Errorf("the top as it was staged: %v", err)
	}
	addTopEntry(t, top, "lib64/")
	if err := p.CheckTop(); err != nil {
		t.Errorf("a new system folder: %v", err)
	}
	for _, name := range []string{"disk/", "file", "link@"} {
		addTopEntry(t, top, name)
		path := filepath.Join(top, strings.Trim(name, "/@"))
		if err := p.CheckTop(); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: err = %v, want a refusal naming %s", name, err, path)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	addTopEntry(t, top, "disk/")
	if err := (&ReadPlaces{}).CheckTop(); err != nil {
		t.Errorf("a session with no Bash: %v", err)
	}
	readRootDir = filepath.Join(top, "none")
	if err := p.CheckTop(); err == nil {
		t.Error("a top that can't be listed passed")
	}
}

// readPlacesHost is a made-up machine: a top, a home with credentials and
// tools in it, a workspace with one instance, and a PATH.
type readPlacesHost struct {
	top, base, home, root, inst string
	in                          ReadPlacesInput
	env                         map[string]string
}

func newReadPlacesHost(t *testing.T) *readPlacesHost {
	t.Helper()
	h := &readPlacesHost{top: stubReadRoot(t, "linux", "usr/", "home/", "disk/"), base: resolvedTempDir(t)}
	h.home = filepath.Join(h.base, "home")
	h.root = filepath.Join(h.home, "ws")
	h.inst = filepath.Join(h.root, "ws+review")
	h.env = map[string]string{"CLAUDE_CODE_TMPDIR": filepath.Join(h.base, "tmp")}
	mkdirs(t, h.inst)
	h.in = ReadPlacesInput{Instance: h.inst, WorkspaceRoot: h.root, Home: h.home, Sandbox: true,
		Getenv: func(k string) string { return h.env[k] }}
	return h
}

func (h *readPlacesHost) places(t *testing.T) *ReadPlaces {
	t.Helper()
	p, err := NewReadPlaces(h.in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// always is what every review may read.
func (h *readPlacesHost) always() []string { return []string{h.inst} }

func sameSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Errorf("%s =\n  %s\nwant\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// A review's list holds its instance and the system folders, and closes the
// rest of the top, the home and the workspace root.
func TestNewReadPlacesReview(t *testing.T) {
	h := newReadPlacesHost(t)
	p := h.places(t)
	sameSet(t, "Allow", p.Allow, append(h.always(), filepath.Join(h.top, "usr")))
	sameSet(t, "Closed", p.Closed, append(under(h.top, "home", "disk"), h.home, h.root))
	settings := hostdir.WatchSettingsPath(h.home, h.root, "ws+review")
	if p.Settings != settings {
		t.Errorf("Settings = %q, want %q", p.Settings, settings)
	}
	sameSet(t, "Refuse", p.Refuse, []string{filepath.Join(h.inst, ".claude", "settings.json"), settings})
	if p.KotoHome != "" {
		t.Errorf("a review's list names the koto home %q", p.KotoHome)
	}

	// Without the sandbox there is no Bash, so nothing a build needs is there.
	h.env["PATH"] = filepath.Join(h.home, "tools")
	mkdirs(t, h.env["PATH"])
	h.in.Sandbox = false
	p = h.places(t)
	sameSet(t, "Allow without the sandbox", p.Allow, h.always())
	sameSet(t, "Closed without the sandbox", p.Closed, nil)
}

// A document session has its live store and its plugin besides, and the rest of
// the stores and the koto home closed.
func TestNewReadPlacesDocument(t *testing.T) {
	h := newReadPlacesHost(t)
	stores := filepath.Join(h.home, ".niwa", "w-1", "watch-koto")
	store := KotoStore{Live: filepath.Join(stores, "one", "live"), StoresRoot: stores, KotoHome: filepath.Join(h.home, "koto")}
	plugin := filepath.Join(h.root, ".niwa", "plugins", "flow")
	h.in.Store, h.in.PluginDir = &store, plugin
	if _, err := NewReadPlaces(h.in); err == nil {
		t.Error("a list was made with no store on disk")
	}
	mkdirs(t, store.Live)
	if _, err := NewReadPlaces(h.in); err == nil {
		t.Error("a list was made with no plugin on disk")
	}
	mkdirs(t, plugin)
	p := h.places(t)
	sameSet(t, "Allow", p.Allow, append(h.always(), filepath.Join(h.top, "usr"), store.Live, plugin))
	sameSet(t, "Closed", p.Closed, append(under(h.top, "home", "disk"), h.home, h.root, store.KotoHome, stores))

	if other := p.OtherKotoHome(store); other != "" {
		t.Errorf("the same koto home reads as %q", other)
	}
	moved := store
	moved.KotoHome = "/elsewhere"
	if other := p.OtherKotoHome(moved); other != store.KotoHome {
		t.Errorf("OtherKotoHome = %q, want the staged %q", other, store.KotoHome)
	}
	var none *ReadPlaces
	if other := none.OtherKotoHome(store); other != "" {
		t.Errorf("no list names the koto home %q", other)
	}
}

// What a build reads is on the list folder by folder. A folder on the PATH, or
// one a tool there links into, that is or holds the home, the workspace or a
// credential is left out.
func TestNewReadPlacesBuildDirs(t *testing.T) {
	h := newReadPlacesHost(t)
	home := func(p string) string { return filepath.Join(h.home, p) }
	base := func(p string) string { return filepath.Join(h.base, p) }
	mkdirs(t, home(".local/bin"), home(".cargo/registry"), home(".cargo/git"), home(".cargo/bin"),
		home(".rustup/toolchains"), home(".npm/_cacache"), home(".ssh/bin"), home(".config/tool/bin"), home(".niwa/bin"),
		home(".claude/bin"), home(".koto/bin"), home(".aws/bin"), home(".gnupg/bin"),
		base("node/bin"), base("node/lib/npm/bin"), base("go"), base("gocache"), base("rust/bin"), base("rust/lib"))
	for path, body := range map[string]string{
		home(".cargo/credentials.toml"): "", home(".rustup/settings.toml"): "", home("rustdoc"): "",
		base("node/bin/node"): "", base("node/lib/npm/bin/cli.js"): "", base("node/lib/npm/package.json"): "{}",
		base("rust/bin/rustc"): "", home(".aws/bin/npx"): "",
	} {
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for tool, target := range map[string]string{
		"node": base("node/bin/node"), "npm": base("node/lib/npm/bin/cli.js"), "rustc": base("rust/bin/rustc"),
		// Into the home itself, and into a folder with credentials.
		"rustdoc": home("rustdoc"), "npx": home(".aws/bin/npx"),
	} {
		if err := os.Symlink(target, filepath.Join(home(".local/bin"), tool)); err != nil {
			t.Fatal(err)
		}
	}
	// A link whose name says nothing of where it leads.
	if err := os.Symlink(h.home, base("shortcut")); err != nil {
		t.Fatal(err)
	}
	h.env["PATH"] = strings.Join([]string{
		home(".local/bin"),
		h.home, h.base, "/", h.root, base("shortcut"),
		home(".ssh/bin"), home(".config/tool/bin"), home(".niwa/bin"), home(".claude/bin"), home(".koto/bin"), home(".cargo"), home(".gnupg/bin"),
		"relative", base("missing"), base("no*de"), "",
	}, string(os.PathListSeparator))
	h.in.GoDirs = []string{base("go"), base("gocache"), base("no-modcache"), ""}

	sameSet(t, "Allow", h.places(t).Allow, append(h.always(), filepath.Join(h.top, "usr"),
		home(".local/bin"), home(".cargo/registry"), home(".cargo/git"), home(".cargo/bin"),
		home(".rustup/toolchains"), home(".rustup/settings.toml"), home(".npm/_cacache"),
		base("node/bin"), base("node/lib"), base("node/lib/npm/bin"), base("node/lib/npm"),
		base("rust/bin"), base("rust/lib"), base("go"), base("gocache")))
}

// The instance must be a folder that can be named exactly.
func TestNewReadPlacesRefusesTheInstance(t *testing.T) {
	h := newReadPlacesHost(t)
	odd := filepath.Join(h.root, "ws+[x]")
	mkdirs(t, odd)
	for _, inst := range []string{"", "relative", odd, filepath.Join(h.root, "missing")} {
		h.in.Instance = inst
		if p, err := NewReadPlaces(h.in); err == nil {
			t.Errorf("instance %q got the list %+v", inst, p)
		}
	}
}

// The instance root's settings file is refused, by the instance's own path and
// by the one it resolves to, and so is the file the session is launched with.
// No other settings file is: the stage leaves
// nothing in them to keep from the session.
func TestNewReadPlacesRefusesSettingsFiles(t *testing.T) {
	h := newReadPlacesHost(t)
	for _, f := range []string{"app/.claude/settings.local.json", "pr-clone/.claude/settings.json"} {
		path := filepath.Join(h.inst, f)
		mkdirs(t, filepath.Dir(path))
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(h.base, "inst")
	if err := os.Symlink(h.inst, link); err != nil {
		t.Fatal(err)
	}
	sameSet(t, "Refuse", h.places(t).Refuse, []string{filepath.Join(h.inst, ".claude/settings.json"), h.places(t).Settings})
	h.in.Instance = link
	p := h.places(t)
	if !slices.Contains(p.Allow, link) || !slices.Contains(p.Allow, h.inst) {
		t.Errorf("Allow %v lacks the link or what it leads to", p.Allow)
	}
	for _, f := range []string{filepath.Join(link, ".claude/settings.json"), filepath.Join(h.inst, ".claude/settings.json")} {
		if !slices.Contains(p.Refuse, f) {
			t.Errorf("Refuse %v lacks %s", p.Refuse, f)
		}
	}
}

// The session's sandbox block comes from the list, exactly.
func TestReadPlacesWritesTheSandboxBlock(t *testing.T) {
	p := &ReadPlaces{Allow: []string{"/i/it's", "/usr"}, Refuse: []string{"/i/it's/.claude/settings.json"}, Closed: []string{"/home"}, Withheld: []string{"DEPLOY_TOKEN", "NIWA_CALLER_KEY"}}
	const creds = `"credentials":{"envVars":[{"name":"ANTHROPIC_API_KEY","mode":"deny"},{"name":"ANTHROPIC_AUTH_TOKEN","mode":"deny"},{"name":"CLAUDE_CODE_OAUTH_TOKEN","mode":"deny"},{"name":"DEPLOY_TOKEN","mode":"deny"},{"name":"NIWA_CALLER_KEY","mode":"deny"}]}`
	const head = `{"enabled":true,"failIfUnavailable":true,"allowUnsandboxedCommands":false,"network":{"allowedDomains":[]},` + creds + `,"filesystem":`
	const reads = `"denyRead":["/home","/i/it's/.claude/settings.json"],"allowRead":["/i/it's","/usr"]`
	store := KotoStore{Live: "/s/one/live", StoresRoot: "/s", KotoHome: "/k"}
	const closed = `"/i/it's/.niwa","/i/it's/.claude","/i/it's/CLAUDE.md","/i/it's/CLAUDE.local.md","/i/it's/AGENTS.md","/i/it's/.git"]`
	denied, err := json.Marshal(store.deniedPaths())
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		store *KotoStore
		want  string
	}{
		"review":   {nil, head + `{"denyWrite":[` + closed + `,` + reads + `}}`},
		"document": {&store, head + `{"allowWrite":["/s/one/live"],"denyWrite":` + strings.TrimSuffix(string(denied), "]") + `,` + closed + `,` + reads + `}}`},
	} {
		got := p.sandboxStanza("/i/it's", tc.store)
		if !sameJSON(got, json.RawMessage(tc.want)) {
			b, _ := json.Marshal(got)
			t.Errorf("%s: sandbox =\n%s\nwant\n%s", name, b, tc.want)
		}
	}
}

// sandboxEdits are single changes to a sandbox block, each of which opens
// something or takes a rule out.
var sandboxEdits = map[string]func(sb, files map[string]any){
	"no denyRead":        func(_, files map[string]any) { delete(files, "denyRead") },
	"one denyRead less":  func(_, files map[string]any) { files["denyRead"] = files["denyRead"].([]any)[1:] },
	"no allowRead":       func(_, files map[string]any) { delete(files, "allowRead") },
	"one allowRead more": func(_, files map[string]any) { files["allowRead"] = append(files["allowRead"].([]any), "/home") },
	"one allowWrite more": func(_, files map[string]any) {
		writes, _ := files["allowWrite"].([]any)
		files["allowWrite"] = append(writes, "/home")
	},
	"filesystem disabled": func(_, files map[string]any) { files["disabled"] = true },
	"no filesystem":       func(sb, _ map[string]any) { delete(sb, "filesystem") },
	"no credentials":      func(sb, _ map[string]any) { delete(sb, "credentials") },
	"one credential less": func(sb, _ map[string]any) {
		c := sb["credentials"].(map[string]any)
		c["envVars"] = c["envVars"].([]any)[1:]
	},
	"commands excluded":          func(sb, _ map[string]any) { sb["excludedCommands"] = []any{"cat"} },
	"an empty excluded list":     func(sb, _ map[string]any) { sb["excludedCommands"] = []any{} },
	"a weaker nested sandbox":    func(sb, _ map[string]any) { sb["enableWeakerNestedSandbox"] = false },
	"unsandboxed commands":       func(sb, _ map[string]any) { sb["allowUnsandboxedCommands"] = true },
	"unsandboxed commands unset": func(sb, _ map[string]any) { delete(sb, "allowUnsandboxedCommands") },
	"a socket": func(sb, _ map[string]any) {
		sb["network"].(map[string]any)["allowUnixSockets"] = []any{"/s"}
	},
}

// The settings check wants exactly the block the session was staged with, for
// both kinds, and so does the check of the launch's own --settings, which
// Claude Code puts above the instance's.
func TestSandboxBlockMustBeTheStagedOne(t *testing.T) {
	inst := t.TempDir()
	store := testKotoStore(t)
	review, doc := testReadPlaces(inst), testDocumentPlaces(inst, store)
	type kind struct {
		apply  func() error
		verify func(map[string]any) error
		launch func(settings string) error
		doc    map[string]any
	}
	opts := func(settings string) []string {
		return []string{"--permission-mode", ReviewPermissionMode, "--strict-mcp-config", SettingSourcesFlag, SettingSources, "--settings", settings}
	}
	kinds := map[string]kind{
		"review": {
			func() error { return ApplyReviewSettings(inst, true, review) },
			func(s map[string]any) error { return VerifyReviewSettings(s, inst, true, review) },
			func(s string) error {
				return CheckReviewSavedOptions(opts(putLaunchText(t, review, s)), inst, true, review)
			},
			ReviewLaunchSettings(inst, nil, review),
		},
		"document": {
			func() error { return ApplyDocumentSettings(inst, store, doc, "flow") },
			func(s map[string]any) error { return VerifyDocumentSettings(s, inst, store, doc) },
			func(s string) error { return CheckLaunchSettings(opts(putLaunchText(t, doc, s)), inst, &store, doc) },
			ReviewLaunchSettings(inst, &store, doc),
		},
	}
	for name, k := range kinds {
		t.Run(name, func(t *testing.T) {
			if err := os.RemoveAll(filepath.Join(inst, ".claude")); err != nil {
				t.Fatal(err)
			}
			if err := k.apply(); err != nil {
				t.Fatal(err)
			}
			k.doc["env"] = testLaunchEnv(nil)
			launch := func(edit func(sb, files map[string]any)) string {
				d := copyJSON(t, k.doc)
				sb := d["sandbox"].(map[string]any)
				edit(sb, sb["filesystem"].(map[string]any))
				b, err := json.Marshal(d)
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			none := func(_, _ map[string]any) {}
			if err := k.verify(readSettings(t, inst)); err != nil {
				t.Fatalf("the staged settings: %v", err)
			}
			if err := k.launch(launch(none)); err != nil {
				t.Fatalf("the launch's settings: %v", err)
			}
			for change, edit := range sandboxEdits {
				got := readSettings(t, inst)
				sb := got["sandbox"].(map[string]any)
				edit(sb, sb["filesystem"].(map[string]any))
				if err := k.verify(got); err == nil {
					t.Errorf("%s passed the settings check", change)
				}
				if err := k.launch(launch(edit)); err == nil {
					t.Errorf("%s passed the launch check", change)
				}
			}
			loose := func(sb, _ map[string]any) { delete(sb["network"].(map[string]any), "strictAllowlist") }
			if err := k.launch(launch(loose)); err == nil {
				t.Error("a launch without strictAllowlist passed")
			}
		})
	}
}

func copyJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// A document session's launch carries its --settings once, in either form.
func TestCheckLaunchSettings(t *testing.T) {
	inst := t.TempDir()
	store := testKotoStore(t)
	places := testDocumentPlaces(inst, store)
	d := ReviewLaunchSettings(inst, &store, places)
	d["env"] = testLaunchEnv(map[string]any{"K": "s3cr3t-marker"})
	encode := func(d map[string]any) string {
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	good := encode(d)
	more := maps.Clone(d)
	more["permissions"] = map[string]any{}
	noEnvKey := maps.Clone(d)
	delete(noEnvKey, "env")
	for name, tc := range map[string]struct {
		opts []string
		ok   bool
	}{
		"apart":        {[]string{"--name", "n", "--settings", good}, true},
		"joined":       {[]string{"--settings=" + good}, true},
		"missing":      {[]string{"--name", "n"}, false},
		"no value":     {[]string{"--settings"}, false},
		"twice":        {[]string{"--settings", good, "--settings", good}, false},
		"env alone":    {[]string{"--settings", `{"env":{}}`}, false},
		"another key":  {[]string{"--settings", encode(more)}, false},
		"no env":       {[]string{"--settings", encode(noEnvKey)}, false},
		"not json":     {[]string{"--settings", "s3cr3t-marker"}, false},
		"a second one": {[]string{"--settings", good, `--settings={"env":{}}`}, false},
	} {
		err := CheckLaunchSettings(putLaunchOption(t, places, tc.opts), inst, &store, places)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want accepted %v", name, err, tc.ok)
		}
		if err != nil && strings.Contains(err.Error(), "s3cr3t-marker") {
			t.Errorf("%s: the refusal quotes the settings: %v", name, err)
		}
	}
	// A review's block isn't a document session's.
	review := ReviewLaunchSettings(inst, nil, places)
	review["env"] = testLaunchEnv(nil)
	if err := CheckLaunchSettings(putLaunchOption(t, places, []string{"--settings", encode(review)}), inst, &store, places); err == nil {
		t.Error("a launch without the store's write lists passed")
	}
	// A document in the option itself is refused, however right it is.
	if err := CheckLaunchSettings([]string{"--settings", good}, inst, &store, places); err == nil || strings.Contains(err.Error(), "s3cr3t-marker") {
		t.Errorf("a settings document on the command line: err = %v, want a refusal without its values", err)
	}
}

// Without a recorded list, or with one made without the sandbox where the
// sandbox is on, nothing is written, passed or accepted.
func TestNoListNoSession(t *testing.T) {
	inst := t.TempDir()
	store := testKotoStore(t)
	good := testReadPlaces(inst)
	if err := ApplyReviewSettings(inst, true, good); err != nil {
		t.Fatal(err)
	}
	settings := readSettings(t, inst)
	opts := putLaunchOption(t, good, []string{"--permission-mode", ReviewPermissionMode, "--strict-mcp-config", SettingSourcesFlag, SettingSources, "--settings", testLaunchText(inst, `{}`, nil, good)})
	open := &ReadPlaces{Guard: good.Guard, Allow: good.Allow, Refuse: good.Refuse, Settings: good.Settings, SettingsSum: good.SettingsSum}
	for name, check := range map[string]func(*ReadPlaces) error{
		"apply":           func(p *ReadPlaces) error { return ApplyReviewSettings(t.TempDir(), true, p) },
		"re-apply":        func(p *ReadPlaces) error { return ReapplyReviewSettings(t.TempDir(), true, p, "") },
		"apply document":  func(p *ReadPlaces) error { return ApplyDocumentSettings(t.TempDir(), store, p, "flow") },
		"verify":          func(p *ReadPlaces) error { return VerifyReviewSettings(settings, inst, true, p) },
		"verify document": func(p *ReadPlaces) error { return VerifyDocumentSettings(settings, inst, store, p) },
		"saved options":   func(p *ReadPlaces) error { return CheckReviewSavedOptions(opts, inst, true, p) },
		"launch settings": func(p *ReadPlaces) error { return CheckLaunchSettings(opts, inst, &store, p) },
	} {
		if err := check(nil); !errors.Is(err, errNoReadPlaces) {
			t.Errorf("%s with no list: %v, want %v", name, err, errNoReadPlaces)
		}
		if err := check(open); !errors.Is(err, errNoReadPlaces) {
			t.Errorf("%s with a list that closes nothing: %v, want %v", name, err, errNoReadPlaces)
		}
	}
	if err := ApplyReviewSettings(t.TempDir(), false, nil); !errors.Is(err, errNoReadPlaces) {
		t.Errorf("no list without the sandbox: %v", err)
	}
	if err := ApplyReviewSettings(t.TempDir(), false, open); err != nil {
		t.Errorf("a list that closes nothing, without the sandbox: %v", err)
	}
}

// Settings as the niwa before the read lists wrote them: every built-in tool
// approved, no read list in the sandbox. They are refused even beside a list.
func TestEarlierSettingsAreRefused(t *testing.T) {
	inst := t.TempDir()
	places := testReadPlaces(inst)
	if err := ApplyReviewSettings(inst, true, places); err != nil {
		t.Fatal(err)
	}
	s := readSettings(t, inst)
	for _, raw := range s["hooks"].(map[string]any)["PreToolUse"].([]any) {
		if e := raw.(map[string]any); hookCommand(e) == hookCommand(autoAllowHook()) {
			e["matcher"] = "Bash|Read|Glob|Grep"
		}
	}
	block := noEgressSandboxStanza()
	block["filesystem"] = reviewFilesystemStanza(inst)
	s["sandbox"] = block
	s = copyJSON(t, s)
	if err := VerifyReviewSettings(s, inst, true, nil); !errors.Is(err, errNoReadPlaces) {
		t.Errorf("no list: %v, want %v", err, errNoReadPlaces)
	}
	if err := VerifyReviewSettings(s, inst, true, places); err == nil {
		t.Error("earlier settings pass beside a list")
	}
}
