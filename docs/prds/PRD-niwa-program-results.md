---
schema: prd/v1
status: Done
problem: |
  A program that drives sessions through niwa, such as a desktop front end, an
  editor extension or a script, has to read text written for people to learn
  what a session command did, and it can't tell "that session doesn't exist"
  from "that session is busy" except by the wording of an error. Several things
  it needs (stopping one session, seeing every session on the host, listing
  workspaces, checking a folder, cleaning up one session) have no way in at
  all, and the machine-readable outputs niwa already has don't agree on a shape.
goals: |
  A program can start, follow up, resume, stop, list, check and clean up
  sessions through niwa's own commands and read every answer, refusals
  included, in one versioned form. People at a terminal see exactly what they
  see today, and the existing machine-readable listings keep their shapes.
---

# PRD: Program-readable session results

## Status

Done

## Absorbed Brief

**Why this exists.** niwa's session commands answer in sentences written for a
person at a terminal. A program in front of niwa (a desktop front end, an
editor extension, a script running workers overnight) has to pull a session's
identity out of that prose and guess from an error's wording why a request
failed, and the wording changes whenever it's made clearer for people. Some
things such a program needs have no way in at all: stopping one session,
seeing every session on the host, listing the workspaces niwa knows, checking
a folder, and cleaning up one named session.

**The outcome a user should get.** A developer building on niwa drives the
whole life of a session through niwa's own commands and reads every answer,
refusals included, as data in one form that names its own version. A refusal
says what was asked for and why niwa said no, with a non-zero exit, the same
way everywhere. A person at a terminal sees no difference, and the developer
stops tracking niwa's wording.

**Who it serves.** The developer of a desktop front end that starts, follows
up and resumes sessions; the maintainer of an editor extension that shows
every session on the host and stops one; the author of a script that checks a
folder, runs workers unattended and cleans up after them; and, unchanged, the
person at a terminal and the scripts already parsing niwa's existing listings.

**Where it ends.** In: parseable results from dispatch, retask and resume;
stopping one session; host-wide session and workspace listings; a folder
check; single-session cleanup with an account of what was removed and kept;
one refusal shape; and one versioned form with named room for two later
additions. Out: the per-session facts read and workspace-creation progress
(room left for both), changing where niwa learns which sessions exist, launch
changes, changes to terminal text or existing parseable listings, and counting
a follow-up niwa sends as a person's activity.

## Problem Statement

niwa's session commands were written for a person at a terminal. `niwa
dispatch` prints a few lines naming the session and its instance, followed by
the commands for getting back into it. `niwa retask` and `niwa resume` answer
the same way. A person reads those lines and knows what to do next. A program
sitting in front of niwa, such as a desktop app that shows a person their
sessions, an editor extension, or a script that runs a batch of workers
overnight, can't.

That program has to pull the session's identity out of sentences. Some of the
identifiers it needs never reach the output at all: the dispatch id and the
agent aren't printed, and the short id only appears inside a hint line. When a
command refuses, the reason is a sentence on standard error and the exit code
is 1 whatever went wrong, so the program has to guess from the wording whether
the session is gone, busy or ambiguous. That wording isn't a promise. It
changes whenever someone makes it clearer for people, which is exactly when a
program matching on it breaks. The commands that already print parseable
output don't agree either: the reap verdicts and the lineage and authority
reads carry a version marker, while `niwa list --json` and the worktree listing
are bare lists, so a program can't tell which shape it's reading or when it
changed.

Other things a program needs have no way in. niwa stops a worker internally
when it hands that worker a follow-up, but nothing lets a caller ask for only
the stop. `niwa list` covers one workspace's instances, so a program that shows
the whole host has to find every workspace itself. Nothing lists the
workspaces niwa knows on the machine, and nothing answers whether a folder
holds a valid workspace. And there's no way to clean up one named session's
instance and records on request: `niwa reap` only reclaims an instance once its
session has already been deleted.

So anyone building on niwa either reimplements parts of it, reading its stores
and the agent's files directly, or ships an integration that breaks on the next
release.

## Goals

A developer building a program on niwa can drive the whole life of a session
through niwa's commands: start it, send it a follow-up, bring it back, stop it,
list it beside every other session on the host, and clean it up when it's done.
Each answer comes back in one parseable form that names its own version, so the
program knows what it's reading and can tell when that changes.

When something goes wrong, the program gets a refusal it can branch on: what
was asked for, a stable reason, and a non-zero exit. A session or folder that
doesn't exist is answered the same way by every command.

People at a terminal see no difference. The text they read today, the refusal
wording and the exit codes stay exactly as they are, and a program gets the
parseable form only when it asks for it.

## User Stories

**A desktop front end starts and follows up a session.** As the developer of a
desktop app where a person picks a workspace, types a task and watches the
session run, I want dispatch, retask and resume to hand back the session's
identity as data, so that the app can start a session, send it a follow-up and
bring it back after its instance is gone without ever reading a sentence to
find out what happened.

**An editor extension shows every session on the host and stops one.** As the
maintainer of an editor extension with a panel of the machine's sessions, I
want one listing of every session across every workspace niwa knows, each
tagged with its workspace, plus a listing of the workspaces with their paths
and repository and instance counts, so that the panel shows the whole host.
When the person clicks stop, I want niwa to stop that session alone while the
others keep running.

**A script checks a folder and cleans up after a finished session.** As the
author of a script that prepares work in a folder and tidies up later, I want
to ask niwa whether a folder holds a valid workspace and get a parseable yes or
a parseable refusal naming the folder, and once a session's work is merged I
want to clean up that one session and read back what was removed and what was
kept, so that the script never touches another session or guesses at the
outcome.

**An overnight batch runs unattended.** As the author of a script that
dispatches a dozen workers before leaving for the night, I want each detached
dispatch to hand back the new session's identity, and a dispatch the script
mistakenly asked to attach to be refused before it creates anything, so that in
the morning the script can list, stop and clean up each worker by the identity
it recorded.

**A program asks about something that isn't there.** As any of these
developers, holding a stale identifier after a person deleted a session by
hand, I want stop, follow-up and cleanup requests for it to come back as the
same parseable refusal naming the session, with a non-zero exit, so that my
program marks the entry gone instead of showing an error nobody understands.

**A person at a terminal and an existing integration see nothing new.** As a
person who runs niwa by hand, or the author of a script that already parses
`niwa list --json`, I want every command I use today to print what it prints
today, so that this feature costs me nothing.

## Requirements

### Terms

These terms carry the requirements below.

- **Session record**: niwa's per-session record in a workspace, one per
  session, naming its instance. `niwa reap` and `niwa list` read these today.
- **Launch record**: the record niwa writes when it dispatches a session, which
  `niwa resume` uses to bring the session back.
- **Exists**: whether the agent still holds the session, by the rule `niwa
  reap` uses today, per agent. For Claude Code, the agent still lists the
  session; for Codex, the session showed activity within the idle grace. An
  agent niwa can't read gives "can't tell", never "exists".
- **Running**: for Claude Code, the session exists and the agent reports a
  live process for it, whether it's mid-turn, idle or waiting on a person; a
  session that exists with no live process is **stopped**. Codex reports no
  process niwa can read, so a Codex session counts as running for as long as it
  exists.
- **Unpushed work**: any loss `niwa destroy`'s check reports before removing an
  instance today: uncommitted or untracked changes, commits no remote holds,
  local-only or unlanded branches, stashes, detached commits, work in linked
  worktrees, and any branch or repository the check couldn't verify.
- **Settle bound**: the time retask waits for a stop to take effect today (15
  seconds).
- **Workspace in scope**: the workspace a command acts on. It's the workspace
  the caller names explicitly, by its root path or registry name through a flag
  the design names, or, when none is named, the workspace that contains the
  current directory.
- **Instance**: a directory directly under a workspace root that carries niwa's
  instance record, the same rule `niwa list` uses today.

### Functional: the shared form

- **R1. One versioned form.** Every parseable result this PRD adds, success
  and refusal alike, is a single document that names what kind of document it
  is and which version of that kind. The form builds on the versioned-document
  convention niwa's reap verdicts, lineage reads and authority reads already
  use. The design settles its exact spelling.
- **R2. Versioning rules.** Adding a field to a document kind doesn't change
  its version. Removing a field, renaming it or changing what it means does.
  Readers are expected to ignore fields they don't know.
- **R3. A published reference.** niwa's documentation carries one reference
  page for the form. It lists every document kind with its version and fields,
  the closed set of reason words with what each means, and the versioning rules
  in R2. The design writes its first version.
- **R4. Opt-in only.** A command prints the parseable form only when the caller
  asks for it with a flag. The design names the flag; it follows the `--json`
  spelling niwa's other commands already use. Every new command in this PRD
  also has a human-readable output, which it prints when the flag isn't given.
- **R5. Refusal shape.** When the parseable form was asked for and the command
  refuses, it prints a refusal document on standard output carrying what was
  asked for (the session target or folder as given; for dispatch, which takes
  no target, nothing, since the prompt is never echoed), a reason word from the
  published set that programs branch on, and human-readable detail that isn't
  part of the contract. The human refusal line still goes to standard error.
- **R6. Exit codes.** A success exits 0, and so does a request that finds its
  work already done (a session already stopped, a record already gone). A
  refusal exits 1. On the commands this PRD adds, a usage error (a missing or
  empty argument, an unknown flag) exits 2, as niwa's authority and lineage
  commands already do, and with the parseable form asked for it also prints a
  refusal document whose reason marks a usage error. dispatch, retask and
  resume keep the exit codes they use today for every outcome, with or without
  the flag.
- **R7. Shared not-found answer.** A session target that matches nothing in the
  workspace in scope gets the same reason word from retask, resume, stop and
  cleanup, and a target that matches more than one session there gets one
  shared word for that too. These are the words retask already publishes for
  the two cases; the shared set adds no synonym for a case retask already names.
- **R8. One session identity.** Every document that describes a session (the
  dispatch, retask, resume, stop and cleanup results and each row of the
  host-wide session listing) carries the same identity fields where they're
  known: dispatch id, session id, short id, session name, instance name,
  instance path, workspace root and agent. A field whose value niwa doesn't
  know is left out of the document, never filled with a guess or a null. The
  dispatch id is the identity that survives a resume; the session id and short
  id can change.
- **R9. Room for later documents.** The reference page names where two later
  features fit without building them: a per-session facts read is another
  document kind in the same form, and progress while niwa makes a workspace is
  a sequence of documents in the same form, each one complete on its own,
  ending in the command's ordinary result or refusal document.

### Functional: dispatch, retask and resume

- **R10. Dispatch result.** With the parseable form asked for, a successful
  `niwa dispatch` prints one result document carrying the session identity
  (R8).
- **R11. Only detached dispatches under the parseable form.** A dispatch that
  isn't detached either hands the caller's terminal to the session (Claude Code)
  or streams the worker's own output on standard output (a foreground Codex
  launch), and neither can carry a parseable result. With the parseable form
  asked for, any dispatch that isn't detached is refused before anything is
  created, with a reason word saying a detached launch is needed. niwa never
  switches the launch mode on the caller's behalf.
- **R12. Dispatch that starts a worker but can't name it.** When a detached
  dispatch launches a worker but can't learn its session id, the parseable
  refusal carries the dispatch id, the instance name and the instance path,
  leaves the session id out, and uses its own reason word.
- **R13. Retask result.** With the parseable form asked for, a successful
  `niwa retask` prints one result document carrying the session identity and
  whether niwa stopped the worker before handing it the follow-up. A refusal
  carries the state word retask already publishes for that case.
- **R14. Resume result.** With the parseable form asked for, a successful
  `niwa resume` prints one result document carrying the session identity as it
  stands after the resume (the new session id and short id when they changed),
  the session id it resumed from when that differs, whether niwa restored the
  instance, and the permission mode the session runs under. Under the parseable
  form the instance-restore lines go to standard error instead of standard
  output.
- **R15. Flagless output unchanged.** Without the flag, dispatch, retask and
  resume behave and print byte-for-byte as they do today: the same standard
  output, the same standard error, the same refusal wording and the same exit
  codes.

### Functional: stop

- **R16. Stop one session.** A new command stops one named session and leaves
  every other session running, including other sessions in the same instance.
  The design names the verb.
- **R17. Stop targets.** Stop resolves its target in the workspace in scope. It
  accepts the same six identifiers resume and retask take (instance name,
  instance path, session id, session name, short id, dispatch id), matched
  exactly and never by prefix. Every session the host-wide listing reports can
  be named this way, including one that has a session record but no launch
  record. Outside any workspace with none named, stop refuses with a reason
  word saying so.
- **R18. Stop reports what it found.** The stop result says what state the
  session was in before (mid-turn, idle, waiting on a person, or stopped),
  whether niwa issued a stop, and whether niwa saw the stop take effect. A
  stopped session gives a success with no stop issued. A session that's
  mid-turn or waiting on a person is stopped like an idle one. The design
  (Decision 3, "How stop and cleanup are built") gives the last fact no field
  of its own: a stop that hasn't taken effect within the settle bound refuses,
  as the next requirement asks, so a success with a stop issued always means
  niwa saw it take effect.
- **R19. Stop refuses what it can't do safely.** Stop refuses, with a distinct
  reason word for each, when another session shares the short id it would stop
  by, when the session's state can't be read, when the session's agent has no
  stop operation, when another niwa command holds the lock on the session's
  instance (the lock retask, resume, destroy and reap take today), and when the
  stop hasn't taken effect within the settle bound. When several apply at once,
  stop returns one of the applicable words; which one isn't part of the
  contract.
- **R20. Stop needs only what stopping needs.** Stop doesn't refuse a session
  because its dispatch profile, permission settings or saved launch options have
  changed since launch, because its transcript is gone, or because its instance
  is gone.

### Functional: single-session cleanup

- **R21. Clean up one named session.** A command cleans up one named session:
  it removes the session's instance, the agent's own entry for the session and
  the session record, and touches no other session. The design names the
  command and argues it against `niwa reap`'s current meaning.
- **R22. Cleanup targets.** Cleanup resolves its target the same way stop does
  (R17).
- **R23. Cleanup refuses a running session.** A running session is refused with
  a reason word that points the caller at stop. A session whose state niwa
  can't tell is refused with its own reason word. Cleanup never stops a session
  itself.
- **R24. Cleanup protects unpushed work.** When the instance holds unpushed
  work, cleanup refuses and the refusal lists what would be lost, unless the
  caller explicitly overrides. The override covers unpushed work only; every
  other refusal in R23 through R26 still applies. With the override, cleanup
  removes the instance anyway and lists the loss in its result. Cleanup never
  asks a question at a terminal, with or without the parseable form.
- **R25. Cleanup honours the workspace's removal checks.** The workspace's
  before-removal gate applies to a cleanup, and so does niwa's existing rule
  that keeps an instance a live process is still using. A refusal names the
  check that kept the instance.
- **R26. Shared instances.** When another session's record names the same
  instance and that session exists, or niwa can't tell whether it exists,
  cleanup refuses rather than remove an instance the other session may come
  back to. A record whose session no longer exists doesn't block cleanup, and
  cleanup leaves it in place for `niwa reap`.
- **R27. Partial states.** Cleanup finishes the job when part of it is already
  done: an instance, an agent entry or a session record that's already gone is
  reported as already gone, and the rest is removed.
- **R28. An account of what was removed and kept.** The cleanup result lists
  each record niwa holds for the session with what happened to it: the
  instance, the agent's session entry, the session record, the launch record,
  the lineage entry and its authority copy, and the transcript. Each is marked
  removed, already gone, kept, not applicable (an agent that keeps no entry of
  its own), failed, or not attempted. Every kept or failed record carries a
  reason.
- **R29. History stays.** Cleanup keeps the launch record, the lineage entry,
  its authority copy and the transcript, and reports each as kept.
- **R30. A removal that fails partway.** When a removal step fails, cleanup
  stops there, reports the failed record with its reason, reports what it
  already removed, marks the rest not attempted, and exits 1 with a refusal
  whose reason word says the cleanup is incomplete.

### Functional: listings and the folder check

- **R31. Workspace listing.** A command lists the workspaces niwa's machine
  registry knows, ordered by name, each with its registered name, its root
  path, its repository count and its instance count.
- **R32. The registry as it stands.** The workspace listing reports every
  registry entry, stale ones included. An entry whose root is missing,
  unreadable, no longer holds a workspace, or holds a workspace left
  mid-refresh appears with a distinct reason word for each case and no counts,
  and doesn't fail the listing. The listing never
  edits or prunes the registry. A machine with no global config lists no
  workspaces and exits 0. A global config that can't be read or parsed fails
  the whole command with a refusal.
- **R33. Counts that need no network.** The instance count is the number of
  instances under the workspace root; a workspace whose root is itself
  its only instance (a single-instance layout) counts 1. The repository count
  is the number of distinct repository names recorded across the workspace's
  instances at their last apply, and 0 when it has no instances. The listing
  makes no network call and needs no token.
- **R34. Host-wide session listing.** A command lists every session record in
  every workspace in the registry, one row per record, ordered by workspace
  root and then session id. Each row carries the session identity (R8) and the
  registry names bound to its root. Workspaces are the same when their roots
  resolve to the same real path, and such a workspace's sessions appear once.
  A session whose record is gone, for instance after cleanup, isn't listed.
  Not met in the first release: rows carry no names; a program joins a row's
  `session.workspace_root` to the same document's `workspaces[].root`, where
  `names` lives. Tracked in #609.
- **R35. Two facts per row about what's gone.** Each row says whether the
  session exists (yes, no, or can't tell) and, separately, whether its instance
  is still on disk. A session whose instance is gone is still listed, since
  resume can bring it back. A workspace whose session records can't be read is
  reported with a reason word rather than failing the listing.
- **R36. Folder check.** A command checks whether one named folder holds a
  valid workspace. Valid means the folder itself is a workspace root and its
  workspace configuration reads, parses and passes niwa's configuration checks.
  The result names the folder, the root and, when the root is registered, its
  registry names. Configuration warnings travel in the success result.
- **R37. Folder check refusals.** An invalid folder gets a refusal naming the
  folder and a non-zero exit, with a distinct reason word for each of: a folder
  that doesn't exist, a folder that isn't in any workspace, a folder inside a
  workspace but not its root (the refusal names that root), a workspace left
  mid-refresh, a configuration that can't be read, a configuration that isn't
  valid syntax, and a configuration that fails niwa's checks.

### Non-functional

- **R38. Existing shapes stay.** `niwa list --json`, `niwa create --json`,
  `niwa worktree list --json` and `niwa onboard --json` keep their current
  shapes. The new listings arrive as new commands or flags, not as reshaped old
  ones.
- **R39. Existing paths stay.** Stop and cleanup don't change what `niwa reap`,
  `niwa destroy`, `niwa retask` or `niwa dispatch` do for their current callers.
  They may share code with those commands only through changes that leave those
  commands' behaviour and output unchanged.
- **R40. What a session runs stays.** No requirement here changes what a
  dispatched, retasked or resumed session runs or how it's launched. A
  follow-up niwa sends still counts as niwa's activity, never a person's.
- **R41. Read-only reads.** The workspace listing, the session listing and the
  folder check write nothing, take no lock, and repair nothing: a workspace left
  mid-refresh is reported, not restored.
- **R42. Nothing private leaks.** No result reports the environment values or
  settings a launch record holds. A value read from a session or launch record
  is left out of the document rather than printed when it holds a control
  character, or, for an identifier, when it doesn't match the format niwa
  writes for that identifier.
- **R43. Cleanup and stop act on one session.** Neither runs the opportunistic
  reclaim pass other commands run, so neither touches another session's
  instance.

## Acceptance Criteria

### Shared form

- [x] The reference page exists in niwa's docs, and every document kind and
  reason word any command in this PRD emits appears on it; a test enumerates
  the kinds and words the code can emit and fails when one is missing from the
  page.
- [ ] A test reads each document kind with one unknown field added and gets
  the same values for every known field.
- [ ] A test compares the fields each document kind emits with the fields the
  reference page lists for that kind and version, and fails when either has a
  field the other lacks.
- [x] Every new command run without the flag prints human-readable text, not a
  document; run with the flag it prints exactly one document on standard output.
- [x] With the parseable form asked for, a refusal from each new command
  prints a refusal document on standard output with what was asked for, a
  reason word and detail, prints a human line on standard error, and exits 1.
- [x] With the parseable form asked for, a refusal from dispatch, retask and
  resume prints a refusal document on standard output and a human line on
  standard error, and exits with the same code as the same refusal without the
  flag; a dispatch refusal's record of what was asked for is empty, since the
  prompt is never echoed.
- [x] retask, resume, stop and cleanup given a target that matches nothing all
  print the reason word retask publishes for an unknown target; given a target
  that matches two sessions, they all print the word retask publishes for an
  ambiguous target.
- [x] A new command run with an unknown flag, with a missing argument, or with
  an empty target exits 2, and with the parseable form asked for prints a
  refusal document whose reason marks a usage error.
- [x] For one session, the identity fields in its dispatch, retask, resume,
  stop and cleanup results and its session-listing row have the same names and
  values, and a resume that changed the session id keeps the same dispatch id.
- [x] A session with no session name produces documents with no session-name
  field at all, and a session whose short id niwa never learned produces
  documents with no short-id field.
- [x] The reference page names the per-session facts read as a future document
  kind and describes workspace-creation progress as a sequence of complete
  documents ending in the ordinary result or refusal.

### Dispatch, retask and resume

- [x] A detached dispatch with the parseable form asked for prints exactly one
  document on standard output, and it carries the dispatch id, session id,
  short id, instance name, instance path, workspace root and agent.
- [x] With the parseable form asked for, a Claude Code dispatch that isn't
  detached and a Codex dispatch that runs in the foreground are each refused
  with the detached-launch reason word, and no instance directory or launch
  record exists afterwards.
- [x] A detached dispatch whose session id can't be learned prints a refusal
  with its own reason word, carrying the dispatch id, instance name and instance
  path and no session id field.
- [x] A retask with the parseable form asked for reports the worker as stopped
  first when it was idle, and as not stopped when it was already stopped; a
  retask refused as busy prints a refusal with retask's `busy` word.
- [x] A resume that comes back under a new session id prints a result whose
  session id is the new one, names the previous one, and states the permission
  mode; a resume under the same id has no previous-session field. A resume that
  restored the instance says so and prints the restore lines on standard error,
  not standard output.
- [x] For dispatch, retask and resume, golden-file tests capture the flagless
  standard output, standard error and exit code for a success and for the
  verb's refusals, with ids and paths fixed by the test, and the captures
  recorded before the change match the output after it byte for byte. retask
  has unknown-target, ambiguous-target and busy goldens; resume has
  unknown-target and ambiguous-target, and a running-session golden in place
  of busy, for its refusal of a session that's still running; dispatch takes
  no target and has none of the three.
- [x] A retask with the parseable form asked for delivers the follow-up through
  the same path, attributed to niwa, as the same retask without the flag.

### Stop

- [x] Stopping one of two sessions in one workspace leaves the other one
  running, and stopping one of two sessions in the same instance leaves the
  other one running.
- [x] Stop resolves a session by each of the six identifiers, resolves a session
  that has a session record but no launch record, and refuses a prefix of a
  session id as an unknown target.
- [x] Stopping an idle session, a mid-turn session and a session waiting on a
  person each reports its prior state, that a stop was issued and that it took
  effect; stopping it again exits 0 and reports it stopped with no stop issued.
- [x] Stop refuses with a distinct reason word, and leaves the session's state
  unchanged, when another session shares the target's short id, when the
  agent's state for the session can't be read, when the session is a Codex
  session, and when a test holds the instance lock.
- [x] A stop that hasn't taken effect within the settle bound is refused with
  its own reason word.
- [x] Stop succeeds on a session whose dispatch profile, permission settings or
  saved launch options changed since launch, on a session whose transcript was
  removed, and on a session whose instance was removed.
- [x] Run outside any workspace with none named, stop and cleanup each refuse
  with the same reason word; run there with the workspace named, they act on
  that workspace.

### Single-session cleanup

- [x] Cleaning up a stopped session with no unpushed work removes its instance,
  its agent entry and its session record, reports the launch record, lineage
  entry, authority copy and transcript as kept, and leaves every other session's
  instance and records byte-identical.
- [x] Cleanup of a running session (idle with a live process, or mid-turn) is
  refused with a reason word that points at stop, and nothing is removed;
  cleanup of a session whose state niwa can't tell is refused with its own
  reason word, and nothing is removed.
- [x] Cleanup of an instance with unpushed commits, and of one with uncommitted
  changes, is refused with the loss listed and nothing removed; with the
  override it removes the instance and lists the loss in the result; with the
  override, a running session is still refused.
- [x] With standard input a terminal, cleanup of an instance with unpushed work
  exits without reading standard input, with and without the parseable form.
- [x] A workspace before-removal gate that refuses keeps the instance, and the
  refusal names the gate; a live process running inside the instance keeps it,
  and the refusal says so.
- [x] Cleanup is refused when another existing session's record names the same
  instance, and succeeds when that other session no longer exists, leaving its
  record in place.
- [x] Cleanup of a session whose instance is already gone, of one whose agent
  entry is already gone, and of one whose session record is already gone each
  removes what remains and reports the missing item as already gone.
- [x] Cleanup of a Codex session that no longer exists reports its agent entry
  as not applicable; cleanup of a Codex session that still exists is refused as
  running.
- [x] When a test makes the instance removal fail, and separately when it makes
  the agent-entry removal fail, cleanup exits 1 with the incomplete-cleanup
  reason word, the failing record marked failed with a reason, the records
  handled before it marked with their outcome, and the rest marked not
  attempted.
- [x] Every record a cleanup result marks kept or failed carries a reason.
- [x] Neither stop nor cleanup removes another session's instance whose session
  was deleted; it stays until `niwa reap` runs.

### Listings and the folder check

- [x] The workspace listing reports each registry entry in name order with its
  name, root, repository count and instance count; a single-instance workspace
  reports 1 instance, a workspace with no instances reports 0 repositories, and
  two instances recording the same repository count it once.
- [x] Registry entries whose root was deleted, whose root can't be read, whose
  root no longer holds a workspace, and whose workspace was left mid-refresh
  each appear with their own reason word
  and no counts, the other entries are still listed, the command exits 0, and
  the global config is byte-identical afterwards.
- [x] With no global config file the workspace listing prints an empty listing
  and exits 0; with a global config that isn't valid syntax it prints a refusal
  and exits 1.
- [x] With all outbound network access blocked, the workspace listing prints
  the same result as with it allowed.
- [ ] The session listing on a host with two registered workspaces lists the
  sessions of both in root-then-session-id order, each row naming its
  workspace, and a workspace registered under two names lists its sessions once
  with both names on each row; so does a workspace registered once by its real
  path and once through a symbolic link to it.
  Not met in the first release: rows carry no names; a program joins a row's
  `session.workspace_root` to the same document's `workspaces[].root`, where
  `names` lives. Tracked in #609.
- [x] A Claude Code session the agent no longer lists shows as not existing, and
  a Codex session past the idle grace shows as not existing; a session whose
  agent niwa can't read shows as can't tell; a session whose instance was
  removed shows as existing with no instance.
- [x] A workspace whose session-record directory can't be read appears with a
  reason word, and the other workspaces' sessions are still listed.
- [x] A session record whose session name holds a control character is listed
  without a session-name field, and one whose dispatch id doesn't match the
  dispatch-id format is listed without a dispatch-id field.
- [x] The folder check on a registered workspace root prints a result naming the
  root and its registry names and exits 0, and a configuration with a warning
  carries the warning in that result; on an instance folder inside that
  workspace it refuses, names the root, and exits 1.
- [x] The folder check gives a distinct reason word for each refusal case R37
  lists.
- [x] The workspace listing, the session listing and the folder check, run
  against a workspace left mid-refresh and while a test holds every niwa lock,
  finish without waiting, and leave every file under the workspace root and the
  global config byte-identical.

### Unchanged behaviour

- [x] `niwa list --json`, `niwa create --json`, `niwa worktree list --json` and
  `niwa onboard --json` produce the same shape as before for the same input.
- [x] The existing tests for `niwa reap`, `niwa destroy`, `niwa retask` and
  `niwa dispatch` pass without changes to their assertions.
- [x] A launch record seeded with sentinel environment values and settings
  never shows those values in the output of any command in this PRD.
- [x] A dispatch with the parseable form asked for writes the same launch record
  and starts the worker with the same arguments as the same dispatch without it.

## Out of Scope

- **A per-session facts read** (what state a session is in, what it's waiting
  on, since when, why it stopped, and any mode set from outside). R9 leaves room
  for it; this feature doesn't build it.
- **Step-by-step progress while niwa makes a workspace**, per repository with
  retries. R9 leaves room for it; this feature doesn't build it.
- **Changing where niwa learns which sessions exist.** The session listing
  reads niwa's own session records. Reading the agent's own session listing as
  a source is a separate change.
- **Launch changes.** Nothing here changes what a dispatched session runs or how
  it's launched.
- **Terminal text.** Nothing here changes what people read at a terminal, and
  nothing reshapes a machine-readable listing programs already parse.
- **A follow-up niwa sends counting as a person's activity.** It stays niwa's.
- **Host-wide target resolution.** Stop and cleanup act within one workspace; a
  program takes the workspace root from the listing row and names it.
- **Filtering the session listing.** The listing returns every session; a
  program filters what it shows.
- **Workspaces niwa never registered.** A workspace made without registering it
  doesn't appear in the workspace or session listings.

## Known Limitations

- The repository count reflects what each instance recorded at its last apply,
  so a workspace with no instances reports zero repositories even when its
  configuration names several, and a repository added to the configuration
  since the last apply isn't counted. Counting declared repositories would need
  a forge call per organisation.
- Registry entries are never removed by niwa, so the workspace listing keeps
  showing a deleted workspace, flagged, until someone edits the registry.
- A cleaned-up session keeps its launch record, so `niwa resume` can still bring
  it back while its transcript exists. A program that wants it gone for good
  has no niwa command for that.
- Stop only works for agents that have a stop operation. Today that's Claude
  Code; Codex sessions get a refusal.

## Decisions and Trade-offs

**Opt-in, additive flags instead of a new default.** The parseable form is
asked for with a flag on each command, and without it every command behaves and
prints byte-identically, refusal wording and exit codes included. A program
gets a stable contract; a person sees nothing new. Making the parseable form the
default would have broken every script and person relying on today's text.

**Refusals on standard output under the flag.** Most niwa commands print
nothing on standard output when they fail. Under the parseable form, a refusal
goes to standard output as a document and the human line stays on standard
error, so a program reads one stream for both outcomes. `niwa onboard --json`
already does this; the rest of the parseable commands follow it rather than make
a program parse standard error.

**Exit code 1 for every refusal.** A distinct exit code per reason would
duplicate the reason word and, on dispatch, retask and resume, change what a
flagless caller sees. The reason word is what a program branches on; the exit
code only says success, refusal or usage error.

**Cleanup treats "can't tell" as "keep".** When niwa can't read whether a
session, or another session sharing its instance, still exists or is running,
cleanup refuses. Removing an instance on a guess could end live work, and a
refusal costs the program only a retry. For the same reason a Codex session,
whose process niwa can't see, counts as running until it passes the idle grace.

**Reason words reuse retask's.** retask already publishes a closed set of state
words that scripts rely on. Reusing them for unknown and ambiguous targets,
rather than coining new words, keeps one vocabulary across retask, resume, stop
and cleanup.

**A dispatch that would take over the terminal is refused, not converted.**
Under the parseable form a dispatch that isn't detached is refused with a reason
asking for a detached launch. Switching to a detached launch on the caller's
behalf would change how the session is launched, which this feature promises
not to do.

**Stop and cleanup act within one workspace.** Instance names and short ids are
unique only inside a workspace, so a host-wide lookup would turn ordinary names
into collisions. Each session-listing row carries its workspace root, so a
program names the workspace and the session together.

**Stop doesn't re-validate the launch.** resume and retask check the session's
dispatch profile, permission settings and saved options against the current
configuration because they relaunch or wake the session. Stop only ends it, so
it skips those checks; otherwise a configuration change after launch would leave
a session nobody can stop through niwa.

**Stop stops a busy session.** retask refuses a busy worker unless told to
interrupt, because a follow-up would cut off the turn in progress. A caller who
asks for a stop wants exactly that, so stop needs no extra flag. It keeps
retask's refusal when another session shares the short id, since a stop by that
id could reach the wrong session.

**Cleanup refuses a running session instead of stopping it.** Stop and cleanup
are separate requests, and a program that wants both asks for both. Folding a
stop into cleanup would make cleanup's result depend on whether a stop took
effect, and would let an accidental cleanup end live work.

**Unpushed work means what destroy already checks.** Defining a narrower set
for cleanup would let it delete work `niwa destroy` protects. Reusing destroy's
loss check keeps one definition, and the explicit override is the program's
equivalent of destroy's forced removal.

**Cleanup keeps the launch record, the lineage entry and the transcript.** The
lineage entry and its authority copy are niwa's permanent history of who
dispatched what; removing them would break lineage chains. The launch record is
kept for the same reason `niwa destroy` keeps it: it's what lets `niwa resume`
bring a session back from its transcript. The cleanup result says plainly that
these were kept.

**Cleanup is its own command, not a change to reap.** `niwa reap` reclaims
instances whose session was already deleted, and current callers depend on that
rule. A targeted cleanup removes a session that may still exist, so it must not
change what reap does for its callers. The design picks the name and says why.

**The listings report the registry as it is.** niwa never removes registry
entries, and this feature doesn't start. A stale entry is shown with a reason
rather than hidden, so a program can tell a person why a workspace has no
sessions.

**Counts come from recorded state, not discovery.** Counting repositories by
asking the forge would need the network and a token for a listing a program may
refresh every few seconds. The recorded count is cheap and offline, at the cost
described under Known Limitations.

**The folder check doesn't repair.** niwa's usual workspace discovery walks up
from a folder and can put back a configuration an interrupted refresh left
aside. A check that a program runs before acting must answer for the folder it
was given and change nothing. It walks upward too, but only to tell a folder
inside a workspace from one outside any, and only by looking: it never puts a
configuration back, and it reports an interrupted refresh as its own reason.
