package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/sandboxbin"
)

func TestValidateApplyProfileArgs(t *testing.T) {
	// Canonical, since the elevated child refuses a path through a link and
	// macOS's temp dir lives under /var, a link to /private/var.
	realFile := filepath.Join(canonicalTempDir(t), "bwrap")
	if err := os.WriteFile(realFile, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("seeding temp bwrap: %v", err)
	}

	cases := []struct {
		name      string
		isRoot    bool
		bwrapPath string
		wantErr   bool
	}{
		// The elevated child must be root -- a non-root child is a misuse.
		{"not root", false, realFile, true},
		// Root but no path: nothing to install for.
		{"root empty path", true, "", true},
		// Root and a nonexistent path: the parent-resolved binary must exist.
		{"root nonexistent path", true, filepath.Join(t.TempDir(), "missing"), true},
		// Root and a real file: the only valid case.
		{"root real file", true, realFile, false},
		// A symlink's own name: AppArmor attaches by the resolved file, so a
		// profile written for the link would never apply.
		{"root symlink path", true, linkTo(t, realFile), true},
		{"root relative path", true, "bwrap", true},
	}
	for _, tc := range cases {
		err := validateApplyProfileArgs(tc.isRoot, tc.bwrapPath)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: validateApplyProfileArgs(%v, %q) err = %v, wantErr = %v",
				tc.name, tc.isRoot, tc.bwrapPath, err, tc.wantErr)
		}
	}
}

func linkTo(t *testing.T, target string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "bwrap")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

// sandboxHost puts a fake bwrap and socat on PATH, the bwrap behind a symlink
// as tsuku's current/ directory has it, points the profile path at a temp file
// and stubs the probe. It returns the resolved bwrap and the profile path.
func sandboxHost(t *testing.T, capable bool) (bwrap, profile string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("setup-sandbox's AppArmor path is Linux-only")
	}
	if os.Geteuid() == 0 {
		t.Skip("setup-sandbox refuses to run as root")
	}
	real := filepath.Join(t.TempDir(), "bubblewrap-0.13.1", "bin")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bwrap", "socat"} {
		if err := os.WriteFile(filepath.Join(real, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	current := t.TempDir()
	for _, name := range []string{"bwrap", "socat"} {
		if err := os.Symlink(filepath.Join(real, name), filepath.Join(current, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", current)
	resolved, err := filepath.EvalSymlinks(filepath.Join(real, "bwrap"))
	if err != nil {
		t.Fatal(err)
	}

	profile = filepath.Join(t.TempDir(), "niwa-bwrap")
	prevPath, prevProbe, prevPrompt := apparmorProfilePath, probeNetns, canPromptForSudo
	apparmorProfilePath = profile
	canPromptForSudo = func() bool { return false }
	var probed []string
	probeNetns = func(_ context.Context, p string) bool {
		probed = append(probed, p)
		return capable
	}
	t.Cleanup(func() {
		apparmorProfilePath, probeNetns, canPromptForSudo = prevPath, prevProbe, prevPrompt
		for _, p := range probed {
			if p != resolved {
				t.Errorf("the probe ran %s, not the resolved bwrap %s", p, resolved)
			}
		}
	})
	return resolved, profile
}

func runSetupSandboxForTest(t *testing.T) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(""))
	err := runSetupSandboxLinux(context.Background(), cmd)
	return out.String(), err
}

// TestSetupSandboxAlreadyCoveredChangesNothing: run again on a host whose
// profile already covers the bwrap niwa resolves, setup-sandbox says so and
// leaves the profile alone.
func TestSetupSandboxAlreadyCoveredChangesNothing(t *testing.T) {
	bwrap, profile := sandboxHost(t, true)
	content := apparmorBwrapProfile(bwrapAttachment(bwrap))
	if err := os.WriteFile(profile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(profile)

	out, err := runSetupSandboxForTest(t)
	if err != nil {
		t.Fatalf("setup-sandbox failed: %v\n%s", err, out)
	}
	for _, want := range []string{"already covers", bwrap, "Nothing changed"} {
		if !strings.Contains(out, want) {
			t.Errorf("output doesn't say %q:\n%s", want, out)
		}
	}
	after, _ := os.Stat(profile)
	data, _ := os.ReadFile(profile)
	if string(data) != content || !after.ModTime().Equal(before.ModTime()) {
		t.Error("the profile changed")
	}
}

// TestSetupSandboxNamesAStaleProfile: when the installed profile names a bwrap
// that isn't the one niwa resolves (a bubblewrap upgrade under an exact-path
// profile), setup-sandbox says which profile, the binary it covers, the binary
// niwa resolved, and how to fix it.
func TestSetupSandboxNamesAStaleProfile(t *testing.T) {
	bwrap, profile := sandboxHost(t, false)
	old := "/home/u/.tsuku/tools/bubblewrap-0.12.0/bin/bwrap"
	if err := os.WriteFile(profile, []byte(apparmorBwrapProfile(old)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runSetupSandboxForTest(t)
	if err == nil {
		t.Fatalf("setup-sandbox succeeded with no terminal to elevate on:\n%s", out)
	}
	for _, want := range []string{profile, old, bwrap, "niwa setup-sandbox", "--bwrap-path " + bwrap} {
		if !strings.Contains(out, want) {
			t.Errorf("output doesn't name %q:\n%s", want, out)
		}
	}
}

// TestSetupSandboxUpdatesANarrowerProfile: on a capable host whose profile an
// earlier niwa attached to the exact versioned path, setup-sandbox offers to
// rewrite it with the version glob niwa attaches now, rather than calling the
// host done and leaving the next bubblewrap upgrade to break it.
func TestSetupSandboxUpdatesANarrowerProfile(t *testing.T) {
	bwrap, profile := sandboxHost(t, true)
	prev := bwrapAttachment
	glob := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(bwrap))), "bubblewrap-*", "bin", "bwrap")
	bwrapAttachment = func(string) string { return glob }
	t.Cleanup(func() { bwrapAttachment = prev })
	if err := os.WriteFile(profile, []byte(apparmorBwrapProfile(bwrap)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runSetupSandboxForTest(t)
	if err == nil {
		t.Fatalf("setup-sandbox reported nothing to do:\n%s", out)
	}
	for _, want := range []string{"is attached to " + bwrap, glob, "profile niwa-bwrap " + glob} {
		if !strings.Contains(out, want) {
			t.Errorf("output doesn't say %q:\n%s", want, out)
		}
	}
}

// TestWatchPreflightRefusesALoosenedGlob covers a glob profile whose tsuku
// tree stops being private after setup-sandbox wrote it: the preflight
// refuses and names the command that narrows it, and setup-sandbox, run
// again, offers the exact path.
func TestWatchPreflightRefusesALoosenedGlob(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("setup-sandbox's AppArmor path is Linux-only")
	}
	if os.Geteuid() == 0 {
		t.Skip("setup-sandbox refuses to run as root")
	}
	prevPath, prevProbe, prevPrompt := apparmorProfilePath, probeNetns, canPromptForSudo
	apparmorProfilePath = filepath.Join(t.TempDir(), "niwa-bwrap")
	canPromptForSudo = func() bool { return false }
	probeNetns = func(context.Context, string) bool { return true }
	t.Cleanup(func() { apparmorProfilePath, probeNetns, canPromptForSudo = prevPath, prevProbe, prevPrompt })

	tools := filepath.Join(t.TempDir(), "tools")
	bin := filepath.Join(tools, "bubblewrap-0.13.1", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{tools, filepath.Dir(bin), bin} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"bwrap", "socat"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	bwrap, err := filepath.EvalSymlinks(filepath.Join(bin, "bwrap"))
	if err != nil {
		t.Fatal(err)
	}
	glob := bwrapAttachment(bwrap)
	if !strings.Contains(glob, "*") {
		t.Fatalf("a private tsuku tree got the exact path %q", glob)
	}
	if err := os.WriteFile(apparmorProfilePath, []byte(apparmorBwrapProfile(glob)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkSandboxCapability(context.Background()); err != nil {
		t.Fatalf("private tree under a glob profile: %v", err)
	}

	if err := os.Chmod(bin, 0o775); err != nil {
		t.Fatal(err)
	}
	err = checkSandboxCapability(context.Background())
	if err == nil {
		t.Fatal("the preflight passed a glob profile over a group-writable tree")
	}
	for _, want := range []string{apparmorProfilePath, glob, "no longer owned by one user", "niwa setup-sandbox"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't name %q: %v", want, err)
		}
	}

	out, err := runSetupSandboxForTest(t)
	if err == nil {
		t.Fatal("setup-sandbox without a terminal installed a profile")
	}
	if !strings.Contains(out, "narrowing it to "+bwrap) || !strings.Contains(out, apparmorBwrapProfile(bwrap)) {
		t.Errorf("setup-sandbox didn't offer the exact path:\n%s", out)
	}
}

// TestWatchPreflightNamesAStaleProfile: the `niwa watch` preflight probes the
// bwrap setup-sandbox resolves, and when that probe fails under a profile
// written for another binary, its refusal names the profile, the binary it
// covers, the binary niwa resolved and the command that fixes it.
func TestWatchPreflightNamesAStaleProfile(t *testing.T) {
	bwrap, profile := sandboxHost(t, false)
	// The preflight runs the binary itself: make it fail as a bwrap the
	// kernel refuses would.
	if err := os.WriteFile(bwrap, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := "/home/u/.tsuku/tools/bubblewrap-0.12.0/bin/bwrap"
	if err := os.WriteFile(profile, []byte(apparmorBwrapProfile(old)), 0o644); err != nil {
		t.Fatal(err)
	}
	err := checkSandboxCapability(context.Background())
	if err == nil {
		t.Fatal("the preflight passed a bwrap that exits 1")
	}
	for _, want := range []string{profile, old, bwrap, "niwa setup-sandbox"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't name %q: %v", want, err)
		}
	}

	// Covered by the profile, the same failure gets the generic refusal,
	// naming the binary it ran.
	if err := os.WriteFile(profile, []byte(apparmorBwrapProfile(bwrap)), 0o644); err != nil {
		t.Fatal(err)
	}
	err = checkSandboxCapability(context.Background())
	if err == nil || strings.Contains(err.Error(), "doesn't cover") || !strings.Contains(err.Error(), bwrap) {
		t.Errorf("covered: got %v", err)
	}
}

// TestWatchPreflightRefusesAnotherTsukuHome: a niwa installed under a second
// tsuku home resolves that home's bwrap, which a profile setup-sandbox wrote
// for ~/.tsuku doesn't cover. The pass still refuses and never plans a
// sandboxed launch, but the refusal says the profile covers only the bwrap it
// was installed for, names the bwrap niwa resolved and gives the real
// choices, rather than sending the person to setup-sandbox, which would move
// the one-attachment profile off ~/.tsuku. setup-sandbox, run from that home,
// says the move drops the path the profile covers now.
func TestWatchPreflightRefusesAnotherTsukuHome(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("setup-sandbox's AppArmor path is Linux-only")
	}
	if os.Geteuid() == 0 {
		t.Skip("setup-sandbox refuses to run as root")
	}
	prevPath, prevProbe, prevPrompt, prevCheck := apparmorProfilePath, probeNetns, canPromptForSudo, sandboxCapabilityCheck
	apparmorProfilePath = filepath.Join(t.TempDir(), "niwa-bwrap")
	canPromptForSudo = func() bool { return false }
	probeNetns = func(context.Context, string) bool { return false }
	sandboxCapabilityCheck = checkSandboxCapability
	t.Cleanup(func() {
		apparmorProfilePath, probeNetns, canPromptForSudo, sandboxCapabilityCheck = prevPath, prevProbe, prevPrompt, prevCheck
	})

	// The second tsuku home's bwrap, failing as a bwrap the kernel refuses
	// a user namespace would.
	bin := filepath.Join(t.TempDir(), "tools", "bubblewrap-0.13.1", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "bwrap"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "socat"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	bwrap, err := filepath.EvalSymlinks(filepath.Join(bin, "bwrap"))
	if err != nil {
		t.Fatal(err)
	}
	covered := "/home/u/.tsuku/tools/bubblewrap-*/bin/bwrap"
	if err := os.WriteFile(apparmorProfilePath, []byte(apparmorBwrapProfile(covered)), 0o644); err != nil {
		t.Fatal(err)
	}

	plan, err := resolveReviewPlan(context.Background(), "required")
	if err == nil || plan.sandbox {
		t.Fatalf("a bwrap the profile doesn't cover got plan %+v, err %v; want a refusal", plan, err)
	}
	msg := err.Error()
	if strings.Contains(msg, "run 'niwa setup-sandbox' to update") || strings.Contains(msg, "once to enable it") {
		t.Errorf("the refusal sends the person to setup-sandbox as the fix:\n%s", msg)
	}
	for _, want := range []string{
		"watch_sandbox=required but the OS sandbox cannot be enforced here",
		apparmorProfilePath,
		"covers only the bwrap it was installed for",
		covered,
		"niwa resolved bwrap to " + bwrap,
		"run the niwa installed under /home/u/.tsuku",
		"move the profile to " + bwrap,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal doesn't say %q:\n%s", want, msg)
		}
	}
	// Turning the sandbox off is not one of the choices: it comes after
	// them, in the note that says it's the person's decision.
	assertOffApart(t, msg)

	out, err := runSetupSandboxForTest(t)
	if err == nil {
		t.Fatalf("setup-sandbox without a terminal installed a profile:\n%s", out)
	}
	if !strings.Contains(out, covered+" stops being covered") {
		t.Errorf("setup-sandbox doesn't say the move drops %s:\n%s", covered, out)
	}
}

func TestApparmorBwrapProfileGlob(t *testing.T) {
	glob := "/home/u/.tsuku/tools/bubblewrap-*/bin/bwrap"
	p := apparmorBwrapProfile(glob)
	got, ok := sandboxbin.ParseAttachment(p)
	if !ok || got != glob {
		t.Fatalf("the profile's attachment reads back as %q, %v; want %q", got, ok, glob)
	}
	if !strings.Contains(p, "upgrade stays covered") {
		t.Errorf("the profile's comment doesn't say what the grant covers across upgrades:\n%s", p)
	}
}

func TestApparmorBwrapProfile(t *testing.T) {
	p := apparmorBwrapProfile("/usr/bin/bwrap")
	for _, want := range []string{
		"/usr/bin/bwrap",     // the resolved binary path is embedded
		"flags=(unconfined)", // profile mode
		"userns,",            // the capability being granted
		"profile niwa-bwrap", // named, niwa-owned profile
		"niwa setup-sandbox", // provenance comment
	} {
		if !strings.Contains(p, want) {
			t.Errorf("profile missing %q; got:\n%s", want, p)
		}
	}
	// It must NOT reach for the global sysctl hammer.
	if strings.Contains(p, "apparmor_restrict_unprivileged_userns=0") {
		t.Errorf("profile should be a per-binary grant, not the global sysctl override")
	}
}
