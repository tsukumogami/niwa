package watch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The order fields survive a save and load unchanged.
func TestStagedRecord_OrderFieldsRoundTrip(t *testing.T) {
	ws := t.TempDir()
	rec := StagedRecord{
		Handle:    "abcd1234",
		Owner:     "acme",
		Repo:      "api",
		Number:    42,
		Source:    SourceGitHub,
		CreatedAt: "2026-12-01T09:00:00Z",
		Draft:     true,
		State:     StateStale,
	}
	if err := SaveStagedRecord(ws, rec); err != nil {
		t.Fatalf("SaveStagedRecord: %v", err)
	}
	got, err := LoadStagedRecord(ws, "abcd1234")
	if err != nil {
		t.Fatalf("LoadStagedRecord: %v", err)
	}
	if !reflect.DeepEqual(got, rec) {
		t.Fatalf("round trip mismatch: got %+v want %+v", got, rec)
	}
}

// Empty order fields are left out of the file, so a record with none of them
// keeps today's shape on disk.
func TestStagedRecord_OrderFieldsOmitEmpty(t *testing.T) {
	data, err := json.Marshal(StagedRecord{Handle: "abcd1234", Owner: "acme", Repo: "api", Number: 42})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"source"`, `"created_at"`, `"draft"`, `"state"`} {
		if strings.Contains(string(data), key) {
			t.Errorf("empty %s was marshaled: %s", key, data)
		}
	}
}

// A record written before the order fields existed loads with them empty and
// its other fields intact.
func TestStagedRecord_LegacyRecordLoadsWithoutOrderFields(t *testing.T) {
	ws := t.TempDir()
	dir := filepath.Join(ws, stagedRecordsRelDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `{
  "handle": "abcd1234",
  "owner": "acme",
  "repo": "api",
  "number": 42,
  "url": "https://github.com/acme/api/pull/42",
  "draft_path": "/ws/inst/watch-review-draft.md",
  "instance_path": "/ws/inst",
  "dispatched_sha": "abcdef1234567",
  "session_id": "5f0c2d1e-0000-4000-8000-000000000000",
  "short_id": "5f0c2d1e",
  "reap_key": "k",
  "settings_digest": "d"
}`
	if err := os.WriteFile(filepath.Join(dir, "abcd1234.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadStagedRecord(ws, "abcd1234")
	if err != nil {
		t.Fatalf("LoadStagedRecord: %v", err)
	}
	if got.Source != "" || got.CreatedAt != "" || got.Draft || got.State != "" {
		t.Fatalf("legacy record loaded with order fields set: %+v", got)
	}
	if got.DraftPath != "/ws/inst/watch-review-draft.md" || got.DispatchedSHA != "abcdef1234567" {
		t.Fatalf("legacy record lost its fields: %+v", got)
	}
	if SourceOf(got) != SourceGitHub || RecordState(got) != StateFresh {
		t.Fatalf("legacy record reads as source %q state %q, want github fresh", SourceOf(got), RecordState(got))
	}
}

// A record the new code saves still decodes into the old shape: the fields
// are additive, so an older niwa reading it ignores them.
func TestStagedRecord_NewRecordDecodesIntoOldShape(t *testing.T) {
	ws := t.TempDir()
	rec := StagedRecord{Handle: "abcd1234", Owner: "acme", Repo: "api", Number: 42,
		DispatchedSHA: "abcdef1234567", Source: SourceGitHub, CreatedAt: "2026-12-01T09:00:00Z", Draft: true, State: StateFresh}
	if err := SaveStagedRecord(ws, rec); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(ws, stagedRecordsRelDir, "abcd1234.json"))
	if err != nil {
		t.Fatal(err)
	}
	var old struct {
		Handle        string `json:"handle"`
		Owner         string `json:"owner"`
		Repo          string `json:"repo"`
		Number        int    `json:"number"`
		DraftPath     string `json:"draft_path"`
		DispatchedSHA string `json:"dispatched_sha"`
	}
	if err := json.Unmarshal(data, &old); err != nil {
		t.Fatalf("old shape cannot decode new record: %v", err)
	}
	if old.Handle != "abcd1234" || old.Number != 42 || old.DispatchedSHA != "abcdef1234567" || old.DraftPath != "" {
		t.Fatalf("old shape decoded wrongly: %+v", old)
	}
}

func TestRecordState(t *testing.T) {
	cases := []struct {
		name string
		rec  StagedRecord
		want string
	}{
		{"legacy with halted marker", StagedRecord{ContinuationHalted: "abc1234"}, StateHalted},
		{"legacy", StagedRecord{}, StateFresh},
		{"recorded stale", StagedRecord{State: StateStale}, StateStale},
		{"recorded halted", StagedRecord{State: StateHalted}, StateHalted},
		{"recorded fresh but marker set", StagedRecord{State: StateFresh, ContinuationHalted: "abc1234"}, StateHalted},
		{"unknown word", StagedRecord{State: "bogus"}, StateFresh},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RecordState(tc.rec); got != tc.want {
				t.Fatalf("RecordState = %q, want %q", got, tc.want)
			}
		})
	}
}
