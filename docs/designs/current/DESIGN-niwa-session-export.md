---
schema: design/v1
status: Current
problem: |
  Every niwa package sits under internal/, and the four answers a program
  outside niwa wants (sessions and launch records, the removal verdict, a
  session's authority, the instance lock) are assembled in the command
  package, with unexported row types, command-only readers and test seams
  mixed in. Nothing compares niwa's exported Go names or the files it writes
  with what an earlier release shipped. The first export has to move those
  answers behind importable packages without a second implementation, and add
  two checks niwa's pipeline has no shape for today.
decision: |
  niwa exports one package, the module root, and promises compatibility for
  exactly that import path while the module stays at version 0. It has six
  calls: sessions listing, launch records, removal verdict, session
  authority, instance lock, caller standing. The session-state file, the
  session mapping and the lineage entry are published as JSON Schema
  definitions with an index, in a directory that holds no Go code. The
  engines behind the commands move from internal/cli into cobra-free
  internal packages that both the commands and the exported calls use, so
  the two can't drift. A compatibility check builds the outside program as
  it stood at the last release against the change and compares a
  per-platform listing of exported names, with a ledger for declared breaks
  that the release notes must carry; a format check validates what niwa
  writes against the published definition of its version and puts every
  published version through niwa's own reader. A check that can't run says
  so through one helper and fails in CI unless that case is declared.
rationale: |
  Naming one package keeps the promise small enough to hold at version 0
  and lets internal packages keep changing; exporting the lower packages,
  Go readers for the formats, or the whole module would freeze code no
  caller asked for. Moving
  the engines rather than wrapping the commands gives one implementation,
  which is what makes "same answers as the command" checkable. Building the
  last release's consumer catches a rename even when the pull request edits
  the consumer to match, and the name listing catches what a build can't
  see, while leaving added fields and functions free. Schema files are
  readable by programs in any language and can be frozen byte for byte once
  released. Explicit arguments, with the lock and the standing reading the
  process themselves, mean a host can narrow what the library works out but
  can't widen it.
upstream: docs/prds/PRD-niwa-session-export.md
decision_provenance: inline-resolved
---

# DESIGN: niwa-session-export

## Status

Current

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
  changed fails, and niwa's own reader must take every published version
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
  The three read commands' output and exit status don't change.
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

### Decision 1: The exported packages, what the promise covers, and how the command and the library share code

Delegated to /decision.

The suggested first cut was to export the packages that already take plain
values: the record writers, the removal rule, the agent table, authority, the
gate, the watcher's classifier and the wake's reading. Reading the code showed
the four answers aren't in those packages. Each is assembled in `internal/cli`
on top of them, so the question became what an outside program imports to get
an answer, which names niwa then has to keep, and how the command and the
library come to run the same code. The answer to "which packages" decides the
answer to "what does the promise cover", so the two were settled together.

Key assumptions:

- `niwa sessions --json` lists every workspace the registry binds and puts
  each one's registered names in its entry (`loadRegistry`,
  `groupRegistryRoots` and `listSessions` in `internal/cli`). A call that
  took one root and read no registry couldn't write that document, so the
  registry read belongs to the engine, not to the caller.
- No acceptance criterion needs a Go function that parses a published
  format from outside niwa. The definitions serve a program in any language,
  and the reader-before-writer rule is about the reader niwa itself uses.
- The verdict is compared per instance, because a whole-workspace
  verdict-only pass visits its units in a shuffled order.

#### Chosen: one covered package over engines that move out of the command package

One import path makes up the library, and the promise covers exactly that
path, by name, while the module stays at version 0:
`github.com/tsukumogami/niwa` (package `niwa`, Go files at the module root),
with the sessions listing, launch records, the removal verdict, a session's
authority, the instance lock and the caller's standing.

The published formats are promised a different way: as definition files
under `formats/`, a directory with no Go package in it (Decision 3). Nothing
there is importable, so nothing there is a Go name to keep.

Everything else stays under `internal/`, where Go lets the exported package
keep importing it because they share the module root.

The code that assembles each answer leaves `internal/cli` for new internal
packages that don't import cobra: `internal/sessionlist`,
`internal/authcheck`, `internal/removalpass`, `internal/instancelock`, and a
small `internal/enginebase` for what they share: the home-directory seam,
the registry read (`loadRegistry` and `groupRegistryRoots`, which the
workspace commands keep using from there), the lookup of an agent's launch
description (`dispatchLaunchSpec`) and the session-id check.
`internal/enginebase` may import these packages of niwa's and no others:
`internal/config`, `internal/filelock` for the canonical path,
`internal/clidoc` for the reason values, `internal/agent` and
`internal/agentplan` for the launch description, and the leaf packages
`internal/jobstate`, `internal/scrub` and `internal/buildinfo`. None of them
reaches `internal/workspace`, and a test holds the list. Anything that needs
`internal/workspace` or `internal/removal`, the loading of a workspace's own
configuration included, stays out of it. That covers the record store's
path: `removal.RecordStoreRoot` takes an `agentplan.SessionRecords` and
stays in `internal/removal` beside the reader that uses it, and each engine
calls it there with the home directory from `internal/enginebase`. The
command package's one-line wrappers over it are the only part that goes
away. The command
package and the exported package both call these engines and neither imports
the other. Each engine returns the document the command prints today and
owns the function that encodes it. The command prints with that function. An
exported result keeps the same document in an unexported field, and its
`WriteJSON` method calls the same encoder, so the two JSON documents are
equal by construction. The exported fields of a result are a read-only
projection of the document, and a test fails for any document member that is
neither projected nor on a written "document only" list.

Rules for the exported package, each held by a test: every exported struct is
declared in its package and is never an alias of an internal type; no
exported signature or field names an internal type; a call with optional
inputs takes one options struct and returns a pointer to one result struct;
there is no exported package-level variable other than error values and no
exported interface for a caller to implement. Those rules are what make an
added field free: niwa constructs every result, a caller only reads it.

The lower packages wait. The record writers create records, which is out of
scope. The removal rule can't leave a package that runs git, and the verdict
call covers the need. `authority` exports mutable variables and an interface
a caller could implement. The gate needs a hook only the command tree fills.
The classifier's input is built by internal sources, and the wake's file
isn't a published format. None is needed for the four answers.

A caller's build compiles the TOML parser, `x/sys`, `x/term` and the shell
parser, and no cobra, pflag, godog or command package.

#### Alternatives Considered

**Export the lower packages (the suggested first cut)**: move the record
readers, the removal rule, the agent table, authority, lineage, the file
lock, the wake's readers and the classifier out of `internal/`. Rejected
because the answers aren't there, so a caller would re-assemble them and get
them subtly wrong; it puts over a thousand names, mutable exported variables
and test stubs under the promise; the launch record type exposes the caller
key; and the move out of the command package is still needed for the command
and the library to share code.

**Exported structs as the documents themselves**, so each field is written
once: rejected because the documents are the commands' contract, with their
own member names, omitted-when-empty rules and nested internal types. If the
exported struct were what gets encoded, every field niwa adds for a caller
would change a command's output, and every member a command gains would
become an exported name on the day it lands.

**A second covered package of format readers** (`formats`, with a Go reader
and a result struct per published format): rejected because nothing asks
for it. A program reads a published file from its definition, the answers a
caller wants from those files come through the six calls, and the
reader-before-writer rule runs against niwa's internal parsers. Exporting
the readers would add three functions, three structs and two error types to
the promise, and force the parsers out of `internal/workspace` to
keep a caller's build light. A reader package can be added later at no cost
to any caller; taking one back would be a declared break.

**A sessions call that takes one workspace root and reads no registry**:
rejected because its document can't equal the command's, which lists every
registered root and carries registered names. A fixture with one registered
workspace hides the difference and a real machine doesn't.

**Several packages by topic** (sessions, verdict, authority, lock, standing,
formats): rejected because the three answers share one closure and one
refusal shape, a separate lock package would need exported accessors so the
verdict call could check the lock it is handed, and the topic names collide
with internal package names.

**The whole module under semantic versioning at version 1**: rejected because
the promise allows declared breaks, which at version 1 means a `/v2` import
path across the whole repository or never breaking. The module's version
also numbers the command's releases, several a week, and tying those to the
library's history would make every declared break a major version of the
command.

### Decision 2: How the compatibility check works

Resolved inline.

The check must build an outside program as it stood at the last release,
compare every exported name of the covered packages on every platform niwa
releases for, pass on an added name or an added struct field, and hold a
release until its notes list each declared break. niwa's test workflow checks
out one commit with no tags. Release notes are the body of a draft GitHub
release, which the reusable release workflow niwa calls from
`prepare-release.yml` turns into the annotated tag.

Key assumptions:

- The last release is the newest tag of the form `vMAJOR.MINOR.PATCH`, with
  no suffix, that is an ancestor of the commit under check. The check
  resolves it from the repository each run; no version number is written
  into the check, its tests or its files.
- A job in `prepare-release.yml` that the release job `needs` runs before the
  tag is created.

#### Chosen: the tagged consumer, a feature listing, a ledger of declared breaks, and a release-notes command

The outside program lives at `compat/consumer/`, a nested module with its
own `go.mod`. A nested module is left out of the root module's builds and of
the module zip a caller downloads.

`compat/check` is a small command (`go run ./compat/check <name>`), not a Go
test, so the existing test jobs, which check out one commit with no tags and
run `go test ./...`, never start it. A person runs it by hand in a clone
with history and tags; once the follow-up pull request described under
Implementation Approach lands, a workflow that fetches both runs it too. Its
pieces are ordinary packages with unit tests that build throwaway git
repositories, and those tests are what `go test ./...` runs. Its
`compatibility` subcommand does both comparisons.

*Build.* It extracts `compat/consumer` from the last release tag with
`git archive` into a temporary directory. It serves the checkout to that copy
as a module version from a throwaway file-system module proxy: a zip of the
root module's tracked files, built with the standard library. So no
`replace` directive and no Go workspace file is involved, and what the
consumer sees is what a release would publish.

The proxy lists one version of niwa, a fixed version label the check owns.
The consumer's committed `go.mod` requires niwa at a placeholder version and
never names a real release, so nothing in it goes stale when a release is
cut. Before building, the check edits the copy's `go.mod`, and only that
file: it sets the niwa requirement to the served version and the `go` line
to the one in the checkout's `go.mod`, then lets the go command complete the
other requirements and `go.sum` from niwa's own (`-mod=mod`), with the
checksum database in force for every module but niwa. A rise in niwa's Go
version or in one of its dependencies therefore changes the copy's module
file and nothing the consumer's source depends on. If that resolution fails,
the check reports that the consumer's module couldn't be resolved and exits
non-zero; it doesn't call it a break of the promise, which is said only of a
compile or vet failure in the consumer's own packages and of a missing
listing line.

It then runs `go build ./...` and `go vet ./...` for each release platform
with `CGO_ENABLED=0` and a module cache of its own, so the unverified copy
of niwa it serves never lands in a shared cache. The working tree's consumer
is built the same way as a separate assertion that the current program
compiles; it plays no part in the comparison. `compat/consumer/modules.txt`
lists module paths, not versions, so a version bump doesn't touch it.

*Feature listing.* `internal/apisurface` loads a covered package with
`go/types` for one `GOOS`/`GOARCH` and writes one line per exported feature,
the way Go's own `api/*.txt` files do: a function with its signature, a type
with its kind, each exported struct field with its type, each method with
its receiver and signature, each constant with its type and value, each
variable with its type, and each interface as one line holding its whole
method set. The check produces the listing for the last release's tree and
for the code under check, per platform. A break is a line in the old listing
that isn't in the new one. A new line is never a break, so a new function, a
new type and a new field in a struct all pass with nothing declared. A
changed signature or field type removes the old line, a method added to an
interface changes that interface's line, and a name dropped from one
platform is missing from that platform's listing. A changed constant value is
a break because a program compiles the value in and compares what the library
returns with it. One package is covered, the module root, and the check reads
its import path from `go.mod`, so there is no list to keep. If that package is
missing from the code under check, every name it had at the last release is a break.

A failure prints `<import path>.<Name>` for each break (with `.Field` or
`.Method` where that is what broke) and says the change breaks niwa's
compatibility promise, naming the documentation page.

*Declaring.* `compat/breaking.txt` is a ledger with one line per broken
name: `<import path>.<Name>: <one sentence for the release notes>`, or
`<import path>.<Type>.<Member>: ...` for one field or method. The rules:

- *Identity.* A line is live when the whole line, name and sentence, is
  absent from the ledger's copy at the last release tag. A declaration
  therefore keeps applying to later pull requests until a release holds it,
  and stops by itself afterward.
- *One line per name.* Two lines with the same name are refused. To break a
  name again after a release held its line, replace that line with a new
  sentence; the new line differs from the tag's copy, so it is live. A line
  kept word for word isn't, and the check's message says the line shipped in
  that release and a new one is needed.
- *Pruning.* A line the last release holds does nothing. It may be deleted
  at any time, in any pull request, and the check's result doesn't change.
- *Type and member.* A line naming a type covers the type's own listing
  line and every field and method line of that type, so removing a type
  takes one declaration. A line naming `Type.Member` covers that member
  only. A line naming a function, constant or variable covers its one line.
- *No spare lines.* A live line that covers no break fails the check.

The check passes over a break a live line covers, prints the live lines it
used, and still fails on any other.

A declared rename also stops the tagged consumer from compiling, and a
compiler's error text is no key to a ledger line. So the check asks which
names the tagged consumer uses: it type-checks that copy against the last
release's own tree and collects every name of a covered package it refers to,
fields and methods included. A compile or vet failure is passed over when at
least one of those names is covered by a live line, and the output says so;
otherwise it fails the check, whatever the ledger holds. The listing stays
the comparison that names breaks, so an undeclared break in the same change
still fails even when the consumer's failure is passed over.

*Release notes.* `go run ./compat/check release-notes --notes <file>` reads
a file holding the draft notes, and the ledger's live lines against the
release before the commit being released. It fails when a live line's name
isn't under a `## Breaking changes` heading, naming each missing name, and
when live lines exist and the notes file is missing or empty. It is a
subcommand, not a shell script, so it is tested with `go test` like the
rest of the check. Checking the notes ahead of the tag is wiring, and part of
the follow-up pull request: two jobs in `prepare-release.yml` that the release
job `needs`. The first can only read. It runs `declared-breaks`, which prints
the live lines' names, on the release commit. The second holds the write token
GitHub asks for to show a draft, so it runs no code of niwa's: a script in the
workflow looks for those names in the draft and never prints its text. A test
runs that script on the subcommand's own cases.

#### Alternatives Considered

**An existing API differ** (`golang.org/x/exp/apidiff`, or `gorelease`):
rejected because its definition of an incompatible change is its own, not
the one the requirements state; `gorelease` doesn't fail a module below
version 1; neither builds a consumer or runs per platform; and it adds a
module to `go.mod`.

**A committed API listing updated in each pull request**, as Go's `api/next`
works: rejected because the pull request that breaks a name would also edit
the listing. Producing the old listing from the tag's tree leaves nothing to
edit.

**Declaring with `!` in the pull request title, or a label**: niwa's title
rule accepts `!` already. Rejected because a marker names no exported name,
so it would cover every break in the change, and neither a title nor a label
can be read from the release commit.

**A required check on the release commit for the notes**: rejected because a
check on a commit can't know which draft release it will ship under. The job
in `prepare-release.yml` has the tag as its input.

**Hold the notes to a raised Go version as well**: rejected as surplus. The
promise already says a rise isn't a break, and a gate on it would refuse a
release over a fact `go.mod` records by itself.

**A Go workspace file to build the consumer against the checkout**: rejected
because a workspace build never reads the module as a caller downloads it,
ignores the version the consumer requires, and so can't show that a module
in an empty directory builds with no `replace`.

### Decision 3: Where a published format's definition lives, and how the format check works

Resolved inline.

Three files become published formats: the session-state file
(`niwa.session-state/v1` and `/v2`, chosen per write from the content), the
lineage entry (`niwa.lineage.entry/v1`) and the session mapping, which has no
version member. A definition has to give each member's type and nested
shape, the required members and the values of closed ones; once shipped it
never changes, apart from a mark saying whether niwa still writes that
version.

Key assumptions:

- A session mapping needs a version to be published, not a version member.
  The file niwa writes today, with no such member, can be the first version.
- Objects, arrays, strings, numbers, booleans, required lists and
  enumerations are enough to describe the three formats.

#### Chosen: JSON Schema files in a directory of their own, limited to a subset niwa's own checker reads, with the marks in a separate index

Definitions live at `formats/<format>/v<N>.schema.json`, for `session-state`
(v1, v2), `lineage-entry` (v1) and `session-mapping` (v1). The `formats/`
directory holds the definitions, the index and sample files, and no Go file,
so it is not a package and adds nothing to the covered surface. It ships in
the module's download with the rest of the tracked files. Each is a JSON Schema
document using only `type`, `properties`, `required`, `enum`, `items`,
`additionalProperties` and `description`. `internal/formatdef` reads that
subset and refuses any other keyword, so a definition can't state something
the check doesn't enforce, and a program in another language can hand the
same file to any JSON Schema validator.

`formats/index.json` lists every definition with its format, its version,
the string a file of that version states (`null` for the unversioned
mapping) and a status of `written` or `read`. Keeping the mark in the index
is what lets a shipped definition stay byte-identical.

The session mapping is written as it is today. A mapping with no `schema`
member is version 1, its index entry states `null`, and it is marked
`written`; the check takes a mapping's version from the member's absence.
No command's output or file changes. The first change to what a mapping
holds publishes version 2, whose files state `niwa.session-mapping/v2` in a
`schema` member, and every version after it carries the member too. That
change, not this one, owes the test that the release before it reads a file
with the extra member. The top-level `description` of the version 1
definition gives a reader the rule, since a program may hold nothing but that
file: no `schema` member means version 1; when `schema` is present, check it
first, because the file is a later version. The guide says the same, and adds
that an older niwa rewriting a later mapping drops the members it doesn't
know, because it decodes the file into the fields it has and encodes those. A mapping that does
carry a `schema` member is held to the index like any other file, so one
stating an unpublished version fails by name. For a version marked `read`,
`formats/<format>/samples/v<N>/` holds committed sample files; session-state
v1 is the one such version today if niwa no longer writes it, and the
scenario table decides that from what the writers produce.

`internal/formatcheck` holds the part of the check that needs no history,
as Go tests the existing jobs run. It runs the writers
niwa's commands call against a temporary workspace through a table of
scenarios and collects every file in a published format. It fails, naming
the format and version, on a file stating a version the index doesn't list.
It validates each file against its version's definition and fails as an
incompatible change to a published version, naming the member, on an
unlisted member, a missing required member, a wrong type or a value outside
an enumeration. It fails when a member or enumeration value of a written
definition appears in no produced file, when a written version was never
produced, and when a produced file states a version marked `read`. It passes every
produced file and every sample through the reader niwa's commands read that
format with (the session-state parser and the mapping reader in
`internal/workspace`, the entry parser in `internal/lineage`), requires the
contents back, and compares each member's value with the file's. The mapping
reader is a plain JSON decode: it ignores a member it doesn't know and never
looks at `schema`. It isn't tightened here, since a stricter reader would
change what commands do with files they take today. Those
readers stay where they are; nothing is lifted out for an outside caller. The one
part that needs history is `compat/check formats-frozen`: it compares every
definition, and every index entry apart from its status, with the bytes at
the last release tag and fails on a difference or a deletion.

What a command does on meeting a later version doesn't change: the
session-state file keeps the rule it has, and the mapping and the lineage
entry keep today's behavior. Carrying the session-state rule over to them
would alter commands for versions that don't exist yet.

#### Alternatives Considered

**A `schema` member for the mapping now, with version 1 marked read-only**:
rejected for this feature. It changes a file every dispatch writes, needs a
frozen copy of the earlier reader to prove the earlier release still reads
it, and buys a version number for a format with one version. It also sits
against the requirement that commands behave as they did.

**Refusing to write over a later-version mapping or lineage entry**:
deferred with the member above, for the same reason.

**Go struct types as the definition**, compared with files by reflection:
rejected because the definition and the writer would be the same code. A
field renamed in the struct changes both and the check sees nothing.

**Full JSON Schema with a validator library**: rejected because it adds a
module to `go.mod` for a check and lets a definition use keywords whose
meaning niwa would then have to keep stable.

**Golden sample files only**: rejected because a sample can't say which
members are optional or what other values a closed member takes, so the
check couldn't tell an allowed difference from a break.

**The prose tables in the guides as the definition**, checked the way
`internal/clidoc` checks guide pages: rejected because the tables carry no
types or nested shape in a form a check reads, and a guide page gets edited
for wording, which a frozen definition can't be.

**A version in the mapping's file name**: rejected because the earlier
release finds a mapping at `<session id>.json`; a new name would hide new
files from it.

### Decision 4: What a calling program passes in, and the shape of the standing call

Resolved inline.

niwa's commands take the home directory, the environment, the standard
streams and, on some write paths, the path of the niwa binary from their own
process. The library may write to no stream of its caller, never exits, and
never looks for a niwa binary. The lock and the standing are the two calls
that read the account and the process themselves, so a caller can't point
them elsewhere. `internal/callerplace` works the standing out today, exports
stub variables for tests, and calls `internal/testhook`, whose
`niwa_functional` build reads `NIWA_TEST_*` variables. A caller sets build
tags for its whole build.

Key assumptions:

- None of the four answers reaches code that uses the niwa binary's path.
  The consumer's dependency test would catch a change that pulls one in.

#### Chosen: explicit arguments, no parameter for the lock's file or the standing's sources, and test hooks the command binary switches on

Every call that needs a workspace or an instance takes it as an argument;
nothing comes from the current directory.

An instance is named one way, in every call that takes one: `instancePath
string`, the absolute path of the instance's root directory. `LockInstance`,
`RemovalVerdict` and `SessionAuthority` all pass it through one function,
`workspace.InstanceRoot`, which canonicalizes it as the lock does,
finds the instance and its workspace with `workspace.FindInstance`, and
requires the instance found to be the path given. A relative path, a
directory inside an instance, a workspace root and a path where no instance
is are refused with `*Error` and the reason `not-instance-root`, before any
file of the workspace is read beyond finding the instance, and before any
child process or lock file. That reason is the library's own; the
commands spell an instance three ways (a bare name for `niwa reap`, any
directory inside it for `niwa authority check -C`, a path for the lock) and
have no single refusal to borrow. The strictness is there for the lock: its
file name is a hash of the canonical path, so accepting a directory inside
the instance would take a different lock from the one the commands take.
The workspace root is derived from the instance, so `RemovalVerdict` takes
no workspace argument.

The sessions listing reads niwa's registry itself, through the function the
commands use, from `$XDG_CONFIG_HOME` or the home directory. A caller
passes no registry, no path to one and no list of roots. A relative
`Workspace` in `SessionsOptions`, or a relative root passed to
`ReadLaunchRecords`, is refused with `workspace-unknown` rather than resolved
against the current directory. `ReadLaunchRecords` refuses an absolute root
that holds no workspace with the same reason: an empty list there would read
as a workspace with no launches. It doesn't ask that the root be registered.
A workspace that has launched nothing, and so has no launch store, gives an
empty list and no error. `CallerStanding` returns no error, so it
treats a relative root as no root: it works out the kind and names no
session.

The reads take a `context.Context` and stop when it ends; the command keeps its own
two-second limit on the authority check, the watchdog it runs under, and
passes a context that never ends, since a deadline there could change which
error it prints. It also passes the lookup that puts back a configuration an
interrupted refresh left aside; the library passes one that only looks, since
its reads write nothing, and gives an error when a refresh has moved or replaced
the configuration during the call. Warnings the command prints to
standard error are returned as a `Warnings` field of the result. A source
test holds that the exported package and the engines reference no
`os.Stdout`, `os.Stderr` or `os.Exit`.

The lock and the standing read the environment and the home directory
through the functions the commands use and take no parameter for either. So
the lock file is the one a niwa command run in the same environment would
use, `$HOME` included: a host started with another `HOME` gets the lock a
niwa command started that way would get. The
verdict read keeps reading what the command's read reads, the forge token
variables included, and the documentation lists them. No call needs the niwa
binary's path, so no parameter for it exists.

`LockInstance(instancePath, holderName)` writes the holder line as
`<name> (pid <N>)`, the form the commands' lines have. A name is refused
when it is empty, longer than 64 bytes, holds anything but printable ASCII,
or begins with `niwa` in any letter case, so a program can't present itself
as a niwa command. That refusal is an `*Error` with the reason
`holder-name-invalid`.

`CallerStanding(workspaceRoot, claim)` returns a struct with a kind (person,
identified agent, unidentified agent, unknown) and, for an identified agent,
the session. The placement is `callerplace.PlaceWithSessionRecord`, which
`niwa stop`, `retire`, `destroy`, `reset`, `cleanup` and `dispatch` use: it is
`Place`, and where `Place` finds an agent it can't identify that carries no
caller key, it also reads the agent's own session record. (`niwa release`,
`mode`, `observe arm` and the authority root binding use plain `Place`; a
session with no key would go unnamed through it.) `Claim` is a string type
with four constants, `ClaimNone` being the zero value. A value that is none
of the four narrows to unknown, so a misspelled claim can't leave a wider
standing than its caller meant. Narrowing is one function, `callerplace.Narrow`, over the
worked-out attribution and the claim, in the order person, agent, unknown;
it returns the worked-out value or something narrower, never wider.
`ClaimPerson` is the widest claim, so it never changes an answer, and its
doc comment says so.

A narrowed value must not be something another rule can raise.
`unattendedPerson` in `internal/cli` promotes exactly one attribution to a
person: kind unknown with the evidence `callerplace.EvidenceNoTerminal`,
when the account's configuration lists the command. If narrowing an agent
to unknown reused that evidence, or kept evidence a later rule might accept,
a claim could turn an agent into a person by way of unknown. So `Narrow`
writes a value of its own whenever it changes the kind: the evidence is the
constant `callerplace.EvidenceNarrowedByClaim` ("narrowed by the caller's
claim"), which no placement records, and the session is cleared. When the
claim doesn't change the kind, the worked-out attribution comes back
untouched. `unattendedPerson` keeps matching on `EvidenceNoTerminal`
exactly, and a test holds the pair together: for every attribution
`PlaceWithSessionRecord` can return and every claim, one that is none of the
constants included, `unattendedPerson(Narrow(place, claim))` with a
configuration that lists the command is a person only when the claim left
`place` unchanged and `place` was itself a person or the no-terminal
unknown. An agent whose caller claims unknown or person never comes back a
person. The
library's `CallerStanding` doesn't call `unattendedPerson` at all: that rule
names niwa commands, and the library has none. The exported `Standing` has
a `Narrowed` field so a caller needn't compare evidence text.

`internal/callerplace` stops importing `internal/testhook` and carries no
build constraint beyond operating system and architecture. Its stubs become
unexported fields set through one install function. Every functional-build
hook in `internal/testhook`, the ones the removal reads consult included,
stays inert until `testhook.Enable()` is called, and the only caller of
`Enable` and of the install function is a file in `internal/cli` built under
`niwa_functional`. The library never imports `internal/cli`, so a host
program's binary can't contain either call, whatever tags it is built with.

The order matters. Under `niwa_functional`, the removal hooks run a command
named by an environment variable (`RemovalBeforeStatus` and its siblings in
`internal/testhook`), and the verdict read passes through `internal/removal`,
which calls them. `testhook.Enable` therefore lands with the verdict call,
in the same change that first lets an outside program reach the removal
pass, and never after it. The `callerplace` half lands with the standing
call, which is the first exported code that reaches it.

#### Alternatives Considered

**An options struct carrying environment, home and streams for every call**:
rejected for the lock and the standing because a caller could then name
another home or environment, and so another lock file or a wider standing.

**Keep the hooks under the build tag and tell callers not to set it**:
rejected because the requirement is that no tag a caller can set changes the
answer, and a sentence in a guide isn't a control.

**A claim that names a session**: rejected by requirement. An identified
agent is only ever worked out, from the caller key or, for a session with no
key, from the agent's own session record.

**A diagnostics writer argument instead of returned warnings**: rejected
because a writer a caller forgets to pass silently drops warnings, and a
field can be added to later without changing a signature.

### Decision 5: How a check says it did not run

Resolved inline.

Each check and test this feature adds reports passed, failed or did not
run. Five conditions may stop one: no earlier release holds the outside
program or the definitions; the last release can't be fetched; a needed
program is missing; no pseudo-terminal can be opened for a standing test; an
agent session, or a process that could be one, is above every program a
standing test can start.
In CI, did not run is a failure unless
that check-and-condition pair is declared in a committed list, and the
first-release case has to stop applying with no edit. niwa's unit tests use
`t.Skip` today, which CI shows as a pass.

Key assumptions:

- GitHub Actions sets `CI=true` for every job, the release's dispatched run
  included.

#### Chosen: one helper, a committed list, and a first-release condition read from the tag's tree

`internal/checkrun` has `DidNotRun(t, check, condition)` for tests and
`Report(check, condition)` for the `compat/check` command, where the
condition is one of five constants: `no-earlier-release`,
`release-unfetchable`, `tool-missing`, `no-pty`, `session-above`. It
prints `<check>: did not run: <condition>`. A check name says which part
didn't run. The compatibility command always builds the working tree's
consumer, so the name it reports under is `compat-last-release`, the
comparison with the last release, and never a name that reads as "the build
did not run". With `CI` set and the pair
absent from `compat/did-not-run.txt`, it fails the test (or exits non-zero); otherwise it marks
the test skipped (or exits zero). The tests this feature adds never call `t.Skip`
themselves, and a source test over their packages fails on one. No workflow
step for these checks has an `if:`.

The helper is the whole framework: one function pair, five constants, one
list file. It gets one test per condition, on the helper, plus the
first-release case run through each of the two checks that can raise it.
There is no test per check per condition.

`no-earlier-release` is raised only when no release tag among the commit's
ancestors has `compat/consumer/go.mod` (for the compatibility check) or
`formats/index.json` (for the frozen-definition comparison) in its tree. The
list declares exactly those two pairs, `compat-last-release` and
`formats-frozen` each with `no-earlier-release`. Once one release's tree holds the
file the condition can't arise again, so the declaration is inert with no
edit; a later release tag that lacks the file is a plain failure. A checkout with no tags raises `release-unfetchable`, which nothing
declares, so the CI job has to fetch tags.

#### Alternatives Considered

**The functional suite's skip accounting**: rejected because these checks
are Go tests outside that suite, and two of them need history and tags its
jobs don't fetch.

**Reading `go test -json` in CI for skipped tests**: rejected because it
would catch every skip in niwa, the existing ones the requirements leave
alone included, or need a second list of the tests it applies to.

**A first-release exemption tied to a version number**: rejected because it
needs an edit when the number moves and is wrong in one direction or the
other on a guess.

**A `no-instance-lock` condition and a build for a platform niwa doesn't
release for**: dropped. The lock tests run where a lock exists, the
not-supported outcome is tested by calling the other platforms'
implementation directly, and the promise names only the platforms niwa
publishes a binary for.

## Decision Outcome

### Summary

niwa gains one importable package. The root package `niwa` has six calls: the
sessions listing, launch records, the removal verdict, a session's
authority, the instance lock, and the caller's standing. The compatibility
promise covers that one import path by name while the module stays at
version 0; everything under `internal/` and `test/` is outside it. The three
published file formats are definitions under `formats/`, which holds no Go
code.

The sessions call reads the registry as the command does and can be
narrowed to one workspace. The three calls that act on an instance name it
the same way, by the absolute path of its root.

To give the command and the library one implementation, the code that
assembles each answer moves out of `internal/cli` into engines that don't
import cobra. An engine returns the document the command prints and owns its
encoder. The command prints it; a library result wraps it, exposes a
read-only projection as fields, and writes the same bytes from `WriteJSON`.
Results are structs niwa constructs, so a field added later, such as one on
each verdict reason, changes no caller.

Two checks hold the promises. Both are commands and tests a person can run
in a clone; a workflow that fetches history and tags runs them once the
follow-up pull request wires it in. The compatibility check builds the last
release's copy of `compat/consumer` against the checkout through a local
module proxy, and compares a per-platform listing of the package's exported
features with the same listing made from the last release's tree. A missing old line is a
break unless `compat/breaking.txt` names it in a line added since that
release. The format check has niwa's own writers produce the three files,
validates them against JSON Schema definitions in `formats/`, compares the
definitions with the last release's bytes, and puts every version through
niwa's own reader. The history-dependent halves run from one command;
the rest are ordinary tests. All report "did not run" through one helper that fails in CI
unless the case is declared. A third subcommand refuses draft release notes
that omit a declared break. Joining the checks a release commit needs green,
and running the notes check ahead of the tag, are the follow-up pull
request's work.

The library reads its caller's standing and the lock file's location from
the process and the account, with no parameter for either. Test hooks that
change those reads are switched on only by the command package's functional
build, which a host program can't link.

### Rationale

The decisions lean on one fact: niwa constructs everything a caller
receives. That is what lets the surface be small (one package, structs and
functions, no interface to implement), what makes "a missing old line" a
complete definition of a break, and what lets added fields pass with no
special case in the check. Moving the engines out of the command package
serves three needs with one change: one implementation, equal JSON, and a
caller's build with no cobra in it. Reading the old side of every comparison
from the release tag, the consumer, the feature listing, the ledger and the
definitions alike, means no pull request can edit what it is compared
against, and makes both the first-release case and a declaration's expiry
facts about history instead of flags someone maintains.

## Solution Architecture

### Overview

```
  outside program                 niwa command
        |                              |
  niwa (root pkg)               internal/cli (cobra)
        |                              |
        +--------------+---------------+
                       |
   internal/sessionlist   internal/authcheck   internal/removalpass
   internal/instancelock  internal/callerplace internal/enginebase
                       |
   internal/workspace, removal, authority, lineage, config, filelock, ...
```

The exported package and the command package sit side by side over the
same engines. Neither imports the other. `formats/` isn't in the picture:
it holds files, not code.

### Components

**Engines (new internal packages, moved from `internal/cli`).**

- `internal/enginebase`: the home-directory seam, the registry read
  (`loadRegistry`, `groupRegistryRoots`), the launch-description lookup
  (`dispatchLaunchSpec`), the session-id check, instance-name validation, and
  the error type that carries a refusal's reason value. It imports
  `internal/config`, `internal/filelock`, `internal/clidoc`,
  `internal/agent`, `internal/agentplan`, `internal/jobstate`,
  `internal/scrub` and `internal/buildinfo`, none of which reaches
  `internal/workspace`. Two shared seams can't live here because their types
  are `internal/removal`'s, which imports `internal/workspace`: the read of
  whether a session is live (`sessionState`), which moves to
  `internal/sessionlist`, and the process listing (`listProcessesFunc`),
  which moves to `internal/removalpass`. `removal.RecordStoreRoot` doesn't
  move.
- `internal/instancelock`: the instance lock (`tryInstanceLock`,
  `takeInstanceLock` and the holder line), with `InstanceLockPath` moved
  from `internal/workspace` and a forwarder left behind. `internal/filelock`
  gains a typed `*HeldError{Holder}` that unwraps to its existing
  `ErrLockHeld`.
- `internal/sessionlist`: `listSessions` and its closure, the row types and
  the encoder for the `niwa sessions --json` document. Its entry point reads
  the registry through `internal/enginebase`, optionally keeps one root, and
  lists. The closure is about 84 declarations and 1,080 lines of
  `internal/cli`, and it isn't self-contained: it reaches seams other
  commands share and tests replace (`userHomeDir`, `sessionState`,
  `dispatchLaunchSpec`). Each such seam moves once, to the package that owns
  it after the move, and `internal/cli` and its tests reach it there; none
  is copied. One of the seams in that closure, `idleGraceWarnOut`, is a
  package variable that defaults to `os.Stderr`. It can't move as it is,
  since no engine may name the process's streams: the code that warns takes
  a writer from its caller, the command passes its standard error, and the
  library passes a buffer whose lines come back as `Warnings`.
- `internal/authcheck`: the session check, the reader the binding rule binds
  against, policy loading, grant resolution, the reading of a launch's
  permission mode, and the one entry point the command and the library ask.
  The `niwa authority check --json` document and its encoder stay in
  `internal/authority`.
- `internal/removalpass`: the whole removal pass, unsplit, with the verdict
  document's types and its encoder. Its scope gains an optional held lock.
  It already takes a context; the programs it starts are started under it
  and killed when it ends, and it drops the response-file variable from
  their environment as the command's start-up does.
  The pass's warnings go to a writer: the command's standard error for the
  command, a buffer for the library. The niwa version the pass stamps comes
  from one function in `internal/enginebase`: the command's build version
  when niwa is the main module, and niwa's own module entry in the build
  information otherwise, written in the same form, so a host built against
  a release stamps what that release's binary stamps.

`internal/cli` keeps every cobra command, flag handling, the
`--session-role` filter, refusal documents, exit statuses and the watchdog
wrapper.

**Exported package.**

- `niwa` (module root): `sessions.go`, `launch.go`, `verdict.go`,
  `authority.go`, `lock.go`, `standing.go`, `errors.go`, `doc.go`.

**Published definitions.**

- `formats/`: the definitions, the index and the samples. No Go file.

**Checks and their support.**

- `internal/checkrun`: the did-not-run helper.
- `internal/apisurface`: the feature listing.
- `internal/formatdef`: the reader and validator for the JSON Schema subset.
- `internal/formatcheck`: the format check's tests that need no history.
- `compat/check`: the command with the `compatibility`, `formats-frozen`,
  `release-notes` and `declared-breaks` subcommands, with `compat/breaking.txt` and
  `compat/did-not-run.txt`.
- `compat/consumer`: the outside program, with `modules.txt`, the list of
  modules its build may compile packages from.

**CI wiring (follow-up pull request).** A workflow that runs the two
checks with history and tags, the jobs in `prepare-release.yml` that run the
two checks and look for the declared breaks in the draft ahead of the tag, and
the two checks' lines in the list of checks a release commit needs.

**Documentation.** `docs/guides/library.md` is the promise's page, with a
section for niwa's contributors: how to add a field to an exported struct,
an exported function and a version of a published format, that changing an
exported constant's value is a break, how to choose between a field and the
"document only" list for a new document member, how to declare a break, and
how to run the checks by hand. The choice has a rule: a member a program needs
to act on the answer correctly gets a field; one that only describes the
document may be listed, with its reason beside it.

### Key Interfaces

The root package:

```go
func ListSessions(ctx context.Context, opts SessionsOptions) (*SessionList, error)
type SessionsOptions struct{ Workspace string } // a registered root; empty: every one

// WriteJSON writes the listing as `niwa sessions --json` prints it. A listing
// of every registered workspace equals the command's document, run by the same
// account in the same environment. A listing of one workspace is the command's
// document without the other workspaces' entries and sessions, so it equals
// the command's only when no other workspace is registered.
func (l *SessionList) WriteJSON(w io.Writer) error
type SessionList struct {
    Workspaces []ListedWorkspace
    Sessions   []Session
    Warnings   []string
    // unexported: the document `niwa sessions --json` prints
}
type ListedWorkspace struct {
    Root  string
    Names []string // the names registered for Root, without any niwa can't print
    State string
}

func ReadLaunchRecords(ctx context.Context, workspaceRoot string) (*LaunchRecords, error)
type LaunchRecords struct {
    Records []LaunchRecord // ordered by dispatch id
    Unread  []UnreadRecord // ordered by name
}
type LaunchRecord struct{ DispatchID, Instance, Agent, SessionID string }
type UnreadRecord struct {
    Name, Reason string // Reason is one of the Unread constants
    LaterNiwa    bool
}
const (
    UnreadName       = "name"
    UnreadFileChecks = "file-checks"
    UnreadTooLarge   = "too-large"
    UnreadMalformed  = "malformed"
    UnreadLater      = "later-version"
    UnreadFailed     = "read-failed"
)

// instancePath, in the three calls that take one, is the absolute path of the
// instance's root directory; anything else is refused as not-instance-root.
func RemovalVerdict(ctx context.Context, instancePath string,
    opts VerdictOptions) (*Verdict, error)
func (v *Verdict) WriteJSON(w io.Writer) error
type VerdictOptions struct{ Lock *InstanceLock } // nil: read as the command does

// Verdict is the removal answer for one instance. The instance is safe to
// remove only when RemovalAnswer is AnswerRemoved. Empty Reasons doesn't say
// so: a read that ended before it judged the instance has none either, and
// then Reached is false.
type Verdict struct {
    Instance      string
    Verdict       string // "keep" or "reap"
    Reached       bool   // false: the read ended before it judged the instance
    RemovalAnswer string // AnswerRemoved, AnswerHeld or AnswerCouldNotCheck
    Gone          bool   // not reached: the instance was removed meanwhile
    OutOfTime     string // not reached: what ran out of time
    Reasons       []Reason
    // LookupsStopped is why the call stopped asking GitHub about pull requests
    // with a branch still unchecked: "rate-limit", "credentials" or "limit",
    // the 300 requests one call may send. Nothing is kept between calls, so a
    // program asking about many instances has to stop by itself, where one
    // `niwa reap --verdict-only` over the workspace stops for all of them.
    LookupsStopped string
    Warnings       []string
    // unexported: the document `niwa reap --verdict-only --json` prints
}
const (
    AnswerRemoved       = "removed"
    AnswerHeld          = "held"
    AnswerCouldNotCheck = "could-not-check"
)
type Reason struct{ Check, Answer, Evidence string } // fields may be added

// SessionAuthority answers what a session holds. The session id is the
// caller's word for which session it asks about. When it comes from
// CallerStanding, that answer's Evidence says how the session was named: by
// its caller key, or by the agent's own session record. The record is weaker
// evidence, since any program under the same account can write one.
func SessionAuthority(ctx context.Context, instancePath, sessionID string,
    opts AuthorityOptions) (*Authority, error)
func (a *Authority) WriteJSON(w io.Writer) error
type AuthorityOptions struct{ Points []string } // the command's --point values
type Authority struct {
    State, Reason, DispatchID, Level string
    Grant  []Grant
    Points []PointAnswer
    // How the session was last launched. They grant nothing, and empty means
    // "not known", never "no limit".
    PermissionMode, PermissionModeSource string
    // unexported: the document `niwa authority check --json` prints
}
const ( // Authority.State
    AuthorityBound          = "bound"
    AuthorityRecordUnusable = "record-unusable"
    AuthorityNotDispatched  = "not-dispatched"
)
type Grant struct {
    Authority            string
    Sources              []string
    Reason, ReasonSource string
    Since                time.Time // zero: not known
    SinceAtOrBefore      bool
}
type PointAnswer struct {
    Point, Decider, Source              string
    AuthorExclusion, Refused, MayPassOn bool
}

func LockInstance(instancePath, holderName string) (*InstanceLock, error)
func (l *InstanceLock) Release()
type LockHeldError struct{ Holder string } // errors.Is(err, ErrLockHeld)
var ErrLockHeld, ErrLockUnsupported error

func CallerStanding(workspaceRoot string, claim Claim) Standing
type Claim string // ClaimNone, ClaimPerson, ClaimAgent, ClaimUnknown
// ClaimPerson is the widest claim, so it never changes an answer. A value
// that is none of these counts as ClaimUnknown.
type Standing struct {
    Kind              StandingKind
    Session, Evidence string
    Narrowed          bool // the claim changed Kind; Session is then empty
}

type Error struct {
    Reason string // the matching command's reason value, or one listed below
    Err    error
}
```

Five reasons are the library's own, for refusals no command's JSON output has
a word for. They are listed in the doc comment of `Error` and in the guide,
and aren't added to the words `internal/clidoc` holds, which are the
commands':

| Reason | Refused |
|--------|---------|
| `not-instance-root` | an instance path that isn't the absolute path of an instance's root |
| `session-id-invalid` | a session id that isn't a lowercase UUID |
| `holder-name-invalid` | a holder's name `LockInstance` doesn't accept |
| `lock-other-instance` | a lock passed to `RemovalVerdict` that was taken on another instance |
| `lock-released` | a lock passed to `RemovalVerdict` after its release |

Any other error the command gives no reason value for carries `failed`, the
commands' own word for an error without one.

`Verdict`'s fields for the outcome are never on the "document only" list: the
verdict, reached, the removal answer, gone and out-of-time members of the
document each have a field, and the projection test refuses an entry for any
of them. The command prints an instance it didn't finish judging as a keep,
not reached, with the removal answer `could-not-check` and no checks. The
library returns exactly that, with a nil error. It returns an error and no
verdict where the command prints no document: no unit to judge for the
instance, or invalid removal settings. A context that ends before the answer
is an error too, though the pass itself would report an unreached instance.
The read's own limits, one for its setup and one per instance, apply as they
do for the command.

`ListSessions` reads the registry through `internal/enginebase`, with the
function the command uses, so a caller passes none and `Names` comes from the
registry. A `Workspace` that is relative, or that isn't registered when both
paths are compared in canonical form, is refused with the commands'
`workspace-unknown`.

Text leaves the package through one function in `internal/enginebase`,
which applies the scrubbing `niwa reap` applies to its own errors
(credentials redacted, terminal escapes removed) and a length limit. It
covers every error message, every warning, and the free text that came from
a file or a child process: record names, holder lines, version labels,
evidence. Paths, ids and instance names come back as they are, except a
verdict's instance name, which the verdicts document already holds cleaned
and cut to 80 characters. A result
struct may gain a slice or map field later, so the documentation tells
callers not to compare results with `==`.

Import direction is fixed: `internal/instancelock` imports `filelock` and
nothing of niwa's above it, `internal/enginebase` imports only the packages
listed under Components, none of which reaches `internal/workspace`,
`internal/removal` or an engine, and the engines import
`internal/enginebase` and, where they need them, `internal/workspace` and
`internal/removal`. `internal/removalpass` may import `internal/sessionlist`,
for the liveness read, and never the reverse.

Every exported call may be made from several goroutines at once, on one
instance or on several. What a call needs while it runs is in its own pass
scope, and no call assigns a package variable: the ones the engines read are
fixed tables, or seams only tests set, before any call. `LockInstance` opens
the lock file afresh each time, so a second take in one process is refused
with `*LockHeldError` exactly as another process's is, without waiting.
`Release` returns nothing; the first call lets the lock go and every later one
does nothing, even once someone else holds the lock.

An `*InstanceLock` may be shared between goroutines. Verdicts asked under one
lock run one after the other, and a `Release` made meanwhile waits for the one
running; a verdict still waiting its turn then returns `lock-released`. Every
other returned value is finished when the call returns, and `WriteJSON` only
reads it, so goroutines may share one while none of them changes a field.

Overlapping calls meet each other as separate niwa processes would. A verdict
asked without a lock looks at the instance's lock for a moment, and where an
over command is configured it tries to take it. So a `LockInstance` made at
that moment can be refused with a holder line that is empty or left by a
process that was killed, and one of two overlapping verdicts can report the
lock as held. A program that wants neither takes the lock first and passes it
to the verdict.

`SessionAuthority` takes the instance to check the session against, the
session id, and the decision points to answer. Its document equals the
command's when the command's `-C` is the instance's root. A session id that
isn't a lowercase UUID is refused, with `session-id-invalid`, before it is
used in a path; the command refuses it too, in words on standard error with
no document, so it has no reason value to borrow. `StandingKind`
is a string type with one constant per kind. The other types not spelled out
above (`Session`, `Grant`, `PointAnswer`) are plain structs of strings,
numbers, booleans, times and slices of the same, one field per member of the
document they project.

`LaunchRecord` has no field for the launch environment or settings, so the
caller key can't be returned. An `UnreadRecord`'s reason is one of a fixed
set of words, never text from the file. `LockInstance` has four outcomes: a lock; a
`*LockHeldError` with the holder line, cut to 256 bytes with control
characters replaced; `ErrLockUnsupported`; any other error. It sits on `filelock.TryFileLock` directly, because the command's own
helper turns an unsupported platform into a silent success. `RemovalVerdict`
checks a passed lock for the same canonical instance path and for not being
released before any read runs, returns `lock-other-instance` or
`lock-released` otherwise, and holds the
lock's mutex for the pass so `Release` can't run in the middle of it.

The index, `formats/index.json`, with one entry shown (`states` is null
because a session mapping has no version member):

```json
{"formats": [
  {"format": "session-mapping", "version": 1, "states": null,
   "file": "session-mapping/v1.schema.json", "status": "written"}
]}
```

The ledger, `compat/breaking.txt`, one line per name:

```
github.com/tsukumogami/niwa.ListSessions: renamed to Sessions; the result is unchanged.
```

The did-not-run list, `compat/did-not-run.txt`, one pair per line:

```
compat-last-release no-earlier-release
formats-frozen no-earlier-release
```

### Data Flow

*A library call.* `niwa.RemovalVerdict` checks the instance path and any
passed lock, builds a pass scope for the one instance in verdict-only mode
and calls the pass through `internal/removalpass`. The pass reads what the
command's read reads and runs what it runs: git, the other programs the read
uses, and the commands the workspace configures for the read. It returns the
verdict document and the buffered warnings. The call projects the document
into `Verdict` and keeps it for `WriteJSON`. A refusal comes back as
`*niwa.Error` carrying the reason value the command's JSON would carry, or
one of the library's own. The
sessions and authority calls follow the same path through their engines and
write nothing. Launch records are read with the existing strict reader, one
file at a time; a file that doesn't parse, or whose schema is later than the
reader knows, goes to `Unread` with its reason and doesn't fail the call.

*The compatibility check.* `compat/check compatibility` runs in a clone with
full history and tags, by hand or, once the follow-up pull request lands, in
a workflow. It builds the working tree's consumer against the checkout, then
resolves the last release tag. If no release among the commit's ancestors
holds a consumer, it reports `compat-last-release: did not run:
no-earlier-release` through the helper and stops. Otherwise it builds the
tagged consumer against the checkout, produces both feature listings per
platform, subtracts the ledger's live lines, and fails naming what is left. A
failed build of the tagged consumer fails the check too, unless that copy
uses a name a live line covers.

*A release.* The person cutting it drafts the notes as a draft release. The
`release-notes` subcommand, given the draft's text in a file, compares it
with the ledger; a declared break missing from "Breaking changes" fails it.
Until the follow-up pull request lands, that person runs it by hand. After
it, `prepare-release.yml` makes the same comparison before the release job
starts, and the release job requires the two library checks green on the release commit
before it tags.

## Implementation Approach

The order is a walking skeleton: the first phase gets one answer all the way
from an outside program through the module, with both checks in their
thinnest form, and each later phase adds to that path. An engine leaves the
command package in the phase that first needs it, checked against the
commands' output recorded before the move.

The phases land in one pull request whose checks are commands and tests that
pass in a clone. A second pull request wires them into the workflows.

### Phase 1: The sessions listing, end to end

`internal/enginebase` and `internal/sessionlist` move, with the seams their
closure shares with other commands. `ListSessions` lands with
`compat/consumer` calling it. `compat/check compatibility` serves the
checkout from the module proxy, builds the consumer for each release
platform and reports the comparison it can't make yet. `internal/checkrun`,
the declared list, `internal/formatdef`, and the session-state file's
definitions with the test that holds a written file to them come with it. A
fixture builds the workspace the equality tests share: a running and a
stopped dispatched session in separate instances, one niwa keeps and one it
would remove, with a command configured for the verdict read, registered
under two names beside a second workspace. The three commands' output on it
is recorded before anything moves.

Deliverables:
- `sessions.go`, `errors.go`, `internal/enginebase/`, `internal/sessionlist/`
- `compat/consumer/`, `compat/check/`, `compat/did-not-run.txt`,
  `internal/checkrun/`
- `internal/formatdef/`, `internal/formatcheck/`, `formats/`
- the first version of `docs/guides/library.md`

### Phase 2: The instance lock and the removal verdict

`internal/instancelock` and `internal/removalpass` move, and `filelock` gains
its typed held error. The one function that resolves an instance path lands
here, with its refusal. `testhook.Enable` lands in this phase, in the change
that first lets an outside program reach the removal pass, with the test that
builds the consumer under `niwa_functional` and shows that no hook's command
runs. The race-detector test that overlaps the calls starts here, with the
sessions listing, the lock and the verdict; each later call joins it in the
phase that adds the call.

Deliverables:
- `lock.go`, `verdict.go`, `internal/instancelock/`, `internal/removalpass/`
- the `internal/testhook` switch

### Phase 3: Authority, launch records and standing

`internal/authcheck` moves. `callerplace` loses its `testhook` import and
gains `Narrow` and `EvidenceNarrowedByClaim`, with the test that no narrowed
standing is promoted. Standing tests run under a pseudo-terminal, from inside
a dispatched session, and under the functional build tag.

Deliverables:
- `authority.go`, `launch.go`, `standing.go`, `internal/authcheck/`

### Phase 4: The comparison with the last release, and the ledger

`internal/apisurface`, the build of the last release's consumer, the covered
list, the ledger and the `release-notes` subcommand. The tests build
throwaway repositories with release tags and inject each kind of break, each
compatible change (an added struct field, a raised Go version and a raised
dependency among them) and a declared break.

Deliverables:
- `internal/apisurface/`, `compat/breaking.txt`

### Phase 5: The remaining published formats

The session mapping's and the lineage entry's definitions, their samples and
the scenario table, the reader-before-writer test over niwa's own readers,
and the `formats-frozen` subcommand. No file niwa writes changes, and no
reader is exported.

Deliverables:
- the rest of `formats/` and `internal/formatcheck/`

### Phase 6: Did-not-run and documentation

The helper's five conditions tested, the source test that no new test skips
another way, and `docs/guides/library.md` complete: the ten things the
requirements list, the contributors' section and the hand-run commands among
them. It says the workflow wiring comes in the follow-up pull request.
Pointers from the session-state and lineage guides lead to the definitions.

Deliverables:
- the guide page and the two guide edits

### The follow-up pull request

The repository's verification map reserves workflow and release-script paths
for a check a person attends, so the wiring is kept out of the first pull
request. It comes in two, the checks' workflow and then the release's jobs,
which this document calls the follow-up pull request. No person does that check
before they merge: an agent session other than the author's reviews each one,
and each pull request says that no person has checked it. Together they hold:

- a library-checks workflow that fetches full history and tags and runs
  `compatibility`, `formats-frozen` and the tests of `internal/formatcheck`,
  with no path filter and no step or job under a condition. The format tests
  run here as well because niwa's test workflow starts only on the paths it
  lists, and `formats/**` and the text files under `compat/` aren't among
  them, so a change to a definition alone would run no format test;
- two jobs in `prepare-release.yml`, which the release job needs: one runs
  the two checks on the release commit and lists the declared breaks, and one
  looks for them in the draft release's body;
- the two checks' entries among those a release commit must have green;
- the guide's sentence on where the checks run.

It satisfies the acceptance criteria the first pull request can't: a release
refused ahead of the tag (AC34, whose comparison the first pull request
builds and tests), the checks running on a pull request that changes only
the consumer, a definition or a check's files (AC51), the required checks
(AC52), and the workflow half of the rule against conditional steps (AC56).
Every other criterion is the first pull request's. Until the follow-up
merges, no workflow runs either comparison with the last release or the
notes check. niwa's existing test jobs do run the checks' own tests and the
format tests that need no history, on a change to a path they start for.
Nothing in the first pull request depends
on the follow-up.

## Security Considerations

The library gives a program in another module the reads niwa's commands
already give any process running as the same account. It adds no network
listener, no new credential and no new privilege. The risks are in what a
host program could claim, hold or trigger through it, and in the two checks,
which build code from the repository's history.

**Standing.** A host program could try to read as a person when an agent
runs it. The standing is worked out from the process's environment,
ancestors, terminal and account, the caller key is matched against session
mappings by hash as it is today, an agent with no key is named through its own
session record as the stop and removal commands name it, and the claim goes through one narrowing
function that returns the worked-out value or a narrower one. A narrowed
standing carries its own evidence value and no session, so the rule that lets
a listed command run with no terminal can't raise it to a person. There is no
parameter for the environment or home directory, no exported variable, and
no interface a caller could implement to feed the placement. The functional
test hooks, which can stop the ancestor walk or fake a terminal, are inert
unless switched on by a file in the command package that a host can't link;
a test builds the consumer with the `niwa_functional` tag and the hook
variables set and requires the same answers. The standing is advisory in the
way the commands' own placement is: a host must not treat `person` as proof
that a person is present, and the documentation says so. Residual: the standing is as
strong as the commands' own. A process that an agent starts through
something that detaches it from the agent's process tree and strips its
environment reads the way it does when it runs a niwa command. This design
doesn't change that, and the documentation says a caller's standing is
niwa's reading, not proof.

**The lock.** A host program holding an instance's lock stops `niwa resume`
and removal on that instance for as long as it lives. That is the feature,
and any process of the account could already take the same advisory lock
directly, so the library grants nothing new. What it must not do is mislead:
the holder name is refused when it begins with `niwa` in any letter case,
is empty, is longer than 64 bytes or holds anything but printable ASCII, so a refusal message can't be
made to look like a niwa command or carry terminal escapes, and the process
id in the holder line is written by the library. The holder line read back from another holder's file is cut to 256 bytes
and has control characters replaced before it is returned. The lock file's
path comes from the home directory, resolved as the commands resolve it
(from `$HOME`), and the canonical instance path. A host started with a
different `HOME` therefore takes a lock no niwa command in the normal
environment contends for, exactly as a niwa command started that way
would; exclusion holds between processes that agree on `HOME`, and the
documentation states it. The lock is
released by the kernel when the process ends.

**The verdict runs things.** Asking the verdict runs git and the other
programs the command's read runs, and the commands the workspace's own
configuration names for the read, with the host's whole environment, forge
token variables included. A host that asks the verdict for a workspace it doesn't
trust is running that workspace's configured commands, exactly as a person
running `niwa reap --verdict-only` there would be. The library adds no path
that skips a check the command makes before running them, because it calls
the same pass, and the pass's git calls keep the hardening they have today
(repository hooks and the file-system monitor disabled). Ending the
call's context kills what it started. The documentation states what the call runs and reads, so a
host's author can decide where to call it. The pass may make a scratch
directory under the home directory and remove a mark, as the command does.
The other reads write nothing, and a test holds that by comparing the
workspace and home trees before and after.

**Data exposure.** A launch record on disk holds the launch environment,
caller key included. The exported `LaunchRecord` has four fields and none
for environment or settings, and the "document only" list for the projection
test can't name them because launch records have no `WriteJSON`. The
sessions, verdict and authority documents carry what the commands print,
which already includes local paths and session ids; a host that forwards
them off the machine does so on its own decision. Returned warnings can
contain paths. A test searches the consumer, the definitions, the samples
and the guide for home paths, the running account's name, and ids outside
the fixtures' fixed list.

**Untrusted files.** The engines parse files a workspace holds, which
another program may have written, with niwa's internal readers. Anything that
doesn't parse gets the outcome the commands give it, and nothing panics on a
file's contents, except that a configuration file nested too deeply for the
TOML parser ends the process (tsukumogami/niwa#1790). Session ids and instance paths are checked before they are
used. Launch records are read only from a regular file of at most one
mebibyte, checked on the opened file. Reasons for unread records are
fixed words, so a parser's error text can't carry a file's contents, the
caller key included, out to a caller. Everything else that reaches the
caller as text (error messages, warnings, record names, version labels,
evidence) passes through the scrubbing the removal command applies to its
own errors, which redacts credentials and removes terminal escapes, and is
cut to a fixed length. A test plants a token and an escape sequence in a
record, a holder file and a child's error output, and requires that neither
comes back from any call.

The session a standing names is looked up under the workspace root the host
passed, so it is only as trustworthy as that root; the kind can't be
widened by it. A session-state file of a later version is left alone, as the
commands leave it today, so a file crafted with a high version can make niwa
refuse a write but not overwrite or move anything.

**The checks.** The compatibility check builds and vets the consumer
from the last release tag and from the pull request. `go build` and `go vet`
compile and analyze; with cgo off and no generate step they don't run the
code. The check's own test code does run, as every test in a pull request
does. The follow-up's workflow has a read-only token, no secrets, and actions
pinned by commit. The local module proxy serves only niwa's own module, from
tracked files in a temporary directory, into a module cache made for the
run and removed with it; the checksum database is bypassed
for that one module path and stays in force for every dependency. The
follow-up's job that reads the draft is the one place a write-capable token is
used: it runs only on a maintainer's dispatch of `prepare-release.yml`, checks
out nothing, and runs only the script the workflow holds. The tag, the draft's
body and the declared names reach that script through the environment or a file,
as text it searches, never as commands. The draft can hold what isn't public
yet, so the script prints only the missing names.

**Weakening the checks.** A pull request can add a ledger line, a
did-not-run pair, or an entry in the covered list or the index. Each is a
one-line change in a file whose only purpose is that exemption, so it is
plain in review; a ledger line is also forced into the release notes, and a
live line that matches no break fails. A test holds `compat/did-not-run.txt`
to pairs made of a known check name and one of the five conditions. Removing
a line from the covered list or the index isn't a quiet way out: both are
compared with their copies at the last release tag, and a package or
definition that was there and is gone fails. The first-release case can't
be brought back by deleting the consumer in a later release, because the
condition is raised only when no earlier release ever held it. A pull
request can still edit the checker or the workflow itself; review is the
control there, as for any workflow. A status moved from `written` to `read`
passes the frozen comparison, but the produce step fails if niwa still
writes that version. The consumer builds run with `GOTOOLCHAIN=local`, and
the `release-notes` subcommand matches ledger names as fixed strings.
Resolving the last release from tags means someone who can push a tag can
change what the checks compare against; pushing tags already requires write
access to the repository.

No dimension is left as not applicable: the design handles external input
(workspace files), runs programs (the verdict), touches permissions (the
lock, the standing), depends on the toolchain and CI, and returns local
data.

## Consequences

### Positive

- An outside Go program gets niwa's answers with one `require` line, and the
  bytes it can write are the command's bytes because one encoder writes
  both.
- The promise is one package of structs and functions. Additions never need
  a declaration, and the check that enforces the rest is a set difference a
  reader can follow.
- The reads take a context, so a host can bound them; the commands' own
  time limits stay where they are.
- No pull request can edit what it is compared against: the consumer, the
  old feature listing, the ledger and the definitions are all read from the
  release tag.
- A format change now fails until its definition and reader exist, which is
  the order that failed twice by hand.
- `internal/cli` loses several thousand lines of logic that never belonged
  beside the commands, and the engines become testable without cobra.

### Negative

- The engine moves are large mechanical changes that touch roughly 130 test
  files and collide with any other work in `internal/cli` while they are
  open.
- Each result field is written twice, once in the document and once in the
  projection, and the typed fields are a view: changing one doesn't change
  what `WriteJSON` writes.
- A caller's build compiles the whole removal pass, the acting half
  included, though no exported call reaches it.
- A caller gets no building blocks below the six answers, and no Go function
  that parses a published format.
- The feature listing and the schema subset are two small tools niwa now
  maintains.
- Until the follow-up pull request merges, the comparisons with the last
  release and the notes check run only when a person runs them.
- The follow-up's notes job reads a draft release, so it needs a token
  that can write, and a release cut by some other route skips it.

### Mitigations

- The moves land one engine at a time, each in the phase whose call needs it
  and each checked against command output recorded before the move.
- The projection test fails for a document member that is neither projected
  nor listed as document-only, so the two can't drift silently.
- A test over the consumer's build holds the list of modules it compiles, so
  a heavier import shows up as a failed check.
- More packages can join the covered list later at no cost to existing
  callers.
- Both tools are standard-library code with their own tests, and the old and
  new listings are always made by the same toolchain in the same run.
- The follow-up puts the required checks and the notes job in
  `prepare-release.yml`, the only route niwa's releases take.
