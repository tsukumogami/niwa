//go:build unix

package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// configAt returns a config path in a fresh temporary directory and its
// directory, with nothing written yet.
func configAt(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "niwa", "config.toml")
}

// seedEntries writes a config holding one registry entry per name.
func seedEntries(t *testing.T, path string, names ...string) {
	t.Helper()
	cfg := &GlobalConfig{}
	for _, n := range names {
		cfg.SetRegistryEntry(n, RegistryEntry{Root: "/srv/" + n, Source: "/srv/" + n + "/.niwa/workspace.toml"})
	}
	if err := SaveGlobalConfigTo(path, cfg); err != nil {
		t.Fatal(err)
	}
}

// waitSignal returns a hook that closes the returned channel the first time
// it runs, and restores the wait hook when the test ends.
func waitSignal(t *testing.T) <-chan struct{} {
	t.Helper()
	waiting := make(chan struct{})
	var once sync.Once
	prev := globalConfigLockWaitHook
	globalConfigLockWaitHook = func(string) { once.Do(func() { close(waiting) }) }
	t.Cleanup(func() { globalConfigLockWaitHook = prev })
	return waiting
}

// within fails the test when ch doesn't close in time.
func within(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func entryNames(t *testing.T, path string) map[string]bool {
	t.Helper()
	cfg, err := LoadGlobalConfigFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for n := range cfg.Registry {
		names[n] = true
	}
	return names
}

// A second writer that arrives while the first holds the lock waits, then
// reads the file the first one wrote, so both changes survive.
func TestUpdateWaitsForTheLockAndKeepsBothChanges(t *testing.T) {
	path := configAt(t)
	seedEntries(t, path, "seed")
	waiting := waitSignal(t)

	inside := make(chan struct{})
	letGo := make(chan struct{})
	errs := make(chan error, 2)
	go func() {
		errs <- UpdateGlobalConfigAt(path, func(c *GlobalConfig) error {
			close(inside)
			<-letGo
			c.SetRegistryEntry("first", RegistryEntry{Root: "/srv/first", Source: "/srv/first/.niwa/workspace.toml"})
			return nil
		})
	}()
	within(t, inside, "the first writer to hold the lock")
	go func() {
		errs <- UpdateGlobalConfigAt(path, func(c *GlobalConfig) error {
			c.SetRegistryEntry("second", RegistryEntry{Root: "/srv/second", Source: "/srv/second/.niwa/workspace.toml"})
			return nil
		})
	}()
	within(t, waiting, "the second writer to wait on the lock")
	close(letGo)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("update: %v", err)
		}
	}
	names := entryNames(t, path)
	for _, n := range []string{"seed", "first", "second"} {
		if !names[n] {
			t.Errorf("entry %q was lost; have %v", n, names)
		}
	}
}

// The registry remover waits for the lock too, and cuts from the file as it
// is once it holds it, keeping an entry written while it waited.
func TestRemoveRegistryEntriesWaitsAndReadsUnderTheLock(t *testing.T) {
	path := configAt(t)
	seedEntries(t, path, "gone", "kept")
	waiting := waitSignal(t)

	release, err := LockGlobalConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		removal RegistryRemoval
		err     error
	}
	done := make(chan result, 1)
	go func() {
		r, err := RemoveRegistryEntriesFrom(path, func(name string, _ RegistryEntry) bool { return name == "gone" })
		done <- result{r, err}
	}()
	within(t, waiting, "the remover to wait on the lock")
	// The lock holder adds an entry while the remover waits.
	cfg, err := LoadGlobalConfigFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetRegistryEntry("added", RegistryEntry{Root: "/srv/added", Source: "/srv/added/.niwa/workspace.toml"})
	if err := SaveGlobalConfigTo(path, cfg); err != nil {
		t.Fatal(err)
	}
	release()

	r := <-done
	if r.err != nil {
		t.Fatalf("remove: %v", r.err)
	}
	if len(r.removal.Removed) != 1 || r.removal.Removed[0] != "gone" {
		t.Errorf("removed %v, want [gone]", r.removal.Removed)
	}
	names := entryNames(t, path)
	if names["gone"] || !names["kept"] || !names["added"] {
		t.Errorf("entries after the removal: %v, want kept and added", names)
	}
}

// A writer that can't take the lock within the bound fails with an error
// naming the config and the lock, never calls its change, and leaves the file
// as it was.
func TestLockTimeoutFailsTheWriteAndLeavesTheFile(t *testing.T) {
	path := configAt(t)
	seedEntries(t, path, "seed")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	prev := globalConfigLockTimeout
	globalConfigLockTimeout = 50 * time.Millisecond
	t.Cleanup(func() { globalConfigLockTimeout = prev })

	release, err := LockGlobalConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	called := false
	err = UpdateGlobalConfigAt(path, func(c *GlobalConfig) error {
		called = true
		return nil
	})
	if err == nil {
		t.Fatal("the update went ahead without the lock")
	}
	for _, want := range []string{GlobalConfigLockPath(path), path, "nothing was changed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q doesn't say %q", err, want)
		}
	}
	if called {
		t.Error("the change ran without the lock")
	}
	_, err = RemoveRegistryEntriesFrom(path, func(string, RegistryEntry) bool { return true })
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("remove without the lock: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("the config changed:\n%s\nwant:\n%s", after, before)
	}
}

// A change that returns ErrSkipGlobalConfigWrite leaves the file byte for
// byte, comments included, and the update reports no error.
func TestSkipWriteLeavesTheFileUntouched(t *testing.T) {
	path := configAt(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "# written by hand\n[registry.seed]\nroot = \"/srv/seed\"\nsource = \"/srv/seed/.niwa/workspace.toml\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpdateGlobalConfigAt(path, func(*GlobalConfig) error { return ErrSkipGlobalConfigWrite }); err != nil {
		t.Fatalf("update: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Errorf("the config changed:\n%s", data)
	}
}

// Any other error from the change comes back as it is, and nothing is
// written.
func TestChangeErrorWritesNothing(t *testing.T) {
	path := configAt(t)
	seedEntries(t, path, "seed")
	before, _ := os.ReadFile(path)
	boom := errors.New("boom")
	err := UpdateGlobalConfigAt(path, func(c *GlobalConfig) error {
		c.SetRegistryEntry("half", RegistryEntry{Root: "/srv/half"})
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("update returned %v, want boom", err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Errorf("the config changed:\n%s", after)
	}
}

// Removing from a config that doesn't exist creates nothing, not even the
// directory the lock would live in.
func TestRemoveFromAMissingConfigCreatesNothing(t *testing.T) {
	path := configAt(t)
	r, err := RemoveRegistryEntriesFrom(path, func(string, RegistryEntry) bool { return true })
	if err != nil || len(r.Removed) != 0 {
		t.Fatalf("remove: %v, %v", r, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the config directory was created: %v", err)
	}
}
