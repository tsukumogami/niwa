package tomlread

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/tsukumogami/niwa/internal/testutil/brokentoml"
)

const quotes3, ticks3 = `"""`, `'''`

func scanned(content string) scan {
	s := scan{in: content}
	s.run()
	return s
}

func decode(content string) error {
	var v map[string]any
	_, err := Decode("some/file.toml", []byte(content), &v)
	return err
}

// nested gives content of exactly n levels, in each form TOML nests in.
var nested = map[string]func(n int) string{
	"arrays": func(n int) string {
		return "a = " + strings.Repeat("[", n-1) + strings.Repeat("]", n-1)
	},
	"arrays over lines, with comments": func(n int) string {
		return "a = " + strings.Repeat("[ # [\n", n-1) + strings.Repeat("\n]", n-1)
	},
	"inline tables": func(n int) string {
		return "a = " + strings.Repeat("{a = ", n-1) + "1" + strings.Repeat("}", n-1)
	},
	"a dotted key":        func(n int) string { return strings.Repeat("a.", n-1) + "a = 1" },
	"a quoted dotted key": func(n int) string { return strings.Repeat(`"]" . `, n-1) + "'=' = 1" },
	"a dotted header":     func(n int) string { return "[" + strings.Repeat("a.", n-1) + "a]" },
	"an array header":     func(n int) string { return "[[" + strings.Repeat("a.", n-1) + "a]]" },
	"dotted keys in inline tables": func(n int) string {
		return "a.b = " + strings.Repeat("{a.b = ", (n-2)/2) + strings.Repeat("[", n%2) + strings.Repeat("]", n%2) + pad(n) + strings.Repeat("}", (n-2)/2)
	},
	"all of them": func(n int) string {
		// 2 for the header, 2 for the key, then 4 a round.
		rounds, rest := (n-4)/4, (n-4)%4
		return "[x.y]\na.b = " + strings.Repeat("[{c.d = [", rounds) + strings.Repeat("[", rest) +
			strings.Repeat("]", rest) + strings.Repeat("]}]", rounds)
	},
}

// pad is the innermost value where an even n leaves none.
func pad(n int) string {
	if n%2 == 0 {
		return "1"
	}
	return ""
}

func TestEachFormOfNestingLoadsAtTheLimitAndIsRefusedPastIt(t *testing.T) {
	for name, content := range nested {
		t.Run(name, func(t *testing.T) {
			at := content(MaxDepth)
			if s := scanned(at); s.deepest != MaxDepth || !s.ended {
				t.Fatalf("scanned %d levels (whole: %v), want %d, in\n%s", s.deepest, s.ended, MaxDepth, at)
			}
			if err := decode(at); err != nil {
				t.Errorf("%d levels: %v", MaxDepth, err)
			}
			var lerr *LimitError
			err := decode(content(MaxDepth + 1))
			if !errors.As(err, &lerr) {
				t.Fatalf("%d levels gave %v, want a limit error", MaxDepth+1, err)
			}
			if want := "some/file.toml is nested too deeply: niwa reads TOML of at most 64 levels"; err.Error() != want {
				t.Errorf("got %q, want %q", err, want)
			}
		})
	}
}

func TestWhatDoesNotNestIsNotCounted(t *testing.T) {
	deep := strings.Repeat("[{", 100)
	var siblings, values strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&siblings, "[t%d]\na = [1, {b = 2}]\n[[u]]\n", i)
		fmt.Fprintf(&values, "[1], {a = 1}, '[', # {\n")
	}
	for name, tc := range map[string]struct {
		content string
		levels  int
	}{
		"a basic string":             {`a = "` + deep + `\"` + deep + `\\"`, 1},
		"a literal string":           {`a = '` + deep + `\'`, 1},
		"a multi-line basic string":  {"a = " + quotes3 + "\n" + deep + "\n\"" + deep + `\"""` + deep + `""` + quotes3, 1},
		"a multi-line literal one":   {"a = " + ticks3 + "\n" + deep + "''" + deep + "\n''" + ticks3, 1},
		"empty strings":              {`a = ["", '', """""", ''''''] # ` + deep, 2},
		"a comment":                  {"# " + deep + "\na = 1 # " + deep + "\n[b] # " + deep, 1},
		"a comment in an array":      {"a = [ # " + deep + "\n1, # " + deep + "\n]", 2},
		"a quoted key":               {`"` + deep + `" = 1`, 1},
		"a quoted header":            {`["` + deep + `".'` + deep + `']`, 2},
		"a date and a time":          {"a = 2024-01-02 03:04:05Z # " + deep + "\nb = [1979-05-27 07:32:00, 1]", 2},
		"many sibling tables":        {siblings.String(), 4},
		"many values in one array":   {"a = [" + values.String() + "]", 3},
		"a byte order mark":          {"\xef\xbb\xbfa = [1]", 2},
		"windows line ends":          {"[a]\r\nb = [\r\n1,\r\n]\r\n", 3},
		"an inline table over lines": {"a = {\n b = 1, # }\n c = [2],\n}", 3},
	} {
		t.Run(name, func(t *testing.T) {
			if err := decode(tc.content); err != nil {
				t.Fatal(err)
			}
			if s := scanned(tc.content); s.deepest != tc.levels || !s.ended {
				t.Errorf("scanned %d levels (whole: %v), want %d", s.deepest, s.ended, tc.levels)
			}
		})
	}
}

// Broken content gives an error at the parser's line, unless a limit is passed
// before the point where it breaks.
func TestBrokenContentGivesTheParsersLine(t *testing.T) {
	for _, content := range []string{
		"a = [", "a = [[1]", "a = {b = 1", `a = "[`, "a = '[\n'", "a = " + quotes3 + "[", "a = " + ticks3,
		"a", "a =", "a = 1 2", "a = ]", "[a", "[[a]", "[a]]", "[a] b", "[]", "a..b = 1", "a = [1 2]", "a = [,]",
		"a = {,}", "a = {b = 1,,}", "a = 1\na = 2", "a = 1\rb = 2", "a = \x00", "\xff", "a = {b}", `"""a""" = 1`,
	} {
		var v map[string]any
		_, want := toml.Decode(content, &v)
		var ours *ParseError
		var theirs toml.ParseError
		if got := decode(content); !errors.As(want, &theirs) || !errors.As(got, &ours) || ours.Line != theirs.Position.Line {
			t.Errorf("%q gave %v, the parser gives %v", content, got, want)
		}
	}
	if err := decode("a = " + strings.Repeat("[", MaxDepth)); !isLimit(err) {
		t.Errorf("unclosed arrays past the limit gave %v", err)
	}
}

func isLimit(err error) bool {
	var lerr *LimitError
	return errors.As(err, &lerr)
}

// Random content, most of it broken, is given to the scan and to the parser.
// What follows it is 70 levels deep, few enough for the parser, and ends in a
// byte that is an error only where a value or name is read. When the parser
// gets as far as that byte, it went through every level, so the scan has to
// have refused the content.
//
// After a change to the scan or a new parser version, run it for longer: with
// TOMLREAD_SEED set to a number, it takes that seed and ten times the rounds.
func TestTheScanMissesNothingTheParserReaches(t *testing.T) {
	pieces := []string{
		"[", "[", "[[", "]", "]", "]]", "{", "{", "}", "}", ",", ",", "=", " = ", ".", " ", "\n", "\n", "\r\n", "\r", "#", "\t",
		`"`, `'`, quotes3, ticks3, `\`, `\"`, `\\`, "a", "b", "a = ", "b = ", "\na = ", "\nb = ", "\n[c]\n", "\n[[d]]\n",
		"1", "true", "1979-05-27 07:32:00", "1.5", "-", "é", "\x00", "\"x\"", "'y'",
	}
	tails := []string{
		strings.Repeat("[", 70) + "@",
		strings.Repeat("{a=", 70) + "@",
		strings.Repeat("a.", 70) + "@",
		strings.Repeat("[{a=", 35) + "@",
	}
	seed, rounds := int64(1), 40000
	if env := os.Getenv("TOMLREAD_SEED"); env != "" {
		n, err := strconv.ParseInt(env, 10, 64)
		if err != nil {
			t.Fatalf("TOMLREAD_SEED: %v", err)
		}
		seed, rounds = n, 400000
	}
	rng := rand.New(rand.NewSource(seed))
	reached, loaded := 0, 0
	for range rounds {
		var b strings.Builder
		for range rng.Intn(16) {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		content := b.String()

		var v map[string]any
		_, want := toml.Decode(content, &v)
		got := decode(content)
		if (got == nil) != (want == nil) {
			t.Fatalf("%q gave %v, the parser gives %v", content, got, want)
		}
		var ours *ParseError
		var theirs toml.ParseError
		if errors.As(got, &ours) && (!errors.As(want, &theirs) || ours.Line != theirs.Position.Line) {
			t.Fatalf("%q gave %v, the parser gives %v", content, got, want)
		}
		if want == nil {
			loaded++
			if s := scanned(content); !s.ended {
				t.Fatalf("the parser takes %q and the scan stopped at byte %d", content, s.pos)
			}
		}

		for _, tail := range tails {
			_, err := toml.Decode(content+tail, &v)
			var perr toml.ParseError
			if !errors.As(err, &perr) || !strings.Contains(perr.Message, "'@'") {
				continue
			}
			reached++
			if !isLimit(decode(content + tail)) {
				t.Fatalf("the parser goes %q deep after %q and the scan doesn't refuse it", tail, content)
			}
		}
	}
	if reached < rounds/20 || loaded < rounds/100 {
		t.Errorf("only %d of %d tails were reached and %d contents loaded; the pieces no longer test much", reached, rounds*len(tails), loaded)
	}
}

// An error from the parser is replaced, not wrapped: nothing in its chain has
// the parser's text.
func TestParserErrorsAreReplaced(t *testing.T) {
	for _, tc := range brokentoml.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			var v map[string]any
			_, parser := toml.Decode(tc.Content, &v)
			if parser == nil || !strings.Contains(parser.Error(), tc.Value) {
				t.Fatalf("the parser gives %v, which no longer quotes %q: this case tests nothing", parser, tc.Value)
			}
			_, err := Decode("some/file.toml", []byte(tc.Content), &v)
			if want := "some/file.toml, line 2: " + syntaxProblem; err == nil || err.Error() != want {
				t.Errorf("got %v, want %q", err, want)
			}
			if errors.Unwrap(err) != nil || errors.As(err, new(toml.ParseError)) {
				t.Errorf("%v wraps another error", err)
			}
		})
	}
}

type ownHook struct{}

func (*ownHook) UnmarshalTOML(any) error { return Errorf("own words, got %T", 1) }

type otherHook struct{}

func (*otherHook) UnmarshalText(b []byte) error { return fmt.Errorf("bad %s", b) }

// A value that doesn't fit gives the line and either the words of niwa's own
// decode hook or general ones, never the parser's or another package's.
func TestAValueThatDoesNotFit(t *testing.T) {
	var v struct {
		Own   ownHook
		Other otherHook
		Small int8
		Text  string
		Wait  time.Duration
		When  time.Time
		List  []struct{ Text string }
		Tag   int8           `toml:"tagged"`
		Names map[string]int `toml:"names"`
		Table *struct {
			Inner bool `toml:"inner"`
			Last  bool `toml:"last"`
		} `toml:"table"`
	}
	says := func(what string) string { return fmt.Sprintf(valueProblem, what) }
	for content, want := range map[string]string{
		"own = 1":               "own words, got int",
		"other = \"fakevalue\"": says("a value"),
		"small = 481516":        says("a value"),
		"text = 481516":         says("a value"),
		"wait = \"fakevalue\"":  says("a value"),
		"when = \"fakevalue\"":  says("a value"),
		"[[list]]\ntext = 4815": says("a value"),
		// A key is named only by a tag in the type decoded into.
		"tagged = \"fakevalue\"":                 says("tagged"),
		"tagged = 481516":                        says("tagged"),
		"names.fakevalue = \"x\"":                says("names, or a value in it,"),
		"[table]\ninner = 481516":                says("table.inner"),
		"[table]\nfakevalue = 1\ninner = 481516": says("table.inner"),
	} {
		line := 2 + strings.Count(content, "\n")
		_, err := Decode("f.toml", []byte("\n"+content+"\n"), &v)
		if full := fmt.Sprintf("f.toml, line %d: %s", line, want); err == nil || err.Error() != full {
			t.Errorf("%q gave %v, want %q", content, err, full)
		}
		if errors.Unwrap(err) != nil {
			t.Errorf("%q: %v wraps another error", content, err)
		}
	}
}

// With several values that don't fit, the line and the key are of the same one.
func TestTheLineAndTheKeyAreOfOneValue(t *testing.T) {
	var v struct {
		B int `toml:"b"`
		A int `toml:"a"`
		C int `toml:"c"`
	}
	for range 50 {
		_, err := Decode("f.toml", []byte("a = true\nb = true\nc = true\n"), &v)
		if want := "f.toml, line 2: " + fmt.Sprintf(valueProblem, "b"); err == nil || err.Error() != want {
			t.Fatalf("got %v, want %q", err, want)
		}
		_, err = Decode("f.toml", []byte("a = true\nA = true\n"), &v)
		if want := "f.toml, line 2: " + fmt.Sprintf(valueProblem, "a"); err == nil || err.Error() != want {
			t.Fatalf("got %v, want %q", err, want)
		}
	}
}

// In a list of several entries the place stands without a line, since the
// parser's can be another entry's. A place holds no name from the file.
func TestThePlaceInListsAndNamedTables(t *testing.T) {
	type entry struct {
		Org  string  `toml:"org"`
		Hook ownHook `toml:"hook"`
	}
	for content, want := range map[string]string{
		"[[list]]\norg = 4815\n[[list]]\norg = \"x\"\n": "f.toml: " + fmt.Sprintf(valueProblem, "list[0].org"),
		"[[list]]\norg = \"x\"\n[[list]]\norg = 4815\n": "f.toml: " + fmt.Sprintf(valueProblem, "list[1].org"),
		"[[list]]\norg = \"x\"\n[[list]]\norg.a = 1\n":  "f.toml: " + fmt.Sprintf(valueProblem, "list[1].org"),
		"[[list]]\nhook = 1\n[[list]]\nhook.a = 1\n":    "f.toml: in list[0].hook: own words, got int",
		"[[LIST]]\nORG = 4815\n[[LIST]]\norg = \"x\"\n": "f.toml: " + fmt.Sprintf(valueProblem, "list[0].org"),
		"[[list]]\norg = 4815\n":                        "f.toml, line 2: " + fmt.Sprintf(valueProblem, "list[0].org"),
		"[named.fakevalue]\norg = 4815\n":               "f.toml, line 2: " + fmt.Sprintf(valueProblem, "named.<name>.org"),
		"[[list]]\nhook = 1\n[[list]]\norg = \"x\"\n":   "f.toml: in list[0].hook: own words, got int",
		"list = 4815\n": "f.toml, line 1: " + fmt.Sprintf(valueProblem, "list, or a value in it,"),
	} {
		var v struct {
			List  []entry          `toml:"list"`
			Named map[string]entry `toml:"named"`
		}
		if _, err := Decode("f.toml", []byte(content), &v); err == nil || err.Error() != want {
			t.Errorf("%q gave %v, want %q", content, err, want)
		}
	}
}

// refusingTable is a target that decodes itself and has a tag, which its hook
// doesn't use.
type refusingTable struct {
	A string `toml:"a"`
}

func (*refusingTable) UnmarshalTOML(any) error { return Errorf("own words") }

func TestTheTargetItself(t *testing.T) {
	if _, err := Decode("f.toml", []byte("a = 1\n"), &refusingTable{}); err == nil || err.Error() != "f.toml: own words" {
		t.Errorf("got %v, want the target's own words", err)
	}
	for _, v := range []any{nil, (*refusingTable)(nil), map[string]any{}} {
		if _, err := Decode("f.toml", []byte("a = 1\n"), v); err == nil {
			t.Errorf("no error for a target of %T", v)
		}
	}
}

func TestSizeLimit(t *testing.T) {
	const want = " is too large: niwa reads TOML of at most 16 MiB"
	content := []byte("a = 1\n#" + strings.Repeat("x", MaxBytes-7))
	path := filepath.Join(t.TempDir(), "f.toml")
	for _, over := range []bool{false, true} {
		if over {
			content = append(content, 'x')
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		_, derr := Decode("some/file.toml", content, &v)
		_, ferr := DecodeFile(path, &v)
		if !over {
			if derr != nil || ferr != nil {
				t.Errorf("a file of the limit's size gave %v and %v", derr, ferr)
			}
			continue
		}
		if derr == nil || derr.Error() != "some/file.toml"+want {
			t.Errorf("Decode gave %v", derr)
		}
		if ferr == nil || ferr.Error() != path+want {
			t.Errorf("DecodeFile gave %v", ferr)
		}
	}
	if _, err := ReadFile(filepath.Join(t.TempDir(), "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file gave %v", err)
	}
}

// A long table name above many short keys is small in the file and large in
// the parser, which writes out the full name of each key.
func TestNamesThatExpandAreTooLarge(t *testing.T) {
	name := strings.Repeat("x", 100_000)
	content := "[" + name + "]\n"
	for i := range 1000 {
		content += fmt.Sprintf("k%d = 1\n", i)
	}
	if err := decode(content); err == nil || err.Error() != tooLongNames {
		t.Errorf("got %v, want %q", err, tooLongNames)
	}
}

const tooLongNames = "some/file.toml has table and key names that are too long: written out in full, as in table.key, once for each part of a name and each array and inline table, they come to more than 64 MiB; shorten the longest names or keep less under them"

func TestNamesLimit(t *testing.T) {
	// A header of n bytes counts n+1, and each key under it n+1 again and one
	// more than its own length. The last key makes up the rest.
	const n = 1 << 20
	content := "[" + strings.Repeat("x", n) + "]\n"
	left := maxNameBytes - (n + 1)
	for i := 0; left > 2*(n+10); i++ {
		key := fmt.Sprintf("k%d", i)
		content += key + " = 1\n"
		left -= n + 1 + len(key) + 1
	}
	last := strings.Repeat("y", left-(n+1)-1)
	if s := scanned(content + last + " = 1"); s.names != maxNameBytes {
		t.Fatalf("the names count %d bytes, want %d", s.names, maxNameBytes)
	}
	if err := decode(content + last + " = 1"); err != nil {
		t.Errorf("names at the limit gave %.200s", err)
	}
	if err := decode(content + last + "y = 1"); err == nil || err.Error() != tooLongNames {
		t.Errorf("names one byte past the limit gave %v, want %q", err, tooLongNames)
	}
}

// A real file can hold a table for each of thousands of folders. This one has
// that shape and is over 10 MiB.
func TestALargeOrdinaryFileLoads(t *testing.T) {
	var b strings.Builder
	b.WriteString("model = \"m\"\n[mcp_servers.one]\ncommand = \"c\"\nargs = [\"-a\", \"-b\"]\n")
	n := 0
	for ; b.Len() < 11<<20; n++ {
		fmt.Fprintf(&b, "\n[projects.\"/home/someone/dev/workspaces/project/instance-%06d/public/repository\"]\ntrust_level = \"trusted\"\n", n)
	}
	var v struct {
		Projects map[string]map[string]string `toml:"projects"`
	}
	if _, err := Decode("f", []byte(b.String()), &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Projects) != n {
		t.Errorf("read %d tables of %d", len(v.Projects), n)
	}
}

// Every other package decodes TOML through this one: a direct call to the
// parser would have no limits.
func TestOnlyThisPackageCallsTheParser(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); path != root && (strings.HasPrefix(n, ".") || n == "testdata" || n == "tomlread") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files++
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, call := range directDecodes(f) {
			t.Errorf("%s: use tomlread, which has limits, in place of the parser", fset.Position(call))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Errorf("only %d files were read from %s", files, root)
	}
}

// directDecodes gives the places f uses a decoding name of the parser's.
func directDecodes(f *ast.File) []token.Pos {
	var found []token.Pos
	name := ""
	for _, imp := range f.Imports {
		if imp.Path.Value != `"github.com/BurntSushi/toml"` {
			continue
		}
		name = "toml"
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name == "." {
			found = append(found, imp.Pos())
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && name != "" {
			x, ok := sel.X.(*ast.Ident)
			if ok && x.Name == name && (strings.Contains(sel.Sel.Name, "Decode") || sel.Sel.Name == "Unmarshal") {
				found = append(found, sel.Pos())
			}
		}
		return true
	})
	return found
}

func TestDirectDecodesAreFound(t *testing.T) {
	for src, want := range map[string]int{
		`import "github.com/BurntSushi/toml"; var _ = toml.Unmarshal`:                                  1,
		`import t "github.com/BurntSushi/toml"; func f() { t.DecodeFile("", nil); t.NewDecoder(nil) }`: 2,
		`import . "github.com/BurntSushi/toml"`:                                                        1,
		`import "github.com/BurntSushi/toml"; var _ = toml.NewEncoder; var _ toml.MetaData`:            0,
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", "package x; "+src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(directDecodes(f)); got != want {
			t.Errorf("%s: found %d, want %d", src, got, want)
		}
	}
}
