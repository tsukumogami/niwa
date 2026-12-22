package scheduler

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every error about a file install writes, creates or removes shows a joiner
// in its path by code point, also where the error under it repeats the path,
// and still unwraps to that error.
func TestFileErrors_ShowJoinersByCodePoint(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "ho\u200dme")
	shown := parent + "/ho<U+200D>me"
	// taken is a directory where a file should go, and home/.niwa a file
	// where a directory should.
	taken := filepath.Join(dir, "taken")
	if err := os.MkdirAll(taken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".niwa"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	key := KeyFor("/ws")
	_, removeErr := RemoveRegular(taken)
	_, inspectErr := RemoveRegular(filepath.Join(dir, ".niwa", "x"))
	runner := &fakeRunner{t: t, handler: func(Command) (Result, error) { return Result{ExitCode: 1}, nil }}

	for _, tc := range []struct {
		name string
		err  error
		want string
		is   error
	}{
		{"writing, no directory", writeFileAtomic(filepath.Join(dir, "gone", "f"), nil, 0o600), "writing " + shown + "/gone/f: ", fs.ErrNotExist},
		{"writing, rename refused", writeFileAtomic(taken, nil, 0o600), "writing " + shown + "/taken: ", nil},
		{"writing in the key directory", writePrivate(dir, key, "f", nil), "writing f: mkdir " + shown + "/.niwa", nil},
		{"creating the log", EnsureLog(dir, key), "creating watch.log: mkdir " + shown + "/.niwa", nil},
		{"inspecting", inspectErr, "inspecting " + shown + "/.niwa/x: ", nil},
		{"not a regular file", removeErr, "left " + shown + "/taken alone", nil},
		{"a command", runChecked(context.Background(), runner, Command{Name: "launchctl", Args: []string{dir}}), shown + "' failed: ", nil},
	} {
		if tc.err == nil {
			t.Errorf("%s: no error", tc.name)
			continue
		}
		if msg := tc.err.Error(); !strings.Contains(msg, tc.want) || strings.ContainsRune(msg, '\u200d') {
			t.Errorf("%s: %+q; want %q and no raw joiner", tc.name, msg, tc.want)
		}
		if tc.is != nil && !errors.Is(tc.err, tc.is) {
			t.Errorf("%s: %v doesn't unwrap to %v", tc.name, tc.err, tc.is)
		}
	}
}
