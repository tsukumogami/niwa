package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
)

// keptRetryInstance makes the harness's instance with KeepGoing, the clone of
// failing failing, so the instance is kept with failing recorded not cloned
// and its directory gone. It returns the instance root.
func keptRetryInstance(t *testing.T, h *setupVerdictHarness, failing string) string {
	t.Helper()
	failClones(t, h, failing)
	outcome, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{KeepGoing: true})
	if err != nil {
		t.Fatalf("CreateWith: %v\n%s", err, h.out.String())
	}
	if len(outcome.Failed) != 1 || outcome.Failed[0].Name != failing {
		t.Fatalf("Failed = %+v, want %s alone", outcome.Failed, failing)
	}
	state, err := LoadState(outcome.InstanceRoot)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if state.Repos[failing].Cloned {
		t.Fatalf("%s is recorded cloned before the retry", failing)
	}
	return outcome.InstanceRoot
}

// cloneRetriedInto makes every clone succeed by making the target's .git, and
// records the name of each repository cloned.
func cloneRetriedInto(h *setupVerdictHarness, cloned *[]string) {
	h.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		*cloned = append(*cloned, filepath.Base(dir))
		return true, os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	}
}

// retryStateOf reads the instance's state file as bytes.
func retryStateOf(t *testing.T, instanceRoot string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(instanceRoot, StateDir, StateFile))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// retrySnapshotTree returns every entry under dir, keyed by its path relative
// to dir, with its mode and its content or link target, so two snapshots are
// equal only when nothing under dir was added, removed or changed.
func retrySnapshotTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry := info.Mode().String()
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			entry += " -> " + target
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			entry += " " + string(data)
		}
		tree[rel] = entry
		return nil
	})
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}
	return tree
}

// retryWatchGit puts a git first on PATH that appends its working directory
// and arguments to a log, one line per run, and then runs the real git. It
// returns the log's path. It skips the test when there is no git to run.
func retryWatchGit(t *testing.T) string {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	bin := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "git.log")
	script := "#!/bin/sh\nprintf '%s|%s\\n' \"$(pwd -P)\" \"$*\" >> '" + logPath + "'\nexec '" + gitPath + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

// A retry clones the one repository, runs its steps, reports clone, content
// and state, records it cloned and leaves every other repository's entry and
// every file the previous run recorded outside it where they were. No git
// command runs in the other repositories' directories, and nothing under
// them changes, their remotes and a managed file the state lists included.
func TestRetryRepo_ClonesOnlyTheRetriedRepository(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta", "gamma"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")

	// Each other repository gets a remote and a file of its own, and alpha a
	// managed file the state lists, which cleanup would remove if the retry
	// didn't carry it.
	others := map[string]string{}
	for _, name := range []string{"alpha", "gamma"} {
		dir := filepath.Join(instanceRoot, "all", name)
		others[name] = dir
		gitConfig := "[remote \"origin\"]\n\turl = https://example.invalid/testorg/" + name + ".git\n"
		if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(gitConfig), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	managed := filepath.Join(others["alpha"], "managed-by-an-earlier-run.md")
	if err := os.WriteFile(managed, []byte("managed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seeded, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	seeded.ManagedFiles = append(seeded.ManagedFiles, ManagedFile{Path: managed, ContentHash: "sha256:seeded", Generated: time.Now()})
	if err := SaveState(instanceRoot, seeded); err != nil {
		t.Fatal(err)
	}
	trees := map[string]map[string]string{}
	for name, dir := range others {
		trees[name] = retrySnapshotTree(t, dir)
	}
	gitLog := retryWatchGit(t)

	before, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	var cloned []string
	cloneRetriedInto(h, &cloned)
	rec := &recordingMaterializer{}
	h.applier.Materializers = append(h.applier.Materializers, rec)
	sink := &recordingSink{}

	outcome, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{Progress: sink})
	if err != nil {
		t.Fatalf("RetryRepo: %v\n%s", err, h.out.String())
	}
	if outcome.InstanceRoot != instanceRoot || len(outcome.Failed) != 0 {
		t.Errorf("outcome = %+v, want the instance and no failure", outcome)
	}
	if !slices.Equal(cloned, []string{"beta"}) {
		t.Errorf("cloned %v, want beta alone", cloned)
	}
	if !slices.Equal(rec.repos, []string{"beta"}) {
		t.Errorf("the per-repository steps ran for %v, want beta alone", rec.repos)
	}

	want := []string{
		"step-started clone",
		"repos beta",
		"repo-started beta",
		`repo-finished beta cloned "" ""`,
		"step-finished clone true",
		"step-started content",
		"step-finished content true",
		"step-started state",
		"step-finished state true",
	}
	if !slices.Equal(sink.calls, want) {
		t.Errorf("the sink heard\n%s\nwant\n%s", strings.Join(sink.calls, "\n"), strings.Join(want, "\n"))
	}

	after, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Repos["beta"].Cloned {
		t.Errorf("beta's state = %+v, want cloned", after.Repos["beta"])
	}
	for _, name := range []string{"alpha", "gamma"} {
		if after.Repos[name] != before.Repos[name] {
			t.Errorf("%s's state went from %+v to %+v", name, before.Repos[name], after.Repos[name])
		}
	}
	if after.InstanceName != before.InstanceName || after.InstanceNumber != before.InstanceNumber || !after.Created.Equal(before.Created) {
		t.Errorf("the instance's identity changed: %+v to %+v", before, after)
	}
	listed := map[string]bool{}
	for _, mf := range after.ManagedFiles {
		listed[filepath.Clean(mf.Path)] = true
	}
	betaDir := filepath.Join(instanceRoot, "all", "beta")
	if !listed[managed] {
		t.Errorf("the retry dropped alpha's managed file %s from the state", managed)
	}
	for _, mf := range before.ManagedFiles {
		if pathUnder(betaDir, mf.Path) {
			continue
		}
		if !listed[filepath.Clean(mf.Path)] {
			t.Errorf("the retry dropped %s from the state", mf.Path)
		}
		if _, err := os.Lstat(mf.Path); err != nil {
			t.Errorf("the retry removed %s: %v", mf.Path, err)
		}
	}

	for name, dir := range others {
		got := retrySnapshotTree(t, dir)
		for rel, entry := range trees[name] {
			if got[rel] != entry {
				t.Errorf("%s's %s went from %q to %q", name, rel, entry, got[rel])
			}
		}
		for rel := range got {
			if _, ok := trees[name][rel]; !ok {
				t.Errorf("the retry added %s under %s", rel, name)
			}
		}
	}

	// git runs only where the retry may run it: never with another
	// repository's directory as its working directory or in its arguments.
	logged, err := os.ReadFile(gitLog)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(logged)), "\n") {
		if line == "" {
			continue
		}
		for name, dir := range others {
			forms := []string{dir}
			if resolved, err := filepath.EvalSymlinks(dir); err == nil {
				forms = append(forms, resolved)
			}
			for _, form := range forms {
				if strings.Contains(line, form) {
					t.Errorf("git ran in %s's directory: %s", name, line)
				}
			}
		}
	}
}

// A clone that fails again is a result: the instance is kept, the repository
// stays recorded not cloned, the outcome names it, and the directory the run
// made for it is gone.
func TestRetryRepo_ARepeatedFailureIsAResult(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	sink := &recordingSink{}

	outcome, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{Progress: sink})
	if err != nil {
		t.Fatalf("RetryRepo: %v\n%s", err, h.out.String())
	}
	if len(outcome.Failed) != 1 || outcome.Failed[0].Name != "beta" || outcome.Failed[0].Reason == "" {
		t.Errorf("Failed = %+v, want beta with a reason", outcome.Failed)
	}
	if !slices.Contains(sink.calls, "step-finished state true") {
		t.Errorf("the state step never finished:\n%s", strings.Join(sink.calls, "\n"))
	}
	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if state.Repos["beta"].Cloned || !state.Repos["alpha"].Cloned {
		t.Errorf("repos = %+v, want alpha cloned and beta not", state.Repos)
	}
	if _, err := os.Lstat(filepath.Join(instanceRoot, "all", "beta")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("something is at the failed repository's path: %v", err)
	}
}

// A directory the retry didn't create survives a failed retry. The repository
// is recorded not cloned and its directory is there but empty, so the retry
// clones into it, with real git, from a URL with nothing behind it. The
// directory is still there afterwards, the outcome names the failure, and the
// state still says not cloned.
func TestRetryRepo_FailedRetryKeepsADirectoryItDidNotCreate(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	betaDir := filepath.Join(instanceRoot, "all", "beta")
	if err := os.MkdirAll(betaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The real cloner, and a URL that fails to clone.
	h.applier.cloneRepo = nil
	h.cfg.Repos = map[string]config.RepoOverride{
		"beta": {URL: "file://" + filepath.Join(t.TempDir(), "absent.git")},
	}
	orig := cloneBackoff
	cloneBackoff = []time.Duration{0}
	t.Cleanup(func() { cloneBackoff = orig })

	outcome, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
	if err != nil {
		t.Fatalf("RetryRepo: %v\n%s", err, h.out.String())
	}
	if len(outcome.Failed) != 1 || outcome.Failed[0].Name != "beta" {
		t.Errorf("Failed = %+v, want beta", outcome.Failed)
	}
	fi, err := os.Lstat(betaDir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("the directory the retry didn't create is gone: %v", err)
	}
	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if state.Repos["beta"].Cloned {
		t.Errorf("beta's state = %+v, want cloned false", state.Repos["beta"])
	}
}

// Between attempts, and after the last one, a retry clears only what its
// attempt put in a directory that was there before the run: the directory
// stays, empty.
func TestRetryRepo_ClearsOnlyItsOwnFilesBetweenAttempts(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	betaDir := filepath.Join(instanceRoot, "all", "beta")
	if err := os.MkdirAll(betaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	orig := cloneBackoff
	cloneBackoff = []time.Duration{0}
	t.Cleanup(func() { cloneBackoff = orig })

	var seen []string
	h.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		entries, err := os.ReadDir(dir)
		switch {
		case err != nil:
			seen = append(seen, "missing")
		case len(entries) > 0:
			seen = append(seen, "occupied")
		default:
			seen = append(seen, "empty")
		}
		if err := os.WriteFile(filepath.Join(dir, "partial"), []byte("x"), 0o644); err != nil {
			return false, err
		}
		return false, errors.New("cloning beta: exit status 128\nfatal: unable to access 'https://host/o/beta.git/': Could not resolve host: host")
	}

	outcome, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
	if err != nil {
		t.Fatalf("RetryRepo: %v\n%s", err, h.out.String())
	}
	if !slices.Equal(seen, []string{"empty", "empty"}) {
		t.Errorf("the attempts found the directory %v, want empty both times", seen)
	}
	if len(outcome.Failed) != 1 || outcome.Failed[0].Name != "beta" {
		t.Errorf("Failed = %+v, want beta", outcome.Failed)
	}
	entries, err := os.ReadDir(betaDir)
	if err != nil {
		t.Fatalf("the directory the retry didn't create is gone: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("the failed attempt's files are still there: %v", entries)
	}
	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if state.Repos["beta"].Cloned {
		t.Errorf("beta's state = %+v, want cloned false", state.Repos["beta"])
	}
}

// A repository a prepared instance gets by a retry has the instance's niwa in
// its hooks, and a folder niwa can't tell stops the retry.
func TestRetryRepo_KeepsThePreparedNiwa(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	link, err := WriteHookNiwa(CanonicalPath(filepath.Dir(instanceRoot)), filepath.Base(instanceRoot), "/opt/niwa", state.Created)
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(filepath.Dir(link), hookNiwaPreparedName)
	kept, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	var cloned []string
	cloneRetriedInto(h, &cloned)
	if _, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{}); err == nil || !strings.Contains(err.Error(), filepath.Dir(link)) || len(cloned) != 0 {
		t.Errorf("a retry beside an unknown folder = %v, having cloned %q", err, cloned)
	}
	if err := os.WriteFile(record, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	found, err := filepath.Glob(filepath.Join(instanceRoot, "*", "beta", ".claude", "settings.local.json"))
	if err != nil || len(found) != 1 {
		t.Fatalf("beta's settings are %q, %v", found, err)
	}
	data, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	if n := contextHooks(t, string(data), link); n != 1 {
		t.Errorf("beta's settings have the start hook %d times:\n%s", n, data)
	}
}

// A retry stops before any clone when the repository's directory holds
// anything, or when the configuration doesn't name the repository: nothing is
// cloned, nothing in the directory is touched and the state file is as it was.
func TestRetryRepo_StopsBeforeCloning(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	betaDir := filepath.Join(instanceRoot, "all", "beta")
	if err := os.MkdirAll(betaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(betaDir, "notes.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cloned []string
	cloneRetriedInto(h, &cloned)
	stateBefore := retryStateOf(t, instanceRoot)

	for _, repo := range []string{"beta", "delta"} {
		if _, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, repo, CreateOptions{}); err == nil {
			t.Errorf("RetryRepo(%s) succeeded", repo)
		}
	}
	if len(cloned) != 0 {
		t.Errorf("cloned %v, want nothing", cloned)
	}
	if data, err := os.ReadFile(keep); err != nil || string(data) != "mine" {
		t.Errorf("the file in the directory changed: %q, %v", data, err)
	}
	if !bytes.Equal(retryStateOf(t, instanceRoot), stateBefore) {
		t.Error("the state file changed")
	}
}

// A content step that fails after a successful clone leaves the instance as
// the retry found it: every file niwa's steps changed outside the repository
// directories is back byte for byte with its mode, what they added there is
// gone, a link and its target are untouched, the retried directory is gone when
// the run made it and there and empty when it was there before, the other
// repository is unchanged, and the state file is as it was, so the
// repository is still recorded not cloned.
func TestRetryRepo_RestoresTheInstanceWhenAContentStepFails(t *testing.T) {
	for _, preExisting := range []bool{false, true} {
		name := "the run made the directory"
		if preExisting {
			name = "an empty directory was there"
		}
		t.Run(name, func(t *testing.T) {
			h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
			instanceRoot := keptRetryInstance(t, h, "beta")
			betaDir := filepath.Join(instanceRoot, "all", "beta")
			if preExisting {
				if err := os.MkdirAll(betaDir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			outside := t.TempDir()
			outsideFile := filepath.Join(outside, "kept.txt")
			planted := [][2]string{
				{outsideFile, "outside\n"},
				{filepath.Join(instanceRoot, "notes.md"), "before\n"},
				{filepath.Join(instanceRoot, "run.sh"), "#!/bin/sh\n"},
				{filepath.Join(instanceRoot, "sub", "inner.txt"), "inner\n"},
			}
			for _, p := range planted {
				if err := os.MkdirAll(filepath.Dir(p[0]), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p[0], []byte(p[1]), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chmod(filepath.Join(instanceRoot, "run.sh"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outsideFile, filepath.Join(instanceRoot, "outside-link")); err != nil {
				t.Fatal(err)
			}
			repoDirs := []string{filepath.Join("all", "alpha"), filepath.Join("all", "beta")}
			growRetryConfig(t, h, instanceRoot)
			before := retryTreeOutside(t, instanceRoot, repoDirs...)
			alphaBefore := retrySnapshotTree(t, filepath.Join(instanceRoot, "all", "alpha"))
			outsideBefore := retrySnapshotTree(t, outside)
			stateBefore := retryStateOf(t, instanceRoot)

			var cloned []string
			cloneRetriedInto(h, &cloned)
			var during map[string]string
			h.applier.Materializers = append(h.applier.Materializers, &retryStep{repo: "beta", do: func(string) error {
				during = retryTreeOutside(t, instanceRoot, repoDirs...)
				if err := os.WriteFile(filepath.Join(betaDir, "content.md"), []byte("written by the run\n"), 0o644); err != nil {
					return err
				}
				return errRetryStep
			}})
			sink := &recordingSink{}

			_, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{Progress: sink})
			if err == nil || !strings.Contains(err.Error(), "failed on purpose") {
				t.Fatalf("RetryRepo = %v, want the content step's failure\n%s", err, h.out.String())
			}
			if !slices.Equal(cloned, []string{"beta"}) {
				t.Fatalf("cloned %v, want beta: the failure has to come after the clone", cloned)
			}
			if !slices.Contains(sink.calls, `repo-finished beta cloned "" ""`) {
				t.Errorf("the clone didn't finish before the failure:\n%s", strings.Join(sink.calls, "\n"))
			}

			if during["CLAUDE.md"] == before["CLAUDE.md"] || during[filepath.Join("made", "by-niwa", "shared.json")] == "" {
				t.Error("niwa's steps changed nothing before the failure, so nothing here shows they are undone")
			}
			retryTreesDiffer(t, before, retryTreeOutside(t, instanceRoot, repoDirs...))
			retryTreesDiffer(t, alphaBefore, retrySnapshotTree(t, filepath.Join(instanceRoot, "all", "alpha")))
			retryTreesDiffer(t, outsideBefore, retrySnapshotTree(t, outside))
			if !bytes.Equal(retryStateOf(t, instanceRoot), stateBefore) {
				t.Error("the state file changed")
			}
			if preExisting {
				entries, err := os.ReadDir(betaDir)
				if err != nil {
					t.Fatalf("the directory that was there before the retry is gone: %v", err)
				}
				if len(entries) != 0 {
					t.Errorf("the directory that was there before the retry still holds %v", entries)
				}
			} else if _, err := os.Lstat(betaDir); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the directory the run made is still there: %v", err)
			}
			state, err := LoadState(instanceRoot)
			if err != nil {
				t.Fatal(err)
			}
			if state.Repos["beta"].Cloned {
				t.Errorf("beta's state = %+v, want cloned false", state.Repos["beta"])
			}
		})
	}
}

// A retry whose snapshot would pass the limit stops before it changes
// anything: nothing is cloned and the instance and its state are as they
// were. The same retry with the limit back clones the repository, so the
// limit is what stopped it.
func TestRetryRepo_RefusesASnapshotOverTheLimit(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	if err := os.WriteFile(filepath.Join(instanceRoot, "large.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	var cloned []string
	cloneRetriedInto(h, &cloned)
	before := retrySnapshotTree(t, instanceRoot)
	orig := retrySnapshotLimit
	t.Cleanup(func() { retrySnapshotLimit = orig })

	retrySnapshotLimit = 1024
	_, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
	if !errors.Is(err, errRetrySnapshotTooLarge) {
		t.Fatalf("RetryRepo = %v, want errRetrySnapshotTooLarge", err)
	}
	if len(cloned) != 0 {
		t.Errorf("cloned %v, want nothing", cloned)
	}
	retryTreesDiffer(t, before, retrySnapshotTree(t, instanceRoot))

	retrySnapshotLimit = orig
	if _, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{}); err != nil {
		t.Fatalf("RetryRepo under the limit: %v\n%s", err, h.out.String())
	}
	if !slices.Equal(cloned, []string{"beta"}) {
		t.Errorf("cloned %v, want beta", cloned)
	}
}

// A retry stops before any clone when the group directory is a symlink, so
// nothing is cloned, written or removed through it: the directory it points
// at, outside the instance, keeps its file and gains nothing, and the link
// is still there pointing where it did.
func TestRetryRepo_RefusesASymlinkedGroupDirectory(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	groupDir := filepath.Join(instanceRoot, "all")
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(groupDir, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, groupDir); err != nil {
		t.Fatal(err)
	}
	outsideBefore := retrySnapshotTree(t, outside)
	stateBefore := retryStateOf(t, instanceRoot)
	var cloned []string
	cloneRetriedInto(h, &cloned)

	_, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("RetryRepo = %v, want a refusal of the symlinked group directory", err)
	}
	if len(cloned) != 0 {
		t.Errorf("cloned %v, want nothing", cloned)
	}
	retryTreesDiffer(t, outsideBefore, retrySnapshotTree(t, outside))
	if target, err := os.Readlink(groupDir); err != nil || target != outside {
		t.Errorf("the group link is now %q, %v; want it pointing at %s", target, err, outside)
	}
	if !bytes.Equal(retryStateOf(t, instanceRoot), stateBefore) {
		t.Error("the state file changed")
	}
}

// A retry writes no Claude Code trust and approves no MCP server, even in a
// workspace whose configuration turns trust_instances on.
func TestRetryRepo_WritesNoTrust(t *testing.T) {
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, trustOn+docsServerTOML)
	f.createWithheld(t, cfg)
	state, err := LoadState(f.instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	rs := state.Repos["app"]
	rs.Cloned = false
	state.Repos["app"] = rs
	if err := SaveState(f.instanceRoot, state); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.repoDir()); err != nil {
		t.Fatal(err)
	}
	f.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		return true, os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	}

	f.freshOutput()
	if _, err := f.applier.RetryRepo(context.Background(), cfg, f.niwaDir, f.instanceRoot, "app", CreateOptions{}); err != nil {
		t.Fatalf("RetryRepo: %v\n%s", err, f.out.String())
	}
	after, err := LoadState(f.instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Repos["app"].Cloned {
		t.Fatalf("app's state = %+v, want cloned", after.Repos["app"])
	}
	f.assertNoTrustGranted(t)
}

// clearCloneTarget removes the directory unless it is kept; a kept directory
// loses its entries and stays, and a kept path that is a symlink is left
// alone along with what it points to.
func TestClearCloneTarget(t *testing.T) {
	base := t.TempDir()
	fill := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	gone := filepath.Join(base, "gone")
	fill(gone)
	clearCloneTarget(gone, false)
	if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an unkept directory is still there: %v", err)
	}

	kept := filepath.Join(base, "kept")
	fill(kept)
	clearCloneTarget(kept, true)
	entries, err := os.ReadDir(kept)
	if err != nil {
		t.Fatalf("a kept directory is gone: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("a kept directory still holds %v", entries)
	}

	target := filepath.Join(base, "target")
	fill(target)
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	clearCloneTarget(link, true)
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("the symlink is gone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "file")); err != nil {
		t.Errorf("a file the symlink points to is gone: %v", err)
	}
}
