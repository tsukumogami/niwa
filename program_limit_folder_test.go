package niwa

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A program whose folder is gone is held to no dispatch, and is told so.
func TestProgramLimitWhereTheFolderIsGone(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	must(t, os.Mkdir(gone, 0o755))
	t.Chdir(gone)
	must(t, os.Remove(gone))
	var said []string
	limit, err := programLimit(func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) })
	if err != nil || limit.Held != nil {
		t.Errorf("got %+v and %v, want no limit", limit, err)
	}
	if len(said) != 1 || !strings.Contains(said[0], "which folder this program runs in") {
		t.Errorf("the call warned %q", said)
	}
}
