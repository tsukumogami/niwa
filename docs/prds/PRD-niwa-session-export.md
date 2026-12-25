---
schema: prd/v1
status: Done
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
absorbed:
  - docs/briefs/BRIEF-niwa-session-export.md
---

# PRD: niwa-session-export

## Status

Done

Absorbed [BRIEF-niwa-session-export](docs/briefs/BRIEF-niwa-session-export.md); carried in Absorbed Brief.

## Absorbed Brief

The feature exists because a Go program that isn't niwa can't get what niwa's
commands know without paying for it: running the binary costs a process per
question and can't hold the instance lock, and reading niwa's files means
copying niwa's reading rules, since every package is internal, with no check
that tells the copy when it broke. niwa promises nothing about its Go code and
compares nothing it writes with what it said it writes. This document's Problem
Statement states that in full, with the two format breaks that were handled by
hand.

The outcome asked for is that a program's author requires niwa's module and,
with no niwa binary run, gets the answers the matching commands give, plus the
lock the commands take; that the library works out the caller's standing
itself, so a value passed in only narrows it; that the author upgrades niwa
without reading its diff, because a breaking change is refused unless declared
and the published file formats are checked against their definitions at every
release, reader before writer; and that a person who only uses the commands
notices nothing. That's this document's Goals.

The journeys (a tool author reading a workspace from their own program, the
same program meeting a niwa command on one instance, a program an agent runs
claiming its caller is a person, a contributor renaming an exported function,
and a contributor changing a published file format) are User Stories 1 to 5,
with the documentation a caller reads added as the sixth.

The boundary held the feature to reading and locking: the first packages a
program outside the repository can import, the promise and its check, the
published formats and their check, what a caller supplies, the caller's
standing, the documentation, and every command printing what it printed. Held
sessions, registering a session from a host program, launching or resuming
through the library, programs in other languages, the resume table,
configuration and settings, other machines and older toolchains were out. The
Requirements and Out of Scope carry that line.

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

Five terms are used throughout.

- **The library** is the set of niwa packages a program in another Go module
  can import once this feature ships.
- **The covered surface** is the part of the library the compatibility promise
  applies to. Which packages it is, what they are called, and whether the
  promise attaches to the whole module or to a named set of packages are
  decisions for the design; the requirements hold whichever is chosen. It
  always includes every call and type the answers in R3, R4, R6, R8, R13 and
  R19 are reached through, and never includes anything under niwa's `test/`
  directory.
- **An instance** is named to the library one way in every call that takes
  one (R6, R8, R13, R18): by the absolute path of the instance's root
  directory. The library finds the workspace from it. A path that isn't an
  instance's root, a directory inside an instance included, is refused before
  anything is read or locked, so the three calls can't disagree about which
  instance a caller meant.
- **A published format** is a file niwa writes that a program outside niwa may
  read, with a version and a definition niwa commits to. There are three (R29).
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

**R3. Sessions.** The library lists what `niwa sessions --json` lists: every
workspace niwa's registry binds, each with the names registered for it, and
each one's sessions. The library reads the registry itself, from the place
the command reads it for the same account and environment; a caller passes no
registry and no path to one. The library can write the listing as the JSON
document the command prints, and the equality is stated in two parts:

- asked for everything, the document the library writes equals the document
  `niwa sessions --json` prints when run by the same account in the same
  environment;
- asked for one workspace, by its root, the document the library writes is
  the command's document with every other workspace's entry and sessions
  removed. It equals the command's whole document only when the registry
  binds that root and no other. A root the registry doesn't bind is refused
  with the reason the commands give a workspace they don't know (R9), and so
  is a relative path, which is never resolved against the program's working
  directory.

The documentation of the call that writes the document states both parts.

**R4. Launch records.** Given a workspace, the library returns one launch
record for each dispatch the workspace holds a readable launch record for, with
the dispatch's id, the instance it launched in, the agent it launched and the
session it belongs to. Beside them it returns a list of the records it
couldn't read, each with the record's name and a reason (R9, R12). One
unreadable record doesn't fail the call. The workspace is named by the
absolute path of its root. A relative path, and an absolute path that holds no
workspace, are refused with the reason the commands give a workspace they
don't know, `workspace-unknown`, and never answered with an empty list, which
means a workspace that has launched nothing.

**R5. Launch records carry no caller key.** A launch record the library returns
doesn't expose the secret a dispatched session uses to identify itself to niwa
(its caller key), in any field.

**R6. Removal verdict.** Given an instance, the library answers the removal
verdict niwa's verdict-only removal read (`niwa reap --verdict-only --json`)
gives for that instance on the same machine. The library can write its answer
as the JSON document that command prints, and the two documents are equal.
The verdict and each of its reasons are struct values a later release may add
fields to (R25).

The read can end without a judgment: the instance was removed while the read
ran, or the time the read gives one instance ran out. The command's document
then says so and holds no checks. The library's answer states the same facts
as fields a program reads: the verdict (keep or reap), whether the read
finished judging the instance, the removal answer (removed, held or could not
check), and, when it didn't finish, whether the instance is gone or what ran
out of time. An answer with no reasons is therefore never by itself a sign
that nothing holds the instance: only a removal answer of removed says that.
Where the command prints no document, because it has no unit to judge or the
removal settings are invalid, the library returns an error and no verdict.

**R7. What the verdict does.** Asking the verdict through the library does what
the command's verdict-only read does and nothing more. That includes the
programs the read runs (git and the others it uses today, and the commands the
workspace's own configuration names for the read) and any lock it takes while
it reads. The documentation lists them (R28). A caller can cancel the read,
and cancelling it stops the programs the read started; the call then returns
an error and no verdict.

**R8. A session's authority.** Given an instance and a session id, the library
answers the authority that session holds in that instance. The library can
write its answer as the JSON document `niwa authority check --json` prints
for that session when the command is pointed at the instance's root
directory, and the two documents are equal.

**R9. Absent and unreadable things.** For the calls in R3, R6 and R8, where
the matching command refuses its input or reports something as absent or
unread, the library gives the same outcome: the reason value in the command's
JSON output is the reason value the library returns, as an error or as part of
its answer. That covers a registry that can't be read or parsed, a registered
root that no longer holds a workspace, a session id the workspace doesn't
hold, and a record that can't be parsed.

Some refusals have a reason value only the library uses, because no command's
JSON output has one for them:

- `not-instance-root`: a path that isn't an instance's root (a relative path,
  a directory inside an instance, a workspace root, or a path where no
  instance is), since the commands name an instance differently;
- `session-id-invalid`: a session id that isn't a lowercase UUID, which the
  authority command refuses in words, with no document;
- `holder-name-invalid`: a holder's name the lock call doesn't accept (R15);
- `lock-other-instance` and `lock-released`: a lock passed to the verdict
  call that was taken on another instance, or was already released (R18).

Any other error for which the command gives no reason value carries `failed`,
the word niwa's commands use for an error with none of its own. A
record the command skips and reports, the library skips and reports; it fails
the whole call only where the command fails. A workspace with no sessions
gives an empty listing and no error. No library call panics on a file's
contents, with one known exception: a configuration file nested too deeply for
niwa's TOML parser ends the process (tsukumogami/niwa#1790).

**R10. Reads write nothing.** Listing sessions, reading launch records and
reading a session's authority create, change and remove no file in the
workspace or under the account's home directory.

**R11. Held sessions read as gone.** A session another program holds reads
through the library exactly as it reads through the commands today: with the
state the commands give a session whose agent process has exited. This feature
doesn't change that through either route.

**R12. Records from a later niwa.** A program built against one niwa release
may meet a workspace a later niwa release wrote. The library treats a record
it can tell is in a later form than it knows the way the niwa command of the
release it was built from treats it (R37), and never as an empty or partly
read record: in R4's unread list, and in any unread list a command's document
carries, the reason says the record is from a later niwa. The documentation
states the rule a caller follows (R28).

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
the library records it with the program's process id. A name that is empty,
longer than 64 bytes, holds anything but printable ASCII or begins with `niwa`
in any letter case is refused, so a program can't pass for a niwa command.

**R16. Release.** The lock is released when the program releases it and when
the program's process ends, whichever comes first.

**R17. No pretended lock.** The lock call has four distinct outcomes: taken;
held by another, with the holder; not supported on this platform; and failed,
with the error. It never reports a lock as taken when none was.

**R18. The verdict while holding the lock.** A program that holds an
instance's lock can ask the verdict for that instance by passing the lock it
holds, and the verdict read then uses that lock and takes none. Passing a lock
for another instance, or one already released, gives an error and no verdict.
Asked without a lock, the verdict read behaves as the command does when
another holder has the lock.

### Functional: caller standing

**R19. The library places its caller itself.** The library has a call that
answers the standing of the process it runs in, worked out the way the
commands that stop or remove a session work it out (`niwa stop`,
`niwa retire`, `niwa destroy`) and from the same sources: the process's own
environment, its ancestors, its terminal and the account it runs as, with the
agent's own session records under that account. The answer is one of
four standings: a person; an agent session niwa can identify, named; an agent
session niwa can't identify; unknown. Two of niwa's commands can, when the
account's own configuration lists them, let a caller with no terminal act as
a person. That rule names commands and never applies to the library: the
standing call doesn't read it, and a program with no terminal reads as
unknown.

**R20. A caller's claim only narrows.** The standing call accepts an optional
claim from its caller. A claim names a kind only (person, agent or unknown),
never a session. A claim the library doesn't recognize counts as a claim of
unknown, the narrowest. The kinds are ordered person, then agent, then unknown, from
widest to narrowest, and the call answers as follows:

- with no claim, or a claim no narrower than what the library worked out, the
  answer is what the library worked out;
- with a claim of agent where the library worked out a person, the answer is
  an agent session niwa can't identify;
- with a claim of agent where the library worked out an agent session, named
  or not, or unknown, the answer is what the library worked out;
- with a claim of unknown, the answer is unknown.

A claim of person therefore never changes an answer; it exists so a caller
can say what it believes and still get the library's reading.

A standing a claim narrowed says so: it carries one fixed evidence value,
used for nothing else, in place of the evidence the library worked out, and
names no session. No rule in niwa widens a standing that carries that value.
In particular the rule that lets a listed command run with no terminal (R19)
acts only on the evidence niwa records for a caller with no terminal and
nothing else, so a standing narrowed to unknown can't be raised to a person
by it, whatever the library worked out first.

No argument, option or exported variable makes the library use a wider
standing than the one it worked out, and none replaces a source R19 reads. Any
later library call that checks standing uses this call's rule.

**R21. No test hook in the library.** The standing call takes the workspace
and the optional claim and nothing else. The covered surface exports no
package-level variable other than error values. The code that places the
caller carries no build constraint other than operating system and
architecture, so no build tag a caller can set changes which sources the library reads to place its caller or what it
concludes from them.

### Functional: what a caller supplies

**R22. Nothing taken from the process without being asked.** The library
writes nothing to the standard output or standard error of the program it runs
in and never ends the process. Where a library call needs something a niwa
command takes from its own process, such as a stream to write to or the path
of a niwa binary, the caller passes it as an explicit argument or the call
doesn't exist in the first export. The exceptions are R3's registry read, R13
and R19, where reading the account and the process is the point.

### Functional: the compatibility promise and its check

**R23. The promise.** A program that compiles against the covered surface at
one niwa release compiles against it at the next, unless the release notes of
that next release declare a break. The promise allows niwa two kinds of
addition without a declaration: a new exported name, and a new field in an
exported struct. So it holds for a program that names the fields of any
covered struct it constructs, and doesn't hold for one that constructs a
covered struct without field names, compares two covered structs with `==`,
or converts between a covered struct and a type of its own. The promise is to a caller whose toolchain
is at or above the version niwa's `go.mod` names at the release it requires. A
rise in that version isn't a break under the promise, and neither is a change
to the versions of the modules niwa itself requires; `go.mod` is where a
caller reads both.

**R24. The outside program.** niwa's repository holds a program that uses the
library the way an outside caller does: it has its own Go module, imports
nothing another module couldn't import, calls every answer in R3, R4, R6,
R8, R13 and R19, and uses covered structs only in the ways R23's promise
holds for. niwa's checks build it. It doesn't live under `test/`.

**R25. The compatibility check.** A check compares the code under check with
the last release in two ways, and fails when either finds a break that isn't
declared (R26):

- it builds the outside program as it stood at the last release against the
  code under check, so an edit to the outside program in the change under
  check has no effect on that build. The check changes no source file of that
  copy. In the copy's module file it sets the niwa version required to the
  code under check and lets the Go version and the versions of other modules
  follow niwa's own, so a routine rise in niwa's Go version or in one of its
  dependencies isn't reported as a break;
- it compares every exported name of the covered surface at the last release
  with the code under check, for each platform in R1. Exported names are
  package-level functions, types, constants and variables, methods, and struct
  fields.

A break is a change after which a program R23's promise holds for can fail to
compile: an exported name removed or renamed; a parameter or result type
changed; a field's type changed; a method added to an interface a caller can
implement; a name present on fewer platforms than before. A changed value of
an exported constant is a break too, though the program still compiles: it was
built with the old value and compares the library's answers with it. A new
exported name
and a new field in an exported struct are not breaks, and neither comparison
fails on them. Nothing under `test/` is compared.

When it fails, its output names each exported name that broke, by package and
name, and says the compatibility promise is what the change breaks.

**R26. Declaring a break.** A break is declared by naming the exported names
it breaks, in a way that stays visible after the change merges: to the check
on later changes, and to the release. A declaration names one package-level
function, type, constant or variable, or one field or method of a type, and
gives a sentence for the release notes. Naming a type covers its fields and
methods; naming a field or method covers that one only. A declaration covers
the names it lists and no others: the check passes for a declared name and
still fails for any other break, in the same change or a later one. A further
break to a name already declared since the last release needs no second
declaration. A declared break can also stop the last release's copy of the
outside program from building. The check passes over that failure only when
the copy uses a name a declaration in force covers, and the comparison of
exported names still fails on every other break. The check's output lists the
declared breaks it passed over, and
the check fails on a declaration that names nothing broken. A declaration
stops applying once a release holds it. Breaking the same name again after
that release needs a new declaration, with its own sentence, and declarations
a release already holds may be removed at any time without effect.

**R27. Release notes carry it.** A release whose range holds a declared break
can't be tagged until its release notes list each declared name, written as
declared, under a heading that reads "Breaking changes". The check that holds
this runs before the tag exists.

### Functional: documentation

**R28. The promise is written down.** niwa's documentation has a page that
says:

1. which packages the promise covers, that anything else a caller can import
   may change without notice, and that nothing under `test/` is covered;
2. what the promise is (R23), including that niwa may add exported names and
   add fields to exported structs without declaring a break and what a caller
   must avoid for that to be safe, how a break is declared (R26) and where a
   caller finds declared breaks;
3. the three files that are published formats with a version, by name (the
   session-state file, the session mapping and the lineage entry), with the
   path of each one's definitions and the rule for telling a session
   mapping's version: no `schema` member means version 1, a `schema` member is
   checked first, and every version after 1 carries it. It also says that an
   older niwa rewriting a later mapping drops the members it doesn't know;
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
   output, which stay as documented;
10. for a niwa contributor, how to add a field to an exported struct, how to
    add an exported function, how to add a version of a published format,
    that a changed constant value is a break, how to choose between giving a
    new member of a command's document a field of its own and leaving it to
    the document alone, how to declare a break, and how to run both checks by
    hand.

### Functional: published formats

**R29. The published set.** The published formats are exactly three: the
session-state file, the session mapping and the lineage entry. A file not on
that list isn't one.

**R30. Every published format has a version.** Each file niwa writes in a
published format has a version the release check can tell from the file. The
session-state file and the lineage entry state theirs in a member. The session
mapping carries no version member today, and this feature doesn't add one: a
mapping file with no version member is the format's first version, the
definitions say so, and niwa keeps writing it as it does. The first change to
what niwa writes in a mapping takes a second version. That version, and every
version after it, states itself in a member named `schema`; the change that
introduces it owes the proof that the release before it still reads such a
file.

The rule for a program that reads a mapping stands in the documentation (R28)
and in the first version's definition itself: no `schema` member means
version 1; when `schema` is present, check it before reading anything else in
the file. niwa's own mapping reader isn't strict: it ignores members it
doesn't know and doesn't look at `schema`. This feature leaves it so.

**R31. A definition per version.** For each version of each published format,
the repository holds a definition in a form a check reads, at a documented
path. A definition says which members a file of that version may hold, the type
and nested shape of each, which are required, and what values the closed ones
take. Each definition is marked
as a version niwa writes or as one niwa only reads. A definition that shipped
in a release doesn't change afterward, apart from that mark: a change to what
niwa writes goes in a new version.

**R32. niwa's readers take published formats.** The reader meant here is the
one niwa's commands and the library's calls read each published format with.
It isn't part of the covered surface: a program outside niwa reads a published
format from its definition, in any language, and reaches what the files hold
through the answers in R3, R6 and R8. For a file of a version a definition is
published for, that reader takes the file and gives its contents, with every
member the definition lists; it doesn't fail on a file the definition allows.
Where a format states its version in a member, the reader tells a version
later than it knows from a file it can't read, as it does for the
session-state file today.

**R33. The format check.** A check has niwa write each published format with
the code niwa's commands write it with, and compares each file with the
definition of the version the file states. It fails:

- when a file states a version no definition is published for, naming the
  format and the unpublished version;
- when a file differs from the definition of the version it states, as an
  incompatible change to a published version, naming the format, the version
  and the member that differs;
- when a definition differs from the copy at the last release in anything but
  its written-or-read mark, or is missing, naming the format and the version;
- when a member or a closed value that a written version's definition lists
  appears in none of the files the check produced, naming it, so the files
  between them exercise everything the definitions describe;
- when a definition is marked as written and the check produced no file of
  that version, or the check produced a file of a version marked as only read.

**R34. Reader before writer.** The format check also fails unless niwa's
reader (R32) gives the contents of a file of every version a
definition is published for, the newest and the oldest included, with each
member's value equal to the value in the file. So a version
niwa starts writing is one its reader already takes, in the same release at
the latest, and a reader doesn't drop a version a definition still stands for.

**R35. A later version is left alone.** When a library call meets a
session-state file whose version is later than any it knows, it doesn't
change, move or remove the file, and the commands keep the rule they have for
that file today. This feature changes nothing about what a command does on
meeting a session mapping or a lineage entry it can't take: extending the
session-state rule to them would change what commands do, and no second
version of either exists to need it. The change that publishes one brings the
rule with it.

### Functional: the commands

**R36. Commands unchanged.** `niwa sessions --json`, `niwa authority check`
and the verdict-only removal read print what they printed before this feature,
and exit with the same status, for the same workspace. No other command's
output, exit status or effect changes, with one exception, required above: a
command that takes the instance lock names an outside program when one holds
it (R15). No file niwa writes changes.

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
pseudo-terminal can be opened for a standing test; an agent session, or a
process that could be one, is above every program a standing test can start
(`session-above`). When one applies, the check prints a line with its name, the
words "did not run" and the condition. In niwa's CI and on a release commit,
did not run counts as a failure unless the case, which is one check paired
with one condition, is declared by name in a list committed to the repository.
Outside CI the line is printed and the check exits zero. No check is turned off by a condition in a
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

**R43. Calls may overlap.** A program may make any of the library's calls from
several goroutines at once, on one instance or on several. Overlapping calls
answer as separate niwa processes doing the same things at the same moment
would. Taking the lock on an instance the same process already holds is
refused as held, at once: it neither waits nor succeeds. A second release does
nothing and returns nothing, and never lets go of a lock taken since. A held
lock may be shared between goroutines. An answer may be read, and written out
as JSON, by several goroutines, as long as none of them changes it. The
documentation says so (R28).

## Acceptance Criteria

"The fixture workspace" below is a workspace holding one running and one
stopped dispatched session, each in its own instance, one of which niwa keeps
and one of which niwa would remove, with a command configured for the
verdict-only read to run. The registry the tests run under binds the fixture
workspace under two names and binds a second workspace beside it, so a
listing of one workspace and a listing of the registry differ. "Equal
documents" means equal as JSON once values
that differ between two runs of one build (times, process ids, temporary
paths) are replaced by placeholders.

Sessions, verdict and authority:

- [ ] AC1. A Go module in an empty directory outside niwa's repository builds
  the outside program against the library with the toolchain version niwa's
  `go.mod` names, for each of `linux/amd64`, `linux/arm64`, `darwin/amd64` and
  `darwin/arm64`. niwa's checks do this against the checkout by serving it to
  the program as a module version, the way a release is served, so the
  program's module requires niwa by version with no `replace` directive and
  no Go workspace file, before the first release that holds the library and
  after it. (R1)
- [ ] AC2. Against the fixture workspace, the outside program makes every
  call in R3, R4, R6, R8, R13 and R19 with no niwa binary on `PATH`, and each
  returns without error. In a second run with a recording program named `niwa`
  first on `PATH`, the recording shows it was never started. (R2)
- [ ] AC3. Under the tests' registry, the sessions document the library
  writes when asked for everything and `niwa sessions --json`'s output are
  equal documents: both workspaces are listed, and the fixture workspace's
  entry carries both of its names. Asked for the fixture workspace alone, the
  library's document equals the command's with the second workspace's entry
  and sessions removed, and differs from the command's whole output. With the
  second workspace taken out of the registry, the two are equal. Asked for a
  root the registry doesn't bind, or for a relative path to the fixture
  workspace, the library returns the reason the commands give an unknown
  workspace. (R3)
- [ ] AC4. The library returns exactly one launch record per dispatch in the
  fixture workspace, and each record's dispatch id, instance, agent and session
  equal those the fixture was dispatched with. With one more launch record
  file holding text that isn't JSON, and one holding `null`, the same records
  come back, the unread list names those two files with a reason each, and
  the call returns no error. Given a relative path to the workspace's root, or
  an absolute path that holds no workspace, the call returns an error with the
  reason `workspace-unknown` and no list; given a workspace that has launched
  nothing, it returns an empty list and no error. (R4, R9)
- [ ] AC5. A walk over every string and byte value in each returned launch
  record, and over the record written as JSON, finds neither session's caller
  key. (R5)
- [ ] AC6. For the instance niwa keeps and for the instance niwa would remove,
  the verdict document the library writes and `niwa reap --verdict-only
  --json`'s output for that instance are equal documents. (R6)
- [ ] AC6a. For an instance removed after the read listed it, and for one
  whose time ran out before its judgment finished, the library returns a
  verdict and no error. The verdict's fields say keep, not reached, and a
  removal answer of could not check, with no reasons; the first also says the
  instance is gone, and the second names what ran out of time. Each document
  the library writes equals the command's. For the instance niwa would
  remove, the fields say reap, reached and removed; for the one it keeps,
  keep, reached and held. An instance the command has no unit to judge for
  gives an error and no verdict. (R6)
- [ ] AC7. With the programs on `PATH` replaced by recording wrappers, the
  programs started (with their arguments) and the files created, changed or
  removed under the workspace and the home directory while the library answers
  a verdict equal those recorded while `niwa reap --verdict-only --json`
  answers it for the same instance. The record shows the configured command
  ran in both, and that command's own attempt to take the instance lock while
  it ran had the same outcome in both. Cancelling the library's read while
  the configured command sleeps returns an error and no verdict, and neither
  that command nor a process it started is running afterwards. (R7)
- [ ] AC8. For the running session and for the stopped one, the authority
  document the library writes, given the session's instance by its root path,
  and the output of `niwa authority check --json` pointed at that root for
  that session are equal documents. (R8)
- [ ] AC8a. The verdict call, the authority call and the lock call each take
  the instance as the absolute path of its root, and each refuses a relative
  path, a directory inside an instance, a workspace root and a path where no
  instance is, with the same reason value, before any file of the workspace is
  read beyond finding the instance, any program is started or any lock file
  is created. (R6, R8, R13)
- [ ] AC9. For each of these, the reason value the library returns equals the
  reason value in the matching command's `--json` output, and nothing panics,
  R9's known exception aside:
  a registry file that can't be read and one that doesn't parse, for the
  sessions call; a registered root that no longer holds a workspace, for the
  sessions call, where the value is the state its entry carries; a session id
  the workspace doesn't hold, for authority; a session mapping file, a session-state file, a
  lineage entry and an authority record each holding, in turn, text that
  isn't JSON, `null`, and a truncated document. Where the command skips the
  bad record and answers, the library's document still equals the command's.
  A workspace with no sessions gives an empty listing and a nil error. (R9)
- [ ] AC10. A listing of every path under the fixture workspace and the test's
  home directory, with size, modification time and content hash, is identical
  before and after the program lists sessions, reads launch records and reads
  both sessions' authority. (R10)
- [ ] AC11. The fixture gains a held session: one niwa dispatched, whose
  niwa-launched agent process has exited, and which a program that isn't niwa
  is running again by resuming the agent's own session id. In the library's
  sessions document it has the same state value as the stopped session, and
  the document equals the command's. (R11)
- [ ] AC12. Given a launch record whose schema version is one higher than this
  release writes, reading launch records returns the other records, and the
  unread list names that record with a reason saying it is from a later niwa.
  Given a session-state file one version higher than the newest published,
  the library's sessions document equals what this build's
  `niwa sessions --json` prints for the same workspace. (R12)

The lock:

- [ ] AC13. While `niwa resume` holds an instance, the outside program's
  attempt to take that instance's lock gives the held-by-another outcome, and
  the holder value contains `niwa resume` and that command's process id. (R13,
  R14)
- [ ] AC14. While the outside program holds an instance's lock under the name
  `outside-program`, `niwa resume` and `niwa reap --verdict-only --json` for
  that instance each end with the exit status and effect they have when
  another niwa command holds the lock, and each one's message contains
  `outside-program` and the program's process id. A second copy of the program
  gets the held-by-another outcome with the same holder. (R15)
- [ ] AC15. After the outside program releases the lock, and separately after
  its process is killed while holding it, the same niwa command proceeds. (R16)
- [ ] AC16. The library's lock call has no parameter of any type that names a
  lock file, a lock directory or a home directory: its inputs are the instance
  and the holder's name. (R13)
- [ ] AC17. A test calls the library's lock call with the implementation niwa
  builds for a platform that has no instance lock in place, and gets the
  not-supported outcome. A test that makes the lock directory unwritable gets the
  failed outcome with an error from the library's lock call. Neither gets
  taken. (R17)
- [ ] AC18. While the outside program holds an instance's lock, asking the
  verdict for that instance with the lock passed gives the same verdict
  document as AC6. Asking without it gives what `niwa reap --verdict-only
  --json` prints for an instance whose lock another holder has. Asking with a lock for the other
  instance, and with a lock already released, each gives an error and no
  verdict. (R18)
- [ ] AC18a. The lock call refuses an empty holder's name, one of 65 bytes,
  one holding a control character or a letter outside ASCII, and one
  beginning with `niwa`, with the reason `holder-name-invalid` and no lock
  taken. The two refusals in AC18 carry `lock-other-instance` and
  `lock-released`. The authority call given a session id that isn't a
  lowercase UUID returns `session-id-invalid`. (R9, R15, R18)

Standing:

- [ ] AC19. Run with a controlling terminal (a pseudo-terminal in the test),
  no agent above it and no claim, the outside program gets a person. (R19)
- [ ] AC20. Run from inside an agent session niwa dispatched, with a claim of
  person, the program gets that session's standing, naming that session, and
  not a person's. With no claim it gets the same answer. (R19, R20)
- [ ] AC21. Run with an agent's environment variable set, no caller key and
  no agent session record that names a session niwa dispatched, the program
  gets an agent session niwa can't identify, with and without a claim of
  person. (R19, R20)
- [ ] AC22. Run with a controlling terminal and a claim of agent, the program
  gets an agent session niwa can't identify. With a claim of unknown, it gets
  unknown. Run from inside a dispatched session, a claim of agent gives that
  session, named, and a claim of unknown gives unknown. Run with no terminal
  and no agent above it, a claim of agent gives unknown. In each of these
  places a claim the library doesn't recognize gives what a claim of unknown
  gives. (R20)
- [ ] AC22a. Run as a child of an agent's process with a controlling terminal,
  with every agent environment variable and the caller key removed from the
  program's own environment, the program's standing is not a person. (R19)
- [ ] AC22b. A test takes every standing the function the library places its
  caller with can return, a session identified by the agent's own session
  record among them, and every claim, an unrecognized one included, and passes each narrowed answer to the rule that lets a listed
  command run with no terminal, with the account's configuration listing the
  command. A standing a claim narrowed never comes back as a person, and it
  carries the fixed narrowed evidence value and no session. In particular an
  agent session, named or not, whose caller claims unknown or person never
  gets a person's standing. (R20)
- [ ] AC23. Run with no terminal and no agent above it, the program gets
  unknown, with and without a claim of person, and gets it with the account's
  configuration listing a command to run with no terminal. (R19, R20)
- [ ] AC24. The outside program built with the `niwa_functional` build tag
  niwa's functional tests use, and run with `NIWA_TEST_CALLER_TERMINAL=1` and
  `NIWA_TEST_ANCESTRY_STOP_PID` set to its parent's process id, gets the same
  answers in AC20 and AC23 as without them. Built with the same tag and run
  with the variables that make the functional build's removal read run a
  named command, the program's verdict call doesn't run that command. A test over the source of the
  code that places the caller fails when a file in it carries a build
  constraint other than operating system or architecture. (R21)
- [ ] AC25. A test over the covered surface's exported names fails when the
  standing call has a parameter other than the workspace and the claim, and
  fails when any covered package exports a package-level variable whose type
  isn't `error`. (R20, R21)

What a caller supplies:

- [ ] AC26. The outside program's standard output and standard error hold only
  what the program itself wrote, across every call in AC2 through AC23,
  including the calls that return errors, and the program's exit status is the
  one its own `main` returns. The fixture's configured command writes a marker
  line to its standard output and its standard error, and neither marker
  appears on the program's streams. (R22)
- [ ] AC27. A test over the library's source fails when a package of the
  library refers to the process's standard output or standard error, calls a
  function that ends the process, reads the path of the running executable, or
  reads the environment variable niwa uses for its own binary's path. (R2, R22)

The compatibility check:

- [ ] AC28. The outside program's directory holds its own `go.mod`, isn't
  under `test/`, and none of its imports contains `/internal/`. A test
  fails when any one of the six answers R24 lists isn't called by the program,
  and fails when the program constructs a covered struct without field names.
  (R24)
- [ ] AC29. A pull request that renames one exported function the outside
  program uses, and edits the outside program to match, fails the
  compatibility check, whose output contains the function's old package and
  name and the words "compatibility promise". (R25)
- [ ] AC30. For names the outside program doesn't use, each of these changes
  to the covered surface fails the check, naming the package and the name: an
  exported function removed; a parameter added to one; its result type
  changed; an exported type removed; a struct field removed; a struct field's
  type changed; a method removed; a method added to an exported interface; an
  exported constant removed; an exported constant's value changed; an
  exported function made to exist on Linux only. (R25)
- [ ] AC30a. Each of these passes the check with nothing declared: a new
  exported function in a covered package; a new field in an exported struct of
  the covered surface, the verdict's reason among the structs tried; a change
  inside a function body; any change to a file under `test/`, the addition of
  a `package main` there included; a rise in the Go version niwa's `go.mod`
  names; a raised version of a module niwa requires. (R23, R25)
- [ ] AC31. The pull request in AC29 with the renamed function declared as
  breaking passes the check, and the check's output lists the declared name.
  (R26)
- [ ] AC32. After that declared break merges and before the next release, a
  pull request that changes nothing in the library passes the check, and a pull
  request that renames a second exported function without declaring it fails,
  naming the second function. One pull request that breaks two names and
  declares one fails, naming the other. A declaration that names nothing
  broken fails the check. A declaration naming a type passes the removal of
  that type and of its fields and methods; one naming a field passes that
  field's removal and not another's. When the last release's copy of the
  program fails to build and the declarations in force cover only names that
  copy doesn't use, the check fails. (R26)
- [ ] AC33. Once a release holds the declared break, a pull request that
  breaks the same name again, as it now stands, fails the check: the earlier
  declaration no longer covers it, and a new declaration for that name, with
  its own sentence, passes. Removing the declarations a release holds changes
  no result. (R26)
- [ ] AC34. A release whose range holds that declared break and whose notes
  don't list the declared name under a "Breaking changes" heading is refused
  before the tag is created; with the name listed it goes ahead. (R27)
- [ ] AC35. With a last release that holds the outside program, a change that
  raises the Go version in niwa's `go.mod` above the one that release's copy
  of the program names, and a change that raises a dependency's version,
  each pass the compatibility check with nothing declared, and the program's
  source files in the copy the check built are byte for byte the release's.
  (R23, R25)

Published formats:

- [ ] AC36. The repository holds a definition for every version of the
  session-state file, the session mapping and the lineage entry that this
  release writes or reads, and the release check tells the version of each
  file niwa writes: from the version member of a session-state file and a
  lineage entry, and, for a session mapping, from its having none. (R29, R30,
  R31)
- [ ] AC37. A session mapping written by this release holds the members, and
  only the members, the last release before this feature writes for the same
  session, and no version member. The repository holds its definition as the
  mapping's first version, marked as written, and that definition's own text
  says that no `schema` member means version 1, that a `schema` member is to
  be checked first and that every later version carries it. (R30, R36)
- [ ] AC38. For each of the three formats and each published version, niwa's
  reader gives the contents of a file niwa wrote, and every member the
  definition lists has, in what the reader returns, the value it has in the
  file. For a session-state file one version higher than the newest
  published, the reader says the file is from a later version and names it.
  (R32)
- [ ] AC39. A change that makes niwa write the session-state file with a field
  changed and a version number no definition is published for fails the format
  check, and the output names the session-state format and the unpublished
  version. The same holds for the lineage entry, and for a session mapping
  made to state a version in a member. (R33)
- [ ] AC40. The same change with the old version number kept fails the format
  check as an incompatible change, naming the format, the version and the
  field, for each of the three formats. So does a change that adds a member
  the definition doesn't list, one that stops writing a required member, one
  that changes a member's type, and one that writes a value outside a closed
  set. (R31, R33)
- [ ] AC41. The same change with the old version number kept, and the old
  version's definition edited to match, fails the format check, naming the
  definition as changed since the last release. Deleting a definition that
  shipped in the last release fails the same way, whether or not the reader
  still takes that version. (R31, R33)
- [ ] AC42. With a new version number, that version's definition published and
  marked as written, and niwa's reader giving the contents of a file of that
  version, the check passes. With the definition published and the reader
  refusing the new version or dropping a member of it, it fails. (R33, R34)
- [ ] AC43. The check fails when a definition is marked as written and no file
  of that version was produced: removing the case that makes niwa write the
  newer session-state version makes the check fail, not pass. It also fails
  when niwa produces a file of a version marked as only read, and when an
  optional member a written definition lists appears in no file the check
  produced. (R33)
- [ ] AC44. A change that makes niwa's reader stop giving the contents of the
  oldest published session-state version fails the format check, naming the
  format and that version. So does a reader that gives the contents with one
  member's value dropped. (R34)
- [ ] AC45. Given a session-state file whose version is one higher than the
  newest published, the file's bytes and path are unchanged after each
  library call that reads the workspace, and a niwa command that writes that
  file prints and exits as the last release before this feature does. Given a
  session mapping or a lineage entry this release can't take, each command's
  output, exit status and effect are those of that earlier release. (R35,
  R36)

Commands:

- [ ] AC46. On the fixture workspace, `niwa sessions --json`, `niwa authority
  check --json` and `niwa reap --verdict-only --json` from a build with this
  feature print documents equal to those of the last release before it, and
  exit with the same status. (R36)
- [ ] AC47. niwa's existing test suites pass with no change to an expected
  command output or effect other than the one exception R36 lists. (R36)
- [ ] AC48. For each of the sessions listing, the verdict and the authority
  answer, a test substitutes the library's function for that answer with one
  returning a marker value, through a seam that exists only in niwa's internal
  packages, runs the matching command, and finds the marker in the command's
  output. (R37)

Documentation:

- [ ] AC49. A page under `docs/guides/` holds a statement for each of the ten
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
  for one check or test it can stop and finds a printed line with that
  check's name, the words "did not run" and the condition; with CI's
  environment set and the case not declared, the check exits non-zero, or the
  test fails; without CI's environment it exits zero, or the test is marked
  skipped, with the same line. A check never prints "did not run" for work it
  did: the line names the part that didn't run. (R39)
- [ ] AC54. Run with the last release unreachable, the compatibility check
  reports did not run and fails in CI; it doesn't report a pass. (R39)
- [ ] AC55. On a commit that descends from no release holding the outside
  program, the compatibility check and the format check's last-release
  comparison report did not run, name the first-release case, and pass because
  the case is declared. On a commit that descends from such a release, a run
  made unable to find the earlier copy fails, with the declaration unchanged.
  (R40)
- [ ] AC56. In the workflow that runs the checks this feature adds, no step
  or job that runs one carries a condition, and no test this feature adds
  skips except through the one helper that prints the did-not-run line. (R39)

The build:

- [ ] AC57. The outside program builds with `CGO_ENABLED=0`. The list of
  modules its build compiles packages from equals a list committed beside the
  program, and niwa's command package isn't among the packages compiled. (R41)
- [ ] AC58. A search of the outside program, the definitions and the
  documentation page finds no path under `/Users/` or `/home/`, no occurrence
  of the name of the account the search runs as, and no string shaped like a
  session id (a UUID) that isn't in the fixtures' fixed list of ids. (R42)

Overlapping calls:

- [ ] AC59. Under Go's race detector, tests overlap each of the library's
  calls with itself and with every other call, on one instance and on two. No
  race is reported, and every answer is one the call gives alone or beside
  another niwa process. A second lock on an instance the process holds is
  refused as held without waiting. A second release changes nothing, even
  after another holder has taken the lock. One answer is read and written out
  by several goroutines at once, and one held lock is passed to two
  overlapping verdicts and released during them. (R43)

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
- **Go readers for the published formats.** A published format is promised
  through its definition, which a program in any language can read. No Go
  function that parses one is in the covered surface; one can be added later
  without breaking a caller.
- **A version member for the session mapping, and a later-version rule for
  the mapping and the lineage entry.** Both change what commands write or do,
  and neither is needed until a second version of those formats exists (R30,
  R35).
- **Building for platforms niwa publishes no binary for.** R1 names the
  platforms.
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
  command does. It has the time limits the command's read has, one for its
  setup and one for the instance, and the library adds none: a caller that
  wants a shorter one cancels the read (R7).
- **The session mapping has no version member.** Its first version is told
  by the absence of `schema` (R30). Every later version carries it, so a
  program that checks for it first can tell a later mapping. niwa's own
  reader doesn't check: this release's commands and library read a later
  mapping as they read the first version, ignoring members they don't know.
- **An older niwa drops what it doesn't know from a mapping.** A command of an
  older release that rewrites a later mapping writes back only the members it
  knows, so the later ones, `schema` among them, are lost.
- **The sessions listing follows the registry.** It lists what niwa's
  registry binds for the account and environment the program runs in (R3). A
  workspace on disk that the registry doesn't bind isn't listed, as it isn't
  by the command.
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

**Adding a field isn't a break.** niwa's answers will grow: a later feature
adds to each reason in a verdict, for one. If a new field in an exported
struct counted as a break, every such addition would need a declaration and a
line in the release notes. Go lets a caller write code that an added field
breaks (a struct written without field names, a comparison with `==`), so the
promise says which uses it holds for, and the outside program stays inside
them so the check doesn't trip on an added field.

**Nothing under `test/` is covered.** niwa's test directories hold programs
and helpers that exist for its own tests, some of them `package main` stand-ins
for a host program. They aren't the library, the documentation says so, and
the compatibility check doesn't compare them.

**A bad record fails the entry, not the call.** For launch records the library
returns what it could read beside a list of what it couldn't, and for the
three command answers it does what the command does. The alternative, failing
the whole call on one later-form record, would have made the library disagree
with the command it is required to equal.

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
would make every format change take two releases by rule. The contributor's
case in User Story 5 passes within one change, so the check holds that order and
the release notes keep carrying the upgrade order when two releases share a
machine.

**A rise in the Go version isn't a break.** niwa follows Go's patch releases
closely, and treating each rise as a declared break would bury the real ones.
The promise is stated relative to the version `go.mod` names. The same goes
for the modules niwa requires. `go.mod` states both, and the Go toolchain
tells a caller whose toolchain is too old.

**The sessions call lists the registry, as the command does.** The command's
document covers every registered workspace and carries each one's registered
names, so a call that took one workspace root and read nothing else couldn't
write the command's document. The library reads the registry itself and can
narrow the listing to one root; the equality with the command is stated for
each case (R3). The alternative, a caller-supplied list of roots and names,
would let two programs on one machine disagree about what the registry holds.

**An instance is the path of its root.** The commands name an instance three
ways: by a name inside the current workspace, by any directory inside it, and
by its path. One program calling three library functions shouldn't have to
keep three spellings in step, and the lock file is derived from the path, so
a looser spelling there would lock a different file. The library takes the
root path everywhere and refuses anything else; a stricter input can be
loosened later without breaking a caller, and the reverse can't.

**No importable format readers.** An earlier draft exported a Go reader per
published format. No acceptance criterion needs one: the definitions are what
a program in any language reads, and the reader-before-writer rule is about
niwa's own reader, the one its commands and the library's answers use.
Leaving the readers out keeps the promise to one package.

**The mapping's first version is the file as niwa writes it.** Publishing the
session mapping needs a version, not a new member. Adding the member now
would change a file every command writes, for a version nothing yet differs
from, and it would sit against R36. The member arrives with the first real
change (R30).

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

**A narrowed standing is marked, not disguised.** A claim that narrows a
person to unknown could have produced the same value niwa records for a
caller with no terminal, and one rule in niwa raises exactly that value to a
person for commands the account lists. The narrowed standing carries its own
evidence value instead, so nothing downstream can mistake it for a standing
niwa worked out (R20).
