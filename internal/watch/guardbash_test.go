package watch

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var (
	testNiwaOnce sync.Once
	testNiwaPath string
	testNiwaErr  error
)

// buildTestNiwa builds the niwa binary once per test run, so a test can run an
// installed hook command exactly as Claude Code would.
func buildTestNiwa(t *testing.T) string {
	t.Helper()
	testNiwaOnce.Do(func() {
		dir, err := os.MkdirTemp("", "niwa-watch-test-bin-")
		if err != nil {
			testNiwaErr = err
			return
		}
		testNiwaPath = filepath.Join(dir, "niwa")
		out, err := exec.Command("go", "build", "-o", testNiwaPath, "github.com/tsukumogami/niwa/cmd/niwa").CombinedOutput()
		if err != nil {
			testNiwaErr = err
			t.Logf("go build: %s", out)
		}
	})
	if testNiwaErr != nil {
		t.Fatalf("building niwa: %v", testNiwaErr)
	}
	return testNiwaPath
}

// useGuardBin points the hook commands at bin for the rest of the test.
func useGuardBin(t *testing.T, bin string) {
	t.Helper()
	orig := guardBinPath
	guardBinPath = func() string { return bin }
	t.Cleanup(func() { guardBinPath = orig })
}

// bashPayload builds a PreToolUse payload for a Bash command.
func bashPayload(t *testing.T, command string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": command, "description": "run it"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// scratchHomeEnv is the test's environment with HOME pointed at a scratch
// directory. Every niwa command checks ~/.niwa/observer for a watched session
// with no watcher and starts one, so a hook command these tests run under the
// real HOME could start a real session watcher on the developer's machine.
func scratchHomeEnv(t *testing.T) []string {
	t.Helper()
	env := []string{"HOME=" + t.TempDir()}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "HOME=") {
			env = append(env, kv)
		}
	}
	return env
}

// runHookCommand runs a hook command under sh -c with payload on stdin.
func runHookCommand(t *testing.T, command, payload string) (int, string, string) {
	t.Helper()
	c := exec.Command("sh", "-c", command)
	c.Env = scratchHomeEnv(t)
	c.Stdin = strings.NewReader(payload)
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	code := 0
	if err := c.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("running hook: %v", err)
		}
		code = ee.ExitCode()
	}
	return code, stdout.String(), stderr.String()
}

// refusedSessionCommands are review Bash commands the session-command deny refuses.
var refusedSessionCommands = []string{
	"niwa retask w1 \"hi\"",
	"niwa resume w1",
	"niwa dispatch \"task\" --name x",
	"claude --resume 5f0c2d1e-7a3b-4c9d-8e2f-1a2b3c4d5e6f",
	"claude --resume=5f0c2d1e-7a3b-4c9d-8e2f-1a2b3c4d5e6f",
	"claude -r 5f0c2d1e",
	"claude attach abc123",
	"claude stop abc123",
	"claude rm abc123",
	"/usr/local/bin/claude stop abc123",
	"~/.local/bin/niwa retask w1 \"hi\"",
	"FOO=1 claude --resume 5f0c2d1e-7a3b-4c9d-8e2f-1a2b3c4d5e6f",
	"cd x && niwa dispatch \"t\"",
	"true; claude rm abc",
	"echo | claude attach abc",
	"$(claude stop abc)",
	"claude  --resume",
	"claude\tstop abc",
}

// TestSessionCommandDenyHook_Refuses runs the installed hook command, and the
// decision function behind it, against payloads naming each session command in
// bare form, behind a path or an environment prefix, after shell separators, and
// with odd spacing. Each must exit 2 with the refusal line on stderr.
func TestSessionCommandDenyHook_Refuses(t *testing.T) {
	useGuardBin(t, buildTestNiwa(t))
	hook := sessionCommandDenyCommand()
	for _, command := range refusedSessionCommands {
		payload := bashPayload(t, command)
		var stderr strings.Builder
		if code := GuardBashDecision(strings.NewReader(payload), &stderr); code != 2 {
			t.Errorf("decision %q: exit %d, want 2", command, code)
		}
		if stderr.String() != sessionCommandDenyMessage+"\n" {
			t.Errorf("decision %q: stderr = %q, want the refusal line", command, stderr.String())
		}
		code, stdout, hookStderr := runHookCommand(t, hook, payload)
		if code != 2 {
			t.Errorf("hook %q: exit %d, want 2", command, code)
		}
		if hookStderr != sessionCommandDenyMessage+"\n" {
			t.Errorf("hook %q: stderr = %q, want the refusal line", command, hookStderr)
		}
		if stdout != "" {
			t.Errorf("hook %q: stdout = %q, want empty", command, stdout)
		}
	}
	if sessionCommandDenyMessage != "niwa watch: review sessions don't run session commands" {
		t.Errorf("refusal message changed: %q", sessionCommandDenyMessage)
	}
}

// TestSessionCommandDenyHook_CaseAndContinuations: a program name spelled in
// another case, which a case-insensitive filesystem runs as the same binary, and
// a session verb placed after a backslash-newline continuation, which the shell
// joins onto the line before it, are both refused, through the decision function
// and through the installed hook. A continuation that ends a command and is
// followed by an ordinary one still runs.
func TestSessionCommandDenyHook_CaseAndContinuations(t *testing.T) {
	useGuardBin(t, buildTestNiwa(t))
	hook := sessionCommandDenyCommand()
	refused := map[string]string{
		"upper-case program":       "CLAUDE stop abc123",
		"mixed-case program":       "Niwa retask w1 \"hi\"",
		"mixed-case path":          "/usr/local/bin/Claude --resume 5f0c2d1e",
		"verb after continuation":  "claude \\\nstop abc123",
		"indented continuation":    "niwa \\\n    retask w1 \"hi\"",
		"program split by join":    "cla\\\nude rm abc123",
		"continuation and case":    "env FOO=1 \\\n  CLAUDE \\\n  --resume=5f0c2d1e",
		"verb split by join":       "claude --res\\\nume 5f0c2d1e",
		"continued path":           "/usr/local/bin/\\\nclaude attach abc",
		"continuation after chain": "git status && \\\nclaude stop abc",
		// An escaped backslash before the newline: the newline ends the command,
		// so claude stop runs on its own line.
		"escaped backslash then newline": "x\\\\\nclaude stop abc123",
		"three backslashes then newline": "x\\\\\\\nclaude stop abc123",
	}
	for name, command := range refused {
		payload := bashPayload(t, command)
		var stderr strings.Builder
		if code := GuardBashDecision(strings.NewReader(payload), &stderr); code != 2 {
			t.Errorf("%s: decision %q: exit %d, want 2", name, command, code)
		}
		if stderr.String() != sessionCommandDenyMessage+"\n" {
			t.Errorf("%s: decision %q: stderr = %q, want the refusal line", name, command, stderr.String())
		}
		if code, _, hookStderr := runHookCommand(t, hook, payload); code != 2 || hookStderr != sessionCommandDenyMessage+"\n" {
			t.Errorf("%s: hook %q: exit %d, stderr %q; want 2 and the refusal line", name, command, code, hookStderr)
		}
	}
	for name, command := range map[string]string{
		"continued ordinary command": "go test \\\n  ./internal/watch/",
		"upper-case non-verb":        "CLAUDE --version",
		"verb in another case":       "claude STOP abc",
	} {
		payload := bashPayload(t, command)
		if code := GuardBashDecision(strings.NewReader(payload), io.Discard); code != 0 {
			t.Errorf("%s: decision %q: exit %d, want 0", name, command, code)
		}
	}
}

// TestJoinContinuations: only a newline after an odd run of backslashes is a
// continuation; the escaping backslash goes with it, and the rest stay.
func TestJoinContinuations(t *testing.T) {
	for in, want := range map[string]string{
		"claude \\\nstop":        "claude stop",
		"cla\\\nude":             "claude",
		"x\\\\\nclaude stop":     "x\\\\\nclaude stop",
		"x\\\\\\\nclaude stop":   "x\\\\claude stop",
		"a \\\n\\\nb":            "a b",
		"no continuation\nhere":  "no continuation\nhere",
		"trailing backslash \\":  "trailing backslash \\",
		"crlf \\\r\nclaude stop": "crlf \\\r\nclaude stop",
	} {
		if got := joinContinuations(in); got != want {
			t.Errorf("joinContinuations(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSessionCommandDenyHook_AllowsOrdinaryCommands: ordinary review commands,
// including ones that mention the verbs or programs in other positions, run.
func TestSessionCommandDenyHook_AllowsOrdinaryCommands(t *testing.T) {
	useGuardBin(t, buildTestNiwa(t))
	hook := sessionCommandDenyCommand()
	for _, command := range []string{
		"go test ./...",
		"git log --oneline",
		"niwa status",
		"claude --version",
		"cat resume.txt",
		"claudette stop",
		"grep -n stopSession internal/cli/watch.go",
	} {
		payload := bashPayload(t, command)
		var stderr strings.Builder
		if code := GuardBashDecision(strings.NewReader(payload), &stderr); code != 0 {
			t.Errorf("decision %q: exit %d, want 0 (stderr %q)", command, code, stderr.String())
		}
		if code, _, hookStderr := runHookCommand(t, hook, payload); code != 0 {
			t.Errorf("hook %q: exit %d, want 0 (stderr %q)", command, code, hookStderr)
		}
	}
}

// TestSessionCommandDenyHook_FailsClosed: unreadable input, a payload without a
// command, and a missing niwa binary all block.
func TestSessionCommandDenyHook_FailsClosed(t *testing.T) {
	for name, payload := range map[string]string{
		"not json":   "not json",
		"empty":      "",
		"no command": `{"tool_name":"Bash","tool_input":{}}`,
	} {
		if code := GuardBashDecision(strings.NewReader(payload), io.Discard); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}
	useGuardBin(t, filepath.Join(t.TempDir(), "no-such-niwa"))
	if code, _, _ := runHookCommand(t, sessionCommandDenyCommand(), bashPayload(t, "git status")); code != 2 {
		t.Errorf("missing niwa binary: exit %d, want 2", code)
	}
}

// TestSessionCommandDenyHook_DrainsStdin proves the installed hook reads its whole
// payload before exiting, as TestSessionReachDenyHook_DrainsStdin does for the
// session-reach deny: a payload larger than a pipe buffer is written in full and
// the hook still exits 2. It covers the guard refusing and the guard binary missing.
func TestSessionCommandDenyHook_DrainsStdin(t *testing.T) {
	payload := bashPayload(t, "claude stop abc # "+strings.Repeat("x", 300*1024))

	run := func(command string) (writeErr error, exitCode int) {
		t.Helper()
		c := exec.Command("sh", "-c", command)
		c.Env = scratchHomeEnv(t)
		stdin, err := c.StdinPipe()
		if err != nil {
			t.Fatalf("stdin pipe: %v", err)
		}
		if err := c.Start(); err != nil {
			t.Fatalf("starting hook: %v", err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := io.WriteString(stdin, payload)
			if cerr := stdin.Close(); err == nil {
				err = cerr
			}
			done <- err
		}()
		writeErr = <-done
		if err := c.Wait(); err != nil {
			ee, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("waiting for hook: %v", err)
			}
			exitCode = ee.ExitCode()
		}
		return writeErr, exitCode
	}

	useGuardBin(t, buildTestNiwa(t))
	if werr, code := run(sessionCommandDenyCommand()); werr != nil || code != 2 {
		t.Errorf("hook: write error = %v, exit = %d; want the whole payload read and exit 2", werr, code)
	}

	useGuardBin(t, filepath.Join(t.TempDir(), "no-such-niwa"))
	if werr, code := run(sessionCommandDenyCommand()); werr != nil || code != 2 {
		t.Errorf("hook with no niwa binary: write error = %v, exit = %d; want the whole payload read and exit 2", werr, code)
	}
}

// TestApplyReviewSettings_SessionCommandDenyEveryMode applies and verifies the
// session-command deny in every mode, shows that dropping it fails verification,
// and that a settings document from before the hook existed (the post-guard alone
// on Bash) gets it added.
func TestApplyReviewSettings_SessionCommandDenyEveryMode(t *testing.T) {
	for _, mode := range reviewModes {
		t.Run(mode.name, func(t *testing.T) {
			inst := t.TempDir()
			if err := ApplyReviewSettings(inst, mode.sandbox, testReadPlaces(inst)); err != nil {
				t.Fatalf("ApplyReviewSettings: %v", err)
			}
			got := readSettings(t, inst)
			if n := countPreToolUseHook(got, sessionCommandDenyMatcher, sessionCommandDenyCommand()); n != 1 {
				t.Errorf("session-command deny must be present exactly once, got %d", n)
			}
			if err := VerifyReviewSettings(got, inst, mode.sandbox, testReadPlaces(inst)); err != nil {
				t.Fatalf("applied settings must verify: %v", err)
			}
			without := fullReviewDoc(t, inst, mode.sandbox, "session-command deny")
			err := VerifyReviewSettings(without, inst, mode.sandbox, testReadPlaces(inst))
			if err == nil || !strings.Contains(err.Error(), `session-command deny PreToolUse hook (matcher "Bash") missing`) {
				t.Errorf("settings without the deny: error = %v", err)
			}

			pre := t.TempDir()
			writeSettingsDoc(t, pre, fullReviewDoc(t, pre, mode.sandbox, "session-command deny"))
			if err := ApplyReviewSettings(pre, mode.sandbox, testReadPlaces(pre)); err != nil {
				t.Fatalf("ApplyReviewSettings on pre-hook settings: %v", err)
			}
			if n := countPreToolUseHook(readSettings(t, pre), sessionCommandDenyMatcher, sessionCommandDenyCommand()); n != 1 {
				t.Errorf("re-apply must add the session-command deny exactly once, got %d", n)
			}
		})
	}
}
