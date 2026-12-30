package removal

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestEvaluateADiscardedDirectory: a real folder at a path the caller names is
// disposable whole. Anything else at the path, any other path, and a folder the
// workspace counts as unique keep the unit.
func TestEvaluateADiscardedDirectory(t *testing.T) {
	const dir = "build-cache"
	for name, tc := range map[string]struct {
		put    func(t *testing.T, instance string)
		unique []string
		kept   string // the path that keeps the unit; empty when it goes
	}{
		"a real folder": {put: func(t *testing.T, instance string) {
			writeFile(t, filepath.Join(instance, dir, "c9", "entry"), "x")
		}},
		"a link to a folder": {kept: dir, put: func(t *testing.T, instance string) {
			target := t.TempDir()
			writeFile(t, filepath.Join(target, "entry"), "x")
			symlink(t, target, filepath.Join(instance, dir))
		}},
		"a regular file": {kept: dir, put: func(t *testing.T, instance string) {
			writeFile(t, filepath.Join(instance, dir), "x")
		}},
		"a neighbour": {kept: dir + "2/entry", put: func(t *testing.T, instance string) {
			writeFile(t, filepath.Join(instance, dir, "entry"), "x")
			writeFile(t, filepath.Join(instance, dir+"2", "entry"), "x")
		}},
		"the same name deeper": {kept: "sub/" + dir + "/entry", put: func(t *testing.T, instance string) {
			writeFile(t, filepath.Join(instance, "sub", dir, "entry"), "x")
		}},
		"a folder the workspace counts as unique": {kept: dir + "/", unique: []string{dir}, put: func(t *testing.T, instance string) {
			writeFile(t, filepath.Join(instance, dir, "entry"), "x")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := classFixture(t)
			tc.put(t, f.instance)
			u, p := f.unit(), classPolicy(t, f)
			u.DiscardedDirs = []string{dir}
			p.Unique = tc.unique

			v := Evaluate(context.Background(), u, p)
			if tc.kept == "" {
				if v.Kind != Reap {
					t.Fatalf("verdict %s %+v; want reap", v.Kind, v.Checks)
				}
				wantClass(t, v, dir+"/", ClassDisposable, "")
				return
			}
			if v.Kind != Keep {
				t.Fatalf("verdict %s %+v; want keep", v.Kind, v.Checks)
			}
			wantClass(t, v, tc.kept, ClassUnique, "")
		})
	}
}

// TestEvaluateKeepsAFolderNobodyNamed: the same folder keeps a unit whose
// caller names none.
func TestEvaluateKeepsAFolderNobodyNamed(t *testing.T) {
	f := classFixture(t)
	if err := os.MkdirAll(filepath.Join(f.instance, "build-cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.instance, "build-cache", "entry"), "x")

	v := Evaluate(context.Background(), f.unit(), classPolicy(t, f))
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	wantClass(t, v, "build-cache/entry", ClassUnique, "")
}
