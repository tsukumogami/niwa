---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: intent
split_rationale: |
  Stated preference. The reviewed scoping documents land on their own,
  ahead of the code, so the later steps build against accepted text; each
  step then lands in its own pull request.
tracking_level: none
upstream: docs/designs/DESIGN-role-commands.md
milestone: "role commands"
step_count: 6
---

# PLAN: role commands

## Status

Active

Steps 1 through 4 have landed and step 5 is detailed; step 6 is an outline still to be detailed.

## Scope Summary

Let a role carry exact command lines that lift ask rules, never authority
rules, deny rules, operation asks or the unresolved rule. A session gets its
roles from its dispatch launch record or, for the one undispatched session a
person bound at an instance root, from a protected machine assignment.
Alongside that, niwa help forms, marked niwa dry-run forms and a bare `<tool>
--help` run without asking in every session.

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

- [x] A base `workspace.toml` with `[authority.roles.upkeep]` carrying `authorities = []` and `commands = ["claude plugin list"]` loads without the invalid-key error an older build gives, and `niwa dispatch --role upkeep` succeeds and records `upkeep` in the worker's launch record.
- [x] Under ask rule `claude`, `niwa gate explain` for a dispatched session holding `upkeep` and no authority reports allow for `claude plugin list`, with rule `role:upkeep` and a reason naming the entry `claude plugin list`.
- [x] For the same session, `niwa gate explain` reports ask for each of `claude plugin list --json`, `claude plugin`, `claude Plugin list`, `/usr/bin/claude plugin list`, `X=1 claude plugin list`, `env claude plugin list`, `sh -c 'claude plugin list'`, `claude plugin $X` and `claude plugin l*`.
- [x] For the same session, a compound line is decided per command with the most restrictive verdict: `claude plugin list && curl x` is reported as ask with `curl` as an ask rule (and deny with `curl` as a deny rule), and `claude plugin list && claude mcp list` is reported as ask.
- [x] A dispatched session holding `cut-release` and no role, and a session niwa didn't dispatch, both get `claude plugin list` reported as ask by `niwa gate explain`.
- [x] A session holding `upkeep` gets `curl example.com` denied under a `curl` deny rule, and `gh run rerun 123` decided exactly as for a session with no role.
- [x] The role closure is attached to ask-rule matches only: with an authority rule binding `gh pr view` to `merge-pr` and no ask rule covering it, a dispatched session whose role lists `gh pr view 1` gets `gh pr view 1` decided exactly as a session holding no role (asked without `merge-pr`, allowed with it), and the decision never names a `role:` rule. (The load-time refusal of such an entry lands in step 2.)
- [x] A gated write to the worker's `.niwa/authority.json`, by the Write tool and by a shell redirect, is denied by gate-write, so a session can't add a role to its own launch record.
- [x] After `claude plugin list` is removed from `upkeep` in the config, the next `niwa gate explain` for the same running session reports ask for that command, with no re-dispatch.
- [x] `docs/guides/gate-policy.md` shows a role table with a `commands` list, and a reader following its example sees the role's exact command line allowed under an ask rule while a variant with an extra word, a path or an environment assignment is still asked.

**Check**: In a test workspace with ask rules `claude` and `curl` and base role `upkeep` with `commands = ["claude plugin list"]`, run `niwa gate explain` for a dispatched session whose launch record holds `upkeep` on `claude plugin list` and see allow with rule `role:upkeep`; run it on `claude plugin list --json`, `/usr/bin/claude plugin list`, `X=1 claude plugin list` and `claude plugin list && curl x` and see ask for each; run it on `claude plugin list` for a session without the role and see ask. Then run `go test ./...` from the repo root and see the new tests under `internal/gate` and `internal/authority` pass.

**Dependencies**: None

**Files**: `internal/authority/config.go`, `internal/authority/rolecommands.go`, `internal/gate/rolematch.go`, `internal/gate/decide.go`, `internal/cli/gate.go`, `internal/cli/gate_explain.go`, `docs/guides/gate-policy.md`

### Step 2: Unsafe role entries are refused at load and reported

**Goal**: A role entry that is unsafe or pointless never reaches a session: entries a deny rule or an authority rule covers, entries naming a niwa command that reaches the apply pipeline, entries outside the word allowlist, entries no ask rule covers, overlay redefinitions of base roles and an overlay-set `role_liftable` are refused or dropped at policy load with a diagnostic, while the rest of the policy still loads. Overlay roles lift only entries the base `role_liftable` list allows, and the diagnostics print from `niwa apply`, `niwa authority policy` and `niwa gate explain`.

**Acceptance Criteria**:

- [x] With a base role whose `commands` holds a line a `[gate.commands] deny` rule covers, `niwa authority policy` lists one diagnostic with severity `error`, reason `deny-covered`, the layer, the role name and the command, and `niwa gate explain` on that line, for a session dispatched with the role, gives the deny verdict it gives with no role
- [x] A role entry covered by a built-in deny rule (`niwa release add`) gives the same `deny-covered` error and never lifts
- [x] With an authority rule binding `gh pr view` to `merge-pr`, a role entry `gh pr view 1` gives one `error` diagnostic with reason `authority-covered` naming the role, the command and the authority rule, and is absent from the role's resolved commands; a session holding the role and no `merge-pr` gets `gh pr view 1` asked
- [x] Role entries `niwa apply`, `NIWA apply`, `niwa Apply --no-pull`, `niwa create`, `niwa init` and `niwa reset` each give one `error` diagnostic with reason `apply-pipeline`, and `niwa gate explain` on each line for a session holding the role shows no `role:<name>` rule and the verdict the line gets with no role
- [x] With the pipeline annotation removed from any of the `apply`, `create`, `init` or `reset` cobra commands, the annotation test fails and its output names that command; with every annotation in place it passes
- [x] Role entries holding a word outside `[A-Za-z0-9._,:=@/+-]+` or starting with `~` or `#` (for example `echo $X`, `ls *`, `gh "pr" checks`, `cat ~/x`, `gh pr checks;ls`, `foo #bar`) each give one `error` diagnostic with reason `shell-syntax` and never lift
- [x] A role entry no ask rule covers gives one `warning` diagnostic with reason `uncovered`, and the entry is absent from the role's resolved commands in `niwa authority policy` output
- [x] An overlay role with the same name as a base role gives one `warning` with reason `base-role-redefined` naming the overlay and the role, and the role's commands and authorities in `niwa authority policy` are the base role's alone
- [x] An overlay role entry that is not word-for-word equal to a base `role_liftable` entry (including one differing only in case) gives a `warning` with reason `not-liftable` naming the overlay, the role and the command, and never lifts
- [x] An overlay role entry equal to a base `role_liftable` entry and covered by an ask rule lifts: `niwa gate explain` on that line for a session dispatched with `--role <overlay-role>` shows allow with rule `role:<overlay-role>`
- [x] An overlay that sets `[gate.commands] role_liftable` gives a `warning` with reason `role-liftable-in-overlay` naming the overlay, and an overlay role entry that matches only the overlay's list gives `not-liftable` and does not lift
- [x] A base `role_liftable` entry a deny rule or an authority rule covers, or that names an apply-pipeline command, gives an `error` diagnostic (`deny-covered`, `authority-covered` or `apply-pipeline`) and is dropped from the list, so an overlay role entry equal to it does not lift
- [x] `niwa dispatch --role Upkeep` against a config declaring `upkeep` is refused as an undeclared role
- [x] A personal global config holding `authority`, `gate` or `instance_roles` keys under `[global]` or `[workspaces.<name>]` gets each ignored with a warning naming the key, and `niwa authority policy` shows no role or `role_liftable` entry from it
- [x] A base role entry absent from `role_liftable` but covered by an ask rule still lifts; base roles are not limited by the list
- [x] With every bad entry above in one fixture config, `niwa authority policy` exits 0, lists each diagnostic once, and the good entries in the same roles still lift in `niwa gate explain`; no gated command fails with a policy load error
- [x] `niwa apply`, `niwa authority policy` and `niwa gate explain` each print the diagnostics on stderr, and `niwa authority policy` also lists them in its stdout output
- [x] An overlay `[authority.roles]` table no longer prints the warning that overlay roles have no effect
- [x] `docs/guides/gate-policy.md` shows a `role_liftable` example, states that only the base config may set it, and lists each refusal reason with its severity

**Check**: Run `go test ./internal/authority/... ./internal/cli/... ./internal/gate/...` and see the resolver table tests (one case per reason in the design's diagnostic table, including the `NIWA apply` and `niwa create` cases) and the annotation-walk test pass. Then, against a fixture workspace whose base and overlay configs hold every bad entry listed above, run `niwa authority policy` and see exit 0 with one diagnostic per bad entry carrying the reason and severity from the design's table; run `niwa gate explain 'NIWA apply'` and `niwa gate explain 'niwa create'` for a session dispatched with the role and see no `role:` rule in the result; and temporarily remove the annotation from the `create` command and see the annotation test fail naming `create`.

**Dependencies**: Step 1

**Files**: `internal/authority/config.go`, `internal/authority/rolecommands.go`, `internal/config/authority.go`, `internal/config/config.go`, `internal/cli/apply.go`, `internal/cli/create.go`, `internal/cli/init.go`, `internal/cli/reset.go`, `internal/cli/authority.go`, `internal/cli/gate_explain.go`, `docs/guides/gate-policy.md`

### Step 3: Help and dry-run forms run without asking

**Goal**: A command that only prints help, or makes a dry run marked as writing nothing, passes an ask or authority rule in every session, with or without roles: niwa's `--help` and `-h` read against niwa's own cobra flag table, a niwa `--dry-run` on a command annotated `niwa.dry-run-safe`, and the two-word `<tool> --help`. Deny rules, operations and the unresolved rule are untouched. The apply-pipeline walk from step 2 also closes the five gaps its review found.

**Acceptance Criteria**:
- [x] niwa help forms are read from niwa's cobra flag table: `niwa apply --help`, `niwa apply -h` and `niwa apply --instance x --help` are allowed with rule `help-form` under an ask rule, while `niwa apply --instance --help` (where `--help` is the flag's value), `niwa apply -- --help`, a flag before a subcommand word, an unknown flag and a short-flag cluster are still asked
- [x] A line that gives the help or dry-run flag a value (`--help=`, `-h=` or `--dry-run=`, in any position) or names it twice is asked: `niwa apply --help --help=false`, `niwa apply -h --help=false`, `niwa watch schedule install --dry-run --dry-run=false`, `--dry-run=false --dry-run` and `--dry-run=true` each get ask from `niwa gate explain`
- [x] `niwa watch schedule install` is the one command annotated `niwa.dry-run-safe`, and `niwa watch schedule install --dry-run` is allowed under ask rule `niwa watch`; its dry run changes no file in a temporary home and workspace on cron, systemd and launchd, makes no install call and skips the `gh auth token` check, while `claude plugin install x --dry-run` is still asked
- [x] A tree-walk test fails, naming the command, for any niwa command that defines `--dry-run` without the `niwa.dry-run-safe` or `niwa.dry-run-unsafe` annotation
- [x] The bare two-word `<tool> --help` passes an ask rule in every session (`claude --help` is allowed under ask rule `claude`), while `curl --help` under a `curl` deny rule is still denied
- [x] `claude plugin --help`, `claude --help=x`, `claude -h` and `claude --model x --help` are still asked
- [x] The pipeline walk closes the five review gaps, each shown failing first on a probe package: a function kept in a struct field and called from `RunE`, a `RunE` or `Annotations` assigned after the command literal, a workspace function that reaches an entry point internally, a use of an entry point through an aliased or dot import in another package, and a built-in pipeline list naming a command that carries no annotation
- [x] `docs/guides/gate-policy.md` has a help-forms section that says exactly what the marked dry run still does (the scheduler probe on Linux, the config, workspace, environment and `PATH` reads, and the start-up check that can start the session watcher)

**Check**: Run `go test ./internal/gate/... ./internal/cli/...` and see the help-form tests, `TestGateExplainHelpForms`, `TestDryRunCommandsAreMarked`, `TestMarkedDryRunsChangeNothing`, the pipeline probes and `TestBuiltinPipelineListNamesAnnotatedCommands` pass. Then, in a test workspace with ask rules `claude`, `niwa apply` and `niwa watch`, run `niwa gate explain` on `niwa apply --help`, `claude --help` and `niwa watch schedule install --dry-run` and see allow with rule `help-form`, and on `niwa apply --help --help=false`, `claude plugin --help` and `claude --help=x` and see ask.

**Dependencies**: Step 1

**Files**: `internal/gate/helpform.go`, `internal/gate/decide.go`, `internal/cli/gate_help.go`, `internal/cli/gate.go`, `internal/cli/watch_schedule.go`, `internal/cli/apply_pipeline_test.go`, `docs/guides/gate-policy.md`, `docs/guides/watch-scheduling.md`

### Step 4: A dispatcher can hand out only roles it holds

**Goal**: A dispatched session can give a worker only roles it holds itself. `niwa dispatch --role` from a dispatched session is checked against the dispatcher's own launch record, before anything is provisioned, and refused with a line naming each role it doesn't hold; the person running niwa at the root, with no dispatcher, may still hand out any declared role. Once written, a launch record's roles can't grow: no later command adds one, and the record's copy at the workspace root, which resume and reset restore from, is under gate-write like the instance record.

**Acceptance Criteria**:
- [x] `niwa dispatch --role X` from inside an instance whose launch record holds no role, or holds only role `Y`, is refused with a line naming `X` and the roles the dispatcher holds (`holds no role` when it holds none) and its dispatch, and the dispatch provisions nothing: no instance directory, no record and no authority line
- [x] The same dispatch from an instance whose record holds `X` succeeds and records `X` in the child's launch record; `--role X --role Y` from a dispatcher holding only `X` is refused naming `Y` alone
- [x] A dispatcher whose record is missing or can't be used, and a calling session niwa can't identify, hold no role, so every `--role` is refused
- [x] A dispatcher whose record `niwa authority change` has withheld any authority from holds no role to hand on, matching the gate, which gives such a session no role commands
- [x] When both the instance's record and the calling session's dispatch cap a dispatch, the child may take only roles both hold
- [x] With no dispatcher (a plain terminal at the workspace root, or an instance no dispatch made), `--role` takes any declared role as before, and an undeclared role is still refused as undeclared
- [x] A role an overlay declares follows the same rule: refused from a dispatcher that doesn't hold it, allowed from one that does and from the root
- [x] `niwa retask`, `niwa resume` and `niwa authority change` take no `--role` flag, and `niwa authority change --add` leaves the record's roles as dispatched
- [x] A write to the workspace root's `.niwa-lineage-authority/` record copies, by the Write tool or a shell redirect, and renaming or removing that directory, is gate-write, so a session can't add a role to the copy a resume or reset restores
- [x] `docs/guides/authority-grants.md` states that a dispatched session hands out only roles it holds and shows the refusal, and `docs/guides/gate-policy.md` lists the record copies among the protected paths

**Check**: Run `go test ./internal/authority/... ./internal/gate/... ./internal/cli/...` and see the role cap tests, the dispatch refusal tests (which assert nothing was provisioned) and the protected-path test for the record copies pass. Then, in a test workspace declaring roles `coordinator` and `upkeep`, dispatch a worker with `--role upkeep` from the root, run `niwa dispatch --role coordinator` from inside that worker's instance and see the refusal naming `coordinator` with nothing created, and run `niwa dispatch --role upkeep` there and see it succeed.

**Dependencies**: Step 2

**Files**: `internal/authority/check.go`, `internal/cli/dispatch_authority.go`, `internal/gate/protect.go`, `docs/guides/authority-grants.md`, `docs/guides/gate-policy.md`

### Step 5: The bound root session gets roles from the machine config

**Goal**: One undispatched session, the one a person bound at an instance root, gets role commands from `[[instance_roles]]` entries in the machine config, and no other session does. `niwa authority bind-root --session <id>`, run by a person at a terminal, writes `.niwa/root-session.json`; every gated session is denied the command, from the parsed niwa path and from the literal word `bind-root` anywhere on the line. An entry applies only when its `instance`, `instance_created` and `host` match the instance root, the `created` time in `.niwa/instance.json` and this host's machine identity, and the hook payload's `session_id` equals the bound id, for a session with no dispatch marker whose `CLAUDE_PROJECT_DIR` resolves to that root. Matching entries give their roles' commands with source `machine setting` and never their authorities. The machine config is protected at the directory niwa reads it from, `XDG_CONFIG_HOME` included, and `niwa config set` and `unset` refuse the key. Showing the roles in `niwa authority check` is step 6.

As built, dispatch places the bound session without a hook payload: it reads the machine config only from the account's home in the user database (refusing when `HOME` or `XDG_CONFIG_HOME` name elsewhere), and takes the session id from the Claude Code session record of the nearest `claude` process above it, on a walk where no process started with the caller key or `NIWA_DISPATCH_MODE`, with the record's `pid` and `procStart` naming that process; the session variable and job record must agree with that id but never choose it. Claude Code's `sessions/` directory, under `~/.claude`, `CLAUDE_CONFIG_DIR` and the account home, and the account home's `.config/niwa`, are gate-write. `bind-root` itself refuses a caller `callerplace.Place` sees as an agent, terminal or not. The gate's deny also catches a `bind-root` spelled at run time: a word after `authority` that's only the start of `bind-root`, a run-time word after a literal `authority` in any command, and a line naming `authority` whose shell text the classifier can't read, which printf output with a `%` directive or an escape other than `\n`, and echo output with a backslash, now is. The deny reads no policy, so it holds while the policy can't load.

**Acceptance Criteria**:
- [x] `niwa authority bind-root --session <id>` run with a terminal on standard input and output prints the id, and writes `.niwa/root-session.json` (schema `niwa.root-session/v1`, the session id, `bound_at`, and this host's identity) only when the person types the same id back; a different typed id, or standard input or output not a terminal, refuses and writes nothing; `--session` is required and niwa never picks a session itself; `--clear` removes the file
- [x] Run outside an instance root, `bind-root` refuses and writes nothing
- [x] `niwa gate explain` (and the gate hook payload) denies with rule `builtin:bind-root`, for a session holding every authority and every role, each of: `niwa authority bind-root --session x`, `niwa --instance x authority bind-root`, `/usr/local/bin/niwa authority bind-root`, `NIWA Authority Bind-Root`, `env niwa authority bind-root`, `env -i X=1 niwa authority bind-root`, `sh -c 'niwa authority bind-root'`, `bash -c 'niwa authority bind-root'`, `xargs niwa authority bind-root`, `exec niwa authority bind-root`, `nohup niwa authority bind-root`, and each of the run-time words the step 1 matcher refuses placed before the path: an expansion (`niwa $X authority bind-root`, `niwa "$(echo --instance)" x authority bind-root`), a glob (`niwa --inst* x authority bind-root`) and the words xargs adds (`echo authority | xargs niwa bind-root`)
- [x] The word check denies with the same rule `script -q /dev/null niwa authority bind-root --session x`, `timeout 5 niwa authority bind-root`, `setsid niwa authority bind-root`, `stdbuf -o0 niwa authority bind-root`, `x authority BIND-ROOT` and `grep bind-root docs` (the stated cost), while `niwa authority check` and `grep bind docs` are not denied by it
- [x] A Write-tool write and a shell-redirect write to `.niwa/root-session.json` are denied by gate-write, as are renaming or removing the instance's `.niwa`, renaming or removing the instance directory, and `ln -sfn` at `.niwa`
- [x] The binding reader gives no machine role when `.niwa` is a symlink, when `root-session.json` is a symlink, is not a regular file, is not owned by the current user or is over 4 KiB, or when its host differs from this host's identity
- [x] With an `[[instance_roles]]` entry naming the instance root, its `instance.json` `created` time, this host's identity and role `upkeep` (`commands = ["claude plugin list"]` under ask rule `claude`), the bound session (payload `session_id` equal to the bound id, no `NIWA_DISPATCH_MODE`, no launch record, `CLAUDE_PROJECT_DIR` resolving to the root) gets `claude plugin list` allowed with rule `role:upkeep`, and a role authority listed on `upkeep` is not held
- [x] Each of these gets `claude plugin list` asked, with every other input the same as the allowed case: a second session id at the root; a session the bound session starts (its own id); a session with `NIWA_DISPATCH_MODE` unset and `CLAUDE_PROJECT_DIR` forged to the root but another session id; a resumed session under a new id; the session after `/clear` (a new id); a session with `NIWA_DISPATCH_MODE` set or with a launch record in the instance; an unset `CLAUDE_PROJECT_DIR` (no fallback to the current directory); an entry whose `instance_created` differs (a later instance at the same path); an entry whose `host` differs; and a host whose identity can't be read
- [x] The machine identity is the `gethostuuid` host UUID on macOS and `/etc/machine-id` on Linux, and a stub on every other platform gives none and so no match
- [x] The binding file, `instance.json` and the machine identity are read only after the marker, launch-directory and entry checks pass: a gate call for a dispatched session, or with no entry for its root, reads none of them
- [x] An entry naming a role no layer declares is skipped with an `unknown-role` warning, and a malformed `[[instance_roles]]` table gives an `instance-roles-invalid` warning and no machine role, with the rest of the policy loaded
- [x] With `XDG_CONFIG_HOME` pointing outside the home directory, a write to `$XDG_CONFIG_HOME/niwa/config.toml` is denied by gate-write, and `~/.config/niwa` stays protected
- [x] `niwa config set instance-roles` and `niwa config unset instance-roles` exist only to refuse: each exits non-zero with a message saying `instance_roles` is hand-edited in `config.toml`, and leaves `config.toml` byte for byte as it was (and creates none where there was none); a niwa rewrite of `config.toml` through any existing setter keeps the `[[instance_roles]]` entries
- [x] A bound root session is an agent session, so step 4's role cap applies to it: when it dispatches, `--role X` for a machine role it holds succeeds and records `X` in the child's launch record, and `--role Y` for a declared role it doesn't hold is refused with step 4's wording, naming `Y` and the roles it holds, and provisions nothing; the authorities it may grant are exactly what they are today for that session, with no machine role adding any
- [x] From a plain terminal at the same instance root (no agent session, a person), `niwa dispatch --role Y` still takes any declared role, including one no machine entry names
- [x] A resume of the bound session under its own id keeps the roles; the guide names this as the takeover limit, and no test asserts it is bounded
- [x] `docs/guides/gate-policy.md` shows an `[[instance_roles]]` entry and the bind command, and `docs/guides/authority-grants.md` lists the sessions that get nothing
- [x] Dispatch reads `[[instance_roles]]` only from `.config/niwa/config.toml` under the account's home from the user database: with `HOME` or `XDG_CONFIG_HOME` naming another directory holding an entry, the bound session holds no machine role
- [x] Dispatch takes the bound session's id from the Claude Code session record of the nearest `claude` process above it, never from a variable: a worker naming the bound id in its session variable and job record, with the record naming another session or no record, holds no machine role, and a walk past a process started with `NIWA_CALLER_KEY` or `NIWA_DISPATCH_MODE` gives none
- [x] A session record places nobody when its `pid` names another process, or its `procStart` is missing or isn't the walked process's start
- [x] A write, removal or rename under `sessions/` in `~/.claude`, `CLAUDE_CONFIG_DIR` or the account home's `.claude`, and under the account home's `.config/niwa` when `HOME` names another directory, is gate-write, a hard link to a record included
- [x] `bind-root` refuses a caller `callerplace.Place` sees as an agent (the caller key, an agent's session variable, or a `claude` ancestor) with a terminal on standard input and output, for `--session` and `--clear`, and writes nothing
- [x] The gate denies with `builtin:bind-root` a `bind-root` spelled at run time: `printf 'niwa authority bind-%s' root | sh`, `x authority bind-$X`, `x authority $X`, `printf 'niwa authority b%s' ind-root | sh`, `printf 'niwa authority %s-root' bind | sh`, `printf '%s' 'niwa authority bi' 'nd-root' | sh` and `printf 'script -q /dev/null niwa authority b%s --session x' ind-root | sh`, while `x authority bindings`, `printf 'gh pr view %s' 1 | sh` and `printf 'niwa authority check\n' | sh` aren't denied by it
- [x] printf output whose format holds a `%` directive or a backslash escape other than `\n`, and echo or print output holding a backslash, is unresolved when a shell reads it; printf with only `\n` and echo with no backslash are still read
- [x] With a `[gate]` table that can't load, `niwa authority bind-root` is still denied by `builtin:bind-root`, not by the failure verdict

This step deliberately narrows the design's rule that an undispatched dispatcher is not limited by the role cap: a bound root session is an agent session, so it hands out only the machine roles it holds, as a dispatched session hands out only the roles its record holds. A person at a terminal keeps the design's rule.

**Check**: Run `go test ./internal/authority/... ./internal/gate/... ./internal/config/... ./internal/cli/...` and see the machine-role match table (one case per row above, allowed and asked), the `bind-root` deny table, the binding reader's refusal cases, the XDG protection test, the `config set` and `unset` refusal tests (which assert `config.toml` is unchanged), the bound-session dispatch cap tests (the held role allowed, the unheld role refused with nothing provisioned, the plain terminal unlimited) and the `bind-root` terminal and typed-id tests pass. Then, in a test workspace with ask rule `claude` and base role `upkeep` (`commands = ["claude plugin list"]`), add an `[[instance_roles]]` entry for the instance with its `created` time and this host's identity, run `niwa authority bind-root --session <id>` from a terminal at the instance root and type the id back, run `niwa gate explain 'claude plugin list'` with a payload naming that session and see allow with rule `role:upkeep`, then with another session id and see ask, and run `niwa gate explain 'timeout 5 niwa authority bind-root'` for a dispatched session and see deny with rule `builtin:bind-root`.

**Dependencies**: Step 4

**Files**: `internal/config/registry.go`, `internal/authority/machineroles.go`, `internal/authority/machineid_darwin.go`, `internal/authority/machineid_linux.go`, `internal/authority/machineid_other.go`, `internal/authority/rootsession.go`, `internal/cli/authority_bindroot.go`, `internal/gate/decide.go`, `internal/gate/bindroot.go`, `internal/cli/gate.go`, `internal/gate/protect.go`, `internal/callerplace/sessionrecord.go`, `internal/callerplace/procstart.go` (and its platform files), `internal/shellops/walk.go`, `internal/cli/config_set.go`, `internal/cli/config_unset.go`, `internal/authority/check.go`, `internal/cli/dispatch_authority.go`, `docs/guides/gate-policy.md`, `docs/guides/authority-grants.md`

### Step 6: Sessions and people can see which roles apply

**Goal**: A session and a person can see which roles apply and why. `niwa authority check` text and `--json` show each role the session holds with its source and the commands it gets, this host's machine identity with the instance's created time, and, for a session niwa didn't dispatch at an instance root, the session's own id and whether the root binding names it. The authority block a dispatched worker gets names its roles. The guides state that a lifted bare command runs whatever the working directory and `PATH` resolve it to, and the first niwa version that reads role `commands`. Machine and overlay roles, the bind command and the takeover limit are already in the guides from steps 3 to 5. This step adds no deny or ask rule.

**Acceptance Criteria**:
- [ ] `niwa authority check --json` carries an additive `roles` array of `{name, source, commands}`, with `source` `launch record` for a dispatched session's roles and `machine setting` for a bound root session's, and `commands` the role's entries the session gets; a session holding no role has no `roles` key, and every existing field keeps its meaning and the schema its version
- [ ] A session whose authority `niwa authority change` withheld lists its roles with `commands` empty and a `withheld` mark, since withholding keeps the roles and drops their commands
- [ ] `--json` carries a `machine` object with `identity` (this host's identity) and `instance_created` (the `created` time in the instance's `.niwa/instance.json`) when niwa reads both; a host with no identity has no `identity` key
- [ ] For a session niwa didn't dispatch, run at an instance root, `--json` carries `root_session` with the session's own `session_id` (from its Claude Code session record, as dispatch places it) and `bound`, true only when `.niwa/root-session.json` passes the gate's reader checks and names that id; a dispatched session's answer has no `root_session`
- [ ] The text form prints the same facts as `Roles:`, `Machine:` and `Root session:` lines
- [ ] The authority block a dispatched worker gets carries a `Roles:` line naming its roles through the block's sanitizer, so a role name holding a line break or control character can't forge a line; the block never carries the machine identity; its nine rule statements are unchanged
- [ ] The compatibility tests against the 0.60 check document and block pass unchanged
- [ ] `docs/guides/authority-grants.md` describes the new check fields and the block's `Roles:` line, and `docs/guides/gate-policy.md` says a lifted bare command runs whatever the working directory and `PATH` resolve it to, and names the first niwa version that reads role `commands`

**Check**: Run `go test ./internal/authority/... ./internal/cli/...` and see the check document cases (a dispatched worker with a role, one withheld, a bound root session, an unbound root session, a root with no binding) in `--json` and text, the block sanitizer case and the compatibility tests pass. Then, in a test workspace with base role `upkeep` (`commands = ["claude plugin list"]`), dispatch a worker with `--role upkeep` and see `roles` with source `launch record` in its `niwa authority check --json`, and at a bound instance root see `root_session.bound` true for the bound session and false for another.

**Dependencies**: Step 5

**Files**: `internal/authority/check.go`, `internal/authority/block.go`, `internal/cli/authority_check.go`, `internal/cli/dispatch_authority_block.go`, `docs/guides/authority-grants.md`, `docs/guides/gate-policy.md`

## Implementation Sequence

The steps run in order. Step 3 needs only step 1, so it can run beside step 2.
