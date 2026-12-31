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
	"time"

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

// A process that starts, in a pass, or a worktree that is locked, in a reset, while the
// check lists Claude Code's sessions keeps the instance. When nothing changes, the
// instance goes and the check has listed the sessions once, so no later listing of its
// own made either reading older.
func TestUnrecordedSession_WhatChangesDuringItsOneListingIsReadInAPassAndAReset(t *testing.T) {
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
		t.Run(tc.name, func(t *testing.T) {
			change, want, run := tc.make(t)
			changed := duringTheCheck(t, change)
			if letGo, said := run(); !*changed || letGo || !strings.Contains(said, want) {
				t.Errorf("listed: %v, let go: %v; want %q to keep the instance: %s", *changed, letGo, want, said)
			}
		})
		t.Run(tc.name+", not this time", func(t *testing.T) {
			_, _, run := tc.make(t)
			once, twice := duringLook(t, 1, func() {}), duringLook(t, 2, func() {})
			if letGo, said := run(); !*once || *twice || !letGo {
				t.Errorf("listed: %v, a second time: %v, let go: %v; want one listing and the instance let go: %s", *once, *twice, letGo, said)
			}
		})
	}
}

// A pass over two instances reads the processes again for the second one after the
// check has listed the sessions for it: one that starts in it during that listing keeps
// it, though the first instance has been judged and removed by then.
func TestUnrecordedSession_AProcessThatStartsDuringTheSecondInstancesListingKeepsIt(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	removed := realRemoval(t)
	insts := []string{f.inst, makeReapInstance(t, f.root, "test-ws-second")}
	mapEphemeral(t, f.root, secondSessionID, insts[1], true)
	launchOnly(t, f.root, besideID, filepath.Base(insts[0]))
	launchOnly(t, f.root, otherSID, filepath.Base(insts[1]))

	var procs []removal.Process
	prev := removalpass.ListProcessesFunc
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Procs: slices.Clone(procs)}
	}
	var second string
	changed := duringLook(t, 2, func() {
		for _, inst := range insts {
			if exists(inst) {
				second = inst
				procs = append(procs, removal.Process{PID: 4242, PPID: 1, Cwd: inst})
			}
		}
	})
	again := duringLook(t, 3, func() {})

	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	said := fmt.Sprintf("%+v", res.Outcomes)
	if !*changed || *again || len(procs) != 1 {
		t.Fatalf("listed for a second instance: %v, a third time: %v, instances there at the second listing: %d; want true, false and 1: %s", *changed, *again, len(procs), said)
	}
	if !exists(second) || len(*removed) != 1 || !strings.Contains(said, "process 4242") {
		t.Errorf("the second instance is there: %v, removed: %v; want it kept for process 4242: %s", exists(second), *removed, said)
	}
}
