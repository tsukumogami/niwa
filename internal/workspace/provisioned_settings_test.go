package workspace

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Every command that makes an instance records, at the end of
// Applier.CreateWith, the instance-root .claude/settings.local.json the plugin
// pre-warm wrote, so the removal rule counts it as niwa's while it holds
// those bytes. These tests check that a later apply neither deletes that
// file nor keeps a record that no longer matches it.

const provisionedSettingsBytes = "{\n  \"enabledPlugins\": {\n    \"shirabe@shirabe\": true\n  }\n}\n"

// recordProvisioned writes body as the instance-root settings.local.json and
// records it in the instance's managed files with its hash, as provisioning
// does. It returns the file's path.
func recordProvisioned(t *testing.T, instanceRoot, body string) string {
	t.Helper()
	path := filepath.Join(instanceRoot, filepath.FromSlash(ProvisionedLocalSettingsRel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	state.ManagedFiles = append(state.ManagedFiles, ManagedFile{Path: path, ContentHash: HashBytes([]byte(body)), Generated: time.Now()})
	if err := SaveState(instanceRoot, state); err != nil {
		t.Fatal(err)
	}
	return path
}

// provisionedEntry returns the state's managed-file entry for path.
func provisionedEntry(t *testing.T, instanceRoot, path string) (ManagedFile, bool) {
	t.Helper()
	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range state.ManagedFiles {
		if filepath.Clean(mf.Path) == path {
			return mf, true
		}
	}
	return ManagedFile{}, false
}

func assertFileHolds(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s is gone after the apply: %v", path, err)
	}
	if string(got) != want {
		t.Errorf("%s holds %q, want %q", path, got, want)
	}
}

// An apply whose pre-warm leaves the same bytes keeps the file and its
// record, with the hash provisioning recorded.
func TestApplyProvisionedSettings_AnUnchangedFileKeepsItsRecord(t *testing.T) {
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, "")
	f.mustCreate(t, cfg)
	path := recordProvisioned(t, f.instanceRoot, provisionedSettingsBytes)
	f.applier.PrewarmDeclaredPlugins = func(_ context.Context, root string, _ *Reporter, _ bool) {
		// The pre-warm writes the same enablement again.
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(ProvisionedLocalSettingsRel)), []byte(provisionedSettingsBytes), 0o644); err != nil {
			t.Error(err)
		}
	}

	f.mustApply(t, cfg)

	assertFileHolds(t, path, provisionedSettingsBytes)
	mf, ok := provisionedEntry(t, f.instanceRoot, path)
	if !ok {
		t.Fatal("the apply dropped the provisioning record of an unchanged file")
	}
	if mf.ContentHash != HashBytes([]byte(provisionedSettingsBytes)) {
		t.Errorf("the record's hash is %s, want the one provisioning recorded", mf.ContentHash)
	}

	// And again: a second apply carries what the first carried.
	f.mustApply(t, cfg)
	assertFileHolds(t, path, provisionedSettingsBytes)
	if _, ok := provisionedEntry(t, f.instanceRoot, path); !ok {
		t.Error("a second apply dropped the provisioning record")
	}
}

// A file changed since provisioning stays on disk, as it is, and loses its
// record: the apply never claims someone else's bytes as niwa's.
func TestApplyProvisionedSettings_AChangedFileStaysAndLosesItsRecord(t *testing.T) {
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, "")
	f.mustCreate(t, cfg)
	path := recordProvisioned(t, f.instanceRoot, provisionedSettingsBytes)
	const edited = "{\n  \"permissions\": {\n    \"allow\": [\"Bash(make:*)\"]\n  }\n}\n"
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) {}

	f.mustApply(t, cfg)

	assertFileHolds(t, path, edited)
	if mf, ok := provisionedEntry(t, f.instanceRoot, path); ok {
		t.Errorf("the apply kept a record (%s) for a file that no longer holds the recorded bytes", mf.ContentHash)
	}
}

// A file that gains a plugin the workspace doesn't declare while the pre-warm
// runs stays as it is and loses its record: niwa didn't write that.
func TestApplyProvisionedSettings_AnUndeclaredPluginDropsTheRecord(t *testing.T) {
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, "")
	f.mustCreate(t, cfg)
	path := recordProvisioned(t, f.instanceRoot, provisionedSettingsBytes)
	const rewritten = "{\n  \"enabledPlugins\": {\n    \"shirabe@shirabe\": true,\n    \"koto@koto\": true\n  }\n}\n"
	f.applier.PrewarmDeclaredPlugins = func(_ context.Context, root string, _ *Reporter, _ bool) {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(ProvisionedLocalSettingsRel)), []byte(rewritten), 0o644); err != nil {
			t.Error(err)
		}
	}

	f.mustApply(t, cfg)

	assertFileHolds(t, path, rewritten)
	if _, ok := provisionedEntry(t, f.instanceRoot, path); ok {
		t.Error("the apply kept a record for a file holding a plugin the workspace does not declare")
	}
}

// A link put where the file was is no regular file: it isn't followed,
// carried or deleted.
func TestApplyProvisionedSettings_ALinkLosesTheRecordAndStays(t *testing.T) {
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, "")
	f.mustCreate(t, cfg)
	path := recordProvisioned(t, f.instanceRoot, provisionedSettingsBytes)
	elsewhere := filepath.Join(t.TempDir(), "settings.local.json")
	if err := os.WriteFile(elsewhere, []byte(provisionedSettingsBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, path); err != nil {
		t.Fatal(err)
	}
	f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) {}

	f.mustApply(t, cfg)

	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link at %s was removed or replaced (lstat err %v)", path, err)
	}
	if _, ok := provisionedEntry(t, f.instanceRoot, path); ok {
		t.Error("the apply carried a record for a link")
	}
}

// A link swapped in for the file while the unchanged-file check runs is
// never judged niwa's. The path is swapped, by atomic renames, between a
// regular file holding other bytes and a link to a file holding the
// recorded ones, so at any moment it is one or the other and neither may
// pass: the regular file's bytes don't match, and the link is a link. A
// check that looks at the path and then hashes it again by name can see the
// regular file first and hash the link's target second.
func TestProvisionedSettingsUnchanged_ALinkSwappedInIsNeverJudgedNiwas(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.local.json")
	target := filepath.Join(t.TempDir(), "settings.local.json")
	if err := os.WriteFile(target, []byte(provisionedSettingsBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	want := HashBytes([]byte(provisionedSettingsBytes))
	other := []byte("{}\n")
	if err := os.WriteFile(path, other, 0o644); err != nil {
		t.Fatal(err)
	}

	var stop atomic.Bool
	var swaps atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		regular := filepath.Join(dir, "regular.tmp")
		link := filepath.Join(dir, "link.tmp")
		for !stop.Load() {
			if err := os.WriteFile(regular, other, 0o644); err != nil {
				t.Error(err)
				return
			}
			if err := os.Rename(regular, path); err != nil {
				t.Error(err)
				return
			}
			if err := os.Symlink(target, link); err != nil {
				t.Error(err)
				return
			}
			if err := os.Rename(link, path); err != nil {
				t.Error(err)
				return
			}
			swaps.Add(1)
		}
	}()

	deadline := time.Now().Add(2 * time.Second)
	checks := 0
	for time.Now().Before(deadline) {
		checks++
		if _, ok := provisionedFileUnchanged(path, want); ok {
			stop.Store(true)
			wg.Wait()
			t.Fatalf("a link swapped in for the pre-warmed file was judged niwa's (check %d, %d swaps)", checks, swaps.Load())
		}
	}
	stop.Store(true)
	wg.Wait()
	if swaps.Load() == 0 {
		t.Fatalf("the path was never swapped in %d checks", checks)
	}
}
