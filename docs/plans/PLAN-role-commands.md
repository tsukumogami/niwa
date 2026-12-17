---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-role-commands.md
milestone: "role commands"
step_count: 6
---

# PLAN: role commands

## Status

Active

## Scope Summary

Let a role carry exact command lines that lift ask and authority rules, never
deny rules, operation asks or the unresolved rule. A session gets its roles
from its dispatch launch record or, for an undispatched root session, from a
protected machine assignment. Alongside that, niwa help and dry-run forms and a
bare `<tool> --help` run without asking in every session.

## Decomposition Strategy

Walking skeleton. Step 1 runs one dispatched session holding one base role
whose single command entry lifts one ask rule, end to end from the workspace
config through the role resolver and the Binding to the gate's allow, with the
load-time filters and the other role sources left out. Each later step adds one
behaviour on top of that path: refusing unsafe entries and bounding overlay
roles, help forms, the dispatcher's role cap, machine roles, and reporting.
User-facing guide changes ride with the step whose behaviour they describe.

## Steps

### Step 1: A dispatched session's role command runs without asking

**Goal**: A role defined in the base workspace config with `commands = ["claude plugin list"]`, held by a dispatched session through its launch record, lets exactly `claude plugin list` pass an ask rule covering `claude`. The path crosses the TOML raw layer, the role resolver, `Binding.RoleCommands`, `RoleMatch` and the role closure in `commandItems`. This is the walking skeleton: load-time refusals, overlay rules, help forms, machine roles and reporting come in later steps.

**Acceptance Criteria**:

- [ ] A base `workspace.toml` with `[authority.roles.upkeep]` carrying `authorities = []` and `commands = ["claude plugin list"]` loads without the invalid-key error an older build gives, and `niwa dispatch --role upkeep` succeeds and records `upkeep` in the worker's launch record.
- [ ] Under ask rule `claude`, `niwa gate explain` for a dispatched session holding `upkeep` and no authority reports allow for `claude plugin list`, with rule `role:upkeep` and a reason naming the entry `claude plugin list`.
- [ ] For the same session, `niwa gate explain` reports ask for each of `claude plugin list --json`, `claude plugin`, `claude Plugin list`, `/usr/bin/claude plugin list`, `X=1 claude plugin list`, `env claude plugin list`, `sh -c 'claude plugin list'`, `claude plugin $X` and `claude plugin l*`.
- [ ] For the same session, a compound line is decided per command with the most restrictive verdict: `claude plugin list && curl x` is reported as ask with `curl` as an ask rule (and deny with `curl` as a deny rule), and `claude plugin list && claude mcp list` is reported as ask.
- [ ] A dispatched session holding `cut-release` and no role, and a session niwa didn't dispatch, both get `claude plugin list` reported as ask by `niwa gate explain`.
- [ ] A session holding `upkeep` gets `curl example.com` denied under a `curl` deny rule, and `gh run rerun 123` decided exactly as for a session with no role.
- [ ] With a role whose `commands` holds `gh pr view 1` and an authority rule binding `gh pr view` to `merge-pr`, a dispatched session holding only that role, and one holding the role and `merge-pr`, both get `gh pr view 1` reported as allow.
- [ ] After `claude plugin list` is removed from `upkeep` in the config, the next `niwa gate explain` for the same running session reports ask for that command, with no re-dispatch.
- [ ] `docs/guides/gate-policy.md` shows a role table with a `commands` list, and a reader following its example sees the role's exact command line allowed under an ask rule while a variant with an extra word, a path or an environment assignment is still asked.

**Check**: In a test workspace with ask rules `claude` and `curl` and base role `upkeep` with `commands = ["claude plugin list"]`, run `niwa gate explain` for a dispatched session whose launch record holds `upkeep` on `claude plugin list` and see allow with rule `role:upkeep`; run it on `claude plugin list --json`, `/usr/bin/claude plugin list`, `X=1 claude plugin list` and `claude plugin list && curl x` and see ask for each; run it on `claude plugin list` for a session without the role and see ask. Then run `go test ./...` from the repo root and see the new tests under `internal/gate` and `internal/authority` pass.

**Dependencies**: None

**Files**: `internal/authority/config.go`, `internal/authority/rolecommands.go`, `internal/gate/rolematch.go`, `internal/gate/decide.go`, `internal/cli/gate.go`, `internal/cli/gate_explain.go`, `docs/guides/gate-policy.md`

### Step 2: Unsafe role entries are refused at load and reported

**Goal**: A role entry that is unsafe or pointless never reaches a session: entries a deny rule covers, entries naming a niwa command that reaches the apply pipeline, entries outside the word allowlist, entries no ask or authority rule covers, overlay redefinitions of base roles and an overlay-set `role_liftable` are refused or dropped at policy load with a diagnostic, while the rest of the policy still loads. Overlay roles lift only entries the base `role_liftable` list allows, and the diagnostics print from `niwa apply`, `niwa authority policy` and `niwa gate explain`.

**Acceptance Criteria**:

- [ ] With a base role whose `commands` holds a line a `[gate.commands] deny` rule covers, `niwa authority policy` lists one diagnostic with severity `error`, reason `deny-covered`, the layer, the role name and the command, and `niwa gate explain` on that line, for a session dispatched with the role, gives the deny verdict it gives with no role
- [ ] A role entry covered by a built-in deny rule (`niwa release add`) gives the same `deny-covered` error and never lifts
- [ ] Role entries `niwa apply`, `NIWA apply`, `niwa Apply --no-pull`, `niwa create`, `niwa init` and `niwa reset` each give one `error` diagnostic with reason `apply-pipeline`, and `niwa gate explain` on each line for a session holding the role shows no `role:<name>` rule and the verdict the line gets with no role
- [ ] With the pipeline annotation removed from any of the `apply`, `create`, `init` or `reset` cobra commands, the annotation test fails and its output names that command; with every annotation in place it passes
- [ ] Role entries holding a word outside `[A-Za-z0-9._,:=@/+-]+` or starting with `~` or `#` (for example `echo $X`, `ls *`, `gh "pr" checks`, `cat ~/x`, `gh pr checks;ls`, `foo #bar`) each give one `error` diagnostic with reason `shell-syntax` and never lift
- [ ] A role entry no ask or authority rule covers gives one `warning` diagnostic with reason `uncovered`, and the entry is absent from the role's resolved commands in `niwa authority policy` output
- [ ] An overlay role with the same name as a base role gives one `warning` with reason `base-role-redefined` naming the overlay and the role, and the role's commands and authorities in `niwa authority policy` are the base role's alone
- [ ] An overlay role entry that is not word-for-word equal to a base `role_liftable` entry (including one differing only in case) gives a `warning` with reason `not-liftable` naming the overlay, the role and the command, and never lifts
- [ ] An overlay role entry equal to a base `role_liftable` entry and covered by an ask rule lifts: `niwa gate explain` on that line for a session dispatched with `--role <overlay-role>` shows allow with rule `role:<overlay-role>`
- [ ] An overlay that sets `[gate.commands] role_liftable` gives a `warning` with reason `role-liftable-in-overlay` naming the overlay, and an overlay role entry that matches only the overlay's list gives `not-liftable` and does not lift
- [ ] A base `role_liftable` entry a deny rule covers, or that names an apply-pipeline command, gives an `error` diagnostic (`deny-covered` or `apply-pipeline`) and is dropped from the list, so an overlay role entry equal to it does not lift
- [ ] A base role entry absent from `role_liftable` but covered by an ask rule still lifts; base roles are not limited by the list
- [ ] With every bad entry above in one fixture config, `niwa authority policy` exits 0, lists each diagnostic once, and the good entries in the same roles still lift in `niwa gate explain`; no gated command fails with a policy load error
- [ ] `niwa apply`, `niwa authority policy` and `niwa gate explain` each print the diagnostics on stderr, and `niwa authority policy` also lists them in its stdout output
- [ ] An overlay `[authority.roles]` table no longer prints the warning that overlay roles have no effect
- [ ] `docs/guides/gate-policy.md` shows a `role_liftable` example, states that only the base config may set it, and lists each refusal reason with its severity

**Check**: Run `go test ./internal/authority/... ./internal/cli/... ./internal/gate/...` and see the resolver table tests (one case per reason in the design's diagnostic table, including the `NIWA apply` and `niwa create` cases) and the annotation-walk test pass. Then, against a fixture workspace whose base and overlay configs hold every bad entry listed above, run `niwa authority policy` and see exit 0 with one diagnostic per bad entry carrying the reason and severity from the design's table; run `niwa gate explain 'NIWA apply'` and `niwa gate explain 'niwa create'` for a session dispatched with the role and see no `role:` rule in the result; and temporarily remove the annotation from the `create` command and see the annotation test fail naming `create`.

**Dependencies**: Step 1

**Files**: `internal/authority/config.go`, `internal/authority/rolecommands.go`, `internal/config/authority.go`, `internal/cli/apply.go`, `internal/cli/create.go`, `internal/cli/init.go`, `internal/cli/reset.go`, `internal/cli/authority.go`, `internal/cli/gate_explain.go`, `docs/guides/gate-policy.md`

### Step 3: Help and dry-run forms run without asking

niwa help and dry-run forms, read from niwa's own cobra flag table, and a bare `<tool> --help` pass an ask or authority rule in every session, with or without roles.

### Step 4: A dispatcher can hand out only roles it holds

A dispatched session that dispatches a worker with a role it does not hold is refused, and the refusal names the role.

### Step 5: An undispatched root session gets roles from the machine config

An `[[instance_roles]]` entry matched on launch directory, instance creation time and host id gives the root session its role commands, with the config protected under `XDG_CONFIG_HOME` and `niwa config set` refusing the key.

### Step 6: Sessions and people can see which roles apply

`niwa authority check` text and JSON and the authority block show held roles and their source, and the guides describe machine and overlay roles.

## Implementation Sequence

The steps run in order. Step 3 needs only step 1, so it can run beside step 2.
