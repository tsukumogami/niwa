---
schema: design/v1
status: Draft
problem: |
  niwa writes a dispatched session's authority record once, at launch, and
  nothing rewrites it. Changing a running session's named grant or level
  needs a guarded writer for both copies of that record, a history that
  older niwa builds read without gaining authority, a restore when an
  instance is rebuilt, and a way to tell the session that survives it being
  busy.
upstream: docs/prds/PRD-authority-change-in-place.md
---

# DESIGN: Changing a running session's authority in place

## Status

Draft

## Context and Problem Statement

A dispatched session's authority lives in its authority record
(`niwa.authority.record/v1`). `niwa dispatch` writes it twice at launch: the
instance copy at `<instance>/.niwa/authority.json` and the workspace-root copy
at `<root>/.niwa-lineage-authority/<dispatch_id>.json`. Both writes go through
a temp-file-and-rename writer that refuses to overwrite a record in a later
schema version, and nothing takes a lock, because nothing ever writes a record
again. The guide says so in as many words: the record is never rewritten.

The readers split in two. `niwa authority check` and the gate bind the record
and then replace its stored grant with a live one, `CurrentGrant`: every entry
whose source is `dispatch`, plus every authority each role in `roles` grants
under the config as it stands today, filtered by the current ceiling and by
what the session's dispatcher holds right now. The level is read as stored.
`show`, `decide`, `niwa list --json` and the lineage views print the record as
stored. The never-wider check that runs when a session dispatches a child
reads the dispatcher's grant the same live way, from the instance copy while
the instance exists and from the root copy once it is gone.

The requirements (`docs/prds/PRD-authority-change-in-place.md`) lift the
fixed-for-life rule. A person at a terminal, or the session that dispatched a
target, adds or removes named authorities and moves the level; every change
is bounded by the ceiling, by what a dispatcher changer holds, and by what the
target's own dispatcher holds; no session changes itself, and a peer's
launcher is not its dispatcher. Each change appends a history entry (when,
who, how the caller was placed, what was added or removed, the level before
and after, an optional one-line reason), kept to 32 entries with a dropped
count. The change takes effect on every reader's next call, a removal holds
against every source including a role, and the session is retasked so its
resume message names its roles, authorities, level and the changes since it
was last told. When the session is busy, held for a person or otherwise not
wakeable, the change stands and the notice waits, kept with the record so it
survives destroy and resume, and the command exits 0 and reports the notice
as `pending` with retask's own reason.

That turns into five technical problems:

1. **A writer.** Two copies must change together, under a lock, without
   dropping members other features own. The peer dispatch design
   (tsukumogami/niwa#1007) specifies that writer:
   `workspace.RewriteAuthorityRecord`, which locks
   `<root>/.niwa-lineage-authority/<dispatch_id>.lock`, reads the root copy as
   a raw JSON object, refuses a later schema version, applies a change to the
   typed record, and merges the typed members back over the raw object before
   writing the root copy and then the instance copy. This design uses it and
   adds nothing that bypasses it.
2. **A representation that older niwa reads as less.** Today's parser rejects
   a grant source that isn't `kind:name` or a known word, which would make the
   whole record malformed and hold nothing; it reads an unknown `kind:name`
   source as an unknown grant, held by nobody; it ignores unknown top-level
   members; and it accepts any well-formed `level_source`. `CurrentGrant`
   rebuilds role grants from `roles`, so an authority removed from a role
   session comes back unless the role itself leaves `roles`. The record is
   capped at 65,536 bytes; a larger one is malformed.
3. **Placing the caller and deciding the bounds.** `niwa mode set` already
   places a caller (person, identified session through its caller key,
   unidentified agent, undecided) and checks the target is in the caller's
   subtree. A change needs the narrower rule (direct child only, never a peer,
   never itself) and three bounds read at the time of the change.
4. **Telling the session.** `niwa retask` refuses a busy session and doesn't
   queue; a hold (`niwa wait set`) blocks it until cleared; nothing in niwa
   holds a message for a later wake. The session-state ledger records who woke
   a session but not what it was told.
5. **Surviving the instance.** `niwa resume` and `niwa reset` rebuild an
   instance but never restore `authority.json`, so a resumed session reads as
   having no record. The root copy outlives the instance and is removed only
   by dispatch's rollback.

## Decision Drivers

- **Fail narrow on every older reader.** An older niwa reading a changed
  record must hold no authority the new one doesn't, at the same level, and
  must never read it as malformed (which would also drop what the session
  legitimately holds). This rules out new bare source words and new members
  inside a grant entry.
- **One writer.** Every post-launch write goes through the rewrite helper of
  the peer dispatch design, so members owned by other features (the peer
  relation, tool servers, the root share) survive byte for byte and two
  writers serialize on one lock.
- **Decide before writing.** Every refusal is decided from reads taken before
  the lock's write step; a refusal leaves both copies, the history and the
  session untouched.
- **Retask stays as it is.** Retask keeps no caller check and gains no
  authority surface; the change command calls the same core retask runs, as
  a caller that already passed its own check.
- **The change is the point; the notice follows.** A change is never rolled
  back because the session couldn't be told, so a removal never depends on the
  session being idle.
- **Bounded size.** 32 history entries with a 200-character reason must fit
  inside 65,536 bytes beside the largest record dispatch writes today.
- **Reuse what exists.** Caller placement, refusal documents, the ledger and
  the session-state lock already exist; the design extends them rather than
  adding parallel ones.
- **No change to enforcement.** The record stays advisory; the design changes
  what it says and who may change it.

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
