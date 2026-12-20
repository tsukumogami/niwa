package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// keepFile writes a keep record for the unit that names the file at p, which
// is there, with its real hash.
func (f markedPass) keepFile(t *testing.T, p string) {
	t.Helper()
	content, err := os.ReadFile(f.namedPath(p))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour).UTC()
	rec, err := json.Marshal(map[string]any{
		"schema": removal.KeepSchema, "instance": "test-ws-pass", "owner": "dana", "reason": "results",
		"written": at.Format(time.DateOnly), "written_at": at.Format(time.RFC3339), "protects": []string{removal.ProtectsFiles},
		"files": []map[string]any{{"path": p, "sha256": keptSum(string(content)), "bytes": len(content)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(f.inst, removal.KeepRecordPath), string(rec))
}

// A keep record that names niwa's own file, or Claude Code's, keeps the unit
// with nothing moved, whatever the removal would have done next: the instance
// and the session keep their state, so both are still listed. Correcting the
// record is enough for the next pass to finish, with the file it names kept.
func TestKeepRecord_NamingOwnFilesKeepsTheUnit(t *testing.T) {
	type unit struct{ path, lifecycle string }
	units := []unit{
		{"job:state.json", workspace.LifecycleReady},
		{".niwa/instance.json", workspace.LifecycleReady},
		{".niwa/instance.json", workspace.LifecycleRemoving},
	}
	for _, p := range ownFileSpellings {
		units = append(units, unit{p, workspace.LifecycleRemoving})
	}
	for _, u := range units {
		t.Run(spellingName(u.path)+" "+u.lifecycle, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			f.opensOwnFile(t, u.path)
			if u.lifecycle == workspace.LifecycleRemoving {
				if _, err := workspace.MarkRemoving(f.inst); err != nil {
					t.Fatal(err)
				}
			}
			f.keepFile(t, u.path)

			// What claude rm does when it keeps the entry: it exits 1 and
			// leaves the job directory.
			f.fake.rmOut = "kept " + passSessionID[:8] + " \u2014 its worktree is still at \u201c/w/.niwa/worktrees/app-1\u201d\n"
			f.fake.rmErr = errors.New("claude rm: exit status 1")
			res := f.run(t)
			if !removal.SessionListed(f.jobsDir, passSessionID) {
				t.Errorf("job:state.json was moved out of the job directory: the session then reads as not listed")
			}
			if listed, err := workspace.EnumerateInstances(f.root); err != nil || len(listed) != 1 || filepath.Base(listed[0]) != "test-ws-pass" {
				t.Errorf("the instance is no longer listed: %q %v", listed, err)
			}
			f.kept(t, res, "the keep record names")
			if !strings.Contains(f.stderr.String(), u.path) {
				t.Errorf("the reason doesn't name %s:\n%s", u.path, f.stderr.String())
			}
			if st, err := workspace.LoadState(f.inst); err != nil || st.EffectiveLifecycle() != u.lifecycle {
				t.Errorf("the marker reads %q %v, want %s as before", st.EffectiveLifecycle(), err, u.lifecycle)
			}
			if dirs, _ := filepath.Glob(filepath.Join(workspaceKeptSet(f.root, nil, "test").Dir, "test-ws-pass", "*")); len(dirs) != 0 {
				t.Errorf("the kept set holds %q", dirs)
			}

			const results = "a,b\n"
			writeTestFile(t, filepath.Join(f.inst, "results.csv"), results)
			f.keepFile(t, "results.csv")
			f.fake.rmOut, f.fake.rmErr = "", nil
			f.stderr.Reset()
			if res := f.run(t); res.Reaped != 1 || exists(f.inst) {
				t.Fatalf("reaped %d after the record was corrected, want 1\n%s", res.Reaped, f.stderr.String())
			}
			if copies := filesHolding(t, results, f.home); len(copies) != 1 {
				t.Errorf("copies of the file the corrected record names: %q, want one", copies)
			}
		})
	}
}
