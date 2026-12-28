package modserve

import (
	"archive/zip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// module writes a module's files to a new directory.
func module(t *testing.T, modPath string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{"go.mod": "module " + modPath + "\n\ngo 1.26\n", "lib.go": "package lib\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// A release's zip holds regular files only, so what git tracks as a symbolic
// link, or no longer finds in the working tree, isn't served.
func TestOnlyRegularFilesAreServed(t *testing.T) {
	root := module(t, "example.com/lib")
	if err := os.Symlink("lib.go", filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}
	proxy := t.TempDir()
	modPath, err := serve(t.Context(), root, []string{"go.mod", "lib.go", "link.go", "deleted.go"}, proxy)
	if err != nil || modPath != "example.com/lib" {
		t.Fatalf("serve gave %q and %v", modPath, err)
	}
	z, err := zip.OpenReader(filepath.Join(proxy, "example.com", "lib", "@v", Version+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var got []string
	for _, f := range z.File {
		got = append(got, strings.TrimPrefix(f.Name, "example.com/lib@"+Version+"/"))
	}
	if want := []string{"go.mod", "lib.go"}; !slices.Equal(got, want) {
		t.Errorf("the zip holds %q, want %q", got, want)
	}
}

// A module proxy spells a capital letter another way, which this one doesn't
// do, so it refuses the path rather than serve a module nobody finds.
func TestAModulePathWithACapitalLetterIsRefused(t *testing.T) {
	proxy := t.TempDir()
	_, err := serve(t.Context(), module(t, "example.com/Lib"), []string{"go.mod", "lib.go"}, proxy)
	if err == nil || !strings.Contains(err.Error(), "example.com/Lib has a capital letter") {
		t.Errorf("serve returned %v", err)
	}
	if left, err := os.ReadDir(proxy); err != nil || len(left) != 0 {
		t.Errorf("the refused module left %v in the proxy (%v)", left, err)
	}
}
