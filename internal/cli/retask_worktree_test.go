package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// The worktree tests drive retask against a stopped worker whose last turns
// ran in a niwa worktree under the instance (#676). Claude Code's job record
// names the instance root as the session's directory, and the wake runs
// there, so the wake task has to say where the worker was working.

// withCwd returns line with its cwd field set, as Claude Code writes on
// every transcript line.
func withCwd(t *testing.T, line, cwd string) string {
	t.Helper()
	doc := map[string]any{}
	if err := json.Unmarshal([]byte(line), &doc); err != nil {
		t.Fatal(err)
	}
	doc["cwd"] = cwd
	return tLine(doc)
}

// addWorktree makes a worktree directory under the instance and the
// lifecycle record niwa keeps for it, with status, and returns its path. It
// is a plain directory, so trusting the instance lets a session start there.
func (rf *retaskFixture) addWorktree(t *testing.T, id, status string) string {
	t.Helper()
	inst := rf.instancePath()
	wt := filepath.Join(inst, ".niwa", "worktrees", "niwa-"+id)
	if err := os.MkdirAll(filepath.Join(wt, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	trustDir(t, inst)
	sessions := filepath.Join(inst, ".niwa", "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	st := worktree.NewSessionLifecycleState(id, "niwa", "fix", "", wt, "session/"+id)
	st.Status = status
	if err := worktree.WriteSessionLifecycleState(sessions, st); err != nil {
		t.Fatal(err)
	}
	return wt
}

// TestRetaskNamesWorkersWorktree: a stopped worker whose last turns ran in a
// niwa worktree (made by niwa worktree create, so its record carries no
// Claude session id) is woken with a task that names that worktree ahead of
// the caller's prompt, which stays the task's exact suffix.
func TestRetaskNamesWorkersWorktree(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
	rf.writeTranscriptLines(t,
		withCwd(t, tUserPrompt("first task"), rf.instancePath()),
		withCwd(t, tToolUse("claude-opus-5-5", "toolu_1", "Bash"), wt),
		withCwd(t, tToolResult("toolu_1", "ok"), wt),
		withCwd(t, tAssistantEnd("claude-opus-5-5"), filepath.Join(wt, "internal")),
	)
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask of a stopped worker: %v\nstderr:\n%s", err, stderr)
	}
	task := wakeTask(t, rf)
	if !strings.Contains(task, wt) {
		t.Fatalf("retask woke the worker at the instance root, losing the worktree it was working in: the wake task %q doesn't name %s", task, wt)
	}
	if !strings.Contains(task, "env -C "+shellword.Token(wt)+" ") {
		t.Errorf("the wake task %q doesn't say to run commands with env -C %s", task, shellword.Token(wt))
	}
	if !strings.HasSuffix(task, retaskTestPrompt) || task == retaskTestPrompt {
		t.Errorf("the wake task %q doesn't end with the prompt %q behind the note", task, retaskTestPrompt)
	}
}

// TestRetaskLeavesTaskOutsideWorktree: the task is the caller's prompt
// unchanged when the worker's last cwd is no worktree niwa keeps an active
// record of for this instance.
func TestRetaskLeavesTaskOutsideWorktree(t *testing.T) {
	cases := []struct {
		name string
		cwd  func(rf *retaskFixture, t *testing.T) string
	}{
		{"instance root", func(rf *retaskFixture, t *testing.T) string {
			rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
			return rf.instancePath()
		}},
		{"directory with no record", func(rf *retaskFixture, t *testing.T) string {
			d := filepath.Join(rf.instancePath(), ".niwa", "worktrees", "niwa-00000000")
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			return d
		}},
		{"record not active", func(rf *retaskFixture, t *testing.T) string {
			return rf.addWorktree(t, "abcd1234", "destroyed")
		}},
		{"worktree gone", func(rf *retaskFixture, t *testing.T) string {
			wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
			if err := os.RemoveAll(wt); err != nil {
				t.Fatal(err)
			}
			return wt
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, stoppedWorker)
			cwd := c.cwd(rf, t)
			rf.writeTranscriptLines(t,
				withCwd(t, tUserPrompt("first task"), cwd),
				withCwd(t, tAssistantEnd("claude-opus-5-5"), cwd),
			)
			if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatalf("retask of a stopped worker: %v\nstderr:\n%s", err, stderr)
			}
			if task := wakeTask(t, rf); task != retaskTestPrompt {
				t.Errorf("the wake task is %q, want the prompt %q unchanged", task, retaskTestPrompt)
			}
		})
	}
}

// TestWorktreeNoteQuotesPath: the env -C command in the note quotes a path
// the shell would split, so the worker can run it as written.
func TestWorktreeNoteQuotesPath(t *testing.T) {
	p := "/work/my inst/.niwa/worktrees/niwa-abcd1234"
	note := worktreeNote(p, "/work/my inst", "/work/my inst")
	if want := "env -C '" + p + "' <command>"; !strings.Contains(note, want) {
		t.Errorf("worktreeNote(%q) = %q, want it to hold %q", p, note, want)
	}
}
