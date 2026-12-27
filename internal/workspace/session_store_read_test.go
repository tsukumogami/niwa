package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ReadSessionStore returns the intact records beside why each other one
// couldn't be read, naming its file; ListSessionMappings returns the same
// intact records and says nothing of the rest.
func TestReadSessionStore_NamesTheRecordsItSkips(t *testing.T) {
	root := t.TempDir()
	const intact = "11111111-1111-4111-8111-111111111111"
	if err := WriteSessionMapping(root, SessionMapping{SessionID: intact, InstancePath: filepath.Join(root, "one")}); err != nil {
		t.Fatal(err)
	}
	dir := SessionsDir(root)
	if err := os.WriteFile(filepath.Join(dir, "cut.json"), []byte(`{"session_id":`), 0o600); err != nil {
		t.Fatal(err)
	}
	// A link to a directory fails to read for every user, root included.
	if err := os.Symlink(".", filepath.Join(dir, "linked.json")); err != nil {
		t.Fatal(err)
	}

	mappings, unread, err := ReadSessionStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(mappings) != 1 || mappings[0].SessionID != intact {
		t.Errorf("mappings = %+v; want the intact one", mappings)
	}
	if len(unread) != 2 ||
		!strings.HasPrefix(unread[0].Error(), "parsing session record cut.json: ") ||
		!strings.HasPrefix(unread[1].Error(), "reading session record linked.json: ") {
		t.Errorf("unread = %v; want cut.json's parse error and linked.json's read error", unread)
	}
	if strings.Contains(unread[len(unread)-1].Error(), dir) {
		t.Errorf("%v repeats the store's path", unread[len(unread)-1])
	}

	listed, err := ListSessionMappings(root)
	if err != nil || len(listed) != 1 || listed[0].SessionID != intact {
		t.Errorf("ListSessionMappings = %+v, %v; want the intact record alone", listed, err)
	}
}

func TestReadSessionStore_NoStoreIsEmpty(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	mappings, unread, err := ReadSessionStore(root)
	if len(mappings) != 0 || len(unread) != 0 || err != nil {
		t.Errorf("ReadSessionStore = %v, %v, %v; want nothing", mappings, unread, err)
	}
}

// ReadStoredSessions returns each file with its record, or with why it can't
// be read. A record that is a link out of .niwa is one unread record there, and
// one with members this version doesn't know, as a later niwa may write, is
// read.
func TestReadStoredSessions(t *testing.T) {
	root := t.TempDir()
	const later = "11111111-1111-4111-8111-111111111111"
	dir := SessionsDir(root)
	mustMkdir(t, dir)
	outside := filepath.Join(t.TempDir(), "record.json")
	for path, body := range map[string]string{
		filepath.Join(dir, later+".json"): `{"session_id":"` + later + `","origin":"dispatch","from_a_later_niwa":{"a":[1]}}`,
		filepath.Join(dir, "cut.json"):    `{"session_id":`,
		outside:                           `{}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linked.json")); err != nil {
		t.Fatal(err)
	}

	stored, err := ReadStoredSessions(root)
	if err != nil || len(stored) != 3 {
		t.Fatalf("ReadStoredSessions = %+v, %v; want three files", stored, err)
	}
	if s := stored[0]; s.File != later+".json" || s.Unread != nil || s.Mapping.SessionID != later || s.Mapping.Origin != MappingOriginDispatch {
		t.Errorf("the record with an unknown member = %+v; want it read", s)
	}
	for i, want := range []string{"parsing session record cut.json: ", "reading session record linked.json: it goes through a link"} {
		if s := stored[i+1]; s.Unread == nil || !strings.HasPrefix(s.Unread.Error(), want) || s.Mapping != (SessionMapping{}) {
			t.Errorf("stored[%d] = %+v; want it unread, %q", i+1, s, want)
		}
	}
}
