package cli

import (
	"context"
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

// A registered helper keeps no job directory Claude Code left behind, in
// destroy as in the pass. The same process unregistered does.
func TestDestroyLeftJobDir_ARegisteredHelperKeepsNothing(t *testing.T) {
	for _, workspaceToo := range []bool{false, true} {
		for _, registered := range []bool{true, false} {
			t.Run(fmt.Sprintf("workspace=%t, registered=%t", workspaceToo, registered), func(t *testing.T) {
				root, jobDir := leftDestroySetup(t, false, workspaceToo, false)
				started := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
				if registered {
					if err := removal.WritePidRecord(removal.NewLedgerStore(enginebase.HomeDir(), root), filepath.Join(root, "alpha"), removal.PidRecord{
						PID: 424242, Started: started, Command: "server", Purpose: "test helper", WrittenAt: started,
					}); err != nil {
						t.Fatal(err)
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
				if registered {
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
