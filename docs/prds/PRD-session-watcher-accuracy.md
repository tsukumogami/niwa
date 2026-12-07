---
schema: prd/v1
status: In Progress
problem: |
  The observer (`niwa observe run`) is meant to show which sessions started
  with `niwa dispatch` are stuck, but its record is wrong in four ways: it
  flags busy sessions as waiting on a person, it never watches sessions
  dispatched before it started, it records sessions niwa never started, and
  it can't exit when the process listing is unavailable. Nobody can act on a
  record like that, by hand or by automation.
goals: |
  The observer's record covers exactly the live sessions started with
  `niwa dispatch`, whenever they were dispatched; a session it flags as
  waiting on a person is really waiting on one; and the observer ends once no
  dispatched session is left, on every host niwa supports. The record is then
  sound enough for later work to act on stuck sessions from it.
motivating_context: |
  The observer (`niwa observe run`) was built to show which dispatched
  sessions are stuck, so niwa can one day act on them. Running it on real
  hosts turned up false waits, missed sessions and an observer that never
  exits (issues #620, #660, #652, #616). Acting on a record with those faults
  would wake or retask sessions that were fine and miss the ones that weren't.
absorbed: docs/briefs/BRIEF-session-watcher-accuracy.md
---

# PRD: session-watcher-accuracy

## Status

In Progress

Absorbed [BRIEF](docs/briefs/BRIEF-session-watcher-accuracy.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** The observer's record of sessions started with
`niwa dispatch` can't be trusted yet: busy sessions read as waiting on a
person, sessions dispatched before the observer started go unwatched, sessions
niwa never started are recorded, and the observer can outlive every
dispatched session. Acting on a record with those faults would wake or retask
sessions that were fine and miss the ones that weren't. This work extends the
session watcher described in `docs/prds/PRD-session-watcher.md` and
`docs/designs/DESIGN-session-watcher.md`, and has to land before anything acts
on the record.

**The outcome.** A person reading the record, and later niwa itself, can take
what it says about dispatched sessions at face value: a session flagged as
waiting on a person really is, every live dispatched session is covered,
nothing else is recorded, and the observer ends when its work does.

**Who it serves.** A developer with several dispatched workers looking for the
one that needs an answer; one coming back after the observer was killed or the
host rebooted; one running their own sessions beside dispatched workers; one
tearing down on a macOS host with no process listing; and a maintainer
checking which session-watcher plan steps have landed.

**The boundary.** In: the two false-wait cases, watching sessions dispatched
before the observer started, recording only dispatched sessions, exiting with
no process listing, and the session-watcher documents and plan checklist. Out:
acting on any session, starting the observer at boot, sessions niwa didn't
dispatch, any change to `niwa watch`, idle sessions with open work, the
per-host accuracy run, cross-host viewing, and the other #620 follow-ups.

## Problem Statement

The observer exists so a person who dispatches workers can learn, from one
record, which of them are stuck and why. It is also the reading that later
work will use to have niwa act on a stuck session. Running it on real hosts
showed the record isn't good enough for either.

**It reports busy sessions as waiting on a person.** Two runner states cause
this. Claude Code's agent listing sometimes reports a session at a permission
prompt while the session is running a tool call and its transcript keeps
growing; the observer believes the listing alone. And the runner's job state
can read "blocked" after a session asked a question inside its turn and the
question was refused, with no question or dialog left open; the observer
counts that state alone as a hold for a person. Either way the record says a
person is needed when none is.

**It misses dispatched sessions.** The observer watches only sessions a
dispatch handed it at launch. A session dispatched by a niwa build older than
the observer, or one whose hand-over failed, is never watched, even after the
observer starts again. The session-watcher design already promises a fill-in
of such sessions from niwa's own dispatch records, but nothing implements it.

**It records sessions niwa never started.** The session-watcher PRD's R8a,
added with the waiting-on-person record, has the observer write a line for any
Claude Code session on the host that waits on a person, dispatched or not.
That reaches past the sessions niwa is responsible for, into a person's own
interactive sessions, and mixes them into a record whose purpose is judging
dispatched work.

**It can run forever.** Finished and gone both require a process listing that
shows nothing working in the session's instance. When that listing can't be
taken (issue #660: on macOS, a dispatch from an environment whose `PATH` lacks
`/usr/sbin` hides `lsof`), every session reads "can't tell" on every pass,
none is ever let go, and the observer keeps running long after the last
dispatched instance was destroyed.

## Goals

A person who dispatches workers can open the observer's record and take it at
face value. A dispatched session flagged as waiting on a person is sitting on
a prompt or an open question that needs them; a busy session reads busy.
Every live session they dispatched is in the record, whether it was
dispatched before the observer started, while it was down, or after a reboot.
Their own sessions, started outside `niwa dispatch`, never appear. When the
last dispatched session is gone the observer ends, even on a host where it
can't list processes. With that, later work can let niwa act on a stuck
session from the record instead of a person confirming each one first.

## Terms

- **Dispatched session**: a session whose mapping under a workspace's
  `.niwa/sessions/` directory records the origin `niwa dispatch` writes
  (`dispatch`), or that has a marker in the observer's `watched/` directory.
  Only `niwa dispatch` writes either, so a session with a marker is
  dispatched even if a mapping for it records another origin.
- **Marker**: the file a dispatch writes in `~/.niwa/observer/watched/` to
  hand a session to the observer.
- **Listing row**: the session's entry in the runner's agent listing
  (`claude agents --json`), including its waiting-for text.
- **Job state**: the runner's per-session state file. Its fields that matter
  here are `needsAsk` (an open question), `needs` (a stated need), `block` (a
  block record), and `state` and `tempo`, which can read `blocked`.
- **Pending tool call**: a tool call in the transcript's main chain with no
  result yet.
- **Transcript growth**: the transcript's size is larger than at the
  observer's previous pass. The observer records each dispatched session's
  transcript size on every pass, whatever its listing row says, so the first
  pass after a session reaches a prompt can compare against the pass before.
- **Live** (for the start-up fill-in): a dispatched session whose instance
  directory exists and that the runner's agent listing holds a row for.
- **Pass**: one round of reads and record lines; passes run every two minutes
  by default.

## User Stories

- **Finding the worker that needs an answer.** As a developer with several
  dispatched workers, I want the sessions the observer flags as waiting on a
  person to be exactly the ones sitting on a prompt or an open question, so
  that a worker in the middle of a long tool call, or one whose in-turn
  question was refused, doesn't send me to check on it.
- **Coming back after the observer was down.** As a developer whose observer
  was killed, or whose host rebooted, I want the observer, once the next
  dispatch brings it up (or the next niwa command does, when a marker is still
  on disk), to record every live session I dispatched, so that nothing I
  started is missing from the record.
- **Dispatching by hand.** As a developer who runs `niwa dispatch` from a
  shell, with no Claude Code session above it, I want that worker recorded
  like any other dispatched session.
- **Several workspaces on one host.** As a developer with workers dispatched
  from more than one registered workspace, I want all of them in the one
  record.
- **Running my own sessions alongside.** As a developer who keeps an
  interactive Claude Code session open next to my dispatched workers, I want
  the observer to write nothing about it, nor about review sessions
  `niwa watch` starts, so that the record holds only work niwa dispatched.
- **Tearing down on a host with no process listing.** As a developer on macOS
  dispatching from a minimal environment, I want the observer to exit after I
  destroy my last instance, so that I don't have to find and kill it by pid.
- **Checking what landed.** As a maintainer reading the session-watcher plan,
  I want its step checklist to show which steps the merged code already meets,
  so that the plan's state matches the code.

## Requirements

### Functional

- **R1. A working session is not waiting on a person.** For a dispatched
  session whose listing row says it waits on a permission prompt, the observer
  also reads the transcript for a pending tool call and for transcript growth,
  and decides as follows:

  | Pending tool call | Transcript growth | Class | Waiting-on-a-person flag |
  |---|---|---|---|
  | yes | yes | working | not set |
  | yes or no | no | waiting on a permission prompt | set |
  | no | yes | can't tell, reason: listing and transcript disagree | not set |
  | unreadable | any | can't tell, reason: transcript unreadable | not set |
  | any | no earlier read of this session | can't tell, reason: no earlier transcript size | not set |

  The last two rows take precedence over the first three. The last row covers
  only the observer's first pass over a session (right after the observer
  starts, or the pass a newly dispatched session first appears); the next
  pass decides it by the other rows. A row reporting anything other
  than a permission prompt is classed as today.
- **R2. A blocked job state needs something pending.** A dispatched session's
  job state sets the waiting-on-a-person flag only when one of these holds: its
  `needsAsk` is an object, its `block` is an object, its `needs` is a
  non-empty string, or its listing row's waiting-for text names a question
  dialog or a permission prompt (the last subject to R1). A `state` or `tempo`
  of `blocked` with none of these sets no flag, and the session keeps the
  class its listing row gives it. A job state that can't be read is handled as
  today (can't tell, with its reason).
- **R3. Real waits are still caught.** A dispatched session holding an open
  question (`needsAsk` an object) is flagged as waiting on a person on the
  first pass that reads it. A session sitting on a permission prompt that is
  not working is flagged on the first pass R1 can decide: the pass it reaches
  the prompt, or the second pass the observer makes over it when the prompt
  was already there at its first. No other elapsed-time test applies; this matches the
  session-watcher PRD's R8 for dispatched sessions.
- **R4. Sessions dispatched before the observer are watched.** When the
  observer starts, whether for the first time on a host, after being killed,
  or after a reboot, it reads the mappings of every workspace in niwa's
  workspace registry and watches every live dispatched session from its first
  pass, including sessions dispatched before the observer existed, by an older
  niwa build, after a failed hand-over, or while it wasn't running. A mapping
  whose instance directory is gone, or that the listing holds no row for, is
  not watched. A mapping that doesn't parse is skipped and named once in the
  log. A workspace no longer present at its registered root is skipped. A
  marker with no mapping is watched as today. Each session appears in the
  record exactly once per pass while it is live, keyed by its session id, whether it came from a
  marker, a mapping, or both; the observer's lifetime lock keeps two observers
  from filling in at once.
- **R5. Only dispatched sessions.** The observer records only dispatched
  sessions, whoever ran the dispatch: another session, or a person at a shell,
  with or without a parent session. It writes no line for any other session on
  the host, including a person's own sessions, sessions whose mapping records
  another origin, and review sessions `niwa watch` starts. Every dispatched
  session stays in scope while the observer runs, including one dispatched
  after it started, until it is recorded finished or gone; a pass that reads
  it as can't tell doesn't drop it.
- **R6. The waiting-on-a-person record is narrowed.** The waiting-on-a-person
  flag, and the record of sessions waiting on a person added by the
  session-watcher PRD's R8a, cover dispatched sessions only. The record no
  longer carries lines for sessions niwa didn't dispatch, and the two classes
  that existed only for them, "waiting on a person" and "not waiting on a
  person", are removed from the class table.
- **R7. Exit without a process listing.** When the process listing can't be
  taken, a dispatched session whose instance directory no longer exists, and
  that the runner's listing holds no live row for, is recorded as gone on the
  first pass that finds its directory missing; the observer removes its marker
  and lets it go, and exits after the pass that leaves no
  dispatched session. If the runner's listing can't be read either, the
  session reads can't tell. No process can be working inside a directory that
  doesn't exist, so this keeps the intent of the session-watcher PRD's R12.
- **R8. A listing failure is said once.** When the process listing fails, the
  observer writes one log line naming the failure kind (the listing program is
  missing, permission denied, or it exited with an error) the first time that
  kind occurs in an observer's lifetime, and nothing more for repeats of the
  same kind. A different kind gets its own line. A restarted observer may say
  it again.
- **R9. The session-watcher documents say so.** The session-watcher PRD,
  design and guide each state: that the observer records only dispatched
  sessions; that it fills in live dispatched sessions when it starts; the two
  false-wait rules (R1, R2); and the exit without a process listing (R7).
  Their passages describing a record of sessions niwa didn't dispatch are
  removed or rewritten. Prose this work touches in those documents calls
  `niwa observe run` the observer; "watch" refers only to `niwa watch`.
- **R10. The plan's checklist matches the code.** Step 7 of the session-watcher
  plan is first restated to match R5 and R6: its items about sessions niwa
  didn't dispatch are rewritten to describe dispatched sessions only. Then
  each checklist item under steps 4 to 7 is ticked only when merged code meets
  it, with the name of a test or functional scenario that shows it, and an
  item no merged code meets stays unticked with the reason. Step 8 stays open.

### Non-functional

- **R11. Observe-only.** The observer still acts on no session: it doesn't
  stop, wake, resume, retask, message, approve or dismiss any session. The
  existing import and exec guards pass without loosening.
- **R12. Bounded cost.** The start-up fill-in (R4) reads only local files,
  starts no program beyond those the observer already runs, and makes no
  network call. It runs when the observer starts, not on every niwa command,
  so the restart check's cost from the session-watcher PRD's R4 is unchanged.
- **R13. Platforms.** R1 to R8 hold on macOS and Linux.
- **R14. Tests pass.** `go test ./...` passes, and so do the session-watcher
  functional scenarios, changed only where they asserted the behaviour R5 and
  R6 remove.

## Acceptance Criteria

Each criterion names the requirement it checks.

- [ ] (R1) A test plants a dispatched session the listing reports at a
      permission prompt, with a pending tool call and a transcript larger
      than at the previous pass; the record classes it working, with no
      waiting-on-a-person flag.
- [ ] (R1, R3) A test plants a dispatched session at a permission prompt with
      a pending tool call and a transcript the same size as at the previous
      pass; the record classes it waiting on a permission prompt, flagged.
- [ ] (R1) A test plants a permission-prompt row with transcript growth and no
      pending tool call; the record shows can't tell with the reason
      "listing and transcript disagree", not flagged.
- [ ] (R1) A test plants a permission-prompt row whose transcript can't be
      read; the record shows can't tell with the transcript-unreadable reason.
- [ ] (R1, R3) A test plants a permission-prompt row on the observer's first
      read of the session; that pass shows can't tell with the reason "no
      earlier transcript size", and the next pass, with the transcript
      unchanged, shows it flagged.
- [ ] (R2) A test plants a dispatched session whose job state reads `blocked`
      in `state` or `tempo` with no `needsAsk`, no `block`, empty `needs` and
      a listing row of working; the record classes it working, not flagged.
- [ ] (R2, R3) Separate tests plant a job state with a `needsAsk` object, one
      with a `block` object, and one with a non-empty `needs`; each is flagged
      on the first pass. A test plants a row whose waiting-for text names a
      question dialog; it is flagged.
- [ ] (R4) A test starts the observer on a home with two registered
      workspaces, each holding a live dispatched mapping and no marker; the
      first pass records both sessions.
- [ ] (R4) The same set-up with a marker already present for one session
      shows that session exactly once in each pass's lines.
- [ ] (R4) A test with a dispatched mapping whose instance directory was
      removed, and one the runner's listing holds no row for, records neither.
      A mapping that doesn't parse is skipped and logged once.
- [ ] (R5) A test dispatches a session with no parent session (as a person at
      a shell would): pass 1 records it; pass 2, with its transcript made
      unreadable, records it as can't tell; pass 3, with the transcript
      restored, still records it. A session dispatched while the observer is
      running is recorded from the next pass.
- [ ] (R1) A test runs a dispatched session working for two passes, then
      plants a permission-prompt row with no transcript growth; that pass
      flags it, with no can't-tell pass in between. A prompt row with no
      pending tool call and no growth is also flagged.
- [ ] (R5, R6) A test with a live listing row waiting on a permission prompt
      for a session with no mapping and no marker, one whose mapping records
      another origin, and one started by `niwa watch`, records no line for any
      of them.
- [ ] (R6) `ClassWaitingOnPerson` and `ClassNotWaitingOnPerson` are gone from
      the class table, and `TestGuideTablesMatchTheCode` passes.
- [ ] (R7) A test with the process listing failing on every pass and two
      dispatched sessions, one whose instance directory was removed and that
      the runner's listing holds no row for, and one still live, records the
      first gone and removes its marker on the first pass after its directory
      is removed, and keeps the
      observer running for the second; when the second's directory is also
      removed, the observer records a final pass and exits on that pass.
- [ ] (R7) With the process listing failing and the session's instance
      directory still present, the session reads can't tell and the observer
      keeps running. With the directory removed but the runner still listing
      the session live, it reads can't tell and the observer keeps running.
      With both the process listing and the runner's listing failing, it reads
      can't tell.
- [ ] (R8) A test injects a missing listing program on three passes and the
      log names it exactly once; injecting permission denied afterwards adds
      exactly one more line. A restarted observer meeting the missing program
      again names it once more.
- [ ] (R9) Each of the session-watcher PRD, design and guide carries a
      sentence that the observer records only sessions started with
      `niwa dispatch`, and passages describing the fill-in, R1, R2 and R7; the
      session-watcher PRD's R8a is rewritten to dispatched sessions only; and
      `grep` for "dispatched or not" and "sessions niwa didn't dispatch" in the
      three documents finds only lines stating they are out of the record.
- [ ] (R10) Step 7 of the session-watcher plan no longer has an item about
      recording sessions niwa didn't dispatch; every ticked item under steps 4
      to 7 names a test or scenario that exists in the repository and passes;
      every unticked one carries its reason; step 8's items are unticked.
- [ ] (R11) The observe package's import guard and the runner's exec allowlist
      pass unchanged, and no new code path in the observer writes to a
      session's instance, sends it input, or signals its process.
- [ ] (R12) A test runs the start-up fill-in with program starts and network
      dials recorded and sees neither; a test
      runs a niwa command other than `niwa observe run` and sees no mapping
      read.
- [ ] (R13) The tests above run in CI on Linux and in the macOS unit and
      functional jobs, and pass on both.
- [ ] (R14) `go test ./...` passes; the session-watcher functional scenarios
      pass; the PR lists every scenario it changed, and each change removes an
      assertion about sessions niwa didn't dispatch.

## Out of Scope

- Acting on a session in any way: retasking, resuming, waking, messaging or
  alerting. Acting on stuck sessions is later work this feature prepares for.
- Running the observer on a host with no dispatched session, or starting it at
  boot. The next dispatch starts it, and so does the next niwa command when a
  marker is still on disk (issue #652 is settled this way).
- Having every niwa command look for dispatched sessions that have no marker.
  The command check stays a marker read; the fill-in happens when the observer
  starts.
- Sessions started by `niwa watch`, a person's own sessions, and any other
  session niwa didn't dispatch.
- Any change to `niwa watch`.
- A class or rule for sessions that sit idle with open work and nothing armed
  to wake them; that case is parked.
- Renaming the observer's commands, files, log strings or the guide's file
  name. Only prose in the documents this work touches changes its wording.
- The per-host accuracy run of 200 stops (step 8 of the session-watcher plan).
- Viewing the record across hosts (#694).
- The other follow-ups in #620 (a status command, an import allowlist, odd
  punctuation in the runner's waiting reason), the dead-process planted case
  (#650), and the soft record bound (#651).

## Known Limitations

- A session whose marker is missing (an older niwa build, a failed hand-over),
  on a host where nothing else is dispatched and no marker remains, is picked
  up only when some later dispatch starts the observer, because the command
  check reads markers only.
- Telling a working session from one at a real prompt rests on the transcript.
  A session at a permission prompt reads can't tell for its first pass after
  the observer starts, and a session whose transcript lags its listing reads
  can't tell rather than either class. That keeps the record honest but adds
  can't-tell stops.
- A destroyed instance whose session the runner still lists as live keeps the
  observer running while the process listing is unavailable; that is the
  runner's state to clear, not the observer's.

## Decisions and Trade-offs

- **Narrow rather than keep the every-session record.** The every-session
  waiting-on-person record (session-watcher PRD R8a) is removed for sessions
  niwa didn't dispatch, not kept beside the dispatched record. Keeping it would
  leave the observer reading a person's own sessions and leave the record
  mixing them with dispatched work; the decision that the observer covers only
  dispatched sessions was made before this PRD and is carried here.
- **Fill in on start, not on every command.** Pre-existing dispatched sessions
  are found when the observer starts, not by every niwa command. Scanning
  every registered workspace on each command would break the restart check's
  50 ms budget; doing it at start covers the reboot and restart cases, since
  markers survive on disk and the next command or dispatch starts the
  observer.
- **Can't tell on the first read rather than a false flag.** Without an
  earlier transcript size, the observer can't tell a working session from a
  prompt, so it says so for one pass instead of flagging a session that may be
  busy. A real prompt is flagged one pass later.
- **Gone without a listing only when the instance is gone.** Without a process
  listing, a session is let go only when its instance directory no longer
  exists and the runner no longer lists it live. Letting go on the runner's
  word alone would contradict the session-watcher PRD's R12; requiring the
  listing would keep #660's observer running forever. A missing directory is
  the one case where no process can be working in the tree.
- **Restate step 7 before ticking it.** Step 7 of the session-watcher plan
  describes recording sessions niwa didn't dispatch, which this work removes.
  Its dispatched-session items are judged as written; its items about other
  sessions are restated to R5 and R6 first, rather than ticked as met by code
  this work deletes.
- **Prose only for the observer's name.** The documents this work touches say
  "observer" for `niwa observe run`; command names, file names and log strings
  keep "watcher", since renaming them would break tests, links and anyone's
  scripts for no gain in accuracy.
