package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// The unpushed-work scan checks a repository's configuration and then starts
// git status or git merge-tree in another process. A key added between the two
// can start a program, so the scan reads the configuration once more after the
// call (tsukumogami/niwa#1714).

// plantBeforeScanCall puts a git on PATH that, on the first call whose
// arguments contain call, sets key to value in clone's configuration right
// before it runs the call: after the scan's check, which is another process,
// and before the call reads the configuration. It returns a file that exists
// once the call was met. With an empty key it adds nothing.
func plantBeforeScanCall(t *testing.T, clone, call, key, value string) (met string) {
	t.Helper()
	real := realGit(t)
	dir := canonicalTempDir(t)
	met = filepath.Join(canonicalTempDir(t), "met")
	plant := ":"
	if key != "" {
		plant = fmt.Sprintf("'%s' -C '%s' config %s '%s'", real, clone, key, value)
	}
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
*'%s'*)
	if [ ! -e '%s' ]; then
		: > '%s'
		%s
	fi
	;;
esac
exec '%s' "$@"
`, call, met, met, plant, real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return met
}

func TestVerdictPass_AProgramAddedAfterTheScansCheckKeepsAndSaysItMayHaveRun(t *testing.T) {
	for _, tc := range []struct {
		name, call, key, stdin string
		setup                  func(t *testing.T, clone string)
	}{
		{
			name: "status", call: "status --porcelain=v1", key: "filter.x.clean", stdin: "cat",
			setup: func(t *testing.T, clone string) {
				writeTestFile(t, filepath.Join(clone, ".git", "info", "attributes"), "* filter=x\n")
				// A new time on an unchanged file makes status read it through
				// the filter.
				later := time.Now().Add(time.Hour)
				if err := os.Chtimes(filepath.Join(clone, "README"), later, later); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			// The branch's one change is in main beside another, so merging
			// them needs the driver, and without one the branch has landed.
			name: "merge-tree", call: "merge-tree --", key: "merge.x.driver", stdin: ":",
			setup: func(t *testing.T, clone string) {
				body := func(first, last string) string {
					return first + strings.Repeat("same\n", 20) + last
				}
				file := filepath.Join(clone, "a.txt")
				writeTestFile(t, filepath.Join(clone, ".git", "info", "attributes"), "*.txt merge=x\n")
				writeTestFile(t, file, body("one\n", "two\n"))
				passGit(t, clone, "add", "a.txt")
				passGit(t, clone, "commit", "-q", "-m", "base")
				passGit(t, clone, "checkout", "-q", "-b", "feature")
				writeTestFile(t, file, body("ONE\n", "two\n"))
				passGit(t, clone, "commit", "-q", "-am", "feature")
				passGit(t, clone, "checkout", "-q", "main")
				writeTestFile(t, file, body("ONE\n", "TWO\n"))
				passGit(t, clone, "commit", "-q", "-am", "squashed")
				passGit(t, clone, "push", "-q", "origin", "main")
			},
		},
	} {
		for _, planted := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, planted %t", tc.name, planted), func(t *testing.T) {
				f := newPassFixture(t)
				// The rule finds nothing, so only the scan can keep.
				prev := evaluateFunc
				evaluateFunc = func(context.Context, removal.Unit, removal.Policy) removal.Verdict {
					return removal.Verdict{Kind: removal.Reap}
				}
				t.Cleanup(func() { evaluateFunc = prev })
				clone := f.clone
				remote := filepath.Join(filepath.Dir(f.root), "remote", "app.git")
				passGit(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")
				passGit(t, clone, "checkout", "-q", "-B", "main", "--track", "origin/main")
				tc.setup(t, clone)
				marker := filepath.Join(canonicalTempDir(t), "ran")
				program := filepath.Join(canonicalTempDir(t), "program.sh")
				if err := os.WriteFile(program, []byte("#!/bin/sh\n: > '"+marker+"'\n"+tc.stdin+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				key := ""
				if planted {
					key = tc.key
				}
				met := plantBeforeScanCall(t, clone, tc.call, key, program)

				v := verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass").Verdict

				if _, err := os.Stat(met); err != nil {
					t.Fatalf("the scan never made the call %q", tc.call)
				}
				_, ran := os.Stat(marker)
				if !planted {
					if v.Kind != removal.Reap || len(v.Checks) != 0 {
						t.Errorf("with nothing added: %v, %v; want it judged removable", v.Kind, v.Checks)
					}
					return
				}
				if ran != nil {
					t.Fatal("the added program didn't run, so this shows nothing")
				}
				if v.Kind != removal.Keep {
					t.Errorf("the instance was judged %v after the scan ran a program; want it kept", v.Kind)
				}
				said := false
				for _, c := range checksNamed(v, removal.CheckScan) {
					said = said || strings.Contains(c.Evidence, tc.key) && strings.Contains(c.Evidence, "a program may have run during git "+tc.name)
				}
				if !said {
					t.Errorf("no scan item names %s and says that a program may have run: %+v", tc.key, v.Checks)
				}
			})
		}
	}
}
