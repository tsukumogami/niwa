---
schema: design/v1
status: Draft
problem: |
  `niwa watch --once` stages a review session for each pull request where the
  developer is the directly requested reviewer, but only when someone runs it.
  A developer who wants reviews picked up while they work has to remember to
  run it, or leave a loop running in a terminal, which is the resident process
  niwa has said it won't keep. niwa has no documented way to run the pass on a
  schedule, and nothing says what a pass started by a timer finds in its
  environment (PATH, HOME, GitHub and Claude credentials) or what happens when
  passes are missed, overlap or fail.
---

# DESIGN: Watch scheduling

## Status

Draft

## Context and Problem Statement

`niwa watch --once` is a single-shot verb. One pass polls GitHub for open pull
requests where the developer is the directly requested reviewer, intersects
them with the repos in the workspace, prunes staged records whose sessions are
gone or stale, and stages a review session (a background Claude Code session
under the developer's real HOME and daemon, contained by `watch_sandbox`) for
each pull request that needs one, up to the `watch_max_staged` cap. It then
exits. The pass must run from inside a workspace: it classifies its working
directory and refuses when there's no workspace root above it.

Nothing runs that pass unless the developer does. The value of the watcher is
that a review is drafted and waiting by the time the developer looks, and that
only holds if the pass runs without them. Today the options are running it by
hand or wrapping it in a shell loop, and the loop is a resident process that
niwa has deliberately avoided: `watch --once` was built as a stateless verb so
that a scheduler could drive it.

There is one resident niwa process on a host already: the session watcher,
`niwa observe run` (see `docs/guides/session-watcher.md`). It records sessions
`niwa dispatch` started and exits when none are left. Review sessions that
`niwa watch` stages carry no dispatch marker, so the observer neither records
nor wakes them, and it doesn't stage reviews. Every niwa command, `watch --once`
included, starts the observer when a marker exists and no observer holds its
lock. That restart is the only way a pass touches the observer.

What's missing is the piece that runs `watch --once` on an interval, and the
specification of everything around it: which scheduler drives it on macOS and
on Linux, how the developer installs, inspects and removes it, how often it
runs, what a pass started by a timer finds in its environment (a timer doesn't
inherit the developer's shell PATH, exported `GITHUB_TOKEN`, or D-Bus session),
and what happens when the host sleeps through an interval, when two passes
would overlap, and when a pass fails.

### Scope

In scope:

- The driver that runs `niwa watch --once` on an interval, on macOS and Linux.
- How scheduling is installed, inspected and removed, and how the interval is
  set.
- The environment a scheduled pass runs in and how it finds the binaries and
  credentials it needs.
- Missed intervals, sleep, overlapping passes and failed passes.
- How a scheduled pass relates to the observer.
- What a harness-scheduled routine would be, as a convenience alongside the
  default.

Out of scope:

- What a watch pass does: selection, staging, continuation, the freshness
  check, the staged cap, and containment (`watch_sandbox`) are unchanged.
- The lineage, grant and level of the review launch.
- Native Windows. The watch sandbox supports Linux, macOS and WSL2, and this
  design covers the schedulers of the first two. WSL2 is treated as Linux,
  with the caveat Solution Architecture gives.
- Notifying the developer when a review is staged, or curating the staged
  inbox.

## Decision Drivers

- **No new resident process.** Between intervals, the only niwa process on the
  host may be the observer. Whatever drives the pass must hold nothing open
  between passes.
- **Local first.** The pass reads local workspaces and starts local sessions
  under the developer's own Claude daemon, so the driver has to run on the
  developer's machine, as the developer, without a network service in the loop.
- **Containment unchanged.** A scheduled pass must refuse, contain and cap
  exactly as a hand-run pass does: `watch_sandbox`, `watch_max_staged` and the
  host-side check `niwa watch open` runs apply as they are.
- **The environment is the hard part.** A pass started by launchd, systemd or
  cron gets a minimal environment. The pass needs `claude`, `gh` and `git` on
  PATH, a GitHub token, and the developer's real HOME and Claude
  configuration, and it has to reach the same Claude daemon the developer's
  agent view talks to. Getting this wrong fails silently, every interval.
- **Inspectable and removable.** A developer must be able to see that
  scheduling is on, when it last ran and how that went, and take it out
  completely, without knowing launchd or systemd.
- **Level-triggered passes.** Each pass reads the current set of review
  requests, so a missed interval loses nothing: the next pass sees the same
  requests. Catch-up and exactly-once delivery aren't needed.
- **Credentials never land in unit files.** Unit files and crontabs are plain
  text in the developer's home; a token written there outlives its rotation
  and leaks into backups.

## Considered Options

### Decision 1: What drives the pass

Something has to start `niwa watch --once` on an interval, on the developer's
machine, as the developer, and hold nothing niwa-owned open in between. The
review session the pass stages has to land under the developer's real HOME and
Claude daemon, or it never shows up in their agent view and can't refresh its
subscription credentials (see Decision 3 of
`docs/designs/current/DESIGN-niwa-watch-once-pr-review.md`). Because a pass is
level-triggered, catch-up doesn't matter; what separates the candidates is
whether they overlap, what environment they start in, how they treat sleep,
whether a developer can see them working, and whether they exist on the host.

The session watcher's design rejected a launchd or systemd unit for the
observer, but that rejection rested on a requirement that the observer install
nothing, and on a unit outliving the sessions it serves. Scheduling here is
something the developer opts into, and the unit lives exactly as long as they
want it, so that precedent doesn't carry over.

Key assumptions:

- A launchd agent loaded in the developer's `gui/<uid>` domain can read the
  login Keychain items `gh` and Claude Code use while the developer is logged
  in. If not, macOS developers need `gh auth login --insecure-storage`; the
  driver choice stands because cron is worse on this point.
- Most Linux and WSL2 hosts the watcher targets run a systemd user manager. If
  not, more developers land on the cron fallback, which still works.

#### Chosen: The OS's own per-user scheduler, cron as the Linux fallback

On macOS the driver is a launchd user agent: a plist in `~/Library/LaunchAgents`
with `StartInterval`, `WorkingDirectory` set to the workspace root, loaded into
`gui/<uid>`. launchd won't start a job that's still running, folds firings
missed during sleep into one on wake, and runs the job inside the developer's
login session, where the Keychain is reachable. macOS gets no fallback, since
launchd is always there.

On Linux, WSL2 included, the driver is a systemd user service and timer in
`~/.config/systemd/user/`, firing on `OnBootSec` and `OnUnitActiveSec`, with
`WorkingDirectory=` set to the workspace root. The timer won't start the
service while a pass is still active, the user manager provides the D-Bus
session bus a keyring-backed `gh` needs, output lands in journald, and
`systemctl --user list-timers` shows the last and next run. No `Persistent=`
and no linger: the timer runs while the developer has a session, which is when
their agent view is in use.

Where `systemctl --user` isn't usable (WSL2 without systemd, minimal hosts,
containers), the fallback is a crontab entry. It has no overlap protection and a
bare environment, so it leans on the pass lock (Decision 4) and the captured
environment (Decision 3).

A harness-scheduled routine is a convenience, not a driver niwa supports as
the way to get scheduled reviews: an in-session Claude Code task fires only
while that Claude session lives. Decision Outcome names what shirabe would
ship for it.

#### Alternatives Considered

**cron on both systems**: one crontab line everywhere. Rejected because it
doesn't prevent overlap, starts with no D-Bus session on Linux, runs outside the
login session on macOS (unreliable Keychain access, Full Disk Access prompts on
recent releases), and leaves the developer little to inspect. Kept only as the
Linux fallback.

**A harness-scheduled routine as the default**: a Claude Code scheduled task,
or a routine run in the cloud, runs the pass. Rejected because an in-session
task fires only while a Claude session is running, stops about an hour after
the session goes idle and expires after seven days, so a developer who runs
nothing gets no review. A cloud routine can't reach the local workspaces or the
local daemon at all.

**A niwa-owned loop**: `niwa watch` sleeping between passes, or a niwa ticker
process. Rejected because it is the new resident niwa process the design
exists to avoid.

**systemd on Linux, cron on macOS**: one familiar crontab habit on the Mac.
Rejected because it brings cron's macOS problems when launchd is native and
always present.

### Decision 2: Installing, inspecting, re-timing and removing a schedule

The developer has to be able to turn scheduling on, see that it's working, and
take it out completely without knowing launchd or systemd. The schedule is one
developer's choice on one host for one workspace, since the pass runs with a
workspace root as its working directory.

Key assumptions:

- `systemctl --user start` on a oneshot service whose timer isn't enabled runs
  it with the unit's own `Environment=` and `WorkingDirectory=`, and launchd
  accepts an XML comment in a plist. Both are standard; neither was exercised
  on a host for this design.

#### Chosen: A `niwa watch schedule` command group; the unit runs the ordinary scheduled pass

`niwa watch schedule install [--every <duration>] [--dry-run] [--force]` runs
inside a workspace. It writes the unit for the host's driver, records what it
wrote in `~/.niwa/w-<key>/watch-schedule.json` (the workspace's existing host
directory under `internal/hostdir`), and proves the setup by running the first
real pass through the scheduler before it arms the timer. The unit runs
`<niwa> watch --once --scheduled` with the workspace root as its working
directory: the same line a developer can type in the root, so scheduled and
hand-run passes are the same pass and "run it yourself" is the obvious first
debugging step.

The interval is `--every`, 5 minutes by default, between 2 minutes and 24
hours. Under cron it must be a whole number of minutes that divides 60 or of
hours that divides 24. Re-running install with a new value changes it and
refreshes the captured environment. The value lives in the install record and
the unit, not in workspace or global config.

`niwa watch schedule status [--json] [<id>]` reads the install record, the
scheduler's own load state and the pass's outcome record (Decision 4), and
flags what's wrong: a missing niwa binary, a missing workspace root, a unit
that isn't loaded, no pass within three intervals, a failure streak, a pass
blocked behind a hung one, or a pass waiting for a Claude daemon.
`niwa watch schedule remove [<id>]` disarms and deletes everything install
wrote, works by id after the workspace is gone, and leaves staged reviews
alone. `niwa destroy` of a whole workspace runs the same removal first.

#### Alternatives Considered

**Documented manual steps**: the guide prints a plist, a pair of systemd units
and a crontab line for the developer to adapt. Rejected because it needs the
launchd and systemd knowledge the developer shouldn't need, a version-pinned
binary path goes stale on upgrade, there's no uniform last-run answer (none on
cron), and cleanup after a destroyed workspace falls to the developer. Its
useful part survives as `install --dry-run`.

**Config that `niwa apply` renders** (a `workspace.toml` key, or a `[global]`
key): rejected because workspace config is shared by everyone who uses the
workspace, so a key there would install timers on every collaborator's apply,
and a unit already loaded by the OS doesn't change when a key does, so the key
and the real interval drift apart until install runs again.

**A hidden `tick` verb with its own record tree**: the unit calls
`niwa watch schedule tick <id>`, which writes `~/.niwa/schedule/<id>.last.json`.
Rejected once the pass lock and outcome record moved into every
`watch --once` (Decision 4): a second verb for the same pass adds nothing, and a
separate tree splits one workspace's files across two places.

**A preflight-only proof run before arming**: rejected because it adds a mode
to the pass, runs the environment twice, and with `systemd-run` and copied
variables proves an imitation of the unit rather than the unit.

### Decision 3: The environment a scheduled pass runs in

launchd gives an agent `PATH=/usr/bin:/bin:/usr/sbin:/sbin` and HOME. A systemd
user service gets the user manager's environment, a short distribution PATH on
a headless boot. cron gets `PATH=/usr/bin:/bin`, HOME, `SHELL=/bin/sh` and no
D-Bus. The pass needs `claude`, `gh` and `git` on PATH, and on Linux the
sandbox helpers `niwa setup-sandbox` provides. It needs the same
`CLAUDE_CONFIG_DIR` and `XDG_CONFIG_HOME` as the developer's terminals, because
trust seeding, session-id capture, liveness and niwa's own config lookup read
them, and a mismatch fails quietly. Its GitHub token comes from `GITHUB_TOKEN`,
`GH_TOKEN` or `gh auth token`.

One finding shaped the answer. On Claude Code 2.1.339 a `claude --bg` client
hands the session to the developer's Claude daemon, which runs it in a process
the daemon started; the review session's environment comes from the daemon plus
the settings document niwa passes, not from the pass. The daemon runs on
demand: if none is running, `claude --bg` starts one, and that daemon would
carry the timer's environment into every session the developer opens until it
exits.

Key assumptions:

- A pass reaches the developer's running daemon when HOME and
  `CLAUDE_CONFIG_DIR` match theirs. On Linux the daemon's socket sits under
  `/tmp/cc-daemon-<uid>/`, not `XDG_RUNTIME_DIR`. The macOS socket location
  wasn't confirmed. If a pass can't see the daemon, it reports waiting rather
  than staging.
- `claude daemon status` reports whether a daemon is running without starting
  one. It is a documented subcommand in Claude Code 2.1.339.
- The review session's environment comes from the daemon. This was observed on
  one host, not proven; nothing in this design depends on it holding.

#### Chosen: A non-secret environment captured at install, a preflight on every scheduled pass, and no daemon started by a scheduled pass

Install resolves `niwa` on the developer's current PATH and writes that path
into the unit. For a tsuku install that is the wrapper that puts the sandbox
helpers on PATH, never `os.Executable()`, which would lose them and go stale
on the next upgrade. Install also writes a fixed allowlist of non-secret
variables captured from the developer's shell:

- `PATH`, with relative entries and entries inside the workspace dropped, and
  the directories of the resolved `niwa`, `claude`, `gh` and `git` guaranteed
  present;
- when set: `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_TMPDIR`, `XDG_CONFIG_HOME`,
  `XDG_STATE_HOME`, `NIWA_GITHUB_API_URL`, `GH_HOST`, `GH_CONFIG_DIR`,
  `SSL_CERT_FILE`, `SSL_CERT_DIR`, `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` and
  `LANG`.

No variable whose name contains `TOKEN`, `KEY`, `SECRET`, `PASSWORD` or
`CREDENTIAL` is captured, and no value is read from a credential store. The
values go in the plist's `EnvironmentVariables`, in `Environment=` lines of the
service unit, or, for cron, in a non-secret env file (mode 0600) beside the
install record that the crontab line sources.

`--scheduled` adds a preflight that runs before the GitHub poll and names the
first thing missing on stderr: the captured binaries resolve (a probe of
well-known directories is used only to say where a moved binary went), a token
is reachable, with `gh`'s own reason when `gh auth token` fails, the effective
`CLAUDE_CONFIG_DIR` matches the captured one, and the sandbox check passes as
it does today. The preflight runs after the pass lock (Decision 4) is taken,
and its `gh auth token` call has a 20-second timeout, so a keyring prompt
nobody can see fails with a named reason instead of hanging the pass. A
misconfiguration exits 78. The preflight reports `gh`'s error itself; the
token resolution a hand-run pass uses is unchanged. On Linux, the pass sets
`XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` to the user's runtime
directory and bus when they're unset and the socket exists, so a
keyring-backed `gh` works from cron while the keyring is unlocked.

A scheduled pass never starts a Claude daemon. Before staging it runs
`claude daemon status`; when reviews are pending and no daemon is running, it
stages nothing, prints one line saying how many requests wait and that opening
Claude Code lets them through, records the waiting state, and exits 75. After
24 hours of waiting with reviews pending it exits 78 instead, so the wait
shows as a failure. A hand-run pass is unchanged and may start a daemon as it
does today, since it runs in the developer's own shell environment.

A developer who keeps their token only in an exported `GITHUB_TOKEN` gets a
refusal at install naming the fix: run `gh auth login` once. The token is
never captured.

#### Alternatives Considered

**Run the pass through the developer's login shell** (`$SHELL -l -c ...`):
rejected because login shells skip `.zshrc` and `.bashrc`, where version
managers and PATH lines often live, launchd can't time out a hung profile, and
every secret a profile exports would reach every pass.

**A session-wide OS environment** (`environment.d`, `launchctl config user
path`): rejected because the macOS half needs sudo, applies to every user and
takes effect after a reboot; on Linux desktop sessions overwrite the manager
environment after login, the change reaches every user unit, and it outlives
uninstall.

**Discovery at pass time** (the unit holds only the niwa path and the pass
probes well-known directories): rejected because `CLAUDE_CONFIG_DIR`, the API
URL and proxy and CA settings can't be discovered, and probing can pick a
different `claude` from the one running the developer's daemon. Its two useful
pieces are kept: setting the session bus when it's unset, and probing to
diagnose.

### Decision 4: Missed intervals, overlapping passes and failed passes

A pass reads the current review requests, so a missed interval costs nothing.
launchd and systemd already refuse to start a pass while the last one runs, and
cron doesn't. None of them can see a pass they didn't start. `runWatchOnce`
holds no pass-wide lock today, so two passes in the same workspace read the
same handled-set and staged records: both can decide to stage the same new
pull request, both read the staged count before either stages and together
can pass `watch_max_staged`, and `watch.AppendHandled`'s read-modify-write can
lose one pass's entry. Two hand-run passes can already do this. A schedule turns
it from rare into routine.

Failures that repeat every interval (bad config, `watch_sandbox = "required"`
with no sandbox, `claude` missing, a GitHub login failure) all return before
any instance is provisioned and leave nothing behind, but under a scheduler the
exit status lands in a log nobody reads.

Key assumptions:

- systemd monotonic timers don't elapse during suspend and fire at most once
  after wake, and launchd folds missed `StartInterval` firings into one. If
  not, an extra pass runs on wake, which is harmless behind the lock.
- No command other than `watch --once` needs the new lock. `watch open`,
  destroy, reap and the staged-record prune keep the per-instance lock they
  take today.

#### Chosen: A per-workspace pass lock taken by every `watch --once`, an outcome record, and a failure notice

Right after the workspace root is resolved and before the GitHub poll, every
`niwa watch --once`, scheduled or hand-run, takes `filelock.TryFileLock` on
`~/.niwa/locks/w-<hex>.lock`, where the hex is the one `hostdir.WorkspaceKey`
gives the root. It holds the lock until the command returns. When the lock is
held, the pass prints one line naming the holder, does nothing else, and exits
0 as `skipped`. When the holder has run for more than two intervals (one hour
with no schedule), the line is a warning on stderr and the skip is recorded as
`blocked`. The lock sits in `~/.niwa/locks`, outside the workspace's `.niwa/`,
for the reason the instance lock does: a config refresh replaces `.niwa/` and
would give a held lock a new inode. The primitive closes the descriptor on
exec, so neither the review session nor an observer the pass restarts inherits
it, and the kernel releases it when a pass dies.

With the lock taken, the pass body runs exactly as it does today: the same
reads, decisions and writes in the same order. Selection, staging,
continuation, the freshness check, the cap and containment are untouched. The
lock is an admission check at the command's entry, like the existing refusal
outside a workspace, following the rule niwa's instance lock already sets:
locks are taken at command level, never inside the seams that act. Its one
observable effect is that two passes in a workspace no longer double-stage a
pull request or overrun the cap, which was never intended behavior.

After every pass the command writes `~/.niwa/w-<key>/watch-status.json`
atomically under the lock: start and end times, the outcome (`ok`, `failed`,
`skipped`, `blocked` or `waiting`), the error's first line, consecutive
failures, when the streak began, and how many reviews were staged and deferred
under the launch floor. Exit codes are unchanged: 1 for a failed pass, 0 for
one that completed, was capped or floor-deferred, or was skipped; the
scheduled-only 75 and 78 come from Decision 3. Once a workspace has failed
three scheduled passes in a row, any niwa command run inside it prints one line
on stderr from the root pre-run hook naming the streak and the error. It never
fails the command. There's no backoff: every repeating failure happens before
any instance exists, costs a call or two, and the interval spaces the retries.

Units set no kill timeout. watch installs no signal handler, so a kill skips
the rollback a failed stage runs, which would leave a provisioned instance with
no record. A hung pass shows as `blocked` and the developer stops it by hand.

#### Alternatives Considered

**Scheduler-only protection, `flock(1)` on the cron line**: rejected because it
leaves a scheduled pass overlapping a hand-run one, and two hand-run passes,
uncovered, and failures stay in logs.

**A lock held only by the scheduled entry point**: rejected because the
hand-run half of the overlap stays unlocked.

**A waiting lock**: rejected because a level-triggered pass that waits only
repeats what the holder just did, and waiting passes pile up behind a hung one.

## Decision Outcome

A developer turns on scheduled reviews by running
`niwa watch schedule install` in a workspace. On macOS that writes and loads a
launchd agent; on Linux a systemd user service and timer, or a crontab block
where `systemctl --user` isn't usable. Each runs
`<niwa> watch --once --scheduled` in the workspace root every five minutes by
default, under a small non-secret environment captured from the developer's
shell at install. Install proves the setup by running the first pass through
the scheduler before it arms the timer, so a broken PATH or an unreachable
token fails at install instead of every interval afterwards. Between passes
nothing niwa-owned runs except the observer, which the pass may restart like
any niwa command and which never stages a review.

Every `watch --once` now takes a per-workspace lock at entry and skips when
another pass holds it, which also closes a double-staging race two hand-run
passes already have. After each pass it writes an outcome record, and three
failures in a row surface as a one-line notice on the developer's next niwa
command in that workspace. A scheduled pass adds a preflight that names what's
missing, and it never starts a Claude daemon: with none running, it leaves the
requests for the next pass and says so. Missed intervals and sleep need
nothing, because each pass reads the current requests.

What a pass does once it holds the lock is unchanged. It selects the same pull
requests, stages through the same contained launch under `watch_sandbox`,
counts against the same `watch_max_staged`, and the review it stages is opened
through the same host-side check in `niwa watch open`.

For a developer who'd rather drive the pass from Claude Code, shirabe would
ship a convenience routine in a later shirabe change: one skill that, run from
a workspace root inside a Claude Code session, arms a recurring in-session task
running `niwa watch --once` at the same five-minute default. It would refuse
when `niwa watch schedule status --json` shows a schedule for that workspace,
since the lock would only skip its passes, and it would say plainly that the
task stops when the session ends or goes idle. This design leaves its
implementation to that change.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
