package cli

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Every kind of loss the scan can report, except the one only a hand
// removal's refusal carries, is a documented item kind, so a new kind can't
// reach niwa.verdicts/v1 output without the page listing it.
func TestEveryLossKindIsADocumentedVerdictItemKind(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "../workspace/scan.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			id, ok := vs.Type.(*ast.Ident)
			if !ok || id.Name != "LossKind" {
				continue
			}
			for _, v := range vs.Values {
				lit, ok := v.(*ast.BasicLit)
				if !ok {
					t.Fatalf("a LossKind constant isn't a string literal")
				}
				word, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				kinds = append(kinds, word)
			}
		}
	}
	if len(kinds) < 10 {
		t.Fatalf("found only %v; the walk of scan.go is broken", kinds)
	}
	for _, k := range kinds {
		if k == string(workspace.LossHeld) {
			continue
		}
		if !slices.Contains(clidoc.VerdictItemKinds(), k) {
			t.Errorf("loss kind %q isn't in clidoc.VerdictItemKinds", k)
		}
	}
}

// A forge finding (a pull request that merged or closed without its commits
// landing, or one that couldn't be verified) is an item of a forge check in
// the document the printer writes.
func TestVerdictsDocumentCarriesForgeItems(t *testing.T) {
	scan := workspace.InstanceScan{Repos: []workspace.RepoScan{{
		Name: "tools/app",
		Losses: []workspace.Loss{
			{Kind: workspace.LossUnlanded, Branch: "merged-pr", Detail: "its pull request merged"},
			{Kind: workspace.LossUnverified, Branch: "unknown-pr", Detail: "the forge couldn't be asked"},
		},
	}}}
	u := removalpass.UnitVerdict{Name: "test-ws-kept", Reached: true, Verdict: removal.Verdict{Kind: removal.Keep, Checks: removalpass.QuestionItems(scan, nil)}}
	var out bytes.Buffer
	if err := removalpass.PrintVerdictsJSON(&out, []removalpass.UnitVerdict{u}); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Units []struct {
			Checks []struct {
				Check  string `json:"check"`
				Answer string `json:"answer"`
				Items  []struct {
					Repo   string `json:"repo"`
					Kind   string `json:"kind"`
					Branch string `json:"branch"`
				} `json:"items"`
			} `json:"checks"`
		} `json:"units"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range doc.Units[0].Checks {
		if c.Check != "forge" || len(c.Items) != 1 {
			t.Errorf("check %+v; want a forge check with one item", c)
			continue
		}
		it := c.Items[0]
		got[it.Kind] = c.Check + "|" + it.Repo + "|" + it.Branch + "|" + c.Answer
	}
	if got["unlanded"] != "forge|tools/app|merged-pr|held" {
		t.Errorf("unlanded item = %q\n%s", got["unlanded"], out.String())
	}
	if got["unverified"] != "forge|tools/app|unknown-pr|could-not-check" {
		t.Errorf("unverified item = %q\n%s", got["unverified"], out.String())
	}
}
