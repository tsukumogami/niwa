package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const dialogTestNeed = "n-7c1"

// askCall is a pending AskUserQuestion call whose question text is q.
func askCall(id, q string) sources.PendingCall {
	in, _ := json.Marshal(map[string]any{"questions": []any{map[string]any{"question": q, "options": []any{map[string]any{"label": "yes"}}}}})
	return sources.PendingCall{ID: id, Name: "AskUserQuestion", Input: in}
}

// withPendingCalls answers the transcript's pending calls for the test.
func withPendingCalls(t *testing.T, calls []sources.PendingCall, err error) {
	t.Helper()
	saved := readPendingCallsFunc
	t.Cleanup(func() { readPendingCallsFunc = saved })
	readPendingCallsFunc = func(string) ([]sources.PendingCall, error) { return calls, err }
}

// settledNeedAnswer is a wait in effect whose one item is a met need item
// naming needs.
func settledNeedAnswer(needs ...string) wake.Answer {
	return wake.Answer{Kind: wake.InEffect, WaitID: wakeTestWait, Items: []wake.Item{{Kind: "need", Needs: needs, Met: true}}}
}

// dialogTestRun is a wakeRun on an armed host with the switch on, whose
// session stands on one AskUserQuestion tagged with dialogTestNeed, the
// wait's met need item naming it, the needs read configured and no longer
// listing it (settled, as koto drops it), and no PermissionRequest hook.
// Every condition holds, so PreStop lets it through to the stop.
func dialogTestRun(t *testing.T) (*wakeRun, string) {
	t.Helper()
	w, home := wakeTestRun(t)
	w.asks = func(observe.Marker) wake.Answer { return settledNeedAnswer(dialogTestNeed) }
	w.needs = func(observe.Marker) observe.Needs { return observe.Needs{Configured: true, Command: "needs.sh"} }
	w.owner = func(observe.Marker) observe.PromptOwner { return observe.PromptOwnerNone }
	withPendingCalls(t, []sources.PendingCall{askCall("toolu_1", "Which way? "+observe.NeedTag(dialogTestNeed))}, nil)
	withWakeArmed(t, true)
	return w, home
}

func TestWakeClearsASettledNeedsDialog(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		needs observe.Needs
	}{
		{"the needs read no longer lists the settled need", observe.Needs{Configured: true}},
		{"the needs read still lists it blocking", observe.Needs{Configured: true, List: []observe.Need{{Identity: dialogTestNeed, Kind: "ask", Blocking: true, Tag: observe.NeedTag(dialogTestNeed)}}}},
		{"the workspace configures no needs read", observe.Needs{}},
		{"the needs read lists another need non-blocking", observe.Needs{Configured: true, List: []observe.Need{{Identity: "n-other", Blocking: false}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, home := dialogTestRun(t)
			w.needs = func(observe.Marker) observe.Needs { return tc.needs }
			if err := w.preStop(ctx, wakeTestSnapshot(liveWaiting)); err != nil {
				t.Fatalf("preStop = %v, want the session let through to the stop", err)
			}
			if !w.clearing || !reflect.DeepEqual(w.tags, []string{dialogTestNeed}) {
				t.Fatalf("clearing = %v, tags = %q", w.clearing, w.tags)
			}
			assertNoRecord(t, home)
		})
	}
}

// A niwa watch review's dialog is never cleared. Each case is a whole pass
// through the real retaskCore on an armed host with the switch on, over a
// review that stands on a question dialog tagged with the settled need its
// wait names, so everything but being a review would let the clearing go on.
// The review is refused running: nothing is stopped or sent, the dialog still
// stands, the process is the one it was, and its wake record is left as it
// was, absent or held for an earlier reason.
func TestWakeNeverClearsAReviewsDialog(t *testing.T) {
	for _, tc := range []struct {
		name  string
		held  string // the hold an earlier pass recorded, empty for none
		moved bool   // the head is still the new one when the dialog is met
	}{
		{name: "no earlier record"},
		{name: "held head-moved earlier", held: wakeReasonHeadMoved},
		{name: "held head-moved and still moved", held: wakeReasonHeadMoved, moved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withWakeArmed(t, true)
			f := newReviewWakeFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
				s.Session.Process = true
			})
			t.Cleanup(func() { _ = f.stub.SetAlive(watchCharShortID, false, "") })
			f.turnOn(t)
			// A launch record with no plugin directory, so no PermissionRequest
			// hook owns the dialog.
			if err := workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
				DispatchID:   showDispatchA,
				SessionID:    watchCharSessionID,
				Agent:        "claude",
				InstanceName: filepath.Base(f.inst),
			}); err != nil {
				t.Fatal(err)
			}
			doc := strings.Replace(waitsTestDoc(watchCharSessionID), `"kind":"time","at":"2026-12-18T10:05:00Z"`, `"kind":"need","needs":["`+dialogTestNeed+`"]`, 1)
			if !strings.Contains(doc, dialogTestNeed) {
				t.Fatalf("the wait names no need: %s", doc)
			}
			if err := os.WriteFile(filepath.Join(f.root, ".niwa", "answers", "waits.sh"), []byte("#!/bin/sh\ncat >/dev/null\necho '"+doc+"'\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			recordPath, err := wake.RecordPath(f.home, watchCharSessionID)
			if err != nil {
				t.Fatal(err)
			}
			var record []byte
			var logged []string
			if tc.held != "" {
				f.setHead(watchCharHeadSHA)
				f.pass(t)
				f.assertHeld(t, tc.held)
				if record, err = os.ReadFile(recordPath); err != nil {
					t.Fatal(err)
				}
				logged = logEvents(t, f.home)
				if !tc.moved {
					f.setHead(watchCharOldSHA)
				}
			}

			// The review's turn stands on the question.
			call := askCall("toolu_q", "Which way? "+observe.NeedTag(dialogTestNeed))
			transcript := sessionattach.TranscriptPath(f.home, f.inst, watchCharSessionID)
			lines := tUserPrompt(watchContinueStagePrompt) + "\n" + tLine(map[string]any{
				"type": "assistant",
				"message": map[string]any{"model": guardModel, "stop_reason": "tool_use", "content": []any{
					map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": call.Input},
				}},
			}) + "\n"
			writeTestFile(t, transcript, lines)
			if err := f.stub.SetWaitingOn(watchCharShortID, "dialog open"); err != nil {
				t.Fatal(err)
			}
			row := reviewDialogRow(t)
			if row.PID == 0 || row.Status != "waiting" || syscall.Kill(row.PID, 0) != nil {
				t.Fatalf("the review isn't live and waiting before the pass: %+v", row)
			}

			out := f.pass(t)

			if !strings.Contains(out, "not woken for wait "+passWait+": "+wakeReasonRunning) {
				t.Errorf("the pass doesn't say the review was left alone:\n%s", out)
			}
			// Nothing stopped and no turn sent.
			f.assertNothingSent(t)
			// The same process, still alive, its row still waiting.
			if got := reviewDialogRow(t); got != row {
				t.Errorf("the review's row = %+v, want %+v", got, row)
			}
			if err := syscall.Kill(row.PID, 0); err != nil {
				t.Errorf("the review's process %d is gone: %v", row.PID, err)
			}
			// The dialog still open, with nothing added to the conversation.
			calls, err := readPendingCallsFunc(transcript)
			if err != nil || len(calls) != 1 || calls[0].ID != call.ID {
				t.Errorf("pending calls = %+v, %v; want the question still open", calls, err)
			}
			if got, err := os.ReadFile(transcript); err != nil || string(got) != lines {
				t.Errorf("the transcript changed (%v):\n%s", err, got)
			}
			// No hold written, and an earlier one byte for byte as it was.
			got, err := os.ReadFile(recordPath)
			if tc.held == "" && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a wake record was written (%v): %s", err, got)
			}
			if tc.held != "" && !bytes.Equal(got, record) {
				t.Errorf("the earlier record changed (%v):\n before %s\n after  %s", err, record, got)
			}
			if got, want := logEvents(t, f.home), append(logged, "refused:"+wakeReasonRunning); !slices.Equal(got, want) {
				t.Errorf("log = %v, want %v", got, want)
			}
		})
	}
}

// reviewDialogRow is the listing's row for the fixture's review.
func reviewDialogRow(t *testing.T) removalpass.ClaudeSessionRow {
	t.Helper()
	rows, err := removalpass.RealListClaudeSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	row, ok := findSessionRow(rows, watchCharSessionID)
	if !ok {
		t.Fatal("the review isn't listed")
	}
	return row
}

// One waiting session with one settled need is let through to the stop when
// it was dispatched, and refused before its wait is read when it is a review,
// so clearing is never set for one.
func TestWakePreStopRefusesAWaitingReviewFirst(t *testing.T) {
	ctx := context.Background()
	w, _ := dialogTestRun(t)
	if err := w.preStop(ctx, wakeTestSnapshot(liveWaiting)); err != nil || !w.clearing {
		t.Fatalf("a dispatched session: %v, clearing %v; want it let through", err, w.clearing)
	}

	w, home := dialogTestRun(t)
	w.review = &reviewFollowup{}
	w.asks = func(observe.Marker) wake.Answer {
		t.Error("a waiting review's wait was read")
		return settledNeedAnswer(dialogTestNeed)
	}
	w.head = func() headAnswer {
		t.Error("a waiting review's head was read")
		return headAnswer{}
	}
	if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(liveWaiting))); got != wakeReasonRunning {
		t.Errorf("a waiting review is refused %q, want %s", got, wakeReasonRunning)
	}
	if w.clearing || w.tags != nil {
		t.Errorf("a waiting review was let through: clearing %v, tags %q", w.clearing, w.tags)
	}
	if !w.reached {
		t.Error("reached isn't set, which settleReviewRefusal reads")
	}
	assertNoRecord(t, home)
}

// Every live waiting session whose dialog isn't one the wake may clear is
// refused, running or cant-tell, holds nothing, and isn't let through.
func TestWakeLeavesOtherDialogs(t *testing.T) {
	ctx := context.Background()
	bash := sources.PendingCall{ID: "toolu_b", Name: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}
	plan := sources.PendingCall{ID: "toolu_p", Name: "ExitPlanMode", Input: json.RawMessage(`{"plan":"` + observe.NeedTag(dialogTestNeed) + `"}`)}
	for _, tc := range []struct {
		name   string
		mod    func(t *testing.T, w *wakeRun)
		reason string
	}{
		{"a need the needs read lists non-blocking", func(t *testing.T, w *wakeRun) {
			w.needs = func(observe.Marker) observe.Needs {
				return observe.Needs{Configured: true, List: []observe.Need{{Identity: dialogTestNeed, Kind: "ask", Blocking: false, Tag: observe.NeedTag(dialogTestNeed)}}}
			}
		}, wakeReasonRunning},
		{"a needs read that can't be used", func(t *testing.T, w *wakeRun) {
			w.needs = func(observe.Marker) observe.Needs {
				return observe.Needs{Configured: true, Unreadable: true, Detail: "timed out"}
			}
		}, wakeReasonCantTell},
		{"an unsettled need", func(t *testing.T, w *wakeRun) {
			w.asks = func(observe.Marker) wake.Answer {
				return wake.Answer{Kind: wake.InEffect, WaitID: wakeTestWait, Items: []wake.Item{
					{Kind: "need", Needs: []string{dialogTestNeed}}, {Kind: "time", At: "2026-12-18T10:05:00Z", Met: true},
				}}
			}
		}, wakeReasonRunning},
		{"a met need item naming another need", func(t *testing.T, w *wakeRun) {
			w.asks = func(observe.Marker) wake.Answer { return settledNeedAnswer("n-other") }
		}, wakeReasonRunning},
		{"a second dialog asking an unsettled need", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, []sources.PendingCall{askCall("toolu_1", observe.NeedTag(dialogTestNeed)), askCall("toolu_2", observe.NeedTag("n-open"))}, nil)
		}, wakeReasonRunning},
		{"an untagged dialog", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, []sources.PendingCall{askCall("toolu_1", "Which way?")}, nil)
		}, wakeReasonRunning},
		{"a permission prompt", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, []sources.PendingCall{bash}, nil)
		}, wakeReasonRunning},
		{"a tagged dialog beside a permission prompt", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, []sources.PendingCall{askCall("toolu_1", observe.NeedTag(dialogTestNeed)), bash}, nil)
		}, wakeReasonRunning},
		{"ExitPlanMode carrying a tag", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, []sources.PendingCall{plan}, nil)
		}, wakeReasonRunning},
		{"no open call", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, nil, nil)
		}, wakeReasonRunning},
		{"a transcript that can't be read", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, nil, sources.ErrPendingUnknown)
		}, wakeReasonCantTell},
		{"a dialog input that isn't JSON", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, []sources.PendingCall{{ID: "toolu_1", Name: "AskUserQuestion", Input: json.RawMessage(`{`)}}, nil)
		}, wakeReasonCantTell},
		{"a PermissionRequest hook owns the dialogs", func(t *testing.T, w *wakeRun) {
			w.owner = func(observe.Marker) observe.PromptOwner { return observe.PromptOwnerOther }
		}, wakeReasonRunning},
		{"the prompt owner can't be read", func(t *testing.T, w *wakeRun) {
			w.owner = func(observe.Marker) observe.PromptOwner { return observe.PromptOwnerUnreadable }
		}, wakeReasonCantTell},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, home := dialogTestRun(t)
			tc.mod(t, w)
			if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(liveWaiting))); got != tc.reason {
				t.Fatalf("reason = %q, want %q", got, tc.reason)
			}
			if w.clearing {
				t.Error("the session was let through to the stop")
			}
			assertNoRecord(t, home)
		})
	}
}

func TestWakeHoldsAClearableDialog(t *testing.T) {
	ctx := context.Background()
	taskAnswer := func(done bool) wake.Answer {
		a := settledNeedAnswer(dialogTestNeed)
		a.Items = append(a.Items, wake.Item{Kind: "task", Task: "heartbeat", Done: done})
		return a
	}

	t.Run("a task item not done holds own-task, naming the task", func(t *testing.T) {
		w, home := dialogTestRun(t)
		w.asks = func(observe.Marker) wake.Answer { return taskAnswer(false) }
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(liveWaiting))); got != wakeReasonOwnTask {
			t.Fatalf("reason = %q", got)
		}
		rec := readTestRecord(t, home)
		if rec.State != wake.StateHeld || rec.Reason != wakeReasonOwnTask || rec.Task != "heartbeat" || !reflect.DeepEqual(rec.Met, []string{"need"}) {
			t.Fatalf("record = %+v", rec)
		}
		if w.clearing {
			t.Error("the session was let through to the stop")
		}
	})

	t.Run("a task item done doesn't hold", func(t *testing.T) {
		w, _ := dialogTestRun(t)
		w.asks = func(observe.Marker) wake.Answer { return taskAnswer(true) }
		if err := w.preStop(ctx, wakeTestSnapshot(liveWaiting)); err != nil || !w.clearing {
			t.Fatalf("preStop = %v, clearing = %v", err, w.clearing)
		}
	})

	t.Run("a host not armed holds not-armed", func(t *testing.T) {
		w, home := dialogTestRun(t)
		withWakeArmed(t, false)
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(liveWaiting))); got != wakeReasonNotArmed {
			t.Fatalf("reason = %q", got)
		}
		if rec := readTestRecord(t, home); rec.State != wake.StateHeld || rec.Reason != wakeReasonNotArmed || rec.WaitID != wakeTestWait {
			t.Fatalf("record = %+v", rec)
		}
	})

	t.Run("a host not armed with an unclearable dialog holds nothing", func(t *testing.T) {
		w, home := dialogTestRun(t)
		withWakeArmed(t, false)
		withPendingCalls(t, []sources.PendingCall{askCall("toolu_1", "Which way?")}, nil)
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(liveWaiting))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
		assertNoRecord(t, home)
	})

	t.Run("the switch off holds switch-off", func(t *testing.T) {
		w, home := dialogTestRun(t)
		w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, errors.New("off") }
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(liveWaiting))); got != wakeReasonSwitchOff {
			t.Fatalf("reason = %q", got)
		}
		if rec := readTestRecord(t, home); rec.Reason != wakeReasonSwitchOff {
			t.Fatalf("record = %+v", rec)
		}
	})
}

// PreDeliver reads every condition again after the stop, before the claim.
// The stop may have closed the dialog's call: the needs PreStop found are
// checked again.
func TestWakeClearingReReadsBeforeTheClaim(t *testing.T) {
	ctx := context.Background()
	stopped := wakeTestSnapshot(stoppedWithEntry)
	for _, tc := range []struct {
		name   string
		mod    func(t *testing.T, w *wakeRun)
		reason string // empty for a claim
	}{
		{"the call closed by the stop claims", func(t *testing.T, w *wakeRun) { withPendingCalls(t, nil, nil) }, ""},
		{"the call still open claims", func(t *testing.T, w *wakeRun) {}, ""},
		{"the host disarmed holds not-armed", func(t *testing.T, w *wakeRun) { withWakeArmed(t, false) }, wakeReasonNotArmed},
		{"the need no longer met is refused", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, nil, nil)
			w.asks = func(observe.Marker) wake.Answer { return settledNeedAnswer("n-other") }
		}, wakeReasonRunning},
		{"a hook now owning the dialogs is refused", func(t *testing.T, w *wakeRun) {
			w.owner = func(observe.Marker) observe.PromptOwner { return observe.PromptOwnerOther }
		}, wakeReasonRunning},
		{"a new task item not done holds own-task", func(t *testing.T, w *wakeRun) {
			w.asks = func(observe.Marker) wake.Answer {
				a := settledNeedAnswer(dialogTestNeed)
				a.Items = append(a.Items, wake.Item{Kind: "task", Task: "build"})
				return a
			}
		}, wakeReasonOwnTask},
		{"a new open call asking an unsettled need is refused", func(t *testing.T, w *wakeRun) {
			withPendingCalls(t, []sources.PendingCall{askCall("toolu_9", observe.NeedTag("n-open"))}, nil)
		}, wakeReasonRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, home := dialogTestRun(t)
			if err := w.preStop(ctx, wakeTestSnapshot(liveWaiting)); err != nil || !w.clearing {
				t.Fatalf("preStop = %v, clearing = %v", err, w.clearing)
			}
			tc.mod(t, w)
			err := w.preDeliver(ctx, stopped)
			if tc.reason == "" {
				if err != nil || !w.claimed {
					t.Fatalf("preDeliver = %v, claimed = %v; want a claim", err, w.claimed)
				}
				if rec := readTestRecord(t, home); rec.State != wake.StateClaimed {
					t.Fatalf("record = %+v, want claimed", rec)
				}
				return
			}
			if got := hookReason(t, err); got != tc.reason {
				t.Fatalf("reason = %q, want %q", got, tc.reason)
			}
			if w.claimed {
				t.Error("the wait was claimed")
			}
		})
	}
}

func TestWakeDialogReleaseLines(t *testing.T) {
	home := t.TempDir()
	if got := wakeReleaseText(home, wakeTestSession, wakeReasonNotArmed); got != "; the need its question dialog asks is settled, and the dialog can be answered or dismissed by hand; niwa observe arm lets the pass clear it" {
		t.Errorf("not-armed line = %q", got)
	}
	rec := wake.Record{SessionID: wakeTestSession, WaitID: wakeTestWait, Instance: wakeTestInstance, State: wake.StateHeld, Reason: wakeReasonOwnTask, Task: "heartbeat"}
	if err := wake.WriteRecord(home, wake.HeldInstanceLock(wakeTestInstance), rec); err != nil {
		t.Fatal(err)
	}
	if got := wakeReleaseText(home, wakeTestSession, wakeReasonOwnTask); got != "; its wait holds task heartbeat that hasn't ended, which a stop would end; the hold is released when that task ends" {
		t.Errorf("own-task line = %q", got)
	}
	if got := wakeReleaseText(t.TempDir(), wakeTestSession, wakeReasonOwnTask); !strings.Contains(got, "holds a task that hasn't ended") {
		t.Errorf("own-task line with no record = %q", got)
	}
}

func TestNeedTags(t *testing.T) {
	var v any
	if err := json.Unmarshal([]byte(`{"questions":[{"question":"a [need n-1] b [need n-2]","header":"[need n-1]"}],"x":["[need]","[need n 3]"]}`), &v); err != nil {
		t.Fatal(err)
	}
	if got := needTags(v); !reflect.DeepEqual(got, []string{"n-1", "n-2"}) {
		t.Errorf("needTags = %q", got)
	}
}
