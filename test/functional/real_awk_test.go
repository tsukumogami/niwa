package functional

import (
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// realAwkFiles are the files each run starts with. prog.awk writes to every
// operand below out, so what changes there shows which words were operands.
var realAwkFiles = map[string]string{
	"data":     "a:b c\n",
	"prog.awk": "BEGIN { for (i = 1; i < ARGC; i++) if (ARGV[i] ~ /^out/) print \"ran\" > ARGV[i] }\n",
	"out/a":    "a\n",
	"out/b":    "b\n",
}

// realAwkRow is one command: the words after awk, and the files below out it
// writes, with what they then hold.
type realAwkRow struct {
	name string
	args []string
	want map[string]string
}

const (
	realAwkPrint = `{ print "ran" > "out/p" }`
	realAwkValue = `{ print name > "out/p" }`
	realAwkField = `{ print $2 > "out/p" }`
)

var (
	realAwkProgram = map[string]string{"out/p": "ran\n"}
	realAwkOperand = map[string]string{"out/a": "ran\n"}
	realAwkBoth    = map[string]string{"out/a": "ran\n", "out/b": "ran\n"}
	realAwkBlue    = map[string]string{"out/p": "blue\n"}
	realAwkSecond  = map[string]string{"out/p": "b c\n"}
)

// The rules every awk shares.
var realAwkPOSIX = []realAwkRow{
	{"value attached to -v", []string{"-vname=blue", realAwkValue, "data"}, realAwkBlue},
	{"value of -v in the next word", []string{"-v", "name=blue", realAwkValue, "data"}, realAwkBlue},
	{"value attached to -F", []string{"-F:", realAwkField, "data"}, realAwkSecond},
	{"value of -F in the next word", []string{"-F", ":", realAwkField, "data"}, realAwkSecond},
	{"a value, then another option", []string{"-vname=blue", "-F:", realAwkValue, "data"}, realAwkBlue},
	{"-- ends the options", []string{"-vname=blue", "--", "-1 " + realAwkValue, "data"}, realAwkBlue},
	{"program file in the next word", []string{"-f", "prog.awk", "out/a"}, realAwkOperand},
	{"program file attached to -f", []string{"-fprog.awk", "out/a"}, realAwkOperand},
	{"program file after a value", []string{"-vname=blue", "-f", "prog.awk", "out/a", "out/b"}, realAwkBoth},
	{"- is an operand", []string{"-f", "prog.awk", "-", "-v", "out/a"}, realAwkOperand},
}

// The rules of gawk's own options. An option that keeps the program from
// running has no row.
var realAwkGawk = []realAwkRow{
	{"program attached to -e", []string{"-e" + realAwkPrint, "data"}, realAwkProgram},
	{"every -e is program text", []string{"-e", realAwkPrint, "-e", `{ print "ran" > "out/q" }`, "data"}, map[string]string{"out/p": "ran\n", "out/q": "ran\n"}},
	{"value of -l", []string{"-l", "filefuncs", realAwkPrint, "data"}, realAwkProgram},
	{"value of -i", []string{"-i", "./lib.awk", realAwkPrint, "data"}, realAwkProgram},
	{"-d never takes the next word", []string{"-d", realAwkPrint, "data"}, realAwkProgram},
	{"-L never takes the next word", []string{"-L", realAwkPrint, "data"}, realAwkProgram},
	{"-p never takes the next word", []string{"-p", realAwkPrint, "data"}, realAwkProgram},
	{"-W's value is a long option", []string{"-W", "traditional", realAwkPrint, "data"}, realAwkProgram},
	{"-W exec is a program file", []string{"-W", "exec", "prog.awk", "out/a"}, realAwkOperand},
	{"value attached to -W", []string{"-Wexec", "prog.awk", "out/a"}, realAwkOperand},
	{"a long name cut short", []string{"--ass", "name=blue", realAwkValue, "data"}, realAwkBlue},
	{"--field-separator cut short", []string{"--field", ":", realAwkField, "data"}, realAwkSecond},
	{"--load cut short", []string{"--loa", "filefuncs", realAwkPrint, "data"}, realAwkProgram},
	{"--source cut short", []string{"--sou", "1", "--sou", realAwkPrint, "data"}, realAwkProgram},
	{"program file after a flag", []string{"-bf", "prog.awk", "out/a"}, realAwkOperand},
	{"program file by a name cut short", []string{"--fil", "prog.awk", "out/a"}, realAwkOperand},
	{"-E ends the options", []string{"-E", "prog.awk", "-v", "out/a"}, realAwkOperand},
	{"--exec is a program file", []string{"--exec", "prog.awk", "out/a"}, realAwkOperand},
	{"inplace attached to -i", []string{"-iinplace", `{ print "ran" }`, "out/a"}, realAwkOperand},
	{"inplace in the next word", []string{"-i", "inplace", `{ print "ran" }`, "out/a"}, realAwkOperand},
	{"inplace after =", []string{"--include=inplace", `{ print "ran" }`, "out/a"}, realAwkOperand},
}

// Some options that not every awk knows. One that doesn't know an option drops
// the word and takes the next one as its program, or refuses to run.
var realAwkUnknown = []string{
	"-e", "-iinplace", "-d", "-L", "-p", "-dv", "-Lv", "-pv", "-Dv", "-ov",
	"--assign=", "--sou", "--source", "--include=inplace",
}

// To find the files awk writes, the gate reads awk's options by rules taken
// from the awks' manuals (readAwk in internal/shellops). This test is here to
// check those rules on real awks: it runs each one the host has on harmless
// files in a folder of its own, and checks which words it took as its program,
// program file, values and operands, and that the gate finds every file it
// wrote. An awk that isn't there is a skipped subtest. readAwk's comment says
// where a new rule's row goes.
func TestRealAwkOptions(t *testing.T) {
	found := false
	for _, name := range []string{"awk", "gawk", "mawk"} {
		t.Run(name, func(t *testing.T) {
			path, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("no %s on PATH", name)
			}
			found = true
			// An awk is told by what it says, since awk leads to another one on
			// many hosts.
			out, _ := realAwkRun(t, path, t.TempDir(), "--version")
			version, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
			t.Logf("%s is %q", name, version)

			for _, row := range realAwkPOSIX {
				t.Run(row.name, func(t *testing.T) {
					if got, out := realAwkWrites(t, path, name, row.args); !maps.Equal(got, row.want) {
						t.Errorf("%q wrote %q, want %q\n%s", row.args, got, row.want, out)
					}
				})
			}
			t.Run("gawk's options", func(t *testing.T) {
				if !strings.HasPrefix(version, "GNU Awk") {
					t.Skipf("%s isn't gawk", name)
				}
				for _, row := range realAwkGawk {
					t.Run(row.name, func(t *testing.T) {
						if got, out := realAwkWrites(t, path, name, row.args); !maps.Equal(got, row.want) {
							t.Errorf("%q wrote %q, want %q\n%s", row.args, got, row.want, out)
						}
					})
				}
			})
			// The BSD awk's one option that is a word of its own. It lets the
			// program write no file, so the program prints.
			t.Run("-safe is one word", func(t *testing.T) {
				if !strings.HasPrefix(version, "awk version") {
					t.Skipf("%s isn't the BSD awk", name)
				}
				if out, err := realAwkRun(t, path, t.TempDir(), "-safe", "-vname=blue", "BEGIN { print name }"); err != nil || out != "blue\n" {
					t.Errorf("-safe: %v, printed %q, want blue", err, out)
				}
			})
			for _, option := range realAwkUnknown {
				t.Run("next word after "+option, func(t *testing.T) {
					if option == "-Dv" && strings.HasPrefix(version, "GNU Awk") {
						t.Skip("-D starts gawk's debugger")
					}
					for _, before := range [][]string{nil, {"-vname=blue"}, {"-F:"}} {
						args := append(append([]string{}, before...), option, realAwkPrint, "data")
						got, out := realAwkWrites(t, path, name, args)
						if len(got) > 0 && !maps.Equal(got, realAwkProgram) {
							t.Errorf("%q wrote %q, want %q or nothing\n%s", args, got, realAwkProgram, out)
						}
						t.Logf("%q ran the next word: %t", args, len(got) > 0)
					}
				})
			}
		})
	}
	if !found {
		t.Skip("no awk, gawk or mawk on PATH")
	}
}

// realAwkWrites runs the awk at path with args in a folder with realAwkFiles
// and returns the files below out it changed or made, and what it printed. It
// fails the test when the gate, reading the same command with the awk called
// name, doesn't find one of them.
func realAwkWrites(t *testing.T, path, name string, args []string) (map[string]string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, body := range realAwkFiles {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "lib.awk"), []byte("function unused() { }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := realAwkRun(t, path, dir, args...)
	if err != nil {
		out += err.Error()
	}
	files, err := os.ReadDir(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	wrote := map[string]string{}
	for _, f := range files {
		p := "out/" + f.Name()
		body, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != realAwkFiles[p] {
			wrote[p] = string(body)
		}
	}

	line := name
	for _, a := range args {
		line += " '" + a + "'"
	}
	found := map[string]bool{}
	for _, w := range shellops.Classify(line, shellops.Options{Cwd: dir}).Writes {
		found[w.Path] = true
	}
	for p := range wrote {
		if !found[p] {
			t.Errorf("%s wrote %s, which the gate doesn't find", line, p)
		}
	}
	return wrote, out
}

// realAwkRun runs the awk at path in dir with nothing on its input, for a few
// seconds at most.
func realAwkRun(t *testing.T, path, dir string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"}
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Errorf("%s %q didn't end in time", path, args)
	}
	return out.String(), err
}
