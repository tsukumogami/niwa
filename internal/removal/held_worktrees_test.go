package removal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// innerWorktrees adds a detached linked worktree of the clone inside the
// instance for each name, at the clone's main.
func innerWorktrees(t *testing.T, h heldFixture, names ...string) []string {
	t.Helper()
	var out []string
	for _, name := range names {
		wt := filepath.Join(h.instance, name)
		gitRun(t, h.clone, "worktree", "add", "-q", "--detach", wt, "main")
		out = append(out, wt)
	}
	return out
}

// judgingCalls are the calls that judge commits in the pass's scratch stores.
var judgingCalls = []string{"cat-file", "rev-list", "merge-base", "index-pack", "merge-tree"}

// The slow case: a clone with many refs and several inner worktrees, each of
// which lists every one of the clone's shared refs. The commits those refs
// name are judged once for the clone, so the worktrees add no read of a
// scratch store, and the verdict is the clone's own, named from each
// worktree as before.
func TestHeldJudgesSharedRefsOnceAcrossInnerWorktrees(t *testing.T) {
	h := contentHeldFixture(t)
	for i := 0; i < 12; i++ {
		// Held by ancestry, each at its own commit behind the remote's tip.
		commitFile(t, h.other, fmt.Sprintf("a%d.txt", i), "a\n", fmt.Sprintf("landed %d", i))
	}
	gitRun(t, h.other, "push", "-q", "origin", "main")
	gitRun(t, h.clone, "fetch", "-q", "origin")
	for i := 1; i <= 12; i++ {
		gitRun(t, h.clone, "branch", "-q", "--no-track", fmt.Sprintf("behind-%d", i), fmt.Sprintf("origin/main~%d", i))
	}

	count := func() (map[string]int, Verdict) {
		p := h.policy(t)
		calls := countingGit(t, p, false)
		v := Evaluate(context.Background(), h.unit(), p)
		out := map[string]int{}
		for _, sub := range judgingCalls {
			out[sub] = calls(sub)
		}
		return out, v
	}
	alone, _ := count()
	names := []string{"wt1", "wt2", "wt3", "wt4", "wt5"}
	innerWorktrees(t, h, names...)
	with, v := count()

	for _, sub := range judgingCalls {
		if alone[sub] == 0 {
			t.Fatalf("the clone alone started no %s call; the fixture doesn't exercise it", sub)
		}
		if with[sub] > alone[sub] {
			t.Errorf("a cost paid per worktree: with %d inner worktrees the check started %d %s calls, the clone alone %d; want the shared refs judged once",
				len(names), with[sub], sub, alone[sub])
		}
	}
	for _, rel := range append([]string{"tools/app"}, names...) {
		keepWith(t, v, rel+": ", "commits the clone URL does not show", "branch conflicting", "branch nobody-has", "branch edited-after")
	}
}

// What only one inner worktree holds still keeps the instance when its
// clone's shared refs are all held and judged once: a commit on its detached
// HEAD, one only its own refs/worktree/ ref reaches, a change it hasn't
// committed, a file git doesn't track, and an entry only its index holds.
func TestHeldWorkOfOneInnerWorktreeKeeps(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(t *testing.T, wt string)
		want []string
	}{
		{"a detached HEAD", func(t *testing.T, wt string) {
			commitFile(t, wt, "only.txt", "o\n", "only here")
		}, []string{"commits the clone URL does not show", "HEAD of worktree"}},
		{"its own ref", func(t *testing.T, wt string) {
			tip := commitFile(t, wt, "only.txt", "o\n", "only here")
			gitRun(t, wt, "update-ref", "refs/worktree/saved", tip)
			gitRun(t, wt, "checkout", "-q", "--detach", "main")
		}, []string{"wt2: commits the clone URL does not show", "refs/worktree/saved"}},
		{"a change not committed", func(t *testing.T, wt string) {
			writeFile(t, filepath.Join(wt, "README"), "edited\n")
		}, []string{"wt2: modified tracked files", "README"}},
		{"an untracked file", func(t *testing.T, wt string) {
			writeFile(t, filepath.Join(wt, "notes.txt"), "n\n")
		}, []string{"wt2: ", "notes.txt"}},
		{"a staged change", func(t *testing.T, wt string) {
			writeFile(t, filepath.Join(wt, "staged.txt"), "s\n")
			gitRun(t, wt, "add", "staged.txt")
		}, []string{"wt2: modified tracked files", "staged.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHeldFixture(t)
			gitRun(t, h.clone, "branch", "-q", "behind")
			commitFile(t, h.other, "more.txt", "m\n", "more")
			gitRun(t, h.other, "push", "-q", "origin", "main")
			wts := innerWorktrees(t, h, "wt1", "wt2", "wt3")
			if v := Evaluate(context.Background(), h.unit(), h.policy(t)); v.Kind != Reap {
				t.Fatalf("verdict %s %+v before the worktree holds anything; want reap", v.Kind, v.Checks)
			}
			tc.do(t, wts[1])
			v := Evaluate(context.Background(), h.unit(), h.policy(t))
			if v.Kind != Keep {
				t.Fatalf("verdict %s %+v; want the instance kept for wt2", v.Kind, v.Checks)
			}
			text := checksText(v)
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("the checks don't say %q:\n%s", want, text)
				}
			}
		})
	}
}

// A check that failed proves nothing, so the next repository of the same
// clone asks again rather than reading the failure as an answer, and the unit
// is kept. The clone and its worktree are read side by side, so either may be
// the one whose check fails.
func TestHeldFailedAnswerIsNotShared(t *testing.T) {
	h := newHeldFixture(t)
	gitRun(t, h.clone, "checkout", "-q", "-b", "squashed")
	commitFile(t, h.clone, "s.txt", "s\n", "squashed")
	gitRun(t, h.clone, "checkout", "-q", "main")
	commitFile(t, h.other, "s.txt", "s\n", "squash of squashed")
	gitRun(t, h.other, "push", "-q", "origin", "main")
	innerWorktrees(t, h, "wt1")
	if v := Evaluate(context.Background(), h.unit(), h.policy(t)); v.Kind != Reap {
		t.Fatalf("verdict %s %+v with a git that works; want reap", v.Kind, v.Checks)
	}

	p := h.policy(t)
	calls := countingGit(t, p, false)
	// The first pack of the unit's commits fails; every later one runs.
	counted := p.Env.Git
	dir := t.TempDir()
	flaky := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *' pack-objects '*) mkdir '" + filepath.Join(dir, "failed") + "' 2>/dev/null && exit 128;; esac\nexec '" + counted + "' \"$@\"\n"
	if err := os.WriteFile(flaky, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p.Env.Git = flaky
	v := Evaluate(context.Background(), h.unit(), p)
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want the unit kept for the check that failed", v.Kind, v.Checks)
	}
	if n := calls("index-pack"); n != 2 {
		t.Errorf("the unit's commits were brought into a store %d times; want 2, the second repository asking again after the first one's failure", n)
	}
	text := checksText(v)
	if clone, wt := strings.Contains(text, "tools/app: "), strings.Contains(text, "wt1: "); clone == wt {
		t.Errorf("the failure is named in the clone: %v, in its worktree: %v; want only the one whose check failed:\n%s", clone, wt, text)
	}
}

// A read-only scan's merge-tree writes loose objects only into the pass's
// scratch copy, and as cheaply as git can; the pass's end removes them. A
// scan that acts, which writes into the repository itself, keeps the
// repository's own way of writing.
func TestReadOnlyScan_CheapWritesStayInTheScratchCopy(t *testing.T) {
	h := newHeldFixture(t)
	gitRun(t, h.clone, "checkout", "-q", "-b", "side")
	commitFile(t, h.clone, "side.txt", "s\n", "side")
	gitRun(t, h.clone, "checkout", "-q", "main")
	commitFile(t, h.clone, "main.txt", "m\n", "main moves")
	before := snapshot(t, filepath.Join(h.clone, ".git"))

	p := h.policy(t)
	p.Env.EnableReadOnlyScan()
	cmd, err := p.Env.ScanCommand(context.Background(), h.clone, nil, "merge-tree", "--write-tree", "main", "side")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, " ")
	for _, want := range []string{"-c core.looseCompression=0", "-c core.createObject=rename"} {
		if !strings.Contains(args, want) {
			t.Errorf("the read-only merge-tree lacks %q: %s", want, args)
		}
	}
	var objects string
	for _, kv := range cmd.Env {
		if dir, ok := strings.CutPrefix(kv, "GIT_OBJECT_DIRECTORY="); ok {
			objects = dir
		}
	}
	if !within(objects, p.Env.Scratch.Dir) {
		t.Fatalf("the read-only merge-tree writes to %q, not under the pass's scratch directory", objects)
	}
	out, err := run(context.Background(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSpace(string(out))
	if _, err := os.Stat(filepath.Join(objects, tree[:2], tree[2:])); err != nil {
		t.Errorf("the merged tree isn't in the scratch copy: %v", err)
	}
	if after := snapshot(t, filepath.Join(h.clone, ".git")); after != before {
		t.Error("the read-only merge-tree changed the clone's .git")
	}
	p.Env.Close()
	if _, err := os.Stat(objects); !os.IsNotExist(err) {
		t.Errorf("the scratch copy is left after the pass: %v", err)
	}

	acting := h.policy(t)
	cmd, err = acting.Env.ScanCommand(context.Background(), h.clone, nil, "merge-tree", "--write-tree", "main", "side")
	if err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(cmd.Args, " "); strings.Contains(args, "looseCompression") || strings.Contains(args, "createObject") {
		t.Errorf("an acting scan's merge-tree changes how the repository writes objects: %s", args)
	}
}

// What a commit was found to be against one set of proof remotes' refs says
// nothing against another, and a run that was cut short records nothing.
func TestHeldCommits_AnswersAreKeyedByWhatTheRemotesList(t *testing.T) {
	h := newHeldFixture(t)
	p := h.policy(t)
	commit := strings.Repeat("a", 40)
	listing := func(url, oid string) []proofAnswer {
		return []proofAnswer{{pr: proofRemote{url: url}, refs: []lsRef{{OID: oid, Name: "refs/heads/main"}}, tips: map[string]bool{oid: true}}}
	}
	tip, moved := strings.Repeat("b", 40), strings.Repeat("c", 40)
	known := listing("https://example.com/a.git", tip)
	var shares heldShares
	target := repoTarget{shared: shares.of("/clone/.git")}
	target.shared.byAnswers[answersKey(known)] = map[string]bool{commit: true}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if held, errs := p.Env.heldCommits(ctx, target, callOpts{}, known, []string{commit}); !held[commit] || len(errs) != 0 {
		t.Errorf("the recorded answer wasn't used: held %v, errors %q", held, errs)
	}
	for name, other := range map[string][]proofAnswer{
		"another remote": listing("https://example.com/b.git", tip),
		"a moved ref":    listing("https://example.com/a.git", moved),
	} {
		if held, _ := p.Env.heldCommits(ctx, target, callOpts{}, other, []string{commit}); held[commit] {
			t.Errorf("%s: a commit held against one listing was read as held against this one", name)
		}
	}
	if n := len(target.shared.byAnswers); n != 1 {
		t.Errorf("%d listings have recorded answers; want 1, since every other run was cut short", n)
	}
}
