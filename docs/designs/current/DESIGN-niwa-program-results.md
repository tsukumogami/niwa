---
schema: design/v1
status: Current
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
decision: |
  Each result is a JSON document with its own versioned kind
  (`niwa.dispatch/v1`, `niwa.stop/v1`, `niwa.cleanup/v1` and so on), and every
  refusal is one shared `niwa.refusal/v1` document with a stable reason word,
  all built from a new `internal/clidoc` package and described on one
  reference page. dispatch, retask and resume gain a `--json` flag that
  branches at their print sites and leaves the flagless output byte-identical,
  pinned by golden tests written first. Four new verbs cover the rest: `niwa
  stop`, built on helpers extracted from retask; `niwa cleanup`, which removes
  one named session's instance and record after every check passes and asks
  the before-removal gate as a destroy; `niwa sessions`; and `niwa workspace
  list|check`, which read the registry through its exported functions. Two
  kinds are reserved for a per-session facts read and workspace-creation
  progress.
rationale: |
  New behaviour sits behind a new flag or a new verb, and shared code moves
  only through refactors that existing tests pin, so the form can be uniform
  without touching what current callers of dispatch, retask, resume, reap,
  destroy or list see. Cleanup is a new verb rather than a targeted reap
  because reap means "reclaim what is already gone" and a one-session removal
  needs a stricter contract: one target, no prompt, refusal of a running
  session, and an override for unpushed work only. Per-command kinds let each
  result change on its own schedule, and one refusal kind lets a program
  branch on a reason word without reading prose. The cost is five new
  commands, a second resolver that must stay in step with retask's, and a
  gate that can't tell a cleanup from a destroy.
upstream: docs/prds/PRD-niwa-program-results.md
decision_provenance: inline-resolved
---

# DESIGN: Program-readable session results

## Status

Current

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
- **D10. Build on the disk-floor change.** The free-disk launch floor (#591)
  changed `internal/cli/dispatch.go`, `internal/cli/create.go`,
  `internal/config/{config,registry,session}.go` and the functional suite's
  `suite_test.go` and `dispatch_steps_test.go`. The dispatch flag and the
  functional-suite step registration are written against those files as #591
  left them. The registry is read only through its exported functions.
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
target, folder or workspace as the caller gave it, and cleanup's
`discard_unpushed` when that flag was given), `reason` (a word from one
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
  program pass a session-listing row's `workspace_root` straight back. A path
  must resolve to a root the registry holds, so the flag can't point cleanup,
  and the gate and on-reap commands it runs, at an arbitrary directory that
  happens to hold a workspace file.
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
is the root, session id, session name, short id, dispatch id). One rule is
stricter than resume's and retask's first-class-wins: when the argument
matches in two classes and the matches are different sessions (a session name
equal to another session's short id, say), the resolver refuses with
`ambiguous-target` rather than picking one, because stop and cleanup act
without a person confirming the target. Otherwise it refuses with
`unknown-target` or `ambiguous-target` exactly as retask does.
`resolveLaunchRecord` and `resolveWorkerTarget` aren't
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
by the derived canonical instance path, so two spellings of one instance take
the same lock and a session whose instance was removed can still be locked and
stopped.

**Cleanup** runs every check before the first removal, so a refusal removes
nothing:

1. Resolve the target, check its records, look at the instance directory, and
   only then take the instance lock (`concurrency`). The instance directory is
   derived as the canonical root joined with the instance name, which must be
   a single path element; a record's stored path is never used for removal.
   The record checks come first. A session id or short id niwa wouldn't pass
   to a command, an instance name niwa derives no path from, or a session
   record whose stored path disagrees with the derived one, refuses with
   `invalid-record`, the word stop and retask give a record fault: the record
   is what's wrong, not the session's state, and `state-unknown` would send a
   program to retry a refusal that retrying can't clear. An agent niwa doesn't
   know, or launches no background worker for, refuses with
   `agent-unsupported`. Then the look on disk: a symlinked instance directory
   or a directory that isn't a niwa instance refuses with `state-unknown`.
   The lock comes last; it's keyed by the derived path, so it can be taken
   for an instance whose directory is gone.
2. Read the session's state. For Claude, one listing: listed with a process or
   a running status is running, and listed without is stopped. Not listed
   means the agent entry is already gone only when reap's own rule agrees (no
   job record for the session in Claude Code's jobs directory); a listing that
   omits a session whose job record is still present, a failed listing, or a
   row niwa can't parse is `state-unknown`. That keeps a program running niwa
   with a different `HOME` or `CLAUDE_CONFIG_DIR`, whose listing comes back
   empty, from reading a live session as gone. For
   Codex, reap's `sessionState`: live counts as running, and unreadable is
   `state-unknown`. A running session refuses with `session-running`, whose
   detail points at `niwa stop`.
3. Judge every other session record naming the same instance with
   `sessionState`. Live or unreadable refuses with `instance-shared`; a gone one
   is left for reap.
4. Run the workspace's before-removal gate with step `destroy`, exactly as
   `niwa destroy` asks it (refusing `removal-gate` with the gate's reason).
   It is asked even when the instance is already gone, since the gate is
   also given the session ids and may keep a session's records. When the
   instance is on disk, run the process listing (`removal.Env.ListProcesses` and
   `Listing.Within(instancePath)`), refusing `instance-in-use` for a live
   process and `state-unknown` when the listing fails; then destroy's
   unpushed-work scan (`workspace.ScanInstance` with destroy's options). Any
   loss refuses `unpushed-work` with the losses listed, unless
   `--discard-unpushed` was given, in which case the removal goes on and the
   result lists the losses. Then the linked worktrees are read again (their
   configuration and a fresh status) and the processes listed a second time,
   a changed or unreadable worktree refusing `state-unknown` and a new process
   `instance-in-use`. When `claude rm` is to run, the session's job directory
   gets destroy's vet last, a failure refusing `state-unknown`. All of these
   run before the first removal, so each refuses with nothing removed.
5. Remove in this order, stopping at the first failure: the agent entry
   (`claude rm` through the guarded removal, which re-lists the session and
   refuses a running or mismatched row), then the instance (linked worktrees
   and `workspace.DestroyInstance` on the derived path), then the session
   record (the on-reap settle, which runs `[session.on_reap]` and deletes the
   record). A failure marks that record failed, the earlier ones with their
   outcome and the rest not attempted, and refuses `cleanup-incomplete`. A
   failed `claude rm` therefore leaves everything in place, and a failed
   instance removal after it keeps the session record for a later reap. The
   order differs from `niwa destroy`, which removes worktrees before sessions
   and carries on past a failed `claude rm`: cleanup takes the entry first so
   that the guard's last look at the session decides whether anything goes.
   Under `--discard-unpushed` the refusal lists the scanned
   losses only once the instance's removal has started, since before that the
   work is still there.
6. Report the launch record, lineage entry, authority copy and transcript as
   kept, each with its reason.

Neither command runs a reclaim pass. Cleanup asks the gate with the `destroy`
step because it does what a destroy does to an instance, and a gate written
today to protect against `destroy` has to protect against cleanup too. A new
step name would let such a gate, written as "refuse `destroy`, allow
anything else", silently wave cleanup through. Cleanup takes from the removal rule only what R25 names, the gate and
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

**A new gate step, `cleanup`**: it would follow the one-step-per-removal-pass
pattern (`reap`, `destroy`, `watch-discard`, `worktree-sweep`) and let a gate
tell a cleanup from a destroy. Rejected because a gate that refuses only
`destroy` would stop protecting the instance the moment a program called
cleanup, and nothing would tell the gate's author. Telling the two apart isn't
worth a silent gap in a guard someone already relies on.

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
- The dispatch change is written against `internal/cli/dispatch.go` as the
  free-disk launch floor (#591) left it.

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
  the verb's refusals, with ids and paths fixed by the test, matched byte for
  byte afterwards. retask's include unknown-target, ambiguous-target and busy;
  resume's include unknown-target, ambiguous-target and running-session in
  place of busy; dispatch takes no target and has none of the three.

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
`enclosingWorkspaceRoot`, its own upward walk that only stats and refuses
`mid-refresh` where `config.Discover` would restore the configuration
(`workspace.ClassifyCwd` isn't used, because it calls `config.Discover`);
then `os.ReadFile` on the config
(`config-unreadable`), a syntax-only TOML decode into a generic map
(`config-syntax`), and `config.Parse` (`config-invalid`). Parse warnings travel
in the success document, along with the registry names bound to the canonical
root when the global config reads; when it doesn't, the names are left out and
a warning says why.

Reading the file and calling `config.Parse` gives the same validation as
`config.Load` with no lock and no write. `Parse` takes the file's bytes and
decodes them in memory: it opens no other file and resolves no `vault://`
reference (it checks their shape only), so the check runs no provider and
makes no network call. `TestWorkspaceCheckRunsOffline` gives the check a
config whose vault references and overlay names point at nothing reachable,
with nothing on `PATH`, and asserts it still succeeds offline, so the test
fails if `Parse` ever starts resolving them. Splitting syntax from validation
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

### Decision 6: Where end-to-end coverage lives, and how cleanup reaches existing guards

Resolved inline.

Two choices surfaced while writing the architecture. niwa's practice is to
ship a `@critical` functional scenario with each user-facing command, and new
functional steps register in `test/functional/suite_test.go`, which the
free-disk launch floor (#591) also changed. And two existing tests pin who may
reach the on-reap runner (`TestOnReap_CallSites`) and which functions may
remove an instance (`TestRemovalCallers_EveryCallerIsAccountedFor`); cleanup
needs both.

Key assumptions:

- A single-record settle helper in `destroy_session.go` is the same code path
  destroy's session step already runs for each record.

#### Chosen: One functional feature for every command; cleanup goes through destroy's file for on-reap and registers as a gated remover

Each command carries unit tests for every refusal and outcome it adds. The
`@critical` scenarios for all of them live together in
`test/functional/features/program_results.feature`, which landed with
`dispatch --json` (#607), on top of #591's changes to `suite_test.go`.
Cleanup settles its session record through a new helper in
`destroy_session.go`, which is already on the on-reap call-site list, so that
list doesn't change. It is added to `removalCallers` as a gated caller, which
is what that test asks of every new removal path, and the test checks that
cleanup asks the gate before it removes anything.

#### Alternatives Considered

**A functional scenario shipped with each command separately**: rejected
because each would register steps in `suite_test.go`, which #591 was also
changing, tying every command to that change when the commands themselves
didn't depend on it.

**Adding `cleanup.go` to the on-reap call-site list**: viable, but it widens a
list whose purpose is to keep the runner's callers few; reaching it through
destroy's existing file keeps one place that settles a session record outside
a pass.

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
agent entry, then the instance, then the session record, reporting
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

The main cost is surface. niwa gets five more commands and a new package. A
second resolver lives beside `resolveLaunchRecord`, matching the same
identifiers in the same order but refusing a cross-class collision that
retask's resolver would settle by order, and the two have to stay in step; a
shared table test over both keeps them honest. A before-removal gate can't
tell a cleanup from a destroy, which is accepted so that every gate that
guards destroy guards cleanup too. Requiring `--detach` for a parseable dispatch means a program can't
get a document from a foreground launch, which is accepted because a
foreground launch hands the terminal to the worker anyway.

## Solution Architecture

### Overview

The work splits into one shared package, three behaviour-preserving
refactors, five new commands and a flag on three existing ones. The shared
package defines what a document looks like. The refactors move code out of
retask and add a resolver beside the existing one, so stop and cleanup can
reuse retask's and destroy's checks without either command changing. The new
commands compose those pieces. The flag on dispatch, retask and resume touches
only the print site and the error path of each.

### Components

**`internal/clidoc` (new package).** Holds:

- the kind constants (`KindDispatch = "niwa.dispatch/v1"` and so on, including
  the reserved `niwa.session.facts/v1` and `niwa.create.progress/v1`, which no
  command prints yet);
- `Session`, the identity object, with the eight R8 fields as `omitempty`
  strings;
- `Refusal`, with `Schema`, `Command`, `Request`, `Reason`, `Detail` and the
  optional `Session`, `Losses`, `Records` and `Root` members;
- the closed reason set, a table of word and one-line meaning, with a lookup
  that maps any word not in the table to `failed`;
- `Encode(w io.Writer, doc any) error`, which writes one object with HTML
  escaping off and a trailing newline;
- `Clean(s string) (string, bool)`, which drops a value holding a control
  character, invalid UTF-8 or a bidirectional override character.

It imports nothing from `internal/cli`, so the commands depend on it and not
the other way round.

The package landed in two steps. The first (#605) carried every kind, member
and word the other commands print. `KindDispatch`, the `Refusal` `Session`
member and the `detach-required`, `session-unknown` and `disk-floor` words are
only printed by `niwa dispatch --json`, so they arrived with it (#607). That
way no constant or member sat in the package, and no word on the reference
page, before a command printed it.

**`docs/guides/program-results.md` (new page).** Lists every kind with its
fields, the reason set, the exit codes, the versioning rule, the two reserved
kinds and the creation-progress stream. A unit test in `internal/clidoc` reads
the page and fails when a word or kind in the package is missing from it, or
the page names one the package lacks. The guide list in niwa's `CLAUDE.md`
gains an entry for it.

**Retask extraction (`internal/cli/worker_observe.go`, new).**
`observeWorker(rows, jobState, mapping) workerObservation` returns facts only;
retask's `classify`, still in `retask.go`, becomes its policy over those facts,
same order, same words, same text. `waitSessionStopped(ctx, list, sessionID,
shortID, bound, poll)` is the free form of `waitStopped`, which now calls it.
retask's existing tests pass with no changed assertions.

**Session target resolution (`internal/cli/session_target.go`, new).**
`resolveSessionTarget(root, verb, arg) (sessionCandidate, error)` joins the
session records and the launch records into candidates and matches the six
identifiers in `resolveLaunchRecord`'s order, refusing with the
`workerRefusal` words `unknown-target` and `ambiguous-target` (including the
cross-class collision Decision 3 describes).
`resolveWorkspaceFlag(value) (root string, err error)` turns `--workspace` into
a root: an absolute path is canonicalised and must equal the canonical `Root`
of some registry entry, and anything else is looked up with `LookupWorkspace`
and its `Root` canonicalised. The result must pass the root probe. A name or
path the registry doesn't hold, an unreadable global config, or a root whose
probe isn't `ok` refuses with `workspace-unknown`, and the detail
names the probe's word when there is one. With no flag, the root is
discovered from the working directory as resume and retask do today.

**`niwa stop` (`internal/cli/stop.go`, new).** Resolution, the agent check,
the instance lock through `tryInstanceLockFunc`, one listing through the same
seam retask uses, `observeWorker`, `stopSessionFunc` and
`waitSessionStopped`. It prints `niwa.stop/v1` with `session`, `prior_state`
(`busy`, `idle`, `awaiting-input`, `attached` or `stopped`) and
`stop_issued`. An attached session, one with a terminal attached to it, is
stopped like any other running session; `claude stop` ends it and the
attached terminal sees the session end.

**`niwa cleanup` (`internal/cli/cleanup.go`, new).** The checks and removal
order of Decision 3. The removal gate is built with
`newRemovalGate(root, removeStepDestroy, ...)`, the step `niwa destroy`
already uses, so `removal_gate.go` doesn't change. The guarded `claude rm` runs under
`withRemovalSession`, the instance goes through `newDestroyWorktrees` and
`workspace.DestroyInstance`, and the session record is settled through a new
single-record helper in `destroy_session.go`, so the on-reap runner keeps its
current list of call sites. The cleanup function is added to
`removalCallers` in `removal_callers_test.go` as a gated caller, which is the
deliberate act that test asks of every new removal path. It prints
`niwa.cleanup/v1` with `session`, `records` (one entry per record: `name`,
`outcome` of `removed`, `already-gone`, `not-applicable` or `kept`, and a
`reason` for kept ones; a `cleanup-incomplete` refusal's `records` also use
`failed` and `not-attempted`) and `losses` (present when `--discard-unpushed` let
unpushed work go).

**Root probe and the workspace group (`internal/cli/workspace_probe.go` and
`internal/cli/workspace_cmd.go`, new).** `probeWorkspaceRoot(root) string` in
`workspace_probe.go`, and in `workspace_cmd.go` the `workspace` command with
its `list` and `check` subcommands, as Decision 5 describes. It prints
`niwa.workspace.list/v1` (`workspaces`: `name`, `root`, `state`,
`instances`, `repos`, `unreadable_instances`) and `niwa.workspace.check/v1`
(`folder`, `root`, `names`, `warnings`).

**`niwa sessions` (`internal/cli/sessions_cmd.go`, new).** Prints
`niwa.session.list/v1` with `workspaces` (one per canonical root: `root`,
`names`, `state`) and `sessions` (one per session record: `session`, `exists`,
`has_instance`, `created`).

**The shared refusal emitter (`internal/cli/json_refusal.go`, new).** Holds
`emitRefusalIfJSON` and the mapping from a returned error to a reason word.
Every command that takes `--json`, new or existing, sends its errors through
it, so all of them print refusals the same way.

**The flag on existing verbs.** `retask.go`, `resume.go` and `dispatch.go`
each register `--json` and branch at their print sites. Dispatch's
`detach-required` check, its refusal mapping and the typed error for the
session-id capture failure, whose `Error()` text is unchanged, live in a new
`dispatch_json.go`; the check runs in `runDispatchCommand` before
`runDispatch` starts.

### Key Interfaces

```go
// internal/clidoc
type Session struct {
    DispatchID    string `json:"dispatch_id,omitempty"`
    SessionID     string `json:"session_id,omitempty"`
    ShortID       string `json:"short_id,omitempty"`
    SessionName   string `json:"session_name,omitempty"`
    InstanceName  string `json:"instance_name,omitempty"`
    InstancePath  string `json:"instance_path,omitempty"`
    WorkspaceRoot string `json:"workspace_root,omitempty"`
    Agent         string `json:"agent,omitempty"`
}

type Refusal struct {
    Schema  string            `json:"schema"`  // always "niwa.refusal/v1"
    Command string            `json:"command"` // "stop", "cleanup", ...
    Request map[string]string `json:"request"` // {"target": ...} or {"folder": ...}
    Reason  string            `json:"reason"`
    Detail  string            `json:"detail"`
    Losses  []Loss            `json:"losses,omitempty"`
    Records []RecordOutcome   `json:"records,omitempty"`
    Root    string            `json:"root,omitempty"`
    Session *Session          `json:"session,omitempty"` // added with dispatch --json
}

// One piece of work cleanup's unpushed-work scan found, in the scan's terms.
// Repo is left out when the repository's name fails Clean: a name niwa can't
// print safely is never guessed, and Kind and Detail still say what the work
// is.
type Loss struct {
    Repo   string `json:"repo,omitempty"`   // repository directory in the instance
    Kind   string `json:"kind"`             // the scan's own kind word, e.g. unpushed commits
    Detail string `json:"detail,omitempty"` // niwa-written, cleaned
}

// What happened to one of the session's records.
type RecordOutcome struct {
    Name    string `json:"name"`    // agent-entry, instance, session-record, launch-record, lineage, authority, transcript
    Outcome string `json:"outcome"` // removed, already-gone, not-applicable, kept, failed, not-attempted
    Reason  string `json:"reason,omitempty"`
}

func Encode(w io.Writer, doc any) error
```

Each success kind is a struct in `internal/cli`, next to the command that
prints it, with `Schema` first and the fields the Components entries above
list for it: the stop, session-list, workspace-list and workspace-check
documents are `stopDoc` in `stop.go`, `sessionListDoc` in `sessions_cmd.go`,
and `workspaceListDoc` and `workspaceCheckDoc` in `workspace_cmd.go`, and the
dispatch, retask, resume and cleanup ones sit beside their commands the same
way. `internal/clidoc` holds only the shared pieces above. The reference page
is the full field list.

The reason set, with the commands that print each word:

| Words | Printed by |
|-------|------------|
| `unknown-target`, `ambiguous-target` | retask, resume, stop, cleanup |
| retask's other published state words, unchanged | retask; resume also prints `instance-occupied`, `transcript-gone` and `policy-tightened` |
| `usage`, `failed` | every command |
| `detach-required`, `session-unknown`, `disk-floor` | dispatch (added with `dispatch --json`; `disk-floor` is the free-disk admission refusal, wrapped at dispatch's call site with its text unchanged) |
| `agent-unsupported` | stop, cleanup, resume (retask's word too) |
| `short-id-shared` | stop, cleanup |
| `stop-failed`, `settle-timeout` | stop (both are retask's words too) |
| `state-unknown` | stop, cleanup, resume (retask's word too) |
| `concurrency` | stop, cleanup (retask's word too) |
| `invalid-record` | stop, cleanup, resume (retask's word too) |
| `session-running`, `instance-shared`, `instance-in-use`, `removal-gate`, `unpushed-work`, `cleanup-incomplete` | cleanup |
| `workspace-unknown` | stop and cleanup with `--workspace` |
| `global-config-unreadable`, `global-config-invalid` | workspace list, sessions |
| `folder-missing`, `mid-refresh`, `not-workspace-root`, `config-unreadable`, `config-syntax`, `config-invalid` | workspace check |
| `not-in-workspace` | workspace check, and retask, resume, stop, cleanup and dispatch for a working directory outside any workspace (stop and cleanup only without `--workspace`) |

Row states in the listings reuse the probe's words (`ok`, `root-missing`,
`root-unreadable`, `mid-refresh`, `not-a-workspace`) plus
`sessions-unreadable`; they describe a row, not a refusal, so they're listed
separately on the reference page.

Exit codes: 0 for success, including a stop of an already-stopped session and
a cleanup that found nothing left to remove; 1 for a refusal; 2 for a usage
error on the five new commands. Dispatch, retask and resume keep exit 1 for
every failure, with or without `--json`, except a dispatch stopped by a
signal, which runs its failure path and then ends by that signal, as it did
before.

### Data Flow

A stop or cleanup call: parse flags (a usage error exits 2 with a `usage`
refusal under `--json`), pick the root (`--workspace` or discovery), resolve
the target, take the instance lock, read state, act, print one document. A
refusal at any step returns a `workerRefusal`-shaped error; under `--json` the
command prints the matching `niwa.refusal/v1` before returning it, and
`cli.Execute` prints the human line on standard error and exits 1.

A listing call: `LoadGlobalConfig`, then for each registered name
`LookupWorkspace`, `CanonicalPath`, `probeWorkspaceRoot`, and the per-root
reads (`EnumerateInstances` and `LoadState` for the workspace listing;
`ListSessionMappings`, `ListLaunchRecords` and `sessionState` for the session
listing). Each value passes through `clidoc.Clean` and the matching format
check before it lands in a row. Nothing is written.

A flagged dispatch, retask or resume: the command runs as today; at its print
site it fills a `clidoc.Session` from the values it already holds and encodes
its kind; on an error, `emitRefusalIfJSON` encodes the refusal and the error
continues to `cli.Execute` unchanged.

## Implementation Approach

The work shipped in two changes. #605 carried Phases 1 to 9: the shared
form, the retask extraction, target resolution, stop, cleanup, the listings,
the folder check and `--json` on retask and resume. #607 carried Phases 10 and
11, `--json` on dispatch and the functional scenarios, written against
`internal/cli/dispatch.go` and `test/functional/suite_test.go` as the
free-disk launch floor (#591) left them. The three existing verbs each have
golden tests of their flagless output, recorded against the unchanged command,
so the byte-identity claim is checked rather than assumed. Their refusal cases
differ by verb: retask's cover unknown-target, ambiguous-target and busy,
resume's cover unknown-target, ambiguous-target and running-session, and
dispatch's cover none of those, since dispatch takes no target. Nothing here edits
`registry.go`; every registry read goes through `LoadGlobalConfig`,
`RegisteredNames` and `LookupWorkspace`.

### Phase 1: The shared form

Create `internal/clidoc` with the kinds, `Session`, `Refusal`, `Loss`,
`RecordOutcome`, the reason set, `Encode` and `Clean`, and write
`docs/guides/program-results.md` with the test that keeps the two in step.
Add the shared refusal emitter, `emitRefusalIfJSON`, which every command
that takes `--json` uses. Add the page to the guide list in `CLAUDE.md`.

Deliverables:
- `internal/clidoc/clidoc.go`, `internal/clidoc/reasons.go` and tests
- `internal/cli/json_refusal.go` and tests
- `docs/guides/program-results.md`
- `CLAUDE.md` guide-list entry

### Phase 2: Retask extraction

Split `classify` into `observeWorker` and retask's policy, and free
`waitStopped` as `waitSessionStopped`. A pure refactor: retask's tests pass
unchanged, and new unit tests cover `observeWorker` directly.

Deliverables:
- `internal/cli/worker_observe.go` (`observeWorker` and `waitSessionStopped`)
- `internal/cli/retask.go` (refactor only)
- `internal/cli/worker_observe_test.go`

### Phase 3: Session target resolution

Add `resolveSessionTarget` and `resolveWorkspaceFlag`, with a table test that
runs the same identifier cases through both resolvers and shows they agree on
every session that has a launch record.

Deliverables:
- `internal/cli/session_target.go` and tests

### Phase 4: `niwa stop`

Deliverables:
- `internal/cli/stop.go` and tests, including a session with no launch record,
  a busy session, an already-stopped session, a shared short id and a held lock

### Phase 5: `niwa cleanup`

Adds the single-record settle helper in
`destroy_session.go`, the `removalCallers` entry, and a sentence in
`docs/guides/ephemeral-session-instances.md` saying cleanup asks the
before-removal gate with step `destroy`. Tests cover each refusal before any
removal, `--discard-unpushed`, a failure at each removal step, a session
missing from an empty listing while its job record remains, a link inside the
instance pointing outside it, the sentinel check on launch-record values, and
a check that reap, destroy and their tests are unchanged.

Deliverables:
- `internal/cli/cleanup.go` and tests
- `internal/cli/destroy_session.go` (one new helper)
- `internal/cli/removal_callers_test.go` (one new entry)
- `docs/guides/ephemeral-session-instances.md`

### Phase 6: `niwa workspace list` and `niwa workspace check`

Adds the root probe.

Deliverables:
- `internal/cli/workspace_probe.go` and tests
- `internal/cli/workspace_cmd.go` and tests, including a stale registry entry,
  a mid-refresh folder and each folder-check refusal

### Phase 7: `niwa sessions`

Deliverables:
- `internal/cli/sessions_cmd.go` and tests, including a root registered twice,
  a root reached through a link, a record holding a control character and a
  workspace whose session store can't be read

### Phase 8: `--json` on retask

Golden tests of flagless output, standard error and exit codes were recorded
against the unchanged command, and the command with the flag passes them as
recorded.

Deliverables:
- `internal/cli/retask.go` (print site and flag)
- `internal/cli/testdata/retask_flagless/` golden files and
  `internal/cli/retask_golden_test.go`

### Phase 9: `--json` on resume

The same golden tests; the restore lines move to standard error only under the flag.

Deliverables:
- `internal/cli/resume.go` (print site, flag and restore-line writer)
- `internal/cli/testdata/resume_flagless/` golden files and
  `internal/cli/resume_golden_test.go`

### Phase 10: `--json` on dispatch

Written against `internal/cli/dispatch.go` as #591 left it. Golden tests of
the flagless success and refusal output, without the unknown-target,
ambiguous-target and busy cases, since dispatch takes no target; plus the
`detach-required` check and the typed capture-failure error.

Deliverables:
- `internal/cli/dispatch.go` (flag and print site)
- `internal/cli/dispatch_json.go` (early check, refusal mapping, typed error)
  and tests
- `internal/cli/testdata/dispatch_flagless/` golden files and
  `internal/cli/dispatch_golden_test.go`

### Phase 11: Functional scenarios

Adds `@critical` Gherkin scenarios for stop, cleanup, the two listings, the
folder check, and `--json` on each of the three existing verbs. New steps
register in `test/functional/suite_test.go` as #591 left it.

Deliverables:
- `test/functional/features/program_results.feature`
- `test/functional/program_results_steps_test.go` and its registration in
  `test/functional/suite_test.go`

## Security Considerations

niwa runs as the invoking user, and the new commands add no privilege. The
concerns are the reach of a command that removes a directory without
prompting, what niwa trusts on disk, and what a document might carry out of a
record.

### Deriving what gets removed

Session records and launch records are files in the person's own workspace
tree, written with mode 0600, but they can be damaged or edited, and a program
driving niwa makes cleanup easier to reach than a person at a terminal would.
So cleanup never takes a removal path from a record. It derives the instance
directory as the canonical workspace root joined with the instance name,
requires the name to be a single path element, refuses a symlinked instance
directory, and requires the directory to be a niwa instance before it removes
anything. If a record's stored path disagrees with the derived one, cleanup
refuses with `invalid-record`. `--workspace` takes a root path or a registry
name; either way the root is canonicalised with `CanonicalPath`, must be a
root the registry holds, and is probed, and that one canonical root is used
for the lock, the gate and every read, so two spellings of one instance take
the same lock. Requiring a registered root means a program can't point
cleanup at a directory someone else prepared with a workspace file and have
niwa run that file's gate and on-reap commands as the user. Only the short id read from
a validated record is ever passed to `claude stop` or `claude rm`, never the
raw argument, and a target starting with `-` is a usage error.

### Checks before removal

Every check runs before the first removal, and `--discard-unpushed` covers
unpushed work only: it never skips the before-removal gate, the live-process
rule or the running-session refusal. The flag is a yes for whatever the scan
finds at the time of the call, not for the losses a refusal showed earlier:
work committed between a program's first call and its retry with the flag is
discarded too, and the result is the only place it is named. The reference
page says so and tells programs to show the result's `losses` to whoever
asked for the cleanup. A loss digest the flag would have to echo was
considered and left out, because the session is stopped before cleanup will
run at all, so new work in that gap needs something other than the session to
write it.

A session can start, or a process can enter the instance, between the checks
and the removal, and the instance lock only serialises niwa's own commands.
The guarded `claude rm` re-lists the session before it acts, and cleanup runs
the process listing again just before it removes the instance, refusing with
`instance-in-use` when a new process appears (and `state-unknown` only when
the listing can't be read). The window that's left is the one
`niwa destroy` already has, but it is wider in practice: no person reads a
prompt between the checks and the removal, so the second process listing and
the guarded re-list are the only controls inside it.
`workspace.DestroyInstance` itself refuses a symlink and any directory not
directly under the workspace root, so cleanup's own check and destroy's agree;
the cleanup tests include a link inside the instance pointing outside it, and
check that its target survives.

### Gate and on-reap commands

The before-removal gate and `[session.on_reap]` are commands the workspace
configuration chooses, and they run as the user. Cleanup asks the gate with
the step `destroy`, the step `niwa destroy` uses, so a gate written to refuse
destroys refuses cleanups too and no existing gate loses coverage. A new step
name was rejected for exactly that reason (Decision 3). Cleanup builds the environment for both commands through the code destroy
already uses, and hands them the resolved instance path and session id, not
the caller's argument.

### The `claude` binary

`stop` and `cleanup` find `claude` on `PATH` the way retask, resume, reap and
destroy do. The lookup isn't new, but stop is a new path a program can run
with no person watching, and `stopSessionFunc` doesn't use the filtered
`PATH` the removal commands use. The reference page tells a program to run
niwa with an explicit `PATH` it controls, and moving `stopSessionFunc` onto
the filtered `PATH` is left as a follow-up issue rather than folded in here,
because it would change what retask and `niwa watch` run today.

### What documents carry

Session objects and rows are built from an allow-list struct of the eight
identity fields, never by copying a record and deleting members. Environment
values and the settings document in a launch record are never read into a
result, and a test plants sentinel values in both and checks that no `--json`
output or `detail` contains them. A value that fails niwa's format check for
its field, or that holds a control character, invalid UTF-8 or a
bidirectional override character, is left out; fields that have no format
check today (the short id, the dispatch id, the session name) get one: a
fixed character set for the ids, and for the name a length cap plus a
character set of letters, digits, spaces and `-_.:/`. A Claude Code listing
row niwa can't parse reads as `state-unknown`, never as gone.

Even cleaned, every string a document carries (names, paths, `detail`,
warnings) is untrusted display text. The reference page says a program must
render it as plain text, never as markup or a link.

`detail` holds text niwa wrote. It never includes the captured output of a
gate, an on-reap command or the `claude` binary; a gate's stated reason is
cut to a fixed length and cleaned first. Every string echoed back from the
caller, `request` included, goes through the same cleaning and JSON escaping.

### Host-wide listings

`niwa sessions` and `niwa workspace list` read every registered workspace
with the user's own permissions and print absolute paths, which show the home
directory and the layout of projects the person may keep apart. The
reference page tells programs to treat this output as local. A launch record
that fails the store's owner and mode check contributes no fields to a row.
The listings write nothing, take no lock and never rename a `.niwa.prev`
directory, so reading can't change a workspace.

## Consequences

### Positive

- A program reads every niwa session result the same way: check `schema`,
  branch on `reason`, read one `session` object. No command's prose is a
  contract any more for a program that passes `--json`.
- Stop and cleanup reach sessions retask and resume can't, including those
  with no launch record and those whose configuration has drifted since
  launch.
- `niwa reap`, `niwa destroy` and `niwa list` keep their meanings and shapes,
  and the flagless output of dispatch, retask and resume is pinned by golden
  tests that didn't exist before.
- The host-wide listings make stale registry entries visible without editing
  the registry, which also helps a person debugging a machine by hand.
- The reserved kinds give the per-session facts read and creation progress a
  place to land without a version change.

### Negative

- niwa gains five commands, a package and a reference page to keep current;
  every new reason word is a contract that can't be renamed later.
- Two resolvers match the same identifiers in the same order, and they can
  drift.
- A before-removal command can't tell a cleanup from a destroy, since both
  reach it as the `destroy` step.
- `--discard-unpushed` covers whatever unpushed work the scan finds at the
  time of the call, including work that appeared after an earlier refusal.
- Under `--json`, a refusal appears on both standard output (as a document)
  and standard error (as today's line), which a program that merges the two
  streams has to expect.
- A program can't get a document from a foreground dispatch.

### Mitigations

- The reference-page test fails when a word or kind is added to the package
  without the page, or the other way round, so the contract and its
  description can't diverge silently.
- A shared table test runs every identifier case through both resolvers and
  fails when they disagree on a session both can see.
- The ephemeral-instances guide says cleanup asks the gate as `destroy`, so
  a gate author who needs to tell them apart knows to ask for a new step
  rather than assume one exists; NIWA_SESSION_IDS names the session being
  cleaned up and any other session mapped to the instance whose session is
  gone.
- A cleanup result lists every loss it discarded, and the reference page
  tells programs to show that list to whoever asked.
- The reference page says standard output carries the document and standard
  error the human line, and tells programs to read only standard output.
- `detach-required` names the fix in its detail, and a foreground launch
  hands the terminal to the worker anyway, so a program has no use for one.
- Each command carries unit tests for every refusal it adds, and the
  `@critical` scenarios in `test/functional/features/program_results.feature`
  cover every command end to end.
