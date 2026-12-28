package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// These tests continue a session in a directory other than its instance root
// in a workspace that declares a tool gate: retask and resume start it there
// only when the gate is in force there.

const startDirGateScript = "#!/bin/sh\nexit 0\n"

// declareStartDirGate adds two PreToolUse hooks to the workspace at root: one
// declared with a matcher, and one found under hooks/.
func declareStartDirGate(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, config.ConfigDir)
	path := filepath.Join(dir, config.ConfigFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, "\n[[claude.hooks.pre_tool_use]]\nmatcher = \"Bash\"\nscripts = [\"hooks/pre_tool_use/gate.sh\"]\n"...)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gate.sh", "every-tool.sh"} {
		writeTestFile(t, filepath.Join(dir, "hooks", "pre_tool_use", name), startDirGateScript)
	}
}

// startDirClone makes the fixture's repo under the instance and returns it. It
// is trusted in Claude Code, so a worktree of it can be started in.
func startDirClone(t *testing.T, inst string) string {
	t.Helper()
	clone := filepath.Join(inst, "tools", "app")
	if _, err := os.Stat(clone); err != nil {
		scanInitGitRepoForCLITest(t, clone)
		trustDir(t, clone)
	}
	return clone
}

// addGitWorktree makes a worktree of the fixture's repo at path with git
// alone, as anything but niwa does.
func addGitWorktree(t *testing.T, inst, path string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", startDirClone(t, inst), "worktree", "add", "-b", "wt-"+filepath.Base(path), path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	return path
}

// startDirWorktreeID is the id of the worktree addNiwaWorktree makes.
const startDirWorktreeID = "abcd1234"

// installStartDirHooks has niwa's own installer write the Claude Code settings
// and hooks of the fixture's repo into dir, a worktree or the clone.
func installStartDirHooks(t *testing.T, root, inst, dir string) {
	t.Helper()
	configDir := filepath.Join(root, config.ConfigDir)
	parsed, err := config.Load(filepath.Join(configDir, config.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.ApplyToWorktree(parsed.Config, configDir, inst, dir, "tools", "app", "fix", "wt-app-"+startDirWorktreeID, workspace.WorktreeApplyOptions{Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
}

// addNiwaWorktree makes a worktree as niwa does: its record, and its Claude
// Code settings and hooks.
func addNiwaWorktree(t *testing.T, root, inst string) string {
	t.Helper()
	wt := addGitWorktree(t, inst, filepath.Join(inst, ".niwa", "worktrees", "app-"+startDirWorktreeID))
	installStartDirHooks(t, root, inst, wt)
	sessions := filepath.Join(inst, ".niwa", "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	state := worktree.NewSessionLifecycleState(startDirWorktreeID, "app", "fix", "", wt, "wt-app-"+startDirWorktreeID)
	if err := worktree.WriteSessionLifecycleState(sessions, state); err != nil {
		t.Fatal(err)
	}
	return wt
}

// applyStartDirWorktree runs niwa worktree apply on addNiwaWorktree's worktree
// from inside its instance.
func applyStartDirWorktree(t *testing.T, inst string) {
	t.Helper()
	t.Chdir(inst)
	cmd := &cobra.Command{}
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := runSessionApply(cmd, []string{startDirWorktreeID}); err != nil {
		t.Fatalf("niwa worktree apply: %v", err)
	}
}

// startDirScript is where the workspace at root keeps a hook script.
func startDirScript(root, name string) string {
	return filepath.Join(root, config.ConfigDir, "hooks", "pre_tool_use", name)
}

// startDirCase is a directory a session's transcript can belong to. missing
// is what the refusal says about it, empty for one that is accepted.
type startDirCase struct {
	name    string
	dir     func(t *testing.T, root, inst string) string
	missing string
	// cleared is a refusal niwa worktree apply lifts, with the command that
	// runs it in the refusal.
	cleared bool
	// noHooks is a workspace that declares none.
	noHooks bool
}

// declare sets up the workspace's hooks for the case.
func (c startDirCase) declare(t *testing.T, root string) {
	t.Helper()
	if !c.noHooks {
		declareStartDirGate(t, root)
	}
}

// assertRemedy checks what the refusal msg says to do, and, for a cleared
// case, does it.
func (c startDirCase) assertRemedy(t *testing.T, msg, inst string) {
	t.Helper()
	command := "cd " + shellword.Token(inst) + " && niwa worktree apply " + startDirWorktreeID
	if got := strings.Contains(msg, command); got != c.cleared {
		t.Errorf("names %q: %v, want %v, in %q", command, got, c.cleared, msg)
	}
	if c.cleared {
		applyStartDirWorktree(t, inst)
	}
}

func startDirCases() []startDirCase {
	settings := func(wt string) string { return filepath.Join(wt, ".claude", "settings.local.json") }
	gate := func(wt string) string { return filepath.Join(wt, ".claude", "hooks", "pre_tool_use", "gate.local.sh") }
	edited := func(change func(t *testing.T, wt string)) func(*testing.T, string, string) string {
		return func(t *testing.T, root, inst string) string {
			wt := addNiwaWorktree(t, root, inst)
			change(t, wt)
			return wt
		}
	}
	replace := func(t *testing.T, path, old, new string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), old) {
			t.Fatalf("%s doesn't hold %q:\n%s", path, old, data)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// changeGate edits the workspace's gate script, as a person does before
	// any apply.
	changeGate := func(t *testing.T, root string) {
		t.Helper()
		writeTestFile(t, startDirScript(root, "gate.sh"), "#!/bin/sh\n# changed\nexit 0\n")
	}
	// installed is a worktree and the clone, both with the hooks the
	// workspace has now.
	installed := func(t *testing.T, root, inst string) string {
		t.Helper()
		wt := addNiwaWorktree(t, root, inst)
		installStartDirHooks(t, root, inst, startDirClone(t, inst))
		return wt
	}
	const gateMissing = "no PreToolUse hook .claude/hooks/pre_tool_use/gate.local.sh for Bash"
	const gateDiffers = "gate.local.sh for Bash isn't the one the workspace configuration has"
	return []startDirCase{
		{name: "niwa's worktree", dir: addNiwaWorktree},
		{name: "a git worktree in the repo", dir: func(t *testing.T, root, inst string) string {
			return addGitWorktree(t, inst, filepath.Join(inst, "tools", "app", ".claude", "worktrees", "fix"))
		}, missing: gateMissing},
		{name: "a git worktree among niwa's", dir: func(t *testing.T, root, inst string) string {
			return addGitWorktree(t, inst, filepath.Join(inst, ".niwa", "worktrees", "app-abcd1234"))
		}, missing: gateMissing},
		{name: "the group's folder", dir: func(t *testing.T, root, inst string) string {
			return filepath.Dir(startDirClone(t, inst))
		}, missing: gateMissing},
		{name: "the repo's clone", dir: func(t *testing.T, root, inst string) string {
			clone := startDirClone(t, inst)
			installStartDirHooks(t, root, inst, clone)
			changeGate(t, root)
			return clone
		}},

		// A workspace that declares no PreToolUse hooks.
		{name: "niwa's worktree, no hooks declared", dir: addNiwaWorktree, noHooks: true},
		{name: "a git worktree, no hooks declared", dir: func(t *testing.T, root, inst string) string {
			return addGitWorktree(t, inst, filepath.Join(inst, ".niwa", "worktrees", "app-abcd1234"))
		}, noHooks: true},

		{name: "Claude turned off for the repo", dir: func(t *testing.T, root, inst string) string {
			path := filepath.Join(root, config.ConfigDir, config.ConfigFile)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, path, string(data)+"\n[repos.app.claude]\nenabled = false\n")
			return addNiwaWorktree(t, root, inst)
		}, missing: "turns Claude off for app"},

		// The workspace's gate changed after the hooks were installed.
		{name: "a changed gate, nothing applied", dir: func(t *testing.T, root, inst string) string {
			wt := installed(t, root, inst)
			changeGate(t, root)
			return wt
		}},
		{name: "a changed gate, the worktree applied", dir: func(t *testing.T, root, inst string) string {
			wt := installed(t, root, inst)
			changeGate(t, root)
			applyStartDirWorktree(t, inst)
			return wt
		}},
		{name: "a changed gate, the instance applied", dir: func(t *testing.T, root, inst string) string {
			wt := installed(t, root, inst)
			changeGate(t, root)
			installStartDirHooks(t, root, inst, startDirClone(t, inst))
			return wt
		}, missing: gateDiffers, cleared: true},
		{name: "one hook from each version", dir: func(t *testing.T, root, inst string) string {
			wt := installed(t, root, inst)
			changeGate(t, root)
			const other = "#!/bin/sh\n# changed too\nexit 0\n"
			writeTestFile(t, startDirScript(root, "every-tool.sh"), other)
			if err := os.WriteFile(filepath.Join(filepath.Dir(gate(wt)), "every-tool.local.sh"), []byte(other), 0o755); err != nil {
				t.Fatal(err)
			}
			return wt
		}, missing: gateDiffers, cleared: true},
		{name: "an empty script in the clone too", dir: func(t *testing.T, root, inst string) string {
			wt := installed(t, root, inst)
			for _, dir := range []string{wt, startDirClone(t, inst)} {
				if err := os.Truncate(gate(dir), 0); err != nil {
					t.Fatal(err)
				}
			}
			return wt
		}, missing: gateDiffers, cleared: true},

		{name: "settings that don't parse", dir: edited(func(t *testing.T, wt string) {
			writeTestFile(t, settings(wt), "{")
		}), missing: "settings can't be read", cleared: true},
		{name: "the repo's settings don't parse", dir: edited(func(t *testing.T, wt string) {
			writeTestFile(t, filepath.Join(wt, ".claude", "settings.json"), "{")
		}), missing: "settings can't be read"},
		{name: "hooks turned off", dir: edited(func(t *testing.T, wt string) {
			writeTestFile(t, filepath.Join(wt, ".claude", "settings.json"), `{"disableAllHooks":true}`)
		}), missing: "turns hooks off"},
		{name: "another matcher", dir: edited(func(t *testing.T, wt string) {
			replace(t, settings(wt), `"Bash"`, `"Read"`)
		}), missing: gateMissing, cleared: true},
		{name: "an event Claude Code doesn't know", dir: edited(func(t *testing.T, wt string) {
			replace(t, settings(wt), `"PreToolUse"`, `"pretooluse"`)
		}), missing: gateMissing, cleared: true},
		{name: "a script that is neither version", dir: func(t *testing.T, root, inst string) string {
			wt := installed(t, root, inst)
			if err := os.WriteFile(gate(wt), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			return wt
		}, missing: gateDiffers, cleared: true},
		{name: "an empty script", dir: func(t *testing.T, root, inst string) string {
			wt := installed(t, root, inst)
			if err := os.Truncate(gate(wt), 0); err != nil {
				t.Fatal(err)
			}
			return wt
		}, missing: gateDiffers, cleared: true},
		{name: "a script that can't run", dir: func(t *testing.T, root, inst string) string {
			wt := installed(t, root, inst)
			if err := os.Chmod(gate(wt), 0o644); err != nil {
				t.Fatal(err)
			}
			return wt
		}, missing: "isn't executable", cleared: true},
		{name: "a script that is gone", dir: edited(func(t *testing.T, wt string) {
			if err := os.Remove(gate(wt)); err != nil {
				t.Fatal(err)
			}
		}), missing: "can't be read", cleared: true},
	}
}

func assertNamesStartDir(t *testing.T, msg, dir, missing string) {
	t.Helper()
	for _, want := range []string{dir, missing} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q doesn't hold %q", msg, want)
		}
	}
}

// TestRetaskNeedsTheGateWhereItWakes: a worker whose transcript belongs to a
// directory without the workspace's PreToolUse hooks is refused before
// anything is stopped.
func TestRetaskNeedsTheGateWhereItWakes(t *testing.T) {
	for _, c := range startDirCases() {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			c.declare(t, rf.root)
			dir := c.dir(t, rf.root, rf.instancePath())
			moveTranscript(t, rf.home, rf.instancePath(), dir, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
			_, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			if c.missing != "" {
				msg := assertRefusal(t, err, resumeTestInstance, retaskHooksMissing)
				assertNamesStartDir(t, msg, dir, c.missing)
				rf.assertNoAction(t)
				c.assertRemedy(t, msg, rf.instancePath())
				if !c.cleared {
					return
				}
				_, stderr, err = rf.run(t, resumeTestInstance, retaskTestPrompt)
			}
			if err != nil {
				t.Fatalf("retask: %v\n%s", err, stderr)
			}
			rf.assertWokeIn(t, dir)
		})
	}
}

// TestRetaskNeedsTheGateAfterAMove: the two later looks make the same check.
// One that finds the worker moved before the stop stops nothing, and the one
// after the stop says the worker is stopped and wakes nothing.
func TestRetaskNeedsTheGateAfterAMove(t *testing.T) {
	move := func(t *testing.T, rf *retaskFixture) string {
		dir := addGitWorktree(t, rf.instancePath(), filepath.Join(rf.instancePath(), ".niwa", "worktrees", "app-abcd1234"))
		moveTranscript(t, rf.home, rf.instancePath(), dir, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
		return dir
	}
	t.Run("before the stop", func(t *testing.T) {
		rf := newRetaskFixture(t, endedWorkingWorker)
		declareStartDirGate(t, rf.root)
		var dir string
		beforeListing(t, 2, func() { dir = move(t, rf) })
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskHooksMissing)
		if dir == "" {
			t.Fatal("retask refused before its second check")
		}
		assertNamesStartDir(t, msg, dir, "no PreToolUse hook")
		if s, r, w := actionCount(rf.stubCalls(t)); s+r+w != 0 {
			t.Errorf("%d stop, %d rm and %d wake calls, want none", s, r, w)
		}
	})
	t.Run("during the stop", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		declareStartDirGate(t, rf.root)
		var dir string
		inner := stopSessionFunc
		t.Cleanup(func() { stopSessionFunc = inner })
		stopSessionFunc = func(ctx context.Context, short string) error {
			dir = move(t, rf)
			return inner(ctx, short)
		}
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskHooksMissing)
		assertNamesStartDir(t, msg, dir, "no PreToolUse hook")
		if !strings.Contains(msg, "stopped") {
			t.Errorf("%q doesn't say the worker is stopped", msg)
		}
		if _, _, w := actionCount(rf.stubCalls(t)); w != 0 {
			t.Errorf("%d wake calls, want none", w)
		}
	})
}

// TestRetaskRefusalAfterAMoveSaysCallsUnread: a refusal from the look after
// the stop says the open calls couldn't be read when they can't be where the
// transcript is by then, whatever the read before the stop found.
func TestRetaskRefusalAfterAMoveSaysCallsUnread(t *testing.T) {
	move := func(t *testing.T, rf *retaskFixture) (string, string) {
		dir := addGitWorktree(t, rf.instancePath(), filepath.Join(rf.instancePath(), ".niwa", "worktrees", "app-abcd1234"))
		return dir, moveTranscript(t, rf.home, rf.instancePath(), dir, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
	}
	toUngated := func(t *testing.T, rf *retaskFixture) string {
		_, path := move(t, rf)
		return path
	}
	for _, tc := range []struct {
		name string
		// change runs during the stop and returns the transcript's new path,
		// or "" when it has none.
		change func(t *testing.T, rf *retaskFixture) string
		// unread is whether the read before the stop fails, and unreadNow
		// whether one at the new path does.
		unread, unreadNow bool
		state             string
	}{
		{"hooks missing, readable only there", toUngated, true, false, retaskHooksMissing},
		{"hooks missing, unreadable there", toUngated, false, true, retaskHooksMissing},
		{"directory gone, readable", func(t *testing.T, rf *retaskFixture) string {
			dir, path := move(t, rf)
			if err := os.RemoveAll(dir); err != nil {
				t.Error(err)
			}
			return path
		}, true, false, retaskTranscriptDirGone},
		{"transcript gone", func(t *testing.T, rf *retaskFixture) string {
			_, path := move(t, rf)
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			return ""
		}, false, true, retaskTranscriptGone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			declareStartDirGate(t, rf.root)
			stopped, newPath := false, ""
			innerStop, innerRead := stopSessionFunc, readPendingCallsFunc
			t.Cleanup(func() { stopSessionFunc, readPendingCallsFunc = innerStop, innerRead })
			stopSessionFunc = func(ctx context.Context, short string) error {
				stopped, newPath = true, tc.change(t, rf)
				return innerStop(ctx, short)
			}
			readPendingCallsFunc = func(path string) ([]sources.PendingCall, error) {
				if stopped && path != newPath {
					t.Errorf("after the stop the calls were read at %q, want %q", path, newPath)
				}
				if (!stopped && tc.unread) || (stopped && tc.unreadNow && path != "") {
					return nil, sources.ErrPendingUnknown
				}
				return innerRead(path)
			}
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			msg := assertRefusal(t, err, resumeTestInstance, tc.state)
			if !stopped {
				t.Fatal("retask refused before the stop")
			}
			if got := strings.Contains(msg, callsUnreadNote); got != tc.unreadNow {
				t.Errorf("the refusal says the calls couldn't be read = %v, want %v: %s", got, tc.unreadNow, msg)
			}
		})
	}
}

// TestResumeNeedsTheGateWhereItStarts: resume makes the same check and
// launches nothing in a directory that fails it.
func TestResumeNeedsTheGateWhereItStarts(t *testing.T) {
	for _, c := range startDirCases() {
		t.Run(c.name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			c.declare(t, f.root)
			f.writeRecord(t, f.record())
			f.presentInstance(t)
			f.writeTranscript(t, resumeTestSessionID)
			dir := c.dir(t, f.root, f.instancePath())
			moveTranscript(t, f.home, f.instancePath(), dir, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
			launched := ""
			prev := resumeLaunchFunc
			resumeLaunchFunc = func(ctx context.Context, bin string, args []string, d string, env []string) error {
				launched = d
				return prev(ctx, bin, args, d, env)
			}
			t.Cleanup(func() { resumeLaunchFunc = prev })
			_, stderr, err := runResumeCmd(t, resumeTestInstance)
			if c.missing != "" {
				if err == nil {
					t.Fatal("resume returned no error, want a refusal")
				}
				assertNamesStartDir(t, err.Error(), dir, c.missing)
				if launched != "" || len(f.calls(t)) != 0 {
					t.Errorf("resume launched in %q", launched)
				}
				c.assertRemedy(t, err.Error(), f.instancePath())
				if !c.cleared {
					return
				}
				_, stderr, err = runResumeCmd(t, resumeTestInstance)
			}
			if err != nil {
				t.Fatalf("resume: %v\n%s", err, stderr)
			}
			if launched != dir {
				t.Errorf("resume launched in %q, want %q", launched, dir)
			}
		})
	}
}

// TestStartDirHooksComeFromTheWorkspace: what is expected is the workspace
// configuration's and its overlay's, whatever the instance holds.
func TestStartDirHooksComeFromTheWorkspace(t *testing.T) {
	setup := func(t *testing.T) (*resumeFixture, string) {
		f := newResumeFixture(t, "")
		declareStartDirGate(t, f.root)
		f.presentInstance(t)
		return f, f.instancePath()
	}
	t.Run("a config in the instance", func(t *testing.T) {
		_, inst := setup(t)
		dir := addGitWorktree(t, inst, filepath.Join(inst, ".niwa", "worktrees", "app-abcd1234"))
		writeTestFile(t, filepath.Join(inst, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"rs\"\n")
		if err := launchplan.CheckStartDirHooks(inst, dir); err == nil {
			t.Error("a config the session can write took the hooks away")
		}
	})
	t.Run("the overlay's hook", func(t *testing.T) {
		f, inst := setup(t)
		dir := addNiwaWorktree(t, f.root, inst)
		if err := launchplan.CheckStartDirHooks(inst, dir); err != nil {
			t.Fatal(err)
		}
		const url = "file:///srv/rs-overlay.git"
		overlay, err := config.OverlayDir(url)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(overlay, "workspace-overlay.toml"), "[[claude.hooks.pre_tool_use]]\nmatcher = \"Write\"\nscripts = [\"more.sh\"]\n")
		writeTestFile(t, filepath.Join(overlay, "more.sh"), startDirGateScript)
		if err := workspace.SaveState(f.root, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion, OverlayURL: url}); err != nil {
			t.Fatal(err)
		}
		if err := launchplan.CheckStartDirHooks(inst, dir); err == nil || !strings.Contains(err.Error(), "more.local.sh for Write") {
			t.Errorf("got %v, want the overlay's hook missing", err)
		}
	})
	t.Run("a config that can't be read", func(t *testing.T) {
		f, inst := setup(t)
		dir := addNiwaWorktree(t, f.root, inst)
		writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile), "[workspace")
		if err := launchplan.CheckStartDirHooks(inst, dir); err == nil || !strings.Contains(err.Error(), "workspace configuration") {
			t.Errorf("got %v, want the configuration named", err)
		}
	})
}

// TestStartDirHooksRemedyReadsTheWorktreeRecords: a worktree's record that
// holds its path and no session id still names niwa worktree apply, and records
// that can't be read name no command rather than an error.
func TestStartDirHooksRemedyReadsTheWorktreeRecords(t *testing.T) {
	for _, c := range []struct {
		name  string
		write func(t *testing.T, sessions, wt string)
		want  string
	}{
		{"a record with no session id", func(t *testing.T, sessions, wt string) {
			writeTestFile(t, filepath.Join(sessions, startDirWorktreeID+".json"), `{"v":1,"status":"active","worktree_path":"`+wt+`"}`)
		}, "&& niwa worktree apply "},
		{"records that can't be read", func(t *testing.T, sessions, _ string) {
			writeTestFile(t, sessions, "")
		}, "niwa didn't make that directory and installs no hooks there"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			declareStartDirGate(t, f.root)
			f.presentInstance(t)
			inst := f.instancePath()
			wt := addGitWorktree(t, inst, filepath.Join(inst, ".niwa", "worktrees", "app-"+startDirWorktreeID))
			c.write(t, filepath.Join(inst, ".niwa", "sessions"), wt)
			if err := launchplan.CheckStartDirHooks(inst, wt); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want it to say %q", err, c.want)
			}
		})
	}
}
