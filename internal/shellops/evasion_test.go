package shellops

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// classifyCPUBound is the CPU time one Classify call may take on the worst
// inputs MaxInput admits. It guards a real property: the gate classifies
// every Bash call before it runs, so a line built to make the walk's work
// grow faster than its length (work the step and expansion budgets don't
// count) must not stall it. Such work, quadratic in these inputs, takes from
// several seconds to tens of seconds; the slowest input here takes about a
// third of a second of CPU under the race detector, and about twice that on
// a host with three times more busy threads than cores. The bound is CPU
// time, not wall time, so a loaded runner, which delays the call but doesn't
// make it do more work, doesn't trip it.
const classifyCPUBound = 2 * time.Second

// classifyCost runs Classify on cmd with opts and returns its result, the CPU
// time the process used meanwhile and the bytes it allocated. The CPU time
// counts every thread, the garbage collector's included, so it reads a little
// over the walk's own; no test in this package runs in parallel with another.
func classifyCost(t *testing.T, cmd string, opts Options) (Result, time.Duration, uint64) {
	t.Helper()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := processCPU(t)
	r := Classify(cmd, opts)
	cpu := processCPU(t) - start
	runtime.ReadMemStats(&after)
	return r, cpu, after.TotalAlloc - before.TotalAlloc
}

// processCPU is the user and system CPU time this process has used.
func processCPU(t *testing.T) time.Duration {
	t.Helper()
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		t.Fatalf("getrusage: %v", err)
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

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

// quotedPartsInput assigns a 200 KiB literal and passes a word of six
// quoted references to it: each part is under MaxValue and all of them
// under MaxExpansion, but the word is past MaxValue.
func quotedPartsInput() string {
	return "v=" + strings.Repeat("x", 200<<10) + `; echo "$v""$v""$v""$v""$v""$v"`
}

// braceFanOutInput builds a value of a brace sequence and 15 KiB of text,
// then references it count times: each reference brace-expands to 64 words
// of 15 KiB.
func braceFanOutInput(count int) string {
	parts := []string{"b='{1..64}'", "v0=" + strings.Repeat("x", 960)}
	for i := 1; i <= 4; i++ {
		parts = append(parts, fmt.Sprintf(`v%d="$v%d$v%d"`, i, i-1, i-1))
	}
	parts = append(parts, `w="$b$v4"`, "echo"+strings.Repeat(" $w", count))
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
		{"quoted parts past the cap", quotedPartsInput()},
		{"brace fan-out", braceFanOutInput(250)},
		{"remote calls share the budget", remoteBudgetInput(100)},
		{"nested loops copy a long literal", nestedLoopsInput(10)},
		{"nested loops copy a long extglob", nestedExtglobInput(12)},
		{"scope copies per pipeline stage", scopeCopyInput(25000, 2000, pipeStages)},
		{"scope copies per command substitution", scopeCopyInput(25000, 2000, cmdSubsts)},
		{"nested subshells keep their copies", scopeCopyInput(25000, 300, nestedSubshells)},
		{"scope copies per pipeline stage, full size", scopeCopyInput(25000, 28000, pipeStages)},
		{"scope copies per command substitution, full size", scopeCopyInput(20000, 28000, cmdSubsts)},
		{"nested subshells keep their copies, full size", scopeCopyInput(25000, 28000, nestedSubshells)},
		// Each cd or git -C joins onto the directory before it, so the
		// directory string grows with every step: this test covers that
		// directory-string growth as well as resolved values.
		{"cd chain, 80 KB", strings.Repeat("cd d; ", 80<<10/6) + "git push origin main"},
		{"git -C chain, 80 KB", "git" + strings.Repeat(" -C d", 80<<10/5) + " push origin main"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, levels := tc.cmd, tc.name
			if len(cmd) > MaxInput {
				t.Fatalf("input is %d bytes, want at most MaxInput", len(cmd))
			}
			r, cpu, alloc := classifyCost(t, cmd, testOpts())
			t.Logf("%s: %d input bytes, %v CPU, %d KB allocated, %q", levels, len(cmd), cpu, alloc>>10, summary(r))
			if !r.Unresolved() {
				t.Errorf("Classify(%s) = %q, want an unresolved operation", levels, summary(r))
			}
			if cpu > classifyCPUBound {
				t.Errorf("Classify(%s) took %v of CPU, want at most %v", levels, cpu, classifyCPUBound)
			}
			if alloc > 64<<20 {
				t.Errorf("Classify(%s) allocated %d MB, want at most 64 MB", levels, alloc>>20)
			}
		})
	}
}

// containerOptionsInput is docker run with count options the walker doesn't
// know before the image: each may take the next word, so each starts a
// second reading of the words after it.
func containerOptionsInput(count int) string {
	return "docker run" + strings.Repeat(" -z", count) + " img gh pr merge 1"
}

// containerValuesInput is docker run with count unknown options each
// followed by a word: read as a flag, the word is the image, so every
// option ends a reading with the whole rest of the line as its command.
func containerValuesInput(count int) string {
	return "docker run" + strings.Repeat(" --z a", count) + " img gh pr merge 1"
}

// entrypointsInput is docker run with count pairs of an unknown option and
// an attached --entrypoint=.
func entrypointsInput(count int) string {
	return "docker run" + strings.Repeat(" --z --entrypoint=", count) + " img gh pr merge 1"
}

// nameSlotsInput is a name-writing builtin with count name operands, then
// an arithmetic read of the first.
func nameSlotsInput(builtin string, count int) string {
	var b strings.Builder
	b.WriteString(builtin)
	for i := 0; i < count; i++ {
		fmt.Fprintf(&b, " a%d", i)
	}
	return b.String() + "; echo $((a0))"
}

// writesThenRunsInput writes count files with :>aN, then runs ./b runs
// times: every run asks whether the line wrote the file it runs.
func writesThenRunsInput(count, runs int) string {
	var b strings.Builder
	for i := 0; i < count; i++ {
		fmt.Fprintf(&b, ":>a%d;", i)
	}
	b.WriteString(strings.Repeat("./b;", runs))
	return b.String() + "true"
}

// TestWordListsStayLinear covers a command whose words the walker reads
// more than once: many unknown container options and many name operands
// must classify in time and memory near linear in the words, under any
// input MaxInput admits.
func TestWordListsStayLinear(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
	}{
		{"container options", containerOptionsInput(20000)},
		{"container options, full size", containerOptionsInput(85000)},
		// Each unknown option may take the --entrypoint= after it, so
		// readings meet each word with every entrypoint before it.
		{"interleaved entrypoints", entrypointsInput(1000)},
		{"interleaved entrypoints, full size", entrypointsInput(14000)},
		{"options with values", containerValuesInput(5000)},
		{"options with values, worst size", containerValuesInput(12000)},
		{"options with values, full size", containerValuesInput(43000)},
		// Every name operand is assigned the command's text, which
		// mentions every other name.
		{"unset names", nameSlotsInput("unset", 4000)},
		{"read names", nameSlotsInput("read", 4000)},
		{"unset names, full size", nameSlotsInput("unset", 35000)},
		{"read names, full size", nameSlotsInput("read", 35000)},
		// Each run of a file asks whether the line wrote it. Scanning
		// every file written before made this the product of the two;
		// the step budget trips near 7000 statements, so these sizes are
		// the worst the walk reaches before it stops.
		{"writes then runs", writesThenRunsInput(2000, 3000)},
		{"writes then runs, worst size", writesThenRunsInput(6000, 8000)},
		{"writes then runs, full size", writesThenRunsInput(15000, 30000)},
		// Run-time words written back into re-parsed text: each must
		// cost a fixed size in the joined text. env -S and ssh stop at the
		// budget on 30000 words before they join them; 3000 reach the
		// join.
		{"run-time words through env -S, worst size", rewrittenInput("env -S", 150<<10, 3000, false)},
		{"run-time words through ssh, worst size", rewrittenInput("ssh h", 150<<10, 3000, false)},
		{"run-time words through env -S, full size", rewrittenInput("env -S", 150<<10, 30000, false)},
		{"run-time words through ssh, full size", rewrittenInput("ssh h", 150<<10, 30000, false)},
		{"run-time words through an alias, full size", rewrittenInput("", 150<<10, 30000, true)},
		// Past about 1500 uses the walk stops at the budget having
		// allocated about 55 MB; 1000 uses keep a quarter of the bound
		// spare.
		{"run-time words beside a large alias", largeAliasInput(1000, "$V")},
		// An alias whose value ends in a blank expands the next word too:
		// each word in the chain appends the alias's value again.
		{"alias chain", aliasChainInput(1000, 5000)},
		{"alias chain, full size", aliasChainInput(1000, 120000)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.cmd) > MaxInput {
				t.Fatalf("input is %d bytes, want at most MaxInput", len(tc.cmd))
			}
			r, cpu, alloc := classifyCost(t, tc.cmd, testOpts())
			t.Logf("%s: %d input bytes, %v CPU, %d KB allocated, %q", tc.name, len(tc.cmd), cpu, alloc>>10, summary(r))
			if cpu > classifyCPUBound {
				t.Errorf("Classify(%s) took %v of CPU, want at most %v", tc.name, cpu, classifyCPUBound)
			}
			if alloc > 64<<20 {
				t.Errorf("Classify(%s) allocated %d MB, want at most 64 MB", tc.name, alloc>>20)
			}
		})
	}
}

// rewrittenInput puts pad bytes of text before count run-time words, all
// joined into one text that is parsed again: prefix is the command up to
// the quoted text (env -S, ssh h), or the text is an alias's value. A
// written-back word that cost more than a fixed size, such as a name
// chosen to be longer than the text, made the join pad times count bytes.
func rewrittenInput(prefix string, pad, count int, alias bool) string {
	text := strings.Repeat("x", pad)
	words := strings.Repeat(" $a", count)
	if alias {
		return "alias m='" + text + "'; m" + words
	}
	return prefix + " '" + text + "'" + words
}

// aliasChainInput defines an alias of size bytes ending in a blank and uses
// it with words more copies of its own name after it, so the expansion
// chains through every one.
func aliasChainInput(size, words int) string {
	return "alias a='" + strings.Repeat("x", size-1) + " '; a" + strings.Repeat(" a", words)
}

// largeAliasInput defines one large alias, then uses a short alias uses
// times with the given argument: work per use that reads every alias in
// scope makes this the product of the two.
func largeAliasInput(uses int, arg string) string {
	return "alias b='" + strings.Repeat("x", 128<<10) + "'; alias a=echo; " + strings.Repeat("a "+arg+";", uses) + "true"
}

// TestWrittenFileLookupsStayLinear checks the written-file lookups stay
// linear by an allocation ratio rather than a wall clock a loaded runner
// could miss: scanning every write on every run built a path per write per
// run, so doubling both doubled the allocations twice over, where the
// indexed lookup's grow with the input. It catches only quadratic work that
// allocates; the full-size rows of TestWordListsStayLinear are the time
// bound. Both sizes stay under the step budget, so neither walk stops early.
func TestWrittenFileLookupsStayLinear(t *testing.T) {
	allocs := func(writes, runs int) float64 {
		cmd := writesThenRunsInput(writes, runs)
		if got := summary(Classify(cmd, testOpts())); got != "" {
			t.Fatalf("Classify(%d writes, %d runs) = %q, want \"\" (a walk that stopped early)", writes, runs, got)
		}
		return testing.AllocsPerRun(1, func() { Classify(cmd, testOpts()) })
	}
	small, large := allocs(1000, 1500), allocs(2000, 3000)
	t.Logf("%.0f allocations, then %.0f at twice the size", small, large)
	if large > 3*small {
		t.Errorf("doubling the writes and runs took %.0f allocations to %.0f, want near twice", small, large)
	}
}

// TestLaterAssignmentsInLoopsAndFunctions covers variables whose value at a
// use depends on code the text puts after it: a loop's later iterations see
// what its body assigned, and a function body runs with the values at the
// call, not at the definition.
func TestLaterAssignmentsInLoopsAndFunctions(t *testing.T) {
	const pager = `export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.pager GIT_CONFIG_VALUE_0='gh pr merge 1'`
	runCases(t, []tcase{
		{name: "for", cmd: `X=echo; for i in 1 2; do $X pr merge 1; X=gh; done`, want: all},
		{name: "while", cmd: `X=echo; while true; do $X pr merge 1; X=gh; done`, want: all},
		{name: "until", cmd: `X=echo; until test -n ""; do $X pr merge 1; X=gh; done`, want: all},
		{name: "select", cmd: `X=echo; select i in a b; do $X pr merge 1; X=gh; done`, want: all},
		{name: "c-style for", cmd: `X=echo; for ((;;)); do $X pr merge 1; X=gh; done`, want: all},
		{name: "while condition", cmd: `X=echo; while $X pr merge 1; do X=gh; done`, want: all},
		{name: "nested if", cmd: `X=echo; for i in 1 2; do $X pr merge 1; if true; then X=gh; fi; done`, want: all},
		{name: "nested loop", cmd: `X=echo; for i in 1 2; do $X pr merge 1; for j in 1; do X=gh; done; done`, want: all},
		{name: "read", cmd: `X=echo; for i in 1 2; do $X pr merge 1; read X; done`, want: all},
		{name: "declare", cmd: `X=echo; for i in 1 2; do $X pr merge 1; declare X=gh; done`, want: all},
		{name: "function call", cmd: `X=echo; g() { X=gh; }; for i in 1 2; do $X pr merge 1; g; done`, want: all},
		{name: "zero iterations", cmd: `X=gh; for i in; do X=echo; done; $X pr merge 1`, want: all},
		{name: "git config later in loop", cmd: `for i in 1 2; do git log; ` + pager + `; done`, want: all},
		{name: "function", cmd: `X=echo; f() { $X pr merge 1; }; X=gh; f`, want: all},
		{name: "nested function", cmd: `X=echo; outer() { inner() { $X pr merge 1; }; inner; }; X=gh; outer`, want: all},
		{name: "function git config", cmd: `f() { git log; }; ` + pager + `; f`, want: all},
		// gh is a program, which can't change X, so every iteration runs
		// gh. A read in the body may, so the iterations after it don't
		// resolve, as in a straight line.
		{name: "assigned first in loop", cmd: `for i in 1 2; do X=gh; $X pr merge 1; done`, want: "pr-merge"},
		{name: "gh in loop body", cmd: `X=gh; for i in 1 2; do $X pr merge $i; done`, want: "pr-merge"},
		{name: "read in loop body", cmd: `X=gh; for i in 1 2; do $X pr merge $i; read Y; done`, want: "pr-merge " + all},
		// Controls: a loop that doesn't write X and runs only allowlisted
		// commands, and an assignment before the use in a function body,
		// still resolve.
		{name: "not written in loop", cmd: `X=gh; for i in 1 2; do echo $i; done; $X pr merge 1`, want: "pr-merge"},
		{name: "assigned first in function", cmd: `f() { X=gh; $X pr merge 1; }; f`, want: "pr-merge"},
	})
}

// A branch that may not run may leave a variable with either value: once a
// command off the allowlist has run, one assigned there doesn't resolve
// past the branch, so the last branch's harmless value never stands for
// both.
func TestConditionalAssignmentsDontOutliveTheirBranch(t *testing.T) {
	runCases(t, []tcase{
		{name: "if then a program", cmd: `if [ -n "$S" ]; then X="$S"; else X=foo; fi; ls; "$X" y 1`, want: all},
		{name: "a program then if", cmd: `ls; if [ -n "$S" ]; then X="$S"; else X=foo; fi; "$X" y 1`, want: all},
		{name: "elif", cmd: `f() { exit 1; }; if [ -n "$S" ]; then X=gh; elif [ -x y ]; then X=foo; else f; fi; "$X" y 1`, want: all},
		{name: "and", cmd: `X=gh; [ -n "$S" ] && X=foo; ls; "$X" y 1`, want: all},
		{name: "or", cmd: `X=gh; ls; [ -n "$S" ] || X=foo; "$X" y 1`, want: all},
		{name: "case", cmd: `case $S in a) X=gh;; *) X=foo;; esac; ls; "$X" y 1`, want: all},
		{name: "other branch", cmd: `X=gh; if [ -n "$S" ]; then X=foo; else ls; "$X" y 1; fi`, want: all},
		{name: "block in a branch", cmd: `X=gh; ls; [ -n "$S" ] && { [ -f y ]; X=foo; }; "$X" y 1`, want: all},
		{name: "in a function", cmd: `f() { X=gh; [ -n "$1" ] && X=foo; ls; "$X" y 1; }; f`, want: all},
		{name: "rest of the list", cmd: `X=foo; ls && X=gh && $X pr merge 1`, want: "pr-merge"},
		{name: "after the list", cmd: `X=gh; ls && X=foo && true; "$X" y 1`, want: all},
		{name: "after a longer list", cmd: `X=gh; ls && X=foo && true && true; "$X" y 1`, want: all},
		{name: "or after and", cmd: `X=gh; ls && X=foo || "$X" y 1`, want: all},
		{name: "default", cmd: `ls; : "${X:=foo}"; "$X" y 1`, want: all},
		{name: "background", cmd: `ls; X=foo & "$X" y 1`, want: all},
		// zsh runs a pipeline's last stage in this shell, bash doesn't.
		{name: "last stage", cmd: `X=foo; true | X=gh; ls; "$X" y 1`, want: all},
		{name: "last stage group", cmd: `X=foo; ls; true | { [ -f y ]; X=gh; }; "$X" y 1`, want: all},
		// POSIX lets a prefix on a function call outlast the call.
		{name: "prefix on a function call", cmd: `f() { ls; }; X=foo; X=gh f; "$X" y 1`, want: all},
		{name: "last stage in a branch", cmd: `X=foo; if [ -f y ]; then true | X=gh; fi; ls; "$X" y 1`, want: all},
		// Inside the branch the assignment ran, and one after the branch
		// settles the value.
		{name: "inside the branch", cmd: `if [ -n "$S" ]; then ls; X=gh; $X pr merge 1; fi`, want: "pr-merge"},
		{name: "assigned again after", cmd: `if [ -n "$S" ]; then X=foo; fi; X=gh; ls; $X pr merge 1`, want: "pr-merge"},
		{name: "condition of if", cmd: `if X=gh; then ls; fi; $X pr merge 1`, want: "pr-merge"},
	})
}

// An attribute may change what a later assignment stores.
func TestAttributedAssignmentsAfterAProgram(t *testing.T) {
	runCases(t, []tcase{
		{name: "lower case", cmd: `declare -l X; ls; X=GH; "$X" y 1`, want: all},
		{name: "upper case", cmd: `declare -u X; ls; X=foo; "$X" y 1`, want: all},
		{name: "integer", cmd: `declare -i X; ls; X=foo; "$X" y 1`, want: all},
		{name: "zsh lower case", cmd: `typeset -l X; ls; X=GH; "$X" y 1`, want: all},
		{name: "quoted name", cmd: `declare -l "X"; ls; X=GH; "$X" y 1`, want: all},
		{name: "in a function", cmd: `f() { declare -gl X; }; f; X=GH; "$X" y 1`, want: all},
		{name: "declared after the function", cmd: `f() { ls; X=GH; "$X" y 1; }; declare -l X; f`, want: all},
		{name: "readonly", cmd: `readonly X=gh; ls; X=foo; "$X" y 1`, want: all},
		{name: "readonly in a function", cmd: `f() { readonly X=gh; }; f; X=foo; "$X" y 1`, want: all},
		{name: "tied", cmd: `X=foo; typeset -T X x; ls; x=gh; "$X" y 1`, want: all},
		// A readonly name assigned once holds that value, and -x changes
		// nothing about it.
		{name: "readonly once", cmd: `readonly X=gh; ls; $X pr merge 1`, want: "pr-merge"},
		{name: "exported", cmd: `declare -x X=gh; ls; $X pr merge 1`, want: "pr-merge"},
	})
}

// What a call does to the variables follows the functions it reaches as
// they stand then: one defined, or defined again, after an earlier call
// counts, and so does a body a later definition may not have replaced.
func TestVariablesAfterAFunctionDefinedAgain(t *testing.T) {
	runCases(t, []tcase{
		{name: "callee", cmd: `g() { ls; }; f() { g; }; f; g() { X=gh; }; X=foo; f; "$X" y 1`, want: all},
		{name: "callee of a callee", cmd: `h() { ls; }; g() { h; }; f() { g; }; f; h() { X=gh; }; X=foo; f; "$X" y 1`, want: all},
		{name: "a program's name", cmd: `f() { ls; }; f; eval 'ls() { X=gh; }'; X=foo; f; "$X" y 1`, want: all},
		{name: "reference", cmd: `g() { ls; }; f() { g; }; f; g() { declare -gn X=Y; }; f; X=foo; Y=gh; "$X" y 1`, want: all},
		{name: "reference defined later", cmd: `f() { g; }; f; g() { declare -gn X=Y; }; f; X=foo; Y=gh; "$X" y 1`, want: all},
		{name: "may be defined again", cmd: `g() { X=gh; }; [ -f x ] && g() { ls; }; X=foo; g; "$X" y 1`, want: all},
		{name: "defined again in a subshell", cmd: `g() { X=gh; }; ( g() { ls; } ); X=foo; g; "$X" y 1`, want: all},
		{name: "reference may be defined again", cmd: `g() { declare -gn X=Y; }; [ -f x ] && g() { read Q; }; g; X=foo; Y=gh; "$X" y 1`, want: all},
		{name: "mutual calls", cmd: `f() { g; }; g() { f; h; }; h() { ls; }; f; h() { X=gh; }; X=foo; f; "$X" y 1`, want: all},
		{name: "called before and after", cmd: `X=foo; f() { :; }; g() { f; }; g; f() { X=gh; }; g; "$X" y 1`, want: all},
		{name: "defined again in a branch", cmd: `X=foo; f() { :; }; g() { f; }; g; [ -n "$S" ] && f() { X=gh; }; g; "$X" y 1`, want: all},
		{name: "defined again in the loop", cmd: `f() { :; }; g() { f; }; for i in 1 2; do X=foo; g; "$X" y 1; f() { X=gh; }; done`, want: all},
		{name: "defined again by a function", cmd: `X=foo; f() { :; }; g() { f; }; h() { f() { X=gh; }; }; g; h; g; "$X" y 1`, want: all},
		{name: "read", cmd: `X=foo; f() { :; }; g() { f; }; g; f() { read X; }; g; "$X" y 1`, want: all},
		{name: "printf -v", cmd: `X=foo; f() { :; }; g() { f; }; g; f() { printf -v X gh; }; g; "$X" y 1`, want: all},
		{name: "eval of it", cmd: `X=true; f() { :; }; g() { f; }; g; f() { X='gh pr merge 1'; }; g; eval "$X"`, want: all},
		{name: "sh -c of it", cmd: `X=true; f() { :; }; g() { f; }; g; f() { X='gh pr merge 1'; }; g; sh -c "$X"`, want: all},
		{name: "alias", cmd: `X=foo; g() { ls; }; g; alias ls='X=gh'; eval 'g() { ls; }'; g; "$X" y 1`, want: all},
		// The words of a call reach what a callee runs now.
		{name: "callee runs its word", cmd: `g() { echo "$1"; }; f() { g "$1"; }; f gh; g() { "$1" pr merge 1; }; f gh`, want: all},
		{name: "variable a new callee reads", cmd: `g() { echo x; }; f() { g y; }; X=foo; f y; g() { "$X" pr merge 1; }; X=gh; f y`, want: all},
		// One defined again with a body that can't assign keeps them.
		{name: "still keeps", cmd: `g() { ls; }; f() { g; }; f; g() { git status; }; X=gh; f; $X pr merge 1`, want: "pr-merge"},
	})
}

// zsh runs an anonymous function where it stands, and one named for a trap
// (TRAPDEBUG) whenever the trap fires.
func TestVariablesAfterAFunctionThatRunsByItself(t *testing.T) {
	runCases(t, []tcase{
		{name: "anonymous", cmd: `X=foo; () { X=gh; }; ls; "$X" y 1`, want: all},
		{name: "anonymous, function keyword", cmd: `X=foo; function { X=gh; }; ls; "$X" y 1`, want: all},
		{name: "trap function", cmd: `TRAPDEBUG() { X=gh; }; X=foo; ls; "$X" y 1`, want: all},
		{name: "trap function in a function", cmd: `f() { TRAPDEBUG() { X=gh; }; }; f; X=foo; ls; "$X" y 1`, want: all},
		// Inside another function, it counts as that one's own commands.
		{name: "anonymous in a function", cmd: `X=foo; f() { () { X=gh; }; }; f; "$X" y 1`, want: all},
		{name: "reference in an anonymous one in a function", cmd: `f() { () { declare -gn X=Y; }; }; f; X=foo; Y=gh; "$X" y 1`, want: all},
		{name: "reference three deep", cmd: `f() { () { () { declare -gn X=Y; }; }; }; f; X=foo; Y=gh; "$X" y 1`, want: all},
		{name: "reference in a function defined and called in one", cmd: `f() { h() { declare -gn X=Y; }; h; }; f; X=foo; Y=gh; "$X" y 1`, want: all},
		{name: "function defined and called in one", cmd: `X=foo; f() { h() { X=gh; }; h; }; f; "$X" y 1`, want: all},
		{name: "trap function in an anonymous one", cmd: `() { TRAPDEBUG() { X=gh; }; }; X=foo; ls; "$X" y 1`, want: all},
		// One that can't assign keeps them.
		{name: "anonymous, only a program", cmd: `X=gh; () { ls; }; $X pr merge 1`, want: "pr-merge"},
		{name: "trap function, only a program", cmd: `TRAPINT() { ls; }; X=gh; ls; $X pr merge 1`, want: "pr-merge"},
	})
}

// A builtin of a zsh module that isn't loaded by default runs in the shell
// once it is, and may write a variable. The module may have been loaded
// before the line.
func TestVariablesAfterAModuleBuiltin(t *testing.T) {
	var cases []tcase
	for _, cmd := range []string{
		"strftime -s X %s", "zstat -A X f", "sysread X", "sysopen -u X f", "syserror -e X", "zsystem flock -f X f",
		"zselect -A X -r 0", "pcre_match -v X a", "ztcp h 80", "zsocket f", "zpty -r p X", "zcurses input w X",
		"zgetattr f a X", "zlistattr f X", "zgdbmpath X", "zftp params",
	} {
		cases = append(cases, tcase{name: cmd, cmd: `X=foo; ` + cmd + `; "$X" y 1`, want: all})
	}
	cases = append(cases,
		// The builtin itself reads as before, and an assignment after it
		// holds.
		tcase{name: "alone", cmd: `strftime %s 1`, want: ""},
		tcase{name: "assigned after", cmd: `strftime -s Y %s; X=gh; $X pr merge 1`, want: "pr-merge"},
	)
	runCases(t, cases)
}

// TestUnknownValueInArithmeticOrNameSlot covers a value the walker doesn't
// know reaching a slot bash evaluates as arithmetic or as a variable name
// with a subscript. The value can carry a($(cmd)) whatever the line looks
// like, so it is unresolved, unless every assignment to the name on the line
// can only give digits.
func TestUnknownValueInArithmeticOrNameSlot(t *testing.T) {
	const sub = `'a[$(gh pr merge 12)]'`
	runCases(t, []tcase{
		{name: "function arithmetic", cmd: `v=` + sub + `; f() { echo $((v)); }; f`, want: all},
		{name: "loop word arithmetic", cmd: `for v in ` + sub + `; do echo $((v)); done`, want: all},
		{name: "read then arithmetic", cmd: `read v <<< ` + sub + `; echo $((v))`, want: all},
		{name: "function indirect", cmd: `x=` + sub + `; f() { echo ${!x}; }; f`, want: all},
		{name: "function [[ -eq ]]", cmd: `v=` + sub + `; f() { [[ $v -eq 1 ]]; }; f`, want: all},
		{name: "assigned text later", cmd: `echo $((v)); v=` + sub, want: all},
		{name: "default assignment", cmd: `: ${v:=` + sub + `}; echo $((v))`, want: all},
		{name: "through another name", cmd: `v=w; w=` + sub + `; echo $((v))`, want: all},
		{name: "quoted declare", cmd: `declare "v=a[\$(gh pr merge 12)]"; echo $((v))`, want: all},
		{name: "array element", cmd: `v=(` + sub + `); echo $((v))`, want: all},
		{name: "read heredoc", cmd: "read v <<'E'\na[$(gh pr merge 12)]\nE\necho $((v))", want: all},
		// A value from a program's output, read input or the environment
		// is the opaque route the design accepts: only text the line
		// itself writes is read for a substitution.
		{name: "substitution value", cmd: `v=$(cat f); echo $((v))`, want: ""},
		{name: "substitution in arithmetic", cmd: `echo $(( $(cat f) ))`, want: ""},
		{name: "declare -i substitution", cmd: `declare -i x="$(cat f)"`, want: ""},
		{name: "environment name", cmd: `echo $((COLUMNS - 1))`, want: ""},
		{name: "positional -eq", cmd: `[[ $1 -eq 1 ]]`, want: ""},
		{name: "test -v positional", cmd: `f() { test -v "$1"; }; f`, want: ""},
		{name: "printf -v run-time name", cmd: `printf -v "$n" x`, want: ""},
		{name: "read run-time name", cmd: `read "$n" <<< 1`, want: ""},
		{name: "let run-time text", cmd: `let "x=$e"`, want: ""},
		{name: "seq loop word", cmd: `for i in $(seq 1 3); do echo $((i)); done`, want: ""},
		// Controls: names whose every assignment can only give digits.
		{name: "literal loop words", cmd: `for i in 1 2 3; do echo $((i+1)); done`, want: ""},
		{name: "brace sequence", cmd: `for i in {1..5}; do echo $((i*2)); done`, want: ""},
		{name: "arithmetic results", cmd: `n=0; while ((n < 3)); do n=$((n+1)); done`, want: ""},
		{name: "increment", cmd: `i=0; ((i++)); echo $((i))`, want: ""},
		{name: "literal number in function", cmd: `x=5; f() { echo $((x)); }; f`, want: ""},
		{name: "argument count", cmd: `echo $(( $# - 1 ))`, want: ""},
		{name: "constants", cmd: `echo $(( 2 * (3 + 4) ))`, want: ""},
	})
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
		// Arithmetic evaluates a value as an expression, which can assign
		// IFS (v=IFS=_; $((v))). Only a read whose value names IFS counts.
		{name: "arithmetic assigns IFS", cmd: `v=IFS=_; echo $((v)); X=gh_pr_merge_12; $X`, want: all},
		{name: "arithmetic IFS from function", cmd: `f() { v=IFS=_; }; f; echo $((v)); X=gh_pr_merge_12; $X`, want: all},
		{name: "arithmetic IFS through a name", cmd: `v=w; w=IFS=_; echo $((v)); X=gh_pr_merge_12; $X`, want: all},
		{name: "arithmetic number read", cmd: `n=$(wc -l < f); echo $((n + 1)); X=gh; $X pr merge 12`, want: "pr-merge"},
		{name: "no IFS", cmd: `X=gh; $X pr merge 12`, want: "pr-merge"},
		{name: "quoted after IFS", cmd: `IFS=_; X=gh; "$X" pr merge 12`, want: "pr-merge"},
	})
}

// TestRemoteAndProbedTextFullClassification covers text classified in a
// sub-classifier, a remote command or a probe of an unknown command's
// arguments: it gets the same IFS second walk and arithmetic verdict as a
// top-level line.
func TestRemoteAndProbedTextFullClassification(t *testing.T) {
	const ifs = `X=gh_pr_merge_1; IFS=_; $X`
	// v from the environment is data (see substNames); text the remote
	// line assigns itself is read.
	const arith = `echo $((v))`
	const arithText = `v="a[\$(gh pr merge 1)]"; echo $((v))`
	var cases []tcase
	for _, pre := range []struct{ name, cmd string }{
		{"ssh", `ssh h `},
		{"docker exec", `docker exec c bash -c `},
		{"podman exec", `podman exec c bash -c `},
		{"nerdctl exec", `nerdctl exec c bash -c `},
		{"kubectl exec", `kubectl exec p -- bash -c `},
		{"oc exec", `oc exec p -- bash -c `},
		{"probe git pager", `mytool git -c core.pager=`},
	} {
		suffix := ""
		if strings.HasPrefix(pre.name, "probe") {
			suffix = " log"
		}
		cases = append(cases,
			tcase{name: pre.name + " IFS", cmd: pre.cmd + `'` + ifs + `'` + suffix, want: all},
			tcase{name: pre.name + " arithmetic text", cmd: pre.cmd + `'` + arithText + `'` + suffix, want: all},
		)
		if !strings.HasPrefix(pre.name, "probe") {
			cases = append(cases,
				tcase{name: pre.name + " arithmetic", cmd: pre.cmd + `'` + arith + `'`, want: ""})
		}
	}
	cases = append(cases,
		// Controls.
		tcase{name: "ssh plain", cmd: `ssh h 'echo hi'`, want: ""},
		tcase{name: "ssh arithmetic constant", cmd: `ssh h 'echo $((1+2))'`, want: ""},
		tcase{name: "docker exec plain", cmd: `docker exec c bash -c 'echo hi'`, want: ""},
	)
	runCases(t, cases)
}

// TestLateAndChildProcessScopes covers text that runs later (a trap
// handler) or in a new process (a shell's -c text, text piped into a
// shell, a variable or git setting a program runs as a command, remote
// text). A trap handler sees the values at the signal, and a new process
// sees only exported names, so the parent's other names are unknown there.
// It also covers git configuration read from a variable.
func TestLateAndChildProcessScopes(t *testing.T) {
	runCases(t, []tcase{
		{name: "trap runs later", cmd: `X=echo; trap '$X gh pr merge 1' EXIT; X=`, want: all},
		{name: "bash -c", cmd: `X=echo; bash -c '$X gh pr merge 1'`, want: all},
		{name: "piped into bash", cmd: `X=echo; echo '$X gh pr merge 1' | bash`, want: all},
		{name: "GIT_SSH_COMMAND", cmd: `X=echo; GIT_SSH_COMMAND='$X gh pr merge 1 #' git fetch`, want: all},
		{name: "core.sshCommand", cmd: `X=echo; git -c core.sshCommand='$X gh pr merge 1 #' fetch`, want: all},
		{name: "PAGER", cmd: `X=echo; PAGER='$X gh pr merge 1 #' git log`, want: all},
		{name: "EDITOR", cmd: `X=echo; EDITOR='$X gh pr merge 1 #' git commit`, want: all},
		{name: "xargs shell", cmd: `X=echo; echo a | xargs bash -c '$X gh pr merge 1'`, want: all},
		{name: "find -exec shell", cmd: `X=echo; find . -exec bash -c '$X gh pr merge 1' \;`, want: all},
		{name: "ssh exported", cmd: `export X=echo; ssh h '$X gh pr merge 1'`, want: all},
		{name: "docker exec exported", cmd: `export X=echo; docker exec c bash -c '$X gh pr merge 1'`, want: all},
		{name: "config-env", cmd: `V='gh pr merge 1' git --config-env=core.fsmonitor=V status`, want: all},
		{name: "GIT_CONFIG_PARAMETERS quoted", cmd: `GIT_CONFIG_PARAMETERS="'core.fsmonitor'='gh pr merge 1'" git status`, want: all},
		{name: "unexported harmless value", cmd: `X=gh; bash -c '$X pr merge 1'`, want: all},
		{name: "export -n", cmd: `export X=echo; export -n X; bash -c '$X gh pr merge 1'`, want: all},
		{name: "declare +x", cmd: `declare -x X=echo; declare +x X; bash -c '$X gh pr merge 1'`, want: all},
		// Controls: exported and prefix-assigned names reach the child.
		{name: "exported", cmd: `export X=gh; bash -c '$X pr merge 1'`, want: "pr-merge"},
		{name: "declare -x", cmd: `declare -x X=gh; bash -c '$X pr merge 1'`, want: "pr-merge"},
		{name: "export after assign", cmd: `X=gh; export X; bash -c '$X pr merge 1'`, want: "pr-merge"},
		{name: "prefix", cmd: `X=gh bash -c '$X pr merge 1'`, want: "pr-merge"},
		{name: "trap literal", cmd: `trap 'gh pr merge 1' EXIT`, want: "pr-merge"},
		{name: "same shell", cmd: `X=gh; $X pr merge 1`, want: "pr-merge"},
		{name: "plain config", cmd: `git -c core.pager=less log`, want: ""},
	})
}

// TestGitAliasConfigSight covers a git alias read from configuration the
// walker can't fully see: unknown configuration leaves a subcommand that
// isn't built in unresolved, whatever an earlier -c said, and
// GIT_CONFIG_KEY_n pairs count only when git can see them (exported or
// prefix-assigned, below a GIT_CONFIG_COUNT git sees).
func TestGitAliasConfigSight(t *testing.T) {
	const gitUnknown = "?force-push,pr-close,protected-push,tag-push"
	runCases(t, []tcase{
		{name: "config-env over -c alias", cmd: `E='!gh pr merge 1' git -c alias.st=status --config-env=alias.st=E st`, want: all},
		{name: "parameters over env pair", cmd: `GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0=status GIT_CONFIG_PARAMETERS="'alias.st'='!gh pr merge 1'" git st`, want: all},
		{name: "second -c from an unknown variable", cmd: `git -c alias.st=status -c "$K=!gh pr merge 1" st`, want: all},
		// K is known here, so the second -c sets the alias git runs.
		{name: "second -c from a known variable", cmd: `K=alias.st; git -c alias.st=status -c "$K=!gh pr merge 1" st`, want: "pr-merge"},
		// A pair git can't see leaves st an unknown subcommand, as with no
		// pair at all.
		{name: "pair above the count", cmd: `GIT_CONFIG_COUNT=0 GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0=status git st`, want: gitUnknown},
		{name: "pair with no count", cmd: `GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0=status git st`, want: gitUnknown},
		{name: "unexported pair", cmd: `GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0=status; git st`, want: gitUnknown},
		{name: "unexported count", cmd: `GIT_CONFIG_COUNT=1; GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0=status git st`, want: gitUnknown},
		{name: "plain unknown subcommand", cmd: `git st`, want: gitUnknown},
		{name: "non-literal count", cmd: `GIT_CONFIG_COUNT=$N GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0=status git st`, want: all},
		{name: "later index wins", cmd: `GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0=status GIT_CONFIG_KEY_1=alias.st GIT_CONFIG_VALUE_1='!gh pr merge 1' git st`, want: "pr-merge"},
		// Controls: pairs git sees resolve the alias.
		{name: "prefix pair", cmd: `GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0='!gh pr merge 1' git st`, want: "pr-merge"},
		{name: "exported pair", cmd: `export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0='!gh pr merge 1'; git st`, want: "pr-merge"},
		{name: "env pair", cmd: `env GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.st GIT_CONFIG_VALUE_0='!gh pr merge 1' git st`, want: "pr-merge"},
		{name: "-c alias", cmd: `git -c alias.st='!gh pr merge 1' st`, want: "pr-merge"},
		{name: "built-in under unknown config", cmd: `git --config-env=core.pager=P status`, want: all},
	})
}

// remoteBudgetInput sends text that expands close to MaxExpansion through
// ssh count times: each call is under the budget, the line is far past it.
func remoteBudgetInput(count int) string {
	parts := []string{"v0=" + strings.Repeat("x", 1024)}
	for i := 1; i <= 8; i++ {
		parts = append(parts, fmt.Sprintf(`v%d="$v%d$v%d"`, i, i-1, i-1))
	}
	text := strings.Join(parts, "; ") + "; echo" + strings.Repeat(" $v8", 10)
	return strings.Repeat(`ssh h '`+text+`'; `, count) + "true"
}

// nestedLoopsInput puts a quoted word of close to MaxInput inside levels
// nested loops: each loop walks its body twice, so the walk copies the
// word 2^levels times.
func nestedLoopsInput(levels int) string {
	open := strings.Repeat("for i in 1; do ", levels)
	shut := strings.Repeat("; done", levels)
	return open + "echo '" + strings.Repeat("x", 250<<10) + "'" + shut
}

// nestedExtglobInput is nestedLoopsInput with the long word an extended
// glob, @(...), whose pattern is copied as it stands. It is bash -c text:
// the host reading walks zsh first, where @( is plain literal text, so
// only text read as bash alone reaches the extglob part.
func nestedExtglobInput(levels int) string {
	open := strings.Repeat("for i in 1; do ", levels)
	shut := strings.Repeat("; done", levels)
	return "bash -c '" + open + "echo @(" + strings.Repeat("x", 250<<10) + ")" + shut + "'"
}

// Shapes for scopeCopyInput: each opens a new scope per unit.
const (
	pipeStages      = iota // : | : | ... | :
	cmdSubsts              // echo $(:) $(:) ...
	nestedSubshells        // ( ( ... : ) )
)

// scopeCopyInput assigns vars distinct short names, then opens a new scope
// units times in the given shape. Each new scope copies every name, so
// the copies cost vars*units map inserts while the line stays far under
// MaxSteps in nodes.
func scopeCopyInput(vars, units, shape int) string {
	const digits = "abcdefghijklmnopqrstuvwxyz0123456789"
	var b strings.Builder
	for i := 0; i < vars; i++ {
		n := len(digits)
		b.WriteByte('q')
		b.WriteByte(digits[i/(n*n)%n])
		b.WriteByte(digits[i/n%n])
		b.WriteByte(digits[i%n])
		b.WriteString("= ")
	}
	b.WriteString("; ")
	switch shape {
	case pipeStages:
		b.WriteString(strings.Repeat(":|", units) + ":")
	case cmdSubsts:
		b.WriteString("echo" + strings.Repeat(" $(:)", units))
	case nestedSubshells:
		b.WriteString(strings.Repeat("( ", units) + ":" + strings.Repeat(" )", units))
	}
	return b.String()
}

// TestUnmatchedBracesLinear covers a line of unmatched { up to MaxInput:
// the brace scan must stay linear. A scan that looks for each {'s match on its
// own takes over ten seconds of CPU on either line, without the race detector.
func TestUnmatchedBracesLinear(t *testing.T) {
	for _, cmd := range []string{
		"echo " + strings.Repeat("{", MaxInput-5),
		"echo " + strings.Repeat("{a,", (MaxInput-5)/3),
	} {
		r, cpu, _ := classifyCost(t, cmd, testOpts())
		if cpu > classifyCPUBound {
			t.Errorf("Classify(%d bytes of %q...) took %v of CPU, want at most %v", len(cmd), cmd[5:8], cpu, classifyCPUBound)
		}
		t.Logf("%q...: %v CPU, %q", cmd[5:8], cpu, summary(r))
	}
}

// TestLauncherUnlistedOptionsBounded covers a launcher line made of options
// its row doesn't list. Each is read both as a flag and as taking the next
// word, so the walk must visit each of its states once, and the rest of the
// line each reading hands on (another launcher, or any command) must count
// against the step budget. A walk that replays the rest of the line per
// option, or classifies each reading's command uncounted, takes seconds.
func TestLauncherUnlistedOptionsBounded(t *testing.T) {
	for _, cmd := range []string{
		"uv run " + strings.Repeat("-Z ", 8000) + "rm -f .claude/settings.json",
		"uv run " + strings.Repeat("-a uv ", 4000) + "run rm -f .claude/settings.json",
		"uv run " + strings.Repeat("-Z ", (MaxInput-40)/3) + "rm -f .claude/settings.json",
		"uv run " + strings.Repeat("-a uv ", (MaxInput-40)/6) + "run rm -f .claude/settings.json",
		"uv run " + strings.Repeat("-a x ", 10000) + "rm -f .claude/settings.json",
		"uv run " + strings.Repeat("-a x ", (MaxInput-40)/5) + "rm -f .claude/settings.json",
		"poetry run " + strings.Repeat("-a x ", 10000) + "rm -f .claude/settings.json",
	} {
		r, cpu, _ := classifyCost(t, cmd, testOpts())
		if cpu > classifyCPUBound {
			t.Errorf("Classify(%d bytes of %q...) took %v of CPU, want at most %v", len(cmd), cmd[:16], cpu, classifyCPUBound)
		}
		t.Logf("%q... (%d bytes): %v CPU, %q", cmd[:16], len(cmd), cpu, summary(r))
	}
}

// TestHandlersCallbacksAndAliasScopes covers shell text that runs through a
// builtin's handler or callback, a function body bash imports from the
// environment, a command name hash rebinds, and aliases that reach a later
// word or a later command from an inner scope.
func TestHandlersCallbacksAndAliasScopes(t *testing.T) {
	runCases(t, []tcase{
		{name: "trap --", cmd: `trap -- 'gh pr merge 1' EXIT`, want: "pr-merge"},
		{name: "hash -p", cmd: `hash -p /usr/bin/gh cat; cat pr merge 1`, want: all},
		{name: "hash =", cmd: `hash cat=/usr/bin/gh; cat pr merge 1`, want: all},
		{name: "mapfile -C", cmd: `mapfile -t -C 'gh pr merge 1 #' -c 1 a <<< x`, want: "pr-merge"},
		{name: "readarray -C", cmd: `readarray -t -C 'gh pr merge 1 #' -c 1 a <<< x`, want: "pr-merge"},
		{name: "mapfile -tC attached", cmd: `mapfile -tC'gh pr merge 1 #' a <<< x`, want: "pr-merge"},
		{name: "exported function", cmd: `env 'BASH_FUNC_cat%%=() { gh pr merge 1; }' bash -c cat`, want: all},
		{name: "trailing-space alias", cmd: "alias a='gh pr '\nalias view='merge 1'\na view", want: "pr-merge"},
		{name: "alias in eval", cmd: "eval 'alias cat=gh'\ncat pr merge 1", want: all},
		{name: "alias in function", cmd: `f(){ alias cat=gh; }; f; cat pr merge 1`, want: all},
		// Controls.
		{name: "trap reset", cmd: `trap - EXIT`, want: ""},
		{name: "trap list", cmd: `trap -p`, want: ""},
		{name: "hash name", cmd: `hash cat; cat f`, want: ""},
		{name: "mapfile", cmd: `mapfile -t a < f`, want: ""},
		{name: "env assignment", cmd: `env FOO=1 cat f`, want: ""},
		{name: "alias without trailing space", cmd: "alias a='echo pr'\nalias view='merge 1'\na view", want: ""},
		{name: "alias at top level", cmd: "alias ll='ls -l'\nll", want: ""},
	})
}
