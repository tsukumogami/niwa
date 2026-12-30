package launchreg

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	aStart       = "0123456789abcdef0123456789abcdef"
	anotherStart = "fedcba9876543210fedcba9876543210"
)

func (r Registering) mark(startID string, place Place) error {
	return MarkStart(r.Root, r.Instance, r.SessionID, startID, place)
}

func (r Registering) missing(startID string) ([]Place, error) {
	return MissingMarks(r.Root, r.Instance, r.SessionID, r.DispatchID, startID)
}

// A mark is an empty private file for one hook in one start, and a second one
// changes nothing.
func TestMarkStart(t *testing.T) {
	r := registered(t)
	for _, step := range []struct {
		mark, missing []Place
	}{
		{nil, []Place{PlaceFolder, PlaceLaunch}},
		{[]Place{PlaceFolder, PlaceFolder}, []Place{PlaceLaunch}},
		{[]Place{PlaceLaunch}, nil},
	} {
		for _, p := range step.mark {
			must(t, r.mark(aStart, p))
		}
		missing, err := r.missing(aStart)
		must(t, err)
		if !slices.Equal(missing, step.missing) {
			t.Errorf("the missing marks are %q, want %q", missing, step.missing)
		}
	}
	if missing, err := r.missing(anotherStart); err != nil || len(missing) != 2 {
		t.Errorf("another start lacks %q, %v", missing, err)
	}
	entries, err := os.ReadDir(startsDir(r.Root))
	must(t, err)
	if len(entries) != 2 {
		t.Errorf("the folder holds %v", entries)
	}
	for _, e := range entries {
		info, err := e.Info()
		must(t, err)
		if info.Size() != 0 || info.Mode() != 0o600 {
			t.Errorf("%s has %d bytes and the mode %v", e.Name(), info.Size(), info.Mode())
		}
	}
}

// A session gets no mark, and the store no folder for one, without a start's id
// or without a program that holds it in the instance the hook runs in.
func TestMarkStart_Nothing(t *testing.T) {
	r := registered(t)
	other := newRegistering(t, r.Root, "ws+b", strings.Replace(holderDispatch, "0", "1", 1))
	unheld := r
	unheld.SessionID = "44444444-4444-4444-8444-444444444444"
	inOther := r
	inOther.Instance = other.Instance
	for name, err := range map[string]error{
		"no start's id":           r.mark("", PlaceFolder),
		"a path for a start's id": r.mark("../../0123456789abcdef0123456789", PlaceFolder),
		"capitals":                r.mark(strings.ToUpper(aStart), PlaceFolder),
		"a line end":              r.mark(aStart+"\n", PlaceFolder),
		"a session nobody holds":  unheld.mark(aStart, PlaceFolder),
		"held somewhere else":     inOther.mark(aStart, PlaceFolder),
	} {
		if err == nil {
			t.Errorf("%s: marked", name)
		}
	}
	if _, err := os.Lstat(startsDir(r.Root)); err == nil {
		t.Error("the store has a folder for marks")
	}

	must(t, r.mark(aStart, PlaceFolder))
	processes(t)
	must(t, EndHold(t.Context(), r.ending(t)))
	if r.mark(aStart, PlaceLaunch) == nil {
		t.Error("marked after the hold ended")
	}
	_, err := r.missing(aStart)
	wantReason(t, err, clidoc.ReasonHoldEnded)
}

// Trying to write says why a hook couldn't, names the folder, and leaves nothing
// that a start could be confirmed by.
func TestTryMark(t *testing.T) {
	r := registered(t)
	dir := startsDir(r.Root)
	for _, mode := range []os.FileMode{0, 0o500, 0o700} { // 0: no folder yet
		if mode != 0 {
			must(t, os.Chmod(dir, mode))
		}
		must(t, TryMark(r.Root, r.SessionID, aStart))
		entries, err := os.ReadDir(dir)
		must(t, err)
		if len(entries) != 0 {
			t.Errorf("%v: the folder holds %v", mode, entries)
		}
	}
	if os.Geteuid() == 0 {
		return // no mode keeps root out
	}
	must(t, os.Chmod(dir, 0o300))
	err := TryMark(r.Root, r.SessionID, aStart)
	must(t, os.Chmod(dir, 0o700))
	want := "niwa can't write the reports of its start hooks in " + dir + ": permission denied. Fix that, then start the session again"
	if err == nil || err.Error() != want {
		t.Errorf("a folder that can't be opened gives\n%v\nwant\n%s", err, want)
	}
}

// Marks of the session's launch under another dispatch id are another
// instance's at the same path.
func TestMissingMarks_AnotherLaunch(t *testing.T) {
	r := registered(t)
	_, err := MissingMarks(r.Root, r.Instance, r.SessionID, strings.Replace(r.DispatchID, "0", "1", 1), aStart)
	wantReason(t, err, clidoc.ReasonHoldEnded)
}

// A report that isn't the empty private file a hook leaves confirms nothing. The
// refusal names it and says what to do.
func TestMissingMarks_UnusableReport(t *testing.T) {
	r := registered(t)
	must(t, r.mark(aStart, PlaceFolder))
	must(t, r.mark(aStart, PlaceLaunch))
	path := markPath(r.Root, r.SessionID, aStart, PlaceLaunch)
	for name, put := range map[string]func() error{
		"a link":           func() error { return os.Symlink(markPath(r.Root, r.SessionID, aStart, PlaceFolder), path) },
		"a file with text": func() error { return os.WriteFile(path, []byte("x"), 0o600) },
		"a file others can read": func() error {
			return errors.Join(os.WriteFile(path, nil, 0o600), os.Chmod(path, 0o644))
		},
		"a folder": func() error { return os.Mkdir(path, 0o700) },
	} {
		must(t, os.Remove(path))
		must(t, put())
		missing, err := r.missing(aStart)
		if err == nil {
			t.Errorf("%s in a report's place: the marks missing are %q", name, missing)
			continue
		}
		says := err.Error()
		if !strings.HasPrefix(says, "niwa can't read the report of a start hook: ") || !strings.Contains(says, path) ||
			!strings.HasSuffix(says, ". Remove it, then start the session again") {
			t.Errorf("%s in a report's place gives\n%s", name, says)
		}
	}
}

// Neither the hooks nor the reader use a folder somebody else could have written
// in, and none is made private again.
func TestMarks_FolderThatCannotBeTrusted(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, dir string){
		"a link": func(t *testing.T, dir string) {
			away := filepath.Join(t.TempDir(), "away")
			must(t, os.Rename(dir, away))
			must(t, os.Symlink(away, dir))
		},
		"a file": func(t *testing.T, dir string) {
			must(t, os.RemoveAll(dir))
			must(t, os.WriteFile(dir, nil, 0o600))
		},
		"open to a group":  func(t *testing.T, dir string) { must(t, os.Chmod(dir, 0o720)) },
		"open to everyone": func(t *testing.T, dir string) { must(t, os.Chmod(dir, 0o702)) },
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(t)
			must(t, r.mark(aStart, PlaceFolder))
			old := markPath(r.Root, r.SessionID, aStart, PlaceFolder)
			long := time.Now().Add(-2 * markLife)
			must(t, os.Chtimes(old, long, long))
			dir := startsDir(r.Root)
			spoil(t, dir)
			before, err := os.Lstat(dir)
			must(t, err)
			if r.mark(aStart, PlaceLaunch) == nil {
				t.Error("the folder takes a mark")
			}
			if _, err := r.missing(aStart); err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "start the session again") {
				t.Errorf("reading the marks gives %v", err)
			}
			removeOldMarks(r.Root, time.Now())
			if _, err := os.Stat(old); err != nil && name != "a file" {
				t.Errorf("an old mark was removed there: %v", err)
			}
			if after, err := os.Lstat(dir); err != nil || after.Mode() != before.Mode() {
				t.Errorf("the folder's mode is now %v, %v", after.Mode(), err)
			}
		})
	}
}

// A launch store others can write to is refused like the folder of marks in it,
// which they could put another in place of.
func TestMarks_StoreOthersCanWriteTo(t *testing.T) {
	for _, mode := range []os.FileMode{0o720, 0o702} {
		r := registered(t)
		must(t, r.mark(aStart, PlaceFolder))
		store := filepath.Dir(startsDir(r.Root))
		must(t, os.Chmod(store, mode))
		if r.mark(aStart, PlaceLaunch) == nil {
			t.Errorf("%v: the folder takes a mark", mode)
		}
		if _, err := r.missing(aStart); err == nil || !strings.Contains(err.Error(), store+" can be written") {
			t.Errorf("%v: reading the marks gives %v", mode, err)
		}
	}
}

// A compose that worked removes the marks that are more than an hour old, with
// what a killed hook left, and touches no other file. One that was refused
// removes none.
func TestCompose_RemovesOldMarks(t *testing.T) {
	r := registered(t)
	must(t, r.mark(aStart, PlaceFolder))
	dir := startsDir(r.Root)
	const stranger = "44444444-4444-4444-8444-444444444444."
	plant := func(name string, age time.Duration) string {
		path, at := filepath.Join(dir, name), time.Now().Add(-age)
		must(t, os.WriteFile(path, nil, 0o600))
		must(t, os.Chtimes(path, at, at))
		return path
	}
	go1 := plant(r.SessionID+"."+anotherStart+".launch", 61*time.Minute)
	go2 := plant(stranger+anotherStart+".folder.123.tmp", 61*time.Minute)
	stay := []string{plant(stranger+aStart+".folder", 59*time.Minute), plant("a note", 61*time.Minute)}
	there := func(when string, want bool, paths ...string) {
		t.Helper()
		for _, path := range paths {
			if _, err := os.Lstat(path); (err == nil) != want {
				t.Errorf("after %s, %s: %v", when, filepath.Base(path), err)
			}
		}
	}
	refused := r.composing()
	refused.SessionID = "44444444-4444-4444-8444-444444444444"
	if Compose(t.Context(), refused) == nil {
		t.Fatal("composed for a session nobody holds")
	}
	there("a refused call", true, append(stay, go1, go2)...)
	must(t, Compose(t.Context(), r.composing()))
	there("a call", true, stay...)
	there("a call", false, go1, go2)

	// A folder that can't be used doesn't stop a compose.
	must(t, os.Chmod(dir, 0o777))
	must(t, Compose(t.Context(), r.composing()))
	if _, err := r.missing(aStart); err == nil || errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), workspace.LaunchDir(r.Root)) {
		t.Errorf("reading the marks gives %v", err)
	}
}
