package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A helper registered for the session's instance keeps no job directory Claude
// Code left behind, in destroy as in the pass. Anything short of that does: no
// registration, one for an earlier process with the same pid, one in another
// instance, and one that can't be read.
func TestDestroyLeftJobDir_ARegisteredHelperKeepsNothing(t *testing.T) {
	started := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, c := range []struct {
		name       string
		instance   string    // the instance it is registered in, "" for none
		registered time.Time // the start time on its record
		damaged    bool      // the record's bytes changed after niwa wrote it
		kept       bool
	}{
		{"registered", "alpha", started, false, false},
		{"not registered", "", started, false, true},
		{"registered for an earlier process with its pid", "alpha", started.Add(-time.Hour), false, true},
		{"registered in another instance", "beta", started, false, true},
		{"its record unreadable", "alpha", started, true, true},
	} {
		for _, workspaceToo := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, workspace=%t", c.name, workspaceToo), func(t *testing.T) {
				root, jobDir := leftDestroySetup(t, false, workspaceToo, false)
				if c.instance != "" {
					instance := filepath.Join(root, c.instance)
					ledger := removal.NewLedgerStore(enginebase.HomeDir(), root)
					if err := removal.WritePidRecord(ledger, instance, removal.PidRecord{
						PID: 424242, Started: c.registered, Command: "server", Purpose: "test helper", WrittenAt: started,
					}); err != nil {
						t.Fatal(err)
					}
					if got := removal.ReadPidRecords(ledger, instance); len(got) != 1 {
						t.Fatalf("%s has %d registered helpers; want 1", c.instance, len(got))
					}
					if c.damaged {
						if err := os.WriteFile(filepath.Join(instance, ".niwa", removal.PidRecordName(424242)), []byte("{"), 0o600); err != nil {
							t.Fatal(err)
						}
					}
				}
				prev := removalpass.ListProcessesFunc
				removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
					return &removal.Listing{Procs: []removal.Process{{PID: 424242, Start: started, Cwd: jobDir}}}
				}
				t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
				args := []string{"alpha"}
				if workspaceToo {
					args = nil
				}

				err := runDestroy(destroyCmd, args)
				if !c.kept {
					if err != nil {
						t.Fatalf("a registered helper stopped destroy: %v", err)
					}
					assertNothingAt(t, jobDir, "destroy succeeded")
					return
				}
				if err == nil || !strings.Contains(err.Error(), "process 424242 works in it") {
					t.Fatalf("err = %v; want destroy stopped by process 424242", err)
				}
				if _, err := os.Stat(jobDir); err != nil {
					t.Errorf("the job directory is gone: %v", err)
				}
				assertInstancesExist(t, root, "alpha", "beta")
			})
		}
	}
}

// The session records can be read when destroy --workspace starts and not when
// it looks for the job directories left behind. It can't tell there is none,
// so everything stays, also when a later read finds the records again.
func TestDestroyWorkspace_StoreUnreadAtTheLeftJobDirectories(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, true, "testws")
	const other = "99999999-2222-4333-8444-555555555555"
	if err := os.Mkdir(filepath.Join(filepath.Dir(jobDir), other[:8]), 0o700); err != nil {
		t.Fatal(err)
	}
	mapNamedSession(t, root, other, filepath.Join(root, "beta"), "other-thing")
	fake.rows = []removalpass.ClaudeSessionRow{{ID: other[:8], SessionID: other}}
	// The vet of beta's session, right before the look, lists the processes.
	prev, linked := removalpass.ListProcessesFunc, false
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		if !linked {
			linked = true
			linkedRecord(t, root, ownerSID)
		}
		return &removal.Listing{}
	}
	prevAfter := afterDestroyJudgment
	afterDestroyJudgment = func(string) {
		record := filepath.Join(workspace.SessionsDir(root), ownerSID+".json")
		moved, err := os.Readlink(record)
		if err == nil {
			err = os.Rename(moved, record)
		}
		if err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { removalpass.ListProcessesFunc, afterDestroyJudgment = prev, prevAfter })

	err := runDestroy(destroyCmd, nil)
	if err == nil || removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck || !strings.Contains(err.Error(), "could not read the session store") {
		t.Fatalf("err = %v; want could-not-check naming the session store", err)
	}
	if strings.Contains(err.Error(), "once that is settled") {
		t.Fatalf("destroy stopped at its first read of the records, not at the look for job directories: %v", err)
	}
	if len(fake.removed) != 0 {
		t.Errorf("claude rm ran: %q", fake.removed)
	}
	if _, err := os.Stat(jobDir); err != nil {
		t.Errorf("the job directory is gone: %v", err)
	}
	assertInstancesExist(t, root, "alpha", "beta")
}

// The workspace root holds the last thing that leads to a job directory left
// behind. With the session records unreadable, whether there is one is
// unknown, so the root stays.
func TestRefuseRecordsLeftWithRoot_StoreUnread(t *testing.T) {
	root, _ := leftDestroySetup(t, false, true, false)
	linkedRecord(t, root, ownerSID)
	cc := newClaudeCalls(root)
	defer cc.Close()
	finisher, closeFinisher := newHandFinisher(cc, root, false)
	defer closeFinisher()

	err := refuseRecordsLeftWithRoot(context.Background(), finisher, nil, removalpass.ListClaudeSessionsFunc, "niwa destroy --workspace")
	if err == nil || removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck || !strings.Contains(err.Error(), "the workspace was kept") {
		t.Errorf("err = %v; want the workspace kept as could-not-check", err)
	}
}

// destroy --force goes on when Claude Code's sessions can't be listed. The
// session records still lead to the job directories, so a process that uses
// one stops it there as well, and so do processes that can't be listed. With
// neither, the instance goes and the job directory stays.
func TestDestroyForce_ListingUnreadStillLooksForProcesses(t *testing.T) {
	setup := func(t *testing.T) (root, jobDir string, fake *fakeClaudeSessions) {
		t.Helper()
		root, jobDir, fake = destroyVetSetup(t, true, false, "")
		fake.listErr = errors.New("claude agents: exit status 2")
		return root, jobDir, fake
	}
	kept := func(t *testing.T, root, jobDir string, fake *fakeClaudeSessions, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") {
			t.Fatalf("err = %v; want nothing destroyed", err)
		}
		if len(fake.removed) != 0 {
			t.Errorf("claude rm ran: %q", fake.removed)
		}
		if _, err := os.Stat(jobDir); err != nil {
			t.Errorf("the job directory is gone: %v", err)
		}
		assertInstancesExist(t, root, "alpha", "beta")
		if !mappingExists(t, root, ownerSID) {
			t.Error("the session's mapping is gone")
		}
	}
	for _, k := range jobDirKeeps {
		t.Run(k.name, func(t *testing.T) {
			root, jobDir, fake := setup(t)
			listProcessesBy(t, func(int) *removal.Listing { return k.listing(jobDir) })
			err := runDestroy(destroyCmd, []string{"alpha"})
			kept(t, root, jobDir, fake, err)
			assertSaysWhatToDo(t, err.Error(), jobDir, k.want)
			want := clidoc.AnswerHeld
			if k.name == "processes that can't be listed" {
				want = clidoc.AnswerCouldNotCheck
			}
			if got := removalpass.RefusalAnswerOf(err); got != want {
				t.Errorf("answer = %q, want %q", got, want)
			}
		})
	}
	t.Run("a jobs root that can't be read", func(t *testing.T) {
		root, jobDir, fake := setup(t)
		listProcessesBy(t, func(int) *removal.Listing { return &removal.Listing{} })
		jobs := filepath.Dir(jobDir)
		moved := jobs + "-moved"
		if err := os.Rename(jobs, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(jobs, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		err := runDestroy(destroyCmd, []string{"alpha"})
		kept(t, root, filepath.Join(moved, filepath.Base(jobDir)), fake, err)
		if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerCouldNotCheck {
			t.Errorf("answer = %q, want could-not-check", got)
		}
	})
	t.Run("a process elsewhere", func(t *testing.T) {
		root, jobDir, _ := setup(t)
		listProcessesBy(t, func(int) *removal.Listing { return jobDirProcess(t.TempDir()) })
		if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
			t.Fatalf("destroy --force: %v", err)
		}
		assertNothingAt(t, filepath.Join(root, "alpha"), "destroy --force succeeded")
		if _, err := os.Stat(jobDir); err != nil {
			t.Errorf("the job directory is gone: %v", err)
		}
	})
}
