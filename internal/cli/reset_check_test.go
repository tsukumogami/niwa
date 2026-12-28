package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// An unforced niwa reset runs the check an unforced niwa destroy runs before
// it deletes anything: the removal walk and the configuration check run over
// the instance before any other git call, and every call goes through the
// removal pass's command builder. A repository the check can't read refuses
// the reset just as a dirty one does.
//
// Every workspace here has two instances cloned from one remote: alpha, which
// a test changes, and free, its twin with nothing holding it. A refusal of
// alpha counts only because the same command then deletes free. A reset that
// goes ahead stops at the seam between its destroy and its create.
// Every repository, driver and marker file is under t.TempDir().

// setResetRepos records repos, by name, in the instance's state file.
func setResetRepos(t *testing.T, inst string, repos map[string]bool) {
	t.Helper()
	state, err := workspace.LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	state.Repos = map[string]workspace.RepoState{}
	for name, cloned := range repos {
		state.Repos[name] = workspace.RepoState{URL: "git@github.com:org/" + filepath.Base(name) + ".git", Cloned: cloned}
	}
	if err := workspace.SaveState(inst, state); err != nil {
		t.Fatal(err)
	}
}

// resetCheckRepo makes a repository at dir with one commit.
func resetCheckRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	passGit(t, dir, "init", "-q", "-b", "main")
	writeTestFile(t, filepath.Join(dir, "README"), "hi\n")
	passGit(t, dir, "add", "README")
	passGit(t, dir, "commit", "-q", "-m", "init")
}

// resetCheckInstance is destroyScanInstance with the clone recorded as the
// instance's one cloned repository, app, a second instance, free, cloned the
// same way, and reset's --force off. It returns the root, alpha and its clone.
func resetCheckInstance(t *testing.T, seed func(repo string)) (root, inst, clone string) {
	t.Helper()
	root, clone = destroyScanInstance(t, seed)
	inst = filepath.Join(root, "alpha")
	setResetRepos(t, inst, map[string]bool{"app": true})
	remote := strings.TrimSpace(passGitOut(t, clone, "remote", "get-url", "origin"))
	free := filepath.Join(root, "free")
	passGit(t, root, "clone", "-q", remote, filepath.Join(free, "app"))
	state, err := workspace.LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	state.InstanceName, state.Root = "free", free
	if err := workspace.SaveState(free, state); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".niwa", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	prevForce, prevSeam := resetForce, resetBetweenDestroyAndCreate
	t.Cleanup(func() { resetForce, resetBetweenDestroyAndCreate = prevForce, prevSeam })
	resetForce = false
	resetBetweenDestroyAndCreate = func(string) error { return errResetSeam }
	return root, inst, clone
}

// addResetSubmodule adds a submodule at clone/sub from a repository outside
// the instance and commits it, leaving the clone clean.
func addResetSubmodule(t *testing.T, clone string) string {
	t.Helper()
	src := filepath.Join(canonicalTempDir(t), "sub-src")
	resetCheckRepo(t, src)
	passGit(t, clone, "-c", "protocol.file.allow=always", "submodule", "add", "-q", src, "sub")
	passGit(t, clone, "commit", "-q", "-m", "add sub")
	return filepath.Join(clone, "sub")
}

// nameSubmoduleRemote gives the submodule at sub a remote the workspace of root
// names, so that it can show what is pushed.
func nameSubmoduleRemote(t *testing.T, root, sub string) {
	t.Helper()
	remote := strings.TrimSpace(passGitOut(t, sub, "remote", "get-url", "origin"))
	passGit(t, remote, "checkout", "-q", "--detach")
	passGit(t, sub, "remote", "set-url", "origin", "file://"+remote)
	declareRepoURL(t, root, "sub", "file://"+remote)
}

// runResetCheck runs an unforced niwa reset of alpha and returns its error
// and stderr.
func runResetCheck(t *testing.T) (error, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetContext(context.Background())
	err := runReset(cmd, []string{"alpha"})
	return err, stderr.String()
}

// assertResetRefused checks that the reset of alpha stopped at its removal
// check, that its output names each of want, and that the same command deletes
// free.
func assertResetRefused(t *testing.T, root string, err error, stderr string, want ...string) {
	t.Helper()
	assertResetRefusedNamed(t, root, "alpha", err, stderr, want...)
	assertResetDeletes(t, root, "free")
}

// assertResetRefusedNamed is the refusal's half of assertResetRefused, for any
// instance; the caller resets its twin.
func assertResetRefusedNamed(t *testing.T, root, name string, err error, stderr string, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("an unforced reset went ahead; want it refused\nstderr:\n%s", stderr)
	}
	if errors.Is(err, errResetSeam) {
		t.Fatalf("the reset passed its removal check: %v\nstderr:\n%s", err, stderr)
	}
	if !strings.Contains(err.Error(), "--force") {
		t.Errorf("the refusal does not point at --force: %v", err)
	}
	out := err.Error() + "\n" + stderr
	if !strings.Contains(out, "nothing was reset") || strings.Contains(out, "nothing was destroyed") {
		t.Errorf("the refusal isn't worded for reset:\n%s", out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("reset output does not name %q:\n%s", w, out)
		}
	}
	assertInstancesExist(t, root, name)
}

// assertResetChecked checks that the reset of alpha passed its removal check
// and deleted it.
func assertResetChecked(t *testing.T, root string, err error, stderr string) {
	t.Helper()
	if !errors.Is(err, errResetSeam) {
		t.Fatalf("want the check to pass and the reset to delete alpha; got %v\nstderr:\n%s", err, stderr)
	}
	if _, err := os.Lstat(filepath.Join(root, "alpha")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("alpha is still there after its reset: %v", err)
	}
	if stderr != "" {
		t.Errorf("a passing check printed:\n%s", stderr)
	}
}

// assertNoGitCallNaming fails when any call the git wrapper logged names a
// path containing part.
func assertNoGitCallNaming(t *testing.T, log, part string) {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, part) {
			t.Errorf("git ran naming %q: %s", part, line)
		}
	}
}

// outsideFsmonitorRepo makes a repository at root/outside, beside the
// instance, whose core.fsmonitor names a script that writes marker.
func outsideFsmonitorRepo(t *testing.T, root, marker string) string {
	t.Helper()
	outside := filepath.Join(root, "outside")
	resetCheckRepo(t, outside)
	passGit(t, outside, "config", "core.fsmonitor", markerScript(t, marker))
	return outside
}

// The check walks the instance's own tree, as destroy's does, so a recorded
// name that leads out of it is nothing the reset would delete: it is never
// read, and it doesn't keep the instance.
func TestResetCheck_AStateNameLeavingTheInstanceIsNeverRead(t *testing.T) {
	root, inst, _ := resetCheckInstance(t, nil)
	marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
	outsideFsmonitorRepo(t, root, marker)
	setResetRepos(t, inst, map[string]bool{"app": true, "../outside": true})
	log := destroyGitWrapper(t, "")

	err, stderr := runResetCheck(t)
	assertNoMarker(t, marker)
	assertNoGitCallNaming(t, log, "/outside")
	assertResetChecked(t, root, err, stderr)
	if _, err := os.Stat(filepath.Join(root, "outside", "README")); err != nil {
		t.Errorf("the repository outside the instance was touched: %v", err)
	}
}

func TestResetCheck_ARepoDirThatIsALinkOutOfTheInstanceIsRefused(t *testing.T) {
	root, inst, _ := resetCheckInstance(t, nil)
	marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
	outside := outsideFsmonitorRepo(t, root, marker)
	if err := os.Symlink(outside, filepath.Join(inst, "linked")); err != nil {
		t.Fatal(err)
	}
	setResetRepos(t, inst, map[string]bool{"app": true, "linked": true})
	log := destroyGitWrapper(t, "")

	err, stderr := runResetCheck(t)
	assertNoMarker(t, marker)
	assertNoGitCallNaming(t, log, "/outside")
	assertNoGitCallNaming(t, log, "/alpha/linked")
	assertResetRefused(t, root, err, stderr, "linked")
}

func TestResetCheck_AProgramKeyInAnInstanceRepoIsRefusedNamingTheKey(t *testing.T) {
	root, _, clone := resetCheckInstance(t, nil)
	marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
	passGit(t, clone, "config", "core.fsmonitor", markerScript(t, marker))

	err, stderr := runResetCheck(t)
	assertNoMarker(t, marker)
	assertResetRefused(t, root, err, stderr, "core.fsmonitor", "app")
}

// A linked worktree whose own configuration names a program is refused by the
// worktrees' part of the scan, which is worded for reset too.
func TestResetCheck_AProgramKeyInALinkedWorktreeIsRefusedNamingTheKey(t *testing.T) {
	root, inst, clone := resetCheckInstance(t, nil)
	wt := filepath.Join(inst, ".niwa", "worktrees", "wt")
	passGit(t, clone, "worktree", "add", "-q", "--detach", wt)
	marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
	passGit(t, clone, "config", "extensions.worktreeConfig", "true")
	passGit(t, wt, "config", "--worktree", "core.fsmonitor", markerScript(t, marker))

	err, stderr := runResetCheck(t)
	assertNoMarker(t, marker)
	assertResetRefused(t, root, err, stderr, "nothing was reset: worktree .niwa/worktrees/wt", "core.fsmonitor")
}

func TestResetCheck_ACleanInstancePassesTheCheck(t *testing.T) {
	root, _, _ := resetCheckInstance(t, nil)

	err, stderr := runResetCheck(t)
	assertResetChecked(t, root, err, stderr)
}

func TestResetCheck_AnUntrackedFileIsListedAsUncommitted(t *testing.T) {
	root, _, clone := resetCheckInstance(t, nil)
	writeTestFile(t, filepath.Join(clone, "new.txt"), "never committed\n")

	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, "app: untracked files: new.txt")
}

func TestResetCheck_AModifiedFileInASubmoduleIsListed(t *testing.T) {
	root, _, clone := resetCheckInstance(t, nil)
	sub := addResetSubmodule(t, clone)
	writeTestFile(t, filepath.Join(sub, "README"), "changed, never committed\n")

	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, "app/sub: modified tracked files: README")
}

// What refuses here, and in the staged case below, is the submodule's own
// unpushed commit. The pointer alone is
// TestResetCheck_AChangedSubmodulePointerIsJudgedAsDestroyJudgesIt.
func TestResetCheck_ASubmoduleMovedToAnotherCommitIsListed(t *testing.T) {
	root, _, clone := resetCheckInstance(t, nil)
	sub := addResetSubmodule(t, clone)
	writeTestFile(t, filepath.Join(sub, "more.txt"), "committed in the submodule only\n")
	passGit(t, sub, "add", "more.txt")
	passGit(t, sub, "commit", "-q", "-m", "more")
	if out := passGitOut(t, sub, "status", "--porcelain"); out != "" {
		t.Fatalf("the submodule should hold nothing uncommitted: %q", out)
	}

	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, "app/sub: branch main", "1 commit not on origin/main")
}

func TestResetCheck_ANotClonedOrMissingRepoIsSkipped(t *testing.T) {
	root, inst, _ := resetCheckInstance(t, nil)
	setResetRepos(t, inst, map[string]bool{"app": true, "gone": true, "later": false})

	err, stderr := runResetCheck(t)
	assertResetChecked(t, root, err, stderr)
}

func TestResetCheck_ATrackedFileRenamedInCaseOnDiskIsNotAChange(t *testing.T) {
	root, _, clone := resetCheckInstance(t, func(src string) {
		writeTestFile(t, filepath.Join(src, "Readme.md"), "readme\n")
		passGit(t, src, "add", "Readme.md")
	})
	probe := filepath.Join(clone, "CaseProbe")
	writeTestFile(t, probe, "x\n")
	_, statErr := os.Lstat(filepath.Join(clone, "caseprobe"))
	os.Remove(probe)
	if statErr != nil {
		notSpelledHere(t, statErr)
	}
	if err := os.Rename(filepath.Join(clone, "Readme.md"), filepath.Join(clone, "README.md")); err != nil {
		t.Fatal(err)
	}

	err, stderr := runResetCheck(t)
	assertResetChecked(t, root, err, stderr)
}

func TestResetCheck_AFileBesideACaseTwinIsStillAChange(t *testing.T) {
	root, _, clone := resetCheckInstance(t, func(src string) {
		writeTestFile(t, filepath.Join(src, "Readme.md"), "readme\n")
		passGit(t, src, "add", "Readme.md")
	})
	if err := os.Rename(filepath.Join(clone, "Readme.md"), filepath.Join(clone, "README.md")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(clone, "new.txt"), "never committed\n")
	want := "app: untracked files: new.txt"
	if _, err := os.Lstat(filepath.Join(clone, "Readme.md")); err != nil {
		// The file system is case-sensitive, so the renamed file is a new one.
		want = "app: untracked files: README.md, new.txt"
	}

	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, want)
}

func TestResetCheck_ContentChangedUnderACaseTwinNameIsAChange(t *testing.T) {
	root, _, clone := resetCheckInstance(t, func(src string) {
		writeTestFile(t, filepath.Join(src, "Readme.md"), "readme\n")
		passGit(t, src, "add", "Readme.md")
	})
	if err := os.Rename(filepath.Join(clone, "Readme.md"), filepath.Join(clone, "README.md")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(clone, "README.md"), "changed\n")

	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, "app: modified tracked files: Readme.md")
}

// Several repositories: the refusal names the one that holds work and not
// the clean one.
func TestResetCheck_OnlyTheDirtyRepositoryIsListed(t *testing.T) {
	root, inst, clone := resetCheckInstance(t, nil)
	remote := passGitOut(t, clone, "remote", "get-url", "origin")
	other := filepath.Join(inst, "other")
	passGit(t, root, "clone", "-q", strings.TrimSpace(remote), other)
	declareRepoURL(t, root, "other", strings.TrimSpace(remote))
	setResetRepos(t, inst, map[string]bool{"app": true, "other": true})
	writeTestFile(t, filepath.Join(other, "new.txt"), "x\n")

	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, "other: untracked files: new.txt")
	if strings.Contains(err.Error(), "app:") {
		t.Errorf("the refusal lists the clean repository too: %v", err)
	}
}

func TestResetCheck_AStagedSubmoduleCommitIsListed(t *testing.T) {
	root, _, clone := resetCheckInstance(t, nil)
	sub := addResetSubmodule(t, clone)
	writeTestFile(t, filepath.Join(sub, "more.txt"), "committed in the submodule only\n")
	passGit(t, sub, "add", "more.txt")
	passGit(t, sub, "commit", "-q", "-m", "more")
	passGit(t, clone, "add", "sub")

	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, "app/sub: branch main", "1 commit not on origin/main")
}

func TestResetCheck_ARemovedSubmoduleWorkTreeIsListed(t *testing.T) {
	root, _, clone := resetCheckInstance(t, nil)
	sub := addResetSubmodule(t, clone)
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}

	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, "app/.git/modules/sub")
}

// An uninitialized submodule is an empty directory at the gitlink's path,
// with no store under the superproject's .git/modules: nothing to lose.
func TestResetCheck_AnUninitializedSubmodulePasses(t *testing.T) {
	root, _, clone := resetCheckInstance(t, nil)
	sub := addResetSubmodule(t, clone)
	passGit(t, clone, "push", "-q", "origin", "main")
	for _, p := range []string{sub, filepath.Join(clone, ".git", "modules", "sub")} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	err, stderr := runResetCheck(t)
	assertResetChecked(t, root, err, stderr)
}

// What a changed submodule pointer alone does: reset answers as destroy does.
// With everything pushed, neither a checked-out submodule nor a pointer staged
// for one keeps the instance, also when the submodule isn't checked out and its
// repository is gone.
func TestResetCheck_AChangedSubmodulePointerIsJudgedAsDestroyJudgesIt(t *testing.T) {
	for _, tc := range []struct {
		name       string
		moved      bool
		checkedOut bool
	}{
		{"checked out", true, true},
		{"checked out and unchanged", false, true},
		{"not checked out", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := resetPair(t)
			held := filepath.Join(root, "held")
			app := filepath.Join(held, "app")
			sub := addResetSubmodule(t, app)
			passGit(t, app, "push", "-q", "origin", "main")
			nameSubmoduleRemote(t, root, sub)
			wantStatus := ""
			if tc.moved {
				writeTestFile(t, filepath.Join(sub, "more.txt"), "more\n")
				passGit(t, sub, "add", "more.txt")
				passGit(t, sub, "commit", "-q", "-m", "more")
				passGit(t, sub, "push", "-q", "origin", "main")
				passGit(t, app, "add", "sub")
				wantStatus = "M  sub\n"
			}
			if !tc.checkedOut {
				for _, p := range []string{sub, filepath.Join(app, ".git", "modules")} {
					if err := os.RemoveAll(p); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Mkdir(sub, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if out := passGitOut(t, app, "status", "--porcelain"); out != wantStatus {
				t.Fatalf("status = %q, want %q", out, wantStatus)
			}

			worktrees := removalpass.NewDestroyWorktrees(context.Background(), root, held, false)
			_, destroyErr := judgeInstanceWork(context.Background(), io.Discard, removalpass.VerbDestroy, root, held, worktrees, nil, false)
			worktrees.Close()
			if destroyErr != nil {
				t.Errorf("destroy keeps the instance: %v", destroyErr)
			}
			assertResetDeletes(t, root, "held")
			assertResetDeletes(t, root, "free")
		})
	}
}

// The submodule that lets the instance go when it is clean and pushed keeps it
// for work of its own, in a reset and a destroy alike.
func TestResetCheck_ACheckedOutSubmoduleKeepsForItsWork(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		put        func(t *testing.T, sub string)
	}{
		{"an uncommitted change", "app/sub: modified tracked files: README", func(t *testing.T, sub string) {
			writeTestFile(t, filepath.Join(sub, "README"), "changed\n")
		}},
		{"an unpushed commit", "app/sub: branch main", func(t *testing.T, sub string) {
			writeTestFile(t, filepath.Join(sub, "more.txt"), "more\n")
			passGit(t, sub, "add", "more.txt")
			passGit(t, sub, "commit", "-q", "-m", "more")
		}},
		{"a stash", "stash@{0}", func(t *testing.T, sub string) {
			writeTestFile(t, filepath.Join(sub, "README"), "stashed\n")
			passGit(t, sub, "stash", "-q")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := resetPair(t)
			held := filepath.Join(root, "held")
			sub := addResetSubmodule(t, filepath.Join(held, "app"))
			passGit(t, filepath.Join(held, "app"), "push", "-q", "origin", "main")
			nameSubmoduleRemote(t, root, sub)
			tc.put(t, sub)

			worktrees := removalpass.NewDestroyWorktrees(context.Background(), root, held, false)
			_, destroyErr := judgeInstanceWork(context.Background(), io.Discard, removalpass.VerbDestroy, root, held, worktrees, nil, false)
			worktrees.Close()
			if destroyErr == nil || !strings.Contains(destroyErr.Error(), tc.want) || strings.Contains(destroyErr.Error(), "HEAD, config") {
				t.Errorf("destroy: %v; want it refused for %q, with no file of git's own", destroyErr, tc.want)
			}
			err, stderr := runResetCheckNamed(t, "held")
			assertResetRefusedNamed(t, root, "held", err, stderr, tc.want)
		})
	}
}
