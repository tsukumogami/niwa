package authority

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	rootTestSession = "3c9e8f1a-2b4d-4e6f-8a1b-2c3d4e5f6a7b"
	rootTestOther   = "9a8b7c6d-5e4f-4a3b-9c2d-1e0f9a8b7c6d"
	rootTestHost    = "0F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0"
)

// rootSessionFixture is an instance root whose .niwa holds a root binding
// naming rootTestSession on rootTestHost, and an instance.json created at
// created.
func rootSessionFixture(t *testing.T, created time.Time) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeInstanceJSON(t, root, created)
	if err := WriteRootSession(root, RootSession{Schema: RootSessionSchema, SessionID: rootTestSession, BoundAt: created.Add(time.Hour), Host: rootTestHost}); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeInstanceJSON(t *testing.T, root string, created time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{"schema_version": 1, "instance_name": filepath.Base(root), "created": created})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", "instance.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRootSessionRoundTrip: the binding is written as
// niwa.root-session/v1 with the session id, bound_at and the host, only the
// owner may read it, and it reads back as written; clearing it removes the
// file and clearing again is not an error.
func TestRootSessionRoundTrip(t *testing.T) {
	created := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	root := rootSessionFixture(t, created)
	data, err := os.ReadFile(RootSessionPath(root))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["schema"] != RootSessionSchema || doc["session_id"] != rootTestSession || doc["host"] != rootTestHost || doc["bound_at"] == nil {
		t.Errorf("binding document = %s", data)
	}
	if fi, err := os.Stat(RootSessionPath(root)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("binding mode = %v, %v; want 0600", fi.Mode(), err)
	}
	rs, err := ReadRootSession(root)
	if err != nil {
		t.Fatalf("ReadRootSession: %v", err)
	}
	if rs.SessionID != rootTestSession || rs.Host != rootTestHost || !rs.BoundAt.Equal(created.Add(time.Hour)) {
		t.Errorf("read back %+v", rs)
	}
	got, err := ReadInstanceCreated(root)
	if err != nil || !got.Equal(created) {
		t.Errorf("ReadInstanceCreated = %v, %v; want %v", got, err, created)
	}
	if err := ClearRootSession(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(RootSessionPath(root)); !os.IsNotExist(err) {
		t.Errorf("binding still there after clear: %v", err)
	}
	if err := ClearRootSession(root); err != nil {
		t.Errorf("clearing an absent binding: %v", err)
	}
	if _, err := ReadRootSession(root); err == nil {
		t.Error("an absent binding read without an error")
	}
}

// TestReadRootSessionRefuses: the binding reader gives no binding when
// .niwa is a symlink, when root-session.json is a symlink, isn't a regular
// file, isn't owned by the current user or is over 4 KiB, or when it isn't a
// v1 binding naming a valid session and a host.
func TestReadRootSessionRefuses(t *testing.T) {
	created := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	valid := func(t *testing.T) string { return rootSessionFixture(t, created) }
	writeBinding := func(t *testing.T, root, body string) {
		t.Helper()
		if err := os.WriteFile(RootSessionPath(root), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{"no binding", func(t *testing.T) string {
			root := valid(t)
			if err := os.Remove(RootSessionPath(root)); err != nil {
				t.Fatal(err)
			}
			return root
		}},
		{".niwa is a symlink", func(t *testing.T) string {
			real := valid(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(real, ".niwa"), filepath.Join(root, ".niwa")); err != nil {
				t.Fatal(err)
			}
			return root
		}},
		{"root-session.json is a symlink", func(t *testing.T) string {
			root := valid(t)
			elsewhere := filepath.Join(t.TempDir(), "binding.json")
			data, err := os.ReadFile(RootSessionPath(root))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(elsewhere, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(RootSessionPath(root)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, RootSessionPath(root)); err != nil {
				t.Fatal(err)
			}
			return root
		}},
		{"root-session.json is a directory", func(t *testing.T) string {
			root := valid(t)
			if err := os.Remove(RootSessionPath(root)); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(RootSessionPath(root), 0o700); err != nil {
				t.Fatal(err)
			}
			return root
		}},
		{"root-session.json is a fifo", func(t *testing.T) string {
			root := valid(t)
			if err := os.Remove(RootSessionPath(root)); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(RootSessionPath(root), 0o600); err != nil {
				t.Skipf("mkfifo: %v", err)
			}
			return root
		}},
		{"owned by another user", func(t *testing.T) string {
			root := valid(t)
			prev := currentUID
			currentUID = func() int { return os.Getuid() + 1 }
			t.Cleanup(func() { currentUID = prev })
			return root
		}},
		{"over 4 KiB", func(t *testing.T) string {
			root := valid(t)
			body := `{"schema":"` + RootSessionSchema + `","session_id":"` + rootTestSession + `","bound_at":"2026-03-04T06:06:07Z","host":"` + rootTestHost + `"}`
			writeBinding(t, root, body+strings.Repeat(" ", MaxRootSessionBytes-len(body)+1))
			return root
		}},
		{"another schema", func(t *testing.T) string {
			root := valid(t)
			writeBinding(t, root, `{"schema":"niwa.root-session/v2","session_id":"`+rootTestSession+`","bound_at":"2026-03-04T06:06:07Z","host":"`+rootTestHost+`"}`)
			return root
		}},
		{"an invalid session id", func(t *testing.T) string {
			root := valid(t)
			writeBinding(t, root, `{"schema":"`+RootSessionSchema+`","session_id":"../x","bound_at":"2026-03-04T06:06:07Z","host":"`+rootTestHost+`"}`)
			return root
		}},
		{"no host", func(t *testing.T) string {
			root := valid(t)
			writeBinding(t, root, `{"schema":"`+RootSessionSchema+`","session_id":"`+rootTestSession+`","bound_at":"2026-03-04T06:06:07Z","host":""}`)
			return root
		}},
		{"not JSON", func(t *testing.T) string {
			root := valid(t)
			writeBinding(t, root, `schema = "niwa.root-session/v1"`)
			return root
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.setup(t)
			if rs, err := ReadRootSession(root); err == nil {
				t.Errorf("ReadRootSession = %+v, want an error", rs)
			}
		})
	}
	// A binding exactly at the limit still reads.
	root := valid(t)
	body := `{"schema":"` + RootSessionSchema + `","session_id":"` + rootTestSession + `","bound_at":"2026-03-04T06:06:07Z","host":"` + rootTestHost + `"}`
	writeBinding(t, root, body+strings.Repeat(" ", MaxRootSessionBytes-len(body)))
	if _, err := ReadRootSession(root); err != nil {
		t.Errorf("a binding of exactly %d bytes: %v", MaxRootSessionBytes, err)
	}
}

// TestWriteRootSessionRefusesASymlinkedNiwa: the bind command never writes
// through a .niwa that is a symlink.
func TestWriteRootSessionRefusesASymlinkedNiwa(t *testing.T) {
	real := t.TempDir()
	root := t.TempDir()
	if err := os.Symlink(real, filepath.Join(root, ".niwa")); err != nil {
		t.Fatal(err)
	}
	err := WriteRootSession(root, RootSession{Schema: RootSessionSchema, SessionID: rootTestSession, BoundAt: time.Now(), Host: rootTestHost})
	if err == nil {
		t.Fatal("wrote a binding through a symlinked .niwa")
	}
	if entries, _ := os.ReadDir(real); len(entries) != 0 {
		t.Errorf("the symlink's target holds %d entries", len(entries))
	}
}
