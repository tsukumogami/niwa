package shellops

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The differential test runs each case in a real bash and zsh whose PATH
// holds only recording stubs (and a few harmless tools the cases need), then
// checks that every gated program the shell actually ran is a command the
// classifier found, word for word or through a glob it kept. A shell the host
// lacks is skipped. The cases are grammar slots, not corpus rows: a stub only
// records, but a row may name an absolute path the stubs don't cover.

var differentialStubs = []string{"gh", "git", "curl", "niwa"}

// differentialTools are linked into the stub directory from the host so
// the cases can use them; none of them reaches a network or a repository.
var differentialTools = []string{"xargs", "env", "cat", "printf", "true"}

var differentialCases = []string{
	`gh pr merge 12`,
	`command gh pr merge 12`,
	`exec gh pr view 1`,
	`env A=1 gh issue close 5`,
	`G=gh; $G pr merge 12`,
	`gh pr {merge,view} 12`,
	`{gh,} pr merge 12`,
	`gh pr mer{g,}e 12`,
	`git push {--force,} origin feature`,
	`echo 12 | xargs gh pr merge`,
	`printf '%s\n' 1 2 | xargs -n1 gh pr view`,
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
}

func TestDifferentialShells(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real shells")
	}
	dir := t.TempDir()
	stubs := filepath.Join(dir, "bin")
	if err := os.Mkdir(stubs, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "calls.log")
	stub := "#!/bin/sh\nprintf '%s' \"${0##*/}\" >> \"$DIFF_LOG\"\nfor a in \"$@\"; do printf '\\037%s' \"$a\" >> \"$DIFF_LOG\"; done\nprintf '\\n' >> \"$DIFF_LOG\"\n"
	for _, name := range differentialStubs {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range append(differentialTools, "sh", "bash") {
		if p, err := exec.LookPath(name); err == nil {
			_ = os.Symlink(p, filepath.Join(stubs, name))
		}
	}
	shells := map[string][]string{
		"bash": {"--norc", "--noprofile", "-c"},
		"zsh":  {"-f", "-c"},
	}
	ran := 0
	for shell, flags := range shells {
		bin, err := exec.LookPath(shell)
		if err != nil {
			t.Logf("%s not installed; skipped", shell)
			continue
		}
		for _, src := range differentialCases {
			_ = os.Remove(log)
			cmd := exec.Command(bin, append(flags, src)...)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + stubs, "DIFF_LOG=" + log, "HOME=" + dir}
			_ = cmd.Run() // a case may fail after its calls; the log is what counts
			ran++
			data, _ := os.ReadFile(log)
			r := Classify(src, Options{Cwd: dir})
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				if line == "" {
					continue
				}
				argv := strings.Split(line, "\x1f")
				if !foundCommand(r, argv) {
					t.Errorf("%s ran %q for %q, which the classifier didn't find\n  commands: %v", shell, argv, src, commandArgvs(r))
				}
			}
		}
	}
	if ran == 0 {
		t.Skip("neither bash nor zsh is installed")
	}
}

// foundCommand reports whether the classifier found a command that could be
// argv: same length, each word equal or matched by a kept glob, the program
// compared by its base name. A word the classifier couldn't read (an
// operation it left unresolved) is covered too: a command with a non-literal
// word, or an unresolved operation, stands for whatever the shell ran.
func foundCommand(r Result, argv []string) bool {
	for _, op := range r.Operations {
		if !op.Resolved() {
			return true
		}
	}
	for _, c := range r.Commands {
		if len(c.Argv) != len(argv) {
			continue
		}
		ok := true
		for i, w := range argv {
			if i == 0 {
				w = filepath.Base(w)
				if filepath.Base(c.Argv[0]) == w || c.WordCouldBe(0, w) {
					continue
				}
				ok = false
				break
			}
			if !c.WordCouldBe(i, w) && c.Argv[i] != NonLiteral {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func commandArgvs(r Result) [][]string {
	var out [][]string
	for _, c := range r.Commands {
		out = append(out, c.Argv)
	}
	return out
}
