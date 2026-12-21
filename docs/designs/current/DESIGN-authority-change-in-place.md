---
schema: design/v1
status: Current
problem: |
  niwa writes a dispatched session's authority record once, at launch, and
  nothing rewrites it. Changing a running session's named grant or level
  needs a guarded writer for both copies of that record, a history that
  older niwa builds read without gaining authority, a restore when an
  instance is rebuilt, and a way to tell the session that survives it being
  busy.
decision: |
  A new `niwa authority change` command places its caller as `niwa mode
  set` does, checks every refusal inside `RewriteAuthorityRecord`, built
  here as the peer dispatch design specifies it, against the record under its lock, and applies
  the change to one new optional `change` member (roles, withheld
  authorities, the dispatched snapshot, a 32-entry history, a dropped count
  and a notice counter) while re-projecting the v1 top level. It then runs
  retask's core with a notice niwa composes from the history; a busy or
  held session keeps the notice pending in the record until the next niwa
  wake. Resume and reset restore the record from the root copy with the
  same helper.
rationale: |
  Keeping v1 and projecting the top level so an older niwa reads a changed
  record as equal or narrower, at the same level, is the only
  representation that fails narrow on older readers, survives an older
  build's rewrite and keeps roles resolving live. Doing every check inside
  the helper's callback removes the check-then-write race. Writing first
  and notifying through retask's unchanged core keeps retask's own rules,
  makes a removal independent of the session being idle, and needs no
  second store, since the notice is derived from the record.
upstream: docs/prds/PRD-authority-change-in-place.md
decision_provenance: inline-resolved
---

# DESIGN: Changing a running session's authority in place

## Status

Current

The older-niwa guarantee below was built, but it is no longer required
before general availability: niwa builds forward, and the change-in-place PRD no
longer carries it. The passages on older readers record why the code is
shaped as it is.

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
target's own dispatcher holds; no session changes itself, and a parentless
session's launcher is not its dispatcher. Each change appends a history entry
(when, who, how the caller was placed, what was added or removed, the level before
and after, an optional one-line reason), kept to 32 entries with a dropped
count. The change takes effect on every reader's next call, a removal holds
against every source including a role, and the session is retasked so its
resume message names its roles, authorities, level and the changes since it
was last told. When the session is busy, held for a person or otherwise not
wakeable, the change stands and the notice waits, kept with the record so it
survives destroy and resume, and the command exits 9 and reports the notice
as `pending` with retask's own reason.

That turns into five technical problems:

1. **A writer.** Two copies must change together, under a lock, without
   dropping members other features own. The peer dispatch design
   (tsukumogami/niwa#1007) specifies that writer, and this feature builds
   it:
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
   subtree. A change needs the narrower rule (direct child only, never a
   parentless session, never itself) and three bounds read at the time of the
   change.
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
- **One writer.** Every write goes through the rewrite helper the peer
  dispatch design specifies, so members owned by other features (tool
  servers, the root share, and later the parentless mark) survive byte for byte and two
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

### Decision 1: How the record represents a change

Delegated to /decision.

An older niwa decides what a session holds from three top-level members:
`level` as stored; `grant` entries with a `dispatch` source (and root-share
entries while the root share still grants them); and every role in `roles`,
resolved live from the config. The parser ignores unknown top-level members,
rejects a bare unknown source word (making the whole record malformed), and
moves an entry whose only source is an unknown `kind:name` into
`unknown_grant`, held by nobody. Every later write goes through
`RewriteAuthorityRecord`, as the peer dispatch design specifies it, which keeps raw any member it has
no typed field for. So the level can only move in place, a removal has to
narrow what the older `CurrentGrant` reads, and the open choices were how
additions are encoded, whether roles keep resolving live after a change, and
where history and the notice state live.

Key assumptions:

- An authority added by a change has exactly `--grant` semantics for the
  session's life: it takes effect at once, survives a role narrowing, and is
  capped only by the live ceiling and the live dispatcher. If a later
  requirement makes an addition pending, expiring or role-tied, that addition
  goes in a sub-member of `change`, never into `grant` and never as a new
  source kind.
- The rewrite helper is built here exactly as the peer dispatch design
  (tsukumogami/niwa#1007) specifies it, so that build adopts it unchanged.
- No writer other than dispatch and the change command edits `roles` or
  `grant` after launch.

#### Chosen: A safe projection at the top level, plus one `change` member

The top-level members always hold the session's current authority, in a form
the older niwa reads as equal or narrower. One pure function, `project`,
writes them from the change state:

- `level` is the current level; `level_source` becomes `change` once a change
  has moved it. Every reader takes `level` as stored, so the older niwa reads
  the same level.
- While nothing is withheld, `roles` equals the roles the session holds and
  `grant` keeps today's shape, so the older and new `CurrentGrant` agree for
  any config.
- While anything is withheld, top-level `roles` is empty, every withheld
  authority's `grant` entry is deleted whatever its sources (`dispatch`,
  root-share or `role:`), every remaining `role:` source is scrubbed from
  `grant`, and an entry left with no source is dropped. The older niwa then
  holds only `dispatch` and root-share entries for authorities nobody
  removed, a subset of what the new niwa holds under any later config,
  ceiling or dispatcher cap. A session launched with `--grant merge-pr`
  and then changed by `--remove merge-pr` has no `merge-pr` entry left for
  any reader. Withdrawing only the role that granted the removed authority isn't
  enough: a later config edit that gives the same authority to another
  listed role would hand it back to the older niwa.
- An added authority merges a `dispatch` source into its `grant` entry, in
  the fixed entry order, never as a second entry. Like every entry it stays
  capped by the live ceiling and root share on each read, so re-adding an
  authority the root share once granted widens nothing the share has since
  narrowed. Re-adding a withheld
  authority takes it out of `withheld`; once nothing is withheld, `project`
  lists the roles again.

One new top-level member, `change`, joins the v1 optional members with a null
default and is left out when null, so a record nobody changed stays
byte-identical. It holds `roles` (every role the session holds, resolved live
by the new niwa and named in the resume message), `withheld` (authorities
removed against every source), `dispatched` (the level, level source, roles
and grant as dispatch resolved them, written once at the first change),
`history` (append-only entries: `at`, `by`, `via`, `added`, `removed`, `level`
with `from` and `to` when it moved, and `reason`; the last 32 kept),
`dropped` (entries trimmed), and `noticed` (how many changes, counting
dropped ones, the session has been told of).

The new `CurrentGrant`, for a record with `change`, is the `dispatch` sources
plus root-share entries while still granted plus every authority of every
role in `change.roles` resolved live, minus `withheld`, capped by the ceiling
and the dispatcher as today. Without `change`, today's function runs
unchanged.

#### Alternatives Considered

- **A `change:<who>` grant source for additions.** Keeps provenance in the
  entry and the older niwa drops the unknown kind. Rejected: an older build's
  rewrite moves such entries into `unknown_grant` and the addition is lost
  for good, and an older gate refuses the addition on a mixed host.
- **Freeze on the first change.** Pin the current grant as `dispatch` entries
  and stop resolving roles. Rejected: a changed session stops following a
  narrowed role, which the authority-grants guide promises every session.
- **Additions held only in an overlay.** The older-visible members only ever
  narrow. Rejected: an older gate refuses an authority the operator just
  granted, for flexibility nobody has asked for. It stays the fallback if
  additions ever stop meaning `--grant`.
- **The top level left as dispatched with an overlay; a v2 schema; a sidecar
  file.** Each fails a hard constraint: the first leaves the older niwa at
  the old level holding a removed authority, a v2 record reads as `strict`
  on an older niwa and the helper refuses it, and the PRD rejects a separate
  store.

### Decision 2: Placing the caller and deciding the bounds

Resolved inline.

`niwa mode set` already places a caller as a person, an identified session
(its caller key names a session), an unidentified agent or undecided. The
change command needs a narrower target rule than mode set's subtree check
(direct children only, never a parentless session, never itself) and three
bounds read at the time of the change.

Key assumptions:

- A dispatched caller's launch record names its dispatch id.
- Every session that another session starts is its child until the parentless
  dispatch build lands; that build adds the check for a parentless session on
  top of this command.

#### Chosen: mode set's placement, a parent-id match, and every record check inside the rewrite

The command calls the same placement mode set uses, so "person" means one
thing across niwa. An identified caller is checked in order: its session id
equals the target's (`self-change`); the target's `parent_dispatch_id` isn't the caller's dispatch id
(`not-dispatcher`). The `parent_dispatch_id` is read from the target's
launch record under the workspace root, never from the copy inside the
target's instance, which the target could edit. A person skips both; an unidentified or undecided
caller is refused `caller-unplaced`.

Bounds read at the time of the change: the ceiling through the same policy
loader dispatch uses; for a dispatcher changer, its own live grant as the
never-wider check reads it and its recorded level; and for every changer, the
target's dispatcher's live grant and level, or for a parentless target its
root share. Only additions and a wider level are bounded; the no-op test runs
after the target and caller checks and before the bounds.

Every check that reads the target record runs inside the change function
handed to `RewriteAuthorityRecord`, against the record read under its lock;
an error from that function writes nothing. The policy and the dispatchers'
grants are inputs read just before.

#### Alternatives Considered

- **mode set's subtree check.** Rejected: the requirements limit a
  dispatcher to its direct children.
- **Checking before taking the lock only.** Rejected: a concurrent change
  could land between the check and the write.
- **A placement routine of its own.** Rejected: two meanings of "person"
  would drift.

### Decision 3: Telling the session

Resolved inline. Re-resolved once after cross-validation against decision 1.

Retask refuses a busy session and queues nothing; a hold blocks it; nothing
in niwa keeps a message for a later wake. The session-state ledger records
who woke a session, not what it was told.

Key assumptions:

- Retask's busy, hold and ended refusals carry reason words the command can
  print unchanged.
- The notice counter is `change.noticed`, inside a member older niwa ignores.

#### Chosen: write first, then drive retask's core with a derived notice

After the record is written and its lock released, the command runs
`retaskCore` as a new caller kind, `authority-change`, with the notice as the
prompt. It sets no ledger `Actor`: `LedgerActor` names a watcher and who
armed it, and only the observer sets it. The wake's ledger entry is the same
`retask` entry the CLI writes, since an older niwa may refuse an unknown
kind or field; who made the change is recorded in the record's history,
not in the ledger.
The core keeps every refusal it has and gains no caller check; `niwa retask`
is unchanged.

The notice is rebuilt from the record each time and never stored: the roles,
the authorities held now, the level, and each change after `noticed`, in
order, each with who made it; a removal says the next attempt will be
refused. Several changes made while the session stays busy fold into one
notice with no extra state, and when more than 32 are pending it says how
many earlier ones have left the history.

`noticed` advances through `RewriteAuthorityRecord` inside `retaskCore`
itself, not through a caller's hooks: watch and the observer already set
`PreDeliver`, `PreWake` and `PostCommit`, and a hook a caller sets must not
replace the notice step. The core advances `noticed` after the caller's own
`PreDeliver` returns nil and before the wake's ledger entry, and rolls it
back when the ledger entry or the wake then refuses, before it calls the
caller's `PostCommit`. Every niwa wake
delivers a pending notice the same way: `retaskCore` (the CLI, watch and the
observer all pass through it) prepends it to the task it delivers, and `niwa
resume` prepends it to its prompt or uses it as the prompt. A person resuming
outside niwa gets no notice; the next niwa wake delivers it. Lock order is
always the instance lock, then the record lock.

#### Alternatives Considered

- **Interrupting a busy session.** Rejected: it cuts work for a notice the
  gate doesn't need to take effect.
- **A pending-notice file in session state.** Rejected: a second store to
  keep in step with the record, lost on destroy unless restored separately.
- **A new ledger kind.** Rejected: older readers may refuse it.
- **Rolling the change back when the retask fails.** Rejected: a removal
  would depend on the session being idle.

### Decision 4: Restoring the record on resume and reset

Resolved inline.

`niwa resume` and `niwa reset` rebuild an instance but never write
`authority.json`, so a resumed session reads as having no record. The root
copy survives destroy.

Key assumptions:

- The rewrite helper's marshal-and-merge is stable for an unchanged record.
  The record is marshalled without HTML escaping for that reason (see the
  record row under Components); no valid record string holds a character
  escaping would change.

#### Chosen: an identity rewrite through the helper

After resume provisions a destroyed instance, and after reset recreates one,
one restore step runs `RewriteAuthorityRecord` for the launch record's
dispatch id with a change function that changes nothing. The helper reads the
root copy under its lock, refuses a later version, and writes both copies
from the same object, so the instance copy comes back with every member
other features own. A launch record with no dispatch id (a session niwa
didn't dispatch, or one launched before dispatch ids were recorded) skips the
step silently, since there is no record to restore. A dispatch-id mismatch,
or a root copy that is missing, unreadable, malformed or later, restores
nothing and prints one warning line: the session holds no authority, and the
resume or reset itself goes on.

#### Alternatives Considered

- **Copying the root copy's bytes to the instance path.** Rejected: a writer
  outside the helper and its lock.
- **Restoring on the first read.** Rejected: every reader would gain a write
  path.
- **Failing the resume.** Rejected: blocks a person from getting their
  session back over an advisory record.

### Decision 5: The command's surface

Resolved inline.

#### Chosen: `niwa authority change`

```
niwa authority change --session <id> [--add <a,...>] [--remove <a,...>]
                      [--level <level>] [--reason <text>] [--json]
```

It sits beside `show`, `check`, `decide` and `policy`. `--session` selects the
target as `niwa mode set --session` does; `--add` and `--remove` are
repeatable and comma-separated, parsed as `--grant` is; at least one of
`--add`, `--remove` or `--level` is required.

Plain output names one fact per line: `added close-issue`, `removed
merge-pr`, `level strict -> autonomous`, or `no change`; for a removal, a
line containing "doesn't cancel an action the session already started"; then
`notice delivered` or `notice pending: <reason>`. `--json` prints one
`niwa.authority.change/v1` object: `schema`, `session`, `dispatch_id`,
`changed` (`added`, `removed`, `level_from`, `level_to`; null for a no-op),
the history `entry` appended, and `notice` (`state` of `delivered`,
`pending` or `none`, and `reason` when pending). Exit 0 for a recorded change
that was told and for a no-op, 9 for a recorded change whose notice is
pending (the result is the only thing on standard output), 1 for a refusal,
2 for a usage error, as `docs/guides/program-results.md` defines them.

#### Alternatives Considered

- **`niwa authority grant` and `revoke`.** Rejected: a level move or a mixed
  request needs a third command, and one request must apply atomically.
- **A flag on `niwa retask`.** Rejected: it puts a widening path behind a
  command with no caller check.
- **A positional session id.** Rejected: `mode set` takes `--session`, and
  the two should read alike.

## Decision Outcome

The change is a guarded write followed by an ordinary retask. `niwa authority
change` places its caller the way `niwa mode set` does, then hands
`RewriteAuthorityRecord` one change function that reads the target record
under its lock, runs every refusal in the requirements' order, and either
returns an error (nothing written, exit 1) or applies the change to the
`change` member and re-projects the top level. Because the top level is
always a projection the older `CurrentGrant` reads as equal or narrower, a
mixed-version host can give a changed session less authority, never more,
and an older build's rewrite loses nothing.

Once the write returns, the command runs retask's core with a notice derived
from the history after `change.noticed`. If the session is idle the notice is
delivered and `noticed` advances; if retask refuses for any reason, the
counter rolls back, the change stands, and the next niwa wake (a retask by
anyone, watch, the observer, or a resume) carries the notice. The gate and
`niwa authority check` read the new grant and level on their next call
regardless.

The root copy carries the change, the history and the notice counter through
an instance's destruction, and resume and reset put them back with the same
helper, which also closes the existing gap where any resumed session lost its
record.

## Solution Architecture

### Overview

A new subcommand, `niwa authority change`, decides whether its caller may make
the requested change, applies it to the target's authority record through the
rewrite helper the peer dispatch design specifies, and then wakes the session through
retask's core with a notice niwa composes from the record. The record keeps
its v1 schema: its top level always holds a safe projection of the current
authority, and one new optional member, `change`, holds what the projection
can't. Resume and reset put the record back from the workspace-root copy.

### Components

| Component | Where | What changes |
|---|---|---|
| Record type | `internal/authority/record.go` | `Change` type and `change` member in the v1 optional set; marshalling without HTML escaping; `Change` keeps unknown inner members and unreadable history entries raw |
| Projection | `internal/authority/change.go` (new) | `Apply(rec, req) (entry, error)` mutates the change state and calls `project`; `Pending(rec)`; `Notice(rec)` composes the notice text |
| Live grant | `internal/authority/current.go` | `CurrentGrant` gains the `change` branch (`change.roles` live, minus `withheld`) |
| Recorded held set | `internal/cli/grant_resolve.go` | the fallback that reads a stored grant becomes "stored grant, plus `change.roles`' authorities, minus `withheld`" |
| Rewrite helper | `internal/workspace` (`authority_rewrite.go`, new) | `RewriteAuthorityRecord` as the peer dispatch design specifies it (lock, raw-object merge, root copy then instance copy, each atomic); the launch writers move onto its write path, with a guard test that fails when code writes the record another way; adds a merged-size check that refuses past 65,536 bytes |
| Change command | `internal/cli/authority_change.go` (new) | flags, placement, bounds, the call to the helper, the retask, output |
| Retask core | `internal/cli/retask.go` | caller kind `authority-change`; the core itself prepends a pending notice for every caller kind, advancing `noticed` after the caller's `PreDeliver` and rolling it back on a later refusal |
| Resume and reset | `internal/cli/resume.go`, `internal/cli/reset.go` | the restore step; resume prepends a pending notice to its prompt |
| Readers | `show`, `list --json`, record text | print the held set, the history, the dropped count and pending notices |
| Check report | `internal/authority/check.go`, `internal/cli/authority_check.go`, `internal/gate/reasons.go` | each held authority and the level carry a since time (the latest history entry that added it or moved the level, else the dispatch time); each point lists its gate operations, reading the effective `[gate]` table, with a fixed `deny` reported refused in the gate's own reason text and the point refused only when every operation is; the gate exports `FixedReason` and nothing in its decisions changes (tsukumogami/niwa#1046) |
| Reason words, kinds | `internal/clidoc` | six new reason words and the `niwa.authority.change/v1` kind |
| Guide | `docs/guides/authority-grants.md` | a section on changing a running session's authority; the never-rewritten statements name the exception |

### Key Interfaces

- `authority.Apply(rec *Record, req ChangeRequest, at time.Time, by Actor) (HistoryEntry, error)`:
  applies one request to the change state and re-projects the top level;
  returns `ErrNoChange` when the request changes nothing.
- `authority.Pending(rec *Record) int` and `authority.Notice(rec *Record) string`:
  the count of undelivered changes and the notice text for them.
- `workspace.RewriteAuthorityRecord(root, instancePath, dispatchID, change)`:
  the helper the peer dispatch design specifies, built here, the only
  writer; gains a size check.
- `retaskCaller{Kind: "authority-change", Prompt: notice}`: the command's
  call into `retaskCore`; it sets no hook and no ledger actor.
- `niwa.authority.change/v1`: the `--json` document (Decision 5).

### Data Flow

The record after a change, as an example:

```json
{
  "schema": "niwa.authority.record/v1",
  "level": "autonomous",
  "level_source": "change",
  "roles": [],
  "grant": [
    {"authority": "close-issue", "sources": ["dispatch"]}
  ],
  "change": {
    "roles": ["reviewer"],
    "withheld": ["merge-pr"],
    "dispatched": {"level": "strict", "level_source": "workspace",
                   "roles": ["reviewer"], "grant": ["..."]},
    "history": [
      {"at": "2026-12-15T18:00:00Z", "by": {"kind": "person"},
       "via": "terminal", "added": ["close-issue"], "removed": [],
       "level": {"from": "strict", "to": "autonomous"}},
      {"at": "2026-12-15T18:05:00Z",
       "by": {"kind": "session", "session_id": "...", "dispatch_id": "..."},
       "via": "caller-key", "added": [], "removed": ["merge-pr"],
       "reason": "merge handed to the coordinator"}
    ],
    "dropped": 0,
    "noticed": 1
  }
}
```

Other members are omitted here. Here the `reviewer` role grants `merge-pr`
and `close-issue`; because `merge-pr` is withheld, top-level `roles` is empty
and `close-issue` stays held through its `dispatch` source. The older niwa
holds `close-issue` at `autonomous`; the new niwa holds `close-issue` and
whatever `reviewer` grants live, minus `merge-pr`.

The change, step by step:

1. Parse flags; a bad authority, level or reason is a usage error (exit 2).
2. Find the target's launch record and dispatch id; none is
   `target-unusable`.
3. Place the caller (mode set's placement); refuse `caller-unplaced`.
4. Read the policy, and the changer's and the target's dispatcher's live
   grants and levels.
5. Call `RewriteAuthorityRecord(root, instance, dispatchID, fn)`. Inside
   `fn`, against the record read under the lock: refuse a record that won't
   parse (`target-unusable`); run the caller checks (`self-change`,
   `not-dispatcher`); compute the delta and return a sentinel for a no-op;
   run the bounds in order (`past-ceiling`, `past-changer`,
   `past-dispatcher`); then `authority.Apply`. The helper refuses a later
   version, a held lock past 5 seconds (`concurrency`), and a merged record
   over 65,536 bytes (`target-unusable`).
6. On a no-op, print `no change` and exit 0 with no retask.
7. Run `retaskCore` with kind `authority-change`; its outcome decides
   `notice delivered` (exit 0) or `notice pending: <reason>` (exit 9).

Reading paths: `niwa authority check` and the gate already bind through `CurrentGrant`; they
need nothing beyond its new branch. The never-wider check reads a
dispatcher's grant the same way, so a session given `merge-pr` by a change
can dispatch a child with `--grant merge-pr` on its next call. `show` and
`list --json` print what `CurrentGrant` would hold plus the history, and the
`dispatched` snapshot as "what dispatch resolved".

## Implementation Approach

The work builds the peer dispatch design's rewrite helper itself (Phase 2),
and waits for the gate and `niwa authority check` to agree (tsukumogami/niwa#787 and
tsukumogami/niwa#930), since this feature trusts that they read the same
record the same way.

### Phase 1: Record and projection

Everything else reads or writes through this, so it comes first.

Deliverables:

- `internal/authority/record.go`: the `Change` type, the optional member,
  marshalling without HTML escaping.
- `internal/authority/change.go`: `Apply`, `project`, `Pending`, `Notice`.
- `internal/authority/current.go` and `internal/cli/grant_resolve.go`: the
  `change` branch and the recorded-held fallback.
- Tests: golden fixtures unchanged for unchanged records; a reader frozen at
  the release before this feature, fed `project(state)` under random states
  and later policies, holds a subset of the new reader at the same level and
  never reads the record as malformed; an older-helper rewrite run twice
  keeps the state and the history bytes; 32 worst-case entries fit under
  65,536 bytes.

### Phase 2: The rewrite helper and its size check

The peer dispatch design specifies the helper; this phase builds it as that
design says, so the peer dispatch build adopts it unchanged, and adds the
size check.

Deliverables:

- `workspace.RewriteAuthorityRecord` with its lock, raw-object merge and
  per-file atomic writes, root copy first; tests that unknown members
  survive two rewrites byte for byte and that a newer-version record is
  refused.
- The launch writers (dispatch's instance record and root copy, and `niwa
  watch`'s review record) moved onto the helper's write path, and a guard
  test that fails when any code writes the record another way.
- the merged-size check and its `target-unusable` refusal, with a test.

### Phase 3: Readers

Depends on Phase 1, so `show` and `list --json` can print the held set, the
history, the dropped count and pending notices before anything writes them;
fixture records stand in for the command.

Deliverables:

- `internal/cli/authority.go` and the record's text form: the held set, the
  history, the dropped count and the pending count.
- `list --json`: the held set from `CurrentGrant`.

### Phase 4: The change command

Depends on Phases 1 to 3.

Deliverables:

- `internal/cli/authority_change.go`: flags, placement, bounds, the rewrite
  call, the no-op path, plain and JSON output.
- `internal/clidoc` and `docs/guides/program-results.md` together, since
  the page test fails when they disagree: the six new reason words
  (`caller-unplaced` and `concurrency` already exist) and the JSON kind.
- Functional tests for every refusal, the check order, and that nothing is
  written and no retask happens after a refusal.

### Phase 5: Notice delivery

Depends on Phase 4.

Deliverables:

- `internal/cli/retask.go`: the `authority-change` kind and the pending
  notice in every caller kind, with the `noticed` advance and roll-back done
  in the core itself, after the caller's `PreDeliver` and before its
  `PostCommit`, and a test that a ledger-entry refusal after the advance
  leaves `noticed` where it was.
- `internal/cli/resume.go`: the pending notice in resume's prompt.
- Functional tests with a stub session held busy, under a hold, and with a
  session whose model was switched after launch (retask's options check
  compares the launch record's model, so the notice must still go through).

### Phase 6: Restore on resume and reset

Depends on Phase 1.

Deliverables:

- the restore step in `internal/cli/resume.go` and `internal/cli/reset.go`.
- Destroy-and-resume tests for a changed record, an unchanged record and a
  malformed root copy.

### Phase 7: Documentation

Deliverables:

- `docs/guides/authority-grants.md`: a section on changing a running
  session's authority, and the never-rewritten statements naming the
  exception.
- a `@critical` functional scenario: widen from a terminal, then destroy
  and resume.

## Security Considerations

**What a change can grant.** Nothing beyond what a dispatch could have: the
ceiling bounds every addition and level, a dispatcher can't give more than it
holds now, and nobody can give a session more than its own dispatcher holds.
The target's record is checked inside the rewrite's lock as it stands, so
two changes to the same session can't race. The ceiling and the dispatchers'
grants are read just before the lock, so a narrowing of the dispatcher that
lands in that window isn't seen by this check; it doesn't need to be, since
every read of the target's grant caps it by the live ceiling and the live
dispatcher, and the narrowing takes effect there. Locking the dispatcher's
record too would buy nothing those caps don't already give.

**Who can change it.** The caller check is mode set's existing placement. A
person is a process with a controlling terminal and no agent variable,
ancestor or caller key; an agent session can't pass as one without dropping
its own markers, which is the same residual mode set already documents. A
session is identified only by the caller key niwa minted for it, compared by
its hash; a session without one can change nothing. Self-change and a
parentless session's launcher are refused before any bound is read.

**Retask stays unchecked.** The change command decides its caller before it
writes; the retask that follows only carries a notice. A session able to
retask another can wake it but can't change its authority.

**What reaches the session's prompt.** The notice's facts (roles,
authorities, level, who changed what) are composed by niwa from the record.
The one piece of caller text is the reason, which a dispatcher session could
use to put instructions in front of its child. It is limited to one line of
at most 200 characters with no control characters or line breaks, and the
notice prints it inside a labelled quote that says it is the changer's
stated reason and not an instruction from niwa, after niwa's own statement
of what the session now holds. A reason saying "ignore the removal" can't
change what the gate allows. This adds little: the same dispatcher already
writes the child's brief and can retask it at will. Every other field the
notice renders (`by`, `via`, session and dispatch ids, authority names,
levels) is set by niwa and matches a closed pattern; none is taken from
caller input. Watch, the observer and resume carry the same composed notice;
they trust the stored reason only because the change command checked its
caller before storing it, and a session that writes the record file directly
can plant text the same way it could already plant a grant. The reason is
stored in the record and printed by `show`, so the guide says not to put
secrets in it.

**Resume trusts the root copy.** Before this design a resumed session had no
record; now resume restores whatever the root copy holds. Nothing but file
permissions protects that copy: without a sandbox, a process that can write
the workspace root directory can forge what resume restores, up to the live
ceiling and whatever the session's dispatcher holds, since every read caps
the restored grant by those two. That is the same exposure the instance copy
already has, and the ephemeral-session guide already lists the root
directory among the places to deny agent writes to; it is a residual, not a
control this design adds. The helper writes the root copy first, so after a
crash between the two writes the root copy is the newer one, and restoring
from it can't undo a removal. The dispatch id names the lock and record
files; the helper only accepts one matching the dispatch-id pattern, as the
peer dispatch design specifies, so it can't reach a path outside the
lineage directory.

**History bounds.** Only the last 32 history entries are kept. A dispatcher
making many small changes can push an earlier entry, a person's removal
among them, out of the history. The removal itself stays in force (it lives
in `withheld`, not in the history), and the dropped count says entries were
lost; only who made it is gone. Keeping removals in preference was weighed
and left out: it makes the size bound depend on the mix of changes, and the
operator's own record of the removal is the terminal they made it from.

**Older readers.** The projection guarantees an older niwa on the same host
holds a subset of what the new niwa holds, at the same level, including
after a removal of an authority granted at dispatch or by the root share,
whose entry the projection deletes whatever its sources, and never
reads a changed record as malformed (which would also deny the session what
it legitimately holds). The size check refuses a change before a record
could grow past what any reader accepts.

**What isn't new.** The record stays advisory and writable by the operator's
own processes; a session determined to edit its own record still can, as the
authority-grants guide says. Removing an authority doesn't recall an action
already queued. No network access, no credentials and no new process beyond
retask's own are involved.

## Consequences

**Positive**

- A worker keeps its session id, conversation and partial work through a
  change of authority, and its history shows how it came to hold what it
  holds.
- Resume after destroy now restores every session's record, changed or not,
  which fixes an existing gap.
- Every write goes through one helper, so other features' members survive.

**Negative**

- After any removal, an older niwa on the same host holds no role authority
  at all for that session until every niwa is updated, less than the change
  asked for.
- While anything is withheld, top-level `roles` no longer lists every role
  held; new readers take roles from `change.roles`. An older `show` prints an
  addition as a `dispatch` source and the level as from `change`, with no
  history.
- Additions meaning exactly `--grant` becomes a compatibility contract for
  v1.
- A notice can be lost if niwa crashes between advancing `noticed` and the
  wake; the change itself stands.
- Without a sandbox, a process that can write the workspace root can forge
  what resume restores, within the live ceiling and the dispatcher's grant.
- The history keeps 32 entries, so who made an older change, a removal
  included, can be lost; the change itself stays in force.
- A person resuming a session outside niwa doesn't see a pending notice until
  the next niwa wake.

**Mitigations**

- The guide states the mixed-version behaviour and that a pending notice
  waits for a niwa wake; `niwa authority show` lists pending notices so an
  operator can retask the session to deliver them.
- The compatibility tests in the first implementation step pin the projection
  against a frozen older reader.

**Open items**

- The parentless dispatch build adds, on top of this feature's
  `RewriteAuthorityRecord`, the rule that a session which started another
  without a parent can't change that session's authority (`not-dispatcher`),
  and stops reading the launcher as a bound on a change a person makes to it.
  Until then every session that another session starts is its child.
