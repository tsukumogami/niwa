package removalpass

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"
)

// The check for sessions without a session record takes paths and ids and gives a
// sentence, so it can hand no reading to another step and get none from one.
var _ func(ctx context.Context, root, instancePath string, known ...string) string = UnrecordedSessionWhy

// In a pass it takes nothing of the pass but the root and the way Claude Code is
// called: the pass's own listing and records stay with the other steps.
func TestUnrecordedSession_TakesNoReadingOfThePass(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "pass_act.go", nil, 0)
	must(t, err)
	var used []string
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "unrecordedSession" {
			continue
		}
		actor := fn.Recv.List[0].Names[0].Name
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == actor {
					used = append(used, sel.Sel.Name)
				}
			}
			return true
		})
	}
	slices.Sort(used)
	if want := []string{"Ctx", "Root", "claude"}; !slices.Equal(used, want) {
		t.Errorf("the pass's step uses %q of the pass, want only %q", used, want)
	}
}
