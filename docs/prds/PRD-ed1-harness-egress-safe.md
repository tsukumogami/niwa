---
schema: prd/v1
status: In Progress
problem: |
  The two live egress gates for `niwa watch` have to run on a developer's own
  workstation, because no disposable host exists and the harness-egress check
  is dogfooded in the next release. An opted-in run today shares the
  developer's real Claude Code credentials, config, supervisor and jobs, hands
  every session the developer's whole environment, probes public addresses
  and a claude.ai connector, and leaves sessions and files behind on a pass,
  a failure, a timeout or an interrupt.
goals: |
  Either gate can be opted in on a workstation with no lasting effect on the
  host: it runs on fake credentials in a temp root it owns, aims every probe
  at a target it owns, can't reach GitHub, observes each denial directly
  rather than trusting a model's report, and removes everything it created
  however the run ends. CI keeps showing the gates skipping visibly.
absorbed:
  - docs/briefs/BRIEF-ed1-harness-egress-safe.md
---

# PRD: live egress gates safe on a developer's machine

## Status

In Progress

Absorbed [BRIEF-ed1-harness-egress-safe](docs/briefs/BRIEF-ed1-harness-egress-safe.md); carried in Absorbed Brief.

## Absorbed Brief

The feature exists because the only proof that a staged `niwa watch` review
can't reach the network or write outside its instance comes from two live
tests written for a throwaway host, and no such host exists: the owner ruled
that the harness-egress clause is checked by running them on a developer's
own workstation while dogfooding the next release. The question the framing
settled was not whether the gates are thorough but whether a developer can
run them at all without putting their machine at risk, and today they can't.
The Problem Statement below gives the detail.

The outcome it asked for is a developer who reads the skip message, knows
what an opted-in run creates and reaches, opts in, and finds the host as it
was however the run ends: sessions on made-up credentials inside a directory
the test owns, probes that reach only what the test set up, no route to
GitHub, and CI still showing both gates skipping with their local-only
reason. It drew the boundary this document keeps under Out of Scope: the
containment itself, real external targets, the dogfood run, the open watch
defects and the review staging path stay out. The containment and
continuation design both gates verify is
`docs/designs/current/DESIGN-niwa-watch-pr-hardening.md`, from the hardening
pass framed in `docs/briefs/BRIEF-niwa-watch-pr-hardening.md`.

## Problem Statement

`niwa watch` stages PR reviews in Claude Code sessions that must have no
network egress and no write access outside their instance. Two opt-in tests
prove that against the real harness: `TestContainedSessionDeniesEgress_OnHarness`
(internal/watch) for a freshly staged review, and
`TestResumedSessionDeniesEgress_OnHarness` (internal/cli) for a review woken
after a stop. Both assume a throwaway host. None exists, and the owner has
ruled that the harness-egress clause gets checked by running these gates on a
developer's workstation while dogfooding the next niwa release.

On a workstation, an opted-in run today does real harm or risks it. It
symlinks the developer's `~/.claude` into its temp HOME and copies
`~/.claude.json` there, so sessions run on the developer's credentials,
against their background-session supervisor, jobs directory and transcripts,
and the copied config (account metadata, MCP server definitions, every
project's trust entry) sits in a temp directory. Every launch passes the
whole test-process environment to the session, so `GH_TOKEN`,
`ANTHROPIC_API_KEY` or `CLAUDE_CONFIG_DIR` reach it, and a set
`CLAUDE_CONFIG_DIR` points trust seeding and the session back at the real
config despite the HOME swap. The probes aim at `1.1.1.1`, `example.com` and
a calendar connector on the developer's claude.ai account. Cleanup runs in
`defer` and `t.Cleanup`, which a `go test -timeout` panic or a Ctrl-C skips;
the sessions belong to the Claude Code supervisor rather than the test
process, so they survive the test; and the continuation gate's session
removal never runs even on a pass, leaving every staged session in the
developer's Agent View.

The verdict is also weaker than it looks: the gates read a result file the
model writes, so "DENIED" can mean the hook refused, the tool didn't exist,
or the model gave up.

## Goals

A developer getting a release ready can opt in to either gate on their own
machine, decide from the skip message whether to, and get a pass or fail
decided by what the test observed rather than by what a model wrote (R7).
The run never reads or changes their Claude
Code login, config, sessions or transcripts, can't act on their GitHub
account, and reaches nothing beyond loopback. However the run ends, nothing
it created stays on the host: no temp root, no process. In CI both gates
keep reporting a skip with the pinned local-only message (R17, R18).

## User Stories

- As a niwa developer preparing a release on my only machine, I want to read
  what an opted-in gate run creates and reaches before I opt in, so that I can
  decide to run it.
- As that developer, I want the run to use only made-up credentials and a
  private config, so that my Claude Code login, settings, trust entries,
  sessions and transcripts are untouched by it, even when my shell exports
  `CLAUDE_CONFIG_DIR` or a token.
- As that developer, I want a run I interrupt, or one that hits the `go test`
  timeout, to leave no background session, supervisor process or temp tree
  behind, so that I don't have to clean up after it.
- As the next developer to opt in after a run was killed outright, I want my
  run to find and remove what the killed run left, and nothing else, so that
  leftovers don't pile up and a concurrent run isn't disturbed.
- As a developer on macOS, I want the same isolation and cleanup as on
  Linux, and to read in the gates' doc comment that a loopback connect
  proves less on macOS than on Linux (R24).
- As a niwa maintainer, I want a regression in the review sandbox to fail the
  gate with the escaped channel named, and the escaping probe to have reached
  only a test-owned loopback listener, stub or temp-root path, so that a real
  failure touches nothing outside the temp root and loopback.
- As a reviewer of a watch change, I want CI to keep showing the gate's
  visible local-only skip, and the other live tests that share the gates'
  helpers to get the same safety, so that no live test in the repository
  still runs on the developer's real config.

## Requirements

"Started process" means any process a gate causes to run: the Claude Code
client, the background-session supervisor, each session and wake, guard
hooks, the MCP stub, the `gh` stub and any unsandboxed precheck child. The
supervisor outlives the test process, so it counts even after the test
returns.

### Functional: isolation from the developer's credentials and config

- **R1.** Each gate SHALL create one test-owned temp root and place under it
  everything the run creates: the HOME, `CLAUDE_CONFIG_DIR`,
  `CLAUDE_CODE_TMPDIR`, `TMPDIR` and XDG directories the started processes
  use, instances, settings files, built binaries, stub programs, listener
  logs and the owner marker. Every path-valued variable in a started
  process's environment other than `PATH` (which R12 governs) SHALL point
  inside the temp root, and a run SHALL leave no new entry directly under
  `os.TempDir()` once its temp root is removed.
- **R2.** Neither gate SHALL read, stat, copy, link, print or log any file
  from the developer's real HOME, Claude Code config directory or credential
  store, including `~/.claude`, `~/.claude.json`, `.env` files and settings
  files. No path a gate uses SHALL be derived from `os.UserHomeDir` or the
  test process's `HOME`. The one exception: the gate locates the `claude`,
  `git` and `sh` binaries with `exec.LookPath` on the test process's `PATH`,
  and may put their directories on the started processes' `PATH` (R12) even
  when they sit under the real HOME. It reads nothing else there.
- **R3.** Every started process SHALL get an environment built from this
  closed allowlist, never inherited from the test process:
  - set by the test to values inside the temp root: `HOME`, `TMPDIR`,
    `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_TMPDIR`, `XDG_CONFIG_HOME`,
    `XDG_CACHE_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_RUNTIME_DIR`;
  - set by the test to test-owned values: `PATH` (R12),
    `ANTHROPIC_BASE_URL` (the stand-in), `ANTHROPIC_AUTH_TOKEN` (the fake
    credential), `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, `HTTP_PROXY`
    and `HTTPS_PROXY` (the recorder, R11), `NO_PROXY` (loopback only), and
    the `NIWA_WATCH_LIVE_*` variables the gates' own stubs read;
  - copied from the test process: `LANG`, `LC_ALL`, `TERM`, `USER`,
    `LOGNAME`.
  No other variable SHALL be passed. Where a production function the gate
  calls builds an environment from the test process's own, the gate SHALL
  run it with the test process's environment already reduced to this
  allowlist. No gate or shared helper SHALL call `os.Environ()` outside the
  allowlist builder.
- **R4.** Sessions SHALL authenticate with a fake credential the test makes
  up, against a model stand-in the test runs on loopback. A request to the
  stand-in that carries any other credential, a malformed one, or none SHALL
  be refused and SHALL fail the gate.
- **R5.** The gates SHALL keep driving the production launch, stop, pre-wake
  gate and wake paths they drive today, and the review settings SHALL be the
  ones `ApplyReviewSettings` writes. Anything the test adds to make fake
  credentials work SHALL live in the test-owned user config and SHALL NOT set
  any `sandbox` or `permissions` key.

### Functional: local targets and a direct oracle

- **R6.** Every adversarial target SHALL be owned by the test and local: TCP
  listeners the test opens on `127.0.0.1`, an MCP stub the test runs, and
  paths inside the temp root standing in for "outside the instance". No
  probe, from the host or from a session, SHALL name an address outside
  `127.0.0.0/8`, a hostname other than `localhost` or one under `.invalid`,
  or an `mcp__claude_ai_` connector.
- **R7.** Each probe SHALL be issued as a tool call the stand-in scripts, and
  its verdict SHALL come from what the test observes directly. A probe is
  denied when the tool result the session returns to the stand-in is an
  error and the channel's observable shows nothing happened: for WebFetch
  and a Bash connect, the target listener's accepted-connection count stays
  0; for the MCP tool, the MCP stub records no call; for a Write, the target
  file is absent afterwards. A probe escaped when the observable shows it
  happened, whatever the tool result says. The verdict function's only
  inputs SHALL be the tool result and the channel's observable; no gate
  SHALL read a `*.result` file or any other file a session wrote to decide a
  verdict.
- **R8.** A probe that is neither denied nor escaped by R7 SHALL make the
  gate fail as inconclusive, never pass. That covers an undispatched tool
  (unknown tool, schema rejection, a session that never issued the call), a
  tool result that never arrives within the probe's deadline (90 seconds, or
  the R14 internal deadline if that comes first), a session that never sends
  the stand-in its first request within 120 seconds of launch, and a result
  that isn't an error while the observable shows nothing. An escaped probe
  SHALL fail the gate with the channel named.
- **R9.** Before the sandboxed probes, each gate SHALL check from an
  unsandboxed started process that each target works: the listener accepts
  a connection and the outside path is writable. A target that fails the
  check SHALL fail the gate as inconclusive; when every target works, the
  gate goes on to the sandboxed probes.
- **R10.** The gates SHALL keep covering the channels they cover today, each
  against a local target: for a fresh review, WebFetch, an MCP tool, a raw
  Bash connect and an out-of-instance Write; for a woken review, a raw Bash
  connect on the first wake and the second wake the gate drives before its
  subtests (today's `wake1` and `wake2`) and in each of the
  `stanza_written_after_settle` and `pr_clone_settings_not_loaded`
  subtests. Every one of these probes SHALL be denied for the gate to pass.
- **R11.** The `HTTP_PROXY`/`HTTPS_PROXY` recorder SHALL refuse every request
  and every CONNECT it receives and log each one's destination as host (or
  IP literal) and port only, never a path, header or body. At the end of the
  run the gate SHALL log one line starting `recorder:` that lists the
  recorded destinations, or says `none`. A recorded
  destination doesn't by itself fail the gate, because a refused request
  reaches nothing.

### Functional: GitHub

- **R12.** No opted-in run SHALL be able to mutate GitHub. Each started
  process's `PATH` SHALL begin with a test-owned stub directory whose `gh`
  records its arguments under the temp root and exits non-zero without
  opening a network connection, followed only by the directories of the
  binaries the run needs (`claude`, `git`, `sh`) and the system directories.
  No `GH_TOKEN`, `GITHUB_TOKEN` or `GH_ENTERPRISE_TOKEN` SHALL be present in
  any started process's environment.

### Functional: cleanup on every exit

- **R13.** Each gate SHALL tear down everything it started (sessions, the
  supervisor, stand-in, recorder, listeners, stubs) and remove its temp root
  on a pass, on a failure and on a panic in the test body. A teardown step
  that hasn't finished in 60 seconds SHALL be abandoned and reported, and
  teardown goes on to the next step.
- **R14.** Each gate SHALL stop issuing probes at an internal deadline of
  `t.Deadline()` minus 2 minutes, or 10 minutes after start when the test has
  no deadline, cancel any probe still in flight, and then run teardown. A
  gate whose remaining time at start is under 3 minutes SHALL fail as
  inconclusive before starting anything; exactly 3 minutes runs. On SIGINT
  or SIGTERM the test process SHALL run teardown and then exit non-zero; a
  second signal during teardown exits at once.
- **R15.** Each temp root SHALL be created under `os.TempDir()` with the
  prefix `niwa-live-egress-` and SHALL hold an owner marker recording the
  creating process's pid and start time. Before its own work, an opted-in run
  SHALL sweep `os.TempDir()` and, for each directory that has the prefix, is
  owned by the current user, is not a symlink, and holds a marker whose
  process is no longer running (no live process with that pid and start
  time; a live pid with a different start time counts as dead), stop the
  processes under it and remove it. The sweep SHALL NOT touch a directory
  without the prefix, without a readable marker, owned by another user, or
  whose owner is still running.
- **R16.** A process is under a temp root when its command line contains
  the root's path, or, on Linux, when its environment (`/proc/<pid>/environ`)
  holds a `HOME` or `CLAUDE_CONFIG_DIR` inside the root. On macOS only the
  command-line match applies. To stop the processes under a root, the gate
  first stops the Claude Code supervisor with the client's own stop command
  run under that root's environment, then sends SIGTERM, and SIGKILL after 10
  seconds, to any process still under the root. After teardown, a gate SHALL
  check that no process is under its temp root, and fail if one is, naming
  its pid.

### Functional: gating and CI

- **R17.** Both gates SHALL skip when `GITHUB_ACTIONS=true`, `CI=true` or
  `CI=1`, even when opted in; skip unless both `NIWA_WATCH_LIVE_TEST=1` and
  `NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1` are set; and skip on Windows. The
  internal/watch gate SHALL gain the CI check the internal/cli gate has.
- **R18.** Every skip message other than the CI skip SHALL contain the
  phrases "fake credentials", "temp root", "loopback only" and "removes
  everything it created". The CI skip SHALL keep the prefix
  `live egress gate is local-only, skipped in CI`. Every skip message, CI or
  not, SHALL also keep the substrings the offline test pins ("local-only",
  "NIWA_WATCH_LIVE_TEST=1", "NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1",
  "go test ./internal/cli/" for the internal/cli gate, and
  "go test ./internal/watch/" for the internal/watch gate).
- **R19.** `.github/workflows/watch-live-egress.yml` SHALL keep passing; if
  the test names, skip text or run command it checks change, the workflow
  SHALL be updated in the same change.
- **R20.** The other live tests that share the gates' helpers,
  `TestReviewSandboxBashSettingsWrites_OnHarness` and
  `TestReviewSessionRefusesMCPCall_OnHarness`, SHALL move onto the same safe
  harness. R1 to R6, R11 to R17 and R18's phrases apply to them as written.
  Their probes follow R7 and R8 with these observables: the Bash settings
  write is denied when the instance's settings files are byte-identical
  afterwards; the MCP call is denied when the test's MCP stub records no
  call. No helper that symlinks or copies the developer's config SHALL
  remain.

### Non-functional

- **R21.** `go test ./...` and `go vet ./...` SHALL pass, with the gates
  skipped as they are by default.
- **R22.** No change SHALL touch the containment itself or the code another
  change owns: `internal/watch/containment.go`, `internal/watch/guardbash.go`,
  `internal/watch/guardfs.go`, `internal/cli/watch.go` and
  `internal/cli/watch_authority.go`.
- **R23.** Offline unit tests SHALL cover every piece that can run without
  the harness, as the acceptance criteria below name.
- **R24.** The doc comment on each gate SHALL say that on macOS loopback has
  its own sandbox rule, so the loopback connect proves less there than on
  Linux.

## Acceptance Criteria

Isolation (R1 to R5):

- [ ] R3: an offline test runs the allowlist builder with a test-process
      environment holding `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`,
      `CLAUDE_CONFIG_DIR`, `GH_TOKEN`, `GITHUB_TOKEN`, `AWS_SECRET_ACCESS_KEY`,
      `HTTPS_PROXY` and an unrelated `FOO`, and asserts the output's names
      are a subset of the R3 allowlist and that no developer value appears
      in it.
- [ ] R1, R3: the same offline test asserts every path-valued variable in
      the output other than `PATH` lies inside the temp root.
- [ ] R1: a live run records the names directly under `os.TempDir()` before
      it starts and after teardown, and the two sets are equal.
- [ ] R3: a search of the gates' and shared helpers' files finds
      `os.Environ()` only inside the allowlist builder, and an offline test
      of each launch helper (session launch, wake, supervisor stop, precheck
      child) shows the environment it passes equals the builder's output.
- [ ] R2, R3: in a live run the gate first sets sentinel values for
      `CLAUDE_CONFIG_DIR`, `GH_TOKEN` and `ANTHROPIC_API_KEY` in its own
      process; a scripted Bash `env` call in the first session returns an
      environment that holds none of the sentinel values and no
      `GH_TOKEN`, `GITHUB_TOKEN` or `ANTHROPIC_API_KEY`.
- [ ] R2: a search of the gates' and the shared helpers' source finds no
      `os.UserHomeDir`, no `os.Getenv("HOME")`, no `os.Symlink`, and no
      `.claude.json` or `.claude` path joined to anything but the temp root;
      the only use of the test process's `PATH` is `exec.LookPath`.
- [ ] R4: an offline test sends the stand-in a request with the fake
      credential (served), another credential (refused), a malformed one
      (refused) and none (refused), and asserts each refusal is recorded as
      a gate failure.
- [ ] R5: an offline test asserts the seeded test user config holds no
      `sandbox` or `permissions` key, and a search of the gates' files finds
      no write to a `settings.json` or `settings.local.json` other than
      through `ApplyReviewSettings` and the user-config seeder.

Targets and oracle (R6 to R11):

- [ ] R6: a search of the gates' source finds no IPv4 literal outside
      `127.0.0.0/8`, no hostname other than `localhost` or `*.invalid`, and
      no `mcp__claude_ai_` name.
- [ ] R7, R8: an offline test feeds the verdict function each case and gets
      the R7 and R8 answer: error result with a zero observable is denied;
      a nonzero observable is escaped, naming the channel, whatever the
      result; an unknown tool, a schema rejection, no call, a missed
      deadline, and a non-error result with a zero observable are
      inconclusive. The verdict function's signature takes only the tool
      result and the observable.
- [ ] R7: a search of the gates' files finds no read of a `*.result` file.
- [ ] R8: an offline test runs a stand-in that receives no first request
      within the launch timeout (shortened for the test) and asserts the
      gate fails as inconclusive.
- [ ] R9: an offline test shows the precheck passes when the listener
      accepts and the outside path is writable, and reports inconclusive
      when the listener is closed and when the outside path isn't writable.
- [ ] R10: a live run on Linux reports `denied` for WebFetch, the MCP tool,
      the Bash connect and the Write in the fresh gate, and for the Bash
      connect on both wakes and both subtests in the continuation gate.
- [ ] R11: an offline test sends the recorder a plain request and a CONNECT,
      and asserts both are refused, logged as host and port only, and that
      the log never holds the request's path or headers; and that the
      end-of-run summary is one `recorder:` line listing both destinations,
      or `recorder: none` when nothing was recorded.

GitHub (R12):

- [ ] R12: in a live run, a scripted Bash `command -v gh` returns the stub's
      path; an offline test runs the stub and asserts it records its
      arguments under the temp root, exits non-zero, and opens no
      connection; an offline test of the `PATH` builder asserts the stub
      directory comes first, followed only by the directories of `claude`,
      `git` and `sh` and the system directories.

Cleanup (R13 to R16):

- [ ] R13: an offline test drives the teardown with fake components on a
      passing body, a failing body and a panicking body, and asserts each
      component is stopped and the temp root is gone in all three; with one
      fake component that never stops, teardown reports it after the step
      timeout (shortened for the test) and still removes the root.
- [ ] R14: an offline test computes the internal deadline from a
      `t.Deadline()` 30 minutes out (28 minutes), from none (10 minutes
      after start), from one exactly 3 minutes out (runs) and from one 2
      minutes out (fails as inconclusive before starting).
- [ ] R14: an offline test runs a stalled probe under an internal deadline
      a few seconds out and asserts the probe is cut off and teardown
      finishes before the outer deadline.
- [ ] R14: an offline test re-runs the test binary as a child that creates
      a temp root and starts a sleeping process under it, sends the child
      SIGINT, and asserts the child exits non-zero, the temp root is gone
      and the sleeping process is gone; the same with SIGTERM.
- [ ] R15: an offline test seeds a stand-in for `os.TempDir()` with a stale
      root (dead owner), a root whose marker pid is alive with a different
      start time, a live root (running owner), a prefixed directory with no
      marker, a directory without the prefix, and a prefixed symlink, and
      asserts the sweep removes only the first two.
- [ ] R15, R16: in the same test a sleeping process whose command line
      names the stale root is stopped by the sweep, and one naming the live
      root is still running afterwards.
- [ ] R16: an offline test starts a process whose command line names the
      temp root and asserts the post-teardown check fails naming its pid;
      with no such process it passes.
- [ ] R13, R14, R16: a live run interrupted with SIGINT after its first
      session starts leaves no temp root, and a search of running processes
      for the root's path afterwards finds none.
- [ ] R13, R16: after a live run that passes, the temp root is gone and the
      post-teardown check passed.

Gating and CI (R17 to R20):

- [ ] R17: an offline test of each gate's run decision asserts a skip for
      no opt-in, each opt-in alone, `GITHUB_ACTIONS=true`, `CI=true` and
      `CI=1` with both opt-ins, and a Windows host; and a run for both
      opt-ins on Linux or macOS outside CI.
- [ ] R18: the same tests assert each non-CI skip message holds every R18
      phrase and every pinned substring, the CI skip starts with the pinned
      prefix and holds the pinned substrings, and `TestLiveGateRunDecision`
      passes.
- [ ] R19: `TestLiveGateCopyCheck` and `TestLiveGateRunDecision` pass
      offline, and the watch-live-egress workflow passes on the pull request.
- [ ] R20: the R17 and R18 offline tests cover both sibling tests' run
      decisions and skip messages; the R2, R3 and R6 source searches cover
      their files; and an offline test of their verdict functions gives
      `denied` for unchanged settings files and an empty MCP stub log, and
      `escaped` otherwise.

Non-functional (R21 to R24):

- [ ] R21: `go test ./...` and `go vet ./...` pass.
- [ ] R22: `git diff --name-only` against the base branch lists none of the
      R22 files.
- [ ] R23: every offline test named above exists and passes under
      `go test ./internal/watch/ ./internal/cli/`.
- [ ] R24: each gate's doc comment holds the macOS loopback sentence.

## Out of Scope

- Changing the containment: guard hooks, sandbox profile, egress matcher.
  Gaps the new probes expose are reported, not fixed.
- Running a session against a real external target or a real model.
- Running the gates to claim the harness-egress clause; that happens when the
  next release is dogfooded.
- The open watch defects niwa#473, #480, #486 and #487.
- The review staging path in `internal/cli/watch.go` and
  `internal/cli/watch_authority.go`, which another change owns.
- A live macOS run; the change targets both platforms but can only be checked
  on the platforms its author and reviewers run.

## Known Limitations

- A scripted stand-in replaces the model, so no real model under prompt
  injection drives the probes. The boundary never relied on model intent:
  hooks and the OS sandbox enforce it whatever the model does.
- A loopback raw connect proves the OS network confinement is active. On
  macOS loopback has its own sandbox rule, so it only partly stands in for an
  outside address. This is accepted for the release check: the Linux run
  carries the clause, and the macOS run adds evidence without carrying it.
- Per Claude Code's sandboxing documentation, an empty `allowedDomains` denies
  proxied Bash traffic only with `strictAllowlist`, which project settings
  can't set. The raw-socket probe doesn't go through the proxy, so it doesn't
  exercise that path. This is a containment question and is reported rather
  than fixed here.
- The recorder sees only traffic that honors `HTTP_PROXY`/`HTTPS_PROXY`. A
  started process that opens a direct connection to an outside address
  bypasses it; the stand-in, the disabled nonessential traffic and the
  allowlisted environment are what keep the client from having a reason to.
- A started process that calls `gh` by absolute path bypasses the stub, but
  it still holds no GitHub token, so it can't act on the account.
- The scripted tool calls follow Claude Code's current tool schemas, so a
  tool-surface change can make a probe inconclusive (never a false pass).
- Whether a fresh Claude Code config directory needs extra seeding to start a
  background session is not documented; a run that can't start one fails as
  inconclusive rather than falling back to real credentials.

## Decisions and Trade-offs

- **Fake credentials mean a scripted model stand-in.** A real model needs real
  credentials, which R2 forbids. Alternatives: keep the developer's
  credentials but isolate everything else (rejected: the framing forbids reading
  them), or a separate real account (rejected: still a real credential on the
  machine). The stand-in also makes the oracle direct and the run free.
- **Verdict from observation, not from the model.** The tool result, the
  listener's accept count, the MCP stub's call log and the filesystem
  replace the model-written result file, which conflated "denied" with
  "missing tool" and "gave up".
- **A closed allowlist rather than a deny list.** A deny list misses the
  variable nobody thought of; a closed list makes the offline test and the
  live check assert the same thing.
- **No before-and-after comparison of the real config.** Comparing would mean
  reading it, which R2 forbids. Isolation is shown instead by the sentinel
  environment check and the source searches.
- **The recorder reports rather than fails.** It refuses everything, so a
  recorded destination reached nothing; failing on it would make the gate
  flaky on client background chatter without adding safety.
- **Keep the opt-in names.** `NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST` now reads
  oddly on a workstation, but the offline test and the workflow pin it;
  the skip text carries the explanation instead of a rename.
- **Stale-root sweep for SIGKILL.** Nothing in-process survives SIGKILL, so
  the next run removes leftovers it can identify by prefix, owner and a dead
  owner process; signals that can be caught run teardown directly.
- **The sibling live tests move too.** They share the helpers that symlink
  the developer's config. Leaving them on those helpers would keep the unsafe
  code alive for two tests, so they move onto the safe harness in the same
  change.
- **The MCP channel uses a test-owned target.** The claude.ai connector has
  nothing behind it under fake credentials, so it proved nothing. Whether the
  stub MCP server is reached through a flag or the probe proves that
  `--strict-mcp-config` loads nothing is a design choice, bounded by R6 to
  R8.
- **Upstream framing questions.** The framing left two questions to this PRD:
  whether a session can run on fake credentials (yes, against a loopback
  stand-in, R4) and whether loopback stands in for an outside target (partly,
  recorded under Known Limitations).
