package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// A hold carries the attribution of who set it, reads back with it, and moves
// with it; one written without reads as before.
func TestHoldCarriesItsAttribution(t *testing.T) {
	root := t.TempDir()
	if _, err := WriteHoldBy(root, stateSID, "need a person", &agentAttribution); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(HoldDir(root), stateSID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	attr, _ := doc["attribution"].(map[string]any)
	if len(attr) != 3 || attr["kind"] != "agent" || attr["session"] != agentSID || attr["evidence"] != "caller key" {
		t.Errorf("attribution = %v", doc["attribution"])
	}
	moved := "e5555555-5555-4555-8555-555555555555"
	if ok, err := MoveHold(root, stateSID, moved); !ok || err != nil {
		t.Fatalf("move = %v, %v", ok, err)
	}
	hold, err := ReadHold(root, moved)
	if err != nil || hold.Attribution == nil || *hold.Attribution != agentAttribution {
		t.Errorf("hold after the move = %+v, %v", hold, err)
	}

	legacy := t.TempDir()
	if _, err := WriteHold(legacy, stateSID, "need a person"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(HoldDir(legacy), stateSID+".json")); strings.Contains(string(data), "attribution") {
		t.Errorf("a hold written without an attribution holds one: %s", data)
	}
	if hold, err := ReadHold(legacy, stateSID); err != nil || hold.Attribution != nil {
		t.Errorf("hold = %+v, %v", hold, err)
	}
}

// A hold whose attribution can't stand in a record is neither written nor
// read.
func TestHoldRefusesABadAttribution(t *testing.T) {
	root := t.TempDir()
	bad := attribution.Attribution{Kind: "Person", Evidence: "e"}
	if _, err := WriteHoldBy(root, stateSID, "need a person", &bad); err == nil {
		t.Error("wrote a hold with a kind that isn't one")
	}
	path := filepath.Join(HoldDir(root), stateSID+".json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a hold is there: %v", err)
	}
	if err := os.MkdirAll(HoldDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	data := `{"schema":"` + HoldSchema + `","session_id":"` + stateSID + `","reason":"r","set_at":"2026-12-01T10:00:00Z","attribution":{"kind":"agent","session":"../x","evidence":"caller key"}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadHold(root, stateSID); err == nil {
		t.Error("read a hold whose attribution names something that isn't a session")
	}
}

// The launch record carries dispatch's caller, reads back with it through
// every reader, and a record without one reads as before.
func TestLaunchRecordCarriesItsAttribution(t *testing.T) {
	root := t.TempDir()
	rec := LaunchRecord{
		DispatchID:   testLaunchDispatchID,
		SessionID:    stateSID,
		Agent:        "claude",
		InstanceName: "ws+fix-0123abcd",
		DispatchMode: "interactive",
		Attribution:  &personAttribution,
	}
	if err := WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	got, err := ReadLaunchRecord(root, testLaunchDispatchID)
	if err != nil || got.Attribution == nil || *got.Attribution != personAttribution {
		t.Errorf("record = %+v, %v", got.Attribution, err)
	}
	strict, err := ReadLaunchRecordStrict(root, testLaunchDispatchID)
	if err != nil || strict.Attribution == nil || *strict.Attribution != personAttribution {
		t.Errorf("strict read = %+v, %v", strict.Attribution, err)
	}

	rec.Attribution = nil
	if err := WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(LaunchDir(root), testLaunchDispatchID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "attribution") {
		t.Errorf("a record written without an attribution holds one: %s", data)
	}
	if got, err := ReadLaunchRecordStrict(root, testLaunchDispatchID); err != nil || got.Attribution != nil {
		t.Errorf("record = %+v, %v", got.Attribution, err)
	}

	rec.Attribution = &attribution.Attribution{Kind: attribution.Agent, Session: agentSID}
	if err := WriteLaunchRecord(root, rec); err == nil {
		t.Error("wrote an attribution with no evidence")
	}
}
