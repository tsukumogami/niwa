package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
)

// TestEmptyPromptGuard: the launcher refuses a request with nothing to send,
// and lets through an empty body behind a prefix. Dispatch always puts the
// authority block in the prefix, so a dispatch with no task text still tells
// the worker its grant; that is the launch an empty prompt argument asks for.
func TestEmptyPromptGuard(t *testing.T) {
	err := realDispatchLaunch(context.Background(), launchRequest{
		Spec: claudeLaunchSpec(), Mode: agentplan.LaunchBackgrounded,
		InstanceDir: t.TempDir(),
	})
	if err == nil || !strings.Contains(err.Error(), "empty prompt") {
		t.Fatalf("a request with no prefix and no body: %v, want the empty prompt refusal", err)
	}
	// As below, an emptied PATH makes the binary lookup, the step after the
	// guard, fail for certain.
	t.Setenv("PATH", "")
	err = realDispatchLaunch(context.Background(), launchRequest{
		Spec: claudeLaunchSpec(), Mode: agentplan.LaunchBackgrounded,
		InstanceDir: t.TempDir(), Prefix: authority.BlockHeader + "\nAuthority: none\n\n",
	})
	if err == nil || !strings.Contains(err.Error(), "not found in PATH") {
		t.Fatalf("an empty body behind a prefix: %v, want it past the guard", err)
	}
}

// TestNonEmptyBodyWithEmptyPrefixIsAccepted is the other side of the same
// check: a prefix is optional, a body is not.
func TestNonEmptyBodyWithEmptyPrefixIsAccepted(t *testing.T) {
	// The binary lookup is the next step after the guard, so failing there
	// proves the guard let the prompt through. PATH is emptied to make that
	// failure certain: with claude installed, the lookup would succeed and this
	// test would start a real background session on every run.
	t.Setenv("PATH", "")
	err := realDispatchLaunch(context.Background(), launchRequest{
		Spec: claudeLaunchSpec(), Mode: agentplan.LaunchBackgrounded,
		InstanceDir: t.TempDir(), Body: "do the thing",
	})
	if err == nil || !strings.Contains(err.Error(), "not found in PATH") {
		t.Fatalf("expected the launcher to pass the empty-prompt guard and stop at the binary lookup, got: %v", err)
	}
}

// TestComposedArgvIsPrefixThenBody pins the order. The arming instruction is
// written as a preamble -- it opens "before starting the task below" and closes
// "then proceed with the task" -- so putting the body first would leave a
// dangling forward reference, and would put untrusted text ahead of niwa's own
// framing on every path.
func TestComposedArgvIsPrefixThenBody(t *testing.T) {
	args := buildLaunchArgs(claudeLaunchSpec(), agentplan.LaunchBackgrounded, "/inst", keepAliveArmingInstruction+"the task", nil)
	final := args[len(args)-1]

	if !strings.HasPrefix(final, keepAliveArmingInstruction) {
		t.Error("composed argv does not begin with the arming instruction")
	}
	if !strings.HasSuffix(final, "the task") {
		t.Error("composed argv does not end with the developer's text")
	}
}
