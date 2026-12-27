package cli

import (
	"go/ast"
	"strings"
	"testing"
)

// engineDirs are the packages that hold the engines behind this package's
// commands. A rule about this package's sources is held over theirs too.
var engineDirs = []string{"../authcheck", "../enginebase", "../githubclient", "../instancelock", "../launchplan", "../launchreg", "../provision", "../removalpass", "../sessionlist", "../shellword", "../worktree"}

// commandSources is the Go files but the tests of this package and of
// engineDirs. A file of an engine is named with its directory.
func commandSources(t *testing.T) []string {
	t.Helper()
	files := sourceFiles(t, ".")
	for _, dir := range engineDirs {
		engine := sourceFiles(t, dir)
		if len(engine) == 0 {
			t.Fatalf("%s holds no Go file", dir)
		}
		files = append(files, engine...)
	}
	return files
}

// passName is the name e refers to when that is something of this package or
// of removalpass, and otherwise empty. The first letter is lowered, so a rule
// about a function finds it by one name from inside removalpass and out,
// exported or not.
func passName(e ast.Expr) string {
	var name string
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		name = e.Name
	case *ast.SelectorExpr:
		if pkg, ok := e.X.(*ast.Ident); ok && pkg.Name == "removalpass" {
			name = e.Sel.Name
		}
	}
	if name == "" {
		return ""
	}
	return strings.ToLower(name[:1]) + name[1:]
}
