# niwa

Declarative workspace manager for AI-assisted development. niwa manages
multi-repo workspaces with layered [Claude Code](https://docs.anthropic.com/en/docs/claude-code)
configuration.

## What it does

niwa reads a TOML config file and sets up a multi-repo workspace where Claude Code
has properly scoped context in every repo from the first session. It handles:

- **Repo discovery** -- auto-discover repos from GitHub orgs, classify into groups
- **CLAUDE.md hierarchy** -- generate context files at workspace, group, and repo levels
- **Template expansion** -- variables like `{workspace_name}` and `{repo_name}` in content files
- **Per-repo overrides** -- custom settings, hooks, and env per repo
- **Overlay layer** -- companion repos that layer additional repos, groups, and Claude context onto the base config; auto-synced on every apply
- **Multi-instance** -- run multiple workspace instances from the same config
- **Both agents** -- every apply prepares Claude Code and Codex alike, with no agent flag on create or apply; you pick which one a launched session runs as per command (`niwa dispatch --harness`), per shell (`NIWA_DISPATCH_HARNESS`), per workspace (`[workspace].default_agent`), or per machine (`niwa config set default-dispatch-harness`), and none of it changes what apply prepares. See `docs/guides/codex-agent.md` for those settings, and for what a Codex session gets and what it doesn't

## Quick start

### 1. Install

```bash
curl -fsSL https://raw.githubusercontent.com/tsukumogami/niwa/main/install.sh | sh
```

Or via tsuku: `tsuku install tsukumogami/niwa`

Or from source: `go install github.com/tsukumogami/niwa/cmd/niwa@latest`

The installer and the tsuku recipe both wire up shell integration, including
dynamic tab-completion for workspace, instance, and repo names. Open a new
shell after installing and `niwa go <tab>` will list matches from your
current workspace and registered workspaces.

### 2. Create a workspace

```bash
niwa init my-project
```

This creates `./my-project/` and writes `./my-project/.niwa/workspace.toml`
with a commented template you can edit. The directory name matches the
positional name; you don't need to pre-create it. With the niwa shell
wrapper sourced (the installer wires this up by default), your shell is
also `cd`'d into the new directory after init returns — a single command
leaves you inside the workspace ready to keep working. Run `niwa init`
with no positional name to scaffold in the current directory instead.

### 3. Configure

Edit `.niwa/workspace.toml`:

```toml
[workspace]
name = "my-project"
content_dir = "claude"

[[sources]]
org = "my-github-org"

[groups.public]
visibility = "public"

[groups.private]
visibility = "private"
```

### 4. Add content files

Create content files in `.niwa/claude/` that become CLAUDE.md files in your workspace:

```
.niwa/claude/
  workspace.md      ->  CLAUDE.md at workspace root
  public.md         ->  public/CLAUDE.md
  private.md        ->  private/CLAUDE.md
  repos/my-repo.md  ->  public/my-repo/CLAUDE.local.md
```

Reference them in the config:

```toml
[content.workspace]
source = "workspace.md"

[content.groups.public]
source = "public.md"
```

`[content]` is agent-neutral: the same declared sources reach every agent
niwa prepares the workspace for, each under that agent's own filename
(`CLAUDE.md` and `CLAUDE.local.md` for Claude Code, `AGENTS.md` and
`AGENTS.override.md` for Codex).

`[claude.content]` is a deprecated alias for it and still parses cleanly,
with a warning, until niwa v1.0. This reverses the v0.7 move that put
`[content]` under `[claude]`: that move was made because every consumer
wrote a `CLAUDE.md`-shaped destination, which stopped being true once a
second agent read the same content. A workspace already on `[content]`
needs no change and simply stops being warned at; a workspace on
`[claude.content]` keeps working and can move the table name at its
convenience. Setting both is an error.

Each agent's delivery has its own switch, and neither reaches the other:

```toml
[repos.my-repo.claude]
enabled = false            # skip Claude Code delivery for this repo

[codex]
enabled = false            # skip Codex delivery workspace-wide
```

Both default to enabled, both are accepted at the workspace level and on a
per-repo override, and the per-repo value wins.

### 5. Create an instance

```bash
niwa create
```

This creates a workspace instance as a subdirectory, clones all repos, and
installs CLAUDE.md files. Run `niwa create` again to create parallel instances
(numbered automatically), or `niwa create --name hotfix` for a named one.

### 6. Update after config changes

```bash
niwa apply
```

From within an instance, this applies config to that instance. From the
workspace root, it refreshes the root's own config (hooks, permissions,
`CLAUDE.md`) and leaves the instances alone; `niwa apply --cascade` there applies
config to every instance as well. Apply is idempotent -- it clones missing
repos, regenerates content files, and cleans up repos removed from the config.

## Commands

| Command | Description |
|---------|-------------|
| `niwa init [name]` | With `[name]`: create `./<name>/` and scaffold a config inside it. Without `[name]`: scaffold in the current directory |
| `niwa init <name> --from <org/repo>` | Create `./<name>/` and clone a shared workspace config from GitHub into it; `<name>` overrides the cloned `[workspace] name` everywhere niwa surfaces it |
| `niwa init <name> --from <org/repo> --overlay <repo>` | Use `<repo>` as the overlay instead of auto-discovering one (`--overlay` and `--no-overlay` are mutually exclusive) |
| `niwa init <name> --from <org/repo> --no-overlay` | Skip overlay discovery entirely |
| `niwa init <name> --from <org/repo> --bootstrap` | Scaffold a minimal `.niwa/workspace.toml` when the source repo has no config yet; stage it on a `niwa-bootstrap/<sid>` branch. See `docs/guides/init-bootstrap.md` |

When `<name>` is already registered to a different directory, `niwa init` refuses by default. Pass `--rebind` to retarget the registry entry to the new directory; the previous directory at the old root is left intact.
| `niwa create [--name <name>]` | Create a new workspace instance; on a TTY, shows a live status line ("cloning <repo>...") while each repo is processed |
| `niwa apply [--instance <name>] [--cascade]` | Apply config to one instance (from an instance), or refresh the root's own config (from the root; add `--cascade` to apply to every instance too); on a TTY, shows a live status line ("cloning <repo>...", "syncing <repo>...") while each repo is processed. A repo folder that holds files but isn't a git clone is left as it is, and apply fails with an error that names it |
| `niwa status [instance]` | Show workspace health: repos, drift, last applied |
| `niwa reset [instance] [--force]` | Tear down and recreate an instance; refuses what `niwa destroy` refuses, and `--force` ends the sessions running in it first |
| `niwa destroy [instance] [--force] [--keep-session]` | Permanently remove an instance; when `[channels.mesh]` is configured, SIGKILLs running workers first, then stops the mesh watch daemon with a grace window. Also removes the finished Claude Code background session that owns the instance (its transcript stays resumable with `claude --resume`); a running session is kept, and `--keep-session` keeps it -- see `docs/guides/ephemeral-session-instances.md`. At the workspace root, `--workspace` destroys every instance and the workspace itself, and then removes the workspace's `[registry.<name>]` entries from `~/.config/niwa/config.toml`, leaving the rest of the file as it was |
| `niwa config unset registry <name>` | Remove one `[registry.<name>]` entry from `~/.config/niwa/config.toml`, such as a stale one whose workspace is already gone; the workspace directory isn't touched and the rest of the file keeps its bytes. An entry written as an inline table or as dotted keys under `[registry]` can't be cut out safely, so the command refuses it and changes nothing; edit the file by hand for those |
| `niwa dissociate [instance]` | Copy every git object an instance's clones borrow from the workspace's host mirrors into the clones and remove their alternates files, so the instance no longer depends on the mirrors; run it before copying or archiving an instance -- see `docs/guides/reference-clones.md` |
| `niwa dispatch ["<task>"] [--name <slug>] [--throwaway] [--model <model>] [--harness <agent>] [--detach]` | Launch a background worker for `<task>` in its own ephemeral instance (Claude Code or Codex; `--harness` picks for one command, and `NIWA_DISPATCH_HARNESS`, `[workspace].default_agent`, and `niwa config set default-dispatch-harness` pick standing -- see `docs/guides/codex-agent.md`). The task is optional: with no argument on a terminal, dispatch opens an interactive capture so you can paste an error straight in (Enter dispatches, Ctrl-J inserts a newline, Ctrl-C cancels). `--throwaway` begins the session's name with `throwaway_dont_approve_`, for a session that exists only for a test and is removed afterwards, never for real work; it leaves 17 characters for `--name`. `--model` picks the worker's main-loop model: a capability category (`fast`/`balanced`/`powerful`) or a versionless vendor name (`fable`/`sonnet`/`opus`/`haiku`); set a `dispatch_model` default in `~/.config/niwa/config.toml` `[global]` to apply it to every dispatch and every `niwa watch` review. With neither set, no `--model` is passed and the worker or review runs on Claude Code's own default model. Set `remote_control_on_dispatch = true` in the same `[global]` to start dispatched workers with Claude Code Remote on, so you can steer them from Agent View / mobile -- see `docs/guides/remote-control-on-dispatch.md`. Set `dispatch_permission_mode` in the same `[global]` (or run `niwa config set dispatch-permission-mode <mode>`) to pick the permission mode Claude workers start in on this machine, over the workspace's permissions posture; `--permission-mode` still wins for one dispatch, and a dispatched session's worker is held within that session's own mode -- see `docs/guides/dispatch-permission-mode.md` |
| `niwa resume <instance-name \| session-id \| session-name> ["<prompt>"]` | Bring a dispatched Claude worker back from the launch record dispatch wrote: restores its instance under the original name and path when it was destroyed (repositories at their current remote state; unpushed work isn't restored), then runs `claude --bg --resume <session id>` with the recorded flags, never in a more permissive mode than current policy gives -- see `docs/guides/ephemeral-session-instances.md` |
| `niwa watch --once` | From a plain terminal or a schedule, never an agent session: stage a review for each open PR you're a directly requested reviewer on, in a repository the workspace lists: a background Claude Code session in its own instance reads the PR and drafts a review, and never posts it. A later pass continues an idle review when the PR moves and cleans up reviews you've dismissed. `watch_sandbox` (set with `niwa config set watch-sandbox required\|off`) decides whether review sessions run in the OS no-egress sandbox, and `watch_max_staged` (`niwa config set watch-max-staged <n>`) caps how many may be live at once -- see `docs/guides/watch-reviews.md` |
| `niwa stop [--workspace <root-or-name>] [--json] <target>` | Stop one Claude Code session in a workspace, named by its instance name or path, session id, session name, short id or dispatch id, matched exactly, and wait until Claude Code lists it stopped; nothing is removed. A person may stop any session, also from an app or a script with no terminal, and a dispatched session only its own dispatch subtree -- see `docs/guides/program-results.md` |
| `niwa cleanup [--workspace <root-or-name>] [--discard-unpushed] [--confirm] [--json] <target>` | Remove one finished session's agent entry, instance and session record after every check passes; a running session, a shared or busy instance and unpushed work are refused, and `--discard-unpushed`, which the refusal names as what a session above it in its dispatch lineage, or a person from a terminal outside any agent session, runs, removes the work anyway and lists it in the result. A person may clean up any session, also from an app or a script with no terminal (`--discard-unpushed` and `--confirm` need one), and a dispatched session only its own dispatch subtree -- see `docs/guides/program-results.md` |
| `niwa sessions [--json]` | List the session records of every registered workspace, with the state of each workspace root; reads only, writes nothing and starts no session watcher -- see `docs/guides/program-results.md` |
| `niwa workspace list [--json]` | List the registered workspaces, ordered by name, with the state of each one's root -- see `docs/guides/program-results.md` |
| `niwa workspace check [--json] <folder>` | Check that a folder is a workspace root whose configuration niwa can use -- see `docs/guides/program-results.md` |
| `niwa workspace make [--json] --repo <spec> [--repo <spec> ...] <name> <folder>` | Make a workspace in a folder from a list of repositories, register it and create its first instance with every repository cloned and setup scripts off. A repository that fails to clone is listed failed with a reason and the workspace is kept, exiting 7. It runs unattended: git never prompts (credential helpers still answer), each clone has a ten-minute deadline, and no Claude Code trust entry or MCP server approval is written; `--json` streams progress lines and ends with one result document -- see `docs/guides/program-results.md` |
| `niwa workspace retry [--json] [--workspace <root-or-name>] <instance> <repo>` | Clone one repository an instance records as not cloned, such as one a make couldn't clone, and leave every other repository as it is. It takes the instance's lock, clones only into a missing or empty directory, runs unattended as make does and writes no trust; a clone that fails again leaves the repository not cloned and exits 7, as does any other repository still not cloned -- see `docs/guides/program-results.md` |
| `niwa mesh watch --instance-root <path>` | Run the mesh watch daemon (started automatically by `niwa apply` when `[channels.mesh]` is configured; not normally invoked directly) |
| `niwa task list` | List tasks (filter by `--role`, `--state`, `--delegator`, `--since`) |
| `niwa task show <task-id>` | Show envelope, state, and transitions for one task |
| `niwa version` | Print version information |
| `niwa --no-progress <command>` | Suppress the animated status line regardless of TTY state |

`--no-progress` is a persistent flag -- it applies to all subcommands. Use it in CI pipelines and scripts where the animated status line is unwanted.

On a TTY, `niwa create` and `niwa apply` show a single in-place status line for the current operation; completed-repo lines scroll normally above it. On non-TTY output (piped, redirected, or CI), output is append-only, identical to previous behavior.

## Shared workspace configs

Teams can share workspace configs via a GitHub repo:

```bash
# Clone config from GitHub; the workspace root is ready to use
niwa init my-team --from my-org/workspace-config
# Create an instance to work in
cd my-team && niwa create
```

`niwa init` leaves you with a ready workspace root — it materializes the root
configuration (CLAUDE.md, Claude Code settings and skills) but clones no repos.
The repos live inside instances: `niwa create` makes one. You do not need to run
`niwa apply` first; apply's job is to refresh an already-set-up workspace, not to
set it up.

The config repo is materialized as `.niwa/` — a snapshot of the source content at
a specific commit, not a git checkout. Each `niwa apply` checks for upstream
changes and atomically refreshes the snapshot when they exist. Edits to files the
source supplies don't survive a refresh, so make those changes upstream and
re-apply. Files you add under `.niwa/` that the source doesn't supply are kept,
except a top-level `.niwa/.git`, which every refresh drops.

The snapshot model means upstream history rewrites (force pushes) resolve cleanly
on the next apply — the legacy git-pull workflow that backed earlier niwa versions
couldn't recover from this. See `docs/guides/workspace-config-sources.md` for
slug grammar, discovery rules, drift detection, and the provenance marker.

Once registered, the same source URL can be re-cloned in a different
directory. Because the registry already maps `my-team` to its previous
directory, niwa refuses a plain `niwa init my-team` and points you at
either `--rebind` (retarget the registry to the new directory) or the
global config TOML (remove the entry manually). The escape hatch is the
`--rebind` flag:

```bash
cd ~/other-dir
niwa init my-team --rebind
niwa apply
```

The previous directory at the old root is left untouched; only the
registry's pointer moves.

### Overlay discovery

When you run `niwa init --from <org/repo>`, niwa looks for a companion repo named
`<repo>-overlay` in the same org. If it exists and you have access, it's cloned
alongside the base config and merged in before workspace setup runs. Subsequent
`niwa apply` calls pull the latest overlay automatically.

You don't have to do anything for this to work -- it's automatic. But you have two
escape hatches:

```bash
# Point to a specific overlay repo instead of the auto-discovered one
niwa init my-team --from my-org/workspace-config --overlay my-org/my-custom-overlay

# Skip overlay discovery entirely
niwa init my-team --from my-org/workspace-config --no-overlay
```

`--overlay` and `--no-overlay` are mutually exclusive.

Every instance keeps the choice its workspace was made with. The same goes for
`niwa init --skip-global`, which leaves out your personal config. If you used
either flag with an older niwa, see
[instances made before the choice was recorded](docs/guides/workspace-config-sources.md#instances-made-before-the-choice-was-recorded).

### Overlay content

When the overlay repo provides content files, `niwa apply` integrates them into the
workspace without touching base config files:

- **Repo CLAUDE.local.md** -- if the overlay config maps `OverlaySource` to a repo, its
  content is appended to that repo's `CLAUDE.local.md` after a blank line. Base content
  comes first; overlay content is added below it.
- **CLAUDE.overlay.md** -- if the overlay provides a `CLAUDE.overlay.md` file at its root,
  it's copied to the workspace instance root. niwa injects `@CLAUDE.overlay.md` into the
  workspace `CLAUDE.md` automatically.

The import order in `CLAUDE.md` is always:

```
@workspace-context.md
@CLAUDE.overlay.md
@CLAUDE.global.md
```

Users without overlay access see none of these additions. Their workspace is identical to
one set up from the base config alone.

## Config reference

See the [workspace config design](docs/designs/current/DESIGN-workspace-config.md)
for the full schema reference, including sources, groups, content hierarchy,
per-repo overrides, hooks, settings, and environment configuration.

## macOS Gatekeeper

macOS may block unsigned binaries. If you see a warning:

```bash
xattr -d com.apple.quarantine ~/.niwa/bin/niwa
```

## License

[MIT](LICENSE)
