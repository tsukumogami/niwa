package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// realEnv opts in to the real-mode case. It is off by default because the case
// is a billed model call on whatever login the machine has.
const realEnv = "NIWA_STANDIN_REAL"

var hostBin, childBin string

func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "niwa-standin-")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		hostBin, childBin = filepath.Join(dir, "host"), filepath.Join(dir, "child")
		for bin, pkg := range map[string]string{hostBin: ".", childBin: "../child"} {
			if out, err := exec.Command("go", "build", "-o", bin, pkg).CombinedOutput(); err != nil {
				os.Stderr.Write(out)
				panic(err)
			}
		}
		return m.Run()
	}())
}

// outcome is what one run of the host printed.
type outcome struct {
	code   int
	lines  []map[string]any // the child's lines
	report report
	stderr string
}

// host runs the host program to its end and checks that no process of the
// child is left, whatever the host itself reported.
func host(t *testing.T, args ...string) outcome {
	t.Helper()
	cmd := exec.Command(hostBin, args...)
	cmd.Dir = t.TempDir()
	// A session started from inside another one must not take itself for it.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CLAUDECODE=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return finish(t, cmd, &stdout, &stderr)
}

func finish(t *testing.T, cmd *exec.Cmd, stdout, stderr *bytes.Buffer) outcome {
	t.Helper()
	if err := cmd.Wait(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	o := outcome{code: cmd.ProcessState.ExitCode(), stderr: stderr.String()}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	last := len(lines) - 1
	if err := json.Unmarshal([]byte(lines[last]), &o.report); err != nil || o.report.Type != "standin_report" {
		t.Fatalf("no report on the last line (exit %d)\nstdout: %s\nstderr: %s", o.code, stdout, stderr)
	}
	for _, line := range lines[:last] {
		var l map[string]any
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatalf("child line %q: %v", line, err)
		}
		o.lines = append(o.lines, l)
	}
	if err := syscall.Kill(-o.report.Pid, 0); !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(-o.report.Pid, syscall.SIGKILL)
		t.Errorf("process group %d is still there after the host returned (kill 0: %v)", o.report.Pid, err)
	}
	return o
}

// exchange is one message in and one reply out, and then the end. The scripted
// case and the real one both run it; only the command differs.
func exchange(t *testing.T, command ...string) outcome {
	t.Helper()
	// A long wait: this case is about the exchange, so a slow machine must not
	// turn a clean exit into a SIGTERM.
	args := append([]string{"--wait", "20s", "--message", "reply with the single word OK", "--"}, command...)
	o := host(t, args...)
	if o.code != 0 || o.report.Replies != 1 || o.report.Error != "" {
		t.Fatalf("exit %d, report %+v\nstderr: %s", o.code, o.report, o.stderr)
	}
	return o
}

func TestScriptedExchange(t *testing.T) {
	t.Parallel()
	o := exchange(t, childBin)
	if o.report.EndedBy != "close" || o.report.Exit != "exit status 0" {
		t.Errorf("report = %+v, want ended by close with exit status 0", o.report)
	}
	last := o.lines[len(o.lines)-1]
	if last["result"] != "echo: reply with the single word OK" {
		t.Errorf("last child line = %v, want the reply passed through", last)
	}
}

func TestScriptedSeveralMessages(t *testing.T) {
	t.Parallel()
	o := host(t, "--wait", "20s", "--message", "one", "--message", "two", "--", childBin)
	var results []any
	for _, l := range o.lines {
		if l["type"] == "result" {
			results = append(results, l["result"])
		}
	}
	if o.code != 0 || o.report.Replies != 2 || len(results) != 2 || results[1] != "echo: two" {
		t.Errorf("exit %d, report %+v, results %v", o.code, o.report, results)
	}
}

// TestEndLadder covers a child each step of the ladder is needed for. A reply
// comes first in every case, so the child's mode is in force before the end.
func TestEndLadder(t *testing.T) {
	for _, tc := range []struct {
		name          string
		wait          string
		child         []string
		endedBy, exit string
	}{
		{"stays alive after its input closes", "2s", []string{"--ignore-close"}, "terminate", "signal: terminated"},
		{"ignores SIGTERM too", "300ms", []string{"--ignore-close", "--ignore-term"}, "kill", "signal: killed"},
		{"leaves another process in its group", "2s", []string{"--leave-process"}, "terminate", "exit status 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := host(t, append([]string{"--wait", tc.wait, "--message", "hi", "--", childBin}, tc.child...)...)
			if o.code != 0 || o.report.EndedBy != tc.endedBy || o.report.Exit != tc.exit {
				t.Errorf("exit %d, report %+v, want ended by %q with %q", o.code, o.report, tc.endedBy, tc.exit)
			}
		})
	}
}

// TestKillReachesTheWholeGroup leaves a process that ignores SIGTERM in the
// group of a child that has already exited: a SIGKILL to the child alone would
// miss it.
func TestKillReachesTheWholeGroup(t *testing.T) {
	t.Parallel()
	o := host(t, "--wait", "300ms", "--message", "hi", "--", "/bin/sh", "-c",
		`trap '' TERM; sleep 60 </dev/null >/dev/null 2>&1 & read line; echo '{"type":"result","subtype":"success"}'`)
	if o.code != 0 || o.report.EndedBy != "kill" || o.report.Exit != "exit status 0" {
		t.Errorf("exit %d, report %+v", o.code, o.report)
	}
}

func TestChildThatExitsBeforeReplying(t *testing.T) {
	t.Parallel()
	o := host(t, "--message", "hi", "--", "/bin/sh", "-c", `read line; printf '{"type":"cut off"}'; exit 3`)
	if o.code != 1 || o.report.Replies != 0 || o.report.EndedBy != "exited" || o.report.Exit != "exit status 3" {
		t.Errorf("exit %d, report %+v", o.code, o.report)
	}
	if len(o.lines) != 1 || o.lines[0]["type"] != "cut off" {
		t.Errorf("child lines = %v, want the line it was cut off in", o.lines)
	}
	if !strings.Contains(o.report.Error, "exited before it replied") {
		t.Errorf("error = %q", o.report.Error)
	}
}

func TestTurnThatEndsInAnError(t *testing.T) {
	t.Parallel()
	o := host(t, "--message", "hi", "--", "/bin/sh", "-c",
		`read line; echo '{"type":"result","subtype":"success","is_error":true}'; cat`)
	if o.code != 1 || o.report.Replies != 0 || !strings.Contains(o.report.Error, "ended in an error") {
		t.Errorf("exit %d, report %+v", o.code, o.report)
	}
}

func TestChildThatNeverReplies(t *testing.T) {
	t.Parallel()
	o := host(t, "--timeout", "200ms", "--message", "hi", "--", childBin, "--silent")
	if o.code != 1 || !strings.Contains(o.report.Error, "no reply") {
		t.Errorf("exit %d, report %+v", o.code, o.report)
	}
}

// TestMessageTheChildNeverReads fills the pipe: the message is larger than a
// pipe's usual 64 KiB, and sleep reads none of it.
func TestMessageTheChildNeverReads(t *testing.T) {
	t.Parallel()
	o := host(t, "--timeout", "200ms", "--wait", "300ms", "--message", strings.Repeat("x", 100_000), "--", "/bin/sleep", "60")
	if o.code != 1 || !strings.Contains(o.report.Error, "no reply") {
		t.Errorf("exit %d, report %+v", o.code, o.report)
	}
}

// TestHostWhoseOutputIsClosed has nobody reading the host's output, so its
// report is lost: the child says which process group must be gone.
func TestHostWhoseOutputIsClosed(t *testing.T) {
	t.Parallel()
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(hostBin, "--wait", "300ms", "--message", "hi", "--", "/bin/sh", "-c",
		`echo $$ > "$0"; read line; echo '{"type":"result"}'; exec sleep 60`, pidFile)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	cmd.Stdout = w
	err = cmd.Run()
	w.Close()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Errorf("host: %v, want exit status 1", err)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(-pid, 0); !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		t.Errorf("process group %d is still there (kill 0: %v)", pid, err)
	}
}

func TestHostToldToStopEndsItsChild(t *testing.T) {
	t.Parallel()
	cmd := exec.Command(hostBin, "--wait", "300ms", "--message", "hi", "--", "/bin/sh", "-c",
		`read line; echo '{"type":"started"}'; exec sleep 60`)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	first := make([]byte, 1) // the child is up once it has printed anything
	if _, err := pipe.Read(first); err != nil {
		t.Fatal(err)
	}
	stdout.Write(first)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if _, err := stdout.ReadFrom(pipe); err != nil {
		t.Fatal(err)
	}
	o := finish(t, cmd, &stdout, &stderr)
	if o.code != 1 || o.report.EndedBy != "terminate" {
		t.Errorf("exit %d, report %+v", o.code, o.report)
	}
}

func TestCommandThatCannotRun(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"no command":   {"--message", "hi"},
		"no such file": {"--message", "hi", "--", filepath.Join(t.TempDir(), "absent")},
	} {
		out, err := exec.Command(hostBin, args...).CombinedOutput()
		if err == nil || len(out) == 0 {
			t.Errorf("%s: err %v, output %q; want a failure that says why", name, err, out)
		}
	}
}

// TestRealExchange runs the scripted exchange against a real `claude -p`. It
// makes one billed call when it runs, and skips otherwise.
func TestRealExchange(t *testing.T) {
	bin, version, skip := realClaude(os.Getenv(realEnv))
	if skip != "" {
		t.Skip(skip)
	}
	t.Logf("Claude Code version: %s", version)
	o := exchange(t, bin, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose")
	t.Logf("ended by %s, %s, in %d lines", o.report.EndedBy, o.report.Exit, len(o.lines))
}

// realClaude finds a claude that is logged in and its version, or says why the
// real-mode case can't run. It asks claude itself about the login, and never
// reads a credential or prints what claude says about the account.
func realClaude(optIn string) (bin, version, skip string) {
	if optIn != "1" {
		return "", "", "real mode is off; set " + realEnv + "=1 to run it (one billed call)"
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		return "", "", "no claude on PATH"
	}
	if err := quickly(exec.Command(bin, "auth", "status")); err != nil {
		return "", "", "no Claude login: claude auth status: " + err.Error()
	}
	var out bytes.Buffer
	cmd := exec.Command(bin, "--version")
	cmd.Stdout = &out
	if err := quickly(cmd); err != nil {
		return "", "", "claude --version: " + err.Error()
	}
	return bin, strings.TrimSpace(out.String()), ""
}

// quickly runs cmd, killing it after 30 seconds.
func quickly(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	timer := time.AfterFunc(30*time.Second, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	return cmd.Wait()
}

func TestRealClaudeSkips(t *testing.T) {
	stub := func(t *testing.T, script string) {
		dir := t.TempDir()
		if script != "" {
			if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", dir)
	}
	const loggedIn = `[ "$1" = --version ] && echo 9.9.9; exit 0`
	for _, tc := range []struct{ name, optIn, script, skip string }{
		{"not asked for", "", loggedIn, "real mode is off"},
		{"no claude", "1", "", "no claude on PATH"},
		{"no login", "1", `[ "$1" = auth ] && exit 1; exit 0`, "no Claude login"},
		{"logged in", "1", loggedIn, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub(t, tc.script)
			_, version, skip := realClaude(tc.optIn)
			if tc.skip == "" && (skip != "" || version != "9.9.9") {
				t.Errorf("version %q, skip %q; want 9.9.9 and no skip", version, skip)
			}
			if !strings.Contains(skip, tc.skip) {
				t.Errorf("skip = %q, want %q", skip, tc.skip)
			}
		})
	}
}
