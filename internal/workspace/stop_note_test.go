package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const noteSID = "a1111111-1111-4111-8111-111111111111"

func TestStopNoteRoundTrip(t *testing.T) {
	root := t.TempDir()
	if err := WriteStopNote(root, StopNote{SessionID: noteSID, PendingCallIDs: []string{"toolu_1"}, PriorClass: "busy"}); err != nil {
		t.Fatal(err)
	}
	n, err := ReadStopNote(root, noteSID)
	if err != nil {
		t.Fatal(err)
	}
	if n.Schema != StopNoteSchema || !slices.Equal(n.PendingCallIDs, []string{"toolu_1"}) || n.PriorClass != "busy" || n.WrittenAt.IsZero() {
		t.Errorf("note = %+v", n)
	}
	for path, want := range map[string]fs.FileMode{
		LaunchDir(root):   0o700,
		StopNoteDir(root): 0o700,
		filepath.Join(StopNoteDir(root), noteSID+".json"): 0o600,
	} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want mode %04o", path, info, err, want)
		}
	}
	entries, _ := os.ReadDir(StopNoteDir(root))
	if len(entries) != 1 {
		t.Errorf("the note directory holds %d entries, want only the note", len(entries))
	}
	// A rewrite replaces the note.
	if err := WriteStopNote(root, StopNote{SessionID: noteSID, PriorClass: "idle"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := ReadStopNote(root, noteSID); n.PriorClass != "idle" || n.PendingCallIDs == nil || len(n.PendingCallIDs) != 0 {
		t.Errorf("rewritten note = %+v", n)
	}
	if err := RemoveStopNote(root, noteSID); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStopNote(root, noteSID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read after remove: %v, want not-exist", err)
	}
	if err := RemoveStopNote(root, noteSID); err != nil {
		t.Errorf("removing a gone note: %v", err)
	}
}

func TestStopNoteRefusals(t *testing.T) {
	if err := WriteStopNote(t.TempDir(), StopNote{SessionID: "../x"}); err == nil {
		t.Error("wrote a note for a path, not a session id")
	}
	if _, err := ReadStopNote(t.TempDir(), "../x"); err == nil {
		t.Error("read a note for a path, not a session id")
	}
	cases := []struct {
		name  string
		write func(t *testing.T, path string)
	}{
		{"a symlink", func(t *testing.T, path string) {
			other := filepath.Join(t.TempDir(), "n.json")
			if err := os.WriteFile(other, []byte(`{"schema":"niwa.stop-note/v1","session_id":"`+noteSID+`"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, path); err != nil {
				t.Fatal(err)
			}
		}},
		{"a loose mode", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`{"schema":"niwa.stop-note/v1","session_id":"`+noteSID+`"}`), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"another schema", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`{"schema":"x","session_id":"`+noteSID+`"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"another session", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`{"schema":"niwa.stop-note/v1","session_id":"b2222222-2222-4222-8222-222222222222"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"not JSON", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`nope`), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(StopNoteDir(root), 0o700); err != nil {
				t.Fatal(err)
			}
			tc.write(t, filepath.Join(StopNoteDir(root), noteSID+".json"))
			if _, err := ReadStopNote(root, noteSID); err == nil {
				t.Error("read succeeded")
			}
		})
	}
}

// TestStopNotesDontDisturbTheLaunchStore: the note directory sits in the
// launch store, whose listing passes over directories.
func TestStopNotesDontDisturbTheLaunchStore(t *testing.T) {
	root := t.TempDir()
	if err := WriteStopNote(root, StopNote{SessionID: noteSID, PriorClass: "idle"}); err != nil {
		t.Fatal(err)
	}
	recs, err := ListLaunchRecords(root)
	if err != nil || len(recs) != 0 {
		t.Errorf("launch records %v, %v; want none and no error", recs, err)
	}
}
