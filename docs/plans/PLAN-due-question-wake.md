---
schema: plan/v1
status: Active
execution_mode: coordinated
split_mode_source: intent
split_rationale: |
  Hard Constraint. The work lands in three repositories in order: koto's due
  field and came_due kind must be released before niwa's due step and
  shirabe's raise flag and carry-on can read or write them, and niwa's
  `niwa due check` must be released before shirabe's raise flag can call it.
tracking_level: none
upstream: docs/designs/DESIGN-due-question-wake.md
milestone: "Due-question wake"
issue_count: 13
---

# PLAN: Due-question wake

## Status

Active

## Scope Summary

A question a session raises through koto can carry a due condition (a UTC
minute, a merged pull request, an existing tag). niwa's scheduled pass
evaluates open due questions and wakes the holding review session once, and
leaves a notice for a dispatched session that the session observer acts on.
This plan also builds the observer's due path (Issues 11 to 13) as a
`due-wake` request on the observer's existing act, after the
orphan-decision-return work (niwa#786) and the stopped-session work
(niwa#740) land; the session-watch lane reviews each of those issues'
pull requests.

## Decomposition Strategy

**Horizontal, one pull request per issue.** The work lands in three
repositories in a fixed order (koto's record shape first, niwa's checker
before shirabe's raise flag), so each repository's layer is built fully
against the interfaces the design fixes; a walking skeleton across three
release trains would ship stubs nobody can call. Inside niwa the items go
grammar and anchor, shared deferral facts, evaluator and store, due step,
review wake, then the guide, then the observer's act, its decision and its
keep rule. The first end-to-end evidence against a real koto comes in
Issue 6, the review wake's scenarios in Issue 7, and the dispatched
wake's in Issue 12.

## Issue Outlines

### Issue 1: feat(decisions): add the due field and the came_due kind

**Repo**: tsukumogami/koto
**Group**: default

**Goal**: Let an escalate question carry an optional `due` condition in a
closed grammar, and add a `came_due` lifecycle kind that another session can
record, so later work can store, list and act on due questions.

**Acceptance Criteria**:
- [ ] An escalate decision recorded with `due` set to each of `time:2026-12-19T09:00Z`, `merged:owner/repo#123` and `tag:owner/repo@v1.2.0` is accepted, and the value is stored on the question's own record (test per kind).
- [ ] `koto decisions open --at <session-or-anchor> --format v1` prints the `due` field for a question that has one and prints no `due` for a question raised without one, and prints each question's raise time, which niwa uses to order the per-session cap; a question raised with no `due` records and lists exactly as before (PRD AC5).
- [ ] Recording is refused, and no decision is written, for each of: an unknown kind (`release:o/r@v1`), a time with text after the minute, a `merged` value given as a URL, a value containing a shell command, a missing or extra field for the kind, and a second condition in one value; each refusal names the condition and the reason (PRD AC9, the cases koto can decide without the workspace).
- [ ] The grammar's limits are enforced and tested: owner and repository match `[A-Za-z0-9][A-Za-z0-9._-]{0,99}` and are never `.` or `..`; a tag is at most 200 characters from `[A-Za-z0-9._/+-]` with no `..`, no leading or trailing `/`, no `//` and no trailing `.lock`; a merged number is a positive decimal integer.
- [ ] A `time` value more than 90 days after the recording time is refused as malformed; a time in the past is accepted (PRD AC8).
- [ ] A `came_due` lifecycle event aimed at `<session>/<id>`, with the condition as its reason, is recorded by a session other than the question's raiser, the same way `moot` is (test with two sessions).
- [ ] Recording `came_due` on a question that already has one is refused as a duplicate with a distinct, documented refusal that a caller can tell apart from other failures; the question keeps exactly one `came_due` event.
- [ ] `koto decisions open` still lists a question that has a `came_due` event as open (the event is not an answer, settlement or withdrawal), and shows that the event is present.
- [ ] `koto decisions history` shows the `came_due` event with its reason, in order with the question's other events.
- [ ] Existing decision, lifecycle and listing tests pass unchanged, and the koto release that first carries the `due` field is identifiable from `koto version`, so niwa and shirabe can compare against it.

**Dependencies**: None

### Gate: koto-release

**After**: Issue 1
**Before**: Issue 6, Issue 9, Issue 10
**Condition**: a koto release carrying the `due` field and the `came_due` kind is published, and the minimum koto version niwa and shirabe check names it.

### Issue 2: feat(due): add the condition grammar and niwa due check

**Repo**: tsukumogami/niwa
**Group**: default

**Goal**: Add the due-condition grammar and workspace-repository check in
`internal/due`, and a `niwa due check <condition>` command that exits 0 or
exits 1 with one reason word.

**Acceptance Criteria**:
- [ ] `due.Parse` accepts `time:<YYYY-MM-DDTHH:MMZ>`, `merged:<owner>/<repo>#<number>` and `tag:<owner>/<repo>@<tag>` and returns a `Condition` with the matching `Kind` and fields; a table test covers one valid case per kind.
- [ ] `Parse` returns an unknown-kind error for a fourth kind such as `release:...`, and a malformed error for a time with text after the minute, a merged condition given as a URL, a condition containing a shell command, and two conditions in one string (PRD AC9).
- [ ] Owner and repository must match `[A-Za-z0-9][A-Za-z0-9._-]{0,99}` and may not be `.` or `..`; a tag is at most 200 characters from `[A-Za-z0-9._/+-]` with no `..`, no leading or trailing `/`, no `//` and no trailing `.lock`. A table test with hostile inputs (traversal, spaces, control characters, over-length values) asserts each is malformed.
- [ ] `due.CheckHorizon(c, now)` returns a malformed error for a time condition more than 90 days after `now`, accepts one at or under 90 days and a time in the past, and `niwa due check` calls it with the current clock (PRD AC8, AC9); the test uses an injected clock.
- [ ] `due.CheckWorkspace(c, repos)` compares owner/repo to the configured repositories case-insensitively and returns an outside-workspace error for a merged or tag condition naming any other repository (PRD AC9); a time condition always passes.
- [ ] `niwa due check <condition>` exits 0 with nothing on stdout or stderr for a valid in-workspace condition, and exits 1 with exactly one of `unknown-kind`, `malformed` or `outside-workspace` as the only line on stderr and nothing on stdout for the refused cases; a test captures both streams for each case.
- [ ] The command reads the workspace's configured repositories from the current instance or workspace config, and a condition naming a repository outside it is refused with `outside-workspace` even when the grammar is valid.
- [ ] A `@critical` Gherkin scenario in `test/functional/features/` runs the compiled binary against `niwa due check` for one accepted condition per kind and one refusal per reason word, checking exit codes and the reason word.
- [ ] The reason words and the command appear in `internal/clidoc` and the CLI help where the page test there requires them, and `go vet ./...` and `go test ./...` pass.

**Dependencies**: None

### Gate: niwa-release

**After**: Issue 2
**Before**: Issue 9
**Condition**: a niwa release carrying `niwa due check` is published.

### Issue 3: test(watch): pin the koto anchor of staged review sessions

**Repo**: tsukumogami/niwa
**Group**: default

**Goal**: Verify, and pin with tests, that questions a staged review
session raises list under `koto decisions open --at anchor-<session id>`
with the id the staged review record holds. koto's start hook creates
`anchor-<sid>` for every agent session, and that is the only mechanism:
niwa sets nothing for it. A session's koto origin is its dispatcher
record, and `KOTO_DISPATCHER_*` in a launch environment names the
session's parent, so niwa must never point it at the session's own
anchor (that would make the session its own dispatcher), and it can't
anyway, since watch learns the review session's id only after launch.

**Acceptance Criteria**:
- [ ] A live check against the released koto and a real Claude Code (not `claudestub`, whose `koto.sh` fakes an anchor for every session and so would pass either way) stages a review session, has a koto session started inside it raise a question, and finds the question under `koto decisions open --at anchor-<sid>`, where `sid` is the id the staged review record holds and the name passes `config.ValidKotoSessionName`; `docs/guides/watch-scheduling.md` records the koto and Claude Code versions it last passed on, as the other live checks do. A unit test covers the id match and name rule against the stub.
- [ ] The anchor name is built with the same rule dispatch uses (`anchor-` plus a session id that passes `workspace.ValidSessionID`), through one shared helper this issue extracts from dispatch (Issue 6's `--at` argument then calls it rather than a second copy of the string); a test shows the helper and dispatch's existing value agree for the same id, and an id that fails `ValidSessionID` produces no anchor name.
- [ ] niwa never sets `KOTO_DISPATCHER_*` for a review launch to the review session's own anchor and adds no origin write: a test of the review launch's environment shows no dispatcher variable naming `anchor-<its own sid>`, and the existing dispatch koto-dispatcher tests pass unchanged.
- [ ] The anchor survives a continuation on a new pull request head and a `niwa resume` of a destroyed and restored review session, because both keep the session id: a test stages, continues (and separately restores) and shows the staged record's id unchanged, which is all the due step reads.
- [ ] The scheduled pass runs no koto for the anchor: nothing here calls `lookKoto` or `correctKotoDispatcher` from `niwa watch`. A test runs a scheduled staging pass with a recording fake on PATH and shows no koto exec. The only koto the pass runs is Issue 6's pinned and checked one.
- [ ] If the scenario above finds the start hook doesn't create the anchor for a review session, this issue stops and the design's review half goes back for review rather than adding a write of its own.
- [ ] `go vet ./...` and `go test ./internal/cli/...` pass.

**Dependencies**: None

### Issue 4: refactor(observe): share deferral facts with the scheduled pass

**Repo**: tsukumogami/niwa
**Group**: default
**Reviewer**: the session-watch lane reviews this issue's pull request, since it changes `internal/observe`.

**Goal**: Move the observer's deferral fact gathering into one
`internal/cli` helper that both the observer and the scheduled pass call,
and add a pure `DueDeferral` function in `internal/observe` over those
facts, with `Decide`'s table and behavior unchanged.

**Acceptance Criteria**:
- [ ] `observe.DueDeferral(in DueDeferralInput)` is a pure function over facts gathered by one `internal/cli` helper that both the scheduled pass and the observer call (the shared piece is the stateless reads: the facts document, hold record, daemon state and runner listing; neither path calls `observe.Classify` through it. For a review session the dialog fact comes from the listing row's waiting field alone, any waiting row giving `waiting-on-person`, since a one-shot pass has no earlier transcript size to confirm a prompt by growth; a test shows a review session on a permission prompt deferred `waiting-on-person`. For a dispatched session the observer fills the dialog and running-turn facts from the watcher's own pass class), and returns the first word of the design's closed due-deferral set that applies, or none: the existing `*-unreadable` words, `person-active`, `waiting-on-person`, `running-turn`, `held` and `daemon-down`, with `SessionKind` as a new type and no import of `internal/due`; it takes no armed state (an unarmed host is the observer's `would-act`, not a deferral) and reads no limit state, since `CheckLimits` runs after it; a table test covers each word, and a test shows a session started with `--interactive` gets no due deferral from those facts.
- [ ] The observer reaches that helper through a new `Config.DueFacts(m Marker) DueFacts` (person activity, hold record and daemon state, each a `Fact` so unreadable is carried; main's `SessionFacts` is left unchanged), which `internal/cli` fills from the shared helper; the dialog and running-turn facts come from the watcher's pass class (see below). Issue 12 calls it; a test with a fake `Config` covers each fact read and unreadable.
- [ ] The observer's `Decide` keeps its own table, order and outputs and its own `Reading`; the shared pieces are the stateless reads and the `*-unreadable` words, not the table or the classification. A test shows `Decide` still acts on a session standing on a dialog, which `DueDeferral` defers.
- [ ] Only the words `DueDeferral` returns that main lacks are added here, as `decisionReasons` rows after the `nobody-there` row (so `Decide`'s own coverage loop, which stops there, needs no edit), each with its meaning: `leave` for `waiting-on-person`, `running-turn` and `daemon-down`; `cant-tell` for `listing-unreadable` (runner listing or transcript) and `daemon-unreadable`. `DueDeferral`'s unreadable words are exactly these two plus main's `activity-unreadable` and `hold-unreadable`, one per fact, tested per fact. Where niwa#740 has already landed one of them (it uses `waiting-on-person` as a cause word), its row is reused with no second copy. The `held` row's meaning is widened from a held dialog to any hold record. The observer-only words are added by Issue 11, except `act-pending`, which Issue 7 adds, so that by Issue 11 every word the due path can record has a row with the decision the design's word table gives it (Issue 11 walks them all). The rendered reason table in `docs/guides/session-watcher.md` grows by those rows and `TestDecisionTablesNameEveryConstant` passes.
- [ ] Every existing test in `internal/observe` and every functional scenario touching the observer passes without any edit to the test files.
- [ ] Called with the review kind and the dispatched kind on the same facts, the function returns the same word, except that the staging-continued flag (review only) gives `running-turn`, checked first, ahead of every unreadable row, so a caller that sets it may leave the other facts unread; a test sets the flag with every other fact unread and gets `running-turn`, and a test covers both kinds, including a review session with no deferral condition returning none.
- [ ] A table-driven test puts a session in each of the other five states in turn (person typed 29 minutes ago, standing on a dialog, turn or background task running, hold record present, daemon not running) and asserts the matching reason word, for both kinds (supports PRD AC12).
- [ ] A person last active 31 minutes ago, with no other condition, yields no deferral reason.
- [ ] When a source can't be read, the function reports that distinctly from "no reason", as the observer does today, and a test asserts the observer's existing cannot-tell decision is unchanged.
- [ ] The existing reason words the observer's decision line and the guide table print are unchanged; only the new rows are added.
- [ ] `go vet ./...` and `go test ./...` pass.

**Dependencies**: None

### Issue 5: feat(due): add the evaluator, due store and GitHub reads

**Repo**: tsukumogami/niwa
**Group**: default

**Goal**: Add the due evaluator, the GitHub reads it uses and the
per-workspace due store, so a later item can drive them from the scheduled
pass and the review wake.

**Acceptance Criteria**:
- [ ] `internal/due` has an `Evaluator` with `Clock`, `GitHub` (the `Reader` interface), `Repos` and `Budget` fields, and `Evaluate` returns one of the design's four results, `met`, `not-met`, `cant-be-met` or `unreadable`, with a reason word; a condition outside the workspace or past the horizon is `unreadable` with the reason word `outside-workspace` or `over-horizon` and is never read. Table tests drive it with a controlled clock and a fake reader.
- [ ] A time condition is `met` when the clock reads that minute or later, including a time an hour in the past (PRD AC8), and `not-met` a day ahead (PRD AC3).
- [ ] A condition naming a repository outside `Repos` (compared case-insensitively) yields `outside-workspace` and the fake reader records zero calls for it.
- [ ] A merged condition is `met` for a merged pull request, `not-met` for an open one, and `cant-be-met` for one closed without merging; the same condition becomes `met` once the fake reports it merged after a reopen (PRD AC11).
- [ ] A tag whose `TagRef` returns not found is `not-met` only when `RepoReadable` succeeded for that repository on the same pass, and `unreadable` otherwise; GitHub unreachable, a rate-limit error and a repository the token can't see each return `unreadable` with a distinct reason word (PRD AC10).
- [ ] `Evaluate` has the design's signature: it takes the covered sessions' due questions (`[]SessionConditions`) and the cursor, and returns one `Outcome` per question (`Result`, reason word, `Skipped`) and the next cursor; the round-robin and the cursor's meaning live in `internal/due`, and the due step only reads and writes the cursor through `Store.Cursor` and `SetCursor`.
- [ ] A condition whose read the budget refuses is not evaluated: `Evaluate` returns no `Result` for it and reports it to its caller as budget-skipped (the `Outcome`'s `Skipped bool` beside the result, not a fifth result), so it is never counted `unreadable`; a test spends the budget and shows the next condition skipped, not unreadable.
- [ ] The evaluator makes at most 50 reads per pass, spends them round-robin across sessions starting after the session where the last pass stopped, and takes the oldest question first within a session; the cursor is kept in the due store under its trust rules. A two-pass test exhausts the budget on early sessions in pass 1 and shows pass 2 starts at the next session; a read of one condition is cached for the rest of the pass.
- [ ] The GitHub client in `internal/github` has `PullState`, `RepoReadable` and `TagRef` calls that percent-encode each path segment and don't follow redirects (a 3xx answer is `unreadable`); a test with hostile owner, repository and tag values asserts the final request path, and a redirecting test server shows no second request is made.
- [ ] `Store.Notices(sid)` returns `[]Notice{Identity, LeftAt}` sorted by `left_at`, oldest first, ties by identity; it decodes each body strictly and refuses (untrusted) a file whose `session_id` or `question` disagrees with its path. A test plants three notices whose directory order differs from their `left_at` order and shows them returned oldest first, and a test with a mismatched `question` shows the read refused.
- [ ] `Store.Claims()` walks `woken/` and returns each record's identity, `session_id`, `kind`, `by` and `confirmed_at` (zero when unconfirmed), and `Store.Reports()` walks `reported/`; each entry's name passes the identity check and its body decodes strictly, or the call fails untrusted. A test plants a confirmed claim, an unconfirmed one, a report and a bad-name entry and shows the three read back and the bad name refused.
- [ ] The store at `~/.niwa/w-<key>/due/` holds notices, `covered/` stamps, woken records, reported records, the read cursor and `ran.json` (written by `MarkRan`, read by `Ran`, with a test for each), each with the schema value and fields the design's formats table fixes, and nothing else (no `held/` directory, which would collide in name with the hold record at `<root>/.niwa-launch/held/<sid>.json`, and no wake ledger); files are written atomically at 0600, subdirectories pass the same trust check as the store, files are opened with `O_NOFOLLOW`, and reads refuse symlinks, other owners, group or world bits and oversized files, each with a test. A session id that fails `workspace.ValidSessionID` never becomes a path.
- [ ] `MarkReported`, `Reported` and `ClearReported` keep one `reported/<qid>.json` per question with reason `cant-be-met` or `holder-gone`; `ClearReported` treats a missing file as success.
- [ ] `LeaveNotice` is an exclusive create that returns whether it created the file: a second call for the same session and question leaves the first file byte for byte, including `left_at`, and returns `created: false`; a test calls it twice with different times and shows the first `left_at` kept.
- [ ] `LeaveNotice` writes a file holding exactly `{schema, session_id, question, left_at}` and `StampCovered` one at `covered/<sid>.json` holding exactly `{schema, session_id, checked_at, holds_due}`; a test with hostile question text and paths in the input shows none of it in either file.
- [ ] File names for a question identity are lowercase unpadded base32 and round-trip, so two identities never share a file; an identity is a koto session name from letters, digits, `.`, `_` and `-`, a `/` and a twelve-digit decision id, at most 150 characters, and a test writes and reads a 150-character identity's files without passing the 255-byte name limit; an identity outside that set (a `~`, a 151-character identity, a non-numeric decision id, a session name that starts with `-` or is `.` or `..`) is refused and never becomes a path, and a claim whose stored `question` differs from the identity its name decodes to is treated as untrusted.
- [ ] `Claim` uses an exclusive create: of two concurrent claims for one identity exactly one returns true, and `Woken` is true afterward; `Confirm` sets `confirmed_at`, a claim left without it reads as started and not confirmed (PRD AC15), `Release` removes a claim only when called before delivery, and `Prune` removes a claim only for an identity the caller reports closed. `CopyTold` writes a `woken/<qid>` record with `kind: dispatched`, `by: observe` and `confirmed_at` set, and leaves an existing record unchanged.
- [ ] `Notices` returns only validated identities, `RemoveNotice` treats an already-missing file as success, and two sessions' notices stay separate.
- [ ] The trust check on the due directory (owned by the user, mode 0700, not a symlink) fails closed with `store-untrusted`: with a wrong mode, a wrong owner or a symlinked directory, a test shows nothing is read from it or written to it.

**Dependencies**: Blocked by <<ISSUE:2>>

### Issue 6: feat(watch): add the due step to the scheduled pass

**Repo**: tsukumogami/niwa
**Group**: default

**Goal**: Add a due step to the scheduled `niwa watch --once` pass that finds
each covered session's due questions within a 30-second deadline, records
`came_due` once per question, leaves notices and `covered/` stamps for dispatched
sessions, and reports counts and reason words in `watch-status.json`. This
issue builds the koto adapter (`Probe`, `OpenQuestions`, `CameDue`, `Closed`) the design's
`Koto` interface names.

**Acceptance Criteria**:
- [ ] The due step runs only on a `--scheduled` pass, after its staging and continuation work, and only while the pass lock is held; a hand-run `niwa watch --once` without `--scheduled` runs no due step; a pass started while another holds the lock runs no due step (PRD AC15). A test with a hanging koto fake shows the step ends within 35 seconds of starting and a newly requested review is still staged in the same pass; the status records `timeout`, and a koto fake that exits with an error gives `koto-error` (PRD AC21).
- [ ] koto is pinned as an optional binary, not appended to `scheduledBinaries`: `niwa watch schedule install` records koto's resolved path when koto is present, each pass checks that entry with `watch.CheckBinary` and execs the checked, symlink-resolved real path (never the PATH name or the symlink; a recording fake koto test shows the resolved path in argv[0]), and the koto child gets no GitHub token in its environment. The status records `koto-absent` and the pass completes with its prior outcome for each of: an install record with no koto entry (an install made before this change), koto missing, a koto whose real path no longer matches the record, and a koto that fails `CheckBinary`'s owner or mode rule (group-writable, or in a directory another user owns); a koto below the version constant in `internal/due` records `koto-too-old` (PRD AC22). A test per case, a test that an existing install's preflight still passes unchanged, and a test that runs a pass with `GITHUB_TOKEN` and `GH_TOKEN` both set against a fake koto that records its environment and finds neither, and that then finds the sentinel token value in no store, status or record file the pass wrote.
- [ ] The koto adapter refuses an identity or session id that starts with `-` (the guarantee), and also passes positional values after `--`; a test feeds a fake listing with identities `-x/123456789012` and `--help/123456789012` and shows both refused and never placed in koto's argv. A `covered/` entry is used for `--at anchor-<sid>` only when its file name passes `workspace.ValidSessionID` and matches the stamp's `session_id`; a test plants `covered/-x.json`, a name that fails `ValidSessionID`, and a stamp whose `session_id` disagrees with its file name, and shows none reaching koto or a path.
- [ ] niwa wakes only on its own evaluation of a condition, never because a `came_due` event exists: a test has a second session record `came_due` on a question whose time condition is a day ahead, and on one whose merged condition names a pull request the fake reports open; one scheduled pass leaves no notice, takes no `woken/` claim, sends no review wake and adds no `due.items` entry for either, and each is woken only once its condition reads met.
- [ ] For each covered session (staged review records, dispatched sessions whose watched markers name this workspace, and sessions whose `covered/` stamp says they hold a question with a due condition, so a dropped marker doesn't lose its holder), the step lists open questions at `anchor-<sid>` and keeps only those with a `due` field; a question whose identity falls outside the design's set is reported `unreadable` with reason `bad-identity` and never evaluated. On every pass it writes each covered dispatched session's `covered/` stamp with `holds_due` true when any question still counts (open, with a due condition and no `woken/` record; for a gone holder also no `holder-gone` record), whether or not one has come due; a test with a condition months away shows the stamp true and no notice. A question with no condition is never evaluated or woken (PRD AC5). Sessions started by hand or in another workspace get no notice and no wake (PRD AC26).
- [ ] A question with an existing `woken/<qid>` record is skipped. A question found due gets `came_due` recorded once: a second pass over a still-deferred question records no second event, and the result is `recorded=false` both when koto already shows the event and when koto refuses it as a duplicate. A test asserts exactly one recording `CameDue` call across three passes.
- [ ] For a dispatched session, a due question produces `notices/<sid>/<qid>.json` and updates `covered/<sid>.json`, both through the store's validated writes. `notices_left` counts only notices `LeaveNotice` reports created; a two-pass test over one still-due, unwoken question shows the notice's `left_at` unchanged and `notices_left` 1 on the first pass and 0 on the second. A question not yet due (for example one day ahead) leaves no notice and no wake record (PRD AC3).
- [ ] A notice is removed when its question has closed (PRD AC4, AC23) or its holder is gone, and the removal succeeds if the file is already gone. A holder gone (a review session whose instance directory is confirmed absent or whose three-way job reading is `absent`, tested with the instance present and the job entry absent, or a covered dispatched session the runner no longer lists, whether or not a live marker names it, read positively with a three-way job reading (`present`, `absent`, `unknown`), `internal/jobstate.Presence` and `ReadPresence` with #786's signature, that this issue adds unless niwa#786's `jobstate.ReadPresence` has landed, in which case it uses that; main's `jobEntryGone` can't tell a listed session from an unreadable listing; an `unknown` reading defers with `jobs-unreadable` and changes no `reported/`, `covered/` or notice state, tested) gets a `holder-gone` reported record for each question on the pass that finds it due, is counted on that pass only, has no notice left, and its `covered/` stamp stays `holds_due: true` while any question still counts (open, with a due condition, no `woken/` record, no `holder-gone` record; a `cant-be-met` record doesn't stop it counting), then goes false; a test with a question woken (its dispatched `woken/` record planted through the store, since the pass's copy of `told` arrives in Issue 11) and its session then gone, the question still open, shows the stamp false on the next pass; a test runs three passes over each kind; a test moves a dispatched session's marker to a new id as niwa#740's bring-back does, with the old id's job entry reading `absent`, and shows the old anchor's due question named `holder-gone`, with no notice and no wake (the known limitation); and a test with a session gone before its future time condition shows it reported only on the first pass after that time; a gone holder's question raised more than 90 days ago is reported `holder-gone` whether or not it came due, tested with a merged condition on a pull request that stays open (PRD AC13).
- [ ] A `woken/<qid>` record is pruned only after its question has read closed for 7 days, or when the history read reports the raiser's session gone, and a record for a question still open is kept, so a question is never woken twice; a test covers both. The records are found through Issue 5's `Store.Claims()` and `Store.Reports()` (a closed question is no longer in the open listing), and `lost` counts claims with a zero `confirmed_at`. Only a positive close counts: the adapter's `Closed` reads `koto decisions history` for the identity and answers true only from the document's own resolution (`open: false` with a non-null `answer` or `closed_by`), never from its entries' outcome words, and only when the question is also absent from the same pass's open listing at its anchor. The first closed reading stamps `closed_seen_at` through `Store.MarkClosedSeen`, a later open reading clears it, and the prune waits 7 days from the stamp. Tests: an `answered` entry from a session that isn't the addressee (koto lists it as not counting) leaves the record unstamped and causes no second wake; a question read closed, then reopened by a readdress within the window, keeps its record and isn't woken again; a record stamped 7 days ago is pruned; and a history read whose resolution is closed while the open listing still shows the question stamps nothing. The same `Closed` reading is the only "question closed" for removing a notice, clearing a `reported/` record and ending a `lost` count, and its reads run inside the step's 30-second deadline (a read cut off by the deadline is not a close). Absence from `koto decisions open --at anchor-<sid>` is never a close. Tests show an empty listing, a missing anchor and a koto error each leave every `woken/` record in place, followed by a pass where the question lists open again and nothing is woken.
- [ ] At most 10 questions with a due condition per session are evaluated, ordered by koto's raise time with ties broken by identity and counted after dropping questions with a `woken/` record or a `holder-gone` record; the rest report `over-cap`, a test with ten woken-open questions shows an eleventh still evaluated, and a test with a gone session holding twelve open questions shows the stamp false once all twelve are reported (the 90-day naming runs before the cap), and a test with questions from two koto sessions under one anchor shows the order is by raise time, not decision id. With `[watch] due_questions = false` the step records `disabled` and reads nothing, and a test confirms no koto call is made.
- [ ] An untrusted due directory (wrong owner, mode other than 0700, or a symlink) ends the step with `store-untrusted` before any read or write in it. A test covers each of the three cases.
- [ ] Each condition Issue 5's evaluator skipped for budget is an item with outcome `waiting` and reason `budget`, never `unreadable`; a test with a budget of 1 over two conditions shows one item `waiting`/`budget` and the second read first on the next pass.
- [ ] Every due step that ends `complete` or `timeout` rewrites `ran.json` (`{schema, at}`) in the due store, whatever it read, through Issue 5's `Store.MarkRan`; a test with time conditions only (no GitHub read, no budget spent) shows `ran.json` written on each pass, and one ending `koto-error` shows it not written.
- [ ] `watch-status.json` gains the `due` object with exactly the fields the design's formats table names (`ended`, the counts, `deferred` by reason word and `items`), and `niwa watch status` prints them (PRD AC19); an unreadable item carries `unreachable`, `rate-limited`, `not-visible`, `outside-workspace` or `over-horizon` as its reason (PRD AC10). A claimed-but-unconfirmed review wake counts as lost on every pass until its question closes; a test shows the count on three consecutive passes and its removal after the question closes.
- [ ] Unreadable and cant-be-met conditions leave the question not due and name the condition and reason in the status; cant-be-met is reported once through a `reported/` record and not repeated on later passes, and the record is cleared when the condition next reads otherwise, so a reopened then closed pull request is reported again and a reopened then merged one wakes (PRD AC10, AC11).
- [ ] A `@critical` functional scenario against a real koto at the released version records a question with a past time condition at a session's anchor, runs one scheduled pass, and finds the `came_due` event in `koto decisions history` and the count in `niwa watch status`.
- [ ] `go vet ./...` and `go test ./...` pass, and the new step adds no resident process or timer (PRD AC20).

**Dependencies**: Blocked by <<ISSUE:1>>, <<ISSUE:3>>, <<ISSUE:5>>

### Issue 7: feat(watch): wake review sessions on due questions

**Repo**: tsukumogami/niwa
**Group**: default
**Reviewer**: the session-watch lane reviews this issue's pull request, since it writes the observer's limit files and changes the observer pass's locking.

**Goal**: Wake a staged review session from the scheduled pass when its
question is found due, exactly once, through the existing continuation path,
with functional scenarios proving the wake, the not-due case and the
closed-early case. Because the scheduled pass and the observer now share
the limit files, this issue also carries the observer-side change in
`internal/observe/watcher.go` and `actor.go`: one try-lock per session per
pass, holds kept through the drop loop, `startAct`'s re-read under
`host.lock`, and the `act-pending` row.

**Acceptance Criteria**:
- [ ] A review session whose time-condition question has come due is resumed by the first scheduled pass at or after that time, under the same session id, with a prompt naming the question's decision id and the session's anchor; a `@critical` scenario against the released koto proves it (PRD AC1, AC16). A review session whose question carries a `came_due` event recorded by another session, while the condition still reads not met, is not woken; a test covers it.
- [ ] The prompt is fixed wording plus, per question, its decision id and the session's own `anchor-<sid>`; the raising koto session's name never appears, and the task the session receives ends exactly with that prompt (the core's decline block and worktree note, if any, come in front; a test with each present, and one with an unreadable transcript giving the lost-names block, shows the prompt still the exact end). The due continuation reports copy and unconfirmed states through its own status path, never the staging continuation's "staged review is halted" report, since it never halts the record. A unit test with instruction-like text in the question, in the raising koto session's name, and in a pull request title and body shows none of it anywhere in the task (PRD AC17), and a test asserts `watch-status.json` carries none of that text either.
- [ ] The `woken/<qid>` claim is created with an exclusive create before delivery, `confirmed_at` is set after delivery, and a record with no `confirmed_at` is never retried by a later pass; a test that kills the pass between claim and delivery shows the next pass sends nothing and the record reads started-not-confirmed (PRD AC15).
- [ ] A due continuation makes no `GetPullHead` call and no clone fetch, writes no pending marker, and changes only `SettingsDigest` in the staged record; a staged record with `ContinuationHalted` set is reported `refused` with reason `halted` and gets no claim; any refusal from the continuation's `preStop` or `preWake` (`watch_continue.go`) checks releases the claims, adds no attempt and no delivered wake, and reports the item `refused` with the core's reason; a copy-started or unconfirmed due wake keeps its claim, counts `lost` and leaves the staged record unhalted. A test covers each rule (PRD AC28 for the halted case).
- [ ] The 30-second deadline gates the start of each wake: with a clock past the deadline no new claim is taken and the question's item gets outcome `deferred` with reason `timeout` (counted in `deferred`, and given its own item-level line in Issue 8's guide beside the `ended` value), and a wake claimed before the deadline completes under the retask core's bounds and is not counted `lost`; a test with an injected clock covers both (PRD R21).
- [ ] A review wake runs in the design's one order: deferral list, then the `halted` check (no act), then `CheckLimits` and the append to `acts` under both locks, then the `woken/` claims, then the retask core. A wake the core refuses with nothing stopped and nothing sent (`!Stopped && !Sent`) removes, under `unstick/host.lock`, exactly one `acts` entry with the time it appended, and removes nothing when no entry has that time; a refusal after the core's stop keeps its act. A test seeds one `settings-digest` refusal after the core's stop on a live idle review session (that act is kept), which leaves the session stopped with its job entry, then runs 13 more passes inside an hour, each refused `liveness` by the continuation's `preStop` with nothing stopped, and shows no `host-limit` and `acts` unchanged after the first; a test with the entry already aged out shows no other act's entry removed; a test starts two acts in one pass with equal times, refuses one, and shows exactly one entry removed and `host-limit` still reached at 12; and a test with a refusal after a stop shows its act kept.
- [ ] A claim is removed only when the wake is refused before anything was sent; a failed settings-digest check or a dropped sandbox setting sends nothing, leaves no claim, and the pass status names the question with the continuation's own word for the failed check, as `watch_continue.go` defines them: `settings-digest` or `missing-digest` for a digest that differs or is missing, and `saved-options` (from `CheckReviewSavedOptions`) or `review-settings` (from the gate) for a dropped sandbox setting; a test per case shows its word (PRD AC24).
- [ ] Two questions due for one session on the same pass produce one resume naming both decision ids, two wake records, one host act and one delivered wake in the session's count (PRD AC14).
- [ ] A review session continued for a new head in the pass's staging loop is not woken for a due question on that pass: the staging loop hands the due step the set of sessions it continued, the due step calls `DueDeferral` with the staging-continued flag set and no fact read, which returns `running-turn`, and the first pass after that turn ends resumes it once with the due prompt; a test that stubs the runner listing and transcript as idle for that session shows no pass resumes it twice and the staging outcome is unchanged (PRD AC25).
- [ ] A review wake is deferred, with the closed-set reason word in the pass status and no claim written, for each of: a person typed within 30 minutes, a dialog (read from the listing row's waiting field), a running turn or background task, a hold record, and the daemon down; it is delivered once after the state clears (PRD AC12). The shared deferral function is called with the review kind.
- [ ] The "observer not allowed to act on this host" reason is not applied to a review session, so a host with the observer unarmed still wakes a due review session.
- [ ] This issue extracts `observe.CheckLimits(now, LimitInput)` from `Decide` unchanged (attempts, then daily, then host, an act in flight counted as one more wake), unless niwa#786 has already extracted the same checks, in which case it uses that function; if #786's `Limits` type exists, this issue extends it with `CountAttempts` rather than adding a second `LimitInput` type; `Decide` calls it, and the observer's own limit tests pass unchanged.
- [ ] A review wake calls `CheckLimits` with attempts off, over the session's `wakes` in `~/.niwa/observer/unstick/<sid>.json` and the host's `acts` in `host.json`: the act enters `acts` at begin and a sent wake adds a `wakes` entry, never an attempt. A wake is deferred with `daily-limit` or `host-limit` when a count is reached, `attempts-unreadable` when the file can't be read, and `timeout` when a lock isn't taken in time. Tests show a review session woken for a fourth and a fifth due question in a day (no `attempts-used`), a session with 6 wakes in 24 hours deferred with `daily-limit` and delivered on the first pass after the earliest ages out, that closing questions does not reset the count, and that 12 host acts in an hour defer a review wake with `host-limit` (PRD AC27).
- [ ] The limit check and the append to `acts` happen inside one hold of `unstick/<sid>.lock` and `unstick/host.lock`, and neither lock is held across a review wake's delivery (the session lock is taken by the callers in `internal/cli`; the retask core takes no `unstick/` lock). On the observer side the session lock is taken in one place, keeping main's drain-before-decide order (`watcher.go:400-441`): the watcher first calls `actor.drain()` (on main only the drain clears `held`, so after it `w.actor.holds(sid)` is true only for a queued or running act); it then takes `unstick/<sid>.lock` with a try-lock through the helper (which returns a hold value) for the union of marker sessions and drained-outcome sessions for which `!w.actor.holds(sid)`, skipping without a try-lock a session the actor still holds (this issue's code writes no line for it; Issue 12 later adds `leave` with `act-pending` for a held session that has due notices); a drained outcome whose try-lock fails is put back with `actor.retain` and no line is written. It then settles every drained outcome it holds the lock for, runs the ledger latch, `disarm` and the single `canAct` computation unchanged, and only then decides in a second loop that reuses the holds. The holds are kept through the finished-marker drop loop (`watcher.go:472-483`), so `RemoveUnstickState` runs under the session's hold, and are released after it. An outcome for a session with no marker is settled under its own hold exactly as main settles it; a test settles an outcome and asserts the session lock is held during `writeState`, and a test asserts it is held during the drop loop's `RemoveUnstickState`. The drop loop skips a finished or gone marker whose session the actor holds or that `startAct` just enqueued (main drops it regardless), leaving it for a later pass under a fresh hold; a test with a gone marker and an act running shows the marker and unstick state kept that pass and dropped on the next. Every pass write for a session (the drain, `startAct`'s `InFlight` write, `due_kept_since`) runs under that hold, never a second descriptor or a second try-lock, and `startAct` takes only `host.lock` under it (the one order everywhere); a test runs a dialog act through the pass with the lock helper in place and shows `InFlight` written and the act started, and a test drains a `ledger-missing` outcome for the last of three sessions and shows no session started an act that pass. A failed try-lock on a session whose slot the actor doesn't hold means a hand-run retask or resume: the session is skipped for the pass with `leave` and `act-pending` (this issue adds that row to `decisionReasons`), and a drained outcome for it is put back with `actor.retain` with no line written; a test holds `unstick/<sid>.lock` through a pass and shows the pass finish with that line, nothing added to `acts`, and the drained outcome settled on the next pass; a test with the actor holding the slot of a session with no due notices shows no `act-pending` line. "#740's semantics" for the lock means the asked ones (try-lock, one hold per pass), not a blocking lock per write. `startAct` releases both locks before `enqueue`, so the actor's own later take never blocks on its own pass, and marks that session's hold released so the watcher never unlocks the descriptor again; every other hold is released once, after the drop loop (a test counts exactly one unlock per hold). Holding both, re-reads `host.json`, runs the host check of `CheckLimits` again over the re-read `acts`, and appends only if it passes; losing that race writes `leave` with `host-limit` (not `cant-tell attempts-unreadable`). Whichever writer creates `~/.niwa/observer/unstick/` first creates it with mode 0700, so `CheckPrivateDir` passes for the other; a test runs the scheduled pass on a host where the observer never ran. A test with 11 acts on the host and the observer and the pass each trying a twelfth at once shows exactly one passes and neither loses an act.
- [ ] The pass removes a review session's unstick file when it clears the staged record or names the session holder-gone; a test shows the file gone after each. The comments in `unstick_store.go`, `unstick_host.go` and `actor.go` that name one writer name both writers and their locks.
- [ ] A `@critical` scenario shows a question with a time condition one day ahead leaves the review session unwoken, with no claim and no notice (PRD AC3).
- [ ] A `@critical` scenario shows a question answered, settled or withdrawn before its time causes no wake, no `came_due` and no deferral entry (PRD AC4).
- [ ] A question that closes after it is found due but before delivery gets nothing sent and leaves no claim, and the review staging outcome of the pass is unchanged by any of these paths.
- [ ] `go vet ./...` and the unit and `make test-functional-critical` suites pass.

**Dependencies**: Blocked by <<ISSUE:4>>, <<ISSUE:6>>

**Outside this plan**: nothing this issue waits for. If #740 has landed with its pass taking `unstick/<sid>.lock` per write (a blocking lock, not the asked try-lock held once per pass), this issue stops and the observer half goes back for review before this issue merges; it doesn't rewrite #740's locking itself. The same holds if #740 has landed writing `host.json` (its `boot_time` included) outside `unstick/host.lock`; a test runs #740's `boot_time` write against the scheduled pass's append and shows neither lost. The per-session `unstick/<sid>.lock` is niwa#740's; if #740 hasn't landed when this issue starts, this issue adds the lock with #740's path and the asked semantics (a try-lock, one hold per session per pass) and #740 uses it, the same whichever-lands-first rule as `CheckLimits`. Either way a hand-run retask or resume takes the lock in its CLI command, never inside the retask core (an ask of #740). This issue adds only the lock helper (in `internal/observe`, exported for the `internal/cli` callers, since `startAct` takes the locks and `observe` may not import `internal/cli`), `unstick/host.lock`, and the observer and scheduled-pass callers; `niwa retask` and `niwa resume` take the lock when #740 wires them. Review wakes don't wait on #740.

### Issue 8: docs(guides): document due questions

**Repo**: tsukumogami/niwa
**Group**: default
**Type**: docs

**Goal**: Add `docs/guides/due-questions.md` and its one-line entry in the
Contributor Guides list of niwa's CLAUDE.md, so an operator or contributor
can use and bound the due-question wake from one page.

**Acceptance Criteria**:
- [ ] `docs/guides/due-questions.md` exists and CLAUDE.md's Contributor Guides list has one new line for it, in the same style as its neighbors, describing the page in one sentence.
- [ ] The guide states the three condition forms, the character sets for owner, repository and tag (including the tag's 200-character limit and its no `..`, no leading or trailing `/`, no `//`, no trailing `.lock` rules), the 90-day horizon, and that the repository must be one the workspace configures (PRD AC8, AC9).
- [ ] The guide documents `niwa due check`: exit 0 on a valid condition, exit 1 with one of `unknown-kind`, `malformed` or `outside-workspace`, and an example of each result that matches the command's real output.
- [ ] The guide describes the scheduled pass's due step: it runs after review staging, has a 30-second budget with a cap of 50 GitHub reads, never changes the staging outcome, and what `timeout` and `koto-error` mean for conditions not yet evaluated (PRD AC19, AC21).
- [ ] The guide explains the review wake through the continuation checks, that several due questions become one wake, and that the wake prompt is fixed wording plus decision ids and the session's own anchor, never a koto session name (PRD AC1, AC14, AC17). It also says that a review wake needs no arming, so any agent that can write koto sessions under a review session's anchor can start up to 6 review turns a day that read what it wrote there.
- [ ] For dispatched sessions the guide documents the notice and `covered/` stamp files the scheduled pass writes (their location, fields and lifetime) as the contract the observer's due path reads, and says the dispatched wake ships in a later release, which adds its section to this page.
- [ ] The guide explains the once-per-question claim under `~/.niwa/w-<key>/due/woken/` and states the bounds: 10 open due questions evaluated per session, and the observer's shared limits (6 delivered wakes per session in 24 hours and 12 acts per host in an hour, counted together with its other wakes; review wakes count no attempts), and that the shared host count means a burst of due wakes can delay a dialog unstick elsewhere by up to an hour (PRD AC15, AC27).
- [ ] The guide lists every word the pass status can carry, as an `ended` value, an item `outcome` or a `reason`: `complete`, `timeout`, `koto-error`, `koto-absent`, `koto-too-old`, `store-untrusted`, `disabled`; the outcomes `woken`, `notice-left`, `deferred`, `refused`, `waiting`, `unreadable`, `cant-be-met`, `holder-gone`, `lost`, `over-cap`; and the reasons `timeout` (an item deferred because the 30-second deadline passed before its wake could start, including while waiting on an `unstick/` lock, with its own line apart from the `ended` value), `budget`, `halted`, `outside-workspace`, `over-horizon`, `bad-identity`, `unreachable`, `rate-limited`, `not-visible`, the due-deferral words `person-active`, `waiting-on-person`, `running-turn`, `held`, `daemon-down`, the unreadable words `activity-unreadable`, `hold-unreadable`, `listing-unreadable`, `daemon-unreadable` and `jobs-unreadable`, the limit words `daily-limit`, `host-limit`, `attempts-unreadable`, and all eight of the continuation's words a `refused` item can carry (`liveness`, `record-changed`, `saved-options`, `settings-file`, `review-settings`, `settings-digest`, `missing-digest`, `marker-write`, which the word test takes from the `watchDefer*` constants in `watch_continue.go`), with a one-line meaning each, `timeout` reading "the deadline passed, including while waiting on an `unstick/` lock"; a test confirms every word appears in the page and in the code that emits it. A `refused` item can also carry a retask refusal word; the page says so and links the closed set in `docs/guides/program-results.md` rather than copying it.
- [ ] The guide documents the off switch, `due_questions = false` under `[watch]`, and what it changes for the due step (PRD AC22).
- [ ] The guide has a known-limitations section stating that a lost wake is counted on every pass and never retried, that `came_due` is a reminder and never an answer or a gate input, and that the store is per host.
- [ ] The guide covers the security notes an operator needs: conditions are untrusted and parsed from a closed grammar, nothing read reaches a prompt, the store fails closed with `store-untrusted`, and the residual same-user-write risk, naming both the due store and `~/.niwa/observer/` (whose `wakes` and `acts` files are a review wake's only bound) as paths to deny agent writes to under a sandbox.
- [ ] `go test ./...` and `go vet ./...` pass, and any existing test that checks guide pages or CLAUDE.md links still passes with the new page.

**Dependencies**: Blocked by <<ISSUE:7>>

### Issue 9: feat(question): add raise --due

**Repo**: tsukumogami/shirabe
**Group**: default

**Goal**: Let `shirabe question raise` take `--due <condition>`, vet it with
`niwa due check`, and record it in the escalate subject's `due` field, while a
raise without `--due` stays exactly as it is.

**Acceptance Criteria**:
- [ ] `shirabe question raise --due merged:o/r#12 ...` runs `niwa due check merged:o/r#12` before it records anything, and a test with a fake `niwa` on PATH asserts the exact argument passed. A repeated `--due` is refused with reason `malformed`, naming the condition, and no question is recorded; a test with two `--due` flags asserts both (PRD AC9).
- [ ] When `niwa due check` exits 0, the escalate decision is recorded with the subject field `due` set to the condition string unchanged, and a test asserts the field in the koto call (PRD AC5).
- [ ] When `niwa due check` exits 1 with exactly one of `unknown-kind`, `malformed` or `outside-workspace` as the only line on stderr and nothing on stdout, the raise exits non-zero, its error text contains both the condition and that word, and no koto decision is recorded; one test per word (PRD AC9).
- [ ] Any other result from `niwa due check` (an unknown-subcommand error, an unrecognized word, the word on stdout instead of stderr, any stdout output on exit 0, empty stderr on exit 1, another exit code) is treated as niwa too old or unusable: the raise is refused with an error saying so and no question is recorded; a fake-niwa test covers each case.
- [ ] The refusal cases in PRD AC9 each fail with no question recorded: a fourth kind (`release`), a time with text after the minute, a merged condition given as a URL, a condition containing a shell command, and a merged or tag condition naming a repository outside the workspace.
- [ ] When no `niwa` is on PATH, a raise with `--due` is refused with an error saying niwa is absent and no question is recorded.
- [ ] A raise with no `--due` never invokes `niwa`, sends no `due` field to koto, and produces the same koto call and output as before the change; a regression test runs it with no niwa on PATH and expects success (PRD AC5).
- [ ] The condition text is passed to `niwa` and koto as a single argument and never through a shell, shown by a test using a value containing `;` and `$(...)` that reaches the fake `niwa` verbatim.
- [ ] `shirabe question raise --help` and the question procedure reference document `--due`, the three condition forms and the refusal words.

**Dependencies**: Blocked by <<ISSUE:1>>, <<ISSUE:2>>

### Issue 10: feat(scope,work-on): continue a waiting run when its question came due

**Repo**: tsukumogami/shirabe
**Group**: default

**Goal**: Make `--continue-waiting` in `scope-open.sh` and `work-on-open.sh`
continue a run waiting at `done_waiting` when its question carries a
`came_due` event, without passing any gate that needs a person's answer.

**Acceptance Criteria**:
- [ ] With the question open and no `came_due` event, `scope-open.sh --continue-waiting` and `work-on-open.sh --continue-waiting` still exit 3, unchanged (test for each; PRD AC18, before the time).
- [ ] With a `came_due` event on the waiting question, each script exits 0 and prints `due=<identity>`, where the identity is the question's `<session>/<id>` (test for each; PRD AC18, after the time).
- [ ] After a due continuation, the run's context holds `question_state: due`, and the run's first state is the work that raised the question rather than a state past the wait (test for each).
- [ ] After a due continuation, `koto decisions history` shows the question still open and no answer recorded for it (PRD AC18).
- [ ] A test shows a `came_due` event does not pass `decide-first-gate.sh`: with the event and no recorded answer from someone with authority over the run, the gate still refuses.
- [ ] A test shows the event does not pass plan filing approval: with the event and no approval answer, filing does not proceed.
- [ ] Tests show the event does not pass the merge pause or the review pause: each still waits for its recorded answer or approval (one test per pause).
- [ ] A run that still can't proceed after a due continuation ends waiting again on the same open question, with the same identity and no new question raised (test for each script).
- [ ] A `came_due` event recorded on a different question in the same session does not continue a run waiting on another question (test).
- [ ] The existing `--continue-waiting` answered-question path produces the same output and exit code as before this change (existing tests pass unchanged).

**Dependencies**: Blocked by <<ISSUE:1>>

### Issue 11: feat(observe): the due-wake act

**Repo**: tsukumogami/niwa
**Group**: default
**Reviewer**: the session-watch lane reviews this issue's pull request.

**Goal**: Give the observer a `due-wake` request on niwa#786's request,
with its own retask caller and hooks, its prompt and authority point, the
rule that a lost due act is never repeated, and the scheduled pass's copy
of due tells into `woken/`.

**Acceptance Criteria**:
- [ ] `observe.KindDueWake` (`due-wake`) is a third value of `UnstickRequest.Kind` beside the dialog act and `orphan-return`; the request carries the identities, runs through the same actor, queue slot, `InFlight` mark, `PendingWake` and `finishPending` as #786's, and no second request type or queue exists. The `internal/cli` function supplied as `Config.Unstick` switches on the kind to `observerUnstick` or `observerDueWake`; the actor is unchanged.
- [ ] `observerDueWake` in `internal/cli/observe_due.go` builds a `retaskCaller` with `Kind: observe`, the prompt `observeDuePrompt` followed by one line per question with its decision id and `anchor-<sid>`, `AdmitHeldPrompt: false`, PreStop and PreDeliver that run the armed check, the authority check at `observe-due-wake`, `DueDeferral` with the dispatched kind and the due re-check, and a PostCommit that removes the named notices only on a sent result. The hooks take the dialog fact from the core's `workerSnapshot` (`liveWaiting` gives `waiting-on-person`), not from a pass class; a test opens a permission prompt after the decision and shows PreStop refuse with no stop and no declined call. A running turn is refused by the core with `busy` before PreStop (the due act never sets `Interrupt`), and `observerDueWake` maps `busy` to `leave` with `running-turn`, keeping the notices; a test starts a turn between the decision and the stop and shows that line. A test per hook shows a refusal ends the act with its word; a refusal in PreDeliver leaves a `PendingWake` of kind `due-wake`; a refused result removes no notice. A rerun from `finishPending` applies the `instanceGone` and `pendingWakeStale` checks `observerUnstick` applies, with a test for each. `observerDueWake` takes #740's `unstick/<sid>.lock` itself, with a try-lock (Issue 7's `startAct` has released it before `enqueue`), in `internal/cli` before calling the retask core; a lock a hand-run command took in between ends the act with `leave` and `act-pending`, notices kept, and a test shows it (the core takes no `unstick/` lock, only its own instance lock, so the order is session lock, then instance lock), and holds it for the whole run; a test shows a hand-run `niwa resume` for the same session blocking until the due act ends (an in-process bring-back runs on the same serial actor and can't overlap it).
- [ ] This issue builds the due re-check both hooks run and Issue 12 reuses at decision time by changing the one `internal/cli` function supplied as `Config.AskOwner` (#786's, not a due-only wrapper), so every caller, #786's own decision included, gets `Open` already intersected with its `open` argument and identity-checked, and `internal/observe` keeps no second identity filter: that function sends the noticed identities in the `question-owner` request's `open` list and returns the intersection of the noticed set and the answer's `open`, dropping any returned entry that fails the identity check, or a reason word. A test whose fake answer also lists an un-noticed valid identity and a hostile string (`x/123456789012` followed by a newline and instruction text) shows neither woken, in the task, or on the decision line. The other results are reason words (`answer-failed`, `answer-timeout`, `answer-unreadable`, `answer-undecided`, `answers-config-unreadable`, `question-owner-unconfigured`); `answers-config-unreadable` is `cant-tell` with every notice kept, and a test with an unreadable answers config shows that line and the notices kept. A PreDeliver that finds an empty `open` sends nothing and removes the notices; a test closes the question between the stop and PreDeliver and shows nothing sent (PRD AC23).
- [ ] `observerUnstick` and its hooks are unchanged: a test shows the dialog act still refuses an interactive session with `interactive` and a held question dialog, while the due act wakes a session started with `--interactive` and defers a held one with `held`.
- [ ] `observe-due-wake` lets the observer act only when the point's decider for the session is `session`, as `observe-unstick` does: a test shows an autonomous session woken, a supervised session (decider `dispatcher`) and a strict one (decider `person`) refused `no-authority` with the notice kept, an unbound session refused `no-authority`, and `authority-unreadable` when the check can't answer; the point resolves from the session's level alone, as `observe-unstick` does (no declaration source exists on main). The `no-authority` row's meaning in `decisionReasons` is widened to name both `observe-unstick` and `observe-due-wake`.
- [ ] The task the woken session receives ends exactly with the fixed due text, decision ids and anchor; a test that forces a declined open call, one with an unreadable transcript giving the lost-names block, and one with a worktree note present, shows the block or note in front and the due text still the exact end. A test with instruction-like text in the question, the raising koto session's name, a pull request title and body, and a tag shows none of it anywhere in the whole task (PRD AC17).
- [ ] The drain (`settleAct`) handles a `due-wake` outcome by its kind, not as a dialog: on any sent result (`delivered || res.Sent`, so `wake-unconfirmed`, `copy-started`, `copy-left` and `woke-with-drift` included) it appends to `wakes` (what `DailyWakes` counts) and writes each identity to `told` under kind `due-wake` (`identity -> {kind -> at}`), all or nothing within #786's 64-identity cap, which Issue 12's `DecideDue` checks before any act starts (one act per session runs at a time, so the cap can't fill before the drain; only a write fault, handled below, leaves `told` unwritten); a delivered one also sets `LastAttempt`, both as main does for a dialog wake, and a test, asserting through `CheckLimits` over the drained state, shows six delivered due wakes, spaced more than 30 minutes apart so `resetAttempts` clears the attempt count (it runs only in `Watcher.decide`, so each wake is followed by a watcher pass that classes the session before the next request reaches the actor), leave the seventh deferred `daily-limit`; the drain keeps main's ledger check for a delivered result (`wakeLedgered`), and a test where a delivered due wake finds no observe ledger entry, and one where the ledger can't be read, show the latch written, the host disarmed and a `leave disarmed` line with condition `ledger-missing`; a delivered wake's line reads `act` with `due-question` (not `nobody-there`); and a `PendingWake` it builds keeps the kind, the identities and the request's class, which for a due wake is the pass class `DecideDue` set (a label for the line only: `finishPending` routes a due pending wake by its kind, never treats its class as a dialog, and keeps that class rather than replacing it with `permission-prompt`). This issue adds `FilterTold`, which drops identities already told as `due-wake`. Tests, through requests the test hands the actor directly: each sent state writes `told`; the drained line's reason is `due-question`; `FilterTold` drops a `due-wake` identity but keeps one told only as `orphan-return`, and #786's orphan filter still keeps one told only as `due-wake`; and an `orphan-return` act with a sent but undelivered result (`wake-unconfirmed`) still writes no `told` entry, as #786 writes it only after a delivered send, while a `due-wake` act with the same result does.
- [ ] This issue adds the observer-side `decisionReasons` rows after `nobody-there`, each with its decision: `leave` for `stopped` and `question-closed` (`act-pending`'s row arrives in Issue 7); `cant-tell` for `store-untrusted`; `due-question` as `act`/`would-act` the way `nobody-there` is. #786's words reuse #786's rows, never a second copy, where #786 (or its contract change) has landed them; for each one it hasn't, this issue adds the row with the design's decision: `leave` for `question-owner-unconfigured`, `told-full`, `answer-failed`, `answer-timeout` and `answer-undecided`, `cant-tell` for `answer-unreadable` and `answers-config-unreadable`. A landed #786 row whose decision differs from that is caught at this issue's #786 gate (below) and sends the observer half back for review. So every new leave word the due path records (`waiting-on-person`, `running-turn`, `daemon-down`, `act-pending`, `stopped`, `question-closed`, `question-owner-unconfigured`, `told-full`, `answer-failed`, `answer-timeout`, `answer-undecided`) has a `leave` row once this issue lands, and main's `refusalDecision`, which gives `leave` only to a word with a `leave` row and `cant-tell` to every other, never records one of them as `cant-tell`. A test holds the closed list of every reason word the due path can write (the design's word table under The record line: the decision's, each hook's, the drain's, the restart recovery's and `finishPending`'s, with `running-turn` as the word `busy` is mapped to) and asserts, for each, that `decisionReasons` has exactly one row for it and that `refusalDecision` returns the table's decision; a word added to the due path without a row fails it. A test shows a due line with a leave word adds nothing to the accuracy summary's can't-tell count, which counts session lines' `can't tell` class, not decision lines. `TestDecisionTablesNameEveryConstant` passes.
- [ ] `observerDueWake` resolves its view with `resolveRetaskTarget(m.WorkspaceRoot, m.SessionID)`, as `observerUnstick` does, and refuses when the view's session id differs from the marker's. One test sets a host permission mode stricter than the session's recorded one and shows the act refused by the core's `checkOptionsAndPolicy` with `policy-tightened` before PreStop (nothing stopped or sent, notices kept, the drained line `cant-tell` with `policy-tightened`), as the core does for every observe retask; the shared core is not changed; another gives a view whose session id differs and shows nothing stopped or sent.
- [ ] This issue adds `Config.DueAuthority(m) AuthorityAnswer` over the `observe-due-wake` point, which Issue 12 then uses, and calls #786's `AskOwner(..., open)` and reads `OwnerAnswer.Open` as #786 lands them (this plan builds no owner-ask contract of its own); a test for `DueAuthority` with a fake `Config`. A delivered due wake adds one attempt to the session's count as a delivered dialog wake does in `settleAct`, so `MaxAttempts` 3 applies to due wakes; a test delivers three within 30 minutes (before `AttemptLapse` resets the count) with the session classed `finished` throughout (not an idle `endedFree` class, which `resetAttempts` zeroes), and shows `CheckLimits` over the drained state refuse a fourth with `attempts-used`.
- [ ] A rebuilt due pending wake is counted once: its `startAct` re-marks `InFlight` without appending to `acts`, and its `CheckLimits` leaves out exactly one `acts` entry whose time equals `PendingWake.StoppedAt`, which carries the lost act's `InFlight` start (main's `recoverLostAct` clears `InFlight` before building the pending wake). A test with 11 host acts plus the lost act's entry shows the rebuilt wake delivered and `acts` unchanged, a test with that entry aged out shows no other entry left out, and a test where another act from the same pass shares that time shows only one entry left out. The rebuild sets `pending_wake_counted` in the unstick state in the same write as the `PendingWake` (a pending wake left by a PreDeliver refusal has none), and `finishPending` decides from that persisted field whether to leave out the entry or append; a test rebuilds a wake, defers it with `person-active`, restarts the observer, then finishes it, and shows `acts` unchanged.
- [ ] The drain takes a `due-wake` act's own `acts` entry back out, under `unstick/host.lock`, removing exactly one entry with its `InFlight` time (acts started in one pass share that time; no match removes nothing), for any result with nothing stopped and nothing sent (`policy-tightened`, saved-options drift, a session-id mismatch). A test runs a session with a standing `policy-tightened` refusal over 13 observer passes inside an hour and shows `acts` unchanged and a second session's dialog act not refused `host-limit`, and a test starts two acts in one pass with equal times, refuses one, and shows exactly one entry removed. Only an act that appended takes back: the request's `AppendedAt` is set by the `startAct` that appended and left zero by a pending wake rebuilt after a restart (a due pending wake left by a PreDeliver refusal with no restart finishes through `finishPending` → `startAct`, which appends as main does, so its `AppendedAt` is set and a test shows its refusal takes back only its own entry), and a test refuses a rebuilt due pending wake with `policy-tightened` in the same pass as another session's fresh dialog act and shows `acts` unchanged and the other act still counted toward `host-limit`.
- [ ] A restart that finds an in-flight `due-wake` act clears any `PendingWake` already in the state unless both the ledger check and the `in_flight_turn` check show no delivery (main's `recoverLostAct` keeps an existing one unconditionally). A subprocess test kills the observer after a finishing due pending wake was sent with `copy-started`, restarts it, and shows zero further sends.
- [ ] `finishPending` with a `due-wake` pending wake skips `Decide`'s dialog table but not its armed gate: it checks `canAct` (armed, not ledger-latched, actor wired) first, and with it false writes `would-act` with `due-question`, keeps the pending wake and never calls `startAct`; tests restart the observer with a persisted due-wake `PendingWake` on an unarmed host and on a ledger-latched host and show no panic, a `would-act` line, no `acts` append and no `InFlight`; a test with the session's level changed to supervised between the stop and the finish shows `no-authority` and nothing sent. It then runs the due path's own checks: `DueDeferral`, `CheckLimits`, the authority check and the `open` re-check, after the `wake-stale` and `instanceGone` checks, except that a due-wake pending wake on a `finished` session is not dropped as `wake-stale` (a test, which keeps the marker by hand since the keep rule lands in Issue 13, shows it delivered); a test finishes a pending due wake for a session started with `--interactive` and shows it delivered (the dialog table would leave it `interactive`).
- [ ] `in_flight_kind`, `in_flight_identities` and `in_flight_turn` (the transcript's last turn id before the stop) are written in the same atomic write as `InFlight`, before the stop, and the drain clears all three in the same write that clears `InFlight` (a test shows none left after a drained act). A restart that finds them with kind `due-wake` writes the identities to `told` before deciding anything else for that session, whatever point the act reached. A due `PendingWake` it rebuilds takes as its class the class the restart pass read (`recoverLostAct`'s `class` argument), never `st.Class`, which a due act leaves empty; a test restarts with a lost due act on a stopped session and shows the rebuilt wake's class and its `finishPending` line's class equal to that pass class, not `permission-prompt`. If that write, or the drain's `told` write, fails with an I/O fault (the cap can't fill there, since one act per session runs at a time and `DecideDue` checked it), `InFlight` and the `in_flight_*` fields are kept, the session's line reads `cant-tell` with `attempts-unreadable`, and the due path decides nothing more for that session until the write succeeds; a test injects a write fault and shows no second wake. A session still running then gets a `cant-tell` line with `outcome-lost`. A session classed `gone` gets no rebuilt wake (it writes `told` and `cant-tell` with `outcome-lost`, as a gone holder can't be woken; a test covers it, since main's `recoverLostAct` tests `StateStopped`, which includes `gone`). Any other session classed stopped gets a rebuilt due-wake `PendingWake` only when `observerWakeLedgered` reads the ledger and finds no observe entry since `InFlight` and the transcript still ends on `in_flight_turn`; an entry found, an unreadable ledger or a later turn gives `cant-tell` with `outcome-lost` and no pending wake (a test per case). The rebuilt wake is the one which `finishPending` delivers once as the same act without the `told` filter, dropping identities no longer open and dropping the wake with `wake-stale` when none are left. Using a subprocess test harness that runs the observer's actor as its own process with an injected `due-wake` request (since `DecideDue` arrives in Issue 12), a test kills that process (not an in-memory actor) after the stop and before delivery and shows the session woken exactly once after restart; a second (keeping the marker by hand, since main's drop loop would remove the unstick state before Issue 12's guard) kills it after delivery, lets the fake session end its turn so it reads `finished`, restarts, and shows `told` written and zero further sends. An `orphan-return` act's lost-act rule is unchanged.
- [ ] The scheduled pass reads each covered dispatched session's `told` with a strict read, never writes it, and copies to `woken/` with `CopyTold` only `due-wake` entries whose identity it listed open at that session's own anchor on the same pass; it removes a session's notice for any question with a `woken/` record, found or just copied. Tests, with `told` files the test writes: an identity in `told` and the marker then removed is skipped on later passes; the notice for a copied identity is removed; an `orphan-return` entry is not copied; an entry naming an identity under another session's anchor is not copied; and a `told` that can't be read (a symlink, another owner, mode 0644) changes no stamp and copies nothing on that pass, a test per case.
- [ ] Every line the act writes is a `DecisionLine` with a non-zero `t`, `kind: "decision"`, a bare `session`, `decision` and `reason`, plus `attempts`, `outcome` and `identities` where they apply. This covers every line the drain (`settleAct`), the restart recovery and `finishPending` write for a `due-wake` act, with each line's decision equal to its word's `decisionReasons` row (a hook refusal through `refusalDecision` as on main; `finishPending`'s deferral, limit and re-check lines likewise; `due-question` is `act` or `would-act` by `canAct`; a retask state word the table doesn't list is `cant-tell`), never chosen by the caller, and the test asserts that decision on every case. At least: the drained `act` with `due-question` and its `outcome`; the drained line for each hook refusal word (each `DueDeferral` word, `no-authority`, `authority-unreadable`, `question-closed`, `question-owner-unconfigured`, each failed-ask word, `answers-config-unreadable`, `running-turn` mapped from retask's `busy`, `act-pending` from the lock); the drained `cant-tell` with retask's state word, including `policy-tightened` and the saved-options and session-id refusals; the restart's `cant-tell` with `outcome-lost` or `attempts-unreadable`; and `finishPending`'s due lines: `would-act` with `due-question`, `cant-tell` with `wake-stale`, and its deferral, limit and re-check words. A table test with one case per word drives the code path that writes it (the drain, the restart recovery, `finishPending`) against a temporary record directory, reads back the bytes the pass appended, never a `DecisionLine` the test built itself, feeds each line through `parseRecordLine` and gets it back with those fields, including `class` set to the pass class the request carried (not `permission-prompt`, including for a line `finishPending` writes), and asserts the raw JSON has no `action`, `session_id` or `questions` key; main's session-less `leave` `disarmed` host line is not a due line and is exempt. The `DecisionLine` doc comment in `internal/observe/record.go`, which describes a decision about a session standing on a dialog, is updated to say a due line carries the pass class, which need not be a dialog class. No line carries `action`, `session_id` or `questions`, nor any text outside a validated identity: no question, pull request or tag text (a test with hostile text in each, and a hostile koto session name the identity check refuses, finds none in the record).
- [ ] `go vet ./...` and `go test ./...` pass.

**Dependencies**: Blocked by <<ISSUE:4>>, <<ISSUE:6>>, <<ISSUE:7>>

**Outside this plan**: waits for niwa#786 (the request kind, `told` keyed by kind, the decision line's `identities` field, and the `open` list on the `question-owner` request) and niwa#740 (the per-session lock and `BringBack`, which the lock test needs) to land. `told`'s kind key, the `open` list, the `identities` key name, and `told`'s write rule naming both kinds (`due-wake` written on any sent result, `orphan-return` only after a delivered send) are the four asks of #786; the same gate checks that each #786 row for a word in the design's word table carries the table's decision. #740 taking `unstick/<sid>.lock` in its CLI commands rather than inside the retask core, and its observer pass taking that lock with a try-lock that skips a held session, reusing that one hold for every write it makes to the session's state rather than taking the lock per write, and every `host.json` write it makes (its `boot_time` included) re-reading and writing under `unstick/host.lock`, are asks of #740; if any ask is not taken, the design's observer half goes back for review before this issue starts, and this issue runs Issue 7's `boot_time` race test against the landed #740. A due-only owner ask for a live parent sends empty `ParentFacts` and a zero `goneSince`, as the design says.

### Issue 12: feat(observe): decide due wakes for dispatched sessions

**Repo**: tsukumogami/niwa
**Group**: default
**Reviewer**: the session-watch lane reviews this issue's pull request.

**Goal**: Read due notices for the sessions the observer watches, order
the due wake after the observer's other acts, re-check each question
through the `question-owner` ask, apply the shared limits, and queue one
`due-wake` act.

**Acceptance Criteria**:
- [ ] The pass's own notice removals (identities the told filter drops, `question-closed`, an identity no longer open) go through `Config.RemoveDueNotices(m, ids)`, which `internal/cli` supplies over `RemoveNotice` (a missing file is success); on an error the notice is kept, the line reads `cant-tell` with `store-untrusted`, and the next pass retries; a test injects a removal fault and shows the notice kept and removed on the next pass. `DueNotices` returns identities sorted by `left_at`, ties by identity.
- [ ] `internal/observe` reads no due file: `internal/cli` supplies `Config.DueNotices(m)`, which finds the store through the marker's own workspace root and never through anything in a notice (a test plants a notice whose contents name a different workspace root and shows only the marker's store read), runs the store's trust check (an error the observer records as `store-untrusted`) and returns validated identities; a nil function means no due path, and `internal/due` is added to the packages `internal/observe/import_test.go` forbids, beside `internal/watch` and `internal/workspace`. Notices are read only for sessions with a dispatch marker: a test plants a live runner listing row with no marker (one of niwa#780's unwatched entries that joins the pass) whose session has a notice, plus #780's `alert-route` file in the watched directory, and asserts `DueNotices` is never called for that session and the route file is never read as a marker; if #780 hasn't landed, the test for its entries is added with it, and a test now shows `DueNotices` is called only for sessions `ReadMarkers` returns. Ahead of `Watcher.decide`'s early returns, a session with notices gets: for a `can't tell` class, the due path's `cant-tell` line whose `reason` is the class's own `can't tell` reason word from the classifier's reason table (the same word the session line carries); for an actor slot held by another kind's act, `leave` with `act-pending`; for a slot held by its own due-wake act, no line (the drain writes it). The kind comes from the actor: `enqueue` and `retain` (where main sets `held`, `actor.go:193, 233`) record each held slot's request kind, `retain` taking it from the outcome's `req.Kind` (main's `map[string]bool` becomes a map to the kind), so the watcher tells the two apart without reading the state file it isn't holding the lock for. A test per case.
- [ ] The pass runs Issue 11's `FilterTold` over a session's notices before `DecideDue` and removes the notice of each identity already told as `due-wake`, so a question is never woken twice by the observer (PRD AC15). Tests: after one delivered due wake, the next passes make no second wake; a notice the scheduled pass leaves between PostCommit's removal and the drain's `told` write is removed by the next observer pass with no second wake; and after a full end-to-end act, killing and restarting the observer between the stop and delivery wakes the session exactly once.
- [ ] Notices are trusted only when the directory name, the file's `session_id`, its stored `question` and the marker agree: a test with a notice whose `session_id` or `question` differs from its path shows it ignored and nothing woken, and a due directory with mode 0755, owned by another user, or that is a symlink gives a `store-untrusted` line and no notice read.
- [ ] With `[watch] due_questions = false` in the marker's workspace, `DueNotices` returns none, so notices left before the switch was turned off wake nothing; a test covers it.
- [ ] `DecideDue` takes the `observe-due-wake` authority answer through Issue 11's `Config.DueAuthority` and the owner answer as `*OwnerAnswer` (nil: not asked; `Failure` set: that word with the decision #786's row gives it through `refusalDecision`, so `question-owner-unconfigured` is `leave`, and the notices are kept; only an answered `Open` can give `question-closed`). A refused session gets `leave` with `no-authority` (or `cant-tell` with `authority-unreadable`) before `startAct`, so a test with a supervised session holding a notice for 20 passes shows zero entries added to `acts`; a test with a failed ask shows the notices kept, not removed as closed.
- [ ] A due wake names at most 10 identities, oldest notice first (ties by identity); the rest wait for a later wake. A test with 14 notices shows 10 named and `in_flight_identities` valid, then the other 4 on the next wake.
- [ ] Before any act starts, `DecideDue` checks that the identities it would wake fit in `told` under #786's 64-identity cap (counting identities already there); if they don't, it writes `leave` with `told-full` and starts nothing; a test fills `told` to the cap and shows no stop, no wake and that line.
- [ ] `DecideDue` follows one order with a test per row: an owed `PendingWake` of any kind is decided first by `finishPending`, and a session holding a due-wake `PendingWake` gets neither #740's stop table nor a new due decision on that pass (a test with a stopped, retired session holding one shows one delivery and no bring-back); a dialog class goes to `Decide` and the due path waits `waiting-on-person`; one of the five stop classes (usage limit, failed request, on purpose, retired, process died) with no owed wake goes to #740's stop table and the due path waits `stopped`, while `finished` (which main also maps to `StateStopped`) is not one of them and goes on to the due decision, so the check is by class, not by `State()`; a test with a finished session's marker kept by hand and a fresh notice shows `act` with `due-question`; `turn ended waiting on someone, idle` goes to `DecideOrphan` first and the due path waits `act-pending` only when that returns `act` or `would-act`; any other act queued, in flight (`InFlight`, or #740's `stop.in_flight`) or owed as a `PendingWake` gives `act-pending`; a working session gives `running-turn`; a `can't tell` session gives `cant-tell` with its notices kept; a `gone` session is never woken. Only otherwise does the due path decide. Tests show a session with both a dialog and a due notice gets exactly one act on the pass, and a worker whose parent is gone and whose question a successor owns (`DecideOrphan` leaves it `owner-live`) still gets its due wake.
- [ ] `DueDeferral` with the dispatched kind, fed from Issue 4's `Config.DueFacts` and the pass class, defers with its closed set (PRD AC12's dispatched half), with one observer-path test per fact (person activity, hold record, daemon down, daemon unreadable, dialog, running turn) showing its word, and a session started with `--interactive` is not deferred for that reason. When `canAct` is false (not armed, ledger-latched, or no actor wired; `DecideDue` takes `canAct`, never a bare armed flag, so it can't reach a nil actor), the due path writes `would-act` with `due-question` and wakes nothing, as the observer's other acts do; a test covers it.
- [ ] The due path calls `observe.CheckLimits` (Issue 7) with attempts on, over the same state as `Decide` and `DecideOrphan`, counted together with every other observer act, and defers with `attempts-used`, `daily-limit` or `host-limit`; no due-only cap or ledger exists. Tests show a session with 6 dialog and due wakes in 24 hours deferred `daily-limit` and delivered on the first pass after the earliest ages out, and that closing questions doesn't reset the count (PRD AC27).
- [ ] At the decision the due path runs Issue 11's re-check, once per session with notices, inside the runner's budget; when #786's own decision asks about the same session on the pass, the two are one ask and a test counts one command run, and a shared-ask test whose answer lists an identity no notice names shows that identity not woken. Only the answer's `open` field is read: an empty `open` removes the notices and writes `leave` with `question-closed`; an identity missing from `open` has its notice removed and the rest go on; a due question addressed to a person and one owned by a live parent both stay open. A failed ask defers with `answer-failed`, `answer-timeout`, `answer-unreadable` or `answer-undecided` and keeps every notice; with no command configured the line reads `leave` with `question-owner-unconfigured` and nothing is woken. A test per case, and a test that closes the question between the decision and PreDeliver shows nothing sent (PRD AC23).
- [ ] Several notices for one session produce one wake naming every question that survives the re-check, counted once against the limits (PRD AC14's dispatched half).
- [ ] A decision line is written when a session's decision or reason changes and for every act's outcome, not once per pass, comparing against `due_last_decision` and `due_last_reason` on the unstick state: a test runs five passes over a standing deferral and finds one line, and one that restarts the observer between passes still finds one. The pass never blocks on a session lock an act holds (#740 holds it for a whole `BringBack`, Issue 11 for a whole due act): for a session whose slot is held it keeps `due_last_decision` and `due_last_reason` in memory and persists them after the drain. (Issue 13's keep filter writes `due_kept_since` the same way, in `decide`'s one write and skipping held sessions.) A test holds the session lock through a pass and shows the pass finish and the fields written after the drain. Due lines are change-only while #786 writes one per worker per pass; Issue 13's guide says so.
- [ ] Every line the due decision writes, not only the act's own (Issue 11 covers those), is a `DecisionLine` with a non-zero `t`, `kind: "decision"`, a bare `session`, `decision` and `reason`, plus `attempts`, `outcome` and `identities` where they apply, and no `action`, `session_id` or `questions` field: a table test drives a watcher pass into each row this issue adds and reads back the line the pass appended to the record, never a `DecisionLine` the test built itself. The rows are `would-act` with `due-question`, a `cant-tell` with a class's reason word, and one row per reason word this issue's decision writes (`no-authority`, `authority-unreadable`, `told-full`, `question-closed`, `question-owner-unconfigured`, each failed-ask word, `answers-config-unreadable`, `store-untrusted`, `act-pending`, `stopped`, `waiting-on-person`, `running-turn`, `attempts-used`, `attempts-unreadable`, `daily-limit`, `host-limit`, and every `DueDeferral` word); each such row's decision is the one `decisionReasons` gives its word (the same table the drain reads through `refusalDecision`), so the deferral words that report an unreadable fact (`activity-unreadable`, `hold-unreadable`, `listing-unreadable`, `daemon-unreadable`) are `cant-tell` and the rest are `leave`, never a decision `DecideDue` picks itself. Each line is fed through `parseRecordLine`, which must keep it with its fields, including `class` set to the pass class, and the raw JSON of each must have none of the three dropped keys. The `decisionReasons` comment in `decide.go`, which says the table lists every reason word but retask's state words, is updated to name the classifier's reason words on a `cant-tell` due line as the second exception.
- [ ] The watcher's drop loop skips a `finished` or `gone` session while a `due-wake` act is in flight or a `due-wake` `PendingWake` is owed, so the due path never ships without this guard (Issue 13 folds it into `Keep`); a test drops nothing mid-act, crashes after delivery and before PostCommit, resumes the same id, and shows one wake, with the drain writing `told` from the request it holds.
- [ ] A `@critical` functional scenario with an armed observer, an autonomous dispatched session, a fake `question-owner` command and a time condition two minutes ahead runs a real scheduled pass past that time and asserts the status shows `notices_left: 1` and `woken: 0`; then an observer pass shows one wake with the fixed due text, the notice removed and one `act` line with reason `due-question` naming the identity, which `niwa observe log` prints (PRD AC19's observer record); then three more passes of each show still one `act` line for that question and no second wake (PRD AC2).
- [ ] `go vet ./...`, `go test ./...` and `make test-functional-critical` pass.

**Dependencies**: Blocked by <<ISSUE:7>>, <<ISSUE:11>>

**Outside this plan**: waits for niwa#740 (the stop table and `unstick/<sid>.lock`, taken by its CLI commands and not inside the retask core, and by its observer pass once per session with a try-lock that skips a held session and reuses that one hold for every write rather than locking per write, and its `host.json` writes, `boot_time` included, made under `unstick/host.lock`, all asks of #740, without which this issue's held-lock test would hang in #740's code or a host act could be lost) and niwa#786's `question-owner` ask with the `open` list to land. The `open` list is an ask of #786; if either ask is not taken, the design's observer half goes back for review before this issue starts.

### Issue 13: feat(observe): keep a finished due holder watched

**Repo**: tsukumogami/niwa
**Group**: default
**Reviewer**: the session-watch lane reviews this issue's pull request.

**Goal**: Keep the marker of a finished dispatched session that still
holds a question with a due condition, so its wake can reach it, and add
the guide section for dispatched due wakes.

**Acceptance Criteria**:
- [ ] The keep rule is one filter on the watcher's `finished` list before the loop that calls `RemoveMarker` and `RemoveUnstickState`, reading the stamp only through `Config.DueKeepFacts(m)`, which `internal/cli` supplies. The first finished pass records `due_kept_since` on the unstick state. A `finished` session is kept when its `covered/` stamp has `checked_at` after `due_kept_since` and within the last 24 hours, `holds_due: true`, and the three-way job reading is `present` (or `unknown` while the stamp is fresh, below). A test per condition shows it kept or dropped.
- [ ] The keep rule sits behind `niwa observe arm`: `Keep` takes the pass's one `canAct` value (armed, not ledger-latched, actor wired; the value main's pass computes once before it decides, never a second read of the armed marker, and not carried by `DueKeepFacts`, which reads only the due store), and with it false keeps nothing but a session with a `due-wake` act in flight or owed. Tests: on an unarmed host with a fresh `ran.json` and a fresh `holds_due: true` stamp, a finished session drops on its first finished pass as on main and the watcher writes no further `would-act` line for it; on an armed host the same session is kept; a host the observer disarms itself (an injected failed accuracy condition) drops a kept marker on its next pass; and an owed due-wake `PendingWake` on an unarmed host keeps the marker until `finishPending` drops the wake as `wake-stale` at 24 hours.
- [ ] A `finished` session is kept for at most 90 days from `due_kept_since` whatever its stamp says (`KeepMax`, the same span as the gone-holder age bound), so the watcher's lifetime is bounded for a live holder whose merged or tag condition never comes due without waiting for niwa#777 or niwa#549. A test with an injected clock, a present job reading, a fresh `holds_due: true` stamp and an unmet merged condition shows the marker kept at 89 days and dropped at 90, and the watcher exiting once it was the last marker; a test plants a new due question at the session's anchor at day 60 and shows `due_kept_since` unchanged and the drop still at day 90; a test where the session is woken and finishes again shows a fresh window. After the drop the session's notices and `covered/` stamp stay, and the scheduled pass still reads the question.
- [ ] An error from `DueKeepFacts`, or an untrusted due store (a symlinked or 0755 directory holding a forged `ran.json` and `covered/` stamp), keeps nothing: the session drops as on main; a test covers both.
- [ ] `DueKeepFacts` returns `Enabled: false` unless the marker's workspace due store shows a scheduled due step ran in the last 24 hours (Issue 6's `ran.json`, read through Issue 5's `Store.Ran` with the store's trust rules); a test with an empty due store (no schedule) shows a finished session dropped on its first finished pass as on main, and one with `ran.json` written an hour ago shows the window applied. With no stamp written since `due_kept_since` on such a host, the session is kept for at most 24 hours from it, then dropped; a test with an injected clock covers both sides of 24 hours. A pass that classes the session anything but `finished` clears `due_kept_since`; a test with a kept session woken and finished again shows a fresh 24-hour window. `Keep`'s job reading is `KeepFacts.Presence`, filled by the same `Config.DueKeepFacts` call from the jobs-directory reading, not the watcher's own listing.
- [ ] A stamp with `holds_due: false`, a stamp older than 24 hours (a timer that stopped, a due step turned off), a job reading of `absent`, and every `gone` session drop as on main; a test per case. A job reading of `unknown` keeps the marker while the stamp is fresh (PRD R15: an unreadable listing says nothing about the session) and, with no new stamp written on `unknown`, drops it once the stamp passes 24 hours; a test shows the marker kept on an `unknown` reading with a fresh stamp, the session woken once the listing reads again, and the marker dropped after a day of `unknown` readings. The observer reads no schedule install record and no `watch-status.json`. With `[watch] due_questions = false` in the marker's workspace, `DueKeepFacts` returns a "no due path" value and a finished session drops on its first finished pass as on main; a test covers it.
- [ ] `Keep` takes over the guard Issue 12 adds to the drop loop: a `finished` or `gone` session with a `due-wake` act in flight or an owed `due-wake` `PendingWake` is kept whatever its stamp or job reading says, until the act drains; a test with a job reading of `unknown` and a due act in flight shows the marker and `in_flight_identities` kept, then dropped on the pass after the drain.
- [ ] A kept marker counts toward the watcher's exit check, and the watcher exits once the last kept marker drops; a test runs the exit path as on main and as changed by niwa#780 (a configured alert route keeps the watcher running; a kept session is never also an unwatched entry), or, if #780 hasn't landed, the test for its path is added with it.
- [ ] A finished holder the removal rule reaps is named `holder-gone` by the scheduled pass and never woken; a test removes the job entry of a kept session and shows the marker dropped on the next observer pass and the question reported on the next scheduled pass (PRD AC13's dispatched half).
- [ ] `docs/guides/due-questions.md` gains its dispatched-session section: the `due-wake` act and its order after dialog, stop and orphan acts, the `question-owner` command a workspace configures and `question-owner-unconfigured`, the `open` list it reads, the `observe-due-wake` authority rule (autonomous sessions only, resolved from the session's level), that an autonomous session started with `--interactive` can be woken by its own due question (after 30 minutes without a person typing), that a planted question can keep a finished worker watched while the runner lists it but never past 90 days from its finish, the shared limits, the decision line's fields (written when the decision or reason changes, not every pass, unlike #786's orphan lines), the keep rule, that it applies only on a host armed with `niwa observe arm`, its 90-day cap, and its 24-hour bounds (including the cost that, where a due step is running, a finished dispatched session is held until the next scheduled pass stamps it, at most 24 hours, and that a host with no schedule holds nothing), and that a reaped holder is named `holder-gone`; every word a due decision line can carry, together with Issue 8's list (the deferral and unreadable words) plus `wake-stale` and `disarmed`, has a one-line meaning (`due-question`, `stopped`, `act-pending`, `question-closed`, `question-owner-unconfigured`, `answer-failed`, `answer-timeout`, `answer-unreadable`, `answer-undecided`, `answers-config-unreadable`, `told-full`, `no-authority`, `authority-unreadable`, `attempts-used`, `daily-limit`, `host-limit`, `outcome-lost`, `store-untrusted`, `policy-tightened`), a `cant-tell` line's class reasons point to the session-watcher guide's class reason table, retask's other state words (saved-options drift, a session-id mismatch) point to `program-results.md` as Issue 8 does for status items, and the word test from Issue 8 covers them.
- [ ] `docs/guides/session-watcher.md` names the due act among the observer's acts and links the due-questions guide.
- [ ] `go vet ./...`, `go test ./...` and `make test-functional-critical` pass.

**Dependencies**: Blocked by <<ISSUE:8>>, <<ISSUE:12>>

## Dependency Graph

```mermaid
graph TD
    subgraph koto["tsukumogami/koto"]
        I1["#1: due field and came_due kind"]
    end
    subgraph niwa["tsukumogami/niwa"]
        I2["#2: grammar and niwa due check"]
        I3["#3: koto anchor for review sessions"]
        I4["#4: share deferral facts"]
        I5["#5: evaluator, store, GitHub reads"]
        I6["#6: due step in scheduled pass"]
        I7["#7: wake review sessions"]
        I8["#8: due-questions guide"]
        I11["#11: due-wake act"]
        I12["#12: decide due wakes"]
        I13["#13: keep finished holder"]
    end
    subgraph shirabe["tsukumogami/shirabe"]
        I9["#9: raise --due"]
        I10["#10: carry-on on came_due"]
    end
    I2 --> I5
    I1 --> I6
    I3 --> I6
    I5 --> I6
    I4 --> I7
    I6 --> I7
    I7 --> I8
    I1 --> I9
    I2 --> I9
    I1 --> I10
    I4 --> I11
    I6 --> I11
    I7 --> I11
    I7 --> I12
    I11 --> I12
    I8 --> I13
    I12 --> I13
    classDef done fill:#c8e6c9
    classDef ready fill:#bbdefb
    classDef blocked fill:#fff9c4
    classDef needsDesign fill:#e1bee7
    class I1,I2,I3,I4 ready
    class I5,I6,I7,I8,I9,I10,I11,I12,I13 blocked
```

**Legend**: Green = done, Blue = ready, Yellow = blocked, Purple = needsDesign

## Implementation Sequence

**Critical path:** Issue 2 -> Issue 5 -> Issue 6 -> Issue 7 -> Issue 11 ->
Issue 12 -> Issue 13 (7 issues), with Issue 1 and the koto release gating
Issue 6, and niwa#786 and niwa#740 gating Issues 11 and 12.

**Merge order:** koto's Issue 1 merges and is released first. The niwa
issues merge in dependency order (2, 3 and 4 in any order, then 5, 6, 7
and 8; 11 after 4, 6 and 7, 12 after 11, 13 after 8 and 12, as the
two outside pull requests allow), and a niwa release carrying `niwa due
check` goes out before shirabe's Issue 9 merges. Issue 10 can merge any
time after the koto release. Nothing requires the observer issues to wait
for shirabe.

**Recommended order:**
1. Issues 1, 2, 3 and 4 -- independent, can start at once
2. Issue 5 -- after the grammar
3. Issue 6 -- after the koto release, the anchor and the store
4. Issue 7 -- after the due step and the shared deferral facts (it adds #740's per-session lock itself if #740 hasn't landed)
5. Issue 8 -- once the review wake's behavior is final
6. Issues 9 and 10 -- after the koto release; Issue 9 also after the niwa release
7. Issue 11 -- after Issues 4, 6 and 7, niwa#786 (with the `told` kind key, the `open` list, the decision line's `identities` key and `told`'s write rule for both kinds) and niwa#740
8. Issue 12 -- after Issues 7 and 11, niwa#740 and niwa#786 (its `open` list)
9. Issue 13 -- after Issues 8 and 12

**Parallelization:** Four items start at once. The shirabe carry-on (Issue
10) can proceed in parallel with all of niwa once koto is released, and
Issue 11 can proceed beside Issues 8 to 10 once Issue 7, niwa#786 and
niwa#740 land.

**Review of the observer work:** the session-watch lane reviews the pull
requests for Issues 4, 7, 11, 12 and 13, since each changes the observer's
code or files; it takes no implementation work from this plan.

**Outside this plan:** niwa#786's request kind, `told`, `question-owner`
ask and decision-line `identities` field, and niwa#740's stop table and
per-session lock, which Issues 11 and 12 build on (Issue 7 adds the lock itself if #740 hasn't landed). Four are
asks of #786 that it doesn't yet carry: `told` keyed by kind; an
`open` list on the `question-owner` request whose answer echoes the
listed identities still open; the decision line's identities key
named `identities` (#786 says its line carries them but names no key);
and `told`'s write rule naming both kinds, so `due-wake` entries are
written on any sent result, delivered or not, while #786's
`orphan-return` entries stay written only after a delivered send.
The decisions of #786's own rows (`told-full`,
`question-owner-unconfigured`, `answers-config-unreadable` and the
failed-ask words) must be the ones the design's word table gives:
`leave` for `told-full`, `question-owner-unconfigured`,
`answer-failed`, `answer-timeout` and `answer-undecided`, `cant-tell`
for `answer-unreadable` and `answers-config-unreadable`. Issue 11 adds
any of those rows #786 hasn't landed and checks any it has at its #786
gate; the tests take each decision from the table. Three are asks of #740: every `host.json` write it makes, `boot_time` included, re-reads and writes under `unstick/host.lock`; its hand-run
retask and resume commands take `unstick/<sid>.lock` in the CLI, never
inside the retask core, since `observerDueWake` holds that lock around
its core call and a second `flock` would block on it; and its observer
pass takes that lock once per session with a try-lock, skips a held
session rather than waiting out a due act's retask run, and reuses that
one hold for every write it makes to the session's state rather than
taking the lock per write. The gate for each ask is where it is first
needed: the three #740 asks are checked before Issue 7 merges if #740
has landed by then (Issue 7 is the first to commit the lock semantics),
and again before Issues 11 and 12 start, each of which waits for #740;
the four #786 asks, and the decisions of #786's rows, are checked before Issue 11 starts. If an ask isn't
taken at its gate, the design's observer half goes back for review. Issue 7's
`CheckLimits` and Issue 6's three-way job reading are each added by
whichever of this plan and #786 lands first. Until Issues 11 to 13
land, a due question held by a dispatched session leaves a notice and no
wake.
