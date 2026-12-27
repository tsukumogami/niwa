package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// The steps of session-watcher-arm.feature: the armed marker niwa observe arm
// writes, a seeded record for it to score, and the watcher's daily re-check.

func registerObserveArmSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the session watcher's record holds (\d+) seeded finished stops$`, theRecordHoldsSeededStops)
	ctx.Step(`^the session watcher's armed marker is absent$`, theArmedMarkerIsAbsent)
	ctx.Step(`^the session watcher's armed marker is in place, readable by its owner only$`, theArmedMarkerIsInPlace)
	ctx.Step(`^the session watcher is restarted with its last arming check a day ago$`, theWatcherRestartsADayAfterItsCheck)
	ctx.Step(`^the session watcher's next pass records a disarmed line naming "([^"]*)"$`, theNextPassRecordsDisarmed)
	ctx.Step(`^I run "([^"]*)" at a terminal, typing (?:the|any) code it shows$`, iRunAtATerminalTypingTheCode)
	ctx.Step(`^I run "([^"]*)" at a terminal as a dispatched session, typing any code it shows$`, iRunAtATerminalAsADispatchedSession)
	ctx.Step(`^I run "([^"]*)" at a terminal under an agent process with its variables removed, typing any code it shows$`, iRunAtATerminalUnderAnAgentProcess)
	ctx.Step(`^the session watcher's armed marker records a person as who armed it$`, theArmedMarkerRecordsAPerson)
}

// The arm steps run niwa at a real terminal (a pty from `script`, see
// steps_pty_test.go) so niwa can place its caller as a person, and type the
// confirmation code the command shows there. A command that refuses before
// showing a code gets nothing typed.

// armCodePrompt is the line niwa observe arm, niwa wake on and niwa cleanup
// --confirm show before they read the code.
var armCodePrompt = regexp.MustCompile(`type ([a-z0-9]+) to (?:arm the session watcher|turn the wake pass on|remove it anyway): `)

// armCodeWait bounds how long the feed waits for the code to be shown.
const armCodeWait = 30 * time.Second

// iRunAtATerminalTypingTheCode runs command from the workspace root at a
// terminal, with nothing between the suite and niwa that marks an agent.
func iRunAtATerminalTypingTheCode(ctx context.Context, command string) (context.Context, error) {
	return runAtATerminalTypingTheCode(ctx, command, "", nil)
}

// iRunAtATerminalAsADispatchedSession runs command at a terminal with the
// caller key a session niwa dispatched carries, set for this one command.
func iRunAtATerminalAsADispatchedSession(ctx context.Context, command string) (context.Context, error) {
	return runAtATerminalTypingTheCode(ctx, command, "", map[string]string{"NIWA_CALLER_KEY": strings.Repeat("5", 64)})
}

// iRunAtATerminalUnderAnAgentProcess runs command at a terminal from a shell
// started under the agent's binary name. niwa's own environment carries none
// of the agent's variables (the suite's environment drops them), the way a
// caller that removed them would run; only the process above it is the
// agent's.
func iRunAtATerminalUnderAnAgentProcess(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		return ctx, fmt.Errorf("no sh to start the agent process with: %w", err)
	}
	dir, err := os.MkdirTemp(s.tmpDir, "agent-ancestor-")
	if err != nil {
		return ctx, err
	}
	agentShell := filepath.Join(dir, "claude")
	if err := os.Symlink(sh, agentShell); err != nil {
		return ctx, err
	}
	return runAtATerminalTypingTheCode(ctx, command, agentShell, nil)
}

// runAtATerminalTypingTheCode runs command from the workspace root under
// `script`, with env set for this command only. When ancestor is set, niwa
// runs as a child of ancestor (a shell), which stays in the tree above it.
// Once the command shows the confirmation code, the code is typed; a command
// that exits first gets nothing typed.
func runAtATerminalTypingTheCode(ctx context.Context, command, ancestor string, env map[string]string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if _, err := exec.LookPath("script"); err != nil {
		return ctx, fmt.Errorf("`script` not on PATH; cannot drive the terminal: %w", err)
	}
	args := strings.Fields(command)
	if len(args) > 0 && args[0] == "niwa" {
		args[0] = s.binPath
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = shellQuote(a)
	}
	niwa := strings.Join(quoted, " ")
	inner := "cd " + shellQuote(s.workspaceRoot) + " && exec " + niwa
	if ancestor != "" {
		// "; exit $?" keeps the shell from exec'ing niwa in its place, so it
		// stays in the tree as niwa's parent.
		inner = "cd " + shellQuote(s.workspaceRoot) + " && exec " + shellQuote(ancestor) + " -c " + shellQuote(niwa+"; exit $?")
	}

	runCtx, cancel := context.WithTimeout(ctx, ptyStepTimeout)
	defer cancel()
	cmd := scriptCommand(runCtx, inner)
	cmd.Env = s.buildEnv()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var out ptyTranscript
	var stderr strings.Builder
	pr, pw, err := os.Pipe()
	if err != nil {
		return ctx, err
	}
	cmd.Stdin = pr
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		return ctx, err
	}
	pr.Close()
	exited := make(chan struct{})
	go func() {
		defer pw.Close()
		deadline := time.Now().Add(armCodeWait)
		for time.Now().Before(deadline) {
			if m := armCodePrompt.FindStringSubmatch(out.String()); m != nil {
				out.awaitPrompt()
				_, _ = pw.WriteString(m[1] + "\n")
				select {
				case <-exited:
				case <-time.After(ptyInputTail):
				}
				return
			}
			select {
			case <-exited:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	runErr := cmd.Wait()
	close(exited)
	if runCtx.Err() == context.DeadlineExceeded {
		return ctx, fmt.Errorf("%q at a terminal didn't finish within %s; output:\n%s", command, ptyStepTimeout, out.String())
	}
	s.stdout = out.String()
	s.stderr = out.String() + stderr.String()
	s.exitCode = 0
	s.shellPwd = ""
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			return ctx, fmt.Errorf("running %q at a terminal: %w; output: %s", command, runErr, s.stderr)
		}
		s.exitCode = exitErr.ExitCode()
	}
	return ctx, nil
}

// theArmedMarkerRecordsAPerson checks armed_by.attribution: niwa placed the
// caller as a person.
func theArmedMarkerRecordsAPerson(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(armedPath(s))
	if err != nil {
		return fmt.Errorf("no armed marker: %w", err)
	}
	var m struct {
		ArmedBy struct {
			Attribution struct {
				Kind     string `json:"kind"`
				Evidence string `json:"evidence"`
			} `json:"attribution"`
		} `json:"armed_by"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("the armed marker doesn't parse: %w", err)
	}
	if m.ArmedBy.Attribution.Kind != "person" || m.ArmedBy.Attribution.Evidence == "" {
		return fmt.Errorf("the armed marker's armed_by.attribution isn't a person: %s", data)
	}
	return nil
}

func armedPath(s *testState) string {
	return filepath.Join(observerDir(s), "armed")
}

// theRecordHoldsSeededStops writes n finished stops, each a different
// session's first line, into yesterday's day file, which no running watcher
// appends to.
func theRecordHoldsSeededStops(ctx context.Context, n int) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	record := filepath.Join(observerDir(s), "record")
	for _, dir := range []string{filepath.Join(s.homeDir, ".niwa"), observerDir(s), record} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	day := time.Now().UTC().AddDate(0, 0, -1)
	at := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, time.UTC)
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"t":%q,"kind":"session","session":"%08x-5eed-4000-8000-000000000000","watched":true,"class":"finished","reason":"seeded"}`+"\n",
			at.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano), i)
	}
	path := filepath.Join(record, at.Format("2006-01-02")+".jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func theArmedMarkerIsAbsent(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(armedPath(s)); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the armed marker %s is in place (%v)", armedPath(s), err)
	}
	return nil
}

// theArmedMarkerIsInPlace checks the marker's mode and its fields.
func theArmedMarkerIsInPlace(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	info, err := os.Lstat(armedPath(s))
	if err != nil {
		return fmt.Errorf("no armed marker: %w", err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("the armed marker has mode %04o, which others can reach", perm)
	}
	data, err := os.ReadFile(armedPath(s))
	if err != nil {
		return err
	}
	var m struct {
		Schema   string         `json:"schema"`
		ArmedAt  string         `json:"armed_at"`
		Summary  map[string]any `json:"summary"`
		GuardAck bool           `json:"guard_ack"`
		ArmedBy  struct {
			User string `json:"user"`
		} `json:"armed_by"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("the armed marker doesn't parse: %w", err)
	}
	if m.Schema != "niwa.observe.armed/v1" || m.ArmedAt == "" || !m.GuardAck || m.Summary["pass"] != true || m.ArmedBy.User == "" {
		return fmt.Errorf("the armed marker reads %s", data)
	}
	return nil
}

// theWatcherRestartsADayAfterItsCheck stops the scenario's watcher, records
// the marker's last check as a day and a minute ago, the same as that much
// time passing on the observer's clock while it was down, and starts the
// watcher again.
func theWatcherRestartsADayAfterItsCheck(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if err := killSettledWatcher(s); err != nil {
		return err
	}
	data, err := os.ReadFile(armedPath(s))
	if err != nil {
		return fmt.Errorf("no armed marker: %w", err)
	}
	var m struct {
		ArmedAt string `json:"armed_at"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	check, err := json.Marshal(map[string]string{
		"schema":     "niwa.observe.armed-check/v1",
		"armed_at":   m.ArmedAt,
		"checked_at": time.Now().UTC().Add(-24*time.Hour - time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(observerDir(s), "armed-check.json"), check, 0o600); err != nil {
		return err
	}
	passes, err := passesOnDisk(s)
	if err != nil {
		return err
	}
	o.passesBefore = passes
	// Any niwa command starts a missing watcher.
	if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	return nil
}

// theNextPassRecordsDisarmed waits up to thirty seconds for a pass after the
// restart to print a disarmed line, and checks the condition it names.
func theNextPassRecordsDisarmed(ctx context.Context, condition string) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
			return err
		}
		if s.exitCode != 0 {
			return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
		}
		passes := 0
		var found []map[string]any
		for _, l := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
			var m map[string]any
			if l == "" || json.Unmarshal([]byte(l), &m) != nil {
				continue
			}
			switch {
			case m["kind"] == "pass":
				passes++
			case m["kind"] == "decision" && m["reason"] == "disarmed" && passes > o.passesBefore:
				found = append(found, m)
			}
		}
		if len(found) > 0 {
			if len(found) != 1 || found[0]["condition"] != condition || found[0]["decision"] != "leave" {
				return fmt.Errorf("disarmed lines after the restart: %v, want one naming %q", found, condition)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no pass after the restart recorded a disarmed line within thirty seconds:\n%s", s.stdout)
		}
		time.Sleep(300 * time.Millisecond)
	}
}
