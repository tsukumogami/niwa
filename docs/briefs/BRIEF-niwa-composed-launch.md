---
schema: brief/v1
status: Accepted
problem: |
  A program that starts and holds its own Claude Code sessions can't have them
  run in a niwa instance with what niwa gives a session it launches. niwa works
  all of that out while it starts the session itself, so the program either
  gives up holding the session or copies niwa's rules and drifts from them.
outcome: |
  A program asks niwa for an instance and for everything a session's launch
  needs, starts the session itself, and gets the same launch again at every
  later start. The person's session behaves as one niwa launched. Someone who
  only uses niwa's commands gains a way to look at a launch first.
---

# BRIEF: niwa-composed-launch

## Status

Accepted

## Problem Statement

When niwa launches a session for someone, it does two jobs in one go. It
prepares a fresh instance of the workspace, and it works out how the session
should run there: which hooks and settings apply, what the session finds in its
environment, how freely it may act, which model and plugins it uses, what it's
told about its authority, and how its telemetry ties it to the work that
started it. Then it starts the session, in the background, and lets go of it.

Some programs can't use a session started that way. A desktop app that shows a
conversation as it happens, answers its permission prompts and stops it
mid-turn has to be the one that starts the session and holds its input and
output. For such a program niwa's launch is all or nothing. If niwa starts the
session, the program can't hold it. If the program starts the session, it gets
none of what niwa worked out.

Starting one by hand in a niwa instance shows the gap. The session picks up the
settings and hooks that sit in the instance, so it looks right. The values niwa
adds only at launch are missing, and nothing says so: hooks that depend on them
take their default path, the session has no identity in the workspace's records,
and niwa's own cleanup sees an instance no session claims.

The program's author can copy niwa's launch rules instead. Those rules are
spread through one long command, they change often, and nothing tells the copy
when it has gone wrong. A session's rules about what it may do are among the
things copied, so a stale copy isn't only a display fault.

There's a second cost at every later start. A session that has been stopped has
to come back with what it had the first time, and sometimes with less freedom
than it had. niwa keeps what it needs to do that for sessions it launched. A
program holding its own sessions would have to keep its own record and judge
the same cases.

## User Outcome

The author of a program that holds sessions stops thinking about how niwa
launches one. Their program says what the session is for and gets back an instance
and a finished launch, with nothing left to decide. It starts the session
itself, when it wants to, and holds it from the first byte. Asking costs
nothing if the program changes its mind: no session has started, and niwa tidies
up an instance nobody used.

The person using that program can't tell the session from one niwa launched. The
same hooks run, the same rules hold, the same telemetry shows where the work
came from, and the task they typed reaches the session word for word. When they
come back tomorrow, the session comes back as it was, or stricter where that
was recorded, and the task isn't sent a second time. Credentials the program
keeps for itself don't end up in the session or in niwa's files.

When niwa can't do what was asked, the program learns why in a form it can act
on, before anything has been left behind that needs a person.

A person who only uses niwa's commands sees nothing new, apart from being able
to look at a launch before making it.

## User Journeys

### A desktop app starts a session for a person

A person types a task into a desktop app and picks a workspace. The app has
already chosen the session's identity. It asks niwa for a prepared instance,
tells niwa which session will live there and who holds it, and asks for the
launch. It starts the session with exactly what it got back and sends the task.
The person watches the first turn stream in, in a session that follows the
workspace's rules, and finds it in the workspace's records like any other.

### The app comes back after a restart

The app was closed overnight, or it crashed. On the next start the person opens
yesterday's conversation. The app names the session and asks for its launch
again, having kept nothing of niwa's from the day before. The session continues
where it stopped, with the same setup. If its freedom to act was narrowed in
the meantime, it comes back narrowed. A full disk doesn't stop it from coming
back.

### A launch is refused

A person picks a project that was never set up as a niwa workspace, or the disk is nearly
full, or the program asks for authority niwa won't give it. The app gets a
refusal that says which of these it is, and shows the person something they can
act on. No session has started and nothing needs cleaning up by hand.

### The app dies half way

The app is killed after it asked for an instance and before it started the
session. If it had not yet claimed the instance, niwa's ordinary cleanup takes
it after its usual wait. If it had, the instance stays, and the app finds
its session again on the next start and can start it then.

### A person looks before launching

Someone about to launch a session from the command line wants to know what it
would run with: which permission mode wins, which plugins load, which settings
apply. They ask niwa to show the launch. They read it, and nothing has been
created or started.

### A contributor changes how niwa launches a session

A niwa contributor adds something to every launch. They change it in one place,
and both the sessions niwa starts and the sessions other programs start get it.
There's no second copy to remember.

## Scope Boundary

### In

- Preparing an instance for a session another program will start, with the
  cleanup and the disk check a command that starts work does first.
- Tying a session a program has chosen to that instance, before the session
  exists, so niwa keeps the instance and knows who holds it.
- Everything needed to start the session the first time, and to start it again
  later, including after the program restarts.
- What a program supplies: which niwa the session's hooks run, the person's
  shell and variables, the program's own plugins, and what a person can already
  say about a launch from the command line.
- Refusals a program can tell apart.
- Keeping the program's and the person's secrets out of what niwa records.
- Showing a launch from the command line without making it.
- niwa's own launches and other programs' launches following the same rules from
  the same place.
- A trial that lets one program start one real session early, on throwaway work.

### Out

- How a person admits a program so it may ask for authority. Until then a
  program's launch gets no authority and the strictest level.
- How niwa's other commands treat a session a program holds. Until that exists,
  some of them could start a second copy of one, which is why the trial is
  limited to throwaway sessions.
- Asking the holding program a question, or removing an instance through it.
- Starting, watching or stopping the session. The program does all three.
- A command that prepares an instance or works out a launch for another
  program. Only a program built on niwa's library gets these.
- Programs in other languages, and agents other than Claude Code.
