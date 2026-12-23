package removal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// sharedLeft lists the stores the pass keeps, by name.
func sharedLeft(t *testing.T, e *Env) []string {
	t.Helper()
	entries, err := os.ReadDir(e.Scratch.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range entries {
		if strings.HasPrefix(d.Name(), "shared-") {
			out = append(out, d.Name())
		}
	}
	sort.Strings(out)
	return out
}

// sharedFixture is two remotes for repositories of the same name, app: the
// fixture's own, and a second one holding a commit, onlyTwo, the first never
// had. unit two is an instance whose clone of the second remote has a branch
// merged into that remote's main by content, so judging it fetches both of
// the held check's stores from the second remote.
type sharedFixture struct {
	heldFixture
	remoteTwo string
	onlyTwo   string
	two       Unit
	cloneTwo  string
}

func newSharedFixture(t *testing.T) sharedFixture {
	t.Helper()
	h := newHeldFixture(t)
	s := sharedFixture{heldFixture: h}
	base := filepath.Dir(filepath.Dir(h.remote))
	s.remoteTwo = filepath.Join(base, "remote-two", "app.git")
	gitRun(t, base, "clone", "-q", "--bare", h.remoteURL, s.remoteTwo)
	gitRun(t, s.remoteTwo, "symbolic-ref", "HEAD", "refs/heads/main")
	work := filepath.Join(base, "work-two")
	gitRun(t, base, "clone", "-q", "file://"+s.remoteTwo, work)
	gitRun(t, work, "checkout", "-q", "main")
	s.onlyTwo = commitFile(t, work, "feature.txt", "f\n", "feature on the second remote")
	gitRun(t, work, "push", "-q", "origin", "main")

	inst := filepath.Join(h.root, "ws-2")
	s.cloneTwo = filepath.Join(inst, "tools", "app")
	if err := os.MkdirAll(filepath.Dir(s.cloneTwo), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, base, "clone", "-q", "file://"+s.remoteTwo, s.cloneTwo)
	gitRun(t, s.cloneTwo, "checkout", "-q", "main")
	// A branch whose change is on the second remote's main as another
	// commit: held by content, which needs the content store.
	gitRun(t, s.cloneTwo, "checkout", "-q", "-b", "squashed", "HEAD~1")
	commitFile(t, s.cloneTwo, "feature.txt", "f\n", "feature, before its squash")
	gitRun(t, s.cloneTwo, "checkout", "-q", "main")
	s.two = Unit{Name: "ws-2", InstancePath: inst, Liveness: LivenessGone}
	return s
}

// policyFor is a policy on env whose clone URL for app is url.
func policyFor(e *Env, url string) Policy {
	return Policy{
		Env:       e,
		Processes: &Listing{},
		CloneURL: func(name string) (string, bool) {
			if name == "app" {
				return url, true
			}
			return "", false
		},
	}
}

func (s sharedFixture) env(t *testing.T) *Env {
	t.Helper()
	e := NewEnv(s.root, s.home, os.Getenv("PATH"), WithFileRemotes())
	t.Cleanup(e.Close)
	return e
}

// TestSharedStoresNeverHoldWhatAnotherRemoteHas judges, in one pass, a unit
// whose clone of the second remote has both stores fetched from that remote,
// then a unit whose clone of the first remote holds the commit only the
// second remote has, on a branch, and another commit whose change only the
// second remote's main has. Both must still keep it: a store fetched from one
// remote's URL never answers for another's, though the repositories share a
// name.
func TestSharedStoresNeverHoldWhatAnotherRemoteHas(t *testing.T) {
	s := newSharedFixture(t)
	e := s.env(t)

	v := Evaluate(context.Background(), s.two, policyFor(e, "file://"+s.remoteTwo))
	if v.Kind != Reap {
		t.Fatalf("second remote's unit: verdict %s %+v; want its squashed branch held by content", v.Kind, v.Checks)
	}
	if got := sharedLeft(t, e); len(got) != 2 {
		t.Fatalf("the pass keeps %v; want the ancestry and content stores of the second remote", got)
	}

	gitRun(t, s.clone, "fetch", "-q", "file://"+s.remoteTwo, "main:only-two")
	gitRun(t, s.clone, "checkout", "-q", "-b", "same-change", "main")
	commitFile(t, s.clone, "feature.txt", "f\n", "the second remote's change")
	gitRun(t, s.clone, "checkout", "-q", "main")
	v = Evaluate(context.Background(), s.unit(), policyFor(e, s.remoteURL))
	keepWith(t, v, "commits the clone URL does not show", "branch only-two")
	keepWith(t, v, "commits the clone URL does not show", "branch same-change")
	if got := sharedLeft(t, e); len(got) != 4 {
		t.Errorf("the pass keeps %v; want each remote's two stores apart", got)
	}
}

// TestSharedStoresServeLaterUnitsOfTheSameRemote judges two units of the
// same remote in one pass: the second one fetches nothing into a store of
// its own, gets the same verdict as when judged alone, and the content store
// it borrowed holds none of its commits afterwards.
func TestSharedStoresServeLaterUnitsOfTheSameRemote(t *testing.T) {
	s := newSharedFixture(t)
	e := s.env(t)
	p := policyFor(e, "file://"+s.remoteTwo)
	if v := Evaluate(context.Background(), s.two, p); v.Kind != Reap {
		t.Fatalf("first unit: verdict %s %+v", v.Kind, v.Checks)
	}
	kept := sharedLeft(t, e)

	// A second instance like the first, with one commit of its own nobody
	// has, and one held by content.
	inst := filepath.Join(s.root, "ws-3")
	clone := filepath.Join(inst, "tools", "app")
	if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, s.root, "clone", "-q", "file://"+s.remoteTwo, clone)
	gitRun(t, clone, "checkout", "-q", "-b", "squashed", "main~1")
	squashed := commitFile(t, clone, "feature.txt", "f\n", "feature, before its squash, again")
	gitRun(t, clone, "checkout", "-q", "-b", "mine", "main")
	mine := commitFile(t, clone, "mine.txt", "m\n", "nobody has this")
	gitRun(t, clone, "checkout", "-q", "main")
	three := Unit{Name: "ws-3", InstancePath: inst, Liveness: LivenessGone}

	e.Scratch.mu.Lock()
	before := e.Scratch.storeSeq
	e.Scratch.mu.Unlock()
	v := Evaluate(context.Background(), three, p)
	keepWith(t, v, "commits the clone URL does not show", "branch mine")
	noKeepWith(t, v, "branch squashed")
	e.Scratch.mu.Lock()
	made := e.Scratch.storeSeq - before
	e.Scratch.mu.Unlock()
	if made != 1 {
		t.Errorf("the second unit made %d stores; want only the one its remote reads use", made)
	}
	if got := sharedLeft(t, e); strings.Join(got, " ") != strings.Join(kept, " ") {
		t.Errorf("kept stores went from %v to %v; want the same ones", kept, got)
	}

	alone := Evaluate(context.Background(), three, policyFor(s.env(t), "file://"+s.remoteTwo))
	if alone.Kind != v.Kind || len(alone.Checks) != len(v.Checks) {
		t.Errorf("judged alone: %s %+v; in the pass: %s %+v", alone.Kind, alone.Checks, v.Kind, v.Checks)
	}
	for _, name := range kept {
		dir := filepath.Join(e.Scratch.Dir, name)
		for _, id := range []string{squashed, mine} {
			if err := exec.Command("git", "--git-dir", dir, "cat-file", "-e", id).Run(); err == nil {
				t.Errorf("kept store %s still holds the unit's commit %s", name, id)
			}
		}
	}
}

// TestSharedStoreChangedSinceItsFetchIsNotReused plants a file in each kept
// store between two units: the second unit must not be given either store,
// fetches its own, and still keeps a commit nobody has.
func TestSharedStoreChangedSinceItsFetchIsNotReused(t *testing.T) {
	s := newSharedFixture(t)
	e := s.env(t)
	p := policyFor(e, "file://"+s.remoteTwo)
	if v := Evaluate(context.Background(), s.two, p); v.Kind != Reap {
		t.Fatalf("first unit: verdict %s %+v", v.Kind, v.Checks)
	}
	kept := sharedLeft(t, e)
	for _, name := range kept {
		writeFile(t, filepath.Join(e.Scratch.Dir, name, "objects", "planted"), "x\n")
	}
	gitRun(t, s.cloneTwo, "checkout", "-q", "-b", "mine", "main")
	commitFile(t, s.cloneTwo, "mine.txt", "m\n", "nobody has this")
	gitRun(t, s.cloneTwo, "checkout", "-q", "main")
	v := Evaluate(context.Background(), s.two, p)
	keepWith(t, v, "commits the clone URL does not show", "branch mine")
	noKeepWith(t, v, "branch squashed")
	for _, name := range kept {
		if _, err := os.Stat(filepath.Join(e.Scratch.Dir, name)); err == nil {
			t.Errorf("kept store %s, changed since its fetch, is still there", name)
		}
	}
	if got := sharedLeft(t, e); len(got) != 2 {
		t.Errorf("the pass keeps %v; want the two fetched again", got)
	}
}
