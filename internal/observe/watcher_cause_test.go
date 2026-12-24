package observe

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// The tests in this file run whole passes over sessions that ended in each of
// the ways the watcher tells apart. Every daemon log here starts the job
// before the line that ends it, so no answer rests on the start missing.

// The daemon log's words about sessA's job.
const (
	jobClaim  = "claimed-spare aaaaaaaa (shell)"
	jobKill   = "settled aaaaaaaa (killed)"
	jobDone   = "settled aaaaaaaa (done)"
	jobCrash  = "settled aaaaaaaa (crashed): exit 1"
	jobRetire = "retire aaaaaaaa: idle-prompt, idle 61m"
)

// The stop lines these tests look for, as cause/decision/reason.
const (
	notRuledOut  = "cause-unknown/cant-tell/stop-not-ruled-out"
	causeUnknown = "cause-unknown/cant-tell/cause-unknown"
	backingOff   = "request-failed/leave/backing-off"
	limitDue     = "usage-limit/would-act/usage-limit"
	requestDue   = "request-failed/would-act/request-failed"
	restartDue   = "host-restarted/would-act/host-restarted"
	idleDue      = "idle-retired/would-act/idle-retired"
	deathDue     = "process-died/would-act/process-died"
	tooSoon      = "process-died/leave/too-soon"
	needsPerson  = "needs-person/leave/needs-person"
	onPerson     = "stalled-on-person/leave/stalled-on-person"
	forPerson    = "waiting-on-person/leave/waiting-on-person"
)

// idleRow is sessA live and idle.
var idleRow = runner.Row{ID: sessA[:8], SessionID: sessA, PID: 11, Status: "idle", State: "blocked"}

func nobodyHolds(Marker) Holder { return HolderNone }

// openRig is a stopRig nobody else holds the session of, with one piece of
// work queued.
func openRig(t *testing.T) *stopRig {
	t.Helper()
	r := newStopRig(t)
	r.holder = nobodyHolds
	r.job(`"inFlight":{"queued":1}`)
	return r
}

// says makes the transcript end on lines.
func (r *stopRig) says(lines ...string) {
	r.t.Helper()
	text := errUserLine + "\n"
	for _, l := range lines {
		text += l + "\n"
	}
	r.write(r.transcript, text)
}

// requestLine is a failed request of kind, or of none when it is empty.
func requestLine(kind string) string {
	if kind == "" {
		return `{"type":"assistant","isApiErrorMessage":true,"timestamp":"2026-12-07T09:00:00Z","message":{"role":"assistant"}}`
	}
	return fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"error":%q,"timestamp":"2026-12-07T09:00:00Z","message":{"role":"assistant"}}`, kind)
}

func (r *stopRig) row(state string) {
	r.rows(runner.Row{ID: sessA[:8], SessionID: sessA, State: state})
}

func (r *stopRig) crashes() {
	r.log(jobClaim, jobCrash)
	r.row("failed")
}

func (r *stopRig) retires() {
	r.log(jobClaim, jobRetire, jobDone)
	r.row("done")
}

// killed is the runner's own stop.
func (r *stopRig) killed() {
	r.log(jobClaim, jobKill)
	r.row("stopped")
}

// hostRestarts loses the session to a restart of the machine at at, the
// observer's included. The record has to hold a pass that saw it live before.
func (r *stopRig) hostRestarts(at time.Time) {
	r.log(jobClaim)
	r.row("done")
	r.boot = at
	r.restart()
}

// seed edits what the store holds for sessA.
func (r *stopRig) seed(edit func(st *UnstickState)) {
	r.t.Helper()
	st, err := ReadUnstickState(r.home, sessA)
	if err != nil {
		r.t.Fatal(err)
	}
	if st.BringBack == nil {
		st.BringBack = &BringBackState{}
	}
	if st.Updated.IsZero() {
		st.Updated = limitAt
	}
	edit(&st)
	if err := WriteUnstickState(r.home, sessA, st); err != nil {
		r.t.Fatal(err)
	}
}

// bootAt is when the machine starts again in the host restart below.
var bootAt = limitAt.Add(5 * time.Minute)

// ending is one way a session that was at work ends: its last line, what
// takes its process, the stop line it ends on once its wait is over, and the
// class its stop is counted under.
type ending struct {
	last  string
	end   func(r *stopRig)
	cause string
	class Class
}

// endings are the ways a session ends with no process and is due in the end.
var endings = map[string]ending{
	"a usage-limit line":  {limitLine(limitAt, limitResets, "five_hour"), (*stopRig).crashes, limitDue, ClassProcessDied},
	"a server-error line": {requestLine("server_error"), (*stopRig).crashes, requestDue, ClassProcessDied},
	"a crash":             {errCleanReply, (*stopRig).crashes, deathDue, ClassProcessDied},
	"a retirement":        {errCleanReply, (*stopRig).retires, idleDue, ClassRetired},
	"a host restart":      {errCleanReply, func(r *stopRig) { r.hostRestarts(bootAt) }, restartDue, ClassProcessDied},
}

// TestSomebodysOwnStopHidesEveryCause takes each cause a session is brought
// back from past its due time, and then each thing that says somebody may
// have stopped it. None of them is due any more, on any later pass or after
// a restart of the observer.
func TestSomebodysOwnStopHidesEveryCause(t *testing.T) {
	seen := limitAt.Add(-10 * time.Minute)
	owners := map[string]struct {
		stop func(r *stopRig)
		want string
	}{
		"a niwa stop":               {func(r *stopRig) { r.stop.StopNote.Kind = NoteStanding }, "stopped-on-purpose/leave/stopped-on-purpose"},
		"one that may be released":  {func(r *stopRig) { r.stop.StopNote.Kind = NoteReleaseUnknown }, "stopped-on-purpose/cant-tell/release-unknown"},
		"a note nobody can read":    {func(r *stopRig) { r.stop.StopNote.Kind = NoteUnreadable }, "cause-unknown/cant-tell/stop-note-unreadable"},
		"a retask's stop":           {func(r *stopRig) { r.stop.StopNote.Kind = NoteRetask }, "retask-stopped/leave/retask-stopped"},
		"a job listed stopped":      {func(r *stopRig) { r.row("stopped") }, notRuledOut},
		"a kill before that ending": {func(r *stopRig) { r.killedFirst() }, notRuledOut},
	}
	for how, e := range endings {
		run := func(t *testing.T, stop func(*stopRig)) *stopRig {
			r := openRig(t)
			r.says(e.last)
			r.rows(busy(sessA, sessA[:8]))
			r.at(seen)
			e.end(r)
			stop(r)
			r.at(limitAt.Add(10 * time.Minute))
			r.at(limitAt.Add(12 * time.Minute))
			r.at(limitResets.Add(48 * time.Hour))
			r.restart()
			r.at(limitResets.Add(96 * time.Hour))
			return r
		}
		t.Run(how, func(t *testing.T) {
			words := run(t, func(*stopRig) {}).words()
			if len(words) == 0 || words[len(words)-1] != e.cause {
				t.Fatalf("with nobody's stop: %v, want it to end on %s", words, e.cause)
			}
		})
		for owner, o := range owners {
			if how == "a host restart" && owner == "a kill before that ending" {
				// The log's last word on a job the restart stopped is its
				// start, so a job it shows killed is never one of those.
				continue
			}
			t.Run(how+", "+owner, func(t *testing.T) {
				run(t, o.stop).want(o.want)
			})
		}
	}
}

// killedFirst puts the runner's own stop after the job's start and before
// whatever ended it.
func (r *stopRig) killedFirst() {
	r.t.Helper()
	data, err := os.ReadFile(r.daemon)
	if err != nil {
		r.t.Fatal(err)
	}
	claim := daemonLine(claimedAt, jobClaim)
	r.write(r.daemon, claim+daemonLine(claimedAt.Add(time.Second), jobKill)+string(data[len(claim):]))
}

// TestListedTwiceHidesEveryCause lists a session twice after each ending, with
// rows that would each be due alone.
func TestListedTwiceHidesEveryCause(t *testing.T) {
	for name, e := range endings {
		t.Run(name, func(t *testing.T) {
			r := openRig(t)
			r.says(e.last)
			r.rows(busy(sessA, sessA[:8]))
			r.at(limitAt.Add(-10 * time.Minute))
			e.end(r)
			row := r.reader.listing.Rows[0]
			r.rows(row, row)
			r.at(limitAt.Add(10 * time.Minute))
			r.at(limitResets.Add(48 * time.Hour))
			r.restart()
			r.at(limitResets.Add(96 * time.Hour))
			r.want(causeUnknown)
			r.rows(row)
			r.at(limitResets.Add(97 * time.Hour))
			r.at(limitResets.Add(98 * time.Hour))
			if words := r.words(); words[len(words)-1] != e.cause {
				t.Fatalf("listed once: %v, want it to end on %s", words, e.cause)
			}
		})
	}
}

// TestDecidingAboutAStopMovesNoCount counts each ending as one stop of its
// own class, however many decision lines it gets.
func TestDecidingAboutAStopMovesNoCount(t *testing.T) {
	stalls := func(r *stopRig) { r.rows(idleRow) }
	all := map[string]ending{
		"a usage-limit stall":  {limitLine(limitAt, limitResets, "five_hour"), stalls, limitDue, ClassUsageLimit},
		"a server-error stall": {requestLine("server_error"), stalls, requestDue, ClassFailedRequest},
	}
	maps.Copy(all, endings)
	for name, e := range all {
		t.Run(name, func(t *testing.T) {
			r := openRig(t)
			r.says(e.last)
			r.rows(busy(sessA, sessA[:8]))
			r.at(limitAt.Add(-10 * time.Minute))
			e.end(r)
			first := limitAt.Add(10 * time.Minute)
			r.at(first)
			r.at(first.Add(2 * time.Minute))
			r.facts.Wait.Value = true
			r.at(limitResets.Add(time.Hour))
			r.facts.Wait.Value = false
			r.at(limitResets.Add(2 * time.Hour))
			if n := len(r.words()); n < 3 {
				t.Fatalf("only %d stop lines: %v", n, r.words())
			}
			lines, err := readHostRecord(r.home)
			if err != nil {
				t.Fatal(err)
			}
			if got := stopsOf(lines); len(got) != 1 || got[0].Session != sessA || !got[0].T.Equal(first) || got[0].Class != e.class {
				t.Fatalf("stops = %+v, want one at %v of %q", got, first, e.class)
			}
			s, err := ReadSummary(r.home)
			if err != nil || s.Stops != 1 || s.CantTell != 0 {
				t.Fatalf("summary = %+v, %v", s, err)
			}
		})
	}
}

// TestAStallTheRunnerStoppedIsNeverDue stops a session that stood on an error
// with the runner's own stop, alone and with a successor at work beside it.
func TestAStallTheRunnerStoppedIsNeverDue(t *testing.T) {
	for name, tc := range map[string]struct{ line, first string }{
		"a usage limit":    {limitLine(limitAt, limitResets, "five_hour"), beforeReset},
		"a failed request": {requestLine("server_error"), backingOff},
	} {
		for _, successor := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, successor %v", name, successor), func(t *testing.T) {
				r := openRig(t)
				r.says(tc.line)
				r.rows(idleRow)
				r.at(limitAt.Add(time.Minute))
				r.want(tc.first)
				r.killed()
				if successor {
					if err := WriteMarker(hostdir.ObserverWatchedDir(r.home), testMarker(sessB)); err != nil {
						t.Fatal(err)
					}
					r.rows(r.reader.listing.Rows[0], busy(sessB, sessB[:8]))
				}
				for _, after := range []time.Duration{3 * time.Minute, 6 * time.Minute, time.Hour, 4 * time.Hour} {
					r.at(limitAt.Add(after))
				}
				r.restart()
				r.at(limitAt.Add(48 * time.Hour))
				r.want(tc.first, notRuledOut)
				if l := r.last(); l["settle"] != "killed" {
					t.Fatalf("line = %v", l)
				}
			})
		}
	}
}

// TestAServerErrorBacksOff waits longer after each attempt, counted from the
// pass that first saw the stop.
func TestAServerErrorBacksOff(t *testing.T) {
	first := limitAt.Add(10 * time.Minute)
	for attempts, wait := range []time.Duration{5 * time.Minute, 15 * time.Minute, 45 * time.Minute} {
		for name, row := range map[string]runner.Row{"stopped": stopRow, "stalled": idleRow} {
			t.Run(fmt.Sprintf("%s after %d", name, attempts), func(t *testing.T) {
				r := openRig(t)
				r.says(requestLine("server_error"))
				r.rows(row)
				if attempts > 0 {
					r.seed(func(st *UnstickState) { st.BringBack.Attempts = map[Cause]int{CauseRequestFailed: attempts} })
				}
				r.at(first)
				r.at(first.Add(wait - time.Second))
				r.want(backingOff)
				if n, _ := r.last()["attempts"].(float64); int(n) != attempts {
					t.Fatalf("line = %v", r.last())
				}
				r.at(first.Add(wait))
				r.want(backingOff, requestDue)
			})
		}
	}
}

// TestFailedRequestsByKind reads each kind of failed request the runner
// writes. A live session on one the watcher doesn't know keeps its turn-ended
// class and gets no decision.
func TestFailedRequestsByKind(t *testing.T) {
	for kind, want := range map[string]string{
		"server_error": backingOff, "authentication_failed": needsPerson, "invalid_request": needsPerson,
		"": causeUnknown, "model_not_found": causeUnknown,
	} {
		t.Run("stopped on "+kind, func(t *testing.T) {
			r := openRig(t)
			r.says(requestLine(kind))
			r.at(limitAt.Add(10 * time.Minute))
			r.want(want)
		})
	}
	t.Run("stalled on an unknown kind", func(t *testing.T) {
		r := openRig(t)
		r.says(requestLine("model_not_found"))
		r.rows(idleRow)
		r.at(limitAt.Add(10 * time.Minute))
		r.want()
	})
}

// TestASecondLimitMovesTheWait gives a stalled session a second usage-limit
// line, whose reset it then waits for, and then a turn that ends normally.
func TestASecondLimitMovesTheWait(t *testing.T) {
	r := openRig(t)
	first := limitAt.Add(10 * time.Minute)
	r.rows(idleRow)
	r.at(first)
	later := limitResets.Add(2 * time.Hour)
	r.says(limitLine(limitAt, limitResets, "five_hour"), errUserLine, limitLine(limitAt.Add(time.Hour), later, "seven_day"))
	r.at(first.Add(time.Hour))
	r.at(first.Add(time.Hour + 2*time.Minute))
	r.want(beforeReset, beforeReset)
	if l := r.last(); l["resets"] != later.Format(time.RFC3339) || l["limit_type"] != "seven_day" {
		t.Fatalf("line = %v", l)
	}
	r.at(limitResets.Add(ResetGrace))
	r.want(beforeReset, beforeReset)
	r.says(limitLine(limitAt, limitResets, "five_hour"), errUserLine, errCleanReply)
	r.at(limitResets.Add(3 * time.Minute))
	r.at(later.Add(time.Hour))
	r.want(beforeReset, beforeReset)
	if k := r.kept(); k.Cause != "" || !k.FirstSeen.IsZero() || k.LastLive.What != LiveIdle {
		t.Fatalf("kept = %+v", k)
	}
}

// TestAStallOwedAnAnswerIsLeft stalls a session on a usage limit after each
// thing it can have been doing and with each thing its job state can say.
func TestAStallOwedAnAnswerIsLeft(t *testing.T) {
	work, prompt := busy(sessA, sessA[:8]), waitingRowFor(sessA, "sandbox request")
	for name, tc := range map[string]struct {
		before *runner.Row
		job    string
		want   string
	}{
		"an open question":                {&work, `"needsAsk":{"q":1}`, onPerson},
		"a block record":                  {&work, `"block":{"kind":"x"}`, onPerson},
		"on a dialog before":              {&prompt, ``, onPerson},
		"only a stated need":              {&work, `"needs":"wait for the reset"`, beforeReset},
		"a stated need, never seen":       {nil, `"needs":"wait for the reset"`, causeUnknown},
		"a question that can't be read":   {&work, `"needsAsk":7`, causeUnknown},
		"a block that can't be read":      {&work, `"block":7`, causeUnknown},
		"nothing asked, never seen":       {nil, ``, beforeReset},
		"only the word blocked":           {&work, `"state":"blocked"`, beforeReset},
		"a dialog before, a stated need":  {&prompt, `"needs":"wait"`, onPerson},
		"a dialog before, job unreadable": {&prompt, `"needsAsk":7`, onPerson},
	} {
		t.Run(name, func(t *testing.T) {
			r := openRig(t)
			if tc.before != nil {
				r.rows(*tc.before)
				r.at(limitAt.Add(-2 * time.Minute))
			}
			r.job(tc.job)
			r.rows(idleRow)
			r.at(limitAt.Add(10 * time.Minute))
			r.at(limitAt.Add(12 * time.Minute))
			r.want(tc.want)
		})
	}
}

// TestAStoppedSessionOwedAnAnswerIsLeft takes the process of a session that
// asked something while it was last seen at work, with and without an error
// line after the question.
func TestAStoppedSessionOwedAnAnswerIsLeft(t *testing.T) {
	seen := limitAt.Add(-10 * time.Minute)
	for name, end := range map[string]func(*stopRig){
		"crashed": (*stopRig).crashes, "retired": (*stopRig).retires,
		"lost to a host restart": func(r *stopRig) { r.hostRestarts(limitAt) },
	} {
		for last, tc := range map[string]struct{ line, want string }{
			"on a usage limit":   {limitLine(limitAt, limitResets, "five_hour"), onPerson},
			"on an unknown kind": {requestLine("model_not_found"), onPerson},
			"on no error":        {errCleanReply, forPerson},
		} {
			want := tc.want
			if name == "retired" && last == "on an unknown kind" {
				// Nothing else says what stopped it, so its class is can't
				// tell, which comes before the answer it is owed.
				want = causeUnknown
			}
			t.Run(name+" "+last, func(t *testing.T) {
				r := openRig(t)
				r.says(tc.line)
				r.rows(busy(sessA, sessA[:8]))
				r.at(seen)
				r.job(`"needsAsk":{"q":1},"inFlight":{"queued":1}`)
				end(r)
				r.at(limitAt.Add(10 * time.Minute))
				r.at(limitResets.Add(48 * time.Hour))
				r.want(want)
			})
		}
	}
}

// TestAStallKeepsItsCauseOnceItsProcessGoes crashes, retires and loses to a
// host restart a session that stood on an error. The error still decides, and
// its wait still counts from the pass that first saw the stall.
func TestAStallKeepsItsCauseOnceItsProcessGoes(t *testing.T) {
	first := limitAt.Add(10 * time.Minute)
	ends := map[string]func(*stopRig){
		"crashed": (*stopRig).crashes, "retired": (*stopRig).retires,
		"lost to a host restart": func(r *stopRig) { r.hostRestarts(first.Add(time.Minute)) },
	}
	for name, tc := range map[string]struct {
		line, word string
		cause      Cause
		due        time.Time
		dueWord    string
	}{
		"a usage limit":     {limitLine(limitAt, limitResets, "five_hour"), beforeReset, CauseUsageLimit, limitResets.Add(ResetGrace), limitDue},
		"a server error":    {requestLine("server_error"), backingOff, CauseRequestFailed, first.Add(5 * time.Minute), requestDue},
		"a refused request": {requestLine("invalid_request"), needsPerson, CauseNeedsPerson, first.Add(48 * time.Hour), ""},
	} {
		for how, end := range ends {
			t.Run(name+", "+how, func(t *testing.T) {
				r := openRig(t)
				r.says(tc.line)
				r.rows(idleRow)
				r.at(first)
				end(r)
				r.at(first.Add(2 * time.Minute))
				r.at(tc.due.Add(-time.Second))
				r.want(tc.word)
				if k := r.kept(); k.Cause != tc.cause || !k.FirstSeen.Equal(first) {
					t.Fatalf("kept = %+v", k)
				}
				r.at(tc.due)
				if tc.dueWord == "" {
					r.want(tc.word)
				} else {
					r.want(tc.word, tc.dueWord)
				}
			})
		}
	}
}

// TestAStallOutlastsAPassThatCantReadIt puts one pass that can't read a live
// stalled session between two that can.
func TestAStallOutlastsAPassThatCantReadIt(t *testing.T) {
	first := limitAt.Add(10 * time.Minute)
	line := requestLine("server_error")
	for name, tc := range map[string]struct{ blind, mend func(r *stopRig) }{
		"the transcript": {
			func(r *stopRig) {
				if err := os.Remove(r.transcript); err != nil {
					r.t.Fatal(err)
				}
			},
			func(r *stopRig) { r.says(line) },
		},
		"the row": {
			func(r *stopRig) {
				odd := idleRow
				odd.Status = "a status nobody knows"
				r.rows(odd)
			},
			func(r *stopRig) { r.rows(idleRow) },
		},
		"the listing": {
			func(r *stopRig) { r.reader.listErr = errors.New("claude agents: exit status 1") },
			func(r *stopRig) { r.reader.listErr = nil },
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := openRig(t)
			r.says(line)
			r.rows(waitingRowFor(sessA, "sandbox request"))
			r.at(limitAt)
			r.rows(busy(sessA, sessA[:8]))
			r.at(limitAt.Add(2 * time.Minute))
			r.rows(idleRow)
			r.at(first)
			tc.blind(r)
			r.at(first.Add(2 * time.Minute))
			tc.mend(r)
			r.at(first.Add(4 * time.Minute))
			k := r.kept()
			if k.Cause != CauseRequestFailed || !k.FirstSeen.Equal(first) || k.LastLive.What != LiveStalled || k.LastLive.Before != LiveWorking {
				t.Fatalf("kept = %+v, last live %+v", k, k.LastLive)
			}
			r.at(first.Add(5 * time.Minute))
			r.want(backingOff, requestDue)
		})
	}
}

// TestARetiredSessionWaitsForWork leaves a session retired while idle until
// something is queued for it.
func TestARetiredSessionWaitsForWork(t *testing.T) {
	const noWork, unread = "idle-retired/leave/no-work", "idle-retired/cant-tell/queue-unreadable"
	r := openRig(t)
	r.says(errCleanReply)
	r.retires()
	r.job(`"inFlight":{"queued":0}`)
	at := limitAt
	next := func() { at = at.Add(2 * time.Minute); r.at(at) }
	next()
	next()
	r.want(noWork)
	r.job(``)
	next()
	r.want(noWork, unread)
	r.job(`"inFlight":{"queued":1}`)
	next()
	r.want(noWork, unread, idleDue)
}

// TestAHostRestartIsReadWithWhatTheSessionWasDoing decides a session a host
// restart stopped on the first pass after it.
func TestAHostRestartIsReadWithWhatTheSessionWasDoing(t *testing.T) {
	odd := idleRow
	odd.Status = "a status nobody knows"
	for name, tc := range map[string]struct {
		row    runner.Row
		forget bool
		want   string
	}{
		"at work":            {busy(sessA, sessA[:8]), false, restartDue},
		"idle":               {idleRow, false, idleDue},
		"on a dialog":        {waitingRowFor(sessA, "sandbox request"), false, forPerson},
		"nobody could tell":  {odd, false, causeUnknown},
		"nothing kept of it": {busy(sessA, sessA[:8]), true, causeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			r := openRig(t)
			r.says(errCleanReply)
			r.rows(tc.row)
			r.at(limitAt)
			if tc.forget {
				r.seed(func(st *UnstickState) { st.BringBack.LastLive = nil })
			}
			r.hostRestarts(limitAt.Add(time.Minute))
			r.at(limitAt.Add(2 * time.Minute))
			r.want(tc.want)
			if l := r.last(); l["class"] != string(ClassProcessDied) || r.w.last[sessA].Reason != ReasonStoppedByReboot {
				t.Fatalf("line = %v, reading %+v", l, r.w.last[sessA])
			}
		})
	}
}

// TestADeathIsSeenTwice waits one pass after a crash, since the runner may be
// about to start the session again itself.
func TestADeathIsSeenTwice(t *testing.T) {
	at := func(minutes int) time.Time { return limitAt.Add(time.Duration(minutes) * time.Minute) }
	dead := func(t *testing.T) *stopRig {
		r := openRig(t)
		r.says(errCleanReply)
		r.rows(busy(sessA, sessA[:8]))
		r.at(at(0))
		r.crashes()
		r.at(at(2))
		r.want(tooSoon)
		return r
	}
	t.Run("two passes in a row", func(t *testing.T) {
		r := dead(t)
		r.at(at(4))
		r.want(tooSoon, deathDue)
	})
	t.Run("a restart of the observer between them", func(t *testing.T) {
		r := dead(t)
		r.restart()
		r.at(at(4))
		r.want(tooSoon, deathDue)
	})
	t.Run("running again between them", func(t *testing.T) {
		r := dead(t)
		r.rows(busy(sessA, sessA[:8]))
		r.at(at(4))
		r.crashes()
		r.at(at(6))
		r.want(tooSoon, tooSoon)
		r.at(at(8))
		r.want(tooSoon, tooSoon, deathDue)
	})
	t.Run("maybe running between them", func(t *testing.T) {
		r := dead(t)
		maybe := stopRow
		maybe.Status = "busy"
		r.rows(maybe)
		r.at(at(4))
		r.crashes()
		r.at(at(6))
		r.want(tooSoon)
		r.at(at(8))
		r.want(tooSoon, deathDue)
	})
}

// TestAWakeOfTheWakePassComesFirst leaves a session that is due to a wake the
// wake pass has waiting. One that would settle by itself counts for an hour;
// one niwa can't make out counts for as long as it is there.
func TestAWakeOfTheWakePassComesFirst(t *testing.T) {
	const owned = "usage-limit/leave/wake-owned"
	held := func(reason string) WakeFact {
		return WakeFact{Known: true, Found: true, State: "held", Reason: reason}
	}
	start := limitResets.Add(time.Hour)
	stopped, stalled := stopRow, idleRow
	for name, tc := range map[string]struct {
		wake WakeFact
		row  runner.Row
		want []string
	}{
		"claimed":                             {WakeFact{Known: true, Found: true, State: "claimed"}, stopped, []string{owned, limitDue}},
		"held after a person's turn":          {held("quiet-period"), stopped, []string{owned, limitDue}},
		"held after it, live":                 {held("quiet-period"), stalled, []string{owned, limitDue}},
		"held for a process now gone":         {held("running"), stopped, []string{owned, limitDue}},
		"held long for a process now gone":    {held("running-overdue"), stopped, []string{owned, limitDue}},
		"held for a terminal now gone":        {held("attached"), stopped, []string{owned, limitDue}},
		"held for a process still there":      {held("running"), stalled, []string{limitDue}},
		"a record that can't be read":         {WakeFact{}, stopped, []string{owned}},
		"held for a reason nobody knows":      {held("a new word"), stopped, []string{owned}},
		"in a state nobody knows":             {WakeFact{Known: true, Found: true, State: "a new word"}, stopped, []string{owned}},
		"held for the wake pass's own limit":  {held("wake-limit"), stopped, []string{limitDue}},
		"held while its switch is off":        {held("switch-off"), stopped, []string{limitDue}},
		"delivered":                           {WakeFact{Known: true, Found: true, Settled: true, State: "delivered"}, stopped, []string{limitDue}},
		"claimed long ago and marked settled": {WakeFact{Known: true, Found: true, Settled: true, State: "claimed"}, stopped, []string{limitDue}},
		"no record":                           {WakeFact{Known: true}, stopped, []string{limitDue}},
	} {
		t.Run(name, func(t *testing.T) {
			r := openRig(t)
			r.rows(tc.row)
			r.stop.WakeRecord = tc.wake
			r.at(start)
			r.at(start.Add(30 * time.Minute))
			r.restart()
			r.at(start.Add(60*time.Minute - time.Second))
			r.want(tc.want[0])
			r.at(start.Add(60 * time.Minute))
			r.want(tc.want...)
		})
	}
	t.Run("a new reason counts afresh", func(t *testing.T) {
		r := openRig(t)
		r.stop.WakeRecord = held("running")
		r.at(start)
		r.stop.WakeRecord = held("running-overdue")
		r.at(start.Add(50 * time.Minute))
		r.at(start.Add(70 * time.Minute))
		r.want(owned)
		r.at(start.Add(110 * time.Minute))
		r.want(owned, limitDue)
	})
}

// TestWhatLeavesADueSession takes a session that is due and gives it each
// fact that leaves it, and each that can't be read.
func TestWhatLeavesADueSession(t *testing.T) {
	now := limitResets.Add(time.Hour)
	recent := Fact[time.Time]{Value: now.Add(-PersonWindow + time.Second), OK: true}
	hostActs := func(n int) func(r *stopRig) {
		return func(r *stopRig) {
			if err := WriteUnstickHost(r.home, UnstickHost{Acts: actsAt(now, n)}, now); err != nil {
				r.t.Fatal(err)
			}
		}
	}
	seed := func(edit func(st *UnstickState)) func(r *stopRig) {
		return func(r *stopRig) { r.seed(edit) }
	}
	for name, tc := range map[string]struct {
		edit func(r *stopRig)
		want string
	}{
		"nothing":                     {func(*stopRig) {}, limitDue},
		"over":                        {func(r *stopRig) { r.stop.Over = OverYes }, "usage-limit/leave/over"},
		"over, unreadable":            {func(r *stopRig) { r.stop.Over = OverUnreadable }, "usage-limit/cant-tell/over-unreadable"},
		"interactive":                 {func(r *stopRig) { r.facts.Mode.Value = ModeInteractive }, "usage-limit/leave/interactive"},
		"mode, unreadable":            {func(r *stopRig) { r.facts.Mode.OK = false }, "usage-limit/cant-tell/mode-unreadable"},
		"a wait record":               {func(r *stopRig) { r.facts.Wait.Value = true }, "usage-limit/leave/held"},
		"wait record, unreadable":     {func(r *stopRig) { r.facts.Wait.OK = false }, "usage-limit/cant-tell/hold-unreadable"},
		"a person active":             {func(r *stopRig) { r.facts.LastPersonActivity = recent }, "usage-limit/leave/person-active"},
		"a person, unreadable":        {func(r *stopRig) { r.facts.LastPersonActivity.OK = false }, "usage-limit/cant-tell/activity-unreadable"},
		"an unattributed turn":        {func(r *stopRig) { r.facts.LastUnattributedActivity = recent }, "usage-limit/leave/unattributed-active"},
		"unattributed, unreadable":    {func(r *stopRig) { r.facts.LastUnattributedActivity.OK = false }, "usage-limit/cant-tell/unattributed-unreadable"},
		"three attempts":              {seed(func(st *UnstickState) { st.BringBack.Attempts = map[Cause]int{CauseUsageLimit: 3} }), "usage-limit/leave/attempts-used"},
		"three for another cause":     {seed(func(st *UnstickState) { st.BringBack.Attempts = map[Cause]int{CauseRequestFailed: 3} }), limitDue},
		"three undelivered":           {seed(func(st *UnstickState) { st.BringBack.Undelivered = actsAt(now.Add(-2*time.Hour), 3) }), "usage-limit/leave/gave-up"},
		"one undelivered lately":      {seed(func(st *UnstickState) { st.BringBack.Undelivered = actsAt(now, 1) }), "usage-limit/leave/retry-wait"},
		"one from before it ran":      {seed(func(st *UnstickState) { st.BringBack.RetryFrom = now.Add(-time.Minute) }), "usage-limit/leave/retry-wait"},
		"one undelivered long ago":    {seed(func(st *UnstickState) { st.BringBack.Undelivered = []time.Time{now.Add(-AttemptLapse)} }), limitDue},
		"six wakes":                   {seed(func(st *UnstickState) { st.Wakes = actsAt(now, 6) }), "usage-limit/leave/daily-limit"},
		"five wakes":                  {seed(func(st *UnstickState) { st.Wakes = actsAt(now, 5) }), limitDue},
		"the dialog's attempts alone": {seed(func(st *UnstickState) { st.Attempts = 3 }), limitDue},
		"twelve acts on the host":     {hostActs(12), "usage-limit/leave/host-limit"},
		"eleven acts on the host":     {hostActs(11), limitDue},
	} {
		t.Run(name, func(t *testing.T) {
			r := openRig(t)
			tc.edit(r)
			r.at(now)
			r.want(tc.want)
		})
	}
}

// TestAnActTheHostRestartCutShortCounts counts an act the store still shows in
// flight as a wake of the day, since it may have sent one before the machine
// went down.
func TestAnActTheHostRestartCutShortCounts(t *testing.T) {
	for wakes, want := range map[int]string{4: restartDue, 5: "host-restarted/leave/daily-limit"} {
		r := openRig(t)
		r.says(errCleanReply)
		r.rows(busy(sessA, sessA[:8]))
		r.at(limitAt)
		r.seed(func(st *UnstickState) { st.Wakes, st.InFlight = actsAt(limitAt, wakes), limitAt })
		r.hostRestarts(limitAt.Add(time.Minute))
		r.at(limitAt.Add(2 * time.Minute))
		r.want(want)
	}
}

// TestTheRunnersWordGoesWithItsReason leaves how the runner says a job ended
// off a line whose reason is an earlier check, and puts it on once that check
// passes and the stop itself is the reason.
func TestTheRunnersWordGoesWithItsReason(t *testing.T) {
	r := openRig(t)
	r.killed()
	r.stop.Over = OverUnreadable
	r.at(limitResets.Add(time.Hour))
	r.want("cause-unknown/cant-tell/over-unreadable")
	if l := r.last(); l["settle"] != nil {
		t.Fatalf("line = %v, want no settle word", l)
	}
	r.stop.Over = OverNo
	r.at(limitResets.Add(time.Hour + 2*time.Minute))
	r.want("cause-unknown/cant-tell/over-unreadable", notRuledOut)
	if l := r.last(); l["settle"] != "killed" {
		t.Fatalf("line = %v, want the settle word", l)
	}
}

// TestAStopEndsWithItsSession ends a kept stop on a pass that finds the
// session finished or gone. The state normally goes with the marker right after
// that pass; here it stays, as it does when the marker can't be removed, and a
// later death is still a new one.
func TestAStopEndsWithItsSession(t *testing.T) {
	for name, reading := range map[string]Reading{
		"finished": {Class: ClassFinished, Reason: ReasonDoneQuietTree},
		"gone":     {Class: ClassGone, Reason: ReasonRemovalGone},
	} {
		t.Run(name, func(t *testing.T) {
			r := openRig(t)
			r.says(errCleanReply)
			r.rows(busy(sessA, sessA[:8]))
			r.at(limitAt)
			r.crashes()
			r.at(limitAt.Add(2 * time.Minute))
			r.want(tooSoon)

			now := limitAt.Add(4 * time.Minute)
			var host *hostHistory
			d := r.w.decideStop(Marker{SessionID: sessA}, stopReading{Reading: reading, Now: now}, false, &host)
			if d.line != nil {
				t.Fatalf("line = %+v, want none", d.line)
			}
			r.w.keepStop(d, now)
			if k := r.kept(); k.Cause != "" || !k.FirstSeen.IsZero() || k.Reason != "" {
				t.Fatalf("kept = %+v, want no stop", k)
			}

			r.at(limitAt.Add(6 * time.Minute))
			r.want(tooSoon, tooSoon)
		})
	}
}

// TestAQuietStopIsWrittenOnce writes one line over ten passes that find the
// same, and one more when the reason changes.
func TestAQuietStopIsWrittenOnce(t *testing.T) {
	r := openRig(t)
	for i := range 10 {
		r.at(limitAt.Add(time.Duration(10+2*i) * time.Minute))
	}
	r.want(beforeReset)
	r.facts.Wait.Value = true
	r.at(limitAt.Add(40 * time.Minute))
	r.at(limitAt.Add(42 * time.Minute))
	r.want(beforeReset, "usage-limit/leave/held")
}

// TestAModeCommandDecidesABringBack asks the workspace's mode command about a
// stop: one with final_say for the session's mode, before the table, and one
// without it only about a session the table lets through, which it can hold
// back and nothing else.
func TestAModeCommandDecidesABringBack(t *testing.T) {
	const cmd = ".niwa/answers/mode.sh"
	answer := func(final bool, a ModeAnswer) func(bool, time.Time) ModeAnswer {
		a.Configured, a.FinalSay, a.Command = true, final, cmd
		return func(asked bool, _ time.Time) ModeAnswer {
			if asked != final {
				return ModeAnswer{}
			}
			return a
		}
	}
	due := limitResets.Add(time.Hour)
	mode := func(v string) Fact[string] { return Fact[string]{Value: v, OK: true} }
	for name, tc := range map[string]struct {
		answer   func(bool, time.Time) ModeAnswer
		own      Fact[string]
		at       time.Time
		over     OverFact
		want     string
		question bool
		source   any
		asked    int
	}{
		"final, interactive":                   {answer(true, ModeAnswer{Mode: ModeInteractive}), mode(ModeAuto), due, OverNo, "usage-limit/leave/interactive", true, "workspace", 1},
		"final, auto over niwa's interactive":  {answer(true, ModeAnswer{Mode: ModeAuto}), mode(ModeInteractive), due, OverNo, limitDue, true, "workspace", 1},
		"final, auto over an unreadable mode":  {answer(true, ModeAnswer{Mode: ModeAuto}), Fact[string]{}, due, OverNo, limitDue, true, "workspace", 1},
		"final, left to niwa's record":         {answer(true, ModeAnswer{Mode: ModeOwnRecord}), mode(ModeInteractive), due, OverNo, "usage-limit/leave/interactive", true, "niwa", 1},
		"final, a mode set by hand":            {answer(true, ModeAnswer{Mode: ModeAuto, HandKept: true}), mode(ModeInteractive), due, OverNo, "usage-limit/leave/interactive", false, "niwa", 1},
		"final, no answer":                     {answer(true, ModeAnswer{Fail: WhyAnswerTimeout}), mode(ModeAuto), due, OverNo, "usage-limit/cant-tell/answer-timeout", true, nil, 1},
		"final, no answer, before the reset":   {answer(true, ModeAnswer{Fail: WhyAnswerFailed}), mode(ModeAuto), limitAt, OverNo, "usage-limit/cant-tell/answer-failed", true, nil, 1},
		"final, no answer for a unit over":     {answer(true, ModeAnswer{Fail: WhyAnswerFailed}), mode(ModeAuto), due, OverYes, "usage-limit/leave/over", false, nil, 0},
		"no final say, interactive":            {answer(false, ModeAnswer{Mode: ModeInteractive}), mode(ModeAuto), due, OverNo, "usage-limit/leave/workspace-held", true, nil, 2},
		"no final say, auto":                   {answer(false, ModeAnswer{Mode: ModeAuto}), mode(ModeAuto), due, OverNo, limitDue, true, nil, 2},
		"no final say, no answer":              {answer(false, ModeAnswer{Fail: WhyAnswerUndecided}), mode(ModeAuto), due, OverNo, "usage-limit/cant-tell/answer-undecided", true, nil, 2},
		"no final say, before the reset":       {answer(false, ModeAnswer{Mode: ModeInteractive}), mode(ModeAuto), limitAt, OverNo, beforeReset, false, nil, 1},
		"no final say, interactive for itself": {answer(false, ModeAnswer{Mode: ModeAuto}), mode(ModeInteractive), due, OverNo, "usage-limit/leave/interactive", false, nil, 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := openRig(t)
			asked := 0
			r.mode = func(final bool, now time.Time) ModeAnswer { asked++; return tc.answer(final, now) }
			r.facts.Mode, r.stop.Over = tc.own, tc.over
			r.at(tc.at)
			r.want(tc.want)
			l := r.last()
			if got := l["question"] == "mode" && l["command"] == cmd; got != tc.question || l["mode_source"] != tc.source {
				t.Errorf("line = %v, want the command named %v and the mode from %v", l, tc.question, tc.source)
			}
			if asked != tc.asked {
				t.Errorf("asked %d times, want %d", asked, tc.asked)
			}
		})
	}
}

// TestStopsAreDecidedInThePassesOrder asks about the sessions the workspace's
// answers skipped last time first, so a spent budget doesn't always fall on
// the same ones.
func TestStopsAreDecidedInThePassesOrder(t *testing.T) {
	r := openRig(t)
	if err := WriteMarker(hostdir.ObserverWatchedDir(r.home), testMarker(sessB)); err != nil {
		t.Fatal(err)
	}
	other := stopRow
	other.ID, other.SessionID = sessB[:8], sessB
	r.rows(stopRow, other)
	var asked []string
	r.w.cfg.StopFacts = func(m Marker, _ time.Time) StopFacts { asked = append(asked, m.SessionID); return r.stop }
	quiet := TreeReading{Tree: TreeQuiet, Process: ProcessGone}
	r.w.cfg.Trees = func(context.Context, []TreeQuery) map[string]TreeReading {
		return map[string]TreeReading{sessA: quiet, sessB: quiet}
	}
	r.at(limitAt.Add(10 * time.Minute))
	r.w.cfg.PassBegin = func(time.Time) []string { return []string{sessB} }
	r.at(limitAt.Add(12 * time.Minute))
	if want := []string{sessA, sessB, sessB, sessA}; !slices.Equal(asked, want) {
		t.Fatalf("asked about %v, want %v", asked, want)
	}
}

// TestAStopThePassHadNoTimeForKeepsItsLine skips the workspace's mode command
// for want of time. A stop with a line keeps it and writes nothing; one with
// no line, or whose cause or reset time changed, says it couldn't be asked.
// Neither is ever recorded as let through, and a command that ran and failed
// is still written.
func TestAStopThePassHadNoTimeForKeepsItsLine(t *testing.T) {
	const timeout = "usage-limit/cant-tell/answer-timeout"
	due := limitResets.Add(time.Hour)
	auto := ModeAnswer{Mode: ModeAuto}
	skip := ModeAnswer{Fail: WhyAnswerTimeout, Skipped: true}
	type step struct {
		at     time.Time
		answer ModeAnswer
		change func(*stopRig)
	}
	for name, tc := range map[string]struct {
		steps []step
		want  []string
	}{
		"let through before": {[]step{{due, auto, nil}, {due.Add(2 * time.Minute), skip, nil}, {due.Add(4 * time.Minute), auto, nil}}, []string{limitDue}},
		"no line yet":        {[]step{{due, skip, nil}, {due.Add(2 * time.Minute), skip, nil}, {due.Add(4 * time.Minute), auto, nil}}, []string{timeout, limitDue}},
		"due since":          {[]step{{limitAt.Add(10 * time.Minute), auto, nil}, {due, skip, nil}, {due.Add(2 * time.Minute), auto, nil}}, []string{beforeReset, limitDue}},
		"another reset time": {[]step{{due, auto, nil}, {due.Add(2 * time.Minute), skip, func(r *stopRig) {
			r.says(limitLine(limitAt, limitResets.Add(time.Minute), "five_hour"))
		}}}, []string{limitDue, timeout}},
		// Neither cause has a reset time, so only the cause tells them apart.
		"another cause": {[]step{{due, auto, func(r *stopRig) { r.says(errCleanReply) }}, {due.Add(2 * time.Minute), skip, func(r *stopRig) {
			r.stop.StopNote.Kind = NoteStanding
		}}}, []string{tooSoon, "stopped-on-purpose/cant-tell/answer-timeout"}},
		"a run past its time": {[]step{{due, auto, nil}, {due.Add(2 * time.Minute), ModeAnswer{Fail: WhyAnswerTimeout}, nil}}, []string{limitDue, timeout}},
	} {
		for _, final := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, final say %v", name, final), func(t *testing.T) {
				want := tc.want
				if !final && name == "another cause" {
					// Without final_say the table's own leave stands and
					// nobody is asked.
					want = []string{tooSoon, "stopped-on-purpose/leave/stopped-on-purpose"}
				}
				r := openRig(t)
				for _, s := range tc.steps {
					r.mode = func(asked bool, _ time.Time) ModeAnswer {
						if asked != final {
							return ModeAnswer{}
						}
						a := s.answer
						a.Configured, a.FinalSay = true, final
						return a
					}
					if s.change != nil {
						s.change(r)
					}
					r.at(s.at)
				}
				r.want(want...)
			})
		}
	}
}

// TestANegativeAttemptCountIsUnreadable keeps a session down when its kept
// state counts fewer than no bring-backs for a cause. The same state with a
// count of zero is read, so it's the count that keeps it down.
func TestANegativeAttemptCountIsUnreadable(t *testing.T) {
	for name, tc := range map[string]struct {
		count int
		want  string
	}{
		"below zero": {-1, "usage-limit/cant-tell/attempts-unreadable"},
		"zero":       {0, beforeReset},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			st := UnstickState{BringBack: &BringBackState{Attempts: map[Cause]int{CauseUsageLimit: tc.count}}}
			if err := WriteUnstickState(r.home, sessA, st); err != nil {
				t.Fatal(err)
			}
			r.at(limitAt.Add(10 * time.Minute))
			r.want(tc.want)
		})
	}
}

// TestANeedAloneIsNoOwedAnswer reads a need the runner states with nothing
// asked. Once the last turn was read as ended it counts as an answer owed;
// while that turn can't be read it doesn't, since the runner states one for a
// session its usage limit stopped too.
func TestANeedAloneIsNoOwedAnswer(t *testing.T) {
	idle := Reading{Class: ClassTurnEndedIdle, WaitingOnPerson: true}
	needs := sources.JobRecord{Ask: sources.AskNone, Block: sources.JobBlockNeeds}
	asked := sources.JobRecord{Ask: sources.AskAsked, Block: sources.JobBlockNeeds}
	for name, tc := range map[string]struct {
		record sources.JobRecord
		turn   sources.TurnEnd
		want   LiveWord
	}{
		"a need, the turn unread":  {needs, sources.TurnEndUnreadable, LiveCantTell},
		"a need, the turn ended":   {needs, sources.TurnEndClean, LiveAsked},
		"a question, turn unread":  {asked, sources.TurnEndUnreadable, LiveAsked},
		"no need, the turn unread": {sources.JobRecord{Ask: sources.AskNone}, sources.TurnEndUnreadable, LiveAsked},
	} {
		if got := liveWord(stopReading{Reading: idle, Record: tc.record, TurnEnd: tc.turn}); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
