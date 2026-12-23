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
mode a person had set. The launch record had the same kind of break when a
field was added without a new version and an older strict reader refused every
record that carried it. Both were handled by hand, in release notes. No check
compares what niwa writes with what niwa said it writes, the definitions are
prose tables in guides, and one of the files a reader needs, the session
mapping, carries no version at all.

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

Four terms are used throughout.

- **The library** is the set of niwa packages a program in another Go module
  can import once this feature ships.
- **The covered surface** is the part of the library the compatibility promise
  applies to. Which packages it is, what they are called, and whether the
  promise attaches to the whole module or to a named set of packages are
  decisions for the design; the requirements hold whichever is chosen.
- **A published format** is a file niwa writes that a program outside niwa may
  read, with a version and a definition niwa commits to. There are three (R27).
- **The last release** is the newest niwa release the commit under check
  descends from.

### Functional: what the library answers

**R1. Importable from another module.** A program in its own Go module, in a
directory outside niwa's repository, requires a released niwa version with no
`replace` directive and builds against the library using a Go toolchain at the
version niwa's `go.mod` names, for every operating system and architecture
niwa publishes a binary for.

**R2. No niwa binary.** No call in the library runs or looks for a niwa
binary. The library never treats the path of the program it runs in as niwa's.

**R3. Sessions.** Given a workspace, the library lists its sessions. The
library can write that listing as the JSON document `niwa sessions --json`
prints, and for the same workspace on the same machine the two documents are
equal.

**R4. Launch records.** Given a workspace, the library returns one launch
record for each dispatch the workspace holds a launch record for, with the
dispatch's id, the instance it launched in, the agent it launched and the
session it belongs to.

**R5. Launch records carry no caller key.** A launch record the library returns
doesn't expose the secret a dispatched session uses to identify itself to niwa
(its caller key), in any field.

**R6. Removal verdict.** Given an instance, the library answers the removal
verdict niwa's verdict-only removal read (`niwa reap --verdict-only --json`)
gives for that instance on the same machine. The library can write its answer
as the JSON document that command prints, and the two documents are equal.

**R7. What the verdict does.** Asking the verdict through the library does what
the command's verdict-only read does and nothing more. That includes the
programs the read runs (git and the others it uses today, and the commands the
workspace's own configuration names for the read) and any lock it takes while
it reads. The documentation lists them (R28).

**R8. A session's authority.** Given a workspace and a session id, the library
answers the authority that session holds. The library can write its answer as
the JSON document `niwa authority check --json` prints for that session, and
the two documents are equal.

**R9. Absent and unreadable things.** Where the matching command refuses its
input or reports something as absent or unread, the library gives the same
outcome with the same reason, as an error value or as part of its answer: a
directory that isn't a workspace, an instance or session id the workspace
doesn't hold, a record that can't be parsed. A workspace with no sessions
gives an empty listing and no error. No library call panics on a file's
contents.

**R10. Reads write nothing.** Listing sessions, reading launch records and
reading a session's authority create, change and remove no file in the
workspace or under the account's home directory.

**R11. Held sessions read as gone.** A session another program holds reads
through the library exactly as it reads through the commands today: with the
state the commands give a session whose agent process has exited. This feature
doesn't change that through either route.

**R12. Records from a later niwa.** A program built against one niwa release
may meet a workspace a later niwa release wrote. Where the library can tell
that a record it needs was written in a form later than it knows, its answer
is an error that says so and names the record; it doesn't answer from the
parts it could read. The documentation states the rule a caller follows (R28).

### Functional: the instance lock

**R13. The same lock.** The library takes the lock niwa's commands take on an
instance: the same file, which the library and the commands resolve the same
way given the same account and environment. A caller names the instance and
can't direct the library to a different lock file.

**R14. Refused, naming the holder.** When a niwa command holds an instance's
lock, the library's attempt to take it is refused, and the refusal carries who
holds it as a value the program can read: the holder line the command wrote,
which names the command and its process id.

**R15. Commands and other programs are refused in turn.** While a program
holds an instance's lock through the library, a niwa command that takes that
lock treats it as it treats a lock another niwa command holds, and names the
program as the holder. A second program's attempt through the library is
refused the same way. The holding program supplies the name it is shown under;
the library records it with the program's process id.

**R16. Release.** The lock is released when the program releases it and when
the program's process ends, whichever comes first.

**R17. No pretended lock.** The lock call has four distinct outcomes: taken;
held by another, with the holder; not supported on this platform; and failed,
with the error. It never reports a lock as taken when none was.

**R18. The verdict while holding the lock.** A program that holds an
instance's lock can ask the verdict for that instance by passing the lock it
holds, and the verdict read then uses that lock and takes none. Asked without
it, the verdict read behaves as the command does when another holder has the
lock.

### Functional: caller standing

**R19. The library places its caller itself.** The library has a call that
answers the standing of the process it runs in, worked out the way niwa's
commands work it out and from the same sources: the process's own environment,
its ancestors, its terminal and the account it runs as. The answer is one of
four standings: a person; an agent session niwa can identify, named; an agent
session niwa can't identify; unknown.

**R20. A caller's claim only narrows.** The standing call accepts an optional
claim from its caller. A claim names a kind only (person, agent or unknown),
never a session. The kinds are ordered person, then agent, then unknown, from
widest to narrowest, and the call answers as follows:

- with no claim, or a claim no narrower than what the library worked out, the
  answer is what the library worked out;
- with a claim of agent where the library worked out a person, the answer is
  an agent session niwa can't identify;
- with a claim of unknown, the answer is unknown.

No argument, option or exported variable makes the library use a wider
standing than the one it worked out, and none replaces a source R19 reads. Any
later library call that checks standing uses this call's rule.

**R21. No test hook in the library.** The standing call takes the workspace
and the optional claim and nothing else. The covered surface exports no
package-level variable other than error values. No build tag a caller can set
changes which sources the library reads to place its caller or what it
concludes from them.

### Functional: what a caller supplies

**R22. Nothing taken from the process without being asked.** The library
writes nothing to the standard output or standard error of the program it runs
in and never ends the process. Where a library call needs something a niwa
command takes from its own process, such as a stream to write to or the path
of a niwa binary, the caller passes it as an explicit argument or the call
doesn't exist in the first export. The exceptions are R13 and R19, where
reading the account and the process is the point.

### Functional: the compatibility promise and its check

**R23. The promise.** A program that compiles against the covered surface at
one niwa release compiles against it at the next, unless the release notes of
that next release declare a break. The promise is to a caller whose toolchain
is at or above the version niwa's `go.mod` names at the release it requires. A
rise in that version isn't a break under the promise, and the release notes
name the new version.

**R24. The outside program.** niwa's repository holds a program that uses the
library the way an outside caller does: it has its own Go module, imports
nothing another module couldn't import, and calls every answer in R3, R4, R6,
R8, R13 and R19. niwa's checks build it.

**R25. The compatibility check.** A check compares the code under check with
the last release in two ways, and fails when either finds a break that isn't
declared (R26):

- it builds the outside program as it stood at the last release against the
  code under check, so an edit to the outside program in the change under
  check has no effect on that build;
- it compares every exported name of the covered surface at the last release
  with the code under check, and treats a name that is gone, or whose type no
  longer accepts what it accepted, as a break.

When it fails, its output names each exported name that broke, by package and
name, and says the compatibility promise is what the change breaks.

**R26. Declaring a break.** A break is declared by naming the exported names
it breaks, in a way that stays visible after the change merges: to the check
on later changes, and to the release. A declaration covers the names it lists
and no others: the check passes for a declared name and still fails for any
other break, in the same change or a later one. The check's output lists the
declared breaks it passed over. A declaration stops applying once a release
holds the change it was made for.

**R27. Release notes carry it.** A release whose range holds a declared break
can't be tagged until its release notes list each declared name, written as
declared, under a heading for breaking changes. The same holds for a rise in
the Go version `go.mod` names: the notes state the new version. The check that
holds both runs before the tag exists.

### Functional: documentation

**R28. The promise is written down.** niwa's documentation has a page that
says:

1. which packages the promise covers, and that anything else a caller can
   import may change without notice;
2. what the promise is (R23), how a break is declared (R26) and where a caller
   finds declared breaks;
3. the three files that are published formats with a version, by name (the
   session-state file, the session mapping and the lineage entry), with the
   path of each one's definitions;
4. that every other file niwa writes is not a published format, whatever
   schema string it carries, and may change at any release;
5. what asking the removal verdict runs and takes (R7);
6. how the library places its caller and that a caller's claim only narrows it
   (R19, R20), including that a program started with no terminal doesn't read
   as a person;
7. that a session another program holds reads as gone (R11);
8. that a program should be built against a niwa release no older than the
   niwa that writes the workspace it reads, and what the library answers
   otherwise (R12);
9. that a program in another language uses the commands and their `--json`
   output, which stay as documented.

### Functional: published formats

**R29. The published set.** The published formats are exactly three: the
session-state file, the session mapping and the lineage entry. A file not on
that list isn't one.

**R30. Every published format has a version.** Each file niwa writes in a
published format states its version in a way a reader and the release check can
read from the file. The session mapping, which carries none today, gains one
under this requirement without making mapping files written by earlier niwa
releases unreadable, and without making a file written by this release
unreadable to the niwa release before it.

**R31. A definition per version.** For each version of each published format,
the repository holds a definition in a form a check reads, at a documented
path. A definition says which members a file of that version may hold, which
are required, and what values the closed ones take. Each definition is marked
as a version niwa writes or as one niwa only reads. A definition that shipped
in a release doesn't change afterward, apart from that mark: a change to what
niwa writes goes in a new version.

**R32. The library reads published formats.** For each published format the
library has a reader that takes a file and gives one of three outcomes: the
file's contents, with every member its version's definition lists available to
the caller; a later version than the reader knows, with the version the file
states; or unreadable, with the reason.

**R33. The format check.** A check has niwa write each published format with
the code niwa's commands write it with, and compares each file with the
definition of the version the file states. It fails:

- when a file states a version no definition is published for, naming the
  format and the unpublished version;
- when a file differs from the definition of the version it states, as an
  incompatible change to a published version, naming the format, the version
  and the member that differs;
- when a definition differs from the copy at the last release in anything but
  its written-or-read mark, naming the format and the version;
- when a definition is marked as written and the check produced no file of
  that version, or the check produced a file of a version marked as only read.

**R34. Reader before writer.** The format check also fails unless the library's
reader (R32) gives the contents outcome for a file of every version a
definition is published for, the newest and the oldest included. So a version
niwa starts writing is one its reader already takes, in the same release at
the latest, and a reader doesn't drop a version a definition still stands for.

**R35. A later version is left alone.** When niwa meets a file in a published
format whose version is later than any it knows, neither the library nor a
niwa command changes, moves or removes the file. A niwa command that would
have written the file refuses that write with a message naming the format and
the later version.

### Functional: the commands

**R36. Commands unchanged.** `niwa sessions --json`, `niwa authority check`
and the verdict-only removal read print what they printed before this feature,
and exit with the same status, for the same workspace. No other command's
output, exit status or effect changes, with three exceptions, each required
above: a command that takes the instance lock names an outside program when
one holds it (R15); the session mapping file states a version (R30); and a
command that meets a later-version file in a published format leaves it alone
and says so (R35), where today that holds for the session-state file only.

**R37. One implementation.** Each answer in R3, R6 and R8 is computed by the
same code whether a niwa command asks or a program asks through the library.
There is no second implementation kept in step by hand.

### Non-functional

**R38. Where the checks run.** The compatibility check (R25) and the format
check (R33, R34) run on every pull request that can change their result,
including one that changes only the outside program, only a published
definition, or only the checks' own files. Both are among the checks that must
have passed on the release commit before a release is tagged.

**R39. A check that didn't run says so.** Each check and test this feature adds
reports one of three outcomes: passed, failed or did not run. The conditions
under which one may not run are these and no others: no earlier release holds
the outside program or the definitions (R40); the last release can't be
fetched; a program the check needs (git, the Go toolchain) is missing; no
pseudo-terminal can be opened for a standing test; the platform has no
instance lock. When one applies, the check prints a line with its name, the
words "did not run" and the condition. In niwa's CI and on a release commit,
did not run counts as a failure unless the case is declared by name in a list
committed to the repository. No check is turned off by a condition in a
workflow file that leaves its job green.

**R40. The first release.** Until a release exists that holds the outside
program and the published definitions, the compatibility check and the
last-release comparison in the format check have nothing to compare against.
That case is declared under R39 by name. The declaration stops applying, with
no edit, once the commit under check descends from such a release: from then
on a run that finds no earlier copy fails.

**R41. What a caller builds.** Building a program against the library needs no
C compiler and no generated code. Building it doesn't compile niwa's command
package, and compiles no module the library's own packages don't import.

**R42. Nothing private.** The outside program, the definitions and the
documentation page hold no home path of a real machine, no user name, and no
session id other than the fixed ids of the test fixtures.

## Acceptance Criteria

"The fixture workspace" below is a workspace holding one running and one
stopped dispatched session, each in its own instance, one of which niwa keeps
and one of which niwa would remove, with a command configured for the
verdict-only read to run. "Equal documents" means equal as JSON once values
that differ between two runs of one build (times, process ids, temporary
paths) are replaced by placeholders.

Sessions, verdict and authority:

- [ ] AC1. A Go module in an empty directory outside niwa's repository builds
  the outside program against the library with the toolchain version niwa's
  `go.mod` names, for each of `linux/amd64`, `linux/arm64`, `darwin/amd64` and
  `darwin/arm64`. Before the first release that holds the library, niwa's
  checks do this against the checkout through a Go workspace file kept outside
  the program's module; from that release on, the module requires the release
  by version with no `replace` directive. (R1)
- [ ] AC2. The outside program runs every call in R3, R4, R6, R8, R13 and R19
  to completion against the fixture workspace with no niwa binary on `PATH`.
  (R2)
- [ ] AC3. The sessions document the library writes for the fixture workspace
  and `niwa sessions --json`'s output for it are equal documents. (R3)
- [ ] AC4. The library returns exactly one launch record per dispatch in the
  fixture workspace, and each record's dispatch id, instance, agent and session
  equal those the fixture was dispatched with. (R4)
- [ ] AC5. A walk over every string and byte value in each returned launch
  record, and over the record written as JSON, finds neither session's caller
  key. (R5)
- [ ] AC6. For the instance niwa keeps and for the instance niwa would remove,
  the verdict document the library writes and `niwa reap --verdict-only
  --json`'s output for that instance are equal documents. (R6)
- [ ] AC7. With the programs on `PATH` replaced by recording wrappers, the
  programs started (with their arguments) and the files created, changed or
  removed under the workspace and the home directory while the library answers
  a verdict equal those recorded while `niwa reap --verdict-only --json`
  answers it for the same instance. The record shows the configured command
  ran in both. (R7)
- [ ] AC8. For the running session and for the stopped one, the authority
  document the library writes and `niwa authority check --json`'s output for
  that session are equal documents. (R8)
- [ ] AC9. Each of these gives the same reason through the library as through
  the matching command, and none panics: a directory that isn't a workspace; a
  session id the workspace doesn't hold, for authority; an instance the
  workspace doesn't hold, for the verdict; a session mapping file holding text
  that isn't JSON, which both report as unread. A workspace with no sessions
  gives an empty listing and a nil error. (R9)
- [ ] AC10. A listing of every path under the fixture workspace and the test's
  home directory, with size, modification time and content hash, is identical
  before and after the program lists sessions, reads launch records and reads
  both sessions' authority. (R10)
- [ ] AC11. A session held by another program has, in the library's sessions
  document, the same state value as the fixture's session whose agent process
  has exited, and the document equals the command's. (R11)
- [ ] AC12. Given a launch record whose schema version is one higher than this
  release writes, reading launch records returns an error that names the
  record and says it is from a later niwa, and returns no record for it. (R12)

The lock:

- [ ] AC13. While `niwa resume` holds an instance, the outside program's
  attempt to take that instance's lock gives the held-by-another outcome, and
  the holder value contains `niwa resume` and that command's process id. (R13,
  R14)
- [ ] AC14. While the outside program holds an instance's lock under the name
  `outside-program`, a niwa command that takes that lock doesn't proceed, and
  its message contains `outside-program` and the program's process id. A second
  copy of the program gets the held-by-another outcome with the same holder.
  (R15)
- [ ] AC15. After the outside program releases the lock, and separately after
  its process is killed while holding it, the same niwa command proceeds. (R16)
- [ ] AC16. The library's lock call has no parameter of any type that names a
  lock file, a lock directory or a home directory: its inputs are the instance
  and the holder's name. (R13)
- [ ] AC17. A test of the lock implementation niwa builds for a platform with
  no instance lock gets the not-supported outcome. A test that makes the lock
  directory unwritable gets the failed outcome with an error. Neither gets
  taken. (R17)
- [ ] AC18. While the outside program holds an instance's lock, asking the
  verdict for that instance with the lock passed gives the same verdict
  document as AC6. Asking without it gives what `niwa reap --verdict-only
  --json` prints for an instance whose lock another holder has. (R18)

Standing:

- [ ] AC19. Run with a controlling terminal (a pseudo-terminal in the test),
  no agent above it and no claim, the outside program gets a person. (R19)
- [ ] AC20. Run from inside an agent session niwa dispatched, with a claim of
  person, the program gets that session's standing, naming that session, and
  not a person's. With no claim it gets the same answer. (R19, R20)
- [ ] AC21. Run with an agent's environment variable set and no caller key,
  the program gets an agent session niwa can't identify, with and without a
  claim of person. (R19, R20)
- [ ] AC22. Run with a controlling terminal and a claim of agent, the program
  gets an agent session niwa can't identify. With a claim of unknown, it gets
  unknown. (R20)
- [ ] AC23. Run with no terminal and no agent above it, the program gets
  unknown, with and without a claim of person. (R19, R20)
- [ ] AC24. The outside program built with the `niwa_functional` build tag
  niwa's functional tests use, and run with every environment variable niwa's
  tests use to steer caller placement set, gets the same answers in AC20 and
  AC23 as without them. (R21)
- [ ] AC25. A test over the covered surface's exported names fails when the
  standing call has a parameter other than the workspace and the claim, and
  fails when any covered package exports a package-level variable whose type
  isn't `error`. (R20, R21)

What a caller supplies:

- [ ] AC26. The outside program's standard output and standard error hold only
  what the program itself wrote, across every call in AC2 through AC23,
  including the calls that return errors, and the program's exit status is the
  one its own `main` returns. (R22)
- [ ] AC27. A test over the library's source fails when a package of the
  library refers to the process's standard output or standard error, calls a
  function that ends the process, reads the path of the running executable, or
  reads the environment variable niwa uses for its own binary's path. (R2, R22)

The compatibility check:

- [ ] AC28. The outside program's directory holds its own `go.mod`, none of
  its imports contains `/internal/`, and a test fails when the program doesn't
  call one of the six answers R24 lists. (R24)
- [ ] AC29. A pull request that renames one exported function the outside
  program uses, and edits the outside program to match, fails the
  compatibility check, whose output contains the function's old package and
  name and the words "compatibility promise". (R25)
- [ ] AC30. A pull request that removes an exported function the outside
  program doesn't use, and one that adds a parameter to such a function, each
  fail the check, naming the function. (R25)
- [ ] AC31. The pull request in AC29 with the renamed function declared as
  breaking passes the check, and the check's output lists the declared name.
  (R26)
- [ ] AC32. After that declared break merges and before the next release, a
  pull request that changes nothing in the library passes the check, and a pull
  request that renames a second exported function without declaring it fails,
  naming the second function. (R26)
- [ ] AC33. Once a release holds the declared break, a pull request that
  breaks the same name again, as it now stands, fails the check: the earlier
  declaration no longer covers it. (R26)
- [ ] AC34. A release whose range holds that declared break and whose notes
  don't list the declared name under a breaking-changes heading is refused
  before the tag is created; with the name listed it goes ahead. (R27)
- [ ] AC35. A release whose range raises the Go version in `go.mod`, and whose
  notes don't state the new version, is refused before the tag is created;
  with the version stated it goes ahead, and the compatibility check doesn't
  count the rise as a break. (R23, R27)

Published formats:

- [ ] AC36. Each of the session-state file, the session mapping and the lineage
  entry, as written by this release, states a version, and the repository holds
  a definition for every version of each that this release writes or reads.
  (R29, R30, R31)
- [ ] AC37. A session mapping written by the last release before this feature
  is read by this release, and a mapping written by this release is read by
  that earlier release, with every field the earlier release knew intact. (R30)
- [ ] AC38. For each of the three formats, the library's reader gives the
  contents outcome for a file niwa wrote, the later-version outcome with the
  stated version for a file one version higher than the newest published, and
  the unreadable outcome with a reason for a file holding text that isn't JSON.
  (R32)
- [ ] AC39. A change that makes niwa write the session-state file with a field
  changed and a version number no definition is published for fails the format
  check, and the output names the session-state format and the unpublished
  version. The same holds for the session mapping and for the lineage entry.
  (R33)
- [ ] AC40. The same change with the old version number kept fails the format
  check as an incompatible change, naming the format, the version and the
  field, for each of the three formats. (R33)
- [ ] AC41. The same change with the old version number kept, and the old
  version's definition edited to match, fails the format check, naming the
  definition as changed since the last release. (R31, R33)
- [ ] AC42. With a new version number, that version's definition published and
  marked as written, and the library's reader giving the contents outcome for
  a file of that version, the check passes. With the definition published and
  the reader giving any other outcome for the new version, it fails. (R33, R34)
- [ ] AC43. The check fails when a definition is marked as written and no file
  of that version was produced: removing the case that makes niwa write the
  newer session-state version makes the check fail, not pass. It also fails
  when niwa produces a file of a version marked as only read. (R33)
- [ ] AC44. A change that makes the library's reader stop giving the contents
  outcome for the oldest published session-state version fails the format
  check, naming the format and that version. (R34)
- [ ] AC45. For each of the three formats, given a file whose version is one
  higher than the newest published: the file's bytes and path are unchanged
  after the library reads it and after a niwa command that writes that file
  runs, and that command's message names the format and the later version.
  (R35)

Commands:

- [ ] AC46. On the fixture workspace, `niwa sessions --json`, `niwa authority
  check --json` and `niwa reap --verdict-only --json` from a build with this
  feature print documents equal to those of the last release before it, and
  exit with the same status. (R36)
- [ ] AC47. niwa's existing test suites pass with no change to an expected
  command output or effect other than the three exceptions R36 lists. (R36)
- [ ] AC48. For each of the sessions listing, the verdict and the authority
  answer, a test substitutes the library's function for that answer with one
  returning a marker value, through a seam that exists only in niwa's internal
  packages, runs the matching command, and finds the marker in the command's
  output. (R37)

Documentation:

- [ ] AC49. A page under `docs/guides/` holds a statement for each of the nine
  numbered items in R28, and names the session-state file, the session mapping
  and the lineage entry as the published formats with the path of each one's
  definitions. (R28, R29)
- [ ] AC50. A test compares the packages that page lists as covered with the
  packages the compatibility check covers, and the formats and definition
  paths it lists with those the format check reads, and fails when either pair
  differs. (R28)

Where the checks run, and checks that don't:

- [ ] AC51. A pull request that changes only the outside program, one that
  changes only a published definition, and one that changes only a check's own
  files each run the compatibility check and the format check. (R38)
- [ ] AC52. The list of checks a release requires on its commit includes the
  compatibility check and the format check, and niwa's existing test that every
  required check is a real job that can run passes. (R38)
- [ ] AC53. For each condition R39 lists, a test brings the condition about
  for a check it applies to and finds a printed line with the check's name,
  the words "did not run" and the condition; with CI's environment set and the
  case not declared, the check exits non-zero. (R39)
- [ ] AC54. Run with the last release unreachable, the compatibility check
  reports did not run and fails in CI; it doesn't report a pass. (R39)
- [ ] AC55. On a commit that descends from no release holding the outside
  program, the compatibility check and the format check's last-release
  comparison report did not run, name the first-release case, and pass because
  the case is declared. On a commit that descends from such a release, a run
  made unable to find the earlier copy fails, with the declaration unchanged.
  (R40)
- [ ] AC56. A test over the workflow files fails when a step or job that runs
  a check this feature adds carries a condition. (R39)

The build:

- [ ] AC57. The outside program builds with `CGO_ENABLED=0`. The packages its
  build compiles include neither niwa's command package nor a package of a
  module that no library package imports. (R41)
- [ ] AC58. A search of the outside program, the definitions and the
  documentation page finds no path under `/Users/` or `/home/`, and every
  session id it finds is in the fixtures' fixed list of ids. (R42)

## Out of Scope

- **Telling a held session from a gone one.** What the first export reads is
  correct for niwa's own sessions. A session another program holds reads as
  gone through the library and through the commands alike; a later feature
  owns the difference.
- **Registering a session from a host program.** The first export reads and
  locks. It doesn't let a caller create niwa's records.
- **Launching, resuming or retasking through the library.** Those flows stay
  in niwa's command files, except for whatever code R37 needs moved out of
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
  program reads as unknown (R19), as it does when it runs a niwa command.
- **Behavior.** The compatibility check catches a change to what a caller can
  compile against. A function that keeps its type and changes what it returns
  is caught only where the tests behind R3, R6 and R8 see it.
- **Closing gaps in existing checks.** R39 binds the checks this feature adds,
  not the unit-test skips and conditional steps niwa's CI already has.

## Known Limitations

- **The library runs in the caller's process.** R20 and R21 hold at the
  library's exported surface. They aren't a boundary against the host program
  itself, which runs as the same user and can read the same files niwa does.
  niwa's commands have the same limit today.
- **A program with no terminal is unknown.** A program a person starts from a
  desktop, with no controlling terminal, doesn't get a person's standing. It
  can still list, read and lock, none of which checks standing.
- **The verdict isn't a pure read.** It runs other programs, may reach the
  network, and may take the instance lock while it reads, exactly as the
  command does. A caller that wants a bound on its time has to impose one from
  outside.
- **Reader and writer may ship together.** R34 holds the order inside one
  release. A machine running two niwa releases at once, one older than the
  reader, is protected only by upgrading in the order the release notes give,
  as today.
- **A later niwa isn't always visible.** R12 holds where a record states a
  version the library can compare. A file with no version that a later niwa
  changed can be read wrongly by a program built against an earlier release,
  which is why the documentation tells a caller to build against a release no
  older than the niwa on the machine.
- **The lock follows the environment.** The library and the commands resolve
  the same lock file given the same account and environment. A program started
  with a home directory setting that differs from the one niwa's commands run
  under may resolve a different file.

## Decisions and Trade-offs

**The library gives the commands' answers, so code moves.** The packages that
already take plain values (records, the removal rule, authority's rules, the
lock primitive) don't by themselves give the answers this PRD requires: the
session listing, the verdict read and the authority check are assembled in
niwa's command files. The alternative was to export those packages as they are
and let a caller assemble the answers, which would have every caller copy the
assembly and drift from the commands, the problem this feature exists to end.
R37 makes one implementation a requirement instead.

**The library writes the commands' documents.** R3, R6 and R8 ask the library
to produce the same JSON documents the commands print, not only Go values that
carry the same facts. The alternative left "the same answer" to be judged
field by field, by whoever wrote the comparison. Equal documents is a test
anyone can run, and it is what R37 gives for free.

**Two comparisons in the compatibility check.** Building the outside program
as it stood at the last release is what stops a contributor fixing the
consumer in the same change. By itself it only sees the names that program
uses, which is less than the promise says. Comparing every exported name of
the covered surface closes that gap, and by itself it wouldn't prove an
outside module can build at all. The check does both.

**A declaration names what it breaks.** A declaration that only said "this
change is breaking" would let any later break ride through until the next
release, because the old outside program no longer builds anyway. Naming the
exported names keeps the check useful between a declared break and the
release that carries it.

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
notes state a rise.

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
library would hand any caller every session's key, which R20 exists to
prevent. `niwa sessions --json` doesn't print it, so R3 loses nothing.

**A claim is a kind, not a session.** Letting a caller claim to be a named
session would need a rule for a claim that names a different session than the
one the library found. A claim that can only say person, agent or unknown has
one order and no such case.

**No new lift for a program without a terminal.** A caller's claim only
narrows, so a host program with no terminal can't say it is a person. Adding
a route for it is a change to who may act, which belongs to a later feature;
the first export checks standing on nothing it does.
