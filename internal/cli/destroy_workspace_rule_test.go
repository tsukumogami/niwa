package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// niwa destroy --workspace goes through the same scan and order as an
// unforced single-instance destroy: the walk and the configuration check on
// every instance before the scan's first git call, a flagged key listed with
// the rest of the findings, and, after the confirmation and the job
// directory vet, every worktree's configuration re-check and fresh status
// before the first removal, then each worktree removed through the
// no-follow walk before any claude rm or instance directory removal.
//
// Every repository, driver and marker file here is under t.TempDir().

// A flagged repository is never run, and it keeps the whole workspace: the
// refusal names the key, with or without --confirm and a terminal, and nothing
// is removed. (It used to be listed and let go by the typed workspace name.)
func TestDestroyWorkspaceRule_AFlaggedRepositoryIsRefusedAndNeverRuns(t *testing.T) {
	for _, tc := range []struct {
		name    string
		confirm string
	}{
		{"with --confirm", "testws"},
		{"without a terminal", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, clone := destroyScanInstance(t, nil)
			marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
			passGit(t, clone, "config", "core.fsmonitor", markerScript(t, marker))
			log := destroyGitWrapper(t, "")
			setDestroyFlags(t, false, true, tc.confirm)
			stderr := quietDestroyCmd()

			err := runDestroy(destroyCmd, nil)
			assertNoMarker(t, marker)
			assertOnlyConfigReads(t, log, clone)
			if err == nil || !strings.Contains(err.Error(), "core.fsmonitor") || !strings.Contains(err.Error(), "nothing was destroyed") {
				t.Fatalf("destroy --workspace = %v\nstderr:\n%s; want a refusal naming core.fsmonitor", err, stderr.String())
			}
			assertInstancesExist(t, root, "alpha")
			if _, err := os.Stat(filepath.Join(root, ".niwa", "workspace.toml")); err != nil {
				t.Errorf("the workspace root was touched: %v", err)
			}
		})
	}
}

func TestDestroyWorkspaceRule_AChangeAtTheFreshStatusStopsBeforeAnyWorktreeGoes(t *testing.T) {
	root, _, wt := destroyWorktreeInstance(t)
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, false, true, "testws")
	// The fourth status in the worktree is the fresh one: the scan reads the
	// first, and the removal rule the second and, looking again, the third.
	log := destroyGitWrapperAt(t, "alpha/wt", 4)
	var removed []string
	var calls []int
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = countingRemover{log: log, removed: &removed, calls: &calls}
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })

	err := runDestroy(destroyCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "destroy stopped before worktree wt was removed") || !strings.Contains(err.Error(), "wt/late.txt") {
		t.Fatalf("destroy --workspace = %v; want it stopped before wt with wt/late.txt named", err)
	}
	if len(removed) != 0 {
		t.Errorf("worktrees removed %q; want none once the fresh status showed a change", removed)
	}
	if _, err := os.Stat(filepath.Join(wt, "late.txt")); err != nil {
		t.Errorf("the worktree lost the file its fresh status found: %v", err)
	}
	assertInstancesExist(t, root, "alpha")
}

// The workspace scenario: an instance holding a clean niwa worktree and a
// stopped session. The worktree goes by the walk before the session, the
// claude rm finds the worktree path gone, and no session is left listed.
func TestDestroyWorkspaceRule_TheWorktreeGoesByTheWalkBeforeClaudeRm(t *testing.T) {
	vetHome(t, ownerSID[:8])
	root, _, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	mapNamedSession(t, root, ownerSID, inst, "fix-thing")
	fake := &listingFake{rows: []removalpass.ClaudeSessionRow{{ID: ownerSID[:8], SessionID: ownerSID}}}
	installListingFake(t, fake)
	var atRm []string
	remove := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		if _, err := os.Lstat(wt); err == nil {
			atRm = append(atRm, id+": worktree present")
		} else {
			atRm = append(atRm, id+": worktree gone")
		}
		return remove(ctx, id)
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = remove })
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, false, true, "testws")
	log := gitCallLog(t)
	var order []string
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = orderedRemover{order: &order, fake: fake}
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })

	if err := runDestroy(destroyCmd, nil); err != nil {
		t.Fatalf("destroy --workspace --confirm testws: %v", err)
	}
	if len(order) != 1 || order[0] != wt+" before 0 sessions removed" {
		t.Errorf("worktree removals %q; want %s removed by the walk before any session", order, wt)
	}
	if len(atRm) != 1 || atRm[0] != ownerSID[:8]+": worktree gone" {
		t.Errorf("claude rm calls %q; want one, with the worktree path already gone", atRm)
	}
	for _, r := range fake.listing() {
		if r.SessionID == ownerSID {
			t.Errorf("the listing still shows the instance's session %s", r.ID)
		}
	}
	if _, err := os.Lstat(inst); !os.IsNotExist(err) {
		t.Errorf("the instance is still there: %v", err)
	}
	assertNoWorktreeRemoval(t, log, false)
}

// seedStdin makes os.Stdin read the given text and reports a terminal, as a
// person typing at the confirmation prompt would.
func seedStdin(t *testing.T, tty bool, text string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatalf("writing the seeded stdin: %v", err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("opening the seeded stdin: %v", err)
	}
	prevIn, prevTTY := os.Stdin, IsStdinTTY
	os.Stdin = f
	IsStdinTTY = func() bool { return tty }
	t.Cleanup(func() {
		os.Stdin, IsStdinTTY = prevIn, prevTTY
		f.Close()
	})
}

// With every instance and directory clean and no --confirm, a workspace
// destroy at a terminal still asks for the workspace name: the right name
// removes the root, a wrong one removes nothing.
func TestDestroyWorkspaceRule_ACleanRootAtATerminalAsksForTheWorkspaceName(t *testing.T) {
	for _, tc := range []struct {
		name       string
		typed      string
		wantRemove bool
	}{
		{"the right name removes the root", "testws\n", true},
		{"a wrong name removes nothing", "other\n", false},
		{"no answer removes nothing", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := destroyScanInstance(t, nil)
			setDestroyFlags(t, false, true, "")
			stderr := quietDestroyCmd()
			seedStdin(t, true, tc.typed)

			err := runDestroy(destroyCmd, nil)
			if !strings.Contains(stderr.String(), `Type "testws" to confirm deletion`) {
				t.Errorf("the confirmation prompt was never shown:\n%s", stderr.String())
			}
			_, statErr := os.Lstat(root)
			if tc.wantRemove {
				if err != nil {
					t.Fatalf("destroy --workspace after the name was typed: %v\n%s", err, stderr.String())
				}
				if !os.IsNotExist(statErr) {
					t.Errorf("the workspace root is still there after its name was typed: %v", statErr)
				}
				return
			}
			if err == nil {
				t.Errorf("destroy --workspace went ahead without the right name\n%s", stderr.String())
			}
			if statErr != nil {
				t.Errorf("the workspace root was removed without the right name: %v", statErr)
			}
			assertInstancesExist(t, root, "alpha")
		})
	}
}

// Without a terminal and without --confirm a clean root is kept, and the
// error says how to confirm.
func TestDestroyWorkspaceRule_ACleanRootWithoutATerminalOrConfirmIsKept(t *testing.T) {
	root, _ := destroyScanInstance(t, nil)
	setDestroyFlags(t, false, true, "")
	stderr := quietDestroyCmd()
	// Even a typed name must not be read when stdin isn't a terminal.
	seedStdin(t, false, "testws\n")

	err := runDestroy(destroyCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "not a terminal") || !strings.Contains(err.Error(), "--confirm testws") {
		t.Fatalf("destroy --workspace = %v; want it aborted because stdin isn't a terminal, naming --confirm testws\n%s", err, stderr.String())
	}
	if strings.Contains(stderr.String(), "to confirm deletion") {
		t.Errorf("a prompt was shown without a terminal:\n%s", stderr.String())
	}
	if _, err := os.Lstat(root); err != nil {
		t.Errorf("the workspace root was removed: %v", err)
	}
	assertInstancesExist(t, root, "alpha")
}
