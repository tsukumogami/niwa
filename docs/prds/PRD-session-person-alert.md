---
schema: prd/v1
status: In Progress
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

In Progress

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
  produces an alert; the one message such a session can produce is the
  cleared message for a wait it was alerted on.
- When the route to the person is down, the wait is still on the watcher's
  record and nothing acts in the person's place.

## User Stories

- As a developer who started a background session by hand with its remote
  connection off and went to lunch, I want a message on my phone naming the
  session and the Bash command it wants to run within 3 minutes of the
  watcher recording it as waiting, and reminders while it waits, so that I can come back and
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

Terms used below. A **pass** is one run of the watcher over the runner's
listing; passes start every 2 minutes. A **route** is the configured way
alerts leave the host. A **wait** is one stretch of time a session spends in
one of the two dialog classes on one prompt or question; R12 says when one
wait ends and another starts. An alert or message is **sent** when the route
accepts it; one the route didn't accept counts as not sent, so "first alert",
"latest alert" and "at least one alert was sent" below count only accepted
ones, and an unaccepted one, a cleared message included, is tried again
under R18. "Delivered" below means the same as sent.

### Which sessions and which waits

- **R1. Every listed session.** On a host with a route configured, the
  watcher considers every session the runner's session listing shows,
  whether or not `niwa dispatch` started it and whatever its authority:
  dispatched workers, the merge seat, a person's own background sessions,
  supervised and strict sessions. A session the listing holds more than one
  row for is classed as the watcher classes it today (can't tell), and so
  triggers no alert.
- **R2. The two dialog classes alone trigger an alert.** A session triggers
  an alert only when the watcher records it as "waiting on a permission
  prompt" or "waiting on a question dialog", the classes the watcher already
  applies to dispatched sessions. No other class (working, either "turn ended
  waiting on someone" class, finished, any stopped class, gone, can't tell)
  triggers one, and neither does the waiting-on-a-person flag on a session
  whose class is not one of the two.
- **R3. One classifier.** Sessions niwa didn't dispatch are classified by the
  same rules, from the same sources, as dispatched ones. No second classifier
  and no class used only for them is added; the class table `niwa observe
  --help` prints is unchanged.
- **R4. Undispatched waits are recorded.** On a host with a route
  configured, the watcher writes session lines for each session niwa didn't
  dispatch while the listing shows a live process for it, under the same
  rule as dispatched sessions (a line when its class, reason or deciding
  source values change, and one on the watcher's first pass), marked
  `watched: false`. A listed session with no live process gets no line.
  These lines count toward no stop in `niwa observe summary` and toward none
  of its accuracy conditions. This supersedes, for these sessions on such
  hosts, the session-watcher accuracy PRD's R5 and R6, which removed them.
- **R5. Never acted on.** The watcher never stops, wakes or retasks a session
  niwa didn't dispatch, writes no decision line for it, and keeps no acting
  state for it (the per-session state its acting path keeps for dispatched
  sessions). Its acting path, limits and decision lines stay as they are, for
  dispatched sessions only. The alert itself never acts on any session.

### The alert

- **R6. What an alert says.** Each alert carries:
  - the session's label: the name the session was launched with when the
    listing gives one, otherwise the last element of its working directory,
    otherwise the word `unnamed`;
  - the first 8 characters of its session id, and the host's name as the
    operating system reports it (what the `hostname` command prints);
  - the kind of wait, "permission prompt" or "question dialog";
  - for a permission prompt, the tool and the command or call it wants to
    run (for Bash, the command line); for a question dialog, the question it
    asks.

  When the watcher can't read what the session waits on, the alert carries
  the kind of wait and the words "detail unreadable" in place of the last
  item.
- **R7. Bounded, cleaned detail.** Text taken from the session (its label,
  the command or call, the question) has control characters removed, and is
  cut to 64 characters for the label and 200 for each other item; cut text
  is followed by the mark `[cut]`, which doesn't count toward the limit. Before a command or call leaves the host, any
  value of a `KEY=value` or `--flag value` pair whose name contains `TOKEN`,
  `SECRET`, `PASSWORD`, `PASSWD` or `KEY` (any case), any `Authorization:`
  header value, and any unbroken run of 32 or more letters, digits, `-`, `_`,
  `+`, `/` or `=` is replaced with `[redacted]`; this replacement runs on the
  whole text before it is cut. Whether an alert carries the session's text
  at all is a route setting with no default: the command that configures a
  route refuses unless the operator chooses either to include the text or to
  withhold it. With the text withheld, an alert carries only the first 8
  characters of the session id, the host's name and the kind of wait. None
  of this text is written to the watcher's record or log.
- **R8. First alert within the set time.** The first alert for a wait is sent
  no later than 3 minutes after the watcher writes the session line that
  first records the session in one of the two dialog classes.
- **R9. Repeats while the wait stands.** While the wait stands, repeats fall
  due at 15, 30, 45 and so on minutes after the wait's first alert, and
  each is sent on the first pass at or after its due time, so no later than
  one pass (2 minutes) after it. There is no limit on the number of repeats.
- **R10. Clearing.** A wait clears on the first pass that records the session
  in any class other than the two dialog classes and can't tell, or that
  finds no live process for the session in a listing it could read. Once a
  wait clears, no further repeat is sent for it. If at least one alert was
  sent for it, one message saying the wait cleared is sent, within R8's
  bound measured from the clearing pass; if none was, nothing is sent.
- **R11. Can't tell doesn't clear.** A pass that records the session as can't
  tell, or a pass whose listing couldn't be read, neither clears the wait nor
  restarts its repeat clock. A repeat that falls due during such passes is
  sent on the next pass that records the wait again.
- **R12. Telling waits apart.** A wait is identified by the session, the
  dialog class and, for a permission prompt whose pending call the watcher
  can read, that call's id (never its text). A question dialog, and a
  permission prompt whose pending call can't be read, is identified by the
  session and the class alone, so two such waits in a row with no other
  class recorded between them count as one. A pass that records the same
  session in a dialog class with a different identity ends the old wait and
  starts a new one: the new one gets its own first alert, and no cleared
  message is sent for the old one.
- **R13. Restart safe.** The watcher keeps, across its own restarts, each
  open wait's identity and the time of its latest alert, for dispatched and
  undispatched sessions alike, and nothing of the session's text. A
  restarted watcher sends no second first alert for a wait it already
  alerted on, keeps that wait's repeat clock, and sends no cleared message
  for a wait it had already reported cleared.

### The route

- **R14. Reaches a person away from the host.** The default route, the one
  the design names and niwa's guide documents, delivers alerts as push notifications to a phone
  app over the internet. A route that only shows something on the host's own
  screen doesn't meet this.
- **R15. Independent of the waiting session.** Delivery depends on nothing in
  the waiting session: not its remote connection, not its process, not any
  tool, hook or server running inside it. The watcher sends the alert
  itself.
- **R16. Off until configured.** Alerting is off on a host until its operator
  configures a route. With no route configured, the watcher's start, exit,
  record and outbound traffic are exactly what they are today: R1, R4, R20
  and R21 don't apply.
- **R17. No credentials created.** niwa creates no account and no credential
  for a route. A route that needs a credential reads it from a place the
  operator put it. When it is missing, the configuring command refuses and
  names the missing credential and where niwa looks for it; when it goes
  missing later, the watcher's log says so once by the same name. Neither
  prints a credential value.
- **R18. A broken route changes nothing else.** When an alert can't be
  delivered (the host is offline, the service refuses, times out, or its
  credential is missing), the record still holds the wait, nothing approves,
  answers or acts in the person's place, and the watcher tries again on each
  later pass until it delivers or the wait clears. A delivery fault is
  written to the watcher's log once per kind of fault (unreachable, refused,
  timed out, credential missing) per watcher lifetime, not once per pass.
- **R19. Test send.** The operator can send one test alert over the
  configured route from the command line and is told whether it was
  delivered and, when it wasn't, which kind of fault stopped it.

### When the watcher runs

- **R20. Runs with no dispatched session.** On a host with a route
  configured, the watcher runs whether or not any dispatched session exists,
  and doesn't exit when the last dispatched session goes.
- **R21. Started without a dispatch.** Configuring a route starts the
  watcher, and any niwa command that finds a route configured and no watcher
  running starts it, as today's restart check does for a host with a
  dispatched session. Removing the route (the command or setting that does
  so is the design's to name) puts the host back on today's start
  and exit rules: the watcher exits after the first pass that leaves no
  dispatched session.

### Non-functional

- **R22. Pass time.** Sending alerts never delays a pass by more than 10
  seconds in total, however many alerts are due and however the route fails.
  An alert not sent within that time is sent on a later pass, still within
  R8's bound when the route is working.
- **R23. Cost of the restart check.** On a host with no route configured and
  no dispatched session, the check every niwa command makes stays one
  directory read and opens no file.

## Acceptance Criteria

The criteria are checked with the watcher's clock and the route replaced by
test doubles where they say so; "a test route" is one that records every
alert it receives.

- [ ] (R1, R4, R6, R8, R15) In a session niwa didn't dispatch, launched with
      a name, its remote connection off and no hooks or MCP servers, a Bash
      command left at its permission prompt produces an alert on the test
      route carrying the session's name, the first 8 characters of its
      session id, the host's name, "permission prompt", the tool `Bash` and
      the command, sent no later than 3 minutes after the record's first
      "waiting on a permission prompt" line for that session, and that line
      reads `watched: false`.
- [ ] (R1) A session the listing holds two rows for is recorded can't tell
      and produces no alert.
- [ ] (R6) A session whose listing row has neither a name nor a working
      directory is labelled `unnamed`.
- [ ] (R6) The same session launched without a name is labelled with the last
      element of its working directory.
- [ ] (R6) A permission prompt whose pending call can't be read produces an
      alert carrying "permission prompt" and "detail unreadable".
- [ ] (R9) With the watcher's clock advanced, a wait left open for 47 minutes
      after its first alert gets exactly three repeats, each sent on the
      first pass at or after 15, 30 and 45 minutes from the first alert.
- [ ] (R10) Once the prompt is answered and the next pass records the
      session as working, no further repeat is sent and exactly one cleared
      message is sent.
- [ ] (R10) A waiting session whose process ends (the listing, read
      successfully, shows no live process for it) gets one cleared message
      and no further repeat.
- [ ] (R10) A prompt answered before any alert was sent for it produces no
      alert and no cleared message.
- [ ] (R1, R6) A question dialog left standing in the merge seat's session,
      launched by its coordinator with a name, produces an alert carrying
      that name, "question dialog" and the question's text, within the
      bound of the first criterion.
- [ ] (R2) A session whose turn ended and that sits idle with no dialog open
      for 30 minutes produces no alert, including one whose job state holds a
      block record.
- [ ] (R2) A working session, a finished session and a session recorded as
      can't tell each produce no alert.
- [ ] (R3) The class table `niwa observe --help` prints is unchanged, and the
      same listing row, job state and transcript fed to the classifier once as
      a dispatched session and once as an undispatched one give the same
      class and reason.
- [ ] (R4) A listed undispatched session with no live process gets no line in
      the record, and an undispatched session whose class doesn't change
      between two passes gets no second line.
- [ ] (R4) `niwa observe summary` over a record holding undispatched lines in
      every class gives the same stop counts and condition results as over
      the same record with those lines removed.
- [ ] (R5) On an armed host, an undispatched session left on a permission
      prompt for 30 minutes gets no decision line, no retask, no acting state
      file and no new turn in its transcript.
- [ ] (R5, R18) With the route refusing every request, a dispatched session
      and an undispatched one each left on a prompt stay on it with no tool
      call approved and no question answered, and the record's decision lines
      for the dispatched session are the same as in a run with no route
      configured.
- [ ] (R7) A Bash command 300 characters long that holds `API_TOKEN=abc123`,
      `--password hunter2`, an `Authorization: Bearer x` header, a 40-character
      run of letters and digits and a control character arrives with each of
      the four values replaced by `[redacted]`, the control character removed,
      and the text cut at 200 characters followed by `[cut]`; a label of 100
      characters arrives cut at 64.
- [ ] (R7) Configuring a route without choosing to include or to withhold
      the session's text fails, names the missing choice and writes no
      route.
- [ ] (R7) With the text withheld, the alert carries the short id, the
      host and "permission prompt", and none of the label, tool or command.
- [ ] (R7) After the alerts above, no line of the record or the watcher's
      log contains the command, the question or the session's name.
- [ ] (R11) A wait recorded, then recorded can't tell for two passes, then
      unreadable for one pass, then recorded again produces no cleared
      message and no new first alert, and a repeat that fell due during
      those passes is sent on the pass that records it again.
- [ ] (R12) A session that answers one prompt and stops on a different one
      within a single pass gets a first alert for the new prompt and no
      cleared message for the old one; the same holds for a session that
      moves from a permission prompt to a question dialog.
- [ ] (R13) Restarting the watcher while a wait stands sends no second first
      alert, and the next repeat comes on the pass it would have come on
      without the restart; restarting it after a wait cleared sends no second
      cleared message. The watcher's kept state holds no command, question or
      session name.
- [ ] (R14) The default route delivers a test alert to a phone with the
      service's app installed whose only connection is its mobile data
      network (Wi-Fi off), checked once by hand at release.
- [ ] (R16) On a host with no route configured, a session niwa didn't
      dispatch on a prompt produces no outbound request and no record line,
      and the watcher exits after the pass that leaves no dispatched session.
- [ ] (R17) Configuring a route whose credential is missing fails with a
      message naming the credential and where niwa looks for it; removing the
      credential after configuring gives one log line with the same name;
      neither output contains a credential value, and no account or
      credential is created.
- [ ] (R18) With the host offline, a pass that has alerts due finishes, the
      record holds the waiting line, the log holds one line for the
      unreachable fault however many passes fail the same way and one more
      once the service starts refusing instead, and the alert is delivered on
      the first pass after the route works again.
- [ ] (R19) The test-send command reports delivered for a working route and
      names the fault kind for a refused one and for an unreachable one.
- [ ] (R20, R21) On a host with a route configured and no dispatched session,
      the watcher is running after configuration, is running again after it
      is killed and any niwa command runs, and is still running after the
      last dispatched session on the host is recorded finished; after the
      route is removed, it exits after the next pass that leaves no
      dispatched session.
- [ ] (R22) With 20 alerts due in one pass and a route that accepts the
      connection and never answers, the pass finishes no more than 10
      seconds later than the same pass with no route.
- [ ] (R23) On a host with no route and no marker, a niwa command's watcher
      check reads one directory and opens no file (the existing test of that
      cost still passes).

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
- R7's rule for long unbroken runs also replaces harmless long values, such
  as file paths or hashes in a command, so an alert can show `[redacted]`
  where nothing secret stood.
- Two question dialogs in a row, or two unreadable permission prompts in a
  row, with nothing else recorded between them count as one wait (R12), so
  the second gets no first alert of its own; its repeats still come.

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
- **Detail included or withheld by the operator's explicit choice, with no
  default.** The evidence a person needs to decide is the command or the
  question, so an alert can carry it, cut and with secrets replaced; but it
  leaves the host for a third-party service, so configuring a route requires
  the operator to say which they want. Alternatives: include by default
  (rejected because session text would reach a third party without anyone
  having chosen that), and withhold by default (rejected because an alert
  that says only "a prompt" makes the person go and look before they can
  decide anything, and a default nobody chose would hide that trade).
- **The watcher runs with no dispatched session only when alerting is
  configured.** Keeps today's cost and lifetime on hosts that don't use
  alerting.
- **The route is a design choice.** This PRD fixes what the route must do
  (R14 to R19); which service carries it, and how its credential is held,
  are settled in the design.
- **Undispatched sessions are recorded only on hosts with a route.** A host
  that doesn't use alerting keeps the accuracy work's narrower record
  exactly. Alternative: record them everywhere. Rejected because nothing on
  such a host reads those lines.
- **A wait is told apart by its pending call's id, not its text.** The id is
  enough to see a new prompt replace an old one, and keeping it lets the
  watcher survive a restart without keeping anything the session wrote.
  Alternative: compare the command or question text. Rejected because R7
  keeps that text out of everything the watcher stores.
- **Secrets are found by fixed patterns.** niwa's existing redactor scrubs
  values it was given, and a session's command holds values niwa never saw,
  so R7 names the patterns instead. They catch the common shapes, not every
  secret; withholding the text is there for anyone who needs certainty.
