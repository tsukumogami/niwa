package cli

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
)

// heldStart is one way niwa could start a session a program holds, on the
// retask fixture.
type heldStart struct {
	name  string
	setup func(*retaskFixture, *retaskSetup)
	run   func(t *testing.T, rf *retaskFixture) (stdout string, err error)
}

var heldStarts = []heldStart{
	{
		// With the job entry gone nothing tells niwa resume that the session
		// runs: it refuses one the listing shows running.
		name:  "resume of a session with no job entry",
		setup: func(_ *retaskFixture, s *retaskSetup) { s.Session = nil },
		run:   runHeldResume,
	},
	{
		name:  "retask of a running idle worker",
		setup: func(_ *retaskFixture, s *retaskSetup) { s.Session.Process = true },
		run:   runHeldRetask,
	},
	{
		name:  "retask of a stopped worker",
		setup: stoppedWorker,
		run:   runHeldRetask,
	},
}

func runHeldResume(t *testing.T, _ *retaskFixture) (string, error) {
	t.Helper()
	out, _, err := runResumeCmd(t, resumeTestInstance)
	return out, err
}

func runHeldRetask(t *testing.T, rf *retaskFixture) (string, error) {
	t.Helper()
	out, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	return out, err
}

// newHeldStart is c's fixture with a finished turn and a real process behind
// each session, so that nothing but a hold is in the way.
func newHeldStart(t *testing.T, c heldStart) *retaskFixture {
	t.Helper()
	rf := newRetaskFixture(t, c.setup)
	rf.writeTranscriptLines(t, tUserPrompt("first task"), tAssistantEnd(guardModel))
	setKnob(t, rf, "PROCESS", "real")
	// The knob is for new sessions. The stand-in gives a job that has this
	// file a real process when a wake continues it.
	jobs, err := rf.stub.JobEntries()
	if err != nil {
		t.Fatal(err)
	}
	for _, short := range jobs {
		if err := os.WriteFile(filepath.Join(rf.stub.State, "sessions", short, "real"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return rf
}

// workerPids is the process each live job of the stand-in lists.
func workerPids(t *testing.T, rf *retaskFixture) map[string]int {
	t.Helper()
	entries, err := rf.stub.JobEntries()
	if err != nil {
		t.Fatal(err)
	}
	pids := map[string]int{}
	for _, short := range entries {
		alive, err := os.ReadFile(filepath.Join(rf.stub.State, "sessions", short, "alive"))
		if err != nil {
			t.Fatal(err)
		}
		if string(alive) != "1" {
			continue
		}
		if pids[short], err = rf.stub.Pid(short); err != nil {
			t.Fatal(err)
		}
	}
	return pids
}

// While a program holds a session, neither command starts a process for it
// beside the one it has, or in place of it.
func TestProgramHold_NoSecondProcessForAHeldSession(t *testing.T) {
	for _, c := range heldStarts {
		t.Run(c.name, func(t *testing.T) {
			rf := newHeldStart(t, c)
			holdSession(t, rf.root, rf.instancePath(), resumeTestSessionID)
			before := workerPids(t, rf)
			_, err := c.run(t, rf)
			for short, pid := range workerPids(t, rf) {
				if was, ok := before[short]; !ok || was != pid {
					t.Errorf("a second process starts: job %s lists process %d; before the command the jobs' processes were %v", short, pid, before)
				}
			}
			assertHoldRefusal(t, err, clidoc.AnswerHeld)
		})
	}
}

// startHold is one hold that keeps resumeTestSessionID from being started.
type startHold struct {
	name, answer string
	write        func(t *testing.T, rf *retaskFixture)
	drop         string // the session id of its record
}

var startHolds = []startHold{
	{"the session", clidoc.AnswerHeld, func(t *testing.T, rf *retaskFixture) {
		holdSession(t, rf.root, rf.instancePath(), resumeTestSessionID)
	}, resumeTestSessionID},
	{"the session in another instance", clidoc.AnswerHeld, func(t *testing.T, rf *retaskFixture) {
		holdSession(t, rf.root, filepath.Join(rf.root, "elsewhere"), resumeTestSessionID)
	}, resumeTestSessionID},
	{"the instance under another session", clidoc.AnswerHeld, func(t *testing.T, rf *retaskFixture) {
		holdSession(t, rf.root, rf.instancePath(), retaskTestOtherSID)
	}, retaskTestOtherSID},
	{"a record that can't be read", clidoc.AnswerCouldNotCheck, func(t *testing.T, rf *retaskFixture) {
		holderRecord(t, rf.root, resumeTestSessionID, "{")
	}, resumeTestSessionID},
}

// assertHoldLeavesAlone runs the command while h stands: it is refused for the
// hold, starts and stops nothing, and changes no file of the workspace or of
// Claude Code's configuration.
func assertHoldLeavesAlone(t *testing.T, rf *retaskFixture, h startHold, run func() error) {
	t.Helper()
	h.write(t, rf)
	config := os.Getenv("CLAUDE_CONFIG_DIR")
	root, claude, pids := treeHashes(t, rf.root), treeHashes(t, config), workerPids(t, rf)
	assertHoldRefusal(t, run(), h.answer)
	rf.assertNoAction(t)
	sameHashes(t, root, treeHashes(t, rf.root))
	sameHashes(t, claude, treeHashes(t, config))
	if after := workerPids(t, rf); !maps.Equal(pids, after) {
		t.Errorf("the jobs' processes were %v and are %v", pids, after)
	}
}

// A hold on the session, on its instance or one that can't be read keeps each
// command from starting it, and the command goes ahead once the hold is over.
func TestProgramHold_KeepsASessionFromBeingStarted(t *testing.T) {
	for _, c := range heldStarts {
		t.Run(c.name, func(t *testing.T) {
			rf := newHeldStart(t, c)
			run := func() error {
				_, err := c.run(t, rf)
				return err
			}
			for _, h := range startHolds {
				t.Run(h.name, func(t *testing.T) {
					assertHoldLeavesAlone(t, rf, h, run)
					dropHold(t, rf.root, h.drop)
				})
			}
			repair := spoilHolders(t, rf.root)
			assertHoldersFolderRefusal(t, run())
			rf.assertNoAction(t)
			repair()
			if err := run(); err != nil {
				t.Fatalf("with no hold: %v", err)
			}
			if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 1 {
				t.Errorf("with no hold %d sessions started, want 1", wakes)
			}
		})
	}
}

// An ended hold keeps nothing: its record is still there.
func TestProgramHold_AnEndedHoldKeepsNoStart(t *testing.T) {
	for _, c := range heldStarts {
		t.Run(c.name, func(t *testing.T) {
			rf := newHeldStart(t, c)
			holdSession(t, rf.root, rf.instancePath(), resumeTestSessionID)
			h, err := launchreg.ReadHolder(rf.root, resumeTestSessionID)
			if err != nil {
				t.Fatal(err)
			}
			ended := time.Now()
			h.ReleasedAt = &ended
			data, err := json.Marshal(h)
			if err != nil {
				t.Fatal(err)
			}
			holderRecord(t, rf.root, resumeTestSessionID, string(data))
			if _, err := c.run(t, rf); err != nil {
				t.Errorf("after the hold ended: %v", err)
			}
		})
	}
}

// A session Claude Code resumed under a new id is asked about under that id too.
func TestProgramHold_KeepsASessionHeldUnderItsRunningID(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(*testing.T) func(*retaskFixture, *retaskSetup)
		run   func(*testing.T, *retaskFixture) (string, error)
	}{
		{"retask", resumedRetaskSetup, runHeldRetask},
		{"resume", func(t *testing.T) func(*retaskFixture, *retaskSetup) {
			resumed := resumedRetaskSetup(t)
			return func(rf *retaskFixture, s *retaskSetup) {
				resumed(rf, s)
				stoppedWorker(rf, s)
			}
		}, runHeldResume},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, c.setup(t))
			assertHoldLeavesAlone(t, rf, startHold{answer: clidoc.AnswerHeld, write: func(t *testing.T, rf *retaskFixture) {
				holdSession(t, rf.root, filepath.Join(rf.root, "elsewhere"), retaskResumedSID)
			}}, func() error {
				_, err := c.run(t, rf)
				return err
			})
		})
	}
}

// A resume that finds a half-finished move to a new id asks for the hold on that
// id too: it is refused with every file as it was and nothing started, and it
// finishes the move once the hold is over.
func TestProgramHold_ResumeAsksAboutTheIDItSettlesOn(t *testing.T) {
	for _, stop := range rekeyStops {
		if !stop.moved {
			continue
		}
		t.Run(stop.name, func(t *testing.T) {
			f := newRekeyFixture(t)
			f.stopAt(t, stop.name)
			if err := os.RemoveAll(f.instancePath()); err != nil {
				t.Fatal(err)
			}
			acted := countStopsAndRemovals(t)
			holdSession(t, f.root, f.instancePath(), lifecycleNewID)

			config := os.Getenv("CLAUDE_CONFIG_DIR")
			root, claude := treeHashes(t, f.root), treeHashes(t, config)
			for _, target := range rekeyTargets {
				stdout, _, err := runResumeJSON(t, target.arg)
				assertHoldRefusal(t, err, clidoc.AnswerHeld)
				if doc := decodeRefusal(t, []byte(stdout)); doc.Reason != clidoc.ReasonHeldByProgram || !strings.Contains(doc.Detail, lifecycleNewID) {
					t.Errorf("by %s: the document reads %+v, want the hold on the new id", target.name, doc)
				}
				sameHashes(t, root, treeHashes(t, f.root))
				sameHashes(t, claude, treeHashes(t, config))
				if n, calls := len(f.launches), f.calls(t); n+*acted+len(calls) != 0 {
					t.Errorf("by %s: %d launches, %d stops or removals, claude ran %q; want none", target.name, n, *acted, calls)
				}
			}

			dropHold(t, f.root, lifecycleNewID)
			if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil || len(f.launches) != 1 {
				t.Errorf("with no hold: %v, %d launches, want 1\n%s", err, len(f.launches), stderr)
			}
			f.settled(t)
		})
	}
}

// No flag waives a hold, and under --json the refusal document has its reason.
func TestProgramHold_NoFlagStartsAHeldSession(t *testing.T) {
	type commandLine func(*testing.T, []string) (string, string, int, error)
	for _, c := range []struct {
		name  string
		setup func(*retaskFixture, *retaskSetup)
		run   commandLine
		args  []string
	}{
		{"resume --json", heldStarts[0].setup, runResumeCommandLine, []string{"--" + resumeJSONFlag, resumeTestInstance}},
		{"retask --json", nil, runRetaskCommandLine, []string{"--" + retaskJSONFlag, resumeTestInstance, retaskTestPrompt}},
		{"retask --interrupt --json", busyWorker, runRetaskCommandLine,
			[]string{"--" + retaskInterruptFlag, "--" + retaskJSONFlag, resumeTestInstance, retaskTestPrompt}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, c.setup)
			var stdout string
			var code int
			assertHoldLeavesAlone(t, rf, startHolds[0], func() (err error) {
				stdout, _, code, err = c.run(t, c.args)
				return err
			})
			doc := decodeRefusal(t, []byte(stdout))
			if code != 1 || doc.Reason != clidoc.ReasonHeldByProgram || !strings.Contains(doc.Detail, resumeTestSessionID) {
				t.Errorf("exit %d, %+v; want 1 and the hold", code, doc)
			}
		})
	}
}

// The wake pass leaves the met wait of a held session unspent and unheld, logs
// one refusal, keeps its stops allowed and raises no alert, and wakes the
// session once the hold is over.
func TestProgramHold_TheWakePassLeavesAHeldSessionAlone(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	rf.writeTranscriptLines(t, tTurn("user", "u-1", "first task"), tTurn("assistant", "a-1", "done"))
	rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 0, "queued": 0}})
	p := newIdleWakePass(t, rf)
	holdSession(t, rf.root, rf.instancePath(), resumeTestSessionID)
	for range 2 {
		if out := p.deliver(t); !strings.Contains(out, "not woken for wait w-1: "+clidoc.ReasonHeldByProgram) {
			t.Errorf("pass output = %q, want not woken with held-by-program", out)
		}
	}
	rf.assertNoAction(t)
	if rec, err := wake.ReadRecord(rf.home, resumeTestSessionID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wake record = %+v, %v; want none", rec, err)
	}
	if got := logEvents(t, rf.home); !slices.Equal(got, []string{"refused:" + clidoc.ReasonHeldByProgram}) {
		t.Errorf("wake log = %q, want one refused line", got)
	}
	if _, on, allowed, block := wakeStopIdleAllowed(rf.home); !on || !allowed || block != nil {
		t.Errorf("switch on %v, stops allowed %v, block %+v; want stops still allowed", on, allowed, block)
	}
	cand := wakeCandidate{Root: rf.root, SessionID: resumeTestSessionID, Instance: rf.instancePath()}
	if due := wakeAlertsDue(rf.home, []wakeCandidate{cand}, io.Discard); len(due) != 0 {
		t.Errorf("alerts due: %+v", due)
	}
	dropHold(t, rf.root, resumeTestSessionID)
	if out := p.deliver(t); !strings.Contains(out, "stopped and woken for wait w-1") {
		t.Errorf("with no hold the pass said %q", out)
	}
}

// The observer's act on a held session is a refusal that stopped and sent
// nothing, for a dialog and for a wake it owes.
func TestProgramHold_TheObserverLeavesAHeldSessionAlone(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	withAuthority(t, rf, authority.Autonomous)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	holdSession(t, rf.root, rf.instancePath(), resumeTestSessionID)
	m := unstickMarker(rf)
	owed := observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow, Finish: true, StoppedAt: time.Now(), TurnID: "turn-2"}
	for _, req := range []observe.UnstickRequest{rf.standOn(t, m, promptRequest()), owed} {
		res := observerUnstick(t.Context(), m, req)
		if res.State != clidoc.ReasonHeldByProgram || res.Reason != "" || res.Sent || res.Stopped {
			t.Errorf("finish %v: %+v, want held-by-program with nothing stopped or sent", req.Finish, res)
		}
	}
	rf.assertNoAction(t)
}

// An authority change doesn't start a held session to tell it: the notice stays
// pending with the hold's word.
func TestProgramHold_AnAuthorityChangeLeavesAHeldSessionAlone(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	writeChangedRecord(t, rf)
	assertHoldLeavesAlone(t, rf, startHolds[0], func() error {
		_, err := authorityChangeWake(t.Context(), rf.root, resumeTestSessionID)
		if word, _ := pendingNoticeReason(err); word != clidoc.ReasonHeldByProgram {
			t.Errorf("the notice is pending for %q, want the hold's word", word)
		}
		if line := noticePendingExit(resumeTestSessionID, err).Error(); !strings.Contains(line, "the change stands") || !strings.Contains(line, "niwa hold end") {
			t.Errorf("the command says %q", line)
		}
		return err
	})
}
