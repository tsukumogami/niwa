package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A folder with the instance's name, and a file with the config lock's, that
// something else puts in the workspace folder while a make runs are not the
// make's: a failed make leaves both with what they held, and takes back only
// what it made itself. They are put there as the make takes the instance's
// lock, right before it creates the instance.
func TestWorkspaceMakeKeepsAFolderMadeFromOutside(t *testing.T) {
	needGit(t)
	makeEnv(t)
	bare := authFixtureRepo(t)
	failContentStep(t, bare)
	url := "file://" + bare

	folder := filepath.Join(canonicalTempDir(t), "ws")
	notes := filepath.Join(folder, "acme", "notes.txt")
	lock := filepath.Join(folder, ".niwa.lock")
	take := instancelock.TryFunc
	instancelock.TryFunc = func(path, holder string) (func(), error) {
		if path == filepath.Join(folder, "acme") {
			probeWriteFile(t, notes, "mine")
			probeWriteFile(t, lock, "mine too")
		}
		return take(path, holder)
	}
	t.Cleanup(func() { instancelock.TryFunc = take })

	out, _, err := runMakeCapturing(t, "--json", "--repo", url, "acme", folder)
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1\n%s", wsExitCode(err), err, out)
	}
	for path, want := range map[string]string{notes: "mine", lock: "mine too"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("the failed make didn't leave %s as it was: %q, %v", path, got, err)
		}
	}
	if got := strings.Join(entriesOf(t, folder), ","); got != ".niwa.lock,acme" {
		t.Errorf("%s holds %s, want only what the make didn't make: .niwa.lock,acme", folder, got)
	}
	if global, err := config.LoadGlobalConfig(); err == nil && global.LookupWorkspace("acme") != nil {
		t.Error("the rollback left the registry entry")
	}
}

// A create that fails removes the instance directory itself, and the make's
// rollback comes later. A folder something else makes at that path in between
// isn't the make's either: the rollback leaves it. It is put there as the make
// gives the instance's lock back, which comes between the two.
func TestWorkspaceMakeKeepsAFolderMadeAfterItsOwnWent(t *testing.T) {
	needGit(t)
	makeEnv(t)
	bare := authFixtureRepo(t)
	failContentStep(t, bare)
	url := "file://" + bare

	folder := filepath.Join(canonicalTempDir(t), "ws")
	instance := filepath.Join(folder, "acme")
	notes := filepath.Join(instance, "notes.txt")
	take := instancelock.TryFunc
	instancelock.TryFunc = func(path, holder string) (func(), error) {
		release, err := take(path, holder)
		if err != nil || path != instance {
			return release, err
		}
		return func() {
			release()
			if _, err := os.Lstat(instance); !os.IsNotExist(err) {
				t.Errorf("the failed create left its directory: %v", err)
			}
			probeWriteFile(t, notes, "mine")
		}, nil
	}
	t.Cleanup(func() { instancelock.TryFunc = take })

	out, _, err := runMakeCapturing(t, "--json", "--repo", url, "acme", folder)
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1\n%s", wsExitCode(err), err, out)
	}
	if got, err := os.ReadFile(notes); err != nil || string(got) != "mine" {
		t.Errorf("the failed make didn't leave %s as it was: %q, %v", notes, got, err)
	}
	if got := strings.Join(entriesOf(t, folder), ","); got != "acme" {
		t.Errorf("%s holds %s, want only what the make didn't make: acme", folder, got)
	}
}

// putAtCloneStepSink is a text sink that writes path when the clone step
// starts: the make has made the instance directory by then, and the create
// hasn't looked at it yet.
type putAtCloneStepSink struct {
	*textSink
	t    *testing.T
	path string
}

func (s *putAtCloneStepSink) StepStarted(step string) {
	s.textSink.StepStarted(step)
	if step == clidoc.StepClone {
		if _, err := os.Lstat(filepath.Dir(s.path)); err != nil {
			s.t.Errorf("the make hasn't made the instance directory yet: %v", err)
		}
		probeWriteFile(s.t, s.path, "mine")
	}
}

// A create that finds something else's file in the directory the make just
// made keeps the directory when it fails, and says so. The make's rollback
// must keep it too.
func TestWorkspaceMakeKeepsAFolderTheCreateKept(t *testing.T) {
	needGit(t)
	makeEnv(t)
	bare := authFixtureRepo(t)
	failContentStep(t, bare)
	url := "file://" + bare

	folder := filepath.Join(canonicalTempDir(t), "ws")
	notes := filepath.Join(folder, "acme", "notes.txt")
	cmd := newWorkspaceMakeCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)

	sink := &putAtCloneStepSink{textSink: newTextSink(&errOut), t: t, path: notes}
	err := makeWorkspace(cmd, sink, &out, true, "acme", folder, []string{url})
	if !errors.As(err, new(*workspace.KeptInstanceError)) {
		t.Errorf("err = %v, want a *workspace.KeptInstanceError", err)
	}
	if got, err := os.ReadFile(notes); err != nil || string(got) != "mine" {
		t.Errorf("the failed make didn't leave %s as it was: %q, %v", notes, got, err)
	}
	if got := strings.Join(entriesOf(t, folder), ","); got != "acme" {
		t.Errorf("%s holds %s, want only the folder the create kept: acme", folder, got)
	}
}

// The same holds when the create made the instance and only the launch plugin
// list couldn't be delivered: here something else's directory is in its place.
func TestWorkspaceMakeKeepsAFolderNotItsOwnWhenAPluginListIsNotDelivered(t *testing.T) {
	needGit(t)
	makeEnv(t)
	url := "file://" + authFixtureRepo(t)

	folder := filepath.Join(canonicalTempDir(t), "ws")
	notes := filepath.Join(workspace.LaunchPluginsPath(filepath.Join(folder, "acme")), "notes.txt")
	cmd := newWorkspaceMakeCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)

	// No step has an empty name, so this sink sends no signal.
	sink := &plantAtCloneSink{newSignalAtStepSink(t, ""), notes}
	err := makeWorkspace(cmd, sink, &out, true, "acme", folder, []string{url})
	if !errors.As(err, new(*workspace.KeptInstanceError)) {
		t.Errorf("err = %v, want a *workspace.KeptInstanceError", err)
	}
	if got, err := os.ReadFile(notes); err != nil || string(got) != "mine" {
		t.Errorf("the failed make didn't leave %s as it was: %q, %v", notes, got, err)
	}
}

// failContentStep makes the content step of a run that clones the bare
// repository at bare fail: the repository's last commit holds a file named
// .claude, so the clone has no folder there for niwa's settings.
func failContentStep(t *testing.T, bare string) {
	t.Helper()
	work := filepath.Join(canonicalTempDir(t), "work")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	git("clone", "--quiet", bare, work)
	probeWriteFile(t, filepath.Join(work, ".claude"), "not a directory\n")
	git("-C", work, "add", ".claude")
	git("-C", work, "commit", "--quiet", "-m", "a file named .claude")
	git("-C", work, "push", "--quiet", "origin", "HEAD")
}
