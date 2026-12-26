package launchreg

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// marksIn is the names in the marks directory of root.
func marksIn(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(startsDir(root))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func newStart(t *testing.T) string {
	t.Helper()
	id, err := NewStartID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMarkStart(t *testing.T) {
	root := fixture(t)
	if _, err := Register(heldA(root)); err != nil {
		t.Fatal(err)
	}
	first, second := newStart(t), newStart(t)
	if first == second || !ValidStartID(first) {
		t.Fatalf("the ids of two starts are %q and %q", first, second)
	}
	missing := func(start string) []Place {
		t.Helper()
		m, err := MissingMarks(root, sessionA, start)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if got := missing(first); !slices.Equal(got, places) {
		t.Errorf("before any hook ran, %q are missing", got)
	}
	if err := MarkStart(root, sessionA, first, PlaceLaunch); err != nil {
		t.Fatal(err)
	}
	if got := missing(first); !slices.Equal(got, []Place{PlaceFolder}) {
		t.Errorf("after the launch's hook ran, %q are missing", got)
	}
	// A hook runs again on a clear or a compact.
	for range 2 {
		if err := MarkStart(root, sessionA, first, PlaceFolder); err != nil {
			t.Fatal(err)
		}
	}
	if got := missing(first); got != nil {
		t.Errorf("after both ran, %q are missing", got)
	}
	if got := missing(second); !slices.Equal(got, places) {
		t.Errorf("an earlier start's marks count: only %q are missing", got)
	}
	want := []string{sessionA + "." + first + ".folder", sessionA + "." + first + ".launch"}
	if got := marksIn(t, root); !slices.Equal(got, want) {
		t.Errorf("the marks are %q, want %q", got, want)
	}
	info, err := os.Stat(filepath.Join(startsDir(root), want[0]))
	if err != nil || info.Size() != 0 || info.Mode().Perm() != 0o600 {
		t.Errorf("a mark is %v, %v", info, err)
	}
}

// Marks count only while a program holds the session: not before its
// registration is finished, and not after its hold ended.
func TestMissingMarksNeedsAHold(t *testing.T) {
	root := fixture(t)
	h, err := Register(heldA(root))
	if err != nil {
		t.Fatal(err)
	}
	id := newStart(t)
	for _, p := range places {
		if err := MarkStart(root, sessionA, id, p); err != nil {
			t.Fatal(err)
		}
	}
	if m, err := MissingMarks(root, h.SessionID, id); err != nil || m != nil {
		t.Fatalf("with a hold %q are missing, %v", m, err)
	}
	whole, err := ReadHolder(root, sessionA)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for name, change := range map[string]func(r *HolderRecord){
		"an ended hold":              func(r *HolderRecord) { r.ReleasedAt = &now },
		"an unfinished registration": func(r *HolderRecord) { r.RegisteredAt = nil },
	} {
		r := whole
		change(&r)
		if err := replaceHolder(root, r); err != nil {
			t.Fatal(err)
		}
		if m, err := MissingMarks(root, sessionA, id); err == nil {
			t.Errorf("%s: the marks are read, with %q missing", name, m)
		}
	}
	if err := os.Remove(HolderPath(root, sessionA)); err != nil {
		t.Fatal(err)
	}
	if m, err := MissingMarks(root, sessionA, id); err == nil {
		t.Errorf("no registration: the marks are read, with %q missing", m)
	}
}

// Only a start's id of niwa's own shape, for a session whose registration is
// finished, makes a file.
func TestMarkStartWritesNothingElse(t *testing.T) {
	root := fixture(t)
	id := newStart(t)
	stop := heldB(root)
	stop.SessionID = sessionB
	t.Run("an unfinished registration", func(t *testing.T) {
		atStep(t, func(s step, done bool) error {
			if s == stepFinished && !done {
				if err := MarkStart(root, sessionB, id, PlaceFolder); err == nil {
					t.Error("an unfinished registration's session left a mark")
				}
			}
			return nil
		})
		if _, err := Register(stop); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := Register(heldA(root)); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.MkdirAll(startsDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	link := filepath.Join(startsDir(root), "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ session, start string }{
		"no id":                      {sessionA, ""},
		"a path":                     {sessionA, "../../" + id},
		"a path of the right length": {sessionA, "../" + id[3:]},
		"an absolute path":           {sessionA, filepath.Join(outside, id)},
		"a link":                     {sessionA, "link/" + id},
		"a longer id":                {sessionA, id + "0"},
		"a shorter id":               {sessionA, id[1:]},
		"another alphabet":           {sessionA, strings.ToUpper("ABCDEF") + id[6:]},
		"a line after it":            {sessionA, id + "\n"},
		"no session":                 {"", id},
		"a session nobody holds":     {"33333333-3333-4333-8333-333333333333", id},
		"a path for a session":       {"../holders/" + sessionA, id},
	} {
		if err := MarkStart(root, c.session, c.start, PlaceFolder); err == nil {
			t.Errorf("%s: a mark was written", name)
		}
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	after := tree(t, root)
	if len(after) != len(before) {
		t.Errorf("the workspace had %d files and has %d", len(before), len(after))
	}
	if left := tree(t, outside); len(left) != 0 {
		t.Errorf("%v is outside the store", left)
	}
}

// A marks directory others could have written to, or one that leads somewhere
// else, takes no mark and confirms nothing.
func TestMarksNeedAPrivateDirectory(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, root string){
		"a link": func(t *testing.T, root string) {
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.Rename(startsDir(root), elsewhere); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, startsDir(root)); err != nil {
				t.Fatal(err)
			}
		},
		"others can write": func(t *testing.T, root string) {
			if err := os.Chmod(startsDir(root), 0o722); err != nil {
				t.Fatal(err)
			}
		},
		"others can write to the store": func(t *testing.T, root string) {
			if err := os.Chmod(workspace.LaunchDir(root), 0o777); err != nil {
				t.Fatal(err)
			}
		},
		"a file": func(t *testing.T, root string) {
			if err := os.RemoveAll(startsDir(root)); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(startsDir(root), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := fixture(t)
			if _, err := Register(heldA(root)); err != nil {
				t.Fatal(err)
			}
			first, second := newStart(t), newStart(t)
			for _, p := range places {
				if err := MarkStart(root, sessionA, first, p); err != nil {
					t.Fatal(err)
				}
			}
			spoil(t, root)
			if err := MarkStart(root, sessionA, second, PlaceFolder); err == nil {
				t.Error("a mark was written")
			}
			for _, start := range []string{first, second} {
				if m, err := MissingMarks(root, sessionA, start); err == nil {
					t.Errorf("the marks are read, with %q missing", m)
				} else if !strings.Contains(err.Error(), workspace.LaunchDirName) {
					t.Errorf("the error names no directory: %v", err)
				}
			}
			if info, err := os.Lstat(startsDir(root)); err != nil || info.Mode().Type() == fs.ModeDir && len(marksIn(t, root)) != 2 {
				t.Errorf("the directory changed: %v, %v, %q", info, err, marksIn(t, root))
			}
		})
	}
}

func TestRemoveOldMarks(t *testing.T) {
	root := fixture(t)
	RemoveOldMarks(root, time.Now()) // with no directory yet
	if _, err := os.Lstat(startsDir(root)); err == nil {
		t.Error("removing old marks made the directory")
	}
	if err := os.MkdirAll(startsDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	file := func(name string, age time.Duration) string {
		path := filepath.Join(startsDir(root), name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return name
	}
	const over, under = time.Hour + time.Second, time.Hour - time.Second
	id := newStart(t)
	file(sessionA+"."+id+".folder", over)
	file(sessionB+"."+id+".launch", over)
	file(sessionB+"."+id+".launch.123.tmp", over)
	keep := []string{
		file(sessionA+"."+id+".launch", under),
		file("not-a-mark", over),
		file("notes."+id+".folder", over),
	}
	slices.Sort(keep)
	RemoveOldMarks(root, now)
	if got := marksIn(t, root); !slices.Equal(got, keep) {
		t.Errorf("what's left is %q, want %q", got, keep)
	}
}
