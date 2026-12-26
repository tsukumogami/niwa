package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	passWatchShort = "4b1c2222"
	// reviewWakeTurn is the whole turn a wake sends for the fixture's wait.
	reviewWakeTurn = "niwa wake: wait w-1 has a met item.\nMet: time 2026-12-18T10:05:00Z"
)

// reviewWakeFixture is a staged review with a met koto wait, woken by whole
// passes through the real retaskCore against the stub claude and the
// fixture's fake GitHub. Its review is stopped with its turn finished, its
// pull request's head is the commit it was dispatched for, no limit applies
// and the switch is off until turnOn.
type reviewWakeFixture struct {
	*watchContinueFixture
	clock time.Time
}

func newReviewWakeFixture(t *testing.T, sandbox bool, mod func(*watchContinueFixture, *watchContinueSetup)) *reviewWakeFixture {
	t.Helper()
	inner := newFollowupFixture(t, sandbox, func(f *watchContinueFixture, s *watchContinueSetup) {
		s.Session.Alive, s.Session.Status = false, ""
		if mod != nil {
			mod(f, s)
		}
	})
	inner.setHead(watchCharOldSHA)
	f := &reviewWakeFixture{watchContinueFixture: inner, clock: time.Date(2026, 12, 18, 10, 10, 0, 0, time.UTC)}
	t.Setenv("NIWA_GITHUB_API_URL", f.ghURL)
	t.Setenv("GH_TOKEN", checksFakeToken)
	t.Setenv("GITHUB_TOKEN", "")

	registerAnswerWorkspace(t, f.home, "test-ws", f.root)
	writeFillInMapping(t, f.root, watchCharSessionID, f.inst, workspace.MappingOriginWatch)
	script := filepath.Join(f.root, ".niwa", "answers", "waits.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat >/dev/null\necho '"+waitsTestDoc(watchCharSessionID)+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.sources(t, "widget")

	oldNow := wakeNow
	oldPerson, oldOver, oldStanding := wakePersonTurn, wakeUnitOver, wakeStanding
	t.Cleanup(func() {
		wakeNow = oldNow
		wakePersonTurn, wakeUnitOver, wakeStanding = oldPerson, oldOver, oldStanding
	})
	wakeNow = func() time.Time { return f.clock }
	wakePersonTurn = func(workerSnapshot, time.Time) activity.Activity { return activity.Activity{State: activity.StateNone} }
	wakeUnitOver = func(workerSnapshot, time.Time) bool { return false }
	wakeStanding = func(workerSnapshot, time.Time) standingStop { return standingStop{} }
	return f
}

// sources writes the workspace configuration with the waits command and
// acme's repo as its only source.
func (f *reviewWakeFixture) sources(t *testing.T, repo string) {
	t.Helper()
	body := "[workspace]\nname = \"test-ws\"\n\n[[sources]]\norg = \"acme\"\nrepos = [\"" + repo + "\"]\n\n" + answersTable("waits", ".niwa/answers/waits.sh")
	if err := os.WriteFile(filepath.Join(f.root, ".niwa", "workspace.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// passSpaced runs one pass and leaves the clock where it is, so a next pass
// is inside the spacing window.
func (f *reviewWakeFixture) passSpaced(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	if err := runWakePass(context.Background(), f.home, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// pass runs one pass and moves the clock past the spacing window.
func (f *reviewWakeFixture) pass(t *testing.T) string {
	t.Helper()
	out := f.passSpaced(t)
	f.clock = f.clock.Add(wakeForgeSpacing + time.Second)
	return out
}

func (f *reviewWakeFixture) turnOn(t *testing.T) {
	t.Helper()
	by := wake.OnBy{User: "pat", Principal: "pat@example.com", Attribution: attribution.Attribution{Kind: attribution.Person, Evidence: "test"}}
	if _, err := wake.TurnOn(f.home, by, nil, time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
}

func (f *reviewWakeFixture) wakes(t *testing.T) [][]string {
	t.Helper()
	return wakeCalls(f.calls(t))
}

// assertNothingSent requires no stop, rm or wake so far.
func (f *reviewWakeFixture) assertNothingSent(t *testing.T) {
	t.Helper()
	if stops, rms, wakes := actionCount(f.calls(t)); stops+rms+wakes != 0 {
		t.Fatalf("%d stops, %d removals and %d wakes, want none", stops, rms, wakes)
	}
}

// assertHeld requires the review's record held for the fixture's wait under
// reason, with its met item, and returns it.
func (f *reviewWakeFixture) assertHeld(t *testing.T, reason string) wake.Record {
	t.Helper()
	rec, err := wake.ReadRecord(f.home, watchCharSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateHeld || rec.Reason != reason || rec.WaitID != passWait || len(rec.Met) != 1 || rec.HeldSince == nil {
		t.Fatalf("record = %+v, want held %s for %s with its met item", rec, reason, passWait)
	}
	return rec
}

// assertDelivered requires exactly one wake so far, the flagless one with the
// whole turn, and the record delivered.
func (f *reviewWakeFixture) assertDelivered(t *testing.T) {
	t.Helper()
	want := []string{"--bg", "--resume", watchCharSessionID, "--", reviewWakeTurn}
	if got := f.wakes(t); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Fatalf("wake calls = %q, want exactly [%q]", got, want)
	}
	rec, err := wake.ReadRecord(f.home, watchCharSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateDelivered || rec.WaitID != passWait || rec.Wakes != 1 {
		t.Fatalf("record = %+v, want delivered for %s with one wake counted", rec, passWait)
	}
}

func (f *reviewWakeFixture) settingsPath() string {
	return filepath.Join(f.inst, ".claude", "settings.json")
}

// A stopped review with a met wait is woken through the real core, sandboxed
// or not: one flagless wake with the fixed turn, the staged record byte for
// byte as it was, the settings still passing the review's own check and its
// guards still blocking a post. A second pass sends nothing for that wait.
func TestWakeReviewDelivers(t *testing.T) {
	for _, sandbox := range []bool{false, true} {
		t.Run(map[bool]string{false: "nosandbox", true: "sandbox"}[sandbox], func(t *testing.T) {
			f := newReviewWakeFixture(t, sandbox, nil)
			f.turnOn(t)
			before := f.recordBytes(t)
			out := f.pass(t)
			if !strings.Contains(out, watchCharSessionID+": woken for wait "+passWait) {
				t.Errorf("the pass doesn't say it woke the review:\n%s", out)
			}
			f.assertDelivered(t)
			if stops, rms, _ := actionCount(f.calls(t)); stops+rms != 0 {
				t.Errorf("%d stops and %d removals, want none", stops, rms)
			}
			if got := f.recordBytes(t); !bytes.Equal(got, before) {
				t.Errorf("the staged record changed:\n before %s\n after  %s", before, got)
			}
			if err := reviewWakePrecheck(f.inst, f.loadRecord(t)); err != nil {
				t.Errorf("the review's settings fail the precheck after a wake: %v", err)
			}
			assertPostGuardBlocks(t, f.inst)
			if got := logEvents(t, f.home); !slices.Equal(got, []string{"delivered:"}) {
				t.Errorf("log = %v, want one delivered line", got)
			}

			if err := f.stub.SetAlive(watchCharShortID, false, ""); err != nil {
				t.Fatal(err)
			}
			f.pass(t)
			f.assertDelivered(t)
		})
	}
}

// A review whose pull request has a new head is held head-moved, whatever the
// switch says and once over two passes, and is woken once the head is the
// dispatched one again.
func TestWakeReviewHeldAtAMovedHead(t *testing.T) {
	f := newReviewWakeFixture(t, false, nil)
	f.setHead(watchCharHeadSHA)
	out := f.pass(t)
	if !strings.Contains(out, "not woken for wait "+passWait+": "+wakeReasonHeadMoved) {
		t.Errorf("the pass doesn't say the review was held:\n%s", out)
	}
	first := f.assertHeld(t, wakeReasonHeadMoved)
	f.turnOn(t)
	f.pass(t)
	if second := f.assertHeld(t, wakeReasonHeadMoved); !second.HeldSince.Equal(*first.HeldSince) {
		t.Errorf("held_since moved from %v to %v", first.HeldSince, second.HeldSince)
	}
	if got := logEvents(t, f.home); !slices.Equal(got, []string{"held:head-moved"}) {
		t.Errorf("log after two passes = %v, want one held line", got)
	}
	f.assertNothingSent(t)

	f.setHead(watchCharOldSHA)
	f.pass(t)
	f.assertDelivered(t)
}

// A live review held at a moved head is held head-moved, not running: the
// head is checked first.
func TestWakeReviewLiveAtAMovedHead(t *testing.T) {
	f := newReviewWakeFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
		s.Session.Alive, s.Session.Status = true, "idle"
	})
	f.setHead(watchCharHeadSHA)
	f.pass(t)
	f.assertHeld(t, wakeReasonHeadMoved)
	f.assertNothingSent(t)
}

// A review whose pull request is merged or closed is held pull-closed at
// either head, once over two passes, and is woken once it is open again.
func TestWakeReviewHeldAtAClosedPull(t *testing.T) {
	for name, head := range map[string]string{"same head": watchCharOldSHA, "new head": watchCharHeadSHA} {
		t.Run(name, func(t *testing.T) {
			f := newReviewWakeFixture(t, false, nil)
			f.turnOn(t)
			f.setHead(head)
			f.setClosed(true)
			out := f.pass(t)
			if !strings.Contains(out, "not woken for wait "+passWait+": "+wakeReasonPullClosed) {
				t.Errorf("the pass doesn't say the review was held:\n%s", out)
			}
			f.pass(t)
			f.assertHeld(t, wakeReasonPullClosed)
			if got := logEvents(t, f.home); !slices.Equal(got, []string{"held:pull-closed"}) {
				t.Errorf("log after two passes = %v, want one held line", got)
			}
			f.assertNothingSent(t)

			f.setHead(watchCharOldSHA)
			f.setClosed(false)
			f.pass(t)
			f.assertDelivered(t)
		})
	}
}

// Each refusal of the review guard holds the wake under its own word: one
// record and one log line over two passes, nothing sent, and the wake goes on
// the first pass after what it names is put right.
func TestWakeReviewHeldForDrift(t *testing.T) {
	saveRecord := func(t *testing.T, f *reviewWakeFixture, change func(*watch.StagedRecord)) {
		t.Helper()
		rec := f.loadRecord(t)
		change(&rec)
		if err := watch.SaveStagedRecord(f.root, rec); err != nil {
			t.Fatal(err)
		}
	}
	var settings []byte
	var digest string
	for _, tc := range []struct {
		word         string
		break_, mend func(t *testing.T, f *reviewWakeFixture)
	}{
		{retaskInvalidRecord, func(t *testing.T, f *reviewWakeFixture) {
			saveRecord(t, f, func(r *watch.StagedRecord) { r.LaunchOptionsDigest = "" })
		}, func(t *testing.T, f *reviewWakeFixture) {
			// What a niwa watch pass does for a record staged without one.
			got := backfillLaunchOptionsDigest(f.root, defaultJobsDir(), f.loadRecord(t), false)
			if got.LaunchOptionsDigest == "" {
				t.Fatal("the backfill recorded no digest")
			}
		}},
		{retaskOptionsDrift, func(t *testing.T, f *reviewWakeFixture) {
			saveRecord(t, f, func(r *watch.StagedRecord) {
				digest = r.LaunchOptionsDigest
				r.LaunchOptionsDigest = "sha256:" + strings.Repeat("0", 64)
			})
		}, func(t *testing.T, f *reviewWakeFixture) {
			saveRecord(t, f, func(r *watch.StagedRecord) { r.LaunchOptionsDigest = digest })
		}},
		{retaskSettingsDrift, func(t *testing.T, f *reviewWakeFixture) {
			var err error
			if settings, err = os.ReadFile(f.settingsPath()); err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(settings, &doc); err != nil {
				t.Fatal(err)
			}
			doc["permissions"] = map[string]any{"allow": []any{"Bash(gh pr review:*)"}}
			edited, _ := json.Marshal(doc)
			if err := os.WriteFile(f.settingsPath(), edited, 0o600); err != nil {
				t.Fatal(err)
			}
		}, func(t *testing.T, f *reviewWakeFixture) {
			if err := os.WriteFile(f.settingsPath(), settings, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.word, func(t *testing.T) {
			f := newReviewWakeFixture(t, false, nil)
			f.turnOn(t)
			tc.break_(t, f)
			out := f.pass(t)
			if !strings.Contains(out, "not woken for wait "+passWait+": "+tc.word) {
				t.Errorf("the pass doesn't give the word:\n%s", out)
			}
			first := f.assertHeld(t, tc.word)
			f.pass(t)
			if second := f.assertHeld(t, tc.word); !second.HeldSince.Equal(*first.HeldSince) {
				t.Errorf("held_since moved from %v to %v", first.HeldSince, second.HeldSince)
			}
			if got := logEvents(t, f.home); !slices.Equal(got, []string{"held:" + tc.word}) {
				t.Errorf("log after two passes = %v, want one held line", got)
			}
			f.assertNothingSent(t)

			tc.mend(t, f)
			f.pass(t)
			f.assertDelivered(t)
		})
	}
}

// A review an earlier niwa staged has no permission mode in its saved options,
// and its record's digest is the digest of those options. The wake is held for
// the options themselves, on every pass, and the review is neither stopped nor
// woken.
func TestWakeReviewStagedWithoutTheModeIsHeld(t *testing.T) {
	for _, sandbox := range []bool{false, true} {
		t.Run(fmt.Sprintf("sandbox=%v", sandbox), func(t *testing.T) {
			var saved []string
			f := newReviewWakeFixture(t, sandbox, func(f *watchContinueFixture, s *watchContinueSetup) {
				launch := testReviewLaunch(f.inst, watchContinueHandle, "p", "", sandbox, testPlaces(f.inst, sandbox), watchLaunchEnv(f.root, s.Record.ReapKey)).Passthrough
				saved = withoutMode(launch)
				if len(saved) != len(launch)-2 {
					t.Fatalf("launch options %q name no permission mode", launch)
				}
				s.Session.Respawn = saved
			})
			f.turnOn(t)
			if want, err := watch.LaunchOptionsDigest(saved); err != nil || f.loadRecord(t).LaunchOptionsDigest != want {
				t.Fatalf("the record's options digest is %q, want the one of the saved options, %q (%v)", f.loadRecord(t).LaunchOptionsDigest, want, err)
			}
			before := f.recordBytes(t)

			out := f.pass(t)
			if !strings.Contains(out, "not woken for wait "+passWait+": "+retaskOptionsDrift) {
				t.Errorf("the pass doesn't give the word:\n%s", out)
			}
			first := f.assertHeld(t, retaskOptionsDrift)
			f.pass(t)
			if second := f.assertHeld(t, retaskOptionsDrift); !second.HeldSince.Equal(*first.HeldSince) {
				t.Errorf("held_since moved from %v to %v", first.HeldSince, second.HeldSince)
			}
			if got := logEvents(t, f.home); !slices.Equal(got, []string{"held:" + retaskOptionsDrift}) {
				t.Errorf("log after two passes = %v, want one held line", got)
			}
			f.assertNothingSent(t)
			if !bytes.Equal(f.recordBytes(t), before) {
				t.Error("the passes changed the staged record")
			}
		})
	}
}

// A drift hold takes the instance lock to write its record: while someone
// holds it, the pass logs the refusal and leaves the record for a later pass.
func TestWakeReviewDriftHoldWaitsForTheLock(t *testing.T) {
	f := newReviewWakeFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) { s.OmitLaunchDigest = true })
	release, err := workspace.TryFileLock(workspace.InstanceLockPath(f.home, f.inst), "someone")
	if err != nil {
		t.Fatal(err)
	}
	f.pass(t)
	if _, err := wake.ReadRecord(f.home, watchCharSessionID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a record was written with the instance lock held (err %v)", err)
	}
	if got := logEvents(t, f.home); !slices.Equal(got, []string{"refused:" + retaskInvalidRecord}) {
		t.Errorf("log = %v, want the refusal", got)
	}
	release()
	f.pass(t)
	f.assertHeld(t, retaskInvalidRecord)
}

// A drifted review whose record still shows a claim has a dead claim: it is
// marked spent, never overwritten by the hold, and its wait gets no wake.
func TestWakeReviewDriftSpendsADeadClaim(t *testing.T) {
	f := newReviewWakeFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) { s.OmitLaunchDigest = true })
	f.turnOn(t)
	if err := wake.EnsureTree(f.home); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
	claim := wake.Record{SessionID: watchCharSessionID, WaitID: passWait, Instance: f.inst, State: wake.StateClaimed, ClaimedAt: &at}
	if err := wake.WriteRecord(f.home, wake.HeldInstanceLock(f.inst), claim); err != nil {
		t.Fatal(err)
	}
	f.pass(t)
	rec, err := wake.ReadRecord(f.home, watchCharSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateSpent || rec.Reason != wakeReasonOutcomeLost {
		t.Errorf("record = %+v, want spent %s", rec, wakeReasonOutcomeLost)
	}
	f.assertNothingSent(t)
}

// A live review is never stopped or sent a turn. An idle one is held running,
// as a dispatched session is, and woken once its process ends. One busy
// mid-turn, or waiting on a person's answer, is refused and holds nothing.
func TestWakeReviewLeavesALiveReviewAlone(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		f := newReviewWakeFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Session.Alive, s.Session.Status = true, "idle"
		})
		f.turnOn(t)
		f.pass(t)
		f.assertHeld(t, wakeReasonRunning)
		f.assertNothingSent(t)
		if err := f.stub.SetAlive(watchCharShortID, false, ""); err != nil {
			t.Fatal(err)
		}
		f.pass(t)
		f.assertDelivered(t)
	})
	for _, tc := range []struct {
		name, reason string
		live         func(t *testing.T, f *reviewWakeFixture)
	}{
		{"busy", retaskBusy, func(t *testing.T, f *reviewWakeFixture) {
			if err := f.stub.SetAlive(watchCharShortID, true, "busy"); err != nil {
				t.Fatal(err)
			}
		}},
		{"waiting", wakeReasonRunning, func(t *testing.T, f *reviewWakeFixture) {
			if err := f.stub.SetWaitingOn(watchCharShortID, "permission prompt"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReviewWakeFixture(t, false, nil)
			f.turnOn(t)
			tc.live(t, f)
			f.pass(t)
			if _, err := wake.ReadRecord(f.home, watchCharSessionID); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a %s review has a wake record (err %v)", tc.name, err)
			}
			if got := logEvents(t, f.home); !slices.Equal(got, []string{"refused:" + tc.reason}) {
				t.Errorf("log = %v, want refused %s", got, tc.reason)
			}
			f.assertNothingSent(t)
		})
		// The guard passed, so a drift its record still names is gone.
		t.Run(tc.name+" after a drift", func(t *testing.T) {
			f := newReviewWakeFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) { s.OmitLaunchDigest = true })
			f.turnOn(t)
			f.pass(t)
			f.assertHeld(t, retaskInvalidRecord)
			backfillLaunchOptionsDigest(f.root, defaultJobsDir(), f.loadRecord(t), false)
			tc.live(t, f)
			f.pass(t)
			f.assertHeld(t, wakeReasonRunning)
			f.assertNothingSent(t)
		})
	}
}

// With the switch off a review that could be woken is held switch-off, and
// the first pass after the switch goes on wakes it.
func TestWakeReviewHeldWithTheSwitchOff(t *testing.T) {
	f := newReviewWakeFixture(t, false, nil)
	f.pass(t)
	f.assertHeld(t, wakeReasonSwitchOff)
	f.assertNothingSent(t)
	f.turnOn(t)
	f.pass(t)
	f.assertDelivered(t)
}

// The staged record's own stops hold for a wake as for a follow-up: a review
// halted after a continuation that may have forked, or whose job state
// doesn't read finished and idle, is refused with nothing sent.
func TestWakeReviewRefusedByItsFollowupChecks(t *testing.T) {
	for _, tc := range []struct {
		word string
		mod  func(*watchContinueFixture, *watchContinueSetup)
	}{
		{retaskStateUnknown, func(_ *watchContinueFixture, s *watchContinueSetup) { s.Record.ContinuationHalted = watchCharHeadSHA }},
		{retaskReviewWorking, func(_ *watchContinueFixture, s *watchContinueSetup) { s.Session.State = "stopped" }},
	} {
		t.Run(tc.word, func(t *testing.T) {
			f := newReviewWakeFixture(t, false, tc.mod)
			f.turnOn(t)
			f.pass(t)
			if got := logEvents(t, f.home); !slices.Equal(got, []string{"refused:" + tc.word}) {
				t.Errorf("log = %v, want refused %s", got, tc.word)
			}
			if _, err := wake.ReadRecord(f.home, watchCharSessionID); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refused review has a wake record (err %v)", err)
			}
			f.assertNothingSent(t)
		})
	}
}

// A pass inside the spacing window reads no head, so it leaves the review for
// a later pass, writing and logging nothing.
func TestWakeReviewWaitsOutASpacedPass(t *testing.T) {
	f := newReviewWakeFixture(t, false, nil)
	f.turnOn(t)
	started := f.clock.Add(-time.Second)
	if err := wake.EnsureTree(f.home); err != nil {
		t.Fatal(err)
	}
	if err := wake.WriteForgeStamp(f.home, wake.ForgeStamp{ReadStartedAt: &started}); err != nil {
		t.Fatal(err)
	}
	out := f.pass(t)
	if !strings.Contains(out, "head isn't read this pass") {
		t.Errorf("the pass doesn't say why the review waits:\n%s", out)
	}
	if got := reviewLogLines(t, f.home); len(got) != 0 {
		t.Errorf("a spaced pass logged %+v", got)
	}
	f.assertNothingSent(t)
	f.pass(t)
	f.assertDelivered(t)
}

// A review whose head niwa can't read is refused can't tell and not woken,
// and one whose repository the workspace doesn't declare is never asked for.
func TestWakeReviewRefusedWhenItsHeadCantBeRead(t *testing.T) {
	assertCantTell := func(t *testing.T, f *reviewWakeFixture) {
		t.Helper()
		f.turnOn(t)
		f.pass(t)
		if got := logEvents(t, f.home); !slices.Equal(got, []string{"refused:" + wakeReasonCantTell}) {
			t.Errorf("log = %v, want refused %s", got, wakeReasonCantTell)
		}
		f.assertNothingSent(t)
	}
	t.Run("not a commit", func(t *testing.T) {
		f := newReviewWakeFixture(t, false, nil)
		f.setHead("main")
		assertCantTell(t, f)
	})
	t.Run("outside the workspace", func(t *testing.T) {
		f := newReviewWakeFixture(t, false, nil)
		f.sources(t, "elsewhere")
		assertCantTell(t, f)
		if s, err := wake.ReadForgeStamp(f.home); err != nil || s.ReadStartedAt != nil {
			t.Errorf("the pass read GitHub for a repository the workspace doesn't declare (stamp %+v, err %v)", s, err)
		}
	})
	t.Run("no posture", func(t *testing.T) {
		f := newReviewWakeFixture(t, false, nil)
		reviewFollowupPlanFunc = func(context.Context) (reviewPlan, error) { return reviewPlan{}, errors.New("no sandbox") }
		assertCantTell(t, f)
	})
}

// A wake whose first run ends for its slot after PreWake re-applied changed
// settings carries the digest PreWake saved into its re-run: the guard would
// otherwise read niwa's own re-apply as drift.
func TestWakeReviewRerunKeepsTheSavedDigest(t *testing.T) {
	f := newReviewWakeFixture(t, false, nil)
	f.turnOn(t)
	if err := wake.EnsureTree(f.home); err != nil {
		t.Fatal(err)
	}
	// Settings as an older niwa would have written them: the same document in
	// other bytes, which the re-apply rewrites.
	raw, err := os.ReadFile(f.settingsPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.settingsPath(), append(raw, "\n\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := f.loadRecord(t)
	if rec.SettingsDigest, err = watch.ReviewSettingsDigest(f.inst); err != nil {
		t.Fatal(err)
	}
	if rec.SettingsDigest == f.stageDigest {
		t.Fatal("the changed settings digest the same, so the re-apply changes nothing")
	}
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}

	oldWait, oldCore := wakeSlotWait, wakeRetaskCore
	t.Cleanup(func() { wakeSlotWait, wakeRetaskCore = oldWait, oldCore })
	wakeSlotWait = time.Millisecond
	runs := 0
	wakeRetaskCore = func(ctx context.Context, v workerView, c retaskCaller) (retaskResult, error) {
		runs++
		return retaskCore(ctx, v, c)
	}
	var out strings.Builder
	gate := newAnswerGate(f.home, wakePassBudget)
	checks := newWakeChecks(f.home, gate, &out, &out)
	c := wakeCandidate{Root: f.root, SessionID: watchCharSessionID, Review: true, Instance: f.inst}
	d, ok := readWake(context.Background(), f.home, gate, checks, c, &out)
	if !ok {
		t.Fatalf("the review isn't due:\n%s", out.String())
	}
	// Index 0 never settles, so the first run ends slot-not-yet.
	d.index = 1
	deliverWake(context.Background(), f.home, checks, &wakeSlots{left: 1}, d, &out)
	if runs != 2 {
		t.Errorf("the core ran %d times, want 2:\n%s", runs, out.String())
	}
	f.assertDelivered(t)
	if got := f.loadRecord(t).SettingsDigest; got != f.stageDigest {
		t.Errorf("settings digest = %q, want the re-applied settings' %q", got, f.stageDigest)
	}
}

// readHead answers from a checks item's read of the same pull request, asks
// GitHub once otherwise, and keeps to the pass's bounds.
func TestWakeChecksReadHead(t *testing.T) {
	newChecks := func(t *testing.T) (*reviewWakeFixture, *wakeChecks, watch.StagedRecord) {
		f := newReviewWakeFixture(t, false, nil)
		if err := wake.EnsureTree(f.home); err != nil {
			t.Fatal(err)
		}
		return f, newWakeChecks(f.home, newAnswerGate(f.home, wakePassBudget), &strings.Builder{}, &strings.Builder{}), f.loadRecord(t)
	}
	t.Run("once", func(t *testing.T) {
		f, c, rec := newChecks(t)
		for range 2 {
			if !c.readHead(context.Background(), f.root, rec) {
				t.Fatal("the head wasn't read")
			}
		}
		if got := c.cachedHead(rec); got.sha != watchCharOldSHA || c.requests != 1 || c.reads != 1 {
			t.Errorf("head %+v after %d requests and %d reads, want %s after one", got, c.requests, c.reads, watchCharOldSHA)
		}
	})
	t.Run("from a checks read", func(t *testing.T) {
		f, c, rec := newChecks(t)
		f.mu.Lock()
		f.github = func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/check-runs"):
				_, _ = w.Write([]byte(`{"total_count":1,"check_runs":[{"name":"build","status":"completed"}]}`))
			case strings.HasSuffix(r.URL.Path, "/status"):
				_, _ = w.Write([]byte(`{"state":"success","statuses":[]}`))
			default:
				http.NotFound(w, r)
			}
		}
		f.mu.Unlock()
		a := wake.Answer{Kind: wake.InEffect, WaitID: passWait, Items: []wake.Item{{Kind: "checks", Ref: watchCharPRURL, Checks: []string{"build"}}}}
		if why := c.evaluate(context.Background(), f.root, &a); why != "" || !a.Items[0].Met {
			t.Fatalf("the checks item = %+v (%s), want it met", a.Items[0], why)
		}
		asked := c.requests
		c.readHead(context.Background(), f.root, rec)
		if got := c.cachedHead(rec); got.sha != watchCharOldSHA || c.requests != asked {
			t.Errorf("head %+v with %d more requests, want %s from the checks read", got, c.requests-asked, watchCharOldSHA)
		}
	})
	t.Run("closed", func(t *testing.T) {
		f, c, rec := newChecks(t)
		f.setClosed(true)
		c.readHead(context.Background(), f.root, rec)
		if got := c.cachedHead(rec); !got.closed || c.requests != 1 {
			t.Errorf("head %+v after %d requests, want closed after one", got, c.requests)
		}
	})
	t.Run("closed, from a checks read", func(t *testing.T) {
		f, c, rec := newChecks(t)
		f.setClosed(true)
		a := wake.Answer{Kind: wake.InEffect, WaitID: passWait, Items: []wake.Item{{Kind: "checks", Ref: watchCharPRURL, Checks: []string{"build"}}}}
		if why := c.evaluate(context.Background(), f.root, &a); why != "" || !a.Items[0].Met {
			t.Fatalf("the checks item = %+v (%s), want it met", a.Items[0], why)
		}
		c.readHead(context.Background(), f.root, rec)
		if got := c.cachedHead(rec); !got.closed || c.requests != 1 {
			t.Errorf("head %+v after %d requests, want closed from the checks read's one", got, c.requests)
		}
	})
	t.Run("past the read limit", func(t *testing.T) {
		f, c, rec := newChecks(t)
		c.reads = wakeForgePRLimit
		c.readHead(context.Background(), f.root, rec)
		if got := c.cachedHead(rec); got.sha != "" || got.reason != "read-limit" || c.requests != 0 {
			t.Errorf("head %+v after %d requests, want read-limit after none", got, c.requests)
		}
	})
	t.Run("never read", func(t *testing.T) {
		_, c, rec := newChecks(t)
		if got := c.cachedHead(rec); got.sha != "" || got.reason == "" {
			t.Errorf("an unread head = %+v, want no commit and a reason", got)
		}
	})
}

// A watch mapping no staged record names is skipped with a line, and never
// reaches retaskCore: a mapping alone isn't trusted.
func TestWakePassSkipsAReviewWithNoStagedRecord(t *testing.T) {
	f := newWakePassFixture(t)
	f.writeConfig(t, answersTable("waits", f.script(t, "waits-review.sh", "cat >/dev/null\necho '"+waitsTestDoc(passWatchSession)+"'\n")))
	f.turnOn(t)
	out := f.run(t)
	for _, sid := range f.cores {
		if sid == passWatchSession {
			t.Fatal("a review with no staged record was handed to retaskCore")
		}
	}
	if !strings.Contains(out, passWatchSession+": skipped: "+errNoStagedReview.Error()) {
		t.Errorf("the pass doesn't say it skipped the review:\n%s", out)
	}
	if _, err := wake.ReadRecord(f.home, passWatchSession); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a skipped review has a wake record (err %v)", err)
	}
}

// resolveWakeReview builds watch's own view from the staged record that names
// the session, and refuses a record whose instance isn't the mapping's or
// whose ids niwa wouldn't pass to a command.
func TestResolveWakeReviewBuildsWatchsView(t *testing.T) {
	root := t.TempDir()
	inst := t.TempDir()
	save := func(rec watch.StagedRecord) {
		t.Helper()
		if err := watch.SaveStagedRecord(root, rec); err != nil {
			t.Fatal(err)
		}
	}
	save(watch.StagedRecord{Handle: "h1", Owner: "acme", Repo: "api", Number: 42, SessionID: passWatchSession, ShortID: passWatchShort, InstancePath: inst})
	v, err := resolveWakeReview(root, passWatchSession, inst)
	if err != nil {
		t.Fatal(err)
	}
	if v.Staged == nil || v.Record != nil || v.SessionID != passWatchSession || v.ShortID != passWatchShort || v.InstancePath != inst || v.Root != root || !v.WithholdCredentials {
		t.Errorf("view = %+v, want watch's view of the staged review", v)
	}
	if v.dispatchID() != "" {
		t.Errorf("a review's dispatch id = %q, want none", v.dispatchID())
	}
	if _, err := resolveWakeReview(root, passWatchSession, t.TempDir()); err == nil {
		t.Error("a mapping naming another instance than the staged record resolved")
	}
	if _, err := resolveWakeReview(root, "4b1c0000-9999-4999-8999-999999999999", inst); !errors.Is(err, errNoStagedReview) {
		t.Errorf("a session no record names: err %v, want %v", err, errNoStagedReview)
	}
	save(watch.StagedRecord{Handle: "h2", Owner: "acme", Repo: "api", Number: 43, SessionID: "4b1c0000-8888-4888-8888-888888888888", ShortID: "a/b", InstancePath: inst})
	if _, err := resolveWakeReview(root, "4b1c0000-8888-4888-8888-888888888888", inst); err == nil || errors.Is(err, errNoStagedReview) {
		t.Errorf("an unsafe short id: err %v, want a refusal", err)
	}
}

// The wake runs the launch record checks only for a target that has one: a
// review, which has none, skips them as watch's continuation does.
func TestRunsOptionChecksAsksTheViewForTheWake(t *testing.T) {
	staged := watch.StagedRecord{}
	for _, tc := range []struct {
		kind string
		v    workerView
		want bool
	}{
		{retaskCallerWake, workerView{Record: &workspace.LaunchRecord{}}, true},
		{retaskCallerWake, workerView{Staged: &staged}, false},
		{retaskCallerCLI, workerView{}, true},
		{retaskCallerObserve, workerView{}, true},
		{retaskCallerAuthorityChange, workerView{}, true},
		{retaskCallerWatch, workerView{Staged: &staged}, false},
	} {
		if got := runsOptionChecks(tc.kind, tc.v); got != tc.want {
			t.Errorf("runsOptionChecks(%s, record %v) = %v, want %v", tc.kind, tc.v.Record != nil, got, tc.want)
		}
	}
}

// Status says what each of a review's own holds waits for.
func TestWakeStatusSaysWhatReleasesAReview(t *testing.T) {
	for reason, want := range map[string]string{
		wakeReasonHeadMoved:  "niwa watch continues it there",
		wakeReasonPullClosed: "once the pull request is open again",
		retaskInvalidRecord:  "the next niwa watch pass",
		retaskNoSessionID:    "dismiss the review session",
		retaskOptionsDrift:   "dismiss the review session",
		retaskSettingsDrift:  "put them back",
	} {
		got := wakeReleaseText(t.TempDir(), watchCharSessionID, reason)
		if !strings.Contains(got, "niwa watch review") || !strings.Contains(got, want) {
			t.Errorf("release text for %s = %q, want it to say %q", reason, got, want)
		}
	}
	// No pass helps a review an older niwa staged; discarding it does.
	if got := wakeReleaseText(t.TempDir(), watchCharSessionID, retaskInvalidRecord); !strings.Contains(got, "older niwa staged") || !strings.Contains(got, "niwa watch discard") {
		t.Errorf("release text for %s = %q, want it to name discard for a review staged earlier", retaskInvalidRecord, got)
	}
	for word := range wakeReviewDrift {
		if wakeReleaseText(t.TempDir(), watchCharSessionID, word) == "" {
			t.Errorf("a review can be held %s, and status doesn't say what releases it", word)
		}
	}
}

// reviewLogLines are the wake log's entries for a review session under home.
func reviewLogLines(t *testing.T, home string) []wake.Entry {
	t.Helper()
	es, err := wake.ReadLog(home)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []wake.Entry
	for _, e := range es {
		if e.SessionID == passWatchSession || e.SessionID == watchCharSessionID {
			out = append(out, e)
		}
	}
	return out
}
