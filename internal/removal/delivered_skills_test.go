package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
)

// Only what niwa delivers under .codex/skills is generated: the niwa entry,
// as a link to its own tree or a copy carrying the sentinel. Anything else
// there is walked and judged like any outside path.
func TestCodexSkillsOutsideCheck(t *testing.T) {
	ctx := context.Background()
	evidence := func(t *testing.T, f fixture) string {
		t.Helper()
		return outsideEvidence(EvaluateHand(ctx, f.unit(), f.policy(t)))
	}
	_, owner, _, ok := niwaDelivery(t.TempDir())
	if !ok {
		t.Fatal("no delivery plan for Codex")
	}
	marker := filepath.Join("x", agentplan.TreeMarkerFileName())

	t.Run("a hand-made skill is unique and named", func(t *testing.T) {
		f := checkedOut(t)
		writeFile(t, filepath.Join(f.instance, ".codex", "skills", "mine", "SKILL.md"), "mine\n")
		if ev := evidence(t, f); !strings.Contains(ev, ".codex/skills/mine/SKILL.md") {
			t.Fatalf("outside evidence %q; want the hand-made skill named", ev)
		}
	})

	t.Run("a hand-made skill beside niwa's copy is still named, the copy is not", func(t *testing.T) {
		f := checkedOut(t)
		niwaDir := filepath.Join(f.instance, ".codex", "skills", "niwa")
		writeFile(t, filepath.Join(niwaDir, filepath.Base(marker)), owner+"\n")
		writeFile(t, filepath.Join(niwaDir, "SKILL.md"), "niwa\n")
		writeFile(t, filepath.Join(f.instance, ".codex", "skills", "mine", "SKILL.md"), "mine\n")
		ev := evidence(t, f)
		if !strings.Contains(ev, ".codex/skills/mine/SKILL.md") || strings.Contains(ev, ".codex/skills/niwa") {
			t.Fatalf("outside evidence %q; want only the hand-made skill", ev)
		}
	})

	t.Run("niwa's link to its own tree is generated", func(t *testing.T) {
		f := checkedOut(t)
		own := filepath.Join(f.instance, ".niwa", "plugin", "niwa")
		mkdirAll(t, own)
		mkdirAll(t, filepath.Join(f.instance, ".codex", "skills"))
		if err := os.Symlink(own, filepath.Join(f.instance, ".codex", "skills", "niwa")); err != nil {
			t.Fatal(err)
		}
		if ev := evidence(t, f); strings.Contains(ev, ".codex") {
			t.Fatalf("outside evidence %q; want the delivery generated", ev)
		}
	})

	t.Run("a link elsewhere is unique", func(t *testing.T) {
		f := checkedOut(t)
		mkdirAll(t, filepath.Join(f.instance, ".codex", "skills"))
		if err := os.Symlink(t.TempDir(), filepath.Join(f.instance, ".codex", "skills", "niwa")); err != nil {
			t.Fatal(err)
		}
		if ev := evidence(t, f); !strings.Contains(ev, ".codex/skills/niwa") {
			t.Fatalf("outside evidence %q; want the link named", ev)
		}
	})

	t.Run("a niwa directory without the sentinel is unique", func(t *testing.T) {
		f := checkedOut(t)
		writeFile(t, filepath.Join(f.instance, ".codex", "skills", "niwa", "SKILL.md"), "mine\n")
		if ev := evidence(t, f); !strings.Contains(ev, ".codex/skills/niwa/SKILL.md") {
			t.Fatalf("outside evidence %q; want the file named", ev)
		}
	})
}

// With no managed-files record the provisioned .claude directory is walked,
// not skipped: only the files niwa is known to write there are generated.
func TestProvisionedClaudeDirIsWalked(t *testing.T) {
	ctx := context.Background()
	f := checkedOut(t)
	writeFile(t, filepath.Join(f.instance, ".claude", "settings.json"), "{}\n")
	writeFile(t, filepath.Join(f.instance, ".claude", "rules", "workspace-imports.md"), "@x\n")
	writeFile(t, filepath.Join(f.instance, ".claude", "skills", "mine", "SKILL.md"), "mine\n")
	p := f.policy(t)
	p.ProvisionedNames = []string{".claude/"}
	ev := outsideEvidence(EvaluateHand(ctx, f.unit(), p))
	if !strings.Contains(ev, ".claude/skills/mine/SKILL.md") || strings.Contains(ev, "settings.json") || strings.Contains(ev, "workspace-imports.md") {
		t.Fatalf("outside evidence %q; want only the hand-made skill", ev)
	}
}
