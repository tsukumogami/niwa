package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// launchOnly writes the launch record of session id for the instance called name,
// with no session record beside it.
func launchOnly(t *testing.T, root, id, name string) {
	t.Helper()
	dispatch := id[:14] + "4" + id[15:19] + "8" + id[20:] // a dispatch id is a version 4 UUID
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{DispatchID: dispatch, SessionID: id, Agent: "claude", InstanceName: name}); err != nil {
		t.Fatal(err)
	}
}

// A session record written while a destroy runs, of a stopped session that Claude
// Code lists by then, keeps the instance. A launch record that names the instance,
// of a session with no session record, changes nothing about that: the check for
// such a session shares no answer with the last look.
func TestUnrecordedSession_ARecordWrittenDuringADestroyKeepsTheInstance(t *testing.T) {
	row := func(id string) []removalpass.ClaudeSessionRow {
		return []removalpass.ClaudeSessionRow{{ID: id[:8], SessionID: id, Cwd: "/"}}
	}
	running := row(besideID)
	running[0].PID, running[0].Status = 4242, "busy"
	for _, tc := range []struct {
		name                 string
		launch, force, whole bool
		before               []removalpass.ClaudeSessionRow
		appears              string
	}{
		{name: "no launch record", appears: besideID},
		{name: "the launched session", launch: true, appears: besideID},
		{name: "another session", launch: true, appears: otherSID},
		{name: "the launched session, with --force", launch: true, force: true, before: running, appears: besideID},
		{name: "the launched session, with --workspace", launch: true, whole: true, appears: besideID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vetHome(t, "ffffffff")
			root := destroyTestSetup(t, []string{"alpha"})
			inst := filepath.Join(root, "alpha")
			if err := os.MkdirAll(workspace.SessionsDir(root), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.launch {
				launchOnly(t, root, besideID, "alpha")
			}
			fake := &listingFake{rows: tc.before}
			installListingFake(t, fake)
			written := false
			appear := func() {
				written = true
				mapNamedSession(t, root, tc.appears, inst, "one")
				fake.rows = row(tc.appears)
			}
			args := []string{"alpha"}
			if tc.whole {
				prev := afterDestroyJudgment
				t.Cleanup(func() { afterDestroyJudgment = prev })
				afterDestroyJudgment = func(string) { appear() }
				args = nil
			} else {
				atTheFlip(t, appear)
			}
			chdirTo(t, root)
			stderr := quietDestroyCmd()
			if tc.whole {
				setDestroyFlags(t, false, true, "testws")
			} else {
				setDestroyFlags(t, tc.force, false, "")
			}
			err := runDestroy(destroyCmd, args)
			if !written {
				t.Fatalf("the destroy ended before the record was written: %v\n%s", err, stderr)
			}
			if err == nil || !exists(filepath.Join(inst, workspace.StateDir, workspace.StateFile)) {
				t.Errorf("the instance is gone, though a record of session %s names it (%v):\n%s", tc.appears, err, stderr)
			}
			if len(fake.removed) != 0 {
				t.Errorf("claude rm was given %v", fake.removed)
			}
		})
	}
}

// A destroy that can't read the state file of the instance it was given ends where
// it looks the name up, with that reading: the file can be another one a moment
// later. The state file of one instance stops no destroy of another.
func TestDestroy_AnUnreadableStateFileEndsTheLookup(t *testing.T) {
	vetHome(t, "ffffffff")
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	alpha, beta := filepath.Join(root, "alpha"), filepath.Join(root, "beta")
	state := filepath.Join(alpha, workspace.StateDir, workspace.StateFile)
	writeTestFile(t, state, `{"instance_name":`)
	installListingFake(t, &listingFake{})
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")

	instances, err := workspace.EnumerateInstances(root)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := resolveInstanceByNameAtRoot(root, instances, "alpha")
	if err == nil {
		t.Errorf("the lookup gives %s, though its state file can't be read", dir)
	} else {
		for _, want := range []string{"nothing was removed", "alpha", workspace.StateFile, "repair that and run the same command again"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal doesn't say %q: %v", want, err)
			}
		}
	}
	if _, err := resolveInstanceByNameAtRoot(root, instances, "gamma"); err == nil || strings.Contains(err.Error(), "can't be read") {
		t.Errorf("a name no instance has answers %v", err)
	}
	if err := runDestroy(destroyCmd, []string{"beta"}); err != nil || exists(beta) {
		t.Errorf("the other instance wasn't destroyed: %v\n%s", err, stderr)
	}
	if !exists(alpha) {
		t.Error("the instance with the damaged state file is gone")
	}
}

// A forced reset ends the sessions of the instance's session records. One that
// runs in the folder without such a record isn't stopped, also when a launch record
// names the instance: the reset then deletes nothing.
func TestReset_ForceStopsNoSessionWithoutARecord(t *testing.T) {
	f := newResetStop(t)
	if err := os.Remove(filepath.Join(workspace.SessionsDir(f.root), ownerSID+".json")); err != nil {
		t.Fatal(err)
	}
	launchOnly(t, f.root, besideID, "held")
	f.assertForcedKeeps(t, "Claude session "+ownerSID[:8]+" is still running")
	if i := slices.IndexFunc(f.log, func(l string) bool { return strings.HasPrefix(l, "stop ") }); i >= 0 {
		t.Errorf("the session was stopped: %v", f.log)
	}
}

// listingCallers wraps the listing of Claude Code's sessions, and gives for each
// call the niwa functions that led to it. A call of the check for sessions without
// a record is left out.
func listingCallers(t *testing.T) *[]string {
	t.Helper()
	var calls []string
	prev := removalpass.ListClaudeSessionsFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		pcs := make([]uintptr, 64)
		frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
		var chain []string
		for more := true; more; {
			var fr runtime.Frame
			fr, more = frames.Next()
			if name, ours := strings.CutPrefix(fr.Function, "github.com/tsukumogami/niwa/internal/"); ours && !strings.HasSuffix(fr.File, "_test.go") {
				chain = append(chain, name)
			}
		}
		if !slices.Contains(chain, "removalpass.UnrecordedSessionWhy") {
			calls = append(calls, strings.Join(chain, " < "))
		}
		return prev(ctx)
	}
	return &calls
}

// The check for sessions without a session record takes a listing of its own. The
// other steps of a removal list where they do without it: neither do they get an
// answer it took, nor does it get one of theirs.
func TestUnrecordedSession_TheOtherStepsListAsBefore(t *testing.T) {
	for _, tc := range []struct {
		name string
		// make gives the workspace, the instance and the command.
		make func(t *testing.T) (root, inst string, run func() error)
	}{
		{"destroy, no session record", func(t *testing.T) (string, string, func() error) {
			vetHome(t, "ffffffff")
			root := destroyTestSetup(t, []string{"alpha"})
			installListingFake(t, &listingFake{})
			chdirTo(t, root)
			quietDestroyCmd()
			setDestroyFlags(t, false, false, "")
			return root, filepath.Join(root, "alpha"), func() error { return runDestroy(destroyCmd, []string{"alpha"}) }
		}},
		{"destroy, a session record", func(t *testing.T) (string, string, func() error) {
			vetHome(t, "ffffffff")
			root := destroyTestSetup(t, []string{"alpha"})
			mapNamedSession(t, root, otherSID, filepath.Join(root, "alpha"), "one")
			installListingFake(t, &listingFake{})
			chdirTo(t, root)
			quietDestroyCmd()
			setDestroyFlags(t, false, false, "")
			return root, filepath.Join(root, "alpha"), func() error { return runDestroy(destroyCmd, []string{"alpha"}) }
		}},
		{"reap", func(t *testing.T) (string, string, func() error) {
			f := newMarkedPass(t, 0, true)
			return f.root, f.inst, func() error { f.run(t); return nil }
		}},
		{"reap --verdict-only", func(t *testing.T) (string, string, func() error) {
			f := newMarkedPass(t, 0, true)
			return f.root, "", func() error { _, _, err := runReapCommand(t, f.root, "--verdict-only"); return err }
		}},
		{"retire", func(t *testing.T) (string, string, func() error) {
			f := newRetireFixture(t, true)
			return f.root, f.inst, func() error { _, _, err := f.run(t, passSessionID); return err }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls [2][]string
			for i, launched := range []bool{false, true} {
				t.Run(map[bool]string{false: "without", true: "with"}[launched], func(t *testing.T) {
					root, inst, run := tc.make(t)
					if launched {
						name := "alpha"
						if entries, err := workspace.ListLaunchRecords(root); err != nil {
							t.Fatal(err)
						} else if len(entries) > 0 {
							name = entries[0].Record.InstanceName
						}
						launchOnly(t, root, besideID, name)
					}
					got := listingCallers(t)
					if err := run(); err != nil {
						t.Fatalf("the command failed: %v", err)
					}
					if inst != "" && exists(inst) {
						t.Fatal("the instance wasn't removed, so not every step ran")
					}
					calls[i] = *got
				})
			}
			if !slices.Equal(calls[0], calls[1]) {
				t.Errorf("without such a session the listings are\n  %s\nand with one\n  %s", strings.Join(calls[0], "\n  "), strings.Join(calls[1], "\n  "))
			}
		})
	}
}

// The look before a removal reads the session records for damaged ones first. When
// that reading fails, the workspace's command isn't asked and the instance stays,
// also when the records can be read again right after: niwa can't tell which
// sessions the command would have to hear of.
func TestPreflight_AFailedFirstReadingOfTheRecordsKeepsTheInstance(t *testing.T) {
	setup := func(t *testing.T) (root string, look func(list removalpass.ClaudeSessionLister)) {
		vetHome(t, "ffffffff")
		root = destroyTestSetup(t, []string{"alpha"})
		log := declareLoggingGate(t, root, "nothing-is-kept")
		writeTestFile(t, filepath.Join(workspace.SessionsDir(root), besideID+".json"), `{"session_id":`)
		return root, func(list removalpass.ClaudeSessionLister) {
			t.Helper()
			inst := filepath.Join(root, "alpha")
			kept := removalpass.PreflightKept(removalpass.PreflightRun{Root: root, Dirs: []string{inst}, Step: "destroy", List: list})
			if got := gateRuns(t, log); len(got) != 0 {
				t.Errorf("[session.before_remove] was asked: %q", got)
			}
			if len(kept) != 1 || kept[0].Instance != inst {
				t.Fatalf("the look keeps %+v", kept)
			}
			if said := strings.Join(kept[0].Reasons, "\n"); !strings.Contains(said, "the instance's sessions couldn't be read: ") || !strings.Contains(said, "reading sessions directory: ") {
				t.Errorf("no reason names the reading that failed:\n%s", said)
			}
		}
	}

	t.Run("with the list of sessions", func(t *testing.T) {
		root, look := setup(t)
		// A read of the folder waits while it is away, and the second one finds
		// it back.
		store, away := filepath.Join(root, workspace.StateDir), filepath.Join(t.TempDir(), "away")
		if err := os.Rename(store, away); err != nil {
			t.Fatal(err)
		}
		waits := 0
		t.Cleanup(config.SetConfigReadWaitForTest(time.Millisecond, func(string) {
			if waits++; waits == 2 {
				if err := os.Rename(away, store); err != nil {
					t.Error(err)
				}
			}
		}))
		look(func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return nil, nil })
		if waits != 2 {
			t.Errorf("%d reads waited for the folder, so not only the first one failed", waits)
		}
	})
	t.Run("without it", func(t *testing.T) {
		root, look := setup(t)
		// The first reading finds a file where the records should be. The next
		// thing read is the config, a pipe here: whoever opens it waits until the
		// records are back in place.
		records, away := workspace.SessionsDir(root), filepath.Join(t.TempDir(), "away")
		if err := os.Rename(records, away); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, records, "")
		onceOpened(t, filepath.Join(root, workspace.StateDir, workspace.WorkspaceConfigFile), func() error {
			return errors.Join(os.Remove(records), os.Rename(away, records))
		})
		look(nil)
	})
}

// onceOpened puts a named pipe in file's place and calls do when somebody opens it
// to read, who gets file's content after that. The test fails when nobody has
// opened it by the end.
//
// Nothing here waits in an open, which a signal can interrupt: the reader's end can
// then come and go before the other side is there, and each waits for the other for
// good. The pipe is opened for writing without waiting, again and again, which works
// once a reader waits in its own open. And file is a regular file again before the
// pipe is let go, so a reader whose open starts over finds that one.
func onceOpened(t *testing.T, file string, do func() error) {
	t.Helper()
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	regular := filepath.Join(filepath.Dir(file), "once-opened")
	if err := os.Rename(file, regular); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(file, 0o600); err != nil {
		t.Fatal(err)
	}
	over, done := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			pipe, err := os.OpenFile(file, os.O_WRONLY|syscall.O_NONBLOCK, 0)
			if err == nil {
				err = errors.Join(do(), os.Rename(regular, file))
				// Without a reader now, its open starts over and it reads file.
				if _, werr := pipe.Write(content); !errors.Is(werr, syscall.EPIPE) {
					err = errors.Join(err, werr)
				}
				done <- errors.Join(err, pipe.Close())
				return
			}
			select {
			case <-over:
				done <- fmt.Errorf("nobody opened %s to read it: %w", file, err)
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	t.Cleanup(func() {
		close(over)
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// A pass that can't read the launch records keeps the instance of a session that is
// gone, and its kept line says that it stays and why.
func TestReap_UnreadableLaunchRecordsKeepTheInstance(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	linkLaunchStore(t, f.root)
	f.fake.rows = nil
	for _, dir := range []string{filepath.Join(f.jobsDir, passSessionID[:8]), filepath.Join(f.home, ".claude", "jobs", passSessionID[:8])} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now(), Out: &out}); err != nil {
		t.Fatal(err)
	}
	if !exists(f.inst) {
		t.Fatalf("the instance is gone:\n%s", out.String())
	}
	for _, want := range []string{"niwa: kept " + filepath.Base(f.inst) + ": could not check: ", "can't be told until niwa can read ", "so no launch record was removed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the pass doesn't say %q:\n%s", want, out.String())
		}
	}
}

// A damaged record beside a readable one is a check that couldn't be made, not a
// session known to need the instance, and one such instance stops a workspace
// destroy.
func TestDamagedRecord_BesideAReadableOneStopsAWorkspaceDestroy(t *testing.T) {
	vetHome(t, ownerSID[:8])
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	mapNamedSession(t, root, ownerSID, filepath.Join(root, "alpha"), "one")
	mapNamedSession(t, root, besideID, filepath.Join(root, "alpha"), "beside")
	launchedFor(t, root, besideID)
	writeTestFile(t, filepath.Join(workspace.SessionsDir(root), besideID+".json"), `{"session_id":`)
	installListingFake(t, &listingFake{})
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, true, "testws")
	err := runDestroy(destroyCmd, nil)
	if err == nil || removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck {
		t.Errorf("destroy --workspace: %v (answer %q), want could-not-check", err, removalpass.RefusalAnswerOf(err))
	}
	assertInstancesExist(t, root, "alpha", "beta")
	if said := fmt.Sprint(stderr, err); !strings.Contains(said, besideID+".json is damaged") || !strings.Contains(said, "couldn't run") {
		t.Errorf("the refusal doesn't name the file and say that a check couldn't run:\n%s", said)
	}
}
