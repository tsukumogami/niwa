package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const attrAgentSession = "d4444444-4444-4444-8444-444444444444"

var (
	attrAgent  = attribution.Attribution{Kind: attribution.Agent, Session: attrAgentSession, Evidence: "caller key"}
	attrPerson = attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent ancestor"}
)

// writeStateFile writes data as the fixture session's state file.
func (f *modeFixture) writeStateFile(t *testing.T, data string) {
	t.Helper()
	path, err := workspace.SessionStatePath(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// An agent's mode in a v2 file shows its attribution in the facts document,
// names the agent session in the text, and gives the removal rule the keep
// line "mode interactive, set by agent <id>".
func TestSessionFactsShowAnAgentsAttribution(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.writeStateFile(t, `{"schema":"niwa.session-state/v2","session_id":"`+modeTestSession+`",
	  "mode":{"value":"interactive","set_by":"agent","via":"in-session-turn","set_at":"2026-12-01T10:00:00Z",
	  "attribution":{"kind":"agent","session":"`+attrAgentSession+`","evidence":"caller key"}}}`)
	doc, raw := f.facts(t, modeTestSession)
	if doc.Mode.Attribution == nil || *doc.Mode.Attribution != attrAgent || doc.Mode.Unverified {
		t.Errorf("mode = %+v", doc.Mode)
	}
	if !strings.Contains(string(raw["mode"]), `"attribution":{"kind":"agent","session":"`+attrAgentSession+`","evidence":"caller key"}`) {
		t.Errorf("mode = %s", raw["mode"])
	}
	out, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "mode:     interactive, set by agent "+attrAgentSession+" (in-session-turn) at ") {
		t.Errorf("text = %q", out)
	}
	keeps := sessionKeepsFor(doc.Mode, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	if want := "mode interactive, set by agent " + attrAgentSession + ";"; len(keeps) != 1 || !strings.Contains(keeps[0], want) {
		t.Errorf("keeps = %q; want one with %q", keeps, want)
	}
}

// A person's mode written before the upgrade (a v1 fact with no attribution)
// reads as a person's, marked unverified in the document, the text and the
// removal rule's keep line.
func TestSessionFactsMarkALegacyPersonFactUnverified(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.writeStateFile(t, `{"schema":"niwa.session-state/v1","session_id":"`+modeTestSession+`",
	  "mode":{"value":"interactive","set_by":"person","via":"outside","set_at":"2026-12-01T10:00:00Z"}}`)
	doc, raw := f.facts(t, modeTestSession)
	if doc.Mode.SetBy != "person" || !doc.Mode.Unverified || doc.Mode.Attribution != nil {
		t.Errorf("mode = %+v", doc.Mode)
	}
	if !strings.Contains(string(raw["mode"]), `"unverified":true`) {
		t.Errorf("mode = %s", raw["mode"])
	}
	keeps := sessionKeepsFor(doc.Mode, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	if want := "mode interactive, set by person, unverified;"; len(keeps) != 1 || !strings.Contains(keeps[0], want) {
		t.Errorf("keeps = %q; want one with %q", keeps, want)
	}

	// A person's fact that carries an attribution isn't unverified.
	g := newModeFixture(t, "auto")
	g.writeStateFile(t, `{"schema":"niwa.session-state/v2","session_id":"`+modeTestSession+`",
	  "mode":{"value":"interactive","set_by":"person","via":"outside","set_at":"2026-12-01T10:00:00Z",
	  "attribution":{"kind":"person","evidence":"controlling terminal, no agent ancestor"}}}`)
	if doc, _ := g.facts(t, modeTestSession); doc.Mode.Unverified || doc.Mode.Attribution == nil || *doc.Mode.Attribution != attrPerson {
		t.Errorf("mode = %+v", doc.Mode)
	}
}

// sessionKeepsFor is the evidence of the removal rule's keeps for one
// session whose mode fact is m.
func sessionKeepsFor(m clidoc.ModeFact, now time.Time) []string {
	var out []string
	for _, c := range removal.SessionKeeps([]removal.SessionFacts{{ID: modeTestSession, Mode: removalpass.RemovalMode(m)}}, now) {
		out = append(out, c.Evidence)
	}
	return out
}

// The dispatch mode carries the launch record's caller attribution.
func TestSessionFactsShowTheDispatchersAttribution(t *testing.T) {
	f := newModeFixture(t, "interactive")
	rec, err := workspace.ReadLaunchRecord(f.root, modeTestDispatch)
	if err != nil {
		t.Fatal(err)
	}
	rec.Attribution = &attrPerson
	if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	doc, _ := f.facts(t, modeTestSession)
	if doc.Mode.SetBy != "dispatch" || doc.Mode.Attribution == nil || *doc.Mode.Attribution != attrPerson || doc.Mode.Unverified {
		t.Errorf("mode = %+v", doc.Mode)
	}
}

// The hold's attribution shows on the facts document's wait.
func TestSessionFactsShowTheHoldsAttribution(t *testing.T) {
	f := newModeFixture(t, "auto")
	if _, err := workspace.WriteHoldBy(f.root, modeTestSession, "needs a decision", &attrAgent); err != nil {
		t.Fatal(err)
	}
	doc, raw := f.facts(t, modeTestSession)
	if doc.Wait == nil || doc.Wait.Attribution == nil || *doc.Wait.Attribution != attrAgent {
		t.Errorf("wait = %+v", doc.Wait)
	}
	if !strings.Contains(string(raw["wait"]), `"attribution":{"kind":"agent"`) {
		t.Errorf("wait = %s", raw["wait"])
	}
}

// niwa.mode/v1 carries the attribution and the unverified mark of the mode
// in force.
func TestModeDocCarriesTheAttribution(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.writeStateFile(t, `{"schema":"niwa.session-state/v2","session_id":"`+modeTestSession+`",
	  "mode":{"value":"interactive","set_by":"agent","set_at":"2026-12-01T10:00:00Z",
	  "attribution":{"kind":"agent","session":"`+attrAgentSession+`","evidence":"caller key"}}}`)
	out, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"attribution":{"kind":"agent","session":"`+attrAgentSession+`","evidence":"caller key"}`) || strings.Contains(out, "unverified") {
		t.Errorf("doc = %s", out)
	}

	// A person's change recorded before niwa placed callers reads as a
	// person's, unverified.
	g := newModeFixture(t, "auto")
	g.writeStateFile(t, `{"schema":"niwa.session-state/v1","session_id":"`+modeTestSession+`",
	  "mode":{"value":"interactive","set_by":"person","via":"outside","set_at":"2026-12-01T10:00:00Z"}}`)
	out, err = g.set(t, "interactive", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["set_by"] != "person" || doc["unverified"] != true || doc["attribution"] != nil {
		t.Errorf("doc = %s", out)
	}

	// A person's change now carries the person's placement.
	h := newModeFixture(t, "auto")
	out, err = h.set(t, "interactive", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"attribution":{"kind":"person"`) || strings.Contains(out, "unverified") {
		t.Errorf("doc = %s", out)
	}
}

// Dispatch records whose act it is in the launch record: a person's as
// WhoseAct gave it, and an agent's as dispatch places it, which can name the
// session. One that can't stand in a record is recorded as unknown with a
// fixed phrase.
func TestLaunchRecordAttributionIsWhoseActItWas(t *testing.T) {
	old := dispatchPlace
	t.Cleanup(func() { dispatchPlace = old })
	root := t.TempDir()
	placed := attribution.Attribution{Kind: attribution.Unknown, Evidence: "no controlling terminal"}
	dispatchPlace = func(string, func() ([]workspace.SessionMapping, error)) attribution.Attribution { return placed }
	recorded := func(a attribution.Attribution) *attribution.Attribution {
		return launchRecordAttribution(placedAct(&dispatchRecords{root: root}, a, ""))
	}
	unidentified := attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}
	for _, a := range []attribution.Attribution{attrPerson, {Kind: attribution.Person, Evidence: "no controlling terminal, no agent detected; asked by cron"}, unidentified} {
		if got := recorded(a); got == nil || *got != a {
			t.Errorf("attribution = %+v; want %+v", got, a)
		}
	}
	placed = attrAgent
	if got := recorded(unidentified); got == nil || *got != attrAgent {
		t.Errorf("attribution = %+v; want the session dispatch placed, %+v", got, attrAgent)
	}
	placed = attribution.Attribution{Kind: attribution.Unknown, Evidence: "no controlling terminal"}
	unrecordable := attribution.Attribution{Kind: attribution.Unknown, Evidence: "placement could not be recorded"}
	for name, bad := range map[string]attribution.Attribution{
		"session not a session id":   {Kind: attribution.Agent, Session: "not-a-session", Evidence: "caller key"},
		"evidence with a line break": {Kind: attribution.Agent, Evidence: "ancestor\nis claude"},
		"no kind":                    {Evidence: "caller key"},
	} {
		got := recorded(bad)
		if got == nil || *got != unrecordable {
			t.Errorf("%s: attribution = %+v; want %+v", name, got, unrecordable)
			continue
		}
		if err := got.Check(workspace.ValidSessionID); err != nil {
			t.Errorf("%s: the recorded attribution fails its own check: %v", name, err)
		}
	}

	// The fallback reaches the launch record and reads back.
	f := newModeFixture(t, "interactive")
	rec, err := workspace.ReadLaunchRecord(f.root, modeTestDispatch)
	if err != nil {
		t.Fatal(err)
	}
	rec.Attribution = recorded(attribution.Attribution{Kind: attribution.Person})
	if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	if back, err := workspace.ReadLaunchRecordStrict(f.root, modeTestDispatch); err != nil || back.Attribution == nil || *back.Attribution != unrecordable {
		t.Errorf("record = %+v, %v", back.Attribution, err)
	}
}

// niwa.retire/v1 carries the mark's attribution, and leaves it out when the
// mark has none.
func TestRetireDocCarriesTheMarksAttribution(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	if err := clidoc.Encode(&buf, retireDocument(clidoc.Session{}, retireResult{Removed: true, MarkedBy: &attrAgent}, now)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"attribution":{"kind":"agent","session":"`+attrAgentSession+`","evidence":"caller key"}`) {
		t.Errorf("doc = %s", buf.String())
	}
	buf.Reset()
	if err := clidoc.Encode(&buf, retireDocument(clidoc.Session{}, retireResult{Removed: true}, now)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "attribution") {
		t.Errorf("doc = %s", buf.String())
	}
}
