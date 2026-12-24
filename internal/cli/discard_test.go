package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

const (
	discardInside = "niwa: cannot discard from inside an instance; run it from a shell outside the workspace's instances"
	discardNoTTY  = "niwa: cannot discard for test-ws-pass: no controlling terminal"
)

// discardCmdFixture is the retire fixture, whose guard and terminal stubs
// discard shares, with two untracked files in its instance.
type discardCmdFixture struct{ retireFixture }

func newDiscardCmdFixture(t *testing.T) discardCmdFixture {
	t.Helper()
	f := discardCmdFixture{newRetireFixture(t, true)}
	prev, prevPlace := discardConfirmed, keptClearPlace
	t.Cleanup(func() { discardConfirmed, keptClearPlace = prev, prevPlace })
	keptClearPlace = func(string) attribution.Attribution { return testPerson }
	writeTestFile(t, filepath.Join(f.inst, "bench", "a.csv"), "a\n")
	writeTestFile(t, filepath.Join(f.inst, "bench", "b.csv"), "bb\n")
	return f
}

func (f discardCmdFixture) discard(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newDiscardCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--workspace", f.root}, args...))
	err := cmd.Execute()
	return out.String(), err
}

// read is the instance's discard record as the rule reads it.
func (f discardCmdFixture) read() removal.DiscardRead {
	return removal.ReadDiscard(f.ledger(), removal.Base{Instance: f.inst, JobDir: filepath.Join(f.jobsDir, passSessionID[:8])})
}

// nothingWritten asserts there is neither a discard.json nor a ledger entry
// for one.
func (f discardCmdFixture) nothingWritten(t *testing.T) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(f.inst, ".niwa", removal.DiscardName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("discard.json is there: %v", err)
	}
	b, err := os.ReadFile(hostdir.LedgerPath(f.home, f.root, filepath.Base(f.inst)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	if strings.Contains(string(b), removal.DiscardName) {
		t.Errorf("the ledger has a discard entry:\n%s", b)
	}
}

func TestDiscard_UsageErrors(t *testing.T) {
	f := newDiscardCmdFixture(t)
	for _, args := range [][]string{{}, {"test-ws-pass"}, {"--patch", "", "test-ws-pass", "bench"}} {
		_, err := f.discard(t, args...)
		var code *exitCodeError
		if !errors.As(err, &code) || code.code != 2 {
			t.Errorf("%q: %v; want exit 2", args, err)
		}
	}
	f.nothingWritten(t)
}

func TestDiscard_RefusesInsideAnInstance(t *testing.T) {
	f := newDiscardCmdFixture(t)
	tty := withTerminal("abcd2345\n")
	guardGetwd = func() (string, error) { return f.inst, nil }
	want := discardInside + " (the working directory is inside instance test-ws-pass); nothing was written"
	if _, err := f.discard(t, "test-ws-pass", "bench"); err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
	if tty.shown.Len() != 0 {
		t.Errorf("it prompted: %q", tty.shown.String())
	}
	f.nothingWritten(t)
}

// A process listing that can't be read refuses too, and says that rather
// than only that the caller is inside an instance.
func TestDiscard_RefusalSaysTheProcessListingFailed(t *testing.T) {
	f := newDiscardCmdFixture(t)
	tty := withTerminal("abcd2345\n")
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Err: errors.New("a test's listing failure")}
	}
	_, err := f.discard(t, "test-ws-pass", "bench")
	if err == nil || !strings.HasPrefix(err.Error(), discardInside) || !strings.Contains(err.Error(), "the process listing can't be read: a test's listing failure") {
		t.Fatalf("got %v, want the failed listing named", err)
	}
	if tty.shown.Len() != 0 {
		t.Errorf("it prompted: %q", tty.shown.String())
	}
	f.nothingWritten(t)
}

// No terminal gives one message, whether the caller check finds none or the
// terminal can't be opened for the prompt.
func TestDiscard_RefusesWithNoTerminal(t *testing.T) {
	for name, place := range map[string]attribution.Attribution{
		"found by the caller check": {Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal},
		"found at the prompt":       testPerson,
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			keptClearPlace = func(string) attribution.Attribution { return place }
			if _, err := f.discard(t, "test-ws-pass", "bench"); err == nil || err.Error() != discardNoTTY {
				t.Fatalf("got %v, want %q", err, discardNoTTY)
			}
			f.nothingWritten(t)
		})
	}
}

// An agent, and a caller niwa can't place, are refused before the prompt,
// even at a terminal that would give the right code.
func TestDiscard_RefusesACallerThatIsNotAPerson(t *testing.T) {
	for name, tc := range map[string]struct {
		place attribution.Attribution
		want  string
	}{
		"an agent": {attribution.Attribution{Kind: attribution.Agent, Evidence: "a test agent"},
			"niwa: cannot discard for test-ws-pass: that is a person's decision, and this runs in an agent session (a test agent); ask a person; nothing was written"},
		"unplaced": {attribution.Attribution{Kind: attribution.Unknown, Evidence: "a test"},
			"niwa: cannot discard for test-ws-pass: that is a person's decision, and niwa can't place this caller as a person at a terminal (a test); nothing was written"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			keptClearPlace = func(string) attribution.Attribution { return tc.place }
			tty := withTerminal("abcd2345\n")
			if _, err := f.discard(t, "test-ws-pass", "bench"); err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if tty.shown.Len() != 0 {
				t.Errorf("it prompted: %q", tty.shown.String())
			}
			f.nothingWritten(t)
		})
	}
}

// Only the code shown writes the record: not the instance's name, not yes,
// not an empty line or a closed terminal.
func TestDiscard_OnlyTheCodeConfirms(t *testing.T) {
	f := newDiscardCmdFixture(t)
	for _, typed := range []string{"test-ws-pass\n", "y\n", "yes\n", "\n", "", "abcd2346\n"} {
		withTerminal(typed)
		if _, err := f.discard(t, "test-ws-pass", "bench"); err == nil {
			t.Errorf("typing %q was taken as the code", typed)
		}
	}
	f.nothingWritten(t)
}

// The prompt names the instance, each path with its size, the patch and the
// date the files leave the kept set; the code writes the record.
func TestDiscard_WritesTheConfirmedRecord(t *testing.T) {
	f := newDiscardCmdFixture(t)
	writeTestFile(t, filepath.Join(f.inst, "work.patch"), "diff\n")
	tty := withTerminal("abcd2345\n")
	out, err := f.discard(t, "--patch", "work.patch", "test-ws-pass", "bench/", "bench/a.csv")
	if err != nil {
		t.Fatal(err)
	}
	if want := "niwa: recorded 2 discarded paths for test-ws-pass; whatever is there when the instance is removed goes with it, and the files that would have kept the instance move to the kept set first\n"; out != want {
		t.Errorf("output %q, want %q", out, want)
	}
	leaves := time.Now().Add(removalpass.KeptRestoreWindow()).UTC().Format("2006-01-02")
	for _, want := range []string{"niwa: discard from test-ws-pass (" + f.inst + ")", "bench/ 5 B in 2 files", "bench/a.csv 2 B", "work.patch 5 B (the patch)", leaves, "abcd2345",
		"not what is in them now", "later changes and files added later", "unchanged tracked files, is deleted with the instance", "if it changes, the instance is kept"} {
		if !strings.Contains(tty.shown.String(), want) {
			t.Errorf("the prompt lacks %q:\n%s", want, tty.shown.String())
		}
	}
	d := f.read()
	if d.Record == nil {
		t.Fatalf("the record doesn't count: %s", d.Reason)
	}
	if len(d.Record.Paths) != 2 || d.Record.Paths[0].Path != "bench" || d.Record.Paths[0].Owner != discardOwner() || d.Record.Patch == nil || d.Record.Patch.SHA256 != keptSum("diff\n") {
		t.Fatalf("record %+v", d.Record)
	}
	info, err := os.Stat(filepath.Join(f.inst, ".niwa", removal.DiscardName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("discard.json: %v %v, want 0600", info, err)
	}

	// A second discard adds to it; a record niwa doesn't vouch for is not
	// carried over.
	writeTestFile(t, filepath.Join(f.inst, "c.txt"), "c\n")
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "c.txt"); err != nil {
		t.Fatal(err)
	}
	if d := f.read(); d.Record == nil || len(d.Record.Paths) != 3 || d.Record.Patch == nil {
		t.Fatalf("after a second discard: %+v", d)
	}
	b, _ := json.Marshal(map[string]any{"schema": removal.DiscardSchema, "instance": "test-ws-pass",
		"paths": []any{map[string]any{"path": "planted.txt", "owner": "x", "written_at": time.Now().UTC()}}})
	writeTestFile(t, filepath.Join(f.inst, ".niwa", removal.DiscardName), string(b))
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "c.txt"); err != nil {
		t.Fatal(err)
	}
	if d := f.read(); d.Record == nil || len(d.Record.Paths) != 1 || d.Record.Paths[0].Path != "c.txt" {
		t.Fatalf("after a planted record: %+v", d)
	}
}

// A path the record's reader would refuse is refused before the person is
// asked anything.
func TestDiscard_RefusesPathsBeforeAsking(t *testing.T) {
	f := newDiscardCmdFixture(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(f.inst, "linked")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"test-ws-pass", "missing.txt"},
		{"test-ws-pass", "../escape.txt"},
		{"test-ws-pass", "linked/x"},
		{"test-ws-pass", filepath.Join(f.inst, "bench")},
		{"test-ws-pass", ".niwa/instance.json"},
		{"test-ws-pass", "bench", "missing.txt"},
		{"--patch", "bench", "test-ws-pass", "bench"},
		{"--patch", "missing.patch", "test-ws-pass", "bench"},
		{"--patch", "../x.patch", "test-ws-pass", "bench"},
		{"no-such-instance", "bench"},
	} {
		tty := withTerminal("abcd2345\n")
		if _, err := f.discard(t, args...); err == nil {
			t.Errorf("%q was taken", args)
		}
		if tty.shown.Len() != 0 {
			t.Errorf("%q prompted: %q", args, tty.shown.String())
		}
	}
	f.nothingWritten(t)
}

// What was confirmed is checked again under the instance's lock, and a lock
// another niwa holds refuses the write.
func TestDiscard_ChecksAgainAfterTheConfirmation(t *testing.T) {
	f := newDiscardCmdFixture(t)
	patch := filepath.Join(f.inst, "work.patch")
	for name, tc := range map[string]struct {
		change func(t *testing.T)
		want   string
	}{
		"a path gone":     {func(*testing.T) { os.RemoveAll(filepath.Join(f.inst, "bench")) }, "it changed after the confirmation"},
		"a changed patch": {func(t *testing.T) { writeTestFile(t, patch, "other\n") }, "the patch work.patch changed after the confirmation"},
		"a held lock": {func(t *testing.T) {
			release, err := instancelock.Take(f.inst, "a test")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}, "try again once it is done"},
	} {
		t.Run(name, func(t *testing.T) {
			writeTestFile(t, filepath.Join(f.inst, "bench", "a.csv"), "a\n")
			writeTestFile(t, patch, "diff\n")
			withTerminal("abcd2345\n")
			discardConfirmed = func() { tc.change(t) }
			if _, err := f.discard(t, "--patch", "work.patch", "test-ws-pass", "bench"); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was written") {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			f.nothingWritten(t)
		})
	}
}

// keptParts are the files under the one kept-set entry of the fixture's
// instance, and its path.
func (f discardCmdFixture) keptParts(t *testing.T) (string, []string) {
	t.Helper()
	ks := removalpass.WorkspaceKeptSet(f.root, nil, "test")
	dirs, err := filepath.Glob(filepath.Join(ks.Dir, "test-ws-pass", "*"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("entries %q %v, want one", dirs, err)
	}
	var files []string
	if err := filepath.WalkDir(dirs[0], func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			rel, _ := filepath.Rel(dirs[0], p)
			files = append(files, filepath.ToSlash(rel))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return dirs[0], files
}

// A confirmed discard lets the pass remove the unit, its files moved under
// discarded/ with the restore window's end as their due date. Before it the
// unit is kept for them, and a clear before that date says what goes when.
func TestDiscard_PassMovesTheFilesAndRemovesTheUnit(t *testing.T) {
	f := newDiscardCmdFixture(t)
	writeTestFile(t, filepath.Join(f.inst, "work.patch"), "diff\n")
	f.kept(t, f.markedPass.run(t), "bench/a.csv")

	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "--patch", "work.patch", "test-ws-pass", "bench"); err != nil {
		t.Fatal(err)
	}
	if res := f.markedPass.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d, want 1\n%s", res.Reaped, f.stderr.String())
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the instance is still there: %v", err)
	}
	dir, files := f.keptParts(t)
	if want := "discarded/bench/a.csv discarded/bench/b.csv discarded/work.patch entry.json"; strings.Join(files, " ") != want {
		t.Fatalf("the entry holds %q, want %s", files, want)
	}
	l, err := removalpass.WorkspaceKeptSet(f.root, nil, "test").List(time.Now())
	if err != nil || len(l) != 1 {
		t.Fatalf("list %+v %v", l, err)
	}
	e := l[0]
	if e.Files.Present || !e.Discarded.Present || len(e.Discarded.Files) != 3 {
		t.Fatalf("entry %+v", e)
	}
	if left := time.Until(e.Discarded.Due) - removalpass.KeptRestoreWindow(); left > 0 || left < -time.Minute {
		t.Errorf("discarded is due %s, want the end of a window of %s", e.Discarded.Due, removalpass.KeptRestoreWindow())
	}

	tty := withTerminal("wrong\n")
	c := keptClearFixture{retireFixture: f.retireFixture, ks: removalpass.WorkspaceKeptSet(f.root, nil, "test"), dir: dir}
	if _, err := c.clear(t, "test-ws-pass/"+filepath.Base(dir)); err == nil || !c.entryThere(t) {
		t.Fatalf("a wrong code cleared the entry: %v", err)
	}
	for _, want := range []string{"is not due until " + e.Discarded.Due.UTC().Format(time.RFC3339), "discarded files, due", "bench/a.csv"} {
		if !strings.Contains(tty.shown.String(), want) {
			t.Errorf("the clear's prompt lacks %q:\n%s", want, tty.shown.String())
		}
	}
	if strings.Contains(tty.shown.String(), "files the keep record named") {
		t.Errorf("the clear's prompt names a part the entry lacks:\n%s", tty.shown.String())
	}
}

// A discard covers paths, not content, as the prompt says: a file changed
// and a file added after the confirmation go with the instance, and the copy
// kept is of what was there then.
func TestDiscard_CoversWhatIsThereWhenTheUnitGoes(t *testing.T) {
	f := newDiscardCmdFixture(t)
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "bench"); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(f.inst, "bench", "a.csv"), "changed later\n")
	writeTestFile(t, filepath.Join(f.inst, "bench", "late.csv"), "added later\n")
	if res := f.markedPass.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d, want 1\n%s", res.Reaped, f.stderr.String())
	}
	dir, _ := f.keptParts(t)
	for name, want := range map[string]string{"a.csv": "changed later\n", "b.csv": "bb\n", "late.csv": "added later\n"} {
		if b, err := os.ReadFile(filepath.Join(dir, "discarded", "bench", name)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v, want %q", name, b, err, want)
		}
	}
}

// kept clear treats discarded/ like files/: --due leaves it until its own
// due date, and a named clear before then needs a person's code, typed at a
// prompt that lists the discarded files.
func TestDiscard_KeptClearTreatsDiscardedLikeFiles(t *testing.T) {
	f := newKeptClearFixture(t)
	src := t.TempDir()
	writeTestFile(t, filepath.Join(src, "keep.csv"), "k\n")
	writeTestFile(t, filepath.Join(src, "released.log"), "gone\n")
	moved := f.moved.Add(time.Minute)
	dir, err := f.ks.Move(context.Background(), removal.KeptMove{Base: removal.Base{Instance: src}, Instance: "ws-2",
		Files: []removal.KeepFile{{Path: "keep.csv", SHA256: keptSum("k\n")}}, Review: moved.Add(time.Hour),
		Discarded: []string{"released.log"}, Now: moved, Window: 48 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	entry := "ws-2/" + filepath.Base(dir)
	there := func(part string) bool {
		_, err := os.Lstat(filepath.Join(dir, part))
		return err == nil
	}

	// files/ is due, discarded/ isn't.
	keptClearNow = func() time.Time { return moved.Add(2 * time.Hour) }
	out, err := f.clear(t, "--due")
	if err != nil || !strings.Contains(out, "removed "+entry+"/files") || there("files") || !there("discarded") {
		t.Fatalf("clear --due with discarded/ not due: %q %v", out, err)
	}
	withTerminal("wrong\n")
	if _, err := f.clear(t, entry); keptRefusalWord(err) != clidoc.ReasonNotConfirmed || !there("discarded") {
		t.Fatalf("wrong code: %v", err)
	}
	tty := withTerminal("abcd2345\n")
	out, err = f.clear(t, entry)
	if err != nil || !strings.Contains(out, "removed "+entry+"/discarded") || there("") {
		t.Fatalf("confirmed clear: %q %v", out, err)
	}
	if shown := tty.shown.String(); !strings.Contains(shown, "discarded files, due") || !strings.Contains(shown, "released.log") {
		t.Fatalf("the prompt didn't list the discarded file: %q", shown)
	}

	// Once due, --due takes discarded/ too, with nothing typed.
	writeTestFile(t, filepath.Join(src, "released.log"), "gone\n")
	dir, err = f.ks.Move(context.Background(), removal.KeptMove{Base: removal.Base{Instance: src}, Instance: "ws-2",
		Discarded: []string{"released.log"}, Now: moved.Add(time.Minute), Window: 48 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	keptClearNow = func() time.Time { return moved.Add(49 * time.Hour) }
	if out, err := f.clear(t, "--due"); err != nil || !strings.Contains(out, "ws-2/"+filepath.Base(dir)+"/discarded") || there("") {
		t.Fatalf("clear --due with discarded/ due: %q %v", out, err)
	}
}

// retire reads a discard as a pass does.
func TestDiscard_RetireMovesTheFiles(t *testing.T) {
	f := newDiscardCmdFixture(t)
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "bench"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.run(t, "test-ws-pass"); err != nil {
		t.Fatalf("retire: %v\n%s", err, f.stderr.String())
	}
	if _, files := f.keptParts(t); len(files) != 3 {
		t.Fatalf("the entry holds %q", files)
	}
}

// A record nobody confirmed releases nothing: the unit is kept for the same
// paths, and nothing reaches the kept set.
func TestDiscard_AHandWrittenRecordReleasesNothing(t *testing.T) {
	f := newDiscardCmdFixture(t)
	b, _ := json.Marshal(map[string]any{"schema": removal.DiscardSchema, "instance": "test-ws-pass",
		"paths": []any{map[string]any{"path": "bench", "owner": "x", "written_at": time.Now().UTC()}}})
	writeTestFile(t, filepath.Join(f.inst, ".niwa", removal.DiscardName), string(b))
	f.kept(t, f.markedPass.run(t), "bench/a.csv")
	if _, err := os.Stat(filepath.Join(removalpass.WorkspaceKeptSet(f.root, nil, "test").Dir, "test-ws-pass")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the kept set has an entry: %v", err)
	}
}

// leaveCommit makes a commit on a detached HEAD of the fixture's clone and
// goes back to main, so only the clone's logs hold it. It returns the id.
func (f discardCmdFixture) leaveCommit(t *testing.T) string {
	t.Helper()
	passGit(t, f.clone, "checkout", "-q", "--detach", "origin/main")
	writeTestFile(t, filepath.Join(f.clone, "lost.txt"), "lost\n")
	passGit(t, f.clone, "add", "lost.txt")
	passGit(t, f.clone, "commit", "-q", "-m", "lost work")
	id := strings.TrimSpace(passGitOut(t, f.clone, "rev-parse", "HEAD"))
	passGit(t, f.clone, "checkout", "-q", "main")
	return id
}

// A commit only the clone's logs hold keeps the unit until a person confirms
// it by the code. Then the unit goes, and the removal record names it.
func TestDiscard_AConfirmedCommitGoesWithTheUnit(t *testing.T) {
	f := newDiscardCmdFixture(t)
	if err := os.RemoveAll(filepath.Join(f.inst, "bench")); err != nil {
		t.Fatal(err)
	}
	id := f.leaveCommit(t)
	f.kept(t, f.markedPass.run(t), `commit `+id[:12]+` "lost work" is on no branch, tag, stash or remote`)

	withTerminal("no\n")
	if _, err := f.discard(t, "test-ws-pass", "--repo", "tools/app", "--commit", id[:12]); err == nil {
		t.Error("a wrong code was taken")
	}
	f.nothingWritten(t)

	tty := withTerminal("abcd2345\n")
	out, err := f.discard(t, "test-ws-pass", "--repo", "tools/app/", "--commit", id[:12])
	if err != nil {
		t.Fatal(err)
	}
	if want := "niwa: recorded commit " + id + " in tools/app as discarded for test-ws-pass; it goes when the instance is removed\n"; out != want {
		t.Errorf("output %q, want %q", out, want)
	}
	for _, want := range []string{"niwa: discard from test-ws-pass (" + f.inst + ")", id, `"lost work"`, "tools/app", "abcd2345", "nothing brings it back"} {
		if !strings.Contains(tty.shown.String(), want) {
			t.Errorf("the prompt lacks %q:\n%s", want, tty.shown.String())
		}
	}
	d := f.read()
	if d.Record == nil || len(d.Record.Commits) != 1 || d.Record.Commits[0].Commit != id || d.Record.Commits[0].Owner != discardOwner() {
		t.Fatalf("record %+v (%s)", d.Record, d.Reason)
	}

	if res := f.markedPass.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d, want 1\n%s", res.Reaped, f.stderr.String())
	}
	recs, err := release.Removals(f.home, f.root, time.Now(), "test-ws-pass")
	if err != nil || len(recs) != 1 {
		t.Fatalf("removal records %+v, %v; want one", recs, err)
	}
	want := []release.LetGo{{Repo: "tools/app", Commit: id, Subject: "lost work", Reason: "a person discarded it"}}
	if !slices.Equal(recs[0].LetGo, want) {
		t.Errorf("let go %+v, want %+v", recs[0].LetGo, want)
	}
}

// The prompt says how many lost commits go with the one named and which, and
// the record holds those and no others: a commit that is lost only after the
// confirmation still keeps the unit.
func TestDiscard_ShowsAndRecordsWhatGoesWithACommit(t *testing.T) {
	f := newDiscardCmdFixture(t)
	if err := os.RemoveAll(filepath.Join(f.inst, "bench")); err != nil {
		t.Fatal(err)
	}
	commit := func(n int) string {
		name := fmt.Sprintf("step%02d", n)
		writeTestFile(t, filepath.Join(f.clone, name+".txt"), name+"\n")
		passGit(t, f.clone, "add", name+".txt")
		passGit(t, f.clone, "commit", "-q", "-m", name)
		return strings.TrimSpace(passGitOut(t, f.clone, "rev-parse", "HEAD"))
	}
	passGit(t, f.clone, "checkout", "-q", "--detach", "origin/main")
	below := commit(0)
	passGit(t, f.clone, "branch", "below")
	var ids []string
	for n := 1; n <= 13; n++ {
		ids = append(ids, commit(n))
	}
	passGit(t, f.clone, "checkout", "-q", "main")
	newest := ids[len(ids)-1]

	// One of the older ones isn't taken alone: the refusal names the newest.
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "--repo", "tools/app", "--commit", ids[3]); err == nil || !strings.Contains(err.Error(), "discard "+newest) {
		t.Errorf("an older commit of the line: %v; want a refusal naming %s", err, newest)
	}
	f.nothingWritten(t)

	tty := withTerminal("abcd2345\n")
	out, err := f.discard(t, "test-ws-pass", "--repo", "tools/app", "--commit", newest)
	if err != nil {
		t.Fatal(err)
	}
	if want := "commit " + newest + " and 12 more in tools/app"; !strings.Contains(out, want) {
		t.Errorf("output %q lacks %q", out, want)
	}
	shown := tty.shown.String()
	for _, want := range []string{newest, "and 12 more lost commits", "commit " + ids[11][:12] + ` "step12"`, "commit " + ids[2][:12] + ` "step03"`, "and 2 older"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, shown)
		}
	}
	for _, not := range []string{"step02", "step00"} {
		if strings.Contains(shown, not) {
			t.Errorf("the prompt names %s:\n%s", not, shown)
		}
	}
	d := f.read()
	if d.Record == nil || len(d.Record.Commits) != 13 {
		t.Fatalf("record %+v (%s); want 13 commits", d.Record, d.Reason)
	}

	// The branch that held the commit below them goes after the confirmation.
	passGit(t, f.clone, "branch", "-q", "-D", "below")
	f.kept(t, f.markedPass.run(t), "commit "+below[:12]+` "step00" is on no branch`)
}

// Only a commit that keeps the instance can be discarded, and the refusal
// comes before the person is asked anything.
func TestDiscard_RefusesACommitThatKeepsNothing(t *testing.T) {
	f := newDiscardCmdFixture(t)
	id := f.leaveCommit(t)
	held := strings.TrimSpace(passGitOut(t, f.clone, "rev-parse", "main"))
	for name, tc := range map[string]struct {
		args  []string
		usage bool
	}{
		"a held commit":        {args: []string{"test-ws-pass", "--repo", "tools/app", "--commit", held}},
		"another repository":   {args: []string{"test-ws-pass", "--repo", "tools/other", "--commit", id}},
		"too few digits":       {args: []string{"test-ws-pass", "--repo", "tools/app", "--commit", id[:3]}},
		"no such instance":     {args: []string{"no-such-instance", "--repo", "tools/app", "--commit", id}},
		"a commit and no repo": {args: []string{"test-ws-pass", "--commit", id}, usage: true},
		"a repo and no commit": {args: []string{"test-ws-pass", "--repo", "tools/app"}, usage: true},
		"a commit and a path":  {args: []string{"test-ws-pass", "bench", "--repo", "tools/app", "--commit", id}, usage: true},
	} {
		t.Run(name, func(t *testing.T) {
			tty := withTerminal("abcd2345\n")
			_, err := f.discard(t, tc.args...)
			var code *exitCodeError
			if err == nil || tc.usage != (errors.As(err, &code) && code.code == 2) {
				t.Errorf("got %v; want a refusal, usage %v", err, tc.usage)
			}
			if tty.shown.Len() != 0 {
				t.Errorf("it prompted: %q", tty.shown.String())
			}
			f.nothingWritten(t)
		})
	}

	if _, err := f.discard(t, "test-ws-pass", "--repo", "tools/app", "--commit", id[:3]); err == nil || !strings.Contains(err.Error(), "at least 4 characters") {
		t.Errorf("a short id: %v; want how much of it to give", err)
	}
	if got := discardCommitNotice(discardTarget{}, removal.LostCommit{Unasked: true}); strings.Contains(got, "or remote holds") || !strings.Contains(got, "A remote couldn't be read") {
		t.Errorf("the prompt for a commit no remote was asked about: %q", got)
	}

	// An agent can't discard a commit either.
	keptClearPlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Agent, Evidence: "a test agent"}
	}
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "--repo", "tools/app", "--commit", id); err == nil || !strings.Contains(err.Error(), "a person's decision") {
		t.Errorf("an agent: %v; want a refusal", err)
	}
	f.nothingWritten(t)
}

// A discard of paths says nothing about commits: an unpushed one still keeps
// the unit with the files left in place.
func TestDiscard_AnUnpushedCommitStillKeepsTheUnit(t *testing.T) {
	f := newDiscardCmdFixture(t)
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "bench"); err != nil {
		t.Fatal(err)
	}
	f.commitUnpushed(t, "never-pushed")
	f.kept(t, f.markedPass.run(t), "never-pushed")
	if _, err := os.Stat(filepath.Join(f.inst, "bench", "a.csv")); err != nil {
		t.Errorf("the discarded file moved from a kept unit: %v", err)
	}
}
