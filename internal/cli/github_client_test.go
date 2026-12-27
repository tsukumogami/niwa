package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/testhook"
)

// useReleaseBuildAPIURLRule makes this test check NIWA_GITHUB_API_URL as the
// built niwa does. TestMain lets the package's other tests point it at a
// plain-http stand-in on this machine; a release build refuses that.
func useReleaseBuildAPIURLRule(t *testing.T) {
	t.Helper()
	prev := githubclient.LoopbackHTTP
	githubclient.LoopbackHTTP = testhook.ReleaseAPIURLAcceptsLoopbackHTTP
	t.Cleanup(func() { githubclient.LoopbackHTTP = prev })
}

// uncheckedGitHubClients are the files outside githubclient.go that build a
// GitHub client themselves, each in one place and with its reason. A file that
// stops doing so comes off the list.
var uncheckedGitHubClients = map[string]string{
	"internal/cli/watch.go":                 "niwa watch, which checks the address only in a scheduled pass; #1688 stays open for it",
	"internal/cli/watch_open.go":            "a niwa watch command, left for #1688 with the rest of niwa watch",
	"internal/cli/watch_review.go":          "a niwa watch command, left for #1688 with the rest of niwa watch",
	"internal/removalpass/destroy_forge.go": "a removal always asks GitHub's own API and never reads the variable",
}

// TestGitHubClientsAreBuiltInOnePlace keeps NIWA_GITHUB_API_URL checked in
// one place: any other file that builds a GitHub client could send the token
// to an address nobody checked.
func TestGitHubClientsAreBuiltInOnePlace(t *testing.T) {
	const githubImport = "github.com/tsukumogami/niwa/internal/github"
	root := filepath.Join("..", "..")
	found := map[string][]string{}
	// The root package's own files, which other programs import, then the two
	// folders whole.
	starts, err := filepath.Glob(filepath.Join(root, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	starts = append(starts, filepath.Join(root, "cmd"), filepath.Join(root, "internal"))
	for _, start := range starts {
		err := filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				return err
			}
			name := ""
			for _, imp := range file.Imports {
				if v, _ := strconv.Unquote(imp.Path.Value); v == githubImport {
					name = path.Base(v)
					if imp.Name != nil {
						name = imp.Name.Name
					}
				}
			}
			if name == "" {
				return nil
			}
			ast.Inspect(file, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "NewAPIClient" {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == name {
					rel, _ := filepath.Rel(root, p)
					rel = filepath.ToSlash(rel)
					found[rel] = append(found[rel], fset.Position(sel.Pos()).String())
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	const shared = "internal/githubclient/githubclient.go"
	if len(found[shared]) == 0 {
		t.Errorf("%s doesn't build the client; if githubclient.New moved, name its file here", shared)
	}
	for file, at := range found {
		if uncheckedGitHubClients[file] != "" {
			at = at[1:]
		}
		if file != shared && len(at) != 0 {
			t.Errorf("%s: a GitHub client is built without checking NIWA_GITHUB_API_URL; use githubclient.New", strings.Join(at, ", "))
		}
	}
	for file := range uncheckedGitHubClients {
		if len(found[file]) == 0 {
			t.Errorf("%s no longer builds a GitHub client; take it off uncheckedGitHubClients", file)
		}
	}
}
