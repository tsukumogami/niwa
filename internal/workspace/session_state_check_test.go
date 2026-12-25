package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The check tells a file the next write would build on, or no file at all,
// from a damaged one and a newer niwa's, and changes neither.
func TestCheckSessionStateFile(t *testing.T) {
	good := `{"schema":"niwa.session-state/v1","session_id":"` + stateSID + `"}`
	for name, tc := range map[string]struct {
		data  string
		mode  os.FileMode
		bad   bool
		newer bool
	}{
		"good":                    {data: good, mode: 0o600},
		"good v2":                 {data: v2StateFile, mode: 0o600},
		"not json":                {data: "{", mode: 0o600, bad: true},
		"empty":                   {data: "", mode: 0o600, bad: true},
		"wrong mode":              {data: good, mode: 0o644, bad: true},
		"another session's":       {data: `{"schema":"niwa.session-state/v1","session_id":"d4444444-4444-4444-8444-444444444444"}`, mode: 0o600, bad: true},
		"newer":                   {data: `{"schema":"niwa.session-state/v3","session_id":"` + stateSID + `"}`, mode: 0o600, bad: true, newer: true},
		"newer, in another shape": {data: `{"schema":"niwa.session-state/v3","session_id":7}`, mode: 0o600, bad: true, newer: true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeStateBytes(t, root, stateSID, []byte(tc.data), tc.mode)
			err := CheckSessionStateFile(root, stateSID)
			if (err != nil) != tc.bad || errors.Is(err, ErrSessionStateNewer) != tc.newer {
				t.Errorf("check = %v, want an error %v, a newer file's %v", err, tc.bad, tc.newer)
			}
			path, err := SessionStatePath(root, stateSID)
			if err != nil {
				t.Fatal(err)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, []byte(tc.data)) {
				t.Errorf("the file reads %q after the check (%v), want it unchanged", after, err)
			}
			if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
				t.Errorf("the directory holds %v (%v), want the file alone", entries, err)
			}
		})
	}
	if err := CheckSessionStateFile(t.TempDir(), stateSID); err != nil {
		t.Errorf("no file: %v, want nil", err)
	}
}
