# niwa

Declarative workspace manager for AI-assisted development. Manages multi-repo
workspaces with layered Claude Code configuration (CLAUDE.md hierarchy).

## Repo Visibility: Public

## Default Scope: Tactical

## Architecture

Go CLI using cobra. Entry point at `cmd/niwa/main.go`, commands in `internal/cli/`,
version info in `internal/buildinfo/`.

## Conventions

- Go code: standard gofmt, go vet only (no external linters)
- Conventional commits
- No emojis in code or documentation
- Never add AI attribution or co-author lines to commits or PRs

## Testing

Unit tests live alongside source files (`*_test.go`). Functional
(end-to-end) tests live in `test/functional/` and run the compiled
binary via `make test-functional` or `make test-functional-critical`.

When you ship a user-facing CLI command or fix a regression in the
init → create → apply workflow, add a `@critical` Gherkin scenario in
`test/functional/features/`. See
`docs/guides/functional-testing.md` for patterns and the
`localGitServer` helper that provides offline bare-repo fakes.

## Contributor Guides

- `docs/guides/authority-grants.md` — authority levels and named grants for dispatched sessions: the `[authority]` table, the machine keys and the dispatch flags, the rule that a dispatch never grants its child more than its dispatcher holds, the record `niwa authority show --json` prints and its versioning, `decide`, `niwa authority check` (its document, its three states and how a session is bound through its mapping, lineage entry or session records, points answered in every state with their `source`, the `teardown` point, and the dispatcher seat in `parent` with its delivery facts, their limits and the host-local note), the held and settle rules with the reference checks gates source (CI runs them from the guide inside a stub gate), the gate on the binding and the gate that reads by instance, `NIWA_BIN` in settings documents, migrating to a declared ceiling, the cap-change non-goal, and what the record doesn't guarantee
- `docs/guides/dispatch-first-read.md` — `--first-read`: declaring a brief's bounded first read at dispatch, the `.niwa/first-read.json` record and the PreToolUse guard the launch carries, which calls it allows, refuses and counts, the refusal text, and its limits (file-name match in Bash, simple commands only, fails open)
- `docs/guides/dispatch-lineage.md` — the lineage resource attributes a dispatched Claude worker carries on its telemetry: the six `niwa.` lineage attributes and the two authority ones, the `--brief` and `--skill` flags, how the value reaches a background worker through the `--settings` document and the launch environment, how the developer's own `OTEL_RESOURCE_ATTRIBUTES` is carried forward, what sessions niwa doesn't launch get, and the live check with the Claude Code version it last passed on
- `docs/guides/dispatch-profiles.md` — `[session.dispatch_profiles]` and `niwa dispatch --profile`: the three drop keys and their grammar, the `auto_compact_window` key (the Claude Code compaction window, rendered only into the launch settings document's env, dropped from every launch's inherited environment, kept from the launch record on resume and retask), `[session] default_dispatch_profile` and its Codex skip, the coordinator profile, the load-time and dispatch-time refusals, what a Claude profile can't drop (ToolSearch, CronCreate) and why, how a profile stops at its session, a profiled coordinator's leading slash invocation and the EnterWorktree note, the resume and retask checks against the current config, the `ENABLE_CLAUDEAI_MCP_SERVERS` upgrade break, and the three live checks with how to read turn-0 context
- `docs/guides/codex-agent.md` — running Codex in a prepared workspace: choosing which agent harnesses a dispatch (`--harness`, `NIWA_DISPATCH_HARNESS`, `[workspace].default_agent`, and `[global].default_dispatch_harness`), background dispatch and its costs, what a Codex session gets, the generated gap list of what it doesn't, and what niwa writes into the developer's own Codex configuration
- `docs/guides/ephemeral-session-instances.md` — one ephemeral instance per Claude Code background session: SessionStart/SessionEnd hooks, mapping store, `niwa reap` and the places to deny the agent writes to (`~/.niwa/`, the root's `.niwa/`, the root directory, sibling instances and tombstones, the person's git configuration and attributes files, ssh and Claude Code configuration, the directories on the filtered `PATH`, the programs there and git's libexec, the whole `PATH` for the on-reap and pre-removal commands, Claude Code's jobs root and transcripts, the Codex session store, the `gh` configuration destroy's pull-request lookup reads, the shell startup files and niwa's own binary, and why a niwa the agent starts isn't bound by the list, under sandbox write restrictions that cover Bash), `NIWA_REAP_KEY` and the `[session.on_reap]` command (its fixed environment, timeout and step budget, warning line, retry at later reaps and the ten-run limit, where it does and doesn't run), the launch store and `niwa resume` (how it finds a record by its six identifiers, restores a destroyed instance and its trust, the stricter permission mode, and every refusal), `niwa retask` (handing a worker whose job entry is still listed its next task in the same session: the stop, settle, flagless wake and check, `--interrupt` for a worker stuck mid-turn, the saved-options check after the wake, its state words and what to do about each, copy removal, and the escape for a build that always copies), context-aware `niwa apply`, opt-out
- `docs/guides/session-env-passthrough.md` — `[session.dispatch_env]`: the `passthrough` and `unset` lists read at dispatch only, what a Claude or Codex worker and a `niwa watch` review get, the load-time refusals, and why pass-through values must never be credentials (they ride the worker's command line)
- `docs/guides/file-distribution.md` — the three file tables (`[files]`, `[instance.files]`, `[root.files]`): repo `.local` rewrite vs verbatim non-repo distribution, the `.mcp.json` use case and which MCP servers niwa pre-approves, tracking/cleanup, and limitations
- `docs/guides/functional-testing.md` — end-to-end test patterns and the `localGitServer` helper
- `docs/guides/init-bootstrap.md` — `niwa init --bootstrap` flow: scaffold template, visibility lookup, branch-name format, success block
- `docs/guides/instance-trust.md` — the opt-in `[claude] trust_instances` key that marks each instance root trusted in Claude Code's user config: base and overlay precedence, what niwa writes and where (`CLAUDE_CONFIG_DIR`, the symlink-resolved key, Claude Code's own lock), the `claude_trust` record that bounds removal on destroy, reap and the off switch, what trust lets Claude Code run without asking, which sessions it covers, the "still seeing prompts" check, declaring an MCP server in an overlay, and the Claude Code version the live check last passed on
- `docs/guides/launch-admission.md` — the free-disk launch floor: the default of 15 GiB and the three levels (`[global.admission]`, `[session.admission]`, built-in), the off switch, the refusal and its way-out block, `--skip-admission`, the failed reading that fails open, the entry point table (dispatch and create refuse, watch defers, the SessionStart provisioner warns, resume, reset, init, a continuing watch review and the session watcher are never refused), and the machine record `~/.niwa/admission.log` with its fields, events and rotation
- `docs/guides/launch-environment.md` — `niwa dispatch --environment`: the JSON document and its `path` and `plugin_dirs` fields, how the PATH directories and `--plugin-dir` pairs reach the worker, the launch record's `environment` object, what resume and retask keep and check again (the exact PATH match, the in-order `--plugin-dir` comparison, the directory checks), every refusal with its reason word (`environment-unusable`, `invalid-record`, `options-drift`), `[claude] leave_user_config` (what niwa stops writing to the Claude Code user config, that turning it on undoes nothing, its `config-invalid` conflict with `trust_instances`, and the workspace root following the base config), and why the caller should trust the named directories as it would trust code
- `docs/guides/machine-identity-vault-sync.md` — opting into machine-identity sync from your personal vault, vault key schema, audit surfaces
- `docs/guides/one-time-notices.md` — how to add informational messages that appear once per workspace instance
- `docs/guides/program-results.md` — the `--json` form programs read from niwa's session commands: one JSON object on standard output with `schema` first, every kind and its fields, the session object, the `niwa.refusal/v1` document and its closed set of reason words (with the command that prints each), the row-state words, the exit codes and the retask/resume exception, the versioning rule, untrusted display text, the reserved facts kind and the creation-progress stream; `internal/clidoc` holds the same kinds and words, and its page test fails when the two disagree
- `docs/guides/reference-clones.md` — new clones borrowing git objects from the workspace's host mirrors: where the mirrors live (`~/.niwa/w-<key>/mirrors/`), `share_git_history` at workspace and repo level, `niwa dissociate` (what it copies, its refusals, the leftover `alternates.niwa-dissociate`, when to run it), and the ordered steps for purging a commit from the host
- `docs/guides/session-keep-alive.md` — keeping dispatched remote-control sessions reachable across idle: the `--keep-alive` / `keep_alive_on_dispatch` opt-in, RC-only scope, and the close-not-archive release behavior with the ~7-day TTL backstop
- `docs/guides/session-message-acceptance.md` — letting a dispatched worker take messages from other Claude Code sessions without an approval prompt: the `[global] accept_session_messages_on_dispatch` machine key, the tri-state `--accept-session-messages` flag and their precedence, the audit and override lines, the one-time explanation and its marker, the `niwa list` marker and `accepts_session_messages` field, the `niwa watch` exclusion and its deny hook, and the Claude Code version the manual delivery check last passed on
- `docs/guides/setup-scripts.md` — the contract a repo's `scripts/setup/` runs under: working directory and why not to walk up from it, the environment a script gets and what is removed from it, how a script learns a terminal is available and prompts through `/dev/tty`, idempotency, opting a repo into worktree runs, and what a failure does
- `docs/guides/worktree.md` — `niwa worktree` lifecycle: create/apply/destroy/list/attach/detach, content install, deprecation alias, and worktrees from sessions launched at a workspace or instance root: `<repo>/<slug>` naming and resolution order, the `niwa worktree guard` steering hook and what it doesn't inspect, session-start context, `[claude] worktree_delegation` and the per-instance opt-out, the untrusted-root warning, and removing native `.claude/worktrees/` checkouts by hand
- `docs/guides/vault-integration.md` — vault provider architecture and acceptance coverage
- `docs/guides/workspace-config-sources.md` — config source resolution, snapshot model, and discovery conventions
