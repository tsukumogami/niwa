---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-registered-sessions.md
---

# PRD: Registered Sessions

## Status

Draft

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
- **Copy**: one installation of a program. Two computers' worth of settings, or two
  profiles of one app, are two copies. A program picks an id for its copy and keeps
  it across restarts.
- **Registered session**: a session a program told niwa is its own.
- **Hold**: what a registration puts on a session's folder. It lasts until it's
  cleared.
- **Running**: Claude Code has a live process with the session open, as the held
  sessions rule finds it.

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
- As an operator, I want a grant change to apply while the program is closed, so
  that I don't have to wait for it.

## Requirements

### Registering

- **R1. One call.** A program registers a session by naming the workspace, the
  instance, the session, the program and its copy. A Go call and a shell command do
  the same thing and answer the same way, except for R7's check, which is the shell
  command's. The shell command prints one JSON document when asked.
- **R2. The hold comes first.** The hold is on disk before any other record of the
  registration. When the call succeeds, all of its records are on disk.
- **R3. A crash loses nothing.** A crash at any point leaves either a folder as it
  was before the call, or a held folder that `niwa sessions` lists with its program.
- **R4. Registering again.** The same call for the same session, instance, program
  and copy succeeds. It writes what is missing, changes nothing that is there, and
  keeps the session's dispatch id. The answer says whether the session is running,
  so a restarted program knows not to start it again. When the session was known and
  its hold was missing, the answer says that the hold was missing and has been put
  back.
- **R5. Another program's session.** A registration that names a different program
  or copy from the hold's is refused. The refusal names the program and copy that
  have it.
- **R6. Other refusals.** niwa refuses a session that is registered or mapped to
  another instance, one that Claude Code lists as a background session, an instance
  that has another session or any other hold, and a name or id it can't accept. Each
  has its own reason word and changes nothing on disk.
- **R7. A session can't register itself.** The shell commands that register and clear
  are refused when an agent session runs them, from its shell or from a hook. niwa
  tells by the caller's environment naming a Claude Code session, or by a process above
  it being one. When it sees neither, it goes on. The call has no way to ask for a
  grant, and registering again never changes a recorded one. How niwa tells rests on W2.
- **R8. No silent gap.** When something a registration would use isn't there, such as
  koto, the answer says what was left out. It never reports plain success.

### While a session is registered

- **R9. Held with or without a process.** A registered session answers held, with
  the reason `open-elsewhere` and the source `registered`, whether or not it is
  running. No passage of time changes that.
- **R10. What niwa says.** The listing and every refusal give the program, its copy,
  since when, whether the session is running, and what clears the hold. The process
  is named too when there is one.
- **R11. Commands and passes** do what this table says. "Program" columns are about
  the session's process, not the program's window.

| Command or pass | Running | Not running | With force |
|---|---|---|---|
| `niwa sessions` | shown as held, with the program | same | no force |
| `niwa list --json` | row says held | same | no force |
| `niwa stop` | refuses | refuses | no force |
| `niwa resume` | refuses | refuses | no force |
| `niwa retask` | refuses | refuses | `--interrupt` doesn't override |
| Grant change | applies, notice pending | same | no force |
| `niwa mode set` | records the mode, as today | same | no force |
| `niwa reap`, `--verdict-only`, the pass before a launch | keeps the folder and its build trees | same | no force |
| `niwa retire` | refuses, no mark | same | its override doesn't help |
| `niwa destroy` | refuses | refuses | refuses |
| `niwa destroy --workspace` | refuses it all | refuses it all | no force |
| `niwa cleanup` | refuses | refuses | `--discard-unpushed` doesn't override |
| `niwa reset` | refuses | refuses | refuses |
| Sweep of hook-made worktrees | keeps them | keeps them | no force |
| Sweep of launch records | keeps the record | keeps the record | no force |
| `niwa watch` and its verbs | never act on it: a review's instance can't be registered | same | no force |
| Session watcher | leaves it alone, says why | same | no force |
| Wake pass | holds the wake, wait unspent | same | no force |
| A watcher decision for this session as parent | stays with it | stays with it | no force |
| `niwa sessions unregister` | refuses | clears the hold | no force |

- **R12. Force.** Force never deletes a registered session's folder, whether or not the
  session runs, as held sessions' R12 has it. The refusal names the command that clears
  the hold, and after that an ordinary removal works. This rests on W4.
- **R13. An unreadable hold still holds.** When niwa finds a program's hold and
  can't read all of it, the folder is kept, the session answers can't tell, and the
  output names the file to look at.

### Ending a registration

- **R14. One command.** `niwa sessions unregister <session>` clears a hold, and so does
  a Go call. The program runs it when its user ends the session. A person runs it when
  the program is gone. It takes the session's id or its instance's name, and clears a
  hold whose text is damaged too.
- **R15. What it checks.** It refuses while the session is running, naming the process
  and saying to end it first, and when niwa can't tell. A program names itself and its
  copy, and is refused when they aren't the hold's, so one program or copy doesn't clear
  another's hold. The Go call requires both names. A person leaves them out. An agent
  session is refused for every hold, by R7: another session's hold isn't its to clear,
  and its own can't be cleared while it runs. These are guards against mistakes only.
- **R16. What follows.** It prints whose hold it cleared and since when it was held.
  It deletes nothing else. From then on the folder follows the ordinary rules, so
  unpushed work still keeps it, and `niwa resume` can start the session.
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
  in a hold it doesn't know still honors the hold.

### Quality

- **R21. Paired tests.** Each test that a registered session's folder is kept has a
  twin without the hold that the same command removes.
- **R22. No key.** No test needs an Anthropic API key or a real Claude Code.
- **R23. Nothing secret.** niwa prints the program and copy, so the guide says
  neither may be a credential.

### Waiting for a decision

niwa's maintainer decides these before the parts that depend on them are built.
The other requirements hold whichever way they go.

- **W1. The grant.** What authority a registered session may be given. Until then a
  registration gives none, so the gate refuses what a session with no grant is
  refused.
- **W2. The session a call acts for.** How a program says that a registration is
  made for another session, which would be the new session's parent. Until then a
  registered session has no parent, and niwa doesn't open a koto anchor for it, since
  koto records who launched a session only when its anchor is first opened.
- **W3. The permission mode of a person's own launch.** Which mode niwa records for a
  session a person starts in a program, and how the program reports a change.
- **W4. Force once nothing runs.** Whether `--force` may delete a registered folder when
  its session isn't running. Until then it doesn't, since not running is a registered
  session's normal state between two uses of its program, and a careless `--force`
  shouldn't end the hold. The other answer changes R12, two table cells and AC12.

## Acceptance Criteria

"Registered" below means through the shell command unless it says otherwise. A test
stands in for the session's process, as held sessions' tests do.

### Registering

- [ ] **AC1.** The Go call and the shell command, each on its own prepared instance,
  leave the same records and give the same answer, apart from ids and times. (R1)
- [ ] **AC2.** With the call stopped after each write in turn, the instance is either
  unchanged or is kept by `niwa reap` and listed by `niwa sessions` with its program
  and copy. Registering again then succeeds, and there is one dispatch id and one
  lineage entry. (R2, R3, R4, R18)
- [ ] **AC3.** Registering again while the session runs succeeds, reports the process
  id, and leaves every record byte for byte as it was. (R4)
- [ ] **AC23.** After the hold's file is deleted, registering again succeeds, says the
  hold was missing, and puts it back with the same dispatch id. (R4)
- [ ] **AC4.** Registering a held session with the same program and another copy is
  refused, names the first copy, and changes no file. Each copy finds only its own
  sessions when it filters the listing by program and copy. (R5)
- [ ] **AC5.** Each case in R6 is refused with its own reason word and no file in the
  workspace changes. (R6)
- [ ] **AC6.** The shell commands that register and clear are refused from a shell under
  an agent session, for its own session and for another, and from a hook. The same
  commands succeed from a shell with neither sign, in the same folder. The recorded
  grant is unchanged. (R7, R15)
- [ ] **AC7.** With no koto on the path, registering succeeds and its answer says no
  anchor was opened. (R8)

### Holding

- [ ] **AC8.** For a registered session that isn't running, `niwa sessions` shows the
  program, copy, start of the hold and clearing command. `--json` has state `yes`,
  reason `open-elsewhere`, source `registered`. The same is true with the clock a
  year on. While it runs, the process id is there too. (R9, R10)
- [ ] **AC9.** With two registered sessions with pushed work, one of them cleared, and
  neither running: `niwa reap`, the pass before a dispatch, and unforced `destroy`,
  `cleanup`, `reset` and `retire` each keep the registered folder and remove or remake
  the cleared one. Every refusal names the program and what clears the hold. A refused
  `retire` leaves no mark. (R11, R21)
- [ ] **AC10.** `stop`, `resume`, `retask` and `retask --interrupt` are refused, name
  the program and start no process, running and not running. (R11)
- [ ] **AC11.** A grant change on a registered session succeeds, reports its notice as
  pending with the reason word, and starts and signals no process. (R11)
- [ ] **AC12.** `destroy --force`, `reset --force` and `cleanup --discard-unpushed` refuse
  a registered session's folder, running and not running, and name the clearing command.
  A running process is still alive after. Once the hold is cleared, `destroy` without
  force removes the folder. (R12)
- [ ] **AC13.** A reap leaves a registered session's idle build tree, its hook-made
  worktree and its launch record in place, though the launch record is over an hour
  old and there is no transcript. It removes those of an unregistered twin. (R11)
- [ ] **AC14.** The wake pass leaves a registered session's wait unspent. The watcher
  records it as open elsewhere, and a worker whose parent it is waits past the
  missing-parent time with its question still addressed to it. (R11)
- [ ] **AC15.** A hold with its program line damaged still keeps the folder in every
  removal of AC9, and `niwa sessions` reports `unknown` and names the file. A hold with
  an extra line niwa doesn't know reads as if the line weren't there. (R13, R20)
- [ ] **AC16.** The one-line hold `niwa dispatch` writes keeps its folder as today,
  isn't shown as a registration, and refuses a registration on its instance. (R6)

### Ending

- [ ] **AC17.** `niwa sessions unregister` refuses while the session runs and names
  the process, refuses when the process records can't be read, and refuses a caller that
  names another program or another copy. The hold is unchanged each time. The Go call
  without a program or copy is refused. (R15)
- [ ] **AC24.** Without the program's names, and by instance name, it clears a hold whose
  text is damaged, and one left by AC2's crash straight after the hold. (R14)
- [ ] **AC18.** With nothing running it prints the program, copy and start of the
  hold. The command is the one `niwa sessions` printed. The next `niwa reap` removes the folder when its work is pushed, and keeps it
  for the ordinary reason when it isn't. (R14, R16)
- [ ] **AC19.** After AC2's crash cases, with the clock a year on, `niwa reap` still
  keeps the folder. (R17)

### Records and older releases

- [ ] **AC20.** The dispatch id in the registration's answer is the one in `niwa list
  --json` and `niwa lineage list --json`. (R18)
- [ ] **AC21.** With the released v0.67.15 binary, reap, the pass before a dispatch,
  and unforced destroy, cleanup and reset keep a registered folder and remove an
  unregistered twin. Its refusal shows the hold's first line whole, with the program,
  the copy and what to do, for a program name and copy id of the longest length.
  (R19, R24)
- [ ] **AC22.** Inside a registered session, `niwa authority check` reports no named
  grant, and the gate denies a guarded command and logs it. (W1's state until it is
  decided)

## Out of Scope

- **Asking the program about a session, or stopping, messaging or removing one
  through it.** The program has to answer for those, so they are later work. This
  feature only records what they need: the program and its copy.
- **Preparing the folder and building the launch.** That has its own design.
- **Checking who a program is.** There is no list of allowed programs, no signature
  and no proof of identity. niwa's records guard against mistakes, not against a
  program that lies.
- **Taking over a session that already runs in the background.** A registration is for
  a session niwa didn't start.
- **Seeing that a process has a session open.** Held sessions does that, and this
  feature needs it built first.

## Known Limitations

- If the session deletes the hold, niwa sees an ordinary finished session, and nothing
  on disk says a program had it. Unsaved work still keeps the folder. The loss shows in
  two places: `niwa sessions` no longer lists the session as the program's, and
  registering again says the hold was missing and puts it back.
- A program that uses the shell command and was itself started by an agent session is
  refused. It has to be started some other way, or use the Go call.
- A program that loses its copy id can't take its sessions back. A person clears the
  hold, and the program registers again.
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
  is refused for everyone, and only the person or the program knows that nobody will come
  back to it.
- **Clearing refuses when niwa can't tell.** Running it again later costs little. If
  the records stay unreadable, their message says how to fix that.
- **One oldest release for the whole promise.** v0.67.15 is the first in which every
  unforced removal keeps the folder. A date per command would be more exact and harder
  to rely on.
- **`niwa worktree destroy` isn't in the table.** It removes one worktree a person
  names, and held sessions left it out for that reason.
