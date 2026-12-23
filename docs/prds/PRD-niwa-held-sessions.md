---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-niwa-held-sessions.md
source_issue: 1641
---

# PRD: Held Sessions

## Status

Draft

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
- **A second copy can start.** On 2026-12-21, on macOS with niwa 0.67.2, a retask
  of a session open in another program made Claude Code start a copy. The pass
  that wakes sessions by itself uses the same code.
- **niwa misinforms.** `niwa stop` says the session is already stopped, and
  `niwa sessions` shows nothing unusual.

People who move between niwa and a desktop program are affected now. The number
grows as other programs start listing niwa's sessions through its library.

### Words used here

- A session is **held** while a live process other than niwa's own background
  worker has its conversation open. That process is the **holder**.
- niwa's answer about a session is **not held**, **held** or **can't tell**.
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

- **R1. One answer.** For a Claude Code session niwa has a mapping for, niwa
  answers not held, held or can't tell. Every command and pass below uses that
  one answer. A session of another agent isn't asked about.
- **R2. What counts.** Any live process other than niwa's own background worker
  that has the conversation open is a holder, whether a host program or a plain
  terminal. A holder counts with or without the session's Claude Code job entry,
  and wherever it works. A terminal attached to a background session that's
  still running isn't a holder: that session is running, and niwa treats it as
  it does today.
- **R3. The words.** Output uses `open-elsewhere` for held and
  `open-elsewhere-unknown` for can't tell. No existing word in niwa's output
  changes meaning, and no existing closed set of values gains one.
- **R4. A failed read is can't tell.** An answer of not held needs a read that
  worked. A missing source counts as "nothing is running" only when nothing
  suggests Claude Code has run background sessions there.
- **R5. A bad record is contained.** One unreadable record affects only the
  sessions it could belong to. When niwa can't narrow that down, it affects
  every Claude Code session until the process it belongs to ends. A record left
  by a process that has ended affects none.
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
  the reason. The JSON form and the Go library carry the same facts as new
  members. A session that isn't held adds nothing to the text listing.
- **R9. Refusals.** A refusal caused by a hold names the holder and what clears
  it. Its data carries the reason word, the holder, and whether force overrides
  it. A refusal caused by can't tell carries the reason the read failed.

### Commands and passes

- **R10. Removals keep the folder.** The removals in the table below leave a held
  or undecided session's instance alone, with every worktree in it, its build
  trees and its job entry. They still remove other sessions' instances in the
  same run.
- **R11. No mark survives a refusal.** A refused `niwa retire` leaves no record
  that lets a later pass remove the session once it's free.
- **R12. Force.** Force never ends a process niwa didn't start, and never deletes
  a held session's folder. It says to quit the holder and run the command again.
  For can't tell, force goes ahead only when niwa can list the machine's
  processes and none is working in the folder.
- **R13. Stop.** `niwa stop` on a held session refuses and changes nothing. On a
  session that is stopped as far as niwa knows but can't be decided, it succeeds
  as today and says it can't tell whether the session is open elsewhere.
- **R14. No copy.** `niwa retask` and `niwa resume` refuse a held or undecided
  session and start nothing. niwa asks again after its last other check and
  before the launch, including between its own stop of a session and the wake
  that follows.
- **R15. Grant changes.** A change to a held or undecided session's grant applies
  at once. Its notice is reported pending with the reason word, no session is
  started, and the notice goes out with the session's next wake or resume.
- **R16. Nothing unasked.** The session watcher, the wake pass, a `niwa watch`
  pass, the sweep of hook-made worktrees and the bring-back of stopped sessions
  never start, stop, wake, discard or report as gone a held or undecided
  session.
- **R17. Waits stay unspent.** A wait that comes true while its session is held
  or undecided isn't spent. The first wake pass after release handles it under
  the ordinary rules.
- **R18. A held parent.** A watcher decision addressed to a parent session that is
  held stays with that parent. It isn't sent elsewhere, and the record says the
  parent is open elsewhere.
- **R19. After release.** Once the holder's process ends, the next command or pass
  answers not held, with nothing to clear by hand.

| Command or pass | Not held | Held | Can't tell | With force |
|---|---|---|---|---|
| `niwa sessions` | as today | shown, with the holder | shown, with the reason | no force |
| `niwa stop` | as today | refuses | succeeds, says it can't tell | no force |
| `niwa retask` | as today | refuses | refuses | no force; `--interrupt` doesn't override |
| `niwa resume` | as today | refuses | refuses | no force |
| Grant change | as today | applies, notice pending | applies, notice pending | no force |
| `niwa reap`, `--verdict-only`, and the pass before a launch | as today | keeps | keeps | no force |
| `niwa retire` | as today | refuses, no mark | refuses, no mark | no force; its "not over" override doesn't help |
| `niwa destroy` | as today | refuses | refuses | held: refuses; can't tell: R12 |
| `niwa destroy --workspace` | as today | refuses | refuses | no force |
| `niwa cleanup` | as today | refuses | refuses | no force; `--discard-unpushed` doesn't override |
| `niwa reset` | as today | refuses | refuses | held: refuses; can't tell: R12 |
| `niwa watch discard` | as today | keeps | keeps | no force |
| `niwa watch` pass | as today | leaves alone | leaves alone | no force |
| Sweep of hook-made worktrees | as today | keeps | keeps | no force |
| Session watcher | as today | leaves alone, says why | can't tell, leaves alone | no force |
| Wake pass | as today | holds the wake, wait unspent | holds the wake, wait unspent | no force |
| Bring-back of stopped sessions | as its own documents say | not brought back | not brought back, unreadable | no force |

### Quality

- **R20. Cost.** One command or pass reads the source once for all its sessions,
  and once more before each change it makes. With 50 live sessions and 500 records
  of ended processes, one read takes under 50 ms on a developer machine.
  `niwa sessions` starts no process to do it.
- **R21. macOS and Linux.** Both give the three answers by the same rules.
  Elsewhere the answer is can't tell when Claude Code has run background
  sessions there.
- **R22. Paired removal tests.** Each test that a held or undecided session's
  folder was kept removes an identical, free session's folder with the same
  command in the same run. When that second removal doesn't happen, the test
  fails and says it proved nothing.
- **R23. No key.** No test needs an Anthropic API key or a real Claude Code.

## Acceptance Criteria

Each criterion runs against stand-ins for Claude Code and for a holder.

### The answer

- [ ] **AC1.** With a live holder, `niwa sessions --json` reports state `yes`,
  reason `open-elsewhere` and the holder's process id, for a host program's
  record and for a terminal's. (R1, R2, R3, R6, R8)
- [ ] **AC2.** The same holds when the session's job entry has been deleted, and
  when the holder works outside the instance. (R2)
- [ ] **AC3.** A running background session with a terminal attached reports `no`.
  (R2)
- [ ] **AC4.** The answer is can't tell when the records folder is unreadable, when
  it is missing beside existing Claude Code job entries, and when a live
  process's record for the session lacks what tells a holder from a background
  worker. (R4)
- [ ] **AC5.** On a machine with neither job entries nor a records folder, the
  answer is `no`, and `niwa reap` removes a finished session. (R4)
- [ ] **AC6.** With one unreadable live record whose process works in instance A,
  A's session is can't tell and B's is `no`. When that process's folder can't be
  read either, both are can't tell. Once the process ends, both are `no`. (R5)
- [ ] **AC7.** A record whose process id now belongs to a different process is
  ignored. (R5)
- [ ] **AC8.** The holder's command-line arguments appear nowhere in the output of
  AC1 or in any refusal below. (R6)
- [ ] **AC9.** The recorded output of every existing command, for sessions nobody
  holds, differs only by new JSON members. (R3, R8)
- [ ] **AC10.** The JSON answer names its source, and a reader that ignores unknown
  members still parses the document when a second source is added in a test.
  (R7)
- [ ] **AC11.** The Go library returns the same state, reason and holder as the
  JSON form. (R8)

### Commands and passes

- [ ] **AC12.** For each removal in the table, held and can't tell are each tested
  in a pair: the session's instance, a worktree in it, a build tree in it and its
  job entry remain, and the free twin's instance is gone. For `reap` and the
  pass before a launch, the twin is removed by the same run. (R10, R22)
- [ ] **AC13.** The sweep keeps a hook-made worktree of a held session whose
  transcript is more than 24 hours old, and removes a free twin's. (R10, R16,
  R22)
- [ ] **AC14.** After `niwa retire` refuses a held session, the holder ends and
  `niwa reap` runs: the instance remains. (R11)
- [ ] **AC15.** `niwa destroy --force` and `niwa reset --force` on a held session
  refuse, the holder's process is still running afterwards, and the folder
  remains. (R12)
- [ ] **AC16.** On an undecided session, the same two commands go ahead when no
  process works in the folder, and refuse when one does or when processes can't
  be listed. (R12)
- [ ] **AC17.** `niwa stop` on a held session exits with a refusal, doesn't say
  "already stopped", and records no stop. On an undecided stopped session it
  exits 0 and says it can't tell. (R13)
- [ ] **AC18.** `niwa retask`, with and without `--interrupt`, and `niwa resume`
  refuse held and undecided sessions, and the stand-in records no launch. (R14)
- [ ] **AC19.** AC18 holds whichever of the session's two rows Claude Code lists
  first. (R14)
- [ ] **AC20.** When a holder appears between retask's stop and its wake, retask
  refuses and the stand-in records no wake. (R14)
- [ ] **AC21.** A grant change on a held session is in force at once, reports its
  notice pending with `open-elsewhere`, and starts nothing. After release, the
  next retask delivers the notice. (R15, R19)
- [ ] **AC22.** One pass of each unasked actor in R16 over a held session and an
  undecided one makes no change to either, and the watcher's record doesn't call
  either gone. (R16)
- [ ] **AC23.** A wait that comes true during a hold is unspent after a wake pass,
  even when the conversation has newer turns than niwa's stop. After release the
  next pass wakes the session once. (R17, R19)
- [ ] **AC24.** The watcher's record for a worker whose parent is held says the
  parent is open elsewhere, and nothing is sent to anyone else. (R18)
- [ ] **AC25.** Every refusal above carries, as data, its reason word and whether
  force overrides it. That value is true only for an undecided session with
  `niwa destroy` or `niwa reset`. A held refusal also carries the holder. (R9)

### Quality

- [ ] **AC26.** A benchmark of one read with 50 live and 500 ended records is under
  50 ms, and a test shows `niwa sessions` starts no process. (R20)
- [ ] **AC27.** One `niwa reap` over 50 finished sessions makes one read plus one
  for each removal. (R20)
- [ ] **AC28.** AC1 to AC7 pass on macOS and on Linux in CI, with no API key set.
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
  neither looks at whether a session is running today. Being stricter for a held
  session than for a running one would stop a held session clearing up after
  itself.
- **niwa's own running sessions under `niwa destroy --force`.** What force does to
  them is unchanged.
- **Another machine's holder**, and agents other than Claude Code.

## Known Limitations

- niwa sees a holder only while its process runs. A program that shows a session
  but has let its process exit reads as free. Whether Claude Desktop does that
  hasn't been measured.
- A holder that starts a new conversation in the same window no longer holds the
  first one. The checks niwa already has for a process working in the folder
  still keep the instance.
- A holder that keeps its records in a different Claude Code configuration folder
  can't be seen, except by those same checks.
- A few milliseconds pass between the last read and the change it guards. A hold
  that starts in that window is missed.
- If a Claude Code release changes its records so that niwa can't read them, niwa
  removes no Claude Code session's folder unforced and wakes none until niwa is
  updated. That's the price of R4.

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
  process check keeps force from deleting under anything niwa can see.
- **Can't tell blocks a wake as well as a removal.** A wrong wake makes a copy of a
  conversation, which is harder to notice than a refusal.
- **`niwa stop` succeeds on can't tell.** Stop promises that niwa's own process
  isn't running, and that's still true.
- **A plain terminal counts as a holder.** Waking or removing the session does the
  same harm whoever has it open.
- **A viewer counts if it runs a process with the conversation open.** niwa can't
  see whether anyone will type, and treating a viewer as a holder only delays
  work.
