# Personal overlay

A personal overlay is a config repo you own that niwa layers on top of every
workspace on your machine. It carries what's yours rather than your team's:
your vault project, your own tokens, Claude Code settings and hooks you want
everywhere, and context you want every session to read. You register it once
per machine with `niwa config set global <repo>`, and every apply after that
picks it up.

niwa's code and messages also call it the "global config", after the
`[global_config]` table that records it.

## How it differs from a workspace overlay

niwa has two kinds of overlay, and they're easy to mix up:

| | Workspace overlay | Personal overlay |
|---|---|---|
| Owned by | The team, next to its workspace config | You |
| Applies to | One workspace | Every workspace on the machine |
| Found by | Convention: `<org>/<repo>-overlay` beside the `--from` repo, or `niwa init --overlay <repo>` | `niwa config set global <repo>` |
| Turned off by | `niwa init --no-overlay` | `niwa init --skip-global`, or `niwa config unset global` |
| File niwa reads | `workspace-overlay.toml`, plus `CLAUDE.overlay.md` | `niwa.toml` at the repo root, plus `CLAUDE.global.md` |
| Local copy | Under niwa's overlay cache, one per overlay repo | `$XDG_CONFIG_HOME/niwa/global` |

A workspace overlay adds repos, groups and context that a subset of the team
can see. A personal overlay can't add repos or groups. It adds settings, env,
secrets, files and context on top of whatever workspace you're in, and its
values win over the team's except where the team locks a key (see
[Conflicts](#conflicts-with-the-team-config) below).

## Creating one

Make a repo, private if it will hold anything personal, for example
`<you>/niwa-overlay`. Only two files at its root mean anything to niwa:

```
<you>/niwa-overlay/
  niwa.toml          # settings, env, secrets, vault provider
  CLAUDE.global.md   # optional: context every session reads
  hooks/             # optional: scripts your hooks point at
```

niwa copies the whole repo, so hook scripts can sit next to `niwa.toml`.

### `niwa.toml`

The file has a `[global]` table that applies to every workspace, and
optional `[workspaces.<name>]` tables that apply to one. Both take the same
keys:

```toml
# Vault provider for vault:// references in this file.
[global.vault.provider]
kind    = "infisical"
project = "<project-uuid>"

# Env written into each repo's env file.
[global.env.vars]
EDITOR = "nvim"

[global.env.secrets]
GITHUB_TOKEN = "vault://GITHUB_TOKEN"

# Claude Code settings; your value wins over the workspace's, key by key.
[global.claude.settings]
permissions = "ask"

# Promote env keys into the Claude session env, or set them there directly.
[global.claude.env]
promote = ["GITHUB_TOKEN"]

[global.claude.env.vars]
CLAUDE_CODE_ENABLE_TELEMETRY = "1"

[global.claude.env.secrets]
ANTHROPIC_API_KEY = "vault://ANTHROPIC_API_KEY"

# Hooks, by event. Relative script paths resolve inside the overlay's local copy.
[[global.claude.hooks.stop]]
scripts = ["hooks/notify.sh"]

# Values for one workspace only.
[workspaces.my-team.env.secrets]
GITHUB_TOKEN = "vault://my-team/GITHUB_TOKEN"
```

What each table does:

- `[global.vault.provider]` (or named providers under
  `[global.vault.providers.<name>]`) declares where `vault://` references in
  this file resolve. Infisical is the backend niwa supports. See
  [vault-integration.md](vault-integration.md) for the reference syntax.
- `[global.env]` takes `vars`, `secrets` and `files`, the same as a
  workspace's `[env]`. Use `secrets` for anything sensitive. `files` entries
  are added after the workspace's own.
- `[global.claude]` takes `settings`, `hooks`, `plugins` and `env`
  (`promote`, `vars`, `secrets`). Each hook event is a list of
  `{ matcher, scripts }` entries; relative script paths resolve inside the
  overlay's local copy, so ship the scripts in the overlay repo.
- `[global.files]` merges into the workspace's `[files]` table key by key
  (see [file-distribution.md](file-distribution.md)). An empty destination
  cancels a mapping the workspace declares.
- `[global.env_example_policy]` and `[global.env_output]` set your own
  defaults for the `.env.example` checks and secret output targets.
- `[workspaces.<name>]` takes everything above except a vault provider of its
  own: its `vault://` references resolve through the `[global]` provider.
  `<name>` is the workspace's `[workspace] name`.

### `CLAUDE.global.md`

If the repo has a `CLAUDE.global.md` at its root, apply copies it into each
instance root and adds it to the instance's imports after
`workspace-context.md` and `CLAUDE.overlay.md`. Use it for instructions you
want every session to have, whatever the workspace.

## Registering it

```sh
niwa config set global <you>/niwa-overlay
```

`<repo>` can be an `org/repo` shorthand or a full clone URL. The command
clones the repo to `$XDG_CONFIG_HOME/niwa/global` (`~/.config/niwa/global`
when `XDG_CONFIG_HOME` isn't set) and records it under `[global_config]` in
`~/.config/niwa/config.toml`. Running it again with a different repo
deletes the old copy and clones the new one.

To stop using it:

```sh
niwa config unset global
```

That deletes the local copy and the `[global_config]` entry. The next apply
in each instance drops what the overlay contributed.

## When it's refreshed

The local copy is a snapshot, not a git checkout. Every `niwa apply`,
`niwa create` and `niwa reset`, and every instance that `niwa dispatch` or
the SessionStart hook provisions, first checks the overlay repo for new
commits and replaces the snapshot when there are any. Push a change to the
overlay repo, run `niwa apply` in an instance, and the instance has it.

Some details:

- Edits you make inside `~/.config/niwa/global` to files the repo supplies
  are lost at the next refresh. Make changes in the repo and push.
- When GitHub can't be reached, apply keeps the snapshot it has and warns.
- `niwa worktree` applies read the snapshot as it is and don't refresh it.
- A `niwa.toml` that doesn't parse stops the apply with an error naming it.
- `niwa apply` from the workspace root without `--cascade` refreshes only
  the root, so instances pick up overlay changes when they're applied.

## Opting a workspace out

`niwa init --skip-global` records that the workspace doesn't use the
personal overlay. Every instance created from that workspace root inherits
the choice, and apply in those instances skips the overlay entirely: no
refresh, no `niwa.toml`, no `CLAUDE.global.md`. There's no flag on
`create` or `apply` for this; the choice is made at init.

To change a single key on one machine instead of dropping the whole overlay,
use the host-local env layer in `~/.config/niwa/config.toml`; see
[vault-integration.md, Host-local overrides](vault-integration.md#host-local-overrides).

## Conflicts with the team config

The personal overlay wins over the workspace config key by key for env vars,
env secrets, Claude settings and Claude env. Hooks are appended after the
workspace's hooks, and plugins are added to the workspace's list. The team
can protect keys with `[vault] team_only`; an overlay that sets one fails
the apply. Every shadowed key is reported during apply, by name and never by
value. The full rules are in
[vault-integration.md, Personal overlay flow](vault-integration.md#personal-overlay-flow).

A workspace with more than one `[[sources]]` must set
`[workspace].vault_scope` when a personal overlay is registered, or apply
refuses.

## The vault provider also syncs machine credentials

An anonymous `[global.vault.provider]` does two jobs. It resolves the
`vault://` references in your overlay, and it's where niwa fetches the
machine-identity credentials for other vault projects, so you don't have to
maintain `~/.config/niwa/provider-auth.toml` on every machine. Declaring it
is the opt-in. Named providers under `[global.vault.providers.<name>]` only
resolve references.

The key layout, how to populate it and how to audit it are in
[machine-identity-vault-sync.md](machine-identity-vault-sync.md).

## Fresh machine checklist

1. Install niwa and open a new shell.
2. Install the Infisical CLI and log in to the org that holds your overlay's
   vault project: `infisical login`. niwa uses that session to reach your
   personal vault.
3. Register the overlay: `niwa config set global <you>/niwa-overlay`.
4. Set any machine-only keys in `~/.config/niwa/config.toml`; see
   [machine-settings.md](machine-settings.md).
5. Set up your workspace: `niwa init <name> --from <org/repo>`, then
   `niwa create`. On a machine that already had instances, run `niwa apply`
   in each one, or `niwa apply --cascade` from the workspace root.
6. Check the result: `niwa status --audit-auth` shows where each vault
   credential came from.
