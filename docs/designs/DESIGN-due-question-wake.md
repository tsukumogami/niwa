---
schema: design/v1
status: Draft
problem: |
  koto's question record has nowhere to keep a due condition, and niwa's two
  unattended passes have no step that asks whether a question a session
  holds has come due. The scheduled `niwa watch --once` pass can resume only
  a review session whose pull request got a new head, and the session
  observer acts only on a session stuck on a dialog. A due condition needs a
  home on the question, an evaluator inside a pass that already runs, and a
  wake that reuses each kind of session's existing path exactly once.
upstream: docs/prds/PRD-due-question-wake.md
---

# DESIGN: Due-question wake

## Status

Draft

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
- `koto decisions open --format v1` prints subject fields, so a new field
  shows with no listing change of its own.

#### Chosen: An optional `due` subject field in a closed grammar

koto's escalate subject gains one optional field, `due`, holding one
string in one of three forms: `time:<YYYY-MM-DDTHH:MMZ>`,
`merged:<owner>/<repo>#<number>`, or `tag:<owner>/<repo>@<tag>`. koto
parses it when the decision is recorded and refuses an unknown kind or a
malformed value. One field holds one value, so a second condition is
refused by construction. `shirabe question raise --due <condition>`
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
  once koto shows its question closed.

`<qid>` is the validated, encoded question identity; anything outside the
character set is refused and never becomes a path.

The observer finds the store through `WorkspaceKey(marker.workspace_root)`
and trusts from a notice only the question identity, and only when the
directory name, the file's `session_id` and the marker agree. It keeps a
finished session's marker while a `held/` stamp written after the finish
says the session holds a due question, keeps it for up to 24 hours while
no such stamp exists yet, and drops it as today when a later stamp says
nothing is held, when no schedule is installed for the workspace, or when
the pass recorded the due step as skipped.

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
next pass, and the status records `timeout` or `koto-error`.

The sessions it covers are the review sessions in the staged records
`<root>/.niwa/watch/<handle>.json` and the dispatched sessions whose
watched markers name this workspace: one koto listing per session. A time
condition is read against the pass's clock, which tests can replace. A
merged condition is read through a new `GetPullState` that keeps `merged`
and `state` (`GetPullHead` drops `merged_at` today). A tag condition is
read with `GET /repos/{owner}/{repo}/git/ref/tags/{tag}`, where a 404
counts as "not met" only when a read of that repository succeeded on the
same pass, and as unreadable otherwise. Results are cached per condition
for the pass.

A review wake runs `continueReview`'s two checks unchanged (the review
settings re-applied with a matching digest, the sandbox setting kept) and
uses a due variant of the continuation prompt: fixed wording plus the
question identities. When the same pass would continue the session for a
new head, the two become one resume whose prompt carries both. Deferral
for a review session uses the observer's fact sources and reason words.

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
points treat a question with a `came_due` event like an answered one for
continuing: they print `due=<identity>`, continue the run, and the
continuation's first state accepts the event in place of an answer and
marks the run's context `question_state: due`. The question stays open,
and no answer is recorded.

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
resumes the session through the continuation path, folding the wake into
a new-head continuation if one is due on the same pass. For a dispatched
session it leaves a notice in the workspace's due store and stamps that
the session holds a due question, which keeps the observer watching it.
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
  `--continue-waiting` carry-on in `scope-open.sh` and `work-on-open.sh`,
  and `decide-first-gate.sh` accepting a `came_due` event.
- **`internal/due` (niwa, new).** Condition grammar (shared with
  `niwa due check`), the evaluator over a clock and a GitHub reader
  interface, the koto listing and `came_due` calls, and the due store
  (notices, held stamps, wake claims) with strict reads and atomic writes.
- **`niwa due check` (niwa, new command).** Validates one condition
  against the grammar and the workspace's configured repositories; exit 0,
  or 1 with a reason word.
- **Scheduled pass (`internal/cli/watch_scheduled.go`, `watch.go`).**
  Adds koto to `scheduledBinaries`, calls the due step after staging and
  continuation, applies the deferral list to review sessions, and writes
  the due block of `watch-status.json`.
- **Review continuation (`internal/cli/watch_continue.go`).** A due prompt
  variant and the merge with a new-head continuation; claims and confirms
  the wake record around delivery.
- **GitHub client (`internal/github/pulls.go`).** `GetPullState` and a tag
  ref read.
- **Observer (`internal/observe`, `internal/cli/observe_unstick.go`; the
  session-watch lane's code).** The notice reader, the due path beside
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
type Question struct { Identity string; Session string; Condition Condition }
type Reader interface {                              // GitHub, faked in tests
    PullState(ctx context.Context, owner, repo string, n int) (merged bool, closed bool, err error)
    TagExists(ctx context.Context, owner, repo, tag string) (bool, error)
}
type Store struct { Dir string }                     // ~/.niwa/w-<key>/due
func (s Store) LeaveNotice(sid, qid string) error
func (s Store) StampHeld(sid string, holds bool, at time.Time) error
func (s Store) Claim(qid string, rec WakeRecord) (bool, error) // O_EXCL
func (s Store) Confirm(qid string, at time.Time) error
```

Condition strings: `time:2026-12-19T09:00Z`, `merged:owner/repo#123`,
`tag:owner/repo@v1.2.0`. Exit and reason words of `niwa due check`:
`unknown-kind`, `malformed`, `outside-workspace`. Status reason words for
the due step: `timeout`, `koto-error`, `koto-absent`, `koto-too-old`,
`unreadable`, `cant-be-met`, `holder-gone`, and the observer's deferral
words.

### Data Flow

1. A session runs `shirabe question raise --due merged:o/r#12`. shirabe
   runs `niwa due check`, then records the escalate decision with the
   `due` subject field; koto parses it again.
2. A scheduled pass ends its staging work and starts the due step with a
   30-second deadline. For each covered session it runs
   `koto decisions open --at anchor-<sid> --format v1` and keeps the
   questions with a `due` field.
3. For each, it skips a question with a `woken/` record, reads the
   condition, and records unreadable, can't-be-met or not-due results in
   the pass status.
4. For each question found due it records `came_due` in koto, then:
   for a review session, applies the deferral list, claims `woken/<qid>`,
   runs the continuation checks, delivers one resume naming every due
   question (and the new head, if any), and confirms the record; for a
   dispatched session, writes `notices/<sid>/<qid>.json` and stamps
   `held/<sid>.json`.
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
- `due` optional field on the escalate subject, grammar and refusals.
- `came_due` lifecycle kind; both shown by `koto decisions open` and
  `koto decisions history`.

### Phase 2: Condition grammar and `niwa due check`

Deliverables:
- `internal/due` grammar and workspace check, with tests.
- `niwa due check` command and its functional scenario.

### Phase 3: shirabe raise flag (shirabe repository)

Depends on Phases 1 and 2.

Deliverables:
- `shirabe question raise --due`, calling `niwa due check`.

### Phase 4: Evaluator, due store and the scheduled pass's due step

Depends on Phase 1.

Deliverables:
- `internal/due` evaluator, reader interface, store.
- `GetPullState` and the tag read in `internal/github`.
- Due step in the scheduled pass, koto on `scheduledBinaries`, `came_due`
  recording, notices and held stamps, status counts.

### Phase 5: Review session wake

Depends on Phase 4.

Deliverables:
- Due prompt variant and new-head merge in `watch_continue.go`; claim and
  confirm around delivery; deferral list for review sessions.

### Phase 6: Observer due path (session-watch lane)

Depends on Phase 4. Proposed to the session-watch lane, which owns the
observer's wake path.

Deliverables:
- Notice reader, due path beside `Decide`, koto re-check, claim in
  `PreDeliver`, fixed due prompt, record line, keep-watching rule.

### Phase 7: shirabe carry-on (shirabe repository)

Depends on Phase 1.

Deliverables:
- `--continue-waiting` carry-on on `came_due` in `scope-open.sh` and
  `work-on-open.sh`; `decide-first-gate.sh` accepting the event.

### Phase 8: Guide and end-to-end scenarios

Depends on Phases 5 and 6.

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

**The `came_due` event is a signal, not an input to waking.** niwa wakes
only on its own evaluation of the condition, never because a `came_due`
event exists, and the event records no answer.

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
user, so any process the user runs could record `came_due` on a question;
the worst case is a waiting shirabe run carrying on early, with no answer
recorded. And the due store is only as safe as the agent write-deny list
that covers `~/.niwa/`; a session that can write there can already forge
the observer's own state.

## Consequences

### Positive

- One evaluator and one wake path per kind of session; the "never twice"
  rule rests on one atomic file create both passes check.
- No new process, timer or credential; the pass's token and the existing
  observer do the work.
- A due condition is visible where the question is, in koto's listing.

### Negative

- The observer stays alive while a finished dispatched session holds a
  question not yet due, which can be days on some hosts.
- A wake can be late by up to one scheduled interval, plus one observer
  interval for a dispatched session.
- A crash between claim and delivery loses that wake; it shows in the
  record and is not retried.
- The feature spans three repositories and another lane's code, so it
  lands only when all of them do.
- Holders on another machine aren't covered: the due store is per host.

### Mitigations

- The 24-hour cap and the post-finish stamp rule bound how long a marker
  is kept with no stamp; a follow-up can let the observer exit and be
  restarted by the pass.
- A lost wake leaves the question open with its recipient, so a
  coordinator's normal sweep still finds it.
- Each repository's change is its own issue, ordered so niwa's due step
  works for review sessions before the observer change lands.
