---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-sw5-dialog-scope.md
---

# PRD: sw5-dialog-scope

## Status

Draft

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

**R1. Connected and absent.** A workspace counts as connected for dialogs
when its `.niwa/workspace.toml` configures a needs read and the `mode`
answer command with the final-say setting R6 and R9 name. Any other
workspace, including one with no `[session.answers]` at all, counts as
absent. niwa's code names no particular tool: "connected" means the
workspace's commands answer, whatever runs behind them. In a koto
workspace the needs read is `koto wait show --format v1`, which lists each
open need of the session with its identity, kind, whether it is blocking,
and its dialog tag (the text `[need <identity>]` a dialog asking that need
carries).

**R2. Absent: niwa's own record decides.** In an absent workspace the rule
reads mode and wait record from niwa's own session facts exactly as it does
today, and the decision table's rows, words and order are unchanged.

**R3. Connected: three question cases.** In a connected workspace, for a
question dialog in an auto session, the rule matches the dialog's text
against the dialog tags of the session's needs and tells apart three cases:
the text carries no tag the read lists (an untagged dialog included), it
carries the tag of a non-blocking need, or it carries the tag of a blocking
need. Only the third stands, with decision `leave`; the first two continue
through the remaining rows as any dialog would. niwa's own wait record
doesn't decide any question dialog in a connected workspace.

**R4. Connected: permission prompts.** In a connected workspace a permission
prompt stands only when one of its pending calls is a dialog whose text
carries a blocking need's tag. Any other permission prompt continues through
the remaining rows, whether or not the session holds blocking needs
elsewhere.

**R5. The case is on the record.** Every decision line for a dialog in a
connected workspace names which of the three cases the dialog was, or that
the case couldn't be read. A line in an absent workspace names niwa's wait
record as the basis when the `held` row decided.

**R6. Mode final say.** In a connected workspace, the mode the rule reads is
the workspace's `mode` answer, in both directions: a session niwa records as
interactive reads auto when the answer is auto, and the reverse. niwa's own
recorded mode is sent with the request as the starting value. A session with
no recorded mode reads interactive.

**R7. Lease and dialog wait.** The rule never gets a dialog moving while the
session reads interactive, including under a dispatch lease. The dialog wait
counts from the later of the first pass that saw the dialog and the time the
session's mode last turned auto, so a dialog that stood through a lease still
waits the full dialog wait after the lease lapses.

**R8. Can't tell for doubt.** Each of these records decision `cant-tell`,
counts no attempt, leaves the session as it is, and is decided again on the
next pass:

- a connected workspace's `mode` command that fails, runs past its time
  limit, answers `undecided` or answers something unreadable;
- a connected workspace's needs read that fails, runs past its time limit,
  or returns a document whose version niwa doesn't know or can't parse; a
  failed read is never taken to mean the session holds no blocking need;
- a refusal by niwa's authority check, whether it couldn't answer or answered
  no;
- any refusal retask returns before delivering a wake, other than a hold a
  person set (`held`).

The kept state is left as it was: the dialog's first-seen time, the attempt
count and any kept leave don't change.

**R9. Contract changes.** niwa's workspace-answers contract gains what R1 to
R8 need, as additions a workspace opts into: a needs read that replaces
niwa's wait record for dialogs, a final-say setting on `mode`, the starting
value and its lease end in the `mode` request, and the time the mode took
effect and its basis in the `mode` answer. An existing configuration without
these behaves exactly as it does today.

**R10. Backstop for permission prompts.** A permission prompt is decided by
the same rule whether or not an in-session decline exists on the host. The
dialog wait is never shorter than the time an in-session decline needs, so
the watcher never acts on a prompt the decline is still handling.

**R11. Acting stays off.** None of the above switches acting on. A host acts
only once the owner arms it there, after its record has passed the accuracy
check `niwa observe summary` reports. Until then every `act` the rule reaches
is recorded as `would-act`.

**R12. One rule, two places.** The re-checks an act runs just before the stop
and just before the wake apply the same rule, in the same order, with the
same mode source as the pass, and refuse when the mode took effect after the
pass decided.

### Non-functional

**R13. Record compatibility.** New fields on decision lines are additive; a
reader that doesn't know them reads the line as before, and `niwa observe
summary` counts don't move.

**R14. Guide and code agree.** Every new or changed reason word and its
decision appear in `docs/guides/session-watcher.md`, held to the code by the
existing test that compares the guide's tables with the code.

**R15. No new dependency between tools.** niwa's code, messages and docs
never name koto as a requirement; a workspace without koto loses nothing.

## Acceptance Criteria

- [ ] In an absent workspace, a test runs today's decision-table cases and
  gets the same decision and reason for every one.
- [ ] In a connected workspace, three auto sessions standing on question
  dialogs whose text carries no tag, a non-blocking need's tag and a blocking
  need's tag record `would-act`, `would-act` and `leave` after the dialog
  wait, each line naming its case.
- [ ] In a connected workspace, a session holding a niwa wait record whose
  question dialog carries a non-blocking need's tag records `would-act`, not
  `held`.
- [ ] With the needs read made to fail, time out, and return an unknown
  version in turn, each pass records `cant-tell`, never `would-act`, no
  attempt is counted, and the first-seen time is unchanged.
- [ ] In an absent workspace, a session holding a niwa wait record standing on
  its question dialog records `leave` with reason `held`, and the same session
  on an unrelated permission prompt records `would-act`.
- [ ] In a connected workspace, a permission prompt in a session that holds a
  blocking question elsewhere records `would-act`; one whose pending calls
  include the blocking question's dialog records `leave`.
- [ ] With the `mode` command made to fail, time out, answer `undecided` and
  answer garbage in turn, each pass records `cant-tell` naming the failure,
  no attempt is counted, and the first-seen time is unchanged; once the
  command answers again, the next pass decides as usual.
- [ ] An act refused by the authority check records `cant-tell`; once the
  session's authority allows it, a later pass decides it again.
- [ ] A session niwa records as interactive, which the `mode` answer reports
  auto, is decided as auto; one niwa records as auto, which the answer reports
  interactive, records `leave` with reason `interactive`.
- [ ] A session dispatched interactive, standing on a dialog from minute 5,
  whose `mode` answer turns auto at minute 15, records `leave` with
  `too-soon` until minute 25 and `would-act` after it.
- [ ] An act whose pre-wake re-check finds the mode took effect after the pass
  decided is refused, and no wake is delivered.
- [ ] A workspace configuration without the final-say setting gets the same
  answers asked in the same order as before this change.
- [ ] Every new or changed reason word is in the guide's reason table, and the
  guide-matches-code test passes.
- [ ] On an unarmed host, no decision in any test above stops, wakes or sends
  anything to a session.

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
- Acting rests on workers being unable to write `~/.niwa/` and the launch
  store's session-state ledger. A host whose dispatched sessions run without
  that restriction keeps the residual risk the existing design names.

## Decisions and Trade-offs

**Connected is opt-in per workspace, not detected.** Alternatives were
detecting a koto install or treating any configured `leave_standing` as
connected. Detection would make niwa name koto; treating every existing
configuration as connected would change behaviour for workspaces that set up
answer commands for their own reasons. An explicit needs read and final-say
setting keep both tools independent and existing configurations unchanged.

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
