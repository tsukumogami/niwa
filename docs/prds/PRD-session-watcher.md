---
schema: prd/v1
status: In Progress
problem: |
  niwa dispatches background agent sessions and nothing deterministic watches
  them afterward. A session stopped on a prompt, a limit, an error or a dead
  process is noticed only where a coordinator was told to look and a script
  exists, and no reader of the runner's state classifies stopped sessions in a
  way anyone has checked. Work that will later get stuck sessions moving can't
  start until a reading exists that has been judged against what sessions did
  next.
goals: |
  Every host with a dispatched session has exactly one niwa watcher running,
  started by niwa itself with nothing installed, that classifies each session
  on every pass, says "can't tell" whenever it can't, acts on nothing, never
  keeps a unit from removal, and leaves a record a person can read and score
  against the accuracy bar the acting work has to clear.
absorbed:
  - docs/briefs/BRIEF-session-watcher.md
---

# PRD: session-watcher

## Status

In Progress

Absorbed [BRIEF-session-watcher](docs/briefs/BRIEF-session-watcher.md); carried in Absorbed Brief.

The brief was folded into this PRD and has no separate file; the link above is the absorption record the document format requires, and the brief's content is the Absorbed Brief section below.

## Absorbed Brief

The brief framed the gap from the operator's side. niwa launches background
sessions and then stops paying attention to them, so a session stopped on a
prompt, a limit, an error or a dead process is caught only where a
coordinator was told to run a watch script and the script exists. One worker
sat on a permission prompt for about twelve hours with three messages queued
behind it. Getting stuck sessions moving is the larger aim, but acting on a
wrong reading does real harm, and no single runner source tells a stuck
session from a healthy one, so the classification has to be observed and
judged before anything acts on it.

The outcome it set: on any host with only niwa installed, one watcher runs
for as long as dispatched sessions exist, shared by every one of them,
restarted by the next niwa command if it dies, with nobody setting up a timer
or a service. It keeps one host-level record a person can read, pass by
pass, of what each session looked like, its class, and what the watcher would
have done. A session it can't read clearly is "can't tell", and a session is
finished or gone only by removal's own test. It changes nothing, and never
stands between removal and a finished unit, so whoever designs the acting
work can judge the classes host by host from the record.

Its six journeys (a fresh host getting a watcher without setup, many
dispatches sharing one, a dead watcher coming back on the next command, a
reviewer planting known stops, the accuracy check gating the acting work, and
removal not held up by the watcher) are the user stories and acceptance
criteria below. Its boundary is carried by the requirements and Out of
Scope: acting on sessions, per-session facts, start at login, changes to
removal's keep rule or the koto call beneath it, retiring the stopgap
scripts and keep-alive, alerts and approvals, presence, and other hosts all
stay out.

## Problem Statement

niwa launches every background agent session in a workspace and then pays it
no further attention. When a session stops, on a permission prompt, a
question dialog, a usage limit, a failed request, a crash, an idle retirement
or a deliberate stop, nothing in niwa notices. Stalls are caught today by
shell loops that a coordinator's brief told it to start, on hosts where the
script exists, and every look wakes the coordinator's model. A host with no
such script left a worker on a permission prompt for about twelve hours while
three messages queued behind it.

The people affected are operators who run dispatched workers on their own
machines, and the coordinators that dispatch them. Both pay for the gap: the
operator in work that silently stops, the coordinator in model turns spent
checking.

Getting stuck sessions moving is the larger aim, and it can't come first. An
action taken on a wrong reading cuts off a healthy turn, resumes a session
stopped on purpose, or treats a live idle worker as finished, and the runner's
state is easy to misread. No one source separates a stuck session from a
healthy one. The session listing calls a session that ended its turn waiting
on a person "idle". The job state file lags turn boundaries and is filled in
by a classifier over the agent's last message. A usage limit shows only at
the transcript's tail. A deliberate stop and an idle retirement differ only in
the runner's daemon log. An unreadable listing has already been misread as
"stopped" and turned a live worker into a finished one. niwa's one existing
reader of this state reads a single file and calls every blocked session
"awaiting input".

So three things are missing now, and every later piece of the session-watch
work depends on them: something running on every host to look, a
classification that admits when it can't tell, and a record of each reading
that a person can check against what the session did next.

## Goals

- An operator on any host with only niwa installed finds a watcher running
  whenever a dispatched session exists there, and none when none does.
- There is never more than one watcher per host, however many dispatches race
  and from however many workspaces.
- A watcher that dies is restarted by the next niwa command, which says so.
- Every pass is recorded where a person can read it: what each session looked
  like, the class it got, the runner version, and what the watcher would have
  done.
- The record is good enough to judge: a reviewer can plant known cases, find
  them, and compute the accuracy figures the acting work is gated on.
- The watcher changes nothing about any session and never stands in the way of
  removal.

## User Stories

1. As an operator on a fresh host, I want a watcher to appear when I dispatch
   my first worker and disappear when my last session ends, so that sessions
   are watched without my installing or configuring anything.
2. As an operator running many workers across two workspaces, I want every
   dispatch to reuse the one watcher already running, so that the host never
   carries competing watchers or duplicate records.
3. As an operator whose watcher was killed, I want the next niwa command I run,
   whatever it is, to tell me the watcher was missing and start it, so that a
   gap lasts no longer than the time until I next use niwa.
4. As a reviewer, I want to run throwaway sessions into known stops and find
   each one in the record under the right class, with the runner version and
   the action the watcher would have taken, so that I can tell whether the
   classifier works on the release in use.
5. As the person deciding whether niwa may start acting on a host, I want a
   summary of that host's record against the accuracy bar, including the stops
   people reported as wrongly classed, so that the decision rests on counted
   evidence and not on impressions.
6. As an operator removing finished units, I want removal to behave exactly
   as it does without a watcher, so that the watcher never becomes a reason a
   unit is kept.
7. As the maintainer of the koto-derived working states, I want each watcher
   class to correspond to exactly one of those states, so that a session never
   reads one way in niwa's record and another in the koto view.

## Requirements

### Functional

**Starting, lifetime and one per host**

- **R1. Starts on dispatch.** When niwa dispatches a background session on a
  host and no watcher is running there, niwa starts one before the dispatch
  command returns. A watcher that can't be started doesn't fail the dispatch;
  the dispatch prints one line saying the watcher isn't running and why.
- **R2. One per host.** At any moment at most one watcher runs per host, for
  the operating-system user, across every workspace that user has on the host.
  Two or more dispatches started at the same moment, from the same or
  different workspaces, end with exactly one watcher, and when one was already
  running it is the same process as before. Whatever a watcher that died
  left behind (a lock, a process id, a partial record line) never stops a new
  one from starting, and a process id now used by an unrelated process is
  never taken for a running watcher.
- **R3. Lifetime.** The watcher keeps running while at least one session niwa
  dispatched on the host is not finished or gone. A session recorded as can't
  tell counts as not finished or gone, however long it stays so. Once none is
  left it records a final pass and exits within ten minutes. Sessions niwa
  did not dispatch never keep it running.
- **R4. Restart by any command.** Every niwa command, including the hidden
  ones its hooks run, checks whether a watcher should be running and isn't;
  the watcher's own entry point is the only exception. When dispatched
  sessions that are not finished or gone exist on the host and no watcher
  runs, the command prints one line saying the watcher was missing, starts
  it, and carries on with its own work. The check reads only local files,
  runs no other program, and adds under 50 ms to a command on a host with 100
  dispatched sessions.
- **R5. No install.** Nothing beyond the niwa binary is installed or
  configured for the watcher to run: no launchd or systemd unit, no timer, no
  setup command, no shell profile change.
- **R6. Visible.** A person can ask niwa whether the watcher is running and
  get its process id, its start time, the time of its last pass and where its
  record is.

**Observing and classifying**

- **R7. Passes.** The watcher looks at every watched session at least once
  every five minutes while running, and records a pass within five minutes of
  starting.
- **R8. What it watches.** Every session niwa dispatched on the host, from any
  workspace, is in every pass until it is recorded as finished or gone. A
  session dispatched before the observer, `niwa observe run`, started is in
  its first pass too: on start the observer fills in a marker for each live
  dispatched session in a registered workspace that has none.
- **R8a. Dispatched sessions only.** The observer, `niwa observe run`,
  records only sessions niwa dispatched, the ones it holds a marker for. A
  runner session niwa didn't dispatch, a person's own interactive session or
  a review session `niwa watch` starts among them, is out of its scope: the
  observer reads nothing for it and writes no line for it. A dispatched
  session's line carries whether it waits on a person, decided from its
  state on the first pass that reads it, with no elapsed-time test. (Added
  2026-12-03 to record every session waiting on a person, dispatched or not;
  narrowed to dispatched sessions by PRD-session-watcher-accuracy.)
- **R9. Classes.** Each watched session gets exactly one class per pass, from
  a closed set: working; finished; waiting on a permission prompt; waiting on a
  question dialog; turn ended waiting on someone; stopped by a usage limit;
  stopped by a failed request; stopped on purpose; retired by the runner;
  process died (a crash, or a kill from outside the runner, with the runner
  still listing the session); gone (removal's test says the session is gone
  and nothing works in its tree); can't tell. The design may split a class
  but may not merge two of these, and a split class keeps its parent's koto
  state under R23.
- **R9a. Stops.** A stop is a watched session leaving working: the first pass
  in which it gets any class other than working after a pass in which it was
  working, or its first pass if that is not working. Each stop is counted once,
  under the class that first pass gave it, can't tell included. The accuracy
  figures in R19 and R26 count stops, never pass entries. A pass in which R11
  applies neither starts nor ends a stop; the next readable pass carries on
  from the pass before it.
- **R10. Can't tell.** When the sources a class rests on disagree, are missing,
  are unreadable, or carry a value the watcher doesn't recognise, the session
  is recorded as can't tell, with the reason. A class is never inferred from
  the absence of a signal alone.
- **R11. Unreadable listing.** When the runner's session listing can't be read
  or parsed in a pass, every watched session is recorded as can't tell for
  that pass, none as stopped, finished or gone.
- **R12. Finished or gone by removal's test.** A session is classed finished
  or gone only when niwa's removal would treat its unit's session as gone,
  including the check that no process is still working in the unit's tree.
  The watcher reaches that test through the same niwa code removal runs, not
  through a copy of it and not by calling the tools underneath it directly.
  When the process listing behind that check can't be read, a session whose
  instance directory no longer exists and which the runner's listing holds
  no live row for counts as having no process in its tree, since none can
  work in a directory that is gone; every other part of the test still
  applies. So the observer still lets go of such a session, removes its
  marker and exits once none is left. A session whose instance still exists,
  or that has a live row, isn't let go without a listing.
- **R12a. Listing failures logged once.** A session listing or process
  listing that fails is logged once per kind of fault for the observer's
  lifetime, not once per pass. The kinds are missing (the program that lists,
  or a file it reads, can't be found), denied (a permission error) and failed
  (anything else).
- **R13. Would-have action.** For each session in each pass the record names
  the action the watcher would have taken if it acted, from a closed list the
  design fixes, with "leave alone" for can't tell and for every session
  stopped on purpose.

**The record**

- **R14. Host level, outside every instance.** The watcher's process runs
  from, and its record lives in, a host-level niwa location that is outside
  every workspace instance and every runner job directory.
- **R15. Contents.** Each pass entry, as niwa prints it, carries: when it
  ran; the watcher's process id; the runner version; and for each session its
  id, its workspace and instance, the values it read from each source that
  decided the class, the class, the reason, and the would-have action. On
  disk, a session whose reading didn't change since the pass before may be
  stored as a reference to its earlier entry, so long as niwa prints the
  full entry.
- **R16. Readable by a person.** The record is plain text, one entry per line,
  readable and searchable with standard tools, and niwa can print it filtered
  by session id, by a start time and an end time, or both.
- **R17. Bounded.** The record and everything stored beside it take no more
  than 64 MiB on disk per host. Pass entries for sessions that are working may
  be dropped first; every stop entry, planted-case entry and correction from
  the last thirty days is kept, and so is the last working entry before each
  stop, so stop counts never change when entries are dropped.
- **R18. Corrections.** A person can mark a recorded stop as wrongly classed,
  naming it by session id and the time of its stop entry, and naming the class
  they say is right. The correction is stored beside the record, never by
  editing it. Only a person's niwa command writes one; the watcher never does.
- **R18a. Planted cases.** Before or after running a throwaway session into a
  known stop, a reviewer can register it with niwa as planted, naming its
  session id and the class it should get. Planted-case entries are stored
  beside the record like corrections.
- **R19. Accuracy summary.** niwa prints, for the host's record, the number of
  stops, the number and share recorded as can't tell, the number and share a
  person marked as wrongly classed, each planted case with the class it should
  get and the class it got, and whether the record meets each of the four
  conditions in R26. Both shares are out of all stops.

**Acting on nothing**

- **R20. No action on sessions.** The watcher never stops, wakes, resumes,
  respawns, retasks or removes a session, never sends one a message or a
  prompt, never approves a request and never answers a question. The only
  runner commands it runs are the read-only session listing and the version
  query, and it calls no niwa code path that stops, wakes, resumes, retasks,
  removes or messages a session.
- **R21. No writes outside its own record.** The watcher writes nothing inside
  any workspace instance, runner job directory, transcript, or koto store, and
  never writes or clears the mark that says a unit is over or any keep record.
- **R22. Never keeps a unit.** Nothing about the watcher, its process, its
  working directory, its open files, its locks or its record, causes niwa's
  removal to keep a unit. The watcher holds no instance lock.

**Staying in step with koto**

- **R23. One mapping.** Each class in R9 other than can't tell maps to exactly one of the four
  working states the koto status work derives: working, idle, stopped at a
  prompt for a person, stopped. The mapping is written down once, and both
  niwa's record and its docs name the same one. Can't tell maps to none of
  them, and the record says the state is unknown.
- **R24. No dependency either way.** The watcher runs, and gives the same
  classes, with no koto installed. Any koto record it reads is optional input:
  when it's missing or unreadable the watcher classifies from the runner
  alone. The koto-derived states never read the watcher's record.

### Non-functional

- **R25. Cost.** A pass makes no network call and starts no model turn. On a
  host with 100 runner sessions a pass completes in under five seconds of wall
  time, and the watcher uses no more than 1% of one CPU averaged over an hour.
- **R26. Accuracy bar.** A host's record passes when all four hold: it has at
  least 200 stops; every planted case got the class it should; fewer than 1 in
  100 stops carries a correction; and no more than 1 in 5 stops is can't tell.
  A correction is a person's judgment by definition, and the planted cases
  are the objective check beside it. These figures are what the later acting work is gated on; this feature
  makes them measurable, and they're proposals to revisit against the first
  weeks of record.
- **R27. Platforms.** R1 to R25 hold on macOS and Linux.
- **R28. Runner churn.** The runner version is recorded on every pass. A
  source the watcher reads that changes shape on a new release produces can't
  tell, not a wrong class.

## Acceptance Criteria

- [ ] On a host where niwa was just installed and nothing else set up, a
      reviewer dispatches one worker and sees the watcher reported as running
      and a pass recorded within five minutes. After that session ends, they
      see the watcher gone within ten minutes, with a final pass recorded.
- [ ] The reviewer dispatches five more workers, at least two at the same
      moment and from two workspaces on the host, and sees exactly one watcher
      process, with the same process id as before, and all six sessions in its
      record. They end five sessions and see the watcher still running for the
      sixth. A scripted run of ten dispatches started together, repeated
      twenty times, never leaves more than one watcher process.
- [ ] The reviewer kills the watcher's process while dispatched sessions exist,
      runs an unrelated niwa command, and sees it print that the watcher was
      missing and start it; the next pass is recorded within five minutes.
- [ ] The reviewer runs throwaway sessions into a permission prompt, a question
      dialog, a clean finish and a killed process, and finds each in the record
      under the right class, with the runner version and the would-have
      action (the killed process as process died). The runner's daemon log and
      each session's job timeline show no stop, wake, resume or message in
      that time, and a process trace of the watcher shows it running no
      runner command other than the session listing and the version query.
- [ ] The reviewer stops a worker while a test run it started is still going in
      its tree, and sees the session recorded as neither finished nor gone in
      every pass until that run ends.
- [ ] The reviewer makes the runner's session listing unreadable for one pass
      and sees every watched session recorded as can't tell for that pass, none
      as stopped, finished or gone, no new stop counted for that pass, and the
      watcher still running while those sessions stay can't tell.
- [ ] With the watcher running, the reviewer has niwa remove a finished unit and
      sees it removed, with nothing of the watcher's named as a reason to keep
      it.
- [ ] On each of two hosts whose record holds at least 200 classified stops, the
      reviewer plants one known case each of a permission prompt, a question, a
      usage-limit stop, a deliberate stop, a clean finish and a dead process,
      finds every one classed correctly, records corrections for any stop they
      judge wrongly classed, and sees niwa's accuracy summary report fewer than
      1 in 100 marked wrong and no more than 1 in 5 can't tell. Missing any of
      the four conditions in R26 fails that host. Each planted case is
      registered with niwa as planted, and the summary lists each one with
      the class it should get and the class it got.
- [ ] A reviewer reads the class-to-state mapping and finds every class in R9 other than
      can't tell mapped to exactly one of working, idle, stopped at a prompt for a person,
      or stopped, and finds niwa's record and docs naming the same mapping.
- [ ] A reviewer checks the host for installed units and finds no launchd or
      systemd entry, timer or profile change made by niwa.
- [ ] A reviewer lists the files the watcher has open and its working directory
      and finds none inside a workspace instance or a runner job directory.
- [ ] A reviewer snapshots the modification times and contents of every
      workspace instance, runner job directory and koto store on the host,
      lets the watcher run ten passes, and finds nothing changed by the
      watcher's process.
- [ ] A reviewer asks niwa whether the watcher is running and gets its process
      id, start time, last pass time and record location, matching what the
      operating system and the record show.
- [ ] A reviewer makes the watcher impossible to start (for example by making
      its host-level location unwritable), dispatches a worker, and sees the
      dispatch succeed and print one line saying the watcher isn't running.
- [ ] On a host where niwa dispatched nothing, a reviewer starts an
      interactive runner session by hand and sees no watcher start, and, with
      a watcher already running for one dispatched session, ends that session
      and sees the watcher exit even though the hand-started session is still
      open.
- [ ] On a host with 100 dispatched sessions recorded, a reviewer times an
      unrelated niwa command with the watcher running and finds the added time
      under 50 ms; they time a pass and find it under five seconds, and read
      the watcher's CPU time over an hour and find it under 1% of one CPU.
- [ ] A reviewer asks niwa for the record filtered by one session id and gets
      only that session's entries, each one line of plain text; filtering the
      same file with a standard text tool gives the same entries.
- [ ] A reviewer records a correction on one stop and finds the record's file
      unchanged, the correction stored beside it, and the accuracy summary
      counting it. A reviewer with a record older than thirty days finds every
      classified stop and correction from the last thirty days still present
      and the record's total size under 64 MiB.
- [ ] A reviewer replays a pass against a runner listing whose fields have
      been renamed and sees every affected session recorded as can't tell
      with the reason, and the runner version in the pass entry.
- [ ] On a host with no koto installed, a reviewer runs the four throwaway
      sessions above and sees the same classes recorded, and finds that
      removing the watcher's record leaves the koto-derived states for those
      sessions unchanged.
- [ ] A reviewer replays the classifier over a captured set of source
      snapshots holding at least one example of every class in R9 (failed
      request, retired by the runner, turn ended waiting on someone, working,
      process died and gone included) and gets the expected class for each.
      The same set with sources made to disagree, removed, or carrying an
      unknown value gives can't tell with a reason naming the source.
- [ ] For every unit on a test host, a reviewer compares the watcher's record
      with removal's own verdict in a dry run: no session is recorded finished
      or gone whose unit removal would keep for liveness or for a process in
      its tree.
- [ ] A reviewer prints one pass entry with niwa and finds every field R15 lists, and
      finds every session's would-have action drawn from the design's closed
      list, with leave alone on every can't tell and every stopped on purpose.
- [ ] A reviewer kills the watcher with a signal it can't catch, leaving its
      lock, process id and a partial last line behind, puts an unrelated
      process on that process id where the platform allows, runs any niwa
      command, and sees a new watcher start and record a pass.
- [ ] A reviewer lists the locks and network connections the watcher holds
      over ten passes and finds no instance lock and no network connection,
      and finds no model turn started by it in the runner's listing.
- [ ] A reviewer checks the record's directory after a simulated thirty-one
      days of entries and finds it under 64 MiB with every stop, planted case
      and correction from the last thirty days present.
- [ ] Over one hour with the watcher running, a reviewer finds no gap longer
      than five minutes between consecutive pass entries, and finds a session
      that sat at one permission prompt for the whole hour counted as one stop.
- [ ] With the watcher killed, a reviewer triggers one of niwa's hidden hook
      commands and sees the watcher started; tracing that command shows it
      ran no other program for the check and read no file outside the host
      and its workspaces.
- [ ] Every criterion above that runs on a host passes on both a macOS host and
      a Linux host.

## Out of Scope

- **Acting on sessions.** Getting a session past a dialog, bringing a stopped
  one back and waking an idle one are later milestones that read this record
  and are switched on for a host only after its record passes R26.
- **Per-session facts.** A session's mode, a recorded reason to wait, and the
  time a person was last active belong to a separate milestone. The watcher
  doesn't need them to classify.
- **Start at login or after a reboot.** A later milestone offers it as an
  opt-in setting for sessions stopped by a restart when no niwa command
  follows.
- **Removal's keep rule and the koto call beneath it.** Both are unchanged. The watcher reuses its
  finished-or-gone test and feeds nothing into it.
- **Retiring the coordinator watch scripts and the session-armed keep-alive.**
  Both stay until the acting work replaces them.
- **Alerts.** niwa sends no notification of any kind; the runner's own push
  stays the only alert.
- **Presence.** The watcher doesn't try to know whether a person is attached
  to or reading a session.
- **Other hosts.** Each host's watcher covers that host's sessions only.

## Decisions and Trade-offs

- **The lifetime counts only dispatched sessions.** The observer records
  dispatched sessions only (R8a), and a session niwa didn't dispatch never
  keeps it running. Otherwise a person's own interactive
  sessions would keep a niwa process alive on a host where niwa dispatched
  nothing.
- **Accuracy is measured from corrections, not from a second classifier.**
  "Reported wrong by a person" needs somewhere to report it, so the PRD adds
  a correction a person writes beside the record. A second automated
  classifier to grade the first was rejected: it would have to be trusted for
  the same reasons this one does.
- **Classes are finer than the four koto states.** The acting work needs to
  tell a permission prompt from a question and a limit from a failed request,
  which the four states don't. The mapping in R23 keeps the two views
  consistent without forcing the coarser set on niwa.
- **A dispatch never fails because the watcher didn't start.** Dispatch is the
  thing operators depend on; the watcher is restarted by the next command.
