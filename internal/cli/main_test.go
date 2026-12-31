package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/diskspace"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/testutil/ghstub"
	"github.com/tsukumogami/niwa/internal/testutil/kotoenv"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

// agentStubScript stands in for every agent binary a dispatch can launch. It
// appends its name, arguments, and working directory -- a test's t.TempDir(),
// which names the test -- to a log beside itself, then fails without starting
// anything. It locates the log through $0 rather than having a path spliced in,
// so no temp-dir name needs shell quoting.
//
// A bare `--version` is a probe, not a launch: workspace.SupportsWorktreeHooks
// runs `claude --version` and treats a failure as "supported". Every stub fails
// that probe without logging it, which is exactly what those callers see in
// CI, where no agent is installed. A real launch always carries a prompt, so it
// can never match the exemption.
const agentStubScript = `#!/bin/sh
[ "$*" = --version ] && exit 1
printf '%s %s (cwd %s)\n' "$(basename "$0")" "$*" "$PWD" >> "$(dirname "$0")/invocations.log"
echo "$(basename "$0"): stubbed by internal/cli TestMain; unit tests must not launch a real agent" >&2
exit 1
`

// TestMain hands the tests to livegate.Main (inside runWithAgentStubs), so a
// live gate's helper processes (its prechecks and MCP stub, which are this
// test binary started again) do their job and exit, and a live run is torn
// down on SIGINT or SIGTERM. It also puts a stub first on PATH for every agent
// binary a dispatch can launch, so a test that reaches the real launcher by
// mistake runs the stub instead of starting a live session, and sets the
// process umask to 022 (see the comment where it does).
//
// Without this, the mistake is silent on a developer machine: a background
// `claude --bg` succeeds, registers in the developer's agent view with a
// working directory the test framework then deletes, and stays there until
// someone removes it by hand. CI never notices, because CI has no agent
// installed.
func TestMain(m *testing.M) {
	// A run started from inside a Claude Code session inherits the session's
	// launch directory, which the worktree hooks anchor on. Tests that want an
	// anchor set it themselves.
	os.Unsetenv("CLAUDE_PROJECT_DIR")
	// A run started from a session koto's start hook ran in inherits that
	// session's koto dispatcher, which dispatch hands its worker. Tests that
	// want one set it themselves.
	for _, name := range []string{"KOTO_ANCHOR", "KOTO_DISPATCHER_ANCHOR", "KOTO_DISPATCHER_PREFIX"} {
		os.Unsetenv(name)
	}
	// Nor may a koto the tests start use the session backend the calling
	// shell names, which a temporary home doesn't keep it off (niwa#1654).
	if err := kotoenv.Clear(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// A run started from a session niwa dispatched inherits that session's
	// caller key, which a root dispatch reads to identify its caller, so the
	// caller-key tests would see the session's key instead of their own
	// (niwa#818). Tests that want a key set it themselves with t.Setenv.
	// Codex's thread variable is dropped too, so a run from a Codex session
	// reads its tests' callers and not its own.
	// A helper the caller program started keeps what its test gave it.
	if os.Getenv(callerStopEnv) == "" {
		os.Unsetenv(config.CallerKeyEnv)
		os.Unsetenv(codexThreadEnv)
	}
	// A run started from a background session inherits its job directory, which
	// names that session as the caller. Tests that want one set it themselves,
	// and a helper of theirs keeps it.
	if os.Getenv(callerBindingHelperEnv) == "" {
		os.Unsetenv(claudeJobDirEnv)
	}
	// A watch stage lists the credential-shaped names of the environment it
	// runs in, so the developer's own would show in what the tests compare. A
	// guard's child process keeps what its test gave it.
	if os.Getenv(guardHelperArgsEnv) == "" && os.Getenv(callerStopEnv) == "" {
		for _, name := range withheldEnvNames(os.Environ()) {
			os.Unsetenv(name)
		}
	}
	// Claude Code's jobs root follows CLAUDE_CONFIG_DIR (niwa#791), so a run
	// from a shell that sets it would read the developer's jobs instead of the
	// sandbox HOME the tests seed. Tests that want it set it themselves.
	os.Unsetenv("CLAUDE_CONFIG_DIR")
	// The suite's files and directories take their modes from the umask,
	// and niwa's check before claude rm refuses a group-writable job
	// directory, so under the umask 002 some hosts run with, tests that
	// remove a session would fail with the host (niwa#714). The suite runs
	// under 022 whatever the shell's is; a test about another umask sets it
	// itself (underUmask).
	syscall.Umask(0o022)
	// A run started from inside an agent session has the agent among its
	// ancestors, which would hold every root dispatch in the suite to none.
	// The suite reads as a plain terminal; a test about ancestry stubs the
	// reader itself, and the ancestry tests' child runs keep the real one.
	// Every dispatch mints a fresh caller key; the suite's are fixed, so a
	// test comparing two launches compares what it changed.
	callerKeyFunc = func() (string, error) { return suiteCallerKey, nil }
	// The same goes for niwa mode set's and niwa wait's caller: the suite
	// places it as a person at a terminal, and a test about placement sets
	// sessionCallerPlace itself.
	sessionCallerPlace = func(string) attribution.Attribution { return suitePerson }
	// niwa authority change's caller is one too; a test about the caller sets
	// authorityChangeCaller itself.
	authorityChangeCaller = func(string) callerplace.Found { return callerplace.Found{Terminal: true} }
	// So is the caller of niwa watch --once and niwa watch discard, whoever
	// runs the suite; a test about who may run them sets watchCaller itself.
	watchCaller = func(string) callerplace.Found { return callerplace.Found{Terminal: true} }
	// niwa destroy places its caller too; the suite's destroys run as a
	// person, and a test about who may destroy sets destroyPlace itself.
	destroyPlace = func(string) attribution.Attribution { return suitePerson }
	// niwa reset places its caller the same way, and so do its tests.
	resetPlace = func(string) attribution.Attribution { return suitePerson }
	// And niwa protect and niwa unprotect.
	protectPlace = func(string) attribution.Attribution { return suitePerson }
	// So does niwa retask, which keeps who asked for each wake; a test about
	// that sets retaskPlace itself.
	retaskPlace = func(string) attribution.Attribution { return suitePerson }
	// The resumed hook takes its home from the account database, which here
	// is the developer's real home. The suite's sandbox home stands in for
	// it, read when the hook runs; a test about where it comes from sets
	// resumedHookHomeDir itself.
	resumedHookHomeDir = func() (string, error) { return os.Getenv("HOME"), nil }
	// niwa sessions --last-message is placed and homed the same way: the
	// suite's caller is a person, and its home is the sandbox's. A test
	// about lineage or about the home sets sessionsPlace or
	// lastMessageAccountHome itself.
	sessionsPlace = func(string) attribution.Attribution { return suitePerson }
	lastMessageAccountHome = func() (string, error) { return os.Getenv("HOME"), nil }
	// So are the home the agents' session records are under and the one a
	// dispatch reads the machine configuration of.
	removalpass.CallerRecordsHome = fixturews.RecordsHome
	dispatchAccountHome = func() (string, error) { return os.Getenv("HOME"), nil }
	// The gate's hook and niwa authority check record each step and answer
	// under the home. A test that gave itself no home would write to the
	// account's own, so for that one nothing is recorded.
	accountHome, _ := os.UserHomeDir()
	gateRecordHome = func() string {
		if home := enginebase.HomeDir(); home != accountHome {
			return home
		}
		return ""
	}
	// The check of a sandboxed review's host reads the person's own settings
	// and asks claude for its version. The suite's host passes it, and a test
	// about it puts the real check in over a made-up one
	// (useSandboxedHostCheck).
	checkSandboxedHostFunc = func(context.Context) error { return nil }
	// A stage reads the host's managed settings for names, and the suite's host
	// has none.
	managedSettingsDirs = nil
	// The host can hold a sandbox too, whether or not this one has bwrap: a
	// pass, a wake and an open refuse without it. A test about the probe puts
	// its own in.
	sandboxCapabilityCheck = func(context.Context) error { return nil }
	// The suite's caller has a controlling terminal, though a CI runner has
	// none; a test about a caller with none calls noTerminal. The ancestry
	// tests' child runs have one too, so only what they're about holds them.
	callerHasTerminal = func() bool { return true }
	if os.Getenv(callerBindingHelperEnv) == "" {
		callerplace.StubAncestry(func() callerplace.AncestryVerdict {
			return callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
		})
		// For the same reason the suite finds no claude process above it,
		// so no session record of the developer's own names a session in
		// niwa authority check's answer; a test about the record stubs it
		// itself (stubBoundSessionRecord).
		callerplace.StubSessionRecord(0, "")
	}
	// The host's own identity would reach niwa authority check's machine
	// object, so the suite's host has none; a test about it stubs it
	// itself (stubMachineIdentity).
	authcheck.MachineIdentity = func() (string, error) { return "", errors.New("the test suite's host has no machine identity") }
	os.Exit(runWithAgentStubs(m))
}

// suitePerson is the placement the suite gives niwa mode set's and niwa
// wait's caller by default.
var suitePerson = attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent ancestor"}

// suiteCallerKey is the caller key every dispatch in the suite mints.
const suiteCallerKey = "5151515151515151515151515151515151515151515151515151515151515151"

// observerSpawns records each home the stubbed spawnObserver was asked to
// start a watcher for.
var observerSpawns struct {
	sync.Mutex
	homes []string
}

func recordObserverSpawn(home string) error {
	observerSpawns.Lock()
	defer observerSpawns.Unlock()
	observerSpawns.homes = append(observerSpawns.homes, home)
	return nil
}

// observerSpawnsFor counts the recorded watcher starts for home.
func observerSpawnsFor(home string) int {
	observerSpawns.Lock()
	defer observerSpawns.Unlock()
	n := 0
	for _, h := range observerSpawns.homes {
		if h == home {
			n++
		}
	}
	return n
}

// preStubPath is PATH as the test binary started with, before
// runWithAgentStubs replaced it. The live gates read it, since livegate links
// the real claude into its run's PATH and finds it on this one, and so do the
// tests in dispatch_mcp_probe_test.go, which put ghStubDir ahead of it.
var preStubPath string

// preStubEnv is the process environment as runWithAgentStubs found it, before
// it put a throwaway directory in HOME, unset XDG_CONFIG_HOME and
// XDG_STATE_HOME, and put its stubs first on PATH. Only the live probes read
// it: they build niwa with it, so the build uses the cache the suite's own
// HOME hides, and tell the person's home apart from their own by it.
var preStubEnv []string

// preStubGetenv reads one variable from preStubEnv.
func preStubGetenv(key string) string {
	for _, kv := range preStubEnv {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// runWithAgentStubs runs the package's tests with the agent binaries stubbed
// and fails the run if any stub was invoked. It also points HOME into its
// temp directory, so no test writes the real secret store.
//
// The invocation log, not the stub's exit status, is the signal. Only a
// backgrounded launch waits for the process and reports its exit; a foreground
// launch does not treat a non-zero exit as an error, a detached one never
// waits, and a test can discard the error anyway, which is how the original
// leak went unnoticed. A detached launch's log write can still land after this
// function reads the log, so detection of that one mode is best-effort; the
// stub keeps it from reaching a real agent either way.
//
// Tests that set PATH themselves -- emptying it, or prepending their own fake
// -- are unaffected: t.Setenv replaces the value set here for that test only.
func runWithAgentStubs(m *testing.M) int {
	preStubPath = os.Getenv("PATH")
	preStubEnv = os.Environ()
	dir, err := os.MkdirTemp("", "niwa-cli-agent-stubs-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating the agent stub directory: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	gitTemplateRoot = filepath.Join(dir, "shared-git-repo")
	defer unlockGitTemplate() // after RemoveAll's defer, so it runs first

	for _, name := range launchedAgentBinaries() {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(agentStubScript), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "writing the %s stub: %v\n", name, err)
			return 1
		}
	}
	if err := os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		fmt.Fprintf(os.Stderr, "prepending the agent stubs to PATH: %v\n", err)
		return 1
	}
	// niwa asks gh for a token whenever no variable carries one, so many
	// tests start gh without meaning to. They get a stand-in nobody is signed
	// in to, never the developer's own.
	ghStubDir = filepath.Join(dir, "gh-stub")
	ghInvocations, err := ghstub.Install(ghStubDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "putting the gh stand-in on PATH: %v\n", err)
		return 1
	}
	// A test that starts an installed koto with a session backend in its
	// environment fails the run.
	kotoLeaks, err := kotoenv.Guard(filepath.Join(dir, "koto-guard"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "putting the koto guard on PATH: %v\n", err)
		return 1
	}
	// Some tests reach code that writes under $HOME (Claude Code's plugin
	// directories, the store of last-resolved vault values) or niwa's config
	// directory without setting them themselves. Give them a throwaway home,
	// so no test writes the developer's.
	if err := os.Setenv("HOME", filepath.Join(dir, "home")); err != nil {
		fmt.Fprintf(os.Stderr, "setting HOME: %v\n", err)
		return 1
	}
	// Unset, so both follow whichever home a test sets, as they do for a
	// person who keeps the defaults: a command with folders of its own starts
	// no session watcher.
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		if err := os.Unsetenv(k); err != nil {
			fmt.Fprintf(os.Stderr, "unsetting %s: %v\n", k, err)
			return 1
		}
	}
	// Destroy reads the person's git configuration the way their own git
	// would, and git takes these two over HOME. Leave neither pointing at
	// the developer's real files; a test that wants one sets it itself.
	for _, k := range []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM"} {
		if err := os.Unsetenv(k); err != nil {
			fmt.Fprintf(os.Stderr, "unsetting %s: %v\n", k, err)
			return 1
		}
	}

	// The launch floor reads the free disk space under the workspace root. Give
	// every test a large reading so none depends on the host's free space; a
	// test that wants another reading overrides it with stubFree.
	origFree := diskspace.Free
	diskspace.Free = func(string) (uint64, error) { return 1 << 60, nil }
	defer func() { diskspace.Free = origFree }()

	// A dispatch that succeeds starts the host's session watcher, which here
	// would be this test binary run as `observe run`, outliving the test.
	// Record the start instead; a test that wants to see it reads the record.
	spawnObserver = recordObserverSpawn

	// koto, when the host has one, is never run by a test that didn't ask
	// for it: dispatch would check its version and a session start would
	// write to its store. A test that wants koto stubs lookKoto and runKoto.
	lookKoto = func() (string, error) { return "", fmt.Errorf("koto is stubbed out by internal/cli TestMain") }

	// The branch proof reads the default branch from the repository's URL,
	// and no test reaches a real remote: a URL that isn't a local file URL
	// fails the read, as a remote that can't be reached would, before git
	// runs. The live tests' bare repositories are file URLs.
	liveDefault := branchLiveDefault
	branchLiveDefault = func(ctx context.Context, env *removal.Env, url, recorded string) (string, string, error) {
		if !strings.HasPrefix(url, "file://") {
			return "", "", errors.New("fatal: internal/cli TestMain reads no remote but a local file URL")
		}
		return liveDefault(ctx, env, url, recorded)
	}

	// The removal path's pull-request checks read NIWA_GITHUB_API_URL only
	// in the functional build. These tests, built without the tag, point
	// them at their fake forges the same way; the one that checks the
	// release build puts testhook's answer back.
	removalpass.RemovalAPIURL = func() string { return os.Getenv("NIWA_GITHUB_API_URL") }

	// The fake forges these tests start answer on plain http at a loopback
	// address, which only the functional build accepts. A test of what a
	// release build refuses puts testhook's answer back.
	githubclient.LoopbackHTTP = func() bool { return true }

	// A test that holds an instance's lock and expects the refusal shouldn't
	// wait the production 20 seconds for it; one that tests the wait sets its
	// own bound.
	provision.LockWait = 300 * time.Millisecond

	code := livegate.Main(m)

	if log, err := os.ReadFile(filepath.Join(dir, "invocations.log")); err == nil && len(log) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: a test in this package ran an agent binary instead of a fake.\n"+
			"On a machine with that agent installed it would have started a real session.\n"+
			"Stub the launcher (dispatchLaunch) or empty PATH in the test. Invocations:\n%s", log)
		return 1
	}
	if calls := ghInvocations(); calls != "" {
		fmt.Fprintf(os.Stderr, "FAIL: a test in this package ran gh with no fake of its own.\n"+
			"On a developer's machine that would have been their real gh.\n"+
			"Put a fake gh first on PATH in the test. Invocations:\n%s", calls)
		return 1
	}
	if leaks := kotoLeaks(); leaks != "" {
		fmt.Fprintf(os.Stderr, "FAIL: a test in this package started koto with a session backend in its environment:\n%s", leaks)
		return 1
	}
	return code
}

// launchedAgentBinaries reads the binary names from the launch specs dispatch
// itself uses, so an agent that gains a launch spec is stubbed without anyone
// remembering to add it here. TestMain runs before any test can swap the
// enginebase.DispatchLaunchSpec seam, so this sees the production table.
func launchedAgentBinaries() []string {
	var names []string
	for _, ag := range agent.All() {
		if spec, ok := enginebase.DispatchLaunchSpec(ag); ok {
			names = append(names, spec.Binary)
		}
	}
	return names
}

// logStderr puts what a command wrote to standard error in the test log, for
// a helper that returns standard output alone because its callers parse it.
func logStderr(t *testing.T, errOut *bytes.Buffer) {
	t.Helper()
	if errOut.Len() > 0 {
		t.Logf("standard error:\n%s", errOut)
	}
}
