package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// heldStart is one way niwa could start a session a program holds, on the
// retask fixture.
type heldStart struct {
	name  string
	setup func(*retaskFixture, *retaskSetup)
	// ownProcess is true when the program runs the session itself, in a
	// process Claude Code's listing doesn't show.
	ownProcess bool
	run        func(t *testing.T, rf *retaskFixture) (stdout string, err error)
}

var heldStarts = []heldStart{
	{
		// With the job entry gone nothing tells niwa resume that the session
		// runs: it refuses one the listing shows running.
		name:       "resume of a session the program runs itself",
		setup:      func(_ *retaskFixture, s *retaskSetup) { s.Session = nil },
		ownProcess: true,
		run:        runHeldResume,
	},
	{
		name:  "retask of a running idle worker",
		setup: func(_ *retaskFixture, s *retaskSetup) { s.Session.Process = true },
		run:   runHeldRetask,
	},
	{
		name:       "retask of a stopped worker the program runs itself",
		setup:      stoppedWorker,
		ownProcess: true,
		run:        runHeldRetask,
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
	if c.ownProcess {
		runOwnProcess(t)
	}
	return rf
}

// runOwnProcess is the program's own process for the session: it runs until the
// test ends.
func runOwnProcess(t *testing.T) {
	t.Helper()
	cmd := exec.Command("cat")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Wait()
	})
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
