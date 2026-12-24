---
schema: design/v1
status: Planned
problem: |
  A session niwa starts can declare, through koto, what it's waiting for and
  then stop. koto rings the session's wake file when a need it waits on is
  settled or a session it waits on finishes, but a ring reaches only a session
  with something watching that file, and a stopped session niwa started has
  nothing watching. Waits on a time or on a pull request's checks have no
  ring at all. So a session can sit stopped long after what it waited for
  happened, a question dialog can stand for a need already settled elsewhere,
  and niwa's removal can take a unit whose session is stopped on something
  only koto holds. niwa needs a pass that wakes these sessions, once each,
  without the session watcher's stuck-session act deciding anything.
decision: |
  A host daemon, `niwa wake run`, finds every dispatched worker and `niwa
  watch` review through registered workspaces' session mappings, reads each
  stopped session's koto wait through a new `[session.answers.waits]` table,
  computes pull-request checks itself, and delivers one turn per wait id
  through `retaskCore` under a new caller kind `wake`, claimed under the
  instance lock `retaskCore` already takes. A per-host switch, `niwa wake
  on`, starts off; while it's off every wake is recorded and shown as held.
  Stopping a session on an open question dialog stays behind `niwa observe
  arm` and ships only if a VM probe passes. The removal keep reads the same
  table when it judges a unit. koto learns the wake program from a launch
  variable its start hook records, names it as what ends signal-less `time`
  and `checks` items, and refuses items nothing would end.
rationale: |
  Reusing `retaskCore` and its lock makes once-per-wait an exclusion every
  existing wake path already honours, instead of a second lock that callers
  could skip. Reading through the workspace's answer seam keeps niwa from
  calling koto and keeps the trust rule koto's own read uses. A separate
  daemon covers reviews, which the observer's markers never see, without
  changing the observer's scope or budget. Separating the wake switch from
  the arm lets idle wakes run on a host the owner confirmed, while the one
  act that declines an open call keeps the stricter gate. Crash recovery is
  at most once, trading a rare lost wake for never sending two.
---

# DESIGN: The wake pass

## Status

Planned

## Context and Problem Statement

koto's declared waits (koto v0.56.0) let a session record what it's waiting
for before it stops: other sessions, needs it raised, a time, a pull
request's checks, an outside event, a background task, or the owner's next
instruction. `koto wait show --harness-session <id> --format v1` reads the
record back. It gives the wait's id, its items, each item's `met` state where
koto can compute it (`time`, `need` and `session` items; `checks` and `event`
read `"unknown"`), whether the stop is `armed` and why, the `activity_hook`
that says whether a reader may trust the record, and `ended_at` once the
wait is over. A wait recorded from the host with `--ended-by-host <program>`
reads `activity_hook: host` and `ended_by: <program>`, and the program
promises to end that wait before any turn it sends.

koto's ring is the only wake there is today. `koto decisions answer` rings
the raiser's wake file, and a session's terminal tick rings the sessions
waiting on it. A ring is a line in `<koto home>/wakes/<session>` and carries
no content. It reaches a session only if that session runs a listener, such
as a `koto request watch` background task. A worker that declares its wait
and ends its turn usually has none. A session niwa resumes never has one, and
neither does a review session `niwa watch` staged. Waits on a time or on a
pull request's checks get no ring at all: koto accepts them with no signal
and reads the stop as unarmed.

niwa already has the parts a wake needs, but none of them does this job:

- **`retaskCore`** (`internal/cli/retask.go`) delivers a turn into a stopped
  session under its own id and saved options. It runs a hold check, PreStop,
  the stop and settle, PreWake, PreDeliver, the ledger entry, and then
  `claude --bg --resume <id> -- <prompt>`. It serves caller kinds `cli`,
  `watch`, `observe` and `authority-change`. A stopped session whose job
  entry still stands is woken without a stop.
- **The session watcher** (`niwa observe run`, every 120 seconds) watches
  dispatched sessions through markers in `~/.niwa/observer/watched/`. Its
  acting side stops a session standing on a dialog and wakes it, only on a
  host a person armed with `niwa observe arm`. It never acts on a session
  that's merely idle, and it never acts on a review session.
- **The workspace answers seam** lets a workspace configure commands under
  `[session.answers.*]` that tell niwa a session's mode and its open needs.
  The needs answer (in review) passes koto's `wait show` document through a
  wrapper, so niwa reads koto without naming it.
- **The removal keep** (`internal/removal/session_keep.go`) holds units for a
  session's mode and for niwa's own wait record, dated or undated, and fails
  closed to "could not check".
- **Session mappings** (`.niwa/sessions/` in each workspace) record every
  session niwa launched. The watch-session-roles design adds origin `watch`
  and a reap key for review sessions, and says the wake finds reviews through
  those mappings, never through an observer marker. It also says any turn
  into a review must go through `retaskCore`, under `watch`,
  `review-followup` or the wake's own caller kind, and that a review's host
  wait (`--ended-by-host niwa`) must be cleared before the turn.

The question guard in shirabe refuses a question dialog in a turn no person
typed. It reads niwa's session-state ledger and accepts entries of kind
`retask`, `watch-continue`, `resume` and `observe`. Any other kind makes the
ledger unreadable to it.

This design adds the wake pass: a periodic pass on each host that finds every
stopped session niwa started, reads its wait through the workspace's seam,
and delivers one turn per wait record once an item is met. It also covers
clearing a question dialog for a need settled elsewhere, a removal keep for
waits only koto holds, and the koto change that makes every wait item name
what will end it.

## Decision Drivers

These are fixed by the requirements and by rulings already made:

- **Every session niwa started.** Dispatched workers and `niwa watch`
  reviews, found through session mappings and reap keys. No session niwa
  didn't start, and never through the observer's dispatched marker.
- **An idle wake isn't the acting side.** A turn delivered to a stopped
  session, one with no live process, on a met wait needs no `niwa observe
  arm`. It runs behind its own per-host switch, `niwa wake on` and `niwa wake
  off`, which starts off. Turning it on is the owner's confirmation, for that
  host, of the risk of niwa resuming sessions that run without a sandbox.
  While it's off, a wake that would be sent is recorded as held with that
  reason, and owner-facing reads show the session as held, never as armed.
- **Any wake that stops a session first stays behind the arm.** This is the
  rule agreed with the session watcher. A wake that would have to stop a
  live session runs only on a host whose acting side is armed. Dialog
  clearing is such a wake. The one exception is a live idle session with
  nothing in flight: the owner accepts that stop separately, in the terms
  `niwa wake on` shows, and it runs only under those terms (see "A live idle
  session" below). Any other live idle session waits until its process ends.
- **Limits that stand.** Never wake a session stopped on purpose, one of a
  unit marked over, one whose harness job is gone, or one a person typed in
  within the last 15 minutes. A session is stopped on purpose when its
  newest stop note was written by `niwa stop` after the transcript's last
  turn (Decision 3 adds who wrote the note).
- **Once per wait record.** At most one turn per koto wait id, across double
  settlements, repeated rings, later passes and concurrent passes.
- **Bound.** A wake lands within the pass interval plus one minute of the
  item being met. The default interval is two minutes.
- **Budget.** Fifty stopped sessions' waits are read within 60 seconds.
  Sessions not reached go first next pass.
- **Can't tell wakes nothing.** A failed, timed-out or mismatched read, or
  an untrusted wait, is recorded as "can't tell", never as "no wait".
- **The wake pass reads koto through the workspace.** It and the removal
  keep call no koto command themselves, and koto's side calls no niwa
  command.
- **Through `retaskCore`.** Every wake turn goes through it, so the review
  guard and every other check apply.
- **The guard reads the turn as a program's.** The wake's ledger entry has
  to be one the question guard already reads.
- **No free text in the turn.** The turn names the wait, the met items and a
  need's chosen option, and tells the session to read a free-text answer
  where it raised the need.
- **koto's refusal.** A signal-less `event` item is refused at template
  compile and at `wait set`. A signal-less `time` or `checks` item is refused
  at `wait set` unless a program that runs a wake pass started the session,
  in which case the record names that program as what ends it.
- **Probes run in a local VM**, never on the host.

## Considered Options

### Decision 1: Where the pass runs, how it finds sessions, how it reads them

The pass has to reach every session niwa started, dispatched workers and
reviews alike, every two minutes. The session watcher already runs a host
process on that cycle, but its lifetime is keyed to observer markers. Every
niwa command's root hook does one directory read of
`~/.niwa/observer/watched/`, and the watcher exits after a pass that leaves no
marker. Reviews never get a marker. `retaskCore` already classifies a session
from one runner listing, Claude Code's job state, whether a live process
backs the job, and the transcript's open calls, and it reads them all again
under its lock at delivery.

Key assumptions:

- Losing the daemon at reboot until the next niwa command starts it is
  acceptable, as it already is for the session watcher.
- The pass runs whether the wake switch is on or off, since a held wake has
  to be recorded. The switch gates delivery, not the pass.

#### Chosen: A separate `niwa wake run` daemon that walks registry mappings and reads sessions the way retask does

The pass runs in its own host process, `niwa wake run`, under its own
lifetime lock (`~/.niwa/locks/o-wake.lock`) with its own `exiting` and
`spawned` files. The observer's lifecycle handshake in
`internal/observe/lifecycle.go` (lock probe, exiting flag, spawned stamp,
second look before exit) moves into a shared helper that both daemons use.

Its reason to run is one host stamp, `~/.niwa/wake/needed`, touched by every
path that writes or revives a `dispatch` or `watch` mapping: dispatch, the
watch pass that writes a review's mapping, resume and retask. Every niwa
command's root hook checks it beside the watcher's restart check. With no
stamp that costs one stat. With a stamp, the hook probes the lock and starts
the daemon the way it starts the watcher. The stamp only means "start the
daemon"; it's never how a session is found. The daemon exits after a pass
that finds no mapped session whose harness job Claude Code still lists, and
removes the stamp in the same exiting-then-second-look order the observer
uses.

Each pass:

1. Reads `[registry.*]` for the host's workspaces, then each workspace's
   session mappings, keeping origin `dispatch` and `watch` and resolving each
   one's reap key. Mappings with no origin, and observer markers, are never
   read. A workspace whose store can't be read is recorded as can't tell.
2. Reads one runner listing for the whole pass, and drops mappings whose
   harness job is gone.
3. Classifies each remaining session with the reading `retaskCore` uses.
   Stopped with its job entry is an idle-wake candidate. Live idle is
   waiting for its process to end (below). Live busy is working, and is
   skipped. Live waiting (a permission prompt, `AskUserQuestion` or
   `ExitPlanMode`) is stop-first, acted on only when Decision 4's conditions
   hold. An unknown status, an unreadable job state or a stray reads as
   can't tell.
4. Applies the standing limits, reads each candidate's wait (Decision 2)
   within the 60-second budget, oldest-unreached first, and delivers through
   `retaskCore` (Decision 3), which reads and classifies everything again
   under its lock. So the pass's reading is advisory, and a mismatch at
   delivery is a refusal the pass records.

*Meeting the bound.* The interval runs start to start, so a slow pass
doesn't push the next one back. Reads and deliveries each run up to eight at
a time, and each delivery takes its own instance's lock, so wakes in
different instances don't wait on each other. A delivery to a stopped
session is one `claude --bg --resume` plus `retaskCore`'s check that the
wake took, which is bounded at 20 seconds, so about 21 seconds at most.
Fifty reads at under a second each take about seven seconds eight at a time.
So eight wakes due in the same pass land within a minute of the pass
starting, and within the interval plus one minute of the item being met.
Serially, 50 deliveries would take over fifteen minutes. That's why they
aren't serial. A pass with more due wakes than its minute holds delivers the
oldest-met first, logs the rest `deferred`, and puts them first in the next
pass, so the bound stretches by one interval for each further eight, and
the log shows it.

A session whose process stays up after its turn may have something running:
a background shell, a `Monitor`, or a listener such as `koto request watch`.
Claude Code's documentation says background shells and subagents carry over
a `claude stop` into the resumed session, while a `Monitor` and a subagent's
own shells stop; niwa hasn't shown that live, so it doesn't count on any of
it. A session that declared a wait on `{task, time}` could have the very
task it waits on stopped. A session whose shell keeps it up can be listed
`shell` rather than `idle`.

**A live idle session.** The wake pass stops a live idle session and resumes
it with its turn, the way `niwa retask` does, only when all of these hold:

- the switch was turned on under the current terms, which say so (a switch
  file with older terms keeps the behaviour below, and `niwa wake status`
  says to run `niwa wake on` again);
- no unconfirmed stop blocks stops on the host (below);
- the listing reads idle, and the job state states both in-flight counts,
  tasks and queued, and each is 0. A missing count, a self-wake (which
  counts as a task) or a done session with no counts doesn't qualify;
- every limit passes, the 15-minute quiet period included;
- the session isn't a niwa watch review;
- retask's own checks of the transcript, the hooks and the trust pass before
  the stop;
- the same facts read the same again under the instance lock right before
  the stop, both in retaskCore's own guard and in the wake's last read.

Once stopped, the session is always resumed: the limits and the switch
aren't read again, since a message that reached it after the last read is a
turn the stop cut short, still in the transcript. The transcript's last turn
is read before and after the stop; when it changed, the record and log line
say the stop cut a turn short. A stop whose turn can't be confirmed writes
`~/.niwa/wake/stops-blocked`, alerts a person whatever the switch says, and
blocks further stops of live sessions on the host until a person runs `niwa
wake on` again; ended sessions are still woken. The turn may have arrived,
so no pass sends that session the same wait again on its own: the hold
stands until a person runs `niwa wake on`. If Claude Code refuses to start
the session again because it doesn't trust the directory, the turn isn't
sent again: it's saved and arrives when the session next starts, and the
status and alert say so. A block written when the switch couldn't be read
carries no on_at and stands until `niwa wake on`. A block that can't be
written halts stops for the rest of the pass only, and the alert says so;
nothing holds a later pass then, so a host whose wake directory can't be
written isn't safe for the switch. A refusal retask makes before any stop that no
later pass can clear (`transcript-dir-gone`, `hooks-missing`,
`dir-not-trusted`) is held with that word and alerted.

Any other live idle session with a met wait is recorded `held` with reason
`running`, by the wake's PreStop under the instance lock (Decision 3), and
nothing is stopped.
`niwa sessions --json` shows `wake: {state: "held", reason: "running"}`, and
`niwa wake status` prints "held: still running; woken once its process
ends". When the process ends, the session reads stopped with its job entry,
and the next pass wakes it on the switch alone. A `task` item ends when the
harness notifies the session, and a `need` or `session` item reaches a
listener through koto's ring.

Live idle processes do stay up: the session watcher already has a class for
a turn that ended with the process idle. A session running a persistent
`Monitor` or listener, with a met `time` or `checks` item, gets no ring and
may never end. Held as `running` alone, it would never be woken and nothing
would say so. Two things cover that:

- *Running too long raises the lost-wake alert.* When a session has been
  held as `running` for three intervals with an item of the same wait still
  met, the wake's PreStop marks the record `running-overdue` and the pass
  raises the lost-wake alert for it (Decision 3), once per wait id. `niwa
  wake status` shows it as "held: still running past three passes with a
  met wait", with what the owner can do: look at the session and end what
  keeps it running, or let it go on, since it's working; send the turn by
  hand with `niwa retask`, which stops the session and kills its background
  work, as retask always has; or end the session with `niwa stop`. The pass
  itself still never stops it.
- *A session kept up by a background task gets its own hold.* The probe
  below found that Claude Code lists a session with a background shell or a
  `Monitor` running after its turn as busy, not live idle, so retask's path
  refuses it busy and the `running` hold never covered it. When that
  refusal comes, the pass reads the session again under the instance lock:
  the listing (busy or shell, under its own short id, a live process), the
  job state (tempo idle, nothing awaiting a person, every in-flight kind a
  background shell or a `Monitor`, nothing queued) and the transcript (a
  clean turn end with no call open). When all agree and an item of the wait
  is still met, the record is held `kept-up`. Six minutes later, for the
  same wait, it's marked `kept-up-overdue` and a person is alerted once per
  wait id. The pass never stops it, since the stop would kill the task. A
  niwa watch review isn't held this way; its idle case is covered by the
  `running-overdue` alert for now.
- *Two limits of the six-minute clock.* A session that switches between
  `kept-up` and `running`, as when its `Monitor` ends while the process stays
  up, starts the clock again, so its alert can come up to about six minutes
  later. A pass that reads the session busy mid-turn leaves the `kept-up`
  record and its clock as they are, so a session that did a turn between two
  `kept-up` passes can be alerted overdue sooner than six minutes after that
  turn. That's harmless while the wait is met.
- *The overdue and wake-limit alerts follow the switch.* They tell a person
  a wake is waiting, which means nothing on a host where nobody turned the
  wake pass on, so with the switch off they're neither sent nor marked. The
  holds are still recorded. The lost-wake alert for a wake claimed while the
  switch was on goes out whatever the switch says now.
- *A probe of the process lifetime.* Whether, and when, Claude Code ends a
  background job's process after its turn is recorded behaviour, not
  documented, so it's checked in a local VM on the pinned version, never on
  the host. Three background jobs end their turns cleanly: one with nothing
  running, one with a background shell still running, and one with a
  `Monitor` still running. The probe records, for each, whether the process
  ends, how long after the turn it ends, and what the listing and job state
  read in between. Its results set how often `running` is expected, and
  whether three intervals is the right wait before the alert. A result that
  shows a job with nothing running staying up changes no code path, since
  that case is already held and alerted, but it goes in the guide. Its
  result for the background shell and `Monitor` jobs, listed busy, is what
  the `kept-up` hold above answers.

The only stop the pass makes is dialog clearing (Decision 4), behind the
arm.

The 15-minute quiet period reads the same "a person's turn" fact the removal
keep's activity window already reads from the transcript, with a 15-minute
window instead of 72 hours. That read moves into one shared function,
`scanPersonTurn`, used by both, so the two can't disagree about what counts
as a person typing. They differ on one unknown. When the person's turn could
only sit before the part of a long transcript that was read, the wake pass
takes the quiet period as over once everything it read that could be a
person's, and the first dated line, are as old as the quiet period
(`activity.QuietBeyondRead`).

#### Alternatives Considered

- **A second loop inside the observer process.** Rejected. The observer's
  start check and exit rule are keyed to dispatched-session markers, so
  covering reviews means a registry and mapping walk inside every command's
  hook, or a marker for reviews, which the drivers forbid as the finding
  route. It would also queue the wake's 60-second budget behind the
  observer's 30-second one in a single loop, and tie the wake to a process
  whose documented scope is dispatched sessions.
- **Riding `niwa watch --scheduled` timers.** Rejected. Those timers are per
  workspace and opt-in, default to five minutes, which misses the bound, and
  aren't available on macOS yet.

### Decision 2: How the pass and the removal keep read a session's wait

Both need a session's koto wait: its id, its items, each item's `met`, whether
the record can be trusted, and whether it has ended. Neither may call koto.
The workspace's needs answer, now in review, already runs a wrapper that
`exec`s `koto wait show --harness-session "$session" --format v1`, but niwa's
needs reader trusts only `activity_hook: seen`, and the wake must also trust a
review's `host` wait that niwa recorded. koto reads every `checks` item as
`"unknown"`, because it can't see CI.

Key assumptions:

- One wrapper run takes well under a second, so 50 sessions fit the 60-second
  budget with room for forge reads.
- A `checks` item is met when every check it names has completed on the pull
  request's current head, whatever the conclusion, or the pull request is
  merged or closed.
- The host has the GitHub token niwa already resolves for its forge reads.
  Without it, `checks` items stay unknown and wake nothing.

#### Chosen: A `[session.answers.waits]` table on koto's document, with niwa computing `checks` and removal asking afresh

A new `[session.answers.waits]` table takes the same keys as the other answer
tables (`command`, `timeout`, `path`, `env`, `secrets`; `final_say` refused).
The request is the common fields the other answer tables send, with
`question` set to `waits` and the session field set to the running session
id, the id koto records the wait under. The document
is koto's `wait show` v1 read, unchanged, so the needs wrapper serves both
tables as written. Without the table nothing reads koto: the pass has nothing
to act on, and the removal keep decides from niwa's own wait record exactly as
it does today, with no error.

One reader, `readWaits`, reads `v`, `error`, `armed`, `reason`, `wait.id`,
`wait.recorded_at`, `wait.harness_session`, `wait.activity_hook`,
`wait.ended_by`,
`wait.ended_at`, and each item's `kind`, `met`, `at`, `needs`, `ref` and
`checks`. It ignores every other key. It returns one of three answers:

- **No wait.** `wait` is null for the asked session, or the wait has
  `ended_at` set.
- **Wait in effect.** `ended_at` is null, `harness_session` is the asked id,
  `id` is non-empty, and `activity_hook` is `seen`, or `host` with `ended_by`
  `niwa`.
- **Can't tell.** A failed run, a timeout, a document over 64 KiB or not a
  single JSON object, an error object, a `v` other than 1, a wait naming
  another session, a missing id, an `unseen` or unknown hook, or a `host`
  wait another program ended. Can't tell is never read as no wait.

For a wait in effect, niwa evaluates each `checks` item itself through a new
reader in `internal/github`, since it has none today. It accepts only a
strictly parsed
`https://github.com/<owner>/<repo>/pull/<n>` and validates the coordinates as
its other forge reads do. The repository must also be one the session's
workspace configuration declares. Any other pull request stays unknown, so a
session can't use the person's token to learn about repositories outside its
workspace. A bare commit names no repository and stays unknown.

The reader, `PullChecks`, reads the pull request's state and head, then the
check runs and the combined commit status at that head. Some tokens can't
read checks at all: under a fine-grained token, GitHub answers the check-runs
API and GraphQL's `statusCheckRollup` with 403 "Resource not accessible" on
some repositories, while Actions runs, their jobs and commit statuses still
answer. On that 403 the reader falls back to the Actions runs at the head,
each run's jobs (the latest attempt of each job name), and the combined
status, the same fallback shirabe's own checks reader uses. Each source gives
names with a completed-or-not state. A named check is complete when an entry
of that name has completed, and a run still in progress counts as not
complete, since it may not have listed every job yet. A check the item names
that no source lists is unknown. Any other refusal, a rate limit or a 5xx
leaves the item unknown for this pass.

Results are cached per pull request for the pass, each forge read has its own
short timeout, and all of it counts against the 60-second budget. An unknown
item is simply not met. It never turns the whole read into can't tell, and it
never wakes anything. koto's own `met` for `time`, `need` and `session` items
is taken as given. A wait with any item met is woken, not only one with every
item met. A wait lists what would each move the session on, so the session
decides what to do with the item that came true.

The removal keep asks the same table when it judges a unit, inside
`unitSessionFacts`, on the unit's existing 20-second answer gate, and again
in the re-read before removal. It shares the reader code but not the pass's
result, and it never calls the forge, since any wait in effect keeps the unit
whatever its items say. A new `SessionFacts.KotoWait` feeds two keeps in
`sessionKeeps`, beside niwa's own wait-record keep:

- A wait in effect gives `KeepHeld`, "held by session <id>: koto wait
  <wait-id>", through `datedKeep`. The date is fixed by the wait, not by the
  run: the earliest `time` item's `at` when there is one, and otherwise the
  wait's own `recorded_at` plus `KeepReview`. A date taken from the run time
  would move with every run and never come due, so the unit would be kept
  forever. A missing or unparseable `recorded_at` gives `datedKeep` a zero
  date, which it already reads as due.
- Can't tell gives `KeepCouldNotCheck`, "session <id>: can't tell its koto
  wait (<reason>)", reviewed `AnswerReview` after the ask, as the mode
  command's can't-tell keep is.

#### Alternatives Considered

- **Reuse the needs table and widen its reader.** Rejected. Its trust rule
  would refuse every review's host wait, changing it reaches into a contract
  still in review, and a workspace that configures dialog handling would turn
  on koto-driven wakes and removal keeps without meaning to.
- **Let the workspace wrapper fill in `checks`.** Rejected. koto records the
  wake program as what ends a signal-less `checks` wait, so every workspace
  would have to write its own CI reads to keep niwa's promise, and niwa could
  no longer tell koto's `met` from the wrapper's.
- **Let koto evaluate `checks`.** Rejected, because koto can't see CI.
- **Removal reuses the pass's last read.** Rejected. It would judge a unit on
  a read up to an interval old, or on none when the wake is off, and it would
  break the re-read before removal.

### Decision 3: How a wake is delivered and recorded

`retaskCore` takes the session's instance lock before it reads anything and
holds it through PostCommit. It reads the worker again under that lock, runs
the caller's PreStop, PreWake and PreDeliver hooks, and writes the
session-state ledger entry as the last step before delivery. The ledger has a
closed set of kinds. A new one would make shirabe's question guard read the
whole ledger as unreadable, and an older niwa would refuse the file. That's
why `authority-change` already records a plain `retask` entry.

Key assumptions:

- koto never reuses a wait id or reactivates an ended wait. A new `wait set`
  ends the old wait as `replaced` and mints a new id.
- Each host has its own home directory. A record from another host makes the
  run refuse with `concurrency`.
- The question guard reads only v1 session-state files. On a session whose
  file has moved to v2, every niwa wake's ledger entry, not just this one's,
  reads to the guard as can't tell, never as a person's turn.

#### Chosen: A per-session wake record claimed last in PreDeliver under the instance lock, delivered as caller kind `wake` with a plain `retask` ledger entry

*Caller kind.* `retaskCore` gains caller kind `wake`. Its deliverer accepts
`stoppedWithEntry`, and `liveWaiting` only under Decision 4's conditions,
which the wake's PreStop checks. It never accepts `liveBusy`. It accepts
`liveIdle` only so that the wake's PreStop can write the record `held` with
reason `running` under the lock, and that PreStop always refuses it. As a
second guard, `retaskCore`'s stop step refuses for kind `wake` unless the
state is `liveWaiting`, so no change to the hook can make the pass stop an
idle session.
The kind joins the lock-holder names (holder `niwa wake`) and the review
guard's allow list. `retaskLedgerKind` maps it to `LedgerKindRetask`, with an
explicit case and a comment saying why, as `authority-change` has. Where the
wake came from lives in the wake record and log, not in the ledger.

*Two kinds of target.* A dispatched worker and a review have different
records, and the wake builds the `workerView` each one's own path builds:

- **A dispatched worker** is read through its launch record, as `niwa
  retask` reads it, with `Record` set and re-read under the lock. The saved
  options and policy checks before the stop and the drift check after the
  wake run for it. `runsOptionChecks` becomes a test on the caller and the
  view: the kinds it names today, or kind `wake` with a launch record.
- **A `niwa watch` review** has no launch record. It has the staged record
  watch wrote when it staged the review, found through the review's session
  mapping. The wake builds the view exactly as `watch_continue.go` does:
  `Staged` set to that record, `Record` nil, the Claude launch spec, the
  dispatch unset list, and credentials withheld. With `Record` nil,
  `checkOptionsAndPolicy` would refuse `invalid-record`, so the wake doesn't
  run it for a review. `retaskCore`'s first step, the review guard, stands in
  for it: before any lock it checks the staged record's session id, the
  saved options against the record's launch options digest, and the instance
  settings against its settings digest. Each refusal is recorded as a hold
  under the guard's own word. The wake's PreStop then re-reads the staged
  record under the lock and refuses if the session id, short id, instance,
  dispatched head or either digest changed, or if a watch continuation is
  pending on it (`ContinuationHalted` set). It runs watch's liveness check
  and its saved-options check (`CheckReviewSavedOptions`), then
  `reviewWakePrecheck`, which checks the review settings sources, the
  settings files against the staged digest, the staged digest itself and the
  review secrets. Its PreWake runs the review wake gate, which re-applies the
  review settings and refuses a digest that changed anywhere else, then saves
  the staged record with the digest after the re-apply. Unlike watch, it
  moves no head. The review is woken on the head it was reviewing. The pass
  reads the pull request's head before the lock, and if it has moved past
  that one, the wake is held `head-moved`. `niwa watch`'s own continuation
  sends the re-review turn for the new head, and the first pass after that
  sends the wake. The same read says whether the pull request is merged or
  closed, which holds the wake `pull-closed`.

The pieces of watch's continuation the wake reuses (the staged record read,
the precheck, the gate) move behind functions both callers call, so a change
to watch's checks reaches the wake too.

*Record.* One file per session at
`~/.niwa/wake/sessions/<launch-session-id>.json`, with schema
`niwa.wake.record/v1`. It's mode 0600 in a 0700 directory, written by temp
file and rename, and read strictly with a size cap. The key is the launch
session id, so a resume under a new running id keeps the same file. The file
holds the current wait: `wait_id`, `running_session_id`, `instance`, `state`
(`held`, `claimed`, `delivered`, `sent-unconfirmed`, `refused` or `spent`),
`reason`, `met`, `held_since`, `claimed_at` and `settled_at`. A record whose
`wait_id` differs from the wait just read belongs to a wait koto has ended or
replaced, so it's overwritten, after the crash rule below settles it if it
was `claimed`. The launch session id must match niwa's session-id grammar
before it's used as a file name. The removal step that deletes a session's
mapping also deletes its wake record, under the same instance lock, so a
reaped instance leaves none.

*Stopped on purpose.* niwa can't tell a person's stop from Claude Code's
listing. The daemon settles a job "killed" both for a stop and for a job that
ended its turn cleanly, which is how most sessions with a wait end. So niwa
records it. The stop note `retaskCore` already writes gains an additive `by`
field, and `niwa stop` writes a stop note too, with `by: "niwa stop"`.
`retaskCore`'s own notes carry its caller kind. A session is stopped on
purpose when its newest stop note says `niwa stop` and is newer than the
transcript's last turn. A person's next turn makes it older, which ends the
hold. A plain `claude stop` leaves no note and can't be told from a clean
end. The guide says to use `niwa stop` to keep a session from being woken.

The waits command is asked about the running session id, since that's the id
koto's start hook records the wait under. The record keeps both ids.

*Once per wait.* The exclusion is the instance lock `retaskCore` already
takes. A person's `niwa retask`, the observer, watch and authority change all
take it too. Every write to a wake record happens under it, with no
exception. The pass itself never writes a record. It only calls
`retaskCore`, and every record write is made by the wake's hooks (PreStop,
PreDeliver, PostCommit), which run under the lock, or by removal while it
holds the same lock. The store's write function takes a value only the
hook context can supply, and a test fails if any other code path writes a
record. The claim is the last step of PreDeliver, after every re-read. A
later run that finds `claimed`, `delivered` or `sent-unconfirmed` for the
same wait id refuses with `already-woken`, and no write can replace those
states except PostCommit settling its own claim, the crash rule below, or a
newer wait id. A host pass lock that skips when held stops two passes from
repeating each other's reads. `niwa wake run` started by hand skips it, and
correctness doesn't depend on it.

*Wake limit.* Once per wait doesn't bound a session that keeps declaring new
waits that are already met. The record counts wakes since the session's last
person's turn. At ten, the session is held with reason `wake-limit` and shown
held until a person types in it, which resets the count. The count is read
again in PreStop and in PreDeliver, so two runs can't both pass it.

*Re-reads before the stop, and again before the claim.* The wake's PreStop
runs under the lock before any stop, for every target, stopped or not
(`retaskCore` runs a non-CLI caller's PreStop in both cases). It reads again:

- the wake switch, strictly;
- the wait through the workspace seam, which must have the same id, not be
  ended, have at least one item still met, and still be trusted;
- the session's limits: not stopped on purpose, unit not over, job entry
  present, no person's turn in the last 15 minutes, and under the wake limit;
- for a review, watch's checks above;
- for a stop-first wake, the arm and Decision 4's conditions.

So nothing the pass read is trusted at the stop, and a refusal here costs
the session nothing. PreDeliver then makes the final reads, after the stop
for a stop-first wake: the switch, the wait (same id, not ended, an item
still met), the 15-minute quiet period and the wake limit, and for a stop,
Decision 4's dialog conditions. Then it claims. A failed or mismatched read
at either point refuses, records can't tell or the reason, and claims
nothing, so a later pass may try again.

*Reviews.* A `niwa watch` review's wait is host-attested with
`--ended-by-host niwa`, so something has to end it in koto once the review
has its turn. The clear came with the need path in
`DESIGN-watch-session-roles.md`, and it is the last step of the wake's
PreDeliver, right after the claim, through the same function a follow-up's
and a continuation's PreDeliver run. `retaskCore` has no hook between
PreDeliver and the ledger entry, and needs none. If the clear fails with
the same wait still standing, PreDeliver refuses, PostCommit releases the
claim, and nothing is sent. An idle wake of any other session ends nothing
in koto, because the worker's own hook ends the wait when the turn runs.

*A refusal after the claim.* `retaskCore` tells PostCommit about any refusal
from PreDeliver on, the pending authority notice and the ledger append
included. On a refused result PostCommit puts the record back to its state
before the claim and logs `refused`, so a later pass may try again. For a
review whose host wait that clear already ended, or where niwa can't tell
whether it ended, there's nothing left to try, since koto won't record a
wait on a settled need again: the record becomes `spent` with reason
`wait-cleared-unsent` or `wait-clear-unknown`, the wake limit isn't
counted, a person is alerted (when an alert route is set) to send the turn
by hand with `niwa retask`, and `niwa wake status` says so.

*Crash between claim and delivery.* A run that holds the instance lock and
finds `claimed` for the same wait id knows the claimer died, since a live
claimer would still hold the lock. The record becomes `spent` and the log
gets `outcome-lost`. Recovery is at most once: a crash can lose a wake, but
can never send a second one.

A lost wake is acted on, not only shown. The pass raises it to a person
through the session watcher's alert route (`internal/observe/alert.go`), the
route `niwa observe alert set` keeps. The send moves behind a function both
daemons call, so the wake uses the route and its fault kinds. Its alerts
always withhold session text, and the wake keeps its own marks of what it
sent rather than observe's alert store, whose repeats and cleared messages
belong to a wait on a person. The alert says which session lost a wake for
which wait and that `niwa retask` will deliver one by hand. It goes out once
per lost wait id, kept in the wake's alert marks under `~/.niwa/wake/`, and
gets no repeats, since nothing ends it
but a person. A session held at the wake limit raises the same kind of
alert, and so does one held as `running` for three intervals with a met
item (Decision 1).
With no route set, the loss stays in `niwa wake status`, `niwa sessions
--json` and the log, and the status line says no route is set.

*The switch.* `niwa wake on` and `niwa wake off` write and remove a strict,
person-attributed marker at `~/.niwa/wake/on`, modelled on the observer's
armed marker. It's written by rename, refused unless a person runs it at a
terminal, and never rewritten by the pass. A missing or unreadable marker
reads as off. While it's off, the pass still calls `retaskCore` for a
session with a met wait. The wake's PreStop reads the switch first, under the
lock, writes the record `held` with reason `switch-off` and the met items,
and refuses before anything is stopped or sent. So a held write is made under
the lock like every other, and can't overwrite a claim or a delivery for the
same wait id. If the switch goes off between PreStop and PreDeliver,
PreDeliver refuses `switch-off` and writes `held` the same way.

The switch marker is also the file koto checks to decide whether a watcher
signal arms a stop (Decision 5), so koto's own read agrees with the switch
without niwa writing anything else or calling koto.

*Owner-facing reads.* `niwa sessions --json` gains an optional `wake` object,
`{state, reason, wait_id, since}`, read from the record with no koto read. A
record that fails the strict read shows `state: unknown`, never armed. A
reader that shows a session's wait, such as a desktop window, reads this
object ahead of koto's `armed`, so a held wake reads as held with its reason,
never as armed. `niwa wake status` prints the switch, who set it and when,
and each session's `wake` state.

*Log.* `niwa wake log` prints `~/.niwa/wake/log.jsonl`, one
`niwa.wake.log/v1` object per line: `at`, `event` (`held`, `claimed`,
`delivered`, `sent-unconfirmed`, `refused`, `outcome-lost`, `alerted`,
`cant-tell`, `skipped`, `deferred`, `pass-gap`), `wait_id`,
`session_id`, `workspace`, `reason`, `met` and `outcome`. A `pass-gap` line
records a pass that started later than one interval plus a minute after the
last, with both times. The log has one leaf lock, held only for the append and
size-based rotation. If that lock times out, a log line is lost, never a
wake. Readers take no lock and skip a torn last line.

*The turn.* niwa composes the turn from validated values only:

```
niwa wake: wait <wait-id> has a met item.
Met: <item>[, <item>...]
Need <identity> is settled[, option chosen: <option>].
Read its answer the way you read your own needs before you go on.
```

Each `<item>` is a kind and its target: a time, a session name, a need
identity, or a pull request's number. Identities, names and option labels are
length- and character-checked, and one that fails is replaced by a count
("2 items met"). The option line appears only when koto's read names the
option (Decision 5's additive field). Free-text answers are never copied into
the turn.

#### Alternatives Considered

- **A host pass lock over a per-session store, the observer's model.**
  Rejected. A pass lock binds only callers that take it, so a hand-run pass
  or another binary version can skip it, and a hung holder blocks every wake
  on the host.
- **Resending after a crash when the ledger shows nothing was sent.** A run
  finding a dead claim would read the session-state ledger and claim again
  if no entry fell after the claim. Rejected. It adds a time window to tune,
  and for a review whose host wait was already cleared the resend would find
  no wait and fail anyway. A lost wake is visible in the record and the log,
  and a second turn isn't.
- **koto's wait record as the once-key, ending the wait by id before the
  turn.** Rejected. It needs a new koto verb and the first workspace seam
  command that changes state, against the driver that the pass only reads
  koto. It also turns "once per wait" into trust in a workspace script, and
  ending the wait before the ledger entry leaves a refusal with the wait
  ended and no turn sent. Its order for clearing a review's host wait was
  kept.

### Decision 4: How a question dialog for a settled need is cleared

A session standing on an `AskUserQuestion` dialog whose text carries a
blocking need's tag (`[need <identity>]`) keeps showing it after the need is
settled elsewhere. Recorded Claude Code behaviour (2.1.332) shows that
stopping and resuming a session closes a standing call as interrupted without
raising it again, and that a resumed session follows the turn it's given. A
PreToolUse hook that holds `AskUserQuestion` and answers it with
`updatedInput.answers` works (2.1.346), but no dialog is shown while the hook
holds the call, and every hold is capped by the hook timeout (600 seconds by
default). Nothing records whether a PermissionRequest hook fires for
`AskUserQuestion`.

Key assumptions:

- On the pinned Claude Code version, stopping and resuming still closes a
  standing `AskUserQuestion` without raising it again. The probe below checks
  this on every version bump.
- A turn naming the need and its settlement is enough to stop the model
  asking again. If it isn't, once-per-wait allows no second wake, and the
  session is left for a person.

#### Chosen: Stop-and-wake on an armed host, gated by a probe in a local VM

On a host where both the wake switch and the observer's acting side
(`niwa observe arm`) are on, the pass clears a dialog by stopping the session
and waking it through `retaskCore`. The stop declines the open call, and the
wake's turn says the need was settled. It acts only when every open
question-tool call carries the tag of a blocking need that a fresh wait read
shows as met. A dialog with no tag, a non-blocking need's dialog, a
permission prompt and `ExitPlanMode` are never cleared. A session whose
dialog a PermissionRequest hook owns is left alone, as the observer leaves
one. The stop kills anything the session runs in the background, so a wait
that holds an unmet `task` item is never cleared this way: the dialog stands
and the record shows `held` with reason `own-task`. Everything is read again
in PreStop, before the stop, and in PreDeliver, before the wake, and any
doubt reads as can't tell. On any other host the dialog stands, and the
record shows the wake held with reason `not-armed`.

The probe runs in a local VM against the pinned Claude Code version, never on
a person's host. It sets up a workspace with the wake switch and the acting
side on and the waits wrapper configured. A dispatched session raises a
blocking need, declares a wait on it, and asks `AskUserQuestion` with the
need's tag. Another shell then settles the need. The probe passes only if all
of these hold:

- Within the interval plus 60 seconds, the call is closed as interrupted and
  one wake turn arrives.
- The question isn't asked again, and the session acts on the settled answer.
- The ledger holds exactly one wake entry, of a kind the question guard reads.
- The controls are left alone: an untagged dialog, a non-blocking need's
  dialog, an unsettled need, a session with a PermissionRequest hook, and a
  session whose wait holds an unmet `task` item for a background task it is
  running, whose task must still be running afterwards.

A failed probe takes dialog clearing out of the release, and the rest of the
wake pass still ships. A second VM case only records whether PermissionRequest
fires for `AskUserQuestion`, and whether the dialog stays answerable while a
hook holds it. That result feeds a later decision about clearing in place on
hosts that aren't armed.

#### Alternatives Considered

- **An in-place hook in the session.** Rejected for the first release. A
  PreToolUse hold hides the dialog from the person, every hold is capped by
  the hook timeout, and the PermissionRequest form is unverified. A
  niwa-installed PermissionRequest hook would also make the observer read
  every question dialog as owned by a hook.
- **Both routes, with a probe on the host picking one.** Rejected. Probes
  don't run on a person's host, and two routes double the surface while
  neither is proven. The VM probe gates the one route instead.

### Decision 5: How koto learns that a wake program started a session

koto lets a wait item carry a signal (`task`, `schedule`, or `watcher` with a
name), and its read arms the stop from that signal. A `time` or `checks` item
gets no ring from koto, so today koto accepts it with no signal and reads the
stop as unarmed. The requirement is settled. A signal-less `event` item is
refused at template compile and at `wait set`. A signal-less `time` or
`checks` item is refused at `wait set` unless a program that runs a wake pass
started the session, and in that case the record names that program as what
ends it. koto must not name niwa. koto's start hook already records a value
the launcher handed it (`KOTO_AUTHORITY`) on the session's root anchor at
every start, resume, compaction and `/clear`, and unsets it in the session's
shells.

Key assumptions:

- Claude Code runs the start hook with the launch environment at every start,
  resume, compaction and `/clear`, as `KOTO_AUTHORITY` already relies on. If
  not, a successor anchor records no program, and later signal-less items are
  refused, which is the safe side.
- niwa's resume and retask relaunch with the launch record's environment.

#### Chosen: A launch variable the start hook records on the root anchor

A program that starts a session and runs a wake pass for it sets
`KOTO_WAKE_WATCHER=<program>` in the launch environment. niwa renders
`KOTO_WAKE_WATCHER=niwa` and `KOTO_WAKE_WATCHER_ON=<home>/.niwa/wake/on` in
the launch settings env of every session it starts, whether or not the
switch is on, and drops any inherited value of either, as it does for its
other launch variables. koto's code knows the variable and its grammar, never a program
name.

- **Recording.** The start hook passes the value to
  `koto session anchor open --wake-watcher <program>`, which records it on
  the root anchor under `koto/wake/watcher`, or clears an earlier record when
  the variable is absent. The value follows the `--ended-by-host` grammar, 1
  to 64 of `[A-Za-z0-9._-]`. An invalid value is recorded as nothing, and the
  session still starts. The hook's env-file block adds
  `unset KOTO_WAKE_WATCHER`, so nothing the session launches inherits it.
- **`koto wait set`.** For each `time` or `checks` item with no signal, koto
  reads the program from the session's anchor. If one is recorded, koto
  writes the item with `signal: {"kind": "watcher", "name": "<program>"}`.
  The read then shows the stop armed, reason `watcher`, and the v1 read keeps
  its shape. If none is recorded, the command exits 2 with the new code
  `item_needs_signal`, writes nothing, and names the item, for example
  `item 2 (time) has no signal, and no program that wakes stopped sessions
  started this one; add a "signal" saying what will wake the session`. A
  signal-less `event` item is refused with the same code whatever the anchor
  records. A host-recorded `--ended-by-host` wait carries no anchor, so its
  signal-less `time` and `checks` items are refused too. An item that names
  its own signal is recorded as given.
- **Whether the watcher is on.** A recorded watcher doesn't mean its wake
  pass is running on this host: niwa's switch starts off. So the launcher
  also names a file whose presence says the watcher is on,
  `KOTO_WAKE_WATCHER_ON=<absolute path>`. niwa sets it to `~/.niwa/wake/on`,
  its switch marker. The start hook records it beside the program, under
  `koto/wake/watcher_on`, and unsets it in the session's shells the same
  way. The path must be absolute, at most 1024 bytes, with no control
  characters, or neither value is recorded. koto's read treats an unmet item
  whose signal names the recorded watcher as arming the stop only while that
  path is a non-empty regular file (not followed if it's a symlink), which
  matches the first checks of niwa's strict read: niwa never writes an
  empty marker, and reads a missing, empty or symlinked one as off. Otherwise the
  stop reads unarmed with a new reason, `watcher-off`. `wait set` still
  records the watcher signal while it's off, so the item arms as soon as the
  switch is turned on. koto never parses the file and never names niwa. A
  signal-less item is treated the same whether the watcher is on or off,
  since the record says who will end it, and whether that program is
  running now is a separate fact.
- **Template compile.** A `wait:` marker with a signal-less `event` item is a
  compile error naming the state and item. Signal-less `time` and `checks`
  items compile.
- **A template wait reached outside a wake program.** The item is recorded
  as koto records it today, with no signal, and the read calls the stop
  unarmed with reason `no-signal`, which is true. No warning is printed and
  `koto next` behaves as it does now. A template can't choose its signal by
  the session it runs in, and dropping the record would hide what a run
  started by hand is waiting on. Only `wait set`, where the caller can name a
  signal, refuses. In a session a wake program started, a template's
  signal-less `time` or `checks` item gets the program's watcher signal, as
  at `wait set`.
- **The chosen option.** `wait show` v1 gains, on each `need` item, an
  additive `closed` array of `{identity, outcome, option}`, filled for each
  named need once it's closed. `option` is the label of the option chosen,
  when the need had options. Older readers ignore it.

Declared waits shipped in koto v0.56.0, which accepts signal-less items, so
this ships in v0.57.0. koto is pre-1.0, so the tightening is a minor bump
whose notes name `item_needs_signal`. A wait already recorded under v0.56.0
is left as it is.

*shirabe's templates.* shirabe's template-waits change (shirabe#2862) marks
waiting states in five skill templates, and eight of its items name no
signal. The compile error would break four of them. Each of the eight gets
an answer to what ends it:

| Template and state | Item | What ends it | Change |
|--------------------|------|--------------|--------|
| execute `plan_completion` | `checks` | the wake program, or nothing for a run started by hand | none: recorded with the program's signal, or unarmed |
| execute `merge_route` | `checks` | the same | none |
| work-on `ci_monitor` | `checks` | the same | none |
| work-on `hosted_record` | `checks` | the same | none |
| work-on `verification_plan` | `event` (a fix to the map or workflows) | a person who fixes the map and says to go on | becomes `next-instruction` |
| work-on `verification_ready` | `event` (this host's turn) | the person's or coordinator's word handing out the turn | becomes `next-instruction` |
| work-on `verification` | `event` (the suite admitted or done) | the session's own bounded `--hold` call and re-tick | becomes `not-waiting` |
| execute-coordinated `coord_loop` | `event` (checks or a child ending) | the session's own loop, which polls and drives children in the foreground | becomes `not-waiting` |

The last two aren't stops. Their directives keep the agent working in the
turn, and only a crash leaves the session stopped there, which no signal
would describe. shirabe's rule for what counts as waiting is widened to say
so: a state whose directive has the agent hold in a bounded call and tick
again is not waiting, however long the hold. No item gains a signal, so
shirabe's checker, which allows a signal only in `/coordinate`, needs no
widening for this. `/coordinate`'s `wait` and `wait_leg` already name the
`wait-watch` watcher and are unaffected. The change is filed as
tsukumogami/shirabe#2867.

#### Alternatives Considered

- **A plain environment variable read at each command.** Rejected. Every
  process the session launches would inherit it and arm waits that no wake
  pass will end, which is the leak the start hook already prevents for
  authority and the reap key.
- **niwa writes the program onto the anchor at dispatch.** Rejected. The
  anchor doesn't exist until the start hook opens it, so niwa would race the
  hook and have to call koto, and a resume or `/clear` opens a successor
  anchor that wouldn't carry the value.
- **Set the launch variable only while the switch is on.** Rejected as the
  way koto learns whether the watcher is on. The anchor records the value at
  start, so a session started while the switch was on would still read armed
  after it went off, and rewriting it would mean niwa calling koto for every
  running session. Items recorded while the switch was off would also have
  no signal and be refused at `wait set`, so turning the switch on later
  couldn't arm them.
- **A koto config file key.** Rejected. It applies to a whole host or
  project, so it would mark sessions a person starts by hand, which no wake
  pass looks after, and their stops would read armed.

## Decision Outcome

The wake pass is a small host daemon, `niwa wake run`, that does one thing:
it turns a met koto wait into one turn in the session that declared it. It
finds sessions the way removal does, through each registered workspace's
session mappings and reap keys, so reviews and dispatched workers are covered
alike, and the observer's markers play no part. It reads each session's wait
through a workspace answer table the way niwa already reads mode and needs,
and it computes pull-request checks itself, since koto records niwa as what
ends those items. It delivers through `retaskCore` under a new caller kind,
and claims the wait id inside the lock `retaskCore` already takes, so every
path that can send a turn into the session excludes every other.

Two switches gate it, and they mean different things. The wake switch
(`niwa wake on`) starts off and is the owner's confirmation, for a host, that
niwa may resume sessions there. While it's off, every wake that would be sent
is recorded as held and shown as held, never armed. The observer's armed
state still gates the one case that stops a session on an open call: clearing
a question dialog for a settled need. That case ships only if its VM probe
passes.

On the koto side, a launch variable that koto's start hook records on the
anchor lets koto name the wake program as what ends signal-less `time` and
`checks` items, and refuse those items, and every signal-less `event` item,
where nothing would end them. An additive field lets the turn name the option
chosen for a settled need.

## Solution Architecture

**Components.**

- `internal/wake` (new). This holds the pass loop, discovery from the
  registry and mappings, `readWaits` and the `checks` evaluation, the record
  store, the switch marker, the log and the turn text. It depends on
  `internal/workspace`, `internal/config`, `internal/github` and the answers
  runner. It doesn't import `internal/observe`, except for the shared
  lifecycle helper.
- The lifecycle helper (moved out of `internal/observe/lifecycle.go`). This
  is the lock probe, the `exiting` and `spawned` files and the second look
  before exit, parameterized by paths and a reason-to-run test.
- `internal/cli/wake.go` (new). This holds `niwa wake run`, `on`, `off`,
  `status` and `log`.
- `internal/cli/retask.go`. This gains caller kind `wake`, its deliverer, its
  PreDeliver (re-reads, then the claim) and PostCommit (outcome), and the
  `retaskLedgerKind` case.
- `internal/removal/session_keep.go` and `internal/cli/removal_facts.go`.
  These gain `SessionFacts.KotoWait` and the two keeps.
- The root hook. It gains the wake daemon's start check beside the watcher's.
- Launch, resume and retask. These render `KOTO_WAKE_WATCHER=niwa` and touch
  `~/.niwa/wake/needed` when they write a mapping.
- `niwa sessions --json`. This gains the optional `wake` object.

**Host files.**

| Path | What it holds |
|------|---------------|
| `~/.niwa/locks/o-wake.lock` | the daemon's lifetime lock |
| `~/.niwa/wake/needed` | stamp that says a daemon should run |
| `~/.niwa/wake/on` | the switch marker, written by a person |
| `~/.niwa/wake/sessions/<id>.json` | the per-session wake record |
| `~/.niwa/wake/log.jsonl` | the wake log, rotated by size |

**Data flow for one pass.**

1. Read the switch marker. Read the registry, and each workspace's
   `dispatch` and `watch` mappings.
2. List the runner's sessions once. Drop the ones whose job is gone. Classify
   the rest.
3. For each candidate, oldest-unreached first, up to eight at a time and
   within 60 seconds, apply the limits and run the workspace's `waits`
   command. Parse the result with `readWaits`, and evaluate `checks` items
   through the forge.
4. With no met item, move on. With a met item, call `retaskCore` with kind
   `wake`, up to eight at a time, whether the switch is on or off. The pass
   writes no record itself.
5. Inside `retaskCore`, the review guard first, for a review, then under the
   instance lock: classify again and refuse anything not accepted. Then the wake's PreStop, before any stop: the
   switch (off writes `held` and refuses), the wait, the limits, a review's
   watch checks, and for a stop-first wake the arm and the dialog
   conditions. Then the stop, only for a live waiting session on an armed
   host, then PreWake (a review's settings gate), then PreDeliver, which
   makes the final reads of the switch, the wait, the quiet period and the
   wake limit, and claims. For a review it then clears the host wait.
   After that come the ledger entry `retask`, the delivery, and PostCommit writing
   the outcome to the record and the log.

**Workspace configuration example.**

```toml
[session.answers.waits]
command = "scripts/koto-wait-read"
timeout = "5s"
```

with `scripts/koto-wait-read` being the same wrapper the needs answer uses:
`exec koto wait show --harness-session "$NIWA_SESSION_ID" --format v1`.

## Implementation Approach

The order is set by what each refusal would break. shirabe's templates have
to stop carrying signal-less `event` items before any koto that refuses them
is released, and niwa has to set `KOTO_WAKE_WATCHER` before koto refuses
signal-less `time` and `checks` items at `wait set`.

**What the review half waits on.** It builds on two pieces from
`DESIGN-watch-session-roles.md`, both on main since niwa#1326: the review
guard, whose callers kind `wake` joins, and the `review-followup` caller
kind, which shares the review path the wake uses. It also waited on a live
check. A review reads untrusted pull-request content, so step 6 shipped for
dispatched workers only until a real Claude Code session had shown that
containment still holds after a turn the wake sent it (niwa#1333). That
check passed on 2026-12-20, on Claude Code 2.1.353 with a scripted model,
for a stopped review whose job state read `done`. `session-watcher.md` says
what it doesn't show.

1. **shirabe's templates** (tsukumogami/shirabe#2867). This makes the
   template changes in Decision 5's table, widens the waiting rule, and
   updates the template-waits table. It lands with shirabe#2862 or right
   after it, and in the same shirabe release, so no released shirabe carries
   a signal-less `event` item.
2. **niwa's launch variables.** This renders `KOTO_WAKE_WATCHER=niwa` and
   `KOTO_WAKE_WATCHER_ON` in dispatch, watch, resume and retask launches, and
   drops inherited values. Against a koto without the flag it changes
   nothing, so it can ship first.
3. **koto's change** (tsukumogami/koto#1031). This covers the anchor flags
   and keys, the `watcher-off` reason, the `item_needs_signal` refusal at
   `wait set`, the compile error for signal-less `event` items, and the
   additive `closed` field on `need` items, with docs and skills updated. It
   ships in koto v0.57.0, released only after steps 1 and 2 are released.
   Its notes say which shirabe and niwa releases it needs.
4. **niwa reads.** This adds `[session.answers.waits]`, `readWaits`,
   `PullChecks` with its Actions-and-status fallback in `internal/github`,
   the removal keeps dated from the wait, and the reaped instance's record
   removal under the instance lock. It can land before the daemon, since the
   keep is useful alone.
5. **The record, the switch and the log.** This adds `internal/wake`'s store
   with its lock-only write, `niwa wake on|off|status|log`, the `by` field on
   stop notes and `niwa stop`'s note, the `wake` object on
   `niwa sessions --json`, and the new kinds and refusal words in
   `internal/clidoc`.
6. **The caller kind.** This adds kind `wake` in `retaskCore`, the
   `runsOptionChecks` test on the view, the review target's view and hooks
   shared with watch, its PreStop re-reads, its PreDeliver re-reads, claim
   and review clear, its PostCommit, the ledger mapping, and the review
   guard's allow list. It has unit tests for the claim under concurrent
   runs, for a held write that meets a claim, for a dead claim read as spent,
   for a refusal after the claim, for refusal on every re-read in both hooks,
   and for a review with no launch record.
7. **The daemon.** This adds `niwa wake run` with eight-way reads and
   deliveries, the shared lifecycle helper, the stamp writers, the root hook
   check, the wake limit, the shared alert send for a lost wake, a wake-limit
   hold and a `running-overdue` hold, the gate test cases for the wake
   files under `~/.niwa`, and functional tests with a stand-in `waits`
   command and koto off `PATH`.
8. **The process-lifetime probe.** This runs Decision 1's three background
   jobs in a local VM on the pinned Claude Code version and records the
   results in the guide. It runs once the running hold and its overdue
   alert have shipped, and again on each version bump. It doesn't gate the
   release, since every outcome is already held and alerted, but a result
   unlike the design's assumption is reported before dialog clearing is
   built.
9. **Dialog clearing.** This adds the live-waiting path behind the arm,
   shipped only after the VM probe passes on the pinned Claude Code version.
10. **Guides.** This adds a wake section in `session-watcher.md` (or a new
    `wake-pass.md`), the `waits` table in the answers section, the new keep
    in `ephemeral-session-instances.md`, `~/.niwa/wake/` in the places to
    deny the agent writes to, the stated limitations (use `niwa stop`, the
    eight-wake bound, running idle), and the new documents in
    `program-results.md`.

Steps 4 to 7 are needed for any session to be woken. Step 9 is separate.

## Security Considerations

**External artifact handling.** This applies. The pass reads four outside
inputs. The first is the workspace's `waits` command output. It's bounded to
64 KiB and one JSON object, version-checked, read by a strict reader that
takes only named fields, and any failure reads as can't tell. No item text
reaches a turn. The second is pull-request references a session wrote into a
`checks` item. Only a strictly parsed GitHub pull-request URL is accepted,
and its coordinates are validated as niwa's other forge reads validate them.
The pass reads with the person's token, which may reach repositories the
session can't. So a `ref` is evaluated only for a repository the session's
workspace configuration declares, and any other stays unknown. Without that
rule, the timing of a wake would tell a session whether a private pull
request's checks had finished. The third input is the session's transcript
and job state. These are read through the parsers `retaskCore` already uses,
and they're advisory, because `retaskCore` reads them again under its lock.
The fourth is the session mappings that discovery walks. An agent can write
its instance's files, so a mapping alone isn't trusted. A dispatched worker
is acted on only with a launch record niwa wrote, which `retaskCore` re-reads
under the lock, with the saved-options and policy checks. A review has no
launch record. It's acted on only with the staged record `niwa watch` wrote
when it staged the review, which the wake's PreStop re-reads under the lock
and compares field by field, and only after the review guard and watch's own
checks pass: the launch options and settings digests, the liveness check,
the review's saved options, and the settings sources and secrets checks. A mapping that names neither
record is never woken. A session id must match niwa's id grammar before it
names a record file.

**Permission scope.** This applies. The daemon runs as the person, with their
GitHub token and their home directory, as the observer does. It can resume a
session that runs without a sandbox, and that's why the wake switch starts
off and only a person at a terminal can turn it on. Stopping a session that
stands on a dialog stays behind the observer's armed state. The records and
log are 0600 in a 0700 directory, and the switch marker is never written by
the pass. Two things keep a session out of `~/.niwa/wake/`. niwa's gate
already refuses agent writes there: `internal/gate/protect.go` protects the
whole `~/.niwa` tree under the home directory (`addTree(h, ".niwa")`), which
covers the switch marker, the records, the stamp and the log, through every
write route the gate reads, Bash included. The design adds gate test cases
for `~/.niwa/wake/on`, a record under `~/.niwa/wake/sessions/` and the
`needed` stamp, so a later change that narrows the `~/.niwa` entry fails a
test instead of quietly opening the wake files. And `~/.niwa/wake/` is named
in the guide's list of places to deny the agent writes to, for a sandbox's
own write rules.

**Whose text reaches a turn.** The turn is built from a wait id, item kinds,
times, session names, need identities, option labels and pull-request
numbers. Need identities and wait ids are koto-minted and checked against
koto's grammar. Session names and option labels were written by a session,
and they're checked for length and characters only. The wait belongs to the
session being woken, and koto accepts a `need` item only for a need that
session's own run raised, so that text comes back to the session that wrote
it. A host-recorded wait for a review is trusted only when niwa recorded it.
The turn never carries text from another session's free-text answer.

**Supply chain or dependency trust.** This applies narrowly. The `waits`
command is the workspace's own configured program, run under the same rules
as its other answer commands: from the workspace root, with a fixed
environment, declared secrets only and a timeout. niwa adds no dependency.
koto's side adds no dependency either.

**Data exposure.** This applies. The log and records hold session ids, wait
ids, need identities, option labels and pull-request numbers, all already on
the host in koto's and niwa's stores. Free-text answers are never read by
niwa and never written to the turn, the record or the log. The turn itself
goes to the model provider as any turn does, and carries nothing that isn't
already in the session. Two other things leave the host. The forge reads
of a pull request's checks go to GitHub, with the person's token, for
repositories the workspace declares, which niwa's watch already reads. A
lost-wake alert goes over the person's own alert route, under that route's
withhold-text rule, and names a session and a wait id, never an item's text.

**Abuse and failure.** A session gets at most one turn per wait id, and once
it has been woken ten times with no person's turn between, it's held with
reason `wake-limit` until a person types in it. Without that, a session could
declare an already-met wait, stop, and be woken every few minutes for as
long as nobody looked. Each wake also passes `retaskCore`'s own checks and
the 15-minute quiet period, and the pass budget bounds the time one session's
reads can take. A dead daemon wakes nothing, and the next niwa command starts
it again. A failed read never wakes and never removes a unit. Dialog
clearing can close a dialog a person is reading but hasn't typed in. It's
limited to armed hosts, to a blocking need the session's own run raised and
that has settled, and to a release whose VM probe passed.

**What "armed" means while the switch is off.** koto calls a stop armed by a
watcher signal only while the file the launcher named, niwa's switch marker,
is a non-empty regular file. With the switch off, koto's own `wait show`
reads the stop unarmed with reason `watcher-off`, so a reader that shows
only koto's `armed` doesn't overstate it. A missing, empty or symlinked
marker reads off to both. Two gaps remain. koto doesn't parse the marker,
so a non-empty file niwa's strict read refuses (a bad schema, no person
attribution) reads off to niwa and on to koto. And a running daemon isn't
checked: with
the switch on and no niwa command run since a reboot, koto says armed while
nothing wakes. Readers that show a session to a person read niwa's `wake`
object first, which carries the held reason.

**The question guard on v2 files.** The guard reads only v1 session-state
files. On a session whose file has moved to v2, a wake's ledger entry reads
to the guard as can't tell. The guard then refuses a question in that turn
as one no person allowed, which is the safe direction. Reading v2 is a
shirabe follow-up.

**Residual risk.** The first is the one the owner accepts per host by turning
the switch on: niwa resuming an unsandboxed session on its own. The second is
that every session runs as the same user as the person. A sandboxed session
is kept out of `~/.niwa/wake/` by the gate and the deny list. A session
that gets around the gate (a write route the gate doesn't read) and runs without a
sandbox can still write `~/.niwa/wake/on` itself, forge a mapping, or set
`KOTO_WAKE_WATCHER` on a process it launches. The marker records who set it,
but like the observer's armed marker it can't stop code running as that
person. `niwa wake status` shows who set the switch and when, so a switch
nobody remembers turning on is visible. This second risk belongs to the
owner's per-host confirmation too: a host where sessions run without a
sandbox is a host where the switch is only as strong as those sessions'
restraint.

## Consequences

**Positive.**

- A session niwa started that declares a wait and stops is woken within three
  minutes of the wait being met when no more than eight wakes are due on the
  host at once, without a listener of its own, and only once per wait.
  Reviews are covered as well as dispatched workers.
- The wake pass never kills a session's background work: it stops nothing
  but a dialog on an armed host.
- Every wait item records what ends it, so "armed" in koto's read means
  something will end the wait.
- Removal no longer takes a unit whose session is stopped on a wait only koto
  holds.
- Every wake path keeps going through `retaskCore` and its lock.

**Negative.**

- niwa gains a second host daemon and a small store under `~/.niwa/wake/`.
- Every wake is held on every host until the owner runs `niwa wake on` there.
- After a reboot, no wake lands until some niwa command starts the daemon.
- A session whose state file is v2 has its wake turns read by the question
  guard as can't tell, until shirabe reads v2. This already holds for every
  niwa wake.
- A desktop window shows "held" only once it reads the new `wake` object.
- Dialog clearing works only on armed hosts, and only if the probe passes.
- The new caller kind adds a case to four switches in the retask code, and
  the pass's classification is tied to how retask reads a session.
- A crash between the claim and delivery loses that wake rather than risk
  sending two.
- A session woken ten times with nobody typing is held until a person does.
- A live idle session with a met wait is stopped and resumed only under the
  current terms, with nothing in flight, no `claude attach` process for it
  and its status record reading `unwatched` true. A session with an attach
  process is held `attached`; one whose record reads anything else is held
  `attach-unknown`, since niwa can't tell a terminal from another viewer, an
  older Claude Code or a failed read. Either alerts a person once per hold
  after three intervals, without suggesting a stop. A viewer that leaves
  `unwatched` true sees the session stop and start again; only `claude
  attach` was checked. Any
  other live idle session waits until its process ends. If something keeps
  it running indefinitely, it isn't woken by the pass; after three intervals
  a person is alerted instead.
- That a review is still contained after a turn the wake sent it rests on a
  live check with a scripted model (niwa#1333). Nothing shows what a real
  model would do with the turn.
- Three releases in three repositories have to go out in order: shirabe's
  template fix, then niwa's launch variable, then koto's refusal.
- A run a person starts by hand records its `checks` and `time` waits
  unarmed, since nothing on the host will wake it.

**Limitations.** These are accepted as they stand, and the guide states
them.

- *A plain `claude stop` isn't a stop on purpose.* Claude Code's daemon
  settles a job "killed" both when a person stops it and when its turn ended
  cleanly, so niwa can't tell the two apart. Only `niwa stop`, which writes
  a stop note niwa reads, keeps a session from being woken. The guide tells
  people to stop a session with `niwa stop` when they don't want it woken. A
  session stopped with `claude stop` that has a met wait will be woken.
- *The three-minute bound holds for up to eight due wakes at once.* Reads
  and deliveries run eight at a time, and one delivery takes up to about 21
  seconds. With more than eight wakes due on a host in the same pass, the
  oldest-met go first, the rest are logged `deferred`, and the bound
  stretches by one interval for each further eight.
- *Running idle depends on unverified Claude Code behaviour.* Until the
  process-lifetime probe has run, how often a session reads `running`, and
  for how long, is a guess. The three-interval alert keeps a wrong guess
  from going unseen.

**Mitigations.**

- The daemon reuses the observer's lifecycle helper, so the two can't drift.
- Held wakes are logged and shown with their reason, so a host left off is
  visible.
- The v2 gap and the window's read are filed as tsukumogami/shirabe#2868 and
  tsukumogami/bunki#184.
- A test fails if any code writes a wake record outside the instance lock.
- A lost wake, or a session held at the wake limit, is raised over the
  session watcher's alert route when one is set, and is always shown in
  `niwa wake status` and the log with its reason, so a person can retask the
  session by hand.
- koto's release notes name the shirabe and niwa releases v0.57.0 needs.
