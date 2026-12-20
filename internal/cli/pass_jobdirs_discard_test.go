package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sortsFirstSessionID is a second session whose mapping sorts before the
// fixture's own, so the pass takes the unit for the fixture's.
const sortsFirstSessionID = "11111111-1111-4111-8111-111111111111"

// A person discards job:notes.md of one session. The keep record can move the
// unit to another session's job directory, whose notes.md is another file: the
// discard must not let it go.
func TestPassJobDirs_ADiscardStaysWithItsSessionWhenTheKeepRecordNamesAnother(t *testing.T) {
	const content = "results\n"
	for _, tc := range []struct {
		name    string
		another bool
	}{
		{"the discarded session's directory", false},
		{"another session's directory", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			deletingClaudeRm(t, f.jobsDir)
			f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
			own := filepath.Join(f.jobsDir, passSessionID[:8])
			writeTestFile(t, filepath.Join(own, "notes.md"), "discarded\n")
			withTerminal("abcd2345\n")
			if out, err := f.discard(t, "test-ws-pass", "bench", "job:notes.md"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			other := f.addSession(t, sortsFirstSessionID)
			dir := own
			if tc.another {
				dir = other
				// Gone, so the discarded file can't be what keeps the unit.
				if err := os.Remove(filepath.Join(own, "notes.md")); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filepath.Join(other, "notes.md"), "never discarded\n")
			}
			writeTestFile(t, filepath.Join(dir, "results.txt"), content)
			f.keepJobFile(t, "job:results.txt", content)

			res := f.markedPass.run(t)
			if !tc.another {
				if res.Reaped != 1 {
					t.Fatalf("reaped %d; want the unit reaped\n%s", res.Reaped, f.stderr.String())
				}
				if _, files := f.keptParts(t); !slices.Contains(files, "discarded/job:/notes.md") {
					t.Fatalf("the kept set holds %q; want the discarded notes.md", files)
				}
				return
			}
			if res.Reaped != 0 {
				_, files := f.keptParts(t)
				t.Fatalf("the other session's notes.md went with a discard that never named it; kept set: %s", strings.Join(files, " "))
			}
			f.kept(t, res, "session "+sortsFirstSessionID[:8]+"'s job directory ")
			f.kept(t, res, "job:notes.md")
			if !exists(filepath.Join(other, "notes.md")) {
				t.Fatal("the other session's notes.md is gone")
			}
		})
	}
}
