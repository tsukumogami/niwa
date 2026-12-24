package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Work that arrives while destroy --workspace is already removing things: in a
// linked worktree, outside every repository, or from an on-reap command.

// A linked worktree goes long before its instance does, and a commit on its
// detached HEAD is in no log but its own.
func TestDestroyWorkspace_WorkWhileTheFirstWorktreeGoesKeepsTheRest(t *testing.T) {
	inWorktree := func(name string) string { return filepath.Join("beta", "wtb", name) }
	for _, tc := range []struct {
		name string
		// logs is false for clones that keep no log of HEAD.
		logs bool
		work func(t *testing.T, root, clone, wt string)
		want string
		// left is a file the work leaves, which must still be there.
		left string
	}{
		{name: "nothing done", logs: true},
		{name: "nothing done in clones with no logs"},
		{name: "a commit on the worktree's detached HEAD", logs: true, want: "worktree wtb in app",
			left: inWorktree("work.txt"),
			work: func(t *testing.T, _, _, wt string) {
				passGit(t, wt, "checkout", "-q", "--detach")
				commitUnpushed(t, wt)
			}},
		{name: "a commit left behind in the worktree", logs: true, want: "git's log worktrees/wtb/logs/HEAD",
			left: inWorktree("README"),
			work: func(t *testing.T, _, _, wt string) {
				passGit(t, wt, "checkout", "-q", "--detach")
				commitUnpushed(t, wt)
				passGit(t, wt, "checkout", "-q", "wtb-branch")
			}},
		{name: "a commit in a clone with no logs", want: "wtb",
			left: inWorktree("work.txt"),
			work: func(t *testing.T, _, _, wt string) {
				passGit(t, wt, "checkout", "-q", "--detach")
				commitUnpushed(t, wt)
			}},
		{name: "an uncommitted file in the worktree", logs: true, want: "wtb/late.txt",
			left: inWorktree("late.txt"),
			work: func(t *testing.T, _, _, wt string) { writeTestFile(t, filepath.Join(wt, "late.txt"), "mine\n") }},
		{name: "a file outside every repository", logs: true, want: "notes.txt (new)",
			left: filepath.Join("beta", "notes.txt"),
			work: func(t *testing.T, root, _, _ string) {
				writeTestFile(t, filepath.Join(root, "beta", "notes.txt"), "mine\n")
			}},
		{name: "a new clone", logs: true, want: "late (new)",
			left: filepath.Join("beta", "late", "work.txt"),
			work: func(t *testing.T, root, clone, _ string) {
				late := filepath.Join(root, "beta", "late")
				passGit(t, root, "clone", "-q", strings.TrimSpace(passGitOut(t, clone, "remote", "get-url", "origin")), late)
				commitUnpushed(t, late)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lockTestHome(t)
			root := destroyTestSetup(t, []string{"alpha", "beta"})
			alpha, _ := workspaceRuledWorktreeInstance(t, root, "alpha", "wt")
			clone, wt := workspaceRuledWorktreeInstance(t, root, "beta", "wtb")
			if !tc.logs {
				for _, c := range []string{alpha, clone} {
					passGit(t, c, "config", "core.logAllRefUpdates", "false")
					for _, dir := range []string{"logs", "worktrees/wt/logs", "worktrees/wtb/logs"} {
						if err := os.RemoveAll(filepath.Join(c, ".git", dir)); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			left := 1
			prev := removalpass.WorktreeRemover
			removalpass.WorktreeRemover = afterWorktrees{left: &left, then: func() {
				if tc.work != nil {
					tc.work(t, root, clone, wt)
				}
			}}
			t.Cleanup(func() { removalpass.WorktreeRemover = prev })

			err, stderr := runWorkspaceDestroy(t, root)
			if tc.work == nil {
				if _, statErr := os.Lstat(root); err != nil || !os.IsNotExist(statErr) {
					t.Fatalf("destroy --workspace = %v; want the workspace gone\n%s", err, stderr)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "clean worktrees may be gone") {
				t.Fatalf("destroy --workspace = %v; want a refusal naming %q and what may be gone\n%s", err, tc.want, stderr)
			}
			assertInstancesExist(t, root, "alpha", "beta")
			if _, err := os.Lstat(filepath.Join(root, tc.left)); err != nil {
				t.Errorf("the work is gone: %v", err)
			}
		})
	}
}

// What the rule judges outside the repositories is compared again too, before
// anything goes.
func TestDestroyWorkspace_AFileAfterTheSecondLookKeepsEverything(t *testing.T) {
	for _, tc := range []struct {
		name string
		work func(t *testing.T, root, held string)
		want string
	}{
		{"a new file in an instance", func(t *testing.T, root, _ string) {
			writeTestFile(t, filepath.Join(root, "alpha", "notes.txt"), "mine\n")
		}, "notes.txt (new)"},
		{"a file rewritten in an unlisted directory", func(t *testing.T, _, held string) {
			writeTestFile(t, filepath.Join(held, "CLAUDE.md"), "my own notes\n")
		}, "CLAUDE.md"},
		{"a new file in an unlisted directory", func(t *testing.T, _, held string) {
			writeTestFile(t, filepath.Join(held, "sub", "notes.txt"), "mine\n")
		}, "sub/notes.txt (new)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lockTestHome(t)
			root := destroyTestSetup(t, []string{"alpha"})
			unlistedClone(t, root, "loose")
			provisioningOutput(t, filepath.Join(root, "loose"))
			prev := afterDestroyLook
			afterDestroyLook = func(string) {
				found, _ := filepath.Glob(filepath.Join(root, workspace.HoldingPrefix+"*"))
				if len(found) != 1 {
					t.Fatalf("held directories %v; want one", found)
				}
				tc.work(t, root, found[0])
			}
			t.Cleanup(func() { afterDestroyLook = prev })

			err, stderr := runWorkspaceDestroy(t, root)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "every instance and directory was kept") {
				t.Fatalf("destroy --workspace = %v; want a refusal naming %q\n%s", err, tc.want, stderr)
			}
			assertRefusedIntact(t, root, "loose", "alpha")
		})
	}
}

// The on-reap commands run while the root still stands, so what they write in
// an unlisted directory counts.
func TestDestroyWorkspace_WorkDuringTheOnReapCommandKeepsTheRoot(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	unlistedClone(t, root, "loose")
	writeTestMapping(t, root, ownerSID, filepath.Join(root, "alpha"), "")
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: ownerSID}}})
	sessionJobDir(t, "11111111")
	appendOnReapConfig(t, root, fmt.Sprintf("command = %q", "cd "+workspace.HoldingPrefix+"*/app && echo mine > late.txt"))

	err, stderr := runWorkspaceDestroy(t, root)
	if err == nil || !strings.Contains(err.Error(), "late.txt") {
		t.Fatalf("destroy --workspace = %v; want the root kept for late.txt\n%s", err, stderr)
	}
	if _, err := os.Lstat(filepath.Join(root, "loose", "app", "late.txt")); err != nil {
		t.Errorf("the file is gone: %v", err)
	}
	assertNoHolding(t, root)
}

// An on-reap command is handed the removed instance's path. What it does there
// must not keep every root, but a repository it leaves does.
func TestDestroyWorkspace_AnOnReapCommandAtTheInstancesPath(t *testing.T) {
	const told = "niwa: removing with the workspace what was written in alpha while the on-reap commands ran: "
	for _, tc := range []struct{ name, command, want, says string }{
		{name: "writes a file where nothing is", command: `echo done > "$NIWA_INSTANCE_PATH/done.txt"`},
		{name: "makes the directory again and writes a file", command: `mkdir -p "$NIWA_INSTANCE_PATH/out" && echo done > "$NIWA_INSTANCE_PATH/out/done.txt"`, says: told + "out/done.txt\n"},
		{name: "writes under .niwa", command: `mkdir -p "$NIWA_INSTANCE_PATH/.niwa" && echo done > "$NIWA_INSTANCE_PATH/.niwa/done.txt"`, says: told + ".niwa/done.txt\n"},
		{name: "writes many files", command: `mkdir -p "$NIWA_INSTANCE_PATH" && for i in 1 2 3 4 5 6 7 8 9 10 11; do echo done > "$NIWA_INSTANCE_PATH/$i.txt"; done`, says: told + "11 files\n"},
		{name: "commits", command: `git -C "$NIWA_INSTANCE_PATH/app" commit -q --allow-empty -m done`},
		{name: "writes a file in the root", command: `echo done > done.txt`},
		{name: "makes a repository", command: `git init -q "$NIWA_INSTANCE_PATH/new"`, want: "directory alpha appeared"},
		{name: "makes a bare repository", command: `git init -q --bare "$NIWA_INSTANCE_PATH/new"`, want: "directory alpha appeared"},
		{name: "makes a repository under .niwa", command: `git init -q "$NIWA_INSTANCE_PATH/.niwa/new"`, want: "directory alpha appeared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lockTestHome(t)
			root := destroyTestSetup(t, []string{"alpha"})
			cloneAt(t, root, root, "alpha")
			writeTestMapping(t, root, ownerSID, filepath.Join(root, "alpha"), "")
			installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: ownerSID}}})
			sessionJobDir(t, "11111111")
			ran := filepath.Join(t.TempDir(), "ran")
			appendOnReapConfig(t, root, fmt.Sprintf("command = %q", "echo ran > '"+ran+"'; "+tc.command))

			err, stderr := runWorkspaceDestroy(t, root)
			if _, statErr := os.Lstat(ran); statErr != nil {
				t.Fatalf("the command didn't run: %v\n%s", statErr, stderr)
			}
			if !strings.Contains(stderr, tc.says) || tc.says == "" && strings.Contains(stderr, told) {
				t.Errorf("stderr %q; want it to say %q", stderr, tc.says)
			}
			_, statErr := os.Lstat(root)
			if tc.want == "" {
				if err != nil || !os.IsNotExist(statErr) {
					t.Fatalf("destroy --workspace = %v; want the workspace gone\n%s", err, stderr)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || statErr != nil {
				t.Fatalf("destroy --workspace = %v; want the root kept, %q\n%s", err, tc.want, stderr)
			}
		})
	}
}

// A file written at a removed instance's path before any on-reap command ran is
// somebody's work, whatever the workspace declares.
func TestDestroyWorkspace_AFileAtARemovedInstancesPathKeepsTheRoot(t *testing.T) {
	for _, command := range []string{"", "true"} {
		t.Run("command "+command, func(t *testing.T) {
			lockTestHome(t)
			root := destroyTestSetup(t, []string{"alpha", "beta"})
			writeTestMapping(t, root, ownerSID, filepath.Join(root, "alpha"), "")
			installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: ownerSID}}})
			sessionJobDir(t, "11111111")
			if command != "" {
				appendOnReapConfig(t, root, fmt.Sprintf("command = %q", command))
			}
			notes := filepath.Join(root, "alpha", "notes.txt")
			beforeInstanceGoes = func(dir string) {
				if filepath.Base(dir) != "beta" {
					return
				}
				if _, err := os.Lstat(filepath.Dir(notes)); !os.IsNotExist(err) {
					t.Fatalf("alpha is still there: %v", err)
				}
				if err := os.Mkdir(filepath.Dir(notes), 0o755); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, notes, "mine\n")
			}
			t.Cleanup(func() { beforeInstanceGoes = nil })

			err, stderr := runWorkspaceDestroy(t, root)
			if err == nil || !strings.Contains(err.Error(), "directory alpha appeared") {
				t.Fatalf("destroy --workspace = %v; want the root kept for alpha\n%s", err, stderr)
			}
			if _, err := os.Lstat(notes); err != nil {
				t.Errorf("the file is gone: %v", err)
			}
		})
	}
}

// Records are written one by one, and a later one that fails keeps everything,
// so the earlier ones name a removal that didn't happen.
func TestDestroyWorkspace_ALaterRecordThatFailsTakesTheEarlierOnesBack(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	clone := unlistedClone(t, root, "loose")
	pushedAmendLeftover(t, clone)
	inst := filepath.Join(root, "alpha", "app")
	passGit(t, root, "clone", "-q", strings.TrimSpace(passGitOut(t, clone, "remote", "get-url", "origin")), inst)
	writeTestFile(t, filepath.Join(inst, "more.txt"), "more\n")
	passGit(t, inst, "add", "more.txt")
	passGit(t, inst, "commit", "-q", "-m", "more work")
	amendLeftover(t, inst)
	passGit(t, inst, "push", "-q", "origin", "HEAD:main")

	prev, calls := removalpass.WriteRemovalRecordFunc, 0
	removalpass.WriteRemovalRecordFunc = func(r string, rec release.Removal) (string, error) {
		if calls++; calls > 1 {
			return "", os.ErrPermission
		}
		return prev(r, rec)
	}
	t.Cleanup(func() { removalpass.WriteRemovalRecordFunc = prev })
	err, stderr := runWorkspaceDestroy(t, root)
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != removalpass.RemovalRecordUnwritten || calls != 2 {
		t.Fatalf("destroy --workspace = %v after %d records; want %s at the second\n%s", err, calls, removalpass.RemovalRecordUnwritten, stderr)
	}
	if recs := leftoverRecords(t, root); len(recs) != 0 {
		t.Errorf("removal records %+v; want none", recs)
	}
	assertRefusedIntact(t, root, "loose", "alpha")
}

func TestReset_ALeftoverIsRecorded(t *testing.T) {
	root := resetPair(t)
	old := pushedAmendLeftover(t, filepath.Join(root, "free", "app"))
	assertResetDeletes(t, root, "free")
	assertRecorded(t, root, "free", "app", old)
}

// A failed worktree removal may have taken the only log that named a leftover,
// so the record stays although the instance does too.
func TestDestroy_TheLeftoversRecordStaysOnceAWorktreeWasTried(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	clone, _ := workspaceRuledWorktreeInstance(t, root, "alpha", "wt")
	old := pushedAmendLeftover(t, clone)
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(string, string, string) error { return errors.New("device busy") })
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })
	chdirTo(t, root)
	setDestroyFlags(t, false, false, "")
	quietDestroyCmd()
	if err := runDestroy(destroyCmd, []string{"alpha"}); err == nil {
		t.Fatal("destroy went ahead")
	}
	assertRecorded(t, root, "alpha", "app", old)
	assertInstancesExist(t, root, "alpha")
}
