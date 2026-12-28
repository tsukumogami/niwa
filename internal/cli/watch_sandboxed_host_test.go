package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/watch"
)

const (
	ownSettingsCanary = "made-up-command-x7"
	ownSettingsBad    = `{"sandbox":{"excludedCommands":["` + ownSettingsCanary + `"]}}`
)

// useSandboxedHostCheck puts the real check in, over a made-up home, made-up
// folders for the host's managed settings and a stand-in for claude, which is
// never started. It returns the home and the managed folder.
func useSandboxedHostCheck(t *testing.T, version string, versionErr error) (home, managed string) {
	t.Helper()
	home, managed = t.TempDir(), t.TempDir()
	prevCheck, prevHome, prevDirs, prevLook, prevVersion := checkSandboxedHostFunc, reviewHomeDir, managedSettingsDirs, provision.LookClaude, retaskClaudeVersionFunc
	t.Cleanup(func() {
		checkSandboxedHostFunc, reviewHomeDir, managedSettingsDirs, provision.LookClaude, retaskClaudeVersionFunc = prevCheck, prevHome, prevDirs, prevLook, prevVersion
	})
	checkSandboxedHostFunc = checkSandboxedHost
	reviewHomeDir = func() (string, error) { return home, nil }
	managedSettingsDirs = []string{filepath.Join(managed, "none"), managed}
	provision.LookClaude = func() (string, error) { return "/no-such-claude", nil }
	retaskClaudeVersionFunc = func(context.Context, string) (string, error) { return version, versionErr }
	return home, managed
}

func TestCheckSandboxedHost(t *testing.T) {
	const good = "2.1.290 (Claude Code)"
	for name, tc := range map[string]struct {
		version string
		verErr  error
		setup   func(t *testing.T, home, managed string) string // the file the refusal names
		want    string
	}{
		"nothing set": {good, nil, nil, ""},
		"harmless files": {good, nil, func(t *testing.T, home, managed string) string {
			writeTestFile(t, filepath.Join(home, ".claude", "settings.json"), `{"sandbox":{"excludedCommands":[]}}`)
			writeTestFile(t, filepath.Join(managed, "managed-settings.json"), `{}`)
			return ""
		}, ""},
		"the home's settings": {good, nil, func(t *testing.T, home, _ string) string {
			path := filepath.Join(home, ".claude", "settings.json")
			writeTestFile(t, path, ownSettingsBad)
			return path
		}, "sandbox.excludedCommands"},
		"the config folder's settings": {good, nil, func(t *testing.T, _, _ string) string {
			dir := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			writeTestFile(t, filepath.Join(dir, "settings.json"), ownSettingsBad)
			return filepath.Join(dir, "settings.json")
		}, "sandbox.excludedCommands"},
		"the home's settings beside a config folder": {good, nil, func(t *testing.T, home, _ string) string {
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			writeTestFile(t, filepath.Join(home, ".claude", "settings.json"), ownSettingsBad)
			return ""
		}, ""},
		"a relative config folder": {good, nil, func(t *testing.T, _, _ string) string {
			t.Setenv("CLAUDE_CONFIG_DIR", "some/where")
			return ""
		}, "CLAUDE_CONFIG_DIR"},
		"the host's managed settings": {good, nil, func(t *testing.T, _, managed string) string {
			path := filepath.Join(managed, "managed-settings.json")
			writeTestFile(t, path, ownSettingsBad)
			return path
		}, "sandbox.excludedCommands"},
		"a managed drop-in": {good, nil, func(t *testing.T, _, managed string) string {
			path := filepath.Join(managed, "managed-settings.d", "10-x.json")
			writeTestFile(t, path, ownSettingsBad)
			return path
		}, "sandbox.excludedCommands"},
		"a managed drop-in that turns hooks off": {good, nil, func(t *testing.T, _, managed string) string {
			path := filepath.Join(managed, "managed-settings.d", "10-x.json")
			writeTestFile(t, path, `{"disableAllHooks":true}`)
			return path
		}, "disableAllHooks"},
		"the home's settings with the sandbox off": {good, nil, func(t *testing.T, home, _ string) string {
			writeTestFile(t, filepath.Join(home, ".claude", "settings.json"), `{"sandbox":{"enabled":false},"disableAllHooks":true}`)
			return ""
		}, ""},
		"managed drop-ins that can't be listed": {good, nil, func(t *testing.T, _, managed string) string {
			path := filepath.Join(managed, "managed-settings.d")
			writeTestFile(t, path, "")
			return path
		}, "can't be read"},
		"a later build":             {"2.2.0 (Claude Code)", nil, nil, ""},
		"a build before the floor":  {"2.1.289 (Claude Code)", nil, nil, "2.1.289 is older than 2.1.290"},
		"no version":                {"what?", nil, nil, "version can't be read"},
		"a version that won't come": {good, errors.New("exit status 1"), nil, "version can't be read"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			home, managed := useSandboxedHostCheck(t, tc.version, tc.verErr)
			path := ""
			if tc.setup != nil {
				path = tc.setup(t, home, managed)
			}
			err := checkSandboxedHost(t.Context())
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), path) {
				t.Fatalf("err = %v, want it to say %q and name %q", err, tc.want, path)
			}
			if strings.Contains(err.Error(), ownSettingsCanary) {
				t.Errorf("the refusal quotes the file: %v", err)
			}
		})
	}
	t.Run("no claude", func(t *testing.T) {
		useSandboxedHostCheck(t, good, nil)
		provision.LookClaude = func() (string, error) { return "", errors.New("not in PATH") }
		if err := checkSandboxedHost(t.Context()); err == nil {
			t.Error("a host with no claude passed")
		}
	})
}

// Every review plan asks, so a pass, a follow-up, a wake and an open do; with
// the sandbox off there is no plan, and nothing of the person's is looked at.
func TestReviewPlanChecksTheHost(t *testing.T) {
	prevCap, prevCheck := sandboxCapabilityCheck, checkSandboxedHostFunc
	t.Cleanup(func() { sandboxCapabilityCheck, checkSandboxedHostFunc = prevCap, prevCheck })
	sandboxCapabilityCheck = func(context.Context) error { return nil }
	boom := errors.New("the host's own words")
	checkSandboxedHostFunc = func(context.Context) error { return boom }
	if _, err := resolveReviewPlan(t.Context(), "required"); !errors.Is(err, boom) {
		t.Errorf("required: err = %v, want %v", err, boom)
	}
	if _, err := resolveReviewPlan(t.Context(), "off"); !errors.Is(err, errSandboxOff) {
		t.Errorf("off: err = %v, want %v", err, errSandboxOff)
	}
}

// With watch_sandbox = "off" nothing is staged, woken or opened, and each
// refusal names the setting and the command that puts it back.
func TestSandboxOffRunsNoSession(t *testing.T) {
	setOff := func(t *testing.T) {
		t.Helper()
		// The fixture's workspace is registered in the same file.
		path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml")
		cfg, err := config.LoadGlobalConfigFrom(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Global.WatchSandbox = "off"
		if err := config.SaveGlobalConfigTo(path, cfg); err != nil {
			t.Fatal(err)
		}
		prev := reviewFollowupPlanFunc
		reviewFollowupPlanFunc = resolveFollowupPlan
		t.Cleanup(func() { reviewFollowupPlanFunc = prev })
	}
	says := func(t *testing.T, got string) {
		t.Helper()
		if !strings.Contains(got, `watch_sandbox is "off"`) || !strings.Contains(got, "niwa config unset watch-sandbox") {
			t.Errorf("the refusal doesn't name the setting and the command that puts it back: %s", got)
		}
	}
	t.Run("stage", func(t *testing.T) {
		e := newCapPassEnv(t, 2, "")
		setOff(t)
		cmd, _, _ := newWatchCharCmd()
		err := runWatchOnce(cmd, nil)
		if err == nil {
			t.Fatal("the pass went on")
		}
		says(t, err.Error())
		if got := e.stagedNumbers(t); e.provisions != 0 || e.launches != 0 || len(got) != 0 {
			t.Errorf("%d instances, %d launches, %v staged; want none", e.provisions, e.launches, got)
		}
	})
	t.Run("wake", func(t *testing.T) {
		f := newReviewWakeFixture(t, true, nil)
		f.turnOn(t)
		setOff(t)
		says(t, f.pass(t))
		f.assertNothingSent(t)
	})
	t.Run("open a review", func(t *testing.T) {
		f := newWatchContinueFixture(t, true, nil)
		setOff(t)
		rec, err := watch.LoadStagedRecord(f.root, watchContinueHandle)
		if err != nil {
			t.Fatal(err)
		}
		if err = checkOpenContained(t.Context(), rec, nil); err == nil {
			t.Fatal("open went on")
		}
		says(t, err.Error())
	})
	t.Run("open a document session", func(t *testing.T) {
		f := setupDecide(t)
		setOff(t)
		_, attached, err := f.openDocument(t)
		if err == nil || len(attached) != 0 {
			t.Fatalf("attached %v, err %v; want a refusal", attached, err)
		}
		says(t, err.Error())
		if strings.Contains(err.Error(), "watch discard") {
			t.Errorf("err = %v, want nothing about discarding: the setting can be put back", err)
		}
	})
}

// One pass over several pull requests refuses once, before it stages any.
func TestPassRefusesOwnSandboxSettingsOnce(t *testing.T) {
	e := newCapPassEnv(t, 3, "")
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"), "[global]\nwatch_sandbox = \"required\"\n")
	prev := sandboxCapabilityCheck
	sandboxCapabilityCheck = func(context.Context) error { return nil }
	t.Cleanup(func() { sandboxCapabilityCheck = prev })
	home, _ := useSandboxedHostCheck(t, "2.1.290 (Claude Code)", nil)
	path := filepath.Join(home, ".claude", "settings.json")
	writeTestFile(t, path, ownSettingsBad)

	cmd, out, errOut := newWatchCharCmd()
	err := runWatchOnce(cmd, nil)
	if err == nil {
		t.Fatal("the pass went on")
	}
	all := out.String() + errOut.String() + err.Error()
	if n := strings.Count(all, "sandbox.excludedCommands"); n != 1 || !strings.Contains(all, path) || !strings.Contains(all, "Take") {
		t.Errorf("the key is named %d times, want once with its file and what to do:\n%s", n, all)
	}
	if strings.Contains(all, ownSettingsCanary) {
		t.Errorf("the pass quotes the file:\n%s", all)
	}
	if got := e.stagedNumbers(t); e.provisions != 0 || e.launches != 0 || len(got) != 0 {
		t.Errorf("%d instances, %d launches, %v staged; want none", e.provisions, e.launches, got)
	}
}

// open asks for a document session too, keeps it, and says what to fix.
func TestOpenDocumentChecksTheHost(t *testing.T) {
	f := setupDecide(t)
	home, _ := useSandboxedHostCheck(t, "2.1.290 (Claude Code)", nil)
	path := filepath.Join(home, ".claude", "settings.json")
	writeTestFile(t, path, ownSettingsBad)
	_, attached, err := f.openDocument(t)
	if err == nil || len(attached) != 0 {
		t.Fatalf("attached %v, err %v; want a refusal", attached, err)
	}
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "run niwa watch open "+f.rec.Handle+" again") || strings.Contains(err.Error(), "watch discard") {
		t.Errorf("err = %v, want it to name the file and to open again, not to discard", err)
	}
}

// The wake pass names the key and its file, and stops and sends nothing.
func TestWakePassNamesWhatTheHostCheckRefuses(t *testing.T) {
	f := newReviewWakeFixture(t, true, nil)
	f.turnOn(t)
	prev := reviewFollowupPlanFunc
	t.Cleanup(func() { reviewFollowupPlanFunc = prev })
	reviewFollowupPlanFunc = func(context.Context) (reviewPlan, error) {
		return reviewPlan{}, errors.New("/made-up/settings.json sets sandbox.excludedCommands")
	}
	if out := f.pass(t); !strings.Contains(out, "/made-up/settings.json sets sandbox.excludedCommands") {
		t.Errorf("the pass doesn't say what stops the wake:\n%s", out)
	}
	f.assertNothingSent(t)
}

// An entry at the top of the file system that the recorded list doesn't close
// stops every way a session runs again. The sessions here were staged with a
// list short of one entry, as after a disk was mounted, and pass every other
// check.
func TestNewTopEntryStopsASession(t *testing.T) {
	const missing = "/home"
	stageWithoutTop(t, missing)
	record := func(t *testing.T, root string) watch.StagedRecord {
		t.Helper()
		rec, err := watch.LoadStagedRecord(root, watchContinueHandle)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	want := missing + " wasn't there when the session was staged"
	says := func(t *testing.T, what, got string) {
		t.Helper()
		if !strings.Contains(got, want) {
			t.Errorf("%s doesn't say %q: %s", what, want, got)
		}
	}
	t.Run("open a review", func(t *testing.T) {
		f := newWatchContinueFixture(t, true, nil)
		rec := record(t, f.root)
		prev := reviewFollowupPlanFunc
		reviewFollowupPlanFunc = func(context.Context) (reviewPlan, error) { return reviewPlan{sandbox: true}, nil }
		t.Cleanup(func() { reviewFollowupPlanFunc = prev })
		err := checkOpenContained(t.Context(), rec, nil)
		if err == nil {
			t.Fatal("open went on")
		}
		says(t, "open", err.Error())

		o := newWatchOpenFixture(t)
		o.containedErr = err
		_, err = o.open(t, &fakeWatchOpenClient{requested: requestedPR(7), fakeFreshnessClient: fakeFreshnessClient{headByNum: map[int]github.PullHead{7: {SHA: "aaaa111"}}}})
		if err == nil || len(o.attached) != 0 || !o.recordKept(t) || !strings.Contains(err.Error(), "watch discard") {
			t.Errorf("attached %v, err %v; want a refusal that keeps the review", o.attached, err)
		}
	})
	t.Run("open a document session", func(t *testing.T) {
		f := setupDecide(t)
		_, attached, err := f.openDocument(t)
		if err == nil || len(attached) != 0 {
			t.Fatalf("attached %v, err %v; want a refusal", attached, err)
		}
		says(t, "open", err.Error())
	})
	t.Run("a follow-up", func(t *testing.T) {
		f := newFollowupFixture(t, true, nil)
		_, _, err := f.followup(t, false, false)
		if err == nil {
			t.Fatal("the follow-up went on")
		}
		says(t, "the follow-up", err.Error())
		if stops, rms, wakes := actionCount(f.calls(t)); stops+rms+wakes != 0 {
			t.Errorf("%d stops, %d removals and %d wakes, want none", stops, rms, wakes)
		}
	})
	t.Run("a wake", func(t *testing.T) {
		f := newReviewWakeFixture(t, true, nil)
		f.turnOn(t)
		out := f.pass(t)
		if !strings.Contains(out, "not woken") {
			t.Errorf("the pass says:\n%s", out)
		}
		f.assertHeld(t, retaskSettingsDrift)
		f.assertNothingSent(t)
		// A pass gives the reason's word alone. That the missing entry is the
		// cause shows in the same review staged with it on the list: it's woken.
		placesLeaveOut = ""
		whole := newReviewWakeFixture(t, true, nil)
		whole.turnOn(t)
		whole.pass(t)
		whole.assertDelivered(t)
		placesLeaveOut = missing
	})
	t.Run("a continuation", func(t *testing.T) {
		f := newWatchContinueFixture(t, true, nil)
		err := reviewWakePrecheck(f.inst, record(t, f.root))
		if err == nil {
			t.Fatal("the continuation went on")
		}
		says(t, "the defer line", err.Error())
	})
	t.Run("the gate after the stop and the fetch", func(t *testing.T) {
		f := newWatchContinueFixture(t, true, nil)
		_, err := runReviewWakeGate(io.Discard, f.inst, record(t, f.root), true, nil, snapshotReviewSettings(f.inst))
		if err == nil {
			t.Fatal("the gate let the session run")
		}
		says(t, "the defer line", err.Error())
	})
}
