package removal

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// storeTemps are the temp files the writers of the authority record, the
// settings file and the hold make in instance, by what they're for: the name
// of each is the one its writer had just before the rename.
func storeTemps(t *testing.T, instance string) map[string]string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(instance, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	record, store := workspace.BeforeRecordRename, workspace.BeforeStoreRename
	defer func() { workspace.BeforeRecordRename, workspace.BeforeStoreRename = record, store }()
	workspace.BeforeRecordRename = func(tmp string) { names["authority record"] = filepath.Base(tmp) }
	if err := workspace.WriteAuthorityRecord(instance, authority.Record{DispatchID: "d0000000-0000-4000-8000-000000000001"}); err != nil {
		t.Fatal(err)
	}
	for what, name := range map[string]string{"settings file": "launch-settings.json", "hold": filepath.Base(DispatchRetainMarker)} {
		path := filepath.Join(instance, ".niwa", name)
		workspace.BeforeStoreRename = func(string) {
			found, err := filepath.Glob(path + ".*")
			if err != nil || len(found) != 1 {
				t.Fatalf("the %s is written through %q, %v", what, found, err)
			}
			names[what] = filepath.Base(found[0])
		}
		if err := workspace.WriteStoreFile(path, []byte("x\n")); err != nil {
			t.Fatal(err)
		}
		// Only the leftover is judged here: a hold keeps the folder.
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if len(names) != 3 {
		t.Fatalf("the writers made %q", names)
	}
	return names
}

// leave puts a file last written at at where a killed write would have.
func leave(t *testing.T, path string, at time.Time) {
	t.Helper()
	writeFile(t, path, "{}\n")
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// What a killed write left lets the folder go once it's ten minutes old. A
// younger one may be a write under way, and one niwa can't date, or that isn't
// a file, isn't known to be niwa's: each keeps the folder and is named.
func TestStoreTemp(t *testing.T) {
	now := time.Now()
	written := func(at time.Time) func(*testing.T, string) {
		return func(t *testing.T, path string) { leave(t, path, at) }
	}
	old := now.Add(-time.Hour)
	for _, c := range []struct {
		name  string
		make  func(t *testing.T, path string)
		clock time.Time
		goes  bool
	}{
		{"old", written(old), now, true},
		{"just over ten minutes", written(now.Add(-10*time.Minute - time.Second)), now, true},
		{"just under ten minutes", written(now.Add(-10*time.Minute + time.Second)), now, false},
		{"fresh", written(now), now, false},
		{"in the future", written(now.Add(time.Hour)), now, false},
		{"no clock", written(old), time.Time{}, false},
		{"a link to an old file", func(t *testing.T, path string) {
			target := filepath.Join(t.TempDir(), "old")
			leave(t, target, old)
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}, now.Add(time.Hour), false},
		{"a directory", func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}, now, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			for what, name := range storeTemps(t, f.instance) {
				path := filepath.Join(f.instance, ".niwa", name)
				c.make(t, path)
				p := f.policy(t)
				p.Now = c.clock
				v := Evaluate(context.Background(), f.unit(), p)
				if c.goes {
					if v.Kind != Reap {
						t.Errorf("%s: verdict %s, checks %+v; want reap", what, v.Kind, v.Checks)
					}
				} else {
					wantKeptNaming(t, v, ".niwa/"+name)
				}
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// An old leftover beside work changes nothing about why the folder is kept.
func TestStoreTemp_BesideWork(t *testing.T) {
	for _, c := range []struct {
		name, path, reason string
		work               func(t *testing.T, f fixture)
	}{
		{"an unpushed commit", "tools/app", "branch never-pushed (isn't pushed)", func(t *testing.T, f fixture) {
			gitRun(t, f.clone, "checkout", "-q", "-b", "never-pushed")
			writeFile(t, filepath.Join(f.clone, "work.txt"), "w\n")
			gitRun(t, f.clone, "add", "work.txt")
			gitRun(t, f.clone, "commit", "-q", "-m", "work")
		}},
		{"a person's file", "notes.txt", "files outside every repository: notes.txt", func(t *testing.T, f fixture) {
			writeFile(t, filepath.Join(f.instance, "notes.txt"), "mine\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			names := storeTemps(t, f.instance)
			c.work(t, f)
			now := time.Now()
			judge := func() Verdict {
				p := f.policy(t)
				p.Now = now
				return Evaluate(context.Background(), f.unit(), p)
			}
			without := judge()
			if len(without.Checks) != 1 || !strings.Contains(without.Checks[0].Evidence, c.reason) || !reflect.DeepEqual(without.Checks[0].Paths, []string{c.path}) {
				t.Fatalf("without a leftover: %s, %+v", without.Kind, without.Checks)
			}
			for _, name := range names {
				leave(t, filepath.Join(f.instance, ".niwa", name), now.Add(-time.Hour))
			}
			if with := judge(); with.Kind != without.Kind || !reflect.DeepEqual(with.Checks, without.Checks) {
				t.Errorf("with the leftovers: %s, %+v\nwithout: %s, %+v", with.Kind, with.Checks, without.Kind, without.Checks)
			}
		})
	}
}

// undated is a regular file whose information can't be read.
type undated struct{ fs.DirEntry }

func (undated) Type() fs.FileMode          { return 0 }
func (undated) Info() (fs.FileInfo, error) { return nil, errors.New("unreadable") }

func TestStoreTemp_UnreadableTime(t *testing.T) {
	if storeTempLeft("dispatch-retain.12.tmp", undated{}, time.Now()) {
		t.Error("a file whose time can't be read counts as a leftover")
	}
}

// A person can discard one that keeps the folder, by name.
func TestStoreTemp_CanBeDiscarded(t *testing.T) {
	f := newDiscardFixture(t)
	now := time.Now()
	for what, name := range storeTemps(t, f.instance) {
		rel := ".niwa/" + name
		leave(t, filepath.Join(f.instance, rel), now)
		if err := CheckRecordedPath(f.base(), rel); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		p := f.policy(t)
		p.Now = now
		wantKeptNaming(t, Evaluate(context.Background(), f.unit(), p), rel)
		f.discard(t, nil, rel)
		wantReleased(t, Evaluate(context.Background(), f.unit(), p), rel)
		if err := os.Remove(filepath.Join(f.instance, rel)); err != nil {
			t.Fatal(err)
		}
	}
}
