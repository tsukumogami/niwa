package cli

import (
	"github.com/tsukumogami/niwa/internal/enginebase"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The hidden-file check an unforced destroy runs on the untracked files it
// counted: when the check can't run, the refusal says so for that worktree
// and why; the person's core.excludesFile is found the way their own git
// finds it, through includes and the system configuration; and a workspace
// destroy marks hidden files as an instance destroy does.
//
// HOME, XDG_CONFIG_HOME and the git configuration files are all under
// t.TempDir(); no test reads the developer's own configuration.

// noSystemGitConfig keeps the system git configuration out of a test.
func noSystemGitConfig(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// TestRunDestroy_RefusalNamesAFailedHiddenCheck: a person's core.excludesFile
// that isn't an absolute path can't be read as one file, so the check of
// which counted files it hides can't run. destroy still refuses exactly as
// before, and the refusal now says, for the worktree, that the check
// couldn't run and why, instead of reading as if nothing was hidden.
func TestRunDestroy_RefusalNamesAFailedHiddenCheck(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	noSystemGitConfig(t)
	inst, _, wt := noUpstreamFixture(t)
	writeFileForCLITest(t, filepath.Join(enginebase.HomeDir(), ".gitconfig"), "[core]\n\texcludesFile = my-ignores\n")
	writeFileForCLITest(t, filepath.Join(wt, "notes.local"), "scratch\n")

	err, _ := runDestroyQuiet(t, []string{"alpha"})
	if err == nil {
		t.Fatal("destroy removed a worktree holding an untracked file")
	}
	msg := err.Error()
	for _, want := range []string{
		".niwa/worktrees/myrepo-abc: 1 untracked file: notes.local; couldn't check which of them only your own ignore file hides",
		"couldn't check which untracked files only your own ignore file hides, so some of them may be hidden from your own git status, and deleted by a forced destroy:\n  .niwa/worktrees/myrepo-abc: ",
		`core.excludesFile "my-ignores" isn't an absolute path`,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("when the hidden-file check fails, nothing says the check didn't run: the refusal doesn't say %q:\n%s", want, msg)
		}
	}
	if _, err := os.Stat(inst); err != nil {
		t.Errorf("instance should still exist; Stat err = %v", err)
	}
}

// TestRunDestroy_PromptNamesAFailedHiddenCheck: at a terminal, the refusal
// says the same and names the waiver, and a typed name, matching or not, no
// longer removes the instance.
func TestRunDestroy_PromptNamesAFailedHiddenCheck(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	noSystemGitConfig(t)
	inst, _, wt := noUpstreamFixture(t)
	writeFileForCLITest(t, filepath.Join(enginebase.HomeDir(), ".gitconfig"), "[core]\n\texcludesFile = my-ignores\n")
	writeFileForCLITest(t, filepath.Join(wt, "notes.local"), "scratch\n")
	confirmDestroyAt(t, "alpha")

	err, _ := runDestroyQuiet(t, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") {
		t.Fatalf("destroy = %v; want it refused though the instance name was typed", err)
	}
	stderr := err.Error()
	if !strings.Contains(stderr, "--force destroys the instance anyway") {
		t.Errorf("at a terminal the refusal doesn't name the waiver:\n%s", stderr)
	}
	want := "couldn't check which untracked files only your own ignore file hides, so some of them may be hidden from your own git status, and deleted by a forced destroy:\n  .niwa/worktrees/myrepo-abc: your core.excludesFile \"my-ignores\" isn't an absolute path"
	if !strings.Contains(stderr, want) {
		t.Errorf("the prompt's listing doesn't say %q:\n%s", want, stderr)
	}
	if _, err := os.Stat(inst); err != nil {
		t.Errorf("instance should still exist; Stat err = %v", err)
	}
}

// TestRunDestroy_HiddenCheckFollowsIncludesAndSystemConfig: an excludes file
// named through an [include] in ~/.gitconfig, or in the system gitconfig, is
// the one the person's git reads, so the files it hides are marked.
func TestRunDestroy_HiddenCheckFollowsIncludesAndSystemConfig(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, home string)
	}{
		{"include in gitconfig", func(t *testing.T, home string) {
			noSystemGitConfig(t)
			ignore := filepath.Join(home, "my-ignores")
			writeFileForCLITest(t, ignore, "notes.local\n")
			extra := filepath.Join(home, "extra.gitconfig")
			writeFileForCLITest(t, extra, "[core]\n\texcludesFile = "+ignore+"\n")
			writeFileForCLITest(t, filepath.Join(home, ".gitconfig"), "[include]\n\tpath = "+extra+"\n")
		}},
		{"system gitconfig", func(t *testing.T, home string) {
			ignore := filepath.Join(home, "system-ignores")
			writeFileForCLITest(t, ignore, "notes.local\n")
			system := filepath.Join(t.TempDir(), "gitconfig")
			writeFileForCLITest(t, system, "[core]\n\texcludesFile = "+ignore+"\n")
			t.Setenv("GIT_CONFIG_SYSTEM", system)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", "")
			inst, _, wt := noUpstreamFixture(t)
			tc.setup(t, enginebase.HomeDir())
			writeFileForCLITest(t, filepath.Join(wt, "notes.local"), "scratch\n")

			err, _ := runDestroyQuiet(t, []string{"alpha"})
			if err == nil {
				t.Fatal("destroy removed a worktree holding a file only the person's ignore file hides")
			}
			want := "hidden from your own git status (only your own ignore file ignores them), and deleted by a forced destroy:\n  .niwa/worktrees/myrepo-abc: notes.local"
			if !strings.Contains(err.Error(), want) {
				t.Errorf("refusal doesn't say %q:\n%s", want, err)
			}
			if _, err := os.Stat(inst); err != nil {
				t.Errorf("instance should still exist; Stat err = %v", err)
			}
		})
	}
}

// TestDestroyWorkspace_MarksHiddenFiles: a workspace destroy refuses an
// instance holding a counted file the person's own git status doesn't show,
// and says so in its refusal, as an instance destroy does.
func TestDestroyWorkspace_MarksHiddenFiles(t *testing.T) {
	noSystemGitConfig(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	writeFileForCLITest(t, filepath.Join(xdg, "git", "ignore"), "notes.local\n")
	root, clone := destroyScanInstance(t, nil)
	writeFileForCLITest(t, filepath.Join(clone, "notes.local"), "scratch\n")
	setDestroyFlags(t, false, true, "")
	quietDestroyCmd()

	err := runDestroy(destroyCmd, nil)
	if err == nil {
		t.Fatal("destroy --workspace went ahead over a file only the person's ignore file hides")
	}
	want := "hidden from your own git status (only your own ignore file ignores them), and deleted by a confirmed workspace destroy:\n  app: notes.local"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("the workspace refusal doesn't say %q:\n%s", want, err)
	}
	assertInstancesExist(t, root, "alpha")
}

// TestRunDestroy_OneStashEntry: one stash is "1 stash entry".
func TestRunDestroy_OneStashEntry(t *testing.T) {
	noSystemGitConfig(t)
	_, repo, _ := noUpstreamFixture(t)
	writeFileForCLITest(t, filepath.Join(repo, "README.md"), "stashed\n")
	gitRunForCLITest(t, repo, "stash", "push", "-q", "-m", "kept aside")

	err, _ := runDestroyQuiet(t, []string{"alpha"})
	if err == nil {
		t.Fatal("destroy removed an instance holding a stash")
	}
	if msg := err.Error(); !strings.Contains(msg, "myrepo: 1 stash entry") || strings.Contains(msg, "stash entries") {
		t.Errorf("refusal doesn't say %q:\n%s", "myrepo: 1 stash entry", msg)
	}
}
