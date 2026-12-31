package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A folder in the store is no record, whatever its name, and neither is a link to
// nothing. A link to a folder can't be read as the record it stands for, so that one
// is damaged.
func TestReadSessionStore_FoldersAndLinksNamedLikeARecord(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	for _, tc := range []struct {
		name    string
		make    func(path string) error
		damaged bool
	}{
		{"a folder", func(p string) error { return os.Mkdir(p, 0o755) }, false},
		{"a link to nothing", func(p string) error { return os.Symlink("no-such-file", p) }, false},
		{"a link to a folder", func(p string) error { return os.Symlink("..", p) }, true},
	} {
		for _, file := range []string{id + ".json", "notes.json"} {
			t.Run(tc.name+" named "+file, func(t *testing.T) {
				root := t.TempDir()
				if err := os.MkdirAll(SessionsDir(root), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := tc.make(filepath.Join(SessionsDir(root), file)); err != nil {
					t.Fatal(err)
				}
				mappings, unread, err := ReadSessionStore(root)
				if err != nil || len(mappings) != 0 {
					t.Fatalf("ReadSessionStore = %v, %v", mappings, err)
				}
				if !tc.damaged {
					if len(unread) != 0 {
						t.Errorf("it reads as damaged: %v", unread)
					}
					return
				}
				var rec *UnreadRecordError
				if len(unread) != 1 || !errors.As(unread[0], &rec) || rec.File != file {
					t.Errorf("unread = %v, want %s alone", unread, file)
				}
			})
		}
	}
}
