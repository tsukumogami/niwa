package checkrun

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// checkout makes a directory that declares the given pairs.
func checkout(t *testing.T, list string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "compat"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{ListFile: list, "go.mod": "module example.com/m\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// outcome records how DidNotRun ended a test.
type outcome struct{ skipped, failed string }

func (o *outcome) Helper()           {}
func (o *outcome) Skip(args ...any)  { o.skipped = fmt.Sprint(args...) }
func (o *outcome) Fatal(args ...any) { o.failed = fmt.Sprint(args...) }

func TestEachConditionFailsInCIUnlessDeclared(t *testing.T) {
	for _, c := range Conditions() {
		t.Run(string(c), func(t *testing.T) {
			const check = "compat-last-release"
			line := check + ": did not run: " + string(c)
			for _, k := range []struct {
				name, list, ci string
				fails          bool
			}{
				{"declared in CI", check + " " + string(c) + "\n", "true", false},
				{"undeclared in CI", "formats-frozen " + string(c) + "\n", "true", true},
				{"undeclared outside CI", "", "", false},
			} {
				root := checkout(t, k.list)
				t.Chdir(root)
				t.Setenv("CI", k.ci)

				var out strings.Builder
				err := Report(&out, root, check, c)
				if out.String() != line+"\n" || (err != nil) != k.fails {
					t.Errorf("%s: Report printed %q and returned %v", k.name, out.String(), err)
				}
				var o outcome
				DidNotRun(&o, check, c)
				if k.fails {
					if o.skipped != "" || !strings.HasPrefix(o.failed, line) {
						t.Errorf("%s: DidNotRun skipped with %q and failed with %q", k.name, o.skipped, o.failed)
					}
				} else if o.skipped != line || o.failed != "" {
					t.Errorf("%s: DidNotRun skipped with %q and failed with %q", k.name, o.skipped, o.failed)
				}
			}
		})
	}
}

func TestAListThatDoesNotReadFailsInCI(t *testing.T) {
	t.Setenv("CI", "true")
	for name, root := range map[string]string{
		"a line that names no check":     checkout(t, "compat no-pty\n"),
		"a line that names no condition": checkout(t, "formats-frozen later\n"),
		"no list":                        t.TempDir(),
	} {
		var out strings.Builder
		if err := Report(&out, root, "formats-frozen", NoPTY); err == nil {
			t.Errorf("%s: Report returned nil", name)
		}
	}
}

// A declared pair the check finds is no longer so fails, in CI and outside it.
func TestADeclaredCaseThatNoLongerHappensFails(t *testing.T) {
	const check, c = "standing-terminal", NoPTY
	declared := checkout(t, "formats-frozen no-pty\nstanding-terminal no-pty\n")
	others := checkout(t, "formats-frozen no-pty\nstanding-terminal tool-missing\n")
	for _, ci := range []string{"true", ""} {
		t.Setenv("CI", ci)
		if err := Outdated(declared, check, c); err == nil || !strings.Contains(err.Error(), ListFile+` still declares "standing-terminal no-pty"`) {
			t.Errorf("with CI=%q and the pair declared, Outdated returned %v", ci, err)
		}
		if err := Outdated(others, check, c); err != nil {
			t.Errorf("with CI=%q and only other pairs declared, Outdated returned %v", ci, err)
		}
	}
	if err := Outdated(t.TempDir(), check, c); err == nil {
		t.Error("with no list to read, Outdated returned nil")
	}
}

// The committed list holds pairs of a known check and a known condition, or
// nothing.
func TestTheCommittedListReads(t *testing.T) {
	if _, err := ReadList("../.."); err != nil {
		t.Error(err)
	}
}
