package gate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Every constant in reasons.go that refuses a gate-write is a sentence the
// record knows, or is named here with what the record says in its place. One
// that is neither would be recorded as recordWriteProtected, which can be
// untrue.
func TestRecordKnowsEveryGateWriteSentence(t *testing.T) {
	const role = "recordWriteLiftable or recordWriteStopped: the reason tells of a role's entry"
	elsewhere := map[string]string{
		"reasonGateWriteNiwa": role, "reasonGateWriteLiftable": role,
		"reasonGlobOverRemoval": role, "reasonGlobOverLiftable": role,
		"reasonParallelHome": role, "reasonParallelLiftable": role,
	}
	f, err := parser.ParseFile(token.NewFileSet(), "reasons.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]ast.Expr{}
	for _, d := range f.Decls {
		if d, ok := d.(*ast.GenDecl); ok && d.Tok == token.CONST {
			for _, s := range d.Specs {
				for i, v := range s.(*ast.ValueSpec).Values {
					consts[s.(*ast.ValueSpec).Names[i].Name] = v
				}
			}
		}
	}
	// text is a constant's value: a string, another constant, or a sum.
	var text func(ast.Expr) string
	text = func(e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			s, _ := strconv.Unquote(e.Value)
			return s
		case *ast.BinaryExpr:
			return text(e.X) + text(e.Y)
		case *ast.Ident:
			return text(consts[e.Name])
		}
		t.Fatalf("reasons.go: a constant written with a %T, which this test can't read", e)
		return ""
	}
	known := 0
	for name, v := range consts {
		s := text(v)
		if !strings.HasPrefix(s, "gate-write: ") {
			continue
		}
		_, other := elsewhere[name]
		delete(elsewhere, name)
		listed := slices.Contains(writeSentences, s)
		if listed {
			known++
		}
		if listed == other {
			t.Errorf("%s must be in writeSentences (record.go), or else the record gives a vaguer reason, or in this test's list, and not in both", name)
		}
	}
	if known != len(writeSentences) {
		t.Errorf("read %d of the %d sentences in writeSentences", known, len(writeSentences))
	}
	for name := range elsewhere {
		t.Errorf("%s is no longer a gate-write sentence in reasons.go: take it off this test's list", name)
	}
}
