---
schema: prd/v1
status: In Progress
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
absorbed:
  - docs/briefs/BRIEF-session-removal-keep.md
---

# PRD: removal keeps a session in use or waiting on purpose

## Status

In Progress

Absorbed [BRIEF-session-removal-keep](docs/briefs/BRIEF-session-removal-keep.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** niwa now records, for each dispatched session, whether a
person or the session chose interactive mode, whether it waits on a person,
and when a person last typed in it. The one rule that decides every removal
niwa makes on its own reads none of that, so a unit a person means to return
to can look finished. The owner's call is that removal must not tear down a
session in use or waiting on purpose, and that this happens inside the one
rule, not beside it.

**The outcome a user should get.** A person doesn't have to guard sessions
against removal. A unit made interactive by a recorded choice, holding a wait
record, or typed in recently stays, through every removal path the rule
covers. The rule's preview shows it kept with its reason in plain words and a
date when niwa looks again, a real pass agrees, and the listing of kept units
shows it beside every other keep. When the reason goes away, the unit is
judged like any other at the next pass. A session with no recorded mode isn't
kept for its mode alone, and keeps are still decided in one place.

**The journeys it has to serve.** A person sets a stopped worker interactive
to resume it tomorrow and finds it intact. A worker sets a wait record for a
person's call and is kept until the wait is cleared. A person who typed in an
auto session shortly before it stopped isn't cut off for the activity window.
A reviewer takes four stopped units the preview would remove, makes one
interactive, gives one a wait record, types in a third, and sees three kept
with reasons and dates, the fourth removed, and a real pass agreeing.

**Where its edges were drawn.** In: the rule reading the three recorded facts
and giving an ordinary keep from them, on every path that already defers to
it. Out: how the facts are recorded, the observer acting on stuck sessions,
resuming stopped sessions, a person's explicit removal of a named unit, and a
second place that decides keeps.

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
removed the next day. The cleanups after a failed dispatch or watch stage
and the backstop judge a unit without asking either. And the removal work
scoped in
niwa#549 is about to let niwa remove a stopped unit once a workspace command
says its work is over. That command answers whether the task is done, not
whether a person is about to return. Once it lands, a worker a person switched
to interactive to pick up tomorrow, a worker waiting for a person's call, and
a session a person was typing in an hour ago all look finished.

Removing any of them throws away the conversation and the working tree the
person was going to use, and nothing in the rule's output tells the person
beforehand that niwa sees their session that way.

## Goals

- A unit whose session was made interactive by a recorded choice, that holds
  a wait record, or in which a person typed recently is kept by the removal
  rule, through every removal path that already goes through the rule.
- The keep is an ordinary keep under the rule: it names its reason, carries a
  date when niwa will look again, and shows wherever the rule's kept units are
  shown.
- The preview and a real removal pass give the same answer for these units.
- When the reason goes away, the unit is judged like any other at the next
  pass.
- A session with no recorded mode is not kept for its mode.
- A person who deletes a session still frees its unit.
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
  want removal to hold off for the activity window after my last turn, so that a session I
  was in the middle of using isn't removed under me.
- As a developer who deleted a session I'm done with, I want its unit freed
  as before, even though its wait record or mode is still on file, so that
  deleting a session keeps meaning I'm finished with it.
- As a reviewer checking the feature, I want the preview to show which stopped
  units are kept for these reasons, with a reason and a look-again date, and a
  real pass to agree, so that I can trust the preview before a pass runs.
- As a developer with sessions dispatched before modes were recorded, I want
  those units judged exactly as before, so that the default `interactive`
  reading of an old session doesn't pin it forever.

## Requirements

**Terms.** A unit is an instance niwa created for a dispatched session. A
session is *stopped* when it isn't running and still exists, and *deleted*
when the agent's own record of it is gone: for Claude Code, its job entry no
longer exists. niwa can't tell a deleted Codex session from an idle one, so a
Codex session is never treated as deleted. A unit is *judged* when the rule's
checks decide whether it goes, which happens today for a Codex session idle
past the 24-hour grace, a deleted session, the backstop and the cleanups after
a failed dispatch or watch stage, and, once niwa#549 lands, for a stopped unit
marked over. The *facts* are the three records niwa#697 keeps per session:
the mode (with who set it and when), the wait record (with its reason and
when it was set), and the latest person-typed turn. A unit's sessions are
the sessions whose niwa session mapping names its instance; a unit with no
mapping, such as one the backstop judges, has no sessions and so no facts.
A recorded time more than a few minutes later than the pass's time can't be
trusted for a date: the fact still keeps, with no date, and is shown due, like
an unreadable record (R5). The design sets the allowed skew.

### Functional

**What keeps a unit**

- **R1** A judged unit is kept when any session mapped to its instance has a
  current mode of `interactive` set by `dispatch`, `person` or `agent`. A mode
  of `interactive` set by `not-recorded` is not a reason to keep.
- **R2** A judged unit is kept when any session mapped to its instance holds
  a wait record.
- **R3** A judged unit is kept when any session mapped to its instance has a
  latest person-typed turn, as niwa#697 defines it, less than the activity
  window before the time of the pass. The window is one fixed duration, named
  in one place in the code, and no shorter than 24 hours, the idle grace
  removal already allows a session nobody deletes.
- **R4** An activity of `none`, or `unknown` for any of niwa#697's reasons
  (`no-transcript`, `agent-unsupported`, `beyond-read`, `ambiguous-claim`), is
  not a reason to keep.
- **R5** A mode record or wait record that exists but fails niwa#697's strict
  read keeps the unit, with a reason naming which record could not be read.
  This follows the rule's existing stance that what it can't decide keeps.
- **R6** Facts belonging to a deleted session never keep a unit. Each session
  of a unit is read on its own: a deleted session's facts are ignored, and the
  unit's other sessions still count under R1 to R5.

**What a keep carries**

- **R7** Each keep under R1, R2, R3 or R5 is listed as its own reason,
  ordered by session id and then R1, R2, R3, R5, and holds the
  session id it came from and: for R1, the mode and who set it; for R2, the
  wait record's reason text; for R3, the time of the last person-typed turn;
  for R5, the record that could not be read.
- **R8** Each keep under R1, R2 or R3 carries a look-again date, worked out
  only from the
  facts, never from the time of the pass, so the same records give the same
  date in a preview and in a pass:
  - R3: the last person-typed turn plus the activity window. Past it, the keep
    no longer holds.
  - R1 and R2: the time the mode or the wait record was set, plus a fixed
    review period the design names, no shorter than the activity window.
    For a mode set by `dispatch`, the set time is when the launch record was
    written. Past the date, the keep still holds and is shown as due.
  - R5: no date; the keep is shown as due from the start, since an unreadable
    record needs a person now.
  A keep is never dropped for being past its date, except the R3 keep, whose
  date is the end of its reason.
- **R9** Every keep under these requirements appears in the rule's preview
  (text and JSON) and in the kept-unit lines a real pass already prints, with
  its reason, its date and, when it is due, the word `due` in text and a
  `due: true` field in JSON. Once niwa#549's listing of kept units exists,
  these keeps appear there in the same shape as any other held unit.

**One rule, every path**

- **R10** The facts reach the removal rule through one of the inputs it
  already has, in one place in niwa's removal code. No code outside the rule
  decides a keep from these facts, and no removal path adds a check of its own.
- **R11** Every removal that goes through the rule applies R1 to R9 the same
  way to the unit's sessions: the pass before dispatch, create and watch,
  `niwa reap`, the preview, the backstop and the cleanup after a failed
  dispatch or watch stage.
- **R12** For the same unit and the same records at the same time, the
  preview and a real pass give the same verdict and the same reasons and
  dates.
- **R13** A keep under these requirements lasts only as long as its fact. At
  the first pass after the mode returns to `auto`, the wait record is cleared,
  or the activity window ends, the unit is judged as if the fact had never
  been there.
- **R14** niwa#697's R23, which says reap and destroy read none of the facts,
  no longer holds for the removal rule. A person's `niwa destroy`, `niwa
  cleanup` and `niwa reset` still read none of them.

### Non-functional

- **R15** Reading the facts writes nothing: no keep record, no state file, no
  checkpoint, no mapping. The preview stays write-free.
- **R16** Reading activity reads no more of a transcript than niwa#697's read
  bound, and a pass that runs out of its existing time budget leaves every
  unit it didn't reach in place, as it does today.
- **R17** Reading the facts never prints, logs or stores message text from a
  transcript, as niwa#697 requires.
- **R18** The CLI guide and the removal documentation say which facts keep a
  unit, how the reason, date and due marker read, that a deleted session's
  facts don't keep, and that a session with no recorded mode is not kept for
  its mode.
- **R19** `go test ./...`, `go vet ./...` and the functional suite pass, and
  each acceptance criterion below has a named test.

## Acceptance Criteria

Tests run with a fixed clock, and "inside" or "outside" the window means one
minute before or after its end. The *baseline verdict* is the verdict an
otherwise identical unit gets with no mode record, no mode in its launch
record, no wait record and no transcript.

**The four units**

These three criteria need niwa#549's removal of stopped units marked over,
which is what makes the preview remove a stopped Claude unit at all. Until it
lands, the criteria after them check the same keeps on units judged today.
niwa#549 voids a retire mark when a session is active after it was written,
so each unit's facts are in place before its mark: a mark written first and
then voided leaves the unit unmarked, kept by niwa#549 rather than by these
keeps.

- [ ] Four stopped Claude units, each with one session and a retire mark,
      which the preview shows removed: after a person sets the first one's
      mode to interactive, the second one sets a wait record, and a
      person-typed turn inside the window is put in the third one's
      transcript, the preview shows those three kept and the fourth removed.
- [ ] Each of the three keeps names its session id and, in turn, `interactive`
      set by `person`, the wait record's reason text, and the time of the
      person-typed turn, with a look-again date: set time plus the review
      period for the first two, turn time plus the window for the third.
- [ ] A real pass over the same four units at the same clock removes only the
      fourth and keeps the other three with the same reasons and dates as the
      preview.
- [ ] Today, without niwa#549: two Codex units idle past the grace, one with
      a mode a person set to interactive and one with a wait record, are kept
      by the preview and by a real pass with the same reasons and dates, and a
      third with no facts is removed by both.
- [ ] Today, without niwa#549: a test that hands the rule a judged Claude
      unit whose session is stopped, not deleted, and whose last person-typed
      turn is inside the window gets a keep with the turn's time and the
      window's end as its date.

**What keeps and what doesn't**

- [ ] A unit whose mode is `interactive` set by `dispatch` is kept, naming
      `dispatch`; one set by `agent` is kept, naming `agent`.
- [ ] A unit whose mode reads `interactive` set by `not-recorded`, with no
      other fact, gets the baseline verdict.
- [ ] A unit whose mode was set to `interactive` by `dispatch` gets the launch
      record's write time plus the review period as its date.
- [ ] A unit whose activity reads `none`, `beyond-read`, `ambiguous-claim`,
      `no-transcript` or `agent-unsupported`, with no other fact, gets that
      same baseline verdict.
- [ ] A unit whose last person-typed turn is outside the window gets the
      baseline verdict; inside it, it is kept.
- [ ] A mode record that is a symlink, and one holding malformed JSON, each
      keep their unit, naming the mode record, with no date and marked `due`;
      a wait record that is a symlink, and one holding malformed JSON, do the
      same, naming the wait record.
- [ ] A unit with two sessions, one with no facts and one holding a wait
      record, is kept for the wait record.
- [ ] A unit with two sessions, one interactive and one holding a wait record,
      lists both reasons, ordered by session id, each with its own date.
- [ ] A Codex unit whose rollout record is gone entirely, with a wait record,
      is kept for the wait record.
- [ ] A Claude unit whose deleted session has an interactive mode, a wait
      record and a person-typed turn inside the window gets the baseline
      verdict; the same unit with a second, stopped session holding a wait
      record is kept for that wait record.

**Dates and change over time**

- [ ] With the clock moved past the review period, the interactive and
      waiting units are still kept, each marked due; with the clock moved
      past the window, the person-typed unit gets the baseline verdict.
- [ ] After the mode of the interactive unit returns to `auto` and the
      waiting unit's wait record is cleared, the next preview gives each the
      baseline verdict.

**Every path, one place**

- [ ] A unit whose mapped session holds a wait record is kept, with the same
      reason, by the pass that runs before dispatch, by the cleanup after a
      failed dispatch and by the cleanup after a failed watch stage; the same
      holds with an interactive mode in place of the wait record.
- [ ] The backstop's verdict on an unmapped instance is unchanged by a wait
      record on file for a session id no mapping names.
- [ ] `niwa destroy`, `niwa cleanup` and `niwa reset` each remove a unit with
      an interactive mode and a wait record as they did before this feature.
- [ ] A test in the suite lists every caller of niwa#697's mode, wait and
      activity readers and fails when one sits in removal code outside the one
      place the design names.
- [ ] Hashing every file under the workspace's `.niwa-launch/` and
      `.niwa/sessions/` trees, each instance tree and the workspace's
      directory under `~/.niwa/` before and after a preview over the four-unit
      fixture gives identical hashes; a real pass over units it keeps leaves
      the same hashes.

**Bounds and docs**

- [ ] A transcript larger than niwa#697's read bound, whose only person turn
      lies before the bound, yields `beyond-read` and the baseline verdict.
- [ ] A pass whose time budget a test hook exhausts after the first unit
      leaves the second unit's instance in place.
- [ ] With a transcript holding a unique marker string in a person turn, a
      search of the preview's and the pass's output, niwa's logs and every
      file they write finds no match.
- [ ] Once niwa#549's listing of kept units exists, it shows the three keeps
      from the four-unit criterion with their reasons and dates.
- [ ] The CLI guide states each point R18 lists.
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
- Changing the 24-hour idle grace for Codex sessions or the pass's time
  budget.

## Known Limitations

- The full four-unit check needs niwa#549's removal of stopped units marked
  over, because today a stopped Claude session's unit is never removed while
  the session exists. Before that lands, the keep changes what happens to a
  Codex unit idle past the grace and to units the backstop and the failed
  dispatch and watch cleanups judge.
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

- **A person deleting the session overrides its facts (R6).** Alternatives:
  let the facts keep a deleted session's unit. Chosen because deleting the
  session is the person's own act and niwa#549 already treats it as retiring
  what remains; keeping the unit after that would make a deletion free
  nothing. Only a Claude Code session can be told deleted (its job entry is
  gone); a Codex session that merely went idle is not a person's act, so its
  facts still apply.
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
- **An unreadable record keeps with no date, shown due at once (R8).**
  Alternatives: date it from the file's modification time or the pass time.
  The first is something the agent can set, the second breaks the preview and
  the pass agreeing; an unreadable record needs a person anyway.
- **Which input carries the facts is the design's call (R10).** The
  requirements pin only that it is an input the rule already has and that the
  keep is a keeping check with a reason and a date. Research found that the
  over answer niwa#549 defines runs before the rule and carries no date, which
  the design weighs.
- **Open questions from the brief.** The window, the look-again dates, the
  carrying input and what `unknown` activity counts as are settled above (R3,
  R4, R8, R10) or handed to the design with constraints.
