package lineage

import (
	"go/ast"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/vocabcheck"
)

// TestSourcesAliasLinksource fails when a link source constant in this
// package is declared with its own value instead of aliasing
// internal/linksource, where a new source is added and listed. That is how
// a source added here alone would miss linksource.Known. It finds the link
// source constants by their Source name prefix, the convention every one of
// them follows.
func TestSourcesAliasLinksource(t *testing.T) {
	consts := vocabcheck.Consts(t, ".", "Source")
	if len(consts) == 0 {
		t.Fatal("found no Source constants in the package")
	}
	for name, expr := range consts {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok {
			t.Errorf("%s is not declared as a linksource constant", name)
			continue
		}
		if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "linksource" {
			t.Errorf("%s is not declared as a linksource constant", name)
		}
	}
}
