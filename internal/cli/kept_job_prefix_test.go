package cli

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// filesHolding lists every regular file under dirs whose content is content.
func filesHolding(t *testing.T, content string, dirs ...string) []string {
	t.Helper()
	var out []string
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if string(b) == content {
				out = append(out, p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// A keep record's "job:x" names the file x in the unit's job directory. A
// file in the instance whose own name is "job:x" is another file, which
// nothing names, so a pass must not remove it without a copy.
func TestPass_AnInstanceFileNamedLikeAJobPathIsNotTheKeepRecords(t *testing.T) {
	const jobContent, instContent = "the job directory's file\n", "the instance's own file\n"
	f, _ := swapPassUnit(t)
	job := passJobDir(t, f)
	named := filepath.Join(job, "x")
	writeTestFile(t, named, jobContent)
	own := filepath.Join(f.inst, "job:x")
	writeTestFile(t, own, instContent)

	at := time.Now().Add(-time.Hour).UTC()
	rec, err := json.Marshal(map[string]any{
		"schema":     removal.KeepSchema,
		"instance":   filepath.Base(f.inst),
		"owner":      "dana",
		"reason":     "results",
		"written":    at.Format(time.DateOnly),
		"written_at": at.Format(time.RFC3339),
		"protects":   []string{removal.ProtectsFiles},
		"files":      []map[string]any{{"path": "job:x", "sha256": keptSum(jobContent), "bytes": len(jobContent)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(f.inst, removal.KeepRecordPath), string(rec))

	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	places := []string{filepath.Dir(f.root), enginebase.HomeDir()}
	t.Logf("reaped %d, removed %v, kept %+v", res.Reaped, *removed, res.Kept)
	t.Logf("instance still there: %v", exists(f.inst))
	t.Logf("copies of the job directory's file: %v", filesHolding(t, jobContent, places...))
	copies := filesHolding(t, instContent, places...)
	t.Logf("copies of the instance's file: %v", copies)
	if len(copies) == 0 {
		t.Errorf("the pass deleted %s and left no copy of it under %v", own, places)
	}
	if res.Reaped != 0 || !exists(own) {
		t.Errorf("reaped %d, %s there: %v; want the unit kept on a file nothing names", res.Reaped, own, exists(own))
	}
	if !exists(named) {
		t.Errorf("%s is gone; want the file the keep record names left in place with the unit", named)
	}
}
