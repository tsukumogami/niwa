package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fileReaders are the reads of a config file by its path.
var fileReaders = map[string]func(path string) error{
	"workspace config": func(path string) error { _, err := Load(path); return err },
	"overlay":          func(path string) error { _, err := ParseOverlay(path); return err },
	"machine config":   func(path string) error { _, err := LoadGlobalConfigFrom(path); return err },
}

func writeTOML(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A file nested past the limit is an ordinary error that names the file. The
// nesting here is far below what the parser itself can take, so this test is
// safe to run without the limit.
func TestANestedFileIsAnErrorNamingIt(t *testing.T) {
	content := "[workspace]\nname = \"w\"\n\n[other]\na = " + strings.Repeat("[", 200) + strings.Repeat("]", 200) + "\n"
	for name, read := range fileReaders {
		t.Run(name, func(t *testing.T) {
			path := writeTOML(t, content)
			err := read(path)
			if err == nil {
				t.Fatal("a file nested too deeply gave no error")
			}
			if got := err.Error(); !strings.Contains(got, path+" is nested too deeply") {
				t.Fatalf("a file nested too deeply gave %q, which doesn't say so and name %s", got, path)
			}
		})
	}
}
