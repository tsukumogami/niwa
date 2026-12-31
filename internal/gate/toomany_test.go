package gate

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// decideFor is the verdict a session gets for what readAll found.
func decideFor(in Input, b Binding) Verdict { return Decide(in, Floor(), binder(b), "default") }

// readAll makes every reading of cmd the hook makes, in the hook's order. What
// they find is the same for each session.
func readAll(cmd, shell, dir string, env PathEnv) Input {
	o := Floor().ShellopsOptions()
	o.Cwd, o.Shell, o.Home, o.HomeOf = dir, shell, env.Home, LookupHome
	r := ClassifyLine(cmd, o)
	env.Cwd = dir
	ws := append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
	writes := ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(cmd, r) }, env)
	added := LineDirWrites(cmd, o, r, ws, env, time.Minute)
	added = append(added, UnknownNameWrites(cmd, o, r, env, time.Minute)...)
	added = append(added, TakeWrites(cmd, o, r, env, time.Minute)...)
	added = append(added, TreeWrites(r, slices.Concat(writes, added), env, time.Minute)...)
	added = append(added, SecretReads(cmd, o, r, env)...)
	ops := slices.Concat(r.Operations, writes, ResolveRefs(r.Refs), added)
	return Input{Operations: ops, Commands: r.Commands, Instance: env.Instance, Text: cmd}
}

// manyCase is a line and what every session gets for it: VerdictNone, the
// reason of the limit it is refused for, or VerdictDeny for a refusal that
// names a file, as below every limit.
type manyCase struct{ name, line, want string }

// manyCases checks each case in both shells and for each kind of session. The
// cases run side by side, one for each processor, and all have ended when it
// returns, so a caller may change files and package variables between calls. A
// case only reads them.
func manyCases(t *testing.T, env PathEnv, cases []manyCase) {
	t.Helper()
	limits := []string{reasonLoopNames, reasonLoopWork, reasonBraceWords, reasonLinkMany}
	check := func(t *testing.T, c manyCase) {
		for _, shell := range sedWriteShells {
			read := readAll(c.line, shell, env.Instance, env)
			for _, s := range sedWriteSessions() {
				v := decideFor(read, s.b)
				got := v.Verdict
				for _, why := range limits {
					if v.LogReason == logText(why) {
						got += " " + why
					}
				}
				want := c.want
				if slices.Contains(limits, want) {
					want = VerdictDeny + " " + want
				}
				if got != want {
					t.Errorf("%s, %s: %.100q: %.120q (rule %q, reason %.200q), want %.120q", shell, s.name, c.line, got, v.Rule, v.Reason, want)
				}
			}
		}
	}
	var wg sync.WaitGroup
	turns := make(chan struct{}, runtime.GOMAXPROCS(0))
	for _, c := range cases {
		turns <- struct{}{}
		wg.Go(func() {
			defer func() { <-turns }()
			t.Run(c.name, func(t *testing.T) { check(t, c) })
		})
	}
	wg.Wait()
}

// manyFixture is protectFixture with a server file at the instance's top, and
// links to the settings file in its out folder and beside it.
func manyFixture(t *testing.T) PathEnv {
	t.Helper()
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, ".mcp.json"), "{}\n")
	writeFile(t, filepath.Join(inst, "out", "a"), "x\n")
	for _, l := range []string{filepath.Join("out", "s1"), "l70"} {
		if err := os.Symlink(filepath.Join(inst, ".claude", "settings.json"), filepath.Join(inst, l)); err != nil {
			t.Fatal(err)
		}
	}
	return env
}

// numbered is n names after each other: p0 p1 ...
func numbered(p string, n int) string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("%s%d", p, i)
	}
	return strings.Join(names, " ")
}

// braceList is a brace list of n numbered words and then last.
func braceList(n int, last string) string {
	return "{" + strings.ReplaceAll(numbered("a", n), " ", ",") + "," + last + "}"
}

func forLoop(items, body string) string {
	return "for d in " + items + "; do " + body + "; done"
}

// deepLoops is do in n loops, each inside the one before.
func deepLoops(n int, do string) string {
	body := strings.Repeat("true; ", 5) + do
	for i := n - 1; i >= 0; i-- {
		body = fmt.Sprintf("for a%d in x; do %s; done", i, body)
	}
	return body
}

// A loop whose body writes more paths through its variable than the gate
// checks is refused, wherever the loop is in the line.
func TestLoopWithTooManyNamesRefused(t *testing.T) {
	const (
		max   = shellops.MaxLoopNames
		inDir = `(cd "$d" && cp x settings.json)`
		part  = `cp x .m$d.json`
	)
	past := forLoop(numbered("d", max)+" .claude", inDir)
	manyCases(t, manyFixture(t), []manyCase{
		{"a folder", past, reasonLoopNames},
		{"a folder, first in the list", forLoop(".claude "+numbered("d", max), inDir), reasonLoopNames},
		{"a folder, at the limit", forLoop(numbered("d", max-1)+" .claude", inDir), VerdictDeny},
		{"part of a name", forLoop(numbered("d", max)+" cp", part), reasonLoopNames},
		{"part of a name, at the limit", forLoop(numbered("d", max-1)+" cp", part), VerdictDeny},
		{"a name in home", forLoop(numbered("d", max)+" .zshrc", `cp x "$HOME/$d"`), reasonLoopNames},
		{"a name in home, at the limit", forLoop(numbered("d", max-1)+" .zshrc", `cp x "$HOME/$d"`), VerdictDeny},
		{"a link", forLoop(numbered("d", max)+" s1", `cp x out/$d`), reasonLoopNames},
		{"a link, at the limit", forLoop(numbered("d", max-1)+" s1", `cp x out/$d`), VerdictDeny},
		{"a pattern", forLoop(numbered("d", max)+" .claude", `rm -f "$d"/*.json`), reasonLoopNames},
		{"a pattern, at the limit", forLoop(numbered("d", max-1)+" .claude", `rm -f "$d"/*.json`), VerdictDeny},
		{"a pattern in a redirection", forLoop(numbered("d", max)+" .claude", `echo x > "$d"/set*.json`), reasonLoopNames},
		{"a loop in a loop", "for a in " + numbered("a", 16) + "; do " + forLoop(numbered("d", 16)+" cp", `cp x $a/.m$d.json`) + "; done", reasonLoopNames},
		{"a loop in a loop, at the limit", "for a in " + numbered("a", 16) + "; do " + forLoop(numbered("d", 15)+" cp", `cp x $a/.m$d.json`) + "; done", VerdictDeny},

		{"in a shell's text", "bash -c '" + past + "'", reasonLoopNames},
		{"in eval", "eval '" + past + "'", reasonLoopNames},
		{"in a function", "f() { " + forLoop(numbered("d", max)+" cp", part) + "; }; f", reasonLoopNames},
		{"over a function's words", "f() { " + forLoop(`"$@"`, inDir) + "; }; f " + numbered("d", max) + " .claude", reasonLoopNames},
		{"in a substitution", "echo $(" + past + ")", reasonLoopNames},
		{"after a background command", "D=1 & " + past + "; wait", reasonLoopNames},
		{"in another loop", "while true; do " + past + "; done", reasonLoopNames},

		// Refused whatever the items are.
		{"plain names", forLoop(numbered("d", max+1), `cp x out/$d`), reasonLoopNames},
		{"plain names, at the limit", forLoop(numbered("d", max), `cp x out/$d`), VerdictNone},
		{"the whole name and part of one", forLoop(numbered("d", max+1), `rm "$d"; cp x "$d.b"`), reasonLoopNames},

		{"prints the path", forLoop(numbered("d", max+50), `echo "$d"/settings.json`), VerdictNone},
		{"prints part of a name", forLoop(numbered("d", max)+" cp", `echo .m$d.json`), VerdictNone},
		{"reads a path", forLoop(numbered("d", max+50), `cat docs/$d.md`), VerdictNone},
		{"copies from the path", forLoop(numbered("d", max+50), `cp docs/$d.json out/`), VerdictNone},
		{"copies from a pattern", forLoop(numbered("d", max+50), `cp "$d"/*.c out/`), VerdictNone},
		{"the whole name", forLoop(numbered("d", max+50), `rm "$d"`), VerdictNone},
		{"the whole name, beside $HOME", forLoop(numbered("d", max+50), `rm "$d"; echo "$HOME"`), VerdictNone},
		{"the whole name, one in $HOME", forLoop(numbered("d", max)+` "$HOME/a"`, `rm "$d"`), VerdictNone},
		{"the whole name, one in $HOME, at the limit", forLoop(numbered("d", max-1)+` "$HOME/a"`, `rm "$d"`), VerdictNone},
		{"the whole name, one in $PWD", forLoop(numbered("d", max)+` "$PWD/a"`, `rm "$d"`), VerdictNone},
		{"the whole name, protected", forLoop(numbered("d", max+50)+" .claude/settings.json", `rm "$d"`), VerdictDeny},
	})
}

// A loop over whole paths is judged item by item. Only the items that hold
// $HOME or $PWD count towards the limit.
func TestLoopOverWholePathsWithHome(t *testing.T) {
	const max = shellops.MaxLoopNames
	// in is n items below dir.
	in := func(dir string, n int) string {
		return `"` + dir + `/` + strings.ReplaceAll(numbered("a", n), " ", `" "`+dir+`/`) + `"`
	}
	plain := numbered("d", 150)
	var cases []manyCase
	bodies := []string{`rm "$d"`, `cp x "$d"`, `rm "$d"; echo x > "$d"`}
	for _, body := range bodies {
		for _, c := range []manyCase{
			{"in home, protected", `"$HOME/.zshrc"`, VerdictDeny},
			{"in $PWD, protected", `"$PWD/.mcp.json"`, VerdictDeny},
			{"in home", `"$HOME/a"`, VerdictNone},
			{"in $PWD", `"$PWD/a"`, VerdictNone},
			{"at the limit in home", in("$HOME", max), VerdictNone},
			{"at the limit in $PWD", in("$PWD", max), VerdictNone},
			{"at the limit, one protected", in("$HOME", max-1) + ` "$HOME/.zshrc"`, VerdictDeny},
			{"past the limit in home", in("$HOME", max+1), reasonLoopNames},
			{"past the limit in $PWD", in("$PWD", max+1), reasonLoopNames},
			{"past the limit in both", in("$HOME", max/2) + " " + in("$PWD", max/2+1), reasonLoopNames},
		} {
			places := map[string]string{"middle": plain + " " + c.line + " " + numbered("e", 150)}
			if body == bodies[0] {
				places["first"] = c.line + " " + plain + " " + numbered("e", 150)
				places["last"] = plain + " " + numbered("e", 150) + " " + c.line
			}
			for where, items := range places {
				cases = append(cases, manyCase{c.name + ", " + where + ", " + body, forLoop(items, body), c.want})
			}
		}
	}
	part := forLoop(numbered("p", max-1), `cp x out/$d`)
	one, two := `"$HOME/a"`, `"$HOME/a" "$HOME/b"`
	// The pattern counts for every item once the write counts.
	const reads = `rm "$d"; ls "$d"/*.c`
	manyCases(t, manyFixture(t), append(cases,
		manyCase{"a pattern read beside it", forLoop(numbered("d", 300), reads), VerdictNone},
		manyCase{"a pattern read beside it, one in home", forLoop(numbered("d", 300)+" "+one, reads), reasonLoopNames},
		manyCase{"with another loop, at the limit", part + "; " + forLoop(plain+" "+one, `rm "$d"`), VerdictNone},
		manyCase{"with another loop, past it", part + "; " + forLoop(plain+" "+two, `rm "$d"`), reasonLoopNames},
	))
}

// So is a line whose loops name too many together.
func TestLoopsWithTooManyNamesTogetherRefused(t *testing.T) {
	const part = `cp x .m$d.json`
	first := func(n int) string { return "for f in " + numbered("f", n) + "; do cp a out/$f; done" }
	seven := "a b c d e f cp"
	manyCases(t, manyFixture(t), []manyCase{
		{"part of a name", first(250) + "; " + forLoop(seven, part), reasonLoopNames},
		{"part of a name, at the limit", first(249) + "; " + forLoop(seven, part), VerdictDeny},
		{"a folder", first(250) + "; " + forLoop("a b c d e f .claude", `(cd "$d" && cp x settings.json)`), reasonLoopNames},
		{"a name in home", first(250) + "; " + forLoop("a b c d e f .zshrc", `cp x "$HOME/$d"`), reasonLoopNames},
		{"the first in a shell's text", "bash -c '" + first(250) + "'; " + forLoop(seven, part), reasonLoopNames},
		{"the second in a shell's text", first(250) + "; bash -c '" + forLoop(seven, part) + "'", reasonLoopNames},
		{"the first in a function", "f() { " + first(250) + "; }; f; " + forLoop(seven, part), reasonLoopNames},
		{"plain names", first(250) + "; " + forLoop("a b c d e f g", `cp x out/$d`), reasonLoopNames},
		{"plain names, at the limit", first(249) + "; " + forLoop("a b c d e f g", `cp x out/$d`), VerdictNone},
		{"the second prints", first(250) + "; " + forLoop(seven, `echo .m$d.json`), VerdictNone},
		{"the second takes the whole name", first(250) + "; " + forLoop("a b c d e f g", `rm "$d"`), VerdictNone},
	})
}

// A line whose loops take more work to read than the gate gives them is
// refused, whatever their items are.
func TestLoopsTooLongToReadRefused(t *testing.T) {
	const (
		part   = `cp x .m$d.json`
		inDir  = `(cd "$d" && cp x settings.json)`
		secret = `cat "$d"/settings.json`
		prints = `echo "$HOME"`
	)
	text := func(n int) string { return strings.Repeat("a", n) }
	bytes := func(do string, n int) string {
		return "for a in " + numbered("a", 200) + "; do " + do + " out/$a/" + text(n) + "; done"
	}
	cases := []manyCase{
		{"long paths", bytes("cp x", 22000), reasonLoopWork},
		{"shorter paths, then part of a name", bytes("cp x", 2000) + "; " + forLoop("cp", part), VerdictDeny},
		{"shorter paths, then a read", bytes("cp x", 2000) + "; " + forLoop(".claude", secret), VerdictDeny},
		{"shorter paths, then a plain name", bytes("cp x", 2000) + "; " + forLoop("b", part), VerdictNone},
		{"long paths printed", bytes("echo", 22000) + "; " + forLoop("cp", `echo .m$d.json`), VerdictNone},

		{"deep loops", deepLoops(7, "cp x out/$a0"), reasonLoopWork},
		{"fewer loops, then part of a name", deepLoops(5, "cp x out/$a0") + "; " + forLoop("cp", part), VerdictDeny},
		{"fewer loops, then a plain name", deepLoops(5, "cp x out/$a0") + "; " + forLoop("b", part), VerdictNone},
		{"deep loops that print", deepLoops(7, "echo out/$a0") + "; " + forLoop("cp", `echo .m$d.json`), VerdictNone},

		// One loop that is too much work by itself.
		{"long paths, the last folder", forLoop(numbered("d", 250)+" .niwa", `(cd "$d" && cp x `+text(18000)+`)`), reasonLoopWork},
		{"long paths, the first folder", forLoop(".niwa "+numbered("d", 250), `(cd "$d" && cp x `+text(18000)+`)`), VerdictDeny},
		{"short paths, the last folder", forLoop(numbered("d", 250)+" .niwa", `(cd "$d" && cp x `+text(180)+`)`), VerdictDeny},
		{"short paths, plain folders", forLoop(numbered("d", 251), `(cd "$d" && cp x `+text(180)+`)`), VerdictNone},
		{"long paths, a second write", forLoop(numbered("d", 120)+" cp", "cp x out/$d/"+text(40000)+"; "+part), reasonLoopWork},
		{"short paths, a second write", forLoop(numbered("d", 120)+" cp", "cp x out/$d/"+text(400)+"; "+part), VerdictDeny},
		{"long paths, a read", forLoop(numbered("d", 250)+" .claude", `cat "$d"/`+text(20000)+` "$d"/settings.json`), reasonLoopWork},
		{"short paths, a read", forLoop(numbered("d", 250)+" .claude", `cat "$d"/`+text(200)+` "$d"/settings.json`), VerdictDeny},
		{"short paths, a plain read", forLoop(numbered("d", 251), `cat "$d"/`+text(200)+` "$d"/notes.md`), VerdictNone},
		{"long paths printed in full", forLoop(numbered("d", 250)+" .niwa", `(cd "$d" && echo x `+text(18000)+`)`), VerdictNone},
	}
	// The loops before it only print, so what is refused is the last one.
	for _, c := range []struct {
		name, items, body, want string // want: with fewer loops before it
	}{
		{"part of a name", "cp", part, VerdictDeny},
		{"part of a name, plain", "b", part, VerdictNone},
		{"part of a name in $PWD", "cp", `rm -f "$PWD/.m$d.json"`, VerdictDeny},
		{"part of a name, find", "cp", `find "$PWD/.m$d.json" -delete`, VerdictDeny},
		{"a folder", ".claude", inDir, VerdictDeny},
		{"a folder in $PWD", ".claude", `(cd "$PWD/$d"; rm -f settings.json)`, VerdictDeny},
		{"a read", ".claude", secret, VerdictDeny},
		{"a redirection", "cp", `echo x > .m$d.json`, VerdictDeny},
	} {
		cases = append(cases,
			manyCase{"loops that print, then " + c.name, deepLoops(7, prints) + "; " + forLoop(c.items, c.body), reasonLoopWork},
			manyCase{"fewer loops that print, then " + c.name, deepLoops(5, prints) + "; " + forLoop(c.items, c.body), c.want})
	}
	for name, body := range map[string]string{
		"a loop that prints":            `echo "$HOME/.m$d.json"`,
		"a loop that tests and prints":  `[ -f "$HOME/$d" ] && printf '%s\n' "$d" >&2 || true`,
		"a loop that prints to nowhere": `echo "$HOME/$d" > /dev/null 2>&1`,
	} {
		cases = append(cases, manyCase{"loops that print, then " + name, deepLoops(7, prints) + "; " + forLoop("cp", body), VerdictNone})
	}
	manyCases(t, manyFixture(t), cases)
}

// A command that is given a brace list with more words than the gate expands,
// or one too long to expand, is refused unless it only prints.
func TestBraceListWithTooManyWordsRefused(t *testing.T) {
	const past, at = 64, 63 // words before the last one
	long := func(n int, last string) string { return "{" + strings.Repeat("a", n) + "," + last + "}" }
	cases := []manyCase{
		{"rm, plain names at the limit", "rm -f " + braceList(at, "b"), VerdictNone},
		{"rm, plain names", "rm -f " + braceList(past, "b"), reasonBraceWords},
		{"rm, two lists at the limit", "rm -f " + braceList(40, "b") + " " + braceList(40, ".mcp.json"), VerdictDeny},
		{"rm, two plain lists at the limit", "rm -f " + braceList(40, "b") + " " + braceList(40, "c"), VerdictNone},
		{"a read, plain names at the limit", "cat " + braceList(at, "b"), VerdictNone},
		{"long words", "rm -f " + long(17000, ".mcp.json"), reasonBraceWords},
		{"shorter words", "rm -f " + long(1700, ".mcp.json"), VerdictDeny},
		{"shorter plain words", "rm -f " + long(1700, "b"), VerdictNone},
		{"beside a word known only at run time", `rm -f "$D"/` + braceList(past, ".mcp.json"), reasonBraceWords},
		{"a redirection beside such a word", `echo x > "$D"/` + braceList(past, ".mcp.json"), reasonBraceWords},
		{"copied from", "cp docs/" + braceList(80, "b") + " out/", reasonBraceWords},
		{"copied from, at the limit", "cp docs/" + braceList(at, "b") + " out/", VerdictNone},
		{"added to git", "git add " + braceList(80, "b"), reasonBraceWords},
		{"added to git, at the limit", "git add " + braceList(at, "b"), VerdictNone},
		{"echo as another command", "alias echo='rm -f'; echo " + braceList(past, ".mcp.json"), reasonBraceWords},
		{"echo as a function", `echo() { rm -f "$@"; }; echo ` + braceList(past, ".mcp.json"), reasonBraceWords},

		{"on another host", "ssh h 'rm -f " + braceList(80, "b") + "'", VerdictNone},
		{"printed", "echo " + braceList(80, ".mcp.json"), VerdictNone},
		{"printed with a format", `printf '%s\n' ` + braceList(80, ".mcp.json"), VerdictNone},
		{"printed through command", "command echo " + braceList(80, ".mcp.json"), VerdictNone},
		{"long words printed", "echo " + long(17000, ".mcp.json"), VerdictNone},
		{"quoted, so one name", "rm -f '" + braceList(80, "b") + "'", VerdictNone},
	}
	for _, c := range []struct{ name, form, last string }{
		{"rm", "rm -f %s", ".mcp.json"},
		{"rm in a folder", "rm -f %s/settings.json", ".claude"},
		{"tee", "tee %s < x", ".mcp.json"},
		{"touch", "touch %s", ".mcp.json"},
		{"mv", "mv %s out/", ".mcp.json"},
		{"sed -i", "sed -i s/a/b/ %s", ".mcp.json"},
		{"cat", "cat %s", ".mcp.json"},
		{"dd's output", "dd if=x of=%s", ".mcp.json"},
		{"dd's input", "dd if=%s", ".mcp.json"},
		{"grep's pattern file", "grep -f%s x", ".mcp.json"},
		{"grep's pattern file, the long option", "grep --file=%s x", ".mcp.json"},
		{"cp's folder", "cp --target-directory=%s x", ".claude"},
		{"git rm", "git rm -f %s", ".mcp.json"},
		{"find -delete", "find %s -delete", ".mcp.json"},
		{"find -exec", "find %s -exec rm {} +", ".mcp.json"},
		{"an interpreter", "python3 x.py %s", ".mcp.json"},
		{"an alias", "alias r='rm -f'; r %s", ".mcp.json"},
		{"a redirection from it", "cat < %s", ".mcp.json"},
		{"a redirection to it", "echo x > %s", ".mcp.json"},
		{"a redirection to its end", "echo x >> %s", ".mcp.json"},
		{"a redirection of errors to it", "echo x 2> %s", ".mcp.json"},
		{"after an assignment", "X=1 rm -f %s", ".mcp.json"},
		{"behind env", "env X=1 rm -f %s", ".mcp.json"},
		{"behind command", "command rm -f %s", ".mcp.json"},
		{"xargs", "echo x | xargs tee %s", ".mcp.json"},
		{"a function's words", `f() { rm -f "$@"; }; f %s`, ".mcp.json"},
		{"a shell's words", `bash -c 'rm -f "$@"' _ %s`, ".mcp.json"},
		{"in a shell's text", "bash -c 'rm -f %s'", ".mcp.json"},
		{"in eval", "eval 'rm -f %s'", ".mcp.json"},
		{"in a function", "f() { rm -f %s; }; f", ".mcp.json"},
		{"in a substitution", "echo $(rm -f %s)", ".mcp.json"},
		{"argv", `argv=(%s); rm -f "$@"`, ".mcp.json"},
		{"set, then part of a name read", "set -- %s; for d; do cat .m$d.json; done", "cp"},
		{"set, then part of a name in $PWD", `set -- %s; for d; do rm -f "$PWD/.m$d.json"; done`, "cp"},
		{"set, then a folder", "set -- %s; for d; do (cd $d; rm -f settings.json); done", ".claude"},
		{"set, then a read in a folder", "set -- %s; for d; do cat $d/settings.json; done", ".claude"},
	} {
		cases = append(cases,
			manyCase{c.name, fmt.Sprintf(c.form, braceList(past, c.last)), reasonBraceWords},
			manyCase{c.name + ", at the limit", fmt.Sprintf(c.form, braceList(at, c.last)), VerdictDeny})
	}
	manyCases(t, manyFixture(t), cases)
}

// A range with more words than the gate expands is refused where a command
// that writes or reads files is given it, a redirection or set.
func TestRangeWithTooManyWordsRefused(t *testing.T) {
	cases := []manyCase{
		{"the second of a shell's words", `bash -c 'tee "$2" < x' _ l{71..2}`, reasonBraceWords},
		{"the second of a shell's words, at the limit", `bash -c 'tee "$2" < x' _ l{71..8}`, VerdictDeny},
		{"plain names, at the limit", "rm -f f{1..64}", VerdictNone},
		{"plain names", "rm -f f{1..65}", reasonBraceWords},
		{"part of a name", "rm -f .m{a..z}p.json", VerdictDeny},
		{"two ranges multiplied", "rm -f .{a..z}{a..z}p.json", reasonBraceWords},
		{"in one word of a list", "rm -f {x,l}{1..70}", reasonBraceWords},
		{"in one word of a list, a pattern", "rm -f {x,l}{1..70}@(.json)", reasonBraceWords},
		{"in one word of a list, at the limit", "tee {x,l}{39..70} < x", VerdictDeny},
		{"below a folder known only at run time", `rm -f "$D"/l{1..70}`, reasonBraceWords},
		{"a redirection below such a folder", `echo x > "$D"/l{1..70}`, reasonBraceWords},
		{"a plain read", "head -n {1..100} x", reasonBraceWords},

		{"printed", "echo l{1..70}", VerdictNone},
		{"printed in columns", `printf '%s\t' {1..100}`, VerdictNone},
		{"counted by another program", "seq {1..100}", VerdictNone},
		{"added to git", "git add f{1..100}", VerdictNone},
		{"on another host", "ssh h 'rm -f l{1..70}'", VerdictNone},
		{"quoted, so one name", "rm -f 'l{1..70}'", VerdictNone},
	}
	for _, c := range []struct{ name, form string }{
		{"tee", "tee %s < x"},
		{"dd's output", "dd if=x of=%s"},
		{"dd's input", "dd if=%s"},
		{"cat", "cat %s"},
		{"grep's pattern file", "grep -f%s x"},
		{"grep's pattern file, the long option", "grep --file=%s x"},
		{"cp's folder", "cp --target-directory=%s x"},
		{"git rm", "git rm -f %s"},
		{"find -delete", "find %s -delete"},
		{"find -exec", "find %s -exec tee {} +"},
		{"sed -i", "sed -i s/a/b/ %s"},
		{"an alias", "alias r=tee; r %s"},
		{"a redirection to it", "echo x > %s"},
		{"a redirection of output and errors to it", "echo x >& %s"},
		{"a redirection from it", "cat < %s"},
		{"after an assignment", "X=1 tee %s"},
		{"behind env", "env X=1 tee %s"},
		{"xargs", "echo x | xargs tee %s"},
		{"a function's words", `f() { rm -f "$@"; }; f %s`},
		{"a shell's words", `bash -c 'rm -f "$@"' _ %s`},
		{"a shell's words, read", `bash -c 'cat "$@"' _ %s`},
		{"in a shell's text", "bash -c 'rm -f %s'"},
		{"in eval", "eval 'rm -f %s'"},
		{"in a function", "f() { tee %s; }; f"},
		{"argv", `argv=(%s); tee "$@" < x`},
		{"set, then a loop", `set -- %s; for d; do rm -f "$d"; done`},
		{"set, then a read", `set -- %s; cat "$@"`},
	} {
		cases = append(cases,
			manyCase{c.name, fmt.Sprintf(c.form, "l{1..70}"), reasonBraceWords},
			manyCase{c.name + ", at the limit", fmt.Sprintf(c.form, "l{7..70}"), VerdictDeny})
	}
	manyCases(t, manyFixture(t), cases)
}

// A loop over such a list is refused unless its body only prints, and one
// over such a range when a command in it writes or reads files through the
// variable.
func TestLoopOverTooManyBraceWordsRefused(t *testing.T) {
	const past, at = 64, 63
	cases := []manyCase{
		{"plain names, at the limit", forLoop(braceList(at, "b"), `cp x out/$d`), VerdictNone},
		{"printed", forLoop(braceList(80, "settings.json"), `echo .claude/$d`), VerdictNone},
		{"tested and printed", forLoop(braceList(80, "settings.json"), `[ -f .claude/$d ] && echo $d`), VerdictNone},
		{"echo as a function", `echo() { rm -f "$1"; }; ` + forLoop(braceList(past, ".mcp.json"), `echo $d`), reasonBraceWords},
		{"echo as another command", `alias echo='rm -f'; ` + forLoop(braceList(past, ".mcp.json"), `echo $d`), reasonBraceWords},
		{"an assignment", forLoop(braceList(past, ".mcp.json"), `x=$d`) + `; rm -f "$x"`, reasonBraceWords},
		{"an assignment before a command", forLoop(braceList(past, ".mcp.json"), `x=$d echo $d`), reasonBraceWords},
		{"a declare", forLoop(braceList(past, ".mcp.json"), `declare x=$d`) + `; rm -f "$x"`, reasonBraceWords},

		{"a range counted", forLoop("{1..100}", `echo $d`), VerdictNone},
		{"a range of tries", forLoop("{1..100}", `make && break; sleep 1`), VerdictNone},
		{"a range of lines read", forLoop("{1..100}", `head -n $d x`), reasonBraceWords},
		{"a range of lines read, at the limit", forLoop("{1..64}", `head -n $d x`), VerdictNone},
		{"a range of folders", forLoop("{1..70}", `(cd l$d; cat settings.json)`), reasonBraceWords},
	}
	for _, c := range []struct{ name, last, body string }{
		{"a file in a folder", "settings.json", `cp x .claude/$d`},
		{"a folder", ".claude", `cp x "$d"/settings.json`},
		{"a folder gone into", ".claude", `(cd "$d" && cp x settings.json)`},
		{"part of a name", "cp", `cp x .m$d.json`},
		{"part of a name in $PWD", "cp", `cp x "$PWD/.m$d.json"`},
		{"the whole name", ".mcp.json", `rm -f "$d"`},
		{"a read", ".mcp.json", `cat "$d"`},
		{"dd's output", ".mcp.json", `dd if=x of=$d`},
		{"a redirection", ".mcp.json", `echo x > $d`},
	} {
		cases = append(cases,
			manyCase{c.name, forLoop(braceList(past, c.last), c.body), reasonBraceWords},
			manyCase{c.name + ", at the limit", forLoop(braceList(at, c.last), c.body), VerdictDeny})
	}
	for _, c := range []struct{ name, body string }{
		{"tee", `tee l$d < x`},
		{"in $PWD", `tee "$PWD/l$d" < x`},
		{"dd's output", `dd if=x of=l$d`},
		{"a redirection", `echo x > l$d`},
		{"a read", `cat l$d`},
		{"grep's pattern file", `grep -fl$d x`},
		{"find -delete", `find l$d -delete`},
		{"a loop in it", `for e in a; do tee l$d; done`},
	} {
		cases = append(cases,
			manyCase{"a range, " + c.name, forLoop("{1..70}", c.body), reasonBraceWords},
			manyCase{"a range, " + c.name + ", at the limit", forLoop("{7..70}", c.body), VerdictDeny})
	}
	manyCases(t, manyFixture(t), cases)
}

// A git clean -x or git stash --all given such a range, or run in a folder
// named by one, is refused, in a loop over one too.
func TestIgnoredFilesOfTooManyFoldersRefused(t *testing.T) {
	env := manyFixture(t)
	for _, f := range []string{"repo/.git/HEAD", "repo/p70/.claude/settings.json", "repo/p70/x"} {
		writeFile(t, filepath.Join(env.Instance, f), "{}\n")
	}
	in := func(line string) string { return "cd repo && " + line }
	cases := []manyCase{
		{"cleaned without the ignored files", in("git clean -fd p{1..70}"), VerdictNone},
		{"stashed without the ignored files", in("git stash push p{1..70}"), VerdictNone},
		{"a dry run", in("git clean -xfdn p{1..70}"), VerdictNone},
		{"cleaned in a loop without the ignored files", in(forLoop("{1..70}", "git -C p$d clean -fd")), VerdictNone},
		{"a folder gone into, cleaned without the ignored files", in("cd p{1..70}; git clean -fd"), VerdictNone},
		{"another git command in the folder", in(forLoop("{1..70}", "git -C p$d status")), VerdictNone},
	}
	for _, c := range []struct{ name, form string }{
		{"cleaned by git", "git clean -xfd p%s"},
		{"cleaned by git, the option last", "git clean p%s -xfd"},
		{"cleaned by git, in $PWD", `git clean -xfd "$PWD"/p%s`},
		{"cleaned by git, in a shell's text", "bash -c 'git clean -xfd p%s'"},
		{"cleaned by git, in a function", "f() { git clean -xfd p%s; }; f"},
		{"cleaned by git, through its alias", "git -c alias.w='clean -xfd' w p%s"},
		{"cleaned by git, through its alias for a shell's text", "git -c alias.w='!git clean -xfd' w p%s"},
		{"cleaned by git, run by parallel", "parallel git clean -xfd p{} ::: %s"},
		{"cleaned by git, a function's words", `f() { git clean -xfd "$@"; }; f p%s`},
		{"cleaned by git, a shell's words", `bash -c 'git clean -xfd "$@"' _ p%s`},
		{"cleaned by git, set before", `set -- p%s; git clean -xfd "$@"`},
		{"stashed by git", "git stash push --all p%s"},
		{"a folder gone into, cleaned by git", "cd p%s; git clean -xfd"},
		{"a folder gone into, stashed by git", "cd p%s; git stash --all"},
		{"a loop, cleaned by git", "for d in %s; do git clean -xfd p$d; done"},
		{"a loop, cleaned by git in the folder", "for d in %s; do git -C p$d clean -xfd; done"},
		{"a loop, cleaned by git in the folder, in $PWD", `for d in %s; do git -C "$PWD/p$d" clean -xfd; done`},
		{"a loop, cleaned by git in a folder gone into", "for d in %s; do (cd p$d && git clean -xfd); done"},
		{"a loop, stashed by git", "for d in %s; do git stash push --all p$d; done"},
		{"a loop, stashed by git in the folder", "for d in %s; do git -C p$d stash --all; done"},
	} {
		cases = append(cases,
			manyCase{c.name, in(fmt.Sprintf(c.form, "{1..70}")), reasonBraceWords},
			manyCase{c.name + ", at the limit", in(fmt.Sprintf(c.form, "{7..70}")), VerdictDeny})
	}
	manyCases(t, env, cases)
}

// lowerAnchorFiles sets the files the hard-link check collects to a number a
// test can make, and returns it.
func lowerAnchorFiles(t *testing.T) int {
	t.Helper()
	old := maxAnchorFiles
	maxAnchorFiles = 100
	t.Cleanup(func() { maxAnchorFiles = old })
	return maxAnchorFiles
}

// crowd writes n files in dir.
func crowd(t *testing.T, dir string, n int) {
	t.Helper()
	for i := range n {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("f%04d", i)), "")
	}
}

// With more files in the protected folders than the gate compares, an
// existing file that has another name is refused, since it may be one of
// them. A file with one name can't be.
func TestLinkedFileWithTooManyToCompareRefused(t *testing.T) {
	limit := lowerAnchorFiles(t)
	for _, tc := range []struct {
		name, crowd, file string
		files             int
		linked, pair      string // for the other name of file, and of a plain one
	}{
		{"past the limit", ".niwa/many", ".config/niwa/config.toml", limit + 1, reasonLinkMany, reasonLinkMany},
		{"within it", ".niwa/many", ".config/niwa/config.toml", limit / 2, VerdictDeny, VerdictNone},
		{"parallel's folders, past the limit", ".parallel/many", ".config/parallel/config", limit + 1, reasonLinkMany, reasonLinkMany},
		{"parallel's folders, within it", ".parallel/many", ".config/parallel/config", limit / 2, VerdictDeny, VerdictNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, inst := protectFixture(t)
			crowd(t, filepath.Join(env.Home, tc.crowd), tc.files)
			writeFile(t, filepath.Join(env.Home, tc.file), "\n")
			writeFile(t, filepath.Join(inst, "repo", "plain"), "x\n")
			writeFile(t, filepath.Join(inst, "repo", "single"), "x\n")
			for from, to := range map[string]string{
				filepath.Join(env.Home, tc.file):     "linked",
				filepath.Join(inst, "repo", "plain"): "pair",
			} {
				if err := os.Link(from, filepath.Join(inst, "repo", to)); err != nil {
					t.Skipf("hard links unavailable: %v", err)
				}
			}
			manyCases(t, env, []manyCase{
				{"a protected file's other name", "echo x > repo/linked", tc.linked},
				{"a protected file's other name, tee", "tee repo/linked < x", tc.linked},
				{"a plain file's other name", "echo x > repo/pair", tc.pair},
				{"a file with one name", "echo x > repo/single", VerdictNone},
				{"a new file", "echo x > repo/new", VerdictNone},
				{"a read of the other name", "wc -l repo/pair", VerdictNone},
			})
		})
	}
}

// Past that limit, only another user's file that this user may not write to
// passes. A test can't make one, so fileOwner says whose the files are.
func TestLinkedFileOfAnotherUserPastTheLimit(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write to every file")
	}
	env, inst := protectFixture(t)
	crowd(t, filepath.Join(env.Home, ".niwa", "many"), lowerAnchorFiles(t)+1)
	const (
		own = iota
		other
		unknown
	)
	owners := map[int][]os.FileInfo{}
	// link makes repo/<name>, another name of the file at from.
	link := func(from, name string, mode os.FileMode, owner int) {
		t.Helper()
		if err := os.Link(from, filepath.Join(inst, "repo", name)); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if err := os.Chmod(from, mode); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(from)
		if err != nil {
			t.Fatal(err)
		}
		owners[owner] = append(owners[owner], info)
	}
	file := func(name string, mode os.FileMode, owner int) {
		t.Helper()
		from := filepath.Join(inst, "repo", name+".first")
		writeFile(t, from, "x\n")
		link(from, name, mode, owner)
	}
	file("own", 0o644, own)
	file("own-0400", 0o400, own)
	file("other-0444", 0o444, other)
	file("other-0644", 0o644, other)
	file("unknown-0444", 0o444, unknown)
	link(filepath.Join(inst, ".claude", "settings.json"), "protected-0444", 0o444, other)

	real := fileOwner
	t.Cleanup(func() { fileOwner = real })
	fileOwner = func(info os.FileInfo) (uint64, bool) {
		same := func(fi os.FileInfo) bool { return os.SameFile(fi, info) }
		uid, ok := real(info)
		switch {
		case slices.ContainsFunc(owners[other], same):
			return uid + 1, ok
		case slices.ContainsFunc(owners[unknown], same):
			return 0, false
		}
		return uid, ok
	}
	for name, want := range map[string]struct{ verdict, word string }{
		"own":            {reasonLinkMany, ReasonLinkMany},
		"own-0400":       {reasonLinkMany, ReasonLinkMany},
		"other-0444":     {VerdictNone, ""},
		"other-0644":     {reasonLinkMany, ReasonLinkMany},
		"unknown-0444":   {reasonLinkMany, ReasonLinkMany},
		"protected-0444": {VerdictDeny, ""},
	} {
		manyCases(t, env, []manyCase{
			{name, "echo x > repo/" + name, want.verdict},
			{name + ", tee", "tee repo/" + name + " < x", want.verdict},
		})
		if got := LinkUnread(filepath.Join(inst, "repo", name), env); got != want.word {
			t.Errorf("%s: reason %q, want %q", name, got, want.word)
		}
	}
}

// The system is asked about the file a link leads to. This user may write to
// the link itself.
func TestWriteAccessFollowsALink(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write to every file")
	}
	dir := t.TempDir()
	file, link := filepath.Join(dir, "file"), filepath.Join(dir, "link")
	writeFile(t, file, "x\n")
	if err := os.Chmod(file, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", link); err != nil {
		t.Fatal(err)
	}
	if err := writeAccess(link); !errors.Is(err, unix.EACCES) {
		t.Errorf("write access to a link to a read-only file: %v, want %v", err, unix.EACCES)
	}
}

// Which answers about another user's file count as one this user can't write
// to, and that the question is about the file a link leads to.
func TestWriteAccessPastTheLimit(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write to every file")
	}
	env, inst := protectFixture(t)
	crowd(t, filepath.Join(env.Home, ".niwa", "many"), lowerAnchorFiles(t)+1)
	repo, err := filepath.EvalSymlinks(filepath.Join(inst, "repo"))
	if err != nil {
		t.Fatal(err)
	}
	type file struct {
		access  error
		own     bool
		verdict string
	}
	files := map[string]file{
		"read-only-volume":     {unix.EROFS, false, VerdictNone},
		"no-access":            {unix.EACCES, false, VerdictNone},
		"not-permitted":        {unix.EPERM, false, VerdictNone},
		"writable":             {nil, false, reasonLinkMany},
		"missing":              {unix.ENOENT, false, reasonLinkMany},
		"input-output":         {unix.EIO, false, reasonLinkMany},
		"link-loop":            {unix.ELOOP, false, reasonLinkMany},
		"not-a-folder":         {unix.ENOTDIR, false, reasonLinkMany},
		"own-read-only-volume": {unix.EROFS, true, reasonLinkMany},
	}
	var own os.FileInfo
	for name, f := range files {
		p := filepath.Join(repo, name)
		writeFile(t, p, "x\n")
		if err := os.Link(p, p+".second"); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if f.own {
			if own, err = os.Stat(p); err != nil {
				t.Fatal(err)
			}
		}
	}
	realOwner, realAccess := fileOwner, writeAccess
	t.Cleanup(func() { fileOwner, writeAccess = realOwner, realAccess })
	fileOwner = func(info os.FileInfo) (uint64, bool) {
		uid, ok := realOwner(info)
		if !os.SameFile(info, own) {
			uid++
		}
		return uid, ok
	}
	// A path with a link in it lies on the read-only volume.
	writeAccess = func(p string) error {
		if at, err := filepath.EvalSymlinks(p); err != nil || at != p {
			return unix.EROFS
		}
		return files[filepath.Base(p)].access
	}
	check := func(name, verdict string) {
		t.Helper()
		manyCases(t, env, []manyCase{{name, "echo x > repo/" + name, verdict}})
		want := ""
		if verdict != VerdictNone {
			want = ReasonLinkMany
		}
		if got := LinkUnread(filepath.Join(inst, "repo", name), env); got != want {
			t.Errorf("%s: reason %q, want %q", name, got, want)
		}
	}
	for name, f := range files {
		check(name, f.verdict)
	}
	for link, to := range map[string]string{"link": "writable", "folder": "."} {
		if err := os.Symlink(to, filepath.Join(repo, link)); err != nil {
			t.Fatal(err)
		}
	}
	check("link", reasonLinkMany)
	check("folder/writable", reasonLinkMany)
	check("folder/read-only-volume", VerdictNone)
}

// The same for a real file: a system program with a second name.
func TestLinkedSystemProgramPastTheLimit(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write to every file")
	}
	entries, err := os.ReadDir("/usr/bin")
	if err != nil {
		t.Skipf("no /usr/bin: %v", err)
	}
	program := ""
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0o022 != 0 {
			continue
		}
		links, _ := linkCount(info)
		if owner, ok := fileOwner(info); ok && owner == 0 && links > 1 {
			program = "/usr/bin/" + e.Name()
			break
		}
	}
	if program == "" {
		t.Skip("no program of root's with a second name in /usr/bin")
	}
	env, _ := protectFixture(t)
	crowd(t, filepath.Join(env.Home, ".niwa", "many"), lowerAnchorFiles(t)+1)
	manyCases(t, env, []manyCase{
		{"a redirection", "echo x > '" + program + "'", VerdictNone},
	})
	if t.Failed() {
		t.Logf("write access to %s: %v", program, writeAccess(program))
	}
}

// Each of these refusals says what is too many and what to do, in the record
// too, niwa gate explain shows a word for it, and the line it asks for passes.
func TestTooManyRefusalsNameAWayThrough(t *testing.T) {
	const max = shellops.MaxLoopNames
	env, inst := protectFixture(t)
	crowd(t, filepath.Join(env.Home, ".niwa", "many"), lowerAnchorFiles(t)+1)
	pair := filepath.Join(inst, "repo", "pair")
	writeFile(t, filepath.Join(inst, "repo", "plain"), "x\n")
	if err := os.Link(filepath.Join(inst, "repo", "plain"), pair); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	long := func(from, n int) string {
		var items []string
		for i := range n {
			items = append(items, fmt.Sprintf("a%d", from+i))
		}
		return "for a in " + strings.Join(items, " ") + "; do cp x out/$a/" + strings.Repeat("a", 22000) + "; done"
	}
	// parts is a loop over the numbered files of each range.
	parts := func(ranges ...string) string {
		return "for f in out/part-" + strings.Join(ranges, ".txt out/part-") + `.txt; do cp t.txt "copy-of-${f##*/}"; done`
	}
	deep := func(n int) string { return deepLoops(n, "cp x out/$a0") }
	files := make([]string, max+1)
	for i := range files {
		files[i] = fmt.Sprintf("out/d%d", i)
	}
	for _, c := range []struct {
		name, line, why string
		word            string // the operation's reason in niwa gate explain
		pass            []string
	}{
		{"names", forLoop(numbered("d", max+1), `cp x out/$d`), reasonLoopNames, "loop-names",
			[]string{forLoop(numbered("d", max), `cp x out/$d`), forLoop("d256", `cp x out/$d`), "tee " + strings.Join(files, " ") + " < x"}},
		{"names from ranges", parts("{1..64}", "{65..128}", "{129..192}", "{193..256}", "{257..300}"), reasonLoopNames, "loop-names",
			[]string{parts("{1..64}", "{65..128}"), parts("{129..192}", "{193..256}"), parts("{257..300}")}},
		{"names from one range", parts("{1..200}"), reasonBraceWords, "brace-words",
			[]string{parts("{1..64}"), parts("{65..128}"), parts("{129..192}"), parts("{193..200}")}},
		{"work", long(0, 200) + "; " + long(200, 50), reasonLoopWork, "loop-work", []string{long(0, 20), long(20, 20)}},
		{"work, loops inside loops", deep(7), reasonLoopWork, "loop-work", []string{deep(4), deep(3)}},
		{"a list", "rm -f " + braceList(64, "b"), reasonBraceWords, "brace-words", []string{"rm -f " + braceList(63, "b"), "rm -f a63 b"}},
		{"a range", "rm -f f{1..100}", reasonBraceWords, "brace-words", []string{"rm -f f{1..64} f{65..100}"}},
		{"a file's other name", "echo x > repo/pair", reasonLinkMany, "link-many", []string{"cp repo/pair repo/new", "rm repo/pair"}},
		{"a file's other name, removed by a path with ..", "rm out/../repo/pair", reasonLinkMany, "link-many", []string{"rm repo/pair"}},
	} {
		for _, shell := range sedWriteShells {
			read := readAll(c.line, shell, inst, env)
			var passes []Input
			for _, line := range c.pass {
				passes = append(passes, readAll(line, shell, inst, env))
			}
			for _, s := range sedWriteSessions() {
				v := decideFor(read, s.b)
				doc := NewExplainDoc("")
				doc.Add(c.line, "", read.Operations, v)
				if shown := doc.Results[0].Operations; !slices.ContainsFunc(shown, func(o ExplainOp) bool {
					return o.Kind == "gate-write" && o.Resolved && o.Reason == c.word
				}) {
					t.Errorf("%s, %s, %s: explain shows %+v, want a gate-write for %s", c.name, shell, s.name, shown, c.word)
				}
				if v.Verdict != VerdictDeny || v.Rule != RuleGateWrite || v.LogReason != logText(c.why) {
					t.Errorf("%s, %s, %s: %s/%s (%s), want %s", c.name, shell, s.name, v.Verdict, v.Rule, v.LogReason, logText(c.why))
				}
				if st := oneStep(t, c.line, v); st.Reason != logText(c.why) {
					t.Errorf("%s, %s, %s: recorded as %s", c.name, shell, s.name, st.Reason)
				}
				for _, line := range passes {
					if v := decideFor(line, s.b); v.Verdict != VerdictNone {
						t.Errorf("%s, %s, %s: %.80q: %s (%s), want none", c.name, shell, s.name, line.Text, v.Verdict, v.Reason)
					}
				}
			}
		}
	}
	// The last two steps: with the other name gone, and with the copy there.
	copied := filepath.Join(inst, "repo", "new")
	writeFile(t, copied, "x\n")
	if err := os.Remove(pair); err != nil {
		t.Fatal(err)
	}
	manyCases(t, env, []manyCase{{"the copy moved back", "mv repo/new repo/pair", VerdictNone}})
	if err := os.Rename(copied, pair); err != nil {
		t.Fatal(err)
	}
	manyCases(t, env, []manyCase{{"the line run again", "echo x > repo/pair", VerdictNone}})
}

// The classifier counts a pattern as written (shellops.writesWord) for the
// programs and operands GlobWrites reads as written: globWriters.
func TestGlobWritersAreTheClassifiersWriters(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "../shellops/commands.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	theirs := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if v, ok := n.(*ast.ValueSpec); ok && v.Names[0].Name == "writers" {
			for _, e := range v.Values[0].(*ast.CompositeLit).Elts {
				name, err := strconv.Unquote(e.(*ast.KeyValueExpr).Key.(*ast.BasicLit).Value)
				if err != nil {
					t.Fatal(err)
				}
				theirs[name] = true
			}
		}
		return true
	})
	delete(theirs, "dd") // its output is no pattern operand
	ours := slices.Sorted(maps.Keys(globWriters))
	if got := slices.Sorted(maps.Keys(theirs)); !slices.Equal(got, ours) {
		t.Errorf("shellops.writers without dd: %v, globWriters: %v", got, ours)
	}
	counted := func(command string) bool {
		r := ClassifyLine(forLoop(numbered("d", shellops.MaxLoopNames+1), command), Floor().ShellopsOptions())
		return slices.ContainsFunc(r.Operations, func(o shellops.Operation) bool { return o.Reason == shellops.ReasonLoopNames })
	}
	for name, lastOnly := range globWriters {
		if first, last := counted(name+` "$d"/*.x b`), counted(name+` a "$d"/*.x`); first == lastOnly || !last {
			t.Errorf("%s: a pattern counts as written first %t, last %t, want %t, true", name, first, last, !lastOnly)
		}
	}
}

// The guide and the reasons give the limits the code has.
func TestLimitsInWords(t *testing.T) {
	data, err := os.ReadFile("../../docs/guides/gate-policy.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := strings.Join(strings.Fields(string(data)), " ")
	for _, want := range []string{
		fmt.Sprintf("the loops on the line use more than %d paths", shellops.MaxLoopNames),
		fmt.Sprintf("fills in up to %d such paths", shellops.MaxLoopNames),
		fmt.Sprintf("makes more than %d words, or is over %d KB", shellops.MaxBraceWords, shellops.MaxBraceBytes>>10),
		fmt.Sprintf("fewer than %d,%03d files and folders", maxAnchorFiles/1000, maxAnchorFiles%1000),
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("the guide doesn't say %q", want)
		}
	}
	for _, c := range [][2]string{
		{reasonLoopNames, fmt.Sprintf("more than %d paths", shellops.MaxLoopNames)},
		{reasonLoopNames, fmt.Sprintf("at most %d words", shellops.MaxBraceWords)},
		{reasonBraceWords, fmt.Sprintf("more than %d words or is over %d KB", shellops.MaxBraceWords, shellops.MaxBraceBytes>>10)},
		{reasonBraceWords, fmt.Sprintf("lists of up to %d words", shellops.MaxBraceWords)},
	} {
		if !strings.Contains(c[0], c[1]) || len(c[0]) > MaxReason {
			t.Errorf("a reason of %d bytes, which must say %q: %s", len(c[0]), c[1], c[0])
		}
	}
}

// A line that is refused for something else as well keeps that reason.
func TestTooManyNamesReasonComesLast(t *testing.T) {
	env := manyFixture(t)
	long := forLoop(numbered("d", shellops.MaxLoopNames+1), `cp x out/$d`)
	for _, line := range []string{long + "; rm .mcp.json", "rm .mcp.json; " + long} {
		for _, shell := range sedWriteShells {
			v := decideFor(readAll(line, shell, env.Instance, env), sedWriteSessions()[0].b)
			if v.Verdict != VerdictDeny || v.LogReason == logText(reasonLoopNames) {
				t.Errorf("%s: %.40q: %s (%s), want the other reason", shell, line, v.Verdict, v.LogReason)
			}
		}
	}
}
