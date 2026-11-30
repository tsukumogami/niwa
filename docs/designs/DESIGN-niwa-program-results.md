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
