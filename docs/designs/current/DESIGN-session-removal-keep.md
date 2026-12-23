---
schema: design/v1
status: Current
problem: |
  The removal rule in internal/removal judges a unit from its instance tree
  and a liveness verdict the caller read; it has no session id, no clock and
  no way to see the mode, wait record or activity niwa#697 records in the
  launch store. Those facts are read only by helpers in package cli, which
  the removal package may not import, and a keeping check carries no date.
decision: |
  Each pass reads the clock once onto removal.Policy.Now. For each unit it
  judges, one cli function, unitSessionFacts, reads every mapped session's
  mode, wait record and activity with niwa#697's helpers onto a new
  Unit.Sessions field. Inside Evaluate the existing hold check turns them
  into keeps: an interactive mode set by a recorded choice, a wait record,
  activity within a 72-hour window, or an unreadable record. Each keep is its
  own Check with a reason, a look-again date (set time plus 14 days, or
  activity plus the window) and a due flag. A deleted Claude session's facts
  are skipped. Nothing is written.
rationale: |
  The hold check is the input niwa#549's keep record also uses, so these keeps
  land in its review-date, due and listing semantics without a niwa-written
  record. Reading in package cli reuses niwa#697's strict readers across the
  removal package's import boundary, the way liveness already arrives. Every
  decision stays inside the rule, so the preview, the pass and both cleanups
  agree. The over answer was rejected because it runs before the rule and
  carries no date.
upstream: docs/prds/PRD-session-removal-keep.md
decision_provenance: inline-resolved
---

# DESIGN: session-removal-keep

## Status

Current

## Context and Problem Statement

Every removal niwa makes on its own goes through `removal.Evaluate` in
`internal/removal/rule.go`. It runs a fixed list of checks (liveness, hold,
records, repository, outside, named files) and keeps the unit when any of them
keeps it. The rule doesn't read sessions: the caller reads a liveness verdict
and puts it on `removal.Unit`, which today holds only the unit's name, its
instance path, that verdict and its job directory. A keeping check is a
`removal.Check` of a name, the paths it names and an evidence string. Nothing
in it carries a date.

niwa#697 gave each dispatched session three recorded facts, kept in the
workspace's launch store under the session id: the current mode
(`.niwa-launch/session-state/<id>.json`, falling back to the launch record's
`dispatch_mode`), the wait record (`.niwa-launch/held/<id>.json`), and the
last person activity, worked out from the transcript tail and niwa's ledger.
All three are read by helpers in package cli: `sessionModeFact`,
`sessionHold` and `sessionActivity`, joined by `buildSessionFacts`. The
removal package's import boundary forbids it from importing package cli or
its subpackages, and the transcript path itself comes from
`internal/cli/sessionattach`.

So the rule can't see whether a person made a session interactive, whether
it waits on a person, or whether a person typed in it recently, and it has no
way to say when it will look again. That matters today in three places: a
Codex session counts as gone after 24 hours without work even when it set a
wait record, and the cleanups after a failed dispatch or watch stage hand the
rule a unit with liveness already gone. It will matter for every stopped
Claude unit once niwa#549 lets niwa remove a stopped unit a workspace command
calls over.

The PRD asks for the following, each answered below:

- A judged unit is kept when any of its sessions has a current mode of
  `interactive` set by `dispatch`, `person` or `agent`, holds a wait record, or
  had person activity less than a fixed window ago, at least 24 hours. A
  mode set by `not-recorded`, and activity that reads `none` or `unknown`,
  never keep (PRD R1 to R4).
- A mode or wait record that fails its strict read keeps, naming the record,
  with no date and shown due (R5, R8).
- A deleted session's facts never keep. Only a Claude Code session can be
  told deleted, by its job entry being gone. Each session of a unit is read
  on its own (R6).
- Each keep is its own reason, ordered by session id and then by kind. It names
  its session and what it saw, and carries a look-again date worked out only
  from the facts: the activity time plus the window, or the set time plus a
  review period at least as long as the window. A keep past its date still
  keeps and is shown due, except the activity keep, which ends there (R7, R8).
- The keep shows in the preview (text and JSON) and in the pass's kept-unit
  lines, with the word `due` or `due: true` when due. It shows in niwa#549's
  listing once that exists (R9).
- The facts enter the rule through an input it already has, in one place. No
  path adds a check of its own. Every path that uses the rule applies the
  same keep, and the preview and the pass agree for the same records and
  clock (R10 to R12).
- A keep lasts only as long as its fact (R13). A person's `niwa destroy`,
  `cleanup` and `reset` still ignore the facts (R14).
- Reading the facts writes nothing (R15). It stays within niwa#697's
  transcript read bound and the pass's time budget (R16), and never surfaces
  transcript text (R17).

## Decision Drivers

- **One place decides.** The keep must come from a check inside
  `removal.Evaluate`, so the preview, the pass and both cleanups get it from
  the same code, and no caller gets a branch of its own.
- **One reader of the facts.** niwa#697's readers already apply the strict
  reads, the launch-record fallback and the transcript bound. A second reader
  in the removal package would duplicate the mode and activity words that
  niwa#746 already flags as duplicated.
- **Import boundary.** `internal/removal` may not import package cli. Facts
  have to reach the rule as data, the way liveness already does.
- **Agreement by construction.** The preview and the pass must get the same
  answer for the same records at the same time, so every date comes from the
  facts and the only clock is one the caller passes in.
- **Fits niwa#549.** That work's keep record is a hold read by the hold check,
  with a review date, a `due` state past it, and a `held by` listing line. A
  derived keep should land in the same slot so the listing needs nothing new
  for it.
- **Cost.** An activity read scans up to 8 MiB of transcript per session.
  The pass already runs under a 30-second deadline and leaves a unit it
  doesn't reach in place.
- **Fails toward keeping.** The rule's standing rule is that what it can't
  decide keeps. The PRD narrows it on purpose: unknown activity doesn't keep,
  but an unreadable record does.

## Considered Options

### Decision 1: Which existing rule input carries the facts, and where they are read

Resolved inline.

The rule has two inputs a session fact could ride. One is niwa#549's answer
to whether a unit is over. The other is the hold check, which niwa#549 extends
to read a keep record. The facts also have to be read somewhere: in package
cli by niwa#697's helpers, or in the removal package itself.

Key assumptions:
- niwa#549's over answer stays a gate the pass asks before `Evaluate`, never
  a check inside it, as its design says.
- niwa#549's keep record stays person-written, with no niwa writer.

#### Chosen: holds derived from the facts, read by one cli builder and decided by the hold check

The caller reads each session's raw facts with niwa#697's helpers and puts
them on a new `Unit.Sessions` field, exactly as it puts the liveness verdict
on `Unit.Liveness` today. One function in package cli builds that field, and
both places that build a `removal.Unit` for `Evaluate` call it. The hold
check, `checkHold`, turns the facts into keeps. It decides which facts count,
compares activity against the window, works out each date and marks it due.
The removal package holds every rule about what keeps, and package cli
holds only how to read a record. Nothing is written to disk: the keep exists
only in the verdict. That is what lets the preview stay write-free and a fact
that clears disappear at the next pass with nothing left to clean up.

#### Alternatives Considered

- **Make the facts a "not over" answer.** The over answer is asked before
  the rule runs and is never a keeping check. It carries no date and appears
  in no verdict, and niwa#549 forbids niwa from answering it on its own. It
  would also miss the Codex idle path and both cleanups, which don't ask it.
  Rejected: it can't give an ordinary keep and it puts a keep decision
  outside the rule.
- **Write a keep record from the facts.** niwa#549's keep record is one file
  per unit, with one owner, that a person or a handoff brief writes. Writing
  it from the facts would need a niwa writer that niwa#549 rejected, a merge
  with a person's record, a delete when a fact clears, and an exemption from
  "the session working after the record was written ends a hold". The
  preview would also have to write. Rejected.
- **A new check in the rule's order.** Mechanically as simple, but it's a new
  input rather than a reuse. It would also have to rebuild what the hold slot
  gets from niwa#549: not being asked whether the unit is over, the `held by`
  line, and the review and due states. Rejected.
- **Let the removal package read the facts itself.** It would need its own
  mode, wait and activity readers, since package cli can't be imported. It
  would also need the transcript path formula from `sessionattach`, and it
  would duplicate the words niwa#746 is trying to unify. Rejected.

### Decision 2: The activity window and the review period

Resolved inline.

The PRD bounds the activity window at no less than 24 hours, the idle grace a
Codex session gets. The review period for a mode or wait keep must be at least
the window.

Key assumptions:
- People stop for nights and weekends. A session a person typed in on Friday
  evening should still be there on Monday morning.

#### Chosen: a 72-hour window and a 14-day review period

`removal.ActivityWindow` is 72 hours, enough to carry a Friday evening turn
through to Monday morning. `removal.KeepReview` is 14 days, the time after
which a person's interactive choice or a wait record is shown due. Both are
constants in `internal/removal`, the one place they are named, and neither is
a setting. Removal can't be undone, so the window leans long. Being past the
review period changes only how a keep is shown, never whether it keeps.

#### Alternatives Considered

- **24 hours, the idle grace.** It's the PRD's floor, but a person's Friday
  turn would lapse before Monday. Rejected.
- **The observer's 30-minute person window.** That window decides whether to
  nudge a session, which costs nothing to get wrong. Rejected as far below
  the PRD's floor.
- **A workspace setting.** Nobody has asked for one, it adds a
  configuration surface, and it can be added later without changing the
  verdict's shape. Rejected for now.

### Decision 3: How a keep's date and due state travel

Resolved inline.

Today a `removal.Check` has no date. The preview prints every check's
evidence (`printVerdictsText`, and `printVerdictsJSON` as `niwa.verdicts/v1`),
and a pass prints one stderr line per kept unit for its first check
(`reportKeptUnit`).

#### Chosen: two new fields on `removal.Check`, rendered everywhere a check is

`Check` gains `Review time.Time`, which is zero when the keep has no date,
and `Due bool`. The hold check sets both. The evidence string carries the
same in words, for example `held by session 3f2a9c1e: mode interactive, set
by person; look again 2026-12-25` or `...; due`. The JSON verdict adds
`review`, an RFC 3339 time left out when zero, and `due` to each check.
`docs/guides/program-results.md` says adding a field keeps a kind's version.
The pass's kept-unit report prints one line per keeping hold check from
session facts, not just the first, so a unit kept for two sessions shows both.
niwa#549's listing reads the same two fields when it renders a held unit.

#### Alternatives Considered

- **Date in the evidence text only.** Programs couldn't read it, and niwa#549's
  listing would have to parse prose. Rejected.
- **A separate keep list beside the verdict.** It would be a second place
  keeps are reported, and it could drift from `Verdict.Checks`. Rejected.

### Decision 4: Finding a unit's sessions and telling a deleted one apart

Resolved inline.

The pass's selection keeps one mapping per instance path, and the last one
wins. The cleanups after a failed dispatch or watch stage pass a session id
only sometimes.

#### Chosen: every mapping that names the instance, with deletion read from the agent's own record

The builder lists the workspace's session mappings (`.niwa/sessions/`) and
takes every one whose instance path is the unit's. It ignores the session id
a caller happens to hold, so every path finds the same sessions. A mapping
for a `niwa watch` review session is skipped: niwa#697 doesn't record facts
for those. For a Claude Code session, `Deleted` is true when
`removal.SessionListed` reports no job entry for it. A Codex session is never
marked deleted, because niwa can't tell its deletion from idleness. A unit
with no mapping, like one the backstop judges, has no sessions and no
facts.

#### Alternatives Considered

- **Only the mapping the pass selected.** That misses a second session on the
  same instance and differs between paths. Rejected.
- **Also read facts under ids the launch records link to the instance.**
  This would recover facts left under an old id by a failed resume re-key.
  But it adds a second way to find a session that the rest of niwa doesn't
  use. Rejected; the PRD lists this case as a known limitation.

## Decision Outcome

Each pass reads the clock once and puts it on `removal.Policy.Now`. For each
unit it judges, one cli function, `unitSessionFacts`, finds every mapped
session of the unit and reads its facts with niwa#697's helpers. It puts
them on `Unit.Sessions` beside the liveness verdict. Inside `Evaluate`, the
hold check keeps the unit for each session fact that counts, as its own
`Check`. Each check carries a reason, a look-again date and a due flag,
worked out from the facts and `Policy.Now`. Every caller that already
renders checks shows them. So the preview, the pass, the opportunistic pass
before dispatch, create and watch, and both cleanups get the same keep, and
no code outside `checkHold` decides one. The window is 72 hours and the
review period 14 days, both constants in the removal package.

The single place the facts enter niwa's removal code is `Unit.Sessions`. Only
`unitSessionFacts` fills it, and it is called from the two places that build a
unit for the rule: `takeUnit` in `internal/cli/pass_act.go`, which serves the
pass and the preview, and `keptByRule` in `internal/cli/rollback_rule.go`,
which serves both cleanups. Only `checkHold` reads it. No other check, and
no caller, looks at a mode, a wait record or activity when deciding a unit,
so there is no second keep check. A test in package cli holds that line.

## Solution Architecture

### Overview

The change adds one data field on the rule's unit, one clock on its policy,
two fields on a keeping check, one builder in package cli, and one branch in
the existing hold check. Rendering code learns the two new check fields.

### Components

- `internal/removal/rule.go`: `Unit` gains `Sessions []SessionFacts`.
  `Policy` gains `Now time.Time`. `Check` gains `Review time.Time` and
  `Due bool`. `ActivityWindow` (72h) and `KeepReview` (14 days) are declared
  here.
- `internal/removal/session_keep.go` (new): the `SessionFacts` type and
  `sessionKeeps(Unit, Policy) []Check`. `checkHold` is split so the
  dispatch-retain marker's result and `sessionKeeps` are both returned:
  today's early returns (no `.niwa`, an unusable `.niwa`, no marker) end only
  the marker part, never the session keeps. It holds every rule about which
  facts keep.
- `internal/cli/removal_facts.go` (new): `unitSessionFacts(ctx, root,
  instancePath, jobsDir string, now time.Time) ([]removal.SessionFacts, bool)`.
  It lists mappings with `workspace.ListSessionMappings`, niwa's strict
  mapping reader, and keeps those whose instance path, canonicalized, equals
  the unit's. A mapping's `Agent` field gives the harness. A mapping marked as
  a `niwa watch` review is skipped, using the same marker
  `namesWatchReview` reads, checked per mapping and covered by its own test.
  For each session it builds a `sessionCandidate` with the existing
  `newSessionCandidate` in `session_target.go`, so `niwa sessions` and
  removal build candidates the same way. It then calls `sessionModeFact`, `sessionHold` and
  `sessionActivity`. Its bool is false when the context ended before every
  session was read.
- `internal/cli/pass_act.go`: `takeUnit` calls `unitSessionFacts` when
  building the unit. When it returns false, the unit counts as not reached
  and stays in place, in an acting pass as in the preview. `Policy.Now` is
  set once per pass, the backstop's included. After the gate, the re-read
  before removal (`actReap`) reads the facts again through
  `removal.SessionKeeps`: a mode or wait record set, or a person's turn,
  since the rule's read keeps the unit, and so does a read that doesn't
  finish. Reading the stores once per pass rather than per unit is
  niwa#852.
- `internal/cli/rollback_rule.go`: `keptByRule` calls `unitSessionFacts` the
  same way and sets `Policy.Now` once. When the builder returns false, it
  keeps the unit with the reason "its sessions' facts could not be read". It
  reports every keeping check from session facts, not only
  `verdict.First()`.
- `internal/cli/verdicts.go` and `internal/cli/pass.go`: render `review` and
  `due` in the text and JSON verdicts. `keptUnit` gains the `Check` it reports,
  so `reportKeptUnit` prints the date and `due`. The pass calls it once per
  keeping session hold.
- `internal/cli/removal_facts_test.go` (new): the guard test that lists the
  callers of the fact readers. Its allowlist names each caller by file and
  function: `unitSessionFacts` and the pass and cleanup paths that call it
  (`takeUnit`, `keptByRule` and `keptByRule`'s three callers in dispatch and
  watch), plus the existing readers that report facts without deciding a
  keep: `niwa sessions`, `niwa session facts`, the observer's per-session
  record, and the wait-record notes `niwa stop` and `niwa resume` print. Any
  other caller fails it, and so does an allowlist entry with no call site
  left. A second test runs the same scan over a fixture file that calls each
  reader from a function, a method, a closure and a package-level value, and
  fails unless every one is reported. A review of any new removal check still
  has to confirm it doesn't read the facts by another route, since the test
  only sees these readers.

### Key Interfaces

```go
// internal/removal
type SessionFacts struct {
    ID      string
    Deleted bool // Claude Code job entry gone; never set for Codex
    Mode    struct {
        Value      string    // "interactive" or "auto"
        SetBy      string    // "dispatch", "person", "agent", "not-recorded"
        SetAt      time.Time // launch record write time for "dispatch"
        Unreadable bool
    }
    Wait struct {
        Present    bool
        Reason     string // scrubbed, as niwa#697 reads it
        SetAt      time.Time
        Unreadable bool
    }
    Activity time.Time // zero for none or any unknown
}
```

`sessionKeeps` goes through `Unit.Sessions` sorted by `ID`, skips a
`Deleted` session, and for each session appends checks in the order mode,
wait, activity, unreadable records:

- Mode `interactive` with `SetBy` other than `not-recorded`: evidence names
  the session, the mode and who set it. `Review` is `SetAt` plus `KeepReview`,
  and `Due` is `Now` after `Review`.
- `Wait.Present`: evidence names the session and the wait reason. `Review` is
  `SetAt` plus `KeepReview`, with `Due` as above.
- `Activity` within `ActivityWindow` before `Now`: evidence names the session
  and the time. `Review` is `Activity` plus `ActivityWindow`, and `Due` is
  never set, because the keep ends at that time.
- `Mode.Unreadable` or `Wait.Unreadable`: evidence names the record that
  couldn't be read. `Review` is zero and `Due` is true.

Times that can't be trusted for a date don't produce one:

- A set time that is zero, or a mode, wait or activity time more than five
  minutes after `Now`, makes that fact keep the same way an unreadable record
  does: no date, and due from the start. Such a time can't come from niwa's
  own writers, so it is put in front of a person rather than trusted. This
  replaces a plain clamp, which would let a future-dated activity time keep
  for good with nothing shown due.
- A zero `Policy.Now`, from a caller that forgot the clock, keeps for every
  fact that would keep at any time and marks each due.

Each check's `Paths` is empty, since the facts live outside the instance. Its
`Name` is `CheckHold`.

`Deleted` is set only when the jobs root reads and the session's job entry
is plainly absent. A jobs root that can't be read, or an entry that can't be
read, leaves the session not deleted, so a read fault never costs a keep.

### Data Flow

1. A pass (or a cleanup) reads `now` once and sets `Policy.Now`.
2. For a unit it is about to judge, the caller calls `unitSessionFacts`. If
   the pass's context ends during the read, the unit counts as not reached
   and is left in place. The preview reports it the same way.
3. The caller sets `Unit.Sessions` and calls `removal.Evaluate`.
4. `checkHold` returns the marker hold (if any) followed by `sessionKeeps`.
5. `Verdict.Checks` carries those checks into the text and JSON preview, the
   pass's kept-unit lines, admission's way-out line (first check) and, once it
   exists, niwa#549's listing.
6. Nothing is written. The next pass reads the facts again, so a cleared fact
   simply produces no check.

## Implementation Approach

Two pull requests, in this order. The first lands everything below except the
four Claude-unit criteria, which land in niwa#845 once niwa#549's marked
removal is on main.

### Step 1: The rule

Add the `Unit`, `Policy` and `Check` fields, the constants, `SessionFacts`
and `sessionKeeps`, and call it from `checkHold`. Unit tests in
`internal/removal` cover each PRD case with a fixed `Now`. Those cases are
each setter, `not-recorded`, unreadable records, deleted sessions, two
sessions, the window edges, past-review due, and a recorded time after
`Now`.

### Step 2: The builder and its wiring

Add `unitSessionFacts`, call it from `takeUnit` and `keptByRule`, set
`Policy.Now`, and add the guard test over the callers of `sessionModeFact`,
`sessionHold`, `sessionActivity` and `buildSessionFacts`.

### Step 3: Output

Render `review` and `due` in `printVerdictsText` and `printVerdictsJSON`, and
print one kept-unit line per session hold in the pass report.

### Step 4: Functional tests and documentation

Add Gherkin scenarios in `test/functional/features/` for the PRD's acceptance
criteria that need the binary. These cover Codex units idle past the grace
with an interactive mode, a wait record or no facts, preview against pass,
the cleanups, destroy, cleanup and reset, the write-free preview and the
transcript marker. The four Claude-unit criteria are added once niwa#549's
marked removal exists.
Update `docs/guides/ephemeral-session-instances.md`, the guide that covers
reap and the removal rule, with which facts keep a unit and how the reason,
date and `due` read. It also says that a deleted session's facts don't keep
and that a session with no recorded mode isn't kept for its mode.

## Relation to Work in Flight

Two other drafts touch the same session facts and the watcher's markers.
Neither changes what this design keeps, and this design changes neither of
theirs.

**niwa#822 (due-question wake).** It keeps a finished dispatched session's
observer marker (`~/.niwa/observer/watched/<id>`) for up to 90 days so the
watcher can wake the session when a due question comes due. That is a
marker, not a unit: this design's keeps never read observer markers or due
questions, so a kept marker doesn't keep the instance, and a unit with no
mode, wait or recent-activity fact is removed whatever the watcher holds.
niwa#822 says the same from its side: a due question is deliberately not a
keep fact, removing the unit ends its marker keep through its `absent` job
reading, and its summary of this design's keeps (interactive mode by a
recorded choice or a wait record, due for review after 14 days; a person's
turn in the last 72 hours) matches the code. Its summary leaves out two
things this design adds: a mode or wait record that can't be read keeps,
undated and due at once, and a mode set by `not-recorded` never keeps.
Neither changes niwa#822's conclusions. One difference in reading the job
listing: niwa#822 plans a three-way reading (`present`, `absent`,
`unknown`, `jobstate.ReadPresence` from niwa#786) where `sessionDeleted`
here returns a bool. The two agree on every case (only a readable root with
no entry for the session is deleted or absent; an unreadable root or entry
is never deleted), and `sessionDeleted` should move onto `ReadPresence`
once it lands.

**niwa#780 (person alerts).** It alerts a person while the watcher records a
session waiting on a permission prompt or a question dialog, and lets a
route file keep the watcher running with no marker. None of that is a keep
fact here. A session the watcher flags `waiting_on_person` is kept only if it
also holds a wait record, is interactive, or had a person's turn in the
last 72 hours; a prompt nobody answered for three days keeps nothing. The
guide says so, because this design's wait keep reads "waiting on a person"
in its evidence and the two are easy to confuse. niwa#780's unwatched
entries skip the removal tree read and change nothing the rule sees.

## Security Considerations

**External artifact handling.** The facts come from files under the
workspace's launch store, from session mappings, and from the transcript.
An agent running as the same user can reach all of them. niwa#697's strict
readers refuse a link, a wrong owner, wrong permissions or an oversized file,
but that keeps out only accidents: the agent can write a well-formed record
of its own. The real control is direction. Every new input can only add a
keeping check, so a forged or broken record can make the rule keep a unit,
never remove one. The builder adds no parsing of its own.

**Forged times.** An agent can write a transcript turn that looks
person-typed, or a set time of its choosing. A plausible forged turn keeps
the unit for the 72-hour window and is shown with its time. A time more than
five minutes in the future keeps with no date and is shown due at once. That
way a forged far-future time can't hide behind a date nobody reaches. A
forged past time only shortens a keep. An agent that keeps forging fresh
turns keeps its unit for as long as it does so, and only a person's
`niwa destroy` ends that. That residual is accepted: the agent can already
keep its unit indefinitely by setting a wait record, which is shown due after
14 days.

**Read faults.** A jobs root or job entry that can't be read never marks a
session deleted. A cleanup whose facts can't be read in time keeps its unit,
and a pass leaves such a unit unreached. Every read fault falls toward
keeping.

**Cost as a lever.** A hostile instance could map many sessions or point at
large transcripts to slow the pass. Each activity read stops at niwa#697's
8 MiB bound, and the pass's deadline bounds the whole pass. Units the pass
doesn't reach stay in place, so the worst case is a delayed removal, never a
wrong one.

**Timing.** Facts are read just before `Evaluate`, and removal follows it.
A fact set in between is missed by that pass, just as a file written into an
instance after the walk is. The window is the same one every other check
already has, and the next pass sees the fact.

**Permission scope.** Nothing new is written, and no new process runs. The
builder reads the same files `niwa sessions` reads, as the same user.

**Supply chain or dependency trust.** No new dependency. The removal package
gains no import beyond the standard library's `time`.

**Data exposure.** The activity read takes only timestamps and turn origins
from the transcript, never message text, as niwa#697 already does. The wait
reason is shown as `niwa sessions` already shows it. It passes `clidoc.Clean`,
which strips control and escape characters, and a reason that fails it
reads as an unreadable wait record. Keeps from an unreadable state file can
disappear when a niwa command later sets that state aside and writes a fresh
one. The next pass then reads the new state, which is the intended result.
Evidence strings and the JSON verdict carry session ids, which the preview
already prints.

**Abuse by an agent.** An agent can keep its own unit by setting a wait
record, which is the record's purpose. It can't make itself interactive
through niwa without a person-typed turn. Writing the state file directly is
possible but only keeps. The review date and `due` state put a long keep in
front of a person, and a person's `niwa destroy` still removes the unit.

## Consequences

### Positive

- A unit someone is using or waiting on survives every removal path that
  defers to the rule, including today's Codex idle path and both cleanups.
- One reader for the facts and one check deciding from them. `niwa sessions`
  and removal can't disagree about what a session's mode is.
- The keep slots into niwa#549's hold, so its listing shows these keeps with
  no extra work.

### Negative

- A pass now reads transcripts, up to 8 MiB per mapped session of each judged
  unit. That's more I/O under the pass's deadline.
- A worker that sets a wait record and is never answered keeps its unit
  until a person looks. The `due` state surfaces it but doesn't end it.
- Facts left under an old session id by a failed resume re-key don't keep
  the unit.

### Mitigations

- The deadline already bounds the pass. A unit whose facts weren't read in
  time is left in place, never removed on partial facts.
- `due` shows in the preview and the pass lines. `niwa destroy` is always
  available to a person.
- The re-key case is listed in the PRD as a known limitation and is
  unchanged from today's behavior for those facts.
