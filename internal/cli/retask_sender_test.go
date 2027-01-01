package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests of who niwa retask's record says sent a message: a person, when
// niwa read every process above the caller and found no agent, the agent
// session it found, or unknown.

// realRetaskPlace is what places a retask's caller outside the suite, whose
// TestMain puts a person in its place.
var realRetaskPlace = retaskPlace

// sender is what a retask records for the caller this process looks like. It
// fails when an agent session is named and wasn't before the record told a
// person's program from a caller niwa couldn't read, or the other way round:
// that is all a removal pass goes by.
func sender(t *testing.T, root string) attribution.Attribution {
	t.Helper()
	by := realRetaskPlace(root)
	if before := callerplace.PlaceWithSessionRecord(root); before.Identified() != by.Identified() || before.Session != by.Session {
		t.Errorf("the record names %+v, where a removal pass went by %+v", by, before)
	}
	return by
}

func wantSender(t *testing.T, by attribution.Attribution, kind attribution.Kind, session string) {
	t.Helper()
	if by.Kind != kind || by.Session != session || by.Evidence == "" {
		t.Errorf("the record names %+v, want kind %s, session %q and the evidence", by, kind, session)
	}
}

// Each caller niwa dispatch is tested with.
func TestRetaskSender(t *testing.T) {
	for _, r := range callerRows() {
		t.Run(r.name, func(t *testing.T) {
			root := authorityRoot(t)
			r.become(t)
			kind, session := attribution.Person, ""
			switch {
			case r.agent:
				kind = attribution.Agent
				if r.env[config.CallerKeyEnv] == callerTestKey {
					session = callerSessionID
				}
			case r.above == unreadAbove:
				kind = attribution.Unknown
			}
			wantSender(t, sender(t, root), kind, session)
		})
	}
}

func TestRetaskSender_CodexThread(t *testing.T) {
	for name, above := range map[string]callerplace.AncestryVerdict{"everything read": noAgentAbove, "a process unread": unreadAbove} {
		for _, terminal := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, terminal %v", name, terminal), func(t *testing.T) {
				root := authorityRoot(t)
				callerRow{env: map[string]string{callerplace.CodexThreadEnv: "a-thread"}, above: above, terminal: terminal}.become(t)
				wantSender(t, sender(t, root), attribution.Agent, "")
			})
		}
	}
}

// A session with no caller key is named by its Claude Code session record.
func TestRetaskSender_SessionRecord(t *testing.T) {
	root := authorityRoot(t)
	keyedMapping(t, root, callerSessionID, installedInstance(t, root, "test-ws-keyless", ""), "")
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID: parentDispatchID, SessionID: callerSessionID, Agent: string(agent.AgentClaude),
		InstanceName: "test-ws-keyless", WrittenAt: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	callerRow{above: agentAbove}.become(t)
	stubBoundSessionRecord(t, 5, callerSessionID)
	wantSender(t, sender(t, root), attribution.Agent, callerSessionID)
}

// The first look at the processes above the caller decides the kind, whatever a
// later one finds.
func TestRetaskSender_TheFirstLookDecides(t *testing.T) {
	for name, tc := range map[string]struct {
		first callerplace.AncestryVerdict
		want  attribution.Kind
	}{
		"an agent":               {agentAbove, attribution.Agent},
		"one niwa couldn't read": {unreadAbove, attribution.Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			root := authorityRoot(t)
			callerRow{terminal: true}.become(t)
			looks := 0
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				if looks++; looks == 1 {
					return tc.first
				}
				return noAgentAbove
			}))
			wantSender(t, realRetaskPlace(root), tc.want, "")
		})
	}
}

// The small program that calls niwa with no terminal (caller_program_test.go)
// sends a message as the person, both while its starter waits for it and once
// its starter has ended. A job an agent session detached is such a caller when
// it kept none of the session's variables.
func TestCallerProgram_RetasksAsThePerson(t *testing.T) {
	runFromProgram(t, "TestCallerProgramHelper_Retask")
	runInBackground(t, "TestCallerProgramHelper_Retask")
}

func TestCallerProgramHelper_Retask(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_Retask")
	by := retaskAsCaller(t)
	wantSender(t, by, attribution.Person, "")
	requireAll(t, by.Evidence, "no controlling terminal", "asked by callerprogram")
}

// The same program from an agent session's environment sends it as that
// session, detached or not.
func TestCallerProgram_RetasksAsTheSession(t *testing.T) {
	session := []string{config.CallerKeyEnv + "=" + callerTestKey, "CLAUDECODE=1"}
	runFromProgram(t, "TestCallerProgramHelper_SessionRetask", session...)
	runInBackground(t, "TestCallerProgramHelper_SessionRetask", session...)
}

func TestCallerProgramHelper_SessionRetask(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_SessionRetask")
	wantSender(t, retaskAsCaller(t), attribution.Agent, callerSessionID)
}

// retaskAsCaller runs niwa retask with the caller read for real, checks that
// the record and the ledger hold the same time, as text, and returns who the
// record names.
func retaskAsCaller(t *testing.T) attribution.Attribution {
	t.Helper()
	rf := newRetaskFixture(t, stoppedWorker)
	keyedMapping(t, rf.root, callerSessionID, t.TempDir(), callerTestKey)
	prev := retaskPlace
	t.Cleanup(func() { retaskPlace = prev })
	retaskPlace = realRetaskPlace
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\n%s", err, stderr)
	}

	turns, err := workspace.RetaskTurnsPath(rf.root, resumeTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	state, err := workspace.SessionStatePath(rf.root, resumeTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	sent, entered := timesIn(t, turns, "turns"), timesIn(t, state, "ledger")
	if len(sent) != 1 || len(entered) != 1 || sent[0] != entered[0] {
		t.Errorf("the record is dated %q and the ledger entry %q, want the same time", sent, entered)
	}
	return rf.recordedTurn(t).By
}

// timesIn is the at of each item of the array member in the file at path, as
// it is written there.
func timesIn(t *testing.T, path, member string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var items []struct {
		At string `json:"at"`
	}
	if err := json.Unmarshal(doc[member], &items); err != nil {
		t.Fatal(err)
	}
	var at []string
	for _, i := range items {
		at = append(at, i.At)
	}
	return at
}
