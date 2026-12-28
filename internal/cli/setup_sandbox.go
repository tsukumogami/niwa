package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/sandboxbin"
)

// setup-sandbox is the ONE opt-in privileged step (design Decision 8B, PRD R19).
// It unlocks the OS-sandbox capability on a hardened Linux host -- the case where
// bwrap is installed but the kernel creates the unprivileged user namespace
// without the capabilities bwrap needs to configure the network namespace (e.g.
// Ubuntu 24.04's apparmor_restrict_unprivileged_userns=1), so bwrap refuses to
// start. It is never invoked per dispatch. On macOS and permissive Linux it is a
// no-op that reports "already capable". It does NOT install binaries -- bubblewrap
// and socat are niwa's Linux runtime dependencies (tsuku install), not this
// command's job.
var setupSandboxCmd = &cobra.Command{
	Use:   "setup-sandbox",
	Short: "Unlock the OS-sandbox capability on a hardened Linux host (one-time, privileged)",
	Long: `setup-sandbox unlocks the Claude Code OS sandbox on a hardened Linux host.

On such hosts (e.g. Ubuntu 24.04 with apparmor_restrict_unprivileged_userns=1)
the unprivileged user namespace is created without the capabilities bwrap needs
to configure the network namespace, so bwrap refuses to start and 'niwa watch
--once' cannot enforce no-egress containment. The fix -- an AppArmor profile that
grants the bwrap binary the userns capability -- is root-only.

This command is the single opt-in privileged step. It is run once, never per
dispatch. On macOS (built-in Seatbelt) and on permissive Linux it reports
"already capable" and changes nothing. It does not install bubblewrap or socat;
those are niwa's Linux runtime dependencies, provided by a normal 'tsuku install'
with no sudo.

Run it WITHOUT sudo: 'niwa setup-sandbox'. niwa probes the sandbox as your
unprivileged user (the only accurate measurement) and elevates only the root-only
profile install itself, prompting for your password when a terminal is available.

The bwrap it covers is the one niwa runs: the first bwrap on PATH, followed
through symlinks to the real file. When that file is a tsuku install
(<tools>/bubblewrap-<version>/bin/bwrap) owned by you and writable by no one
else, the profile covers every bubblewrap-<version> directory there, so a tsuku
upgrade of bubblewrap needs no second run. Any other bwrap is covered by its
exact path only; when it moves, 'niwa watch' names the profile, the binary it
covers and the one niwa resolved, and this command updates the profile. Run
again on a host whose profile already covers the current bwrap, it says so and
changes nothing.`,
	Args:          cobra.NoArgs,
	SilenceErrors: true,
	SilenceUsage:  true,
	RunE:          runSetupSandbox,
}

// setupSandboxApplyProfile marks the elevated child re-exec: the parent probes
// the sandbox as the unprivileged user, then re-runs itself under sudo with this
// flag so only the AppArmor install runs as root.
var setupSandboxApplyProfile bool

// setupSandboxBwrapPath carries the bwrap path the unprivileged parent resolved,
// so the elevated child installs the profile for the same binary the parent
// probed (rather than re-resolving PATH under sudo, which may differ).
var setupSandboxBwrapPath string

func init() {
	rootCmd.AddCommand(setupSandboxCmd)
	setupSandboxCmd.Flags().BoolVar(&setupSandboxApplyProfile, "apply-profile", false, "internal: run the elevated AppArmor install step (set by the sudo re-exec)")
	setupSandboxCmd.Flags().StringVar(&setupSandboxBwrapPath, "bwrap-path", "", "internal: bwrap path resolved by the unprivileged parent")
	_ = setupSandboxCmd.Flags().MarkHidden("apply-profile")
	_ = setupSandboxCmd.Flags().MarkHidden("bwrap-path")
}

// apparmorProfilePath is a variable so tests can point it at a temp file.
var apparmorProfilePath = sandboxbin.ProfilePath

// apparmorBwrapProfile returns the AppArmor profile that grants the bwrap
// binaries attachment names the userns capability, which is the
// least-privilege unlock on a hardened host (a grant scoped to bwrap, not the
// global sysctl hammer that would re-enable unprivileged user namespaces for
// every binary). attachment comes from sandboxbin.Attachment.
func apparmorBwrapProfile(attachment string) string {
	return fmt.Sprintf(`# Managed by 'niwa setup-sandbox'. Grants bwrap the userns capability on a
# hardened kernel (apparmor_restrict_unprivileged_userns=1) so the Claude Code
# OS sandbox can create its network namespace. Least-privilege: scoped to the
# bwrap the attachment below names, rather than relaxing the kernel restriction
# for every binary. A bubblewrap-* glob covers every version tsuku installs in
# that directory, so an upgrade stays covered; an exact path covers that one
# file, and a bwrap that moves needs 'niwa setup-sandbox' again.
abi <abi/4.0>,
include <tunables/global>

profile niwa-bwrap %s flags=(unconfined) {
  userns,
  include if exists <local/niwa-bwrap>
}
`, attachment)
}

// bwrapAttachment is the attachment setup-sandbox writes for the resolved
// bwrap (a seam so tests can pin it).
var bwrapAttachment = func(resolved string) string {
	return sandboxbin.Attachment(resolved, os.Lstat, sandboxbin.Owner)
}

func runSetupSandbox(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	out := cmd.OutOrStdout()

	switch runtime.GOOS {
	case "darwin":
		// Seatbelt (sandbox-exec) is built in and needs no unlock. If the probe
		// still fails, there is nothing this command can install.
		if err := sandboxCapabilityCheck(ctx); err == nil {
			fmt.Fprintln(out, "setup-sandbox: already capable (macOS Seatbelt); nothing to do.")
			return nil
		}
		return fmt.Errorf("setup-sandbox: the macOS sandbox tool 'sandbox-exec' is unavailable and cannot be installed by niwa; verify the base system")
	case "linux":
		return runSetupSandboxLinux(ctx, cmd)
	default:
		return fmt.Errorf("setup-sandbox: the OS sandbox is unavailable on GOOS=%s (Linux and macOS are supported); nothing to unlock", runtime.GOOS)
	}
}

func runSetupSandboxLinux(ctx context.Context, cmd *cobra.Command) error {
	out := cmd.OutOrStdout()

	// Elevated-child branch: the parent already probed as the unprivileged user
	// and re-execed us under sudo. We only install the profile -- never probe
	// netns here, because root can create a netns even on a restricted host and
	// would falsely report "capable".
	if setupSandboxApplyProfile {
		if err := validateApplyProfileArgs(os.Geteuid() == 0, setupSandboxBwrapPath); err != nil {
			return err
		}
		return applyApparmorProfile(ctx, cmd, setupSandboxBwrapPath)
	}

	// The bwrap niwa runs, resolved the way every sandbox caller resolves it
	// (sandboxbin.Resolve): first on PATH, symlinks followed, since AppArmor
	// attaches the profile by the file the kernel executes.
	bwrapPath, bwrapErr := sandboxbin.Resolve("bwrap", exec.LookPath)
	_, socatErr := exec.LookPath("socat")
	bwrapOK := bwrapErr == nil
	socatOK := socatErr == nil

	if !bwrapOK || !socatOK {
		missing := make([]string, 0, 2)
		if !bwrapOK {
			missing = append(missing, "bubblewrap (bwrap)")
		}
		if !socatOK {
			missing = append(missing, "socat")
		}
		return fmt.Errorf("setup-sandbox: %s not on PATH. These are niwa's Linux runtime dependencies; install them first (a normal 'tsuku install' provides them, no sudo). setup-sandbox unlocks the kernel capability, it does not install binaries",
			strings.Join(missing, " and "))
	}

	// Running under sudo directly defeats the point: root probes netns
	// successfully even on a restricted host, so the capability check is
	// meaningless. Send the user back to the unprivileged invocation, which
	// probes correctly and elevates only the install.
	if os.Geteuid() == 0 {
		fmt.Fprintln(out, "setup-sandbox: don't run this with sudo. niwa probes the sandbox as your")
		fmt.Fprintln(out, "unprivileged user and elevates only the step that needs root; running the")
		fmt.Fprintln(out, "whole command as root makes the capability check falsely pass.")
		fmt.Fprintln(out, "Re-run without sudo:\n    niwa setup-sandbox")
		return fmt.Errorf("setup-sandbox: run without sudo; niwa elevates the privileged step itself")
	}

	attachment := bwrapAttachment(bwrapPath)
	installed, hasProfile := sandboxbin.Installed(apparmorProfilePath)

	// Probe as the unprivileged user -- the only measurement that reflects how
	// the Claude Code sandbox actually runs.
	if probeNetns(ctx, bwrapPath) {
		switch {
		case !hasProfile:
			fmt.Fprintln(out, "setup-sandbox: already capable; the OS sandbox can create a network namespace here. Nothing to do.")
			return nil
		case installed == attachment:
			fmt.Fprintf(out, "setup-sandbox: already capable; the AppArmor profile %s already covers %s (attached to %s). Nothing changed.\n", apparmorProfilePath, bwrapPath, installed)
			return nil
		}
		// Capable, but the installed profile's attachment isn't the one niwa
		// writes now. Either it is narrower (an exact versioned path from an
		// earlier niwa): rewrite it while the user is here, so the next
		// bubblewrap upgrade doesn't need this step again. Or it is a glob
		// whose directories are no longer private: narrow it to the exact
		// path.
		if strings.Contains(installed, "*") && !strings.Contains(attachment, "*") {
			fmt.Fprintf(out, "setup-sandbox: the AppArmor profile %s covers every bwrap matching %s, but those directories are no longer owned by one user and closed to writes by everyone else; narrowing it to %s.\n", apparmorProfilePath, installed, attachment)
		} else {
			fmt.Fprintf(out, "setup-sandbox: the AppArmor profile %s is attached to %s; niwa now attaches it to %s, which keeps %s covered across bubblewrap upgrades.\n", apparmorProfilePath, installed, attachment, bwrapPath)
		}
	} else {
		// Remediation is needed. Say why, then show exactly what will run as
		// root before elevating.
		note := "bwrap is installed but cannot create a network namespace"
		moves := false
		if hasProfile && !sandboxbin.Covers(installed, bwrapPath) {
			uncovered := sandboxbin.Uncovered{Profile: apparmorProfilePath, Attachment: installed, Resolved: bwrapPath}
			note = uncovered.Error()
			moves = !uncovered.SameInstall()
		} else if hardenedUsernsRestricted() {
			note = "this host restricts unprivileged user namespaces (apparmor_restrict_unprivileged_userns=1)"
		}
		fmt.Fprintf(out, "setup-sandbox: %s.\n", note)
		if moves {
			// The profile holds one attachment: installing it for this bwrap
			// takes it away from the one it covers now. Say so before the
			// privileged step, so the person can stop here.
			fmt.Fprintf(out, "Going on moves the profile: %s stops being covered, and a niwa that resolves a bwrap there can no longer use the sandbox. To keep it, stop here and run the niwa whose bwrap the profile covers.\n\n", installed)
		}
	}
	fmt.Fprintf(out, "The fix is an AppArmor profile granting bwrap the userns capability. It is root-only.\n\n")
	fmt.Fprintf(out, "It will write %s with:\n\n%s\n", apparmorProfilePath, apparmorBwrapProfile(attachment))

	sudoPath, sudoErr := exec.LookPath("sudo")
	if sudoErr == nil && canPromptForSudo() {
		fmt.Fprintln(out, "Elevating with sudo (you may be prompted for your password)...")
		self, err := os.Executable()
		if err != nil {
			return fmt.Errorf("setup-sandbox: cannot locate the niwa executable to elevate: %w", err)
		}
		elevate := exec.CommandContext(ctx, sudoPath, self, "setup-sandbox", "--apply-profile", "--bwrap-path", bwrapPath)
		elevate.Stdin = os.Stdin
		elevate.Stdout = out
		elevate.Stderr = cmd.ErrOrStderr()
		if err := elevate.Run(); err != nil {
			return fmt.Errorf("setup-sandbox: the elevated install step failed: %w", err)
		}
		// Confirm as the unprivileged parent -- the child never probed.
		if probeNetns(ctx, bwrapPath) {
			fmt.Fprintln(out, "setup-sandbox: done. The OS sandbox can now create a network namespace; 'niwa watch --once' can enforce no-egress containment.")
			return nil
		}
		return fmt.Errorf("setup-sandbox: the AppArmor profile was installed but the sandbox still cannot create a network namespace; the host may need a reboot, or the Claude Code sandbox uses a different bwrap than %s", bwrapPath)
	}

	// No sudo, or no TTY to prompt on: instruct the correct root invocation that
	// skips the misleading root-side probe.
	fmt.Fprintf(out, "Re-run with elevation:\n    sudo niwa setup-sandbox --apply-profile --bwrap-path %s\n", bwrapPath)
	return fmt.Errorf("setup-sandbox: root privileges required to unlock the sandbox capability; nothing was changed")
}

// validateApplyProfileArgs guards the elevated-child branch: the install must run
// as root, and the parent-resolved bwrap path must name an existing file by its
// resolved path, since AppArmor never attaches a profile to a symlink's name. It
// is a pure function so the validation matrix is unit-testable without root or
// sudo.
func validateApplyProfileArgs(isRoot bool, bwrapPath string) error {
	if !isRoot {
		return fmt.Errorf("setup-sandbox: --apply-profile must run as root")
	}
	if bwrapPath == "" {
		return fmt.Errorf("setup-sandbox: --apply-profile requires --bwrap-path")
	}
	fi, err := os.Stat(bwrapPath)
	if err != nil || fi.IsDir() {
		return fmt.Errorf("setup-sandbox: --bwrap-path %q does not name an existing file", bwrapPath)
	}
	if !filepath.IsAbs(bwrapPath) {
		return fmt.Errorf("setup-sandbox: --bwrap-path %q is not an absolute path", bwrapPath)
	}
	resolved, err := filepath.EvalSymlinks(bwrapPath)
	if err != nil {
		return fmt.Errorf("setup-sandbox: --bwrap-path %q: resolving its symlinks: %v", bwrapPath, err)
	}
	if resolved != bwrapPath {
		return fmt.Errorf("setup-sandbox: --bwrap-path %q goes through a symlink to %s; AppArmor attaches by the resolved path, so pass that", bwrapPath, resolved)
	}
	return nil
}

// canPromptForSudo gates the automatic sudo re-exec (a seam so tests never
// reach sudo, whatever terminal they run under).
var canPromptForSudo = stdinIsTTY

// stdinIsTTY reports whether stdin is a terminal, so we only auto-elevate (which
// may prompt for a password) when there is a human to answer the prompt.
func stdinIsTTY() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// probeNetns is the probe setup-sandbox runs (a seam so tests can substitute it).
var probeNetns = probeNetnsOK

// probeNetnsOK reports whether bwrap can actually create a network-isolated
// namespace here. It mirrors the watch preflight's functional probe.
func probeNetnsOK(ctx context.Context, bwrapPath string) bool {
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, bwrapPath, "--ro-bind", "/", "/", "--unshare-net", "--die-with-parent", "true")
	return cmd.Run() == nil
}

// hardenedUsernsRestricted reports whether the kernel restricts unprivileged
// user namespaces via the AppArmor sysctl (the Ubuntu 24.04 default). It is
// informational -- the remediation is the same AppArmor profile regardless -- so
// a read failure is treated as "not known to be restricted".
func hardenedUsernsRestricted() bool {
	data, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(data)) == "1"
}

// applyApparmorProfile writes and loads the AppArmor profile (root path). It runs
// in the elevated child, so it only reports what it wrote -- the unprivileged
// parent owns the netns confirmation, since root can create a namespace even on a
// restricted host and would falsely pass. It is idempotent: an identical
// already-loaded profile re-parses harmlessly.
func applyApparmorProfile(ctx context.Context, cmd *cobra.Command, bwrapPath string) error {
	out := cmd.OutOrStdout()
	// The attachment is worked out again here, as root, from the same resolved
	// path the parent probed; it reads only file modes and owners.
	attachment := bwrapAttachment(bwrapPath)
	profile := apparmorBwrapProfile(attachment)

	if existing, err := os.ReadFile(apparmorProfilePath); err == nil && string(existing) == profile {
		fmt.Fprintf(out, "setup-sandbox: %s already up to date; reloading.\n", apparmorProfilePath)
	} else {
		if err := os.WriteFile(apparmorProfilePath, []byte(profile), 0o644); err != nil {
			return fmt.Errorf("setup-sandbox: writing %s: %w", apparmorProfilePath, err)
		}
		fmt.Fprintf(out, "setup-sandbox: wrote %s.\n", apparmorProfilePath)
	}

	if _, err := exec.LookPath("apparmor_parser"); err != nil {
		return fmt.Errorf("setup-sandbox: apparmor_parser not on PATH; cannot load the profile at %s (is AppArmor installed?)", apparmorProfilePath)
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	load := exec.CommandContext(pctx, "apparmor_parser", "-r", apparmorProfilePath)
	var said, warned bytes.Buffer
	load.Stdout, load.Stderr = &said, &warned
	err := load.Run()
	fmt.Fprint(out, childoutput.Scrub(ctx, said.String()))
	fmt.Fprint(cmd.ErrOrStderr(), childoutput.Scrub(ctx, warned.String()))
	if err != nil {
		return fmt.Errorf("setup-sandbox: loading the AppArmor profile failed: %w", err)
	}

	fmt.Fprintf(out, "setup-sandbox: loaded the AppArmor profile for %s (attached to %s).\n", bwrapPath, attachment)
	return nil
}
