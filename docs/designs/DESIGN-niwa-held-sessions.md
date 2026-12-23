---
schema: design/v1
status: Draft
problem: |
  A stopped niwa session can be open in another program that hosts Claude Code,
  or in a plain terminal, and no niwa command or pass looks for that. Claude
  Code then lists the session twice, and niwa's code takes whichever row it
  meets first or last, so the same situation can keep a folder, delete it or
  start a second copy of the conversation. niwa needs one read that answers
  not held, held or can't tell, cheap enough for a listing that is called all
  day, and used by every command and pass.
upstream: docs/prds/PRD-niwa-held-sessions.md
user_visible_surface: true
decision_provenance: inline-resolved
---

# DESIGN: Held Sessions

## Status

Draft

## Context and Problem Statement

niwa decides what a session is doing from `claude agents --json --all`. For a
session another program has open, that listing has two rows with the same session
id: the background job, with no process, and the holder, with one. niwa has no
rule for this, and its code differs by path:

- `findSessionRow` (`internal/cli/retask.go`), which retask, cleanup and the wake
  pass go through, takes the first row. With the job's row first it sees an
  ordinary stopped session and wakes it, and Claude Code starts a copy. This was
  measured on 2026-12-21.
- `runningSessionsIn` (`internal/cli/destroy_session.go`), behind reap, retire and
  destroy, lets the last row win.
- `niwa watch discard` takes the first row, and would run `claude rm`.
- `niwa sessions` never runs `claude`, so it sees neither.
- The process check in the removal rule keeps an instance that any process works
  in. It says nothing about a holder working elsewhere, and `destroy --force`
  skips it.

Claude Code also writes one small file for each of its processes,
`<config folder>/sessions/<pid>.json`. On macOS a holder's file had the session's
id, `kind: "interactive"`, no job id, and an `entrypoint` of `sdk-ts` or
`sdk-cli`. A niwa background session's had `kind: "bg"`, `entrypoint: "cli"` and
a job id. niwa already reads these files one process at a time, in
`internal/callerplace` (who is calling), `internal/cli/reset_check.go` (is a
session's process left) and `internal/observe/sources` (what is it waiting for).
None looks through the folder for a session.

The code this touches is moving. The branch for tsukumogami/niwa#1653 has moved
the session listing to `internal/sessionlist` and exports it with a compatibility
promise. Its next step moves the removal pass to `internal/removalpass`. Its
documents say that a held session reads as gone, and a test there compares a whole
row before and after a takeover.

## Decision Drivers

- **A failed read is never "not held".** The cost of a wrong "not held" is deleted
  work or a second conversation. (R4)
- **One answer everywhere.** Every command and pass uses the same read. (R1)
- **Cheap.** One read a command, under 50 ms with 50 live sessions and 500 old
  records, and no program run for `niwa sessions` unless a live record is damaged.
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
isn't `bg`, and no live `bg` record names it too. It takes no `claude` call, it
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

It sits beside `internal/jobstate` and imports only the standard library,
`internal/scrub` and a new `internal/procinfo`. `internal/procinfo` receives
`ReadProc`, `ProcInfo` and the start-time comparison, which move out of
`internal/callerplace` unchanged. `callerplace` keeps its exported names as
aliases, so its callers don't change. Both packages join the library list in
`source_test.go`, and neither reaches a package `internal/observe` is barred from.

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
process that has ended is never opened.

#### Alternatives Considered

- **Every session is undecided.** Simple and safe, but one damaged file would stop
  every cleanup and wake on the machine when the process is plainly in one
  instance.
- **Skip it and warn.** That is a failed read turned into "not held".
- **Every session only when its process works in an instance, none otherwise.** A
  holder can work anywhere, so this would miss one.

### Decision 5: What force does to a process niwa didn't start

Resolved inline.

This one also goes to niwa's owner as a question, with the choice below as the
recommendation.

#### Chosen: never end it; tell the person to quit the program

`--force` doesn't get past a hold. For can't tell it does, when niwa can list the
machine's processes and none works in the folder.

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
- **What unreadable looks like.** The four causes under Key Interfaces. No caller
  can take one for "not held": the zero value of the answer is can't tell.
- **Whether the two existing checks fold in.** No. The attached-terminal check is
  about a running background session, where closing niwa's worker would close
  someone's terminal. This read calls that session not held. The prompt-owner
  check reads which plugin hook owns a dialog and never looks at a process. A
  bring-back that stops a stalled, running session needs both this read and the
  attached-terminal check.
- **Cost.** One read a pass for all candidates, then one before each change.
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

- **`internal/procinfo`** (moved code): one process's start, parent and name, and
  whether a record's `procStart` matches.
- **`internal/sessionhold`** (new): the read and the answer.
- **`internal/clidoc`**: the `OpenElsewhere` type, the two reason words, and
  `force_overrides` on `Refusal` and `Blocker`.
- **`internal/sessionlist`** and the exported `Session`: the listing's member and
  the library's fields.
- **`internal/removal`**: one new fact on `Unit`, read by `checkLiveness` and by the
  trim.
- **`internal/testutil`**: a holder stand-in, a process that writes its own record
  with a given session, kind and entry point and works in a given folder.
  `claudestub` learns to list a second row, in either order.

### Key Interfaces

```go
package sessionhold

type State string // "yes", "no", "unknown"; the zero Answer reads as unknown

type Answer struct {
    State  State
    Reason string  // open-elsewhere, open-elsewhere-unknown, or empty
    Cause  string  // why a read failed, for unknown
    Source string  // "process"
    Holder *Holder // for yes
}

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
}

func Read(c Config) *Snapshot
func (s *Snapshot) Of(ids []string, instance string) Answer
```

`ids` is the session's mapped id and, when it differs, the id it runs under now.
`Kind` is `terminal` for the entry point `cli` and `program` for any other. It is
left out when the record has none. `WorkingDir` is called only for a bad record
that names no session.

**The JSON member**, the same on a listing row and on a refusal:

```json
"open_elsewhere": {
  "state": "yes",
  "reason": "open-elsewhere",
  "source": "process",
  "holder": {
    "pid": 4242, "kind": "program", "entrypoint": "sdk-ts",
    "since": "2026-12-21T14:03:11Z", "program": "Claude"
  }
}
```

`cause` appears with `unknown` and is one of `records-missing`,
`records-unreadable`, `record-unusable` and `system-unsupported`. The guide says
from the start that `source`, `cause` and the holder's `kind` can gain values, and
that a reader decides on `state` alone. A later source adds `"source":
"registered"`. A `yes` from any source wins, then `unknown`, then `no`.

**The library** gains `OpenElsewhere`, `OpenElsewhereReason`,
`OpenElsewhereCause`, `OpenElsewhereSource` and `OpenElsewhereHolder` on `Session`.
Its rule already lets a struct gain fields. The projection test's filler needs a
case for an integer, for the process id.

**The text listing** prints a line after its table for each session that is held or
undecided, as it does for a review with a note, so today's columns don't move:

```
Session a1b2c3d4: open-elsewhere: pid 4242, a program (sdk-ts) started by Claude, since 14:03
Session e5f6a7b8: open-elsewhere-unknown: a Claude Code process record can't be used
```

**Refusals** carry `open_elsewhere` and `force_overrides`. The second is a boolean
that is absent when a refusal says nothing about force, so no existing refusal
changes. It is true only when the same command with `--force` would go ahead right
then. An example:

```
session a1b2c3d4 is open in another program (pid 4242, sdk-ts, started by Claude).
Quit that program and run this again. --force doesn't override this.
```

A removal's answer stays in today's words: `held` for a held session,
`could-not-check` for an undecided one, with their exit codes.

### Data Flow

One read goes like this.

1. List `sessions/`. If it's missing and `jobs/` is missing or empty, nothing runs
   and every answer is `no`. If it's missing and `jobs/` has entries, every answer
   is `unknown` (`records-missing`). Any other failure is `records-unreadable`.
2. For each `<pid>.json`, ask the system about the process. No such process, or
   another user's: skip the file.
3. Open the file with the checks `internal/observe/sources` uses today: no symlink,
   a regular file, owned by this user, at most 64 KiB. A file that has gone since
   step 1 is skipped.
4. Compare `procStart`. A start in a known form that doesn't match is a leftover:
   skip it. A missing or unknown form makes the record unusable.
5. Keep the session id and whether `kind` is `bg`. A missing `kind` makes the
   record unusable.
6. Handle an unusable record as Decision 4 says.

`Of` then answers: a live `bg` record for the session gives `no`. Otherwise a
holder gives `yes`, a bad record that could be this session's gives `unknown`, and
the rest is `no`.

**Where each path asks.** "Again" is a new read right before the change.

| Path | First asks | Asks again |
|---|---|---|
| `niwa sessions`, library | building the rows, once a call | no change to guard |
| reap, pass before a launch, `--verdict-only` | once a pass; `checkLiveness` and the trim read it from `Unit` | `takeUnit`, before the first step that changes anything |
| destroy, `--workspace`, reset | `instanceSessions` (`destroy_preflight.go`) | before the first delete |
| cleanup | `cleanupReadEntry` | before `claude rm` |
| retire | before the mark is written | the removal's own second read |
| watch discard | before `removeSession` | before the delete |
| `niwa watch` pass: continue, discard of a decided draft | `continueReview`'s checks; `discardDecidedDraft` | retask's second read; before the destroy |
| Sweep of hook-made worktrees | before the idle test | before each removal |
| stop | after the listing, before "already stopped" | no launch or delete to guard |
| retask, and all that wake through it | `classify` | `finalReread` |
| resume | before the listing's checks | before the launch |
| Grant change | through retask; the notice is `pending` with the reason word | as retask |
| Wake pass | first of the holds, once a pass | retask's second read |
| Watcher | once a pass | through retask |

Three of these need care. In retask the check comes before the test of what the
session is doing, and `--interrupt` doesn't skip it. In the wake pass it comes
before the stopped-on-purpose hold, because that hold ends at any newer turn, and a
person typing in the other program writes one. In the watcher it replaces today's
`duplicate-rows` reason for such a session, and a parent that is held or undecided
is recorded with the reason word instead of `parent-live`.

**Forced removal.** `destroy --force` and `reset --force` take the process listing
that `cleanup` and `reset` already use. They refuse a held session, and refuse when
a process working in the folder has a live record that isn't `bg`. For an undecided
session they also refuse when any process works there or the listing fails.

**Cost.** A trial of these steps over 50 live and 500 ended records took 1.6 ms
median and 27 ms at worst in 200 runs on a Mac. It listed the folder, checked 550
processes and opened 50 files. A command makes one such read, and one more for each
session it changes. On macOS an unusable record that names no session adds one
`lsof` run over that one process, stopped after two seconds, in which case niwa can't
tell where it works. Nothing else in the read runs a program.

### What the Export Branch Has to Change

tsukumogami/niwa#1653 promises that a held session reads as gone. With this feature
`exists` keeps its meaning, and the hold is told beside it. These change with the
first step: the requirement "Held sessions read as gone" and its criterion, the
library guide's statement on takeovers, and `outside_test.go`, which compares a
whole row before and after a takeover and must expect `open_elsewhere` to differ.

### Facts Nobody Has Measured

| # | Fact the design rests on | If it's wrong | Check |
|---|---|---|---|
| 1 | Claude Desktop's process writes a record in the same folder | The read can't see Claude Desktop, and this design needs another source | A, a person |
| 2 | That record keeps the stopped session's id as the conversation goes on | The hold is lost after the first turn | A |
| 3 | `procStart` in it matches the process's start | Every such session reads can't tell | A |
| 4 | The process lives while the conversation is out of view | The session reads free while Claude Desktop still lists it | A |
| 5 | The process ends when the program quits | The session stays held until it does | A |
| 6 | A plain terminal's record has `kind: "interactive"` and `entrypoint: "cli"` | It is still held, but called a program | B, a person |
| 7 | Linux records have the same fields | Linux reads can't tell, and keeps folders | B on Linux, a person |
| 8 | A grant change on a held session starts a copy today | Nothing: the change is the same | none needed |
| 9 | `sessions/` exists wherever a background session has run | Reads can't tell there | B, last step |

### Checks by Hand

Both checks start a real Claude Code session on your account, and take about ten
minutes. Use a workspace with nothing in it you'd miss: today's niwa may delete the
session's folder or copy the conversation while another program has it. Until step 7
is done, run no other niwa command there.

**Check A: Claude Desktop, on a Mac**

1. Open Terminal, go to the workspace's root folder, and run
   `niwa dispatch "Reply with the word hello, then stop." --name hold-check --detach`.
2. Wait a minute. Run `niwa sessions` and copy the session id beside `hold-check`.
   Then run `niwa stop <that id>`. It must say the session is stopped.
3. Open Claude Desktop and find that conversation among its Claude Code sessions.
   Open it. If it isn't there, write that down and stop: the check has no result.
4. In Terminal, run the lines below with the id in place of `ID`. The first prints
   file names only. Use the file it names in place of `FILE`, and the number in that
   name in place of `PID`.

   ```
   grep -l "ID" ~/.claude/sessions/*.json
   jq '{sessionId, kind, entrypoint, procStart}' FILE
   TZ=UTC ps -o lstart= -p PID
   ```

   **Pass:** one file is named, `kind` is there and isn't `bg`, and the time from
   `ps` equals `procStart`. **Fail:** no file is named. Report that at once.
5. In Claude Desktop, type `Say hello again` and wait for the reply. Run the `jq`
   line again. **Pass:** `sessionId` hasn't changed.
6. Click another conversation and wait three minutes. Run the `ps` line again.
   **Pass:** it still prints a time. If it prints nothing, write down that the
   process ends when the conversation is out of view.
7. Quit Claude Desktop with Command-Q and wait ten seconds. Run the `ps` line.
   **Pass:** it prints nothing.
8. Run `niwa destroy` on the instance `niwa sessions` names for `hold-check`.

**Check B: a plain terminal, on a Mac and on Linux**

1. Do steps 1 and 2 of Check A.
2. Open a second terminal, go to the session's instance folder, and run
   `claude --resume <that id>`. Leave it open.
3. In the first terminal, do step 4 of Check A. On Linux, skip its `ps` line and run
   `awk '{print $22}' /proc/PID/stat`. **Pass:** `kind` is `interactive`,
   `entrypoint` is `cli`, and the start matches, as a time or as that number.
4. Type `/exit` in the second terminal. **Pass:** `ls ~/.claude/sessions` still
   works, even when it lists nothing.
5. Do step 8 of Check A.

**Check C: the finished first step, on a Mac.** Do steps 1 to 3 of Check A with the
new niwa, then:

1. Run `niwa sessions`. **Pass:** `hold-check` has a line starting `open-elsewhere`.
2. Run `niwa retask <that id> "Say hi"`. **Pass:** it refuses and names a pid.
3. Dispatch and stop a second session, `hold-twin`, as in steps 1 and 2 of Check A.
   Delete both sessions' job entries with `claude rm <short id>`, so that niwa would
   normally remove both folders, and run `niwa reap`. **Pass:** the folder of
   `hold-twin` is gone, that of `hold-check` is still there, and the line that says
   it was kept has `open-elsewhere` in it. If `hold-twin`'s folder is still there,
   or `claude rm` refused for `hold-check`, this step proved nothing.
4. Quit Claude Desktop, wait ten seconds, and run `niwa sessions`. **Pass:** the
   `open-elsewhere` line is gone.

## Implementation Approach

The order puts protection from loss first. Each phase leaves niwa consistent: a path
not yet changed behaves as it does today.

### Phase 1: a held session survives what niwa does by itself, and the listing shows it

The read, the listing and library members, and every path nobody asks for: the pass
before a launch and `niwa reap`, the trim, the hook-made worktree sweep, the
`niwa watch` pass, the wake pass and the watcher. Retask is here too, because the
wake pass, the watcher and the watch pass all wake through it.

Deliverables:

- `internal/procinfo`, `internal/sessionhold`, the test stand-ins
- `internal/clidoc`, `internal/sessionlist`, `sessions.go`
- the unasked paths and retask in `internal/cli`, and `internal/removal`,
  `internal/observe`
- a new guide, `docs/guides/held-sessions.md`

### Phase 2: removals a person asks for

Destroy, `--workspace`, reset, cleanup, retire and watch discard, with the rule for
force. It depends on Phase 1's read and refusal members.

Deliverables:

- the removal commands in `internal/cli`, or in `internal/removalpass` once that
  branch's second step has landed

### Phase 3: stop, resume and grant changes

The remaining answers a person gets. It depends on Phase 1 and not on Phase 2.

Deliverables:

- `internal/cli/stop.go`, `resume.go`, `authority_change.go`

### What Waits for the Export Branch

Every phase edits files that tsukumogami/niwa#1653 moves or changes, so each waits
for it to merge. Phase 1 is tied by `internal/sessionlist/rows.go`, `sessions.go`,
`sessions_test.go` and `outside_test.go`, which exist only there, and by its edits to
`pass.go`, `pass_act.go`, `reap.go` and `retask.go`. If it is slow to merge, Phase 1
without the listing can go to main first, since nothing in the read depends on the
branch. The bring-back's `Config.Holder` waits for tsukumogami/niwa#740 to be built,
and is that work's to wire.

## Security Considerations

**The records are another program's files.** Any process of the same user can write
one, so the read trusts them for one thing only: whether to hold back. A forged
record can make niwa keep a folder or refuse a wake. It can't make niwa delete,
start or stop anything, since a record never turns another check's "keep" into a
"remove". A process that wanted a session removed would have to delete the holder's
record or write a live `bg` one, and a process with those rights can delete the
folder itself. On this point niwa is no weaker than it is today.

**Reading them safely.** Each file is opened without following a symlink or blocking
on a pipe, must be a regular file owned by the user, and is read up to 64 KiB. The
name must be a number followed by `.json`. A folder stuffed with files costs one
process lookup for each.

**What is shown.** Records and command lines can hold private text. The read decodes
five fields (session id, kind, entry point, process start, working folder) and drops
the rest. niwa prints the process id, kind, entry point, start time and the starting
program's name, never arguments or a path. The entry point is shown only when it is
at most 64 letters, digits, dots and dashes. The program's name goes through niwa's
existing scrubbing and is cut to 64 characters, so neither can carry terminal escape
sequences.

**Reused process ids.** The start time in the record is compared with the process's,
so a new process that got an old number isn't taken for a holder.

**Time between check and act.** A holder can appear after the last read and before
the change. The second read cuts the gap to milliseconds and doesn't close it.
Claude Code offers no lock to take, so this risk stays. While a removal runs, the
instance lock keeps other niwa commands away but not another program.

**Being locked out.** A stuck or forged record can keep a session's folder for as
long as its process lives. The refusal names the process, so a person can end it.
For can't tell, force is the way past.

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
  tell. niwa's own test stand-ins must create both.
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
