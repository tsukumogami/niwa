package removal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFilteredPATHMatchesNewProcessEnv: FilteredPATH and NewProcessEnv's PATH
// field are the same value for the same input, so the configured commands and
// the removal pass search the same directories.
func TestFilteredPATHMatchesNewProcessEnv(t *testing.T) {
	sep := string(os.PathListSeparator)
	root := t.TempDir()
	inside := filepath.Join(root, "bin")
	outside := t.TempDir()
	outside2 := t.TempDir()
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	// A link to the root, so the root as given isn't its canonical form.
	linkDir := t.TempDir()
	rootLink := filepath.Join(linkDir, "root-link")
	if err := os.Symlink(root, rootLink); err != nil {
		t.Fatal(err)
	}
	// An outside entry that resolves into the root through a link.
	intoRoot := filepath.Join(linkDir, "into-root")
	if err := os.Symlink(inside, intoRoot); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		path string
		root string
		want string
	}{
		{"empty", "", root, ""},
		{"only empty entries", sep + sep, root, ""},
		{"relative entries", "bin" + sep + "." + sep + "./x", root, ""},
		{"inside the root", inside, root, ""},
		{"inside through a link", intoRoot, root, ""},
		{"missing directory", filepath.Join(outside, "missing"), root, ""},
		{"outside kept in order", outside + sep + outside2, root, canonical(outside) + sep + canonical(outside2)},
		{"duplicates once", outside + sep + outside + sep + outside2, root, canonical(outside) + sep + canonical(outside2)},
		{"mixed", "rel" + sep + inside + sep + sep + outside, root, canonical(outside)},
		{"root given through a link", inside + sep + outside, rootLink, canonical(outside)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FilteredPATH(tc.path, tc.root)
			if got != tc.want {
				t.Errorf("FilteredPATH(%q) = %q, want %q", tc.path, got, tc.want)
			}
			if env := NewProcessEnv(tc.path, tc.root); env.PATH != got {
				t.Errorf("NewProcessEnv(%q).PATH = %q, FilteredPATH = %q; want the same", tc.path, env.PATH, got)
			}
			for _, entry := range filepath.SplitList(got) {
				if strings.HasPrefix(entry, canonical(root)) {
					t.Errorf("entry %q inside the root survived", entry)
				}
			}
		})
	}
}
