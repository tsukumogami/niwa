---
schema: prd/v1
status: In Progress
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
absorbed:
  - docs/briefs/BRIEF-session-mode-record.md
---

# PRD: Session mode record

## Status

In Progress

Absorbed [BRIEF-session-mode-record](docs/briefs/BRIEF-session-mode-record.md); carried in Absorbed Brief.

The brief was folded into this PRD and has no separate file; the link above is
the absorption record the document format requires, and the brief's content is
the Absorbed Brief section below.

## Absorbed Brief

The brief framed the gap from the watcher's side. Sessions started with
`niwa dispatch` sometimes park on a permission prompt or a question, and
whoever watches them, a person, a coordinator session or the session watcher,
can't tell a session waiting for a person on purpose from one stuck on a
prompt nobody will answer. Three facts would settle it: whether a person is
expected in the session, whether the session said it is waiting and why, and
when a person last typed in it. niwa has none of them in a usable form, and
niwa#691 shows coordinators stopping sessions people were actively using
because nothing showed recent activity.

The outcome it set: one view of a dispatched session shows its mode and who
last changed it, its wait record and reason, and when a person last typed,
with niwa's own wakes never moving that time. Older sessions read as
interactive with the reason given, and that default never keeps a session
from cleanup. The person and the agent can change the mode, each change says
who made it, an agent can't talk its way into "a person is here", and the
facts follow the session through stop, resume and restore and go with it on
reap or destroy.

Its five journeys (a coordinator triaging a parked session, a person taking
over an unattended worker, a worker agent changing its own mode, a session
recording a reason to wait, and the facts outliving a stop and a restore) are
the user stories below. Its boundary is carried by the requirements and Out
of Scope. It drew on `docs/designs/current/DESIGN-session-watcher-accuracy.md`,
`docs/guides/session-watcher.md`, `docs/guides/dispatch-interactive-mode.md`
and `docs/guides/ephemeral-session-instances.md`.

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
for a while, I want to read its mode, wait record and last person activity,
so that I can tell "nobody is coming, it's stuck" (auto, no wait record, no
activity since dispatch) from "a person is working with it" (interactive,
active a few minutes ago) and leave the second alone. The durations are
examples; this work sets no threshold.

**A watcher scans every session.** As the session watcher or a coordinator
looking across a workspace, I want `niwa sessions` to show each dispatched
session's mode and last person activity in one listing, so that I can pick
out the sessions worth a closer look without reading each one's facts.

**An older session isn't misread.** As a coordinator looking at a session
dispatched before this change, I want it to read as interactive with the
reason that its mode was never recorded, so that I don't treat a session a
person may be using as unattended, while reap still removes it on the same
terms as before.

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

Terms used below. **Inside a session** means the call runs with
`CLAUDE_CODE_SESSION_ID` set, the way `niwa wait` tells today; the session it
names is the one acted on. A person running a niwa command from a session's
own shell is therefore treated as that session's agent. **From outside**
means the variable is unset and the call names the session. **The turn a call
runs in** is the latest prompt-bearing turn in the session's transcript at the
moment niwa receives the call. All times are RFC 3339 in UTC, to the second:
a set time is niwa's clock when it wrote the change, and an activity time is
the timestamp the transcript records for the turn.

### Functional

**Which sessions**

- **R1** The facts cover exactly the sessions started with `niwa dispatch`,
  whether a person or another session dispatched them, including a session
  with no parent. Review sessions started by `niwa watch` and sessions created
  by the ephemeral-session hook have no facts: reading their facts, or
  changing their mode, is refused with `not-dispatched`. The behaviour of
  `niwa watch` review sessions doesn't change.
- **R2** A facts read or mode change naming no session the workspace knows is
  refused with `unknown-target`, and one matching more than one session with
  `ambiguous-target`. A mode value other than `interactive` or `auto`, or a
  missing one, is refused with `usage`.

**Mode**

- **R3** Every dispatched session has a current mode, `interactive` or `auto`.
  A session dispatched after this change starts in the mode it was dispatched
  with, recorded as set by `dispatch`.
- **R4** A session dispatched before this change, with no recorded dispatch
  mode, reads `interactive`, set by `not-recorded`, with the reason "mode
  not recorded at dispatch". Reading it writes nothing. Its first mode change
  writes a mode record like any other session's, after which it reads the new
  mode and who set it, and the not-recorded reason is gone.
- **R5** A person can switch a session's mode in either direction from
  outside, whether the session is running or stopped. The change is recorded
  as set by `person`, arriving `outside`.
- **R6** The session's agent can switch its own session to `auto` in any turn.
  The change is recorded as set by `agent`.
- **R7** The session's agent can switch its own session to `interactive` only
  when the turn the call runs in is person-typed (R13). The change is then
  recorded as set by `person`, arriving `in-session-turn`. Otherwise it is
  refused with `person-turn-required` and nothing changes; that includes the
  case where niwa delivered a turn after the person's and before the call.
- **R8** A call from inside one session that names a different session is
  refused with `session-context` and changes nothing.
- **R9** A switch to the mode the session already has succeeds, changes
  nothing (who set it and when stay as they were) and says the mode was
  unchanged. Two changes made at once leave one of them in force, whole; the
  record is never left partly written.
- **R10** Switching the mode never changes the session's launch record, its
  saved launch settings or `NIWA_DISPATCH_MODE`, starts no process, appends
  nothing to the transcript and never wakes the session.
  `NIWA_DISPATCH_MODE` keeps meaning the mode the session was dispatched in;
  resume and retask keep their existing checks against it.
- **R11** The facts show the current mode, who set it (`dispatch`, `person`,
  `agent` or `not-recorded`), for a person's change how it arrived (`outside`
  or `in-session-turn`), and when it was set.

**Wait record**

- **R12** The wait record is the record `niwa wait set` already writes. There
  is no second record. The facts show it under the name `wait`: whether it is
  present, its reason and when it was set. Clearing it with `niwa wait clear`
  removes it from the facts. Retask still refuses a waiting session with
  `held-for-person`, and the `held_for_person` member of the `niwa sessions`,
  `niwa stop` and `niwa resume` documents stays.

**Person activity**

- **R13** A turn is person-typed only when the agent tool marks it as coming
  from a person and niwa did not deliver it. How niwa knows its own
  deliveries is left to the design; it must hold whatever niwa recorded for
  them. These never count: the dispatch prompt (including any instruction
  niwa prepends), retask prompts, watch-continuation prompts, a `niwa resume`
  prompt, scheduled self-wakes (keep-alive), messages from other sessions,
  task notifications and any other turn the agent tool marks as not a
  person's. A turn typed by a person through Remote Control counts. A turn
  whose origin can't be read (the origin fields missing, an unknown origin
  value, or a line that doesn't parse) counts as not person-typed.
- **R14** The facts show one of: the time of the latest person-typed turn;
  `none`, meaning niwa can tell no person has typed since dispatch; or
  `unknown` with a reason. A session that has just been dispatched shows
  `none`.
- **R15** Activity reads `unknown` rather than `none` whenever niwa can't be
  sure: reason `no-transcript` when the transcript is missing or can't be
  read, `agent-unsupported` when niwa can't read origins for the session's
  agent (Codex), and `beyond-read` when the latest person-typed turn isn't
  within what niwa reads (R25) and niwa holds no earlier result for the
  session. It never reports `none` or an older time in those cases.
- **R16** Reading activity never prints, logs or stores message text from the
  transcript. Recognising a niwa delivery may compare against what niwa
  recorded at delivery, in memory only.

**Showing the facts**

- **R17** A one-session facts read prints the mode facts, the wait record and
  the activity together, as text and as a `niwa.session.facts/v1` document
  with `schema` as its first member. The text form shows the wait reason; it
  takes no lock, writes nothing and repairs nothing.
- **R18** `niwa sessions` shows each dispatched session's current mode and
  last person activity, in its text listing and in its `niwa.session.list/v1`
  rows. In text, activity shows the time, `none` or `unknown`; in JSON it is
  an object with the time, or the `none` or `unknown` state and the unknown
  reason. Sessions without facts (R1) show no value. The text listing never
  prints a wait reason.
- **R19** A mode record that is a symlink, isn't owned by the user, has
  permissions wider than owner read and write, is over its size limit, has a
  bad schema or names a different session reads as `unreadable` in the facts
  and the listing. The list is exhaustive. The listing goes on past it and
  shows the other sessions as usual.

**Lifecycle**

- **R20** The mode facts and the wait record, their set times included, are
  unchanged by `niwa stop` followed by `niwa resume`, and by `niwa resume`
  rebuilding a session's instance that is gone while the session itself was
  never reaped or destroyed. Activity reads the same after these as before.
- **R21** When resume moves a session to a new session id, its mode facts and
  wait record move with it and nothing is left under the old id. A mode
  change that arrives naming the old id after the move is refused with
  `unknown-target`.
- **R22** Reaping or destroying a session removes its mode facts and wait
  record with its mapping. A mode change naming it afterwards is refused with
  `unknown-target`. If such a session is later resumed, it starts from its
  dispatched mode, set by `dispatch`, with no wait record.
- **R23** Reap and destroy read neither the mode, the wait record nor the
  activity. No value of any of them, including the default of R4, is a
  reason to keep a session or instance.

**Docs**

- **R24** The CLI guide documents the facts read, the mode change, the inside
  and outside rule, the agent rule and the activity rule.
  `docs/guides/dispatch-interactive-mode.md` states that
  `NIWA_DISPATCH_MODE` is the mode at dispatch and names the facts read as
  where the current mode is. `docs/guides/program-results.md` documents the
  `niwa.session.facts/v1` document, the new `niwa.session.list/v1` members,
  and the reason words `not-dispatched` and `person-turn-required`, and moves
  the facts kind out of its reserved kinds.

### Non-functional

- **R25** The facts read and `niwa sessions` take no lock and write nothing.
  Reading activity for one session reads at most 8 MiB of its transcript per
  call.
- **R26** The mode record lives outside every instance with owner-only
  permissions (file 0600, directory 0700), so the session's agent reaches it
  only through niwa commands, as with the wait record today. The agent rule
  is a guard against niwa-started turns flipping the mode, not a security
  boundary against an agent running as the same user.
- **R27** `go test ./...`, `go vet ./...` and the functional suite pass, and
  no committed content references a `wip/` path.

## Acceptance Criteria

Transcript cases below are checked against transcript fixtures carrying the
origin labels Claude Code writes. For the keep-alive self-wake and Remote
Control cases, the fixture uses the labels the design records from a live
session.

**Which sessions and errors**

- [ ] A dispatched session with no parent session has facts like any other.
- [ ] A facts read and a mode change for a `niwa watch` review session and for
      an ephemeral-hook session are each refused with `not-dispatched`, and
      `niwa watch`'s existing tests pass unchanged.
- [ ] A facts read and a mode change naming an unknown session id are refused
      with `unknown-target`; a mode change with value `manual` or no value is
      refused with `usage`.

**Mode**

- [ ] A session dispatched with `--interactive` and one dispatched without it
      read `interactive` and `auto`, set by `dispatch`, with no wait record
      and activity `none`, immediately after dispatch.
- [ ] A session whose launch record has no dispatch mode reads `interactive`,
      set by `not-recorded`, with the not-recorded reason, and reading it
      leaves the launch store's file tree byte-for-byte unchanged.
- [ ] After a person switches that older session to auto, it reads `auto`, set
      by `person`, and the not-recorded reason is gone.
- [ ] A person switches a running session auto to interactive and back from
      outside, and switches a stopped session; after each switch the facts
      show the new mode, set by `person`, arriving `outside`, with a time.
- [ ] The agent switches to `auto` in a niwa-delivered turn and, separately,
      in a person-typed turn; both read `auto`, set by `agent`.
- [ ] The agent's switch to `interactive` in a niwa-delivered turn is refused
      with `person-turn-required` and a nonzero exit, and the facts are
      unchanged.
- [ ] The agent's switch to `interactive` in a person-typed turn succeeds and
      reads `interactive`, set by `person`, arriving `in-session-turn`.
- [ ] With a person-typed turn followed by a niwa delivery in the transcript,
      the agent's switch to `interactive` is refused with
      `person-turn-required`.
- [ ] A mode change run inside one session naming another is refused with
      `session-context`.
- [ ] A switch to the current mode reports it unchanged and leaves who set it
      and the set time as they were.
- [ ] Two mode changes run concurrently leave a record that parses and holds
      one of the two values.
- [ ] After a mode switch, the launch record and the saved launch settings are
      byte-for-byte unchanged, the transcript has no new line, no new agent
      process is running, and a following `niwa retask` and `niwa stop` then
      `niwa resume` succeed.

**Wait record**

- [ ] After `niwa wait set --reason R`, the facts show `wait` with reason R and
      its time, `niwa sessions --json` carries `held_for_person`, and `niwa
      retask` on the session is refused with `held-for-person`; after `niwa
      wait clear`, the facts show no wait record.
- [ ] Only one wait record file exists for the session in the launch store.

**Person activity**

- [ ] After a person-typed turn, activity equals that turn's timestamp.
- [ ] Activity is unchanged by each of: the dispatch prompt with the
      keep-alive instruction prepended, a retask prompt, a watch-continuation
      prompt, a `niwa resume` prompt, a keep-alive self-wake, a message from
      another session, and a task notification.
- [ ] A Remote Control typed turn moves activity to its timestamp.
- [ ] A turn with no origin fields, one with an unknown origin value, and a
      line that doesn't parse each leave activity unchanged.
- [ ] A session with no transcript reads activity `unknown` with reason
      `no-transcript`, not `none`.
- [ ] A transcript whose only person-typed turn sits more than 8 MiB before
      its end, read with no earlier result held, reads `unknown` with reason
      `beyond-read`, not `none`.
- [ ] A test reads a transcript fixture with a known marker string in its
      message text; the marker appears in no output, log line or record niwa
      writes.

**Showing the facts**

- [ ] The facts read's JSON output parses as a `niwa.session.facts/v1`
      document with `schema` first; its text output shows the mode, who set
      it, the wait record with its reason and the activity.
- [ ] Running the facts read and `niwa sessions` leaves every file under the
      workspace root and the launch store unchanged, and both complete while
      another process holds the instance lock.
- [ ] `niwa sessions` text and JSON show mode and activity (time, `none` or
      `unknown`) for dispatched sessions and no value for others, and the text
      output contains no wait reason.
- [ ] A mode record that is a symlink, one owned by another user, one with
      mode 0644, one over the size limit, one with a bad schema and one naming
      another session each read `unreadable`, and a listing with one such
      record among good ones shows the good ones normally.

**Lifecycle**

- [ ] Mode, who set it, its set time, the wait record with its set time, and
      activity are identical before `niwa stop` and after `niwa resume`.
- [ ] After the session's instance directory is removed without reaping or
      destroying the session, `niwa resume` restores it and the same fields are
      identical.
- [ ] When resume reports the session under a new id, the facts under the new
      id equal the old ones, no mode record or wait record remains under the
      old id, and a mode change naming the old id is refused with
      `unknown-target`.
- [ ] After `niwa reap` or `niwa destroy` ends a session, no mode record or
      wait record for it remains, a mode change naming it is refused with
      `unknown-target`, and resuming it afterwards shows its dispatched mode,
      set by `dispatch`, and no wait record.
- [ ] Reap and destroy remove an older session (no recorded mode), an
      `interactive` session, a session with a wait record and a session with
      person activity a minute old under the same conditions as before this
      change.
- [ ] A new mode record is created outside every instance directory with file
      mode 0600 in a 0700 directory.

**Codex**

- [ ] A Codex-dispatched session reads `auto`, set by `dispatch`, activity
      `unknown` with reason `agent-unsupported`, and a person's switch from
      outside succeeds.

**Docs and checks**

- [ ] The CLI guide has entries for the facts read and the mode change that
      state the inside and outside rule, the agent rule and the activity rule.
- [ ] `docs/guides/dispatch-interactive-mode.md` says `NIWA_DISPATCH_MODE` is
      the mode at dispatch and names the facts read for the current mode.
- [ ] `docs/guides/program-results.md` lists `niwa.session.facts/v1` among the
      document kinds (not under reserved kinds), its members, the new
      `niwa.session.list/v1` members, and the words `not-dispatched` and
      `person-turn-required`.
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
- Removal's rule for which sessions to keep, beyond R23.
- Idle sessions with open work and nothing armed to wake them. They are a
  different problem.
- A history of mode changes. The facts carry the latest change only.
- Whether a program other than niwa and the session's agent, such as a desktop
  app, may set the mode. Left open.

## Known Limitations

- Claude Code's turn-origin labels are undocumented. If a future build stops
  writing them, R13 makes every turn count as not a person's, so activity
  stops moving and the agent can't switch to interactive. A person can still
  switch from outside.
- How Claude Code labels a keep-alive self-wake and a message typed through
  Remote Control hasn't been checked on a live session. The design has to
  check both: a self-wake labelled as typed would break R13 for kept-alive
  sessions unless niwa can tell it apart, and Remote Control typing must
  count.
- The transcript carries no per-person identity beyond the account that owns
  the session, so "recorded as a person's" can't say which person.
- A person running a niwa command in a session's own shell is treated as the
  agent, because niwa tells inside from outside only by
  `CLAUDE_CODE_SESSION_ID`. Such a person switches from another terminal.
- The agent runs as the same user as niwa and could forge files niwa reads;
  R26 states the guard is not a security boundary.
- A session's facts are gone once it is reaped or destroyed (R22), so a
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
`--interactive`, sets no `CLAUDE_CODE_SESSION_ID`, and niwa can't read origins
from its transcript. A person can switch its mode from outside, and activity
reads `unknown`. A call its agent makes looks like one from outside, the same
gap `niwa wait` has today, so the agent rule doesn't bind a Codex session.
This is provisional and cheap to revisit.

**Refusal words.** The new refusals reuse niwa's existing words where they
fit (`unknown-target`, `ambiguous-target`, `session-context`, `usage`) and add
two: `not-dispatched` and `person-turn-required`. Naming them here lets the
criteria check exact strings.

**Activity reads at most 8 MiB, and says `unknown` past it.** Reading the
whole transcript on every listing would make `niwa sessions` slow on long
sessions. A bounded read could miss an old person turn, so the requirement
forbids reporting `none` or a stale time in that case; whether niwa keeps an
earlier result to avoid `unknown` is the design's choice.

**Facts follow a session to a new id.** Resume can move a session to a new id
and today leaves the hold behind, orphaned. Since the wait record is one of
the facts, moving all of them together fixes that.

**Latest change only.** A change history would need its own retention rule
and no reader asks for it. Each change is recorded with who made it at the
time, which meets the brief.
