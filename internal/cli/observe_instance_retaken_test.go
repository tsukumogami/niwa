package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestAnInstanceIsRetakenOnlyByAnotherDispatch answers yes only for a record
// that was read and names another dispatch. A session whose id moved keeps its
// dispatch, so neither of its ids makes it another one.
func TestAnInstanceIsRetakenOnlyByAnotherDispatch(t *testing.T) {
	const other = "9b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3"
	// A later version is read for its dispatch alone, which is all this needs.
	record := func(id string) string {
		return `{"schema":"niwa.authority.record/v2","dispatch_id":"` + id + `"}`
	}
	moved := func(m *observe.Marker) {
		m.SessionID, m.RecordedID, m.PreviousID = retaskResumedSID, resumeTestSessionID, "44444444-4444-4444-8444-444444444444"
	}
	for name, c := range map[string]struct {
		record string
		marker func(*observe.Marker)
		want   bool
	}{
		"another session":                   {record(other), nil, true},
		"another session, and a moved id":   {record(other), moved, true},
		"the same session":                  {record(resumeTestDispatchID), nil, false},
		"the same session, and a moved id":  {record(resumeTestDispatchID), moved, false},
		"no record":                         {"", nil, false},
		"a record that doesn't parse":       {"{", nil, false},
		"a record with no dispatch":         {`{"schema":"niwa.authority.record/v2"}`, nil, false},
		"a record whose dispatch isn't one": {record("fill-in"), nil, false},
		"a marker that names no dispatch":   {record(other), func(m *observe.Marker) { m.DispatchID = fillInDispatchID }, false},
	} {
		t.Run(name, func(t *testing.T) {
			instance := t.TempDir()
			if err := os.Mkdir(filepath.Join(instance, workspace.StateDir), 0o700); err != nil {
				t.Fatal(err)
			}
			if c.record != "" {
				if err := os.WriteFile(workspace.AuthorityRecordPath(instance), []byte(c.record), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			m := observe.Marker{SessionID: resumeTestSessionID, DispatchID: resumeTestDispatchID, Instance: instance}
			if c.marker != nil {
				c.marker(&m)
			}
			if got := observerConfig(t.TempDir(), "", &strings.Builder{}).InstanceRetaken(m); got != c.want {
				t.Fatalf("retaken %v, want %v", got, c.want)
			}
		})
	}
}
