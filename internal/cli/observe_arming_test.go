package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// testArmCode is the confirmation code the arm tests' terminals are shown.
const testArmCode = "abcd2345"

// testPerson is the placement the arm tests give a person at a terminal.
var testPerson = attribution.Attribution{Kind: attribution.Person, Evidence: callerplace.EvidenceTerminalNoAgent}

// armAsPerson places niwa observe arm's caller as a person at a terminal for
// the test: the test binary's own placement depends on where it runs (inside
// an agent session, or a CI job with no terminal), so a test about the person
// path sets it.
func armAsPerson(t *testing.T) {
	t.Helper()
	prev := observeArmPlace
	observeArmPlace = func() attribution.Attribution { return testPerson }
	t.Cleanup(func() { observeArmPlace = prev })
}

// armTerminal hands the confirmation prompt a terminal on which typed is
// typed, and fixes the code it shows.
func armTerminal(t *testing.T, typed string) *fakeTerminal {
	t.Helper()
	prevTTY, prevCode := openTerminalFunc, confirmCodeFunc
	t.Cleanup(func() { openTerminalFunc, confirmCodeFunc = prevTTY, prevCode })
	confirmCodeFunc = func() (string, error) { return testArmCode, nil }
	return withTerminal(typed)
}

// noArmTerminal fails the test if the confirmation prompt opens a terminal: a
// caller refused for its placement is never asked for the code.
func noArmTerminal(t *testing.T) {
	t.Helper()
	prev := openTerminalFunc
	t.Cleanup(func() { openTerminalFunc = prev })
	openTerminalFunc = func() (io.ReadWriteCloser, error) {
		t.Error("asked a caller that isn't a person for the confirmation code")
		return nil, errors.New("no terminal in a test")
	}
}

// seedPassingRecord writes 200 finished stops to home's record, enough for
// every accuracy condition to hold.
func seedPassingRecord(t *testing.T, home string) {
	t.Helper()
	var lines strings.Builder
	at := time.Now().UTC().Add(-time.Hour)
	for i := range observe.MinStops {
		fmt.Fprintf(&lines, `{"t":%q,"kind":"session","session":"%08x-0000-4000-8000-000000000000","watched":true,"class":"finished","reason":"seeded"}`+"\n",
			at.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano), i)
	}
	day := filepath.Join(hostdir.ObserverRecordDir(home), at.Format("2006-01-02")+".jsonl")
	if err := os.WriteFile(day, []byte(lines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// armHome is a home with a record that passes and the guard flag given, so
// the only thing that can refuse an arm is who is arming.
func armHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	seedPassingRecord(t, home)
	prev := observeArmGuard
	observeArmGuard = true
	t.Cleanup(func() { observeArmGuard = prev })
	return home
}

func noArmedMarker(t *testing.T, home string) {
	t.Helper()
	if _, err := os.Lstat(observe.ArmedPath(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused arm left the marker (%v)", err)
	}
}

// TestObserveArm_RefusedFromADispatchedSession: a session niwa dispatched
// carries a caller key, so the real placement reads its caller as an agent.
// Arm refuses before asking for the code and writes no marker, whether or not
// the key identifies a session.
func TestObserveArm_RefusedFromADispatchedSession(t *testing.T) {
	for name, key := range map[string]string{
		"a key niwa mints":  strings.Repeat("c", 64),
		"a malformed key":   "not-a-key",
		"an empty key, set": "",
	} {
		t.Run(name, func(t *testing.T) {
			home := armHome(t)
			noArmTerminal(t)
			t.Setenv(config.CallerKeyEnv, key)
			_, err := runObserveCmd(t, observeArmCmd, nil, nil, false)
			if err == nil {
				t.Fatal("armed from a dispatched session")
			}
			if !strings.Contains(err.Error(), "agent session") || !strings.Contains(err.Error(), "ask a person") || !strings.Contains(err.Error(), "nothing was written") {
				t.Errorf("refusal = %v, want it to say this is an agent session and to ask a person", err)
			}
			noArmedMarker(t, home)
		})
	}
}

// TestObserveArm_RefusedFromAnAgentsTree: a caller that removed its identity
// variables still runs under the agent, and the walk finds it there; a caller
// whose ancestors couldn't be read isn't a person either. Arm refuses both
// before asking for the code and writes no marker.
func TestObserveArm_RefusedFromAnAgentsTree(t *testing.T) {
	for _, tc := range []struct {
		name    string
		verdict callerplace.Verdict
		want    string
	}{
		{"agent ancestor, variables removed", callerplace.AncestryAgent, "agent session"},
		{"ancestors unreadable", callerplace.AncestryUnknown, "person's decision"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := armHome(t)
			noArmTerminal(t)
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: tc.verdict, Detail: "test ancestor"}
			}))
			_, err := runObserveCmd(t, observeArmCmd, nil, nil, false)
			if err == nil {
				t.Fatal("armed from an agent's process tree")
			}
			if !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was written") {
				t.Errorf("refusal = %v, want it to say %q", err, tc.want)
			}
			noArmedMarker(t, home)
		})
	}
}

// TestObserveArm_RefusesEveryPlacementButAPerson: whatever placed the caller,
// only a person reaches the code, and the refusal names the evidence.
func TestObserveArm_RefusesEveryPlacementButAPerson(t *testing.T) {
	for name, a := range map[string]attribution.Attribution{
		"identified agent":   {Kind: attribution.Agent, Session: "a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1", Evidence: callerplace.EvidenceCallerKey},
		"unidentified agent": {Kind: attribution.Agent, Evidence: callerplace.EvidenceUnmatchedKey},
		"no terminal":        {Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal},
	} {
		t.Run(name, func(t *testing.T) {
			home := armHome(t)
			noArmTerminal(t)
			prev := observeArmPlace
			observeArmPlace = func() attribution.Attribution { return a }
			t.Cleanup(func() { observeArmPlace = prev })
			_, err := runObserveCmd(t, observeArmCmd, nil, nil, false)
			if err == nil || !strings.Contains(err.Error(), a.Evidence) {
				t.Fatalf("arm = %v, want a refusal naming %q", err, a.Evidence)
			}
			noArmedMarker(t, home)
		})
	}
}

// TestObserveArm_APersonMustTypeTheCode: a person is still refused, with
// nothing written, when the code typed doesn't match or there is no terminal
// to type it on.
func TestObserveArm_APersonMustTypeTheCode(t *testing.T) {
	for _, tc := range []struct {
		name  string
		typed string
		tty   bool
		want  string
	}{
		{"the wrong code", "zzzz9999\n", true, "didn't match"},
		{"nothing typed", "", true, "didn't match"},
		{"no terminal", "", false, "no controlling terminal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := armHome(t)
			armAsPerson(t)
			armTerminal(t, tc.typed)
			if !tc.tty {
				openTerminalFunc = func() (io.ReadWriteCloser, error) { return nil, errors.New("no terminal in a test") }
			}
			_, err := runObserveCmd(t, observeArmCmd, nil, nil, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was written") {
				t.Fatalf("arm = %v, want a refusal saying %q", err, tc.want)
			}
			noArmedMarker(t, home)
		})
	}
}

// TestObserveArm_SaysHowToSwitchItOffBeforeTheCode: the person arming the host
// reads how to switch acting off again, word for word, before the code they
// have to type.
func TestObserveArm_SaysHowToSwitchItOffBeforeTheCode(t *testing.T) {
	armHome(t)
	armAsPerson(t)
	tty := armTerminal(t, testArmCode+"\n")
	if _, err := runObserveCmd(t, observeArmCmd, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	shown := tty.shown.String()
	const want = "Killing the watcher doesn't switch this off: a later niwa command starts it again. " +
		"To switch it off, run `niwa observe disarm`. " +
		"It starts nothing new from then on; a session it had already stopped may stay stopped until you run `niwa retask <name> \"<what to do next>\"`."
	lines, code := strings.Index(shown, want), strings.Index(shown, testArmCode)
	if lines < 0 {
		t.Fatalf("arm showed:\n%s\nwant it to say:\n%s", shown, want)
	}
	if code < lines {
		t.Errorf("arm showed the code before how to switch acting off:\n%s", shown)
	}
}

// TestObserveDisarm_OpenToEveryCaller: disarm turns acting off whoever runs
// it, a dispatched session and an agent's tree included, because disarming
// only holds sessions where they are.
func TestObserveDisarm_OpenToEveryCaller(t *testing.T) {
	for _, tc := range []struct {
		name    string
		key     bool
		verdict callerplace.Verdict
	}{
		{"a dispatched session", true, callerplace.AncestryAgent},
		{"an agent's tree, variables removed", false, callerplace.AncestryAgent},
		{"ancestors unreadable", false, callerplace.AncestryUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := armHome(t)
			armAsPerson(t)
			armTerminal(t, testArmCode+"\n")
			if _, err := runObserveCmd(t, observeArmCmd, nil, nil, false); err != nil {
				t.Fatal(err)
			}
			observeArmPlace = func() attribution.Attribution { return callerplace.Place("") }
			noArmTerminal(t)
			if tc.key {
				t.Setenv(config.CallerKeyEnv, strings.Repeat("c", 64))
			}
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: tc.verdict, Detail: "test ancestor"}
			}))
			if out, err := runObserveCmd(t, observeDisarmCmd, nil, nil, false); err != nil || !strings.Contains(out, "disarmed") {
				t.Fatalf("disarm: %q, %v", out, err)
			}
			noArmedMarker(t, home)
		})
	}
}
