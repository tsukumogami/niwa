package watch

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Seeding writes nothing the session may write: every denied name is still in
// the sandbox's denyWrite, live/ is still the one write path, and the file
// guard still refuses a Write to each denied name, the seeded config first.
func TestKotoStore_SeedKeepsEveryDeniedNameWriteDenied(t *testing.T) {
	s := testKotoStore(t)
	st := s.filesystemStanza(t.TempDir())
	if got := st["allowWrite"].([]any); len(got) != 1 || got[0] != s.Live {
		t.Errorf("allowWrite = %v; want only %s", got, s.Live)
	}
	deny := map[string]bool{}
	for _, p := range st["denyWrite"].([]any) {
		deny[p.(string)] = true
	}
	for _, n := range KotoStoreDeniedNames {
		if p := filepath.Join(s.Live, strings.TrimSuffix(n, "/")); !deny[p] {
			t.Errorf("%s isn't in denyWrite", p)
		}
	}
	inst := t.TempDir()
	for _, ask := range []bool{false, true} {
		for _, n := range KotoStoreDeniedNames {
			p := filepath.Join(s.Live, strings.ReplaceAll(strings.TrimSuffix(n, "/"), "*", "1"))
			if strings.HasSuffix(n, "/") {
				p = filepath.Join(p, "x")
			}
			in := fmt.Sprintf(`{"tool_name":"Write","tool_input":{"file_path":%q}}`, p)
			if got := GuardFSDecisionStore(strings.NewReader(in), &strings.Builder{}, &strings.Builder{}, inst, s.Live, ask); got != 2 {
				t.Errorf("ask=%v: a Write to %s = %d; want 2 (denied)", ask, p, got)
			}
		}
	}
	if c := classifyStoreWrite(filepath.Join(s.Live, KotoStoreSeedName), s.Live); c != writeStoreDenied {
		t.Errorf("a write to the seeded config classifies as %v; want writeStoreDenied", c)
	}
}

// Create seeds once and accepts its own seed on a second call, and refuses a
// config.toml it didn't write.
func TestKotoStore_CreateSeedsOnlyItsOwnConfig(t *testing.T) {
	s := testKotoStore(t)
	if err := s.Create(); err != nil {
		t.Fatalf("a second Create over the seed: %v", err)
	}
	path := filepath.Join(s.Live, KotoStoreSeedName)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[decider]\nmode = \"auto\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(); err == nil {
		t.Error("Create accepted a config.toml that isn't the seed")
	}
}

// decide accepts the seed as it was written and leaves it out of its copy, and
// still refuses a config.toml the session changed, replaced with a link, or
// linked elsewhere.
func TestKotoStore_DecideAcceptsOnlyTheSeed(t *testing.T) {
	opts := CopyOptions{FileMode: 0o600, DirMode: 0o700, DeniedNames: IsDeniedStoreName, LeaveOut: IsKotoStoreSeedAt}
	t.Run("seed", func(t *testing.T) {
		s := testKotoStore(t)
		if err := CheckStoreTree(s.Live); err != nil {
			t.Fatalf("CheckStoreTree refused the seeded store: %v", err)
		}
		dst := filepath.Join(t.TempDir(), "decided")
		if _, err := CopyTree(s.Dir(), "live", dst, opts); err != nil {
			t.Fatalf("copying the seeded store: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dst, KotoStoreSeedName)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the copy holds %s (%v); want it left out", KotoStoreSeedName, err)
		}
		if err := CheckStoreTree(dst); err != nil {
			t.Errorf("CheckStoreTree refused the copy: %v", err)
		}
	})
	tamper := map[string]func(t *testing.T, path string){
		"changed": func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(append([]byte{}, kotoStoreSeed...), "[decider]\nmode = \"auto\"\n"...), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"symlink": func(t *testing.T, path string) {
			other := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(other, kotoStoreSeed, 0o400); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, path); err != nil {
				t.Fatal(err)
			}
		},
		"hard link": func(t *testing.T, path string) {
			if err := os.Link(path, filepath.Join(filepath.Dir(path), "sessions-link")); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, f := range tamper {
		t.Run(name, func(t *testing.T) {
			s := testKotoStore(t)
			f(t, filepath.Join(s.Live, KotoStoreSeedName))
			if err := CheckStoreTree(s.Live); !errors.Is(err, ErrTampered) {
				t.Errorf("CheckStoreTree = %v; want ErrTampered", err)
			}
			dst := filepath.Join(t.TempDir(), "decided")
			if _, err := CopyTree(s.Dir(), "live", dst, opts); !errors.Is(err, ErrTampered) {
				t.Errorf("CopyTree = %v; want ErrTampered", err)
			}
		})
	}
	t.Run("other case", func(t *testing.T) {
		s := testKotoStore(t)
		// Remove the seed first: on a case-insensitive filesystem (macOS)
		// Config.toml would otherwise open the read-only seed itself.
		if err := os.Remove(filepath.Join(s.Live, KotoStoreSeedName)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.Live, "Config.toml"), kotoStoreSeed, 0o400); err != nil {
			t.Fatal(err)
		}
		if err := CheckStoreTree(s.Live); !errors.Is(err, ErrTampered) {
			t.Errorf("CheckStoreTree = %v; want ErrTampered for Config.toml", err)
		}
	})
}
