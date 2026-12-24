package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The observer caller's tests: retask's core run with caller kind observe,
// the way the session observer gets a session standing on a dialog moving.
// The view is built without cobra, through resolveRetaskTarget, as the
// observer builds it.

// observeView resolves the fixture's worker as the observer does.
func observeView(t *testing.T, rf *retaskFixture) workerView {
	t.Helper()
	v, err := resolveRetaskTarget(rf.root, resumeTestInstance)
	if err != nil {
		t.Fatalf("resolveRetaskTarget: %v", err)
	}
	return v
}

// observeCaller is the observer's caller with the fixed message.
func observeCaller() retaskCaller {
	return retaskCaller{Kind: retaskCallerObserve, Prompt: observeUnstickPrompt}
}

// permissionPrompt is the setup of a live worker standing on a permission
// prompt: its row reads waiting and its transcript ends on an open Bash call.
func permissionPrompt(rf *retaskFixture, s *retaskSetup) {
	s.Session.Status, s.Session.State, s.Session.Tempo = "waiting", "working", "blocked"
}

// promptLines is a transcript whose last turn holds an open Bash call, each
// line carrying a uuid.
func promptLines() []string {
	return []string{
		tLine(map[string]any{"type": "user", "uuid": "turn-1", "message": map[string]any{"role": "user", "content": "first task"}}),
		tLine(map[string]any{"type": "assistant", "uuid": "turn-2", "message": map[string]any{"model": guardModel, "stop_reason": "tool_use", "content": []any{
			map[string]any{"type": "tool_use", "id": "toolu_perm", "name": "Bash", "input": map[string]any{}},
		}}}),
	}
}

// questionLines is a transcript whose last turn holds an open question.
func questionLines() []string {
	return []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_q", "AskUserQuestion")}
}

func TestRetaskObserveAccepts(t *testing.T) {
	d := resumeWakeDeliverer{}
	for _, tc := range []struct {
		state workerState
		kind  string
		want  bool
	}{
		{liveIdle, retaskCallerObserve, true},
		{liveWaiting, retaskCallerObserve, true},
		{stoppedWithEntry, retaskCallerObserve, true},
		{liveBusy, retaskCallerObserve, false},
		{liveBusy, retaskCallerCLI, true},
		{liveBusy, retaskCallerWatch, false},
		{liveIdle, "other", false},
	} {
		if got := d.Accepts(tc.state, tc.kind); got != tc.want {
			t.Errorf("Accepts(%s, %s) = %v, want %v", tc.state, tc.kind, got, tc.want)
		}
	}
}

func TestRetaskObserveDelivers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mod       func(*retaskFixture, *retaskSetup)
		lines     []string
		wantStops int
	}{
		{name: "live idle", wantStops: 1},
		{name: "live waiting on a permission prompt", mod: permissionPrompt, lines: promptLines(), wantStops: 1},
		{name: "stopped with its entry, woken without a stop", mod: stoppedWorker, wantStops: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, tc.mod)
			if tc.lines != nil {
				rf.writeTranscriptLines(t, tc.lines...)
			}
			before := time.Now()
			res, err := retaskCore(context.Background(), observeView(t, rf), observeCaller())
			if err != nil || res.Outcome != retaskDelivered {
				t.Fatalf("core = %+v, %v; want delivered", res, err)
			}
			stops, rms, wakes := actionCount(rf.stubCalls(t))
			if stops != tc.wantStops || rms != 0 || wakes != 1 {
				t.Errorf("stub log holds %d stop, %d rm and %d wake calls, want %d, 0 and 1", stops, rms, wakes, tc.wantStops)
			}
			if task := wakeTask(t, rf); !strings.HasSuffix(task, observeUnstickPrompt) {
				t.Errorf("the wake's task doesn't end on the fixed message:\n%s", task)
			}
			if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 1 || got[0].Kind != workspace.LedgerKindObserve {
				t.Errorf("ledger = %+v, want one entry of kind observe", got)
			}
			if tc.wantStops == 0 {
				if !res.StoppedAt.IsZero() || res.TurnID != "" {
					t.Errorf("a wake without a stop carries stop time %v and turn id %q", res.StoppedAt, res.TurnID)
				}
				return
			}
			if res.StoppedAt.Before(before) || res.StoppedAt.After(time.Now()) {
				t.Errorf("stop time %v isn't within the run", res.StoppedAt)
			}
			if tc.lines != nil && res.TurnID != "turn-2" {
				t.Errorf("turn id = %q, want the transcript's last turn turn-2", res.TurnID)
			}
		})
	}
}

func TestRetaskObserveRefusesALiveBusyWorker(t *testing.T) {
	rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
		s.Session.Status, s.Session.State, s.Session.Tempo = "busy", "working", "active"
	})
	// The observer never sets Interrupt; with it set the worker is classified
	// live busy, which the deliverer refuses for the observer.
	c := observeCaller()
	c.Interrupt = true
	res, err := retaskCore(context.Background(), observeView(t, rf), c)
	assertRefusal(t, err, resumeTestSessionID, retaskAgentUnsupported)
	if res.State != retaskAgentUnsupported {
		t.Errorf("state = %q, want %q", res.State, retaskAgentUnsupported)
	}
	rf.assertNoAction(t)
}

func TestRetaskObserveChecksOptionsThenPreStop(t *testing.T) {
	t.Run("options drift refuses before PreStop", func(t *testing.T) {
		rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
			s.Session.Respawn = recordRespawn(s.Record)
			s.Session.Respawn[1] = "plan"
		})
		ran := false
		c := observeCaller()
		c.PreStop = func(context.Context, workerSnapshot) error { ran = true; return nil }
		_, err := retaskCore(context.Background(), observeView(t, rf), c)
		assertRefusal(t, err, resumeTestSessionID, retaskOptionsDrift)
		if ran {
			t.Error("PreStop ran after the options check refused")
		}
		rf.assertNoAction(t)
	})

	t.Run("a tightened host policy refuses before PreStop", func(t *testing.T) {
		rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
			s.Record.PermissionMode = "bypassPermissions"
			rf.setHostMode(t, "plan")
		})
		v := observeView(t, rf)
		if v.HostMode != "plan" {
			t.Fatalf("the view resolved without cobra has host mode %q, want plan", v.HostMode)
		}
		ran := false
		c := observeCaller()
		c.PreStop = func(context.Context, workerSnapshot) error { ran = true; return nil }
		_, err := retaskCore(context.Background(), v, c)
		assertRefusal(t, err, resumeTestSessionID, retaskPolicyTightened)
		if ran {
			t.Error("PreStop ran after the policy check refused")
		}
		rf.assertNoAction(t)
	})

	t.Run("PreStop runs once the checks pass, before the stop", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		stopsAtPreStop := -1
		c := observeCaller()
		c.PreStop = func(context.Context, workerSnapshot) error {
			stopsAtPreStop, _, _ = actionCount(rf.stubCalls(t))
			return nil
		}
		if _, err := retaskCore(context.Background(), observeView(t, rf), c); err != nil {
			t.Fatalf("core: %v", err)
		}
		if stopsAtPreStop != 0 {
			t.Errorf("PreStop saw %d stops, want it to run before the stop", stopsAtPreStop)
		}
	})

	t.Run("watch still runs PreStop alone", func(t *testing.T) {
		rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
			s.Session.Respawn = recordRespawn(s.Record)
			s.Session.Respawn[1] = "plan"
		})
		ran := false
		_, err := retaskCore(context.Background(), ledgerWatchView(rf), retaskCaller{
			Kind: retaskCallerWatch, Prompt: retaskTestPrompt,
			PreStop: func(context.Context, workerSnapshot) error { ran = true; return nil },
		})
		if err != nil || !ran {
			t.Errorf("watch core = %v with PreStop ran %v; want delivered after PreStop, with no options check", err, ran)
		}
	})
}

func TestRetaskObserveHookRefusals(t *testing.T) {
	t.Run("a PreStop refusal returns its word and stops nothing", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		c := observeCaller()
		c.PreStop = func(context.Context, workerSnapshot) error {
			return &retaskHookRefusal{Reason: "interactive", Detail: "the session is in interactive mode now"}
		}
		res, err := retaskCore(context.Background(), observeView(t, rf), c)
		var hr *retaskHookRefusal
		if !errors.As(err, &hr) || hr.Reason != "interactive" {
			t.Fatalf("core = %v, want the hook's interactive refusal", err)
		}
		if res.State != "interactive" || res.Outcome != retaskRefused || res.Stopped {
			t.Errorf("result = %+v, want refused with state interactive and no stop", res)
		}
		rf.assertNoAction(t)
		if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 0 {
			t.Errorf("ledger = %+v after a PreStop refusal, want none", got)
		}
	})

	t.Run("PreDeliver runs after the final re-read and before the ledger entry", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		calls, seen := installLedgerDeliverer(t, rf, nil)
		var order []string
		ledgerAtPreDeliver := -1
		c := observeCaller()
		c.PreWake = func(context.Context, workerSnapshot) error { order = append(order, "PreWake"); return nil }
		c.PreDeliver = func(context.Context, workerSnapshot) error {
			order = append(order, "PreDeliver")
			ledgerAtPreDeliver = len(ledgerOf(t, rf.root, resumeTestSessionID))
			return nil
		}
		c.PostCommit = func(context.Context, workerSnapshot, retaskResult) error {
			order = append(order, "PostCommit")
			return nil
		}
		if _, err := retaskCore(context.Background(), observeView(t, rf), c); err != nil {
			t.Fatalf("core: %v", err)
		}
		if strings.Join(order, ",") != "PreWake,PreDeliver,PostCommit" {
			t.Errorf("hooks ran %q, want PreWake, PreDeliver, PostCommit", order)
		}
		if ledgerAtPreDeliver != 0 {
			t.Errorf("PreDeliver saw %d ledger entries, want it before the append", ledgerAtPreDeliver)
		}
		if *calls != 1 || len(*seen) != 1 || (*seen)[0].Kind != workspace.LedgerKindObserve {
			t.Errorf("delivery ran %d times with ledger %+v, want once after one observe entry", *calls, *seen)
		}
	})

	t.Run("a PreDeliver refusal returns its word and leaves no ledger entry", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		posts := 0
		var got retaskResult
		c := observeCaller()
		c.PreDeliver = func(context.Context, workerSnapshot) error {
			return &retaskHookRefusal{Reason: "person-active"}
		}
		c.PostCommit = func(_ context.Context, _ workerSnapshot, r retaskResult) error { posts++; got = r; return nil }
		res, err := retaskCore(context.Background(), observeView(t, rf), c)
		var hr *retaskHookRefusal
		if !errors.As(err, &hr) || hr.Reason != "person-active" {
			t.Fatalf("core = %v, want the hook's person-active refusal", err)
		}
		if res.State != "person-active" || res.Outcome != retaskRefused || !res.Stopped {
			t.Errorf("result = %+v, want refused with state person-active after the stop", res)
		}
		if posts != 1 || got.State != "person-active" {
			t.Errorf("PostCommit ran %d times with %+v, want once with the refusal", posts, got)
		}
		if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 0 {
			t.Errorf("stub log holds %d stop and %d wake calls, want one stop and no wake", stops, wakes)
		}
		if l := ledgerOf(t, rf.root, resumeTestSessionID); len(l) != 0 {
			t.Errorf("ledger = %+v after a PreDeliver refusal, want none", l)
		}
	})
}

func TestRetaskObserveLockHolder(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	var holders []string
	prev := instancelock.TryFunc
	instancelock.TryFunc = func(inst, holder string) (func(), error) {
		holders = append(holders, holder)
		return prev(inst, holder)
	}
	t.Cleanup(func() { instancelock.TryFunc = prev })
	if _, err := retaskCore(context.Background(), observeView(t, rf), observeCaller()); err != nil {
		t.Fatalf("core: %v", err)
	}
	if want := instancelock.Holder("observe"); len(holders) != 1 || holders[0] != want {
		t.Errorf("lock holders = %q, want only %q", holders, want)
	}
	if retaskLockCommand(retaskCallerObserve) != "observe" || retaskLedgerKind(retaskCallerObserve) != workspace.LedgerKindObserve {
		t.Errorf("observe maps to lock command %q and ledger kind %q", retaskLockCommand(retaskCallerObserve), retaskLedgerKind(retaskCallerObserve))
	}
}

func TestRetaskObserveAdmitHeldPrompt(t *testing.T) {
	held := func(rf *retaskFixture, s *retaskSetup) {
		permissionPrompt(rf, s)
		writeHoldRecord(t, rf.root, resumeTestSessionID, "waiting on the owner's answer", holdTestSetAt)
	}
	admit := func() retaskCaller { c := observeCaller(); c.AdmitHeld = admitNoQuestion; return c }

	t.Run("a held session on a permission prompt is retasked", func(t *testing.T) {
		rf := newRetaskFixture(t, held)
		rf.writeTranscriptLines(t, promptLines()...)
		res, err := retaskCore(context.Background(), observeView(t, rf), admit())
		if err != nil || res.Outcome != retaskDelivered {
			t.Fatalf("core = %+v, %v; want delivered", res, err)
		}
		if _, err := workspace.ReadHold(rf.root, resumeTestSessionID); err != nil {
			t.Errorf("the hold is gone after the retask: %v", err)
		}
	})

	t.Run("without the field a hold refuses as before", func(t *testing.T) {
		rf := newRetaskFixture(t, held)
		rf.writeTranscriptLines(t, promptLines()...)
		_, err := retaskCore(context.Background(), observeView(t, rf), observeCaller())
		assertRefusal(t, err, resumeTestSessionID, retaskHeldForPerson)
		rf.assertNoAction(t)
	})

	t.Run("an open question refuses held-for-person", func(t *testing.T) {
		rf := newRetaskFixture(t, held)
		rf.writeTranscriptLines(t, questionLines()...)
		_, err := retaskCore(context.Background(), observeView(t, rf), admit())
		assertRefusal(t, err, resumeTestSessionID, retaskHeldForPerson)
		rf.assertNoAction(t)
	})

	t.Run("a question that opens by the stop refuses after it", func(t *testing.T) {
		rf := newRetaskFixture(t, held)
		rf.writeTranscriptLines(t, promptLines()...)
		saved := stopSessionFunc
		t.Cleanup(func() { stopSessionFunc = saved })
		stopSessionFunc = func(ctx context.Context, short string) error {
			rf.writeTranscriptLines(t, questionLines()...)
			return saved(ctx, short)
		}
		res, err := retaskCore(context.Background(), observeView(t, rf), admit())
		msg := assertRefusal(t, err, resumeTestSessionID, retaskHeldForPerson)
		if !strings.Contains(msg, "left it stopped") || !res.Stopped {
			t.Errorf("refusal %q with %+v, want the check after the stop", msg, res)
		}
		if !res.StoppedAt.IsZero() {
			t.Errorf("a stop refused by the hold re-check carries a stop time")
		}
		if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 0 {
			t.Errorf("a wake ran after the hold re-check refused")
		}
	})

	t.Run("open calls that can't be read refuse held-for-person", func(t *testing.T) {
		rf := newRetaskFixture(t, held)
		rf.writeTranscriptLines(t, promptLines()...)
		prev := readPendingCallsFunc
		readPendingCallsFunc = func(string) ([]sources.PendingCall, error) { return nil, errors.New("unreadable") }
		t.Cleanup(func() { readPendingCallsFunc = prev })
		_, err := retaskCore(context.Background(), observeView(t, rf), admit())
		assertRefusal(t, err, resumeTestSessionID, retaskHeldForPerson)
		rf.assertNoAction(t)
	})

	t.Run("an unreadable hold refuses hold-unreadable", func(t *testing.T) {
		rf := newRetaskFixture(t, permissionPrompt)
		rf.writeTranscriptLines(t, promptLines()...)
		if err := os.MkdirAll(workspace.HoldDir(rf.root), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workspace.HoldDir(rf.root), resumeTestSessionID+".json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := retaskCore(context.Background(), observeView(t, rf), admit())
		assertRefusal(t, err, resumeTestSessionID, retaskHoldUnreadable)
		rf.assertNoAction(t)
	})
}

// The fixed message travels as a wake's one argument.
func TestRetaskObservePromptPassesTheChecks(t *testing.T) {
	if err := checkRetaskPrompt(resumeTestSessionID, observeUnstickPrompt); err != nil {
		t.Errorf("the observer's fixed message is refused: %v", err)
	}
}
