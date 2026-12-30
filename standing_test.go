package niwa

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// A session named from the agent's own record is the session's standing, and
// the evidence says that is where the name is from.
func TestStandingNamedByTheAgentsRecord(t *testing.T) {
	w := inside(t)
	const pid = 4211
	records := filepath.Join(w.Home, ".claude", "sessions")
	must(t, os.MkdirAll(records, 0o700))
	must(t, os.WriteFile(filepath.Join(records, fmt.Sprintf("%d.json", pid)),
		fmt.Appendf(nil, `{"pid":%d,"sessionId":%q,"procStart":%q}`, pid, w.Running.ID, callerplace.StubRecordProcStart()), 0o600))
	t.Cleanup(callerplace.StubSessionRecord(pid, records))
	t.Setenv("CLAUDECODE", "1")
	want := Standing{Kind: StandingAgent, Session: w.Running.ID, Evidence: "Claude Code session record of process 4211"}
	for claim, want := range map[Claim]Standing{
		ClaimNone: want, ClaimPerson: want, ClaimAgent: want,
		ClaimUnknown: {Kind: StandingUnknown, Evidence: "narrowed by the caller's claim", Narrowed: true},
	} {
		if got := CallerStanding(w.Root, claim); got != want {
			t.Errorf("with the claim %q, got %+v, want %+v", claim, got, want)
		}
	}
	if got := CallerStanding("", ClaimNone); got != (Standing{Kind: StandingUnidentifiedAgent, Evidence: "CLAUDECODE is set"}) {
		t.Errorf("with no root, got %+v", got)
	}
}

// While another call runs, on the same instance or another, CallerStanding
// gives what it gives alone, and so does the other call.
func TestCallerStandingBesideEveryCall(t *testing.T) {
	w := inside(t)
	w.RecordCallerKey(t, w.Running)
	t.Setenv(config.CallerKeyEnv, w.Running.CallerKey)

	type ask struct {
		root  string
		claim Claim
	}
	want := map[ask]Standing{}
	for _, root := range []string{w.Root, w.Other, ""} {
		for _, claim := range []Claim{ClaimNone, ClaimAgent, ClaimUnknown} {
			want[ask{root, claim}] = CallerStanding(root, claim)
		}
	}
	if a, b, c := want[ask{w.Root, ClaimNone}], want[ask{w.Other, ClaimNone}], want[ask{w.Root, ClaimUnknown}]; a.Session != w.Running.ID || b.Kind != StandingUnidentifiedAgent || !c.Narrowed {
		t.Fatalf("alone, the calls gave %+v", want)
	}
	standings := func() {
		for a, want := range want {
			if got := CallerStanding(a.root, a.claim); got != want {
				t.Errorf("beside another call, %+v gave %+v, and alone %+v", a, got, want)
			}
		}
	}

	ctx := context.Background()
	calls := map[string]func(fixturews.Session) (string, error){
		"CallerStanding": func(fixturews.Session) (string, error) { standings(); return "", nil },
		"ListSessions": func(fixturews.Session) (string, error) {
			l, err := ListSessions(ctx, SessionsOptions{})
			if err != nil {
				return "", err
			}
			var doc strings.Builder
			return doc.String(), l.WriteJSON(&doc)
		},
		"LockInstance": func(s fixturews.Session) (string, error) {
			l, err := LockInstance(s.Dir, "overlap")
			l.Release()
			return "", err
		},
		"SessionAuthority": func(s fixturews.Session) (string, error) { return standing(ctx, s, "merge-pr", "close") },
		"ReadLaunchRecords": func(s fixturews.Session) (string, error) {
			l, err := ReadLaunchRecords(ctx, s.Root)
			return fmt.Sprintf("%+v", l), err
		},
	}
	calls["ReadGateRecord"] = func(s fixturews.Session) (string, error) { return recorded(ctx, s.ID) }
	for _, s := range []fixturews.Session{w.Running, w.Stopped} {
		recordSteps(t, s)
	}
	lock := make(chan struct{}, 1) // a verdict beside a holder says so
	calls["RemovalVerdict"] = func(s fixturews.Session) (string, error) {
		lock <- struct{}{}
		defer func() { <-lock }()
		return asked(ctx, s, nil)
	}
	// TestPrepareInstanceBesideEveryCall and TestRegisteringAndEndingBesideEveryCall
	overlapsEvery(t, append(slices.Collect(maps.Keys(calls)), "PrepareInstance", "RegisterSession", "ComposeLaunch", "ConfirmHooks", "EndHold"))
	for name, call := range calls {
		alone := map[string]string{}
		for _, s := range []fixturews.Session{w.Running, w.Stopped} {
			doc, err := call(s)
			must(t, err)
			alone[s.Dir] = doc
		}
		for _, second := range []fixturews.Session{w.Running, w.Stopped} {
			// The standings are asked for from before the calls start until
			// after they end.
			started, done, asking := make(chan struct{}), make(chan struct{}), sync.WaitGroup{}
			asking.Go(func() {
				standings()
				close(started)
				for {
					select {
					case <-done:
						return
					default:
						standings()
					}
				}
			})
			<-started
			var both sync.WaitGroup
			for _, s := range []fixturews.Session{w.Running, second} {
				both.Go(func() {
					doc, err := call(s)
					if errors.Is(err, ErrLockHeld) && second.Dir == w.Running.Dir {
						err = nil // the other call holds the one lock
					}
					if err != nil || doc != alone[s.Dir] {
						t.Errorf("%s on %s gave %v and\n%s\nand alone\n%s", name, s.Instance, err, doc, alone[s.Dir])
					}
				})
			}
			both.Wait()
			close(done)
			asking.Wait()
		}
	}
}
