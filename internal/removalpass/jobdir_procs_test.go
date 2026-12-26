package removalpass

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The last look for a process finds the job directory again. When it can't
// tell where that is any more, a process may still use it, so the session
// stays; a directory that's gone has no process to look for.
func TestVetProcessesJobDir_KeepsWhenTheDirectoryCannotBeTold(t *testing.T) {
	prev := ListProcessesFunc
	ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return &removal.Listing{} }
	t.Cleanup(func() { ListProcessesFunc = prev })
	const id = "11111111-2222-4333-8444-555555555555"

	root := filepath.Join(t.TempDir(), "jobs")
	err := (&ClaudeCalls{JobsRoot: root}).vetProcesses(context.Background(), id)
	if err == nil {
		t.Fatal("a jobs root that can't be listed let the session go")
	}
	if !removal.VetInUse(err) || removal.VetClass(err) != removal.KeepCouldNotCheck {
		t.Errorf("the refusal isn't a process check that couldn't run: %v", err)
	}
	if !strings.Contains(err.Error(), root) || !strings.Contains(err.Error(), "whether a process uses it is unknown") {
		t.Errorf("the refusal doesn't say what couldn't be told: %v", err)
	}

	if err := (&ClaudeCalls{JobsRoot: t.TempDir()}).vetProcesses(context.Background(), id); err != nil {
		t.Errorf("a session with no job directory was refused: %v", err)
	}
}

// The last look reads the instance's registered helpers itself: a helper keeps
// nothing, and the same process unregistered, or a later one with its pid,
// keeps the session. So does a session record that can't be read, since it says
// which instance's helpers to read.
func TestVetProcessesJobDir_ARegisteredHelperKeepsNothing(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	started := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, c := range []struct {
		name       string
		registered time.Time // the record's start time, zero for no record
		unread     bool      // the session record can't be read
		kept       bool
	}{
		{"registered", started, false, false},
		{"not registered", time.Time{}, false, true},
		{"registered for an earlier process with its pid", started.Add(-time.Hour), false, true},
		{"registered, the session record unreadable", started, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			home, root, jobs := filepath.Join(base, "home"), filepath.Join(base, "ws"), filepath.Join(base, "jobs")
			instance, jobDir := filepath.Join(root, "ws-1"), filepath.Join(jobs, id[:8])
			for _, dir := range []string{home, instance, jobDir} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("HOME", home)
			// The ledger is bound to the instance's own state file.
			if err := workspace.SaveState(instance, &workspace.InstanceState{InstanceName: "ws-1", Root: instance, Created: started}); err != nil {
				t.Fatal(err)
			}
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: id, InstancePath: instance}); err != nil {
				t.Fatal(err)
			}
			if !c.registered.IsZero() {
				if err := removal.WritePidRecord(removal.NewLedgerStore(home, root), instance, removal.PidRecord{
					PID: 424242, Started: c.registered, Command: "server", Purpose: "test helper", WrittenAt: started,
				}); err != nil {
					t.Fatal(err)
				}
			}
			if c.unread {
				linkRecordAway(t, root, id)
			}
			prev := ListProcessesFunc
			ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 424242, Start: started, Cwd: jobDir}}}
			}
			t.Cleanup(func() { ListProcessesFunc = prev })

			err = (&ClaudeCalls{Root: root, JobsRoot: jobs}).vetProcesses(context.Background(), id)
			if !c.kept {
				if err != nil {
					t.Fatalf("a registered helper kept the session: %v", err)
				}
				return
			}
			if !removal.VetInUse(err) || !strings.Contains(err.Error(), "process 424242 works in it") {
				t.Fatalf("err = %v; want the session kept for process 424242", err)
			}
		})
	}
}
