package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/launchplan"
)

// syntheticLaunchSpec is a launch description shaped unlike the one niwa ships
// today: a subcommand and a fixed policy flag ahead of the pass-through, a
// prompt separator, and different flag spellings. It exists so the argv builder
// is exercised against two shapes rather than against the only shape that
// happens to be declared, which is what makes it a builder rather than one
// agent's argv written in a loop.
func syntheticLaunchSpec() agentplan.LaunchSpec {
	return agentplan.LaunchSpec{
		Binary:          "othertool",
		LeadingArgs:     []string{"exec", "--headless"},
		PromptSeparator: true,
		Flags: agentplan.LaunchFlags{
			Model:        "-m",
			DisplayName:  "--label",
			SubagentType: "",
		},
	}
}

// TestBuildLaunchArgs_Order verifies the leading arguments come first,
// pass-through values sit in the middle as separate elements, and the prompt is
// the last single element, right after the separator.
func TestBuildLaunchArgs_Order(t *testing.T) {
	got := buildLaunchArgs(claudeLaunchSpec(), agentplan.LaunchBackgrounded, "/inst", "do the thing", []string{"--model", "opus", "--permission-mode", "acceptEdits"})
	want := []string{"--bg", "--model", "opus", "--permission-mode", "acceptEdits", "--", "do the thing"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("buildLaunchArgs = %#v, want %#v", got, want)
	}
}

// TestBuildLaunchArgs_NoPassthrough verifies the minimal argv.
func TestBuildLaunchArgs_NoPassthrough(t *testing.T) {
	got := buildLaunchArgs(claudeLaunchSpec(), agentplan.LaunchBackgrounded, "/inst", "hi", nil)
	want := []string{"--bg", "--", "hi"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("buildLaunchArgs = %#v, want %#v", got, want)
	}
}

// TestBuildLaunchArgs_ClaudeSeparatesThePrompt pins the separator on every
// Claude launch, detached and not, with a settings document in the
// pass-through: "--" is the element immediately before the prompt, and the
// prompt is the last element.
func TestBuildLaunchArgs_ClaudeSeparatesThePrompt(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode agentplan.LaunchMode
	}{
		{"detached", agentplan.LaunchDetached},
		{"backgrounded", agentplan.LaunchBackgrounded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := buildLaunchArgs(claudeLaunchSpec(), tc.mode, "/inst", "do the thing", []string{"--name", "w", "--settings", remoteControlSettingsJSON})
			n := len(got)
			if n < 2 || got[n-1] != "do the thing" || got[n-2] != "--" {
				t.Fatalf("want ... \"--\", prompt at the end (is PromptSeparator still set on Claude's launch spec in internal/agentplan?), got %#v", got)
			}
			want := []string{"--bg", "--name", "w", "--settings", remoteControlSettingsJSON, "--", "do the thing"}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("buildLaunchArgs = %#v, want %#v", got, want)
			}
		})
	}
}

// TestBuildLaunchArgs_SeparatorShape verifies a spec that declares a prompt
// separator gets one, immediately before the prompt and after everything else.
// Without it, an agent whose parser reads a leading dash as a flag would take a
// prompt beginning with one as an unknown argument.
func TestBuildLaunchArgs_SeparatorShape(t *testing.T) {
	got := buildLaunchArgs(syntheticLaunchSpec(), agentplan.LaunchBackgrounded, "/inst", "--looks-like-a-flag", []string{"-m", "fast"})
	want := []string{"exec", "--headless", "-m", "fast", "--", "--looks-like-a-flag"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("buildLaunchArgs = %#v, want %#v", got, want)
	}
}

// TestBuildLaunchArgs_PromptRemainsSingleElement verifies a prompt full of
// shell metacharacters, quotes, spaces, and a newline stays one argv element
// and never bleeds into a flag position -- the flag-injection guard (D8). It
// runs against both shapes, because the guard has to hold for whichever agent
// is launched and not just for the one whose argv was written first.
func TestBuildLaunchArgs_PromptRemainsSingleElement(t *testing.T) {
	prompt := "fix the bug; rm -rf / --no-preserve-root\n--malicious 'quoted \"value\"' && echo pwned"

	for _, tc := range []struct {
		name        string
		spec        agentplan.LaunchSpec
		passthrough []string
		wantLen     int
		wantLead    []string
	}{
		{
			name:        "claude",
			spec:        claudeLaunchSpec(),
			passthrough: []string{"--agent", "reviewer"},
			wantLen:     5,
			wantLead:    []string{"--bg", "--agent", "reviewer", "--"},
		},
		{
			name:        "synthetic",
			spec:        syntheticLaunchSpec(),
			passthrough: []string{"-m", "fast"},
			wantLen:     6,
			wantLead:    []string{"exec", "--headless", "-m", "fast", "--"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := buildLaunchArgs(tc.spec, agentplan.LaunchBackgrounded, "/inst", prompt, tc.passthrough)
			if len(got) != tc.wantLen {
				t.Fatalf("got %d args, want %d: %#v", len(got), tc.wantLen, got)
			}
			if !reflect.DeepEqual(got[:len(tc.wantLead)], tc.wantLead) {
				t.Errorf("leading argv = %#v, want %#v", got[:len(tc.wantLead)], tc.wantLead)
			}
			if got[len(got)-1] != prompt {
				t.Errorf("prompt mangled: last element = %q, want %q", got[len(got)-1], prompt)
			}
		})
	}
}

// codexLaunchSpec returns the Codex launch description, for the tests below
// that pin the shape of the argv niwa builds from it. Reading it from the table
// rather than restating it is the point: these assert what the launcher does
// with a declaration, not what the declaration says.
func codexLaunchSpec(t *testing.T) agentplan.LaunchSpec {
	t.Helper()
	spec, ok := agentplan.For(agent.AgentCodex).LaunchSpec()
	if !ok {
		t.Fatal("no launch spec for codex")
	}
	return spec
}

// TestBuildLaunchArgs_WorkdirGrant checks the grant is rendered with the
// working directory substituted, sits ahead of the pass-through so an explicit
// posture wins, and is absent entirely for an agent that declares none.
func TestBuildLaunchArgs_WorkdirGrant(t *testing.T) {
	got := buildLaunchArgs(codexLaunchSpec(t), agentplan.LaunchDetached, "/tmp/ws/inst", "do the thing", []string{"--sandbox", "read-only"})

	grantAt := slices.Index(got, "-c")
	if grantAt < 0 {
		t.Fatalf("no grant in argv: %#v", got)
	}
	if want := `projects={"/tmp/ws/inst"={trust_level="trusted"}}`; got[grantAt+1] != want {
		t.Errorf("grant = %q, want %q", got[grantAt+1], want)
	}
	if sandboxAt := slices.Index(got, "--sandbox"); sandboxAt < grantAt {
		t.Errorf("an explicit posture at %d precedes the grant at %d; the developer's own flag must come last", sandboxAt, grantAt)
	}

	// An agent that declares no grant gets none, rather than an empty pair.
	if plain := buildLaunchArgs(claudeLaunchSpec(), agentplan.LaunchBackgrounded, "/tmp/ws/inst", "hi", nil); slices.Contains(plain, "-c") {
		t.Errorf("a spec with no grant produced one: %#v", plain)
	}
	// And a grant naming no directory is not emitted at all.
	if noDir := buildLaunchArgs(codexLaunchSpec(t), agentplan.LaunchDetached, "", "hi", nil); slices.Contains(noDir, "-c") {
		t.Errorf("a grant was emitted with no working directory: %#v", noDir)
	}
}

// TestCodexLaunchArgv pins the whole argv a Codex dispatch builds, because
// several of its elements are measured requirements rather than preferences and
// each fails in its own quiet way.
//
// `--skip-git-repo-check` is mandatory: an instance root is not a git
// repository and the run refuses to start in one without it, and trusting the
// directory does not substitute. `--json` is what makes the launch log
// parseable. The `--` separator is what stops a prompt beginning with a dash
// being read as a flag. And `--ephemeral` must never appear: it runs without
// persisting the session record, which is the substrate capture reads, so a
// dispatch carrying it would launch a worker niwa could never find again.
func TestCodexLaunchArgv(t *testing.T) {
	got := buildLaunchArgs(codexLaunchSpec(t), agentplan.LaunchDetached, "/tmp/ws/inst", "--do the thing", nil)

	want := []string{
		"exec", "--skip-git-repo-check", "--json",
		"-c", `projects={"/tmp/ws/inst"={trust_level="trusted"}}`,
		"--", "--do the thing",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("codex launch argv =\n  %#v\nwant\n  %#v", got, want)
	}
	if slices.Contains(got, "--ephemeral") {
		t.Error("the launch argv suppresses the session record capture reads")
	}

	// And the runner, which the completeness suite only checks for membership
	// in the closed set. Flipped to self-backgrounding, every dispatch would
	// block for the length of the task and then die with a cancelled context,
	// and nothing else in the suite would notice: the detached-launch test
	// builds its own spec rather than reading the table.
	if spec := codexLaunchSpec(t); spec.Runner != agentplan.RunnerForeground {
		t.Errorf("codex runner = %d, want the one that executes the turn in the foreground (%d)", spec.Runner, agentplan.RunnerForeground)
	}
}

// TestCodexLaunchArgvForegroundOmitsTheMachineStream is the argv half of the
// process-model split: the flag that exists so niwa can parse a log nobody is
// watching does not ride a run the developer is watching.
//
// Everything else has to be identical, and that is the part worth asserting
// rather than assuming. `--skip-git-repo-check` decides whether the run starts
// at all, the trust grant decides whether the worker can write, the `--`
// separator decides how a prompt beginning with a dash is read, and
// `--ephemeral` must be absent in both -- none of those are about who reads the
// output, so none of them may vary with it.
func TestCodexLaunchArgvForegroundOmitsTheMachineStream(t *testing.T) {
	spec := codexLaunchSpec(t)
	detached := buildLaunchArgs(spec, agentplan.LaunchDetached, "/tmp/ws/inst", "--do the thing", nil)
	foreground := buildLaunchArgs(spec, agentplan.LaunchForeground, "/tmp/ws/inst", "--do the thing", nil)

	if len(spec.DetachedArgs) == 0 {
		t.Fatal("the spec declares no detached-only arguments, so this test compares two identical argvs and proves nothing")
	}
	for _, arg := range spec.DetachedArgs {
		if !slices.Contains(detached, arg) {
			t.Errorf("the detached argv dropped %q, which is what makes the instance log readable back: %#v", arg, detached)
		}
		if slices.Contains(foreground, arg) {
			t.Errorf("the foreground argv carries %q; the developer is the reader here, and an event stream in place of the human output is a regression: %#v", arg, foreground)
		}
	}

	// The rest of the argv, element for element. Built by removing exactly the
	// detached-only arguments from the detached form, so an element that moved,
	// changed, or appeared shows up here rather than passing as "close enough".
	var want []string
	for _, arg := range detached {
		if !slices.Contains(spec.DetachedArgs, arg) {
			want = append(want, arg)
		}
	}
	if !reflect.DeepEqual(foreground, want) {
		t.Errorf("foreground argv =\n  %#v\nwant the detached argv minus its machine-stream flags\n  %#v", foreground, want)
	}
	for _, args := range [][]string{detached, foreground} {
		if slices.Contains(args, "--ephemeral") {
			t.Errorf("an argv suppresses the session record capture reads: %#v", args)
		}
	}
}

// TestStartDetachedWorker runs the detached path against a real process, which
// is the only way to check the things that make it detached: that it returns
// without waiting for the work, that the worker gets its own session, that its
// output lands in files inside the instance with the two streams kept apart,
// and that it keeps running after the launch call returns.
func TestStartDetachedWorker(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("no shell to launch: %v", err)
	}
	instance := t.TempDir()
	done := filepath.Join(instance, "done")

	// Prints to both streams, reports its own process group, then finishes
	// after the launch call has certainly returned.
	//
	// The probe asks for pgid rather than sid because pgid is POSIX and sid is
	// not: macOS ps rejects `-o sid` with "keyword not found", which failed
	// this test twice over -- once on the identity assertion and once on the
	// stderr assertion, because ps wrote its complaint into the worker's
	// stderr log. Process group is also the property that matters here. Setsid
	// sets both, and it is the group that decides whether a signal aimed at
	// the launcher reaches the worker.
	script := `echo out; echo err 1>&2; ps -o pgid= -p $$ > "` + done + `.pgid"; sleep 0.3; echo finished > "` + done + `"`
	spec := agentplan.LaunchSpec{Binary: "sh", Runner: agentplan.RunnerForeground}

	start := time.Now()
	if err := startDetachedWorker(spec, sh, []string{"-c", script}, instance, os.Environ()); err != nil {
		t.Fatalf("startDetachedWorker: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Errorf("the launch waited %s for a worker that sleeps 300ms; it must return without waiting", elapsed)
	}
	if _, err := os.Stat(done); err == nil {
		t.Error("the worker had already finished when the launch returned; the test proves nothing about detaching")
	}

	// The worker outlives the call, so wait for its own completion marker.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(done); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the detached worker never finished")
		}
		time.Sleep(20 * time.Millisecond)
	}

	out, err := os.ReadFile(filepath.Join(instance, ".niwa", "dispatch-sh.out"))
	if err != nil {
		t.Fatalf("reading the worker's stdout log: %v", err)
	}
	errOut, err := os.ReadFile(filepath.Join(instance, ".niwa", "dispatch-sh.err"))
	if err != nil {
		t.Fatalf("reading the worker's stderr log: %v", err)
	}
	if strings.TrimSpace(string(out)) != "out" {
		t.Errorf("stdout log = %q, want just the stdout line", string(out))
	}
	if strings.TrimSpace(string(errOut)) != "err" {
		t.Errorf("stderr log = %q, want just the stderr line; the streams must not be merged", string(errOut))
	}

	// Its own process group, which is what Setsid buys: a signal sent to the
	// launcher's group does not reach it. Compared against this process's
	// actual group rather than its pid, because a test binary is not
	// necessarily its own group leader and comparing to the pid would pass for
	// the wrong reason whenever it is not.
	pgid, err := os.ReadFile(done + ".pgid")
	if err != nil {
		t.Fatalf("reading the worker's process group: %v", err)
	}
	if strings.TrimSpace(string(pgid)) == strconv.Itoa(syscall.Getpgrp()) {
		t.Error("the worker shares this process's group; a signal aimed at the launcher would take it down too")
	}
}

// TestLaunchRequestEnvDecidesTheWorkersEnvironment drives a real worker and
// reads back what it was given, because both halves of the field's contract are
// one decision and only a running process can tell them apart: nil inherits the
// supervisor's environment, non-nil replaces it whole. A launcher that ignored
// the field entirely would still satisfy the nil half, so the explicit half is
// the one that has to be checked against a process.
func TestLaunchRequestEnvDecidesTheWorkersEnvironment(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("no shell to launch: %v", err)
	}

	// Set in the supervisor's own environment: an inheriting worker sees it,
	// and a worker handed an explicit environment must not.
	t.Setenv("NIWA_TEST_INHERITED", "from-parent")

	script := `echo "explicit=$NIWA_TEST_EXPLICIT inherited=$NIWA_TEST_INHERITED"`
	run := func(env []string) string {
		t.Helper()
		var out bytes.Buffer
		if err := realDispatchLaunch(context.Background(), launchRequest{
			Spec:        foregroundSpec(),
			Mode:        agentplan.LaunchForeground,
			InstanceDir: t.TempDir(),
			Body:        "do the thing",
			Passthrough: []string{"-c", script},
			Env:         env,
			Stdout:      &out,
			Stderr:      &out,
		}); err != nil {
			t.Fatalf("realDispatchLaunch: %v", err)
		}
		return strings.TrimSpace(out.String())
	}

	if got, want := run([]string{"NIWA_TEST_EXPLICIT=from-request"}), "explicit=from-request inherited="; got != want {
		t.Errorf("worker saw %q, want %q: a non-nil Env is the worker's whole environment, so the request's variables must reach it and the supervisor's must not", got, want)
	}
	if got, want := run(nil), "explicit= inherited=from-parent"; got != want {
		t.Errorf("worker saw %q, want %q: a nil Env inherits the parent environment", got, want)
	}
}

// TestRealDispatchLaunch_BackgroundedRefusalSaysWhy: a backgrounded hand-off
// that exits non-zero is refused with the last line of what it wrote to its
// error stream, scrubbed to one safe line, and one that exits 0 is a launch
// whatever it wrote there, including when a process it left running still
// holds the stream.
func TestRealDispatchLaunch_BackgroundedRefusalSaysWhy(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("no shell to launch: %v", err)
	}
	launch := func(script string) error {
		t.Helper()
		return realDispatchLaunch(context.Background(), launchRequest{
			Spec:        agentplan.LaunchSpec{Binary: "sh"},
			Mode:        agentplan.LaunchBackgrounded,
			InstanceDir: t.TempDir(),
			Body:        "do the thing",
			Passthrough: []string{"-c", script},
		})
	}

	err := launch(`printf 'an earlier line\nWorkspace not trusted.\033[2J Run it once.\n\n' >&2; exit 1`)
	if err == nil {
		t.Fatal("a hand-off that exited 1 was accepted")
	}
	msg := err.Error()
	if !strings.Contains(msg, "exit status 1: Workspace not trusted.") || !strings.Contains(msg, "Run it once.") {
		t.Errorf("refusal %q doesn't carry the hand-off's last line", msg)
	}
	if strings.Contains(msg, "an earlier line") {
		t.Errorf("refusal %q quotes more than the last line", msg)
	}
	if strings.ContainsAny(msg, "\x1b\n") {
		t.Errorf("refusal %q holds a control character", msg)
	}

	if err := launch(`echo 'only a notice' >&2; exit 1`); err == nil || !strings.HasSuffix(err.Error(), ": only a notice") {
		t.Errorf("refusal = %v, want it to end with the notice", err)
	}
	if err := launch(`exit 1`); err == nil || !strings.HasSuffix(err.Error(), "exit status 1") {
		t.Errorf("refusal = %v, want the exit status alone when nothing was written", err)
	}
	if err := launch(`echo 'a warning' >&2; exit 0`); err != nil {
		t.Errorf("a hand-off that exited 0 was refused: %v", err)
	}

	start := time.Now()
	if err := launch(`sleep 5 & exit 0`); err != nil {
		t.Errorf("a hand-off that exited 0, leaving a process on its error stream, was refused: %v", err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("the launch waited %v on a stream a left-running process held", took)
	}
}

// TestRealDispatchLaunch_SetupFailuresAreTyped pins which launch errors are
// the host's setup (launchSetupError) and which stay plain, read as a
// refusal: a binary that isn't found, can't be started, is killed by a signal
// or exits 126 or 127 is the host's; any other non-zero exit, said or silent,
// and anything after the context is cancelled is not. The error text is the
// same either way.
func TestRealDispatchLaunch_SetupFailuresAreTyped(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("no shell to launch: %v", err)
	}
	file := func(content string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "claude")
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	script := func(body string) string { return file("#!/bin/sh\n" + body + "\n") }
	launch := func(ctx context.Context, binary string) error {
		t.Helper()
		return realDispatchLaunch(ctx, launchRequest{
			Spec:        agentplan.LaunchSpec{Binary: binary},
			Mode:        agentplan.LaunchBackgrounded,
			InstanceDir: t.TempDir(),
			Body:        "do the thing",
		})
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name   string
		ctx    context.Context
		binary string
		setup  bool
		text   string
	}{
		{"missing binary", context.Background(), "niwa-test-no-such-claude", true, "dispatch: niwa-test-no-such-claude binary not found in PATH"},
		{"not a program", context.Background(), file("not a program\n"), true, "exec format error"},
		{"missing interpreter", context.Background(), file("#!/niwa-test-no-such-interpreter\n"), true, "no such file or directory"},
		{"killed by a signal", context.Background(), script("kill -KILL $$"), true, "signal: killed"},
		{"wrapper command missing", context.Background(), script("echo 'node: not found' >&2; exit 127"), true, "exit status 127: node: not found"},
		{"wrapper command not executable", context.Background(), script("exit 126"), true, "exit status 126"},
		{"refusal saying why", context.Background(), script("echo 'Workspace not trusted' >&2; exit 1"), false, "exit status 1: Workspace not trusted"},
		{"silent non-zero exit", context.Background(), script("exit 2"), false, "exit status 2"},
		{"cancelled pass", cancelled, script("exit 0"), false, "context canceled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := launch(tc.ctx, tc.binary)
			if err == nil {
				t.Fatal("the launch returned no error")
			}
			var setup *launchSetupError
			if got := errors.As(err, &setup); got != tc.setup {
				t.Errorf("launch error %q: setup failure %v, want %v", err, got, tc.setup)
			}
			if !strings.Contains(err.Error(), tc.text) {
				t.Errorf("launch error %q doesn't carry %q", err, tc.text)
			}
		})
	}
}

// TestQuoteEntryKeepsTheEnd: a long value is cut from the front, so a path's
// last element survives, and a message is cut from the back.
func TestQuoteEntryKeepsTheEnd(t *testing.T) {
	long := "/" + strings.Repeat("d", 2*launchplan.MaxQuotedEntryRunes) + "/named-plugin"
	got := launchplan.QuoteEntry(long)
	if !strings.HasPrefix(got, `..."`) || !strings.HasSuffix(got, `/named-plugin"`) {
		t.Errorf("launchplan.QuoteEntry(long path) = %s, want a leading ... and the last element kept", got)
	}
	if n := len([]rune(strings.TrimPrefix(got, "..."))); n != launchplan.MaxQuotedEntryRunes+2 {
		t.Errorf("launchplan.QuoteEntry kept %d quoted runes, want %d", n, launchplan.MaxQuotedEntryRunes+2)
	}
	if got := launchplan.QuoteEntry("/short"); got != `"/short"` {
		t.Errorf("launchplan.QuoteEntry(short) = %s, want it whole", got)
	}
	msg := "invalid character 'x' looking for beginning of value" + strings.Repeat(" padding", 20)
	if got := quoteMessage(msg); !strings.HasPrefix(got, `"invalid character 'x'`) || !strings.HasSuffix(got, `"...`) {
		t.Errorf("quoteMessage(long) = %s, want the start kept and a trailing ...", got)
	}
}

// TestRealDispatchLaunch_EmptyPromptRejected verifies an empty prompt is
// rejected before any exec (R43). It does not depend on the binary being
// present.
func TestRealDispatchLaunch_EmptyPromptRejected(t *testing.T) {
	err := realDispatchLaunch(context.Background(), launchRequest{
		Spec:        claudeLaunchSpec(),
		Mode:        agentplan.LaunchBackgrounded,
		InstanceDir: t.TempDir(),
	})
	if err == nil {
		t.Fatal("expected an error for an empty prompt, got nil")
	}
}

// TestRealDispatchLaunch_UnrecognizedModeIsRefused holds the launcher's last
// branch, which exists because of what the zero value used to mean. Mode is
// resolved by the caller, so a caller that forgets to set it hands the launcher
// a zero -- and while the switch folded that into the backgrounded case, a
// foreground agent's whole turn ran under cmd.Run() with no streams wired:
// every byte discarded, the command blocking for the length of the task with
// nothing on screen.
//
// So the refusal is checked against a worker that would leave a trace if it
// ran, for the unset value and for one outside the closed set.
func TestRealDispatchLaunch_UnrecognizedModeIsRefused(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("no shell to launch: %v", err)
	}

	for _, tc := range []struct {
		name string
		mode agentplan.LaunchMode
	}{
		{"unset", 0},
		{"outside the closed set", agentplan.LaunchMode(99)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instance := t.TempDir()
			marker := filepath.Join(instance, "the-worker-ran")
			var out bytes.Buffer

			err := realDispatchLaunch(context.Background(), launchRequest{
				Spec:        foregroundSpec(),
				Mode:        tc.mode,
				InstanceDir: instance,
				Body:        "do the thing",
				Passthrough: []string{"-c", "touch " + marker},
				Stdout:      &out,
				Stderr:      &out,
			})
			if err == nil {
				t.Fatalf("a launch mode of %d was accepted; the caller resolves the process model, and a value this launcher does not implement is a bug in that resolution rather than a default to fall back on", tc.mode)
			}
			if !strings.Contains(err.Error(), "launch mode") {
				t.Errorf("the refusal does not say what was wrong with the request: %v", err)
			}
			if _, statErr := os.Stat(marker); statErr == nil {
				t.Error("the worker ran anyway; a mode the launcher cannot honor must be refused before anything is executed")
			}
		})
	}
}
