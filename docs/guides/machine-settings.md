# Machine settings

Settings that belong to one machine, not to a workspace, live in your niwa
config file: `~/.config/niwa/config.toml`, or
`$XDG_CONFIG_HOME/niwa/config.toml` when `XDG_CONFIG_HOME` is set. niwa
creates the file the first time it registers something (a workspace, a
personal overlay, a `niwa config set` value), and nothing in a cloned
workspace config can write to it.

Some `[global]` keys have a `niwa config set` command and a matching
`niwa config unset`. The rest don't: to set them, edit the file by hand. A
later `niwa config set` or `niwa init` rewrites the file but keeps every key
it knows about, hand-edited ones included.

## `[global]` keys

| Key | What it does | Command |
|-----|--------------|---------|
| `clone_protocol` | How niwa clones from GitHub: `"ssh"` (the default) or `"https"`. Covers workspace repos and the personal overlay repo. | none, edit the file |
| `clone_workers` | How many repos `apply`, `create` and `dispatch` clone at once. Unset uses the built-in default of 8. `--parallel <n>` overrides it for one run. Lower it on a slow or flaky network. | none, edit the file |
| `auto_install_plugins` | `false` stops niwa from installing its embedded Claude Code plugin when it detects an older-layout config source. Unset or `true` keeps the install. `--no-install-plugins` on `apply` or `create` skips it for one run. | none, edit the file |
| `dispatch_model` | The model a `niwa dispatch` worker and a `niwa watch` review run on when `--model` isn't given: `fast`, `balanced`, `powerful`, or `fable`, `sonnet`, `opus`, `haiku`. Unset passes no model, so Claude Code uses its own default. | none, edit the file |
| `remote_control_on_dispatch` | `true` starts dispatched workers with Claude Code Remote on. A workspace or instance setting can still turn it off. See [remote-control-on-dispatch.md](remote-control-on-dispatch.md). | none, edit the file |
| `keep_alive_on_dispatch` | `true` keeps remote-control workers reachable across long idle. `--keep-alive` and `--keep-alive=false` override it for one dispatch. See [session-keep-alive.md](session-keep-alive.md). | none, edit the file |
| `accept_session_messages_on_dispatch` | `true` lets dispatched workers take messages from other Claude Code sessions without asking. Only this file sets it; no workspace config is read for it. `--accept-session-messages` overrides it for one dispatch. See [session-message-acceptance.md](session-message-acceptance.md). | none, edit the file |
| `principal` | The person dispatches on this machine act for, as the lineage record names them. Unset leaves it empty. See [dispatch-lineage.md](dispatch-lineage.md). | none, edit the file |
| `default_dispatch_harness` | The agent a dispatch runs when nothing narrower picks one: `claude` or `codex`. See [codex-agent.md](codex-agent.md). | `niwa config set default-dispatch-harness <agent>` |
| `dispatch_permission_mode` | The permission mode Claude workers start in on this machine. It outranks the workspace's permissions posture. See [dispatch-permission-mode.md](dispatch-permission-mode.md). | `niwa config set dispatch-permission-mode <mode>` |
| `watch_sandbox` | Whether `niwa watch` reviews run in the OS no-egress sandbox: `required` (the default) or `off`. See [watch-reviews.md](watch-reviews.md). | `niwa config set watch-sandbox <required\|off>` |
| `watch_max_staged` | The most `niwa watch` review sessions that may be live at once. | `niwa config set watch-max-staged <n>` |
| `authority_level` | Caps the authority level of every dispatch on this machine. See [authority-grants.md](authority-grants.md). | `niwa config set authority-level <level>` |
| `authority_ceiling` | Narrows which authorities a dispatch on this machine may be granted. | `niwa config set authority-ceiling <a>[,<b>...] \| none` |

Each command in the last column has an `unset` partner with the same name,
for example `niwa config unset watch-sandbox`.

## `[global.admission]`

| Key | What it does | Command |
|-----|--------------|---------|
| `disk_floor_gib` | The free-disk floor, in GiB, below which `dispatch` and `create` refuse to start. Unset uses the workspace's floor or the built-in 15 GiB. | none, edit the file |
| `enabled` | `false` turns the free-disk check off on this machine. | none, edit the file |

See [launch-admission.md](launch-admission.md) for how the levels combine.

## Other tables in the same file

These aren't `[global]` keys, but they share the file:

- `[global_config] repo` names your personal overlay repo. Set it with
  `niwa config set global <repo>` and remove it with
  `niwa config unset global`; see [personal-overlay.md](personal-overlay.md).
- `[registry.<name>]` records each workspace's root and source. `niwa init`
  writes it.
- `[env]` and `[claude.env]` (each with `vars` and `unset`) form the
  host-local env layer: per-key values and removals this one machine applies
  after every other layer, the personal overlay included. There's no command
  for them. See
  [vault-integration.md, Host-local overrides](vault-integration.md#host-local-overrides).

## Example

```toml
# ~/.config/niwa/config.toml
[global]
clone_protocol = "ssh"
clone_workers = 4
dispatch_model = "balanced"
remote_control_on_dispatch = true
keep_alive_on_dispatch = true
dispatch_permission_mode = "auto"    # written by niwa config set

[global.admission]
disk_floor_gib = 20

[global_config]
repo = "<you>/niwa-overlay"          # written by niwa config set global
```
