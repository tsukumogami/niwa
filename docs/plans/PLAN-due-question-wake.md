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
issue_count: 10
---

# PLAN: Due-question wake

## Status

Active

## Scope Summary

A question a session raises through koto can carry a due condition (a UTC
minute, a merged pull request, an existing tag). niwa's scheduled pass
evaluates open due questions and wakes the holding review session once, and
leaves a notice for a dispatched session that the session observer acts on.
The observer's due path itself is separate work on the observer's wake path;
this plan delivers everything it reads.

## Decomposition Strategy

**Horizontal, one pull request per repository.** The work lands in three
repositories in a fixed order (koto's record shape first, niwa's checker
before shirabe's raise flag), so each repository's layer is built fully
against the interfaces the design fixes; a walking skeleton across three
release trains would ship stubs nobody can call. Inside niwa the items go
grammar and anchor, shared deferral facts, evaluator and store, due step,
review wake, then the guide. The first end-to-end evidence against a real koto
comes in Issue 6, and the review wake's scenarios in Issue 7.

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
- [ ] `niwa due check <condition>` exits 0 and prints nothing to stderr for a valid in-workspace condition, and exits 1 printing exactly one of `unknown-kind`, `malformed` or `outside-workspace` for the refused cases.
- [ ] The command reads the workspace's configured repositories from the current instance or workspace config, and a condition naming a repository outside it is refused with `outside-workspace` even when the grammar is valid.
- [ ] A `@critical` Gherkin scenario in `test/functional/features/` runs the compiled binary against `niwa due check` for one accepted condition per kind and one refusal per reason word, checking exit codes and the reason word.
- [ ] The reason words and the command appear in `internal/clidoc` and the CLI help where the page test there requires them, and `go vet ./...` and `go test ./...` pass.

**Dependencies**: None

### Gate: niwa-release

**After**: Issue 2
**Before**: Issue 9
**Condition**: a niwa release carrying `niwa due check` is published.

### Issue 3: feat(watch): set the koto anchor for staged review sessions

**Repo**: tsukumogami/niwa
**Group**: default

**Goal**: Make a staged review session's koto origin `anchor-<session id>`,
the way `niwa dispatch` does, so `koto decisions open --at anchor-<session
id>` lists the questions that session raises.

**Acceptance Criteria**:
- [ ] A review session staged by `niwa watch --once` has koto origin `anchor-<session id>`, with the session id equal to the one recorded in its staged review record; a unit test with a fake koto asserts the name passed, and it passes `config.ValidKotoSessionName`.
- [ ] The name is built with the same rule dispatch uses (`anchor-` plus a session id that passes `workspace.ValidSessionID`), through one shared helper rather than a second copy of the string; a test shows both call sites produce the same value for the same id.
- [ ] If the review launch already produced this anchor, the change adds no second write: a test with a koto that already reports the anchor shows no correction or origin-setting command is run.
- [ ] A session id that fails `workspace.ValidSessionID` sets no anchor and produces no koto command; the staging outcome is unchanged and a notice line says the anchor wasn't set.
- [ ] A continuation of a review session on a new pull request head keeps the same anchor: after `continueReview` runs, the origin is still `anchor-<session id>`, shown by a test that stages, continues and compares.
- [ ] `niwa resume` of a review session that was destroyed and restored keeps the same anchor, shown by a test that reads the origin after the restore.
- [ ] A machine with no koto on PATH, or a koto that refuses the command, doesn't fail staging or continuation: the review is staged with the same result as before, and the missing anchor is reported in the pass output, not as an error.
- [ ] A review session staged before this change has no anchor recorded; the next scheduled pass or continuation sets it, shown by a test that starts from a staged record with no anchor.
- [ ] `go vet ./...` and `go test ./internal/cli/...` pass, and the existing dispatch koto-dispatcher tests still pass unchanged.

**Dependencies**: None

### Issue 4: refactor(observe): share deferral facts with the scheduled pass

**Repo**: tsukumogami/niwa
**Group**: default

**Goal**: Move the observer's deferral fact gathering and reason words into
one function in `internal/observe` that both the observer's `Decide` and the
scheduled pass call, with the observer's behavior unchanged.

**Acceptance Criteria**:
- [ ] `observe.DueDeferral(in DueDeferralInput)` is a pure function over facts gathered by one `internal/cli` helper that both the scheduled pass and the observer call, and returns the first word of the design's closed due-deferral set that applies, or none: the existing `*-unreadable` words, `person-active`, `waiting-on-person`, `running-turn`, `held`, `daemon-down` and `not-armed` (dispatched kind only), with `SessionKind` as a new type and no import of `internal/due` (the caller applies `daily-cap` from the ledger); a table test covers each word, and a test shows a session started with `--interactive` and one past the observer's own daily limit get no due deferral from those facts. `Decide`'s table and outputs are unchanged.
- [ ] The observer's `Decide` obtains those facts and reason words by calling that function with the dispatched kind; no second copy of the checks or the words remains in `internal/observe`.
- [ ] Every existing test in `internal/observe` and every functional scenario touching the observer passes without any edit to the test files.
- [ ] Called with the dispatched kind on a host where the observer isn't allowed to act, the function returns the observer-not-allowed reason; a test covers it.
- [ ] Called with the review kind on the same host, the function never returns the observer-not-allowed reason; a test covers it, including a review session with no other deferral condition returning none.
- [ ] A table-driven test puts a session in each of the other five states in turn (person typed 29 minutes ago, standing on a dialog, turn or background task running, hold record present, daemon not running) and asserts the matching reason word, for both kinds (supports PRD AC12).
- [ ] A person last active 31 minutes ago, with no other condition, yields no deferral reason.
- [ ] When a source can't be read, the function reports that distinctly from "no reason", as the observer does today, and a test asserts the observer's existing cannot-tell decision is unchanged.
- [ ] The reason words the observer's decision line and the guide table print are unchanged (the existing test that checks the table against the constants still passes).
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
- [ ] The evaluator makes at most 50 reads per pass, spends them round-robin across sessions starting after the session where the last pass stopped, and takes the oldest question first within a session; the cursor is kept in the due store under its trust rules. A two-pass test exhausts the budget on early sessions in pass 1 and shows pass 2 starts at the next session; a read of one condition is cached for the rest of the pass.
- [ ] The GitHub client in `internal/github` has `PullState`, `RepoReadable` and `TagRef` calls that percent-encode each path segment and don't follow redirects (a 3xx answer is `unreadable`); a test with hostile owner, repository and tag values asserts the final request path, and a redirecting test server shows no second request is made.
- [ ] The store at `~/.niwa/w-<key>/due/` holds notices, held stamps, woken claims, the wake ledger, reported records and the read cursor, each with the schema value and fields the design's formats table fixes; files are written atomically at 0600, subdirectories pass the same trust check as the store, files are opened with `O_NOFOLLOW`, and reads refuse symlinks, other owners, group or world bits and oversized files, each with a test. A session id that fails `workspace.ValidSessionID` never becomes a path.
- [ ] `MarkReported`, `Reported` and `ClearReported` keep one `reported/<qid>.json` per question with reason `cant-be-met` or `holder-gone`; `ClearReported` treats a missing file as success.
- [ ] `LeaveNotice` writes a file holding exactly `{schema, session_id, question, left_at}` and `StampHeld` one holding exactly `{schema, session_id, checked_at, holds_due}`; a test with hostile question text and paths in the input shows none of it in either file.
- [ ] File names for a question identity are lowercase unpadded base32 and round-trip, so two identities never share a file; an identity outside the closed character set is refused and never becomes a path, and a claim whose stored `question` differs from the identity its name decodes to is treated as untrusted.
- [ ] `Claim` uses an exclusive create: of two concurrent claims for one identity exactly one returns true, and `Woken` is true afterward; `Confirm` sets `confirmed_at`, a claim left without it reads as started and not confirmed (PRD AC15), `Release` removes a claim only when called before delivery, and `Prune` removes a claim only for an identity the caller reports closed.
- [ ] `Notices` returns only validated identities, `RemoveNotice` treats an already-missing file as success, and two sessions' notices stay separate.
- [ ] The per-session wake ledger at `due/wakes/<sid>.json` gets one entry per wake (`AppendWake`), however many questions the wake names, loses that entry only through `RemoveWake` for a wake refused before sending, and otherwise prunes only entries older than 24 hours; tests show a three-question wake counts once, closing or removing questions doesn't reset the count, and a fourth wake inside 24 hours is reported over the cap until the earliest of three ages out (PRD AC27).
- [ ] The trust check on the due directory (owned by the user, mode 0700, not a symlink) fails closed with `store-untrusted`: with a wrong mode, a wrong owner or a symlinked directory, a test shows nothing is read from it or written to it.

**Dependencies**: Blocked by <<ISSUE:2>>

### Issue 6: feat(watch): add the due step to the scheduled pass

**Repo**: tsukumogami/niwa
**Group**: default

**Goal**: Add a due step to the scheduled `niwa watch --once` pass that finds
each covered session's due questions within a 30-second deadline, records
`came_due` once per question, leaves notices and held stamps for dispatched
sessions, and reports counts and reason words in `watch-status.json`.

**Acceptance Criteria**:
- [ ] The due step runs only on a `--scheduled` pass, after its staging and continuation work, and only while the pass lock is held; a hand-run `niwa watch --once` without `--scheduled` runs no due step; a pass started while another holds the lock runs no due step (PRD AC15). A test with a hanging koto fake shows the step ends within 35 seconds of starting and a newly requested review is still staged in the same pass; the status records `timeout`, and a koto fake that exits with an error gives `koto-error` (PRD AC21).
- [ ] `koto` is in `scheduledBinaries`. With koto missing from the filtered PATH the pass completes with its prior outcome and the status records `koto-absent`; with a koto version below the constant in `internal/due` it records `koto-too-old` (PRD AC22). Tests cover both.
- [ ] For each covered session (staged review records, dispatched sessions whose watched markers name this workspace, and sessions whose `held/` stamp says they hold a question with a due condition, so a dropped marker doesn't lose its holder), the step lists open questions at `anchor-<sid>` and keeps only those with a `due` field. On every pass it writes each covered dispatched session's `held/` stamp with `holds_due` true when any question still counts (open, with a due condition and no `woken/` record; for a gone holder also no `holder-gone` record), whether or not one has come due; a test with a condition months away shows the stamp true and no notice. A question with no condition is never evaluated or woken (PRD AC5). Sessions started by hand or in another workspace get no notice and no wake (PRD AC26).
- [ ] A question with an existing `woken/<qid>` record is skipped. A question found due gets `came_due` recorded once: a second pass over a still-deferred question records no second event, and the result is `recorded=false` both when koto already shows the event and when koto refuses it as a duplicate. A test asserts exactly one recording `CameDue` call across three passes.
- [ ] For a dispatched session, a due question produces `notices/<sid>/<qid>.json` and updates `held/<sid>.json`, both through the store's validated writes. A question not yet due (for example one day ahead) leaves no notice and no wake record (PRD AC3).
- [ ] A notice is removed when its question has closed (PRD AC4, AC23) or its holder is gone, and the removal succeeds if the file is already gone. A holder gone (a removed review instance, or a covered dispatched session the runner no longer lists, whether or not a live marker names it, read positively with `jobEntryGone`'s rule; an unreadable listing defers with `activity-unreadable` and changes no `reported/`, `held/` or notice state, tested) gets a `holder-gone` reported record for each question on the pass that finds it due, is counted on that pass only, has no notice left, and its `held/` stamp stays `holds_due: true` while any question still counts (open, with a due condition, no `woken/` record, no `holder-gone` record; a `cant-be-met` record doesn't stop it counting), then goes false; a test with a question woken and its session then gone, the question still open, shows the stamp false on the next pass; a test runs three passes over each kind, and a test with a session gone before its future time condition shows it reported only on the first pass after that time; a gone holder's question raised more than 90 days ago is reported `holder-gone` whether or not it came due, tested with a merged condition on a pull request that stays open (PRD AC13).
- [ ] A `woken/<qid>` record is pruned once koto shows its question closed, and a record for a question still open is kept, so a question is never woken twice; a test covers both.
- [ ] At most 10 questions with a due condition per session are evaluated, ordered by koto's raise time with ties broken by identity and counted after dropping questions with a `woken/` record or a `holder-gone` record; the rest report `over-cap`, a test with ten woken-open questions shows an eleventh still evaluated, and a test with a gone session holding twelve open questions shows the stamp false once all twelve are reported (the 90-day naming runs before the cap), and a test with questions from two koto sessions under one anchor shows the order is by raise time, not decision id. With `[watch] due_questions = false` the step records `disabled` and reads nothing, and a test confirms no koto call is made.
- [ ] An untrusted due directory (wrong owner, mode other than 0700, or a symlink) ends the step with `store-untrusted` before any read or write in it. A test covers each of the three cases.
- [ ] `watch-status.json` gains the `due` object with exactly the fields the design's formats table names (`ended`, the counts, `deferred` by reason word and `items`), and `niwa watch status` prints them (PRD AC19); an unreadable item carries `unreachable`, `rate-limited`, `not-visible`, `outside-workspace` or `over-horizon` as its reason (PRD AC10). A claimed-but-unconfirmed wake counts as lost on every pass until its question closes; a test shows the count on three consecutive passes and its removal after the question closes.
- [ ] Unreadable and cant-be-met conditions leave the question not due and name the condition and reason in the status; cant-be-met is reported once through a `reported/` record and not repeated on later passes, and the record is cleared when the condition next reads otherwise, so a reopened then closed pull request is reported again and a reopened then merged one wakes (PRD AC10, AC11).
- [ ] A `@critical` functional scenario against a real koto at the released version records a question with a past time condition at a session's anchor, runs one scheduled pass, and finds the `came_due` event in `koto decisions history` and the count in `niwa watch status`.
- [ ] `go vet ./...` and `go test ./...` pass, and the new step adds no resident process or timer (PRD AC20).

**Dependencies**: Blocked by <<ISSUE:1>>, <<ISSUE:3>>, <<ISSUE:5>>

### Issue 7: feat(watch): wake review sessions on due questions

**Repo**: tsukumogami/niwa
**Group**: default

**Goal**: Wake a staged review session from the scheduled pass when its
question is found due, exactly once, through the existing continuation path,
with functional scenarios proving the wake, the not-due case and the
closed-early case.

**Acceptance Criteria**:
- [ ] A review session whose time-condition question has come due is resumed by the first scheduled pass at or after that time, under the same session id, with a prompt naming the question identity; a `@critical` scenario against the released koto proves it (PRD AC1, AC16).
- [ ] The prompt is fixed wording plus question identities only; a unit test with instruction-like text in the question and in a pull request title and body shows none of it in the prompt (PRD AC17).
- [ ] The `woken/<qid>` claim is created with an exclusive create before delivery, `confirmed_at` is set after delivery, and a record with no `confirmed_at` is never retried by a later pass; a test that kills the pass between claim and delivery shows the next pass sends nothing and the record reads started-not-confirmed (PRD AC15).
- [ ] A due continuation makes no `GetPullHead` call and no clone fetch, writes no pending marker, and changes only `SettingsDigest` in the staged record; a staged record with `ContinuationHalted` set is reported `refused` with reason `halted` and gets no claim; any refusal from the core's `preStop` or `preWake` checks releases the claims and the ledger entry and reports the item `refused` with the core's reason; a copy-started or unconfirmed due wake keeps its claim, counts `lost` and leaves the staged record unhalted. A test covers each rule (PRD AC28 for the halted case).
- [ ] The 30-second deadline gates the start of each wake: with a clock past the deadline no new claim is taken and the question waits with `timeout`, and a wake claimed before the deadline completes under the retask core's bounds and is not counted `lost`; a test with an injected clock covers both (PRD R21).
- [ ] A claim is removed only when the wake is refused before anything was sent; a failed settings-digest check or a dropped sandbox setting sends nothing, leaves no claim, and the pass status names the question and the failed check (PRD AC24).
- [ ] Two questions due for one session on the same pass produce one resume naming both identities, two wake records and one ledger entry (PRD AC14).
- [ ] A review session continued for a new head in the pass's staging loop is not woken for a due question on that pass: the staging loop hands the due step the set of sessions it continued, the due step defers each with the running-turn reason without reading any fact source, and the first pass after that turn ends resumes it once with the due prompt; a test that stubs the runner listing and transcript as idle for that session shows no pass resumes it twice and the staging outcome is unchanged (PRD AC25).
- [ ] A review wake is deferred, with the closed-set reason word in the pass status and no claim written, for each of: a person typed within 30 minutes, a dialog, a running turn or background task, a hold record, and the daemon down; it is delivered once after the state clears (PRD AC12). The shared deferral function is called with the review kind.
- [ ] The "observer not allowed to act on this host" reason is not applied to a review session, so a host with the observer unarmed still wakes a due review session.
- [ ] A fourth wake within 24 hours is deferred with reason `daily-cap`, counted from the wake ledger, and is delivered on the first pass after 24 hours from the earliest of the three; a test shows closing questions does not reset the count (PRD AC27).
- [ ] A `@critical` scenario shows a question with a time condition one day ahead leaves the review session unwoken, with no claim and no notice (PRD AC3).
- [ ] A `@critical` scenario shows a question answered, settled or withdrawn before its time causes no wake, no `came_due` and no deferral entry (PRD AC4).
- [ ] A question that closes after it is found due but before delivery gets nothing sent and leaves no claim, and the review staging outcome of the pass is unchanged by any of these paths.
- [ ] `go vet ./...` and the unit and `make test-functional-critical` suites pass.

**Dependencies**: Blocked by <<ISSUE:4>>, <<ISSUE:6>>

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
- [ ] The guide explains the review wake through the continuation checks, that several due questions become one wake, and that the wake prompt is fixed wording plus question identities (PRD AC1, AC14, AC17).
- [ ] For dispatched sessions the guide documents the notice and held-stamp files the scheduled pass writes (their location, fields and lifetime) as the contract the observer's due path reads, and says where the observer's own behavior is documented rather than describing it as shipped here.
- [ ] The guide explains the once-per-question claim under `~/.niwa/w-<key>/due/woken/` and states the caps: 10 open due questions evaluated per session and 3 wakes per session in 24 hours (PRD AC15, AC27).
- [ ] The guide lists every status reason word (`timeout`, `koto-error`, `koto-absent`, `koto-too-old`, `unreadable`, `cant-be-met`, `holder-gone`, `store-untrusted`, `over-cap`, `daily-cap`, `outside-workspace`, `over-horizon`, `disabled`, `budget`, `halted`, the due-deferral words `person-active`, `waiting-on-person`, `running-turn`, `held`, `daemon-down`, `not-armed`, `unreachable`, `rate-limited`, `not-visible`) with a one-line meaning each, and a test confirms every word appears in the page and in the code that emits it.
- [ ] The guide documents the off switch, `due_questions = false` under `[watch]`, and what it changes for the due step (PRD AC22).
- [ ] The guide has a known-limitations section stating that a lost wake is counted on every pass and never retried, that `came_due` is a reminder and never an answer or a gate input, and that the store is per host.
- [ ] The guide covers the security notes an operator needs: conditions are untrusted and parsed from a closed grammar, nothing read reaches a prompt, the store fails closed with `store-untrusted`, and the residual same-user-write risk.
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
- [ ] When `niwa due check` exits 1 printing exactly one of `unknown-kind`, `malformed` or `outside-workspace`, the raise exits non-zero, its error text contains both the condition and that word, and no koto decision is recorded; one test per word (PRD AC9).
- [ ] Any other result from `niwa due check` (an unknown-subcommand error, an unrecognized word, empty output, another exit code) is treated as niwa too old or unusable: the raise is refused with an error saying so and no question is recorded; a fake-niwa test covers each case.
- [ ] The refusal cases in PRD AC9 each fail with no question recorded: a fourth kind (`release`), a time with text after the minute, a merged condition given as a URL, a condition containing a shell command, and a merged or tag condition naming a repository outside the workspace.
- [ ] Passing `--due` twice on one raise is refused as `malformed` with no question recorded (PRD AC9).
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
    classDef done fill:#c8e6c9
    classDef ready fill:#bbdefb
    classDef blocked fill:#fff9c4
    classDef needsDesign fill:#e1bee7
    class I1,I2,I3,I4 ready
    class I5,I6,I7,I8,I9,I10 blocked
```

**Legend**: Green = done, Blue = ready, Yellow = blocked, Purple = needsDesign

## Implementation Sequence

**Critical path:** Issue 2 -> Issue 5 -> Issue 6 -> Issue 7 -> Issue 8 (5
issues), with Issue 1 and the koto release gating Issue 6.

**Merge order:** koto (Issue 1), then niwa (Issues 2 to 8), then shirabe
(Issues 9 and 10). The koto release must be published before niwa's due step
and both shirabe items, and the niwa release carrying `niwa due check` before
shirabe's raise flag.

**Recommended order:**
1. Issues 1, 2, 3 and 4 -- independent, can start at once
2. Issue 5 -- after the grammar
3. Issue 6 -- after the koto release, the anchor and the store
4. Issue 7 -- after the due step and the shared deferral facts
5. Issue 8 -- once the review wake's behavior is final
6. Issues 9 and 10 -- after the koto release; Issue 9 also after the niwa release

**Parallelization:** Four items start at once. The shirabe carry-on (Issue
10) can proceed in parallel with all of niwa once koto is released.

**Outside this plan:** the observer's due path for dispatched sessions (the
notice reader, the koto re-check, the claim before delivery, the fixed due
prompt and the keep-watching rule) belongs to the work on the observer's wake
path. It reads the notices and held stamps Issue 6 writes and calls the
function Issue 4 shares, so it can start once Issue 6 lands; until then a due
question held by a dispatched session leaves a notice and no wake.
