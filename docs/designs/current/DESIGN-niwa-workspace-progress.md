---
schema: design/v1
status: Current
problem: |
  niwa's create pipeline is one linear function shared by `niwa create`,
  `niwa apply`, the instance hook and dispatch. It cancels every clone on the
  first clone error, removes the instance, writes state only at the very end,
  and reports progress only as text for a person. A program that wants to make
  a workspace from a name, a repository list and a folder, read versioned
  progress per step and per repository, keep what cloned when one repository
  fails, and later retry that repository alone has no seam to do it through,
  and every change has to leave the existing callers' behaviour untouched.
decision: |
  Two new subcommands, `niwa workspace make` and `niwa workspace retry`, carry
  the feature. Make validates a `--repo` list, writes it into an ordinary
  generated workspace.toml with setup scripts off, registers the workspace and
  calls a new `Applier.CreateWith` with zero-value-safe options for keep-going,
  a progress sink and withheld agent trust. Retry runs the same pipeline
  narrowed to one repository, under the instance lock, taking back only its
  own instance-level writes on failure. Both print `niwa.create.progress/v1` lines
  under `--json`, then one final result or refusal, and exit 0, 1, 2 or 7 for
  incomplete. Failed clones get a reason word from git's kept error text, git
  runs with no prompts, and rollback removes only what the run recorded.
rationale: |
  Options whose zero value is today's behaviour keep `niwa create`, apply, the
  instance hook and dispatch on the code they run now, which a flag on create or
  an Applier field couldn't guarantee. Keeping the list in the normal
  configuration leaves a workspace a person can read and apply, with no new
  config surface. A filter on the existing pipeline gives a retried repository
  the same setup as a first-time one, where a separate clone-and-install path
  would drift. Classifying text the pipeline already keeps changes nothing on
  the default path, and the input checks, withheld trust and off-by-default
  setup scripts keep a program-chosen repository from running code as the user.
upstream: docs/prds/PRD-niwa-workspace-progress.md
decision_provenance: inline-resolved
---

# DESIGN: niwa workspace progress

## Status

Current

## Context and Problem Statement

The PRD asks for two new program-facing invocations. The make invocation takes
a workspace name, a list of one or more repositories and a folder, and does in
one run with one exit status what `niwa init` followed by `niwa create` does
today (R1). The retry invocation names an existing instance and one repository
that failed to clone, and clones only that repository (R23-R27). Both can write
a stream of JSON Lines on standard output, using the `niwa.create.progress/v1`
kind the program-results guide already reserves, and end in a new schema-first
final result or a `niwa.refusal/v1` line (R8-R17). The technical problem is
that none of the code these invocations need to pass through was built to be
observed, to keep going, or to run for one repository.

**Init and create are two commands with separate failure handling.** `niwa
init <name>` (internal/cli/init.go) validates the name, refuses any existing
target path, makes the directory with `os.Mkdir`, writes a commented scaffold
`.niwa/workspace.toml` with no repositories, writes root state and a registry
entry in `~/.config/niwa/config.toml`, and treats a failed registry or state
write as a warning. Its conflict errors lose their sentinels at the CLI
boundary. `niwa create` then finds the config through the registry and calls
`Applier.Create`. The make invocation has to put a repository list into that
configuration, accept an empty existing folder (which `niwa init` refuses),
refuse every bad input the PRD lists (an empty list, invalid or duplicate names,
an empty URL, a URL carrying a password, a folder path with a control character,
a folder that holds anything, a folder inside a workspace or instance, a name
registered elsewhere) before writing anything, each with its own reason word
(R4), and roll everything back, folder and registry entry included, when a
failure other than a clone happens later (R21).

**The configuration has no way to receive a list today.** Repositories reach a
workspace only through `[[sources]]` discovery or `[repos.<name>]` entries that
carry both `url` and `group`, with a matching `[groups.<g>]` table. The TOML key
is the repository's name and its clone directory; niwa never derives a name from
a URL. The PRD requires a derived name when the caller gives none, by a fixed
rule (take the URL path, drop trailing `/`, keep the last segment, drop `.git`),
a default group whose name the guide documents (R2, R3), and a configuration a
person can read and edit afterwards that lists each repository by name, URL and
group (R5).

**The pipeline cancels, removes and saves last.** `runPipeline`
(internal/workspace/apply.go) runs the clone fan-out with eight workers by
default. On the first clone error the orchestrator loop records it and calls
`cancel()`, which aborts the other clones, and the function returns the error.
`Applier.Create` then runs `os.RemoveAll` on the instance and returns; it saves
`.niwa/instance.json` only after the whole pipeline and the post-pipeline work
(plugin prewarm, trust) succeed. The steps after cloning (content, plugin
skills, materializers, setup scripts) each iterate the full classified list and
assume every repository's directory exists. The PRD requires the opposite on the
make path only: every other clone continues, content is installed for every
repository that cloned, the instance is kept even when every clone failed, its
state file records each failed repository as not cloned, and the configuration
and registry entry stay (R19). Any failure other than a clone still rolls the
whole make run back (R21). A kept incomplete instance must show in `niwa list`,
be removed by `niwa destroy`, and be left alone by `niwa reap` like any
person-made instance (R22). `niwa list` and `niwa destroy` find instances by the
presence of a parseable `.niwa/instance.json`, and reap only targets ephemeral
or dispatch-named instances, so writing state for the kept instance is what
makes it visible.

**Progress is text through a concrete Reporter.** `workspace.Reporter` is a
struct that carries formatted strings to stderr, with a spinner on a terminal.
Clone workers use a discarded Reporter so every Reporter call stays on the
orchestrator goroutine. Nothing signals when a single repository's clone starts.
The stream needs a start and finish line for each step from a closed set (R9),
the full repository list before the first clone (R10), a start line and an
outcome word for each repository (R11, R12), whole flushed lines (R15), and a
last line that is never a progress line (R14).

**Clone errors lose most of their text.** `runGitWithReporter`
(internal/workspace/gitutil.go) keeps only lines beginning `fatal:`, `error:` or
`warning:`, so git's `ERROR: Repository not found.` over SSH and ssh's own
messages never reach the caller. `isPermanentCloneError` turns the surviving
text into a retry decision and nothing more. The PRD requires a closed reason
word on each failed clone: can't reach (a local path where nothing exists, an
HTTPS 401, 403 or 404, an HTTPS clone that would have prompted), network (an
HTTPS host that doesn't resolve or refuses the connection), and anything else,
which is always acceptable over SSH (R20). A `detail` may carry git's text for
display, scrubbed of control characters, escape sequences and `user:secret@`
(R28). The new invocations never read standard input and turn off git's and
SSH's prompts (R7).

**There is no single-repository run.** `niwa apply --instance X --no-pull` is
the nearest existing path, and it still rewrites every repository's content,
re-runs every setup script and refreshes mirrors. The retry has to clone one
repository, install its content, rewrite the instance-level files so they match
what a full first-time success would have written, record the repository as
cloned, and leave every other repository's directory byte-identical with no
contact to its remote (R24). It reports success only when every repository in
the instance is then cloned, and the incomplete status otherwise (R25); a
failed clone keeps the instance and records the repository as not cloned, and
any other failure removes only that repository's directory (R26).

**Every existing caller must see nothing change.** `niwa init`, `niwa create`
and `niwa create --json` keep their output, exit codes and cancel-and-remove
handling (R31). The instance hook (internal/cli/instance_from_hook.go) and
dispatch (internal/cli/dispatch.go) both reach `Applier.Create` and
`runPipeline` through `newProvisionApplier`; that path passes no new option,
runs the same steps in the same order, keeps its clone retry timing, and still
removes the instance on any failure (R32). Dispatch's own comment depends on
"Create removes the instance directory on any failure".

**The output contract is mechanical and test-bound.** Documents are written
with `clidoc.Encode`, schema first. Exit codes today are 0 success, 1 refusal
and 2 usage; there is no code for "made but incomplete", which the PRD requires
as a fourth distinct status (R18). Reason words are one closed set in
`internal/clidoc/reasons.go`, and `internal/clidoc/page_test.go` fails when the
guide and the package disagree on kinds, reason words or row states. The new
step, outcome and clone-reason sets, the two final-result kinds and the
incomplete status must be bound the same way (R29, R30), and versioned by the
`/vN` suffix of `schema` (R33).

Several known issues touch the same code and stay out of scope: the general
case of half-provisioned instances that list and reap can't see (#303, #516),
the race between concurrent unnamed creates over instance names (#548), and
provisioning speed and mirrors (#567, #571).

## Decision Drivers

- **The default path runs the same code.** With no new option set, `niwa
  create`, `niwa apply`, the hook and dispatch take no new branch that changes
  behaviour: same steps, same order, same Reporter output, same cancel on first
  clone error, same instance removal, same clone retry timing (R31, R32). New
  behaviour lives behind fields that are nil or false by default and that
  `newProvisionApplier` never sets.
- **One stream, one result, one exit.** The make invocation is one process with
  one stream and one final line, not two commands a program stitches together
  (R1, R14).
- **Fit the existing program-results contract.** Reuse `clidoc.Encode`,
  `niwa.refusal/v1`, `emitRefusalIfJSON`, `usageFlagError` and the closed-set
  pattern, so the new output reads like niwa's other parseable output and the
  page test keeps the guide honest (R29, R30, R33).
- **Single writer for the stream.** Concurrent clones mean events from several
  goroutines; lines must never interleave mid-object (R13, R15). The
  orchestrator-goroutine invariant the Reporter already keeps is the natural
  place for it.
- **Rollback is exact.** Any non-clone failure in a make run leaves the folder
  and registry as they were (R21), and a failed retry never removes the
  instance (R26). Cleanup has to know exactly what the run created.
- **A person can reproduce and repair the result.** The configuration written
  is an ordinary `workspace.toml` a person can read and edit, and the workspace
  works with `niwa create`, `apply`, `list` and `destroy` (R5, R6).
- **Reason words are honest about what niwa can tell.** Classification must not
  promise a distinction the forge doesn't make, and must not change the default
  path's clone retry decisions (R20, R32).
- **Retry touches one repository.** The other repositories' directories and
  remotes are untouched, while the instance-level files that list repositories
  are regenerated in full (R24).
- **Small, landable steps.** The stream for a successful run lands first, then
  keep-going, then retry, so each step is useful on its own.
- **Cost of change.** Prefer additive fields and seams over restructuring
  `runPipeline` or turning `Reporter` into an interface, which would touch every
  call site and test.

## Considered Options

### Decision 1: The invocations and where the repository list goes

Resolved inline.

The PRD leaves the syntax of both invocations, how the list, names and groups
are passed, the default group's name and where the list is kept to the design.
The `niwa workspace` group already holds niwa's two listing commands for
programs, `list` and `check`, each built by its own constructor with a `--json`
flag, `usageFlagError` and typed refusals. `niwa create --repo/-r` already
exists and means "land in this repository after creating", so the retry can't
borrow it. `niwa init` refuses any existing path and any folder that already
holds `.niwa`.

Key assumptions:

- A command line with a few dozen `--repo` flags stays well inside argument
  length limits.
- Programs can build a keyed spec; people typing by hand can use bare URLs.
- `repos` is an acceptable default group name, since it becomes a directory in
  the instance.

#### Chosen: Two `niwa workspace` subcommands, keyed `--repo` specs, the list kept in workspace.toml

```
niwa workspace make  [--json] --repo <spec> [--repo <spec> ...] <name> <folder>
niwa workspace retry [--json] [--workspace <root|name>] <instance> <repo>
```

A `--repo` spec is either a bare URL or a keyed form,
`name=<n>,group=<g>,url=<url>`. `name=` and `group=` are optional and come
first; `url=` comes last and takes the rest of the value verbatim. A value that
doesn't start with `name=`, `group=` or `url=` is a bare URL. Names and groups
use only `[A-Za-z0-9._-]`, under the fuller grammar in Decision 6, so they can't
hold the `,` that separates keys, and the split is never ambiguous. A URL that itself begins with one of the three keys is
written as `url=<url>`. A repository given no name is named by the PRD's rule
(R2): take the URL's path, or the text after the first `:` for an scp-like URL,
drop trailing `/`, keep the text after the last `/`, drop a trailing `.git`. A
repository given no group goes into `repos` (R3).

The folder is the workspace root: a missing folder is created and an empty one
is used (R4). The list goes into `<folder>/.niwa/workspace.toml`, the file
`niwa create` and `niwa apply` already read: a `[workspace]` table with the
name, one `[groups.<g>]` table for each group in use, and one `[repos.<name>]`
table per repository holding `url`, `group` and `setup_dir = ""`, in the order
given. A comment at the top says niwa wrote the file from a repository list,
that it can be edited like any other workspace configuration, and that setup
scripts are off for every listed repository.

The empty `setup_dir` matters because the pipeline runs each cloned
repository's `scripts/setup/` scripts with the user's environment
(`RunSetupScripts`, reached through `ResolveSetupDir`, which treats a
repository's empty `setup_dir` as disabled). For `niwa create` a person chose
the repositories; for `niwa workspace make` a program did, possibly from a URL
it was handed, so running them by default would let any listed repository run
a command as the user. With the line in place nothing from a cloned repository
is executed by a make run or a retry. A person who trusts a repository opts in
by deleting its line and running `niwa apply`, and from then on a retry follows
the configuration as written. Root state and the registry entry
are written exactly as a named `niwa init` writes them, and the first instance
is `<folder>/<name>`, the name `niwa create` gives a first instance. A person
who runs `niwa init <name>`, pastes the same tables into the scaffold and runs
`niwa create` gets the same workspace (R5, R6).

The retry names its instance by name, which the make result prints as
`instance_name`, and its repository by the name the stream printed (R23). The
workspace is found the way `niwa stop` and `niwa cleanup` find it: from
`--workspace`, which takes a registered root's absolute path or a registry name
under the guide's existing rules, or else from the working directory. The
instance name is matched exactly against the `instance_name` each of that
workspace's instances records, the lookup `niwa destroy <name>` uses at a
workspace root. A path is not accepted in the instance's place: every other
niwa command that takes one instance by argument names it by name, and
`niwa destroy` refuses a path, so the retry does the same rather than become the
one command where a path works. A value holding a path separator matches no
instance name and refuses with `instance-unknown`, whose detail says to pass the
instance name.

`--json` turns the stream on. That's the opt-in every other program-facing
command uses, and the reserved kind's text already describes `--json` output.

This keeps `niwa init` and `niwa create` untouched (R31) and follows the
subcommand template that exists for program-facing commands. Keeping the list in
the ordinary configuration makes the result a workspace a person can read, edit,
`apply` and `create` from, with no new configuration surface: explicit
`[repos.<name>]` entries with `url` and `group` are what `InjectExplicitRepos`
already consumes. One repository per flag means a program never aligns parallel
lists. Naming the instance by name, inside a workspace found the usual way,
keeps the retry consistent with the commands a program already calls, and the
make result hands the program both the name and the root it needs to pass.

#### Alternatives Considered

- **New flags on `niwa init`, then `niwa create`**: two processes with two
  exits, and init's refusal of an existing folder would have to change.
  Rejected because R1 asks for one invocation and R31 for unchanged commands.
- **A list file the program writes and passes by path**: one more file to make
  and clean up, and a second configuration format beside workspace.toml.
  Rejected because flags carry the same data with less to go wrong.
- **The list on standard input**: rejected because R7 forbids reading standard
  input.
- **Parallel flags (`--repo`, `--repo-name`, `--repo-group`) matched by
  position**: easy to misalign and hard to refuse clearly. Rejected.
- **A retry flag on `niwa apply`**: apply has no stream, no incomplete status
  and different failure handling. Rejected because it would change what apply
  means.
- **Naming the retry target by the instance's absolute path**: needs no
  lookup, but every other niwa command that takes one instance by argument
  names it by name, and `niwa destroy` refuses a path. Accepting a path here
  alone would make a program learn two ways to name one instance, and the
  path-handling questions destroy settles by refusing would have to be answered
  for retry on its own. Rejected.
- **Running repository setup scripts by default, as `niwa create` does, with a
  flag to turn them off**: a program that forgets the flag runs code from every
  URL it was handed. Rejected; the generated file turns them off and a person
  turns them on per repository.

### Decision 2: The stream and result contract

Resolved inline.

The guide reserves `niwa.create.progress/v1` as JSON Lines whose last line is
the command's result or a `niwa.refusal/v1`. Exit codes today are 0, 1 and 2,
with no value for "made but incomplete". Reason words form one closed set, and
`internal/clidoc/page_test.go` binds the guide's kinds, reason words and row
states to the package.

Key assumptions:

- The guide's rule that readers ignore unknown fields extends to an unknown
  `event` word; the reader rules say so.
- Exit codes 3 to 6 already carry other meanings on some niwa commands
  (`niwa init`, `niwa worktree destroy`, the session attach lock and
  `niwa onboard`), and 7 is the lowest value no command uses.
- `failed` plus the failed step's own finish line is enough for a program to
  tell failures after work started apart.

#### Chosen: Event-typed progress lines, two final kinds, exit 7, closed sets bound by tests

Each progress line is a `niwa.create.progress/v1` document:

| Field | Value |
|---|---|
| `schema` | `niwa.create.progress/v1` |
| `event` | `step-started`, `step-finished`, `repos`, `repo-started` or `repo-finished` |
| `step` | The step word, on step events; `clone` on repository events |
| `result` | On `step-finished`: `ok` or `failed` |
| `repos` | On `repos`: the names of every repository the run clones, in order |
| `repo` | On repository events: the repository's name |
| `outcome` | On `repo-finished`: `cloned` or `failed` |
| `reason` | With outcome `failed`: a clone reason word |
| `detail` | Optional, with outcome `failed`: one line of display text, never part of the contract |

Three new closed sets, each in its own `##` section of the guide:

- **Steps**: `config` (writing the workspace configuration and root state),
  `register` (the registry entry), `clone` (reading the configuration,
  classifying, mirrors and the clones), `content` (everything the pipeline
  installs after cloning, instance-level files included, and the state file on
  a make run), and `state` (the retry's state record). The make run reports
  `config`, `register`, `clone`, `content`; the retry reports `clone`,
  `content`, `state` (Decision 5 says why the third differs from the PRD's
  wording).
- **Outcomes**: `cloned`, `failed`, `not-tried`. `not-tried` appears only in a
  retry's final result (R12).
- **Clone reasons**: `unreachable` (not found or no access), `network`, `other`
  (R20).

Two final kinds:

- `niwa.workspace.make/v1`: `schema`, `workspace` (the name), `workspace_root`,
  `instance_name`, `instance_path`, and `repos`, one entry per repository in
  the order given, each `{name, group, outcome}` plus `reason` and `detail` for
  a failure (R14).
- `niwa.workspace.retry/v1`: `schema`, `workspace_root`, `instance_name`,
  `instance_path`, `repo` (the one retried), and `repos`, every repository in
  the instance with its outcome (R25).

Exit statuses: 0 success, 1 refusal, 2 usage error, 7 incomplete. Exit 7 is new,
printed only by the two new commands, and its last line is the final result
(R18).

New refusal reasons, one per case the PRD lists (R4, R27) plus three the
security review added: `repos-empty`, `name-invalid`, `repo-name-invalid`,
`derived-name-invalid`, `group-name-invalid`, `repo-name-duplicate`,
`derived-name-duplicate`, `url-empty`, `url-credentials`, `url-invalid`,
`folder-invalid`, `folder-not-empty`, `folder-in-workspace`,
`folder-in-instance`, `name-registered`, `instance-unknown`,
`instance-locked`, `repo-unknown`, `repo-cloned`, `repo-path-occupied`.
The retry also gives the existing `workspace-unknown` and `not-in-workspace`
when it can't find the workspace, as `niwa stop` and `niwa cleanup` do.
`url-credentials` covers the PRD's
password case in every scheme and widens it: a URL of any scheme may not carry
a password (`user:secret@`), and an `http` or `https` URL may carry no user
information at all and no query string, because a token used as the user name,
or passed as `?token=`, would otherwise be written to the configuration in
plain text. A bare login name stays allowed for `ssh://` and scp-like URLs. `url-invalid` refuses a URL that starts with `-`, uses a
`<helper>::` transport form, holds whitespace or a control character, or names
an SSH host that starts with `-`; R4
otherwise lets a bad URL become a failed clone, but these forms can make git run
a command, so they never reach it. `repo-path-occupied` refuses a retry whose
repository directory already exists and isn't empty, and `instance-locked` one
that finds another niwa command holding the instance (Decision 5). A failure
after work started (writing the configuration, registering, installing content) reuses `failed`,
the existing catch-all; the `step-finished` line before it, with `result:
failed`, names the step (R21). The refusal's `command` list gains
`workspace make` and `workspace retry`, with `request` keys `name` and `folder`,
and `instance` and `repo`. The repository list isn't echoed: `request` values
are single strings.

One `event` field lets a reader switch on one word per line and skip events it
doesn't know, which is what keeps later additions inside `/v1` (R33). Clone
reasons stay out of the refusal set, where `failed` already means "refused for
another reason". Naming the final kinds after the commands, as
`niwa.workspace.list/v1` is, lets a reader tell a make from a retry by `schema`
alone. Exit 7 is the lowest value no niwa command uses: 3 already means
"nothing matched" on `niwa worktree destroy`, a non-GitHub source on
`niwa init --bootstrap`, a held attach lock, and a decline on `niwa onboard`,
which also uses 4 to 6. A code shared with another meaning would let a program
that wraps several niwa commands misread one for another, so the incomplete
status takes a value of its own, as R18 asks, and a program can branch on it
without reading the stream.

#### Alternatives Considered

- **Ending an incomplete run in a `niwa.refusal/v1` with a new reason and a list
  of failures**: rejected because a refusal tells a program nothing was made,
  and here something was.
- **`niwa create --json`'s `{name, number, path}` as the last line**: it has no
  `schema`, and adding one changes what existing callers see. Rejected (R31).
- **One final kind for both commands with a `command` field**: a reader would
  read a field to learn which fields to expect. Rejected.
- **One kind per event**: many kinds for one stream, each with its own Kinds row
  and version. Rejected.
- **Clone reasons as refusal reason words**: mixes two sets with different
  readers and collides with `failed`. Rejected.
- **Exit 1 for an incomplete workspace**: the guide ties exit 1 to a refusal
  document. Rejected.

### Decision 3: Seams in the create pipeline

Resolved inline.

`runPipeline` is shared by `niwa create`, `niwa apply`, the instance hook and
dispatch. It cancels the other clones on the first clone error; `Create`
removes the instance on any pipeline error and saves state last. `Reporter` is a
concrete struct that carries strings, and the orchestrator goroutine is already
the only caller of it during the clone fan-out. `newProvisionApplier` builds the
Applier for the hook and dispatch.

Key assumptions:

- No instance-level step needs a repository's directory to exist. Any step that
  does shows up in the incomplete-run tests and is narrowed the same way as the
  per-repository loops.
- The only write a make run makes outside its folder is the registry entry: it
  writes no trust entry in the agent's configuration (below).
- Nothing `Create` does after `runPipeline` fails because a repository's
  directory is missing.

#### Chosen: `CreateWith` with zero-value options, a sink on the orchestrator goroutine, rollback owned by the command

`Applier.CreateWith(ctx, cfg, configDir, workspaceRoot, instanceName string,
opts CreateOptions) (CreateOutcome, error)` does what `Create` does today, with
`CreateOptions{KeepGoing bool; Progress ProgressSink; WithholdTrust bool}`.
`Create` keeps its signature and becomes a call to `CreateWith` with
`CreateOptions{}`. The `niwa create` command, the hook
(internal/cli/instance_from_hook.go) and dispatch (internal/cli/dispatch.go,
through `newProvisionApplier`) keep calling `Create`, so none of them can pass
a new option.

`pipelineOpts` gains `keepGoing`, `progress`, `onlyRepos` (Decision 5) and
`withholdTrust`. Every new branch in the pipeline tests one of the four, and all
four are zero for every existing caller, so the default path runs the code it
runs today, in the same order.

Both new commands always set `WithholdTrust`. With it set, the pipeline skips
directory trust delivery (`deliverDirectoryTrust`), the agent trust entries for
the instance and its repositories (`claudeTrustRepos` and the post-pipeline
trust write), and the repository MCP server approvals. When `[claude]
trust_instances` is on in a user's or overlay configuration, a normal create
pre-trusts every cloned repository, so its agent hooks and MCP servers run
without the agent asking. That's a person's choice for repositories they
listed; on the make path a program listed them. An option, rather than a
`trust_instances = false` line in the generated file, holds whatever another
configuration layer says. A person who wants trust runs `niwa apply` on the
instance, which doesn't set the option.

The sink is called only from the orchestrator goroutine. When the sink is set, a
clone worker sends a `started` message on the results channel before it calls
`cloneNew`, and the orchestrator turns it into `RepoStarted`; with no sink the
worker sends nothing new.

With `keepGoing` set, a clone error neither calls `cancel()` nor sets
`cloneErr`. The orchestrator removes the repository's partial directory,
records `RepoState{URL, Cloned: false}`, classifies the failure (Decision 4),
tells the sink, and goes on. After the fan-out, the per-repository loops
(content, plugin skills, materializers, setup scripts, trust) run over the
repositories that cloned, and the instance-level steps keep the full classified
list. With `keepGoing` unset, the per-repository list is the classified slice
itself.

When the pipeline returns no error, `CreateWith` does the post-pipeline work as
today, saves state with the failed entries, and returns a `CreateOutcome` naming
the failed repositories. Any pipeline error still removes the instance and
returns the error, as today (R19, R21).

The make command keeps its own record of what it created: the folder if it made
it, with its device and inode; the `.niwa` directory under it; the instance
directory; and the registry entry if it added one. On a refusal after work started it removes them in reverse
order, by recorded name (R21). Before each removal it checks that the folder is
still the one it claimed (`os.SameFile` against the recorded identity, and not
a symlink) and that the path is a strict child of the folder, comparing cleaned
absolute paths. It never removes the caller's folder path as a tree: a folder
that already existed is left in place, and a folder the run made is removed
only once it's empty again. The registry entry is removed only when its name
and root both still match what the run wrote. With `WithholdTrust` set the run
writes no trust entry, so none is left to undo; should a later change let one
through, the existing `undoClaudeTrust` path removes it on rollback, so a stale
entry can't pre-trust whatever later takes the same folder.

A second method whose zero value is today's behaviour makes R32 hold by
construction: the hook and dispatch don't change and their Applier carries no
new field. Making the orchestrator goroutine the sink's only caller gives the
stream whole, ordered lines (R13, R15) without new locking inside the pipeline.
Narrowing only the per-repository loops means an incomplete instance's
instance-level files already match a full success, which the retry then
reproduces (R24). Because the folder was empty or absent, removing what the run
recorded is an exact rollback, and removing by name rather than by tree means a
file someone else adds during the run survives it.

#### Alternatives Considered

- **Applier fields for keep-going and the sink**: `newProvisionApplier` builds an
  Applier too, so R32 would rest on it never setting them. Rejected for a
  guarantee the types give.
- **`Reporter` as an interface, or structured hooks inside it**: touches every
  call site and test, and the default path's text would run through new code.
  Rejected.
- **The sink called from the clone workers**: needs locking in the pipeline and
  lets lines from different goroutines race. Rejected.
- **Writing state before cloning starts, so a crash leaves a visible
  instance**: that's the general half-provisioned problem (#303, #516), out of
  scope. Rejected.
- **Running `niwa init` and `niwa create` as child processes**: two outputs to
  stitch and no way to keep going without changing create. Rejected.

### Decision 4: Reason words for a failed clone, and no prompts

Resolved inline.

`runGitWithReporter` (internal/workspace/gitutil.go) keeps git's `fatal:`,
`error:` and `warning:` lines and embeds them in the returned error;
`isPermanentCloneError` reads that text to decide whether to retry. SSH's own
lines and git's uppercase `ERROR:` are dropped. `WithDisposableGit`
(internal/workspace/gitproc.go), which dispatch already uses, runs each git in a
session of its own with no controlling terminal and sets
`GIT_TERMINAL_PROMPT=0`.

Key assumptions:

- git's wording for the cases below is stable across supported versions; tests
  pin each marker against real git output from local fixtures and a local HTTPS
  server.
- With `GIT_ASKPASS` pointing at a program that always fails, a credential
  prompt fails instead of waiting, and git's credential helpers still run first.
  git then stops with `could not read Username`, which classifies as
  `unreachable`.

#### Chosen: Classify the text the pipeline already keeps; run git under the disposable mark plus askpass suppression

A pure function, `classifyCloneFailure(err error) (reason, detail string)` in
internal/workspace, is called by the orchestrator only when `keepGoing` or the
sink is set. It matches, case-insensitively and in this order:

- `unreachable`: `does not exist` (a local path or `file://` URL with nothing
  there), `repository not found`, a `repository '...' not found` line,
  `returned error: 401`, `returned error: 403`, `returned error: 404`,
  `authentication failed`, `could not read username`,
  `could not read password`, `terminal prompts disabled`, and, when present
  over SSH, `permission denied (publickey)`.
- `network`: `could not resolve host`, `could not resolve hostname`,
  `connection refused`, `failed to connect`, `couldn't connect to server`,
  `network is unreachable`, `connection timed out`.
- `other`: everything else, including `does not appear to be a git repository`.

`detail` is git's last kept line with every `scheme://user[:password]@` cut to
`scheme://`, passed through the escape stripping the line already got, cut to
300 bytes on a rune boundary, and then checked by `clidoc.Clean`. The new
commands also drop format characters (`unicode.Cf`, such as zero-width spaces)
from `detail`, since Clean rejects only control and bidi runes. A value Clean
rejects is left out (R28). The same credential scrub runs on every string the
two commands print, on either stream: refusal messages, rollback errors and
the text sink's lines, not only `detail`.

The clone retry decision and its timing don't change on any path.

Both new commands mark their context with `WithDisposableGit`, and a second
mark, `WithUnattendedGit`, layered on it adds:

- `GIT_TERMINAL_PROMPT=0`, `SSH_ASKPASS_REQUIRE=never`, and `GIT_ASKPASS` and
  `SSH_ASKPASS` set to the system's `false` at a fixed absolute path (the first
  of `/usr/bin/false` and `/bin/false` that exists), so any askpass request
  fails at once. `GIT_ASKPASS` outranks a user's `core.askPass`. Nothing is
  looked up through `PATH`, no helper script is written, and niwa's own binary
  has no askpass mode, so nothing changes in how niwa starts. When neither
  path exists, `GIT_ASKPASS` and `SSH_ASKPASS` are removed from the child's
  environment instead.
- `GCM_INTERACTIVE=never`, so a credential manager that would open a dialog or
  a browser fails instead. Credential helpers still run: a helper that answers
  without asking (a keychain, `gh`'s git credential helper) is how a person
  grants access to an unattended run, so only the askpass program and the
  terminal are cut off.
- No protocol allowlist. The commands clone exactly the transports
  `niwa create` clones, so a repository `create` can clone (a local path,
  `file://`, a local mirror, a test fixture) never fails under `make` alone.
  The `ext` transport and every `<helper>::` form stay out because the
  `url-invalid` check refuses them before git sees the URL, and git's own
  default policy refuses `ext`.
- A deadline on each clone's context (ten minutes), so a hang ends as a failed
  clone instead of a stuck run. The PRD left a stall limit out of scope; the
  security review added one on the new path only, since an unattended run has
  nobody to stop a hung clone, and `niwa create` keeps today's behaviour.
- When the user has set none of `GIT_SSH_COMMAND`, `GIT_SSH` and
  `core.sshCommand`, `GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ForwardAgent=no`,
  so ssh never prompts and never forwards the user's agent to a host a program
  chose.

Host key checking stays on, so an unknown SSH host fails rather than prompts,
and a user's own `GIT_SSH_COMMAND`, `GIT_SSH` or `core.sshCommand` is left
alone: niwa reads `core.sshCommand` from the user's git configuration as well
as the environment, because setting `GIT_SSH_COMMAND` would override it. The
other settings above still apply when any of them is set. Clones are never recursive, so no submodule URL is fetched. Neither
command reads standard input. Every child process the two commands start (git,
mirror fetches, the `git ls-remote` a declared GitHub marketplace's release
lookup and reachability check run, plugin prewarm, setup scripts) gets the null device as standard
input and the unattended environment, and has its standard output sent to
standard error, so nothing a child prints can land in the stream (R7, R15).

The clone on the new path runs as `git clone [options] -- <url> <dir>`.
`CloneWith` (internal/workspace/clone.go) appends the URL with no `--` today.
The separator comes from a clone option the new path sets, so the command line
the default path runs, including dispatch's, is the one it runs today (R32).
The `url-invalid` refusal already keeps a leading `-` from reaching git; the
separator is the second guard, for a URL the retry reads back from a
configuration a person may have edited by hand.

Every case the PRD asks a word for (a local path that's missing, HTTPS 401, 403
and 404, an HTTPS prompt, a host that doesn't resolve, a refused connection, a
path that isn't a repository) reaches git's `fatal:` line, which the pipeline
already keeps, so `runGitWithReporter` and the default path's output don't
change (R20, R31). The PRD lets SSH failures be `other`, and they stay best
effort. The disposable mark already does the hard part of R7, and it's what
dispatch uses.

#### Alternatives Considered

- **Capturing git's raw output beside the filtered lines**: improves only SSH,
  which may be `other`, and changes `runGitWithReporter` on every path.
  Rejected for now; a later change can add it.
- **A `git ls-remote` probe after a failure**: one more network round trip that
  fails with the same ambiguous text over SSH. Rejected.
- **Reusing `isPermanentCloneError`'s markers**: it answers a different question
  (retry or not) and groups not-found with not-a-repository. Rejected.
- **No clone retry for `unreachable` on the new path**: changes timing the PRD
  doesn't ask to change, for a few seconds saved. Rejected.

### Decision 5: Retrying one repository

Resolved inline.

`niwa apply --instance X --no-pull` clones a missing repository, but it still
rewrites every repository's content, runs every setup script and refreshes
mirrors. The per-repository loops each iterate the classified list, and apply's
cleanup removes managed files the new run didn't write.

Key assumptions:

- A make-generated workspace lists only explicit repositories, so
  classification makes no network call. A hand-made workspace with `[[sources]]`
  may call the forge's API during a retry, which contacts no repository's
  remote.
- When a workspace configures marketplaces or plugins, their resolution runs as
  in a full run; it fetches marketplace sources, not other repositories'
  remotes.
- Reporting the instance-level writes inside `content` meets the PRD's third
  retry step, since that's where the pipeline makes them.

#### Chosen: A repository filter on the apply pipeline, carried-forward state, and a log of its writes for rollback

`Applier.RetryRepo(ctx, cfg, configDir, instanceRoot, repo string, opts
CreateOptions) (CreateOutcome, error)` runs `runPipeline` the way `Apply` does,
with the instance's state loaded and `onlyRepos` holding the one name.
Discovery and classification still see every repository, so instance-level
files are computed from the full list. The mirror step, the clone fan-out and
every per-repository loop act only on names in `onlyRepos`: no other repository
is synced, fetched or written (R24). Instance-level steps run as in a full run.
The other repositories' managed files and `RepoState` entries are carried
forward from the loaded state before cleanup, so cleanup never removes another
repository's files.

The retry takes the per-instance lock (`takeInstanceLock` in
internal/cli/instance_lock.go) for its whole run and refuses with
`instance-locked` when another niwa command holds it, so destroy, reap or a
resume can't act on the instance while the retry may be restoring its files. The retried
repository's directory is taken from the configuration entry matched by name,
never from the argument string. The configuration's repository and group names
are checked against Decision 6's grammar, since a hand-edited file never went
through make's checks, and each path component below the instance root is
checked with `Lstat`, so a symlinked group directory can't redirect the clone
or a removal outside the instance.

Before anything changes, the retry reads every regular file, symlink and
directory under the instance root that isn't inside a repository's directory
into a snapshot in memory. It never follows a symlink. If the files hold more
than 64 MiB, the retry stops before it clones, as a `failed` refusal that has
changed nothing.

The snapshot is only compared with, never written back, because it can't say
who changed a file. What niwa wrote comes from a log instead: around each
instance-level write or removal, the step looks at the paths it is about to
touch, before and after, and logs each one that changed. When the run fails,
the retried repository's directory is cleared and the log is undone, the newest
entry first. A path goes back to what it was just before niwa's write, and only
while it is still what niwa left, checked with `Lstat` and never through a
link. A folder niwa made goes only when it is empty.

Everything else stays as it is. That covers a file something else added,
changed or deleted during the run, one niwa wrote first included, and a file a
setup script wrote outside the repository directories, which niwa can't tell
from anyone else's. What still differs from the snapshot after the undo is
named on standard error, after the failure itself: paths only, the first twenty
and a count of the rest. An instance-level write that a step doesn't log is
left and named too, so a missed one costs a leftover file, not somebody's work.

Some gaps remain. A change something else makes to one of a step's own paths
while that step is writing counts as niwa's. That is short except for a
marketplace fetched into the instance, whose own folder is watched across the
download. A change that lands between the last look at a path and its undo is
lost. And when a path niwa writes is a symlink, or is under one, that leads out
of the instance or into a repository, what niwa wrote through it is neither
undone nor named.

Two failures take nothing back when no other step fails. When niwa's own plugin or the launch
plugin list can't be delivered, the state is saved with the repository cloned,
and the run then fails. When the state can't be saved, the clone and the files
stay, unrecorded.

After any other failure the state file is left as it was. A failed clone isn't
one: it removes the partial directory and saves state with the repository still
`cloned: false` (R26). A retry never removes an instance.

The retry removes a repository directory only when it created that directory
in this run. It records whether the directory existed before the clone, and
the precondition below means it never starts with a non-empty one, so a
checkout a person placed there by hand is never deleted.

The retry's steps are `clone`, `content` and `state`. The PRD names the third
"writing the instance-level files", but the pipeline writes those before and
around a repository's content (instance root, then groups, then each
repository), so separate step lines would nest. `content` covers both, and
`state` is the state record the retry writes last.

Each precondition is a refusal that changes nothing (R27): no parseable instance
by that name in the workspace (`instance-unknown`), a repository the configuration doesn't list
(`repo-unknown`), a repository already cloned, recorded `cloned: true` with
a `.git` present (`repo-cloned`), and a repository whose directory exists and
isn't empty while state says it isn't cloned (`repo-path-occupied`), which is
what a hand-placed checkout looks like.

A filter keeps one code path for setting up a repository, so a retried
repository ends up as a first-time success would have left it and the
instance-level files come from the same full list. The steps don't each learn
to undo themselves: they say which paths they are about to write, and one undo
serves them all. For every other command the log is absent and nothing is
looked at.

#### Alternatives Considered

- **`niwa apply --no-pull` as the retry**: touches every repository's content,
  scripts and mirrors. Rejected (R24).
- **A standalone function that clones and installs one repository**: duplicates
  the content, plugin and materializer logic, and a retried repository could
  drift from a first-time one. Rejected.
- **An `instance-files` step around the instance-level writes**: those writes
  come before and around the repository's content, so the step lines would nest.
  Rejected.
- **Undoing each pipeline step on failure**: every step would need an undo of its
  own, where one log of the paths they write covers them all. Rejected.
- **Writing the whole snapshot back**: it deletes a file something else added
  during the run and reverts one something else edited. Rejected.

### Decision 6: How the make run claims its folder

Resolved inline. This one came up while writing the architecture.

R4 accepts a folder that doesn't exist and one that's empty, and refuses one
that holds anything. `niwa init` uses `os.Mkdir` so that a second init into the
same path fails, and guards against a symlink swapped in between check and
create.

#### Chosen: Empty means no entries at all; a symlinked folder is refused; `.niwa` is the claim

A folder with any entry, a hidden one included, is `folder-not-empty`. A folder
path that is itself a symlink is `folder-invalid`. The run claims the folder by
`os.Mkdir(<folder>/.niwa)` (after `os.Mkdir(<folder>)` when it was missing), so
of two runs racing into one folder the second fails there and refuses before it
writes anything else. The folder is resolved once with `filepath.EvalSymlinks`
on its parent at the start, and only the resolved path is used afterwards; the
claim records the folder's identity for the rollback checks in Decision 3.
Registry and root-state write failures, which `niwa init` treats as warnings,
end a make run in a rollback and a refusal, since R21 counts them as failures.

Names and groups follow one grammar, applied the same way to the workspace
name, a repository name, a name derived from a URL, and a group: one or more
of `[A-Za-z0-9._-]`, starting with a letter or digit, and never `.git` or
`.niwa` in any letter case. That rules out `.`, `..`, a leading `-` and a
hidden name, so no name can turn the instance directory or a clone directory
into a path outside the folder. A name that breaks it is `name-invalid`,
`repo-name-invalid`, `derived-name-invalid` or `group-name-invalid`, by where
it came from.

#### Alternatives Considered

- **Ignoring hidden files such as `.DS_Store` when deciding emptiness**: a
  program can't know which hidden files niwa would ignore, and rollback could
  then delete a file the run didn't create. Rejected.
- **Following a symlinked folder**: the run would write, and on rollback
  remove, files through a link it didn't make. Rejected.
- **Keeping init's warnings for registry and state writes**: the result would be
  a workspace `niwa create <name>` can't find, reported as success. Rejected.

## Decision Outcome

The six decisions fit together as one opt-in layer over code that already
exists. `niwa workspace make` validates its inputs, writes an ordinary
workspace configuration from the `--repo` list, writes root state and a registry
entry the way `niwa init` does, and calls `Applier.CreateWith` with
`KeepGoing` and a progress sink. `niwa workspace retry` loads an instance and
calls `Applier.RetryRepo`, which runs the apply pipeline narrowed to one
repository. Both speak the same contract: `niwa.create.progress/v1` lines on
standard output under `--json`, then `niwa.workspace.make/v1`,
`niwa.workspace.retry/v1` or `niwa.refusal/v1`, with exit 0, 1, 2 or 7.

The default path doesn't move. `Create` is `CreateWith` with zero options, the
hook and dispatch call `Create` through `newProvisionApplier` exactly as before,
and every new branch in `runPipeline` tests `keepGoing`, `progress`,
`onlyRepos` or `withholdTrust`, all zero for them. The clone retry decision and its timing are the
same on every path, and the default path's text output doesn't pass through
any new code.

A kept incomplete instance is ordinary: its `.niwa/instance.json` is written
the way any successful create writes it, with each failed repository recorded
`cloned: false`, so `niwa list` shows it and `niwa destroy` removes it. Its name
is a developer instance name (`<name>`), never ephemeral or dispatch-shaped, so
`niwa reap` leaves it, as it leaves every person-made instance (R22). The
general case of a half-provisioned instance with no state, after a kill or a
failure on another path, is #303 and #516, and this design doesn't change it.
The race between concurrent unnamed creates over instance names (#548) doesn't
reach the make path, which creates the first instance of a workspace whose
folder it just claimed. Provisioning speed and mirrors (#567, #571) are
untouched: the make path runs the same mirror step as `niwa create`.

## Solution Architecture

### Overview

Two new subcommands sit in the `niwa workspace` group beside `list` and `check`.
They share a JSON Lines writer, a closed vocabulary in `internal/clidoc`, and
two new entry points on `workspace.Applier` that wrap the existing pipeline.
Everything new is reached only through those subcommands.

```
niwa workspace make --json ...            niwa workspace retry --json ...
        |                                          |
  validate inputs (R4)                     validate instance + repo (R27)
  write config, root state  [config]               |
  write registry entry      [register]             |
        |                                          |
  Applier.CreateWith(opts)                 Applier.RetryRepo(opts)
        |                                          |
  runPipeline(keepGoing, progress)         runPipeline(progress, onlyRepos)
        |   [clone] [content]                      |   [clone] [content]
        |                                     save state  [state]
        v                                          v
  CreateOutcome / error                    CreateOutcome / error
        |                                          |
  final line + exit 0/7, or               final line + exit 0/7, or
  rollback + refusal + exit 1             restore + refusal + exit 1
```

### Components

**internal/cli/workspace_make.go (new).** `newWorkspaceMakeCmd()` registered in
`newWorkspaceCmd()`. It parses `--repo` specs, derives names, applies the
default group, and checks every R4 case before writing anything, in this order:
the name; the repository list (empty, then each spec's URL, name and group,
then duplicates); the folder path's characters; the folder (a symlink, a file,
a non-empty directory, a folder inside a workspace or instance found by walking
up the way `CheckInitConflicts` does); the registry. A folder counts as empty
when it has no entries at all, hidden ones included. A folder that is a symlink
is refused as `folder-invalid`, which keeps the run from writing through a link
it didn't create. Names and groups are checked against the one grammar in
Decision 6. A URL must take one of these shapes: `https://`, `http://`,
`ssh://`, `git://`, `file://`, scp-like `user@host:path`, or a local path. It
may not start with `-`, contain `::` before its first `/` (a remote-helper
form), hold whitespace or a control character, or, in `ssh://` and scp-like
form, name a host that starts with `-`; any of these is `url-invalid`. The
retry runs the same URL and name checks on the configuration entry before it
clones. A URL of any scheme may not carry a password, and an `http` or `https`
URL, parsed with `net/url`, may have no user-information part and no query
string (`url-credentials`). The login name in an `ssh://` or scp-like URL isn't
a secret and stays allowed.

It then claims the folder: `os.Mkdir(folder)` when it's missing, and
`os.Mkdir(folder/.niwa)` in either case. `os.Mkdir` fails when the path exists,
so a second make racing into the same folder loses here and refuses with
`folder-not-empty`. It writes the generated workspace.toml through a new
`workspace.ScaffoldFromList(root, name, repos)` beside `Scaffold`, which builds
the file with the TOML encoder niwa already uses, never by joining strings, so
no value can add a table or key; a test round-trips hostile URLs and names and
checks the parsed configuration lists exactly the given repositories. It writes root
state with the same `buildInitState` named init uses, materializes the root as
init does, and writes the registry entry. Init's registry and state writes are
warnings; on this path they're failures that roll the run back (R21).

**internal/cli/workspace_retry.go (new).** `newWorkspaceRetryCmd()`. It
finds the workspace from `--workspace` or the working directory through the
resolver `niwa stop` and `niwa cleanup` use (`workspace-unknown` and
`not-in-workspace`, the words they already give), matches the instance name
against each instance's recorded `instance_name` as `niwa destroy <name>` does
at a root (no match, or a match whose `.niwa/instance.json` is missing or
unparseable, is `instance-unknown`), takes the per-instance lock
(`instance-locked` when it's held), loads the workspace configuration, checks the
repository is listed, not cloned and its directory not occupied, and calls
`RetryRepo` with `Progress` and `WithholdTrust` set. It builds the final line's
`repos` list from the loaded state's entries for every repository, updated by
the returned `CreateOutcome`: the retried repository is `cloned` or `failed`,
any other entry still `cloned: false` is `not-tried`.

**internal/cli/progress_stream.go (new).** `jsonLinesSink`, the one writer of
standard output for both commands under `--json`. It implements
`workspace.ProgressSink`, writes each document with `clidoc.Encode` under a
mutex (one write per line, newline included), and also writes the final result
and refusals, so nothing else touches standard output. Inside the pipeline the
sink is called only from the orchestrator goroutine (Decision 3); the mutex is
for the command, which writes its own step lines and the final line from its
goroutine, and costs nothing when there's one caller. Without `--json` the
commands use a text sink that writes short lines to standard error through the
Reporter, and nothing reaches standard output (R6).

**internal/workspace/progress.go (new).** The `ProgressSink` interface and
`CreateOptions`/`CreateOutcome` types:

```go
type ProgressSink interface {
    StepStarted(step string)
    StepFinished(step string, ok bool)
    Repos(names []string)
    RepoStarted(name string)
    RepoFinished(name, outcome, reason, detail string)
}

type CreateOptions struct {
    KeepGoing     bool
    Progress      ProgressSink // nil: no events
    WithholdTrust bool         // no trust entries, no MCP approvals
}

type CreateOutcome struct {
    InstanceRoot string
    Failed       []RepoFailure // name, reason, detail; empty on success
}
```

**internal/workspace/apply.go (changed).**
- `Create` becomes `return a.CreateWith(ctx, cfg, configDir, workspaceRoot,
  instanceName, CreateOptions{})`, keeping its return values.
- `CreateWith` and `RetryRepo` are new; `RetryRepo` shares `Apply`'s
  state-loading and post-pipeline code.
- `pipelineOpts` gains `keepGoing bool`, `progress ProgressSink`,
  `onlyRepos map[string]bool` and `withholdTrust bool`.
- `runPipeline` changes only where one of those four is tested: trust
  delivery and repository MCP approvals skipped under `withholdTrust`; the
  `clone` step-started event when the pipeline begins; the `repos` event after
  classification (the full list for make, the one name for retry); the mirror
  step and the clone job loop skipping names outside `onlyRepos`; the
  orchestrator loop's keep-going branch; the `clone` step-finished and `content`
  step-started events after the fan-out; and one `repoSteps` slice, used by
  every per-repository loop, that equals `classified` unless `keepGoing` or
  `onlyRepos` narrows it.
- `cloneJob` gains `announce bool`, set only when the sink is set; a worker
  with it sends a `cloneResult{name, started: true}` before cloning.
- With `onlyRepos` set, the managed-files result merges forward the loaded
  state's entries that lie inside other repositories' directories before
  `cleanRemovedFiles` runs.
- `RetryRepo` emits the `state` step's started and finished events through the
  sink around its state save, after `runPipeline` returns.

**internal/workspace/clone_reason.go (new).** `classifyCloneFailure` and its
marker table (Decision 4), and the `detail` scrubbing.

**internal/workspace/gitproc.go (changed).** `WithUnattendedGit(ctx)`, layered
on `WithDisposableGit`, adds the environment Decision 4 lists
(`GIT_TERMINAL_PROMPT=0`, `SSH_ASKPASS_REQUIRE=never`, askpass pointing at
the system's `false`, `GCM_INTERACTIVE=never` and the default
`GIT_SSH_COMMAND`), the null device as standard input, standard output
sent to standard error, and the per-clone deadline. `gitCommand` reads it the
way it reads the disposable mark; without the mark the command is unchanged.
The same mark carries a flag `CloneWith` reads to put `--` before the URL.

**internal/mirror/git.go (changed).** The mirror step builds its own git
environment from the caller's. When the context carries the unattended mark,
it applies the same settings and the null device as standard input, so a
mirror fetch on these paths can't prompt either. Plugin prewarm and marketplace
clones take the mark from the context the same way. Without the mark nothing
changes.

**cmd/niwa (unchanged).** niwa's own binary is never the askpass program, so
`main` gains no mode and no check, and nothing changes in what runs when any
other command, dispatch included, starts.

**internal/clidoc (changed).** Constants for the two final kinds and the
existing `KindCreateProgress`; the step, outcome and clone-reason sets with
`Steps()`, `Outcomes()` and `CloneReasons()`; the twenty new refusal reasons
in `reasons`; an exported exit-status constant for incomplete (7). `page_test.go`
gains a check per new set, in the style of `TestPageListsEveryRowState`, so the
guide and the package can't drift (R30).

**docs/guides/program-results.md (changed).** Kinds rows for the two final
kinds and the progress kind's printer; field tables for all three; `## Steps`,
`## Outcomes` and `## Clone reasons` sections; the new reason rows; an exit-code
row for 7, saying why it isn't 3, and the two commands added to the usage row; `command` and `request`
entries; a reading-a-stream section with the reader rules (R29); the reserved
kinds section shortened to the one kind still reserved.

### Key Interfaces

**Command lines.**

```
niwa workspace make  [--json] --repo <spec> [--repo <spec> ...] <name> <folder>
niwa workspace retry [--json] [--workspace <root|name>] <instance> <repo>

<spec> = <url> | [name=<n>,][group=<g>,]url=<url>
```

**A make stream with one failed clone** (fields in the order `clidoc.Encode`
writes them; `detail` shortened):

```
{"schema":"niwa.create.progress/v1","event":"step-started","step":"config"}
{"schema":"niwa.create.progress/v1","event":"step-finished","step":"config","result":"ok"}
{"schema":"niwa.create.progress/v1","event":"step-started","step":"register"}
{"schema":"niwa.create.progress/v1","event":"step-finished","step":"register","result":"ok"}
{"schema":"niwa.create.progress/v1","event":"step-started","step":"clone"}
{"schema":"niwa.create.progress/v1","event":"repos","step":"clone","repos":["api","web","docs"]}
{"schema":"niwa.create.progress/v1","event":"repo-started","step":"clone","repo":"api"}
{"schema":"niwa.create.progress/v1","event":"repo-started","step":"clone","repo":"web"}
{"schema":"niwa.create.progress/v1","event":"repo-finished","step":"clone","repo":"web","outcome":"failed","reason":"unreachable","detail":"fatal: repository 'https://host/org/web.git/' not found"}
{"schema":"niwa.create.progress/v1","event":"repo-started","step":"clone","repo":"docs"}
{"schema":"niwa.create.progress/v1","event":"repo-finished","step":"clone","repo":"api","outcome":"cloned"}
{"schema":"niwa.create.progress/v1","event":"repo-finished","step":"clone","repo":"docs","outcome":"cloned"}
{"schema":"niwa.create.progress/v1","event":"step-finished","step":"clone","result":"ok"}
{"schema":"niwa.create.progress/v1","event":"step-started","step":"content"}
{"schema":"niwa.create.progress/v1","event":"step-finished","step":"content","result":"ok"}
{"schema":"niwa.workspace.make/v1","workspace":"acme","workspace_root":"/home/u/acme","instance_name":"acme","instance_path":"/home/u/acme/acme","repos":[{"name":"api","group":"repos","outcome":"cloned"},{"name":"web","group":"repos","outcome":"failed","reason":"unreachable","detail":"..."},{"name":"docs","group":"repos","outcome":"cloned"}]}
```

Exit status 3.

**A retry's final line** after cloning `web` in an instance where `docs` also
failed:

```
{"schema":"niwa.workspace.retry/v1","workspace_root":"/home/u/acme","instance_name":"acme","instance_path":"/home/u/acme/acme","repo":"web","repos":[{"name":"api","group":"repos","outcome":"cloned"},{"name":"web","group":"repos","outcome":"cloned"},{"name":"docs","group":"repos","outcome":"not-tried"}]}
```

Exit status 3, because `docs` still isn't cloned.

**The generated configuration:**

```toml
# Written by `niwa workspace make` from a repository list.
# Edit it like any other workspace configuration.
# setup_dir = "" keeps each repository's setup scripts from running;
# delete the line for a repository you trust to run them.

[workspace]
name = "acme"

[groups.repos]

[repos.api]
url = "git@host:org/api.git"
group = "repos"
setup_dir = ""
```

**Reader rules the guide states.** Read standard output line by line; the last
line decides. A `niwa.create.progress/v1` last line, or a last line with no
newline, means the stream was cut off and the outcome is unknown. Standard
output is empty on a usage error. Ignore unknown fields and unknown `event`
words. Lines about different repositories can interleave; one repository's
lines are in order.

### Data Flow

A make run moves through four steps. `config` creates the folder if needed,
`.niwa`, the generated workspace.toml, root state and the root's materialized
files. `register` writes the registry entry. `clone` runs `CreateWith`'s
pipeline from the configuration read through the clone fan-out. `content` runs
the rest of the pipeline, the post-pipeline work and the state save. The sink
reports each step's start and finish; the pipeline reports `repos` and each
clone. Once `CreateWith` returns, the command writes the final line: with no
failed repositories, exit 0; with some, exit 7. On an error, the open step
finishes `failed`, the command removes what it created, writes a
`niwa.refusal/v1` and exits 1.

State on disk after an incomplete make: `<folder>/.niwa/` (configuration and root
state), the registry entry, and `<folder>/<name>/` with the cloned repositories,
their content, the instance-level files and `.niwa/instance.json`, where each
failed repository is `{"url": ..., "cloned": false}` and has no directory.

A retry reads that state, refuses if the repository is already cloned, and runs
`clone`, `content` and `state`. On success the state entry becomes
`cloned: true`; the final line lists every repository, with `not-tried` for
others still not cloned, and the exit is 0 only when none is left.

## Implementation Approach

The stream lands first, for a run where every clone succeeds, so a program can
show progress before anything else changes. Keep-going comes second and the
retry last.

### Phase 1: The contract

Add the vocabulary and its documentation, with no command printing it yet.

Deliverables:
- internal/clidoc: the two final kinds, the step, outcome and clone-reason sets,
  the new refusal reasons, the incomplete exit status
- internal/clidoc/page_test.go: a check for each new set
- docs/guides/program-results.md: field tables, set sections, reason rows, exit
  row, reader rules

### Phase 2: `niwa workspace make` with the stream, every clone succeeding

Add the command, the generated configuration, every R4 refusal, the rollback
record, `CreateWith` with the sink (no keep-going yet: a clone failure cancels
the others as `niwa create` does and the run rolls back with `failed`), the
JSON Lines and text sinks, `WithholdTrust`, and the unattended git environment
with the mirror step's share of it. In this phase a
`repo-finished` line only ever says `cloned`: a failed clone ends the run with a
refusal, so no reason word is printed until Phase 3. Record the before-change
goldens for `niwa init`, `niwa create` and `niwa create --json` and the
dispatch/hook check that `Create` is called with zero options, so every later
phase is measured against them.

Deliverables:
- The make command, the two sinks, `CreateWith` with its `progress` and
  `withholdTrust` branches, `ScaffoldFromList`
- `WithUnattendedGit` and the mirror step's use of it
- Golden tests for the unchanged commands and a functional scenario for a
  successful stream
- Tests that hostile input is refused (URL forms, credentials, names) and that
  rollback removes only what the run recorded
- Tests that a hostile listed repository (setup script, agent hook, MCP server,
  `trust_instances` on) runs nothing and gets no trust entry or approval, and
  that a child printing to standard output can't reach the stream
- README row for the command

### Phase 3: Keep going on a failed clone

Add `keepGoing`, `classifyCloneFailure`, the narrowed `repoSteps`, the kept
instance with `cloned: false` entries, `CreateOutcome.Failed`, and exit 7.

Deliverables:
- internal/workspace/clone_reason.go and its table tests against local fixtures
  and a local HTTPS server (403, 404, a credential prompt, `.invalid`, a port
  with no listener, a non-repository path)
- the keep-going branch and `repoSteps` in `runPipeline`
- tests for one failure, every clone failing, a content failure with a clone
  failure (rolled back), `niwa list`, `niwa reap` and `niwa destroy` on the kept
  instance

### Phase 4: `niwa workspace retry`

Add `onlyRepos`, `RetryRepo`, the instance-root snapshot, the write log and the
command.

Deliverables:
- internal/workspace: `RetryRepo`, the `onlyRepos` branches, managed-file carry
  forward, the snapshot, the write log and its undo
- The retry command and tests covering success, a repeated failure,
  `not-tried`, a restored content failure, each refusal (a hand-placed checkout
  left untouched), other repositories and their remotes untouched, the
  handling of links, and files changed from outside during the run
- The hostile-repository test from Phase 2, run through a retry
- A functional scenario for the retry; README row

## Security Considerations

Both new commands clone repositories a program chose, so every URL, every
cloned file and every line of git's error text is untrusted.

### External artifacts

URLs are validated before anything is written. A URL that starts with `-`, uses
a `<helper>::` form, holds whitespace or a control character, or is an `ssh://`
or scp-like URL whose host starts with `-` is refused as `url-invalid`, whatever
the git version. No URL may carry a password, and an `http` or `https` URL may
carry no user information at all and no query string (`url-credentials`); a
bare login name stays allowed for `ssh://` and scp-like URLs. The new path
runs `git clone -- <url> <dir>`, never recursively, so no submodule URL is
fetched. The retry, which reads URLs back from a file a person may have edited,
applies the same checks before it clones.

niwa runs nothing from a cloned repository. Each generated entry sets
`setup_dir = ""`, so setup scripts stay off, and `WithholdTrust` keeps both
commands from writing agent trust entries or repository MCP approvals, even when
`trust_instances` is on in another configuration layer. A person who deletes a
`setup_dir` line, or runs `niwa apply` on the instance to get trust, accepts
that those repositories can run code as them. The cloned files are still on
disk, and tools a person later starts in the folder, such as an editor or an
agent, read them outside niwa's control.

### Unattended runs

Every child process on these paths gets the null device as standard input, no
prompts, and an askpass program that always fails. That covers clones, mirror
fetches, plugin prewarm and marketplace clones; the mirror step builds its own
environment (internal/mirror/git.go), so the settings are applied there
explicitly. The askpass program is the system's `false` at a fixed absolute
path, never one found through `PATH`. Credential helpers still answer, so
access a person granted through a keychain or `gh` keeps working. Each clone has a ten-minute deadline, so
the worst case for a run is the repository count over the worker count, times
ten minutes.

### Trust in remotes

The commands treat the program that invokes them as acting for the user. A
host that program names receives whatever the user's git and SSH configuration
offers it: credential-helper answers for a matching HTTPS host, and SSH public
keys. When the user hasn't set their own SSH command, niwa runs ssh with
`BatchMode=yes` and `ForwardAgent=no`, so the user's agent is never forwarded
to that host; a user's own SSH settings, `StrictHostKeyChecking=accept-new`
included, apply as they wrote them. Host keys stay verified otherwise.

Local paths, `file://`, `git://` and `http://` are allowed. That means a
program can bring any repository the user can read into the workspace, plain
transports carry no integrity protection, and niwa can be pointed at any host
the machine can reach. Local clones rely on the installed git for the
handling of symlinks and hard links in the source repository, so a current git
matters. niwa doesn't restrict the folder either: a program can place a
workspace in any empty or missing folder the user can write.

### Deleting and restoring

Rollback removes what the run recorded, by name, after checking the folder's
identity and that each path is a strict child. A folder that existed before the
run is never removed as a tree. The retry removes a repository directory only
if it created it. Outside the repository directories it takes back only what
its own steps logged and nothing else has changed since, and names the rest.
The snapshot is held in memory, never on disk, takes only regular files,
symlinks and directories, never follows links, and stops the retry before it
clones when it would pass 64 MiB. The kept paths are named without their
contents, which can hold settings and environment values.

### Data exposure

Passwords in any URL, and any user information or query string in an HTTPS
URL, are refused, so they never reach the configuration, root state, the
registry or the stream. A token placed in a URL's path isn't recognizable as
one and isn't caught. `detail` is remote-controlled text: `user:secret@` is
cut, escapes and format characters are stripped, length is capped and a value
`clidoc.Clean` rejects is dropped. The same scrub covers every string either
command prints. Tests feed `detail` escapes, bidi and zero-width characters and
long lines. Child output goes to standard error. The guide tells readers to
render `detail` and the echoed names and paths as text only.

### Residual risk

A reachable, plaintext or local remote can serve any content; the commands
neither run it nor verify it. A person can opt a repository into running code.
A host a program names is offered the user's stored credentials and SSH public
keys, which is accepted because the program acts for the user; a program that
takes URLs from someone less trusted has to check them itself.
A killed run can leave a stale registry entry or a partial folder, the general
half-provisioned case #303 and #516 track.

## Consequences

### Positive

- A program makes a workspace with one command and draws its progress page from
  fields, with a final line and an exit status it can branch on.
- One repository a user can't reach no longer costs the rest of the workspace,
  and fixing access means retrying one repository, not cloning all of them again.
- The result is an ordinary workspace: a person can read its configuration,
  run `niwa apply` or `niwa create` in it, and list or destroy its instances.
- `niwa create`, `niwa apply`, the hook and dispatch run the same code as before;
  their only new line is `Create` calling `CreateWith` with zero options.
- The new vocabulary is bound to the guide by tests, like the rest of niwa's
  program-facing output.

### Negative

- `runPipeline` gains branches on four new options, and each per-repository
  loop now reads `repoSteps` instead of `classified`. A future loop that reads
  `classified` by mistake would act on a repository that failed or wasn't
  retried.
- Reason words come from git's message text. A git release that rewords a
  message can move a failure to `other`, and SSH failures mostly land there
  already.
- The retry's third step is `state`, not "writing the instance-level files" as
  the PRD words it; a reader of both documents has to know the content step
  holds those writes.
- A kept incomplete instance stays until someone runs `niwa destroy`; `niwa
  reap` never removes it.
- If a run is killed, it leaves whatever was on disk at that moment, the
  general case #303 and #516 describe, and the registry entry may outlive its
  folder.
- Twenty new refusal reasons grow a closed set that every reader of
  refusals already switches on.

### Mitigations

- A test runs each per-repository step on an incomplete instance and on a
  retry, so a loop that ignores `repoSteps` fails it; `repoSteps` sits next to
  `classified` with a comment saying which loops use which.
- The classifier's markers are tested against real git output from local
  fixtures and a local HTTPS server, so a rewording shows up as a failing test
  on the git version CI runs. `other` is always a valid answer for a program.
- The guide's step table says what each step covers, including that a retry's
  `content` rewrites the instance-level files.
- `niwa list` shows the kept instance and its state file names the failed
  repositories, so it's easy to find and remove.
- A make or a retry stopped by a SIGINT or SIGTERM cleans up as a failed one
  does. What a killed run leaves behind stays with #303 and #516; the
  registry entry of a killed run is a stale entry `niwa init --rebind` already
  handles.
- Each new reason is a precise answer to one input mistake, which lets a
  program point at the field that caused it; readers that don't know a word can
  still fall back on the exit status.
