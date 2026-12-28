# Vault Integration

A walkthrough for teams adopting vault-backed secrets in niwa workspaces.
The vault feature keeps team configs publishable without leaking secrets
and lets each developer layer their own per-project credentials on top.

## What you get

- **Publishable team configs.** Move `org/dot-niwa` from private to
  public without any secret value reaching git history. The guardrail
  blocks `niwa apply` when a public-GitHub remote still has plaintext
  in `[env.secrets]`.
- **Per-project personal scoping.** A developer with separate GitHub
  PATs for `tsukumogami` and `codespar` binds each one in their
  personal overlay and niwa picks the right credential automatically.
- **Infisical as the v1 backend.** `infisical login` gets a new team
  member from zero to a successful `niwa apply` in under two minutes.
  The provider interface is pluggable; sops + age is deferred to v1.1.
- **Safety invariants enforced at the type system.** Secrets are
  opaque `secret.Value`s that redact under every standard Go
  formatter. Materialized files write `0o600` unconditionally.
  Provider stderr is scrubbed before it reaches any error chain.

## Quick start (Infisical)

Target: from `infisical login` to a successful `niwa apply` in under
two minutes.

### 1. Install the Infisical CLI

Follow the vendor instructions at
[infisical.com/docs/cli/overview](https://infisical.com/docs/cli/overview).
Verify with `infisical --version`.

### 2. Log in

```bash
infisical login
```

A browser opens for OAuth. Your session token is cached by the
Infisical CLI; niwa never sees it and never writes it anywhere.

### 3. Declare the provider in `workspace.toml`

Add a top-level `[vault.provider]` block:

```toml
[vault.provider]
kind    = "infisical"
project = "<your-infisical-project-id>"
```

### 4. Reference secrets with `vault://`

```toml
[env.secrets]
ANTHROPIC_API_KEY = "vault://ANTHROPIC_API_KEY"
```

The URI points at a key inside the Infisical project declared above.

### 5. Apply

```bash
niwa apply
```

niwa resolves `vault://ANTHROPIC_API_KEY` against the Infisical CLI,
materializes the `.local.env` file at mode `0o600`, and records the
output in the repo's git exclude coverage so it stays invisible to git
status. When a team secret rotates upstream between two applies, the
second apply re-resolves and prints `rotated <path>` to stderr for every
materialized file whose vault-backed sources changed.

The output file name and format are configurable per repo via
`env_output` (for example `.env.local`, `secrets.json`, or a sourceable
`.sh`); see the
[secret-output targets](workspace-config-sources.md#env-output) section.
The default is `.local.env` in dotenv form.

If your current directory is not a git repository (or is a git repo
with no remotes configured), the public-repo guardrail can't
enumerate remotes and silently skips with a warning. See
[§Public-repo guardrail](#public-repo-guardrail) for what the
guardrail actually checks.

## Schema anatomy

### Anonymous singular vs named multiple

A config file declares its providers one of two ways. Mixing both in
the same file is a parse error.

**Anonymous** — one provider, no name:

```toml
[vault.provider]
kind    = "infisical"
project = "tsukumogami"
```

URIs in this file take the form `vault://<key>`.

**Named** — one or more providers, each with a key under `[vault.providers.*]`:

```toml
[vault.providers.prod]
kind    = "infisical"
project = "prod-secrets"

[vault.providers.sandbox]
kind    = "infisical"
project = "sandbox-secrets"
```

URIs in this file take the form `vault://<name>/<key>`, where `<name>`
must match a declared provider in the same file. Cross-file provider
names never resolve — team configs can't reference `vault://personal/...`
and personal overlays can't reference `vault://team/...`.

### `[env.vars]` vs `[env.secrets]`

Non-sensitive values live in `[env.vars]`:

```toml
[env.vars]
LOG_LEVEL   = "info"
DEFAULT_ORG = "tsukumogami"
```

Sensitive values live in `[env.secrets]`:

```toml
[env.secrets]
ANTHROPIC_API_KEY = "vault://ANTHROPIC_API_KEY"
```

The split matters because the public-repo guardrail walks
`*.secrets` only. A plaintext literal in `[env.secrets]` blocks
apply on a public remote; the same literal in `[env.vars]` does
not. Putting a secret in `[env.vars]` by mistake is exactly what
the split exists to prevent — use `[env.secrets]` whenever a value
is sensitive.

Values that resolve from `[env.secrets]` are wrapped in the opaque
`secret.Value` type. Every formatter (`%s`, `%v`, `%+v`, `%q`) emits
`***` and `MarshalJSON` emits `"***"`. Values from `[env.vars]` are
plain strings.

The same split applies under `[claude.env]`:
`[claude.env.vars]` and `[claude.env.secrets]`.

### Requirement sub-tables

Each of `[env.vars]`, `[env.secrets]`, `[claude.env.vars]`,
`[claude.env.secrets]` accepts three optional sub-tables. Values are
human-readable descriptions, not env values. niwa surfaces the
description in the diagnostic when a key is missing.

```toml
[env.secrets.required]
GITHUB_TOKEN = "GitHub PAT with repo:read scope"

[env.secrets.recommended]
SENTRY_DSN = "Sentry error reporting"

[env.vars.optional]
DEBUG_WEBHOOK_URL = "Personal debug webhook"
```

| Sub-table | Behavior on miss |
|-----------|------------------|
| `*.required` | Hard error only when a configured provider is reachable and does not hold the key. Otherwise the key is reported and omitted, and apply continues. |
| `*.recommended` | Stderr warning per missing key; apply continues. |
| `*.optional` | Reported alongside other unresolved keys; apply continues. |

A required key is fatal when a provider that could have supplied it was
reachable and simply did not hold it — a real fault with a known owner. When no
provider is configured, or a configured one could not be reached, the key is
omitted from the generated environment files, recorded there, listed in the run
report, and apply exits 0. Set `strict_secrets = true` under `[workspace]`, or
pass `--strict-secrets`, to make any shortfall fatal again.

`--allow-missing-secrets` is a deprecated no-op. It is still accepted
so existing scripts and CI invocations keep working, and using it
prints a deprecation notice on stderr. Passing it alongside
`--strict-secrets` is rejected, since the two ask for opposite things.

### `[workspace].vault_scope`

Single-source workspaces scope the personal overlay automatically:
the source org IS the scope. Multi-source workspaces need an
explicit setting so niwa knows which `[workspaces.<scope>]` block
in the personal overlay applies:

```toml
[workspace]
name        = "my-monorepo"
vault_scope = "tsukumogami"
```

Apply fails on a multi-source workspace that has a personal overlay
registered and no `vault_scope`. The error names the declared source
orgs so the remediation is obvious (pick one, or pick a string that
targets the default `[global]` block).

### `[vault].team_only`

Keys a team does not want shadowed by personal overlays — for
example, a telemetry endpoint that rolls up to a team dashboard:

```toml
[vault]
team_only = ["TELEMETRY_ENDPOINT", "SHARED_METRICS_KEY"]
```

A personal overlay that tries to shadow a `team_only` key fails
with a distinct error. Personal-wins (see below) does not apply
to the allow-list.

## Binding multiple agents' keys (OpenAI Codex)

The secret table is agent-neutral: it is keyed by environment-variable
name, so binding a second agent's credential is just another row. A
workspace prepared for OpenAI Codex (`[workspace].default_agent =
"codex"`) binds `OPENAI_API_KEY` exactly the way a Claude workspace
binds `ANTHROPIC_API_KEY`, and the two coexist:

```toml
[claude.env.secrets]
ANTHROPIC_API_KEY = "vault://team/ANTHROPIC_API_KEY"
OPENAI_API_KEY    = "vault://team/OPENAI_API_KEY"
```

Binding one key does not disturb the other, and Codex and Claude keep
separate homes on the host (`~/.codex` and `~/.claude`) with separate
credentials, so both agents can run on the same machine without
collision. No mechanism change is needed to bind a Codex key — the
existing vault resolution handles any env-var-named secret.

**Launch-slice boundary.** When `default_agent = "codex"`, niwa
materializes its context as `AGENTS.md` at the workspace-owned levels
(the workspace root and each group directory). Repository- and
worktree-level Codex context, and inlining the `@import`-composed
companion layers (overlay/global content) into `AGENTS.md`, are not
delivered in this slice — a Codex session launched at the instance root
reads the root `AGENTS.md` directly. See
[DESIGN-interactive-codex-session](../designs/current/DESIGN-interactive-codex-session.md)
for the scope rationale.

## Personal overlay flow

The personal overlay is a separate config repo (named via
`niwa config set global <org/repo>`) that layers on top of the team
config. Personal values win when they shadow a team key, except for
`team_only` keys.

### Example: different PATs per source org

**Team config** — `tsukumogami/dot-niwa/.niwa/workspace.toml`:

```toml
[env.secrets.required]
GITHUB_TOKEN = "GitHub PAT with repo:read scope"
```

**Personal overlay** — `dangazineu/dot-niwa/niwa.toml`:

```toml
[global.vault.provider]
kind    = "infisical"
project = "dangazineu-personal"

[workspaces.tsukumogami.env.secrets]
GITHUB_TOKEN = "vault://tsukumogami/github-pat"

[workspaces.codespar.env.secrets]
GITHUB_TOKEN = "vault://codespar/github-pat"
```

When `niwa apply` runs in a `tsukumogami` workspace, it picks
`vault://tsukumogami/github-pat` from the personal overlay's
Infisical project. In a `codespar` workspace, it picks
`vault://codespar/github-pat`. Same binary, same command, different
credential resolved per project.

### Conflict resolution

| Situation | Winner |
|-----------|--------|
| Both layers set the same `[env.vars]` key | Personal |
| Both layers set the same `[env.secrets]` key | Personal |
| Personal tries to shadow a `team_only` key | Error |
| Personal declares a provider name the team already uses | Error (R12) |

Each shadow is visible in three places: a stderr diagnostic during
`niwa apply`, the `niwa status` summary line, and the
`--audit-secrets` SHADOWED column. Diagnostics name the key and the
overlay layer; they never print the shadowing or shadowed value.

### Host-local overrides

The personal overlay applies on every machine you use. When one machine
needs a single key different, set or clear just that key in that
machine's niwa config, `~/.config/niwa/config.toml`, instead of editing
the overlay repo:

```toml
# ~/.config/niwa/config.toml on the one host that differs

[claude.env]
unset = ["KOTO_SESSION_BACKEND"]   # this host's sessions don't get the key

[claude.env.vars]
OTHER_SWITCH = "off"               # this host's sessions get this value

[env]
unset = ["SOME_KEY"]               # dropped from repo env files

[env.vars]
SOME_TOKEN = "host-value"          # repo env files get this value
```

`[env]` acts on the resolved env pipeline: what each repo's `.local.env`
(or `env_output` targets) receives, and what any `promote` list reads.
`[claude.env]` acts on the session env niwa writes into each
`settings.local.json`, after promotion and the inline tables. Clearing a
key with `unset` drops it; setting it to `""` writes an empty value,
which isn't the same thing. To keep a promoted key out of sessions but
leave it in repo env files, clear it under `[claude.env]`; clear it
under `[env]` to drop it from both.

Everything the overlay sets that the host doesn't name still applies:
its other variables, secrets and files. Host values are literal; a
`vault://` reference there isn't resolved, so apply refuses one, and it
also refuses a key that is both set and listed in `unset` in the same
table.

The full precedence for an env key, lowest to highest:

1. Team config (`workspace.toml`)
2. Workspace overlay
3. Personal overlay (`[global]`, then `[workspaces.<name>]`)
4. Host-local tables in `~/.config/niwa/config.toml`

The personal overlay merges at the workspace level, so a team per-repo
table (`[repos.<name>.env]`, `[repos.<name>.claude.env]`) still wins over
it for that one repo. The host-local layer wins over both.

The host-local layer is applied at materialization, so it is the last
word for every source of a key, including env files and a repo's
discovered `.env`, not just the config tables above it. It applies to
every instance on that machine at its next `niwa apply` in the
instance, a `niwa apply --cascade` at the workspace root, or a `niwa
create`; an instance that's already running keeps its current env until
then. Worktrees created afterwards inherit the instance's env files and
apply the `[claude.env]` table themselves.

If niwa can't load `config.toml`, an apply and a worktree's set-up both go on
without the layer and print a warning that starts with
`host-local env layer not applied:`. See
[When your machine config can't be loaded](worktree.md#when-your-machine-config-cant-be-loaded).

Apply prints one line per host key naming the layer it won over, for
example `host-local claude.env unset "KOTO_SESSION_BACKEND" wins over
the personal overlay`. Like the shadow diagnostics, these lines never
print a value.

### Why there's no "replace the whole team provider" path

File-local provider scoping (design D-9) rules out a single-line
personal-overlay knob that redirects all team vault refs to a
user-supplied provider. Two reasons. First, cross-file provider
name references couple the team config to the user's vault layout.
Second, a bulk-swap would open a supply-chain surface where a
compromised personal overlay silently redirects every team secret.
Per-key shadowing (the pattern above) is slightly more verbose but
each override is individually visible in the shadow diagnostics.

## Multi-org setup

### When you need this

The Infisical CLI session can only be logged into one organization at a
time. If all your vault providers point at projects in the same org,
`infisical login` is enough and you can skip this section entirely.

You need multi-org auth when your workspace references Infisical
projects across different organizations. Common scenarios:

- A team org for shared secrets plus a personal org for your own PATs.
- Two team orgs (different products or companies) plus a personal org.
- Any mix where a single `niwa apply` needs to reach more than one org.

### How it works

niwa reads an optional credential file at
`~/.config/niwa/provider-auth.toml` (must be `0o600`). For each vault
provider declared in your workspace or personal overlay, niwa checks
whether the credential file has a matching entry (same `kind` and
`project`). When it finds one, niwa authenticates via Infisical's
machine-identity API (a single HTTPS POST) and passes the resulting
short-lived token to the CLI with `--token`. Providers without a
matching entry fall back to the CLI's stored session, which is the
single-org default.

The pattern: log into whichever org you use most often with
`infisical login`. Create credential entries only for the other org(s).
You never need an entry for the org you're already logged into.

### Walkthrough: two-org setup

Suppose your team config references an Infisical project in the
Tsukumogami org, and your personal overlay references a project in your
own org. You log into Tsukumogami via `infisical login` (the org you
use most). The personal org needs a credential entry.

#### 1. Create a machine identity in Infisical

Open the Infisical dashboard for your personal org. Go to
**Organization Settings > Machine Identities** and create a new
identity. Give it read access to the project your personal overlay
references.

#### 2. Add universal auth to the identity

On the identity's detail page, enable **Universal Auth**. This gives
you a `client_id`.

#### 3. Create a client secret

Under the universal auth section, generate a new client secret. Copy
both the `client_id` and `client_secret` — you won't see the secret
again.

#### 4. Create the credential file

```bash
touch ~/.config/niwa/provider-auth.toml
chmod 0600 ~/.config/niwa/provider-auth.toml
```

niwa refuses to read this file if permissions aren't exactly `0o600`.

#### 5. Add the provider entry

Edit `~/.config/niwa/provider-auth.toml`:

```toml
[[providers]]
kind          = "infisical"
project       = "ffffffff-gggg-hhhh-iiii-jjjjjjjjjjjj"   # your personal project ID
client_id     = "11111111-2222-3333-4444-555555555555"
client_secret = "abcdef01..."
```

The `project` value must match the project ID in your workspace or
personal overlay's `[vault.provider]` block. You can find it in the
Infisical dashboard URL or project settings.

#### 6. Apply

```bash
niwa apply
```

niwa authenticates against your personal org via the credential entry,
uses the CLI session for the Tsukumogami org, and resolves secrets from
both.

### Credential file format

The file uses a `[[providers]]` array. Each entry is a flat TOML table
with a required `kind` field and backend-specific fields:

```toml
# ~/.config/niwa/provider-auth.toml
# Machine-identity credentials for multi-org auth.
# NEVER commit this file.

[[providers]]
kind          = "infisical"
project       = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
client_id     = "11111111-2222-3333-4444-555555555555"
client_secret = "abcdef01..."

[[providers]]
kind          = "infisical"
project       = "ffffffff-gggg-hhhh-iiii-jjjjjjjjjjjj"
client_id     = "..."
client_secret = "..."
api_url       = "https://infisical.corp.example.com/api"
```

For Infisical entries:

| Field | Required | Description |
|-------|----------|-------------|
| `kind` | Yes | Must be `"infisical"` |
| `project` | Yes | Infisical project UUID (used for matching) |
| `client_id` | Yes | Machine identity client ID |
| `client_secret` | Yes | Machine identity client secret |
| `api_url` | No | API base URL for self-hosted instances. Defaults to `https://app.infisical.com/api` |

niwa matches credential entries to workspace providers by the
`(kind, project)` pair. Each workspace provider is checked against the
credential file; if no match is found, that provider uses the CLI
session as usual.

Backends that don't need credential entries — sops, or single-org
Infisical where `infisical login` is enough — simply have no entries in
the file. The file itself is optional; single-org users never create it.

### Security notes

- **File permissions**: niwa checks that `provider-auth.toml` is
  exactly `0o600` before reading. If the file is world-readable or
  group-readable, apply fails with an error telling you to fix
  permissions.
- **Never commit this file.** It contains long-lived credentials.
  It lives in `~/.config/niwa/`, outside any git repo.
- **client_secret stays off argv.** niwa sends `client_id` and
  `client_secret` via HTTPS POST body to the Infisical API. The
  resulting JWT is passed to the CLI subprocess via `--token`, but the
  secret itself never appears in the process table.
- **No token cache.** niwa re-authenticates on every apply (~100ms per
  org). This avoids stale-token edge cases at a small latency cost.
- **Rotate periodically.** Infisical machine-identity client secrets
  don't expire by default. Rotate them via the Infisical dashboard on
  a schedule that fits your security policy.

## Plaintext-to-vault migration

There is no `niwa vault import` helper in v1. Migration is manual,
provider-specific, and auditable by `niwa status --audit-secrets`.

### 1. Enumerate existing plaintext values

```bash
niwa status --audit-secrets
```

Output is a table with columns KEY / CLASSIFICATION / TABLE /
SHADOWED. Every row classified as `plaintext` is a migration target.
The command exits non-zero when plaintext values are present AND a
vault is configured, so this doubles as a CI gate.

### 2. Push each value into the vault

For Infisical, run from your shell (the command never goes through
niwa):

```bash
infisical secrets set ANTHROPIC_API_KEY <value> --projectId <your-project>
```

Or use the Infisical web UI. niwa has no opinion on how values
land in the vault — only on how they're referenced afterwards.

### 3. Move keys from `[env.vars]` to `[env.secrets]`

Edit `workspace.toml`. Before:

```toml
[env.vars]
ANTHROPIC_API_KEY = "sk-ant-..."
```

After:

```toml
[env.secrets]
ANTHROPIC_API_KEY = "vault://ANTHROPIC_API_KEY"
```

### 4. Re-audit

```bash
niwa status --audit-secrets
```

Exit zero confirms every value is either a `vault://` ref or empty.

### 5. Apply

```bash
niwa apply
```

niwa resolves the refs and re-materializes the affected files. When
the next apply detects that an upstream vault value has rotated (the
provider returns a new `VersionToken` for a key a managed file
depends on), the affected file's stored `SourceFingerprint` changes
and stderr carries a `rotated <path>` line per affected file.

## Public-repo guardrail

### What it does

Before resolving, niwa reads the config-source identity from the
provenance marker (`.niwa/.niwa-snapshot.toml`) and pattern-matches
the recorded `host`/`owner`/`repo` against the GitHub URL shape.
When the marker says `host = "github.com"` and the team config has
plaintext values in `*.secrets` tables, apply fails with an error
naming the offending keys.

The detection is marker-read only — no authenticated API call, no
latency cost. It works against the snapshot-model `.niwa/` directory;
no `.git/` is required.

### What it doesn't do

- Detection is GitHub-only in v1. GitLab, Bitbucket, and
  self-hosted Gitea are in a deferred list.
- Non-GitHub hosts (`github.mycorp.com`, `gitlab.com`,
  `bitbucket.org`) do NOT trigger the guardrail.
- When the provenance marker is missing — either because the config
  directory was never sourced from a remote (local-only workspace)
  or because the marker file was hand-deleted — the guardrail
  emits a warning and proceeds. It doesn't block apply on
  workspaces that aren't tracked.
- The guardrail walks `*.secrets` tables only. Plaintext in
  `[env.vars]` is allowed; that's exactly why the vars/secrets
  split exists.

### When the marker can't be used

The marker can be there and still not say where the config came from:
niwa can't open it, it isn't valid TOML, it is past niwa's limits on
size and nesting, or it names no owner or no repository. That doesn't
count as a missing marker. If the config has plaintext values in
`*.secrets` tables, the command stops, with or without git remotes. The
message names the file, the reason and the keys, never a value.

niwa can't repair the marker itself yet. What gets a command going
depends on whether it refreshes the config first.

`niwa apply`, `create`, `reset` and `dispatch` do. At a marker niwa can't
read, that refresh stops them before this check, with or without
plaintext values. Moving the values to `vault://` references doesn't help
there, and neither does `--allow-plaintext-secrets`. When the marker only
lacks an owner or a repository, the refresh of a GitHub source warns and
goes on. Then a config without plaintext values goes on too. Otherwise,
move the values in the workspace's own `.niwa/workspace.toml`, then run
the command again. Make the same change in the config's source, because a
later refresh replaces that file. `niwa apply` and `niwa create` also take
`--allow-plaintext-secrets` for one run. For any other source the refresh
stops there too, and neither moving the values nor the flag helps.

`niwa workspace retry` doesn't refresh the config and has no such flag.
Without plaintext values it goes on, whatever is wrong with the marker.
Move the values in the workspace's own `.niwa/workspace.toml`, then run
the retry again. Make the same change in the config's source, because a
later refresh replaces that file.

### When the config folder is a git checkout

An older config folder can be a git checkout without a marker. `niwa
apply` and `niwa create` first convert it to a snapshot, and the marker
then decides. When it can't be converted, for example offline, the check
goes by all of the folder's git remotes. It counts `https://`, `http://`,
`ssh://` and `git://` addresses on github.com, and `git@github.com:`.

### `niwa reset`

`niwa reset` makes this check before it removes anything, with or without
`--force`. A stop leaves the instance as it was.

Reset checks a git checkout before converting it. A second remote on
github.com therefore stops it too, even when `origin` is somewhere else.
To go on, move the values to `vault://` references in the workspace's own
`.niwa/workspace.toml`, then run the reset again. Make the same change in
the config's source, because a later refresh replaces that file. If
`origin` is somewhere else, removing the github.com remotes from the
config folder works too.

### `--allow-plaintext-secrets`

A strictly one-shot escape hatch:

```bash
niwa apply --allow-plaintext-secrets
```

The flag bypasses the guardrail for a single invocation. It's NOT
persisted to state. Running apply once with the flag, then running
apply again without it, triggers the guardrail a second time. Use
it only for exceptional circumstances where the plaintext value is
known to be safe (a throwaway scratch workspace, a test account
token with no production access).

The same flag also downgrades every `.env.example` failure-policy
failure to a warning for that run (with a per-key audit line). See
the env-example failure policy section of
[workspace-config-sources.md](workspace-config-sources.md) for that
policy.

## When the vault login lapses

An `infisical login` session expires, and a host left alone for days
has nobody to log back in. So niwa keeps the last value each requested
key resolved to, and when the provider can't be used it provisions from
those stored values instead of stopping. Every run that does so says
which provider it fell back for and how old the values are:

```
warning: using stored values that may be stale for infisical project <project> (env <env>, path <folder>, <api domain>): the provider is logged out or expired; the oldest value is 3 days old. Run `infisical login` to refresh them.
```

The reason reads "is logged out or expired", "timed out" or "is
unreachable". After you log back in, the next run resolves fresh
values, replaces the stored ones and prints no warning. There is
nothing to clear by hand.

The store starts empty. Run one provisioning command while logged in after upgrading, so the store holds values to fall back on.
Until a run has resolved a key successfully there's nothing to serve,
and the run prints this line for each provider folder it couldn't use:

```
warning: infisical project <project> (env <env>, path <folder>, <api domain>) could not be used and no previously resolved value exists to fall back on. Run `infisical login`.
```

The missing keys are then handled as they always were for a provider
that can't be reached: each is listed in the key report, and the run
fails only in strict mode.

### What falls back and what doesn't

Only two kinds of failure are served from the store: the CLI isn't
authenticated (logged out, expired, rejected), or the service couldn't
be reached or didn't answer in time. niwa asks `infisical login status`
which one it is when an export fails. A failure the server answered
for a valid login, such as a missing folder, a server error, or a
permission denial confirmed by a verified session, is handled exactly
as before and is never masked by a stored value. A denied or missing
folder also removes that folder's stored keys, and a key an export no
longer contains is removed too, so a later lapse can't bring either
back.

Each export is bounded at 30 seconds and each session check at 15
seconds, and once a service times out or can't be reached, the rest of
that run's calls to the same service go straight to the stored values.
A failed machine-identity login (universal auth from
`provider-auth.toml`) isn't covered: it fails as it did before, now
within 30 seconds.

### Where the values live

The store is `$XDG_STATE_HOME/niwa/secret-cache/`, or
`~/.local/state/niwa/secret-cache/` when `XDG_STATE_HOME` is unset or
not an absolute path. The directory is created with mode 0700 and each
file with mode 0600, one file per provider identity (kind, API domain,
project, environment and folder).

Know what it holds before you rely on it:

- The last resolved value of every key a provisioning run requested,
  in plain text, across all your workspaces and your personal
  configuration. Only requested keys are stored, never a whole folder.
- Values have no age limit, and the store outlives the instances that
  used them: reaping an instance doesn't touch it.
- While your CLI session is lapsed, a secret revoked or rotated
  upstream isn't seen until you log back in; niwa keeps serving the
  stored value with its age in the warning. Providers whose
  credentials come from a machine identity in the local
  `provider-auth.toml` don't have this gap, because niwa logs in for
  them on every run and their denials reach it. A machine identity
  whose credentials come through credential sync doesn't help, since
  credential sync itself uses the lapsed session.
- On a shared or managed host, exclude the directory from backups.

niwa only trusts the store when it's yours alone. The directory must
be owned by you (niwa removes any group or other permissions it finds
on it), and each file must be owned by you with no group or other
permissions at all. If either doesn't hold, the store is disabled for
the run and a warning names the directory; provisioning carries on as
if nothing were stored.

niwa also never writes the store inside a git work tree: before each
write it looks for a `.git` entry in the directory and every parent.
If it finds one, nothing is written that run and a warning names the
directory. Values already stored there can still be served.

To purge the store, delete the directory:

```bash
rm -rf "${XDG_STATE_HOME:-$HOME/.local/state}/niwa/secret-cache"
```

`niwa status --check-vault`, credential sync and `niwa onboard` never
read or write the store.

### Sessions started by the hook

For a session that the SessionStart hook provisions, the operator
never sees the hook's standard error, so these messages go into the
context the hook hands the agent. That context asks the agent to tell
you to run `infisical login` rather than run it itself: the login is
interactive and would hang the session.

### Testing with shorter timeouts

`NIWA_TEST_VAULT_TIMEOUT` (a Go duration such as `1s`) shortens the
export, session-check and universal-auth bounds so tests don't wait 30
seconds. It's meant for tests only and can't lengthen a bound: a value
that doesn't parse, is below 50 ms or isn't shorter than the default is
ignored. Whenever it does shorten a bound, niwa prints a warning.

## CLI reference

| Surface | Purpose |
|---------|---------|
| `niwa apply --allow-missing-secrets` | Deprecated no-op, accepted for compatibility. Rejected together with `--strict-secrets`. |
| `niwa apply --allow-plaintext-secrets` | Bypass the public-repo guardrail and downgrade all `.env.example` failure-policy failures to warnings, for one invocation. No state persistence. |
| `niwa status` (default) | Fully offline. Reads `state.json`, reports per-file drift and a shadowed-count summary. No provider calls. |
| `niwa status --audit-secrets` | Classify every `*.secrets` value as plaintext / vault-ref / empty. Exits non-zero when plaintext values AND a vault are present. |
| `niwa status --check-vault` | Re-resolve every `vault://` reference against the configured providers and compare fingerprints to stored state. Does NOT materialize. |
| `vault://key?required=false` | Mark an individual URI as optional. A miss resolves to empty string with no warning or error. |

## v1 scope boundaries

- **Infisical only.** sops + age is deferred to v1.1.
- **GitHub-only guardrail.** GitLab, Bitbucket, self-hosted Gitea
  are deferred.
- **macOS and Linux only.** Windows users should run niwa from WSL.
- **Migration is manual.** There is no `niwa vault init` or
  `niwa vault import` subcommand in v1. The audit command tracks
  progress; the provider CLI does the upload.

## Security model

The vault integration defends a narrow perimeter: the accidents
that happen during normal development. It doesn't defend against
root attackers, compromised provider CLI binaries, or compromised
vault services.

The "never leaks" invariants (R21 through R31 in the PRD) are
enforced at three layers: the type system (`secret.Value` opaque
formatters), the pipeline (`secret.Error` + context-scoped
`Redactor`, `vault.ScrubStderr`), and filesystem permissions
(`0o600` materialization, `.local` + `.gitignore` maintenance).
The complete list covers argv rejection, log/stderr redaction,
CLAUDE.md interpolation refusal, status-content redaction, no
process-env publication, the public-repo guardrail, and
override-visibility diagnostics. The original list also had "no disk
cache" (R29, decision D-7). Superseded by PRD-dispatch-offline-secrets.
As of 2026-09-30, requirements R10 to R19 of that PRD supersede
PRD-vault-integration R29 INV-NO-DISK-CACHE and decision D-7.
See [PRD-dispatch-offline-secrets](../prds/PRD-dispatch-offline-secrets.md):
niwa now stores the last resolved values so provisioning can keep going
while the login has lapsed, as described in
[When the vault login lapses](#when-the-vault-login-lapses).

For the full threat model (what's trusted, what's out of scope,
what the invariants defend), see
[PRD-vault-integration §Threat Model](../prds/PRD-vault-integration.md).
For how each invariant is realized in code, see
[DESIGN-vault-integration §Security Considerations](../designs/current/DESIGN-vault-integration.md).

## Acceptance coverage

See [vault-integration-acceptance-coverage.md](vault-integration-acceptance-coverage.md)
for the full PRD-AC-to-test mapping.
