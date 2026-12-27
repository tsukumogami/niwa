package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// These tests continue a session in a directory other than its instance root
// that Claude Code's user configuration does or doesn't trust.

// trustDir has Claude Code's user configuration trust dir.
func trustDir(t *testing.T, dir string) {
	t.Helper()
	if o := claudetrust.Ensure(claudetrust.EnvFor(enginebase.HomeDir()), dir, nil, claudetrust.SourceWorkspace); !o.Trusted {
		t.Fatalf("%s isn't trusted: %s", dir, o.Warning)
	}
}

// untrust empties Claude Code's user configuration, leaving only dirs trusted.
func untrust(t *testing.T, dirs ...string) {
	t.Helper()
	if err := os.WriteFile(claudeUserConfig(t), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		trustDir(t, d)
	}
}

func claudeUserConfig(t *testing.T) string {
	t.Helper()
	path, err := claudetrust.ConfigFile(claudetrust.EnvFor(enginebase.HomeDir()))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// startDirTrustCase is a directory a session is continued in and what Claude
// Code's user configuration says by then.
type startDirTrustCase struct {
	name    string
	dir     func(t *testing.T, root, inst string) string
	refused bool
}

func startDirTrustCases() []startDirTrustCase {
	worktreeOf := func(t *testing.T, inst string) string {
		return addGitWorktree(t, inst, filepath.Join(inst, ".niwa", "worktrees", "app-abcd1234"))
	}
	group := func(t *testing.T, inst string) string {
		return filepath.Dir(startDirClone(t, inst))
	}
	return []startDirTrustCase{
		{name: "the clone is trusted", dir: func(t *testing.T, root, inst string) string {
			wt := worktreeOf(t, inst)
			untrust(t, startDirClone(t, inst))
			return wt
		}},
		{name: "the worktree is trusted", dir: func(t *testing.T, root, inst string) string {
			wt := worktreeOf(t, inst)
			untrust(t, wt)
			return wt
		}},
		{name: "a folder in a trusted worktree", dir: func(t *testing.T, root, inst string) string {
			wt := worktreeOf(t, inst)
			untrust(t, wt)
			sub := filepath.Join(wt, "cmd")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			return sub
		}},
		{name: "only the directories above the repository are trusted", dir: func(t *testing.T, root, inst string) string {
			wt := worktreeOf(t, inst)
			untrust(t, root, inst, group(t, inst), filepath.Dir(wt))
			return wt
		}, refused: true},
		{name: "a worktree outside .niwa, only a parent trusted", dir: func(t *testing.T, root, inst string) string {
			wt := addGitWorktree(t, inst, filepath.Join(inst, "elsewhere"))
			untrust(t, inst)
			return wt
		}, refused: true},
		{name: "the clone itself, only a parent trusted", dir: func(t *testing.T, root, inst string) string {
			clone := startDirClone(t, inst)
			untrust(t, inst)
			return clone
		}, refused: true},
		{name: "the configuration isn't there", dir: func(t *testing.T, root, inst string) string {
			wt := worktreeOf(t, inst)
			if err := os.Remove(claudeUserConfig(t)); err != nil {
				t.Fatal(err)
			}
			return wt
		}, refused: true},
		{name: "the configuration can't be read", dir: func(t *testing.T, root, inst string) string {
			wt := worktreeOf(t, inst)
			if err := os.WriteFile(claudeUserConfig(t), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			return wt
		}},
		{name: "in no repository, a parent trusted", dir: func(t *testing.T, root, inst string) string {
			dir := group(t, inst)
			untrust(t, root)
			return dir
		}},
		{name: "in no repository, nothing trusted", dir: func(t *testing.T, root, inst string) string {
			dir := group(t, inst)
			untrust(t)
			return dir
		}, refused: true},
	}
}

func assertNamesTrust(t *testing.T, msg, inst, dir string) {
	t.Helper()
	for _, want := range []string{
		"open Claude Code once in " + dir + " and accept its trust prompt",
		"trust_instances = true",
		"cd " + shellword.Token(inst) + " && niwa apply",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q doesn't hold %q", msg, want)
		}
	}
}

// TestRetaskNeedsTrustWhereItWakes: a worker whose transcript belongs to a
// directory Claude Code won't start in is refused before anything is stopped.
func TestRetaskNeedsTrustWhereItWakes(t *testing.T) {
	for _, c := range startDirTrustCases() {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			dir := c.dir(t, rf.root, rf.instancePath())
			moveTranscript(t, rf.home, rf.instancePath(), dir, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
			_, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			if c.refused {
				msg := assertRefusal(t, err, resumeTestInstance, retaskDirNotTrusted)
				assertNamesTrust(t, msg, rf.instancePath(), dir)
				rf.assertNoAction(t)
				return
			}
			if err != nil {
				t.Fatalf("retask: %v\n%s", err, stderr)
			}
			rf.assertWokeIn(t, dir)
		})
	}
}

// TestResumeNeedsTrustWhereItStarts: resume makes the same check and launches
// nothing in a directory that fails it.
func TestResumeNeedsTrustWhereItStarts(t *testing.T) {
	for _, c := range startDirTrustCases() {
		t.Run(c.name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			f.writeRecord(t, f.record())
			f.presentInstance(t)
			f.writeTranscript(t, resumeTestSessionID)
			dir := c.dir(t, f.root, f.instancePath())
			moveTranscript(t, f.home, f.instancePath(), dir, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
			_, stderr, err := runResumeCmd(t, resumeTestInstance)
			if c.refused {
				if err == nil {
					t.Fatal("resume returned no error, want a refusal")
				}
				assertNamesTrust(t, err.Error(), f.instancePath(), dir)
				if calls := f.calls(t); len(calls) != 0 {
					t.Errorf("resume launched %q", calls)
				}
				return
			}
			if err != nil {
				t.Fatalf("resume: %v\n%s", err, stderr)
			}
			if calls := f.calls(t); len(calls) != 1 {
				t.Errorf("%d launches, want 1", len(calls))
			}
		})
	}
}

// TestRetaskNeedsTrustAfterAMove: the two later looks make the same check. One
// that finds the worker moved to an untrusted worktree before the stop stops
// nothing, and the one after the stop says the worker is stopped and wakes
// nothing.
func TestRetaskNeedsTrustAfterAMove(t *testing.T) {
	move := func(t *testing.T, rf *retaskFixture) string {
		dir := addGitWorktree(t, rf.instancePath(), filepath.Join(rf.instancePath(), ".niwa", "worktrees", "app-abcd1234"))
		untrust(t, rf.root, rf.instancePath())
		moveTranscript(t, rf.home, rf.instancePath(), dir, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
		return dir
	}
	t.Run("before the stop", func(t *testing.T) {
		rf := newRetaskFixture(t, endedWorkingWorker)
		var dir string
		beforeListing(t, 2, func() { dir = move(t, rf) })
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskDirNotTrusted)
		if dir == "" {
			t.Fatal("retask refused before its second check")
		}
		assertNamesTrust(t, msg, rf.instancePath(), dir)
		if s, r, w := actionCount(rf.stubCalls(t)); s+r+w != 0 {
			t.Errorf("%d stop, %d rm and %d wake calls, want none", s, r, w)
		}
	})
	t.Run("during the stop", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		var dir string
		inner := stopSessionFunc
		t.Cleanup(func() { stopSessionFunc = inner })
		stopSessionFunc = func(ctx context.Context, short string) error {
			dir = move(t, rf)
			return inner(ctx, short)
		}
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskDirNotTrusted)
		assertNamesTrust(t, msg, rf.instancePath(), dir)
		if !strings.Contains(msg, "stopped") {
			t.Errorf("%q doesn't say the worker is stopped", msg)
		}
		if _, _, w := actionCount(rf.stubCalls(t)); w != 0 {
			t.Errorf("%d wake calls, want none", w)
		}
	})
}

// TestRetaskWakeRefusedForTrust: where niwa couldn't tell and Claude Code then
// refuses the wake, the error names the cause, that the worker is stopped and
// that Claude Code saved the task, and doesn't suggest sending it again. At
// the instance root a failed wake reads as it always did.
func TestRetaskWakeRefusedForTrust(t *testing.T) {
	t.Run("worktree", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		setKnob(t, rf, "WAKE", "untrusted")
		dir := addGitWorktree(t, rf.instancePath(), filepath.Join(rf.instancePath(), ".niwa", "worktrees", "app-abcd1234"))
		if err := os.WriteFile(claudeUserConfig(t), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		moveTranscript(t, rf.home, rf.instancePath(), dir, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskWakeUnconfirmed)
		assertNamesTrust(t, msg, rf.instancePath(), dir)
		for _, want := range []string{"the worker is stopped", "doesn't trust " + dir, "reported saving the task", "could deliver it twice"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%q doesn't hold %q", msg, want)
			}
		}
		if strings.Contains(msg, "before sending it again") {
			t.Errorf("%q suggests sending the task again", msg)
		}
	})
	t.Run("instance root", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		setKnob(t, rf, "WAKE", "untrusted")
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskWakeUnconfirmed)
		if strings.Contains(msg, "trust_instances") || strings.Contains(msg, "reported saving") {
			t.Errorf("a failed wake at the root reads %q", msg)
		}
	})
}

// TestResumeLaunchRefusedForTrust: resume's launch error says the same, and
// claims no saved task, since Claude Code's answer to it names none.
func TestResumeLaunchRefusedForTrust(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.presentInstance(t)
	f.writeTranscript(t, resumeTestSessionID)
	dir := addGitWorktree(t, f.instancePath(), filepath.Join(f.instancePath(), ".niwa", "worktrees", "app-abcd1234"))
	if err := os.WriteFile(claudeUserConfig(t), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	moveTranscript(t, f.home, f.instancePath(), dir, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
	prev := resumeLaunchFunc
	resumeLaunchFunc = func(context.Context, string, []string, string, []string) error {
		return errors.New("launching claude: exit status 1: Workspace not trusted. Run `claude` in " + dir + " once and accept the trust prompt, then retry.")
	}
	t.Cleanup(func() { resumeLaunchFunc = prev })
	_, _, err := runResumeCmd(t, resumeTestInstance, "carry on")
	if err == nil {
		t.Fatal("resume returned no error")
	}
	assertNamesTrust(t, err.Error(), f.instancePath(), dir)
	if !strings.Contains(err.Error(), "doesn't trust "+dir) || strings.Contains(err.Error(), "sav") {
		t.Errorf("the error reads %q", err)
	}
}

// TestStartDirTrustRemedyOffersOnlyWhatWorks: trust_instances is left out
// where niwa apply wouldn't write the entry the directory needs.
func TestStartDirTrustRemedyOffersOnlyWhatWorks(t *testing.T) {
	for _, c := range []struct {
		name, toml string
		outside    bool
		offered    bool
	}{
		{name: "a repo of the workspace", offered: true},
		{name: "Claude turned off for the repo", toml: "\n[repos.app.claude]\nenabled = false\n"},
		{name: "a repo the workspace doesn't have", outside: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newResumeFixture(t, c.toml)
			f.presentInstance(t)
			inst := f.instancePath()
			dir := addGitWorktree(t, inst, filepath.Join(inst, ".niwa", "worktrees", "app-abcd1234"))
			if c.outside {
				dir = filepath.Join(inst, ".niwa", "worktrees", "own")
				scanInitGitRepoForCLITest(t, dir)
			}
			untrust(t, inst)
			err := launchplan.CheckStartDirTrust(f.home, inst, dir)
			if err == nil {
				t.Fatal("an untrusted directory passed")
			}
			if got := strings.Contains(err.Error(), "trust_instances"); got != c.offered {
				t.Errorf("trust_instances offered = %v, want %v: %v", got, c.offered, err)
			}
		})
	}
	t.Run("a workspace that keeps out of the user configuration", func(t *testing.T) {
		f := newResumeFixture(t, "")
		f.presentInstance(t)
		inst := f.instancePath()
		dir := addGitWorktree(t, inst, filepath.Join(inst, ".niwa", "worktrees", "app-abcd1234"))
		untrust(t, inst)
		path := filepath.Join(f.root, config.ConfigDir, config.ConfigFile)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, path, strings.Replace(string(data), "trust_instances = true", "leave_user_config = true", 1))
		if err := launchplan.CheckStartDirTrust(f.home, inst, dir); err == nil || strings.Contains(err.Error(), "trust_instances") {
			t.Errorf("got %v, want a refusal that doesn't offer trust_instances", err)
		}
	})
}

// TestApplyMakesAWorktreeStartable runs the second way out the refusal offers:
// turning trust_instances on and applying an instance that is already there
// lets a session start in a worktree of its repo.
func TestApplyMakesAWorktreeStartable(t *testing.T) {
	f := newResumeFixture(t, "")
	path := filepath.Join(f.root, config.ConfigDir, config.ConfigFile)
	on, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, strings.Replace(string(on), "trust_instances = true", "trust_instances = false", 1))
	if _, err := provisionInstanceNamedFunc(context.Background(), f.root, resumeTestInstance); err != nil {
		t.Fatal(err)
	}
	inst := f.instancePath()
	// The repo is cloned already, so this trusts nothing.
	dir := addGitWorktree(t, inst, filepath.Join(inst, ".niwa", "worktrees", "app-abcd1234"))
	if err := launchplan.CheckStartDirTrust(f.home, inst, dir); err == nil {
		t.Fatal("the worktree was startable before the option was on")
	}

	writeTestFile(t, path, string(on))
	parsed, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	applier := workspace.NewApplier(nil)
	applier.DeveloperHome = f.home
	if err := applier.Apply(context.Background(), parsed.Config, filepath.Dir(path), inst); err != nil {
		t.Fatal(err)
	}
	if err := launchplan.CheckStartDirTrust(f.home, inst, dir); err != nil {
		t.Errorf("after the apply: %v", err)
	}
}

// TestRetaskAtTheRootAsksNoTrust: a wake at the instance root is Claude Code's
// to answer, as before.
func TestRetaskAtTheRootAsksNoTrust(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
	untrust(t)
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\n%s", err, stderr)
	}
	rf.assertWokeIn(t, rf.instancePath())
}
