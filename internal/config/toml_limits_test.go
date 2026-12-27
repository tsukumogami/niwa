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

// pastLimits is content past each limit, with a value no error may quote, and
// the words the error has for it.
var pastLimits = map[string]struct{ content, words string }{
	"too deep":  {"secret = \"hunter2\"\na = " + strings.Repeat("[", 64) + strings.Repeat("]", 64) + "\n", " is nested too deeply: niwa reads TOML of at most 64 levels"},
	"too large": {"secret = \"hunter2\"\n#" + strings.Repeat("x", 16<<20) + "\n", " is too large: niwa reads TOML of at most 16 MiB"},
}

// Each read names what it read and says the same words, whether it is given a
// path or the content.
func TestEachReadRefusesContentPastALimit(t *testing.T) {
	contentReaders := map[string]func(data []byte) error{
		"the workspace config": func(data []byte) error { _, err := Parse(data); return err },
		"the personal config":  func(data []byte) error { _, err := ParseGlobalConfigOverride(data); return err },
		"the machine config":   func(data []byte) error { _, err := ParseGlobalConfig(data); return err },
		"some/niwa.toml":       func(data []byte) error { _, err := ParseGlobalConfigOverrideFrom("some/niwa.toml", data); return err },
		"some/workspace.toml":  func(data []byte) error { _, err := ParseFrom("some/workspace.toml", data); return err },
	}
	check := func(t *testing.T, err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want an error saying %q", err, want)
		}
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error quotes the content: %v", err)
		}
	}
	for limit, tc := range pastLimits {
		for name, read := range fileReaders {
			t.Run(limit+"/"+name, func(t *testing.T) {
				path := writeTOML(t, tc.content)
				check(t, read(path), path+tc.words)
			})
		}
		for source, read := range contentReaders {
			t.Run(limit+"/"+source, func(t *testing.T) {
				check(t, read([]byte(tc.content)), source+tc.words)
			})
		}
	}
}

// niwa rewrites the machine config. One it refuses to read stays as it is.
func TestAMachineConfigPastALimitIsNotRewritten(t *testing.T) {
	writers := map[string]func(path string) error{
		"update": func(path string) error {
			return UpdateGlobalConfigAt(path, func(cfg *GlobalConfig) error {
				cfg.SetRegistryEntry("w", RegistryEntry{Root: "/w"})
				return nil
			})
		},
		"remove": func(path string) error {
			_, err := RemoveRegistryEntriesFrom(path, func(string, RegistryEntry) bool { return true })
			return err
		},
	}
	for limit, tc := range pastLimits {
		for name, write := range writers {
			t.Run(limit+"/"+name, func(t *testing.T) {
				path := writeTOML(t, tc.content)
				if err := write(path); err == nil || !strings.Contains(err.Error(), path+tc.words) {
					t.Errorf("got %v, want an error saying %q", err, path+tc.words)
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != tc.content {
					t.Errorf("the config changed: %d bytes, was %d (%v)", len(got), len(tc.content), err)
				}
			})
		}
	}
}
