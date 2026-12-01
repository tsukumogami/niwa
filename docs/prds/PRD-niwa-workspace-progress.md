---
schema: prd/v1
status: Draft
problem: |
  A program that makes a niwa workspace for someone has to write workspace
  configuration by hand, run `niwa init` and then `niwa create`, read progress
  as stderr text meant for a person, and accept one unversioned object at the
  end. When one repository can't be cloned, niwa cancels the other clones and
  removes the instance, so the program can't say which repository failed or
  why, and the only way forward is to clone everything again.
goals: |
  A program makes a workspace from a name, a list of repositories and a folder
  in one call, and reads a versioned stream of progress for each step and each
  repository, ending in a result that names the workspace and its folder. A
  repository it can't reach is reported with a reason word while the others
  clone, the workspace it did make stays visible to niwa's own commands, and
  the program can later retry that one repository alone. Every existing
  command, and niwa's background-session provisioning, behaves exactly as it
  does today.
upstream: docs/briefs/BRIEF-niwa-workspace-progress.md
---

# PRD: niwa workspace progress

## Status

Draft

## Problem Statement

Programs are starting to make niwa workspaces on someone's behalf: a desktop
front end, an editor extension, a setup script for a team. Each wants to take a
name, a list of repositories and a folder, make the workspace, and show its
user what's happening. niwa was built for a person at a terminal, and three
things stop a program from doing this well today.

First, there's no way to hand niwa a list of repositories. `niwa init` writes a
commented configuration template with no repositories in it, and `niwa create`
clones whatever that configuration names. A program has to write
`.niwa/workspace.toml` itself, with a `[groups.<g>]` table and a
`[repos.<name>]` entry per repository, before either command is useful, and
`niwa init` then refuses to run in a folder that already has one.

Second, nothing a program can parse comes out while niwa works. All progress
goes to stderr as text for a person, with a spinner that appears only on a
terminal. `niwa create --json` prints one object, `{name, number, path}`, at
the end, with no `schema` key and no version. niwa's other program-facing
output follows a documented form (`docs/guides/program-results.md`): each
document names its kind and version first, exit codes and refusal reasons are
closed sets, and a test keeps the guide and the code in step. That guide
already reserves `niwa.create.progress/v1` for progress while niwa makes a
workspace, but no command prints it.

Third, one failed clone costs the whole workspace. The clone step cancels every
other clone on the first error, `niwa create` removes the instance directory,
and no state is written, so nothing is left to list or repair. The reason
reaches the program only as a line of text. Once the user sorts out access,
the program has to start over and clone every repository again.

## Goals

- A tool author can make a workspace from a name, a list of repositories and a
  folder with one call, and draw a progress page from fields rather than
  wording.
- When a repository can't be cloned, the tool's user sees which one and a
  reason the tool can act on, the rest of the workspace is there, and a later
  retry clones only what's missing.
- People at a terminal, scripts that already parse `niwa create --json`, and
  niwa's background-session provisioning see no change at all.

## User Stories

- As the author of a desktop front end for niwa, I want to hand niwa a name,
  three repository URLs and an empty folder and read progress for each step
  and each repository as it happens, so that my page fills in live and ends on
  a result naming the workspace and its folder.
- As the author of that front end, when my user can't reach one of the
  repositories, I want that repository reported as failed with a reason word
  while the other two finish cloning, and an exit status that means "made, but
  incomplete", so that I can tell my user exactly which repository needs
  access and keep what was made.
- As the same author, after my user is granted access, I want to retry that
  one repository in the existing workspace, so that it clones without the
  other two being fetched or touched again.
- As the same author, when my user types a bad repository URL, picks a folder
  that isn't empty, or reuses a workspace name, I want one refusal line with a
  reason word and nothing left behind, so that I can show the problem next to
  the field that caused it.
- As a developer at a terminal, I want to run the same invocation by hand,
  see progress as text, and get the same workspace a program would have got.
- As a developer at a terminal, or as the owner of a script that runs
  `niwa init`, `niwa create` or `niwa create --json`, I want the same output,
  the same exit codes and the same failure handling as before, so that
  nothing I rely on breaks.
- As a maintainer of niwa's background-session provisioning, I want that path
  to run the same steps in the same order with the same cleanup on failure,
  so that dispatch keeps its existing contract.

## Requirements

Below, "the make invocation" is the new program-facing way to make a
workspace (R1) and "the retry invocation" is the new way to retry one
repository (R21). Together they're "the new invocations". "Clone retry" means
niwa's existing retry-with-backoff inside one clone, which is a different thing
from the retry invocation.

### Functional

**Making a workspace**

- **R1.** niwa provides the make invocation: from a workspace name, a list of
  one or more repositories and a folder, it does what `niwa init` followed by
  `niwa create` does today, in one invocation with one exit status.
- **R2.** Each repository is given by a clone URL in any form git accepts
  (HTTPS, SSH, scp-like `user@host:path`, or a local path). The caller may give
  a name for a repository; a repository without one is named after the last
  path segment of its URL with any trailing `.git` removed. The caller may give
  a group for a repository.
- **R3.** A repository given no group goes into one default group whose name
  the guide documents.
- **R4.** The make invocation refuses, before it writes anything, each of these
  with its own closed reason word: an empty repository list; an invalid
  workspace name; an invalid repository or group name (whether given or
  derived); two repositories with the same name; an empty URL or one that
  carries a password; a folder that holds anything; a folder inside an existing
  workspace or instance; and a workspace name already registered at a different
  root. A folder that doesn't exist yet, and an existing empty folder, are both
  accepted.
- **R5.** After a successful run the folder holds an ordinary niwa workspace: a
  workspace configuration a person can read and edit, listing each repository
  by name, URL and group; a registry entry for the name pointing at the folder;
  and one instance with every repository cloned and its content installed.
  `niwa create`, `niwa apply`, `niwa list` and `niwa destroy` work on it as on
  any hand-made workspace.
- **R6.** The make invocation runs the same way for a person at a terminal.
  Without the stream (R7) it writes progress as text to standard error,
  nothing to standard output, and exits with the same statuses (R16). Run by
  hand with the same inputs, it writes the same workspace configuration and
  registry entry and clones the same repositories as a run that asked for the
  stream.
- **R7.** The new invocations never read standard input and never let git or
  SSH prompt for a credential, passphrase or host key. A clone that would have
  prompted fails and is reported like any other failed clone.

**Progress stream**

- **R8.** When the caller asks for it, each new invocation writes a stream to
  standard output in JSON Lines: each line is one whole document whose first
  key is `schema`. Progress lines use the kind `niwa.create.progress/v1`
  reserved in the program-results guide. Nothing else goes to standard output;
  text for a person stays on standard error.
- **R9.** The stream reports each step as it starts and as it finishes, by a
  step word from a closed, documented set. For the make invocation the steps
  cover writing the configuration, registering the workspace, cloning the
  repositories, and installing content. There's no closing step line: the final
  line (R13) marks the end.
- **R10.** Before any clone starts, the stream lists every repository the run
  will clone, by name, so a reader can draw a row for each.
- **R11.** For each repository the stream reports when its clone starts and how
  it ends, by an outcome word. The outcome words are one closed, documented set
  shared by progress lines and the final result, and hold at least `cloned` and
  `failed`. A `failed` outcome carries a reason word (R18) and may carry a
  one-line `detail` that is display text only and never part of the contract.
- **R12.** Each progress line names its step and, when it concerns one
  repository, that repository's name. A reader never relies on line order across
  repositories: one repository's lines appear in the order its events happened,
  and different repositories' lines may interleave.
- **R13.** The last line is never a progress line. It's the final result or a
  `niwa.refusal/v1`. The final result is a new schema-first kind, not
  `niwa create --json`'s `{name, number, path}`. For the make invocation it
  names the workspace, its folder, the instance, the instance's folder, and
  every repository with its outcome and, for a failure, its reason word.
- **R14.** Each line is written whole and flushed when written, so a reader
  sees it while the run continues.
- **R15.** A usage error (an unknown option, a missing argument) is found before
  the stream starts: standard output stays empty, standard error carries the
  message, and the exit status is the usage status. Any other refusal is one
  `niwa.refusal/v1` line, either alone (found before any work) or after
  progress lines (found during the run).

**Clone failures and exit status**

- **R16.** The new invocations use four exit statuses, each distinct from the
  others: success; incomplete workspace (made, with at least one repository not
  cloned); refusal; and usage error. Success, refusal and usage error keep the
  values niwa's other program-facing commands use; the incomplete status gets a
  value of its own that the guide documents.
- **R17.** In the make invocation, a failed clone doesn't stop the others. Every
  other repository still clones, and content is installed for each repository
  that cloned. When at least one clone failed, including when every clone
  failed, the instance is kept, its state file is written with each failed
  repository recorded as not cloned, the final line is the final result, and the
  exit status is the incomplete status.
- **R18.** Reason words form a closed, documented set that holds at least three
  words: one for a repository the caller can't reach, meaning "not found or no
  access" because forges often report both the same way; one for a network
  failure; and one for anything else. The required mapping: a clone of a local
  path or `file://` URL that doesn't exist, and an HTTPS clone the server answers
  with not found, unauthorized or forbidden, get the can't-reach word; an HTTPS
  clone whose host can't be resolved or refuses the connection gets the network
  word; a clone that would have prompted (R7) gets the can't-reach word. Over
  SSH the can't-reach and network words are best effort, and the anything-else
  word is a correct answer for any SSH failure.
- **R19.** A failure other than a clone failure (writing the configuration,
  registering, installing content), and any refusal found after work started,
  ends the run with a refusal line and the refusal status. niwa then removes
  everything the run wrote: the folder is as it was before the run (removed if
  the run created it), and the registry has no entry the run added.
- **R20.** A kept incomplete instance shows in `niwa list`, is removed by
  `niwa destroy`, and counts as a person-made instance: `niwa reap` leaves it in
  place, as it does every person-made instance.

**Retrying a repository**

- **R21.** niwa provides the retry invocation: it names a workspace instance the
  way the make invocation's final result named it, and one repository by the
  name the stream used.
- **R22.** A retry clones that repository, installs its content, and records it
  as cloned in the instance's state file. It doesn't fetch, pull, rewrite or
  re-run setup for any other repository: their directories are left
  byte-identical and their remotes aren't contacted. Instance-level files that
  niwa generates and that list repositories may be rewritten, and must then match
  what a run that cloned every repository would have written.
- **R23.** A retry ends in a final result of its own kind or in a refusal. The
  final result lists every repository in the instance as cloned or not, with a
  reason word for the retried repository if it failed again. The exit status is
  success when every repository in the instance is now cloned, and the
  incomplete status otherwise (the retried repository failed again, or another
  repository is still not cloned). A retry that fails again leaves the instance
  in place with the repository still recorded as not cloned.
- **R24.** A retry is refused, with its own closed reason word and nothing
  changed, when the instance doesn't exist, when the workspace doesn't list the
  repository, and when the repository is already cloned.

**Display text and documentation**

- **R25.** Display text in the stream (a repository name, a folder, a `detail`)
  has control characters and terminal escape sequences removed, as niwa's other
  program-facing output does, and a `detail` never carries a password or token
  that appeared in git's output.
- **R26.** The program-results guide documents the stream kind, the two
  final-result kinds, the closed step, outcome and reason word sets, the four
  exit statuses, the refusal reasons, the versioning rule (R30), and the reader
  rules: the last line decides; a progress line as the last line means the
  stream was cut off and the outcome is unknown; standard output is empty on a
  usage error; unknown fields are ignored.
- **R27.** `internal/clidoc` holds the same kinds, words and exit statuses as the
  guide, and a test fails when the two disagree on any of them, including every
  new closed set.

### Non-functional

- **R28.** Every existing command's standard output, standard error, exit codes
  and failure handling are unchanged for callers that don't use the new
  invocations. That includes `niwa create --json`'s object, its empty standard
  output on a failure, and `niwa create`'s cancel-and-remove handling of a
  failed clone.
- **R29.** All new behaviour is opt-in and off on niwa's background-session
  provisioning (the instance hook and dispatch). That path passes none of the
  new options, runs the same steps in the same order, keeps its clone retry
  timing, and still removes the instance on any failure.
- **R30.** The progress kind and both final-result kinds are versioned the way
  niwa's other parseable outputs are. The version is part of `schema`; adding a
  field or a word keeps it; removing or changing the meaning of one bumps it.

## Acceptance Criteria

Fixtures are local: repositories are bare git repositories under a temporary
folder, given by local path or `file://` URL. A repository that "can't be
reached" is a path where no repository exists. Words are compared against the
documented sets, never against message text.

**Making a workspace**

- [ ] The make invocation with the stream, a name, three repository fixtures and a
      folder that doesn't exist exits with the success status. Its last line has
      the make final-result kind and names the workspace, the folder, the
      instance and the instance's folder, with all three repositories `cloned`.
- [ ] In that run every standard output line parses as JSON with `schema` first;
      every line but the last has kind `niwa.create.progress/v1`; every step,
      outcome and reason word is in its documented set; the repository list line
      comes before the first clone-start line; each repository has a start line
      and an end line naming it; and for each repository its start line comes
      before its end line.
- [ ] The same run with an existing empty folder also succeeds.
- [ ] After a successful run, the workspace configuration lists each repository
      with its name, URL and group; a repository given no group is in the
      documented default group; a repository given no name has the last URL
      segment without `.git` (checked for an HTTPS, an scp-like SSH and a local
      URL); the registry has an entry for the name pointing at the folder; and
      `niwa list`, `niwa apply`, `niwa create` (a second instance) and
      `niwa destroy` each succeed on it.
- [ ] A repository fixture whose clone is held until the test releases it shows
      its start line on standard output before it is released.
- [ ] The make invocation without the stream, run with the same inputs into a
      second folder, writes nothing to standard output, exits with the success
      status, and leaves a workspace configuration identical to the stream run's
      except for paths that name the folder, with the same repositories cloned.
- [ ] With standard input left open and never written, the make invocation
      finishes without waiting on it when one repository is an HTTPS URL on a
      local test server that answers every request with 401; that repository is
      `failed` with the can't-reach reason word.

**Refusals and usage errors**

- [ ] Each of these ends in exactly one standard output line, a
      `niwa.refusal/v1` with its documented reason word, the refusal status,
      an unchanged folder and an unchanged registry: an empty repository list;
      an invalid workspace name; an invalid repository name; two repositories
      with the same name; a URL with a password; a folder holding one file; a
      folder inside an existing instance; and a name registered at another root.
- [ ] An unknown option leaves standard output empty and exits with the usage
      status.
- [ ] A run whose content step fails for a cloned repository ends in a
      `niwa.refusal/v1` line after progress lines, exits with the refusal status,
      and leaves the folder as it was before the run and the registry without
      the name.

**Clone failures**

- [ ] With one of the three fixtures unreachable, the stream reports that
      repository `failed` with the can't-reach reason word, reports the other two
      `cloned`, and ends in the make final result listing all three outcomes. The
      exit status is the incomplete status, which differs from the success,
      refusal and usage statuses. The two that cloned have their content
      installed.
- [ ] An HTTPS URL on a local port with no listener gets the network reason word.
- [ ] With all three fixtures unreachable, the run ends in a final result with
      three `failed` outcomes and the incomplete status, and the instance is kept.
- [ ] A `detail` from a failing fixture whose git output holds a terminal escape
      sequence and a token-bearing URL contains neither.
- [ ] After a run with one failed clone, `niwa list` shows the instance, its state
      file records the failed repository as not cloned, `niwa reap` leaves it in
      place, and `niwa destroy` removes it.

**Retry**

- [ ] After the one-failure run, the test creates the missing fixture and makes
      the other two fixtures unreadable, then runs the retry invocation for the
      failed repository. It exits with the success status, its last line has the
      retry final-result kind with all three repositories cloned, the state file
      records the repository as cloned, and the other two repositories' working
      trees and `.git` directories are byte-identical to before the retry.
- [ ] After that retry, the instance's generated files match those of a run where
      all three cloned the first time, apart from paths and timestamps.
- [ ] A retry whose fixture is still missing ends in a final result with the
      can't-reach reason word and the incomplete status, and the state file still
      records the repository as not cloned.
- [ ] With two failed repositories, retrying one that now clones exits with the
      incomplete status and its final result lists the other as not cloned.
- [ ] A retry for an already cloned repository, for a name the workspace doesn't
      list, and for an instance that doesn't exist each end in one
      `niwa.refusal/v1` line with its documented reason word and the refusal
      status, and change nothing on disk.

**Unchanged behaviour and documentation**

- [ ] `niwa init`, `niwa create` and `niwa create --json`, each run before and
      after the change with the same arguments, fixtures and paths and with
      standard error not a terminal, give byte-identical standard output,
      byte-identical standard error and the same exit codes, both when every
      clone succeeds and when one fails (the instance is removed and standard
      output is empty under `--json`).
- [ ] A test shows the background-session provisioning path calls the create
      pipeline with every new option at its default, and the existing dispatch
      and instance-hook tests pass unchanged, including a provisioning run with a
      failing clone that removes the instance.
- [ ] The program-results guide and `internal/clidoc` list the progress kind, both
      final-result kinds, every step, outcome and reason word, the four exit
      statuses and the refusal reasons, and the guide states the versioning rule
      and the reader rules; the binding test fails when any of these is added to
      one side and not the other.

## Out of Scope

- Any change to `niwa init`, `niwa create` or `niwa create --json` output, exit
  codes or failure handling for callers who don't use the new invocations.
- Any change to what niwa's background-session provisioning runs or in what
  order.
- The general case of half-provisioned instances that `niwa list` and
  `niwa reap` can't see after a failed or interrupted create (#303, #516). This
  feature writes state for its own kept instances; it doesn't fix the others.
- The race between concurrent unnamed creates over instance names (#548), and
  provisioning speed and mirrors (#567, #571). They touch the same code but are
  separate problems.
- What `niwa apply` does with an instance whose repository isn't cloned. It
  behaves as it does today.
- Two retries of the same instance at once.
- Progress for niwa's other long-running commands, such as `niwa apply` and
  `niwa dispatch`. They can adopt the same form later.
- Keeping going after a failure other than a clone.
- Per-repository options beyond name, URL and group (branch, depth, settings),
  and adding or removing repositories in an existing workspace.
- Telling "not found" apart from "no access" where the forge itself reports
  them the same way.
- Any particular front end.

## Known Limitations

- Over SSH, a missing repository and one the key can't read produce the same
  git error, and today that text is mostly filtered out before niwa sees it.
  The stream may give the anything-else word where a person would have
  recognised the cause.
- If the process is killed mid-run, the stream simply stops; the reader sees a
  progress line last and must treat the outcome as unknown. What's left on disk
  then is the general case #303 and #516 describe.
- `niwa reap` never removes a person-made instance, complete or not, so a kept
  incomplete instance stays until `niwa destroy` removes it.

## Decisions and Trade-offs

- **One invocation, not two steps.** A program gets one stream, one final
  result and one exit status for the whole job. Keeping init and create as two
  steps would give two streams and two exits for the program to stitch
  together. The design may still build the one invocation from the two
  commands' code.
- **Keep-going is opt-in and confined to the make invocation.** Changing
  `niwa create`'s default would break people and scripts that rely on a failed
  create leaving nothing behind, and would change what background-session
  provisioning does.
- **Only clone failures keep a workspace.** A clone failure is the one a person
  fixes outside niwa (access, network) and then retries. Any other failure
  rolls the run back, so a refusal always means nothing was made.
- **An incomplete workspace has its own exit status, and its last line is a
  result, not a refusal.** The workspace exists and the result names it; a
  refusal would tell the program nothing was made. A status of its own lets a
  program branch without reading the stream.
- **A new final-result kind, not create's `--json` object.** The existing object
  has no `schema` key, so a reader can't tell it from progress by kind, and
  adding one would change what existing callers see.
- **A kept incomplete instance counts as person-made.** Reap removes only
  ephemeral and dispatch-made instances. Giving it a rule for incomplete
  instances is a separate change; writing state is what makes the instance
  visible to list, destroy and reap.
- **No access check before cloning is required.** Classifying the clone's own
  failure meets the acceptance; the design may add a check if it improves the
  reason words without changing the default path.
- **An empty existing folder is accepted.** `niwa init` refuses any existing
  path; a program usually has its user pick a folder first.
- **Order of delivery.** A caller needs the stream first to show progress, so
  the plan lands the stream for a successful run before keep-going and before
  retry.
- **Left to the design.** The stream's exact fields; the step, outcome and
  reason words; the default group's name; the final-result kinds' names; the
  incomplete status's value; how the repository list, names and groups are
  passed; and the two invocations' syntax.
