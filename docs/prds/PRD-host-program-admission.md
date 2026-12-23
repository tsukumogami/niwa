---
schema: prd/v1
status: Draft
problem: |
  A person who starts sessions through a desktop app or a scheduled job can't
  make those sessions count as theirs. niwa can't tell such a program from an
  agent working on its own, so the sessions get no authority. The one way
  round it is a machine-wide switch that trusts every program without a
  terminal, and nothing records which program started what.
goals: |
  A person says once that a named program acts for them, with or without a
  terminal. What it starts can then hold what they could have given it by
  hand, inside the same limits, and every record names the program. No agent
  session or program can say it for them, and they can take it back.
upstream: docs/briefs/BRIEF-host-program-admission.md
motivating_context: |
  niwa is gaining a library, so programs other than its own command will start
  sessions. A desktop app is the first. Without this, the sessions its window
  opens can't merge, close or hand on anything.
---

# PRD: host-program-admission

## Status

Draft

## Problem Statement

niwa gives a session authority because a person started it. At a terminal it
can see that: no agent is above the command, and a terminal is there. A launch
from a desktop app or a scheduled job has no terminal, and neither does a
process an agent started in the background, so niwa can't tell them apart. It
gives such a launch no authority. The session runs, then stops at the first
step that needs permission, and the person has to start it again by hand.

The way round it today is a machine-wide list of commands that count as the
person's when there's no terminal. It names commands, not programs. A person
who lists the launch command for one scheduled job has also listed it for
everything else on the machine that runs without a terminal.

The records don't help afterwards. A launch made that way holds the person's
authority while its launch record says the caller is unknown. The log line has
no program, no session and no outcome, and a refused launch leaves no line at
all.

This matters now because niwa's library will let other programs start
sessions directly. The people using those programs may never open a terminal.

## Goals

- A person who only uses a desktop app can start sessions that hold authority.
- A person can let one scheduled script act for them without letting anything
  else on the machine do so.
- The person's decision stays the person's: no agent session and no program
  makes it, and none gains by running a program the person chose.
- Anyone reading the records can say which program started a session, and for
  whom, including the launches that were refused.
- The decision can be taken back, and the next launch shows it.

## User Stories

- As a person who works only in a desktop app, I want to tell niwa once that
  the app acts for me, without a terminal, so that a session I start there can
  finish work that ends in a merge.
- As a maintainer with a script that runs every morning, I want its sessions
  to close the issues they resolve while I'm asleep, so that I don't have to
  open the door to every other program on the machine.
- As the owner of a machine where agents work all day, I want an agent that
  runs my admitted script to get no more than its own session holds, so that
  admitting a program isn't a way round the limits I set.
- As the author of a desktop app that hosts sessions, I want to ask niwa
  whether my app is admitted and what the person must do, without starting
  anything, so that I can show that step instead of a failed launch.
- As the same author, I want to pass on a hosted session's request under that
  session's name, so that a helper it asks for is its child and not mine.
- As a person who stops using an app, I want to withdraw it and read back what
  it started, so that I can decide whether anything needs undoing.

## Requirements

In this document, to *admit* a program is to record that it acts for a person.
It has nothing to do with the free-disk check that also goes by the name of
launch admission. An *app* is a program identified by its own executable
file. A *script* is a file an interpreter runs.

### Admitting and withdrawing

- **R1. Only a person admits.** niwa records an admission only when the person
  running the machine's account gives it, in one of two ways: at a terminal
  with no agent above the command, or by answering yes in a window niwa itself
  opens. A request from an agent session is refused, and no window opens for
  it. A program may ask niwa to open the window, and can't answer it.
- **R2. It works without a terminal.** On macOS, and on Linux with a graphical
  session and a dialog program niwa trusts, a person can admit an app without
  a terminal and without niwa on their PATH. Where niwa can't open a window,
  nothing is admitted, and the answer gives the exact terminal command, with
  niwa's full path.
- **R3. The person sees what they're agreeing to.** Before the yes, niwa
  shows the program's name, its full path, whether it's an app or a script,
  and says that sessions it starts will count as started by the person. For a
  script it adds that everything the script runs acts with that standing. Text
  that comes from the program is shown as plain text and can't change the rest
  of the message.
- **R4. A no is a no.** A closed window, an error or no answer within two
  minutes counts as no. After a no, a program's request opens no window for
  the same path for 24 hours. Only one window is open at a time. The terminal
  way is never blocked by this.
- **R5. Withdrawing.** A person can withdraw an admission in the same two
  ways. The program's next launch or authority change isn't the person's. A
  session it already started keeps what it was given, including when it's
  resumed.
- **R6. Listing.** A person can list the admitted programs, with each one's
  name, path, kind, when it was admitted and whether it would be recognised
  now. Anyone may read the list, and reading it changes nothing.

### Which program it is

- **R7. An app is recognised by its place.** The program that calls niwa
  counts as an admitted app only when the file it's running from is the one at
  the admitted path. A copy anywhere else, under any name, isn't admitted. A
  claim about its own name or path, in arguments, environment or the request,
  never makes a program admitted.
- **R8. A script is recognised only when niwa starts it.** A person's job
  starts an admitted script through niwa by its name. niwa checks that the
  file's contents are exactly the admitted ones, runs those contents, and
  counts later calls from that run as the script's. A script started any other
  way isn't admitted, whatever its path or contents.
- **R9. Any edit to a script ends its recognition.** After the file changes,
  the script is refused until a person admits it again. The same holds for an
  app whose file is inside a niwa workspace or a git working tree.
- **R10. Some things can't be admitted.** niwa refuses to admit an
  interpreter, a shell, niwa itself, or a path that changes between starts,
  and says which it is.
- **R11. An update to an app** installed outside a working tree keeps its
  admission while its path stays the same, unless the design records that apps
  must be unchanged too (see Decisions and Trade-offs).
- **R12. An agent above wins.** niwa looks for an agent above the caller
  before it looks at any admission, both when it starts a script and at each
  launch. When there is one, or when a process above can't be read in a way
  that leaves the answer open, the admission isn't used. The request is that
  session's, or nobody's.

### What an admitted program's requests count as

- **R13. The same as the person's.** A launch or an authority change by an
  admitted program counts as made by the person who admitted it. It may name
  authorities, a level and the right to pass them on. The session has no
  parent session.
- **R14. The same limits.** The machine's and the workspace's ceilings, and
  the share a session with no parent starts from, bind it as they bind the
  person. A request past a limit is refused, and nothing is launched.
- **R15. Launches and authority changes only.** Stopping, removing, resetting,
  resuming and every other command treat an admitted program as they treat any
  caller without a terminal today.
- **R16. A program that isn't admitted** gets what it gets today: its launch
  goes ahead with no authority unless it asks for some, and then it's refused.
  The refusal says that the program isn't admitted and what the person must
  do.

### Asking for a session

- **R17. On behalf of a session.** When a program passes on a hosted session's
  request with that session's own caller key, the request is that session's:
  the new session is its child, bounded by what it holds. The program's
  admission adds nothing. A key that matches no session is refused, and never
  falls back to the program's standing.
- **R18. A program that hosts sessions must say.** When niwa knows that the
  calling program hosts live sessions, a request that neither carries a
  session's key nor says it's the program's own is refused with its own
  reason.

### Reading and recording

- **R19. A program can read its own state.** It can ask whether it's admitted
  and, if not, why and what the person must do. The answer starts nothing,
  opens no window, writes nothing, needs no terminal, and has a form for
  programs and one for people.
- **R20. Records name the program.** The records of a launch or an authority
  change by an admitted program name the program and the person, apart from a
  person at a terminal.
- **R21. The log.** Every launch and authority change that rests on an
  admission, or was refused for want of one, leaves one line: when, the
  program's name and path, the person, what was asked, and whether it went
  ahead or why not, with the session it started when there is one. Each
  admission and withdrawal leaves a line too. If the line can't be written
  before the launch, the admission isn't used. The log has a fixed size bound.
- **R22. One rule.** niwa's command and its library give the same answer for
  the same caller and the same request.

### Keeping it safe

- **R23. Agents can't write admissions.** Admissions are kept in the account's
  own home, taken from the system's user database. niwa's gate refuses an
  agent session's direct write to the admissions file and to an admitted
  program's file, and the file's path is on the documented list of places to
  deny agents.
- **R24. A doubtful record admits nothing.** When the admissions file has the
  wrong owner or mode, is a link or has a second name, can't be parsed, or
  holds something this niwa doesn't know, no admission it affects is used, and
  the answer says so.
- **R25. A changed home isn't followed.** When the caller's environment points
  niwa's configuration away from the account's own home, no admission is used,
  so a caller can't pick its own ceilings.
- **R26. Older and newer together.** An older niwa on the same machine ignores
  admissions. A session an admitted program started reads there with the same
  authority or less. Records that don't involve an admitted program are byte
  for byte what they are today.
- **R27. The machine-wide switch.** In the release that brings admission, a
  launch that relies on the switch's launch entry still works and prints how
  to admit the program instead. From the second minor release after it, that
  entry has no effect. Its name stays recognised, so the list's other entries
  keep working. Those entries don't change.
- **R28. It's quick.** Checking a caller against the admissions adds no more
  than 50 ms to a launch for an app. For a script or an app that must be
  unchanged, reading its file is extra.

## Acceptance Criteria

Every test runs in a temporary account home with stand-in programs. None opens
a real window or starts a real agent session.

### Admitting and withdrawing

- [ ] At a terminal with no agent above, admitting an app records it, and it
      appears in the list with its name, path, kind and time.
- [ ] From a process below a stand-in agent, admitting is refused with its own
      reason, the admissions file is unchanged, and the stand-in dialog wasn't
      started. The same holds for withdrawing.
- [ ] From a program without a terminal, a request opens the stand-in dialog
      once. A yes admits the program. A no, a closed dialog, an error, and no
      answer after two minutes each leave it unadmitted.
- [ ] After a no, a second request for the same path within 24 hours opens no
      dialog and says why. The terminal command still admits it.
- [ ] While one dialog is open, a second request is refused and opens none.
- [ ] With no dialog program available, the request is refused, and the text
      holds the terminal command with niwa's full path.
- [ ] The dialog's text holds the name, the full path, the kind and the
      sentence about counting as the person's, and the extra sentence for a
      script. A program name with quotes, a line break and control characters
      changes none of the other text.
- [ ] Admitting an interpreter, a shell, niwa itself, and an app under a
      per-start mount path are each refused, with text naming which it is.

### Recognising a program

- [ ] An admitted app's launch that names an authority within the ceilings
      starts a session that holds it, with no parent session.
- [ ] A copy of the same app at another path, and one renamed in the same
      folder, are treated as not admitted.
- [ ] A program that sets its arguments, its process name and its environment
      to those of an admitted app is treated as not admitted.
- [ ] A script started through niwa by its admitted name can launch a session
      that holds an authority. The same script run directly can't.
- [ ] After one byte of the script changes, starting it through niwa is
      refused and nothing in it runs. After it's admitted again, it starts.
- [ ] An app inside a git working tree is refused after its file changes.
- [ ] An app outside any working tree, replaced by a new file at the same
      path, is recognised. (If the design records that apps must be unchanged,
      it's refused until admitted again.)
- [ ] An admitted app and an admitted script, each started below a stand-in
      agent with no caller key, get no authority from the admission. With the
      session's key, they get that session's standing.
- [ ] niwa refuses to start a script when it already has child processes.
- [ ] A process started by another niwa command, and one whose script was
      withdrawn while it ran, aren't counted as the script's.

### What it gets

- [ ] An admitted program can launch with a level and with the right to pass
      an authority on, and can change the authority of a session it started.
- [ ] A launch that asks for more than the machine's ceiling, and one past the
      workspace's, are refused, and no instance is made.
- [ ] Stop, destroy, reset, cleanup and retire give an admitted program the
      same answer as an unadmitted one.
- [ ] A program that isn't admitted launches a session with no authority when
      it asks for none, and is refused when it asks for one. The refusal names
      the program's path and what the person must do.
- [ ] After a withdrawal, the next launch that names an authority is refused.
      The session started before still holds its authority, and still does
      after it's stopped and resumed.

### On behalf of a session

- [ ] With a hosted session's caller key, the launch is that session's child
      and can't hold what the session lacks, though the program is admitted.
- [ ] With a key that matches no session, the launch gets no authority.
- [ ] When the caller is known to host live sessions, a request that says
      nothing about who asks is refused with its own reason. The same request
      marked as the program's own goes ahead.

### Reading and recording

- [ ] The read of its own state answers for an admitted, an unadmitted, a
      withdrawn and an edited program, each with its own reason and the
      person's step, and changes no file.
- [ ] The launch record and the authority record of an admitted program's
      session name the program and the person.
- [ ] A launch that went ahead, one refused, an authority change, an admission
      and a withdrawal each leave exactly one log line with the fields R21
      names. With the log unwritable, the launch gets no authority.
- [ ] The log stays under its bound after 100,000 lines.
- [ ] For each case under "Recognising a program", niwa's command and its
      library give the same outcome and reason.

### Keeping it safe

- [ ] The gate denies a stand-in session's write to the admissions file, and
      to an admitted program's file, by the file tools and by a shell
      redirect.
- [ ] The guide's list of places to deny agents holds the admissions file's
      path, and a test fails when it doesn't.
- [ ] With the admissions file group-writable, a symbolic link, given a second
      hard link, cut short, or of a newer version, no program is admitted, and
      the text says which problem it is.
- [ ] An admission with a field this niwa doesn't know isn't used. The others
      in the file are.
- [ ] With the caller's home or configuration directory pointing elsewhere, no
      admission is used.
- [ ] The last release before this one reads a session an admitted program
      started, and gives it the same authority or less. Records of a launch at
      a terminal are byte for byte the same with and without this feature.
- [ ] With the switch's launch entry set, an unadmitted program's launch works
      and prints how to admit it. In a build set to the later release, it has
      no effect, and the other entries in the list still work.
- [ ] A check of 100 admissions adds no more than 50 ms to an app's launch,
      as the median of 20 runs.

## Out of Scope

- **The library's launch call and the call that registers hosted sessions.**
  They use these rules and are built separately. Until sessions can be
  registered, niwa can't know a program hosts any, so R18 waits for it.
- **Removal, stopping and resuming by an admitted program.** A later feature
  may let one remove an instance by force on the person's word. The record
  leaves room for it, and nothing is built.
- **Limiting an admission** to some authorities or one workspace. The ceilings
  already bound what any launch can hold.
- **An app's own screens.** niwa says what the person must do. The app decides
  how to show it.
- **Who published a program.** niwa doesn't check signatures or vouch for
  where a program came from.
- **Stopping an agent that has left its session** and runs as the person's
  user. That takes a sandbox around the agent.
- **Capping a session's permission mode** by who launched it. An admitted
  program's launch follows the machine's and the workspace's settings, as a
  person's does.
- **Other tools asking for the same admission** before they act for a person.

## Known Limitations

- An admission says which file a program is, not what the program will do. An
  app that does what any caller tells it lends the person's standing to that
  caller, and a script that runs commands from files others can write does the
  same.
- A process an agent starts outside its own session can run an admitted
  program, or write the admissions file. niwa can't tell that process from the
  person's own. Only running agents in a sandbox stops it.
- A process running as the same user can run the admitted app's real file and
  still control what it does. Recognising the file doesn't rule that out.
- An app is recognised by its place, so niwa doesn't notice when something
  outside its gate replaces the file.
- The gate runs in a session's hooks. A session started without them can write
  what the gate would have refused. The check of a script's contents doesn't
  depend on the gate, and the protection of an app's file does.
- A script's contents are checked, and the modules and files it loads aren't.
- A program that can control the desktop could answer the window. Opening it
  only for callers with no agent above narrows that, and doesn't end it.
- On Linux, an account that isn't in the local user file can't use admission.

## Decisions and Trade-offs

- **How strongly an app proves itself.** The person who owns niwa's direction
  is choosing between an app's place alone, its place and unchanged contents,
  and a yes at each start. Scripts must be unchanged under all three. These
  requirements hold for each, apart from R11 and its criterion, which name the
  one difference. The design records the choice.
- **niwa starts scripts.** The alternative was to read the script's path from
  the interpreter's arguments. A process chooses its own arguments, so that
  would prove nothing. The cost is one changed line in a scheduled job.
- **A secret key held by the program** was rejected. Every script would have
  to change, and any process of the same user could read it.
- **A publisher's signature** was rejected. Linux has no equivalent, and a
  person's own script has no publisher.
- **An admitted program may give the right to pass an authority on.** Leaving
  it out would send a person back to a terminal for any session that
  coordinates others. The right never exceeds the ceilings, and the person is
  told that sessions count as theirs.
- **No limits per admission.** They'd add questions to a window meant to be
  answered in seconds. An unknown field makes an admission unusable (R24), so
  a limit added later can't be ignored by an older niwa.
- **Two copies are two programs.** Sharing an admission between copies would
  need a way to say they're the same program, and an updated one no longer is.
- **The switch's launch entry retires; the others stay.** Admission replaces
  it exactly. Nothing here replaces the removal and review entries.
- **A program may ask for the window.** The alternative was to show only a
  terminal command, which leaves out the person who has no terminal. The
  person's yes is still the only thing that admits.
