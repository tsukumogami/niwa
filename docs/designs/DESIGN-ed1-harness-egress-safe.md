---
schema: design/v1
status: Draft
problem: |
  The live egress gates drive real Claude Code background sessions through
  test code that borrows the developer's `~/.claude`, passes the whole test
  process environment to every launch (three production call sites read
  `os.Environ()` directly), aims probes at public addresses, trusts a
  model-written result file, and cleans up only through `defer` and
  `t.Cleanup`. Making the gates safe on a workstation means giving every
  started process a private config, supervisor and credential, a scripted
  model and local targets, and a teardown that runs on every exit, without
  changing `internal/cli/watch.go` or the containment code.
upstream: docs/prds/PRD-ed1-harness-egress-safe.md
---

# DESIGN: live egress gates safe on a developer's machine

## Status

Draft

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
from the test process's own: `watchLaunchRequest` in `internal/cli/watch.go`
(through `applyLaunchEnv(spec, settings, os.Environ(), env)`),
`resumeWakeDeliverer.Deliver` in `internal/cli/retask_deliver.go` (through
`resumeEnv(os.Environ(), ...)`), and `claudetrust.EnvFor`,
`recordStoreRoot` and `ResolveJobsRoot`, which read `CLAUDE_CONFIG_DIR` and
`HOME` at call time. `internal/cli/watch.go` is off limits (R22), so the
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

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
