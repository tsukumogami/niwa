---
schema: prd/v1
status: Draft
problem: |
  A session on a niwa host can stand on a permission prompt or a question
  dialog for hours while the person who could answer is away. The session
  watcher sees dispatched sessions only, tells nobody, and may act only on
  dispatched auto sessions on an armed host, so a person's own background
  sessions, the merge seat and supervised sessions wait until someone looks.
goals: |
  Whoever owns the host's work hears, wherever they are and within a bounded
  time, that a named session waits on a named prompt or question; they're
  reminded at a steady interval while it waits and the reminders stop when it
  clears. Nothing is approved or answered for them, idle and working sessions
  never reach them, and a broken route leaves the wait on the record.
upstream: docs/briefs/BRIEF-session-person-alert.md
---

# PRD: session-person-alert

## Status

Draft

## Problem Statement

Work on a niwa host runs in sessions nobody is watching: workers `niwa
dispatch` started, a coordinator's merge seat, a person's own background
session left running while they step away. Any of them can stop on a
permission prompt, such as a Bash command waiting for approval, or on a
question dialog, and then it does nothing until someone answers. The person
who could answer is usually somewhere else.

niwa's session watcher, `niwa observe run`, reads the runner's session
listing every two minutes. For each session `niwa dispatch` started it can
already tell a session waiting on a permission prompt or a question dialog
from one that is working or idle, and on a host a person armed it can stop
and wake a dispatched auto session that stands on a dialog with nobody
there. That leaves most stalled sessions with no route to a person:

- **Sessions niwa didn't dispatch**, the merge seat and a person's own
  background sessions among them. Since the session-watcher accuracy work
  narrowed the watcher to dispatched sessions, it writes no line for these,
  so their waits aren't even recorded.
- **Sessions the watcher must not act on**: ones whose authority has a person
  or a dispatcher deciding (supervised and strict sessions).
- **Every session on a host nobody armed.**

A watcher with no dispatched session to watch also isn't running at all: it
exits after the last dispatched session goes and starts again only at the
next dispatch. The waiting session's own remote connection isn't a
dependable way to find out either: it may be off, and it only shows the
session to someone already looking at it. So a session can lose an
afternoon to a prompt a person would have answered in ten seconds, and the
person never knew it was there.

## Goals

- The person who owns the host's work, away from the host, hears within a
  bounded time that a specific session is stopped on a prompt or a question,
  and what it is stopped on.
- They keep hearing about it at a steady interval while it stands, so one
  missed message doesn't strand the session, and stop hearing about it once
  the wait clears, whoever cleared it.
- Nothing on the host approves, answers or dismisses anything for them.
- A session that is working, idle with nothing open, finished or gone never
  produces a message.
- When the route to the person is down, the wait is still on the watcher's
  record and nothing acts in the person's place.

## User Stories

- As a developer who started a background session by hand with its remote
  connection off and went to lunch, I want a message on my phone naming the
  session and the Bash command it wants to run within a few minutes of it
  stopping, and reminders while it waits, so that I can come back and
  approve it instead of finding it stalled at the end of the day.
- As a workspace owner whose coordinator's merge seat lands pull requests
  while I'm out, I want a message naming the merge seat and the question it
  asks when it opens a question dialog, so that I can answer it from wherever
  I am, and no further reminder once it's answered.
- As a workspace owner who dispatched a batch of workers before going to
  bed, I want no messages for workers that finished their turns and sit
  idle or are still working, so that the messages I do get are always ones
  that need an answer.
- As a travelling owner whose host loses its connection while a worker
  waits on a prompt, I want the wait to stay on the watcher's record and
  nothing to approve or answer it in my place, so that I can see and answer
  it when I next look.
- As the operator setting this up, I want to point the alert at a route I
  already use, and to have niwa tell me plainly when that route needs a
  credential I haven't provided, so that the setup never creates accounts or
  credentials on my behalf.

## Requirements

### Which sessions and which waits

- **R1. Every listed session.** The watcher considers every session the
  runner's session listing shows on the host, whether or not `niwa dispatch`
  started it and whatever its authority: dispatched workers, the merge seat,
  a person's own background sessions, supervised and strict sessions.
- **R2. The two dialog classes alone trigger an alert.** A session triggers
  an alert only when the watcher records it as "waiting on a permission
  prompt" or "waiting on a question dialog", the classes the watcher already
  applies to dispatched sessions. No other class (working, either "turn ended
  waiting on someone" class, finished, any stopped class, gone, can't tell)
  triggers one, and neither does the waiting-on-a-person flag on a session
  whose class is not one of the two.
- **R3. One classifier.** Sessions niwa didn't dispatch are classified by the
  same rules, from the same sources, as dispatched ones. No second classifier
  and no class used only for them is added.
- **R4. Undispatched waits are recorded.** The watcher writes session lines
  for sessions niwa didn't dispatch while the listing shows a live process
  for them, marked `watched: false` as the record's existing field allows.
  These lines feed the alert and `niwa observe log`; they count toward no
  stop in `niwa observe summary` and toward none of its accuracy conditions.
  This supersedes, for these sessions, the session-watcher accuracy PRD's
  R5 and R6, which removed them.
- **R5. Never acted on.** The watcher never stops, wakes, retasks or writes
  any state for a session niwa didn't dispatch. Its acting path, its limits
  and its decision lines stay as they are, for dispatched sessions only. The
  alert itself never acts on any session.

### The alert

- **R6. What an alert says.** Each alert names the session and what it waits
  on. The session is named by a label the person can recognise (the name it
  was launched with when it has one, otherwise its working directory's last
  element) together with its short session id and the host's name. What it
  waits on is, for a permission prompt, the tool and the command or call it
  wants to run, and for a question dialog, the question it asks. When the
  watcher can't read what the session waits on, the alert names the kind of
  wait (permission prompt or question dialog) and says the detail couldn't
  be read.
- **R7. Bounded, cleaned detail.** Text taken from the session (its name, the
  command, the question) is cut to a fixed maximum length and has control
  characters removed, and recognisable secrets in a command are replaced
  before it leaves the host. A setting lets the operator withhold that text
  entirely, so alerts carry only the session's label and the kind of wait.
  The text goes only into the outbound alert: it is never written to the
  watcher's record or log.
- **R8. First alert within the set time.** The first alert for a wait is sent
  no later than 3 minutes after the watcher writes the session line that
  first records the session in one of the two dialog classes.
- **R9. Repeats while the wait stands.** While the watcher keeps recording the
  same wait, the alert repeats every 15 minutes, measured from the previous
  alert for that wait, with no limit on the number of repeats.
- **R10. Clearing.** A wait clears on the first pass that records the session
  in any class other than the two dialog classes and can't tell, or that no
  longer finds a live process for it in the listing. Once cleared, no further
  repeat is sent for it, and one short message says the wait cleared, but
  only when at least one alert for that wait was sent.
- **R11. Can't tell doesn't clear.** A pass that records the session as can't
  tell, or a pass whose listing couldn't be read, neither clears the wait nor
  restarts its repeat clock. Repeats due during such passes are held until the
  next pass that records the wait again.
- **R12. A new wait is a new alert.** A session that moves from one dialog
  class to the other, or from one prompt or question to a different one,
  starts a new wait: the old one clears (R10's message is not sent for a wait
  that a new wait replaced) and the new one gets its own first alert.
- **R13. Restart safe.** A watcher that restarts doesn't send a second first
  alert for a wait it already alerted on, and keeps the repeat clock from
  where it was.

### The route

- **R14. Reaches a person away from the host.** Alerts travel over a route
  that reaches a person who is not at the host, such as a push notification
  to a phone. A route that only shows something on the host's own screen
  doesn't meet this.
- **R15. Independent of the waiting session.** Delivery depends on nothing in
  the waiting session: not its remote connection, not its process, not any
  tool or hook running inside it. The watcher sends the alert itself.
- **R16. Off until configured.** Alerting is off on a host until its operator
  configures a route. With no route configured, the watcher behaves as it
  does today apart from R4.
- **R17. No credentials created.** niwa creates no account and no credential
  for a route. A route that needs a credential reads it from a place the
  operator put it, and when it is missing the configuring command and the
  watcher's log say so by name, without printing any credential.
- **R18. A broken route changes nothing else.** When an alert can't be
  delivered (the host is offline, the service refuses or times out), the
  watcher's pass goes on unaffected, the record still holds the wait, nothing
  approves, answers or acts in the person's place, and the watcher tries
  again no later than the next pass. A delivery fault is written to the
  watcher's log once per kind of fault, not once per pass.
- **R19. Test send.** The operator can send one test alert over the
  configured route from the command line and see whether it was delivered.

### When the watcher runs

- **R20. Runs with no dispatched session.** On a host with alerting
  configured, the watcher runs whether or not any dispatched session exists,
  and doesn't exit when the last dispatched session goes.
- **R21. Started without a dispatch.** Configuring alerting starts the
  watcher, and any niwa command that finds alerting configured and no watcher
  running starts it, as today's restart check does for a host with a
  dispatched session. A host with no route configured keeps today's start
  and exit rules.

### Non-functional

- **R22. Pass time.** Sending alerts never delays a pass by more than 10
  seconds in total, however many alerts are due or however the route fails.
- **R23. Cost of the restart check.** On a host with no route configured and
  no dispatched session, the check every niwa command makes stays one
  directory read and opens no file beyond it.

## Acceptance Criteria

- [ ] (R1, R4, R6, R8, R15) In a session niwa didn't dispatch, with its
      remote connection off, a Bash command left waiting at its permission
      prompt produces an alert over the configured route naming the session's
      label and short id and the Bash command, sent no later than 3 minutes
      after the watcher's record holds that session's first
      "waiting on a permission prompt" line, and the record's line for it
      reads `watched: false`.
- [ ] (R9) With that prompt left open for 47 minutes after the first alert,
      exactly three repeats arrive, at 15, 30 and 45 minutes (each within one
      pass of its due time).
- [ ] (R10) Once the prompt is answered and the watcher records the session
      as working, no further repeat arrives, and exactly one message saying
      the wait cleared arrives.
- [ ] (R1, R6) A question dialog left standing in the merge seat's session
      produces an alert naming the merge seat by the name it was launched
      with and the question it asks, within the same bound as the first
      criterion.
- [ ] (R2) A session whose turn ended and that sits idle with no dialog open
      for 30 minutes produces no alert, including one whose job state holds a
      block record (waiting on a person, but not on a dialog).
- [ ] (R2) A working session, a finished session and a session the watcher
      records as can't tell each produce no alert.
- [ ] (R3) The class table has the same rows before and after the change, and
      a test feeds the same listing row, job state and transcript to the
      classifier once as a dispatched session and once as an undispatched one
      and gets the same class and reason.
- [ ] (R4) `niwa observe summary` over a record holding undispatched lines in
      every class gives the same stop counts and condition results as over
      the same record with those lines removed.
- [ ] (R5) With the host armed and an undispatched session standing on a
      permission prompt past every acting delay, the watcher writes no
      decision line for it, never runs retask against it, and creates no
      unstick state file for it; the session's transcript gains no turn.
- [ ] (R5, R18) With the route pointed at an address that refuses every
      request, a dispatched session and an undispatched one each left on a
      prompt stay on it: no tool call is approved, no question answered, no
      decision line is added beyond what the host's arming already produces.
- [ ] (R7) A Bash command containing a 40-character token-shaped value
      and running past the length limit arrives with the token replaced and
      the text cut to the limit; with the withhold setting on, the alert
      carries the label and "permission prompt" and none of the command. No
      line of the record or the watcher's log contains the command text.
- [ ] (R6) A permission prompt whose pending call couldn't be read produces
      an alert naming the kind of wait and saying the detail couldn't be
      read.
- [ ] (R11) A wait interrupted by two passes recorded as can't tell, then
      recorded again, produces no cleared message and no new first alert,
      and its next repeat is due 15 minutes after the previous alert.
- [ ] (R12) A session that answers one prompt and stops on a different one
      within a single pass gets a first alert for the new prompt and no
      cleared message for the old one.
- [ ] (R13) Killing and restarting the watcher while a wait stands sends no
      second first alert, and the next repeat comes at the time it would have
      without the restart.
- [ ] (R16) On a host with no route configured, a session waiting on a
      prompt produces no outbound request.
- [ ] (R17) Configuring a route whose credential is missing fails with a
      message naming the missing credential and its expected location, and
      prints no credential value; no account or credential is created.
- [ ] (R18) With the host offline, a pass that has alerts due finishes, the
      record holds the waiting line, the log holds one line for the fault
      however many passes fail the same way, and the alert is delivered on
      the first pass after the route comes back.
- [ ] (R19) The test-send command reports delivered for a working route and
      names the fault for a refused one.
- [ ] (R20, R21) On a host with alerting configured and no dispatched
      session, the watcher is running after configuration, is running after
      it is killed and any niwa command runs, and is still running after the
      last dispatched session on the host is recorded finished.
- [ ] (R22) A route that never answers delays no pass by more than 10
      seconds.
- [ ] (R23) On a host with no route and no marker, a niwa command's watcher
      check performs one directory read (the existing test of that cost
      still passes).

## Out of Scope

- Approving, answering or dismissing anything, ever. The alert only tells.
- Getting a stuck session moving by stopping and waking it: that's the
  watcher's existing acting path, which stays limited to dispatched auto
  sessions on an armed host. Resuming stopped sessions is separate work too.
- Answering from the alert itself (reply-to-approve, action buttons).
- Sessions the runner's listing doesn't show, such as a foreground terminal
  session the runner doesn't track (see Known Limitations).
- Sessions on other hosts. Each host's watcher covers its own.
- Creating the accounts or credentials a route needs.
- Quiet hours and escalation chains; the person's phone settings cover these
  for now.

## Known Limitations

- The watcher sees only sessions the runner's listing shows. On the host
  this was checked on, the listing held background sessions only, so a
  session someone runs in a foreground terminal that the runner doesn't
  track isn't covered.
- A permission prompt takes two passes to confirm, so from the moment a
  prompt appears to the first alert is up to about 7 minutes (up to 4
  minutes before the record holds it, plus R8's 3).
- Repeats never stop on their own: a prompt left open overnight sends about
  four alerts an hour until someone answers it or stops the session.
- The command or question text, when not withheld (R7), passes through
  whichever service carries the alert, and that service's operator can read
  it.

## Decisions and Trade-offs

- **Only the two dialog classes alert, not the waiting-on-a-person flag.** The
  flag also covers sessions whose turn ended with a block record or a stated
  need; those are idle, and the brief excludes idle sessions. Alternative:
  alert on the flag. Rejected because it pages people about sessions with no
  dialog open.
- **Record undispatched sessions again, through the existing classifier.**
  The accuracy work removed undispatched lines to keep the record about
  dispatched sessions. Alerting needs the waits of the merge seat and of a
  person's own sessions, and the record's `watched` field already separates
  them and the summary already ignores `watched: false`. Alternative: classify
  them in memory and never record them. Rejected because R18 asks that the
  record hold the wait when the route is down.
- **3 minutes to the first alert, 15 between repeats.** The first alert goes
  out on the pass that records the wait, so 3 minutes covers that pass and a
  retry on the next one. Fifteen minutes is the lower end of paging tools'
  re-notification range and leaves time to get back to a host; shorter
  repeats teach people to mute the route. Alternatives: a grace period before
  the first alert (rejected: the bound in the brief runs from the watcher's
  first record, and an interactive person clears a prompt before the record
  confirms it anyway), and backing off between repeats (rejected for now:
  harder to predict and to test).
- **A cleared message, sent only after an alert.** Closes the loop so a
  person doesn't walk back to the host for nothing. Alternative: just stop.
  Rejected because silence can't be told from a dropped repeat.
- **Detail included by default, withholdable.** The evidence a person needs to
  decide is the command or the question, so alerts carry it by default, cut
  and with secrets replaced. Alternative: withhold by default. Rejected
  because an alert that says only "a prompt" makes the person go and look
  before they can decide anything.
- **The watcher runs with no dispatched session only when alerting is
  configured.** Keeps today's cost and lifetime on hosts that don't use
  alerting.
- **The route is a design choice.** This PRD fixes what the route must do
  (R14 to R19); which service carries it, and how its credential is held,
  are settled in the design.
