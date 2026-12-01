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
  while the other two finish cloning, and a non-zero exit, so that I can tell
  my user exactly which repository needs access and keep what was made.
- As the same author, after my user is granted access, I want to retry that
  one repository in the existing workspace, so that it clones without the
  other two being fetched or touched again.
- As a developer at a terminal, or as the owner of a script that runs
  `niwa init`, `niwa create` or `niwa create --json`, I want the same output,
  the same exit codes and the same failure handling as before, so that
  nothing I rely on breaks.
- As a maintainer of niwa's background-session provisioning, I want that path
  to run the same steps in the same order with the same cleanup on failure,
  so that dispatch keeps its existing contract.

## Requirements

### Functional

**Making a workspace**

- **R1.** niwa provides a program-facing way to make a workspace from a
  workspace name, a list of one or more repositories and a folder, doing what
  `niwa init` followed by `niwa create` does today, in one invocation with one
  progress stream and one exit status.
- **R2.** Each repository in the list is given by its clone URL (HTTPS or SSH
  form). The caller may give a name for a repository; a repository without one
  gets a name niwa derives from its URL by a documented rule. Names must be
  unique within the workspace; a duplicate or invalid name is refused before
  anything is written, with a closed reason word.
- **R3.** The caller doesn't have to name groups. When it names none, niwa
  places every repository in one default group whose name is documented.
- **R4.** The folder may not exist yet, or may exist and be empty. A folder that
  holds anything else, a folder inside an existing workspace or instance, and a
  workspace name already registered at a different root are each refused before
  anything is written, each with its own closed reason word.
- **R5.** After a successful run the folder holds an ordinary niwa workspace: a
  workspace configuration a person can read and edit, listing each repository
  by name, URL and group; a registry entry for the name; and one instance with
  every repository cloned. `niwa create`, `niwa apply`, `niwa list` and
  `niwa destroy` work on it as on any hand-made workspace.
- **R6.** The same invocation is documented for a person and can be run by hand
  with the same result.

**Progress stream**

- **R7.** When the caller asks for it, the invocation writes a stream to
  standard output in JSON Lines: each line is one whole document whose first
  key is `schema`. Progress lines use the kind `niwa.create.progress/v1`
  reserved in the program-results guide. Nothing else is written to standard
  output; text for a person stays on standard error.
- **R8.** The stream reports each step of making the workspace as it starts and
  as it finishes, by a step word from a closed, documented set. The steps cover
  setting up the workspace (configuration written, registered) and making the
  instance (repositories known, each clone, content installed, done).
- **R9.** Before any clone starts, the stream reports the full list of
  repositories by name, so a reader can draw a row for each.
- **R10.** For each repository the stream reports when its clone starts and
  how it ends, by an outcome word from a closed, documented set. A failed clone
  carries a reason word from a closed, documented set and may carry a one-line
  `detail` that is display text only, scrubbed of credentials and control
  characters, and never part of the contract.
- **R11.** Each progress line names its step and, where it concerns one
  repository, that repository's name, so a reader never relies on line order
  across repositories. Lines for one repository appear in the order the events
  happened; lines for different repositories may interleave.
- **R12.** Each line is written whole and flushed as it is written, so a reader
  sees it as soon as the event happens.
- **R13.** The last line is never a progress line. It is either the run's final
  result or a `niwa.refusal/v1`. A refusal found before any work starts is a
  single refusal line. The final result is a new schema-first kind (it is not
  `niwa create --json`'s `{name, number, path}`), naming the workspace, its
  folder, the instance and its folder, and each repository's outcome.

**Clone failures**

- **R14.** On this path only, a failed clone doesn't stop the others: every
  other repository still clones, and the later steps run for the repositories
  that cloned.
- **R15.** When at least one clone failed, the instance is kept, its state is
  written with each failed repository recorded as not cloned, and the run exits
  non-zero with an exit status distinct from success. The final line names each
  failed repository and its reason word.
- **R16.** A kept instance with a failed clone shows in `niwa list`, can be
  removed by `niwa destroy`, and is treated by `niwa reap` exactly as a complete
  instance of the same kind would be.
- **R17.** The reason words separate, at least, a repository the caller can't
  reach (not found or no access, which a forge often reports the same way), a
  network failure, and any other failure. The guide says which distinctions
  are best effort.

**Retrying one repository**

- **R18.** A program can retry one named repository in an existing workspace
  instance, naming the repository the same way the progress stream named it.
- **R19.** A retry clones only that repository and installs only its own
  content. It doesn't fetch, pull, reinstall or re-run setup for any other
  repository; workspace files that list repositories may be refreshed.
- **R20.** A retry reports progress in the same stream form and ends in a final
  result or a refusal. On success the instance is the same as a first run that
  had succeeded, and its state records the repository as cloned.
- **R21.** Retrying a repository that already cloned, or a name the workspace
  doesn't list, is answered with a closed word and changes nothing.

**Documentation**

- **R22.** The program-results guide documents the stream, the final-result
  kind, the closed step, outcome and reason word sets, the exit statuses, the
  refusal reasons, and the reader rules: the last line decides; a progress line
  as the last line means the stream was cut off and the outcome is unknown;
  standard output may be empty on a usage error; unknown fields are ignored.
- **R23.** `internal/clidoc` holds the same kinds and words as the guide, and a
  test fails when the two disagree, for every new closed set as well as for
  kinds and reason words.

### Non-functional

- **R24.** Every existing command's standard output, standard error, exit codes
  and failure handling are unchanged for callers that don't ask for the new
  path, including `niwa create --json`'s object and its empty standard output on
  a refusal, and `niwa create`'s cancel-and-remove handling of a failed clone.
- **R25.** All new behaviour is opt-in and off on niwa's background-session
  provisioning (the instance hook and dispatch). That path runs the same steps
  in the same order, keeps its retry timing, and still removes the instance on
  any failure.
- **R26.** The progress kind and the final-result kind are versioned the way
  niwa's other parseable outputs are: adding a field or a word keeps the
  version; removing or changing one bumps it.
- **R27.** Display text carried in the stream (a repository name, a folder, a
  `detail`) passes the same cleaning niwa applies to its other program-facing
  output.

## Acceptance Criteria

- [ ] A test program makes a workspace from a name, three repository URLs and an
      empty folder with one invocation, and reads, by parsed fields only, a step
      line for each step, the list of three repositories before any clone, a
      start and an end line for each repository, and a final line whose kind is
      the new result kind and whose fields name the workspace, its folder, the
      instance and its folder.
- [ ] In that run every standard output line parses as JSON with `schema` as its
      first key, and no line other than the last has a kind other than
      `niwa.create.progress/v1`.
- [ ] With one of the three repositories unreachable by the caller, the stream
      reports that repository failed with a reason word from the documented set,
      the other two report cloned, the final line lists all three outcomes, and
      the exit status is non-zero and differs from the success status.
- [ ] After that run, `niwa list` shows the instance and its state file records
      the failed repository as not cloned.
- [ ] After that run, `niwa destroy` removes the instance, and `niwa reap` treats
      it as it would a complete instance of the same kind.
- [ ] After access is granted, retrying the failed repository by the name the
      stream used clones it, the stream ends in a final result, the exit status
      is success, and the other two repositories' directories show no fetch, no
      pull and no rewritten content during the retry.
- [ ] Retrying a repository that already cloned, and retrying a name the
      workspace doesn't list, each end in a documented word and change nothing on
      disk.
- [ ] Making a workspace in a folder that holds a file, in a folder inside an
      existing instance, under a name registered at another root, and with two
      repositories given the same name, each end in a single refusal line with its
      documented reason word, and nothing is left on disk or in the registry.
- [ ] A workspace made this way can be reproduced by a person running the same
      documented invocation by hand, and `niwa create` makes a second instance of
      it.
- [ ] `niwa init`, `niwa create` and `niwa create --json`, run with the same
      arguments before and after the change, give byte-identical standard output
      and the same exit codes, including a run where one clone fails (the
      instance is removed and stdout is empty under `--json`).
- [ ] An instance made through the background-session provisioning path, with
      and without a failing clone, runs the same steps in the same order and
      leaves the same result as before the change.
- [ ] The program-results guide and `internal/clidoc` list the progress kind,
      the final-result kind, and every new step, outcome and reason word, and the
      test that binds them fails when a word is added to one and not the other.

## Out of Scope

- Any change to `niwa init`, `niwa create` or `niwa create --json` output, exit
  codes or failure handling for callers who don't ask for the new path. Their
  behaviour is the contract people and scripts rely on.
- Any change to what niwa's background-session provisioning runs or in what
  order.
- The general case of half-provisioned instances that `niwa list` and
  `niwa reap` can't see after a failed or interrupted create (#303, #516). This
  feature writes state for its own kept instances; it doesn't fix the others.
- The race between concurrent unnamed creates over instance names (#548), and
  provisioning speed and mirrors (#567, #571). They touch the same code but are
  separate problems.
- Progress for niwa's other long-running commands, such as `niwa apply` and
  `niwa dispatch`. They can adopt the same form later.
- Keeping going after a failure other than a clone (a content or setup step
  failing). Those still end the run as they do today.
- Telling "not found" apart from "no access" where the forge itself reports
  them the same way.
- Any particular front end.

## Known Limitations

- Over SSH, a missing repository and one the key can't read produce the same
  git error, and today that text is mostly filtered out before niwa sees it.
  Reason words for SSH failures are best effort, and the stream may report the
  generic word where a person would have recognised the cause.
- If the process is killed mid-run, the stream simply stops; the reader sees a
  progress line last and must treat the outcome as unknown. What's left on disk
  then is the general case #303 and #516 describe.
- `niwa reap` never removes a person-made instance today, complete or not. A
  kept instance with a failed clone is removed by `niwa destroy`, not by reap.

## Decisions and Trade-offs

- **One invocation, not two steps.** A program gets one stream, one final
  result and one exit status for the whole job. Keeping init and create as two
  steps would give two streams and two exits and leave the program to stitch
  them together. Alternative: a repository-list option on `niwa init` plus a
  stream on `niwa create`. Rejected because the acceptance asks for progress
  "for each step" of one job; the design may still build the one invocation
  from the two commands' code.
- **Keep-going is opt-in and confined to the new path.** Changing `niwa create`'s
  default would break people and scripts that rely on a failed create leaving
  nothing behind, and would change what background-session provisioning does.
- **A new final-result kind, not create's `--json` object.** The existing object
  has no `schema` key, so a reader can't tell it from progress by kind, and
  adding one would change what existing callers see.
- **"Reachable by reap" means "the same as any instance of its kind."** Reap
  only removes ephemeral and dispatch-made instances; it never removes a
  person-made instance, complete or not. Requiring reap to remove a kept
  partial instance would add a new reap rule that this feature has no reason
  to own. Writing state is what makes the instance visible to list, destroy and
  reap alike.
- **The repository list is given at invocation, not as a hand-written config.**
  Where the list lands (a generated workspace configuration or flags) is left to
  the design; the requirement is that the result is an ordinary, editable
  workspace configuration.
- **No access pre-check is required.** Classifying the clone's own failure meets
  the acceptance; the design may add a probe if it improves the reason words
  without changing the default path.
- **An empty existing folder is accepted.** `niwa init` refuses any existing
  path; a program usually has the user pick a folder first, and the acceptance
  names "an empty folder".
- **Order of delivery.** The stream is what a caller needs first to show a page
  of progress, so the plan lands the stream for a successful run before
  keep-going and before retry.
- **Left to the design.** The stream's exact fields, the step, outcome and
  reason words, the final-result kind's name, the exit status for an incomplete
  workspace, how the repository list and names are passed, and the retry's
  invocation.
