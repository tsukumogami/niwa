package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// keepFiles writes a keep record for the unit that names the files at paths,
// which are there, with their real hashes.
func (f markedPass) keepFiles(t *testing.T, paths ...string) {
	t.Helper()
	var files []map[string]any
	for _, p := range paths {
		content, err := os.ReadFile(f.namedPath(p))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, map[string]any{"path": p, "sha256": keptSum(string(content)), "bytes": len(content)})
	}
	at := time.Now().Add(-time.Hour).UTC()
	rec, err := json.Marshal(map[string]any{
		"schema": removal.KeepSchema, "instance": "test-ws-pass", "owner": "dana", "reason": "results",
		"written": at.Format(time.DateOnly), "written_at": at.Format(time.RFC3339), "protects": []string{removal.ProtectsFiles},
		"files": files,
	})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(f.inst, removal.KeepRecordPath), string(rec))
}

// A keep record that names niwa's own file, or Claude Code's, keeps the unit
// with nothing moved, whatever the removal would have done next: the instance
// and the session keep their state, so both are still listed. Correcting the
// record the way the reason says is enough for the next pass to finish: the
// entry taken out when the record names another file, which is then kept, or
// the record deleted when it names no other.
func TestKeepRecord_NamingOwnFilesKeepsTheUnit(t *testing.T) {
	type unit struct {
		path, lifecycle string
		alone           bool
	}
	units := []unit{
		{"job:state.json", workspace.LifecycleReady, false},
		{".niwa/instance.json", workspace.LifecycleReady, false},
		{".niwa/instance.json", workspace.LifecycleRemoving, false},
		{".niwa/instance.json", workspace.LifecycleRemoving, true},
	}
	for _, p := range ownFileSpellings {
		units = append(units, unit{p, workspace.LifecycleRemoving, false})
	}
	for _, u := range units {
		name := spellingName(u.path) + " " + u.lifecycle
		if u.alone {
			name += " alone"
		}
		t.Run(name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			f.opensOwnFile(t, u.path)
			if u.lifecycle == workspace.LifecycleRemoving {
				if _, err := workspace.MarkRemoving(f.inst); err != nil {
					t.Fatal(err)
				}
			}
			const results = "a,b\n"
			if u.alone {
				f.keepFiles(t, u.path)
			} else {
				writeTestFile(t, filepath.Join(f.inst, "results.csv"), results)
				f.keepFiles(t, "results.csv", u.path)
			}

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
			for _, want := range []string{u.path, "take its entry out of .niwa/keep.json, or delete that record if it names no other file"} {
				if !strings.Contains(f.stderr.String(), want) {
					t.Errorf("the reason doesn't say %s:\n%s", want, f.stderr.String())
				}
			}
			if st, err := workspace.LoadState(f.inst); err != nil || st.EffectiveLifecycle() != u.lifecycle {
				t.Errorf("the marker reads %q %v, want %s as before", st.EffectiveLifecycle(), err, u.lifecycle)
			}
			if dirs, _ := filepath.Glob(filepath.Join(removalpass.WorkspaceKeptSet(f.root, nil, "test").Dir, "test-ws-pass", "*")); len(dirs) != 0 {
				t.Errorf("the kept set holds %q", dirs)
			}

			want := 1
			if u.alone {
				want = 0
				if err := os.Remove(filepath.Join(f.inst, removal.KeepRecordPath)); err != nil {
					t.Fatal(err)
				}
			} else {
				f.keepFiles(t, "results.csv")
			}
			f.fake.rmOut, f.fake.rmErr = "", nil
			f.stderr.Reset()
			if res := f.run(t); res.Reaped != 1 || exists(f.inst) {
				t.Fatalf("reaped %d after the record was corrected, want 1\n%s", res.Reaped, f.stderr.String())
			}
			if copies := filesHolding(t, results, f.home); len(copies) != want {
				t.Errorf("copies of the file the corrected record names: %q, want %d", copies, want)
			}
		})
	}
}

// A file in a worktree under .niwa/worktrees isn't one of niwa's own: a
// record can name it, and it's kept while the unit goes. Git ignores this
// one, since a worktree with an untracked file keeps the unit on its own.
func TestKeepRecord_NamingAFileInAWorktreeKeepsIt(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	const rel, results = ".niwa/worktrees/app-1/results.csv", "a,b\n"
	writeTestFile(t, filepath.Join(f.clone, ".git", "info", "exclude"), "results.csv\n")
	passGit(t, f.clone, "worktree", "add", "-q", filepath.Join(f.inst, ".niwa", "worktrees", "app-1"), "-b", "app-1", "origin/main")
	passGit(t, f.clone, "push", "-q", "origin", "app-1")
	writeTestFile(t, filepath.Join(f.inst, filepath.FromSlash(rel)), results)
	f.keepFiles(t, rel)
	if res := f.run(t); res.Reaped != 1 || exists(f.inst) {
		t.Fatalf("reaped %d, want 1\n%s", res.Reaped, f.stderr.String())
	}
	copies := filesHolding(t, results, f.home)
	if len(copies) != 1 || !strings.HasSuffix(copies[0], "/files/"+rel) {
		t.Errorf("copies of the worktree's file: %q, want one in the kept set", copies)
	}
}

// An instance whose marker an earlier niwa moved into the kept set isn't
// listed, so no pass acts on it. Copying the marker back and correcting the
// record is enough for the next pass to finish it.
func TestKeepRecord_AMarkerMovedEarlierCanBeCopiedBack(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	if _, err := workspace.MarkRemoving(f.inst); err != nil {
		t.Fatal(err)
	}
	f.keepFiles(t, ".niwa/instance.json")
	marker := f.namedPath(".niwa/instance.json")
	content, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if res := f.run(t); res.Reaped != 0 || !exists(f.inst) {
		t.Fatalf("reaped %d with no marker, want the directory left\n%s", res.Reaped, f.stderr.String())
	}

	writeTestFile(t, marker, string(content))
	if err := os.Remove(filepath.Join(f.inst, removal.KeepRecordPath)); err != nil {
		t.Fatal(err)
	}
	f.stderr.Reset()
	if res := f.run(t); res.Reaped != 1 || exists(f.inst) {
		t.Fatalf("reaped %d after the marker was copied back, want 1\n%s", res.Reaped, f.stderr.String())
	}
}

// A move killed after its first file leaves that file in an entry that lists
// both, and the instance marked as being removed. The next pass moves the
// second file and finishes: the first one's path isn't there any more, which
// is no reason to refuse the record.
func TestKeepRecord_AMoveKilledPartWayIsFinished(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	contents := map[string]string{"first.csv": "1\n", "second.csv": "2\n"}
	var files []removal.KeepFile
	for p, c := range contents {
		writeTestFile(t, filepath.Join(f.inst, p), c)
		files = append(files, removal.KeepFile{Path: p, SHA256: keptSum(c)})
	}
	f.keepFiles(t, "first.csv", "second.csv")
	if _, err := workspace.MarkRemoving(f.inst); err != nil {
		t.Fatal(err)
	}
	created, err := removal.InstanceCreated(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := removalpass.WorkspaceKeptSet(f.root, nil, "test").Move(context.Background(), removal.KeptMove{
		Base: removal.Base{Instance: f.inst}, Instance: filepath.Base(f.inst), Created: created,
		Files: files, Now: time.Now().Add(-time.Hour), Window: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(entry, "files", "second.csv"), filepath.Join(f.inst, "second.csv")); err != nil {
		t.Fatal(err)
	}

	if res := f.run(t); res.Reaped != 1 || exists(f.inst) {
		t.Fatalf("reaped %d, want 1\n%s", res.Reaped, f.stderr.String())
	}
	for p, c := range contents {
		if copies := filesHolding(t, c, f.home); len(copies) != 1 {
			t.Errorf("copies of %s: %q, want one", p, copies)
		}
	}
}
