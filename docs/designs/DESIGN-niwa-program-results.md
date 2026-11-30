---
schema: design/v1
status: Draft
problem: |
  niwa's session verbs print sentences for people and refuse with free text on
  standard error and exit 1, so a program driving niwa (a desktop front end, an
  editor extension, a script) can't read a session's identity or tell one
  refusal from another without matching wording. The stop logic it would need
  is locked inside retask's methods, single-session cleanup has no entry point
  that doesn't prompt or wait for the session to be deleted, nothing walks the
  machine registry for workspaces or sessions, and the existing parseable
  outputs don't share a versioned shape. The design has to add these without
  changing a byte of what today's callers see.
upstream: docs/prds/PRD-niwa-program-results.md
---

# DESIGN: Program-readable session results

## Status

Draft

## Context and Problem Statement

niwa's session commands live in `internal/cli`. `niwa dispatch`, `niwa retask`
and `niwa resume` each end in a print site that writes a few human lines to
standard output: dispatch at the end of `runDispatch`, retask at the end of
`runRetask`, resume at the end of `runResume`. Each verb holds every session
identifier when it prints (the dispatch id, the session id, the short id
Claude Code shows, the session name, the instance name and path, the agent),
but only the session id, the instance path and sometimes the session name reach
the output. The short id appears only inside a `claude attach` hint line, and
the dispatch id and agent never appear. Resume prints its instance-restore
lines on standard output ahead of its result.

Refusals from retask and resume are a `workerRefusal` value with `Verb`,
`Target`, `State` and `Detail` fields. Its `Error()` text is what reaches
standard error, through the single fall-through in `cli.Execute` that prints
the error and exits 1. retask's 22 state words (`unknown-target`,
`ambiguous-target`, `busy`, `settle-timeout` and the rest) are a documented,
test-pinned contract, but they reach a program only as a word inside a
sentence. Dispatch refuses with plain `fmt.Errorf` values. Tests and an
earlier PRD pin the flagless output: the dispatch headline must stay exactly
`Dispatched session <uuid>`, and retask's refusal prefix and state-word list
are asserted directly.

niwa already has a convention for parseable documents. `reap --verdict-only
--json`, `lineage show|list --json` and `authority show|check|policy --json`
each print one JSON object whose first key is `"schema": "niwa.<kind>/v1"`. The
older outputs don't follow it: `niwa list --json` and `niwa worktree list
--json` are bare arrays, `niwa create --json` is a bare object that the
SessionStart hook reads, and `niwa source inspect --json` uses an integer
`schema_version`. Only `onboard --json` and `source inspect --json` print a
refusal as a document on standard output. The authority and lineage groups
already exit 2 on a usage error through `exitCodeError`.

Four capabilities have no entry point at all:

- **Stop one session.** retask already stops a worker before waking it: it
  takes the instance lock, lists Claude Code's sessions once, classifies the
  worker, refuses when another session shares the short id, runs `claude stop
  <short id>`, and polls until the stop shows. But `classify` and `waitStopped`
  are methods on `*retaskRun`, whose refusal helper hard-codes the retask verb,
  and the shared resolver in front of them (`resolveWorkerTarget` and
  `resolveWorkerAt`) checks the dispatch profile, permission settings and saved
  launch options against today's configuration, and requires the transcript.
  Any of those can refuse a session that is perfectly stoppable. The six-way
  exact matcher underneath, `resolveLaunchRecord`, is a free function and only
  finds sessions that have a launch record.
- **Clean up one named session.** `niwa reap` removes an instance only once
  its session is gone (Claude Code no longer lists it, or a Codex session has
  passed its idle grace), and acts on every such instance in the workspace.
  `niwa destroy <instance>` resolves by instance name only, prompts at a
  terminal when it finds unpushed work, refuses outright without one, and
  reads package-level flag variables. The pieces a targeted cleanup needs are
  free helpers outside `reap.go` and `destroy.go`: the instance lock, the
  removal preflight and the workspace's before-removal gate, the removal rule
  that keeps an instance a live process is using, the unpushed-work scan
  (`workspace.ScanInstance`), the guarded `claude rm`, `workspace.DestroyInstance`
  and the on-reap settle of the session record.
- **List what the host holds.** The machine registry (`[registry]` in niwa's
  global config) is read through `config.LoadGlobalConfig`,
  `RegisteredNames` and `LookupWorkspace`. Nothing walks it to count
  instances or repositories or to list sessions across workspaces. Entries are
  never pruned, so some point at deleted roots, and old registries can name
  one root twice. Reap's `sessionState` gives the agent-aware live, gone or
  unreadable answer per session.
- **Check one folder.** Every workspace-aware command discovers upward with
  `config.Discover`, which can rename an interrupted refresh's `.niwa.prev`
  back into place and wait on the snapshot lock. `config.Load` can also wait
  on that lock when the file is missing. A check that must answer for exactly
  the folder it was given, change nothing and never wait can't use either as
  they are.

The source PRD is `docs/prds/PRD-niwa-program-results.md`. Its requirements
are carried into this design where each one constrains a decision, with the
PRD's numbers kept as cross-references. In short, it asks for:

- **One versioned form** (R1, R2). Every new parseable result, success or
  refusal, is one document naming its kind and version. A new field doesn't
  change the version; removing, renaming or changing a field's meaning does.
  Readers ignore fields they don't know.
- **A reference page** (R3) listing every document kind, its fields, the
  closed set of reason words and the versioning rules.
- **Opt-in through `--json`** (R4). Every new command also prints human text
  without the flag.
- **A refusal shape** (R5). Under the flag, a refusal is a document on
  standard output carrying what was asked for, a reason word programs branch
  on and non-contractual detail, while the human line stays on standard error.
- **Exit codes** (R6). 0 for success or work already done, 1 for a refusal, 2
  for a usage error on the new commands; dispatch, retask and resume keep
  today's codes with or without the flag.
- **Shared target words** (R7). An unknown target and an ambiguous target get
  retask's existing `unknown-target` and `ambiguous-target` words from retask,
  resume, stop and cleanup alike.
- **One session identity** (R8): dispatch id, session id, short id, session
  name, instance name, instance path, workspace root and agent, with an
  unknown field left out rather than guessed. The dispatch id survives a
  resume; the session id and short id can change.
- **Named room for two later additions** (R9): a per-session facts read as
  another document kind, and workspace-creation progress as a sequence of
  complete documents ending in the ordinary result or refusal.

The remaining requirements (dispatch, retask and resume results, R10 to R15;
stop, R16 to R20; cleanup, R21 to R30; the listings and the folder check, R31
to R37; and the non-functional rules, R38 to R43) are stated where the
decision that answers each one is made.

## Decision Drivers

- **D1. Flagless output stays byte-identical.** Without `--json`, dispatch,
  retask and resume print the same standard output and standard error, with
  the same refusal wording and exit codes, as today (R15). Existing tests
  pass without changed assertions, and each verb's flag work adds a test that
  captures its flagless output and exit codes before the change.
- **D2. Existing commands keep their behaviour.** Stop and cleanup may share
  code with retask, reap, destroy and dispatch only through refactors that
  leave those commands' behaviour and output unchanged (R39). `niwa reap`
  keeps its meaning: it reclaims instances whose session is already gone.
  `niwa list --json`, `niwa create --json`, `niwa worktree list --json` and
  `niwa onboard --json` keep their shapes (R38).
- **D3. Follow the convention niwa already has.** Six documents already print
  `"schema": "niwa.<kind>/vN"` as their first key, and the authority and
  lineage groups already map usage errors to exit 2. The new form extends
  that rather than inventing a second one.
- **D4. One vocabulary for programs to branch on.** A program learns one set
  of reason words and one identity shape across every command. retask's
  published words are reused, never renamed or given synonyms (R7).
- **D5. Act on exactly one session.** Stop and cleanup touch one named
  session and no other, take the instance lock retask, resume, destroy and
  reap already take, and run no opportunistic reclaim pass (R16, R43).
- **D6. Never guess toward removal.** When niwa can't tell whether a session,
  or another session sharing its instance, exists or is running, cleanup
  refuses (R23, R26). Unpushed work means exactly what `niwa destroy`'s scan
  reports (R24).
- **D7. Read-only reads.** The workspace listing, the session listing and the
  folder check write nothing, take no lock, wait on nothing, repair nothing
  and make no network call (R33, R41).
- **D8. Nothing private leaks.** Launch records hold environment values and a
  settings document. No result prints them, and a value read from a record
  that holds a control character, or an identifier that doesn't match the
  format niwa writes, is left out (R42).
- **D9. Room to grow without a version bump.** The per-session facts read and
  creation progress must fit later as new kinds in the same form (R9).
- **D10. Sequence around an open pull request.** An open pull request changes
  `internal/cli/dispatch.go`, `internal/cli/create.go`,
  `internal/config/{config,registry,session}.go` and the functional suite's
  `suite_test.go` and `dispatch_steps_test.go`. Work that touches none of
  those lands first; the dispatch flag and any functional-suite step
  registration wait for that pull request. The registry is read only through
  its exported functions.
- **D11. Names that don't collide.** `niwa session` is the deprecated alias of
  `niwa worktree`, so `niwa session list` already exists and means worktree
  states. `niwa list` lists one workspace's instances. New command names must
  not shadow or blur either.

## Considered Options

### Decision 1: The one versioned output form

Resolved inline.

Every new parseable result needs a shape a program can branch on without
knowing which command produced it: what kind of document it holds, which
version, and whether it's a success or a refusal. The shape also has to leave
named room for a per-session facts read and for workspace-creation progress
(R9), and it has to sit beside six documents niwa already prints. Exit codes
belong to the same question, because a program reads the code before it reads
the document.

Key assumptions:

- Readers ignore fields they don't know (R2 states it and the reference page
  repeats it).
- Go's `encoding/json` over a struct with a fixed field order, HTML escaping
  off, keeps `schema` as the first key.
- A catch-all reason word, `failed`, is acceptable for an error that has no
  word yet; its `detail` carries the message. Every case the PRD names gets its
  own word.

#### Chosen: Per-command kinds plus one shared refusal kind

Each result is exactly one JSON object on standard output followed by a
newline, with `"schema": "niwa.<kind>/v1"` as its first key, the convention
`reap`, `lineage` and `authority` already use. Each command's success is its
own kind: `niwa.dispatch/v1`, `niwa.retask/v1`, `niwa.resume/v1`,
`niwa.stop/v1`, `niwa.cleanup/v1`, `niwa.workspace.list/v1`,
`niwa.session.list/v1` and `niwa.workspace.check/v1`. Every refusal from every
command is one shared kind, `niwa.refusal/v1`, with `command`, `request` (the
target, folder or workspace as the caller gave it), `reason` (a word from one
closed set), `detail` (human text, not part of the contract) and optional
members a particular reason adds: `session`, `losses`, `records`, `root`.

A document that describes a session carries one `session` object with the
eight identity fields of R8 (`dispatch_id`, `session_id`, `short_id`,
`session_name`, `instance_name`, `instance_path`, `workspace_root`, `agent`),
each left out when niwa doesn't know it.

A new package, `internal/clidoc`, holds the kind constants, the shared structs,
the closed reason set with a one-line meaning for each word, and the encoder.
The reference page, `docs/guides/program-results.md`, lists every kind, its
fields and every reason word, and a test fails when the package and the page
disagree. The page names `niwa.session.facts/v1` as reserved for the facts read
and describes creation progress as JSON Lines: each line a complete
`niwa.create.progress/v1` document, the last line the ordinary result or a
`niwa.refusal/v1`.

Exit codes: 0 for success or work already done, 1 for a refusal, 2 for a usage
error on the new commands through the existing `exitCodeError`. Dispatch,
retask and resume keep their codes.

This fits D3 because it extends the convention niwa already prints rather than
starting a second one, and D4 because a program needs one branch for every
failure: read `schema`, and when it's `niwa.refusal/v1`, switch on `reason`.
Separate success kinds keep each version independent, so a field added to the
stop result doesn't touch cleanup's (R2). Reason-specific members are additive
under R2's rule, so cleanup's refusal carries its loss list and record account
without a second refusal kind. A progress stream whose last line is exactly the
one-shot result lets one parser read both (D9).

#### Alternatives Considered

**One envelope kind for everything** (`niwa.result/v1` with `kind`, `ok`, and a
nested `result` or `refusal`): rejected because it nests every document one
level deeper than the convention niwa already prints, and one envelope version
would hide the independent versions of the payloads inside it (D3, R2).

**A refusal member inside each command's kind** (`niwa.stop/v1` with
`refused: {...}`): rejected because a program would have to learn where the
refusal sits in each kind, and the refusal shapes would drift apart (D4).

**An integer `schema_version`**, as `niwa source inspect --json` prints:
rejected because it's the outlier in the codebase and doesn't say which kind of
document a reader holds (D3).

**A distinct exit code per reason**: rejected because it repeats the reason
word and would change what flagless callers of dispatch, retask and resume see
(D1, R6).

### Decision 2: Command and flag names

Resolved inline.

The feature adds a stop verb, a single-session cleanup, two host-wide listings,
a folder check, a way to name the workspace from outside it, and an override
for unpushed work. The names have to sit beside `niwa reap`, `niwa destroy`,
`niwa list` and the deprecated `niwa session` alias without changing what any
of them means (D2, D11). The hardest of these is cleanup, because a targeted
form of `niwa reap` and a session target on `niwa destroy` both look like
natural homes for it.

Key assumptions:

- The deprecated `session` alias of `niwa worktree` stays as it is.
- Adding top-level commands doesn't conflict with the shell wrapper, which
  intercepts only `worktree` and `session`.

#### Chosen: `niwa stop`, `niwa cleanup`, `niwa workspace list|check`, `niwa sessions`

- `niwa stop <target>` is a top-level verb beside `niwa resume <target>` and
  `niwa retask <target>`, taking the same six identifiers.
- `niwa cleanup <target>` is a new top-level verb. **A program cleans up one
  named session's instance and records with `niwa cleanup <target> --json`.**
- `niwa workspace list` and `niwa workspace check <folder>` form a new
  `workspace` group.
- `niwa sessions` is the host-wide session listing, a top-level plural with no
  subcommands.
- `--workspace <root path or registry name>`, short `-w`, selects the workspace
  for stop and cleanup when the caller isn't inside it. `niwa go -w` already
  uses that spelling for a registry name; accepting a root path too lets a
  program pass a session-listing row's `workspace_root` straight back.
- `--discard-unpushed` is cleanup's one override.
- Every one of them takes `--json`.

**Why cleanup is a new verb and not a targeted `niwa reap`.** `niwa reap`
means "reclaim every instance in this workspace whose session is already
gone": Claude Code no longer lists it, or a Codex session has passed its idle
grace. Its guide, its `niwa.verdicts/v1` document and current scripts rely on
that. A targeted form would give one verb two liveness rules: with no argument
it acts only on sessions that are gone, and with an argument it removes a
session Claude Code still lists, a stopped one. A script whose target variable
came out empty would then run the whole-workspace pass and act on other
sessions, the opposite of acting on one (D5). `reap --json` would have to print
a different kind depending on whether an argument was given. And reap's pass
also recovers tombstones, sweeps launch records and runs the unmapped-dispatch
backstop, none of which a single-session cleanup may run (R43). A separate verb
leaves reap exactly as it is (D2), and an empty target becomes a usage error
with exit 2 instead of a different command.

**Why cleanup isn't a session target on `niwa destroy`.** `niwa destroy` is
instance-scoped: it resolves an instance name only, removes every session
record that names the instance, prompts at a terminal when it finds unpushed
work, and its `--force` skips the preflight and the before-removal gate as well
as the loss check. Cleanup must never prompt (R24), its override must cover
unpushed work and nothing else, and it must touch one session's records.
Teaching destroy a second resolution mode with different prompt and override
rules would change what its flags mean for current callers (D2).

**Why these names.** "Cleanup" is the word the PRD and the people asking for
the feature already use, and it doesn't collide with `destroy`, `reap`,
`reset`, `dissociate` or watch's discard. `stop` mirrors `claude stop` and sits
beside the other verbs that take a session target. `niwa list` already lists
one workspace's instances with a bare-array `--json` that must keep its shape
(R38), and `niwa session list` already exists through the alias and means
worktree states (D11), so neither can carry the new listings. The workspace
listing and the folder check share a noun and so share a group; the session
listing spans every workspace, and cobra doesn't prefix-match, so `niwa
sessions` never resolves to the alias.

#### Alternatives Considered

**A targeted `niwa reap <target>`**: rejected for the reasons above. It puts
two liveness rules under one verb, an empty target silently runs the
whole-workspace pass, the same `--json` would print two kinds, and the pass
runs reclaim steps cleanup must not.

**`niwa destroy --session <target>`**: rejected because destroy's prompt, its
broad `--force` and its every-record removal don't fit, and changing them
changes destroy for current callers.

**`niwa list --workspaces` and `niwa list --all-sessions`**: rejected because a
flag that changes the row kind makes `niwa list --json` print three shapes
depending on flags, which R38 rules out.

**A `niwa host` group** (`niwa host workspaces`, `niwa host sessions`):
rejected because it splits the folder check from the workspace listing and adds
a noun nothing else in niwa uses.

**A `niwa worker stop` group**: rejected because it creates a group for one
verb when resume and retask already set the top-level pattern.

### Decision 3: How stop and cleanup are built

Resolved inline.

Stop and cleanup need pieces that today live inside retask, reap and destroy:
target resolution, the worker classification and settle wait, the instance
lock, the before-removal gate, the live-process rule, the unpushed-work scan,
the guarded `claude rm`, `workspace.DestroyInstance` and the on-reap settle.
They have to reach sessions that have a session record but no launch record
(R17), skip the profile and permission checks that retask's resolver runs
(R20), and do all of it without changing what retask, reap or destroy do (D2).

Key assumptions:

- A launch record with no session record has no short id, so stop refuses it
  with `state-unknown` (the short id is what `claude stop` takes), and cleanup
  can still remove its instance when its state reads as gone.
- `stopSessionFunc` stays as it is; routing it through a filtered `PATH` is a
  separate change that would affect retask too.
- The on-reap settle can run for one session record outside the pass, as
  destroy already runs it.

#### Chosen: A new resolver, a behaviour-preserving extraction, and cleanup composed from destroy's helpers

**Resolution.** A new free function, `resolveSessionTarget(root, verb, arg)`,
builds one candidate per session from the session records
(`workspace.ListSessionMappings`) joined to the launch records
(`workspace.ListLaunchRecords`) by session id and dispatch id. A session with a
record but no launch record, and a launch record with no session record, are
both candidates. It matches the six identifiers exactly, in
`resolveLaunchRecord`'s order (instance name, full instance path whose parent
is the root, session id, session name, short id, dispatch id); the first class
that matches anything wins, and it refuses with `unknown-target` or
`ambiguous-target`. `resolveLaunchRecord` and `resolveWorkerTarget` aren't
touched, so resume and retask resolve exactly as today, and neither stop nor
cleanup runs the profile, permission, saved-option or transcript checks.

**Extraction from retask.** `classify` splits into an observation step and
retask's policy. The observation, `observeWorker`, returns facts only: whether
the session is listed, whether another listed session shares its short id,
whether the listed short id matches, its activity (busy, idle, awaiting input,
attached), whether a live process is reported, whether the job state could be
read, and any stray sessions rooted at the instance. retask's `classify` keeps
its policy over those facts and refuses in the same order with the same words
and text. `waitStopped` becomes a free function, `waitSessionStopped`, and
retask's method calls it. Both changes land under retask's existing tests with
no changed assertions.

**Stop** resolves the target, refuses a non-Claude agent with
`agent-unsupported`, takes the instance lock (refusing `concurrency` and naming
the holder), lists Claude Code's sessions once and observes the worker. It
refuses a shared short id with a new word, `short-id-shared`, and an unreadable
state with `state-unknown`. A session that's already stopped returns success
with `stop_issued: false`. Otherwise it runs `claude stop` (`stop-failed` on an
error) and waits for the stop to show (`settle-timeout` past the 15-second
bound). Busy and awaiting-input sessions are stopped like idle ones, which is
the difference from retask. The lock file lives under the home directory, keyed
by the instance path, so a session whose instance was removed can still be
locked and stopped.

**Cleanup** runs every check before the first removal, so a refusal removes
nothing:

1. Resolve the target and take the instance lock (`concurrency`).
2. Read the session's state. For Claude, one listing: listed with a process or
   a running status is running, listed without is stopped, not listed means the
   agent entry is already gone, and a failed listing is `state-unknown`. For
   Codex, reap's `sessionState`: live counts as running, and unreadable is
   `state-unknown`. A running session refuses with `session-running`, whose
   detail points at `niwa stop`.
3. Judge every other session record naming the same instance with
   `sessionState`. Live or unreadable refuses with `instance-shared`; a gone one
   is left for reap.
4. When the instance is on disk, run the workspace's before-removal gate under
   a new step name, `cleanup` (refusing `removal-gate` with the gate's reason);
   then the process listing (`removal.Env.ListProcesses` and
   `Listing.Within(instancePath)`), refusing `instance-in-use` for a live
   process and `state-unknown` when the listing fails; then destroy's
   unpushed-work scan (`workspace.ScanInstance` with destroy's options). Any
   loss refuses `unpushed-work` with the losses listed, unless
   `--discard-unpushed` was given, in which case the removal goes on and the
   result lists the losses.
5. Remove in destroy's order, stopping at the first failure: the agent entry
   (`claude rm` through the guarded removal, which re-lists the session and
   refuses a running or mismatched row), then the instance (linked worktrees,
   then `workspace.DestroyInstance`), then the session record (the on-reap
   settle, which runs `[session.on_reap]` and deletes the record). A failure
   marks that record failed, the earlier ones with their outcome and the rest
   not attempted, and refuses `cleanup-incomplete`.
6. Report the launch record, lineage entry, authority copy and transcript as
   kept, each with its reason.

Neither command runs a reclaim pass. The new gate step follows the one step
name per removal pass that `reap`, `destroy`, `watch-discard` and
`worktree-sweep` already establish, so a gate script can tell a cleanup from a
destroy. Cleanup takes from the removal rule only what R25 names, the gate and
the live-process rule; the full rule also judges repository and outside-file
loss under its own definition, which would let a check the override doesn't
cover refuse for unpushed work (D6).

#### Alternatives Considered

**Calling `resolveWorkerTarget` for stop**: rejected because it refuses on
profile drift, permission settings and a missing transcript, which R20 rules
out for stop.

**Widening `resolveLaunchRecord` to read session records**: rejected because
it changes what resume and retask resolve (D2).

**A separate copy of `classify` and `waitStopped` for stop**: rejected because
two copies of the shared short-id check would drift apart; the extraction keeps
one.

**Running `runDestroyInstance` for cleanup**: rejected because it reads
destroy's package-level flags, prompts at a terminal, removes every session
record naming the instance and writes the landing path.

**Running the full removal rule for cleanup's checks**: rejected because its
repository and outside-file checks would refuse for loss the override can't
cover.

**Reusing the `destroy` gate step**: rejected because a gate couldn't tell a
cleanup from a destroy.

**Stopping a running session inside cleanup**: rejected because R23 keeps stop
and cleanup separate requests, so a program never removes a running session by
accident.

### Decision 4: `--json` on dispatch, retask and resume

Resolved inline.

The three existing verbs gain `--json` (R10 to R14), and without the flag each
must print and exit byte-identically to today, refusal wording included (R15,
D1). Three cases need care: a dispatch launched in the foreground, whose worker
output or terminal handover would mix with a document; a detached dispatch that
can't learn the session id Claude Code assigned; and resume's restore lines,
which it prints on standard output ahead of its result.

Key assumptions:

- Every retask refusal with a published word sets `workerRefusal.State`; resume
  refusals without one report `failed` with their detail.
- The authority audit line, notices and warnings these verbs print already go
  to standard error and stay there.
- The dispatch change is written against `internal/cli/dispatch.go` after the
  open pull request that changes that file has merged.

#### Chosen: Branch only at the print sites and on the way out

- Each verb registers a `--json` boolean, and its body runs unchanged. At the
  print site, `if !jsonOut` keeps today's print statements exactly; the other
  branch encodes the verb's result document. retask keeps the `retaskResult` it
  now discards and reports `stopped_first` from its `Stopped` field.
- When `--json` was given and the command returns an error, a helper,
  `emitRefusalIfJSON`, prints a `niwa.refusal/v1` document on standard output
  and returns the same error value. `cli.Execute` then prints the same human
  line on standard error and exits with the same code as without the flag. The
  reason comes from the error: a `workerRefusal` gives its `State`; dispatch's
  new typed errors give theirs; anything else gives `failed`.
- Usage errors on these three verbs keep exit 1. Under `--json` their argument
  validators also print a refusal with reason `usage`, returning the same error.
- **Foreground dispatch.** Under `--json` without `--detach`, dispatch refuses
  with `detach-required` as its first step, before any instance, launch record
  or session record exists. niwa never adds `--detach` itself.
- **Session id not learned.** The detached capture failure becomes a typed
  error whose `Error()` text is unchanged and which also carries the dispatch
  id, instance name and instance path. Under `--json` it becomes a
  `session-unknown` refusal whose `session` member carries those three fields.
- **Resume's restore lines.** Under `--json` they go to standard error; without
  the flag they stay on standard output.
- Each verb's change lands with golden tests recorded before the change:
  flagless standard output, standard error and exit code for a success and for
  the unknown-target, ambiguous-target and busy refusals, with ids and paths
  fixed by the test, matched byte for byte afterwards.

With every new branch behind `jsonOut`, the flagless path runs the same
statements in the same order, and the golden tests prove it rather than assume
it (D1). Returning the original error keeps the one place that decides
standard-error text and exit codes, `cli.Execute`, untouched. Requiring
`--detach` is a check on a flag niwa already parses, so it runs first and
refuses before anything is created (R11).

#### Alternatives Considered

**Intercepting `--json` refusals globally in `cli.Execute`**: rejected because
it changes the error path every command shares and needs per-command knowledge
there (D1, D2).

**A different exit code for refusals under `--json`**: rejected because the
same refusal would exit differently depending on a flag (R6).

**Converting a foreground dispatch to a detached one under `--json`**: rejected
because it changes how the session is launched (R11, R40).

**Putting resume's restore lines in the document**: rejected because they're
human text about restored commits; R14 asks for a `restored` fact in the
document and the lines on standard error.

**Separate commands for program use**: rejected because they'd duplicate three
verbs' flags and resolution for nothing a flag doesn't already give.

### Decision 5: Where the listings and the folder check get their data

Resolved inline.

The workspace listing, the host-wide session listing and the folder check must
write nothing, take no lock, wait on nothing, repair nothing and make no
network call (D7, R41). They still have to report registry entries whose root
is gone (R32), a root registered twice or through a link (R34), and an
interrupted configuration refresh (R37). `config.Discover` and `config.Load`,
which every workspace-aware command uses today, can rename `.niwa.prev` back
into place or wait on the snapshot lock.

Key assumptions:

- `EnumerateInstances`, `IsSingleInstanceLayout`, `LoadState`,
  `ListSessionMappings`, `ListLaunchRecords` and `sessionState` take no lock;
  each is a directory or file read today.
- `RegisteredNames` dropping names that hold control characters is
  acceptable, since such a name can't be printed safely; the reference page
  says so.

#### Chosen: A stat-only root probe, the registry's exported functions, and parse without discovery

**The root probe.** One read-only function, `probeWorkspaceRoot`, answers for a
path with `ok` or one of four words using only `os.Lstat`, `os.Stat` and
`os.ReadDir`: `root-missing`, `root-unreadable`, `mid-refresh` (no
`.niwa/workspace.toml`, but `.niwa.prev/workspace.toml` present) and
`not-a-workspace`. It never calls `config.Discover`, takes no lock and renames
nothing.

**`niwa workspace list`** reads the global config with
`config.LoadGlobalConfig`. A missing file gives an empty listing and exit 0; a
read or parse error refuses with `global-config-unreadable` or
`global-config-invalid`. Names come from `RegisteredNames`, each entry from
`LookupWorkspace`, and the root is the entry's `Root`, the field `niwa go`
trusts. A row whose probe isn't `ok` carries its reason and no counts.
Otherwise the instance count is the number of `workspace.EnumerateInstances`
results, plus one when `workspace.IsSingleInstanceLayout` holds, and the
repository count is the number of distinct repositories across each instance's
recorded state (`workspace.LoadState`). An instance whose state can't be read
still counts as an instance, adds no repositories, and is counted in an
`unreadable_instances` field.

**`niwa sessions`** reads the same registry and groups roots by
`workspace.CanonicalPath`, so a root registered twice or through a link appears
once with every name bound to it. For each root it runs the probe, reads the
session records (a missing store means no sessions; a read error marks the
workspace `sessions-unreadable` and the listing goes on), and reads the launch
records to fill identity fields a session record lacks. There's one row per
session record, ordered by canonical root then session id. An identity value is
kept only when it passes the format check niwa already has for it and holds no
control character. The instance path is derived as the root joined with the
instance name, never copied from a record. `exists` comes from reap's
`sessionState` as `yes`, `no` or `unknown`, and `has_instance` from an
`os.Lstat` of the derived path. A launch record's environment and settings are
never read into a row.

**`niwa workspace check <folder>`** refuses at the first of these that
applies: the folder must exist and be a directory (`folder-missing`); its own
`.niwa/workspace.toml` absent and `.niwa.prev/workspace.toml` present is
`mid-refresh`; a folder that isn't itself a root gets `not-workspace-root`
(with the enclosing `root`) or `not-in-workspace`, told apart by
`workspace.ClassifyCwd`, which only stats; then `os.ReadFile` on the config
(`config-unreadable`), a syntax-only TOML decode into a generic map
(`config-syntax`), and `config.Parse` (`config-invalid`). Parse warnings travel
in the success document, along with the registry names bound to the canonical
root when the global config reads; when it doesn't, the names are left out and
a warning says why.

Reading the file and calling `config.Parse` gives the same validation as
`config.Load` with no lock and no write. Splitting syntax from validation
yields R37's two distinct words without matching error text. Grouping by
`CanonicalPath` is how R34 defines "the same workspace", and it's the function
the launch-record matcher already uses for that job. Reusing `sessionState`
gives reap and the listing one definition of "exists", Codex's idle grace
included (R35). The recorded repositories are the offline count R33 asks for.

#### Alternatives Considered

**`config.Discover` or `config.Load` for the folder check**: rejected because
they walk upward, can repair an interrupted refresh, and can wait on the
snapshot lock (R36, R41).

**Counting repositories declared in the configuration**: rejected because a
source without an explicit list needs a forge call per organisation (R33).

**Hiding stale registry entries**: rejected because a program couldn't explain
to a person why a workspace shows no sessions (R32).

**Reading Claude Code's own session listing as the source**: rejected because
the listing reports niwa's session records; Claude Code's listing answers only
whether each one still exists.

**Comparing roots as raw strings**: rejected because old registries hold one
root under two names or through a link, which would list its sessions twice.

## Decision Outcome

### Summary

niwa gains one parseable form and five new entry points, all opt-in through
`--json`. Every result is one JSON object on standard output whose first key is
`"schema": "niwa.<kind>/v1"`: a kind per command for success, and one shared
`niwa.refusal/v1` for every refusal, carrying `command`, `request`, a `reason`
word from one closed set, a human `detail`, and members a particular reason
adds. A new package, `internal/clidoc`, owns the kinds, the identity object,
the reason set and the encoder, and a test keeps it in step with the new
reference page, `docs/guides/program-results.md`. Exit codes are 0 for success
or nothing to do, 1 for a refusal and 2 for a usage error on the new commands;
dispatch, retask and resume keep theirs.

The new commands are `niwa stop <target>`, `niwa cleanup <target>`, `niwa
workspace list`, `niwa workspace check <folder>` and `niwa sessions`. Stop and
cleanup resolve their target with a new resolver over both the session records
and the launch records, using the same six identifiers, order and
`unknown-target`/`ambiguous-target` words as retask, and they accept
`--workspace` with a root path or a registry name. Stop reuses retask's
observation of a worker and its settle wait, both lifted out of retask's
methods by a refactor that leaves retask's refusals and tests as they are, and
it stops busy and awaiting-input sessions that retask would refuse. Cleanup is
a separate verb, not a targeted `niwa reap`, so reap keeps meaning "reclaim
instances whose sessions are gone" and an empty target can never turn a
single-session cleanup into a whole-workspace pass. It refuses a running
session (pointing at `niwa stop`), an instance another session may still use,
anything niwa can't read, a live process in the instance, the workspace's
before-removal gate, and unpushed work as `niwa destroy` measures it unless
`--discard-unpushed` is given. Only after every check passes does it remove the
agent entry, the instance and the session record in destroy's order, reporting
each record's outcome and stopping at the first failure with
`cleanup-incomplete`.

The listings and the folder check read the registry only through its exported
functions and probe each root with stat calls alone, so a deleted root, a
non-workspace, an unreadable directory and an interrupted refresh each get a
word instead of an error, and nothing is locked, repaired or fetched. The
session listing groups roots by their resolved path and keeps only identity
values that pass niwa's own format checks. On dispatch, retask and resume,
`--json` is checked at the print site and on the way out and nowhere else, so
the flagless path runs the same statements as today. Dispatch under `--json`
requires `--detach`, and a detached dispatch that can't learn its session id
refuses with `session-unknown` while still naming the dispatch id and instance
it created. Each verb's change ships with golden tests that pin its flagless
output and exit codes.

### Rationale

The pieces reinforce each other through one rule: new behaviour sits behind a
new flag or a new verb, and shared code moves only through refactors that the
existing tests pin. That's what lets the form be uniform (one refusal kind, one
identity object, one vocabulary reused from retask) without touching the
flagless output of the three existing verbs or the meaning of `reap`, `destroy`
and `niwa list`. A separate cleanup verb is the clearest case: it can carry a
stricter contract (one session, no prompt, an override for unpushed work only)
precisely because it doesn't have to be backwards compatible with anything.

The main cost is surface. niwa gets five more commands, a new package and a new
removal-gate step that gate authors may need to handle. A second resolver lives
beside `resolveLaunchRecord`, matching the same identifiers by the same rules,
and the two have to stay in step; a shared table test over both keeps them
honest. Requiring `--detach` for a parseable dispatch means a program can't
get a document from a foreground launch, which is accepted because a
foreground launch hands the terminal to the worker anyway.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
