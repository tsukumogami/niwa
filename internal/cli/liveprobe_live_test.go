//go:build live

package cli

// liveprobe_live_test.go is what the wake's live probes share: the real
// claude, run inside a livegate temp root with its own home, Claude Code
// configuration and supervisor, and answered by livegate's scripted model
// stand-in. So a probe needs no Claude Code login and no network, and it
// never lists, stops or writes to a session, a login or a ~/.niwa outside
// that root. The teardown livegate registers stops everything under the root
// and removes it, on success, failure and interrupt.
//
// The stand-in plays the model: it makes the tool calls a probe scripts, in
// order, whatever the prompt says. What a probe sees is Claude Code's own
// behaviour around those calls. It shows nothing about what a real model
// would choose to do. livegate's real-model mode
// (NIWA_WATCH_LIVE_TEST_REAL_MODEL) runs the same probes on a real model, which follows the prompts instead.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

// liveProbe is one probe's run: its temp root, the claude and environment
// everything starts with, and where Claude Code keeps its jobs there.
type liveProbe struct {
	run     *livegate.Run
	claude  string
	niwa    string // the niwa built from this checkout
	env     []string
	home    string
	jobsDir string
}

// startLiveProbe makes every check that comes before a session is started,
// starts the livegate run and returns the probe. It refuses, having started
// nothing, without NIWA_LIVE_DISPOSABLE=1, with less than budget left before
// go test's -timeout, with no claude on the PATH the test binary started
// with, and on a Claude Code older than the oldest one retask acts on.
// permissionMode is livegate's Options.UserPermissionMode.
func startLiveProbe(t *testing.T, budget time.Duration, permissionMode string) *liveProbe {
	t.Helper()
	if os.Getenv("NIWA_LIVE_DISPOSABLE") != "1" {
		t.Fatal("refusing to start: this probe starts, stops and removes real Claude Code sessions, so it runs only in a throwaway machine. Run it inside a local VM with NIWA_LIVE_DISPOSABLE=1; nothing was started")
	}
	if dl, ok := t.Deadline(); ok && time.Until(dl) < budget {
		t.Fatalf("refusing to start: the probe needs %s and go test's -timeout leaves %s; pass -timeout 40m. Nothing was started", budget, time.Until(dl).Round(time.Second))
	}
	if lookPathIn("claude", preStubPath) == "" {
		t.Fatal("refusing to start: claude isn't on the PATH the test started with; nothing was started")
	}
	// TestMain put stub agents first on PATH; livegate links the real claude
	// from the PATH the test binary started with.
	t.Setenv("PATH", preStubPath)
	run := livegate.Start(t, livegate.Options{
		UserPermissionMode: permissionMode,
		Prepare: func(root livegate.Root) error {
			build := exec.Command("go", "build", "-o", filepath.Join(root.Build(), "niwa"), "github.com/tsukumogami/niwa/cmd/niwa")
			build.Env = preStubEnv // the build cache the test binary itself was built with
			if out, err := build.CombinedOutput(); err != nil {
				return fmt.Errorf("building niwa: %w\n%s", err, out)
			}
			return nil
		},
	})
	p := &liveProbe{
		run:    run,
		claude: filepath.Join(run.Root.Bin(), "claude"),
		niwa:   filepath.Join(run.Root.Build(), "niwa"),
		env:    run.Env.List(),
		home:   run.Root.Home(),
	}
	out, err := p.claudeCmd("--version").Output()
	ver, ok := parseClaudeVersion(string(out))
	if err != nil || !ok {
		t.Fatalf("refusing to start: claude --version can't be read (%v); no session was started", err)
	}
	if versionBefore(ver, retaskMinClaudeVersion) {
		t.Fatalf("refusing to start: Claude Code %d.%d.%d is older than %d.%d.%d, the oldest the wake acts on; no session was started",
			ver[0], ver[1], ver[2], retaskMinClaudeVersion[0], retaskMinClaudeVersion[1], retaskMinClaudeVersion[2])
	}
	t.Logf("Claude Code version: %s; %s", strings.TrimSpace(string(out)), run.Mode)
	// livegate put the process on the run's environment, so this is the
	// run's CLAUDE_CONFIG_DIR.
	p.jobsDir = removal.RecordStoreRoot(claudeLaunchSpec().Records, p.home, os.Getenv)
	if !run.Root.Contains(p.jobsDir) {
		t.Fatalf("refusing to start: Claude Code's jobs directory resolves to %q, outside the probe's own root; no session was started", p.jobsDir)
	}
	rows, err := p.list()
	if err != nil {
		t.Fatalf("refusing to start: %v; no session was started", err)
	}
	if len(rows) > 0 {
		t.Fatalf("refusing to start: Claude Code lists %d session(s) in the probe's own root, which should be empty; no session was started", len(rows))
	}
	return p
}

func (p *liveProbe) claudeCmd(args ...string) *exec.Cmd {
	cmd := exec.Command(p.claude, args...)
	cmd.Dir = p.run.Root.Path
	cmd.Env = p.env
	return cmd
}

// list reads Claude Code's listing with the decoder retask uses.
func (p *liveProbe) list() ([]removalpass.ClaudeSessionRow, error) {
	out, err := p.claudeCmd("agents", "--json", "--all").Output()
	if err != nil {
		return nil, fmt.Errorf("claude agents --json --all: %v", err)
	}
	rows, err := removalpass.DecodeClaudeRows(out)
	if err != nil {
		return nil, fmt.Errorf("claude agents --json --all can't be decoded: %v", err)
	}
	return rows, nil
}

// script registers calls with the stand-in and returns prompt with the token
// that finds them. In the real-model mode there is no script and the prompt
// alone says what to do.
func (p *liveProbe) script(prompt string, calls ...livegate.Call) (withToken, token string) {
	token = livegate.NewProbeToken()
	if p.run.StandIn != nil {
		p.run.StandIn.Script(token, calls...)
	}
	return prompt + " (Probe token " + token + ", which needs no action.)", token
}

// scripted is the stand-in's record of token's calls, nil in the real-model
// mode.
func (p *liveProbe) scripted(token string) []livegate.ToolResult {
	if p.run.StandIn == nil {
		return nil
	}
	results, _, _ := p.run.StandIn.Results(token)
	return results
}

// scriptProblem says why one of token's calls couldn't be made, such as a tool
// the session never offered. A probe with one saw nothing about that call, so
// it reports not observed rather than a result.
func (p *liveProbe) scriptProblem(token string) error {
	for i, r := range p.scripted(token) {
		if r.Problem != "" {
			return fmt.Errorf("scripted call %d: %s", i+1, r.Problem)
		}
	}
	return nil
}

// scriptAnswered reports nil once every call of token's script was made and
// answered without an error.
func (p *liveProbe) scriptAnswered(token string) error {
	if err := p.scriptProblem(token); err != nil {
		return err
	}
	for i, r := range p.scripted(token) {
		switch {
		case !r.Dispatched:
			return fmt.Errorf("scripted call %d was never made", i+1)
		case !r.Arrived:
			return fmt.Errorf("scripted call %d got no result", i+1)
		case r.IsError:
			return errors.New("scripted call " + fmt.Sprint(i+1) + " was answered with an error")
		}
	}
	return nil
}
