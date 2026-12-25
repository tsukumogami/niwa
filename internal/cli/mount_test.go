package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/mounts"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// Every command that removes something stops at a mount in it, with nothing
// removed and the mount point named, forced or not. The mounts are a prepared
// list: a real one takes root.

func mountPoints(t *testing.T, points ...string) {
	t.Helper()
	t.Cleanup(mounts.SetListForTest(func() ([]string, error) { return append([]string{"/"}, points...), nil }))
}

func unreadableMounts(t *testing.T) {
	t.Helper()
	t.Cleanup(mounts.SetListForTest(func() ([]string, error) { return nil, errors.New("no such list") }))
}

// mountStates are the two states of the mounts that keep a directory: one
// mounted at point, and a list that can't be read. want is what the refusal
// says and answer how it is classed. It holds only the end of point, since a
// test's long folder name reads as a secret and is hidden; the removalpass
// package checks a whole one.
func mountStates(point string) []mountState {
	return []mountState{
		{"mounted", func(t *testing.T) { mountPoints(t, point) }, "/" + filepath.Base(point) + " first: it is a mount point", clidoc.AnswerHeld},
		{"unreadable", unreadableMounts, "no such list", clidoc.AnswerCouldNotCheck},
	}
}

type mountState struct {
	name         string
	set          func(t *testing.T)
	want, answer string
}

func (s mountState) assertRefused(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), s.want) {
		t.Fatalf("got %v; want a refusal that says %q", err, s.want)
	}
	if got := removalpass.RefusalAnswerOf(err); got != s.answer {
		t.Errorf("answer %q, want %q: %v", got, s.answer, err)
	}
}

// A forced destroy goes on past a worktree its walk won't remove and leaves it
// to the instance directory's removal, so the look has to come before both.
func TestDestroyStopsAtAMount(t *testing.T) {
	for _, force := range []bool{false, true} {
		for _, at := range []string{"wt", "app", ""} {
			for _, name := range []string{"mounted", "unreadable"} {
				t.Run(name+" at instance/"+at+map[bool]string{true: " forced"}[force], func(t *testing.T) {
					root, clone, wt := destroyWorktreeInstance(t)
					inst := filepath.Join(root, "alpha")
					states := mountStates(filepath.Join(inst, at))
					state := states[0]
					if name == states[1].name {
						state = states[1]
					}
					state.set(t)
					chdirTo(t, root)
					quietDestroyCmd()
					setDestroyFlags(t, force, false, "")

					state.assertRefused(t, runDestroy(destroyCmd, []string{"alpha"}))
					assertPath(t, filepath.Join(wt, "README"), true)
					assertPath(t, filepath.Join(clone, "README"), true)
					assertMarkerReads(t, inst, workspace.LifecycleReady)
				})
			}
		}
	}
}

// What an earlier removal staged is deleted without a judgment, so the look
// comes before that too.
func TestDestroyOfAHalfRemovedInstanceStopsAtAMount(t *testing.T) {
	root, clone, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	if _, err := workspace.MarkRemoving(inst); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(inst, ".niwa", "removing", "abc-app", "README")
	writeTestFile(t, staged, "x")
	state := mountStates(filepath.Dir(staged))[0]
	state.set(t)
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, true, false, "")

	state.assertRefused(t, runDestroy(destroyCmd, []string{"alpha"}))
	assertPath(t, staged, true)
	assertPath(t, filepath.Join(wt, "README"), true)
	assertPath(t, filepath.Join(clone, "README"), true)
}

func TestDestroyWorkspaceStopsAtAMount(t *testing.T) {
	for _, at := range []string{"alpha/wt", "alpha", "disk", ".niwa/cache", ""} {
		t.Run("at root/"+at, func(t *testing.T) {
			root, clone, wt := destroyWorktreeInstance(t)
			point := filepath.Join(root, filepath.FromSlash(at))
			theirs := filepath.Join(point, "theirs")
			if at == "disk" || at == ".niwa/cache" {
				writeTestFile(t, theirs, "theirs\n")
			}
			for _, state := range mountStates(point) {
				t.Run(state.name, func(t *testing.T) {
					state.set(t)
					chdirTo(t, root)
					quietDestroyCmd()
					for _, force := range []bool{false, true} {
						setDestroyFlags(t, force, true, "testws")
						state.assertRefused(t, runDestroy(destroyCmd, nil))
					}
					assertPath(t, filepath.Join(wt, "README"), true)
					assertPath(t, filepath.Join(clone, "README"), true)
					assertPath(t, filepath.Join(root, ".niwa", "workspace.toml"), true)
					assertMarkerReads(t, filepath.Join(root, "alpha"), workspace.LifecycleReady)
				})
			}
			if at == "disk" || at == ".niwa/cache" {
				assertPath(t, theirs, true)
			}
		})
	}
}

// atDestroyJudgment runs do once a whole-workspace destroy has judged
// everything, which is where a person may take long to confirm.
func atDestroyJudgment(t *testing.T, do func()) {
	t.Helper()
	prev := afterDestroyJudgment
	afterDestroyJudgment = func(string) { do() }
	t.Cleanup(func() { afterDestroyJudgment = prev })
}

func TestDestroyOfAnEmptyWorkspaceStopsAtAMount(t *testing.T) {
	root := destroyTestSetup(t, nil)
	theirs := filepath.Join(root, "disk", "theirs")
	writeTestFile(t, theirs, "theirs\n")
	// The judgment gives the directories there other names for a while, which a
	// mount point can't take.
	atDestroyJudgment(t, func() { t.Error("the workspace was judged before the look for a mount") })
	for _, state := range mountStates(filepath.Dir(theirs)) {
		t.Run(state.name, func(t *testing.T) {
			state.set(t)
			chdirTo(t, root)
			quietDestroyCmd()
			setDestroyFlags(t, false, false, "")
			state.assertRefused(t, runDestroy(destroyCmd, nil))
			assertPath(t, theirs, true)
			assertPath(t, filepath.Join(root, ".niwa", "workspace.toml"), true)
		})
	}
}

// Something mounted while a person was confirming is seen before the first
// thing goes.
func TestDestroyWorkspaceLooksForAMountAfterTheConfirmation(t *testing.T) {
	for _, instances := range [][]string{nil, {"alpha"}} {
		t.Run(strings.Join(append([]string{"workspace of"}, instances...), " "), func(t *testing.T) {
			root := destroyTestSetup(t, instances)
			point := filepath.Join(root, ".niwa", "disk")
			if err := os.Mkdir(point, 0o755); err != nil {
				t.Fatal(err)
			}
			mountPoints(t)
			atDestroyJudgment(t, func() { mountPoints(t, point) })
			chdirTo(t, root)
			quietDestroyCmd()
			setDestroyFlags(t, false, len(instances) > 0, map[bool]string{true: "testws"}[len(instances) > 0])

			err := runDestroy(destroyCmd, nil)
			if err == nil || !strings.Contains(err.Error(), "nothing was destroyed: unmount "+point+" first") {
				t.Errorf("got %v; want nothing destroyed and %s named", err, point)
			}
			for _, name := range instances {
				assertPath(t, filepath.Join(root, name, ".niwa", "instance.json"), true)
			}
			assertPath(t, point, true)
		})
	}
}

func TestResetStopsAtAMount(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(map[bool]string{false: "unforced", true: "forced"}[force], func(t *testing.T) {
			f := newResetStop(t)
			resetForce = force
			name := "free"
			if force {
				// Its session must not be stopped for a reset that won't happen.
				name = "held"
			}
			inst := filepath.Join(f.root, name)
			for _, state := range mountStates(filepath.Join(inst, "app")) {
				t.Run(state.name, func(t *testing.T) {
					state.set(t)
					err, _ := runResetCheckNamed(t, name)
					state.assertRefused(t, err)
					if strings.Contains(err.Error(), "--force") {
						t.Errorf("the refusal offers --force, which doesn't waive a mount: %v", err)
					}
					if len(f.log) != 0 {
						t.Errorf("the reset did %v before it stopped", f.log)
					}
					assertPath(t, filepath.Join(inst, "app", "README"), true)
					assertMarkerReads(t, inst, workspace.LifecycleReady)
				})
			}
		})
	}
}

func TestCleanupStopsAtAMountInTheInstance(t *testing.T) {
	for _, flags := range [][]string{nil, {"--discard-unpushed"}} {
		t.Run(strings.Join(append([]string{"cleanup"}, flags...), " "), func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			theirs := filepath.Join(f.root, tgtAlpha.instanceName, "disk")
			if err := os.Mkdir(theirs, 0o700); err != nil {
				t.Fatal(err)
			}
			jobState := filepath.Join(f.jobs, tgtAlpha.sessionID[:8], "state.json")
			for _, state := range mountStates(theirs) {
				t.Run(state.name, func(t *testing.T) {
					state.set(t)
					_, _, err := f.run(t, append(flags, tgtAlpha.sessionID)...)
					state.assertRefused(t, err)
					assertCleanupKeptAll(t, f, tgtAlpha)
					assertPath(t, theirs, true)
					assertPath(t, jobState, true)
				})
			}
		})
	}
}

func TestPassKeepsAStoppedUnitWithAMount(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	for _, state := range mountStates(f.clone) {
		t.Run(state.name, func(t *testing.T) {
			state.set(t)
			f.kept(t, f.run(t), state.want)
			assertPath(t, filepath.Join(f.clone, ".git"), true)
		})
	}
}

// An instance whose removal stopped half-way is looked at before the rest of it
// goes, and the answer is the mount's here too.
func TestPassKeepsAHalfRemovedUnitWithAMount(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	if _, err := workspace.MarkRemoving(f.inst); err != nil {
		t.Fatal(err)
	}
	for _, state := range mountStates(f.clone) {
		t.Run(state.name, func(t *testing.T) {
			state.set(t)
			res := f.run(t)
			f.kept(t, res, state.want)
			if len(res.Kept) != 1 || res.Kept[0].Answer() != state.answer {
				t.Errorf("kept %+v; want one unit, %s", res.Kept, state.answer)
			}
			assertPath(t, filepath.Join(f.clone, ".git"), true)
		})
	}
}

func TestCleanupOfAHalfRemovedInstanceStopsAtAMount(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	inst := filepath.Join(f.root, tgtAlpha.instanceName)
	if _, err := workspace.MarkRemoving(inst); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(inst, ".niwa", "removing", "abc-app", "README")
	writeTestFile(t, staged, "x")
	for _, state := range mountStates(filepath.Dir(staged)) {
		t.Run(state.name, func(t *testing.T) {
			state.set(t)
			_, _, err := f.run(t, tgtAlpha.sessionID)
			state.assertRefused(t, err)
			assertCleanupKeptAll(t, f, tgtAlpha)
			assertPath(t, staged, true)
		})
	}
}

func TestPassTrim_KeepsABuildTreeWithAMount(t *testing.T) {
	f, target := newTrimFixture(t)
	for _, state := range mountStates(filepath.Join(target, "debug")) {
		t.Run(state.name, func(t *testing.T) {
			state.set(t)
			wantTreeKept(t, f, runActingPass(t, f), target, state.want)
		})
	}
}

// A forced destroy of a worktree goes through git, which would empty the
// folder mounted there.
func TestWorktreeDestroyForceStopsAtAMount(t *testing.T) {
	f, st := newGoneHeldFixture(t, "mounted")
	theirs := filepath.Join(st.WorktreePath, "disk", "theirs")
	writeTestFile(t, theirs, "theirs\n")
	for _, state := range mountStates(filepath.Dir(theirs)) {
		t.Run(state.name, func(t *testing.T) {
			state.set(t)
			remover := worktree.DiscardingGitWorktreeRemover{Ctx: context.Background(), Git: worktree.StdGitInvoker{}}
			_, err := worktree.DestroySession(context.Background(), f.root, st.SessionID, true, worktree.StdGitInvoker{}, remover)
			if err == nil || !strings.Contains(err.Error(), state.want) {
				t.Fatalf("got %v; want a refusal that says %q", err, state.want)
			}
			if _, err := os.Lstat(theirs); errors.Is(err, fs.ErrNotExist) {
				t.Error("the mounted folder was emptied")
			}
			got, err := worktree.ReadSessionLifecycleState(f.sessionsDir, st.SessionID)
			if err != nil || got.Status != worktree.SessionStatusActive {
				t.Errorf("the session's record: %+v, %v; want it active", got.Status, err)
			}
		})
	}
}

// Retiring marks the unit over and keeps it, so the next pass removes it once
// the mount is gone.
func TestRetireKeepsAUnitWithAMount(t *testing.T) {
	f := newRetireFixture(t, true)
	for _, state := range mountStates(filepath.Join(f.inst, "data")) {
		t.Run(state.name, func(t *testing.T) {
			state.set(t)
			out, _, err := f.run(t, "test-ws-pass")
			if err != nil {
				t.Fatalf("retire: %v", err)
			}
			if !strings.Contains(out, "; kept: ") || !strings.Contains(out, state.want) {
				t.Errorf("output %q; want the unit kept, saying %q", out, state.want)
			}
			if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
				t.Errorf("removed %v, claude rm %v; want nothing", *f.removed, f.fake.removed)
			}
		})
	}
}
