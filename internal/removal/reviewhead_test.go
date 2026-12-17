package removal

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// reviewClone gives the fixture's instance a review clone the way niwa watch
// makes one: pr-clone, fetched at depth 1 from the remote's main with no
// remote configured, its HEAD detached at the fetched commit. The remote's
// main gets a second commit first, so the fetched head has a parent the
// shallow fetch leaves out. It returns the fetched head.
func reviewClone(t *testing.T, f fixture) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	gitRun(t, filepath.Dir(work), "clone", "-q", "-b", "main", f.remoteURL, work)
	commitFile(t, work, "second.txt", "two\n", "second")
	gitRun(t, work, "push", "-q", "origin", "main")
	dir := filepath.Join(f.instance, "pr-clone")
	gitRun(t, f.instance, "init", "-q", dir)
	gitRun(t, dir, "fetch", "-q", "--depth", "1", f.remoteURL, "main")
	gitRun(t, dir, "checkout", "-q", "--detach", "FETCH_HEAD")
	return strings.TrimSpace(gitOut(t, dir, "rev-parse", "HEAD"))
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func reviewUnit(f fixture, heads ...string) Unit {
	u := f.unit()
	for _, h := range heads {
		u.ReviewHeads = append(u.ReviewHeads, ReviewHead{Repo: "pr-clone", Commit: h})
	}
	return u
}

func TestReviewHeadHoldsAnUntouchedReviewClone(t *testing.T) {
	f := newFixture(t)
	head := reviewClone(t, f)
	v := Evaluate(context.Background(), reviewUnit(f, head), f.policy(t))
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the untouched review clone removed", v.Kind, v.Checks)
	}
}

func TestReviewCloneWithNoRecordedHeadKeeps(t *testing.T) {
	f := newFixture(t)
	reviewClone(t, f)
	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	keepWith(t, v, "pr-clone: ", "no clone URL for this repository")
}

func TestReviewHeadKeepsAReviewersCommitAndNamesIt(t *testing.T) {
	f := newFixture(t)
	head := reviewClone(t, f)
	dir := filepath.Join(f.instance, "pr-clone")
	mine := commitFile(t, dir, "review.txt", "mine\n", "reviewer's commit")
	v := Evaluate(context.Background(), reviewUnit(f, head), f.policy(t))
	keepWith(t, v, "pr-clone: ", "commits after the recorded pull-request head", mine)
	noKeepWith(t, v, "no clone URL")
}

func TestReviewHeadHoldsACloneAtAnEarlierRecordedHead(t *testing.T) {
	f := newFixture(t)
	first := reviewClone(t, f)
	// The pull request was force-pushed after this clone was fetched: the
	// record holds both heads, the clone only the first.
	later := strings.Repeat("ab", 20)
	v := Evaluate(context.Background(), reviewUnit(f, later, first), f.policy(t))
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the clone at the earlier head removed", v.Kind, v.Checks)
	}
}

func TestReviewHeadKeepsALocalTag(t *testing.T) {
	f := newFixture(t)
	head := reviewClone(t, f)
	gitRun(t, filepath.Join(f.instance, "pr-clone"), "tag", "v9")
	v := Evaluate(context.Background(), reviewUnit(f, head), f.policy(t))
	keepWith(t, v, "pr-clone: ", "local tags no proof remote lists", "tag v9")
}

func TestReviewHeadUnreadableRecordKeeps(t *testing.T) {
	f := newFixture(t)
	head := reviewClone(t, f)
	u := reviewUnit(f, head)
	u.ReviewHeadsErr = "the review-head record can't be read: its mode is 644, not 600"
	v := Evaluate(context.Background(), u, f.policy(t))
	keepWith(t, v, "the review-head record can't be read", "mode is 644")
}

// The session under review can write the clone's git state. None of it is in
// effect in the rule's store, so its commit never reads as the pull
// request's.
func TestReviewHeadIgnoresTheClonesReplaceRefsAndShallowFile(t *testing.T) {
	f := newFixture(t)
	head := reviewClone(t, f)
	dir := filepath.Join(f.instance, "pr-clone")
	mine := commitFile(t, dir, "review.txt", "mine\n", "reviewer's commit")
	// Make the reviewer's commit read as the recorded head through a
	// replace ref, and mark it shallow so the clone shows no parent for it.
	gitRun(t, dir, "replace", mine, head)
	shallow := filepath.Join(dir, ".git", "shallow")
	old, err := os.ReadFile(shallow)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shallow, append(old, []byte(mine+"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	v := Evaluate(context.Background(), reviewUnit(f, head), f.policy(t))
	keepWith(t, v, "pr-clone: ", mine)
}

// The head's parent, which a deeper fetch brought into the clone, is the
// pull request's history: it holds, as the head does.
func TestReviewHeadHoldsTheHeadsParentOnceFetched(t *testing.T) {
	f := newFixture(t)
	head := reviewClone(t, f)
	dir := filepath.Join(f.instance, "pr-clone")
	gitRun(t, dir, "fetch", "-q", "--deepen", "1", f.remoteURL, "main")
	parent := strings.TrimSpace(gitOut(t, dir, "rev-parse", head+"^"))
	gitRun(t, dir, "branch", "below", parent)
	v := Evaluate(context.Background(), reviewUnit(f, head), f.policy(t))
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the head's parent held", v.Kind, v.Checks)
	}
}

// A commit the head's history, cut at the head by the shallow fetch,
// doesn't reach keeps and is named.
func TestReviewHeadKeepsACommitOnAnUnrelatedRoot(t *testing.T) {
	f := newFixture(t)
	head := reviewClone(t, f)
	dir := filepath.Join(f.instance, "pr-clone")
	gitRun(t, dir, "checkout", "-q", "--orphan", "other")
	mine := commitFile(t, dir, "other.txt", "o\n", "unrelated")
	v := Evaluate(context.Background(), reviewUnit(f, head), f.policy(t))
	keepWith(t, v, "pr-clone: ", "branch other at "+mine)
}

// The clone's object store is the session's to write: an object planted
// under the recorded head's id, holding the reviewer's own commit, must not
// read as the pull request's. The rule reads every ref in its own store,
// where the object's id is its content's.
func TestReviewHeadRefusesAForgedObjectUnderTheHeadsID(t *testing.T) {
	f := newFixture(t)
	head := reviewClone(t, f)
	dir := filepath.Join(f.instance, "pr-clone")
	gitRun(t, dir, "checkout", "-q", "--orphan", "mine")
	mine := commitFile(t, dir, "mine.txt", "mine\n", "reviewer's commit")
	body := gitOut(t, dir, "cat-file", "commit", mine)
	// Drop the fetched pack, so the head's id is found only as the forged
	// loose object, and put the reviewer's commit there.
	packs, err := filepath.Glob(filepath.Join(dir, ".git", "objects", "pack", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packs {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	fmt.Fprintf(zw, "commit %d\x00%s", len(body), body)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	obj := filepath.Join(dir, ".git", "objects", head[:2], head[2:])
	if err := os.Remove(obj); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(obj), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(obj, z.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
	// git won't point a ref at an object whose hash doesn't match, so the
	// ref is written as a session could write it, straight to the file.
	if err := os.WriteFile(filepath.Join(dir, ".git", "refs", "heads", "mine"), []byte(head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v := Evaluate(context.Background(), reviewUnit(f, head), f.policy(t))
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want keep: the forged object isn't the pull request's", v.Kind, v.Checks)
	}
	t.Logf("checks: %+v", v.Checks)
}

// reviewCloneAt is reviewClone at rel, below the instance's top level.
func reviewCloneAt(t *testing.T, f fixture, rel string) string {
	t.Helper()
	dir := filepath.Join(f.instance, rel)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.instance, "init", "-q", dir)
	gitRun(t, dir, "fetch", "-q", "--depth", "1", f.remoteURL, "main")
	gitRun(t, dir, "checkout", "-q", "--detach", "FETCH_HEAD")
	return strings.TrimSpace(gitOut(t, dir, "rev-parse", "HEAD"))
}

func keptEvidence(v Verdict) string {
	var b strings.Builder
	for _, c := range v.Checks {
		b.WriteString(c.Evidence + "\n")
	}
	return b.String()
}

// A recorded head covers the top-level pr-clone only. A clone at
// sub/pr-clone is an ordinary repository: the record for "pr-clone" doesn't
// vouch for it, and with no clone URL it keeps, named by its path.
func TestReviewHeadDoesNotVouchForACloneBelowTheTopLevel(t *testing.T) {
	f := newFixture(t)
	head := reviewCloneAt(t, f, filepath.Join("sub", "pr-clone"))
	v := Evaluate(context.Background(), reviewUnit(f, head), f.policy(t))
	if v.Kind != Keep || !strings.Contains(keptEvidence(v), "sub/pr-clone") {
		t.Fatalf("verdict %s %+v; want a keep naming sub/pr-clone", v.Kind, v.Checks)
	}
}

// A review clone whose configuration names a program keeps, even with its
// head the recorded one.
func TestReviewHeadKeepsACloneWhoseConfigurationNamesAProgram(t *testing.T) {
	f := newFixture(t)
	head := reviewClone(t, f)
	gitRun(t, filepath.Join(f.instance, "pr-clone"), "config", "core.fsmonitor", "/bin/true")
	v := Evaluate(context.Background(), reviewUnit(f, head), f.policy(t))
	if v.Kind != Keep || !strings.Contains(keptEvidence(v), "fsmonitor") {
		t.Fatalf("verdict %s %+v; want a keep naming pr-clone's fsmonitor setting", v.Kind, v.Checks)
	}
}

// A bare repository at the review clone's path keeps when it holds anything
// past the recorded head, and when no head is recorded. (One holding only the
// recorded head is removed today, as a work-tree clone holding only it is.)
func TestReviewHeadKeepsABareRepositoryAtTheClonesPath(t *testing.T) {
	f := newFixture(t)
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "pr.txt"), "pr head\n")
	gitRun(t, src, "init", "-q", "--initial-branch=main")
	gitRun(t, src, "add", "pr.txt")
	gitRun(t, src, "commit", "-q", "-m", "pr head")
	head := strings.TrimSpace(gitOut(t, src, "rev-parse", "HEAD"))
	commitFile(t, src, "mine.txt", "mine\n", "reviewer commit")
	gitRun(t, f.instance, "clone", "-q", "--bare", src, "pr-clone")
	gitRun(t, filepath.Join(f.instance, "pr-clone"), "remote", "remove", "origin")

	for name, u := range map[string]Unit{"recorded head": reviewUnit(f, head), "no recorded head": f.unit()} {
		v := Evaluate(context.Background(), u, f.policy(t))
		if v.Kind != Keep || !strings.Contains(keptEvidence(v), "pr-clone") {
			t.Fatalf("%s: verdict %s %+v; want a keep naming the bare pr-clone", name, v.Kind, v.Checks)
		}
	}
}
