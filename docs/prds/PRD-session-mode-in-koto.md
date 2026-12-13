---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-session-mode-in-koto.md
---

## Status

Draft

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

### Functional

**R1. koto keeps a session's mode.** koto records a mode for each agent
session it keeps a record of, keyed by the runner's session id. Each
recorded mode carries its value, who set it (a person or an agent), how
(from outside the session or from a turn inside it), when, and where the
value came from. A mode can be set and read through koto's own commands. The
mode follows the session across koto's successor records for the same runner
session, so a session resumed under the same id keeps its mode.

**R2. Mode values.** A mode is one of two values meaning "a person drives
this session" and "nobody is expected to answer this session's dialogs".
niwa reads them as `interactive` and `auto`.

**R3. Reading one session's mode.** koto answers a read of one session's
mode, with who set it and when, without scanning every session it keeps.

**R4. Connected workspace.** A workspace connects niwa's questions to koto
through its own configuration, by pointing niwa's mode question at a command
and marking that command's answer as final. A workspace that doesn't is
unchanged by everything below, including R5 to R12.

**R5. koto has the final say.** In a connected workspace, the mode koto
reports is the session's mode for every niwa decision and view that reads
one: the observer's decision, its act-time re-checks, and niwa's own
display of the session. niwa's recorded mode is used only as the value koto
starts from (R6).

**R6. niwa supplies the starting value.** When niwa dispatches a session in
a connected workspace, the mode it records at dispatch becomes the value koto
reports until something sets the mode in koto. koto records that the value
came from the launch.

**R7. A mode switched through niwa reaches koto.** In a connected workspace,
a mode switch made with niwa's mode command after dispatch is recorded in
koto, with niwa's own who-and-how for the switch. If koto refuses or can't
be reached, niwa's command fails and says so rather than reporting a switch
koto doesn't hold.

**R8. Re-read on every pass.** In a connected workspace, the observer reads
each watched session's mode from koto on every pass, and treats what it read
as a snapshot for that pass only. A mode change in koto between two passes is
acted on at the second pass.

**R9. The source is named.** Wherever niwa shows a session's mode in a
connected workspace (its session view and the observer's decision record),
it names the source the answer gave, so a mode read from koto shows koto as
its source, and shows who set it and when.

**R10. A failed read decides nothing.** When the mode can't be read from koto
(the command fails, times out, or answers something niwa can't read), the
observer leaves the session alone for that pass with a reason naming the
failure, counts no attempt, and asks again next pass. niwa never falls back
to its own recorded mode in a connected workspace.

**R11. A dialog for an open question to a person stands.** In a connected
workspace, an auto session standing on a question dialog is treated as
waiting on purpose when that dialog is the one for a question the session
has open in koto to a person. The observer leaves it standing, with a reason
naming the question. An open question shields only its own dialog: a
permission prompt, or a question dialog that isn't the one for an open
question, is decided as it is today.

**R12. Answered on the same host: wake and tell.** When a question that
shields a standing dialog (R11) is answered, and the answer was given on the
same host the session runs on, the observer's pass wakes the session through
the observer's existing wake path and tells it which question was answered.
The wake follows the same arming, authority, and rate limits as the
observer's other acts, and each answered question is told at most once.

**R13. Answered elsewhere: nothing wakes.** When a shielding question is
answered on another host, nothing on this host wakes the session for it. The
dialog stays standing, the observer doesn't stop it, and its record says the
question was answered elsewhere.

**R14. Closed without an answer.** When a shielding question is withdrawn or
settled without a person's answer, the shield lifts and the dialog is
decided as any other dialog from the next pass, with no wake owed for the
question.

**R15. niwa asks through a koto command.** niwa learns everything it reads
from koto by running a koto command. It never reads koto's files.

**R16. One contract.** niwa's question to koto uses the same question and
answer contract niwa already uses to ask a workspace command about a session,
widened where this feature needs it, rather than a second contract.

**R17. koto stands alone.** With koto installed and niwa absent, setting and
reading a session's mode and listing its open questions all work. koto holds
no reference to niwa: none of koto's commands, help text, or output names
niwa, and none of them reads a niwa file or variable.

### Non-functional

**R18. Fast single-session mode read.** On a host where koto keeps several
thousand sessions, reading one session's mode through koto returns in under
two seconds.

**R19. Bounded pass cost.** Reading modes on every pass stays inside the
observer's existing per-pass budget for workspace commands. A session whose
read didn't fit is left alone with the budget reason and asked first next
pass.

**R20. Existing shapes kept.** The orphan decision return and due-question
wake features keep their request, answer, record, and kept-state shapes. This
feature adds to them only by new values and new optional fields.

## Acceptance Criteria

Unless a criterion says otherwise, it runs in a connected workspace (R4) on
one host with the observer armed.

- [ ] Setting a dispatched session's mode to interactive through koto, then
      letting one observer pass run, makes niwa's session view show
      `interactive` with koto as the source, and the pass's decision record
      for that session names koto as the mode's source. (R5, R8, R9)
- [ ] Reading that session's mode through koto afterwards shows who set it,
      how, and the time it was set. (R1)
- [ ] With the session in auto mode in koto and interactive in niwa's own
      record, the observer decides it as auto. With the two reversed, it
      decides it as interactive. (R5)
- [ ] A session dispatched in auto mode, with no mode ever set in koto,
      reads as auto from koto, with the launch named as the value's origin.
      (R6)
- [ ] Switching that session's mode with niwa's mode command makes koto
      report the new value, set by a person from outside the session. With
      koto unavailable, the niwa command exits non-zero and niwa's view still
      shows the old mode. (R7)
- [ ] When the mode is changed in koto after one pass has read it and before
      the next, the next pass's decision uses the new mode. (R8)
- [ ] When the mode command exits non-zero, times out, or prints an unknown
      word, the session is left alone with a reason naming that failure, no
      attempt is counted, and the next pass asks again. (R10)
- [ ] An auto session that raises a question to its owner in koto and stands
      on the dialog for it for longer than the observer's dialog wait is left
      standing, with a reason naming the question. (R11)
- [ ] The same session standing on a permission prompt while that question
      is open is decided exactly as it would be with no question open. (R11)
- [ ] Answering that question on the same host leads, at the next pass, to
      the session being woken, and the message it receives names the
      question as answered. A further pass doesn't wake it again for the same
      question. (R12)
- [ ] Answering that question from another host wakes nothing: over the next
      three passes the dialog stays standing and the decision record names the
      question as answered elsewhere. (R13)
- [ ] Withdrawing the question lifts the shield: the next pass decides the
      dialog with no reason naming the question, and no wake names it. (R14)
- [ ] On a host with no niwa binary and no niwa files, koto can set a
      session's mode, read it back with who and when, and list that session's
      open questions. (R17)
- [ ] Searching the output and help text of every koto command for "niwa"
      finds nothing. (R17)
- [ ] On a host with at least 5,000 koto sessions, reading one session's mode
      through koto takes under two seconds, measured over ten reads. (R18)
- [ ] With twenty watched sessions in a connected workspace, a pass finishes
      its mode reads inside the existing per-pass budget for workspace
      commands. (R19)
- [ ] In a workspace that doesn't connect niwa's questions to koto, every
      existing observer test passes unchanged and no koto command runs during
      a pass. (R4)
- [ ] The orphan decision return and due-question wake contract tests pass
      unchanged. (R20)
- [ ] A trace of niwa's file opens during a pass that reads mode and
      questions shows none under koto's session store. (R15)

## Out of Scope

- **Waking an idle session with nothing armed to wake it.** That area is
  paused by its owner. This feature only wakes a session standing on a
  dialog whose shielding question was answered.
- **Waking for an answer given on another host.** R13 says what happens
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

- **A dialog answered elsewhere stands until a person resumes it.** R13
  trades a session that waits longer for a wake that never comes from an
  answer this host didn't see.
- **Matching a dialog to its question can miss.** If a worker puts up a
  dialog that can't be tied to the question it raised, R11 doesn't shield it
  and the dialog is decided as today. The design says how the tie is made.
- **Every pass costs a koto command per watched session.** R18 and R19 bound
  it; a host with many watched sessions in a connected workspace may see some
  sessions asked a pass late.

## Decisions and Trade-offs

**An answer given on another host leaves the dialog standing.** The
alternatives were to lift the shield so the ordinary dialog act stops it,
or to wake it anyway. The ordinary act resumes the session saying nobody
answered, which is false and is itself a wake; waking anyway contradicts the
milestone. Leaving it standing is the only choice that keeps the message
true and wakes nothing.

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
switch in niwa's view or let an `auto` from koto override niwa's
`interactive`. Reading every pass is what lets koto have the final say.
