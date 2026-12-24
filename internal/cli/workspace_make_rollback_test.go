package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
)

// claimedMake claims root as a make run does and writes what the run's steps
// would: the configuration in .niwa, a root file the materializer reports,
// the instance directory and the snapshot lock, each recorded the way
// makeWorkspace records it.
func claimedMake(t *testing.T, root string) *makeRollback {
	t.Helper()
	rb, err := claimMakeFolder(root)
	if err != nil {
		t.Fatalf("claimMakeFolder: %v", err)
	}
	probeWriteFile(t, filepath.Join(root, ".niwa", "workspace.toml"), "[workspace]\n")
	settings := filepath.Join(root, ".claude", "settings.json")
	probeWriteFile(t, settings, "{}")
	rb.addFiles(settings)
	instance := filepath.Join(root, "acme")
	if made, err := rb.makeTree(instance); err != nil || !made {
		t.Fatalf("makeTree(%s) = %t, %v", instance, made, err)
	}
	probeWriteFile(t, filepath.Join(instance, "repos", "api", "README"), "x")
	lock := filepath.Join(root, ".niwa.lock")
	if err := rb.makeFile(lock); err != nil {
		t.Fatalf("makeFile(%s): %v", lock, err)
	}
	return rb
}

// Of runs claiming one empty folder at once, exactly one gets the claim, and
// each other ends in folder-not-empty with what the winner made untouched.
func TestMakeClaimLetsOneRunIn(t *testing.T) {
	for _, made := range []bool{false, true} {
		root := filepath.Join(canonicalTempDir(t), "ws")
		if made {
			if err := os.Mkdir(root, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		const runs = 8
		errs := make(chan error, runs)
		start := make(chan struct{})
		for i := 0; i < runs; i++ {
			go func() {
				<-start
				_, err := claimMakeFolder(root)
				errs <- err
			}()
		}
		close(start)
		won := 0
		for i := 0; i < runs; i++ {
			err := <-errs
			if err == nil {
				won++
				continue
			}
			if reason, _ := refusalReasonAndDetail(err); reason != clidoc.ReasonFolderNotEmpty {
				t.Errorf("a losing claim gave %q (%v), want folder-not-empty", reason, err)
			}
		}
		if won != 1 {
			t.Errorf("folder existed %t: %d claims won, want 1", made, won)
		}
		if got := strings.Join(entriesOf(t, root), ","); got != ".niwa" {
			t.Errorf("folder existed %t: the folder holds %s, want .niwa", made, got)
		}
	}
}

// A folder the run made is gone after the rollback.
func TestMakeRollbackRemovesAFolderItMade(t *testing.T) {
	root := filepath.Join(canonicalTempDir(t), "ws")
	rb := claimedMake(t, root)
	var warn bytes.Buffer
	rb.run(&warn)
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there, holding %v", root, entriesOf(t, root))
	}
	if warn.Len() != 0 {
		t.Errorf("warnings: %s", warn.String())
	}
}

// A folder that was there and empty before the run is there and empty after.
func TestMakeRollbackEmptiesAFolderThatWasThere(t *testing.T) {
	root := canonicalTempDir(t)
	rb := claimedMake(t, root)
	rb.run(&bytes.Buffer{})
	fi, err := os.Lstat(root)
	if err != nil || !fi.IsDir() {
		t.Fatalf("%s is gone: %v", root, err)
	}
	if got := entriesOf(t, root); len(got) != 0 {
		t.Errorf("%s holds %v after the rollback", root, got)
	}
}

// What someone else put in the folder during the run stays, and so does the
// folder holding it.
func TestMakeRollbackKeepsWhatItDidntRecord(t *testing.T) {
	root := filepath.Join(canonicalTempDir(t), "ws")
	rb := claimedMake(t, root)
	probeWriteFile(t, filepath.Join(root, "notes.txt"), "mine")
	probeWriteFile(t, filepath.Join(root, ".claude", "mine.json"), "{}")

	rb.run(&bytes.Buffer{})
	got := strings.Join(entriesOf(t, root), ",")
	if got != ".claude,notes.txt" {
		t.Errorf("%s holds %s, want .claude,notes.txt", root, got)
	}
	if got := strings.Join(entriesOf(t, filepath.Join(root, ".claude")), ","); got != "mine.json" {
		t.Errorf(".claude holds %s, want mine.json", got)
	}
}

// When the folder is replaced by a symlink during the run, the rollback
// removes nothing through the link, and the directory the link points at
// keeps everything in it.
func TestMakeRollbackRemovesNothingThroughASwappedFolder(t *testing.T) {
	parent := canonicalTempDir(t)
	root := filepath.Join(parent, "ws")
	rb := claimedMake(t, root)
	moved := filepath.Join(parent, "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, root); err != nil {
		t.Fatal(err)
	}
	before := strings.Join(entriesOf(t, moved), ",")

	var warn bytes.Buffer
	rb.run(&warn)
	if fi, err := os.Lstat(root); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link at %s is gone or changed: %v", root, err)
	}
	if after := strings.Join(entriesOf(t, moved), ","); after != before {
		t.Errorf("the link's target holds %s, want %s", after, before)
	}
	for _, p := range []string{".niwa/workspace.toml", ".claude/settings.json", "acme/repos/api/README", ".niwa.lock"} {
		if _, err := os.Lstat(filepath.Join(moved, filepath.FromSlash(p))); err != nil {
			t.Errorf("%s went through the link: %v", p, err)
		}
	}
	if !strings.Contains(warn.String(), "nothing in it was removed") {
		t.Errorf("no warning that the folder changed: %q", warn.String())
	}
}

// A directory inside the folder replaced by a symlink keeps the rollback from
// removing a recorded file through it.
func TestMakeRollbackRemovesNothingThroughASwappedDirectory(t *testing.T) {
	root := filepath.Join(canonicalTempDir(t), "ws")
	rb := claimedMake(t, root)
	elsewhere := canonicalTempDir(t)
	probeWriteFile(t, filepath.Join(elsewhere, "settings.json"), "theirs")
	if err := os.RemoveAll(filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}

	rb.run(&bytes.Buffer{})
	if data, err := os.ReadFile(filepath.Join(elsewhere, "settings.json")); err != nil || string(data) != "theirs" {
		t.Errorf("the file behind the link changed: %q, %v", data, err)
	}
}

// The registry gets back the exact bytes it held, comments included, when
// nothing else wrote it after the run.
func TestRegistryUndoRestoresTheBytes(t *testing.T) {
	body := "# kept by hand\n" + probeEntry("other", "/srv/other")
	probeRegistry(t, body)
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml")
	cfg, err := enginebase.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	rb := &makeRollback{}
	if err := registerMadeWorkspace(rb, cfg, "acme", config.RegistryEntry{Root: "/srv/acme", Source: "/srv/acme/.niwa/workspace.toml"}); err != nil {
		t.Fatalf("registerMadeWorkspace: %v", err)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "acme") {
		t.Fatalf("the entry wasn't written:\n%s", data)
	}
	if err := rb.registry.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Errorf("the registry holds:\n%s\nwant:\n%s", data, body)
	}
}

// A registry the run created is removed again.
func TestRegistryUndoRemovesAFileItCreated(t *testing.T) {
	probeRegistry(t, "")
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml")
	cfg, err := enginebase.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	rb := &makeRollback{}
	if err := registerMadeWorkspace(rb, cfg, "acme", config.RegistryEntry{Root: "/srv/acme", Source: "/srv/acme/.niwa/workspace.toml"}); err != nil {
		t.Fatalf("registerMadeWorkspace: %v", err)
	}
	if err := rb.registry.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the registry is still there: %v", err)
	}
}

// When something else wrote the registry after the run, only the run's entry
// comes out, and only while it still names the root the run wrote.
func TestRegistryUndoTakesOutOnlyItsOwnEntry(t *testing.T) {
	for _, c := range []struct {
		label    string
		root     string
		wantGone bool
	}{
		{"same root", "/srv/acme", true},
		{"root changed since", "/srv/elsewhere", false},
	} {
		t.Run(c.label, func(t *testing.T) {
			probeRegistry(t, probeEntry("other", "/srv/other"))
			cfg, err := enginebase.LoadRegistry()
			if err != nil {
				t.Fatal(err)
			}
			rb := &makeRollback{}
			entry := config.RegistryEntry{Root: "/srv/acme", Source: "/srv/acme/.niwa/workspace.toml"}
			if err := registerMadeWorkspace(rb, cfg, "acme", entry); err != nil {
				t.Fatalf("registerMadeWorkspace: %v", err)
			}

			// Someone else registers a workspace, and may move acme.
			cfg, err = enginebase.LoadRegistry()
			if err != nil {
				t.Fatal(err)
			}
			cfg.SetRegistryEntry("third", config.RegistryEntry{Root: "/srv/third", Source: "/srv/third/.niwa/workspace.toml"})
			cfg.SetRegistryEntry("acme", config.RegistryEntry{Root: c.root, Source: entry.Source})
			seedGlobalConfig(t, cfg)

			if err := rb.registry.undo(); err != nil {
				t.Fatalf("undo: %v", err)
			}
			after, err := enginebase.LoadRegistry()
			if err != nil {
				t.Fatal(err)
			}
			if gone := after.LookupWorkspace("acme") == nil; gone != c.wantGone {
				t.Errorf("acme gone = %t, want %t", gone, c.wantGone)
			}
			for _, n := range []string{"other", "third"} {
				if after.LookupWorkspace(n) == nil {
					t.Errorf("%s was taken out too", n)
				}
			}
		})
	}
}
