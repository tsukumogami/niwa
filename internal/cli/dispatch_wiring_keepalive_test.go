package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// captureLaunchPrompt overrides the launch seam to record the final prompt the
// worker is launched with, alongside the passthrough argv.
//
// The prompt arrives in two pieces and the real launcher is what joins them, so
// this stub joins them the same way. Recording only the body would silently
// drop the keep-alive arming instruction and make every assertion below pass
// against a worker that was never armed.
//
// The authority block every dispatch puts first is left out, so these tests
// keep asserting the task and the keep-alive instruction exactly;
// dispatch_authority_block_test.go checks the block itself.
func captureLaunchPrompt(f *dispatchFakes, gotPrompt *string, gotPass *[]string) {
	dispatchLaunch = func(_ context.Context, req launchRequest) error {
		f.launchCalled++
		*gotPrompt = withoutAuthorityBlock(req.Prefix) + req.Body
		if gotPass != nil {
			*gotPass = withoutLineageSettingsQuiet(req.Passthrough)
		}
		return nil
	}
}

// withoutAuthorityBlock drops a leading authority block, up to and including
// the blank line that ends it, from a launch prefix.
func withoutAuthorityBlock(prefix string) string {
	if !strings.HasPrefix(prefix, authority.BlockHeader+"\n") {
		return prefix
	}
	if _, rest, ok := strings.Cut(prefix, "\n\n"); ok {
		return rest
	}
	return prefix
}

// Flag on + host remote-control on (niwa injects RC) => the fixed self-arm
// instruction is prepended to the task prompt, and the payload is exactly the
// constant plus the original prompt riding one argv element.
func TestDispatch_KeepAlive_FlagOn_RCInjected_Arms(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, hostRConDispatch)
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, "") // downstream unset -> RC injected
	var prompt string
	var pass []string
	captureLaunchPrompt(f, &prompt, &pass)
	dispatchKeepAlive = kaBoolPtr(true)

	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := keepAliveArmingInstruction + "do a thing"; prompt != want {
		t.Fatalf("launched prompt = %q, want the fixed arming constant prepended to the task", prompt)
	}
	if !hasRemoteControlSettings(pass) {
		t.Fatalf("RC injection must be unaffected by keep-alive; got passthrough %v", pass)
	}
	if strings.Contains(stderr, keepAliveNonRCWarning) {
		t.Fatalf("no non-RC warning expected when RC is on, got %q", stderr)
	}
	// Argv safety: the armed prompt stays the single final argv element.
	args := buildLaunchArgs(claudeLaunchSpec(), agentplan.LaunchBackgrounded, "/inst", prompt, pass)
	if args[len(args)-1] != keepAliveArmingInstruction+"do a thing" {
		t.Fatalf("armed prompt must ride one argv element; final element = %q", args[len(args)-1])
	}
}

// Flag on + remote-control decided DOWNSTREAM (instance settings set
// remoteControlAtStartup true, so niwa injects nothing) => still arms: the
// worker starts with RC either way.
func TestDispatch_KeepAlive_FlagOn_DownstreamRC_Arms(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, "") // no host config: nothing injected
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, `{"remoteControlAtStartup": true}`)
	var prompt string
	var pass []string
	captureLaunchPrompt(f, &prompt, &pass)
	dispatchKeepAlive = kaBoolPtr(true)

	if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(prompt, keepAliveArmingInstruction) {
		t.Fatalf("downstream RC must still arm keep-alive; prompt = %q", prompt)
	}
	if hasRemoteControlSettings(pass) {
		t.Fatalf("downstream-decided RC must not be injected; got %v", pass)
	}
}

// Flag on + NO remote control anywhere => a clear warning, no arming, and the
// dispatch still succeeds (R3: a no-op with a warning, never an error).
func TestDispatch_KeepAlive_FlagOn_NonRC_WarnsAndSkips(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, "")
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, "")
	var prompt string
	captureLaunchPrompt(f, &prompt, nil)
	dispatchKeepAlive = kaBoolPtr(true)

	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("keep-alive without RC must not fail the dispatch: %v", err)
	}
	if f.launchCalled != 1 {
		t.Fatalf("the worker must still launch; launchCalled = %d", f.launchCalled)
	}
	if prompt != "do a thing" {
		t.Fatalf("no arming without RC; prompt = %q, want the task unchanged", prompt)
	}
	if !strings.Contains(stderr, keepAliveNonRCWarning) {
		t.Fatalf("expected the non-RC warning on stderr, got %q", stderr)
	}
}

// Flag unset => nothing injected; the launched prompt is byte-identical to the
// task and no keep-alive warning appears, even with RC on.
func TestDispatch_KeepAlive_Unset_PromptUnchanged(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, hostRConDispatch)
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, "")
	var prompt string
	captureLaunchPrompt(f, &prompt, nil)

	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if prompt != "do a thing" {
		t.Fatalf("without --keep-alive the prompt must be byte-identical; got %q", prompt)
	}
	if strings.Contains(stderr, keepAliveNonRCWarning) {
		t.Fatalf("no keep-alive warning expected when not requested, got %q", stderr)
	}
}

// hostRCAndKeepAlive turns on both dispatch defaults: the worker starts with
// remote control AND keep-alive resolves on with no flag given.
const hostRCAndKeepAlive = "[global]\nremote_control_on_dispatch = true\nkeep_alive_on_dispatch = true\n"

// Host default on + no flag => arms (the [global] keep_alive_on_dispatch
// default fills exactly like the RC host default).
func TestDispatch_KeepAlive_HostDefaultOn_Arms(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, hostRCAndKeepAlive)
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, "")
	var prompt string
	captureLaunchPrompt(f, &prompt, nil)

	if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(prompt, keepAliveArmingInstruction) {
		t.Fatalf("host keep_alive_on_dispatch default must arm; prompt = %q", prompt)
	}
}

// --keep-alive=false overrides a host-on default (the flag wins in the OFF
// direction; force-on over host-off is covered by the flag-on tests, whose
// host config carries no keep_alive_on_dispatch).
func TestDispatch_KeepAlive_FlagFalse_OverridesHostOn(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, hostRCAndKeepAlive)
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, "")
	var prompt string
	captureLaunchPrompt(f, &prompt, nil)
	dispatchKeepAlive = kaBoolPtr(false)

	if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if prompt != "do a thing" {
		t.Fatalf("--keep-alive=false must override the host default; prompt = %q", prompt)
	}
}

// A downstream [claude.settings] keepAliveOnDispatch=false wins over a host-on
// default (default-fill semantics: the host default never overrides a decided
// downstream value), mirroring the RC downstream-off-wins shape.
func TestDispatch_KeepAlive_DownstreamOff_WinsOverHostOn(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, hostRCAndKeepAlive)
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, `{"keepAliveOnDispatch": false}`)
	var prompt string
	captureLaunchPrompt(f, &prompt, nil)

	if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if prompt != "do a thing" {
		t.Fatalf("downstream off must win over the host default; prompt = %q", prompt)
	}
}

// A downstream keepAliveOnDispatch=true arms even with the host default unset
// (the downstream layer is a real opt-in surface, not just an override).
func TestDispatch_KeepAlive_DownstreamOn_Arms(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, hostRConDispatch) // RC on, keep-alive unset at the host
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, `{"keepAliveOnDispatch": true}`)
	var prompt string
	captureLaunchPrompt(f, &prompt, nil)

	if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(prompt, keepAliveArmingInstruction) {
		t.Fatalf("a downstream keep-alive opt-in must arm; prompt = %q", prompt)
	}
}

// An armed dispatch records KeepAlive on the durable session mapping; the
// record carries the ARMED state, not the mere request.
func TestDispatch_KeepAlive_Armed_RecordedOnMapping(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, hostRConDispatch)
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, "")
	var prompt string
	captureLaunchPrompt(f, &prompt, nil)
	dispatchKeepAlive = kaBoolPtr(true)

	if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil {
		t.Fatalf("reading mapping: %v", err)
	}
	if !m.KeepAlive {
		t.Fatal("mapping.KeepAlive = false, want true for an armed dispatch")
	}
}

// A keep-alive REQUEST that could not arm (no RC) must not be recorded: the
// mapping stays byte-identical to a non-opted one (no keep_alive key).
func TestDispatch_KeepAlive_NonRC_NotRecordedOnMapping(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, "")
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, "")
	var prompt string
	captureLaunchPrompt(f, &prompt, nil)
	dispatchKeepAlive = kaBoolPtr(true)

	if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil {
		t.Fatalf("reading mapping: %v", err)
	}
	if m.KeepAlive {
		t.Fatal("mapping.KeepAlive = true, want false when arming was skipped (non-RC)")
	}
	raw, err := os.ReadFile(filepath.Join(root, ".niwa", "sessions", dispatchTestSessionID+".json"))
	if err != nil {
		t.Fatalf("reading raw mapping: %v", err)
	}
	if strings.Contains(string(raw), "keep_alive") {
		t.Fatalf("an unarmed dispatch's mapping must omit the keep_alive key, got:\n%s", raw)
	}
}

// Explicit --keep-alive=false => no arming and no warning, even with RC on.
func TestDispatch_KeepAlive_FlagFalse_NoArm(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	setHostConfig(t, hostRConDispatch)
	f := installDispatchFakes(t, root)
	provisionWithInstanceSettings(t, f, "")
	var prompt string
	captureLaunchPrompt(f, &prompt, nil)
	dispatchKeepAlive = kaBoolPtr(false)

	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if prompt != "do a thing" {
		t.Fatalf("--keep-alive=false must not arm; prompt = %q", prompt)
	}
	if strings.Contains(stderr, keepAliveNonRCWarning) {
		t.Fatalf("an explicit off is not a non-RC condition; no warning expected, got %q", stderr)
	}
}
