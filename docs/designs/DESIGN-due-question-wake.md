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
  store that the observer reads and acts on through its own wake path. One
  create-only wake record per question, checked by both passes, makes
  "never twice" hold; caps, a horizon and an off switch bound self-wakes.
rationale: |
  It keeps one evaluator and one wake path per kind of session, adds no
  process, timer or credential, and stores the condition where the
  question lives. A single store of exclusive-create claims is the only
  layout that settles once-per-question for both passes across crashes and
  `niwa resume`. Keeping the condition grammar closed and the prompt fixed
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
plus question identities, with no text from any record. A wake waits, and
is not recorded, when the session is in a state the observer already
leaves alone (a person active within 30 minutes, a dialog, a running turn
or background task, a hold record, the daemon down, or the observer not
allowed to act on this host). Finally, a `/scope` or `/work-on` run that
ended waiting on a question has to carry on when the question comes due,
not only when it is answered, which is a change to shirabe's entry points
rather than to niwa.

## Decision Drivers

- **One wake path per kind of session.** Review sessions wake from the
  scheduled pass; dispatched sessions wake only through the observer.
  Nothing may create a second path (PRD R9, R10).
- **At most one wake per question, ever.** The record is written before
  delivery and checked by both passes (R11).
- **No new process, no new credential.** The due step rides the scheduled
  pass and its existing GitHub token; between passes only the observer
  runs (R6, R19).
- **niwa reads koto only through koto commands**, never its store, and
  degrades to a no-op when koto is absent or too old (R5, R22).
- **Untrusted text never reaches a prompt or a command.** Conditions come
  from a closed grammar; the prompt carries only fixed text and identities
  (R3, R13).
- **Bounded cost.** The due step spends at most 30 seconds of a pass and
  never changes the pass's review-staging outcome (R21).
- **Reuse what exists.** The pass lock, the continuation checks, the
  observer's deferral reasons and wake path, `niwa watch status` and the
  observer record are all already there; the design adds to them rather
  than beside them.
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

- A review session's koto sessions record their origin under the same
  `anchor-<agent session id>` that dispatched sessions use, or the review
  launch can set it the way dispatch does.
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
record must be per question, survive marker removal and `niwa resume`, be
written before delivery, and be checked by both passes.

Key assumptions:

- A question identity `<koto session>/<decision id>` fits a closed
  character set and can be encoded into a file name and back; if not,
  files are keyed by a hash with the identity inside.
- The observer can make one koto read per session that has a notice; when
  the read fails, the notice waits.
- Keeping the existing observer alive longer, while a finished session
  holds a question not yet due, is acceptable: no new process exists, the
  existing one lives longer.
- A file under `~/.niwa/w-<key>/` that the observer reads through the
  marker's own workspace root is as trustworthy as the marker: both are
  0700, owned by the user, and on the list of places agents can't write.

#### Chosen: One per-workspace due store with create-only wake claims, and marker retention while held

All due state lives in `~/.niwa/w-<key>/due/`, with atomic 0600 writes and
strict reads that refuse symlinks, other owners, group or world bits and
oversized files:

- `notices/<sid>/<qid>.json` holds `{schema, session_id, question,
  left_at}`, one file per due question of a dispatched session, written
  only by the scheduled pass under its pass lock. It carries no workspace
  root, no path and no text from any record.
- `held/<sid>.json` holds `{schema, session_id, checked_at, holds_due}`,
  written by the scheduled pass on every pass for every dispatched session
  it evaluates, saying whether the session holds any open question with a
  due condition.
- `woken/<qid>.json` holds `{schema, question, session_id, kind, by,
  started_at, confirmed_at}`, the wake record for both kinds of session.
  It is created with an exclusive create as a claim, and its existence
  means "never wake this question again" to both passes. `confirmed_at`
  is set after delivery; a record with no `confirmed_at` is a lost wake,
  shown and never retried. A claim is removed only when the wake is
  refused before anything was sent. The scheduled pass prunes a record
  only on a positive answer from koto that its question is closed; a koto
  error, an empty listing or a missing anchor prunes nothing.
- `wakes/<sid>.json` holds `{schema, session_id, wakes}`, the session's
  wake ledger: a list of times, one per wake (one resume, however many
  questions it names), appended before delivery together with that wake's
  claims and removed again by the same release when the wake is refused
  before anything was sent. Entries older than 24 hours are pruned; nothing
  else removes one.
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

`<sid>` is always a session id that passed `workspace.ValidSessionID`
before it becomes part of a path; anything else is skipped.

`<qid>` is the validated question identity encoded with lowercase
unpadded base32, which is injective, so two identities never share a file;
anything outside the character set is refused and never becomes a path,
and a claim's stored `question` must equal the identity its name decodes
to or the file is treated as untrusted.

The observer finds the store through `WorkspaceKey(marker.workspace_root)`
and trusts from a notice only the question identity, and only when the
directory name, the file's `session_id` and the marker agree. It keeps a
finished session's marker while a `held/` stamp written after the finish
says the session holds a question with a due condition, keeps it for up
to 24 hours while
no such stamp exists yet, and drops it as today when a later stamp says
nothing is held, when no schedule is installed for the workspace, or when
the pass recorded the due step as skipped.

The scheduled pass doesn't depend on that marker to find a dispatched
holder. It covers every dispatched session that has a watched marker
naming this workspace and every session whose `held/` stamp says it holds
a question with a due condition. Two terms stay distinct here and
throughout: a question with a due condition (raised with one, whether or
not it has come due) and a question that has come due (its condition
read as met). The stamp tracks the first: `holds_due` is true while the
session holds any open question with a due condition that still counts,
so a finished session waiting on a condition months away keeps its
marker. A question counts when it is open, has a due condition, has no
`woken/` record (its wake already happened, for a live or a gone holder
alike), and, for a gone holder only, has no `reported/` record with
reason `holder-gone`. A `cant-be-met` record doesn't stop a question
counting. The pass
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
"no longer lists" means a positive reading only: the jobs directory read
succeeded and holds no entry for the session (`jobEntryGone`'s rule, not
`sessionLive`'s, which also returns false when it can't read). An
unresolved home directory, a missing or unreadable jobs directory, or an
unreadable entry is not holder-gone: the session's wake is deferred with
`activity-unreadable`, and no `reported/`, `held/` or notice state
changes on that pass.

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

### Decision 3: Evaluating conditions and waking review sessions on the scheduled pass

Resolved inline.

The scheduled pass already stages reviews, continues them on a new head,
holds a GitHub token and serializes per workspace under a pass lock. The
due step has to fit inside it without changing the staging outcome, spend
at most 30 seconds, read each condition with what the pass already has,
and apply the same deferral reasons the observer uses.

Key assumptions:

- The observer's fact sources (the runner's session listing, `state.json`,
  the transcript tail, the hold record) can be read from the scheduled
  pass without the observer running; they are reads with no resident
  state.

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
watched markers name this workspace, and the sessions with a `held/`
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
uses a due variant of the continuation prompt: fixed wording plus the
question identities. Deferral for a review session uses the observer's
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
  copy-started or unconfirmed keeps its claim and ledger entry and is
  counted `lost`, the same as any wake whose delivery can't be confirmed.
- The R14 list is checked first, through the shared deferral function,
  before any claim or ledger entry is written. The core's own checks then
  run unchanged (`preStop`'s record re-read, liveness and detached-idle
  read, the saved-options check, and `preWake`'s settings gate). Any
  refusal from them is a wake refused before anything was sent: the
  claims and the ledger entry are released, and the status item names the
  question with outcome `refused` and the core's reason, so a later pass
  can try again.

A review session whose staged record names an instance that no longer
exists, or whose job entry the runner no longer lists, is the review
holder-gone case. It needs a positive reading, as for a dispatched
holder: the instance directory is confirmed absent, or the jobs listing
read succeeded with no entry (`jobEntryGone`); a read that fails defers
with `activity-unreadable` and changes no state.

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

## Decision Outcome

The four decisions fit together as one pipeline with one evaluator and one
wake path per kind of session. A session raises a question with
`shirabe question raise --due <condition>`; niwa vets the condition
against the workspace and koto stores it on the question as the `due`
field. Every scheduled pass then runs a due step after its review work:
for each staged review session and each dispatched session watched in
this workspace it lists the open questions at the session's anchor, reads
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
The observer's next pass reads the notice, checks the R14 deferral list,
confirms through koto that the question is still open and held, claims
the wake record and wakes the session once through the retask core. A
shirabe run waiting on the question sees the `came_due` event when it is
re-invoked and carries on. The one wake record per question, created with
an exclusive create before delivery, is what makes "never twice" hold
across both passes, crashes and `niwa resume`.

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
  (notices, held stamps, wake claims) with strict reads and atomic writes.
- **`niwa due check` (niwa, new command).** Validates one condition
  against the grammar (`Parse`), the 90-day horizon against the current
  clock (`CheckHorizon`) and the workspace's configured repositories
  (`CheckWorkspace`). It finds the workspace from its working directory,
  as other niwa commands do. Exit 0 with nothing on stdout or stderr for
  a valid condition; exit 1 with one reason word (`malformed`,
  `unknown-kind`, `outside-workspace`) as the only line on stderr; any
  other exit or output means niwa is unusable and the raise is refused.
- **Scheduled pass (`internal/cli/watch_scheduled.go`, `watch.go`).**
  Adds koto to `scheduledBinaries` as an optional entry (a koto missing
  from the filtered PATH is the `koto-absent` case, never a failed pass),
  calls the due step after staging and
  continuation (only in `runScheduledWatchOnce`, under the pass lock; a
  hand-run `niwa watch --once` without `--scheduled` takes the lock but
  carries no GitHub token and runs no due step), applies the deferral list to review sessions, and writes
  the due block of `watch-status.json`.
- **Review continuation (`internal/cli/watch_continue.go`).** A due prompt
  variant; claims, the ledger entry and the confirm around delivery.
- **GitHub client (`internal/github/pulls.go`).** `PullState`,
  `RepoReadable` and `TagRef`, the three calls the `Reader` interface
  names.
- **Observer (`internal/observe`, `internal/cli/observe_unstick.go`;
  built as separate work on the observer's wake path).** The notice reader, the due path beside
  `Decide`, the koto re-check, the claim in `PreDeliver`, a fixed due
  prompt for the retask core, a record line per due wake, and the
  keep-watching rule in the drop of finished markers.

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
// Evaluate owns the tag rule: TagRef found=false is "not-met" only when
// RepoReadable succeeded for that repository on this pass, else "unreadable".
// A merged condition whose pull request is closed and not merged is "cant-be-met".
type Evaluator struct {
    Clock  func() time.Time
    GitHub Reader
    Repos  []string // workspace's configured repositories; a condition naming another is never read and comes back Unreadable with reason "outside-workspace"
    Budget int      // 50 reads
}
func (e *Evaluator) Evaluate(ctx context.Context, c Condition) (Result, string /*reason word*/)
type Koto interface {                                // koto CLI, faked in tests
    Probe(ctx context.Context) error                 // koto-absent / koto-too-old
    OpenQuestions(ctx context.Context, sessionID string) ([]Question, error)
    QuestionOpen(ctx context.Context, identity, sessionID string) (bool, error)
    CameDue(ctx context.Context, identity string) (recorded bool, err error) // no-op if already recorded
}
type Store struct { Dir string }                     // ~/.niwa/w-<key>/due
func (s Store) LeaveNotice(sid, qid string) error
func (s Store) StampHeld(sid string, holds bool, at time.Time) error
func (s Store) Claim(qid string, rec WakeRecord) (bool, error) // O_EXCL|O_NOFOLLOW
func (s Store) Confirm(qid string, at time.Time) error
func (s Store) Release(qid string) error            // refused before send
func (s Store) Prune(qid string) error              // question closed
func (s Store) Notices(sid string) ([]string, error) // strict read, validated qids
func (s Store) RemoveNotice(sid, qid string) error   // ENOENT is success
func (s Store) Woken(qid string) (bool, error)
func (s Store) HeldSessions() ([]string, error)      // sessions whose stamp says holds_due
func (s Store) AppendWake(sid string, at time.Time) error   // one entry per wake
func (s Store) RemoveWake(sid string, at time.Time) error   // the wake was refused before send
func (s Store) WakesSince(sid string, since time.Time) (int, error)
func (s Store) Reported(qid string) (reason string, ok bool, err error)
func (s Store) MarkReported(qid, reason string, at time.Time) error
func (s Store) ClearReported(qid string) error      // ENOENT is success
func (s Store) Cursor() (string, error)
func (s Store) SetCursor(after string) error
```

The files and fields both passes read are a contract between this feature
and the observer's due path, so they are fixed here:

| File or field | Fields and allowed values |
|---------------|---------------------------|
| `notices/<sid>/<qid>.json` | `schema: "niwa.due.notice/v1"`, `session_id`, `question`, `left_at` (RFC 3339 UTC) |
| `held/<sid>.json` | `schema: "niwa.due.held/v1"`, `session_id`, `checked_at`, `holds_due` (bool) |
| `woken/<qid>.json` | `schema: "niwa.due.woken/v1"`, `question`, `session_id`, `kind` (`review` or `dispatched`), `by` (`watch` or `observe`), `started_at`, `confirmed_at` (absent until delivered) |
| `wakes/<sid>.json` | `schema: "niwa.due.wakes/v1"`, `session_id`, `wakes` (list of RFC 3339 UTC times) |
| `reported/<qid>.json` | `schema: "niwa.due.reported/v1"`, `question`, `reason` (`cant-be-met` or `holder-gone`), `reported_at` |
| `cursor.json` | `schema: "niwa.due.cursor/v1"`, `after` (a session id, checked with `workspace.ValidSessionID` when read and used only as a comparison key, never in a path) |
| `watch-status.json`, `due` object | `ended` (`complete`, `timeout`, `koto-error`, `koto-absent`, `koto-too-old`, `store-untrusted` or `disabled`); counts `due`, `woken`, `notices_left`, `unreadable`, `cant_be_met`, `holder_gone`, `lost`, `over_cap`; `deferred` (an object from reason word to count); `items` (a list of `{question, outcome, reason}` naming each question the pass reported; `outcome` is one of `woken`, `notice-left`, `deferred`, `refused`, `waiting`, `unreadable`, `cant-be-met`, `holder-gone`, `lost` or `over-cap`) |
| observer record, due wake | one decision line with `action: "due-wake"`, `session_id`, `questions` (identities), `outcome` (`delivered`, `deferred`, `refused` or `closed`), and `reason` (the deferral reason word for `deferred`, the failed check for `refused`, absent otherwise) |

`cant_be_met` and `holder_gone` count questions newly reported on that
pass, the ones that got a `reported/` record; a question already reported
isn't counted again. `lost` counts standing claims with no `confirmed_at`
whose question is still open, on every pass. `notices_left` counts notices
written on that pass. `unreadable` carries its cause in the item's
`reason`: `unreachable`, `rate-limited` or `not-visible` for a failed read,
`outside-workspace` or `over-horizon` for a condition never read. A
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

Question identities are koto session names (koto's own name character
set: letters, digits, `.`, `_`, `-`) followed by `/` and a decimal decision
id, at most 200 characters in all. niwa's parser of
`koto decisions open --format v1` output keeps only each question's
identity, its `due` field and its raise time (the timestamp koto records
with the decision, printed in the listing as Phase 1 requires) and
ignores everything else. The raise time is the ordering key for the
10-per-session cap and for `budget`; ties break by identity. Decision ids
aren't used for ordering, since they aren't comparable across the koto
sessions under one anchor. The koto adapter
refuses an identity or session id that starts with `-` and passes every
positional value after `--`, with a hostile-input test like the one on
request paths. koto is resolved
from the scheduled pass's filtered PATH, and the observer's, the same way
the dispatcher helpers resolve it.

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
the point where none counts, and a session is woken for due questions at most
3 times in any 24 hours; a further wake waits with the deferral reason
`daily-cap`. The count comes from the per-session ledger
`due/wakes/<sid>.json`: one entry per wake, however many questions it
names, appended before delivery with that wake's claims, removed only when
the same wake is released because it was refused before anything was
sent, and otherwise pruned only by age (older than 24 hours), never by a
question closing, so raising and closing questions can't reset it.

A workspace can turn the feature off with `due_questions = false` under
`[watch]` in its configuration; the due step then records `disabled` and
does nothing, and the observer's due path reads no notices for that
workspace. The 50-read GitHub budget is spent round-robin across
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
`over-cap`, `daily-cap`, `outside-workspace`, `over-horizon`, `disabled`,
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
   checks runner liveness (a session the runner no longer lists is
   holder-gone, step 5) and writes `held/<sid>.json` with `holds_due`
   true when any question still counts (Decision 2: open, with a due
   condition, no `woken/` record, and for a gone holder no `holder-gone`
   record) and false otherwise, whether or not anything has come due.
3. For each, it skips a question with a `woken/` record, reads the
   condition, and records unreadable, can't-be-met or not-due results in
   the pass status (a can't-be-met result only when the question has no
   `reported/` record yet, and it then writes one).
4. For each question found due it records `came_due` in koto, then:
   for a review session, applies the deferral list, claims `woken/<qid>`,
   runs the continuation checks, delivers one resume naming every due
   question, and confirms the record (a session the staging loop
   continued on this pass has a turn running and is deferred); for a
   dispatched session, writes `notices/<sid>/<qid>.json` (create-only:
   an existing notice is left as it is and not counted again).
5. It removes notices for questions that closed or whose holder is gone,
   prunes wake records of closed questions, and writes the counts to
   `watch-status.json`.
6. The observer's next pass reads the notices for each watched session,
   applies the deferral list, re-checks through koto, claims, wakes once
   through the retask core with the fixed due prompt, confirms, removes
   the notices and writes its record line.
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
- The review launch sets the koto origin of a staged review session to
  `anchor-<session id>`, the way dispatch does, if it doesn't already, so
  questions a review session raises are listed at its anchor.

### Phase 2b: Deferral facts shared with the observer

The scheduled pass has to apply the observer's deferral list to review
sessions, so the fact gathering moves where both can call it, and a due
wake gets its own closed set of reason words.

Deliverables:
- A pure function in `internal/observe`,
  `DueDeferral(in DueDeferralInput) (DecisionReason, bool)`, over facts
  the caller supplies (session kind, person activity, dialog, running
  turn, hold record, daemon state, armed state, and which of them were
  unreadable), returning the first word of the closed set below that
  applies, or false when none does. This follows the existing seam:
  `Decide` is a pure function over facts `internal/cli` gathers. One
  helper in `internal/cli` gathers those facts for a session id and is
  called by both the scheduled pass and the observer. `SessionKind`
  (`dispatched` or `review`) is a new type. The function reads no due
  store: the caller applies `daily-cap` last, from `Store.WakesSince`,
  so `internal/observe` doesn't import `internal/due`. The observer's `Decide` keeps its own table and its
  behavior; the two share the fact readers, not the table.

The closed deferral set for a due wake, in the order it is checked. These
are the only reasons a due wake is deferred; every word lands in the
status `deferred` map and in the observer record's `reason` field.

| R14 condition | Word | New in `internal/observe` |
|---------------|------|---------------------------|
| a fact below can't be read | the existing `*-unreadable` word for that fact | no |
| a person typed within 30 minutes | `person-active` | no |
| a permission prompt or question dialog is open | `waiting-on-person` | yes |
| a turn or background task is running, or the staging loop continued the session this pass | `running-turn` | yes |
| a hold-for-person record exists | `held` | no |
| the runner's daemon isn't running | `daemon-down` | yes |
| dispatched only: the observer isn't armed on this host | `not-armed` | yes |
| 3 due wakes in the last 24 hours (applied by the caller from the ledger) | `daily-cap` | yes |

`Decide`'s other rows (`interactive`, `attempts-used`, `daily-limit`,
`host-limit`, `too-soon`, `nobody-there`) are not due-wake deferrals: a
session started with `--interactive` is still woken for a question it
asked to be woken for, and the observer's 6-per-day stuck-session limit
and the due cap of 3 are counted separately.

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
- Due step in the scheduled pass, koto on `scheduledBinaries`, `came_due`
  recording, notices and held stamps, status counts.

### Phase 5: Review session wake

Depends on Phases 2b and 4.

Deliverables:
- Due prompt variant in `watch_continue.go`; claim, ledger entry and
  confirm around delivery; deferral list for review sessions, under which
  a session continued for a new head on the same pass waits for the next.

### Phase 6: Observer due path (separate observer work)

Depends on Phases 2b and 4. Built by the work that owns the observer's wake
path, not by this feature's plan; it reads the store and record formats
below as a fixed contract. Until it lands, a due question held by a
dispatched session leaves a notice and no wake, which is why the PRD
limits its dispatched-session criterion to that case.

Deliverables:
- Notice reader, due path beside `Decide`, koto re-check, claim and ledger
  entry in `PreDeliver`, fixed due prompt, record line, keep-watching rule.

### Phase 7: shirabe carry-on (shirabe repository)

Depends on Phase 1.

Deliverables:
- `--continue-waiting` carry-on on `came_due` in `scope-open.sh` and
  `work-on-open.sh`, continuing to re-examine the question without
  passing any answer gate.

### Phase 8: Guide and end-to-end scenarios

Depends on Phase 5 for the guide and the review-session scenarios, which
ship first. The dispatched-session scenarios (PRD AC2, AC12's dispatched
half, AC19's observer record, AC23) wait on Phase 6, the separate
observer work, and are added when it lands.

Deliverables:
- `docs/guides/due-questions.md`; `@critical` functional scenarios for the
  review wake and the not-due and closed-early cases.

## Security Considerations

**Condition text is untrusted input.** A session writes the condition, and
a session can be steered by what it read. The condition is never run and
never fetched as a URL: it is parsed against a closed grammar by
`niwa due check` at raise time and again by koto when recorded, and the
only network use is two fixed GitHub GET endpoints (a pull request's state
and a tag ref). The repository has to be one of the workspace's configured
repositories, checked at raise time and again when the condition is
evaluated, so a condition can't be used to probe what else the user's
token reaches.

**Nothing read reaches a prompt.** A wake prompt, for a review session or
a dispatched one, is fixed wording plus question identities. Identities
are validated against a closed character set before they are used,
whether in a prompt or as a file name, and are encoded before becoming a
path, so an identity can't traverse out of the due store.

**The due store is a trust boundary.** Notices, held stamps and wake
records live under `~/.niwa/w-<key>/due/`: 0700, owned by the user, written
atomically at 0600, and read strictly (no symlinks, no other owner, no
group or world bits, a size cap). That directory is already on the list of
places an agent can't write. The observer finds the store through the
watched marker's own workspace root, never through anything in a notice,
and trusts from a notice only a validated question identity that agrees
with the directory name and the marker. Before waking it confirms through
koto that the question is still open and held by that session. The worst a
forged notice can do is one early wake, with a fixed prompt, for a question
koto confirms open and held.

**A wake grants nothing new.** The woken session runs under the authority
it already had. A review wake passes the continuation's checks (the review
settings re-applied with a matching digest, the sandbox setting kept). An
observer wake needs the armed host and the observer's unstick authority,
as any observer wake does today.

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
session, and a
session is woken for due questions at most 3 times in 24 hours, counted
from a per-session ledger pruned only by age, so raising and closing
questions can't reset the count. A time condition can be at most 90 days
ahead, so a far-off condition can't keep a finished session watched
indefinitely. That bounds both model spend and a steered session's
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
state; the trust check catches a wrong owner or mode, not a same-user
write. The same holds for a forged `held/` stamp, which could keep the
observer watching a finished session longer than it should; it grants no
wake. A session that can create koto sessions under another agent
session's anchor could aim a question's wake at that session; the wake
still carries only fixed wording and identities, passes the deferral list,
and counts against that session's daily cap. A wake is a one-bit signal about a workspace repository's state,
which the session's own clone can already read. And a lost wake is not
retried: the pass status keeps counting it on every pass until its
question closes, so it stays visible without a coordinator.

## Consequences

### Positive

- One evaluator and one wake path per kind of session; the "never twice"
  rule rests on one atomic file create both passes check.
- No new process, timer or credential; the pass's token and the existing
  observer do the work.
- A due condition is visible where the question is, in koto's listing.

### Negative

- The observer stays alive while a finished dispatched session the
  runner still lists holds a question not yet due, which can be days on
  some hosts; a merged or tag condition has no horizon, so this lasts as
  long as the question stays open. A gone session doesn't hold the
  observer, and the pass stops reading it 90 days after the question was
  raised.
- A wake can be late by up to one scheduled interval, plus one observer
  interval for a dispatched session.
- A crash between claim and delivery loses that wake; it shows in the
  record and is not retried.
- The feature spans three repositories and the observer's own wake-path
  work. Review-session wakes ship once the koto, niwa and shirabe pieces
  land; dispatched-session wakes wait on the observer work as well.
- Holders on another machine aren't covered: the due store is per host.
- A dispatched session that goes away and loses its marker before any
  scheduled pass has stamped it is never covered: no `held/` stamp
  exists to keep the pass reading it, so its questions are never named
  `holder-gone`. The window is one scheduled interval after the question
  is raised.

### Mitigations

- The 24-hour cap and the post-finish stamp rule bound how long a marker
  is kept with no stamp; a follow-up can let the observer exit and be
  restarted by the pass.
- A lost wake leaves the question open with its recipient, so a
  coordinator's normal sweep still finds it.
- Each repository's change is its own issue, ordered so niwa's due step
  works for review sessions before the observer change lands.
