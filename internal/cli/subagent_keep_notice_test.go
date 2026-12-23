package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFromHookSubagentStop_KeepNoticeChecksWhatItPrints pins the notice the
// hook prints when it keeps a changed worktree. Its removal command names the
// record's session id only when the id is one niwa writes (eight hex
// digits); the id is a field of a file on disk, and the record is found by
// its file name, which says nothing about the field. The worktree path and
// the reason, which can name a file in the worktree, are cleaned of control
// characters like every other record value that reaches a terminal.
func TestFromHookSubagentStop_KeepNoticeChecksWhatItPrints(t *testing.T) {
	t.Run("record's own id", func(t *testing.T) {
		f := newCreateFlowFixture(t)
		resetSessionCreateFlags(t)
		defer resetSessionCreateFlags(t)
		commitGitignore(t, f, "build/\n")

		st := createAgentWorktree(t, f, testAgentID, "")
		writeFile(t, filepath.Join(st.WorktreePath, "new.txt"))
		errOut := subagentStop(t, f, testAgentID, st.WorktreePath)
		assertKept(t, f, st)
		if want := "Remove it with `niwa worktree destroy " + st.SessionID + "`"; !strings.Contains(errOut, want) {
			t.Errorf("want %q in:\n%s", want, errOut)
		}
	})

	t.Run("id field that isn't niwa's", func(t *testing.T) {
		f := newCreateFlowFixture(t)
		resetSessionCreateFlags(t)
		defer resetSessionCreateFlags(t)
		commitGitignore(t, f, "build/\n")

		st := createAgentWorktree(t, f, testAgentID, "")
		const odd = "x;y"
		recordPath := filepath.Join(f.sessionsDir, st.SessionID+".json")
		raw, err := os.ReadFile(recordPath)
		if err != nil {
			t.Fatal(err)
		}
		var rec map[string]any
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatal(err)
		}
		rec["session_id"] = odd
		raw, err = json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(recordPath, raw, 0o644); err != nil {
			t.Fatal(err)
		}

		writeFile(t, filepath.Join(st.WorktreePath, "new.txt"))
		errOut := subagentStop(t, f, testAgentID, st.WorktreePath)
		if !strings.Contains(errOut, "keeping worktree") {
			t.Fatalf("want the keep notice in:\n%s", errOut)
		}
		if strings.Contains(errOut, odd) || strings.Contains(errOut, "`niwa worktree destroy") {
			t.Errorf("the notice prints a command or the record's id %q:\n%s", odd, errOut)
		}
		if !strings.Contains(errOut, "no command is printed") {
			t.Errorf("want a note that no command is printed in:\n%s", errOut)
		}
	})

	t.Run("reason naming a file with an escape", func(t *testing.T) {
		f := newCreateFlowFixture(t)
		resetSessionCreateFlags(t)
		defer resetSessionCreateFlags(t)
		commitGitignore(t, f, "build/\n")

		st := createAgentWorktree(t, f, testAgentID, "")
		if err := os.MkdirAll(filepath.Join(st.WorktreePath, "build"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(st.WorktreePath, "build", "a\x1b[2Kb.txt"))
		errOut := subagentStop(t, f, testAgentID, st.WorktreePath)
		assertKept(t, f, st)
		if !strings.Contains(errOut, "keeping worktree") || !strings.Contains(errOut, "such as build/a") {
			t.Fatalf("want the keep notice naming the file in:\n%s", errOut)
		}
		if strings.ContainsRune(errOut, 0x1b) {
			t.Errorf("the notice carries an escape byte: %q", errOut)
		}
	})
}
