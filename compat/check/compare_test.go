package main

import (
	"archive/zip"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/modserve"
)

// everywhere is the platforms of a break on all of them, as the check says it.
const everywhere = " on linux/amd64, linux/arm64, darwin/amd64, darwin/arm64\n"

// released is a clone whose last release, v1.1.0, holds the clone's files with
// changes in place of its own.
func released(t *testing.T, changes map[string]string) string {
	t.Helper()
	root := newClone(t, changes)
	run(t, root, "tag", "v1.1.0")
	commit(t, root, nil)
	return root
}

// commit writes files, removes those with no text, and commits the result.
func commit(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		if body != "" {
			write(t, root, name, body)
		} else if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	run(t, root, "add", "-A")
	run(t, root, "commit", "-q", "--allow-empty", "-m", "a change")
}

// passing fails the test unless the check passes and prints each of says.
func passing(t *testing.T, root, when string, says ...string) string {
	t.Helper()
	out, err := check(t, root)
	if err != nil {
		t.Errorf("%s: the check returned %v", when, err)
	}
	for _, s := range says {
		if !strings.Contains(out, s) {
			t.Errorf("%s: the check doesn't say %q:\n%s", when, s, out)
		}
	}
	return out
}

// failing fails the test unless the check fails for undeclared breaks of
// exactly names, each with the platforms it broke on. It returns the error's
// text.
func failing(t *testing.T, root, when string, names ...string) string {
	t.Helper()
	_, err := check(t, root)
	if err == nil {
		t.Errorf("%s: the check passed", when)
		return ""
	}
	text := err.Error()
	for _, n := range names {
		if !strings.Contains(text, "\n  example.com/lib."+n) {
			t.Errorf("%s: the check doesn't name %s:\n%s", when, strings.TrimSpace(n), text)
		}
	}
	if got := strings.Count(text, "\n    was: "); got != len(names) {
		t.Errorf("%s: the check names %d breaks, want %d:\n%s", when, got, len(names), text)
	}
	if len(names) > 0 && !strings.Contains(text, "compatibility promise") {
		t.Errorf("%s: the check doesn't name the compatibility promise:\n%s", when, text)
	}
	return text
}

func library(functions string) map[string]string {
	return map[string]string{"lib.go": "package lib\n\n" + functions}
}

func program(call string) string {
	return "package main\n\nimport \"example.com/lib\"\n\nfunc main() { println(" + call + ") }\n"
}

func TestARenameFailsUntilItIsDeclared(t *testing.T) {
	const (
		answer = "func Answer() int { return 1 }\n"
		other  = "func Other() int { return 2 }\n"
		line   = "example.com/lib.Answer: renamed to Reply.\n"
	)
	root := released(t, library(answer+other))

	renamed := library("func Reply() int { return 1 }\n" + other)
	renamed[consumerDir+"/main.go"] = program("lib.Reply()")
	commit(t, root, renamed)
	text := failing(t, root, "renamed, with the program edited to match", "Answer"+everywhere)
	if !strings.Contains(text, "v1.1.0's outside program no longer builds") {
		t.Errorf("the check doesn't say that the release's program broke:\n%s", text)
	}

	commit(t, root, map[string]string{ledgerFile: line})
	passing(t, root, "declared", strings.TrimSpace(line), "it uses example.com/lib.Answer, a declared break")
	commit(t, root, map[string]string{"notes.txt": "nothing in the library\n"})
	passing(t, root, "a later change that touches nothing", strings.TrimSpace(line))

	commit(t, root, library("func Reply() int { return 1 }\n"))
	text = failing(t, root, "a second name gone", "Other"+everywhere)
	if strings.Contains(text, "no longer builds") {
		t.Errorf("the release's program uses the declared name, and its failure isn't passed over:\n%s", text)
	}
	commit(t, root, map[string]string{ledgerFile: "example.com/lib.Other: removed.\n"})
	text = failing(t, root, "the name the program doesn't use declared alone", "Answer"+everywhere)
	if !strings.Contains(text, "no longer builds") {
		t.Errorf("the release's program uses no declared name, and its failure is passed over:\n%s", text)
	}
}

func TestADeclarationEndsWithTheReleaseThatHoldsIt(t *testing.T) {
	const line = "example.com/lib.Count: gives a string.\n"
	root := released(t, map[string]string{"count.go": "package lib\n\nfunc Count() int { return 1 }\n"})
	commit(t, root, map[string]string{"count.go": "package lib\n\nfunc Count() string { return \"\" }\n", ledgerFile: line})
	passing(t, root, "declared", strings.TrimSpace(line))
	run(t, root, "tag", "v1.2.0")

	commit(t, root, map[string]string{"notes.txt": "nothing in the library\n"})
	if out := passing(t, root, "after the release"); strings.Contains(out, "declared break") {
		t.Errorf("a line the last release holds is in the output:\n%s", out)
	}
	commit(t, root, map[string]string{ledgerFile: ""})
	passing(t, root, "after the release, with its lines deleted")

	broken := map[string]string{"count.go": "package lib\n\nfunc Count() bool { return true }\n"}
	commit(t, root, broken)
	const shipped = `the line "example.com/lib.Count: gives a string." shipped in v1.2.0`
	for when, ledger := range map[string]string{"with the line deleted": "\n", "with the line kept": line} {
		commit(t, root, map[string]string{ledgerFile: ledger})
		if text := failing(t, root, "broken again "+when, "Count"+everywhere); !strings.Contains(text, shipped) {
			t.Errorf("broken again %s, the check doesn't say that the line shipped:\n%s", when, text)
		}
	}
	commit(t, root, map[string]string{ledgerFile: "example.com/lib.Count: gives a bool.\n"})
	passing(t, root, "broken again with a new sentence", "Count: gives a bool.")
}

// The outside program uses none of these names, so the lists find them.
func TestEveryKindOfBreakIsNamed(t *testing.T) {
	root := released(t, map[string]string{"names.go": `package lib

func Removed() {}
func Parameter() {}
func Result() int { return 0 }

type Gone int

type Struct struct{ Field, Changed int }

func (Struct) Method() {}

type Interface interface{ Do() }

const Constant = 1
const Value = "a"

func LinuxOnly() {}
`})
	commit(t, root, map[string]string{
		"names.go": `package lib

func Parameter(int) {}
func Result() string { return "" }

type Struct struct{ Changed string }

type Interface interface { Do(); Undo() }

const Value = "b"
`,
		"names_linux.go": "package lib\n\nfunc LinuxOnly() {}\n",
	})
	failing(t, root, "each kind of break",
		"Removed"+everywhere, "Parameter"+everywhere, "Result"+everywhere, "Gone"+everywhere,
		"Struct.Field"+everywhere, "Struct.Changed"+everywhere, "Struct.Method"+everywhere,
		"Interface"+everywhere, "Constant"+everywhere, "Value"+everywhere,
		"LinuxOnly on darwin/amd64, darwin/arm64\n")
}

func TestWhatADeclarationCovers(t *testing.T) {
	const (
		whole = "type Whole struct{ A, B int }\n\nfunc (Whole) M() {}\n"
		answr = "func Answer() int { return 1 }\n"
	)
	root := released(t, library(answr+whole+"type Part struct{ C, D int }\n"))
	commit(t, root, library(answr+"type Part struct{ D int }\n"))
	failing(t, root, "with nothing declared", "Whole"+everywhere, "Whole.A"+everywhere, "Whole.B"+everywhere, "Whole.M"+everywhere, "Part.C"+everywhere)
	declared := map[string]string{ledgerFile: "example.com/lib.Whole: removed.\n\nexample.com/lib.Part.C: removed.\n"}
	commit(t, root, declared)
	passing(t, root, "a type and a field declared", "lib.Whole: removed.", "lib.Part.C: removed.")

	commit(t, root, library(answr+"type Part struct{}\n"))
	failing(t, root, "another field gone", "Part.D"+everywhere)

	commit(t, root, library(answr+whole+"type Part struct{ D int }\n"))
	if text := failing(t, root, "the type back"); !strings.Contains(text, "declares a break of example.com/lib.Whole, and nothing it covers broke since v1.1.0") {
		t.Errorf("the check doesn't name the declaration that covers no break:\n%s", text)
	}
}

// A field the release's program reads is a name it uses.
func TestAProgramThatReadsADeclaredField(t *testing.T) {
	const line = "example.com/lib.Verdict.Count: removed.\n"
	root := released(t, map[string]string{
		"verdict.go":              "package lib\n\ntype Verdict struct{ Count int }\n\nfunc Judge() (v Verdict) { return v }\n",
		consumerDir + "/main.go":  program("lib.Judge().Count"),
		consumerDir + "/extra.go": "package main\n",
	})
	commit(t, root, map[string]string{
		"verdict.go":             "package lib\n\ntype Verdict struct{}\n\nfunc Judge() (v Verdict) { return v }\n",
		consumerDir + "/main.go": program("lib.Answer()"),
		ledgerFile:               line,
	})
	passing(t, root, "declared", strings.TrimSpace(line), "it uses example.com/lib.Verdict.Count, a declared break")
}

// proxy makes a folder that serves versions 1.0.0 and 1.1.0 of a module, and
// points the go command at it alone.
func proxy(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	const mod = "module example.com/dep\n\ngo 1.25\n"
	write(t, dir, "example.com/dep/@v/list", "v1.0.0\nv1.1.0\n")
	for _, v := range []string{"v1.0.0", "v1.1.0"} {
		write(t, dir, "example.com/dep/@v/"+v+".info", fmt.Sprintf(`{"Version":%q}`, v))
		write(t, dir, "example.com/dep/@v/"+v+".mod", mod)
		var body strings.Builder
		z := zip.NewWriter(&body)
		for name, text := range map[string]string{"go.mod": mod, "dep.go": "package dep\n\nfunc F() int { return 1 }\n"} {
			w, err := z.Create("example.com/dep@" + v + "/" + name)
			if err == nil {
				_, err = w.Write([]byte(text))
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		write(t, dir, "example.com/dep/@v/"+v+".zip", body.String())
	}
	t.Setenv("GOPROXY", "file://"+filepath.ToSlash(dir))
}

func TestWhatIsNoBreakPasses(t *testing.T) {
	proxy(t)
	mod := func(goLine, dep string) string {
		return "module example.com/lib\n\ngo " + goLine + "\n\nrequire example.com/dep " + dep + "\n"
	}
	const verdict = "package lib\n\nimport \"example.com/dep\"\n\ntype Verdict struct{ Reasons []Reason }\n\n"
	root := released(t, map[string]string{
		"go.mod":     mod("1.25", "v1.0.0"),
		"verdict.go": verdict + "type Reason struct{ Check string }\n\nfunc Judge(id string) (v Verdict) { dep.F(); return v }\n",
	})
	changes := map[string]string{
		"a new function": "func Added() {}\n",
		"new fields":     "type Reason struct{ Check, Evidence string }\n",
	}
	for _, c := range []struct {
		name  string
		files map[string]string
	}{
		{"a raised version of a module the library requires", map[string]string{"go.mod": mod("1.25", "v1.1.0")}},
		{"a raised Go version", map[string]string{"go.mod": mod("1.26", "v1.1.0")}},
		{"a new function, a new field, another parameter name and another body", map[string]string{
			"verdict.go": verdict + changes["a new function"] + changes["new fields"] + "\nfunc Judge(instance string) (v Verdict) { v.Reasons = make([]Reason, dep.F()); return v }\n",
		}},
		{"a package and a program under test", map[string]string{
			"test/helper/helper.go": "package helper\n\nfunc Helper() {}\n",
			"test/tool/main.go":     "package main\n\nfunc main() {}\n",
		}},
	} {
		commit(t, root, c.files)
		passing(t, root, c.name, "nothing else the library exported at v1.1.0 is gone or changed")
	}
	commit(t, root, map[string]string{"test/helper/helper.go": "", "test/tool/main.go": ""})
	passing(t, root, "the package and the program under test removed")
}

// Whatever changed, the program the check builds is the release's own: only
// its go.mod and go.sum differ.
func TestTheProgramIsTheReleases(t *testing.T) {
	proxy(t)
	const mod = "module example.com/lib\n\ngo 1.25\n\nrequire example.com/dep v1.0.0\n"
	source := map[string]string{
		"main.go":         program("lib.Answer()"),
		"other/other.go":  "// Package other has a line that ends in two bytes.\r\npackage other\n",
		"other/notes.txt": "$Format:%H$\n",
	}
	files := map[string]string{"go.mod": mod, "dep.go": "package lib\n\nimport _ \"example.com/dep\"\n"}
	for name, body := range source {
		files[consumerDir+"/"+name] = body
	}
	root := released(t, files)
	commit(t, root, map[string]string{
		"go.mod":                 strings.NewReplacer("1.25", "1.26", "v1.0.0", "v1.1.0").Replace(mod),
		consumerDir + "/main.go": program("1"),
	})
	work := t.TempDir()
	now, err := modserve.Publish(t.Context(), root, filepath.Join(work, "checkout"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := newComparison(t.Context(), root, "v1.1.0", now, filepath.Join(work, "release"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.run(t.Context(), t.Output()); err != nil {
		t.Error(err)
	}
	built := map[string]string{}
	err = fs.WalkDir(os.DirFS(c.program.Dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || name == "go.mod" || name == "go.sum" {
			return err
		}
		body, err := os.ReadFile(filepath.Join(c.program.Dir, name))
		built[name] = string(body)
		return err
	})
	if err != nil || !maps.Equal(built, source) {
		t.Errorf("%v: the check built %q, want the release's %q", err, built, source)
	}
}

func TestALibraryWithNoPackageBreaksEveryName(t *testing.T) {
	const names = "func Answer() int { return 1 }\n\ntype T struct{ F int }\n"
	for gone, files := range map[string]map[string]string{
		"moved":           {"lib.go": "", "sub/lib.go": "package sub\n\n" + names, consumerDir + "/main.go": strings.ReplaceAll(program("sub.Answer()"), "/lib", "/lib/sub")},
		"left with tests": {"lib.go": "", "lib_test.go": "package lib\n", consumerDir + "/main.go": "package main\n\nfunc main() {}\n"},
		"made a program":  {"lib.go": "package main\n\nfunc main() {}\n", consumerDir + "/main.go": "package main\n\nfunc main() {}\n"},
	} {
		root := released(t, library(names))
		commit(t, root, files)
		if text := failing(t, root, gone, "Answer"+everywhere, "T"+everywhere, "T.F"+everywhere); strings.Contains(text, "resolved") {
			t.Errorf("%s: the check says a module couldn't be resolved:\n%s", gone, text)
		}
		commit(t, root, map[string]string{ledgerFile: "example.com/lib.Answer: gone.\nexample.com/lib.T: gone.\n"})
		passing(t, root, gone+" and declared", "it uses example.com/lib.Answer, a declared break")
	}
}

func TestAReleaseWithNoPackage(t *testing.T) {
	root := released(t, map[string]string{
		"lib.go":                 "package main\n\nfunc main() {}\n",
		consumerDir + "/main.go": "package main\n\nfunc main() {}\n",
	})
	if _, err := check(t, root); err == nil || !strings.Contains(err.Error(), "v1.1.0 holds no package example.com/lib to compare with") {
		t.Errorf("the check returned %v", err)
	}
}

func TestAProgramWhoseModulesCantBeResolved(t *testing.T) {
	mod := clone[consumerDir+"/go.mod"]
	root := released(t, map[string]string{
		consumerDir + "/go.mod":  mod + "\nrequire example.com/absent v1.0.0\n",
		consumerDir + "/main.go": "package main\n\nimport _ \"example.com/absent\"\n\nfunc main() {}\n",
	})
	commit(t, root, map[string]string{consumerDir + "/go.mod": mod, consumerDir + "/main.go": program("lib.Answer()")})
	_, err := check(t, root)
	if err == nil || !strings.Contains(err.Error(), "v1.1.0's outside program: the consumer's module couldn't be resolved") || strings.Contains(err.Error(), "promise") {
		t.Errorf("the check returned %v", err)
	}
}

// When the last release lost the outside program, the check doesn't go back
// to an older one that has it.
func TestALastReleaseWithNoProgramFails(t *testing.T) {
	root := released(t, nil)
	run(t, root, "rm", "-rq", consumerDir)
	commit(t, root, nil)
	run(t, root, "tag", "v1.2.0")
	for name, body := range clone {
		write(t, root, name, body)
	}
	commit(t, root, nil)
	if out, err := check(t, root); err == nil || !strings.Contains(err.Error(), "v1.2.0, the last release, has no compat/consumer") || strings.Contains(out, "did not run") {
		t.Errorf("the check returned %v and printed\n%s", err, out)
	}
}

// A type's line and its member's are both used when both broke, whichever
// comes first.
func TestATypeAndItsMemberDeclared(t *testing.T) {
	const whole, field = "example.com/lib.T: removed.\n", "example.com/lib.T.F: removed.\n"
	root := released(t, map[string]string{"t.go": "package lib\n\ntype T struct{ F, G int }\n"})
	commit(t, root, map[string]string{"t.go": ""})
	for _, ledger := range []string{whole + field, field + whole} {
		commit(t, root, map[string]string{ledgerFile: ledger})
		passing(t, root, ledger, strings.TrimSpace(whole), strings.TrimSpace(field))
	}
	commit(t, root, map[string]string{ledgerFile: whole + whole})
	if _, err := check(t, root); err == nil || !strings.Contains(err.Error(), ledgerFile+":2: line 1 declares example.com/lib.T too") {
		t.Errorf("with two lines for one name, the check returned %v", err)
	}
}

// Where a name changed in one way on one system and another way on the other,
// the check says both.
func TestABreakThatDiffersByPlatform(t *testing.T) {
	root := released(t, map[string]string{"count.go": "package lib\n\nfunc Count() int { return 1 }\n"})
	commit(t, root, map[string]string{"count.go": "", "count_linux.go": "package lib\n\nfunc Count() string { return \"\" }\n"})
	_, err := check(t, root)
	const want = "  example.com/lib.Count" + everywhere +
		"    on linux/amd64, linux/arm64\n    was: func Count() int\n    now: func Count() string\n" +
		"    on darwin/amd64, darwin/arm64\n    was: func Count() int\n    now: gone\n"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the check returned %v, want it to hold\n%s", err, want)
	}
}

// Another module path takes every name away. It is said once, whatever the
// release's ledger holds.
func TestAnotherModulePathBreaksThePromise(t *testing.T) {
	root := released(t, map[string]string{ledgerFile: "example.com/lib.Old: removed.\n"})
	moved := map[string]string{}
	for name, body := range clone {
		moved[name] = strings.ReplaceAll(body, "example.com/lib", "example.com/moved")
	}
	moved[ledgerFile] = ""
	commit(t, root, moved)
	if _, err := check(t, root); err == nil || !strings.Contains(err.Error(), "the library is example.com/lib at v1.1.0 and example.com/moved now") || !strings.Contains(err.Error(), "compatibility promise") {
		t.Errorf("the check returned %v", err)
	}
}

func TestReadLedger(t *testing.T) {
	const pkg = "example.com/lib"
	for text, want := range map[string]string{
		"":                               "[]",
		"example.com/lib.A: one: two.\n": "[{A one: two.}]",
		"example.com/lib.A: x\n\nexample.com/lib.A.B: y\n":                   "[{A x} {A.B y}]",
		"example.com/lib.A: x\nexample.com/lib.B: y\nexample.com/lib.A: z\n": "compat/breaking.txt:3: line 1 declares example.com/lib.A too",
		"example.com/lib.A:\n":        "compat/breaking.txt:1: ",
		"example.com/lib.A:  \n":      "compat/breaking.txt:1: ",
		"example.com/lib.a: x\n":      "compat/breaking.txt:1: ",
		"example.com/lib.A.b: x\n":    "compat/breaking.txt:1: ",
		"example.com/lib.A.B.C: x\n":  "compat/breaking.txt:1: ",
		"example.com/lib/sub.A: x\n":  "compat/breaking.txt:1: ",
		"A: x\n":                      "compat/breaking.txt:1: ",
		"\n# a note\n":                "compat/breaking.txt:2: ",
		" example.com/lib.A: spaced ": "compat/breaking.txt:1: ",
	} {
		root := t.TempDir()
		write(t, root, ledgerFile, text)
		got, err := readLedger(root, pkg)
		if refused := strings.HasPrefix(want, ledgerFile); refused != (err != nil) || refused && !strings.HasPrefix(err.Error(), want) || !refused && fmt.Sprint(got) != want {
			t.Errorf("%q: got %v and %v, want %s", text, got, err, want)
		}
	}
	if got, err := readLedger(t.TempDir(), pkg); got != nil || err != nil {
		t.Errorf("with no ledger, got %v and %v", got, err)
	}
	if got, err := readLedger("../..", "github.com/tsukumogami/niwa"); err != nil {
		t.Errorf("the ledger holds %v and gives %v", got, err)
	}
}

// The check leaves nothing behind, in the repository or beside it.
func TestTheCheckWritesNothingItLeaves(t *testing.T) {
	root := released(t, nil)
	write(t, root, "untracked.go", "package lib\n")
	state := func() string {
		var all strings.Builder
		for _, args := range [][]string{{"status", "--porcelain", "--ignored"}, {"for-each-ref"}, {"rev-parse", "HEAD"}, {"stash", "list"}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = root
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			all.Write(out)
		}
		return all.String()
	}
	before, tmp := state(), t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("GOTMPDIR", tmp)
	passing(t, root, "with a file git doesn't track")
	if after := state(); after != before {
		t.Errorf("the repository was\n%s\nand is\n%s", before, after)
	}
	left, err := os.ReadDir(tmp)
	if err != nil || len(left) > 0 {
		t.Errorf("the check left %v in the temporary directory (%v)", left, err)
	}
}
