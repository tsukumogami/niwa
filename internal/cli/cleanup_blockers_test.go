package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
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
	f.rows = []claudeSessionRow{stopLiveRow(tgtAlpha)}
	gateLog := cleanupGate(t, f.root, removeStepDestroy)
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
		"niwa stop --workspace " + shellToken(f.root) + " " + tgtAlpha.sessionID,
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
// change things, so it runs only once every session of the instance is gone.
func assertGateNotAsked(t *testing.T, got blockersRead, gateLog string) {
	t.Helper()
	if gate := readCleanupLog(t, gateLog); gate != "" {
		t.Errorf("the before-removal command ran with a session not known to be gone: %q", gate)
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
	f.rows = append(f.rows, claudeSessionRow{ID: tgtBeta.handle, SessionID: tgtBeta.sessionID, Cwd: f.inst})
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

// The before-removal command runs only once every session of the instance is
// gone: one that is live or can't be read, the session itself or another one
// recorded for the instance or listed in it, keeps it from running. Anything
// else that blocks the cleanup doesn't.
func TestCleanupAsksTheGateOnlyOnceEverySessionIsGone(t *testing.T) {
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
		name  string
		set   func(t *testing.T, f *cleanupFixture)
		asked bool
	}{
		{"the session is running", func(t *testing.T, f *cleanupFixture) {
			f.rows = []claudeSessionRow{stopLiveRow(tgtAlpha)}
		}, false},
		{"the session listing can't be read", func(t *testing.T, f *cleanupFixture) {
			f.listErr = errors.New("unparseable row")
		}, false},
		{"the session's job record can't be read", func(t *testing.T, f *cleanupFixture) {
			f.job(t, tgtAlpha.sessionID, "{not json")
		}, false},
		{"another recorded session isn't gone", func(t *testing.T, f *cleanupFixture) {
			sharing(t, f, stopJob(tgtBeta.sessionID, stopJobIdle))
		}, false},
		{"another recorded session can't be read", func(t *testing.T, f *cleanupFixture) {
			// niwa knows no such agent, so it can't read the session's state.
			writeRawMapping(t, f.root, tgtBeta.sessionID, workspace.SessionMapping{
				SessionID:    tgtBeta.sessionID,
				InstanceName: tgtAlpha.instanceName,
				InstancePath: f.inst,
				Agent:        "no-such-agent",
			})
		}, false},
		{"an unlisted session's job record is still there", func(t *testing.T, f *cleanupFixture) {
			f.rows = nil
		}, false},
		{"another session is listed in the instance", func(t *testing.T, f *cleanupFixture) {
			f.rows = append(f.rows, claudeSessionRow{ID: tgtBeta.handle, SessionID: tgtBeta.sessionID, Cwd: f.inst})
		}, false},
		{"another recorded session is gone, and a process is in the instance", func(t *testing.T, f *cleanupFixture) {
			sharing(t, f, "")
			f.procs = procsIn(f.inst, 4242)
		}, true},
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
			if !tc.asked {
				assertGateNotAsked(t, got, gateLog)
			} else {
				gate := readCleanupLog(t, gateLog)
				if strings.Count(gate, "\n") != 1 || !strings.Contains(gate, tgtAlpha.sessionID) || !strings.Contains(gate, tgtBeta.sessionID) {
					t.Errorf("gate log = %q, want one ask naming both sessions", gate)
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

	t.Run("the instance lock is held", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		tryInstanceLockFunc = func(string, string) (func(), error) { return nil, errors.New("held") }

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
	cleanupGate(t, f.root, removeStepDestroy)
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
