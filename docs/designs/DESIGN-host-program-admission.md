---
schema: design/v1
status: Draft
problem: |
  niwa gives a launch a person's authority only when it finds a controlling
  terminal and no agent above it. A desktop app or a scheduled script has no
  terminal, and to niwa it looks the same as a process an agent left behind.
  niwa needs evidence that can stand in for the terminal: which program is
  calling, and that a person said it acts for them. Both have to be read from
  places the caller doesn't control, and both have to reach every path that
  decides what a launch or an authority change may hold.
upstream: docs/prds/PRD-host-program-admission.md
---

# DESIGN: host-program-admission

## Status

Draft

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
- **Quick:** at most 50 ms more on a launch with 100 admissions on file.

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

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
