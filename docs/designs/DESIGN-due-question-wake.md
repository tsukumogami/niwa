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
