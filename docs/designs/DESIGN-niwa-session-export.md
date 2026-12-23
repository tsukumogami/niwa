---
schema: design/v1
status: Draft
problem: |
  Every niwa package sits under internal/, and the four answers a program
  outside niwa wants (sessions and launch records, the removal verdict, a
  session's authority, the instance lock) are assembled in the command
  package, with unexported row types, command-only readers and test seams
  mixed in. Nothing compares niwa's exported Go names or the files it writes
  with what an earlier release shipped. The first export has to move those
  answers behind importable packages without a second implementation, and add
  two checks niwa's pipeline has no shape for today.
upstream: docs/prds/PRD-niwa-session-export.md
---

# DESIGN: niwa-session-export

## Status

Draft

## Context and Problem Statement

niwa's module is `github.com/tsukumogami/niwa`. It has 76 packages, and all
but the command's `main` package and the functional test package are under
`internal/`, which the Go toolchain refuses to import from another module.
The requirements ask for a first set of packages a Go program in another
module can import, giving it what four niwa commands answer today and the
lock those commands take, with a promise about what stays compilable across
releases and two checks that hold niwa to it.

The answers aren't sitting in packages that could be moved out as they are.
Each is put together in `internal/cli`, next to the cobra commands:

- **The sessions listing** (`niwa sessions --json`) starts at `listSessions`
  and runs through about 1,100 lines in 24 files. Its row types are
  unexported, and its review rows pull in the watcher.
- **A session's authority** (`niwa authority check --json`) is about 1,000
  lines. The binding rule (`authority.Bind`, `authority.CheckDoc`) is pure,
  but the 13-method reader it binds against is implemented in the command
  package, as is policy loading.
- **The removal verdict** (`niwa reap --verdict-only --json`) is the largest:
  about 5,300 lines in 57 files reach `runPass` in verdict-only mode and
  `printVerdictsJSON`. It runs git and other programs, runs commands the
  workspace's configuration names, reads tokens from the environment, makes a
  scratch directory under the home directory, and may take the instance lock.
- **The instance lock** is 100 lines in the command package over
  `workspace.InstanceLockPath` and `filelock.TryFileLock`. A refused taker
  gets the holder only as text inside a wrapped error.

The packages underneath have their own problems as public surface.
`internal/workspace` exports 477 names and pulls in 45 other niwa packages;
`internal/removal` exports 254 and spawns processes; `internal/authority`
exports mutable slices; `internal/callerplace`, which works out whether the
caller is a person or an agent, exports test seams (`StubAncestry` and
others) and reads test variables under a build tag. The record readers a
caller needs (session mapping, launch record, session-state, lineage) are a
separable slice of `workspace` of about 1,660 lines.

So the design has to answer how the same code serves the command and the
library (the requirements forbid a second implementation kept in step by
hand), what the importable packages are and what they are called, and which
of them the promise covers.

It also has to add two checks, and niwa's pipeline has no place for either
today:

- **A compatibility check** that fails when a change would stop a program
  compiled against the last release from compiling, unless the change
  declares the break. The requirements fix two of its properties: it builds
  an outside program *as it stood at the last release* against the code under
  check, so a pull request can't fix the program and the library together and
  pass; and it compares every exported name of the covered packages, so a
  break to a name the program doesn't use is caught too. Adding an exported
  name, or a field to an exported struct, is not a break and must not trip
  either comparison: a later feature will add a field to each reason in a
  removal verdict, and that has to pass with nothing declared. Nothing under
  niwa's `test/` directory is compared, and the outside program doesn't live
  under `test/standin/`, where another piece of work keeps test-only
  stand-in programs. niwa's test workflow checks out one commit with no
  tags, releases are tagged with hand-written notes, and no convention for a
  breaking change exists. A declared break has to reach the release notes
  under a "Breaking changes" heading before the tag exists.
- **A format check** over the three files that become published formats: the
  session-state file (`niwa.session-state/v1` and `/v2`), the lineage entry
  (`niwa.lineage.entry/v1`) and the session mapping, which carries no version
  at all today. Each version needs a definition a check can read; the check
  has niwa write each file with the code its commands use and compares the
  result with the definition of the version the file states. A file stating
  an unpublished version fails, a file that differs from its stated version's
  definition fails as an incompatible change, a shipped definition that
  changed fails, and the library's reader must take every published version
  before niwa writes it. Today the definitions are prose tables in guides.

Three smaller things come with the export. The library works out its
caller's standing itself, from the process's environment, ancestors, terminal
and account, and a caller's claim can only narrow the answer; no exported
variable, option or build tag may widen it. The library writes nothing to the
calling program's output streams, never exits the process, and never looks
for a niwa binary. And every check this feature adds reports "did not run"
when it couldn't, which counts as a failure in CI unless that exact case is
declared, including the first release, where no earlier release holds the
outside program or the definitions.

## Decision Drivers

- **One implementation.** The command and the library reach each answer
  through the same code. Whatever moves out of the command package, the
  command then calls.
- **Equal documents.** For the same workspace, the JSON the library writes
  for sessions, the verdict and authority equals what the command prints.
  The commands' output and exit status don't change.
- **A small surface that can keep its promise.** Every exported name in a
  covered package is a name niwa must keep or declare breaking. Exporting
  `workspace` or `removal` as they are would put hundreds of names under the
  promise.
- **Additions are free.** A new exported name or a new field in an exported
  struct needs no declaration, so exported result types are structs a caller
  reads and niwa constructs, and the checks must not flag an added field.
- **The standing can't be widened.** No package-level variable other than
  error values in the covered packages, no build constraint beyond operating
  system and architecture in the code that places the caller.
- **No process state taken silently.** No write to the caller's standard
  streams, no `os.Exit`, no niwa binary looked up.
- **The check can't be edited around.** The outside program is built from the
  last release's copy. The declaration of a break outlives the pull request
  that made it and expires at the release.
- **Checks that say when they didn't run.** Passed, failed or did not run,
  with the did-not-run cases enumerated and fatal in CI unless declared.
- **Fits the pipeline niwa has.** One test workflow with a required-checks
  list the release workflow reads, releases cut from annotated tags, gofmt
  and go vet as the only linters, no generated code, no cgo.
- **A caller's build stays light.** Importing the library doesn't compile the
  command package or pull modules the library's own packages don't import.
- **Leave `test/` alone.** Nothing under `test/` is covered, compared or
  documented as part of the library, and `test/standin/` isn't touched.
- **Out of reach of this design.** Telling a held session from a gone one,
  registering a session from a host program, launching or resuming through
  the library, the resume table, configuration and settings, other machines.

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
