package shellops

import "testing"

// TestIFSAssignmentMakesExpansionsUnresolved covers word splitting under a
// changed IFS: bash splits an unquoted expansion's value at IFS characters,
// so `IFS=_; X=gh_pr_merge_12; $X` runs gh pr merge 12. Once a line may
// assign IFS anywhere, no unquoted expansion in it resolves.
func TestIFSAssignmentMakesExpansionsUnresolved(t *testing.T) {
	runCases(t, []tcase{
		{name: "plain underscore", cmd: `IFS=_; X=gh_pr_merge_12; $X`, want: all},
		{name: "plain comma", cmd: `IFS=,; X=gh,pr,merge,12; $X`, want: all},
		{name: "eval", cmd: `IFS=_ ; X=gh_pr_merge_12 ; eval $X`, want: all},
		{name: "prefix on eval", cmd: `X=gh_pr_merge_12; IFS=_ eval '$X'`, want: all},
		{name: "declare", cmd: `declare IFS=_; X=gh_pr_merge_12; $X`, want: all},
		{name: "typeset", cmd: `typeset IFS=_; X=gh_pr_merge_12; $X`, want: all},
		{name: "export", cmd: `export IFS=_; X=gh_pr_merge_12; $X`, want: all},
		{name: "readonly", cmd: `readonly IFS=_; X=gh_pr_merge_12; $X`, want: all},
		{name: "local in function", cmd: `f() { local IFS=_; X=gh_pr_merge_12; $X; }; f`, want: all},
		{name: "function body runs later", cmd: `X=gh_pr_merge_12; g() { $X; }; IFS=_; g`, want: all},
		{name: "read in loop", cmd: `X=gh_pr_merge_12; for i in 1 2; do $X; read IFS <<< _; done`, want: all},
		{name: "assignment later in loop", cmd: `X=gh_pr_merge_12; for i in 1 2; do $X; IFS=_; done`, want: all},
		{name: "for variable", cmd: `for IFS in _; do X=gh_pr_merge_12; $X; done`, want: all},
		{name: "dynamic declare", cmd: `n=IFS; declare "$n=_"; X=gh_pr_merge_12; $X`, want: all},
		{name: "nameref", cmd: `declare -n r=IFS; r=_; X=gh_pr_merge_12; $X`, want: all},
		{name: "arithmetic command", cmd: `((IFS=9)); X=gh9pr9merge912; $X`, want: all},
		{name: "arithmetic expansion", cmd: `: $((IFS=9)); X=gh9pr9merge912; $X`, want: all},
		{name: "let", cmd: `let IFS=9; X=gh9pr9merge912; $X`, want: all},
		{name: "arithmetic on a string value", cmd: `v=IFS=9; : $((v)); X=gh9pr9merge912; $X`, want: all},
		{name: "default expansion", cmd: `: ${IFS:=_}; X=gh_pr_merge_12; $X`, want: all},
		{name: "bash -c", cmd: `bash -c 'IFS=_; X=gh_pr_merge_12; $X'`, want: all},
		// Controls: no IFS write, or a quoted expansion, still resolves.
		{name: "no IFS", cmd: `X=gh; $X pr merge 12`, want: "pr-merge"},
		{name: "quoted after IFS", cmd: `IFS=_; X=gh; "$X" pr merge 12`, want: "pr-merge"},
	})
}
