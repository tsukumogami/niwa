---
schema: design/v1
status: Draft
problem: |
  A review session `niwa watch` stages lives only in a staged record under
  `.niwa/watch/`, outside the session mappings and launch records that
  `niwa sessions`, `niwa retask` and bunki read. niwa needs to put that
  record into the one session listing with a role of its own, give it a
  follow-up and a single-review discard that keep its containment, raise
  and maintain a koto `review` need and its wait from the host, and make
  it findable by the wake without marking it dispatched; bunki then needs
  to show, filter and act on those rows through niwa's and koto's commands.
upstream: docs/prds/PRD-watch-session-roles.md
---

# DESIGN: watch session roles

## Status

Draft

## Context and Problem Statement

`niwa watch --once` stages one contained Claude session per pull request a
developer is asked to review. Staging (`stageReview` in
`internal/cli/watch.go`) writes a staged record to
`<root>/.niwa/watch/<handle>.json` (`watch.StagedRecord`), a settings
document and its digest, a reap key, and the pull request's context into
the instance. It writes no session mapping and no launch record. Every
other session command in niwa is built on those two stores:

- `niwa sessions` builds its rows from `workspace.ListSessionMappings` and
  joins launch records in, so a review has no row. `niwa sessions <target>`
  goes through `resolveDispatchedSession`, which recognizes a review only
  to refuse it as `not-dispatched`.
- `niwa retask` resolves its target through launch records
  (`resolveWorkerTarget` then `retaskViewFor`, which needs a mapping), so it
  can't reach a review. Only the watch pass's own continuation
  (`continueReview`) resumes one, through `retaskCore` with the watch
  caller kind.
- `niwa watch discard` takes `--source` and `--yes`, removes every staged
  review at once in its own order, has no `--json`, and deletes the staged
  record even when the removal rule keeps the instance.
- The staged record holds the pull request's link but not its title. The
  title exists only in the session-writable `pr-context/pr.json`, and the
  cut it gets there appends a marker line, so it can exceed 1024 bytes and
  carry a newline. The record holds `dispatched_sha`, which moves to the new
  head on every continuation, but nothing that says which commit the
  current draft was written against.
- Nothing in niwa's Go code raises a koto need or records a koto wait. The
  only koto writes niwa makes today are the `watch decide` path's
  `decisions record` and `decisions answer` for document sessions, run
  through `runKotoFixed` with a fixed environment.

The PRD asks for one listing that holds these sessions beside dispatched
ones, each labelled with a role that is a field of its own, plus a draft
reader, a follow-up and a one-review discard. It asks for a koto `review`
need raised from the host whenever a draft is finished, kept to one open
need per review, with exactly one koto wait of kind `need` per open need. It
asks for a session mapping that lets the wake find the review by its reap
key without the review ever being marked dispatched. bunki, which reads
`niwa sessions --json` and koto's needs, then has to show the label, filter
by it without changing its needs counts, show the draft, and run the
follow-up and discard through the same commands.

Four existing facts shape the technical problem:

1. **Origin is load-bearing.** About fifteen places in niwa branch on
   `Mapping.Origin == "dispatch"`: authority binding, the session watcher's
   marker fill-in, removal facts, activity, resume and the SessionStart
   correction among them. Any mapping with another origin reads as "not
   written by dispatch". A review mapping has to sit on the "not
   dispatched" side of every one of those checks, and the hook path
   (`niwa instance from-hook`) currently replaces any mapping whose origin
   isn't `dispatch`, which would let a hook-written mapping and the review
   mapping overwrite each other (#1211).
2. **The reap's keep for a review rests on having no mapping.** Today a
   review instance is kept because "no session mapping names it". Adding
   the mapping the wake needs removes that reason, so the keep has to rest
   on the staged record instead.
3. **koto's wait model is one wait per session.** `koto wait set` records
   one wait in effect per session, replacing any earlier one, with a list of
   items. A wait ends early only on an activity-class event in the
   session's own log; need records live under koto's `koto/decisions/`
   namespace and are not activity, so raising or withdrawing a need doesn't
   end the wait. `koto wait` is on koto's main branch but in no koto
   release yet, and niwa's watch path pins koto to a supported version
   range that ends at 0.51.1.
4. **bunki runs only allowlisted commands.** bunki's core may start niwa and
   koto only through typed runner functions with exact argument shapes,
   enforced by its `readonlycheck` tool. Its koto needs read is built from
   an anchor derived from a Claude session id, so it can't read a review's
   koto session today, and it has no runner for `niwa watch draft` or
   `niwa watch discard`.

## Decision Drivers

From the PRD:

- **One listing, one role field.** Every staged review is a row in `niwa
  sessions`, in every registered workspace, beside dispatched sessions,
  including a review whose Claude session id wasn't captured (listed by
  handle, `exists` false). Every row carries `session_role`
  (`pr-reviewer` or `none`), separate from `dispatch_role`, never derived
  from it, from a name or from children; a review reports `dispatch_role`
  `none`, and old review records report `pr-reviewer`. The role grants
  nothing.
- **Additive JSON.** Existing row and session keys keep their names, types
  and meanings; a review row adds a `review` object (request, url, title,
  handle, state, drafted_commit, has_draft, need, need_reason,
  koto_session) that no other row carries.
- **Local reads.** `niwa sessions` and `niwa watch draft` make no network
  call and ask koto nothing; the need state they show comes from the staged
  record, which each watch pass updates.
- **Author text stays data.** The title is sanitized of every control
  character and cut to 1024 bytes on a character boundary; the draft keeps
  only newline and tab. Neither reaches a prompt, a decision, an ordering
  or a shell.
- **Same containment.** A follow-up resumes the review under the checks a
  continuation applies, compares its saved launch options with ones
  recorded at staging, and refuses in five named cases with nothing sent.
  Nothing about the role, listing, need or mapping loosens containment.
- **Discard is ordered and resumable.** One review by handle, session id or
  short id; checks first, then needs withdrawn, then the pull request marked
  handled, then waits removed, then session, instance, mapping and staged
  record, in that order, never forced; a rerun finishes the job.
- **Settled requirements carried as given.** koto holds one wait of kind
  `need` per open `review` need, written from the host right after the
  need, raised before the old need is withdrawn, repaired each pass in a
  fixed order (R37). A review gets a mapping with origin `watch` carrying
  its reap key, found by the wake through mapping and reap key (R38). A
  review is never started by or marked as dispatch, and mappings with no
  origin read as today (R39). The containment posture, not the role,
  decides a review's permission prompts, and the session watcher never
  acts on a review (R40).
- **bunki reads niwa.** bunki shows the label, offers a role filter kept in
  bunki that changes no needs count, shows a review's title, draft and
  staleness, and acts through `niwa retask` and `niwa watch discard`; it
  holds no copy of what it shows.

Implementation drivers:

- **Reuse the paths that already hold containment.** The continuation's
  `retaskCore` with the watch caller kind already stops, re-applies and
  checks a review's settings; the follow-up should go through it rather
  than build a second resume path.
- **Keep koto calls on the fixed-environment runner.** niwa's watch path
  already runs koto with an absolute binary and exactly `HOME`,
  `KOTO_HOME` and `KOTO_WORKFLOWS_DIR`, which keeps a caller's koto anchor
  out of the call; new need and wait calls should use the same runner.
- **The koto dependency must be explicit.** The wait work can't ship until
  a koto release carries `koto wait`, and niwa's supported koto range has to
  move to include it.
- **The staged record is the review's source of truth.** It is written
  atomically, under the instance lock, by the host only; new review facts
  belong there rather than in a new store.
- **bunki's sequencing.** The label and filter touch the same bunki files
  as two in-flight bunki builds (window mode and window waits), so they land
  after those; the Integrations button sits outside that code and can go
  first.
- **Small, reviewable pieces.** Each change should land as a PR a reviewer
  can read in one sitting, in an order where each step builds and tests on
  its own.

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
