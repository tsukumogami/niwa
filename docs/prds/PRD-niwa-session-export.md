---
schema: prd/v1
status: Draft
problem: |
  A Go program that builds on niwa's sessions can't import niwa's code, because
  every package is internal. It runs the binary and parses output, which can't
  hold the instance lock, or reads niwa's files and copies niwa's rules. niwa
  promises nothing about its Go code and checks nothing about the files it calls
  published formats, so an upgrade can break such a program unnoticed.
goals: |
  A program's author requires niwa's module and gets the answers the commands
  give for sessions, launch records, the removal verdict and a session's
  authority, plus the instance lock the commands take. A change that would break
  their compiled program is refused unless declared, every release checks the
  published file formats against their definitions, and the commands behave as
  they did.
upstream: docs/briefs/BRIEF-niwa-session-export.md
---

# PRD: niwa-session-export

## Status

Draft

## Problem Statement

niwa knows four things about a workspace that other programs want to know:
which sessions it dispatched and how each was launched, whether an instance may
be removed and why not, what authority a session holds, and whether a command
is working on an instance right now. niwa's commands answer all four. A Go
program that isn't niwa has two ways to get the same answers, and neither gives
its author anything to rely on.

It can run the niwa binary and read the `--json` output. That output is
documented and versioned and stays the right route for a program in another
language. For a Go program it costs a process per question and a niwa binary
that matches the output the program was written against, and it can't do one
thing at all: hold the lock niwa's commands take on an instance. A lock a child
process takes is gone when the child exits.

Or it can read niwa's files and copy niwa's rules for reading them. The copy is
the only option, because every niwa package sits under `internal/` and the Go
toolchain refuses to import those from another module. The copy also breaks
without warning. niwa's guide calls the session-state file a stable contract
for programs outside niwa, and a second version of that file still reached
readers that couldn't take it: an older niwa set the file aside and lost the
mode a person had set. The launch record had the same kind of break
when a field was added without a new version and an older strict reader refused
every record that carried it. Both were handled by hand, in release notes.
No check compares what niwa writes with what niwa said it writes, the
definitions are prose tables in guides, and one of the files a reader needs, the
session mapping, carries no version at all.

On the Go side there is nothing to break yet, which is the point: niwa makes no
promise about any Go name, has no convention for declaring a breaking change,
and its release notes are written by hand from the commit range. Go's own
tooling doesn't help here either, since it treats a module below version 1 as
free to break. So the author of a program built on niwa has no way to upgrade
niwa without reading its diff.

## Goals

- The author of a Go program requires the released niwa module and, with no
  niwa binary run, gets what the matching niwa command answers on the same
  machine: a workspace's sessions and their launch records, the removal verdict
  for an instance, and the authority a session holds.
- Their program can take the lock niwa's commands take on an instance, and each
  side is refused while the other holds it.
- The library can't be used to claim more standing than the calling process
  has.
- A niwa change that would break a program compiled against the last release
  doesn't pass niwa's checks unless it is declared as breaking, and a declared
  break is in the release notes.
- Each file niwa calls a published format has a definition per version, and no
  release goes out writing something its definition doesn't describe.
- A person who only uses the commands notices nothing.

## User Stories

1. As the author of a Go tool that shows a workspace's sessions, I want to
   require niwa's module from an empty directory and list the sessions and
   print the removal verdict for one instance, so that my tool gives the
   answers `niwa sessions --json` and the verdict-only removal read give
   without running a niwa binary.
2. As the author of a program that works on an instance, I want to take the
   lock niwa's commands take on it, so that `niwa resume` or a removal doesn't
   act on the instance underneath my program, and so that my program is told
   who holds the lock when a niwa command got there first.
3. As the person running a workspace, I want a program an agent session runs
   to get that session's standing from the library whatever the program says
   about its caller, so that building on the library is never a way around what
   a session may do.
4. As a niwa contributor who renames an exported function, I want a check to
   fail and name the function and the promise even when I also fixed the
   program niwa's checks build, so that I either keep the old name working or
   declare the break where the release notes will pick it up.
5. As a niwa contributor who changes a field in the session-state file, I want
   the release check to refuse the change until the new version's definition is
   published and niwa's reader takes it, so that a program reading the file
   gets a reader before it gets the file.
6. As the author of a program compiled against one niwa release, I want the
   documentation to say what I can count on at the next release and what I
   can't, so that I know which packages and which files I may build on.

## Requirements

Three terms are used throughout.

- **The library** is the set of niwa packages a program in another Go module
  can import once this feature ships.
- **The covered surface** is the part of the library the compatibility promise
  applies to. Which packages it is, what they are called, and whether the
  promise attaches to the whole module or to a named set of packages are
  decisions for the design; the requirements hold whichever is chosen.
- **A published format** is a file niwa writes that a program outside niwa may
  read, with a version and a definition niwa commits to.

### Functional: what the library answers

**R1. Importable from another module.** A program in its own Go module, in a
directory outside niwa's repository, requires a released niwa version with no
`replace` directive and builds against the library using a Go toolchain at the
version niwa's `go.mod` names, on every platform niwa publishes a binary for.

**R2. No niwa binary.** No call in the library runs or looks for a niwa
binary. The library never treats the path of the program it runs in as niwa's.

**R3. Sessions and launch records.** Given a workspace, the library lists its
sessions with, for each session, every fact `niwa sessions --json` prints for
it, and reads the workspace's launch records. For the same workspace on the
same machine at the same moment, the two listings name the same sessions and
agree on every such fact.

**R4. Launch records carry no caller key.** A launch record the library returns
doesn't expose the secret a dispatched session uses to identify itself to niwa
(its caller key), in any field.

**R5. Removal verdict.** Given an instance, the library answers the removal
verdict niwa's verdict-only removal read (`niwa reap --verdict-only --json`)
gives for that instance on the same machine: the same verdict and the same
reasons.

**R6. What the verdict does.** Asking the verdict through the library does what
the command's verdict-only read does and nothing more. That includes the
programs the read runs (git and the others it uses today, and the commands the
workspace's own configuration names for the read) and any lock it takes while
it reads. The documentation lists them (R25).

**R7. A session's authority.** Given a workspace and a session id, the library
answers the authority that session holds, with every fact `niwa authority
check --json` prints for that session.

**R8. Reads write nothing.** Listing sessions, reading launch records and
reading a session's authority create, change and remove no file in the
workspace or under the account's home directory.

**R9. Held sessions read as gone.** A session another program holds reads
through the library exactly as it reads through the commands today, which is
as gone. This feature doesn't change that through either route.

### Functional: the instance lock

**R10. The same lock.** The library takes the lock niwa's commands take on an
instance: the same file, found the same way. The library works out where that
file is itself. A caller names the instance and can't direct the library to a
different lock file.

**R11. Refused, naming the holder.** When a niwa command holds an instance's
lock, the library's attempt to take it is refused, and the refusal carries who
holds it as a value the program can read: the holder line the command wrote,
which names the command.

**R12. Commands are refused in turn.** While a program holds an instance's lock
through the library, a niwa command that takes that lock treats it as it treats
a lock another niwa command holds, and names the program as the holder. The
program supplies the name it is shown under; the library records it with the
process id.

**R13. Release.** The lock is released when the program releases it and when
the program's process ends, whichever comes first.

**R14. No pretended lock.** Where the lock can't be taken because the platform
doesn't support it, the library's answer says so. It never reports a lock as
held by the caller when no lock was taken.

### Functional: caller standing

**R15. The library places its caller itself.** The library answers the standing
of the process it runs in, worked out the way niwa's commands work it out and
from the same sources: the process's own environment, its ancestors, its
terminal and the account it runs as. The answer is one of four standings, here
from widest to narrowest: a person; an agent session niwa can identify; an
agent session niwa can't identify; unknown. The last two may act on nothing a
caller check guards.

**R16. A caller's claim only narrows.** Where a library call accepts a standing
from its caller, the standing the library uses is the narrower of that value
and the one it worked out. No argument, option or exported variable makes the
library use a wider standing than the one it worked out, and none replaces a
source R15 reads.

**R17. No test hook in the library.** No exported name in the library, and no
build tag a caller can set, changes which sources the library reads to place
its caller or what it concludes from them.

### Functional: what a caller supplies

**R18. Nothing taken from the process without being asked.** The library
writes nothing to the standard output or standard error of the program it runs
in and never ends the process. Where a library call needs something a niwa
command takes from its own process, such as a stream to write to or the path
of a niwa binary, the caller passes it as an explicit argument or the call
doesn't exist in the first export. The exception is R15, where reading the
process is the point.

### Functional: the compatibility promise and its check

**R19. The promise.** A program that compiles against the covered surface at
one niwa release compiles against it at the next, unless the release notes of
that next release declare a break. The promise is to a caller whose toolchain
is at or above the version niwa's `go.mod` names at the release it requires. A
rise in that version isn't a break under the promise, and the release notes
name it.

**R20. The outside program.** niwa's repository holds a program that uses the
library the way an outside caller does: it has its own Go module, imports only
what another module could import, and calls every answer in R3, R5, R7, R10
and R15. niwa's checks build it.

**R21. The check uses the last release's copy.** A check builds the outside
program as it stood at the last release against the code under check. An edit
to the outside program in the change under check has no effect on that build.
When the build fails, the check fails, and its output names each exported name
the old program could no longer use and says the compatibility promise is what
the change breaks.

**R22. Declaring a break.** A change is declared as breaking in a way that
stays visible after it merges: to the check on later changes, and to the
release. With the break declared, the check in R21 passes for that change and
for every later change until the next release, and reports the declared break
by name each time instead of failing on it.

**R23. Release notes carry it.** A release whose range holds a declared break
can't be tagged until its release notes name the break. The check that holds
this runs before the tag exists.

**R24. Where the checks run.** The check in R21 and the check in R29 run on
every pull request that can change their result, including one that changes
only the outside program, only a published definition, or only the checks'
own files. Both are among the checks that must have passed on the release
commit before a release is tagged.

### Functional: documentation

**R25. The promise is written down.** niwa's documentation has a page that
says:

- which packages the promise covers, and that anything else a caller can import
  may change without notice;
- what the promise is (R19), how a break is declared (R22) and where a caller
  finds declared breaks;
- the files that are published formats with a version, by name: the
  session-state file first, the session mapping and the lineage entry among
  them, with where each version's definition is published;
- that every other file niwa writes is not a published format, whatever
  schema string it carries, and may change at any release;
- what asking the removal verdict runs and takes (R6);
- how the library places its caller and that a caller's claim only narrows it
  (R15, R16), including that a program started with no terminal doesn't read
  as a person;
- that a session another program holds reads as gone (R9);
- that a program in another language uses the commands and their `--json`
  output, which stay as documented.

### Functional: published formats

**R26. The published set.** The published formats are the session-state file,
the session mapping and the lineage entry. The documentation lists the set
(R25), and a file not on the list isn't one.

**R27. Every published format has a version.** Each file niwa writes in a
published format states its version in a way a reader and the release check can
read from the file. The session mapping, which carries none today, gains one
under this requirement without making mapping files written by earlier niwa
releases unreadable, and without making a file written by this release
unreadable to the niwa release before it.

**R28. A definition per version.** For each version of each published format
niwa can write, the repository holds a definition in a form a check reads, at a
documented path. A definition says which members a file of that version may
hold, which are required, and what values the closed ones take. A definition
that shipped in a release doesn't change afterward: a change to what niwa
writes goes in a new version.

**R29. The release check.** A check has niwa write each published format with
the code niwa's commands write it with, covering every version that code can
write, and compares each file with the definition of the version the file
states. It fails:

- when a file states a version no definition is published for, naming the
  format and the unpublished version;
- when a file differs from the definition of the version it states, as an
  incompatible change to a published version, naming the format, the version
  and the member that differs;
- when a definition differs from the copy at the last release, naming the
  format and the version.

**R30. Reader before writer.** The same check fails unless the library's reader
for the format takes a file of every published version, the newest included.
So a version niwa starts writing is one its reader already takes, in the same
release at the latest.

**R31. A later version is left alone.** When the library's reader meets a file
in a published format whose version is later than any it knows, it reports
that as its own outcome, distinct from an unreadable file, and neither the
library nor a niwa command changes, moves or removes the file because of it.

### Functional: the commands

**R32. Commands unchanged.** `niwa sessions --json`, `niwa authority check`
and the verdict-only removal read print what they printed before this feature,
and exit with the same status, for the same workspace. No other command's
output, exit status or effect changes, with one exception: a command that
takes the instance lock now names an outside program when one holds it (R12).

**R33. One implementation.** Each answer in R3, R5 and R7 is computed by the
same code whether a niwa command asks or a program asks through the library.
There is no second implementation kept in step by hand.

### Non-functional

**R34. A check that didn't run says so.** Each check this feature adds (R21,
R23, R29, R30 and the tests behind R3, R5, R7, R11, R12 and R32) reports one
of three outcomes: passed, failed or did not run. When it didn't run, for
example because no earlier release holds an outside program, the last release
can't be fetched, or the platform lacks something the check needs, it prints a
line naming the check and the reason. In niwa's CI and on a release commit, did
not run counts as a failure unless the case is declared by name in a list
committed to the repository. No check is turned off by a condition in a
workflow file that leaves its job green.

**R35. The first release.** Until a release exists that holds the outside
program and the published definitions, R21 and the last part of R29 have
nothing to compare against. That case is declared under R34 by name. The
declaration stops applying, with no edit, once such a release exists: from then
on a run that finds no earlier copy fails.

**R36. What a caller builds.** Building a program against the library needs no
C compiler and no generated code. Building it doesn't compile niwa's command
package, and requiring the module adds no dependency to the caller's build that
the library's packages don't themselves import.

**R37. Nothing private.** The outside program, the definitions and the
documentation name no session id, home path or account of a real machine.

## Acceptance Criteria

Sessions, verdict and authority:

- [ ] AC1. In an empty directory outside niwa's repository, a Go module that
  requires the released niwa module with no `replace` directive builds with the
  toolchain version niwa's `go.mod` names, on Linux and on macOS. (R1)
- [ ] AC2. That program, run with no niwa binary on `PATH`, lists a workspace's
  sessions and prints the removal verdict for one instance. (R2, R3, R5)
- [ ] AC3. On a workspace holding one running and one stopped session, the
  sessions the program lists and each fact it prints for them equal those in
  `niwa sessions --json`'s output for the same workspace, compared field by
  field. (R3)
- [ ] AC4. On the same workspace, the verdict and reasons the program prints
  for an instance niwa keeps and for an instance niwa would remove equal those
  in `niwa reap --verdict-only --json`'s output for the same instances. (R5)
- [ ] AC5. The authority the program prints for the running session equals
  `niwa authority check --json`'s output for that session, field by field. (R7)
- [ ] AC6. A dispatched session's caller key doesn't occur anywhere in the
  launch record the library returns for it, checked by searching the returned
  value, serialized, for the key. (R4)
- [ ] AC7. A snapshot of the workspace directory and niwa's directory under the
  home directory (paths, sizes, modification times) is identical before and
  after the program lists sessions, reads launch records and reads a session's
  authority. (R8)
- [ ] AC8. The files changed and the programs started while the library
  answers a verdict are the same set as while `niwa reap --verdict-only --json`
  answers it for the same instance; the test records both and compares. (R6)
- [ ] AC9. A session held by another program appears in the library's listing
  with the same state `niwa sessions --json` gives it. (R9)

The lock:

- [ ] AC10. While `niwa resume` holds an instance, the outside program's
  attempt to take that instance's lock is refused, and the holder value it gets
  back contains `niwa resume`. (R10, R11)
- [ ] AC11. While the outside program holds an instance's lock under the name
  `outside-program`, a niwa command that takes that lock doesn't proceed, and
  its message contains `outside-program`. (R12)
- [ ] AC12. After the outside program releases the lock, and separately after
  its process is killed while holding it, the same niwa command proceeds. (R13)
- [ ] AC13. The library's lock call has no parameter that names a lock file, a
  lock directory or a home directory. (R10)
- [ ] AC14. A test that makes the lock unavailable gets an answer from the
  library that states the lock isn't supported, and not a held lock. (R14)

Standing:

- [ ] AC15. Run from inside an agent session niwa dispatched, the outside
  program passes "the caller is a person" to the library and asks the caller's
  standing: the answer is that session's standing, naming that session, and
  not a person's. (R15, R16)
- [ ] AC16. Run by a person at a terminal, the program passes an agent's
  standing and gets the agent's standing back, not a person's. (R16)
- [ ] AC17. Run with no terminal and no agent above it, the program gets
  unknown, with and without a passed-in claim of a person. (R15, R16)
- [ ] AC18. The outside program built with the `niwa_functional` build tag niwa's
  functional tests use, and with every environment variable niwa's tests use to steer
  caller placement set, gets the same answer in AC15 as without them. (R17)
- [ ] AC19. A test over the library's exported names fails when a package of
  the covered surface exports a variable, or a function whose parameters supply
  an environment reader, a process id, a home directory or a terminal reading,
  that R15's placement uses. (R16, R17)

What a caller supplies:

- [ ] AC20. The outside program's standard output and standard error hold only
  what the program itself wrote, across every call in AC2 through AC17,
  including calls that fail. (R18)
- [ ] AC21. A test over the library's source fails when a package of the
  library reads the path of the running executable, or reads the environment
  variable niwa uses for its own binary's path. (R2, R18)

The compatibility check:

- [ ] AC22. A pull request that renames one exported function the outside
  program uses, and edits the outside program to match, fails a check whose
  output contains the function's old qualified name and the words
  "compatibility promise". (R20, R21)
- [ ] AC23. The same pull request with the change declared as breaking passes
  that check, and the check's output lists the declared break. (R22)
- [ ] AC24. A later pull request that changes nothing in the library, opened
  after the declared break merged and before the next release, passes the check.
  (R22)
- [ ] AC25. A release whose range holds that declared break and whose notes
  don't name it is refused before the tag is created; with the break named in
  the notes it goes ahead. (R23)
- [ ] AC26. A pull request that changes only the outside program, one that
  changes only a published definition, and one that changes only a check's own
  files each run the checks in R21 and R29. (R24)
- [ ] AC27. The list of checks a release requires on its commit includes the
  compatibility check and the format check, and niwa's existing test that every
  required check is a real job that can run passes. (R24)

Published formats:

- [ ] AC28. Each of the session-state file, the session mapping and the lineage
  entry, as written by this release, states a version, and the repository holds
  a definition for every version of each that this release can write. (R26,
  R27, R28)
- [ ] AC29. A session mapping written by the last release before this feature
  is read by this release, and a mapping written by this release is read by
  that earlier release. (R27)
- [ ] AC30. A change that makes niwa write the session-state file with a field
  changed and a version number no definition is published for fails the format
  check, and the output names the session-state format and the unpublished
  version. (R29)
- [ ] AC31. The same change with the old version number kept fails the format
  check as an incompatible change, naming the format, the version and the
  field. (R29)
- [ ] AC32. The same change with the old version number kept, and the old
  version's definition edited to match, fails the format check, naming the
  definition as changed since the last release. (R28, R29)
- [ ] AC33. With a new version number, that version's definition published,
  and the library's reader taking a file of that version, the check passes.
  With the definition published and the reader not taking the new version, it
  fails. (R29, R30)
- [ ] AC34. The format check exercises every version the writer can produce:
  removing the fixture that makes niwa write the newer session-state version
  makes the check fail, not pass. (R29)
- [ ] AC35. Given a session-state file whose version is one higher than the
  newest published, the library's reader returns the later-version outcome, and
  the file's bytes and path are unchanged after the read and after a niwa
  command that writes session state runs for that session. (R31)

Commands:

- [ ] AC36. On a workspace holding a running and a stopped session,
  `niwa sessions --json`, `niwa authority check --json` and
  `niwa reap --verdict-only --json` from a build with this feature print output
  equal to that of the last release before it, and exit with the same status,
  once values that differ between two runs of one build (times, process ids,
  temporary paths) are replaced by placeholders. (R32)
- [ ] AC37. niwa's existing test suites pass with no change to an expected
  command output, other than a lock-holder message that names an outside
  program. (R32)
- [ ] AC38. A test fails when `internal/cli` holds its own computation of the
  session listing, the verdict or the authority answer instead of calling the
  library: changing the library's answer for one fixture changes the command's
  output for that fixture. (R33)

Documentation:

- [ ] AC39. A page under `docs/guides/` contains every item R25 lists, and
  names the session-state file, the session mapping and the lineage entry as
  published formats with the path of each one's definitions. (R25, R26)
- [ ] AC40. A test compares the packages that page lists as covered with the
  packages the compatibility check covers, and the formats it lists with the
  formats the format check covers, and fails when either pair differs. (R25)

Checks that don't run:

- [ ] AC41. Each check and test this feature adds, run where it can't run,
  prints a line with its name, the words "did not run" and a reason, and in CI
  exits non-zero unless the case is in the committed list of declared cases.
  (R34)
- [ ] AC42. Run with the last release unreachable, the compatibility check
  reports did not run and fails in CI; it doesn't report a pass. (R34)
- [ ] AC43. Before any release holds the outside program, the compatibility
  check reports did not run, names the first-release case, and passes because
  the case is declared. With a release that holds the program reachable, the
  same declared case no longer applies: a run that finds no earlier copy fails.
  (R35)
- [ ] AC44. No workflow step or job that runs a check this feature adds has a
  condition under which it is skipped while its job reports success. (R34)

The build:

- [ ] AC45. The outside program builds with `CGO_ENABLED=0`, and the list of
  packages its build compiles holds neither niwa's command package nor a
  module the library's own packages don't import. (R36)
- [ ] AC46. A search of the outside program, the definitions and the new
  documentation page finds no absolute home path and no session id taken from
  a real machine. (R37)

## Out of Scope

- **Telling a held session from a gone one.** What the first export reads is
  correct for niwa's own sessions. A session another program holds reads as
  gone through the library and through the commands alike; a later feature
  owns the difference.
- **Registering a session from a host program.** The first export reads and
  locks. It doesn't let a caller create niwa's records.
- **Launching, resuming or retasking through the library.** Those flows stay
  in niwa's command files, except for whatever code R33 needs moved out of
  them. Because none of them is in the library, no call in the first export
  needs the path of a niwa binary.
- **A promise to programs in other languages.** They use the commands and
  their `--json` output, which stay as documented.
- **A promise about older toolchains.** The promise is to a caller at or above
  the Go version niwa's `go.mod` names.
- **The resume table, workspace configuration and user settings** as
  importable surfaces.
- **Anything across machines.** The library answers for the machine it runs
  on.
- **Publishing more files.** The launch record, the authority record, the
  instance's own state file and every other file niwa writes stay internal.
  The library returns launch records and authority as Go values under the
  promise; the files behind them may change.
- **What niwa accepts from other writers.** A definition covers what niwa
  writes. The rules for a program that appends to the session-state file stay
  as the existing guide states them.
- **A new way for a program with no terminal to count as a person.** Such a
  program reads as unknown (R15), as it does when it runs a niwa command.
- **Behavior.** The compatibility check catches a change that stops the
  outside program compiling. A function that keeps its signature and changes
  what it returns is caught only where the tests behind R3, R5 and R7 see it.
- **Closing gaps in existing checks.** R34 binds the checks this feature adds,
  not the unit-test skips and conditional steps niwa's CI already has.

## Known Limitations

- **The library runs in the caller's process.** R16 and R17 hold at the
  library's exported surface. They aren't a boundary against the host program
  itself, which runs as the same user and can read the same files niwa does.
  niwa's commands have the same limit today.
- **A program with no terminal is unknown.** A program a person starts from a
  desktop, with no controlling terminal, doesn't get a person's standing. It
  can still list, read and lock, none of which checks standing.
- **The verdict isn't a pure read.** It runs other programs, may reach the
  network, and takes the instance lock while it reads, exactly as the command
  does. A caller that wants a bound on its time has to impose one from
  outside.
- **The outside program is the measure.** The compatibility check sees an
  exported name only if the outside program uses it. R20 names the answers it
  must call; a covered name it doesn't use can change without the check
  failing.
- **Reader and writer may ship together.** R30 holds the order inside one
  release. A machine running two niwa releases at once, one older than the
  reader, is protected only by upgrading in the order the release notes give,
  as today.
- **The home directory is the library's reading.** A program started with a
  different `HOME` than niwa's commands see may resolve a different lock file
  than they do. The design picks one source for both; until every command uses
  it the documentation says which it is.

## Decisions and Trade-offs

**The library gives the commands' answers, so code moves.** The packages that
already take plain values (records, the removal rule, authority's rules, the
lock primitive) don't by themselves give the answers this PRD requires: the
session listing, the verdict read and the authority check are assembled in
niwa's command files. The alternative was to export those packages as they are
and let a caller assemble the answers, which would have every caller copy the
assembly and drift from the commands, the problem this feature exists to end.
R33 makes one implementation a requirement instead.

**Three published formats, and no more.** The session-state file, the session
mapping and the lineage entry are published; the launch record and the
authority record are not, though guides describe them. The alternative was to
publish every file a guide mentions. A caller reaches launch records and
authority through the library as Go values, which the compatibility promise
covers, so publishing their files would add two more frozen formats and buy
no caller anything.

**A released definition is frozen.** A definition that shipped doesn't change;
any change to what niwa writes takes a new version. The alternative, letting a
version grow by optional members, is how the launch record broke an older
strict reader. Freezing costs a version number per change and makes "is this
compatible" a question nobody has to judge.

**The check proves the reader in the same release, not an earlier one.** The
alternative was to require the reader in a release before the writer, as niwa
did once by hand. That protects a machine running two niwa releases, and it
would make every format change take two releases by rule. The brief's
acceptance case passes within one change, so the check holds that order and
the release notes keep carrying the upgrade order when two releases share a
machine.

**A rise in the Go version isn't a break.** niwa follows Go's patch releases
closely, and treating each rise as a declared break would bury the real ones.
The promise is stated relative to the version `go.mod` names, and the release
notes name a rise.

**Both checks run on pull requests and on the release commit.** A check only
at release time would fail the person cutting the release instead of the
contributor who made the change. A check only on pull requests would let a
release go out on a commit where it never ran.

**The first-release case is declared, not special-cased.** With no earlier
release to compare against, the compatibility check can't run. It reports did
not run under a declared case that expires by itself, which keeps "did not
run never counts as a pass" true from the first day.

**Launch records lose the caller key.** A launch record on disk holds the
session's caller key inside the settings it stores. Returning it through the
library would hand any caller every session's key, which R16 exists to
prevent. `niwa sessions --json` doesn't print it, so R3 loses nothing.

**No new lift for a program without a terminal.** A caller's claim only
narrows, so a host program with no terminal can't say it is a person. Adding
a route for it is a change to who may act, which belongs to a later feature;
the first export checks standing on nothing it does.
