package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// v2StateFile is a session-state file as a later niwa writes it: an agent's
// mode change made in a turn a person typed, with an attribution, and a
// ledger holding an outside-resume entry next to niwa's own kinds.
const v2StateFile = `{
  "schema": "niwa.session-state/v2",
  "session_id": "c3333333-3333-4333-8333-333333333333",
  "mode": {
    "value": "interactive",
    "set_by": "agent",
    "via": "in-session-turn",
    "set_at": "2026-12-01T10:00:00Z",
    "attribution": {
      "kind": "agent",
      "session": "d4444444-4444-4444-8444-444444444444",
      "evidence": "caller key"
    }
  },
  "ledger": [
    {"at": "2026-12-01T09:00:00Z", "kind": "retask"},
    {"at": "2026-12-01T09:30:00Z", "kind": "outside-resume"},
    {"at": "2026-12-01T09:45:00Z", "kind": "observe", "by": {"watcher": "w"}}
  ],
  "checkpoint": {"scanned_size": 10, "at": "2026-12-01T09:50:00Z"}
}
`

func TestReadSessionStateReadsV2(t *testing.T) {
	root := t.TempDir()
	writeStateBytes(t, root, stateSID, []byte(v2StateFile), 0o600)
	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatalf("read a v2 file: %v", err)
	}
	if st.Schema != SessionStateSchemaV2 {
		t.Errorf("schema = %q", st.Schema)
	}
	if st.Mode == nil || st.Mode.Value != "interactive" || st.Mode.SetBy != ModeSetByAgent || st.Mode.Via != ModeViaInSessionTurn {
		t.Errorf("mode = %+v; want the agent's interactive mode, via in-session-turn", st.Mode)
	}
	var kinds []string
	for _, e := range st.Ledger {
		kinds = append(kinds, e.Kind)
	}
	if got := strings.Join(kinds, ","); got != "retask,outside-resume,observe" {
		t.Errorf("ledger kinds = %s", got)
	}
	if st.Checkpoint == nil || st.Checkpoint.ScannedSize != 10 {
		t.Errorf("checkpoint = %+v", st.Checkpoint)
	}
}

func TestReadSessionStateReadsAV2PersonModeWithAnAttribution(t *testing.T) {
	root := t.TempDir()
	data := `{"schema":"niwa.session-state/v2","session_id":"` + stateSID + `",
	  "mode":{"value":"interactive","set_by":"person","via":"outside","set_at":"2026-12-01T10:00:00Z",
	  "attribution":{"kind":"person","evidence":"controlling terminal, no agent ancestor"}}}`
	writeStateBytes(t, root, stateSID, []byte(data), 0o600)
	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode == nil || st.Mode.Value != "interactive" || st.Mode.SetBy != ModeSetByPerson {
		t.Errorf("mode = %+v", st.Mode)
	}
}

// A v1 file is held to v1: the fields only v2 allows don't read in it.
func TestReadSessionStateRefusesV2FieldsInAV1File(t *testing.T) {
	for name, data := range map[string]string{
		"agent via": `{"schema":"niwa.session-state/v1","session_id":"` + stateSID + `",
		  "mode":{"value":"interactive","set_by":"agent","via":"in-session-turn","set_at":"2026-12-01T10:00:00Z"}}`,
		"outside-resume": `{"schema":"niwa.session-state/v1","session_id":"` + stateSID + `",
		  "ledger":[{"at":"2026-12-01T09:30:00Z","kind":"outside-resume"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeStateBytes(t, root, stateSID, []byte(data), 0o600)
			if _, err := ReadSessionState(root, stateSID); err == nil {
				t.Error("read a v1 file holding a v2 field")
			}
		})
	}
}

func TestReadSessionStateRefusesASchemaItDoesntKnow(t *testing.T) {
	root := t.TempDir()
	writeStateBytes(t, root, stateSID, []byte(`{"schema":"niwa.session-state/v3","session_id":"`+stateSID+`"}`), 0o600)
	if _, err := ReadSessionState(root, stateSID); err == nil {
		t.Error("read a v3 file")
	}
}

// Every write against a file of a newer schema is refused, names the
// schema, and leaves the file byte for byte, with nothing set aside. v3 here
// is a shape this niwa can't even parse.
func TestSessionStateWritesRefuseANewerSchema(t *testing.T) {
	files := map[string]string{
		"niwa.session-state/v2": v2StateFile,
		"niwa.session-state/v3": `{"schema":"niwa.session-state/v3","session_id":"` + stateSID + `","ledger":{"entries":[]}}`,
	}
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()
	writes := map[string]func(root string) (*bool, error){
		"retask": func(root string) (*bool, error) {
			return nil, AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindRetask, at)
		},
		"resume": func(root string) (*bool, error) {
			return nil, AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindResume, at)
		},
		"watch": func(root string) (*bool, error) {
			return nil, AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindWatchContinue, at)
		},
		"observer": func(root string) (*bool, error) {
			return nil, AppendSessionLedgerBy(ctx, root, stateSID, "t", LedgerKindObserve, at, &LedgerActor{Watcher: "w"})
		},
		"mode set": func(root string) (*bool, error) {
			called := false
			_, err := UpdateSessionState(ctx, root, stateSID, "t", func(st *SessionState) error {
				called = true
				return setMode("auto", ModeSetByPerson, ModeViaOutside)(st)
			})
			return &called, err
		},
		"no change": func(root string) (*bool, error) {
			called := false
			_, err := UpdateSessionState(ctx, root, stateSID, "t", func(*SessionState) error {
				called = true
				return ErrSessionStateNoChange
			})
			return &called, err
		},
		"checkpoint": func(root string) (*bool, error) {
			called := false
			err := RefreshCheckpoint(ctx, root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
				called = true
				return Checkpoint{ScannedSize: 99, At: at}, true
			})
			return &called, err
		},
		"move": func(root string) (*bool, error) {
			return nil, MoveSessionState(ctx, root, stateSID, "d4444444-4444-4444-8444-444444444444", "t")
		},
	}
	for schema, data := range files {
		for name, write := range writes {
			t.Run(schema+"/"+name, func(t *testing.T) {
				root := t.TempDir()
				path := writeStateBytes(t, root, stateSID, []byte(data), 0o600)
				called, err := write(root)
				if !errors.Is(err, ErrSessionStateNewer) {
					t.Fatalf("err = %v; want ErrSessionStateNewer", err)
				}
				if !strings.Contains(err.Error(), schema) {
					t.Errorf("err = %q; want it to name %s", err, schema)
				}
				if called != nil && *called {
					t.Error("the write's callback ran against a newer file")
				}
				after, rerr := os.ReadFile(path)
				if rerr != nil || !bytes.Equal(after, []byte(data)) {
					t.Errorf("the file changed: %q, %v", after, rerr)
				}
				entries, _ := os.ReadDir(SessionStateDir(root))
				for _, e := range entries {
					if e.Name() != stateSID+".json" && !strings.HasSuffix(e.Name(), ".lock") {
						t.Errorf("the write left %s behind", e.Name())
					}
				}
			})
		}
	}
}

// A file of an older or unknown schema still fails its strict read and is
// set aside as before; only a newer one is left alone.
func TestUpdateSessionStateStillSetsAsideASchemaThatIsntNewer(t *testing.T) {
	for _, schema := range []string{"niwa.session-state/v0", "niwa.session-state/v01", "something/v9", ""} {
		root := t.TempDir()
		path := writeStateBytes(t, root, stateSID, []byte(`{"schema":"`+schema+`","session_id":"`+stateSID+`"}`), 0o600)
		if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindRetask, time.Now()); err != nil {
			t.Fatalf("%q: %v", schema, err)
		}
		if _, err := os.Stat(path + ".unreadable"); err != nil {
			t.Errorf("%q: not set aside: %v", schema, err)
		}
	}
}

// Every write produces a v1 file with no v2 field in it, and a write that
// tries to add one is refused.
func TestSessionStateWritesStayV1(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for i, kind := range []string{LedgerKindRetask, LedgerKindResume, LedgerKindWatchContinue, LedgerKindObserve} {
		if err := AppendSessionLedgerBy(ctx, root, stateSID, "t", kind, at.Add(time.Duration(i)*time.Minute), &LedgerActor{Watcher: "w"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range [][2]string{{ModeSetByAgent, ""}, {ModeSetByPerson, ModeViaInSessionTurn}, {ModeSetByPerson, ModeViaOutside}} {
		if _, err := UpdateSessionState(ctx, root, stateSID, "t", setMode("interactive", m[0], m[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := RefreshCheckpoint(ctx, root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
		return Checkpoint{ScannedSize: 5, At: at}, true
	}); err != nil {
		t.Fatal(err)
	}
	moved := "d4444444-4444-4444-8444-444444444444"
	if err := MoveSessionState(ctx, root, stateSID, moved, "t"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(SessionStateDir(root), moved+".json"))
	if err != nil {
		t.Fatal(err)
	}
	assertNoV2Field(t, data)

	// What only v2 holds can't be written.
	if err := AppendSessionLedger(ctx, root, moved, "t", LedgerKindOutsideResume, at); err == nil {
		t.Error("appended an outside-resume entry")
	}
	if _, err := UpdateSessionState(ctx, root, moved, "t", setMode("interactive", ModeSetByAgent, ModeViaInSessionTurn)); err == nil {
		t.Error("wrote an agent's change with a via")
	}
	after, _ := os.ReadFile(filepath.Join(SessionStateDir(root), moved+".json"))
	if !bytes.Equal(data, after) {
		t.Error("a refused v2 field changed the file")
	}
}

// assertNoV2Field fails unless data is a v1 file holding none of v2's fields:
// an attribution, a via on an agent's change, an outside-resume entry.
func assertNoV2Field(t *testing.T, data []byte) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["schema"] != SessionStateSchema {
		t.Errorf("schema = %v; want %s", doc["schema"], SessionStateSchema)
	}
	if bytes.Contains(data, []byte(`"attribution"`)) {
		t.Errorf("the file holds an attribution: %s", data)
	}
	if mode, ok := doc["mode"].(map[string]any); ok && mode["set_by"] == ModeSetByAgent && mode["via"] != nil {
		t.Errorf("the file holds a via on an agent's change: %s", data)
	}
	ledger, _ := doc["ledger"].([]any)
	if len(ledger) == 0 {
		t.Error("the file has no ledger")
	}
	for _, e := range ledger {
		if e.(map[string]any)["kind"] == LedgerKindOutsideResume {
			t.Errorf("the file holds an outside-resume entry: %s", data)
		}
	}
}

func TestSessionStateSchemaVersion(t *testing.T) {
	for schema, want := range map[string]int{
		"niwa.session-state/v1":  1,
		"niwa.session-state/v2":  2,
		"niwa.session-state/v12": 12,
		"niwa.session-state/v0":  -1,
		"niwa.session-state/v01": -1,
		"niwa.session-state/v":   -1,
		"niwa.session-state/v2x": -1,
		"niwa.hold/v2":           -1,
		"":                       -1,
	} {
		n, ok := sessionStateSchemaVersion(schema)
		if (want < 0 && ok) || (want >= 0 && (!ok || n != want)) {
			t.Errorf("%q = %d, %v; want %d", schema, n, ok, want)
		}
	}
	if newerSessionStateSchema(SessionStateSchema) || !newerSessionStateSchema(SessionStateSchemaV2) {
		t.Error("newer: v1 must not be newer, v2 must be")
	}
}

// A file cut short holds a v2 schema string, but its schema can't be read
// from it, so it is damaged rather than newer: it is set aside as before.
func TestUpdateSessionStateSetsAsideATruncatedV2File(t *testing.T) {
	root := t.TempDir()
	data := []byte(v2StateFile[:len(v2StateFile)/2])
	if !bytes.Contains(data, []byte(`"schema": "niwa.session-state/v2"`)) {
		t.Fatal("the cut file lost its schema string")
	}
	path := writeStateBytes(t, root, stateSID, data, 0o600)
	if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindRetask, time.Now()); err != nil {
		t.Fatalf("append: %v", err)
	}
	if kept, err := os.ReadFile(path + ".unreadable"); err != nil || !bytes.Equal(kept, data) {
		t.Errorf("set-aside file = %q, %v; want the cut bytes", kept, err)
	}
	if st, err := ReadSessionState(root, stateSID); err != nil || st.Schema != SessionStateSchema {
		t.Errorf("state = %+v, %v; want a fresh v1 state", st, err)
	}
}

// A v2 file that fails v2's own strict read is still a newer niwa's file:
// every write refuses it and leaves it byte for byte, never set aside.
func TestSessionStateWritesRefuseAV2FileThatFailsItsRead(t *testing.T) {
	data := []byte(strings.Replace(v2StateFile, `"kind": "outside-resume"`, `"kind": "something-new"`, 1))
	if bytes.Equal(data, []byte(v2StateFile)) {
		t.Fatal("the fixture didn't change")
	}
	ctx := context.Background()
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for name, write := range map[string]func(root string) error{
		"append": func(root string) error {
			return AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindRetask, at)
		},
		"checkpoint": func(root string) error {
			return RefreshCheckpoint(ctx, root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
				return Checkpoint{ScannedSize: 1, At: at}, true
			})
		},
		"move": func(root string) error {
			return MoveSessionState(ctx, root, stateSID, "d4444444-4444-4444-8444-444444444444", "t")
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := writeStateBytes(t, root, stateSID, data, 0o600)
			if _, err := ReadSessionState(root, stateSID); err == nil {
				t.Fatal("the bogus v2 file read")
			}
			err := write(root)
			if !errors.Is(err, ErrSessionStateNewer) || !strings.Contains(err.Error(), SessionStateSchemaV2) {
				t.Fatalf("err = %v; want ErrSessionStateNewer naming %s", err, SessionStateSchemaV2)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, data) {
				t.Errorf("the file changed: %q, %v", after, err)
			}
			if _, err := os.Stat(path + ".unreadable"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the file was set aside: %v", err)
			}
		})
	}
}
