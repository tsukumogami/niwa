package cli

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// deleteSession deletes the fixture's session as claude rm does: its job
// directory, its record and its row in the listing all go.
func (f discardCmdFixture) deleteSession(t *testing.T) {
	t.Helper()
	for _, dir := range []string{
		filepath.Join(f.jobsDir, passSessionID[:8]),
		filepath.Join(f.home, ".claude", "jobs", passSessionID[:8]),
	} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	f.fake.rows = nil
}

// Deleting a session removes its job directory, and the files a discard named
// there with it. They are missing paths like any other, so the pass still
// removes the unit and moves what is left of the discard.
func TestDiscard_ADeletedSessionsJobDirectoryDoesNotKeepTheUnit(t *testing.T) {
	for name, paths := range map[string][]string{
		"with no job path": {"bench"},
		"with a job path":  {"job:notes.md", "bench"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			writeTestFile(t, filepath.Join(f.jobsDir, passSessionID[:8], "notes.md"), "notes\n")
			withTerminal("abcd2345\n")
			if _, err := f.discard(t, append([]string{"test-ws-pass"}, paths...)...); err != nil {
				t.Fatal(err)
			}
			f.deleteSession(t)

			res := f.markedPass.run(t)
			if res.Reaped != 1 {
				t.Fatalf("reaped %d, want 1; outcomes %+v\n%s", res.Reaped, res.Outcomes, f.stderr.String())
			}
			if _, err := os.Lstat(f.inst); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the instance is still there: %v", err)
			}
			if _, files := f.keptParts(t); strings.Join(files, " ") != "discarded/bench/a.csv discarded/bench/b.csv entry.json" {
				t.Errorf("the entry holds %q", files)
			}
		})
	}
}

// With no session recorded for the instance, niwa can't say which job
// directory a discard meant, so the record doesn't count. A new discard
// without the job path replaces it, the other paths it named included.
func TestDiscard_WithNoRecordedSessionANewDiscardReplacesTheRecord(t *testing.T) {
	f := newDiscardCmdFixture(t)
	writeTestFile(t, filepath.Join(f.jobsDir, passSessionID[:8], "notes.md"), "notes\n")
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "job:notes.md", "bench/a.csv"); err != nil {
		t.Fatal(err)
	}
	if err := workspace.DeleteSessionMapping(f.root, passSessionID); err != nil {
		t.Fatal(err)
	}
	read := func() removal.DiscardRead { return removal.ReadDiscard(f.ledger(), removal.Base{Instance: f.inst}) }
	if d := read(); d.Record != nil || len(d.BadPaths) != 1 || d.BadPaths[0].Path != "job:notes.md" {
		t.Fatalf("read %+v, want job:notes.md unreadable", d)
	}

	withTerminal("abcd2345\n")
	if _, err := f.discard(t, f.inst, "bench/b.csv"); err != nil {
		t.Fatal(err)
	}
	if d := read(); d.Record == nil || len(d.Record.Paths) != 1 || d.Record.Paths[0].Path != "bench/b.csv" {
		t.Fatalf("read %+v, want a record of bench/b.csv alone", d)
	}
}

// A second discard made after the session was deleted adds to the first: the
// paths confirmed then, the one in the job directory included, keep the name
// and time they were confirmed with.
func TestDiscard_ASecondDiscardAfterTheSessionIsDeletedKeepsTheFirst(t *testing.T) {
	f := newDiscardCmdFixture(t)
	writeTestFile(t, filepath.Join(f.jobsDir, passSessionID[:8], "notes.md"), "notes\n")
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "job:notes.md", "bench/a.csv"); err != nil {
		t.Fatal(err)
	}
	first := f.read().Record
	if first == nil || len(first.Paths) != 2 {
		t.Fatalf("first record %+v, want two paths", first)
	}
	f.deleteSession(t)

	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "bench/b.csv"); err != nil {
		t.Fatal(err)
	}
	second := f.read().Record
	if second == nil || len(second.Paths) != 3 {
		t.Fatalf("second record %+v, want three paths", second)
	}
	if !reflect.DeepEqual(second.Paths[:2], first.Paths) {
		t.Errorf("the first discard's paths are %+v, want them as confirmed: %+v", second.Paths[:2], first.Paths)
	}
	if second.Paths[2].Path != "bench/b.csv" {
		t.Errorf("the added path is %q, want bench/b.csv", second.Paths[2].Path)
	}
}
