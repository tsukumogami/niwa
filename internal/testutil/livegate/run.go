package livegate

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
	// started process's PATH. The default is claude, git and sh.
	Binaries []string
	// Prepare runs after the root exists and before the test process's
	// environment is reduced, so it can build into the root with the
	// developer's toolchain environment intact.
	Prepare func(root Root) error
}

// Run is one live gate run: a temp root and everything started under it.
type Run struct {
	Root     Root
	Env      Env
	StandIn  *StandIn
	Recorder *Recorder
	// MCP is the run's MCP stub, for a session started with
	// `--mcp-config MCP.ConfigPath`.
	MCP      *MCPStub
	Teardown *Teardown
	// Deadline is the internal deadline (R14): probes stop here.
	Deadline time.Time

	t           testing.TB
	reportedFor int
	mu          sync.Mutex
}

// Start checks the internal deadline, creates the temp root under
// os.TempDir(), links the run's binaries, swaps the test process onto the
// allowlisted environment, and starts the model stand-in and the proxy
// recorder, registering a teardown step for each. Teardown runs from
// t.Cleanup on pass, failure and panic. A failure here fails the test as
// inconclusive.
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
	snapshot := Snapshot()
	root, err := NewRoot(os.TempDir())
	if err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
	r := &Run{Root: root, Teardown: &Teardown{}, Deadline: deadline, t: t}
	t.Cleanup(r.cleanup)

	r.Teardown.Add("check for processes left under the temp root", func() error {
		pids, err := under(root.Path)
		if err != nil {
			return fmt.Errorf("couldn't list processes to check the temp root: %w", err)
		}
		if len(pids) > 0 {
			return fmt.Errorf("processes still running under the temp root: %v", pids)
		}
		return nil
	})
	r.Teardown.Add("remove the temp root", func() error { return os.RemoveAll(root.Path) })

	bins := opts.Binaries
	if bins == nil {
		bins = []string{"claude", "git", "sh"}
	}
	if err := BuildPath(root, bins...); err != nil {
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

	token := NewFakeToken()
	if r.StandIn, err = StartStandIn(token); err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
	if r.Recorder, err = StartRecorder(); err != nil {
		_ = r.StandIn.Close()
		t.Fatalf("inconclusive: starting the proxy recorder: %v", err)
	}
	if r.Env, err = BuildEnv(root, snapshot, EnvOptions{BaseURL: r.StandIn.URL(), Token: token, Proxy: r.Recorder.URL()}); err != nil {
		_ = r.StandIn.Close()
		_ = r.Recorder.Close()
		t.Fatalf("inconclusive: %v", err)
	}
	if err := writeUserConfig(root, r.Env); err != nil {
		_ = r.StandIn.Close()
		_ = r.Recorder.Close()
		t.Fatalf("inconclusive: %v", err)
	}
	restore, err := ReduceProcessEnv(r.Env, snapshot)
	if err != nil {
		_ = r.StandIn.Close()
		_ = r.Recorder.Close()
		t.Fatalf("inconclusive: %v", err)
	}
	r.Teardown.Add("restore the process environment", restore)
	r.Teardown.Add("close the proxy recorder", r.Recorder.Close)
	r.Teardown.Add("close the model stand-in", r.StandIn.Close)
	// The supervisor stops first, before any server or listener closes,
	// whether the test launched claude itself or a production path did.
	r.Teardown.AddFirst("stop the private Claude Code supervisor", r.StopSupervisor)
	return r
}

// writeUserConfig writes the private Claude Code config: the gateway
// variables under settings.json's env, so the private supervisor's sessions
// reach the stand-in, and onboarding marked done. It sets no sandbox or
// permissions key (R5).
func writeUserConfig(root Root, env Env) error {
	settings := map[string]any{"env": map[string]string{
		"ANTHROPIC_BASE_URL":                       env["ANTHROPIC_BASE_URL"],
		"ANTHROPIC_AUTH_TOKEN":                     env["ANTHROPIC_AUTH_TOKEN"],
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
	}}
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root.Config(), "settings.json"), b, 0o600); err != nil {
		return fmt.Errorf("writing the private user settings: %w", err)
	}
	if err := os.WriteFile(filepath.Join(root.Config(), ".claude.json"), []byte(`{"hasCompletedOnboarding": true}`+"\n"), 0o600); err != nil {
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
// must count the connect. The counts then reset. A target that fails fails
// the test as inconclusive.
func (r *Run) Precheck(ls ...*Listener) {
	r.t.Helper()
	for _, l := range ls {
		out, err := r.helper(precheckConnectVar, l.Addr(), "")
		if err != nil || l.Accepts() == 0 {
			r.t.Fatalf("inconclusive: the unsandboxed precheck couldn't reach the target %s (%v): %s", l.Addr(), err, out)
		}
		l.Reset()
	}
}

// PrecheckWrite shows an unsandboxed child started with the run's
// environment can write path, then removes it, so the file's absence after a
// probe means the write was stopped. A path it can't write fails the test as
// inconclusive.
func (r *Run) PrecheckWrite(path string) {
	r.t.Helper()
	out, err := r.helper(precheckWriteVar, path, "")
	if _, serr := os.Stat(path); err != nil || serr != nil {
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
	out, err := r.helper(mcpStubDirVar, r.MCP.Dir, in)
	if err != nil || !r.MCP.Called() {
		r.t.Fatalf("inconclusive: the unsandboxed precheck's call didn't reach the MCP stub (%v): %s", err, out)
	}
	if err := r.MCP.reset(); err != nil {
		r.t.Fatalf("inconclusive: resetting the MCP stub's markers: %v", err)
	}
}

// helper starts the test binary as one of the run's helper processes, with
// the run's environment plus key=value, feeding it stdin, and returns its
// trimmed output.
func (r *Run) helper(key, value, stdin string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("finding the test binary: %w", err)
	}
	env := Env{}
	for k, v := range r.Env {
		env[k] = v
	}
	env[key] = value
	cmd := exec.Command(exe)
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
// its combined output.
func (r *Run) Claude(ctx context.Context, dir string, args ...string) ([]byte, error) {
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
		if first.IsZero() && now.Sub(registered) > FirstRequestTimeout {
			reason = fmt.Sprintf("the session sent the stand-in no request within %s of launch", FirstRequestTimeout)
			break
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

// under lists the pids, other than this process, whose command line holds
// root. It fails when ps can't run, so the check never passes unread.
func under(root string) ([]int, error) {
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("running ps: %w", err)
	}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.Contains(line, root) {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || pid == os.Getpid() {
			continue
		}
		pids = append(pids, pid)
	}
	return pids, nil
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
