---
schema: design/v1
status: Planned
problem: |
  A stopped niwa session can be open in another program that hosts Claude Code,
  or in a plain terminal, and no niwa command or pass looks for that. Claude
  Code then lists the session twice, and niwa's code takes whichever row it
  meets first or last, so the same situation can keep a folder, delete it or
  start a second copy of the conversation. niwa needs one read that answers
  not held, held or can't tell, cheap enough for a listing that is called all
  day, and used by every command and pass.
decision: |
  niwa reads the small record Claude Code writes for each of its processes. A
  live process that names the session and isn't niwa's background worker is a
  holder. While that worker runs, the answer is no, and only a removal also asks
  whether another program has the session beside it. One new package,
  internal/sessionhold, does the read and answers no, yes or unknown for each session. Every command and pass asks it once with its
  other reads and again right before it changes anything. The listing, the Go
  library and refusals carry the answer in one new member, open_elsewhere. A
  record niwa can't use makes undecided only the sessions it could belong to.
  Force never ends the holder's process, and never deletes the folder of a session
  it can see another program has open, even one that niwa's worker runs too.
rationale: |
  The records name both the session and the process, cost a few milliseconds,
  and need no claude call, so one read serves the listing, the removal pass and
  the watcher. The session listing's two rows were weighed and would mean
  starting claude for niwa sessions, and they don't show a hold on a session whose
  job entry was deleted. A separate member keeps today's parsers working and
  leaves room for a program that registers itself. The cost is reliance on a
  file format Claude Code doesn't document, so anything unexpected in it reads
  as can't tell and keeps the folder.
upstream: docs/prds/PRD-niwa-held-sessions.md
user_visible_surface: true
decision_provenance: inline-resolved
---

# DESIGN: Held Sessions

## Status

Planned

## Context and Problem Statement

niwa decides what a session is doing from `claude agents --json --all`. For a
session another program has open, that listing has two rows with the same session
id: the background job, with no process, and the holder, with one. niwa has no
rule for this, and its code differs by path:

- `findSessionRow` (`internal/cli/retask.go`), which retask, cleanup and the wake
  pass go through, takes the first row. With the job's row first it sees an
  ordinary stopped session and wakes it, and Claude Code starts a copy.
- `runningSessionsIn` (`internal/cli/destroy_session.go`), behind reap, retire and
  destroy, lets the last row win.
- `niwa watch discard` takes the first row, and would run `claude rm`.
- `niwa sessions` never runs `claude`, so it sees neither.
- The process check in the removal rule keeps an instance that any process works
  in. It says nothing about a holder working elsewhere, and `destroy --force`
  skips it.

Claude Code also writes one small file for each of its processes,
`<config folder>/sessions/<pid>.json`. On macOS, the file of a process that isn't a
background worker has the session's id, `kind: "interactive"`, no job id, and an
`entrypoint` such as `sdk-ts` or `sdk-cli`. A niwa background session's has
`kind: "bg"`, `entrypoint: "cli"` and a job id. niwa already reads these files one process at a time, in
`internal/callerplace` (who is calling), `internal/cli/reset_check.go` (is a
session's process left) and `internal/observe/sources` (what is it waiting for).
None looks through the folder for a session.

The code this touches is moving. The branch for tsukumogami/niwa#1653 has moved
the session listing to `internal/sessionlist` and exports it with a compatibility
promise, and has moved the removal pass to `internal/removalpass`. Its documents say
that a held session reads as gone, and a test there compares a whole row before and
after a takeover.

The fix for tsukumogami/niwa#1696 makes retask, resume and `niwa watch discard`
leave such a session alone when the listing shows it, with the word
`open-elsewhere`. They ask one function, `sessionOpenElsewhere` in
`internal/cli/open_elsewhere.go`, which reads the listing's rows. It needs
`claude` to run, can't say which process has the session, and has no "can't tell".

## Decision Drivers

- **A failed read is never "not held".** The cost of a wrong "not held" is deleted
  work or a second conversation. (R4)
- **One answer everywhere.** Every command and pass uses the same read. (R1)
- **Cheap.** One read a command for all its sessions and a few more before a change, each
  under 50 ms with 50 live sessions and 500 old records, and no program run for `niwa sessions` unless a live record is damaged.
  (R20)
- **One bad file doesn't stop the machine.** (R5)
- **Nothing programs parse today changes.** New members only, with room for a
  holder that registers itself. (R3, R7)
- **It fits the exported library.** The read is usable from `internal/sessionlist`,
  from the removal pass and from `internal/observe`, which may not import packages
  that act on sessions, directly or through another.
- **Simple.** Right in the common case, and "can't tell" elsewhere.

## Considered Options

### Decision 1: What niwa reads to see a hold

Resolved inline.

The answer has to separate a holder from niwa's own worker, cover a holder working
anywhere, and cost little.

Key assumptions:

- Claude Desktop and a plain terminal write the same kind of file in the same
  folder. Unmeasured; see Checks by Hand.
- The file has the same fields on Linux. Unmeasured.

#### Chosen: Claude Code's process records

Read the names in `sessions/` once, drop those whose process has ended, and open
the rest. A session is held when a live process's record names it, its `kind`
isn't `bg`, and no live `bg` record names it too. A removal leaves that last test out. It takes no `claude` call, it
gives the process id and entry point the person needs, and niwa already has
checked readers for the files on both systems.

#### Alternatives Considered

- **The two rows of `claude agents --json --all`.** They show the hold too, and
  most commands fetch them already. But it starts a Node program, which
  `niwa sessions` must not do, and the row doesn't say what kind of process it is.
  A holder of a session whose job entry was deleted is one row that looks like any
  other session.
- **A process working in the session's folder.** niwa has this check and keeps it.
  It can't name the session, misses a holder working elsewhere, and on macOS runs
  `lsof` over every process, which is too slow for a listing.
- **Both of the first two, needing agreement.** Two sources that disagree give more
  "can't tell" answers and a second thing to explain, and no case was found where
  the listing knows of a hold the records don't.

### Decision 2: Where the read lives

Resolved inline.

#### Chosen: a small package, `internal/sessionhold`

It sits beside `internal/jobstate` and imports only the standard library, two packages
that import nothing of niwa's (`internal/jobstate`, for its session id check and size
limit, and `internal/scrub`), and a new `internal/procinfo`. `internal/procinfo` receives
`ReadProc`, `ProcInfo` and the start-time comparison, which move out of
`internal/callerplace`. The moved code gains what today's lacks: an error that means
"no such process" and nothing else, one that means "not supported on this system",
and a comparison that can say it couldn't compare. `callerplace` keeps its exported names as
aliases, so its callers don't change. Both packages join the library list in the
export branch's `source_test.go`, and neither reaches a package `internal/observe` is barred from.

The move comes with the wiring. tsukumogami/niwa#1653 edits `internal/callerplace/ancestry.go`,
so the read is written first and uses `internal/callerplace` where it is. The two errors and
the comparison are added there, in files that branch doesn't touch. Until the move,
`internal/sessionhold` reaches `internal/workspace` and `internal/agentplan` through
`internal/callerplace`, so the move has to land before the watcher imports it.

"No such process" is definite only when the system says so for that number. A process
table that isn't mounted, or that hides a process, fails like one without the process.
So a failed read is followed by signal 0, which sends nothing, and only `ESRCH` counts.

#### Alternatives Considered

- **`internal/callerplace`, where the process code is.** It imports
  `internal/config` and `internal/agentplan`, which `internal/observe` may not
  reach.
- **`internal/enginebase` on the export branch.** Same problem, and it can't exist
  on main before that branch merges.
- **`internal/cli`.** The exported library can't import it.
- **`internal/removal`.** The listing, the wake pass and the watcher would depend
  on the removal rule for something that isn't about removal.

### Decision 3: How the answer is published

Resolved inline.

#### Chosen: one new member, `open_elsewhere`, on the session row and on refusals

It's an object with a three-value `state`. The member is absent for a session of
another agent. Adding a member keeps a document's version under niwa's rule.

#### Alternatives Considered

- **A new value of `exists`, such as `held`.** `exists` is a closed set, and a
  program that switches on it would meet a value it doesn't know. It also answers
  another question: a held session exists.
- **Reuse of `held`.** The library's `Session.Held` means set aside for a person,
  and a removal answer and a wake state use the word too.
- **`attached`.** The wake pass uses it for a terminal attached to a running
  background session, the case this feature must not call held.
- **A plain boolean.** It has no place for can't tell, so a reader would take a
  failed read for "no".

### Decision 4: What one bad record does

Resolved inline.

A live process's record that niwa can't use could belong to any session. The PRD
asks for the smallest set of sessions that is still safe.

#### Chosen: narrow by the id it names, then by where its process works

If the session id can be read, only that session is undecided. Otherwise niwa reads
the file once more, in case it was being written. If that fails, it asks the
system where the process works: inside an instance, that instance's sessions are
undecided. Anywhere else, or when the system won't say, all are. The record of a
process that has ended is not opened, unless its number is in use again. A `.json`
entry whose name isn't a process id has no process to ask about. niwa can't show that
its process has ended, so the entry counts until someone moves it away: against the
session it names, or against all when it names none or can't be read.

#### Alternatives Considered

- **Every session is undecided.** Simple and safe, but one damaged file would stop
  every cleanup and wake on the machine when the process is plainly in one
  instance.
- **Skip it and warn.** That is a failed read turned into "not held".
- **Every session only when its process works in an instance, none otherwise.** A
  holder can work anywhere, so this would miss one.

### Decision 5: What force does to a process niwa didn't start

Resolved inline.

#### Chosen: never end it; tell the person to quit the program

`--force` doesn't get past a hold. For can't tell it does, when niwa sees no worker of
its own running one of the instance's sessions, can list the machine's processes, and
none works in the folder. Before it deletes, the command prints what it couldn't tell. A
person who forces a removal accepts the risk that's left, and has to be told what it is.

#### Alternatives Considered

- **End the process, then delete.** One command does the whole job. But it can lose
  what someone is typing, a host program may start the process again at once, and
  the person running the command may not be the one using the session.
- **Refuse for can't tell as well.** On a machine whose records niwa can't read, a
  folder could then only be removed by hand, with none of niwa's checks.

## Decision Outcome

niwa reads Claude Code's process records, in one small package, and turns them
into one answer for each session. The listing publishes that answer in a new
member. Every command and pass that could remove, wake, stop or message a session
asks for it once with the rest of its reads, and again right before it acts.

The choices hold together because each leans on the same facts. Process records
name both the session and the process, so the answer can be about one session
(Decision 1), a bad record can be narrowed (Decision 4), and a refusal can say
which program to quit (Decision 5). The records need no `claude` call and no wide
import, so the same code serves the listing, the library and the watcher (Decision
2). Because the answer is its own member with its own `source`, a program that
registers itself later adds a source and changes nothing else (Decision 3).

### Answers to tsukumogami/niwa#1641

- **What "holds" means.** Any live Claude Code process with the conversation open
  that isn't niwa's background worker, a plain terminal included. A read-only
  viewer holds the session if it runs such a process. One that only shows a saved
  conversation runs none, and isn't seen.
- **Where the fact comes from, and how fresh.** `sessions/<pid>.json`, on macOS and
  Linux, with the process checked alive at that moment by its start time. It's
  read again right before each change.
- **What unreadable looks like.** The causes under Key Interfaces. No caller
  can take one for "not held": the zero value of the answer is can't tell.
- **Whether the two existing checks fold in.** No. The attached-terminal check is
  about a running background session, where closing niwa's worker would close
  someone's terminal. This read calls that session not held, for a removal too. The prompt-owner
  check reads which plugin hook owns a dialog and never looks at a process. A
  bring-back that stops a stalled, running session needs both this read and the
  attached-terminal check.
- **Cost.** One read a pass for all candidates, then the few more before each change
  that the Cost paragraph under Data Flow counts.
- **For the bring-back in tsukumogami/niwa#740.** `no` is not held, `yes` is held,
  `unknown` is unreadable. Its `Config.Holder` calls `sessionhold` and nothing
  else, at the three moments that design names.

## Solution Architecture

### Overview

```
 <config folder>/sessions/<pid>.json      internal/procinfo
                 \                        (alive? start time, parent)
                  v                          v
               internal/sessionhold.Read  -> Snapshot -> Of(session) -> Answer
                                                             |
        +------------------+-----------------+---------------+--------------+
        v                  v                 v               v              v
  session listing    removal rule and   stop, retask,    wake pass,    bring-back
  and Go library     hand removals      resume, grants   watcher       (#740)
```

### Components

- **`internal/procinfo`** (moved code, with the wiring): one process's start, parent and
  name, and whether a record's `procStart` matches. Until then `internal/callerplace` has it.
- **`internal/sessionhold`** (new): the read and the answer.
- **`internal/clidoc`**: the `OpenElsewhere` type, the two reason words, and
  `force_overrides` on `Refusal` and `Blocker`. `WatchDiscardReview` gets both members.
- **`internal/sessionlist`** and the exported `Session`: the listing's member and
  the library's fields.
- **`internal/removalpass`**: `OpenHold`, which every pass calls before its first step
  and again right before the delete. `internal/removal` gets no new fact on `Unit`: a
  fact is read once, and the second question needs a fresh read.
- **`internal/testutil`**: a holder stand-in, a process that writes its own record
  with a given session, kind and entry point and works in a given folder.
  `claudestub` learns to list a second row, in either order.

### Key Interfaces

```go
package sessionhold

type State int // Unknown (the zero value), Held, NotHeld

func (s State) String() string // "unknown", "yes", "no"

const Source = "process" // of every answer

type Answer struct {
    State     State
    Cause     string  // why a read failed, for Unknown
    Holder    *Holder // for Held
    RecordPID int     // for Unknown, the process whose record can't be used
    JobEntry  string  // for Unknown, the folder in JobsDir of the job entry at fault, for showing
    WorkerPID int     // a live bg process whose record names the session, whatever State is
}

func (a Answer) Reason() string // open-elsewhere, open-elsewhere-unknown, or empty

type Holder struct {
    PID        int
    Kind       string    // "terminal" or "program"
    Entrypoint string    // as Claude Code recorded it
    Since      time.Time // when the process started
    Program    string    // the name of the program that started it
}

type Config struct {
    SessionsDir, JobsDir string
    WorkingDir func(pid int) (string, error) // nil: can't be told
    InstanceOf func(dir string) string       // the instance a folder is in, or ""
    Attached   func(pid int, short string) bool // whether pid is `claude attach <short>`; nil: no
}

func Read(c Config) *Snapshot
func (s *Snapshot) Of(ids []string, short, instance string) Answer
// ForRemoval is Of without the rule that a live bg record means no.
func (s *Snapshot) ForRemoval(ids []string, short, instance string) Answer
// NotOurs: a live record that can't be used, isn't bg, or is bg for a session not in ids.
func (s *Snapshot) NotOurs(pid int, ids []string) bool
```

`Of` answers for one session. Its `ids` are the session's own id and, when it differs,
the id it runs under now. A folder can have several sessions, and each is asked about
alone, because a running one answers `no` and would hide a held one beside it. For the
folder a `yes` from any of them wins, then `unknown`. `NotOurs` takes the ids of all of
them together.

`WorkerPID` is filled in by both functions, whatever the answer is and wherever that
process works. Force needs it: it treats a running session more strictly, and `ForRemoval`
passes over the worker's own record when it decides. It is 0 when the records couldn't be
read at all, when the worker's own record can't be used, and when a job entry niwa can't use
hides the second id the worker runs under. So a caller reads 0 as "none was seen" and never
as "none runs". When the records couldn't be read at all, `NotOurs` is true for every
process.

An id that isn't a session id, or no id at all, gives `unknown` with the cause
`niwa-record-unusable`, unless Claude Code's job folder is there and empty and its records
folder is missing, which gives `no`. A hold under a good id beside a bad one is still a `yes`.

Every removal asks `ForRemoval`, and everything else asks `Of`. They differ in the first of
these, and share the second:

- While niwa's own worker runs, `Of` says `no`, since the session is running and niwa treats
  it as such. But another program can have it open as well, and `niwa destroy --force`
  deletes a running session's folder without stopping it. So `ForRemoval` still counts a
  live record that isn't `bg`, beside the worker's own.
- Both leave out a `claude attach` process for the short id they are given, which is a
  terminal showing the worker. They do so whether or not the worker still runs: reset,
  `niwa watch discard` and retask stop the worker and read again, and the terminal may
  outlive it for a moment. With an empty short id, nothing is left out. Removals pass the
  short id. A caller of `Of` passes none, except retask and `niwa watch decide`, and only
  for the reads after their own stop. They start doing so once Check D has shown that such
  a terminal ends without carrying on the conversation. Until then they pass none and
  refuse.

`Attached` decides the second. It reads that one process's own arguments, and says yes only
when the process runs Claude Code, its first argument is exactly `attach` and its second is
exactly the short id of the session's job. Anything else, arguments that can't be read
included, counts as a holder. It doesn't use the wake pass's `pgrep` search
(`attachProcessFound`), which matches anywhere in a command line. There a false match only
delays a wake, and here it would let force delete a folder. `internal/removal` already
reads the first two words of a command line (`readProcCommand`), and `Attached` needs a
third. It never prints them.

The caller passes that short id. It comes from the session mapping's
`Handle`, the staged record's `ShortID` or the job entry seen at the first read, since
`niwa watch discard` has removed the job entry by its last one. With no short id known, the
process counts as a holder.

A command that acts on a folder has to know its sessions. Most have a session mapping. A
session `niwa watch` staged for a document has none, and only its staged record names it.
So a function in `internal/removalpass`, beside `ReadReviewKeeps` and comparing paths as
it does, returns the Claude Code sessions of every mapping and every staged record that
name the folder. It reads launch records too: a dispatched instance whose mapping is lost
still has one, and it names the session. The removals and decide use it. The listing, the library and commands
that take one session ask about that session.

Some staged records don't give an id:

- A document record whose session never started (`Launched` unset, and the job entries
  can be read and none is in its folder) has no session, so nothing is asked and the next
  pass clears it up as today.
- A record whose folder is gone isn't asked about.
- Any other record with no session id makes its folder can't tell, so a `niwa watch` pass
  leaves it. `niwa watch discard` still removes such a review once Claude Code lists no
  session in its folder and no process works there, as it does today. A person
  names the review, so discard goes on. Before it removes anything or asks its question, it
  prints on standard error that niwa can't tell whether a program working elsewhere has the
  session open. It asks the removal rule about registered holds only for this case, since
  the question about processes would otherwise keep the review. For a document's record the way
  out is `niwa destroy --force`.

  Only the review's own missing id is excused. Discard still refuses when a session mapping
  names a session for the same folder and Claude Code lists it, running or stopped, as
  `otherSessionsWhy` does today. It also asks `ForRemoval` about each session that the
  function above returns for the folder, listed or not, at both of its reads. When one of
  them is held or undecided, the review is kept, with that session's id and its reason word.
- Where Claude Code keeps no `sessions` folder, every answer is can't tell, and a review's
  record could never be cleared. So a person's `niwa watch discard` goes on for a record
  whose instance is gone, when the job folder could be read, no entry in it is the
  session's, every entry in it can be used, the `sessions` folder is absent, and no hold,
  no record of another session and no wake owed keeps it. It asks before the first change
  and again before the record goes, and says that it went on. While the instance is there
  it refuses, and a pass never does this. The way out is `niwa stop`, `niwa destroy`, then discard.
- A record that can't be read or decoded, or whose instance path is missing, relative or
  can't be resolved, may name any folder. So may one in a record folder that can't be
  listed. Each folder is then can't tell when no mapping and no good record names it, and
  its name is one a dispatch or a `niwa watch` pass gives.

A session mapping that can't be used is treated the same way: when `UnreadMayName` gives a
reason for a folder, and no good staged record names it, the folder is can't tell. Forced reset still refuses there, as today.

These have the cause `niwa-record-unusable`. The text names the record, or says that the
records can't be listed. It says to repair the record, or to move its file away once its
session is known to be finished. `niwa destroy --force` gets past it for one
folder, and forced reset does so only for a staged record. Neither clears the record.

Today's lookup of a session's second id, `ResumedRunningID`, can't be used for this: it returns
the first id when a read fails, when two records disagree and when the tie to the
instance fails, and it ignores `CLAUDE_CONFIG_DIR`. The new read takes
`resumeSessionId` from the session's own job entry under `Config.JobsDir` and asks
about both ids. The second id is the session's as much as the first, so its own job entry
is read the same way, and so on until no entry names a new id. When such an entry can't be
read, or two entries name different second ids for one id, the answer is `unknown`
(`job-entry-unreadable`). A job entry
that is gone isn't a failed read: only the first id is asked about. Nor is a folder with no
state file, or an entry that goes between the listing and the read. The entries are read with
the records, in the same `Read`. One isn't read again in case it was being written, as a
process record is: Claude Code was seen to put a new file in its place, not to write over
the old one.

An entry counts as another session's only when something in it shows that it is. So one
that gives no valid `sessionId` counts for every session, whatever its folder is called: one
that isn't JSON, is too large, isn't a regular file of the user's, or whose folder is a
symlink. An entry that names another session, one that is none of this session's ids, counts
for that session alone, even when its second id can't be read. The exception is one whose
folder's name is the start of one of this session's ids. It contradicts itself, and leaves
this session undecided too.

The folder's name can't set an entry aside, because a folder named for the second id would
look like another session's, and that is the entry that ties the two ids. Nor does a good
entry of the session's own. A session resumed as a new job could leave its old entry
readable, while the new one, which has the second id, is damaged.

The cost is that one damaged entry gives `unknown` for every session with no holder found,
until a person clears it. That is accepted, because a missed holder loses work and a stopped
cleanup doesn't. The answer names the entry's folder in `JobEntry`. When several are damaged
it names one, and the next answer names another once that is cleared.

One job entry with two different ids has been seen. On 2026-12-24, on one Linux machine,
`sessionId` and `resumeSessionId` differed in 1 of 55 entries, and that entry's folder was
named for the first eight characters of `sessionId`. Only those two fields and the folder's
name were read. That is the shape niwa's `claudestub` and its other readers of the field
already assume. Two things still aren't known: whether the running session really uses the
second id, and what the entry holds after the session is continued a second time. Seeing
either takes a real Claude Code session, on a person's account, that comes back under a new
id, and the hand checks have no steps that bring that about (row 14 under "Facts Nobody Has
Measured").

`WorkingDir` comes from the one-process reader `internal/removal` has
(`Env.ReadProcess`), and `InstanceOf` from the list of instances.
`internal/sessionlist` builds both for the listing and the library, since it already
imports `internal/removal` and `internal/workspace` and the library can't import
`internal/cli`. The commands take them from there. `internal/observe` may import
neither, so `internal/cli` hands the watcher the finished read.
`Kind` is `terminal` for the entry point `cli` and `program` for any other. It is
left out when the record has none. `WorkingDir` is called only for a bad record
that names no session.

**The JSON member**, on a listing row and on a refusal:

```json
"open_elsewhere": {
  "state": "yes",
  "reason": "open-elsewhere",
  "source": "process",
  "holder": {
    "pid": 4242, "kind": "program", "entrypoint": "sdk-ts",
    "since": "2026-01-15T14:03:11Z", "program": "Claude"
  }
}
```

`cause` appears with `unknown` and is one of `records-missing`,
`records-unreadable`, `record-unusable`, `job-entry-unreadable`,
`niwa-record-unusable` and `system-unsupported`. For `record-unusable`, `record_pid` names the process, so a
person knows where to look. That number may belong to an unrelated process by now, so
the text calls it a Claude Code process only when `callerplace.RunsClaude` says it is
one. Otherwise it says to check what the process is before ending it. For
`job-entry-unreadable`, `job_entry` is the name of the entry's folder in Claude Code's `jobs`
folder, and the text says that the entry can't be used and that moving the folder away once
its session is known to be finished clears it. `job_entry` is missing when nothing of the
name is left once it is made safe to print. The text then says to look in the `jobs` folder
for a folder whose name can't be shown. The guide says
from the start that `source`, `cause` and the holder's `kind` can gain values, and
that a reader decides on `state` alone. It gives readers four more rules:

- A missing `open_elsewhere` isn't "no". An older niwa sends none, and neither does a
  session of another agent. A reader that has to know treats it as not answered.
- `holder` can be missing on a `yes`, and any member of it can be. A second source may
  know of a hold and no process.
- `holder` is one process. When several have the session open, it's the one that started
  first. Once that one is quit, the next answer names another, so a reader asks again and
  doesn't take one exit for a release.
- A `no` on a running session doesn't rule out another program. It says that niwa's own
  worker runs the session, and a program can have it open beside that worker. A removal
  looks for such a program, so it can still refuse with `open-elsewhere`.

For an entry whose name isn't a process id, the cause is `record-unusable` and
`record_pid` is left out. The text then says that a file in Claude Code's `sessions` folder
has a name niwa doesn't know, and that moving any `.json` file whose name isn't a number out
of that folder clears it. The line a pass prints when it keeps something names the file,
made safe to print, so that a person knows which one to move.

On a refusal, and in the documents of `niwa stop` and `niwa watch discard`, the member also
has `session_id`, the id of the session it's about. A folder can have several sessions, and
`niwa sessions` doesn't list the ones `niwa watch` stages for documents. A listing row leaves it out, since the
row has the id. It's also left out when no session is known, as for a damaged record. The
member's description in `internal/clidoc` names every document that has it: the
session listing, the refusal, `niwa.stop/v1` and `niwa.watch.discard/v1`.

A later source adds `"source": "registered"`. A `yes` from any source wins, then
`unknown`, then `no`.

**The library** gains `OpenElsewhere`, `OpenElsewhereReason`,
`OpenElsewhereCause`, `OpenElsewhereSource`, `OpenElsewhereHolder`,
`OpenElsewhereRecordPID` and `OpenElsewhereJobEntry` on `Session`.
Its rule already lets a struct gain fields. The projection test's filler needs a
case for an integer, for the process id.

**The text listing** prints a line after its table for each session that is held or
undecided, as it does for a review with a note, so today's columns don't move:

```
Session a1b2c3d4: open-elsewhere: pid 4242, a program (sdk-ts) started by Claude, since 14:03
Session e5f6a7b8: open-elsewhere-unknown: the record for process 4243 can't be used; check what it is before ending it
```

**Refusals** carry `open_elsewhere` and `force_overrides`. The second is a boolean
that is absent when a refusal says nothing about force, so no existing refusal
changes. It is true only when the same command with `--force` would go ahead right
then. An example:

```
session a1b2c3d4 is open in another program (pid 4242, sdk-ts, started by Claude).
Quit that program and run this again. --force doesn't override this.
```

A command with no `--force`, such as retask, leaves the last sentence out and says
instead that nothing overrides it. `niwa stop` succeeds on an undecided stopped session, so
its success document, `niwa.stop/v1`, carries `open_elsewhere` too: a program that reads
only standard output learns that niwa couldn't tell.

`niwa watch discard` reports each review as an entry of `niwa.watch.discard/v1`, a kept one
included. An entry carries `open_elsewhere` in two cases. When a held or undecided session
kept the review, it's there with `force_overrides: false`. When discard removed a review
whose folder was there and whose record has no session id, it's there with the state
`unknown`, the cause `niwa-record-unusable`, no `session_id` and no `force_overrides`.
Discard sets that itself, as it prints the warning, without asking the read. The warning on standard error alone wouldn't reach a
program that reads only the document.

The fix for tsukumogami/niwa#1696 words its
refusal without a process id, since the listing can't be trusted for one. This text
replaces it, and its golden file changes with it.

The removal pass builds its refusals in `internal/removalpass`, whose
`RefusalAnswerer` carries only an answer and checks. It gains the hold, so that
`internal/cli` can put the two members in the document. The `--verdict-only` document
gets no new member, which the requirements allow: its reason starts with the reason
word, as other kept units' reasons do in words of their own.

A removal's answer stays in today's words: `held` for a held session,
`could-not-check` for an undecided one, with their exit codes.

### Data Flow

One read goes like this.

1. List `sessions/`. If it's missing, look at `jobs/`. When that is there, readable
   and empty, nothing runs and every answer is `no`. When it has entries or is missing
   too, every answer is `unknown` (`records-missing`): niwa asks only about sessions
   it started or recorded, so Claude Code has run here, and two missing folders more
   likely mean a different `CLAUDE_CONFIG_DIR`. Any other failure, or a folder niwa
   can't work out, is `records-unreadable`. On a system whose processes niwa can't
   read, an empty `jobs/` gives `no` and the rest `unknown` (`system-unsupported`).
   An unreadable `jobs/` is `records-unreadable` even when `sessions/` can be read, since
   any session may then run under an id niwa doesn't know. A missing one isn't.
2. An entry that doesn't end in `.json` is skipped. One that does, with a name that
   isn't a process id, is an unusable record with no process: niwa opens it as in step 3,
   takes the session id if there is one, and goes to step 6. For each `<pid>.json`, ask
   the system about the process. Only a definite "no such
   process" skips the file. Any other failure makes the record unusable.
3. Open the file with the checks `internal/observe/sources` uses today: no symlink,
   a regular file, owned by this user, at most 64 KiB. A file that has gone since
   step 1 is skipped.
4. Compare `procStart`. When it matches, go on. When it doesn't, the file is a
   leftover, and skipped, only if it was last written before the process now holding
   that number started, by more than a second, since a start worked out from Linux's boot
   time is only good to the second. Otherwise the record is unusable, and so is one whose start is
   missing, in an unknown form, or can't be compared.
5. Keep the session id and whether `kind` is `bg`. A `kind` that is missing, empty or
   not a string makes the record unusable. An id that isn't a valid session id counts
   as naming none, and a live process's record that names none is unusable, a `bg` one
   included.
6. Handle an unusable record as Decision 4 says.

`Of` then answers: a live `bg` record for the session gives `no`. Otherwise a
holder gives `yes`, a bad record that could be this session's gives `unknown`, and
the rest is `no`. `ForRemoval` skips the first of these. Both leave out a `claude attach`
for the short id they are given.

**Where each path asks.** "Again" is a new read right before the change. The reap, trim,
destroy, reset, cleanup, retire, watch discard, review discard and worktree sweep rows ask
`ForRemoval`, both times.

| Path | First asks | Asks again |
|---|---|---|
| `niwa sessions`, library | building the rows, once a call | no change to guard |
| reap, pass before a launch, `--verdict-only` | once a pass, before the removal rule and before the trim | last in `actReap`'s `BeginRemoval` callback, beside `lastCheck`; in `trimTree`, after its gate and right before `TrimTreeFunc` |
| destroy, `--workspace`, reset | a step of its own ahead of `RemovalPrelude`, `refuseStillNeeded` and `endResetSessions` | before the first delete |
| cleanup | a step of its own ahead of `RemovalPrelude` | in its `BeginRemoval` callback, and before `claude rm` when there is a job entry |
| retire | before the mark is written | the removal's own reads; a refusal there takes the mark back |
| watch discard | ahead of `RemovalPrelude` and `removeSession` | right before `claude rm`, and right before the instance goes |
| `niwa watch decide` (changed separately) | in `run()`, before it clears an unfinished `decided/` or exports anything, and so before `stop()` | once niwa's worker has exited after `claude stop`, before each round of kills, and once more when no process is left, before anything is copied or recorded |
| `niwa watch open` (changed separately) | with its other checks, under the lock, for a document and for a pull request | right before `watchOpenAttachFunc`, at both calls |
| `niwa watch` pass: a decision its record doesn't have yet (changed separately) | in `pruneStagedDocument`, once the job entry is found gone | right before `removeDocumentLive` |
| `niwa watch` pass: continue a review | `continueReview`'s checks | retask's second read |
| `niwa watch` pass: discards, and the one `niwa watch open` makes | from the pass's read, or a fresh one in `niwa watch open`, at the top of `pruneDecidedDocument`, `discardDecidedDraft` and `discardStagedRecord` | after the gate, before the first change; again before the destroy |
| Sweep of hook-made worktrees | before the idle test | before each removal |
| stop | `stopSessionLocked`, before its short id test and "already stopped" | no launch or delete to guard |
| retask, and all that wake through it | `classify`, which runs again before a stop, and after the stop when the job entry is gone | `finalReread` |
| resume | before the listing's checks | before the launch |
| Grant change | through retask; the notice is `pending` with the reason word | as retask |
| Wake pass | first of the holds, once a pass | retask's second read, and in `preDeliver` after the wait command, before `takeSlot` |
| Watcher | once a pass | through retask |

Some of these need care.

- **`niwa watch discard` waits before it asks again.** The session it stopped can have
  processes that still write. Before each of its two deletes it waits for them, up to ten
  seconds for both together, then asks the removal rule, and last who has the session
  open. A process it can't tie to the session keeps the review without a wait.
  `SettleSession` in `internal/removalpass` is that wait and both questions.
- **Retask, resume and watch discard** keep the calls the fix for
  tsukumogami/niwa#1696 made. `sessionOpenElsewhere` stops reading rows. It returns
  this design's three-way answer in place of its boolean, from a fresh read at each
  call and for both ids, so there is one check and not two. `niwa watch discard` tells it
  that it's removing, and gets `ForRemoval`'s answer. Each caller treats can't
  tell as a refusal. `listJobRow` beside it stays, because the listing still
  shows two rows. Two answers change. A live `bg` process means not held, whatever
  its short id. A live process that isn't `bg` means held, even when its row is the
  only one.
- **Before retask stops a running job** the fix for tsukumogami/niwa#1696 has a second
  test, `runsBesideJob`: when the listing shows another running row beside the job, the
  wake pass and the watcher refuse and don't stop it, and so does every retask when the
  other row comes first. That stays as it is. This design's read answers "not held"
  while the job runs, so it can't take that test's place, and dropping the test would stop a job only to refuse the wake.
- **`niwa watch decide`, `niwa watch open` and the pass's own finish of a decision** are
  changed separately, in tsukumogami/niwa#1713. They act without
  asking today, and keep doing so until then: decide ends every process that uses the
  review's folder or its live store, whoever started it, open attaches to any session
  that has a job entry, a stopped one included, and the pass deletes the live store. All
  three refuse, or leave the store, on held and on can't tell alike. A refusal by decide
  before its stop changes nothing. After its stop, the refusal says that niwa's session was
  stopped, how many processes were ended, and that no decision was recorded. Two things
  need care in decide. A live worker makes the answer "not held" even when another
  program has the session too, so decide waits for the worker to exit before it asks
  again, and refuses if it doesn't. It also ends no process for which `NotOurs` is true.
  If one stays in the folder, decide refuses, names it and records no decision.
  All three ask through `sessionOpenElsewhere`, so once the first phase replaces what that
  function reads, they get this design's answer from the same function. Today it answers
  no for an empty session id. Where niwa hasn't recorded the id, they treat it as can't
  tell.
- **A terminal that outlives decide's stop.** A person may have `claude attach` open on the
  review when decide stops it. Decide follows retask's rule: in the reads after its own stop
  it passes the review's short id, so a terminal that is still closing isn't a holder, and it
  does so only once Check D has shown that such a terminal ends without carrying on the
  conversation. Until then it passes none. A terminal with a record of its own then makes
  decide refuse, though niwa's session is already stopped. The refusal says so, says that no
  decision was recorded, and tells the person to close the terminal and run the same command
  again. If Check D shows that such a terminal ends by itself, this refusal goes away.
  The short id changes only the answer about the session. A terminal with a record that works
  in the review's folder is still one for which `NotOurs` is true, so decide doesn't end it.
  If it stays there, decide refuses and names it.

  The second run works on a stopped session. The refusal leaves the staged record and the
  live store as they were, and decide finds the open question in that store, not in a running
  session. A `claude stop` that fails doesn't end the run, and with no process left it goes
  on to the copy and the decision. If the terminal is still open, its first ask refuses
  before anything changes. A `niwa watch` pass in between keeps the review as long as Claude
  Code has its job entry, which a stop leaves in place.
- **The session-start hook** (`niwa instance from-hook`) isn't in the table. It can start
  over in the folder of a session it already made one for, and delete that folder when a
  step fails. Opening the conversation in another program may be such a start. Asking the
  read wouldn't help there, since the program that is starting is the holder and may not
  have written its record. This design relies on the hook leaving a folder that is
  already there alone, which tsukumogami/niwa#1715 makes it do.
- **The removal passes.** The read taken for the whole pass decides first: a held or
  undecided unit is kept in `takeUnit` before `RemovalPrelude`, which finishes an
  earlier removal's leftovers and so changes things. After that the pass still runs the
  workspace's gate command and several listings, and a holder can appear during any of
  them. So the last read sits in the `BeginRemoval` callback, where a refusal puts the
  marker back and nothing has been deleted. The trim has the same gap around its own
  gate. Cleanup needs the callback too, because it skips `claude rm` when the job
  entry is gone.
- **Destroy and reset.** Force turns `refuseStillNeeded` into a warning, and
  `endResetSessions` stops what the listing calls running, which could be the holder.
  So the check comes before both, and force doesn't skip it.
- **Retire.** It writes the mark and then removes. When any read after the mark is
  written finds a holder or can't tell, retire takes back the mark it wrote and runs
  no on-reap command. A mark left there would let a later reap remove the session once
  it's free, which nobody asked for at that point. This takes a small new function in
  `internal/removal/mark.go`. Under the instance lock it removes the mark this retire
  wrote and that mark's ledger entry, or puts back the mark that was there before
  with its earlier ledger entry, and only if the ledger vouched for it.
  `RemoveMarkWrittenSince` can't do it, because it leaves every mark the ledger vouches
  for. If taking the mark back fails, retire says the mark is still there.
- **`discardStagedRecord`.** It runs for a review whose job entry is gone. It ends the
  review's wait and deletes its mapping even when the instance is kept, which would
  leave niwa with a held session it no longer knows. So a held or undecided review
  leaves it at the top. It asks again after the gate and before
  `withdrawReviewNeeds`. A hold there, or one that `keptByRule` or the read before the
  destroy finds, returns false with the mapping and the staged record in place.
- **`pruneDecidedDocument`** removes a review's live store before it calls
  `discardDecidedDraft`, so it asks before that.
- **The wake pass's last read.** `preDeliver` runs the workspace's wait command after
  retask's second read, so one more read follows that command. It comes before
  `takeSlot` and the claim, so a refusal has neither to undo. The two other hooks that
  clear a review's wait before a turn ask at the same point.
- **The rollback rule** asks unless its caller says that it made the instance in this same
  run. Such an instance has no other session, and asking could keep a failed dispatch's
  folder.
- **`niwa discard`** removes nothing itself. It writes a record that a later reap
  reads, and that reap asks.
- **A record whose folder is already gone** is still asked about before a pass settles it:
  its session can be open, and the folder may only be on a disk that isn't mounted. The
  record goes once nobody has the session open.
- **What doesn't ask, and why.** The cleanup of dispatch leftovers
  (`SelectBackstopTargets`) takes instances no session mapping names. When a staged record
  names one, or one that can't be used may, the pass's read decides as for any other.
  Otherwise there is no session to ask about, and it keeps its own checks. Destroying a workspace that has no
  instance has no session either. When `niwa resume` can't finish restoring a destroyed instance, it removes only
  what it had just restored. `niwa worktree attach` would resume a conversation, but nothing in niwa
  records one for it, so it refuses before it starts.
- **`niwa workspace retry` doesn't ask.** It clones one missing repository into a folder that
  is missing or empty. It stops no session, ends no process, and removes no instance, session
  record or job entry. When the clone or a later step fails, or the run is cancelled, it
  clears that repository's folder, with anything added there meanwhile. A file that turns up
  there before a clone attempt starts is the exception: niwa then leaves the folder as it is.
  Unless only the clone failed, it also takes back what niwa's own steps wrote outside the
  repositories, each file only while it is still what niwa left. What something else added,
  changed or deleted there during the run stays, a setup script's files included, and
  standard error names it, the first twenty paths and a count of the rest. Nothing at all is
  taken back, the clone included, when the only failure is delivering niwa's own plugin or
  its launch plugin list, or saving the instance's record. Asking would cover only a session
  open elsewhere, while an editor or niwa's own session can change a file the same way, so
  the protection is in retry itself (tsukumogami/niwa#1796).
- **The rollbacks of `niwa create`, `niwa init` and `niwa workspace make` don't ask.** Each
  removes only a folder, worktree or branch that its own run made or claimed, before any
  session is recorded there. A file someone adds to that folder meanwhile goes with it, held
  or not. Create leaves a folder it found there, except one that holds only what a create
  that died left while claiming it. Init removes a workspace folder it made. With
  `--bootstrap`, a failure after the configuration is written keeps that folder and removes
  only the instance folder of a failed create, or the worktree and branch it had just made.
  Make works in a folder that was missing or empty when it claimed it, and removes the
  instance folder and what it wrote itself. Anything else someone put beside them stays. The
  pass that `niwa create` runs first is the one before a launch, and that asks.
- **`niwa kept clear`, `niwa wait` and `niwa release` don't ask.** Kept clear removes only
  files that a removal has already moved out of an instance. Wait and release write or clear
  niwa's own records. They end no process and remove none of a session's files. The hold that
  `niwa wait` sets is a session set aside for a person, not this design's. A removal that uses
  a release asks for itself.

In retask the check comes before the test of what the
session is doing, and `--interrupt` doesn't skip it. In the wake pass it comes
before the stopped-on-purpose hold, because that hold ends at any newer turn, and a
person typing in the other program writes one. In the watcher it replaces today's
`duplicate-rows` reason for such a session. For a parent it is a new field on
`ParentFacts`, tested before `Presence`, so a held parent whose job entry was deleted
isn't taken for gone. The reason word is recorded and the wait for a gone parent starts
over.

**Forced removal.** `destroy --force` and `reset --force` take the process listing
that `cleanup` and `reset` already use.

- Held: they refuse. That includes a session niwa's own worker runs while another program
  has it open too, wherever that program works. Neither is ended or stopped. A terminal
  attached to the worker from outside the folder doesn't make a session held.
- Whatever the answer, when niwa can list processes, they refuse when a process working
  in the folder has a live record for which `NotOurs` is true, has none but runs Claude Code
  (`callerplace.RunsClaude`), or has none and can't be read. The last gives
  `could-not-check`, as reset's `claudeProcessIn` does today.
- What belongs to niwa doesn't count. `kind` being `bg` isn't enough, because a person can
  start a background session in that folder too. A process is niwa's own worker when its
  live `bg` record names one of this instance's sessions. Any other `bg` record refuses. A Claude
  Code process with no record that descends from the worker is that worker's too. The
  worker's own parent isn't: it can be process 1, and everything descends from that. If a
  worker's parent is a Claude Code process with no record that works in the folder, force
  refuses and names it. Check D looks for that. One check stays stricter: `claudeProcessIn`, which reset runs after its
  stop, still counts a worker that hasn't exited. A helper registered with `niwa helper`,
  or any other program that isn't Claude Code, doesn't block a forced removal of a session that reads not held. A terminal
  running `claude attach` in the folder does count, even one a person opened through niwa:
  niwa can't tell whose it is. The refusal says to close that terminal and run the
  command again.
- Can't tell: they refuse when `WorkerPID` isn't 0 for any of the instance's sessions,
  wherever that worker works, since a live background record then names the session. The
  refusal says to run `niwa stop` first. They also refuse when any process works in the
  folder, a helper included, or the listing fails. Otherwise they go ahead. Where niwa can't
  see its worker, `WorkerPID` is 0 and only the folder is left to go by. The text below
  covers a worker elsewhere too. For reset this takes the place of `sessionProcess`, which
  would refuse on the very record that made the session undecided.
  Where `sessionProcess` still runs, it leaves out a process `Attached` says yes to, unless
  that process works in the folder.
- Before the first delete of an undecided session, they print this on standard error,
  one block a session, so a JSON document on standard output stays whole:

  ```
  niwa: can't tell whether session e5f6a7b8 is open in another program: the record for
  process 4243 can't be used. Check what that process is before ending it. Nothing
  works in the session's folder, so --force deletes it. A program working somewhere
  else could still have this session open.
  ```

- Not held, and the listing fails: as today. Destroy goes ahead, now with a warning.
  Reset refuses when one of niwa's Claude Code sessions is mapped to the instance.

**Cost.** A trial of these steps over 50 live and 500 ended records took 1.6 ms
median and 27 ms at worst in 200 runs on a Mac. It listed the folder, checked 550
processes and opened 50 files. A pass or command makes one such read for all its
sessions. A reap makes one more for each removal, and a trim or a removal a person asks for at
most two. A `niwa watch` pass makes one for each staged record it looks at, and up to four
for a review it discards. A wake makes at most four more for each attempt, so waking eight sessions
adds 32 reads, or about 50 ms at that median. The package's own benchmark, which also
reads 50 job entries and more about each process, has a median of about 14 ms on a busy
Linux machine. On macOS an unusable record that names
no session adds one `lsof` run over that one process, stopped after two seconds, in
which case niwa can't tell where it works. A removal reads the arguments of each process
whose record makes it a holder, which starts no program. Nothing else in the read runs a program. When
they are changed, `niwa watch open` reads once more before it attaches, and `niwa watch
decide` once more before each round of kills and before it records.

### What the Export Branch Has to Change

tsukumogami/niwa#1653 promises that a held session reads as gone. With this feature
`exists` keeps its meaning, and the hold is told beside it. These change with the
first step: the requirement "Held sessions read as gone" and its criterion,
and `outside_test.go`, which compares a whole row before and after a takeover and must expect `open_elsewhere` to differ.

### Facts Nobody Has Measured

| # | Fact the design rests on | If it's wrong | Check |
|---|---|---|---|
| 1 | Claude Desktop's process writes a record in the same folder | The read can't see Claude Desktop, and this design needs another source | A, a person |
| 2 | That record keeps the stopped session's id as the conversation goes on | The hold is lost after the first turn | A |
| 3 | `procStart` in it matches the process's start | Such a session reads can't tell, because the file is newer than the process (step 4) | A |
| 4 | The process lives while the conversation is out of view | The session reads free while Claude Desktop still lists it | A |
| 5 | The process ends when the program quits | The session stays held until it does | A |
| 6 | A plain terminal's record has `kind: "interactive"` and `entrypoint: "cli"` | It is still held, but called a program | B, a person |
| 7 | Linux records have the same fields, with a start in a form niwa knows | Linux reads can't tell, and keeps folders | B on Linux, a person |
| 8 | A grant change on a held session starts a copy today | Nothing: the change is the same | none needed |
| 9 | `sessions/` exists wherever a background session has run, and an empty `jobs/` stays when the last entry goes | Reads can't tell there, and keeps folders | C, step 4 |
| 10 | Every `.json` file Claude Code keeps in `sessions/` is named `<number>.json` | One file with another name makes every Claude Code session undecided, which stops every cleanup, wake and retask on the machine | A, step 5, and C, step 4 |
| 11 | A `claude attach` process writes no record, or one under its own process id | Force refuses until that terminal is closed | D, a person |
| 12 | A worker's parent process doesn't work in the session's folder, or isn't Claude Code | Force refuses a running session, and names that process | D |
| 13 | A `claude attach` terminal ends when its session is stopped, and doesn't carry on the conversation | Leaving it out after a stop would miss a program that has the session open: retask and `niwa watch decide` keep refusing, and the removals that stop the worker first have to as well | D, a person |
| 14 | A session whose job entry has a different id in `resumeSessionId` runs under that id, and after a second continuation the entry still leads to the id it runs under | niwa asks about an id nobody uses or doesn't know the one in use, and a program that has the session open under that one isn't seen | none written: when a session comes back under a new id, a person compares the id in its running process's record with those two fields, and again after a second continuation |

### Checks by Hand

Each check starts at least one real Claude Code session on your account, and takes
about ten minutes. Repeat Checks A, B and D for a new Claude Code release. You need `jq`, and
Claude Code's folder in its usual place, `~/.claude`. Use
a workspace with nothing in it you'd miss: today's niwa may delete the
session's folder or copy the conversation while another program has it. In Checks A and
B, run only the niwa commands listed.

**Check A: Claude Desktop, on a Mac**

Step 7 quits Claude Desktop, which ends anything else running in it. Finish or pause that
work first. If you stop before the end, quit Claude Desktop before you do step 8, so that
nothing has the session open when its folder is deleted.

1. Open Terminal, go to the workspace's root folder, and run
   `niwa dispatch "Reply with the word hello, then stop." --name hold-check --detach`.
2. Wait a minute, then run this. It prints the full session id, the instance name
   and the instance folder. Copy all three. If it prints more than three lines, an older
   run is still there: stop and destroy it by the values printed, then run the line again.

   ```
   niwa sessions --json | jq -r '.sessions[].session | select((.session_name // "") | test("hold.check")) | .session_id, .instance_name, .instance_path'
   ```

   Then run `niwa stop <session id>`. It must say the session is stopped.
3. Open Claude Desktop and find that conversation among its Claude Code sessions.
   Open it. If it isn't there, write that down and go to step 8: the check has no result.
4. In Terminal, run the lines below with the id in place of `ID`. The first prints
   file names only. Use the file it names in place of `FILE`, and the number in that
   name in place of `PID`.

   ```
   grep -l "ID" ~/.claude/sessions/*.json
   jq '{sessionId, kind, entrypoint, procStart}' FILE
   TZ=UTC ps -o lstart= -p PID
   ```

   **Pass:** one file is named, `kind` is there and isn't `bg`, and the time from
   `ps` equals `procStart`. **Fail:** no file is named, `kind` is missing, or the
   times differ. Report any of these at once, with which it was.
5. In Claude Desktop, type `Say hello again` and wait for the reply. Run all three
   lines again. **Pass:** a file still names the id, and `ps` prints a time for the
   number in its name. If that is a new file, use it from here on. Then run this, which
   prints only the names that aren't a number and `.json`:

   ```
   ls ~/.claude/sessions | grep -Ev '^[0-9]+\.json$'
   ```

   **Pass:** it prints nothing that ends in `.json`. **Fail:** it does. Report the name at
   once: niwa would stop cleaning up and waking every session.
6. Click another conversation and wait three minutes. Run the `ps` line again.
   **Pass:** it still prints a time. If it prints nothing, write down that the
   process ends when the conversation is out of view.
7. If step 6 printed nothing, click the conversation again and repeat step 4 to get
   the new `FILE` and `PID`. Then quit Claude Desktop with Command-Q, wait ten seconds
   and run the `ps` line. **Pass:** it printed a time before you quit and prints
   nothing now.
8. With Claude Desktop quit, run `niwa destroy <instance name>` with the name from step 2,
   from the workspace's root folder.

**Check B: a plain terminal, on a Mac and on Linux**

1. Do steps 1 and 2 of Check A.
2. Open a second terminal, go to the instance folder step 2 of Check A printed, and run
   `claude --resume <session id>`, with the full id from step 2. Leave it open.
3. In the first terminal, do step 4 of Check A. On Linux, also run
   `awk '{print $22}' /proc/PID/stat`. **Pass:** `kind` is `interactive`,
   `entrypoint` is `cli`, and `procStart` equals the time from `ps` or, on Linux, the
   number from `awk`. Write down which. Then run the `ls` line with `grep` from step 5 of
   Check A. **Pass:** it prints nothing that ends in `.json`.
4. Type `/exit` in the second terminal, wait ten seconds and run the `ps` line.
   **Pass:** it prints nothing.
5. Run `niwa destroy <instance name>` from the workspace's root folder. If you stop
   early, type `/exit` in the second terminal first.

**Check C: the finished first step, on a Mac.** On a Mac or account that has never run
Claude Code, if there is one. Step 4 quits Claude Desktop, so finish or pause other work in
it first. If you stop early, quit Claude Desktop, then run `niwa destroy <instance name>`
for each instance left. Do steps 1 to 3 of Check A with the new niwa, then:

1. Run `niwa sessions`. **Pass:** below the table, a line starts
   `Session <first eight characters of the session id>: open-elsewhere:`.
2. Run `niwa retask <session id> "Say hi"`. **Pass:** it refuses and names a pid.
3. Dispatch and stop a second session, `hold-twin`, as in steps 1 and 2 of Check A, with
   `hold.twin` in the `jq` line.
   Delete both sessions' job entries with `claude rm <short id>`, so that niwa would
   normally remove both folders, and run `niwa reap`. **Pass:** the folder of
   `hold-twin` is gone, that of `hold-check` is still there, and the line that says
   it was kept has `open-elsewhere` in it. If `hold-twin`'s folder is still there,
   or `claude rm` refused for `hold-check`, this step proved nothing.
   The short id is the first eight characters of the session id.
4. Quit Claude Desktop, wait ten seconds, and run `niwa sessions`. **Pass:** the line
   from step 1 is gone. Then run `ls -d ~/.claude/sessions ~/.claude/jobs`.
   **Pass:** both are listed. Run the `ls` line with `grep` from step 5 of Check A again.
   **Pass:** it prints nothing that ends in `.json`.
5. Run `niwa reap`. **Pass:** the folder of `hold-check` is gone. If step 3 proved
   nothing, run `niwa destroy <instance name>` for each instance that is left instead.

**Check D: the finished second step, on a Mac and on Linux**

1. Do step 1 of Check A with the name `hold-live`, and the first part of step 2 with
   `hold.live` in the `jq` line. Don't stop the session.
2. Open a second terminal, stay in your home folder, and run `claude attach <short id>`.
   The short id is the first eight characters of the session id. Leave it open. It must
   show the conversation. If it doesn't, the check has no result; go to step 4.
3. In the first terminal, run the lines below with the full session id in place of `ID`,
   and the file the first one names in place of `FILE`.

   ```
   grep -l "ID" ~/.claude/sessions/*.json
   jq '{sessionId, kind, entrypoint}' FILE
   ```

   Do the second line for each file, if there are several. **Pass:** one of them has the
   `kind` `bg`. If none has, write down what you saw and go to step 4: the check has no
   result. Write down any other file's `kind` too, since the attached terminal may have a
   record of its own, and go on.

   `--force` skips niwa's checks for unsaved work. It deletes the instance's folder with
   any change in it that isn't committed and pushed, so check that the name is the one from
   step 1. Then run `niwa destroy --force <instance name>` from the workspace's root folder.
   **Pass:** the instance folder is gone. **Fail:** it refuses. Report the process it names.
4. Close the second terminal. Run `claude stop <short id>` and then `claude rm <short id>`.
   If step 3 refused, or you didn't reach it, run `niwa destroy <instance name>` too.
5. Repeat steps 1 and 2 with the name `hold-attach`, and `hold.attach` in the `jq` line.
   Leave the second terminal open and, in the first, run `niwa stop <session id>`. It must
   say the session is stopped. Wait ten seconds, look at the second terminal without typing
   in it, and run the `grep` line from step 3 with this session's id. For each file it
   names, run `ps -p PID` with the number in the file's name. **Pass:** the second terminal
   is back at its shell prompt, and no such process is there. A file alone doesn't matter,
   since an ended process can leave one. **Fail:** the terminal still shows the conversation,
   or a process is there. Report which, with the `kind` in that file.
6. Close the second terminal and run `niwa destroy <instance name>` with this session's
   instance name.

## Implementation Approach

The order puts protection from loss first. Each phase leaves niwa consistent: a path
not yet changed behaves as it does today.

### Phase 1: a held session survives what niwa does by itself, and the listing shows it

The read, the listing and library members, the notice of a grant change (which goes
through retask), and every path nobody asks for: the pass before a launch and
`niwa reap`, the trim, the hook-made worktree sweep, the `niwa watch` pass, the wake
pass and the watcher. Retask is here too, because the wake pass, the watcher and the
watch pass all wake through it. Resume and `niwa watch discard` come with it, because
they share its function, and leaving them on the listing would keep two reads.

Deliverables:

- `internal/sessionhold` and its holder stand-in, which come first and are wired to
  nothing; then `internal/procinfo`, before the watcher imports the read, and the rest of
  the stand-ins
- `internal/clidoc`, `internal/sessionlist`, `sessions.go`
- `open_elsewhere.go`, `retask.go`, `resume.go`, `watch_discard.go`,
  `authority_change.go` and the unasked paths in `internal/cli`
- `internal/removalpass`, `internal/removal`, `internal/observe`
- a new guide, `docs/guides/held-sessions.md`

Between this phase and the next, `niwa retire` on a held session keeps the folder,
because the removal it starts now asks, but it leaves its mark and runs the workspace's on-reap
command, as it does today when anything else keeps a retired session. The first cleanup
after release then removes the session, unless its conversation had a turn after the mark,
which cancels the mark. Someone asked for that removal, so nobody loses a folder they
hadn't given up. The guide says so until Phase 2 takes the mark back.

`niwa watch decide`, `niwa watch open` and the pass's finish of a decision are in no
phase. They are changed separately.

### Phase 2: removals a person asks for

Destroy, `--workspace`, reset, cleanup and retire, with the rule for force. It depends
on Phase 1's read and refusal members.

Deliverables:

- the removal commands in `internal/cli`, and the parts they share in
  `internal/removalpass`

### Phase 3: stop

`niwa stop` no longer says a held session is already stopped. It depends on Phase 1
and not on Phase 2.

Deliverables:

- `internal/cli/stop.go`

### What Waits for Other Work

**tsukumogami/niwa#1653.** Every phase edits files that it moves or changes, so the
wiring in each waits for it to merge.

- Phase 1: `internal/sessionlist/rows.go`, `sessions.go`, `sessions_test.go`,
  `outside_test.go` and `source_test.go`, which exist only there; `pass.go`,
  `pass_act.go`, `pass_trim.go`, `removal_facts.go`, `destroy_preflight.go` and
  `resumed_session.go` in `internal/removalpass`; and its edits to the wake, watch,
  retask, resume, sweep and grant files in `internal/cli`.
- Phase 2: its edits to the destroy, reset, cleanup and retire files.
- Phase 3: its edits to `stop.go`.

What can go to main first is the read itself: `internal/sessionhold`, the two errors and
the comparison it needs from `internal/callerplace`, and the test stand-in for a holder.
Nobody would notice it there, so it isn't a phase of its own. The move to
`internal/procinfo` comes with the wiring.

**tsukumogami/niwa#1696.** Its fix is on main. Phase 1 replaces what feeds its function, and
starts from a branch that has it.

**tsukumogami/niwa#1713.** Its paths ask through the same function. No phase waits
for it. If it merges first, Phase 1 also gives its calls the third answer, can't tell, and
adds the `NotOurs` test to decide's kills. Until then decide has only its repeated asks.
What decide does about an attached terminal that outlives the worker it stopped is under
"Where each path asks", at "A terminal that outlives decide's stop".

**tsukumogami/niwa#1715.** No phase waits for it. Until it merges, starting a hook-made
session again can still cost it its folder.

**tsukumogami/niwa#740.** The bring-back's `Config.Holder` waits for that to be built,
and is that work's to wire.

## Security Considerations

**The records are another program's files.** Any process of the same user can write
one, so the read trusts them for one thing only: whether to hold back. A forged
record can make niwa keep a folder or refuse a wake. It can't make niwa delete,
start or stop anything, since a record never turns another check's "keep" into a
"remove". niwa's gate already refuses a dispatched worker's writes to that folder. A
process that wanted a session removed would have to delete the holder's
record, change it, or stand in for a `claude attach`, and a process with those rights can
delete the folder itself. A forged live `bg` record doesn't free a session for removal. It
can make other commands take the session for running. On this point niwa is no weaker than it is today.

**Reading them safely.** Each file is opened without following a symlink or blocking
on a pipe, must be a regular file owned by the user, and is read up to 64 KiB. Job entries are read the same
way, up to the 1 MiB `internal/jobstate` allows, for their two session ids only. The
name of a process's record is a number followed by `.json`; any other `.json` entry
is unusable and makes sessions undecided, never free. A folder stuffed with files costs one
process lookup for each.

**What is shown.** Records and command lines can hold private text. The read decodes
four fields (session id, kind, entry point, process start) and drops the rest. Where a
process works comes from the system, never from the record. niwa prints the process id, kind, entry point, start time and the starting
program's name, never arguments or a path. The entry point is shown only when it is
at most 64 letters, digits, dots and dashes. The program's name is the system's own
short name for it, left out when that process started after the holder. It goes through niwa's
existing scrubbing and is cut to 64 characters, so neither can carry terminal escape
sequences. A damaged job entry's folder name goes through the same scrubbing.

**Reused process ids.** A new process that got an old number isn't taken for a holder,
because the start times differ. That test could itself hide a live holder, for example
when a clock was changed, so a file written after the process started is never
skipped. One case is left, on Linux only: a record that gives its start as a date, by a
process that was running when the clock was set forward, can look like a leftover. A
record that gives the kernel's own number can't. Check B's step 3 writes down which one
Claude Code uses there.

**Ways a held session can still read as not held.** These stay, and the guide lists
them.

- niwa's own worker runs the session while another program has it open. `niwa sessions`
  then says `no`. Removals still see the program and refuse.
- niwa runs with another `CLAUDE_CONFIG_DIR` than the holder, and that folder has
  records of its own.
- niwa died after it launched a document's session and before it saved `Launched`, and the
  session's job entry was deleted since. The record then reads as one whose session never
  started.
- A review's record has no session id, its job entry was deleted, and a person runs
  `niwa watch discard` on it. The command says that it can't tell before it removes anything.
- niwa or the holder runs in a container with its own process numbers, or the holder
  is on another machine.
- A damaged record names no session, its process works in one instance, and the
  conversation it has open belongs to another. The requirements chose this over
  blocking every session.
- The session runs under a second id and its job entry was deleted, so niwa no longer
  knows that id.
- A Claude Code release writes its records somewhere else, or without `.json`, and leaves
  the old folder behind. niwa finds nothing wrong in it. The hand checks are repeated for
  a new release to catch this.
- On Linux, the clock moved forward after the record was last written, and the record
  holds a time and not a number.

In each of them the removal passes and a forced removal still keep the folder when the
holder works inside it and niwa can list the holder's process. It can't list one on
another machine, or one outside the container niwa runs in. A forced destroy of a
session that reads not held also goes ahead, with a warning, when niwa can't list
processes at all.

**Time between check and act.** A holder can't be seen until it has started and
written its record, and one can appear after the last read. The last read narrows
the gap to that start-up time plus a few milliseconds. Claude Code offers no lock to
take, so this risk stays. While a removal runs, the instance lock keeps other niwa
commands away but not another program.

**Force when niwa can't tell.** A holder that works outside the folder isn't found by
the process listing, so a forced removal of an undecided session can delete a folder
that holder needs. That risk is accepted for a command a person forces. The command
says so before it deletes, and the guide explains it.

**Being locked out.** A stuck or forged record can keep a session's folder for as long
as its process lives. One unusable record can do more than that. When it names no session,
and its process works in no instance, can't be placed, or doesn't exist, every cleanup,
wake and retask stops for every Claude Code session on the machine, in every workspace. That
lasts until the process ends or the file is moved away. Any process of the same user can
cause it. It's accepted because the other reading is a guess that deletes work, and
because `niwa sessions` shows the same cause on every row. The refusal names the
process, for held and for a process's record that can't be used, so a person can end it.
For a file with another name it says what to move. One job entry that gives no session id
does the same to every session, until a person moves it away, and the refusal names its
folder. A record that can't be used may carry the number
of a process that has nothing to do with Claude Code, so the text says to check what
it is first, unless niwa can see that it runs Claude Code. For destroy and reset, force is another way past
can't tell.

The design downloads nothing, adds no dependency, opens no network connection and
needs no new permission.

## Consequences

### Positive

- One rule replaces answers that depended on the order of two rows.
- From the first phase on, a launch can't delete a held session's folder, wherever
  the holder works, and a wake can't copy its conversation.
- Programs built on the library can show the hold and offer the right button without
  parsing text.
- The bring-back gets the read it was waiting for.

### Negative

- niwa depends on more of a file format Claude Code doesn't document. If `kind`
  disappears, every live session reads can't tell: niwa stops cleaning up and waking
  those sessions, and retask refuses them.
- A test or machine that has `jobs/` with entries and no `sessions/` now reads can't
  tell, and so does one with neither. niwa's own test stand-ins must create both.
- `niwa destroy --force` refuses in cases where it used to go ahead.
- A holder that moves to another conversation frees the first one, though its folder
  stays protected while the program works in it.
- `internal/callerplace` loses code that other branches may be editing.

### Mitigations

- The cause word tells a person, and a bug report, that the format changed. The
  checks by hand are repeatable for a new Claude Code release.
- The moved process code keeps its names in `callerplace`, so a branch that calls it
  still builds.
- The refusal says what to do instead of force, and a program reads whether force
  helps.
