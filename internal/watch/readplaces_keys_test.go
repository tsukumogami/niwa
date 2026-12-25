package watch

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// keyPaths are the paths p's rules deny, each of which must be denied itself
// and with everything under it.
func keyPaths(t *testing.T, p *ReadPlaces) []string {
	t.Helper()
	var paths []string
	for _, rule := range p.Keys {
		path, ok := strings.CutPrefix(rule, "Read(/")
		path, end := strings.CutSuffix(path, ")")
		if !ok || !end || !filepath.IsAbs(path) {
			t.Fatalf("%q isn't a Read rule for an absolute path", rule)
		}
		if base, under := strings.CutSuffix(path, "/**"); under {
			if !slices.Contains(paths, base) {
				t.Errorf("%q has no rule for the path itself", rule)
			}
			continue
		}
		if !slices.Contains(p.Keys, "Read(/"+path+"/**)") {
			t.Errorf("%q has no rule for what is under it", rule)
		}
		paths = append(paths, path)
	}
	return paths
}

// newKeysHost is a machine whose toolchain, plugin and store lie beside keys,
// and the input of a document session there.
func newKeysHost(t *testing.T) (h *readPlacesHost, document ReadPlacesInput) {
	t.Helper()
	h = newReadPlacesHost(t)
	home := func(p string) string { return filepath.Join(h.home, p) }
	stores := home(".niwa/w-1/watch-koto")
	store := KotoStore{Live: filepath.Join(stores, "one", "live"), StoresRoot: stores, KotoHome: home(".koto")}
	plugin := home(".claude/plugins/cache/flow")
	mkdirs(t, store.Live, plugin, home(".cargo/bin"), home(".cargo/registry"), home(".ssh"), home(".docker/bin"))
	h.env["PATH"] = strings.Join([]string{home(".cargo/bin"), home(".docker/bin")}, string(os.PathListSeparator))
	document = h.in
	document.Store, document.PluginDir, document.Plugin = &store, plugin, "flow"
	return h, document
}

// The rules name where keys and logins are kept, and in a folder that holds an
// open place only the keys in it.
func TestReadPlacesKeys(t *testing.T) {
	h, document := newKeysHost(t)
	home := func(names ...string) []string { return under(h.home, names...) }
	always := home(".koto", ".ssh", ".aws", ".gnupg", ".config", ".cargo/credentials.toml", ".cargo/credentials", ".netrc", ".git-credentials", ".npmrc",
		".docker/config.json", ".claude/.credentials.json")
	settings := filepath.Dir(h.places(t).Settings)

	sameSet(t, "a review's", keyPaths(t, h.places(t)), append(slices.Clone(always), append(home(".claude", ".niwa"), settings)...))
	p, err := NewReadPlaces(document)
	if err != nil {
		t.Fatal(err)
	}
	sameSet(t, "a document session's", keyPaths(t, p), append(slices.Clone(always), settings))
}

// A deny rule wins over an open place, so none is over one or in one, by the
// place's own path or the one its links lead to.
func TestReadPlacesKeysLeaveOpenPlacesOpen(t *testing.T) {
	h, document := newKeysHost(t)
	check := func(t *testing.T, in ReadPlacesInput) {
		t.Helper()
		p, err := NewReadPlaces(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Keys) == 0 {
			t.Fatal("there are no rules")
		}
		for _, key := range keyPaths(t, p) {
			for _, k := range spellings(key) {
				for _, open := range p.Allow {
					if withinDir(open, k) || withinDir(k, open) {
						t.Errorf("the rule for %s covers the open place %s", key, open)
					}
				}
			}
		}
	}
	t.Run("review", func(t *testing.T) { check(t, h.in) })
	t.Run("document", func(t *testing.T) { check(t, document) })
	t.Run("an instance in a folder with keys", func(t *testing.T) {
		in := h.in
		in.WorkspaceRoot = filepath.Join(h.home, ".config", "ws")
		in.Instance = filepath.Join(in.WorkspaceRoot, "one")
		mkdirs(t, in.Instance)
		check(t, in)
	})
	t.Run("folders with keys that are links", func(t *testing.T) {
		in := document
		real := filepath.Join(h.base, "real-claude")
		mkdirs(t, filepath.Join(real, "plugins", "flow"))
		h.env["CLAUDE_CONFIG_DIR"] = filepath.Join(h.base, "claude-link")
		if err := os.Symlink(real, h.env["CLAUDE_CONFIG_DIR"]); err != nil {
			t.Fatal(err)
		}
		in.PluginDir = filepath.Join(real, "plugins", "flow")
		check(t, in)
	})
}

// A folder with keys that is a link is denied where it leads too.
func TestReadPlacesKeysFollowLinks(t *testing.T) {
	h := newReadPlacesHost(t)
	real := filepath.Join(h.base, "real-ssh")
	mkdirs(t, real)
	if err := os.Symlink(real, filepath.Join(h.home, ".ssh")); err != nil {
		t.Fatal(err)
	}
	if got := keyPaths(t, h.places(t)); !slices.Contains(got, real) || !slices.Contains(got, filepath.Join(h.home, ".ssh")) {
		t.Errorf("the rules name %q, want the link and %s", got, real)
	}
}

// The rules are in the file the session is launched with, after the WebFetch
// one, and a file without them isn't taken.
func TestLaunchSettingsHoldTheKeys(t *testing.T) {
	h, document := newKeysHost(t)
	for name, in := range map[string]ReadPlacesInput{"review": h.in, "document": document} {
		p, err := NewReadPlaces(in)
		if err != nil {
			t.Fatal(err)
		}
		doc := copyJSON(t, ReviewLaunchSettings(in.Instance, in.Store, p))
		var got []string
		for _, rule := range denyList(doc) {
			got = append(got, rule.(string))
		}
		if want := append([]string{WebFetchDenyRule}, p.Keys...); !slices.Equal(got, want) {
			t.Errorf("%s: deny = %q, want %q", name, got, want)
		}
		text := testLaunchText(in.Instance, `{}`, in.Store, p)
		opts := func(text string) []string { return []string{"--settings", putLaunchText(t, p, text)} }
		if err := CheckLaunchSettings(opts(text), in.Instance, in.Store, p); err != nil {
			t.Errorf("%s: the file niwa writes is refused: %v", name, err)
		}
		without := strings.Replace(text, `"`+p.Keys[0]+`",`, "", 1)
		if without == text {
			t.Fatalf("%s: the file doesn't hold %s", name, p.Keys[0])
		}
		if err := CheckLaunchSettings(opts(without), in.Instance, in.Store, p); err == nil {
			t.Errorf("%s: a file without %s is taken", name, p.Keys[0])
		}
	}
}
