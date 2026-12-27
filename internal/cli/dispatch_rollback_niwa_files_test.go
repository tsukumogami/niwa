package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Issue 1054: a failed dispatch launch rolls back the instance it
// provisioned, and the rollback asks the removal rule first. The plugin
// pre-warm writes .claude/settings.local.json at the instance root during
// provisioning, and the rule's outside check counted that file as work
// outside every repository, so the rollback kept every instance whose
// workspace declares plugins. These tests use the dispatch fakes with the
// real destroy, a pre-warm stand-in in provisioning (provisionWithPrewarm)
// and a launch that fails: no Claude daemon and no GitHub. They mutate
// package globals and the working directory, so none of them runs in
// parallel.

// failedPrewarmedDispatch runs one dispatch whose instance is provisioned
// with the pre-warmed settings file and whose launch fails. atLaunch, when
// set, runs on the instance as the launch is attempted, after everything
// dispatch writes before it. It returns the instance and the dispatch's
// output, its error text included.
func failedPrewarmedDispatch(t *testing.T, atLaunch func(inst string)) (string, string) {
	t.Helper()
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	destroyInstanceFunc = realDestroyInstance // installDispatchFakes restores the original
	claudeListingOnPath(t)
	provisionWithPrewarm(t)
	dispatchLaunch = func(_ context.Context, req launchRequest) error {
		if atLaunch != nil {
			atLaunch(req.InstanceDir)
		}
		return errors.New("launch boom")
	}

	stdout, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatal("dispatch succeeded, want the launch error")
	}
	if f.instancePath == "" {
		t.Fatal("the dispatch provisioned nothing")
	}
	return f.instancePath, stdout + stderr + err.Error()
}

// assertDispatchKept checks the failed dispatch kept its instance and named
// want in its output.
func assertDispatchKept(t *testing.T, inst, out, want string) {
	t.Helper()
	if _, err := os.Stat(inst); err != nil {
		t.Fatalf("the instance is gone, want it kept: %v\n%s", err, out)
	}
	if !strings.Contains(out, "niwa: kept "+filepath.Base(inst)+":") {
		t.Fatalf("the failed dispatch's output has no kept line:\n%s", out)
	}
	if !strings.Contains(out, want) {
		t.Errorf("the kept line doesn't name %q:\n%s", want, out)
	}
	if !strings.Contains(out, instanceKeptClause) && strings.Contains(out, instanceRemovedClause) {
		t.Errorf("the error says the kept instance was removed:\n%s", out)
	}
}

// An instance holding only what niwa wrote (provisioning, the pre-warm and
// dispatch's own records) is removed by the rollback.
func TestDispatchRollback1054_AnInstanceHoldingOnlyNiwasFilesIsRemoved(t *testing.T) {
	inst, out := failedPrewarmedDispatch(t, func(inst string) {
		got, err := os.ReadFile(filepath.Join(inst, filepath.FromSlash(prewarmedLocalSettingsRel)))
		if err != nil || string(got) != prewarmLocalSettings {
			t.Errorf("the instance doesn't hold the pre-warmed %s at launch (%v)", prewarmedLocalSettingsRel, err)
		}
	})
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Fatalf("the rollback kept the instance on niwa's own files (stat err %v):\n%s", err, out)
	}
	if strings.Contains(out, "niwa: kept ") {
		t.Errorf("the failed dispatch reports a kept instance:\n%s", out)
	}
}

// Once something other than niwa changes the pre-warmed file, it is work,
// and the rollback keeps the instance on it.
func TestDispatchRollback1054_AChangedPrewarmedFileKeepsTheInstance(t *testing.T) {
	inst, out := failedPrewarmedDispatch(t, func(inst string) {
		writeTestFile(t, filepath.Join(inst, filepath.FromSlash(prewarmedLocalSettingsRel)),
			"{\n  \"enabledPlugins\": {\n    \"shirabe@shirabe\": true\n  },\n  \"permissions\": {\n    \"allow\": [\"Bash(make:*)\"]\n  }\n}\n")
	})
	assertDispatchKept(t, inst, out, prewarmedLocalSettingsRel)
}

// A link put where the pre-warmed file was isn't niwa's file, whatever it
// points at.
func TestDispatchRollback1054_AReplacedPrewarmedFileKeepsTheInstance(t *testing.T) {
	inst, out := failedPrewarmedDispatch(t, func(inst string) {
		path := filepath.Join(inst, filepath.FromSlash(prewarmedLocalSettingsRel))
		elsewhere := filepath.Join(t.TempDir(), "settings.local.json")
		writeTestFile(t, elsewhere, prewarmLocalSettings)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, path); err != nil {
			t.Fatal(err)
		}
	})
	assertDispatchKept(t, inst, out, prewarmedLocalSettingsRel)
}

// Any other file outside every repository, one under .claude beside the
// pre-warmed file included, keeps the instance, and the kept line names it
// and not niwa's file.
func TestDispatchRollback1054_AnExtraFileKeepsTheInstance(t *testing.T) {
	inst, out := failedPrewarmedDispatch(t, func(inst string) {
		writeTestFile(t, filepath.Join(inst, ".claude", "notes.md"), "a note\n")
	})
	assertDispatchKept(t, inst, out, ".claude/notes.md")
	if strings.Contains(out, prewarmedLocalSettingsRel) {
		t.Errorf("the kept line still names niwa's own file:\n%s", out)
	}
}

// A repository holding a commit no remote holds keeps the instance.
func TestDispatchRollback1054_UnpushedWorkKeepsTheInstance(t *testing.T) {
	inst, out := failedPrewarmedDispatch(t, func(inst string) {
		fakePRClone(t, filepath.Join(inst, "scratch"))
	})
	assertDispatchKept(t, inst, out, "scratch")
}

// A repository whose configuration the check flags keeps the instance, even
// when everything in it is pushed, and the flagged driver never runs.
func TestDispatchRollback1054_AFlaggedCloneConfigKeepsTheInstance(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
	inst, out := failedPrewarmedDispatch(t, func(inst string) {
		remote := filepath.Join(canonicalTempDir(t), "app.git")
		passGit(t, inst, "init", "-q", "--bare", "-b", "main", remote)
		passGit(t, remote, "config", "receive.autogc", "false") // see gitquiet.Env
		src := filepath.Join(canonicalTempDir(t), "seed")
		passGit(t, inst, "init", "-q", "-b", "main", src)
		writeTestFile(t, filepath.Join(src, "README"), "hi\n")
		passGit(t, src, "add", "README")
		passGit(t, src, "commit", "-q", "-m", "init")
		passGit(t, src, "push", "-q", remote, "main")
		clone := filepath.Join(inst, "alpha", "app")
		passGit(t, inst, "clone", "-q", remote, clone)
		passGit(t, clone, "config", "core.fsmonitor", markerScript(t, marker))
	})
	assertNoMarker(t, marker)
	assertDispatchKept(t, inst, out, "core.fsmonitor")
}
