# Workspace Config Sources

A walkthrough for configuring where niwa fetches workspace
configuration from, the discovery rules that resolve a slug to a
location inside the source repo, and the snapshot model that
materializes the config on disk.

> **Implementation status (April 2026)**: the foundation packages
> (`internal/source`, `internal/testfault`,
> `internal/workspace/snapshot.go`,
> `internal/workspace/provenance.go`,
> `internal/github/{fetch,tar}.go`) and the v3 state schema +
> registry mirror fields are in place. The apply-pipeline rewrite
> that wires these together replaces today's `git pull --ff-only`
> code paths in `configsync.go`/`overlaysync.go`/`init.go`; that work
> is the remaining scope of PR #73 and lands in follow-up commits.
> User-facing behavior described below reflects the eventual contract
> per [DESIGN-workspace-config-sources.md](../designs/current/DESIGN-workspace-config-sources.md).

## What you get

- **Subpath sourcing.** A workspace config can live in any
  subdirectory of any git repo, not just at the root of a dedicated
  `dot-niwa` repo. `niwa init --from org/brain-repo:.niwa` resolves
  to the `.niwa/` subdirectory inside `org/brain-repo`. The whole-
  repo case is the degenerate `subpath = "/"` form, so existing
  `org/dot-niwa` registries continue to work unchanged.
- **Snapshot materialization.** `<workspace>/.niwa/` holds the
  resolved subpath's content plus a provenance marker
  (`.niwa-snapshot.toml`) and a manifest of what the source supplied
  (`.niwa-snapshot-manifest`). No `.git/`. Refresh replaces the
  directory atomically; edits to source-supplied files don't persist,
  but files you add that the source doesn't supply are kept.
- **Convention-based discovery.** `niwa init --from
  org/brain-repo` (no subpath) probes the source repo's root for a
  fixed marker vocabulary and resolves the subpath automatically.
- **Issue [#72](https://github.com/tsukumogami/niwa/issues/72)
  becomes structurally impossible.** No working tree means no
  fast-forward, no merge state, no divergence to reconcile.

## Quick start

### 1. Whole-repo source (existing standalone-`dot-niwa` workflow)

```bash
niwa init my-workspace --from org/dot-niwa
niwa create
niwa apply
```

niwa fetches the whole repo, materializes it at
`my-workspace/.niwa/`, and registers the workspace.

### 2. Brain-repo subpath source

```bash
niwa init my-workspace --from org/brain-repo:.niwa
niwa create
niwa apply
```

niwa fetches just the `.niwa/` subpath of `org/brain-repo` (via the
GitHub REST tarball API for github.com sources, or via
`git clone --depth=1` for other hosts). The rest of the brain repo
never touches disk.

### 3. Brain-repo with discovery (no subpath in slug)

```bash
niwa init my-workspace --from org/brain-repo
```

If the brain repo has `.niwa/workspace.toml` at root, discovery
resolves `subpath = ".niwa"` automatically. The discovered subpath
is recorded in the registry so subsequent applies skip the discovery
probe.

## Slug grammar

```
[host/]owner/repo[:subpath][@ref]
```

| Form | Example |
|------|---------|
| Whole repo, default branch | `tsukumogami/niwa` |
| Whole repo, pinned ref | `tsukumogami/niwa@v1.2.0` |
| Subpath, default branch | `tsukumogami/niwa:.niwa` |
| Subpath, pinned ref | `tsukumogami/niwa:.niwa@v1.2.0` |
| Non-GitHub host | `gitlab.com/group/repo:dot-niwa` |

Default host is `github.com`. The host segment is detected by a `.`
in the first segment of the slug (GitHub orgs cannot contain `.`).

The slug parser is strict (PRD R3):

| Rejected | Reason |
|----------|--------|
| `org/repo:` | Empty subpath after `:`. |
| `org/repo@v1:.niwa` | `@ref` must come after `:subpath`. |
| `org/repo: .niwa` | Embedded whitespace. |
| `org/repo:a:b` | Multiple `:` separators. |
| `org/repo@v1@v2` | Multiple `@` separators. |

## Discovery rules

When the slug omits an explicit subpath, niwa probes the source
repo root for marker files in this fixed precedence order:

| Rank | Marker | Resolved subpath |
|------|--------|------------------|
| 1 | `.niwa/workspace.toml` | `.niwa` |
| 2 | `workspace.toml` at root | `` (whole repo) |
| 3 | `niwa.toml` at root | `` (whole repo) |

When more than one marker is present at the source repo root,
discovery hard-errors with a diagnostic naming the conflicting
files. Resolve by removing one of the markers in the source repo;
there's no consumer-side override (an explicit slug-subpath bypasses
discovery entirely, but cannot resolve to "the repo root" because
empty subpaths are rejected).

When the rank-3 `niwa.toml` form resolves to repo root, niwa
**requires** `[workspace] content_dir` to be set explicitly per PRD
R8. This prevents niwa from accidentally reading brain-repo files
(`docs/`, `src/`, etc.) as content. Use `content_dir = "."` to
opt in to "the whole brain repo is content."

## Snapshot model

The materialized `<workspace>/.niwa/` directory contains:

1. Every regular file from the resolved subpath in the source
   commit, with directory structure preserved.
2. One provenance marker file: `.niwa-snapshot.toml`.
3. One manifest file, `.niwa-snapshot-manifest`, listing every path
   in item 1.
4. Anything else that was already there and that the source didn't
   supply: niwa's own local state (`instance.json`, `dispatch-briefs/`,
   `sessions/`, and `niwa watch`'s `watch-handled` and `watch/`) and
   whatever else you or a session keep there.

No `.git/` directory exists. `git status` inside the snapshot
returns "not a git repository." Manual edits to files the source
supplies survive only until the next refresh, which replaces them
from the upstream source.

### Local files under `.niwa/`

A refresh removes only paths the previous snapshot's manifest says the
source supplied. Every other path under `.niwa/`, at any depth, is
carried into the new snapshot with its mode, and symlinks stay
symlinks. So it's safe to keep notes, scripts or other state that has
to outlive any one instance under the workspace root's `.niwa/`; no
apply, create, dispatch or reset deletes it, at any scope. The same
rule covers every snapshot niwa keeps: the workspace overlay's and the
personal global config's, not only the workspace root's.

A few cases need a decision from you, or are worth knowing:

- If the source starts supplying a path you already created locally,
  the refresh refuses, names every such path, and leaves `.niwa/`
  untouched. Until you move or rename the local copies, every apply,
  create, dispatch and reset in the workspace fails the same way,
  including an unattended dispatch. Move your copies aside, or merge
  them into the source, and re-run.
- A snapshot written before the manifest existed has no record of what
  the source supplied. On its first refresh, every path the new source
  content lacks is kept, and apply prints a `warning:` listing them.
  If the source deleted one of those files on purpose, delete it by
  hand. A local file at a path the new source content does supply is
  replaced by the source's copy on that refresh, since nothing says it
  wasn't the source's. After that refresh the manifest exists and
  removals are exact.
- A top-level `.niwa/.git` is never kept, at any refresh, silently.
  That is how converting a legacy working tree to a snapshot drops its
  git metadata, and it means a repository you `git init` directly in
  `.niwa/` is lost at the next source move. Keep a tracked repository
  in a subdirectory instead; a `.git` below the top level is carried
  like any other path.
- A socket, FIFO or device file under `.niwa/` can't be copied. The
  refresh drops it for good and prints a `warning:` naming it; the
  warning is the only record.
- A local file niwa can't read (mode 000, say) fails the refresh,
  naming it, until its permissions are fixed or it's moved. It isn't
  skipped the way a FIFO is: skipping would delete it at the swap, and
  it may be the only copy.
- If a refresh is killed between moving the old snapshot aside and
  moving the new one in, `.niwa/` is missing and `.niwa.prev/` holds
  the old snapshot. A command such as `niwa list`, run in the workspace,
  puts it back and says so on stderr; the next refresh then runs
  normally. `niwa sessions` leaves it as it is.
- Local files are copied on every refresh, so keep large data
  elsewhere. niwa's own writes into `.niwa/` (session mappings) wait
  for a refresh in progress, but anything else written into `.niwa/`
  while a refresh is copying, such as a dispatch brief or a hand edit,
  can be lost.

### Provenance marker

`.niwa-snapshot.toml` records the source identity for downstream
consumers (`niwa status`, drift detection, `niwa reset`, the
plaintext-secrets guardrail, the snapshot-corruption integrity
heuristic):

```toml
source_url      = "tsukumogami/niwa:.niwa@main"
host            = "github.com"
owner           = "tsukumogami"
repo            = "niwa"
subpath         = ".niwa"
ref             = "main"
resolved_commit = "9f8e7d6c5b4a3210..."
fetched_at      = 2026-04-23T10:15:00Z
fetch_mechanism = "github-tarball"
```

The marker is human-readable: `cat .niwa/.niwa-snapshot.toml` shows
all fields without specialized tooling. Don't edit it; the next
apply overwrites it.

A marker that is there but can't be used stops a command when the config
holds plaintext secrets, and niwa can't repair the file itself yet. See
[When the marker can't be used](vault-integration.md#when-the-marker-cant-be-used).

### Atomic refresh

`niwa apply` materializes the new snapshot at a sibling staging
path (`<workspace>/.niwa.next/`), then promotes it via a two-rename
swap:

1. Preflight. If `.niwa/` is missing and `.niwa.prev/` exists, an
   earlier swap was interrupted between steps 2 and 3, and
   `.niwa.prev/` is the only copy: it is renamed back to `.niwa/`
   before anything else, so local files in it are carried as usual.
   If `.niwa/` is there without a `workspace.toml` and any
   `.niwa.prev/` is beside it, the refresh stops, changes neither and
   names both. Most commands that look for the workspace's
   configuration there stop too when `.niwa.prev/` has a
   `workspace.toml`. Compare what the two folders hold before moving
   anything, then decide which one to keep.
   Otherwise a stale `.niwa.next/` or `.niwa.prev/` from an
   interrupted run is removed.
2. Rename `.niwa/` → `.niwa.prev/` (only if `.niwa/` exists).
3. Rename `.niwa.next/` → `.niwa/`.
4. fsync the parent directory.
5. RemoveAll `.niwa.prev/`.

There is a short window between steps 2 and 3 where `.niwa/` does
not exist; the PRD's R12 contract accepts this. The
snapshot-consuming code runs after the swap completes.

Every refresh of one config directory holds an exclusive lock on a
sibling file, `<workspace>/.niwa.lock`, from before the preflight to
after step 5. Overlay snapshots and the global config directory get
their own lock beside them the same way (`<overlay dir>.lock`,
`$XDG_CONFIG_HOME/niwa/global.lock`). The lock file is never removed;
its presence only means a refresh, or a save of the root's state, has
run there at some point. These wait on the lock:

- another refresh of the same directory, so two commands never share
  `.niwa.next/` or `.niwa.prev/`;
- writing or deleting a session mapping under `.niwa/sessions/`, so a
  mapping never lands in a `.niwa/` a refresh has already copied, and
  the mapping read `niwa worktree destroy` makes;
- saving the workspace root's state file, `.niwa/instance.json`. The
  save never creates `.niwa/`. One that only records which one-time
  notices were shown waits at most a second and is then skipped, so a
  notice can appear again;
- workspace discovery, in a command such as `niwa list`, before it puts
  `.niwa.prev/` back. Once it holds the lock it looks for `.niwa/`
  again, so it only restores a swap that really died, never one
  another command is in the middle of;
- reading a config file that turns out to be missing beside an
  existing lock. The read waits for the lock and tries once more.

Apart from that notice save, a command waits up to 30 seconds for each
acquisition. If the lock is still held after that it fails with an
error like:

```
timed out after 30s waiting for the config lock <workspace>/.niwa.lock: another niwa command is refreshing <workspace>/.niwa
```

It never goes on without the lock, except that a save of the root's
state does where the lock file isn't there and can't be created, as in
a folder you can't write to. The holder is usually fetching the
config source, so a slow network is the common cause; rerun the
command once the other one finishes. On platforms without `flock`
(Windows) there is no lock and refreshes aren't serialized.

If extraction fails partway, the staging directory is orphaned at
`.niwa.next/`; the previous `.niwa/` is intact. The next apply's
preflight cleanup removes the orphan.

## Drift detection

For GitHub sources, niwa uses a 40-byte
`GET /repos/{owner}/{repo}/commits/{ref}` request with
`Accept: application/vnd.github.sha` to check whether the source
commit oid has changed since the last apply. When the cached
`resolved_commit` matches, niwa skips the tarball download and
extraction entirely — apply incurs only one round-trip plus state
update.

When the SHA endpoint reports a different oid, niwa issues the
tarball request with `If-None-Match: <stored-etag>`. A 304 response
is treated as no-change without re-extracting; a 200 response
streams a fresh tarball through `archive/tar` for selective
extraction.

Default-branch resolution happens on every apply (no init-time
pin). Ref-less slugs (the common case) follow whichever commit the
remote default branch currently points at; `niwa status` shows
`(default branch)` to make the moving-target nature explicit. To
pin, use an explicit `@<sha>`, `@<tag>`, or `@<branch>` in the
slug.

When the network is unreachable, `niwa apply` continues with the
cached snapshot and emits a `warning:` notice naming the source URL,
cached commit oid, and `fetched_at`. CI operators wanting fail-on-
stale behavior should follow the deferred `--strict-refresh` flag
(documented as future work in PRD-workspace-config-sources Out of
Scope).

### Same-run effect

For a workspace in the snapshot model — one whose `.niwa/` carries a
provenance marker — a refreshed snapshot takes effect on the run that pulls
it. `apply`, `create`, `reset`, and the `instance from-hook` path behind
session provisioning, `niwa dispatch`, and `niwa watch` each reconcile the
config from its source and re-read it before it drives materialization. Push
a new `[claude.settings]` posture, plugin, hook, or `[env.vars]` /
`[env.secrets]` key upstream, and the next single command materializes it.
You never need a second run.

Three cases fall outside that guarantee. Check which one you are in before
concluding a value is broken — the symptom is identical to a bad reference.

**A config dir that is still a legacy git working tree** (`.niwa/.git`, no
marker) gets converted to a snapshot on its next command. That one
conversion run materializes from the pre-conversion config, so an upstream
change lands on the run after it. Every run from then on is same-run.
Reconciling ahead of the conversion would cost the one-time notice telling
you local edits in that directory stop persisting, which is worth more than
the single late run.

**A workspace with a registered `source_url` but no marker and no `.git`**
never reconciles — not on the second run, not ever. This is not the same as
having no source: the registry says the workspace tracks a repo, and it
does not. The self-contained single-repo bootstrap produces this shape.
Tracked as issue #215.

**Worktrees** never reconcile, by design. Under the inherit model a worktree
is a derived view of its instance: it copies the environment its instance
already materialized, and worktree-scoped `apply` and `niwa worktree` re-read
the root config themselves to rewrite posture, `[files]`, hooks, and CLAUDE
content — from whatever is on disk, without refreshing it first. Converge the
instance to move a worktree forward.

A true local-only workspace has no source to track and is correctly left
alone.

## Failure modes

| Trigger | Behavior |
|---------|----------|
| Subpath not found in source repo | Apply exits non-zero with a diagnostic naming the subpath, the resolved commit oid, and the source slug. The on-disk snapshot is byte-identical to its pre-apply state. |
| Discovery ambiguous (multiple markers at root) | Apply exits non-zero naming the conflicting files. Remove one of the markers in the source repo. |
| Discovery yields nothing | Apply exits non-zero listing the three accepted markers and pointing at the explicit `:subpath` escape hatch. |
| Network unreachable during refresh | Apply continues with cached snapshot and emits a `warning:` notice. Exit code is 0. |
| Snapshot corruption (missing marker) | Auto-heal on next apply: refetch and atomically replace. Hard error only if the refetch also fails. |
| URL change detected on apply (legacy working tree) | Apply refuses without `--force`, naming both URLs and an inspection command (`cd .niwa && git status`). |
| URL change detected (snapshot already in place) | Apply re-validates that the new source's `[workspace].name` matches the registered name, then atomically replaces the snapshot. |
| Same-URL upgrade (legacy working tree, URL unchanged) | Apply lazy-converts to a snapshot in place with a one-time `note:` notice. No `--force` required. |

## Migration from standalone `dot-niwa`

Brain-repo maintainers who want to consolidate their workspace
config into the brain repo:

1. `git mv` the standalone `dot-niwa` payload into
   `<brain-repo>/.niwa/`. Drop the standalone repo's `README.md`,
   `LICENSE`, `.gitignore` (or fold useful bits into the brain
   repo's existing equivalents). Commit and push.
2. Announce: "the workspace config now lives at
   `org/brain-repo:.niwa` — run `niwa config set global
   org/brain-repo` to switch."
3. Each consumer's switch is independent; the standalone `dot-niwa`
   repo can stay in place for graceful overlap.

Each consumer:

1. Run `niwa config set global org/brain-repo` (or edit
   `~/.config/niwa/config.toml` directly to change the registered
   `source_url`).
2. Run `niwa apply`. On the first run, niwa detects the URL change
   and refuses without `--force`. Inspect `<workspace>/.niwa/` for
   any pending edits worth preserving.
3. Run `niwa apply --force`. niwa atomically replaces the working
   tree with a snapshot from the new source.

The auto-discovered workspace overlay slug also changes during this
migration: `org/dot-niwa-overlay` → `org/.niwa-overlay`. The brain-
repo maintainer must arrange for the overlay repo at the new slug
(rename the existing overlay repo, or publish a new one) before
consumers complete migration; otherwise the overlay clone silently
skips and consumers lose the augmentation without warning. This is
a one-time coordination cost; subsequent applies behave normally.

## CLI reference

| Surface | Purpose |
|---------|---------|
| `niwa init <name> --from <slug>` | Register and clone a new workspace from a source slug. |
| `niwa config set global <slug>` | Set the personal-overlay source. |
| `niwa config set default-dispatch-harness <agent>` | Set which coding agent a niwa-launched session runs as, machine-wide. Writes `[global].default_dispatch_harness` in your own `~/.config/niwa/config.toml`, never inside a snapshot. `niwa config unset default-dispatch-harness` removes it. See [codex-agent.md](codex-agent.md). |
| `niwa apply` | Fetch the latest snapshot and re-materialize. Detects URL changes and refuses without `--force`. |
| `niwa apply --force` | Discard the on-disk `.niwa/` and re-materialize from the registered source. Required after a registered URL change. |
| `niwa status` | Display the resolved source slug, the cached `resolved_commit`, and `(default branch)` annotation when no ref is pinned. |
| `niwa reset` | Re-fetch the snapshot and reconstruct instance state. Reads the provenance marker to recover the source URL. |

## Security model

The snapshot pipeline's primary security surface is the GitHub
tarball + tar extraction path. The defense suite is documented in
[DESIGN-workspace-config-sources.md §Security
Considerations](../designs/current/DESIGN-workspace-config-sources.md#security-considerations);
in summary:

- Positive type allowlist: only regular files and directories are
  written. Symlinks, hard links, devices, FIFOs, and pax extensions
  are skipped at the per-entry switch.
- Wrapper anchoring: the first tar entry establishes the GitHub
  tarball wrapper directory; subsequent entries that don't begin
  with the wrapper prefix are rejected.
- Subpath filter: entries outside the resolved subpath are skipped
  before any byte is written.
- Path containment: the resolved destination path must live under
  the snapshot directory (defends against `..`-style traversal).
- Filename validation: NUL bytes, `..` segments, leading `/`, and
  backslashes are rejected.
- Decompression-bomb cap: 500 MB cumulative across the extraction;
  per-entry `header.Size` is bounded against the remaining budget.
- Failure leaves no partial state at the canonical path: the
  staging directory absorbs all in-flight bytes.

`GH_TOKEN` is read once at `APIClient` construction and attached as
`Authorization: Bearer <token>` on outbound requests. The token
never appears in error messages, log lines, or surfaced API types.

niwa's messages write a repository URL without its login, query and fragment.

### Another GitHub server {#github-api-url}

`NIWA_GITHUB_API_URL` sends niwa's GitHub requests, and the token with them,
to another server's API, such as a GitHub Enterprise one. The commands below
check the value before they build a GitHub client: it has to be an https URL
that names a host, with no user, password, query, fragment, control character,
format character or line separator. Anything else is refused before a request
is sent and before the command writes anything. The refusal names the variable
and what is wrong with it, never the value. Unset, niwa uses
`https://api.github.com`.

- `niwa apply`, `create`, `reset`, `init`, `config set global` and
  `source inspect` stop with that error.
- `niwa dispatch`, `resume`, `workspace make` and `workspace retry` refuse
  with the reason word `github-api-url-invalid`
  ([program-results.md](program-results.md)). `niwa release add` has its own,
  `release-api-url-invalid`.
- `niwa wake run` leaves a wait that needs GitHub unread, as `api-url-invalid`,
  and handles the others as usual ([session-watcher.md](session-watcher.md)).
- The SessionStart hook reports it as it does any other failure to provision,
  and the session still starts.

`niwa watch` isn't covered yet
([#1688](https://github.com/tsukumogami/niwa/issues/1688)). Only a scheduled
pass checks the value ([watch-scheduling.md](watch-scheduling.md)). A
`niwa watch` pass you start by hand, `niwa watch open` and the lookup of the
account a review posts as use whatever the variable holds, and send the token
there. When such a pass goes on to make an instance for a review, it is refused
at that point, with the token already sent.

A command that provisions or updates an instance checks the value even when
nothing in the workspace is on GitHub. These build no GitHub client and don't
check it: applying one worktree, `niwa init` with no source and no `--overlay`,
and resuming a session whose instance is still there. `niwa config set global`
with a source that isn't on GitHub clones it with git and isn't refused either. Nor is `niwa init` from a
`file://` source. From an https or SSH source on another host, `niwa init` still
looks for the workspace's overlay on GitHub, so it is refused unless you pass
`--no-overlay`.

### Leaving a layer out

`niwa init --skip-global` makes a workspace that uses nothing from your personal
config, and `niwa init --no-overlay` one that uses no workspace overlay. niwa
records the choice at the workspace root and copies it into every instance it
makes there, whether `niwa create`, `niwa reset`, `niwa dispatch` or a session's
start hook makes it. An apply goes by the choice in the instance's own state, so
the layer stays out, and with `--no-overlay` no overlay is fetched.

#### Instances made before the choice was recorded

This matters only if you set a workspace up with `--skip-global` or
`--no-overlay` and it still has instances from before niwa copied the choice into
them. The create left the layer out, but `niwa apply` in such an instance reads
it, and clones the overlay if there is one. The instance's files may already hold
values from a layer it was meant to skip.

niwa doesn't change these instances by itself. An instance has the choice when
its `.niwa/instance.json` has `"skip_global": true` or `"no_overlay": true`. To
give it to one that doesn't, rebuild the instance from the workspace root:

```bash
niwa reset <instance>
```

**This deletes the instance's folder and everything in it**, then makes it again
under the same name. Push or copy elsewhere whatever you want to keep first,
files git ignores included: `niwa reset` stops at uncommitted and unpushed work
it finds, but usually not at ignored files. The new instance has the choice, and
none of the layer's values.

`niwa reset` refuses a workspace whose config was made on this machine and has no
remote source. There, run `niwa destroy <instance>` and then `niwa create`, which
deletes just as much. The refusal names `init` instead of `create`, but the
workspace root keeps its config and the choice, so there's nothing to init
again. The new instance can get another name: for one made with
`--name`, pass the same `--name` again.

If a removal keeps the instance because of a key on `optional_secrets`, see
[the removal guide](ephemeral-session-instances.md#secrets-for-the-removal-commands).

### Which workspace a command binds

Commands that find their workspace from the working directory (`niwa
apply`, `niwa create` with no name, `niwa dispatch`, `niwa status` and
the rest) bind the workspace root's snapshot. Inside an instance they
pass over every directory within it, so a checkout of the configuration
repository there (a group clone, a `.niwa/worktrees` checkout, or any
directory below one) is never taken as the workspace, even though its
source carries a `.niwa/workspace.toml`. A `.niwa/instance.json` or
`.niwa/worktrees` directory such a checkout carries is ignored the same
way: the instance and its worktrees are the instance's own. The
instance is the outermost directory directly under a workspace root
that holds `.niwa/instance.json`. Outside every instance nothing
changes, and a standalone clone of the configuration repository is
still its own workspace.

These commands read the working directory as it's spelled, while the
gate resolves symlinks first. A directory that reaches an instance
through a link from somewhere other than that instance's own root (a
link to an instance placed under another directory, or one from the
root into a directory inside an instance) is refused with a message
naming the instance; run the command from the instance's real path. A
workspace root or an instance reached through a link to the real one
works as before, and so does a link inside an instance that points out
of every instance.

Configuration changes take effect through the workspace's source and
the next `niwa apply`.

A source given as a local path (or a `file://` URL) is cloned at its
checked-out `HEAD` on each refresh, so whatever is committed there is
what applies. Pointing a workspace at a local path is the person's
choice of source, and niwa reads it as it would any remote.

## .env.example failure policy {#env-example-failure-policy}

When `niwa apply` materializes a repo, a pre-pass scans that repo's
`.env.example` for keys that look like real secrets (a vendor-token
prefix, or a value with high entropy) but aren't declared in your
workspace config. Each such detection produces a warning by default
and apply continues. You can promote specific detections to hard
failures that abort apply, and you can do it at the granularity that
fits — a whole category, a single repo, or one named variable.

### The `[env_example_policy]` block

The policy lives in an `[env_example_policy]` table with two category
keys, each accepting `"warn"` or `"fail"`:

```toml
[env_example_policy]
vendor_token = "fail"   # warn | fail
entropy = "warn"        # warn | fail
```

- `vendor_token` covers values that match a known vendor-token prefix.
- `entropy` covers values that cross the entropy threshold.

A key you leave out is unset — it inherits from the next-broader
level rather than defaulting to anything on its own.

At project scope (the workspace top level and per-repo positions) you
can also set per-variable actions in an `[env_example_policy.vars]`
sub-table, keyed by the exact variable name:

```toml
[env_example_policy.vars]
STRIPE_EXAMPLE_KEY = "warn"
ACME_API_TOKEN = "fail"
```

The `vars` sub-table is project-scope only. A personal/global config
carries category keys only; a `vars` entry there has no effect.

### The three levels

The block can be set at three levels, broadest to most specific:

| Level | Where | Scope | Supports `vars` |
|-------|-------|-------|-----------------|
| User | Personal/global niwa config — `[global]` or `[workspaces.<name>]` in `~/.config/niwa/config.toml` (or your global config repo's `niwa.toml`) | All workspaces (or one named workspace) | No |
| Project | `[env_example_policy]` at the workspace config top level | The whole workspace | Yes |
| Per-repo | `[repos.<name>.env_example_policy]` in the workspace config | One repo | Yes |

### Precedence

For each undeclared probable-secret key, niwa resolves one effective
action by walking from most specific to broadest and taking the first
match:

1. Operator per-variable entry — per-repo `vars`, then workspace `vars`.
2. The key's inline annotation (see below).
3. Per-category policy — per-repo, then workspace, then user.
4. Default: `warn`.

So a per-variable entry beats a project setting, which beats a user
setting. Any level you leave unset inherits the broader one, and when
nothing is configured anywhere the action is `warn` — detections warn
and don't block apply unless a `fail` policy applies.

### Inline annotations in `.env.example`

A repo can annotate a single line in its own `.env.example` with a
trailing comment to set that key's action:

```bash
STRIPE_EXAMPLE_KEY=sk_test_xxxxxxxx # niwa: warn
ACME_API_TOKEN=replace-me           # niwa: fail
```

The marker syntax is `# niwa: warn` or `# niwa: fail`. It's extracted
independently of value quoting, so it works on unquoted, single-quoted,
and double-quoted values; a `# niwa:` sequence inside a quoted value is
not treated as a marker. An unknown marker is ignored with a warning
naming the key.

Because an inline annotation sits at step 2 of the cascade, an
operator's per-variable config entry (step 1) overrides it. That's the
operator's recourse: if a repo's inline `# niwa: warn` lowers a key
you've set to `fail` at the category level, add an
`[env_example_policy.vars]` entry for that key to take it back. When an
inline annotation does lower a configured `fail` to `warn`, niwa emits
a distinct warning so the downgrade is visible in apply output.

### Per-run override and disabling the scan

`niwa apply --allow-plaintext-secrets` downgrades every resolved
`fail` to `warn` for that one run, across all repos, emitting a per-key
audit line for each downgrade. Use it to push through a run without
editing config; it doesn't change anything persisted.

The separate `read_env_example = false` toggle (settable at the
workspace and per-repo levels) is unchanged: it turns the whole scan
off for that scope, so no detection — and no policy — runs at all. The
failure policy applies only when the scan is on.

## Secret-output targets {#env-output}

By default niwa expands each repo's resolved secrets into a single
`.local.env` file in dotenv (`KEY=value`) form. The `env_output` setting
makes that destination configurable per repo so each repo gets the file
its stack actually reads.

### The `env_output` setting

`env_output` declares one or more output targets. It accepts three forms:

```toml
# a single target (format inferred from the extension)
env_output = ".env.local"

# a list of targets, each inferred
env_output = [".env.local", "secrets.json"]

# a list of tables when a target needs an explicit format
env_output = [{ path = "secrets", format = "shell" }, { path = ".env" }]
```

A single array MUST NOT mix bare strings and tables; use a list of tables
when any element needs an explicit `format`. Every declared target
receives the repo's full resolved secret set.

### Formats and extension inference

Three formats are supported: `dotenv` (`KEY=value`, the default),
`json` (a flat object), and `shell` (`export KEY='value'`). The format is
inferred from the target's extension unless an explicit `format` is given:

| Extension | Format |
|-----------|--------|
| `.json` | json |
| `.sh` | shell |
| `.env`, `.local.env`, `.env.local`, anything else, or no extension | dotenv |

An explicit `format` always wins over inference.

### The three levels and precedence

| Level | Where it's set | Applies to |
|-------|----------------|------------|
| User | `env_output` in the personal/global override | All workspaces |
| Project | `env_output` at the workspace config top level | The whole workspace |
| Per-repo | `env_output` under `[repos.<name>]` | One repo |

Resolution is most-specific-wins at the list level: a non-empty per-repo
`env_output` replaces the workspace one, which replaces the user one. An
unset level inherits the broader one. When nothing is set anywhere, the
default is a single `.local.env` dotenv target — so a repo that declares
no `env_output` keeps today's behavior byte-for-byte.

When the personal override's `niwa.toml` is there but can't be read or parsed,
`niwa apply` stops. Setting up a worktree goes on without the user level and
prints a warning. A worktree has no user level either when its instance's state
holds the `--skip-global` choice, or can't be read. For what that means for the
worktree's env files, see
[When your personal config can't be used](worktree.md#when-your-personal-config-cant-be-used).

### Git invisibility

Whatever name you choose — including git-tracked-by-default names like
`.env` — niwa records the target in the repo's git exclude coverage
before writing it, so a resolved secret never becomes committable and you
never edit the repo's committed `.gitignore`. A custom-named target in a
directory niwa cannot confirm is a git repository is refused (fail-closed)
rather than written unprotected. Target paths are validated: an absolute
path, a path escaping the repo, or one escaping via a symlinked parent is
rejected.

niwa only adds to its block in `.git/info/exclude`, which a clone shares with
its worktrees, and never takes a name out again. So a name niwa once used stays
ignored there. `git status` doesn't show a file of your own that you later give
that name, and `niwa worktree destroy` removes it with the worktree without
asking. To have git show such files again, delete the name's line from
`.git/info/exclude`; the next `niwa apply` puts back the names it still needs.

## Source layouts (rank-1, rank-2, rank-3) {#source-layouts}

niwa probes each remote source for one of two recognized layouts.
The first marker found at the source root resolves rank; ambiguity
(both markers present) and absence (neither marker present) are
both errors.

### Single-repo workspace {#single-repo-workspace}

Story 1: you want to drive your day-to-day repository as a niwa
workspace without standing up a separate `dot-niwa` repository.
Drop `.niwa/workspace.toml` (plus any niwa-managed components like
`CLAUDE.md`, `hooks/`, `mcp/`) into the repo and point `niwa init`
at it:

```bash
niwa init --from owner/repo
```

niwa probes the source, finds the rank-1 marker at the source
root, and materializes only the `.niwa/` subtree into the
workspace's snapshot directory. The rest of the repo (your
application code, README, src/, etc.) is never fetched — the
selective extraction means even a multi-gigabyte general-purpose
repo costs the same to clone as a tiny `dot-niwa` repo.

On-disk shape at the source repo:

```
owner/repo/
├── .niwa/
│   ├── workspace.toml
│   ├── CLAUDE.md
│   ├── hooks/
│   │   └── post-apply.sh
│   └── mcp/
│       └── filesystem.json
├── src/                  # not fetched
├── tests/                # not fetched
└── README.md             # not fetched
```

The auto-discovered personal overlay (PRD R10) follows the slug
naming convention `<owner>/<repo>-overlay` regardless of where the
team config lived in the source. For a workspace seeded from
`dangazineu/foo`, niwa probes for `dangazineu/foo-overlay`.

### Brain repo {#brain-repo}

Story 2: you maintain a "brain" repository like `acme/vision` that
holds the org's product strategy alongside a niwa workspace. The
brain repo is also the workspace's source — niwa's `discoverAllRepos`
pass treats `acme/vision` as both the config source AND a repo that
the workspace's `Classify` step pulls into the local checkout for
day-to-day editing. The cross-reference in PR #138 covers the
discovery refactor.

The overlay slug for a brain repo follows the same R10 rule:
`acme/vision` derives `acme/vision-overlay`, NOT `acme/.niwa-overlay`.

### Overlay slug rule {#overlay-slug-rule}

PRD R10 makes the overlay slug derivation unconditional: for any
team config source with `Owner=<owner>` and `Repo=<repo-name>`, the
auto-discovered overlay is `<owner>/<repo-name>-overlay`. The
team config's subpath has no effect on the overlay's repo-name.

Worked examples:

```
dangazineu/dot-niwa            → dangazineu/dot-niwa-overlay
acme/vision                    → acme/vision-overlay
acme/brain (with subpath .niwa) → acme/brain-overlay
github.com/foo/bar             → foo/bar-overlay
```

This is a deliberate change from the previous behavior, which
derived the overlay's repo-name from the team config's subpath
(e.g., `acme/brain:.niwa` → `acme/.niwa-overlay`). Workspaces that
relied on the old derivation see a one-time URL-change gate the
next time they apply; the rename to the new convention is the
remediation.

An overlay can also declare `[mcp.servers]` entries, resolved against
its own vault providers, and set `[claude] trust_instances`. See
[instance trust](instance-trust.md) for how both merge with the base
config and what trust lets Claude Code do.

### Rank-2 deprecation {#rank-2-deprecation}

The rank 2 layout — `workspace.toml` at the source repo root with
no `.niwa/` subdirectory — is deprecated but still accepted for
backwards compatibility. niwa emits a one-time `note:` (PRD R14)
the first time a workspace's team config or overlay resolves to
rank 2:

```
note: source acme/dot-niwa uses the deprecated rank-2 layout
(workspace.toml at repo root). Run /niwa:migrate-config to migrate
the source to the rank-1 layout (.niwa/workspace.toml).
```

The notice is recorded into `InstanceState.DisclosedNotices`, so
subsequent applies on the same workspace stay silent.

The `/niwa:migrate-config` skill (auto-installed; see
[niwa plugin install](#niwa-plugin-install) below) walks the user
through two migration paths (PRD R23):

1. **In-place restructure**: the source-repo maintainer adds
   `.niwa/`, moves `workspace.toml` into it, and pushes. The
   workspace user runs `niwa apply --force <workspace>` to
   re-discover.
2. **Slug swap**: the workspace user points the registry at a
   different repo that already carries the rank-1 layout. niwa
   rewrites `source_url` in `~/.config/niwa/config.toml`; the user
   runs `niwa apply --force <workspace>`.

The hard removal of rank-2 acceptance is deferred to a future
release — until then, rank-2 workspaces continue to work but
disclose the deprecation once each.

### Rank-3 removal {#rank-3-removal}

A previous niwa iteration recognized a third **workspace config**
layout: a `niwa.toml` file at the source repo root acting as a
workspace config (rank 3, with an explicit `[workspace] content_dir`
declaration to mark where workspace content lived inside the repo).
That layout has been removed. niwa never probes for `niwa.toml` as
a workspace-config marker; sources that ship only `niwa.toml` in
this shape resolve as no-marker (PRD R4) and fail with a clear
error.

Existing workspaces seeded from rank-3 sources need their source
repos migrated to either rank 1 (`.niwa/workspace.toml`) or rank 2
(`workspace.toml` at root). The /niwa:migrate-config skill does
NOT handle rank-3 → rank-1 transitions automatically — the rank-3
schema diverged enough from the current `workspace.toml` shape
that manual review is required.

> **Note**: rank-3 removal applies only to the **per-workspace
> source** layout. It does NOT affect the **personal global config
> overlay** — the `niwa.toml`-shaped repository a user registers
> via `niwa config set global` (or `[global_config]` in
> `~/.config/niwa/config.toml`) that applies across all niwa
> workspaces on the machine. The personal global config overlay
> keeps its existing file convention (`niwa.toml` at repo root with
> `[global]` and `[global.vault.*]` sections); niwa clones the
> entire repo verbatim and reads the file. The rank-1/rank-2
> discovery model documented above is for **workspace** sources only.

## niwa plugin install {#niwa-plugin-install}

When niwa detects a rank-2 source (team config OR overlay), it
auto-installs an embedded Claude Code plugin to make the
`/niwa:migrate-config` skill available the next time the user
invokes Claude Code. The plugin lives at
`~/.claude/plugins/marketplaces/niwa/` and is fully self-contained
in the niwa binary via `//go:embed` — no network fetch happens at
install time (PRD R17).

The install is silent in the success path: niwa emits a single
disclosure note alongside the rank-2 deprecation notice (PRD R18),
records the install in `InstanceState.DisclosedNotices`, and
suppresses the note on subsequent applies. Idempotent re-runs that
find an up-to-date plugin on disk return `(UpToDate, nil)` without
mutating the filesystem.

### Opting out

Two opt-out paths (PRD R19) are honored:

- **Persistent**: set `auto_install_plugins = false` in
  `~/.config/niwa/config.toml`'s `[global]` section. The flag
  applies to every `niwa init` and `niwa apply` invocation.
- **Per-invocation**: pass `--no-install-plugins` to
  `niwa init` or `niwa apply`. Overrides the persistent setting
  for the current command only.

Either opt-out causes niwa to emit a skip-notice with the manual
install command:

```
note: niwa Claude Code plugin install skipped. To install manually,
run: niwa plugins install
```

### Failure handling

A user-environment failure (read-only `$HOME`, permission denied,
mid-rename filesystem error) is treated the same as an opt-out
(PRD R20): niwa emits the skip-notice with the manual install
command and continues — `niwa apply` does not exit non-zero
because the plugin install couldn't run. The `<install-path>.next/`
staging directory is cleaned up so the next apply can retry.

## Remote control on dispatch {#remote-control-on-dispatch}

`niwa dispatch` launches a background Claude Code worker you monitor later from
Agent View, claude.ai, or mobile. Claude Code Remote -- the bridge that makes a
session steerable from those places -- is off unless turned on, and a dispatched
worker starts headless, so you cannot enable it after the fact.

Set `remote_control_on_dispatch = true` in your host config's `[global]` section
(`~/.config/niwa/config.toml`) to make every `niwa dispatch` worker start with
Claude Code Remote on:

```toml
[global]
remote_control_on_dispatch = true
```

- **Scoped to `niwa dispatch` only.** Interactive sessions, ephemeral
  SessionStart-hook sessions, and `niwa apply` instances are unaffected. When the
  key is unset, dispatch behaves exactly as before.
- **Overridable downstream.** A `remoteControlAtStartup` value under a workspace's
  `[claude.settings]` (or an instance's `[instance.claude.settings]`) wins over the
  host default. Because `[claude.settings]` values are strings, write it quoted:
  `remoteControlAtStartup = "false"`.
- **Eligibility.** Claude Code Remote also requires a first-party claude.ai login
  (not an API key) with the right scopes and an account/org where the bridge rollout
  is enabled. If `ANTHROPIC_API_KEY` is set, niwa prints a one-line reason and still
  launches the worker without remote-control.

See `docs/guides/remote-control-on-dispatch.md` for the full walkthrough.

## Commit and PR attribution {#claude-attribution}

Claude Code asks its sessions to end commit messages and pull request
descriptions with attribution lines. A workspace that doesn't want them sets
`attribution = "false"` under `[claude.settings]`:

```toml
[claude.settings]
attribution = "false"
```

niwa writes it into every settings file it materializes as
`"attribution": {"commit": "", "pr": "", "sessionUrl": false}`, the object form.
Recent Claude Code also accepts a bare `false`, but older versions reject that
and then ignore the whole settings file. `"true"` is Claude Code's default and
writes nothing. Any other value fails the apply.

## Claude marketplaces {#claude-marketplaces}

The `[claude]` block's `marketplaces` setting lists the Claude Code
plugin marketplaces niwa registers for the workspace. niwa writes them
into Claude's `known_marketplaces` / `extraKnownMarketplaces` so the
plugins in `plugins = [...]` resolve.

### Two authoring forms

The legacy string-list form still works unchanged:

```toml
[claude]
marketplaces = ["tsukumogami/shirabe", "repo:tools/.claude-plugin/marketplace.json"]
plugins = ["shirabe@shirabe"]
```

The table form adds per-marketplace options:

```toml
[claude]
plugins = ["shirabe@shirabe"]

[[claude.marketplaces]]
source = "tsukumogami/shirabe"
# auto_update omitted -> false; track omitted -> latest release (github)

[[claude.marketplaces]]
source = "repo:tools/.claude-plugin/marketplace.json"
auto_update = true
```

A bare string is equivalent to a table with that `source` and the
defaults below.

### `auto_update` (default: `false`)

Whether Claude Code auto-updates the marketplace. **The default is now
`false`** — previously niwa force-enabled auto-update on every
marketplace, which churned cached plugin versions and was a contributing
cause of dangling install records. Set `auto_update = true` per
marketplace to opt back in. This matches Claude Code's own safer default
for third-party marketplaces.

### `track` (default: `release` for github sources, the default branch for `repo:` sources)

Which version of a github-sourced marketplace to track:

- `release` (default) — niwa resolves the marketplace's latest stable
  (non-prerelease) release tag.
- `main` — track the default branch (the prior behavior).
- an explicit ref/tag — pin to that ref.

A `repo:` source reads `track` differently. niwa registers it from its own
copy of the repo at the workspace root, and `track` picks the commit that
copy checks out: unset means the remote's default branch, and any other
value is a branch, tag or commit, so `main` means the branch named `main`.
`release` is a config error for a `repo:` source. See
`docs/guides/repo-marketplaces.md`.

niwa writes the resolved ref into the instance's `.claude/settings.json`,
and the plugin pre-install on `niwa create` and `niwa apply` registers
the marketplace at that ref (`claude plugin marketplace add
<repo>#<ref> --scope local`) before installing the declared plugins. Each
instance keeps the version it was pinned to. A later `niwa apply` moves
that instance, and only that instance, to the ref it resolves then.

When the ref is a tag and files on disk show that the instance already has
every plugin it enables from that marketplace installed there, niwa runs none
of the marketplace's `claude plugin` commands. Anything missing, different or
unreadable runs them. The check reads Claude Code's own records and its clone
of the marketplace. The whole machine shares that clone, so an instance also
runs the commands when another one has moved the clone to a different ref.
niwa also runs them every time for a marketplace with an enabled plugin that
declares dependencies, has no `version` in its `plugin.json`, or comes from
another repository or a package.

The check proves that every file of the plugin's release is there at its
released size, in the clone and in the installed copy. It doesn't prove that
nothing else changed. For example, it doesn't notice a file edited without
changing its size, a different executable bit, an added file, an edit to the
clone's `marketplace.json` that leaves it valid, or a tag that moved on the
remote after the install. While the check passes, niwa also doesn't report a
conflicting declaration added to your `~/.claude/settings.json` after the
install (see below).

> **When the pin doesn't apply.** Claude Code keeps one registration per
> marketplace name for the whole machine. It refuses to add a source that
> differs from a declaration of the same name in the user's
> `~/.claude/settings.json`. Earlier niwa versions wrote exactly such a
> declaration (without a ref) on every pre-install. On a machine that
> has one, the pinned registration is refused and the plugins install
> from the source already declared, usually the default branch. niwa
> reports this at error level in the summary after the apply, naming the
> marketplace, the pin it couldn't apply and the declaration that
> blocks it. The apply itself still succeeds. niwa never writes to the
> user's settings and leaves that declaration alone, because every
> project on the machine shares it. The pin applies on the next
> `niwa apply` once the declaration no longer exists.

### Automatic record healing

On every `niwa create` and `niwa apply`, niwa removes *dangling* Claude
plugin install records — records whose installed plugin directory or
project path no longer exists — and reports how many it removed. This
repairs registries that accumulated stale records over time (a frequent
cause of skills intermittently failing to register) with no separate
command. The heal only removes records whose referenced paths are gone;
it never touches records for live workspaces, backs up the registry
before the first change, and never fails create/apply on a registry
error.
