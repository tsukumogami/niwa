package gate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestResolveWritesNameIn: a target with a NameIn counts only where the
// directory isn't harmless, and with a Name it is that name, for each path
// the glob gives, in the directory.
func TestResolveWritesNameIn(t *testing.T) {
	env, inst := protectFixture(t)
	env.Cwd = inst
	for _, p := range []string{"out/x", "src/settings.yaml", "src/a.go", ".claude/settings.json"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(inst, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(inst, p), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join("..", ".claude"), filepath.Join(inst, "out", "link")); err != nil {
		t.Fatal(err)
	}
	type target = shellops.WriteTarget
	noLift := func() ([]shellops.LiftTarget, string) { return nil, "a parallel line" }
	for _, tc := range []struct {
		w    target
		cwd  string
		want bool
	}{
		{target{Path: ".claude", Dir: ".", NameIn: "out"}, inst, false},
		{target{Path: ".claude", Dir: ".", NameIn: filepath.Join(inst, "out")}, inst, false},
		{target{Path: ".claude", Dir: ".", NameIn: "."}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out/link"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: filepath.Dir(inst)}, inst, true},
		{target{Path: "src", Dir: ".", NameIn: "."}, inst, false},
		// With no directory to start from, the place isn't known.
		{target{Path: ".claude", Dir: ".", NameIn: "out"}, "", true},
		{target{Path: "src/*", Dir: ".", NameIn: ".", Name: "{/}"}, inst, false},
		{target{Path: "src/*", Dir: ".", NameIn: ".claude", Name: "{/.}.json"}, inst, true},
		{target{Path: "src/a*", Dir: ".", NameIn: ".claude", Name: "{/.}.json"}, inst, false},
		{target{Path: ".*", Dir: ".", NameIn: ".", Name: "{/}/hooks"}, inst, true},
		{target{Path: ".*", Dir: ".", NameIn: ".", Name: "{/}.log"}, inst, false},
		{target{Path: ".*", Dir: ".", NameIn: "out", Name: "{/}"}, inst, false},
	} {
		e := env
		e.Cwd = tc.cwd
		if got := len(ResolveWrites([]target{tc.w}, noLift, e)) > 0; got != tc.want {
			t.Errorf("%+v from %q: counted %v, want %v", tc.w, tc.cwd, got, tc.want)
		}
	}
	// One directory that isn't harmless is enough, whatever the order.
	ws := []target{{Path: ".claude", Dir: ".", NameIn: "out"}, {Path: ".claude", Dir: ".", NameIn: "."}, {Path: ".claude", Dir: ".", NameIn: "src/.."}}
	if got := ResolveWrites(ws, noLift, env); len(got) != 1 {
		t.Errorf("%+v gave %v, want one operation", ws, got)
	}
}
