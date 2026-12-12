// Package vocabcheck helps a test keep a closed vocabulary in one place: it
// reads a package's constants from its source and the values a guide's
// markdown tables name, so a test can fail when a constant is added without
// being listed, or when a guide names a value the code doesn't know.
package vocabcheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Consts returns every package-level constant in dir's non-test Go files
// whose name starts with prefix, mapped to the expression it is declared
// with. A constant declared without a value (an iota run) maps to nil.
func Consts(t *testing.T, dir, prefix string) map[string]ast.Expr {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]ast.Expr{}
	fset := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if !strings.HasPrefix(name.Name, prefix) {
						continue
					}
					var value ast.Expr
					if i < len(vs.Values) {
						value = vs.Values[i]
					}
					out[name.Name] = value
				}
			}
		}
	}
	return out
}

// StringConsts is Consts for constants declared with a string literal,
// mapped to the literal's value. A matching constant declared any other way
// fails the test, so a value the reader can't see is never skipped.
func StringConsts(t *testing.T, dir, prefix string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for name, expr := range Consts(t, dir, prefix) {
		lit, ok := expr.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			t.Errorf("constant %s is not declared with a string literal", name)
			continue
		}
		v, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = v
	}
	return out
}

// SameSet fails the test unless list and other hold the same values, and
// list holds each only once.
func SameSet(t *testing.T, listName string, list []string, otherName string, other []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, v := range list {
		if seen[v] {
			t.Errorf("%s lists %q twice", listName, v)
		}
		seen[v] = true
		if !slices.Contains(other, v) {
			t.Errorf("%s lists %q, which %s doesn't name", listName, v, otherName)
		}
	}
	for _, v := range other {
		if !slices.Contains(list, v) {
			t.Errorf("%s names %q, which %s doesn't list", otherName, v, listName)
		}
	}
}

// ReadGuide reads docs/guides/name from a package two directories below the
// repository root, as every internal/<pkg> is.
func ReadGuide(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// codeSpan matches one inline code span.
var codeSpan = regexp.MustCompile("`([^`]*)`")

// cells splits a markdown table row into its trimmed cells.
func cells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// TableFirstColumn returns the value in each body row's first cell of the
// table whose header row is header. Each first cell must be one code span,
// and the table must have at least one row.
func TableFirstColumn(t *testing.T, doc, header string) []string {
	t.Helper()
	lines := strings.Split(doc, "\n")
	start := slices.IndexFunc(lines, func(l string) bool { return strings.TrimSpace(l) == header })
	if start < 0 {
		t.Fatalf("no table with header %q", header)
	}
	var out []string
	// start+1 is the separator row.
	for _, line := range lines[start+2:] {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			break
		}
		first := cells(line)[0]
		m := codeSpan.FindStringSubmatch(first)
		if m == nil || m[0] != first {
			t.Errorf("table %q: first cell %q is not one code span", header, first)
			continue
		}
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("table %q has no rows", header)
	}
	return out
}

// RowValues returns the code spans named after the last ": " in the last
// cell of every table row whose first cell is exactly firstCell, the form
// "how niwa came by it: `a`, `b` or `c`" a guide uses to list a field's
// values. It fails the test when no such row exists or a row names no
// value, so a reworded row is noticed rather than read as naming nothing.
func RowValues(t *testing.T, doc, firstCell string) []string {
	t.Helper()
	var out []string
	rows := 0
	for _, line := range strings.Split(doc, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		c := cells(line)
		if c[0] != firstCell {
			continue
		}
		rows++
		last := c[len(c)-1]
		i := strings.LastIndex(last, ": ")
		if i < 0 {
			t.Errorf("row %s: last cell has no \": \" before its values: %q", firstCell, last)
			continue
		}
		found := codeSpan.FindAllStringSubmatch(last[i:], -1)
		if len(found) == 0 {
			t.Errorf("row %s names no value after its last \": \": %q", firstCell, last)
		}
		for _, m := range found {
			out = append(out, m[1])
		}
	}
	if rows == 0 {
		t.Fatalf("no table row whose first cell is %s", firstCell)
	}
	return out
}
