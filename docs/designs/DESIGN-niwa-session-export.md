---
schema: design/v1
status: Planned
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
  niwa exports two packages and promises compatibility for exactly those
  import paths while the module stays at version 0: the module root, with
  six calls (sessions listing, launch records, removal verdict, session
  authority, instance lock, caller standing), and formats, with readers and
  JSON Schema definitions for the session-state file, the session mapping
  and the lineage entry. The engines behind the commands move from
  internal/cli into cobra-free internal packages that both the commands and
  the exported calls use, so the two can't drift. A compatibility check
  builds the outside program as it stood at the last release against the
  change and compares a per-platform listing of exported names, with a
  ledger for declared breaks that the release notes must carry; a format
  check validates what niwa writes against the published definition of its
  version. A check that can't run says so through one helper and fails in
  CI unless that case is declared.
rationale: |
  Naming two packages keeps the promise small enough to hold at version 0
  and lets internal packages keep changing; exporting the lower packages or
  promising the whole module would freeze code no caller asked for. Moving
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

Planned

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

- The sessions call takes one workspace root. If it has to list every
  registered workspace, the registry read moves into the shared base and the
  parameter changes; the packages don't.
- The strict parsers for the session-state file and the session mapping can
  be lifted out of `internal/workspace` without dragging its import closure
  along. If that slips, the `formats` package ships over the readers where
  they are and makes no claim of a light build until it lands.
- The verdict is compared per instance, because a whole-workspace
  verdict-only pass visits its units in a shuffled order.

#### Chosen: two covered packages over engines that move out of the command package

Two import paths make up the library, and the promise covers exactly those
two, by name, while the module stays at version 0:

- `github.com/tsukumogami/niwa` (package `niwa`, Go files at the module
  root): the sessions listing, launch records, the removal verdict, a
  session's authority, the instance lock and the caller's standing.
- `github.com/tsukumogami/niwa/formats`: one reader per published format.

Everything else stays under `internal/`, where Go lets the two exported
packages keep importing it because they share the module root.

The code that assembles each answer leaves `internal/cli` for new internal
packages that don't import cobra: `internal/sessionlist`,
`internal/authcheck`, `internal/removalpass`, `internal/instancelock`, and a
small `internal/enginebase` for what they share (the home-directory seam,
workspace config loading, record store paths, session identity). The command
package and the exported package both call these engines and neither imports
the other. Each engine returns the document the command prints today and
owns the function that encodes it. The command prints with that function. An
exported result keeps the same document in an unexported field, and its
`WriteJSON` method calls the same encoder, so the two JSON documents are
equal by construction. The exported fields of a result are a read-only
projection of the document, and a test fails for any document member that is
neither projected nor on a written "document only" list.

Rules for the two packages, each held by a test: every exported struct is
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

**One package only, format readers included**: the same design with the
three readers in the root package. Rejected narrowly: the readers have a
different audience (a program that reads one file) and a much smaller import
closure once the parsers are lifted out, and a single package's build can't
be made lighter later without moving names, which would be a declared break.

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
  no suffix, that is an ancestor of the commit under check.
- A job in `prepare-release.yml` that the release job `needs` runs before the
  tag is created.

#### Chosen: the tagged consumer, a feature listing, a ledger of declared breaks, and a notes job ahead of the tag

The outside program lives at `compat/consumer/`, a nested module with its
own `go.mod`. A nested module is left out of the root module's builds and of
the module zip a caller downloads.

`compat/check` is a small command (`go run ./compat/check <name>`), not a Go
test, so the existing test jobs, which check out one commit with no tags and
run `go test ./...`, never start it. Only the new workflow runs it, with
full history. Its pieces are ordinary packages with unit tests that build
throwaway git repositories. Its `compatibility` subcommand does both
comparisons.

*Build.* It extracts `compat/consumer` from the last release tag with
`git archive` into a temporary directory. It serves the checkout to that copy
as a module version from a throwaway file-system module proxy: a zip of the
root module's tracked files, built with the standard library. So no
`replace` directive is involved, and what the consumer sees is what a release
would publish. It then runs `go build ./...` and `go vet ./...` for each
release platform with `CGO_ENABLED=0` and a module cache of its own, so the
unverified copy of niwa it serves never lands in a shared cache. The working tree's consumer is built
the same way as a separate assertion that the current program compiles; it
plays no part in the comparison.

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
platform is missing from that platform's listing. The covered packages are
the two lines of `compat/covered.txt`. The check refuses an entry under
`test/`, and it reads the list at the last release tag too: a package
listed there and missing now counts as a break of every name it had.

A failure prints `<import path>.<Name>` for each break (with `.Field` or
`.Method` where that is what broke) and says the change breaks niwa's
compatibility promise, naming the documentation page.

*Declaring.* `compat/breaking.txt` is a ledger with one line per broken
name: `<import path>.<Name>: <one sentence for the release notes>`. A line
applies when it isn't in the ledger's copy at the last release tag. A
declaration therefore keeps applying to later pull requests until a release
holds it, and stops by itself afterward. The check passes over a break whose
name a live line names, prints the live lines it used, and still fails on
any other. A live line that names nothing broken fails too.

*Release notes.* `prepare-release.yml` gains a job the release job `needs`.
It runs `scripts/check-release-notes.sh` with the tag being cut: the script
reads the draft release's body, the ledger's live lines against the previous
release tag, and the `go` line of `go.mod` at both commits. It fails when a
live line's name isn't under a `## Breaking changes` heading, when the `go`
version rose and the notes don't state the new one, or when either applies
and no draft exists.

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

- The niwa release before this one reads a mapping file with an extra
  `schema` member, because its reader doesn't refuse unknown members. A
  frozen copy of that reader, the pattern niwa already uses for authority
  records, confirms it.
- Objects, arrays, strings, numbers, booleans, required lists and
  enumerations are enough to describe the three formats.

#### Chosen: JSON Schema files beside the readers, limited to a subset niwa's own checker reads, with the marks in a separate index

Definitions live in the `formats` package's directory, at
`formats/<format>/v<N>.schema.json`, for `session-state` (v1, v2),
`lineage-entry` (v1) and `session-mapping` (v1, v2). Each is a JSON Schema
document using only `type`, `properties`, `required`, `enum`, `items`,
`additionalProperties` and `description`. `internal/formatdef` reads that
subset and refuses any other keyword, so a definition can't state something
the check doesn't enforce, and a program in another language can hand the
same file to any JSON Schema validator.

`formats/index.json` lists every definition with its format, its version,
the string a file of that version states (`null` for the unversioned
mapping) and a status of `written` or `read`. Keeping the mark in the index
is what lets a shipped definition stay byte-identical.

The session mapping gains a `schema` member with the value
`niwa.session-mapping/v2`. A mapping with no `schema` member is version 1:
defined, marked `read`, and read as before. For a version marked `read`,
`formats/<format>/samples/v<N>/` holds committed sample files.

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
produced file and every sample through the `formats` reader, requires the
contents outcome, and compares each member's value with the file's. The one
part that needs history is `compat/check formats-frozen`: it compares every
definition, and every index entry apart from its status, with the bytes at
the last release tag and fails on a difference or a deletion.

Where a niwa command meets a later version of the mapping or the lineage
entry, it follows the rule the session-state file has today: leave the file
as it is and refuse the write, naming the format and the version.

#### Alternatives Considered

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

Every call takes the workspace root or an instance path as an argument;
nothing comes from the current directory. The reads take a
`context.Context` and stop when it ends; the command keeps its own
two-second limit on the authority check by passing a context with that
deadline. Warnings the command prints to
standard error are returned as a `Warnings` field of the result. A source
test holds that the two exported packages and the engines reference no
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
as a niwa command.

`CallerStanding(workspaceRoot, claim)` returns a struct with a kind (person,
identified agent, unidentified agent, unknown) and, for an identified agent,
the session. `Claim` is a string type with four constants, `ClaimNone` being
the zero value. Narrowing is one function over the worked-out kind and the
claim, in the order person, agent, unknown; it returns the worked-out value
or something narrower, never wider.

`internal/callerplace` stops importing `internal/testhook` and carries no
build constraint beyond operating system and architecture. Its stubs become
unexported fields set through one install function. Every functional-build
hook in `internal/testhook`, the ones the removal reads consult included,
stays inert until `testhook.Enable()` is called, and the only caller of
`Enable` and of the install function is a file in `internal/cli` built under
`niwa_functional`. The library never imports `internal/cli`, so a host
program's binary can't contain either call, whatever tags it is built with.

#### Alternatives Considered

**An options struct carrying environment, home and streams for every call**:
rejected for the lock and the standing because a caller could then name
another home or environment, and so another lock file or a wider standing.

**Keep the hooks under the build tag and tell callers not to set it**:
rejected because the requirement is that no tag a caller can set changes the
answer, and a sentence in a guide isn't a control.

**A claim that names a session**: rejected by requirement. An identified
agent is only ever worked out from the caller key.

**A diagnostics writer argument instead of returned warnings**: rejected
because a writer a caller forgets to pass silently drops warnings, and a
field can be added to later without changing a signature.

### Decision 5: How a check says it did not run

Resolved inline.

Each check and test this feature adds reports passed, failed or did not
run. Five conditions may stop one: no earlier release holds the outside
program or the definitions; the last release can't be fetched; a needed
program is missing; no pseudo-terminal can be opened for a standing test;
the platform has no instance lock. In CI, did not run is a failure unless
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
`release-unfetchable`, `tool-missing`, `no-pty`, `no-instance-lock`. It
prints `<check>: did not run: <condition>`. With `CI` set and the pair
absent from `compat/did-not-run.txt`, it fails the test (or exits non-zero); otherwise it marks
the test skipped (or exits zero). The tests this feature adds never call `t.Skip`
themselves, and a source test over their packages fails on one. No workflow
step for these checks has an `if:`.

`no-earlier-release` is raised only when no release tag among the commit's
ancestors has `compat/consumer/go.mod` (for the compatibility check) or
`formats/index.json` (for the frozen-definition comparison) in its tree. The
list declares exactly those two pairs. Once one release's tree holds the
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

## Decision Outcome

### Summary

niwa gains two importable packages. The root package `niwa` has six calls: the
sessions listing, launch records, the removal verdict, a session's
authority, the instance lock, and the caller's standing. The `formats`
package reads the three published file formats and holds their definitions.
The compatibility promise covers those two import paths by name while the
module stays at version 0; everything under `internal/` and `test/` is
outside it.

To give the command and the library one implementation, the code that
assembles each answer moves out of `internal/cli` into engines that don't
import cobra. An engine returns the document the command prints and owns its
encoder. The command prints it; a library result wraps it, exposes a
read-only projection as fields, and writes the same bytes from `WriteJSON`.
Results are structs niwa constructs, so a field added later, such as one on
each verdict reason, changes no caller.

Two checks hold the promises, in a new workflow that fetches history and
tags. The compatibility check builds the last release's copy of
`compat/consumer` against the checkout through a local module proxy, and
compares a per-platform listing of the two packages' exported features with
the same listing made from the last release's tree. A missing old line is a
break unless `compat/breaking.txt` names it in a line added since that
release. The format check has niwa's own writers produce the three files,
validates them against JSON Schema definitions in `formats/`, compares the
definitions with the last release's bytes, and puts every version through
the reader. The history-dependent halves run from one command in the new workflow;
the rest are ordinary tests. All report "did not run" through one helper that fails in CI
unless the case is declared, and both join the checks a release commit needs
green. A job ahead of the tag refuses a release whose draft notes omit a
declared break or a rise in the Go version.

The library reads its caller's standing and the lock file's location from
the process and the account, with no parameter for either. Test hooks that
change those reads are switched on only by the command package's functional
build, which a host program can't link.

### Rationale

The decisions lean on one fact: niwa constructs everything a caller
receives. That is what lets the surface be small (two packages, structs and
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
  niwa (root pkg)  formats       internal/cli (cobra)
        |             |                |
        +------+------+-------+--------+
               |              |
   internal/sessionlist   internal/authcheck   internal/removalpass
   internal/instancelock  internal/formatparse internal/callerplace
               |
   internal/workspace, removal, authority, lineage, filelock, ...
```

The exported packages and the command package sit side by side over the
same engines. Neither imports the other.

### Components

**Engines (new internal packages, moved from `internal/cli`).**

- `internal/enginebase`: the home-directory seam, workspace config loading,
  record store paths, session identity, instance-name validation, the
  process and agent-session listing seams, and the error type that carries a
  refusal's reason value.
- `internal/instancelock`: the instance lock (`tryInstanceLock`,
  `takeInstanceLock` and the holder line), with `InstanceLockPath` moved
  from `internal/workspace` and a forwarder left behind. `internal/filelock`
  gains a typed `*HeldError{Holder}` that unwraps to its existing
  `ErrLockHeld`.
- `internal/sessionlist`: `listSessions` and its closure, the row types and
  the encoder for the `niwa sessions --json` document.
- `internal/authcheck`: the session check, the reader the binding rule binds
  against, policy loading, grant resolution and the encoder for the
  `niwa authority check --json` document.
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
- `internal/formatparse`: the strict parsers for session-state and mapping
  bytes, lifted from `internal/workspace`, which calls them from its own
  readers. The lineage entry already has its parser in `internal/lineage`.

`internal/cli` keeps every cobra command, flag handling, the registry read,
refusal documents, exit statuses and the watchdog wrapper.

**Exported packages.**

- `niwa` (module root): `sessions.go`, `launch.go`, `verdict.go`,
  `authority.go`, `lock.go`, `standing.go`, `errors.go`, `doc.go`.
- `formats`: `session_state.go`, `session_mapping.go`, `lineage_entry.go`,
  `errors.go`, plus the definitions, the index and the samples.

**Checks and their support.**

- `internal/checkrun`: the did-not-run helper.
- `internal/apisurface`: the feature listing.
- `internal/formatdef`: the reader and validator for the JSON Schema subset.
- `internal/formatcheck`: the format check's tests that need no history.
- `compat/check`: the command with the `compatibility` and
  `formats-frozen` subcommands, with `compat/covered.txt`,
  `compat/breaking.txt` and `compat/did-not-run.txt`.
- `compat/consumer`: the outside program, with `modules.txt`, the list of
  modules its build may compile packages from.
- `.github/workflows/library-checks.yml`, `scripts/check-release-notes.sh`
  and its test.

**Documentation.** `docs/guides/library.md` is the promise's page.

### Key Interfaces

The root package:

```go
func ListSessions(ctx context.Context, workspaceRoot string) (*SessionList, error)
func (l *SessionList) WriteJSON(w io.Writer) error
type SessionList struct {
    Workspaces []ListedWorkspace
    Sessions   []Session
    Warnings   []string
    // unexported: the document `niwa sessions --json` prints
}

func ReadLaunchRecords(ctx context.Context, workspaceRoot string) (*LaunchRecords, error)
type LaunchRecords struct {
    Records []LaunchRecord
    Unread  []UnreadRecord
}
type LaunchRecord struct{ DispatchID, Instance, Agent, SessionID string }
type UnreadRecord struct {
    Name, Reason string
    LaterNiwa    bool
}

func RemovalVerdict(ctx context.Context, workspaceRoot, instance string,
    opts VerdictOptions) (*Verdict, error)
func (v *Verdict) WriteJSON(w io.Writer) error
type VerdictOptions struct{ Lock *InstanceLock } // nil: read as the command does
type Verdict struct {
    Instance string
    Reasons  []Reason
    Warnings []string
    // unexported: the document `niwa reap --verdict-only --json` prints
}
type Reason struct{ Check, Answer, Evidence string } // fields may be added

func SessionAuthority(ctx context.Context, instanceDir, sessionID string,
    opts AuthorityOptions) (*Authority, error)
func (a *Authority) WriteJSON(w io.Writer) error
type AuthorityOptions struct{ Points []string } // the command's --point values
type Authority struct {
    State, Reason, DispatchID, Level string
    Grant  []Grant
    Points []PointAnswer
    // unexported: the document `niwa authority check --json` prints
}

func LockInstance(instancePath, holderName string) (*InstanceLock, error)
func (l *InstanceLock) Release()
type LockHeldError struct{ Holder string } // errors.Is(err, ErrLockHeld)
var ErrLockHeld, ErrLockUnsupported error

func CallerStanding(workspaceRoot string, claim Claim) Standing
type Claim string // ClaimNone, ClaimPerson, ClaimAgent, ClaimUnknown
type Standing struct {
    Kind              StandingKind
    Session, Evidence string
}

type Error struct {
    Reason string // the reason value the matching command's JSON carries
    Err    error
}
```

Text leaves the two packages through one function in `internal/enginebase`,
which applies the scrubbing `niwa reap` applies to its own errors
(credentials redacted, terminal escapes removed) and a length limit. It
covers every error message, every warning, and every string that came from
a file or a child process: record names, holder lines, version labels,
evidence. A result struct may gain a slice or map field later, so the
documentation tells callers not to compare results with `==`.

Import direction is fixed: `internal/instancelock` imports `filelock` and
nothing of niwa's above it, `internal/enginebase` imports neither
`internal/workspace` nor an engine, and the engines import both.

`SessionAuthority` takes what the command takes: a directory in the instance
to check the session against (the command's `-C`), the session id, and the
decision points to answer. A session id that isn't a lowercase UUID, or an
instance name the existing validator refuses, is refused before either is
used in a path. The types not spelled out above (`ListedWorkspace`,
`Session`, `Grant`, `PointAnswer`, `StandingKind`, and the three format
structs) are plain structs of strings, numbers, booleans, times and slices
of the same, one field per member of the document or definition they
project.

`LaunchRecord` has no field for the launch environment or settings, so the
caller key can't be returned. An `UnreadRecord`'s reason is one of a fixed
set of words, never text from the file. `LockInstance` has four outcomes: a lock; a
`*LockHeldError` with the holder line, cut to 256 bytes with control
characters replaced; `ErrLockUnsupported`; any other error. It sits on `filelock.TryFileLock` directly, because the command's own
helper turns an unsupported platform into a silent success. `RemovalVerdict`
checks a passed lock for the same canonical instance path and for not being
released before any read runs, returns an error otherwise, and holds the
lock's mutex for the pass so `Release` can't run in the middle of it.

The `formats` package:

```go
func ReadSessionState(path string) (*SessionState, error)
func ReadSessionMapping(path string) (*SessionMapping, error)
func ReadLineageEntry(path string) (*LineageEntry, error)
type LaterVersionError struct{ Format, Version string }
type UnreadableError struct{ Format, Reason string }
```

Each reader has three outcomes: the contents, with every member the version's
definition lists as a field; a `*LaterVersionError`; an `*UnreadableError`.
A member the definition doesn't list is ignored. A missing required member,
a wrong type or a value outside a closed set is unreadable, and so is a
path that isn't a regular file or a file larger than one mebibyte.

The index, `formats/index.json`:

```json
{"formats": [
  {"format": "session-mapping", "version": 1, "states": null,
   "file": "session-mapping/v1.schema.json", "status": "read"},
  {"format": "session-mapping", "version": 2,
   "states": "niwa.session-mapping/v2",
   "file": "session-mapping/v2.schema.json", "status": "written"}
]}
```

The ledger, `compat/breaking.txt`, one line per name:

```
github.com/tsukumogami/niwa.ListSessions: renamed to Sessions; the result is unchanged.
```

The did-not-run list, `compat/did-not-run.txt`, one pair per line:

```
compat-consumer-build no-earlier-release
format-definitions-frozen no-earlier-release
```

### Data Flow

*A library call.* `niwa.RemovalVerdict` validates the instance name and any
passed lock, builds a pass scope for the one instance in verdict-only mode
and calls the pass through `internal/removalpass`. The pass reads what the
command's read reads and runs what it runs: git, the other programs the read
uses, and the commands the workspace configures for the read. It returns the
verdict document and the buffered warnings. The call projects the document
into `Verdict` and keeps it for `WriteJSON`. A refusal comes back as
`*niwa.Error` carrying the reason value the command's JSON would carry. The
sessions and authority calls follow the same path through their engines and
write nothing. Launch records are read with the existing strict reader, one
file at a time; a file that doesn't parse, or whose schema is later than the
reader knows, goes to `Unread` with its reason and doesn't fail the call.

*The compatibility check on a pull request.* The workflow checks out with
full history and tags. `compat/check compatibility` resolves the last release tag. If no
release among the commit's ancestors holds a consumer, it reports
`no-earlier-release` through the helper and builds only the working tree's
consumer. Otherwise it builds the
tagged consumer against the checkout, produces both feature listings per
platform, subtracts the ledger's live lines, and fails naming what is left.

*A release.* The person cutting it drafts the notes as a draft release, then
dispatches `prepare-release.yml`. The notes job reads the draft and the
ledger; a declared break missing from "Breaking changes" stops the run
before the release job starts. The release job then requires the test jobs
and the two library checks green on the release commit, dispatching
`library-checks.yml` there when they are missing, and tags.

## Implementation Approach

### Phase 1: Did-not-run helper, the new workflow and the fixture workspace

`internal/checkrun` with its tests, `compat/did-not-run.txt`, and the
`compat/check` command with last-release resolution and no subcommand that
does work yet. `library-checks.yml`, checking out full history and tags and
running the command, lands here so every later phase has a place to run.
A test fixture builds the workspace the equality tests share: a running and
a stopped dispatched session in separate instances, one niwa keeps and one
it would remove, with a command configured for the verdict read. The three
commands' output on that fixture is recorded as the before-state the later
phases are compared with.

Deliverables:
- `internal/checkrun/`, `compat/check/`, `.github/workflows/library-checks.yml`
- the fixture builder and the recorded command outputs

### Phase 2: Move the engines out of the command package

One engine per change, each neutral for command output and checked against
Phase 1's recordings: `internal/enginebase` and `internal/instancelock`
first, then `internal/sessionlist`, `internal/authcheck`,
`internal/removalpass`. `filelock` gains its typed held error here. The test
hooks change here too: `callerplace` loses its `testhook` import, and
`testhook.Enable` is called from the command package's functional build.

Deliverables:
- the five internal packages, with their tests moved alongside
- `internal/cli` reduced to commands that call them

### Phase 3: The root package

`niwa` at the module root: the six answers, their result types, the
projection test, the shape-rule tests, and tests that each `WriteJSON`
equals the command's output on the fixture. Lock tests against a real
`niwa resume` holder. Standing tests under a pseudo-terminal, from inside a
dispatched session, and under the functional build tag.

Deliverables:
- root package files and tests

### Phase 4: The compatibility check and the release gate

`compat/consumer`, `internal/apisurface`, the `compatibility` subcommand,
the ledger and the covered list (the root package only, at this point), with
`modules.txt` and the test that holds the consumer's build to it, and the
consumer's build under the `niwa_functional` tag. The workflow's job lines
join the required-checks list.
`scripts/check-release-notes.sh`, its test, and the notes job in
`prepare-release.yml`. Tests that inject each kind of break, each compatible
change (an added struct field among them), a declared break, and each
did-not-run condition.

Deliverables:
- `compat/`, `internal/apisurface/`
- workflow and script changes

### Phase 5: Published formats

`internal/formatparse`, the `formats` readers, the mapping's `schema` member
and its frozen-reader test, the later-version rule for the mapping and the
lineage entry in the commands, `internal/formatdef`, the definitions, the
index, the samples, `internal/formatcheck` with its scenario table, and the
`formats-frozen` subcommand, which joins the workflow and the
required-checks list. `formats` joins the covered list.

Deliverables:
- `formats/` (readers, definitions, index, samples)
- `internal/formatparse/`, `internal/formatdef/`, `internal/formatcheck/`

### Phase 6: Documentation

`docs/guides/library.md`, with the nine things the requirements list, and
pointers from the session-state and lineage guides to the definitions.

Deliverables:
- the guide page and the two guide edits

## Security Considerations

The library gives a program in another module the reads niwa's commands
already give any process running as the same account. It adds no network
listener, no new credential and no new privilege. The risks are in what a
host program could claim, hold or trigger through it, and in the two checks,
which run code from the repository's history in CI.

**Standing.** A host program could try to read as a person when an agent
runs it. The standing is worked out from the process's environment,
ancestors, terminal and account, the caller key is matched against session
mappings by hash as it is today, and the claim goes through one narrowing
function that returns the worked-out value or a narrower one. There is no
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

**Untrusted files.** The readers parse files a workspace holds, which
another program may have written. Each reader refuses a path that isn't a regular file or is larger than one
mebibyte, returns the unreadable outcome on anything that doesn't parse or
doesn't match, and never panics. Session ids and instance names are
validated before they are used in a path. Reasons for unread records are
fixed words, so a parser's error text can't carry a file's contents, the
caller key included, out to a caller. Everything else that reaches the
caller as text (error messages, warnings, record names, version labels,
evidence) passes through the scrubbing the removal command applies to its
own errors, which redacts credentials and removes terminal escapes, and is
cut to a fixed length. A test plants a token and an escape sequence in a
record, a holder file and a child's error output, and requires that neither
comes back from any call. The regular-file and size limits are checked on
the opened file, and the internal readers the engines use get the same
limits.

The session a standing names is looked up under the workspace root the host
passed, so it is only as trustworthy as that root; the kind can't be
widened by it. Beyond that, fuzz
tests over the three readers and over the schema-subset validator hold that.
A later-version file is reported and left alone, so a file crafted with a
high version can make niwa refuse a write but not overwrite or move
anything.

**The checks in CI.** The compatibility check builds and vets the consumer
from the last release tag and from the pull request. `go build` and `go vet`
compile and analyze; with cgo off and no generate step they don't run the
code. The check's own test code does run, as every test in a pull request
does, in a workflow with a read-only token, no secrets, and actions pinned
by commit. The local module proxy serves only niwa's own module, from
tracked files in a temporary directory, into a module cache made for the
run and removed with it; the checksum database is bypassed
for that one module path and stays in force for every dependency. The
release-notes job is the one place a write-capable token is used: it runs
only on a maintainer's dispatch of `prepare-release.yml`, validates the tag
input against the release-tag pattern, and treats the draft's body and the
ledger as text it searches, never as commands.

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
the scripts take the tag from the environment and match ledger names as
fixed strings.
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
- The promise is two packages of structs and functions. Additions never need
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
- A caller gets no building blocks below the six answers and the three
  readers.
- The feature listing and the schema subset are two small tools niwa now
  maintains.
- The notes job reads a draft release, so it needs the release token, and a
  release cut by some other route skips it.

### Mitigations

- The moves land one engine at a time, each checked against recorded command
  output, before any exported package exists.
- The projection test fails for a document member that is neither projected
  nor listed as document-only, so the two can't drift silently.
- A test over the consumer's build holds the list of modules it compiles, so
  a heavier import shows up as a failed check, and `formats` stays light for
  a program that only reads files.
- More packages can join the covered list later at no cost to existing
  callers.
- Both tools are standard-library code with their own tests, and the old and
  new listings are always made by the same toolchain in the same run.
- The required-checks list and the notes job are both in
  `prepare-release.yml`, the only route niwa's releases take.
