package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The coordinator the placement tests put above the fixture's worker.
const (
	retireCoordSession  = "c0c0c0c0-c0c0-4c0c-8c0c-c0c0c0c0c0c0"
	retireCoordDispatch = "d0d0d0d0-d0d0-4d0d-8d0d-d0d0d0d0d0d0"
)

// retireCoordKey is the coordinator's caller key, as dispatch would mint it.
var retireCoordKey = strings.Repeat("ab", 32)

// asCoordinator makes the fixture's worker a session the coordinator
// dispatched, linked by a lineage entry whose parent dispatch has source,
// gives the coordinator its own instance, and places the caller for real as
// the process holding the coordinator's caller key. It returns the
// coordinator's instance.
func (f retireFixture) asCoordinator(t *testing.T, source string) string {
	t.Helper()
	coordInst := makeReapInstance(t, f.root, "test-ws-coord")
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID:       retireCoordSession,
		InstanceName:    filepath.Base(coordInst),
		InstancePath:    coordInst,
		Ephemeral:       true,
		Origin:          workspace.MappingOriginDispatch,
		DispatchID:      retireCoordDispatch,
		CallerKeySHA256: callerplace.KeyHash(retireCoordKey),
	}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.CreateLineageEntry(f.root, lineage.Entry{
		DispatchID:     markedDispatchID,
		Instance:       filepath.Base(f.inst),
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-12-14T12:00:00Z",
		SessionID:      passSessionID,
		ParentSession:  lineage.Link{ID: retireCoordSession, Source: source},
		ParentDispatch: lineage.Link{ID: retireCoordDispatch, Source: source},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
	// The key is set only inside this test process, as dispatch sets it in a
	// worker's environment.
	t.Setenv(config.CallerKeyEnv, retireCoordKey)
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "ancestor 4211 is claude"}
	}))
	retirePlace = func(root string) attribution.Attribution { return callerplace.Place(root) }
	// The coordinator runs from its own instance, under a claude process
	// whose working directory is there too.
	guardGetwd = func() (string, error) { return coordInst, nil }
	guardParentPID = func() int { return 700 }
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{
			{PID: 700, PPID: 701, Cwd: coordInst},
			{PID: 701, PPID: 1, Cwd: filepath.Join(coordInst, "tools")},
		}}
	}
	return coordInst
}

var coordAttribution = attribution.Attribution{Kind: attribution.Agent, Session: retireCoordSession, Evidence: callerplace.EvidenceCallerKey}

// A coordinator retires its stopped worker from its own instance, which
// isn't the target, and retire --json carries the coordinator's attribution.
func TestRetire_ACoordinatorRetiresItsStoppedWorker(t *testing.T) {
	for _, source := range []string{linksource.Keyed, linksource.Observed} {
		t.Run(source, func(t *testing.T) {
			f := newRetireFixture(t, true)
			f.asCoordinator(t, source)
			out, _, err := f.run(t, "--json", "test-ws-pass")
			if err != nil {
				t.Fatalf("retire: %v\n%s", err, out)
			}
			var doc retireDoc
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("output %q: %v", out, err)
			}
			if !doc.Removed {
				t.Fatalf("document %+v; want the worker's instance removed", doc)
			}
			if doc.Attribution == nil || *doc.Attribution != coordAttribution {
				t.Fatalf("attribution %+v; want the coordinator's %+v", doc.Attribution, coordAttribution)
			}
		})
	}
}

// A kept worker keeps the mark, which records the coordinator, and the kept
// line and the --json document name who marked it.
func TestRetire_AKeptUnitNamesWhoMarkedIt(t *testing.T) {
	f := newRetireFixture(t, false)
	f.asCoordinator(t, linksource.Keyed)
	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	want := "niwa: retired test-ws-pass (marked by agent " + retireCoordSession + "); kept by records: "
	if !strings.HasPrefix(out, want) {
		t.Fatalf("output %q; want it to start %q", out, want)
	}
	st := f.mark()
	if st.Kind != removal.MarkValid || st.Mark.Attribution == nil || *st.Mark.Attribution != coordAttribution {
		t.Fatalf("mark %+v; want a valid mark recording %+v", st, coordAttribution)
	}

	out, _, err = f.run(t, "--json", "test-ws-pass")
	if err != nil {
		t.Fatalf("retire --json: %v", err)
	}
	var doc retireDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if doc.Removed || doc.Attribution == nil || *doc.Attribution != coordAttribution {
		t.Fatalf("document %+v; want a kept unit marked by %+v", doc, coordAttribution)
	}
}

// A person's mark says so in the kept line and the document.
func TestRetire_APersonsKeptUnitNamesThePerson(t *testing.T) {
	f := newRetireFixture(t, false)
	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if want := "niwa: retired test-ws-pass (marked by a person); kept by records: "; !strings.HasPrefix(out, want) {
		t.Fatalf("output %q; want it to start %q", out, want)
	}
	if st := f.mark(); st.Mark == nil || st.Mark.Attribution == nil || *st.Mark.Attribution != testPerson {
		t.Fatalf("mark %+v; want it to record the person", st)
	}
}

// A link the dispatcher only claimed grants nothing: the worker isn't in the
// coordinator's subtree, so the coordinator is refused. The worker has no
// verified dispatcher, and the coordinator may be the session that
// dispatched it, so the refusal sends it to a person and never names "the
// session that dispatched it" as who runs the command.
func TestRetire_AnAgentOutsideTheSubtreeIsRefused(t *testing.T) {
	for _, source := range []string{linksource.Handed, linksource.Mapped, linksource.Unverified} {
		t.Run(source, func(t *testing.T) {
			f := newRetireFixture(t, true)
			f.asCoordinator(t, source)
			doc, _ := f.refusal(t, "test-ws-pass")
			if doc.Reason != clidoc.ReasonSessionContext || !strings.Contains(doc.Detail, outsideSubtreeNoDispatcher+"a person runs niwa retire test-ws-pass") {
				t.Fatalf("refusal %+v; want session-context sending niwa retire to a person", doc)
			}
			if strings.Contains(doc.Detail, "the session that dispatched it") {
				t.Fatalf("refusal %q names the session that dispatched it, which may be the caller", doc.Detail)
			}
			f.unmarked(t)
		})
	}
}

// withoutAgentVariables removes, for this test only, the caller key and every
// variable that marks a launchable agent's session, so a run from inside an
// agent session doesn't place the caller from its own environment. Place reads
// a variable that is set at all, so each is unset, not blanked; t.Setenv first
// so the cleanup puts back whatever was there.
func withoutAgentVariables(t *testing.T) {
	t.Helper()
	names := []string{config.CallerKeyEnv, callerplace.CodexThreadEnv}
	for _, ag := range agent.All() {
		spec, ok := agentplan.For(ag).LaunchSpec()
		if !ok {
			continue
		}
		l := spec.Lineage
		names = append(names, l.ParentSessionEnv, l.SessionRecordEnv)
		names = append(names, l.SessionMarkerEnv...)
	}
	for _, n := range names {
		if n == "" {
			continue
		}
		t.Setenv(n, "")
		os.Unsetenv(n)
	}
}

// With its identity variables gone, an agent's own process tree still
// places it as an agent, never a person: retire refuses and writes no mark.
func TestRetire_AnAgentTreeWithItsVariablesGoneIsNotAPerson(t *testing.T) {
	f := newRetireFixture(t, true)
	withoutAgentVariables(t)
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "ancestor 4211 is claude"}
	}))
	// A terminal doesn't make it a person either.
	prev := retirePlace
	t.Cleanup(func() { retirePlace = prev })
	retirePlace = func(root string) attribution.Attribution { return callerplace.Place(root) }
	withTerminal("abcd2345\n")
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonUnboundSession {
		t.Fatalf("refusal %+v; want unbound-session for an agent niwa can't identify", doc)
	}
	f.unmarked(t)
}

// Each caller that isn't a person or an identified agent over the target is
// refused before anything is written, with a text that names the niwa command
// that retires it and who can run it.
func TestRetire_CallersThatMayNotRetire(t *testing.T) {
	for _, tc := range []struct {
		name  string
		place attribution.Attribution
		want  string
	}{
		{"unknown", attribution.Attribution{Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal}, clidoc.ReasonCallerUnplaced},
		{"unidentified agent", attribution.Attribution{Kind: attribution.Agent, Evidence: callerplace.EvidenceUnmatchedKey}, clidoc.ReasonUnboundSession},
		{"identified agent with no subtree", attribution.Attribution{Kind: attribution.Agent, Session: retireCoordSession, Evidence: callerplace.EvidenceCallerKey}, clidoc.ReasonSessionContext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetireFixture(t, true)
			retirePlace = func(string) attribution.Attribution { return tc.place }
			doc, _ := f.refusal(t, "test-ws-pass")
			named := tc.place.Evidence
			if tc.place.Session != "" {
				named = tc.place.Session
			}
			if doc.Reason != tc.want || !strings.Contains(doc.Detail, "niwa retire test-ws-pass") || !strings.Contains(doc.Detail, named) {
				t.Fatalf("refusal %+v; want %s naming the evidence and the niwa command that retires it", doc, tc.want)
			}
			// A manager dispatched before caller keys can't be dispatched
			// again mid-lane, so the refusal doesn't send it there.
			if strings.Contains(doc.Detail, "dispatch the session again") || strings.Contains(doc.Detail, "ask a person to retire") {
				t.Errorf("refusal %q stops at asking a person or at a new dispatch", doc.Detail)
			}
			f.unmarked(t)
		})
	}
}

// An agent niwa can't place is told why no niwa command is left to it: a
// manager dispatched before caller keys is placed by the records its dispatch
// wrote and retires its own workers, this caller matched none, and niwa stop
// and niwa cleanup refuse it too. So the refusal never sends it to a command
// that refuses it in turn.
func TestRetire_AnUnplacedAgentIsToldWhyOnlyAPersonIsLeft(t *testing.T) {
	f := newRetireFixture(t, true)
	retirePlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}
	}
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonUnboundSession {
		t.Errorf("refusal %+v; want unbound-session for an agent niwa can't identify", doc)
	}
	assertUnplacedAgentRefusalExplains(t, doc.Detail)
	f.unmarked(t)
}

// assertUnplacedAgentRefusalExplains checks the refusal of an agent niwa
// can't place names the record route a dispatched manager has and says every
// teardown verb refuses this caller.
func assertUnplacedAgentRefusalExplains(t *testing.T, detail string) {
	t.Helper()
	for _, want := range []string{
		"a manager niwa dispatched before caller keys is placed by its dispatch records",
		"niwa stop, niwa cleanup and niwa retire each refuse an agent session niwa can't place",
	} {
		if !strings.Contains(detail, want) {
			t.Errorf("refusal %q doesn't say %q", detail, want)
		}
	}
}

// An identified agent holding a pseudo-terminal can't override the over
// command's answer: it is refused before any code is asked for, even over its
// own worker.
func TestRetire_AnAgentCantOverrideEvenWithATerminal(t *testing.T) {
	f := newRetireFixture(t, true)
	f.asCoordinator(t, linksource.Keyed)
	f.notOver(t)
	tty := withTerminal("abcd2345\n")
	doc, _ := f.refusal(t, "--override-not-over", "test-ws-pass")
	if doc.Reason != clidoc.ReasonSessionContext || !strings.Contains(doc.Detail, "person's decision") {
		t.Fatalf("refusal %+v; want session-context saying only a person may override", doc)
	}
	if shown := tty.shown.String(); shown != "" {
		t.Errorf("the terminal showed %q; want no code asked for", shown)
	}
	f.unmarked(t)

	// Without the override, the agent's worker is still kept from it by the
	// not-over answer, as a person's would be.
	doc, _ = f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonNotOver {
		t.Fatalf("refusal %+v; want not-over", doc)
	}
}

// A caller niwa can't place can't override either: it is refused before the
// override, and no code is asked for.
func TestRetire_AnUnplacedCallerCantOverride(t *testing.T) {
	f := newRetireFixture(t, true)
	f.notOver(t)
	retirePlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Unknown, Evidence: "ancestor 812 can't be read"}
	}
	tty := withTerminal("abcd2345\n")
	doc, _ := f.refusal(t, "--override-not-over", "test-ws-pass")
	if doc.Reason != clidoc.ReasonCallerUnplaced {
		t.Fatalf("refusal %+v; want caller-unplaced", doc)
	}
	if shown := tty.shown.String(); shown != "" {
		t.Errorf("the terminal showed %q; want no code asked for", shown)
	}
	f.unmarked(t)
}
