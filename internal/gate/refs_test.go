package gate

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

const testSHA = "0123456789abcdef0123456789abcdef01234567\n"

// refOps resolves one bare-name push of name run in dir.
func refOps(name, dir string) []shellops.Operation {
	return ResolveRefs([]shellops.RefTarget{{Name: name, Remote: "origin", Dir: dir}})
}

func wantRef(t *testing.T, label string, ops []shellops.Operation, want shellops.Kind) {
	t.Helper()
	switch {
	case want == "":
		if len(ops) != 0 {
			t.Errorf("%s: %+v, want a branch push (nothing)", label, ops)
		}
	case len(ops) != 1 || ops[0].Kind != want:
		t.Errorf("%s: %+v, want one %s", label, ops, want)
	case want == shellops.Unresolved:
		if ops[0].Reason != ReasonRef || !reflect.DeepEqual(ops[0].CouldBe, []shellops.Kind{shellops.ProtectedPush, shellops.TagPush}) {
			t.Errorf("%s: reason %q could be %v, want ref with protected-push,tag-push", label, ops[0].Reason, ops[0].CouldBe)
		}
	}
}

// TestResolveRefsLooseAndPacked: a name under refs/tags/, loose or packed, is
// tag-push; a name only under refs/heads/ is a branch push; a name under
// both is read as the tag; HEAD is a branch push; a name under neither, an
// invalid name, a non-literal name and a directory outside any repository
// are unresolved, could be tag-push or protected-push. The repository is
// found from a subdirectory.
func TestResolveRefsLooseAndPacked(t *testing.T) {
	repo := t.TempDir()
	git := filepath.Join(repo, ".git")
	writeFile(t, filepath.Join(git, "refs", "tags", "v1.2.3"), testSHA)
	writeFile(t, filepath.Join(git, "refs", "heads", "feat"), testSHA)
	writeFile(t, filepath.Join(git, "refs", "heads", "team", "topic"), testSHA)
	writeFile(t, filepath.Join(git, "refs", "tags", "both"), testSHA)
	writeFile(t, filepath.Join(git, "refs", "heads", "both"), testSHA)
	writeFile(t, filepath.Join(git, "packed-refs"), "# pack-refs with: peeled fully-peeled sorted\n"+
		"0123456789abcdef0123456789abcdef01234567 refs/heads/packed-branch\n"+
		"0123456789abcdef0123456789abcdef01234567 refs/tags/v2.0.0\n"+
		"^89abcdef0123456789abcdef0123456789abcdef\n")
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, dir string
		want      shellops.Kind
	}{
		{"v1.2.3", repo, shellops.TagPush},
		{"v1.2.3", sub, shellops.TagPush},
		{"tags/v1.2.3", repo, shellops.TagPush},
		{"v2.0.0", repo, shellops.TagPush},
		{"both", repo, shellops.TagPush},
		{"feat", repo, ""},
		{"heads/feat", repo, ""},
		{"team/topic", sub, ""},
		{"packed-branch", repo, ""},
		{"HEAD", repo, ""},
		{"nosuch", repo, shellops.Unresolved},
		{"../tags/v1.2.3", repo, shellops.Unresolved},
		{"v1.2.3.lock", repo, shellops.Unresolved},
		{"a b", repo, shellops.Unresolved},
		{shellops.NonLiteral, repo, shellops.Unresolved},
		{"v1.2.3", "", shellops.Unresolved},
		{"v1.2.3", "relative/dir", shellops.Unresolved},
		{"v1.2.3", t.TempDir(), shellops.Unresolved},
	} {
		wantRef(t, tc.name+" in "+tc.dir, refOps(tc.name, tc.dir), tc.want)
	}

	// packed-refs that can't be read leaves a loose tag a tag, but no
	// longer lets a loose branch settle as only a branch.
	bad := t.TempDir()
	writeFile(t, filepath.Join(bad, ".git", "refs", "tags", "t1"), testSHA)
	writeFile(t, filepath.Join(bad, ".git", "refs", "heads", "b1"), testSHA)
	if err := os.MkdirAll(filepath.Join(bad, ".git", "packed-refs"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantRef(t, "loose tag, unreadable packed-refs", refOps("t1", bad), shellops.TagPush)
	wantRef(t, "loose branch, unreadable packed-refs", refOps("b1", bad), shellops.Unresolved)
}

// TestResolveRefsResolvedOnly: a target marked ResolvedOnly still gives
// tag-push for a name that is a tag, and nothing where another target is
// unresolved. Beside an unmarked target of the same name, the unmarked one
// still counts.
func TestResolveRefsResolvedOnly(t *testing.T) {
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, ".git", "refs", "tags", "v1"), testSHA)
	marked := func(name, dir string) shellops.RefTarget {
		return shellops.RefTarget{Name: name, Remote: "origin", Dir: dir, ResolvedOnly: true}
	}
	wantRef(t, "a tag", ResolveRefs([]shellops.RefTarget{marked("v1", repo)}), shellops.TagPush)
	wantRef(t, "an unknown name", ResolveRefs([]shellops.RefTarget{marked("nosuch", repo)}), "")
	wantRef(t, "outside a repository", ResolveRefs([]shellops.RefTarget{marked("v1", t.TempDir())}), "")
	plain := marked("nosuch", repo)
	plain.ResolvedOnly = false
	wantRef(t, "an unknown name, both", ResolveRefs([]shellops.RefTarget{marked("nosuch", repo), plain}), shellops.Unresolved)
}

// TestResolveRefsGitdirFile: a checkout whose .git is a gitdir: file (a
// linked worktree) reads refs from the common directory its commondir names.
func TestResolveRefsGitdirFile(t *testing.T) {
	base := t.TempDir()
	common := filepath.Join(base, "main", ".git")
	writeFile(t, filepath.Join(common, "refs", "tags", "wt-tag"), testSHA)
	writeFile(t, filepath.Join(common, "refs", "heads", "wt-branch"), testSHA)
	wtGit := filepath.Join(common, "worktrees", "wt")
	writeFile(t, filepath.Join(wtGit, "commondir"), "../..\n")
	writeFile(t, filepath.Join(wtGit, "HEAD"), "ref: refs/heads/wt-branch\n")
	wt := filepath.Join(base, "wt")
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+wtGit+"\n")

	wantRef(t, "tag from a worktree", refOps("wt-tag", wt), shellops.TagPush)
	wantRef(t, "branch from a worktree", refOps("wt-branch", wt), "")
	wantRef(t, "unknown from a worktree", refOps("nosuch", wt), shellops.Unresolved)

	// A relative gitdir resolves against the checkout.
	rel := filepath.Join(base, "rel")
	writeFile(t, filepath.Join(rel, ".git"), "gitdir: ../main/.git/worktrees/wt\n")
	wantRef(t, "tag through a relative gitdir", refOps("wt-tag", rel), shellops.TagPush)

	// A .git file that isn't a gitdir: pointer can't be read.
	odd := filepath.Join(base, "odd")
	writeFile(t, filepath.Join(odd, ".git"), "not a pointer\n")
	wantRef(t, "malformed .git file", refOps("wt-tag", odd), shellops.Unresolved)
}

// TestResolveRefsClassifiedTagPush: AC 8's route end to end. git push origin
// v1.2.3, classified in a repository holding a loose refs/tags/v1.2.3, is
// tag-push; the same command where v1.2.3 is a branch is a branch push.
func TestResolveRefsClassifiedTagPush(t *testing.T) {
	tagRepo := t.TempDir()
	writeFile(t, filepath.Join(tagRepo, ".git", "refs", "tags", "v1.2.3"), testSHA)
	in := classifyIn("git push origin v1.2.3", Floor(), tagRepo)
	if ks := toolKinds(in.Operations); len(ks) != 1 || ks[0] != shellops.TagPush {
		t.Errorf("git push origin v1.2.3 with the tag: kinds %v, want tag-push", ks)
	}
	branchOnly := t.TempDir()
	writeFile(t, filepath.Join(branchOnly, ".git", "refs", "heads", "v1.2.3"), testSHA)
	in = classifyIn("git push origin v1.2.3", Floor(), branchOnly)
	if len(in.Operations) != 0 {
		t.Errorf("git push origin v1.2.3 with a branch: %+v, want nothing", in.Operations)
	}
}
