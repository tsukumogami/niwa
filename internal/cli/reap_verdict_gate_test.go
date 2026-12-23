package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// TestReapVerdictOnlyLineRemovesNothing pins what the gate's command gate
// relies on when it lets the line niwa reap --verdict-only past a niwa reap
// deny rule: run exactly as that line, with no other flag or argument, reap
// sets up no removal step and removes nothing.
//
// The fixture is one an acting reap clears: a clean unit whose session is
// gone, with a pre-removal command that writes down every step it is asked
// under and an on-reap command that leaves a marker. The verdict-only run
// must judge that unit as reap and still leave the workspace, the jobs
// directory and the marker directory byte for byte as they were: no destroy,
// no on-reap command, and the pre-removal command asked only as the destroy
// question the verdict reads, never under the reap or trim step an acting
// pass removes with. The same fixture under an acting reap then removes the
// unit and asks the reap step, so the checks above are ones a removal would
// fail.
func TestReapVerdictOnlyLineRemovesNothing(t *testing.T) {
	f := newPassFixture(t)
	home := filepath.Dir(f.jobsDir)
	t.Setenv("HOME", home)
	markers := canonicalTempDir(t)
	steps := filepath.Join(markers, "steps")
	onReap := filepath.Join(markers, "on-reap")
	f.appendConfig(t, "\n[session.on_reap]\ncommand = \"touch "+onReap+"\"\n"+
		"\n[session.before_remove]\ncommand = \"echo $NIWA_REMOVE_STEP >> "+steps+"\"\n")

	dirs := []string{f.root, home, markers}
	before := snapshotTree(t, dirs)
	text, errOut, err := runReapCommand(t, f.root, "--verdict-only")
	if err != nil {
		t.Fatalf("niwa reap --verdict-only: %v\n%s", err, errOut)
	}
	if !strings.Contains(text, "test-ws-pass: reap\n") {
		t.Fatalf("the clean unit isn't judged reap, so the fixture tests nothing:\n%s", text)
	}
	if len(*f.destroyed) != 0 {
		t.Errorf("destroyed %v; niwa reap --verdict-only removes nothing", *f.destroyed)
	}
	asked := readSteps(t, steps)
	for _, s := range asked {
		if s != removalpass.RemoveStepDestroy {
			t.Errorf("the pre-removal command was asked under step %q; niwa reap --verdict-only sets up no removal step (asked %v)", s, asked)
		}
	}
	if len(asked) == 0 {
		t.Errorf("the pre-removal command was never asked its question")
	}
	// The question's own record is the only write the test makes: put it
	// aside and compare everything else. The pass's working directory for
	// the rule's environment, ~/.niwa/w-<key>/scratch, may be left behind
	// empty; anything in it is still a change.
	if err := os.Remove(steps); err != nil {
		t.Fatal(err)
	}
	after := snapshotTree(t, dirs)
	for p, entry := range after {
		if _, ok := before[p]; !ok && strings.HasPrefix(entry, "d") && emptyPassScratch(home, p) {
			delete(after, p)
		}
	}
	if diff := diffSnapshots(before, after); len(diff) != 0 {
		t.Errorf("niwa reap --verdict-only changed the filesystem:\n  %s", strings.Join(diff, "\n  "))
	}

	// The same fixture under an acting reap removes the unit, runs the
	// on-reap command and asks the reap step.
	if _, errOut, err := runReapCommand(t, f.root); err != nil {
		t.Fatalf("niwa reap: %v\n%s", err, errOut)
	}
	if !slices.Contains(*f.destroyed, f.inst) {
		t.Errorf("the acting reap did not remove %s: destroyed %v", f.inst, *f.destroyed)
	}
	if !slices.Contains(readSteps(t, steps), removalpass.RemoveStepReap) {
		t.Errorf("the acting reap never asked the reap step: %v", readSteps(t, steps))
	}
	if _, err := os.Stat(onReap); err != nil {
		t.Errorf("the acting reap ran no on-reap command: %v", err)
	}
}

// emptyPassScratch reports whether p is ~/.niwa, ~/.niwa/w-<key> or
// ~/.niwa/w-<key>/scratch, the directories a pass makes for its rule's
// working directory, with nothing in the scratch directory.
func emptyPassScratch(home, p string) bool {
	rel, err := filepath.Rel(home, p)
	if err != nil {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if parts[0] != ".niwa" || len(parts) > 3 {
		return false
	}
	if len(parts) >= 2 && !strings.HasPrefix(parts[1], "w-") {
		return false
	}
	if len(parts) == 3 {
		if parts[2] != "scratch" {
			return false
		}
		entries, err := os.ReadDir(p)
		return err == nil && len(entries) == 0
	}
	return true
}

// readSteps returns the steps the pre-removal command wrote down, one per
// line, or none when it never ran.
func readSteps(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(b))
}

// TestReapVerdictOnlyLineTrimsNothing is the trim half of the test above:
// a kept unit with an idle build tree, which an acting reap trims, keeps
// that tree under niwa reap --verdict-only, and the pre-removal command is
// never asked under the trim step.
func TestReapVerdictOnlyLineTrimsNothing(t *testing.T) {
	f, target := newTrimFixture(t)
	markers := canonicalTempDir(t)
	steps := filepath.Join(markers, "steps")
	f.appendConfig(t, "\n[session.before_remove]\ncommand = \"echo $NIWA_REMOVE_STEP >> "+steps+"\"\n")

	text, errOut, err := runReapCommand(t, f.root, "--verdict-only")
	if err != nil {
		t.Fatalf("niwa reap --verdict-only: %v\n%s", err, errOut)
	}
	if !strings.Contains(text, "tools/app/target/") {
		t.Fatalf("the verdict doesn't name the idle build tree, so the fixture tests nothing:\n%s", text)
	}
	for _, p := range []string{"CACHEDIR.TAG", filepath.Join("debug", "deps", "app.o")} {
		if _, err := os.Lstat(filepath.Join(target, p)); err != nil {
			t.Errorf("niwa reap --verdict-only removed target/%s: %v", p, err)
		}
	}
	if len(*f.destroyed) != 0 {
		t.Errorf("destroyed %v; niwa reap --verdict-only removes nothing", *f.destroyed)
	}
	if asked := readSteps(t, steps); slices.Contains(asked, removalpass.RemoveStepTrim) {
		t.Errorf("the pre-removal command was asked under the trim step: %v", asked)
	}

	// The same fixture under an acting reap trims the tree.
	if _, errOut, err := runReapCommand(t, f.root); err != nil {
		t.Fatalf("niwa reap: %v\n%s", err, errOut)
	}
	if _, err := os.Lstat(target); err == nil {
		t.Errorf("the acting reap did not trim %s", target)
	}
	if !slices.Contains(readSteps(t, steps), removalpass.RemoveStepTrim) {
		t.Errorf("the acting reap never asked the trim step: %v", readSteps(t, steps))
	}
}
