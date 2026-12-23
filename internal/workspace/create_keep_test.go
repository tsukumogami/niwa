package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
)

// createFailure makes a create fail at one of the points it can fail at.
type createFailure struct {
	name string
	// want is text the error has to hold, so each case is known to fail where
	// its name says.
	want string
	arm  func(t *testing.T, h *setupVerdictHarness)
}

var errCreateBoom = errors.New("boom")

// failAtStep fails the create at step.
func failAtStep(t *testing.T, step string) {
	t.Helper()
	orig := createStepHook
	createStepHook = func(s string) error {
		if s == step {
			return errCreateBoom
		}
		return nil
	}
	t.Cleanup(func() { createStepHook = orig })
}

// createFailures is every point where a create that fails discards what it
// was building, in the order a create reaches them.
func createFailures() []createFailure {
	atStep := func(step string) createFailure {
		return createFailure{name: "after " + step, want: "boom", arm: func(t *testing.T, _ *setupVerdictHarness) { failAtStep(t, step) }}
	}
	return []createFailure{
		{name: "writing the marker", want: "recording the instance as being made", arm: func(t *testing.T, _ *setupVerdictHarness) {
			orig := saveStateBeforeRename
			saveStateBeforeRename = func(string) error { return errCreateBoom }
			t.Cleanup(func() { saveStateBeforeRename = orig })
		}},
		atStep(createStepMarker),
		{name: "writing the gitignore", want: "preparing instance .gitignore", arm: func(t *testing.T, h *setupVerdictHarness) {
			orig := createStepHook
			createStepHook = func(s string) error {
				if s == createStepMarker {
					return os.Mkdir(filepath.Join(h.workspaceRoot, h.instanceName, ".gitignore"), 0o755)
				}
				return nil
			}
			t.Cleanup(func() { createStepHook = orig })
		}},
		atStep(createStepGitignore),
		atStep(createStepClaimDropped),
		{name: "refreshing the config", want: "refreshing team config", arm: func(_ *testing.T, h *setupVerdictHarness) {
			h.niwaDir = ""
		}},
		{name: "resolving the workspace name", want: "resolving effective workspace name", arm: func(t *testing.T, h *setupVerdictHarness) {
			if err := SaveState(h.workspaceRoot, &InstanceState{SchemaVersion: SchemaVersion, ConfigNameOverride: "../bad"}); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "cloning", want: "repository not found", arm: func(_ *testing.T, h *setupVerdictHarness) {
			h.applier.cloneRepo = func(context.Context, string, string, string, *Reporter) (bool, error) {
				return false, errors.New("repository not found")
			}
		}},
		atStep(createStepClone),
		atStep(createStepBeforeReady),
	}
}

// newCreateHarness is newSetupVerdictHarness with no instance directory yet
// and a clone that only makes the repository's .git.
func newCreateHarness(t *testing.T) (*setupVerdictHarness, string) {
	t.Helper()
	h := newSetupVerdictHarness(t, nil, nil)
	h.applier.GitHubClient = &mockGitHubClient{repos: map[string][]github.Repo{"testorg": {
		{Name: "alpha", Visibility: "public", SSHURL: "git@github.com:testorg/alpha.git"},
		{Name: "beta", Visibility: "public", SSHURL: "git@github.com:testorg/beta.git"},
	}}}
	h.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		return true, os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	}
	return h, filepath.Join(h.workspaceRoot, h.instanceName)
}

func (h *setupVerdictHarness) create() error {
	_, err := h.applier.Create(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName)
	return err
}

// workFolder fills dir as an instance someone is working in: repository alpha
// holds a commit no remote has, an uncommitted change and an untracked file.
// It returns a check that all three, and the instance's marker, are as they
// were.
func workFolder(t *testing.T, dir string) (check func(t *testing.T)) {
	t.Helper()
	repo := filepath.Join(dir, "all", "alpha")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, repo)
	gitConfig(t, repo)
	tracked, untracked := filepath.Join(repo, "tracked.txt"), filepath.Join(repo, "untracked.txt")
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(tracked, "committed")
	gitRun(t, repo, "add", "tracked.txt")
	gitRun(t, repo, "commit", "-q", "-m", "unpushed")
	head := gitOut(t, repo, "rev-parse", "HEAD")
	write(tracked, "uncommitted")
	write(untracked, "untracked")
	if err := SaveState(dir, &InstanceState{
		SchemaVersion: SchemaVersion, InstanceName: filepath.Base(dir), Root: dir, Lifecycle: LifecycleReady,
	}); err != nil {
		t.Fatal(err)
	}
	marker := readFileString(t, statePath(dir))

	return func(t *testing.T) {
		t.Helper()
		for path, want := range map[string]string{tracked: "uncommitted", untracked: "untracked", statePath(dir): marker} {
			if got, err := os.ReadFile(path); err != nil || string(got) != want {
				t.Errorf("%s = %q, %v; want %q", path, got, err, want)
			}
		}
		if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
			t.Fatalf("the repository is gone: %v", err)
		}
		if got := gitOut(t, repo, "rev-parse", "HEAD"); got != head {
			t.Errorf("HEAD = %s, want the unpushed commit %s", got, head)
		}
	}
}

// A create that fails, wherever it fails, removes the folder only when it is
// the create's own: made by it, or claimed for it while empty. A folder that
// was already there keeps its work and its marker, and the error says so
// (issue #1715).
func TestCreate_FailureRemovesOnlyItsOwnFolder(t *testing.T) {
	for _, f := range createFailures() {
		t.Run(f.name, func(t *testing.T) {
			run := func(t *testing.T, h *setupVerdictHarness) error {
				t.Helper()
				f.arm(t, h)
				err := h.create()
				if err == nil || !strings.Contains(err.Error(), f.want) {
					t.Fatalf("Create err = %v, want one holding %q", err, f.want)
				}
				return err
			}
			assertGone := func(t *testing.T, dir string, err error) {
				t.Helper()
				if _, statErr := os.Lstat(dir); !errors.Is(statErr, os.ErrNotExist) {
					t.Errorf("the failed create left its folder behind (%v)", statErr)
				}
				var kept *KeptInstanceError
				if errors.As(err, &kept) {
					t.Errorf("the error says a folder was kept: %v", err)
				}
			}

			t.Run("new", func(t *testing.T) {
				h, dir := newCreateHarness(t)
				assertGone(t, dir, run(t, h))
			})
			t.Run("claimed", func(t *testing.T) {
				h, dir := newCreateHarness(t)
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, InstanceClaimMarker), []byte("{}"), 0o644); err != nil {
					t.Fatal(err)
				}
				h.applier.ClaimedInstance = true
				assertGone(t, dir, run(t, h))
			})
			for _, claimed := range []bool{false, true} {
				name := "already there"
				if claimed {
					name = "already there, called claimed"
				}
				t.Run(name, func(t *testing.T) {
					h, dir := newCreateHarness(t)
					check := workFolder(t, dir)
					h.applier.ClaimedInstance = claimed
					err := run(t, h)
					check(t)
					var kept *KeptInstanceError
					if !errors.As(err, &kept) || kept.Path != dir || !strings.Contains(err.Error(), "niwa kept it") {
						t.Errorf("err = %v, want one saying %s was kept", err, dir)
					}
				})
			}
		})
	}
}

// The last write of a create, the ready marker, failing over a folder that was
// already there puts the folder's own marker back too.
func TestCreate_FailedReadySaveKeepsAFoundFolder(t *testing.T) {
	h, dir := newCreateHarness(t)
	check := workFolder(t, dir)
	orig := saveStateBeforeRename
	saveStateBeforeRename = func(tmp string) error {
		if data, err := os.ReadFile(tmp); err == nil && strings.Contains(string(data), `"lifecycle": "ready"`) {
			return errCreateBoom
		}
		return nil
	}
	t.Cleanup(func() { saveStateBeforeRename = orig })
	err := h.create()
	var kept *KeptInstanceError
	if !errors.As(err, &kept) || !errors.Is(err, errCreateBoom) {
		t.Fatalf("Create err = %v, want the save's failure and the kept folder", err)
	}
	check(t)
}

// A folder that was there but never an instance isn't turned into one by a
// failed create: niwa would then list it and could later remove it. An empty
// one nobody claimed is kept as well.
func TestCreate_FailureLeavesAPlainFolderPlain(t *testing.T) {
	for _, file := range []string{"", "notes.txt"} {
		t.Run("holding "+file, func(t *testing.T) {
			h, dir := newCreateHarness(t)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if file != "" {
				if err := os.WriteFile(filepath.Join(dir, file), []byte("mine"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			failAtStep(t, createStepMarker)
			if err := h.create(); !errors.Is(err, errCreateBoom) {
				t.Fatalf("Create err = %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("the folder is gone: %v", err)
			}
			if file == "" && len(entries) != 0 || file != "" && (len(entries) != 1 || entries[0].Name() != file) {
				t.Errorf("the folder holds %v, want only %q", entries, file)
			}
			if _, listed := listedState(t, h.workspaceRoot, h.instanceName); listed {
				t.Errorf("the folder is now listed as an instance")
			}
		})
	}
}
