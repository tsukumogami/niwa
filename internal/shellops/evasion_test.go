package shellops

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// doublingInput builds v0=x, then vN="$v(N-1)$v(N-1)" up to levels, then
// runs $v<levels> and a merge: a few hundred input bytes whose last value
// is 2^levels bytes.
func doublingInput(levels int) string {
	parts := []string{"v0=x"}
	for i := 1; i <= levels; i++ {
		parts = append(parts, fmt.Sprintf(`v%d="$v%d$v%d"`, i, i-1, i-1))
	}
	parts = append(parts, fmt.Sprintf("$v%d; gh pr merge 1", levels))
	return strings.Join(parts, "; ")
}

// manyRefsInput assigns a value just under MaxValue/4 (built with a few
// doublings, so the input stays short) and passes it to eval count times:
// each word is under MaxValue, but together they are far past it.
func manyRefsInput(count int) string {
	parts := []string{"v0=" + strings.Repeat("x", 1024)}
	for i := 1; i <= 8; i++ {
		parts = append(parts, fmt.Sprintf(`v%d="$v%d$v%d"`, i, i-1, i-1))
	}
	parts = append(parts, "eval"+strings.Repeat(" $v8", count)+"; gh pr merge 1")
	return strings.Join(parts, "; ")
}

// TestResolvedValueSizeCap covers a line whose variables double in size at
// each assignment: the walk must stop at the value cap and answer
// unresolved, quickly and in bounded memory, instead of building the value.
func TestResolvedValueSizeCap(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
	}{
		{"levels=22", doublingInput(22)},
		{"levels=30", doublingInput(30)},
		{"many references", manyRefsInput(4000)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, levels := tc.cmd, tc.name
			if len(cmd) > 20000 {
				t.Fatalf("input is %d bytes, want a short line", len(cmd))
			}
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			r := Classify(cmd, testOpts())
			elapsed := time.Since(start)
			runtime.ReadMemStats(&after)
			alloc := after.TotalAlloc - before.TotalAlloc
			t.Logf("%s: %d input bytes, %v, %d KB allocated, %q", levels, len(cmd), elapsed, alloc>>10, summary(r))
			if !r.Unresolved() {
				t.Errorf("Classify(%s) = %q, want an unresolved operation", levels, summary(r))
			}
			if elapsed > time.Second {
				t.Errorf("Classify(%s) took %v, want well under a second", levels, elapsed)
			}
			if alloc > 64<<20 {
				t.Errorf("Classify(%s) allocated %d MB, want at most 64 MB", levels, alloc>>20)
			}
		})
	}
}

// TestArithmeticSubscriptSubstitution covers text bash evaluates as an
// arithmetic subscript or expression at run time, where a $(...) or a
// backtick in a quoted literal runs: declare -i x='a[$(cmd)]' runs cmd.
func TestArithmeticSubscriptSubstitution(t *testing.T) {
	runCases(t, []tcase{
		{name: "declare -i", cmd: `declare -i x='a[$(gh pr merge 12)]'`, want: all},
		{name: "local -i backtick", cmd: "f() { local -i x='a[`gh pr merge 12`]'; }", want: all},
		{name: "declare -a compound string", cmd: `declare -a a='([$(gh pr merge 12)]=1)'`, want: all},
		{name: "quoted declare name", cmd: `declare 'a[$(gh pr merge 12)]=1'`, want: all},
		{name: "test -v", cmd: `test -v 'a[$(gh pr merge 12)]'`, want: all},
		{name: "[ -v ]", cmd: `[ -v 'a[$(gh pr merge 12)]' ]`, want: all},
		{name: "[[ -v ]]", cmd: `[[ -v 'a[$(gh pr merge 12)]' ]]`, want: all},
		{name: "[[ -eq ]]", cmd: `[[ 'a[$(gh pr merge 12)]' -eq 1 ]]`, want: all},
		{name: "[[ -eq ]] variable", cmd: `v='a[$(gh pr merge 12)]'; [[ $v -eq 1 ]]`, want: all},
		{name: "let", cmd: `let 'x=a[$(gh pr merge 12)]'`, want: all},
		{name: "arithmetic on a variable", cmd: `v='a[$(gh pr merge 12)]'; echo $((v))`, want: all},
		{name: "printf -v", cmd: `printf -v 'a[$(gh pr merge 12)]' x`, want: all},
		{name: "read", cmd: `read 'a[$(gh pr merge 12)]' <<< 1`, want: all},
		{name: "unset", cmd: `unset 'a[$(gh pr merge 12)]'`, want: all},
		{name: "indirect expansion", cmd: `x='a[$(gh pr merge 12)]'; echo ${!x}`, want: all},
		// Controls: the same text as data, or no substitution.
		{name: "declare -i number", cmd: `declare -i n=5`, want: ""},
		{name: "test -v name", cmd: `test -v HOME`, want: ""},
		{name: "printf format", cmd: `printf '%s\n' '$(not run)'`, want: ""},
		{name: "echo", cmd: `echo 'a[$(not run)]'`, want: ""},
	})
}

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
