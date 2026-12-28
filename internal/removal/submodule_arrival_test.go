package removal

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// repositoryArrivals is how a repository can turn up in a submodule's empty folder,
// with work that is only there.
var repositoryArrivals = []struct {
	name string
	put  func(t *testing.T, owner, name string)
}{
	{"checked out, and a commit", func(t *testing.T, owner, name string) {
		gitRun(t, owner, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init", name)
		commitWork(t, filepath.Join(owner, name))
	}},
	{"checked out, and a new file", func(t *testing.T, owner, name string) {
		gitRun(t, owner, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init", name)
		writeFile(t, filepath.Join(owner, name, "new.txt"), "new\n")
	}},
	{"git init, and a commit", func(t *testing.T, owner, name string) {
		dir := filepath.Join(owner, name)
		gitRun(t, dir, "init", "-q", "-b", "main")
		commitWork(t, dir)
	}},
}

// The later looks read the repositories the first one found, so one that has turned
// up in a submodule's folder since has to be a difference in the repository that
// records the submodule.
func TestLaterLooksSeeARepositoryInASubmodulesEmptyFolder(t *testing.T) {
	for _, a := range repositoryArrivals {
		t.Run(a.name, func(t *testing.T) {
			eachSubmodulePlace(t, func(t *testing.T, p submodulePlace) {
				p.uninitialized(t)
				pol := p.policy(t)
				look := func(v Verdict) Snapshot {
					return pol.Env.TakeSnapshot(context.Background(), v, p.instance, p.instance, nil)
				}
				v := Evaluate(context.Background(), p.unit(), pol)
				if v.Kind != Reap {
					t.Fatalf("verdict %s: %+v", v.Kind, v.Checks)
				}
				before := look(v)
				if diffs := before.RuleDifferences(v); len(diffs) != 0 {
					t.Fatalf("differences %q before anything changed", diffs)
				}
				a.put(t, p.owner, p.name)
				after := look(v)
				want := p.rel + "/" + p.name + " (new repository)"
				for by, diffs := range map[string][]string{
					"RuleDifferences":  after.RuleDifferences(v),
					"CompareSnapshots": CompareSnapshots(before, after, nil),
					"WorkSince":        after.WorkSince(before, nil),
				} {
					if !slices.Contains(diffs, want) {
						t.Errorf("%s: %q; want %q", by, diffs, want)
					}
				}
			})
		})
	}
}

// One that turns up while the first look is under way, after its search for
// repositories, wasn't judged either.
func TestLaterLooksSeeARepositoryThatCameDuringTheFirst(t *testing.T) {
	for _, a := range repositoryArrivals {
		t.Run(a.name, func(t *testing.T) {
			f := newModuleFixture(t)
			f.addModule(t, "lib")
			submodulePlace{f, f.clone, "lib", "tools/app", f.store("modules/lib")}.uninitialized(t)
			pol, came := f.policy(t), false
			// Asked once the search is over and before any repository is read.
			pol.BuildTrees = func(string) []string {
				if !came {
					came = true
					a.put(t, f.clone, "lib")
				}
				return nil
			}
			v := Evaluate(context.Background(), f.unit(), pol)
			if !came {
				t.Fatal("nothing was put there")
			}
			diffs := pol.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil).RuleDifferences(v)
			if !strings.Contains(strings.Join(diffs, "\n"), "tools/app/lib (new repository)") {
				t.Errorf("verdict %s, differences %q; want tools/app/lib (new repository)", v.Kind, diffs)
			}
		})
	}
}
