---
schema: prd/v1
status: In Progress
problem: |
  A program that runs Claude Code sessions itself can put one in a niwa folder,
  but niwa takes the session for finished as soon as the program closes. A
  cleanup can then delete the folder, and a command can start a second copy of
  the conversation. niwa's rule for held sessions helps only while a process runs.
goals: |
  A program tells niwa once that a session is its own. From then on niwa keeps
  the folder, starts no copy, and says who has the session, whether or not the
  program is open. That ends when someone says so with one command, never because
  time passed.
absorbed:
  - docs/briefs/BRIEF-registered-sessions.md
---

# PRD: Registered Sessions

## Status

In Progress

Absorbed [BRIEF-registered-sessions](docs/briefs/BRIEF-registered-sessions.md); carried in Absorbed Brief.

## Absorbed Brief

This document absorbed the feature's brief, which framed why the work matters
before any requirement was written.

**The problem.** When a program that runs Claude Code sessions itself closes, niwa sees a
finished session. A launch elsewhere in the workspace may delete the folder, and
`niwa resume` or a grant change may start the conversation a second time. The program's
author can only keep a process alive for each folder or work outside niwa.

**The outcome.** Someone closes the program on Friday, reboots, opens it on Monday, and
finds every session and file where they left them. Anyone who looks in niwa meanwhile
sees which program has the session and since when. An operator whose program was
uninstalled ends the hold with the one command the listing names. A coordinator that
tries to hand the session a task is refused and told who has it. A grant narrowed while
the program is closed applies at once.

**The boundary.** Telling niwa, what niwa then keeps, refuses and shows, two programs or
copies side by side, how it ends, what a crash leaves, older releases, and programs not
written in Go. Out of Scope below lists the rest.

## Problem Statement

niwa makes a folder for each Claude Code session it starts and removes folders
whose session is over. It decides that from Claude Code's list of background
sessions. A session that a desktop app, an editor or a script runs itself isn't on
that list. When the program closes, niwa sees a folder with a session that doesn't
exist. The next launch in the workspace may delete the folder, `niwa resume` may
start the conversation a second time, and `niwa sessions` says the session is gone.

[Held sessions](PRD-niwa-held-sessions.md) covers a session while another program's
process has it open. A closed program has no process, so that rule stops
protecting its sessions at the moment they need it: overnight, over a weekend, or
across a reboot.

Programs that keep their users' conversations in niwa folders are being built now.
Without this, they have to keep a process alive for each folder or work outside
niwa, without its setup, its command gate and its record of who may do what.

### Words used here

- **Program**: software that starts and restarts Claude Code sessions itself.
- **Copy**: one installation of a program. The same program on two computers, or two
  profiles of one app, are two copies. A program picks an id for its copy and keeps it
  across restarts.
- **Registered session**: a session a program told niwa is its own.
- **Hold**: what a registration puts on a session's folder. It lasts until it's
  cleared.
- **Running**: Claude Code has a live process with the session open, found by the
  process records held sessions reads, under either of the session's ids if it has two.
  Claude Code's own background worker counts.
- **Instance**: a workspace folder niwa made, with its own clones. A session runs in one.
- **The prepare call**: a call another piece of work adds to niwa, which makes an
  instance for a program and settles how its session starts.
- **Session mapping**: niwa's record of which instance a session is in.
- **koto anchor**: the record koto, the workflow engine, ties a session's workflows to.
- **Agent's session**: a session of a coding agent, such as Claude Code, that niwa finds
  behind a call, in the caller's environment or as a process above it.
- **Launching session**: the agent's session whose call registered another session. It's
  the new session's parent.
- **Grant**: what a session may do on its own: its named authorities, its level, what it
  may pass on to sessions it dispatches, and whether it may dispatch.

## Goals

- A person's session and its folder are still there when they reopen the program,
  whatever ran in the workspace meanwhile.
- Anyone can see which program has a session, since when, and how to end that.
- niwa never starts a second copy of a registered session.
- A crash while registering leaves a kept folder, never a lost one.
- One command ends a hold, and the folder is then judged like any other.

## User Stories

- As a person using a program built on niwa, I want my conversations and files to
  be there after I close it for a weekend, so that closing it costs me nothing.
- As a program's author, I want one call that registers a session before I start it,
  so that I write no code to keep its folder alive.
- As a program's author who doesn't write Go, I want the same from a shell command,
  so that my language doesn't matter.
- As an operator short of disk space, I want niwa to name the program that has a
  folder and the command that clears it, so that an uninstalled program doesn't
  keep folders forever.
- As a coordinating session, I want a refusal that names the program when I retask a
  registered session, so that I ask the person instead of making a copy.
- As a person with two such programs, or two copies of one, I want each to manage only
  its own sessions, so that opening one doesn't take over or end the other's.
- As an operator, I want a grant change to apply while the program is closed, so
  that I don't have to wait for it.

## Requirements

### Registering

- **R1. One call.** A program registers a session by naming the workspace, the instance,
  the session, the program and its copy. A Go call and a shell command do the same thing
  and answer the same way. The call can also name a grant (R7). The shell command prints
  one JSON document when asked. A program name and a copy id are each 1 to 64 ASCII
  letters, digits, `.`, `_` and `-`.
- **R2. The hold comes first.** A registration's records are the hold, the lineage entry,
  the authority record, the launch record and the session mapping, in that order.
  When the call succeeds, all of them are on disk.
- **R3. A crash loses nothing.** A crash or a failed write at any point leaves either a
  folder as it was before the call, or a held folder that `niwa sessions` lists with its
  program.
- **R29. Whose act a call is.** A call is the person's, unless niwa detects an agent's
  session behind it, by the caller's environment or a process above it. Then it's that
  session's act, within what that session may do. When niwa can't tell, because there's
  no terminal or it can't read a process above the caller, the call is the person's,
  always. No call needs a terminal. An agent niwa detects but can't match to a session
  is still an agent, never the person. This is the rule tsukumogami/niwa#1723 sets for
  launches.

  A new registration records the detected session as the parent. The person's own has
  none. Neither has a session that registers itself, or one registered by an agent niwa
  can't match, and the answer says so for that last one. A parent is never filled in
  later.

  The call has a field that names the session it's made for. For now it refuses any
  value, so a request made for a session never counts silently as the person's. Once a
  value is accepted, it can only narrow what the call may do.
- **R4. Registering again.** The same call for the same session, instance, program and
  copy succeeds. It writes what is missing, keeps the session's dispatch id, and changes
  only two things that are there: a session mapping without a dispatch id is completed,
  and an instance's copy of the authority record that has another id is written again
  from the workspace's. When the session was known and had no hold, the answer says the
  hold was missing and has been put back, starting now. It says so after a deliberate
  clear too, since niwa can't tell the two apart. With no hold on it, a finished session
  can be registered by any program, and keeps its dispatch id and grant.
- **R25. Whether it runs.** Every answer says whether the session is running: yes, no or
  can't tell, with one of held sessions' fixed cause words and the process whose record
  is bad, if there is one. On yes it gives the process id and when that process started,
  if niwa can name the process. *No* means that no live record on this machine names the
  session now. It reserves nothing. The guide tells a program to start or resume the
  session only on no and after it has looked for a process it left behind itself, every
  time, and to have only one running program for each copy id. A first start needs
  neither when this very call created the registration and the program has just made the
  session id, and that lasts until the program has saved its note that it's about to
  start. The guide says what fixes each cause. niwa never turns can't tell into no:
  after a clear with `--unverified`, registering again still answers can't tell while
  the cause is there. Registering a session that already runs in the program succeeds
  and says yes.
- **R5. Another program's session.** A registration that names a different program
  or copy from the hold's is refused. The refusal names the program and copy that
  have it.
- **R6. Refusals.** The first case that applies gives the reason word, and no record on
  disk changes:

| Case | Reason word |
|---|---|
| A field is missing, only one of program and copy is given, or the grant names an authority or level niwa doesn't know | `request-invalid` |
| The call names a session it's made for | `on-behalf-of-unsupported` |
| The session id is malformed | `session-id-invalid` |
| The program or copy breaks R1's limits | `holder-name-invalid` |
| No such workspace | `workspace-unknown` |
| The shell command names no workspace and isn't run in one | `not-in-workspace` |
| The instance's folder isn't there, or no instance has the name given | `instance-gone` |
| The folder is there, no other niwa command has it, and it isn't a fully created instance of this workspace | `instance-unknown` |
| Another niwa command has the instance, a removal included, or is registering this session | `instance-locked` |
| The session is held in another instance or mapped to one, or Claude Code lists it as a background session | `session-id-in-use` |
| Otherwise, niwa can't read what would tell whether the session is in use, or whether the instance has another session: that list, this session's mapping or job entry, any other mapping when no readable one names the instance, or which session another instance's damaged hold is for. The text names the file | `state-unknown` |
| The hold names another program or copy, for this session or any other | `registered-to-another` |
| Otherwise, the instance has another session, a `niwa watch` review, or a hold that isn't a readable registration | `instance-in-use` |
| A session names a grant for itself | `self-change` |
| An agent niwa can't match to a session names a grant | `caller-unplaced` |
| An agent's session names a right to pass on | `person-only` |
| The grant is past the machine's or the workspace's limits | `past-ceiling` |
| The grant is more than the detected session, the recorded parent or the instance the call is made in may give, or a person's call names a right to pass on that a session with no parent can't have | `past-dispatcher` |
| The permission mode the registration would record is `auto` or `dontAsk` | `permission-mode-unsupported` |

  A list of background sessions that isn't there counts as an empty one.

  A repeat, where this instance's readable hold already names the same session, program
  and copy, isn't refused for Claude Code's list or for another instance's hold,
  readable or not. Only its own mapping can refuse it: one to another instance with
  `session-id-in-use`, and one that can't be read with `state-unknown`. Of the last six
  rows, `self-change` always applies. The other grant rows apply only when the call
  would record a grant, and the mode row only when it would write a launch record.

- **R7. The grant.** A registration can name authorities, a level and a right to pass
  authorities on, and can leave dispatching out.
  - *With no agent detected*, niwa takes them as `niwa dispatch` takes them from a
    person, within the machine's and the workspace's limits, and for a right to pass on,
    within what a session with no parent can have. A call made inside an instance that a
    dispatch made is also held to that instance's grant, as a dispatch from there is,
    unless the instance is the session's own.
  - *With an agent's session detected*, they are at most what that session may give a
    session it dispatches. So it can't name a right to pass on, which only a person
    gives. One whose own grant leaves out dispatching can give nothing, since `niwa
    dispatch` refuses it too. Neither can one that has no caller key and that niwa
    matches only by Claude Code's own record of it, though it can be the parent.
  - *An agent niwa can't match, and a session registering itself*, are refused when they
    name a grant. They may register without one.

  Naming nothing gives nothing: no named authority, the level `strict` and no
  dispatching. When the call names an authority, a level or a right to pass on, a level
  it leaves out is `strict`, and the session may dispatch unless the call says it may
  not. No call names tool servers, so a new registration holds none.

  niwa knows a session as the dispatcher of its workers by the caller key in its launch
  settings, which the prepare call makes. A session registered without the prepare call
  has none. Its own grant works, but its workers get no authority and their mode counts
  it as `default`. The answer says so.

  Registering again never changes a recorded grant. It leaves a grant the call names
  unused, and says so. When a call was cut short before the grant was recorded, the
  repeat's grant counts, held to its own caller's limits and to the recorded parent's.
  When the session's registration was complete and the workspace's record was lost
  since, the new record gives nothing, whatever the call names.

  A registration never takes another session's dispatch id. It's an error that writes no
  hold when the session's own records disagree on the id, when another session's mapping
  has it, or when a record with it can't be read or is from a later version.
- **R30. The permission mode.** A new registration records the machine's setting, or
  else the workspace's, or none when neither is set. The dispatch the call runs under
  limits it, by the rules `niwa dispatch` has: the one that started the detected
  session, and the one that made the instance the caller's folder is in. So does the
  mode of the session's recorded parent, unless that parent has no caller key and the
  launch record, the only place that names it, is lost or was never written. The
  session's own dispatch never limits it, so a call made from its own folder isn't held
  to its own mode. How an agent niwa can't match counts is `niwa dispatch`'s rule too.
  niwa narrows a wider setting, as `niwa dispatch` does, and the answer says so. A mode
  of `auto` or `dontAsk` is refused, since `niwa resume` can't bring such a session
  back.

  Only the program that holds the session reports a change, naming itself and its copy,
  through a Go call or `niwa sessions report-mode`. The session itself never can, and
  neither can an agent niwa can't match, which could be that session. The report is
  refused for `auto` and `dontAsk`, and for a mode wider than the call's own dispatch or
  the session's parent allows. The program reports before it changes the mode, and
  doesn't change it when the report is refused.

  What niwa has is the last mode it accepted, not proof of what runs. `niwa authority
  check`, the gate, a worker's limit and a later `niwa resume` go by it. A reported mode
  that prompts doesn't by itself turn the gate's denial into a question: the mode Claude
  Code sends with the call has to prompt too.
- **R31. How a registration came about.** The launch record that registering writes says
  which program and copy asked, and whether the caller had no terminal, a process above
  it couldn't be read, or both.
- **R8. No silent gap.** When something a registration would use isn't there, the answer
  says what was left out. It never reports plain success.

### While a session is registered

- **R9. Held with or without a process.** A registered session answers held, with
  the reason `open-elsewhere` and the source `registered`, whether or not it is
  running. No passage of time changes that. This extends held sessions, whose R19 has a
  session answer not held once its process ends.
- **R10. What niwa says.** The listing and every refusal to remove, start or stop a
  registered session give the program, its copy, since when, whether the session is
  running, and what clears the hold. The process is named too when there is one.
- **R11. Commands and passes** do what this table says. "Running" is about the session's
  process, not the program's window. Where niwa can't tell whether it runs, every row
  does what it does for a running session, except that `unregister` has a way through
  (R15).

| Command or pass | Running | Not running | With force |
|---|---|---|---|
| `niwa sessions` | shown as held, with the program | same | no force |
| `niwa list --json` | the instance's record says held, with the program | same | no force |
| `niwa stop` | refuses | refuses | no force |
| `niwa resume` | refuses | refuses | no force |
| `niwa retask` | refuses | refuses | `--interrupt` doesn't override |
| Grant change | applies, notice pending (R26) | same | no force |
| `niwa mode set` | records whether a person is expected, as today | same | no force |
| `niwa sessions report-mode` | records the permission mode (R30) | same | no force |
| `niwa reap`, `--verdict-only`, the pass before a launch | keeps the folder and its build trees | same | no force |
| `niwa retire` | refuses, no mark | same | its override doesn't help |
| `niwa destroy` | refuses | refuses | refuses |
| `niwa destroy --workspace` | refuses it all | refuses it all | no force |
| `niwa cleanup` | refuses | refuses | `--discard-unpushed` doesn't override |
| `niwa workspace retry` | refuses | goes ahead, as today | no force |
| `niwa apply` | updates niwa's own files, as today | same | no force |
| `niwa discard` | records the person's consent and removes nothing | same | no force |
| `niwa reset` | refuses | refuses | refuses |
| Sweep of hook-made worktrees | keeps them | keeps them | no force |
| Sweep of launch records | keeps the record | keeps the record | no force |
| `niwa watch` and its verbs | never act on it: a review's instance can't be registered | same | no force |
| Session watcher | leaves it alone, says why | same | no force |
| Wake pass | holds the wake, wait unspent | same | no force |
| A watcher decision for this session as parent | stays with it | stays with it | no force |
| `niwa sessions unregister` | refuses | clears the hold, for those R14 names | no force |

- **R12. Force.** Force never deletes a registered session's folder while the hold
  stands, whoever asks and whether or not the session runs, as held sessions' R12 has it.
  The refusal names the program and the command that clears the hold, and after that an
  ordinary removal works. Not running is a registered session's normal state between two
  uses of its program. The refusal stands until niwa removes such a session through the
  program that holds it, which is later work.
- **R13. A damaged hold still holds.** A hold niwa can't read, or can read only in part,
  answers held like any other and gets the same table. The output leaves out what it
  can't read and names the file. Only a readable hold of a single line that doesn't
  start as a registration does, such as the one `niwa dispatch` writes, isn't a
  registration.
- **R26. A grant change reaches the session late.** The gate applies the change at once.
  niwa starts nothing to announce it, so the notice stays pending, and the session learns
  of it from the next launch niwa builds for its program.

### Ending a registration

- **R14. One command.** `niwa sessions unregister <session>` clears a hold, and so does
  a Go call. The program runs it when its user ends the session. A person runs it when
  the program is gone. The launching session may run it too, where its grant lets it
  remove its own workers. The held session and unrelated sessions may not. The shell
  command takes the session's id or its instance's name.
- **R15. What it checks.** In this order:
  1. *The caller.* The shell command refuses an agent niwa can't match (R29), with a
     registration or without. When niwa detects an agent's session and there's a
     registration to compare it with, the command goes on only if that session launched
     the held one and the rule `niwa destroy` has for a session's own workers would let
     it remove this instance. It refuses the held session and any other. The word is
     `session-context` for all of these. The refusal names the command, and the program
     when the hold can be read, and doesn't say that only a person can clear a hold.
     With no agent detected, it goes on. The Go call has to name the program and its
     copy, so it's that program's act, whoever opened the program. It refuses only the
     held session itself and an agent niwa can't match, which could be that session,
     with the same word. Next come the call's own faults, in R6's order and with its
     words, from a missing field to an instance another command has. Two holds that name
     the session are `request-invalid`. The shell command takes a target that isn't a
     session id for an instance's name.
  2. *The hold.* It refuses a session with no registration, with
     `session-not-registered`.
  3. *The names.* A program names itself and its copy, and is refused when they aren't
     the hold's, or can't be compared because the hold is damaged, with
     `registered-to-another`. The Go call requires both names. A person leaves both out,
     and can clear any registration, a damaged one included. A launching session leaves
     them out too.
  4. *The process.* It refuses while the session is running, with `open-elsewhere`,
     naming the process and saying to end it first. When niwa can't tell, it refuses
     with `open-elsewhere-unknown` and names `--unverified`. With that flag the shell
     command clears the hold on the person's word. The flag never gets past a running
     session. A launching session that gives it is refused with `person-only`, whether
     or not the session runs, and the Go call doesn't have it.

  These are guards against mistakes only.
- **R16. What follows.** It prints whose hold it cleared, since when it was held, and
  that the session's other records stay. It deletes nothing but the hold. From then on
  the session is like any that finished: unpushed work still keeps the folder, and `niwa
  resume` can start it, in the permission mode niwa has on record. Where a pass may
  remove the instance (R28), it says that the next one may remove the folder if its work
  is pushed, and that a program that wants to keep the session registers it again at
  once. After `--unverified` it says that these wait until niwa can tell whether the
  session runs.
- **R28. A person's own folder stays theirs.** A pass can remove the folder of a
  registered session after a clear only if the prepare call made the instance or a pass
  could remove it before it was registered. Any other instance, such as one from `niwa
  create`, is never a pass's to remove, after a later `niwa resume` too.
- **R17. Nothing else clears it.** No pass clears a hold, and neither does a
  program's absence, its uninstall or an unfinished registration.

### Records

- **R18. One identity.** A registration gives the session one dispatch id. It's in
  the answer, in `niwa list --json` and in one lineage entry, and it stays the same
  when the session starts again.
- **R19. Oldest niwa.** Another niwa on the machine keeps a registered session's folder
  from v0.67.15 on, in reap, the pass before a launch, and unforced destroy, cleanup,
  reset and retire. The promise for those releases is the folder and nothing more. A
  pass can still remove two things inside it: idle build trees, and unchanged worktrees
  that niwa's hook made. The guide says so, and says what releases before v0.67.15 do.
- **R24. What an older niwa prints.** An older niwa prints the start of the hold as its
  reason and has no command to clear it. So the hold's first line says that a program
  has this session, which program and copy, and what a person can do there: quit the
  program, then delete the file.
- **R20. Room for later.** The hold names the program and copy, so that a later niwa
  can find the program and ask it about the session. A niwa that finds information
  in a hold it doesn't know still honors the hold. A program finds its own sessions by
  the program and copy in the listing.
- **R27. One at a time.** Registering, clearing and removing take the instance's lock. A
  removal looks for the hold again under that lock, right before it deletes, so a
  registration that succeeded is never followed by a removal decided before it.
  Registering also locks the session id until the hold is written, so two instances can't
  register one session at the same moment.

### Quality

- **R21. Paired tests.** Each test that a registered session's folder is kept has a
  twin without the hold that the same command removes.
- **R22. No key.** No test needs an Anthropic API key or a real Claude Code.
- **R23. Nothing secret.** niwa prints the program and copy, so the guide says
  neither may be a credential.

### Still open

**The koto anchor.** Registering opens none for now, and every answer says so, with or
without koto installed. Two things aren't settled: who passes the launching session's
own anchor, and what closes a new one when the session's start fails. The
[design](../designs/DESIGN-registered-sessions.md#still-open) has the reasons. koto's
own plugin still opens an anchor when the session starts, where the instance has it, but
koto then knows of no session above this one, even where niwa has the parent on record.

### Results this doesn't deliver yet

Each is a result the work is for that these requirements don't give.

| Result | What happens now | What delivers it |
|---|---|---|
| A registration opens a koto anchor that names the launching session | no anchor, and the answer says so; niwa's own records have the parent (R29) | the answer to [what's still open](#still-open) |
| A program that holds many sessions names the one a request is for, and that session's limits apply | the field refuses every value (R29) | later work on how a request can name a session |
| A refusal names the way to force, and force removes the folder once the process has ended (may change) | force is refused, and the refusal names the clearing command (R12) | later work on removal through the program that holds the session |
| niwa asks a program about a session, and asks each copy only about its own | niwa asks nothing; each copy finds its own sessions in the listing (R20) | later work on asking programs |
| What the session exports as telemetry carries its dispatch id and the person's own attributes | registering starts nothing and sets no variables | the launch call, tsukumogami/niwa#1711 |
| A session is told of a grant change made while its program was closed | the change applies, and the notice stays pending (R26) | the launch call |
| There are never two processes for one session, a program stopped in the middle of a start included (may change) | niwa starts none and says what it sees (R25) | the program, which looks for its own leftover process |
| The gate judges a session from its first command | it does if niwa's gate hook runs in a session a program starts, which nobody has checked | a check on a real Claude Code, before the build merges |

In the rows marked "may change" the expected result itself may change, and niwa's
maintainer has to agree to that.

## Acceptance Criteria

"Registered" below means through the shell command unless it says otherwise. A test
stands in for the session's process, as held sessions' tests do.

### Registering

- [ ] **AC1.** The Go call and the shell command, each on its own instance with the
  prepare call's file and marker in it, leave the same records and give the same answer,
  apart from ids and times. The launch record has the file's settings. Without the
  marker the file isn't used, and the answer says the launch record has no launch
  settings. A file that can't be read, or has the wrong mode or owner, is an error that
  writes no hold. (R1, R8)
- [ ] **AC2.** With the call stopped after each of R2's five writes in turn, or with any
  write after the first failing, the folder is kept by `niwa reap` and listed by `niwa
  sessions` with its program and copy. Stopped before the first write, or with it
  failing, the instance is unchanged. Registering again then succeeds, and there is one
  dispatch id and one lineage entry. Stopped straight after the hold, a registration of
  the same session in another instance is refused with `session-id-in-use`. (R2, R3, R4,
  R6, R18)
- [ ] **AC3.** Registering again while the session runs answers yes with the process id
  and that process's start, and leaves every record byte for byte as it was. It answers
  yes too when the process's parent has ended, when it's Claude Code's background
  worker, and when that worker runs under the session's second id. With the process
  records unreadable it answers can't tell with the cause and the process whose record
  is bad, and never no, also after a clear with `--unverified`. With readable records
  and no live process, it answers no. A first registration of a session already running
  in a program succeeds and answers yes. A first registration succeeds on a machine
  without Claude Code's list of background sessions, and on one that has no process
  records either, where the answer is can't tell. (R4, R6, R25)
- [ ] **AC23.** After the hold's file is deleted, registering again succeeds, says the
  hold was missing, and puts it back with the same dispatch id. After a clear, another
  program can register the finished session, which keeps its dispatch id and a changed
  grant. (R4, R7)
- [ ] **AC4.** Registering a held session is refused for another copy of the same
  program, and for another program with the same copy id. Each refusal names the hold's
  program and copy, and no record changes. (R5)
- [ ] **AC5.** Each case in R6's table is refused with its word, and no file in the
  workspace or in niwa's own records changes, logs aside. Names of 64 characters are
  accepted. Names of 65 and names with a space are refused. A damaged hold in another
  instance, whose session can't be read, refuses a first registration and the refusal
  names its file. A one-line hold there doesn't refuse it. Another session's mapping
  that can't be read refuses one too, unless a readable mapping names the instance. A
  call that matches two rows gets the first one's word, tested for a bad name with an
  instance that's gone, and for a session held elsewhere with an instance that has
  another session. (R1, R6, R13)
- [ ] **AC6.** For a session that isn't running, the shell's `unregister` succeeds for
  the session that launched it, and when niwa detects no agent, with and without a
  terminal and with a process above the caller that can't be read. It's refused with
  `session-context` for the held session, for a session that didn't launch it, one
  further up the line included, for a launching session that `niwa destroy` would refuse
  for that instance, and for an agent niwa can't match. Those refusals hold when only
  the environment shows the agent, when only a process above does, and from a hook. Each
  names the program and the command and doesn't say that only a person can clear the
  hold. A launching session's `--unverified` is refused with `person-only`. The Go call
  that names the program and copy succeeds with another agent's session behind it, and
  is refused with `session-context` from the held session and from an agent niwa can't
  match. (R14, R15, R29)
- [ ] **AC25.** After a grant change, registering again leaves the changed grant as it
  is, from a shell and from inside the session. So does a repeat that names a grant, and
  its answer says the grant was left unused. A session that names a grant for itself is
  refused with `self-change`, on a first registration and on a repeat, from its shell,
  from a hook and through the Go call. Without one it can register itself, and gets
  nothing and no parent. When the instance's own files name another session's dispatch
  id, the registration gets a new one, and the other session's records don't change. The
  same is true when an earlier session's lineage entry, launch record and authority
  record name an instance of the same name. Each of R7's three errors is returned and
  writes no hold. (R7, R29)
- [ ] **AC30.** With no agent detected, a registration that names an authority, a level
  and a right to pass on records what `niwa dispatch` records for a person who names the
  same, with a terminal and without one. The session can dispatch, and can't when the
  call leaves dispatching out. With only an authority named, where the workspace's level
  is `autonomous`, the level is `strict` and the session can dispatch. An authority or a
  level past the limits is refused with `past-ceiling`, and a right to pass on that a
  session with no parent can't have with `past-dispatcher`. Inside a dispatched
  instance, a person's grant past that instance's own is refused with `past-dispatcher`.
  From an agent's session, a grant within its own is recorded, and one past it is
  refused with `past-dispatcher`, as is any grant from a session that may not dispatch
  or that niwa matches without a caller key. A right to pass on is refused with
  `person-only`. An agent niwa can't match is refused with `caller-unplaced` when it
  names a grant, and registers without one. Every refusal writes nothing. A call cut
  short straight after the hold and repeated records the grant the repeat names. When an
  agent's call was cut short after the parent was recorded, a person's repeat that names
  more than that parent may give is refused with `past-dispatcher`. `niwa authority
  change` run by the parent changes the level. With the prepare call's file, a worker
  the session dispatches can get an authority the session holds. Without the file it
  gets none, and the registration said so. Once a complete registration's record in the
  workspace is deleted, the same call records none. (R7)
- [ ] **AC31.** `niwa lineage list --json` gives the agent's session that registered a
  session as its parent when its caller key identifies it. For one matched only by
  Claude Code's record of a process above, which has no key, that link names no session,
  and the launch record and the answer name the parent. A registration with no agent
  detected has no parent, with a terminal, without one, and with a process above the
  caller that can't be read, and the launch record says each of the last two, both when
  both hold, and names the program and copy in all three. One by an agent niwa can't
  match has none, and the answer says so. Registering again from another session changes
  no parent, in the records or the answer. A call that names the session it's made for
  is refused with `on-behalf-of-unsupported` and writes nothing. (R29, R31)
- [ ] **AC32.** A registration records the machine's permission mode, the workspace's
  when the machine sets none, and none when neither does. From an agent's session in
  `acceptEdits`, and inside an instance a dispatch in `acceptEdits` made, a machine's
  `bypassPermissions` is recorded as `acceptEdits` and the answer says so. With no mode
  set and a parent in `default`, `default` is recorded, and `plan` with a parent in
  `plan`. When a session whose parent has a caller key loses its launch record and a
  person registers it again, the parent's mode still limits the new one. From an agent
  niwa can't match, the mode is the one a `niwa dispatch` from there would give. A mode
  that would be `auto` or `dontAsk` is refused with `permission-mode-unsupported` and
  writes no hold. (R30)
- [ ] **AC33.** After the program reports `acceptEdits`, `niwa authority check` gives
  it, and no other record or field changes. The gate still denies what it would ask
  about when the call it judges comes in a mode that doesn't prompt. After a clear,
  `niwa resume` starts the session in the reported mode. A report is refused with
  `session-context` from the session itself and from an agent niwa can't match, with
  `registered-to-another` for another program or copy, with `session-not-registered`
  with no hold, with `permission-mode-unsupported` for `auto` and `dontAsk`, and with
  `permission-mode-too-loose` past the call's own dispatch or the session's parent. With
  no parent, a report of a wider mode made from the session's own folder succeeds. After
  each refusal the record is as it was. The Go call and the shell command answer the
  same. (R30)
- [ ] **AC7.** Registering answers that no koto anchor was opened, with koto installed
  and without it, and koto's store shows none before the session starts. For an instance
  the prepare call didn't make, and for a session whose launch record was lost and
  written again, it also says that the launch record has no launch settings. (R8)
- [ ] **AC26.** With a removal holding the instance's lock, registering is refused with
  `instance-locked`. With a registration holding it, `niwa reap` leaves the folder. When
  a registration completes between a removal's first check and its delete, the folder
  stays, for reap, the pass before a dispatch, `destroy`, `destroy --workspace`,
  `cleanup`, `reset` and `retire`. Of two programs registering one instance at once, one
  succeeds, the hold names it, and the other is refused with `instance-locked` or
  `registered-to-another`. Of two calls registering one session in two instances at
  once, one succeeds, and the other is refused with `instance-locked` or
  `session-id-in-use` and writes nothing. (R27)

### Holding

- [ ] **AC8.** For a registered session that isn't running, `niwa sessions` shows the
  program, copy, start of the hold and clearing command. `--json` has state `yes`,
  reason `open-elsewhere`, source `registered`, and the program, copy and start. The
  same is true with the clock a year on. While it runs, the process id is there too. The
  instance's `niwa list --json` record has the same `open_elsewhere` object. With two
  copies of one program that each have a session in the workspace, one listing shows
  each session with its own copy. (R9, R10, R11, R20)
- [ ] **AC9.** For each of `niwa reap`, the pass before a dispatch, and unforced
  `destroy`, `cleanup`, `reset` and `retire`, on a fresh pair of instances with pushed
  work and nothing running: the registered folder is kept and the unregistered one is
  removed or remade. `reap --verdict-only` says the same of the pair. A refused `retire`
  leaves no mark. `destroy --workspace` refuses a workspace with one registered session
  and removes a second workspace without one. (R11, R21)
- [ ] **AC10.** `stop`, `resume`, `retask` and `retask --interrupt` are refused and
  start and signal no process, running, not running, and with the process records
  unreadable. `niwa workspace retry` is refused and changes no file while the session
  runs and with the records unreadable, and goes ahead when it doesn't run. (R11)
- [ ] **AC27.** Every refusal in AC9, AC10 and AC12 gives the program, copy, start of the
  hold, whether the session runs, the process when it does, and the clearing
  command. (R10)
- [ ] **AC11.** In a workspace whose limits allow both, one `niwa authority change` adds
  `close-issue` to a registered session and moves its level to `autonomous`. It
  succeeds, starts and signals no process, and reports its notice as pending. The next
  `gh issue close` is allowed. After `close-issue` is removed, the next one is denied.
  `niwa mode set` records the mode as it does today. `niwa apply` and `niwa discard`
  work as they do today, and `niwa destroy` still refuses afterwards. (R11, R26)
- [ ] **AC12.** `destroy --force`, `reset --force` and `cleanup --discard-unpushed`
  refuse a registered session's folder, running and not running, and go ahead on an
  unregistered twin with nothing running. A running process is still alive after. Once
  the hold is cleared, `destroy`, `cleanup`, `reset` and `retire` without force go ahead.
  (R12)
- [ ] **AC13.** A reap leaves a registered session's idle build tree, its hook-made
  worktree and its launch record in place, though the launch record is over an hour
  old and there is no transcript. It removes those of an unregistered twin. (R11)
- [ ] **AC14.** The wake pass leaves a registered session's wait unspent. The watcher
  records it as open elsewhere, and a worker whose parent it is waits past the
  missing-parent time with its question still addressed to it. In the same pass an
  unregistered twin's wait is woken, and its worker is treated as orphaned. The
  registered session and its twin are sessions niwa dispatched. Each started its
  worker, then finished and left Claude Code's background list, before the first got its
  hold. (R11)
- [ ] **AC15.** A hold with its program line damaged, one cut off after its first line,
  one cut off after two lines, one over 1,024 bytes and one that can't be opened each
  keep the folder in AC9's removals and AC12's forced ones, and refuse `resume` and
  `retask`. `niwa sessions` says held and names the file. A hold with an extra line niwa
  doesn't know reads as if the line weren't there. (R13, R20)
- [ ] **AC16.** The one-line hold `niwa dispatch` writes keeps its folder as today,
  isn't shown as a registration, and refuses a registration on its instance. (R6, R13)

### Ending

- [ ] **AC17.** Run by a person, `niwa sessions unregister` refuses while the session
  runs and names the process, with and without `--unverified`. With the process records
  unreadable it refuses and names `--unverified`, and clears the hold with it. It
  refuses another program, another copy, one name without the other, and a session with
  no registration, which an agent's session gets the same word for. The Go call without
  names is refused. Each refusal has R15's word. The hold is unchanged after each
  refusal. (R15)
- [ ] **AC24.** Without names, and by instance name, it clears each damaged hold of AC15,
  and one left by a crash straight after the hold. With names it refuses the damaged
  ones. (R14, R15)
- [ ] **AC18.** With nothing running, the command `niwa sessions` printed clears the
  hold, prints what R16 says, and changes no other file, logs aside. The Go call does
  the same and returns it. The next `niwa reap` removes the folder when its work is
  pushed, and keeps it for the ordinary reason when it isn't. For the kept one, `niwa
  resume` then starts the session, in the permission mode niwa has on record, or with
  none when it has none. (R14, R16, R30)
- [ ] **AC29.** A session in an instance from `niwa create` is registered and cleared.
  The clear doesn't say that a pass may remove the folder. `niwa resume` starts the
  session, and once it has finished and left Claude Code's list, `niwa reap` leaves the
  folder, with its work pushed and past the age a reap removes at. The same reap removes
  a twin put through the same steps whose instance had the prepare call's marker when it
  was registered. After such a resume `niwa retask` accepts the session too. When a
  person has deleted the `niwa create` folder instead, `niwa resume` refuses and makes
  no folder, and the refusal of `niwa retask` doesn't say that resume restores it. (R16,
  R28)
- [ ] **AC19.** For each stop in AC2 that left a hold, without registering again and with
  the clock a year on, `niwa reap` and the pass before a dispatch still keep the folder.
  (R17)

### Records and older releases

- [ ] **AC20.** The dispatch id in the registration's answer is the one in `niwa list
  --json` and `niwa lineage list --json`. After a clear, a `niwa resume`, and another
  registration once that session has finished and left Claude Code's list, it's the same
  id, and there is still one lineage entry. (R18)
- [ ] **AC21.** With the released v0.67.15 binary, and with that of the last release
  before this feature, reap, the pass before a dispatch, and unforced destroy, cleanup,
  reset and retire keep a registered folder and remove or remake an unregistered twin.
  Each refusal shows the hold's first line whole, with the program, the copy and what to
  do, for names of 64 characters that don't look like a key. (R19, R24)
- [ ] **AC22.** Inside a session registered with no grant named, by a person or by an
  agent's session, `niwa authority check` answers bound, with the registration's
  dispatch id, no named grant and the level `strict`, where the workspace's own level is
  `autonomous`. The gate denies a guarded command and logs it with that id. The record
  withholds dispatching and holds no tool server. A session dispatched with
  `--no-dispatch` whose workspace copy is deleted still can't dispatch after it's
  registered. After a clear, `niwa resume` starts a registered session with every server
  the instance approves disabled. A session dispatched with `--no-mcp-server` whose
  launch record was deleted resumes with them disabled too. In a session niwa has no
  record of, neither the check nor the gate gives the id. In a session registered with a
  grant, the check gives that grant and the gate allows what it covers. (R7, R18)
- [ ] **AC28.** The guide says what a program does on each of yes, no and can't tell,
  and what fixes each cause, a machine where Claude Code never ran included. It says
  that no reserves nothing and covers only this machine, that a program saves a note
  before each start, looks for its leftover process before every later one, has only one
  running program for each copy id and ends its own process before it clears a hold, and
  when a first start needs no answer and until when. It lists the facts about Claude
  Code that nobody has checked, `/clear` among them, and the variables a program drops
  when it starts a session, and a test checks that the list has every name `niwa
  dispatch` always drops. It says that after a clear a program that wants to keep the
  session registers it again at once. It says what v0.67.15 can still remove inside a
  held folder, what earlier releases do, that niwa's limit on tool servers covers only a
  start by niwa, and that neither name may be a credential. It states the rule: a call
  is the person's, with or without a terminal, unless niwa detects an agent's session.
  It lists where registering differs from `niwa dispatch`, a call that names nothing
  giving `strict` and no dispatching among them. It says that a program opened from an
  agent's shell counts as that agent's for as long as it runs. It says that a program
  has to start its session in the instance's top folder, without `--bare` and with
  project settings loaded, or niwa's gate hook doesn't run. And it says that a program
  reports a permission mode before it changes to it, and what niwa's record means when
  it doesn't. (R7, R19, R23, R25, R29, R30)
- [ ] **AC34.** Every test of this feature passes with no Anthropic API key set and no
  real Claude Code installed. (R22)

## Out of Scope

- **Asking the program about a session, or stopping, messaging or removing one
  through it.** The program has to answer for those, so they are later work. This
  feature only records what they need: the program and its copy.
- **Preparing the folder and building the launch.** That has its own design.
- **Checking who a program is.** There is no list of allowed programs, no signature
  and no proof of identity. niwa's records guard against mistakes, not against a
  program that lies.
- **Naming the session a request is made for.** The call has the field and refuses every
  value. How niwa could believe such a name is later work.
- **Taking over a session that already runs in the background.** Claude Code runs that
  one, not a program. Once it's finished and off Claude Code's list, a program may
  register it.
- **Seeing that a process has a session open.** Held sessions does that, and this
  feature needs it built first. The caller rule of tsukumogami/niwa#1723 comes after it,
  and this feature needs that too.

## Known Limitations

- If the session deletes the hold, niwa sees an ordinary finished session, and nothing
  on disk says a program had it. Unsaved work still keeps the folder. The loss shows in
  two places: `niwa sessions` no longer lists the session as the program's, and
  registering again says the hold was missing and puts it back.
- A program opened from an agent's shell counts as that agent's for as long as it runs.
  What it registers has that session as the parent and at most that session's authority.
  If it uses the shell's `unregister`, it can clear only the holds of sessions that
  session launched. The Go call isn't limited to those. Opened from the shell of an
  agent niwa can't match, the program can neither clear a hold nor report a mode. It can
  be opened another way, and a person can clear the hold.
- niwa counts a call as the person's when it sees no agent behind it, such as one from a
  scheduled job. The launch record says what niwa couldn't see.
- On a machine whose setting is `auto` or `dontAsk`, a registration is refused unless a
  dispatch it runs under narrows the mode to one niwa can bring back.
- niwa has the permission mode a program last reported. If the program changed the mode
  without a report, or after a refused one, the session runs in a mode niwa doesn't
  know. Its workers are still held to the mode on record, or to `default` when the
  session has no caller key.
- Whether a session runs is read from Claude Code's process records alone. A process
  that writes none, hasn't written it yet, or runs on another machine reads as not
  running. niwa gives no lease, so a program has to look for its own leftover process.
  Nobody has checked yet that a `claude -p` process writes one, on Linux or macOS. The
  design lists that and the other facts to check.
- An instance has one session, and a resumed session is assumed to keep its id. After
  `/clear` it has another one, which can't be registered in the same instance. Replacing
  an instance's session could be added later.
- A program could start its session in the moment between `unregister`'s check and the
  clearing. The hold is then gone while the session runs, and held sessions' own rule
  protects the folder until the process ends.
- A program that loses its copy id can't tell its sessions from another copy's. A person
  clears the hold, and the program registers again. Nothing holds the folder in between.
- After a clear, the folder still looks like one a dispatch made. So niwa may not
  recognize a person's own later chat there as theirs when it dispatches.
- A folder whose program was uninstalled stays until someone clears it.
- Releases since v0.67.15 but before this feature keep the folder and no more. They can
  still delete its idle build trees and its hook-made worktrees, list the session as
  gone, start a copy with `niwa resume`, and remove the folder with force. Before
  v0.67.15, `niwa reset` removes it without force.

## Decisions and Trade-offs

- **A hold never expires.** The alternative was to let a pass clear a registration
  that wasn't finished. niwa can't tell an unfinished registration from a program that
  hasn't been opened again, and a wrong guess loses someone's work. A kept folder
  costs disk space and one command.
- **One command clears it, not deleting a file.** Deleting the file works, and is all
  an older niwa can suggest. It checks nothing, and a person has to find the file.
- **`niwa cleanup --discard-unpushed` doesn't get past a hold.** It gives up unpushed
  work, which isn't the same as giving up someone's session. Held sessions already
  decided this for a running one.
- **`niwa stop` refuses even when nothing runs.** Saying it's stopped would be true,
  and would hide that the program may start it at any moment.
- **A session can't clear its own hold.** It would be clearing it while it runs, which
  is refused for everyone, and it can't know whether anyone will come back to it.
- **Clearing refuses when niwa can't tell, and `--unverified` gets past it.** Running it
  again later usually costs little. Where niwa can never tell, a hold with no way through
  would keep the folder for good, so a person can choose to take the risk.
- **A damaged hold answers held, not can't tell.** Something put a hold there, and only
  its text is in doubt. One answer means one set of rules for every command.
- **An agent session may register.** Refusing it was considered. It can give no more
  than `niwa dispatch` lets it give, and nothing to itself, so there's nothing more to
  guard.
- **When niwa can't tell who calls, it's the person.** The alternative was to refuse
  authority to a caller with no terminal. Desktop apps and scheduled jobs have none, and
  grants are there to stop an agent from going outside its scope by accident.
- **A grant brings dispatching with it, and naming nothing brings nothing.** A right to
  pass on is worth nothing to a session that can't dispatch. `niwa dispatch` allows
  dispatching unless told otherwise, and so does a registration that names a grant.
- **A refused mode report leaves the old mode on record.** Recording the wider mode with
  a mark was considered. It would let the session's workers go past the limit the
  refusal is there for.
- **One oldest release for the whole promise.** v0.67.15 is the first in which every
  unforced removal keeps the folder. A date per command would be more exact and harder
  to rely on.
- **`niwa worktree destroy` isn't in the table.** It removes one worktree a person
  names, and held sessions left it out for that reason.
