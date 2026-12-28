package cli

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests here run the observer's acting function on a session Claude Code
// went on with under a new id, with niwa's own reads of its facts, its
// authority and its prompts' owner. The stub's log says what was run.

// continuedAct is the retask fixture's worker on a permission prompt, dispatched
// in auto mode and continued under retaskResumedSID. Its last turn under
// either id is hours old.
func continuedAct(t *testing.T, mods ...func(*retaskFixture, *retaskSetup)) *retaskFixture {
	t.Helper()
	resumed := resumedRetaskSetup(t)
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		resumed(rf, s)
		permissionPrompt(rf, s)
		withRecordedMode(t, config.DispatchModeAuto)(rf, s)
		for _, mod := range mods {
			mod(rf, s)
		}
	})
	withAuthority(t, rf, authority.Autonomous)
	old := time.Now().Add(-3 * time.Hour)
	rf.writeTranscriptOf(t, resumeTestSessionID, turnAt("first-1", old), callAt("first-2", old, "Bash"))
	rf.writeTranscriptOf(t, retaskResumedSID, turnAt("turn-1", old.Add(time.Hour)), callAt("turn-2", old.Add(time.Hour), "Bash"))
	return rf
}

func (rf *retaskFixture) writeTranscriptOf(t *testing.T, id string, lines ...string) {
	t.Helper()
	writeTestFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), id), strings.Join(lines, "\n")+"\n")
}

// turnAt is a person's turn with uuid id, and callAt an assistant's line whose
// call of tool is open.
func turnAt(id string, at time.Time) string {
	return tLine(map[string]any{"type": "user", "uuid": id, "timestamp": at.UTC().Format(time.RFC3339Nano),
		"origin": map[string]any{"kind": "human"}, "message": map[string]any{"role": "user", "content": "go on"}})
}

func callAt(id string, at time.Time, tool string) string {
	return tLine(map[string]any{"type": "assistant", "uuid": id, "timestamp": at.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"model": guardModel, "stop_reason": "tool_use", "content": []any{
			map[string]any{"type": "tool_use", "id": "toolu_open", "name": tool, "input": map[string]any{}},
		}}})
}

// undated is line without its time.
func undated(line string) string { return strings.Replace(line, `"timestamp"`, `"was"`, 1) }

// runsUnder has Claude Code's job entry name id as the one the session runs
// under.
func (rf *retaskFixture) runsUnder(t *testing.T, id string) {
	t.Helper()
	rf.editJobState(t, func(doc map[string]any) { doc["resumeSessionId"] = id })
}

func promptRequest() observe.UnstickRequest {
	return observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow}
}

const thirdID = "44444444-4444-4444-8444-444444444444"

// TestTheObserverActsOnAContinuedSession stops the session by its short id and
// wakes it under the id it runs under, once, and records the wake there.
func TestTheObserverActsOnAContinuedSession(t *testing.T) {
	rf := continuedAct(t)
	m, before := continuedMarker(rf), time.Now()
	res := observerUnstick(context.Background(), m, rf.standOn(t, m, promptRequest()))
	if res.State != observe.OutcomeDelivered || !res.Sent || !res.Stopped || res.TurnID != "turn-2" {
		t.Fatalf("result = %+v, want delivered after a stop on turn-2", res)
	}
	calls := rf.stubCalls(t)
	if stops, rms, wakes := actionCount(calls); stops != 1 || rms != 0 || wakes != 1 {
		t.Errorf("%d stops, %d removals and %d wakes:\n%s", stops, rms, wakes, claudestub.Quote(calls))
	}
	for _, c := range calls {
		if claudestub.HasPrefix(c, "stop") && !slices.Equal(c, []string{"stop", retaskTestShort}) {
			t.Errorf("stop call %q", c)
		}
	}
	if w := wakeCalls(calls); len(w) != 1 || !slices.Contains(w[0], retaskResumedSID) || slices.Contains(w[0], resumeTestSessionID) {
		t.Errorf("wakes = %q, want one under the running id", w)
	}
	if got := ledgerKinds(t, rf.root, retaskResumedSID); !slices.Equal(got, []string{workspace.LedgerKindObserve}) {
		t.Errorf("ledger under the running id = %q", got)
	}
	if got := ledgerKinds(t, rf.root, resumeTestSessionID); len(got) != 0 {
		t.Errorf("ledger under the recorded id = %q", got)
	}
	if found, ok := observerWakeLedgered(m, before, time.Now()); !found || !ok {
		t.Errorf("ledger read = %v, %v; want the wake found", found, ok)
	}
}

// TestAnActOnAContinuedSessionIsRefusedBeforeTheStop leaves the session as it
// is, with no call to Claude Code that changes anything, when its two ids
// can't be tied any more at any point before the stop, and when what niwa
// recorded under its first id, or a person under either, says to.
func TestAnActOnAContinuedSessionIsRefusedBeforeTheStop(t *testing.T) {
	owned := writePlugin(t, map[string]string{pluginHooksDefault: bunkiStyleHooks})
	recent := func() time.Time { return time.Now().Add(-time.Minute) }
	for name, tc := range map[string]struct {
		mod    func(*retaskFixture, *retaskSetup)
		set    func(*testing.T, *retaskFixture, *observe.UnstickRequest)
		marker func(*observe.Marker)
		want   string
	}{
		"it runs under another id by now": {
			set:  func(t *testing.T, rf *retaskFixture, _ *observe.UnstickRequest) { rf.runsUnder(t, thirdID) },
			want: string(observe.WhyNoAuthority),
		},
		"it runs under another id by now, whatever its authority": {
			set: func(t *testing.T, rf *retaskFixture, _ *observe.UnstickRequest) {
				rf.runsUnder(t, thirdID)
				anyAuthority(t)
			},
			want: observe.OutcomeStateUnknown,
		},
		"two job entries name its running id": {
			set: func(t *testing.T, rf *retaskFixture, _ *observe.UnstickRequest) {
				rf.secondJobEntry(t, func(doc map[string]any) { doc["sessionId"] = thirdID })
				anyAuthority(t)
			},
			want: observe.OutcomeStateUnknown,
		},
		"the marker names the first id alone": {
			set:    func(t *testing.T, _ *retaskFixture, _ *observe.UnstickRequest) { anyAuthority(t) },
			marker: func(m *observe.Marker) { m.SessionID, m.RecordedID = resumeTestSessionID, "" },
			want:   observe.OutcomeStateUnknown,
		},
		"the tie breaks before the lock": {
			set: func(t *testing.T, rf *retaskFixture, _ *observe.UnstickRequest) {
				prev := observeRetaskCore
				t.Cleanup(func() { observeRetaskCore = prev })
				observeRetaskCore = func(ctx context.Context, v workerView, c retaskCaller) (retaskResult, error) {
					rf.runsUnder(t, thirdID)
					return prev(ctx, v, c)
				}
			},
			want: retaskInvalidRecord,
		},
		"the tie breaks under the lock": {
			set: func(t *testing.T, rf *retaskFixture, req *observe.UnstickRequest) {
				req.StillArmed = func() bool { rf.runsUnder(t, thirdID); return true }
			},
			want: observe.OutcomeStateUnknown,
		},
		"interactive in the record": {
			mod:  withRecordedMode(t, config.DispatchModeInteractive),
			want: string(observe.WhyInteractive),
		},
		"held under the first id, on a question": {
			set: func(t *testing.T, rf *retaskFixture, req *observe.UnstickRequest) {
				if _, err := workspace.WriteHold(rf.root, resumeTestSessionID, "needs a decision"); err != nil {
					t.Fatal(err)
				}
				at := time.Now().Add(-2 * time.Hour)
				rf.writeTranscriptOf(t, retaskResumedSID, turnAt("turn-1", at), callAt("turn-2", at, "AskUserQuestion"))
				req.Class = observe.ClassQuestionDialog
			},
			want: observe.OutcomeHeldForPerson,
		},
		"another owner of its prompts in the record": {
			mod: func(_ *retaskFixture, s *retaskSetup) {
				s.Record.Environment = &workspace.LaunchEnvironment{PluginDirs: []string{owned}}
				s.Session.Respawn = append(recordRespawn(s.Record), pluginDirOptions(owned)...)
			},
			want: string(observe.WhyPromptOwned),
		},
		"a person under the first id a minute ago": {
			set: func(t *testing.T, rf *retaskFixture, _ *observe.UnstickRequest) {
				rf.writeTranscriptOf(t, resumeTestSessionID, turnAt("first-1", time.Now().Add(-3*time.Hour)), turnAt("first-2", recent()))
			},
			want: string(observe.WhyPersonActive),
		},
		"a person under the running id a minute ago": {
			set: func(t *testing.T, rf *retaskFixture, _ *observe.UnstickRequest) {
				rf.writeTranscriptOf(t, retaskResumedSID, turnAt("turn-1", recent()), callAt("turn-2", recent(), "Bash"))
			},
			want: string(observe.WhyPersonActive),
		},
	} {
		t.Run(name, func(t *testing.T) {
			var mods []func(*retaskFixture, *retaskSetup)
			if tc.mod != nil {
				mods = append(mods, tc.mod)
			}
			rf := continuedAct(t, mods...)
			m, req := continuedMarker(rf), promptRequest()
			if tc.set != nil {
				tc.set(t, rf, &req)
			}
			if tc.marker != nil {
				tc.marker(&m)
			}
			res := observerUnstick(context.Background(), m, req)
			if res.State != tc.want || res.Stopped || res.Sent {
				t.Errorf("result = %+v, want %s and no stop", res, tc.want)
			}
			calls := rf.stubCalls(t)
			if stops, rms, wakes := actionCount(calls); stops != 0 || rms != 0 || wakes != 0 {
				t.Errorf("%d stops, %d removals and %d wakes:\n%s", stops, rms, wakes, claudestub.Quote(calls))
			}
			for _, id := range []string{resumeTestSessionID, retaskResumedSID} {
				if got := ledgerKinds(t, rf.root, id); len(got) != 0 {
					t.Errorf("ledger under %s = %q", id, got)
				}
			}
		})
	}
}

// anyAuthority has the authority check allow every act, so a test reaches the
// reads after it.
func anyAuthority(t *testing.T) {
	t.Helper()
	prev := observeAuthorityCheck
	observeAuthorityCheck = func(observe.Marker) error { return nil }
	t.Cleanup(func() { observeAuthorityCheck = prev })
}

// TestAContinuedSessionsTieBreaksAfterTheStop sends no wake to an id the
// session left while it was being stopped. The result names the turn the stop
// left it on, so the wake stays owed; once the ids tie again it is sent.
func TestAContinuedSessionsTieBreaksAfterTheStop(t *testing.T) {
	rf := continuedAct(t)
	prev := stopSessionFunc
	t.Cleanup(func() { stopSessionFunc = prev })
	stopSessionFunc = func(ctx context.Context, id string) error {
		err := prev(ctx, id)
		rf.runsUnder(t, thirdID)
		return err
	}
	m := continuedMarker(rf)
	res := observerUnstick(context.Background(), m, rf.standOn(t, m, promptRequest()))
	if res.State != observe.OutcomeStateUnknown || !res.Stopped || res.Sent || res.TurnID != "turn-2" || res.StoppedAt.IsZero() {
		t.Fatalf("result = %+v, want state-unknown after the stop, on turn-2", res)
	}
	if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops != 1 || rms != 0 || wakes != 0 {
		t.Errorf("%d stops, %d removals and %d wakes", stops, rms, wakes)
	}
	if got := ledgerKinds(t, rf.root, retaskResumedSID); len(got) != 0 {
		t.Errorf("ledger = %q", got)
	}

	rf.runsUnder(t, retaskResumedSID)
	finish := promptRequest()
	finish.Finish, finish.StoppedAt, finish.TurnID = true, res.StoppedAt, res.TurnID
	if res := observerUnstick(context.Background(), m, finish); res.State != observe.OutcomeDelivered || res.Stopped {
		t.Fatalf("the owed wake: %+v, want delivered with no stop", res)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
		t.Errorf("%d stops and %d wakes in all, want one of each", stops, wakes)
	}
}

// oneIDAct is continuedAct's worker without a second id, with its marker.
func oneIDAct(t *testing.T) (*retaskFixture, observe.Marker) {
	t.Helper()
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		permissionPrompt(rf, s)
		withRecordedMode(t, config.DispatchModeAuto)(rf, s)
	})
	recordsUnder(t, rf.home)
	withAuthority(t, rf, authority.Autonomous)
	old := time.Now().Add(-3 * time.Hour)
	rf.writeTranscriptOf(t, resumeTestSessionID, turnAt("turn-1", old), callAt("turn-2", old, "Bash"))
	return rf, unstickMarker(rf)
}

// recordsUnder makes home the account's home, where retask looks for Claude
// Code's records whatever CLAUDE_CONFIG_DIR says.
func recordsUnder(t *testing.T, home string) {
	t.Helper()
	prev := removalpass.CallerRecordsHome
	removalpass.CallerRecordsHome = func() string { return home }
	t.Cleanup(func() { removalpass.CallerRecordsHome = prev })
}

// TestAnActNeedsACertainID refuses an act, right before the stop and right
// before the wake, once niwa can't be certain which id the session runs under.
// In the first three cases retask's own lookup fails, and so still answers with
// the one id the marker holds.
func TestAnActNeedsACertainID(t *testing.T) {
	oneID := func(t *testing.T) (*retaskFixture, observe.Marker) { return oneIDAct(t) }
	for name, tc := range map[string]struct {
		act  func(*testing.T) (*retaskFixture, observe.Marker)
		lose func(*testing.T, *retaskFixture)
	}{
		"its job entry can't be read": {oneID, func(t *testing.T, rf *retaskFixture) {
			writeTestFile(t, rf.jobStatePath(), "{not json")
		}},
		"two job entries disagree": {oneID, func(t *testing.T, rf *retaskFixture) {
			rf.runsUnder(t, retaskResumedSID)
			rf.secondJobEntry(t, func(doc map[string]any) { doc["resumeSessionId"] = thirdID })
		}},
		"its entry names an id that doesn't tie": {oneID, func(t *testing.T, rf *retaskFixture) {
			rf.runsUnder(t, retaskResumedSID)
			rf.secondJobEntry(t, func(doc map[string]any) { doc["sessionId"] = thirdID })
		}},
		"only the watcher's folder ties its new id": {func(t *testing.T) (*retaskFixture, observe.Marker) {
			rf := continuedAct(t)
			return rf, continuedMarker(rf)
		}, func(t *testing.T, _ *retaskFixture) { recordsUnder(t, t.TempDir()) }},
	} {
		for when, read := range map[string]int{"before the stop": 1, "before the wake": 2} {
			t.Run(name+", "+when, func(t *testing.T) {
				rf, m := tc.act(t)
				anyAuthority(t)
				req, reads := rf.standOn(t, m, promptRequest()), 0
				req.StillArmed = func() bool {
					if reads++; reads == read {
						tc.lose(t, rf)
					}
					return true
				}
				res := observerUnstick(context.Background(), m, req)
				if res.State != observe.OutcomeStateUnknown || res.Stopped != (read == 2) || res.Sent {
					t.Errorf("result = %+v, want state-unknown", res)
				}
				if reads != read {
					t.Errorf("the hooks ran %d times, want %d", reads, read)
				}
				if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops != read-1 || rms != 0 || wakes != 0 {
					t.Errorf("%d stops, %d removals and %d wakes", stops, rms, wakes)
				}
			})
		}
	}
}

// TestAnActWithClaudesFolderMoved acts on a session with one id on a host whose
// CLAUDE_CONFIG_DIR keeps Claude Code's records out of the account's home, and
// leaves a continued one alone: nothing under that home ties its new id.
func TestAnActWithClaudesFolderMoved(t *testing.T) {
	t.Run("one id", func(t *testing.T) {
		rf, m := oneIDAct(t)
		recordsUnder(t, t.TempDir())
		if res := observerUnstick(context.Background(), m, rf.standOn(t, m, promptRequest())); res.State != observe.OutcomeDelivered || !res.Stopped {
			t.Errorf("result = %+v, want delivered", res)
		}
		if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
			t.Errorf("%d stops and %d wakes, want one of each", stops, wakes)
		}
	})
	t.Run("continued", func(t *testing.T) {
		rf := continuedAct(t)
		recordsUnder(t, t.TempDir())
		anyAuthority(t)
		if res := observerUnstick(context.Background(), continuedMarker(rf), promptRequest()); res.State != observe.OutcomeStateUnknown || res.Stopped {
			t.Errorf("result = %+v, want state-unknown and no stop", res)
		}
		if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 0 {
			t.Errorf("%d stops and %d wakes, want none", stops, wakes)
		}
	})
}

// TestAPersonTypesWhileAContinuedSessionIsStopped sends no wake once a person
// typed under either id between the read before the stop and the wake.
func TestAPersonTypesWhileAContinuedSessionIsStopped(t *testing.T) {
	for name, id := range map[string]string{"the first id": resumeTestSessionID, "the running id": retaskResumedSID} {
		t.Run(name, func(t *testing.T) {
			rf := continuedAct(t)
			prev := stopSessionFunc
			t.Cleanup(func() { stopSessionFunc = prev })
			stopSessionFunc = func(ctx context.Context, short string) error {
				appendFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), id), turnAt("typed", time.Now())+"\n")
				return prev(ctx, short)
			}
			res := observerUnstick(context.Background(), continuedMarker(rf), rf.standOn(t, continuedMarker(rf), promptRequest()))
			if res.State != string(observe.WhyPersonActive) || !res.Stopped || res.Sent {
				t.Fatalf("result = %+v, want person-active after the stop", res)
			}
			if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 0 {
				t.Errorf("%d stops and %d wakes", stops, wakes)
			}
		})
	}
}

// TestAContinuedSessionsOwedWakeGoesByTheRunningTranscript takes the turn a
// stop left from the transcript the session writes now, not the first one.
func TestAContinuedSessionsOwedWakeGoesByTheRunningTranscript(t *testing.T) {
	rf := continuedAct(t, stoppedWorker)
	req := promptRequest()
	req.Finish, req.StoppedAt, req.TurnID = true, time.Now(), "first-2"
	if res := observerUnstick(context.Background(), continuedMarker(rf), req); res.State != string(observe.WhyWakeStale) || res.Sent {
		t.Fatalf("result = %+v, want wake-stale", res)
	}
	if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 0 {
		t.Errorf("%d wakes", wakes)
	}
}

// TestAStopThatMovesAnUndatedEntrysTime stops a session whose last entries
// carry no time, so that niwa goes by when the file was last written, and has
// the stop write to it. The wake is refused as somebody's possible turn and
// can still be sent once that time is 30 minutes back.
func TestAStopThatMovesAnUndatedEntrysTime(t *testing.T) {
	for name, continuedOn := range map[string]bool{"one id": false, "continued": true} {
		t.Run(name, func(t *testing.T) {
			var rf *retaskFixture
			var m observe.Marker
			if continuedOn {
				rf = continuedAct(t)
				m = continuedMarker(rf)
			} else {
				rf = newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
					permissionPrompt(rf, s)
					withRecordedMode(t, config.DispatchModeAuto)(rf, s)
				})
				withAuthority(t, rf, authority.Autonomous)
				m = continuedMarker(rf)
				m.SessionID, m.RecordedID = resumeTestSessionID, ""
			}
			old := time.Now().Add(-3 * time.Hour)
			rf.writeTranscriptOf(t, m.SessionID, turnAt("turn-0", old),
				undated(turnAt("turn-1", old)), undated(callAt("turn-2", old, "Bash")))
			p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), m.SessionID)
			writtenAgo := func(d time.Duration) {
				t.Helper()
				at := time.Now().Add(-d)
				if err := os.Chtimes(p, at, at); err != nil {
					t.Fatal(err)
				}
			}
			writtenAgo(observe.PersonWindow + time.Minute)
			prev := stopSessionFunc
			t.Cleanup(func() { stopSessionFunc = prev })
			stopSessionFunc = func(ctx context.Context, id string) error {
				appendFile(t, p, `{"type":"last-prompt"}`+"\n")
				return prev(ctx, id)
			}

			res := observerUnstick(context.Background(), m, rf.standOn(t, m, promptRequest()))
			if res.State != string(observe.WhyUnattributedActive) || !res.Stopped || res.Sent || res.TurnID != "turn-2" {
				t.Fatalf("result = %+v, want unattributed-active after the stop, on turn-2", res)
			}
			finish := promptRequest()
			finish.Finish, finish.StoppedAt, finish.TurnID = true, res.StoppedAt, res.TurnID
			if res := observerUnstick(context.Background(), m, finish); res.State != string(observe.WhyUnattributedActive) || res.Sent {
				t.Fatalf("right after the stop: %+v, want the same refusal", res)
			}
			writtenAgo(observe.PersonWindow)
			if res := observerUnstick(context.Background(), m, finish); res.State != observe.OutcomeDelivered || !res.Sent || res.Stopped {
				t.Fatalf("30 minutes later: %+v, want delivered", res)
			}
			if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
				t.Errorf("%d stops and %d wakes, want one of each", stops, wakes)
			}
		})
	}
}

// TestAnActOnAContinuedSessionWithALongTranscript stops and wakes a session
// whose transcript under either id is longer than niwa reads, once nobody can
// have typed there for 30 minutes, and leaves it alone before that.
func TestAnActOnAContinuedSessionWithALongTranscript(t *testing.T) {
	for which, id := range map[string]string{"the first": resumeTestSessionID, "the second": retaskResumedSID} {
		for name, tc := range map[string]struct {
			age  time.Duration
			want string
			acts int
		}{
			"two hours old":  {2 * time.Hour, observe.OutcomeDelivered, 1},
			"20 minutes old": {20 * time.Minute, string(observe.WhyActivityUnreadable), 0},
		} {
			t.Run(which+", "+name, func(t *testing.T) {
				rf := continuedAct(t)
				at := time.Now().Add(-tc.age)
				rf.writeTranscriptOf(t, id, fillerAt(int(activity.MaxRead)+1000, at)+callAt("turn-2", at, "Bash"))
				res := observerUnstick(context.Background(), continuedMarker(rf), rf.standOn(t, continuedMarker(rf), promptRequest()))
				if res.State != tc.want || res.Stopped != (tc.acts == 1) || res.Sent != (tc.acts == 1) {
					t.Errorf("result = %+v, want %s", res, tc.want)
				}
				if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops != tc.acts || rms != 0 || wakes != tc.acts {
					t.Errorf("%d stops, %d removals and %d wakes, want %d stops and wakes", stops, rms, wakes, tc.acts)
				}
			})
		}
	}
}
