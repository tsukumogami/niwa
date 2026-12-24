package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/testutil/kotoenv"
)

// realEnv opts in to the real-mode case. It is off by default because the case
// is a billed model call on whatever login the machine has.
const realEnv = "NIWA_STANDIN_REAL"

var hostBin, childBin string

func TestMain(m *testing.M) {
	os.Exit(func() int {
		// The real-mode case starts a session whose hooks can run koto; it
		// mustn't use the session backend the calling shell names.
		if err := kotoenv.Clear(); err != nil {
			panic(err)
		}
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

// TestInterruptedTurnThenAReply interrupts the first of two turns: it ends
// with a result of its own, and the next message still gets its own reply from
// the same child. The child's results carry a uuid of their own too, which
// isn't the message's.
func TestInterruptedTurnThenAReply(t *testing.T) {
	t.Parallel()
	o := host(t, "--wait", "20s", "--interrupt", "1", "--interrupt-after", "50ms",
		"--message", "one", "--message", "two", "--", childBin, "--long-turn")
	want := interruption{Message: 1, Sent: true, Answer: "success", Stopped: true, Alive: true,
		Result: "error_during_execution", TerminalReason: "aborted_streaming"}
	if o.report.Interrupt == nil || *o.report.Interrupt != want {
		t.Errorf("interrupt = %+v, want %+v", o.report.Interrupt, want)
	}
	if o.code != 0 || o.report.Replies != 1 || o.report.EndedBy != "close" || o.report.Exit != "exit status 0" {
		t.Errorf("exit %d, report %+v", o.code, o.report)
	}
	last := o.lines[len(o.lines)-1]
	if last["result"] != "echo: two" || last["num_turns"] != 2.0 {
		t.Errorf("last child line = %v, want the same child's reply to the second message", last)
	}
	if last["uuid"] == nil || last["user_message_uuid"] == nil || last["uuid"] == last["user_message_uuid"] {
		t.Errorf("last child line = %v, want a uuid of its own beside the message's", last)
	}
}

// TestResultOfAnInterruptedTurnIsNotTheNextReply has a child that prints a
// second result for the interrupted turn, which reports success, and then ends
// the next turn in an error. Credited to the next message, the second result
// would count as a reply.
func TestResultOfAnInterruptedTurnIsNotTheNextReply(t *testing.T) {
	const interrupted = `read -r line; id=$(echo "$line" | sed 's/.*"uuid":"\([^"]*\)".*/\1/')
		echo '{"type":"system","subtype":"init"}'; read -r line
		echo '{"type":"result","subtype":"error_during_execution","is_error":true}'
		`
	const second = `; echo '{"type":"result","subtype":"error_max_turns","is_error":true}'; cat >/dev/null`
	for name, script := range map[string]string{
		"it comes late and lists its message": interrupted +
			`read -r line; echo '{"type":"result","subtype":"success","user_message_uuids":["'"$id"'"]}'` + second,
		"it comes late and names its message": interrupted +
			`read -r line; echo '{"type":"result","subtype":"success","user_message_uuid":"'"$id"'"}'` + second,
		"it comes at once and names none": interrupted +
			`echo '{"type":"result","subtype":"success"}'; read -r line` + second,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := host(t, "--interrupt", "1", "--interrupt-after", "0s",
				"--message", "one", "--message", "two", "--", "/bin/sh", "-c", script)
			if o.report.Interrupt == nil || !o.report.Interrupt.Stopped || !o.report.Interrupt.Alive {
				t.Errorf("interrupt = %+v, want stopped and alive", o.report.Interrupt)
			}
			if o.code != 1 || o.report.Replies != 0 || !strings.Contains(o.report.Error, "error_max_turns") {
				t.Errorf("exit %d, report %+v, want the second message's own error", o.code, o.report)
			}
		})
	}
}

// TestChildThatIgnoresTheInterrupt is told to stop and carries on. The host
// says so, sends nothing more and ends it; host() checks no process is left.
func TestChildThatIgnoresTheInterrupt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wait    string
		child   []string
		endedBy string
	}{
		{"and exits when its input closes", "20s", nil, "close"},
		{"and has to be killed", "1s", []string{"--ignore-close", "--ignore-term"}, "kill"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := host(t, append([]string{"--timeout", "3s", "--wait", tc.wait, "--interrupt", "1", "--interrupt-after", "50ms",
				"--message", "one", "--message", "two", "--", childBin, "--long-turn", "--ignore-interrupt"}, tc.child...)...)
			want := interruption{Message: 1, Sent: true, Answer: "none", Alive: true}
			if o.report.Interrupt == nil || *o.report.Interrupt != want {
				t.Errorf("interrupt = %+v, want %+v", o.report.Interrupt, want)
			}
			if o.code != 1 || o.report.Replies != 0 || o.report.EndedBy != tc.endedBy ||
				!strings.Contains(o.report.Error, "did not stop") {
				t.Errorf("exit %d, report %+v, want ended by %q", o.code, o.report, tc.endedBy)
			}
			if len(o.lines) != 1 {
				t.Errorf("child lines = %v, want only the one that starts its session", o.lines)
			}
		})
	}
}

// TestInterruptThatStopsNothing covers the other ways an interrupt can fail.
func TestInterruptThatStopsNothing(t *testing.T) {
	const start = `read -r line; echo '{"type":"system","subtype":"init"}'; read -r line; `
	for _, tc := range []struct {
		name, after string
		child       []string
		want        interruption
		err         string
	}{
		{"the turn ends before it is sent", "1m", []string{childBin},
			interruption{Message: 1, Answer: "none", Alive: true, Result: "success"},
			"ended before the interrupt was sent"},
		{"the turn ends before it is sent and the child exits", "1m", []string{"/bin/sh", "-c",
			`read -r line; echo '{"type":"result","subtype":"error_max_turns","is_error":true}'; sleep 0.1`},
			interruption{Message: 1, Answer: "none", Result: "error_max_turns"},
			"ended before the interrupt was sent"},
		{"the child never starts on the turn", "0s", []string{childBin, "--silent"},
			interruption{Message: 1, Answer: "none", Alive: true},
			"the interrupt was not sent: no reply"},
		{"the turn ends by itself and the interrupt is refused", "0s", []string{"/bin/sh", "-c", start +
			`id=$(echo "$line" | sed 's/.*"request_id":"\([^"]*\)".*/\1/')
			echo '{"type":"control_response","response":{"subtype":"error","request_id":"'"$id"'","error":"not now"}}'
			echo '{"type":"result","subtype":"success","terminal_reason":"completed"}'; cat >/dev/null`},
			interruption{Message: 1, Sent: true, Answer: "error: not now", Alive: true, Result: "success", TerminalReason: "completed"},
			"ended by itself"},
		{"the child exits with the turn", "0s", []string{"/bin/sh", "-c", start +
			`echo '{"type":"result","subtype":"error_during_execution","is_error":true}'`},
			interruption{Message: 1, Sent: true, Answer: "none", Stopped: true, Result: "error_during_execution"},
			"exited after the interrupt"},
		{"the child exits without a result", "0s", []string{"/bin/sh", "-c", start},
			interruption{Message: 1, Sent: true, Answer: "none"},
			"did not stop: the child exited"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := host(t, append([]string{"--timeout", "3s", "--interrupt", "1", "--interrupt-after", tc.after,
				"--message", "one", "--message", "two", "--"}, tc.child...)...)
			if o.report.Interrupt == nil || *o.report.Interrupt != tc.want {
				t.Errorf("interrupt = %+v, want %+v", o.report.Interrupt, tc.want)
			}
			if o.code != 1 || o.report.Replies != 0 || !strings.Contains(o.report.Error, tc.err) {
				t.Errorf("exit %d, report %+v, want an error with %q", o.code, o.report, tc.err)
			}
		})
	}
}

// TestMessageWithoutAnInterrupt holds the message to its three fields when
// nothing is interrupted: the child prints back the line it was sent.
func TestMessageWithoutAnInterrupt(t *testing.T) {
	t.Parallel()
	o := host(t, "--message", "hi", "--", "/bin/sh", "-c",
		`read -r line; echo "$line"; echo '{"type":"result","subtype":"success"}'`)
	want := map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": "hi"},
		"parent_tool_use_id": nil,
	}
	if len(o.lines) != 2 || !reflect.DeepEqual(o.lines[0], want) {
		t.Errorf("child lines = %v, want the message %v first", o.lines, want)
	}
	if o.code != 0 || o.report.Replies != 1 || o.report.Interrupt != nil {
		t.Errorf("exit %d, report %+v", o.code, o.report)
	}
}

// TestSendDuringATurn holds Send to one open turn, which run never tests: it
// stops at the first turn that doesn't end.
func TestSendDuringATurn(t *testing.T) {
	t.Parallel()
	c, err := Start([]string{childBin, "--silent"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Send(context.Background(), "", "one"); err != nil {
		t.Error(err)
	}
	if _, err := c.Send(context.Background(), "", "two"); err == nil || !strings.Contains(err.Error(), "hasn't ended") {
		t.Errorf("second Send: %v, want a refusal", err)
	}
	if _, err := c.End(20 * time.Second); err != nil {
		t.Error(err)
	}
}

func TestInterruptOfNoMessage(t *testing.T) {
	t.Parallel()
	for _, n := range []string{"-1", "2"} {
		cmd := exec.Command(hostBin, "--interrupt", n, "--message", "hi", "--", childBin)
		out, _ := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 2 || !strings.Contains(string(out), "--interrupt "+n) {
			t.Errorf("--interrupt %s: %v, output %q; want exit status 2 and why", n, cmd.ProcessState, out)
		}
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
