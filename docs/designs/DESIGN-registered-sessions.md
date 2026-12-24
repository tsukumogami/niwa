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
  the session, the dispatch id and the time. It's written in one step before the
  records a dispatched session has. A registered session answers held, with the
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

Three questions are open and belong to niwa's maintainer: what authority a registered
session may be given, how a call names the session it acts for, and which permission mode a
person's own launch has. A fourth is whether force may delete a registered folder when
nothing runs. Each has a behavior until it's answered, under
[What waits for a decision](#what-waits-for-a-decision).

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
session, dispatch id and time. It's written in one step, before every other record.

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
agent session. That's temporary, and ends with the answer on
[the session a call acts for](#what-waits-for-a-decision).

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
hold, and the question "may I start this?". The order in the program is always the same:
register, and start the session only if the answer is that it isn't running.

#### Alternatives Considered

- **A value from the prepare call as the argument.** A restarted program doesn't have it.
  Rejected.
- **Separate calls to begin and to finish.** That brings back the unfinished state of
  Decision 1. Rejected.
- **A daemon that programs connect to.** It could see a program go away. Nothing in niwa runs
  all the time, and a program that's closed is the case this exists for. Rejected.

## Decision Outcome

A program calls niwa with a folder, a session id, its name and its copy. niwa locks the
session id and the instance and writes the hold, one file in the folder, then the records a dispatched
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

- *An unfinished registration that a pass clears after a wait.* Dropped. Time clears nothing.
- *Who started the session, and with what authority.* Left open and recorded as none.
- *How a hold ends.* The draft leaves it to deleting the marker. Here it's a command, and
  deleting the file is only for a niwa without one.
- *The mapping's origin.* Both say `dispatch`, and this design keeps it.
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
   authority record and its root copy      2
   lineage entry                           3
   launch record                           4
   session mapping (origin dispatch)       5

listing, commands, passes -> sessionhold.Snapshot.Of
                               |- the registration, from the hold
                               `- Claude Code's process records
```

### Components

- **`internal/hold`** (new): writes, parses and removes the marker. It imports nothing
  else of niwa's, so the listing, the removal pass and the watcher can all use it. The
  constant for the marker's path moves here from `internal/removal`.
- **`internal/sessionhold`** (from held sessions): its answer gains the registration.
- **`internal/registration`** (new): the two calls, over `internal/hold`,
  `internal/sessionhold` and the record writers in `internal/workspace`.
- **The exported library**: `RegisterSession` and `UnregisterSession`.
- **`internal/cli`**: `niwa sessions register` and `unregister`, and the agent-session check.
- **`internal/removal`, `internal/removalpass`, `internal/sessionlist`**: described under
  [What each command and pass does](#what-each-command-and-pass-does).

### Key Interfaces

**The hold.** A regular file of mode 0600:

```
Held by the program example-app (copy 7f3a): it runs this session, even while it's closed. To end the hold, quit that program, then delete this file.
niwa.hold/v1
program: example-app
copy: 7f3a
session_id: 0f6c1d0e-8a51-4c0b-9d5e-2f7b3c9a1e44
dispatch_id: 5b0e7a52-6f0d-4f0a-8b7e-0d1c2b3a4f55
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
  writes, is a hold and not a registration. Anything else is a registration: readable when
  the format line is known and every field is well formed, and *damaged* otherwise. A file
  that's too long, can't be opened or isn't a regular file is damaged too.
- A line with an unknown name is ignored, so a later niwa can add one. A damaged registration
  holds like any other. Its answer has the fields that can be read and names the file.

It's written as a temporary file in the same folder, synced, linked to its final name, and
the temporary name removed. That name starts with `instance.json.tmp-`, which niwa already
takes for its own leftover, v0.67.15 included, so a crash there doesn't keep the folder
after a clear. The link fails if anything is there, so a hold is never written over. The
folder's `.niwa` must be a real folder of the same person, opened as `internal/removal`
opens it.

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
    Running      string    // "yes", "no" or "unknown"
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
names no session and doesn't count.

A repeat, where this instance's readable hold already names the same session, program and
copy, isn't refused for Claude Code's list or for another instance's hold, readable or not.
Only its own mapping can refuse it: one to another instance with `session-id-in-use`, and one
that can't be read with `state-unknown`.

For `unregister`, a session id that no hold names is `session-not-registered`. The text of
`session-context` names the command, and the program when niwa can read the hold. It says that
the program can end the hold, or the command can when it's run outside an agent session. No
refusal says that only a person can.

The Go calls return the same word in the library's refusal error. An error that isn't a
refusal, such as a failed write or a record with another dispatch id, has no word of its
own. After a failed write, make the same call again. After a dispatch id error, don't: a
person has to look at the record it names. When niwa can't read or list the instance's
approved servers, fix the file the error names first. Most of these words exist already, and
their descriptions in `internal/clidoc` gain this use. `request-invalid`,
`session-id-invalid`, `holder-name-invalid`, `registered-to-another`, `session-id-in-use` and
`session-not-registered` are new, and the two `open-elsewhere` words come with held sessions.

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
  `running_cause`. When it's `yes`, `holder` describes the process as today, with the new
  kind `background` for Claude Code's own background worker.
- A damaged hold adds `"damaged": true` and `file`, and `clear` names the instance, since the
  session id may not be readable.
- Refusals carry the same object, and their text says the same things in a sentence.
- A listing row carries the program and copy, so a program finds its own sessions by
  comparing them. The library's `Session` gains `Registration` beside its open-elsewhere
  answer, with the object's fields.
- Each `niwa list --json` record for an instance with a registration gains the same
  `open_elsewhere` object, read from the hold when the listing runs. Its `unit` object
  doesn't change: `unit.held` still means the keep record.

**Whether the session runs.** niwa uses held sessions' read of the records Claude Code writes
for its processes, `<config folder>/sessions/<pid>.json`. The answer is `yes` when a live
process's record names the session, whoever started that process and whether or not its parent
is still there. As in held sessions, that includes the second id Claude Code's job entry gives
a background session it resumed, and the check of the background list looks for both ids too.
One thing differs: Claude Code's own background worker counts, because a program that got
`no` would start a second copy beside it.

A `claude -p` process that a killed program left behind therefore reads `yes` if it wrote
such a record. One that writes none, hasn't written it yet, or uses another Claude Code
config folder than niwa's reads `no`, and the program would start a second process on the same
conversation. Whether a `-p` process writes one is the first of the
[facts to check](#facts-to-check-on-a-real-claude-code). Until it's checked, a program that
may have left a process behind looks for that process itself before it trusts `no`.

`RunningCause` is one of held sessions' fixed words, and the guide says what fixes each. On a
machine where Claude Code has never run, it's `records-missing`. niwa can't tell that from a
program that uses another config folder, so it doesn't say `no`. The way out is to run Claude
Code there once, with the config folder niwa uses. niwa
never turns `unknown` into `no`. That's so after a person clears the hold with `--unverified`
too: the next registration still answers `unknown` for as long as the cause is there.

### Data Flow

**Registering**, under the session id's lock and then the instance's, waiting for neither:

1. Check the fields, the workspace and the instance. Once niwa has the locks, an instance whose
   create or removal stopped part way is `instance-unknown`. While a removal is under way, the
   instance's lock is taken and the word is `instance-locked`.
2. Read the hold. If it's a readable registration of this session, program and copy, keep its
   dispatch id and go to step 4, unless the session is mapped to another instance or its
   mapping can't be read, which is refused as in step 3.
3. Otherwise check, in the order of the table above, that no other instance's hold or mapping
   has this session and that it isn't on Claude Code's background list, that this instance
   has no hold, and that it has no other session. Take the dispatch id from the session's
   mapping if its origin is `dispatch` and it has one, else from the lineage entry that names
   this session and this instance, else from the instance's authority record, else from the
   pending marker the prepare call left, else make one.
4. [Check the dispatch id](#checking-the-dispatch-id), on a first call and on every repeat.
   Then write the hold, if it isn't there, and let go of the session id's lock.
5. Write each record that's missing, in the order of the picture above, and leave the others
   as they are, with one exception for the authority record below. A record that exists with
   another dispatch id is an error that names it, found before the hold is written. The
   lineage entry is written once, with the session id in it. A mapping for this session and
   instance that a hook wrote, or that has no dispatch id, keeps its fields and gains the
   origin `dispatch` and the dispatch id. The mapping is written under the session store's
   lock, after looking there once more. It's an error if this session is now mapped to another
   instance or another dispatch id, or if another session has this dispatch id.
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
finishes it. Nothing marks a registration as half finished. It's finished when the hold and
the four other records are there with one dispatch id, and only registering again looks at
that. `niwa sessions` shows a half-finished one as held by its program, like any other, with
the row built from the hold while there's no mapping. So a program starts the session only
after a call that succeeded. Registering while the session runs in the program is allowed, and
answers `yes`.

`HoldRestored` is set when there was no hold and the session already had a mapping for this
instance. That's also so after someone cleared the hold on purpose, since niwa can't tell
the two apart, and for a session a hook made that was never registered. The hold then starts
at the new time.

The authority record has no named authority, no role, no parent and the level `strict`. It
says outright, with a source for each, that dispatching is withheld and that the session
holds no tool server, because niwa reads a record that leaves them out as allowing dispatch
and holding every declared server. That's narrower than what a review `niwa watch` starts
gets by default, which may dispatch and holds the declared servers. A person can widen the
level and the named authorities with `niwa authority change`, within the machine's and the
workspace's limits. That command can't change dispatching or tool servers. The call has no
field to ask for more, and an existing record isn't touched, so a session that registers
itself again gains nothing. That's why registering is open to agent sessions.

The workspace's copy of the authority record is the one that decides, so niwa never fills it
from the instance's. When the workspace's copy is missing, niwa writes a new record with
nothing in it but the above, there first and then in the instance. It replaces an instance's
copy with the same dispatch id. The gate and `niwa authority check` already take a record
with no workspace copy as unusable, and the new record gives nothing. When only the
instance's copy is missing, niwa writes it back from the workspace's.

The launch record is what `niwa resume` needs after a clear. The first registration builds
it from what the prepare call settled. niwa reads that file only when the session has no
mapping, isn't running and has no transcript, so before its first start. Where niwa can't
tell, it doesn't read the file.

An instance the prepare call didn't make, such as one from `niwa create`, can be registered
too. It lacks what that call leaves: the launch settings, the model and the program's plugin
folders. Its launch record has only the ids, the agent, the name and the tool server limits
below, and the answer has a warning that says so. The same goes for a session that has
already run, and for a repair of one whose record was lost.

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
   follows: the session's mapping, lineage entry, launch record and authority records stay,
   `niwa resume` can start it, and the next pass may remove the folder if its work is pushed.
   After `--unverified` it says that both wait until niwa can tell again, as held sessions
   has it. In Go and JSON those sentences are in the warnings.

A program could start its session between steps 3 and 4 of clearing. The hold is then gone
while the session runs, and held sessions' own rule protects the folder until it ends.

#### Checking the dispatch id

This comes before anything is written. The id ties a session to its authority, and a session
can write the files inside its instance.

- If the session's mapping has the origin `dispatch` and an id, the id must be that one.
- An id niwa has just made needs no check.
- In every other case, a mapping that a hook wrote included, it's an error if any of these
  holds:
  - another session's mapping has the id, or a mapping can't be read;
  - the lineage entry or the launch record for the id names another session, another
    instance or no session, is of a later version or can't be read;
  - the workspace's authority record for the id is of a later version, can't be read, or
    holds an authority, a role, a pass-on right, a later change, a level wider than
    `strict`, the right to dispatch or any tool server, stated or by leaving the field out.
    It may hold those when the id's lineage entry names this session and this instance,
    since the grant is then the session's own.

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

The rest of the design holds whichever way these are answered.

- **Authority.** Until it's decided a registration records no named authority, the level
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
  `KOTO_DISPATCHER_ANCHOR`, `KOTO_DISPATCHER_PREFIX`, `KOTO_ANCHOR`, `KOTO_WAKE_WATCHER`,
  `KOTO_WAKE_WATCHER_ON` and `NIWA_REAP_KEY`. A later answer sets the first two, as
  `niwa dispatch` does.
- **The permission mode of a person's own launch.** Until it's decided a registration records
  no mode, no call reports one, and `niwa resume` after a clear uses Claude Code's default.
  A later answer has the launch record to put it in.
- **Force once nothing runs.** Until it's decided force never deletes a registered folder.
  The other answer changes the force cell for `niwa destroy` and `niwa reset`, and one
  condition in the removal code.

### What the launch call has to change

- It drops the holder record, its unfinished state and the pass that clears one.
- Registering takes a path, not the value that preparing returned. So preparing leaves what
  it settled (settings, model, name, the program's plugin folders) in a file in the
  instance's `.niwa`, which registering turns into the launch record and then deletes. The
  file's name joins the list of niwa's own files in `internal/removal`, so one left behind
  doesn't keep a folder.
- The pending marker gains the dispatch id that preparing chose. Today it holds only a time,
  and registering reads a marker without an id as having none.
- The program's plugin folders go into the launch record, whose `environment` already has
  `plugin_dirs`. Nothing else in the holder record lacked another home.
- Building a later start reads the hold for the program and copy, and the launch record for the
  rest.

### What later work reads

niwa doesn't ask a program anything yet. Finding which program to ask, and which copy, takes
the hold's two fields. An address to reach it would be a new line, which this feature's reader
ignores.

An instance has one session, and this design assumes that a resumed conversation keeps its
session id. If one comes back under a new id, registering that id is refused with
`instance-in-use`. A call that replaces an instance's session could be added later without
changing the hold's format.

### Facts to check on a real Claude Code

These come from Claude Code, and niwa's tests use a stand-in, so they can't show them. Nobody
has checked them.

| Fact | If it's wrong | Check before |
|---|---|---|
| A `claude -p` process started with `--session-id` or `--resume` writes a process record with that session id and its start, on Linux and on macOS | niwa answers `no` or `unknown` while it runs | a program relies on `no` |
| A program's `--resume` goes on under the same session id | niwa answers `no` for the old id, since such a session has no job entry, and refuses the new one | a program resumes a registered session |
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
remakes. Damaged holds are tested in four forms: a bad program line, a file cut short, one
over the size limit and one that can't be opened.

### Phase 2: the calls

`internal/registration`, the two exported calls and the two shell commands. Tests stop the call
after each write and make each write fail, then run a reap, the listing and the call again.
Others put another session's dispatch id in each file inside the instance that can supply one,
for a session with no mapping, one with a mapping a hook wrote and one registered before, and
expect the error and no changed record. The same is tested with that id's authority record of a
later version and unreadable. Another has two calls register one session in two instances at
once.

Deliverables:
- `internal/registration`, the exported package, `internal/cli/sessions_register.go`
- critical end-to-end scenarios in `test/functional/features/`

### Phase 3: the guide and the older release

A guide page for programs and one section for people who find a held folder. A test downloads
the v0.67.15 binary, checks its checksum, and runs the unforced removals over a registered
folder and its twin.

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
its authority record: files inside the instance can supply it, and a session can write those.
So unless a mapping with the origin `dispatch` already names the id, niwa checks it against
the workspace's records before it writes anything, as [Checking the dispatch
id](#checking-the-dispatch-id) says. An id that belongs to another session, or whose records
can't be read, is an error. The gate goes on reading the workspace's copy of the authority
record, and that copy is never made from the instance's.

**Planting launch settings.** The file the prepare call leaves names settings and plugin
folders, which decide what code a later `niwa resume` loads. A session can write that file too,
and register itself. So niwa reads it only for a session with no mapping, no transcript and no
running process, requires a regular file of mode 0600 owned by the person, and deletes it
afterwards. For any other session it deletes the file unread and says so. Resume keeps its own
checks on plugin folders. The file may hold what the program put in its settings, so no refusal
or log prints its content.

**Hostile text in a hold.** The names, ids and time each have a strict form, and a field that
breaks it is left out of every output, so no control character reaches a terminal and no line
is forged. At most 1,024 bytes are read. The file is opened without following a link and
without waiting, so a link, a pipe or a device is only a damaged hold. The clearing command
that niwa prints uses the session id if it's well formed, and the quoted instance name if not.
A hold can only make niwa refuse: no path or command is ever read from it.

**Writing outside the instance.** The instance has to be one the named workspace lists, and its
`.niwa` a real folder of the same person. The hold is linked into place, which fails if a file
or link is there.

**Ending someone's hold.** The shell command refuses running sessions and, for now, every
agent session. An
agent that hides its environment and its parent process, calls the Go library, or deletes
the file gets past that. The loss is limited: the folder is then judged as a finished
session's, and unpushed work still keeps it. `--unverified` never gets past a session niwa
sees running.

**Blocking others with a hold.** Any program or agent can register a finished session, after
which it can't be removed, resumed or retasked. Its work and grant are untouched, the
listing names who did it, and a person clears it with one command. Many such holds could
fill the disk. niwa's free-disk check still refuses new launches first, and the listing
shows each hold's age. A background worker that writes its own hold by hand makes `niwa
stop` and force refuse it while it runs. The refusal names the process. A person ends it
with Claude Code or the system's own tools, and then clears the hold.

**Removals that race a registration.** Removals read the hold again under the instance lock
right before deleting. An older niwa may read it only once, earlier. A folder registered in
that moment, while an older niwa is already removing it, can be lost.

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
- A program that loses its copy id can't take its sessions back.
- For now, a session that launched another can't clear its hold, and neither can a program
  that uses the shell command and was started by an agent session.

### Mitigations

- The listing and every refusal name the program, how long it has had the session, and the
  command that clears it.
- The program registers again at each start, which puts a deleted hold back and says so.
- The guide names what older releases still do, and says to update niwa before using a program
  that registers.
- A person can clear any hold without knowing the copy id, and the program registers again.
- The Go call has no agent-session check, and a program can also be started another way.
