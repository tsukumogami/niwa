package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
)

// keptMessage is what printKeptSubmodules prints for repositories at the paths kept
// name below root. Each is made, so that it can be moved.
func keptMessage(t *testing.T, root string, kept ...removal.KeptSubmodule) string {
	t.Helper()
	for i := range kept {
		kept[i].Path = filepath.Join(root, kept[i].Path)
		if err := os.MkdirAll(kept[i].Path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	printKeptSubmodules(&out, root, filepath.Join(root, "wt"), kept)
	return out.String()
}

// shortRoot is an instance's root whose path holds no name that reads as a token.
func shortRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "ws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	return root
}

const storeOf = "app/.git/worktrees/wt/modules/"

func TestKeptSubmodules_TheWholeMessage(t *testing.T) {
	root := shortRoot(t)
	got := keptMessage(t, root,
		removal.KeptSubmodule{Path: storeOf + "sub", Evidence: []string{"one reason", "another"}, Commits: []string{"c1"}, Push: []string{"c1:refs/heads/kept-c1"}, PushTo: "origin"},
		removal.KeptSubmodule{Path: storeOf + "lib", Evidence: []string{"a third"}, Commits: []string{"c2"}},
	)
	want := strings.ReplaceAll(`submodule repository ROOT/app/.git/worktrees/wt/modules/sub:
  one reason
  another
  to push the commits: git --git-dir=ROOT/app/.git/worktrees/wt/modules/sub --work-tree=ROOT/app/.git/worktrees/wt/modules/sub push -- origin c1:refs/heads/kept-c1
  to put it aside: mv -- ROOT/app/.git/worktrees/wt/modules/sub ROOT/wt-sub.git
submodule repository ROOT/app/.git/worktrees/wt/modules/lib:
  a third
  the commits in full: c2
  to put it aside: mv -- ROOT/app/.git/worktrees/wt/modules/lib ROOT/wt-lib.git
then run the same command again
`, "ROOT", root)
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := keptMessage(t, root); got != "" {
		t.Errorf("with no repository: %q", got)
	}
	if one, two := keptSubmodulesReason(1), keptSubmodulesReason(2); !strings.Contains(one, "the repository of one of its") || !strings.Contains(two, "the repositories of 2 of its") {
		t.Errorf("reasons %q and %q", one, two)
	}
}

func TestKeptSubmodules_ALongListIsCountedToTheEnd(t *testing.T) {
	var commits, push []string
	for i := range 12 {
		commits = append(commits, fmt.Sprintf("c%d", i))
		push = append(push, fmt.Sprintf("c%d:refs/heads/kept-c%d", i, i))
	}
	const more, full = "  2 more to push aren't in that command", "  the commits in full: c0 c1 c2 c3 c4 c5 c6 c7 c8 c9 and 2 more\n"
	for _, c := range []struct {
		name, at   string
		push       []string
		has, lacks string
	}{
		{"with a push", "sub", push, more, "the commits in full"},
		{"with none", "sub", nil, full, "more to push"},
		{"with one that can't be shown", tokenLike, push, full, "more to push"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := keptMessage(t, shortRoot(t), removal.KeptSubmodule{Path: storeOf + c.at, Commits: commits, Push: c.push, PushTo: "origin"})
			if !strings.Contains(got, c.has) || strings.Contains(got, c.lacks) {
				t.Errorf("got:\n%s", got)
			}
		})
	}
}

// Nothing that reads as a token is printed, and the folder to look in is named from
// the instance's root when its whole path doesn't show.
func TestKeptSubmodules_NothingThatReadsAsATokenIsPrinted(t *testing.T) {
	root := filepath.Join(shortRoot(t), tokenLike)
	got := keptMessage(t, root,
		removal.KeptSubmodule{Path: storeOf + tokenLike, Evidence: []string{"branch " + tokenLike}},
		removal.KeptSubmodule{Path: storeOf + "sub"},
	)
	if strings.Contains(got, tokenLike) {
		t.Errorf("the name is printed:\n%s", got)
	}
	for _, want := range []string{
		"look in app/.git/worktrees/wt/modules, from the instance's root folder\n",
		"submodule repository app/.git/worktrees/wt/modules/sub:\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if got := nearestShown(root, filepath.Join(root, tokenLike, "x")); got != "the instance's root folder" {
		t.Errorf("nearestShown = %q", got)
	}
}

func TestOuterKept(t *testing.T) {
	var kept []removal.KeptSubmodule
	for _, p := range []string{"/m/sub/modules/a", "/m/sub", "/m/sub/modules/a/modules/b", "/m/sub2"} {
		kept = append(kept, removal.KeptSubmodule{Path: p})
	}
	for i, want := range []string{"/m/sub", "", "/m/sub", ""} {
		if got := outerKept(kept[i], kept); got != want {
			t.Errorf("outerKept(%s) = %q, want %q", kept[i].Path, got, want)
		}
	}
}

func TestAsidePath(t *testing.T) {
	// A folder named modules above the instance is no part of the name.
	root := filepath.Join(shortRoot(t), "modules", "inst")
	if err := os.MkdirAll(filepath.Join(root, "wt-old.git"), 0o755); err != nil {
		t.Fatal(err)
	}
	taken := map[string]bool{}
	for _, c := range [][2]string{
		{"sub/modules/inner", "wt-sub-inner.git"},
		{"a-b", "wt-a-b.git"},
		{"a/b", "wt-a-b-2.git"},
		{"old", "wt-old-2.git"},
	} {
		if got := asidePath(root, filepath.Join(root, "wt"), filepath.Join(root, storeOf+c[0]), taken); got != filepath.Join(root, c[1]) {
			t.Errorf("%s: %s, want %s", c[0], got, c[1])
		}
	}
	if os.Getuid() == 0 {
		return
	}
	if err := os.Chmod(root, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(root, 0o755)
	if got := asidePath(root, "wt", filepath.Join(root, storeOf+"x"), taken); got != filepath.Join(root, "wt-x.git") {
		t.Errorf("in a folder that can't be read: %s", got)
	}
}
