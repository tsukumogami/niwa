package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// The unpushed-work scan checks a repository's configuration and then starts
// git status or git merge-tree in another process. A key added between the two
// can start a program, so the scan reads the configuration once more after the
// call (tsukumogami/niwa#1714).

// aroundScanCall puts a git on PATH that, on the first call whose arguments
// contain call, runs the shell line before, then the call, then the shell line
// after. The scan's own checks are other processes, so before runs after the
// check ahead of the call and after runs ahead of the read that follows it. It
// returns a file that exists once the call was met.
func aroundScanCall(t *testing.T, call, before, after string) (met string) {
	t.Helper()
	dir := canonicalTempDir(t)
	met = filepath.Join(canonicalTempDir(t), "met")
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
*'%s'*)
	if [ ! -e '%s' ]; then
		: > '%s'
		%s
		'%s' "$@"
		status=$?
		%s
		exit $status
	fi
	;;
esac
exec '%s' "$@"
`, call, met, met, before, realGit(t), after, realGit(t))
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return met
}

func TestVerdictPass_AProgramAddedAfterTheScansCheckAndStillConfiguredKeepsAndSaysItMayHaveRun(t *testing.T) {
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
				prev := removalpass.EvaluateFunc
				removalpass.EvaluateFunc = func(context.Context, removal.Unit, removal.Policy) removal.Verdict {
					return removal.Verdict{Kind: removal.Reap}
				}
				t.Cleanup(func() { removalpass.EvaluateFunc = prev })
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
				before := ":"
				if planted {
					before = fmt.Sprintf("'%s' -C '%s' config %s '%s'", realGit(t), clone, tc.key, program)
				}
				met := aroundScanCall(t, tc.call, before, ":")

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

// A configuration that can't be read after the call can't rule a program out,
// so it counts as a change that can.
func TestVerdictPass_AScanWhoseSecondReadFailsKeepsAndSaysAProgramMayHaveRun(t *testing.T) {
	for _, broken := range []bool{true, false} {
		t.Run(fmt.Sprintf("broken %t", broken), func(t *testing.T) {
			f := newPassFixture(t)
			prev := removalpass.EvaluateFunc
			removalpass.EvaluateFunc = func(context.Context, removal.Unit, removal.Policy) removal.Verdict {
				return removal.Verdict{Kind: removal.Reap}
			}
			t.Cleanup(func() { removalpass.EvaluateFunc = prev })
			after := ":"
			if broken {
				after = fmt.Sprintf("echo '[broken' >> '%s'", filepath.Join(f.clone, ".git", "config"))
			}
			met := aroundScanCall(t, "status --porcelain=v1", ":", after)

			v := verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass").Verdict

			if _, err := os.Stat(met); err != nil {
				t.Fatal("the scan never ran its status")
			}
			if !broken {
				if v.Kind != removal.Reap || len(v.Checks) != 0 {
					t.Errorf("with nothing broken: %v, %v; want it judged removable", v.Kind, v.Checks)
				}
				return
			}
			said := false
			for _, c := range checksNamed(v, removal.CheckScan) {
				said = said || strings.Contains(c.Evidence, "a program may have run during git status: the repository configuration can't be read again")
			}
			if v.Kind != removal.Keep || !said {
				t.Errorf("%v, %+v; want it kept, saying that a program may have run", v.Kind, v.Checks)
			}
		})
	}
}

// niwa cleanup and niwa destroy --workspace build their own scans, so each has
// to ask for the second read itself. The rule runs after the scan there and
// names the key too, but only the scan can say that a program may have run.
const scanMayHaveRun = "a program may have run during git status: repository configuration names a program: filter.x.clean"

func TestCleanup_AProgramAddedAfterTheScansCheckRefusesAndSaysItMayHaveRun(t *testing.T) {
	for _, planted := range []bool{true, false} {
		t.Run(fmt.Sprintf("planted %t", planted), func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			clone := cleanupCloneInto(t, f.inst)
			met := aroundScanCall(t, "status --porcelain=v1", plantFilter(t, clone, planted), ":")

			_, _, err := f.run(t, tgtAlpha.sessionID)

			if _, statErr := os.Stat(met); statErr != nil {
				t.Fatal("the scan never ran its status")
			}
			if !planted {
				if err != nil {
					t.Fatalf("cleanup with nothing added: %v; want it to go ahead", err)
				}
				return
			}
			var refused *handRefusalError
			if !errors.As(err, &refused) {
				t.Fatalf("cleanup = %v (%T); want the instance kept", err, err)
			}
			if text := refused.refusal.Text(true); !strings.Contains(text, scanMayHaveRun) {
				t.Errorf("the refusal doesn't say that a program may have run:\n%s", text)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

func TestDestroyWorkspace_AProgramAddedAfterTheScansCheckRefusesAndSaysItMayHaveRun(t *testing.T) {
	for _, planted := range []bool{true, false} {
		t.Run(fmt.Sprintf("planted %t", planted), func(t *testing.T) {
			root, clone := destroyScanInstance(t, nil)
			met := aroundScanCall(t, "status --porcelain=v1", plantFilter(t, clone, planted), ":")

			err, stderr := runWorkspaceDestroy(t, root)

			if _, statErr := os.Stat(met); statErr != nil {
				t.Fatal("the scan never ran its status")
			}
			if !planted {
				if err != nil {
					t.Fatalf("destroy --workspace with nothing added: %v; want it to go ahead", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error()+stderr, scanMayHaveRun) {
				t.Fatalf("destroy --workspace = %v\nstderr:\n%s; want a refusal saying that a program may have run", err, stderr)
			}
			assertInstancesExist(t, root, "alpha")
		})
	}
}

// plantFilter is the shell line that adds filter.x.clean to the clone's
// configuration, or one that does nothing.
func plantFilter(t *testing.T, clone string, planted bool) string {
	t.Helper()
	if !planted {
		return ":"
	}
	return fmt.Sprintf("'%s' -C '%s' config filter.x.clean cat", realGit(t), clone)
}
