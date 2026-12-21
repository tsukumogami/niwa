package removal

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// writeRecord writes content to the record name under dir's .niwa.
func writeRecord(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, niwaDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, niwaDirName, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// recordSnapshot is a snapshot holding only dir's records as they are now.
func recordSnapshot(t *testing.T, dir string) Snapshot {
	t.Helper()
	h, err := hashRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	return Snapshot{records: h}
}

func TestRecordDifferencesNamesNewChangedAndGoneRecords(t *testing.T) {
	dir := t.TempDir()
	writeRecord(t, dir, "instance.json", "{}")
	writeRecord(t, dir, "keep.json", `{"protects":["files"]}`)
	writeRecord(t, dir, "dispatch-retain", "")
	before := ReadRecords(dir)

	if diffs, unread := recordSnapshot(t, dir).RecordDifferences(before); len(diffs) != 0 || len(unread) != 0 {
		t.Fatalf("unchanged records: diffs %v, unread %v; want none", diffs, unread)
	}

	writeRecord(t, dir, "keep.json", `{"protects":["instance"]}`)
	writeRecord(t, dir, "discard.json", "{}")
	if err := os.Remove(filepath.Join(dir, niwaDirName, "dispatch-retain")); err != nil {
		t.Fatal(err)
	}
	diffs, unread := recordSnapshot(t, dir).RecordDifferences(before)
	want := []string{".niwa/discard.json (new)", ".niwa/dispatch-retain (gone)", ".niwa/keep.json"}
	if !reflect.DeepEqual(diffs, want) || len(unread) != 0 {
		t.Fatalf("diffs %v, unread %v; want %v and none unread", diffs, unread, want)
	}
}

func TestRecordDifferencesNamesARecordWrittenIntoANewNiwa(t *testing.T) {
	dir := t.TempDir()
	before := ReadRecords(dir)
	writeRecord(t, dir, "keep.json", "{}")
	diffs, _ := recordSnapshot(t, dir).RecordDifferences(before)
	want := []string{".niwa (gone)", ".niwa/keep.json (new)"}
	if !reflect.DeepEqual(diffs, want) {
		t.Fatalf("diffs %v; want %v", diffs, want)
	}
}

func TestRecordDifferencesCountsAnEarlierReadThatFailedAsUnread(t *testing.T) {
	dir := t.TempDir()
	writeRecord(t, dir, "keep.json", "{}")
	orig := currentUID
	currentUID = func() int { return os.Getuid() + 1 }
	before := ReadRecords(dir)
	currentUID = orig

	diffs, unread := recordSnapshot(t, dir).RecordDifferences(before)
	if len(diffs) != 1 || !reflect.DeepEqual(diffs, unread) {
		t.Fatalf("diffs %v, unread %v; want the failed earlier read as one unread difference", diffs, unread)
	}
}

func TestRecordDifferencesLeavesASnapshotsOwnFailureToItsFailedList(t *testing.T) {
	dir := t.TempDir()
	writeRecord(t, dir, "keep.json", "{}")
	before := ReadRecords(dir)
	if diffs, unread := (Snapshot{}).RecordDifferences(before); len(diffs) != 0 || len(unread) != 0 {
		t.Fatalf("diffs %v, unread %v; want none from a snapshot with no records read", diffs, unread)
	}
}
