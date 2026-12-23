package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa mode set and niwa wait clear place their caller. These tests fix the
// placement through sessionCallerPlace, or let callerplace.Place decide from
// a caller key and a stubbed ancestor walk, and run against the mode
// fixture's workspace with a coordinator added above the fixture session.

const (
	// modeTestCoordDispatch is the coordinator's dispatch id. The
	// coordinator is modeTestOther, and the fixture session is its worker.
	modeTestCoordDispatch = "dddddddd-1111-4222-8333-444444444444"
	// modeTestStranger is a dispatched session outside the coordinator's
	// subtree.
	modeTestStranger = "eeeeeeee-2222-4222-8333-444444444444"
	// modeTestWorkerKey is the worker's caller key.
	modeTestWorkerKey = "7777777777777777777777777777777777777777777777777777777777777777"
)

// placeAs makes niwa mode set and niwa wait place their caller as a for the
// rest of the test.
func placeAs(t *testing.T, a attribution.Attribution) {
	t.Helper()
	prev := sessionCallerPlace
	sessionCallerPlace = func(string) attribution.Attribution { return a }
	t.Cleanup(func() { sessionCallerPlace = prev })
}

// placeAgent places the caller as the agent its caller key identifies as
// session.
func placeAgent(t *testing.T, session string) {
	t.Helper()
	placeAs(t, attribution.Attribution{Kind: attribution.Agent, Session: session, Evidence: callerplace.EvidenceCallerKey})
}

// placeForReal makes niwa mode set and niwa wait place their caller with
// callerplace.Place for the rest of the test, so the caller key and the
// ancestor walk the test sets up decide.
func placeForReal(t *testing.T) {
	t.Helper()
	prev := sessionCallerPlace
	sessionCallerPlace = callerplace.Place
	t.Cleanup(func() { sessionCallerPlace = prev })
}

// placeForRealRecording is placeForReal that also keeps each attribution
// Place returns, so a test can check what placed the caller when the command's
// own output doesn't say.
func placeForRealRecording(t *testing.T) *[]attribution.Attribution {
	t.Helper()
	var placed []attribution.Attribution
	prev := sessionCallerPlace
	sessionCallerPlace = func(root string) attribution.Attribution {
		a := callerplace.Place(root)
		placed = append(placed, a)
		return a
	}
	t.Cleanup(func() { sessionCallerPlace = prev })
	return &placed
}

// agentAncestorDetail is the evidence the faked ancestor walk gives.
const agentAncestorDetail = "ancestor 4211 is claude"

// agentAncestor makes the ancestor walk find an agent above the caller.
func agentAncestor(t *testing.T) {
	t.Helper()
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: agentAncestorDetail}
	}))
}

// attachTerminal gives the command a terminal a person could type in, for
// the rest of the test.
func attachTerminal(t *testing.T) {
	t.Helper()
	prev := openTerminalFunc
	t.Cleanup(func() { openTerminalFunc = prev })
	withTerminal("")
}

// withCoordinator adds modeTestOther as the session that dispatched the
// fixture session, through a keyed lineage link, and modeTestStranger as a
// dispatched session nobody in the fixture dispatched. The fixture session's
// mapping records modeTestWorkerKey's hash.
func (f *modeFixture) withCoordinator(t *testing.T) {
	t.Helper()
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:    modeTestOther,
		DispatchID:   modeTestCoordDispatch,
		InstanceName: "inst-coord",
		InstancePath: filepath.Join(f.root, "inst-coord"),
		Agent:        "claude",
		Created:      modeTestWrittenAt,
		Origin:       workspace.MappingOriginDispatch,
		DispatchMode: "auto",
	})
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:    modeTestStranger,
		DispatchID:   "ffffffff-1111-4222-8333-444444444444",
		InstanceName: "inst-stranger",
		InstancePath: filepath.Join(f.root, "inst-stranger"),
		Agent:        "claude",
		Created:      modeTestWrittenAt,
		Origin:       workspace.MappingOriginDispatch,
		DispatchMode: "auto",
	})
	m, err := workspace.ReadSessionMapping(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	m.ParentSessionID = modeTestOther
	m.CallerKeySHA256 = callerKeyHash(modeTestWorkerKey)
	sessionsMapping(t, f.root, m)
	if err := workspace.CreateLineageEntry(f.root, lineage.Entry{
		DispatchID:     modeTestDispatch,
		Instance:       "inst-mode",
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-03-04T05:06:07Z",
		SessionID:      modeTestSession,
		ParentSession:  lineage.Link{ID: modeTestOther, Source: linksource.Keyed},
		ParentDispatch: lineage.Link{ID: modeTestCoordDispatch, Source: linksource.Keyed},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
}

// dispatchedBy rewrites the fixture session's launch record with its
// dispatcher's attribution, nil for a record written without one.
func (f *modeFixture) dispatchedBy(t *testing.T, a *attribution.Attribution) {
	t.Helper()
	rec, err := workspace.ReadLaunchRecord(f.root, modeTestDispatch)
	if err != nil {
		t.Fatal(err)
	}
	rec.Attribution = a
	if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
}

// noStateFile checks that no state file was written for the fixture session.
func (f *modeFixture) noStateFile(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(f.statePath()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused switch wrote the state file: %v", err)
	}
}

// With the session variables removed, from an agent's process tree, mode set
// is never recorded as a person's: with no caller key the ancestor walk
// places it as an agent and it is refused, and with the key the session
// carries it is recorded as the agent. withoutAgentVariables unsets each
// variable rather than blanking it, since Place counts a blank variable as
// set and would place the caller before it walks.
func TestModeSetFromAnAgentsTreeWithVariablesRemoved(t *testing.T) {
	t.Run("no caller key: refused", func(t *testing.T) {
		f := newModeFixture(t, "auto")
		placed := placeForRealRecording(t)
		withoutAgentVariables(t)
		agentAncestor(t)
		// A terminal doesn't make it a person: only the ancestry marks the
		// caller as an agent.
		attachTerminal(t)
		for _, value := range []string{"interactive", "auto"} {
			out, err := f.set(t, value, "--session", modeTestSession, "--json")
			assertModeRefused(t, err, out, clidoc.ReasonUnboundSession)
		}
		f.noStateFile(t)
		if len(*placed) == 0 {
			t.Fatal("mode set never placed its caller")
		}
		for _, a := range *placed {
			if a.Kind != attribution.Agent || a.Session != "" || a.Evidence != agentAncestorDetail {
				t.Errorf("placed as %+v; want an unidentified agent found by the ancestor walk (%q)", a, agentAncestorDetail)
			}
		}
	})
	t.Run("the session's caller key: recorded as the agent", func(t *testing.T) {
		f := newModeFixture(t, "auto")
		f.withCoordinator(t)
		placeForReal(t)
		withoutAgentVariables(t)
		agentAncestor(t)
		attachTerminal(t)
		t.Setenv(config.CallerKeyEnv, modeTestWorkerKey)
		out, err := f.set(t, "interactive", "--json")
		if err != nil {
			t.Fatalf("mode set: %v (%s)", err, out)
		}
		doc := decodeModeDoc(t, out)
		if doc.SetBy != clidoc.ModeSetByAgent || doc.Attribution == nil || doc.Attribution.Kind != attribution.Agent ||
			doc.Attribution.Session != modeTestSession || doc.Attribution.Evidence != callerplace.EvidenceCallerKey {
			t.Errorf("document = %+v, want the agent's change, identified by its caller key", doc)
		}
	})
}

// A coordinator switches a worker in its subtree either way, recorded with
// the coordinator's attribution, and a worker's interactive mode an agent
// dispatched can go back to auto.
func TestModeSetCoordinatorSwitchesItsWorker(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.withCoordinator(t)
	placeAgent(t, modeTestOther)
	for _, value := range []string{"interactive", "auto"} {
		out, err := f.set(t, value, "--session", modeTestSession, "--json")
		if err != nil {
			t.Fatalf("mode set %s: %v (%s)", value, err, out)
		}
		doc := decodeModeDoc(t, out)
		if !doc.Changed || doc.Mode != value || doc.SetBy != clidoc.ModeSetByAgent || doc.Via != "" ||
			doc.Attribution == nil || doc.Attribution.Session != modeTestOther {
			t.Errorf("document = %+v, want %s set by the coordinator", doc, value)
		}
		st, err := workspace.ReadSessionState(f.root, modeTestSession)
		if err != nil || st.Mode == nil || st.Mode.Attribution == nil || st.Mode.Attribution.Session != modeTestOther {
			t.Errorf("recorded mode = %+v, %v; want the coordinator's attribution", st.Mode, err)
		}
	}

	// Dispatched interactive by the coordinator, identified by its key.
	g := newModeFixture(t, "interactive")
	g.withCoordinator(t)
	g.dispatchedBy(t, &attribution.Attribution{Kind: attribution.Agent, Session: modeTestOther, Evidence: "caller key"})
	placeAgent(t, modeTestOther)
	out, err := g.set(t, "auto", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatalf("mode set auto: %v (%s)", err, out)
	}
	if doc := decodeModeDoc(t, out); !doc.Changed || doc.Mode != "auto" {
		t.Errorf("document = %+v, want auto", doc)
	}
}

// A coordinator acting on its worker during a turn a person typed in the
// worker isn't acting in that turn: no via.
func TestModeSetCoordinatorGetsNoInSessionTurn(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.withCoordinator(t)
	f.typedTranscript(t)
	placeAgent(t, modeTestOther)
	out, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if doc := decodeModeDoc(t, out); doc.Via != "" {
		t.Errorf("document = %+v, want no via", doc)
	}
}

// An identified agent naming a session outside its subtree is refused with
// session-context: a worker can't reach its coordinator or a stranger, and a
// coordinator can't reach a stranger.
func TestModeSetOutsideTheSubtreeIsSessionContext(t *testing.T) {
	cases := []struct {
		name, caller, target string
	}{
		{"a worker on its coordinator", modeTestSession, modeTestOther},
		{"a worker on a stranger", modeTestSession, modeTestStranger},
		{"a coordinator on a stranger", modeTestOther, modeTestStranger},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			f.withCoordinator(t)
			placeAgent(t, tc.caller)
			out, err := f.set(t, "interactive", "--session", tc.target, "--json")
			assertModeRefused(t, err, out, clidoc.ReasonSessionContext)
			if !strings.Contains(err.Error(), "ask a person") {
				t.Errorf("refusal %q doesn't tell the agent to ask a person", err.Error())
			}
			if _, serr := os.Stat(workspace.SessionStateDir(f.root)); !errors.Is(serr, fs.ErrNotExist) {
				t.Errorf("a refused switch wrote state: %v", serr)
			}
		})
	}
}

// A coordinator can't move a worker off an interactive mode a person asked
// for: the worker's in-session switch in a person's turn, a person's switch
// from outside, a recorded person's change with no attribution, and a
// dispatch mode whose dispatcher isn't an identified agent (a person, kind
// unknown, an agent no key identified, or none recorded). Each is refused
// with person-set, for the worker on itself too, and a person can still make
// the switch.
func TestModeSetPersonSet(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *modeFixture)
	}{
		{"an in-session interactive switch", func(t *testing.T, f *modeFixture) {
			f.typedTranscript(t)
			placeAgent(t, modeTestSession)
			if out, err := f.set(t, "interactive", "--json"); err != nil || decodeModeDoc(t, out).Via != clidoc.ModeViaInSessionTurn {
				t.Fatalf("in-session switch: %v (%s)", err, out)
			}
		}},
		{"a person's switch from outside", func(t *testing.T, f *modeFixture) {
			placeAs(t, suitePerson)
			if out, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
				t.Fatalf("person's switch: %v (%s)", err, out)
			}
		}},
		{"a person's change recorded with no attribution", func(t *testing.T, f *modeFixture) {
			f.writeStateFile(t, `{"schema":"niwa.session-state/v1","session_id":"`+modeTestSession+`",
			  "mode":{"value":"interactive","set_by":"person","via":"outside","set_at":"2026-12-01T10:00:00Z"}}`)
		}},
		{"dispatched interactive by a person", func(t *testing.T, f *modeFixture) {
			f.dispatchedInteractive(t, &attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent ancestor"})
		}},
		{"dispatched interactive with no dispatcher recorded", func(t *testing.T, f *modeFixture) {
			f.dispatchedInteractive(t, nil)
		}},
		{"dispatched interactive by kind unknown", func(t *testing.T, f *modeFixture) {
			f.dispatchedInteractive(t, &attribution.Attribution{Kind: attribution.Unknown, Evidence: "no controlling terminal"})
		}},
		{"dispatched interactive by an unidentified agent", func(t *testing.T, f *modeFixture) {
			f.dispatchedInteractive(t, &attribution.Attribution{Kind: attribution.Agent, Evidence: "ancestor 4211 is claude"})
		}},
		{"interactive with no dispatch mode recorded", func(t *testing.T, f *modeFixture) {
			f.dispatchedInteractive(t, nil)
			rec, err := workspace.ReadLaunchRecord(f.root, modeTestDispatch)
			if err != nil {
				t.Fatal(err)
			}
			rec.DispatchMode = ""
			if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		for _, caller := range []string{modeTestOther, modeTestSession} {
			t.Run(tc.name+", by "+caller[:8], func(t *testing.T) {
				f := newModeFixture(t, "auto")
				f.withCoordinator(t)
				tc.setup(t, f)
				placeAgent(t, caller)
				before := f.stateBytes(t)
				out, err := f.set(t, "auto", "--session", modeTestSession, "--json")
				assertModeRefused(t, err, out, clidoc.ReasonPersonSet)
				if !strings.Contains(err.Error(), "ask a person") {
					t.Errorf("refusal %q doesn't tell the agent to ask a person", err.Error())
				}
				if after := f.stateBytes(t); string(before) != string(after) {
					t.Errorf("a refused switch changed the state file:\nbefore %s\nafter  %s", before, after)
				}
				// Switching to interactive holds, so an agent may always.
				if out, err := f.set(t, "interactive", "--session", modeTestSession, "--json"); err != nil {
					t.Errorf("mode set interactive: %v (%s)", err, out)
				}
				placeAs(t, suitePerson)
				out, err = f.set(t, "auto", "--session", modeTestSession, "--json")
				if err != nil {
					t.Fatalf("a person's switch to auto: %v (%s)", err, out)
				}
				if doc := decodeModeDoc(t, out); doc.Mode != "auto" || doc.SetBy != clidoc.ModeSetByPerson {
					t.Errorf("document = %+v, want auto set by the person", doc)
				}
			})
		}
	}
}

// dispatchedInteractive rewrites the fixture session's launch record as
// dispatched interactive by a.
func (f *modeFixture) dispatchedInteractive(t *testing.T, a *attribution.Attribution) {
	t.Helper()
	rec, err := workspace.ReadLaunchRecord(f.root, modeTestDispatch)
	if err != nil {
		t.Fatal(err)
	}
	rec.DispatchMode = config.DispatchModeInteractive
	rec.Attribution = a
	if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
}

// An agent no caller key identifies is refused with unbound-session, and an
// unknown caller with caller-unplaced, before anything is resolved or
// written, with --session or without.
func TestModeSetRefusesUnplacedCallers(t *testing.T) {
	cases := []struct {
		name string
		a    attribution.Attribution
		word string
	}{
		{"unidentified agent", attribution.Attribution{Kind: attribution.Agent, Evidence: "ancestor 4211 is claude"}, clidoc.ReasonUnboundSession},
		{"unknown", attribution.Attribution{Kind: attribution.Unknown, Evidence: "no controlling terminal"}, clidoc.ReasonCallerUnplaced},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			placeAs(t, tc.a)
			t.Setenv(waitSessionEnv(), modeTestSession)
			for _, args := range [][]string{{"interactive", "--json"}, {"interactive", "--session", modeTestSession, "--json"}} {
				out, err := f.set(t, args...)
				assertModeRefused(t, err, out, tc.word)
				if !strings.Contains(err.Error(), "ask a person") {
					t.Errorf("refusal %q doesn't tell the caller to ask a person", err.Error())
				}
				if strings.Contains(err.Error(), tc.a.Evidence) {
					t.Errorf("refusal %q describes how the caller was placed", err.Error())
				}
			}
			if _, err := os.Stat(workspace.SessionStateDir(f.root)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a refused switch wrote state: %v", err)
			}
		})
	}
}

// A person names the session with --session; with none it's a usage error.
func TestModeSetPersonNeedsSession(t *testing.T) {
	f := newModeFixture(t, "auto")
	t.Setenv(waitSessionEnv(), modeTestSession)
	out, err := f.set(t, "interactive", "--json")
	if wsExitCode(err) != 2 {
		t.Fatalf("exit = %d (%v, %s), want 2", wsExitCode(err), err, out)
	}
	f.noStateFile(t)
}

// mode set no longer gives person-turn-required, and the word stays in the
// closed set for documents an earlier niwa wrote.
func TestPersonTurnRequiredStaysInTheSet(t *testing.T) {
	if clidoc.ReasonWord(clidoc.ReasonPersonTurnRequired) != clidoc.ReasonPersonTurnRequired {
		t.Errorf("person-turn-required left the closed set")
	}
	src, err := os.ReadFile("mode.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "ReasonPersonTurnRequired") {
		t.Errorf("mode.go still gives person-turn-required")
	}
}
