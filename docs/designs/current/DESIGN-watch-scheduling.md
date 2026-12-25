---
schema: design/v1
status: Current
absorbed:
  - docs/briefs/BRIEF-watch-scheduling.md
  - docs/prds/PRD-watch-scheduling.md
problem: |
  `niwa watch --once` stages a review session for each pull request where the
  developer is the directly requested reviewer, but only when someone runs it.
  A developer who wants reviews picked up while they work has to remember to
  run it, or leave a loop running in a terminal, which is the resident process
  niwa has said it won't keep. niwa has no documented way to run the pass on a
  schedule, and nothing says what a pass started by a timer finds in its
  environment (PATH, HOME, GitHub and Claude credentials) or what happens when
  passes are missed, overlap or fail.
decision: |
  A local OS timer is the default driver: a launchd agent on macOS, a systemd
  user service and timer on Linux and WSL2, and a marked crontab block where
  `systemctl --user` isn't usable. A new `niwa watch schedule install|status|remove`
  group writes, inspects and removes one unit per workspace, every five
  minutes by default (`--every`, 2 minutes to 24 hours), proving the setup
  with a first real pass before the interval counts. The unit runs the
  ordinary `niwa watch --once --scheduled` in the workspace root under a
  checked, non-secret environment captured at install; `--scheduled` adds a
  preflight and never starts a Claude daemon. Every `watch --once`, hand-run
  or scheduled, takes a per-workspace lock and skips with exit 0 when another
  pass holds it, and writes an outcome record that drives `status` and a
  failure notice. A shirabe routine arming an in-session recurring task is
  named as a convenience, left to a later shirabe change.
rationale: |
  The OS timer runs with no niwa process between passes, survives the
  terminal and the agent session, and handles missed intervals, sleep and
  overlap with mechanisms the OS already has, which a harness routine can't:
  it stops with its session. A command group rather than documented steps or
  config keeps the launchd and systemd knowledge out of the developer's hands
  and gives one place to inspect and clean up. Running the ordinary pass keeps
  containment, the cap and the freshness check exactly as they are. The lock
  sits in every pass because a timer firing during a hand-run pass is the
  normal case, and exiting rather than waiting is right for a level-triggered
  pass. Capturing a checked environment, reading the token at pass time and
  leaving the daemon to the developer keep credentials out of unit files.
---

# DESIGN: Watch scheduling

## Status

Current

Absorbed [BRIEF-watch-scheduling](docs/briefs/BRIEF-watch-scheduling.md); carried in Absorbed Brief.

Absorbed [PRD-watch-scheduling](docs/prds/PRD-watch-scheduling.md); carried in Absorbed PRD.

## Absorbed Brief

This topic never had a brief of its own. It follows on from
`docs/prds/PRD-niwa-watch-once-pr-review.md`, which shipped `niwa watch --once`
as a stateless verb so that a scheduler could drive it, and left the scheduler
out.

The problem is that a review is only drafted and waiting when someone
remembers to run the pass. The developer who asked to be reviewed on a pull
request is the one affected: either they run `niwa watch --once` by hand, or
they leave a shell loop running, which is the resident process niwa has said
it won't keep. The outcome they should get is reviews staged on an interval
with nothing of niwa's running between passes but the session watcher, and a
schedule they can see, trust and take out without learning launchd or
systemd.

Out of scope from the start: what a pass selects and stages, how a review
session is contained, the lineage and grant of the review launch, native
Windows, and notifying the developer when a review is staged.

## Absorbed PRD

The topic's requirements are these, and the design below settles how each is
met:

- `niwa watch schedule install` sets up an OS timer (a launchd agent on macOS,
  a systemd user timer on Linux, a marked crontab block where systemd isn't
  usable) that runs the pass at `--every`, 5 minutes by default; `status`
  shows whether it is on, when it last ran and how that went; `remove` takes
  it out completely, and `niwa destroy` does the same for the workspace.
- A scheduled pass refuses, contains and caps exactly as a hand-run pass does.
- No credential is written into a unit file or crontab.
- Two passes in one workspace never run at once; the second one skips.
- A scheduled pass whose environment is broken exits without staging and
  says why in the outcome record, and repeated failures reach the developer
  as a notice the next time they run niwa in that workspace.
- A missed interval loses nothing, because the next pass reads the current
  review requests.

Done means each of those is shown by a test that drives the scheduler through
a fake runner, plus a dogfood check on each platform recorded in the guide
after release.

## Context and Problem Statement

`niwa watch --once` is a single-shot verb, specified in
`docs/prds/PRD-niwa-watch-once-pr-review.md`. One pass polls GitHub for open pull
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
  check, the staged cap, and containment (`watch_sandbox`) are unchanged. The
  one change every `watch --once` sees is the entry guard in Decision 4 (a
  per-workspace lock and an outcome record), which sits in front of the pass
  and changes none of those.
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

`niwa watch schedule install [--every <duration>] [--dry-run] [--allow-uncontained] [--allow-endpoints]` runs
inside a workspace. It records the schedule in
`~/.niwa/w-<key>/watch-schedule.json` (the workspace's existing host
directory under `internal/hostdir`; `w-<key>` throughout this document is the
value `hostdir.WorkspaceKey` returns, which already starts with `w-`), writes
and loads the unit for the host's driver, and proves the setup by running a first real pass in the environment the unit
gives it before the interval starts counting. The unit runs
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
`CREDENTIAL` is captured, and no value is read from a credential store. Every
path-valued entry gets the same check as PATH's entries, and endpoint values
are checked before capture (Security Considerations). Install prints the
captured names and values before it writes anything. The values go in the
plist's `EnvironmentVariables`, in `Environment=` lines of the service unit,
or, for cron, in the install record, which the pass reads and applies itself
at startup: no shell ever sources a captured value.

`--scheduled` adds a preflight that runs before the GitHub poll and names the
first thing missing on stderr: the captured binaries resolve (a probe of
well-known directories is used only to say where a moved binary went), a token
is reachable, with `gh`'s own reason when `gh auth token` fails, the effective
`CLAUDE_CONFIG_DIR` matches the captured one, the resolved binaries are still owned by the developer or root and aren't writable by another user (the rule the path-valued variables get, under Security Considerations), `watch_sandbox` isn't `off` unless the record carries the `--allow-uncontained` acknowledgement, and the sandbox check passes as
it does today. The preflight runs after the pass lock (Decision 4) is taken,
and its `gh auth token` call has a 20-second timeout, so a keyring prompt
nobody can see fails with a named reason instead of hanging the pass. A
misconfiguration exits 78. The preflight reports `gh`'s error itself; the
token resolution a hand-run pass uses is unchanged here, and its habit of
dropping `gh`'s error is tracked separately in #733. On Linux, when
`XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` are unset and the socket
exists, the preflight sets them to the user's runtime directory and bus in the
environment of its own `gh auth token` call only, so a keyring-backed `gh`
works from cron while the keyring is unlocked. The pass's own environment, and
so the review launch, never gains them.

A scheduled pass never starts a Claude daemon. The last preflight step runs
`claude daemon status`; when no daemon is running, the pass stops there,
before polling GitHub. It prints one line saying it is waiting for Claude Code
to be running, records the waiting state with when it began, and exits 75,
which the systemd unit treats as success. The requests stay on GitHub for the
next pass. Waiting never counts as a failure, since a developer who closed
Claude Code for the weekend hasn't broken anything; `niwa watch schedule
status` shows how long it has waited. Putting the check in the preflight
rather than at the first stage keeps it out of the pass body. A hand-run pass
is unchanged and may start a daemon as it does today, since it runs in the
developer's own shell environment.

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
- No command other than `watch --once` needs the new lock, apart from `schedule remove` (and `niwa destroy`, which runs it) and a re-run of `schedule install`, each taking it briefly to wait out a running pass while it replaces or removes a unit. `watch open`,
  destroy, reap and the staged-record prune keep the per-instance lock they
  take today.

#### Chosen: A per-workspace pass lock taken by every `watch --once`, an outcome record, and a failure notice

The lock applies to every `niwa watch --once`, whether a timer started it or
the developer typed it, with or without `--scheduled`. A lock that only
scheduled passes took would leave the case that matters most uncovered: a
timer firing while the developer's own hand-run pass is still going, which is
the normal way the two meet.

Right after the workspace root is resolved and before the GitHub poll, the
command takes `filelock.TryFileLock` on `~/.niwa/locks/w-<key>.lock`, where
`w-<key>` is what `hostdir.WorkspaceKey` returns for the root. It holds the lock
until the command returns.

A pass that finds the lock held doesn't wait. It prints one line on standard
output and exits 0 without touching the outcome record, since only the holder writes it:

```
niwa watch: another pass is running in this workspace (niwa watch --once (pid 4121, started 2026-12-07T10:02:11Z)); skipped
```

The parenthesized part is the holder line the lock file carries. Exiting
rather than waiting is the right choice because a pass is level-triggered: the
holder is already reading the same review requests and staging what they need,
so a second pass that waited would poll again only to find the work done, and
anything that arrives after the holder's poll is picked up by the next
interval. Waiting would also let passes stack up behind a hung one, which is
the case that most needs to stay visible. Exit 0 keeps a skipped scheduled
pass from showing as a failed unit, and keeps a hand-run pass that skipped
from looking like an error in a script; the line itself says what happened.

When the holder has been running for longer than two intervals or one hour, whichever is longer (one hour in a
workspace with no schedule), the skip goes to standard error as a warning
instead, still with exit 0, so a hung pass
doesn't quietly swallow every later interval:

```
niwa watch: warning: a pass has held this workspace for 3h12m (niwa watch --once (pid 4121, started 2026-12-07T07:02:11Z)); skipped
```

The lock sits in `~/.niwa/locks`, outside the workspace's `.niwa/`,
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

After every pass that took the lock, the command writes
`~/.niwa/w-<key>/watch-status.json` atomically while it still holds the lock:
start and end times, the outcome (`ok`, `failed` or `waiting`), the error's
first line, consecutive failures, when the streak began, and how many reviews
were staged and deferred under the launch floor. A pass that skipped never
held the lock, so it doesn't write the record; its line goes to the log, and
`status` shows a hung holder by reading the lock file's holder line and start
time. Every pass that writes the record counts toward the streak, hand-run or
scheduled, because they fail for the same reasons in the same workspace:
`failed` raises it, `ok` resets it, `waiting` leaves it alone. Exit codes are
unchanged: 1 for a failed pass, 0 for one that completed, was capped or
floor-deferred, or was skipped; the scheduled-only 75 and 78 come from
Decision 3. Once a workspace with a schedule installed reaches three failed
passes in a row, any niwa command run inside it prints one line on stderr from
the root pre-run hook naming the streak and the error. It never
fails the command. There's no backoff: every repeating failure happens before
any instance exists, costs a call or two, and the interval spaces the retries.

Units set no kill timeout. watch installs no signal handler, so a kill skips
the rollback a failed stage runs, which would leave a provisioned instance with
no record. A hung pass shows in `status` as a holder past that threshold, and the developer stops it by hand.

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
shell at install. Install proves the setup by running a first real pass in the
environment the unit gives it before the interval counts, so a broken PATH or an unreachable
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
implementation to that change. That routine isn't coming: `niwa watch --once`
has since been changed to refuse an agent session, so a schedule is the way to
run passes without a person.

## Solution Architecture

### Overview

Three pieces make a scheduled pass. A command group, `niwa watch schedule`,
writes and removes one OS unit per workspace and keeps a record of what it
wrote. The unit, owned by launchd, systemd or cron, starts
`<niwa> watch --once --scheduled` in the workspace root on an interval. And
`watch --once` itself gains an entry guard: a per-workspace lock and an outcome
record for every pass, plus a preflight and a daemon check when `--scheduled`
is set. Everything after the guard is the pass that ships today.

```
developer shell                    OS scheduler (between passes: no niwa process)
  niwa watch schedule install ──▶  launchd agent | systemd timer | crontab block
        │ writes                          │ every interval, in the workspace root
        ▼                                 ▼
  ~/.niwa/w-<key>/watch-schedule.json   <niwa> watch --once --scheduled
  (captured environment inside it)        │ root pre-run: observer restart check,
                                          │   failure notice
                                          │ entry guard: pass lock ── held ─▶ skip
                                          │ preflight, daemon check (scheduled only)
                                          │ the existing pass, unchanged
                                          ▼
                               ~/.niwa/w-<key>/watch-status.json
                               journald | ~/.niwa/w-<key>/watch.log
```

### Components

**`niwa watch schedule install [--every <duration>] [--dry-run] [--allow-uncontained] [--allow-endpoints]`**
(new, `internal/cli/watch_schedule.go`). Run inside a workspace. It:

1. Resolves the workspace root, its key (`hostdir.WorkspaceKey`) and the
   schedule id, `<registry name>-<first 8 hex of the key>`: the registry name
   lowercased, characters outside `[a-z0-9-]` replaced with `-`, cut to 40
   characters, and the root's base name when the root isn't registered.
2. Picks the driver: launchd on macOS; systemd on Linux when
   `systemctl --user show-environment` succeeds, otherwise cron.
3. Checks `--every` against 2 minutes to 24 hours, and on cron against whole
   minutes dividing 60 or whole hours dividing 24, refusing with the nearest
   valid values.
4. Resolves `niwa`, `claude`, `gh` and `git` on the current PATH and captures
   the non-secret allowlist (Decision 3), dropping PATH entries others can
   write, checking every path-valued and endpoint value, and refusing a proxy
   URL that carries a password (Security Considerations). It records the
   resolved binaries' real paths, owners and modes. It refuses when no token
   is reachable without an exported variable, naming `gh auth login` as the
   fix, and when `watch_sandbox` resolves to `off` unless
   `--allow-uncontained` is passed, and when a non-default GitHub host or any
   proxy was captured unless `--allow-endpoints` is passed. It prints what it
   captured.
5. Writes the install record. It writes no unit file itself: the driver's
   `load` step (Phase 4's driver interface) writes and loads the unit files
   on launchd and systemd, and on cron the block is written only by `arm`,
   after the proof (step 6). One owner per file keeps a failed install's
   rollback to "`unload` what `load` loaded, delete the files the id names".
6. Notes the time, then calls `load`, then runs the proof pass, one mechanism
   per driver. The time is noted before `load` because on launchd `load`
   itself starts the proof:
   - launchd: `load` runs `launchctl bootstrap` with `RunAtLoad`, so launchd
     itself runs the first pass at load and the interval counts from it.
   - systemd: `systemctl --user start --no-block` on the service while its
     timer is still disabled, so install returns at once instead of waiting
     for a oneshot that sets no timeout, then `enable --now` on the timer
     only after the verdict.
   - cron: install runs the crontab line's own command under `env -i` with
     HOME, USER, LOGNAME and SHELL set as cron sets them, in the background
     so the same 90-second bound applies, then writes the block. Cron has no
     way to run a job on demand, so this is the closest it gets to the
     scheduler's own environment.

   Install waits up to 90 seconds for a `watch-status.json` whose
   `last_start` is at or after the time it noted, so a record an earlier
   pass left behind never counts as the proof, and acts on its outcome:
   - `ok`: arms (systemd, cron) or leaves armed (launchd), and reports what
     the pass staged.
   - `waiting` (exit 75, Claude Code not running): arms anyway and says that
     reviews start once Claude Code is open. Waiting is the normal state of a
     host where Claude Code is closed, not a setup fault.
   - `failed` or a preflight exit 78: removes everything it wrote, prints the
     pass's error, and exits non-zero.
   - No new record within 90 seconds because a pass already held the lock
     (the skip line names it) or the pass is still running: arms, and says the
     first verdict will show in `status`.

`--dry-run` prints every file and command and changes nothing. Re-running
install replaces the schedule in place. It takes the pass lock first, as
remove does, so replacing a loaded launchd agent (`bootout`, then `bootstrap`)
never stops a running pass; on systemd and cron it disarms first and leaves a
running pass alone. It releases the lock once the old unit is out and before
the proof starts, so the proof pass is never the one that skips. On systemd,
`enable --now` fires the timer once right away, because `OnBootSec` has long
passed; that pass usually lands just after the proof and skips or finds
nothing new, which the lock makes harmless. It writes a fresh record, so the
`--allow-uncontained` and `--allow-endpoints` acknowledgements carry over only
when they're passed again. Neither flag skips a check; each records that the
developer accepted the one thing it names, and `status` shows both.

**`niwa watch schedule status [--json] [<id>]`** (new). Inside a workspace it
shows that workspace's schedule, with an id the named one, and outside any
workspace every schedule on the host, found by scanning `~/.niwa/w-*/` and the
niwa-named units, with a unit that has no record reported as an orphan. It
reads the install record, the scheduler's load state and `watch-status.json`.
The `--json` form is one object of kind `niwa.watch.schedule.status/v1`,
following `docs/guides/program-results.md`.

**`niwa watch schedule remove [<id>]`** (new). It never kills a running pass,
since a killed pass can leave a provisioned instance with no record (Decision
4). On systemd and cron it disarms first in a way that leaves a running pass
alone (`systemctl --user disable --now` on the timer only, or deleting the
crontab block), so no new pass starts. Then it takes the pass lock, waiting up
to 60 seconds when a pass holds it and naming the holder. On launchd, whose
`bootout` would stop a running job, it takes the lock first and boots the agent
out only while holding it. If the 60 seconds run out, remove stops, says which
pass is still running and that the schedule is disarmed (systemd, cron) or
still loaded (launchd), and exits non-zero; running it again finishes the job.
With the lock held it deletes the unit files, runs
`daemon-reload` on systemd, and deletes `watch-schedule.json`,
`watch.log`, `watch.log.1` and `watch-status.json`, each at the path it recomputes from the id and key (Security Considerations) and only after `lstat` shows a regular file there. It keeps `crontab.bak`. It finds a schedule
by id or recorded root after the workspace is gone, and falls back to the
niwa-named units when no record is left. It never touches staged reviews or
their instances.

**`niwa destroy`** of a whole workspace runs the same removal before it removes
any instance, so no pass stages into a workspace being torn down. When that
removal can't finish (a pass still holds the lock after 60 seconds), destroy
stops before removing anything else, names the running pass, and exits
non-zero; running it again once the pass ends finishes both. Destroying one
instance leaves the schedule alone.

**The entry guard in `niwa watch --once`** (`internal/cli/watch.go`).
`runWatchOnce` becomes a thin wrapper: classify the working directory, take the
pass lock, run the preflight and daemon check when `--scheduled`, call the
existing pass body, write the outcome record. Today the function loads config
and resolves the sandbox before it classifies the directory; the wrapper moves
the classification ahead of both, since the lock is keyed by the root. That
reorders no read the pass body makes: config loading, the sandbox check and
everything after them keep their order. With `--scheduled`, the wrapper
takes the pass lock before classification: the crontab line and both units
start the pass in the workspace root itself, so the key is
`hostdir.WorkspaceKey` of the working directory, the same key a hand-run pass
in that root computes after classifying, and the lock path needs only HOME,
which every scheduler sets. Holding the lock, it reads the install record at
that key; on a cron schedule it applies the record's captured values,
rechecking each with the same checks install ran, before classification and
config loading read anything. A scheduled pass with no record at that key, or
whose recheck fails, writes `failed` and exits 78 like any preflight failure,
naming `niwa watch schedule install` as the fix. Every exit 78 therefore
happens under the lock and leaves a `failed` record, which is what install's
proof and the failure notice read. The
preflight's sandbox check calls the same resolution the pass body calls; the
pass body still resolves the sandbox itself, unchanged, and both read the
same config within one locked pass, so they agree. The `--scheduled` flag is
documented: it is what the unit runs, and a developer can type it to reproduce
a scheduled pass.

**The failure notice** in `rootPersistentPreRun` (`internal/cli/root.go`),
beside the observer restart check. For a command run inside a workspace it
reads `~/.niwa/w-<key>/watch-status.json` and, when a schedule is installed and `consecutive_failures` is 3
or more, prints one line on stderr:
`niwa: watch has failed 5 passes in a row since <time>: <first error line>`.
The error line has its control characters stripped before it prints. With no
record it costs one failed stat. It never fails the command, and
`niwa observe run` skips it as it skips the restart check.

### Key Interfaces

**The units.** Each carries a comment naming the workspace root and key, so an
orphan can be identified without its record.

- macOS: `~/Library/LaunchAgents/dev.niwa.watch.<id>.plist`, label
  `dev.niwa.watch.<id>`, with `ProgramArguments` = `<niwa>`, `watch`, `--once`,
  `--scheduled`; `WorkingDirectory` = the root; `StartInterval` = the interval
  in seconds; `RunAtLoad` = true; `EnvironmentVariables` = the captured
  allowlist; `StandardOutPath` and `StandardErrorPath` =
  `~/.niwa/w-<key>/watch.log`. Loaded with `launchctl bootstrap gui/<uid>`.
- Linux, systemd: `~/.config/systemd/user/niwa-watch-<id>.service`
  (`Type=oneshot`, `WorkingDirectory=` the root, `ExecStart=<niwa> watch --once
  --scheduled`, one `Environment=` line per captured variable,
  `SuccessExitStatus=75`, no `TimeoutStartSec` or `RuntimeMaxSec`), and
  `niwa-watch-<id>.timer` (`OnBootSec=` and `OnUnitActiveSec=` the interval,
  `Unit=` the service, no `Persistent=`). Output goes to journald.
- Linux, cron: a block in the user crontab between
  `# niwa watch schedule <id> begin` and `# niwa watch schedule <id> end`,
  holding one line that changes into the quoted root and runs
  `<niwa> watch --once --scheduled` (which, seeing the cron driver in the install record, applies the captured values before anything else), with output appended
  to `~/.niwa/w-<key>/watch.log`. Install edits the crontab through
  `crontab -l` and `crontab -`, touching only its own block.

**`~/.niwa/w-<key>/watch-schedule.json`** (install record, 0600, written
atomically in a 0700 key directory): schema version, id, canonical root,
registry name, driver, interval in seconds, resolved niwa path, every path
install wrote (for `status` to show; remove recomputes its paths instead of reading these), the names of the captured variables (their values only on cron, where the pass applies them from here), the resolved binaries' real paths, owners and modes, whether `--allow-uncontained` and `--allow-endpoints` were given, niwa
version, install time. A pass reads `interval` from it for the hung-holder
threshold.

**`~/.niwa/w-<key>/watch-status.json`** (outcome record, written only by the
pass holding the lock, by temp file and rename): `last_start`, `last_end`,
`outcome` (`ok`, `failed`, `waiting`), `error` (first line, sanitized),
`consecutive_failures`, `failing_since`, `staged`, `deferred`, `waiting_since`,
and `scheduled` (whether the pass ran with `--scheduled`). `failed` raises the
count, `ok` resets it, and `waiting` leaves it alone. Skipped passes don't
write it.

**`~/.niwa/locks/w-<key>.lock`**: `filelock.TryFileLock`, holder line
`niwa watch --once (pid <pid>, started <RFC3339>)`.

**`~/.niwa/w-<key>/watch.log`** (macOS and cron, 0600): at the start of each
pass, when the file is over 1 MiB, the pass renames it to `watch.log.1`,
replacing the previous one. The scheduler opened the file before the pass
started, so the rotating pass keeps writing into `watch.log.1` until it exits,
and the next run opens a fresh `watch.log`; the two files stay a little over
2 MiB together. Only scheduled passes rotate, and only while holding the pass
lock: a hand-run pass writes to the terminal, and a skipped one doesn't touch
the file. On systemd, journald's own limits apply.

**Exit codes of `watch --once`**: 0 for ok, capped, floor-deferred or skipped
(the hung-holder warning included); 1 for a failed pass, as today. With `--scheduled` only: 75 while
waiting for a Claude daemon, 78 for a preflight failure.

### Data Flow

A scheduled pass, step by step:

1. The scheduler starts `<niwa> watch --once --scheduled` in the root, with the
   captured environment over its own (HOME and USER come from the scheduler).
2. The root pre-run hook runs as for every niwa command: it starts the observer
   when a dispatch marker exists and no observer holds its lock, then prints the
   failure notice if the streak is three or more.
3. The pass takes the pass lock keyed by its working directory. Held: print
   the holder, print the skip line (a warning when the holder is past the
   hung-holder threshold), exit 0 without writing the record. Holding it, the
   pass reads the install record at that key and, on cron, applies and
   rechecks the captured values; a missing record or a failed recheck writes
   `failed` and exits 78. Then it classifies the directory.
4. Preflight: binaries, token (20-second timeout on `gh auth token`),
   `CLAUDE_CONFIG_DIR`, the sandbox posture and check. On Linux the `gh auth
   token` call alone gets `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS`
   when they're unset and the socket exists. A failure prints the reason, writes `failed`, exits 78.
5. Daemon check: `claude daemon status`. With no daemon running, the pass
   prints that it is waiting, writes `waiting`, and exits 75.
6. The existing pass runs from config loading on, unchanged: poll, prune,
   decide, stage, continue.
7. The command writes the outcome record and exits with the pass's own status.

The review session a pass stages runs exactly as it does from a hand-run pass:
under the developer's Claude daemon, with the `watch_sandbox` settings, counted
against `watch_max_staged`, and opened through `niwa watch open`'s host-side
check.

### macOS and Linux side by side

| | macOS | Linux (systemd) | Linux (cron fallback) |
|---|---|---|---|
| Unit | LaunchAgent plist, `gui/<uid>` | user `.service` + `.timer` | marked crontab block |
| Runs while | the developer is logged in | the user manager runs (logged in; linger not enabled) | the host is up |
| Overlap | launchd won't start a running job; pass lock covers hand-run | timer won't start an active service; pass lock covers hand-run | pass lock only |
| Sleep | missed firings fold into one on wake | the monotonic countdown pauses during suspend and fires at most once after wake | missed minutes are skipped |
| PATH | captured into `EnvironmentVariables` | captured into `Environment=` | kept in the install record and applied by the pass |
| GitHub token | `gh auth token` from the login Keychain | `gh auth token` from the Secret Service keyring over the user bus, or `hosts.yml` | same as systemd, with the bus set by the pass; a locked or absent keyring needs `gh auth login --insecure-storage` |
| Claude credentials | login Keychain, read by the developer's daemon | `~/.claude/.credentials.json` (or under `CLAUDE_CONFIG_DIR`) | same |
| Logs | `~/.niwa/w-<key>/watch.log` | `journalctl --user -u niwa-watch-<id>.service` | `~/.niwa/w-<key>/watch.log` |
| First-pass proof | `bootstrap` with `RunAtLoad` | `systemctl --user start` before `enable --now` on the timer | install runs the crontab line itself under `env -i`, then writes the block |

WSL2 counts as Linux, with one caveat: a WSL2 distribution stops when its last
process exits, so a schedule there only runs while the distribution is up,
whichever driver it uses.

### How the evidence is met and checked

**A review appears after one interval with nobody running anything.** With
`niwa watch schedule install` done in a workspace on macOS or Linux, and Claude
Code open (so the developer's daemon runs), the developer is requested on a
pull request in one of the workspace's repos and runs nothing. The next pass,
at most one interval later, stages a review session, which appears in the agent
view.

How a reviewer checks it. Before release, from the pull requests: the golden
tests show each driver's unit runs `<niwa> watch --once --scheduled` in the
workspace root at the chosen interval; the preflight tests show a scheduled
pass with a running daemon goes on to the unchanged pass body; and the cron
functional test shows install, status and remove against a fake crontab.
After release, by dogfooding on the maintainer's own host as "Safe to run on
the developer's own host" describes: install with `--every 2m`, have the
maintainer's account requested on a pull request in a workspace repo, run
nothing, wait one interval, and confirm that `niwa watch schedule status`
shows a pass with `staged: 1` that started after the request and that the
agent view lists the review. Then run `niwa watch schedule remove`. The
dogfood run covers the driver the host has (systemd on Linux, launchd on
macOS); the cron driver is checked there by installing on a host where
`systemctl --user` is unusable, or left to its functional test when no such
host is at hand, and the guide records which drivers were dogfooded on which
host and release.

**Between intervals no niwa process runs except the observer.** By
construction, the unit is `Type=oneshot`, the plist sets no `KeepAlive`, and
the crontab line runs one command, so nothing niwa stays up after the pass
exits; launchd, the systemd user manager and cron are OS processes. The pass
writes no dispatch marker, so it never gives the observer anything to watch.

How a reviewer checks it. Before release: the golden tests show
`Type=oneshot`, no `KeepAlive` and no `Restart=`, and a test shows a scheduled
pass exits after one pass. After release, in the same dogfood run, between
two passes: `pgrep -lx niwa` (exact process name, so editors or shells with
niwa in a path don't match), followed by `ps -o args= -p <pid>` for each pid,
lists `niwa observe run` at most, and only when a dispatched session's marker
exists.

### The observer

The observer stays the only resident niwa process. A scheduled pass is a niwa
command, so its root pre-run hook may start the observer when a dispatch marker
exists and none is running, exactly as every niwa command does. A watch pass
writes no marker, so it never creates that condition itself. The observer
records and wakes only sessions `niwa dispatch` started, never review sessions,
and never stages a review. The pass lock and the observer's lifetime lock are
separate files and never interact.

Scheduling keeps its own trigger. Nothing in this design routes review
staging through the observer's wake path, adds review sessions to the set it
watches, or has the observer start a pass: the OS timer starts the pass, and
the observer's only contact with it is the restart check every niwa command
already runs. Waking review sessions that sit outside the observer's watched
set is a separate piece of work, not this one.

## Implementation Approach

### Phase 1: Pass lock and outcome record

Wrap `runWatchOnce` with the per-workspace lock and `watch-status.json`, for
every pass. This is useful without any scheduling, since it fixes the existing
race between concurrent hand-run passes, and every later phase depends on the
record.

This phase lands as its own pull request, ahead of any timer work. It is the
one that restructures `runWatchOnce` into the wrapper the later phases add to,
and the lineage work for watch-started sessions (#465) also touches that
function, so keeping it separate lets the two changes be read side by side. It
adds no `--scheduled` flag, no unit and no install. With no install record yet,
the hung-holder threshold is its one-hour floor. Here the lock is taken right
after classification; Phase 2 moves it ahead of classification for
`--scheduled` passes only.

Deliverables:
- `internal/cli/watch.go`: the entry guard (classification hoisted ahead of
  config loading), the skip line and its hung-holder warning.
- `internal/watch`: the outcome record type, its atomic writer and reader.
- Unit tests: two concurrent passes stage a pull request once; a held lock
  skips with exit 0; a holder past the threshold turns the skip into a warning
  and leaves the record alone; the streak counts.

### Phase 2: The install record and the `--scheduled` preflight

Deliverables:
- `internal/watch`: the install record type, its atomic writer and its reader,
  and the value checks install and the cron pass share (path ownership and
  mode, endpoint URLs, control characters). Phase 4's install is the first
  writer; tests write records directly.
- The hung-holder threshold reading the interval from the record when one
  exists.
- The `--scheduled` flag, the cron-path step that applies and rechecks the
  record's captured values, the preflight (with the 20-second
  `gh auth token` timeout, the Linux bus defaults and their ownership check,
  the binary owner and mode recheck, the sandbox posture check), the daemon
  check as the preflight's last step, and exit codes 75 and 78.
- A test that the review settings a staged session gets deny a write to
  `~/.niwa`, to the systemd and launchd unit directories, and a `crontab -`
  call, backing the claim in Security Considerations.
- Tests with stub `claude` and `gh` binaries and hand-written records for each
  preflight failure and for the waiting state.

### Phase 3: The failure notice

Deliverables:
- The streak check in `rootPersistentPreRun`, skipped for `observe run`,
  printing only when an install record exists (Phase 2's reader).
- A test that a third consecutive failure prints the line and a pass resets it.

### Phase 4: `niwa watch schedule` with the systemd and cron drivers

Until Phase 5 lands, install on macOS refuses, saying the launchd driver isn't
available yet, and writes nothing; status and remove work everywhere.

Deliverables:
- `internal/cli/watch_schedule.go`: install, status, remove, the driver probe,
  the environment capture (using Phase 2's checks), writing the install
  record, and the proof-and-arm sequence.
- A small driver interface (`render`, `load`, `prove`, `arm`, `state`,
  `unload`). Install calls the first four in that order; `state` serves
  `status`, and `unload` serves `remove` and install's rollback. `load` writes and loads the
  unit files on launchd and systemd and does nothing on cron; `prove` runs
  the proof pass (launchd's load already ran it, so `prove` only waits for
  the verdict); `arm` enables the timer on systemd, writes the crontab block
  on cron, and does nothing on launchd. systemd and cron implementations
  here, with golden tests of the rendered units. The driver runs every
  scheduler command through a runner the tests replace with a fake.
- `niwa.watch.schedule.status/v1`, added to `internal/clidoc` and
  `docs/guides/program-results.md`.
- Removal from `niwa destroy`.
- A functional test that installs with the cron driver against a fake crontab
  and checks status and remove.

### Phase 5: The launchd driver

Deliverables:
- The launchd implementation and its golden plist test.
- A dogfood check on a macOS host once the driver is released, recorded in
  the guide with the macOS version it last passed on.

### Phase 6: Guide

Deliverables:
- `docs/guides/watch-scheduling.md`: install, status, the interval, remove,
  what each driver writes and where its logs go, the waiting state, the
  environment capture and when to re-run install, the two evidence checks
  above, and the in-session routine as a convenience.
- `docs/guides/watch-reviews.md` and `docs/guides/session-watcher.md` pointing
  to it.

The shirabe routine is a separate later change in shirabe and isn't a phase
here.

### Safe to run on the developer's own host

No phase assumes a disposable machine. Every automated test drives the
drivers through a command runner it replaces with a fake: the golden tests
render units into a temp directory, the cron functional test edits a fake
crontab, and no test calls the real `launchctl`, `systemctl` or `crontab`,
loads a unit, or writes under the real `~/Library/LaunchAgents`,
`~/.config/systemd/user` or `~/.niwa`. The commands themselves are built to be
run and undone on the machine the developer works on: `install --dry-run`
shows everything first, install rolls back whatever it wrote when the proof
fails, and `remove` takes out what install added, touching only the files
the schedule id names and the crontab lines between its own markers, with the
crontab as it was saved in `crontab.bak` before each rewrite.
The live checks in "How the evidence is met and checked" are therefore run
by dogfooding the released niwa on the maintainer's own host, not on a
throwaway one.

## Security Considerations

Scheduling runs the existing pass unattended, as the developer, from units in
the developer's own home. It opens no listening port, needs no root and stores
no credential. Three things are new, though, and each needs a guard: a pass
and the review sessions it stages now happen with nobody watching; a pass now
starts from an environment niwa froze at install and replays on every
interval; and on Linux a cron pass reaches the developer's session bus and
keyring, which cron jobs normally can't. The areas below cover what each opens
and what closes it.

**Unattended review of untrusted pull requests.** Anyone who can request the
developer's review in a workspace repo can now get a review session staged
without the developer starting anything. With `watch_sandbox` set to
`required` (the default) that is what a hand-run pass already does: the
session has no network and only drafts, and `watch_max_staged` bounds how many
exist, so a flood of requests fills the cap and stops there. With
`watch_sandbox = "off"` it would mean an uncontained session reading untrusted
pull request content with nobody present. Install refuses that mode unless
`--allow-uncontained` is passed, and because config can change after install,
the scheduled preflight checks again on every pass: a pass that finds the mode
`off` without the acknowledgement in the install record exits 78 and stages
nothing. A pull request can still try to steer what a contained session writes
into its draft (prompt injection). The sandbox stops it reaching the network,
not from writing a misleading draft, which is why drafts stay drafts until the
developer reads them; that holds for hand-run passes today and scheduling
doesn't change it.

Scheduling adds files a review session could try to use to persist: the
install record (whose captured PATH and acknowledgements a cron pass
applies), the unit directories and the crontab. A contained session can't
reach any of them. The OS sandbox confines its Bash writes to its instance
and denies all network, unix sockets included, so it can't reach the session
bus or a scheduler's socket; the filesystem guard denies the built-in file
tools an out-of-instance write (under the operator-approval posture that write
becomes a prompt to the developer instead). Phase 2 adds a test that the
review settings deny a write to `~/.niwa`, the systemd and launchd unit
directories, and a `crontab -` call.

The sandbox confines writes and network, not reads. A contained session can
read files the developer can, the install record and `gh`'s file-based token
store included, and could echo them into its draft; it has no network to send
them anywhere, and the draft waits for the developer. That holds for hand-run
passes today. The bus variables a cron pass sets for its `gh auth token` call
never enter the pass's own environment, so the review launch doesn't inherit
them, and the socket denial would block the bus if it did.

The cap bounds how many review sessions are live at once, not how many are
staged over time: as the developer discards reviews, later passes fill the cap
again. That is true of a hand-run pass repeated by hand, and on a five-minute
interval it is at most three new sessions per pass. Each one spends the
developer's Claude usage without them starting it, and anyone who can request
their review can cause that. Bounding staging over
time belongs to separate work on staging controls; this design doesn't add
one.

**The frozen environment.** Every captured value is replayed each interval, so
install checks values, not just names:

- Endpoint values (`NIWA_GITHUB_API_URL`, `GH_HOST`, the proxy variables) send
  the token or its traffic somewhere. API URLs must be `https` with no user,
  password, query or fragment in them, `GH_HOST` must be a bare host name,
  and proxy URLs, with or without a scheme, must not carry a user, password,
  query or fragment. A non-default GitHub host or any proxy
  makes install refuse unless `--allow-endpoints` is passed, before any proof
  pass sends a token there, so the choice is explicit even when nobody reads
  install's output (an agent ran it, or a directory hook set the values).
- Path-valued variables (`PATH`'s entries, `CLAUDE_CONFIG_DIR`,
  `CLAUDE_CODE_TMPDIR`, `GH_CONFIG_DIR`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME`,
  `SSL_CERT_FILE`, `SSL_CERT_DIR`) get one check: after resolving symlinks,
  the path must be absolute, outside the workspace (whose contents come from
  cloned repos), owned by the developer or root, and not writable by another
  user: not world-writable, and not group-writable unless the developer owns
  it and its group is one only the developer can belong to. That exception is
  the user-private group Ubuntu's `umask 0002` puts on every directory under
  the home: `/etc/group` lists it with no member but the developer, and no
  other `/etc/passwd` account has it as its primary group. Only those local
  files are read, and anything they can't vouch for (a missing entry, an NIS
  `+`/`-` line, a group served by a directory service) counts as shared. A
  `PATH` entry that fails is dropped, and install prints the entry with its
  reason; any other variable
  that fails makes install refuse, naming it, since a planted CA file or `gh`
  config would be worse than a missing one. When a drop leaves `niwa`,
  `claude`, `gh` or `git` unresolvable, the refusal names the dropped entry
  that held it.
- Values are encoded for the place they're written. The plist is produced by
  an XML encoder. systemd `Environment=` values are quoted per `systemd.exec`,
  with `%` written as `%%`; `$` is left as it is there, since `Environment=`
  gives it no meaning, and is written `$$` only in `ExecStart=`, which expands
  it. Nothing is sourced on cron: the
  pass reads the values from the install record and sets them itself, and the
  crontab line holds only the root and the niwa path, each single-quoted,
  where install refuses a `'` or a `%` (which cron treats as a newline). The
  same systemd quoting and escaping applies to `WorkingDirectory=` and
  `ExecStart=`, and a unit's comment holds the root only after the same
  control-character refusal. Install refuses any value or path holding a
  newline, a NUL or another control character.

**What the timer runs.** The unit runs whatever is at the recorded niwa path,
and the pass runs the `claude`, `gh` and `git` the captured PATH finds.
Install records each binary's real path, owner and mode, and the scheduled
preflight checks them again before every pass: a binary whose real path no
longer matches the recorded one, that another user can now write (the same
rule as the path-valued variables, user-private group included), or
that is owned by someone other than the developer or root, or whose
containing directory another user can write, fails the pass with exit 78. It doesn't pin a content hash, because the binaries are
supposed to change on upgrade. Unit files are written 0644 in directories the
developer owns (launchd refuses a plist that is group- or world-writable), and
the records 0600 in the 0700 key directory. Remove never takes a path to
delete from the record: it checks the id against the charset install
generates (`[a-z0-9-]`, at most 49 characters) and recomputes every path
from the id, the driver and the key, using the record only to find the key.
It deletes only regular files at those paths, checked with `lstat`, so a
symlink planted in place of a unit can't redirect the delete, and a tampered
record can't name a file outside niwa's own. In the crontab it deletes only
the lines between its own begin and end markers, and refuses when it finds a
begin marker without its end. Before any crontab rewrite, install and remove
read the current crontab with `crontab -l` and refuse unless it succeeded or
reported that the user has no crontab, so a failed read is never taken for an
empty crontab; they save what they read to `~/.niwa/w-<key>/crontab.bak`
(0600) before writing. Anything that can already write the developer's home
can replace these binaries for interactive use too; scheduling makes such a
replacement run on a clock, not with more rights.

**Credentials and the session bus.** No token is written anywhere. The
captured set excludes every name containing `TOKEN`, `KEY`, `SECRET`,
`PASSWORD` or `CREDENTIAL`. The pass reads its GitHub token at pass time from
`gh`'s own store (the macOS Keychain, the Linux Secret Service, or `gh`'s
config file), and the Claude daemon keeps reading its own credentials as it
does today. On Linux, for a keyring-backed `gh` to work from cron, the pass
points `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` at the developer's
runtime directory and bus, only after checking that `/run/user/<uid>` and its
`bus` socket belong to the developer's uid. That gives a cron pass the same
reach into the keyring that a `gh` run in the developer's terminal has while
the keyring is unlocked, and no more. The pass doesn't touch Claude Code's
daemon socket itself: the daemon check is `claude daemon status`, so Claude
Code's own checks on its socket apply. A scheduled pass never starts a Claude
daemon, so the timer's narrower environment can't become the environment of
the developer's interactive sessions. Secret-named variables that a pass's own
environment carries can still reach a review session through the launch, for
hand-run and scheduled passes alike; that predates scheduling, and #732 tracks
it. This design doesn't change the launch.

**What gets logged.** `watch.log` (0600, capped at about 2 MiB) and the user
journal hold repo names, pull request numbers, review handles and error lines;
no secret goes there. On some Linux distributions members of the `adm` or
`systemd-journal` group can read every user's journal, so those names are
visible to them. Text that came from outside (GitHub error bodies, pull request
titles, branch names) goes through one sanitizer, which strips control
characters before it reaches `watch.log`, `watch-status.json`, the failure
notice or `status`, and the lock file's holder line goes through it before
the skip line or `status` shows it; the `--json` form escapes it as JSON does. An API error
body can't inject terminal escapes into the developer's next command.

Residual risk: anyone who can request the developer's review spends the
developer's Claude usage on a timer, up to three new sessions a pass within
the live cap, with no bound over time until staging controls add one; a
contained session can read the developer's files, `gh`'s token file
included, and write them into a draft the developer might post unread; a developer who passes `--allow-uncontained` accepts unattended
uncontained reviews, so anyone who can request their review can put content
in front of an uncontained agent on a timer; the flag must be passed on every
install and `status` shows it; a contained review can still be steered into a misleading
draft, as a hand-run one can; a non-default GitHub host or proxy captured at
install keeps being used until install runs again, which `status` shows; a
crontab edited by hand while install rewrites it can lose the hand edit; and a
moved binary makes every pass fail until install is re-run, which the failure
notice surfaces. None of these needs escalating beyond this design: each is
either the developer's stated choice or already true of a hand-run pass.


## Consequences

### Positive

- Reviews get staged while the developer works, with no terminal loop and no
  new resident niwa process: between passes the OS scheduler holds the timer
  and the observer stays the only niwa process.
- Scheduled and hand-run passes are the same command. Containment, the cap and
  the open check apply to both without a second code path to keep in step.
- The pass lock fixes a race that exists today: two concurrent passes can stage
  the same pull request twice, overrun `watch_max_staged`, or lose a
  handled-set entry.
- A broken environment fails at install, and a schedule that breaks later
  shows up on the developer's next niwa command instead of failing silently
  every interval.
- A developer can inspect and remove scheduling with niwa commands alone, and
  `--dry-run` shows exactly what would be written for anyone who wants to read
  the unit first.

### Negative

- niwa gains three unit writers (launchd, systemd, cron) and the driver-specific
  logic to load, query and unload them, which is platform code tested mostly by
  golden files and a manual macOS check.
- The captured environment goes stale when the developer moves a tool, changes
  `CLAUDE_CONFIG_DIR` or installs a new niwa to a new path. The pass fails until
  install is re-run.
- A scheduled pass stages nothing while Claude Code isn't running. A developer
  who keeps the agent view closed gets their reviews only after opening it and
  waiting one more interval.
- Scheduling stops while the developer is logged out (launchd and systemd
  without linger), and on WSL2 while the distribution is down.
- A developer whose token exists only as an exported `GITHUB_TOKEN` has to run
  `gh auth login` once before install accepts the setup.
- Every hand-run `watch --once` now writes `watch-status.json`, and one that
  overlaps another pass skips instead of running.
- The cron fallback edits the user crontab, which developers sometimes manage
  by hand.
- Corporate-proxy and custom-CA setups are still broken at the pull-request
  head fetch, which strips those variables from git's environment. Scheduling
  doesn't widen that gap, and the captured proxy variables don't close it.

### Mitigations

- Status names a moved binary and where one now exists, and the failure notice
  points at re-running install, which refreshes the whole capture.
- The waiting state is a single line per pass, never counts as a failure, and
  status shows how long it has lasted, so a closed Claude Code is visible
  without being alarming.
- The skip line names the holder, so a developer whose hand-run pass skipped
  knows a pass is already running and that its results are the same.
- Install touches only the crontab block between its own markers and prints
  that block, and remove deletes only that block.
- The unit's comment names its workspace root and key, so a unit whose record
  is lost is still found by `status` outside a workspace and removed by id.
