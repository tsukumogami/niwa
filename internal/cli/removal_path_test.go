package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// otherMappedID is a second session's id, for a mapping beside the fixture's.
const otherMappedID = "77777777-6666-4555-8444-333333333333"

// loopedPath is a path to an instance called name that is there as far as
// niwa can tell but can't be resolved: it goes through a link to itself.
func loopedPath(t *testing.T, name string) string {
	t.Helper()
	loop := filepath.Join(canonicalTempDir(t), "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(loop, name)
}

// respellMapping records path as the instance path of sessionID's mapping.
func respellMapping(t *testing.T, root, sessionID, path string) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(root, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	m.InstancePath = path
	if err := workspace.WriteSessionMapping(root, m); err != nil {
		t.Fatal(err)
	}
}

// A mapping names its instance whichever spelling of the path it recorded, so
// the question and an unforced destroy both keep the instance for its running
// session and name it. The session works outside the instance, so only the
// mapping ties it there.
func TestSpelledMapping_HoldsItsInstance(t *testing.T) {
	for _, how := range []string{"symlink", "case", "name in another case", "link to the instance"} {
		for _, ask := range []string{"", "symlink", "case"} {
			t.Run(how+", asked through "+ask, func(t *testing.T) {
				f := newMarkedPass(t, 1, true)
				var recorded string
				switch how {
				case "link to the instance":
					recorded = filepath.Join(canonicalTempDir(t), "elsewhere")
					if err := os.Symlink(f.inst, recorded); err != nil {
						t.Fatal(err)
					}
				case "name in another case":
					recorded = filepath.Join(f.root, "TEST-WS-pass")
					if _, err := os.Stat(recorded); err != nil {
						notSpelledHere(t, err)
					}
				default:
					recorded = filepath.Join(spelledRoot(t, f.root, how), "test-ws-pass")
				}
				respellMapping(t, f.root, passSessionID, recorded)
				f.fake.rows = []removalpass.ClaudeSessionRow{{ID: passSessionID[:8], SessionID: passSessionID, Cwd: "/", PID: 4242, Status: "busy"}}
				askRoot := spelledRoot(t, f.root, ask)

				answer, checks := askFrom(t, askRoot)
				if answer != clidoc.AnswerHeld || !strings.Contains(checks, "session: Claude session "+passSessionID[:8]) {
					t.Errorf("the question answers %s: %s", answer, checks)
				}
				stderr, err := destroyFrom(t, askRoot)
				if _, serr := os.Stat(f.inst); serr != nil {
					t.Fatalf("an unforced destroy removed a running session's instance: %v\n%s", serr, stderr)
				}
				if err == nil || !strings.Contains(stderr, "Claude session "+passSessionID[:8]) {
					t.Errorf("destroy's refusal (%v) doesn't name the session:\n%s", err, stderr)
				}
			})
		}
	}
}

// A path niwa can't resolve keeps the instance it might name, and the reason
// says so, for the question and an unforced destroy alike: a mapping's
// recorded path, and the directory a running session is listed in.
func TestUnresolvedPath_KeepsTheInstance(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		set        func(*testing.T, markedPass)
	}{
		{"the only mapping's path", "may name it, but the instance path it records can't be resolved", func(t *testing.T, f markedPass) {
			respellMapping(t, f.root, passSessionID, loopedPath(t, "test-ws-pass"))
		}},
		{"a second mapping's path", "session mapping " + otherMappedID + " may name it", func(t *testing.T, f markedPass) {
			if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
				SessionID: otherMappedID, InstanceName: "test-ws-pass", InstancePath: loopedPath(t, "other"), Agent: "claude", Ephemeral: true,
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"a running session's directory", "could not resolve the directory a running Claude session works in", func(t *testing.T, f markedPass) {
			f.fake.rows = append(f.fake.rows, removalpass.ClaudeSessionRow{ID: resumedRunID[:8], SessionID: resumedRunID, Cwd: loopedPath(t, "test-ws-pass/tools"), PID: 7})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			tc.set(t, f)

			answer, checks := askFrom(t, f.root)
			if answer == "" || answer == clidoc.AnswerRemoved || !strings.Contains(checks, tc.want) {
				t.Errorf("the question answers %s: %s", answer, checks)
			}
			stderr, err := destroyFrom(t, f.root)
			if _, serr := os.Stat(f.inst); serr != nil {
				t.Fatalf("an unforced destroy removed an instance it couldn't check: %v\n%s", serr, stderr)
			}
			if err == nil || !strings.Contains(stderr, tc.want) {
				t.Errorf("destroy's refusal (%v) doesn't say why:\n%s", err, stderr)
			}
			if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerCouldNotCheck {
				t.Errorf("destroy's answer = %q, want could-not-check", got)
			}

			f.run(t)
			if _, serr := os.Stat(f.inst); serr != nil {
				t.Errorf("the reap removed an instance it couldn't check: %v", serr)
			}
		})
	}
}

// A mapping that can't be placed also stops the two liveness re-reads made
// under the instance's lock and the backstop's check that the instance is
// unmapped, so one written after selection counts. One that can only name
// another instance changes nothing.
func TestUnresolvedPath_StopsTheLastReads(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	tgt := removalpass.ReapTarget{SessionID: passSessionID, InstancePath: f.inst, Agent: "claude"}
	write := func(name string) {
		if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
			SessionID: otherMappedID, InstancePath: loopedPath(t, name), Agent: "claude",
		}); err != nil {
			t.Fatal(err)
		}
	}
	gone := filepath.Join(f.root, "test-ws-gone")

	write("test-ws-other")
	if l, why := removalpass.StoppedLiveness(f.root, tgt, f.jobsDir, time.Now(), idleGraceWarning); l != removal.LivenessStopped {
		t.Errorf("an unplaced mapping to another instance: %v (%s), want stopped", l, why)
	}
	if removalpass.BackstopMapped(f.root, gone) {
		t.Error("an unplaced mapping to another instance counts as naming this one")
	}

	write("test-ws-pass")
	if l, why := removalpass.StoppedLiveness(f.root, tgt, f.jobsDir, time.Now(), idleGraceWarning); l != removal.LivenessUnreadable || !strings.Contains(why, "can't be resolved") {
		t.Errorf("stoppedLiveness = %v (%s), want unreadable", l, why)
	}
	// The session's own record would keep the instance before its mappings
	// are read.
	if err := os.RemoveAll(filepath.Join(f.home, ".claude", "jobs")); err != nil {
		t.Fatal(err)
	}
	if l, why := removalpass.RereadLiveness(f.root, tgt, t.TempDir(), time.Now(), idleGraceWarning); l != removal.LivenessUnreadable || !strings.Contains(why, "can't be resolved") {
		t.Errorf("rereadLiveness = %v (%s), want unreadable", l, why)
	}
	write("test-ws-gone")
	if !removalpass.BackstopMapped(f.root, gone) {
		t.Error("an unplaced mapping that may name the instance reads as unmapped")
	}
}

// The backstop spares an old dispatch instance a mapping might name, and
// prints why.
func TestBackstop_SparesWhatAnUnresolvedMappingMayName(t *testing.T) {
	root := setupHookWorkspace(t, true)
	now := time.Now()
	inst := makeReapInstance(t, root, dispInstOld)
	writeDispatchMarkerAt(t, inst, now.Add(-2*removalpass.DispatchBackstopTTL))
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: otherMappedID, InstancePath: loopedPath(t, dispInstOld), Agent: "claude", Ephemeral: true,
	}); err != nil {
		t.Fatal(err)
	}
	targets, spared, err := removalpass.SelectBackstopTargets(root, t.TempDir(), now, idleGraceWarning)
	if err != nil || len(targets) != 0 {
		t.Fatalf("targets = %v, %v, want none", targets, err)
	}
	if len(spared) != 1 || spared[0].Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(spared[0].Reason, "can't be resolved") {
		t.Errorf("spared = %+v, want the instance with the reason", spared)
	}
}

// A session store that can't be listed keeps the instance: a destroy that
// can't tell which sessions an instance has can't call it free of them.
func TestDestroy_AnUnreadableSessionStoreKeeps(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	store := workspace.SessionsDir(f.root)
	if err := os.RemoveAll(store); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, store, "not a directory")
	kept := destroyPreflight(io.Discard, f.root, []string{f.inst}, removalpass.RemoveStepDestroy, func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return f.fake.rows, nil })
	if len(kept) != 1 || kept[0].Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(strings.Join(kept[0].Reasons, " "), "could not read the session store") {
		t.Errorf("kept = %+v, want the instance kept for the unread store", kept)
	}
}

// The directory a command starts from is settled where it is taken in: every
// spelling of the workspace gives the root as it is on disk, so nothing below
// has two spellings to compare.
func TestSpelledWorkingDirectory_IsTheOneOnDisk(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	prev := getwdFunc
	t.Cleanup(func() { getwdFunc = prev })
	for _, how := range []string{"symlink", "case"} {
		t.Run(how, func(t *testing.T) {
			asked := spelledRoot(t, f.root, how)
			getwdFunc = func() (string, error) { return filepath.Join(asked, "test-ws-pass"), nil }
			if got, err := resolvedCwd(); err != nil || got != f.inst {
				t.Errorf("resolvedCwd = %q, %v, want %q", got, err, f.inst)
			}
			if got, err := sessionWorkspaceRoot(verbCleanup, cleanupWorkspaceFlag, false, ""); err != nil || got != f.root {
				t.Errorf("sessionWorkspaceRoot = %q, %v, want %q", got, err, f.root)
			}
		})
	}
}

// cleanup can't tell whether another session uses the instance when that
// session's mapping may name it and can't be placed.
func TestUnresolvedPath_CleanupRefuses(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID: otherMappedID, InstancePath: loopedPath(t, tgtAlpha.instanceName), Agent: "claude",
	}); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := runCleanupCommand(t, "--workspace", f.root, tgtAlpha.sessionID)
	if _, serr := os.Stat(f.inst); serr != nil {
		t.Fatalf("cleanup removed the instance: %v\n%s", serr, errOut)
	}
	if err == nil || !strings.Contains(err.Error(), "can't tell whether another session uses instance") || !strings.Contains(err.Error(), "can't be resolved") {
		t.Errorf("cleanup: %v, want a refusal for the unplaced mapping", err)
	}
}

// A working directory niwa can't resolve answers nothing and removes nothing.
func TestUnresolvedWorkingDirectory(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	looped := loopedPath(t, "ws")
	prev := getwdFunc
	t.Cleanup(func() { getwdFunc = prev })
	getwdFunc = func() (string, error) { return looped, nil }

	out, errOut, err := runReapCommand(t, f.root, "--verdict-only", "--json", "test-ws-pass")
	var exit *sessionattach.ExitCodeError
	if !errors.As(err, &exit) || exit.Code != reapVerdictsNoDocumentExit || out != "" {
		t.Errorf("the question: %v, output %q, want exit %d and no document\n%s", err, out, reapVerdictsNoDocumentExit, errOut)
	}
	_, err = destroyFrom(t, f.root)
	if err == nil || !strings.Contains(err.Error(), "could not resolve the working directory") || removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck {
		t.Errorf("destroy: %v (%s), want a could-not-check refusal", err, removalpass.RefusalAnswerOf(err))
	}
	if _, err := sessionWorkspaceRoot(verbCleanup, cleanupWorkspaceFlag, false, ""); err == nil || !strings.Contains(err.Error(), "could not resolve the working directory") {
		t.Errorf("cleanup and retire's root: %v, want a refusal", err)
	}
	if _, err := os.Stat(f.inst); err != nil {
		t.Errorf("the instance is gone: %v", err)
	}
}

// cleanup and retire keep the instance of a running session however the
// workspace and the recorded path are spelled, run from inside the spelled
// root or given it as --workspace.
func TestSpelledPaths_CleanupAndRetireKeep(t *testing.T) {
	for _, how := range []string{"symlink", "case"} {
		for _, flag := range []bool{false, true} {
			name := how + ", from the working directory"
			if flag {
				name = how + ", with --workspace"
			}
			args := func(t *testing.T, root, target string) []string {
				asked := spelledRoot(t, root, how)
				if flag {
					return []string{"--workspace", asked, target}
				}
				chdirTo(t, asked)
				t.Setenv("PWD", asked)
				return []string{target}
			}
			t.Run("cleanup, "+name, func(t *testing.T) {
				f := newCleanupFixture(t)
				f.seed(t, tgtAlpha)
				spelled := filepath.Join(spelledRoot(t, f.root, how), tgtAlpha.instanceName)
				respellMapping(t, f.root, tgtAlpha.sessionID, spelled)
				f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: resumedRunID[:8], SessionID: resumedRunID, Cwd: filepath.Join(spelled, "tools"), PID: 4242, Status: "busy"})
				_, errOut, err := runCleanupCommand(t, args(t, f.root, tgtAlpha.sessionID)...)
				if _, serr := os.Stat(f.inst); serr != nil {
					t.Fatalf("cleanup removed a running session's instance: %v\n%s", serr, errOut)
				}
				if err == nil || !strings.Contains(err.Error(), "session "+resumedRunID+" working in instance") {
					t.Errorf("cleanup: %v, want a refusal for the running session", err)
				}
			})
			t.Run("retire, "+name, func(t *testing.T) {
				f := newRetireFixture(t, true)
				spelled := filepath.Join(spelledRoot(t, f.root, how), "test-ws-pass")
				respellMapping(t, f.root, passSessionID, spelled)
				f.fake.rows = []removalpass.ClaudeSessionRow{{ID: resumedRunID[:8], SessionID: resumedRunID, Cwd: filepath.Join(spelled, "tools"), PID: 4242, Status: "busy"}}
				cmd := newRetireCmd()
				var out bytes.Buffer
				cmd.SetOut(&out)
				cmd.SetErr(&out)
				cmd.SilenceErrors, cmd.SilenceUsage = true, true
				cmd.SetArgs(args(t, f.root, passSessionID))
				err := cmd.Execute()
				if _, serr := os.Stat(f.inst); serr != nil {
					t.Fatalf("retire removed a running session's instance: %v", serr)
				}
				if !strings.Contains(out.String(), "Claude session "+resumedRunID[:8]+" is still running") {
					t.Errorf("retire: %v\n%s\nwant it kept for the running session", err, out.String())
				}
			})
		}
	}
}

// A job's directory counts as the instance's under any spelling of either.
func TestLiveJob_InAnotherSpelling(t *testing.T) {
	for _, how := range []string{"symlink", "case"} {
		t.Run(how, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			jobs := t.TempDir()
			spelled := filepath.Join(spelledRoot(t, f.root, how), "test-ws-pass")
			writeJobStateCwd(t, jobs, "0000aa11", filepath.Join(spelled, "tools"))
			if !removalpass.InstanceHasLiveJob(jobs, f.inst) || !removal.InstanceHasJobBesides(jobs, f.inst, []string{passSessionID}) {
				t.Error("a job recorded under another spelling isn't found in the instance")
			}
			if !removalpass.InstanceHasLiveJob(jobs, spelled) {
				t.Error("the instance asked for under another spelling loses its job")
			}
			if removalpass.InstanceHasLiveJob(jobs, f.inst+"-2") {
				t.Error("a sibling counts as holding the job")
			}
		})
	}
}
