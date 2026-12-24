package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/firstread"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/promptcapture"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/testfault"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	dispatchCmd.Flags().StringVar(&dispatchLabel, "label", "", "optional human-friendly alias recorded on the session mapping")
	dispatchCmd.Flags().StringVar(&dispatchBrief, "brief", "", "the file holding the worker's brief: a regular file of at most 1 MiB inside the workspace, symlinks followed. Its content digest, never its path, is recorded as the dispatch's brief identity on the worker's telemetry; without it, the prompt's digest is")
	dispatchCmd.Flags().IntVar(&dispatchFirstRead, "first-read", 0, "with --brief: the worker reads lines 1-N of the brief, on their own, before it reads any more of it. A guard in the worker's session refuses any other read of the brief until that read has run, and names the command that satisfies it")
	dispatchCmd.Flags().StringVar(&dispatchEnvironment, "environment", "", `a JSON file, or "-" for standard input, holding {"path": [...], "plugin_dirs": [...]}: absolute directories put first on the worker's PATH, and plugin directories the worker loads. Both are kept on resume and retask. Anything in the document niwa can't use refuses the dispatch before anything is created`)
	dispatchCmd.Flags().StringVar(&dispatchProfile, "profile", "", dispatchProfileFlagUsage)
	dispatchCmd.Flags().BoolVar(&dispatchNoProfile, "no-profile", false, dispatchNoProfileFlagUsage)
	dispatchCmd.Flags().BoolVar(&dispatchMarkInteractive, "interactive", false, dispatchInteractiveFlagUsage)
	dispatchCmd.Flags().StringVar(&dispatchPurpose, "purpose", "", dispatchPurposeFlagUsage)
	dispatchCmd.Flags().StringVar(&dispatchRole, "dispatch-role", "", dispatchRoleUsage)
	dispatchCmd.Flags().StringVar(&dispatchSkill, "skill", "", "the skill the brief asks the worker to run, as <plugin>:<name> in lowercase letters, digits and dashes, recorded as the dispatch's requested skill on the worker's telemetry; without it none is recorded")
	dispatchCmd.Flags().StringVarP(&dispatchName, "name", "n", "", "optional display name for the session, sanitized into a slug. The session name is the slug plus the instance's random suffix (<slug>-<id>), and the instance is <config>+<slug>-<id>; with no name the instance is <config>+-<id> and no session name is forwarded -- '+' always marks the end of the config name. An agent with no display-name flag gets no session name, though the slug still names the instance")
	dispatchCmd.Flags().StringVar(&dispatchModel, "model", "", dispatchModelFlagHelp())
	dispatchCmd.Flags().StringVar(&dispatchPermissionMode, "permission-mode", "", "permission mode to forward to the background worker; dropped for an agent that has no such flag")
	dispatchCmd.Flags().StringVar(&dispatchAgent, "agent", "", "subagent type to forward to the background worker; this selects a role within the launched agent, not which agent is launched (that is --harness). Dropped for an agent that has no such flag")
	dispatchCmd.Flags().StringVar(&dispatchHarness, harnessFlagName, "", harnessFlagUsage())
	dispatchCmd.Flags().BoolVarP(&dispatchDetach, "detach", "d", false, "put the worker out of this terminal's reach: for an agent whose runner executes the turn in the foreground, run it detached instead of here; for one that backgrounds its own session, skip the attach. Either way, print hints and return")
	dispatchCmd.Flags().IntVar(&dispatchParallel, "parallel", 0,
		"maximum repos to clone concurrently when provisioning the dispatch instance (>=1). Lower this on slow or flaky networks; 1 clones serially. Overrides the [global] clone_workers config. 0 (the default) uses clone_workers, else niwa's built-in default.")
	// --keep-alive is tri-state (unset / explicit true / explicit false) so it
	// can override the [global] keep_alive_on_dispatch host default in BOTH
	// directions; a plain BoolVar cannot distinguish "not given" from "false".
	// NoOptDefVal makes the bare `--keep-alive` form mean explicit true.
	dispatchCmd.Flags().Var(triBoolValue{&dispatchKeepAlive}, "keep-alive", "arm a keep-alive self-wake on the dispatched worker so its remote-control session stays reachable across long idle (only applies when remote control is on; --keep-alive=false forces it off)")
	dispatchCmd.Flags().Lookup("keep-alive").NoOptDefVal = "true"
	// --accept-session-messages is tri-state for the same reason: it overrides
	// the [global] accept_session_messages_on_dispatch machine setting in both
	// directions, and the bare form means explicit true.
	dispatchCmd.Flags().Var(triBoolValue{&dispatchAcceptSessionMessages}, acceptSessionMessagesFlagName, acceptSessionMessagesFlagUsage)
	dispatchCmd.Flags().Lookup(acceptSessionMessagesFlagName).NoOptDefVal = "true"
	// The authority flags (dispatch_authority.go). --grant and --role are
	// string arrays rather than slices so the comma split, and its refusal of
	// an empty entry, is authority.ParseNameList's alone.
	dispatchCmd.Flags().Var(optionalStringValue{&dispatchLevel, &dispatchLevelSet}, "level", dispatchLevelFlagUsage)
	dispatchCmd.Flags().StringArrayVar(&dispatchGrants, "grant", nil, dispatchGrantFlagUsage)
	dispatchCmd.Flags().StringArrayVar(&dispatchGrantReasons, "grant-reason", nil, dispatchGrantReasonUsage)
	dispatchCmd.Flags().StringArrayVar(&dispatchRoles, "role", nil, dispatchRoleFlagUsage)
	dispatchCmd.Flags().StringArrayVar(&dispatchPassOn, "pass-on", nil, dispatchPassOnFlagUsage)
	dispatchCmd.Flags().Var(optionalStringValue{&dispatchParentFrom, &dispatchParentFromSet}, "parent-from", dispatchParentFromHelp)
	dispatchCmd.Flags().BoolVar(&dispatchNoDispatch, "no-dispatch", false, dispatchNoDispatchHelp)
	dispatchCmd.Flags().StringArrayVar(&dispatchMCPServers, "mcp-server", nil, dispatchMCPServerUsage)
	dispatchCmd.Flags().BoolVar(&dispatchNoMCPServer, "no-mcp-server", false, dispatchNoMCPServerUsage)
	dispatchCmd.Flags().BoolVar(&dispatchSkipAdmission, "skip-admission", false, "launch even when free disk is under this machine's launch floor; the check still reads and one line says the floor was bypassed")
	dispatchCmd.Flags().BoolVar(&dispatchJSON, dispatchJSONFlag, false, "with --detach: print a niwa.dispatch/v1 document, or a niwa.refusal/v1 document on a refusal")
	dispatchCmd.SetFlagErrorFunc(documentingFlagError(verbDispatch, dispatchJSONFlag))
	rootCmd.AddCommand(dispatchCmd)
}

var (
	// dispatchSkipAdmission is --skip-admission: a short disk reading prints a
	// bypass line instead of refusing the launch.
	dispatchSkipAdmission  bool
	dispatchLabel          string
	dispatchName           string
	dispatchModel          string
	dispatchPermissionMode string
	dispatchAgent          string
	dispatchHarness        string
	dispatchDetach         bool
	dispatchParallel       int
	// dispatchMarkInteractive is --interactive: the worker is a session a
	// person will talk to, carried to it as NIWA_DISPATCH_MODE=interactive.
	// Without it every dispatch carries NIWA_DISPATCH_MODE=auto. It has
	// nothing to do with dispatchInteractive, which asks whether a prompt can
	// be captured from this terminal.
	dispatchMarkInteractive bool
	// dispatchPurpose is --purpose: delivery or evaluation, "" when not
	// given. The dispatch's purpose is resolved from it and the parent
	// dispatch's lineage entry (lineage.ResolvePurpose).
	dispatchPurpose string
	// dispatchRole is --dispatch-role: director, manager or worker, "" when
	// not given. It is recorded in the session mapping and the launch record
	// as given, and niwa sessions --json reports it; nothing else reads it.
	dispatchRole string
	// dispatchBrief and dispatchSkill feed the worker's lineage resource
	// attributes (see dispatch_lineage.go): the brief file whose content
	// digest identifies the brief, and the skill the brief asks for.
	dispatchBrief string
	dispatchSkill string
	// dispatchFirstRead is --first-read: the number of opening lines of the
	// brief the worker reads before anything else, 0 for no first read (see
	// internal/firstread).
	dispatchFirstRead int
	// dispatchEnvironment is --environment: the file, or "-" for standard
	// input, holding the worker's PATH and plugin directories (see
	// dispatch_environment.go). "" when not given.
	dispatchEnvironment string
	// dispatchKeepAlive holds the tri-state --keep-alive value: nil when the
	// flag was not given, otherwise a pointer to the explicit true/false (see
	// triBoolValue in dispatch_keepalive.go).
	dispatchKeepAlive *bool
)

// maxDispatchSlugRunes caps the sanitized --name slug so it cannot dominate the
// instance directory name (which is "<config>+<slug>-<8hex>"). 40 runes is
// generous for a human-readable label while leaving room below filesystem name
// limits for the config prefix and the "-<8hex>" signature suffix.
const maxDispatchSlugRunes = 40

const (
	// dispatchPendingMarker is the file dropped inside a dispatch-created
	// instance at create time and removed only after the session mapping is
	// durably written. Its contents are an RFC3339 creation timestamp. The
	// marker is now a PRECISION aid for the reaper backstop's age check (it
	// carries the exact creation time), NOT the sole eligibility signal: the
	// backstop keys eligibility on the instance NAME (isDispatchInstanceName,
	// the purely structural "+<dash-free-slug>-<8hex>" signature) and falls back
	// to the directory mtime when the marker is absent (the SIGKILL-before-marker
	// case), so the orphan window is closed (DESIGN Decision 4).
	dispatchPendingMarker = ".niwa/dispatch-pending"

	// dispatchRetainMarker is dropped in an instance whose worker finished and
	// produced work, but whose session could not be identified -- so there is
	// no mapping, and the reaper's backstop would otherwise judge the directory
	// an abandoned dispatch and delete it once it aged past the TTL.
	//
	// It exists because the in-process rollback is not the only thing that
	// deletes an instance. Disarming that rollback keeps the work for the
	// length of the command; the backstop runs out-of-process at the top of the
	// next create, dispatch or watch, and its eligibility signal is the
	// directory NAME. Removing the pending marker does not help -- the age
	// check falls back to the directory mtime -- so keeping the work needs a
	// signal the sweep honors rather than the absence of one.
	//
	// The contents are the reason, in the words a developer needs to decide
	// what to do with the directory. The sweep spares any instance carrying
	// this file and says so, which is the same treatment an instance whose
	// liveness cannot be read already gets. The removal rule reads the same
	// path as its hold, so the one literal lives in internal/removal.
	dispatchRetainMarker = removal.DispatchRetainMarker

	// dispatchCaptureTimeout bounds the jobs-dir cwd-correlation poll that
	// recovers the worker's session UUID. Exhaustion is a capture failure that
	// triggers self-rollback, never a hang (DESIGN Decision 3, R20/R22).
	dispatchCaptureTimeout = 30 * time.Second

	// dispatchForegroundCaptureTimeout bounds the same poll when the launch ran
	// the turn in this terminal and has already returned. The record was
	// written while the turn ran or it was never written at all, so this is a
	// grace period for a slow filesystem rather than a wait for work in
	// progress.
	dispatchForegroundCaptureTimeout = 2 * time.Second

	// maxArgStringBytes is the largest byte length niwa lets a SINGLE argv
	// element reach. The prompt is handed to claude as one discrete argv element
	// (buildClaudeBgArgs), so the binding kernel limit is the per-string one --
	// not ARG_MAX, which bounds the TOTAL of argv plus envp. Leaving headroom
	// below ARG_MAX for the binary path, the flags, and the environment does
	// nothing for a single oversized string, and a single oversized string is
	// the only way a dispatch realistically hits an exec limit.
	//
	// On Linux the per-string limit is MAX_ARG_STRLEN, a fixed 32 pages (131072
	// bytes at the usual 4 KiB page size) counted INCLUSIVE of the NUL
	// terminator, so the largest argument execve accepts is one byte less.
	// Probed directly: 131071 succeeds, 131072 returns E2BIG.
	//
	// macOS imposes no per-string cap; it bounds argv plus envp together against
	// ARG_MAX (262144). We apply the Linux number on both platforms anyway. It
	// is the tighter constraint in practice, it keeps the accepted prompt size
	// identical everywhere -- so a prompt that dispatches on Linux dispatches on
	// macOS -- and it avoids modelling a total-size budget whose environment
	// term niwa does not control. The cost is that a darwin host would in
	// principle accept a somewhat larger prompt; the benefit is one number, one
	// behavior, and no platform-conditional cap to keep honest.
	maxArgStringBytes = 32*4096 - 1

	// There is deliberately no reserve here any more. One existed because a
	// REFUSAL has to happen before provisioning while the keep-alive prepend is
	// decided after, so the only sound answer was to reserve the worst case up
	// front and charge it to the developer. Making the decision a route rather
	// than a refusal dissolves that: nothing is denied, so the decision need not
	// be early, and once it can be late it is made against the final argv string
	// in the launcher, where no estimate is needed.
)

// lookAgentBinary reports the path to a worker binary or an error if it is not
// on PATH. The name comes from the launched agent's own declaration, so this
// function knows nothing about which agent it is preflighting. It is a package
// variable so the preflight check is unit-testable without a real install
// (DESIGN Decision 9).
var lookAgentBinary = func(name string) (string, error) {
	return exec.LookPath(name)
}

// dispatchLaunchSpec resolves an agent's launch description. It is a package
// variable so a test can substitute a description for an agent niwa does not
// ship, which is the only way to tell "the dispatch reads the resolved agent's
// spec" apart from "the dispatch reads a spec". Asserting against the one real
// agent's spec proves the second and not the first, and the difference between
// them is the whole feature.
var dispatchLaunchSpec = func(ag agent.Agent) (agentplan.LaunchSpec, bool) {
	return agentplan.For(ag).LaunchSpec()
}

// dispatchCapture is the capture seam. Production wires it to captureSessionID;
// tests substitute a fake to return a fabricated session id without a real
// record store.
var dispatchCapture = captureSessionID

// dispatchAttach steps the terminal into a dispatched session by running the
// launched agent's own resume verb against the handle capture recovered, with
// inherited stdio. Which verb that is and what the handle means are both the
// agent's declaration; everything else here -- looking the binary up, wiring
// stdio, propagating the outcome -- is the same for whoever is launched, and is
// written once.
//
// It is a package variable so tests can assert it is or isn't called and force
// a (non-fatal) failure without a real binary. It runs ONLY as the final step,
// after the mapping is durable, so its failure never rolls back (DESIGN
// Decision 1).
var dispatchAttach = func(spec agentplan.LaunchSpec, handle, workdir string) error {
	bin, err := lookAgentBinary(spec.Binary)
	if err != nil {
		return fmt.Errorf("%s binary not found in PATH: %w", spec.Binary, err)
	}
	args := reentryArgs(spec, handle, workdir)
	if len(args) == 0 {
		// An agent that declares no way back into a session. Running the binary
		// bare would start a FRESH one, which looks like a successful attach
		// and is a different session in every way that matters to the work.
		return fmt.Errorf("%s declares no way to step back into a session", spec.Binary)
	}
	cmd := exec.Command(bin, args...)
	// The resumed session runs where it ran. An agent that narrows its own
	// session list by working directory would otherwise refuse to find a
	// session started somewhere else, and a session that reopened in the
	// terminal's directory rather than its own would be a different session in
	// every way that matters to the work in it.
	cmd.Dir = workdir
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

var dispatchCmd = &cobra.Command{
	Use:         "dispatch [prompt]",
	Annotations: map[string]string{applyPipelineAnnotation: "true"},
	Short:       "Launch a background worker in a fresh ephemeral instance",
	Long: `dispatch creates a fresh ephemeral niwa instance, launches a background
worker rooted inside it, captures the worker's session id, and records an
ephemeral dispatch-origin mapping so the instance is reclaimed when the session
ends.

Which agent the worker runs as is resolved once, in this order: --harness, then
NIWA_DISPATCH_HARNESS, then the workspace's [workspace].default_agent, then your
own [global].default_dispatch_harness (niwa config set
default-dispatch-harness). Every instance is prepared for every agent niwa
supports whatever those say, so this picks a launch target and takes nothing
away from the other agent. Not to be confused
with --agent, which forwards a subagent type INTO whichever agent is launched.

The prompt is optional. With no prompt argument, dispatch opens an interactive
capture on the terminal: paste or type the task, press Enter to dispatch,
Ctrl-J for a newline, Ctrl-C to cancel. This is the way to hand a worker an
error you are looking at rather than one you can describe -- select it, run
'niwa dispatch', paste, press Enter.

The capture relies on the terminal marking where a paste begins and ends, which
current terminals do. On one that does not, a pasted line break is
indistinguishable from a typed one, so a multiline paste submits at its first
line and the rest reaches the shell; pass the prompt as an argument there.

With no prompt AND no terminal -- a script, a hook, a cron job -- dispatch fails
immediately rather than waiting on input that will never arrive. An empty
argument (niwa dispatch "") is a dispatch with no prompt text: the worker
starts with niwa's own lines alone. It launches a worker, it isn't refused:
a script whose task variable is unset or empty launches one with no task, so
check the variable before calling dispatch.

A dispatch from a caller with no controlling terminal (cron, a launchd job, a
systemd unit, a CI runner, a desktop app) and no sign of an agent runs, but
its worker holds no authority, no role and no project tool server, runs at
level strict and can't dispatch in turn, since niwa can't tell such a caller
from a process an agent session left behind. One that asks for a role or an
authority by name is refused. To let such a caller dispatch as a person does,
the machine's owner lists dispatch in [global] unattended_person_commands in
the account's ~/.config/niwa/config.toml, under the same rules as destroy: see
niwa destroy --help.

Every worker's prompt starts with its authority block: its principal, its
parent, where a step it can't take goes, its level, its permission mode and
each authority it holds with its reason, then the rules for using them. The
block is rendered from the record dispatch writes, never from the prompt.

--detach/-d chooses how the worker runs, not only whether a step follows it.
Without it, an agent whose runner executes the turn in the foreground runs it
here: the output is this terminal's and dispatch does not return until the turn
ends. An agent that backgrounds its own session instead has the terminal attach
to it (like docker run) if it can hand a session over mid-turn, and says so and
returns if it cannot -- the session is yours to resume once the turn ends.

With --detach the worker is put out of this terminal's reach: a foreground
runner is detached, with its output kept in the instance, and an agent that
backgrounds its own session simply skips the attach. Either way dispatch
returns after printing the launched agent's own management hints, which is the
mode for fan-out and scripting.

--json, which needs --detach, prints one niwa.dispatch/v1 document in place of
those hints, or one niwa.refusal/v1 document when dispatch refuses; notices,
warnings and the authority line stay on stderr. Without --detach it refuses
with detach-required before it creates anything. The documents are described in
docs/guides/program-results.md.

The worker starts with this shell's environment, shaped by the workspace's
[session.dispatch_env]: each name in its passthrough list that is set here is
copied into the worker's settings document (for an agent that takes one) and
launch environment, and each name in its unset list is removed. The worker also
gets NIWA_REAP_KEY, set to this dispatch's id and replacing any value this shell
carries. When niwa later removes the worker's session -- niwa reap, the reap
that niwa dispatch, niwa create and niwa watch run first, or niwa destroy --
the workspace's [session.on_reap] command runs for it. A dispatch's own
rollback runs no such command.

Any failure before the mapping is durable destroys the just-created instance,
so dispatch never leaves an unreclaimable instance DIRECTORY. One caveat, for a
worker that is still running when that happens: if the launch succeeds but
session-id capture then fails, the rollback deletes the instance directory, but
the background process keeps running -- we never captured its session id, so we
cannot stop it. That process has no mapping and stopping it is yours to do, with
the launched agent's own stop verb, once you find it in that agent's own session
list. It is mostly harmless, with one caveat: a prompt too large to pass as a
command argument is written into the instance, so a worker in that window may
find its task file already deleted and proceed on the excerpt it was given.`,
	Args:          dispatchArgs,
	SilenceErrors: true,
	SilenceUsage:  true,
	RunE:          runDispatchCommand,
}

// dispatchPromptCapture reads a prompt interactively from the terminal. It is a
// package variable so tests can drive the capture path without a terminal, and
// so the launcher-reachability test can stub it to fail if it is ever called
// from a path that must never be interactive.
var dispatchPromptCapture = promptcapture.Read

// dispatchInteractive reports whether an interactive capture can run. Both stdin
// and stderr must be terminals: the capture reads the first and renders to the
// second. Stdout is left out on purpose so it stays redirectable.
var dispatchInteractive = func() bool { return IsStdinTTY() && IsStderrTTY() }

// runDispatch is the dispatch itself. Under --json it prints the
// niwa.dispatch/v1 document in place of the report; runDispatchCommand prints
// the refusal document for an error it returns.
func runDispatch(cmd *cobra.Command, args []string) (retErr error) {
	// Arity selects the path, so no invocation can request both a positional
	// prompt and a capture. An explicit empty argument never triggers a
	// capture, which would open an interactive prompt inside a cron job.
	var prompt string
	interactive := len(args) == 0
	if !interactive {
		// (1) An empty or blank argument is a dispatch with no prompt text:
		// the worker gets niwa's own prompt lines alone, the authority block
		// among them, so a session dispatched with no brief text still learns
		// its grant.
		if strings.TrimSpace(args[0]) != "" {
			prompt = args[0]
		}
	}
	// A --purpose that is neither value is a wrong command line too, refused
	// before the workspace is even looked for, so nothing is created. An
	// empty --purpose is refused too, rather than read as not given.
	if (cmd.Flags().Changed("purpose") || dispatchPurpose != "") && !lineage.ValidPurpose(dispatchPurpose) {
		return dispatchUsage(fmt.Errorf("niwa: error: --purpose %q is neither %s nor %s", dispatchPurpose, lineage.PurposeDelivery, lineage.PurposeEvaluation))
	}
	// A --dispatch-role outside its three words, an empty one included, is
	// refused the same way.
	if (cmd.Flags().Changed("dispatch-role") || dispatchRole != "") && !clidoc.ValidDispatchRole(dispatchRole) {
		return dispatchUsage(fmt.Errorf("niwa: error: --dispatch-role %q is not one of %s, %s or %s", dispatchRole, clidoc.DispatchRoleDirector, clidoc.DispatchRoleManager, clidoc.DispatchRoleWorker))
	}

	// (2) Resolve the enclosing workspace root from cwd. Inside an instance or
	// worktree resolves to the shared workspace root (a self-dispatching worker
	// creates a sibling, never a nested instance); outside a workspace creates
	// NOTHING.
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("niwa: error: getting working directory: %w", err)
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return fmt.Errorf("niwa: error: classifying working directory: %w", err)
	}
	if class.WorkspaceRoot == "" {
		return &dispatchRefusal{
			err:    fmt.Errorf("niwa: error: not inside a niwa workspace; run dispatch from within a workspace"),
			reason: clidoc.ReasonNotInWorkspace,
		}
	}
	workspaceRoot := class.WorkspaceRoot

	// (2a) Load the host global config ONCE and reuse it below. This command
	// reads the machine-wide dispatch harness from it (the broadest rung of the
	// agent resolution just below) and, after provisioning, the dispatch
	// defaults: dispatch_model, the permission mode, remote control,
	// keep-alive, and accepting messages from other sessions.
	//
	// The load fails closed. A missing file still loads as an empty config --
	// "none of those set", the default for every one of them -- but a file that
	// exists and cannot be read or parsed stops the dispatch here, naming the
	// file. So does a [global] dispatch_permission_mode outside the accepted
	// set, whatever the agent and whether or not --permission-mode was given.
	// Treating either as "unset" would let a broken machine setting fall
	// through to a workspace `bypass` posture on the very machine the developer
	// meant to restrict. Both checks run before the workspace config is read at
	// (2b) and long before provisioning at (7), so a refusal leaves no instance
	// directory behind. The config is never nil past this point.
	cfgPath := globalConfigPathForError()
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return fmt.Errorf("niwa: error: loading %s: %w", cfgPath, err)
	}
	hostPermissionMode, err := gc.DispatchPermissionMode()
	if err != nil {
		return fmt.Errorf("niwa: error: %w (in %s)", err, cfgPath)
	}
	// The machine's authority_level and authority_ceiling fail closed the
	// same way: an invalid value would otherwise leave the level or the grant
	// ceiling wider than the machine owner set it.
	if err := checkMachineAuthority(gc, cfgPath); err != nil {
		return err
	}

	// (2b) Resolve which agent this dispatch launches, from --harness,
	// NIWA_DISPATCH_HARNESS, the workspace default_agent, and the host
	// default_dispatch_harness, in that order. dispatch's own --agent flag is
	// the launched agent's subagent-type passthrough, a different thing, so it
	// is deliberately not consulted here. A config that cannot be loaded resolves against the
	// sources that did load, and the authority step at (2e) then refuses the
	// dispatch on it -- but it says so first, because a rung that was skipped rather
	// than consulted is the one case where the resolution's answer is right
	// about the inputs it had and wrong about the ones the developer wrote.
	wsConfigPath := filepath.Join(workspaceRoot, workspace.StateDir, workspace.WorkspaceConfigFile)
	var wsConfig *config.WorkspaceConfig
	wsCfg, cfgErr := config.Load(wsConfigPath)
	if cfgErr == nil {
		wsConfig = wsCfg.Config
	} else if notice := unreadableAgentRungNotice(wsConfigPath, cfgErr); notice != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: %s\n", notice)
	}
	// A profile that still sets the pre-rename variable is a rung the developer
	// believes is set and niwa does not read. Say so before resolving, because
	// resolution reports no error for it -- nothing held a bad value, the
	// variable simply is not consulted.
	if notice := renamedHarnessEnvNotice(); notice != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: %s\n", notice)
	}
	dispatchedAgent, agErr := resolveSessionAgent(dispatchHarness, wsConfig, wsConfigPath, gc)
	if agErr != nil {
		err := fmt.Errorf("niwa: error: %w", agErr)
		// A set --harness is the rung resolution reads first, so the
		// value it rejected is the flag's: a usage error. A value from the
		// environment or a config file is not on this command line.
		if dispatchHarness != "" {
			return dispatchUsage(err)
		}
		return err
	}

	// (2c) --agent names a subagent type, not an agent to launch, and the two
	// readings are one keystroke apart. A developer who means "launch codex"
	// and types --agent codex gets a Claude worker started with a subagent type
	// no installation defines, which fails inside the worker rather than here.
	// So say it, once, before anything is provisioned or launched.
	//
	// A warning rather than a refusal: an agent name is a legitimate
	// subagent-type name -- a role called "claude" is a real thing to have --
	// and refusing would break setups that already work. The trigger is
	// deliberately narrow: the value has to parse as an agent niwa knows AND
	// disagree with the one actually being launched, so --agent reviewer says
	// nothing and --agent claude on a Claude dispatch says nothing either.
	if warning := harnessMismatchWarning(dispatchAgent, dispatchedAgent); warning != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: %s\n", warning)
	}

	// (2d) The gate is the declaration, not a comparison against an agent this
	// code names. Launching a background worker is a declared capability, so
	// whether niwa can launch one for this agent is a lookup, and the refusal
	// quotes the same reason the generated gap list publishes -- which is what
	// keeps the binary, the table, and the guide from telling a developer three
	// different things.
	launchDecl, err := agentplan.Lookup(agentplan.DispatchLaunch, dispatchedAgent)
	if err != nil {
		return fmt.Errorf("niwa: error: %w", err)
	}
	spec, hasSpec := dispatchLaunchSpec(dispatchedAgent)
	if launchDecl.State != agentplan.StateImplemented || !hasSpec {
		return fmt.Errorf("niwa: error: niwa dispatch cannot launch a background worker for the %q agent. %s %s, or open a session yourself and run the task there",
			dispatchedAgent, launchDecl.Reason, launchableAgentsHint())
	}

	// (2d') Resolve --profile once the agent is known and before anything is
	// provisioned, so an unknown name, an agent whose dispatch-profile row
	// isn't implemented, or a profile dropping a tool the dispatch path needs
	// refuses with nothing left behind. Without the flag the workspace's
	// default_dispatch_profile applies, skipped with one line for an agent
	// that has no profile support; with neither this is the zero profile,
	// which contributes nothing below. --no-profile is the zero profile too,
	// default included, and refuses beside a non-empty --profile; when it
	// skipped a default it says so in one line of its own, for any agent.
	profile, skippedDefault, err := resolveDispatchLaunchProfile(dispatchProfile, dispatchNoProfile, wsConfig, dispatchedAgent)
	if err != nil {
		err = fmt.Errorf("niwa: error: %w", err)
		// --no-profile beside a non-empty --profile is the one refusal here
		// the command line alone decides, so it is a usage error. The others
		// depend on the workspace's profiles or on the agent.
		if dispatchNoProfile && dispatchProfile != "" {
			return dispatchUsage(err)
		}
		return err
	}
	if skippedDefault != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), skippedDefaultProfileLine(skippedDefault, dispatchedAgent))
	}
	if dispatchNoProfile && wsConfig != nil && wsConfig.Session.DefaultDispatchProfile != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), noProfileSkippedDefaultLine(wsConfig.Session.DefaultDispatchProfile))
	}

	// (2d'') --interactive rides the launch settings env, the one channel
	// measured to reach the worker's hooks, so an agent whose plan takes no
	// settings document can't carry it. It refuses before anything is
	// provisioned, as --profile does for an agent with no profile support,
	// rather than launch a worker whose mark was silently dropped. It is
	// independent of --profile and --detach.
	workerMode, err := resolveDispatchMode(dispatchMarkInteractive, spec, dispatchedAgent)
	if err != nil {
		return fmt.Errorf("niwa: error: %w", err)
	}

	// (2e) Resolve the dispatch's authority level and named grant, and read
	// the dispatcher's own record for the parent link. Unlike (2b), a
	// workspace config that didn't load refuses here: the level and the
	// ceiling must never fall back to a default because the file was
	// unreadable. Every refusal comes before the preflight, the prompt, the
	// sweep and provisioning, so a refused dispatch leaves nothing behind
	// and never asks for a prompt. The calling session's variable is read
	// here, once; its parent session link's id is the calling session's id
	// for the rest of the dispatch.
	auth, err := resolveDispatchAuthority(cmd.ErrOrStderr(), cwd, workspaceRoot, wsConfigPath, readCallerSession(callerLaunchSpec(spec, os.Getenv), os.Getenv), wsConfig, cfgErr, gc)
	if err != nil {
		return err
	}
	if err := auth.modes.refuseWider(dispatchPermissionMode, dispatchedAgent, spec.Flags); err != nil {
		return err
	}

	// (3) Preflight the worker binary on PATH BEFORE creating any instance, so
	// an absent binary fails with no instance dir and no mapping on disk
	// (PRD-instance-dispatch R16, R13 -- both numbers mean something unrelated
	// in PRD-dispatch-paste-prompt, so the document is named). This ordering is
	// load-bearing rather than incidental, and it holds for whichever binary the
	// declaration named above.
	if _, err := lookAgentBinary(spec.Binary); err != nil {
		return fmt.Errorf("niwa: error: %s binary not found in PATH; install it before dispatching", spec.Binary)
	}
	// (3') A launch that isn't foreground finds its worker's session by
	// reading the agent's record store, and destroys the instance when it
	// can't. A store niwa can't find -- the agent's home variable set to a
	// path that isn't absolute, or no home directory -- would make that
	// capture fail every time, leaving a worker nobody can stop beside an
	// instance rolled back from under it. So it refuses here, before anything
	// is created or launched.
	if spec.Runner.ModeFor(dispatchDetach) != agentplan.LaunchForeground {
		if why := removal.StoreRootUnresolved(spec.Records, userHomeDir(), os.Getenv); why != "" {
			if removal.HomeOverrideRefused(spec.Records, os.Getenv) {
				why += fmt.Sprintf("; set %s to an absolute path or unset it", spec.Records.HomeEnv)
			}
			return fmt.Errorf("niwa: error: can't dispatch a %s worker: %s", dispatchedAgent, why)
		}
	}
	// (3a) koto, when it is installed, has to be one that keeps the worker's
	// dispatcher. Checked with the binary, before anything is created, so a
	// refusal leaves no instance, launch record or worker behind.
	if err := checkKotoVersion(cmd.Context(), func(w string) {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: %s\n", w)
	}); err != nil {
		return err
	}

	// (3a') Provisioning always builds a GitHub client, so an address it would
	// refuse is refused here, before the prompt is captured or anything is
	// created.
	if err := checkGitHubAPIURL(); err != nil {
		return &dispatchRefusal{err: fmt.Errorf("niwa: error: %w", err), reason: clidoc.ReasonGitHubAPIURLInvalid}
	}

	// (3b) A worker is launched at the instance root, and for an agent whose
	// project layer niwa writes only inside repositories it starts without the
	// skills, MCP servers and posture the workspace declares -- which it will
	// not say, because it has no way to know something was withheld. Documented
	// in the guide, invisible at the moment it happens, and the difference
	// between those two is a developer reading a plausible answer from an
	// under-equipped worker and never learning why.
	//
	// It prints here, after every preflight and BEFORE the prompt is captured,
	// because what it changes is the prompt. A worker missing part of what the
	// workspace delivers needs the rest of its briefing in the prompt, and a
	// developer who reads this after the launch has already written one that
	// assumes otherwise -- and stopping the result means finding the process by
	// hand. Read first, then type, or press Ctrl-C having spent nothing.
	//
	// The trigger has moved twice, and where it sits now is the point. It was
	// row 2 when a root-launched worker received nothing at all. It became row
	// 18 when row 2 was corrected, on the reading that row 18 was the closest
	// thing the table had to "delivered in a repository, not at the root".
	//
	// That reading does not survive row 18 being delivered. Skills now reach a
	// root-started session, so a gate on row 18 would go silent -- while MCP
	// servers, the session environment and the posture are still missing, for
	// a reason row 18 never described. A warning that disappears because a
	// different gap was closed is worse than no warning: it reads as an
	// all-clear.
	//
	// So the gate is the fact itself. Everything still missing here is a key in
	// the agent's generated configuration document, and that document's scope
	// is a property of the agent's own layout -- which ConfigDocRepoScoped
	// reports. Two alternatives were available and both are worse: inventing a
	// declaration row for "in a repository, not at the root" contradicts the
	// schema decision that rows are scoped by who receives a capability and
	// never by where from, and checking the agent's name here reintroduces
	// exactly the hardcoded branch the contract's tests exist to prevent.
	if agentplan.ConfigDocRepoScoped(dispatchedAgent) {
		fmt.Fprintf(cmd.ErrOrStderr(),
			"niwa dispatch: the worker starts at the instance root. It reads the workspace orientation and skills written there, but not the workspace's MCP servers, session environment, or approval and sandbox posture -- for a %s session those live in a configuration document that reaches it only from inside a repository. Its prompt still has to carry the task.\n",
			dispatchedAgent)
	}

	// (3c) With no positional prompt, capture one from the terminal. This sits
	// after every preflight check and before anything is created, so abandoning
	// the capture costs nothing -- there is no instance to roll back -- and a
	// wrong workspace or a missing claude fails before the developer types.
	if interactive {
		if !dispatchInteractive() {
			return dispatchUsage(fmt.Errorf("niwa: error: no prompt given and this is not an interactive terminal; pass the prompt as an argument: niwa dispatch \"<task>\""))
		}
		captured, err := dispatchPromptCapture()
		if err != nil {
			switch {
			case errors.Is(err, promptcapture.ErrCanceled):
				return fmt.Errorf("niwa: canceled")
			case errors.Is(err, promptcapture.ErrEndOfInput):
				// Only the interactive capture refuses an empty prompt: an
				// explicit "" argument dispatches with the block alone.
				return dispatchUsage(fmt.Errorf("niwa: error: dispatch prompt must not be empty"))
			}
			return fmt.Errorf("niwa: error: reading prompt: %w", err)
		}
		if err := validateDispatchPrompt(captured); err != nil {
			return dispatchUsage(err)
		}
		prompt = captured
	}

	// (3d) The lineage inputs that can refuse the dispatch, checked before
	// anything is created: a malformed --skill, and a --brief that isn't a
	// readable regular file inside the workspace. The brief identity is that
	// file's content digest, or the prompt's when there is no brief file; either
	// way it is taken here, from exactly what was received, before any prefix is
	// added or the prompt spills to a file.
	if err := validateRequestedSkill(dispatchSkill); err != nil {
		return dispatchUsage(fmt.Errorf("niwa: error: %w", err))
	}
	briefID := briefDigest([]byte(prompt))
	var briefContent []byte
	if dispatchBrief != "" {
		content, err := readBriefFile(dispatchBrief, workspaceRoot)
		if err != nil {
			return fmt.Errorf("niwa: error: %w", err)
		}
		briefID = briefDigest(content)
		briefContent = content
	}
	// --first-read is checked here too, so a declaration the worker could
	// never be held to refuses the dispatch before anything is created. The
	// flag's zero value means "not given", so an explicit 0 is refused here,
	// where cobra can still tell the two apart.
	if cmd.Flags().Changed("first-read") && dispatchFirstRead == 0 {
		return dispatchUsage(fmt.Errorf("niwa: error: --first-read 0: the count of lines must be 1 or more"))
	}
	firstRead, err := resolveFirstRead(dispatchFirstRead, dispatchBrief, briefContent, dispatchedAgent, spec.Flags.Settings != "")
	if err != nil {
		err = fmt.Errorf("niwa: error: %w", err)
		if firstReadIsUsage(dispatchFirstRead, dispatchBrief, briefContent) {
			return dispatchUsage(err)
		}
		return err
	}
	// --environment is read and checked here too, so a document, a
	// directory or an agent niwa can't use refuses the dispatch before
	// anything is created. Each refusal carries environment-unusable. An
	// empty value is a command-line error.
	if cmd.Flags().Changed("environment") && dispatchEnvironment == "" {
		return dispatchUsage(fmt.Errorf("niwa: error: --environment needs a file, or \"-\" for standard input"))
	}
	callerEnv, err := resolveLaunchEnvironment(dispatchEnvironment, cmd.InOrStdin(), dispatchedAgent, spec)
	if err != nil {
		return err
	}

	// (4) Mint one random 8-hex token for this dispatch and derive both names
	// from it. The instance suffix is passed as the customName branch of the
	// existing provision path, sidestepping the racy numbered scan (DESIGN
	// Decision 2). When --name sanitizes to a usable slug it is prepended, so
	// the suffix is "<slug>-<8hex>" and the name becomes "<config>+<slug>-<8hex>";
	// with no slug the suffix is "-<8hex>" and the name is "<config>+-<8hex>".
	// The random hex is always kept, and the mandatory "-<8hex>" is the
	// structural signature isDispatchInstanceName (and thus the reaper
	// backstop) keys on -- there is no "disp" literal. A failed read returns
	// here, before anything is reaped or provisioned.
	slug := sanitizeInstanceSlug(dispatchName)
	token, err := newDispatchToken()
	if err != nil {
		return fmt.Errorf("niwa: error: generating instance name: %w", err)
	}
	// The dispatch's own identity, for its lineage attributes and its session
	// mapping. It comes from the same random source as the token but is
	// independent of it: the token only has to be unique among this
	// workspace's instance directories, and the identity has to be unique
	// everywhere the worker's telemetry ends up.
	dispatchID, err := newDispatchID(dispatchRandReader)
	if err != nil {
		return fmt.Errorf("niwa: error: generating the dispatch id: %w", err)
	}
	parentSessionID := auth.parentSession.ID
	namePrefix := dispatchInstancePrefix(slug, token)
	// The session name shares the instance's token, so it is unique for the
	// same reason the directory is. It is forwarded only to an agent that
	// declares a display-name flag; the gate reads a declared flag spelling,
	// never an agent's name. Left empty, it also keeps the mapping's
	// session_name and the report's session name line empty, so neither
	// claims a name the agent was never given.
	forwardedName := ""
	if spec.Flags.DisplayName != "" {
		forwardedName = dispatchSessionName(slug, token)
	}
	// "+" is the end-of-config marker for dispatch instances, present for every
	// dispatch whether or not a slug is supplied: no-name dispatch is
	// "<config>+-<8hex>", named is "<config>+<slug>-<8hex>". It marks the config
	// boundary unambiguously (config names may contain '.', '-', and '_', so none
	// of those can serve as the separator).
	const sep = "+"

	// (4b) From here until the worker is launched, a SIGINT or SIGTERM cancels
	// prepCtx rather than ending niwa on the spot, so the git commands
	// provisioning started are killed and this dispatch's own failure path
	// runs. Under WithDisposableGit each of them is killed with its process
	// group, which takes the https remote helper git leaves running when only
	// git is killed. The handler is released before the launch (9b), so it
	// never reaches a worker: the launch is not given prepCtx, and from then on
	// a signal has its default action again. Deferred before the rollback at
	// (7), so on a signalled return the rollback runs first, inside the
	// handler's grace period.
	prepCtx, releaseInterrupt := interruptOnSignal(cmd.Context())
	defer releaseInterrupt()

	// (5) Self-bound orphans: run the opportunistic reclamation sweep the same
	// way runCreate does, before creating the new instance (R12), then print
	// the dispatch line with what the unit records say waits on a person.
	// The line is printed below, once admission has answered.
	countLine := reapBeforeDispatch(workspaceRoot, dispatchSkipAdmission)

	// (5a) Admission: the reading is what's free once the reap has run. A
	// launch under the machine's free-disk floor stops here, before the
	// provisioner's first write, so a refusal leaves nothing behind.
	// Every error admission returns is the free-disk floor's refusal, so
	// diskFloorRefusal gives it the disk-floor word; its text is unchanged.
	//
	// The refusal must be the first thing a refused dispatch says, and it is
	// printed from the returned error, so the dispatch line rides that error
	// and is printed after the refusal and its way-out block. A dispatch that
	// goes ahead prints the line here, before the skip or bypass line
	// admission may print, which is held until then.
	var admissionOut bytes.Buffer
	if err := admitLaunch(&admissionOut, gc, workspaceRoot, dispatchSkipAdmission); err != nil {
		_, _ = cmd.ErrOrStderr().Write(admissionOut.Bytes())
		return diskFloorRefusal(err, countLine)
	}
	if countLine != "" {
		fmt.Fprintln(os.Stderr, countLine)
	}
	_, _ = cmd.ErrOrStderr().Write(admissionOut.Bytes())

	// R19's line, printed once the launch is admitted and before it
	// provisions: a dispatch that failed its preflight, prompt capture or
	// admission never prints it. A dispatch that prints it and then fails to
	// provision or launch has rolled back by the time it exits.
	fmt.Fprintln(cmd.ErrOrStderr(), authorityLine(auth.resolved))

	// (6) Create the instance through the existing provision path, passing
	// --parallel straight through as this call's clone concurrency. Its mirror
	// check logs as dispatch and waits the default time for another command's
	// restore; the warnings it prints reach this command's stderr.
	provCtx := workspace.WithDisposableGit(withProvisionMirror(prepCtx, mirrorCommandDispatch, 0))
	res, err := provisionInstanceFunc(provCtx, workspaceRoot, cwd, namePrefix, sep, dispatchParallel)
	// Dispatch has a terminal, unlike the hook that shares this provisioner, so
	// the report goes to stderr here rather than into the worker's context.
	// Rendered before the error is returned, not after the success path begins:
	// a strict refusal fails here carrying the keys that caused it, and those
	// keys are the whole explanation of what just happened.
	fmt.Fprint(cmd.ErrOrStderr(), keyreport.RenderText(res.Keys))
	renderNotices(cmd.ErrOrStderr(), res.Notices)
	if err != nil {
		if dispatchInterrupted(prepCtx) {
			// Create removes the instance directory it made on any failure,
			// this one included, and no mapping exists yet.
			return interruptedDispatchError(prepCtx, "while provisioning its instance; no instance was created")
		}
		return fmt.Errorf("niwa: error: provisioning dispatch instance: %w", err)
	}
	instancePath := res.Path
	// (6a) Create recorded the files provisioning (its plugin pre-warm and
	// the workspace's setup scripts) left outside the repositories as niwa's
	// (workspace.RecordProvisionedFiles), before anything below writes into
	// the instance. While they still hold those bytes they don't keep the
	// instance in the removal rule the rollback at (7) asks, or in a later
	// reap.

	// (7) Arm the deferred self-rollback IMMEDIATELY after create, before any
	// other work. ANY early return after create -- and before success is set --
	// destroys the just-created instance promptly (DESIGN Decision 4), unless
	// the removal rule keeps it (below). A Go
	// defer does not run on SIGKILL; the name+TTL reaper backstop closes that
	// remaining gap (the dispatch instance NAME, created atomically by provision,
	// is the backstop's eligibility signal, so no marker is required).
	//
	// The rollback also removes the dispatch's lineage entry, but only once
	// this dispatch has created it at (8a): an entry already present for the
	// same dispatch id is someone else's, and a refused create leaves it as
	// it was. The entry may already hold the session id (10a) when a
	// detached mapping write fails; it goes with the instance then, since an
	// entry exists exactly when the dispatch keeps its instance. A foreground
	// dispatch sets success before capture, so its entry is never removed
	// here; a change that moves that line must keep this true.
	//
	// Before anything is removed the rollback asks the removal rule about the
	// instance. The dispatch failed, so no session of its own is live there,
	// and the rule is told so; its process listing still keeps an instance a
	// live process works in. A keeping verdict leaves the instance, its
	// lineage entry and the authority copy all in place and prints the first
	// keeping check with the path it names. Only a destroy that succeeded
	// removes the entry and the copy, so neither outlives a kept instance's
	// record of what it was granted. An error that says the instance was
	// removed says it was kept instead when the rule keeps it.
	success := false
	entryCreated := false
	defer func() {
		if success {
			return
		}
		if keptByRule(cmd.ErrOrStderr(), workspaceRoot, rollbackUnit{
			Name:         res.Name,
			InstancePath: instancePath,
			Liveness:     removal.LivenessGone,
		}) {
			retErr = withKeptInstance(retErr)
			return
		}
		if err := destroyInstanceFunc(instancePath); err != nil {
			return
		}
		if entryCreated {
			_ = workspace.RemoveLineageEntry(workspaceRoot, dispatchID)
		}
		_ = workspace.RemoveAuthorityCopy(workspaceRoot, dispatchID)
	}()

	// (8) Drop the pending-marker carrying its own creation timestamp. This is
	// the FIRST action after arming rollback. The marker is a precision aid for
	// the backstop's age check, not its eligibility signal; the instance name
	// already makes a SIGKILL-orphaned instance reclaimable even if this write
	// never lands. A write failure rolls back via the deferred destroy above.
	if err := writeDispatchMarker(instancePath); err != nil {
		return fmt.Errorf("niwa: error: writing dispatch pending-marker: %w", err)
	}
	// (8-first-read) The brief's first read, recorded in the instance before
	// anything can launch there, so the guard the launch carries (9c) finds
	// it on the worker's first call. A write failure rolls back.
	if firstRead != nil {
		if err := firstread.Write(instancePath, *firstRead); err != nil {
			return fmt.Errorf("niwa: error: recording the brief's first read: %w", err)
		}
	}

	// (8a) Re-check the authority against what the instance was built from,
	// then write the record before anything can launch in the instance. A
	// failure either way returns with the rollback armed, so the instance
	// goes and nothing launches.
	authRecord, err := recheckDispatchAuthority(auth, workspaceRoot, wsConfigPath, instancePath, gc)
	if err != nil {
		return err
	}
	authRecord = stampDispatchRecord(authRecord, auth, dispatchID, parentSessionID)
	if err := writeAuthorityRecordFunc(instancePath, authRecord); err != nil {
		return fmt.Errorf("niwa: error: writing the dispatch's authority record: %w", err)
	}
	// A copy of the record goes to the workspace root, beside the lineage
	// store, so what this dispatch was granted still resolves once its
	// instance is gone, and caps what its children hold then. A failure
	// refuses the dispatch like the record's, and the rollback removes both.
	// Both writes go through the rewrite helper's merge-and-write path, over
	// an empty object; every write after launch, such as niwa authority
	// change's, is workspace.RewriteAuthorityRecord's, which writes this
	// copy first and the instance's second.
	if err := workspace.WriteAuthorityCopy(workspaceRoot, authRecord); err != nil {
		return fmt.Errorf("niwa: error: writing the copy of the dispatch's authority record: %w", err)
	}
	// The pass-on right, when --pass-on gave one, is added to both copies
	// through the rewrite helper, the one writer of a record after its first
	// write, before anything launches. A failure refuses the dispatch and
	// the rollback removes the instance and both copies.
	if len(auth.passOn) > 0 {
		if err := writeDispatchPassOn(workspaceRoot, instancePath, dispatchID, auth.passOn, time.Now()); err != nil {
			return fmt.Errorf("niwa: error: recording the dispatch's pass-on right: %w", err)
		}
	}
	// Right after the record, the dispatch's lineage entry goes into the
	// workspace root's store, outside the instance, so it outlives it. A
	// failure refuses the dispatch the same way: the rollback removes the
	// instance, and there is no entry of this dispatch's to remove.
	entry := dispatchLineageEntry(dispatchID, filepath.Base(instancePath), string(dispatchedAgent), time.Now(), auth)
	if err := createLineageEntryFunc(workspaceRoot, entry); err != nil {
		return fmt.Errorf("niwa: error: writing the dispatch's lineage entry: %w", err)
	}
	entryCreated = true

	// (9) The host global config was loaded once at (2a), before the agent
	// resolution that also reads it. gc below is that same result, and it is
	// never nil: a config that could not be loaded stopped the dispatch there.

	// (9a) Resolve the effective main-loop model. The --model flag wins; when it
	// is unset the host [global] dispatch_model default fills in; when neither is
	// set nothing is forwarded. The chosen value (a category or a versionless
	// vendor name) is resolved against the launched agent's own vocabulary to the
	// concrete name its --model receives, and an unrecognized value is forwarded
	// as-is with a warning rather than blocking the launch (see
	// resolveDispatchModel).
	effectiveModel := dispatchModel
	if effectiveModel == "" {
		effectiveModel = strings.TrimSpace(gc.Global.DispatchModel)
	}
	resolvedModel, modelWarning := resolveDispatchModel(spec, effectiveModel)
	if modelWarning != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: %s\n", modelWarning)
	}

	// (9a-derive) Derive the permission mode the worker launches with. An
	// operator's explicit --permission-mode always wins, for every agent, and
	// is the only one on the argv. Otherwise the machine's [global]
	// dispatch_permission_mode, already validated at (2a), applies. Otherwise a
	// workspace that declared `permissions = "bypass"` gets --permission-mode
	// bypassPermissions, because the CLI flag is the channel Claude Code honors
	// for a launched worker. The machine setting outranks the workspace posture
	// in both directions -- stricter or looser -- because how much a worker may
	// do unattended is the machine owner's call, not a shared repository's.
	//
	// The machine and workspace rungs are scoped to the agent whose permission
	// flag is Claude's own spelling (`--permission-mode`): Codex's equivalent
	// (`--sandbox`) takes an unrelated value vocabulary and Codex workers
	// already get full trust through WorkdirGrantArgs, so forwarding a Claude
	// mode there would be wrong rather than merely unhelpful. A machine setting
	// that cannot reach this agent forwards nothing and says nothing; it was
	// still validated at (2a), so a bad value stops a Codex dispatch too.
	//
	// The source of a forwarded mode goes to stderr: one line naming the
	// machine config for the machine setting, the long-standing line for the
	// workspace posture, and nothing for the flag (the operator typed it) or
	// when nothing is forwarded.
	//
	// The posture comes from the instance state Create just saved, never from
	// a generated settings document: what niwa writes into .claude/settings.json
	// is free to change, and a hand-edited or deleted settings file must not
	// grant or withhold the flag. The recorded value is trusted only because
	// this process provisioned the instance moments ago. Code that needs the
	// posture of an instance it did not just provision must re-resolve it from
	// configuration rather than read ClaudePermissions from existing state.
	//
	// A missing, unreadable, or unparseable state file withholds the flag with
	// a warning naming the file -- the worker then prompts rather than running
	// unattended -- and never fails the dispatch.
	recordedPermissions := ""
	state, stateErr := workspace.LoadState(instancePath)
	if stateErr == nil {
		recordedPermissions = state.ClaudePermissions
	}
	permissionMode, permSource := derivePermissionMode(dispatchPermissionMode, hostPermissionMode, recordedPermissions, spec.Flags)
	// An explicit --permission-mode sets the mode regardless of the posture, so
	// the warning is skipped then: it would describe a decision that changed
	// nothing. It still prints for an agent whose permission flag the
	// derivation never uses, which is noise rather than harm. The path is named
	// separately because a parse error does not carry it.
	if stateErr != nil && permissionMode == "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: warning: could not read %s (%v); treating the workspace's permissions posture as undeclared\n",
			filepath.Join(instancePath, workspace.StateDir, workspace.StateFile), stateErr)
	}
	permissionMode, permSource = auth.modes.narrow(cmd.ErrOrStderr(), permissionMode, permSource, spec.Flags, cfgPath)
	switch permSource {
	case permissionSourceHost:
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: using --permission-mode %s from [global] dispatch_permission_mode in %s\n", permissionMode, cfgPath)
	case permissionSourceWorkspace:
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: derived --permission-mode %s from the workspace's declared permissions posture\n", permissionMode)
	}

	// (9a-plugins) Under [claude] leave_user_config niwa installs nothing into
	// the person's Claude Code configuration, so a Claude Code worker gets the
	// declared plugins and niwa's own as plugin directories, after the
	// caller's. The setting is read from the effective config -- the value the
	// provisioning above recorded from the overlay-merged config, or the
	// workspace config's own -- never from whether the plugin list exists, so
	// a list gone missing is a refusal rather than a quiet launch without the
	// plugins. The one exception is a state file that can't be read, where the
	// recorded value is unknown and the workspace config's own may not carry an
	// overlay's: a list that is there then counts as the setting being on,
	// since apply writes it only under the setting and removes it otherwise.
	// The plugins are Claude Code plugins, and they ride the agent's plugin
	// directory flag, so an agent whose declaration has none (Codex) gets none
	// and isn't refused for them. A refusal here goes through the rollback,
	// which removes the instance.
	leaveUserConfig := (stateErr == nil && state.LeaveUserConfig) || wsConfig.LeavesUserConfig()
	if !leaveUserConfig && stateErr != nil {
		if _, err := os.Lstat(workspace.LaunchPluginsPath(instancePath)); err == nil {
			leaveUserConfig = true
		}
	}
	launchEnv := callerEnv
	if spec.Flags.PluginDir != "" && leaveUserConfig {
		var instanceRepos map[string]bool
		if stateErr == nil {
			instanceRepos = make(map[string]bool, len(state.Repos))
			for name := range state.Repos {
				instanceRepos[name] = true
			}
		}
		merged, err := mergeDeclaredPlugins(callerEnv, instancePath, instanceRepos)
		if err != nil {
			return err
		}
		launchEnv = merged
	}

	// Read the instance's materialized settings once, for the remote-control
	// default-fill in (9c) and the keep-alive resolution in (9d). A missing,
	// unreadable, or malformed file degrades to "downstream unset" for both.
	inst, _ := readInstanceSettings(instancePath)

	// (9b) Build the pass-through argv. Flags become discrete argv elements --
	// never string-concatenated -- so a crafted value cannot inject a flag
	// (DESIGN Decision 8). The spelling of each flag is the launched agent's,
	// and an intent that agent has no flag for is dropped rather than guessed
	// at.
	passthrough := buildDispatchPassthrough(spec.Flags, forwardedName, resolvedModel, permissionMode)

	// (9b-host) The host [global] settings as a value. Both the inbound
	// resolution in (9c) and keep-alive in (9d) read it; remote control's block
	// below reads gc.Global directly. An unreadable or malformed config.toml
	// never gets this far -- it stopped the dispatch at (2a) -- and a missing
	// one loaded as the zero settings, which is "no machine setting" for each
	// of them while their flags still apply.
	hostGlobal := gc.Global

	// (9c) The launch settings document, built from its contributors: remote
	// control's default-fill first, then accepting messages from other
	// sessions, lineage resource attributes, and the MCP approval (below).
	//
	// Remote-control-on-dispatch default-fill: when the host preference
	// (~/.config/niwa/config.toml [global].remote_control_on_dispatch) is on and
	// the dispatched instance left remoteControlAtStartup unset, add the Claude
	// Code Remote key to the launch settings document so the worker starts
	// steerable. The document rides the settings flag as two discrete argv
	// elements (no shell interpolation). This is the only dispatch-exclusive
	// seam, so the default never leaks to interactive, ephemeral, or
	// `niwa apply` sessions. Neither read fails the dispatch here: a missing
	// global config degrades to "no injection" (the preference is treated as
	// unset), an unreadable one already stopped the dispatch at (2a), and an
	// unreadable instance settings file is treated as "downstream unset" -- so
	// the host default-fill still applies. The global config is loaded once at (2a) and
	// reused here. The instance settings were read once too, ahead of (9b) at
	// (9a-derive) -- the keep-alive resolution in (9d) consults the same
	// projection.
	//
	// Remote control is its own capability row, and it reaches a session as a
	// settings document the agent reads. Its key goes in only when the
	// declaration says it's implemented and the agent has a settings flag
	// (rcDeliverable).
	//
	// The launch has one settings slot, so remote control does not append its
	// own document. It adds its key to launchSettings, and the map is rendered
	// once below into a single --settings element (see renderLaunchSettings).
	// rcInjected is set from remote control's own inject decision, never from
	// whether a document was rendered: keep-alive reads it in (9d), and a
	// document carrying some other contributor's key must not arm keep-alive on
	// a worker that starts without remote control. A new contributor adds its
	// own block after the last contributor and before the render call, deciding and
	// recording for itself whether its key went in.
	launchSettings := map[string]any{}
	passthroughNames, unsetNames := dispatchEnvLists(wsConfig)
	rcInjected := false
	rcDecl, rcErr := agentplan.Lookup(agentplan.RemoteControl, dispatchedAgent)
	rcDeliverable := rcErr == nil && rcDecl.State == agentplan.StateImplemented && spec.Flags.Settings != ""
	if rcDeliverable {
		// The eligibility check must inspect the environment the worker
		// inherits, so the warning describes the worker's actual auth context.
		// That is os.Environ() less the [session.dispatch_env] unset names,
		// which the launch environment below removes. The same launch also
		// sets OTEL_RESOURCE_ATTRIBUTES and NIWA_REAP_KEY, which have no
		// bearing on eligibility. Any other divergence between the two must
		// be mirrored here.
		eligibilityEnv, _ := shapeLaunchEnv(os.Environ(), launchEnvShape{Unset: unsetNames})
		inject, warning := resolveDispatchRemoteControl(gc.Global, inst, eligibilityEnv)
		if warning != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: %s\n", warning)
		}
		if inject {
			launchSettings[config.RemoteControlAtStartupKey] = true
			rcInjected = true
		}
	}
	// Accepting messages from other sessions is the second contributor. The
	// --accept-session-messages flag is resolved over the machine setting, and
	// the declaration then says whether this agent can receive the behavior at
	// all, in the shape remote control's gate uses. inboundApplied is the one
	// record that the key went in. The audit line after step (12) prints
	// exactly when it is true, so it cannot claim a worker accepts messages
	// when the document did not say so. Only the flag earns a warning
	// when the agent cannot receive it; a machine setting asks for every
	// dispatch, so it stays quiet on the ones it cannot reach.
	inbound := resolveDispatchInboundAcceptance(dispatchAcceptSessionMessages, hostGlobal)
	inboundDecl, inboundErr := agentplan.Lookup(agentplan.DispatchInboundAcceptance, dispatchedAgent)
	inboundDeliverable := inboundErr == nil && inboundDecl.State == agentplan.StateImplemented && spec.Flags.Settings != ""
	inboundApplied := false
	switch {
	case !inbound.on:
		// Not asked for, or turned off. Nothing goes in the document.
	case !inboundDeliverable:
		if inbound.source == inboundSourceFlag {
			fmt.Fprintf(cmd.ErrOrStderr(), inboundUndeliverableFormat+"\n", dispatchedAgent, inboundDecl.Reason)
		}
	default:
		launchSettings[config.CrossSessionInboundKey] = crossSessionInboundAccept
		inboundApplied = true
	}
	// The launch environment is the third contributor, and its value is the
	// first non-constant value this document carries (see
	// renderLaunchSettings). It holds the lineage resource attributes, the
	// names [session.dispatch_env] passes through, and the reap key, and
	// applyLaunchEnv puts the same values into the launched process's
	// environment, so whichever of a settings env block and the launch
	// environment the agent lets win, the worker ends up with them. Lineage
	// is composed only where the declaration says the agent receives it and
	// it has a settings flag.
	lineageValue := ""
	lineageDecl, lineageErr := agentplan.Lookup(agentplan.DispatchResourceAttributes, dispatchedAgent)
	if lineageErr == nil && lineageDecl.State == agentplan.StateImplemented && spec.Flags.Settings != "" {
		lineageValue = composeDispatchLineage(cmd.ErrOrStderr(), spec, lineageInputs{
			DispatchID:      dispatchID,
			Slug:            lineageSlug(slug),
			ParentSessionID: parentSessionID,
			RequestedSkill:  dispatchSkill,
			BriefID:         briefID,
			Workspace:       lineageWorkspace(wsConfig, cmd.ErrOrStderr()),
			AuthorityLevel:  authRecord.Level.String(),
			AuthorityGrant:  grantAttribute(authRecord),
			Purpose:         auth.purposeValue(),
		})
	}
	// The reap key is the dispatch id, set whether or not a lineage value
	// was composed, so the on-reap command can name this session once niwa
	// removes it. NIWA_DISPATCH_ID and NIWA_WORKSPACE are set for every
	// agent, so tools inside the worker can name the dispatch and workspace
	// they run under. A workspace name that doesn't fit their alphabet is
	// left out with a warning that doesn't quote it. An agent with no
	// settings flag gets the process environment only.
	identityWorkspace := ""
	if wsConfig != nil {
		identityWorkspace = wsConfig.Workspace.Name
	}
	if identityWorkspace != "" && !validDispatchIdentity(identityWorkspace) {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: %s left out: the workspace name doesn't fit its alphabet\n", config.WorkspaceEnv)
		identityWorkspace = ""
	}
	baseEnv := os.Environ()
	// The worker's koto dispatcher is the session that ran this dispatch,
	// whatever the caller's shell or [session.dispatch_env] would pass.
	kotoAnchor, kotoPrefix, kotoNotice := callerKotoDispatcher(os.Getenv, parentSessionID)
	if kotoNotice != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: %s\n", kotoNotice)
	}
	envShape := launchEnvShape{
		KotoDispatcher:   true,
		DispatcherAnchor: kotoAnchor,
		DispatcherPrefix: kotoPrefix,
		Lineage:          lineageValue,
		Passthrough:      passthroughNames,
		Unset:            unsetNames,
		ReapKey:          dispatchID,
		DispatchID:       dispatchID,
		Workspace:        identityWorkspace,
		// The dispatch mode, interactive or auto, is set on every dispatch,
		// in both halves.
		Mode: workerMode,
		// The purpose the lineage entry records, set only when there is one.
		Purpose: auth.purposeValue(),
		// A profile's env values and its marker ride the env shape, so they
		// reach the settings env block and the process environment alike,
		// except the compaction window, which goes in the settings env block
		// only. The shape must hold them before applyLaunchEnv consumes it.
		Profile:    profile.Name,
		ProfileEnv: profile.Env,
		// Where the session finds its own state file, in both halves.
		SessionStateDir: workspace.SessionStateDir(workspaceRoot),
		// The worker's own caller key; its hash goes in the mapping at (11).
		CallerKey: mintCallerKey(cmd.ErrOrStderr()),
		// niwa's wake pass is the program that ends this session's waits.
		WakeWatcherOn: wakeWatcherOnPath(),
	}
	// A caller's --environment PATH directories go first on the worker's
	// PATH, in both halves. They are the worker's alone: niwa's own lookups,
	// the agent binary's included, keep the PATH niwa started with.
	if launchEnv != nil {
		envShape.PathPrefix = launchEnv.PathDirs
	}
	workerEnv := applyLaunchEnv(spec, launchSettings, baseEnv, envShape)
	statePath := filepath.Join(instancePath, workspace.StateDir, workspace.StateFile)
	// The MCP approval is the fourth contributor, and the second non-constant
	// value (see renderLaunchSettings). A dispatched worker ignores the
	// enabledMcpjsonServers list in the instance's own settings files and
	// stops on the per-server approval prompt; the launch document outranks
	// them, so the same list sent here lets it start the servers niwa
	// generated. The names come from the state Create just saved, read above
	// for the permissions posture, never from the generated settings.json,
	// which a person or tool can edit. The key goes in whatever the
	// permission mode and whether or not the workspace opted into instance
	// trust: the worker's project is the instance root, whose .mcp.json niwa
	// wrote. enableAllProjectMcpServers is never sent.
	//
	// Every refusal below comes after (7), so the rollback armed there
	// removes the instance.
	switch {
	case stateErr != nil && shareCapsMCPServers(authRecord):
		// A capped share must keep the worker from every server the instance
		// approves that it doesn't hold, and only the state lists those: some
		// may come from outside [mcp.servers]. Without it a launch document
		// can't disable them, and a launch with none can't tell whether it
		// would start one.
		return cappedUnreadableStateError(statePath, stateErr, authRecord)
	case spec.Flags.Settings == "":
		// An agent with no settings flag (Codex) has no launch document to
		// disable servers in. Per-server command-line overrides aren't a
		// substitute: one naming a server no config layer defines fails the
		// agent's whole config load (measured against codex 0.157.1, as is
		// a whole-table override merging rather than replacing). So a capped
		// share is refused when it withholds a server the instance approves,
		// or when the worker's own configuration enables one it doesn't hold
		// (see checkNoSettingsMCPCap).
		if shareCapsMCPServers(authRecord) {
			if err := checkNoSettingsMCPCap(cmd.Context(), spec, dispatchedAgent, instancePath, workerEnv, state.ApprovedMCPServers, authRecord); err != nil {
				return err
			}
		}
	case stateErr != nil:
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: warning: could not read %s (%v); the worker's MCP servers are not approved at launch and may prompt for approval\n",
			statePath, stateErr)
	default:
		// The record's share caps the list: a server the session doesn't
		// hold is left out and disabled, so the worker neither approves nor
		// starts it even where the instance's own settings approve it.
		held, withheld := shareMCPApproval(state.ApprovedMCPServers, authRecord)
		// A withheld server the disabled list can't carry (outside the name
		// pattern, or past the count limit) would stay approvable through the
		// instance's own settings. Only a capped share withholds anything, so
		// only a capped dispatch is refused here.
		disabled, undisableable := filterMCPServerNames(withheld)
		if len(undisableable) > 0 {
			return undisableableWithheldError(undisableable, authRecord)
		}
		// A held server left out of the approval only prompts, so it warns.
		// Only an uncapped dispatch can get here with one: a share holds
		// names the launch pattern accepts, and no more than a list carries.
		kept, dropped := filterMCPServerNames(held)
		for _, name := range dropped {
			fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: warning: MCP server %s left out of the launch approval: %s\n", quoteDroppedName(name), droppedNameReason(name))
		}
		if len(kept) > 0 {
			launchSettings[config.EnabledMcpjsonServersKey] = mcpApprovalList{names: kept}
		}
		if len(disabled) > 0 {
			launchSettings[config.DisabledMcpjsonServersKey] = mcpApprovalList{names: disabled}
		}
	}
	// The hooks key is the fifth contributor, shared by two hooks. The
	// first-read guard: resolveFirstRead already refused a --first-read this
	// agent can't carry, so the settings flag is there whenever firstRead is
	// set. And the resumed hook, on every launch that carries a settings
	// document, which records each resume of the session in its state ledger
	// so the resumed turn reads unattributed (instance_resumed_hook.go). The
	// settings document is what a resume re-applies the hook from, so a
	// launch without one has nowhere to hold it.
	withFirstRead := firstRead != nil && spec.Flags.Settings != ""
	withResumed := spec.Flags.Settings != ""
	if withFirstRead || withResumed {
		niwaPath, err := os.Executable()
		if err != nil {
			return fmt.Errorf("niwa: error: locating niwa for the first-read guard: %w", err)
		}
		launchSettings[launchHooksKey] = launchHooks(niwaPath, withResumed, withFirstRead)
	}
	// A dispatch profile's settings keys are the sixth contributor, and its
	// deny list the fourth non-constant value (see renderLaunchSettings). The
	// profile was resolved for this agent at (2d'), which refuses an agent
	// whose row isn't implemented, so an agent with no settings flag never
	// gets here with keys. Without --profile there are none.
	if err := profile.addTo(launchSettings); err != nil {
		return fmt.Errorf("niwa: error: %w", err)
	}
	// Two discrete argv elements, and none at all when no contributor added a
	// key. An agent with no settings flag has nowhere for the document to go,
	// so every contributor must check spec.Flags.Settings itself before adding
	// a key and recording that it did, as remote control does through
	// rcDeliverable. A contributor that skipped its check is a niwa bug, and
	// the dispatch fails on it (the rollback armed at (7) removes the
	// instance). Dropping the document instead would leave that contributor's
	// record saying its key was sent, and appending it would launch with an
	// empty flag element and a stray document.
	launchDoc := ""
	if doc, ok := renderLaunchSettings(launchSettings); ok {
		if spec.Flags.Settings == "" {
			return fmt.Errorf("niwa: error: internal: a launch setting was added for the %q agent, which has no settings flag", dispatchedAgent)
		}
		passthrough = append(passthrough, spec.Flags.Settings, doc)
		launchDoc = doc
	}
	// A caller's plugin directories ride after the settings document, one
	// flag and directory pair each, in the order the caller gave them, then
	// the declared plugins and niwa's own under leave_user_config.
	// resolveLaunchEnvironment refused an agent with no flag for the caller's,
	// and the declared ones are merged in only when the agent has the flag
	// (spec.Flags.PluginDir), so a missing spelling here is a niwa bug, and
	// the rollback removes the instance.
	if launchEnv != nil {
		pluginArgs, ok := pluginDirArgs(spec, launchEnv.PluginDirs)
		if !ok {
			return fmt.Errorf("niwa: error: internal: plugin directories were given for the %q agent, which has no plugin directory flag", dispatchedAgent)
		}
		passthrough = append(passthrough, pluginArgs...)
	}

	// (9d) Keep-alive arming. The opt-in resolves flag > downstream > host
	// default (resolveDispatchKeepAlive); a missing host config degrades to
	// "host default unset" through the zero GlobalSettings at (9b-host), and an
	// unreadable one never gets past (2a), so keep-alive -- like remote-control
	// -- can never fail the dispatch from here. When
	// it resolves on AND the worker starts with remote control (either injected
	// above or decided downstream), prepend the fixed self-arm instruction to
	// the task prompt (channel B2; see dispatch_keepalive.go for why the
	// SessionStart channel does not reach a dispatched worker). The instruction
	// rides the same single argv element as the prompt, so the D8
	// no-shell-interpolation guard is preserved, and its fixed size was already
	// reserved by step (1):
	// maxPromptBytes is the exec ceiling minus dispatchPromptReserve, which is
	// this constant's length, so a prompt that got here can absorb the prepend
	// and still fit in one argv element. This is a reservation, not a margin:
	// grow the instruction and maxPromptBytes shrinks by the same amount.
	// Requesting keep-alive without remote control warns and arms nothing --
	// the dispatch itself always proceeds. Without the opt-in this block
	// changes nothing: the launch stays byte-identical.
	//
	// keepAliveArmed records that the arming actually happened (resolved on AND
	// remote control on); it is what the durable mapping carries in step (11),
	// so `niwa list` reports sessions genuinely kept alive, not mere requests.
	// promptPrefix is niwa-authored text that always rides the argv element.
	// Keeping it separate from the developer's prompt is what lets the launcher
	// spill only the latter: once the two are concatenated the distinction is
	// gone, and a spill would write niwa's arming instruction into the file
	// where the developer's text belongs -- producing a session recorded and
	// reported as kept alive that was never actually armed.
	//
	// Keep-alive is its own capability row too, and it is the row that says
	// whether keeping a dispatched session warm is a thing that exists for this
	// agent at all. Consulting the declaration is what stops the arming from
	// being attempted for an agent with no bridge to keep warm.
	kaDecl, kaErr := agentplan.Lookup(agentplan.DispatchKeepAlive, dispatchedAgent)
	keepAliveDeliverable := kaErr == nil && kaDecl.State == agentplan.StateImplemented

	promptPrefix := ""
	keepAliveArmed := false
	switch {
	case !resolveDispatchKeepAlive(dispatchKeepAlive, hostGlobal, inst):
		// Not asked for. Nothing to say and nothing to do.
	case !keepAliveDeliverable:
		// Asked for and undeliverable. Saying so is the point: a flag that is
		// silently ignored for one agent is a developer believing they armed
		// something they did not, and the declaration already carries the
		// sentence that explains why.
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: --keep-alive does not apply to the %q agent and was ignored. %s\n",
			dispatchedAgent, kaDecl.Reason)
	case !remoteControlEnabled(rcInjected, inst):
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: %s\n", keepAliveNonRCWarning)
	default:
		promptPrefix = keepAliveArmingInstruction
		keepAliveArmed = true
	}

	// (9e) The authority block, ahead of everything else in the prefix. It is
	// rendered now, after the record and the lineage entry were written at
	// (8a), from the check answer for this dispatch and the permission mode
	// (9a-derive) settled, and never from the prompt. It rides the prefix so
	// the developer's prompt stays byte-identical and a spill never moves it
	// into the task file. A record that can't be read gives the block that
	// says so; it never fails the dispatch.
	promptPrefix = dispatchAuthorityPrompt(spec, renderAuthorityBlock(workspaceRoot, instancePath, dispatchID, permissionMode)) + promptPrefix

	// (9b) The process model, resolved from both of its inputs: what this
	// agent's runner is, and whether this invocation asked to detach. Reading
	// the declaration alone could not see the flag; see RunnerKind.ModeFor.
	//
	// Without --detach, a foreground runner's turn runs here, in this terminal,
	// and this call does not return until it ends. The developer watches the
	// work; for that runner, that is what attaching would have been.
	launchMode := spec.Runner.ModeFor(dispatchDetach)

	// The last point a signal stops the dispatch rather than niwa. Nothing
	// between provisioning and here watches prepCtx, so a signal that came
	// meanwhile is read now, and the rollback armed at (7) removes the
	// instance before any worker exists in it. The handler is only released
	// when no signal came: after one, the deferred release runs after the
	// rollback, so the grace period still bounds it.
	if !dispatchInterrupted(prepCtx) {
		releaseInterrupt()
	}
	if dispatchInterrupted(prepCtx) {
		return interruptedDispatchError(prepCtx, "before its worker was launched; "+instanceRemovedClause)
	}

	// (9b-own) niwa's own plugin as an agent that reads skills out of a
	// delivered tree loads it: for Codex, the instance root's
	// .codex/skills/niwa, a link to the tree apply extracts at
	// .niwa/plugin/niwa. It gets the check a Claude Code worker's plugin
	// directory gets at (9a-plugins), with the same refusal, here as the last
	// step before the launch so the least time passes between the two. An
	// agent with no such delivery (Claude Code) is checked for nothing. A
	// refusal goes through the rollback, which removes the instance.
	if err := checkDeliveredNiwaPlugin(dispatchedAgent, instancePath); err != nil {
		return err
	}

	// (9c) Open the capture window: from here until the mapping is written, the
	// worker may be running with nothing that ties its session id to this
	// dispatch, so `niwa authority check` binds it through the agent's own
	// session records while the capture-pending file exists and this process
	// is alive. The window closes on every way out of this function: after the
	// mapping write below, and on every return before it through the defer.
	closeCaptureWindow, err := openCaptureWindow(instancePath, dispatchID, dispatchedAgent)
	if err != nil {
		return fmt.Errorf("niwa: error: recording the pending session capture: %w", err)
	}
	defer closeCaptureWindow()

	if err := dispatchLaunch(cmd.Context(), launchRequest{
		Spec:        spec,
		Mode:        launchMode,
		InstanceDir: instancePath,
		Prefix:      promptPrefix,
		Body:        prompt,
		Passthrough: passthrough,
		Env:         workerEnv,
		Stdout:      cmd.OutOrStdout(),
		Stderr:      cmd.ErrOrStderr(),
	}); err != nil {
		return fmt.Errorf("niwa: error: launching dispatch worker: %w", err)
	}

	// (10) Capture the worker's session id AND the handle a developer reaches it
	// by, correlating the launched agent's own session records against this
	// instance directory. The id keys the durable mapping; the handle is what
	// the agent's management verbs accept, and for one agent those two are
	// different strings, which is why capture returns both rather than deriving
	// one from the other.
	//
	// On failure the deferred rollback destroys the instance DIRECTORY, but the
	// background worker launched above may still be running: capture failed, so
	// we never obtained its session id and cannot stop it. The orphaned process
	// has no mapping and is harmless, but it is not auto-killed -- the user must
	// stop it manually. The backstop reclaims the directory, not the process.
	//
	// The rollback also destroys the worker's own log, which is the only place
	// the real cause is written down. A worker that died at startup -- a flag it
	// would not parse, a configuration it would not load -- says so there, writes
	// no session record, and is reported here as a capture timeout, which
	// describes the symptom and not the cause. So the log's tail is read out
	// BEFORE returning, while the directory still exists.
	//
	// The foreground path disarms the rollback BEFORE capture instead, and the
	// difference is which of the two is the deliverable. Detached, the worker
	// started moments ago and the instance holds nothing but its own logs, so
	// destroying it costs a diagnostic and no work. Foreground, the launch
	// already waited for the turn to end and everything the worker produced is
	// inside this directory: a run that did real work and then failed to yield
	// a discoverable session record -- a refused prompt, a crash after writing
	// files, a record the scanner cannot match -- would have its output deleted
	// by a rollback armed for the case where there was none.
	if launchMode == agentplan.LaunchForeground {
		success = true
	}

	recordsRoot := recordStoreRoot(spec.Records, userHomeDir(), os.Getenv)
	// The poll's deadline depends on what it is waiting for. Detached, the
	// worker started moments ago and the record is about to appear, so the full
	// timeout is the point. Foreground, the launch already waited for the turn
	// to end -- the record either exists on the first pass or never will, and
	// waiting the full thirty seconds after the developer watched the turn
	// finish buys nothing while rescanning the whole record store roughly
	// twelve hundred times.
	captureTimeout := dispatchCaptureTimeout
	if launchMode == agentplan.LaunchForeground {
		captureTimeout = dispatchForegroundCaptureTimeout
	}
	// A test seam: a functional test holds dispatch here, worker launched and
	// capture not yet started, to read what the worker reads in that gap.
	_ = testfault.Maybe("dispatch-before-capture")
	sessionID, handle, err := dispatchCapture(spec.Records, recordsRoot, instancePath, captureTimeout, nil, 0)
	if err != nil {
		if launchMode == agentplan.LaunchForeground {
			// The turn ran here, so the developer has already seen whatever the
			// worker said; what they need is the directory and why there is no
			// session to resume.
			//
			// Keeping it means more than not deleting it now. Without a
			// mapping this directory is exactly what the reaper's backstop
			// exists to reclaim, so the retain marker is what makes "kept" true
			// past the next sweep rather than for thirty minutes.
			reason := fmt.Sprintf("a %s turn finished here but no session record was found, so niwa could not identify the session", spec.Binary)
			if mErr := writeDispatchRetainMarker(instancePath, reason); mErr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(),
					"niwa: warning: could not mark %s to be kept, so a later sweep may reclaim it: %v\n", instancePath, mErr)
			}
			removeDispatchMarker(instancePath)
			fmt.Fprintf(cmd.ErrOrStderr(),
				"niwa: warning: the turn ended but no session record was found, so there is nothing to resume: %v\n", err)
			fmt.Fprintf(cmd.ErrOrStderr(),
				"niwa: the work is kept at %s -- remove it with `niwa destroy` when you are done with it\n", instancePath)
			return nil
		}
		if tail := readWorkerLogTail(instancePath, spec.Binary); tail != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "niwa: the %s worker's own output, which the rollback is about to delete:\n%s\n", spec.Binary, tail)
		}
		// The worker was launched and may still be running, so the error
		// names the dispatch and the instance: the session-unknown refusal
		// carries them. Its text is "niwa: error: capturing dispatch session
		// id: " and the capture's error, as it always was.
		return &sessionUnknownError{err: err, dispatchID: dispatchID, instanceName: res.Name, instancePath: instancePath}
	}

	// (10a) Record the session id in the lineage entry, before the mapping
	// write, so a foreground dispatch whose mapping write then fails, which
	// keeps its instance, still has it recorded. The entry is otherwise
	// complete, so a failure here costs only the id: it warns and the
	// dispatch goes on.
	if err := completeLineageEntryFunc(workspaceRoot, dispatchID, sessionID); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(),
			"niwa: warning: could not record the session id in the lineage entry %s: %v\n",
			filepath.Join(workspace.LineageDir(workspaceRoot), dispatchID+".json"), err)
	}

	// The second seam: the lineage entry names the session, the mapping doesn't
	// exist yet.
	_ = testfault.Maybe("dispatch-before-mapping")

	// (11) Write the durable ephemeral, dispatch-origin mapping keyed on the
	// session id. The mapping records which agent launched the session, because
	// every later question about it -- is it still there, how do I get back into
	// it -- is answered against that agent's own declaration, and a reader that
	// had to infer the agent from the shape of an id would be guessing.
	mapping := workspace.SessionMapping{
		SessionID:    sessionID,
		InstanceName: res.Name,
		InstancePath: instancePath,
		Agent:        string(dispatchedAgent),
		Handle:       handle,
		Ephemeral:    true,
		Origin:       workspace.MappingOriginDispatch,
		Label:        dispatchLabel,
		KeepAlive:    keepAliveArmed,
		SessionName:  forwardedName,
		// The dispatch's identity and its caller, for `niwa list --json`: the
		// same values the worker's lineage attributes carry, on a surface a
		// developer can read while the session exists.
		DispatchID:      dispatchID,
		ParentSessionID: parentSessionID,
		DispatchProfile: profile.Name,
		DispatchMode:    workerMode,
		Purpose:         auth.purposeValue(),
		DispatchRole:    dispatchRole,
		// The same boolean that gates the audit line at (12a), so the record
		// and the line can never disagree about this session.
		AcceptsSessionMessages: inboundApplied,
		CallerKeySHA256:        callerKeyHash(envShape.CallerKey),
		Created:                time.Now().UTC(),
	}
	if err := workspace.WriteSessionMapping(workspaceRoot, mapping); err != nil {
		// The same hazard as the capture-failure branch, on a narrower path.
		// Foreground, the rollback was already disarmed above, so returning
		// here leaves a dispatch-named unmapped instance holding a finished
		// turn's work -- the backstop's exact target, deleted half an hour
		// later. Detached there is nothing to keep and the rollback is still
		// armed, so the deferred destroy does the right thing and this does
		// not run.
		if launchMode == agentplan.LaunchForeground {
			reason := fmt.Sprintf("a %s turn finished here but its session mapping could not be written, so niwa cannot find the session again", spec.Binary)
			if mErr := writeDispatchRetainMarker(instancePath, reason); mErr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(),
					"niwa: warning: could not mark %s to be kept, so a later sweep may reclaim it: %v\n", instancePath, mErr)
			}
			removeDispatchMarker(instancePath)
			fmt.Fprintf(cmd.ErrOrStderr(),
				"niwa: the work is kept at %s -- remove it with `niwa destroy` when you are done with it\n", instancePath)
		}
		return fmt.Errorf("niwa: error: writing dispatch session mapping: %w", err)
	}
	// A mapped session is one a wake pass may have to end a wait for.
	touchWakeNeeded(cmd.ErrOrStderr(), "niwa dispatch")

	// (11a) Record what the worker was launched with, outside the instance,
	// so a later resume can bring it back in the same posture after the
	// instance is gone. It also holds a keyless manager's only link to the
	// worker (RecordParentDispatch), which niwa stop, cleanup and retire
	// follow and the warning at (11b) reads, so it's written before that. A
	// failed write costs the later resume and that link: it warns and the
	// dispatch goes on.
	launchRecord := workspace.LaunchRecord{
		DispatchID:      dispatchID,
		SessionID:       sessionID,
		Agent:           string(dispatchedAgent),
		InstanceName:    res.Name,
		PermissionMode:  permissionMode,
		SessionName:     forwardedName,
		Model:           resolvedModel,
		Settings:        launchDoc,
		Env:             launchEnvValues(baseEnv, envShape),
		DispatchProfile: profile.Name,
		DispatchMode:    workerMode,
		DispatchRole:    dispatchRole,
		Attribution:     launchRecordAttribution(workspaceRoot),
	}
	launchRecord.RecordParentDispatch = launchRecordParentDispatch(workspaceRoot, dispatchID, launchRecord.Attribution)
	// The record keeps each directory as the caller wrote it, and the PATH
	// the worker would have had without them, so a resume can rebuild and
	// check the composed PATH exactly. Its plugin directories are the merged
	// list the worker got, declared plugins included, so a resume or retask
	// re-checks every copy the worker was launched with.
	if launchEnv != nil {
		recorded := &workspace.LaunchEnvironment{
			PathDirs:   launchEnv.PathDirs,
			PluginDirs: launchEnv.PluginDirs,
		}
		if len(launchEnv.PathDirs) > 0 {
			recorded.BasePath = launchBasePath(baseEnv, envShape.Unset)
		}
		launchRecord.Environment = recorded
	}
	if err := writeLaunchRecordFunc(workspaceRoot, launchRecord); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(),
			"niwa: warning: could not write the launch record %s: %v\n",
			filepath.Join(workspace.LaunchDir(workspaceRoot), dispatchID+".json"), err)
	}
	// (11b) Every record niwa stop, cleanup and retire read their links from
	// has been written, or failed to be, so the links can be read as they
	// will be.
	warnUnlinkedWorker(cmd.ErrOrStderr(), workspaceRoot, dispatchID, res.Name, auth.callerAgent, launchRecord.Attribution)

	// (12) The mapping is durable. Close the capture window (the mapping binds
	// the session from now on, and an attach below can hold this process open
	// for the whole session), remove the pending-marker and disarm rollback.
	closeCaptureWindow()
	removeDispatchMarker(instancePath)
	success = true

	// Hand the session to the host's session watcher, which only observes
	// and records; it takes only the agents whose listing it reads. Nothing
	// here can fail the dispatch: the session is launched and mapped, and a
	// watcher that didn't start costs only its record, said in one stderr
	// line.
	watchDispatchedSession(cmd.ErrOrStderr(), userHomeDir(), spec,
		observerMarker(sessionID, dispatchID, workspaceRoot, instancePath, time.Now()))

	// (12a) Say what this worker accepts from other sessions, and only now.
	// Every failure above -- the launch, the capture, the mapping write --
	// returns before this line, so it never describes a session that has no
	// durable mapping. It goes to stderr, ahead of step (13)'s
	// stdout hints, which stay the same whether or not the behavior is on.
	// The override line is for a developer whose machine setting would have
	// applied: an agent that could not receive the behavior gets none, because
	// nothing was overridden there.
	//
	// attachFollows is the one place step (14)'s third outcome is decided, and
	// it is decided here because the one-time explanation needs it too: a
	// paragraph printed just before the agent's resume verb takes the terminal
	// is a paragraph the developer never reads, and niwa would then remember
	// having shown it. So when an attach follows, the explanation waits for it
	// to return; when none does, it goes out right behind the audit line.
	attachFollows := launchMode != agentplan.LaunchForeground && spec.ResumeDuringTurn && !dispatchDetach
	switch {
	case inboundApplied:
		fmt.Fprintln(cmd.ErrOrStderr(), inboundAuditLine(inbound.source))
		if !attachFollows {
			showInboundExplanationBesideConfig(cmd.ErrOrStderr())
		}
	case inbound.overrodeMachineOn && inboundDeliverable:
		fmt.Fprintln(cmd.ErrOrStderr(), inboundOverrideLine)
	}
	if profile.Name != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa dispatch: launched with dispatch profile %q\n", profile.Name)
	}

	// (13) Print the session id and the launched agent's own management hints.
	// The headline prints the session id, which is the durable mapping key a
	// developer can correlate; the hints print the handle, because that is what
	// the agent's verbs accept. The verbs come from the agent's declaration
	// rather than from a list here, so niwa never offers a command the binary
	// does not have.
	//
	// Under --json the document takes the report's place on stdout, and
	// everything this command says on stderr stays there. --json comes only
	// with --detach, so no attach follows the document.
	out := cmd.OutOrStdout()
	if dispatchJSON {
		if err := writeDispatchDoc(out, sessionCandidate{
			DispatchID:    dispatchID,
			SessionID:     sessionID,
			ShortID:       handle,
			SessionName:   forwardedName,
			InstanceName:  res.Name,
			InstancePath:  instancePath,
			WorkspaceRoot: workspaceRoot,
			Agent:         string(dispatchedAgent),
		}); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "%v\n", err)
		}
	} else {
		fmt.Fprintf(out, "Dispatched session %s\n", sessionID)
		fmt.Fprintf(out, "  instance: %s\n", instancePath)
		// The session name goes right under the instance, which shares its
		// token. It is printed only when one was forwarded, so an unnamed
		// dispatch and an agent with no display-name flag report exactly
		// what they did before.
		if forwardedName != "" {
			fmt.Fprintf(out, "  session name: %s\n", forwardedName)
		}

		for _, line := range reentryHints(spec, handle, instancePath) {
			fmt.Fprintf(out, "  %s\n", line)
		}
	}

	// (14) The last step is about the session the developer ends up in, and
	// which of three things happens is decided by the process model the launch
	// actually used rather than by the flag alone.
	//
	// A foreground turn has already ended by the time this runs -- the launch
	// waited for it -- so there is nothing to attach to and nothing to
	// apologize for. What is left to say is that the turn ended, which is the
	// only thing a finished run of that kind honestly reports.
	if launchMode == agentplan.LaunchForeground {
		fmt.Fprintf(cmd.ErrOrStderr(),
			"niwa: the turn ended. That is what the run reports -- not whether the task succeeded -- so read the work, and resume the session with the command above to carry on.\n")
		return nil
	}

	// Otherwise the worker is still going. An agent that will not hand over a
	// session in that state would answer an attach with an error from its own
	// session store, which reads like a broken dispatch rather than like a
	// thing that resolves itself a minute later. Say what is true instead: the
	// hint above is already the command to run, so this does not repeat it.
	// This holds whether or not --detach was passed, because in both cases the
	// worker is running and the session is not yet openable.
	//
	// The text is built by unopenableSessionNotice rather than written inline
	// so a test can name this exact message. Its words are not distinctive:
	// "still running" also appears in the reaper's sparing report, which
	// reaches the same stderr on the same command because the opportunistic
	// sweep runs at the top of every dispatch. A test grepping for a substring
	// could pass with this message reworded away and fail with it absent but a
	// spared instance present, so it greps for nothing and calls this instead.
	if !spec.ResumeDuringTurn {
		fmt.Fprint(cmd.ErrOrStderr(), unopenableSessionNotice(spec.Binary))
		return nil
	}

	// And for an agent that does hand one over, step the terminal into the new
	// session through its own resume verb, keyed on the handle, unless the
	// developer asked to be left where they are. A failure here is NON-fatal:
	// the session and instance survive, so degrade to a warning and never roll
	// back or delete the mapping (success is already true; DESIGN Decision 1).
	//
	// attachFollows, hoisted at (12a), is this branch's own condition: the two
	// returns above have already ruled out the other launch shapes, so all it
	// adds here is --detach. Reading it rather than repeating the flag check
	// keeps the explanation's "is an attach coming?" question and the attach
	// itself answering from one expression.
	if attachFollows {
		if err := dispatchAttach(spec, handle, instancePath); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "niwa: warning: could not attach to session %s: %v\n", sessionID, err)
			if again := reentryCommand(spec, handle, instancePath); again != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "niwa: the session is running; attach later with: %s\n", again)
			}
		}
		// The terminal is the developer's again, whether the attach handed it
		// back or never took it, so this is the first moment the explanation
		// can be read -- and the first moment it is honest to remember it.
		if inboundApplied {
			showInboundExplanationBesideConfig(cmd.ErrOrStderr())
		}
	}

	return nil
}

// dispatchRandReader is the random source for the dispatch token. It is a
// package variable so tests can swap it the way they swap dispatchLaunch and
// provisionInstanceFunc; production reads crypto/rand.
var dispatchRandReader io.Reader = rand.Reader

// newDispatchToken returns 8 lowercase hex digits built from exactly 4 bytes
// read from dispatchRandReader. io.ReadFull turns a short read into an error
// rather than a token with zeroed bytes.
func newDispatchToken() (string, error) {
	var b [4]byte
	if _, err := io.ReadFull(dispatchRandReader, b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// dispatchInstancePrefix is the instance name suffix for a token: "<slug>-<token>",
// or "-<token>" with no slug. The provision path joins it to the config name
// with "+", so the "+" is NOT added here.
func dispatchInstancePrefix(slug, token string) string {
	if slug == "" {
		return "-" + token
	}
	return slug + "-" + token
}

// dispatchSessionName is the display name a named dispatch forwards to the
// agent: "<slug>-<token>", sharing the token with the instance name so the two
// are unique together. With no slug there is no name, and it returns "". It
// spells the join out rather than calling dispatchInstancePrefix, because the
// two answer different questions and only agree while a slug is present.
func dispatchSessionName(slug, token string) string {
	if slug == "" {
		return ""
	}
	return slug + "-" + token
}

// dispatchSessionNamePattern is the one definition of the forwarded session
// name's shape: a 1-40 character slug (maxDispatchSlugRunes; sanitizeInstanceSlug
// guarantees [a-z0-9_] with no leading or trailing underscore), a "-", and the
// 8-hex token, which is the same token the instance name ends in. The first and
// last slug characters are matched on their own, so the middle's {0,38} is
// maxDispatchSlugRunes minus 2. niwa list shows a name recorded on a session
// mapping only when it matches, because those files are writable by any
// same-user process.
const dispatchSessionNamePattern = "^[a-z0-9](?:[a-z0-9_]{0,38}[a-z0-9])?-[0-9a-f]{8}$"

// dispatchSessionNameRe is dispatchSessionNamePattern compiled.
var dispatchSessionNameRe = regexp.MustCompile(dispatchSessionNamePattern)

// dispatchNameSuffix returns a unique name suffix ending in a mandatory "-" plus
// 8 lowercase hex digits, read from dispatchRandReader (crypto/rand in
// production) for collision safety under concurrency without a lock (DESIGN
// Decision 2). The provision path joins this to the config name with "+" (the
// end-of-config marker for dispatch instances). runDispatch mints its token
// directly so it can share it with the session name; this wrapper serves
// `niwa watch`'s stageReview, which needs only the instance suffix.
//
// With no slug the suffix is "-<8hex>", so the instance dir is "<config>+-<8hex>"
// (the "+" then "-" sit adjacent). With a slug the suffix is "<slug>-<8hex>", so
// the dir is "<config>+<slug>-<8hex>". The "+" is added by the join, NOT here.
// There is no longer a "disp" literal: the dispatch signature is now purely
// structural -- a "+", an optional dash-free slug, a "-", then exactly 8 hex --
// which isDispatchInstanceName recognizes via the regex
// "\+[a-z0-9_]*-[0-9a-f]{8}$". The mandatory "-<8hex>" is what distinguishes a
// dispatch instance from a `create --name` instance ("<config>+<slug>", no
// trailing "-<8hex>"); it relies on slugs being dash-free (sanitizeInstanceSlug)
// so the only "-" after the "+" is the one this suffix adds.
func dispatchNameSuffix(slug string) (string, error) {
	token, err := newDispatchToken()
	if err != nil {
		return "", err
	}
	return dispatchInstancePrefix(slug, token), nil
}

// sanitizeInstanceSlug normalizes a raw --name value into a filesystem- and
// flag-safe slug: lowercase, every run of characters outside [a-z0-9] collapsed
// to a single underscore, leading/trailing underscores trimmed, and the result
// capped to maxDispatchSlugRunes (re-trimming a trailing underscore the cap may
// expose). It returns "" when nothing usable remains, signaling the caller to
// fall back to the slug-less behavior. The result is guaranteed to contain only
// [a-z0-9_] and to neither lead nor trail with an underscore.
//
// The word separator is an UNDERSCORE, never a dash: even a user-typed dash
// (e.g. "auth-layer") collapses to "_" ("auth_layer"). This dash-free invariant
// is load-bearing: the dispatch instance name is "<config>+<slug>-<8hex>", and
// isDispatchInstanceName keys on the "-" immediately before the 8 hex digits
// being the SOLE dash after the "+". If a slug could contain a dash, that
// structural signature would be ambiguous (and a `create --name` instance could
// masquerade as a dispatch one). TestSanitizeInstanceSlug pins this invariant.
//
// It is shared by `niwa dispatch` (which embeds the slug in the ephemeral
// instance name) and `niwa create` (which uses it as the --name suffix), so both
// commands normalize a custom name identically.
func sanitizeInstanceSlug(raw string) string {
	var b strings.Builder
	prevSep := false
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevSep = false
			continue
		}
		if !prevSep {
			b.WriteByte('_')
			prevSep = true
		}
	}
	slug := strings.Trim(b.String(), "_")
	if r := []rune(slug); len(r) > maxDispatchSlugRunes {
		slug = strings.TrimRight(string(r[:maxDispatchSlugRunes]), "_")
	}
	return slug
}

// dispatchInstanceNameRe matches a dispatch instance's base directory name by
// its purely STRUCTURAL signature -- there is no "disp" literal. The shape is:
// a "+" (the end-of-config marker), then an optional dash-free slug
// ("[a-z0-9_]*"), then a mandatory "-", then exactly 8 lowercase hex digits at
// the end. So it matches both "<config>+-<8hex>" (no-name dispatch; the slug is
// empty, the "+" and "-" sit adjacent) and "<config>+<slug>-<8hex>" (named
// dispatch). A developer instance ("<config>", "<config>-2"), a hook-created
// instance ("<config>-<sessionhex>", no "+"), and a create instance
// ("<config>+<slug>", no trailing "-<8hex>" -- including a hex-shaped slug like
// "<config>+deadbeef", which has no "-" before the hex) never match.
var dispatchInstanceNameRe = regexp.MustCompile(`\+[a-z0-9_]*-[0-9a-f]{8}$`)

// isDispatchInstanceName reports whether name is a dispatch-created instance's
// base directory name. The dispatch backstop uses this as its eligibility
// signal: because provisionInstanceFunc creates the directory (and thus this
// name) atomically, a dispatch instance is recognizable the instant it exists,
// closing the SIGKILL-before-marker orphan window that a marker-file-only gate
// left open.
//
// This predicate relies on two invariants, both pinned by tests below:
//
//	(a) slugs are dash-free (sanitizeInstanceSlug collapses every dash to "_"),
//	    so the "-" immediately before the 8 hex is the ONLY dash after the "+";
//	(b) `create --name` appends no trailing "-<8hex>" (its instance is just
//	    "<config>+<slug>"), so a named-create can never present this structure.
//
// If either invariant changes, this predicate must change too.
func isDispatchInstanceName(name string) bool {
	return dispatchInstanceNameRe.MatchString(name)
}

// permissionSource says which rung of derivePermissionMode chose the mode a
// worker launches with, once modeCap.narrow has held it to the dispatcher's.
// The caller prints its stderr line from it, so the line can never name a
// source the mode didn't come from.
type permissionSource int

const (
	// permissionSourceNone: no source line to print. Either no mode is
	// forwarded, or narrow chose the one that is. Read the mode, never this,
	// to tell whether one is forwarded.
	permissionSourceNone permissionSource = iota
	// permissionSourceFlag: the operator's explicit --permission-mode.
	permissionSourceFlag
	// permissionSourceHost: the machine's [global] dispatch_permission_mode.
	permissionSourceHost
	// permissionSourceWorkspace: the instance's recorded `bypass` posture.
	permissionSourceWorkspace
)

// derivePermissionMode decides the permission mode the flag and the settings
// give a dispatched worker, and which source it came from. dispatch then holds
// it to the dispatcher's own mode (modeCap.narrow). explicit is the operator's
// --permission-mode value, host is the machine's validated [global]
// dispatch_permission_mode ("" when unset), recorded is the instance's
// recorded posture (InstanceState.ClaudePermissions), and flags is the
// launched agent's flag spelling.
//
// An explicit value always wins, for every agent, and is returned unchanged
// with permissionSourceFlag. The other two rungs apply only when the agent's
// permission flag is Claude's own --permission-mode: the host value, returned
// with permissionSourceHost, and then "bypassPermissions" with
// permissionSourceWorkspace when the recorded posture is "bypass". The guard
// is the same string match for both rungs, so an agent with a different
// permission flag (Codex's --sandbox) never receives a Claude mode from either.
// Every other case -- "ask", an empty or unrecognized posture, or a non-Claude
// agent with no explicit flag -- yields ("", permissionSourceNone): no source
// gives a mode.
func derivePermissionMode(explicit, host, recorded string, flags agentplan.LaunchFlags) (mode string, source permissionSource) {
	if explicit != "" {
		return explicit, permissionSourceFlag
	}
	if flags.PermissionMode != "--permission-mode" {
		return "", permissionSourceNone
	}
	if host != "" {
		return host, permissionSourceHost
	}
	if recorded == "bypass" {
		return "bypassPermissions", permissionSourceWorkspace
	}
	return "", permissionSourceNone
}

// globalConfigPathForError is the machine config's path as dispatch names it
// in an error or a notice: the path config.GlobalConfigPath resolves, or the
// conventional ~/.config/niwa/config.toml when even that cannot be resolved
// (no home directory), so a refusal still tells the developer where to look.
func globalConfigPathForError() string {
	if p, err := config.GlobalConfigPath(); err == nil {
		return p
	}
	return "~/.config/niwa/config.toml"
}

// buildDispatchPassthrough turns the set pass-through flags into discrete argv
// elements (flag, value pairs). Each value stays its own element so a crafted
// value cannot smuggle in an extra claude flag (DESIGN Decision 8).
//
// displayName is forwarded as "<flag> <displayName>" only when the agent
// declares a display-name flag and the value is non-empty. Dispatch passes its
// session name ("<slug>-<token>", see dispatchSessionName); `niwa watch` passes
// its own review handle. An empty value forwards nothing.
//
// model is the already-resolved main-loop model (see resolveDispatchModel): a
// concrete versionless name, forwarded as "--model <model>", or "" to forward
// nothing. Resolution happens in the caller so this stays a pure argv builder.
//
// permissionMode is the mode to forward as the agent's permission flag, or ""
// to forward none. It is a parameter rather than a read of the --permission-mode
// flag variable so every caller states what it passes: dispatch passes what
// modeCap.narrow returned, and `niwa watch` passes watch.ReviewPermissionMode
// at both of its launch sites, so no shared variable can leak a permission
// mode into a launch that never asked for it. The subagent type is still read from its
// flag variable, which only `niwa dispatch` sets.
func buildDispatchPassthrough(flags agentplan.LaunchFlags, displayName, model, permissionMode string) []string {
	var pass []string
	// Each pair is appended only when niwa has something to say AND the agent
	// has a flag to say it with. An intent an agent has no flag for is dropped
	// rather than forwarded under a near-equivalent spelling: forwarding a flag
	// the binary does not accept fails the launch, and inventing one hands the
	// developer something they did not ask for.
	for _, pair := range []struct{ flag, value string }{
		{flags.Model, model},
		{flags.PermissionMode, permissionMode},
		{flags.SubagentType, dispatchAgent},
		{flags.DisplayName, displayName},
	} {
		if pair.flag != "" && pair.value != "" {
			pass = append(pass, pair.flag, pair.value)
		}
	}
	return pass
}

// unopenableSessionNotice is what dispatch says when the worker it just
// started belongs to an agent that will not hand over a session whose turn is
// running. It exists as a function so the message has a name: the test that
// holds it absent from the foreground path calls this rather than grepping for
// words, because the words it would grep for are not unique to it -- the
// reaper's sparing report says "still running" too, and lands on the same
// stderr on the same command.
func unopenableSessionNotice(binary string) string {
	return fmt.Sprintf(
		"niwa: %s will not open a session while its turn is still running. The worker is going; resume it with the command above once it finishes.\n",
		binary)
}

// launchableAgentsHint names the agents a refusal can point a developer at, in
// the form they would set. The names come from the declarations rather than
// from a sentence written here, because the person reading a refusal is by
// definition the person who does not already know which agent to name -- and a
// hardcoded one goes stale the moment a row flips, silently, at exactly the
// moment it is being read.
//
// It offers the flag first and the variable second. The developer reading this
// is retrying one command, and --harness changes that command; NIWA_DISPATCH_HARNESS
// changes every niwa command in the shell, and everything dispatched from it,
// which is a bigger thing to hand someone who asked for one dispatch.
//
// With no launchable agent at all there is nothing useful to suggest, so the
// hint says what is true rather than pointing at an empty set.
func launchableAgentsHint() string {
	launchable := agentplan.LaunchableAgents()
	if len(launchable) == 0 {
		return "No agent niwa knows about can be dispatched to"
	}
	if len(launchable) == 1 {
		only := string(launchable[0])
		return "Retry with --" + harnessFlagName + " " + only + ", or set NIWA_DISPATCH_HARNESS=" + only + " for the whole shell"
	}
	names := make([]string, len(launchable))
	for i, ag := range launchable {
		names[i] = string(ag)
	}
	return "Retry with --" + harnessFlagName + " set to one of " + strings.Join(names, ", ") +
		", or set NIWA_DISPATCH_HARNESS to one of them for the whole shell"
}

// userHomeDir returns the developer's home directory, or "" when it cannot be
// resolved. Every caller here treats "" as "no session records", which is the
// same fail-safe the jobs-directory resolution has always taken: without a home
// there is no evidence either way, and a reader with no evidence must not
// answer.
// It is a package variable so a test can point every record-store lookup at a
// fixture home, which is what keeps the reaper's guards from reading -- and
// being slowed by -- whatever the developer running the suite happens to have
// on disk.
var userHomeDir = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// writeDispatchMarker writes the pending-marker file containing an RFC3339
// creation timestamp inside the instance. The parent .niwa directory already
// exists in a provisioned instance, but MkdirAll keeps this robust against a
// fake provisioner that only creates the instance dir.
func writeDispatchMarker(instancePath string) error {
	marker := filepath.Join(instancePath, dispatchPendingMarker)
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		return err
	}
	ts := time.Now().UTC().Format(time.RFC3339)
	return os.WriteFile(marker, []byte(ts+"\n"), 0o600)
}

// removeDispatchMarker removes the pending-marker once the mapping is durable.
// A removal failure is non-fatal: the marker only matters to the reaper
// backstop, which also requires the mapping to be ABSENT, so a stale marker
// beside a written mapping is never acted on.
func removeDispatchMarker(instancePath string) {
	_ = os.Remove(filepath.Join(instancePath, dispatchPendingMarker))
}

// writeDispatchRetainMarker records that this instance holds work niwa could
// not attach a session to, so the reaper's backstop spares it instead of
// judging it an abandoned dispatch. The reason is written into the file because
// the developer meeting this directory later needs to know why it is here, and
// the sweep reads it back to say so rather than reporting a bare path.
func writeDispatchRetainMarker(instancePath, reason string) error {
	path := filepath.Join(instancePath, dispatchRetainMarker)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(reason+"\n"), 0o600)
}

// dispatchRetainReason returns the recorded reason an instance is being kept,
// and whether the marker is present at all. An unreadable marker still counts
// as present: the file existing is the retain signal, and a sweep that deleted
// a directory because it could not read the note explaining why to keep it
// would be the worst possible reading of it.
func dispatchRetainReason(instancePath string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(instancePath, dispatchRetainMarker))
	if err != nil {
		if os.IsNotExist(err) {
			return "", false
		}
		return "", true
	}
	return strings.TrimSpace(string(data)), true
}

// validateDispatchPrompt checks a captured prompt. A positional argument that
// is empty or blank is a dispatch with no prompt text, but a capture that
// carries nothing is refused: the person at the terminal meant to type a
// task, and an empty buffer is more likely a slip than a choice.
//
// The whitespace check exists because the capture can produce a buffer that is
// non-empty but carries nothing.
func validateDispatchPrompt(prompt string) error {
	if strings.TrimSpace(prompt) == "" {
		return fmt.Errorf("niwa: error: dispatch prompt must not be empty")
	}
	// No size check. A prompt too large to travel as one argv element is not
	// refused: the launcher writes it to a file inside the instance and hands
	// the worker a pointer instead. Nothing about a prompt's size is the
	// developer's problem any more, so nothing here has an opinion about it.
	return nil
}
