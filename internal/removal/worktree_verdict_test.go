package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// EvaluateWorktree judges one linked worktree, its own repository read
// narrowed to it. Every repository and worktree here is under t.TempDir().

// emptyWorktreeFixture is the worktree fixture with its untracked deep
// directory gone, so the worktree holds only what its branch checked out.
func emptyWorktreeFixture(t *testing.T) wtFixture {
	t.Helper()
	f := newWorktreeFixture(t)
	if err := os.RemoveAll(filepath.Join(f.wt, "deep")); err != nil {
		t.Fatal(err)
	}
	return f
}

func evalWorktree(t *testing.T, f wtFixture, q WorktreeQuery, p Policy) (*SweptWorktree, Verdict) {
	t.Helper()
	e := worktreeEnv(t, f)
	if q.Instance == "" {
		q.Instance = f.instance
	}
	if q.WorkTree == "" {
		q.WorkTree = f.wt
	}
	if q.Branch == "" {
		q.Branch = "wt-branch"
	}
	return e.EvaluateWorktree(context.Background(), q, p)
}

func wantReap(t *testing.T, s *SweptWorktree, v Verdict) {
	t.Helper()
	if v.Kind != Reap || s == nil {
		t.Fatalf("verdict %v with checks %+v; want reap with a swept worktree", v.Kind, v.Checks)
	}
}

// wantKeep checks the verdict keeps with a repository check whose evidence
// names every want.
func wantKeep(t *testing.T, s *SweptWorktree, v Verdict, want ...string) {
	t.Helper()
	if v.Kind == Reap || s != nil {
		t.Fatalf("verdict reaps; want a keep naming %q", want)
	}
	var all []string
	for _, c := range v.Checks {
		if c.Name != CheckRepository {
			t.Errorf("check %q; want only repository checks", c.Name)
		}
		all = append(all, c.Evidence)
	}
	joined := strings.Join(all, "\n")
	for _, w := range want {
		if !strings.Contains(joined, w) {
			t.Errorf("evidence %q does not name %q", joined, w)
		}
	}
}

func TestEvaluateWorktree_ReapsAWorktreeWithNothingOfItsOwn(t *testing.T) {
	f := emptyWorktreeFixture(t)
	// The clone has no remote: its main branch and the worktree branch's
	// commit are unpushed, and neither is this worktree's to judge.
	s, v := evalWorktree(t, f, WorktreeQuery{}, Policy{})
	wantReap(t, s, v)
}

func TestEvaluateWorktree_KeepsUntrackedAndModifiedFiles(t *testing.T) {
	t.Run("untracked", func(t *testing.T) {
		f := newWorktreeFixture(t)
		s, v := evalWorktree(t, f, WorktreeQuery{}, Policy{})
		wantKeep(t, s, v, "untracked files", "deep/")
	})
	t.Run("modified", func(t *testing.T) {
		f := emptyWorktreeFixture(t)
		writeFile(t, filepath.Join(f.wt, "README"), "changed\n")
		s, v := evalWorktree(t, f, WorktreeQuery{}, Policy{})
		wantKeep(t, s, v, "modified tracked files", "README")
	})
}

func TestEvaluateWorktree_UniqueIgnoredFilesAndTheBaseline(t *testing.T) {
	setup := func(t *testing.T) wtFixture {
		f := emptyWorktreeFixture(t)
		writeFile(t, filepath.Join(f.clone, ".git", "info", "exclude"), "notes.secret\n.niwa/\n")
		writeFile(t, filepath.Join(f.wt, "notes.secret"), "mine\n")
		return f
	}
	unique := Policy{IgnoredUnique: true}
	t.Run("unique keeps", func(t *testing.T) {
		f := setup(t)
		s, v := evalWorktree(t, f, WorktreeQuery{}, unique)
		wantKeep(t, s, v, "notes.secret")
	})
	t.Run("the default lets it go", func(t *testing.T) {
		f := setup(t)
		s, v := evalWorktree(t, f, WorktreeQuery{}, Policy{})
		wantReap(t, s, v)
	})
	t.Run("a baseline match is niwa's", func(t *testing.T) {
		f := setup(t)
		base := func(rel string) bool { return rel == "notes.secret" }
		s, v := evalWorktree(t, f, WorktreeQuery{Baseline: base}, unique)
		wantReap(t, s, v)
	})
	t.Run("an ignored directory is expanded", func(t *testing.T) {
		f := emptyWorktreeFixture(t)
		writeFile(t, filepath.Join(f.clone, ".git", "info", "exclude"), ".niwa/\n")
		writeFile(t, filepath.Join(f.wt, ".niwa", "a", "setup.txt"), "x\n")
		base := func(rel string) bool { return rel == ".niwa/a/setup.txt" }
		s, v := evalWorktree(t, f, WorktreeQuery{Baseline: base}, unique)
		wantReap(t, s, v)
		writeFile(t, filepath.Join(f.wt, ".niwa", "a", "mine.txt"), "x\n")
		s, v = evalWorktree(t, f, WorktreeQuery{Baseline: base}, unique)
		wantKeep(t, s, v, ".niwa/")
	})
}

func TestEvaluateWorktree_ASiblingsWorkDoesNotKeep(t *testing.T) {
	f := emptyWorktreeFixture(t)
	sib := filepath.Join(f.instance, "sib")
	gitRun(t, f.clone, "worktree", "add", "-q", "--detach", sib)
	gitRun(t, sib, "commit", "-q", "--allow-empty", "-m", "sibling's own")
	writeFile(t, filepath.Join(f.clone, ".git", "info", "exclude"), "notes.secret\n")
	writeFile(t, filepath.Join(sib, "notes.secret"), "theirs\n")
	writeFile(t, filepath.Join(sib, "stashme.txt"), "x\n")
	gitRun(t, sib, "stash", "push", "-q", "-u", "-m", "sibling's stash")
	s, v := evalWorktree(t, f, WorktreeQuery{}, Policy{IgnoredUnique: true})
	wantReap(t, s, v)
}

func TestEvaluateWorktree_OnlyItsOwnStashKeeps(t *testing.T) {
	f := emptyWorktreeFixture(t)
	writeFile(t, filepath.Join(f.clone, "stashme.txt"), "x\n")
	gitRun(t, f.clone, "stash", "push", "-q", "-u", "-m", "the clone's")
	s, v := evalWorktree(t, f, WorktreeQuery{}, Policy{})
	wantReap(t, s, v)

	writeFile(t, filepath.Join(f.wt, "stashme.txt"), "x\n")
	gitRun(t, f.wt, "stash", "push", "-q", "-u", "-m", "the worktree's")
	s, v = evalWorktree(t, f, WorktreeQuery{}, Policy{})
	wantKeep(t, s, v, "stash@{0}")
}

func TestEvaluateWorktree_AConfigErrorKeeps(t *testing.T) {
	f := emptyWorktreeFixture(t)
	s, v := evalWorktree(t, f, WorktreeQuery{}, Policy{ConfigError: os.ErrInvalid})
	wantKeep(t, s, v, "configuration unreadable")
}

func TestEvaluateWorktree_ExpansionDoesNotFollowLinksAndStopsOnAnExpiredContext(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "theirs.txt"), "x\n")
	if err := os.MkdirAll(filepath.Join(root, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "d", "link")); err != nil {
		t.Fatal(err)
	}
	var asked []string
	gen := func(rel string) bool { asked = append(asked, rel); return true }
	if !expandGenerated(context.Background(), root, "d", gen) {
		t.Fatalf("expansion refused a directory holding one accepted link")
	}
	if len(asked) != 1 || asked[0] != "d/link" {
		t.Errorf("expansion asked about %q; want only d/link, the link itself", asked)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if expandGenerated(ctx, root, "d", gen) {
		t.Errorf("expansion under an expired context judged the directory generated")
	}
}

// detachedWorktreeFixture is the empty worktree with a bare remote holding main,
// the clone URL the policy names, and the worktree's HEAD detached at a new
// commit. The environment admits file remotes, so the held-ref proof runs.
func detachedWorktreeFixture(t *testing.T) (wtFixture, Policy, *Env) {
	t.Helper()
	f := emptyWorktreeFixture(t)
	bare := filepath.Join(filepath.Dir(f.instance), "app.git")
	gitRun(t, f.clone, "init", "-q", "--bare", "-b", "main", bare)
	gitRun(t, f.clone, "remote", "add", "origin", "file://"+bare)
	gitRun(t, f.clone, "push", "-q", "origin", "main")
	gitRun(t, f.wt, "checkout", "-q", "--detach")
	writeFile(t, filepath.Join(f.wt, "detached.txt"), "work\n")
	gitRun(t, f.wt, "add", "detached.txt")
	gitRun(t, f.wt, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "detached work")
	e := NewEnv(filepath.Dir(f.instance), t.TempDir(), os.Getenv("PATH"), WithFileRemotes())
	t.Cleanup(e.Close)
	p := Policy{CloneURL: func(string) (string, bool) { return "file://" + bare, true }}
	return f, p, e
}

func evalDetached(t *testing.T, f wtFixture, p Policy, e *Env) (*SweptWorktree, Verdict) {
	t.Helper()
	return e.EvaluateWorktree(context.Background(), WorktreeQuery{Instance: f.instance, WorkTree: f.wt, Branch: "wt-branch"}, p)
}

func TestEvaluateWorktree_ADetachedCommitNoRefReachesKeeps(t *testing.T) {
	f, p, e := detachedWorktreeFixture(t)
	s, v := evalDetached(t, f, p, e)
	wantKeep(t, s, v, "HEAD")
}

func TestEvaluateWorktree_ADetachedCommitARefReachesGoesWithoutTheProof(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(t *testing.T, f wtFixture, oid string)
	}{
		{"local branch", func(t *testing.T, f wtFixture, oid string) { gitRun(t, f.clone, "branch", "keeps-it", oid) }},
		{"tag", func(t *testing.T, f wtFixture, oid string) { gitRun(t, f.clone, "tag", "keeps-it", oid) }},
		{"remote-tracking ref", func(t *testing.T, f wtFixture, oid string) {
			gitRun(t, f.clone, "update-ref", "refs/remotes/origin/keeps-it", oid)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, e := detachedWorktreeFixture(t)
			tc.mark(t, f, strings.TrimSpace(gitRun(t, f.wt, "rev-parse", "HEAD")))
			// With no clone URL a judged HEAD would keep with "no clone URL
			// for this repository"; a HEAD a ref reaches is never judged, so
			// no proof remote is needed.
			s, v := evalDetached(t, f, Policy{}, e)
			wantReap(t, s, v)
		})
	}
}

// A clone whose remote URL was edited to another host is not the workspace's
// clone: the detached commit keeps without asking that host anything. The
// environment admits only file remotes, so a query to the edited URL would
// show as a failure of the proof, not as the unrecognized-remote keep.
func TestEvaluateWorktree_AnEditedRemoteURLKeepsWithoutAProofQuery(t *testing.T) {
	f, p, e := detachedWorktreeFixture(t)
	gitRun(t, f.clone, "remote", "set-url", "origin", "https://other.invalid/elsewhere/app.git")
	s, v := evalDetached(t, f, p, e)
	wantKeep(t, s, v, "remote not recognized")
}
