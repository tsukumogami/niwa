package removal

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
)

func recordFile(t *testing.T, root, dir, body string) string {
	t.Helper()
	path := filepath.Join(root, dir, "state.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// WalkRecordFiles names every record file that is there, where
// ScanSessionRecords gives the records of those that decode.
func TestWalkRecordFiles(t *testing.T) {
	records := agentplan.SessionRecords{
		Depth:    1,
		FileName: "state.json",
		IDPath:   []string{"sessionId"},
		CwdPath:  []string{"cwd"},
		Handle:   agentplan.HandleRecordDir,
	}
	root := t.TempDir()
	whole := recordFile(t, root, "whole", `{"sessionId":"one","cwd":"/work"}`)
	short := recordFile(t, root, "short", `{"sessionId":`)
	noCwd := recordFile(t, root, "nocwd", `{"sessionId":"two"}`)
	// A directory in the record's place can't be read as one, for any user.
	unread := filepath.Join(root, "unread", "state.json")
	if err := os.MkdirAll(unread, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}

	got := map[string]RecordFile{}
	if err := WalkRecordFiles(root, records, func(f RecordFile) { got[f.Path] = f }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Errorf("%d files, want the four that are there: %v", len(got), got)
	}
	for _, c := range []struct {
		path          string
		read, decoded bool
	}{
		{whole, true, true}, {short, true, false}, {noCwd, true, false}, {unread, false, false},
	} {
		f, ok := got[c.path]
		if !ok || f.Read != c.read || f.Decoded != c.decoded {
			t.Errorf("%s: visited %v, read %v, decoded %v; want read %v, decoded %v", c.path, ok, f.Read, f.Decoded, c.read, c.decoded)
		}
	}
	if rec := got[whole].Record; rec.ID != "one" || rec.Cwd != "/work" || rec.Handle != "whole" {
		t.Errorf("record %+v", rec)
	}

	scanned, err := ScanSessionRecords(root, records)
	if err != nil || len(scanned) != 1 || scanned[0].ID != "one" {
		t.Errorf("ScanSessionRecords = %+v, %v; want the one record that decodes", scanned, err)
	}

	if err := WalkRecordFiles(filepath.Join(root, "gone"), records, func(f RecordFile) { t.Errorf("visited %s", f.Path) }); err != nil {
		t.Errorf("a store that isn't there: %v", err)
	}
	if err := WalkRecordFiles(whole, records, func(RecordFile) {}); err == nil {
		t.Error("a store that can't be read gave no error")
	}
}
