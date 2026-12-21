package removal

import (
	"context"
	"fmt"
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

// linearFirst is the first of the first maxConfirmTips tips that reaches c,
// found by asking merge-base of each in turn, as the check did before the
// search: -1 when none does.
func (f tipsFixture) linearFirst(t *testing.T) int {
	t.Helper()
	for i, tip := range f.tips {
		if i == maxConfirmTips {
			break
		}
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
// first does, the last of 64 does, one in the middle does, or only one past
// the confirmation's bound does.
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
		{"only past the bound", 70, []int{66}},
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
			first, err := f.st.firstReaching(context.Background(), f.c, f.tips[:min(len(f.tips), maxConfirmTips)], 1)
			if err != nil {
				t.Fatal(err)
			}
			if first != want {
				t.Fatalf("the search found tip %d, the linear scan tip %d", first, want)
			}
		})
	}
}

// The search asks far fewer git calls than one per tip.
func TestHeldTipSearchAsksFewGitCalls(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a store")
	}
	f := newTipsFixture(t, 64, 63)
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
	if calls > 16 {
		t.Fatalf("%d merge-base and rev-list calls for 64 tips; want a search, not a scan", calls)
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
