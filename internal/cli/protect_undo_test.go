package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// undoCase is one command that takes back the instance it made when its launch
// fails.
type undoCase struct {
	root string
	// watched are the folders that hold what the command recorded.
	watched []string
	// atLaunch sets what happens at the launch, which then fails.
	atLaunch func(func(instance string))
	run      func() string
	// locked is true when the command holds the instance's lock at its launch.
	locked bool
}

// A failed command takes its instance back only while nobody protected it. The
// undo and niwa protect take the instance's lock in turn, so in either order the
// one who asked for protection isn't told that it holds for an instance that goes.
func TestProtect_TheUndoOfAFailedCommand(t *testing.T) {
	const holder = "another command"
	for name, build := range undoCases() {
		// launch runs the command and returns its instance, what was there at the
		// launch, and all it said.
		launch := func(t *testing.T, c undoCase, meanwhile func(instance string)) (inst string, before []string, out string) {
			t.Helper()
			t.Chdir(c.root)
			c.atLaunch(func(instance string) {
				inst = instance
				if meanwhile != nil {
					meanwhile(instance)
				}
				// The launch's own marker goes when the launch has ended.
				before = slices.DeleteFunc(pathsBelow(t, c.watched...), func(p string) bool {
					return p == workspace.CapturePendingPath(instance)
				})
			})
			out = c.run()
			if inst == "" {
				t.Fatalf("the launch wasn't reached\n%s", out)
			}
			return inst, before, out
		}
		stays := func(t *testing.T, before []string, out, why string) {
			t.Helper()
			for _, p := range before {
				if pathGone(p) {
					t.Errorf("%s is gone", p)
				}
			}
			if !strings.Contains(out, why) {
				t.Errorf("the output doesn't say %q", why)
			}
			if t.Failed() {
				t.Logf("output:\n%s", out)
			}
		}
		t.Run(name, func(t *testing.T) {
			t.Run("not on the list", func(t *testing.T) {
				if inst, _, out := launch(t, build(t), nil); !pathGone(inst) {
					t.Errorf("the instance stayed, so the other cases show nothing\n%s", out)
				}
			})
			t.Run("protected before the undo", func(t *testing.T) {
				c := build(t)
				_, before, out := launch(t, c, func(instance string) {
					if c.locked {
						putOnList(t, c.root, instance)
					} else if said, err := protectAs(t, suitePerson, "protect", filepath.Base(instance), "--reason", protectReasonText); err != nil {
						t.Errorf("protect: %v\n%s", err, said)
					}
				})
				stays(t, before, out, protectReasonText)
			})
			t.Run("protected while the undo removes it", func(t *testing.T) {
				c := build(t)
				tried := false
				remove := destroyInstanceFunc
				destroyInstanceFunc = func(dir string) error {
					tried = true
					said, err := protectAs(t, suitePerson, "protect", filepath.Base(dir), "--reason", protectReasonText)
					if err == nil || !strings.Contains(err.Error(), "is NOT protected") {
						t.Errorf("protect answered %v while the instance goes; want it to say that it isn't protected\n%s", err, said)
					}
					return remove(dir)
				}
				t.Cleanup(func() { destroyInstanceFunc = remove })
				inst, _, out := launch(t, c, nil)
				if !tried || !pathGone(inst) || len(protectedNames(c.root)) != 0 {
					t.Errorf("tried %v, instance gone %v, list %v; want it gone and not on the list\n%s", tried, pathGone(inst), protectedNames(c.root), out)
				}
			})
			t.Run("with the lock taken", func(t *testing.T) {
				c := build(t)
				if c.locked {
					t.Skip("the command has held the lock since before the launch")
				}
				_, before, out := launch(t, c, func(instance string) {
					release, err := instancelock.Take(instance, holder)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(release)
				})
				stays(t, before, out, holder)
			})
		})
	}
}

// The workspace's before_remove command runs while the removal holds the
// instance's lock, however long it takes. Another niwa command on that instance
// doesn't act in the meantime: protect waits a while and destroy doesn't, and
// each then says who has the instance.
func TestProtect_WhileARemovalAsksTheWorkspacesCommand(t *testing.T) {
	shortLockWait(t, 50*time.Millisecond)
	root, _ := destroyScanInstance(t, nil)
	inst := filepath.Join(root, "alpha")
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}})
	marks := t.TempDir()
	started, goOn := filepath.Join(marks, "started"), filepath.Join(marks, "go-on")
	appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q\ntimeout = \"60s\"",
		fmt.Sprintf(": > '%s'; while [ ! -e '%s' ]; do sleep 0.02; done; echo 'kept by test'; exit 1", started, goOn)))
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	done := make(chan error, 1)
	go func() { done <- runDestroy(destroyCmd, []string{"alpha"}) }()
	release := sync.OnceFunc(func() {
		if err := os.WriteFile(goOn, nil, 0o600); err != nil {
			t.Error(err)
		}
	})
	defer release()
	for deadline := time.Now().Add(30 * time.Second); pathGone(started); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the workspace's command never ran")
		}
	}

	holder := instancelock.Holder("destroy")
	_, err := protectAs(t, suitePerson, "protect", "alpha", "--reason", protectReasonText)
	if err == nil || !strings.Contains(err.Error(), "is NOT protected") || !strings.Contains(err.Error(), holder) {
		t.Errorf("protect: %v; want it to say that nothing is protected and name %q", err, holder)
	}
	err = runDestroyInstance(&cobra.Command{}, inst, root, "", true)
	if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") || !strings.Contains(err.Error(), holder) {
		t.Errorf("destroy --force: %v; want it to say that nothing was destroyed and name %q", err, holder)
	}
	if pathGone(inst) || len(protectedNames(root)) != 0 {
		t.Errorf("instance gone %v, list %v", pathGone(inst), protectedNames(root))
	}

	release()
	if err := <-done; pathGone(inst) || err == nil || !strings.Contains(stderr.String(), "kept by test") {
		t.Errorf("instance gone %v after the command kept it: %v\n%s", pathGone(inst), err, stderr)
	}
	mustProtect(t, suitePerson, "alpha")
}

func undoCases() map[string]func(*testing.T) undoCase {
	failLaunch := func(c *undoCase, instance func() string) {
		c.atLaunch = func(do func(string)) {
			dispatchLaunch = func(context.Context, launchRequest) error {
				do(instance())
				return errors.New("launch boom")
			}
		}
	}
	return map[string]func(*testing.T) undoCase{
		"dispatch": func(t *testing.T) undoCase {
			shortLockWait(t, 50*time.Millisecond)
			root, f := authorityWorkspace(t, "", "")
			destroyInstanceFunc = realDestroyInstance // installDispatchFakes restores the original
			claudeListingOnPath(t)
			c := undoCase{root: root, watched: []string{root}, run: func() string { return said(runDispatchCmd(t, "do a thing")) }}
			failLaunch(&c, func() string { return f.instancePath })
			return c
		},
		// The last failure that undoes a dispatch: the lineage entry names the
		// session by then. The session mapping and the launch record are only
		// written after it, so no undo of a dispatch finds either.
		"dispatch, at its session mapping": func(t *testing.T) undoCase {
			shortLockWait(t, 50*time.Millisecond)
			root, f := authorityWorkspace(t, "", "")
			destroyInstanceFunc = realDestroyInstance // installDispatchFakes restores the original
			claudeListingOnPath(t)
			c := undoCase{root: root, watched: []string{root}, run: func() string { return said(runDispatchCmd(t, "do a thing")) }}
			c.atLaunch = func(do func(string)) {
				complete := completeLineageEntryFunc
				t.Cleanup(func() { completeLineageEntryFunc = complete })
				completeLineageEntryFunc = func(root, dispatchID, sessionID string) error {
					err := complete(root, dispatchID, sessionID)
					// A folder where the mapping's file would go fails its write.
					if err := os.MkdirAll(filepath.Join(workspace.SessionsDir(root), sessionID+".json"), 0o755); err != nil {
						t.Error(err)
					}
					do(f.instancePath)
					return err
				}
			}
			return c
		},
		"watch, a review": func(t *testing.T) undoCase {
			shortLockWait(t, 50*time.Millisecond)
			root, _ := setupWatchCharEnv(t)
			fakes := installWatchCharFakes(t)
			destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
			claudeListingOnPath(t)
			fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error {
				fakePRClone(t, checkoutDir)
				return nil
			}
			client := newPullHeadServer(t)
			cmd, stdout, stderr := newWatchCharCmd()
			c := undoCase{root: root, watched: []string{root}, run: func() string {
				err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{})
				return said(stdout.String(), stderr.String(), err)
			}}
			failLaunch(&c, func() string { return fakes.provisioned.path })
			return c
		},
		"watch, a document": func(t *testing.T) undoCase {
			shortLockWait(t, 50*time.Millisecond)
			root, home := setupWatchCharEnv(t)
			fakes := installWatchCharFakes(t)
			destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
			claudeListingOnPath(t)
			stubWatchTrust(t, home, false)
			stubKotoVersion(t, "koto 0.49.0")
			stubDispatchRand(t, constByteReader(0xab))
			setReviewCallerEnv(t)
			s, _ := newTestDocumentSource(t, root, true)
			cmd, stdout, stderr := newWatchCharCmd()
			s.cmd = cmd
			c := undoCase{root: root, watched: []string{root, kotoStoresRoot(home, root)}, run: func() string {
				_, err := stageOneDocument(t, s)
				return said(stdout.String(), stderr.String(), err)
			}}
			failLaunch(&c, func() string { return fakes.provisioned.path })
			return c
		},
		"resume": func(t *testing.T) undoCase {
			shortLockWait(t, 50*time.Millisecond)
			f := newResumeFixture(t, "")
			f.writeRecord(t, f.record())
			f.writeTranscript(t, resumeTestSessionID)
			seams := &resumeSeams{launchErr: errors.New("launch boom")}
			installResumeSeams(t, f, seams)
			return undoCase{root: f.root, watched: []string{f.root}, locked: true,
				atLaunch: func(do func(string)) { seams.onLaunch = func() { do(f.instancePath()) } },
				run:      func() string { return said(runResumeCmd(t, resumeTestInstance)) }}
		},
	}
}
