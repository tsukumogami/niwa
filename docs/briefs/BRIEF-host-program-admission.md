---
schema: brief/v1
status: Accepted
problem: |
  A person who starts sessions through a desktop app or a scheduled job can't
  make those sessions count as theirs. niwa can't tell such a program from an
  agent working on its own, so its sessions get no authority. The one way
  round it today trusts every program without a terminal, not the one meant.
outcome: |
  The person says once that a program they chose acts for them. From then on,
  what it starts holds what they could have given it from a terminal, and the
  records name the program. No program or agent can say it in their place,
  and they can take it back whenever they like.
motivating_context: |
  niwa is gaining a library, so programs other than its own command will
  start sessions. A desktop app is the first of them. Its window would open
  sessions that can't merge, close or hand on anything, unless niwa learns
  which programs a person stands behind.
---

# BRIEF: host-program-admission

## Status

Accepted

## Problem Statement

niwa gives a session authority because a person started it. At a terminal,
that's settled: niwa looks at what launched the command, finds no agent there,
finds a terminal, and treats the launch as the person's. The session can then
be allowed to merge a pull request or close an issue, up to the limits the
machine and the workspace set.

A growing share of launches don't happen at a terminal. Someone clicks a
button in a desktop app, or a job they scheduled runs at six in the morning.
The person is just as much behind those launches, but niwa has no way to see
it. An agent can also start a process that has no terminal, so a missing
terminal says nothing about who is asking. niwa does the safe thing and gives
the session no authority at all. The person who clicked the button gets a
worker that stops at the first step that needs permission, and has to go to a
terminal to start it again.

There is a way round it, and it's too wide. A machine-wide switch lets
launches without a terminal count as the person's. It can't say which program
it's for. Turning it on for one scheduled job also turns it on for everything
else on the machine that runs without a terminal, including whatever an agent
manages to start outside its own session.

Afterwards, nobody can tell what happened either. A record can say that a
launch came from somewhere without a terminal, but not that a particular app
started it on a particular person's behalf.

## User Outcome

A person decides once that a program acts for them, in a way that works even
if they never open a terminal. After that they stop thinking about it.
Sessions started from the app or by the scheduled job can hold what the person
could have given them by hand, and no more: the machine's and the workspace's
limits still apply.

The decision stays theirs. An agent working in its session can't make it,
neither can the program that would benefit, and an agent that runs the program
from inside that session gains nothing by it. (An agent that has left its
session and runs as the person is a different problem, listed below as out of
scope.) A program they never chose is
treated as it is today, and it's told what the person would have to do.

When they look back, they can see which program started each session and who
stood behind it, including the launches that were refused. When they change
their mind, the program's next launch no longer counts as theirs. Sessions
already running keep what they were given.

## User Journeys

### A person who works only in a desktop app starts their first session

Someone installed a desktop app that starts agent sessions, and they've never
used niwa's command. They press start on a task that should end in a merged
pull request. The app finds that niwa doesn't yet accept it and shows them the
step only they can take. They take it, without a terminal, and press start
again. The session holds the authority they asked for, and the app never asks
about this again unless something about it changes.

### A person schedules a script that starts sessions overnight

A maintainer has a script that starts a session every morning to look after a
repository's dependencies. They want its sessions to close the issues they
resolve. From a terminal, they tell niwa the script acts for them. The next
morning's session closes its issues while they're asleep, and nothing else on
the machine gained that standing.

### An agent tries to use an accepted program

An agent whose session may not merge finds the accepted script and runs it, to
get a new session that can. The new session gets no more than the agent's own
session holds, because the agent is the one who asked. If the agent tries to
have another program accepted, it's refused, and nothing appears on the
person's screen.

### A program passes on a session's request

A desktop app hosts sessions, and one of them asks the app to start a helper.
The app passes the request to niwa and says which session it's for. The helper
is that session's child and holds no more than that session could hand on. The
person's own standing with the app isn't lent to the session that asked.

### A person takes it back and checks what was done

Someone stops using an app and withdraws their word. The app's next launch
gets no authority and says why, while a session it started an hour ago
finishes its work. They then read back every launch the app made or was
refused, with its name on each, to decide whether anything needs undoing.

## Scope Boundary

### In scope

- How a person accepts a program and withdraws it, with a terminal or without
  one, and why no program or agent can do either.
- What makes a program the one that was accepted, across updates, copies and
  edits, and an honest account of what that can't tell apart.
- What an accepted program's launches and changes of authority count as, and
  the limits that still bind them.
- What happens when a program asks on behalf of a session it hosts, and when
  it hosts sessions and doesn't say which one is asking.
- How a program learns whether it's accepted and what the person must do,
  without starting anything.
- What the records and the log say about each launch, including refused ones.
- What becomes of the machine-wide switch for launches without a terminal.
- One rule for niwa's command and its library.

### Out of scope

- The library's launch call and the call that registers sessions a program
  hosts. They're separate features that will use this rule.
- Removing instances by force on a person's word. A later feature may reuse
  acceptance for it, and nothing for it is built here.
- The app's own screens. niwa says what the person must do, and each app
  decides how to show it.
- Protecting a machine from an agent that has left its session and runs freely
  as the person's user. Only running agents in a sandbox stops that.
- Verifying who published a program. A person accepts what's on their machine;
  niwa doesn't vouch for where it came from.
- Checking the caller when a stopped session is resumed or given a new task.
  Those paths don't check it today, and changing that is separate work.
