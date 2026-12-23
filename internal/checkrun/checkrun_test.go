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

// The committed list holds pairs of a known check and a known condition.
func TestTheCommittedListReads(t *testing.T) {
	pairs, err := ReadList("../..")
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) == 0 {
		t.Error("the committed list is empty")
	}
}
