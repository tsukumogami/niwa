package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The attach-lock refusal names the session and the detach command by the id
// DestroySession was called with, which the record's file name matches, not
// by the record's session_id field, which nothing checks (#1613).
func TestDestroySession_AttachedHintNamesTheCalledID(t *testing.T) {
	root := t.TempDir()
	worktreePath := filepath.Join(root, ".niwa", "worktrees", "myrepo-abcd1234")
	sid := seedActiveSession(t, root, "myrepo", worktreePath)
	writeLiveAttachSentinel(t, worktreePath)

	recordPath := filepath.Join(root, ".niwa", "sessions", sid+".json")
	data, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"`+sid+`"`) {
		t.Fatalf("record %s doesn't hold the id %q as a value", data, sid)
	}
	planted := strings.Replace(string(data), `"`+sid+`"`, `"x;y\u001b[2K"`, 1)
	if err := os.WriteFile(recordPath, []byte(planted), 0o600); err != nil {
		t.Fatal(err)
	}

	inv := &recordingInvoker{}
	_, err = DestroySession(context.Background(), root, sid, false, inv, DiscardingGitWorktreeRemover{Git: inv})
	if !errors.Is(err, ErrSessionAttached) {
		t.Fatalf("want ErrSessionAttached, got %v", err)
	}
	msg := err.Error()
	for _, bad := range []string{"x;y", "\x1b"} {
		if strings.Contains(msg, bad) {
			t.Errorf("refusal %q holds the record's %q", msg, bad)
		}
	}
	if want := "niwa session detach " + sid + " --force"; !strings.Contains(msg, want) {
		t.Errorf("refusal %q doesn't name %q", msg, want)
	}
}
