package functional

import (
	"os"
	"path/filepath"
	"testing"
)

// The step that removes a scenario's temporary folders refuses every path
// but a real directory inside the scenario's home.
func TestCheckRemovable(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	inside, outside := filepath.Join(home, "a", "b"), filepath.Join(root, "outside", "b")
	for _, dir := range []string{inside, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(home, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link, linkedParent := filepath.Join(home, "link"), filepath.Join(home, "parent")
	for name, target := range map[string]string{link: inside, linkedParent: filepath.Dir(outside)} {
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		home, dir string
		ok        bool
	}{
		"a folder inside":           {home, inside, true},
		"an empty path":             {home, "", false},
		"no home":                   {"", inside, false},
		"a relative path":           {home, "a/b", false},
		"the home itself":           {home, home, false},
		"above the home":            {home, root, false},
		"beside the home":           {home, outside, false},
		"a way out of the home":     {home, home + "/../outside/b", false},
		"a link to a folder inside": {home, link, false},
		"through a link outside":    {home, filepath.Join(linkedParent, "b"), false},
		"a file":                    {home, file, false},
		"nothing there":             {home, filepath.Join(home, "none"), false},
	} {
		if err := checkRemovable(tc.home, tc.dir); (err == nil) != tc.ok {
			t.Errorf("%s: %v, want removable %v", name, err, tc.ok)
		}
	}
}
