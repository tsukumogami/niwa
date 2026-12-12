---
schema: brief/v1
status: Draft
problem: |
  niwa records each dispatched session's mode, wait record and last person
  activity, but the one removal rule every niwa removal goes through reads none
  of them. A stopped unit a person is using, or one waiting on purpose for a
  person's answer, looks to that rule exactly like a finished one.
outcome: |
  A person who made a session interactive, left it waiting, or typed in it just
  before it stopped can count on removal leaving that unit in place, and sees
  in the rule's own preview and listing that it was kept, why, and when niwa
  will look at it again. A session with no recorded mode is treated as before.
motivating_context: |
  niwa#697 shipped the per-session facts and, by its requirement that reap and
  destroy read none of them, deliberately left removal unchanged. The scoped
  removal work in niwa#549 is about to let niwa remove stopped units that a
  workspace command calls over, which makes the gap real: a session stuck on a
  prompt with nobody there is the case the observer work will move along, and a
  session waiting on purpose must not be torn down by removal in the meantime.
---

# BRIEF: removal keeps a session in use or waiting on purpose

## Status

Draft

The downstream PRD owns the requirements and the DESIGN owns how the facts
reach the rule. This brief stops at the framing.

## Problem Statement

Since niwa#697, niwa knows three things about every session it dispatched:
whether the session is `interactive` or `auto` and who set that, whether the
session holds a wait record (written by `niwa wait set` with a reason), and
when a person last typed in it. `niwa sessions` shows all three. On purpose,
nothing in removal reads them: that change's requirements say reap and destroy
read neither the mode, the wait record nor the activity.

Removal itself goes through one rule. `internal/removal` evaluates every unit
niwa removes on its own, in a fixed order of checks (liveness, hold, records,
repository, outside, named files), and keeps the unit when any check keeps it.
Today a unit whose Claude Code session still exists is kept by liveness, so
the gap is mostly latent. It stops being latent with the removal work scoped in
niwa#549, which lets niwa remove a stopped unit once a workspace command says
it's over, and adds a dated keep record and a listing of kept units. That work
asks whether the unit's work is done. It doesn't ask whether a person is about
to come back to it.

So once a stopped unit can be removed, three kinds of unit look finished to the
rule when they aren't: one a person deliberately made interactive so they could
return to it, one whose agent left a wait record because it needs a person's
answer, and one a person was typing in shortly before it stopped. Removing any
of them throws away the conversation and working tree the person was about to
use. The person has no way to see, ahead of a removal, that niwa would treat
their session that way, and nothing tells them afterwards why it went.

## User Outcome

A person working with dispatched sessions doesn't have to guard them against
removal. If they switched a session to interactive, if its agent is waiting on
them with a wait record, or if they typed in it recently, the unit stays,
through every path niwa removes by: the pass before dispatch and create, `niwa
reap`, and the rest.

They can see this happen before it matters. The rule's preview shows the unit
kept, with the reason in plain words ("session is interactive, set by person")
and a date when niwa will look at it again; a real pass agrees with the
preview; and the rule's listing of kept units shows it beside every other keep.
When the reason goes away, because the mode went back to auto, the wait
cleared, or the activity aged out, the unit is judged like any other at the
next look.

A session with no recorded mode, dispatched before niwa#697, isn't kept just
because its mode reads interactive by default. And nobody has to learn a second
place where keeps are decided: there's still one rule.

## User Journeys

**A person returns to a stopped worker.** A worker stopped mid-task. Its owner
runs `niwa mode set <session> interactive` because they mean to pick it up
tomorrow. The next removal pass keeps the unit, naming the interactive mode
and who set it, with a look-again date. The person resumes it the next day and
finds it intact.

**A worker waits for an answer.** A worker hits a decision only a person can
make, runs `niwa wait set --reason "needs the owner's call on the schema"` and
stops. Removal keeps the unit and names the wait reason. Once the person
answers and the wait is cleared, the unit goes back to being judged like any
other at the next pass.

**A person was just typing.** A person typed in an auto session an hour before
it stopped. Removal keeps the unit for a bounded window after that turn, names
the time of the last person-typed turn, and, once the window is over, lets the
ordinary rule decide.

**A reviewer checks the rule.** A reviewer takes four stopped units that `niwa
reap --verdict-only` says would be removed, makes one interactive, gives one a
wait record, types in a third, and previews again. Three are kept with their
reasons and look-again dates and the fourth is still removed. A real pass
gives the same result, and the listing of kept units shows the three. A fifth
unit, dispatched before modes were recorded, is treated like any other.

## Scope Boundary

**In:**

- Feeding the three facts (a recorded interactive mode, a wait record, recent
  person activity) into the existing removal rule through one of its existing
  inputs, so the keep is an ordinary keep: reason, look-again date, listed.
- Every removal that already goes through the rule gets the behaviour at once,
  because the facts enter in one place.
- The rule's preview and a real removal pass giving the same answer for these
  units.
- A session whose mode reads interactive only because nothing was recorded at
  dispatch is not kept for its mode.
- Lifting, for the rule's own reads only, the earlier promise that removal
  reads none of the three facts.

**Out:**

- Any second place that decides a keep, in any of the removal paths that
  already defer to the rule.
- Changing how the mode, the wait record or activity is recorded or changed;
  that shipped in niwa#697 and stays as it is.
- The observer acting on a session stuck on a prompt, and resuming stopped
  sessions; both are separate work.
- Deciding when a unit's work is over, the dated keep itself and the listing
  of kept units; this feature uses them as niwa#549 defines them and adds no
  new removal machinery.
- A person deliberately destroying a unit by name: that explicit act stays
  theirs to make.
- Review sessions started by niwa's pull-request watcher, which niwa#697 left
  out of the facts.

## Open Questions

- How recent is "recently"? The window after the last person-typed turn.
- How far out is the look-again date for each of the three reasons?
- Which of the rule's existing inputs carries the facts: niwa's own answer to
  whether a unit is over, or keep records niwa writes from the facts?
- What does an activity of `unknown` (no transcript, an agent niwa can't read)
  count as?
