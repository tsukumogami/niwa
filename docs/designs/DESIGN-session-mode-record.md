---
schema: design/v1
status: Draft
problem: |
  niwa can't say whether a person is expected in a dispatched session, shows
  the session's own reason to wait only as a retask guard, and has no record
  of when a person last typed in it. The mode is baked into launch settings
  Claude Code re-applies on every wake, so it can't change, and Claude Code
  labels niwa's own command-line prompts as typed, so the transcript alone
  can't separate a person from niwa.
upstream: docs/prds/PRD-session-mode-record.md
---

# DESIGN: Session mode record

## Status

Draft

## Context and Problem Statement

The PRD asks niwa to record three facts for every session started with
`niwa dispatch` and show them together: the current mode (`interactive` or
`auto`) with who set it, the session's wait record and reason, and the time a
person last typed in it. Each runs into a different part of niwa.

**The mode can't live where it lives today.** `niwa dispatch` resolves the
mode once and writes it in three places: `NIWA_DISPATCH_MODE` in the process
environment, the same variable in the `env` object of the `--settings`
document passed to `claude --bg`, and `dispatch_mode` on the launch record
(`.niwa-launch/<dispatch_id>.json`) and session mapping
(`.niwa/sessions/<id>.json`). Claude Code saves the `--settings` document with
the job and re-applies it on every wake. `niwa retask` refuses a wake whose
saved options differ from the launch record, and `niwa resume` refuses unless
the record's env, settings env and mode agree. So the value can't be changed
without relaunching the session. The PRD requires that switching the mode
change none of this (its R10): no edit to the launch record, the saved
settings or the variable, no new process, nothing appended to the transcript,
no wake. The current mode has to be a new record, seeded from the dispatched
one, and the variable keeps meaning "the mode at dispatch".

**The wait record already exists.** `niwa wait set --reason` writes
`niwa.held-for-person/v1` at `.niwa-launch/held/<session>.json` with strict
reads (no symlink, owner, 0600, size, schema, session match), and `niwa
sessions`, `niwa stop` and `niwa resume` show it as `held_for_person`. The
PRD wants one record, not two (R12), shown under the name `wait` in the facts,
with retask's `held-for-person` refusal and the existing member left alone.

**Nothing separates a person's turn from niwa's.** niwa puts text into a
session only as a command-line prompt: `claude --bg -- <prompt>` from
dispatch, resume and the watch review launch, and `claude --bg --resume <id>
-- <prompt>` from retask and watch continuation. Claude Code writes each
transcript entry with origin labels (`turnOrigin`, `promptSource`,
`origin.kind`), and it labels a dispatch prompt `human`/`typed`, exactly like
a person's input, while it labels messages from other sessions, task
notifications and its own turns as not human. No niwa code reads these
labels today. The PRD defines a person-typed turn as one the agent tool marks
as a person's that niwa did not deliver (R13), counts Remote Control typing,
excludes keep-alive self-wakes, and requires an unreadable origin to count as
not a person's. Activity must read `unknown`, never `none`, when niwa can't be
sure (R15), with reasons `no-transcript`, `agent-unsupported` (Codex) and
`beyond-read`. niwa may read at most 8 MiB of a transcript per call (R25) and
must never print, log or store message text (R16).

**Who is acting.** `niwa wait` decides inside versus outside by whether
`CLAUDE_CODE_SESSION_ID` is set; the PRD adopts that rule. A person changes
the mode from outside (R5) at any time; the agent can switch to `auto` in any
turn (R6) and to `interactive` only when the turn the call runs in is
person-typed, recorded then as the person's change arriving
`in-session-turn` (R7); anything else is refused `person-turn-required`. A
call inside one session naming another is refused `session-context` (R8).

**Surfaces and lifecycle.** A one-session facts read prints the reserved
`niwa.session.facts/v1` document and a text form (R17); `niwa sessions` gains
mode and activity in text and JSON (R18); both stay lock-free and write
nothing (R25). The facts belong to the session: they survive `niwa stop` and
`niwa resume` and a resume that rebuilds a gone instance (R20), follow the
session when resume gives it a new id (R21, which also fixes the hold being
left behind under the old id today), and go when reap or destroy ends the
session (R22). Reap and destroy never read them (R23). Only dispatched
sessions (mapping `Origin == "dispatch"`) have facts; others are refused
`not-dispatched` (R1). Docs follow (R24).

## Decision Drivers

- **Never touch launch posture.** The current mode must be readable and
  writable without changing anything resume and retask compare (R10).
- **One record per fact, in the launch store.** The mode record should sit
  beside `held/` and `stop-notes/` under `.niwa-launch/`, outside every
  instance, 0600 in 0700 (R26), with the same strict-read pattern, and the
  wait record stays the existing hold file (R12).
- **Fail safe on origin.** Any doubt about who typed a turn resolves to "not
  a person": an unknown label, a missing label, a parse failure, or a niwa
  delivery niwa can't rule out (R13, R15).
- **No message text leaves memory.** Reading activity may not write, print or
  log transcript text (R16).
- **Reads are cheap and lock-free.** `niwa sessions` reads every session;
  activity must read at most 8 MiB per session and take no lock (R25).
- **Works for sessions already running.** Workers dispatched before this
  change can't gain new hooks (their saved settings are frozen), so activity
  can't depend on a hook installed at dispatch.
- **Follows existing lifecycle paths.** Removal already runs
  `removeLaunchNotes` on reap and destroy and resume already re-keys the
  mapping; the new record should ride those paths, not add new ones.
- **Stable program output.** New members and refusal words go into the
  documented `program-results` contract; `held_for_person` and existing
  refusal words don't change.

## Considered Options

### Decision 1: Where the current mode is stored

Resolved inline.

The current mode needs a home that resume and retask never compare, that the
session's agent can reach only through niwa, that survives a stop, a resume
and a rebuilt instance, and that goes on reap and destroy. It also has to
answer for sessions dispatched before this change without a write (R4) and
fall back to the dispatched mode after a reap (R22).

Key assumptions:

- The launch record's `dispatch_mode` stays the dispatch-time value.
- flock is available where niwa runs; where it isn't, writers refuse with
  `concurrency`, as retask does.

#### Chosen: a lazily created session-state file in the launch store

`.niwa-launch/session-state/<session_id>.json`, schema
`niwa.session-state/v1`, holds the current mode and, for Decision 2, the
delivery ledger and the activity checkpoint. niwa writes it only on a mode
change or a checkpoint; until then it doesn't exist and the mode reads from
the launch record's `dispatch_mode` (set by `dispatch`), or `interactive`,
set by `not-recorded`, when that is empty. Writers hold a per-session flock
on `<session_id>.lock` beside it and replace the file by temp file and
rename; readers take no lock and read it strictly, as the hold is read (no
symlink, owned by the user, 0600, size cap, schema, session id match).
Resume's re-key moves this file and the hold together, and
`removeLaunchNotes` removes it with the hold and the stop note. This puts the
record beside two existing agent-unreachable notes with a tested read
pattern and an existing removal path, keeps dispatch unchanged, and makes the
R4 and R22 fallbacks fall out of the file's absence.

#### Alternatives Considered

- **A field on the session mapping.** The mapping lives in the workspace's
  config directory, is rewritten by resume and refresh swaps, and is an
  identity record; a person-written fact there would be overwritten by
  resume's rewrite unless every writer learned to carry it.
- **A field on the launch record.** Resume and retask treat record edits as
  drift, so every mode write would risk breaking relaunch checks.
- **Folding the hold into the new file.** One file per session, but it would
  change `niwa wait`'s record and readers, which the PRD keeps.
- **Separate files for mode, ledger and checkpoint.** Three strict reads and
  three removal entries per session for no gain over one file with one lock.

### Decision 2: Telling a person's turn from niwa's

Resolved inline.

Claude Code records a niwa command-line prompt with the same labels as
typing, so labels alone can't separate them, and only niwa's own commands
know when they delivered something. The reader must never decode message
text, must read at most 8 MiB, and read-only commands may write nothing.
Sessions dispatched before this change must be covered, so nothing can
depend on a hook installed at dispatch.

Key assumptions:

- Claude Code writes a woken session's user entry within 120 seconds of the
  wake command.
- Builds that don't write `turnOrigin` read as "not a person", which the PRD
  accepts.

#### Chosen: a delivery ledger matched by time, a label-only scan, and a write-side checkpoint

Each niwa wake delivery (a retask, or `niwa resume` with a prompt) appends
`{at, kind}` to the session-state ledger under the writer lock before the
delivery's commit point, and a refused or failed wake removes it. The
ledger keeps the newest 32 entries. The dispatch prompt needs no entry: the
first prompt-bearing turn of a dispatched session is niwa's by construction.

The scanner decodes each main-chain user line into a struct holding only
`type`, `isSidechain`, `turnOrigin`, `origin.kind`, `promptSource` and
`timestamp`, so `message` and `origin.body` are never decoded. A turn is
person-typed when its `turnOrigin` is `human` (or `origin.kind` is `human`
where `turnOrigin` is absent), it isn't the opening turn, and no ledger entry
claims it. Each entry claims the first human-labelled turn timestamped at or
after it and within 120 seconds, one turn per entry. Anything else, a missing
label or an unparseable line included, is not a person's.

The scan reads only the last 8 MiB. Writing commands (mode change, retask,
resume, stop, wait set and clear) store a checkpoint, the latest person turn
or none plus the transcript size scanned, under the writer lock. Read-only
commands use a person turn found in the tail; otherwise the checkpoint, when
the tail reaches back to the checkpoint's size; otherwise `none` when the
whole transcript fit in 8 MiB; otherwise `unknown` with reason
`beyond-read`. A missing transcript is `unknown`/`no-transcript`, and a Codex
session is `unknown`/`agent-unsupported`.

The agent's switch to `interactive` uses the same scan: it goes through only
when the latest prompt-bearing main-chain user turn is person-typed and no
ledger entry is newer than that turn.

How Claude Code labels a keep-alive self-wake and Remote Control typing is
unmeasured. The first activity issue captures both from live sessions as
fixtures; if a self-wake reads `human`, the scanner excludes it by whatever
field that check shows differs, and if none does, that issue stops and raises
the gap rather than counting self-wakes.

#### Alternatives Considered

- **Matching by prompt digest.** Needs message text in memory, and if Claude
  Code alters the stored content the match fails toward counting niwa's turn
  as a person's.
- **A marker line in every niwa prompt.** Needs message text to detect,
  changes what the agent reads, and a person could type the marker.
- **A UserPromptSubmit hook in launch settings.** Workers dispatched earlier
  can't get it, its ordering against transcript labels is unverified, and it
  would still need the ledger.
- **Caching activity on read.** Would make the facts read and `niwa sessions`
  write, which the PRD forbids.

### Decision 3: Commands and document shapes

Resolved inline.

The facts need a read for one session, a way to change the mode that follows
the inside and outside rule, and members in the list, without disturbing the
documents other commands print.

Key assumptions:

- No existing `niwa mode` command or alias collides.

#### Chosen: `niwa sessions <target>` for the facts, `niwa mode set` for changes, members on the list row

`niwa sessions` with no target lists as today; with a target it resolves it
the way retask and stop do and prints that session's facts as text or as
`niwa.session.facts/v1`. `niwa mode set <interactive|auto>` copies
`niwa wait`'s contract: inside a session it acts on that session and refuses
`--session` naming another with `session-context`; outside, `--session` is
required. It prints `niwa.mode/v1`. Each `niwa.session.list/v1` row of a
dispatched session gains `mode` and `activity` objects, and the text listing
gains MODE and ACTIVE columns when any row has a value. `clidoc.Session` and
`held_for_person` are unchanged. `niwa sessions` is where people already
look and is already read-only; copying `niwa wait` keeps the two commands
alike and lets them share their binding code.

#### Alternatives Considered

- **`niwa session facts` and `niwa session mode`.** The singular `niwa
  session` group is the worktree-session lifecycle, a different concept.
- **A top-level `niwa facts`.** A second entry point for what `niwa sessions`
  already lists.
- **Mode under `niwa wait`.** A mode switch isn't a wait.
- **`mode` and `activity` on `clidoc.Session`.** Would change the stop,
  resume and retask documents for no reader's benefit.

## Decision Outcome

The three choices fit together around one new per-session file. The
session-state file holds what niwa can't derive: the mode once someone
changes it, the ledger of niwa's own wakes, and the last activity checkpoint
a writing command saw. Everything else is derived at read time: the mode
falls back to the launch record, the wait record is the existing hold, and
activity comes from a label-only scan of the transcript tail with the
ledger subtracted. Because the file is created lazily and removed with the
hold, older sessions read `not-recorded` without a write, a resumed session
after reap reads its dispatched mode, and stop, resume and a rebuilt instance
leave it alone. `niwa sessions` shows all of it, for one session or for the
list, without taking a lock or writing, and `niwa mode set` is the one
writer of the mode, guarded by the same scan that computes activity so the
agent can claim a person's turn only when the transcript and the ledger
agree a person typed it.

## Solution Architecture

### Overview

A new store, `internal/workspace/session_state.go`, owns the session-state
file. A new package, `internal/activity`, scans a transcript's labels and
combines them with the ledger and checkpoint. `internal/cli` gains the
`niwa mode set` command, a target form of `niwa sessions`, and small hooks in
retask, resume, stop, wait, removal and resume's re-key.

### Components

- **`internal/workspace/session_state.go`.** `SessionState{Schema,
  SessionID, Mode *ModeFact, Ledger []Delivery, Checkpoint *Checkpoint}`
  with `ModeFact{Value, SetBy, Via, SetAt}`, `Delivery{At, Kind}` and
  `Checkpoint{LastPersonAt *time.Time, ScannedSize int64, At}`. Functions:
  `ReadSessionState(root, id)` (strict, lock-free; returns not-found,
  unreadable or the state), `UpdateSessionState(root, id, fn)` (flock on
  `<id>.lock`, read, apply `fn`, temp file plus rename, 0600 in 0700),
  `MoveSessionState(root, oldID, newID)` and `RemoveSessionState(root, id)`.
  It reuses the hold's strict-read helpers.
- **`internal/activity`.** `Scan(transcriptPath, maxBytes) (Turns, size,
  err)` reads the tail, decodes the projection struct per line and returns
  prompt-bearing main-chain user turns as `{At, Human bool, Readable bool}`.
  `Resolve(turns, size, maxBytes, state) Activity` applies the opening-turn
  rule, ledger claiming and checkpoint fallback, and returns
  `{State: at|none|unknown, At, Reason}`. `LatestTurnIsPerson(turns, state)`
  answers the agent check.
- **`internal/cli/mode.go`.** The `niwa mode set` command. It binds the
  session the way `waitBoundSession` does (inside) or resolves `--session`
  through `session_target.go` (outside), checks `Origin == "dispatch"`, runs
  the agent check for an inside switch to `interactive`, and calls
  `UpdateSessionState` to set the mode and refresh the checkpoint.
- **`internal/cli/session_facts.go`.** Builds the facts for one mapping:
  mode from the state file or the launch record, wait from `sessionHold`,
  activity from `internal/activity` (Claude sessions) or `agent-unsupported`
  (Codex). Used by the target form of `niwa sessions` and by each list row.
- **Hooks in existing commands.** Retask's `PreWake` appends a ledger entry
  and its `PostCommit` removes it on a refused result; resume appends one
  before launching with a prompt; retask, resume, stop and `niwa wait`
  refresh the checkpoint under the writer lock after their own work; resume's
  re-key calls `MoveSessionState` and moves the hold
  (`internal/cli/resume.go`); `removeLaunchNotes` in `internal/cli/on_reap.go`
  calls `RemoveSessionState`.
- **`internal/clidoc`.** `KindSessionFacts` stops being reserved; new
  `KindMode = "niwa.mode/v1"`; types `SessionFacts`, `ModeFact`, `Activity`;
  `niwa.session.list/v1` rows gain `mode` and `activity`. Reason words
  `not-dispatched` and `person-turn-required` join the reason list.

### Key Interfaces

The facts document:

```json
{
  "schema": "niwa.session.facts/v1",
  "session": { "...": "the clidoc.Session identity fields" },
  "mode": { "value": "interactive", "set_by": "person", "via": "outside",
            "set_at": "2026-12-07T13:05:42Z" },
  "wait": { "reason": "needs a decision on the schema", "set_at": "..." },
  "activity": { "state": "unknown", "reason": "beyond-read" }
}
```

`mode.set_by` is `dispatch`, `person`, `agent` or `not-recorded`; `via` is
present for `person` (`outside` or `in-session-turn`); `reason` is present
for `not-recorded`; `unreadable: true` replaces the rest when the state file
fails its strict read. `wait` is `null` when there is no hold and
`{"unreadable": true}` when the hold can't be read. `activity.state` is `at`
(with `at`), `none`, or `unknown` (with `reason`: `no-transcript`,
`agent-unsupported` or `beyond-read`).

The mode change document, `niwa.mode/v1`: `{schema, session, mode, set_by,
via?, set_at, changed}`, where `changed` is false for a switch to the
current mode (R9).

The state file, `niwa.session-state/v1`: `{schema, session_id, mode?,
ledger, checkpoint?}`, never printed.

### Data Flow

1. `niwa dispatch` is unchanged; the session has a launch record with
   `dispatch_mode` and no state file.
2. A read (`niwa sessions [<target>]`) resolves the mapping, reads the state
   file (or falls back to the launch record), the hold, and the transcript
   tail; it combines them and prints. Nothing is written or locked.
3. `niwa retask` takes the instance lock, and in `PreWake` takes the
   session-state lock to append a ledger entry and refresh the checkpoint;
   on a refused wake `PostCommit` removes the entry.
4. `niwa mode set` binds the session, checks dispatch origin, runs the agent
   check when needed, and writes the mode and checkpoint under the
   session-state lock.
5. `niwa resume` appends a ledger entry before a prompted launch, and on a
   re-key moves the state file and the hold to the new id.
6. Reap and destroy remove the state file, its lock file, the hold and the
   stop note together through `removeLaunchNotes`.

## Implementation Approach

### Phase 1: Session-state store

The file, its strict read, the locked update, the move and the removal, with
resume's re-key and `removeLaunchNotes` calling them (which also fixes the
hold left behind on a re-key).

Deliverables:
- `internal/workspace/session_state.go` and tests
- re-key and removal changes in `internal/cli/resume.go` and
  `internal/cli/on_reap.go`

### Phase 2: Transcript label scan and activity resolution

The projection scanner, the 8 MiB tail read, ledger claiming, checkpoint
fallback and the agent check, with fixtures for every origin class. This
phase also captures keep-alive self-wake and Remote Control labels from live
sessions as fixtures, and stops to raise the gap if a self-wake can't be told
apart.

Deliverables:
- `internal/activity` and tests, including a marker-text test proving no
  message text reaches output

### Phase 3: Ledger and checkpoint writers

Retask's `PreWake` and `PostCommit`, resume's prompted launch, and the
checkpoint refresh in retask, resume, stop and `niwa wait`.

Deliverables:
- hook changes in `internal/cli/retask*.go`, `resume.go`, `stop.go`,
  `wait.go`, with tests

### Phase 4: `niwa mode set`

The command, its binding, its refusals and its document.

Deliverables:
- `internal/cli/mode.go`, `internal/clidoc` additions, tests and a
  functional scenario

### Phase 5: Facts read and list members

The target form of `niwa sessions`, the facts document and text, and the
list's new members and columns.

Deliverables:
- `internal/cli/session_facts.go`, changes in `sessions_cmd.go` and
  `internal/clidoc`, tests and a functional scenario

### Phase 6: Docs

The CLI guide entries, `docs/guides/dispatch-interactive-mode.md`, and
`docs/guides/program-results.md`.

Deliverables:
- the three guides updated

## Security Considerations

**Untrusted transcript content.** The activity reader parses Claude Code
transcripts, which hold text from people, other sessions and tool output, and
which any process running as the user can write. The reader opens only the
transcript path niwa already resolves for the session, never a path taken
from the transcript. It reads at most the last 8 MiB and caps one line's
length, treating an over-long line as unreadable. It decodes each line into
a struct that holds only labels and the timestamp, so `message` and
`origin.body` are never decoded, and any parse failure reads as "not a
person". A turn dated in the future also reads as not a person's, so a forged
timestamp can't pin activity ahead. A test feeds a transcript with a known
marker string and asserts the marker appears in no output, log line or
record.

**The new record.** The session-state file is per-user, 0600 in a 0700
directory under the launch store, outside every instance. It is read with the
hold's strict checks (no symlink, owned by the user, mode, size cap, schema,
session id match) and written by temp file and rename under a per-session
flock. A failed check reads as `unreadable` and never stops a listing. No
privilege change, network access or new process is involved.

**Same-user forgery is a stated limit.** The session's agent runs as the same
user as niwa, so it can write the state file, the ledger, the checkpoint or
the transcript, and so forge a person's turn or a mode. That is the limit
`niwa wait` already has. The agent rule guards against niwa-started turns
flipping the mode; it is not a boundary against a hostile agent, and the
guides say so.

**Data exposure.** The facts show the mode, who set it, the wait reason and
an activity time to whoever can run niwa as that user, who already owns the
transcript. The wait reason is already in `niwa sessions --json` and `niwa
stop`; the text listing still leaves it out. No output carries transcript
text.

**Dependencies.** None are added; the reader uses the standard library's
JSON decoder and existing niwa helpers.

## Consequences

### Positive

- The mode can change without touching anything resume and retask compare,
  so switching never breaks a relaunch.
- Activity works for sessions already running, since it reads the
  transcript rather than a hook installed at dispatch.
- The reader never decodes message text, which removes the risk of leaking a
  prompt through the facts or a log.
- Re-keying the hold with the state file fixes the orphaned hold resume
  leaves today.

### Negative

- Activity depends on undocumented Claude Code labels; a build that changes
  them makes every turn read as not a person's.
- Time-window claiming can, in a narrow race, attribute a person's turn to a
  niwa delivery whose own turn never appeared.
- Long transcripts with no recent writing command read `unknown`
  (`beyond-read`) until a writing command refreshes the checkpoint.
- The agent check is a guard, not a boundary: an agent running as the same
  user can edit the files niwa reads.

### Mitigations

- The label read fails toward "not a person" and Phase 2 pins the labels in
  fixtures, so a change shows as failing tests, not as wrong facts.
- One turn per ledger entry and the 120-second window bound the race to one
  turn per delivery, and the effect is a missed activity update, never a
  false one.
- Retask, resume, stop, `niwa wait` and `niwa mode set` all refresh the
  checkpoint, so busy sessions rarely reach `beyond-read`.
- The PRD and the guides state the agent rule's trust limit plainly.
