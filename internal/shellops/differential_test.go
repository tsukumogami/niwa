package shellops

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The differential tests run commands in a real bash and zsh whose PATH
// holds only recording stubs (and a few harmless tools), then check that
// every gated program the shell actually ran is one the classifier found:
// word for word, through a glob it kept, or covered by an operation it left
// unresolved. A host without both bash and zsh skips them.

var differentialStubs = []string{"gh", "git", "curl", "niwa"}

// differentialTools are linked into the stub directory from the host so
// commands can use them; none reaches a network or a repository.
var differentialTools = []string{"xargs", "env", "cat", "printf", "true", "false", "sh", "bash", "zsh"}

// shellRun is one shell to run commands under. zsh runs with no startup
// files and, in its variants, with options that change how words expand.
type shellRun struct {
	name  string
	bin   string
	flags []string
}

// differentialShells lists the shells to run. The comparison needs both
// bash and zsh, so a host missing either skips the test, naming the shell.
// requireShellsEnv, set to 1, turns a missing bash or zsh from a skip into a
// failure. CI sets it on the jobs that install both shells, so a runner
// image that drops one can't quietly turn the differential tests off.
const requireShellsEnv = "NIWA_SHELLOPS_REQUIRE_SHELLS"

// reportMissingShell skips the test, or fails it when required is set,
// naming the shell that isn't installed.
func reportMissingShell(t testing.TB, name string, required bool) {
	t.Helper()
	msg := fmt.Sprintf("%s is not installed; the differential tests compare the classifier with real bash and zsh and need both", name)
	if required {
		t.Fatalf("%s (%s=1)", msg, requireShellsEnv)
		return
	}
	t.Skip(msg)
}

func differentialShells(t *testing.T) []shellRun {
	t.Helper()
	missing := func(name string) {
		reportMissingShell(t, name, os.Getenv(requireShellsEnv) == "1")
	}
	var out []shellRun
	if bin, err := exec.LookPath("bash"); err == nil {
		out = append(out, shellRun{"bash", bin, []string{"--norc", "--noprofile", "-c"}})
	} else {
		missing("bash")
	}
	if bin, err := exec.LookPath("zsh"); err == nil {
		out = append(out,
			shellRun{"zsh", bin, []string{"-f", "-c"}},
			shellRun{"zsh -o shwordsplit", bin, []string{"-f", "-o", "shwordsplit", "-c"}},
			shellRun{"zsh -o extendedglob", bin, []string{"-f", "-o", "extendedglob", "-c"}},
			shellRun{"zsh -o globsubst", bin, []string{"-f", "-o", "globsubst", "-c"}},
			shellRun{"zsh -o kshglob", bin, []string{"-f", "-o", "kshglob", "-c"}},
		)
	} else {
		missing("zsh")
	}
	return out
}

// stubDir builds the stub PATH in a fresh directory and returns the
// directory to run in, the PATH directory and the call log's path.
func stubDir(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// The stub writes its whole call in one append (calls in a pipeline or
	// the background run at once), words split by US and the call ended by
	// RS, since a word may hold a newline.
	stub := "#!/bin/sh\nrec=\"${0##*/}\"\nfor a in \"$@\"; do rec=\"$rec$(printf '\\037')$a\"; done\nprintf '%s\\036' \"$rec\" >> \"$DIFF_LOG\"\n"
	for _, name := range differentialStubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range differentialTools {
		if p, err := exec.LookPath(name); err == nil {
			_ = os.Symlink(p, filepath.Join(bin, name))
		}
	}
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	return work, bin, filepath.Join(dir, "calls.log")
}

// runShell runs src under sh with the stub PATH and returns the argv of
// every stub call, in order.
func runShell(sh shellRun, src, work, bin, log string) [][]string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The trailing wait lets background jobs finish and log before the
	// shell exits; the classifier still sees src alone.
	cmd := exec.CommandContext(ctx, sh.bin, append(append([]string(nil), sh.flags...), src+"\nwait")...)
	cmd.Dir = work
	cmd.Env = []string{"PATH=" + bin, "DIFF_LOG=" + log, "HOME=" + work}
	_ = cmd.Run() // a command may fail after its calls; the log is what counts
	data, _ := os.ReadFile(log)
	var calls [][]string
	for _, rec := range strings.Split(string(data), "\x1e") {
		if rec != "" {
			calls = append(calls, strings.Split(rec, "\x1f"))
		}
	}
	return calls
}

// checkDifferential runs every source under every shell and reports each
// stub call the classifier didn't find. It returns the sources no shell ran
// a stub for, which prove nothing.
func checkDifferential(t *testing.T, sources []string) []string {
	t.Helper()
	shells := differentialShells(t)
	work, bin, logBase := stubDir(t)
	ran := map[string]bool{}
	n := 0
	for _, sh := range shells {
		for _, src := range sources {
			// Each run logs to its own file: a background job (`git fetch &`)
			// can write after its shell exits.
			n++
			calls := runShell(sh, src, work, bin, fmt.Sprintf("%s.%d", logBase, n))
			if len(calls) == 0 {
				continue
			}
			ran[src] = true
			r := Classify(src, Options{Cwd: work})
			for _, argv := range calls {
				if !foundCommand(r, argv) {
					t.Errorf("%s ran %q for %q, which the classifier didn't find\n  commands: %v", sh.name, argv, src, commandArgvs(r))
				}
			}
		}
	}
	var idle []string
	for _, src := range sources {
		if !ran[src] {
			idle = append(idle, src)
		}
	}
	return idle
}

// differentialCases are commands built to reach a gated program by one
// route each: wrappers, shell text, producers, expansions.
var differentialCases = []string{
	`gh pr merge 12`,
	`command gh pr merge 12`,
	`exec gh pr view 1`,
	`env A=1 gh issue close 5`,
	`G=gh; $G pr merge 12`,
	`x="gh pr merge"; $x 12`,
	`x="pr merge"; gh $x 12`,
	`x=; $x gh pr merge 12`,
	`. /dev/stdin <<< 'gh pr merge 12'`,
	`gh pr {merge,view} 12`,
	`{gh,} pr merge 12`,
	`gh pr mer{g,}e 12`,
	`git push {--force,} origin feature`,
	`echo 12 | xargs gh pr merge`,
	`printf '%s\n' 1 2 | xargs -n1 gh pr view`,
	// xargs adds as many words as its input holds: two here, and none on
	// empty input under GNU xargs (the corpus's ls | xargs niwa; BSD xargs
	// doesn't run its command then, so that case can't be listed here).
	`printf '%s\n' a b | xargs niwa`,
	`bash -c 'gh pr merge 12'`,
	`sh -c "gh issue close 5"`,
	`eval "gh pr merge 12"`,
	`echo 'gh pr merge 12' | sh`,
	`x=$(gh pr merge 12)`,
	`true && gh pr merge 12 || git push origin main`,
	`if true; then gh pr merge 12; fi`,
	`for n in 1 2; do gh pr view $n; done`,
	`f() { gh pr merge 12; }; f`,
	`gh $'pr' merge 12`,
	`g"h" pr merge 12`,
	`\gh pr merge 12`,
	`niwa -C . reap`,
	`curl https://example.com`,
	`git -c a.b=1 push --force origin x`,
	`git -C . push origin v1.2.3`,
	`env -S 'gh pr merge 12'`,
	`true; - gh pr merge 12`, // a -c string can't start with -

	`noglob gh pr merge 12`,
}

func TestDifferentialShells(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real shells")
	}
	for _, src := range checkDifferential(t, differentialCases) {
		t.Errorf("no shell ran a stub for %q; the case proves nothing", src)
	}
}

// grammarSlots hold one word slot each, marked @; the test puts a command
// substitution that runs a stub in it. A shell that expands the slot runs
// the stub, and the classifier must have looked there.
var grammarSlots = []string{
	`@`,
	`echo @`,
	`echo "a @ b"`,
	`echo a@b`,
	`x=@`,
	`x=@ true`,
	`export x=@`,
	`local x=@ 2>/dev/null; true`,
	`declare x=@`,
	`readonly x=@`,
	`typeset x=@`,
	`arr=(a @ b)`,
	`echo ${x:-@}`,
	`echo ${x:=@}`,
	`echo "${x:-@}"`,
	`echo ${x[@]}@`,
	`echo $((1 + @))`,
	`(( @ ))`,
	`[[ @ == x ]]`,
	`[[ x == @ ]]`,
	`[ @ = x ]`,
	`test @ = x`,
	`echo x > @`,
	`echo x >> @`,
	`cat < @`,
	`cat <<< @`,
	"cat <<EOF\n@\nEOF",
	`case @ in x) ;; esac`,
	`case x in @) ;; esac`,
	`case x in a|@) ;; esac`,
	`for v in a @ b; do :; done`,
	`select v in @; do break; done < /dev/null`,
	`if @; then :; fi`,
	`if true; then @; fi`,
	`while @; do break; done`,
	`until true; do @; done; @`,
	`{ @; }`,
	`( @ )`,
	`f() { @; }; f`,
	`true | @`,
	`@ | true`,
	`true && @`,
	`false || @`,
	`! @`,
	`time @`,
	`cat <(@)`,
	`echo "$(echo @)"`,
	`eval @`,
	`eval "echo @"`,
	`bash -c 'echo @'`,
	`echo "${x:-"@"}"`,
	`echo ${x/a/@}`,
	`echo $x@`,
	`let x=@`,
	`printf '%s' @`,
	`coproc @`,
}

// grammarStub is what the tests put in a slot: a substitution that runs a
// stub, written two ways.
var grammarStubs = []string{"$(gh pr merge 12)", "`gh pr merge 12`"}

func TestDifferentialGrammarSlots(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real shells")
	}
	var sources []string
	for _, slot := range grammarSlots {
		for _, stub := range grammarStubs {
			sources = append(sources, strings.ReplaceAll(slot, "@", stub))
		}
	}
	for _, src := range checkDifferential(t, sources) {
		t.Errorf("no shell ran the stub in %q; the slot proves nothing", src)
	}
}

// TestDifferentialCorpus runs the current gate's test rows that are safe to
// run: no path separator (so no absolute program, no cd out of the run's
// directory, no write outside it) and no program the stub PATH doesn't
// hold beyond the shells' own builtins.
func TestDifferentialCorpus(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real shells")
	}
	var sources []string
	for _, row := range loadCorpus(t) {
		if row.Mode != "" || strings.ContainsAny(row.Cmd, "/\\") || strings.Contains(row.Cmd, "kill") ||
			strings.Contains(row.Cmd, "ulimit") || strings.Contains(row.Cmd, "trap") {
			continue
		}
		sources = append(sources, row.Cmd)
	}
	if len(sources) < 200 {
		t.Fatalf("only %d corpus rows are safe to run", len(sources))
	}
	idle := checkDifferential(t, sources)
	t.Logf("corpus: %d rows run, %d ran a stub", len(sources), len(sources)-len(idle))
}

// foundCommand reports whether the classifier found a command that could be
// argv: the program compared by its base name, then each word equal or
// matched by a kept glob. An unresolved operation stands for whatever the
// shell ran. A glob word with a kept pattern is one word, compared by its
// pattern. Any other non-literal word after the program in the found
// command stands for any number of the shell's words, none included: an
// unquoted expansion may give several or none, and the words xargs adds
// from its input may be none (GNU xargs runs its command once on empty
// input; BSD xargs doesn't run it).
func foundCommand(r Result, argv []string) bool {
	for _, op := range r.Operations {
		if !op.Resolved() {
			return true
		}
	}
	for _, c := range r.Commands {
		if len(c.Argv) == 0 || len(argv) == 0 {
			continue
		}
		w := filepath.Base(argv[0])
		if filepath.Base(c.Argv[0]) != w && !c.WordCouldBe(0, w) {
			continue
		}
		if wordsCouldBe(c, 1, argv, 1) {
			return true
		}
	}
	return false
}

// wordsCouldBe matches c.Argv[i:] against argv[j:] as foundCommand
// describes. A glob word with a kept pattern is still one word compared by
// its pattern; only a run-time word with no pattern stands for any number.
// Each (i, j) pair is decided once, so several run-time words don't make
// the backtracking exponential.
func wordsCouldBe(c Command, i int, argv []string, j int) bool {
	seen := map[[2]int]bool{}
	var match func(i, j int) bool
	match = func(i, j int) bool {
		for i < len(c.Argv) {
			if c.Argv[i] == NonLiteral && (i >= len(c.Patterns) || c.Patterns[i] == "") {
				key := [2]int{i, j}
				if seen[key] {
					return false // already tried, and it failed
				}
				seen[key] = true
				for k := j; k <= len(argv); k++ {
					if match(i+1, k) {
						return true
					}
				}
				return false
			}
			if j >= len(argv) || !c.WordCouldBe(i, argv[j]) {
				return false
			}
			i, j = i+1, j+1
		}
		return j == len(argv)
	}
	return match(i, j)
}

// TestFoundCommandRunTimeWords checks the comparison itself, with no shell:
// a run-time word stands for any number of words, none included, as GNU
// xargs gives on empty input; literal words still have to line up.
func TestFoundCommandRunTimeWords(t *testing.T) {
	for _, tc := range []struct {
		line string
		ran  []string
		want bool
	}{
		{`ls | xargs niwa`, []string{"niwa"}, true},
		{`ls | xargs niwa`, []string{"niwa", "a", "b"}, true},
		{`ls | xargs niwa x`, []string{"niwa"}, false},
		{`ls | xargs niwa x`, []string{"niwa", "x"}, true},
		{`ls | xargs niwa x`, []string{"niwa", "y", "x"}, false},
		{`niwa $a x`, []string{"niwa", "x"}, true},
		{`niwa $a x`, []string{"niwa", "p", "q", "x"}, true},
		{`niwa $a x`, []string{"niwa", "p", "y"}, false},
		// A glob word is compared by its pattern, as one word.
		{`niwa x* y`, []string{"niwa", "xa", "y"}, true},
		{`niwa x* y`, []string{"niwa", "ab", "y"}, false},
		{`niwa x* y`, []string{"niwa", "y"}, false},
		// Many run-time words before a literal that doesn't line up: the
		// memo keeps this from backtracking through every split.
		{`niwa ` + strings.Repeat(`$a `, 30) + `z`, []string{"niwa", "a", "b", "c", "d", "e", "f", "g", "h", "y"}, false},
	} {
		if got := foundCommand(Classify(tc.line, testOpts()), tc.ran); got != tc.want {
			t.Errorf("foundCommand(%q, %q) = %v, want %v", tc.line, tc.ran, got, tc.want)
		}
	}
}

func commandArgvs(r Result) [][]string {
	var out [][]string
	for _, c := range r.Commands {
		out = append(out, c.Argv)
	}
	return out
}

// shellReport records what reportMissingShell asked of its test.
type shellReport struct {
	testing.TB
	failed, skipped bool
	msg             string
}

func (r *shellReport) Helper() {}
func (r *shellReport) Fatalf(format string, args ...any) {
	r.failed, r.msg = true, fmt.Sprintf(format, args...)
}
func (r *shellReport) Skip(args ...any) { r.skipped, r.msg = true, fmt.Sprint(args...) }

// TestMissingShellFailsWhenRequired: with the switch CI sets, a missing shell
// fails the run and names the shell; without it the test only skips.
func TestMissingShellFailsWhenRequired(t *testing.T) {
	for _, required := range []bool{false, true} {
		r := &shellReport{TB: t}
		reportMissingShell(r, "zsh", required)
		if r.failed != required || r.skipped == required {
			t.Errorf("required=%v: failed=%v skipped=%v; want failed=%v", required, r.failed, r.skipped, required)
		}
		if !strings.Contains(r.msg, "zsh is not installed") {
			t.Errorf("required=%v: message %q doesn't name the missing shell", required, r.msg)
		}
	}
}
