---
schema: plan/v1
status: Active
execution_mode: coordinated
split_mode_source: intent
split_rationale: |
  Incremental Value. The pass lock and outcome record fix the existing race
  between concurrent hand-run passes and give every pass a readable outcome,
  useful with no scheduling at all; the Linux scheduling group lets a Linux or
  WSL2 developer install, inspect and remove a schedule end to end; the launchd
  group brings the same to macOS. Each pull request lands something a developer
  can run on its own.
tracking_level: none
upstream: docs/designs/DESIGN-watch-scheduling.md
milestone: "Watch scheduling"
issue_count: 6
---

# PLAN: Watch scheduling

## Status

Active

## Scope Summary

Run `niwa watch --once` on an OS timer (a launchd agent, a systemd user timer, or a marked crontab block) that `niwa watch schedule install|status|remove` sets up, with a per-workspace pass lock, an outcome record, a `--scheduled` preflight and a failure notice, so review requests are staged on a schedule with no resident niwa process besides the session watcher.

## Decomposition Strategy

**Horizontal decomposition**, following the design's phase order except that the guide (the design's last phase) comes before the launchd driver, so the Linux pull request ships documented and the macOS one extends the guide. It lands as three pull requests.

The design makes the pass lock and outcome record the base everything else reads: the hung-holder threshold, the install proof, `status` and the failure notice all read `watch-status.json`, and a scheduled pass's exit 78 is only safe because it happens under the lock and writes a `failed` record. So Issue 1 comes first. The design also asks for it to land alone: it restructures `runWatchOnce`, which the lineage work for watch-started sessions also touches, and it fixes the race between concurrent hand-run passes with no timer involved. That gives it its own group, `pass-lock`.

Issues 2 to 5 form the `schedule-linux` group. The install record and the `--scheduled` preflight (Issue 2) come before any driver because install writes that record and the units it renders run `--scheduled`; the design moves a scheduled pass's lock ahead of classification there, which only makes sense once the record exists. The failure notice (Issue 3) and the schedule command with the systemd and cron drivers (Issue 4) both build on Issue 2 and can proceed in parallel. The guide (Issue 5) documents the finished Linux surface, so it lands in the same pull request as the behaviour it describes. Until Issue 6 lands, install on macOS refuses, as the design says, so this group is complete for Linux and WSL2 on its own.

Issue 6, the `launchd` group, adds the third driver behind the interface Issue 4 defines and extends the guide with the macOS section. The design's "no disposable host" rule shapes every issue: all tests drive the scheduler through a fake command runner, and the live evidence checks are dogfood checks run on the maintainer's own host after release, recorded in the guide.

## Issue Outlines

### Issue 1: feat(watch): take a per-workspace pass lock and write an outcome record

**Repo**: tsukumogami/niwa

**Group**: pass-lock

**Goal**: Make every `niwa watch --once` take a per-workspace pass lock (skipping with exit 0 when another pass holds it) and write `watch-status.json` with its outcome and failure streak.

**Acceptance Criteria**:

Lock and entry guard:
- [ ] `runWatchOnce` becomes a thin wrapper: classify the working directory, take the pass lock, call the existing pass body, write the outcome record. Classification (including the "not inside a niwa workspace" refusal) runs before global config loading and sandbox resolution; no read the pass body makes is reordered after that.
- [ ] The lock is `filelock.TryFileLock` on `~/.niwa/locks/w-<key>.lock`, taken for every `watch --once` and held until the command returns. The holder line is `niwa watch --once (pid <pid>, started <RFC3339>)`.
- [ ] A pass that finds the lock held does not wait. It prints the skip line on standard output, exits 0, and does not write or modify `watch-status.json`:
  `niwa watch: another pass is running in this workspace (<holder line>); skipped`
- [ ] When the holder has run longer than the threshold (one hour at this phase), the skip goes to standard error as a warning, still exit 0, and still leaves the record alone:
  `niwa watch: warning: a pass has held this workspace for <duration> (<holder line>); skipped`
  The threshold is computed by one function that takes the interval as an input, so a later issue can pass the interval in without changing the skip path (required by Issue 2).
- [ ] Platforms without flock (`ErrLockUnsupported`) keep working: the pass runs unlocked as it does today rather than refusing, and says nothing new.
- [ ] Passes that exit before taking the lock (not in a workspace, no HOME) write no record.

Outcome record:
- [ ] `internal/watch` gains the outcome record type with fields `last_start`, `last_end`, `outcome` (`ok`, `failed`, `waiting`), `error` (first line only, control characters stripped), `consecutive_failures`, `failing_since`, `staged`, `deferred`, `waiting_since` and `scheduled`, plus an atomic writer (temp file and rename, 0600, in a 0700 key directory) and a reader. A missing file reads as "no record", not an error.
- [ ] `failed` increments `consecutive_failures` and sets `failing_since` on the first failure of a streak; `ok` resets both; `waiting` leaves them unchanged and sets `waiting_since` when the waiting state begins. `failed` and `ok` outcomes are available to this phase's pass; `waiting` is defined and tested at the record level for Issue 2 to use.
- [ ] After every pass that took the lock, including a failed one, the command writes the record while still holding the lock, with start and end times, the outcome, how many reviews were staged and how many were deferred under the launch floor. `scheduled` is false at this phase.
- [ ] Exit codes are unchanged: 1 for a failed pass, 0 for one that completed, was capped or was floor-deferred, or was skipped.
- [ ] Writing the record never changes the pass's own exit status or output; a record-write failure is reported on stderr and does not turn an `ok` pass into a failure.

Tests (unit, alongside the source):
- [ ] Two concurrent passes in one workspace stage a given pull request once and do not exceed `watch_max_staged`.
- [ ] A held lock yields the skip line on stdout, exit 0, and an untouched `watch-status.json`.
- [ ] A holder past the threshold turns the skip into the stderr warning, exit 0, record untouched; a holder under it does not.
- [ ] The streak counts: failed, failed, ok, and waiting in between leave the expected `consecutive_failures` and `failing_since`.
- [ ] Existing `watch` tests pass unchanged apart from those that asserted the old order of config loading before classification.
- [ ] `go vet ./...` and `go test ./...` pass.

Downstream deliverables:
- [ ] Must deliver: the lock wrapper around the pass body, with the lock path and holder line exposed so install and remove can take the same lock (required by Issue 2).
- [ ] Must deliver: the outcome record writer and reader, including the `failed` and `waiting` states and the `scheduled` field (required by Issue 2).
- [ ] Must deliver: the hung-holder threshold as a function that accepts an interval, defaulting to the one-hour floor when none is given (required by Issue 2).

**Dependencies**: None

**Type**: code

### Issue 2: feat(watch): add the install record and the --scheduled preflight

**Repo**: tsukumogami/niwa

**Group**: schedule-linux

**Goal**: Add the install record and its value checks to `internal/watch`, and add the `--scheduled` flag to `niwa watch --once` with its lock-first entry, cron-path apply-and-recheck, preflight, daemon check and exit codes 75 and 78.

**Acceptance Criteria**:

Install record (`internal/watch`)
- [ ] A `watch-schedule.json` record type with schema version, id, canonical root, registry name, driver, interval in seconds, resolved niwa path, the paths install wrote, the captured variable names (values only for the cron driver), each resolved binary's real path, owner and mode, the `--allow-uncontained` and `--allow-endpoints` acknowledgements, niwa version and install time.
- [ ] An atomic writer (temp file and rename) that creates the file 0600 inside a 0700 `~/.niwa/w-<key>/` directory, and a reader that rejects an unknown schema version and reports a missing file distinctly from a malformed one.
- [ ] Shared value checks, usable by both this issue's cron recheck and the later install command: a path-valued check (absolute, outside the workspace, owned by the developer or root, not group- or world-writable, after resolving symlinks), an endpoint check (API URLs must be `https` with no user or password; `GH_HOST` a bare host name; proxy URLs with no user or password), and a control-character refusal for any value or path (newline, NUL, other control characters).
- [ ] A `PATH` entry that fails the path check is dropped by the shared check; any other path-valued variable that fails is reported by name.
- [ ] The hung-holder threshold takes its interval from the install record when one exists (longer of two intervals and one hour) and stays at one hour when none does: the `runWatchOnce` wrapper passes the record's interval to the existing `watch.HungThreshold(interval)` in place of today's 0.

Carried from Issue 1 (in `internal/watch` and `internal/cli/watch.go` as Issue 1 left them)
- [ ] One sanitizer for outside text: `watch.SanitizeErrorLine` builds on `internal/scrub.StripControls` and also drops Unicode format characters (bidi overrides, zero-width marks) and invalid UTF-8 the way filelock's holder-line cleanup does, keeping only the first-line cut of its own. A test feeds a bidi override, a zero-width mark and an invalid UTF-8 byte and asserts none survive.
- [ ] `watch.HolderFromLockError` no longer depends on untested filelock wording: either filelock returns a typed error carrying the holder, or a test pins the exact `lock is held by ` text so a reword fails the build.
- [ ] When the home directory resolves empty with a nil error, the `watch --once` refusal names the empty home directory in plain words instead of wrapping a nil error (no `%!w(<nil>)` in the message); a test asserts the message.

`--scheduled` entry
- [ ] `niwa watch --once` accepts a documented `--scheduled` flag, and a hand-run pass without it behaves as before, including that it may start a daemon.
- [ ] With `--scheduled`, the pass takes the pass lock (`watch.TakePassLock`, `watch.PassLockPath`, as Issue 1 exported them) before classifying the directory, keyed on `hostdir.WorkspaceKey` of the working directory, so the lock path needs only HOME. A held lock skips with exit 0 and does not touch the outcome record. A hand-run pass keeps Issue 1's order (classify, then lock).
- [ ] The `waiting` outcome uses Issue 1's `OutcomeWaiting` and the record's `Scheduled` field is set true on scheduled passes.
- [ ] Holding the lock, the pass reads the install record at that key. On a cron record it applies the captured values to its own environment and rechecks each with the shared checks before classification or config loading read anything.
- [ ] A scheduled pass with no record at that key, or whose recheck fails, writes a `failed` outcome record, names `niwa watch schedule install` as the fix on stderr, and exits 78.

Preflight (runs after the lock, before the GitHub poll; the first thing missing is named on stderr)
- [ ] The captured binaries (`niwa`, `claude`, `gh`, `git`) still resolve; a probe of well-known directories is used only to say where a moved binary went.
- [ ] A token is reachable. `gh auth token` has a 20-second timeout, and its own error is reported on failure or timeout. The token resolution a hand-run pass uses is unchanged.
- [ ] On Linux, when `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` are unset and the socket exists, they are set to `/run/user/<uid>` and its `bus` socket on the `gh auth token` subprocess environment only, and only after both are checked to belong to the developer's uid. The pass's own environment, and so the review launch, never gains them (a test asserts this).
- [ ] The effective `CLAUDE_CONFIG_DIR` matches the captured one.
- [ ] Each resolved binary's real path matches the record, and it and its containing directory are not group- or world-writable and are owned by the developer or root.
- [ ] `watch_sandbox = "off"` fails the pass unless the record carries the `--allow-uncontained` acknowledgement, and the sandbox check passes as it does today, through the same resolution the pass body calls (`resolveSandboxMode`, `checkSandboxCapability`). The pass body still resolves the sandbox itself, unchanged.
- [ ] Every preflight failure writes a `failed` outcome record and exits 78.
- [ ] The daemon check is the preflight's last step: `claude daemon status` with no daemon running prints one line saying the pass is waiting for Claude Code to be running, writes a `waiting` outcome with `waiting_since` (kept from an earlier waiting record when one is still current), leaves the failure streak alone, does not poll GitHub, and exits 75. A running daemon goes on to the unchanged pass body. A scheduled pass never starts a daemon.
- [ ] Text that came from outside (command errors, the lock holder line) passes through the one sanitizer that strips control characters before it reaches stderr or the outcome record.

Containment test
- [ ] A test that the review settings a staged session gets deny a write to `~/.niwa`, to the systemd user unit directory (`~/.config/systemd/user`), to the launchd directory (`~/Library/LaunchAgents`), and a `crontab -` call.

Tests
- [ ] Tests with stub `claude` and `gh` binaries and hand-written records cover each preflight failure (missing record, failed recheck, moved binary, writable binary or directory, wrong owner, no token, `gh` timeout, config-dir mismatch, sandbox `off` without acknowledgement) and the waiting state, asserting the exit code and the outcome record each leaves.
- [ ] A test that a scheduled pass with a running daemon reaches the existing pass body, and that exit 75 and 78 occur only with `--scheduled`.
- [ ] `go vet ./...` and `go test ./...` pass.

Downstream deliverables
- [ ] A scheduled pass, while holding the pass lock and before the pass body runs, renames `~/.niwa/w-<key>/watch.log` to `watch.log.1` (replacing any earlier one) when it is over 1 MiB. Hand-run passes and skipped passes never rotate it. A test covers the rotation, the replace and both non-rotating cases.
- [ ] A scheduled pass gets the same pass body as a hand-run one: a test runs one with `--scheduled` against a fake GitHub listing larger than `watch_max_staged` and checks it stages no more than the cap, under the same `watch_sandbox` resolution.
- [ ] Must deliver: the install record reader, and the `consecutive_failures` and `failing_since` fields kept correct for `failed` and `waiting` passes (required by Issue 3).
- [ ] Must deliver: the install record type and atomic writer, the exported shared value checks for environment capture, and a `--scheduled` flag that the units can run as `niwa watch --once --scheduled` (required by Issue 4).

**Dependencies**: Blocked by <<ISSUE:1>>

**Type**: code

### Issue 3: feat(cli): print a notice after repeated scheduled pass failures

**Repo**: tsukumogami/niwa

**Group**: schedule-linux

**Goal**: Print a one-line notice on stderr from the root pre-run hook when a workspace with an installed watch schedule has three or more consecutive failed watch passes.

**Acceptance Criteria**:

- [ ] `rootPersistentPreRun` calls a new streak check after the `cmd == observeRunCmd` early return, so `niwa observe run` never reads the record or prints the notice.
- [ ] The check resolves the workspace key for the command's workspace root (via `hostdir.WorkspaceKey`) and does nothing when the command runs outside a workspace.
- [ ] The check reads the install record with Issue 2's `watch.LoadScheduleRecord(home, workspaceRoot)` (path `watch.ScheduleRecordPath`) and prints nothing when it answers `watch.ErrNoScheduleRecord`. With no record at all the whole check costs one failed stat and no error output.
- [ ] When an install record exists, the check reads the outcome record with `watch.LoadPassStatus(home, workspaceRoot)` (path `watch.PassStatusPath`; fields `consecutive_failures`, `failing_since`, `error`) and prints exactly one line on stderr when `consecutive_failures` is 3 or more: `niwa: watch has failed <N> passes in a row since <time>: <first error line>`.
- [ ] The line is written to the command's stderr (`cmd.ErrOrStderr()`), never stdout, so `--json` and other stdout output of the command is unchanged.
- [ ] The error text goes through `watch.SanitizeErrorLine`, the one sanitizer Issue 2 settled on, before printing (no second sanitizer); a test feeds an error containing an ESC sequence, a newline and a carriage return and checks that none reach the output.
- [ ] A missing, unreadable, malformed or wrong-version status record prints nothing and never fails the command or changes its exit code. The same holds for the install record.
- [ ] With `consecutive_failures` of 0, 1 or 2 nothing prints; with exactly 3 it prints; with 5 the line says 5.
- [ ] A status record with a streak but no install record prints nothing (a hand-run pass failing in a workspace with no schedule is not announced).
- [ ] Unit test: a third consecutive failed pass (outcome record written by the pass wrapper, install record written directly) makes the next command print the line, and a following `ok` pass makes the command after that print nothing.
- [ ] Unit test: a `waiting` pass after two failures leaves the count at 2 and prints nothing; after a third failure it prints.
- [ ] Unit test: `niwa observe run` prints nothing and does not read the records even with a qualifying streak.
- [ ] Existing tests for `rootPersistentPreRun` and the observer restart check still pass.
- [ ] Must deliver: the exact notice wording above, that it appears only when an install record exists and `consecutive_failures` is 3 or more, and that it clears on the next `ok` pass and is unaffected by `waiting` (required by Issue 5)

**Dependencies**: Blocked by <<ISSUE:2>>

**Type**: code

### Issue 4: feat(watch): add niwa watch schedule with systemd and cron drivers

**Repo**: tsukumogami/niwa

**Group**: schedule-linux

**Goal**: Add `niwa watch schedule install|status|remove` with a driver interface and the systemd and cron drivers, and make `niwa destroy` remove a workspace's schedule first.

**Acceptance Criteria**:

Built on Issue 2 (as landed in `internal/watch`)
- [ ] Install writes its record with `watch.SaveScheduleRecord` into a `watch.ScheduleRecord` (driver as `watch.ScheduleDriver`, binaries as `watch.ScheduleBinary`), and environment capture goes through `watch.CheckScheduleEnv`, `watch.SecretEnvName`, `watch.CheckPathValue`, `watch.CheckEndpointValue`, `watch.CheckNoControl` and `watch.CheckBinary` rather than new checks, so install and the scheduled pass's recheck agree. Every binary entry carries its real path: the `--scheduled` preflight refuses a binary with no entry or no real path.
- [ ] Error text and the lock holder line shown by `status` go through `watch.SanitizeErrorLine`; the lock is taken with `watch.TakePassLock` and a held lock's holder is read with `watch.HolderFromLockError`.
- [ ] `niwa watch schedule` gets a `@critical` Gherkin scenario in `test/functional/features/` (install with the cron driver against a fake crontab, then `status` and `remove`), per the repo's rule for a new user-facing command.

Command surface and install checks
- [ ] `internal/cli/watch_schedule.go` adds `niwa watch schedule install [--every <duration>] [--dry-run] [--allow-uncontained] [--allow-endpoints]`, `status [--json] [<id>]` and `remove [<id>]`, registered under `niwa watch`.
- [ ] The schedule id is `<registry name>-<first 8 hex of the workspace key>`: name lowercased, characters outside `[a-z0-9-]` replaced with `-`, cut to 40 characters, and the root's base name when the root isn't registered.
- [ ] Driver probe: systemd on Linux when `systemctl --user show-environment` succeeds, otherwise cron. On macOS, install prints that the launchd driver isn't available yet, exits non-zero and writes nothing (a test asserts no files and no runner calls beyond the probe).
- [ ] `--every` defaults to 5 minutes and is refused outside 2 minutes to 24 hours. On cron it must also be whole minutes dividing 60 or whole hours dividing 24. The refusal names the nearest valid values.
- [ ] Environment capture resolves `niwa`, `claude`, `gh` and `git` on the current PATH, captures the non-secret allowlist with the earlier phase's value checks (PATH entries others can write dropped, other path-valued variables and endpoint values checked, a proxy URL with a password refused, any name containing TOKEN, KEY, SECRET, PASSWORD or CREDENTIAL excluded), and records each resolved binary's real path, owner and mode.
- [ ] A test plants `GH_TOKEN`, a `*_KEY` variable and a proxy URL carrying a password in the install environment and checks that none of their values appears in the rendered systemd units, the crontab block or the install record.
- [ ] Install refuses, with the fix named, when no GitHub token is reachable without an exported variable (naming `gh auth login`), when `watch_sandbox` resolves to `off` without `--allow-uncontained`, and when a non-default GitHub host or any proxy was captured without `--allow-endpoints`. It prints what it captured. The install record stores whether each acknowledgement flag was given.
- [ ] `--dry-run` prints every file and command and changes nothing (test: no files written, no mutating runner calls).
- [ ] Install writes the install record (0600, atomically, in the 0700 key directory) and no unit file itself. The driver's `load` writes unit files (systemd); on cron the block is written only by `arm`, after the proof.

Driver interface and proof
- [ ] A driver interface with `render`, `load`, `prove`, `arm`, `state`, `unload`. Install calls the first four in order; `state` serves `status`; `unload` serves `remove` and install's rollback. Every scheduler command (`systemctl`, `crontab`, and later `launchctl`) goes through a runner interface that tests replace with a fake.
- [ ] Install notes the time before `load`. Proof accepts only a `watch-status.json` whose `last_start` is at or after that time, waiting up to 90 seconds (the clock and wait are injectable so tests don't sleep).
- [ ] systemd: `load` writes the `.service` (`Type=oneshot`, `WorkingDirectory=`, `ExecStart=<niwa> watch --once --scheduled`, one `Environment=` per captured variable, `SuccessExitStatus=75`, no `TimeoutStartSec` or `RuntimeMaxSec`, no `Restart=`) and `.timer` (`OnBootSec=` and `OnUnitActiveSec=` the interval, `Unit=`, no `Persistent=`) at `~/.config/systemd/user/niwa-watch-<id>.*` with mode 0644, runs `daemon-reload`, and `prove` runs `systemctl --user start --no-block` on the service while the timer is disabled. `arm` runs `enable --now` on the timer only after the verdict.
- [ ] cron: `prove` runs the crontab line's own command under `env -i` with HOME, USER, LOGNAME and SHELL set, in the background, under the same 90-second bound. `arm` writes the block between `# niwa watch schedule <id> begin` and `# niwa watch schedule <id> end`, holding one line that changes into the single-quoted root and runs the single-quoted niwa path with `watch --once --scheduled`, appending output to `~/.niwa/w-<key>/watch.log`. The captured values stay in the install record on cron.
- [ ] Install creates `~/.niwa/w-<key>/watch.log` at mode 0600 (in the 0700 key directory) before arming any driver that appends to it, and the rotation in Issue 2 creates nothing wider; a test checks the mode after install and after a rotation.
- [ ] Outcome handling: `ok` arms and reports what was staged; `waiting` (exit 75) arms and says reviews start once Claude Code is open; `failed` or a preflight exit 78 unloads and deletes everything install wrote, prints the pass's error and exits non-zero; no new record within 90 seconds arms and says the first verdict will show in `status`.
- [ ] Rollback after a failed proof restores the crontab state and removes the unit files, the install record and the record files the id names, and leaves nothing a re-run would trip on (test per driver).
- [ ] Re-install replaces the schedule in place. It takes the pass lock first, disarms first on systemd and cron without stopping a running pass, and releases the lock after the old unit is out and before the proof starts, so the proof pass never skips on its own lock.

Quoting and encoding
- [ ] systemd `Environment=`, `WorkingDirectory=` and `ExecStart=` values are quoted per `systemd.exec`, with `%` written as `%%` and `$` as `$$`. Table tests cover spaces, quotes, backslashes, `%` and `$`.
- [ ] On cron, install refuses a root or niwa path containing `'` or `%`. It refuses any value or path holding a newline, a NUL or another control character, and writes unit comments (root and key) only after that refusal.
- [ ] Golden tests of the rendered systemd units and crontab block (kept under the package's testdata).

Crontab safety
- [ ] Before any crontab rewrite, install and remove run `crontab -l`, refuse unless it succeeded or reported that the user has no crontab, and save what they read to `~/.niwa/w-<key>/crontab.bak` (0600) before writing. A `crontab -l` failure refuses and changes nothing (test with a fake runner returning a non-"no crontab" error).
- [ ] Only the lines between the schedule's own markers are touched. Remove refuses a begin marker with no end marker. Lines outside the block survive byte for byte.

Status
- [ ] `status` inside a workspace shows its schedule (or the one named by id). Outside a workspace it lists every schedule found by scanning `~/.niwa/w-*/` and the niwa-named units, reporting a unit with no record as an orphan. It reads the install record, `driver.state` and `watch-status.json`, and shows both acknowledgement flags. The lock holder line and any error text pass through the sanitizer before `status` shows them, and `--json` escapes them as JSON does.
- [ ] `status --json` prints one object of kind `niwa.watch.schedule.status/v1`. The kind and its fields are added to `internal/clidoc` and to `docs/guides/program-results.md`, and the clidoc page test passes.

Remove and destroy
- [ ] `remove` validates the id against `[a-z0-9-]` (at most 49 characters) and recomputes every path from the id, driver and key, using the record only to find the key. It deletes only regular files confirmed by `lstat` (a test plants a symlink at a unit path and checks it isn't followed or deleted), and deletes the units, `watch-schedule.json`, `watch.log`, `watch.log.1` and `watch-status.json`. It keeps `crontab.bak`. A tampered record naming a path outside niwa's own deletes nothing there.
- [ ] `remove` disarms first without killing a running pass (systemd: `disable --now` on the timer only; cron: delete the block), then takes the pass lock, waiting up to 60 seconds and naming the holder. On timeout it says which pass still runs and that the schedule is disarmed, exits non-zero, and a re-run finishes the job. It runs `daemon-reload` on systemd and never touches staged reviews or their instances.
- [ ] `remove` finds a schedule by id or recorded root after the workspace is gone, and falls back to niwa-named units when no record is left. It works on macOS hosts for records and files it finds.
- [ ] `niwa destroy` of a whole workspace runs the same removal before removing any instance. If removal can't finish (a pass holds the lock after 60 seconds), destroy stops before removing anything else, names the running pass and exits non-zero. Destroying a single instance leaves the schedule alone (tests for both).

Tests and safety
- [ ] No test calls the real `launchctl`, `systemctl` or `crontab`, loads a unit, or writes under the real `~/Library/LaunchAgents`, `~/.config/systemd/user` or `~/.niwa`. Tests use the fake runner, a temp HOME and a fake crontab (a guard in the test setup fails if the real binaries are reached).
- [ ] A functional test installs with the cron driver against a fake crontab and checks `status` and `remove`, following `docs/guides/functional-testing.md`.
- [ ] `go vet ./...` and `go test ./...` pass.

Deliverables for dependents
- [ ] Must deliver: the final flag set, the files written per driver (paths, modes), the log locations (journald for systemd; `~/.niwa/w-<key>/watch.log` for cron), `crontab.bak`, and the exit and refusal behavior, as stable code and `--help` text that the guide can document (required by Issue 5).
- [ ] Must deliver: the exported driver interface, the command runner interface, the install sequence (note time, `load`, `prove`, `arm`, rollback via `unload`) written so a third driver plugs in without changing the sequence, and the macOS refusal isolated in one place that is easy to delete (required by Issue 6).

**Dependencies**: Blocked by <<ISSUE:2>>

**Type**: code

### Issue 5: docs(guides): document watch scheduling

**Repo**: tsukumogami/niwa

**Group**: schedule-linux

**Goal**: Write the user guide `docs/guides/watch-scheduling.md` (a documentation item, no code change) so a developer can turn on scheduled reviews, check them, change the interval and remove them without knowing launchd, systemd or cron.

**Acceptance Criteria**:

- [ ] `docs/guides/watch-scheduling.md` exists and covers `niwa watch schedule install` (including `--every`, `--dry-run`, `--allow-uncontained`, `--allow-endpoints`), `status` (and `--json`, kind `niwa.watch.schedule.status/v1`) and `remove`, matching the flags and output the shipped commands actually have (grep the code before quoting any flag, message or path).
- [ ] The guide states the interval: 5 minutes by default, 2 minutes to 24 hours, and the cron rule (whole minutes dividing 60 or whole hours dividing 24); and how to change it by re-running install with `--every`.
- [ ] The guide says what each driver writes and where its logs go: the systemd user service and timer in `~/.config/systemd/user/` (output to journald, read with `journalctl --user -u niwa-watch-<id>.service`), and the marked crontab block (log at `~/.niwa/w-<key>/watch.log`, rotated to `watch.log.1` past 1 MiB); plus the install record `watch-schedule.json` and the outcome record `watch-status.json` under `~/.niwa/w-<key>/`. Paths and file names match the code.
- [ ] The guide explains the waiting state: with Claude Code not running a scheduled pass prints that it is waiting, exits 75, is not a failure, and reviews start once Claude Code is open; and that install arms the schedule anyway in that case.
- [ ] The guide explains environment capture: what install captures from the shell (non-secret allowlist, resolved `niwa`, `claude`, `gh`, `git`), that credentials are never written to unit files, and when to re-run install (after changing PATH, moving or upgrading the binaries, or changing the captured variables).
- [ ] The guide describes the proof pass at install, the failure notice after three failed passes in a row, and that overlapping passes skip under the per-workspace lock.
- [ ] The guide gives the two evidence checks from the design's "How the evidence is met and checked": (1) install with `--every 2m`, get requested on a pull request, run nothing, and after one interval see a pass with `staged: 1` in `niwa watch schedule status` and the review in the agent view; (2) between intervals, `pgrep -lx niwa` followed by `ps -o args= -p <pid>` shows no niwa process other than `niwa observe run`, and that only when a dispatched session's marker exists.
- [ ] The guide records which drivers those checks last passed on, with host and niwa release, starting with a placeholder that says the systemd and cron checks haven't been run yet; the maintainer fills it in after the release that ships them.
- [ ] The guide describes the in-session routine as a convenience only: it stops when the session ends or goes idle, it is not a supported driver, and it should not be armed while a schedule is installed.
- [ ] The guide leaves a clearly marked place for the macOS (launchd) section that the launchd issue adds, without claiming macOS behavior it has not verified.
- [ ] `docs/guides/watch-reviews.md` points to the new guide where it says passes are run "from whatever scheduler you already use", and `docs/guides/session-watcher.md` gets a pointer where it says what a watch pass does or does not record (grep for the right spot). Both pointers are one or two sentences.
- [ ] `CLAUDE.md` Contributor Guides: the list exists and each entry is a path in backticks, an em dash and a one-paragraph description of what the guide covers. Add an entry for `docs/guides/watch-scheduling.md` in that style (the list is roughly alphabetical by guide, with `watch-reviews.md` not currently listed, so place it by that ordering and follow the same format).
- [ ] Facts the guide states as items 2 to 4 landed them: the notice line's time is RFC3339 UTC and a streak whose record has no `failing_since` prints nothing; `niwa destroy` of a whole workspace removes its schedule after the confirmation and before anything is destroyed, and with no install record it checks only that workspace's systemd unit paths and never runs `crontab`; on systemd `$` is doubled only in `ExecStart=`, since `Environment=` and `WorkingDirectory=` don't expand it; install refuses a binary it can't record with a real path; macOS install is refused until the launchd driver lands.
- [ ] The guide says, where it describes checks, that the scheduled pass's preflight and install share one set of value checks, and names `niwa watch --once --scheduled` as what the units run and its exit codes (75 waiting, 78 preflight failure).
- [ ] No emojis; prose follows the repo writing style. Any `--json` or program-result mention links to `docs/guides/program-results.md`.
- [ ] Every command and path in a code block is checked against the implementation; nothing documented is aspirational.
- [ ] Must deliver: a guide with a stable section structure (install, status, interval, remove, drivers and logs, waiting, environment, evidence checks, routine) that the launchd issue can extend with a macOS section and a dogfood record naming the macOS version it last passed on (required by Issue 6).
- [ ] CI passes.

**Dependencies**: Blocked by <<ISSUE:3>>, <<ISSUE:4>>

**Type**: docs

### Issue 6: feat(watch): add the launchd driver for macOS scheduling

**Repo**: tsukumogami/niwa

**Group**: launchd

**Goal**: Add the launchd driver so `niwa watch schedule install` works on macOS, remove the macOS install refusal Issue 4 added, and document the macOS behavior and its dogfood check in the guide.

**Acceptance Criteria**:

- [ ] A launchd implementation of the `scheduler.Driver` interface (`internal/watch/scheduler`) exists; `Probe` returns it for `darwin` and `ForRecord` returns it for `watch.DriverLaunchd`. `ErrLaunchdNotAvailable`, the `darwin` refusal case in `Probe`, its test in `render_test.go`, and the "a launchd record before that driver lands" fallback comment in `removeOne` are removed or reworded to match.
- [ ] The `Driver.Load` doc comment no longer says Load never arms: on launchd, `bootstrap` with `RunAtLoad` starts the proof pass and the agent's own interval, so the comment says what each driver's Load does.
- [ ] Driver-specific knowledge outside the drivers moves behind them, so a fourth driver would not touch the CLI: `FindUnits` (`scheduler/find.go`) also lists `dev.niwa.watch.<id>.plist` files in `~/Library/LaunchAgents` (valid ids only, one entry per id); `status`'s log line comes from the driver (for example a `LogHint(spec)` method or the rendered `LogHint`) instead of the `journalctl`-versus-`LogPath` switch in `watch_schedule.go`, and shows `watch.log` for launchd; and `niwa destroy`'s no-record probe in `removeWorkspaceSchedule` also checks this workspace's plist path, so a launchd agent left without a record is removed. Tests cover each through a temp home and the fake runner.
- [ ] `removeWorkspaceSchedule` no longer returns silently when the home directory can't be resolved: it prints one line on stderr saying the schedule removal was skipped and why, and destroy carries on.
- [ ] `render` produces the plist with the label `dev.niwa.watch.<id>`, `ProgramArguments` = `<niwa> watch --once --scheduled`, `WorkingDirectory` = the root, `StartInterval` in seconds, `RunAtLoad` true, `EnvironmentVariables` from the captured allowlist, and `StandardOutPath`/`StandardErrorPath` = `~/.niwa/w-<key>/watch.log`, plus a comment naming the root and key. The plist has no `KeepAlive` key.
- [ ] Install creates `watch.log` at mode 0600 before `bootstrap`, so launchd's `StandardOutPath` opens an existing private file; a fake-runner test checks the file and its mode exist before the `bootstrap` call.
- [ ] The plist is written 0644 into `~/Library/LaunchAgents`, and values placed in it (paths, environment values) are XML-escaped.
- [ ] A golden plist test renders into a temp directory through the fake runner and compares against a checked-in golden file; it also asserts the absence of `KeepAlive`.
- [ ] `load` writes the plist and runs `launchctl bootstrap gui/<uid>` through the runner; no test calls the real `launchctl` or writes under the real `~/Library/LaunchAgents` or `~/.niwa`.
- [ ] The proof time is noted before `load` is called, and `prove` on launchd does not start a pass: it only waits up to 90 seconds for a `watch-status.json` with `last_start` at or after the noted time, so a record an earlier pass left behind never counts. A test with a stale record shows it is ignored.
- [ ] `arm` on launchd does nothing and issues no runner command.
- [ ] Re-running install on a loaded agent takes the pass lock, runs `bootout`, releases the lock, then runs `bootstrap` (which starts the proof pass through `RunAtLoad`), so the proof pass never skips on install's own lock; a fake-runner test checks that order and that a held lock is waited on rather than bypassed.
- [ ] The proof outcomes behave as designed on launchd: `ok` and `waiting` leave the agent loaded; `failed` or a preflight exit 78 runs `unload` (`bootout`) and deletes the plist and the other files install wrote, and exits non-zero; no new record within 90 seconds leaves the agent loaded and says the first verdict will show in `status`.
- [ ] `state` reports the agent's load state for `status`, and `unload` serves `remove`: remove takes the pass lock first and boots the agent out only while holding it, then deletes the plist at a path recomputed from the id (checked against `[a-z0-9-]`, at most 49 characters) and only after `lstat` shows a regular file.
- [ ] `install --dry-run` on macOS prints the plist path, the rendered plist and the `launchctl` commands, and changes nothing.
- [ ] `docs/guides/watch-scheduling.md` gains a macOS section covering: what the driver writes and where, `watch.log` and `watch.log.1` as the log location, that it runs while the developer is logged in, that missed firings fold into one on wake, that a pass starts at load, and the dogfood check to run on a macOS host once the driver is released (install with `--every 2m`, get requested on a pull request, run nothing, confirm `status` shows a pass with `staged: 1` that started after the request, confirm `pgrep -lx niwa` shows at most `niwa observe run`, then `remove`). The section records the macOS version the check last passed on, with a placeholder stating it hasn't been run yet until a macOS host does it.
- [ ] `go vet ./...` and `go test ./...` pass.

**Dependencies**: Blocked by <<ISSUE:4>>, <<ISSUE:5>>

**Type**: code

## Dependency Graph

```mermaid
graph TD
    subgraph pass-lock
        I1["Issue 1: pass lock and outcome record"]
    end
    subgraph schedule-linux
        I2["Issue 2: install record and --scheduled preflight"]
        I3["Issue 3: failure notice"]
        I4["Issue 4: schedule command, systemd and cron"]
        I5["Issue 5: watch scheduling guide"]
    end
    subgraph launchd
        I6["Issue 6: launchd driver"]
    end

    I1 --> I2
    I2 --> I3
    I2 --> I4
    I3 --> I5
    I4 --> I5
    I4 --> I6
    I5 --> I6

    classDef done fill:#c8e6c9
    classDef ready fill:#bbdefb
    classDef blocked fill:#fff9c4
    classDef needsDesign fill:#e1bee7
    classDef needsPrd fill:#b3e5fc
    classDef needsSpike fill:#ffcdd2
    classDef needsDecision fill:#d1c4e9
    classDef tracksDesign fill:#FFE0B2,stroke:#F57C00,color:#000
    classDef tracksPlan fill:#FFE0B2,stroke:#F57C00,color:#000

    class I1 ready
    class I2,I3,I4,I5,I6 blocked
```

**Legend**: Green = done, Blue = ready, Yellow = blocked, Purple = needsDesign, Light blue = needsPrd, Red = needsSpike, Indigo = needsDecision, Orange = tracksDesign/tracksPlan

## Implementation Sequence

**Critical path**: Issue 1 -> Issue 2 -> Issue 4 -> Issue 5 -> Issue 6 (5 issues).

**Merge order**: `pass-lock`, then `schedule-linux`, then `launchd`. No manual gate sits between them.

**Parallelization**: after Issue 2, Issues 3 and 4 can be worked at the same time; Issue 3 touches the root pre-run hook and reads the records, while Issue 4 adds the schedule command, the drivers and the `niwa destroy` removal.

**Recommended order**: 1, 2, 4, 3, 5, 6. Issue 4 is the larger piece and on the critical path, so it starts as soon as Issue 2 is done.
