package cli

import (
	"github.com/tsukumogami/niwa/internal/enginebase"
	"path/filepath"
	"testing"
)

// A discard of "job:x" is of the file x in the session's job directory. A
// file in the instance whose own name is "job:x" is another file, which the
// person didn't confirm, so a pass keeps the unit for it and takes neither.
func TestDiscard_AnInstanceFileNamedLikeAJobPathKeepsTheUnit(t *testing.T) {
	const jobContent, instContent = "the job directory's file\n", "the instance's own file\n"
	f := newDiscardCmdFixture(t)
	inJob := filepath.Join(f.jobsDir, passSessionID[:8], "x")
	writeTestFile(t, inJob, jobContent)
	own := filepath.Join(f.inst, "job:x")
	writeTestFile(t, own, instContent)

	withTerminal("abcd2345\n")
	if _, err := f.discard(t, "test-ws-pass", "job:x", "bench"); err != nil {
		t.Fatal(err)
	}
	res := f.markedPass.run(t)
	if copies := filesHolding(t, instContent, filepath.Dir(f.root), enginebase.HomeDir()); len(copies) == 0 {
		t.Errorf("the pass deleted %s and left no copy of it", own)
	}
	f.kept(t, res, "job:x")
	if !exists(own) || !exists(inJob) {
		t.Errorf("instance file there %v, job file there %v; want both left in place", exists(own), exists(inJob))
	}
}
