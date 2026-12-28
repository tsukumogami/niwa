package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumeLaunches is the stub's calls that resumed the fixture's session.
func (f *resumeFixture) resumeLaunches(t *testing.T) int {
	t.Helper()
	n := 0
	for _, c := range f.calls(t) {
		if args := argsOf(c); len(args) > 2 && args[0] == "--bg" && args[1] == "--resume" && args[2] == resumeTestSessionID {
			n++
		}
	}
	return n
}

// source is the working copy of the workspace's one repository; its origin is
// the bare repository instances are cloned from.
func (f *resumeFixture) source(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(f.root, config.ConfigDir, config.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(body), `url = "file://`)
	src, _, ok := strings.Cut(rest, `.bare"`)
	if !ok {
		t.Fatalf("no bare repository in the configuration:\n%s", body)
	}
	return src
}

// A restore that fails after a setup script committed keeps the folder, and no
// session starts in what it left. The command the errors print keeps the way
// back to the session: once the commit is pushed and the command has run, the
// next resume restores the instance and starts the session, whether Claude
// Code still listed the session before or not.
func TestResume_FailedRestoreKeepsWorkAndTheWayBack(t *testing.T) {
	for _, listed := range []bool{false, true} {
		name := "session not listed"
		if listed {
			name = "session listed as stopped"
		}
		t.Run(name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			scanFileRemotes(t)
			stubProcessListing(t)
			src := f.source(t)
			script := filepath.Join(src, "scripts", "setup", "10-setup.sh")
			if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
				t.Fatal(err)
			}
			// Once its commit is in the remote the script has nothing to do.
			if err := os.WriteFile(script, []byte("#!/bin/sh\nset -e\n[ ! -f work.txt ] || exit 0\n"+commitWork+loseOwnFile), 0o755); err != nil {
				t.Fatal(err)
			}
			gitRunForCLITest(t, src, "add", "scripts")
			gitRunForCLITest(t, src, "commit", "-q", "-m", "add a setup script")
			gitRunForCLITest(t, src, "push", "-q", "origin", "HEAD:main")

			f.writeRecord(t, f.record())
			f.writeTranscript(t, resumeTestSessionID)
			if listed {
				f.listJob(t, "stopped", 0)
			}
			// Claude Code's own removal of a session: the entry and the job
			// directory go, the transcript stays.
			prevRemove := removalpass.RemoveClaudeSessionFunc
			t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prevRemove })
			removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
				f.sessions = slices.DeleteFunc(f.sessions, func(r removalpass.ClaudeSessionRow) bool { return r.ID == id })
				return "", os.RemoveAll(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "jobs", id))
			}
			clone := filepath.Join(f.instancePath(), "tools", "app")

			_, stderr, err := runResumeCmd(t, resumeTestInstance, "go on")
			if err == nil {
				t.Fatalf("the first resume succeeded\n%s", stderr)
			}
			if got := headSubject(clone); got != "setup work" {
				t.Fatalf("after the failed restore the clone's last commit reads %q; resume said %v", got, err)
			}
			_, first, ok := strings.Cut(err.Error(), "niwa destroy ")
			if !ok {
				t.Fatalf("the first resume names no command: %v", err)
			}

			_, stderr, err = runResumeCmd(t, resumeTestInstance, "go on")
			if err == nil {
				t.Fatalf("the second resume took the half-made instance\n%s", stderr)
			}
			_, second, ok := strings.Cut(err.Error(), "niwa destroy ")
			if !ok || !strings.Contains(err.Error(), "half-made") {
				t.Fatalf("the second resume doesn't say what the folder is and what to run: %v", err)
			}
			if strings.TrimSpace(first) != strings.TrimSpace(second) {
				t.Errorf("the two refusals name different commands: %q and %q", first, second)
			}
			if n := f.resumeLaunches(t); n != 0 {
				t.Fatalf("the session was started %d times in a half-made instance", n)
			}

			args := strings.Fields(second)
			if err, stderr := runDestroyCaptured(t, asPerson, args...); err == nil {
				t.Fatalf("niwa destroy %v removed the commit nobody pushed\n%s", args, stderr)
			}
			if out, err := exec.Command("git", "-C", clone, "push", "-q", "origin", "HEAD:refs/heads/main").CombinedOutput(); err != nil {
				t.Fatalf("pushing the commit: %v\n%s", err, out)
			}
			if err, stderr := runDestroyCaptured(t, asPerson, args...); err != nil {
				t.Fatalf("niwa destroy %v once the commit is pushed: %v\n%s", args, err, stderr)
			}

			_, stderr, err = runResumeCmd(t, resumeTestInstance, "go on")
			if err != nil {
				t.Fatalf("the third resume: %v\n%s", err, stderr)
			}
			if n := f.resumeLaunches(t); n != 1 {
				t.Errorf("the session was started %d times, want once", n)
			}
			if got := headSubject(clone); got != "setup work" {
				t.Errorf("the restored clone's last commit reads %q", got)
			}
			if st, err := workspace.LoadState(f.instancePath()); err != nil || !st.IsReady() {
				t.Errorf("the restored instance isn't ready: %v, %v", st, err)
			}
		})
	}
}
