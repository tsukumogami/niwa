package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
)

// A stop-unconfirmed refusal says what the stop did to the session before it
// gave up, from what the stop itself knows: whether claude stop ran and how
// many of the session's processes it sent SIGKILL to. A stop that killed
// some of them must not say the session was left as it is.
func TestDecideStopUnconfirmedSaysWhatTheStopDid(t *testing.T) {
	t.Run("a partial kill round, then the listing fails", func(t *testing.T) {
		f := setupDecide(t)
		listings := 0
		decideListProcesses = func(context.Context, string, string) *removal.Listing {
			listings++
			if listings == 1 {
				return &removal.Listing{Procs: []removal.Process{{PID: 500, Cwd: f.inst}}}
			}
			return &removal.Listing{Err: errors.New("ps failed")}
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideStopUnconfirmed {
			t.Fatalf("err = %v, want stop-unconfirmed", err)
		}
		if len(f.kills) != 1 {
			t.Fatalf("kills = %v, want the one process killed in the first round", f.kills)
		}
		msg := err.Error()
		if !strings.Contains(msg, "sent SIGKILL to 1 of the session's processes") || !strings.Contains(msg, "can already be gone") {
			t.Errorf("the refusal after a partial kill round doesn't say some of the session's processes can already be gone: %v", err)
		}
		if strings.Contains(msg, "left as it is") {
			t.Errorf("the refusal after a partial kill round says the session was left as it is: %v", err)
		}
		if !strings.HasSuffix(msg, "nothing was recorded") {
			t.Errorf("the refusal doesn't end saying nothing was recorded: %v", err)
		}
		f.assertNothingRecorded(t)
	})

	t.Run("a process survives every round", func(t *testing.T) {
		f := setupDecide(t)
		decideListProcesses = func(context.Context, string, string) *removal.Listing {
			return &removal.Listing{Procs: []removal.Process{
				{PID: 500, Cwd: f.inst},
				{PID: 501, Cwd: f.inst},
			}}
		}
		_, _, err := runDecide(t, false, decideTestHandle, "discard")
		if decideWord(err) != decideStopUnconfirmed {
			t.Fatalf("err = %v, want stop-unconfirmed", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "sent SIGKILL to 2 of the session's processes") || !strings.Contains(msg, "can already be gone") {
			t.Errorf("the refusal after %d kill rounds doesn't say some of the session's processes can already be gone: %v", decideStopRounds, err)
		}
		if strings.Contains(msg, "left as it is") {
			t.Errorf("the refusal after %d kill rounds says the session was left as it is: %v", decideStopRounds, err)
		}
		f.assertNothingRecorded(t)
	})

	t.Run("the listing fails after claude stop, before any kill", func(t *testing.T) {
		f := setupDecide(t)
		probe := probeDecideStop(t, f, nil)
		decideListProcesses = func(context.Context, string, string) *removal.Listing {
			probe.listings++
			return &removal.Listing{Err: errors.New("ps failed")}
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideStopUnconfirmed {
			t.Fatalf("err = %v, want stop-unconfirmed", err)
		}
		if probe.stops != 1 || len(f.kills) != 0 {
			t.Fatalf("claude stop calls = %d, kills = %v; want one claude stop and no kill", probe.stops, f.kills)
		}
		msg := err.Error()
		if !strings.Contains(msg, "Claude Code's stop ran") || !strings.Contains(msg, "killed none of the session's processes") {
			t.Errorf("the refusal doesn't say claude stop ran and nothing was killed: %v", err)
		}
		if strings.Contains(msg, "can already be gone") || strings.Contains(msg, "left as it is") {
			t.Errorf("the refusal claims more than the stop knows: %v", err)
		}
		f.assertNothingRecorded(t)
	})

	t.Run("claude stop fails, then the listing fails", func(t *testing.T) {
		f := setupDecide(t)
		probeDecideStop(t, f, nil)
		stopSessionFunc = func(context.Context, string) error { return errors.New("no such session") }
		decideListProcesses = func(context.Context, string, string) *removal.Listing {
			return &removal.Listing{Err: errors.New("ps failed")}
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideStopUnconfirmed {
			t.Fatalf("err = %v, want stop-unconfirmed", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "Claude Code's stop failed") || !strings.Contains(msg, "killed none of the session's processes") {
			t.Errorf("the refusal doesn't say claude stop failed and nothing was killed: %v", err)
		}
		if strings.Contains(msg, "left as it is") {
			t.Errorf("the refusal says the session was left as it is after a claude stop that ran: %v", err)
		}
		f.assertNothingRecorded(t)
	})

	t.Run("the listing fails with no claude stop and no kill", func(t *testing.T) {
		f := setupDecide(t)
		stopped := false
		stopSessionFunc = func(context.Context, string) error { stopped = true; return nil }
		decideListProcesses = func(context.Context, string, string) *removal.Listing {
			return &removal.Listing{Err: errors.New("ps failed")}
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideStopUnconfirmed {
			t.Fatalf("err = %v, want stop-unconfirmed", err)
		}
		if stopped || len(f.kills) != 0 {
			t.Fatalf("claude stop ran = %v, kills = %v; want neither", stopped, f.kills)
		}
		if !strings.Contains(err.Error(), "the session was left as it is") {
			t.Errorf("the refusal of a stop that did nothing doesn't say the session was left as it is: %v", err)
		}
		f.assertNothingRecorded(t)
	})
}

// A store-tampered refusal of a document session whose koto store has no
// config seed also says the store predates the seed and names the discard
// command, as watch open and the pass do. The refusal itself and its place
// in the decide stay the same.
func TestDecideStoreTamperedNamesAMissingSeed(t *testing.T) {
	tamperDigest := func(t *testing.T, f *watchDecideFixture) {
		t.Helper()
		f.rec.SettingsDigest = "0000"
		if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("unseeded", func(t *testing.T) {
		f := setupDecide(t)
		probe := probeDecideStop(t, f, nil)
		f.removeStoreSeed(t)
		tamperDigest(t, f)

		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideStoreTampered {
			t.Fatalf("err = %v, want store-tampered", err)
		}
		if probe.stops != 0 || probe.listings != 0 || len(f.kills) != 0 {
			t.Errorf("the refusal came after the stop: %d claude stop call(s), %d listing(s), kills %v", probe.stops, probe.listings, f.kills)
		}
		msg := err.Error()
		for _, want := range []string{"the session was left running", "has no config seed", f.store.Live, discardDocumentsCommand} {
			if !strings.Contains(msg, want) {
				t.Errorf("the store-tampered refusal of an unseeded store doesn't say %q: %v", want, err)
			}
		}
		f.assertNothingRecorded(t)
	})
	t.Run("seeded", func(t *testing.T) {
		f := setupDecide(t)
		tamperDigest(t, f)

		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideStoreTampered {
			t.Fatalf("err = %v, want store-tampered", err)
		}
		if msg := err.Error(); strings.Contains(msg, "config seed") || strings.Contains(msg, discardDocumentsCommand) {
			t.Errorf("the store-tampered refusal of a seeded store names a missing seed: %v", err)
		}
	})
}
