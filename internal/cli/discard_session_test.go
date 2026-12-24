package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// laterSessionID is the session the fixture's worker has after a resume
// that gave it a new id.
const laterSessionID = "55555555-5555-4555-8555-555555555555"

// resumeAsNewSession gives the fixture's instance a new session, as niwa
// resume does when Claude Code starts the worker under a new id: the mapping
// and the launch record name it, and it has a job directory of its own. The
// earlier session is gone.
func (f discardCmdFixture) resumeAsNewSession(t *testing.T) (jobDir string) {
	t.Helper()
	f.deleteSession(t)
	m, err := workspace.ReadSessionMapping(f.root, passSessionID)
	if err != nil {
		t.Fatal(err)
	}
	m.SessionID = laterSessionID
	if err := workspace.WriteSessionMapping(f.root, m); err != nil {
		t.Fatal(err)
	}
	if err := workspace.DeleteSessionMapping(f.root, passSessionID); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID:   markedDispatchID,
		SessionID:    laterSessionID,
		Agent:        "claude",
		InstanceName: filepath.Base(f.inst),
	}); err != nil {
		t.Fatal(err)
	}
	jobDir = filepath.Join(f.jobsDir, laterSessionID[:8])
	if err := os.Mkdir(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	state := fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"done","tempo":"idle","cwd":%q}`, laterSessionID, f.inst)
	for _, p := range []string{
		filepath.Join(jobDir, "state.json"),
		filepath.Join(f.home, ".claude", "jobs", laterSessionID[:8], "state.json"),
	} {
		writeTestFile(t, p, state)
		if err := os.Chmod(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.fake.rows = []removalpass.ClaudeSessionRow{{ID: laterSessionID[:8], SessionID: laterSessionID}}
	return jobDir
}

// A job: path was confirmed for the job directory of the session the worker
// had then. When a resume gives it another session, the file of that name in
// the new job directory was confirmed by nobody: it stays, and keeps the
// unit.
func TestDiscard_AJobPathDoesNotCoverALaterSessionsFile(t *testing.T) {
	for name, resumed := range map[string]bool{"the same session": false, "a new session": true} {
		t.Run(name, func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
			notes := filepath.Join(f.jobsDir, passSessionID[:8], "notes.md")
			writeTestFile(t, notes, "confirmed\n")
			withTerminal("abcd2345\n")
			if _, err := f.discard(t, "test-ws-pass", "job:notes.md", "bench"); err != nil {
				t.Fatal(err)
			}
			if resumed {
				notes = filepath.Join(f.resumeAsNewSession(t), "notes.md")
				writeTestFile(t, notes, "nobody confirmed this\n")
			}

			res := f.markedPass.run(t)
			if !resumed {
				if res.Reaped != 1 {
					t.Fatalf("reaped %d, want 1; outcomes %+v\n%s", res.Reaped, res.Outcomes, f.stderr.String())
				}
				if _, files := f.keptParts(t); !strings.Contains(strings.Join(files, " "), "discarded/job:/notes.md") {
					t.Errorf("the entry holds %q, want the job directory's notes.md", files)
				}
				return
			}
			if b, err := os.ReadFile(notes); err != nil || string(b) != "nobody confirmed this\n" {
				t.Errorf("the new session's file: %q, %v; want it left in place", b, err)
			}
			if _, err := os.Lstat(f.inst); err != nil {
				t.Fatalf("the instance is gone: %v", err)
			}
			if res.Reaped != 0 || len(res.Kept) != 1 || !strings.Contains(fmt.Sprintf("%+v", res.Kept), "job:notes.md") {
				t.Fatalf("reaped %d, kept %+v; want the unit kept for job:notes.md\n%s", res.Reaped, res.Kept, f.stderr.String())
			}
			if strings.Contains(f.stderr.String(), "discard record could not be read") {
				t.Errorf("the discard record keeps the unit by itself:\n%s", f.stderr.String())
			}
		})
	}
}

// A second discard of the same job: path, from the new session, is an entry
// of its own: the first keeps who confirmed it, when and for which session,
// and the pass then takes the new session's file.
func TestDiscard_ASecondDiscardFromALaterSessionIsItsOwnEntry(t *testing.T) {
	f := newDiscardCmdFixture(t)
	f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
	writeTestFile(t, filepath.Join(f.jobsDir, passSessionID[:8], "notes.md"), "confirmed\n")
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "job:notes.md", "bench"); err != nil {
		t.Fatal(err)
	}
	first := f.read().Record
	if first == nil || len(first.Paths) != 2 || first.Paths[0].SessionID != passSessionID || first.Paths[1].SessionID != "" {
		t.Fatalf("first record %+v, want the job: path alone tied to %s", first, passSessionID)
	}
	jobDir := f.resumeAsNewSession(t)
	writeTestFile(t, filepath.Join(jobDir, "notes.md"), "confirmed later\n")

	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "job:notes.md"); err != nil {
		t.Fatal(err)
	}
	second := removal.ReadDiscard(f.ledger(), removal.Base{Instance: f.inst, JobDir: jobDir, SessionID: laterSessionID}).Record
	if second == nil || len(second.Paths) != 3 || !reflect.DeepEqual(second.Paths[:2], first.Paths) {
		t.Fatalf("second record %+v, want the first's paths as confirmed and one more", second)
	}
	if p := second.Paths[2]; p.Path != "job:notes.md" || p.SessionID != laterSessionID {
		t.Errorf("the added entry is %+v, want job:notes.md for %s", p, laterSessionID)
	}

	if res := f.markedPass.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d, want 1; outcomes %+v\n%s", res.Reaped, res.Outcomes, f.stderr.String())
	}
	if _, files := f.keptParts(t); !strings.Contains(strings.Join(files, " "), "discarded/job:/notes.md") {
		t.Errorf("the entry holds %q, want the new session's notes.md", files)
	}
}

// With nothing at its path in the new job directory, the earlier session's
// job: path keeps nothing, and the other paths it was confirmed with count.
func TestDiscard_AnEarlierSessionsJobPathKeepsNothing(t *testing.T) {
	f := newDiscardCmdFixture(t)
	f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
	writeTestFile(t, filepath.Join(f.jobsDir, passSessionID[:8], "notes.md"), "confirmed\n")
	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "job:notes.md", "bench"); err != nil {
		t.Fatal(err)
	}
	f.resumeAsNewSession(t)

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
}
