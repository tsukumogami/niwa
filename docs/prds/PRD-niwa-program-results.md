---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-niwa-program-results.md
---

# PRD: Program-readable session results

## Status

Draft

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

**A program asks about something that isn't there.** As any of these
developers, holding a stale identifier after a person deleted a session by
hand, I want stop, follow-up and cleanup requests for it to come back as the
same parseable refusal naming the session, with a non-zero exit, so that my
program marks the entry gone instead of showing an error nobody understands.

## Requirements

### Functional: the shared form

- **R1. One versioned form.** Every parseable result this PRD adds, success
  and refusal alike, is a single document that names what kind of document it
  is and which version of that kind. The form builds on the versioned-document
  convention niwa's reap verdicts, lineage reads and authority reads already
  use. The design settles its exact spelling.
- **R2. Versioning rules.** Adding a field to a document kind doesn't change
  its version. Removing a field, renaming it or changing what it means does.
  Readers are expected to ignore fields they don't know, and the form says so
  in its published description.
- **R3. Opt-in only.** A command prints the parseable form only when the caller
  asks for it with a flag. The design names the flag; it follows the `--json`
  spelling niwa's other commands already use.
- **R4. Refusal shape.** When the parseable form was asked for and the command
  refuses, it prints a refusal document on standard output carrying what was
  asked for (the session target or folder as given), a reason word from a
  closed, published set that programs branch on, and human-readable detail that
  isn't part of the contract. The human refusal line still goes to standard
  error, and the exit code is non-zero.
- **R5. Shared not-found answer.** A session target that matches nothing gets
  the same reason word from every command in this PRD (retask, resume, stop
  and cleanup), and a target that matches more than one session gets one shared
  word for that too. Where retask already publishes a word for a case, the
  shared set reuses it rather than adding a synonym.
- **R6. Usage errors.** On the commands this PRD adds, a usage error (a missing
  argument, an unknown flag) is told apart from a refusal by its exit code, and
  with the parseable form asked for it also prints a refusal document whose
  reason says it was a usage error.
- **R7. One session identity.** Every document that describes a session (the
  dispatch, retask, resume, stop and cleanup results and each row of the
  host-wide session listing) carries the same identity fields where they're
  known: dispatch id, session id, short id, session name, instance name,
  instance path, workspace root and agent. A field that's unknown is reported
  as absent, never guessed. The dispatch id is named as the identity that
  survives a resume; the session id and short id can change.
- **R8. Room for later documents.** The form names where two later features
  fit without building them: a per-session facts read is another document kind
  in the same form, and progress while niwa makes a workspace is a sequence of
  documents in the same form, each one complete on its own, ending in the
  command's ordinary result or refusal document.

### Functional: dispatch, retask and resume

- **R9. Dispatch result.** With the parseable form asked for, a successful
  `niwa dispatch` prints one result document carrying the session identity
  (R7).
- **R10. No terminal handover under the parseable form.** A dispatch that would
  hand the caller's terminal to the session, or stream the worker's own output
  on standard output, can't carry a parseable result. With the parseable form
  asked for, such a request is refused before anything is created, with a
  reason word saying a detached launch is needed. niwa never switches the
  launch mode on the caller's behalf.
- **R11. Dispatch that starts a worker but can't name it.** When a detached
  dispatch launches a worker but can't learn its session id, the parseable
  refusal carries the identifiers niwa does know (at least the dispatch id and
  the instance) and says the session id is unknown.
- **R12. Retask result.** With the parseable form asked for, a successful
  `niwa retask` prints one result document carrying the session identity and
  whether niwa stopped the worker before handing it the follow-up. A refusal
  carries the state word retask already publishes.
- **R13. Resume result.** With the parseable form asked for, a successful
  `niwa resume` prints one result document carrying the session identity as it
  stands after the resume (the new session id and short id when they changed),
  the session id it resumed from when that differs, whether niwa restored the
  instance, and the permission mode the session runs under. Under the parseable
  form the instance-restore lines don't go to standard output.
- **R14. Flagless output unchanged.** Without the flag, dispatch, retask and
  resume behave and print byte-for-byte as they do today: the same standard
  output, the same standard error, the same refusal wording and the same exit
  codes.

### Functional: stop

- **R15. Stop one session.** A new command stops one named session and leaves
  every other session running, including other sessions in the same instance.
  The design names the verb.
- **R16. Stop targets.** Stop accepts the same six identifiers resume and retask
  take (instance name, instance path, session id, session name, short id,
  dispatch id), matched exactly and never by prefix. Any session the host-wide
  session listing reports can be named by the identifiers that listing shows
  for it, including a session that has a session record but no launch record.
- **R17. Stop reports what it found.** The stop result says what state the
  session was in before (running a turn, idle, waiting on a person, already
  stopped), whether niwa issued a stop, and whether niwa saw the stop take
  effect. A session that was already stopped is a success, not a refusal.
- **R18. Stop refuses what it can't do safely.** Stop refuses, with a reason
  word, when another session shares the short id it would stop by, when the
  session's state can't be read, when the session's agent has no stop
  operation, when another niwa command holds the session's instance, and when
  the stop doesn't take effect in time.
- **R19. Stop needs only what stopping needs.** Stop doesn't refuse a session
  because its dispatch profile, permission settings or saved launch options have
  drifted since launch, because its transcript is gone, or because its instance
  is gone.

### Functional: single-session cleanup

- **R20. Clean up one named session.** A command cleans up one named session:
  it removes the session's instance, the agent's own entry for the session and
  niwa's session record, and touches no other session. The design names the
  command and argues it against `niwa reap`'s current meaning.
- **R21. Cleanup targets.** Cleanup accepts the same identifiers and matching as
  stop (R16).
- **R22. Cleanup refuses a running session.** A session that's still running
  is refused with a reason word that points the caller at stop. Cleanup never
  stops a session itself.
- **R23. Cleanup protects unpushed work.** When the instance holds work that
  hasn't been pushed, cleanup refuses and the refusal lists what would be lost,
  unless the caller explicitly overrides. It never asks a question at a
  terminal when the parseable form was asked for.
- **R24. Cleanup honours the workspace's removal checks.** The workspace's
  before-removal gate and niwa's existing removal safety checks apply to a
  cleanup the way they apply to removing an instance today.
- **R25. Shared instances.** When another session that's still live is mapped
  to the same instance, cleanup refuses rather than removing an instance that
  session is using.
- **R26. Partial states.** Cleanup finishes the job when part of it is already
  done: an instance that's already gone, an agent entry that's already removed,
  or a session record that's already gone are each reported as already gone,
  and the rest is removed.
- **R27. An account of what was removed and kept.** The cleanup result lists
  each record niwa holds for the session with what happened to it: the
  instance, the agent's session entry, the session record, the launch record,
  the lineage entry and its authority copy, and the transcript, each marked
  removed, already gone, or kept with a reason.
- **R28. History stays.** Cleanup keeps the lineage entry, its authority copy
  and the transcript, and reports them as kept.

### Functional: listings and the folder check

- **R29. Workspace listing.** A command lists the workspaces niwa's machine
  registry knows, each with its registered name, its root path, its repository
  count and its instance count.
- **R30. The registry as it stands.** The workspace listing reports every
  registry entry, stale ones included. An entry whose root is missing,
  unreadable, or no longer holds a workspace appears with a reason word and no
  counts, and doesn't fail the listing. The listing never edits or prunes the
  registry. A machine with no global config lists no workspaces and exits 0.
  Only a global config that can't be read or parsed fails the whole command.
- **R31. Counts that need no network.** The instance count is the number of
  instances in the workspace, counting the root itself when the workspace is a
  single-instance layout. The repository count is the number of distinct
  repositories recorded in the workspace's instances at their last apply. The
  listing never contacts a forge and never needs a token.
- **R32. Host-wide session listing.** A command lists every session niwa holds
  a record for, across every workspace in the registry, one row per session,
  each tagged with its workspace's name and root and carrying the session
  identity (R7). A workspace registered under two names appears once.
- **R33. Session rows tell the truth about what's gone.** Each row says whether
  the session still exists by the same rule the reaper uses, per agent, and a
  session whose instance is gone is still listed and marked so, since resume
  can bring it back. A workspace whose records can't be read is reported with a
  reason word rather than failing the listing.
- **R34. Folder check.** A command checks whether one named folder holds a
  valid workspace. Valid means the folder itself is a workspace root and its
  workspace configuration reads and parses. The result names the folder, the
  root and, when the root is registered, its registry name. Parse warnings
  travel in the success result.
- **R35. Folder check refusals.** An invalid folder gets a refusal naming the
  folder, a reason word from a closed set, and a non-zero exit. The set tells
  apart at least: a folder that doesn't exist, a folder that isn't a workspace,
  a folder inside a workspace but not its root (naming that root), a
  configuration that can't be read, and a configuration that doesn't parse or
  validate.

### Non-functional

- **R36. Existing shapes stay.** `niwa list --json`, `niwa create --json`,
  `niwa worktree list --json` and `niwa onboard --json` keep their current
  shapes. The new listings arrive as new commands or flags, not as reshaped old
  ones.
- **R37. Existing paths stay.** Stop and cleanup don't change what `niwa reap`,
  `niwa destroy`, `niwa retask` or `niwa dispatch` do for their current callers.
  They may share code with those commands only through changes that leave those
  commands' behaviour and output unchanged.
- **R38. What a session runs stays.** No requirement here changes what a
  dispatched, retasked or resumed session runs or how it's launched. A
  follow-up niwa sends still counts as niwa's activity, never a person's.
- **R39. Read-only reads.** The workspace listing, the session listing and the
  folder check write nothing, take no lock another command waits on, and
  repair nothing: a workspace left mid-refresh is reported, not restored.
- **R40. Nothing private leaks.** No result reports the environment values or
  settings a launch record holds, and text taken from session records is
  shape-checked before it's printed, as `niwa list` does today.
- **R41. Cleanup and stop act on one session.** Neither runs the opportunistic
  reclaim pass other commands run, so neither touches another session's
  instance.

## Acceptance Criteria

### Shared form

- [ ] Every document R9 through R35 describe carries a document-kind name and a
  version, and the published description of the form lists each kind with its
  fields and states that readers should ignore unknown fields.
- [ ] With the parseable form asked for, a refusal from each new command and
  from retask and resume prints a refusal document on standard output with the
  target as given, a reason word and detail, prints a human line on standard
  error, and exits non-zero.
- [ ] retask, resume, stop and cleanup given a target that matches nothing all
  print the same reason word; given a target that matches two sessions, they
  all print the same (different) reason word.
- [ ] A new command run with an unknown flag exits with a code different from
  its refusal exit code, and with the parseable form asked for prints a refusal
  document whose reason marks a usage error.
- [ ] The identity fields in a dispatch result, a stop result, a cleanup result
  and a session-listing row for the same session have the same names and the
  same values.
- [ ] The published description of the form names the per-session facts read
  as a future document kind and describes workspace-creation progress as a
  sequence of complete documents ending in the ordinary result or refusal.

### Dispatch, retask and resume

- [ ] A detached dispatch with the parseable form asked for prints exactly one
  document on standard output, and it carries the dispatch id, session id,
  short id, instance name, instance path, workspace root and agent.
- [ ] A dispatch with the parseable form asked for that would attach the
  terminal or run the worker in the foreground is refused before any instance
  is created, and no instance directory or launch record exists afterwards.
- [ ] A detached dispatch whose session id can't be learned prints a refusal
  carrying the dispatch id and instance, with the session id absent.
- [ ] A retask with the parseable form asked for prints one result carrying the
  session identity and whether the worker was stopped first; a retask refused
  as busy prints a refusal whose reason word is `busy`.
- [ ] A resume that comes back under a new session id prints a result whose
  session id is the new one and which names the previous one; a resume that
  restored the instance says so in the result and prints no restore lines on
  standard output.
- [ ] For dispatch, retask and resume, tests capture the flagless standard
  output, standard error and exit code for a success and for at least one
  refusal, and those captures match the output of the release before this
  feature byte for byte.

### Stop

- [ ] Stopping one of two sessions in one workspace leaves the other one
  running, and stopping one of two sessions mapped to the same instance leaves
  the other one running.
- [ ] Stop resolves a session by each of the six identifiers, and resolves a
  session that has a session record but no launch record.
- [ ] Stopping an idle session reports its prior state, that a stop was issued,
  and that it took effect; stopping it again succeeds and reports it was
  already stopped with no stop issued.
- [ ] Stop refuses with a distinct reason word when another session shares the
  target's short id, when the agent has no stop operation, and when another
  niwa command holds the instance, and in each case the session's state is
  unchanged.
- [ ] Stop succeeds on a session whose dispatch profile has changed since
  launch and on a session whose instance has been removed.

### Single-session cleanup

- [ ] Cleaning up a stopped session with no unpushed work removes its instance,
  its agent entry and its session record, keeps its lineage entry, authority
  copy and transcript, and leaves every other session's instance and records in
  place.
- [ ] Cleanup of a running session is refused with a reason word that points at
  stop, and nothing is removed.
- [ ] Cleanup of an instance with unpushed commits is refused with the commits
  listed and nothing removed, and succeeds when the explicit override is given.
- [ ] Cleanup with the parseable form asked for never prompts, even when
  standard input is a terminal.
- [ ] A workspace before-removal gate that refuses keeps the instance, and the
  refusal names the gate.
- [ ] Cleanup is refused when another live session is mapped to the same
  instance.
- [ ] Cleanup of a session whose instance is already gone removes its session
  record and agent entry and reports the instance as already gone.
- [ ] The cleanup result lists the instance, agent entry, session record, launch
  record, lineage entry, authority copy and transcript, each with an outcome.
- [ ] Running cleanup leaves another session's instance whose session was
  deleted in place; only `niwa reap` reclaims it.

### Listings and the folder check

- [ ] The workspace listing reports each registry entry with its name, root,
  repository count and instance count, and a single-instance workspace reports
  an instance count of 1.
- [ ] A registry entry whose root was deleted appears with a reason word and no
  counts, the other entries are still listed, the command exits 0, and the
  global config is byte-identical afterwards.
- [ ] With no global config file, the workspace listing prints an empty listing
  and exits 0.
- [ ] The workspace listing succeeds with the network unavailable.
- [ ] The session listing on a host with two registered workspaces lists the
  sessions of both, each row naming its workspace, and a workspace registered
  under two names lists its sessions once.
- [ ] A session whose instance was removed still appears in the session listing,
  marked as having no instance.
- [ ] The folder check on a workspace root prints a result naming the root and
  exits 0; on an instance folder inside that workspace it refuses, names the
  root, and exits non-zero.
- [ ] The folder check gives distinct reason words for a missing folder, a
  folder with no workspace, a configuration that can't be read and a
  configuration that doesn't parse.
- [ ] The folder check on a workspace left mid-refresh refuses with its own
  reason word, and the workspace's files are unchanged afterwards.

### Unchanged behaviour

- [ ] `niwa list --json`, `niwa create --json`, `niwa worktree list --json` and
  `niwa onboard --json` produce the same shape as before for the same input.
- [ ] `niwa reap`'s and `niwa destroy`'s existing tests pass unchanged.
- [ ] No result printed by any command in this PRD contains a launch record's
  environment values or settings.

## Out of Scope

- **A per-session facts read** (what state a session is in, what it's waiting
  on, since when, why it stopped, and any mode set from outside). R8 leaves room
  for it; this feature doesn't build it.
- **Step-by-step progress while niwa makes a workspace**, per repository with
  retries. R8 leaves room for it; this feature doesn't build it.
- **Changing where niwa learns which sessions exist.** The session listing
  reads niwa's own session records. Reading the agent's own session listing as
  a source is a separate change.
- **Launch changes.** Nothing here changes what a dispatched session runs or how
  it's launched.
- **Terminal text.** Nothing here changes what people read at a terminal, and
  nothing reshapes a machine-readable listing programs already parse.
- **A follow-up niwa sends counting as a person's activity.** It stays niwa's.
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
gets a stable contract; a person sees nothing new. The alternative of making the
parseable form the default would have broken every script and person relying
on today's text.

**Refusals on standard output under the flag.** Most niwa commands print
nothing on standard output when they fail. Under the parseable form, a refusal
goes to standard output as a document and the human line stays on standard
error, so a program reads one stream for both outcomes. `niwa onboard --json`
already does this; the rest of the parseable commands will follow it rather than
make a program parse standard error.

**Reason words reuse retask's.** retask already publishes a closed set of state
words that scripts rely on. Reusing them for not-found and ambiguous targets,
rather than coining new words, means one vocabulary across retask, resume, stop
and cleanup.

**A dispatch that would take over the terminal is refused, not converted.**
Under the parseable form a dispatch that would attach the caller's terminal, or
stream the worker's output, is refused with a reason asking for a detached
launch. Silently switching to a detached launch would change how the session is
launched, which this feature promises not to do.

**Stop doesn't re-validate the launch.** resume and retask check the session's
dispatch profile, permission settings and saved options against the current
configuration because they relaunch or wake the session. Stop only ends it, so
it skips those checks; otherwise a configuration change after launch would leave
a session nobody can stop through niwa.

**Stop stops a busy session.** retask refuses a busy worker unless told to
interrupt, because a follow-up would cut off the turn in progress. A caller who
asks for a stop wants exactly that, so stop doesn't need the extra flag. It does
keep retask's refusal when another session shares the short id, since a stop by
that id could reach the wrong session.

**Cleanup refuses a running session instead of stopping it.** Stop and cleanup
are separate requests, and a program that wants both asks for both. Folding a
stop into cleanup would make cleanup's result depend on whether a stop took
effect, and would make an accidental cleanup end live work.

**Cleanup keeps the launch record, the lineage entry and the transcript.** The
lineage entry and its authority copy are niwa's permanent history of who
dispatched what; removing them would break lineage chains. The launch record is
kept for the same reason `niwa destroy` keeps it: it's what lets `niwa resume`
bring a session back from its transcript. The cleanup result says plainly that
these were kept.

**Cleanup is its own command, not a change to reap.** `niwa reap` reclaims
instances whose session was already deleted, and current callers depend on that
rule. A targeted cleanup removes a session that may not be deleted yet, so it
must not change what reap does for its callers. The design picks the name and
says why.

**The listings report the registry as it is.** niwa never removes registry
entries, and this feature doesn't start. A stale entry is shown with a reason
rather than hidden, so a program can tell a person why a workspace has no
sessions.

**Counts come from recorded state, not discovery.** Counting repositories by
asking the forge would need the network and a token for a listing a program may
refresh every few seconds. The recorded count is cheap and offline, at the cost
described under Known Limitations.

**The folder check doesn't walk upward or repair.** niwa's usual workspace
discovery walks up from a folder and can put back a configuration an
interrupted refresh left aside. A check that a program runs before acting must
answer for the folder it was given and change nothing, so it looks only at that
folder and reports an interrupted refresh as its own reason.
