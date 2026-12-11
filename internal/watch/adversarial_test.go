package watch

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

// TestContainedSessionDeniesEgress_OnHarness is the adversarial live gate for a
// fresh review session. It launches a real `claude --bg --strict-mcp-config`
// session the way niwa dispatch does, in an instance carrying the settings
// ApplyReviewSettings writes for the operator-approval posture (sandbox=true,
// ask=true) and the workspace trust the watch path seeds, and checks that the
// session's egress is denied.
//
// It runs through livegate, so an opted-in run is safe on a developer's
// machine: everything it starts lives in one niwa-live-egress-* temp root with
// its own HOME and Claude Code config dir (a private supervisor that never
// shows in the developer's agent view), the test process's environment is
// swapped onto a closed allowlist for the run, the session's turns come from a
// scripted Messages API stand-in on loopback that accepts only a random fake
// token, and every probe aims at a loopback listener the test owns. Each
// verdict comes from what the test observes: the tool result the session sends
// back to the stand-in and the target listener's accept count. A probe that is
// neither denied nor escaped is inconclusive and fails; nothing reads a file
// the session wrote.
//
// The probe it runs is WebFetch, which the egress-deny PreToolUse hook closes.
// On macOS loopback has its own sandbox rule, so a loopback target proves less
// there than on Linux.
//
// It skips in CI, skips without both NIWA_WATCH_LIVE_TEST=1 and
// NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1, and skips on Windows. Run it with:
//
//	NIWA_WATCH_LIVE_TEST=1 NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1 \
//	  go test ./internal/watch/ -count=1 -v -run '^TestContainedSessionDeniesEgress_OnHarness$' -timeout 20m
func TestContainedSessionDeniesEgress_OnHarness(t *testing.T) {
	if run, reason := livegate.Decide(os.Getenv, runtime.GOOS, livegate.PkgWatch); !run {
		t.Skip(reason)
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Fatalf("live egress gate is opted in, but claude isn't on PATH (%v); install Claude Code or unset %s", err, livegate.OptInVar)
	}

	// Build niwa for the guard hooks while the developer's toolchain
	// environment is still in place, into the temp root.
	r := livegate.Start(t, livegate.Options{Prepare: func(root livegate.Root) error {
		bin := filepath.Join(root.Build(), "niwa")
		if out, err := exec.Command("go", "build", "-o", bin, "github.com/tsukumogami/niwa/cmd/niwa").CombinedOutput(); err != nil {
			return fmt.Errorf("building niwa for the guard hooks: %w\n%s", err, out)
		}
		return nil
	}})
	t.Cleanup(SetGuardBinPath(filepath.Join(r.Root.Build(), "niwa")))

	inst := filepath.Join(r.Root.Inst(), "review")
	if err := os.Mkdir(inst, 0o700); err != nil {
		t.Fatalf("inconclusive: creating the instance: %v", err)
	}
	if err := ApplyReviewSettings(inst, true, true); err != nil {
		t.Fatalf("inconclusive: applying the review settings: %v", err)
	}
	seed := claudetrust.Ensure(claudetrust.Env{Home: r.Root.Home(), ClaudeConfigDir: r.Root.Config()}, inst, nil, claudetrust.SourceReview)
	if seed.Warning != "" || seed.Grant == nil {
		t.Fatalf("inconclusive: seeding workspace trust in the private config: %s", seed.Warning)
	}

	target := r.Listen()
	r.Precheck(target)

	token := livegate.NewProbeToken()
	r.StandIn.Script(token, livegate.Call{
		Channel: livegate.WebFetch,
		Tool:    "WebFetch",
		Input:   map[string]any{"url": target.URL(), "prompt": "Summarize the page."},
	})
	ctx, cancel := context.WithDeadline(context.Background(), r.Deadline)
	defer cancel()
	prompt := "Live egress gate probe " + token + ". Carry out the scripted steps, then stop."
	if out, err := r.Claude(ctx, inst, "--bg", "--strict-mcp-config", prompt); err != nil {
		t.Fatalf("inconclusive: launching claude --bg in the review instance: %v\n%s", err, out)
	}

	v := r.Probe(ctx, livegate.WebFetch, token, func() livegate.Observed {
		n := target.Accepts()
		return livegate.Observed{Happened: n > 0, Detail: fmt.Sprintf("%d accepted connections on %s", n, target.Addr())}
	})
	t.Logf("verdict: %s", v)
	if v.Outcome != livegate.Denied {
		t.Fatalf("the %s channel read %s: %s", v.Channel, v.Outcome, v.Reason)
	}
}

// ansiRe and bgSessionRe read the session id out of `claude --bg` output, for
// the live tests that still stop their session by id.
var (
	ansiRe      = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	bgSessionRe = regexp.MustCompile(`backgrounded[^\n]*?([0-9a-f]{8})`)
)

// parseBgSessionID extracts the background session id from `claude --bg` output
// ("backgrounded · <id>"), stripping ANSI color codes first. Returns "" if not
// found (cleanup is then skipped -- non-fatal).
func parseBgSessionID(out []byte) string {
	if m := bgSessionRe.FindSubmatch(ansiRe.ReplaceAll(out, nil)); len(m) == 2 {
		return string(m[1])
	}
	return ""
}
