---
schema: design/v1
status: Proposed
problem: |
  A plain `niwa apply` at a workspace root refreshes the root-managed config
  and then re-converges every instance beneath the root, including instances
  someone else is working in. niwa's release extension ends a release with
  exactly that command, and the koto and shirabe release extensions carry the
  same line. The safe form, `--no-cascade`, has to be remembered by whoever
  types or tracks the command, and a command whose safe form has to be
  remembered will eventually run in its unsafe form (issue #655).
decision: |
  `niwa apply` at a workspace root refreshes only the root-managed config by
  default. Re-converging the instances beneath the root takes a new explicit
  `--cascade` flag. `--no-cascade` stays as an accepted flag that restates the
  default and keeps its current behavior everywhere, and passing both is
  refused. The positional `niwa apply <workspace-name>` form gets the same
  default, except in the single-instance layout, where the root is the
  instance. A root apply that skipped instances prints one stderr line naming
  how many and pointing at `--cascade`, unless `--no-cascade` was passed. The
  change flips in one minor release, with a migration line in its release
  notes and no warn-only release before it. Apply inside an instance or a
  worktree doesn't change.
rationale: |
  Only a root-only default makes the tracked after-release line safe as
  written in all three release extensions without editing it, and it covers
  every person and agent who types the command at a root, not one tracked
  caller. The koto and shirabe extensions describe re-applying instances as
  the step's purpose, so their descriptions need a follow-up edit there, and a
  new tool's per-instance artifacts reach a long-lived instance when it is
  applied. Fixing the tracked line alone also needs edits in three
  repositories and leaves every other caller cascading. Refusing a bare root
  apply turns the tracked step into a failure. Skipping busy instances rests
  on a liveness signal niwa doesn't have. A config key still needs a default.
  The cost is a behavior change for anyone who relied on the cascade, which
  they learn from niwa's output and the release notes, and niwa is pre-1.0
  with a stated precedent for scope changes.
---

# DESIGN: Root apply refreshes the root unless asked to cascade

## Status

Proposed

## Context and Problem Statement

`niwa apply` picks its scope from where it runs. Inside an instance it
converges that instance and its worktrees; inside a worktree it converges only
that worktree. At a workspace root it does two things in sequence: it
materializes the root-managed config (the root `.claude/settings.json`, hooks,
permission posture and root `CLAUDE.md`), then it loops over every instance
beneath the root and runs the full per-instance apply on each
(`internal/cli/apply.go`, `runApply`, the `ApplyAll` branch; scope resolution in
`internal/workspace/scope.go` and `internal/workspace/cwd_classify.go`). The
instance loop is sequential, collects per-instance failures, and has no lock,
liveness check or session check on the instances it touches
(`internal/workspace/apply.go`, `Applier.Apply`). The positional form,
`niwa apply <workspace-name>`, resolves through `resolveRegistryScope` to the
same `ApplyAll` scope and the same loop.

`--no-cascade` already exists. With an `ApplyAll` scope it refreshes the
root-managed config, updates the registry and returns before the instance
loop; it has no effect at an instance or a worktree. It is the safe form for
anyone who only wants the root refreshed, but it has to be typed.

niwa's release extension (`.claude/shirabe-extensions/release.md`) ends a
release with three after-release steps. The last is:

```
cd "${RELEASE_WORKSPACE_ROOT:?not in a niwa workspace}" && niwa apply
```

`DESIGN-release-honours-grant.md` lists the same line for koto, shirabe and
niwa, and each of those repositories tracks it in its own release extension.
The after-release runner executes each tracked line as written. So every
release of any of the three tools re-converges every instance under the
releaser's workspace root, including instances other people or agents are
working in at that moment. `DESIGN-release-honours-grant.md` records that
consequence as a negative.

In the v0.47.0 release, the agent running the release saw the problem and ran
`niwa apply --no-cascade` by hand instead of the tracked command (issue #655).
The tracked command was wrong for the place it runs, and getting it right
depended on someone noticing.

The release is only the routine case. Anyone who runs `niwa apply` at a root
to pick up a new niwa binary or new root config faces the same choice.

## Decision Drivers

- **Safe without remembering.** The safe behavior has to hold for a caller who
  doesn't know about the flag: a person at a prompt, an agent following a
  guide, or a tracked command run verbatim. A fix that relies on every caller
  remembering a flag fails the issue's own test.
- **The tracked after-release step is safe as tracked.** The issue's first
  acceptance criterion: run as tracked, it doesn't re-converge instances it
  wasn't asked to touch.
- **The default is stated and pinned.** `niwa apply --help` and the guides state
  the root default, and a test pins it (the issue's second acceptance
  criterion).
- **Existing callers keep working, or learn of the change.** Scripts that pass
  `--no-cascade` keep working. Someone who relied on the cascade learns of the
  change from niwa's output and the release notes, not by noticing a stale
  instance later.
- **Instance and worktree scope don't change.** Only the root's behavior is in
  question.
- **Small.** niwa is pre-1.0. A stated semantics change has precedent: a
  worktree became its own apply scope, called out as an intentional pre-1.0
  change in `internal/workspace/scope.go` and
  `docs/guides/ephemeral-session-instances.md`.

## Considered Options

### Decision 1: What a plain `niwa apply` does at a workspace root

A root apply re-converges every instance beneath it. The question is where the
fix belongs: in the one tracked command that exposed the problem, in the
command's default, or in some guard around the cascade. The choice was weighed
against the five options below, each judged on the same evidence: the apply
code path, the three tracked after-release lines, the tests that pin today's
default, and the docs that describe it.

Key assumptions:

- A release has no reason to re-converge instances; the issue says per-instance
  applies stay with each instance's owner.
- Per-instance applies belong to whoever works in each instance.

#### Chosen: root-only by default, `--cascade` to re-converge instances

At a workspace root, `niwa apply` materializes the root-managed config, updates
the workspace registry, and stops. Re-converging the instances beneath the root
takes an explicit `--cascade`. With `--cascade` the command does exactly what a
plain root apply does today.

This is the only option under which the tracked after-release line becomes safe
in all three repositories without editing the command. It also covers every
caller nobody tracks: a person picking up a new binary, an agent following the
README, a script. The code change is narrow. The `--no-cascade` early return in
`runApply` becomes the default path, and the instance loop runs only when
`--cascade` is set.

Safe is not the same as unchanged in meaning. The koto and shirabe release
extensions describe the step's purpose as re-applying every instance so the
instances pick up the new release, including shirabe's plugins. Under this
default the command still exits 0 but leaves instances as they were, so those
descriptions need a follow-up edit in each repository, and a new release's
per-instance artifacts reach a long-lived instance when that instance is
applied. That is the split the issue asks for, and the Consequences section
carries its cost.

The cost is a behavior change for anyone who relies on the cascade; Decision 2
settles how they learn of it.

#### Alternatives Considered

**Fix only the tracked command.** Change the after-release line to
`niwa apply --no-cascade`. Tracked text runs as written, so for a release this
would be deterministic, not a rule someone has to remember. It is one line in
this repository and changes no default, so nobody's habit or script breaks.
Rejected because the same line lives in the koto and shirabe release
extensions and needs the same edit in each, and because the default stays
unsafe for every other caller: the case the issue's "Why it matters" section
describes. Avoiding a breaking change is a real advantage, but it keeps the
unsafe form as the one a caller gets by not knowing, which is the failure the
issue is about. It fixes the caller that surfaced the problem, not the problem.

**Refuse a bare root apply.** A plain `niwa apply` at a root exits non-zero and
asks for `--cascade` or `--no-cascade`, the way a bare `niwa destroy --force` at
a root already refuses (`test/functional/features/root-scope-safety.feature`).
Its strongest point: a script that relied on the cascade fails loudly on the
first run, where the chosen default lets it exit 0 having converged no
instance. Rejected because the tracked after-release line would then fail, so
it still needs the three-repository edit, and a release's final step would
become a failure instead of the right action. Every interactive caller would
also have to learn a flag before the command does anything, which is the
remembering this design removes. The silent-success risk of the chosen default
is handled by the skip line and the release notes instead (Decision 2).

**Keep cascading, but skip instances with a live session.** Rejected because
`Applier.Apply` has no liveness, lock or session-binding check to build on, a
liveness probe would be racy and heuristic, and the default would still be
"touch everything" for any instance the probe reads as idle. The outcome
wouldn't be deterministic for the caller.

**A config key chooses the root default.** A workspace or machine key picks
cascade or root-only. Rejected because the key still needs a default, which is
this decision again, and behavior would then differ per machine, so a tracked
line wouldn't be safe on its own and tests and docs would have to cover both
modes.

### Decision 2: How existing users and scripts get through the change

With the default flipped, five things need settling together: what happens to
`--no-cascade`, whether the positional workspace-name form follows the new
default, whether a warn-only release comes first, what output tells a user
their instances weren't touched, and how the change is announced. These are
coupled, because the answer to each depends on how a caller who relied on the
cascade finds out.

Key assumptions:

- Users who relied on the cascade see stderr when they run a root apply,
  interactively or in a script whose output someone reads; those who don't
  read stderr are reached by the release notes.
- The single-instance layout, where the workspace root is itself the instance,
  is converging its one instance, not cascading.

#### Chosen: keep `--no-cascade`, one default for both root forms, flip in one minor release, a skip line on every run

- **`--no-cascade` stays,** accepted and documented as restating the default,
  with its current behavior unchanged in every scope. It isn't deprecated:
  callers that pass it are already doing the right thing, and the guides, the
  ephemeral-session PRD and the v0.47.0 release all used it. Passing
  `--cascade` and `--no-cascade` together is refused, using cobra's
  mutual-exclusion check as `internal/cli/allow_missing_secrets.go` does, since
  the two state opposite intents.
- **The positional form follows the same default.** `niwa apply
  <workspace-name>` builds the same `ApplyAll` scope as a root apply, so it
  gets the same root-only default and the same `--cascade`. Two defaults on one
  code path would leave an unsafe spelling. The exception is the
  single-instance layout (`resolveRegistryScope`, where `WorkspaceRoot` is
  empty): the root is the instance, so a plain apply still converges it.
  Without that exception `niwa init` followed by `niwa apply <name>` would
  become a no-op. `--no-cascade` there keeps what it does today: it skips the
  instance loop and converges nothing. The `niwa apply --force
  <workspace-name>` that the migrate-config skill prints keeps its job, because
  config reconcile and the force gate run before the instance loop.
- **One minor release, no warn-only release.** The change ships in a minor
  release, never a patch. A release that only warned would keep the unsafe
  cascade for its whole life, and the issue asks for the safe behavior from
  the first release that ships it.
- **A skip line on every root apply that skipped instances, unless
  `--no-cascade` was passed.** One line on stderr names how many instances were
  in scope and not re-converged, and points at `--cascade`. It prints on every
  such run, because it's true on every such run, and on stderr, where niwa's
  other warnings and notices go. A caller who passed `--no-cascade` already
  chose the root-only scope and gets no line. A root with no instances gets no
  line.
- **Announced where the default is stated, and in the release notes.**
  `niwa apply --help` (the flag texts and the Long help's scope list), the
  "Context-aware niwa apply" section of
  `docs/guides/ephemeral-session-instances.md` and its blast-radius table
  (stated as an intentional pre-1.0 semantics change, as that guide already
  does for worktree scope), the comments in `internal/workspace/scope.go`, the
  README, and a migration line in the notes of the minor release that ships
  it: a root apply no longer reaches instances; add `--cascade` where that was
  the intent. Tests pin the default and the help text.

#### Alternatives Considered

**Deprecate `--no-cascade`.** Mark it with pflag's `MarkDeprecated`, as
`--allow-missing-secrets` was. Rejected because it would nag exactly the
callers who are already safe, and the flag stays meaningful as the explicit,
intention-revealing form.

**Remove `--no-cascade`.** Rejected because it would break every script and
document that uses the safe form today.

**Keep the cascade for the positional form.** Rejected because it is the same
code path, so a second default would leave an unsafe spelling of the same
command.

**Root-only with no single-instance exception.** Rejected because it turns
apply into a no-op where the root is the instance and breaks the
init-then-apply bootstrap.

**A warn-only release first.** Keep the cascade for one release and print a
warning that it will change. Rejected because the unsafe behavior would ship
for that release's whole life, including every release step run under it.

**Print the skip line on stdout as well.** It would reach callers that read
only stdout or discard stderr. Rejected because stdout carries apply's normal
output, which this change otherwise leaves alone for scripts that parse it,
and niwa's other notices already go to stderr. The release notes' migration
line covers callers that never read stderr.

**A one-time notice.** Use niwa's one-time notice mechanism
(`docs/guides/one-time-notices.md`). Rejected because notice state is recorded
per instance, a root apply that skipped its instances has none to record it
in, and the fact stays true on every later run, which the guide reserves for
current-state messages.

**No output.** Rejected because a user who relied on the cascade would find
out only when an instance turned out stale.

### Decision 3: `--cascade` outside a workspace root

The new flag has meaning only at a root. At an instance or a worktree the
question is whether passing it is an error or a no-op.

#### Chosen: accepted with no effect, like `--no-cascade`

`--cascade` at an instance or a worktree is accepted and changes nothing, and
its help text says so, matching what `--no-cascade` already does there. A
script can pass the flag without first working out where it runs.

#### Alternatives Considered

**Refuse `--cascade` outside a root.** Rejected because it makes the two scope
flags behave differently in the same place, and a script that runs from more
than one directory would need its own scope check before calling apply.

## Decision Outcome

A root apply becomes a root refresh. `niwa apply` at a workspace root, or
`niwa apply <workspace-name>` from anywhere, writes the root-managed config,
updates the registry and stops. When instances were in scope and not
re-converged, and `--no-cascade` wasn't passed, it prints one line on stderr,
for example:

```
niwa: refreshed the workspace root only; 3 instances were not re-converged (pass --cascade to re-converge them)
```

`niwa apply --cascade` at a root does what a plain root apply does today:
refresh the root, then converge every instance and each instance's worktrees.
`--no-cascade` still works and does what it does today. Passing both is
refused. Inside an instance or a worktree nothing changes, and either flag is
accepted with no effect. In the single-instance layout, where the root is the
instance, a plain apply converges it as before.

The tracked after-release line in the niwa, koto and shirabe release
extensions becomes safe without editing the command: it refreshes the root
with the new binary and leaves every instance to whoever works in it. Its
description in niwa's `release.md` changes to say so. The koto and shirabe
extensions describe the step as re-applying every instance, so their
descriptions need the same follow-up edit in those repositories; their
commands need none.

For an existing user, a root apply stops re-converging instances. The skip line
tells them on the first run and on every run after, and names the flag to add;
the release notes' migration line tells those who never see stderr. Scripts
that pass `--no-cascade` don't change. Scripts and habits that relied on the
cascade add `--cascade`. The change ships in a minor release, never a patch.

## Solution Architecture

### Overview

The change lives in the apply command's root branch. Scope resolution doesn't
change: a root still resolves to `ApplyAll` with its instance list. What changes
is whether `runApply` walks that list, which now depends on `--cascade` instead
of on the absence of `--no-cascade`.

### Components

- **`internal/cli/apply.go`**
  - Adds a `--cascade` bool flag (`applyCascade`) next to `--no-cascade`, and
    marks the two mutually exclusive.
  - Replaces the `--no-cascade` early return with one gate on the `ApplyAll`
    scope. The instance loop runs when `--cascade` is set, or when
    `WorkspaceRoot` is empty (the single-instance layout from
    `resolveRegistryScope`) and `--no-cascade` isn't set. Otherwise
    `runApply` updates the registry and returns, as the `--no-cascade` path
    does today.
  - Before that return, when `WorkspaceRoot` is non-empty, `scope.Instances` is
    non-empty and `--no-cascade` wasn't passed, prints the skip line to stderr
    with `len(scope.Instances)` as the count.
  - Rewrites both flags' help text and the Long help's root scope item and
    `--no-cascade` paragraph to state the new default.
- **`internal/workspace/scope.go`**: the comments that describe root scope
  state the root-only default and `--cascade`, and record the change as an
  intentional pre-1.0 semantics change, as they do for worktree scope.
- **`.claude/shirabe-extensions/release.md`**: the after-release command stays
  as it is; its description changes from "re-apply every instance" to
  refreshing the workspace root's managed config with the new niwa.
- **Docs**: `docs/guides/ephemeral-session-instances.md` (the context-aware
  apply list, the `--no-cascade` section and the blast-radius table) and
  `README.md` (the root apply sentence and the command table row).
- **Release notes**: the minor release that ships the change carries the
  migration line from Decision 2.

### Key Interfaces

- `niwa apply [--cascade | --no-cascade] [workspace-name]`:
  - at a root, or with a workspace name: root-only by default; `--cascade`
    adds the instance loop.
  - in the single-instance layout: a plain apply converges the one instance;
    `--no-cascade` converges nothing, as today.
  - at an instance or a worktree: unchanged; both flags are accepted and do
    nothing.
  - `--cascade` with `--no-cascade`: refused by cobra before `runApply`
    runs, with a non-zero exit.
- **The skip line**: one line on stderr, after the root refresh, naming the
  count of instances in scope and `--cascade`. stdout and the exit code don't
  change: a root apply that skipped instances still exits 0. Scripts that parse
  stdout see nothing new.

### Data Flow

A plain root apply after the change:

1. Resolve scope: `ApplyAll`, with `WorkspaceRoot` and the instance list.
2. Load config, check for a source change, reconcile the config snapshot (as
   today).
3. Materialize the root-managed config (as today).
4. If the loop gate is open (`--cascade`, or the single-instance layout without
   `--no-cascade`): converge each instance in sequence and combine failures,
   exactly as the loop does today, then update the registry.
5. Otherwise: update the registry; if instances were in scope and
   `--no-cascade` wasn't passed, print the skip line. Then exit 0.

No state is added. Nothing new is written to disk, and no notice is recorded.

## Implementation Approach

Everything below lands in one pull request, so no release carries the new
default without its tests or the old tests without the old default.

### Phase 1: Flag, default, skip line and tests

Add `--cascade`, flip the root branch, print the skip line, update the help
text, and move every test that relies on the cascade, unit and functional, in
the same commit, so the suite is never red between commits.

Deliverables:
- `internal/cli/apply.go`: the flag, the mutual-exclusion check, the loop gate,
  the skip line, the help text.
- `internal/cli/apply_test.go`:
  - `TestApplyCmd_HasNoCascadeFlag` and `TestApplyCmd_NoCascadeFlagParses` keep
    passing.
  - `TestRunApply_RootScopeCascadesIntoInstances` passes `--cascade`.
  - New tests pin the root-only default (the instance gets no `LastApplied` and
    no managed files), the skip line's text and count and when it's
    suppressed, the refusal of both flags together, the help text's statement
    of the default, and the single-instance discriminator: with an empty
    `WorkspaceRoot` a plain apply converges the instance and `--no-cascade`
    doesn't.
- `internal/cli/apply_removed_instance_unix_test.go` and
  `internal/cli/fallback_notice_test.go`: set `applyCascade` where their setup
  relies on the cascade.
- A new `@critical` functional scenario: a root apply with two instances leaves
  both untouched and prints the skip line; with `--cascade` both converge.
- `test/functional/features/root-scope-safety.feature`: the stray-directory
  scenario passes `--cascade`, since it asserts both instances are re-cloned.
- The scenarios in `mirror-repair.feature`, `mirror-retention.feature`,
  `mirror-network-env.feature`, `mirror-remote-identity.feature`,
  `dissociate.feature`, `reference-clones.feature` and
  `plugin-release-hold.feature` that assert instance state after a root apply
  pass `--cascade` (about twenty).

### Phase 2: Docs and the release extension

Deliverables:
- `docs/guides/ephemeral-session-instances.md`: the root item in the
  context-aware apply list, the `--no-cascade` section rewritten around
  `--cascade`, the blast-radius table's root row, and a sentence stating the
  pre-1.0 semantics change.
- `README.md`: the root apply sentence and the command table row.
- `internal/workspace/scope.go`: the root scope comments.
- `.claude/shirabe-extensions/release.md`: the after-release step's
  description.

### Phase 3: Release notes

Deliverables:
- The notes of the minor release that ships the change carry the migration
  line: a root `niwa apply` no longer re-converges instances; add `--cascade`
  where that was the intent.

## Security Considerations

This change narrows what a command writes. It adds one flag, `--cascade`, which
grants nothing a plain root apply can't do today, and no download, credential
or network access; it reads nothing new. Five points are worth recording.

**Write scope shrinks.** Today a root apply writes into every instance beneath
the root: managed files, hooks, settings, secrets and worktree config,
including in instances someone else is working in. After the change it writes
only the root-managed config unless `--cascade` is passed. A routine command,
and the tracked after-release step in three repositories, no longer modify
working trees their caller wasn't asked to touch.

**Instances can lag the root, including on security-relevant config.** An
instance that isn't re-converged keeps the managed state it had at its last
apply: a hook fix, a removed deny rule, a tightened permission posture or a
rotated secret in the workspace config reaches it only when it is applied,
from inside it or by a root apply with `--cascade`. A new or ephemeral instance
gets the current state at creation; a long-lived one gets it only when applied.
The root's own config still refreshes on every root apply. This is an accepted
risk of the design: the skip line names the count of instances left behind on
each run, the release notes say that config changes meant for instances need
`--cascade`, and the per-instance apply stays a single command for whoever owns
the instance. Anyone who needs a fleet-wide security change applied at once
passes `--cascade` deliberately.

**A cascade-reliant script fails open.** A script that used a plain root apply
to push config into every instance now exits 0 having converged none of them.
That is deliberate: the design prefers leaving an instance as it was to
re-converging one its caller wasn't asked to touch. The skip line on stderr and
the release notes' migration line are the signals; a script that discards
stderr learns from the release notes.

**`--cascade` keeps today's reach.** With the flag, the loop still converges
every instance with no liveness or session check, exactly as a plain root apply
does now. This design makes that reach explicit rather than guarding it; a
guard for live instances is out of scope.

**The skip line carries no sensitive data.** It prints a count and a flag name,
on stderr only.

## Consequences

### Positive

- The tracked after-release step in niwa, koto and shirabe becomes safe without
  editing its command in any of the three.
- Every caller who types `niwa apply` at a root, person or agent, gets the safe
  behavior without having to know a flag.
- The root default is stated in the help, the guides and the README, and tests
  pin it and the help text.
- Scripts that already pass `--no-cascade` keep working unchanged.

### Negative

- A behavior change for every user who relied on the cascade: after upgrading,
  their root apply stops reaching instances and still exits 0.
- Per-instance artifacts lag in long-lived instances: a new release's plugins,
  rotated secrets, removed deny rules and hook fixes reach such an instance
  only when it is applied. A new or ephemeral instance gets them at creation.
- The koto and shirabe release extensions describe their after-release step as
  re-applying every instance; their descriptions go stale and need a follow-up
  edit in those repositories.
- Roughly twenty functional scenarios and a handful of unit tests change to
  pass `--cascade`, a larger test diff than the code change.
- Two flags now describe one choice, and `--no-cascade` only restates the
  default.

### Mitigations

- The skip line names the instance count and the flag on every root apply that
  skipped instances, and the minor release's notes carry a migration line.
- The lag is visible through that same line, and closing it is one apply per
  instance from inside it, or one `--cascade` from the root. Ephemeral
  instances, created fresh, don't lag at all.
- The koto and shirabe descriptions are a text edit in each repository; their
  commands, and the safety this design gives them, don't depend on it.
- The test changes are mechanical (adding a flag to a step) and land in the
  same commit as the flip.
- Keeping `--no-cascade` costs one flag definition, and its help text says it
  restates the default.
