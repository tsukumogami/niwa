---
schema: prd/v1
status: In Progress
problem: |
  A person can stop a niwa session and open the same conversation in another
  program that hosts Claude Code, or resume it in a plain terminal. niwa keeps
  treating the session as stopped. A cleanup can delete the folder that program
  works in, and handing the session a task or a grant change starts a second
  copy of the conversation. Cleanups and wakes also run unasked, so this can
  happen with nobody at the keyboard.
goals: |
  niwa sees that a stopped session is open elsewhere, says so, and leaves the
  session and its folder alone until it's free again. When it can't tell, it
  says that and removes nothing. Sessions nobody holds behave as they do today.
source_issue: 1641
absorbed:
  - docs/briefs/BRIEF-niwa-held-sessions.md
---

# PRD: Held Sessions

## Status

In Progress

Absorbed [BRIEF-niwa-held-sessions](docs/briefs/BRIEF-niwa-held-sessions.md); carried in Absorbed Brief.

## Absorbed Brief

This document absorbed the feature's brief, which framed why the work matters
before any requirement was written.

**The problem.** A person can carry on a stopped niwa session in another program,
and niwa still sees a stopped session it may clean up, wake or hand a task. Its
removal passes run unasked, so a launch elsewhere in the workspace can take the
folder from under them. A wrong guess of "nobody has it" deletes work.

**The outcome.** A person can work in the other program for an hour or a week
without thinking about niwa. Anyone who looks in niwa sees that another program
has the session, and a refusal names what's in the way and how to get past it.
When niwa can't tell, it says so and leaves everything in place. Once the session
is closed there, it can be handed a task, resumed or cleaned up as if it had never
left.

**The boundary.** On one machine, macOS or Linux: what niwa shows, every way it
removes, starts, stops, wakes or messages such a session, what force does, and the
return to ordinary use. Out of Scope below lists the rest.

## Problem Statement

niwa runs Claude Code sessions in the background, each in an instance: a folder
of its own with its own clones. Claude Code lets a person stop one of these
sessions and open the same conversation somewhere else, in Claude Desktop, in
another program that hosts Claude Code, or with a resume in a terminal. The
conversation goes on in the same folder.

niwa doesn't look for this. From its side the session is stopped, and three
kinds of harm follow.

- **Its folder can go.** Removal passes run before every launch in a workspace,
  and people run removals by hand. Some checks catch a program working inside
  the folder. Others depend on the order in which Claude Code lists the
  session's two rows, and forcing a destroy deletes the folder with the program
  still running.
- **A second copy can start.** On macOS with niwa 0.67.2, a retask of a session
  that another process has open makes Claude Code start a copy. The pass that wakes sessions by itself uses the same code.
- **niwa misinforms.** `niwa stop` says the session is already stopped, and
  `niwa sessions` shows nothing unusual.

People who move between niwa and a desktop program are affected now.

### Words used here

- A session is **held** while a live process other than niwa's own background
  worker has its conversation open. That process is the **holder**.
- niwa's answer about a session is **not held**, **held** or **can't tell**. In
  data these are the states `no`, `yes` and `unknown`. An **undecided** session is
  one niwa can't tell about.
- "Held" is this document's word. niwa already prints it with other meanings, so
  its output uses `open-elsewhere` (R3).

## Goals

- A person can work in a held session for as long as they like without losing
  files or finding a copy of the conversation.
- Anyone who asks niwa about the session, or asks niwa to act on it, learns that
  it's open elsewhere, what has it, and what would let the request through.
- A failed check never leads to a removal or a wake.
- Once the holder lets go, nothing about the session needs repair.

## User Stories

- As a developer who opened a stopped session in Claude Desktop, I want launches
  elsewhere in the workspace to leave its folder alone, so that I keep my
  uncommitted work.
- As a coordinator handing a session its next task, I want a refusal that says
  the session is open elsewhere, so that I can have it closed instead of ending
  up with two copies.
- As an operator removing a session on purpose, I want to know which process is
  in the way and whether force would help, so that I can finish the job without
  guessing.
- As an operator on a machine whose Claude Code keeps its records in a form niwa
  doesn't know, I want niwa to say it can't tell and keep those folders, so that
  an upgrade never costs me work.
- As someone whose session was waiting for a review when I took it over, I want
  that wait to be there after I close the program, so that the session still
  picks the review up.
- As the author of a program that shows niwa's sessions, I want the hold and
  "does force help" as data, so that I don't parse sentences.

## Requirements

### Telling a hold

- **R1. One answer.** For a Claude Code session that a session mapping or a
  `niwa watch` staged record names, niwa answers not held, held or can't tell. Every
  command and pass below uses that one answer. A session of another agent isn't asked about.
- **R2. What counts.** Any live process other than niwa's own background worker
  that has the conversation open is a holder, whether a host program or a plain
  terminal. A holder counts with or without the session's Claude Code job entry,
  and wherever it works. A terminal attached to a background session that's
  still running isn't a holder: that session is running, and niwa treats it as
  it does today. For a removal, the terminal still isn't one after that session stops. While niwa's own worker runs a session, the answer is not held even when
  another program has it open too. A removal is the exception: for it, that program is a
  holder.
- **R3. The words.** Output uses `open-elsewhere` for held and
  `open-elsewhere-unknown` for can't tell. The list of refusal reasons, and those
  of the reasons a wake, a notice or a watcher action waits, gain these two words,
  as they have for earlier reasons. No other closed set of values gains one, and
  no existing word changes meaning.
- **R4. A failed read is can't tell.** An answer of not held needs a read that
  worked. A missing source counts as "nothing is running" only when nothing
  suggests Claude Code has run background sessions there.
- **R5. A bad record is contained.** A live process's record that niwa can't use
  makes undecided only the session it names. When it names none, it makes
  undecided the sessions of the instance its process works in. When that process
  works outside every instance, or niwa can't tell where it works, every Claude
  Code session is undecided until the process ends. A record left by a process
  that has ended affects none. A record file whose name isn't a process id can't be
  tied to a process, so it counts as one niwa can't use for as long as it's there:
  it makes undecided the session it names, or every Claude Code session when it names
  none. A staged record or session mapping that niwa can't use makes undecided each
  instance that nothing else names and that it could name. A staged record with no session
  id makes its own instance undecided, once its session was started.
- **R6. What niwa says about a holder.** It gives the process id, whether it
  looks like a terminal or a host program, the entry point Claude Code recorded,
  when the process started, and the name of the program that started it. A part
  niwa can't read is left out. It never prints arguments or anything from the
  conversation.
- **R7. Room for a second source.** The data says where the answer came from.
  A later way of knowing about a hold, such as a program registering itself, can
  be added without changing or removing anything a program already reads.

### What people and programs see

- **R8. The listing.** `niwa sessions` shows a held session as open elsewhere
  with the holder's details, and a session niwa can't decide as can't tell with
  why the read failed. The JSON form and the Go library carry the same facts as
  new members, for all three states. The text listing adds nothing for a session
  whose answer is not held.
- **R9. Refusals.** A refusal caused by a hold names the holder and what clears
  it. One caused by can't tell says why the read failed and what clears it. Both
  say whether force would get past it. In a command with a JSON form, the
  document carries the reason word, the session's id, the holder or the failed read's
  cause, and whether force overrides the refusal, worked out when the command refuses.
  `niwa reap --verdict-only` is the exception: its document keeps its members, and
  its reason starts with the reason word. niwa calls a process Claude Code only when
  it can see that it is.

### Commands and passes

- **R10. Removals keep the folder.** The removals in the table below leave a held
  or undecided session's instance alone, with every worktree in it, its build
  trees and any job entry it has. The exceptions are R12's, and `niwa watch discard` on
  a review whose record has no session id. That one covers only the review's own missing
  id: another session recorded for the folder that is held or undecided keeps the review.
  A pass still removes other sessions' instances in the same run. `niwa destroy --workspace`
  removes a workspace whole or not at all, so one such session refuses all of it.
- **R11. No mark survives a refusal.** A refused `niwa retire` leaves no record
  that lets a later pass remove the session once it's free. If niwa can't take its
  mark back, it says so.
- **R12. Force.** Force never ends a process niwa didn't start, and never deletes
  a held session's folder. That includes a session niwa's own worker runs while another
  program has it open. It says to quit the holder and run the command again.
  For can't tell, force goes ahead only when niwa can list the machine's
  processes and none is working in the folder. Before it deletes anything, it prints
  which session it couldn't decide and why, and that a program working outside the
  folder may still have the session open. The guide says the same. Whatever the
  answer, when niwa can list processes, force doesn't delete a folder where a live
  Claude Code process works that isn't niwa's own session for that instance, or a process
  niwa can't identify. When it can't, and the answer is not held, both commands do what
  they do today, and a destroy that goes ahead warns. Forced reset still refuses, as
  today, when a damaged session mapping could name the instance.
- **R13. Stop.** `niwa stop` on a held session refuses and changes nothing. On a
  stopped but undecided session it succeeds as today and says it can't tell
  whether the session is open elsewhere, in its text and in its JSON form. A running
  session is stopped as today.
- **R14. No copy.** `niwa retask` and `niwa resume` refuse a held or undecided
  session and start nothing. niwa asks again after its last other check and
  before the launch, including between its own stop of a session and the wake
  that follows. A removal asks again right before it deletes.
- **R15. Grant changes.** A change to a held or undecided session's grant applies
  at once. Its notice is reported pending with the reason word, no session is
  started, and the notice goes out with the session's next wake or resume.
- **R16. Nothing unasked.** The session watcher, the wake pass, a `niwa watch`
  pass, the sweep of hook-made worktrees and the bring-back proposed in
  tsukumogami/niwa#740 never start, stop, wake, discard or report as gone a held
  or undecided session. The bring-back isn't built, so this feature's part is to
  give it the three answers.
- **R17. Waits stay unspent.** A wait that comes true while its session is held
  or undecided isn't spent. The first wake pass after release handles it under
  the ordinary rules.
- **R18. A held parent.** A watcher decision addressed to a held or undecided
  parent session stays with that parent, and is still there after release. It
  isn't sent elsewhere, and the record says the parent is open elsewhere, or
  that niwa can't tell.
- **R19. After release.** Once the holder's process ends, the next command or pass
  answers not held, with nothing to clear by hand.
- **R24. `niwa watch decide`, `niwa watch open` and an unfinished decision.**
  `niwa watch decide` ends every process that uses the review's folder or its koto
  store. On a held or undecided session it refuses, ends nothing and records no
  decision. It asks again once niwa's own worker has exited, before it ends each round of
  processes, and before it records anything when no process is left. It never ends a
  process it can see is a holder. `niwa watch open` refuses to attach to a held or undecided
  session, and asks again right before it attaches. When a document session's koto store
  holds a decision that niwa's record doesn't have yet, a `niwa watch` pass leaves the
  live store of a held or undecided session in place. All three are changed separately
  (tsukumogami/niwa#1713). Until then they act without asking.

| Command or pass | Not held | Held | Can't tell | With force |
|---|---|---|---|---|
| `niwa sessions` | as today | shown, with the holder | shown, with the reason | no force |
| `niwa stop` | as today | refuses | stopped session: succeeds, says it can't tell | no force |
| `niwa retask` | as today | refuses | refuses | no force; `--interrupt` doesn't override |
| `niwa resume` | as today | refuses | refuses | no force |
| Grant change | as today | applies, notice pending | applies, notice pending | no force |
| `niwa reap`, `--verdict-only`, and the pass before a launch | as today | keeps | keeps | no force |
| `niwa retire` | as today | refuses, no mark | refuses, no mark | no force; its "not over" override doesn't help |
| `niwa destroy` | as today | refuses | refuses | held: refuses; can't tell: R12 |
| `niwa destroy --workspace` | as today | refuses it all | refuses it all | no force |
| `niwa cleanup` | as today | refuses | refuses | no force; `--discard-unpushed` doesn't override |
| `niwa reset` | as today | refuses | refuses | held: refuses; can't tell: R12 |
| `niwa watch discard` | as today | keeps | keeps, except a review whose only undecided part is its own missing session id: as today, and says it can't tell | no force |
| `niwa watch` pass | as today | leaves alone | leaves alone | no force |
| `niwa watch decide` (changed separately) | as today | refuses, ends no process | refuses, ends no process | no force |
| `niwa watch open` (changed separately) | as today | refuses to attach | refuses to attach | no force |
| Sweep of hook-made worktrees | as today | keeps | keeps | no force |
| Session watcher | as today | leaves alone, says why | can't tell, leaves alone | no force |
| Wake pass | as today | holds the wake, wait unspent | holds the wake, wait unspent | no force |
| A watcher decision for this session as parent | as today | stays with it | stays with it | no force |
| Bring-back (tsukumogami/niwa#740) | answered not held | answered held | answered unreadable | no force |

### Quality

- **R20. Cost.** One command or pass reads the source once for all its sessions,
  once more for each removal in a reap, at most twice more for any other removal or
  a trim, and at most four times more for each attempt to wake a session. `niwa watch
  open` reads once more before it attaches, and `niwa watch decide` once more before
  each round of processes it ends and before it records. With 50
  live sessions and 500 records of ended processes, the median read takes under 50 ms on niwa's CI machines.
  `niwa sessions` never runs `claude` for the read, and runs no program at all
  unless a live process's record is damaged and names no session.
- **R21. macOS and Linux.** Both give the three answers by the same rules.
  Elsewhere the answer is can't tell when Claude Code has run background
  sessions there.
- **R22. Paired removal tests.** Each test that a held or undecided session's
  folder was kept removes an identical, free session's folder with the same
  command in the same run. When that second removal doesn't happen, the test
  fails and says it proved nothing.
- **R23. No key.** No test needs an Anthropic API key or a real Claude Code.

## Acceptance Criteria

Each criterion runs against stand-ins for Claude Code and for a holder. "Both
states" means once with a held session and once with an undecided one, whose live
record names it but doesn't say what kind of process it is, so its free twin stays
decided.

### The answer

- [ ] **AC1.** With a live holder, `niwa sessions --json` reports state `yes`,
  reason `open-elsewhere`, and the holder's process id, kind, entry point, start
  time and starting program, for a host program's record and for a terminal's.
  With one of those parts unreadable, it leaves that part out and keeps the rest.
  With two holders it names the one that started first.
  (R1, R2, R3, R6, R8)
- [ ] **AC2.** AC1's state is the same when the session's job entry has been
  deleted, and when the holder works outside the instance. (R2)
- [ ] **AC3.** A running background session with a terminal attached reports `no`.
  (R2)
- [ ] **AC4.** The state is `unknown`, with the cause, when the records folder is
  unreadable, when it is missing beside existing Claude Code job entries, and
  when a live process's record for the session lacks what tells a holder from a
  background worker, when the session's own job entry can't be read, and when a
  `.json` file in the records folder has a name that isn't a process id. One job entry
  that gives no session id niwa can use makes every session with no holder found `unknown`,
  except one niwa's own worker runs, which still reads `no`. (R4, R5)
- [ ] **AC5.** With Claude Code's job folder there and empty, and no records folder,
  the state is `no`, and `niwa reap` removes a finished session. (R4)
- [ ] **AC6.** A live process's record that names no session makes only instance
  A's session `unknown` when the process works in A, and the sessions of both A
  and B when it works outside both, and when its folder can't be read. Once the
  process ends, both are `no`. A `.json` file whose name isn't a process id makes only
  the session it names `unknown`, and every Claude Code session when it names none. Once
  it's gone, they are `no`. (R5)
- [ ] **AC36.** A staged record that can't be decoded, or has no usable instance path,
  makes `niwa reap` and `niwa destroy` keep an instance only it could name, and changes
  nothing for an instance a mapping or a good record names. A document staging cut short
  before its session started is still cleared by the next `niwa watch` pass. `niwa watch
  discard` still removes a review whose record has no session id once no session is listed
  in its folder, no process works there, no other session recorded for the folder is held
  or undecided, and Claude Code lists no other session that a session mapping names for it.
  It says before it removes anything that it can't tell whether the review is open
  elsewhere. On an
  instance only a damaged session mapping could name, `niwa destroy --force` refuses
  while any process works there, and otherwise says what it can't tell and goes ahead. In
  an instance with one running session, and one held by a process working outside it,
  `niwa destroy --force` and `niwa reset --force` refuse with `open-elsewhere`, and the
  running session isn't stopped. In an instance with one free session, and one held by a
  process working outside it, `niwa cleanup` on the free one refuses with `open-elsewhere`,
  its document has the held session's id, and the folder and both job entries remain.
  (R1, R5, R9, R10, R12)
- [ ] **AC7.** A record whose process id now belongs to a different process is
  ignored when the record is older than that process. When the record is newer, or
  the system can't say when the process started, the state is `unknown`. (R4, R5)
- [ ] **AC8.** A marker in the holder's command line, and one in its record outside
  the fields R6 names, appear nowhere in the listing or in any refusal. (R6)
- [ ] **AC9.** The text listing shows a held session as `open-elsewhere` with the
  holder's process id and kind, and an undecided one as `open-elsewhere-unknown`
  with the cause. (R8)
- [ ] **AC10.** For sessions nobody holds, the recorded text output of every
  existing command is unchanged and its JSON differs only by new members. The
  word lists for `exists`, the wake state and the removal answer are unchanged.
  (R3, R8)
- [ ] **AC11.** A test adds a second source that reports a hold with no process.
  The listing then names that source, and every member present before keeps its
  name, type and meaning. (R7)
- [ ] **AC12.** The Go library returns the same state, reason, cause, source and
  holder as the JSON form. (R8)
- [ ] **AC13.** A Codex session has no such answer, and an unreadable records
  folder changes nothing about it. (R1)

### Removals

- [ ] **AC14.** Each removal in the pairs table below keeps the session in both
  states, with the holder working outside the instance and the session's two rows
  listed in either order, and gives the reason `open-elsewhere` or
  `open-elsewhere-unknown`. The instance, a worktree and a build tree in it, and
  the job entry remain. The twin differs only in having no holder, and gets the
  result in the table. (R10, R22)
- [ ] **AC15.** AC14 holds for `niwa reap` and the pass before a launch when the
  session's job entry has been deleted. (R2, R10)
- [ ] **AC16.** When the holder appears after a removal's first check and before it
  deletes, the instance remains. (R10, R14)
- [ ] **AC17.** After `niwa retire` refuses the session, in both states, the hold
  ends and `niwa reap` runs. The instance remains, and a free session retired
  beforehand is removed by that same reap. The same holds when the holder appears
  after retire wrote its mark, and then no on-reap command runs. (R11, R14)
- [ ] **AC18.** `niwa destroy --force` and `niwa reset --force` on a held session
  refuse, the holder's process is still running afterwards, and the folder
  remains. The same forced command goes ahead on a free twin. This holds for a session
  `niwa watch` staged for a document too, which only its staged record names. (R12, R22)
- [ ] **AC19.** On an undecided session, those two commands go ahead when niwa's own
  worker runs none of the instance's sessions and no process works in the folder. They
  refuse when either isn't so, or when processes can't be listed. Forced reset still
  refuses when a damaged session mapping could name the instance, as today. A session
  niwa's own worker runs, with a record that can't be used naming it too, makes both
  refuse, and the text says to run `niwa stop` first. (R12)
- [ ] **AC20.** Those two commands refuse when a live Claude Code process with
  another conversation works in the folder, and neither ends it. When processes
  can't be listed and the session is free, destroy warns and goes ahead, and reset
  refuses as it does today. Both refuse when niwa can't tell what a process working in
  the folder is, and when a background session that isn't this instance's own, or a
  terminal attached to this instance's own session, works there. Both go ahead when only an ordinary program
  works there, and on niwa's own running session with no holder, one `niwa watch` staged
  for a document included. They still go ahead on that running session when a terminal is
  attached to it from outside the folder, whether or not the terminal's process has a
  record, and when that terminal is still there after reset has stopped the session. (R2, R12)
- [ ] **AC37.** While niwa's own worker runs a session, a program working outside the
  instance has it open too. `niwa sessions` says `no`. `niwa destroy` and `niwa reset`, with
  and without `--force`, refuse with `open-elsewhere` and name that program's process. The
  folder remains and both processes are still running. `niwa watch discard` on such a review
  refuses before it stops anything. The same holds when the program's command line only
  contains `claude attach` and the session's short id somewhere, as in a prompt. When the
  program appears after the first check of a
  forced destroy and before its first delete, the folder remains. (R2, R12, R14)
- [ ] **AC34.** When either command goes ahead on an undecided session, its output
  names the session, the cause and the risk, and that output is there even when the
  first delete then fails. On a free session nothing of the kind is printed. The
  guide describes the message and the risk. (R12)

| Command | What the free twin gets |
|---|---|
| `niwa reap`, and the pass before a launch | removed by the same run |
| `niwa reap --verdict-only` | the verdict that it would be removed |
| `niwa retire`, `niwa destroy`, `niwa cleanup`, `niwa watch discard` | removed by the same command |
| `niwa destroy --workspace` | a second, free workspace is removed |
| `niwa reset` | its folder is made anew |
| A `niwa watch` pass that discards a decided review | discarded by the same pass |
| Sweep of hook-made worktrees, conversation idle over 24 hours | its worktree is removed by the same sweep |

### Commands and passes

- [ ] **AC21.** `niwa stop` on a held session exits with a refusal, doesn't say
  "already stopped", and records no stop. On an undecided stopped session it
  exits 0 and says it can't tell, and its JSON document carries the state and the
  cause. (R13)
- [ ] **AC22.** `niwa retask`, with and without `--interrupt`, and `niwa resume`
  refuse in both states and with either row listed first, and the stand-in
  records no launch. (R14)
- [ ] **AC23.** When a holder appears between retask's stop and its wake, or after
  the first check of a resume or of a wake pass, nothing is launched. (R14, R16)
- [ ] **AC24.** A grant change, in both states, is in force at once, reports its
  notice pending with the reason word, and starts nothing. After release, the
  next retask delivers the notice. (R15, R19)
- [ ] **AC25.** One wake pass and one watcher pass each act on a free twin, and
  start, stop, wake and discard nothing for the session in either state. No
  record says the session is gone. (R16)
- [ ] **AC26.** The read answers held, not held and can't tell to a caller that asks
  the way tsukumogami/niwa#740 describes. (R16)
- [ ] **AC27.** A wait that comes true in either state is unspent after a wake pass,
  even when the conversation has newer turns than niwa's stop. After release the
  next pass wakes the session once. (R17, R19)
- [ ] **AC28.** A watcher decision for a worker whose parent is held or undecided is
  sent to nobody else, the record gives the parent's reason word, and the
  decision is still addressed to the parent after release. (R18)
- [ ] **AC29.** Every refusal above says in its text whether force would get past
  it. A held refusal names the holder's process id and says to quit it. An
  undecided one gives the cause. Where the command has a JSON form, the document
  carries the same facts and the session's id, and says force overrides only when running
  the same command with force would then go ahead. The `--verdict-only` document carries the
  reason word in its reason instead. When a record names a process that doesn't run
  Claude Code, the text says to check what it is before ending it. (R9)
- [ ] **AC30.** After the holder ends, every command in R10 to R15 and the listing
  gives the same result as for a session that was never held. (R19)
- [ ] **AC35.** Checked by the separate change R24 names: in both states, `niwa watch
  decide` leaves every process in the folder running and records no decision, `niwa
  watch open` attaches nothing, and a `niwa watch` pass leaves the live store in
  place when it finds a decision its record doesn't have. When the holder appears after
  decide has stopped niwa's session, no process is ended, and when it appears between two
  rounds, no further one is. A holder that works outside the folder, and appears after the
  stop, leaves no decision recorded, and neither does a worker that doesn't exit. When it appears after open's first check, nothing is
  attached. Each acts on a free twin. (R24)

### Quality

- [ ] **AC31.** A benchmark of one read with 50 live and 500 ended records has a
  median under 50 ms, and a test shows the read behind `niwa sessions` runs no
  program when every live record can be used. (R20)
- [ ] **AC32.** One `niwa reap` over 50 finished sessions makes one read, plus one
  for each removal. A wake pass over 10 sessions with nothing to wake makes one read,
  and at most four more for each attempt to wake one. (R20)
- [ ] **AC33.** AC1 to AC7 pass on macOS and on Linux in CI, with no API key set. A
  test of the code for other systems gets `unknown` when job entries exist.
  (R21, R23)

## Out of Scope

- **Sessions another program started fresh.** niwa has no instance of its own for
  them, so there's no folder to protect.
- **Asking the holder anything**, or moving a session between holders. niwa only
  observes here.
- **Letting a program register a hold.** R7 leaves room for it.
- **Ending a holder's process.** See the decision on force below.
- **`niwa worktree destroy` and the hook events that remove a worktree.** Both act
  on one named worktree, at the request of a person or of the session itself, and
  neither looks at whether a session is running today.
- **The session-start hook that makes an instance.** Today it can rebuild, and on a
  failure delete, the folder of a session it already made one for, whether or not anyone
  holds the session. tsukumogami/niwa#1715 fixes that.
- **`niwa worktree attach`.** It resumes a conversation recorded for a worktree, but
  nothing in niwa records one today, so it always refuses before it starts anything.
  Whoever makes it work has to ask this read first.
- **niwa's own running sessions under `niwa destroy --force`.** What force does to
  them is unchanged, with three exceptions. Force now refuses when a terminal attached to one
  works in its folder, when another program has the session open too, and when niwa can't
  tell whether one does.
- **Another machine's holder**, and agents other than Claude Code.

## Known Limitations

- niwa sees a holder only while its process runs. A program that shows a session
  but has let its process exit reads as free. Whether Claude Desktop does that
  hasn't been measured.
- A holder that starts a new conversation in the same window no longer holds the
  first one. The instance stays protected while the program works in it, by
  niwa's existing process checks and by R12, but niwa may wake the first
  conversation.
- A holder that keeps its records in a different Claude Code configuration folder
  can't be seen, except by those same checks.
- A holder can't be seen until it has started and written its record. A hold that
  starts just before or after the last read is missed.
- If a Claude Code release changes its records so that niwa can't read them, niwa
  removes no Claude Code session's folder unforced and wakes none until niwa is
  updated. That's the price of R4.
- If a release keeps its records somewhere else and leaves the old folder behind, niwa
  finds nothing wrong there and reads held sessions as free. The hand checks in the
  design are repeated for a new Claude Code release for this reason.
- `niwa sessions` doesn't list the sessions `niwa watch` stages for documents. A hold on
  one shows only when a command refuses or a pass keeps it.
- An instance a dispatch left with no session record has no session to ask about. niwa's
  cleanup of such leftovers keeps its own checks, which find a program working inside the
  folder and not one working elsewhere.

## Decisions and Trade-offs

- **niwa prints `open-elsewhere`.** "Held" is already a removal answer, a wake
  state and a session set aside for a person, and "attached" is a stop state.
  `open-elsewhere` is unused and reads correctly to someone who has never seen
  this document.
- **Force doesn't end the holder.** The alternative was to signal the process and
  then delete. That can lose what a person is typing, a host may start the
  process again at once, and the person asking may not be the one using it.
  Quitting the program is one step and safe. Ending it could be added later
  without breaking anything a program reads.
- **Force does override can't tell.** Otherwise a machine with a Claude Code niwa
  can't read would have folders that only deleting by hand could clear. The
  process check keeps force from deleting under anything niwa can see. It can't see
  a holder that works outside the folder, so the command says what it couldn't tell
  before it deletes.
- **Can't tell blocks a wake as well as a removal.** A wrong wake makes a copy of a
  conversation, which is harder to notice than a refusal.
- **`niwa stop` succeeds on can't tell.** Stop promises that niwa's own process
  isn't running, and that's still true.
- **A plain terminal counts as a holder.** Waking or removing the session does the
  same harm whoever has it open.
- **A viewer counts if it runs a process with the conversation open.** niwa can't
  see whether anyone will type, and treating a viewer as a holder only delays
  work.
- **`niwa worktree destroy` is left out, which narrows the brief.** The brief
  counted every way niwa can remove a worktree. This one is also how a held session
  clears up its own worktrees, and refusing it for a held session while allowing
  it for a running one would be odd.
- **A removal mark made before the hold keeps its meaning.** After release the
  ordinary rules decide whether it still counts. A hold protects a session while
  it lasts and doesn't undo what a person decided earlier.
