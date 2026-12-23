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

<Phase 3 will name the concrete journeys that exercise the feature.>

## Scope Boundary

<Phase 3 will record what this feature holds in and pushes out.>
