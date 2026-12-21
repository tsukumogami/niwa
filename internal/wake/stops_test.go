package wake

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// TurnOn records the current terms; a marker with none reads as the first
// terms, which don't allow a stop; terms this niwa doesn't know refuse.
func TestSwitchTerms(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	s, err := TurnOn(home, OnBy{User: "u", Attribution: person()}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if s.Terms != CurrentTerms || !s.StopsIdle() {
		t.Fatalf("a new switch = %+v, want the current terms", s)
	}
	read, err := ReadSwitch(home)
	if err != nil || read.Terms != CurrentTerms {
		t.Fatalf("read back %+v, %v", read, err)
	}

	old := Switch{}
	if old.AcceptedTerms() != TermsEndedOnly || old.StopsIdle() {
		t.Fatalf("a marker with no terms accepts %d (stops idle %v), want the first terms", old.AcceptedTerms(), old.StopsIdle())
	}

	for _, terms := range []int{-1, CurrentTerms + 1} {
		read.Terms = terms
		data, err := json.Marshal(read)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hostdir.WakeOnPath(home), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadSwitch(home); err == nil {
			t.Fatalf("terms %d read as on", terms)
		}
	}
}

// A block stands only for the switch it was written under, an unreadable one
// stands too, and turning the switch on again removes it.
func TestStopsBlock(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	sw, err := TurnOn(home, OnBy{User: "u", Attribution: person()}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if ok, b := StopsAllowed(home, sw); !ok || b != nil {
		t.Fatalf("no block: allowed %v, block %+v", ok, b)
	}
	if ok, b := StopsAllowed(home, Switch{OnAt: now}); ok || b != nil {
		t.Fatalf("older terms: allowed %v, block %+v, want no stop and no block", ok, b)
	}

	at := now.Add(time.Hour)
	if err := BlockStops(home, StopsBlocked{SessionID: "sess-1", WaitID: "w-1", Reason: "wake-unconfirmed", TurnSaved: true, At: at, SwitchOnAt: sw.OnAt}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadStopsBlock(home)
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != StopsBlockedSchema || got.SessionID != "sess-1" || !got.TurnSaved || !got.At.Equal(at) {
		t.Fatalf("block = %+v", got)
	}
	if ok, b := StopsAllowed(home, sw); ok || b == nil || b.SessionID != "sess-1" {
		t.Fatalf("with the block: allowed %v, block %+v", ok, b)
	}

	// A block written under an earlier on_at doesn't stand.
	later := sw
	later.OnAt = now.Add(2 * time.Hour)
	if ok, b := StopsAllowed(home, later); !ok || b != nil {
		t.Fatalf("an older block: allowed %v, block %+v", ok, b)
	}

	// An unreadable block stands.
	if err := os.WriteFile(hostdir.WakeStopsBlockedPath(home), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, b := StopsAllowed(home, sw); ok || b == nil || b.Reason != "unreadable" {
		t.Fatalf("an unreadable block: allowed %v, block %+v", ok, b)
	}

	// niwa wake on removes it.
	sw2, err := TurnOn(home, OnBy{User: "u", Attribution: person()}, nil, now.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStopsBlock(home); !os.IsNotExist(err) {
		t.Fatalf("the block survived niwa wake on: %v", err)
	}
	if ok, _ := StopsAllowed(home, sw2); !ok {
		t.Fatal("stops still blocked after niwa wake on")
	}
	if err := ClearStopsBlock(home); err != nil {
		t.Fatalf("clearing no block: %v", err)
	}
}
