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
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "linked.json")); err != nil {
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
