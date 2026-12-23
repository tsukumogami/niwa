package gate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestResolveWritesNameIn: a target with a NameIn counts where the directory
// isn't harmless, and in a harmless one unless the name is: the input's own,
// or, for a find, one that ends in a printable ASCII suffix no name
// protected at any depth ends in, case ignored. With a Name it is that name,
// for each path the glob gives, in the directory.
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
		// A name a find prints: the directory has to be harmless, and the
		// name has to be the input's own or end in a safe suffix.
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameOwn: true}, inst, false},
		{target{Path: ".claude", Dir: ".", NameIn: filepath.Join(inst, "out"), NameOwn: true}, inst, false},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: ".md"}, inst, false},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: ".bak"}, inst, false},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: ".log"}, inst, false},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: "x.json"}, inst, false},
		{target{Path: ".claude", Dir: ".", NameIn: "out"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: filepath.Join(inst, "out")}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: ".json"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: "json"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: "p.JSON"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: ".GIT"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: "t"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: "e"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: "-lineage"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: ".md\u017f"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameSuffix: ".m d"}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: ".", NameOwn: true}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: "out/link", NameOwn: true}, inst, true},
		{target{Path: ".claude", Dir: ".", NameIn: filepath.Dir(inst), NameSuffix: ".md"}, inst, true},
		{target{Path: "src", Dir: ".", NameIn: "."}, inst, false},
		// With no directory to start from, the place isn't known.
		{target{Path: ".claude", Dir: ".", NameIn: "out", NameOwn: true}, "", true},
		{target{Path: "src/*", Dir: ".", NameIn: ".", Name: "{/}"}, inst, false},
		{target{Path: "src/*", Dir: ".", NameIn: ".claude", Name: "{/.}.json"}, inst, true},
		{target{Path: "src/a*", Dir: ".", NameIn: ".claude", Name: "{/.}.json"}, inst, false},
		{target{Path: ".*", Dir: ".", NameIn: ".", Name: "{/}/hooks"}, inst, true},
		{target{Path: ".*", Dir: ".", NameIn: ".", Name: "{/}.log"}, inst, false},
		// A glob's names are judged one by one, in a harmless directory too,
		// unless the command copies each input there under its own name.
		{target{Path: ".*", Dir: ".", NameIn: "out", Name: "{/}"}, inst, true},
		{target{Path: ".*", Dir: ".", NameIn: "out", Name: "{/}", NameOwn: true}, inst, false},
		{target{Path: "src/*", Dir: ".", NameIn: "out", Name: "{/}"}, inst, false},
	} {
		e := env
		e.Cwd = tc.cwd
		if got := len(ResolveWrites([]target{tc.w}, noLift, e)) > 0; got != tc.want {
			t.Errorf("%+v from %q: counted %v, want %v", tc.w, tc.cwd, got, tc.want)
		}
	}
	// One directory that isn't harmless is enough, whatever the order.
	ws := []target{{Path: ".claude", Dir: ".", NameIn: "out", NameOwn: true}, {Path: ".claude", Dir: ".", NameIn: ".", NameOwn: true}, {Path: ".claude", Dir: ".", NameIn: "src/..", NameOwn: true}}
	if got := ResolveWrites(ws, noLift, env); len(got) != 1 {
		t.Errorf("%+v gave %v, want one operation", ws, got)
	}
}

// TestAnyDepthNamesAreTheCatalogs: every name anyDepthNames lists is one
// patternProtected protects in any directory, and a name that differs from
// each of them isn't.
func TestAnyDepthNamesAreTheCatalogs(t *testing.T) {
	for _, n := range anyDepthNames {
		if !patternProtected(splitFold(filepath.Join("a", "b", n))) {
			t.Errorf("%s isn't protected in a directory", n)
		}
	}
	for _, n := range []string{".github", ".claudex", ".mcp", ".niwax", "claude", "git"} {
		if patternProtected(splitFold(filepath.Join("a", "b", n))) {
			t.Errorf("%s is protected, and anyDepthNames doesn't list it", n)
		}
	}
}
