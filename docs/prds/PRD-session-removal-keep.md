---
schema: prd/v1
status: Draft
problem: |
  niwa records each dispatched session's mode, wait record and last person
  activity, but the one removal rule every niwa removal goes through reads none
  of them. A unit a person made interactive, one waiting on a person, or one a
  person typed in shortly before it stopped looks finished to that rule. A
  Codex unit waiting on a person is already removed after a day idle, and the
  coming removal of stopped units a workspace command calls over widens the gap.
goals: |
  A person can count on removal leaving alone a unit whose session they made
  interactive, that waits on them, or that they used recently, through every
  removal that goes through the rule. They see the keep in the rule's preview
  and listing with its reason and a date when niwa looks again, a real pass
  agrees with the preview, and a session with no recorded mode is not kept for
  its mode. Keeps are still decided in one place.
upstream: docs/briefs/BRIEF-session-removal-keep.md
---

# PRD: removal keeps a session in use or waiting on purpose

## Status

Draft

## Problem Statement

niwa#697 gave every session started with `niwa dispatch` three recorded
facts: its current mode (`interactive` or `auto`, with who set it: `dispatch`,
`person`, `agent`, or `not-recorded` for a session dispatched before modes were
recorded), its wait record (`niwa wait set --reason`), and when a person last
typed in it. `niwa sessions` shows them. That change also promised, in its
requirement R23, that reap and destroy read none of them, so removal stayed
exactly as it was.

Removal goes through one rule, `internal/removal`, which judges every unit
niwa removes on its own: the pass before dispatch, create and watch, `niwa
reap`, its preview `niwa reap --verdict-only`, the backstop for an unmapped
instance, and the cleanup after a failed dispatch or watch stage. The rule
keeps a unit when any of its checks keeps it, and it already fails toward
keeping when it can't decide.

None of the rule's checks can see the three facts, and that matters in cases
that exist today. A Codex session counts as gone after a day without work, so
a Codex worker that set a wait record and stopped to wait for a person is
removed the next day. A Claude session's unit is kept while its session
exists, but the rule judges it again once that session is gone, without
asking whether a person meant to come back. And the removal work scoped in
niwa#549 is about to let niwa remove a stopped unit once a workspace command
says its work is over. That command answers whether the task is done, not
whether a person is about to return. Once it lands, a worker a person switched
to interactive to pick up tomorrow, a worker waiting for a person's call, and
a session a person was typing in an hour ago all look finished.

Removing any of them throws away the conversation and the working tree the
person was going to use, and nothing in the rule's output tells the person
beforehand that niwa sees their session that way.

## Goals

- A unit whose session a person made interactive, that holds a wait record, or
  in which a person typed recently is kept by the removal rule, through every
  removal path that already goes through the rule.
- The keep is an ordinary keep under the rule: it names its reason in plain
  words, carries a date when niwa will look again, and shows wherever the
  rule's kept units are shown.
- The preview and a real removal pass give the same answer for these units.
- When the reason goes away, the unit is judged like any other at the next
  pass.
- A session with no recorded mode is not kept for its mode.
- There is still exactly one place that decides a keep.

## User Stories

- As a developer who switched a stopped worker's session to interactive so I
  can resume it tomorrow, I want removal to leave its unit in place and tell me
  why, so that I find the conversation and working tree intact when I come
  back.
- As the owner of a worker that set a wait record because it needs my call on
  a design question, I want its unit kept until the wait is cleared, so that
  my answer reaches a session that still exists.
- As a developer who typed in an auto session shortly before it stopped, I
  want removal to hold off for a while after my last turn, so that a session I
  was in the middle of using isn't removed under me.
- As a reviewer checking the feature, I want the preview to show which stopped
  units are kept for these reasons, with a reason and a look-again date, and a
  real pass to agree, so that I can trust the preview.
- As a developer with sessions dispatched before modes were recorded, I want
  those units judged exactly as before, so that the default `interactive`
  reading of an old session doesn't pin it forever.

## Requirements

### Functional

**What keeps a unit**

- **R1** A unit is kept when any session mapped to its instance has a current
  mode of `interactive` recorded by a choice: set by `dispatch` (the session was
  dispatched interactive), by `person`, or by `agent`. A mode of `interactive`
  set by `not-recorded` is not a reason to keep.
- **R2** A unit is kept when any session mapped to its instance holds a wait
  record, the record `niwa wait set` writes.
- **R3** A unit is kept when any session mapped to its instance has a latest
  person-typed turn, as niwa#697 defines it, within a fixed window before the
  pass's time. The design names the window. It is no shorter than the day
  removal already allows a session that is never deleted (the 24-hour idle
  grace), so that stopping for the night never loses a session a person was
  using.
- **R4** An activity of `none`, or `unknown` for any reason (no transcript, an
  agent whose origins niwa can't read, a turn beyond what niwa reads, an
  ambiguous claim), is not a reason to keep.
- **R5** A mode record or wait record that exists but fails its strict read
  keeps the unit, with a reason saying which record could not be read. This
  follows the rule's existing stance that what it can't decide keeps.
- **R6** None of R1 to R5 applies to a session the person deleted (its agent's
  record of the session is gone, as the rule's liveness reads it). Deleting a
  session is the person's own decision, and the rule's other checks still
  protect anything unique in the unit. A session that counts as gone for any
  other reason, such as a Codex session idle past the grace, still keeps its
  unit under R1 to R3.

**What a keep carries**

- **R7** Each keep under R1, R2, R3 or R5 names its reason in words a person
  can act on: the mode and who set it, the wait record's reason, or the time
  of the last person-typed turn, with the session it came from.
- **R8** Each such keep carries a look-again date. For R3 it is the end of the
  window after the last person-typed turn, after which that keep no longer
  holds. For R1, R2 and R5 the design names the date, derived only from
  recorded times (when the mode or wait was set), so that the same records
  give the same date in a preview and in a pass. A keep past its date under
  R1, R2 or R5 still keeps and is shown as due for a look, never removed for
  being past its date.
- **R9** Every unit kept under these requirements appears in the rule's
  preview and in the rule's listing of kept units, beside every other keep,
  with its reason and date. Where niwa#549's listing exists, these keeps
  appear there in the same shape as any other held unit.

**One rule, every path**

- **R10** The facts reach the removal rule through one of the inputs it
  already has, in one place in niwa's removal code. No code outside the rule
  decides a keep from these facts, and no removal path adds a check of its own.
- **R11** Every removal that goes through the rule applies R1 to R9 the same
  way: the pass before dispatch, create and watch, `niwa reap`, the preview,
  the backstop and the cleanup after a failed dispatch or watch stage.
- **R12** For the same unit and the same records at the same time, the
  preview and a real pass give the same verdict and the same keeping reasons.
- **R13** A keep under these requirements lasts only as long as its fact. At
  the first pass after the mode returns to `auto`, the wait record is cleared,
  or the activity window ends, the unit is judged as if the fact had never
  been there.
- **R14** niwa#697's R23, which says reap and destroy read none of the facts,
  no longer holds for the removal rule. A person's `niwa destroy`, `niwa
  cleanup` and `niwa reset` still read none of them.

### Non-functional

- **R15** Reading the facts never writes anything: no keep record, no state
  file, no checkpoint. The preview stays write-free.
- **R16** Reading activity stays within the transcript read bound niwa#697
  set, and reading the facts for a pass fits the pass's existing time budget.
  A unit the budget doesn't reach is left in place, as today.
- **R17** Reading the facts never prints, logs or stores message text from a
  transcript, as niwa#697 requires.
- **R18** The CLI guide and the removal documentation say which facts keep a
  unit, how the reason and date read, and that a session with no recorded mode
  is not kept for its mode.
- **R19** `go test ./...`, `go vet ./...` and the functional suite pass, and
  the functional suite covers the acceptance criteria below.

## Acceptance Criteria

- [ ] Four stopped test units whose sessions are gone to the rule and which
      the preview says it would remove: after one session is switched to
      interactive by a person, one gets a wait record, and a person-typed turn
      is recorded in the third's transcript shortly before it stopped, the
      preview shows those three kept, each with its reason and a look-again
      date, and the fourth still removed.
- [ ] A real removal pass over the same four units removes only the fourth and
      keeps the three, with the same reasons as the preview.
- [ ] A unit whose session was dispatched interactive is kept, with a reason
      naming `dispatch` as who set the mode.
- [ ] A stopped unit whose session has no recorded mode (its mode reads
      `interactive` set by `not-recorded`) and no other fact is shown by the
      preview with the same verdict it gets with the session-facts reading
      turned off, and is not kept for its mode.
- [ ] A unit whose session's activity reads `unknown` (a Codex session, or a
      missing transcript) and has no other fact is not kept for activity.
- [ ] A unit whose latest person-typed turn falls just outside the window is
      not kept for activity; one just inside it is kept, with the window's end
      as its date.
- [ ] A Codex unit idle past the grace with a wait record is kept by a real
      pass, with the wait reason.
- [ ] A Claude unit whose session the person deleted, with an interactive mode
      and a wait record still on file, gets the verdict it would get without
      those facts.
- [ ] A mode record replaced by a symlink keeps its unit, with a reason naming
      the unreadable mode record.
- [ ] After the mode is switched back to `auto` and the wait record cleared,
      the next preview judges both units as if neither fact had existed.
- [ ] A unit with two mapped sessions, one auto with no facts and one holding a
      wait record, is kept for the wait record.
- [ ] A keep under R1 whose date has passed is still kept and shown as due.
- [ ] The rule's listing of kept units shows the three keeps from the first
      criterion with their reasons and dates.
- [ ] A search of niwa's removal callers finds the facts read in one place,
      feeding the rule, and no other code path that keeps or spares a unit
      because of a mode, a wait record or activity.
- [ ] The preview writes nothing: the launch store, the instance and the state
      files are byte-identical before and after it.
- [ ] `go test ./...`, `go vet ./...` and the functional suite pass.

## Out of Scope

- A second place that decides a keep, in any removal path that already defers
  to the rule.
- Changing how the mode, the wait record or activity is recorded, changed,
  moved on re-key, or removed; niwa#697 owns that.
- The observer acting on a session stuck on a prompt, and resuming stopped
  sessions.
- The workspace command that says a unit is over, the retire mark, the keep
  record's file format, the kept set and the listing itself; niwa#549 owns
  them, and this feature feeds into them.
- A person's explicit `niwa destroy`, `niwa cleanup` or `niwa reset` of a
  named unit.
- Review sessions started by `niwa watch`, which niwa#697 left out of the
  facts and which therefore never carry them.
- The sweep of hook-made subagent worktrees, which judges worktrees rather
  than units and has no dispatched session.
- A command for a person to write a keep by hand.

## Known Limitations

- The rule's listing of kept units is niwa#549's to build. Until it lands,
  the preview and the pass's kept-unit lines are the listing; R9's second
  sentence applies from then on.
- A resume that re-keys a session and fails to move its facts leaves them
  under the old id. The rule reads facts by the ids the unit's mappings name,
  so such facts don't keep the unit.
- A launch record swept after Claude Code dropped the transcript takes the
  dispatched mode with it. A session dispatched interactive that nobody
  switched since then reads `not-recorded` and is no longer kept for its mode.
- A Codex session's activity is always `unknown`, so only its mode and wait
  record can keep it.
- An agent can set a wait record by design, so a worker can keep its own unit
  by waiting. That is the intended use; the date and the due state are what
  bring a long wait in front of a person.

## Decisions and Trade-offs

- **A person deleting the session overrides the facts (R6).** Alternatives:
  let the facts keep a deleted session's unit, or ignore deletion. Chosen
  because deleting the session is the person's own act and niwa#549 already
  treats it as retiring the unit; keeping the unit after that would make a
  person's deletion fail to free anything until a date passes. A session gone
  for any other reason is not a person's act, so the facts still apply.
- **Unknown activity doesn't keep; unreadable records do (R4, R5).**
  Alternatives: treat both as keeping (the rule's general stance) or neither.
  Activity is `unknown` for every Codex session and every session whose
  transcript has gone, so counting it would keep those units for good and
  undo the idle grace. An unreadable mode or wait record is rare, points at
  something wrong, and is exactly what the rule's fail-toward-keeping stance
  is for.
- **Past-date keeps still keep (R8).** Alternatives: expire the keep at its
  date. Chosen to match how niwa#549 treats a hold past its review date:
  listed as due, never removed for lateness. A wait record or a person's
  choice stays true until someone changes it; the date only brings it in
  front of a person.
- **The window is at least a day (R3).** Alternatives: the observer's
  30-minute window for leaving a session alone. That window governs whether to
  nudge a session, which costs nothing to get wrong; removal can't be undone,
  and its existing idle grace is a day for the same reason.
- **Which input carries the facts is the design's call (R10).** The
  requirements pin only that it is an input the rule already has and that the
  keep is a keeping check with a reason and a date. Research found that the
  over answer niwa#549 defines runs before the rule and carries no date, which
  the design weighs.
- **Open questions from the brief.** The window, the look-again dates, the
  carrying input and what `unknown` activity counts as are settled above (R3,
  R4, R8, R10) or handed to the design with constraints.
