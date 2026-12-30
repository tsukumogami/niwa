package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// An owed wake isn't sent while niwa can't tell whether a person was there. The
// sessions here are those of the interruption tests: a turn in doubt, a person
// active again later, and a turn the watcher stopped.

// lines counts the record's decision lines by reason.
func (c *cutSession) lines(t *testing.T) map[observe.DecisionReason]int {
	t.Helper()
	entries, err := observe.ReadLog(c.rf.home, observe.LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	n := map[observe.DecisionReason]int{}
	for _, e := range entries {
		for _, d := range e.Decisions {
			n[d.Reason]++
		}
	}
	return n
}

// wakes is how often the stub was asked to wake the session.
func (c *cutSession) wakes(t *testing.T) int {
	t.Helper()
	_, _, wakes := actionCount(c.rf.stubCalls(t))
	return wakes
}

func TestAnOwedWakeWaitsOnATurnInDoubt(t *testing.T) {
	t.Run("in doubt", func(t *testing.T) {
		c := newCutSession(t, false)
		c.write(t, resumeTestSessionID, c.before())
		c.leftStanding(t, c.watch(t, c.owes()), owedWords(false)...)
		if c.kept(t).PendingWake == nil {
			t.Error("the wake isn't owed any more")
		}
	})
	t.Run("without the turn in doubt", func(t *testing.T) {
		c := newCutSession(t, false)
		c.sure = true
		c.write(t, resumeTestSessionID, c.before())
		c.watch(t, c.owes())
		if stops, _, wakes := actionCount(c.rf.stubCalls(t)); stops != 0 || wakes != 1 {
			t.Errorf("%d stops and %d wakes, want the owed wake alone", stops, wakes)
		}
	})
}

// The act reads the facts again right before the wake, by the same rule and with
// the same word as the pass.
func TestTheActGivesThePassesWordForATurnInDoubt(t *testing.T) {
	c := newCutSession(t, false)
	c.write(t, resumeTestSessionID, c.before())
	if err := hostdir.EnsureObserverTree(c.rf.home); err != nil {
		t.Fatal(err)
	}
	if err := observe.WriteUnstickState(c.rf.home, resumeTestSessionID, c.owes()); err != nil {
		t.Fatal(err)
	}
	facts := observerConfig(c.rf.home, "", os.Stderr).Facts(c.marker, c.now)
	decision, reason := decideDialog(facts, c.now)
	if decision != observe.DecisionCantTell || reason != observe.WhyTurnInDoubt {
		t.Errorf("the pass says %s, %s; want cant-tell, %s", decision, reason, observe.WhyTurnInDoubt)
	}
	res := observerUnstick(context.Background(), c.marker, finishingRequest(stoppedTurn))
	if res.Reason != string(reason) || res.State != string(reason) || res.Sent || res.Stopped {
		t.Errorf("the act says %+v, want a refusal with %s", res, reason)
	}
	c.rf.assertNoAction(t)
}

// Whether a wake is owed can't be told from a state file that can't be read, so
// a turn in doubt counts as if one were, in the pass and right before an act.
func TestATurnInDoubtWithAnUnreadableWatcherState(t *testing.T) {
	c := newCutSession(t, false)
	c.write(t, resumeTestSessionID, c.before())
	path := filepath.Join(observe.UnstickDir(c.rf.home), resumeTestSessionID+".json")
	writeTestFile(t, path, "{not json")
	reads := presenceReads(c.marker, c.now)
	for _, place := range []string{"a dialog in the pass", "the read before an act"} {
		if d, why := decideDialog(reads[place], c.now); d != observe.DecisionCantTell || why != observe.WhyTurnInDoubt {
			t.Errorf("%s: %s, %s; want cant-tell, %s", place, d, why, observe.WhyTurnInDoubt)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "{not json" {
		t.Errorf("the state file is %q, %v; want it left as it was", got, err)
	}
}

// The watcher ended during an act that had stopped the session, before it saved
// that a wake is owed. The first pass after finds that out and starts the wake,
// whose own check refuses it. No try counts as an attempt.
func TestALostActAfterATurnInDoubt(t *testing.T) {
	c := newCutSession(t, false)
	c.write(t, resumeTestSessionID, c.before())
	began := c.at(cutStopAgo - time.Minute)
	c.rf.writeStopNote(t, workspace.StopNote{SessionID: resumeTestSessionID, PriorClass: "awaiting-input",
		WrittenAt: began.Add(2 * time.Second), By: workspace.LedgerKindObserve})
	const passes = 5
	c.start(t, observe.UnstickState{Updated: began, InFlight: began})
	c.passes(t, 1)
	first := c.lines(t)[observe.WhyTurnInDoubt]
	c.passes(t, passes)
	c.leftStanding(t, c.words(t), owedWords(false)...)
	st := c.kept(t)
	if st.PendingWake == nil || st.Attempts != 0 || len(st.Wakes) != 0 {
		t.Errorf("state = %+v, want the wake owed and no attempt counted", st)
	}
	host, err := observe.ReadUnstickHost(c.rf.home)
	if err != nil || len(host.Acts) != 0 {
		t.Errorf("the host's history holds %v (%v), want no act counted", host.Acts, err)
	}
	// The act's refusal writes the first line, and each later pass its own.
	if got := c.lines(t)[observe.WhyTurnInDoubt] - first; first == 0 || got != passes {
		t.Errorf("%d lines say the turn is in doubt after the act and %d more after %d passes, want one for each pass", first, got, passes)
	}
}

// One act stops a session on its dialog and can't wake it, here because the
// authority check gives no answer after the stop. From then on the wake is owed,
// and it isn't sent while the turn is in doubt.
func TestAFailedWakeAfterATurnInDoubtStaysOwed(t *testing.T) {
	for _, sure := range []bool{false, true} {
		t.Run(map[bool]string{false: "in doubt", true: "without the turn in doubt"}[sure], func(t *testing.T) {
			c := newCutSession(t, true, permissionPrompt)
			c.sure = sure
			c.write(t, resumeTestSessionID, c.before())
			c.rf.standOn(t, c.marker, observe.UnstickRequest{Class: observe.ClassPermissionPrompt})
			check := observeAuthorityCheck
			var answers atomic.Bool
			observeAuthorityCheck = func(m observe.Marker) error {
				if stops, _, _ := actionCount(c.rf.stubCalls(t)); stops > 0 && !answers.Load() {
					return &retaskHookRefusal{Reason: string(observe.WhyAuthorityUnreadable), Detail: "a test's refusal"}
				}
				return check(m)
			}
			t.Cleanup(func() { observeAuthorityCheck = check })
			// The listing shows the stop as soon as the act is over.
			prev := observeRetaskCore
			observeRetaskCore = func(ctx context.Context, v workerView, rc retaskCaller) (retaskResult, error) {
				res, err := prev(ctx, v, rc)
				c.list(false)
				return res, err
			}
			t.Cleanup(func() { observeRetaskCore = prev })
			c.start(t, observe.UnstickState{})
			c.show(runner.Row{ID: retaskTestShort, SessionID: resumeTestSessionID, PID: stubPID, Status: "waiting", State: "working", WaitingFor: "permission prompt"})
			c.passes(t, 15)
			if stops, _, wakes := actionCount(c.rf.stubCalls(t)); stops != 1 || wakes != 0 {
				t.Fatalf("%d stops and %d wakes, want one act that stopped it and didn't wake it; the record: %v", stops, wakes, c.words(t))
			}
			if c.kept(t).PendingWake == nil {
				t.Fatal("no wake is owed after the one that wasn't sent")
			}
			answers.Store(true)
			c.clock.Add(int64(time.Hour))
			c.passes(t, 6)
			want := 1
			if !sure {
				want = 0
				if !slices.Contains(c.words(t), inDoubt) {
					t.Errorf("the record says %v, want %s among it", c.words(t), inDoubt)
				}
			}
			if got := c.wakes(t); got != want {
				t.Errorf("%d wakes in all, want %d", got, want)
			}
		})
	}
}

// keptFor is why a removal keeps the session's instance for a wake, "" when it
// doesn't.
func (c *cutSession) keptFor() string {
	items := removalpass.OwedWakeItems(c.rf.root, c.rf.instancePath())
	if len(items) == 0 {
		return ""
	}
	return items[0].Reason
}

// doubtPlaces are the two transcripts a turn in doubt can be in. Each writes the
// session's transcripts, with what a person did later when later is true, and
// returns the lines of the one the session goes on in.
var doubtPlaces = map[string]func(t *testing.T, c *cutSession, later bool) (id, lines string){
	"same id": func(t *testing.T, c *cutSession, later bool) (string, string) {
		return resumeTestSessionID, c.upToTheDoubt(later) + c.stoppedCall()
	},
	"old transcript": func(t *testing.T, c *cutSession, later bool) (string, string) {
		c.write(t, resumeTestSessionID, c.upToTheDoubt(later))
		return retaskResumedSID, userLine(c.at(cutStopAgo+2*time.Minute), `"<command-name>/clear</command-name>\n<command-message>clear</command-message>"`) + c.stoppedCall()
	},
	"new transcript": func(t *testing.T, c *cutSession, later bool) (string, string) {
		c.write(t, resumeTestSessionID, labelledTurn(c.at(cutDoubtAgo+time.Hour), "human"))
		doubtfulLedger(t, c.rf.root, retaskResumedSID, c.at(cutDoubtAgo))
		lines := c.newOpening() + doubtfulTurns(c.at(cutDoubtAgo))
		if later {
			lines += labelledTurn(c.at(cutLaterAgo), "human")
		}
		return retaskResumedSID, lines + c.stoppedCall()
	},
}

// newOpening is how the transcript under a new id begins after a /clear.
func (c *cutSession) newOpening() string {
	return userLine(c.at(cutDoubtAgo+30*time.Minute), `"<command-name>/clear</command-name>\n<command-message>clear</command-message>"`)
}

func (c *cutSession) upToTheDoubt(later bool) string {
	if later {
		return c.doubt() + labelledTurn(c.at(cutLaterAgo), "human")
	}
	return c.doubt()
}

func (c *cutSession) stoppedCall() string {
	return callAt(stoppedTurn, c.at(cutStopAgo+time.Minute), "Bash") + "\n"
}

// newDoubtAt is a stopped session with its turn in doubt at place.
func newDoubtAt(t *testing.T, place string, later bool) (c *cutSession, id, lines string) {
	t.Helper()
	if place == "same id" {
		c = newCutSession(t, false)
	} else {
		c = newContinued(t, false)
	}
	id, lines = doubtPlaces[place](t, c, later)
	c.write(t, id, lines)
	return c, id, lines
}

// retasked runs niwa retask on the session and writes what Claude Code and
// niwa's hook write after it: niwa's prompt, the turn it starts and the resume.
// It returns the transcript's new lines and when the prompt was.
func (c *cutSession) retasked(t *testing.T, id, lines string) (string, time.Time) {
	t.Helper()
	before := c.wakes(t)
	stdout, stderr, err := c.rf.run(t, retaskTestShort, retaskTestPrompt)
	if err != nil {
		t.Fatalf("niwa retask: %v\n%s%s", err, stdout, stderr)
	}
	if got := c.wakes(t) - before; got != 1 {
		t.Fatalf("niwa retask made %d wakes, want one", got)
	}
	at := time.Now().UTC()
	if err := workspace.AppendOutsideResume(t.Context(), c.rf.root, id, "test", at.Add(time.Second), nil); err != nil {
		t.Fatal(err)
	}
	lines += labelledTurn(at.Add(2*time.Second), "human") + turnEnded("retask-answer", at.Add(time.Minute))
	c.write(t, id, lines)
	return lines, at
}

// turnEnded is an answer that ended its turn by itself.
func turnEnded(id string, at time.Time) string {
	return tLine(map[string]any{"type": "assistant", "uuid": id, "timestamp": at.Format(time.RFC3339Nano),
		"message": map[string]any{"model": guardModel, "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "done"}}}}) + "\n"
}

// dialogReason is the table's word for a dialog on the session at now.
func (c *cutSession) dialogReason(now time.Time) observe.DecisionReason {
	_, why := decideDialog(observerFacts(c.marker, now), now)
	return why
}

// What gets a session going again whose owed wake waits on a turn in doubt: niwa
// retask. Its prompt is a turn niwa knows as its own, so the wake is no longer
// owed and nothing in doubt is left among the unattributed turns, unless the
// doubt is in the old transcript of a session with a changed id. When a person
// was last there is known once they have typed outside such a window, before the
// retask or after it.
func TestRetaskAfterATurnInDoubt(t *testing.T) {
	for place := range doubtPlaces {
		for _, dropped := range []bool{false, true} {
			for _, before := range []bool{false, true} {
				for _, after := range []bool{false, true} {
					name := place
					if dropped {
						name += ", after 24 hours"
					}
					if before {
						name += ", active before"
					}
					if after {
						name += ", active after"
					}
					t.Run(name, func(t *testing.T) {
						c, id, lines := newDoubtAt(t, place, before)
						st := c.owes()
						if dropped {
							st.PendingWake.StoppedAt = c.now.Add(-observe.PendingWakeMaxAge)
						}
						c.start(t, st)
						c.passes(t, 2)
						c.rf.assertNoAction(t)
						st = c.kept(t)
						if dropped != (st.PendingWake == nil) || dropped != (st.DroppedWake != nil && st.DroppedWake.Why == observe.DropTooOld) {
							t.Fatalf("state = %+v, want the wake dropped: %v", st, dropped)
						}
						if c.keptFor() == "" {
							t.Error("a removal doesn't keep the instance before the retask")
						}

						lines, at := c.retasked(t, id, lines)
						c.list(true)
						c.setClock(at.Add(2 * time.Minute))
						c.passes(t, 2)
						if st := c.kept(t); st.PendingWake != nil || st.DroppedWake != nil {
							t.Errorf("after the retask the state is %+v, want no wake owed and no mark", st)
						}
						if why := c.keptFor(); why != "" {
							t.Errorf("after the retask a removal keeps the instance: %s", why)
						}

						last := at
						if after {
							last = at.Add(10 * time.Minute)
							c.write(t, id, lines+labelledTurn(last, "human"))
						}
						soon, late := c.dialogReason(last.Add(20*time.Minute)), c.dialogReason(last.Add(31*time.Minute))
						switch {
						case place == "old transcript":
							// Nothing written under the new id ends a doubt
							// in the old transcript.
							want := observe.WhyActivityUnreadable
							if before {
								want = observe.WhyUnattributedUnreadable
							}
							if soon != want || late != want {
								t.Errorf("after the retask: %s, then %s; want %s both times", soon, late, want)
							}
						case after:
							if soon != observe.WhyPersonActive || late != observe.WhyNobodyThere {
								t.Errorf("after the person's turn: %s, then %s; want person-active, then nobody-there", soon, late)
							}
						case before:
							if soon != observe.WhyUnattributedActive || late != observe.WhyNobodyThere {
								t.Errorf("after the retask: %s, then %s; want unattributed-active, then nobody-there", soon, late)
							}
						default:
							if soon != observe.WhyActivityUnreadable || late != observe.WhyActivityUnreadable {
								t.Errorf("after the retask: %s, then %s; want activity-unreadable both times", soon, late)
							}
						}
					})
				}
			}
		}
	}
}
