---
schema: brief/v1
status: Accepted
problem: |
  A program that runs Claude Code sessions itself can put one in a niwa folder,
  but niwa doesn't know the session is the program's. Once the program closes,
  niwa takes the session for finished: a cleanup can delete its folder, and a
  command can start a second copy of its conversation.
outcome: |
  A person's session stays theirs, with its folder and its place in niwa's
  listing, whether or not the program that runs it is open. It ends when someone
  says it's over, and never because time passed or a program was closed.
---

# BRIEF: Registered Sessions

## Status

Accepted

## Problem Statement

niwa makes a folder for each Claude Code session it starts, and it cleans up
folders whose session is over. It works out whether a session is over from what
Claude Code reports about its own background sessions.

Some programs run Claude Code sessions themselves: a desktop app, an editor, a
script with a loop. Such a program starts the process, sends the messages and
starts the session again tomorrow. Claude Code doesn't list a session like that
once its process has ended. So the moment the person closes the app, niwa sees a
folder with a session nobody is running and no sign that it will be back. The next
launch anywhere in the workspace may delete that folder, with whatever the person
left there that niwa's other checks don't cover. A `niwa resume` or a grant
change can start the conversation a second time, beside the copy the app starts
when it opens again.

niwa's rule for a session that is open in another program covers part of this. It
sees the other program's process, so it protects a session only while that process
runs. An app that is closed has no process, and a cleanup can run at any time while it's
closed.

The author of such a program has no good way around it. Keeping a process alive
only to keep a folder is wasteful and ends with a reboot. Working outside niwa
gives up the workspace's setup, its command gate and its record of who may do
what.

## User Outcome

Someone who works in a program built on niwa closes it on Friday, reboots over the
weekend and opens it on Monday. Every session is where they left it, files
included. In between, launches and cleanups in the same workspace went on as
usual and took nothing of theirs.

Anyone who looks at niwa meanwhile can see that the session belongs to a program,
which program, and since when. If they ask niwa to delete, wake or stop it, niwa
refuses and says who has it and what would let the request through. When the
session really is over, one plain step says so, and from then on niwa treats the
folder like any other.

The program's author asks niwa once, before starting the session, and can rely on
the answer from then on. If their program crashes halfway through asking, a kept
folder is left and never a lost one.

## User Journeys

### A person closes the program and comes back

A developer has three conversations open in a desktop app that keeps them in niwa
folders. They quit the app and go home. Overnight a teammate's script launches
work in the same workspace, and each launch cleans up first. In the morning the
developer opens the app, and the three conversations carry on in the same folders.

### A program's author adds niwa folders to an existing app

An author whose app already runs Claude Code wants each conversation to have its
own niwa folder. Before it starts a conversation, the app tells niwa which session
is coming and which program it is. niwa answers yes, or says exactly what's wrong.
The author writes no code to keep the folder alive.

### An operator clears space

An operator sees a folder that no cleanup removes. niwa's listing says which
program has it and since when. The program was uninstalled last month. The operator
runs the step the listing names, and the next cleanup judges the folder by the
ordinary rules, so unpushed work is still kept.

### A coordinator hands work to a session a program has

A coordinating session tries to give a new task to a session a person took on in
their app. niwa refuses, starts nothing, and names the program. The coordinator
asks the person instead of ending up with two copies.

### A person changes what a session may do while its program is closed

An operator narrows a session's grant in the evening. The change applies at once.
niwa says that the session hasn't been told yet, and starts nothing to tell it. The
session learns of the change the next time its program starts it.

## Scope Boundary

**In:**

- Telling niwa that a session belongs to a program, before the session first runs
- What niwa keeps, refuses and shows for such a session, with the program open and
  with it closed
- Two programs, or two copies of one program, each with sessions of their own
- How a session stops belonging to a program, and who says so
- What a crash at any point of the telling leaves behind
- Which older niwa releases in the same workspace also keep the folder, and what
  the ones before them do
- What a program can tell niwa without being written in Go
- The answer when a part niwa relies on isn't installed

**Out:**

- Asking the program about a session, or stopping, messaging or removing one
  through it. Those need the program to answer, and are later work.
- Building the launch: folder setup, settings and command line. That has its own
  design.
- Which programs may do this, and any check that a program is what it says it is.
  niwa guards against mistakes here, not against a program that lies.
- What authority a session registered this way may be given, how the request names
  the session it acts for, and the permission mode of a person's own launch. niwa's
  maintainer decides these first, and the feature holds whichever way they go.
- Seeing that a session is open elsewhere from its process. niwa's rule for held
  sessions does that, and this feature adds to it.

## References

- [PRD: Held Sessions](../prds/PRD-niwa-held-sessions.md): the rule for a session
  another process has open, which this feature extends.
- [DESIGN: Held Sessions](../designs/DESIGN-niwa-held-sessions.md): where that rule
  leaves room for a program that registers itself.
