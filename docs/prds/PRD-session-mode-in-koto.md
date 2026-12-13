---
schema: prd/v1
status: In Progress
problem: |
  niwa's observer decides what to do about a dispatched session standing on a
  dialog from a mode and a wait record only niwa keeps. Workflows record the
  questions they put to people in koto, and koto keeps its own record of each
  agent session. So an auto session that raised a question to its owner and
  stands on the dialog for it is stopped as if stuck, the answer never
  reaches it, and a mode changed through koto is invisible to the observer.
goals: |
  In a workspace that connects niwa's questions to koto, koto holds the one
  answer to a session's mode, with who set it and when, and the observer acts
  on that answer by its next pass. An auto session waiting on a question to a
  person keeps the dialog for it, and is woken and told when the question is
  answered on the same host. koto works the same with niwa absent.
absorbed:
  - docs/briefs/BRIEF-session-mode-in-koto.md
---

## Status

In Progress

Absorbed [BRIEF-session-mode-in-koto](docs/briefs/BRIEF-session-mode-in-koto.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** The session-watch work gave niwa a mode record and a
wait record, and the observer now stops a dialog nobody is there to answer.
Workflows record their questions to people in koto instead, and koto keeps
its own record of each agent session. So two systems answer "who is this
session waiting on?" and the observer asks only one. A workspace owner feels
that three ways: an auto worker that correctly asks its owner and stands on
the dialog is stopped with a false "nobody answered" note; the owner's
answer never reaches the worker; and a mode changed where the workflow runs
changes nothing the observer reads.

**The outcome a user should get.** One answer to "what mode is this
session in, and who is it waiting on?", acted on by the observer's next pass
wherever the mode was changed, with its source named. A worker waiting on
its owner keeps that one dialog while the question is open, and is woken and
told when the owner answers on the same host; an answer from another host
wakes nothing and the owner resumes the worker by hand. Someone using koto
without niwa sets and reads modes and lists open questions with no mention
of niwa. The journeys behind this are the User Stories below; the scope
boundary is the Requirements and Out of Scope.

## Problem Statement

niwa's observer looks at every dispatched session on a host every two
minutes. When it finds an auto-mode session standing on a dialog that nobody
has touched for ten minutes, it stops the dialog and resumes the session
with a note saying nobody was there to answer. It decides that from three
facts niwa keeps for itself: the session's mode, a wait record saying the
session waits for a person on purpose, and when a person last typed in it.
The mode is written at dispatch and changed with niwa's own command. The
wait record exists only if someone ran niwa's command to set it.

Workflows don't use those records. A workflow that needs a person to decide
something raises a question in koto, addressed to that person, and koto
keeps that question, its answer, and a record of the agent session that
raised it. koto names that record after the runner's session id, the same id
niwa keys its own records on.

So a worker in auto mode that does exactly what its workflow says (raises a
question to its owner and puts the dialog up) looks stuck to the observer
and gets stopped with a message that is false. When the owner answers,
nothing tells the worker. And an owner who changes a session's mode where the
workflow runs, in koto, changes nothing the observer reads.

The milestone this PRD serves states the outcome: koto records each agent
session's mode with who set it and when, answers a question about one
session's mode fast enough to ask on every pass, and niwa reads that mode
along with the questions koto already keeps.

## Goals

- A workspace owner changes a session's mode in one place and the observer
  acts on the new mode by its next pass, naming where it read it.
- A worker in auto mode that asks its owner a question keeps the dialog for
  that question while it is open, and no other dialog gets that protection.
- When the owner answers on the same host, the worker is woken and told its
  question was answered.
- Someone using koto without niwa can set and read a session's mode and list
  its open questions, and never sees niwa named.

## User Stories

**Owner switches a running session to interactive.** As a workspace owner
watching a dispatched worker, I want to switch it to interactive through koto
from any terminal on the host, so that by the observer's next pass niwa shows
it as interactive with koto as the source, stops treating its dialogs as
abandoned, and koto can tell me afterwards who set the mode and when.

**A worker sets its own mode.** As an agent running in a session whose
workflow tells it a person will now drive, I want to record that in koto
from inside my turn, so that the record says an agent set it from inside the
session and the observer reads the same mode everyone else does.

**Auto worker asks its owner and waits.** As a worker running in auto mode
that reaches a decision reserved for my owner, I want to raise the question
in koto and stand on its dialog without being stopped, so that when the
owner answers on the same host I am woken and told the question was
answered.

**Owner changes the mode through niwa after dispatch.** As an owner who
reaches for niwa, I want a mode switch made with niwa after dispatch to
reach koto, so that the mode koto reports and the mode the observer acts on
never disagree.

**Answer given on another host.** As an owner answering from a laptop while
the worker runs on a desktop, I want nothing on the desktop to wake the
worker for that answer, so that a wake only ever follows an answer the
host itself saw, and I resume the worker myself.

**koto on its own.** As a developer using koto on a machine without niwa, I
want to set and read a session's mode and list its open questions, so that
koto's session records are useful without niwa and nothing in them depends
on it.

## Requirements

### Terms

- **Connected workspace**: a workspace whose niwa configuration points
  niwa's mode question at a command and marks that command's answer as
  final (R5).
- **Agent session record**: the record koto keeps of one agent session,
  named after the runner's session id. When the runner resumes or clears a
  session under the same id, koto may open a **successor record** for it;
  the successor belongs to the same agent session.
- **Same host**: the machine whose koto store the session's own record lives
  in. An answer is given on the same host when koto wrote the answer into
  that store on that machine, rather than receiving it from another machine.
- **Shielding question**: a question that is open in koto, was raised by the
  session's agent session record (or, when the dialog names the question's
  identity, by a workflow session koto records that agent session as
  running), is addressed to a person, and is tied to the dialog the session
  stands on (R12).
- **Question end states**: koto closes a question as answered, settled,
  withdrawn or moot. Only "answered by a person" counts as answered below;
  every other closing counts as closed without an answer.
- **The observer's limits**: a pass every 120 seconds; a dialog must stand 10
  minutes before an act; at most 3 attempts per dialog, 6 wakes per session per
  24 hours and 12 acts per host per hour; a 5-second default time limit per
  workspace command (at most 20 seconds); a 30-second budget per pass for
  workspace commands. These are today's values and this feature doesn't
  change them.

### Functional

**R1. koto keeps a session's mode.** koto records a mode for each agent
session record. A recorded mode carries its value (R2), who set it
(`person` or `agent`), how (`outside`, from outside the session, or
`in-session`, from a turn inside it), when, and its origin: `launch` when it
is the starting value (R7) or `set` when a command set it. koto's own
commands set and read it. An agent may set its own session's mode from inside
its turn, and the record says so.

**R2. Mode values.** koto stores and prints a mode as `attended` (a person
drives this session) or `unattended` (nobody is expected to answer its
dialogs), the words koto already uses for run mode. niwa reads `attended` as
`interactive` and `unattended` as `auto`. Any other value is refused when
set and is a failed read (R11) when read.

**R3. The mode follows successor records.** A successor record carries the
mode of the record it succeeds, with the original who, how, when and origin,
until the mode is set again.

**R4. Reading one session's mode.** koto answers a read of one session's
mode, with who set it, how, when and its origin, by reading that session's
own record and its successor chain only, never by scanning every session
koto keeps.

**R5. Connected workspace.** A workspace connects through its own niwa
configuration, using the existing per-question command tables, with a
setting on the mode question's table that marks its answer as final. A
workspace without that setting is unchanged by R6 to R16, and no koto command
runs during its passes on this feature's behalf.

**R6. koto has the final say.** In a connected workspace, the mode the
command reports is the session's mode for every niwa decision and view that
reads one: the observer's decision, its act-time re-checks, the orphan and
due-question features' mode gates, the removal rule that decides whether an
instance may be removed (in every pass and cleanup that applies it, and in its
re-read just before removing), and niwa's own session view. niwa's recorded
mode is used only as the starting value (R7).

**R6a. Removal never goes against koto's mode.** In a connected workspace, an
instance whose session koto records as `attended`, or whose mode can't be read
from koto, is never removed, whatever else would allow it: a deleted session,
a mark saying its work is over, or a workspace command answering that it is
over. For a session koto has no mode for yet, removal keeps the instance
whenever niwa's own record would keep it, and lets nothing go that niwa's
record alone would keep.

**R7. niwa supplies the starting value.** When niwa dispatches, resumes or
retasks a session in a connected workspace, it hands koto niwa's current
recorded mode for that session in koto's own terms. For a fresh dispatch
that is the dispatch mode. Where a person or agent has switched the mode
through niwa since, it is that switch. koto records it as the session's mode
with origin `launch`, who `person`, how `outside`, and the time the record
was opened, unless a mode was already recorded. A session dispatched before its workspace was
connected, which koto holds no mode for, is given niwa's recorded mode the
first time a pass reads it, as a set with niwa's who and how.

**R7a. A final setting that can't take effect is named.** When a session's
dispatch recorded that its workspace marks the mode answer final, but the
workspace's root isn't one niwa reads answers for, the observer leaves the
session alone under its own reason word rather than deciding on niwa's own
record, and niwa's dispatch and mode commands warn with the same word.

**R8. A mode switched through niwa reaches koto.** In a connected workspace,
a switch made with niwa's mode command after dispatch is sent to koto over the
same contract (R17), with niwa's own who (`person` or `agent`) and how
(`outside` or `in-session`) for the switch, which koto records as given. niwa
reports the switch only once koto has recorded it. If koto refuses the value,
the session has no record, or the command fails or times out, niwa's
command exits non-zero, names the failure, and leaves niwa's own record
unchanged.

**R9. Re-read on every pass.** In a connected workspace, the observer asks
each watched, live session's mode on every pass, before deciding it, and
treats the answer as a snapshot for that pass only. Nothing read on one pass
is reused on the next.

**R10. The source is named.** Wherever niwa shows a session's mode in a
connected workspace (its session view and the observer's decision record),
it shows the mode, the source the answer names, who set it, how, and when.
koto's answer names koto as its source. A field the answer leaves out is
shown as `not-recorded`, never filled in from niwa's own record.

**R11. A failed read decides nothing.** When the mode can't be read (the
command exits non-zero, runs past its time limit, prints something that
isn't one valid answer, answers `undecided`, or reports that the session has
no record), the observer leaves the session alone for that pass with a
reason word naming which of those happened, counts no attempt, and asks
again next pass. niwa never falls back to its own recorded mode in a
connected workspace.

**R12. A dialog for an open question to a person stands.** In a connected
workspace, when an auto session stands on a question dialog and a shielding
question exists for it, the observer leaves the dialog standing with a
reason naming that question's identity. A question is tied to the dialog
when the dialog's text names the question's identity or its question text is
exactly the question's text. A permission prompt, a question dialog with no
tied question, and a question addressed to an agent or a session are
decided as they are today. Interactive sessions are unaffected: their
dialogs are already left alone.

**R13. Answered on the same host: wake and tell.** When a shielding question
is answered by a person on the same host, the next pass on which the
observer's limits allow an act wakes the session through the observer's
existing wake path. The message it receives names the question's identity
and says it was answered. On a host where the observer isn't armed, the pass
records that it would have woken the session and wakes nothing. Each answered
question is told at most once. When more than one shielding question is tied
to the dialog, the dialog stands while any is open, and the wake names every
tied question answered on the same host. If the session has left the dialog
by the pass that sees the answer, nothing wakes it: this feature never wakes
a session that isn't standing on the dialog.

**R14. Answered elsewhere: nothing wakes.** When a shielding question is
answered on another host, nothing on this host wakes or stops the session
for it. The dialog stays standing on every pass until it ends, and each
decision record names the question as answered elsewhere.

**R15. Closed without an answer.** When a shielding question is closed
without a person's answer, it stops shielding. From the next pass the dialog
is decided as any other dialog, and no wake names that question.

**R16. niwa asks through a koto command.** niwa learns everything it reads
from koto by running a koto command. It never opens a file in koto's store.

**R17. One contract.** niwa's questions to koto use the question and answer
contract niwa already uses to ask a workspace command about a session. This
feature widens it in four places and no others: the mode answer gains
optional who, how, when, origin and source fields and one reserved reason
value for a session with no record; the mode question's table gains the final
setting (R5); a mode switch is a new question on the same contract (R8); and
the answer about a dialog's question says whether a tied question is open
and, once closed, how it closed and whether on the same host, with the
identities of the tied questions kept alongside the hold.

**R18. koto reports what niwa needs.** koto's commands report, for a question,
whether it is open, how it closed, who closed it, and whether the closing was
written on the same host, and list one session's open questions with their
identity, text and addressee. Each works with niwa absent.

**R19. koto stands alone.** With koto installed and niwa absent, setting and
reading a session's mode and listing its open questions all work. None of
koto's commands, help text, or output contains the word "niwa", and none
reads a niwa file or environment variable.

### Non-functional

**R20. Fast single-session mode read.** On a host where koto keeps 5,000
sessions, each of ten consecutive reads of one session's mode through koto
returns in under two seconds.

**R21. Bounded pass cost.** Mode reads draw on the observer's 30-second
per-pass budget for workspace commands. A session whose read doesn't fit in
what is left is left alone that pass with the budget reason, and the next pass
asks it before any session that wasn't skipped. niwa's session list spends at
most 30 seconds on koto reads per invocation, and one session's view at most
20; a session past the budget shows its mode as unavailable with the budget
reason, never niwa's own value. A removal read that runs out of time keeps
the instance.

**R22. Existing shapes kept.** The orphan decision return and due-question
wake features keep their request, answer, record and kept-state shapes. This
feature adds to them only new values and new optional fields.

## Acceptance Criteria

Unless a criterion says otherwise, it runs in a connected workspace on one
host with the observer armed and koto's start hook installed.

Mode in koto:

- [ ] Setting a session's mode to `attended` through koto from outside the
      session, then reading it, prints `attended`, `person`, `outside`, origin
      `set`, and the time of the set. (R1)
- [ ] An agent setting its own session's mode from inside its turn reads back
      with who `agent` and how `in-session`. (R1)
- [ ] Setting a mode to any word other than `attended` or `unattended` is
      refused with a non-zero exit and leaves the recorded mode unchanged.
      (R2)
- [ ] After a mode is set and the runner session is resumed so that koto
      opens a successor record, reading the mode returns the same value, who,
      how, time and origin. (R3)
- [ ] Reading one session's mode on a store of 5,000 sessions opens no other
      session's record, shown by a file-open trace. (R4)
- [ ] On a host with 5,000 koto sessions, each of ten consecutive reads of one
      session's mode takes under two seconds. (R20)

niwa reading the mode:

- [ ] Setting a dispatched session's mode to `attended` through koto, then
      letting one pass run, makes niwa's session view show `interactive`,
      source koto, who, how and time, and the pass's decision record for that
      session names the same. (R6, R9, R10)
- [ ] With the session `unattended` in koto and `interactive` in niwa's own
      record, the pass decides it as auto; reversed, it decides it as
      interactive. (R6)
- [ ] A session dispatched in auto mode, with no mode ever set in koto, reads
      as `unattended` from koto with origin `launch`, who `person`, how
      `outside`, and the time koto opened its record. (R7)
- [ ] When a mode was set in koto before the starting value arrives, the
      starting value doesn't replace it. (R7)
- [ ] When the mode is changed in koto after one pass has read it and before
      the next, the next pass's decision uses the new mode. (R9)
- [ ] When the mode command exits non-zero, when it runs past its time limit,
      when it prints an unknown word, when it answers `undecided`, and when the
      session has no koto record, each case leaves the session alone with its
      own reason word, counts no attempt, and the next pass asks again. (R11)
- [ ] With twenty watched sessions whose mode reads each take under one
      second, all mode reads finish inside the 30-second pass budget. With a command slowed so the budget runs out, the
      sessions not asked are left alone with the budget reason and are the
      first asked on the next pass. (R21)
- [ ] In a workspace without the final setting, every existing observer test
      passes unchanged and a process trace of a pass shows no koto command.
      (R5)
- [ ] An instance whose session was deleted, or which carries a mark saying
      its work is over, is kept by the removal pass when koto records its
      session `attended`, including when the mode was set in koto after the
      last observer pass, and the keep names koto as the source. The same
      instance is kept when the mode command fails or times out during the
      removal read, and when the mode changes to `attended` between the
      removal rule's first read and its re-read before removing. (R6, R6a)
- [ ] A session dispatched in auto mode whose mode a person then switched to
      interactive through niwa, and which is then resumed, reads as
      `interactive` from koto, not as the dispatch mode. A session dispatched
      before its workspace was connected, with an interactive switch in
      niwa's record, reads from koto as `attended` after the first pass. (R7)
- [ ] A session dispatched while its workspace marked the mode answer final,
      in a workspace whose root isn't registered, is left alone by the
      observer with its own reason word, and niwa's dispatch warns with that
      word. (R7a)

Switching through niwa:

- [ ] Switching a session's mode with niwa's mode command from outside the
      session makes koto report the new value with who `person`, how
      `outside`. (R8)
- [ ] With koto refusing the switch, and separately with the koto command
      missing from the path, niwa's command exits non-zero, names the failure,
      and niwa's view still shows the old mode. (R8)

Questions and dialogs:

- [ ] An auto session that raises a question to its owner in koto, then
      stands on a dialog whose text names the question's identity for more
      than 10 minutes, is left standing with a reason naming that identity.
      (R12)
- [ ] The same, with the dialog's question text equal to the question's text
      and no identity, is also left standing. (R12)
- [ ] The same session standing on a permission prompt while that question is
      open is decided exactly as with no question open. (R12)
- [ ] A question dialog whose text matches no open question, and one tied to a
      question addressed to an agent, are each decided as with no question
      open. (R12)
- [ ] Answering the shielding question as a person on the same host leads, at
      the next pass on which no limit applies, to the session being woken
      with a message naming the question's identity as answered. Later passes
      don't wake it again for the same question. (R13)
- [ ] With the host disarmed, the same answer produces a would-act decision
      record and no wake. (R13)
- [ ] With the session's 6 wakes for the day already used, the same answer
      produces no wake and a decision record naming the limit. (R13)
- [ ] Answering the shielding question when the session has already left
      its dialog wakes nothing, on every later pass. (R13)
- [ ] With two shielding questions tied to one dialog, answering one keeps
      the dialog standing until the pass that sees it answered, and the wake
      names that question; the other question doesn't shield a later dialog
      it isn't tied to. (R12, R13)
- [ ] Answering the shielding question on another machine, then bringing the
      answer into this host's koto store through koto's own sync, wakes
      nothing: on every pass until the dialog ends it stays
      standing and the decision record names the question as answered
      elsewhere. (R14)
- [ ] Withdrawing the shielding question, settling it, and closing it as moot
      each lift
      the shield: the next pass decides the dialog with no reason naming the
      question, and no wake names it. (R15)
- [ ] A file-open trace of niwa during a pass that reads modes and questions
      shows nothing opened under koto's session store. (R16)
- [ ] The existing workspace-answer contract tests pass unchanged, and the
      mode answer, the mode switch and the question answer are each carried
      in that contract's request and answer documents. (R17)

koto on its own:

- [ ] On a host with no niwa binary and no niwa files, koto sets a session's
      mode, reads it back with who and when, lists that session's open
      questions, and reports a closed question's closing, closer and whether
      it closed on this host. (R18, R19)
- [ ] Searching the output and help text of every koto command for "niwa"
      finds nothing. (R19)
- [ ] With niwa's environment variables set and a niwa session-state file
      present for the session, koto's mode read returns the same result as
      without them. (R19)

Existing features:

- [ ] The orphan decision return and due-question wake contract tests pass
      unchanged. (R22)

## Out of Scope

- **Waking an idle session with nothing armed to wake it.** That area is
  paused by its owner. This feature only wakes a session standing on a
  dialog whose shielding question was answered.
- **Waking for an answer given on another host.** R14 says what happens
  instead.
- **Changing how questions are raised, answered, or stored in koto.** The
  feature reuses the question records koto already keeps and reads them.
- **Due-question wakes and orphaned-worker returns.** Each is its own
  feature with its own draft; this one keeps their shapes and shares their
  wake path.
- **Workspaces that don't connect niwa's questions to koto.** They keep
  today's behaviour, including niwa's own mode record as the only mode.
- **Removing niwa's mode record.** It stays as the starting value and as the
  mode where koto isn't connected.
- **Runners other than the one the observer watches today.**
- **Making a decision record's own run mode follow the session's mode.**
  koto may later default one from the other; nothing here requires it.

## Known Limitations

- **A dialog answered elsewhere stands until a person resumes it.** R14
  trades a session that waits longer for a wake that never comes from an
  answer this host didn't see.
- **A dialog that isn't tied to its question isn't shielded.** A worker that
  puts up a dialog naming neither the question's identity nor its exact text
  is decided as today (R12).
- **A connected workspace needs koto's record of every session.** A session
  whose start hook never opened a koto record is never acted on (R11) until it
  has one.
- **Every pass costs a koto command per watched session.** With the 5-second
  default limit, a pass fits at least six reads even if every read runs to its
  limit; a host with more watched sessions than that in a slow store may see
  some sessions asked one pass late (R21).

## Decisions and Trade-offs

**koto uses its own words for the mode.** koto already prints `attended` and
`unattended` as a decision's run mode. Reusing them keeps koto's vocabulary
its own and lets koto work alone; niwa maps them to its `interactive` and
`auto`. The alternative, koto storing niwa's words, would make koto's output
carry another tool's vocabulary.

**An answer given on another host leaves the dialog standing.** The
alternatives were to lift the shield so the ordinary dialog act stops it,
or to wake it anyway. The ordinary act resumes the session saying nobody
answered, which is false and is itself a wake; waking anyway contradicts the
milestone. Leaving it standing is the only choice that keeps the message
true and wakes nothing.

**A dialog is tied to its question by identity or exact text.** Looser
matching (any open question to a person shields any question dialog) would
let one open question shield every later dialog, which the milestone rules
out. Tying by call id isn't possible: the question is raised before the
dialog exists. Identity or exact text is checkable and fails safe, since an
untied dialog is decided as today.

**An agent may set its own session's mode in koto.** koto records it as an
agent, from inside the session, so the record never passes for a person's
choice. An agent that sets itself `attended` only makes the observer leave
its dialogs alone, which approves nothing.

**A workspace opts in through its own configuration.** niwa could instead
switch to koto whenever a koto binary is on the path. Opting in keeps the
decision with the workspace owner, keeps unconnected workspaces exactly as
they are, and matches how the existing workspace-answer contract is turned
on.

**A failed read leaves the session alone rather than falling back to niwa's
mode.** Falling back would let a broken koto silently hand the final say back
to a record the owner may have stopped maintaining, and could stop a session
koto says is interactive. Leaving it alone costs at most a pass.

**The mode is re-read on every pass for every watched session, not only
when an act is about to run.** The existing workspace-answer contract asks
the mode question only when an act is due, which can't show a koto-side
switch in niwa's view or let an `unattended` from koto override niwa's
`interactive`. Reading every pass is what lets koto have the final say.
