package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// retire and list print a keep's paths, and "job:notes.txt" alone doesn't say
// whose job directory it is in, so a job path prints the evidence instead.
// Any other path still prints as a path.
func TestKeptLines_AJobPathPrintsItsSessionAndDirectory(t *testing.T) {
	const job = "session 77777777's job directory /jobs/77777777: job scratch counted as unique: job:notes.txt"
	o := removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Judged: true, Checks: []removal.Check{
		{Name: removal.CheckOutside, Class: removal.KeepHeld, Paths: []string{"job:notes.txt"}, Evidence: job},
		{Name: removal.CheckOutside, Class: removal.KeepHeld, Paths: []string{"loose.txt"}, Evidence: "files outside every repository: loose.txt"},
	}}

	retire := retireLines("u", retireResult{Outcome: o})
	rec := removal.UnitRecord{State: removal.UnitRetired, KeptBy: retireKeeps(o)}
	list := unitStateLines(removal.UnitRead{Kind: removal.UnitValid, Record: &rec}, time.Now())
	for name, lines := range map[string][]string{"retire": retire, "list": list} {
		text := strings.Join(lines, "\n")
		if !strings.Contains(text, "by outside: "+job) {
			t.Errorf("%s printed %q; want the job path's evidence", name, text)
		}
		if !strings.Contains(text, "also kept by outside: loose.txt") {
			t.Errorf("%s printed %q; want the other path as a path", name, text)
		}
	}

	// What the document and the record hold is unchanged.
	if k := rec.KeptBy[0]; len(k.Paths) != 1 || k.Paths[0] != "job:notes.txt" || k.Evidence != job {
		t.Errorf("stored keep %+v; want its path and evidence as the check gave them", k)
	}
}

// A check with a job path and no evidence still prints something.
func TestKeptLines_AJobPathWithNoEvidencePrintsThePath(t *testing.T) {
	o := removalpass.UnitOutcome{Kind: removalpass.OutcomeKept, Judged: true, Checks: []removal.Check{
		{Name: removal.CheckOutside, Class: removal.KeepHeld, Paths: []string{"job:notes.txt"}},
	}}
	rec := removal.UnitRecord{State: removal.UnitRetired, KeptBy: retireKeeps(o)}
	for name, lines := range map[string][]string{
		"retire": retireLines("u", retireResult{Outcome: o}),
		"list":   unitStateLines(removal.UnitRead{Kind: removal.UnitValid, Record: &rec}, time.Now()),
	} {
		if text := strings.Join(lines, "\n"); !strings.Contains(text, "by outside: job:notes.txt") {
			t.Errorf("%s printed %q; want the path", name, text)
		}
	}
}

// The whole way through retire, with the work in a second session's directory.
func TestRetire_WorkInTheSecondSessionsJobDirectoryNamesTheSession(t *testing.T) {
	f := newRetireFixture(t, true)
	deletingClaudeRm(t, f.jobsDir)
	f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
	notes := filepath.Join(f.addSecondSession(t), "notes.txt")
	writeTestFile(t, notes, "findings\n")

	// Two sessions match the instance's name, so the target is a session id.
	out, _, err := f.run(t, passSessionID)
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if !strings.Contains(out, "kept by outside: session "+secondSessionID[:8]+"'s job directory ") || !strings.Contains(out, "job:notes.txt") {
		t.Fatalf("output %q; want the second session and the file named", out)
	}
	if !exists(notes) || len(f.fake.removed) != 0 {
		t.Fatalf("%s there: %v, claude rm %v; want everything kept", notes, exists(notes), f.fake.removed)
	}
}
