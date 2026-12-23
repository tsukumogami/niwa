package callerplace

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// noProcStartNote is the phrase the evidence carries for a record with no
// procStart.
const noProcStartNote = "its Claude Code session record has no procStart field"

// A session record that has no procStart places nobody, and the placement's
// evidence says so, so a refusal built on it names the missing field.
func TestPlaceWithSessionRecordNamesAMissingProcStart(t *testing.T) {
	root := recordRoot(t, recordSID, "", recordSID)
	for _, tc := range []struct {
		name, body string
		missing    bool
	}{
		{"no procStart field", fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/w","kind":"bg"}`, recordPID, recordSID), true},
		{"procStart null", fmt.Sprintf(`{"pid":%d,"sessionId":%q,"procStart":null}`, recordPID, recordSID), true},
		{"procStart empty", recordBodyStarted(recordPID, recordSID, ""), true},
		{"procStart whitespace only", recordBodyStarted(recordPID, recordSID, " \t "), true},
		// A record that has the field but names another start was left by
		// an earlier process: that isn't a missing field.
		{"another process's start", recordBodyStarted(recordPID, recordSID, formatProcStart(recordStart+60*procStartUnitsPerSecond)), false},
		{"procStart not a time", recordBodyStarted(recordPID, recordSID, "yesterday"), false},
		{"no session id", fmt.Sprintf(`{"pid":%d,"procStart":%q}`, recordPID, formatProcStart(recordStart)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			placeEnv(t, map[string]string{"CLAUDECODE": "1"}, verdict(AncestryNone, ""), false)
			t.Cleanup(StubSessionRecord(recordPID, writeRecord(t, tc.body)))
			got := PlaceWithSessionRecord(root)
			if got.Kind != attribution.Agent || got.Identified() {
				t.Fatalf("PlaceWithSessionRecord = %+v; want an agent it can't identify", got)
			}
			if err := got.Check(workspace.ValidSessionID); err != nil {
				t.Fatalf("placement %+v can't stand in a record: %v", got, err)
			}
			if !strings.HasPrefix(got.Evidence, "CLAUDECODE is set") {
				t.Errorf("evidence %q lost what placed the caller as an agent", got.Evidence)
			}
			if has := strings.Contains(got.Evidence, "procStart"); has != tc.missing {
				t.Errorf("evidence %q: names procStart %v, want %v", got.Evidence, has, tc.missing)
			}
			if tc.missing && !strings.Contains(got.Evidence, noProcStartNote) {
				t.Errorf("evidence %q lacks %q", got.Evidence, noProcStartNote)
			}
		})
	}
}

// The missing-field note keeps the evidence within an attribution's bound
// whatever the walk's own evidence was.
func TestPlaceWithSessionRecordNoProcStartStaysBounded(t *testing.T) {
	root := recordRoot(t, recordSID, "", recordSID)
	for _, tc := range []struct{ name, long string }{
		{"ascii", "process 1 is claude " + strings.Repeat("x", attribution.MaxEvidenceBytes-25)},
		// Two-byte runes past 200 bytes, so a cut that splits a rune shows.
		{"multibyte", "process 1 is claude " + strings.Repeat("é", 120)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			placeEnv(t, nil, verdict(AncestryAgent, tc.long), false)
			t.Cleanup(StubSessionRecord(recordPID, writeRecord(t, fmt.Sprintf(`{"pid":%d,"sessionId":%q}`, recordPID, recordSID))))
			got := PlaceWithSessionRecord(root)
			if err := got.Check(workspace.ValidSessionID); err != nil {
				t.Fatalf("placement %+v can't stand in a record: %v", got, err)
			}
			if !strings.Contains(got.Evidence, noProcStartNote) {
				t.Errorf("evidence %q lacks %q", got.Evidence, noProcStartNote)
			}
			if !utf8.ValidString(got.Evidence) {
				t.Errorf("evidence %q isn't valid UTF-8", got.Evidence)
			}
			if len(got.Evidence) > attribution.MaxEvidenceBytes {
				t.Errorf("evidence holds %d bytes, more than %d", len(got.Evidence), attribution.MaxEvidenceBytes)
			}
		})
	}
}
