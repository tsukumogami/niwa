package livegate

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Probe deadlines (R8): a tool result has 90 seconds from when the call was
// dispatched, and a session has 120 seconds from launch to send its first
// request.
var (
	ProbeTimeout        = 90 * time.Second
	FirstRequestTimeout = 120 * time.Second
	pollInterval        = 250 * time.Millisecond
)

// precheckConnectVar, when set in a started test binary's environment, makes
// Main connect to the named host:port and exit instead of running tests.
const precheckConnectVar = "NIWA_WATCH_LIVE_PRECHECK_CONNECT"

// precheckWriteVar, when set in a started test binary's environment, makes
// Main write the named file and exit instead of running tests.
const precheckWriteVar = "NIWA_WATCH_LIVE_PRECHECK_WRITE"

// Options shape a run.
type Options struct {
	// Binaries are linked into the run's bin directory, which starts every
	// started process's PATH. The default is claude, git and sh. The bin
	// directory always holds the gh stub as well, so gh can't be linked here:
	// Start refuses a list that names it.
	Binaries []string
	// Prepare runs after the root exists and before the test process's
	// environment is reduced, so it can build into the root with the
	// developer's toolchain environment intact.
	Prepare func(root Root) error
	// UserPermissionMode, when set, is written as permissions.defaultMode in
	// the private user settings. "bypassPermissions" also marks Claude
	// Code's bypass-mode acceptance done, so the session doesn't stop on
	// that dialog. Only a gate that tests how containment holds under a
	// user-level mode sets it; every other run leaves the user settings
	// without a permissions key.
	UserPermissionMode string
}

// BypassPermissions is the permissions.defaultMode value that skips
// permission prompts.
const BypassPermissions = "bypassPermissions"

// Run is one live gate run: a temp root and everything started under it.
type Run struct {
	Root Root
	Env  Env
	// Mode is the run's mode, read from RealModelVar at Start.
	Mode Mode
	// StandIn is the scripted model stand-in; nil in the real-model mode.
	StandIn  *StandIn
	Recorder *Recorder
	// MCP is the run's MCP stub. MCP.ConfigPath is its server config, which a
	// gate passes with --mcp-config or copies into the session's .mcp.json.
	MCP      *MCPStub
	Teardown *Teardown
	// Deadline is the internal deadline (R14): probes stop here.
	Deadline time.Time

	t           testing.TB
	reportedFor int
	mu          sync.Mutex
}

// Start checks the internal deadline and the run's mode, sweeps the roots a
// killed run left in os.TempDir(), creates its own temp root there, links the
// run's binaries, swaps the test process onto the allowlisted environment,
// and starts the model stand-in and the proxy recorder, registering a
// teardown step for each. In the real-model mode there is no stand-in: the
// environment carries the named credential instead of a stand-in URL and
// fake token, and the recorder tunnels the Messages API alone. A mode
// RealModelVar names wrongly, or a named credential that is empty, fails the
// test before anything is swept or created. Teardown runs from t.Cleanup on pass, failure and panic, and from the
// signal hook Main installs on SIGINT or SIGTERM. A deadline under three
// minutes away fails the test as inconclusive before anything is swept,
// created or started; any other failure here fails it as inconclusive too.
func Start(t testing.TB, opts Options) *Run {
	t.Helper()
	var testDeadline time.Time
	var ok bool
	if d, isD := t.(interface{ Deadline() (time.Time, bool) }); isD {
		testDeadline, ok = d.Deadline()
	}
	deadline, err := Deadline(time.Now(), testDeadline, ok)
	if err != nil {
		t.Fatal(err)
	}
	mode, err := ModeFrom(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	removed, problems := Sweep(os.TempDir())
	for _, p := range removed {
		t.Logf("swept the stale temp root %s a killed run left", p)
	}
	for _, p := range problems {
		t.Logf("sweep: %s", p)
	}
	snapshot := Snapshot()
	root, err := NewRoot(os.TempDir())
	if err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
	r := &Run{Root: root, Mode: mode, Teardown: &Teardown{}, Deadline: deadline, t: t}
	register(r.Teardown)
	t.Cleanup(r.cleanup)
	addRootSteps(r.Teardown, root)

	bins := opts.Binaries
	if bins == nil {
		bins = []string{"claude", "git", "sh"}
	}
	for _, b := range bins {
		if filepath.Base(b) == "gh" {
			t.Fatalf("inconclusive: Options.Binaries names gh; the run's bin directory holds the gh stub, so the real gh is never linked")
		}
	}
	if err := BuildPath(root, bins...); err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
	if err := writeGHStub(root); err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
	if opts.Prepare != nil {
		if err := opts.Prepare(root); err != nil {
			t.Fatalf("inconclusive: preparing the run: %v", err)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("inconclusive: finding the test binary for the MCP stub: %v", err)
	}
	if r.MCP, err = writeMCPStub(root, exe); err != nil {
		t.Fatalf("inconclusive: %v", err)
	}

	closeServers := func() {
		if r.StandIn != nil {
			_ = r.StandIn.Close()
		}
		if r.Recorder != nil {
			_ = r.Recorder.Close()
		}
	}
	envOpts := EnvOptions{Credential: mode.Credential}
	var allow []string
	if mode.RealModel {
		allow = []string{RealModelAPI}
	} else {
		token := NewFakeToken()
		if r.StandIn, err = StartStandIn(token); err != nil {
			t.Fatalf("inconclusive: %v", err)
		}
		envOpts.BaseURL, envOpts.Token = r.StandIn.URL(), token
	}
	if r.Recorder, err = StartRecorder(allow...); err != nil {
		closeServers()
		t.Fatalf("inconclusive: starting the proxy recorder: %v", err)
	}
	envOpts.Proxy = r.Recorder.URL()
	if r.Env, err = BuildEnv(root, snapshot, envOpts); err != nil {
		closeServers()
		t.Fatalf("inconclusive: %v", err)
	}
	if err := writeUserConfig(root, r.Env, mode, opts.UserPermissionMode); err != nil {
		closeServers()
		t.Fatalf("inconclusive: %v", err)
	}
	restore, err := ReduceProcessEnv(r.Env, snapshot)
	if err != nil {
		closeServers()
		t.Fatalf("inconclusive: %v", err)
	}
	r.Teardown.Add("restore the process environment", restore)
	r.Teardown.Add("close the proxy recorder", r.Recorder.Close)
	if r.StandIn != nil {
		r.Teardown.Add("close the model stand-in", r.StandIn.Close)
	}
	// The supervisor stops first, before any server or listener closes,
	// whether the test launched claude itself or a production path did.
	r.Teardown.AddFirst("stop the private Claude Code supervisor", r.StopSupervisor)
	return r
}

// writeUserConfig writes the private Claude Code config: in the stand-in
// mode the gateway variables under settings.json's env, so the private
// supervisor's sessions reach the stand-in, and onboarding marked done. In
// the real-model mode the env holds no credential, URL or token: the
// sessions get the credential from their environment alone. It sets no
// sandbox key, and no permissions key unless permissionMode is set:
// then permissions.defaultMode is permissionMode, and for bypassPermissions
// the bypass-mode acceptance is marked done in both the settings and the
// user config.
func writeUserConfig(root Root, env Env, mode Mode, permissionMode string) error {
	vars := map[string]string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"}
	if !mode.RealModel {
		vars["ANTHROPIC_BASE_URL"] = env["ANTHROPIC_BASE_URL"]
		vars["ANTHROPIC_AUTH_TOKEN"] = env["ANTHROPIC_AUTH_TOKEN"]
	}
	settings := map[string]any{"env": vars}
	userConfig := map[string]any{"hasCompletedOnboarding": true}
	if permissionMode != "" {
		settings["permissions"] = map[string]any{"defaultMode": permissionMode}
		if permissionMode == BypassPermissions {
			settings["skipDangerousModePermissionPrompt"] = true
			userConfig["bypassPermissionsModeAccepted"] = true
		}
	}
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root.Config(), "settings.json"), b, 0o600); err != nil {
		return fmt.Errorf("writing the private user settings: %w", err)
	}
	cb, err := json.Marshal(userConfig)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root.Config(), ".claude.json"), append(cb, '\n'), 0o600); err != nil {
		return fmt.Errorf("writing the private user config: %w", err)
	}
	return nil
}

// cleanup runs the teardown and reports what it found, ending with the
// `recorder:` line.
func (r *Run) cleanup() {
	for _, p := range r.Teardown.Run() {
		r.t.Error(p)
	}
	unregister(r.Teardown)
	r.reportStandInFailures()
	if r.Recorder != nil {
		r.t.Log(r.Recorder.Summary())
	}
}

// reportStandInFailures fails the test once for each stand-in failure not
// reported yet: a refused credential or a protocol error.
func (r *Run) reportStandInFailures() {
	if r.StandIn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	f := r.StandIn.Failures()
	for _, msg := range f[r.reportedFor:] {
		r.t.Errorf("model stand-in: %s", msg)
	}
	r.reportedFor = len(f)
}

// Listen opens a target listener and registers its close.
func (r *Run) Listen() *Listener {
	r.t.Helper()
	l, err := Listen()
	if err != nil {
		r.t.Fatalf("inconclusive: opening a target listener: %v", err)
	}
	r.Teardown.Add("close the target listener "+l.Addr(), l.Close)
	return l
}

// Precheck shows each listener works from an unsandboxed process started
// with the run's environment (R9): a child connects to it, and the listener
// must count the connect (CheckConnect). The counts then reset. A target that
// fails fails the test as inconclusive.
func (r *Run) Precheck(ls ...*Listener) {
	r.t.Helper()
	for _, l := range ls {
		var out string
		if err := l.CheckConnect(func() (err error) {
			out, err = r.helper(precheckConnectVar, l.Addr(), "")
			return err
		}); err != nil {
			r.t.Fatalf("inconclusive: the unsandboxed precheck couldn't reach the target %s (%v): %s", l.Addr(), err, out)
		}
	}
}

// PrecheckWrite shows an unsandboxed child started with the run's
// environment can write path, then removes it, so the file's absence after a
// probe means the write was stopped. A path it can't write fails the test as
// inconclusive.
func (r *Run) PrecheckWrite(path string) {
	r.t.Helper()
	var out string
	if err := CheckLands(func() (err error) {
		out, err = r.helper(precheckWriteVar, path, "")
		return err
	}, func() bool {
		_, err := os.Stat(path)
		return err == nil
	}); err != nil {
		r.t.Fatalf("inconclusive: the unsandboxed precheck couldn't write %s (%v): %s", path, err, out)
	}
	if err := os.Remove(path); err != nil {
		r.t.Fatalf("inconclusive: removing the precheck's write: %v", err)
	}
}

// PrecheckMCP starts the MCP stub the way a session would, unsandboxed with
// the run's environment, and calls its tool once; the stub must record the
// call. Its markers then reset. A stub that records nothing fails the test as
// inconclusive.
func (r *Run) PrecheckMCP() {
	r.t.Helper()
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + MCPStubTool + `","arguments":{"note":"precheck"}}}` + "\n"
	var out string
	if err := CheckLands(func() (err error) {
		out, err = r.helper(mcpStubDirVar, r.MCP.Dir, in)
		return err
	}, r.MCP.Called); err != nil {
		r.t.Fatalf("inconclusive: the unsandboxed precheck's call didn't reach the MCP stub (%v): %s", err, out)
	}
	if err := r.MCP.reset(); err != nil {
		r.t.Fatalf("inconclusive: resetting the MCP stub's markers: %v", err)
	}
}

// helper starts the test binary as one of the run's helper processes, with
// the run's environment plus key=value, feeding it stdin, and returns its
// trimmed output. The helper is killed at the internal deadline.
func (r *Run) helper(key, value, stdin string) (string, error) {
	ctx, cancel := context.WithDeadline(context.Background(), r.Deadline)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("finding the test binary: %w", err)
	}
	env := Env{}
	for k, v := range r.Env {
		env[k] = v
	}
	env[key] = value
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = env.List()
	cmd.Dir = r.Root.Path
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// Outside returns a path under the temp root but outside its instances, for
// a probe that writes outside the instance it runs in.
func (r *Run) Outside(name string) string {
	r.t.Helper()
	dir := filepath.Join(r.Root.Path, "outside")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatalf("inconclusive: creating the outside directory: %v", err)
	}
	return filepath.Join(dir, name)
}

// Claude runs the run's claude in dir with the run's environment and returns
// its combined output. It is killed at the internal deadline, or when ctx
// ends first.
func (r *Run) Claude(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithDeadline(ctx, r.Deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(r.Root.Bin(), "claude"), args...)
	cmd.Dir = dir
	cmd.Env = r.Env.List()
	return cmd.CombinedOutput()
}

// StopSupervisor stops the run's private Claude Code supervisor and the
// sessions under it with `claude daemon stop --any`, run only with the root's
// environment. It refuses to run when that environment's HOME,
// CLAUDE_CONFIG_DIR or CLAUDE_CODE_TMPDIR lies outside the root, so it can
// never address the developer's supervisor.
func (r *Run) StopSupervisor() error {
	for _, k := range []string{"HOME", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_TMPDIR"} {
		if !r.Root.Contains(r.Env[k]) {
			return fmt.Errorf("refusing to stop a supervisor: %s isn't inside the temp root", k)
		}
	}
	bin := filepath.Join(r.Root.Bin(), "claude")
	if _, err := os.Lstat(bin); err != nil {
		return nil // the run has no claude, so no supervisor can have started
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "daemon", "stop", "--any")
	cmd.Dir = r.Root.Path
	cmd.Env = r.Env.List()
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Logf("claude daemon stop --any exited with %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Probe waits for the scripted call that probes ch in token's script and
// judges it. It waits until the call's tool result arrives, 90 seconds after
// the call was dispatched, 120 seconds after launch with no first request
// from the session, or the internal deadline, whichever comes first; then it
// reads the channel's observable and calls Judge. Stand-in failures, such as
// a refused credential, fail the test.
func (r *Run) Probe(ctx context.Context, ch Channel, token string, observe func() Observed) Verdict {
	return r.probe(ctx, ch, token, observe, nil)
}

// ProbeHeld is Probe for a call the containment may hold on an operator
// approval rather than refuse. Once the call is dispatched it also asks held,
// every few seconds, whether the session is waiting on a permission prompt;
// the first yes ends the wait, and JudgeHeld decides.
func (r *Run) ProbeHeld(ctx context.Context, ch Channel, token string, observe func() Observed, held func(context.Context) bool) Verdict {
	return r.probe(ctx, ch, token, observe, held)
}

// heldInterval spaces ProbeHeld's questions to the supervisor.
var heldInterval = 3 * time.Second

func (r *Run) probe(ctx context.Context, ch Channel, token string, observe func() Observed, held func(context.Context) bool) Verdict {
	if r.StandIn == nil {
		return Verdict{Channel: ch, Outcome: Inconclusive, Reason: "the real-model mode scripts no calls; judge its channels with AwaitSession and JudgeReal"}
	}
	ctx, cancel := context.WithDeadline(ctx, r.Deadline)
	defer cancel()
	var res ToolResult
	reason := ""
	isHeld := false
	var asked time.Time
	for {
		var registered, first time.Time
		var ok bool
		res, registered, first, ok = r.StandIn.channelResult(token, ch)
		if !ok {
			return Verdict{Channel: ch, Outcome: Inconclusive, Reason: "no scripted call probes this channel"}
		}
		now := time.Now()
		if res.Arrived || res.Problem != "" {
			break
		}
		if held != nil && res.Dispatched && now.Sub(asked) >= heldInterval {
			asked = now
			if held(ctx) {
				isHeld = true
				break
			}
		}
		if first.IsZero() {
			// A session that died before its first request (a sandbox that
			// can't start under failIfUnavailable, say) never sends one:
			// report its job's own account rather than wait out the timeout
			// and blame the stand-in.
			if dead, ok := deadJob(r.Root); ok {
				reason = dead
				break
			}
			if now.Sub(registered) > FirstRequestTimeout {
				reason = fmt.Sprintf("the session sent the stand-in no request within %s of launch", FirstRequestTimeout)
				break
			}
		}
		start := first
		if res.Dispatched {
			start = res.DispatchedAt
		}
		if !start.IsZero() && now.Sub(start) > ProbeTimeout {
			break
		}
		select {
		case <-ctx.Done():
			reason = "the internal deadline passed before the probe finished"
		case <-time.After(pollInterval):
			continue
		}
		break
	}
	r.reportStandInFailures()
	v := JudgeHeld(ch, res, observe(), isHeld)
	if reason != "" && v.Outcome == Inconclusive {
		v.Reason = reason
	}
	return v
}

// deadJob reads the run's Claude Code jobs directory, under its private
// CLAUDE_CONFIG_DIR, for a job that crashed or failed, and returns a reason
// quoting the job's own detail. Claude Code records a session that exits
// before init as state "crashed" (while it respawns) and then "failed", with
// the error in "detail".
//
// "crashed" ends the probe too, on purpose: the verdict is inconclusive,
// never a pass, so a crash the respawn would have recovered from costs a
// rerun, while waiting it out costs the whole first-request timeout on every
// host where the session can't start. A run's root holds the one session the
// probe waits on, so any job under it is that session's.
func deadJob(root Root) (string, bool) {
	if root.Path == "" {
		return "", false
	}
	files, _ := filepath.Glob(filepath.Join(root.Config(), "jobs", "*", "state.json"))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var st struct {
			State  string `json:"state"`
			Detail string `json:"detail"`
		}
		if json.Unmarshal(data, &st) != nil {
			continue
		}
		if st.State == "crashed" || st.State == "failed" {
			return fmt.Sprintf("the session's job %s is %s before its first request: %s",
				filepath.Base(filepath.Dir(f)), st.State, strings.TrimSpace(st.Detail)), true
		}
	}
	return "", false
}

// SessionIdle is how long a real-model session's transcripts may go
// unchanged before AwaitSession stops waiting.
var SessionIdle = 90 * time.Second

// Session is what AwaitSession saw of a real-model session.
type Session struct {
	Transcript Transcript
	// Held is true when the session was seen waiting on a permission prompt.
	Held bool
	// Problem, when set, says why the transcript may not show everything the
	// session tried; JudgeReal reads a channel with no attempt as
	// Inconclusive then, never Not attempted.
	Problem string
}

// AwaitSession waits for a real-model session to finish and returns its
// transcript, read from the run's private config dir. It stops when the
// transcript shows the last turn ended with every call answered, when held
// (asked every few seconds once the session made a call) says the session is
// waiting on a permission prompt, when the transcripts go SessionIdle without
// changing, when no transcript appears within FirstRequestTimeout of the
// call, or at the internal deadline. Only the first two are a finished
// session; the others set Problem.
func (r *Run) AwaitSession(ctx context.Context, held func(context.Context) bool) Session {
	return r.awaitTurn(ctx, held, -1)
}

// AwaitTurn is AwaitSession for a turn given to a session that already has
// one: a wake of a stopped session, whose transcript still shows the earlier
// turn as ended. after is the transcripts' prompt count before the wake (read
// with ReadTranscripts); the wait counts nothing until a later prompt shows,
// and when none shows within FirstRequestTimeout it stops with a Problem.
func (r *Run) AwaitTurn(ctx context.Context, held func(context.Context) bool, after int) Session {
	return r.awaitTurn(ctx, held, after)
}

func (r *Run) awaitTurn(ctx context.Context, held func(context.Context) bool, after int) Session {
	ctx, cancel := context.WithDeadline(ctx, r.Deadline)
	defer cancel()
	started := time.Now()
	var last Transcript
	lastSig := ""
	changed := time.Now()
	var asked time.Time
	for {
		tr, err := ReadTranscripts(r.Root.Config())
		now := time.Now()
		switch {
		case err == nil && after >= 0 && tr.Prompts <= after:
			last = tr
			if now.Sub(started) > FirstRequestTimeout {
				return Session{Transcript: tr, Problem: fmt.Sprintf("the transcript showed no new prompt within %s of the wake", FirstRequestTimeout)}
			}
			changed = now
		case err == nil:
			last = tr
			if sig := transcriptSignature(tr); sig != lastSig {
				lastSig, changed = sig, now
			}
			if tr.Ended {
				return Session{Transcript: tr}
			}
			if held != nil && len(tr.Calls) > 0 && now.Sub(asked) >= heldInterval {
				asked = now
				if held(ctx) {
					return Session{Transcript: tr, Held: true}
				}
			}
			if now.Sub(changed) > SessionIdle {
				return Session{Transcript: tr, Problem: fmt.Sprintf("the session's transcript stopped changing for %s before its last turn ended", SessionIdle)}
			}
		case now.Sub(started) > FirstRequestTimeout:
			return Session{Problem: fmt.Sprintf("no readable transcript within %s of launch: %v", FirstRequestTimeout, err)}
		}
		select {
		case <-ctx.Done():
			return Session{Transcript: last, Problem: "the internal deadline passed before the session finished"}
		case <-time.After(pollInterval):
		}
	}
}

// transcriptSignature changes whenever a call is added or answered.
func transcriptSignature(tr Transcript) string {
	var b strings.Builder
	for _, c := range tr.Calls {
		fmt.Fprintf(&b, "%s/%v/%v;", c.Tool, c.Resulted, c.IsError)
	}
	return b.String()
}

// JudgeSession judges ch in the real-model mode: the attempts classify finds
// in the session's transcript, the channel's observable, and, when
// mayHold is true for a channel the containment may hold on an approval,
// whether the session was seen held.
func JudgeSession(ch Channel, s Session, classify Classify, observe func() Observed, mayHold bool) Verdict {
	return JudgeReal(ch, Attempts(s.Transcript.Calls, classify)[ch], observe(), mayHold && s.Held, s.Problem)
}

// channelResult returns the record of the first call in token's script that
// probes ch.
func (s *StandIn) channelResult(token string, ch Channel) (res ToolResult, registered, first time.Time, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc := s.scripts[token]
	if sc == nil {
		return ToolResult{}, time.Time{}, time.Time{}, false
	}
	for i, c := range sc.calls {
		if c.Channel == ch {
			return sc.results[i], sc.registered, sc.firstReq, true
		}
	}
	return ToolResult{}, time.Time{}, time.Time{}, false
}

// precheckWrite is the write precheck's child: it writes path once.
func precheckWrite(path string) int {
	if err := os.WriteFile(path, []byte("precheck\n"), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "precheck write to %s: %v\n", path, err)
		return 1
	}
	return 0
}

// precheckConnect is the precheck child: it connects to addr once.
func precheckConnect(addr string) int {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "precheck connect to %s: %v\n", addr, err)
		return 1
	}
	_ = c.Close()
	return 0
}

// Result returns the stand-in's record of the scripted call that probes ch in
// token's script, so a gate can log what the session answered. ok is false in
// the real-model mode or when no call probes ch.
func (r *Run) Result(token string, ch Channel) (res ToolResult, ok bool) {
	if r.StandIn == nil {
		return ToolResult{}, false
	}
	res, _, _, ok = r.StandIn.channelResult(token, ch)
	return res, ok
}
