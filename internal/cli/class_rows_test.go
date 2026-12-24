package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// These tests pin the answer each kind of keep gives: held for something
// found, could-not-check for a read, walk, lock, rename or removal step that
// failed, and no keep at all when nothing was found.

// assertNoHeldWords fails when text a could-not-check refusal prints names
// unpushed work or offers --force or a discard.
func assertNoHeldWords(t *testing.T, text string) {
	t.Helper()
	for _, bad := range []string{"unpushed", "--force", "discard"} {
		if strings.Contains(text, bad) {
			t.Errorf("could-not-check text %q mentions %q", text, bad)
		}
	}
}

func TestClassRows_ConfigReReadAnswer(t *testing.T) {
	if got := removalpass.ConfigAnswer("core.fsmonitor"); got != clidoc.AnswerHeld {
		t.Errorf("a key found: %q, want held", got)
	}
	if got := removalpass.ConfigAnswer(""); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("a read that failed: %q, want could-not-check", got)
	}
}

func TestClassRows_RemovalStepAnswer(t *testing.T) {
	found := fmt.Errorf("wrapped: %w", &removal.WalkStop{Path: "/x", Reason: "holds a repository"})
	if got := removalpass.RemoveStepAnswer(found); got != clidoc.AnswerHeld {
		t.Errorf("a walk stop on something found: %q, want held", got)
	}
	failed := &removal.WalkStop{Path: "/x", Reason: "read failed", Changed: true}
	if got := removalpass.RemoveStepAnswer(failed); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("a walk stop on a failed read: %q, want could-not-check", got)
	}
	if got := removalpass.RemoveStepAnswer(errors.New("rename failed")); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("a plain failure: %q, want could-not-check", got)
	}
}

func TestClassRows_AnswerOrKeepsAnExistingAnswer(t *testing.T) {
	held := removalpass.WithAnswer(errors.New("found"), clidoc.AnswerHeld)
	if got := removalpass.RefusalAnswerOf(answerOr(held, clidoc.AnswerCouldNotCheck)); got != clidoc.AnswerHeld {
		t.Errorf("an answered error: %q, want held kept", got)
	}
	if got := removalpass.RefusalAnswerOf(answerOr(errors.New("read"), clidoc.AnswerCouldNotCheck)); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("a bare error: %q, want could-not-check", got)
	}
}

func TestClassRows_GuardStopKeepsTheGuardsAnswer(t *testing.T) {
	err := guardStop(removalpass.WithAnswer(errors.New("a directory appeared"), clidoc.AnswerHeld), "nothing")
	if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerHeld {
		t.Errorf("appeared: %q, want held", got)
	}
	err = guardStop(errors.New("reading the root failed"), "nothing")
	if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("read failed: %q, want could-not-check", got)
	}
	assertNoHeldWords(t, err.Error())
}

func TestClassRows_WorkspaceRemovalAnswer(t *testing.T) {
	held := workspaceRemovalAnswer(errors.New("kept the workspace root: instance a appeared"))
	if got := removalpass.RefusalAnswerOf(held); got != clidoc.AnswerHeld {
		t.Errorf("an instance found in the root: %q, want held", got)
	}
	failed := workspaceRemovalAnswer(errors.New("removing the root: permission denied"))
	if got := removalpass.RefusalAnswerOf(failed); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("a removal that failed: %q, want could-not-check", got)
	}
	if workspaceRemovalAnswer(nil) != nil {
		t.Error("nil error must stay nil")
	}
}

func TestClassRows_RecordedSessionAnswer(t *testing.T) {
	if got := removalpass.RecordedSessionAnswer("its agent never removes a session's record"); got != clidoc.AnswerHeld {
		t.Errorf("a record found: %q, want held", got)
	}
	if got := removalpass.RecordedSessionAnswer("the session store couldn't be read"); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("a store that couldn't be read: %q, want could-not-check", got)
	}
}

func TestClassRows_KeptUnitAnswerAndWord(t *testing.T) {
	if got := (removalpass.KeptUnit{Reason: "x"}).Answer(); got != clidoc.AnswerHeld {
		t.Errorf("a reason: %q, want held", got)
	}
	if got := (removalpass.KeptUnit{Reason: "x", Class: clidoc.AnswerCouldNotCheck}).Answer(); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("a failed step: %q, want could-not-check", got)
	}
	if removalpass.KeptWord(clidoc.AnswerCouldNotCheck) != "could not check" || removalpass.KeptWord(clidoc.AnswerHeld) != "held" {
		t.Error("keptWord does not map the two answers")
	}
}

func TestClassRows_ChangeKeepUnreadMark(t *testing.T) {
	if got := removalpass.ChangeKeep([]string{"mark could not be read"}, []string{"mark could not be read"}).Answer; got != clidoc.AnswerCouldNotCheck {
		t.Errorf("only an unread diff: %q, want could-not-check", got)
	}
	if got := removalpass.ChangeKeep([]string{"a", "b"}, []string{"b"}).Answer; got != clidoc.AnswerHeld {
		t.Errorf("a found change: %q, want held", got)
	}
}

func TestClassRows_CleanupInstanceOnDisk(t *testing.T) {
	root := canonicalTempDir(t)

	// Nothing there: no keep at all.
	on, why, answer := cleanupInstanceOnDisk(filepath.Join(root, "gone"))
	if on || why != "" || answer != "" {
		t.Errorf("missing dir: on=%v why=%q answer=%q, want no keep", on, why, answer)
	}

	// A file where the instance should be: found, held.
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, answer := cleanupInstanceOnDisk(file); answer != clidoc.AnswerHeld {
		t.Errorf("a file: %q, want held", answer)
	}

	// A symlink: found, held.
	link := filepath.Join(root, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if _, _, answer := cleanupInstanceOnDisk(link); answer != clidoc.AnswerHeld {
		t.Errorf("a symlink: %q, want held", answer)
	}

	// A directory with no instance state: nothing found, no keep.
	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, why, answer := cleanupInstanceOnDisk(empty); why == "" || answer != "" {
		t.Errorf("an empty dir: why=%q answer=%q, want a reason and no answer", why, answer)
	}
}

func TestClassRows_HeldAndFailedWhy(t *testing.T) {
	if got := removalpass.HeldWhy("r").Answer; got != clidoc.AnswerHeld {
		t.Errorf("heldWhy: %q", got)
	}
	f := removalpass.FailedWhy("could not read it")
	if f.Answer != clidoc.AnswerCouldNotCheck {
		t.Errorf("failedWhy: %q", f.Answer)
	}
	assertNoHeldWords(t, f.Reason)
}

func TestClassRows_VerdictAndRecordAnswers(t *testing.T) {
	if got := removalpass.VerdictAnswer(removal.Verdict{Kind: removal.Reap}); got != clidoc.AnswerRemoved {
		t.Errorf("a reap verdict: %q, want removed", got)
	}
	// A keep with no check to class it is held: something kept it.
	if got := removalpass.VerdictAnswer(removal.Verdict{Kind: removal.Keep}); got != clidoc.AnswerHeld {
		t.Errorf("a keep without checks: %q, want held", got)
	}
	if got := recordAnswer(&removal.UnitRecord{}); got != "" {
		t.Errorf("a unit the rule never judged: %q, want none", got)
	}
	reap := &removal.UnitRecord{Verdict: removal.Reap.String()}
	if got := recordAnswer(reap); got != clidoc.AnswerRemoved {
		t.Errorf("a reap record: %q, want removed", got)
	}
	kept := &removal.UnitRecord{Verdict: removal.Reap.String(), KeptReason: "x", KeptReasonClass: removal.UnitClassCouldNotCheck}
	if got := recordAnswer(kept); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("an acting step that couldn't finish: %q, want could-not-check", got)
	}
	old := &removal.UnitRecord{Verdict: removal.Reap.String(), KeptReason: "x"}
	if got := recordAnswer(old); got != clidoc.AnswerHeld {
		t.Errorf("a record with no class: %q, want held", got)
	}
}

func TestClassRows_WatchDiscardKeepAnswers(t *testing.T) {
	// A stop that failed can't tell what the session holds.
	if got := removalpass.FailedWhy("claude stop abc failed: exit status 1"); got.Answer != clidoc.AnswerCouldNotCheck {
		t.Errorf("a failed stop: %q", got.Answer)
	} else {
		assertNoHeldWords(t, got.Reason)
	}
	// A refusal that names a reason is something found.
	if got := removalpass.HeldWhy("claude rm refused it: x"); got.Answer != clidoc.AnswerHeld {
		t.Errorf("a refusal with a reason: %q", got.Answer)
	}
}

// A keep whose every check couldn't run answers could-not-check.
func TestClassRows_VerdictOfFailedChecksIsCouldNotCheck(t *testing.T) {
	v := removal.Verdict{Kind: removal.Keep, Checks: []removal.Check{{Class: removal.KeepCouldNotCheck, Evidence: "x"}}}
	if got := removalpass.VerdictAnswer(v); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("a keep of failed checks: %q, want could-not-check", got)
	}
}

// A scan-error loss is a check that couldn't run: its detail never says
// unpushed.
func TestClassRows_ScanErrorDetailNeverSaysUnpushed(t *testing.T) {
	for _, bad := range []string{"unpushed", "--force", "discard"} {
		if strings.Contains(removalpass.CleanupScanErrorDetail, bad) {
			t.Errorf("scan-error detail %q says %q", removalpass.CleanupScanErrorDetail, bad)
		}
	}
}
