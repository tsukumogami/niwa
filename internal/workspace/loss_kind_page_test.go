package workspace

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The package directory and the reference page the loss-kind check reads,
// resolved when the test binary starts in the package directory: other tests
// in this package change the working directory.
var (
	lossKindPackageDir = lossKindAbs(".")
	lossKindPagePath   = lossKindAbs(filepath.Join("..", "..", "docs", "guides", "program-results.md"))
)

// lossKindTableHeader opens the page's table of loss kind words.
const lossKindTableHeader = "| Kind | Meaning |"

func lossKindAbs(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		panic(err)
	}
	return abs
}

// sourceLossKinds is the value of every LossKind constant the package's
// non-test source declares.
func sourceLossKinds(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(lossKindPackageDir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var kinds []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(lossKindPackageDir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "LossKind" {
					continue
				}
				for _, v := range vs.Values {
					lit, ok := v.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s: a LossKind constant's value isn't a string literal", name)
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					kinds = append(kinds, s)
				}
			}
		}
	}
	return kinds
}

// pageLossKinds maps each word the page's loss kind table lists to its
// meaning, and returns the words in page order.
func pageLossKinds(t *testing.T) ([]string, map[string]string) {
	t.Helper()
	raw, err := os.ReadFile(lossKindPagePath)
	if err != nil {
		t.Fatalf("reading the reference page: %v", err)
	}
	lines := strings.Split(string(raw), "\n")
	start := slices.Index(lines, lossKindTableHeader)
	if start < 0 {
		t.Fatalf("the reference page has no %q table", lossKindTableHeader)
	}
	var words []string
	meanings := map[string]string{}
	for _, l := range lines[start+1:] {
		if !strings.HasPrefix(l, "|") {
			break
		}
		cells := strings.Split(l, " | ")
		word := strings.Trim(cells[0], "| `")
		if strings.HasPrefix(word, "---") || len(cells) < 2 {
			continue
		}
		words = append(words, word)
		meanings[word] = strings.TrimSuffix(cells[1], " |")
	}
	return words, meanings
}

// The page lists every word the unpushed-work scan can put in a loss's kind,
// and no other, each once.
func TestPageListsEveryLossKind(t *testing.T) {
	src := sourceLossKinds(t)
	for _, k := range []LossKind{LossUntracked, LossScanError, LossExternalWorktree} {
		if !slices.Contains(src, string(k)) {
			t.Fatalf("the source scan found %v, without %q", src, k)
		}
	}
	page, meanings := pageLossKinds(t)

	sort.Strings(src)
	onPage := slices.Clone(page)
	sort.Strings(onPage)
	for _, k := range src {
		if !slices.Contains(onPage, k) {
			t.Errorf("loss kind %q is in the code but missing from %s", k, lossKindPagePath)
		}
	}
	for i, k := range onPage {
		if !slices.Contains(src, k) {
			t.Errorf("loss kind %q is on %s but the code has no such kind", k, lossKindPagePath)
		}
		if i > 0 && onPage[i-1] == k {
			t.Errorf("loss kind %q is listed twice on the page", k)
		}
	}

	// scan-error is the one word that doesn't report work found.
	if m := meanings[string(LossScanError)]; !strings.Contains(m, "couldn't read") || !strings.Contains(m, "doesn't mean work was found") {
		t.Errorf("the page's scan-error meaning %q doesn't say the scan couldn't read the repository rather than found work", m)
	}
}
