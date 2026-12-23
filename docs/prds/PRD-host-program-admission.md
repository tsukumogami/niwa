---
schema: prd/v1
status: In Progress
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
absorbed:
  - docs/briefs/BRIEF-host-program-admission.md
motivating_context: |
  niwa is gaining a library, so programs other than its own command will start
  sessions. A desktop app is the first. Without this, the sessions its window
  opens can't merge, close or hand on anything.
---

# PRD: host-program-admission

## Status

In Progress

Absorbed [BRIEF-host-program-admission](docs/briefs/BRIEF-host-program-admission.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** niwa gives a session authority because a person started
it, and only a terminal shows it that. A person who clicks a button in a
desktop app, or schedules a job, stands behind the launch just as much, and
their session stops at the first step that needs permission. The way round it
trusts every program on the machine that has no terminal, and leaves no record
of which one started what.

**The outcome a user should get.** A person decides once that a program acts
for them, even if they never open a terminal, and then stops thinking about
it. What it starts can hold what they could have given it by hand, and no more.
They can see which program started each session, and take their word back.

**How it goes.** Someone with only a desktop app presses start, is shown the
one step that's theirs, takes it, and is never asked again unless something
about the app changes. A maintainer admits a morning script, and its session
closes issues while they sleep. An agent that runs that script gets what its
own session holds, and one that asks for another program to be admitted puts
nothing on the person's screen. An app passes on a hosted session's request,
and the helper is that session's child. Someone withdraws an app, and its next
launch is refused while a running session finishes its work.

**Where the edges are.** In: admitting and withdrawing, what makes a program
the admitted one, what its requests count as, requests on a session's behalf,
its read of its own state, the records and the log, and the machine-wide
switch. Out: the library's launch call and its register of hosted sessions,
forced removal, an app's own screens, an agent that has left its session, who
published a program, and checking who resumes a session.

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
- Anyone reading the records can say which program a session was started as,
  and for whom, including the launches that were refused.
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
launch admission.

- An *app* is an executable file that doesn't start with an interpreter line
  (`#!`). A *script* is a file that does. Nothing else can be admitted.
- The *calling program* is, for niwa's library, the process that loaded it,
  and for niwa's command, the process that started niwa directly. niwa doesn't
  look past a shell or a wrapper to find an app.
- *An agent above* means an agent's process above the caller, or an agent's
  marks in the caller's environment. Either one counts.
- *Recognised* means that niwa finds the calling program to be an admitted one
  and uses the admission.

### Admitting and withdrawing

- **R1. Only a person admits.** niwa records an admission only when the person
  whose account it is gives it: at a terminal with no agent above the command,
  or by answering yes in a window niwa itself opens. Any request with an agent
  above it, or below a process that can't be read (R16), is refused with its
  own reason, and no window opens. So is the terminal command when it runs
  without a terminal.
- **R2. An app can be admitted without a terminal.** An app may ask niwa to
  open the window for the app itself, never for another file, and can't answer
  it. This works on macOS, and on Linux in a graphical session, without niwa on
  the person's PATH. The window comes from a dialog program at a fixed system
  path that only the system's administrator can write. Without one, or without
  a graphical session, the request is refused, and the answer gives the exact
  terminal command with niwa's full path. A script is admitted at a terminal.
- **R3. The person sees what they agree to.** Before the yes, niwa shows the
  program's name, its full path, whether it's an app or a script, and that
  sessions it starts will count as started by the person. For an app whose
  other versions will count too (R9), it says so and names the source they
  must come from. For a script it shows the interpreter and the arguments, and
  says that everything the script runs acts with that standing. Text that
  comes from the program or its installer is shown as plain text, with control
  characters removed, and can't change the rest.
- **R33. The person is told about permission prompts.** Before the yes, in the
  window and at the terminal alike, niwa says plainly that sessions the program
  starts follow the workspace's permission setting, and that in a workspace
  that skips permission prompts they skip them too. It says so for apps and
  scripts, whatever the setting is at that moment.
- **R4. A no is a no.** After a no, or when the person closes the window, the
  program stays as it was, and no window opens for the same program for 24
  hours. Anything else that ends the window without an answer isn't a no: two
  minutes passing, an error, or the program cancelling or ending. The program
  stays as it was then too, and no window opens for it for one minute, so a
  program can't open one after another. "The same program" here is the same
  path, or another version, by tsuku's records, of the app that was refused.
  Admitting and withdrawing are held back separately. An account has at most
  one of these windows open at a time. None of this limits the terminal.
- **R34. The window follows the program.** When the program cancels its request
  or ends while niwa's command holds the window open, the window closes within
  two seconds, and a program cancels by sending that command a stop signal. In
  either case an answer given after that records nothing. When the library
  holds it, a cancelled request does the same. If the program itself ends
  there, an answer records nothing, the window goes away by itself within the
  two minutes, and the wait before the next is three minutes, not one.
- **R5. Withdrawing.** A person can withdraw any program at a terminal, and an
  app may ask for the window to withdraw itself, under the same rules. The
  program's next launch or authority change isn't the person's. A session it
  already started keeps what it was given, including after it's stopped and
  resumed.
- **R6. Listing.** niwa lists the admitted programs with each one's name, path,
  kind, time of admission, whether the file is there, whether it's unchanged
  where R10 or R11 asks for that, and for an app under R9 the versions that
  count now. Anyone may read the list. Reading it changes no file.
- **R7. Names.** Each admission has a name, unique for the account, of
  lowercase letters, digits and hyphens. niwa takes it from tsuku's name for
  the tool when tsuku installed the app, and otherwise from the file's name,
  unless the person gives one. A program can't suggest its own, because it
  could pose as another, and the full path always stands beside the name. A
  name another admission holds is refused at a terminal. In the window, niwa
  adds a number to it and shows the result. Admitting the same path again, or
  another version of an app tsuku installed whether or not R9 counts it, shows
  what changed, and a yes replaces that admission and keeps its name. A no
  leaves the old one as it was.

### Which program it is

- **R8. An app is recognised where its installer put it.** The calling program
  is an admitted app only when the file it's running from is the one at the
  admitted path, or in a version folder that meets R9. For an app tsuku
  installed, R9 applies to the admitted version too. A copy anywhere else isn't
  recognised, under any name.
  Nothing the caller says about itself, in arguments, environment or the
  request, makes it admitted. An app that tsuku didn't install, updated at the
  same path, stays admitted.
  One that was open during the update stays recognised on Linux, and on macOS
  when the new file was moved over the old one. On macOS, when the old file was
  deleted first, the system can't say where the app was started from, and the
  answer says to restart it.
- **R9. Every version tsuku installed.** tsuku gives each version of an app its
  own folder. When a person admits an app that tsuku's records say it
  installed, niwa keeps with the admission what tsuku recorded about that
  version. A version, the admitted one included, is recognised only while
  tsuku's records hold it, the calling program runs from the same place inside
  that version's own folder, and its record matches what niwa kept. A version
  whose name doesn't start with a digit counts only when it's the admitted one,
  so niwa never counts a version whose folder its gate wouldn't protect (R27).
  These must match: the tool's name, every install step in order with all its
  settings, the check tsuku runs after installing, the dependencies with their
  steps, and each download's address. Before comparing, niwa puts a fixed word
  for the version's own number, and for each dependency's, wherever it stands
  in those, and leaves out checksums and sizes. When the calling version is the
  admitted one, those must match too. Times and tsuku's own name for the
  recipe's source aren't compared. A version still counts after tsuku removes
  the admitted one. If anything differs, the version isn't recognised until a
  person admits it. If the records can't be read or understood, no version is
  recognised, and the answer says why. An app that's still running from a
  version that was removed, or from the trash, isn't recognised, and the answer
  says to restart it. A program inside one of tsuku's version folders that has
  no complete record can't be admitted, and the answer says to install it
  again. An app from another installer that makes a folder for each version is
  admitted again after an update.
- **R10. An app agents work on must be unchanged.** When the app's file is
  inside a niwa workspace or a git working tree, at its admission or at the
  time of a launch or change, its contents must also be exactly the admitted
  ones. One that was in such a place when admitted stays under this rule until
  it's admitted again, wherever the place goes. This holds for a
  version under R9 too, so there each new version must be admitted again, which
  replaces the one before (R7). For an app in such a place, when niwa can't
  tell that the file at the path is the one running, the app isn't recognised,
  and the answer says to restart it.
- **R11. A script is recognised only when niwa starts it.** A person's job
  starts an admitted script through niwa by its name. niwa checks that the
  file's contents are exactly the admitted ones, and runs those contents and
  no others. A script started any other way isn't recognised, whatever its
  path or contents. After any change to the file, starting it is refused until
  a person admits it again.
- **R12. What a script starts with.** The arguments are fixed when it's
  admitted, and the start accepts none. The interpreter is the file resolved
  when it's admitted, whatever PATH or a link says later. If that file is gone,
  the start is refused. The script starts in the account's home with empty
  input, and with an environment niwa builds from a short documented list. Its
  PATH holds the folder of the niwa that started it and the system's own
  folders. Nothing else from the caller's environment reaches it, apart from an
  agent's marks and a caller key, which niwa passes on so that R16 and R21 hold
  for every call below.
- **R13. What counts as the script's.** A call counts as the script's while the
  niwa process that started it is alive above the caller, no other niwa process
  stands between the two, and the admission still stands. A call by an admitted
  app that the script runs is the app's. niwa refuses to start a script when
  its own process already has children it didn't start. The script's standing
  reaches calls to niwa's command. niwa's library runs inside another program
  and can't confirm the niwa above it, so there a call from a script counts as
  one from a program that isn't admitted.
- **R14. Scripts need a niwa that can be relied on.** niwa admits and starts
  scripts only on a platform where it can tell that its own running program is
  the one that was released, with nothing loaded into it. Elsewhere both are
  refused, with a reason that says so. Linux is a platform where they work, and
  the documentation lists every one. Apps aren't affected.
- **R15. Some files can't be admitted.** niwa refuses an interpreter or shell
  it knows, niwa itself, a script whose interpreter it doesn't know how to
  start safely, and a path the system makes anew for each start, and says
  which it is. The documentation lists each kind.
- **R16. An agent above wins.** niwa looks for an agent above the caller before
  it looks at any admission, when it starts a script and at each launch or
  change. If there is one, the request is that session's when it carries the
  session's caller key, and otherwise has no standing. A script an agent starts
  still runs, with that standing and no more. If a process above can't be read,
  and it isn't one of the system's own that niwa passes over today, the
  admission isn't used, and the answer says why.

### What an admitted program's requests count as

- **R17. The same as the person's.** A launch by a recognised program counts as
  made by the person who admitted it. It may name authorities, a level and the
  right to pass them on. When it names none, the session gets what the person's
  own launch would without naming any. An app's request has to say it's the
  app's own (R22). The session has no parent session. The
  program may change the authority of any session the person could.
- **R18. The same limits.** For a launch and for an authority change, the
  machine's and the workspace's ceilings, and the share a session with no
  parent starts from, bind it as they bind the person. A request past one is
  refused, and nothing is launched or changed.
- **R19. Launches and authority changes only.** Every other command treats an
  admitted program as it treats any caller without a terminal today.
- **R20. A program that isn't admitted** is treated as it is today: a launch
  that asks for no authority goes ahead with none, and one that asks is
  refused, apart from the time R31 gives the machine-wide switch. The refusal
  says that the program isn't admitted and what the person must do.

### Asking for a session

- **R21. On behalf of a session.** When a request carries a session's own
  caller key, it's that session's, whether or not the program is admitted. The
  new session is its child, bounded by what it holds. A key that matches no
  session is refused with its own reason, and no instance is made. Below an
  agent, a launch with such a key goes ahead with no standing, as it does
  today. A key is looked up only in the workspace the request is for. The
  refusal tells a person whose terminal still holds an ended session's key to
  open a new one, and a program that asks for another workspace's session to
  ask in that session's own.
- **R22. An app says who asks.** An app may host sessions, and only the app
  knows whether a request is its own or a session's. So an app's admission is
  used only when the request says who asks: the app itself, or a session by its
  caller key. When it doesn't say, today's answer stands. Without a terminal, a
  launch that names no authority goes ahead with none and the level `strict`,
  as before the app was admitted. One that names an authority, a level or a
  pass-on right is refused with its own reason, and so is an authority change.
  By niwa's command, a launch from a terminal still counts as the person's, and
  so does one on a machine whose switch lists launches, for as long as R31
  keeps that entry. Through the library neither counts: a launch that names
  nobody always gets no authority and `strict`, and one that asks for authority
  is refused. A session launched with nobody named never starts in a wider
  permission mode than `default`, nor in Codex, unless the person's terminal or
  that switch counts for it. With no agent above, a request that carries a
  session's key and also says it's the program's own is refused with its own
  reason. Saying so gives nothing by itself: a program that isn't admitted, one
  below an agent, and a person at a terminal get what they get without it. A
  script needn't say, because niwa started it.

### Reading and recording

- **R23. A program can read its own state.** It learns whether it's admitted
  and, if not, the reason and what the person must do. The answer comes in a
  form for programs and one for people. An app also learns whether niwa would
  open the window for it now, and if not, why and from when it would. An agent
  above, a recent no, a window already open and a missing dialog program are
  each told apart. The answer also says whether this niwa lets an app say that
  a request is its own (R22), so an app needn't compare versions. The read
  starts nothing, opens no window, changes no file and needs no terminal.
- **R24. Records name the program.** The records of a launch or an authority
  change by a recognised program name the program and the person, so that they
  can be told apart from those of a person at a terminal. They say that the
  request was made as that program, which is what niwa saw, and claim no more.
- **R25. The log.** These leave one line each: a launch or authority change
  that rests on an admission, one by a recognised program that is refused, one
  that asks for authority and is refused for want of an admission, a start of a
  script whether allowed or refused, and an admission and a withdrawal that
  took effect. A line holds the time, the program's name and path, the person,
  what was asked, and allowed or the reason it wasn't. For an app it also says
  that the program called the request its own, which is all niwa knows about
  who asked. A launch's line also
  holds the launch's id, and is written before anything is created. A launch
  that fails later adds a second line with the same id. If the line can't be
  written, a launch, an authority change, a script's start and an admission are
  refused. A withdrawal goes ahead, and says that it wasn't logged. The log
  keeps at least its newest 4 MiB of lines, within 8 MiB. Its path is
  documented, and niwa's gate refuses an agent session's write to it. What a
  caller supplies is cut to a fixed length in a line, so refused requests can't
  fill the log quickly.
- **R26. One rule.** niwa's command and its library give the same answer and
  the same reason for the same caller and the same request, with two
  exceptions: a call below a script (R13), and a request that names nobody,
  from a terminal or under the machine-wide switch (R22). What's built here is
  the one decision both use, the library's read of R23 and its request for the
  window, and the command's launches and changes. The library's launch call
  uses the decision when it's built.

### Keeping it safe

- **R27. Agents can't write admissions.** Admissions are kept in the account's
  own home, as the system's user database gives it. niwa's gate refuses an
  agent session's write to the admissions file, to the file of an admitted app
  whose contents aren't checked, and for such an app under R9 to its version
  folders and to tsuku's records, by the file tools and by the shell writes it
  can read. Moving or removing a folder that holds one of these is refused too.
  No grant or role lifts these refusals, and their message says that only the
  person can make the change. A script, and an app that was admitted under R10,
  can be edited: the change ends the recognition. An agent can still install
  and upgrade tools with tsuku, admitted apps included. The admissions file's
  path is on the documented list of places to deny agents.
- **R28. A doubtful record admits nothing.** When the admissions file has the
  wrong owner or mode, is a symbolic link, has a second hard link, can't be
  parsed or is of a newer version, no admission is used. When one admission
  holds a field this niwa doesn't know, that one isn't used. The answer says
  which it was. A person's next admission at a terminal sets a file that can't
  be used aside and starts a new one, so each program is admitted again. A file
  of a newer version is left as it is, and the answer says to update niwa.
  niwa never writes an admissions file it wouldn't accept itself: an admission
  that would make it too large is refused, and the ones on file stay in force.
- **R29. A changed home isn't followed.** When the caller's `HOME` or
  `XDG_CONFIG_HOME` puts niwa's configuration anywhere other than where it
  would be with `HOME` set to the account's home and `XDG_CONFIG_HOME` unset,
  no admission is used, so a caller can't pick its own ceilings. The answer
  names the variable, and says that admissions can't be used while it's set
  that way. The
  place of tsuku's records is fixed when the app is admitted, and the caller's
  environment doesn't change it.
- **R30. Older and newer together.** An older niwa on the same machine ignores
  admissions, and leaves the admissions file as it is. It reads a session a
  recognised program started with the same authority or less. The records of
  every other launch are what they are today, byte for byte apart from times
  and ids.
- **R31. The machine-wide switch.** Until the release that brings scripts, a
  launch that relies on the switch's launch entry works and is recorded as it
  is today, and nothing tells anyone to leave the switch. In that release and
  the first minor release after it, such a launch still works, and prints how
  to admit the program instead. From the second minor release after, the entry
  has no effect, and a scheduled job that relied on it is refused when it asks
  for authority. The notice before that, the refusal after it and both
  releases' notes say what to do: for a script, admit it and start it with
  niwa. Where scripts can't be admitted (R14), they name a terminal or an
  admitted app instead. The entry's name stays recognised, so the list's other
  entries keep working as they do now. A recognised program's launch uses its
  admission, whether or not the entry is set.
- **R35. Apps first, then scripts.** Apps may be released before scripts. The
  first release then holds everything these requirements say about apps, the
  protection R27 asks for included. A person who tries to admit a script there
  is refused, and told that scripts come in a later release and that until then
  the job runs from a terminal, or through the machine-wide switch where it's
  set. The feature is complete only when scripts are released too. In no
  release can a program be admitted without that protection.
- **R32. It's quick.** With 100 admissions on file, an app's launch is at most
  50 ms slower than with none. For an app tsuku installed it's at most 150 ms,
  because niwa reads tsuku's records. An app whose contents are checked also
  takes the time it takes to read its file. Reading the admissions adds at most
  100 ms to one of the gate's checks, at the largest size the file can have.

## Acceptance Criteria

In these criteria an app's request says it's the app's own, unless one says
otherwise.

The criteria that name macOS run on a macOS machine, and the rest on both
systems unless they say otherwise. Every automated test runs with a temporary
account home and stand-ins for the account lookup, the dialog program, the
graphical session, the clock, the release number, a file's owner, the agent,
tsuku's records, a process that can't be read,
whether niwa can rely on its own running program, and a pause between niwa's
check of a script and the interpreter's start. The stand-ins exist only in test
builds: a test checks that the released program contains none of their code.

### Admitting and withdrawing

- [ ] At a terminal with no agent above, admitting an app records it, and the
      list shows its name, path, kind, time and that its file is there.
- [ ] Below a stand-in agent, admitting and withdrawing are each refused with
      their own reason, the admissions file is unchanged, and the dialog wasn't
      started. The same holds below a process that can't be read, and with only
      an agent's marks in the environment.
- [ ] Without a terminal, the command that admits is refused and records
      nothing. A script that asks for the window is refused, and no dialog
      opens. A no at the terminal records nothing.
- [ ] An app without a terminal and without niwa on PATH asks for the window. A
      yes admits it. A no, a closed dialog and two minutes without an answer
      each leave it unadmitted, and so does an error. The answer after a no
      differs from the one after two minutes, and from the one without a dialog
      program.
- [ ] An app that asks for the window to admit another file, or to withdraw
      another app, is refused, and no dialog opens.
- [ ] After two minutes without an answer, an error, and a request the app
      cancelled, a new request within a minute opens no dialog, and one after a
      minute does.
- [ ] When the app cancels, or ends, while niwa's command holds the dialog
      open, the dialog is closed and the call has returned within two seconds.
      A yes that comes later records nothing. The same holds when the context
      of the library's call ends. When niwa's command is killed instead, a yes
      records nothing, and the dialog is gone within two minutes.
- [ ] The read of an app's own state, admitted or not, says that niwa takes the
      app's word that a request is its own.
- [ ] The read of an app's own state says whether a window would open now. With
      an agent above, after a no, with another dialog open and without a dialog
      program it gives four different reasons, and after a no the time from
      which one would open.
- [ ] After a no and after a closed dialog alike, a request 23 hours later
      opens no dialog and says why, one after 24 hours opens it, and another
      app's request opens it at any time. A no to another version of the same
      tsuku app holds this one back too. A no to admitting doesn't hold back
      withdrawing, nor the reverse. The terminal works throughout.
- [ ] Input, arguments and environment the app sets don't reach the stand-in
      dialog, apart from the app's own path as text.
- [ ] While a dialog is open, a second request from any app is refused.
- [ ] With no dialog program, with one that another user could write, and with
      no graphical session, the request is refused with the terminal command
      and niwa's full path.
- [ ] The dialog's text holds the name, the full path, the kind and the
      sentence about counting as the person's, and for an app tsuku installed
      the source its other versions must come from. The terminal's text for a
      script also holds the interpreter, the arguments and the sentence about
      what it runs. A file name, and a source in tsuku's records, with quotes,
      a line break and control characters changes none of the other text.
- [ ] The dialog's text for an app, and the terminal's text for an app and for a
      script, each hold the sentence about permission prompts before the
      question is asked. They do in a workspace that skips prompts, in one that
      doesn't, and outside every workspace.
- [ ] A person withdraws an app at a terminal, and through the window. In both
      cases its next launch that names an authority is refused, and so is its
      next authority change. A no in the withdrawal window leaves it admitted.
- [ ] A session started before the withdrawal still holds its authority, and
      still does after it's stopped and resumed.
- [ ] An agent session can read the list, and no file changes. The list shows
      an app whose file is gone and a script whose file has changed as such,
      and the versions that count for an app tsuku installed.
- [ ] An admission takes its name from tsuku's tool when tsuku installed the
      app, from the file otherwise, or the one the person gives. A
      name with other characters is refused. Another program's name in use is
      refused at a terminal, and gets a number in the window.
- [ ] Admitting a changed script again, and another version of an app tsuku
      installed, shows what changed, keeps the name and leaves one entry. A job
      that starts the script by its name then works as before. After a no, the
      old entry is unchanged.
- [ ] Each of these is refused with text that names which it is: a known
      interpreter, a shell, niwa itself, a script with an unknown interpreter,
      a file that is neither kind, and an app under each per-start path the
      documentation lists.
- [ ] By hand, once each on macOS and on Linux before release: the real window
      opens from a real app, and yes, no and closing it do what they should.

### Recognising a program

- [ ] An admitted app's launch that names an authority within the ceilings
      starts a session that holds it, with no parent session.
- [ ] A copy of the app at another path, and one renamed in the same folder,
      aren't recognised. Neither is the app when it calls niwa through a shell.
- [ ] A program that gives an admitted app's name and path in its arguments,
      process name, environment and request isn't recognised.
- [ ] An app outside every workspace and working tree, replaced at the same
      path, is recognised when it's started again. One that was running during
      the replacement is recognised on Linux, whether the old file was deleted
      or moved over, and on macOS when it was moved over. On macOS, when it was
      deleted, it's refused with an answer that says to restart it.
- [ ] An app in a git working tree, and one in a niwa workspace without git,
      are recognised while unchanged, and aren't after their file changes. The
      list shows the change. One admitted in a working tree and changed after
      the tree's git folder is gone isn't recognised either. With tsuku's
      folders inside a git working tree, another version isn't recognised until
      it's admitted, and then the earlier one isn't. An app there whose running
      file niwa can't match to its path is told to restart.
- [ ] With an app admitted from one of tsuku's version folders, a newer version
      and an older one that tsuku's records hold from the same source by the
      same steps are both recognised, with their own download names, checksums
      and sizes. They still are after tsuku removes the admitted version.
- [ ] A folder with the right name that tsuku's records don't hold isn't
      recognised. Neither is a recorded version with a download from another
      host or repository, one with a step added, removed, moved or given
      another setting, one with another check or dependency, nor a program
      elsewhere in a recorded version's folder.
- [ ] With tsuku's records missing, cut short, or of a form niwa doesn't know,
      no version is recognised, the admitted one included, and the answer says
      why. A caller that points tsuku's home elsewhere changes none of this.
- [ ] A recorded version whose name doesn't start with a digit isn't recognised
      until a person admits it, and then is. The gate denies a write to it.
- [ ] The admitted version isn't recognised once tsuku's records no longer hold
      it, or hold it with a record that differs from the one niwa kept, its
      checksums included.
      Admitting a program in a version folder without a complete record is
      refused.
- [ ] By hand, before release: a real tsuku upgrade of an admitted app, run by
      an agent session, succeeds, and the new version is recognised with
      nothing from the person.
- [ ] A script started through niwa by its name can launch a session that holds
      an authority. The same script run directly can't.
- [ ] After one byte of the script changes, starting it is refused and nothing
      in it runs. After it's admitted again, it starts.
- [ ] A script file changed between niwa's check and the interpreter's start
      runs the checked contents.
- [ ] After PATH and a link to the interpreter change, the script still runs
      under the interpreter it was admitted with. With that file gone, the
      start is refused.
- [ ] Starting a script is refused, and nothing in it runs, when the niwa
      process already has a child it didn't start.
- [ ] Starting a script with an argument is refused. A script sees its admitted
      arguments, the account's home as its folder, empty input, and only the
      documented variables, when the caller sets others, among them ones that
      make an interpreter or the system's loader run other code.
- [ ] Launches from a script's child and from a shell it starts are the
      script's. A launch after the script's niwa process has ended isn't, and
      neither is one after a withdrawal while it runs, nor one from a process
      that another niwa command started.
- [ ] On Linux, and on every other platform the documentation lists for
      scripts, the released niwa admits a script and starts it, and the session
      it launches holds an authority. On a platform not listed, both are
      refused.
- [ ] Where niwa can't rely on its own running program, admitting and starting
      a script are refused with that reason, and an app still works.
- [ ] An admitted app and an admitted script below a stand-in agent get nothing
      from the admission. With the session's caller key they get that session's
      standing. Below a process that can't be read, they get nothing, and the
      answer says why. With only an agent's marks in the environment, they get
      nothing. The system's own processes above the caller change nothing.

### What it gets

- [ ] An admitted app's launch that says nobody is asking and names no
      authority starts a session with no authority and the level `strict`, by
      the command and by the decision the library uses. The same launch that
      names an authority or a level is refused with its own reason, and so is
      its authority change. After the app says the request is its own, all of
      them go ahead. The decision the library uses gives the same answers for a
      caller with a terminal, and with the switch's launch entry set. With a
      workspace that skips permission prompts, the session that names nobody
      starts in `default`, and the app's own skips them. A script run by any
      interpreter on the list, admitted or not, never gets that reason.
- [ ] A program that isn't admitted, and one below a stand-in agent, get the
      same with and without saying that the request is their own. A person at a
      terminal does too, by the command. A request that says so and carries a
      session's key is refused with its own reason, and below an agent it gets
      what it gets without saying so.
- [ ] An app whose version was removed while it runs, and one running from the
      trash, aren't recognised, and the answer says to restart. The window
      doesn't offer to admit the copy in the trash.
- [ ] A recognised program can launch with a level and with the right to pass
      an authority on, and can change the authority of a session it started and
      of one the person started.
- [ ] A launch by a recognised program that names no authority holds what the
      same launch by a person at a terminal holds.
- [ ] A launch past the machine's ceiling, one past the workspace's, and one
      past the share for a session with no parent are each refused, and no
      instance is made. An authority change past each is refused, and the
      session holds what it held.
- [ ] Stop, destroy, reset, cleanup, retire, resume and retask give an admitted
      program the same answer as an unadmitted one.
- [ ] A program that isn't admitted launches a session with no authority when
      it asks for none, and is refused when it asks. The refusal names the
      program's path and what the person must do.

### On behalf of a session

- [ ] With a session's caller key, an admitted program's launch and an
      unadmitted one's are each that session's child and are refused an
      authority the session lacks.
- [ ] With a key that matches no session and no agent above, the request is
      refused with its own reason, and no instance is made. Below a stand-in
      agent, a launch with that key makes a session with no authority. A
      session's real key used for another workspace is refused too. The text
      has the step for a person's terminal and the one for a program.

### Reading and recording

- [ ] The read of its own state, run without a terminal, answers in both forms
      for an admitted, an unadmitted, a withdrawn and a changed program, for
      one below an agent, and for a doubtful admissions file. Each has its own
      reason and the person's step. No file changes and no dialog starts.
- [ ] The launch record and the authority record of a recognised program's
      session, and the entry for an authority change it made, name the program
      and the person. The same records for a person at a terminal don't have
      the program's fields.
- [ ] A launch that went ahead, one refused for want of an admission, one
      refused at a ceiling, an authority change, a script's start, a refused
      start, an admission and a withdrawal each leave exactly one line with the
      fields R25 names. A launch that fails after its line adds one more with
      the same id. A launch that asked for no authority without an admission
      leaves none, and neither does a no in the window.
- [ ] With the log unwritable, a launch that rests on an admission is refused
      and no instance is made, an authority change, a script's start and an
      admission are refused, and a withdrawal goes ahead and says that it
      wasn't logged.
- [ ] After 100,000 lines the log takes at most 8 MiB, and holds at least the
      newest 4 MiB of lines.
- [ ] For each case under "Recognising a program" and for each doubtful
      admissions file, the library's read of a program's own state and niwa's
      command give the same answer and reason, apart from a request that names
      nobody from a terminal or under the switch, as above. Below a script the
      library
      answers that the program isn't admitted, and says to use niwa's command.
      A review of the code confirms
      that every launch and authority change by the command goes through the
      one decision the library's read uses.

### Keeping it safe

- [ ] The gate denies a stand-in session's write to the admissions file, to the
      log, to the file of an app outside every workspace and working tree, to a
      new or existing version folder of an app tsuku installed, and to tsuku's
      records, by the file tools and by a shell redirect, and through a
      symbolic link. It denies moving or removing a folder above them. It does
      so for a session that holds every grant and role, and the message says
      that only the person can make the change.
- [ ] The gate allows a write to an admitted script, to an app admitted in a
      working tree, to the version folder of another tool whose name starts
      with the app's, and the tsuku commands that install and upgrade a tool.
- [ ] The guide's list of places to deny agents holds the admissions file's
      path, and a test fails when it doesn't.
- [ ] With the admissions file of another owner (through a stand-in),
      group-writable, a symbolic link, given a second hard link, cut short, or
      of a newer version, no program is admitted, and the text says which.
- [ ] Admitting a program at a terminal while the admissions file can't be
      parsed sets that file aside, and only the new program is then admitted.
      With a file of a newer version it's refused, and the file is unchanged.
- [ ] An admission with an unknown field isn't used, and the others are.
- [ ] An admission that would take the file past its size limit is refused, the
      file is unchanged, and the programs already admitted are still
      recognised. A withdrawal then works.
- [ ] With the admissions file at its largest size, the gate's read of it takes
      at most 100 ms in the median of 20, on the continuous integration
      machine.
- [ ] With `HOME` or `XDG_CONFIG_HOME` pointing elsewhere, no admission is
      used, and the text names the variable.
- [ ] The last release before this one gives a session a recognised program
      started the same authority or less, and leaves the admissions file as it
      was. With times and ids replaced by fixed words before comparing, the
      records of a launch at a terminal, of one by an unadmitted program and of
      a session's child are byte for byte what that release writes.
- [ ] In a release without scripts, admitting one is refused at a terminal, the
      answer says that scripts come later and what to do meanwhile, and nothing
      is recorded. With the switch's launch entry set, a launch there works and
      prints nothing about leaving the switch.
- [ ] In every release that can admit a program, a test admits one each way
      that release offers. It then fails unless the gate denies a session's
      write to the admissions file, by its full path, by a relative one and by
      a pattern, to the log and to the program's file, or, for a file the gate
      leaves open, unless a change to it ends the recognition.
- [ ] From the release that brings scripts, with the switch's launch entry set,
      an unadmitted program's launch works and prints how to admit it, and an
      admitted one's is recorded under its name. For a script, that text and
      the refusal once the entry has ended both name the command that admits it
      and the one that starts it. On macOS both name a terminal or an admitted
      app, and never say to admit a script. A release that starts scripts can't
      be built without the number of the release that ends the entry. The
      refusal of an admitted app that doesn't say who asks names the flag to
      add. With the release number set to the first minor release after the one
      that brings scripts, both still hold. Set to the second, the entry has no
      effect, and the list's other entries still work.
- [ ] With 100 admissions on file, the app's own the last of them, the median
      time niwa takes to decide who is asking, over 20 launches, is at most
      50 ms above the median with none, on the continuous integration machine.
      For an app tsuku installed, with its records at 5 MB, it's at most 150 ms
      above.

## Out of Scope

- **The library's launch call and the call that registers hosted sessions.**
  They use these rules and are built separately.
- **Removal, stopping and resuming by an admitted program.** A later feature
  may let one remove an instance by force on the person's word. The record
  leaves room for it, and nothing is built.
- **Checking who resumes a session or gives it a new task.** niwa doesn't
  check that today, for anyone. A resumed session gets back what its own
  record holds.
- **Limiting an admission** to some authorities or one workspace. The ceilings
  already bound what any launch can hold.
- **An app's own screens.** niwa says what the person must do. The app decides
  how to show it.
- **Who published a program.** niwa doesn't check signatures or vouch for a
  program. For an app tsuku installed, it compares what tsuku recorded about
  one version with what it recorded about another, and asks nobody else.
- **The records of other installers.** tsuku is the one that gives each version
  of an app its own folder and keeps a record niwa can read.
- **Stopping an agent that has left its session** and runs as the person's
  user. That takes a sandbox around the agent.
- **Capping a session's permission mode** by who launched it. An admitted
  program's launch follows the machine's and the workspace's settings, as a
  person's does, and inside a dispatched instance it's held to that instance's
  mode, as a person's is. That limit is a separate feature, and R22 says how a
  launch that names nobody fits it.
- **Other tools asking for the same admission** before they act for a person.

## Known Limitations

- Admission protects against three things: an agent inside its session, a
  script that was edited, and a program nobody admitted that calls niwa as
  itself. It isn't proof of who is calling. An app's admission doesn't stop a
  process outside an agent's session that sets out to pass as the app; only a
  sandbox around the agent does.
- Scripts get a stronger promise, because niwa starts them itself. But a
  script that runs commands from files others can write lends them the
  person's standing.
- A process an agent starts outside its own session can also write the
  admissions file, or replace niwa's own program. niwa can't tell that process
  from the person's own.
- niwa doesn't notice when something outside its gate replaces an app's file.
  It takes tsuku's records at their word, so an agent that set out to fake an
  install could put another program in the app's place.
- The gate runs in a session's hooks. A session started without them can write
  what the gate would have refused. The checks of contents and of tsuku's
  records don't depend on the gate, and the protection of an app's file does.
- For an app tsuku installed, the gate compares hard links with the admitted
  file and tsuku's records, and not with the files of its other versions.
- A script's contents are checked, and its interpreter and the modules and
  files it loads aren't.
- A script that starts sessions sets PATH itself when the agent's program isn't
  in one of the system's folders, because niwa gives it no others.
- A program that can control the desktop could answer the window. Opening it
  only for callers with no agent above narrows that, and doesn't end it.
- An app that runs on a shared interpreter, such as Python's, can't be admitted
  as an app, because every other program on that interpreter would look the
  same. Nor can a Linux app image that mounts itself at a new path each time.
- On Linux, an account that isn't in the local user file can't use admission.
- An account that keeps `XDG_CONFIG_HOME` in another folder can't use admission
  while it's set.
- niwa can't check an app that says a session's request is its own. The person
  agreed to trust that app.

## Decisions and Trade-offs

- **How strongly an app proves itself.** These requirements describe an app
  recognised where its installer put it, with unchanged contents asked only
  where agents work. The person who owns niwa's direction is choosing between
  that, asking for unchanged contents everywhere, and also asking the person at
  each start. If they choose the second, R10 covers every app, an update at the
  same path ends R8's recognition, and R9 goes with every mention of it. If
  they choose the third, R17 gains a yes in niwa's window each time the
  program's process starts, for apps and scripts alike, under R4's rules apart
  from the 24 hours, and without a window the program gets nothing. This
  document changes first in either case.
- **Versions by tsuku's records, not by folder name.** Admitting one path
  would refuse an app at its first tsuku update, since each version has its
  own folder. Trusting the name alone would admit any folder that has it. The
  cost is that niwa reads another program's record and has to keep up with its
  form.
- **niwa starts scripts.** The alternative was to read the script's path from
  the interpreter's arguments. A process chooses its own arguments, so that
  would prove nothing. The cost is one changed line in a scheduled job.
- **A script's arguments are fixed.** Whoever starts a script chooses what
  comes after its name, and an argument can change what it does as much as an
  edit can. A script that needs two sets of arguments is admitted under two
  names.
- **An app must call niwa directly.** Looking past a shell would let anything
  that starts a shell below the app speak for it.
- **A secret key held by the program** was rejected. Every script would have
  to change, and any process of the same user could read it.
- **A publisher's signature** was rejected. Linux has no equivalent, and a
  person's own script has no publisher.
- **An admitted program may give the right to pass an authority on.** Leaving
  it out would send a person back to a terminal for any session that
  coordinates others. The right never exceeds the ceilings, and the person is
  told that sessions count as theirs.
- **No limits per admission.** They'd add questions to a window meant to be
  answered in seconds. An unknown field makes an admission unusable (R28), so
  a limit added later can't be ignored by an older niwa.
- **Two copies are two programs.** Sharing an admission between copies would
  need a way to say they're the same program. For the versions tsuku installed,
  its records say so. For any other copy, nothing does.
- **The switch's launch entry retires; the others stay.** Admission replaces
  it exactly. Nothing here replaces the removal and review entries.
- **A program may ask for the window.** The alternative was to show only a
  terminal command, which leaves out the person who has no terminal. It can
  ask only for itself, and the person's yes is still the only thing that
  admits.
