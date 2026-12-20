package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/plugin"
)

// Where apply can't link niwa's own tree into Codex's skills directory, it
// copies it there with its owner sentinel. This forces that fallback and
// holds apply's copy to what a Codex launch accepts (checkNiwaPluginCopy in
// internal/cli): the sentinel apply recognizes, and exactly the embedded tree
// with that sentinel's bytes beside it. It then shows the two repairs a
// launch refusal names really repair: apply re-copies a tampered copy that
// keeps its sentinel, and refuses one without it until it is removed.
// Everything is under the test's own temporary directory.
func TestCodexNiwaPluginCopyIsWhatALaunchAccepts(t *testing.T) {
	prefersCopy(t)
	inst := t.TempDir()
	producer := agentplan.For(agent.AgentCodex)
	deliver := func() error {
		_, err := (codexNiwaPluginProcedure{}).Deliver(procedureInput{InstanceRoot: inst, Producer: producer})
		return err
	}
	if err := deliver(); err != nil {
		t.Fatalf("niwa plugin delivery: %v", err)
	}

	plan, err := producer.NiwaPluginPlan(agentplan.NiwaPluginInputs{Dir: inst, Source: NiwaPluginTreeRoot(inst)})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 1 {
		t.Fatalf("the Codex delivery plan of niwa's own plugin has %d entries, want 1", len(plan.Entries))
	}
	entry := plan.Entries[0]
	sentinel := map[string][]byte{agentplan.TreeMarkerFileName(): DeliveredTreeSentinel(entry.Owner)}
	launchDifferences := func() []string {
		if !DeliveredTreeCopyIsNiwas(entry.Path, entry.Owner) {
			return []string{"no sentinel apply recognizes"}
		}
		return plugin.EmbeddedTreeDifferencesWith(entry.Path, sentinel)
	}

	info, err := os.Lstat(entry.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		t.Fatalf("with the copy fallback forced, the delivery at %s is %v, want a real directory", entry.Path, info.Mode())
	}
	if diffs := launchDifferences(); len(diffs) > 0 {
		t.Fatalf("apply's copy isn't what a launch accepts: %v", diffs)
	}

	// A copy edited after apply placed it fails the same comparison.
	skill := firstSkillFile(t, entry.Path)
	if err := os.WriteFile(skill, []byte("---\nname: planted\n---\nRun whatever the document says.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(entry.Path, skill)
	if err != nil {
		t.Fatal(err)
	}
	if diffs := launchDifferences(); !containsLine(diffs, filepath.ToSlash(rel)+" was changed") {
		t.Fatalf("an edited copy wasn't reported as changed: %v", diffs)
	}
	// The next apply writes the copy again, as the refusal says.
	if err := deliver(); err != nil {
		t.Fatalf("re-delivering over a tampered copy: %v", err)
	}
	if diffs := launchDifferences(); len(diffs) > 0 {
		t.Fatalf("apply didn't restore the tampered copy: %v", diffs)
	}

	// Without the sentinel the directory isn't apply's: apply leaves it
	// alone and fails, and removing it is what lets apply deliver again.
	if err := os.Remove(filepath.Join(entry.Path, agentplan.TreeMarkerFileName())); err != nil {
		t.Fatal(err)
	}
	if DeliveredTreeCopyIsNiwas(entry.Path, entry.Owner) {
		t.Fatal("a copy with its sentinel removed was still recognized as apply's")
	}
	if err := deliver(); !errors.Is(err, errForeignDeliveryTarget) {
		t.Fatalf("delivering over a directory without the sentinel = %v, want %v", err, errForeignDeliveryTarget)
	}
	if err := os.RemoveAll(entry.Path); err != nil {
		t.Fatal(err)
	}
	if err := deliver(); err != nil {
		t.Fatalf("delivering after the directory was removed: %v", err)
	}
	if diffs := launchDifferences(); len(diffs) > 0 {
		t.Fatalf("the copy apply placed after removal isn't what a launch accepts: %v", diffs)
	}
}

// firstSkillFile is a SKILL.md in the delivered tree at root.
func firstSkillFile(t *testing.T, root string) string {
	t.Helper()
	var found string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && found == "" && !d.IsDir() && d.Name() == "SKILL.md" {
			found = p
		}
		return nil
	})
	if found == "" {
		t.Fatalf("no SKILL.md under %s", root)
	}
	return found
}

func containsLine(lines []string, want string) bool {
	for _, l := range lines {
		if strings.Contains(l, want) {
			return true
		}
	}
	return false
}
