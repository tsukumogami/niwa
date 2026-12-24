package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// A forced removal lists every item the refusal would have named: a waived
// entry for each check, then one for each finding of the scan, with the
// check names the refusal's held losses use.
func TestHandRefusalWaivedListsEveryItemTheRefusalNames(t *testing.T) {
	got := handRefusalFixture().waived()
	want := []release.Waived{
		{Check: "repository", Evidence: "app: local tags no proof remote lists at the same object: tag v1", Paths: []string{"app"}},
		{Check: "outside", Evidence: "files outside every repository: results.csv", Paths: []string{"results.csv"}},
		{Check: "repository", Evidence: "app: 1 stash entry", Paths: []string{"app"}},
	}
	if len(got) != len(want) {
		t.Fatalf("waived = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Check != want[i].Check || got[i].Evidence != want[i].Evidence || strings.Join(got[i].Paths, ",") != strings.Join(want[i].Paths, ",") {
			t.Errorf("waived[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A waived line is "waived " and the kept line reap prints, with the
// evidence scrubbed.
func TestPrintWaivedPrintsOneScrubbedLinePerItem(t *testing.T) {
	var b bytes.Buffer
	printWaived(&b, []release.Waived{
		{Check: "outside", Evidence: "files outside every repository: notes.txt"},
		{Check: "hold", Evidence: "held:\x1b[2J.niwa/dispatch-retain"},
	})
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("printed %q, want two lines", b.String())
	}
	if lines[0] != "waived outside check: files outside every repository: notes.txt" {
		t.Errorf("first line = %q", lines[0])
	}
	if strings.Contains(b.String(), "\x1b") {
		t.Errorf("a control sequence reached the output: %q", b.String())
	}
	if !strings.HasPrefix(lines[1], "waived hold check: ") {
		t.Errorf("second line = %q", lines[1])
	}
}

// waivedFixture is a destroy instance, alpha, with a clone whose HEAD is
// pushed, a tag only the clone holds and a notes.txt at the instance's top
// level: the repository and outside checks keep it. enginebase.HomeDir is a
// temporary directory, where the removal records go.
func waivedFixture(t *testing.T) (root, home, clone string) {
	t.Helper()
	home = canonicalTempDir(t)
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })

	root, clone = destroyScanInstance(t, nil)
	passGit(t, clone, "tag", "v1")
	writeTestFile(t, filepath.Join(root, "alpha", "notes.txt"), "mine\n")
	return root, home, clone
}

// assertWaivedRecord checks rec's waived list holds a repository entry naming
// the tag and an outside entry naming notes.txt, each with evidence and paths,
// and that stderr printed a line for each.
func assertWaivedRecord(t *testing.T, waived []release.Waived, stderr string) {
	t.Helper()
	var repo, outside *release.Waived
	for i := range waived {
		switch waived[i].Check {
		case "repository":
			repo = &waived[i]
		case "outside":
			outside = &waived[i]
		}
	}
	if repo == nil || !strings.Contains(repo.Evidence, "v1") || len(repo.Paths) == 0 {
		t.Errorf("waived = %+v, want a repository entry naming the tag with its paths", waived)
	}
	if outside == nil || !strings.Contains(outside.Evidence, "notes.txt") || len(outside.Paths) == 0 {
		t.Errorf("waived = %+v, want an outside entry naming notes.txt with its paths", waived)
	}
	for _, w := range waived {
		line := "waived " + w.Check + " check: " + w.Evidence
		if !strings.Contains(stderr, line+"\n") {
			t.Errorf("stderr lacks the line %q:\n%s", line, stderr)
		}
	}
	if n := strings.Count(stderr, "waived "); n != len(waived) {
		t.Errorf("stderr has %d waived lines, the record lists %d:\n%s", n, len(waived), stderr)
	}
}

// niwa destroy --force on an instance holding a local-only tag and notes.txt
// removes it, prints one waived line for each, and writes the same items into
// a removal record.
func TestRunDestroy_ForceListsAndRecordsWhatItWaives(t *testing.T) {
	root, home, _ := waivedFixture(t)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, true, false, "")

	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy --force: %v\n%s", err, stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Errorf("the instance is still there: %v", err)
	}
	recs, err := release.Removals(home, root, time.Now(), "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("removal records %+v, %v; want one", recs, err)
	}
	assertWaivedRecord(t, recs[0].Waived, stderr.String())
}

// The same destroy unforced refuses and writes no record and no waived line.
func TestRunDestroy_UnforcedWaivesNothing(t *testing.T) {
	root, home, _ := waivedFixture(t)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")

	err := runDestroy(destroyCmd, []string{"alpha"})
	var he *handRefusalError
	if !errors.As(err, &he) {
		t.Fatalf("destroy = %v, want the hand refusal", err)
	}
	assertInstancesExist(t, root, "alpha")
	if strings.Contains(stderr.String(), "waived ") {
		t.Errorf("a refused destroy printed a waived line:\n%s", stderr.String())
	}
	if recs, err := release.Removals(home, root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none", recs, err)
	}
}

// A record write that fails keeps the instance, and a forced destroy prints
// no waived line for what it didn't let go.
func TestRunDestroy_ForceKeepsTheInstanceWhenTheRecordCantBeWritten(t *testing.T) {
	root, home, _ := waivedFixture(t)
	prev := removalpass.WriteRemovalRecordFunc
	removalpass.WriteRemovalRecordFunc = func(string, release.Removal) (string, error) { return "", os.ErrPermission }
	t.Cleanup(func() { removalpass.WriteRemovalRecordFunc = prev })
	stderr := quietDestroyCmd()
	setDestroyFlags(t, true, false, "")

	err := runDestroy(destroyCmd, []string{"alpha"})
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != removalpass.RemovalRecordUnwritten {
		t.Fatalf("destroy --force = %v, want %s", err, removalpass.RemovalRecordUnwritten)
	}
	assertInstancesExist(t, root, "alpha")
	if strings.Contains(stderr.String(), "waived ") {
		t.Errorf("a destroy that kept the instance printed a waived line:\n%s", stderr.String())
	}
	if recs, err := release.Removals(home, root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none", recs, err)
	}
}

// Another niwa command's hold on the instance refuses a forced destroy, and
// no record is written.
func TestRunDestroy_ForceStillRefusesAHeldLockAndWritesNoRecord(t *testing.T) {
	root, home, _ := waivedFixture(t)
	unlock, err := instancelock.Take(filepath.Join(root, "alpha"), "other command")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	quietDestroyCmd()
	setDestroyFlags(t, true, false, "")

	if err := runDestroy(destroyCmd, []string{"alpha"}); err == nil {
		t.Fatal("destroy --force went ahead while another command held the lock")
	}
	assertInstancesExist(t, root, "alpha")
	if recs, err := release.Removals(home, root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none", recs, err)
	}
}

// failingRemover reads the removal records when the first deletion is asked
// for, then fails it.
type failingRemover struct {
	read func()
}

func (r failingRemover) RemoveWorktree(instance, workTree, adminDir string) error {
	r.read()
	return errors.New("the removal failed")
}

// The forced destroy's record, waived list included, is on disk when the
// first deletion starts, and the failed deletion doesn't take it back.
func TestRunDestroy_ForceWritesTheRecordBeforeTheFirstDeletion(t *testing.T) {
	root, home, clone := waivedFixture(t)
	wt := filepath.Join(root, "alpha", "wt")
	passGit(t, clone, "worktree", "add", "-q", wt, "-b", "wt-branch", "main")
	passGit(t, clone, "push", "-q", "-u", "origin", "wt-branch")
	stderr := quietDestroyCmd()
	setDestroyFlags(t, true, false, "")

	var seen []release.Removal
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = failingRemover{read: func() {
		recs, err := release.Removals(home, root, time.Now(), "")
		if err != nil {
			t.Errorf("reading the records: %v", err)
		}
		seen = append(seen, recs...)
	}}
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })

	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy --force: %v\n%s", err, stderr.String())
	}
	if len(seen) != 1 {
		t.Fatalf("the first deletion saw %d records, want the one already written", len(seen))
	}
	assertWaivedRecord(t, seen[0].Waived, stderr.String())
}

// destroy and cleanup of an instance whose tracked file is edited under an
// assume-unchanged flag refuse and name it with the repository check.
func TestHandRemovalRefusesAnAssumeUnchangedEdit(t *testing.T) {
	t.Run("destroy", func(t *testing.T) {
		root, clone := destroyScanInstance(t, nil)
		passGit(t, clone, "update-index", "--assume-unchanged", "README")
		writeTestFile(t, filepath.Join(clone, "README"), "edited behind git's back\n")
		quietDestroyCmd()

		err := runDestroy(destroyCmd, []string{"alpha"})
		var he *handRefusalError
		if !errors.As(err, &he) {
			t.Fatalf("destroy = %v, want the hand refusal", err)
		}
		if !strings.Contains(err.Error(), "repository check: ") || !strings.Contains(err.Error(), "README") {
			t.Errorf("refusal does not name README with the repository check:\n%s", err)
		}
		assertInstancesExist(t, root, "alpha")
	})
	t.Run("cleanup", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		clone := cleanupCloneInto(t, f.inst)
		passGit(t, clone, "update-index", "--assume-unchanged", "README")
		writeTestFile(t, filepath.Join(clone, "README"), "edited behind git's back\n")

		_, _, err := f.run(t, tgtAlpha.sessionID)
		var he *handRefusalError
		if !errors.As(err, &he) {
			t.Fatalf("cleanup = %v, want the hand refusal", err)
		}
		if !strings.Contains(err.Error(), "repository check: ") || !strings.Contains(err.Error(), "README") {
			t.Errorf("refusal does not name README with the repository check:\n%s", err)
		}
		assertCleanupKeptAll(t, f, tgtAlpha)
	})
}

// cleanup --discard-unpushed on an instance holding a local-only tag and
// notes.txt removes it, prints one waived line for each, and its record lists
// both; the record is on disk when the first deletion starts.
func TestCleanupDiscardListsAndRecordsWhatItWaives(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := cleanupCloneInto(t, f.inst)
	passGit(t, clone, "tag", "v1")
	writeTestFile(t, filepath.Join(f.inst, "notes.txt"), "mine\n")
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")

	home := enginebase.HomeDir()
	var seen []release.Removal
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = failingRemover{read: func() {
		recs, err := release.Removals(home, f.root, time.Now(), "")
		if err != nil {
			t.Errorf("reading the records: %v", err)
		}
		seen = append(seen, recs...)
	}}
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })

	// Its first deletion fails, so cleanup stops there with the record kept.
	_, errOut, err := f.run(t, "--json", "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
	if err == nil {
		t.Fatalf("cleanup went on past a failed deletion of %s", wt)
	}
	if len(seen) != 1 {
		t.Fatalf("the first deletion saw %d records, want the one already written", len(seen))
	}
	assertWaivedRecord(t, seen[0].Waived, errOut)

	// The unforced run refuses on the same sandbox and names both items.
	removalpass.WorktreeRemover = prev
	_, _, err = f.run(t, tgtAlpha.sessionID)
	var he *handRefusalError
	if !errors.As(err, &he) {
		t.Fatalf("cleanup = %v, want the hand refusal", err)
	}
	for _, want := range []string{"repository check: ", "outside check: "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q:\n%s", want, err)
		}
	}
}

// A refusal with no item to waive writes no record: a clean instance under
// --discard-unpushed is removed with nothing waived.
func TestCleanupDiscardWaivesNothingWhenNothingKeepsTheInstance(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	home := enginebase.HomeDir()

	_, errOut, err := f.run(t, "--json", "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if strings.Contains(errOut, "waived ") {
		t.Errorf("a waived line for nothing:\n%s", errOut)
	}
	if recs, err := release.Removals(home, f.root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none", recs, err)
	}
}
