package observe

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"
)

// TestTheStatusRecordIsReadLast holds the order the last look rests on: the
// status record is read after the job state and the open calls. Its time moves
// when the session goes on to another dialog, so read first it would give the
// old time to a call read after the change. Records that change between two
// reads of one look can't be made up from outside, so this reads the source.
// Its limit: it says where the calls stand in each function, and shows nothing
// of what a change between two of the reads does.
func TestTheStatusRecordIsReadLast(t *testing.T) {
	const last = "ReadPromptRecord"
	before := []string{"ReadJobLook", "readOpenCalls"}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "prompt.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var readers []string
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		at := map[string][]token.Pos{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch f := call.Fun.(type) {
			case *ast.Ident:
				at[f.Name] = append(at[f.Name], call.Pos())
			case *ast.SelectorExpr:
				at[f.Sel.Name] = append(at[f.Sel.Name], call.Pos())
			}
			return true
		})
		if len(at[last]) == 0 {
			continue
		}
		readers = append(readers, fn.Name.Name)
		for _, name := range before {
			switch {
			case len(at[name]) == 0:
				t.Errorf("%s reads the status record and never calls %s", fn.Name.Name, name)
			case slices.Max(at[name]) > slices.Min(at[last]):
				t.Errorf("%s calls %s after %s, at %s: the status record has to be read last", fn.Name.Name, name, last, fset.Position(slices.Max(at[name])))
			}
		}
	}
	slices.Sort(readers)
	if want := []string{"ReadPrompt", "readQuestion"}; !slices.Equal(readers, want) {
		t.Errorf("the status record is read by %v, want %v: this test covers those two", readers, want)
	}
}
