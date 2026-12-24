package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// TestLiveGatesReachNoRecordWriters reads the cli live gates' source and
// fails when any of it names a path that writes a session mapping, a lineage
// entry or an authority record (a dispatch, a resume, the from-hook
// commands, a reap, or the stores themselves), or reaches the developer's
// home: os.UserHomeDir, enginebase.HomeDir, the home-based jobs directory, or
// .claude.json. The gates call the launch, capture, stop, gate and wake pieces
// directly, and everything they touch lives in the run's temp root.
func TestLiveGatesReachNoRecordWriters(t *testing.T) {
	forbidden := map[string]bool{
		"runDispatch": true, "runDispatchCommand": true, "runResume": true,
		"runInstanceFromHook": true, "runFromHookCreate": true, "runFromHookRemove": true, "runFromHookSubagentStop": true,
		"runReap": true, "runReapVerdicts": true,
		"WriteSessionMapping": true, "CreateLineageEntry": true, "CompleteLineageEntry": true,
		"WriteAuthorityRecord": true, "WriteAuthorityCopy": true,
		"UserHomeDir": true, "defaultJobsDir": true, "HomeDir": true, "preStubHome": true,
	}
	fset := token.NewFileSet()
	for _, file := range []string{"watch_continuation_live_test.go", "watch_mcp_deny_live_test.go"} {
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				if forbidden[n.Name] {
					t.Errorf("%s: the live gate names %s", fset.Position(n.Pos()), n.Name)
				}
			case *ast.BasicLit:
				if n.Kind == token.STRING && n.Value == `".claude.json"` {
					t.Errorf("%s: the live gate names %s, a path in the developer's home", fset.Position(n.Pos()), n.Value)
				}
			}
			return true
		})
	}
}
