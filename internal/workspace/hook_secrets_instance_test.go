package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/envformat"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

func TestGivesValue(t *testing.T) {
	for text, want := range map[string]bool{
		"A=1\nOPT_KEY=x\n":                      true,
		"export OPT_KEY='x'\n":                  true,
		"{\n  \"OPT_KEY\": \"x\"\n}\n":          true,
		`{"env":{"A":"1","OPT_KEY":"x"}}`:       true,
		"set = { OPT_KEY = \"x\" }\n":           true,
		`{"command":"cd x\nOPT_KEY=x run"}`:     true,
		"OPT_KEY=\rx\n":                         true,
		"OPT_KEY=\nOPT_KEY=x\n":                 true,
		`{"OPT_KEY":"","env":{"OPT_KEY":"x"}}`:  true,
		"OPT_KEY=;abc\n":                        true,
		"OPT_KEY=,abc\n":                        true,
		"OPT_KEY=}abc\n":                        true,
		"OPT_KEY=]\n":                           true,
		"OPT_KEY='';abc\n":                      true,
		"OPT_KEY=\nabc\n":                       true,
		"OPT_KEY = \"\"\n":                      false,
		"set = { OPT_KEY = \"\", A = \"x\" }\n": false,
		"OPT_KEY=\n# note\nA=1\n":               false,
		"":                                      false,
		"OPT_KEY=\n":                            false,
		"export OPT_KEY=''\n":                   false,
		`{"OPT_KEY": "", "A": "1"}`:             false,
		"# OPT_KEY=x\n":                         false,
		"MY_OPT_KEY=x\nOPT_KEY_2=x\n":           false,
		"unset OPT_KEY\n":                       false,
		"env -u OPT_KEY run\n":                  false,
		"[ \"$OPT_KEY\" = x ]\n":                false,
		"[ \"${OPT_KEY}\" = x ]\n":              false,
		`{"optional_secrets": ["OPT_KEY"]}`:     false,
	} {
		if got := givesValue(text, "OPT_KEY"); got != want {
			t.Errorf("givesValue(%q) = %v, want %v", text, got, want)
		}
	}
	// The files niwa writes, with a key that has a value and one that has none.
	items := []envformat.Item{
		{Key: "GIVEN", Value: "x"},
		{Key: "OPT_KEY", Record: &envformat.Record{Level: "optional", Cause: "no-value", Description: "a key: some machines lack it"}},
	}
	for _, format := range []string{"dotenv", "json", "shell"} {
		data, err := envformat.MarshalItems(format, items)
		if err != nil {
			t.Fatal(err)
		}
		if given, opt := givesValue(string(data), "GIVEN"), givesValue(string(data), "OPT_KEY"); !given || opt {
			t.Errorf("%s: a value for GIVEN %v, for OPT_KEY %v", format, given, opt)
		}
	}
}

func TestGivenInFindsTheInstance(t *testing.T) {
	h := &HookSecrets{Absent: []string{"OPT_KEY"}}
	save := func(dir string, st *InstanceState) {
		t.Helper()
		file := filepath.Join(dir, "app", ".local.env")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("OPT_KEY=x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		st.ManagedFiles = []ManagedFile{{Path: file}}
		if err := SaveState(dir, st); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	inst := filepath.Join(root, "ws")
	save(inst, &InstanceState{InstanceName: "ws"})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	single := t.TempDir()
	save(single, &InstanceState{InstanceName: "one"})
	noState := filepath.Join(root, "bare")
	if err := os.Mkdir(noState, 0o755); err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]struct {
		root, path string
		found, err bool
	}{
		"the instance":             {root, inst, true, false},
		"a directory in it":        {root, filepath.Join(inst, "app"), true, false},
		"through a link":           {root, filepath.Join(link, "ws"), true, false},
		"the root is the instance": {single, single, true, false},
		"in such a root":           {single, filepath.Join(single, "app"), true, false},
		"gone":                     {root, filepath.Join(root, "gone"), false, false},
		"no state":                 {root, noState, false, true},
		"outside the workspace":    {root, single, false, true},
	} {
		given, err := h.GivenIn(c.root, c.path)
		if slices.Contains(given, "OPT_KEY") != (c.found || c.err) || (err != nil) != c.err {
			t.Errorf("%s: %v, %v", name, given, err)
		}
	}

	// A removal that began has been judged with the files in place.
	if err := os.Remove(filepath.Join(inst, "app", ".local.env")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.GivenIn(root, inst); err == nil {
		t.Error("a recorded file that is gone was passed over")
	}
	st, err := LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	st.Lifecycle = LifecycleRemoving
	if err := SaveState(inst, st); err != nil {
		t.Fatal(err)
	}
	if given, err := h.GivenIn(root, inst); err != nil || len(given) > 0 {
		t.Errorf("half-removed: %v, %v", given, err)
	}
}

// A session niwa watch staged is given its model credential in a file outside
// the instance, which counts as the instance's own files do. A name the file
// only denies isn't given.
func TestGivenInLooksInTheWatchSettings(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	inst := filepath.Join(root, "ws")
	if err := SaveState(inst, &InstanceState{InstanceName: "ws"}); err != nil {
		t.Fatal(err)
	}
	h := &HookSecrets{Absent: []string{"OPT_KEY"}}
	for text, want := range map[string]bool{
		`{"env":{"OPT_KEY":"x"}}`: true,
		`{"env":{"A":"1"},"sandbox":{"credentials":{"envVars":[{"mode":"deny","name":"OPT_KEY"}]}}}`: false,
	} {
		path := hostdir.WatchSettingsPath(home, root, "ws")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		given, err := h.GivenIn(root, filepath.Join(inst, "app"))
		if err != nil || slices.Contains(given, "OPT_KEY") != want {
			t.Errorf("%s: %v, %v, want given %v", text, given, err, want)
		}
	}
}

// A worktree's files count before niwa has recorded them.
func TestGivenInLooksInWorktrees(t *testing.T) {
	const with, without = "OPT_KEY=x\n", "A=1\n"
	for name, c := range map[string]struct {
		file, text string
		found, err bool
	}{
		"env file":                             {".niwa/worktrees/app-1/.local.env", with, true, false},
		"env file without it":                  {".niwa/worktrees/app-1/.local.env", without, false, false},
		"settings":                             {".niwa/worktrees/app-1/.claude/settings.local.json", `{"env":{"OPT_KEY":"x"}}`, true, false},
		"Codex's config":                       {".niwa/worktrees/app-1/.codex/config.toml", "[mcp_servers.x.env]\nOPT_KEY = \"x\"\n", true, false},
		"a clone's own name":                   {".niwa/worktrees/app-1/conf/app.env", with, true, false},
		"a name niwa doesn't write in a clone": {".niwa/worktrees/app-1/notes.txt", with, false, false},
		"not a regular file":                   {".niwa/worktrees/app-1/.local.env/x", with, false, true},
		"no worktrees to list":                 {".niwa/worktrees", with, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			inst := filepath.Join(root, "ws")
			write := func(rel, text string) string {
				t.Helper()
				path := filepath.Join(inst, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
				return path
			}
			recorded := write("tools/app/conf/app.env", without)
			write(c.file, c.text)
			if err := SaveState(inst, &InstanceState{InstanceName: "ws", ManagedFiles: []ManagedFile{{Path: recorded}}}); err != nil {
				t.Fatal(err)
			}
			given, err := (&HookSecrets{Absent: []string{"OPT_KEY"}}).GivenIn(root, inst)
			if slices.Contains(given, "OPT_KEY") != (c.found || c.err) || (err != nil) != c.err {
				t.Errorf("%v, %v", given, err)
			}
			if err != nil && strings.Contains(err.Error(), root) {
				t.Errorf("the error names a path: %v", err)
			}
		})
	}
}
