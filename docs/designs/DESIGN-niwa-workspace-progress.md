---
schema: design/v1
status: Draft
problem: |
  niwa's create pipeline is one linear function shared by `niwa create`,
  `niwa apply`, the instance hook and dispatch. It cancels every clone on the
  first clone error, removes the instance, writes state only at the very end,
  and reports progress only as text for a person. A program that wants to make
  a workspace from a name, a repository list and a folder, read versioned
  progress per step and per repository, keep what cloned when one repository
  fails, and later retry that repository alone has no seam to do it through,
  and every change has to leave the existing callers' behaviour untouched.
upstream: docs/prds/PRD-niwa-workspace-progress.md
---

# DESIGN: niwa workspace progress

## Status

Draft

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

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
