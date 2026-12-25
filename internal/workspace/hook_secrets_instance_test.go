package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/envformat"
)

func TestGivesValue(t *testing.T) {
	for text, want := range map[string]bool{
		"A=1\nOPT_KEY=x\n":                     true,
		"export OPT_KEY='x'\n":                 true,
		"{\n  \"OPT_KEY\": \"x\"\n}\n":         true,
		`{"env":{"A":"1","OPT_KEY":"x"}}`:      true,
		"set = { OPT_KEY = \"x\" }\n":          true,
		`{"command":"cd x\nOPT_KEY=x run"}`:    true,
		"OPT_KEY=\rx\n":                        true,
		"OPT_KEY=\nOPT_KEY=x\n":                true,
		`{"OPT_KEY":"","env":{"OPT_KEY":"x"}}`: true,
		"":                                     false,
		"OPT_KEY=\n":                           false,
		"export OPT_KEY=''\n":                  false,
		`{"OPT_KEY": "", "A": "1"}`:            false,
		"# OPT_KEY=x\n":                        false,
		"MY_OPT_KEY=x\nOPT_KEY_2=x\n":          false,
		"unset OPT_KEY\n":                      false,
		"env -u OPT_KEY run\n":                 false,
		"[ \"$OPT_KEY\" = x ]\n":               false,
		"[ \"${OPT_KEY}\" = x ]\n":             false,
		`{"optional_secrets": ["OPT_KEY"]}`:    false,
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
