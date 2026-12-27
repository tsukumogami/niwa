package removal

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// builtTree is a fixture's directory as it was right after it was built, held
// in memory. No test can reach it: each gets files of its own written from it.
type builtTree struct {
	base    string
	entries []treeEntry
}

type treeEntry struct {
	path string // relative to the base
	mode fs.FileMode
	body []byte
}

var (
	builtMu sync.Mutex
	built   = map[string]*builtTree{}
)

// buildOnce puts the tree that build makes into the empty directory base. The
// first call for a name, in each git environment, runs build there and
// remembers the outcome; later ones write it out again, with base in place of
// the first one's path. A copy keeps the dates of the first one's commits and
// logs, so it can be older than its test by as long as the run has taken. It
// reports whether base holds such a copy. build must make all of the tree below
// base, and nothing else.
func buildOnce(t *testing.T, name, base string, build func()) (copied bool) {
	t.Helper()
	key := name + "\n" + gitEnvironment()
	tree := func() *builtTree {
		builtMu.Lock()
		defer builtMu.Unlock()
		if tree := built[key]; tree != nil {
			return tree
		}
		build()
		built[key] = captureTree(t, base)
		return nil
	}()
	if tree == nil {
		return false
	}
	tree.write(t, base)
	return true
}

// gitEnvironment is what of the environment can change the repositories git
// makes. A test that dates its commits, say, gets no other test's.
func gitEnvironment() string {
	var vars []string
	for _, v := range os.Environ() {
		name, _, _ := strings.Cut(v, "=")
		if strings.HasPrefix(name, "GIT_") || name == "PATH" || name == "HOME" || name == "XDG_CONFIG_HOME" {
			vars = append(vars, v)
		}
	}
	slices.Sort(vars)
	return strings.Join(vars, "\n")
}

func captureTree(t *testing.T, base string) *builtTree {
	t.Helper()
	tree := &builtTree{base: base}
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == base {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		e := treeEntry{mode: info.Mode()}
		if e.path, err = filepath.Rel(base, path); err != nil {
			return err
		}
		switch {
		case d.IsDir():
		case info.Mode().IsRegular():
			if e.body, err = os.ReadFile(path); err != nil {
				return err
			}
		default:
			t.Fatalf("%s is neither a file nor a directory; the copy would lose it", path)
		}
		tree.entries = append(tree.entries, e)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// write makes the tree below base. Git writes a repository's own path into its
// config and logs, so there base takes the place of the path it was built at.
func (tree *builtTree) write(t *testing.T, base string) {
	t.Helper()
	for _, e := range tree.entries {
		path := filepath.Join(base, e.path)
		if e.mode.IsDir() {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(path, bytes.ReplaceAll(e.body, []byte(tree.base), []byte(base)), 0o600); err != nil {
			t.Fatal(err)
		}
		// Set apart from the creation, which the umask cuts down.
		if err := os.Chmod(path, e.mode.Perm()); err != nil {
			t.Fatal(err)
		}
	}
}

// Fixtures start alike and share nothing: what one test does to its files
// reaches neither a fixture that is there already nor one made later.
func TestFixtureCopiesShareNothing(t *testing.T) {
	for name, fresh := range map[string]func(t *testing.T) string{
		"plain": func(t *testing.T) string { return filepath.Dir(newFixture(t).home) },
		"held":  func(t *testing.T) string { return filepath.Dir(newHeldFixture(t).home) },
	} {
		t.Run(name, func(t *testing.T) {
			// The clone's index holds its files' inodes, which no two share.
			contents := func(base string) map[string]string {
				got := map[string]string{}
				for _, e := range captureTree(t, base).entries {
					if filepath.Base(e.path) != "index" {
						got[e.path] = e.mode.String() + " " + strings.ReplaceAll(string(e.body), base, "<base>")
					}
				}
				return got
			}
			same := func(what string, got, want map[string]string) {
				t.Helper()
				for path := range want {
					if got[path] != want[path] {
						t.Errorf("%s: %s is %q; want %q", what, path, got[path], want[path])
					}
				}
				if len(got) != len(want) {
					t.Errorf("%s has %d entries; want %d", what, len(got), len(want))
				}
			}
			first, second := fresh(t), fresh(t)
			want := contents(second)
			if len(want) == 0 {
				t.Fatal("the fixture is empty; this shows nothing")
			}
			same("the first", contents(first), want)
			// Written over in place, so a file two fixtures shared would show it.
			for _, e := range captureTree(t, first).entries {
				path := filepath.Join(first, e.path)
				if !e.mode.IsRegular() {
					continue
				}
				if err := os.Chmod(path, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("planted\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			same("the one already there", contents(second), want)
			// Two, as making the first could be what spoils the source.
			same("one made after", contents(fresh(t)), want)
			same("the next one", contents(fresh(t)), want)
		})
	}
}
