package removal

import (
	"os"
	"path/filepath"
	"testing"
)

// The flip to removing is the one change a removal makes on purpose between
// two reads of .niwa/, so the snapshot's hash of instance.json leaves the
// lifecycle field out; any other change to the marker still counts.
func TestHashRecords_TheFlipIsNotADifferenceButAnyOtherChangeIs(t *testing.T) {
	inst := t.TempDir()
	niwa := filepath.Join(inst, ".niwa")
	if err := os.MkdirAll(niwa, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(niwa, "instance.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		t.Helper()
		h, err := hashRecords(inst)
		if err != nil {
			t.Fatal(err)
		}
		return h[".niwa/instance.json"]
	}
	write(`{"schema_version":1,"instance_name":"a","lifecycle":"ready"}`)
	ready := read()
	write(`{"schema_version":1,"instance_name":"a"}`)
	if got := read(); got != ready {
		t.Errorf("a marker with no lifecycle hashes %q, want %q", got, ready)
	}
	write(`{"lifecycle":"removing","instance_name":"a","schema_version":1}`)
	if got := read(); got != ready {
		t.Errorf("the flip changed the hash: %q vs %q", got, ready)
	}
	write(`{"schema_version":1,"instance_name":"b","lifecycle":"removing"}`)
	if got := read(); got == ready {
		t.Error("a change to another field must change the hash")
	}
}

// A marker temp file is niwa's own and never a file outside every repository;
// a file a user adds next to it is still unique.
func TestNiwaGeneratedName_TheMarkerTempIsGeneratedAUserFileIsNot(t *testing.T) {
	if !niwaGeneratedName("instance.json.tmp-12345") {
		t.Error("the marker's temp file is niwa's own")
	}
	for _, n := range []string{"instance.json.bak", "instance.json.tmp", "notes.md"} {
		if niwaGeneratedName(n) {
			t.Errorf("%s is the user's and must stay unique", n)
		}
	}
}
