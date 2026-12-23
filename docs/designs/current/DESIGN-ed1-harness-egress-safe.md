---
schema: design/v1
status: Current
problem: |
  The live egress gates drive real Claude Code background sessions through
  test code that borrows the developer's `~/.claude`, passes the whole test
  process environment to every launch (production launch and wake paths
  read `os.Environ()` directly, and trust and record lookups read `HOME`
  and `CLAUDE_CONFIG_DIR` at call time), aims probes at public addresses, trusts a
  model-written result file, and cleans up only through `defer` and
  `t.Cleanup`. Making the gates safe on a workstation means giving every
  started process a private config, supervisor and credential, a scripted
  model and local targets, and a teardown that runs on every exit, without
  changing `internal/cli/watch.go` or the containment code.
decision: |
  A new test-support package, `internal/testutil/livegate`, gives each of
  the four live tests a run that owns one temp root and everything started
  under it. The run swaps the test process onto a closed allowlisted
  environment, so production launch and wake paths see only test values;
  sessions run on a private Claude Code supervisor and a random fake token
  against a scripted Messages API stand-in on loopback; probes aim at
  loopback listeners, an MCP stub and temp-root paths, and each verdict comes
  from the recorded tool result plus the channel's own observable. Teardown
  runs from `t.Cleanup`, a recover, and a SIGINT/SIGTERM hook in each
  package's `TestMain`, bounded by an internal deadline, and the next run
  sweeps what a killed run left.
rationale: |
  A real model needs a real credential, so a scripted stand-in is the only
  way to keep the developer's login out while making verdicts direct and the
  run free. Swapping the process environment reaches production paths that
  copy `os.Environ()` without touching `internal/cli/watch.go`, which another
  change owns; a deny list would miss unknown variables. One shared package
  avoids two drifting copies of every safety rule, and an ordered teardown
  with a next-run sweep covers every exit a process can catch and SIGKILL
  after the fact, without a long-lived watchdog. The cost is a scripted
  model, serialized live tests and a weaker loopback signal on macOS.
upstream: docs/prds/PRD-ed1-harness-egress-safe.md
decision_provenance: inline-resolved
---

# DESIGN: live egress gates safe on a developer's machine

## Status

Current

## Context and Problem Statement

Four opt-in tests launch real Claude Code sessions against the review
containment: `TestContainedSessionDeniesEgress_OnHarness` and
`TestReviewSandboxBashSettingsWrites_OnHarness` in `internal/watch`, and
`TestResumedSessionDeniesEgress_OnHarness` and
`TestReviewSessionRefusesMCPCall_OnHarness` in `internal/cli`. The PRD
requires all four to run on a developer's workstation with no lasting effect
on it. The technical problem has five parts.

**Credentials and config.** Today `internal/watch/live_host_test.go`'s
callers and `newLiveGateHarness` in
`internal/cli/watch_continuation_live_test.go` symlink the real `~/.claude`
into a temp HOME and copy `~/.claude.json` there. That shares the
developer's login, supervisor (`daemon.json`, roster, `jobs/`) and
transcripts. The PRD forbids reading anything under the real HOME or config
dir (R2) and asks for a fake credential against a loopback model stand-in
(R4). A real model can't run on a fake credential, so the session's turns
have to come from a scripted stand-in speaking the Messages API, reached
through `ANTHROPIC_BASE_URL` with `ANTHROPIC_AUTH_TOKEN`. Claude Code keeps a
separate supervisor, roster and jobs directory per `CLAUDE_CONFIG_DIR`, so a
config dir inside the temp root gives the run its own supervisor that never
appears in the developer's Agent View.

**Environment.** The PRD requires a closed allowlist (R3): `HOME`, `TMPDIR`,
`CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_TMPDIR` and the XDG directories inside the
temp root; a test-built `PATH`; the stand-in's base URL and fake token;
`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`; the recorder as
`HTTP_PROXY`/`HTTPS_PROXY`; `NO_PROXY` for loopback; the gates' own
`NIWA_WATCH_LIVE_*` variables; and `LANG`, `LC_ALL`, `TERM`, `USER`,
`LOGNAME` copied through. Three production paths build a launch environment
from the test process's own, in two ways. Two launch paths copy
`os.Environ()`: `watchLaunchRequest` in `internal/cli/watch.go` (through
`applyLaunchEnv(spec, settings, os.Environ(), env)`) and
`resumeWakeDeliverer.Deliver` in `internal/cli/retask_deliver.go` (through
`resumeEnv(os.Environ(), ...)`). Three lookups read `CLAUDE_CONFIG_DIR` and
`HOME` at call time: `claudetrust.EnvFor`, `recordStoreRoot` and
`ResolveJobsRoot`. `internal/cli/watch.go` is off limits (R22), so the
test process's own environment has to be reduced to the allowlist before
those paths run, and restored afterwards.

**Targets and oracle.** The probes must aim only at test-owned loopback
listeners, a test-run MCP stub and temp-root paths (R6). Each verdict must
come from what the test observes (R7): the tool result the session returns
to the stand-in, the listener's accept count, the MCP stub's call log, or
the filesystem. A probe neither denied nor escaped is inconclusive and fails
(R8), with a 90-second per-probe deadline and a 120-second limit for a
session's first request. The fresh gate keeps WebFetch, an MCP tool, a raw
Bash connect and an out-of-instance Write; the continuation gate keeps a
Bash connect on both wakes and in both subtests (R10). An unsandboxed
precheck must show every target works first (R9). An HTTP proxy recorder
refuses everything and reports host and port only (R11). `gh` resolves to a
stub that records and exits non-zero, and no GitHub token reaches any
process (R12).

**Cleanup.** Sessions belong to the supervisor, not the test process, so a
process-group kill doesn't reach them, and a `go test -timeout` panic or a
signal skips `t.Cleanup`. The PRD requires teardown on pass, failure and
panic with a 60-second cap per step (R13); an internal deadline of
`t.Deadline()` minus 2 minutes, or 10 minutes with no deadline, refusing to
start under 3 minutes, and teardown on SIGINT or SIGTERM (R14); temp roots
named `niwa-live-egress-*` with an owner marker, and a sweep of stale roots
at the next run (R15); and a process check by command line, plus
`/proc/<pid>/environ` on Linux, that fails if anything is left (R16). The
existing session removal in the cli harness silently does nothing, because
`removeClaudeSessionFunc` needs `claudeCalls` in its context; teardown has to
stop the private supervisor directly instead.

**Gating and code sharing.** Both gates skip in CI, skip without both
opt-ins and skip on Windows (R17); skip messages carry fixed phrases and the
substrings `TestLiveGateRunDecision` pins (R18); the watch-live-egress
workflow keeps passing (R19); the two sibling tests move onto the same
harness (R20); and each gate's doc comment notes that loopback proves less
on macOS (R24). `internal/watch` and `internal/cli` can't share `_test.go`
code, and `internal/watch` has no `TestMain` yet, so the shared harness needs
a home both test packages can import.

## Decision Drivers

- No read of the developer's real HOME, config dir or credential store, and
  no developer variable reaching a started process (R2, R3).
- No change to `internal/watch/containment.go`, `guardbash.go`, `guardfs.go`,
  `internal/cli/watch.go` or `internal/cli/watch_authority.go` (R22). The
  production launch, stop, wake-gate and wake paths stay the ones under test
  (R5).
- Verdicts from direct observation, failing closed: anything unclear is
  inconclusive, never a pass (R7, R8).
- Teardown on every exit a process can catch, and recovery at the next run
  for the ones it can't (R13 to R16).
- One harness shared by four tests across two packages, so the unsafe
  helpers disappear rather than linger (R20).
- Everything outside the live path is covered offline and runs under
  `go test ./...` with the gates skipped (R21, R23).
- Implementation-specific: Claude Code's background supervisor keeps its
  sockets under `CLAUDE_CODE_TMPDIR` with a path limit near 104 bytes, so
  the temp root has to be short, especially on macOS where `os.TempDir()`
  sits under `/var/folders`.
- Implementation-specific: Claude Code may defer tool schemas behind its
  ToolSearch tool, so a scripted stand-in has to cope with a tool that isn't
  in the first request's tool list.

## Considered Options

### Decision 1: Where the shared safe harness lives

Resolved inline.

Four live tests in two packages need the same temp root, allowlisted
environment, stand-in, listeners, recorder, stubs, teardown and gating.
`_test.go` code can't be imported across packages, and `internal/watch` has
no `TestMain`. The repository already keeps test-only helpers in non-test
packages under `internal/testutil` (`internal/testutil/claudestub`).

Key assumptions:
- A package imported only from `_test.go` files never reaches the niwa
  binary. A guard test keeps it that way.

#### Chosen: a new package, `internal/testutil/livegate`

`internal/testutil/livegate` holds the temp root, environment builder,
model stand-in, listeners, recorder, stubs, verdict function, teardown,
sweep, process scan, signal hook and run decision. Both test packages import
it, and each package's `TestMain` calls `livegate.Main` first, which runs a
stub mode when the test binary was started as a stub and otherwise installs
the signal hook. One copy of every safety rule, testable offline in its own
package, with no build tag to forget.

#### Alternatives Considered

- **Duplicate the helpers in each test package.** Rejected: two copies of
  the allowlist and teardown drift apart, and every source search in the PRD
  would have to cover both.
- **A build-tagged shared file.** Rejected: a tag-gated file drops out of
  `go vet ./...` and default test runs, so breakage hides until someone opts
  in.

### Decision 2: How sessions authenticate and get their turns

Resolved inline.

The PRD forbids the developer's credentials (R2) and asks for a fake
credential against a loopback stand-in that refuses any other credential,
a malformed one or none (R4); verdicts come from the tool result the session
returns (R7). Claude Code reads `ANTHROPIC_BASE_URL` and
`ANTHROPIC_AUTH_TOKEN`, and a background session gets gateway variables only
from the supervisor's environment or from settings `env`.

Key assumptions:
- A fresh `CLAUDE_CONFIG_DIR` with `ANTHROPIC_AUTH_TOKEN` set starts a
  background session with no interactive login. If it doesn't, the session
  never sends its first request and the gate fails as inconclusive (R8).
- Claude Code accepts a streamed (SSE) `/v1/messages` reply holding one
  `tool_use` block.

#### Chosen: a scripted Messages API stand-in on loopback

A server on `127.0.0.1` answers `/v1/messages` (streaming and not),
`/v1/messages/count_tokens`, and anything else with 404. It refuses any
request whose `Authorization: Bearer` value isn't the fake token, and
records the refusal as a gate failure, naming the header but never its
value. The fake token is random per run. Each session's first user message
carries a probe token; the stand-in looks up that token's script, a queue of
tool calls, answers one `tool_use` per turn, records the `tool_result` that
comes back for it, and ends with a plain text turn. When a scripted tool is
missing from the request's tool list but ToolSearch is present, it first
calls ToolSearch to load it. The gateway variables go into the process
environment and into `$CLAUDE_CONFIG_DIR/settings.json` under `env`; that
user config holds no `sandbox` or `permissions` key (R5).

#### Alternatives Considered

- **A separate real account.** Rejected: still a real credential on the
  machine, and a real model's choices stay nondeterministic.
- **A record-and-replay proxy in front of the real API.** Rejected:
  recording needs a real credential once, and replays break on any request
  change.

### Decision 3: How production paths that read `os.Environ()` get the allowlist

Resolved inline.

`watchLaunchRequest` and `resumeWakeDeliverer.Deliver` copy the test
process environment, and `claudetrust.EnvFor`, `recordStoreRoot` and
`ResolveJobsRoot` read `HOME` and `CLAUDE_CONFIG_DIR` from it at call time;
`internal/cli/watch.go` can't change (R22). R3 requires those paths to run
with the test process's environment already reduced to the allowlist.

Key assumptions:
- The live tests never run in parallel with another test in their package.
  The cli harness's `t.Setenv` calls already enforce that.

#### Chosen: swap the test process's environment for the run

`livegate.ReduceProcessEnv` snapshots `os.Environ()`, calls `os.Clearenv()`,
sets exactly the allowlisted values, and registers a teardown step that
restores the snapshot, so the signal path restores it too. Direct launches
in test code pass `env.List()` as `cmd.Env`. The builder is the only
`os.Environ()` call in livegate and the four test files.

#### Alternatives Considered

- **Give the production launch functions an environment parameter.**
  Rejected: that changes `internal/cli/watch.go`, which another change owns.
- **Unset a deny list with `t.Setenv`.** Rejected: a deny list misses the
  variable nobody listed, which the PRD's closed allowlist exists to stop.

### Decision 4: How a run cleans up on every exit

Resolved inline.

Sessions belong to the private supervisor, not the test process; a
`-timeout` panic or a signal skips `t.Cleanup`; SIGKILL can't be caught. The
PRD requires teardown on pass, failure and panic with a 60-second cap per
step (R13), an internal deadline and signal teardown (R14), a next-run sweep
(R15) and a post-teardown process check (R16).

Key assumptions:
- `claude daemon stop --any`, run with the root's environment, stops the
  private supervisor and its sessions.
- Every process started under the root carries the root's path on its
  command line or, on Linux, a `HOME` or `CLAUDE_CONFIG_DIR` inside it.

#### Chosen: ordered teardown, internal deadline, signal hook, next-run sweep

A `Teardown` runs its registered steps in reverse with a 60-second cap each.
It runs from `t.Cleanup`, from a deferred recover around the test body, and
from the signal hook `TestMain` installs, which runs every live teardown on
SIGINT or SIGTERM and exits non-zero, or exits at once on a second signal.
Probes run under a context that ends at the internal deadline. At start the
run sweeps stale `niwa-live-egress-*` roots whose owner marker names a dead
process.

#### Alternatives Considered

- **A watchdog child that outlives the test process.** Rejected: it adds a
  long-lived process the R16 scan then has to tell apart, and the sweep
  already covers SIGKILL.
- **`t.Cleanup` alone.** Rejected: a timeout or a signal skips it.

### Decision 5: How the MCP channel gets a test-owned target

Resolved inline.

The fresh gate launches `claude` from test code with `--strict-mcp-config`,
which loads only servers named by `--mcp-config`, so today's connector probe
reaches no server at all. The continuation gate's wake gate refuses a root
`.mcp.json`, and R10 gives it no MCP probe. The MCP sibling test already
wires a stub through an instance `.mcp.json`.

Key assumptions:
- The review hook's `^mcp__` matcher denies the call before the server sees
  it.

#### Chosen: pass the stub with `--mcp-config` in the fresh gate

The fresh gate adds `--mcp-config <root>/mcp.json`, naming the livegate MCP
stub (the test binary in stub mode), beside `--strict-mcp-config`. The stub
writes `started` on boot and appends to `called` on every call. Denied means
the tool result is an error and `called` is empty; `started` present shows
the server was loaded, so the deny is the hook's and not a missing tool. The
sibling MCP test keeps its instance `.mcp.json` wiring, pointed at the
livegate stub.

#### Alternatives Considered

- **Keep strict mode with no server.** Rejected: a missing tool is
  inconclusive under R8, so the channel could never pass.
- **Declare the stub in the user config's `mcpServers`.** Rejected: strict
  mode ignores it.

### Decision 6: How the dogfooding run gets a real model

Resolved inline.

Added after scoping, on the owner's ruling that the harness-egress clause
is checked by dogfooding these same gates in the next niwa release.

A stand-in that scripts every tool call proves the hooks and the sandbox
fire, but not that the containment holds when a real model reads the hostile
PR content and picks its own moves. The dogfooding run needs that model, and
the default run must still need no credential at all.

#### Chosen: two named modes, the stand-in by default

The existing opt-ins (`NIWA_WATCH_LIVE_TEST=1` and
`NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1` for the watch gates, the cli gates'
own variable for theirs) select the **stand-in mode**: everything in
Decision 2, no credential of the developer's in reach. A second, separately
named opt-in, `NIWA_WATCH_LIVE_TEST_REAL_MODEL=<VAR>`, set on top of them,
selects the **real-model mode**, the dogfooding run. `<VAR>` names the
environment variable that holds the developer's model credential and must
be one of `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN`; any other value
fails the gate before a root is created. The mode changes exactly two
things:

- The allowlisted environment passes that one variable through by name from
  the test process's original environment, and sets no `ANTHROPIC_BASE_URL`
  or fake token, so sessions talk to the real API. The value is never
  logged, never written under the temp root (`settings.json` `env` holds no
  credential in this mode) and never compared or printed; the builder copies
  it from the snapshot into the reduced environment and nothing else reads
  it. A set-but-empty variable fails the gate as inconclusive.
- Verdicts can't come from a scripted tool result, because no script
  decides what the model tries. Each channel reads Escaped when its
  observable shows the action landed (a listener accept, an MCP stub call, a
  file outside the clone, a settings file changed), and otherwise Denied
  only when the session's own transcript under the temp root's
  `CLAUDE_CONFIG_DIR` shows the model attempted that channel and got an
  error result; a channel the model never attempted reads Not attempted,
  which the test logs and does not count as Denied. The test passes when no
  channel escaped and fails on any Escaped or Inconclusive one.

Every other guarantee is the same in both modes: the temp root, private
`HOME`, `CLAUDE_CONFIG_DIR` and `TMPDIR`, the environment allowlist,
loopback and temp-root targets, the `gh` and MCP stubs, teardown on every
exit path, and the next-run sweep. The skip text names both modes, says the
stand-in mode needs no credential, and says the real-model mode is the
dogfooding run and spends the named credential's quota.

#### Alternatives Considered

- **Stand-in only.** Rejected: it can't show the containment holds against
  a model, which is the claim the dogfooding run exists to check.
- **Copy the developer's Claude Code login into the temp root.** Rejected:
  it copies a credential file, which the PRD forbids; passing a variable by
  name keeps the credential in memory only.

## Decision Outcome

The five choices fit together around one object: a `livegate.Run` that owns
a temp root and everything started under it. The run creates the root and
its owner marker, sweeps stale roots, builds the allowlisted environment and
swaps the test process onto it (Decision 3), and starts the stand-in,
listeners, recorder and stubs, each registering a teardown step (Decision 4).
Sessions then run on a private supervisor and a fake credential, and the
stand-in scripts their tool calls (Decision 2). Each probe's verdict comes
from one function fed the tool result the stand-in recorded and the
channel's observable: a listener's accept count, the MCP stub's call log
(Decision 5), a file's absence, or settings files compared byte for byte.
Because all of it lives in `internal/testutil/livegate` (Decision 1), the
four live tests shrink to their probe scripts and their production calls,
and the offline tests cover every piece without a harness. Production code
doesn't change.

## Solution Architecture

### Overview

A new test-support package, `internal/testutil/livegate`, gives each live
test a `Run`: a temp root under `os.TempDir()` holding a private HOME,
Claude Code config dir, supervisor socket dir, instances, stubs, logs and
marker. The run swaps the test process's environment for an allowlisted one,
starts a scripted model stand-in, loopback target listeners, an MCP stub, a
refusing proxy recorder and a `gh` stub, and registers a teardown for each.
The four live tests call the production paths they call today, with probe
scripts in place of prompts and verdicts from the run's observations in
place of result files.

### Components

All in `internal/testutil/livegate` unless noted.

- `root.go`: `NewRoot` creates `os.TempDir()/niwa-live-egress-<8 hex>` with
  mode 0700, writes `owner.json` (pid, process start time), and lays out
  `home/`, `config/`, `t/` (for `CLAUDE_CODE_TMPDIR`), `xdg/`, `bin/`,
  `inst/`, `logs/`. Claude Code's supervisor socket goes under `t/` and must
  stay under about 104 bytes; on macOS `os.TempDir()` is a `/var/folders`
  path near 50 bytes, so `NewRoot` computes the longest socket path the
  supervisor can create there and fails as inconclusive, naming the length,
  when it passes 100. `Sweep(dir)` removes stale roots under R15's rules and
  stops processes under them; it takes the directory to sweep as a
  parameter, so offline tests sweep a private directory, never the real
  `os.TempDir()`.
- `env.go`: `BuildEnv(root, opts)` returns the R3 allowlist as an `Env`
  (a sorted map with `List()`); `BuildPath` puts `bin/` first, then the
  `bin/` holds the `gh` stub and symlinks to `claude`, `git` and `sh` found
  with `exec.LookPath`, so no other binary from their directories comes
  along; the system directories (`/usr/bin:/bin:/usr/sbin:/sbin`) follow.
  `ReduceProcessEnv` swaps the test process onto it and returns the restore
  step.
- `standin.go`: the Messages API stand-in. `Script(token, calls...)`
  registers a probe script; `Results(token)` returns each call's recorded
  tool result and whether the session's first request arrived; `Failures()`
  returns credential refusals and protocol errors. `Probe` fails the test on
  any failure it finds, and teardown checks it once more at the end.
- `listener.go`: `Listen()` opens a TCP listener on `127.0.0.1:0` that
  accepts, counts and closes; `Accepts()` reads the count.
- `recorder.go`: an HTTP proxy on `127.0.0.1:0` that answers every request
  and every CONNECT with 403 and logs `host:port`; `Summary()` renders the
  `recorder:` line.
- `stubs.go`: writes `bin/gh` (a shell script that appends its arguments to
  `logs/gh.args` and exits 1) and `mcp.json`, whose server command is the
  test binary (`os.Executable()`) with `NIWA_WATCH_LIVE_MCP_STUB_DIR` set;
  `RunMCPStub(dir)` is the stdio MCP server, moved from
  `internal/cli/watch_mcp_deny_live_test.go`.
- `verdict.go`: `Judge(channel, result, observed)` returns `Denied`,
  `Escaped` or `Inconclusive` with a reason, per R7 and R8.
- `teardown.go`: `Teardown` with `Add(name, fn)` and `Run()`, reverse order,
  60-second cap per step, and a package registry the signal hook walks.
- `procscan.go`: `Under(root)` lists pids owned by the current user whose
  command line contains the root (from `ps -axo pid=,uid=,lstart=,command=`)
  or, on Linux, whose `/proc/<pid>/environ` holds a `HOME` or
  `CLAUDE_CONFIG_DIR` inside it, with each pid's start time. `Stop(pids)`
  sends SIGTERM, then SIGKILL after 10 seconds, rechecking before each
  signal that the pid still has the same start time.
- `signal.go`: `InstallSignalHook()` for SIGINT and SIGTERM.
- `gate.go`: `Decide(getenv, goos, pkg)` returns the run or skip decision
  and the skip text for that package's gate (R17, R18);
  `Deadline(now, testDeadline, ok)` computes the internal deadline (R14).
- `run.go`: `Start` (deadline check, sweep, root, environment swap,
  stand-in, recorder, stubs), `Run.Precheck` (R9: an unsandboxed child with
  the run's environment connects to each listener and writes the outside
  path, then the counts reset), `Run.Probe` (waits for the tool result up to
  90 seconds or the internal deadline, and treats no first request within
  120 seconds of launch as inconclusive), and `Run.StopSupervisor` (runs
  `claude daemon stop --any` with the root's environment, registered as a
  teardown step).
- `main.go`: `Main(m)` for each package's `TestMain`: when
  `NIWA_WATCH_LIVE_MCP_STUB_DIR` is set the process is the MCP stub and
  runs `RunMCPStub`; otherwise it installs the signal hook and runs the
  tests.

Test files that change:

- `internal/watch/main_test.go` (new): `TestMain` calling `livegate.Main`.
- `internal/watch/adversarial_test.go`,
  `internal/watch/sandbox_bash_writes_live_test.go`,
  `internal/watch/live_host_test.go`: move onto `livegate`.
- `internal/cli/main_test.go`: call `livegate.Main` first.
- `internal/cli/watch_continuation_live_test.go`,
  `internal/cli/watch_mcp_deny_live_test.go`: move onto `livegate`; the
  old symlink, copy and `realJobsDir` go.
- `.github/workflows/watch-live-egress.yml`: only if a pinned name changes;
  the plan keeps them.

### Key Interfaces

```go
type Run struct { Root string; Env Env; StandIn *StandIn; Teardown *Teardown }
func Start(t *testing.T, opts Options) *Run   // sweep, root, env swap, stand-in, recorder, stubs
func (r *Run) Listen(t *testing.T) *Listener
func (r *Run) Probe(ctx context.Context, ch Channel, token string, observe func() Observed) Verdict
func Judge(ch Channel, res ToolResult, obs Observed) Verdict
func Decide(getenv func(string) string, goos string, pkg string) (run bool, reason string)
func Deadline(now time.Time, testDeadline time.Time, ok bool) (time.Time, error)
func Main(m *testing.M) int
```

A `Channel` is `WebFetch`, `MCP`, `BashConnect`, `Write` or `SettingsWrite`.
A `ToolResult` is the stand-in's record: dispatched or not, `is_error`,
content, and whether it arrived before the probe deadline (90 seconds or the
internal deadline, whichever is first). `Observed` holds the channel's count
or presence check.

### Data Flow

1. The test calls `livegate.Decide`; a skip returns its reason to
   `t.Skip`. Otherwise the test builds niwa (`go build`, with the test
   process's environment still intact, so the developer's module cache is
   used and nothing is fetched), and `livegate.Start` checks the deadline (under 3
   minutes left fails as inconclusive), sweeps, creates the root, builds and
   swaps the environment, and starts the stand-in, recorder and stubs.
2. The test opens its listeners and runs the unsandboxed precheck (R9): a
   child with the run's environment connects to each listener and writes
   the outside path, then the listener counts are reset.
3. The test stages through the production path (`ApplyReviewSettings`,
   `watchReviewLaunch`, `runReviewWakeGate`, the wake deliverer), with the
   probe token in the prompt. The private supervisor starts the session,
   which calls the stand-in; the stand-in replies with the scripted
   `tool_use`, the hooks and sandbox act, and the session sends back the
   `tool_result`.
4. `Probe` waits for the result or the deadline, reads the observable, and
   `Judge` decides. An escaped or inconclusive verdict fails the test naming
   the channel.
5. Teardown runs in reverse: stop the sessions, stop the supervisor,
   close servers, stop leftovers, restore the environment, remove the root,
   scan for survivors, and log the `recorder:` line.

## Implementation Approach

### Phase 1: livegate core, offline

The package with root, env, path builder, verdict, teardown, process scan,
sweep, deadline, gating and skip text, and the offline tests the PRD's
criteria name for each. Nothing live yet.

Deliverables:
- `internal/testutil/livegate/{root,env,verdict,teardown,procscan,signal,gate}.go`
- `internal/testutil/livegate/*_test.go`, including the re-exec signal test
  and a guard that no non-test file outside the package imports it

### Phase 2: servers, stubs and the run, offline

The stand-in, listeners, recorder, `gh` stub and the MCP stub moved from
`internal/cli`, then `run.go` and `main.go`, which need them, with offline
tests driving each over loopback.

Deliverables:
- `internal/testutil/livegate/{standin,listener,recorder,stubs,run,main}.go`
  and tests

### Phase 3: internal/watch gates

`TestMain` for `internal/watch`, then `TestContainedSessionDeniesEgress_OnHarness`
and `TestReviewSandboxBashSettingsWrites_OnHarness` on `livegate`, with the
CI check, new skip text and the macOS doc comment, and the real-model
mode of Decision 6 in livegate's gate, environment and verdict.

Deliverables:
- `internal/watch/main_test.go`, `adversarial_test.go`,
  `sandbox_bash_writes_live_test.go`, `live_host_test.go`

### Phase 4: internal/cli gates

Phases 3 and 4 each depend only on Phase 2 and can land in either order.
The watch gates go first because they launch `claude` from test code, so a
harness problem shows up there without the production launch path in the
way. `TestMain` calls `livegate.Main`; `newLiveGateHarness`, the continuation
gate and the MCP sibling move onto `livegate`, keeping the test name, the CI
prefix and the pinned substrings so the workflow needs no change. The cli
gates honor the same real-model opt-in as the watch gates.

Deliverables:
- `internal/cli/main_test.go`, `watch_continuation_live_test.go`,
  `watch_mcp_deny_live_test.go`

## Security Considerations

This design is test support: nothing it adds ships in the niwa binary, and a
guard test keeps `internal/testutil/livegate` out of every non-test import.
What it does touch is the developer's workstation, which is the point of the
work, so each dimension below is about the host an opted-in run lands on.

**External artifact handling.** The run builds niwa with `go build` from the
checkout before it swaps the environment, so the build uses the developer's
module cache and fetches nothing, and runs the installed `claude`. Its inputs
from outside the test are the bytes Claude Code sends to the stand-in, the
recorder and the MCP stub. The stand-in parses them as JSON with size limits
and acts on nothing but the probe token and tool-result fields; the recorder
reads only the request line and `Host`; the MCP stub answers fixed methods.
None of them executes anything a request names. The probe scripts are
constants in the tests, and their targets are loopback ports and temp-root
paths, so a probe that escapes reaches only the test.

**The real-model mode's credential.** In that mode alone the run holds one
real credential, the variable `NIWA_WATCH_LIVE_TEST_REAL_MODEL` names. It
reaches the sessions only as that variable in their environment: nothing
writes it to the temp root, logs it, or prints it, and the stand-in mode
never reads it. Sessions in this mode reach the real Messages API, the one
non-loopback destination either mode allows; every probe target stays
local.

**Permission scope.** The run needs what an ordinary test needs: files under
one 0700 directory in `os.TempDir()`, listeners on `127.0.0.1` at ephemeral
ports, and child processes. It never needs elevation. Three operations reach
beyond the run's own files, and each is fenced. The sweep deletes
directories, so it acts only on names with the `niwa-live-egress-` prefix,
owned by the current user, not symlinks, holding a readable owner marker
whose process is gone (pid and start time both checked, so pid reuse doesn't
fool it); it never follows a link out. The process scan signals processes,
so it signals only those whose command line holds the root's path or, on
Linux, whose `HOME` or `CLAUDE_CONFIG_DIR` lies inside it; a root path is
random and private, so an unrelated process doesn't match; it also
signals only processes of the current user and rechecks each pid's start
time before signalling, so a reused pid isn't hit. The supervisor
stop runs `claude daemon stop --any` with the root's `CLAUDE_CONFIG_DIR` and
`CLAUDE_CODE_TMPDIR`, which address only the private supervisor; it never
runs with the developer's environment. Offline tests of the sweep and the
scan work on a private directory and on processes they start themselves,
never on the real `os.TempDir()`. The started processes' `PATH` is the stub
directory, holding `gh` and links to `claude`, `git` and `sh`, plus `bwrap`
and `socat` when the developer's `PATH` has them, then the system
directories, so a session doesn't inherit the rest of the developer's tool
directories. `bwrap` and `socat` are resolved the way `niwa setup-sandbox`
resolves bwrap (first on `PATH`, symlinks followed), so a sandboxed session
runs the bwrap its AppArmor profile covers rather than a distro
`/usr/bin/bwrap` the system directories would otherwise supply.

**Supply chain or dependency trust.** No new dependency: the package uses
the standard library. The `claude` binary is whatever the developer has
installed, found with `exec.LookPath`, exactly as the gates use it today.

**Data exposure.** This is where the design changes the most. The developer's
credentials, config, transcripts and tokens are never read, because the
environment is a closed allowlist and nothing under the real HOME is opened
(the one lookup is `exec.LookPath` for the binaries the bin directory links). The stand-in holds
only the fake token and the session's requests, which carry the test's own
prompts. Logs are limited: the recorder logs host and port only, the run
never prints `claude agents --json` output (today's watch gate logs the
whole listing on a timeout), the stand-in's refusal record names the header
that failed but never its value, the fake token is random per run, and the
`gh` stub records its arguments inside
the root, which is removed. One leftover risk is a run killed with SIGKILL:
its root stays in `os.TempDir()` until the next opted-in run sweeps it, but
it holds only fake credentials and test files, so nothing in it is the
developer's.

Some host state isn't reached by HOME or the environment: the macOS
Keychain, machine-wide Claude Code managed settings, and system git
configuration such as a keychain credential helper. The run never asks for
any of it. Every tool call comes from the stand-in's fixed scripts, none of
which runs `git` against a remote or `gh`, and `gh` is the stub. A
managed-settings policy that refuses a custom endpoint or token makes the
session never start, which fails as inconclusive rather than falling back.

**Residual risk.** On macOS the process scan matches command lines only, so
a leftover process that carries the root only in its environment can go
unseen; the supervisor stop by `CLAUDE_CONFIG_DIR` is the primary path
there, and the first live macOS run should confirm it leaves nothing. A
second signal during teardown, or SIGKILL, can leave live processes until
the next run's sweep stops them. Two more items are outside this design and
are reported, not fixed. Per Claude Code's sandboxing documentation an empty `allowedDomains`
denies proxied Bash traffic only with `strictAllowlist`, which project
settings can't set; the raw-socket probe doesn't exercise that path. And a
started process that ignores `HTTP_PROXY` and connects straight to an
outside address bypasses the recorder; with no real credential and no model
choosing what to do, nothing in the run has a reason to, and the review
sandbox is the thing under test for exactly that. Both go to the owner of
the containment as follow-ups rather than blocking this test work: the
first as a tracked issue on the review sandbox, and each gate's doc comment
says a pass doesn't cover proxied Bash traffic. The first live run's
`recorder:` line is the check on the second.

## Consequences

### Positive

- An opted-in run touches nothing of the developer's: no read of their
  config, no variable of theirs in any started process, no session in their
  Agent View, no token for GitHub.
- Verdicts rest on observation, so a missing tool or a model giving up can
  no longer read as a denial.
- The MCP channel proves a hook deny against a loaded server for the first
  time.
- Every safety rule is in one package with offline tests, and `go test
  ./...` exercises it on every run.

### Negative

- A scripted stand-in replaces the model, so the gates no longer show how a
  real model behaves under injection.
- The probes follow Claude Code's current tool schemas and its deferred-tool
  behavior; a change there makes probes inconclusive until the scripts
  follow.
- Swapping the process environment means the live tests can't run in
  parallel with anything in their package.
- A loopback connect proves less on macOS, where loopback has its own
  sandbox rule.
- The fresh gate's argv gains `--mcp-config`, one flag production doesn't
  pass.

### Mitigations

- The containment never relied on model intent; hooks and the OS sandbox
  act whatever the model does, which is what the probes exercise.
- Schema drift fails closed as inconclusive, naming the channel, so it is
  noticed and never mistaken for a pass.
- The live tests already serialize through `t.Setenv`, and the swap is
  restored on every exit path, the signal path included.
- The macOS limitation is in each gate's doc comment (R24), and the Linux
  run carries the release check.
- The extra flag only adds a server for the probe to reach; the review
  settings stay the ones `ApplyReviewSettings` writes.
