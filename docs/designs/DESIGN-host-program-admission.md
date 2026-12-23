---
schema: design/v1
status: Proposed
problem: |
  niwa gives a launch a person's authority only when it finds a controlling
  terminal and no agent above it. A desktop app or a scheduled script has no
  terminal, and to niwa it looks the same as a process an agent left behind.
  niwa needs evidence that can stand in for the terminal: which program is
  calling, and that a person said it acts for them. Both have to be read from
  places the caller doesn't control, and both have to reach every path that
  decides what a launch or an authority change may hold.
decision: |
  niwa keeps a list of programs a person admitted, and one new decision that
  every launch and authority change asks. An app is recognised by the file the
  kernel says it runs from; versions tsuku installed count while tsuku's record
  matches, and contents are compared where agents work. A script is recognised
  only when niwa starts it: niwa runs sealed contents and marks its own
  process. A recognised program's request counts as the person's, under the
  same ceilings, and the records and a log name the program. A person admits at
  a terminal or in a window niwa opens, and the gate keeps agent sessions from
  writing the list.
rationale: |
  An app needs no change and no new yes at each update, and a script gets the
  stronger check that starting it through niwa allows. Asking one decision
  everywhere closes the gap in which a launch's share and its record disagree.
  Keeping the caller's kind as a person lets older niwa versions read every
  record. An app's admission isn't proof of who is calling, and the design says
  so; stronger choices would ask the person more often without changing that.
upstream: docs/prds/PRD-host-program-admission.md
decision_provenance: inline-resolved
---

# DESIGN: host-program-admission

## Status

Proposed

## Context and Problem Statement

Three facts decide today whether a caller is a person: no caller key or agent
variable is set, no process above it is an agent, and it has a controlling
terminal. An app and a scheduled job pass the first two and fail the third. So
does a process an agent detached, which is why niwa gives none of them any
authority. To tell a person's program apart, niwa needs a fourth fact, and it
has to come from outside the caller.

**Which program is calling.** The operating system knows which file a process
runs from. Linux and macOS give that differently, and neither answer covers a
script: the kernel sees the interpreter, and the script's path is only an
argument the process chose for itself. An app's file can also be replaced while
the app is open, and tsuku puts each version of an app in a folder of its own,
so one path isn't enough to follow an app through updates.

**What the person said.** The yes has to be stored where niwa can trust it as
far as it trusts its own configuration, and it has to be given in a way that
the program and an agent can't imitate from where they normally run. A person
who never opens a terminal has to be able to give it.

**Where the answer goes.** niwa works out its caller twice in one dispatch. One
piece of code sets the authority the session may hold. Another writes the
launch record and decides the right to pass an authority on. The machine-wide
switch reaches only the first, so a launch it lets through holds a person's
share while its record says the caller is unknown. `niwa authority change` uses
the second piece and ignores the switch. niwa's library will need the same
answer when it can launch. A rule added to one of these would leave the others
wrong.

The parts of niwa this touches are the code that places a caller
(`internal/callerplace`), dispatch and `authority change` in `internal/cli`,
the authority and lineage records, the gate's list of protected paths, and the
library's root package. The design adds one package for the admissions
themselves, and the commands a person uses.

## Decision Drivers

From the requirements:

- **Only the person admits.** At a terminal with no agent above, or by a yes in
  a window niwa opens. A no holds back further windows for 24 hours.
- **An app needs no change.** It's recognised by the file it runs from, across
  updates at the same path and across the versions tsuku installed. In places
  agents edit, its contents must be the admitted ones.
- **A script's contents are what's admitted.** Its arguments, interpreter,
  starting folder and environment are fixed too.
- **An agent above always wins,** and a session's own key always means that
  session.
- **The person's standing and no more.** The same share, ceilings and right to
  pass on, for launches and authority changes only.
- **One rule** for niwa's command and its library, with the same reason words.
- **Every use names the program,** in the records and in a log written before
  anything is created.
- **When niwa can't tell, nobody is admitted,** and the answer says why.
- **Older niwa versions keep working** on the same machine, and read what an
  admitted program started with the same authority or less.
- **Quick:** at most 50 ms more on a launch with 100 admissions on file, and
  150 ms for an app from tsuku, whose records niwa has to read.

From the code as it stands:

- Release builds have no cgo, so every system call has to be made from Go.
- The new package can't sit in the way of the library work now under way. It
  holds the logic, and the library's root package only calls it.
- Several records refuse a kind of caller they don't know, and one reader
  refuses a launch record with an unknown field. New facts have to go where
  older readers pass over them.
- The gate runs before each tool call under a 1.5 second limit, so it can read
  a small file there and can't hash programs.
- The word *admission* already names the free-disk check in the code, the
  configuration, a flag and a log. New names have to avoid it.
- The owner prefers simplicity over strength. Where two options differ mostly
  in how hard they are to get round on purpose, the simpler one wins.

## Considered Options

### Decision 1: Which app is calling

Resolved inline.

niwa has to tell an admitted app from every other program, using only what the
system says about the calling process. The answer has to survive an app's
updates, the version folders tsuku makes, and an agent that edits the app's
file in a repository. The calling process is niwa's parent for the command and
niwa's own process for the library.

Key assumptions:

- On macOS, moving a new file over an old one updates the new file's change
  time. A check on a Mac confirms it before that part is built.
- tsuku keeps the form of its state file. If it changes, apps from tsuku stop
  being recognised until niwa learns the new form, and the answer says so.

#### Chosen: the file the kernel says it runs from

niwa asks the kernel which file the caller runs from, and compares it with the
admitted path.

- **Linux.** niwa opens the caller's `/proc/<pid>/exe` once and reads
  everything from that descriptor. If the file's link count isn't zero, it must
  be the same file as the one at the admitted path. If the count is zero, the
  file was replaced or removed while the app ran. The link still gives the path
  it was started from, and that has to be the admitted one. niwa never decides
  this from the word the link's text ends in, since a file can have that name.
- **macOS.** niwa asks through the `proc_info` system call, whose answer comes
  from the kernel's own record of the process. A file that was moved over the
  old one gives the admitted path. A deleted one gives an error, and the answer
  is to restart the app.

niwa reads the caller's start time before and after, so a process id that was
reused in between is never taken for the caller.

**Versions from tsuku.** When the admission is for an app tsuku installed, niwa
reads tsuku's state file and compares the calling version's record with the one
it kept. It does so for the admitted version as for any other. If the record is
missing, differs or can't be read, the app isn't recognised. That's safe to be
strict about: tsuku replaces the file in one step, so a reader never sees half
of it. The file is about 3 MB on a busy machine. One of 5.8 MB took about 70 ms
to read on a fast machine (measured), so only these apps pay for it, and they
have a time limit of their own.

**Where agents edit.** If the app was inside a git working tree or a niwa
workspace when it was admitted, or is in one now, the running file must also be
the one at the path, and its contents must match. The admission keeps the first
of those as a mark. Without it, an app could be edited while its folder counts
as such a place and be recognised once it no longer does. On Linux niwa hashes
the open descriptor. On macOS it can't open the running file, so a file whose
change time is later than the app's start counts as "can't tell", and the
answer is to restart the app.

#### Alternatives Considered

**Exact contents for every app.** Nothing but the admitted build would count.
Rejected because each update would need a new yes. It's one of the choices put
to niwa's owner, and the requirements say what changes if it's picked.

**The path in the caller's arguments, or in macOS's `kern.procargs2`.** niwa
reads the second today when it looks for agents. Rejected because both are
memory the process can write.

**A version folder's name alone.** Any folder named like the app would count.
Rejected because tsuku's record costs one file read and says much more.

**The code signature's hash on macOS.** It would settle which file is running
there. Rejected for now: we haven't confirmed that one process may read
another's, and restarting the app is a small thing to ask.

### Decision 2: How a script is started and recognised

Delegated to /decision.

An interpreter reads its file while it runs, so a script run by its own path
runs whatever the file holds at that moment and not what niwa checked. The gate
doesn't refuse edits to an admitted script, so the check at the start is its
only protection. A later call then has to show that it runs below that start.
An argument list can't show it: it's true from the moment niwa is executed,
before niwa has checked anything.

Key assumptions:

- A niwa that is process 1 of a container is given every orphan there, so the
  start refuses. This follows from the kernel's rules and wasn't measured.
- A script that enters another process namespace can't read its own file again.
- `sh`, `dash`, `bash`, `python3` and `node` cover most personal scripts.
  Adding one is a row in a table.

#### Chosen: a sealed file in memory, and a mark niwa sets on itself

niwa reads the script once, checks those bytes, and writes them to a file that
exists only in memory. It then seals the file, after which no process can
change it, the script included. The interpreter opens it as
`/proc/<niwa's pid>/fd/<N>`. Nothing is left on disk.

After its checks, niwa puts a mark that stands for the admission in its own
command name. The kernel lets no other process write that name. A later niwa
command goes up its ancestors to the first niwa and asks two things: is it the
same program file as mine, and does its mark belong to an admission on file
now? "Starting a script" below has both procedures in full.

This works only on Linux.

#### Alternatives Considered

**The contents as an argument.** The least code. Rejected because bash and node
scripts that run only as the main program do nothing and report success. It
also has a 128 KiB limit and shows the text to other accounts.

**A private copy, run by path.** It works with every interpreter and keeps the
file's name. Rejected because the copy can still change while it runs, and it
needs a protected folder and cleanup.

**The memory file as an inherited descriptor.** Rejected because a bash script
that uses the same descriptor number and then runs itself again silently does
nothing, and Python and node programs it starts can't open it.

**Matching the start command's arguments.** Rejected because they're true
before niwa has checked anything.

**A record of running starts on disk.** Rejected because it needs cleanup after
a crash and says no more than the mark.

### Decision 3: Where the answer enters, and what the records say

Resolved inline.

One dispatch works out its caller in two places, and only one of them knows
about the machine-wide switch. Admission has to reach the share, the ceilings,
the right to pass on, the launch record and `niwa authority change` alike. The
records then have to name the program without breaking an older niwa on the
same machine.

Key assumption: an admitted program that calls from inside an instance's folder
is held to that instance's cap, as a person there is.

#### Chosen: one decision, asked once, and still a person

A new function wraps today's placement and adds admission. Dispatch and
`authority change` ask it once and use its answer everywhere. Every other
command keeps calling today's placement, so an admitted program gains nothing
there.

A recognised program's caller is recorded with the kind `person`, since that's
whose launch it is. The program's name goes in new optional members that older
readers pass over, in the lineage entry and the authority history. The
session's authority record gets one too. The launch record gets no new member,
and its evidence phrase names the program and the person.

#### Alternatives Considered

**A new kind of caller.** Clear to read. Rejected because an older niwa refuses
launch records, holds, session state, retire marks and releases that carry a
kind it doesn't know.

**Teaching today's placement about admission.** One small change in one place.
Rejected because every command that asks "is this a person?" would then say yes
to the program, removal included.

**Extending the switch's code.** It already lets a caller without a terminal
through. Rejected because it reaches one of the two paths and can't say which
program it was.

### Decision 4: Where admissions and the log are kept

Resolved inline.

The admissions are as sensitive as the ceilings: whoever writes them decides
who counts as the person. An older niwa will run on the same machine, and the
gate has to know which program files to protect.

#### Chosen: a strict file of its own, and one folder for the rest

Admissions live in `~/.config/niwa/programs.json`. The log, the held-back
questions and the lock files live in one private folder, `~/.niwa/programs/`.
The gate refuses an agent session's writes to both. It also reads
`programs.json` and refuses writes to the apps whose contents aren't checked.
Where contents are checked, an edit already ends the recognition, so a refusal
would only stop agents from working on their own repositories.

#### Alternatives Considered

**A table in the machine configuration.** One file fewer. Rejected because an
older niwa drops what it doesn't know when it rewrites that file, so an
admission would vanish the next time it changed a setting.

**One file for each program.** Writing would need no lock. Rejected because a
listing would read a folder and need rules for stray files, with no gain at
this size.

**The log the switch writes today.** It exists. Rejected because its lines
name no program and no outcome, and nothing bounds it.

### Decision 5: How a person says yes

Resolved inline.

A person at a terminal can be asked there. A person with only a desktop needs a
window that the asking program can't answer. Release builds have no cgo, so
niwa can't draw one through a toolkit.

Key assumption: on macOS the dialog appears when the asking app runs in the
person's desktop session. The owner of a Mac starts that check.

#### Chosen: the system's own dialog program

niwa runs a dialog program from its fixed system path: `/usr/bin/osascript` on
macOS, `/usr/bin/zenity` or else `/usr/bin/kdialog` on Linux. The program and
the folders above it must belong to root and be writable by nobody else. The
question is a fixed text. What comes from the program is passed as plain text
with control characters removed. "No" is the default button. Anything but a
clear yes within two minutes leaves the program as it was. Only a no, or closing
the window, holds back the next one for a day.

#### Alternatives Considered

**The app asks in its own window.** It would look better. Rejected because the
program would be answering for the person.

**The system's password prompt.** An agent couldn't answer it. Rejected because
Linux needs a policy file only root can install, macOS needs cgo, and the
owner asked for simplicity over strength.

**A check that the display belongs to the person's desktop.** It would catch an
app that shows niwa's question on a display of its own. Rejected because it
narrows that and doesn't end it, and a program that goes so far runs as the
person's user and could write the admissions file itself.

## Decision Outcome

niwa asks one question for each launch and authority change: whose request is
this? Today the answer is a session, a person at a terminal, or unknown. This
design adds a program the person admitted, and that answer counts as the
person's, with the program's name in the records.

An app is recognised by the file the kernel says it runs from. If tsuku
installed it, tsuku's record for that version must match the one niwa kept, so
an update needs no new yes. If agents work where it lives, its contents must
match too. A script is recognised only when niwa starts it by name. niwa runs a
sealed copy of the checked contents and marks its own process, and calls to
niwa's command below that process count as the script's.

A person admits a program at a terminal, or an app opens niwa's own window and
the person answers there. Admissions are kept in one strict file that agent
sessions can't write. Every use of one leaves a line in a log, written before
anything is created.

The parts depend on each other in one direction. The store knows nothing of
callers, the matching knows nothing of launches, and `Decide` is the only thing
dispatch, `authority change` and the library ask. Agent evidence comes before
any admission in it, so an admission adds standing only to a caller that no
agent is above.

We accept that an app's admission is weaker than a script's. niwa sees which
program it was called as, and that isn't proof of who is calling. The other
choices ask the person again at each update or each start. Which of them niwa
takes is the owner's choice, and the requirements say what each would change.
This design is written for the first: apps as their installer left them, and
scripts unchanged.

## Solution Architecture

### Overview

A new package, `internal/hostprogram`, holds everything about admitted
programs: the store, the log, how a caller is matched, how a script is started,
the window, and the one decision. `niwa program` and the library's root package
are thin callers of it. Dispatch and `authority change` ask it who is calling.

### Components

| Component | What it does |
|---|---|
| `internal/hostprogram/store.go` | reads and writes `programs.json` |
| `internal/hostprogram/log.go` | appends to the log, and rotates it |
| `internal/hostprogram/caller.go` and `caller_{linux,darwin}.go` | the caller's running file, from the kernel |
| `internal/hostprogram/kinds.go` | which files can be admitted: app, script, or refused, and why |
| `internal/hostprogram/match.go` | an app against the admissions; whether a path is where agents work |
| `internal/hostprogram/tsuku.go` | tsuku's records in the form that's compared |
| `internal/hostprogram/script.go` | interpreter lines, the start, and the match of a call below one |
| `internal/hostprogram/decide.go` | `Decide`, the one decision |
| `internal/hostprogram/ask.go` | the question at a terminal and in a window |
| `internal/cli/program*.go` | the `niwa program` commands |
| `internal/cli` dispatch and `authority change` | use `Decide` in place of their own placement |
| `internal/lineage`, `internal/authority` | the optional members that name the program |
| `internal/clidoc` and its guide | the new reason words, and the `--json` answers |
| `internal/gate` | the paths of apps whose contents aren't checked, among the protected ones |
| the library's root package | an app's own state, and its requests for the window |

### Key Interfaces

**The decision.**

```go
package hostprogram

type Request struct {
    Placed        attribution.Attribution // today's placement of this caller
    Caller        Caller                  // Parent for the command, Self for the library
    Own           bool                    // the caller says the request is its own
    MustName      bool                    // the library: nobody named means no authority
    AsksAuthority bool                    // it names an authority, a level or a pass-on right
}

type Decision struct {
    Place   attribution.Attribution // what dispatch and the records use
    Program *Program                // set when an admission was used
    Path    string                  // the calling program's file, when niwa could read it
    Refused bool                    // the request must go no further
    Reason  string                  // why no admission was used, one word
    Message string                  // for a person
    Command string                  // what the person must run, when there is one
}

type Program struct {
    Name, Path, Kind string // Kind is "app" or "script"
    Person           string // the account's name in the user database
}

func Decide(ctx context.Context, r Request) Decision
```

`Decide` goes in this order and stops at the first that applies:

1. **A caller key.** One that matches a session means that session. The
   command's placement takes the key from the environment, as today. The
   library's takes it from the request, because a host's own environment isn't
   a session's. A key that matches none is refused when no agent is above the
   caller. With an agent above, dispatch does what it does today: the launch
   goes ahead and holds nothing. "Where a key is looked up" below says who the
   refusal reaches. With no agent above, a key together with `Own` is refused
   first.
2. **An agent**, by a variable in the environment or a process above. The
   request has no standing, as today.
3. **A process above that can't be read.** No admission is used.
4. **Nobody named, in the library.** With `MustName` set and neither a key nor
   `Own`, the request has no standing, whatever the terminal or the
   machine-wide switch says. One that asks for authority is refused with
   `asker-not-named`, admitted or not.
5. **An admission.** A recognised script gives kind `person` with the program
   set. A recognised app does too when `Own` is set. When it isn't, the
   admission isn't used. A request that asks for authority is then refused with
   `asker-not-named`, unless the caller has a terminal or the machine-wide
   switch still lets it through.
6. **Today's answer:** a person at a terminal, or unknown without one.

Step 5 also runs for a caller that has a terminal, so that an app a person
opened from one is still named in the records when it says who asks. There, a
damaged store changes nothing: the caller is a person either way.

**What it wraps.** `Decide` doesn't place callers itself. Each command hands it
the placement it uses today: dispatch from `PlaceWithSessionRecord`, and
`authority change` from `Place`. The two differ only in how they name an
agent's session, so neither command changes for an agent.

Dispatch also works out a `callerSession` for its cap, and that one marks a
caller without a terminal as unattended. When `Program` is set, dispatch clears
that mark, as `attended()` does for the switch today, and the switch isn't
asked. When it isn't set, the switch is asked as before. The decision then
replaces the two calls dispatch makes to its own placement: one for the right
to pass on, and one for the launch record. In `authority change` it replaces
the single call.

**Where a key is looked up.** Only in the workspace the request is for, as
today. The refusal of a key that matches no session there, with no agent above,
is new: today such a launch goes ahead and holds nothing. It reaches two
callers whose key was once right, and the message has a line for each:

- *A program that passes on a session's request for another workspace.* The key
  is real, and this workspace doesn't know it. The message says that a
  session's request can only be made in that session's own workspace.
- *A person whose terminal still holds an ended session's key.* The message
  says to open a new terminal.

Refusing is better than going ahead with nothing, because in both cases the
caller expects a standing the launch wouldn't have.

**Where dispatch uses it.** The answer is worked out once, before anything is
created, and passed to the authority cap, the pass-on check, the launch
record, the lineage entry and the limit on permission modes. A recognised
program takes the same path as a person at a terminal: the share for a session
with no parent, both ceilings, no parent session, and no dispatcher whose mode
could limit the launch's.

**Saying who asks.** `niwa dispatch` and `niwa authority change` gain
`--own-request`, which sets `Own`. An app that wants its admission used gives
it, or passes on a session's key. The flag gives nothing by itself. An
unadmitted program and a caller below an agent get what they get without it,
and a person at a terminal never needs it. The flag and a key contradict each
other, so with no agent above the caller, a request with both is refused with
`asker-conflict`, before the key is looked up. Below an agent the flag is
ignored, and the key decides as it does today.

An app that names nobody keeps today's answer. Launches that apps make now go
on working after the app is admitted, and an app never gets the person's
default share by accident. No record of which programs host sessions is needed
for this. By the command, that answer is:

- *Without a terminal,* no authority and the level `strict`, which is what such
  a launch gets today.
- *On a machine that lists `dispatch` in `unattended_person_commands`,* the
  person's, until that entry ends.
- *From a terminal,* the person's, as for anything run there.

The library has neither exception. An app opened from a terminal may not know
that it has one, so there a launch that names nobody always gets no authority
and `strict`. One that says it's the app's own goes on through the steps above.

**The permission mode of a launch that names nobody.** The limit on permission
modes holds a caller without a terminal to `default`, because niwa can't tell
it from a process an agent left behind. A launch that names nobody is such a
caller. Only `default` and `plan` count as within `default`, so:

- its session starts in `plan` when the settings say `plan`, and otherwise in
  `default`. A setting of any other mode becomes `default`, `auto` and
  `dontAsk` included, which niwa can't order against it
- asking for any other mode is refused
- it can't start a Codex session, which it can today, because niwa can't
  compare Codex's sandbox with a permission mode

In the library this holds from a terminal too.

A launch that rests on an admission is held as a person's would be. Outside a
dispatched instance that means it follows the settings. Inside one, the mode of
the dispatch that made the instance limits everyone, a person at a terminal
included. A launch that carries a session's key is held to that session's mode,
and inside a dispatched instance to that instance's as well. If the session's
launch record is missing or can't be read, its mode counts as `default`.

**Reasons.** One word for each, the same in the command and the library:

| Word | When | What the person does |
|---|---|---|
| `program-not-admitted` | no admission has this path | admit it, or start it with `niwa program start` if it's an admitted script |
| `program-changed` | contents, or tsuku's record, differ from what was admitted | admit it again |
| `program-unrecorded` | tsuku's record for the calling version is missing or can't be read | install it again, or update niwa |
| `program-restart` | niwa can't tell which file is running, or the app runs from a removed version or from the trash | restart the app |
| `programs-unusable` | the admissions file, one admission in it, or the home isn't what it should be | the message says what to repair, and names `HOME` or `XDG_CONFIG_HOME` when that's the cause |
| `asker-not-named` | an admitted app, or any program through the library, asks for authority, or changes one, and doesn't say who asks | add `--own-request`, or pass the session's key; the message names both |
| `asker-conflict` | no agent is above, and the request carries a session's key and says it's the program's own | the program has to say one |
| `agent-above` | an agent's process or marks are above the caller, and it isn't identified as a session | start the program outside the agent's session |
| `caller-key-unknown` | a key that matches no session in this workspace | a person opens a new terminal; a program asks in the session's own workspace, or corrects the key |
| `caller-unplaced` | a process above can't be read (today's word) | start it another way |

niwa sees only an interpreter when a script is run directly, so it can't tell
an admitted script from another program there. The message names both steps.

*Until scripts are released,* the message names only the step for an app, and
keeps today's words on the switch and on running from a terminal. `admit`
refuses a script with `program-kind`. It says that a later release brings
scripts, and that until then the job runs from a terminal, or through the
switch on a machine that has it set. `niwa program start` doesn't exist yet.

Below an agent, a launch's own messages stay as they are today; `agent-above`
is what `status`, `ask`, `admit` and `withdraw` answer there.

Admitting and starting use two of today's words and add eight:

| Word | When |
|---|---|
| `person-only` | admitting or withdrawing without a terminal (today's word) |
| `failed` | the log line or the store couldn't be written (today's word) |
| `program-kind` | a file that can't be admitted; the message says which kind |
| `program-name-taken` | another admission holds the name |
| `declined` | the person said no, now or in the last 24 hours |
| `no-answer` | the window ran out after two minutes |
| `window-busy` | a window is already open, or this program's last one ended without an answer a moment ago (one minute, or three when the program ended with its own window open) |
| `window-unavailable` | no dialog program, no desktop, or an error |
| `platform-unsupported` | niwa can't rely on its own running program here |
| `program-start-unsafe` | the start already had children, is process 1, was given arguments, or couldn't seal the contents |

**The commands.** All under one noun, `niwa program`:

| Command | Who runs it |
|---|---|
| `admit <path> [--name <name>] [-- <argument>...]` | a person at a terminal |
| `withdraw <name>` | a person at a terminal |
| `list [--json]` | anyone |
| `status [--json]` | a program, about itself |
| `ask [--withdraw] [--json]` | an app, about itself; opens the window |
| `start <name>` | a scheduled job, or anyone |

`status` and `ask` take no path, so a program can't name another file.

`list --json` gives each program's name, path, kind and time, `file` (`present`
or `missing`), `contents` (`unchanged`, `changed` or `not-checked`), and for an
app from tsuku `versions`, the ones that count now. `status --json` gives the
members of `ProgramState` below, and `accepts`.

**Telling whether niwa knows the flag.** `accepts` lists what an app may pass
to this niwa; `own-request` means that both commands take `--own-request`. It's
there whether or not the program is admitted. An older niwa has no `program`
command, and refuses the flag as a usage error, so an app that gets no
`own-request` from `status` launches without the flag. No version number has to
be compared.

**Which files can be admitted.** A file that starts with `#!` is a script, and
its interpreter line has to be in the table under "Starting a script". Any
other executable is an app, unless it's one of these, which are refused with
`program-kind`:

- *An interpreter or a shell.* The file's name, with a version number at its
  end left out, is on a fixed list, or the file is the same one as a program
  in a system folder whose name is. The list holds the common shells, `python`,
  `node`, `deno`, `bun`, `ruby`, `perl`, `php`, `java`, `lua`, `env`, `busybox`
  and `osascript`.
- *niwa itself.* The same file as the running niwa, or one named `niwa`.
- *A path made for one start.* On Linux, a file on a mounted app image. On
  macOS, a file under the folder the system uses to run a downloaded app from
  a random place.

The guide lists them all.

**Names and replacing.** A name has at most 64 characters. For an app tsuku
installed it's the tool's name, and otherwise it comes from the file's.
`ask` takes no name, so an app can't suggest one. In the window, a
taken name gets `-2`, `-3` and so on, and the dialog shows the result. Admitting
a path that's on file, or another version of an app tsuku installed that has
the same tool and place inside its folder, replaces that entry. The question
then shows what changed: the contents, the script's arguments or interpreter,
or the members of tsuku's record that differ.

**The library.** Three calls, each a thin wrapper. Their names and shapes are
settled with the library's owner before they're built:

```go
type ProgramState struct {
    Admitted                 bool
    Name, Path, Kind         string
    Reason, Message, Command string // set when it isn't admitted
    WindowReason             string // why no window would open now, or empty
    WindowAfter              time.Time // from when one would, when niwa knows
    Warnings                 []string
}

type ProgramOptions struct {
    NiwaPath string // the niwa program, for the command in Command
}

func ProgramStatus(ctx context.Context, opts ProgramOptions) (*ProgramState, error)
func AskToAdmit(ctx context.Context, opts ProgramOptions) (*ProgramState, error)
func AskToWithdraw(ctx context.Context, opts ProgramOptions) (*ProgramState, error)
```

- *Answers and errors.* Not admitted, declined and no window are answers: a
  state with its reason, and no error. An error means the call couldn't finish.
  It's the library's own error type, and it wraps the context's error when the
  context ended.
- *A withdrawal that couldn't be logged* succeeded, and says so in `Warnings`.
- *Time.* When the context ends, a call closes its window and returns within
  two seconds. That isn't a no.
- *Side effects.* The calls write nothing to the process's output, and leave its
  environment and working folder alone.

`WindowReason` holds `agent-above`, `declined`, `window-busy` or
`window-unavailable`, so an app can leave out a button that would do nothing.
`status --json` has the same members.

The library's launch call will build a `Request` and call `Decide` once, before
it creates anything. Its authority request gets a member that says who asks,
with three values. *Not said* is the zero value, and gives a session with no
grants and the level `strict`, admitted or not and with or without a terminal.
*The program itself* sets `Own`. *A session* carries its key. The library always
sets `MustName`. The guide says that a withdrawal after that decision doesn't stop the
session being made, and that the log can show an allowed launch whose session
never ran.

The library's reserved reason, `program-not-admitted`, is the word
above, and its authority request stops being refused. The library can't
recognise a call below a script, since its process doesn't run niwa's file. A
program the script runs gets `program-not-admitted` from it, and the message
says to use niwa's command.

**The store.** `.config/niwa/programs.json` under the account's home:

```json
{
  "schema": "niwa.programs/v1",
  "programs": [
    {
      "name": "bunki",
      "kind": "app",
      "path": "/home/me/.tsuku/tools/bunki-1.4.0/resources/bunki-core",
      "sha256": "...",
      "admitted_at": "2026-12-23T18:00:00Z",
      "admitted_by": "me",
      "admitted_via": "window",
      "contents_checked": false,
      "tsuku": {
        "home": "/home/me/.tsuku",
        "tool": "bunki",
        "place": "tools",
        "inside": "resources/bunki-core",
        "record": {},
        "checksums": {}
      }
    },
    {
      "name": "deps",
      "kind": "script",
      "path": "/home/me/bin/deps.sh",
      "sha256": "...",
      "interpreter": "/usr/bin/bash",
      "options": [],
      "arguments": ["--weekly"],
      "admitted_at": "2026-12-23T18:05:00Z",
      "admitted_by": "me",
      "admitted_via": "terminal"
    }
  ]
}
```

`path` is stored with its links resolved. `sha256` is kept for every program,
and is compared for scripts and for apps where agents edit. `contents_checked`
is the mark that an app was in such a place when it was admitted.

A read opens the file without following a link and checks it before parsing:
a regular file with one name, owned by the account, mode 0600, at most 1 MiB,
of a known schema, in a folder the account owns. If any check fails, no
admission is used. An entry with a member this niwa doesn't know, or a value it
can't accept, isn't used, and the others are.

While the file can't be read, the gate can't protect the apps it names. So a
repair doesn't bring the old admissions back: a person's next `admit` at a
terminal renames the unusable file to `programs.json.unusable` and starts a new
one, and the message says to admit each program again. The window doesn't do
this. A file of a newer schema isn't set aside; the answer is to update niwa.

A write takes the lock, reads again, and replaces the file through a temporary
one. It keeps every entry it didn't change byte for byte, so a newer niwa's
fields survive. Before replacing anything it puts the new content through the
checks a read makes, size included. If a read wouldn't accept it, the write is
refused with `failed`, the old file stays, and the message says to withdraw a
program first. A tsuku record is about 2 KB as a rule (measured), so 100
admissions take about a fifth of the limit.

The home comes from the system's user database. If `HOME` or `XDG_CONFIG_HOME`
would put niwa's configuration elsewhere, no admission is used. The message
names the variable, and says that admissions can't be used while it's set that
way.

**tsuku's records.** At admission, niwa looks for a folder above the program
that holds a `state.json`, with the program under `tools/<tool>-<version>/` or
`apps/<tool>-<version>.app/`, and a record of that tool and version. The
environment isn't asked. From the record it takes the tool's name, the steps,
the check after installing and the dependencies. It replaces the version, and
each dependency's own, wherever it stands as a whole number, and drops
checksums and sizes. Every other member is kept, so one that tsuku adds later
counts as a difference. The result is stored as `record`, up to 64 KiB, and a
larger one is refused with `program-kind`. It lets a later admission show what
changed. The admitted version's own checksums and sizes are kept beside it, as
`checksums`. They're compared only when that same version calls, and a
difference there is `program-changed` too.

At a call, a path of that shape for an admitted tool, with the same place
inside its folder, has its record put in the same form and compared. The state
file is read with a limit of 32 MiB. A record niwa can't read or doesn't
understand means the app isn't recognised, whichever version calls. At
admission, a program in a version folder without a complete record is refused
with `program-kind`, and the message says to install it again.

A version folder's name is the tool's name, a hyphen and a version that starts
with a digit. That keeps `node` apart from `node-gyp`. A version named another
way, such as `nightly`, counts only when it's the admitted one, and the gate
then protects that exact folder. Matching and the gate use the same function,
so no version counts that the gate doesn't protect. A version may hold only
letters, digits and `.`, `+`, `_`, `-` and `~`. One with any other character
doesn't count, so a version can't change the meaning of an address that niwa
compares.

**An app that was updated while it runs.** Its version's folder, and tsuku's
record of it, may be gone. The app isn't recognised then. But when the running
file is no longer at its path, or tsuku still holds another version that
counts, the reason is `program-restart` and not `program-unrecorded`. A file in
the account's trash folder, or in a volume's, gets `program-restart` too, and
neither `ask` nor `admit` takes it. This changes only the message.

**The log.** `.niwa/programs/programs.log` under the account's home, mode 0600.
One JSON object a line, with schema `niwa.programs.log/v1`: `time`, `event`
(`launch`, `authority-change`, `start`, `admit`, `withdraw`), `program`,
`path`, `person`, `asked`, `asker` (for an app `own-request`, which records what
the program said and no more), `outcome` (`allowed` or the reason), and for a
launch its `dispatch_id`. `asked` is cut at 512 bytes and `path` at 1,024, with
a mark where something was cut. The guide says that `program` is what niwa was
called as. A launch writes its line before anything is created,
and a second with the same id if it fails later. When a line would take the
file past 4 MiB, the file becomes `programs.log.1` and a new one starts, so the
newest 4 MiB are always there and the two never pass 8. If the line can't be
written, the launch, change, start or admission is refused with `failed`; a
withdrawal goes ahead and says so.

The same folder, mode 0700, holds the held-back questions (`asked.json`: path
or tool, admit or withdraw, why, and until when) and two locks, one for
the store and one held while a window is open. If `asked.json` can't be read,
no window opens and the terminal still works.

**Starting a script.** `niwa program start <name>` does this, on Linux:

1. Before starting anything, ask the kernel for this process's children, with
   `wait4(-1, WNOHANG|__WALL)`. Refuse if there are any, or if niwa is
   process 1.
2. Refuse an argument beyond the name, a niwa that isn't a static program (read
   from its own file's headers; release builds are static, so nothing is loaded
   into them), and a changed home.
3. Read the admission. Refuse if it's missing, unusable or not a script, or if
   the interpreter's file is gone.
4. Open the script, require a regular file of at most 1 MiB, and read it once.
   Refuse unless the bytes' SHA-256 is the admitted one.
5. Create a memory file with `memfd_create`, write those bytes, and seal it
   against writing, growing, shrinking and further sealing.
6. Walk the ancestors. With an agent above, or a process that can't be read,
   the script still runs, and niwa says that its calls won't count as the
   person's. Every later call walks again, so this decides nothing.
7. Write the log line, and refuse if it can't be written. A refusal in the
   steps above writes its own.
8. Write `niwa/` and the mark to `/proc/self/comm`, read it back, and refuse if
   it differs. The mark is the first 10 hexadecimal digits of the SHA-256 of
   the admission's name, path, contents hash, interpreter, options and
   arguments.
9. Set close-on-exec on every descriptor above 2.
10. Run `INTERPRETER OPTIONS /proc/<niwa's pid>/fd/<N> ARGUMENTS` in the
    account's home, with empty input, and niwa's own output and process group.
11. Wait with the memory file open. Pass TERM and HUP on. Catch INT and QUIT
    without passing them on, since a terminal sends them to both.
12. End with the script's status, or 128 plus the signal's number. Children
    still running are left alone, and their calls no longer count.

Its environment holds only `HOME`, `USER` and `LOGNAME` from the user database;
`PATH`, as the running niwa's folder and then `/usr/local/bin:/usr/bin:/bin`;
`LANG=C.UTF-8`; `NIWA_SCRIPT`, the admitted path; and the caller key and an
agent's marks when they're there. niwa builds it from nothing, so nothing else
from the caller reaches the script. The interpreter is the only program niwa
runs while it checks or starts a script; if a later version runs another, it
gets the same environment. A test sets other variables in the caller and
compares the script's whole environment with this list. Dispatch looks for the
agent's program on PATH, so a script sets PATH itself when that program is in
another folder.

These interpreter lines can be admitted:

| Name | Options niwa adds | Options taken from the line |
|---|---|---|
| `sh`, `dash`, `bash` | none | one word of the letters e, u, x |
| `python3`, `python3.N` | `-I` | one word of the letters u, B, E, s, S, I |
| `node` | `--preserve-symlinks-main` | none |

The line is `#!` and an absolute path, `#!/usr/bin/env NAME`, or
`#!/usr/bin/env -S NAME` with options. For `env`, niwa looks the name up in the
absolute folders of the person's PATH at admission, and keeps the file it
finds. Any other name or option, a variable set in the line, and a script over
1 MiB are refused with `program-kind`.

**Recognising a call below a script.** `Decide` asks this after it has found no
agent above and no admitted app calling:

1. Go up from the parent by today's walk, reading each process's file and
   command name inside its start-time check. A file that can't be read ends the
   search with no script.
2. A process is a niwa if its file is the caller's own, by device and inode, or
   if its file's name is `niwa`. Pass over any other.
3. The first niwa found decides. It must be the caller's own file, and its
   command name must be `niwa/` and ten hexadecimal digits.
4. That mark must be the mark of a script admission on file now.

| Case | Result |
|---|---|
| The start had children already | it refuses, and there's never a mark for them to use |
| niwa is replaced while the script runs | not recognised; the answer says to start the script again |
| Another niwa command in between | not recognised, since the first niwa has no mark |
| The admission is withdrawn, or replaced after an edit | not recognised, since no admission has that mark |
| A second admitted script started by the first | its calls are the second's, and never fall back to the first |

**What the records say.** The lineage entry gains an optional member:

```json
"program": {"name": "bunki", "path": "/.../bunki-core", "kind": "app", "person": "me"}
```

The authority history's entry keeps `by.kind` as `person`, takes a new `via`,
`admitted-program`, and gains the same member inside `by`. The session's own
authority record gains it as `started_as`, which its reader treats as optional
and an older one ignores. The launch record's attribution is kind `person`
with the evidence `as the program bunki, admitted by me`; the account's name is
cut at 64 bytes there, which keeps the phrase within its limit of 256.

`niwa authority show` and the notice a session gets about a change say "as the
program bunki, which me admitted" in place of "a person at a terminal". An older
niwa shows the older wording. No other launch's records change.

**The gate.** `PathEnv` gains, for each admitted app without
`contents_checked`, its file, and for one from tsuku also the tool's version
folders under `tools/` and `apps/` and tsuku's `state.json`. Scripts and apps
with the mark add nothing.

- *What's refused.* A write to any of these, and moving or removing one or a
  folder above it.
- *How paths are matched.* By name. The target is compared as written and with
  its symbolic links resolved, as the gate does for its other paths. A version
  folder matches by the function above. The gate never lists or walks tsuku's
  folders, because every check shares a limit of 1.5 seconds. So these folders
  don't go among the gate's protected trees, which it walks to find hard links.
- *Hard links.* A target that is another name for the admitted file or for
  `state.json` is refused. Other versions' files aren't compared, which is a
  known limit.
- *How it's lifted.* By no grant and no role. The person makes the change, or
  withdraws the program first. The message says so.
- *How the list is read.* Leniently: the gate takes the paths of any entry it
  can parse, so one from a newer niwa is protected too. It reads at most 1 MiB,
  and a test times that read at the full size, because it comes before every
  tool call: at most 100 ms on the continuous integration machine. If the file
  can't be parsed, nothing is admitted; the gate's log says the list couldn't
  be read, and other work isn't blocked.
- *tsuku's own commands* aren't refused, so an agent can still upgrade tools,
  admitted apps included.

The files that change are `internal/gate/protect.go`, `internal/cli/gate.go`
(which fills `PathEnv`), their tests, and the gate guide.

**The window.** The dialog runs with an environment niwa builds: the account's
home, a fixed PATH, the language, and on Linux the runtime folder
`/run/user/<uid>` and the display's name. The display's name is taken from the
caller only when it has the form of a local one. The text says the program's
name, path and kind, what the yes means, and for tsuku apps that later versions
count and where they come from. A path of more than 300 characters isn't shown
in a window; the answer gives the terminal command. kdialog reads text that
looks like HTML as HTML, so for it the text is escaped first. zenity is run
with `--no-markup`, and each backslash is doubled. osascript gets the text as
arguments, never as part of its script. Characters that change the direction of
text are removed with the control characters.

On Linux the dialog reads its settings from an empty folder niwa keeps in
`.niwa/programs/`, so its look and its modules are the system's. It's told where
the account's own display authority file is.

niwa writes the hold before it opens a window, for three minutes, so that a
program that ends early can't open another at once. When the window closes, the
hold becomes 24 hours after a no, one minute after anything else but a yes, and
nothing after a yes. A dialog program doesn't always tell the "No" button from
closing the window, and both are the person's act, so both are a no.

`niwa program ask` looks at its caller twice a second. When the caller has
ended, or niwa gets a signal to stop, it closes the dialog and records nothing.
It looks once more before it records a yes. In the library the window belongs
to the app's own process. If that process ends, nobody reads the answer, and the
dialog's own limit closes it within the two minutes. The dialog holds the
window's lock too, so no other window opens before it's gone, and the hold of
three minutes stays.

An app that wants to end `niwa program ask` sends it a stop signal (`SIGTERM`
or `SIGINT`), and niwa closes the window. If it kills niwa instead, niwa can't,
and it goes as when a library's process ends: the answer counts for nothing,
and the window may stay for up to two minutes. The guide tells apps this.

**What the person is told about permission prompts.** The window's text and the
terminal's both hold this sentence, from one constant, just before the
question:

> Sessions it starts follow the workspace's permission setting. In a workspace
> that skips permission prompts, they skip them too.

It's the same for apps and scripts, and it doesn't depend on any workspace's
setting at that moment, because an admission holds in all of them.

**The machine-wide switch.** In the apps release, today's code for the
`dispatch` entry stays as it is and prints nothing new. In the release that
brings scripts and the first minor release after it, the entry still works, and
prints the command that admits the caller. From the second it has no effect. A
constant names the release from which the entry has no effect, and the running
version is compared with it, so nobody has to remember to remove it. The name
stays in the accepted list, because one unknown name makes niwa ignore the
whole list. `destroy`, `reset` and `watch decide` stay as they are.

**A scheduled script that asks for authority today.** Without the switch it's
refused today, and it still is, now with `program-not-admitted`. With the
switch it goes on working until the entry ends, and is refused from then on.
`asker-not-named` never reaches it, because niwa sees only its interpreter and
no app's admission matches. The notice before the end and the refusal after it
both name the two steps: admit the script, then change the job's line to
`niwa program start <name>`. The release that brings scripts and the one that
ends the entry both say so in their notes. On macOS, where scripts can't be
admitted, the notice, the refusal and the notes never say to admit one. They say
that such a job has to run from a terminal, or call niwa from an admitted app.

### Data Flow

**An app launches a session.** The app runs `niwa dispatch --own-request`. niwa
reads the process above it, finds no key and no agent, reads `programs.json`,
and gets the app's running file from the kernel. The path matches. `Decide`
answers person, with the program. Dispatch checks the ceilings, writes the log
line, and creates the instance. The lineage entry names the program.

**A person admits the app.** The app calls `status`, gets
`program-not-admitted`, and shows its own explanation with a button. The button
calls `ask`. niwa checks that no agent is above and no hold is on file,
takes the window's lock and shows the dialog. A yes writes the log line and the
admission.

**A scheduled job runs a script.** Its line runs `niwa program start deps`. niwa
checks the script, seals its contents in memory, logs the start, marks itself
and runs the interpreter. The script runs `niwa dispatch`. That niwa finds no
agent above, finds the marked niwa, and matches the mark to the admission for
`deps`. The launch goes on as for an app.

## Implementation Approach

Each phase is one pull request with its own tests, and nothing before phase 4
changes what a caller gets. They ship in two steps:

- **Apps first:** phases 1 to 4 and phase 6, in one minor release.
- **Scripts later:** phases 5 and 7, in a later minor release. The feature is
  complete only then.

Phase 8 can go in either. The apps release waits for the last of its phases, so
no released niwa has admissions without the gate's protection. A test in phase 3
fails if a program can be admitted without it, and phases 5 and 6 add their own
way of admitting to that test. The switch's end is counted from the scripts
release. Before that, nothing tells a scheduled job to leave the switch, because
it would have nowhere to go.

### Phase 1: The store and the log

The two files, their checks, locks and rotation, with no caller yet.

Deliverables:
- `internal/hostprogram/store.go`, `log.go`, and the held-back questions
- tests for every check that makes the store or one admission unusable
- the test that a released niwa holds none of the tests' stand-ins

### Phase 2: Recognising an app, and the decision

Depends on phase 1. Nothing calls the decision yet.

Deliverables:
- `caller_linux.go`, `caller_darwin.go`, `kinds.go`, `match.go`, `tsuku.go`
- `decide.go`, with the rule on who asks
- the timing test
- tests that start small programs, replace them while they run, and compare
  tsuku records taken from real installs
- a check a person runs on a Mac: a moved, replaced and deleted running file

### Phase 3: The commands and the gate

Depends on phase 2. The gate's paths come in the same release as the first
command that can admit, so no admission is ever unprotected.

Deliverables:
- `niwa program admit`, `withdraw`, `list` and `status`, at a terminal
- their reason words and `--json` answers in `internal/clidoc` and its guide
- the gate's protected paths, their lines in the gate guide, and the timing
  test at the largest file
- the test that fails if a program can be admitted and the gate leaves its
  admission unprotected: it admits one each way niwa offers, then asks the gate
  about a session's write to the admissions file, the log and the program's
  file. For the admissions file it asks three times: by its full path, by a
  relative path from its own folder, and by a pattern that matches it. For an
  app whose contents are checked, it asks for the recognition to end after a
  change instead
- the refusal of a script, with what to do meanwhile
- the admissions file's path on the documented list of places to deny agents,
  with the test that it's there

### Phase 4: Launches and authority changes

Depends on phase 3, and on the limit on permission modes being merged.

Deliverables:
- `Decide` used by dispatch and `niwa authority change`; `--own-request` on both
- tests that the flag gives an unadmitted program nothing, and that an app
  naming nobody still launches, with no authority
- tests of the mode a launch naming nobody starts in, under each setting, and
  that it can't start a Codex session
- tests of the mode with an admitted app's working folder inside a dispatched
  instance, for its own launch and for one with a session's key
- tests of `Decide` as the library calls it, naming nobody, with a terminal
  beside without one, and with the switch set
- a test that a script under each interpreter on the list never gets
  `asker-not-named`
- the optional members in the lineage entry, the authority record and its
  history, and the wording that reads them
- a test that the last release's readers accept the records, and one that a
  launch with no program writes the same bytes as before
- a `@critical` functional scenario: admit, launch, withdraw, launch again

### Phase 5: Scripts

Depends on phase 4, and ships in the later release.

Deliverables:
- `script.go` and `niwa program start`; `admit` accepts a script
- tests for a script changed before and during its start, and for each case a
  call below one is refused

### Phase 6: The window

Depends on phase 3; can go beside phase 4, and ships in the apps release. The
guide's text on launches waits for phase 4.

Deliverables:
- `ask.go` and `niwa program ask`
- tests against a stand-in dialog program; no test opens a real window
- a check a person starts on each system, with a real window
- a guide for admitted programs, its part on apps:
  - the list of interpreters is fixed, and one it misses can be admitted as an
    app and then vouches for every script it runs
  - inside a dispatched instance an admitted program's sessions are held to that
    instance's permission mode
  - how an app checks `accepts` before it passes `--own-request`, and that it
    ends `niwa program ask` with a stop signal, not a kill
  - scripts come in a later release, and what to do meanwhile

### Phase 7: The switch and the guide

Depends on phases 4 and 5, so every caller the switch serves on Linux can be
admitted first. On macOS an app can, and a script needs a terminal. It ships in
the same release as phase 5.

Deliverables:
- the notice, and the release from which the `dispatch` entry has no effect
- a test of the notice and the refusal on Linux and on macOS, each naming only
  what works there
- a test that fails when `niwa program start` exists and the constant for that
  release isn't set, or isn't the second minor release after the one that
  brings it. The number is known only when the scripts release has its own, so
  the entry can neither end early nor stay for good
- the guide's part on scripts, which tells a script's author what differs
  under niwa: `$0` isn't the script's own path, a lock on it no longer stops a
  second run, files found through `NIWA_SCRIPT` aren't checked, and PATH holds
  only niwa's folder and the system's
- a release note that says which scheduled jobs stop working then, and the two
  steps that keep them going
- the switch's own text in the other guides,
  the permission-mode limit's included, which today names only the switch as a
  scheduled job's way out

### Phase 8: The library

Depends on phases 4 and 6, and on the library's owner agreeing the three calls.

Deliverables:
- the three calls, for an app's own state and for the window
- one table of cases run through both the command and the library

The library's launch call uses `Decide` when that call is built, as part of
that work.

## Security Considerations

**What admission protects against.** Three things: an agent inside its session,
a script that was edited, and a program nobody admitted that calls niwa as
itself. It isn't a boundary against every process of the same user. The guide on
authority has one list of what a caller's placement leaves open, under "What
placement leaves open", and what admission adds goes in that list.

**What an app's admission doesn't prove.** niwa sees which file the caller runs
from, and that isn't proof of who is calling. An app's admission doesn't stop a
process outside an agent's session that sets out to pass as the app; only a
sandbox around the agent does. None of the choices put to niwa's owner changes
that. The records and the log therefore say what a launch was started *as*.
Recognising apps only through the library is a possible later step, and nothing
here depends on it. A script's admission promises more, because niwa starts the
script.

**What a script's admission leaves open.** The contents niwa checked are the
contents that run. The interpreter, the modules it loads and the programs the
script calls aren't checked, and everything the script runs has its standing.
niwa narrows that with a short environment, `-I` for Python, and no settings
from the caller. A script that runs files others can write lends them the
person's standing, and the question at admission says that everything the
script runs acts as the person. Anyone who can run `niwa program start` can
start an admitted script whenever they like; what they can't choose is its
contents or its arguments. A process of the same user that can control niwa's
process or the interpreter's is outside what this design stops.

**An agent asks for itself.** Agent evidence is read before any admission, in
the environment and in every process above. An agent that runs an admitted app
gets what it had. A process above that can't be read ends in no admission.

**An agent asks through a host.** A program that hosts sessions passes the
session's key, and the request is then that session's. An app that doesn't say
who asks gets nothing from its admission. One that says a session's request is
its own can't be caught. The person was told that the program's requests count
as theirs, and agreed. The log records what the program said.

**An agent changes the admissions.** The gate refuses writes to the admissions
file and the log's folder, and no grant or role lifts that. The admissions
file's full path belongs on the list of files a sandbox denies the agent,
because a write to it would make a person of any program. A read accepts only a
file that the account owns, with one name and closed permissions. A process
outside every session can still write it, as it can write anything else the
account owns.

**An agent changes the program.** A script's contents, and an app's where agents
work, must match, so an edit ends the recognition and the gate lets it happen.
For every other app the gate refuses the writes it can read. A program put there
by a route the gate doesn't see is recognised until a person withdraws it,
which is the price of updates that need no new yes. An agent may also install
an older version with tsuku, and that version counts. The log keeps each
launch's program and path.

**A session without its hooks.** The gate runs in a session's hooks. Without
them, nothing refuses a write to an app's file or to the admissions. What still
holds: agent evidence, both ceilings, the checks on the admissions file, the
comparison with tsuku's record, and the contents of scripts and of apps where
agents work. An admitted program's
launch goes through the same confirmation that the start hooks ran as any other
launch, and admission adds no second one.

**A false yes.** The text is niwa's own. What comes from the program is shown
as plain text, with control characters removed and its length limited. "No" is
the default, one window can be open, and a no holds back the next for a day.
niwa doesn't open a window with an agent above. A program that controls the
desktop could still press the button.

**The dialog program.** niwa runs it from a fixed path that only root can
write, with an environment niwa builds, and reads only its exit and a short
fixed answer.

**Files niwa reads.** `programs.json` and tsuku's state file are read with size
limits, and neither is ever run. niwa takes tsuku's records at their word, so an
agent that set out to fake an install could put another program in the app's
place. Nothing is downloaded, and no network is used.

**What's exposed.** The log and the records hold program names, paths and the
account's name, in files only the account can read. They hold no script text,
no environment values and no keys. An admission's fixed arguments are stored
and shown in `list`, so the guide says never to put a secret in them.

**After a launch.** Withdrawing ends what a program can do next, and not the
sessions it already launched. Those keep what they hold until a person changes
it. Resuming a session gives it what its record holds, whoever resumes it, as
today.

## Consequences

### Positive

- An app and a scheduled job can launch with the person's standing, without a
  terminal and without opening that standing to every program on the machine.
- The records say which program a launch or a change was made as.
- The command and the library can't drift apart, because both ask `Decide`.
- An older niwa keeps reading every record.

### Negative

- niwa gains a store, a log, a window and a command group to look after.
- An app's admission rests on its path, so whoever can replace the file outside
  the gate takes its place.
- An app's admission isn't proof of who is calling, as the security section
  says.
- A launch by an app from tsuku takes up to 150 ms longer.
- A script has to be started through niwa, so existing jobs need an edit. Some
  scripts need one too, because their own path and PATH aren't what they were.
- Scripts work only on Linux, and start sessions only through niwa's command.
- Editing an admitted script takes a new yes.
- An app from tsuku stops being recognised if tsuku changes the form of its
  records, until niwa is updated.
- A damaged admissions file means admitting every program again.
- A launch with a key this workspace doesn't know, and no agent above, is
  refused where it goes ahead with nothing today.
- The gate doesn't compare hard links with the files of an app's other versions
  from tsuku.
- Reading a running program on macOS uses a system call Go has no wrapper for.

### Mitigations

- The new code sits in one package with one entry point.
- `status` and every refusal say what to do next, in words a person can follow.
- The switch keeps working until scripts can be admitted and for one minor
  release after that, and its notice prints the command that replaces it.
- A failure of the macOS call ends in no admission, never in a wrong one.
