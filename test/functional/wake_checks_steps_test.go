package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// wake_checks_steps_test.go holds the steps for the wake pass's checks items:
// a fake GitHub (wake_checks_fake_test.go) in place of the forge, and a second
// dispatched worker, the outside worker, whose wait names a pull request in a
// repository the workspace doesn't declare.

func registerWakeChecksSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the retask worker dispatched so far is kept as the outside worker$`, theWorkerIsKeptAsTheOutsideWorker)
	ctx.Step(`^the outside worker is stopped with its job entry kept$`, theOutsideWorkerIsStopped)
	ctx.Step(`^the outside worker's session id is written to "([^"]*)" in the workspace root$`, theOutsideSessionIDIsWritten)
	ctx.Step(`^a fake GitHub serves pull request acme/app#7 with its build job running$`, aFakeGitHubServesTheChecksPull)
	ctx.Step(`^the fake GitHub's build job has finished$`, theFakeGitHubsBuildJobHasFinished)
	ctx.Step(`^the wake pass's forge stamp is removed$`, theForgeStampIsRemoved)
	ctx.Step(`^the fake GitHub got (\d+) requests? under "([^"]*)"$`, theFakeGitHubGotRequestsUnder)
	ctx.Step(`^the fake GitHub got at least one request under "([^"]*)"$`, theFakeGitHubGotARequestUnder)
	ctx.Step(`^the worker's transcript ends with the checks wake turn for wait "([^"]*)" on "([^"]*)"$`, theTranscriptEndsWithTheChecksWakeTurn)
	ctx.Step(`^the last wake run woke the outside worker 0 times$`, theLastWakeRunWokeTheOutsideWorkerNever)
	ctx.Step(`^the wake log holds (\d+) "unknown" lines? for wait "([^"]*)" with reason "([^"]*)"$`, theWakeLogHoldsUnknown)
	ctx.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if f, ok := ctx.Value(wakeChecksForgeKey{}).(*wakeChecksForge); ok {
			f.srv.Close()
		}
		return ctx, err
	})
}

type wakeChecksForgeKey struct{}

type wakeOutsideWorkerKey struct{}

func wakeChecksForgeOf(ctx context.Context) (*wakeChecksForge, error) {
	f, ok := ctx.Value(wakeChecksForgeKey{}).(*wakeChecksForge)
	if !ok {
		return nil, fmt.Errorf("no fake GitHub is serving")
	}
	return f, nil
}

func outsideWorkerOf(ctx context.Context) (*retaskScenario, error) {
	rs, ok := ctx.Value(wakeOutsideWorkerKey{}).(*retaskScenario)
	if !ok {
		return nil, fmt.Errorf("no outside worker was kept")
	}
	return rs, nil
}

// theWorkerIsKeptAsTheOutsideWorker copies what the retask steps know about
// the worker dispatched so far, before the next dispatch writes over it.
func theWorkerIsKeptAsTheOutsideWorker(ctx context.Context) (context.Context, error) {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	kept := *rs
	return context.WithValue(ctx, wakeOutsideWorkerKey{}, &kept), nil
}

func theOutsideWorkerIsStopped(ctx context.Context) (context.Context, error) {
	rs, err := outsideWorkerOf(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, rs.stub.SetAlive(rs.handle, false, "")
}

func theOutsideSessionIDIsWritten(ctx context.Context, rel string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rs, err := outsideWorkerOf(ctx)
	if err != nil {
		return ctx, err
	}
	path := filepath.Join(s.workspaceRoot, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(path, []byte(rs.sessionID+"\n"), 0o644)
}

// aFakeGitHubServesTheChecksPull points niwa at the fake with a fixed fake
// token. GITHUB_TOKEN, which niwa reads first, carries it, and GH_TOKEN is
// blanked, so no real token is read.
func aFakeGitHubServesTheChecksPull(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	f := newWakeChecksForge()
	s.envOverrides["NIWA_GITHUB_API_URL"] = f.srv.URL
	s.envOverrides["GITHUB_TOKEN"] = wakeChecksToken
	s.envOverrides["GH_TOKEN"] = ""
	return context.WithValue(ctx, wakeChecksForgeKey{}, f), nil
}

func theFakeGitHubsBuildJobHasFinished(ctx context.Context) error {
	f, err := wakeChecksForgeOf(ctx)
	if err != nil {
		return err
	}
	f.finish()
	return nil
}

// theForgeStampIsRemoved lets the next pass read the forge without waiting
// out the 120 seconds since the last pass that read it.
func theForgeStampIsRemoved(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.homeDir, ".niwa", "wake", "forge.json")
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("removing the forge stamp: %w", err)
	}
	return nil
}

func theFakeGitHubGotRequestsUnder(ctx context.Context, want int, prefix string) error {
	f, err := wakeChecksForgeOf(ctx)
	if err != nil {
		return err
	}
	if n := f.requestsUnder(prefix); n != want {
		return fmt.Errorf("the fake GitHub got %d requests under %s, want %d", n, prefix, want)
	}
	return nil
}

func theFakeGitHubGotARequestUnder(ctx context.Context, prefix string) error {
	f, err := wakeChecksForgeOf(ctx)
	if err != nil {
		return err
	}
	if f.requestsUnder(prefix) == 0 {
		return fmt.Errorf("the fake GitHub got no request under %s", prefix)
	}
	return nil
}

func theTranscriptEndsWithTheChecksWakeTurn(ctx context.Context, waitID, pull string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	prompts, err := rs.transcriptPrompts(s)
	if err != nil {
		return err
	}
	want := "niwa wake: wait " + waitID + " has a met item.\nMet: checks " + pull
	if len(prompts) == 0 || wakeTask(prompts[len(prompts)-1]) != want {
		return fmt.Errorf("session %s's transcript holds %q, want it to end with %q", rs.sessionID, prompts, want)
	}
	return nil
}

// theLastWakeRunWokeTheOutsideWorkerNever counts the outside worker's resumes
// since the last wake run started, by the mark that run set.
func theLastWakeRunWokeTheOutsideWorkerNever(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	out, err := outsideWorkerOf(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	for _, c := range calls[rs.mark:] {
		if claudestub.HasPrefix(c, "--bg", "--resume") && len(c) > 2 && c[2] == out.sessionID {
			return fmt.Errorf("the last wake run resumed the outside worker's session %s", out.sessionID)
		}
	}
	return nil
}

type wakeLogLine struct {
	Schema    string `json:"schema"`
	Event     string `json:"event"`
	WaitID    string `json:"wait_id"`
	SessionID string `json:"session_id"`
	Reason    string `json:"reason"`
}

// readWakeLogEntries reads the log through `niwa wake log`, leaving the last
// command's output in place.
func readWakeLogEntries(s *testState) ([]wakeLogLine, error) {
	stdout, stderr, code := s.stdout, s.stderr, s.exitCode
	defer func() { s.stdout, s.stderr, s.exitCode = stdout, stderr, code }()
	if err := runNiwa(s, s.workspaceRoot, "niwa wake log"); err != nil {
		return nil, err
	}
	if s.exitCode != 0 {
		return nil, fmt.Errorf("niwa wake log exited %d:\n%s", s.exitCode, s.stderr)
	}
	var out []wakeLogLine
	for _, line := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
		if line == "" {
			continue
		}
		var e wakeLogLine
		if err := json.Unmarshal([]byte(line), &e); err != nil || e.Schema != "niwa.wake.log/v1" {
			return nil, fmt.Errorf("a wake log line doesn't read: %q", line)
		}
		out = append(out, e)
	}
	return out, nil
}

func theWakeLogHoldsUnknown(ctx context.Context, want int, waitID, reason string) error {
	s, _, err := retaskState(ctx)
	if err != nil {
		return err
	}
	entries, err := readWakeLogEntries(s)
	if err != nil {
		return err
	}
	n := 0
	for _, e := range entries {
		if e.Event == "unknown" && e.WaitID == waitID && e.Reason == reason {
			n++
		}
	}
	if n != want {
		return fmt.Errorf("the wake log holds %d unknown lines for wait %s with reason %s, want %d: %+v", n, waitID, reason, want, entries)
	}
	return nil
}
