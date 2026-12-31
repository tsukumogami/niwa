package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ---- a removal asked for by name, with an unfinished run in the instance ----
//
// niwa cleanup, niwa retire and niwa destroy each name the instance to
// remove. When every session mapped to it is stopped or gone and no process
// is left in it, a workflow run nobody finished doesn't keep it. Every test
// here runs the three commands over the same fixture.

// askedRun is the name of the fixture's unfinished run.
const askedRun = "fix_login"

// askedRemoval is the retire fixture (one dispatched session, stopped and
// still listed by Claude Code, its instance's clone clean) with a pre-removal
// command that answers as a workspace's koto check does: an unfinished run
// keeps the path unless niwa says the path's sessions ended, and a store it
// can't read keeps it either way. The run lives in runs, outside the
// instance.
type askedRemoval struct {
	retireFixture
	runs string
	// seen logs the NIWA_REMOVE_SESSIONS_ENDED of every ask.
	seen string
	// script is the pre-removal command's script.
	script string
}

// replaceCommand makes the pre-removal command run body instead.
func (f askedRemoval) replaceCommand(t *testing.T, body string) {
	t.Helper()
	writeTestFile(t, f.script, body+"\n")
}

func newAskedRemoval(t *testing.T) askedRemoval {
	t.Helper()
	f := askedRemoval{retireFixture: newRetireFixture(t, true)}
	t.Setenv("HOME", f.home)
	// Cleanup asks Claude Code to remove the session by the short id its
	// mapping holds.
	m, err := workspace.ReadSessionMapping(f.root, passSessionID)
	if err != nil {
		t.Fatal(err)
	}
	m.Handle = passSessionID[:8]
	if err := workspace.WriteSessionMapping(f.root, m); err != nil {
		t.Fatal(err)
	}
	prevCleanup, prevDestroy := cleanupPlace, destroyPlace
	t.Cleanup(func() { cleanupPlace, destroyPlace = prevCleanup, prevDestroy })
	cleanupPlace = func(string) attribution.Attribution { return testPerson }
	destroyPlace = func(string) attribution.Attribution { return testPerson }

	dir := t.TempDir()
	f.runs = filepath.Join(dir, "runs")
	f.seen = filepath.Join(dir, "seen.log")
	writeTestFile(t, filepath.Join(f.runs, askedRun, "state"), "implementation\n")
	writeTestFile(t, filepath.Join(f.runs, askedRun, "log"), "entry\nanalysis\nimplementation\n")
	f.script = filepath.Join(dir, "needed.sh")
	writeTestFile(t, f.script, fmt.Sprintf(`printf '[%%s]\n' "${NIWA_REMOVE_SESSIONS_ENDED-unset}" >> '%s'
if [ ! -r '%s/%s/state' ]; then
  echo "needed: the session store can't be read"
  exit 1
fi
if [ "${NIWA_REMOVE_SESSIONS_ENDED-}" = 1 ]; then exit 0; fi
echo "needed: session %s has an unfinished run; release it with koto cancel %s"
exit 1
`, f.seen, f.runs, askedRun, askedRun, askedRun))
	appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", fmt.Sprintf("/bin/sh '%s'", f.script)))
	return f
}

// askedCommands are the three commands a person or a coordinator names an
// instance to. Each returns everything the command printed, its error's text
// included, and the error. target is the instance's name or a session's id;
// destroy takes only the name.
var askedCommands = []struct {
	name string
	run  func(t *testing.T, f askedRemoval, target string) (string, error)
}{
	{"cleanup", func(t *testing.T, f askedRemoval, target string) (string, error) {
		out, errOut, err := runCleanupCommand(t, "--workspace", f.root, target)
		return askedOutput(out, errOut, err), err
	}},
	{"retire", func(t *testing.T, f askedRemoval, target string) (string, error) {
		out, errOut, err := f.run(t, target)
		return askedOutput(out, errOut, err), err
	}},
	{"destroy", func(t *testing.T, f askedRemoval, _ string) (string, error) {
		chdirTo(t, f.root)
		stderr := quietDestroyCmd()
		setDestroyFlags(t, false, false, "")
		err := runDestroy(destroyCmd, []string{"test-ws-pass"})
		return askedOutput(stderr.String(), err), err
	}},
}

func askedOutput(parts ...any) string {
	var b strings.Builder
	for _, p := range parts {
		if p != nil {
			fmt.Fprintln(&b, p)
		}
	}
	return b.String()
}

// removed reports whether the instance is gone from disk.
func (f askedRemoval) removedFromDisk(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(f.inst)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err != nil
}

// runUntouched asserts the unfinished run reads as it did before the command.
func (f askedRemoval) runUntouched(t *testing.T) {
	t.Helper()
	for name, want := range map[string]string{
		"state": "implementation\n",
		"log":   "entry\nanalysis\nimplementation\n",
	} {
		got, err := os.ReadFile(filepath.Join(f.runs, askedRun, name))
		if err != nil || string(got) != want {
			t.Errorf("the run's %s reads %q (%v) after the command; want %q", name, got, err, want)
		}
	}
}

// A stopped session Claude Code still lists, no process and one unfinished
// run: each command removes the instance and leaves the run as it was.
func TestAskedRemoval_AnUnfinishedRunDoesntHoldAStoppedSessionsInstance(t *testing.T) {
	for _, c := range askedCommands {
		t.Run(c.name, func(t *testing.T) {
			f := newAskedRemoval(t)
			out, err := c.run(t, f, "test-ws-pass")
			if err != nil || !f.removedFromDisk(t) {
				t.Errorf("niwa %s kept the instance of a stopped session (error %v):\n%s%s", c.name, err, out, f.stderr.String())
			}
			f.runUntouched(t)
		})
	}
}

// Each command tells the pre-removal command that the sessions ended, once.
func TestAskedRemoval_TellsTheCommandTheSessionsEnded(t *testing.T) {
	for _, c := range askedCommands {
		t.Run(c.name, func(t *testing.T) {
			f := newAskedRemoval(t)
			out, err := c.run(t, f, "test-ws-pass")
			if got := endedRuns(t, f.seen); len(got) != 1 || got[0] != "[1]" {
				t.Errorf("the command saw %q; want one run with 1 (error %v)\n%s", got, err, out)
			}
		})
	}
}

// The removal question (niwa reap --verdict-only) asks as destroy does, so it
// calls a stopped, marked unit with an unfinished run removable, though the
// automatic reap keeps it (TestRemovalGateEnded_AReapOfAStoppedSessionSaysEmpty).
// It removes nothing either way.
func TestAskedRemoval_TheQuestionAnswersAsDestroyDoes(t *testing.T) {
	f := newAskedRemoval(t)
	u := verdictByName(t, runVerdictPass(t, f.passFixture, "").Verdicts, "test-ws-pass")
	if u.Verdict.Kind != removal.Reap {
		t.Errorf("the question keeps the unit: %s; destroy removes it", describeEvidence(u.Verdict.Checks))
	}
	if got := endedRuns(t, f.seen); len(got) != 1 || got[0] != "[1]" {
		t.Errorf("the command saw %q; want one run with 1", got)
	}
	if f.removedFromDisk(t) {
		t.Error("the question removed the instance")
	}
	f.runUntouched(t)
}

// niwa destroy --workspace names every instance in the workspace, so it makes
// destroy's reading for each: a stopped session's instance goes with its run
// untouched, and a record that can't be read keeps it and the workspace.
func TestAskedRemoval_DestroyWorkspaceReadsEachInstance(t *testing.T) {
	destroyAll := func(t *testing.T, f askedRemoval) (string, error) {
		t.Helper()
		chdirTo(t, f.root)
		stderr := quietDestroyCmd()
		setDestroyFlags(t, false, true, "test-ws")
		err := runDestroy(destroyCmd, nil)
		return askedOutput(stderr.String(), err), err
	}
	t.Run("stopped session", func(t *testing.T) {
		f := newAskedRemoval(t)
		out, err := destroyAll(t, f)
		if err != nil || !f.removedFromDisk(t) {
			t.Errorf("destroy --workspace kept the instance of a stopped session (error %v):\n%s", err, out)
		}
		if got := endedRuns(t, f.seen); len(got) != 1 || got[0] != "[1]" {
			t.Errorf("the command saw %q; want one run with 1", got)
		}
		f.runUntouched(t)
	})
	t.Run("damaged record", func(t *testing.T) {
		f := newAskedRemoval(t)
		writeTestFile(t, f.recordPath(resumedRunID), `{"session_id":`)
		out, err := destroyAll(t, f)
		if err == nil || f.removedFromDisk(t) {
			t.Errorf("destroy --workspace removed an instance while a session record can't be read (error %v):\n%s", err, out)
		}
		if got := endedRuns(t, f.seen); len(got) != 0 {
			t.Errorf("the command saw %q; want no run, since niwa can't tell it every session", got)
		}
		f.runUntouched(t)
	})
}

// recordPath is where the workspace keeps the record of session id.
func (f askedRemoval) recordPath(id string) string {
	return filepath.Join(workspace.SessionsDir(f.root), id+".json")
}

// listRows makes Claude Code list rows.
func (f askedRemoval) listRows(rows ...removalpass.ClaudeSessionRow) { f.fake.rows = rows }

// listProcesses makes the process listing answer listing.
func listProcesses(t *testing.T, listing removal.Listing) {
	t.Helper()
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return &listing }
}

// A damaged session record of another instance changes nothing when no run needs
// this one: the pre-removal command, told an empty value, lets it go. The value is
// withheld while any record of the workspace is damaged.
func TestAskedRemoval_ADamagedRecordHoldsNothingByItself(t *testing.T) {
	for _, c := range askedCommands {
		t.Run(c.name, func(t *testing.T) {
			f := newAskedRemoval(t)
			writeTestMapping(t, f.root, resumedRunID, makeReapInstance(t, f.root, "test-ws-other"), "claude")
			launchedFor(t, f.root, resumedRunID)
			writeTestFile(t, f.recordPath(resumedRunID), `{"session_id":`)
			seen := filepath.Join(t.TempDir(), "seen.log")
			f.replaceCommand(t, fmt.Sprintf(`printf '[%%s]\n' "$NIWA_REMOVE_SESSIONS_ENDED" >> '%s'`, seen))
			out, err := c.run(t, f, "test-ws-pass")
			if err != nil || !f.removedFromDisk(t) {
				t.Errorf("niwa %s kept the instance (error %v):\n%s%s", c.name, err, out, f.stderr.String())
			}
			if got := endedRuns(t, seen); len(got) != 1 || got[0] != "[]" {
				t.Errorf("the command saw %q; want one run with an empty value", got)
			}
		})
	}
}

// What keeps an instance somebody named, the unfinished run aside. Each
// command says why, and none of these but the unreadable store and the
// unpushed work is told the sessions ended, even with the value forged in
// niwa's own environment.
func TestAskedRemoval_WhatStillKeepsTheInstance(t *testing.T) {
	const runHolds = "session " + askedRun + " has an unfinished run"
	cases := []struct {
		name  string
		setup func(t *testing.T, f askedRemoval)
		// want is in what every command prints, or wantOf[command] instead.
		want   string
		wantOf map[string]string
		// told is set when the command may hear that the sessions ended.
		told bool
		// two is set when two sessions are mapped to the instance, so
		// cleanup and retire are handed the stopped one's id.
		two bool
	}{
		{
			name: "its session is running",
			setup: func(t *testing.T, f askedRemoval) {
				f.listRows(runningRow(passSessionID))
				writeTestFile(t, filepath.Join(f.jobsDir, passSessionID[:8], "state.json"),
					fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","tempo":"active"}`, passSessionID))
			},
			want: passSessionID[:8],
		},
		{
			name: "its session is running and its job entry still says stopped",
			setup: func(t *testing.T, f askedRemoval) {
				f.listRows(runningRow(passSessionID))
			},
			want: passSessionID[:8],
		},
		{
			name: "its session runs under a new id",
			setup: func(t *testing.T, f askedRemoval) {
				f.listRows(passRow(), removalpass.ClaudeSessionRow{ID: resumedRunID[:8], SessionID: resumedRunID, Cwd: f.clone, PID: 4242, Status: "busy"})
			},
			wantOf: map[string]string{"cleanup": "lists session " + resumedRunID + " working in instance", "retire": resumedRunID[:8], "destroy": resumedRunID[:8]},
		},
		{
			name: "its session runs under a new id, listed through a symlink",
			setup: func(t *testing.T, f askedRemoval) {
				cwd := filepath.Join(spelledRoot(t, f.root, "symlink"), "test-ws-pass", "tools", "app")
				f.listRows(passRow(), removalpass.ClaudeSessionRow{ID: resumedRunID[:8], SessionID: resumedRunID, Cwd: cwd, PID: 4242, Status: "busy"})
			},
			wantOf: map[string]string{"cleanup": "lists session " + resumedRunID + " working in instance", "retire": resumedRunID[:8], "destroy": resumedRunID[:8]},
		},
		{
			name: "a job nothing lists is rooted in it",
			setup: func(t *testing.T, f askedRemoval) {
				writeTestFile(t, filepath.Join(f.jobsDir, resumedRunID[:8], "state.json"),
					fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","cwd":%q}`, resumedRunID, f.clone))
			},
			wantOf: map[string]string{"cleanup": "rooted", "retire": "a session that Claude Code doesn't list also uses this instance (its folder is in the instance)", "destroy": "rooted"},
		},
		{
			name: "a working session is mapped to it through a symlink",
			setup: func(t *testing.T, f askedRemoval) {
				writeTestMapping(t, f.root, resumedRunID, filepath.Join(spelledRoot(t, f.root, "symlink"), "test-ws-pass"), "claude")
				// Cleanup reads the other session's state from the store under
				// the home; the reading before the command, from the jobs root.
				for _, jobs := range []string{f.jobsDir, filepath.Join(f.home, ".claude", "jobs")} {
					writeTestFile(t, filepath.Join(jobs, resumedRunID[:8], "state.json"),
						fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","tempo":"active"}`, resumedRunID))
				}
			},
			wantOf: map[string]string{"cleanup": resumedRunID, "retire": resumedRunID + " also uses this instance", "destroy": "its session is working"},
			two:    true,
		},
		{
			name: "Claude Code's sessions can't be listed",
			setup: func(t *testing.T, f askedRemoval) {
				f.fake.listErr = errors.New("claude agents: exit status 2")
			},
			want: "list",
		},
		{
			name: "another mapped session's state can't be read",
			setup: func(t *testing.T, f askedRemoval) {
				writeTestMapping(t, f.root, reapLiveSessionID, f.inst, "codex")
			},
			wantOf: map[string]string{"cleanup": "can't read the state of session " + reapLiveSessionID, "retire": "codex session", "destroy": "codex session"},
			two:    true,
		},
		{
			name:  "a session record can't be parsed",
			setup: func(t *testing.T, f askedRemoval) { writeTestFile(t, f.recordPath(resumedRunID), `{"session_id":`) },
			want:  "session record " + resumedRunID + ".json is damaged",
		},
		{
			name: "a session record can't be opened",
			setup: func(t *testing.T, f askedRemoval) {
				unopenableRecord(t, f.recordPath(resumedRunID))
			},
			want: "session record " + resumedRunID + ".json is damaged",
		},
		{
			name: "the processes can't be listed",
			setup: func(t *testing.T, f askedRemoval) {
				listProcesses(t, removal.Listing{Err: errors.New("lsof: exit status 1")})
			},
			want: "process",
		},
		{
			name: "a process is left in it",
			setup: func(t *testing.T, f askedRemoval) {
				listProcesses(t, removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: f.clone}}})
			},
			wantOf: map[string]string{"cleanup": "process 4242", "retire": "liveness", "destroy": "process 4242"},
		},
		{
			name: "the run's store can't be read",
			setup: func(t *testing.T, f askedRemoval) {
				if err := os.Rename(filepath.Join(f.runs, askedRun), filepath.Join(f.runs, "moved")); err != nil {
					t.Fatal(err)
				}
			},
			want: "needed: the session store can't be read",
			told: true,
		},
		{
			name:  "it holds unpushed work",
			setup: func(t *testing.T, f askedRemoval) { f.commitUnpushed(t, "never-pushed") },
			want:  "never-pushed",
			told:  true,
		},
	}
	for _, tc := range cases {
		for _, c := range askedCommands {
			t.Run(tc.name+"/"+c.name, func(t *testing.T) {
				f := newAskedRemoval(t)
				t.Setenv(config.BeforeRemoveSessionsEndedEnv, "1")
				tc.setup(t, f)
				target := "test-ws-pass"
				if tc.two {
					target = passSessionID
				}
				out, err := c.run(t, f, target)
				t.Logf("niwa %s (%v):\n%s", c.name, err, out)
				if f.removedFromDisk(t) {
					t.Fatalf("niwa %s removed the instance", c.name)
				}
				want := tc.want
				if tc.wantOf != nil {
					want = tc.wantOf[c.name]
				}
				if !strings.Contains(out, want) {
					t.Errorf("niwa %s doesn't say %q", c.name, want)
				}
				for _, v := range endedRuns(t, f.seen) {
					if v != "[]" && (!tc.told || v != "[1]") {
						t.Errorf("the pre-removal command saw %s", v)
					}
				}
				if tc.told && strings.Contains(out, runHolds) {
					t.Errorf("the unfinished run is given as a reason")
				}
			})
		}
	}
}
