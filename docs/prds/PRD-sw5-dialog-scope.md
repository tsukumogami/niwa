---
schema: prd/v1
status: In Progress
problem: |
  The session watcher records a decision for every dispatched session standing
  on a dialog, but its rule predates three decisions the owner made: koto's
  blocking mark, not niwa's wait record, decides which question dialogs stand
  where koto is connected; a koto that can't answer, or a refusal by one of
  niwa's own checks, is "can't tell", not a reason to leave; and koto's mode
  read, with its dispatch lease, has the final say on whether a session is
  attended. Today the record gives wrong answers in all three cases.
goals: |
  The record shows, for every dialog, the decision the agreed rule gives and
  which case it was, on hosts where acting is off; the same rule is what an
  armed host acts on later. A permission prompt still standing because no
  in-session decline happened is got moving as a backstop, and a dialog in a
  freshly dispatched interactive session is never moved while its lease runs.
absorbed:
  - docs/briefs/BRIEF-sw5-dialog-scope.md
---

# PRD: sw5-dialog-scope

## Status

In Progress

Absorbed [BRIEF-sw5-dialog-scope](docs/briefs/BRIEF-sw5-dialog-scope.md); carried in Absorbed Brief.

## Absorbed Brief

The session watcher's dialog rule was written before the owner settled three
things, and the record shows it getting each wrong. A niwa wait record
shields every question dialog even where the workspace knows which question
is blocking. A workspace command that can't answer, or a refusal by niwa's own
check, reads as a reason to leave rather than "can't tell". And the
workspace's view of a session's mode, with its dispatch lease, has no final
say. Under all three, permission prompts become a backstop once an in-session
decline exists.

The outcome wanted: an owner reading the record on a host with acting off
sees, for every dialog, the decision the agreed rule gives and the case
behind it. Only a dialog for a blocking question stands in an auto session; a
prompt nobody declined is got moving; whatever niwa can't establish reads
"can't tell", with no attempt counted; and a dialog in a freshly dispatched
interactive session is never moved before its lease lapses and the dialog
wait has passed.

Five journeys frame it: the owner reviewing a week of the record before
switching a host on; a connected workspace with three auto workers standing
on an untagged, a non-blocking and a blocking question; a workspace with no
koto, where niwa's wait record decides as today; a connected workspace whose
read starts failing and reads "can't tell" until it recovers; and a permission
prompt the in-session decline missed, got moving after the dialog wait. The
boundary holds out building and arming, the in-session decline itself, the
design of the mode store, the lease and the blocking mark, wakes for settled
needs, idle sessions with no dialog, parent-gone workers, person alerts, and a
sandbox for dispatched workers.

## Problem Statement

niwa's session watcher decides, each pass, whether a dispatched session
standing on a permission prompt or a question dialog should be got moving. It
writes that decision as a `decision` line on every host, and on a host a
person has armed it acts on it through retask's stop, wake and decline path.
Acting is off on every host today and stays off until the owner switches each
host on. The record is therefore the product for now: it is what the owner
reads to judge whether a host is ready, and it is what an armed host will do.

Three parts of the rule give answers the owner has since ruled out.

**Question dialogs.** In an auto session, only a dialog for a question koto
records as blocking may stand, because the session has nothing else to do and
is in an armed wait on it. A question koto has no record of, or records as
non-blocking, is got moving like any other dialog. niwa decides question
dialogs from its own wait record (`niwa wait set`) before it asks the
workspace anything, and the workspace's `leave_standing` command can only add
a leave on top. So in a koto-connected workspace, a session holding a niwa
wait record keeps every question dialog standing, and the record can't say
which of the three cases a dialog was.

**Doubt.** When koto is set up but can't answer, the session should be left
alone and recorded as "can't tell", because niwa's own record may be stale.
The same holds when one of niwa's own checks refuses an act. Today a failed,
timed-out or undecided answer command records `leave`, and so does a refusal
by niwa's authority check, so a stuck session can hide behind a reason that
reads as settled.

**Mode.** Whether a session is attended now comes from koto's mode read.
A session dispatched interactive reads interactive under a 15-minute dispatch
lease and auto once it lapses with nobody there. niwa reads its own launch
record first and asks the workspace's `mode` command only after the table has
already decided to act, so koto can make a session more attended but never
less. The dialog wait also counts from the first pass that saw the dialog, so
a dialog seen during the lease would be got moving the moment the lease
lapsed.

Behind all three, permission prompts are changing role. Declining a prompt
inside a non-interactive session at once is planned as separate work. Once it
exists the watcher is only the backstop for a prompt still standing because
no such decline happened.

## Goals

- The owner, reading the record on a host with acting off, sees the decision
  the agreed rule gives for every dialog and the case behind it.
- In a koto-connected workspace, only a dialog for a blocking question stands
  in an auto session; with koto absent, niwa's own wait record decides as it
  does today.
- Anything the rule needs and can't establish reads "can't tell", is left
  alone, counts no attempt, and is decided again on a later pass.
- A dialog in a session dispatched interactive is never got moving while that
  session's lease runs, nor in the dialog wait after it lapses.
- A permission prompt the in-session decline missed is got moving on an armed
  host, with nothing approved or answered.

## User Stories

- As the owner deciding whether a host is ready to act, I want each decision
  line to name the rule row and the case behind it, so that I can check a
  week of the record against the rule before I switch the host on.
- As a workspace owner who connected niwa's questions to koto, I want only
  dialogs for blocking questions to stand in auto sessions, so that a worker
  that asked a question it didn't need answered isn't stuck for hours.
- As a workspace owner who never set up koto, I want `niwa wait set` to keep
  deciding which question dialog stands, so that nothing changes for me.
- As the owner, I want a koto adapter that fails to leave sessions alone and
  say "can't tell", so that a broken adapter never hides a stuck session or
  moves one it shouldn't.
- As a person who dispatched a session interactive and stepped away for ten
  minutes, I want its dialogs left for me until the lease lapses and the
  dialog wait has passed, so that I come back to my question, not a declined
  one.
- As the owner of an armed host, I want a permission prompt that the in-session
  decline missed to be got moving after the dialog wait, so that the backstop
  covers whatever the decline doesn't.

## Requirements

### Functional

**R1. Connected and absent, per question.** Each of the two inputs the rule
can take from the workspace is connected or absent on its own:

- The **needs read** is connected when `[session.answers]` in
  `.niwa/workspace.toml` configures a `needs` command. It replaces niwa's wait
  record for dialogs (R3, R4).
- The **mode** is connected when the existing `mode` table sets
  `final_say = true`. It replaces niwa's recorded mode (R6).

A workspace with neither, including one with no `[session.answers]` at all,
is absent for both. One without the other is connected only for the one it
configures. niwa's code names no particular tool. Like every
`[session.answers]` command, the `needs` command gets its request as JSON on
standard input, carrying the session's harness `session_id`. In a koto
workspace the command is a small wrapper that runs
`koto wait show --harness-session <session_id> --format v1`. That read lists
each open need of the session with its identity, kind, whether it is
blocking, and its dialog tag: the exact text `[need <identity>]` that a
dialog asking that need carries. The document names the session it
describes. niwa takes the read as unreadable (R8) when that session isn't the
one asked about, or when any tag isn't exactly `[need <identity>]` for its
own entry. An empty or odd tag is never matched.

**R2. Absent: niwa's own record decides.** Where the needs read is absent the
rule reads niwa's wait record exactly as it does today; where the mode is
absent it reads niwa's recorded mode exactly as it does today. In a workspace
absent for both, no new command is asked and no new row runs. The rows R8
lists change their decision word for every workspace, connected or not; that
change is deliberate and covered there.

**R3. Connected: three question cases.** Where the needs read is connected,
for a question dialog in an auto session, the rule looks for each listed
need's dialog tag as an exact substring of the dialog's text and puts the
dialog in one of three cases:

- `untagged`: no listed tag is found. This covers an untagged dialog, a tag
  for a need the read doesn't list, and an empty needs list.
- `non-blocking`: only tags of non-blocking needs are found.
- `blocking`: at least one blocking need's tag is found, whatever other tags
  are found with it.

A `blocking` dialog records `leave` with reason `blocking-need`. The other two
continue through the remaining rows as any dialog would. niwa's wait record
doesn't decide any question dialog here.

**R4. Connected: permission prompts.** Where the needs read is connected, a
permission prompt is `blocking`, and records `leave` with reason
`blocking-need`, only when the input of at least one of its pending
question-tool calls carries a blocking need's tag. The input of any other
pending call (a shell command, a file edit) is text the agent writes freely
and is never matched, so an agent can't keep a prompt for its own command
standing by writing a tag into it. Otherwise the prompt is `untagged` or
`non-blocking` by the same rules as R3, and continues through the remaining
rows whether or not the session holds blocking needs elsewhere.

**R5. The case is on the record.** Where the needs read is connected, the
rule asks it once per pass for each dialog in a session whose mode reads
auto. It asks before the table runs, but the table first uses the answer at
the rows that follow `interactive`: an unreadable read and a blocking case
are decided there, never ahead of the mode. Every decision line for that
dialog, whatever row decides it, carries a `case` field with one of four
values: `untagged`,
`non-blocking`, `blocking`, or `unreadable` when the read couldn't be used
(R8). A session that reads interactive records `leave` with reason
`interactive` whatever the read would say, even while the read is broken, and
its line carries no `case`. A line where the needs read is absent carries no
`case` field. A `held` line there is unchanged and names niwa's wait record,
as today.

**R6. Mode final say.** Where the mode is connected, the mode the rule reads
is the `mode` answer, in both directions: a session niwa records as
interactive reads auto when the answer is auto, and the reverse. The `mode`
request carries niwa's recorded mode, who set it and when, and, for a session
dispatched interactive, when its dispatch lease ends. A session with no mode
recorded anywhere reads interactive. The rule takes the answer as given. A
hand-set mode deciding first, the 900-second lease for a session dispatched
interactive, and an agent's own switch to auto ending the lease are rules of
the mode source, not of niwa's table.

**R7. Lease and dialog wait.** The rule never gets a dialog moving while the
session reads interactive; such a dialog records `leave` with reason
`interactive`. The dialog wait stays at 10 minutes. It counts from the later
of two times: the first pass that saw the dialog, and the time the session's
mode last turned auto. That is the `since` time the `mode` answer gives.
With niwa's own record it is the session state's mode `set_at` when a mode
set through `niwa mode` reads auto, and otherwise the dispatch time, since a
mode taken from the launch record doesn't change after launch. A dialog that
stood through a lease therefore
still waits the full 10 minutes after the lease lapses, and records `leave`
with reason `too-soon` until then.

**R8. Can't tell for doubt.** Each of these records decision `cant-tell`,
counts no attempt, leaves the session as it is, and is decided again on the
next pass. Its reason names what failed.

- A connected `mode` command fails (`answer-failed`), runs past its time
  limit (`answer-timeout`), answers `undecided` (`answer-undecided`) or
  answers something unreadable, including an `auto` answer without a valid
  `since` time (`answer-unreadable`). The time limits are today's answer
  command limits.
- A connected needs read fails, runs past its time limit, or returns a
  document whose version niwa doesn't know or can't parse
  (`needs-unreadable`). A failed read is never taken to mean the session
  holds no blocking need.
- niwa's authority check couldn't answer (`authority-unreadable`) or answered
  no (`no-authority`).
- niwa's own hold record is unreadable when retask checks it
  (`hold-unreadable`).

The retask state words other than `held`, such as `concurrency`, `busy` and
`stop-failed`, already record `cant-tell` and stay so. The kept state isn't
changed by any of these: not the dialog's first-seen time, not the attempt
count, not any kept leave. `disarmed` stays `leave`, because it is the
off-state the owner chose, not doubt.

The moves of `answer-failed`, `answer-timeout`, `answer-undecided` and
`no-authority` from `leave` to `cant-tell` apply to every workspace, connected
or not. That's deliberate: these are doubt, and `leave` read as a settled
answer. The session is still left standing and no attempt is counted. What
changes is the decision word on the line, the summary's counts by decision,
and what an alert route filtering on `leave` sees. On an armed host, a
session whose authority gives the unstick point to its dispatcher or a person
is refused by the authority check on every try, so it records `cant-tell`
with reason `no-authority` on every try. A refused dialog is tried again no
sooner than 10 minutes later, and writes no line in between.

**R9. Contract changes.** niwa's workspace-answers contract gains these
additions, each opt-in:

- the `needs` command and the document it returns;
- `final_say` on the `mode` table;
- the starting value and lease end in the `mode` request (R6);
- a required `since` time in an `auto` mode answer, and an optional basis
  word.

A configuration that has none of them asks the same commands in the same
order as before this change. Its decisions are the same, except that the
rows R8 moves record `cant-tell` where they recorded `leave`.

**R10. Backstop for permission prompts.** A permission prompt in an auto
session with nobody there, still standing once the 10-minute dialog wait of
R7 has run out, reaches `act` (`would-act` while acting is off) by the same rule
whether or not an in-session decline exists on the host. An in-session
decline acts at once, inside the session, so the 10-minute wait leaves it the
first move.

**R11. Acting stays off.** None of the above switches acting on. A host acts
only once the owner arms it there, after its record has passed the accuracy
check `niwa observe summary` reports. Until then every `act` the rule reaches
is recorded as `would-act`. On an armed host, the act must move what the
record says it would move. A session holding a niwa wait record and standing
on a `non-blocking` or `untagged` question dialog records `would-act`, so
neither the act's own `PreStop` and `PreDeliver` fact checks nor retask's
hold check may refuse it as held for a person. Each admits such a session
only when every open question-tool call is `non-blocking` or `untagged` by a
fresh needs read. Each refuses with `blocking-need` (`leave`) when one is
`blocking`, and with `hold-unreadable` (`cant-tell`) when that read or the
open calls can't be read. The refusal's reason word reaches the decision
line; a refusal from these checks is never recorded as a bare `held`.
Without a connected needs read, a held session on a question dialog is
still refused, as today. `niwa retask` from the command line and `niwa watch`
keep today's refusal for every readable hold.

**R12. One rule, two places.** The re-checks an act runs just before the stop
and just before the wake apply the same rule, in the same order, with the same
mode and needs sources as the pass. Each refuses, with no stop or wake, and
records `cant-tell`: with reason `mode-changed` when the mode's `since` time
is later than the pass's decision, and with reason `case-changed` when the
dialog's case is no longer what the pass saw.

### Non-functional

**R13. Record compatibility.** New fields on decision lines are additive. A
reader that doesn't know them reads the line as before, and `niwa observe
summary` gives the same counts for a record with them as for the same record
with them removed. The summary's counts by decision do change where a line's
decision itself changes, which is the R8 rows moving from `leave` to
`cant-tell`; that comes from the decision word, not from the new fields.

**R14. Guide and code agree.** Every new reason word (`blocking-need`,
`needs-unreadable`, `mode-changed`, `case-changed`), every changed one
(`answer-failed`, `answer-timeout`, `answer-undecided`, `no-authority`,
`hold-unreadable`), and its decision appear in `docs/guides/session-watcher.md`, held to the code by the
existing test that compares the guide's tables with the code.

**R15. No new dependency between tools.** niwa's Go code and its messages
contain no reference to koto. The guide names koto only as an example of
what a workspace may configure. A workspace without koto loses nothing.

## Acceptance Criteria

- [ ] In a workspace absent for both inputs, a test runs today's
  decision-table cases. It gets the same decision and reason for every one,
  except that `answer-failed`, `answer-timeout`, `answer-undecided` and
  `no-authority` record `cant-tell` where they recorded `leave`.
- [ ] Where the needs read is connected, three auto sessions with nobody there
  stand on question dialogs for 10 minutes. The first dialog's text carries no
  tag, the second a non-blocking need's tag, the third a blocking need's tag.
  They record `would-act` with `case: untagged`, `would-act` with
  `case: non-blocking`, and `leave` with reason `blocking-need` and
  `case: blocking`.
- [ ] A dialog carrying both a blocking and a non-blocking need's tag records
  `leave` with `case: blocking`. A dialog carrying a tag for a need the read
  doesn't list, or any dialog when the read lists no needs, records
  `case: untagged`.
- [ ] Where the needs read is connected, a session holding a niwa wait record
  whose question dialog carries a non-blocking need's tag records
  `would-act`, not `held`. On a test host armed with a fake session, retask's
  hold check admits that session and the act stops and wakes it. With the
  dialog's tag naming a blocking need instead, the hold check refuses it.
  With the needs read failing at the hold check, retask refuses with
  `hold-unreadable`. `niwa retask` from the command line still refuses the
  held session as `held-for-person`.
- [ ] A needs document whose `session` names another session, or with an
  entry whose `dialog_tag` is empty or isn't `[need <identity>]` for that
  entry, records `cant-tell` with reason `needs-unreadable`.
- [ ] With the needs read made to fail, time out, return an unknown `v`, and
  return text that isn't JSON, in turn, each pass records `cant-tell` with
  reason `needs-unreadable` and `case: unreadable`, never `would-act`. No
  attempt is counted and the first-seen time is unchanged.
- [ ] In an absent workspace, a session holding a niwa wait record and
  standing on its question dialog records `leave` with reason `held` and no
  `case` field. The same session on an unrelated permission prompt records
  `would-act`.
- [ ] Where the needs read is connected, a permission prompt in a session
  that holds a blocking need elsewhere records `would-act`. One whose pending
  question-tool call carries that need's tag records `leave` with reason
  `blocking-need`. One whose pending shell call's arguments carry that tag,
  with no question-tool call pending, records `would-act` with
  `case: untagged`.
- [ ] With the connected `mode` command made to fail, time out, answer
  `undecided` and answer garbage, in turn, each pass records `cant-tell` with
  the matching reason word. No attempt is counted and the first-seen time is
  unchanged. Once the command answers again, the next pass decides as usual.
- [ ] An act whose authority check answers no records `cant-tell` with reason
  `no-authority`. One whose check can't answer records `cant-tell` with reason
  `authority-unreadable`. Once the session's authority allows it, a later
  pass decides it again.
- [ ] A retask check that finds niwa's hold record unreadable records
  `cant-tell` with reason `hold-unreadable`.
- [ ] Where the mode is connected, take two sessions. One niwa records as
  interactive, and the answer reports auto: it is decided as auto. The other
  niwa records as auto, and the answer reports interactive: it records `leave`
  with reason `interactive`.
- [ ] Where the mode is connected, a session with no mode recorded anywhere,
  and whose `mode` answer is interactive, records `leave` with reason
  `interactive`. The `mode` request for a session dispatched interactive
  carries its recorded mode, setter, time and lease end.
- [ ] Take a session dispatched interactive, standing on a dialog from minute
  5, whose `mode` answer turns auto with `since` at minute 15. It records:
  - `leave` with reason `interactive` up to minute 15;
  - `leave` with reason `too-soon` from minute 15 until minute 25;
  - `would-act` after minute 25.
- [ ] In an absent workspace, an auto permission prompt with nobody there
  records `leave` with `too-soon` at 9 minutes after first seen, and
  `would-act` at 11 minutes. The same holds on a host where an in-session
  decline is installed but didn't fire for that prompt.
- [ ] In each case below, an act stops and wakes nothing, and records
  `cant-tell` with the reason shown:
  - the `PreStop` re-check finds the mode's `since` later than the pass's
    decision (`mode-changed`);
  - the `PreDeliver` re-check finds the same (`mode-changed`);
  - the `PreStop` re-check finds the dialog's case changed to `blocking`
    (`case-changed`);
  - the `PreDeliver` re-check finds the same (`case-changed`).
- [ ] Where the mode is connected, an `auto` mode answer with no `since`
  records `cant-tell` with reason `answer-unreadable`.
- [ ] Where the needs read is connected, a session that reads interactive
  records `leave` with reason `interactive` and carries no `case` field, and
  it does so with the needs read failing too.
- [ ] A workspace with the needs read connected and the mode absent decides
  question dialogs by the needs read and mode by niwa's record; one with the
  mode connected and the needs read absent decides mode by the answer and
  question dialogs by niwa's wait record.
- [ ] An act refused because the host is disarmed records `leave` with
  reason `disarmed`; a retask refusal with state word `busy` records
  `cant-tell` with reason `busy`.
- [ ] A workspace configuration with none of the R9 additions gets the same
  commands asked in the same order as before this change, and the same
  decisions apart from the R8 rows that move to `cant-tell`.
- [ ] `niwa observe summary` gives identical output for a record with the new
  fields and for the same record with them removed.
- [ ] Every new or changed reason word is in the guide's reason table, and
  the guide-matches-code test passes.
- [ ] A search of niwa's Go sources and message strings for `koto` finds
  nothing introduced by this change.
- [ ] On an unarmed host, no decision in any test above stops, wakes or sends
  anything to a session. On a test host armed with fake retask, only `act`
  decisions reach retask.

## Out of Scope

- Building, and switching acting on for any host: this PRD states
  requirements; implementation is later work and arming stays the owner's.
- The in-session decline of a permission prompt: separate work this
  feature only backs up.
- How koto stores the mode, the lease and the blocking mark, and how its
  adapter maps them: koto's work (koto#926 for the mode read; the blocking
  mark is read from the wait a session declares). This PRD names what niwa
  needs from them.
- Waking a session because its blocking question was answered, or any wake
  for a settled need: separate work on waits that end.
- An idle session with no dialog and nothing armed to wake it, a worker whose
  parent is gone, and alerting a person to a dialog left standing.
- The `question_owner` answer command's failure words, which belong to the
  parent-gone path.
- A sandbox for dispatched workers (niwa#908).

## Known Limitations

- A connected workspace depends on its adapter for every question dialog: an
  adapter that answers wrongly can let a blocking question's dialog be got
  moving. niwa trusts the answer as it trusts the configured command today.
- The match rests on the session putting the need's tag in the dialog text.
  A blocking question asked without its tag reads as untagged and is got
  moving; that is the intended pressure toward tagging, and the decision
  line names the case so the owner can see it.
- The needs read is only right if a question tool call that opens a
  dialog for a named need doesn't end the wait that names it. The design
  this PRD depends on for the blocking mark keeps such calls, and calls
  waiting on a person for a named need, from ending the wait.
- A dispatched session that can write `~/.niwa/` and the launch store's
  session-state ledger can rewrite the wake ledger or its limit history.
  Sandboxing isn't a precondition for acting: the owner said on 2026-12-14
  that it "should definitely not block session watch". This is a stated
  residual risk, which the owner confirms when arming each host. The
  `ledger-missing` check still disarms a host whose ledger disappears.

## Decisions and Trade-offs

**Connected is opt-in per workspace, not detected.** Alternatives were
detecting a koto install or treating any configured `leave_standing` as
connected. Detection would make niwa name koto; treating every existing
configuration as connected would change behaviour for workspaces that set up
answer commands for their own reasons. An explicit needs read and final-say
setting keep both tools independent and add no new inputs to existing
configurations. The doubt rows of R8 are the one change those configurations
see, and it is deliberate.

**niwa matches the dialog against need tags itself.** The alternative was
asking the workspace's `leave_standing` command to judge each dialog and
answer leave or go with a case word. A read that lists needs with their tags
lets niwa do the match the same way for every workspace, keeps the decision
line's case grounded in data niwa saw, and leaves `leave_standing` as it is
for workspaces that use it today.

**A refusal by niwa's authority check is "can't tell", not "leave".** The
authority check can refuse for a reason that later passes (authority can
change in place). Recording it as "can't tell" keeps the session visible and
re-decided, which is what the owner asked for when niwa's own check refuses.
A hold a person set stays `held`: that is the rule's answer, not a refusal.

**The dialog wait restarts when the mode turns auto.** The alternative,
counting from the first pass that saw the dialog, would move a dialog the
instant a lease lapsed. Restarting gives a person who arrives late the full
dialog wait.
