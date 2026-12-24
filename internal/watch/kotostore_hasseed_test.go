package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// HasSeed is true only for the config Create wrote: a store with no
// config.toml (staged before the seed) and one whose config.toml was changed,
// replaced with a link or hard-linked all fail it, and checking writes
// nothing.
func TestKotoStore_HasSeed(t *testing.T) {
	path := func(s KotoStore) string { return filepath.Join(s.Live, KotoStoreSeedName) }
	cases := map[string]struct {
		change func(t *testing.T, s KotoStore)
		want   bool
	}{
		"seeded": {func(*testing.T, KotoStore) {}, true},
		"missing": {func(t *testing.T, s KotoStore) {
			if err := os.Remove(path(s)); err != nil {
				t.Fatal(err)
			}
		}, false},
		"changed": {func(t *testing.T, s KotoStore) {
			if err := os.Chmod(path(s), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path(s), []byte("[decider]\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, false},
		"symlink": {func(t *testing.T, s KotoStore) {
			other := filepath.Join(t.TempDir(), "seed")
			if err := os.WriteFile(other, kotoStoreSeed, 0o400); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path(s)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, path(s)); err != nil {
				t.Fatal(err)
			}
		}, false},
		"hard-linked": {func(t *testing.T, s KotoStore) {
			if err := os.Link(path(s), filepath.Join(s.Live, "copy")); err != nil {
				t.Fatal(err)
			}
		}, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := testKotoStore(t)
			c.change(t, s)
			if got := s.HasSeed(); got != c.want {
				t.Fatalf("HasSeed() = %v; want %v", got, c.want)
			}
			if name == "missing" {
				if _, err := os.Lstat(path(s)); !os.IsNotExist(err) {
					t.Errorf("HasSeed wrote %s: %v", path(s), err)
				}
			}
		})
	}
}

// The reason names the store, the cause and the discard command.
func TestKotoStore_UnseededStoreReason(t *testing.T) {
	s := testKotoStore(t)
	got := s.UnseededStoreReason()
	for _, want := range []string{s.Live, "no config seed", "niwa watch discard " + filepath.Base(s.Dir()) + " "} {
		if !strings.Contains(got, want) {
			t.Errorf("reason %q doesn't name %q", got, want)
		}
	}
}
