package observe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testMarker(session string) Marker {
	return Marker{
		SessionID:     session,
		DispatchID:    "d-0001",
		WorkspaceRoot: "/ws",
		Instance:      "/ws/inst-1",
		DispatchedAt:  time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
	}
}

func TestWriteAndReadMarkers(t *testing.T) {
	dir := t.TempDir()
	for _, s := range []string{"bbbbbbbb-2", sessA} {
		if err := WriteMarker(dir, testMarker(s)); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(filepath.Join(dir, sessA+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("marker mode %v, want 0600", info.Mode().Perm())
	}
	// A rewrite replaces the marker; nothing is left beside it.
	m := testMarker(sessA)
	m.DispatchID = "d-0002"
	if err := WriteMarker(dir, m); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("watched holds %d files, want 2", len(entries))
	}
	got, bad := ReadMarkers(dir)
	if len(bad) != 0 {
		t.Fatalf("errors: %v", bad)
	}
	if len(got) != 2 || got[0].SessionID != sessA || got[0].DispatchID != "d-0002" || got[1].SessionID != "bbbbbbbb-2" {
		t.Fatalf("markers = %+v", got)
	}
	if !got[0].DispatchedAt.Equal(m.DispatchedAt) {
		t.Fatalf("dispatched_at = %v", got[0].DispatchedAt)
	}
}

func TestWriteMarkerRefusesAnInvalidMarker(t *testing.T) {
	for name, mutate := range map[string]func(*Marker){
		"session a path":     func(m *Marker) { m.SessionID = "../x" },
		"session empty":      func(m *Marker) { m.SessionID = "" },
		"dispatch id a path": func(m *Marker) { m.DispatchID = "a/b" },
		"relative workspace": func(m *Marker) { m.WorkspaceRoot = "ws" },
		"unclean instance":   func(m *Marker) { m.Instance = "/ws/../etc" },
		"no dispatch time":   func(m *Marker) { m.DispatchedAt = time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			m := testMarker(sessA)
			mutate(&m)
			if err := WriteMarker(dir, m); err == nil {
				t.Fatal("an invalid marker was written")
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Fatalf("an invalid marker left %d files", len(entries))
			}
		})
	}
}

func TestReadMarkersSkipsAndReportsInvalidOnes(t *testing.T) {
	dir := t.TempDir()
	if err := WriteMarker(dir, testMarker(sessA)); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(dir, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	good, _ := os.ReadFile(filepath.Join(dir, sessA+".json"))
	write("other-session.json", string(good), 0o600)                           // names another session
	write("garbage.json", "not json", 0o600)                                   // not a marker
	write("open.json", strings.Replace(string(good), sessA, "open", 1), 0o644) // others can read it
	write("huge.json", `{"pad":"`+strings.Repeat("x", markerMax)+`"}`, 0o600)  // too large
	write("relative.json", `{"session_id":"relative","dispatch_id":"d","workspace_root":"ws","instance":"/i","dispatched_at":"2026-11-29T10:00:00Z"}`, 0o600)
	write("notes.txt", "not a marker name", 0o600) // passed over
	write(".tmp.json", "partial", 0o600)           // passed over
	if err := os.Symlink(filepath.Join(dir, sessA+".json"), filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.json"), 0o700); err != nil {
		t.Fatal(err)
	}

	got, bad := ReadMarkers(dir)
	if len(got) != 1 || got[0].SessionID != sessA {
		t.Fatalf("markers = %+v", got)
	}
	if len(bad) != 7 {
		t.Fatalf("got %d errors, want 7: %v", len(bad), bad)
	}
	for _, err := range bad {
		if strings.Contains(err.Error(), "notes.txt") || strings.Contains(err.Error(), ".tmp.json") {
			t.Errorf("a file that isn't a marker was reported: %v", err)
		}
	}
}

func TestReadMarkersMissingDirectory(t *testing.T) {
	got, bad := ReadMarkers(filepath.Join(t.TempDir(), "absent"))
	if got != nil || bad != nil {
		t.Fatalf("got %v, %v", got, bad)
	}
}
