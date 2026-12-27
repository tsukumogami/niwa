package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// blockersRead is the part of a niwa.refusal/v1 document that lists what
// blocks a cleanup, as a reader decodes it.
type blockersRead struct {
	Blockers []struct {
		Reason    string `json:"reason"`
		Detail    string `json:"detail"`
		Processes []struct {
			PID     int    `json:"pid"`
			Command string `json:"command"`
		} `json:"processes"`
	} `json:"blockers"`
	NotChecked []struct {
		Check  string `json:"check"`
		Reason string `json:"reason"`
	} `json:"not_checked"`
}

func readBlockers(t *testing.T, out string) blockersRead {
	t.Helper()
	var doc blockersRead
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	return doc
}

// reasons is the blockers' reason words, in order.
func (b blockersRead) reasons() []string {
	var out []string
	for _, x := range b.Blockers {
		out = append(out, x.Reason)
	}
	return out
}

// notChecked reports whether a check whose name holds part is listed as not
// made.
func (b blockersRead) notChecked(part string) bool {
	for _, n := range b.NotChecked {
		if strings.Contains(n.Check, part) && n.Reason != "" {
			return true
		}
	}
	return false
}

// stubProcessCommands makes the label of each pid the one commands holds, and
// empty for any other.
func stubProcessCommands(t *testing.T, commands map[int]string) {
	t.Helper()
	saved := processCommandFunc
	t.Cleanup(func() { processCommandFunc = saved })
	processCommandFunc = func(pid int) string { return commands[pid] }
}

// procsIn is a listing of pids, each working in dir.
func procsIn(dir string, pids ...int) func(int) *removal.Listing {
	return func(int) *removal.Listing {
		l := &removal.Listing{}
		for _, pid := range pids {
			l.Procs = append(l.Procs, removal.Process{PID: pid, Cwd: dir})
		}
		return l
	}
}

// One run reports everything that blocks the cleanup, each with what clears
// it: the running session, every process, the unpushed work and the job
// directory. The gate isn't asked while the session runs. The first one is
// the document's reason, as it always was, and nothing is removed.
func TestCleanupReportsEveryBlockerInOneRun(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	gateLog := cleanupGate(t, f.root, removalpass.RemoveStepDestroy)
	writeTestFile(t, filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt"), "not committed\n")
	// 42 is the session's own process, which stopping the session ends.
	f.procs = procsIn(f.inst, 42, 4242, 4343)
	stubProcessCommands(t, map[int]string{42: "claude", 4242: "node server.js"})
	vetErr, jobDir := vetFailure(t, true)
	f.vetErr = vetErr

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err == nil {
		t.Fatal("cleanup went ahead")
	}
	doc := decodeRefusal(t, []byte(out))
	if doc.Reason != cleanupSessionRunning {
		t.Errorf("reason = %q, want the first blocker's, %q", doc.Reason, cleanupSessionRunning)
	}
	if doc.RemovalAnswer != clidoc.AnswerHeld {
		t.Errorf("removal_answer = %q, want held", doc.RemovalAnswer)
	}
	if !cleanupHasLoss(doc.Losses, "app", string(workspace.LossUntracked)) {
		t.Errorf("losses = %+v, want the untracked file in app", doc.Losses)
	}
	got := readBlockers(t, out)
	want := []string{cleanupSessionRunning, cleanupInstanceInUse, cleanupUnpushedWork, retaskStateUnknown}
	if fmt.Sprint(got.reasons()) != fmt.Sprint(want) {
		t.Fatalf("blockers = %v, want %v", got.reasons(), want)
	}
	procs := got.Blockers[1].Processes
	if len(procs) != 2 || procs[0].PID != 4242 || procs[0].Command != "node server.js" || procs[1].PID != 4343 || procs[1].Command != "" {
		t.Errorf("processes = %+v, want 4242 (node server.js) and 4343 with no command", procs)
	}
	for _, part := range []string{
		"niwa stop --workspace " + shellword.Token(f.root) + " " + tgtAlpha.sessionID,
		"4242 (node server.js)",
		"kill 4242 4343",
		"notes.txt",
		"niwa cleanup --" + cleanupDiscardUnpushedFlag,
		"chmod go-w " + removal.ShellWord(jobDir),
	} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("the refusal doesn't hold %q:\n%v", part, err)
		}
	}
	if strings.Contains(err.Error(), "42 (claude)") {
		t.Errorf("the refusal lists the running session's own process:\n%v", err)
	}
	// With the job directory's vet failed, the work inside it can't be read.
	if !got.notChecked("job directory") || !strings.Contains(err.Error(), "not checked: ") {
		t.Errorf("the work in the job directory isn't named as not checked: %+v\n%v", got.NotChecked, err)
	}
	assertGateNotAsked(t, got, gateLog)
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// assertGateNotAsked checks that the before-removal command didn't run and
// that the refusal names it as a check that wasn't made. The command may
// change things, so it runs only when nothing about the instance's sessions
// blocks the cleanup.
func assertGateNotAsked(t *testing.T, got blockersRead, gateLog string) {
	t.Helper()
	if gate := readCleanupLog(t, gateLog); gate != "" {
		t.Errorf("the before-removal command ran with a session blocking the cleanup: %q", gate)
	}
	if !got.notChecked("gate") {
		t.Errorf("the gate isn't named as not asked: %+v", got.NotChecked)
	}
}

// Every process in the instance is named with its pid and its command, and
// the one command that ends them is in the text. Cleanup ends none itself.
func TestCleanupNamesEveryProcessInTheInstance(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	f.procs = procsIn(f.inst, 4242, 4343)
	stubProcessCommands(t, map[int]string{4242: "node server.js", 4343: "tail -f"})

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupInstanceInUse)
	for _, text := range []string{wr.Detail, doc.Detail} {
		for _, part := range []string{"4242 (node server.js)", "4343 (tail -f)", "kill 4242 4343", "nothing was removed"} {
			if !strings.Contains(text, part) {
				t.Errorf("text %q doesn't hold %q", text, part)
			}
		}
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// A process niwa cleanup itself runs under, such as the shell it was typed
// in, is named like any other but never in the kill command: its way out is
// to leave the directory.
func TestCleanupNeverSuggestsEndingItsOwnCaller(t *testing.T) {
	// niwa's parent is 4343, a shell in the instance, under 4040.
	parents := map[int]int{4343: 4040, 4040: 1}
	for _, tc := range []struct {
		name string
		pids []int
		kill string
	}{
		{"with another process", []int{4242, 4343}, "kill 4242 once"},
		{"on its own", []int{4343}, ""},
		{"with one further up", []int{4343, 4040}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			saved := helperReadParent
			t.Cleanup(func() { helperReadParent = saved })
			helperParentPID = func() int { return 4343 }
			helperReadParent = func(pid int) (int, error) { return parents[pid], nil }
			f.procs = procsIn(f.inst, tc.pids...)
			stubProcessCommands(t, map[int]string{4343: "zsh", 4040: "sh run.sh", 4242: "node server.js"})

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupInstanceInUse)
			if got := readBlockers(t, out).Blockers[0].Processes; len(got) != len(tc.pids) {
				t.Errorf("processes = %+v, want all of %v", got, tc.pids)
			}
			if !strings.Contains(doc.Detail, "4343 (zsh)") || !strings.Contains(doc.Detail, "leave the instance's directory") {
				t.Errorf("detail %q doesn't name the caller's shell and say to leave the directory", doc.Detail)
			}
			if tc.kill == "" && strings.Contains(doc.Detail, "kill") {
				t.Errorf("detail %q suggests ending niwa's own caller", doc.Detail)
			}
			if !strings.Contains(doc.Detail, tc.kill) {
				t.Errorf("detail %q doesn't hold %q", doc.Detail, tc.kill)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

// When the walk up from niwa stops at a process whose parent can't be read,
// a process further up can't be told from any other, so the kill command
// comes with a warning that it may name one this cleanup runs under. A walk
// that reaches the top gives no such warning.
func TestCleanupWarnsWhenItsOwnCallersArentAllKnown(t *testing.T) {
	for _, tc := range []struct {
		name    string
		read    func(pid int) (int, error)
		warning bool
	}{
		{"the walk stops at an unreadable parent", func(pid int) (int, error) {
			if pid == 4343 {
				return 0, errors.New("no such process")
			}
			return 1, nil
		}, true},
		{"the walk reaches the top", func(pid int) (int, error) { return map[int]int{4343: 1}[pid], nil }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			saved := helperReadParent
			t.Cleanup(func() { helperReadParent = saved })
			helperParentPID = func() int { return 4343 }
			helperReadParent = tc.read
			f.procs = procsIn(f.inst, 4242, 4040)
			stubProcessCommands(t, map[int]string{4242: "node server.js", 4040: "sh run.sh"})

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupInstanceInUse)
			for _, text := range []string{wr.Detail, doc.Detail} {
				if !strings.Contains(text, "kill 4242 4040") {
					t.Errorf("text %q doesn't hold the kill command", text)
				}
				warned := strings.Contains(text, "process 4343's parent can't be read") && strings.Contains(text, "may include a process this cleanup runs under")
				if warned != tc.warning {
					t.Errorf("text %q: warning %v, want %v", text, warned, tc.warning)
				}
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

// A refusal for a check niwa couldn't make, or one that failed, names what
// clears it like any other.
func TestCleanupNamesAWayOutOfEveryFailedCheck(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(t *testing.T, f *cleanupFixture)
		want string
	}{
		{"the agent's home variable isn't absolute", func(t *testing.T, f *cleanupFixture) {
			t.Setenv("CLAUDE_CONFIG_DIR", "relative")
		}, "set CLAUDE_CONFIG_DIR to the absolute path of the agent's directory, then run niwa cleanup again"},
		{"the home directory can't be resolved", func(t *testing.T, f *cleanupFixture) {
			enginebase.HomeDir = func() string { return "" }
		}, "set HOME, then run niwa cleanup again"},
		{"the job directory's check couldn't finish", func(t *testing.T, f *cleanupFixture) {
			f.vetErr = &removalpass.JobsRootUnlistedError{Err: errors.New("the jobs root can't be listed")}
		}, "run niwa cleanup again, and if this stays, a person looks at the session in Claude Code"},
		{"the job directory's check found something", func(t *testing.T, f *cleanupFixture) {
			f.vetErr = errors.New("the job directory holds a socket")
		}, "a person settles that in the session's job directory, then run niwa cleanup again"},
		{"the session record's instance path isn't the derived one", func(t *testing.T, f *cleanupFixture) {
			m, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID)
			if err != nil {
				t.Fatal(err)
			}
			m.InstancePath = filepath.Join(f.root, "elsewhere")
			if err := workspace.WriteSessionMapping(f.root, m); err != nil {
				t.Fatal(err)
			}
		}, "a person looks at the session's record in .niwa/sessions"},
		{"the instance path is a file", func(t *testing.T, f *cleanupFixture) {
			if err := os.Rename(f.inst, f.inst+"-kept"); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, f.inst, "not a directory\n")
		}, "a person looks at what is there, then run niwa cleanup again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			tc.set(t, f)

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			if err == nil {
				t.Fatal("cleanup went ahead")
			}
			got := readBlockers(t, out)
			if len(got.Blockers) != 1 || !strings.Contains(got.Blockers[0].Detail, tc.want) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("blockers = %+v, want one whose way out is %q\n%v", got.Blockers, tc.want, err)
			}
		})
	}
}

// An agent that declares no way to tell whether its session runs leaves the
// instance to a person, and the refusal says so.
func TestCleanupNamesAWayOutWithNoLivenessDeclared(t *testing.T) {
	b := newCleanupBlockers("target", "ws+one")
	c := sessionlist.Candidate{SessionID: tgtAlpha.sessionID, InstanceName: "ws+one"}
	spec := agentplan.LaunchSpec{}
	spec.Records.Liveness = agentplan.LivenessNone
	cleanupReadEntry(context.Background(), c, spec, cleanupSharing{}, &cleanupPlan{}, b)
	err := b.refusal()
	if err == nil || !strings.Contains(err.Error(), "once nobody needs the session, a person runs niwa destroy ws+one") {
		t.Errorf("refusal = %v, want it to say a person runs niwa destroy", err)
	}
}

// Every session record that names the instance and isn't gone is reported,
// with the processes and the unpushed work still checked and the gate not
// asked.
func TestCleanupReportsEverySessionSharingTheInstance(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	for _, s := range []tgtSession{tgtBeta, tgtGamma} {
		s.instanceName = tgtAlpha.instanceName
		s.withMapping = true
		tgtSeed(t, f.root, s)
		f.job(t, s.sessionID, stopJob(s.sessionID, stopJobIdle))
	}
	// The listing has beta working in the instance too: one session, named
	// once.
	f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: tgtBeta.handle, SessionID: tgtBeta.sessionID, Cwd: f.inst})
	gateLog := cleanupGate(t, f.root, "")
	f.procs = procsIn(f.inst, 4242)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err == nil {
		t.Fatal("cleanup went ahead")
	}
	got := readBlockers(t, out)
	want := []string{cleanupInstanceShared, cleanupInstanceShared, cleanupInstanceInUse}
	if fmt.Sprint(got.reasons()) != fmt.Sprint(want) {
		t.Fatalf("blockers = %v, want %v", got.reasons(), want)
	}
	for _, id := range []string{tgtBeta.sessionID, tgtGamma.sessionID} {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("the refusal doesn't name session %s:\n%v", id, err)
		}
	}
	assertGateNotAsked(t, got, gateLog)
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// The before-removal command runs only when nothing about the instance's
// sessions blocks the cleanup: not with the session itself or another one
// recorded for the instance or listed in it live or unread, nor with a short
// id niwa can't remove the session's entry by. Anything else that blocks the
// cleanup doesn't keep it from running, and neither does the session being
// listed still once it has stopped.
func TestCleanupAsksTheGateOnlyWhenNoSessionBlocks(t *testing.T) {
	sharing := func(t *testing.T, f *cleanupFixture, job string) {
		s := tgtBeta
		s.instanceName = tgtAlpha.instanceName
		s.withMapping = true
		tgtSeed(t, f.root, s)
		if job != "" {
			f.job(t, s.sessionID, job)
		}
	}
	for _, tc := range []struct {
		name string
		set  func(t *testing.T, f *cleanupFixture)
		// asked is the sessions the command is told about, none when it isn't
		// to be asked.
		asked []string
	}{
		{"the session is running", func(t *testing.T, f *cleanupFixture) {
			f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
		}, nil},
		{"the session listing can't be read", func(t *testing.T, f *cleanupFixture) {
			f.listErr = errors.New("unparseable row")
		}, nil},
		{"the session's job record can't be read", func(t *testing.T, f *cleanupFixture) {
			f.job(t, tgtAlpha.sessionID, "{not json")
		}, nil},
		{"the session's short id is another session's too", func(t *testing.T, f *cleanupFixture) {
			f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: tgtAlpha.handle, SessionID: tgtBeta.sessionID})
		}, nil},
		{"the session's record holds no short id", func(t *testing.T, f *cleanupFixture) {
			m, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID)
			if err != nil {
				t.Fatal(err)
			}
			m.Handle = ""
			if err := workspace.WriteSessionMapping(f.root, m); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"the session is listed under another short id", func(t *testing.T, f *cleanupFixture) {
			f.rows = []removalpass.ClaudeSessionRow{{ID: "ffffffff", SessionID: tgtAlpha.sessionID}}
		}, nil},
		{"another recorded session isn't gone", func(t *testing.T, f *cleanupFixture) {
			sharing(t, f, stopJob(tgtBeta.sessionID, stopJobIdle))
		}, nil},
		{"another recorded session can't be read", func(t *testing.T, f *cleanupFixture) {
			// niwa knows no such agent, so it can't read the session's state.
			writeRawMapping(t, f.root, tgtBeta.sessionID, workspace.SessionMapping{
				SessionID:    tgtBeta.sessionID,
				InstanceName: tgtAlpha.instanceName,
				InstancePath: f.inst,
				Agent:        "no-such-agent",
			})
		}, nil},
		{"an unlisted session's job record names another", func(t *testing.T, f *cleanupFixture) {
			f.rows = nil
			f.job(t, tgtAlpha.sessionID, stopJob(tgtBeta.sessionID, stopJobStopped))
		}, nil},
		{"another session is listed in the instance", func(t *testing.T, f *cleanupFixture) {
			f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: tgtBeta.handle, SessionID: tgtBeta.sessionID, Cwd: f.inst})
		}, nil},
		{"the session has stopped and is still listed, and a process is in the instance", func(t *testing.T, f *cleanupFixture) {
			f.procs = procsIn(f.inst, 4242)
		}, []string{tgtAlpha.sessionID}},
		{"another recorded session is gone, and a process is in the instance", func(t *testing.T, f *cleanupFixture) {
			sharing(t, f, "")
			f.procs = procsIn(f.inst, 4242)
		}, []string{tgtAlpha.sessionID, tgtBeta.sessionID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			tc.set(t, f)
			gateLog := cleanupGate(t, f.root, "")

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			if err == nil {
				t.Fatal("cleanup went ahead")
			}
			got := readBlockers(t, out)
			if tc.asked == nil {
				assertGateNotAsked(t, got, gateLog)
			} else {
				want := fmt.Sprintf("%s %s %s\n", removalpass.RemoveStepDestroy, f.inst, strings.Join(tc.asked, " "))
				if gate := readCleanupLog(t, gateLog); gate != want {
					t.Errorf("gate log = %q, want the one ask %q", gate, want)
				}
				if got.notChecked("gate") {
					t.Errorf("the gate was asked and is named as not asked: %+v", got.NotChecked)
				}
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

// A check that can't run because an earlier one failed is named as not made,
// in the text and the document, and the checks that can still run do.
func TestCleanupNamesTheChecksItDidNotMake(t *testing.T) {
	t.Run("the session's state can't be read", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		f.listErr = errors.New("unparseable row")
		f.procs = procsIn(f.inst, 4242)

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		if err == nil {
			t.Fatal("cleanup went ahead")
		}
		got := readBlockers(t, out)
		if want := []string{retaskStateUnknown, cleanupInstanceInUse}; fmt.Sprint(got.reasons()) != fmt.Sprint(want) {
			t.Errorf("blockers = %v, want %v", got.reasons(), want)
		}
		if !got.notChecked("job directory") || !strings.Contains(err.Error(), "not checked: ") {
			t.Errorf("the job directory isn't named as not checked: %+v\n%v", got.NotChecked, err)
		}
		if len(f.vets) != 0 {
			t.Errorf("vetted %v with the session's state unread", f.vets)
		}
		assertCleanupKeptAll(t, f, tgtAlpha)
	})

	t.Run("the session records can't be read", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		writeRawMapping(t, f.root, "zz-malformed", workspace.SessionMapping{
			SessionID:    "BAD-SHARED-SID-SENTINEL",
			InstanceName: tgtAlpha.instanceName,
			InstancePath: f.inst,
			Agent:        "no-such-agent",
		})
		gateLog := cleanupGate(t, f.root, "")

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		if err == nil {
			t.Fatal("cleanup went ahead")
		}
		got := readBlockers(t, out)
		if want := []string{retaskStateUnknown}; fmt.Sprint(got.reasons()) != fmt.Sprint(want) {
			t.Errorf("blockers = %v, want %v", got.reasons(), want)
		}
		if !got.notChecked("gate") {
			t.Errorf("the gate isn't named as not asked: %+v", got.NotChecked)
		}
		if gate := readCleanupLog(t, gateLog); gate != "" {
			t.Errorf("the gate was asked with a session id left out: %q", gate)
		}
		if f.procCalls != 1 {
			t.Errorf("processes listed %d times, want once", f.procCalls)
		}
		assertCleanupKeptAll(t, f, tgtAlpha)
	})

	// A workspace that declares no before-removal command has no such check,
	// so a refusal before the checks doesn't name one either.
	t.Run("the instance lock is held and no command is declared", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		instancelock.TryFunc = func(string, string) (func(), error) { return nil, errors.New("held") }

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		if err == nil {
			t.Fatal("cleanup went ahead")
		}
		got := readBlockers(t, out)
		if got.notChecked("gate") || strings.Contains(err.Error(), "gate") {
			t.Errorf("the refusal names a gate the workspace doesn't declare: %+v\n%v", got.NotChecked, err)
		}
		if !got.notChecked("processes") {
			t.Errorf("the other checks aren't named: %+v", got.NotChecked)
		}
		assertCleanupKeptAll(t, f, tgtAlpha)
	})

	t.Run("the instance lock is held", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		cleanupGate(t, f.root, "")
		instancelock.TryFunc = func(string, string) (func(), error) { return nil, errors.New("held") }

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskConcurrency)
		got := readBlockers(t, out)
		for _, part := range []string{"state", "other sessions", "gate", "processes", "unpushed", "job directory"} {
			if !got.notChecked(part) {
				t.Errorf("not_checked %+v names no check of %q", got.NotChecked, part)
			}
		}
		if !strings.Contains(err.Error(), "not checked: ") || !strings.Contains(doc.Detail, "not checked: ") {
			t.Errorf("neither text may leave out what wasn't checked:\n%v\n%s", err, doc.Detail)
		}
		if f.procCalls != 0 {
			t.Errorf("processes listed %d times without the lock", f.procCalls)
		}
		assertCleanupKeptAll(t, f, tgtAlpha)
	})
}

// A refusal with one blocker and every check made reads as it always did: no
// list, and nothing named as not checked. The document still lists it.
func TestCleanupWithOneBlockerPrintsNoList(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	writeTestFile(t, filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt"), "not committed\n")

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	var he *handRefusalError
	if !errors.As(err, &he) || err.Error() != he.Error() {
		t.Errorf("text = %q, want the one refusal's own", err)
	}
	got := readBlockers(t, out)
	if len(got.Blockers) != 1 || got.Blockers[0].Reason != cleanupUnpushedWork || len(got.NotChecked) != 0 {
		t.Errorf("blockers %+v, not checked %+v; want the one blocker", got.Blockers, got.NotChecked)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// Work --discard-unpushed lets go isn't a blocker, and another blocker still
// keeps it: nothing is discarded.
func TestCleanupDiscardStillReportsTheOtherBlockers(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	notes := filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt")
	writeTestFile(t, notes, "not committed\n")
	cleanupGate(t, f.root, removalpass.RemoveStepDestroy)
	f.procs = procsIn(f.inst, 4242)

	out, _, err := f.run(t, "--json", "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
	if err == nil {
		t.Fatal("cleanup went ahead")
	}
	if got, want := readBlockers(t, out).reasons(), []string{cleanupRemovalGate, cleanupInstanceInUse}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("blockers = %v, want %v", got, want)
	}
	if _, err := os.Stat(notes); err != nil {
		t.Errorf("the work is gone after a refusal: %v", err)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}
