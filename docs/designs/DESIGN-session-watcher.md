---
schema: design/v1
status: Planned
problem: |
  niwa needs a long-lived, host-level process that observes every session it
  dispatched, classifies stopped ones from what the runner exposes, says
  "can't tell" when it can't, and records every pass for people to judge,
  while acting on nothing and never keeping a unit from removal. niwa has no
  such process today: every command is short-lived, the one reader of runner
  state reads a single file, and removal's finished-or-gone test isn't
  exposed for another caller.
decision: |
  A hidden `niwa observe run` process that niwa spawns detached for itself,
  held to one per host by a lifetime flock under ~/.niwa/locks, started by
  dispatch and restarted by any niwa command that finds watched-session
  markers with no lock holder. Every 120 seconds it classifies each
  dispatched session from the runner's listing, job state, transcript tail
  and daemon log, calls anything that doesn't line up can't tell, reaches
  finished and gone only through an exported removal verdict that reap also
  calls, and appends change-only JSON Lines under ~/.niwa/observer/.
rationale: |
  The lock and markers make "one watcher, started by anything" cost one lock
  probe and one directory read per command, with nothing installed. Sharing
  one exported liveness verdict with reap keeps a single meaning of gone.
  Change-only lines fit a two-minute cadence inside the size bound. Putting
  the watcher in its own package with an import test, a two-vector exec
  allowlist and data-only would-have actions lets a reviewer check that it
  acts on nothing, where a runtime flag or a reap subprocess could not.
upstream: docs/prds/PRD-session-watcher.md
decision_provenance: inline-resolved
---

# DESIGN: session-watcher

## Status

Planned

## Context and Problem Statement

niwa is a set of short-lived commands. Each one reads workspace config and
on-disk records, does its work and exits; the opportunistic removal pass runs
inside `create`, `dispatch` and `watch` and nowhere else. The keep-alive
design made that a stated rule, staying daemon-free so niwa never carries a
long-lived per-session supervisor. The PRD asks for the first long-lived niwa
process: one per host, observing only. This design supersedes the
daemon-free decision for the watcher alone. The removal pass still runs
inside niwa commands, and nothing else becomes resident.

What the code offers today:

- `claude agents --json --all` is already read by `realListClaudeSessions`
  (`internal/cli/destroy_session.go`), which decodes only id, session id,
  cwd, pid and status. On the runner release in use (2.1.332) the call takes
  under a tenth of a second for 87 rows. Its rows carry `state` (done,
  stopped, working, blocked), a `status` (busy, idle, waiting) only while a
  process lives, and `waitingFor` only while a dialog stands. The row `id`
  names the job directory under `~/.claude/jobs/`; the `sessionId` doesn't.
- Job files `state.json` and `timeline.jsonl` exist for every row.
  `state.json` isn't a stable interface and lags turn boundaries. The
  runner's daemon log is the only place a deliberate stop (`settled` after
  a kill) differs from an idle retirement (`retire`, then `settled`).
- `watch.ClassifySessionActivity` (`internal/watch/continuation.go`) reads
  only `state.json` and maps every blocked state to "attached".
- Removal's rule (`internal/removal/rule.go`) takes a caller-supplied
  liveness verdict. The code that produces it (`sessionState`,
  `rereadLiveness`, `instanceHasLiveJob`, `instanceHasRecordedSession`) and
  the process-tree check (`checkLiveness`, using `Env.ListProcesses`) are
  unexported in package `cli` and `removal`. Nothing answers "is this unit
  finished or gone" for another caller.
- Things that make removal keep a unit, and so must never come from the
  watcher: a process whose working directory is inside the instance; a file
  inside the instance opened between removal's two process listings; the
  instance lock `~/.niwa/locks/i-<hash>.lock`; any unknown entry in the
  instance's `.niwa/`; an extra file in a job directory.
- Host-level state lives under `~/.niwa/` (`internal/hostdir`): per-workspace
  `w-<hash>/` directories and `~/.niwa/locks/`. Locks are `flock` based
  (`internal/filelock`) and never unlinked. The one fully detached spawn,
  `startDetachedWorker`, uses `Setsid` and `Process.Release`.
- Every command passes through `rootPersistentPreRun` (`internal/cli/root.go`);
  `worktree` overrides it and calls it explicitly.
- Dispatched sessions are recorded per workspace root in
  `.niwa/sessions/<sessionId>.json` with `origin=dispatch`; workspaces are
  listed in the `[registry]` of `~/.config/niwa/config.toml`. There's no
  host-wide session index.
- `niwa watch` is taken by the pull-request review stager.

## Decision Drivers

- Acts on nothing (PRD R20-R22), and that has to hold by construction, not
  by care: a reviewer should be able to see why the watcher can't act.
- Finished or gone comes only from removal's own test, reached through niwa's
  code, never copied and never through the koto call beneath it (R12).
- The watcher never keeps a unit: its working directory, open files, locks
  and children stay outside every instance and job directory (R14, R22).
- One per host under racing starts, and nothing a dead watcher left behind
  blocks the next one (R2).
- The every-command check is cheap: local files only, under 50 ms with 100
  sessions, no subprocess (R4).
- Nothing installed (R5); works on macOS and Linux (R27).
- Can't tell over a wrong class, everywhere a source is missing, stale,
  unknown or unreadable (R10, R11, R28).
- The record is plain text a person can grep, bounded at 64 MiB, and
  supports corrections and planted cases without being edited (R15-R19).
- Classes line up with the four koto-derived states without either side
  depending on the other (R23, R24).
- Runner surfaces change often; the classifier must be testable against
  captured snapshots without a live runner.

## Considered Options

### Decision 1: Process model and one per host

Resolved inline.

niwa has no resident process today, and the watcher has to start itself,
stay one per host however many dispatches race, outlive the command that
started it, stay out of every session's process tree, and come back after a
kill when the next niwa command of any kind runs.

Key assumptions:

- `flock` behaves as `internal/filelock` already relies on, on the local file
  systems `~/.niwa` lives on, on macOS and Linux.
- A 120-second pass interval meets the PRD's five-minute bound and keeps the
  record under its size limit (Decision 3).

#### Chosen: A self-spawned `niwa observe run`, held single by a lifetime lock

The command family is `niwa observe`, since `niwa watch` belongs to the
pull-request review stager and "observe" names the one thing the process does.
Its process entry is a hidden `niwa observe run`, which niwa spawns itself
the way `startDetachedWorker` already spawns detached workers: `Setsid`,
`Process.Release`, working directory `~/.niwa/observer/`, standard streams to
`/dev/null` and its own log, no inherited descriptors, and an environment
without the dispatch and session variables a dispatch sets.

On start the child takes an exclusive `flock` on
`~/.niwa/locks/o-observer.lock`, waiting up to five seconds, and holds it
until it exits. A child that doesn't get it exits 0. Racing dispatches may
each spawn a child, but only one gets the lock, and an already-running
watcher keeps it, so the process from before stays the watcher. The kernel
drops the lock when its holder dies, so nothing a killed watcher leaves
behind blocks the next one, and no process id is ever trusted to mean a
watcher is alive.

Dispatch writes one marker per Claude session into
`~/.niwa/observer/watched/`. A Codex session gets none: the runner listing
never shows it, so its marker would read can't tell on every pass and keep the
watcher alive for nothing. Every command, in `rootPersistentPreRun`, probes
the lock without waiting and reads that directory: markers present and lock
free means the watcher is missing, so the command prints one line, spawns it
and carries on. That's one lock probe and one directory read, with no
subprocess. `niwa observe run` skips this check: it's the watcher, and while
it waits for the lock it would otherwise find the lock free and spawn another
copy of itself. The watcher removes a
session's marker when it records the session finished or gone. After a pass
with no markers left it records a final pass, writes the flag file
`~/.niwa/observer/exiting`, rescans once, and exits; a new watcher removes the
flag once it holds the lock. A checker that finds the lock held with the flag
set treats the watcher as gone and spawns, and the new child waits for the
lock. A checker that spawns writes the time to `~/.niwa/observer/spawned`,
and a watcher deletes that file as soon as it holds the lock. A checker that
finds the file present and under 60 seconds old doesn't spawn again, so a
watcher that crashes before taking the lock isn't respawned by every command,
while a watcher killed after it took the lock is restarted by the very next
command, as PRD R4 requires.

#### Alternatives Considered

**A launchd or systemd unit, or a timer.** Rejected: it installs something,
which the PRD rules out, and it outlives the sessions it serves.

**A goroutine inside each niwa command.** Rejected: it dies when the command
returns.

**A plain fork from the dispatching shell, without a new session.** Rejected:
it dies with the session's process group, or lives inside the session's tree
and keeps its unit from removal.

**A pid file as the liveness test.** Rejected: a stale or reused pid reads as
a live watcher, and the PRD forbids that.

**Scanning every workspace's session mappings on every command.** Rejected:
many file reads per command, which misses the 50 ms bound on a busy host.

### Decision 2: The classifier, its sources, and the koto states

Resolved inline.

No single runner source tells a stuck session from a healthy one, and the
record is only worth keeping if the classes are right or say they can't
tell. The status-breadcrumbs work derives four states from koto and asked
whether the watcher should read koto's liveness record first and fall back
to runner events.

Key assumptions:

- The `waitingFor` values seen so far ("permission prompt", "sandbox
  request", "input needed", "dialog open", "goal proposal") are the known
  set; any other value is can't tell until a fixture adds it.
- The runner's daemon log is append-only and readable by the same user.

#### Chosen: Runner sources in a fixed order, removal's quiet tree for every gone-process class, one mapping to the koto states

The watcher observes only sessions niwa dispatched: the watched markers,
filled in on start from each registered workspace's session mappings whose
origin is dispatch. That fill-in is `observe.Config.FillIn`, which package
`cli` supplies as `observerFillIn`: `Run` calls it once, after it holds the
lifetime lock and before its first pass, with one runner listing read under
a short deadline. It returns a marker for each mapping with origin dispatch
whose instance directory exists inside its workspace root and whose session
has a row in that listing (a done job with no process left excepted), with
the mapping's creation time and the dispatch id from the workspace's lineage
entry for the session, or `fill-in` when none names it. `Run` writes each
one that has no marker yet and leaves an existing marker alone. A listing it
can't read skips the fill-in, and a mapping that doesn't parse is logged by
its file and the kind of fault. No other command fills in: the restart check
reads markers only. Other sessions on the host, `niwa watch` reviews among
them, are out of its scope: nothing is read or recorded for them
(Decision 5).

Each pass reads the session listing once. For each watched session the
listing row decides first; `state.json` corroborates; and only when the row
shows no live turn does the watcher read the session's transcript tail and
the daemon log to tell the kinds of stop apart. The listing's `state` is the
one `state.json` holds (every row of a 97-row capture matched), so
`state.json` adds what the listing lacks: whether the job entry exists, and
`needsAsk`. The evidence for each class:

| Class | Evidence |
|-------|----------|
| working | live pid, `status` busy, `state` working |
| waiting on a permission prompt | `status` waiting, `waitingFor` permission prompt or sandbox request |
| waiting on a question dialog | `status` waiting, `waitingFor` input needed, dialog open or goal proposal |
| turn ended waiting on someone | live pid, `status` idle, no `waitingFor`; split by `needsAsk` into asked and idle |
| finished | `state` done, no live pid, clean turn end in the transcript, no retire or crash in the daemon log, quiet tree |
| stopped by a usage limit | no live pid, the transcript's last turn ends on the runner's rate-limit line, quiet tree |
| stopped by a failed request | no live pid, the last turn ends on a server or request error line, quiet tree |
| stopped on purpose | no live pid, `state` stopped, the daemon log settles the job killed, no error line ends the transcript, quiet tree |
| retired by the runner | no live pid, the daemon log retires the job (for a reason other than its having settled) and then settles it done, quiet tree |
| process died | the row's pid is no longer a live process, or the daemon log settles the job as crashed, quiet tree |
| gone | no row, no job entry, and removal's verdict is gone, quiet tree (or, with no process listing, an instance directory that no longer exists) |
| can't tell | anything else, including sources that disagree, an unknown value, an unreadable source, or a busy tree |

The daemon log's own words don't map one to one onto these stops, which is
why the rows above read as they do. Measured against the runner's jobs and
their transcripts: the daemon settles a job `killed` whenever it kills the
job's process, and it does that to jobs that ended their task cleanly
(`state` done) and to jobs a usage limit stopped, not only to jobs stopped
mid-task; a retire whose reason is `settled` is housekeeping on a job that
had already ended; and the log's `adopt:` lines count the dead jobs they
find without naming any, so no job can be called dead from them. The
watcher therefore checks, for a row with no live process, in this order:
a tree that isn't quiet; a pid still live, or a daemon log still counting
the job as running or retiring, or a settle or error kind it doesn't know
(each can't tell); a crash settle or a pid gone (process died); the
transcript's error line (usage limit, failed request), with a transcript
that couldn't be read being can't tell since it could hide one; a retire
then done (retired); then the row's `state`, done with a clean turn end being
finished and stopped with a kill being stopped on purpose. The reason each
reading gives is listed with the class table in the session watcher guide.

Every class that says the session's process is gone needs removal's quiet
tree verdict (Decision 4). A worker stopped with its test run still going is
recorded as can't tell with reason `tree-busy`, never as finished.

A process listing that can't be read (#660: `lsof` hidden by a `PATH`
without `/usr/sbin`) leaves the tree unreadable, which on its own would keep
every session from being let go and the observer from ever exiting. So the
tree reading also says whether the instance directory exists: package
`cli`'s `Trees` supplier sets `TreeReading.InstanceGone` from an `os.Lstat`
of the marker's instance path that reports it doesn't exist, and
`ListFailure` to the kind of fault behind the failed listing (`missing`,
`denied` or `failed`). `Classify` reads an unreadable tree as quiet when
`InstanceGone` is set and the session has no live row, since no process can
work in a directory that is gone; every check after the tree (removal's
verdict, the pid, the daemon log, the transcript's end) still runs. A
session with no row and removal's gone verdict is then recorded gone with
reason `instance-gone`, its sources carrying `instanceGone: true` beside the
unreadable tree, and a done row with a clean turn end is recorded finished.
A session whose instance exists keeps `tree-unreadable`, and a live row, or
removal's live verdict, keeps the session as it reads without the tree. A
marker the start-up fill-in wrote carries the instance path too, so a
session dispatched before the observer started is let go the same way.

The watcher logs each kind of listing fault once for its lifetime, the
session listing's and the process listing's counted apart, where the
session-listing failure used to be logged on every pass. The kind is read
from the error's chain (`runner.FaultKind`), never its text.

An
unreadable or unparseable listing makes every session can't tell for that
pass: the pass line carries `unreadable: true`, its session lines carry
reason `listing-unreadable`, and the summary skips that pass when it finds
stops, so it neither starts nor ends one (PRD R9). The next readable pass is
compared with the pass before the unreadable one.

The watcher reads no koto record in this milestone. The koto liveness record
isn't designed yet, so reading it would tie the watcher to a format that
doesn't exist, and classifying from runner events is the fallback the
breadcrumbs work already asked for. The classifier keeps an optional second
input for that record: once its format lands, a koto state that disagrees
with the watcher's class turns the class into can't tell, and it can never
supply a class on its own. The breadcrumbs side never reads the watcher's
record. Their four names line up through one table:

| Class | koto-derived state |
|-------|--------------------|
| working | working |
| waiting on a permission prompt, waiting on a question dialog | stopped at a prompt for a person |
| turn ended waiting on someone (both splits) | idle |
| finished, both stopped-by kinds, stopped on purpose, retired, process died, gone | stopped |
| can't tell | none; the record says unknown |

#### Alternatives Considered

**`state.json` alone, as today's reader does.** Rejected: it lags turn
boundaries and calls every blocked session attached.

**koto's liveness record first, runner events as the fallback.** Deferred,
not refused: the record doesn't exist yet. The optional input is where it
plugs in, and it can only weaken a class.

**Observing every runner session on the host.** Rejected. Classing every
session fully would add a person's own sessions to the accuracy figures and
put their activity in the record. Decision 5 once took it up in part, asking
every session whether it waited on a person; that was withdrawn, and the
observer now records dispatched sessions only.

**Runner hooks.** Rejected: they need a settings change in every session's
configuration, which is an install step, and they say nothing about a
process that died.

### Decision 3: The record

Resolved inline.

The record has to be plain text, one entry per line, filterable by session
and time, bounded at 64 MiB with thirty days of stops kept, and it has to
carry corrections and planted cases without anyone editing it.

Key assumptions:

- Only the lock holder appends to the record, so lines never interleave.

#### Chosen: Daily JSON Lines files, full lines only on change

The record lives in `~/.niwa/observer/record/`, one JSON Lines file per UTC
day. Each pass writes one pass line: the time, the watcher's pid, the runner
version, counts by class, and the short ids of sessions whose reading didn't
change. Then it writes one session line for each session whose class, reason
or decisive source values changed. A session line holds the session id, the
workspace and instance, the source values that decided the class, the class,
the reason and the would-have action. A session's reading at any pass is its
last session line at or before that pass, so every pass can be rebuilt.
`niwa observe log` prints each pass entry rebuilt that way: the pass line
followed by every watched session's current reading, with every field PRD
R15 lists. On disk the unchanged readings are stored once, as the short ids
on the pass line.

At a 120-second interval with 100 sessions, pass lines of about 1 KB come to
roughly 0.7 MiB a day, about 21 MiB over thirty days. Day files older than
thirty days are deleted. If the total still exceeds 64 MiB, the oldest day
files are compacted by dropping pass lines and keeping every session line,
which keeps every stop and the working line before it. A torn last line from
a killed watcher is skipped by readers and never rewritten.

Corrections and planted cases are their own append-only files,
`corrections.jsonl` and `planted.jsonl`, written only by a person's `niwa
observe correct` and `niwa observe plant`. `niwa observe log` filters by
session id and by time. `niwa observe summary` counts stops by the PRD's
definition, from the session lines, and reports the four accuracy conditions.

#### Alternatives Considered

**A full line per session per pass.** Rejected: about 28 MiB a day at 100
sessions and a 120-second interval, far past the size bound.

**SQLite.** Rejected: not plain text, and a new dependency.

**logfmt or free text.** Rejected: nested source values escape badly, and the
summary and corrections need a reliable parse.

**One file per session.** Rejected: thousands of small files, and a
time-ordered read across them is slow.

### Decision 4: Reaching removal's test, and not acting

Resolved inline.

The watcher's finished and gone come from removal's own test, which today is
spread across unexported code in package `cli`. The watcher must also be
unable to act and unable to keep a unit, in a way a reviewer can check.

Key assumptions:

- The reap pass's comparison of two process listings stays inside the pass;
  the exported verdict is the single-read part it builds on.

#### Chosen: One exported liveness verdict in `internal/removal`, a watcher package that can only read

The session-record, job-entry and process-tree reading that `sessionState`,
`rereadLiveness`, `instanceHasLiveJob`, `instanceHasRecordedSession` and
`checkLiveness` do today moves behind one exported function in
`internal/removal`. It returns the same Unknown, Gone, Live or Unreadable
verdict for one unit, with the process tree's reading beside it rather than
folded in (Key Interfaces says why), and accepts a process listing taken
once per pass, and the reap pass is switched to call it in the same change. That changes
removal's call path, not its meaning, and the watcher never calls the koto
gate beneath it.

The function takes no instance lock and opens nothing inside an instance.
The watcher's working directory, open files and children stay outside every
instance and job directory, and its file-reading helper refuses any path
inside a registered instance.

The watcher itself is a new package, `internal/observe`, kept from acting
three ways a reviewer can read:

- A test fails the build if `internal/observe` imports any package that
  stops, resumes, retasks, destroys, dispatches or attaches to a session.
- Its only runner access is a two-method read-only interface, listing
  sessions and reading the version. The exec wrapper behind it refuses every
  argument vector besides `claude agents --json --all` and `claude --version`.
  The one other program the watcher runs is removal's own process listing
  (`lsof` on macOS; Linux reads `/proc`), reached only through the exported
  verdict and the existing `removal.Env`, never from `internal/observe`.
- Would-have actions are values in a closed list, with no code behind them.

#### Alternatives Considered

**Copying the liveness logic into the watcher.** Rejected: two meanings that
drift apart.

**Running `niwa reap --dry-run` as a subprocess each pass.** Rejected: it
takes instance locks, costs a process per pass, and a dry run's output isn't
an interface.

**Calling koto's session gate directly.** Rejected: the shared test is
niwa's, and koto's call path is already changing.

**A runtime flag that switches acting off.** Rejected: the code to act would
still be linked in and reachable.

### Decision 5: Waiting on a person, for dispatched sessions only

Resolved inline. The project's merge reviewer settled the rule on
2026-12-03, after the decisions above had shipped, and it first covered every
runner session on the host. DESIGN-session-watcher-accuracy narrowed it to
dispatched sessions; this section describes the rule as it stands.

A dispatched session standing on a prompt or a question waits for a person,
and a later alert needs that reading without a class table. The observer,
`niwa observe run`, records it on the first pass that can decide it, with no
elapsed-time test.

Key assumptions:

- `state.json` holds `block` (an object) while the runner holds a session on
  a pending question, `needs` (a non-empty string) while it needs a person's
  answer, and `needsAsk` while a question is open. A `state` or `tempo` of
  `blocked` with none of those is what the runner leaves after a refused
  question, so it is no evidence on its own.

#### Chosen: one flag on every session line, for dispatched sessions only

Every session line carries `waiting_on_person`, true when the session waits
on a person at that pass. A reader that wants every session waiting on a
person, such as a later alert, selects `kind == "session" and
waiting_on_person` and needs no class table. The flag is part of the reading,
so a pass that flips it writes a line.

A dispatched session keeps its finer class and gets the flag. The job-state
values are read for every row with a live process, not only idle ones, and
recorded in the line's sources as `job_block` (`block`, `needs`,
`state-blocked`, `none`, `no-entry` or `unreadable`) and `ask`. An
unreadable job state never sets the flag on its own, and it doesn't turn a
class the listing settled into can't tell.

The observer records dispatched sessions only. A runner session without a
marker, whether a person's own interactive session or a review session
`niwa watch` starts, is out of its scope: the observer reads nothing for it
and writes no line for it. Every line it writes has `watched: true`. An
older observer wrote lines with `watched: false`, and the classes "waiting
on a person" and "not waiting on a person", for sessions niwa didn't
dispatch; those lines still decode, and the summary counts no stop from
them.

#### Alternatives Considered

**Folding the permission-prompt and question classes into one "waiting on a
person" class.** Rejected: the PRD lets a class split but not merge, and the
later stuck rule needs a prompt told from a question.

**Recording sessions niwa didn't dispatch while they wait on a person.**
Shipped first, then withdrawn: it read a person's own sessions, and niwa
couldn't act on them anyway.

**Requiring the prompt to stand for some minutes first.** Rejected by the
decision: the state is the evidence, and a delay belongs to whatever reads
the record.

## Decision Outcome

The watcher is `niwa observe run`, a detached process niwa starts for itself.
It holds a lifetime lock that makes it one per host, works from
`~/.niwa/observer/`, and exits after the last dispatched session it watches
is finished or gone. Dispatch writes a marker and starts it. Every other
command finds a missing watcher with one lock probe and one directory read,
and starts it.

Every 120 seconds it reads the runner's session listing once and classifies
each dispatched session from the listing, `state.json`, the transcript tail
and the daemon log, in that order. Anything that doesn't line up is can't
tell. It reaches finished and gone only through removal's exported liveness
verdict, the same code reap now calls. It writes daily JSON Lines files with
full lines only when a reading changes, and people add corrections and
planted cases through their own commands into files beside the record.

The pieces depend on each other in one direction. The lock and the markers
make "one watcher, started by anything" cheap. The exported verdict lets the
classifier call a session gone without a second meaning of gone. The
change-only record makes a two-minute cadence fit the size bound. And
keeping the watcher in its own read-only package, with no acting code linked
in, is what lets the PRD's "acts on nothing" be checked by reading the code
instead of trusted.

This supersedes the keep-alive design's daemon-free rule for this one
process. The removal pass still runs inside niwa commands, and the watcher
never removes anything.

## Solution Architecture

### Overview

One host-level process reads four runner sources and niwa's own records.
It writes only under `~/.niwa/observer/`. Commands keep it alive, and
people read and annotate its record.

```
 niwa dispatch ──writes marker──▶ ~/.niwa/observer/watched/<session>.json
       │                                   ▲ removes on finished/gone
       └─spawn if lock free─┐              │
 any niwa command ──probe──▶ ~/.niwa/locks/o-observer.lock ◀─held─ niwa observe run
                                                                   │  every 120 s
        claude agents --json --all ────────────────────────────────┤
        ~/.claude/jobs/<id>/state.json, transcript tail ───────────┤ read only
        ~/.claude/daemon.log (last 4 MiB) ─────────────────────────┤
        removal.ReadLiveness(unit, procs) ─────────────────────────┤
                                                                   ▼
                                 ~/.niwa/observer/record/<day>.jsonl
 niwa observe correct / plant ─▶ corrections.jsonl, planted.jsonl
 niwa observe status / log / summary ◀── reads all of the above
```

### Components

- **`internal/observe`** (new): the pass loop, the classifier, the record
  writer and reader, and the summary. It imports only reading packages,
  checked by a dependency test.
- **`internal/observe/runner`** (new): the read-only runner interface and
  its exec wrapper, with the two allowed argument vectors and listing decode
  for every field the classifier uses. Fields it doesn't use are dropped,
  and an unknown value in a used field gives can't tell.
- **`internal/jobstate`** (new): the no-follow, owner-checked, size-capped
  `state.json` read that `readJobStateChecked` used to do inside package
  cli. It moves below cli so the watcher can use it without importing a
  package that acts. The job entry's decoded type, its lookup by session id
  and the session id check move with it, since removal's liveness reading
  needs them too; cli keeps its names for them as aliases.
- **`internal/observe/sources`** (new): the `state.json` reader (through
  `internal/jobstate`), the
  transcript tail reader (last 64 KiB, error and turn-end line types only,
  never message text), and the daemon log reader (reads the log's last
  4 MiB in a pass that has a stopped row to classify, keeps only lines
  naming a watched job id, and folds them into each job's last event). It
  keeps no offset: the log grows by a line or two per job event (one
  developer host's whole log was 1.26 MB after four and a half months of
  daily dispatching), so 4 MiB holds well over a year of it and a stopped
  job's settle is among the newest lines, and a reader with no saved state
  has nothing to lose or repair across a restart or a rotated log. A settle
  older than the window reads as no event, which can only leave a stopped
  row can't tell or let a done row with a clean turn end read finished.
- **`internal/removal`**: the exported liveness verdict described in
  Decision 4; reap switched to it. The agent session record reads and the
  writer-lock probe that verdict rests on move from cli into removal with
  it, unchanged, and cli keeps thin wrappers under the old names.
- **`internal/cli`**: the `niwa observe` command family (`status`, `log`,
  `summary`, `correct`, `plant`, and hidden `run`); the spawn helper, which
  detaches the way `startDetachedWorker` does (a new session, the process
  released) but runs in `~/.niwa/observer` and logs there, never in an
  instance; the missing check in
  `rootPersistentPreRun`; and dispatch writing the marker and spawning.
- **`internal/hostdir`**: the `observer/` directory and the lock name.

### Key Interfaces

- `removal.ReadLiveness(ctx, env, unit, procs) LivenessReading`: one unit's
  reading from its session record, job entry and process tree, where `procs`
  is a process listing taken once per pass and shared by every unit, with no
  lock and no file opened inside the instance. The reading carries the
  verdict reap acts on (`Liveness` and its reason) and, apart from it, the
  tree (`Tree`: quiet, busy or unreadable, with the evidence the removal
  rule would give for keeping a gone unit). The two stay apart because a
  session its runner still lists reads live whatever its tree, and the
  watcher's finished needs the tree of a session whose row is done. Reap
  takes the verdict with no listing; the watcher takes the tree.
- `runner.Reader`, with `List(ctx) (Listing, error)` and
  `Version(ctx) (string, error)`; nothing else.
- `observe.Classify(Snapshot) Reading`: a pure function from one session's
  source values to a class, a reason and a would-have action. A `Snapshot`
  is the decoded values only, so captured snapshots replay without a runner.
- Would-have actions, a closed list: `leave-alone` (working, turn ended,
  stopped on purpose, retired, can't tell), `unstick-dialog` (both dialog
  classes), `bring-back` (usage limit, after its reset time; failed request;
  process died), `forget` (finished, gone).
- The marker: `{session_id, dispatch_id, workspace_root, instance,
  dispatched_at}`. Records: a pass line `{t, kind:"pass", pid, runner,
  runner_path, counts, unchanged, unreadable}`, where `unreadable` is true
  only when that pass couldn't read the listing and every session read can't
  tell, and a session line `{t, kind:"session", session,
  workspace, instance, sources, class, state, reason, would}`, where `state`
  is the class's koto-derived state from the class table (`unknown` for
  can't tell). A correction `{t, kind:"correction", session, at, recorded,
  class, note}`, where `at` is the t of the session line that started the
  stop, `recorded` the class it was given, and `note` the person's optional
  reason. A planted case `{t, kind:"planted", session, class}`.

### Data Flow

1. `niwa dispatch` writes a Claude session's marker after the session mapping, then probes
   the lock. If it's free it spawns `niwa observe run` and prints nothing
   more; if the spawn fails it prints one line and the dispatch still
   succeeds.
2. The watcher takes the lock, reads the runner version, fills in markers
   from registered workspaces' dispatch mappings (`FillIn`, one listing),
   and runs a pass at once.
3. Each pass: one listing read; one process listing when any session needs a
   tree verdict; per session, the readings from Decision 2; full session
   lines for changes and one pass line; markers removed for finished or gone.
   The runner version is reread hourly and whenever the daemon log shows an
   upgrade.
4. With no markers left: final pass, `exiting` flag, one rescan, exit.
5. Any later niwa command: probe and directory read, and if markers exist
   with no watcher, one line, a spawn, then its own work.

## Implementation Approach

### Phase 1: Removal's exported verdict

Move the liveness reading into `internal/removal` behind one exported
function and switch reap to it, with no change in what reap removes. It goes
first because the classifier's finished and gone depend on it, and it stands
alone as a refactor.

Deliverables:

- `internal/removal/liveness.go` and tests showing reap's decisions are
  unchanged

### Phase 2: Classifier and sources, offline

The runner reader, the source readers and the pure classifier, tested by
replaying captured snapshots for every class and every can't tell reason.
Nothing runs on a host yet.

Deliverables:

- `internal/observe/runner`, `internal/observe/sources`, `observe.Classify`
- the snapshot fixtures, including disagreeing, missing and unknown values

### Phase 3: Record and the reading commands

The record writer with daily files, retention and compaction, and `niwa
observe log`, `status` and `summary`.

Deliverables:

- record writer and reader, `niwa observe log|status|summary`

### Phase 4: The process, the lock and the start paths

`niwa observe run`, the lifetime lock, markers, dispatch's spawn, the
every-command check, the exiting handshake, and the no-act dependency test.
This is the first phase that runs anything resident, and it only observes
and records.

Deliverables:

- `niwa observe run`, the spawn helper, the root check, the dispatch marker
- dependency and exec-allowlist tests

### Phase 5: Corrections, planted cases and the accuracy check

`niwa observe correct` and `plant`, the summary's four conditions, and a
functional test that plants the known cases on a test host.

Deliverables:

- `niwa observe correct|plant`, summary conditions, functional scenarios

## Security Considerations

The watcher is a resident process that runs as the user, reads state written
by other programs, and keeps a thirty-day record. It acts on nothing, which
limits what a wrong reading can cost, but it still handles untrusted input and
stores data that people will read.

Everything the watcher reads from the runner is treated as untrusted, because
a worker can shape its own job directory, state file, transcript and the log
lines about it. The state file is read with the existing checked rules: the
job directory must be a real directory, the file is opened without following a
symlink and without blocking, must be a regular file owned by the current
user, and is size capped. The transcript tail and the daemon log get the same
rules, with a per-pass cap on bytes read and on line length. The runner's
listing is decoded against a fixed list of fields with a size limit. Session
and job ids are accepted only as bare names, never as paths. Classes are
decided from structured line types and the job id, not from message text, so a
worker can't write words that move its own class. When any source is
unreadable, oversized, malformed or in disagreement, the session is recorded
as can't tell. Marker files are validated like any other input, and a marker's
workspace is checked against the registry before anything is read for it.

The watcher runs with the user's own privileges and signals no process. It
creates `~/.niwa/observer/` and everything under it with mode 0700 directories
and 0600 files, opens them without following symlinks, and refuses a tree that
another user owns or that is more permissive. Its only writes are appends to
the record, the corrections and planted files, marker removal, and retention
pruning, all inside that directory. Its working directory, open files and
children stay outside every instance and job directory, and its file helper
refuses any path inside a registered instance. It starts with an allowlisted
environment rather than a copy of the caller's, uses the resolved path of the
running niwa binary when it spawns itself, and puts a timeout on each runner
call and a time budget on each pass so a hung runner can't stall it. The
lifetime lock uses the existing flock helper, so a process that holds the lock
without running the watcher can stop observation but can't make the watcher
act.

The only runner program the watcher executes is `claude`, and only as
`agents --json --all` and `--version`; the only other program is removal's
process listing, run through the existing removal code. It resolves that binary the way dispatch does, once at
start and again when the runner upgrades, records the resolved path and
version in each pass line, and refuses a binary that is group- or world-
writable or owned by another user. It does not search a PATH inherited from
whichever command happened to start it. The watcher adds no third-party
dependency.

The record holds session ids, workspace and instance paths, and the source
values that decided each class. It never holds transcript text, prompts, tool
input or output, saved launch options, or environment values. Listing rows and
state files are reduced to an allowlist of scalar fields and bounded enum
values before anything is stored, and values the classifier doesn't use are
dropped rather than kept raw. Error text never quotes source content. Paths
and ids still reveal project names and layout, so the record is for the user
alone: the reading commands refuse a record tree that is not private, and
anyone copying or backing up the home directory copies the record too.
Corrections and planted cases are free text a person types and carry the same
sensitivity. Retention is thirty days of stops and 64 MiB, after which the
oldest data is compacted or deleted.

## Consequences

### Positive

- Every host with a dispatched session gets one observer with nothing
  installed, and a dead one comes back on the next niwa command.
- The acting work gets a record it can judge host by host before it acts,
  with corrections and planted cases built in.
- Removal's liveness meaning is now one exported function that reap and the
  watcher share.
- "Acts on nothing" can be checked by reading three things, not trusted.

### Negative

- niwa has a resident process for the first time, which the keep-alive
  design deliberately avoided.
- Four runner sources (the listing, job files, transcripts and the daemon
  log), three of them undocumented, change with runner
  releases, and each change can raise the can't tell share until a fixture
  catches up.
- Between a kill and the next niwa command, nothing watches. On a host where
  no command runs after a reboot, nothing watches until one does.
- The process scan for a tree verdict costs an `lsof` on macOS each pass in
  which any stopped session is watched.

### Mitigations

- The watcher is read-only, single and self-ending, and its resident cost is
  one listing read every two minutes.
- Unknown values and shapes give can't tell, not a wrong class, and the
  runner version on every pass ties a rise in can't tell to the release that
  caused it.
- Start at login is planned as an opt-in setting with the acting work. The
  record shows the gaps, because pass times stop.
- One process listing per pass is shared by every unit needing a verdict.
