---
schema: prd/v1
status: In Progress
problem: |
  A program that starts and holds its own Claude Code sessions, such as a
  desktop app that streams a conversation and answers its permission prompts,
  can't have them run in a niwa instance with what niwa gives a session it
  launches. niwa works out the launch and makes it in one command, in the
  background, so the program either gives up holding the session or copies
  niwa's rules and drifts from them.
goals: |
  A Go program asks niwa's library for a prepared instance and for everything a
  session's launch needs, starts the session itself, and gets the same launch
  again at every later start. The session behaves as one niwa launched. Nothing
  is started by asking, a refusal says why, and secrets the program or the
  person holds stay out of niwa's files. The commands keep doing what they do,
  and gain a way to look at a launch without making it.
upstream: docs/briefs/BRIEF-niwa-composed-launch.md
---

# PRD: niwa-composed-launch

## Status

In Progress

## Problem Statement

`niwa dispatch` prepares an instance of a workspace, works out how a session
should run there, starts the session in the background and lets go of it. All of
that happens inside one command.

Some programs have to start the session themselves. A desktop app that shows a
conversation as it happens, answers its permission prompts and interrupts it in
the middle of a turn needs the session's input and output from the first byte.
niwa has nothing to offer such a program. It can let niwa start the session and
never hold it, or it can start the session and lose what niwa works out.

The loss is hard to see. A session started by hand in a niwa instance reads the
settings and hooks that sit in the folder, so it looks right. The values niwa
adds only at launch are missing: the session's identity, its purpose and mode,
its telemetry attributes, the hook that runs when it's resumed, its place in the
workspace's records. Hooks that depend on them take their default path without
saying so, and niwa's cleanup sees an instance no session claims.

Copying the rules isn't a way out. They decide what a session may do, they
change often, and nothing tells the copy that it has gone stale. A second copy
of the resume rules would be needed too, because a stopped session has to come
back with what it had, or with less freedom where that was recorded.

niwa's Go library, now being built, can already list sessions, lock an instance
and say whether an instance may be removed. It has no call that helps a program
start one.

## Goals

1. A program gets a complete launch from niwa and adds nothing of its own to it.
2. Asking is free of consequences: no session starts, and an instance nobody
   used is cleaned up without the program or the person doing anything.
3. The session is one of the workspace's sessions, with the same hooks, rules,
   records and telemetry as one niwa launched.
4. A session comes back at every later start as it was, or stricter.
5. The program can tell every refusal apart and act on it.
6. Tokens in the person's shell, and credentials the program holds, never reach
   niwa's files, a log line or an error.
7. There is one implementation. `niwa dispatch` behaves as it does today and runs
   the same code.

## User Stories

- As the author of a desktop app, I want to ask niwa for an instance and a launch
  and then start the session myself, so that I hold its input and output and
  still get everything niwa sets up.
- As the author of a desktop app, I want to ask for yesterday's session by its id
  after my program restarted, so that I keep nothing of niwa's between runs.
- As the author of a desktop app, I want a refusal to carry one word I can
  switch on, so that a full disk and a folder that was never set up lead to
  different messages.
- As a person using that app, I want the session to follow my workspace's rules
  and run my own plugins, so that it doesn't matter which program started it.
- As a person using that app, I want a session whose freedom was narrowed to come
  back narrowed, so that restarting an app never widens what a session may do.
- As a person using that app, I want folders and keys left out of my way: an
  instance the app never used disappears by itself, and a token in my shell is
  in no file niwa writes.
- As a person at the command line, I want to see the launch `niwa dispatch` would
  make, so that I can check the permission mode and plugins before I commit.
- As a niwa contributor, I want one place that decides what a launch holds, so
  that a change reaches both niwa's own sessions and everyone else's.

## Requirements

These terms are used throughout.

- **The program** is a Go program built on niwa's library that starts Claude Code
  sessions itself.
- **Prepare, register, compose, compose for a resume and confirm** are the five
  calls. The order for a new session is prepare, register, compose, start, confirm,
  first message. A later start is compose for a resume, start, confirm.
- **The caller's variables** are the environment the program supplies: the
  variables of the person's login shell. They can hold tokens.
- **A launch** is what compose returns: everything needed to start the session.
- **The holder** is the program that registered a session: its name, and an id
  for one installed copy of it that stays the same across restarts.
- **The removal pass** is niwa's cleanup of a workspace. It takes instances whose
  session is finished and gone (**finished units**), and never one with a hold.
- **The hold** is a mark on an instance that every removal pass honors.
- **The wait** is how long niwa keeps an instance whose launch hasn't started yet
  before its removal pass may take it, counted from when prepare created it.
  Registering doesn't restart it. It's half an hour today, and this feature uses
  the same value from the same place.
- **Authority** is what a session may decide or do on a person's behalf. A
  session has a level, of which strict is the lowest, and grants, which are
  named permissions. **The root's share** is authority a workspace gives to
  sessions that no other session started.
- **The dispatch id** is the id niwa gives each session it knows, apart from
  Claude Code's own session id. **The caller key** is a random value niwa makes
  per session, by which a session proves to niwa's commands which one it is.
- **The names niwa owns** are the environment variables niwa sets for a launch.
  The design lists them.

### Functional: preparing an instance

**R1. A program can prepare an instance without starting anything.** The call
takes the workspace, the path of the niwa that the session's hooks will run, the
caller's variables, the shell that runs the session's commands, the program's own
plugin folders, and the launch request (R2). It returns a value that stands for
the prepared instance and carries its folder and name. That value holds the
request, the task included, in memory only, and register hands it on to compose.
No session is started, and no other agent process apart from asking Claude Code its
version.

**R2. The launch request takes what a person can say to `niwa dispatch` about a
launch.** That's the task, name, purpose, skill, brief, model, permission mode,
launch profile or no profile, whether the session is interactive, and whether it
accepts other sessions' messages. It also has a place for authority (R15). Values
left out are filled by the rules
`niwa dispatch` uses, in the same order: the request, then the person's machine
settings, then the workspace's. Each value the command works out and the request
doesn't offer is listed in the design with the reason.

**R3. The niwa path is always named by the program.** A call that names none is
refused with a reason of its own. One that names a path which isn't the absolute
path of a runnable file called `niwa` is refused with another. niwa never derives it from the calling
program's own location, in this call or in any file the call writes.

**R4. A workspace with no niwa configuration is refused,** with a reason that
differs from the one for a configuration that can't be read.

**R5. Preparing first removes finished units in the workspace,** by the same pass
and rules a command that starts work runs first. A failure of that pass doesn't
stop the call; it comes back as a warning.

**R6. A launch that `niwa dispatch` would refuse for lack of disk is refused
here,** with the reason, the room there is and the room needed. The check runs
before the instance is created.

**R7. A refused or failed prepare leaves no instance behind.** A setup script that
fails doesn't fail prepare, as it doesn't fail `niwa dispatch`; it's reported on the
prepared instance. When the program
dies during the call, what's left is taken by the ordinary removal pass after the
wait, unless a setup script had left a file of its own there: that keeps the folder,
because niwa can't tell it from a person's work.

**R8. A prepared instance nobody registers is kept for the wait, then taken by
the ordinary removal pass.** The program removes nothing. Until then the instance
is a folder in the workspace that no session listing names.

**R9. Everything prepare starts runs with the caller's variables,** and with
nothing of the program's own environment that those variables don't hold. That
covers git, the workspace's setup scripts, the secret store's command and any
token niwa itself reads to clone. The places niwa finds its own files and Claude
Code's by (the home folder and the variables that move their folders) must agree
between the program and the variables it passes; a disagreement is refused with a
reason naming the variable and not its value.

### Functional: registering the session

**R10. A program registers a session it chose the id of, in a prepared instance,
before the session exists.** The call takes the prepared instance, the session id
and the holder. It returns the session's dispatch id.

**R11. Registering writes who holds the session and the hold first, and the
session's records second.** Once it has returned, no removal pass takes the
instance, and the session appears in the workspace's records and listings as a
session.

**R12. An unfinished registration never keeps a folder for good.** The last thing
registering writes is the mark that it finished, and nothing a program could
start a session with is returned before that. When the program dies before that
last write, the folder is kept for the wait and then becomes removable, with
nothing for a person to clean up. When it dies after it, the session is
registered.

**R13. A refused or failed registration can be retried on the same prepared
instance.** It works for as long as the folder is there, and no removal pass takes
the folder while a registration is running. Once the folder is gone, the refusal
says so with its own reason. Registering again with the same session, instance
and holder after a success returns the same dispatch id. A second session id for
a registered instance, a session id registered to another instance, and a
different holder for a registered session are refused.

**R14. A registered session has no authority and the strict level.** The
workspace root's own share never applies to it, whatever the root holds, and it
may not dispatch. It keeps the tool servers the instance approved, by name, as a
session a person starts there would. The registered level doesn't choose the
permission mode, which follows R2 as it does for `niwa dispatch`.

**R15. A launch request that asks for authority is refused by prepare, with a
reason that a later release can stop returning.** The request has a place for a
level and grants. A program that nobody admitted keeps getting R14's result when
it asks for none.

**R16. The hold has a way to end.** Niwa's documentation says who ends it when a
session never started, when the person is done with it, and when the program is
removed for good. No part of niwa ends it by itself once registration has
finished. The record of the holder, its program name and its copy id, can be read
by niwa without the instance.

### Functional: the composed launch

**R17. Compose returns everything needed to start the session.** It takes only
what registering returned. It gives back the
folder, the program to run as an absolute path, its arguments, its whole
environment, the first message, and the text added to the system prompt. It also
gives, for the program to show or check, the settings document's path, the
permission mode, the model, the plugin folders, whether messages are accepted,
and the dispatch id. A program that uses the folder, program, arguments,
environment and first message as given has left nothing out.

**R18. The task is the first message, byte for byte.** Anything niwa tells the
session about its authority travels apart from it.

**R19. The session's environment is the caller's variables, less the ones the
workspace removes, plus what niwa sets.** The workspace's configuration can name
variables a session mustn't get, as it can for `niwa dispatch` today. niwa's
values win over the caller's for the names niwa owns, and inherited values of
those names are dropped. The shell the program names is the session's shell: it
replaces the one the caller's variables name. A variable the program's process has and the caller's
variables don't hold isn't passed on.

**R20. The session gets every launch-time value a dispatched session gets,**
apart from those that only matter when niwa starts the session or wakes it:
running in the background, the remote control setting, the keep-alive
instruction, the wake watcher's marks, and a guard on what is read first. The
design lists every value and its place.

**R21. The launch attributes merge the person's own with niwa's.** niwa's come
last, inherited ones under niwa's prefix are dropped, and one of niwa's own names
the holding program. The key of that attribute is documented as a contract, and
the program adds none itself. The session still gets niwa's attributes whichever
of the environment and the settings document Claude Code prefers.

**R22. Hooks in a prepared instance run the named niwa first** and fall back to
the one on the PATH when the named one is gone. That holds after a later
`niwa apply` too. A program's folder can move when it's updated, so a later start can
name the niwa to run from then on, checked as at prepare. A start that names none keeps
the last one. Hooks in every other instance keep today's order.

**R23. Nothing secret is on the command line.** Settings are passed as the path
of a file only its owner can read. The arguments hold none of the caller's
variables, no key niwa makes, and not the task.

**R24. A program's own plugin folders come with niwa's.** A program adds hooks
and tool servers only through a plugin folder. It can't supply a settings
document. A later start can name the folders again, in place of the ones before, and
one that names none gets the last ones.

**R25. No Claude Code on the caller's PATH is a refusal with its own reason,**
given by prepare before anything is created, and by compose for a resume.

### Functional: later starts

**R26. A program gets the launch again from the instance and the session id
alone,** plus the caller's variables and shell as they are now. It works from a
program that restarted and kept nothing else.

**R27. A resume gets what the first launch got, except the task.** No first
message is sent, and the authority text isn't in the arguments again, because
niwa's own hook tells a resumed session. The model, profile, plugins, settings, messages and dispatch id
are those of the first launch, unless the program names its own plugin folders again (R24), and the caller's variables are the ones passed
now.

**R28. The permission mode on a resume is the stricter of the recorded and the
current one.** The order is `plan`, `default`, `acceptEdits`,
`bypassPermissions`, strictest first. When the mode a launch would use is one
niwa can't place in that order (`auto` and `dontAsk`), prepare refuses with a
reason of its own, so a session that starts can also come back. A program may name
a mode as strict as the one the machine and the workspace settle on, or stricter,
and that mode is used. A looser one is refused by prepare with a reason of its
own, before anything is created. Where the machine's setting is `auto`, only `plan` and `default` may be named, and
where it's `dontAsk`, none may. Each refusal says which modes the request may name, if
any. When the machine's setting becomes one of those two later, a resume uses the recorded mode
and says so in a warning.

**R29. A resume is never refused for lack of disk,** and doesn't run the removal
pass.

**R30. A session that was registered and never started can be composed again as a
first start,** through compose for a resume. The program says that it didn't start
and gives the task again, because niwa stores no task. The task comes back as the
first message and the session starts under its chosen id. A task given without
saying so is refused. The records this depends on last as long as the hold does,
however old they are and whether or not the session has a transcript. The design
says what happens when the program is wrong about whether the session started.

**R31. A session niwa has no complete registration for, and an instance that's
gone, are refused** with two different reasons. Compose for a resume doesn't
restore an instance.

**R44. A held session never runs without niwa's hooks.** The launch asks for them
explicitly once Claude Code has a way to, and doesn't rely on its default. After
each start and before anything is sent, the confirm call tells the program whether
niwa's own start hooks ran in that start, from each place niwa puts hooks. When that
can't be confirmed in a short time, it fails with a reason of its own, and the
program ends the session and shows it. This holds for every resume as for the first
start, since Claude Code may have been updated in between. An earlier start's hooks
never count. A session that forges the sign, and a program that doesn't ask, are
outside this.

### Functional: secrets

**R32. None of the caller's variables reach niwa's files, a log line, a warning
or an error.** What is recorded is only what niwa set. A message may name a
variable and never quotes its value. What a failed child process printed can hold
one, so it's in no message; the program can ask the error for it, to show to the
person. The task isn't recorded either.

### Functional: refusals

**R33. Every refusal is an error with one reason word,** in the form the
library's other calls use. The library documents every word each call can return.
At least these can be told apart: no niwa path, a bad niwa path, no
configuration, a bad configuration, low disk, no Claude Code, authority not
supported yet, a permission mode that can't be resumed, one looser than the
workspace allows, disagreeing variables, an instance that's gone, a session id in use, an
unregistered session, hooks that weren't confirmed, and a request that isn't valid. A word for a program that
isn't admitted is reserved and documented, and nothing returns it yet.

**R34. A refusal doesn't print.** No call writes to standard output or standard
error, ends the process or changes its environment or folder.

### Functional: the commands

**R35. `niwa dispatch` gains an option that prints the launch it would make.** It
creates no instance, session, record or file, runs no removal pass, and names
the environment variables without their values. What can't be known before an
instance exists is marked as such. It says whether the launch would be refused
for lack of disk.

**R36. No command prepares an instance or composes a launch for another
program.** The option in R35 says in its help that its output isn't a way to
start a session.

**R37. `niwa dispatch` and `niwa resume` otherwise behave as they do today.** The
code they share with the library exists once.

### Non-functional

**R38. Calls may overlap.** Two sessions prepared, registered or composed at the
same time in one process, or by a program and a command, don't affect each
other's result.

**R39. A program may die at any point.** The design lists what each point leaves
behind and what takes it. No point leaves something only a person can clean up,
except a registered session's instance, which is kept on purpose, and the folder of a
prepare that was killed after a setup script left a file of its own there (R7). Until
niwa's removal pass clears registrations cut short, the trial build has one more
exception, which the plan states.

**R40. The calls can grow.** Fields and reason words can be added later without
breaking a program that compiles today, under the library's compatibility
promise.

**R41. No test needs an Anthropic API key or a real Claude Code.**

### The trial build

**R42. A trial build lets a program start one real session early.** It has
prepare, register, compose, compose for a resume and confirm, with no authority. It
stays a trial. It lives on a branch, is tried only on throwaway sessions, never
goes into a niwa release, and is never pointed at real work, because
`niwa retask` and `niwa resume` could start a second copy of a session it
registered. `niwa wake run` is a third way, and an armed session watcher and an
authority change are two more. The plan says so in those words, and
names what has to exist before that limit can go.

**R43. Until R9 is built, the trial checks the caller's variables.** Each one must
equal the value the program's own process has, or the call is refused with the
disagreement reason. The caller's variables may leave out ones the process has;
those don't reach the session, niwa's files or a message. They do still reach
git, setup scripts and niwa's own token read, and the plan states that limit.

## Acceptance Criteria

"The fixture workspace" is a workspace with a configuration, one source
repository, a setup script that records its environment, an approved tool server,
the marker's variable listed among those a dispatch passes through, and one
variable listed as removed. A stand-in for Claude Code is on the PATH the caller's variables name.
"The marker" is a value planted in one of the caller's variables. "The program's
marker" is a value planted in a variable the calling process has and the
caller's variables don't.

Preparing

- [ ] Prepare on the fixture workspace returns a folder that exists, and the
  stand-in has recorded nothing but being asked its version. (R1)
- [ ] For each value in R2, a launch is composed from a request that sets it, one
  that leaves it out with the machine setting present, and one with only the
  workspace setting present. Each equals what a `niwa dispatch` given the same
  inputs passed to the stand-in. The modes R28 refuses are left out. (R2)
- [ ] Prepare with no niwa path, with a relative path, with a missing file and
  with a file not called `niwa` is refused, with the missing-path reason in the
  first case and the bad-path reason in the others. No file written by any call
  holds the test binary's own path. (R3)
- [ ] A folder with no configuration and a folder with a broken one give two
  different reasons. (R4)
- [ ] A finished unit in the fixture workspace is gone after prepare, and a
  removal pass made to fail yields a prepared instance and a warning. (R5)
- [ ] With the room reported below the floor, prepare is refused with the
  low-disk reason, carries both amounts, and the workspace has no new folder.
  (R6)
- [ ] With cloning, the settings write, saving the instance's state and a plugin
  delivery that fails the create each made to fail, no new folder is left in the
  workspace, and no Claude Code trust entry for it. (R7)
- [ ] A prepared, unregistered instance survives a removal pass just inside the
  wait and is taken by one just past it. The same holds for a prepare killed
  part of the way, during cloning and after niwa's files are written. (R7, R8)
- [ ] The setup script, git and the secret store's command record the marker's
  variable and not the program's marker. (R9)
- [ ] A caller's home folder that differs from the process's is refused, and the
  error names the variable and holds neither value. The same holds for each
  variable that moves niwa's or Claude Code's folders. (R9)

Registering

- [ ] After registering, the instance survives a removal pass run a day later,
  and the library's session listing holds the session with its instance and
  dispatch id. The holder record holds the program name and copy id given. (R10,
  R11, R16)
- [ ] With the process killed after each write registering makes except the last,
  the instance survives a pass inside the wait and is taken by one past it, and
  so are its records. Compose for that session is refused as unregistered. (R12,
  R31, R39)
- [ ] With the process killed after each write, the hold is present whenever any
  session record is. (R11)
- [ ] With the process killed after registering has finished and before it
  returns, compose for a session that never started returns its launch. (R12,
  R30)
- [ ] A registration refused for a malformed session id succeeds on the same
  prepared instance with a good one, and so does one that failed on each of its
  writes. A removal pass run past the wait while a registration is stopped
  between two writes leaves the instance. One made after a removal pass took the
  instance gives the instance-gone reason. (R13)
- [ ] Registering twice returns one dispatch id and leaves one set of records. The
  same session id with a second instance, a second session id with the same
  instance, and another holder are each refused, and the first registration's
  records are unchanged. (R13)
- [ ] In a workspace whose root holds a grant and a level other than strict, a
  registered session's authority check answers none and strict, and dispatching
  from it is refused. (R14)
- [ ] The composed settings enable the approved tool server and disable none.
  (R14)
- [ ] A request naming a level or a grant is refused with the
  authority-not-supported reason, before anything is created. (R15)
- [ ] The documentation has an entry for ending a hold in each of the three cases
  of R16. (R16)

Composing

- [ ] The stand-in is started once by `niwa dispatch` and once from a launch's
  folder, program, arguments and environment alone, for the same request. Every
  argument, variable, settings key and hook the first run records is in the
  second, except those a fixed list in the test names. That list holds only
  R20's exceptions, what R44 adds, and values that differ between any two runs.
  (R17, R20)
- [ ] A task holding newlines, quotes, a leading `--` and non-ASCII text equals the
  first message byte for byte. (R18)
- [ ] The launch's environment holds the marker, not the program's marker and not
  the variable the workspace removes. Its shell is the one the program named.
  Inherited values planted for each name niwa owns are gone. (R19)
- [ ] With attributes in the person's settings, in the caller's variables and an
  inherited one under niwa's prefix, the environment's merged value holds the
  first two and niwa's own last, the holder's among them, and not the inherited
  one. The settings document's merged value holds the first and niwa's own. (R21)
- [ ] In a prepared instance, a hook run with two different niwas in the named
  place and on the PATH runs the named one, runs the other once the named one is
  removed, and still does both after a `niwa apply`. After the named one's folder is
  renamed and a resume names the new path, hooks in the instance and in a worktree of
  it run that one, and no hook file has changed. A resume that names a bad path is
  refused and changes nothing. Hook files in a dispatched
  instance are unchanged from before this feature. (R22)
- [ ] The settings file's mode admits only its owner. The arguments
  hold neither the marker, the caller key nor the task. (R23)
- [ ] A program's plugin folder is in the arguments after niwa's. A resume that names
  its new place has that one and not the old, and so does the next resume, which names
  none. With the folder gone and none named, the resume is refused. No field of any
  call takes a settings document. (R24)
- [ ] With no Claude Code on the caller's PATH and one on the process's, prepare
  gives the no-Claude-Code reason and creates nothing. (R25)

Later starts

- [ ] After the machine's and the workspace's model, profile and message settings
  are changed, and one of the caller's variables too, a second process given only
  the folder, the session id, the shell and the caller's variables composes a
  launch. It equals the first apart from the changed variable, an empty first
  message, no system prompt text, and naming the session to resume in place of
  the one to create. (R26, R27)
- [ ] For each of the sixteen pairs of recorded and current modes, the resumed mode
  is the stricter in R28's order. (R28)
- [ ] With the machine's setting at `auto` or `dontAsk`, prepare is refused with
  the mode's reason when the request names no mode. At `auto` it succeeds when the
  request names `plan` or `default` and refuses the two looser ones. At `dontAsk` it
  refuses all four. A session registered before the setting changed resumes in its
  recorded mode with a warning. (R28)
- [ ] For each of the four modes the machine and workspace can settle on, prepare
  accepts a request naming it or a stricter one, and refuses each looser one with
  the too-loose reason before anything is created. (R28)
- [ ] With the room below the floor, compose for a resume succeeds and no removal
  pass has run. (R29)
- [ ] A session registered a day ago, never started, and with several removal
  passes since, composes as a first start with the task given again. A launch
  record of the same age with no transcript and no hold is removed by the same
  passes. (R30)
- [ ] A task given for a session not said to be unstarted is refused. So is a
  session said to be unstarted that has a conversation, and one not said to be
  unstarted that has none, with two different reasons. (R30)
- [ ] Compose for a resume with no Claude Code on the caller's PATH gives the same
  reason prepare does. (R25)
- [ ] An unregistered session id, and a registered one whose folder is gone, give
  two different reasons. (R31)

- [ ] With the stand-in running its start hooks, confirm succeeds on a first start and
  on a resume. With it running none, only those from the instance's settings, or only
  those from the launch's settings, confirm fails with the hooks reason within its
  time limit, on both. A resume of a session whose conversation is in a worktree
  behaves the same. (R44)
- [ ] With the marks of an earlier start in place and hooks no longer run, confirm for
  a new start fails. (R44)
- [ ] An inherited variable that turns hooks off is not in the launch's environment, and
  a warning names it. The start hook's entry in a dispatched session's settings is
  unchanged. (R44)

Secrets and refusals

- [ ] After every call, on success and on each refusal, no file under the
  workspace, niwa's own folders or the temporary folder holds the marker or the
  task, and neither does any error, warning or captured log line. Files the
  workspace's own setup writes from its variables are outside this check. (R32)
- [ ] A setup script that fails leaves a prepared instance, a warning, and its failure
  among the instance's failed steps, as `niwa dispatch` keeps such an instance. (R7)
- [ ] With git and the setup script printing the marker and failing, the error's text,
  its every formatted, encoded and logged form, and those of an error wrapping it, hold
  the step, program and exit status and not the marker. Asking the error for the
  output returns it. (R32)
- [ ] A test lists every reason word the calls can return and fails when one is
  returned that the documentation for that call doesn't name. (R33)
- [ ] Output captured across every call, successes and refusals, is empty, and the
  process's environment and folder are unchanged. (R34)

Commands and quality

- [ ] The print option on the fixture workspace prints the mode, model, plugins,
  settings and variable names, doesn't print the marker, and leaves the
  workspace and niwa's folders byte-identical. With room below the floor it says
  the launch would be refused. (R35)
- [ ] The command list is unchanged apart from that option. (R36)
- [ ] For the matrix of flags and settings the design lists, the launch arguments,
  environment, settings and records `niwa dispatch` and
  `niwa resume` produce are byte-identical before and after each move of code,
  apart from times and ids, and a source test finds one implementation of each moved
  part. (R37)
- [ ] Twenty overlapping prepare, register and compose sequences in one process,
  under the race detector and beside a running removal pass, each give the
  result they give alone. (R38)
- [ ] The library's compatibility check covers the new calls and passes. (R40)
- [ ] The tests for this feature pass with no API key set and no Claude Code
  installed. (R41)
- [ ] The plan's trial section holds R42's words and names what has to exist
  first. (R42)
- [ ] In the trial, a caller's variable that differs from the process's is refused
  by name. The program's marker reaches neither the launch, niwa's files nor a
  message. (R43)

## Out of Scope

- **Admitting a program.** How a person trusts a program to ask for authority is
  designed separately. R15 keeps its place.
- **How niwa's commands treat a held session.** `niwa retask`, `niwa resume`,
  `niwa wake run` and the rest don't know about holders yet. This is what limits
  the trial.
- **Asking the holder a question, and removal through the holder.**
- **Starting, watching, interrupting and stopping a session.** The program does
  these.
- **Waking a held session.** niwa's session watcher doesn't cover it.
- **A command that prepares or composes for another program,** and any interface
  for programs that aren't written in Go.
- **Refusing to resume a session that's open elsewhere.** It's later work, and waits for
  the read in tsukumogami/niwa#1699. Until then the program checks for itself just before
  it resumes.
- **Agents other than Claude Code.**
- **Restoring a missing instance on a resume.** The hold makes it rare, and
  `niwa resume` still does it for niwa's own sessions.

## Known Limitations

- An older niwa run in the same workspace doesn't know about holders. It honors
  the hold, but its cleanup of old launch records may remove the record of a
  session that never started.
- A session can write the files of its own instance, its hold included, unless
  the workspace's own hooks prevent it. The record of who holds it is outside the
  instance.
- A person whose shell moves Claude Code's folder with a variable needs the
  program to have the same value in its own process.
- Whether Claude Code accepts a settings file and added system prompt text when a
  program drives it hasn't been tried yet, nor whether niwa's hook runs when such a session
  is resumed. The design says what changes if it doesn't.
- `niwa resume` still refuses a session recorded in one of the two modes R28 names,
  and `niwa dispatch` still starts one. Neither changes here.

## Decisions and Trade-offs

**Preparing and composing are two calls.** One call would be shorter. The
dispatch id and the authority record have to exist before a launch can be
composed, and registering needs its own point at which a program can die, so it
sits between them.

**The hold comes first, and an unfinished one expires.** Writing the hold last
would mean a crash leaves nothing to clean up, but it would also leave a moment
when the records say a session exists and nothing keeps its folder. Writing it
first and never expiring it would leave a folder that only a person can remove.
The record of who holds the session is marked complete as the last write, so the
two cases can be told apart.

**The task is given again for a session that never started.** Storing it would
save the program a field. It's the person's private text, and nothing else in
niwa needs it.

**The caller's variables are given again on every start.** Recording them would
make a resume repeat the first launch exactly, and would put a person's tokens in
a file. It also means a person's changed PATH takes effect, which is what they
expect from a new start.

**The tool servers are named in the record.** An empty list would turn off every
server the workspace approved, and no list would mean all of them for good. The
approved ones by name match what a person gets by starting a session there.

**A held session starts in the mode `niwa dispatch` would pick.** A stricter
default for programs was considered. It would make the same workspace behave in
two ways, and the program can name a stricter mode itself.

**A mode that can't be compared is refused at the start.** `niwa dispatch` accepts
two modes that `niwa resume` later refuses. A program would find that out a day
later, with a conversation it can't reopen.

**A program can't pass a settings document.** Two sources of settings would need
rules for which wins, and the resume would have to record the program's. A plugin
folder already carries hooks and tool servers.
