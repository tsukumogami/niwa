package removal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tipsFixture is a store holding a commit c and n tips, of which the ones
// at reach have c as an ancestor and the rest don't.
type tipsFixture struct {
	st   *store
	c    string
	tips []string
}

func newTipsFixture(t *testing.T, n int, reach ...int) tipsFixture {
	t.Helper()
	h := newHeldFixture(t)
	p := h.policy(t)
	base := gitRun(t, h.other, "rev-parse", "HEAD")
	tree := gitRun(t, h.other, "rev-parse", "HEAD^{tree}")
	c := gitRun(t, h.other, "commit-tree", tree, "-p", base, "-m", "c")
	reaches := map[int]bool{}
	for _, i := range reach {
		reaches[i] = true
	}
	var tips, refspecs []string
	for i := 0; i < n; i++ {
		parent := base
		if reaches[i] {
			parent = c
		}
		tip := gitRun(t, h.other, "commit-tree", tree, "-p", parent, "-m", fmt.Sprintf("tip %d", i))
		tips = append(tips, tip)
		refspecs = append(refspecs, fmt.Sprintf("%s:refs/heads/tip-%d", tip, i))
	}
	refspecs = append(refspecs, c+":refs/heads/c")
	gitRun(t, h.other, append([]string{"push", "-q", h.remoteURL}, refspecs...)...)
	st, err := p.Env.newStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.remove() })
	if err := st.fetch(context.Background(), h.remoteURL, append([]string{c}, tips...)); err != nil {
		t.Fatal(err)
	}
	return tipsFixture{st: st, c: c, tips: tips}
}

// linearFirst is the first tip that reaches c, found by asking merge-base of
// each in turn: -1 when none does.
func (f tipsFixture) linearFirst(t *testing.T) int {
	t.Helper()
	for i, tip := range f.tips {
		code, err := f.st.exitOf(context.Background(), "merge-base", "--is-ancestor", f.c, tip)
		if err != nil {
			t.Fatal(err)
		}
		if code == 0 {
			return i
		}
	}
	return -1
}

// The search for the tip that reaches a commit finds the same tip the
// linear scan finds, and gives the same answer, when no tip reaches it, the
// first does, one in the middle does, or only the last one does, however many
// tips there are.
func TestHeldTipSearchMatchesTheLinearScan(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a store per case")
	}
	cases := []struct {
		name  string
		n     int
		reach []int
	}{
		{"no tip", 64, nil},
		{"the first tip", 64, []int{0}},
		{"the last of 64", 64, []int{63}},
		{"a tip in the middle", 64, []int{37, 50}},
		{"the last of 70", 70, []int{69}},
		{"no tip of 70", 70, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTipsFixture(t, tc.n, tc.reach...)
			want := f.linearFirst(t)
			got, err := f.st.isAncestorOfSome(context.Background(), f.c, f.tips)
			if err != nil {
				t.Fatal(err)
			}
			if got != (want >= 0) {
				t.Fatalf("isAncestorOfSome = %t, the linear scan's first tip is %d", got, want)
			}
			if want <= 0 {
				return
			}
			first, err := f.st.firstReaching(context.Background(), f.c, f.tips, 1)
			if err != nil {
				t.Fatal(err)
			}
			if first != want {
				t.Fatalf("the search found tip %d, the linear scan tip %d", first, want)
			}
		})
	}
}

// The search asks far fewer git calls than one per tip, and only a few more
// when there are several times as many tips.
func TestHeldTipSearchAsksFewGitCalls(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a store per case")
	}
	for _, tc := range []struct{ tips, most int }{{64, 16}, {200, 20}} {
		t.Run(fmt.Sprintf("%d tips", tc.tips), func(t *testing.T) {
			f := newTipsFixture(t, tc.tips, tc.tips-1)
			calls := 0
			f.st.e.observe = func(_ repoDirs, args []string) {
				for _, a := range args {
					if a == "merge-base" || a == "rev-list" {
						calls++
						break
					}
				}
			}
			ok, err := f.st.isAncestorOfSome(context.Background(), f.c, f.tips)
			if err != nil || !ok {
				t.Fatalf("isAncestorOfSome = %t, %v; want the last tip to reach it", ok, err)
			}
			if calls > tc.most {
				t.Fatalf("%d merge-base and rev-list calls for %d tips; want a search, not a scan", calls, tc.tips)
			}
		})
	}
}

// manyBranches is a clone of a remote with 70 more branches, on a branch the
// clone pushed that the remote lists after all of them. No other branch
// reaches the branch's commit, and main doesn't hold its change by content.
func manyBranches(t *testing.T) heldFixture {
	t.Helper()
	h := newHeldFixture(t)
	base := gitRun(t, h.other, "rev-parse", "HEAD")
	tree := gitRun(t, h.other, "rev-parse", "HEAD^{tree}")
	push := []string{"push", "-q", "origin"}
	for i := 0; i < 70; i++ {
		tip := gitRun(t, h.other, "commit-tree", tree, "-p", base, "-m", fmt.Sprintf("work %d", i))
		push = append(push, fmt.Sprintf("%s:refs/heads/work-%02d", tip, i))
	}
	gitRun(t, h.other, push...)
	gitRun(t, h.clone, "checkout", "-q", "-b", "zz-last")
	commitFile(t, h.clone, "last.txt", "l\n", "work on the last branch")
	gitRun(t, h.clone, "push", "-q", "-u", "origin", "zz-last")
	gitRun(t, h.other, "fetch", "-q", "origin")
	gitRun(t, h.other, "checkout", "-q", "zz-last")
	return h
}

// A commit only the last of more than 64 branches reaches is held. With as
// many branches, one that no branch reaches still keeps the instance: work
// that was never pushed, and work the branch it was pushed to no longer has.
func TestHeldAsksEveryBranchTheRemoteLists(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a remote with 70 branches per case")
	}
	t.Run("the last branch reaches it", func(t *testing.T) {
		h := manyBranches(t)
		commitFile(t, h.other, "more.txt", "m\n", "the branch moves on")
		gitRun(t, h.other, "push", "-q", "origin", "zz-last")
		v := Evaluate(context.Background(), h.unit(), h.policy(t))
		if v.Kind != Reap {
			t.Fatalf("verdict %s %+v when only a later tip reaches the commit; want it held", v.Kind, v.Checks)
		}
	})
	t.Run("never pushed", func(t *testing.T) {
		h := manyBranches(t)
		commitFile(t, h.other, "more.txt", "m\n", "the branch moves on")
		gitRun(t, h.other, "push", "-q", "origin", "zz-last")
		commitFile(t, h.clone, "mine.txt", "m\n", "never pushed")
		v := Evaluate(context.Background(), h.unit(), h.policy(t))
		keepWith(t, v, "commits the clone URL does not show", "branch zz-last")
	})
	t.Run("the last branch was rewritten", func(t *testing.T) {
		h := manyBranches(t)
		gitRun(t, h.other, "reset", "-q", "--hard", "origin/main")
		commitFile(t, h.other, "more.txt", "m\n", "other work under the same name")
		gitRun(t, h.other, "push", "-q", "--force", "origin", "zz-last")
		v := Evaluate(context.Background(), h.unit(), h.policy(t))
		keepWith(t, v, "commits the clone URL does not show", "branch zz-last")
	})
}

// When merge-base contradicts rev-list, the tips are asked one by one, and
// only the first maxConfirmTips of them. Running into that bound is an error
// that names it, never an answer either way.
func TestHeldOneByOneConfirmationSaysWhenItStops(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a store per case")
	}
	ctx := context.Background()
	past := newTipsFixture(t, maxConfirmTips+6, maxConfirmTips+5)
	want := fmt.Sprintf("only the first %d of %d", maxConfirmTips, maxConfirmTips+6)
	if ok, err := past.st.confirmEach(ctx, past.c, past.tips); ok || err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("confirmEach = %t, %v past the bound; want an error saying %q", ok, err, want)
	}

	within := newTipsFixture(t, maxConfirmTips+6, maxConfirmTips-1)
	if ok, err := within.st.confirmEach(ctx, within.c, within.tips); !ok || err != nil {
		t.Errorf("confirmEach = %t, %v for the last tip within the bound; want it held", ok, err)
	}
	if ok, err := within.st.confirmEach(ctx, within.c, within.tips[:maxConfirmTips-1]); ok || err != nil {
		t.Errorf("confirmEach = %t, %v when every tip was asked and none reaches it; want unheld and no error", ok, err)
	}

	// The whole question, with a git whose merge-base always says no.
	git := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\ncase \" $* \" in *' merge-base --is-ancestor '*) exit 1;; esac\nexec '" + past.st.e.Git + "' \"$@\"\n"
	if err := os.WriteFile(git, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	past.st.e.Git = git
	if ok, err := past.st.isAncestorOfSome(ctx, past.c, past.tips); ok || err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("isAncestorOfSome = %t, %v with a merge-base that never agrees; want an error saying %q", ok, err, want)
	}
}

// A verdict names the check during which its context ended, and none when
// the context outlived every check.
func TestEvaluateNamesTheCheckThatRanOutOfTime(t *testing.T) {
	f := newFixture(t)
	if v := Evaluate(context.Background(), f.unit(), f.policy(t)); v.OutOfTime != "" {
		t.Fatalf("OutOfTime = %q on a context that never ended", v.OutOfTime)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v := Evaluate(ctx, f.unit(), f.policy(t))
	if v.OutOfTime != CheckLiveness {
		t.Fatalf("OutOfTime = %q on an ended context; want the first check, %s", v.OutOfTime, CheckLiveness)
	}
	if v.Kind == Reap {
		t.Fatal("a unit judged on an ended context was let go")
	}
}
