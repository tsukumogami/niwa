package removal

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// prClone writes a repository at rel in the fixture's instance shaped like a
// review's pull-request clone: one commit and no remote, so no clone URL
// shows it.
func prClone(t *testing.T, f fixture, rel string) string {
	t.Helper()
	dir := filepath.Join(f.instance, rel)
	writeFile(t, filepath.Join(dir, "pr.txt"), "pr head\n")
	gitRun(t, dir, "init", "-q", "--initial-branch=main")
	gitRun(t, dir, "add", "pr.txt")
	gitRun(t, dir, "commit", "-q", "-m", "pr head")
	return dir
}

func keptNaming(v Verdict, rel string) bool {
	for _, c := range v.Checks {
		if strings.Contains(c.Evidence, rel) {
			return true
		}
		for _, p := range c.Paths {
			if p == rel || strings.HasPrefix(p, rel+"/") {
				return true
			}
		}
	}
	return false
}

func TestEvaluateNotWorkLeavesOutANamedCloneHoldingUnpushedCommits(t *testing.T) {
	f := checkedOut(t)
	prClone(t, f, "pr-clone")

	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	if v.Kind != Keep || !keptNaming(v, "pr-clone") {
		t.Fatalf("without NotWork: verdict %s %+v; want a keep naming pr-clone", v.Kind, v.Checks)
	}

	p := f.policy(t)
	p.NotWork = []string{"pr-clone"}
	v = Evaluate(context.Background(), f.unit(), p)
	if v.Kind != Reap {
		t.Fatalf("with NotWork: verdict %s %+v; want reap", v.Kind, v.Checks)
	}
}

// TestEvaluateNotWorkJudgesOtherRepositoriesAsBefore: only the named
// repository is left out.
func TestEvaluateNotWorkJudgesOtherRepositoriesAsBefore(t *testing.T) {
	f := checkedOut(t)
	prClone(t, f, "pr-clone")
	prClone(t, f, "scratch")

	p := f.policy(t)
	p.NotWork = []string{"pr-clone"}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind != Keep || !keptNaming(v, "scratch") || keptNaming(v, "pr-clone") {
		t.Fatalf("verdict %s %+v; want a keep naming scratch and not pr-clone", v.Kind, v.Checks)
	}
}

// TestEvaluateNotWorkMatchesOnlyTheInstancesTopLevel: a repository whose
// label only ends in the name, deeper in the instance, is judged as before.
func TestEvaluateNotWorkMatchesOnlyTheInstancesTopLevel(t *testing.T) {
	f := checkedOut(t)
	prClone(t, f, filepath.Join("sub", "pr-clone"))

	p := f.policy(t)
	p.NotWork = []string{"pr-clone"}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind != Keep || !keptNaming(v, "sub/pr-clone") {
		t.Fatalf("verdict %s %+v; want a keep naming sub/pr-clone", v.Kind, v.Checks)
	}
}

// TestEvaluateNotWorkStillKeepsACloneTheConfigurationCheckKeeps: the
// configuration check runs on a NotWork repository, and its keep stands.
func TestEvaluateNotWorkStillKeepsACloneTheConfigurationCheckKeeps(t *testing.T) {
	f := checkedOut(t)
	dir := prClone(t, f, "pr-clone")
	gitRun(t, dir, "config", "core.fsmonitor", "/bin/true")

	p := f.policy(t)
	p.NotWork = []string{"pr-clone"}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind != Keep || !keptNaming(v, "pr-clone") {
		t.Fatalf("verdict %s %+v; want a keep naming pr-clone's configuration", v.Kind, v.Checks)
	}
}

// TestEvaluateNotWorkStillKeepsABareRepository: a repository with no work
// tree under the name, here a bare one holding a commit no clone URL shows,
// is judged as before.
func TestEvaluateNotWorkStillKeepsABareRepository(t *testing.T) {
	f := checkedOut(t)
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "pr.txt"), "pr head\n")
	gitRun(t, src, "init", "-q", "--initial-branch=main")
	gitRun(t, src, "add", "pr.txt")
	gitRun(t, src, "commit", "-q", "-m", "pr head")
	gitRun(t, f.instance, "clone", "-q", "--bare", src, "pr-clone")
	gitRun(t, filepath.Join(f.instance, "pr-clone"), "remote", "remove", "origin")

	p := f.policy(t)
	p.NotWork = []string{"pr-clone"}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind != Keep || !keptNaming(v, "pr-clone") {
		t.Fatalf("verdict %s %+v; want a keep naming the bare pr-clone", v.Kind, v.Checks)
	}
}
