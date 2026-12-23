package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// How the live probes tell that a background session's turn is over. The job
// state's own "state" can't say it: Claude Code sets it from the session's
// last message, so a finished turn can read "working" for good. What does say
// it is Claude Code's listing, which reads the process itself, together with
// the job's tempo and what it has in flight. This file has no build tag, so
// the rule is tested without a live session.

const (
	// turnEndPoll is how often a session is read while its turn runs, and
	// turnEndSettle how long every read has to say the turn is over.
	turnEndPoll   = time.Second
	turnEndSettle = 3 * time.Second
)

// turnRead is one read of a session: its listing row and its job state.
type turnRead struct {
	Listed   bool
	PID      int
	Status   string
	State    string
	Tempo    string
	Awaiting bool // a question or a need is open
	// Tasks and Queued are nil when the job state doesn't carry them.
	Tasks  *int
	Queued *int
	Kinds  []string
}

// readTurn reads sessionID from a listing's rows and from its job state.
func readTurn(rows []removalpass.ClaudeSessionRow, jobsDir, sessionID string) (turnRead, error) {
	var r turnRead
	if row, ok := findSessionRow(rows, sessionID); ok {
		r.Listed, r.PID, r.Status = true, row.PID, row.Status
	}
	js, data, err := sessionlist.ReadJobStateFileChecked(jobsDir, sessionID)
	if err != nil {
		return r, err
	}
	r.State, r.Tempo = js.State, js.Tempo
	r.Awaiting = jobActivityFromState(js).AwaitingInput
	r.Kinds = js.InFlight.Kinds
	var raw struct {
		InFlight struct {
			Tasks  *int `json:"tasks"`
			Queued *int `json:"queued"`
		} `json:"inFlight"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return r, errors.New("the job state's inFlight can't be decoded")
	}
	r.Tasks, r.Queued = raw.InFlight.Tasks, raw.InFlight.Queued
	return r, nil
}

func (r turnRead) String() string {
	count := func(n *int) string {
		if n == nil {
			return "missing"
		}
		return fmt.Sprint(*n)
	}
	return fmt.Sprintf("listed %t, pid %d, status %q, state %q, tempo %q, awaiting %t, inFlight tasks %s %q, queued %s",
		r.Listed, r.PID, r.Status, r.State, r.Tempo, r.Awaiting, count(r.Tasks), r.Kinds, count(r.Queued))
}

// running says why r doesn't show a live session whose turn is over, or ""
// when it does. leaves is how many background tasks the turn was told to
// start and leave running. With none, the listing has to read "idle". With
// any, exactly that many have to be in flight, and the listing may read
// "busy" (as Claude Code 2.1.353 does for as long as a task runs), "shell" or
// "idle": the status can't tell that turn from a finished one, so the caller
// also checks that the turn's last reply was served.
func (r turnRead) running(leaves int) string {
	switch {
	case !r.Listed || r.PID <= 0:
		return "no live process is listed"
	case leaves == 0 && r.Status != "idle":
		return "its listing status isn't idle"
	case leaves > 0 && r.Status != "idle" && r.Status != "shell" && r.Status != "busy":
		return "its listing status isn't busy, shell or idle"
	case r.Awaiting || r.State == "blocked":
		return "it waits on a person"
	case r.Tempo != "idle":
		return "its tempo isn't idle"
	case r.Tasks == nil || r.Queued == nil:
		return "its job state doesn't say what is in flight"
	case *r.Queued != 0:
		return "a message is queued"
	case *r.Tasks > leaves:
		return "it has work in flight"
	case *r.Tasks < leaves:
		return "the task it leaves running isn't in flight"
	}
	return ""
}

// awaitTurnEnd calls read every poll until every read over settle shows the
// same process with its turn over, and returns the first of those reads and
// when it was made. A read that disagrees, or that fails, starts the wait
// again. Past bound it gives up with the last read.
func awaitTurnEnd(ctx context.Context, read func() (turnRead, error), leaves int, bound, poll, settle time.Duration) (turnRead, time.Time, error) {
	deadline := time.Now().Add(bound)
	var first turnRead
	var since time.Time
	for {
		now := time.Now()
		r, err := read()
		why := r.running(leaves)
		if err != nil {
			why = err.Error()
		}
		switch {
		case why != "":
			since = time.Time{}
		case since.IsZero() || r.PID != first.PID:
			first, since = r, now
			why = "it has read so only just now"
		case now.Sub(since) >= settle:
			return first, since, nil
		default:
			why = "it has read so only just now"
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return r, time.Time{}, fmt.Errorf("its turn doesn't read as over: %s (%s)", why, r)
		}
		time.Sleep(poll)
	}
}

func endedTurnRead() turnRead {
	zero, none := 0, 0
	return turnRead{Listed: true, PID: 7, Status: "idle", State: "working", Tempo: "idle", Tasks: &zero, Queued: &none}
}

// awaitState calls read every poll until the job state's state is want, and
// returns the last read either way: Claude Code can set the state a little
// after the turn ends. It is for a test that needs a given state, and never
// for telling that a turn is over.
func awaitState(ctx context.Context, read func() (turnRead, error), want string, bound, poll time.Duration) (turnRead, error) {
	deadline := time.Now().Add(bound)
	for {
		r, err := read()
		if (err == nil && r.State == want) || ctx.Err() != nil || time.Now().After(deadline) {
			return r, err
		}
		time.Sleep(poll)
	}
}

func TestAwaitState(t *testing.T) {
	n := 0
	read := func() (turnRead, error) {
		r := endedTurnRead()
		if n++; n >= 3 {
			r.State = "done"
		}
		return r, nil
	}
	if r, err := awaitState(context.Background(), read, "done", 10*time.Second, time.Millisecond); err != nil || r.State != "done" || n != 3 {
		t.Errorf("a state set late: %s after %d reads, %v", r, n, err)
	}
	if r, err := awaitState(context.Background(), read, "blocked", 5*time.Millisecond, time.Millisecond); err != nil || r.State != "done" {
		t.Errorf("a state never set: %s, %v; want the last read", r, err)
	}
}

func TestTurnReadRunning(t *testing.T) {
	n := func(i int) *int { return &i }
	for _, tc := range []struct {
		name   string
		change func(*turnRead)
		leaves int
		over   bool
	}{
		{"state working", func(*turnRead) {}, 0, true},
		{"state done", func(r *turnRead) { r.State = "done" }, 0, true},
		{"state blocked", func(r *turnRead) { r.State = "blocked" }, 0, false},
		{"not listed", func(r *turnRead) { r.Listed = false }, 0, false},
		{"no pid", func(r *turnRead) { r.PID = 0 }, 0, false},
		{"status busy", func(r *turnRead) { r.Status = "busy" }, 0, false},
		{"status waiting", func(r *turnRead) { r.Status = "waiting" }, 0, false},
		{"status empty", func(r *turnRead) { r.Status = "" }, 0, false},
		{"status unknown", func(r *turnRead) { r.Status = "new" }, 0, false},
		{"status shell", func(r *turnRead) { r.Status = "shell" }, 0, false},
		{"awaiting", func(r *turnRead) { r.Awaiting = true }, 0, false},
		{"tempo active", func(r *turnRead) { r.Tempo = "active" }, 0, false},
		{"tempo blocked", func(r *turnRead) { r.Tempo = "blocked" }, 0, false},
		{"a task", func(r *turnRead) { r.Tasks = n(1) }, 0, false},
		{"a queued message", func(r *turnRead) { r.Queued = n(1) }, 0, false},
		{"tasks missing", func(r *turnRead) { r.Tasks = nil }, 0, false},
		{"queued missing", func(r *turnRead) { r.Queued = nil }, 0, false},
		{"its own task left", func(r *turnRead) { r.Status, r.Tasks = "shell", n(1) }, 1, true},
		{"its own task left, status idle", func(r *turnRead) { r.Tasks = n(1) }, 1, true},
		{"its own task left, status busy", func(r *turnRead) { r.Status, r.Tasks = "busy", n(1) }, 1, true},
		{"its own task left, status waiting", func(r *turnRead) { r.Status, r.Tasks = "waiting", n(1) }, 1, false},
		{"its own task left, status empty", func(r *turnRead) { r.Status, r.Tasks = "", n(1) }, 1, false},
		{"its own task left, tempo active", func(r *turnRead) { r.Status, r.Tasks, r.Tempo = "busy", n(1), "active" }, 1, false},
		{"its own task gone", func(r *turnRead) { r.Status = "busy" }, 1, false},
		{"one task too many", func(r *turnRead) { r.Status, r.Tasks = "shell", n(2) }, 1, false},
		{"its own task left and a queued message", func(r *turnRead) { r.Status, r.Tasks, r.Queued = "shell", n(1), n(1) }, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := endedTurnRead()
			tc.change(&r)
			if why := r.running(tc.leaves); (why == "") != tc.over {
				t.Errorf("running(%d) = %q, want over = %t (%s)", tc.leaves, why, tc.over, r)
			}
		})
	}
}

func TestReadTurn(t *testing.T) {
	const sid = "0d1db1e4-1873-4799-8eaa-9ff986014e3f"
	rows := []removalpass.ClaudeSessionRow{{ID: "other", SessionID: "other", PID: 1, Status: "busy"}, {ID: "0d1db1e4", SessionID: sid, PID: 7, Status: "idle"}}
	for _, tc := range []struct {
		name, inFlight string
		over           bool
	}{
		{"nothing in flight", `,"inFlight":{"tasks":0,"queued":0,"kinds":[]}`, true},
		{"no inFlight", ``, false},
		{"no queued", `,"inFlight":{"tasks":0,"kinds":[]}`, false},
		{"null inFlight", `,"inFlight":null`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jobs := t.TempDir()
			if err := os.Mkdir(filepath.Join(jobs, "0d1db1e4"), 0o700); err != nil {
				t.Fatal(err)
			}
			doc := `{"sessionId":"` + sid + `","state":"working","tempo":"idle"` + tc.inFlight + `}`
			if err := os.WriteFile(filepath.Join(jobs, "0d1db1e4", "state.json"), []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			r, err := readTurn(rows, jobs, sid)
			if err != nil {
				t.Fatal(err)
			}
			if r.PID != 7 || (r.running(0) == "") != tc.over {
				t.Errorf("read %s, running %q, want over = %t", r, r.running(0), tc.over)
			}
		})
	}
	if _, err := readTurn(rows, t.TempDir(), sid); err == nil {
		t.Error("a session with no job state read without an error")
	}
}

func TestAwaitTurnEnd(t *testing.T) {
	over := endedTurnRead()
	busy := endedTurnRead()
	busy.Status = "busy"
	moved := endedTurnRead()
	moved.PID = 8

	const poll, settle = time.Millisecond, 20 * time.Millisecond
	// await plays reads in order, repeating the last.
	await := func(bound time.Duration, reads ...turnRead) (turnRead, int, error) {
		n := 0
		r, _, err := awaitTurnEnd(context.Background(), func() (turnRead, error) {
			i := min(n, len(reads)-1)
			n++
			return reads[i], nil
		}, 0, bound, poll, settle)
		return r, n, err
	}

	if _, n, err := await(10*time.Second, over); err != nil || n < 2 {
		t.Errorf("a steady end: %d reads, %v; want at least two and no error", n, err)
	}
	if _, n, err := await(10*time.Second, over, busy, over); err != nil || n < 4 {
		t.Errorf("an end that a read contradicted: %d reads, %v; want the wait started again", n, err)
	}
	if r, _, err := await(10*time.Second, over, moved); err != nil || r.PID != 8 {
		t.Errorf("a process that changed: pid %d, %v; want the new process's own wait", r.PID, err)
	}
	if _, _, err := await(30*time.Millisecond, busy); err == nil || !strings.Contains(err.Error(), `status "busy"`) {
		t.Errorf("a turn that never ends: %v; want an error showing the last read", err)
	}
	fail := func() (turnRead, error) { return over, errors.New("unreadable") }
	if _, _, err := awaitTurnEnd(context.Background(), fail, 0, 30*time.Millisecond, poll, settle); err == nil {
		t.Error("reads that failed were taken as an end")
	}
}
