# The session watcher

`niwa dispatch` starts one session watcher per host. Every two minutes it
reads the runner's session listing, classifies each session niwa dispatched,
and appends what it found to the day's file under `~/.niwa/observer/record/`.
It acts on nothing: each line says what acting work would have done, and
nothing reads that as an instruction. `niwa observe log` prints the record
as JSON Lines.

This guide lists the classes the watcher records, the sources each one is
read from, and the reason words that say why a session landed where it did.
The design behind it is `docs/designs/DESIGN-session-watcher.md`; its
Decision 2 holds the evidence for each class.

## When the watcher runs

A dispatch of a Claude session writes the session's marker to
`~/.niwa/observer/watched/` and starts the watcher if none is running. Every
other niwa command makes the same check before it does its own work: when a
marker is there and no watcher holds the lifetime lock
(`~/.niwa/locks/o-observer.lock`), it starts one and prints one line on
standard error, `niwa: started the session watcher again`. A watcher that was
killed comes back with the next niwa command anyone runs. `niwa observe run`,
the watcher itself, never makes the check. On a host with no marker the check
is one directory read; it opens no lock, and the command prints nothing about
the watcher. Neither does a command that finds a watcher holding the lock.
When a start fails, the command prints one line, `niwa: the session watcher
isn't running and couldn't be restarted:` and the reason, and goes on with
its own work. Dispatch's own start of a watcher prints nothing.

A command that starts a watcher writes the time to `~/.niwa/observer/spawned`.
For 60 seconds after that, no other command starts one while the lock is
free, so a watcher that dies before it takes the lock isn't started again by
every command in the meantime. After 60 seconds the file is ignored, and the
next command that finds a marker and a free lock starts a watcher and writes
the time again. Nothing waits on the file or removes it except a watcher
that has taken the lock.

A pass removes the marker of every session it recorded finished or gone.
After a pass that leaves no marker, the watcher ends:

1. It writes `~/.niwa/observer/exiting`.
2. It reads the watched directory once more. A marker written since the pass
   keeps it running: it removes the flag, and the next pass reads that
   session.
3. Otherwise it records a final pass line, one with `"final": true` and no
   sessions, and exits, releasing the lock.

A command that finds the lock held while `exiting` is there starts a new
watcher anyway, and that watcher waits up to five seconds for the lock the
old one is releasing. That covers a dispatch whose marker lands after the
old watcher's second read. A new watcher removes `exiting` and `spawned` as
soon as it holds the lock.

The watcher runs with `~/.niwa/observer` as its working directory and its
standard input on `/dev/null`, whichever command started it, so it never
holds a workspace or an instance open, and `niwa reap` removes the same
units with it running as without it.

## What a session line holds

A session line is written when a session's class, reason or deciding source
values change, and once for every watched session on the watcher's first
pass. It holds:

- `session`, `workspace` and `instance`: which dispatched session it is.
- `class`: one of the classes below.
- `state`: the koto-derived state that class lines up with. A can't tell
  line reads `unknown`.
- `reason`: the reading that decided the class, from the reason table below.
- `would`: the action acting work would have taken. The watcher never takes
  it.
- `sources`: the source values the classifier read for this session, and
  only those. A source left out wasn't needed to decide.

## The classes

<!-- class-table:begin -->
| Class | State | Would have |
|-------|-------|------------|
| working | working | `leave-alone` |
| waiting on a permission prompt | stopped at a prompt for a person | `unstick-dialog` |
| waiting on a question dialog | stopped at a prompt for a person | `unstick-dialog` |
| turn ended waiting on someone, asked | idle | `leave-alone` |
| turn ended waiting on someone, idle | idle | `leave-alone` |
| finished | stopped | `forget` |
| stopped by a usage limit | stopped | `bring-back` |
| stopped by a failed request | stopped | `bring-back` |
| stopped on purpose | stopped | `leave-alone` |
| retired by the runner | stopped | `leave-alone` |
| process died | stopped | `bring-back` |
| gone | stopped | `forget` |
| can't tell | unknown | `leave-alone` |
<!-- class-table:end -->

`niwa observe --help` prints the same table. Both copies are rendered from
the one table in `internal/observe/classes.go`, and a test fails when either
drifts from it.

## Where each class is read from

The watcher reads, for each watched session:

- **The session listing** (`claude agents --json --all`), once per pass. A
  row with a pid and a status is live, and its status and `waitingFor`
  decide between working, a prompt or dialog, and a turn that ended. The
  listing's `state` is the one the job's `state.json` holds.
- **The job's `state.json`**, for a live idle row only. Its `needsAsk`
  splits a turn that ended waiting on someone into asked and idle. Read
  through the same checks the reap uses: no symlink, a regular file the
  user owns, a size cap, and the session id inside it must match.
- **Removal's liveness reading** (`removal.ReadLiveness`), for a session
  with no live row. It gives the instance's tree (quiet or busy, from one
  process listing per pass) and, for a session with no row at all, the same
  gone or live verdict the reap acts on. A row's pid is looked up in that
  same listing. The watcher never asks removal twice for one session.
- **The transcript tail**, for a stopped row with a quiet tree. The last
  64 KiB is read for how the last turn ended: cleanly, or on the runner's
  `rate_limit`, `server_error`, `invalid_request` or
  `authentication_failed` error line. Message text is never read.
- **The daemon log** (`~/.claude/daemon.log`), for the same rows. The
  watcher reads its last 4 MiB in a pass that needs it and keeps each
  watched job's last claim, retire or settle. It saves no offset.

A row with no live process is checked in a fixed order, because the
runner's own words overlap: it settles a job `killed` whenever it kills the
job's process, which happens to jobs that finished and to jobs a usage limit
stopped as well as to jobs stopped mid-task. In order: a tree that isn't
quiet, a pid still live, or a daemon log still counting the job as running
or retiring is can't tell; a crash settle or a missing pid is process died;
the transcript's error line is a usage limit or a failed request, and a
transcript that couldn't be read is can't tell, since it could hide one; a
retire then done is retired; and then the row's `state` decides, done with a
clean turn end being finished and stopped with a kill being stopped on
purpose.

## Can't tell

Anything the sources don't settle is recorded as can't tell, never guessed.
That covers sources that disagree, a value the watcher doesn't know (a new
`waitingFor`, status, error kind or settle reason), a source it couldn't
read, and a session whose process may still be running. The reason names
what fell short. An unreadable listing makes every session can't tell for
that pass, and the pass line says `unreadable: true`.

A can't tell session keeps its marker and is read again next pass. Finished
and gone sessions lose their marker once their line is on the record.

## The reasons

In the order the classifier checks them:

<!-- reason-table:begin -->
| Reason | Class | Meaning |
|--------|-------|---------|
| `listing-unreadable` | can't tell | the listing couldn't be read or decoded this pass, so no session is classified from it |
| `duplicate-rows` | can't tell | the listing holds more than one row for the session |
| `unusable-field` | can't tell | the row carried a value too long or odd to be one the watcher knows |
| `removal-gone` | gone | no row, removal's verdict is gone (no job entry and nothing rooted in the instance), and the tree is quiet |
| `no-row-live` | can't tell | no row, but removal finds the session live: the sources disagree |
| `liveness-unreadable` | can't tell | no row, and removal reached no verdict on the session |
| `busy-live-pid` | working | a live process the runner reports busy |
| `waiting-permission` | waiting on a permission prompt | a live process waiting on a permission prompt or a sandbox request |
| `waiting-question` | waiting on a question dialog | a live process waiting on input, an open dialog or a goal proposal |
| `unknown-waiting-for` | can't tell | a waiting row whose waitingFor is missing or a value the watcher doesn't know |
| `idle-asked` | turn ended waiting on someone, asked | a live idle process whose job state holds a question open (needsAsk) |
| `idle-not-asked` | turn ended waiting on someone, idle | a live idle process whose job state holds no question |
| `idle-waiting-for` | can't tell | an idle row that also says what it waits for: the sources disagree |
| `no-job-entry` | can't tell | a live idle row with no job entry: the sources disagree |
| `job-state-unreadable` | can't tell | a live idle row whose job state couldn't be read |
| `unknown-status` | can't tell | a live row whose status is a value the watcher doesn't know |
| `tree-busy` | can't tell | no live process for the session, but a live process still works in its instance |
| `tree-unreadable` | can't tell | no live process for the session, and the process listing couldn't be read |
| `status-no-pid` | can't tell | a row with a status but no pid: the sources disagree |
| `pid-live` | can't tell | a row with a pid but no status whose pid is still a live process: the sources disagree |
| `process-unreadable` | can't tell | a row with a pid but no status, and whether the pid lives couldn't be read |
| `daemon-log-unreadable` | can't tell | the daemon log exists but couldn't be read |
| `daemon-running` | can't tell | the daemon log last claimed the job with no settle after, so it still counts it running: the sources disagree |
| `daemon-retiring` | can't tell | the daemon log retired the job and hasn't settled it since |
| `unknown-settle` | can't tell | the daemon log settled the job with a reason the watcher doesn't know |
| `settled-crashed` | process died | the daemon log settled the job crashed |
| `pid-gone` | process died | the row's pid is in no process of the pass's listing |
| `rate-limit-line` | stopped by a usage limit | the transcript's last turn is the runner's usage-limit error line |
| `request-error-line` | stopped by a failed request | the transcript's last turn is the runner's error line for a failed request |
| `unknown-error-line` | can't tell | the transcript's last turn is a runner error of a kind the watcher doesn't know |
| `transcript-unreadable` | can't tell | the transcript couldn't be read, so whether it ends on an error line is unknown |
| `retired-then-done` | retired by the runner | the daemon log retired the job, then settled it done |
| `done-quiet-tree` | finished | the row is done and the transcript's last turn ended cleanly |
| `no-clean-turn-end` | can't tell | the row is done, but the transcript's last turn didn't end cleanly |
| `stopped-killed` | stopped on purpose | the row is stopped and the daemon log settled the job killed |
| `no-live-process` | can't tell | no live process, and nothing above settles which stop it was |
<!-- reason-table:end -->
