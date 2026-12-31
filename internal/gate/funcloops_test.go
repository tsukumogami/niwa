package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// inFunction is body as a function's, and a call to it.
func inFunction(body string) string { return "f() { " + body + "; }; f" }

// funcLoopFixture is manyFixture with two plain folders and two repositories,
// held with a protected file in it and plain without one.
func funcLoopFixture(t *testing.T) PathEnv {
	t.Helper()
	env := manyFixture(t)
	for _, f := range []string{"a/x", "b/x", "held/.git/HEAD", "held/.claude/settings.json", "plain/.git/HEAD", "plain/build/x"} {
		writeFile(t, filepath.Join(env.Instance, f), "{}\n")
	}
	if err := os.Symlink(".claude", filepath.Join(env.Instance, "lnk")); err != nil {
		t.Fatal(err)
	}
	return env
}

// A write after a loop is judged from the folder the line moved to before it,
// whatever folders the loop goes through.
func TestWriteAfterALoop(t *testing.T) {
	const there, back = `cd "$PWD/.claude"; `, `cd "$d"; cd ..`
	loop := func(body string) string { return forLoop("hooks", body) + "; " }
	var cases []manyCase
	for _, c := range []struct{ line, plain string }{
		{there + loop(back) + "cp x settings.json", `cd "$PWD/a"; ` + loop(back) + "cp x settings.json"},
		{there + loop(back) + "rm -f settings.json", `cd "$PWD/a"; ` + loop(back) + "rm -f settings.json"},
		{there + loop(back) + "echo x > settings.json", `cd "$PWD/a"; ` + loop(back) + "echo x > settings.json"},
		{`cd "$PWD/.niwa"; ` + loop(back) + "rm -f instance.json", `cd "$PWD/a"; ` + loop(back) + "rm -f instance.json"},
		{`cd "$PWD/lnk"; ` + loop(back) + "cp x settings.json", ""},
		{`pushd "$PWD/.claude"; ` + loop(back) + "cp x settings.json", ""},
		{`cd "$PWD"/.cl*; ` + loop(back) + "cp x settings.json", ""},
		{there + loop(`pushd "$d"; popd`) + "cp x settings.json", ""},
		{there + loop(`chdir "$d"; chdir ..`) + "cp x settings.json", ""},
		{"g() { cp x settings.json; }; " + there + loop(back) + "g", "g() { cp x settings.json; }; " + `cd "$PWD/a"; ` + loop(back) + "g"},
	} {
		cases = append(cases, manyCase{c.line, c.line, VerdictDeny})
		if c.plain != "" {
			cases = append(cases, manyCase{c.plain, c.plain, VerdictNone})
		}
	}
	manyCases(t, funcLoopFixture(t), cases)
}

// The longest list a loop in a function's body may have is the one it may have
// outside, where the body is a subshell: a name is counted once, however the
// body's folder is found.
func TestLongLoopInAFunction(t *testing.T) {
	const max = shellops.MaxLoopNames
	five := `cd "$d"`
	for i := range 5 {
		five += fmt.Sprintf(` && cp x "$d".%d`, i)
	}
	var cases []manyCase
	for _, c := range []struct {
		body string
		n    int
	}{
		{"(" + five + ")", max / 5},
		{`(cd "$d" && make > "$d".log 2>&1)`, max},
		{`(mkdir -p "$d" && cd "$d" && cp ../x y && touch "$d".txt)`, max / 2},
		{`(cd "$d" && rm -f "$d"*.tmp)`, max},
	} {
		for _, in := range []struct {
			name string
			form func(string) string
		}{{"outside, ", func(s string) string { return s }}, {"inside, ", inFunction}} {
			cases = append(cases,
				manyCase{in.name + c.body, in.form(forLoop(numbered("d", c.n), c.body)), VerdictNone},
				manyCase{in.name + c.body + ", one more", in.form(forLoop(numbered("d", c.n+1), c.body)), reasonLoopNames})
		}
	}
	// The line's limit on the work of its loops holds in a function too, and
	// the same loops in smaller parts are below it.
	const inOut = "cp x out/$a0"
	manyCases(t, funcLoopFixture(t), append(cases,
		manyCase{"deep loops", inFunction(deepLoops(7, inOut)), reasonLoopWork},
		manyCase{"deep loops, split", inFunction(deepLoops(4, inOut)), VerdictNone}))
}

// Up to the limit on the work of a line's loops a loop in a function's body is
// judged by its folders, and the next longer line is refused for the limit.
func TestLoopInAFunctionAtTheWorkLimit(t *testing.T) {
	env := funcLoopFixture(t)
	var cases []manyCase
	for _, c := range []struct {
		name string
		line func(last string, n int) string
		most int
	}{
		{"bytes", func(last string, n int) string {
			return inFunction(forLoop(numbered("d", 200)+" "+last, `(cd "$d" && cp x `+strings.Repeat("a", n)+`)`))
		}, 30000},
		{"steps", func(last string, n int) string {
			return inFunction(forLoop(last, `(cd "$d"; `+deepLoops(3, strings.Repeat("true; ", n)+"cp x $a0")+")"))
		}, 200},
	} {
		// The first length refused for the limit, over a plain folder.
		past := sort.Search(c.most, func(n int) bool {
			v := decideFor(readAll(c.line("out", n), sedWriteShells[0], env.Instance, env), sedWriteSessions()[0].b)
			return v.LogReason == logText(reasonLoopWork)
		})
		if past < 2 || past == c.most {
			t.Fatalf("%s: no line at the limit up to %d", c.name, c.most)
		}
		t.Logf("%s: %d is judged, %d is refused", c.name, past-1, past)
		cases = append(cases,
			manyCase{c.name + ", the last judged", c.line(".niwa", past-2), VerdictDeny},
			manyCase{c.name + ", the last judged, a plain folder", c.line("out", past-1), VerdictNone},
			manyCase{c.name + ", the first refused, a plain folder", c.line("out", past), reasonLoopWork})
	}
	manyCases(t, env, cases)
}

// A loop in a function's body is judged by what it writes in each of its
// folders, as the same loop outside one is.
func TestLoopInAFunction(t *testing.T) {
	const (
		max   = shellops.MaxLoopNames
		held  = "a .claude"
		plain = "a b"
	)
	var cases []manyCase
	// both adds a loop over folders with a protected one, and one over plain
	// folders.
	both := func(name string, line func(items string) string) {
		cases = append(cases,
			manyCase{name, line(held), VerdictDeny},
			manyCase{name + ", plain folders", line(plain), VerdictNone})
	}
	for _, body := range []string{
		`(cd "$d" && cp x settings.json)`,
		`cd "$d"; cp x settings.json; cd ..`,
		`(cd "./$d" && cp x settings.json)`,
		`(cd "$PWD/$d" && cp x settings.json)`,
		`e="$d"; (cd "$e" && cp x settings.json)`,
		`(cd "$d"/hooks && rm -rf pre_tool_use)`,
		`(cd "$d" && rm -f settings.*)`,
		`(cd "$d" && sed -i s/a/b/ settings.json)`,
		`(cd "$d" && echo x | tee settings.json)`,
		`(cd "$d" && echo x > settings.json)`,
		`(cd "$d" && echo x > set*.json)`,
		`git -C "$d" rm -f settings.json`,
		`env -C "$d" cp x settings.json`,
		`cp x "$d"/settings.json`,
	} {
		both("outside, "+body, func(items string) string { return forLoop(items, body) })
		both("inside, "+body, func(items string) string { return inFunction(forLoop(items, body)) })
	}
	// These are refused, or asked about, over plain folders too.
	for _, body := range []string{
		`cd "$d" && cp x settings.json && cd -`,
		`pushd "$d"; cp x settings.json; popd`,
	} {
		cases = append(cases,
			manyCase{"outside, " + body, forLoop(held, body), VerdictDeny},
			manyCase{"inside, " + body, inFunction(forLoop(held, body)), VerdictDeny})
	}

	const inDir = `(cd "$d" && cp x settings.json)`
	for _, c := range []struct{ name, form string }{
		{"function f", "function f { %s; }; f"},
		{"called twice", "f() { %s; }; f; f"},
		{"called by a function", "f() { %s; }; g() { f; }; g"},
		{"called in a subshell", "f() { %s; }; (f)"},
		{"called in a substitution", "f() { %s; }; echo $(f)"},
		{"called in a pipe", "f() { %s; }; f | cat"},
		{"in a shell's text", "bash -c 'f() { %s; }; f'"},
		{"a shell's text in it", "f() { bash -c '%s'; }; f"},
		{"in eval", "eval 'f() { %s; }; f'"},
		{"eval in it", "f() { eval '%s'; }; f"},
		{"a loop in a loop", "f() { for i in 1 2; do %s; done; }; f"},
	} {
		both(c.name, func(items string) string { return fmt.Sprintf(c.form, forLoop(items, inDir)) })
	}
	both("select", func(items string) string { return inFunction("select d in " + items + "; do " + inDir + "; done") })
	both("the function's words", func(items string) string { return "f() { for d; do " + inDir + "; done; }; f " + items })
	both(`the function's words as "$@"`, func(items string) string { return "f() { " + forLoop(`"$@"`, inDir) + "; }; f " + items })

	inst := funcLoopFixture(t)
	parts := func(p, q string) string {
		return inFunction("for p in " + p + "; do for q in " + q + `; do (cd "$p$q" && cp x settings.json); done; done`)
	}
	repos := func(items string) string { return inFunction(forLoop(items, `(cd "$d" && git clean -xfd)`)) }
	manyCases(t, inst, append(cases,
		manyCase{"one folder", inFunction(forLoop(".claude", inDir)), VerdictDeny},
		manyCase{"a name in two loops", parts(".c x", "laude y"), VerdictDeny},
		manyCase{"a name in two loops, plain folders", parts("c x", "laude y"), VerdictNone},
		manyCase{"a pattern", inFunction(forLoop(".cl*", inDir)), VerdictDeny},
		manyCase{"a pattern, plain folders", inFunction(forLoop("sr*", inDir)), VerdictNone},
		manyCase{"a full path", inFunction(forLoop("a "+inst.Instance+"/.claude", inDir)), VerdictDeny},
		manyCase{"a full path, plain folders", inFunction(forLoop("a "+inst.Instance+"/b", inDir)), VerdictNone},

		manyCase{"cleaned by git, outside", forLoop("plain held", `(cd "$d" && git clean -xfd)`), VerdictDeny},
		manyCase{"cleaned by git", repos("plain held"), VerdictDeny},
		manyCase{"cleaned by git, plain folders", repos("plain b"), VerdictNone},

		manyCase{"past the limit, outside", forLoop(numbered("d", max)+" .claude", inDir), reasonLoopNames},
		manyCase{"past the limit", inFunction(forLoop(numbered("d", max)+" .claude", inDir)), reasonLoopNames},
		manyCase{"at the limit", inFunction(forLoop(numbered("d", max-1)+" .claude", inDir)), VerdictDeny},
		manyCase{"at the limit, plain folders", inFunction(forLoop(numbered("d", max), inDir)), VerdictNone},

		manyCase{"prints the folder", inFunction(forLoop(held, `echo "$d"`)), VerdictNone},
		manyCase{"lists the folder", inFunction(forLoop(held, `(cd "$d" && ls)`)), VerdictNone},
		manyCase{"only prints", inFunction("echo done"), VerdictNone},
		manyCase{"never called, plain folders", "f() { " + forLoop(plain, inDir) + "; }", VerdictNone},
	))
}

// A file a loop in a function's body reads below its folder counts as one read
// outside a function does.
func TestLoopInAFunctionReads(t *testing.T) {
	const below = `cat "$d"/settings.json`
	manyCases(t, funcLoopFixture(t), []manyCase{
		{"below the folder", inFunction(forLoop("a .claude", below)), VerdictDeny},
		{"below the folder, plain folders", inFunction(forLoop("a b", below)), VerdictNone},
	})
}

// A loop in a function's body over paths in $PWD or ~ is judged by those.
func TestLoopInAFunctionOverFullPaths(t *testing.T) {
	var cases []manyCase
	for _, body := range []string{`cp x "$d"/settings.json`, `(cd "$d" && cp x settings.json)`} {
		for _, in := range []string{`"$PWD"`, `~`} {
			held, plain := "a "+in+"/.claude", "a "+in+"/b"
			cases = append(cases,
				manyCase{"outside, " + in + ", " + body, forLoop(held, body), VerdictDeny},
				manyCase{"inside, " + in + ", " + body, inFunction(forLoop(held, body)), VerdictDeny},
				manyCase{"inside, " + in + ", " + body + ", plain folders", inFunction(forLoop(plain, body)), VerdictNone})
		}
	}
	// So it is where the body moves to another folder first.
	for _, c := range []struct{ body, held, plain string }{
		{`(cd /tmp && rm -rf "$d")`, `"$PWD"/held`, `"$PWD"/a "$PWD"/b`},
		{`(cd /tmp && mv "$d" x)`, `"$PWD"/held`, `"$PWD"/a "$PWD"/b`},
		{`cd /tmp; rm -rf "$d"; cd -`, `"$PWD"/held`, ""},
		{`(cd /tmp && git -C "$d" clean -xfd)`, `"$PWD"/plain "$PWD"/held`, `"$PWD"/plain`},
		{`(cd /tmp && cp x "$d"/settings.json)`, `"$PWD"/.claude`, `"$PWD"/a "$PWD"/b`},
		{`(cd /tmp && cp x "$d"/settings.json)`, `"$PWD"/lnk`, ""},
		{`(cd /tmp && rm -f "$d"/set*.json)`, `"$PWD"/.claude`, `"$PWD"/a "$PWD"/b`},
		{`(cd /tmp && rm -f "$d"/set*)`, `"$PWD"/lnk`, ""},
		{`(cd /tmp && cd "$d" && rm -f set*.json)`, `"$PWD"/.claude`, `"$PWD"/a "$PWD"/b`},
		{`(cd /tmp && tar czf "$d.tgz" x)`, "", `"$PWD"/a "$PWD"/b`},
		// Not /tmp itself, which may hold the fixture.
		{`(cd /tmp/elsewhere && cp "$d" .)`, "", `"$PWD"/*.txt`},
	} {
		if c.held != "" {
			cases = append(cases,
				manyCase{"outside, " + c.body, forLoop(c.held, c.body), VerdictDeny},
				manyCase{"inside, " + c.body, inFunction(forLoop(c.held, c.body)), VerdictDeny},
				manyCase{"after a cd, " + c.body, `cd "$X"; ` + forLoop(c.held, c.body), VerdictDeny})
		}
		if c.plain != "" {
			cases = append(cases, manyCase{"inside, " + c.body + ", plain folders", inFunction(forLoop(c.plain, c.body)), VerdictNone})
		}
	}
	manyCases(t, funcLoopFixture(t), cases)
}

// What git clean -x and git stash --all take in the folders of a loop in a
// function's body is looked at from every folder the line's own moves lead to.
func TestLoopInAFunctionTakes(t *testing.T) {
	const clean = `(cd "$d" && git clean -xfd)`
	var cases []manyCase
	for _, body := range []string{
		clean,
		`cd "$d"; git clean -xfd; cd ..`,
		`(cd "$d" && git stash --all)`,
		`(cd ./"$d"/. && git clean -xfd .)`,
		`git -C "$d" clean -xfd`,
		`(cd "$PWD/$d" && git clean -xfd)`,
		`(cd "$PWD"/"$d" && git clean -xfd)`,
		`cd "$PWD/$d"; git clean -xfd; cd ..`,
	} {
		cases = append(cases,
			manyCase{"outside, " + body, forLoop("plain held", body), VerdictDeny},
			manyCase{"inside, " + body, inFunction(forLoop("plain held", body)), VerdictDeny},
			manyCase{"inside, " + body + ", plain folders", inFunction(forLoop("plain b", body)), VerdictNone})
	}
	manyCases(t, funcLoopFixture(t), append(cases,
		manyCase{"a full path", inFunction(forLoop(`"$PWD"/held`, clean)), VerdictDeny},
		manyCase{"in a loop in a loop", inFunction("for i in 1 2; do " + forLoop("plain held", clean) + "; done"), VerdictDeny},
		manyCase{"after a cd in the function", "f() { cd out; cd ..; " + forLoop("held", clean) + "; }; f", VerdictDeny},
		manyCase{"in folders of two loops", inFunction("for i in . ./.; do " + forLoop("plain held", `(cd "$i/$d" && git clean -xfd)`) + "; done"), VerdictDeny},
		manyCase{"after a word known at run time", inFunction(forLoop("held", `echo "$X"; `+clean)), VerdictDeny},
		manyCase{"no loop, a pattern as the folder", inFunction("cd hel*; git clean -xfd"), VerdictDeny},
		manyCase{"after a loop that moves by $PWD", inFunction(forLoop("a b", `(cd "$PWD/$d" && ls)`) + "; " + forLoop("held", clean)), VerdictDeny},
	))
}

// A path that leads to the loop's own folder through something in front of $PWD
// is judged as that folder's. A name joined to $PWD makes another path.
func TestLoopInAFunctionBeforePWD(t *testing.T) {
	var cases []manyCase
	add := func(body, held, plain, want string) {
		cases = append(cases,
			manyCase{"outside, " + body, forLoop(held, body), want},
			manyCase{"inside, " + body, inFunction(forLoop(held, body)), want})
		if plain != "" {
			cases = append(cases, manyCase{"inside, " + body + ", plain folders", inFunction(forLoop(plain, body)), VerdictNone})
		}
	}
	for _, form := range []string{"cp x %s", "rm -rf %s", "mv x %s", "ln -sf x %s", "echo x > %s"} {
		in := func(file string) string { return `(cd "$d" && ` + fmt.Sprintf(form, `"`+file+`"`) + ")" }
		for _, front := range []string{"/", "/.", "/tmp/..", "//", "/./"} {
			add(in(front+"$PWD/settings.json"), "a .claude", "a b", VerdictDeny)
			add(in(front+"$PWD"), "a .claude", "a b", VerdictDeny)
			for _, file := range []string{"$PWD", "$PWD/settings.json"} {
				body := in(front + file)
				cases = append(cases,
					manyCase{"inside, a pattern, " + body, inFunction(forLoop(".cl*", body)), VerdictDeny},
					manyCase{"inside, a pattern, " + body + ", plain folders", inFunction(forLoop("[ab]", body)), VerdictNone})
			}
			add(in(front+"$PWD/.claude/settings.json"), "a held", "", VerdictDeny)
		}
		// The folder above the one a link leads to.
		add(in("/$PWD/../settings.json"), "a far", "a b", VerdictDeny)
		// A copy of the folder elsewhere, by the names in it.
		add(in("/bak$PWD/settings.json"), "a .claude", "a b", VerdictDeny)
		add(in("/bak$PWD/.claude/settings.json"), "a held", "", VerdictDeny)
		add(in("/bak$PWD"), "a .claude", "a b", VerdictDeny)
	}
	cases = append(cases, manyCase{"inside, a pattern, a copy elsewhere", inFunction(forLoop("*", `(cd "$d" && cp x "/bak$PWD")`)), VerdictNone})
	for _, git := range []string{"git clean -xfd", "git stash push --all"} {
		add(`(cd "$d" && `+git+` "$PWD")`, "a held", "a plain", VerdictDeny)
		add(`(cd "$d" && `+git+` "$PWD/.claude")`, "a held", "a plain", VerdictDeny)
		add(`(cd "$d" && `+git+` "$PWD/build")`, "a held", "a plain", VerdictNone)
		// Of a path that starts with a colon the whole folder counts.
		for _, spec := range []string{":(literal)$PWD/.claude", ":(glob)$PWD/**", ":(icase)$PWD", ":(exclude)$PWD/build", ":!$PWD/build"} {
			add(`(cd "$d" && `+git+` "`+spec+`")`, "a held", "a plain", VerdictDeny)
		}
	}
	// More steps up than any folder is deep.
	add(`(cd "$d" && cp x "$PWD`+strings.Repeat("/..", 40)+`$PWD/settings.json")`, "a .claude", "a b", VerdictDeny)
	env := funcLoopFixture(t)
	if err := os.Symlink(filepath.Join(env.Instance, ".claude", "hooks"), filepath.Join(env.Instance, "far")); err != nil {
		t.Fatal(err)
	}
	full := forLoop(env.Instance+"/ln*", `(cd "$d" && cp x "/$PWD")`)
	manyCases(t, env, append(cases, manyCase{"inside, a pattern with its full path", inFunction(full), VerdictDeny}))
}

// A loop after a cd known only at run time is judged as one in a function's
// body, and so are the ways a body names its files.
func TestLoopInAnUnknownFolder(t *testing.T) {
	const inDir = `(cd "$d" && cp x settings.json)`
	inst := funcLoopFixture(t)
	full := inst.Instance
	many := numbered("d", shellops.MaxLoopNames)
	manyCases(t, inst, []manyCase{
		{"after a cd", `cd "$X"; ` + forLoop("a .claude", inDir), VerdictDeny},
		{"after a cd, no loop", `cd "$X"; (cd .claude && cp x settings.json)`, VerdictDeny},
		{"after a cd, a full path", `cd "$X"; ` + forLoop("a b", `(cd `+full+`/out && cp x "$d".txt)`), VerdictNone},
		{"never called", "f() { " + forLoop("a .claude", inDir) + "; }", VerdictDeny},

		{"up and down again", inFunction(forLoop("a .claude", `(cd "$d"/hooks/.. && cp x settings.json)`)), VerdictDeny},
		{"up first", inFunction("cd a; " + forLoop("b .claude", `(cd ../"$d" && cp x settings.json)`)), VerdictDeny},
		{"up first, plain folders", inFunction("cd a; " + forLoop("a b", `(cd ../"$d" && cp x settings.json)`)), VerdictNone},
		{"its own $PWD", inFunction(forLoop("a .claude", `(cd "$d" && cp x "$PWD"/settings.json)`)), VerdictDeny},
		{"its own $PWD, plain folders", inFunction(forLoop("a b", `(cd "$d" && cp x "$PWD"/settings.json)`)), VerdictNone},
		{"its own $PWD removed", inFunction(forLoop("a .claude", `(cd "$d" && rm -rf "$PWD")`)), VerdictDeny},
		{"names from another command", inFunction(forLoop("a .claude", `(cd "$d" && find ../out -name '*.json' | parallel cp {} ./{/})`)), VerdictDeny},
		{"a pattern below", inFunction(forLoop("a .claude", `(cd "$d" && rm -f x set*.json)`)), VerdictDeny},
		{"a pattern with a full path", inFunction(forLoop("a .claude", `(cd "$d" && rm -f /tmp/q `+full+`/a/*.tmp)`)), VerdictNone},
		{"a pattern that names nothing protected", inFunction(forLoop("a .claude", `(cd "$d" && rm -f *.tmp)`)), VerdictDeny},
		{"its own $PWD after a sourced file", `. ./env.sh; ` + forLoop("a .claude", `(cd "$d" && cp x "$PWD"/settings.json)`), VerdictDeny},
		{"a loop in a loop, after a cd", inFunction(forLoop("b .claude", `cd "$X"; for e in a; do (cd "$e" && cp x ../"$d"/settings.json); done`)), VerdictDeny},
		{"a loop in a loop, after a cd, a full path", inFunction(forLoop("b out", `cd "$X"; for e in a; do (cd `+full+`/"$e" && cp x ../"$d"/settings.json); done`)), VerdictNone},
		{"patterns past the limit", inFunction(forLoop(many+" a", `(cd "$d" && rm -f *.tmp)`)), reasonLoopNames},

		{"many, in a folder of the body", inFunction(forLoop(numbered("d", 25), `cd a; cp x "$d"/y; cd ..`)), VerdictNone},
		{"many patterns, in a folder of the body", inFunction(forLoop(numbered("d", 60), `cd a; rm -f "$d"/*.tmp; cd ..`)), VerdictNone},
		{"many, below a full path", inFunction(forLoop(many, `(cd `+full+`/a/"$d" && cp x y)`)), VerdictNone},
		{"many patterns, below a full path", inFunction(forLoop(many, `(cd `+full+`/a/"$d" && rm -f *.tmp)`)), VerdictNone},

		{"a file by its full path", inFunction(forLoop(`"$PWD"/a/x "$PWD"/.claude/settings.json`, `rm -f "$d"`)), VerdictDeny},
		{"a file by its full path, plain files", inFunction(forLoop(`"$PWD"/a/x "$PWD"/b/x`, `rm -f "$d"`)), VerdictNone},
		{"a folder beside the full path", inFunction(forLoop(`"$PWD"niwa "$PWD"claude`, `rm -rf "$d"/x`)), VerdictNone},
	})
}

// An inner loop's folder is judged where the outer loop's items are known only
// at run time, or are a pattern or a full path, and its body moves first.
func TestLoopInAFunctionLoop(t *testing.T) {
	var cases []manyCase
	for _, c := range []struct{ outer, move, held, plain, body string }{
		{`*`, "cd ..", ".claude", "out", `(cd "$d/$e" && cp x settings.json)`},
		{`"$X"`, `cd "$d"`, "../.claude", "", `(cd "$e" && cp x "$d".json)`},
		{`$(ls)`, `cd "$d"`, "../.claude", "", `(cd "$e" && cp x "$d".json)`},
		{`"$PWD"`, "cd a", "held", "plain", `(cd "$d/$e" && git clean -xfd)`},
	} {
		line := func(items string) string {
			return forLoop(c.outer, c.move+"; for e in "+items+"; do "+c.body+"; done")
		}
		name := c.outer + ", " + c.move + ", " + c.body
		cases = append(cases,
			manyCase{"outside, " + name, line(c.held), VerdictDeny},
			manyCase{"inside, " + name, inFunction(line(c.held)), VerdictDeny})
		if c.plain != "" {
			cases = append(cases, manyCase{"inside, " + name + ", plain folders", inFunction(line(c.plain)), VerdictNone})
		}
	}
	three := func(items string) string {
		return forLoop("*", `cd ..; for g in "$d"; do for e in `+items+`; do (cd "$g/$e" && cp x settings.json); done; done`)
	}
	manyCases(t, funcLoopFixture(t), append(cases,
		manyCase{"three loops, outside", three(".claude"), VerdictDeny},
		manyCase{"three loops", inFunction(three(".claude")), VerdictDeny},
		manyCase{"three loops, plain folders", inFunction(three("out")), VerdictNone}))
}

// A refusal shows the file a loop reaches, without a slash at the end.
func TestLoopInAFunctionShown(t *testing.T) {
	env := funcLoopFixture(t)
	for line, want := range map[string]string{
		inFunction(forLoop("a .claude", `(cd "$d" && rm -f "$PWD"/set*.json)`)): `".claude/set*.json"`,
		inFunction(forLoop("a held/", `rm -rf "$d"`)):                           `"held"`,
	} {
		v := decideFor(readAll(line, sedWriteShells[0], env.Instance, env), sedWriteSessions()[0].b)
		if v.Verdict != VerdictDeny || !strings.Contains(v.Reason, " "+want+" ") {
			t.Errorf("%s: %s, %s, want a refusal that shows %s", line, v.Verdict, v.Reason, want)
		}
	}
}

// Loops in a function's body that write nothing protected.
func TestHarmlessLoopInAFunction(t *testing.T) {
	var cases []manyCase
	named := func(body string) {
		cases = append(cases,
			manyCase{body, inFunction(forLoop("a b", body)), VerdictNone},
			manyCase{body + ", the function's words", "f() { " + forLoop(`"$@"`, body) + "; }; f a b", VerdictNone})
	}
	for _, body := range []string{
		`echo "$d"`,
		`(cd "$d" && ls)`,
		`(cd "$d" && make)`,
		`(cd "$d" && make clean && make install)`,
		`make -C "$d"`,
		`(cd "$d" && npm ci && npm run build)`,
		`git -C "$d" pull`,
		`(cd "$d" && git pull && git status)`,
		`(cd "$d" && git clean -nxd)`,
	} {
		named(body)
	}
	// Whatever the folders are.
	for _, body := range []string{`echo "$d"`, `(cd "$d" && ls)`, `(cd "$d" && git clean -nxd)`} {
		cases = append(cases, manyCase{body + ", folders known at run time", inFunction(forLoop("$(ls)", body)), VerdictNone})
	}
	// Over named folders.
	for _, body := range []string{
		`(cd "$d" && go build ./... && go test ./... > out.txt 2>&1)`,
		`(cd "$d" && rm -rf build && mkdir -p build && cp x build/)`,
		`(cd "$d" && rm -f *.o *.tmp)`,
		`cd "$d"; tar -czf ../"$d".tgz .; cd ..`,
		`mkdir -p "$d" && cp x "$d"/y`,
		`(cd "$d" && sed -i.bak s/a/b/ *.txt)`,
		`(cd "$d" && for x in *.txt; do mv "$x" "$x".old; done)`,
		`if [ -d "$d" ]; then (cd "$d" && make > log); fi`,
	} {
		named(body)
	}
	// Files named after what a pattern finds, beside it or in other folders.
	inner := `for e in a b; do (cd "$e" && echo x > "$PWD/$d.json"); done`
	cases = append(cases,
		manyCase{"a pattern", inFunction(forLoop("*", `ls "$d" > "$PWD/$d.json"`)), VerdictNone},
		manyCase{"a loop in a loop, a pattern, outside", forLoop("*", inner), VerdictNone},
		manyCase{"a loop in a loop, a pattern", inFunction(forLoop("*", inner)), VerdictNone})
	four := `cp x "$a"; touch "$b".txt; echo x > "$c"/y; rm -f "$d"/*.o; make > "$a".log; mkdir -p "$b"; cp x "$c"; touch "$d".txt`
	for _, v := range []string{"d", "c", "b", "a"} {
		four = "for " + v + " in p; do " + four + "; done"
	}
	cases = append(cases, manyCase{"four loops, outside", four, VerdictNone}, manyCase{"four loops", inFunction(four), VerdictNone})
	manyCases(t, funcLoopFixture(t), cases)
}
