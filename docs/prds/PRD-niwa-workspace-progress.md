---
schema: prd/v1
status: Done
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
absorbed:
  - docs/briefs/BRIEF-niwa-workspace-progress.md
---

# PRD: niwa workspace progress

## Status

Done

Absorbed [BRIEF-niwa-workspace-progress](docs/briefs/BRIEF-niwa-workspace-progress.md); carried in Absorbed Brief.

## Absorbed Brief

The feature exists because programs, not only people, now make niwa
workspaces: a desktop front end, an editor extension, a team's setup script.
The brief framed the gap as one of shape rather than capability. niwa can
already make a workspace, but only through two commands that take no list of
repositories, report progress as text for a person, end in one unversioned
object, and throw away the whole instance when one clone fails. For a
workspace with many large repositories, one missing permission costs the whole
setup. This document's Problem Statement states that in full.

The outcome it asked for is a tool that hands niwa a name, repositories and a
folder, fills a progress page from versioned fields, shows its user which
repository failed and why while the rest finish, keeps the workspace it made
where niwa can list and remove it, and later retries that one repository
alone. People, scripts and niwa's own background-session provisioning see
nothing change. That is this document's Goals. Its four journeys (a tool
making a workspace and showing progress, one repository that can't be reached,
retrying the one that failed, and nothing changing for existing callers) are
the User Stories.

Its boundary held the feature to a program-facing make, its versioned stream,
per-repository failures that don't stop the others on that path only, a kept
partial workspace niwa's own commands can see, a single-repository retry, and
documenting the new output beside niwa's other parseable results. It pushed
out any change to the existing commands' output or failure handling, any
change to background-session provisioning, the general half-provisioned case
(#303, #516), the instance-name race (#548), provisioning speed and mirrors
(#567, #571), progress for other commands, and any particular front end. Those
are this document's Requirements and Out of Scope.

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
- As the same author, when my user leaves a repository URL empty, gives two
  repositories the same name, picks a folder that isn't empty, or reuses a
  workspace name, I want one refusal line with a reason word and nothing left
  behind, so that I can show the problem next to the field that caused it.
- As the same author, when a retry fails again I want the stream to tell me
  the workspace is still there and which repositories it holds, and when the
  stream stops without a final line I want to know that the outcome is
  unknown rather than guess.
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
repository (R23). Together they're "the new invocations". "Clone retry" means
niwa's existing retry-with-backoff inside one clone, which is a different thing
from the retry invocation. "Content" is what niwa installs into a repository's
directory after cloning it (the files and setup a workspace configuration
gives that repository). "Instance-level files" are the files niwa generates at
the instance root, outside every repository's directory.

### Functional

**Making a workspace**

- **R1.** niwa provides the make invocation: from a workspace name, a list of
  one or more repositories and a folder, it does what `niwa init` followed by
  `niwa create` does today, in one invocation with one exit status.
- **R2.** Each repository is given by a clone URL in any form git accepts
  (HTTPS, SSH, scp-like `user@host:path`, or a local path). Credentials reach
  git the way they do today (git's credential helpers, the SSH agent); the new
  invocations add no way to pass them. The caller may give a name and a group
  for a repository. A repository given no name is named by this rule: take the
  URL's path (for an scp-like URL, the text after the first `:`), drop trailing
  `/` characters, keep the text after the last `/`, and drop a trailing `.git`.
  So `https://host/org/repo.git`, `git@host:org/repo.git`, `git@host:repo.git`
  and `/srv/git/repo/` are all named `repo`.
- **R3.** A repository given no group goes into one default group whose name
  the guide documents.
- **R4.** The make invocation refuses, before it writes anything, each of these
  cases, each with a reason word of its own: an empty repository list; an
  invalid workspace name; an invalid repository name or group name, whether
  given or derived; two repositories with the same name, whether given or
  derived; an empty URL; a URL that carries a password; a folder path holding a
  control character; a folder that holds anything; a folder inside an existing
  workspace or instance; and a workspace name already registered at a
  different root. A folder that doesn't exist yet, and an existing empty
  folder, are both accepted. Any other URL that can't be cloned isn't refused:
  it's a failed clone (R19).
- **R5.** After a successful run the folder holds an ordinary niwa workspace: a
  workspace configuration a person can read and edit, listing each repository
  by name, URL and group; a registry entry for the name pointing at the folder;
  and one instance with every repository cloned and its content installed.
  `niwa create`, `niwa apply`, `niwa list` and `niwa destroy` work on it as on
  any hand-made workspace.
- **R6.** The make invocation runs the same way for a person at a terminal.
  Without the stream (R8) it writes progress as text to standard error,
  writes nothing to standard output, reports a refusal as a message on
  standard error, and exits with the statuses R18 lists. Run by hand with the
  same inputs, it writes the same workspace configuration and registry entry
  and clones the same repositories as a run that asked for the stream.
- **R7.** The new invocations never read standard input and turn off git's
  terminal prompt and SSH's interactive prompts (passphrase, host key) for
  every clone. A clone that would have prompted fails and is reported like any
  other failed clone.

**Progress stream**

- **R8.** When the caller asks for it, each new invocation writes a stream to
  standard output in JSON Lines: each line is one whole document whose first
  key is `schema`. Progress lines use the kind `niwa.create.progress/v1`
  reserved in the program-results guide. Nothing else goes to standard output;
  text for a person stays on standard error.
- **R9.** The stream reports each step with a start line and a finish line, by
  a step word from a closed, documented set. The make invocation's steps are
  writing the configuration, registering the workspace, cloning the
  repositories, and installing content. The retry invocation's steps are
  cloning the repository, installing its content, and writing the
  instance-level files. Every step that starts gets a finish line before the
  final line; the finish line says whether the step succeeded, and a cloning
  step in which some clones failed finishes as succeeded. There's no closing
  step line: the final line (R14) marks the end.
- **R10.** Before any clone starts, the stream lists every repository the run
  will clone, by name, so a reader can draw a row for each. For a retry, that's
  the one retried repository.
- **R11.** For each repository the run clones, the stream reports when its
  clone starts and how it ends, by an outcome word.
- **R12.** Outcome words are one closed, documented set shared by progress
  lines and final results. It holds three outcomes: cloned; failed in this run,
  which carries a reason word (R20) and may carry a one-line `detail` that is
  display text only and never part of the contract; and not cloned and not
  tried in this run, which carries no reason word and appears only in a retry's
  final result.
- **R13.** Each progress line names its step and, when it concerns one
  repository, that repository's name. A reader never relies on line order across
  repositories: one repository's lines appear in the order its events happened,
  and different repositories' lines may interleave.
- **R14.** The last line is never a progress line. It's a final result or a
  `niwa.refusal/v1`. Final results are new schema-first kinds, one for each new
  invocation, not `niwa create --json`'s `{name, number, path}`. The make final
  result names the workspace, its folder, the instance, the instance's folder,
  and every repository with its outcome and, for a failure, its reason word.
- **R15.** Each line is written whole and flushed when written, so a reader
  sees it while the run continues.
- **R16.** A usage error (an unknown option, a missing argument) is found before
  the stream starts: standard output stays empty, standard error carries the
  message, and the exit status is the usage status.
- **R17.** Any other refusal is one `niwa.refusal/v1` line, alone when found
  before any work and after progress lines when found during the run.

**Clone failures and exit status**

- **R18.** The new invocations use four exit statuses, each distinct from the
  others: success; incomplete workspace (made, with at least one repository not
  cloned); refusal; and usage error. Success, refusal and usage error keep the
  values niwa's other program-facing commands use. The incomplete status gets a
  value of its own, which the guide documents.
- **R19.** In the make invocation, a failed clone doesn't stop the others. Every
  other repository still clones, and content is installed for each repository
  that cloned. When at least one clone failed and nothing else failed,
  including when every clone failed, the instance is kept, its state file
  records each failed repository as not cloned, the workspace configuration and
  registry entry stay, the final line is the make final result, and the exit
  status is the incomplete status.
- **R20.** Reason words are a closed, documented set holding at least three
  words: can't reach, meaning "not found or no access", because forges often
  report both the same way; network; and anything else. The required mapping:
  - can't reach: a local path or `file://` URL where nothing exists; an HTTPS
    clone the server answers with 401, 403 or 404; an HTTPS clone that would
    have prompted for a credential.
  - network: an HTTPS clone whose host doesn't resolve or refuses the
    connection.
  - anything else: a local path that exists but isn't a git repository, and
    every case not listed here.

  Over SSH every failure, prompting included, may get the anything-else word;
  can't reach and network are best effort there.
- **R21.** In the make invocation, a failure other than a clone failure
  (writing the configuration, registering, installing content), and any refusal
  found after work started, ends the run with a refusal line and the refusal
  status, even when a clone also failed. niwa then removes everything the run
  wrote: the folder is as it was before the run (removed if the run created
  it), and the registry has no entry the run added.
- **R22.** A kept incomplete instance shows in `niwa list`, is removed by
  `niwa destroy`, and counts as a person-made instance: `niwa reap` leaves it in
  place, as it does every person-made instance.

**Retrying a repository**

- **R23.** niwa provides the retry invocation: it names a workspace instance the
  way the make final result named it, and one repository by the name the stream
  used.
- **R24.** A retry clones that repository, installs its content, rewrites the
  instance-level files, and records the repository as cloned in the instance's
  state file. It doesn't fetch, pull, rewrite, or install content or run setup
  for any other repository: their directories are left byte-identical and their
  remotes aren't contacted. The rewritten instance-level files match, apart from
  paths and timestamps, what a make run that cloned every repository the first
  time would have written.
- **R25.** A retry ends in the retry final result or a refusal. The retry final
  result lists every repository in the instance with its outcome (R12). Its exit
  status is success when every repository in the instance is then cloned, and
  the incomplete status otherwise (the retried repository failed again, or
  another repository is still not cloned).
- **R26.** A retry whose clone fails again leaves the instance in place, removes
  any partial directory for the repository, and keeps it recorded as not cloned.
  A retry that fails any other way (installing its content, writing files) ends
  in a refusal line with the refusal status, and takes back what it wrote: the
  retried repository's directory is removed, the instance's files outside the
  repositories that niwa changed are as they were before the retry, and the
  repository stays recorded as not cloned. A file something other than niwa
  added, changed or removed during the retry is left as it is and named on
  standard error, and so is one niwa can't tell about, such as a setup script's.
  Two failures take nothing back when no other step fails: delivering niwa's
  own plugin or its launch plugin list, after which the repository is recorded
  as cloned, and saving the instance's record. A retry never removes an
  instance.
- **R27.** A retry is refused, with nothing changed, in each of these cases,
  each with a reason word of its own: the instance doesn't exist; the workspace
  doesn't list the repository; the repository is already cloned.

**Display text and documentation**

- **R28.** A `detail` has control characters and terminal escape sequences
  removed, as niwa's other program-facing output does, and never carries the
  user-information part (`user:secret@`) of a URL that appeared in git's output.
  Repository and group names and folder paths can't hold control characters
  (R4).
- **R29.** The program-results guide documents the stream kind, both
  final-result kinds, the closed step, outcome and reason word sets, the four
  exit statuses, the refusal reasons, the versioning rule (R33), and the reader
  rules: the last line decides; a progress line as the last line means the
  stream was cut off and the outcome is unknown; standard output is empty on a
  usage error; unknown fields are ignored.
- **R30.** `internal/clidoc` holds the same kinds, words and exit statuses as the
  guide, and a test fails when the two disagree on any of them, including every
  new closed set.

### Non-functional

- **R31.** Every existing command's standard output, standard error, exit codes
  and failure handling are unchanged for callers that don't use the new
  invocations. That includes `niwa create --json`'s object, its empty standard
  output on a failure, and `niwa create`'s cancel-and-remove handling of a
  failed clone.
- **R32.** All new behaviour is opt-in and off on niwa's background-session
  provisioning (the instance hook and dispatch). That path passes none of the
  new options, runs the same steps in the same order, keeps its clone retry
  timing, and still removes the instance on any failure.
- **R33.** The progress kind and both final-result kinds are versioned the way
  niwa's other parseable outputs are. The version is the `/v<N>` suffix of
  `schema`; adding a field or a word keeps it; removing or changing the meaning
  of one bumps it.

## Acceptance Criteria

Fixtures are local: repositories are bare git repositories under a temporary
folder, given by local path or `file://` URL, and HTTPS cases use a test server
on a local port. A repository that "can't be reached" is a path where nothing
exists. Words and statuses are compared against the documented sets and values,
never against message text. Before-and-after comparisons use output recorded
from the niwa release before the change.

**Making a workspace**

- [ ] The make invocation with the stream, a name, three repository fixtures and a
      folder that doesn't exist exits with the success status. Its last line has
      the make final-result kind and names the workspace, the folder, the
      instance and the instance's folder, with all three repositories cloned, and
      each repository's directory holds its installed content.
- [ ] In that run every standard output line parses as JSON with `schema` first,
      and every `schema` value ends in `/v1`; every line but the last has kind
      `niwa.create.progress/v1`; every step, outcome and reason word is in its
      documented set; each of the four make steps has a start line and then a
      finish line saying it succeeded; the last line isn't a step line; the
      repository list line comes before the first clone-start line; and each
      repository has a start line and then an end line, both naming it.
- [ ] The same run with an existing empty folder also succeeds.
- [ ] After a successful run, the workspace configuration lists each repository
      with its name, URL and group, and the registry has an entry for the name
      pointing at the folder. A repository given no group is in the documented
      default group; a repository given a name and a group has them. A
      repository given no name is named by R2's rule, checked for
      `https://host/org/repo.git`, `git@host:org/repo.git`, `git@host:repo.git`
      and `/srv/git/repo/` (all `repo`) without cloning them. `niwa list`,
      `niwa apply`, `niwa create` (a second instance) and `niwa destroy` each
      succeed on the workspace.
- [ ] A repository fixture whose clone the test holds until it releases it shows
      its start line on standard output before it's released.
- [ ] The make invocation without the stream, run with the same inputs into a
      second folder, writes nothing to standard output, writes progress text to
      standard error, exits with the success status, and leaves a workspace
      configuration identical to the stream run's except for paths that name the
      folder, with the same repositories cloned.
- [ ] With standard input left open and never written, a run where one
      repository is an HTTPS URL on a test server that asks for credentials
      finishes without waiting on input, and that repository is failed with the
      can't-reach word. A test that captures the environment the new
      invocations give git shows git's terminal prompt and SSH's interactive
      prompts are off.

**Refusals and usage errors**

- [ ] Each case R4 refuses ends in exactly one standard output line, a
      `niwa.refusal/v1` with its documented reason word, the refusal status, an
      unchanged folder and an unchanged registry, and no two cases share a reason
      word. The cases tested: an empty repository list; an invalid workspace
      name; an invalid repository name; an invalid group name; a derived name
      that's invalid; two repositories with the same given name; two URLs that
      derive the same name; an empty URL; a URL with a password; a folder path
      with a newline in it; a folder holding one file; a folder inside an
      existing workspace; a folder inside an existing instance; and a name
      registered at another root.
- [ ] An unknown option and a missing argument each leave standard output empty
      and exit with the usage status.
- [ ] Each of these ends in a `niwa.refusal/v1` line after progress lines, the
      refusal status, the folder as it was before the run and the registry
      without the name: a content step that fails for a cloned repository; the
      same content failure in a run where another repository's clone also
      failed; a registry the run can't write; and a configuration the run can't
      write because the existing empty folder is read-only. Every step that
      started has a finish line before the refusal, and the failed step's finish
      line says it failed.

**Clone failures**

- [ ] With one of the three fixtures unreachable, the stream reports that
      repository failed with the can't-reach word and the other two cloned, and
      it ends in the make final result listing all three outcomes. The exit
      status is the incomplete status, which differs from the success, refusal
      and usage statuses. The two that cloned have their content installed, and
      the workspace configuration and registry entry remain.
- [ ] Through the HTTPS test server, answers of 403 and 404 each give the
      can't-reach word; a host under `.invalid` and a local port with no listener
      each give the network word; and a local path to a directory that isn't a git
      repository gives the anything-else word.
- [ ] With all three fixtures unreachable, the run ends in a final result with
      three failures and the incomplete status, and the instance is kept.
- [ ] Given git error text holding a terminal escape sequence and a URL with
      `user:secret@` in it, the `detail` on the failed line holds neither.
- [ ] After a run with one failed clone, `niwa list` shows the instance, its state
      file records the failed repository as not cloned, `niwa reap` leaves it in
      place, and `niwa destroy` removes it.

**Retry**

- [ ] After the one-failure run, the test creates the missing fixture and makes
      the other two fixtures unreadable, then runs the retry invocation with the
      stream for the failed repository. The stream meets the shape the second
      criterion checks, with the retry's three steps and one repository; it ends in
      the retry final-result kind with all three repositories cloned; the exit
      status is success; the state file records the repository as cloned; and the
      other two repositories' working trees and `.git` directories are
      byte-identical to before the retry.
- [ ] After that retry, the instance-level files match those of a make run where
      all three cloned the first time, apart from paths and timestamps.
- [ ] A retry whose fixture is still missing ends in a retry final result with the
      can't-reach word and the incomplete status, leaves no directory for the
      repository, and the state file still records it as not cloned.
- [ ] With two failed repositories, retrying one that now clones exits with the
      incomplete status, and its final result gives the other the not-tried
      outcome with no reason word.
- [ ] A retry whose content step fails ends in a refusal line with the refusal
      status, leaves no directory for the repository, keeps it recorded as not
      cloned, and leaves the instance in place.
- [ ] A retry for an already cloned repository, for a name the workspace doesn't
      list, and for an instance that doesn't exist each end in one
      `niwa.refusal/v1` line with its own documented reason word and the refusal
      status, and change nothing on disk.

**Unchanged behaviour and documentation**

- [ ] `niwa init`, `niwa create` and `niwa create --json`, each run with the same
      arguments, fixtures and paths as recorded before the change, give
      byte-identical standard output and the same exit codes, both when every
      clone succeeds and when one fails (the instance is removed and standard
      output is empty under `--json`). Their standard error, recorded for a
      one-repository run with standard error not a terminal and durations
      masked, is byte-identical too.
- [ ] A background-session provisioning run writes no progress line on standard
      output and, with a failing clone, removes the instance. A test shows that
      path calls the create pipeline with every new option at its default, and
      the existing dispatch and instance-hook tests, clone retry timing tests
      included, pass unchanged.
- [ ] The program-results guide and `internal/clidoc` list the progress kind, both
      final-result kinds, every step, outcome and reason word, the four exit
      statuses and the refusal reasons, and the binding test fails when any of
      these is added to one side and not the other. The guide has a section for
      the reader rules and one for the versioning rule.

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
- A time limit on a clone that stalls. Clones keep today's behaviour.
- Cleaning up after a kill. A Ctrl-C or a SIGTERM behaved as one when this was
  written; since then it cleans up as a failure does (#1818).
- Progress for niwa's other long-running commands, such as `niwa apply` and
  `niwa dispatch`. They can adopt the same form later.
- Keeping going after a failure other than a clone.
- A new way to pass credentials to git.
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
- If the process is killed mid-run, the stream simply stops; the
  reader sees a progress line last and must treat the outcome as unknown. What's
  left on disk then is the general case #303 and #516 describe.
- `niwa reap` never removes a person-made instance, complete or not, so a kept
  incomplete instance stays until `niwa destroy` removes it.
- SSH prompts aren't exercised with local fixtures; the criteria check that
  the prompts are turned off rather than an SSH clone that would prompt.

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
- **Only clone failures keep a workspace, and any other failure wins.** A clone
  failure is the one a person fixes outside niwa (access, network) and then
  retries. Any other failure rolls the make run back, even when a clone also
  failed, so a refusal always means nothing was made. A retry rolls back only
  its own repository, because the instance existed before it.
- **An incomplete workspace has its own exit status, and its last line is a
  result, not a refusal.** The workspace exists and the result names it; a
  refusal would tell the program nothing was made. A status of its own lets a
  program branch without reading the stream.
- **New final-result kinds, not create's `--json` object.** The existing object
  has no `schema` key, so a reader can't tell it from progress by kind, and
  adding one would change what existing callers see.
- **A kept incomplete instance counts as person-made.** Reap removes only
  ephemeral and dispatch-made instances. Giving it a rule for incomplete
  instances is a separate change; writing state is what makes the instance
  visible to list, destroy and reap.
- **Only empty and password-carrying URLs are refused.** git accepts many URL
  forms, so niwa can't tell a bad URL from an unreachable one before trying; a
  clone failure with a reason word tells the program more than a guess would.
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
