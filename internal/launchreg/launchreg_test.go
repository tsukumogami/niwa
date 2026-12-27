package launchreg

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func TestNewDispatchID(t *testing.T) {
	got, err := NewDispatchID(bytes.NewReader(bytes.Repeat([]byte{0xff}, 16)))
	if want := "ffffffff-ffff-4fff-bfff-ffffffffffff"; err != nil || got != want {
		t.Errorf("NewDispatchID = %q, %v; want %s", got, err, want)
	}
	if !authority.ValidDispatchID(got) {
		t.Errorf("%s isn't a dispatch id the authority record takes", got)
	}
	if got, err := NewDispatchID(bytes.NewReader(make([]byte, 15))); got != "" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("with too little randomness NewDispatchID = %q, %v", got, err)
	}
}

func TestNewCallerKey(t *testing.T) {
	a, errA := NewCallerKey()
	b, errB := NewCallerKey()
	if errA != nil || errB != nil || a == b || !callerplace.ValidKey(a) {
		t.Errorf("NewCallerKey gave %d and %d characters, equal: %v, errors %v and %v", len(a), len(b), a == b, errA, errB)
	}
}

// The removal pass reads the marker WritePending writes.
func TestPendingMarker(t *testing.T) {
	inst := filepath.Join(t.TempDir(), "ws+a")
	before := time.Now().Truncate(time.Second)
	if err := WritePending(inst); err != nil {
		t.Fatal(err)
	}
	at, ok := removal.ReadDispatchPending(inst)
	if !ok || at.Before(before) || at.After(time.Now()) {
		t.Errorf("the marker reads %v, %v", at, ok)
	}
	marker := filepath.Join(inst, ".niwa", "dispatch-pending")
	text, err := os.ReadFile(marker)
	if err != nil || string(text) != at.Format(time.RFC3339)+"\n" {
		t.Errorf("the marker holds %q, %v", text, err)
	}
	if fi, err := os.Stat(marker); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the marker's mode: %v, %v", fi, err)
	}
	RemovePending(inst)
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Errorf("the marker is still there: %v", err)
	}
	RemovePending(inst)

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WritePending(file); err == nil {
		t.Error("WritePending wrote a marker in a file")
	}
}

func TestLineageEntry(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	at := time.Date(2026, 10, 23, 12, 0, 0, 0, time.FixedZone("", 3600))
	want := lineage.Entry{
		Schema: lineage.SchemaEntryV1, DispatchID: id, Instance: "ws+a", Agent: "claude",
		Origin: lineage.OriginDispatch, WrittenAt: "2026-10-23T11:00:00Z",
	}
	if got := LineageEntry(id, "ws+a", "claude", at); got != want {
		t.Errorf("LineageEntry = %+v, want %+v", got, want)
	}
}

// The mapping holds the key's hash, never the key, and a session with no key
// has no hash.
func TestWriteSessionMapping(t *testing.T) {
	const session = "11111111-1111-4111-8111-111111111111"
	key, err := NewCallerKey()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 23, 12, 0, 0, 5, time.FixedZone("", 3600))
	for _, k := range []string{key, ""} {
		root := t.TempDir()
		m := workspace.SessionMapping{SessionID: session, InstanceName: "ws+a", InstancePath: filepath.Join(root, "ws+a"), Label: "kept"}
		if err := WriteSessionMapping(root, m, k, at); err != nil {
			t.Fatal(err)
		}
		got, err := workspace.ReadSessionMapping(root, session)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Ephemeral || got.Origin != workspace.MappingOriginDispatch || got.Label != "kept" || got.CallerKeySHA256 != callerplace.KeyHash(k) || !got.Created.Equal(at) || got.Created.Location() != time.UTC {
			t.Errorf("the mapping is %+v", got)
		}
		if (got.CallerKeySHA256 == "") != (k == "") || (k != "" && got.CallerKeySHA256 == k) {
			t.Error("the mapping's hash isn't one, or is the key")
		}
	}
}
