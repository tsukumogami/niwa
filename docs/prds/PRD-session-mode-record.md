---
schema: prd/v1
status: Draft
problem: |
  Whoever watches sessions started with niwa dispatch can't tell one waiting
  on purpose from one stuck on a prompt nobody will answer. The mode is a mark
  fixed at launch, the session's own reason to wait lives under separate
  "hold" naming as a retask guard, and nothing records when a person last
  typed in the session apart from niwa's own wakes.
goals: |
  For every dispatched session, niwa records whether a person is expected in
  it (interactive or auto, switchable by a person and, within a rule, by the
  session's agent), the session's wait record and reason, and when a person
  was last active in it, never counting niwa's own messages. All three read
  in one place, follow the session through stop, resume and restore, and go
  away when the session is reaped or destroyed.
upstream: docs/briefs/BRIEF-session-mode-record.md
---

# PRD: Session mode record

## Status

Draft

## Problem Statement

niwa starts background sessions with `niwa dispatch`, sometimes for a person
who will talk to the session and sometimes for unattended work. Some of those
sessions end up parked on a permission prompt or a question. The session
watcher (`niwa observe run`) notices that a session waits on a person, but it
can't say whether anyone is expected to answer. A session a person is working
with, waiting for their next message, looks the same as an unattended worker
that hit a prompt nobody will ever see.

Three facts would settle it, and niwa has none of them in a usable form:

- **Whether a person is expected in the session.** `niwa dispatch
  --interactive` writes `NIWA_DISPATCH_MODE` into the launch record and the
  worker's saved launch settings (niwa#623). The value is fixed at launch:
  Claude Code re-applies the saved settings on every wake, and resume and
  retask refuse any drift from the launch record. A person who starts talking
  to an unattended worker, or walks away from an interactive one, has no way
  to say so, and a session dispatched before the mark existed has no value.
- **Whether the session said it is waiting, and why.** `niwa wait set
  --reason` records a hold that retask respects and `niwa sessions` shows as
  `held_for_person` (niwa#666). The record exists, but it is named and shown
  as a retask guard, apart from everything else a watcher wants to read.
- **When a person last did something in it.** Nothing records it. The
  transcript holds turns people typed and turns niwa started (the dispatch
  prompt, a retask wake, a resume prompt), and Claude Code labels niwa's
  command-line prompts as typed, the same as a person's. niwa#691 records
  three times in a month that a coordinator stopped a session a person was
  actively using because nothing showed their recent activity.

Without these, a watcher either leaves every parked session alone, which
strands the stuck ones, or treats them all as stuck, which interrupts people.
Later work that acts on stuck sessions can't start until this record exists.

## Goals

- A person, a coordinator session or the session watcher reads one view of a
  dispatched session and sees its mode and who last set it, its wait record
  and reason, and when a person last typed in it.
- niwa's own wakes and messages never move the last-activity time.
- The person and the session's agent can change the mode as the work changes;
  each change says who made it, and an agent can't claim on its own that a
  person is present.
- A session dispatched before this change reads as interactive, with the
  reason that its mode was never recorded, and that default never by itself
  keeps it from removal.
- The facts follow the session through `niwa stop`, `niwa resume` and an
  instance restore, and go away with it on reap or destroy.

## User Stories

**Coordinator triages a parked session.** As a coordinator session, when the
watcher's record shows a worker I dispatched has sat at a permission prompt
for twenty minutes, I want to read its mode, wait record and last person
activity, so that I can tell "nobody is coming, it's stuck" (auto, no wait
record, no activity since dispatch) from "a person is working with it"
(interactive, active five minutes ago) and leave the second alone.

**Person takes over an unattended worker.** As a person who attaches to a
worker dispatched auto and starts typing to it, I want to switch it to
interactive and have the record show I did, so that watchers know a person is
there. My typing moves its last-activity time; niwa waking it for its own
reasons doesn't. When I'm done I switch it back to auto.

**Worker agent changes its own mode.** As the agent in a dispatched session,
when the part of my task that needed a person is done, I want to switch my
session to auto and have the record say I did. When a turn niwa started asks
me to switch back to interactive, the switch is refused; when a person types
and asks me to wait for them, the same switch goes through and is recorded as
that person's.

**Session records a reason to wait.** As a worker that reaches a point only a
person can decide, I want to record a reason to wait that readers see beside
my mode and activity, so that nobody mistakes the wait for a stuck prompt.
Once the person answers and the reason is cleared, the wait record is gone
from the facts.

**Facts outlive a stop and a restore.** As an operator who stops a session
with `niwa stop` and later runs `niwa resume`, or whose session's instance
is restored, I want the mode, wait record and last-activity time to read the
same as before, so that a stop doesn't erase what watchers rely on. When the
session is reaped or destroyed, all three go with it.

## Requirements

### Functional

**Which sessions**

- **R1** The facts cover exactly the sessions started with `niwa dispatch`,
  whether a person or another session dispatched them, including a session
  with no parent. Review sessions started by `niwa watch` and sessions created
  by the ephemeral-session hook have no facts: reading their facts reports
  that the session wasn't dispatched, and changing their mode is refused. The
  behaviour of `niwa watch` review sessions doesn't change.

**Mode**

- **R2** Every dispatched session has a current mode, `interactive` or `auto`.
  A session dispatched after this change starts in the mode it was dispatched
  with, recorded as set by the dispatch.
- **R3** A session dispatched before this change, with no recorded dispatch
  mode, reads `interactive` with a reason stating that its mode was never
  recorded. Nothing is written to such a session's records just to read it.
- **R4** A person can switch a session's mode in either direction from outside
  the session, naming the session. The change is recorded as a person's.
- **R5** The session's agent can switch its own session to `auto` at any time.
  The change is recorded as the agent's.
- **R6** The session's agent can switch its own session to `interactive` only
  in a turn a person typed (R12). The change is then recorded as a person's,
  noting it came from inside the session in that person's turn. In any other
  turn the switch is refused with a stable refusal word and nothing changes.
- **R7** A mode change from inside another session that names this one is
  refused, matching how `niwa wait clear --session` treats a call made inside
  a session.
- **R8** Switching the mode never changes the session's launch record, its
  saved launch settings or `NIWA_DISPATCH_MODE`, and never relaunches or wakes
  the session. `NIWA_DISPATCH_MODE` keeps meaning the mode the session was
  dispatched in; resume and retask keep their existing checks against it.
- **R9** The facts show the current mode, who set it (dispatch, person, agent,
  or not recorded), how a person's change arrived (outside the session, or a
  person-typed turn inside it), and when it was set.

**Wait record**

- **R10** The wait record is the record `niwa wait set` already writes. There
  is no second record. The facts show whether it is present, its reason and
  when it was set; clearing it with `niwa wait clear` removes it from the
  facts. Retask's refusal of a waiting session, the `held-for-person` refusal
  word and the `held_for_person` member of existing documents keep working.
- **R11** The facts present the record under wait naming, and the CLI guide
  and program-results guide explain that it is the same record retask guards
  on.

**Person activity**

- **R12** A turn counts as typed by a person only when the agent tool marks
  it as coming from a person and niwa did not deliver it. These never count:
  the dispatch prompt (including any instruction niwa prepends), retask and
  watch-continuation prompts, a `niwa resume` prompt, scheduled self-wakes
  (keep-alive), messages from other sessions, task notifications and other
  turns the agent tool marks as its own. A turn whose origin can't be read
  counts as not typed by a person.
- **R13** The facts show the time of the latest person-typed turn, or that
  no person has typed since dispatch. A session that has just been dispatched
  shows no person activity.
- **R14** When the activity time can't be determined (no readable transcript,
  or an agent whose transcript niwa can't read for this), the facts say it is
  unknown and why, rather than reporting no activity.
- **R15** Reading activity never decodes, prints, logs or stores message text.
  Only the origin and time of turns are read.

**Showing the facts**

- **R16** A one-session facts read prints the mode facts, the wait record and
  the activity time together, as text and as the `niwa.session.facts/v1`
  document (schema first, in the form of other niwa documents). It takes no
  lock, writes nothing and repairs nothing.
- **R17** `niwa sessions` shows each dispatched session's current mode and
  last person activity, in its text listing and in its `niwa.session.list/v1`
  rows. The text listing still never prints a session-written reason.
- **R18** A facts record that can't be read safely (wrong owner, wrong mode
  bits, a symlink, bad schema) reads as unreadable in the facts, the way an
  unreadable hold reads today, and never stops the listing.

**Lifecycle**

- **R19** The mode facts and the wait record survive `niwa stop` followed by
  `niwa resume`, and survive `niwa resume` rebuilding a session's instance
  that is gone while the session itself was never reaped or destroyed.
  Activity time reads the same after these as before.
- **R20** When resume moves a session to a new session id, its mode facts and
  wait record move with it and nothing is left under the old id.
- **R21** Reaping or destroying a session removes its mode facts and wait
  record with its mapping. If such a session is later resumed, it starts from
  its dispatched mode with no wait record.
- **R22** Neither the mode, the wait record nor the activity time is read by
  reap or destroy. None of them, including the interactive default of R3, is
  ever a reason to keep a session or instance.

**Docs**

- **R23** The CLI guide documents the facts read, the mode change, the agent
  rule and the activity rule. `docs/guides/dispatch-interactive-mode.md` says
  `NIWA_DISPATCH_MODE` is the mode at dispatch and points readers that need
  the current mode to the facts. The program-results guide documents the
  facts document, the new list members and any new refusal words.

### Non-functional

- **R24** The facts read and `niwa sessions` stay read-only and lock-free
  (R16). Reading activity for one session reads at most the transcript tail it
  needs, not the whole transcript on every call, and finishes within one
  second for a transcript of 50 MB on a local disk.
- **R25** The mode record is reachable by the session's agent only through
  niwa commands, the way the wait record is today (stored outside every
  instance with owner-only permissions). The agent rule is a guard against
  niwa-started turns flipping the mode, not a security boundary against an
  agent running as the same user.
- **R26** `go test ./...`, `go vet ./...` and the functional suite pass, and
  no committed content references a `wip/` path.

## Acceptance Criteria

- [ ] A session dispatched before this change (launch record with no dispatch
      mode) reads `interactive` in its facts with the not-recorded reason, and
      `niwa reap` removes it under the same conditions as before the change.
- [ ] A session dispatched with `--interactive` and one dispatched without it
      each read their dispatched mode, set by dispatch, with no wait record and
      no person activity, immediately after dispatch.
- [ ] After a person-typed turn in a dispatched session, the activity time
      equals that turn's time. After a `niwa retask` wake, a `niwa resume`
      prompt or a keep-alive self-wake, the activity time is unchanged.
- [ ] A message delivered from another session doesn't change the activity
      time.
- [ ] A turn with no readable origin doesn't change the activity time.
- [ ] A person switches a session auto to interactive and back from outside;
      after each switch the facts show the new mode, set by a person, from
      outside the session, with the time.
- [ ] The session's agent switches to auto in a turn nobody typed; the facts
      show auto, set by the agent.
- [ ] The session's agent switching to interactive in a turn niwa delivered is
      refused with a stable refusal word, and the facts are unchanged.
- [ ] The session's agent switching to interactive in a person-typed turn
      succeeds; the facts show interactive, set by a person, from inside the
      session.
- [ ] A mode change naming a session, made from inside a different session, is
      refused.
- [ ] After a mode switch, the launch record and saved launch settings are
      byte-for-byte unchanged, and a following `niwa retask` and `niwa stop` /
      `niwa resume` succeed.
- [ ] After `niwa wait set --reason R`, the facts show a wait record with
      reason R and its time; after `niwa wait clear`, the facts show none, and
      `niwa sessions --json` still carries `held_for_person` while the record
      exists.
- [ ] Only one wait record file exists per session; no second store is
      written.
- [ ] Mode, who set it, wait record and activity time read the same after
      `niwa stop` then `niwa resume` as before.
- [ ] After the session's instance directory is removed without reaping or
      destroying the session, `niwa resume` restores it and the mode facts and
      wait record read as before.
- [ ] When resume reports the session under a new id, the facts read under
      the new id match the old ones and no facts or wait record remain under
      the old id.
- [ ] After `niwa reap` or `niwa destroy` ends a session, no mode facts or wait
      record for it remain; resuming it afterwards shows its dispatched mode
      and no wait record.
- [ ] Reading the facts of a `niwa watch` review session reports it as not
      dispatched, a mode change for it is refused, and `niwa watch` behaves
      as before (its existing tests pass unchanged).
- [ ] The facts read's JSON output is a `niwa.session.facts/v1` document with
      `schema` first; running it creates, changes and locks no file.
- [ ] `niwa sessions` text and JSON show mode and last activity for dispatched
      sessions, and the text listing contains no wait reason.
- [ ] A facts record with wrong permissions reads as unreadable and the
      listing still completes.
- [ ] For a Codex-dispatched session, a person's mode switch succeeds, the
      agent's is refused, and activity reads unknown with a reason.
- [ ] No code path that reads a transcript for activity prints or stores
      message text (checked by a test feeding a transcript with known text and
      asserting it appears in no output or record).
- [ ] Activity for a 50 MB transcript is read in under one second on a local
      disk.
- [ ] The CLI guide, `docs/guides/dispatch-interactive-mode.md` and the
      program-results guide describe the facts, the mode change, the agent
      rule and the activity rule.
- [ ] `go test ./...`, `go vet ./...` and the functional suite pass, and `git
      grep 'wip/'` finds no reference in committed content added by this work.

## Out of Scope

- Acting on a session: dismissing a dialog, waking it or stopping it. The
  observer stays observe-only; acting on sessions is later work.
- The observer's record. It doesn't gain mode or activity members here; a
  reader that needs them uses the facts read.
- Review sessions started by `niwa watch`. They aren't dispatched and keep
  their current behaviour (R1).
- Mode facts inside koto, and shirabe skills that read the mode to change
  what they do.
- Removal's rule for which sessions to keep, beyond R22.
- Idle sessions with open work and nothing armed to wake them. They are a
  different problem.
- A history of mode changes. The facts carry the latest change only.
- Whether a program other than niwa and the session's agent, such as a desktop
  app, may set the mode. Left open.

## Known Limitations

- Claude Code's turn-origin labels are undocumented. If a future build stops
  writing them, R12 makes every turn count as not a person's, so activity
  stops moving and the agent can't switch to interactive. A person can still
  switch from outside.
- How Claude Code labels a keep-alive self-wake and a message typed through
  Remote Control hasn't been checked on a live session. The design has to
  check both: a self-wake labelled as typed would break R12 for kept-alive
  sessions unless niwa can tell it apart, and Remote Control typing must
  count.
- The transcript carries no per-person identity beyond the account that owns
  the session, so "recorded as a person's" can't say which person.
- The agent runs as the same user as niwa and could forge files niwa reads;
  R25 states the guard is not a security boundary.
- A session's facts are gone once it is reaped or destroyed (R21), so a
  session brought back after that starts over from its dispatched mode.

## Decisions and Trade-offs

**The facts belong to the session, not the instance directory.** The brief
asks for the facts to survive an instance restore and to go on reap or
destroy, while today a restore usually follows a reap or destroy. Keying the
facts to the session satisfies both: a restore of an instance whose session
niwa never ended keeps them; reap and destroy end the session and remove them.
The alternative, keeping them with the launch record until the transcript is
gone, would bring facts back after a reap, against the brief.

**A person-typed turn is "marked from a person and not delivered by niwa".**
Claude Code records niwa's command-line prompts (dispatch, retask, resume) as
typed, exactly like a person's input, so its labels alone can't separate
them. It does mark messages from other sessions, task notifications and its
own turns as not a person's. The requirement therefore subtracts niwa's own
deliveries and treats an unknown origin as not a person. How niwa knows its
deliveries is the design's choice.

**The current mode is new; the launch mark stays.** `NIWA_DISPATCH_MODE` lives
in the saved launch settings that Claude Code re-applies on every wake, and
resume and retask refuse any drift. Changing it would mean relaunching, which
breaks the session. So the current mode is a separate record seeded from the
launch mark, and the interactive-mode guide changes to say which is which.

**One wait record.** The hold that `niwa wait` writes is the wait record. The
facts show it under wait naming; existing members and refusal words stay so
nothing that reads them breaks.

**Who made a change.** The record says dispatch, person or agent, and for a
person whether the change came from outside the session or from a person's
turn inside it. Nothing finer is available.

**Messages from other sessions don't count as a person.** They come from
agents, not a person at the session, even though niwa didn't send them.

**A `niwa resume` prompt doesn't count as a person.** It reaches the session
through niwa, whoever ran the command; the person's next typed turn counts.

**Codex sessions get the facts, with limits.** Codex can't take
`--interactive` and has no in-session channel for niwa commands, so a person
can switch its mode but the agent can't, and activity reads unknown. This is
provisional and cheap to revisit.

**Facts follow a session to a new id.** Resume can move a session to a new id
and today leaves the hold behind, orphaned. Since the wait record is one of
the facts, moving all of them together fixes that.

**Latest change only.** A change history would need its own retention rule
and no reader asks for it. Each change is recorded with who made it at the
time, which meets the brief.
