---
schema: design/v1
status: Draft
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
---

# DESIGN: The wake pass

## Status

Draft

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
- **An idle wake isn't the acting side.** A turn delivered to a stopped,
  idle session on a met wait needs no `niwa observe arm`. It runs behind its
  own per-host switch, `niwa wake on` and `niwa wake off`, which starts off.
  Turning it on is the owner's confirmation, for that host, of the risk of
  niwa resuming sessions that run without a sandbox. While it's off, a wake
  that would be sent is recorded as held with that reason, and owner-facing
  reads show the session as held, never as armed.
- **A stop stays behind the arm.** Any wake that has to stop a session first
  (a standing dialog) runs only on a host whose acting side is armed.
- **Limits that stand.** Never wake a session stopped on purpose, one of a
  unit marked over, one whose harness job is gone, or one a person typed in
  within the last 15 minutes.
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
- **No session-written text in the turn.** The turn names the wait, the met
  items, a need's chosen option, and the command that prints a free-text
  answer.
- **koto's refusal.** A signal-less `event` item is refused at template
  compile and at `wait set`. A signal-less `time` or `checks` item is refused
  at `wait set` unless a program that runs a wake pass started the session,
  in which case the record names that program as what ends it.
- **Probes run in a local VM**, never on the host.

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
