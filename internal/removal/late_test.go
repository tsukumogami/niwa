package removal

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// late judges f's instance, which must be free to go, runs put, and looks
// again.
func late(t *testing.T, f fixture, p Policy, put func()) LateWork {
	t.Helper()
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v before anything arrived; want reap", v.Kind, v.Checks)
	}
	put()
	return LookAgain(context.Background(), f.unit(), p, v)
}

// strayClone moves a clone of f's remote into the instance at rel, with a
// commit nothing else has unless pushed.
func strayClone(t *testing.T, f fixture, rel string, pushed bool) {
	t.Helper()
	dir := filepath.Join(f.instance, filepath.FromSlash(rel))
	gitRun(t, f.root, "clone", "-q", f.remoteURL, dir)
	if !pushed {
		gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "only here")
	}
}

func TestLookAgainNamesWhatArrived(t *testing.T) {
	for _, c := range []struct {
		name, want string
		put        func(t *testing.T, f fixture)
	}{
		{"a loose file", "loose.txt", func(t *testing.T, f fixture) {
			writeFile(t, filepath.Join(f.instance, "loose.txt"), "x\n")
		}},
		{"a file in a new folder", "notes/plan.txt", func(t *testing.T, f fixture) {
			writeFile(t, filepath.Join(f.instance, "notes", "plan.txt"), "x\n")
		}},
		{"a file under .niwa that isn't niwa's", ".niwa/notes.txt", func(t *testing.T, f fixture) {
			writeFile(t, filepath.Join(f.instance, ".niwa", "notes.txt"), "x\n")
		}},
		{"a clone with its own commit", "late: ", func(t *testing.T, f fixture) {
			strayClone(t, f, "late", false)
		}},
		{"a clone inside a known clone", "tools/app/late: ", func(t *testing.T, f fixture) {
			strayClone(t, f, "tools/app/late", false)
		}},
		{"a worktree of a known clone with a file in it", "wt.txt", func(t *testing.T, f fixture) {
			gitRun(t, f.clone, "worktree", "add", "-q", filepath.Join(f.instance, "tools", "wt"))
			writeFile(t, filepath.Join(f.instance, "tools", "wt", "wt.txt"), "x\n")
		}},
		{"a hold", "", func(t *testing.T, f fixture) {
			writeFile(t, filepath.Join(f.instance, ".niwa", "keep.json"), "{}")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			diffs, unread := late(t, f, f.policy(t), func() { c.put(t, f) }).Differences()
			if len(diffs) == 0 || !strings.Contains(strings.Join(diffs, "\n"), c.want) {
				t.Errorf("differences %q; want one naming %q", diffs, c.want)
			}
			if c.want != "" && len(unread) != 0 {
				t.Errorf("failed reads %q; want what was found alone", unread)
			}
		})
	}
}

// What niwa writes itself while a removal runs is no difference, and neither
// is a clone that holds nothing of its own.
func TestLookAgainFindsNothingNew(t *testing.T) {
	for _, c := range []struct {
		name string
		put  func(t *testing.T, f fixture)
	}{
		{"nothing at all", func(*testing.T, fixture) {}},
		{"niwa's own records", func(t *testing.T, f fixture) {
			niwa := filepath.Join(f.instance, ".niwa")
			writeFile(t, filepath.Join(niwa, "instance.json"), "{\"lifecycle\":\"removing\"}")
			writeFile(t, filepath.Join(niwa, stateTempPrefix+"123"), "{")
			writeFile(t, filepath.Join(niwa, MarkName), "{}")
			writeFile(t, filepath.Join(niwa, UnitName), "{}")
			writeFile(t, filepath.Join(niwa, "attach.lock"), "")
			writeFile(t, filepath.Join(niwa, pidsDirName, "4242.json"), "{}")
		}},
		{"a pushed, clean clone", func(t *testing.T, f fixture) { strayClone(t, f, "late", true) }},
		{"an empty folder", func(t *testing.T, f fixture) {
			if err := os.Mkdir(filepath.Join(f.instance, "empty"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if diffs, _ := late(t, f, f.policy(t), func() { c.put(t, f) }).Differences(); len(diffs) != 0 {
				t.Errorf("differences %q; want none", diffs)
			}
		})
	}
}

// A look that can't finish says so with every difference a failed read, which
// is what makes the caller answer could-not-check.
func TestLookAgainThatCantFinishIsAFailedRead(t *testing.T) {
	t.Run("an unreadable folder", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root reads every folder")
		}
		f := newFixture(t)
		dir := filepath.Join(f.instance, "shut")
		diffs, unread := late(t, f, f.policy(t), func() {
			writeFile(t, filepath.Join(dir, "a.txt"), "x\n")
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o755) })
		}).Differences()
		if len(diffs) == 0 || !reflect.DeepEqual(diffs, unread) || !strings.Contains(diffs[0], "shut") {
			t.Errorf("differences %q, failed reads %q; want the folder named as a failed read", diffs, unread)
		}
	})
	t.Run("no time left", func(t *testing.T) {
		f := newFixture(t)
		p := f.policy(t)
		v := Evaluate(context.Background(), f.unit(), p)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		diffs, unread := LookAgain(ctx, f.unit(), p, v).Differences()
		if len(diffs) == 0 || !reflect.DeepEqual(diffs, unread) {
			t.Errorf("differences %q, failed reads %q; want failed reads alone", diffs, unread)
		}
	})
}

// After a verdict a person's flag waived, the look names what arrived since
// and nothing the verdict had already said.
func TestLookAgainLeavesOutWhatTheVerdictSaid(t *testing.T) {
	f := newFixture(t)
	p := f.policy(t)
	writeFile(t, filepath.Join(f.instance, "old.txt"), "x\n")
	writeFile(t, filepath.Join(f.clone, "known.txt"), "x\n")
	strayClone(t, f, "stray", false)
	v := EvaluateHand(context.Background(), f.unit(), p)
	if v.Kind != Keep {
		t.Fatalf("verdict %s; want keep", v.Kind)
	}
	if diffs, _ := LookAgainByHand(context.Background(), f.unit(), p, v).Differences(); len(diffs) != 0 {
		t.Errorf("differences %q with nothing new; want none", diffs)
	}
	writeFile(t, filepath.Join(f.instance, "new.txt"), "x\n")
	writeFile(t, filepath.Join(f.clone, "fresh.txt"), "x\n")
	diffs, unread := LookAgainByHand(context.Background(), f.unit(), p, v).Differences()
	if want := []string{"new.txt", "tools/app/fresh.txt"}; !reflect.DeepEqual(diffs, want) || len(unread) != 0 {
		t.Errorf("differences %q, failed reads %q; want %q alone", diffs, unread, want)
	}
}

// A repository the verdict read is not read a second time, and one that
// arrived is.
func TestLookAgainReadsOnlyWhatIsNew(t *testing.T) {
	f := newFixture(t)
	p := f.policy(t)
	v := Evaluate(context.Background(), f.unit(), p)
	again, _ := runChecks(context.Background(), f.unit(), p, handChecks, v.Repos)
	if len(again.Repos) != 0 {
		t.Errorf("read %d repositories again; want none", len(again.Repos))
	}
	strayClone(t, f, "late", true)
	again, _ = runChecks(context.Background(), f.unit(), p, handChecks, v.Repos)
	if len(again.Repos) != 1 || again.Repos[0].Rel != "late" {
		t.Errorf("read %+v; want the new clone alone", again.Repos)
	}
}
