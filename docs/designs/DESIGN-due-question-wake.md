---
schema: design/v1
status: Planned
problem: |
  koto's question record has nowhere to keep a due condition, and niwa's two
  unattended passes have no step that asks whether a question a session
  holds has come due. The scheduled `niwa watch --once` pass can resume only
  a review session whose pull request got a new head, and the session
  observer acts only on a session stuck on a dialog. A due condition needs a
  home on the question, an evaluator inside a pass that already runs, and a
  wake that reuses each kind of session's existing path exactly once.
decision: |
  koto's escalate question gains an optional `due` field in a closed
  grammar (a UTC minute, a merged pull request, an existing tag), vetted at
  raise time by `niwa due check`. The scheduled pass runs a due step after
  its review work that lists each covered session's open questions through
  koto, evaluates conditions with the clock and its own token, records a
  `came_due` event, and wakes review sessions through the continuation
  path. For dispatched sessions it leaves a notice in a per-workspace due
  store that the observer reads and acts on as a third request kind on the
  act the orphan-decision-return work (niwa#786) builds, sharing its
  per-question record, its owner read and the observer's limits. Each kind
  of session has one per-question record written before delivery, which
  makes "never twice" hold; the shared limits, a horizon and an off switch
  bound self-wakes.
rationale: |
  It keeps one evaluator and one wake path per kind of session, adds no
  process, timer or credential, and stores the condition where the
  question lives. A question belongs to one session, and a session to one
  kind, so each question has exactly one waker; reusing the observer's own
  act, record and limits keeps the observer at one wake path and one count
  per session. Keeping the condition grammar closed and the prompt fixed
  turns untrusted text into reads only, and making `came_due` a signal
  rather than an answer keeps every approval gate intact.
upstream: docs/prds/PRD-due-question-wake.md
decision_provenance: inline-resolved
---

# DESIGN: Due-question wake

## Status

Planned

## Context and Problem Statement

A session raises a question with `shirabe question raise`, which records it
in koto as an open decision of kind escalate on the raising koto session.
The question's identity is `<session>/<decision id>`. koto keeps a closed
list of subject fields on that record, and none of them can say "this comes
due later". So the first technical gap is storage: a due condition has to
live on the question itself, in one of three closed kinds (a UTC minute, a
merged pull request named by owner, repository and number, or a tag that
exists in a named repository), and koto's open-question listing
(`koto decisions open --at <session-or-anchor>`) has to show it. It is
parsed strictly when the question is raised: an unknown kind, a malformed
field, a second condition or a repository outside the workspace is refused
and records no question.

The second gap is evaluation. niwa runs two passes with nobody present. The
scheduled pass is `niwa watch --once --scheduled`, started by an OS timer
(`internal/cli/watch_scheduled.go`, `internal/watch/scheduler/`), every 5
minutes by default, under a per-workspace pass lock. It already holds a
GitHub token and already resumes a review session it staged
(`continueReview` in `internal/cli/watch_continue.go`), but only for a new
pull request head. The session observer, `niwa observe run`
(`internal/observe/`), passes every 120 seconds over sessions with a watched
marker, and its `Decide` step acts only on dialog classes; an idle session
returns early. Neither pass reads koto today except through the dispatcher
helpers in `internal/cli/koto_dispatcher.go`, and koto isn't on the
scheduled pass's binary list. The design has to add a due step to the
scheduled pass that finds the open questions each covered session holds,
through a koto command keyed by the session id niwa already records, reads
each condition with the clock or the existing token, and treats a
condition it can't read as not due on that pass.

The third gap is the wake. Each kind of session already has one wake path,
and the requirement is that nothing adds a second. A review session that
`niwa watch --once` staged is resumed by the scheduled pass through the
continuation path, after the same two checks a continuation makes today
(the review settings re-applied with a matching digest, and the sandbox
setting kept). A session `niwa dispatch` started is woken only by the
observer through `observerUnstick` and the retask core. So the scheduled
pass can't wake a dispatched session; it has to hand the observer a due
notice naming only the session and the question's identity, and the
observer has to re-check that the question is still open and then wake the
session itself. That is new observer behavior: today it never wakes an idle
session, and it stops watching a session once it classes it finished or
gone.

Every wake is recorded against the question's identity before delivery, so
a crash can lose a wake but never repeat one. Several questions due for one
session become one wake naming all of them. The prompt is fixed wording
plus decision ids and the session's own anchor, with no text from any
record. A wake waits, and is not recorded, when the session is in a state
the observer already leaves alone (a person active within 30 minutes, a
dialog, a running turn or background task, a hold record, or the daemon
down); on a host where the observer isn't armed, a dispatched session's
wake is recorded as one the observer would have made. Finally, a `/scope` or `/work-on` run that
ended waiting on a question has to carry on when the question comes due,
not only when it is answered, which is a change to shirabe's entry points
rather than to niwa.

## Decision Drivers

- **One wake path per kind of session.** Review sessions wake from the
  scheduled pass; dispatched sessions wake only through the observer.
  Nothing may create a second path (PRD R9, R10).
- **At most one wake per question, ever.** The record is written before
  delivery by the one pass that can wake the question's session (R11).
- **One act, one record and one count in the observer.** The observer
  already has, or is gaining, three reasons to act on a dispatched session:
  a dialog (main), a stop it can undo (niwa#740) and a parent gone for good
  (niwa#786). A due wake is a fourth reason on the same act, under the same
  limits (6 delivered wakes per session in 24 hours, 12 acts per host in
  an hour, 3 attempts while a dispatched session stays put), the same
  decision line and the same per-question
  record #786 adds, not a parallel path beside them.
- **No new process, no new credential.** The due step rides the scheduled
  pass and its existing GitHub token; between passes only the observer
  runs (R6, R19).
- **niwa reads koto only through koto commands**, never its store, and
  degrades to a no-op when koto is absent or too old (R5, R22).
- **Untrusted text never reaches a prompt or a command.** Conditions come
  from a closed grammar; the prompt carries only fixed text, decision ids
  and the session's own anchor (R3, R13).
- **Bounded cost.** The due step spends at most 30 seconds of a pass and
  never changes the pass's review-staging outcome (R21).
- **Reuse what exists.** The pass lock, the continuation checks, the
  observer's deferral reasons and wake path, `niwa watch status` and the
  observer record are all already there; the design adds to them rather
  than beside them.
- **Fit the observer work in flight.** The keep-watching rule has to hold
  against main's marker drop and against niwa#780's change to the
  watcher's exit; the notice reader has to ignore #780's unwatched
  entries and its route file; and a holder that niwa#777's removal rule
  reaps has to end cleanly.
- **Changes in other repos stay narrow.** koto gains a due field and its
  listing; shirabe gains the raise flag and the entry-point carry-on. Each
  is a separate issue in its own repository.
- **Testable without waiting.** Time conditions must be testable with a
  clock the test controls, and GitHub reads with a fake.

## Considered Options

### Decision 1: Where the due condition lives and how niwa reads it

Resolved inline.

A due condition has to sit on the question itself, show in koto's
open-question listing, and be refused at raise time when it isn't one of
the three kinds, is malformed, comes twice, or names a repository outside
the workspace. koto's escalate subject is a closed list of fields
(required `question`, `text`, `recipient`; optional `packet`, `label`,
`need`, `state`, `key`, `links_to`), and only niwa knows the workspace's
repositories.

Key assumptions:

- A review session's koto sessions list under the same
  `anchor-<agent session id>` that dispatched sessions use, because
  koto's start hook creates that anchor for every agent session; niwa
  sets nothing for it (Phase 2 pins this with a test).
- `koto decisions open --format v1` prints subject fields, so the new
  `due` field shows with no listing change of its own. The listing must
  also print each question's raise time, which niwa orders the cap by;
  Phase 1 adds it if the listing doesn't print it today.

#### Chosen: An optional `due` subject field in a closed grammar

koto's escalate subject gains one optional field, `due`, holding one
string in one of three forms: `time:<YYYY-MM-DDTHH:MMZ>`,
`merged:<owner>/<repo>#<number>`, or `tag:<owner>/<repo>@<tag>`. koto
parses it when the decision is recorded and refuses an unknown kind or a
malformed value. One field holds one value, and the raise flag is where
a second condition would arrive: `shirabe question raise` refuses a
repeated `--due` with reason `malformed`, naming the condition, and
records no question; a single value holding two conditions fails the
grammar as `malformed` in `niwa due check`. `shirabe question raise --due <condition>`
writes it, after calling `niwa due check <condition>`, which exits 0, or
1 with one reason word (`unknown-kind`, `malformed`,
`outside-workspace`) that shirabe passes on in its refusal. With no niwa
on PATH, `--due` is refused, since nothing could wake the question.

niwa reads the open questions a session holds with
`koto decisions open --at anchor-<session id> --format v1`, using the
anchor name `internal/cli/koto_dispatcher.go` already derives. koto does
the join from anchor to sessions to questions, so niwa never reads koto's
store. A koto that is absent, or that refuses the `due` field, makes the
due step a recorded no-op.

#### Alternatives Considered

- **A niwa file per question.** Rejected: it splits a question's state
  across two stores that can disagree about whether it's open.
- **Free text parsed by niwa when evaluating.** Rejected: a bad condition
  would be found only after the asker had gone idle, and free text is the
  route by which read text becomes something niwa acts on.
- **A `due` key in shirabe's question content.** Rejected: content is
  rendered text, not a field koto can list or filter.

### Decision 2: The due notice, the wake record and keeping a session watched

Delegated to /decision.

The scheduled pass evaluates conditions but must never wake a dispatched
session; the observer is the only wake path for those. The two passes
share no directory today: the pass keeps its state in `~/.niwa/w-<key>/`
(0700), the observer in `~/.niwa/observer/`. The observer acts only on
dialog classes, and it removes a session's watched marker the moment the
session classes finished or gone, so a `/scope` session that raises a
question and ends its turn usually loses its marker within one 120-second
observer pass, before any scheduled pass sees the question. The wake
record must be per question, be written before delivery, and survive
marker removal and `niwa resume`.

A question belongs to one koto session under one agent session's anchor,
and that agent session is either a review session or a dispatched one,
never both. So only one pass can ever wake a given question: the
scheduled pass for a review session's, the observer for a dispatched
session's. The once-per-question record doesn't have to be shared by the
two passes; it has to be the record of the pass that wakes. For the
observer, the orphan-decision-return work (niwa#786) already adds a
per-question record to the observer's act, `told`, and a due wake uses it
rather than adding a second, with each entry keyed by the kind of tell so
the two acts don't suppress each other (below).

Key assumptions:

- A question identity `<koto session>/<decision id>` fits a closed
  character set and can be encoded into a file name and back; if not,
  files are keyed by a hash with the identity inside.
- The observer can make one owner ask per session that has a notice,
  through #786's runner; when the ask fails, the notice waits.
- Keeping the existing observer alive longer, while a finished session
  holds a question not yet due, is acceptable: no new process exists, the
  existing one lives longer, only on an armed host, and for at most 90
  days from its first finished pass (`due_keep_origin`).
- A file under `~/.niwa/w-<key>/` that the observer reads through the
  marker's own workspace root is as trustworthy as the marker: both are
  0700, owned by the user, and on the list of places agents can't write.
- niwa#786 lands `UnstickRequest.Kind` and `Identities`, `PendingWake.Kind`
  and `Identities`, the `told` field on the unstick state, the
  `question-owner` ask on the workspace-answers runner, and the
  `identities` field on the decision line (#786 says its line carries the
  identities but doesn't name the key; naming it `identities` is an ask
  of #786) before the observer's due path
  is built. The due path adds a value to each; it doesn't add the fields.
  Besides the `identities` key name above, three changes to #786's
  rules are asks of #786 (four asks in all), made before Issue 11 of the
  plan starts: `told` is keyed by identity and then by the kind of
  the act that told it (`identity -> {kind -> at}`), so one identity can
  hold an `orphan-return` and a `due-wake` entry side by side, with the
  64-entry cap counting identities; the `question-owner` request
  can carry an `open` list that the answer echoes back filtered (Decision
  5); and `told` is written at a different point for each kind: for
  `due-wake` on any sent result, delivered or not, and for
  `orphan-return` only after a delivered send, as #786 already writes it
  (Decision 2 says why the two differ), so #786's `told` rule names
  both. A due-only ask for a live parent sends empty `ParentFacts` and a
  zero `goneSince`, which the owner command reads as "not an orphan
  return". Three asks of #740. First, its CLI commands take
  `unstick/<sid>.lock`, not the retask core, since `observerDueWake`
  already holds that lock around its core call and a second `flock` on a
  new descriptor would block on it. Second, its observer pass takes that
  lock once per session with a try-lock, skips a held session rather
  than waiting out a due act's retask run, and reuses that one hold for
  every write it makes to the session's state rather than taking the
  lock per write (a per-write lock on a second descriptor would fail its
  try-lock against `startAct`'s own hold and skip every act). Third,
  every `host.json` write it makes, `boot_time` included, re-reads and
  writes under `unstick/host.lock`, so it can't overwrite an `acts`
  entry the scheduled pass just appended. Apart from the asks, and
  needing nothing new from #740, its own in-flight act
  (`stop.in_flight`) counts as "another act in flight" for
  `act-pending`. If #786 or #740
  doesn't take them, the observer half of
  this design comes back for review rather than working around them.

#### Chosen: A due store for the scheduled pass, #786's record for the observer, and marker retention while covered

The scheduled pass's due state lives in `~/.niwa/w-<key>/due/`, with
atomic 0600 writes and strict reads that refuse symlinks, other owners,
group or world bits and oversized files:

- `notices/<sid>/<qid>.json` holds `{schema, session_id, question,
  left_at}`, one file per due question of a dispatched session, written
  only by the scheduled pass under its pass lock. It carries no workspace
  root, no path and no text from any record.
- `covered/<sid>.json` holds `{schema, session_id, checked_at,
  holds_due}`, written by the scheduled pass on every pass for every
  dispatched session it evaluates, saying whether the session holds any
  open question with a due condition that still counts. It isn't named
  `held/`: `<root>/.niwa-launch/held/<sid>.json` is the hold record the
  deferral list reads, and one word for two files that mean opposite
  things (wake me later, don't wake me) is a trap for every reader.
- `woken/<qid>.json` holds `{schema, question, session_id, kind, by,
  started_at, confirmed_at}`. For a review session it is the wake record:
  created with an exclusive create as a claim before delivery, its
  existence means "never wake this question again". `confirmed_at` is set
  after delivery; a record with no `confirmed_at` is a lost wake, shown
  and never retried. A claim is removed only when the wake is refused
  before anything was sent. For a dispatched session it is the pass's
  copy of the observer's record: when the pass reads a question's
  identity in the session's `told` with kind `due-wake` (below; an
  `orphan-return` tell is not a due wake and isn't copied) and the same
  identity is among the open questions the pass just listed at that
  session's own anchor, it writes `woken/<qid>` with
  `kind: dispatched`, `by: observe` and `confirmed_at` set to the told
  time; on a `by: observe` record `confirmed_at` means "told", not
  "delivered", since a lost act also writes `told`. The observer never reads or writes `woken/`. The copy exists
  because `told` is removed with the session's marker, and a session
  planted again under the same id after that (a hand-run `niwa resume`
  that keeps the id) starts with an empty `told`; the pass skips any
  question with a `woken/` record whatever the session's kind. #740's
  bring-back of a gone entry is different: it resumes the session under
  a new id and moves its marker and unstick state there, but its
  questions stay at `anchor-<old sid>`. The due step doesn't follow that
  move. It reads the old id as `absent`, so those questions are named
  `holder-gone` and get no wake; the PRD lists this as a known
  limitation. The
  scheduled pass prunes a record only on a positive answer from koto that
  its question is closed: the history document's own resolution
  (`open: false` with a non-null `answer` or `closed_by`), never a scan
  of its entries for outcome words, since koto lists every `answer`
  entry aimed at the question, including ones that don't count (an
  answer from a session that isn't the addressee). The question must
  also be absent from the same pass's open listing at its anchor. koto
  works closure out on every read, and a readdress or the removal of the
  answering session can reopen a question, so the first closed reading
  doesn't prune: it stamps `closed_seen_at` in the record, any later
  open reading clears the stamp, and the record is pruned only once it
  has read closed for 7 days, or when the history read reports the
  raiser's session gone (a question whose raiser is gone can't reopen).
  A question reopened within the window finds its record and isn't
  woken again; one reopened after it can be woken once more, which the
  PRD lists as a known limitation. A koto error, an empty listing, a
  missing anchor or mere absence from the open listing prunes nothing.
  Notice removal, `reported/` clearing and the `lost` count use the
  same resolution reading but act on it at once, since acting early
  there loses a wake rather than repeating one.
- `reported/<qid>.json` holds `{schema, question, reason, reported_at}`,
  where `reason` is `cant-be-met` or `holder-gone`: the record that the
  pass has already named this question in its status, so a later pass
  doesn't name it again. A `cant-be-met` record is removed when the
  condition next reads as anything else (a reopened pull request reads
  `not-met`), so a later close is reported again and a later merge wakes;
  every record is removed when its question closes.
- `cursor.json` holds `{schema, after}`, the session id the last pass's
  GitHub reads stopped after, so the next pass starts its round-robin at
  the session after it.
- `ran.json` holds `{schema, at}` and is rewritten by every due step that
  ends `complete` or `timeout`, whatever it read; it is the observer's
  only signal that a due step is running on the host (Decision 2's keep
  rule).

`<sid>` is always a session id that passed `workspace.ValidSessionID`
before it becomes part of a path; anything else is skipped.

`<qid>` is the validated question identity encoded with lowercase
unpadded base32, which is injective, so two identities never share a file;
anything outside the character set is refused and never becomes a path,
and a claim's stored `question` must equal the identity its name decodes
to or the file is treated as untrusted.

The observer finds the store through `WorkspaceKey(marker.workspace_root)`
and trusts from a notice only the question identity, and only when the
directory name, the file's `session_id` and the marker agree. It reads
notices only for sessions it watches through a dispatch marker: an entry
niwa#780 adds for a session with no marker (its record lines carry
`watched: false`) is never looked up in the due store, and #780's route
file, `~/.niwa/observer/watched/alert-route`, is not a marker (it has no
`.json` suffix, so `ReadMarkers` never returns it) and is never read as
one.

`internal/observe` doesn't read the due store itself. Its import test
forbids `internal/watch` and `internal/workspace`, transitively, and
`internal/due` needs `workspace`, so a reader inside `observe` would be a
second parser of the same files. Instead `internal/cli` supplies two
functions on the watcher's `Config`, the way #786 passes its parent facts
and owner ask: `DueNotices(m Marker) ([]string, error)` returns the
validated identities of the marker's session's notices (running the
store's trust check, so an untrusted store is an error the observer
records as `store-untrusted`), and `DueKeepFacts(m Marker)
(observe.KeepFacts, error)` returns the `KeepFacts` struct under Key
Interfaces (whether a due path runs, the `covered/` stamp's presence,
`checked_at` and `holds_due`, and the three-way job reading); on an error
or an untrusted store it keeps nothing, and
the session drops as on main. `observe` sees identities, times, booleans and the
three-way job reading (`jobstate.Presence`, from a package that imports
only the standard library), never a due file. A
nil function means no due path, so the observer builds and runs as today
until Issues 12 and 13 wire them (`DueNotices` in Issue 12,
`DueKeepFacts` in Issue 13).

**The observer's per-question record.** For a dispatched session the
record is #786's, on the session's unstick state
(`~/.niwa/observer/unstick/<sid>.json`), and the due path follows #786's
rules for it with two differences, named below (when `told` is written,
and what a restart does with a lost act):

- From the decision until the act finishes, the identities a due wake
  names are in the act's own request (`UnstickRequest.Identities`, with
  `Kind: due-wake`), behind the act's `InFlight` mark, which is written
  before the stop. That request is the record written before delivery
  that R11 asks for.
- A stop that settled without a wake leaves a `PendingWake` with
  `Kind: due-wake` and the identities, which the watcher's
  `finishPending` delivers on a later pass after the due re-check (below),
  or drops with the re-check's settled word.
- After a wake that was sent, delivered or not (main's `settleAct` test,
  `delivered || res.Sent`, which takes in every state in main's
  `retaskWakeSent`: `wake-unconfirmed`, `copy-started`, `copy-left` and
  `woke-with-drift`), the pass that drains the act's outcome
  writes each identity to `told` with kind `due-wake`. This is the first
  difference: #786 writes `orphan-return` entries only after a delivered
  send, while the due path writes on any sent result, so a
  sent-but-unconfirmed wake is never sent again. A second orphan message
  is harmless and a second due wake is what R11 forbids, which is why the
  two differ. Because `told` is #786's field, the difference is one of
  the asks of #786 in this decision's Key assumptions above, so #786 takes it
  explicitly rather than finding a second writer with a different rule. Each path filters `told` by its own kind only: a
  question told it was orphaned can still come due and be woken for that,
  and a question woken for being due can still be returned as orphaned
  later. They are different messages, and one shouldn't silence the
  other. An identity can hold one entry of each kind. `told`'s 64-entry
  cap and its all-or-nothing rule (`told-full`) apply unchanged across
  both kinds, checked as #786 checks it, at decision time: `DecideDue`
  writes `leave` with `told-full` before any act starts when the
  identities wouldn't fit, so the drain's write after a sent wake never
  fails on the cap. A due wake names at most the 10 questions the per-session
  cap lets through.
- The second difference: #786 leaves the identities of an act lost before its
  stop untold, because a second orphan message is harmless. A second due
  wake is what R11 forbids, so a restart that finds an `InFlight` act of
  kind `due-wake` writes its identities to `told` before it decides
  anything else for that session, whatever point the act reached. Then
  it follows main's `recoverLostAct` split: a session still running gets
  the `cant-tell` line with `outcome-lost`. A stopped class alone doesn't
  prove the wake never landed, since a woken worker soon ends its turn
  and reads `finished`. So the due branch rebuilds a `PendingWake` only
  when both checks show nothing was delivered: `observerWakeLedgered`
  (the ledger check `settleAct` already uses) reads the ledger and finds
  no observe entry since `InFlight`, and the transcript still ends on
  `in_flight_turn`, the turn id recorded before the stop in the same
  atomic write as `in_flight_kind`. Anything else (an entry found, an
  unreadable ledger, a later turn, an empty `in_flight_turn` or a
  transcript unreadable at restart, as `finishPending` already treats an
  empty `TurnID`) gets `cant-tell` with `outcome-lost`
  and no pending wake. Only a session that passes both is owed a wake,
  which `finishPending` finishes as the same act (below). Main's `finishPending`
  drops any pending wake whose class is `finished` as `wake-stale`; a
  due-wake `PendingWake` is exempt from that one test, since a finished
  holder is the keep rule's main case, and goes to the due re-check
  instead. A crash can lose a due wake; it never repeats one.

The pass copies `told`'s `due-wake` entries into `woken/` (above), so the
record outlives the unstick state, which the watcher removes with the
marker.

**Keeping a finished holder watched.** On main the watcher drops a
session's marker, and its unstick state with it, right after the pass
that classes it `finished` or `gone` writes its line: the pass collects
those sessions in `finished` and, once the record is appended, calls
`RemoveMarker` and `RemoveUnstickState` for each
(`internal/observe/watcher.go`, the loop after `appendRecord`). The keep
rule is one filter on that list, applied before the loop:

Two new optional fields on the unstick state carry the keep's times.
The first pass that classes a session `finished` records that time in
`due_kept_since` when it is unset; a pass that classes the session live
(any class but `finished`, `gone` and `can't tell`) clears it, so a kept
session that wakes and finishes again gets a fresh 24-hour no-stamp
window. A `can't tell` pass leaves it as it is: main's `Classify`
returns `can't tell` for a transient fault (an unreadable listing,
transcript or tree), which says nothing about whether the session ran.
The same first finished pass records `due_keep_origin` when it is unset,
and nothing clears it: it lasts as long as the unstick state, so only a
dispatch or resume that plants the marker again after a drop, with a
fresh unstick state, starts a new one. The rule reads both and the
`covered/` stamp (through `DueKeepFacts`):

- The keep rule sits behind `niwa observe arm`. It applies only on a
  pass whose `canAct` is true: the same single computation main's pass
  makes before it decides (the armed marker reads as armed, the host
  isn't ledger-latched, and an actor is wired), which gates every act,
  the due act included. The rule takes that value from the pass; it
  isn't a second read of the armed marker, and `DueKeepFacts` doesn't
  carry it, since the armed marker is the observer's own file under
  `~/.niwa/observer/`, not the due store's. On a pass where `canAct` is
  false, a `finished` session drops as on main whatever its stamp says,
  so an unarmed host keeps no marker only to write `would-act` lines,
  and a host the observer disarms itself (a failed accuracy condition
  or a missing ledger entry) drops its kept markers on its next pass.
  So does a pass on which main's `readArmed` can't read the armed
  marker or the arm summary: that fails toward dropping, at the cost of
  a kept session's wake, never toward keeping. Two exceptions hold
  whatever `canAct` says. The in-flight and owed-act guard below holds
  for an act already started; on a host that can't act it ends with the
  pending wake's 24-hour `wake-stale` age, which applies to a due-wake
  `PendingWake` as to any other, since `finishPending` runs its own
  staleness checks before `canAct`, as main runs them before `Decide`
  (`actor.go:315-316`): an empty turn id, `PendingWakeMaxAge` (24
  hours from `StoppedAt`), and the class checks (not stopped, `gone`,
  `finished`), of which only `finished` is waived for a due-wake
  pending wake, and a due-wake `StoppedAt` after now counts as stale.
  In `finishPending` the 90-day cap comes next, before `canAct` too, and only when the
  pass classes the session `finished`. `instanceGone` and `pendingWakeStale` aren't among them:
  they run in `observerDueWake`'s rerun of the act, as they do in
  `observerUnstick`'s. And a `finished` session (never a `gone` one)
  whose `told` holds a `due-wake`
  entry written after its stamp's `checked_at` is kept until a stamp
  newer than that entry is written, and at most 24 hours from the entry:
  the scheduled pass copies `told` into `woken/` before it stamps, so a
  newer stamp means the copy has run. Without it, a ledger latch on the
  pass that drains a delivered due wake would drop the marker, and
  `told` with it, before the copy, and a session planted again under the
  same id could be woken a second time. A session dropped while the
  host was unarmed and armed later isn't kept again: its notices stay
  with the scheduled pass, and it is woken only if a later dispatch or
  resume plants a marker again, the same bound as the day of `unknown`
  readings below.
- A `finished` session is kept (left out of the drop list, marker and
  unstick state kept) when its stamp has `checked_at` after
  `due_kept_since` and within the last 24 hours, `holds_due: true`, and
  the runner still lists it (the three-way job reading is `present`, or
  `unknown` with a fresh stamp, as the last bullet says).
- Whatever its stamp says, a `finished` session is kept only until 90
  days after `due_keep_origin` (`KeepMax`), the same span as the
  gone-holder age bound and the time horizon; after that it drops as on
  main. This bounds the watcher's lifetime for a live holder whose
  condition is a merged or tag condition that never comes due, on main
  as it stands, without waiting for removal to reap the unit (niwa#777's
  keeps and niwa#549's removal, below). A due wake doesn't reset
  `due_keep_origin`, and neither does a `can't tell` pass or a person's
  resume while the marker stands, so a chain of questions planted at
  the session's anchor, each due shortly before the cap and each waking
  the session and letting it finish again, can't stretch the keep past
  90 days from the first finish under that marker; neither can the
  holder re-raising its own questions. After the drop, the window starts
  again only when a dispatch or a resume plants a marker anew. Writing
  koto sessions can't do that; whoever can run `niwa dispatch` or `niwa
  resume` can, but that already runs the session, so it gains nothing a
  due wake would add. Once a finished session is past its cap,
  `DecideDue` starts no due act for it, even on a pass where the `told`
  level below still holds its marker, and writes `leave` with
  `keep-expired`; `finishPending` drops a due pending wake past the cap
  with the same line and sends nothing. So that last day only lets an
  earlier wake's record be copied and never wakes the session again.
  A question still open when the window ends keeps its notice
  and its `covered/` stamp, so the scheduled pass goes on reading it,
  and the session is woken only if a later dispatch or resume plants a
  marker again.
- With no stamp written since `due_kept_since`, the session is kept for
  at most 24 hours from `due_kept_since`, the time the scheduled pass
  gets to stamp it, but only where a scheduled due step is running:
  `DueKeepFacts` returns `Enabled: false` unless the marker's workspace
  due store's `ran.json`, which every completed due step rewrites,
  shows a due step ran within the last 24 hours. A host with no
  schedule, or one whose due step stopped, keeps nothing past the two
  exceptions (an owed or in-flight act, and an uncopied `told` entry)
  and drops a finished session as on main once they
  end. While the `told` exception holds a session on an armed host
  whose due step stopped, `DecideDue` can still wake it for a notice
  left from before, and that wake's `told` entry renews the exception;
  each identity is woken once (`told`), so this ends when those notices
  are used, within the limits and the cap. After the window the marker
  drops as today.
- A `finished` or `gone` session with a `due-wake` act in flight or an
  owed `due-wake` `PendingWake` is kept whatever the stamp or job
  reading says, until that act drains (a `gone` one then drops as
  below); the drain writes `told` from the request it holds in memory, so a drop never removes
  `in_flight_identities` or a pending due wake mid-act.
- Everything else drops as today: a pass that can't act, a keep past
  its 90 days, a stamp after the finish with
  `holds_due: false`, a stamp older than 24 hours, a job reading of
  `absent`, and every `gone` session. A job reading of `unknown` says
  nothing about the session (PRD R15): the marker is kept while the
  stamp is fresh, and since the scheduled pass writes no stamp on an
  `unknown` reading, a listing that stays unreadable drops the marker
  within 24 hours through the freshness check. A gone holder can
  never be woken; the `covered/` stamp alone keeps the scheduled pass
  reading its questions.

The 24-hour freshness bound is the whole of the observer's check on the
scheduled pass. A workspace with no schedule, a due step turned off, or
a pass that stops running for koto reasons writes no new stamp, so
within a day `DueKeepFacts` reads it as no due path and finished
markers drop as on main; the observer reads no install record and no
`watch-status.json`. A live holder whose marker dropped after a day of
`unknown` readings keeps its notices, which the scheduled pass removes
once the question closes or the holder is read `absent`; it isn't woken
unless a later dispatch or resume plants a marker again. The PRD's
Known Limitations names that day-long bound.

A kept marker is an ordinary marker, so the watcher's exit check counts
it. On main that keeps the watcher running while a covered session
holds a question, which is the cost Consequences names. That cost is
bounded on main as it stands: a kept marker needs an armed host, and
it lasts at most 90 days from the session's first finished pass
(`due_keep_origin`, which no due wake resets), whatever its
condition, so one live holder with a merged or tag condition that never
comes due can't keep the host's watcher alive past that. niwa#780 changes
the exit path so a configured alert route also keeps the watcher running
(`HasMarkers` counts the route file's name) and adds unwatched entries
for live sessions with no marker. Neither change touches the keep rule:
the route file only adds a reason to run, and a kept session has a
marker, so #780 never adds it a second time as an unwatched entry. When
the last kept marker drops, the watcher exits exactly as main or #780
says it does then.

The scheduled pass doesn't depend on that marker to find a dispatched
holder. It covers every dispatched session that has a watched marker
naming this workspace and every session whose `covered/` stamp says it
holds a question with a due condition. Two terms stay distinct here and
throughout: a question with a due condition (raised with one, whether or
not it has come due) and a question that has come due (its condition
read as met). The stamp tracks the first: `holds_due` is true while the
session holds any open question with a due condition that still counts,
so a finished session waiting on a condition months away keeps its
marker. Before it decides what counts, the pass reads each covered
dispatched session's `told` (a strict read of the observer's unstick
file, never a write) and copies any due identity in it to `woken/`. A
question counts when it is open, has a due condition, has no
`woken/` record (its wake already happened, for a live or a gone holder
alike), and, for a gone holder only, has no `reported/` record with
reason `holder-gone`. A `cant-be-met` record doesn't stop a question
counting. A `told` file that can't be read counts nothing new as woken
and changes no stamp on that pass. The pass
checks runner liveness for every covered dispatched session, with or
without a live marker. A covered dispatched session the runner no
longer lists is the holder-gone case whatever its marker says. The pass
keeps reading the conditions of a gone holder's open questions with a due
condition, wakes nothing, and names each one `holder-gone` once (through
`reported/`) on the pass that finds it due; it removes the session's
notices. The stamp stays `holds_due: true` while any question still
counts, so a session that went away
before its condition was met is still covered when the condition comes
due later. Coverage of a gone holder is bounded by age: a question
raised more than 90 days ago (by koto's raise time, the same span as the
time horizon) is named `holder-gone` on the next pass whether or not it
has come due, so a merged or tag condition that never resolves can't keep
a gone session covered for good. Once no question still counts (each is
woken, reported `holder-gone` or closed), the pass stamps `holds_due: false`, which ends its coverage.
The observer's keep-watching rule applies only to a session the runner
still lists; a gone holder can never be woken, so the observer drops its
marker as usual and the stamp alone keeps the pass reading it. Because those effects aren't undone,
"no longer lists" means a positive reading only: a three-way read of the
job listing, `present`, `absent` or `unknown`, the same as #786's
`jobstate.ReadPresence` (whichever of #786 and this plan's Issue 6 lands
first adds it; the other uses it). Main's `jobEntryGone` can't serve:
it returns a plain false both for a listed session and for a listing it
couldn't read. `absent` needs the jobs directory read to succeed with no
entry for the session. An unresolved home directory, a missing or
unreadable jobs directory, or an unreadable entry reads `unknown`, which
is not holder-gone: the session's wake is deferred with
`jobs-unreadable` (a status word of its own; the observer's
`activity-unreadable` means a person's last activity), and no `reported/`, `covered/` or notice state
changes on that pass. The observer's keep rule (above) uses the same
reading.

**A holder the removal rule reaps.** niwa#777 keeps a unit for an
interactive mode set by a recorded choice or a wait record (shown due
for review after 14 days) and for a person's activity in the last 72
hours. A finished dispatched worker waiting on a due question usually has
none of those, so nothing in #777 keeps it: once removal of a stopped
unit runs (niwa#549's work, which #777's keeps gate), its unit can be
removed within days, long before a merged or tag condition, or a time up
to 90 days out, comes due. The design handles the holder-gone case rather
than capping due conditions to fit: when the unit is removed, its job
entry goes, and the next scheduled pass reads that positively and names
each of its questions `holder-gone` once, as above; the question stays
open with whoever koto has it addressed to, which is where a coordinator
looks. Two other answers were weighed. Capping a condition at 72 hours
would leave "once the follow-up pull request merges" unexpressible for
most pull requests, which is half of why the feature exists. Adding a
due question to #777's keep facts would let any session keep its unit
(its instance, worktree and job entry) alive for 90 days by asking a
question, a resource bound #777 deliberately doesn't hand to the
session. The keep rule above is not that: it keeps only a marker file,
read by the one watcher the host already runs, on an armed host, for at
most 90 days from the first finished pass, and it never stops #777 or #549 from
removing the unit, which ends the keep at once through the `absent` job
reading. That 90-day cap is what bounds the watcher's lifetime on main;
it doesn't wait for #777 or #549 to land. A unit #777 does keep (a
person's recent activity, an interactive choice) stays a live holder and
is woken as usual; one kept only by a wait record is a held session,
which the deferral list leaves alone until the hold is lifted.

#### Alternatives Considered

- **Notice-driven watch.** The same store, but a finished marker drops
  after one sweep and the observer later finds notices by walking every
  registered workspace. Rejected: it adds a second way of watching to the
  observer (a registry walk, notice-aware exit and start, a marker rebuilt
  in memory) for one gain, an earlier observer exit, which can follow
  later without changing the store.
- **An observer inbox.** Notices under `~/.niwa/observer/due/` carrying the
  workspace root, review wake records on the staged review record.
  Rejected: the once-per-question check is split across two stores with no
  single atomic step, the staged record is 0644 in the workspace root, and
  a root carried inside a notice is a route to point a wake at another
  workspace. Its keep-watching rule is adopted.
- **Fields on the watched marker.** Rejected: the wake history is deleted
  with the marker, so a gone session brought back by `niwa resume` gets a
  fresh marker and could be woken a second time.
- **The wake record in koto.** Rejected: koto has no create-only write that
  isn't an answer, the record would sit in data the woken agent can edit,
  and both passes would have to write koto inside the 30-second budget.
- **One `woken/` claim store for both passes, with its own wake ledger.**
  The earlier draft of this design. Rejected: the observer would keep a
  second per-question record beside #786's `told` and a second per-session
  count beside the one #740 and #786 share, so one observer act would
  consult two records written at different times and two caps that
  disagree. Since no question can be woken by both passes, the shared
  claim bought nothing the per-pass record doesn't.

### Decision 3: Evaluating conditions and waking review sessions on the scheduled pass

Resolved inline.

The scheduled pass already stages reviews, continues them on a new head,
holds a GitHub token and serializes per workspace under a pass lock. The
due step has to fit inside it without changing the staging outcome, spend
at most 30 seconds, read each condition with what the pass already has,
and apply the same deferral reasons the observer uses.

Key assumptions:

- The observer's stateless fact sources (the runner's session listing,
  `state.json`, the hold record, the daemon state) can be read from the
  scheduled pass without the observer running. Classification by
  transcript growth can't: it needs the watcher's earlier-pass sizes. So
  the scheduled pass never calls `observe.Classify`; a review session's
  dialog fact comes from the listing row's waiting field alone (any
  waiting row is `waiting-on-person`, the conservative reading), and a
  dispatched session's dialog and running-turn facts come from the
  watcher's own pass class.

#### Chosen: A due step after staging, one 30-second context, the continuation path for review wakes

A new `internal/due` package does the evaluation; the scheduled pass calls
it after its staging and continuation work, under one context with a
30-second deadline that every koto and GitHub read shares. On expiry or a
koto error the step stops, the conditions not yet evaluated wait for the
next pass, and the status records `timeout` or `koto-error`. The deadline
also gates the start of each wake: once it has passed, no new claim is
taken and the remaining due questions wait with `timeout`. A wake whose
claim was taken before the deadline runs to completion outside it, under
the retask core's own stop, settle and wake bounds, so the deadline never
turns a claimed wake into a lost one. The worst-case pass length is the
30 seconds plus one retask per review session woken on that pass.

The sessions it covers are the review sessions in the staged records
`<root>/.niwa/watch/<handle>.json`, the dispatched sessions whose
watched markers name this workspace, and the sessions with a `covered/`
stamp whose marker is gone (Decision 2): one koto listing per session. A time
condition is read against the pass's clock, which tests can replace. A
merged condition is read through a new `PullState` that keeps `merged`
and `state` (`GetPullHead` drops `merged_at` today). A tag condition is
read with `GET /repos/{owner}/{repo}/git/ref/tags/{tag}`, where a 404
counts as "not met" only when a read of that repository succeeded on the
same pass, and as unreadable otherwise. Results are cached per condition
for the pass.

A review wake runs `continueReview`'s two checks unchanged (the review
settings re-applied with a matching digest, the sandbox setting kept) and
uses a due variant of the continuation prompt: fixed wording plus each
question's decision id and the session's own anchor, never the raising
koto session's name. Deferral for a review session uses the observer's
fact sources and the closed due-deferral set defined under Phase 2b.

A pass that continues a review session for a new head does so in its
staging loop, before the due step runs, exactly as today. The staging
loop hands the due step the set of review sessions it continued on this
pass, and the due step defers every session in that set with the
running-turn reason without reading any fact source, so a runner listing
or transcript that hasn't caught up with the new turn can't let a second
resume through. The first pass after the turn ends delivers the wake. So no session is resumed
twice by one pass, the staging loop and its outcome don't change, and the
due step never has to run inside the loop. The cost is one scheduled
interval of delay for a due question that arrives with a new head.

A due wake goes through the retask core as a due continuation, which
differs from a head continuation in five fixed ways:

- It has no pull request head. It makes no `GetPullHead` call and no
  clone fetch; the session reviews the head it already has. Its `preWake`
  is a due variant that runs the settings gate and skips the fetch and
  the marker.
- It writes no pending marker. The only staged-record field it changes
  is `SettingsDigest`, set to the digest after the gate's re-apply as a
  head continuation sets it; `ContinuationHalted` and `DispatchedSHA`
  stay as they are. Its once-per-question guarantee is the `woken/` claim
  alone.
- A staged record whose `ContinuationHalted` is set (a head continuation
  that stopped unconfirmed and is held for a person until the session is
  dismissed) is never woken for a due question. Each pass reports the
  item with outcome `refused` and reason `halted` and writes no claim;
  the status item repeats each pass until the record is cleared or the
  question closes. A review session never gets a notice file.
- Its `postCommit` never halts the staged record. A due wake that ends
  copy-started or unconfirmed keeps its claims and is counted `lost`, the
  same as any wake whose delivery can't be confirmed.
- The R14 list is checked first, through the shared deferral function,
  then the observer's limits (below), before any claim is written. The
  core's own checks then run unchanged (`preStop`'s record re-read,
  liveness and detached-idle read, the saved-options check, and
  `preWake`'s settings gate). Any refusal from them is a wake refused
  before anything was sent: the claims are released, and the status item
  names the question with outcome `refused` and the core's reason, so a
  later pass can try again.

A review wake counts against the same daily and host limits the
observer's acts do, not a cap of its own: `DailyWakes` (6 in
`DailyWindow`, 24 hours) and `HostActs` (12 in `HostWindow`, an hour),
from `internal/observe/decide.go`, checked by one limit function,
`observe.CheckLimits(now time.Time, in LimitInput) (DecisionReason, bool)`, over the
same state: the session's `wakes` in `~/.niwa/observer/unstick/<sid>.json`
and the host's `acts` in `unstick/host.json`. On main those checks are
inline in `Decide` (attempts, then daily, then host, with an act in
flight counted as one more wake); Issue 7 of the plan extracts them into
`CheckLimits` unchanged, in that order and with that increment, and
`Decide`, #786's `DecideOrphan`, the review wake and the observer's due
path all call it. If #786 extracts the same checks first, the plan's
issues call that function instead of adding a second.

A review wake doesn't count attempts. `MaxAttempts` bounds repeated tries
at a session that stays stuck, and the observer resets it when the
session moves (`resetAttempts`, `resetAttemptsOnActivity` in its pass).
The observer never passes over a review session, since a review session
has no marker, so nothing would reset an attempt count the scheduled pass
added, and a review session's fourth due question would wait forever.
Each review wake already names questions never woken before, so the
daily and host limits are the bound. `LimitInput` carries the attempts
check as a field the review caller leaves off.

A review session has no other observer act, so its file holds only due
wakes, while the host's `acts` is the one count across every session.
The pass counts a due act the way the observer counts its own: the act
goes into `acts` when it begins, and a wake that was sent, confirmed or
not, adds a `wakes` entry. A review wake the core refuses with nothing
stopped and nothing sent (`!Stopped && !Sent`, the observer's rule; a
refusal after the core's stop keeps its act, so stopping a live worker
always counts) takes its `acts` entry back out under the host lock:
exactly one entry with the time it appended is removed, since acts
started in one pass share that time, so a refusal that repeats every
pass (`liveness` from the continuation's `preStop`, for a review
session an earlier refusal after a stop left stopped with its job
entry) never reaches
`HostActs`; the order is the one in data flow step 4. The pass writes the session's file under
#740's per-session lock, `unstick/<sid>.lock` (added by this work with
#740's path and the semantics asked of #740, a try-lock held once per
session per pass, if #740 hasn't landed first, so review wakes
don't wait on #740), and `host.json` under a
host lock, `unstick/host.lock`, which this work adds; it checks the
limits and appends to `acts` inside one hold of both locks and holds
neither across delivery. That is a review wake's rule only, and it holds
because the callers in `internal/cli` take the session lock; the retask
core takes only its own instance lock, after it. The observer's
`observerDueWake` retask run takes #740's per-session lock for the whole
act, as #740 does for a `BringBack` and a hand-run retask, so a due wake
and a bring-back of the same session never overlap. The observer's pass then takes `host.lock` for
its own host writes; under it `startAct` re-reads `host.json`, runs the
host check again over the re-read `acts`, and appends only if it still
passes, writing `leave` with `host-limit` when it lost the race. Today
`startAct` writes `acts` from the copy the pass read at its start, which
would drop an act the scheduled pass added in between, and checks
nothing. Whichever writer creates `~/.niwa/observer/unstick/` first
makes it 0700, so the other's `CheckPrivateDir` passes. A lock the
scheduled pass can't take in what's left of the 30 seconds leaves the
wake waiting with `timeout`.
A wake the limits stop waits with `daily-limit` or `host-limit`, and a
state file that can't be read waits with `attempts-unreadable`. The pass
removes a review session's unstick file when it clears the session's
staged record or names the session holder-gone, so the file lives no
longer than the review it counts. The comments in
`internal/observe/unstick_store.go`, `unstick_host.go` and `actor.go` that
name the observer's pass as the only writer change to name both writers and
their locks.

A review session whose staged record names an instance that no longer
exists, or whose job entry the runner no longer lists, is the review
holder-gone case. It needs a positive reading, as for a dispatched
holder: the instance directory is confirmed absent, or the job listing
reads `absent`; a read of `unknown` defers with `jobs-unreadable` and
changes no state.

#### Alternatives Considered

- **The due step before staging.** Rejected: a slow koto would delay
  review staging, which the PRD forbids.
- **A separate timer for due questions.** Rejected: a second scheduled
  thing to install, and against the no-new-process rule.
- **A deferral list of the pass's own.** Rejected: the same session state
  would wake through one path and wait through the other.

### Decision 4: How a waiting shirabe run carries on

Resolved inline.

A `/scope` or `/work-on` run that ended waiting on a question is continued
by re-invoking its entry point with `--continue-waiting`, which today
exits 3 while `koto decisions history` reports the question open; the
continuation's first state then holds until it cites an answer. A due
question is still open, so something durable has to tell the entry point
it may carry on, without recording an answer.

Key assumptions:

- koto accepts a lifecycle event recorded by a session other than the
  question's raiser, as it does for `moot`.

#### Chosen: A `came_due` lifecycle event in koto, read by shirabe's entry points

koto gains a lifecycle kind `came_due`, aimed at a question by
`<session>/<id>` like `carried` and `moot`, with the condition as its
reason. The scheduled pass records it once, in the due step, for each
question it finds due, before any wake or notice for that question. The
observer writes nothing to koto. shirabe's `--continue-waiting` entry
points let a run waiting on a question with a `came_due` event continue:
they print `due=<identity>`, continue the run, and mark its context
`question_state: due`. The event is never an answer and never satisfies a
gate. The continuation's first state takes the run back to the work that
raised the question so the session can re-examine it; any gate that needs
an answer (`decide-first-gate.sh` among them) still needs a recorded
answer from someone with authority over the run, and a run that still
can't proceed ends waiting again on the same open question. So a session
can't release itself from an approval by giving it a short due time or by
recording the event itself: the most it gains is a chance to look again.
The question stays open, and no answer is recorded.

#### Alternatives Considered

- **shirabe evaluating the condition itself.** Rejected: shirabe holds no
  GitHub token of its own here, and a second evaluator could disagree
  with the first.
- **Recording "due" as an answer.** Rejected: it puts words in the
  asker's mouth and makes a later real answer look like a second one.

### Decision 5: The observer's due path

Resolved inline.

The observer gets a dispatched session moving through one function,
`observerUnstick` in `internal/cli/observe_unstick.go`, which runs
retask's core as caller kind `observe`. Its hooks are the dialog table's:
PreStop and PreDeliver re-read the session's facts through
`observeFactsRefusal`, which refuses a session not in auto mode with
`interactive` and refuses a held session, leaving a permission prompt
beside a hold to `AdmitHeldPrompt`; and it sets no PostCommit. niwa#786
adds a request kind, `orphan-return`, with its own prompt and authority
point, and niwa#740 adds a stopped-session bring-back through the resume
core. A due wake has different needs: a session started with
`--interactive` is still woken for a question it asked to be woken for,
a hold record defers it whatever the session's class, the question has
to be re-read before the wake, and the notices it answers have to go
once it is sent. And three other reasons to act on the same session now
exist, so they need one order.

Key assumptions:

- #786's `question-owner` request can carry an `open` list of
  identities, and every answer (`orphaned`, `owned`, `none`) then
  carries `open`: the subset of that list koto still shows open at the
  worker's anchor, whatever each question's recipient. The existing
  answer words keep #786's meaning; the due path reads only `open`, and
  never trusts it as given: it takes the intersection of the noticed
  identities and the answer's `open`, and drops any returned entry that
  fails the identity check, so a lying command can't add a question to
  the wake or put text in the prompt. This
  is an ask of #786 (the same runner, budget and grammar for
  identities), not a change this design makes. Reading #786's existing
  words for openness would be wrong: `none` means no open question waits
  on a session, so a due question addressed to a person would read as
  closed, and `orphaned` lists only orphaned identities.
- #740's resume core and #786's request kind land before the observer's
  due issues are built; the due path is ordered after them, not merged
  with them.

#### Chosen: A `due-wake` request kind with its own caller and hooks, on #786's request, record and owner read

**The request and the record.** A due wake is `UnstickRequest{Kind:
"due-wake", Identities}`, run by the same actor with the same one queue
slot per session, the same `InFlight` mark, `PendingWake` and
`finishPending`, and recorded in #786's `told` (Decision 2). No second
request type, queue or record exists.

**What survives a restart.** On main `UnstickState.InFlight` is a bare
time and `UnstickRequest` lives only in memory, so a restarted observer
can't tell an in-flight act's kind, and `recoverLostAct` rebuilds a
stopped session's `PendingWake` as a dialog wake. The due path needs
more: three optional fields on the unstick state, `in_flight_kind`,
`in_flight_identities` (validated, at most 10) and `in_flight_turn` (the
transcript's last turn id before the stop), written in the same atomic
write as `InFlight`, before the stop. A restart that finds them
applies the lost-act rule (Decision 2) from the file, and a rebuilt
`PendingWake` carries the kind and identities, and as its class the
class the restart pass read (the `class` argument main's
`recoverLostAct` already takes, never `st.Class`, which a due act
leaves empty), so a due act is never
finished with the dialog prompt or hooks. That pending wake finishes the
act already counted, not a new one: `finishPending` sends it without the
`told` filter (its identities are in `told` because of this very act),
after main's own `finishPending` staleness checks (an empty turn id,
the 24-hour age and the class checks, with only the `finished` clause
waived; for a due-wake pending wake a `StoppedAt` after now is stale
too, so a clock set back can't stretch the age), then, when the pass
classes the session `finished`, the 90-day cap (past it the pending wake is dropped with `leave` and `keep-expired`,
on any host, so no wake is sent past the cap), then the armed check
(`canAct`: armed, not ledger-latched, and an actor wired; with it false
the branch writes `would-act` with `due-question`, keeps the pending
wake and never calls `startAct`, so a disarmed or latched host acts on
nothing and a restart on one never reaches a nil actor; the held
refusal, as in `DecideDue`, comes just before this check, so a retried
wake that meets a standing refusal reruns at most once an hour), then
`DueDeferral`,
`CheckLimits`, the authority check and the `open` re-check. `instanceGone` and `pendingWakeStale` run in
`observerDueWake`'s rerun of the act, as in `observerUnstick`'s.
Identities no longer open are dropped from it, and
an empty list drops it with `wake-stale`. Counted once means: its
`startAct` re-marks `InFlight` without appending to `acts`, and its
`CheckLimits` runs over counts with this act's own `acts` entry left
out, so the act neither counts twice nor is refused by itself. So a
session the observer stopped and provably not woken is never left stopped by a restart, and
nothing is delivered twice, since a pending wake is rebuilt only when
the ledger and `in_flight_turn` both show no delivery. That rule also
governs a pending wake already in the state: a restart that finds an
in-flight `due-wake` act clears any existing `PendingWake` (main's
`recoverLostAct` keeps one unconditionally) unless both checks show no
delivery, so a crash while a pending wake was being finished, after a
`copy-started` or `wake-unconfirmed` send, never sends it again. The
rebuilt wake leaves out exactly one `acts` entry with a time equal to
`PendingWake.StoppedAt` (other acts from the same pass share that time), which carries the lost act's `InFlight` start
(main's `recoverLostAct` clears `InFlight` before it builds the pending
wake); with none (aged out), nothing is left out. Which kind of pending
wake this is survives a deferral and a second restart: the rebuild sets
`pending_wake_counted` in the state in the same write as the
`PendingWake`, and `finishPending` reads that field, not the process's
memory, to decide between leaving out the entry (counted) and appending
a new act (not counted). If #786
persists the kind first, the due path uses its fields.

**Its own caller.** The watcher has one `Config.Unstick` function; the
one `internal/cli` supplies switches on the request's kind and sends a
`due-wake` request to `observerDueWake` in `internal/cli/observe_due.go`,
a sibling of `observerUnstick`, not a branch inside it. The actor is
unchanged. `observerDueWake` resolves its view as `observerUnstick`
does: `resolveRetaskTarget(m.WorkspaceRoot, m.SessionID)`, which applies
the host's dispatch permission mode, and a refusal with nothing stopped
or sent when the view's session id differs from the marker's. Where the
host's mode is stricter than the session's recorded one, the core's
`checkOptionsAndPolicy` refuses the wake with `policy-tightened` before
PreStop, as it does for every observe retask; the due act keeps its
notices and its line reads `cant-tell` with `policy-tightened`. That is
what keeps a woken session under the authority it already had. Because
these refusals come after `startAct` has appended to `acts` and they
can repeat while the notice stands (hourly, under the hold below, for
`policy-tightened` and `options-drift`), the drain takes the act's
`acts` entry back out, under `unstick/host.lock`: exactly one entry
with the `InFlight` start time it appended is removed (acts started in
one pass share that time; no match removes nothing). Only an act that
appended takes back: the request carries `AppendedAt`, set by the
`startAct` that appended and left zero by a pending wake rebuilt after a
restart (which appends nothing), so a refused rebuild never removes
another act's entry. A due pending wake left by a PreDeliver refusal
with no restart finishes through main's `finishPending` → `startAct`,
which appends a new act as main does for a dialog pending wake, so its
`AppendedAt` is set and its own refusal takes back only that entry. The take-back applies for
any result with nothing stopped and nothing sent (`!Stopped && !Sent`),
the same rule the review wake follows. A standing `policy-tightened`,
saved-options or session-id refusal therefore never fills `HostActs`
across passes. Within a pass it does: `startAct` appends before the
actor resolves, and the take-back runs at the next pass's drain, so
each session in an unheld standing refusal holds one `acts` slot from
its append to that drain, every pass (Security Considerations states
the bound). It then
builds a `retaskCaller` with:

- `Kind: observe`, so the delivery ledger, the question guard and the
  decision lines key on it as they do for the observer's other acts
  (#786's reason for not adding a caller kind holds here too);
- `Prompt`: the fixed due text, `observeDuePrompt`, followed by one line
  per question with its decision id (twelve digits koto generates) and
  the session's own anchor, `anchor-<sid>`. The raising koto session's
  name, which a session chooses and which another agent could choose to
  plant a question under this session's anchor, never appears; the woken
  session reads its questions through koto at its anchor (PRD R13);
- `AdmitHeldPrompt: false`;
- `PreStop` and `PreDeliver`: the armed check, the authority check at a
  new point, `observe-due-wake`, then `DueDeferral` over facts read again
  for the dispatched kind, then the due re-check below. The hooks have no
  pass class, so they take the dialog fact from the core's
  `workerSnapshot` (`s.State == liveWaiting` gives `waiting-on-person`).
  That snapshot is the pre-stop reading (the core hands PreDeliver the
  same `snap`, `retask.go:949`), so the dialog row is PreStop's check;
  PreDeliver uses the snapshot's dialog fact only as that earlier
  reading and re-reads the person-activity and transcript facts fresh.
  A running turn never reaches PreStop: the core refuses a busy worker
  with `busy` before PreStop and again on its post-stop re-read, since
  the due act never sets `Interrupt`, so `observerDueWake` maps retask's
  `busy` to `leave` with `running-turn` and keeps the notices; a prompt
  that opens between the decision and the stop refuses the act in
  PreStop, before any stop or declined call. Any refusal ends
  the act with that word; a refusal in PreDeliver after the stop leaves a
  `PendingWake` of kind `due-wake`, as #786's does. When `finishPending`
  reruns the act it applies the same `instanceGone` and
  `pendingWakeStale` checks `observerUnstick` applies;
- `PostCommit`: when the result says the wake was sent (delivered, or one
  of the core's sent-but-unconfirmed states), it removes the notices of
  the identities it named (`RemoveNotice`, a missing file is success).
  With a refused result it removes nothing, so the notices stay for a
  later pass.

`observe-due-wake` follows the same rule as `observe-unstick`: the
observer acts when the point's decider for the session is `session` (an
autonomous session), and is refused `no-authority` when it is
`dispatcher` or `person`, for an unbound session, and
`authority-unreadable` when the check can't answer. The check runs at
decision time in `DecideDue`, before `startAct`, as #786 checks
authority before `InFlight`, so a session refused for authority counts
no host act however many passes its notice sits; PreStop runs it again
as a guard. The core's own refusals (`policy-tightened`, saved options,
a session-id mismatch) come after `startAct`, and the drain's take-back
of the act's `acts` entry is what keeps those from counting.
A refusal keeps the
notice, so a later change of authority can still wake it. Accepting
every decider was considered and rejected: on main the observer acts
unasked only on autonomous sessions, and a wake whose time the session
itself chose shouldn't reach further than a dialog unstick does. The
point resolves from the session's level alone, as `observe-unstick`
does on main, where no declaration source exists yet; when one is
added, `authority.Decide` lets it only narrow a point, never widen a
supervised or strict session to `session`. A supervised or strict worker's due
question still reaches whoever it is addressed to, as without this
feature.

**What the woken session reads.** The fixed due text is not the whole
task. Retask's core passes the caller's prompt through `composeTask`
(`internal/cli/retask_decline.go`), which puts a decline block in front
of it when the stop declined open calls or couldn't read their names,
and the core may put its worktree note ahead of that. The contract is
therefore: the task ends with the fixed due text, exactly; anything in
front of it is the core's own fixed wording plus the names (and escaped,
capped inputs) of calls the session itself had open, and the worktree
note, which names a worktree path `workerWorktree` takes from validated
worktree lifecycle records matched against the transcript's last cwd.
That path holds an agent-chosen slug, the one piece of agent-chosen
text that can reach the task, as it already can on any retask. The due path acts
only on a session with no open call (an open call defers with
`waiting-on-person`, a running turn with `running-turn`), so the block is
empty unless a call opened between the last re-read and the stop. The
due path supplies no question, pull request or tag text, and no koto
session name; the only text in the block is the session's own call
inputs, escaped and capped by the core. The test for PRD AC17 checks the
whole task, not the prompt alone.

**The due re-check.** The observer never runs koto. It re-reads the
questions through #786's `question-owner` ask on the workspace-answers
runner, the seam that reads a question's owner through koto, with the
noticed identities in the request's `open` list: one ask per session
with notices whose due decision no earlier check has already answered
(class routing, `DueDeferral`, `CheckLimits`, `told-full`, the cap,
a standing refusal held below, or authority, in that order), so a session refused
`no-authority` or deferred runs no workspace command, after the pass's
dialog questions, inside what is left of
the runner's 30-second budget. When #786's own decision asks about the
same session on the pass, the two are one ask: the request carries #786's
parent facts and the `open` list, and both paths read the one answer.
Only the answer's `open` field matters here. At the decision-time ask,
an empty `open` means none of the noticed questions is still open: the
notices are removed, the line reads `leave` with `question-closed`, and
nothing is woken; a noticed identity missing from `open` is closed and
its notice is removed, and the rest go on. The hooks' re-checks
(PreStop, PreDeliver) remove nothing: an empty `open` there refuses
with reason `question-closed` (so the drained line reads `leave`
`question-closed`, the row's meaning covering both "notices removed"
at decision time and "notices kept until the next pass" at a hook),
the notices stay, and the next pass removes them (through
`finishPending` with `cant-tell` `wake-stale` for an owed wake, through
the decision-time ask otherwise). A partly closed set at
PreDeliver still delivers the fixed prompt already built. A failed ask defers with the runner's word
(`answer-failed`, `answer-timeout`, `answer-unreadable`,
`answer-undecided`; `answer-unreadable` is `cant-tell` and the other
three `leave`, as the word table under The record line says) and keeps
every notice; #786's
`answers-config-unreadable` is `cant-tell`, notices kept. With no `question-owner`
command configured the observer can't re-check, so it wakes nothing and
the line reads `leave` with `question-owner-unconfigured`; the guide
says a workspace that wants dispatched due wakes configures it. The ask
runs at the decision and again in PreStop and PreDeliver, as #786's
`RecheckOrphan` does.

**One order with the observer's other acts.** At most one act per session
is queued or in flight, as today. On each pass, for a session with
notices, the due path runs only where no other act wants the session:

0. an owed `PendingWake` of any kind is decided first, by
   `finishPending`, as on main (`watcher.go` runs it before the table);
   a session holding a due-wake `PendingWake` is a session with an owed
   act, so neither #740's stop table nor a new due decision touches it on
   that pass;
1. a dialog class goes to `Decide`; the due path waits with
   `waiting-on-person`;
2. a stopped class (usage limit, failed request, on purpose, retired,
   process died) with no owed wake goes to #740's stop table; the due path waits with
   `stopped`, so a stop that table never undoes is never undone by a due
   wake either, and one it brings back under the same id is woken for its
   due questions on a pass after it is back (one brought back under a new
   id is the `holder-gone` case above);
3. `turn ended waiting on someone, idle` goes to #786's `DecideOrphan`
   first; only when that returns `act` or `would-act` does the due path
   wait, with `act-pending`. When it only asked the owner, or left the
   session alone (`owner-live`, `no-open-question` and the like), the
   due path goes on, reading the same answer, so a worker whose parent
   is gone for good and whose questions a successor owns still gets its
   due wake;
4. otherwise (`turn ended waiting on someone, idle` or `asked`, and a
   kept `finished` session) the due path decides.

Any act of another kind that is queued, in flight or owed as a
`PendingWake` also makes the due path wait with `act-pending`. A working
session waits with `running-turn`. A session the observer classes
`can't tell` gets `cant-tell` with the class's reason, and its notices
stay. A `gone` session is never woken; the scheduled pass names its
questions `holder-gone`.

**Limits.** The due path calls `observe.CheckLimits` (Decision 3), the
one function `Decide`, `DecideOrphan` and the review wake call, with the
dispatched inputs (the session's attempts and `wakes`, the host's
`acts`, an act in flight counted as one more wake): `MaxAttempts` 3,
`DailyWakes` 6 in 24 hours and `HostActs` 12 in an hour, counted
together with every other observer act. The attempt count is the one
the dialog and orphan acts keep on the unstick state; niwa#740 keeps its
stop attempts per cause, so with #740 only the daily and host counts are
shared. The observer's existing reset
rules apply: attempts go back to zero when the session moves, so for a
dispatched session the daily and host counts are the lasting bound. A
wake the limits stop waits with `attempts-used`, `daily-limit` or
`host-limit`. The check and the append to `acts` happen inside one hold
of the session lock and `host.lock`, so the observer and the scheduled
pass can't both pass the 12-act check for the same last slot.
`host.lock` is never held across delivery; the session lock is held
across a dispatched session's retask run by `observerDueWake` (which
takes it afresh with a try-lock, after `startAct` released it), as #740
holds it, and not
across a review wake's delivery.

**The record line.** Each due decision is an ordinary decision line in
the existing `DecisionLine` shape, so `parseRecordLine` keeps it: `kind:
"decision"`, `session` (the bare session id), `decision`, `reason`,
`attempts`, `outcome` on the line that drains an act, and the
identities in the `identities` field #786 adds to the line. `decision`
is `act` (an armed host) or `would-act` (a host where the observer isn't
armed, as for every other observer act) with reason `due-question`;
`leave` with a deferral or re-check word; or `cant-tell` with an
unreadable word, `outcome-lost`, or retask's state word on a failed act.
Lines are written when a session's decision or reason changes and for
every act's outcome, as #740's stop decisions are (main's dialog
decisions still write a line every pass), so a deferral that stands for
hours writes one line, not one per pass. The last due decision and
reason are kept in two optional fields on the unstick state,
`due_last_decision` and `due_last_reason`, so the rule survives a
restart.

**Every word has a row.** On main a hook's refusal word gets its
decision from `refusalDecision` (`internal/observe/actor.go`), which
returns `leave` only for a word with a `leave` row in `decisionReasons`
and `cant-tell` for every other word, a word with no row included. So a
word the due path means as a deferral is recorded as `leave` only if it
has a `leave` row; without one it lands as `cant-tell`. Every reason
word the due path can record, from the decision, a hook, the drain, the
restart recovery or `finishPending`, therefore has a row, and the plan
adds each missing one:

| Word | Decision | Row comes from |
|------|----------|----------------|
| `waiting-on-person`, `running-turn`, `daemon-down` | `leave` | added with `DueDeferral` (`waiting-on-person` reused if #740 lands it first as a `leave` row) |
| `person-active`, `held` | `leave` | main (`held` widened to any hold record) |
| `act-pending` | `leave` | added with the per-session lock |
| `stopped`, `question-closed` | `leave` | added with the due act |
| `question-owner-unconfigured`, `told-full`, `answer-failed`, `answer-timeout`, `answer-undecided` | `leave` | #786's table; where #786 or its contract change hasn't landed a row, the due act adds it |
| `keep-expired` | `leave` | added with the keep rule (a finished session past its 90-day cap) |
| `no-authority`, `attempts-used`, `daily-limit`, `host-limit`, `disarmed` | `leave` | main |
| `activity-unreadable`, `hold-unreadable`, `authority-unreadable`, `attempts-unreadable` | `cant-tell` | main |
| `listing-unreadable`, `daemon-unreadable` | `cant-tell` | added with `DueDeferral` |
| `store-untrusted` | `cant-tell` | added with the due act |
| `answer-unreadable`, `answers-config-unreadable` | `cant-tell` | #786's table, or the due act where it has none |
| `outcome-lost`, `wake-stale` | `cant-tell` | main |
| `due-question` | `act` or `would-act` | added with the due act, as `nobody-there` |

`cant-tell` is kept for a word that says a fact couldn't be read, as on
main; a word that says the session isn't to be woken yet is `leave`.
`running-turn` reached through retask's `busy` is mapped to that word
before the line is written, so it takes the `leave` row. Retask's other
state words on a failed act (`policy-tightened`, saved-options drift, a
session-id mismatch) and a `can't tell` class's reason word stay
`cant-tell` with no row, as main records them. If a row #786 lands
gives one of its words a different decision from this table, that is
checked at the gate before the due act starts and the observer half
comes back for review, as for the asks. None of the `leave` words counts
toward the accuracy summary's "no more than 1 in 5 stops can't tell"
condition. That condition counts session lines whose class is `can't
tell` (`internal/observe/summary.go`), not decision lines, so no due
decision line enters it on main; and because each deferral word above
has a `leave` row, a due deferral isn't recorded as `cant-tell` either,
so it wouldn't count under a summary that read decision lines. A test
walks every word the due path can write, in three groups: each `leave`
and `cant-tell` word in this table has exactly one row and
`refusalDecision` returns the table's decision for it; `due-question`
has its row and is written as `act` or `would-act` by `canAct`, checked
through the decision rather than `refusalDecision`, which returns only
`leave` or `cant-tell`; and the words with no row by design (retask's
state words on a failed act, a `can't tell` class's reason word not
already in the table) have none and are written `cant-tell`.
`listing-unreadable` is the one classifier reason word that also has a
row, the `cant-tell` row `DueDeferral` adds, so it sits in the first
group.

#### Alternatives Considered

- **A branch inside `observerUnstick`.** Rejected: its hooks refuse an
  interactive session and treat a hold as the dialog table does, and it
  has no PostCommit; branching every hook on the kind would leave one
  function with three sets of rules.
- **The observer calling koto directly for the re-check.** Rejected for
  the reason #786 gives: it breaks the workspace-answers boundary, and the
  runner already reads a question's owner through koto under a budget.
- **Folding the due identities into an orphan return.** Rejected: the two
  messages say different things (your parent is gone; your question came
  due), and one wake carrying both prompts would need a third prompt.

## Decision Outcome

The five decisions fit together as one pipeline with one evaluator and one
wake path per kind of session. A session raises a question with
`shirabe question raise --due <condition>`; niwa vets the condition
against the workspace and koto stores it on the question as the `due`
field. Every scheduled pass then runs a due step after its review work:
for each staged review session, each dispatched session watched in this
workspace, and each session whose `covered/` stamp says it still holds a
question with a due condition, it lists the open questions at the session's anchor, reads
each condition with the clock or the pass's own token, and for each
question that has come due and has no wake record, records a `came_due`
event in koto. For a review session it then claims the wake record and
resumes the session through the continuation path; a session the staging
loop continued for a new head on the same pass has a turn running, so its
due wake is deferred to the first pass after that turn ends. For a dispatched
session it leaves a notice in the workspace's due store. Separately, on
every pass and before anything comes due, the pass stamps each covered
dispatched session with whether it holds a question with a due
condition, which keeps the observer watching it until that question
closes.
The observer's next pass reads the notice, waits behind any dialog,
stop or orphan act the session already has, checks the R14 deferral list
and the shared limits, confirms through the `open` list of the
`question-owner` ask that the question is still open, and wakes the
session once through the retask core as a `due-wake` request, writing its
decision line in the existing shape and the identities to #786's `told`
with kind `due-wake`. A shirabe run waiting on the
question sees the `came_due` event when it is re-invoked and carries on.
Each question has one waker and one record written before delivery (the
`woken/` claim for a review session, the in-flight request and then
`told` for a dispatched one, copied to `woken/` by the pass), which is
what makes "never twice" hold across crashes, marker removal and
`niwa resume`, except for the one gap Security Considerations names (a
`told` entry lost when a marker drops for another reason before the
pass copies it).

## Solution Architecture

### Overview

The feature adds a due step to the scheduled pass, a due store under the
pass's private host directory, a due path to the observer beside its
existing `Decide`, one field and one lifecycle kind to koto, and a raise
flag and a carry-on rule to shirabe. Nothing new runs between passes.

### Components

- **koto (separate repository).** The escalate subject's optional `due`
  field with its grammar and refusals, shown by
  `koto decisions open --format v1`; the `came_due` lifecycle kind.
- **shirabe (separate repository).** `shirabe question raise --due`,
  which calls `niwa due check` and passes the field to koto; the
  `--continue-waiting` carry-on in `scope-open.sh` and `work-on-open.sh`;
  `decide-first-gate.sh` is unchanged and still requires an answer.
- **`internal/due` (niwa, new).** Condition grammar (shared with
  `niwa due check`), the evaluator over a clock and a GitHub reader
  interface, the koto listing and `came_due` calls, and the due store
  (notices, `covered/` stamps, wake claims) with strict reads and atomic
  writes.
- **`niwa due check` (niwa, new command).** Validates one condition
  against the grammar (`Parse`), the 90-day horizon against the current
  clock (`CheckHorizon`) and the workspace's configured repositories
  (`CheckWorkspace`). It finds the workspace from its working directory,
  as other niwa commands do. Exit 0 with nothing on stdout or stderr for
  a valid condition; exit 1 with one reason word (`malformed`,
  `unknown-kind`, `outside-workspace`) as the only line on stderr; any
  other exit or output means niwa is unusable and the raise is refused.
- **Scheduled pass (`internal/cli/watch_scheduled.go`, `watch.go`).**
  Pins koto the way the preflight pins its other binaries, but as an
  optional entry that can't fail the pass: `niwa watch schedule install`
  records koto's resolved path when koto is present, and each pass checks
  that entry with `watch.CheckBinary` (the owner and mode rule) and runs
  only the checked path. An install record with no koto entry (every
  install made before this change), a koto that is absent, or one whose
  real path no longer matches the record is the `koto-absent` case: the
  due step runs nothing and the rest of the pass is unchanged. Appending
  koto to `scheduledBinaries` as it stands would fail every existing
  install's preflight, so koto gets its own optional check beside that
  list. Running `install` again pins a newly installed koto. It calls the
  due step after staging and
  continuation (only in `runScheduledWatchOnce`, under the pass lock; a
  hand-run `niwa watch --once` without `--scheduled` takes the lock but
  carries no GitHub token and runs no due step), applies the deferral list to review sessions, and writes
  the due block of `watch-status.json`.
- **Review continuation (`internal/cli/watch_continue.go`).** A due prompt
  variant; claims, the shared limit check and its counts, and the confirm
  around delivery.
- **GitHub client (`internal/github/pulls.go`).** `PullState`,
  `RepoReadable` and `TagRef`, the three calls the `Reader` interface
  names.
- **Observer (`internal/observe`, `internal/cli/observe_due.go`; built
  by this feature, every pull request reviewed by the session-watch
  lane).** The notice reader, `DecideDue` beside `Decide` and
  `DecideOrphan` with the order in Decision 5, the `due-wake` request
  kind on #786's request and `told` record, `observerDueWake` with its
  own PreStop, PreDeliver and PostCommit and the `observe-due-wake`
  authority point, the re-check through #786's `question-owner` ask, the
  decision line, and the keep rule in the drop of finished markers.

### Key Interfaces

```go
// internal/due
type Kind string // "time", "merged", "tag"
type Condition struct { Kind Kind; At time.Time; Owner, Repo string; Number int; Tag string }
func Parse(s string) (Condition, error)            // grammar only
func CheckWorkspace(c Condition, repos []string) error // outside-workspace
func CheckHorizon(c Condition, now time.Time) error   // malformed: time over 90 days after now
type Question struct { Identity string; Session string; RaisedAt time.Time; Condition Condition }
type Reader interface {                              // GitHub, faked in tests
    PullState(ctx context.Context, owner, repo string, n int) (merged bool, closed bool, err error)
    RepoReadable(ctx context.Context, owner, repo string) error
    TagRef(ctx context.Context, owner, repo, tag string) (found bool, err error) // 404 -> found=false, err=nil
}
type Result string // "met", "not-met", "cant-be-met", "unreadable"
// Evaluate also reports Skipped=true, with no Result, for a condition whose
// read the 50-read budget refused; the due step lists it as waiting/budget.
// Evaluate owns the tag rule: TagRef found=false is "not-met" only when
// RepoReadable succeeded for that repository on this pass, else "unreadable".
// A merged condition whose pull request is closed and not merged is "cant-be-met".
type Evaluator struct {
    Clock  func() time.Time
    GitHub Reader
    Repos  []string // workspace's configured repositories; a condition naming another is never read and comes back Unreadable with reason "outside-workspace"
    Budget int      // 50 reads
}
type SessionConditions struct {                      // one covered session's open due questions, oldest raise first
    SessionID string
    Questions []QuestionCondition                    // identity plus its parsed Condition
}
type Outcome struct {
    SessionID, Identity string
    Result   Result                                  // zero when Skipped
    Reason   string                                  // reason word
    Skipped  bool                                    // budget refused the read; never counted unreadable
}
// Evaluate spends the read budget round-robin across sessions, starting
// with the first session after `after` (the cursor), oldest question
// first within a session, caching each read for the pass. It returns
// one Outcome per question and the cursor for the next pass. The
// round-robin and the cursor's meaning belong here; the due step
// (Issue 6) reads the cursor from the Store, calls Evaluate, and writes
// the returned cursor back.
func (e *Evaluator) Evaluate(ctx context.Context, sessions []SessionConditions, after string) (outcomes []Outcome, next string)
type Koto interface {                                // koto CLI, faked in tests
    Probe(ctx context.Context) error                 // koto-absent / koto-too-old
    OpenQuestions(ctx context.Context, sessionID string) ([]Question, error)
    CameDue(ctx context.Context, identity string) (recorded bool, err error) // no-op if already recorded
    Closed(ctx context.Context, identity string) (closed, raiserGone bool, err error)    // positive close only: the history document's resolution (open: false with a non-null answer or closed_by), never its entries' outcome words; an error is never closed; raiserGone reports the raiser's session gone
}
type Store struct { Dir string }                     // ~/.niwa/w-<key>/due
func (s Store) LeaveNotice(sid, qid string, at time.Time) (created bool, err error) // exclusive create; an existing notice is left unchanged and created is false
func (s Store) StampCovered(sid string, holds bool, at time.Time) error
func (s Store) Covered(sid string) (holds bool, checkedAt time.Time, ok bool, err error)
func (s Store) CoveredSessions() ([]string, error)   // sessions whose stamp says holds_due
func (s Store) Claim(qid string, rec WakeRecord) (bool, error) // O_EXCL|O_NOFOLLOW; review wakes
func (s Store) CopyTold(qid, sid string, at time.Time) error   // a dispatched wake from a due-wake told entry; the caller passes only identities in this pass's listing at anchor-<sid>
func (s Store) Confirm(qid string, at time.Time) error
func (s Store) Release(qid string) error            // refused before send
func (s Store) Prune(qid string) error              // question closed
func (s Store) Notices(sid string) ([]Notice, error) // strict read: each body decodes strictly and its session_id and question match its path, or the call fails untrusted; sorted by LeftAt, oldest first, ties by identity
type Notice struct{ Identity string; LeftAt time.Time }
func (s Store) RemoveNotice(sid, qid string) error   // ENOENT is success
func (s Store) Woken(qid string) (bool, error)
func (s Store) Reported(qid string) (reason string, ok bool, err error)
// Claims walks woken/ and Reports walks reported/: each entry's name
// passes the identity check and its body decodes strictly, or the call
// fails untrusted. The due step finds closed questions' records, counts
// lost (claims with no confirmed_at) and clears reported/ through them,
// since a closed question is no longer in the open listing.
type WakeRecord struct{ Identity, SessionID, Kind, By string; ConfirmedAt, ClosedSeenAt time.Time }
func (s Store) MarkClosedSeen(qid string, at time.Time) error // zero at clears; written under the step's store lock
type ReportRecord struct{ Identity, Reason string; At time.Time }
func (s Store) Claims() ([]WakeRecord, error)
func (s Store) Reports() ([]ReportRecord, error)
func (s Store) MarkReported(qid, reason string, at time.Time) error
func (s Store) ClearReported(qid string) error      // ENOENT is success
func (s Store) Cursor() (string, error)
func (s Store) SetCursor(after string) error
func (s Store) MarkRan(at time.Time) error           // rewrites ran.json; the due step calls it on complete or timeout
func (s Store) Ran() (at time.Time, ok bool, err error) // strict read; DueKeepFacts uses it

// internal/observe (on #786's request, record and decision line)
const KindDueWake = "due-wake"                       // UnstickRequest.Kind, PendingWake.Kind
const WhyDueQuestion DecisionReason = "due-question" // act and would-act lines
type LimitInput struct {
    CountAttempts bool        // false for a review session
    Attempts      int
    Wakes, Acts   []time.Time // session's delivered wakes, host's acts
    InFlight      bool        // an act in flight counts as one more wake
}
// CheckLimits is extracted from Decide unchanged (attempts, then daily,
// then host); Decide, DecideOrphan, DecideDue and the review wake call it.
// LimitInput is #786's Limits plus CountAttempts: whichever lands second
// converges on one type rather than keeping two.
func CheckLimits(now time.Time, in LimitInput) (DecisionReason, bool)
// orphanActs is true when #786's DecideOrphan returned act or would-act
// this pass; ask-owner, leave-alone and the rest give false.
// owner is #786's OwnerAnswer for this pass. The call is two-step:
// the caller first passes nil, and when every check before the owner
// ask passes DecideDue returns DueDecision{NeedsOwner: true} with no
// Decision; only then does the watcher's decide run Config.AskOwner and
// call DecideDue again with the answer. Any earlier check answers in the
// first call, so no ask runs for it, and a fresh decision's order lives
// in DecideDue alone. finishPending is not a DecideDue caller: an owed
// wake's order lives in finishPending, which runs Config.AskOwner itself
// only once every check before the open re-check in its own order
// passes. Both read the answer through one shared helper,
// applyOwner(owner *OwnerAnswer, ids []string) DueDecision, which does
// the failure-word handling and the open-list intersection. (nil on the
// second call is never passed; Failure set:
// that word, decided by #786's own row through refusalDecision, so
// question-owner-unconfigured is leave and the answer-* words defer; the
// notices are kept either way; Open: the open list, intersected with
// notices). An empty intersection is leave question-closed from
// applyOwner; DecideDue returns that (DecideDue is pure) and the watcher
// removes the session's notices through RemoveDueNotices.
// finishPending maps it to cant-tell wake-stale, drops the owed wake as
// Issue 11 does, and removes the same notices through RemoveDueNotices,
// as the fresh-decision path does.
// Checked in one order, the first that answers wins. First the class
// routing: a can't tell class gives cant-tell with the class's word; a
// gone class is never woken; a dialog class gives waiting-on-person; one
// of the five stop classes gives stopped; orphanActs, or any other act
// queued, in flight or owed, gives act-pending; a working class gives
// running-turn. Then, for a finished or idle session: DueDeferral,
// CheckLimits, told-full, the 90-day cap (class finished only: leave
// keep-expired once !now.Before(origin + KeepMax), from st's
// due_keep_origin; a live session resumed after a finish is never
// capped; decide sets due_kept_since and due_keep_origin on the
// in-memory st before it calls finishPending and DecideDue, so the
// first finished pass sees its own origin, and a zero origin is never
// keep-expired here, only in Keep, where it drops; a future origin is
// keep-expired here as in Keep), a held refusal (due_refused_at within
// the last hour and not after now: due_refused_reason again, its
// decision from refusalDecision; a future due_refused_at holds nothing,
// and so does a due_refused_reason read back that isn't exactly
// policy-tightened or options-drift), the authority check, the owner ask's
// failure word and the open re-check, then canAct (would-act when
// false), then act. finishPending runs its staleness checks, then the
// cap (class finished only), then the held refusal, then canAct, then
// DueDeferral, CheckLimits, the authority check and the open re-check;
// a rebuilt
// wake has no told-full check, since its identities are already in told.
// canAct sits earlier in finishPending than in DecideDue on purpose: an
// owed wake on a host that can't act writes would-act and keeps the
// wake without running deferral, limits, authority or the owner ask
// (main's Decide checks CanAct last; the due rerun differs only to spare
// an unarmed host that work for a wake already owed); a fresh due
// decision reaches canAct last, as Decide does, so its would-act line
// names a wake the host would really have made. The hold's line keeps
// the PendingWake.
// auth is the observe-due-wake authority answer, read at decision time
// so a refused session gets leave no-authority (or cant-tell
// authority-unreadable) without startAct ever counting a host act.
func DecideDue(now time.Time, class Class, d DueDeferralInput, st UnstickState,
    limits LimitInput, notices []string, owner *OwnerAnswer, auth AuthorityAnswer,
    orphanActs bool, canAct bool) DueDecision // canAct as main's: armed, not latched, actor wired
type DueDecision struct {
    NeedsOwner bool          // first call only: ask the owner, call again
    Decision Decision        // act | would-act | leave | cant-tell
    Reason   DecisionReason
    Wake     []string         // identities to name when Decision is act
    Closed   []string         // noticed identities missing from the answer's open list
}
// KeepFacts: the covered stamp's checked_at and holds_due, read by the
// Config.DueKeepFacts function internal/cli supplies.
// Enabled false means no due path (the off switch): past Keep's first
// two checks the marker drops as on main, never the 24-hour keep.
type KeepFacts struct { Enabled, Stamped, HoldsDue bool; CheckedAt time.Time; Presence jobstate.Presence }
// KeepTimes: the unstick state's due_kept_since and due_keep_origin, and
// the newest due-wake entry in told (zero when none).
type KeepTimes struct { KeptSince, Origin, LastDueTold time.Time }
// Keep: the keep rule over the class, the keep times, the stamp and the
// three-way job reading, applied to the finished list. KeepFacts.Presence
// comes from the same jobs-directory reading the scheduled pass uses
// (Issue 6's three-way reading, or #786's ReadPresence), filled by the
// same Config.DueKeepFacts call, not from the watcher's own listing.
// factsErr is DueKeepFacts' error, an untrusted store included.
// Checked in this order, the first that answers wins:
//  1. dueActOwed (a due-wake act in flight or an owed due-wake
//     PendingWake): keep, whatever canAct, Enabled, factsErr or KeepMax
//     say, so in_flight_identities never drops mid-act; it is bounded by
//     the drain and by the pending wake's 24-hour wake-stale age.
//  2. class finished (never gone) and a due-wake told entry newer than
//     f.CheckedAt (or with no stamp), at most 24 hours old: keep,
//     whatever canAct, Enabled, factsErr or KeepMax say, so told isn't
//     dropped before the scheduled pass copies it into woken/.
//  3. !canAct (the pass's one canAct value: armed, not ledger-latched,
//     actor wired, the gate behind `niwa observe arm`): drop.
//  4. factsErr != nil or !f.Enabled: drop.
//  5. Origin zero (the pass's state write failed, so nothing has been
//     recorded yet), Origin.After(now), or !now.Before(Origin + KeepMax):
//     drop, so the 90th day after Origin is the first day dropped. A
//     session whose try-lock failed never reaches Keep: the drop loop
//     skips it (Issue 7), so a held slot never drops it here.
//  6. the stamp, freshness and job-reading rules: keep or drop.
// Keep's inputs, under the session hold kept through the drop loop and
// never from a second file read: dueActOwed and LastDueTold come from
// the state decide read; KeptSince and Origin come from a three-way
// result decide hands the drop loop: no write needed this pass (main
// writes a finished session only when dropped or changed) gives the
// values as read with this pass's in-memory set applied; a write that
// landed gives the written values; a failed write gives zero. The write
// sites are decide's two writeState calls (writeState already returns
// a bool; decide now passes it up) and startAct's write when
// finishPending starts an act.
// So a finished session whose write fails drops at step 5 unless step 1
// or 2 keeps it, and a session whose state can't be read (decide returns
// early, as on main) has no owed act, no told entry and a zero Origin,
// and drops as on main.
// A time after now (a clock set back, a hand edit) never extends a
// bound: a told entry dated in the future doesn't count at step 2, a
// future Origin drops at step 5, and at step 6 a future KeptSince,
// covered/ checked_at or ran.json time counts as stale, as readArmed
// treats a future check time as stale.
func Keep(now time.Time, class Class, t KeepTimes, canAct, dueActOwed bool, f KeepFacts, factsErr error) bool
// Config gains DueNotices func(Marker) ([]string, error) and
// DueKeepFacts func(Marker) (KeepFacts, error) and DueFacts func(Marker)
// DueFacts (person activity, hold record, daemon state, each a Fact so an
// unreadable read is carried; SessionFacts is unchanged); the dialog and
// running-turn facts come from the pass class. nil means no due path.
// RemoveDueNotices func(Marker, []string) error removes the named notices
// (a missing file is success) for the pass's own removals (told filter,
// question-closed, an identity no longer open); on an error the notice is
// kept and the next pass retries, with a cant-tell store-untrusted line.
// DueNotices returns identities sorted by left_at, ties by identity.
// The open re-check rides #786's owner seam, extended by the ask this
// design makes of #786 with the list to check:
//   AskOwner(m Marker, p ParentFacts, goneSince time.Time, open []string) OwnerAnswer
// (ParentFacts and OwnerAnswer are #786's types.) AuthorityAnswer is
// { Allowed bool; Reason DecisionReason }, filled by a new
// Config.DueAuthority func(Marker) AuthorityAnswer that internal/cli
// supplies over the observe-due-wake point.
// where OwnerAnswer gains Open []string. The watcher's decide and
// finishPending call it with the noticed identities: decide only after a
// first DecideDue call returned NeedsOwner, finishPending only past its
// own earlier checks; the CLI-supplied AskOwner returns Open
// already intersected with them and identity-checked, so internal/observe
// keeps no second identity filter.
//
// Lock order, everywhere: the session lock (unstick/<sid>.lock), then
// unstick/host.lock, then the retask core's own instance lock. The two
// unstick/ locks are taken by callers in internal/cli or the watcher,
// never by the retask core. The pass never blocks on a session lock an
// act holds: for a session whose slot is held it keeps due_last_decision
// and due_last_reason in memory and persists them once the slot drains,
// and writes due_kept_since and due_keep_origin only in decide's one write, skipping a held
// session. The one place the pass takes the session lock: the watcher,
// once per session per pass, with a try-lock through the helper, which
// returns a hold value. It calls actor.drain() first (only the drain
// clears held, so after it w.actor.holds is true only for a queued or
// running act), then try-locks the union of marker sessions and
// drained-outcome sessions the actor doesn't hold (flock can't say who
// holds it); a drained outcome whose try-lock fails is put back with
// actor.retain, no line. Under those holds it settles every drained
// outcome (a session with no marker included), then runs the ledger
// latch, disarm and the one canAct computation as main does, then
// decides in a second loop that reuses the holds, and keeps them
// through the finished-marker drop loop so RemoveUnstickState runs
// held: main's drain-before-decide order is kept. A failed try-lock on
// a session the actor doesn't hold means
// a hand-run retask or resume: the session is skipped for the pass with
// act-pending (a drained outcome is put back with actor.retain and no
// line is written), so a long retask never stalls the observer. Every
// pass write for that session (the drain, startAct's InFlight write,
// due_last_decision, due_last_reason, due_refused_at,
// due_refused_reason, due_kept_since, due_keep_origin) runs under that hold; none takes a second descriptor
// or a second try-lock. startAct takes only host.lock under the session
// hold and, for a session it enqueues, releases both before enqueue and
// marks the hold released, so the watcher never unlocks that descriptor
// a second time; every other hold the watcher releases once, after the
// drop loop. The drop loop skips a session the actor holds or just
// enqueued (it is dropped on a later pass, under a fresh hold), so
// RemoveUnstickState always runs held;
// the actor's observerDueWake then
// takes the session lock again with a try-lock and holds it for the
// retask run, and a lock taken in between by a hand-run command ends the
// act with leave/act-pending, notices kept, so the one actor never waits.
//
// DueDeferral checks person-active before the shared limits, the reverse
// of Decide's order; this is deliberate (a person's activity is the
// cheaper, more frequent reason), and CheckLimits isn't reordered.

// internal/cli
func observerDueWake(ctx context.Context, m observe.Marker, req observe.UnstickRequest) observe.UnstickResult
const observeDueWakePoint = "observe-due-wake"
```

The files and fields both passes read are a contract between the
scheduled pass and the observer's due path, so they are fixed here:

| File or field | Fields and allowed values |
|---------------|---------------------------|
| `notices/<sid>/<qid>.json` | `schema: "niwa.due.notice/v1"`, `session_id`, `question`, `left_at` (RFC 3339 UTC) |
| `covered/<sid>.json` | `schema: "niwa.due.covered/v1"`, `session_id`, `checked_at`, `holds_due` (bool) |
| `woken/<qid>.json` | `schema: "niwa.due.woken/v1"`, `question`, `session_id`, `kind` (`review` or `dispatched`), `by` (`watch` or `observe`), `started_at`, `confirmed_at` (absent until delivered), `closed_seen_at` (absent until koto first resolves the question closed, cleared by a later open reading; the record is pruned 7 days after it); written by the scheduled pass only |
| `~/.niwa/observer/unstick/<sid>.json` (observer's, read by the pass) | #786's `told`, keyed by identity and then kind (`identity -> {kind -> at}`, kind `orphan-return` or `due-wake`, the 64 cap counting identities), read strictly and never written by the pass; the due path adds optional fields only the observer reads and writes: `due_kept_since` (RFC 3339 UTC, cleared when the session is classed live, left as it is on `can't tell`), `due_keep_origin` (RFC 3339 UTC, set on the first finished pass and never cleared; it goes only with the unstick state), `due_refused_at` (RFC 3339 UTC) and `due_refused_reason`, set by the drain only for a due act's result with `!Stopped && !Sent && Reason == ""` (so never a PreStop or PreDeliver hook refusal, which carries a `Reason`) and a state of `policy-tightened` or `options-drift`; the hold keys on that state word wherever the refusal came from, so a resolve failure whose `refusalWord` is `policy-tightened` (`applyHostMode` during resolve) holds too; `state-unknown` (what `observerDueWake` returns on a session-id mismatch), every other resolve-failure word (`unknown-target`, `invalid-record` and the rest) and every other state set no hold; for an hour after `due_refused_at` (a future one holds nothing, and so does a `due_refused_reason` read back that isn't exactly `policy-tightened` or `options-drift`, so a forged string never reaches a line) `DecideDue` and `finishPending` write `due_refused_reason` again without acting or asking the owner, `due_last_decision` and `due_last_reason`, `in_flight_kind`, `in_flight_identities` (at most 10 validated identities) and `in_flight_turn` (the transcript's last turn id before the stop), all three written atomically with `InFlight` before the stop; and `pending_wake_counted` (bool), set in the same write that rebuilds a due `PendingWake` after a restart, cleared with that `PendingWake`, and absent on a pending wake left by a PreDeliver refusal. The pass writes `wakes` for a review session only, under `unstick/<sid>.lock`, and removes the file with the review |
| `~/.niwa/observer/unstick/host.json` | the host's `acts`, written by the observer and by the scheduled pass for a review wake, each under `unstick/host.lock`, re-read under the lock before an append |
| `reported/<qid>.json` | `schema: "niwa.due.reported/v1"`, `question`, `reason` (`cant-be-met` or `holder-gone`), `reported_at` |
| `ran.json` | `schema: "niwa.due.ran/v1"`, `at` (RFC 3339 UTC); rewritten by every due step ending `complete` or `timeout`, read by `DueKeepFacts` |
| `cursor.json` | `schema: "niwa.due.cursor/v1"`, `after` (a session id, checked with `workspace.ValidSessionID` when read and used only as a comparison key, never in a path) |
| `watch-status.json`, `due` object | `ended` (`complete`, `timeout`, `koto-error`, `koto-absent`, `koto-too-old`, `store-untrusted` or `disabled`); counts `due`, `woken`, `notices_left`, `unreadable`, `cant_be_met`, `holder_gone`, `lost`, `over_cap`; `deferred` (an object from reason word to count); `items` (a list of `{question, outcome, reason}` naming each question the pass reported; `outcome` is one of `woken`, `notice-left`, `deferred`, `refused`, `waiting`, `unreadable`, `cant-be-met`, `holder-gone`, `lost` or `over-cap`) |
| observer record, due decision | an ordinary `DecisionLine` (`internal/observe/record.go`): `kind: "decision"`, `session` (the bare session id; `parseRecordLine` drops a decision line without `decision` or with a session that isn't a bare name), `decision` (`act`, `would-act`, `leave` or `cant-tell`), `reason` (`due-question` on `act` and `would-act`; the deferral, limit or re-check word on `leave`; the unreadable word, `outcome-lost` or retask's state word on `cant-tell`), `attempts`, `outcome` (`delivered` or retask's state word, on the line that drains an act), and the identities in the `identities` field #786 adds. The existing `class` field carries the pass class: `DecideDue` sets it on its own lines, and sets the `due-wake` request's class to the pass class so the drained line (whose class main takes from the request, `actor.go:376`) carries it too; for a `due-wake` `PendingWake`, `finishPending` keeps the stored class rather than replacing a non-dialog class with `permission-prompt` as it does for a dialog wake (`actor.go:310-312`). The drained line carries `actor` as today. No other field is added |

`cant_be_met` and `holder_gone` count questions newly reported on that
pass, the ones that got a `reported/` record; a question already reported
isn't counted again. `lost` counts standing review claims with no
`confirmed_at` whose question is still open, on every pass; a dispatched
wake the observer lost shows on its record as `cant-tell` with
`outcome-lost`. `notices_left` counts notices
written on that pass. `unreadable` carries its cause in the item's
`reason`: `unreachable`, `rate-limited` or `not-visible` for a failed read,
`outside-workspace`, `over-horizon` or `bad-identity` for a condition
never read. A
condition left unread because the 50-read budget ran out is an item with
outcome `waiting` and reason `budget`, and is read first on a later pass
through the cursor.

`Probe` runs `koto version` and compares it with the first koto release
that has the `due` field, a constant in `internal/due`; below it the step
records `koto-too-old` and stops. Notice removal is idempotent on both
sides: the scheduled pass and the observer each remove with a plain unlink
that treats "already gone" as success, so a race between them leaves the
same end state. The scheduled pass writes notices only under its pass
lock, and the observer never writes one.

Grammar character sets: owner and repository match
`[A-Za-z0-9][A-Za-z0-9._-]{0,99}` and are never `.` or `..`, compared with
the workspace's configured repositories case-insensitively; a tag is at
most 200 characters from `[A-Za-z0-9._/+-]`, with no `..`, no leading or
trailing `/`, no `//` and no trailing `.lock`. Each path segment is
percent-encoded when the request is built, and a test asserts the final
request path for hostile inputs.

Question identities are koto session names (letters, digits, `.`, `_`,
`-`) followed by `/` and koto's twelve-digit decision id, at most 150
characters in all, so the base32 file name (at most 240 characters plus
`.json`) stays under the 255-byte name limit. niwa's own koto-name check
also allows `~` and names up to 256 characters; a question whose identity
falls outside this narrower set is never evaluated, and the status names
it with outcome `unreadable` and reason `bad-identity`. niwa's parser of
`koto decisions open --format v1` output keeps only each question's
identity, its `due` field and its raise time (the timestamp koto records
with the decision, printed in the listing as Phase 1 requires) and
ignores everything else. The raise time is the ordering key for the
10-per-session cap and for `budget`; ties break by identity. Decision ids
aren't used for ordering, since they aren't comparable across the koto
sessions under one anchor. The koto adapter
refuses an identity or session id that starts with `-` and passes every
positional value after `--`, with a hostile-input test like the one on
request paths. The observer never runs koto. The scheduled pass runs
only a koto its install record pins, checked the way every other
scheduled binary is (below), and passes the child no GitHub token in its
environment.

The evaluator re-checks every condition against the workspace's configured
repositories before reading it, because a session can write the `due`
field to koto directly and skip `niwa due check`; a condition naming
another repository is `outside-workspace` and is never read. A time
condition more than 90 days ahead is refused as malformed at raise by
two checks: `niwa due check` through `CheckHorizon`, and koto's own
parse, which measures the horizon from its recording time (Phase 1). The
evaluator applies the same rule against the pass's clock as a backstop
for a value that got past both (a koto build without the rule, a skewed
clock): it reports `over-horizon` and never evaluates the condition.
GitHub reads for due conditions don't follow redirects: a 3xx answer is
`unreadable`.

Two caps bound what a session can schedule for itself. The due step
evaluates at most 10 questions with a due condition per session (oldest
raised first, by koto's raise time; the
rest report `over-cap`), counted after dropping questions that already
have a `woken/` record or a `holder-gone` record, so questions already
dealt with never crowd out newer ones; for a gone holder, the 90-day
`holder-gone` naming runs over every open question before the cap is
applied, so a gone session with more than 10 questions still reaches
the point where none counts. And a due wake is one of the observer's
acts for limit purposes, on either pass: 6 delivered wakes per session
in 24 hours (`DailyWakes`), 12 acts per host in an hour (`HostActs`),
and for a dispatched session at most 3 attempts (`MaxAttempts`) without
the session moving in between, counted
together with every dialog, stop and orphan act in the observer's
unstick store, which holds times, not questions, so raising and closing
questions can't reset it. There is no separate due cap. A further wake
waits with the limit's own word, `attempts-used`, `daily-limit` or
`host-limit`.

A workspace can turn the feature off with `due_questions = false` under
`[watch]` in its configuration; the due step then records `disabled` and
does nothing, and the observer's due path reads no notices for that
workspace and keeps no finished marker for it: `DueKeepFacts` returns a
"no due path" value, so a finished session drops as on main rather than
taking the 24-hour no-stamp window. The 50-read GitHub budget is spent round-robin across
sessions, starting each pass after the session where the last pass
stopped, so one session's questions can't starve another's.

At the start of the due step, and at the start of the observer's due path,
the due directory's trust is checked (owned by the user, mode 0700, not a
symlink), and the same check applies to each subdirectory before it is
read or written; files inside are opened with `O_NOFOLLOW` and refused
when owned by another user. An untrusted directory ends the step with
`store-untrusted` and nothing is read from it or written to it.

`came_due` is recorded once per question. Before recording, the due step
asks koto whether the question already carries the event (`CameDue`
returns `recorded=false` when it does, and the adapter also maps koto's
refusal of a duplicate `came_due` to `recorded=false`), so a question
whose wake waits on a deferral pass after pass gets one event, not one per
pass.

Condition strings: `time:2026-12-19T09:00Z`, `merged:owner/repo#123`,
`tag:owner/repo@v1.2.0`. Exit and reason words of `niwa due check`:
`unknown-kind`, `malformed`, `outside-workspace`. Status reason words for
the due step: `timeout`, `koto-error`, `koto-absent`, `koto-too-old`,
`unreadable`, `cant-be-met`, `holder-gone`, `store-untrusted`,
`over-cap`, `outside-workspace`, `over-horizon`, `disabled`,
`budget`, `halted`, the read causes `unreachable`, `rate-limited` and `not-visible`,
and the deferral words in the closed set under Phase 2b.

### Data Flow

1. A session runs `shirabe question raise --due merged:o/r#12`. shirabe
   runs `niwa due check`, then records the escalate decision with the
   `due` subject field; koto parses it again.
2. A scheduled pass ends its staging work and starts the due step with a
   30-second deadline. For each covered session it runs
   `koto decisions open --at anchor-<sid> --format v1` and keeps the
   questions with a `due` field. For each covered dispatched session it
   copies any due identity in the session's `told` to `woken/`, checks
   runner liveness (a session the runner no longer lists is
   holder-gone, step 5) and writes `covered/<sid>.json` with `holds_due`
   true when any question still counts (Decision 2: open, with a due
   condition, no `woken/` record, and for a gone holder no `holder-gone`
   record) and false otherwise, whether or not anything has come due.
3. For each, it skips a question with a `woken/` record, reads the
   condition, and records unreadable, can't-be-met or not-due results in
   the pass status (a can't-be-met result only when the question has no
   `reported/` record yet, and it then writes one).
4. For each question found due it records `came_due` in koto, then:
   for a review session, in this one order: the deferral list; the
   `halted` check (refused, no act); under both `unstick/` locks,
   `CheckLimits` and the append to `acts`, then both locks released;
   the `woken/<qid>` claims; the retask core, whose continuation checks
   run before anything is sent. A wake the core refuses before anything
   was sent releases its claims; if nothing was stopped either, it
   removes, under `unstick/host.lock`, exactly one `acts` entry with the
   time it wrote (no match removes nothing), so a standing refusal never
   uses up the host's limit, while a refusal after a stop keeps its act. A sent wake delivers one resume naming every due
   question and confirms the record (a session the staging loop
   continued on this pass has a turn running and is deferred); for a
   dispatched session, writes `notices/<sid>/<qid>.json` (create-only:
   an existing notice is left as it is and not counted again).
5. It removes notices for questions that closed, whose holder is gone,
   or that have a `woken/<qid>` record (one it finds or one `CopyTold`
   just wrote), prunes wake records of closed questions, and writes the counts to
   `watch-status.json`.
6. The observer's next pass reads the notices for each session it
   watches through a marker, removes the notice of any identity already
   in `told` as `due-wake` (so no stale notice outlives `told`), lets a
   dialog, stop or orphan act go first (Decision 5), applies the deferral
   list and the shared limits, re-checks through the `question-owner`
   ask, and queues one `due-wake` act. The act re-checks in PreStop and
   PreDeliver, wakes once through the retask core, and its PostCommit
   removes the notices; the pass that drains the outcome writes the
   identities to `told` on any sent result, and the decision line. When the session later
   finishes, the keep rule holds its marker while its `covered/` stamp
   says it still holds a question with a due condition.
7. When the waiting shirabe run is re-invoked, its entry point sees the
   `came_due` event and continues with `question_state: due`.

## Implementation Approach

### Phase 1: koto due field and came_due kind (koto repository)

The field and the event come first because every later phase reads them.

Deliverables:
- `due` optional field on the escalate subject, grammar and refusals,
  including a `time` value more than 90 days after the recording time,
  refused as malformed.
- Each question's raise time printed by `koto decisions open --format v1`.
- `came_due` lifecycle kind, recordable by a session other than the
  question's raiser (as `moot` is), and refused as a duplicate on a
  question that already has one; both shown by `koto decisions open` and
  `koto decisions history`.

### Phase 2: Condition grammar, `niwa due check` and the review anchor

Deliverables:
- `internal/due` grammar and workspace check, with tests.
- `niwa due check` command and its functional scenario.
- A check, pinned by a functional scenario, that questions a staged
  review session raises list under `anchor-<session id>` with the id the
  staged record holds. koto's start hook creates that anchor for every
  agent session and is the only mechanism; niwa writes nothing for it.
  A session's koto origin is its dispatcher record and
  `KOTO_DISPATCHER_*` names a parent, so niwa never points it at the
  session's own anchor (and watch learns the id only after launch). The
  scheduled pass execs no koto for it, so no unpinned koto from `PATH`
  runs on the timer; the only koto the pass runs is the pinned one
  Phase 4 checks. If the start hook turns out not to create the anchor,
  the review half of this design comes back for review.

### Phase 2b: Deferral facts shared with the observer

The scheduled pass has to apply the observer's deferral list to review
sessions, so the fact gathering moves where both can call it, and a due
wake gets its own closed set of reason words.

Deliverables:
- A pure function in `internal/observe`,
  `DueDeferral(in DueDeferralInput) (DecisionReason, bool)`, over facts
  the caller supplies (session kind, person activity, dialog, running
  turn, hold record, daemon state, and which of them were
  unreadable), returning the first word of the closed set below that
  applies, or false when none does. This follows the existing seam:
  `Decide` is a pure function over facts `internal/cli` gathers. One
  helper in `internal/cli` gathers the stateless facts for a session id
  and is called by both the scheduled pass and the observer; the dialog
  and running-turn facts come from the listing row's waiting field for a
  review session and from the watcher's own pass class for a dispatched
  one (see Key assumptions under Decision 3). `SessionKind`
  (`dispatched` or `review`) is a new type. The function reads no due
  store and no limit state, so `internal/observe` doesn't import
  `internal/due`; the limits are applied after it by the shared limit
  check. The observer's `Decide` keeps its own table and its behavior;
  the two share the fact readers, not the table. The new words become new
  rows of `decisionReasons`, so the rendered reason table in the session
  watcher guide grows by those rows and its table test stays green.

The closed deferral set for a due wake. The `DueDeferral` rows are in
the order `DueDeferral` checks them; the dispatched-only rows
(authority, `stopped`, `act-pending`, the limits and the rest) are
checked in `DecideDue`'s order (Key Interfaces), not this table's. These
are the only conditions under which a due wake waits; every word lands in
the status `deferred` map or in the `reason` of the observer's decision
line. A lock not taken in time (`timeout`), an unreadable owner answer
(`answer-unreadable`) and an unreadable job listing
(`jobs-unreadable`) are the second row's case: a fact that can't be
read. An owner ask that fails otherwise (`answer-failed`,
`answer-timeout`, `answer-undecided`) defers as `leave`, as the word
table says. An unarmed host isn't a
deferral for a dispatched session: the observer writes `would-act`, as it
does for its other acts.

| R14 condition | Word | Applied by | New in `internal/observe` |
|---------------|------|------------|---------------------------|
| review only: the staging loop continued the session this pass (checked first, so the caller reads no other fact) | `running-turn` | `DueDeferral` | yes |
| a fact below can't be read | `activity-unreadable` (person activity), `hold-unreadable` (hold record), `listing-unreadable` (runner listing or transcript, behind the dialog and running-turn facts), `daemon-unreadable` (daemon state); for a dispatched session an unreadable listing is already the `can't tell` class, decided before `DueDeferral` | `DueDeferral` | `listing-unreadable` and `daemon-unreadable` |
| a person typed within 30 minutes | `person-active` | `DueDeferral` | no |
| a permission prompt or question dialog is open | `waiting-on-person` | `DueDeferral` | yes |
| a turn or background task is running | `running-turn` | `DueDeferral` | yes |
| a hold-for-person record exists | `held` | `DueDeferral` | no |
| the runner's daemon isn't running | `daemon-down` | `DueDeferral` | yes |
| dispatched only: the session's authority doesn't let the observer act unasked | `no-authority`, `authority-unreadable` | the authority check, in `DecideDue` before any act and again in PreStop | no |
| dispatched only: the session is stopped and left to #740's stop table | `stopped` | `DecideDue`'s class routing, ahead of `DueDeferral` | yes |
| dispatched only: another observer act is queued, in flight or owed, or #786's orphan decision wants the session | `act-pending` | `DecideDue`'s class routing, ahead of `DueDeferral` | yes |
| the observer's limits: 6 delivered wakes in 24 hours, 12 host acts in an hour, and for a dispatched session 3 attempts | `daily-limit`, `host-limit`, `attempts-used` | `CheckLimits` | no |

`Decide`'s other rows (`interactive`, `too-soon`, `nobody-there`) are not
due-wake deferrals: a session started with `--interactive` is still woken
for a question it asked to be woken for. Its limit rows are shared, not
separate: a due wake and a dialog, stop or orphan act draw on the same
three counts.

The observer's re-check adds the words it leaves on that aren't
deferrals of the session's state: `question-closed`,
`question-owner-unconfigured`, and the runner's `answer-failed`,
`answer-timeout`, `answer-unreadable` and `answer-undecided`, and #786's
`answers-config-unreadable` (`cant-tell`) (Decision 5).

### Phase 3: shirabe raise flag (shirabe repository)

Depends on Phases 1 and 2.

Deliverables:
- `shirabe question raise --due`, calling `niwa due check`.
- A repeated `--due` refused as `malformed`, naming the condition, with
  no question recorded (PRD AC9).

### Phase 4: Evaluator, due store and the scheduled pass's due step

Depends on Phases 1 and 2.

Deliverables:
- `internal/due` evaluator, reader interface, store.
- `PullState`, `RepoReadable` and `TagRef` in `internal/github`.
- Due step in the scheduled pass, koto's optional pin checked beside
  `scheduledBinaries` (never added to it), `came_due`
  recording, notices and `covered/` stamps, the three-way job reading,
  koto's optional pin in the install record, status counts. (The copy of
  `told` into `woken/` ships with Phase 6's act, when `told` exists.)

### Phase 5: Review session wake

Depends on Phases 2b and 4.

Deliverables:
- Due prompt variant in `watch_continue.go`; claim and confirm around
  delivery; `observe.CheckLimits` extracted from `Decide` unchanged, and
  the review wake's counts (no attempts) in the observer's unstick store
  under `unstick/<sid>.lock` and `unstick/host.lock`, with the observer
  re-reading `host.json` under the lock and the review file removed with
  the review;
  deferral list for review sessions, under which a session continued for
  a new head on the same pass waits for the next.

### Phase 6: Observer due path

Depends on Phases 2b, 4 and 5 (Phase 5 brings `CheckLimits` and the lock
helper), and on niwa#786 (request kind, `told` with
its kind key, the `question-owner` ask with its `open` list, the decision
line's `identities`) and niwa#740 (the stop table, the per-session lock)
having landed. Built by this
feature; the session-watch lane reviews the design's observer sections
and every pull request in this phase. Until it lands, a due question
held by a dispatched session leaves a notice and no wake, which is why
the PRD limits its dispatched-session criterion to that case.

Deliverables, in three pull requests:
- The act: `KindDueWake`, `observeDuePrompt`, `observerDueWake` with its
  PreStop, PreDeliver and PostCommit, the routing in `Config.Unstick`,
  the `observe-due-wake` authority point, `in_flight_kind`,
  `in_flight_identities` and `in_flight_turn`, the lost-act rule that writes a `due-wake`
  act's identities to `told` at restart, the drained line in the
  `DecisionLine` shape, and the pass's copy of `due-wake` tells into
  `woken/`.
- The decision: `Config.DueNotices` and the notice reader (dispatch
  markers only, never #780's unwatched entries or route file),
  `DecideDue` with Decision 5's order (using Phase 5's `CheckLimits`), the held refusal
  (`due_refused_at`, `due_refused_reason`) and the re-check through
  `question-owner`'s `open` list.
- The keep rule in the drop of finished markers, with `Config.DueKeepFacts`
  and `due_kept_since`, behind the pass's `canAct` (so behind `niwa
  observe arm`) and capped at 90 days from `due_keep_origin`, tested
  against main's exit path and against #780's.

### Phase 7: shirabe carry-on (shirabe repository)

Depends on Phase 1.

Deliverables:
- `--continue-waiting` carry-on on `came_due` in `scope-open.sh` and
  `work-on-open.sh`, continuing to re-examine the question without
  passing any answer gate.

### Phase 8: Guide and end-to-end scenarios

Depends on Phase 5 for the guide and the review-session scenarios, which
ship first. The dispatched-session scenarios (PRD AC2, the dispatched
halves of AC12 and AC13, AC19's observer record, AC23 and AC27) wait on
Phase 6 and are added with the pull request that makes each pass: AC2,
AC12, AC23 and AC27 with the decision, AC13 with the keep rule.

Deliverables:
- `docs/guides/due-questions.md`; `@critical` functional scenarios for the
  review wake and the not-due and closed-early cases.

## Security Considerations

**Condition text is untrusted input.** A session writes the condition, and
a session can be steered by what it read. The condition is never run and
never fetched as a URL: it is parsed against a closed grammar by
`niwa due check` at raise time and again by koto when recorded, and the
only network use is three fixed GitHub GET endpoints (a pull request's
state, a tag ref, and the repository itself for `RepoReadable`), each
call counting against the pass's 50-read budget. The repository has to be one of the workspace's configured
repositories, checked at raise time and again when the condition is
evaluated, so a condition can't be used to probe what else the user's
token reaches.

**Nothing read reaches a prompt.** A wake prompt, for a review session or
a dispatched one, is fixed wording plus, per question, koto's twelve-digit
decision id and the session's own anchor, and it is always the exact end
of the task the session receives. The raising koto session's name never
appears: a session chooses it, and an agent that plants a question under
another session's anchor chooses it for that session's prompt. Retask's
core may put its own fixed decline block and worktree note in front of
the prompt; the block names only calls the session itself had open, with
their inputs escaped and capped, and the due path acts only on a session
with no open call, so the block's call list is empty in practice; it can
still appear with its fixed lost-names wording when the transcript can't
be read, which the AC17 test covers too. The worktree note names the
session's worktree path, which holds an agent-chosen slug; the core takes
it from validated worktree lifecycle records, with control characters
excluded, and prints it both shell-quoted and raw in its prose sentence,
as it does on every retask. A session can fill another session's `told`
to its 64-identity cap by planting questions under its anchor (about 7
wakes of up to 10 identities each, a little over a day at 6 wakes a day),
after which due wakes for that session stop with
`told-full`; that is a lasting denial of the due wake for that session,
accepted here as #786's cap; its remedy is the koto store's write-deny
entry (residual risks, below), which stops the planting, and a fresh
dispatch, which starts an empty `told`. The due path
supplies no question, pull request or tag text and no koto session name,
which the AC17 test checks over the whole task, with a hostile koto
session name among its cases. Identities are validated against a closed
character set before they are used as a file name, and are encoded
before becoming a path, so an identity can't traverse out of the due
store.

**The due store is a trust boundary.** Notices, `covered/` stamps and
wake records live under `~/.niwa/w-<key>/due/`: 0700, owned by the user,
written atomically at 0600, and read strictly (no symlinks, no other
owner, no group or world bits, a size cap). That directory is on the
guide's list of places to deny an agent's writes, which holds only where
a sandbox enforces it; without one, a same-user agent can forge notices,
`covered/` stamps, `told`, and the limit files (`host.json` and a
session's `wakes`), the last of which resets the limits. The observer finds the store
through the watched marker's own workspace root, never through anything
in a notice, reads it only for a session with a dispatch marker, and
trusts from a notice only a validated question identity that agrees with
the directory name and the marker. Before waking, and again before the
stop and before the wake, it confirms through the `question-owner` ask
that the identity is among the session's open questions. The worst a
forged notice can do is one early wake, with a fixed prompt, for any
question the owner read lists as open for that session, whether or not
it has a due condition (the re-check proves the question open, not
due); that wake also
writes the identity to `told`, so it uses up the question's real wake
when its condition later comes due.

**The scheduled pass reads the observer's store, and writes it only
under the observer's locks.** The pass reads `told` strictly and never
writes it, and copies to the workspace-wide `woken/` only a `due-wake`
entry whose identity it has just listed open at that session's own
anchor, so a lying owner command can't suppress another session's due
wake through the copy. For a review wake it adds to a session's `wakes`
under #740's per-session lock and to the host's `acts` under
`unstick/host.lock`, checking and appending inside one hold of both and
holding neither across delivery, the same files and checks the observer
uses, so a review wake can't escape the host's act limit, the two passes
can't both take the host's last slot, and the observer never reads a
half-written count.

**A wake grants nothing new.** The woken session runs under the authority
it already had. One reach is deliberate: unlike `observe-unstick`, the
due act wakes an autonomous session started with `--interactive`, bounded
by the authority check and the 30-minute person-activity deferral, since
the session chose the question's due time itself. A review wake passes the continuation's checks (the review
settings re-applied with a matching digest, the sandbox setting kept).
Review wakes need no arming, as the review continuation needs none
today; a pull request's author can already start a review turn by
pushing, so a session waking itself for its own question adds little. An
observer due wake needs the armed host and passes niwa's authority check
at `observe-due-wake`, which, like `observe-unstick`, lets the observer
act only when the point's decider for the session is `session`. A
supervised or strict session, or one with no usable record, is refused
`no-authority` and its notice stays. The point resolves from the level
alone; no declaration source exists on main, and `authority.Decide`
would let a future one only narrow it.

**The `came_due` event is a signal, not an input to waking or to a gate.**
niwa wakes only on its own evaluation of the condition, never because a
`came_due` event exists. shirabe lets a waiting run continue on the event
only to re-examine the question; no gate accepts it as an answer. A session
that sets a short due time on an approval question, or records the event
itself, gets another look at its own question and nothing more: the
approval still needs an answer from someone with authority over the run.

**Which waiting points the event reaches.** shirabe's only change is that
`--continue-waiting` in `scope-open.sh` and `work-on-open.sh` continues a
run waiting at `done_waiting` when its question has a `came_due` event, to
re-examine the question. Every point that waits on a person's answer
(the `decide_first` answer gate, plan filing approval, the merge and
review pauses) reads answers as today and is unchanged; the shirabe
issue's acceptance criteria list each of them and test that the event
passes none. The raiser can record the event on its own question and so
trigger its own re-examination early, which grants nothing it didn't
have.

**A session can't wake itself without bound.** The asker writes its own
condition, so a woken session could raise a new question due in minutes.
The due step evaluates at most 10 questions with a due condition per
session, and a due wake draws on the observer's own limits, shared with
every other observer act: 6 delivered wakes per session in 24 hours and
12 acts per host in an hour, counted from times in the observer's
unstick store, so raising and closing questions can't reset the count.
Attempts reset when a dispatched session moves, so the daily count is
the real per-session bound. The count lives in the unstick state, which
the observer removes with the marker; a session whose marker drops and
is planted again starts a fresh count, as it does for dialog wakes
today. The host count is shared, so one workspace's sessions waking
themselves can use up the 12 host acts in an hour and delay a dialog
unstick elsewhere by up to an hour, and since review wakes need no
arming, an agent planting questions under enough review anchors can
repeat that every hour for as long as the planting goes on; the guide
says so, and the off switch and the koto store's write-deny entry
stop it. A time condition can be at most 90 days ahead, a finished
holder's marker is kept only on an armed host while the runner still
lists it, and for at most 90 days from its first finished pass under
that marker, which no due wake resets. The one exception, on any host,
is up to 24 hours more to finish an act already in flight or owed, or
to copy a sent wake's `told` record, unless a fault (a `told` write
that keeps failing, below) holds it longer for as long as the fault
lasts. Past the cap no new wake starts in
that time; before it, a notice left from before can still be woken once
per identity, within the limits. A standing refusal that gives back its
`acts` entry and counts no attempt (a result with no hook `Reason`
and the state word `policy-tightened` or `options-drift`, wherever it
came from, so a resolve failure carrying `policy-tightened` from
`applyHostMode` holds too; never a hook's deferral, never
`state-unknown`, which a session-id mismatch gives, and never
`unknown-target`, `invalid-record` or another resolve word) is held for an hour: the drain records
`due_refused_at` and `due_refused_reason` on the unstick state, and
until an hour after it (a future value holds nothing, so a clock set
back or a forged value can't suppress wakes without end, and a reason
read back that isn't exactly `policy-tightened` or `options-drift`
holds nothing, so a forged string never reaches a line) `DecideDue`
and `finishPending` write that reason again without starting an act
or asking the owner. A forged hold suppresses that session's due wakes
for at most an hour at a time, as a forged `told` suppresses one. So a
held refusal (`policy-tightened` or `options-drift`) reruns the retask
core and up to two owner asks (the decision's and, for an
`options-drift` the core returns after PreStop, PreStop's re-check) at
most once an hour for as long as the session
lives, live or finished (90 days for a finished holder). A hook refusal (PreStop or PreDeliver) has no
hold: it reruns on each observer pass while the condition lasts, at
the cost of up to three owner asks (the decision's, PreStop's and
PreDeliver's re-checks) and one retask start per pass, the same order
as the unarmed-host owner ask below. Only the first PreDeliver refusal,
the one after the core's own stop, keeps its act; every rerun acts on
a session already stopped, so its refusal stops and sends nothing,
takes its `acts` entry back and counts no attempt (`settleAct` counts
an attempt only for a delivered wake). The bound on those reruns is
the owed wake's 24-hour stale age, and for a fresh decision's PreStop
refusal the session's life and the 90-day keep. The refusals the hold
leaves out on purpose (`state-unknown` from a session-id mismatch,
`unknown-target`, `invalid-record` and the other resolve words, as for
an instance deleted by hand) are often transient, so they rerun on
every observer pass. They fall in two groups. Resolve failures and
`observerDueWake`'s own session-id mismatch cost one owner ask and one
resolve a pass. Refusals the retask core returns with nothing stopped
(its own `state-unknown` before or after PreStop, `agent-unsupported`,
`busy` as `running-turn`, `held-for-person` and the like) cost one core start and its listing reads a pass, plus up
to two owner asks (the decision's and, past PreStop, PreStop's
re-check). Neither group has a host act counted across passes or a
model run, and both are bounded by the session's life and, for a
finished holder, the 90-day keep. A held `options-drift` the core
returns after PreStop likewise costs up to two owner asks the hour it
recurs. The off switch ends a fresh decision's reruns
at once, since `DueNotices` returns nothing; an owed due wake has no
off-switch check in `finishPending` and runs to its 24-hour
`wake-stale` age. Each such unheld refusal also holds one host `acts`
slot from `startAct`'s append to the next pass's drain, every pass, so
12 sessions in standing unheld refusals (hook, resolve or core) keep the host at its 12-act
limit and later dialog, orphan and review acts read `host-limit`
between drains. That lasts for those sessions' lives (90 days for a
finished holder); the off switch ends fresh decisions' slots at once
and an owed wake's within its 24-hour stale age, and the guide says so. A
pre-flight resolve before `startAct` would close it and is left for a
later change. A review
wake's standing refusal has no hold either: it costs one deferral read
and one retask core start per scheduled pass, with no owner ask, since
review wakes never ask the owner. It reruns until the staged record is
cleared, the question closes or the holder reads gone, and the off
switch ends it; the guide carries the same sentence. A `gone` session's uncopied `told` is
not kept, so a wake drained just before the session reads gone can
repeat after a same-id resume; the PRD names that case too. A
holder the removal rule reaps ends its coverage at `holder-gone`. That bounds both model spend and a steered session's
ability to schedule its own later activity.

**Conditions are re-checked when evaluated.** A session can write the
`due` field to koto directly and skip `niwa due check`, so the evaluator
checks each condition against the workspace's repositories again before
reading it, and never reads one outside them. GitHub reads don't follow
redirects.

**Unattended later activity is accepted, with an off switch.** A session
re-activating itself at a time of its choosing is new behavior, even under
its existing authority. The workspace owner accepts it by leaving the
feature on; `due_questions = false` under `[watch]` turns it off for the
workspace.

**Request paths are built from checked parts.** Owner, repository and tag
come from fixed character sets (no `..`, no leading or trailing `/`, no
`//`), each path segment is percent-encoded when the request is built, and
a test asserts the final request path for hostile inputs, so a tag can't
redirect the token-bearing request to another endpoint.

**The store fails closed.** At the start of the due step and of the
observer's due path, the due directory must be owned by the user, mode
0700 and not a symlink; otherwise the step stops with `store-untrusted`
and reads and writes nothing. File names are an injective base32 encoding
of the identity, and a claim whose stored identity doesn't match its name
is treated as untrusted.

**Data exposure is limited to identities.** The due store, the pass status
and the observer record hold session ids, question identities,
repositories, times and reason words; never question text, pull request
titles or bodies. The GitHub token is used as the pass uses it today and
is never written.

**Rate limit.** Many due questions could spend the user's GitHub rate
limit. Each condition is read at most once per pass, the step is capped at
30 seconds, and a pass makes at most 50 GitHub reads for due conditions;
the rest wait for the next pass.

**Residual risk.** koto can't tell niwa from an agent running as the same
user, so any process the user runs could record `came_due`; since no gate
accepts it, the worst case is a waiting run taking another look early. The
due store is only as safe as the agent write-deny list that covers
`~/.niwa/`: a process that can write there could pre-plant a claim and
silently suppress one wake, as it could already forge the observer's own
state, including the fields this design adds there (`in_flight_kind`,
`in_flight_identities`, `in_flight_turn`, `pending_wake_counted`,
`due_kept_since`, `due_keep_origin`, `due_refused_at`,
`due_refused_reason`, `due_last_decision`, `due_last_reason`, a
`due-wake` `PendingWake`): a forged pending wake is
still gated by arming, authority, the `open` re-check and the limits,
its identities pass the identity check before any prompt is built, and
a forged `pending_wake_counted` can at most skip one act's count. A
same-user process that holds `unstick/<sid>.lock` and stays running
makes the pass skip that session, its drop included, so the marker
outlives every keep bound for as long as the process holds the lock;
that needs a process kept alive, which is already unbounded resource
use of its own, and the guide names a held lock as a reason a marker
stays. A session the actor still holds is skipped by the drop loop the
same way: a drained outcome whose state can't be read is put back with
`actor.retain`, and a `told` write that keeps failing keeps `InFlight`,
so either keeps the marker past every keep level for as long as the
fault lasts. That costs what a forged marker costs on main, and the
guide names it too. The staged review record under `<root>/.niwa/watch/`
is a trust input as well: a forged one naming a dispatched session, with
a question planted at that session's anchor, would send its wake down
the review path, which has no arming or authority check. `<root>/.niwa/`
is on the write-deny list, and main already takes the same exposure
through a pushed pull request head. On an unarmed host `DecideDue`
still runs the workspace's `question-owner` command for a session with
notices before it reaches `canAct` and writes `would-act`; that is
bounded by the runner's 30-second budget, and the guide says so. The trust check catches a wrong owner or mode, not a same-user
write. The same holds for a forged `covered/` stamp, which could keep the
observer watching a finished session longer than it should; it grants no
wake. A same-user process that writes the observer's `told` could
suppress a dispatched wake the same way, as it could already forge the
observer's attempt counts. A session that can create koto sessions under
another agent session's anchor could aim a question's wake at that
session; the wake still carries only fixed wording, decision ids and the
session's own anchor, passes the deferral list and the authority check,
and counts against that session's limits. The woken session is then sent
to read its questions at its anchor through koto, where the planted
question's text, written by someone else, is among them. The prompt
adds no text, but the wake does add something: it makes the session read
that text at a time the planting session picks. That reaches a session
started with `--interactive` too: the design wakes such a session for
its own due question once nobody has typed for 30 minutes, and a
planted question gets the same wake, which the premise "the session
chose the due time itself" doesn't cover. The design keeps that reach
on purpose, since telling a planted question from the session's own
needs koto to record who created it, which it doesn't; the guide says
so in its planted-question text and points to the koto store's
write-deny entry and the off switch. A planter can also stop a session
without waking it: the core stops an idle live holder before
PreDeliver's open re-check, so a planted question closed in between
leaves the session stopped, its owed wake dropped `cant-tell`
`wake-stale` on the next pass, and the due path then waits with
`stopped` until a person resumes it. Each such stop keeps its act, so it
counts one of the host's 12 acts an hour but no delivered wake (the
session's 6 a day count only delivered wakes); since the due path then
waits with `stopped`, a planter gets one such stop per person resume.
It needs an armed host and the session's own `observe-due-wake` authority;
a same-user agent able to plant could already stop the session with
`claude stop`, so this adds no reach, and the guide says so with the
same two remedies. A wake can also repeat for a question koto reopens
more than 7 days after it first read it closed (a readdress or the
answering session's removal, both agent-triggerable): the `woken`
record has aged out by then, so the question can be woken once per such
reopening, within the same per-session and host limits; the guide
names it beside the lost-record repeat. For a review session,
which needs no arming and no authority check, any agent that can write
koto sessions under `anchor-<review sid>` (those ids are readable under
`<root>/.niwa/watch/`) can start up to 6 review turns a day that read
its text; a planted question also sets `holds_due` and so keeps a
finished worker's marker, at any authority level (`Keep` doesn't read
`observe-due-wake`, so the drop loop makes no authority read per
marker; a supervised, strict or unbound holder is kept and never
woken, its `leave no-authority` line written once (lines are
change-only), which costs a kept marker, an authority read a pass and
no wake), on an armed host while the runner
keeps listing the job, since the stamp is rewritten on every pass and a
merged or tag condition has no horizon for a holder that is present,
but never past 90 days from its first finished pass under that marker
(`due_keep_origin`). Planting doesn't reset that time, the due wakes a
planted chain of questions causes don't, and a `can't tell` pass
doesn't, so
planted questions can't stretch the keep; only a new dispatch or resume
that plants the marker again after a drop starts a new one. (The 24-hour
drain and copy exception above applies here too, with no new wake.)
After the drop the scheduled pass still reads a holder's merged or tag
condition while the runner lists the holder, with no time limit but
within the 50-read budget per pass and its round-robin, so the cost is
GitHub reads at that rate, never a wake. The guide says this, and also
recommends denying agent writes to koto's session store, since a
planted question on a review session needs neither arming nor the
authority check. During an upgrade, an observer process still
running the old binary rewrites the unstick state from its own struct,
dropping `told`, the `in_flight_*` fields, `due_kept_since` and
`due_keep_origin` (so the next finished pass starts a fresh 90 days),
and writes `host.json`
without `host.lock`; the guide tells an operator to restart the
observer after upgrading niwa, and until then a due wake can be lost or
the host count can miss one act. That bound assumes one observer process
per host at a time; two running at once are outside it, and the guide
says to stop the old one before starting the new. A further gap: the observer's `told` goes with the
unstick state when a marker drops, so a `due-wake` entry the scheduled
pass hasn't yet copied to `woken/` is lost if the marker drops before
the copy. The keep rule holds a marker whose `told` has a `due-wake`
entry newer than its stamp for up to 24 hours, whatever `canAct`, the
off switch or a fact-read error say, which covers a ledger latch or a
disarm on the pass that drains the wake; what's left is a scheduled
pass that doesn't run within that day, or a question the pass doesn't
list open at the session's anchor when it copies.
A session planted again under the same id after that can be woken a
second time for the question. The `question-owner` answer comes from a
workspace command, as in #786; a command that lies can at most suppress
that session's due wake (an empty `open`) or name an identity as open,
which yields one wake with fixed wording, since the observer keeps only
the noticed identities the answer lists. A crash mid-act is decided
toward losing a wake rather than repeating it: a pending wake is
rebuilt only when the ledger and the recorded pre-stop turn both show no
delivery, and an unreadable ledger counts as delivered. A same-user
process can also do the reverse of suppression: deleting `woken/`
records together with the observer's `wakes` and `host.json` lets a
question be woken again with no bound but the limits it just reset,
which is why the guide names both `~/.niwa/observer/` and the due store
as paths to deny agent writes to. "Nothing read reaches a prompt" holds
for the woken session; identities, which carry an agent-chosen koto
session name in a closed character set, do appear in decision lines,
`watch-status.json` items and `niwa observe log`, so an agent reading
those reads names another agent chose. A wake is
a one-bit signal about a workspace repository's state, which the
session's own clone can already read. And a lost wake is not retried: a
lost review wake stays counted in the pass status on every pass until its
question closes, and a lost dispatched wake stays on the observer's
record as `outcome-lost`, so either is visible without a coordinator.

## Consequences

### Positive

- One evaluator and one wake path per kind of session; the "never twice"
  rule rests on one record per kind written before delivery.
- The observer gains a reason to act, not a second act: one request
  type, one per-question record, one decision line shape and one set of
  limits across dialogs, stops, orphan returns and due wakes.
- No new process, timer or credential; the pass's token and the existing
  observer do the work.
- A due condition is visible where the question is, in koto's listing.

### Negative

- `told` is capped at #786's 64 identities and `due-wake` entries are
  pruned only with the unstick state, so a long-lived session woken for
  64 questions is refused `told-full` from then on; its questions still
  show as due in its own reads, but the observer no longer wakes it.
- The observer stays alive while a finished dispatched session the
  runner still lists holds a question not yet due, on an armed host only,
  which can be days on some hosts; a merged or tag condition has no
  horizon, but the keep lasts only while the runner lists the job and at
  most 90 days from the first finished pass, which no due wake resets,
  after which the marker drops and the
  question is woken only if a later dispatch or resume plants a marker
  again; a finished holder that
  nothing in niwa#777 keeps can have its unit removed within days, after
  which the question is named `holder-gone`. A gone session doesn't hold the
  observer, and the pass stops reading it 90 days after the question was
  raised.
- A wake can be late by up to one scheduled interval, plus one observer
  interval for a dispatched session.
- A crash between claim and delivery loses that wake; it shows in the
  record and is not retried.
- The feature spans three repositories and builds on two observer
  designs still in flight (niwa#786, niwa#740). Review-session wakes ship
  once the koto, niwa and shirabe pieces land; dispatched-session wakes
  wait on #786 and #740 as well.
- Due wakes and the observer's other acts share one set of limits, so a
  session that spent its 6 daily wakes on dialogs waits a day for a due
  wake, and the reverse.
- A dispatched due wake needs the workspace's `question-owner` command
  configured; without it the observer leaves the notice with
  `question-owner-unconfigured` and wakes nothing.
- A finished worker that niwa#777's removal rule reaps before its
  condition comes due is never woken; its question is named
  `holder-gone` and stays open with its recipient.
- A session niwa#740 brings back under a new id keeps its questions at
  the old id's anchor; the due step names them `holder-gone` and doesn't
  wake the resumed session.
- Holders on another machine aren't covered: the due store is per host.
- A dispatched session that goes away and loses its marker before any
  scheduled pass has stamped it is never covered: no `covered/` stamp
  exists to keep the pass reading it, so its questions are never named
  `holder-gone`. The window is one scheduled interval after the question
  is raised.

### Mitigations

- The 24-hour bound and the post-finish stamp rule limit how long a
  marker is kept with no stamp; a follow-up can let the observer exit and
  be restarted by the pass.
- A lost wake leaves the question open with its recipient, so a
  coordinator's normal sweep still finds it.
- Each repository's change is its own issue, ordered so niwa's due step
  works for review sessions before the observer change lands.
