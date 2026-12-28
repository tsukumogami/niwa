package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The authority check on the observer's acting path, and the record of who
// acted.

// An act on a session the instance's authority record doesn't bind (here,
// the record is missing, so the lookup answers record-unusable) is refused
// before anything is stopped or woken: the watcher holds no authority over
// it.
func TestObserverUnstickRefusesWithoutAuthority(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow})
	stops, _, wakes := actionCount(rf.stubCalls(t))
	if res.Reason != "no-authority" || res.State != "no-authority" || res.Sent || res.Stopped || stops != 0 || wakes != 0 {
		t.Fatalf("No authority check: an act on a session with no authority record gave %+v after %d stop and %d wake calls; want a no-authority refusal with no stop and no wake", res, stops, wakes)
	}
	if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 0 {
		t.Errorf("a refused act wrote the ledger: %+v", got)
	}
}

// A session whose level gives its decisions to its dispatcher or a person,
// and one whose record can't be used, are refused no-authority with nothing
// stopped or woken.
func TestObserverUnstickRefusesADenyingAuthority(t *testing.T) {
	for name, write := range map[string]func(t *testing.T, rf *retaskFixture){
		"supervised": func(t *testing.T, rf *retaskFixture) { withAuthority(t, rf, authority.Supervised) },
		"strict":     func(t *testing.T, rf *retaskFixture) { withAuthority(t, rf, authority.Strict) },
		"unusable record": func(t *testing.T, rf *retaskFixture) {
			writeRawRecord(t, rf.instancePath(), `{"schema":`)
		},
		"another dispatch's record": func(t *testing.T, rf *retaskFixture) {
			writeShowRecord(t, rf.instancePath(), showRecord("9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d", authority.Autonomous, authority.LayerWorkspace))
		},
	} {
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, permissionPrompt)
			rf.writeTranscriptLines(t, promptLines()...)
			withFacts(t, autoFacts)
			write(t, rf)
			res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow})
			stops, _, wakes := actionCount(rf.stubCalls(t))
			if res.Reason != string(observe.WhyNoAuthority) || res.Sent || res.Stopped || stops != 0 || wakes != 0 {
				t.Fatalf("result %+v after %d stop and %d wake calls; want no-authority with neither", res, stops, wakes)
			}
			if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 0 {
				t.Errorf("a refused act wrote the ledger: %+v", got)
			}
		})
	}
}

// A lookup that can't answer refuses authority-unreadable: here the marker's
// instance is a directory in no niwa instance.
func TestObserverAuthorityThatCantAnswerRefuses(t *testing.T) {
	m := observe.Marker{SessionID: resumeTestSessionID, WorkspaceRoot: t.TempDir(), Instance: t.TempDir()}
	var hr *retaskHookRefusal
	if err := observerAuthority(m); !errors.As(err, &hr) || hr.Reason != string(observe.WhyAuthorityUnreadable) {
		t.Fatalf("observerAuthority = %v, want an authority-unreadable refusal", err)
	}
}

// The check runs again before the wake: authority withdrawn after the stop
// leaves the session stopped and unwoken, with no ledger entry.
func TestObserverUnstickChecksAuthorityBeforeTheWake(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	withAuthority(t, rf, authority.Autonomous)
	calls := 0
	prev := observeAuthorityCheck
	observeAuthorityCheck = func(m observe.Marker) error {
		calls++
		if calls > 2 {
			return &retaskHookRefusal{Reason: string(observe.WhyNoAuthority), Detail: "withdrawn"}
		}
		return prev(m)
	}
	t.Cleanup(func() { observeAuthorityCheck = prev })
	res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow}))
	_, _, wakes := actionCount(rf.stubCalls(t))
	if res.Reason != string(observe.WhyNoAuthority) || res.Sent || !res.Stopped || wakes != 0 {
		t.Fatalf("result %+v with %d wake calls after %d checks; want a stopped session refused no-authority before the wake", res, wakes, calls)
	}
	if calls != 3 {
		t.Errorf("the authority check ran %d times, want up front, before the stop and before the wake", calls)
	}
	if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 0 {
		t.Errorf("a refused wake wrote the ledger: %+v", got)
	}
}

// A delivered wake's ledger entry and the instance lock's holder name the
// watcher and who armed the host.
func TestObserverUnstickRecordsWhoActed(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	withAuthority(t, rf, authority.Autonomous)
	var holders []string
	prevLock := instancelock.TryFunc
	instancelock.TryFunc = func(instancePath, holder string) (func(), error) {
		holders = append(holders, holder)
		return prevLock(instancePath, holder)
	}
	t.Cleanup(func() { instancelock.TryFunc = prevLock })
	actor := observe.Actor{Host: "host-1", PID: 4242, Started: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC), ArmedBy: observe.ArmedBy{User: "arming-user", Principal: "arming-principal"}}
	res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow, Actor: actor}))
	if res.State != observe.OutcomeDelivered {
		t.Fatalf("result = %+v, want delivered", res)
	}
	got := ledgerOf(t, rf.root, resumeTestSessionID)
	if len(got) != 1 || got[0].Kind != workspace.LedgerKindObserve || got[0].By == nil {
		t.Fatalf("ledger = %+v, want one observe entry naming who acted", got)
	}
	want := workspace.LedgerActor{Watcher: actor.Watcher(), ArmedByUser: "arming-user", ArmedByPrincipal: "arming-principal"}
	if *got[0].By != want {
		t.Errorf("the entry names %+v, want %+v", *got[0].By, want)
	}
	if len(holders) == 0 || !strings.Contains(holders[0], "armed by arming-user") {
		t.Errorf("lock holders = %q, want the arming user named", holders)
	}
}

// A ledger entry written without an actor carries no by: only the observer
// names one.
func TestALedgerEntryWithNoActorHasNoBy(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	if err := workspace.AppendSessionLedger(context.Background(), rf.root, resumeTestSessionID, "test", workspace.LedgerKindRetask, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 1 || got[0].By != nil {
		t.Fatalf("ledger = %+v, want one entry with no by", got)
	}
}

// arm names the user arming the host and the principal the global config
// declares, and refuses on a principal it can't use.
func TestObserveArmedByNamesTheUserAndPrincipal(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("USER", "fallback-user")
	writeCfg := func(body string) {
		t.Helper()
		dir := filepath.Join(cfgHome, "niwa")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	by, err := observeArmedBy()
	if err != nil || by.User == "" || by.Principal != "" {
		t.Fatalf("with no global config: %+v, %v; want a user and no principal", by, err)
	}
	writeCfg("[global]\nprincipal = \"dana@example.com\"\n")
	if by, err = observeArmedBy(); err != nil || by.Principal != "dana@example.com" {
		t.Fatalf("with a principal declared: %+v, %v", by, err)
	}
	writeCfg("[global]\nprincipal = \"not valid!\"\n")
	if _, err = observeArmedBy(); err == nil {
		t.Fatal("armed under an invalid principal")
	}
}
