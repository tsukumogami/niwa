package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// agentSID is the identified agent session the fixtures attribute changes to.
const agentSID = "d4444444-4444-4444-8444-444444444444"

var (
	agentAttribution  = attribution.Attribution{Kind: attribution.Agent, Session: agentSID, Evidence: "caller key"}
	personAttribution = attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent ancestor"}
)

// setAttributedMode is setMode with an attribution on the fact.
func setAttributedMode(value, setBy, via string, a attribution.Attribution) func(*SessionState) error {
	return func(st *SessionState) error {
		st.Mode = &ModeFact{Value: value, SetBy: setBy, Via: via, SetAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), Attribution: &a}
		return nil
	}
}

func readStateDoc(t *testing.T, root, sid string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(SessionStateDir(root), sid+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// A v2 file written from fixture facts: an agent's change in a turn a person
// typed, with the agent's attribution, and an outside-resume entry next to
// one of niwa's own. The commands that produce the via and the entry come
// later; the writers and the shape are here.
func TestSessionStateWritesV2FromFixtureFacts(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindRetask, at); err != nil {
		t.Fatal(err)
	}
	if err := AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindOutsideResume, at.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateSessionState(ctx, root, stateSID, "t", setAttributedMode("interactive", ModeSetByAgent, ModeViaInSessionTurn, agentAttribution)); err != nil {
		t.Fatal(err)
	}

	doc := readStateDoc(t, root, stateSID)
	if doc["schema"] != SessionStateSchemaV2 || doc["session_id"] != stateSID {
		t.Errorf("schema, session_id = %v, %v; want %s, %s", doc["schema"], doc["session_id"], SessionStateSchemaV2, stateSID)
	}
	mode, _ := doc["mode"].(map[string]any)
	if mode["value"] != "interactive" || mode["set_by"] != "agent" || mode["via"] != "in-session-turn" || mode["set_at"] != "2026-12-01T10:00:00Z" {
		t.Errorf("mode = %v", mode)
	}
	attr, _ := mode["attribution"].(map[string]any)
	if len(attr) != 3 || attr["kind"] != "agent" || attr["session"] != agentSID || attr["evidence"] != "caller key" {
		t.Errorf("mode.attribution = %v; want kind, session and evidence of the agent", attr)
	}
	ledger, _ := doc["ledger"].([]any)
	if len(ledger) != 2 {
		t.Fatalf("ledger = %v", ledger)
	}
	for i, want := range []string{"retask", "outside-resume"} {
		if e := ledger[i].(map[string]any); e["kind"] != want {
			t.Errorf("ledger[%d] = %v; want kind %s", i, e, want)
		}
	}

	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatalf("the v2 file written doesn't read: %v", err)
	}
	if st.Mode.Attribution == nil || *st.Mode.Attribution != agentAttribution || st.Mode.Unverified() {
		t.Errorf("mode read back = %+v", st.Mode)
	}
	// The release A fixture is the same shape.
	var fixture SessionState
	if err := json.Unmarshal([]byte(v2StateFile), &fixture); err != nil || checkSessionState(fixture, stateSID) != nil {
		t.Errorf("the release A fixture no longer reads: %v", err)
	}
}

// A file moves to v2 only when a fact needs a v2 field, each of the three
// alone does it, and a file that gains none stays v1.
func TestSessionStateMovesToV2OnlyForAV2Fact(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		write func(root string) error
		want  string
	}{
		"a ledger entry of niwa's": {func(root string) error {
			return AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindRetask, at)
		}, SessionStateSchema},
		"an agent's change with no via or attribution": {func(root string) error {
			_, err := UpdateSessionState(ctx, root, stateSID, "t", setMode("auto", ModeSetByAgent, ""))
			return err
		}, SessionStateSchema},
		"a person's change with no attribution": {func(root string) error {
			_, err := UpdateSessionState(ctx, root, stateSID, "t", setMode("interactive", ModeSetByPerson, ModeViaOutside))
			return err
		}, SessionStateSchema},
		"a checkpoint": {func(root string) error {
			return RefreshCheckpoint(ctx, root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
				return Checkpoint{ScannedSize: 1, At: at}, true
			})
		}, SessionStateSchema},
		"an attribution": {func(root string) error {
			_, err := UpdateSessionState(ctx, root, stateSID, "t", setAttributedMode("interactive", ModeSetByPerson, ModeViaOutside, personAttribution))
			return err
		}, SessionStateSchemaV2},
		"a via on an agent's change": {func(root string) error {
			_, err := UpdateSessionState(ctx, root, stateSID, "t", setMode("interactive", ModeSetByAgent, ModeViaInSessionTurn))
			return err
		}, SessionStateSchemaV2},
		"an outside-resume entry": {func(root string) error {
			return AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindOutsideResume, at)
		}, SessionStateSchemaV2},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			// A v1 file to start from, holding a ledger entry of niwa's.
			if err := AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindResume, at.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			if err := tc.write(root); err != nil {
				t.Fatal(err)
			}
			if got := readStateDoc(t, root, stateSID)["schema"]; got != tc.want {
				t.Errorf("schema = %v; want %s", got, tc.want)
			}
			if _, err := ReadSessionState(root, stateSID); err != nil {
				t.Errorf("the file written doesn't read: %v", err)
			}
		})
	}
}

// A v2 file is written again as v2 while it holds a v2 fact: a ledger
// append, a checkpoint and a move keep the attribution and the schema.
func TestSessionStateKeepsV2AcrossWrites(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	writeStateBytes(t, root, stateSID, []byte(v2StateFile), 0o600)
	if err := AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindRetask, at); err != nil {
		t.Fatal(err)
	}
	if err := RefreshCheckpoint(ctx, root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
		return Checkpoint{ScannedSize: 99, At: at}, true
	}); err != nil {
		t.Fatal(err)
	}
	moved := "e5555555-5555-4555-8555-555555555555"
	if err := MoveSessionState(ctx, root, stateSID, moved, "t"); err != nil {
		t.Fatal(err)
	}
	st, err := ReadSessionState(root, moved)
	if err != nil {
		t.Fatal(err)
	}
	if st.Schema != SessionStateSchemaV2 || st.Mode == nil || st.Mode.Attribution == nil || st.Mode.Attribution.Session != agentSID {
		t.Errorf("state after the writes = %+v", st)
	}
	if len(st.Ledger) != 4 || st.Checkpoint == nil || st.Checkpoint.ScannedSize != 99 {
		t.Errorf("ledger, checkpoint = %+v, %+v", st.Ledger, st.Checkpoint)
	}
}

// An attribution that can't stand in the record is never written: a kind
// other than set_by's, an unknown kind, a session on a person, a session
// that isn't one, no evidence. The file is left as it was.
func TestSessionStateRefusesABadAttribution(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		setBy string
		a     attribution.Attribution
	}{
		"agent attribution on a person's change":  {ModeSetByPerson, agentAttribution},
		"person attribution on an agent's change": {ModeSetByAgent, personAttribution},
		"unknown kind":               {ModeSetByAgent, attribution.Attribution{Kind: attribution.Unknown, Evidence: "no controlling terminal"}},
		"no kind":                    {ModeSetByAgent, attribution.Attribution{Evidence: "e"}},
		"session on a person":        {ModeSetByPerson, attribution.Attribution{Kind: attribution.Person, Session: agentSID, Evidence: "e"}},
		"session not an id":          {ModeSetByAgent, attribution.Attribution{Kind: attribution.Agent, Session: "../x", Evidence: "caller key"}},
		"no evidence":                {ModeSetByAgent, attribution.Attribution{Kind: attribution.Agent, Session: agentSID}},
		"evidence with a line break": {ModeSetByAgent, attribution.Attribution{Kind: attribution.Agent, Evidence: "a\nb"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			via := ModeViaOutside
			if tc.setBy == ModeSetByAgent {
				via = ""
			}
			if _, err := UpdateSessionState(ctx, root, stateSID, "t", setAttributedMode("interactive", tc.setBy, via, tc.a)); err == nil {
				t.Error("wrote the attribution")
			}
			if _, err := os.Stat(filepath.Join(SessionStateDir(root), stateSID+".json")); !os.IsNotExist(err) {
				t.Errorf("a file was written: %v", err)
			}
		})
	}
}

// A v1 file can't carry an attribution: it fails its strict read.
func TestReadSessionStateRefusesAnAttributionInAV1File(t *testing.T) {
	root := t.TempDir()
	data := `{"schema":"niwa.session-state/v1","session_id":"` + stateSID + `",
	  "mode":{"value":"interactive","set_by":"person","via":"outside","set_at":"2026-12-01T10:00:00Z",
	  "attribution":{"kind":"person","evidence":"controlling terminal, no agent ancestor"}}}`
	writeStateBytes(t, root, stateSID, []byte(data), 0o600)
	if _, err := ReadSessionState(root, stateSID); err == nil {
		t.Error("read a v1 file holding an attribution")
	}
}

// A person's change written before niwa placed callers has no attribution:
// it reads as a person's, marked unverified, in a v1 file and in a v2 file
// that carries it over. An attributed person's change and an agent's aren't.
func TestModeFactUnverified(t *testing.T) {
	legacy := `{"schema":"niwa.session-state/v1","session_id":"` + stateSID + `",
	  "mode":{"value":"interactive","set_by":"person","via":"outside","set_at":"2026-12-01T10:00:00Z"}}`
	carried := `{"schema":"niwa.session-state/v2","session_id":"` + stateSID + `",
	  "mode":{"value":"interactive","set_by":"person","via":"in-session-turn","set_at":"2026-12-01T10:00:00Z"},
	  "ledger":[{"at":"2026-12-01T11:00:00Z","kind":"outside-resume"}]}`
	for name, data := range map[string]string{"v1": legacy, "v2 carrying it over": carried} {
		root := t.TempDir()
		writeStateBytes(t, root, stateSID, []byte(data), 0o600)
		st, err := ReadSessionState(root, stateSID)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if st.Mode.SetBy != ModeSetByPerson || !st.Mode.Unverified() {
			t.Errorf("%s: mode = %+v; want a person's, unverified", name, st.Mode)
		}
	}
	for _, m := range []ModeFact{
		{SetBy: ModeSetByPerson, Attribution: &personAttribution},
		{SetBy: ModeSetByAgent},
		{SetBy: ModeSetByAgent, Attribution: &agentAttribution},
	} {
		if m.Unverified() {
			t.Errorf("%+v reads unverified", m)
		}
	}
}
