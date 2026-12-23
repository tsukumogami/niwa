---
schema: brief/v1
status: Draft
problem: |
  A Go program that builds on niwa's sessions can't import niwa's code: all of
  it is internal. It runs the binary and parses output, or reads niwa's files
  and copies niwa's rules, and no check tells it when a release changes a
  function or a file format under it.
outcome: |
  A program's author requires niwa's module and gets the answers the commands
  give, plus the instance lock the commands take. A niwa change that would
  break their compiled program is refused unless declared, and every release
  checks the published file formats against their definitions.
---

# BRIEF: niwa-session-export

## Status

Draft

This brief frames the first set of niwa packages a program outside niwa's
repository can import, and the promise that comes with them. The downstream
PRD owns the requirements; the design owns which packages, what they are
called and how the checks work.

## Problem Statement

niwa knows things about a workspace that other programs want to know: which
sessions it dispatched and how each was launched, whether an instance may be
removed and why not, what authority a session holds, and whether a command is
working on an instance right now. niwa's own commands answer all four. A
program that isn't niwa has two ways to get the same answers, and both cost
its author more than they should.

The first is to run the niwa binary and read what it prints. The `--json`
output is documented and versioned, and it stays the right route for a program
in another language. For a Go program it means a process per question, a niwa
binary on the machine that matches the output the program was written against,
and one thing it can't do at all: hold the lock niwa's commands take on an
instance before they resume or remove it. A lock taken by a child process is
gone when that process exits, so a program that wants niwa to leave an
instance alone while it works has nothing to hold.

The second is to read niwa's files directly. That means copying niwa's rules
for reading them: which schema versions a reader accepts, how a session maps
to an instance, what makes a record count. Every Go package in niwa sits under
`internal/`, which the Go toolchain refuses to import from another module, so
the copy is the only option. And the copy breaks without warning. The
session-state file was described as a stable contract, and a later version of
it still reached a reader that couldn't take it. Naming a file a contract did
nothing, because no check compared what niwa writes with what niwa said it
writes.

Neither route gives the program's author anything to rely on across a niwa
upgrade. niwa makes no promise about its Go code, so nothing in niwa's checks
would notice a rename that breaks a caller. And it makes a promise about its
files that nothing enforces.

## User Outcome

The author of a Go program adds niwa's module to their `go.mod` and calls it.
With no niwa binary run, their program lists a workspace's sessions and their
launch records, asks the removal verdict for an instance, reads the authority
a session holds, and takes the instance lock niwa's own commands take. What
they get is what the matching command prints on the same machine, at every
release.

They can't use the library to claim more than they hold. The library works out
the caller's standing itself, the way the commands do, and a value the caller
passes in can only narrow it.

They upgrade niwa without reading its diff. A change that would break a
program compiled against the last release doesn't get through niwa's checks
unless it is declared as breaking, and then the release notes say so. The
files niwa calls published formats each have a published definition per
version, every release checks niwa's real output against it, and a new version
is published with a reader that takes it before niwa starts writing it.

A person who only uses the commands notices nothing. Every command behaves as
it did.

## User Journeys

### A tool author reads a workspace from their own program

Someone writing a Go tool that shows a workspace's sessions starts in an empty
directory outside niwa's repository. They require the released niwa module,
write a short `main` that lists the workspace's sessions and prints the
removal verdict for one instance, and run it. No niwa binary runs. They
compare what it prints with `niwa sessions --json` and with niwa's
verdict-only removal read on the same machine and the answers match.

### A tool author's program meets a niwa command on the same instance

The same author wants their program to do work on an instance without niwa
resuming or removing it underneath. Their program asks the library for the
instance's lock. While `niwa resume` is holding that instance, the attempt is
refused and the refusal names who holds the lock, so the program can say so
and wait or stop. When nothing holds it, the program gets the lock and niwa's
commands wait on the program in turn.

### A program run by an agent asks what its caller may do

An agent session runs a program built on the library. The program tells the
library that its caller is a person, then asks what the caller may do. The
library answers with the standing of the agent session it found itself
running in. The program's claim changed nothing, because a value passed in
can narrow what the library works out and can't widen it.

### A niwa contributor renames an exported function

A contributor opens a pull request that renames a function in one of the
exported packages. Knowing niwa's checks build a program from outside the
repository, they edit that program to match. A check still fails, naming the
function and the promise it breaks, because it built the outside program as
it stood at the last release. The contributor either keeps the old name
working or declares the change as breaking; declared, the check passes and
the release notes carry the break.

### A niwa contributor changes a published file format

A contributor changes a field niwa writes into the session-state file. If
they give the file a version number no definition is published for, the
release check fails and names the format and the unpublished version. If they
keep the old version number, it fails too, as an incompatible change to a
published version. It passes once the new version's definition is published
and its reader takes a file of that version, which is the order a program
reading the file needs.

## Scope Boundary

### In scope

- The first set of niwa packages a Go program outside the repository can
  import: reading a workspace's sessions and their launch records, the
  removal verdict for an instance, the authority a session holds, and the
  instance lock niwa's commands take.
- The promise that comes with those packages: what a caller compiled against
  one release can count on at the next, and which unit the promise attaches
  to.
- A check in niwa's own pipeline that refuses a change breaking a program
  compiled against the last release, and the way a change is declared as
  breaking so the release notes carry it.
- The files that stay published formats with a version, the session-state
  file first and the session mapping and the lineage entry among them: where
  each version's definition is published, and the release check that compares
  what niwa writes with it.
- How a calling program supplies what niwa's commands take from their own
  process today, such as the path of the niwa binary and the stream output
  goes to.
- How the library works out the caller's standing, and the rule that a
  caller's own claim can only narrow it.
- Documentation of what the promise covers and what it doesn't.
- Every existing command printing what it printed before.

### Out of scope

- Telling a session another program holds from one that is gone. Through the
  library such a session reads as gone, exactly as it does through the
  commands today. What the first export reads is correct for niwa's own
  sessions; a later feature owns the rest.
- Registering a session from a host program. The first export reads and
  locks; it doesn't let a caller create niwa's records.
- Launching, resuming or retasking a session through the library. Those
  flows live in niwa's command files and stay there, beyond what the first
  export needs moved.
- A promise to programs in other languages beyond the one they already have.
  They use the commands and their JSON output, which stay as documented.
- The resume table, workspace configuration and user settings as importable
  surfaces.
- Anything across machines. The library answers for the machine it runs on.
- A promise about Go toolchains older than the one niwa itself builds with.

