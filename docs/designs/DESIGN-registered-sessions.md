---
schema: design/v1
status: Planned
problem: |
  niwa protects a session another program runs only while a process has it open.
  Once the program closes, a removal pass may delete the session's folder and
  `niwa resume` may start the conversation a second time. Programs that keep their
  users' conversations in niwa instances need a hold that outlives their process,
  that released niwa honors too, and that a person can find and end.
decision: |
  The marker file released niwa already honors, `.niwa/dispatch-retain`, becomes the
  whole record of a registration: a sentence for people, then the program, its copy,
  the session and the time. It's written in one step before the records a dispatched
  session has. A registered session answers held, with the
  source `registered`, until `niwa sessions unregister` clears the hold. The same call
  registers, repairs and says whether the session runs. Authority, the session a call
  acts for, the permission mode and force are left open, each with an interim behavior.
rationale: |
  One file has no state in between, so a crash leaves the folder as it was or held, and
  every niwa from v0.67.15 keeps it. A second record outside the instance would notice a
  deleted marker sooner, but two records can disagree, and an unfinished one would need a
  pass that guesses by time. A hold that never expires costs disk space and one command,
  where a wrong guess costs someone's conversation.
upstream: docs/prds/PRD-registered-sessions.md
user_visible_surface: true
decision_provenance: inline-resolved
---

# DESIGN: Registered Sessions

## Status

Planned

## Context and Problem Statement

A program such as a desktop app can keep a person's Claude Code conversations in niwa
instances. It starts and restarts the sessions itself. While one runs,
[held sessions](DESIGN-niwa-held-sessions.md) protects it: niwa finds the process, answers
"held", and neither removes the folder nor starts a second copy. When the program closes
there's no process, and today's niwa sees a finished session. A pass may delete the folder,
`niwa resume` may start the conversation a second time, and the listing says it's gone.

This design lets the program tell niwa once that a session is its own. From then on niwa
answers held whether or not anything runs, and says which program and which copy of it has
the session. One command ends that. Time never does.

What exists already sets most of the shape:

- `.niwa/dispatch-retain` is a marker that keeps a folder. `internal/removal/hold.go` reads
  it as part of judging every removal, and released niwa does too. `niwa dispatch` writes it
  with one line of text when a foreground turn ends and niwa can't attach a session to it.
- Held sessions defines the three answers (held, not held, can't tell), the reason words
  `open-elsewhere` and `open-elsewhere-unknown`, and a `source` value kept for this design,
  `registered`.
- The gate and `niwa authority check` find a session's authority through its session mapping,
  its dispatch id and the authority record. A registered session needs the same records as a
  dispatched one, or the gate treats it as a session niwa never started.
- A draft call for programs that launch sessions themselves (tsukumogami/niwa#1711) prepares
  the folder and builds the command line. This design covers only the registering part, and
  [says what it needs](#what-the-launch-call-has-to-change) from that draft.

Three questions are open and belong to niwa's maintainer: what authority a registered session
may be given, how a call names the session it acts for, and which permission mode a person's
own launch has. A fourth is whether force may delete a registered folder when nothing runs.
Each has a behavior until it's answered, under [What waits for a
decision](#what-waits-for-a-decision).

## Decision Drivers

- **A crash never loses a folder.** At any point it leaves the folder as it was, or held and
  listed. It may leave a hold nobody wanted, which costs disk space and one command.
- **An older niwa on the same machine keeps the folder too.** People run more than one niwa.
  One release is named for the whole promise.
- **Few records and few states.** A rare case with a plain sentence is better than a
  mechanism for it.
- **It guards against mistakes, not against lies.** There's no list of allowed programs, no
  signature and no proof of who calls. A session can't give itself authority by registering.
- **One answer.** Every command and pass already asks held sessions one question. A
  registration changes the answer and adds no second question.
- **Any language.** A Go call and a shell command do the same.
- **Later work can build on it.** niwa will ask a program about its sessions one day. What
  that needs, the program and its copy, is recorded now.

## Considered Options

### Decision 1: What records the hold

Resolved inline.

The record has to keep the folder in released niwa, survive a crash at any point, and say
who has the session. Three facts from reading the code and the release tags narrow it:

- *No niwa command overwrites or removes the marker in an instance that stays*, in v0.67.15
  or on main. The only code that writes it is the foreground path of `niwa dispatch`, on an
  instance that same command just created. The marker goes only when its folder goes.
- *Its text reads well as the reason, if the first line is written for it.* v0.67.15 reads up
  to 1,024 bytes, and says the reason couldn't be read when the file is longer, though the
  hold stands. A refusal prints it on one line, cut at 400 characters.
- *A deleted marker leaves nothing that names the program.* The session mapping still exists,
  but doesn't say a program had the session.

#### Chosen: the marker is the whole record

`.niwa/dispatch-retain` holds a sentence for people, a format line, and the program, copy,
session and time. It's written in one step, before every other record.

- *A crash* before the write leaves the folder as it was. After it, the folder is held and
  the file already says by whom. No state in between needs cleaning up.
- *Released niwa* keeps the folder and prints the sentence.
- *Deleted by accident*, the hold is gone, and niwa sees an ordinary finished session.
  Unpushed work still keeps the folder. We accept this. The program registers each session
  again when it starts, which puts the hold back and says that it was missing. Between the
  two, the loss shows in `niwa sessions`, which no longer names the program. A second record
  to notice it sooner would need its own rule for when the two disagree.

#### Alternatives Considered

- **The marker and a holder record outside the instance**, as the launch call's draft has it.
  A *crash* between the two writes leaves an unfinished registration, so the record needs a
  state, and a pass has to clear those that never finish. That pass decides by time, and a
  wrong guess deletes someone's folder. *Released niwa* honors the marker and ignores the
  other file. *Deleted by accident*, the marker is gone and the outer record still names the
  program, which is the one thing gained. But released niwa removes the folder all the same.
  Rejected: two records that can disagree, for an early warning.
- **New fields in the session mapping.** The mapping is outside the instance, so a session
  is less likely to delete it. A *crash* leaves either nothing or a mapping. *Released niwa*
  doesn't know the fields: it removes the folder of a mapped session that isn't listed, and
  drops unknown fields when it rewrites the file. Rejected: it doesn't hold in any release.
- **An existing hold of another kind**: the keep record, the interactive mode, or the pending
  marker. The keep record is written by the session about its files and is consumed by
  `niwa reap`. The interactive mode is the session's own statement and doesn't stop a
  removal a person asks for. The pending marker expires by design. Rejected: each means
  something else, and none names a program.

### Decision 2: How a hold ends

Resolved inline.

A hold that never expires needs a way out that a person can find, including when the program
was uninstalled or the file is damaged. An agent tidying up must not end someone's
conversation by accident.

#### Chosen: one command that checks first

`niwa sessions unregister <session>` clears the hold, and a Go call does the same for the
program. It refuses while the session runs, whoever asks. Three may release a hold:

- the program that holds the session, naming itself and its copy, and a mismatch is refused;
- a person, who leaves the names out;
- the session that launched the held one, where its authority lets it remove its own workers.

The held session and unrelated sessions may not. Registering records no launcher yet, so for
now niwa can't tell the third from an unrelated session, and the shell command refuses every
agent session. That's temporary, and ends with the answer on [the session a call acts
for](#what-waits-for-a-decision).

Where niwa can't tell whether the session runs, the refusal names a flag, `--unverified`,
that a person may add on purpose. Force on any other command never ends a hold.

#### Alternatives Considered

- **Delete the file by hand.** It works, and it's what the sentence in the marker tells a
  person whose niwa has no command for it. It checks nothing, so it would also end the hold of
  a running session. Rejected as the documented way.
- **Clear it after a time, or when the registration looks unfinished.** niwa can't tell a
  registration that failed from a program nobody has opened since. Rejected: a wrong guess
  loses a conversation, and a right one saves some disk.
- **Let force delete a registered folder when nothing runs.** Nothing running is the normal
  state between two uses of a program, so a careless `--force` would delete live work. Two
  steps, unregister and then remove, make the intent plain. Rejected for now: it's the fourth
  open question.
- **No way past "can't tell".** Safe, but a folder on a machine whose Claude Code records niwa
  can never read would stay for good. Rejected.

### Decision 3: How niwa's answer shows a registration

Resolved inline.

Readers of held sessions' answer look at `state`, and may show the holder, which describes a
process. A registered session may have none.

#### Chosen: the same answer, with a `registration` object

The state is `yes`, the reason `open-elsewhere` and the source `registered`. A new object,
`registration`, has the program, copy, start, whether the session runs, and the clearing
command. `holder` keeps its meaning, the process, and is there only when one is found.
A reader that knows only `state` does the right thing.

This extends held sessions in one place. There, a session answers not held once its process
ends. A registered session goes on answering held.

The session mapping keeps the origin `dispatch`. Whether a session is registered is read from
the hold alone.

#### Alternatives Considered

- **Put the program and copy in `holder`.** Its `program` is the name of the process that
  started Claude Code, as the system reports it, and its `since` is when that process
  started. A reader couldn't tell which meaning it had. Rejected.
- **A new origin, `registered`, in the mapping.** The gate and `niwa authority check` treat
  only `dispatch` as a session niwa has records for, and released niwa would read any other
  value as a session it never started. Rejected.
- **A fourth state.** Every reader decides on three. Rejected.

### Decision 4: How a program registers, and registers again

Resolved inline.

A restarted program has only what it saved: the folder, the session id, its name and copy.
It can't know whether its last call finished.

#### Chosen: one call that can be repeated

The call takes a path and ids. The first time it writes the hold and then the other records.
Called again with the same values, it writes only what's missing, and says whether the
session is running. So one call covers the first registration, recovery from a crash, a lost
hold, and the question "does this run?". The program registers, looks for a process it may
have left behind itself, and starts the session only if neither finds one. The answer
reserves nothing, as [Whether the session runs](#whether-the-session-runs) says.

#### Alternatives Considered

- **A value from the prepare call as the argument.** A restarted program doesn't have it.
  Rejected.
- **Separate calls to begin and to finish.** That brings back the unfinished state of
  Decision 1. Rejected.
- **A lease, so that only one caller is told it may start.** niwa would need a rule for when a
  lease ends, which is a guess about time again. A program can close the gap with a note it
  saves itself. Rejected for the first release.
- **A daemon that programs connect to.** It could see a program go away. Nothing in niwa runs
  all the time, and a program that's closed is the case this exists for. Rejected.

## Decision Outcome

A program calls niwa with a folder, a session id, its name and its copy. niwa locks the session
id and the instance and writes the hold, one file in the folder, then the records a dispatched
session has. From that write on, every niwa from v0.67.15 keeps the folder, and a niwa with
this feature also answers held to every command and pass that asks.

The four decisions lean on each other. Because the hold is one file written first, there's no
unfinished state. Because the call can be repeated, whatever a crash left out is filled in by
the program's next start. Because nothing expires, a wrong guess can't lose a folder, and the
clearing command has to exist. Because the answer is held sessions' own, the commands need no
new check, only the new source.

**One oldest release: v0.67.15.** It's the first in which every removal without force keeps a
folder with the marker. `niwa reap` has done so since v0.24.0 for an instance with no session
record and since v0.46.0 for one with, unforced `niwa destroy` and `niwa cleanup` since
v0.59.0, and unforced `niwa reset` since v0.67.15. Dates for each command would be more exact
and harder to rely on.

**Where the launch call's draft and this design differ**, this design decides as follows:

- *Who started the session, and with what authority.* Left open and recorded as none.
- *How a hold ends.* The draft leaves it to deleting the marker. Here it's a command, and
  deleting the file is only for a niwa without one.
- *The sweep of launch records.* The draft exempts sessions with a holder record. Here the
  sweep asks for the hold instead. An older niwa still sweeps them, and registering again
  writes a new one.
- *"Every release honors the marker."* Not so. The paragraph above has the releases.

## Solution Architecture

### Overview

```
program -- RegisterSession / niwa sessions register
             | session id lock, instance lock
             v
   <instance>/.niwa/dispatch-retain        1  the hold
   lineage entry                           2
   authority record and its root copy      3
   launch record                           4
   session mapping (origin dispatch)       5

listing, commands, passes -> sessionhold.Snapshot.Of
                               |- the registration, from the hold
                               `- Claude Code's process records
```

### Components

- **`internal/hold`** (new): writes, parses and removes the marker. It imports nothing
  else of niwa's, so the listing, the removal pass and the watcher can all use it. The
  constant for the marker's path moves here from `internal/removal`, and the code there and in
  `niwa dispatch` that reads the marker today asks this package instead.
- **`internal/sessionhold`** (from held sessions): its answer gains the registration.
- **`internal/registration`** (new): the two calls, over `internal/hold`,
  `internal/sessionhold` and the record writers in `internal/workspace`.
- **The exported library**: `RegisterSession` and `UnregisterSession`.
- **`internal/cli`**: `niwa sessions register` and `unregister`, and the agent-session check.
- **`internal/removal`, `internal/removalpass`, `internal/sessionlist`**: described under
  [What each command and pass does](#what-each-command-and-pass-does). The last two arrive
  with tsukumogami/niwa#1653, which is still open.

### Key Interfaces

**The hold.** A regular file of mode 0600:

```
Held by the program example-app (copy 7f3a): it runs this session, even while it's closed. To end the hold, quit that program, then delete this file.
niwa.hold/v1
program: example-app
copy: 7f3a
session_id: 0f6c1d0e-8a51-4c0b-9d5e-2f7b3c9a1e44
registered_at: 2026-01-15T14:03:11Z
```

- With both names at their limit of 64 characters, the sentence and v0.67.15's words before
  it fit in the 400 characters it prints, and the file is well under 1,024 bytes. An older
  niwa shows `[redacted]` in place of a name that looks like a key, such as one with 32 or
  more characters that mix upper case, lower case and digits. The guide tells programs to
  use a short word or a lowercase UUID.
- A program name and a copy id each have ASCII letters, digits, `.`, `_` and `-`, and
  nothing else. So neither can break a line or carry terminal codes. A later niwa can allow
  more without breaking anyone.
- The second line tells it apart. A marker of at most one line, which is what `niwa dispatch`
  writes, is a hold and not a registration, unless the line starts with `Held by the program `.
  Anything else is a registration: readable when the format line is known and every field is
  well formed, and *damaged* otherwise. A file that's too long, can't be opened or isn't a
  regular file is damaged too.
- A line with an unknown name is ignored, so a later niwa can add one. A damaged registration
  holds like any other. Its answer has the fields that can be read and names the file.

It's written as a temporary file in the same folder, synced, and renamed into place with the
rename `internal/workspace` has that refuses to replace anything, so a hold is never written
over. Where the file system has no such rename, it's linked there instead. The folder is synced
after. The temporary name starts with `instance.json.tmp-`, which niwa already takes for its
own leftover, v0.67.15 included, so a crash there doesn't keep the folder after a clear. The
folder's `.niwa` must be a real folder of the same person, opened as `internal/removal` opens
it.

**The calls:**

```go
func RegisterSession(ctx context.Context, opts RegisterOptions) (*Registration, error)
func UnregisterSession(ctx context.Context, opts RegisterOptions) (*Registration, error)

type RegisterOptions struct {
    WorkspaceRoot string
    InstancePath  string // UnregisterSession finds it when empty
    SessionID     string // a lowercase UUID the program chose
    Holder        Holder // both fields required
}

type Holder struct{ Program, CopyID string }

type Registration struct {
    SessionID, DispatchID, InstancePath string
    Holder       Holder
    RegisteredAt time.Time
    Existing     bool      // the hold was already there
    HoldRestored bool      // the session was known and its hold was missing

    // Running is "yes", "no" or "unknown". "no" means that no live record on this
    // machine names the session now. It reserves nothing, and it can't see a process
    // that writes no record: nobody has checked that a claude -p process writes one.
    // Look for your own leftover process before every start.
    Running      string
    RunningCause string    // for "unknown", one of held sessions' fixed words
    RecordPID    int       // for "unknown", the process whose record is bad, if known
    PID          int       // for "yes", the process, when it can be named
    PIDStartedAt time.Time // when that process started
    Warnings     []string  // what was left out, or what follows a clear
}
```

These names, and the shell command's flags and words below, can still change if the programs
that build on them object before the first release that has them.

```
niwa sessions register   --instance <name> --session <id> --program <name> --copy <id> [--workspace <root-or-name>] [--json]
niwa sessions unregister <session-or-instance> [--program <name> --copy <id>] [--unverified] [--workspace <root-or-name>] [--json]
```

`--json` prints `niwa.registration/v1`, from `register` and `unregister` alike:

```json
{
  "schema": "niwa.registration/v1",
  "session_id": "0f6c1d0e-8a51-4c0b-9d5e-2f7b3c9a1e44",
  "dispatch_id": "5b0e7a52-6f0d-4f0a-8b7e-0d1c2b3a4f55",
  "instance_path": "/srv/work/app-1",
  "program": "example-app", "copy": "7f3a",
  "registered_at": "2026-01-15T14:03:11Z",
  "existing": false, "hold_restored": false,
  "running": "no",
  "warnings": ["no koto anchor was opened"]
}
```

`running_cause` is there only when `running` is `unknown`, with `record_pid` when one
process's record is the cause. `pid` and `pid_started_at` are there only on `yes`, when the
process can be named. The start is the one held sessions gives as the holder's
`since`. A program that wants to end a process it left behind compares both with what it
saved, and allows a second's difference, since the two may read the start in different ways.
`unregister` leaves out a field that a damaged hold doesn't give. Without
`--workspace` both commands use the workspace of the current folder, like niwa's other
commands. A refusal is the usual `niwa.refusal/v1`. The first that applies gives the word:

| Word | From | When |
|---|---|---|
| `session-context` | the shell's `unregister` | an agent session ran it |
| `request-invalid` | both | a field is missing, one name comes without the other, or `unregister` finds two holds that name the session |
| `session-id-invalid` | both | the session id isn't a lowercase UUID; the shell's `unregister` takes such a target for an instance's name |
| `holder-name-invalid` | both | the program or copy breaks the limits above |
| `workspace-unknown` | both | not found |
| `not-in-workspace` | the shell commands | no `--workspace`, and the current folder isn't in one |
| `instance-gone` | both | the instance's folder isn't there, or no instance has the name given |
| `instance-unknown` | both | the folder is there, no other niwa command has it, and it isn't a finished instance of this workspace |
| `instance-locked` | both | another niwa command has the instance, a removal included, or is registering this session id |
| `session-id-in-use` | register | held in another instance or mapped to one, or on Claude Code's list of background sessions |
| `state-unknown` | register | otherwise, niwa can't read what would tell whether the id is in use, or whether the instance has another session: that list, this session's mapping or job entry, any other mapping when no readable one names the instance, or the session in another instance's damaged hold |
| `registered-to-another` | both | the hold names another program or copy, or is damaged and can't be compared with the names given to `unregister` |
| `instance-in-use` | register | otherwise, the instance has another session or a `niwa watch` review, or its hold is damaged or isn't a registration |
| `session-not-registered` | unregister | no registration to clear |
| `open-elsewhere` | unregister | the session is running; the text names the process and says to end it first |
| `open-elsewhere-unknown` | unregister | niwa can't tell; the text names `--unverified` |

The text of `state-unknown` names the file, and for a hold the instance to clear, since one
damaged hold or mapping can refuse every first registration in the workspace. A one-line hold
that `niwa dispatch` wrote names no session and doesn't count. A background list that isn't
there is an empty one, as on a machine where only a program has ever run Claude Code. The
helper that answers for one session's entry calls a missing list unknown, so registering
doesn't use it.

A repeat, where this instance's readable hold already names the same session, program and
copy, isn't refused for Claude Code's list or for another instance's hold, readable or not.
Only its own mapping can refuse it: one to another instance with `session-id-in-use`, and one
that can't be read with `state-unknown`.

For `unregister`, a session id that no hold names is `session-not-registered`. The text of
`session-context` names the command, and the program when niwa can read the hold. It says that
the program can end the hold, or the command can when it's run outside an agent session. No
refusal says that only a person can.

The Go calls return the same word in the library's refusal error. An error that isn't a
refusal, such as a failed write or a record with another dispatch id, has no word of its own.
After a failed write, make the same call again, unless the folder can't be written at all.
After a dispatch id error, don't: a person has to look at the record it names. When niwa can't
read or list the instance's approved servers, fix the file the error names first. Most of these
words exist already, and their descriptions in `internal/clidoc` gain this use.
`request-invalid`, `session-id-invalid`, `holder-name-invalid`, `registered-to-another`,
`session-id-in-use` and `session-not-registered` are new. `open-elsewhere` exists today, and
`open-elsewhere-unknown` comes with held sessions.

**The answer.** `sessionhold.Answer` gains `Registration`, and `open_elsewhere` gains it in
JSON:

```json
"open_elsewhere": {
  "state": "yes", "reason": "open-elsewhere", "source": "registered",
  "registration": {
    "program": "example-app", "copy": "7f3a", "since": "2026-01-15T14:03:11Z",
    "running": "no",
    "clear": "niwa sessions unregister 0f6c1d0e-8a51-4c0b-9d5e-2f7b3c9a1e44"
  }
}
```

- `Of` and `ForRemoval` read the hold of the instance they are given, and answer from it even
  when no session id is known. A hold whose session is mapped to another instance keeps its own
  folder and says nothing about that session.
- `running` is what the process records alone say: `yes`, `no` or `unknown`, with
  `running_cause` and `record_pid` as above. When it's `yes`, `holder` describes the process as
  today, with the new kind `background` for Claude Code's own background worker.
- A damaged hold adds `"damaged": true` and `file`, and `clear` names the instance, since the
  session id may not be readable.
- Refusals carry the same object, and their text says the same things in a sentence.
- A listing row carries the program and copy, so a program finds its own sessions by
  comparing them. The library's `Session` gains `Registration` beside its open-elsewhere
  answer, with the object's fields.
- Each `niwa list --json` record for an instance with a registration gains the same
  `open_elsewhere` object, read from the hold when the listing runs. Its `unit` object
  doesn't change: `unit.held` still means the keep record.

#### Whether the session runs

niwa uses held sessions' read of the records Claude Code writes for its processes,
`<config folder>/sessions/<pid>.json`. The answer is `yes` when a live process's record names
the session, whoever started that process and whether or not its parent is still there. As in
held sessions, that includes the second id Claude Code's job entry gives a background session
it resumed, and the check of the background list looks for both ids too. One thing differs:
Claude Code's own background worker counts, because a program that got `no` would start a
second copy beside it.

`no` means that no live record on this machine names the session now. It isn't a reservation,
and two calls can both get it. A process that has just started and hasn't written its record
reads `no`. So does one that writes none, one on another machine or in a container with its own
process numbers, and one that uses another Claude Code config folder than niwa's. So a program
does three things itself, always:

- It allows one running program for each copy id, and makes sure of that before it calls.
- It saves a note that it's about to start the session, then starts it, then saves the process
  id and start.
- Before it starts the session, it looks for the process it may have left behind. It goes by
  the id and start it saved. If it was stopped before it saved them, it looks for a process
  with the session id among its arguments.

A first start doesn't need `no`. When this very call created the registration, so `Existing`
and `HoldRestored` are both false, and the program has just made the session id itself, nothing
can have the conversation open. `Running` still says only what niwa can tell. Every later start
needs `no`.

`RunningCause` is one of held sessions' fixed words, and the guide says what fixes each. On a
machine where Claude Code has never run, it's `records-missing`. niwa can't tell that from a
program that uses another config folder, so it doesn't say `no`. The way out is to run Claude
Code there once, with the config folder niwa uses, and a program's own first start may be that
run.

niwa never turns `unknown` into `no`. That's so after a person clears the hold with
`--unverified` too: the next registration still answers `unknown` for as long as the cause is
there.

### Data Flow

**Registering**, under the session id's lock and then the instance's, waiting for neither:

1. Check the fields, the workspace and the instance. Once niwa has the locks, an instance whose
   create or removal stopped part way is `instance-unknown`. While a removal is under way, the
   instance's lock is taken and the word is `instance-locked`.
2. Read the hold. If it's a readable registration of this session, program and copy, go to
   step 4, unless the session is mapped to another instance or its mapping can't be read,
   which is refused as in step 3.
3. Otherwise check, in the order of the table above, that no other instance's hold or mapping
   has this session and that it isn't on Claude Code's background list, that this instance
   has no hold, and that it has no other session.
4. Find the session's dispatch id: in its mapping if the origin is `dispatch`, else in the
   lineage entry that names this session and this instance, else in the launch record that
   does. If none has one, make a new id. It's never taken from a file inside the instance,
   which the session can write. It's an error if these records disagree, if another session's
   mapping has the id, or if a record with the id can't be read or is of a later version.
   Then write the hold, if it isn't there, and let go of the session id's lock.
5. Write each record that's missing, in the order of the picture above, and leave the others as
   they are. The lineage entry comes first and has the session id in it, so a call that was cut
   short after it is finished under the same dispatch id. A mapping for this session and
   instance that a hook wrote, or that has no dispatch id, keeps its fields and gains the
   origin `dispatch` and the dispatch id. The mapping is written and synced under the session
   store's lock, after looking there once more: it's an error if this session is now mapped to
   another instance or another dispatch id, or if another session has this one.
   `WriteSessionMapping` takes that lock itself and replaces what is there, so this needs a
   form of it that checks and writes under one lock.
6. Remove the prepare call's pending marker and its file. A refused or failed call leaves both.
   Read the process records and answer.

The session id's lock is the one niwa's session-start hook already takes for an id, always
before an instance's. Its key moves to `internal/workspace`, so that both use the same one. The
hook waits for it, and registering tries once. It settles two calls that register one session
in two instances at the same moment. The second finds the lock taken, or then the first one's
hold, and is refused with nothing written.

A failed write returns an error and undoes nothing. The folder is then held, and the same call
finishes it. Nothing marks a registration as half finished. It's finished when the hold and the
four other records are there, and only registering again looks at that. `niwa sessions` shows a
half-finished one as held by its program, like any other, with the row built from the hold
while there's no mapping. So a program starts the session only after a call that succeeded.
Registering while the session runs in the program is allowed, and answers `yes`.

`HoldRestored` is set when there was no hold and the session already had a mapping for this
instance. That's also so after someone cleared the hold on purpose, since niwa can't tell
the two apart, and for a session a hook made that was never registered. The hold then starts
at the new time.

The authority record has no named authority, no role, no parent and the level `strict`. It says
outright, with a source for each, that dispatching is withheld and that the session holds no
tool server, because niwa reads a record that leaves them out as allowing dispatch and holding
every declared server. A person can widen the level and the named authorities with `niwa
authority change`, within the machine's and the workspace's limits. That command can't change
dispatching or tool servers. The call has no field to ask for more, and an existing record
isn't touched, so a session that registers itself again gains nothing. That's why registering
is open to agent sessions.

The workspace's copy of the authority record is the one that decides, so niwa never fills it
from the instance's. When the workspace's copy is missing, niwa writes a new record with
nothing in it but the above, there first and then in the instance. The gate and `niwa
authority check` already take a record with no workspace copy as unusable, and the new record
gives nothing. When the instance's copy is missing or has another dispatch id, niwa writes it
from the workspace's.

The mapping's `Ephemeral` value decides whether a pass may ever remove the folder. It's true
for an instance the prepare call made, which the pending marker shows, and false for any
other, such as one a person made with `niwa create`. A mapping that's already there keeps its
value. `niwa resume` writes true today, and has to keep the value it finds. So registering a
session in a person's own folder never lets a pass remove that folder later.

The launch record is what `niwa resume` needs after a clear. The prepare call leaves what it
settled in `.niwa/launch-prepared.json`, a regular file of mode 0600: a `schema` of
`niwa.launch-prepared/v1`, and the launch record's own fields `agent`, `session_name`, `model`,
`settings`, `env`, `dispatch_profile`, `dispatch_mode` and `environment`, whose `plugin_dirs`
has the program's plugin folders. It has no dispatch id, since registering makes that and adds
it wherever `niwa dispatch` records it. niwa reads the file only when the session has no launch
record and the pending marker is beside it. If it's there and can't be read, that's an error
found before the hold is written.

Without the file, the launch record has only the ids, the agent, the name and the tool server
limits below, and the answer has a warning that says so. That's the case for an instance the
prepare call didn't make, and for a session whose launch record was lost later.

A session's tool servers are limited by its launch settings. So every launch record that
registering writes, a repair included, lists under `disabledMcpjsonServers` each server the
instance approves that the authority record doesn't hold, and approves only those it does.
This is added to what the prepare call left, and wins over it. If niwa can't read which
servers the instance approves, or can't list one, that's an error found before the hold is
written. This limits a start by niwa. A program that starts the session itself chooses its
own settings, and the guide says so.

**Clearing**, under the instance lock:

1. The shell command checks its caller. The environment naming a Claude Code session, or a
   process above it that runs an agent or was started by one, means an agent session, and
   for now it's refused for every hold. `internal/callerplace` has both reads. When neither
   sign is seen, it goes on. The Go call skips this check. A program someone started from an
   agent's shell would look like an agent session, and could never end its own.
2. Find the hold, by session id or instance name, and compare the names if they were given. If
   the holds of two instances name the session, niwa refuses, lists both and asks for the
   instance name. The Go call requires the program and copy. A damaged hold can only be
   cleared without names, so by the shell command.
3. Ask whether the session runs. Yes is refused. Can't tell is refused unless `--unverified`
   was given.
4. Remove the marker and nothing else. Print whose hold it was and since when, and what
   follows: the session's mapping, lineage entry, launch record and authority records stay, and
   `niwa resume` can start it. Where the mapping's `Ephemeral` is true, the next pass may remove
   the folder if its work is pushed, and a program that wants to keep the session registers it
   again at once. Where it's false, it leaves that out. After `--unverified` it says that
   these wait until niwa can tell again, as held sessions has it. In Go and JSON those
   sentences are in the warnings.

A program could start its session between steps 3 and 4 of clearing. The hold is then gone
while the session runs, and held sessions' own rule protects the folder until it ends.

### What each command and pass does

"Running" is about the session's process, not the program's window. Where niwa can't tell,
every row does what it does for a running session, apart from `--unverified` above.

| Command or pass | Running | Not running | With force |
|---|---|---|---|
| `niwa sessions`, `niwa list --json` | held, with the program | same | no force |
| `niwa stop`, `niwa resume` | refuses | refuses | no force |
| `niwa retask` | refuses | refuses | `--interrupt` doesn't override |
| Grant change | applies, notice pending | same | no force |
| `niwa mode set` | records the mode, as today | same | no force |
| `niwa reap`, `--verdict-only`, the pass before a launch | keeps the folder and its build trees | same | no force |
| `niwa retire` | refuses before it writes its mark | same | its override doesn't help |
| `niwa destroy`, `niwa reset` | refuses | refuses | refuses |
| `niwa destroy --workspace` | refuses it all | same | no force |
| `niwa cleanup` | refuses | refuses | `--discard-unpushed` doesn't override |
| `niwa workspace retry` | refuses | goes ahead, as today | no force |
| `niwa apply` | updates niwa's own files, as today | same | no force |
| `niwa discard` | records the person's consent and removes nothing; a later removal still finds the hold | same | no force |
| Sweep of hook-made worktrees | keeps them | same | no force |
| Sweep of launch records | keeps the record | same | no force |
| `niwa watch` and its verbs | never meet one: a review's instance can't be registered | same | no force |
| Session watcher | leaves it alone and says why | same | no force |
| Wake pass | holds the wake, the wait unspent | same | no force |
| A decision about a worker whose parent it is | the question stays with it | same | no force |
| `niwa sessions unregister` | refuses | clears the hold | no force |

Most rows follow from the answer being held. These need a change of their own:

- *Removals read the hold twice*: when they judge the folder, and again under the instance lock
  right before they delete. So a registration that finished in between keeps its folder. They
  read it for the folder, so a registration that no mapping names yet, or a damaged one,
  refuses too, with force included.
- *Refusals that held sessions lets through.* Stop succeeds there when nothing runs, and force
  goes ahead when niwa can't tell. Both look at `Registration` first.
- *`niwa workspace retry`* doesn't look for a running session today. When a step after the
  clone fails, it puts every file outside the repositories back as it was, and what a running
  session wrote there meanwhile is lost. It asks under the instance lock, before it changes
  anything, and refuses with `open-elsewhere` or `open-elsewhere-unknown`.
- *The text that says how to end a hold* in a refused removal tells a person to delete the
  file today. For a registration it names `niwa sessions unregister`.
- *The listing* builds a row from a hold when no mapping ties its session to that instance.
  So a registration that crashed after its first write is still listed, and so is an extra
  hold whose session is mapped to another instance. Only a copied folder or file can leave two
  holds for one session. `clear` then names the instance in both rows.
- *Trimming build trees, and the sweeps of worktrees and launch records.* The trim of a stopped
  unit already skips a folder with the marker, but the trim of a unit a removal just kept
  doesn't, and neither do the two sweeps. Each asks `internal/hold` for the instance and skips
  it.
- *The missing-parent rule* counts a registered parent as present, however long nothing runs.
- *A grant change* applies in the gate at once. niwa starts nothing to announce it. The notice
  stays pending, and the session learns of it from the next launch niwa builds for its
  program, whose authority text is current.

`niwa worktree destroy` isn't here. It removes one worktree a person names, and held sessions
left it out for that reason.

### What an older niwa does

**v0.67.15 and later, without this feature**, keep the folder: in reap, the pass before a
launch, retire, and unforced destroy, cleanup and reset. That's the whole promise. These
releases still do the following, and the guide says so:

- remove idle build trees inside the folder, and worktrees niwa's hook made that have no
  changes;
- mark the instance over and run the workspace's on-reap command in `niwa retire`, before
  keeping the folder;
- remove the folder with `niwa destroy --force`, `niwa reset --force` or
  `niwa cleanup --discard-unpushed`;
- delete the launch record of a session with no transcript after an hour;
- list the session as gone, start a copy with `niwa resume` when it isn't running, and treat it
  as a missing parent after ten minutes.

**Before v0.67.15**, unforced `niwa reset` also removes the folder. Before v0.59.0 so do
unforced destroy and cleanup, before v0.46.0 `niwa reap` once the session has a mapping, and
before v0.24.0 every reap.

### What waits for a decision

The rest of the design holds whichever way these are answered. The requirements list [the
results that wait for
them](../prds/PRD-registered-sessions.md#results-this-doesnt-deliver-yet).

- **Authority.** No release carries this feature before it's decided, so no session keeps the
  interim record. Until it's decided a registration records no named authority, the level
  `strict`, dispatching withheld and no tool servers, and the gate refuses what it refuses
  to any session with none. So `niwa dispatch` is refused in a newly registered session's
  instance. A session that niwa dispatched earlier keeps its record and its workers. An
  answer adds a field to the call and a check before step 4 that refuses a session asking
  for a grant for itself. Registering without the field stays open to agent sessions, and
  registering again still changes no recorded grant.
- **The session a call acts for.** A program may register a session on behalf of another one,
  which would be its parent. Until it's decided a new registration records no parent, and
  registering opens no koto anchor. Every answer has a warning that says so. The check on who
  may clear a hold rests on the same decision: with a launcher on record, that session may
  release the hold. Until then even a session niwa dispatched, and so has a recorded parent
  for, is cleared only by its program or a person once it's registered.

  A registered session can still have an anchor. koto's plugin for Claude Code opens one in
  its start hook, on every start and resume, when the instance has the plugin and `koto` and
  `jq` are on the path. niwa's own dispatches rely on the same hook. So koto workflows run in
  a registered session as in any other, but koto knows of no session above it. Without the
  plugin they still run, and nothing ties them to the session. The hook takes the launching
  session from the environment, so a program opened from an agent's shell would name that
  agent. The guide tells a program to drop these when it starts a session:
  `KOTO_DISPATCHER_ANCHOR`, `KOTO_DISPATCHER_PREFIX`, `KOTO_ANCHOR`, `KOTO_WAKE_WATCHER` and
  `KOTO_WAKE_WATCHER_ON`. A later answer sets the first two, as `niwa dispatch` does. The
  guide's list also has `NIWA_CALLER_KEY`, `NIWA_DISPATCH_ID`, `NIWA_DISPATCH_MODE`,
  `NIWA_DISPATCH_PROFILE`, `NIWA_DISPATCH_PURPOSE`, `NIWA_REAP_KEY`, `NIWA_RESUMED_FROM`,
  `NIWA_SESSION_STATE_DIR`, `NIWA_STAGED_SESSION`, `NIWA_WORKSPACE`,
  `CLAUDE_CODE_AUTO_COMPACT_WINDOW` and `OTEL_RESOURCE_ATTRIBUTES`.
- **The permission mode of a person's own launch.** Until it's decided a registration records
  no mode, no call reports one, and `niwa resume` after a clear uses Claude Code's default.
  A later answer has the launch record to put it in. Whatever the answer, a session's own
  report of its mode is refused.
- **Force once nothing runs.** Until it's decided force never deletes a registered folder.
  The other answer changes the force cell for `niwa destroy` and `niwa reset`, and one
  condition in the removal code.

### What the launch call has to change

This is about the draft in tsukumogami/niwa#1711.

- It drops the holder record, its unfinished state and the pass that clears one after a wait.
- Registering takes a path, not the value that preparing returned. So preparing leaves
  `.niwa/launch-prepared.json`, with the fields given under [Data Flow](#data-flow), and
  registering turns it into the launch record and deletes it. The file's name joins the list
  of niwa's own files in `internal/removal`, so one left behind doesn't keep a folder.
- Preparing no longer chooses the dispatch id. Registering makes it. The pending marker stays
  as it is, with only a time in it.
- Building a later start reads the hold for the program and copy, and the launch record for the
  rest.

### What later work reads

niwa doesn't ask a program anything yet. Finding which program to ask, and which copy, takes
the hold's two fields. An address to reach it would be a new line, which this feature's reader
ignores.

An instance has one session, and this design assumes that a resumed conversation keeps its
session id. niwa's own guides say that `/clear` gives a conversation a new one. Then niwa
answers `no` for the registered id while the process works in the folder, and registering the
new id is refused with `instance-in-use`, after a clear of the hold too. The folder stays held
under the old id. So the guide tells a program not to pass `/clear` on, and to start a new
session in a new folder instead. A call that replaces an instance's session could be added
later without changing the hold's format.

### Facts to check on a real Claude Code

These come from Claude Code, and niwa's tests use a stand-in, so they can't show them. Nobody
has checked them. The guide lists each one until somebody has.

| Fact | If it's wrong | Check before |
|---|---|---|
| A `claude -p` process, or one a program starts through an SDK, loads the instance's settings, so niwa's own gate hook runs in it | the session runs with no gate, and nothing says so | a release has this feature |
| A `claude -p` process started with `--session-id` or `--resume` writes a process record with that session id and its start, on Linux and on macOS | niwa answers `no` or `unknown` while it runs | a program relies on `no` |
| That record has a `kind`, and it isn't `bg` | without one niwa answers `unknown`; with `bg` it calls the process Claude Code's own background worker | a program relies on `no` |
| The program's Claude Code and niwa use the same config folder | niwa answers `no` while the session runs, if both folders have records | a program relies on `no` |
| A program's `--resume` goes on under the same session id | niwa answers `no` for the old id, since such a session has no job entry, and refuses the new one | a program resumes a registered session |
| `/clear` gives the conversation a new session id | the advice against it isn't needed | a program offers `/clear` |
| Running Claude Code once makes its `sessions` folder | on a new machine niwa goes on answering `unknown` | a program's first use on a new machine |
| A `-p` process runs the start hook of koto's plugin | the session has no koto anchor | a program relies on koto in its sessions |

## Implementation Approach

Held sessions' three steps come first. Within this feature the readers come before the writer,
or ship in the same release, so no released niwa can write a hold it doesn't fully honor.

### Phase 1: niwa reads a registration

`internal/hold` with its parser, the registration in the answer, the listing and the library,
and every row of the table. Tests write the hold's file themselves.

Deliverables:
- `internal/hold`, `internal/sessionhold`, `internal/sessionlist`, `internal/clidoc`
- the removal, trim and sweep code in `internal/removal`, `internal/removalpass` and
  `internal/cli`
- resume, retask, stop, the wake pass, the watcher and grant changes

Every test that a folder is kept has a twin without the hold that the same command removes or
remakes. Damaged holds are tested in five forms: a bad program line, a file cut off after one
line and after two, one over the size limit and one that can't be opened.

### Phase 2: the calls

`internal/registration`, the two exported calls and the two shell commands. Tests stop the call
after each write and make each write fail, then run a reap, the listing and the call again.
Another puts another session's dispatch id in the instance's authority record and expects a new
id. Another has two calls register one session in two instances at once. Tests write the prepare
call's file and the pending marker themselves, so this phase doesn't wait for
tsukumogami/niwa#1711.

Deliverables:
- `internal/registration`, the exported package, `internal/cli/sessions_register.go`
- critical end-to-end scenarios in `test/functional/features/`

### Phase 3: the guide and the older release

A guide page for programs and one section for people who find a held folder. A test downloads
the v0.67.15 binary and that of the last release before this one, checks their checksums, and
runs the unforced removals over a registered folder and its twin with each.

Deliverables:
- `docs/guides/registered-sessions.md` and its line in the contributor guide list
- the release test

No test needs an Anthropic API key or a real Claude Code. A stand-in process that writes its
own process record plays the session, as in held sessions' tests.

## Security Considerations

Everything here runs on one machine as one person. Nothing listens on a network, niwa
downloads nothing, and no new privilege is needed. A registration guards against mistakes. Any
process of the same person can write the same files, and this design doesn't claim otherwise.
What it must not do is give a session more than it had, or let a file's content do more than
make niwa refuse.

**Gaining authority by registering.** The call has no field for authority, writes no named one
for a new session, and never changes a grant that counts. A finished session keeps the grant
it had, neither more nor less. The way in would be the dispatch id, which ties a session to
its authority record. So niwa takes the id only from the workspace's own records of this
session, or makes a new one, and never from a file inside the instance, which a session can
write. A session that lost all those records starts again with an empty grant. The gate goes on
reading the workspace's copy of the authority record, and that copy is never made from the
instance's.

**Planting launch settings.** The file the prepare call leaves names settings and plugin
folders, which decide what code a later `niwa resume` loads. niwa reads it only before the
session has a launch record and with the pending marker beside it, requires a file of the
person's own that nobody else can read, and deletes it afterwards. That catches a stray or an
old file. It doesn't stop a session that writes both files before it's first registered. Resume
keeps its own checks on plugin folders. The file may hold what the program put in its settings,
so no refusal or log prints its content.

**Hostile text in a hold.** The names, ids and time each have a strict form, and a field that
breaks it is left out of every output, so no control character reaches a terminal and no line
is forged. At most 1,024 bytes are read. The file is opened without following a link and
without waiting, so a link, a pipe or a device is only a damaged hold. The clearing command
that niwa prints uses the session id if it's well formed, and the quoted instance name if not.
A hold can only make niwa refuse: no path or command is ever read from it.

**Writing outside the instance.** The instance has to be one the named workspace lists, and its
`.niwa` a real folder of the same person. The hold is put in place in one step, which fails if
a file or link is there.

**Ending someone's hold.** The shell command refuses running sessions and, for now, every agent
session. An agent that hides its environment and its parent process, calls the Go library, or
deletes the file gets past that. The loss is limited: the folder is then judged as a finished
session's, and unpushed work still keeps it. `--unverified` never gets past a session niwa sees
running.

**Blocking others with a hold.** Any program or agent can register a finished session, after
which it can't be removed, resumed or retasked. Its work and grant are untouched, the listing
names who did it, and a person clears it with one command. Many such holds could fill the disk.
niwa's free-disk check still refuses new launches first, and the listing shows since when each
hold stands. A background worker that writes its own hold by hand makes `niwa stop` and force
refuse it while it runs. The refusal names the process. A person ends it with Claude Code or
the system's own tools, and then clears the hold.

**Removals that race a registration.** Removals read the hold again under the instance lock
right before deleting. v0.67.15 reads it once, but holds the same lock from before that read to
the end, so a registration meanwhile is refused with `instance-locked`. A release before it may
lose a folder registered in that moment.

**What is exposed.** The program and copy appear in listings, refusals and logs, so the guide
says neither may be a credential. Nothing is sent anywhere.

**What remains.** A session can delete its own hold, and any process of the same person can
write or clear one. That's how niwa's other records in the instance already work. The
agent-session check waits for the answer on whose act a call is, and may become stricter.

## Consequences

### Positive

- A person can close a program for a weekend and find the folder and the conversation there.
- One file, one write and no in-between state. A crash is repaired by the call the program
  makes anyway.
- It works against niwa releases already installed, from v0.67.15.
- Every reader of held sessions' answer does the right thing without knowing about programs.

### Negative

- A folder whose program was uninstalled stays until someone clears it.
- The hold is inside the folder it protects, so the session can delete it.
- An older niwa keeps the folder and little more. `niwa resume` there can still start a copy.
- Clearing and removing are two commands, even for someone who is sure.
- A program that loses its copy id can't take its sessions back, and between the clear and the
  new registration nothing holds the folder.
- niwa can't keep a program from starting a session twice. The program has to look for its own
  leftover process.
- For now, a session that launched another can't clear its hold, and neither can a program
  that uses the shell command and was started by an agent session.

### Mitigations

- The listing and every refusal name the program, how long it has had the session, and the
  command that clears it.
- The program registers again at each start, which puts a deleted hold back and says so.
- The guide names what older releases still do, and says to update niwa before using a program
  that registers.
- A person can clear any hold without knowing the copy id. The guide and the command's output
  say to have the program register again at once.
- The Go call has no agent-session check, and a program can also be started another way.
