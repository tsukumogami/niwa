---
schema: prd/v1
status: Done
problem: |
  niwa's session watcher decides alone whether a dispatched auto session
  standing on a permission prompt or a question dialog is left standing or got
  moving, from records only niwa keeps: the session's mode, its wait record and
  when a person last typed in it. A workspace whose own tools know more, such
  as a workflow engine holding a question the session has open to a person,
  has no way to tell niwa, and the questions niwa asks before it acts aren't
  written down anywhere a tool author could build against.
goals: |
  A workspace owner points any of niwa's three questions about a session at a
  command in the workspace's configuration and sees the watcher's decisions
  follow its answers. With nothing configured the watcher behaves exactly as it
  does today. A command that fails, hangs or can't decide only ever leaves a
  session alone, and a tool author can write a working command from the written
  contract without reading niwa's code.
absorbed:
  - docs/briefs/BRIEF-session-workspace-answers.md
---

# PRD: session-workspace-answers

## Status

Done

Absorbed [BRIEF-session-workspace-answers](docs/briefs/BRIEF-session-workspace-answers.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** niwa's session watcher decides alone whether a stuck
dispatched session is left standing or got moving, from records only niwa
keeps. A workspace whose own tools know more, such as a workflow engine
holding a question the session has open to a person, can't tell it, and the
questions niwa asks before acting aren't written down anywhere a tool author
could build against.

**The outcome a user should get.** A workspace owner points any of niwa's
questions about a session at a command and sees the watcher's decisions follow
its answers, with the record naming the command and its reason. A command that
fails, hangs or can't decide only ever leaves a session alone, and says so. An
owner who configures nothing sees no change, and a tool author can build a
working command from the written contract alone.

**Where the edges are.** In: the named questions, niwa's own answer to each,
a per-workspace setting pointing a question at a command with a time limit,
the fail-safe rule, the written contract, and a record naming the command.
Out: plugins declaring commands, the workflow engine's own mode record,
alerting a person, any command answering or approving a dialog, and any change
to who may act on a session.

## Problem Statement

Before niwa's session watcher gets a stuck dispatched session moving, it asks
itself three things about that session: is it in auto mode, should the dialog
it stands on be left standing, and if it was left standing for a reason, has
that reason gone? It answers each from its own records: the mode `niwa mode
set` recorded, the wait record `niwa wait set` wrote, and the last time a
person typed in the session. The answers feed one decision table, and on an
armed host an `act` there runs `niwa retask` as the `observe` caller after
niwa's authority check allows it.

That works while niwa is the only thing that knows about the session. A
workspace that also runs a workflow engine can hold a session's open question
to a person, or a person's choice of mode, in the engine's own store. niwa
can't see either one. It can dismiss a question dialog the engine is waiting on
a person to answer, or leave a session standing long after the engine knows the
wait is over. The only workaround today is for someone to copy the engine's
state into niwa's wait records by hand each time it changes.

Two things make this more than a config key. The questions are implicit: they
live in niwa's decision code, so a tool author has to read that code to learn
what is asked, when, and what an answer may say. And the watcher acts with
nobody watching, so an outside answer that is slow, wrong or missing must never
push a session forward that niwa alone would have left standing, and must never
approve or answer a dialog for anyone.

## Goals

- A workspace owner who runs their own tools beside niwa can point any of
  niwa's questions about a session at a command those tools provide, and see
  the watcher's decisions follow the command's answers, with the record naming
  the command and its reason.
- A workspace owner who configures nothing sees no change.
- A broken command, whatever the way it breaks, leaves sessions alone and says
  so in the record.
- A tool author can implement an answering command from the written contract
  alone and see niwa accept it.

## User Stories

- As a workspace owner running a workflow engine beside niwa, I want the
  watcher to ask the engine whether a session's question dialog is one the
  engine is waiting on a person to answer, so that the watcher stops dismissing
  dialogs the engine needs a person for, and gets the session moving once the
  engine says the wait is over.
- As a tool author asked to make my tool answer niwa, I want a written
  contract naming each question, what niwa sends, what it accepts back and how
  long it waits, so that I can write the command without reading niwa's code
  and see niwa accept it in a test workspace.
- As a reviewer about to turn the setting on in a workspace other people
  share, I want to break the command (an error exit, a hang, an "I can't
  decide") and see the session left alone each time with the failure named, so
  that I know a broken command can't strand or push anyone's session.
- As the person reading the watcher's record to learn why a session is still
  standing, I want the decision line to name the question, the command and its
  reason or failure, so that I know which tool to look at without reading
  niwa's code.
- As a workspace owner who never configures this, I want upgrading niwa to
  leave the watcher's decisions exactly as they were, so that I don't have to
  learn a feature I don't use.

## Requirements

### Functional

**R1. Three named questions.** niwa has three questions about a dispatched
session that a pass classes as standing on a permission prompt or a question
dialog, and gives each a fixed name used in configuration, in requests and in
the record. When a command is asked is set by R10 alone. The contract also
fixes the shape of a fourth question, `question-owner`, which isn't about a
dialog and isn't asked by this feature (R17).

- `mode`: is the session in auto or interactive mode?
- `leave-standing`: should the dialog it stands on be left standing, and if
  so, for what reason?
- `reason-gone`: a reason a command gave for leaving this dialog standing is
  recorded; has that reason gone?

**R2. niwa's own answers.** niwa answers each question itself, as it does
today: `mode` from the mode the session's facts record (a session with no
recorded mode reads interactive); `leave-standing` from the wait record (left
standing, reason `held`, when the session holds a wait record and stands on a
question dialog, or on a permission prompt with a question among its pending
calls); and, for the wait record's reason, `reason-gone` is the wait record
being cleared.

**R3. Nothing configured means no change.** With no question pointed at a
command, every decision line, reason word, timing, limit and act is what niwa
produces today, on armed and unarmed hosts alike, and niwa starts no process
for any question.

**R4. Pointing a question at a command.** The workspace configuration file
(`.niwa/workspace.toml` at the workspace root, the file that already declares
`[session.before_remove]`) can point each of the three questions,
independently, at a command, with its own time limit. A workspace may
configure one, two or all three; a question it doesn't configure keeps niwa's
own answer and starts no process. A session is governed by the configuration
of the workspace it was dispatched from, which the watcher already knows for
every session it decides. A workspace with no configuration file has nothing
configured; a file that exists but can't be read or parsed is a failure under
R9 for every question of every session in that workspace.

**R5. The answers, and what each may do.** Each question has a closed set of
answers. A command's answer is added to niwa's own; it never replaces it.

| Question | Answer | Effect |
|----------|--------|--------|
| `mode` | `interactive` | the session is left alone, as interactive mode is today |
| `mode` | `auto` | nothing: niwa's own recorded mode still decides |
| `leave-standing` | `leave`, with a reason | the dialog is left standing for that reason |
| `leave-standing` | `go` | nothing: niwa's own answer still decides |
| `reason-gone` | `gone` | the command's recorded reason is dropped |
| `reason-gone` | `standing` | the recorded reason stays |
| any | `undecided` | the command can't decide; read as a failure under R9 |

`reason-gone` retires only a reason a command gave; niwa's own wait record
goes only when it is cleared. No answer approves, denies or answers a dialog,
and niwa passes nothing a command returns into the session.

**R6. What a request carries and an answer echoes.** This is for the three
dialog questions; R17 gives the owner question's. Every request names the
contract version, the question, the session (its session id and dispatch id),
the workspace root and instance, and the dialog the session stands on: its
kind (permission prompt or question dialog) and the identity of the call it
waits on. A `reason-gone` request also carries the recorded reason and the
command that gave it. Every answer echoes the question, the session id and the
dialog's call identity it was asked about. A request carries no transcript text, no tool
input and no credential.

**R7. A leave answer covers the dialog it was asked about.** A `leave-standing`
answer of `leave` applies to the one dialog the session stood on when niwa
asked. When the session later stands on a different dialog (for example, a
permission prompt after its question dialog went), niwa asks about that dialog
afresh and records no carry-over. Two dialogs of the same kind are different
dialogs when they wait on different calls, even when no pass saw the session
off a dialog between them. A recorded reason is dropped when the session
leaves the dialog it was given for.

**R8. Recorded reasons and their retirement.** When a dialog is left standing
because a command answered `leave`, niwa records the command's reason with the
session's kept state, and the record survives an observer restart. On each
later pass that finds the session on the same dialog and would otherwise get it
moving, niwa asks `reason-gone` about that reason. While the session stays on
that dialog, only an explicit `gone` drops it, or the workspace removing both
`reason_gone` and `leave_standing` from its configuration, which drops it on
the next pass without a release; `standing` and every failure
keep it, and the decision line carries the failure's reason word from R9. When it is dropped, the same
pass carries on through the rest of the decision table, so a session with
nothing else holding it is got moving on that pass. Once a reason has gone,
`leave-standing` isn't asked again for that dialog, on later passes or in the
act, until the session leaves it. A wake owed after niwa already stopped the
session asks `mode` only, since the stop ended the dialog. When `reason-gone` isn't
pointed at a command, niwa's own answer for a command's reason is to ask
`leave-standing` again: the reason has gone only when that command answers
`go`.

**R9. Anything a command can't settle leaves the session alone.** Each of the
following leaves the session alone for that pass, counts no attempt, is
decided again on the next pass, and is never read as a reason having gone.
Each has a reason word and a decision. A command that ran and didn't give an
answer niwa can use is `leave`; an answer or a configuration that couldn't be
read is `cant-tell`, as every unreadable fact on main is:

| What happened | Reason word | Decision |
|---------------|-------------|----------|
| the command exits non-zero, or can't be started | `answer-failed` | `leave` |
| the command runs past its time limit, or the pass's budget can't fit it | `answer-timeout` | `leave` |
| the output isn't a readable answer, is over 64 KiB, echoes another question, session or dialog, or is a `leave` with no reason | `answer-unreadable` | `cant-tell` |
| the command answers `undecided` | `answer-undecided` | `leave` |
| the workspace configuration exists but can't be read or parsed | `answers-config-unreadable` | `cant-tell` |

A session left standing by a command's `leave` or `interactive` answer, or by a
recorded reason that hasn't gone, has the reason word `workspace-held`, with
the decision `leave`.

**R10. One decision path.** niwa asks a command only for a session its own
rows would otherwise get moving: an `act` or `would-act` with reason
`nobody-there`. A session niwa already leaves standing for its own reason
(`interactive`, `held`, a limit, `person-active`, `too-soon`, an unreadable
fact) costs no command run. The answers feed the watcher's existing decision
table and its existing act path; they add no second place where a session is
decided. Every check that stands between a decision and an act today still
runs, in the same order, whatever a command answered: the unreadable-fact rows,
the attempt, daily and host limits, the person-activity window, the dialog
wait, the armed-host gate and niwa's authority check for the point
`observe-unstick`. Where the act path reads a session's facts again before it
stops the session and again before it wakes it, it asks the configured
questions again too, and a hold or a failure there refuses the act as an
unreadable fact does today.

**R11. The record names the command.** A decision line whose reason is one of
R9's words carries the question's name and the command exactly as configured,
and either the command's reason (for `workspace-held`) or the failure's detail.
Every decision line that consulted a command also lists each answer it got, as
`question=word` pairs, so an act a command allowed (`auto`, `go`, `gone`) is on
the record too.
The new reason words are rows in the decision-reason table the session-watcher
guide renders from niwa's own table, each with the decision R9 gives it.

**R12. A written contract.** niwa's documentation carries a contract for the
three questions that a tool author can implement from alone, without reference
to niwa's source: the questions' names, when each is asked, what niwa sends
with each, the answers each accepts and what each means, how a command signals
that it can't decide, the time limits, what counts as a failure, the version a
request carries, and a complete example command a reader can copy.

**R13. Only the workspace's configuration points a question at a command.**
An installed plugin can't declare an answering command: niwa reads answering
commands from the workspace configuration file named in R4 and from nowhere
else. The command runs as `[session.before_remove]` runs: under `/bin/sh -c`
from the workspace root, with a fixed environment plus the names the setting
lists. `PATH` is a fixed default unless the setting gives its own `path`; it's
never inherited from whatever started the watcher.

### Non-functional

**R14. Bounded time.** Each command run is bounded by its time limit: 5
seconds when none is set; a set limit must be more than 0 and no more than 20
seconds, and any other value is refused when the configuration loads, naming
the setting, which makes the file unreadable under R9 for the watcher. One pass spends at most 30 seconds running answer commands across
every session: a command starts only when its whole time limit fits in what is
left of the budget, and a question that can't start is read as `answer-timeout`.
The asks a pass skipped this way are asked first on the next pass, in the
order they were skipped, whatever their question; after them come the pass's
new dialog questions, and only then any new `question-owner` asks (R17). The act path's re-asks have a budget of their own,
20 seconds for each of the two checks, so a run that takes all of the first
check's never starves the second after the stop; a run that can't fit refuses
the act as `answer-timeout`. On timeout niwa stops the whole command, every process
it started, not only its first process.

**R15. Bounded output.** niwa reads at most 64 KiB of a command's output. A
reason or failure detail on a decision line is cut to 200 bytes, with control
characters and bidirectional-override characters replaced, and quoted as data,
the same rule `[session.before_remove]`'s reason follows.

**R16. Stable across versions.** Every request carries a contract version. A
command's answer may carry fields niwa doesn't know, which niwa ignores; an
answer word niwa doesn't know is unreadable. A later niwa may add fields to a
request or accept new answers; it never changes what an existing answer means
within the same version.

### The owner question

**R17. `question-owner`, the fourth question.** The contract fixes the shape
of one more question, `question-owner`: does a dispatched worker that's idle
on a koto question have an owner left for it? This feature doesn't ask it.
The orphan decision return (tsukumogami/niwa#786) asks it about a worker whose
parent session is gone for good, and the due-question wake
(tsukumogami/niwa#822) asks it to re-read which questions are still open; each
asks under its own rules, and R10's rule that a command is asked only for
`nobody-there` doesn't apply to it. The rest of this PRD does:

- It is configured as `[session.answers.question_owner]`, with the same keys,
  time limits and refusals as the other three (R4, R13, R14). With nothing
  configured nothing is asked, and the caller's line reads
  `question-owner-unconfigured`.
- The request carries the common fields (version, question, session id,
  dispatch id, workspace root, instance) and no `dialog`. Its own facts sit in
  an `owner` object, the way a dialog's sit under `dialog`:
  `parent_session_id`, `parent_gone_since`, and an optional `open` list of
  question identities. An `owner` whose `parent_session_id` is empty and whose
  `parent_gone_since` is absent reads as "not an orphan return".
- The answers are `orphaned`, with the `identities` of the questions whose
  owner line has ended; `owned`, with the `owners` koto would reach; `none`,
  no open question waits on a session; and `undecided`. When the request
  carried `open`, every answer word also carries `open`: the listed
  identities koto still shows open. An identity is
  `<raiser session id>/<decision id>`; each list holds at most 32 entries.
- The answer echoes the question and the session id; it has no call identity
  to echo.
- Failures read as R9 says, with R9's words and decisions.
- Its asks share the pass budget and come after the pass's dialog questions
  (R14).

The build that adds the first caller adds this question's configuration key,
types and guide section; this feature's own build adds none of it.

## Acceptance Criteria

- [ ] With no answer configuration, niwa's existing decision tests and the
  unstick replay (the case PRD-session-unstick-dialog was built for: an auto
  worker whose task runs a command the runner flags, left with nobody there
  past the dialog wait on an armed host) give the same decision lines,
  outcomes and attempt counts as before this change, armed and unarmed.
- [ ] In the same workspace, an interactive session, a session a person typed
  in just before leaving, and an auto session holding a wait record for the
  question it asks are each left standing with reason `interactive`,
  `person-active` and `held` respectively, as before this change.
- [ ] With no answer configuration, a test seam that counts command starts
  reads zero across a pass over sessions on every kind of dialog.
- [ ] With only `leave-standing` configured, no `mode` or `reason-gone`
  process starts; with only `mode` configured, no `leave-standing` process
  starts; each configured question runs under its own time limit.
- [ ] A `leave-standing` command answers `leave`, with a reason, for question
  dialogs and `go` for permission prompts. An auto session's question dialog,
  past the dialog wait, is left standing with reason `workspace-held`, and its
  decision line carries the question name, the command as configured and the
  reason.
- [ ] After that question dialog goes, the same session stands on a permission
  prompt; past the dialog wait it is got moving, and its decision line carries
  no reason from the earlier dialog.
- [ ] Two permission prompts in a row waiting on different calls, with no pass
  between them seeing the session off a dialog: a `leave` for the first one
  doesn't hold the second.
- [ ] A `leave-standing` command answering `go` gives exactly the decision niwa
  gives with nothing configured.
- [ ] The command exits non-zero, then hangs past its time limit, then answers
  `undecided`. Each time the question dialog is left standing, no attempt is
  counted, and the decision line carries reason `answer-failed`,
  `answer-timeout` and `answer-undecided` respectively, with the question and
  command.
- [ ] A command that can't be started reads `answer-failed`; one that prints
  more than 64 KiB, prints something that isn't an answer, or echoes another
  session or another dialog's call reads `answer-unreadable`; a workspace
  configuration file that can't be parsed reads `answers-config-unreadable`
  for every session in that workspace. Those two words carry the decision
  `cant-tell`; `answer-failed`, `answer-timeout` and `answer-undecided` carry
  `leave`.
- [ ] A command that hangs is stopped at its time limit (5 seconds unset, or
  the configured limit), and no process it started is still running
  afterwards.
- [ ] A time limit of 20 seconds is accepted; 0, a negative value and 21
  seconds are each refused when the configuration loads, naming the setting.
- [ ] `leave-standing` leaves a question dialog standing; on the next pass
  `reason-gone` answers `gone`, and that same pass gets the session moving (on
  an armed host) or records `would-act` (on an unarmed one).
- [ ] A `reason-gone` command that answers `standing`, fails, hangs or answers
  `undecided` keeps the recorded reason, and the dialog stays standing.
- [ ] With `reason-gone` not configured, a dialog left standing by a
  `leave-standing` command is got moving on the first pass on which that
  command answers `go`, and not on a pass where it fails.
- [ ] A `mode` command answering `interactive` for a session niwa records as
  auto leaves its dialog standing with reason `workspace-held` and the
  question `mode` named.
- [ ] For a session niwa leaves standing for its own reason (`interactive`,
  `held`, `too-soon`, `person-active`, an attempt, daily or host limit), the
  command-start seam reads zero: no configured command runs.
- [ ] With every question configured to answer `auto`, `go` or `gone`, a
  session past its attempt limit, inside the person-activity window, or on an
  unarmed host gets the same decision niwa gives with nothing configured.
- [ ] A command that answers `leave` at the act path's re-read just before the
  stop, or just before the wake, refuses the act; the session is not stopped
  (or not woken) and the decision line names the question and command.
- [ ] A command that fails or hangs at the act path's re-read refuses the act
  the same way, with the failure's reason word.
- [ ] A command started for a question runs from the workspace root with only
  the fixed environment and the names its setting lists, and two workspaces on
  one host with different commands each get their own workspace's command.
- [ ] A session whose authority gives `observe-unstick` to its dispatcher or a
  person is refused `no-authority` whatever any command answered.
- [ ] A dialog left standing by a command, with the observer stopped and
  started again before the next pass, is still left standing for the same
  recorded reason after the restart.
- [ ] A reason of 300 bytes holding a control character and a bidirectional
  override appears on the decision line cut to 200 bytes with both replaced.
- [ ] Every request a test command receives carries the contract version, the
  question, the session id, the dispatch id and the dialog's kind and call
  identity; an answer with an extra unknown field is accepted; an answer word
  outside R5's table reads `answer-unreadable`.
- [ ] The guide's decision-reason table lists every reason word in R9 and
  `workspace-held`, each with the decision R9 gives it, and the test that
  checks the rendered table against niwa's own passes.
- [ ] The contract's example command, copied verbatim from the guide into a
  test workspace, is accepted and its answer shows on the decision line; a
  reviewer who hasn't read niwa's code, given only the contract, writes a
  command that answers `leave` and sees niwa accept it.
- [ ] An installed plugin shipping a file that declares an answering command
  causes no command start, and decisions match the no-configuration baseline.
- [ ] With more configured questions due in a pass than fit its budget, total
  command time in that pass is no more than 30 seconds, the questions that
  couldn't start read `answer-timeout` with the detail `pass budget spent`,
  and the next pass asks those sessions first, in the order they were
  skipped.

## Out of Scope

- Building any of it in this scoping phase. Documents only.
- Making the mode a record a workflow engine keeps, and niwa reading it there.
  That work answers these questions through the contract; whether it may then
  have the final say on a session's mode is its own decision.
- Telling a person that a dialog was left standing. Alerting is separate work.
- A command answering, approving or denying a dialog, or making niwa do so.
- A command making niwa act where niwa alone would leave a session standing,
  other than by retiring a reason a command itself gave.
- Changing the authority check, the limits, the person-activity window, the
  dialog wait or the armed-host gate.
- Deciding anything about sessions that aren't standing on a dialog: idle
  sessions, sessions stopped for other reasons, and sessions not started by
  `niwa dispatch`. R17 only fixes the shape of the owner question the orphan
  return and the due-question wake ask; asking it is theirs.
- Answering commands declared by installed plugins.

## Decisions and Trade-offs

**A command's answer is added to niwa's, never in place of it.** The
alternative was full replacement: pointing `mode` at a command would let the
command's `auto` override niwa's recorded `interactive`, and pointing
`leave-standing` at one would drop niwa's wait-record check. Replacement makes
"point a question at a command" read more literally, and a workflow engine that
owns a session's mode would want it. It was rejected because the standing rule
for this work is that a workspace command can only make niwa leave a session
alone or confirm that a reason has gone, and because replacement would let one
misconfigured command dismiss dialogs in interactive sessions across a whole
workspace. Adding answers keeps "no configuration means no change" true by
construction and keeps every failure on the safe side. Whether a workflow
engine may later have the final say on mode is left to that work, which can
widen this rule with its own decision.

**`reason-gone` retires only reasons a command gave.** Letting it retire
niwa's own wait record would let an outside command undo a record a person or
an agent set with `niwa wait set`. The wait record keeps its own way out,
`niwa wait clear`.

**A failed command is a leave; an unreadable answer is a can't-tell.** On
main every `*-unreadable` fact word is `cant-tell`, meaning a read failed, and
every other word that holds a session back is `leave`. A command that exits
non-zero, times out or answers `undecided` ran and gave no usable answer, so
it's a `leave` with a word that names the failure. An answer niwa can't read,
or a configuration it can't parse, is a read that failed, so it's
`cant-tell` like the rest of the unreadable words. Both leave the dialog
standing and count no attempt; the split keeps one rule for the decision
column across niwa's own words and the contract's, and it's the rule the
orphan return and the due-question wake read the contract's rows by.

**Owner facts sit under `owner`.** The contract groups a question's own facts
in an object (`dialog`, `hold`), so the owner question's parent facts and
`open` list do too, rather than sitting at the request's top level.

**Skipped asks go first, whatever their question.** New owner asks only spend
what the pass's dialog questions leave, but an ask the budget skipped keeps
its place at the front of the next pass. Putting dialog questions first every
pass would let a busy host skip an owner ask forever.

**When `reason-gone` isn't configured, niwa re-asks `leave-standing`.** The
other default was "a command's reason never goes on its own", which would leave
a dialog standing for its whole life once any command said `leave`. Re-asking
gives a workspace that configures one command a working round trip.

**Plugins can't declare answers.** The watcher runs these commands unattended,
for any session it would otherwise get moving, possibly on a host that acts
with nobody watching. A workspace's configuration is reviewed as a unit by its owner and
already installs commands at that trust level; a plugin is pulled in by name
and its contents change with its releases. Since answers can only hold a
session back, a plugin's command couldn't push a session forward, but a slow or
broken one could hold every session in the workspace and spend each pass's
budget. Plugins can be revisited once there's a way to name and trust a
plugin's command per workspace.

**Time limits.** The pass runs every 120 seconds and handles sessions one
after another. A 5-second default suits a command that reads a local store; 20
seconds caps a slow one; a 30-second pass budget, the same as the pre-removal
command's per-step budget, keeps answer commands to a quarter of a pass even on
a host with many workspaces. Asking only when niwa would otherwise act keeps
the number of runs per pass to the few sessions actually about to move.

**Ask only at the point of acting.** The alternative was asking every question
of every session on a dialog on every pass, which would let the record show a
command's view even of sessions niwa leaves for its own reasons. Since a
command can only hold a session back, its answer can change nothing for a
session niwa already leaves, so the runs would cost time and buy nothing.

## Known Limitations

- A workflow engine can hold a session back but can't make niwa get moving a
  session niwa records as interactive or held by a wait record. A workspace
  that wants that has to keep niwa's own records in step.
- A command that answers `leave` for every dialog holds every session in the
  workspace until it is fixed. That is the price of failing safe; the decision
  lines name the command, so it shows the first time it matters.
- A command is asked only about sessions the watcher would otherwise get
  moving, so the record shows no command's view of a session niwa leaves
  standing for its own reason.
