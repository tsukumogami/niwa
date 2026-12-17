package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Policy.ProvisionedNames is read only where an instance has no managed-files
// record, which is what an unlisted directory is. A regular file with a name
// provisioning writes, or a real directory where it writes one, counts as
// generated; a link with the name, or a directory where it writes a file, is
// judged like any outside file.
func TestProvisionedNamesOutsideCheck(t *testing.T) {
	ctx := context.Background()
	names := []string{"CLAUDE.md", "workspace-context.md", ".claude/", "tools/CLAUDE.md"}

	evidence := func(t *testing.T, f fixture, names []string) string {
		t.Helper()
		p := f.policy(t)
		p.ProvisionedNames = names
		return outsideEvidence(EvaluateHand(ctx, f.unit(), p))
	}

	t.Run("without the names a provisioning file is outside", func(t *testing.T) {
		f := checkedOut(t)
		writeFile(t, filepath.Join(f.instance, "CLAUDE.md"), "# context\n")
		if ev := evidence(t, f, nil); !strings.Contains(ev, "CLAUDE.md") {
			t.Fatalf("outside evidence %q; want CLAUDE.md named", ev)
		}
	})

	t.Run("a regular file with a provisioning name is generated", func(t *testing.T) {
		f := checkedOut(t)
		writeFile(t, filepath.Join(f.instance, "CLAUDE.md"), "# context\n")
		writeFile(t, filepath.Join(f.instance, "workspace-context.md"), "ctx\n")
		writeFile(t, filepath.Join(f.instance, "tools", "CLAUDE.md"), "group\n")
		if ev := evidence(t, f, names); ev != "" {
			t.Fatalf("outside check kept provisioning output: %s", ev)
		}
	})

	t.Run("a real directory where provisioning writes one is generated and unread", func(t *testing.T) {
		f := checkedOut(t)
		writeFile(t, filepath.Join(f.instance, ".claude", "settings.json"), "{}\n")
		if ev := evidence(t, f, names); ev != "" {
			t.Fatalf("outside check kept .claude: %s", ev)
		}
	})

	t.Run("a file that is not a provisioning name is still outside", func(t *testing.T) {
		f := checkedOut(t)
		writeFile(t, filepath.Join(f.instance, "CLAUDE.md"), "# context\n")
		writeFile(t, filepath.Join(f.instance, "notes.txt"), "mine\n")
		ev := evidence(t, f, names)
		if !strings.Contains(ev, "notes.txt") || strings.Contains(ev, "CLAUDE.md") {
			t.Fatalf("outside evidence %q; want notes.txt only", ev)
		}
	})

	t.Run("a link with a provisioning name is outside", func(t *testing.T) {
		f := checkedOut(t)
		target := filepath.Join(t.TempDir(), "elsewhere.md")
		writeFile(t, target, "mine\n")
		if err := os.Symlink(target, filepath.Join(f.instance, "CLAUDE.md")); err != nil {
			t.Fatal(err)
		}
		other := t.TempDir()
		if err := os.Symlink(other, filepath.Join(f.instance, ".claude")); err != nil {
			t.Fatal(err)
		}
		ev := evidence(t, f, names)
		if !strings.Contains(ev, "CLAUDE.md") || !strings.Contains(ev, ".claude") {
			t.Fatalf("outside evidence %q; want both links named", ev)
		}
	})

	t.Run("a directory where provisioning writes a file is outside, empty or not", func(t *testing.T) {
		for _, fill := range []bool{false, true} {
			f := checkedOut(t)
			mkdirAll(t, filepath.Join(f.instance, "CLAUDE.md"))
			if fill {
				writeFile(t, filepath.Join(f.instance, "CLAUDE.md", "mine.txt"), "mine\n")
			}
			if ev := evidence(t, f, names); !strings.Contains(ev, "CLAUDE.md") {
				t.Fatalf("filled=%v: outside evidence %q; want the directory named", fill, ev)
			}
		}
	})

	t.Run("an instance with a managed-files record ignores the names", func(t *testing.T) {
		f := classFixture(t)
		writeFile(t, filepath.Join(f.instance, "workspace-context.md"), "not in the record\n")
		ev := evidence(t, f, names)
		if !strings.Contains(ev, "workspace-context.md") {
			t.Fatalf("outside evidence %q; want a file the record doesn't list named despite its name", ev)
		}
	})
}
