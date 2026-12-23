---
schema: design/v1
status: Planned
problem: |
  A review session `niwa watch` stages lives only in a staged record under
  `.niwa/watch/`, outside the session mappings and launch records that
  `niwa sessions`, `niwa retask` and bunki read. niwa needs to put that
  record into the one session listing with a role of its own, give it a
  follow-up and a single-review discard that keep its containment, raise
  and maintain a koto `review` need and its wait from the host, and make
  it findable by the wake without marking it dispatched; bunki then needs
  to show, filter and act on those rows through niwa's and koto's commands.
decision: |
  The staged record becomes the review row's single source. The watch pass
  writes the title, commits, mode, launch options digest and koto state
  into it, and `niwa sessions` lists one row per record with
  `session_role` and a `review` object. Each review gets a `watch`-origin
  mapping carrying its reap key, and the reap's keep moves onto the staged
  record. niwa raises review needs from the host against the review's own
  koto anchor. One host-attested wait (`--ended-by-host niwa`) names every
  open need whenever the session is idle, and niwa clears it before any
  turn. Follow-up reuses the continuation's retask hooks and discard
  becomes an ordered, probed step list. bunki adds a row field, a filter
  applied while drawing, and typed runners for the draft and discard.
rationale: |
  Reading the record niwa already writes gives exactly one row per review
  with no second store to keep in step. Raising needs on the review's own
  anchor makes the review the raiser, so a settled need rings the session
  the wake reads, which a niwa-owned root or child sessions can't do. The
  host attestation, with the clear before every turn, is how a session
  with no koto hook can read as armed without a working one ever doing so.
  Reusing the continuation and teardown paths keeps containment in one
  place. The parts that don't need koto ship first, and the need path
  waits behind a version check for koto's release.
upstream: docs/prds/PRD-watch-session-roles.md
decision_provenance: inline-resolved
---

# DESIGN: watch session roles

## Status

Planned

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
   an anchor derived from a Claude session id, so it reaches a koto session
   only when that session is the anchor of a session id bunki already
   holds. It has no runner for `niwa watch draft` or `niwa watch discard`.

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
  handled, then the wait cleared, then session, instance, mapping and staged
  record, in that order, never forced; a rerun finishes the job.
- **Settled requirements carried as given.** koto holds one wait, naming
  every open need, whenever the review session is idle. It is written from
  the host right after each need, with the new need raised before the old
  one is withdrawn, and repaired each pass in a fixed order. While a turn
  runs, the wait is ended (R37). A review gets a mapping with origin
  `watch` carrying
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

### Decision 1: Where a review row comes from

Resolved inline.

The PRD wants one row per staged review in `niwa sessions`, a review whose
Claude session id wasn't captured included. Every row must carry
`session_role`, and a review row must carry a `review` object with the
title, the commit the draft was written against, its staleness and the need
state. All of that has to be readable with no network call and no koto call.

Key assumptions:

- The pull-request fetch that staging and continuation already make returns
  the title (GitHub's does; the functional fake forge has to add it).
- The activity reader `niwa sessions` uses for dispatched rows can be called
  by Claude session id without an origin `dispatch` mapping.

#### Chosen: the staged record is the row's source

`listWorkspaceSessions` reads a second source beside the mappings. Every
staged record with `Kind == ""` under `<root>/.niwa/watch/` yields one row,
whether or not it has a session id. A record with no session id is listed by
handle, with its identity fields empty and `exists` false. Mappings with
origin `watch` (Decision 4) are skipped in the mapping loop. So is a
mapping with no origin whose session id a staged record names, which covers
a hook-written mapping that a pass hasn't replaced yet. A review therefore
never yields two rows. The staged record gains host-written fields, each
`omitempty` so older records still load:

- `session_role`, written as `pr-reviewer` at staging. A review record
  without it reads `pr-reviewer`. Mapping-sourced rows always report `none`.
- `title`, taken from the fetch that staging and continuation already make.
  It goes through the one review text cleaner, `watch.CleanTitle`. The
  cleaner deletes escape sequences whole and removes every C0 and C1
  control character, bidi mark and zero-width character. It then cuts the
  text to 1024 bytes on a UTF-8 boundary, with no marker appended. It stays empty on an older record until a pass resumes it.
- `drafted_commit`, the head the session's last finished turn reviewed. A
  continuation that delivers records the head it delivered on in
  `dispatched_sha`, as today, and leaves `drafted_commit` alone. The pass
  moves `drafted_commit` to `dispatched_sha` once it finds that turn
  finished: the session idle and the draft written after the delivery.
  While the resumed turn runs, the row therefore reads `stale` with the old
  `drafted_commit` and the new `head_commit`, as the PRD's AC15 asks. A
  follow-up doesn't move it. Staging sets it to the head the first turn
  starts on, since there's no earlier draft to be out of date against, so a
  new review reads `fresh` with `has_draft` false until its first draft
  lands. Older records read `dispatched_sha`.
- `head_commit`, the head the last pass's freshness check saw. `state` reads
  `halted` when the review is halted, `stale` when `head_commit` differs
  from `drafted_commit`, and `fresh` otherwise.
- `mode` (`auto`) and `mode_set_by` (`watch`, a new clidoc word). Their
  absence reads `auto` and `not-recorded`.
- The koto fields Decision 2 defines. The listing reads them and never
  writes them.

Every row gains `session_role`. Review rows gain the `review` object, built
from the record plus a `has_draft` check: a regular file larger than zero
bytes, opened without following links. `--session-role` is validated before
anything is read. It accepts `pr-reviewer` or `none`, may be repeated, must
not be empty, and is a usage error when given with a target. The filter runs
after the rows are built. The text listing gains a ROLE column, and a review
row prints its request and title.

The staged record already exists for every review. Only the host writes it,
under the instance lock, and prune, open and discard already treat it as the
review. Reading it gives exactly one row per staged record, covers reviews
with no session id, and needs no second store to keep in step. Holding the
title and commits there keeps the listing local and keeps author text out of
the session-writable `pr-context/pr.json`.

#### Alternatives Considered

- **A launch record plus mapping per review, read by the existing
  listing.** Rejected: launch records are dispatch's resume contract, and
  writing one for a review invites resume and retask to treat it as
  dispatched. It would also still miss reviews with no session id.
- **A separate `niwa watch list`.** Rejected: the PRD's goal is one listing,
  and bunki reads only `niwa sessions --json`.
- **Rows built from the watch mapping (Decision 4).** Rejected: a review with
  no session id has no mapping and would vanish from the listing.

### Decision 2: The review need and its wait

Delegated to /decision.

Each watch pass must raise a `review` need to the person from the host, in
the person's own store, when a draft is finished. It must replace that need
when the draft's digest changes, raising the new one before withdrawing the
old, and withdraw it on discard. The review's koto session must hold one
wait, naming every open need, whenever the review session is idle,
recorded right after each need. Settling a need rings the review.
Withdrawing doesn't, so niwa takes a withdrawn need out of the wait itself.
Each pass repairs a review in a fixed order:

1. Record the wait where the newest open need is missing from it.
2. Only once that holds, withdraw the older open needs and take them out
   of the wait.
3. Retry taking out any need that is already withdrawn.

Permission-prompt needs, which another lane's rule raises for auto sessions,
may be open under the same review. The listing reads need state only from
the staged record.

koto's declared waits, on koto's main branch, give a koto session one wait
in effect at a time, and that is where the wake reads whether a review is
armed. `koto wait set <session> --items <json>` records a wait whose `need`
item lists up to 64 need identities. A new `set` ends the wait in effect
with `wait_ended{replaced}` and then writes the new record, so the log
reads in order. `set` refuses any identity that is already settled or
withdrawn, or that another session raised. `koto wait show` marks each open
need the session raised as `blocking` while the wait in effect names it.
`koto wait clear` ends the wait as cleared. The review session therefore
holds one wait, naming every open need, whenever it is idle, and niwa
rewrites that wait whenever the set of open needs changes. A wait that
names a need the person has settled is left as it is: its met item is what
the wake reads to send the review its turn, so rewriting it would lose that
wake.

Key assumptions:

- koto ships `koto wait set|clear|show` in its next release with the verb
  shapes now on main. It is not in v0.55.0, so this is a build gate (see
  Implementation Approach).
- A contained review session runs no koto hook, so a wait niwa records for
  it would read `activity_hook: unseen`, which koto's readers treat as
  "can't tell" for `armed` and `blocking`. koto#1028 adds
  `activity_hook: host`. A writer records it with `koto wait set ...
  --ended-by-host <program>` and must then end the wait itself before or as
  it sends the session back to work. Readers treat `host` like `seen` and
  show who was trusted. The flag is refused when `KOTO_ANCHOR` is set.
  This design depends on that release.
- At staging, niwa opens the review's anchor before anything else does, so
  koto's first-writer rule on the anchor's observed key records niwa's reap
  key.

#### Chosen: the review's own anchor session, raised into and waited on from the host

**The session.** `review.koto_session` is `anchor-<claude session id>`, the
review session's own koto anchor. It is empty when the id isn't known.
Before any koto call, niwa checks that the session id is a UUID and that
`koto_session` is exactly `anchor-<that id>`. A record that fails the check
gets `need: unavailable` and no koto call. The first pass that has the id
opens the anchor with `koto session anchor open --source other
--observed-key <reap key>`. If the anchor already exists, the pass reads its
observed key. When the key isn't the review's reap key, the pass raises
nothing and sets `need: unavailable` with reason `anchor-foreign`. Every
need niwa raises for the review is recorded against that
session, so koto records the review session as the need's raiser, and its
one wait lives there too. bunki's existing needs read, `koto decisions open
--person owner --at anchor-<session id>`, already reads that session.

**The runner.** Every call goes through the watch path's fixed runner
(`runKotoFixed`):

- the absolute koto binary;
- an environment of exactly `HOME`, `KOTO_HOME` (the person's store) and
  `KOTO_WORKFLOWS_DIR`;
- `KOTO_HOME` as the working directory;
- never `KOTO_ANCHOR`.

The review session is meant to have no write path to its own needs or
wait. A unit test checks the settings niwa writes for a review: the sandbox
is on and fails closed, unsandboxed commands are off, and the write guard
refuses a write into the koto store under a session's anchor, at the
default and at a custom `KOTO_HOME`. Live containment of koto's store
inside a running review isn't checked; the live cases on niwa#1333 probe
the network and `gh` only.

**The calls.**

- **Raise.** `koto decisions record <anchor>` writes a judgment attempt
  with `result=undecided`, which koto requires before a need goes to a
  person. It then writes an escalate whose need file has `need_kind:
  review` and cites the attempt with `--basis`. The subject fields are
  structural only: the handle, `owner/repo#n`, the drafted commit and a
  `sha256:` digest. The options mean confirmed, declined and overturned.
  No title or draft text goes into the need.
- **Rewrite the wait.** `koto wait set <anchor> --ended-by-host niwa
  --items` with one `need` item per need the staged record holds as open
  for the review, of either lane (`review` and permission-prompt). During a
  replacement, the replaced need and its replacement share one item, so the
  withdrawal can't read as met. When none are left, `koto wait clear
  <anchor>` is used instead. The need reconciler writes this wait, through
  `settleWait` and, for a replacement's shared item, `replace`. The
  permission-prompt lane raises its need on the same
  anchor through the same runner. Under the instance lock it appends `{lane:
  prompt, identity}` to the record's `needs` and calls that writer. It
  never calls `set` itself. The review lane keeps at most two needs open:
  the newest, and during a replacement the one it replaces. A pass raises
  at most one. When the person already has as many open needs as koto
  allows (20 in koto 0.58.0, refused as `invalid_decision` on
  `subject.recipient`), the pass raises nothing and sets `need:
  unavailable` with reason `too-many-needs`.
- **Withdraw.** `koto decisions answer <anchor> <id> --outcome withdrawn`
  with a fixed reason.
- **Read**, at the start of each pass for a review. `koto decisions raised
  <anchor> --format v1` gives each need's standing, and `koto wait show
  <anchor> --format v1` gives the wait in effect and which needs it names.

**The pass.** The pass works on a review under the pass lock and the
review's instance lock. It first reconciles the staged record with what koto
reported. koto wins any disagreement, since the record's koto fields only
cache what koto said for the listing to read. Whether the session is idle
or working comes from the busy read the watch pass already makes before a
continuation, `watch.ClassifySessionActivity` over the session's job state,
read here by the pass on the host. A session it classifies busy is working;
one it can't read counts as working too, so the pass never records a wait
for a session it can't see. The listing itself still asks koto nothing.
Then the pass runs R37's repair order:

1. When the session is idle and the newest open `review` need isn't named
   in the wait in effect, `set` the wait with every open need. This is the
   missing wait, recorded first. A pass that finds the session working
   records no wait, so a working review never reads as armed. A working
   session has no finished draft, so that pass also raises no need and
   withdraws none (R15); a replacement waits for the first idle pass. Not
   recording a wait because the session is working isn't a failure: the
   row reads `open` for an open need, and the first idle pass records the
   wait.
2. Only once step 1 holds, withdraw every older open `review` need. Then
   `set` the wait again without them, or `clear` it when nothing is left.
   That removes their waits.
3. When a need is already withdrawn but the wait in effect still names it,
   `set` without it again, or `clear`.

Then, when the draft is finished and its digest differs from that of the
last need raised (open or settled), the pass raises a new need. It
immediately `set`s the wait with the new need and every need still open,
the old one included. Only after that `set` succeeds does it withdraw the
old need and `set` again without it. A matching digest does nothing.

A need the person settles meets its item, and the wait is signalled. An
idle pass that finds the wait in effect naming a settled need leaves the
wait alone and raises nothing beside it: that wait is what the wake reads
to send the review its turn, and the turn's clear ends it. Only the next
idle pass after that turn records a wait on the needs then open.

**Clear before any turn.** Whenever niwa sends the review back to work, it
ends the review's wait first with `koto wait clear <anchor>`. That covers a
continuation on new commits, a follow-up through `niwa retask`, and the
wake that resumes a review once its need is settled. `retaskCore` checks
its target against the staged records before its stop step. When the
target is a staged review, it runs the review guard ahead of the caller's
own hooks: the session id, launch options and settings drift checks. A
caller kind with no review handling (`cli` before resolution, `observe`,
`authority-change`) is refused against a review with `not-dispatched`. The
kinds allowed to deliver to a review are `watch`, `review-followup` and the
wake's own kind. `watch` is the one kind the guard lets through unchecked:
a continuation makes the same checks and re-applies the settings in its own
preWake. The clear isn't in the guard. Each of the three kinds clears the
wait in its PreDeliver hook, the last step before the wake under the
instance lock, through one function, `clearReviewWaitBeforeTurn`, which
refuses any other kind `not-dispatched` itself. Clearing last keeps the
wait standing through every check that could still refuse the turn. A
wait that names a need the person already answered gets a note in the
staged record before the clear, since that answer's wake won't come once
the wait is gone. A failed clear, or one koto doesn't finish, is followed
by a read of the wait: a wait gone counts as ended, and anything else
refuses the turn `wait-clear-failed` with nothing sent.

The wake that resumes a review after its need is settled isn't built here.
It's specified with the waiting-on-the-person requirements. It must deliver
its turn through `retaskCore`, so that it meets the guard above. A wake that
delivers a turn any other way doesn't meet this design's rule, and building
one that way is out of bounds. The interface check is a test that runs
`clearReviewWaitBeforeTurn` against a staged review with a wait in effect
once for each caller kind `retask.go` defines. For each kind, either it
refuses `not-dispatched` with no koto call and the wait standing, or
`koto wait show` reads no wait after it. Adding a caller kind without
adding it to that test's table fails the test, since the test reads the
kind list from `retask.go`. Functional scenarios check, for a follow-up
and a continuation, that the clear comes before the turn. A clear that fails refuses the turn with nothing sent, and
the review's need and record stay as they were. Open needs stay open across
the turn. The next pass that finds the session idle records the wait again
(repair step 1), with the same need if the draft didn't change, or with a
replacement under R18 if it did. So R37 holds as one wait, naming every
open need, whenever the review session is idle, and while a turn runs, the
wait is ended. A session is either working or stopped on a wait that will signal
it. An acceptance check runs a
follow-up against a review with an open need and checks that `koto wait show
<anchor>` reads ended (`cleared`) before the turn's first transcript event.
It then checks that the wait names the need again after the pass that finds
the session idle.

**A turn niwa didn't start.** Review sessions already refuse messages from
other sessions (the `niwa watch` exclusion and its deny hook), and niwa has
no other way to send one a turn. A person can still type into a review,
through Agent View or a resumed terminal. Every pass checks each review
with that busy read before anything else for it. When it finds the review
working while a wait is in effect, it clears the wait at once, before the
repair order runs, and when that wait names a need the person answered it
first writes the same note a turn's clear does. So a person's turn reads armed for at most one pass
interval: 5 minutes at the default `niwa watch schedule` interval, and
whatever `--every` sets otherwise, from 2 minutes to 24 hours. That bound
is accepted. niwa adds no other signal for it: no hook, no transcript
watcher, nothing beyond the pass. The pass is the signal. The instance
lock, which every niwa-started turn takes, closes the window between the
idle check and the `set` for niwa's own turns. Only a person's turn can
fall in it.

**Crash safety.** Before the escalate, the pass saves `pending_raise{digest}`
to the staged record. After a crash the next pass finds, in `decisions
raised`, an open `review` need whose subject carries that digest, and
adopts it rather than raising a second one.

**The staged record** gains:

- `koto_session`;
- `needs`, a list of `{lane (review|prompt), digest, drafted_commit,
  identity, state (open|settled|withdrawn)}`;
- `wait_names`, the identities the last successful `set` named;
- `pending_raise`;
- `need`, the PRD's three words: `unavailable` when the last attempt
  failed, `open` when a `review` need was open at the last pass, `none`
  otherwise, with `unavailable` winning;
- `need_reason`, present only with `unavailable`. Its words are
  `no-session-id`, `koto-version`, `anchor-foreign`, `invalid-record`,
  `too-many-needs`, and `raise-failed`, `withdraw-failed`, `wait-failed`
  or `clear-failed`, each with koto's message cleaned and cut;
- `last_attempt {at, outcome}`.

The pass sets `need` in this order, as the PRD's R7 asks. A review whose
draft isn't finished yet reads `none`: niwa hasn't tried to raise a need,
whatever the koto version or session id. Once the draft is finished, a
review with no captured session id reads `unavailable` with
`no-session-id`. A draft is finished when the draft file is non-empty and
the session is idle. With a session id, idle comes from
`watch.ClassifySessionActivity`, as above. With no session id there is no
job state to read, so the pass reads idle from the instance instead:
`removal.ReadLiveness` with a process listing reports the instance's tree
quiet and finds no live job rooted in it, the same readings the reap
already makes. A tree it can't read counts as working, so such a review
stays `none`.
That read decides only whether `none` becomes `no-session-id`. It never
records a wait, since a review with no id has no anchor and no wait. A
review with an id, while the installed koto is older
than `KotoReviewNeedMinVersion` or missing, reads `unavailable` with
`koto-version`. Only after both checks pass does the pass call koto, and
its outcome decides `open`, `none` or one of the other reasons.

`niwa sessions` reads only these. A raise, withdrawal or wait write that
fails sets `need` to `unavailable` with a reason that names which of them
failed, and the next pass retries in the order above.

**The raiser check.** Because `set` refuses an identity that another
session raised, a wait that koto accepts is itself proof that the review
session is the raiser. An acceptance test checks it directly: after a raise,
the need's identity begins with the anchor's koto session id, `koto
decisions open --person owner --at <anchor>` lists it, and `koto wait show
<anchor>` lists it as `blocking`.

**The version.** A new constant, `KotoReviewNeedMinVersion`, is set to the
first koto release that carries both `koto wait` and koto#1028's
`--ended-by-host`, and it is checked only on this path. The document-session koto range (0.49.0 up to 0.51.1) guards that
path's store deny list and stays as it is. The decoders refuse any `v` other
than 1 and turn that into a `need_reason`.

This keeps R37: one wait, naming every open need, whenever the review
session is idle, on the review's own session. Settling rings the review, withdrawing is followed by a
`set` without the need, and the repair order never leaves the newest need
unnamed.

#### Alternatives Considered

- **A niwa-owned root, `niwa-review-<id>`, with one child koto session per
  need, each holding its own wait.** Rejected: the wake reads a review's
  armed state on the review's own session. A wait on a child doesn't arm
  the review and the wake doesn't follow it, and the raiser would be a
  niwa session the review can't hear.
- **A niwa-owned root holding one composed wait.** Rejected for the same
  raiser reason: a need settled there rings a session that isn't the
  review's.
- **Leaving settled and withdrawn needs in the wait.** Rejected: `set`
  refuses closed identities, so the wait could never be rewritten again.

### Decision 3: Naming, follow-up, draft and discard

Resolved inline.

Commands that take a review by name accept its handle, session id or short
id, and refuse a name that matches no review or more than one. A follow-up
through `niwa retask` has to deliver exactly the developer's text. It must
apply the checks a continuation applies, compare the saved launch options
with those recorded at staging, and refuse in five named cases with nothing
sent. `niwa watch draft` prints the draft sanitized, with no network call.
The single-review discard runs checks first and then a fixed order of steps.
It is never forced, and a rerun finishes whatever is left.

Key assumptions:

- A pass holds the review's instance lock while it works on the review, so
  a non-waiting take of that lock answers "a watch pass holds the review's
  lock".
- A 1 MiB read cap is enough for a draft; drafts are a few kilobytes today.

#### Chosen: one resolver, the continuation's own hooks, and a probed step list

- **Resolver.** `resolveReview(name)` matches staged review records by
  handle, Claude session id or short id across every registered workspace.
  No match, or more than one, is refused with exit 2 before anything else
  happens, and the refusal names each candidate with its workspace. `niwa
  sessions <target>`, `--last-message`, `niwa watch draft`, `niwa watch
  discard <name>` and `niwa retask` all use it, trying it before their
  dispatched-session lookup. `resolveDispatchedSession` itself doesn't
  change: it still refuses a review as `not-dispatched`. Its callers are
  `niwa sessions <target>` (`session_facts.go`, which now asks
  `resolveReview` first), `niwa mode set` (`mode.go`, both call sites),
  `niwa authority change` (`authority_change.go`), the observer's act
  (`observe.go`) and the workspace answers lookup (`answers_mode.go`). None
  of the last four asks `resolveReview`, so none of them can reach a review.
  A test calls each of them with a staged review's handle and session id
  and expects `not-dispatched`.
- **Follow-up.** When `niwa retask`'s target resolves to a review, it runs
  `retaskCore` with a new caller kind, `review-followup`, reusing the
  continuation's preStop, preWake and postCommit hooks. The turn is exactly
  the given text. Before anything is sent, it refuses with its own reason
  word in `niwa.refusal/v1` when:
  - the review's instance lock is held;
  - the session is working;
  - there is no session id;
  - the saved launch options differ from a new staged-record field,
    `launch_options_digest`, recorded at staging;
  - the instance's settings differ from `settings_digest`.

  These are the PRD's five cases, each with its own word:
  `review-locked`, `review-working`, `no-session-id`, `options-drift` and
  `settings-drift`. The follow-up's preWake re-applies the settings as a
  continuation's does. Its PreDeliver, last before the wake under the
  instance lock, clears the review's koto wait (Decision 2). A failed clear
  is a sixth refusal, `wait-clear-failed`, again with nothing sent. It
  applies only once the need path is on. postCommit leaves
  `drafted_commit` and `dispatched_sha` alone. A review staged before this
  feature has no `launch_options_digest`, so the follow-up refuses it with
  `invalid-record` until a pass records one.
- **Draft reader.** `niwa watch draft <name> [--json]` opens the draft
  under the record's instance path with every path component opened
  without following links (`openat2` with `RESOLVE_BENEATH` and
  `RESOLVE_NO_SYMLINKS` on Linux, and a per-component `O_NOFOLLOW` walk
  elsewhere). It opens non-blocking, checks on the open handle that the
  target is a regular file, and reads at most 1 MiB from that same
  handle, so a swapped directory, a FIFO or a race between check and read
  gets nothing. The text goes through `watch.CleanDraft`, the same cleaner
  as the title without the length cut, keeping newline and tab. With no
  draft it exits 1. The JSON carries request, url, title, drafted_commit,
  head_commit, state, has_draft and text. `has_draft` in the listing uses
  the same open.
- **Discard.** `discardWhy` becomes a fixed list of steps, each with a probe
  for whether its target is still there:
  1. Checks: the pass lock, the instance lock, the handle and path checks,
     and unpushed work.
  2. Withdraw every open review and permission-prompt need (Decision 2).
     When koto can't answer, the review is kept whole.
  3. Mark the pull request handled at `head_commit`.
  4. Clear the review's wait (`koto wait clear <anchor>`).
  5. Stop and remove the session, never forced.
  6. Destroy the instance, reporting any error.
  7. Delete the mapping.
  8. Delete the staged record.

  A failed step stops the list, names what's left and exits 1. A rerun
  probes each step and runs only what remains. `--source` runs the same
  list for each review. On a terminal the command asks once, naming the
  handle, request and title and saying whether the review has a draft;
  `--yes` skips the question. Off a terminal, without `--yes` or `--json`,
  it exits 2. A name together with `--source` is a usage error. `--json`
  prints each review discarded or kept, with the reason for each one kept.

  The checks also keep the review for another session running in its
  instance, for another session mapped to it that Claude Code still lists,
  and for a mapping or a running session that may be there and whose path
  can't be resolved, as destroy and the reap do. They are asked again after
  step 5.

  With no session id on the record, niwa can't prove which session is the
  review's, so discard never stops or removes one. While Claude Code lists
  any session in the instance, or the list can't be read, the checks keep
  the review whole and name each session, with what the removal rule finds
  in its job directory, since removing the session by hand deletes that
  directory. With none listed, the whole rule runs, live processes
  included, and the steps go on without step 5. A job directory left behind
  is named and not touched.
- **cleanup.** `niwa cleanup` given a review refuses, names `niwa watch
  discard <handle>`, and changes nothing.
- **Gates and authority.** A follow-up is a `retask` and discard is a
  `watch discard`, so each goes through the operation the gate already
  holds for those commands, with the caller's own answer from `niwa
  authority check`. `niwa watch draft` is a read and runs under the same
  gate as `niwa sessions`. A review's sandbox denies the workspace root's
  `.niwa/` and `~/.niwa/`. A niwa run inside it can't read or change any
  review's record, so a review can't steer or discard itself or another
  review. The sandbox acceptance test in Decision 2 checks this too.

The continuation path already holds the containment checks a follow-up
needs. A second resume path would give those checks a second place to drift.
What the path lacks, a recorded launch-options value to compare against,
becomes a field on the record. Rebuilding discard as a step list also fixes
two present faults the PRD's order rules out: today the record is deleted
even when the instance is kept, and a destroy error is ignored.

#### Alternatives Considered

- **A `niwa watch followup` command.** Rejected: the PRD names `niwa
  retask`, and bunki's message route already runs it.
- **Resuming through the launch-record path with a synthetic launch
  record.** Rejected: it puts a review into dispatch's resume contract.
- **Discard as one transaction with rollback.** Rejected: stopping a session
  can't be undone, and a forward-only list with probes gives the PRD's
  "rerun resumes" rule directly.

### Decision 4: The watch mapping

Resolved inline.

The wake that resumes a session once its need is settled finds sessions
through `.niwa/sessions/` mappings and their reap keys. A review needs a
mapping there with origin `watch`, carrying the reap key its staged record
holds. A review is never marked dispatched, and mappings with no origin read
as they do today.

Key assumptions:

- The wake, specified with the waiting-on-the-person requirements, walks
  mappings of any origin. This design guarantees the mapping and its reap
  key are there. It also sets one requirement on the wake: the wake delivers
  a review's turn through `retaskCore`, so that the review guard (Decision 2)
  checks the settings first and its PreDeliver clears the wait last before
  the turn.

#### Chosen: a new origin word and a reap-key field, with the reap's keep moved onto the staged record

- `workspace.MappingOriginWatch = "watch"`, and a `reap_key` field
  (`omitempty`) on `SessionMapping`. `reapKeyFor` returns `ReapKey` when it
  is set, else today's dispatch id, then session id.
- **Who writes it.** Each pass writes the mapping for every staged review
  that has a session id, no mapping and an instance on disk, including after
  staging. The mapping holds the session id, the instance, the reap key and
  origin `watch`, with no dispatch id. A review with no session id gets
  none, and so does one whose instance a discard already removed. Discard
  deletes the mapping just before the staged record.
- **Collisions (#1211).** Writing the review's mapping replaces a mapping
  with no origin for the same session. A `dispatch` mapping is never
  replaced, and the pass's status line names the conflict. `niwa instance
  from-hook` stops early for origin `watch` as it does for `dispatch`, so a
  hook never replaces a review mapping.
- **Every check for origin `dispatch` stays as written.** Authority
  binding, the session watcher's marker fill-in, removal facts, activity,
  resume and the SessionStart correction already read any other origin as
  not dispatched. `bindSession` gains a reason word of its own,
  `watch-mapping`, so `niwa authority check` doesn't describe a review as a
  hook mapping. No observer marker is written, so the session watcher never
  acts on a review.
- **The reap's keep rests on the staged record.** Today a review instance is
  kept because no mapping names it. Reap, retire and the removal facts will
  instead check whether a staged review record names the instance, through
  the existing `watchReviewNames` and `IsReviewInstance` routes, before they
  judge. They keep it with today's wording, including after the Claude
  session is deleted. The keep fails closed in two cases: a staged record
  that can't be read or decoded, and a `watch` mapping whose staged record
  is missing. Both keep the instance, and the reap names the reason. The
  move lands before any `watch` mapping is written (Implementation Approach,
  Phase 2).

The mapping store is what the wake's coverage and `reapKeyFor` already read,
so a mapping there is the smallest change that makes a review findable. Every
behaviour reserved for dispatched sessions is gated on the literal word
`dispatch`, so a new word is safe by default. The real work is in the two
places that relied on a review having no mapping at all, the hook's replace
rule and the reap's keep, and both become explicit checks.

#### Alternatives Considered

- **A separate review mapping store.** Rejected: the wake would need a
  second source, and the requirement names `.niwa/sessions/`.
- **Origin `dispatch` with a flag.** Rejected: it would mark the review
  dispatched and pass every dispatch-gated check.
- **Keeping the reap's "no mapping" keep and hiding watch mappings from the
  reap.** Rejected: two readers of one store would disagree about what is
  in it.

### Decision 5: The bunki half

Resolved inline.

bunki shows the label, offers a role filter kept in bunki that never changes
a needs count, shows a review's title, draft and staleness, and acts through
`niwa retask` and `niwa watch discard`. It holds no copy of any of it. Two
in-flight bunki builds, window mode and window waits, touch the same files
as the label and the filter. bunki's core may only run allowlisted argument
shapes.

Key assumptions:

- The owners of window waits (bunki#179, whose description calls it
  abandoned while its code commits continued) settle its status before the
  label work starts. The plan blocks on both builds either way.

#### Chosen: a field of its own, a filter at the drawing step, and typed runners

- **Data.** bunki's core listing reads `session_role` and the `review`
  object. Its row struct already ignores unknown keys, so against an older
  niwa they are simply absent. `tasks.Session` and `pagedata.TaskEntry`
  gain `session_role` and a `review` block. `schemagen` adds both to
  `schema/bunki.task-list.v1.json`, whose rows forbid additional
  properties, and `ui/src/types.ts` mirrors them. `dispatch_role` and the
  session-purpose field are left as they are: nothing is reused, and
  nothing is derived from another field. Against a niwa without the field,
  bunki shows no PR reviewer label and no PR reviewer filter choice.
- **Label.** A row shows its `dispatch_role` word, else "PR reviewer" when
  `session_role` is `pr-reviewer`, else nothing. The tree's role sort
  (`byRole` in `lineage.ts`) keeps reading `dispatch_role` alone.
- **Filter at the drawing step.** `App` keeps building one `Rail` from the
  unfiltered list. The filter is a view setting kept in localStorage beside
  the Tree/Flat choice and drawn as `aria-pressed` buttons in
  `TaskListHeader`. It offers All plus each role some listed row carries.
  The session tree, the flat list, and the band drawn in both `TaskList`
  and `Home` skip non-matching items as they draw and say how many they hid.
  The per-tree figures and `countsLine` keep reading the unfiltered `Rail`.
  A test pins the PRD's example: three needs, and counts that stay the same
  on All, on PR reviewer and on each coordination role.
- **Needs.** For a review row, bunki reads needs at `review.koto_session`.
  It accepts the value only when it is exactly `anchor-<session id>` for
  the row's own session id, so the existing typed anchor name and its
  readonlycheck shape cover it. It runs the same `koto decisions open
  --person owner --at <anchor> --format v1` it runs for any agent session,
  and attributes every need returned to the review's own tree. A row whose
  `koto_session` is empty or doesn't match shows no needs, with no error.
- **Review view.** Opening a review shows a draft panel above the
  conversation, with an "out of date" line when `state` is `stale`. The
  draft is read through a new `niwarun.WatchDraft`, which runs `niwa watch
  draft --json -- <handle>`, and is rendered as plain text. The row shows
  the title and "started by niwa".
- **Actions.** A follow-up uses the existing message route (`niwa retask
  --json -- <target> <text>`). Remove on a PR reviewer row runs a new
  `niwarun.WatchDiscard` (`niwa watch discard --json --yes -- <handle>`)
  instead of `cleanup`. It first asks bunki's own confirmation, which names
  each review and says nothing is sent to GitHub. With several reviews it
  runs once per review and shows each as discarded or kept, with the reason.
- **Integrations button.** A topbar button switches App state to an
  Integrations screen shown in place of the session view. The screen's
  content belongs to later requirements.

Keeping one `Rail` and filtering only where rows are drawn is the only shape
in which no count is ever computed from a filtered list. A field of its own
keeps the label out of the tree sort and out of later `dispatch_role`
promotion. The typed runners are what bunki's guard requires.

#### Alternatives Considered

- **Filtering the list before `arrange`.** Rejected: it changes the band's
  counts.
- **Reusing `dispatch_role` or the purpose field.** Rejected: it reorders
  the tree and lets a promotion change the label.
- **Reading the draft file directly from bunki.** Rejected: bunki would
  then show something a terminal user can't get from a command, and would
  reach into the review's instance.

### Decision 6: Shipping before koto's release

Resolved inline.

The need path depends on a koto release that isn't out. The listing, the
mapping, naming, follow-up and discard don't.

#### Chosen: ship the rest first, with the need path behind a version check

Phases 1 to 4 ship on any koto that the watch path already accepts. On a
koto older than `KotoReviewNeedMinVersion` the reconciler raises nothing,
and the row reads `need: unavailable` with a reason naming the koto
version. Discard skips its koto steps when the record has no
`koto_session`.

#### Alternatives Considered

- **Hold the whole feature for koto's release.** Rejected: the listing and
  #1211 don't need koto, and holding them delays the bunki work too.
- **Ship needs without a wait until koto releases.** Rejected: R37 asks for
  the wait in the same pass as the need, so a need without one would break
  it on every pass.

## Decision Outcome

The staged record stays the review's single record. The watch pass is the
only writer of everything new about a review: its title, its commits, its
mode, its mapping, and its koto anchor, needs and wait. Every reader
works from what the pass left. `niwa sessions` and `niwa watch draft` read
the record and the draft file and ask nothing of koto or the network. bunki
reads `niwa sessions --json`, `niwa watch draft --json`, and koto's needs at
`review.koto_session`. The wake finds a review through its `watch` mapping
and reap key.

Actions go through paths that already carry the containment guarantees:

- A follow-up is the continuation's own resume, with one more recorded value
  to compare.
- Discard is the existing teardown, rebuilt as an ordered list of probed
  steps. The koto withdrawals and the wait's clear come before anything is
  removed, and the staged record goes last.
- `cleanup`, `retire` and `reap` keep their present behaviour toward a
  review. Their keep now rests on the staged record rather than on the
  missing mapping the new mapping replaces.

Two dependencies gate the build. First, the need and wait work needs a koto
release that carries `koto wait`. v0.55.0 doesn't, so the koto-backed
pieces wait for it, while the listing, the draft reader, the follow-up, the
mapping and discard without koto steps can land first. Second, the bunki
label and filter wait on bunki's window-mode and window-waits builds.
The bunki data plumbing and the Integrations button can go first.

On the follow-up issues: #1211, the hook mapping that could block the watch
mapping, is covered by Decision 4. #1200, several workspaces, is covered in
part: the resolver refuses a name that is ambiguous across workspaces and
lists the candidates. The workspace column in the listing and the note for
an unreadable workspace stay with #1200. #1199, retire's and reap's
wording for a review, stays a follow-up; this design keeps their present
keep. #1201, a bound on a replacement that keeps failing, stays a follow-up.
This design retries every pass and reports `unavailable`, which is what the
PRD requires today.

## Solution Architecture

### Overview

The watch pass becomes the one writer of everything a review shows. When it
stages a review it records, beside what it records today, the review's
title, drafted commit, head commit, mode, launch options digest and koto
anchor in the staged record. It also writes a `watch` session mapping. On
each later pass it reconciles the review's koto need and wait from the host.
Readers never write: `niwa sessions` turns staged records into rows,
`niwa watch draft` prints the draft, and bunki reads both through typed
runners. Follow-up and discard are the only actions, and both go through
paths that already stop, check and resume contained sessions.

### Components

- **Staged record** (`internal/watch/state.go`, `StagedRecord`). New
  `omitempty` fields: `session_role`, `title`, `drafted_commit`,
  `head_commit`, `mode`, `mode_set_by`, `launch_options_digest`,
  `koto_session`, `needs`, `wait_names`, `pending_raise`, `need`,
  `need_reason` and `last_attempt`. A record without them reads as before,
  so a review staged before this feature gets them from its next pass.
  `launch_options_digest` is the `sha256:` of the saved launch options in
  the canonical form `savedOptionsDrift` already compares.
- **Review text cleaner** (`watch.CleanTitle`, `watch.CleanDraft`, new,
  built on the `scrub` helpers). These are the only cleaners for review text
  in niwa.
- **Review listing** (`internal/cli/sessions_cmd.go`). `listWorkspaceSessions`
  adds one row per staged record with `Kind == ""`. It skips any mapping
  whose origin is `watch`, and any mapping with no origin whose session id a
  staged record names, so a review never lists twice. The row carries
  `session_role: "pr-reviewer"`, `dispatch_role: "none"` and a `review`
  object. `--session-role <word>` filters rows, and the table gains a ROLE
  column.
- **Review resolver** (`resolveReview`, new, beside `resolveSessionTarget`).
  It matches a handle, a session id or a short id against staged records
  only, and refuses an ambiguous name, listing the candidates.
  `niwa sessions <target>` asks it before `resolveDispatchedSession`, so
  `--last-message` reaches a review. `resolveDispatchedSession` still
  refuses reviews, which keeps `mode set`, `authority change`, the
  observer's act and the answers lookup away from them (Decision 3).
- **Need reconciler** (`internal/cli/watch_need.go`, new). It runs once per
  review per pass, after the freshness check, through `runKotoFixed`. It
  reads koto, repairs in R37's order, raises or replaces the `review` need,
  and writes the wait through `settleWait` and `replace`, its one writer.
  The permission-prompt lane hands its needs over through that writer
  (Decision 2).
- **clidoc words** (`internal/clidoc`). The new words are `pr-reviewer`,
  `watch` for `mode_set_by`, `watch-mapping`, the `need_reason` words, and
  the six follow-up refusal words. The new documents are
  `niwa.watch.draft/v1` and `niwa.watch.discard/v1`, and the page test pins
  them against `program-results.md`.
- **cleanup** (`internal/cli/cleanup.go`). It refuses a review and names
  `niwa watch discard`.
- **koto calls** (`internal/watch/kotoneed.go`, new). These are typed
  wrappers for `koto session anchor open`, `decisions record` (attempt and
  escalate), `decisions answer --outcome withdrawn`, `decisions raised`,
  `wait set --ended-by-host niwa`, `wait clear` and `wait show`. Each
  decodes a `v: 1` document and refuses any other version.
- **Watch mapping** (`internal/workspace/session_map.go`). Adds
  `MappingOriginWatch = "watch"` and a `ReapKey` field. `reapKeyFor`
  prefers `ReapKey`. `instance from-hook` leaves a `watch` mapping alone as
  it does a `dispatch` one, and `bindSession` answers a `watch` mapping with
  reason `watch-mapping`.
- **Follow-up** (`internal/cli/retask.go`). A new caller kind,
  `review-followup`, reuses the continuation's preStop, preWake and
  postCommit hooks, and adds a PreDeliver that clears the koto wait last
  before the turn under the instance lock. The review guard in
  `retaskCore`, which runs for every caller kind whose target is a review,
  checks the session id, launch options and settings first.
- **Draft reader** (`niwa watch draft`, new). It opens the draft beneath
  the record's instance path with no link followed at any component,
  requires a regular file on the open handle, and reads at most 1 MiB
  through `watch.CleanDraft`.
- **Discard** (`internal/cli/watch_discard.go`). `discardWhy` becomes the
  eight probed steps of Decision 3, adds a single-review target, and adds
  `--json`.
- **bunki** (separate repository). It adds a `session_role` task-row field
  and a `review` block, the role label, a filter applied while drawing, a
  needs read at `review.koto_session` through the existing anchor runner,
  `niwarun.WatchDraft` and `niwarun.WatchDiscard`, and an Integrations
  button.

### Key Interfaces

- **`niwa.session.list/v1` row additions**: `session_role` on every row
  (`pr-reviewer` or `none`), and on review rows only `review {request, url,
  title, handle, state, drafted_commit, head_commit, has_draft, need,
  need_reason, koto_session}`. `head_commit` is the one key this design adds
  to the PRD's object. `state` is `halted`, `stale` or `fresh` (Decision 1).
  `mode` and `mode_set_by` (`watch`) are read from the staged record.
- **`niwa watch draft [--json] -- <name>`**: `niwa.watch.draft/v1` with
  `request`, `url`, `title`, `drafted_commit`, `head_commit`, `state`,
  `has_draft` and `text`. It exits 1 when there is no draft.
- **`niwa watch discard [--json] [--yes] -- <name>`** and `--source`: a
  `niwa.watch.discard/v1` document listing each review as `discarded` or
  `kept`, with the step that stopped it.
- **`niwa retask -- <review> <text>`**: the existing `niwa.retask/v1`, plus
  the PRD's five refusals (`review-locked`, `review-working`,
  `no-session-id`, `options-drift`, `settings-drift`) and the design's
  sixth, `wait-clear-failed`.
- **`settleWait` and `replace`** (the need reconciler's): the one writer of
  a review's koto wait, from the open needs of both lanes, one item per
  need. It is called under the instance lock.
- **Staged record `needs` entry**: `{lane, digest, drafted_commit, identity,
  state}`, with `wait_names` holding the identities of the last successful
  `set`.
- **koto wait items**: one `{"kind": "need", "needs": [<identity>]}` per
  open need, recorded with `--ended-by-host niwa`. During a replacement the
  replaced need and its replacement share one item, `{"kind": "need",
  "needs": [<old>, <new>]}`.

### Data Flow

```
watch pass (host, pass lock)
  stageReview ──> staged record (+title, commits, mode, digests)
              ──> session mapping (origin watch, reap_key)
              ──> koto anchor open (observed key = reap key)
  per review (instance lock):
    read koto: decisions raised, wait show
    repair: set missing wait -> withdraw older -> drop withdrawn from wait
    draft finished & digest changed:
      escalate new need -> wait set (old+new) -> withdraw old -> wait set (new)
    save staged record (needs, wait_names, need, need_reason)

readers (no writes, no network, no koto)
  niwa sessions [--json] [--session-role]  <── staged records + mappings
  niwa watch draft                          <── draft file in instance
  bunki                                     <── the two above + koto needs at anchor

actions
  niwa retask (review-followup): locks -> checks -> wait clear -> resume turn
  niwa watch discard: checks -> withdraw -> mark handled -> wait clear
                      -> stop/remove session -> destroy instance
                      -> delete mapping -> delete staged record
```

`review.state` is derived for the row as Decision 1 says: `halted`, then
`stale` when `head_commit` differs from `drafted_commit`, else `fresh`.
`RecordState`'s own words for the watch pass are unchanged.

## Implementation Approach

The niwa work comes first. Within it, record fields come before the readers
that use them, and the koto need work waits on koto's release. bunki's
work starts once niwa's listing ships.

Each phase builds and tests on its own. A phase that adds a user-facing
command adds its functional scenario and its guide text in the same phase.

### Phase 1: Record fields and the review row

This phase adds the staged record fields, the review text cleaner and
`KotoReviewNeedMinVersion`. Until Phase 5 the constant names a version no
koto has. So a review with a finished draft reads `need: unavailable` with
`koto-version`, or `no-session-id` when its id wasn't captured, and one
with no finished draft reads `none`, as the need order above says. The
phase fills the fields at staging and on each pass,
and adds the review row, `--session-role`, the ROLE column, the clidoc
words and the program-results text. Nothing here calls koto. The PRD's
"launch settings unchanged" checks compare the settings file, settings
digest, launch options and permission mode niwa records against fixtures
captured from a build of the base commit for the same inputs, for a review
and a dispatched session. The title sentinel is checked against stand-ins
placed first on the pass's `PATH` that log every process and its arguments.
A test rewrites every file in the instance and sees the role unchanged. The
functional job runs on a runner with no bunki installed.
Deliverables:
- `internal/watch/state.go` fields, the cleaners and their tests
- `internal/cli/watch.go` staging writes for title, commits, mode and
  launch options digest; the fake forge gains `title`
- `internal/cli/sessions_cmd.go` review rows and filter, with a functional
  scenario
- `docs/guides/program-results.md` session list and words

### Phase 2: The watch mapping

This phase first moves the reap's keep onto the staged record, failing
closed. Only then does it write the `watch` mapping at staging and backfill
it each pass, so no reap ever judges a review by its mapping. It also adds
`reap_key`, the from-hook stop and the authority reason. It covers #1211.
Deliverables:
- the reap keep in removal facts, `on_reap.go`, retire and their tests
- `internal/workspace/session_map.go`, `instance_from_hook.go`,
  `authority/bind.go`
- functional scenarios for a hook-written mapping replaced by a `watch` one
  and for a reap keeping a review with a mapping
- `docs/guides/authority-grants.md` and `ephemeral-session-instances.md`
  updates

### Phase 3: Naming, draft reader and follow-up

This phase adds `resolveReview`, `niwa watch draft` and the
`review-followup` retask caller with the PRD's five refusals, and the review
guard in `retaskCore` that every caller kind meets against a review (settings
re-applied, drift checked). The guard's wait clear is added in Phase 5. A
table test drives every `resolveDispatchedSession` caller with a review and
expects `not-dispatched`. A Linux test run under `unshare -n` compares
`niwa sessions`, `--session-role pr-reviewer` and `niwa watch draft` with
their networked output. niwa's review containment tests run again after a
follow-up wake.
Deliverables:
- `internal/cli/watch_draft.go`, `internal/cli/retask.go`, resolver tests
- functional scenarios for draft, follow-up and each refusal
- `docs/guides/program-results.md` draft document and refusal words

### Phase 4: Ordered discard

This phase rebuilds `discardWhy` as the probed steps without the koto ones,
with a single-review target, `--json`, and the `cleanup` refusal. Phase 5
inserts the koto steps.
Deliverables:
- `internal/cli/watch_discard.go`, `cleanup.go` and rerun tests
- functional scenarios for single discard, rerun and the `cleanup` refusal
- `docs/guides/program-results.md` discard document

### Phase 5: The review need and its wait

This phase is gated on a koto release that carries `koto wait` and
koto#1028's `--ended-by-host`. It sets `KotoReviewNeedMinVersion` to that
release. It adds the koto wrappers, the anchor open with its observed-key
check, the reconciler with its repair order and crash adoption, the wait
writer, the wait clear in each review caller's PreDeliver with
`wait-clear-failed`, and discard's withdraw and clear steps. Tests run
against a real koto in a temporary `HOME`. They cover the raiser check, the
clear-before-turn check for every caller kind the core serves, the sandbox
check, the clear on a turn niwa didn't start, the draft sentinel through a
pass, a follow-up and the need, and the PRD's two-pass comparison.
Deliverables:
- `internal/watch/kotoneed.go`, `internal/cli/watch_need.go`
- the acceptance tests above
- `docs/guides/session-watcher.md` note that reviews carry a host-attested
  wait

### Phase 6: bunki

- **Integrations button.** It can land first.
- **Row field.** This adds the `session_role` field and the `review` block
  in `schema/bunki.task-list.v1.json`, the core listing and
  `ui/src/types.ts`. It needs niwa Phase 1.
- **Review view.** This adds the draft panel through `niwarun.WatchDraft`,
  which needs niwa Phase 3, and discard through `niwarun.WatchDiscard`,
  which needs niwa Phase 4. Each runner gets its readonlycheck shape.
- **Label and filter.** These are blocked on bunki's window-mode and
  window-waits builds (bunki#176 and bunki#179).
- **Needs read.** It needs niwa Phase 5.

## Security Considerations

**Untrusted text reaches new readers.**

- *The pull request title.* It comes from the forge. `watch.CleanTitle`
  runs on it before it is saved. The cleaner deletes escape sequences whole
  and removes C0 and C1 controls, bidi marks and zero-width characters,
  then cuts the text to 1024 bytes. The same title appears in the listing,
  the draft document and discard's confirmation prompt. Display sanitizing
  runs again when it is printed.
- *The draft.* The contained review session writes it, in a directory that
  session can change, so its content and its path are as untrusted as the
  pull request. `niwa watch draft` resolves every path component beneath
  the instance without following a link. It opens non-blocking, requires a
  regular file on the open handle, reads at most 1 MiB from that handle,
  and cleans the text with `watch.CleanDraft`. A swapped directory, a FIFO
  or a file replaced between check and read gets nothing. bunki renders
  the draft as plain text, labelled as written by the review.
- *The URL.* `review.url` is shown only when it is the `https://` forge
  URL of the record's own owner, repo and number. Otherwise the row
  carries the URL niwa builds from those three.
- *The record's koto names.* niwa and bunki both use `review.koto_session`
  only when it is exactly `anchor-<the record's own session id>` and the
  id is a UUID. A tampered record therefore can't point any koto write,
  withdraw or clear, or bunki's needs read, at another session.

**koto writes are host-only.** Every need and wait write goes through the
fixed runner: an absolute binary, an environment of `HOME`, `KOTO_HOME` and
`KOTO_WORKFLOWS_DIR`, and no `KOTO_ANCHOR`. The review sandbox has no koto
binary or store path, and it denies the workspace's `.niwa/` and
`~/.niwa/`. An acceptance test checks all three from inside a staged
review, so the review can't raise, settle, withdraw or rewrite its own
needs or wait, or reach any review's record. niwa opens the anchor at the
first pass with a session id. If another writer opened the anchor first
with a different observed key, niwa raises nothing and says so. Needs carry
structural fields only: the handle, `owner/repo#n`, the drafted commit and
a `sha256:` digest. No title or draft text enters koto's store.

**Bounds.** The review lane keeps at most two needs open and raises at most
one per pass. A changing draft therefore can't grow the needs list. When
koto refuses one more open need for the person (20 in koto 0.58.0), the
pass raises nothing and the row reads `unavailable` with `too-many-needs`.

**The host attestation is a promise niwa keeps.** Recording the wait with
`--ended-by-host niwa` tells every koto reader to trust it as armed. niwa
keeps the promise two ways. Every niwa-started turn to a review goes
through `retaskCore`, whose review guard refuses any caller kind but a
follow-up, a continuation and the wake, and each of those three clears the
wait in its PreDeliver, last before the turn under the instance lock; a
failed clear refuses the turn. The settled-need wake delivers through
`retaskCore` too. Every pass also clears the wait of a review it finds working, which
covers a turn a person types into the session.

**Gates and authority.** A review follow-up and a review discard go through
the gate operations that already hold `retask` and `watch discard`. The
draft reader is a read under the same gate as `niwa sessions`.

**The reap fails closed.** An unreadable staged record, or a `watch`
mapping whose record is missing, keeps the instance. The keep moves onto
the staged record before any `watch` mapping is written.

**A review is never dispatched.** Its mapping's origin is `watch`, and
`bindSession` reads it as not dispatched (reason `watch-mapping`), so it
gets no grant. `instance from-hook` never replaces a `watch` mapping.
Staging replaces only a mapping with no origin, never a `dispatch` one.

**Actions stay inside containment.** A follow-up runs under the instance
lock. It refuses a working session, and it refuses when the launch options
or settings have changed from the digests recorded at staging, so the
resumed session runs as it was contained. Discard is a fixed list of probed
steps, run one review at a time. It checks for unpushed work first, never
forces, and withdraws needs before removing anything.

**Versions.** The need path runs only on a koto at or above
`KotoReviewNeedMinVersion`, and decoders accept only `v: 1`. bunki gains two
exact argv shapes in readonlycheck and nothing broader.

**Residual risk.**

- A draft can carry persuasive text meant to steer the person, and no
  filter removes that. The label says who wrote it.
- A turn a person types into a review reads armed until the next pass
  finds it working and clears the wait: at most one pass interval, 5
  minutes at the default schedule. This bound is accepted, and niwa adds no
  signal beyond the pass to shorten it. A future niwa path that sends a
  turn without `retaskCore` would read armed the same way. The caller-kind
  test catches a new kind inside the core, but not a path that bypasses
  it, so reviewers of turn-delivery changes should check for the clear.
- koto trusts `--ended-by-host` as niwa's word and doesn't check it. That
  contract belongs to koto#1028 and its release, which this design depends
  on. It is raised with the lane that owns that change, not settled here.

## Consequences

### Positive

- **One source for a review row.** Every review fact has one writer, the
  watch pass, and one store, the staged record. The listing and bunki can't
  disagree with each other.
- **Wake support without new machinery.** The wake reads a review the way
  it reads any session niwa starts: a mapping, a reap key and one wait on
  the session's own anchor, trusted through koto's host attestation.
- **Actions keep containment.** Follow-up and discard reuse the
  continuation's checks and the existing teardown, so neither loosens it.
- **#1211 is closed** as a side effect of the `watch` origin.

### Negative

- **The need work waits on koto.** Phase 5 can't ship until koto releases
  `koto wait` and koto#1028. Until then, reviews list with `need`
  `unavailable`.
- **niwa owns the wait while a turn runs.** If niwa skips the clear before
  a turn, a working review reads armed.
- **The staged record grows.** It now holds koto state that koto also
  holds, and the two can drift after a crash.
- **bunki's label and filter wait on two other builds**, so its half lands
  in pieces.

### Mitigations

- `KotoReviewNeedMinVersion` keeps the need path off on older koto, and the
  row says why, so Phases 1 to 4 ship without koto.
- The clear sits in one function every review caller's PreDeliver runs,
  and `retaskCore`'s review guard refuses every other caller kind against
  a review. A test drives that function with each caller kind `retask.go`
  defines, and functional scenarios check the clear comes before a
  follow-up's and a continuation's turn.
- Every pass reads koto first and reconciles the record from it, with
  `pending_raise` adopting a need raised just before a crash.
- The bunki row field and Integrations button don't touch the window files,
  so they go first.
