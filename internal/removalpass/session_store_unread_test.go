package removalpass

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// linkRecordAway replaces sessionID's record under root by a link to a copy
// outside .niwa, which no read of the session records follows.
func linkRecordAway(t *testing.T, root, sessionID string) {
	t.Helper()
	record := filepath.Join(workspace.SessionsDir(root), sessionID+".json")
	moved := filepath.Join(t.TempDir(), "record.json")
	if err := os.Rename(record, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, record); err != nil {
		t.Fatal(err)
	}
}

// leftJobDirFixture is a workspace with one instance, whose session Claude
// Code no longer lists and left a job directory of.
func leftJobDirFixture(t *testing.T) (f *JobDirFinisher, instance, jobDir, id string) {
	t.Helper()
	id = "11111111-2222-4333-8444-555555555555"
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, root, jobs := filepath.Join(base, "home"), filepath.Join(base, "ws"), filepath.Join(base, "jobs")
	instance, jobDir = filepath.Join(root, "ws-1"), filepath.Join(jobs, id[:8])
	for _, dir := range []string{home, instance, jobDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: id, InstancePath: instance}); err != nil {
		t.Fatal(err)
	}
	prevSessions, prevProcesses := ListClaudeSessionsFunc, ListProcessesFunc
	ListClaudeSessionsFunc = func(context.Context) ([]ClaudeSessionRow, error) { return nil, nil }
	ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return &removal.Listing{} }
	t.Cleanup(func() { ListClaudeSessionsFunc, ListProcessesFunc = prevSessions, prevProcesses })
	return &JobDirFinisher{Calls: &ClaudeCalls{Root: root, JobsRoot: jobs, Home: home}, WorkspaceRoot: root}, instance, jobDir, id
}

// A job directory is the session's own only when no other session record could
// name it. With the records unreadable that is unknown, so it stays.
func TestJobDirProof_UnreadableSessionRecordsKeepIt(t *testing.T) {
	f, _, jobDir, id := leftJobDirFixture(t)
	if kept := f.proof(context.Background(), MappedSessionRow(id), jobDir); kept != nil {
		t.Fatalf("with every record readable: %v", kept)
	}
	linkRecordAway(t, f.WorkspaceRoot, id)
	kept := f.proof(context.Background(), MappedSessionRow(id), jobDir)
	if kept == nil {
		t.Fatal("unreadable session records let the job directory go")
	}
	if kept.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(kept.Reason, "the session records can't be read") {
		t.Errorf("kept with %s: %s; want could-not-check naming the session records", kept.Answer, kept.Reason)
	}
}

// One damaged record doesn't hold up a workspace, but one whose file name could
// name the job directory does keep that directory.
func TestJobDirProof_ADamagedRecordThatCouldNameItKeepsIt(t *testing.T) {
	for name, c := range map[string]struct {
		file string
		kept bool
	}{
		"could name it": {"11111111-9999-4333-8444-555555555555.json", true},
		"names another": {"77777777-9999-4333-8444-555555555555.json", false},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, jobDir, id := leftJobDirFixture(t)
			if err := os.WriteFile(filepath.Join(workspace.SessionsDir(f.WorkspaceRoot), c.file), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			kept := f.proof(context.Background(), MappedSessionRow(id), jobDir)
			if !c.kept {
				if kept != nil {
					t.Fatalf("a record that can't name it kept the job directory: %v", kept)
				}
				return
			}
			if kept == nil {
				t.Fatal("a damaged record that could name it let the job directory go")
			}
			if kept.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(kept.Reason, "a session record that could name it can't be read") {
				t.Errorf("kept with %s: %s; want could-not-check naming the record", kept.Answer, kept.Reason)
			}
		})
	}
}

// The pass finds the job directories left behind through the session records.
// With them unreadable it can't tell there is none, so the unit stays.
func TestLeftJobDirs_UnreadableSessionRecordsKeepTheUnit(t *testing.T) {
	f, instance, _, id := leftJobDirFixture(t)
	a := &PassActor{Ctx: context.Background(), Root: f.WorkspaceRoot}
	linkRecordAway(t, f.WorkspaceRoot, id)
	left, why := a.leftJobDirs(PassUnit{ReapTarget: ReapTarget{SessionID: id, InstancePath: instance}}, removal.Unit{}, f)
	if len(left) != 0 || why.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(why.Reason, "whether a job directory was left behind is unknown") {
		t.Errorf("got %v and %+v; want the unit kept as could-not-check", left, why)
	}
}
