package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// duringTheCheck has change happen while the check for sessions without a record
// lists Claude Code's sessions, the first time it does: that listing answers what
// was there before, and every later one what is there then. The returned value says
// whether it happened.
func duringTheCheck(t *testing.T, change func()) *bool {
	t.Helper()
	return duringLook(t, 1, change)
}

// duringLook is duringTheCheck for the listing that is the nth the check takes.
func duringLook(t *testing.T, n int, change func()) *bool {
	t.Helper()
	done, looks := new(bool), 0
	prev := removalpass.ListClaudeSessionsFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := prev(ctx)
		if calledBy("removalpass.UnrecordedSessionWhy") {
			if looks++; looks == n {
				*done = true
				change()
			}
		}
		return rows, err
	}
	return done
}

// calledBy reports whether the niwa function called name is among the callers.
func calledBy(name string) bool {
	pcs := make([]uintptr, 64)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for more := true; more; {
		var fr runtime.Frame
		if fr, more = frames.Next(); strings.HasSuffix(fr.Function, "/internal/"+name) {
			return true
		}
	}
	return false
}

// withSaid is err with what the command printed, and nil when it didn't fail.
func withSaid(err error, printed fmt.Stringer) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w\n%s", err, printed)
}

// The check for sessions without a record can wait for its listing. What changes
// meanwhile is seen by the readings that decide about the removal, so they come after
// it, and the instance stays.
func TestUnrecordedSession_WhatChangesDuringItsListingKeepsTheInstance(t *testing.T) {
	stopped := func(id string) removalpass.ClaudeSessionRow {
		return removalpass.ClaudeSessionRow{ID: id[:8], SessionID: id, Cwd: "/"}
	}
	// destroying is an instance with a session record, whose session Claude Code
	// doesn't list until it runs.
	destroying := func(keepSession bool) func(t *testing.T) (string, func(), func() error) {
		return func(t *testing.T) (string, func(), func() error) {
			vetHome(t, "ffffffff")
			root := destroyTestSetup(t, []string{"alpha"})
			inst := filepath.Join(root, "alpha")
			mapNamedSession(t, root, otherSID, inst, "one")
			launchOnly(t, root, besideID, "alpha")
			fake := &listingFake{}
			installListingFake(t, fake)
			chdirTo(t, root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, false, false, "")
			destroyKeepSession = keepSession
			t.Cleanup(func() { destroyKeepSession = false })
			return inst, func() { fake.rows = []removalpass.ClaudeSessionRow{runningRow(otherSID)} },
				func() error { return withSaid(runDestroy(destroyCmd, []string{"alpha"}), stderr) }
		}
	}
	for _, tc := range []struct {
		name string
		// make gives the instance, what changes and the command.
		make func(t *testing.T) (inst string, change func(), run func() error)
		want string
	}{
		{"destroy", destroying(false), otherSID[:8]},
		{"destroy --keep-session", destroying(true), otherSID[:8]},
		{"cleanup, its own session", func(t *testing.T) (string, func(), func() error) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			launchOnly(t, f.root, besideID, tgtAlpha.instanceName)
			f.rows = nil
			if err := os.RemoveAll(filepath.Join(f.jobs, tgtAlpha.sessionID[:8])); err != nil {
				t.Fatal(err)
			}
			return f.inst, func() { f.rows = []removalpass.ClaudeSessionRow{runningRow(tgtAlpha.sessionID)} },
				func() error { _, _, err := f.run(t, tgtAlpha.sessionID); return err }
		}, tgtAlpha.sessionID[:8]},
		{"cleanup, another session", func(t *testing.T) (string, func(), func() error) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			launchOnly(t, f.root, besideID, tgtAlpha.instanceName)
			mapNamedSession(t, f.root, otherSID, f.inst, "other")
			return f.inst, func() { f.rows = append(f.rows, stopped(otherSID)) },
				func() error { _, _, err := f.run(t, tgtAlpha.sessionID); return err }
		}, otherSID[:8]},
		{"retire", func(t *testing.T) (string, func(), func() error) {
			f := newRetireFixture(t, true)
			launchOnly(t, f.root, besideID, filepath.Base(f.inst))
			mapNamedSession(t, f.root, otherSID, f.inst, "other")
			return f.inst, func() { f.fake.rows = append(f.fake.rows, stopped(otherSID)) },
				func() error { _, _, err := f.run(t, passSessionID); return err }
		}, otherSID[:8]},
		{"reset --force", func(t *testing.T) (string, func(), func() error) {
			root, held := owedPair(t)
			launchOnly(t, root, besideID, "held")
			resetForce = true
			return held, func() { oweWake(t, held, ownerSID) },
				func() error { err, _ := runResetCheckNamed(t, "held"); return err }
		}, owedText},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst, change, run := tc.make(t)
			changed := duringTheCheck(t, change)
			err := run()
			if !*changed {
				t.Fatalf("the check listed no sessions: %v", err)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the command doesn't refuse for %q: %v", tc.want, err)
			}
			if !exists(filepath.Join(inst, workspace.StateDir, workspace.StateFile)) {
				t.Error("the instance is gone")
			}
		})
	}
}

// A session without a record that Claude Code lists when it is asked keeps the
// instance, also when it leaves the list before the command decides.
func TestUnrecordedSession_AnEarlyAnswerStillCounts(t *testing.T) {
	vetHome(t, "ffffffff")
	root := destroyTestSetup(t, []string{"alpha"})
	launchOnly(t, root, besideID, "alpha")
	fake := &listingFake{rows: []removalpass.ClaudeSessionRow{{ID: besideID[:8], SessionID: besideID, Cwd: "/"}}}
	installListingFake(t, fake)
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	left := duringTheCheck(t, func() { fake.rows = nil })
	if err := withSaid(runDestroy(destroyCmd, []string{"alpha"}), stderr); err == nil || !strings.Contains(err.Error(), besideID) {
		t.Errorf("destroy: %v", err)
	}
	if !*left || !exists(filepath.Join(root, "alpha")) {
		t.Errorf("asked: %v; the instance is there: %v", *left, exists(filepath.Join(root, "alpha")))
	}
}

// What changes while the check lists Claude Code's sessions keeps the instance in a
// pass and in a reset, whichever of the check's listings it is: no other reading is
// left behind it that isn't taken again.
func TestUnrecordedSession_WhatChangesDuringAnyListingIsReadInAPassAndAReset(t *testing.T) {
	for _, tc := range []struct {
		name string
		// make gives the change, what the refusal names of it, and the command, which
		// says whether the instance was let go and what it said.
		make func(t *testing.T) (change func(), want string, run func() (letGo bool, said string))
	}{
		{"a pass, a process that starts in the instance", func(t *testing.T) (func(), string, func() (bool, string)) {
			f := newMarkedPass(t, 0, true)
			launchOnly(t, f.root, besideID, filepath.Base(f.inst))
			var procs []removal.Process
			prev := removalpass.ListProcessesFunc
			t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: slices.Clone(procs)}
			}
			return func() {
					procs = []removal.Process{{PID: 4242, PPID: 1, Cwd: f.inst}}
				}, "process 4242", func() (bool, string) {
					res := f.run(t)
					return !exists(f.inst), fmt.Sprintf("%+v", res.Outcomes)
				}
		}},
		{"reset, a worktree that is locked", func(t *testing.T) (func(), string, func() (bool, string)) {
			root, held := owedPair(t)
			app, wt := filepath.Join(held, "app"), filepath.Join(held, "wt")
			passGit(t, app, "worktree", "add", "-q", "--detach", wt)
			launchOnly(t, root, besideID, "held")
			return func() {
					passGit(t, app, "worktree", "lock", wt)
				}, "locked", func() (bool, string) {
					err, stderr := runResetCheckNamed(t, "held")
					return errors.Is(err, errResetSeam), fmt.Sprint(err, "\n", stderr)
				}
		}},
	} {
		for look := 1; look <= 3; look++ {
			t.Run(fmt.Sprintf("%s, listing %d", tc.name, look), func(t *testing.T) {
				change, want, run := tc.make(t)
				changed := duringLook(t, look, change)
				letGo, said := run()
				switch {
				case *changed && (letGo || !strings.Contains(said, want)):
					t.Errorf("%q doesn't keep the instance (let go: %v): %s", want, letGo, said)
				case !*changed && look == 1:
					t.Errorf("the check listed no sessions: %s", said)
				case !*changed && !letGo:
					t.Errorf("nothing changed, and the instance stays: %s", said)
				}
			})
		}
	}
}
