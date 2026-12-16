package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hostConfig is a config as a developer's machine holds it: niwa's own
// layout, a comment explaining a hand edit, a [global] key this build has no
// field for, the host env layer, and three registry entries, one of them
// quoted. Removing one entry must leave every other byte where it was.
const hostConfig = `# niwa machine config
[global]
  clone_protocol = "https"
  # kept on purpose: the network here is slow
  clone_workers = 2
  some_future_key = "a newer niwa wrote this"

[registry]
  [registry.alpha]
    source = "/ws/alpha/.niwa/workspace.toml"
    root = "/ws/alpha"
  [registry.gone]
    source = "/ws/gone/.niwa/workspace.toml"
    root = "/ws/gone"
    source_url = "https://example.com/org/cfg"
  [registry."dotted.name"]
    source = "/ws/dotted/.niwa/workspace.toml"
    root = "/ws/dotted"

[env]
  [env.vars]
    FOO = "bar"
`

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "niwa", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func byName(names ...string) func(string, RegistryEntry) bool {
	return func(name string, _ RegistryEntry) bool {
		for _, n := range names {
			if n == name {
				return true
			}
		}
		return false
	}
}

func TestRemoveRegistryEntryKeepsEveryOtherByte(t *testing.T) {
	path := writeConfig(t, hostConfig)

	res, err := RemoveRegistryEntriesFrom(path, byName("gone"))
	if err != nil {
		t.Fatalf("RemoveRegistryEntriesFrom: %v", err)
	}
	if strings.Join(res.Removed, ",") != "gone" || res.Reformatted {
		t.Fatalf("result = %+v; want gone removed by a text edit", res)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(hostConfig, `  [registry.gone]
    source = "/ws/gone/.niwa/workspace.toml"
    root = "/ws/gone"
    source_url = "https://example.com/org/cfg"
`, "", 1)
	if string(got) != want {
		t.Errorf("config after removal:\n%s\nwant:\n%s", got, want)
	}

	cfg, err := LoadGlobalConfigFrom(path)
	if err != nil {
		t.Fatalf("the config no longer loads: %v", err)
	}
	if cfg.LookupWorkspace("gone") != nil {
		t.Error("the removed entry is still registered")
	}
	for _, n := range []string{"alpha", "dotted.name"} {
		if cfg.LookupWorkspace(n) == nil {
			t.Errorf("entry %s was lost", n)
		}
	}
	if cfg.Global.CloneWorkers != 2 || cfg.Global.CloneProtocol != "https" {
		t.Errorf("[global] changed: %+v", cfg.Global)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v; want 0600", info.Mode().Perm())
	}
}

func TestRemoveRegistryEntryQuotedName(t *testing.T) {
	path := writeConfig(t, hostConfig)
	res, err := RemoveRegistryEntriesFrom(path, byName("dotted.name"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Reformatted {
		t.Error("a quoted table name fell back to a rewrite")
	}
	got, _ := os.ReadFile(path)
	if strings.Contains(string(got), "dotted") {
		t.Errorf("the quoted entry is still there:\n%s", got)
	}
	if !strings.Contains(string(got), "[registry.gone]") || !strings.Contains(string(got), "# kept on purpose") {
		t.Errorf("other content was lost:\n%s", got)
	}
}

func TestRemoveRegistryEntryLastOneLeavesTheRest(t *testing.T) {
	const only = `[global]
  clone_protocol = "ssh"

[registry]
  [registry.solo]
    source = "/ws/solo/.niwa/workspace.toml"
    root = "/ws/solo"
`
	path := writeConfig(t, only)
	if _, err := RemoveRegistryEntriesFrom(path, byName("solo")); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	want := "[global]\n  clone_protocol = \"ssh\"\n\n[registry]\n"
	if string(got) != want {
		t.Errorf("got %q; want %q", got, want)
	}
}

// A comment block after a removed entry's last key is a note on the next
// table, or on nothing at the end of the file, and stays. A comment among the
// removed entry's keys goes with it.
func TestRemoveRegistryEntryKeepsTheNextTablesComment(t *testing.T) {
	const before = `[registry]
  [registry.gone]
    # about gone's root
    source = "/ws/gone/.niwa/workspace.toml"
    root = "/ws/gone"

  # the next one is the main workspace
  [registry.main]
    source = "/ws/main/.niwa/workspace.toml"
    root = "/ws/main"

  [registry.last]
    source = "/ws/last/.niwa/workspace.toml"
    root = "/ws/last"

# end of file note
`
	const want = `[registry]
  # the next one is the main workspace
  [registry.main]
    source = "/ws/main/.niwa/workspace.toml"
    root = "/ws/main"

# end of file note
`
	path := writeConfig(t, before)
	res, err := RemoveRegistryEntriesFrom(path, byName("gone", "last"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Reformatted {
		t.Error("fell back to a rewrite")
	}
	got, _ := os.ReadFile(path)
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRemoveRegistryEntryNoMatchLeavesFileAlone(t *testing.T) {
	path := writeConfig(t, hostConfig)
	before, _ := os.ReadFile(path)
	beforeInfo, _ := os.Stat(path)

	res, err := RemoveRegistryEntriesFrom(path, byName("nope"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 0 {
		t.Errorf("removed %v from a config with no such entry", res.Removed)
	}
	after, _ := os.ReadFile(path)
	afterInfo, _ := os.Stat(path)
	if string(after) != string(before) || !os.SameFile(beforeInfo, afterInfo) {
		t.Error("the config was rewritten although nothing matched")
	}
}

func TestRemoveRegistryEntryMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "niwa", "config.toml")
	res, err := RemoveRegistryEntriesFrom(path, byName("x"))
	if err != nil || len(res.Removed) != 0 {
		t.Fatalf("got %+v, %v; want nothing removed and no error", res, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a missing config was created")
	}
}

// An entry niwa can't find as a [registry.<name>] header -- an inline table
// or dotted keys under [registry] -- can't be cut out line by line. The
// remover refuses: it changes nothing, rather than writing the person's
// config again from its parsed keys and losing their comments and layout.
func TestRemoveRegistryEntryRefusesWhatItCantCut(t *testing.T) {
	cases := map[string]string{
		"inline table": `# kept by hand
[global]
  some_future_key = "keep me"

[registry]
  gone = { source = "/ws/gone/.niwa/workspace.toml", root = "/ws/gone" }
  kept = { source = "/ws/kept/.niwa/workspace.toml", root = "/ws/kept" }
`,
		"dotted keys": `# kept by hand
[global]
  some_future_key = "keep me"

[registry]
  gone.source = "/ws/gone/.niwa/workspace.toml"
  gone.root = "/ws/gone"

[registry.kept]
  source = "/ws/kept/.niwa/workspace.toml"
  root = "/ws/kept"
`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, content)
			beforeInfo, _ := os.Stat(path)
			res, err := RemoveRegistryEntriesFrom(path, byName("gone"))
			after, _ := os.ReadFile(path)
			afterInfo, _ := os.Stat(path)
			if string(after) != content || !os.SameFile(beforeInfo, afterInfo) {
				t.Errorf("the reformat fallback rewrote the config:\n%s", after)
			}
			if err == nil {
				t.Fatalf("no error; removed %v", res.Removed)
			}
			if len(res.Removed) != 0 {
				t.Errorf("reported %v removed although nothing changed", res.Removed)
			}
			for _, want := range []string{"gone", "couldn't be edited safely", "[registry.<name>]"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q doesn't mention %q", err, want)
				}
			}
		})
	}
}

// A line inside a multi-line string that looks like a registry header is
// text, not a table, and must survive.
func TestRemoveRegistryEntryIgnoresHeadersInStrings(t *testing.T) {
	const tricky = `[global]
  some_future_key = """
[registry.gone]
"""

[registry.gone]
  source = "/ws/gone/.niwa/workspace.toml"
  root = "/ws/gone"
`
	path := writeConfig(t, tricky)
	res, err := RemoveRegistryEntriesFrom(path, byName("gone"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Reformatted {
		t.Error("fell back to a rewrite")
	}
	got, _ := os.ReadFile(path)
	want := "[global]\n  some_future_key = \"\"\"\n[registry.gone]\n\"\"\"\n\n"
	if string(got) != want {
		t.Errorf("got %q; want %q", got, want)
	}
}

func TestTableHeaderPath(t *testing.T) {
	cases := []struct {
		line string
		want string
		ok   bool
	}{
		{"[registry.alpha]\n", "registry|alpha", true},
		{"  [ registry . \"a.b\" ]  # note\n", "registry|a.b", true},
		{"[registry.'lit']\n", "registry|lit", true},
		{"[[array]]\n", "[[", true},
		{"key = 1\n", "", false},
		{"[registry.\n", "", false},
	}
	for _, c := range cases {
		path, ok := tableHeaderPath([]byte(c.line))
		if ok != c.ok || strings.Join(path, "|") != c.want {
			t.Errorf("tableHeaderPath(%q) = %v, %v; want %q, %v", c.line, path, ok, c.want, c.ok)
		}
	}
}
