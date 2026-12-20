package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestManyTargetsResolveOnce: a line with many write targets looks at each
// target and each protected place once per target, not twice: only a .. in a
// path, or in a link's target on the way, can make the system's reading
// differ from the one by name. A second look for every path put rm -f of 600
// files past the hook's time limit.
func TestManyTargetsResolveOnce(t *testing.T) {
	env, work := protectFixture(t)
	const targets = 600
	dir := filepath.Join(work, "many")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var ws []shellops.WriteTarget
	for i := range targets {
		p := filepath.Join(dir, fmt.Sprintf("f%d", i))
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		ws = append(ws, shellops.WriteTarget{Path: p})
	}
	// count runs the line and returns how often each path was looked at
	// while resolving.
	count := func(ws []shellops.WriteTarget) (map[string]int, []shellops.Operation) {
		t.Helper()
		looked := map[string]int{}
		lstatLink = func(p string) (os.FileInfo, error) {
			looked[p]++
			return os.Lstat(p)
		}
		defer func() { lstatLink = os.Lstat }()
		// None of these is protected, so the line is never asked for.
		ops := ResolveWrites(ws, nil, env)
		return looked, ops
	}
	zshrc := filepath.Join(resolvePath(env.Home), ".zshrc")

	looked, ops := count(ws)
	if len(ops) != 0 {
		t.Fatalf("plain files gave %v", ops)
	}
	if n := looked[resolvePath(ws[0].Path)]; n != 1 {
		t.Errorf("a target was looked at %d times, want 1", n)
	}
	if n := looked[zshrc]; n == 0 || n > targets {
		t.Errorf("~/.zshrc was looked at %d times for %d targets, want 1 to %d", n, targets, targets)
	}

	// A link on the way whose target holds no .. needs one reading too.
	linkTo(t, dir, filepath.Join(work, "plain"))
	looked, _ = count([]shellops.WriteTarget{{Path: filepath.Join(work, "plain", "f0")}})
	if n := looked[filepath.Join(resolvePath(work), "plain")]; n != 1 {
		t.Errorf("a link was looked at %d times, want 1", n)
	}

	// A .. in the path, or in a link's target, still gets both.
	linkTo(t, "many/../many", filepath.Join(work, "up"))
	for _, p := range []string{dir + "/../many/f0", filepath.Join(work, "up", "f0")} {
		looked, _ = count([]shellops.WriteTarget{{Path: p}})
		if n := looked[resolvePath(ws[0].Path)]; n != 2 {
			t.Errorf("%s: its file was looked at %d times, want 2", p, n)
		}
	}
}
