---
schema: brief/v1
status: Accepted
problem: |
  The observer's dialog rule still differs from what the owner decided: a niwa
  wait record shields any question dialog even where koto knows which question
  is blocking, a koto that can't answer reads as a reason to leave instead of
  "can't tell", and koto's view of the session's mode has no final say.
outcome: |
  An owner reading the record sees, for every dialog in a dispatched session,
  what the agreed rule decides: only a dialog for a question koto marks
  blocking stands in an auto session, a prompt nobody declined is got moving,
  and whatever niwa can't establish reads "can't tell", with no attempt counted.
motivating_context: |
  The dialog decision table, the retask path it acts through and the workspace
  answer commands have shipped (niwa#666, niwa#642, niwa#679, niwa#696,
  niwa#783). Since then the owner fixed how question dialogs are told apart,
  how a mode is read, and when acting may switch on, and the koto session-mode
  proposal (koto#926) became the shared vocabulary. This brief frames the part
  of the stuck-dialog work those decisions leave open.
---

# BRIEF: sw5-dialog-scope

## Status

Accepted

## Problem Statement

niwa's session watcher already decides, every pass, whether a dispatched
session standing on a permission prompt or a question dialog should be got
moving, and it records that decision even on hosts where acting is off. The
rule it applies was written before the owner settled three things, and today
it gets each of them wrong in a way the record makes visible.

First, question dialogs. The owner's rule is that in an auto session only a
dialog for a question koto records as blocking may stand: the session has
nothing else to do and is in an armed wait on it. A question koto has no
record of, or records as non-blocking, should be got moving like any other
dialog. Today niwa can't see that difference. Its own wait record
(`niwa wait set`) shields every question dialog in the session, and the
workspace's `leave_standing` command can answer only `leave` or `go`, so a
reader of the record can't tell which of the three cases a dialog was.

Second, doubt. When koto is set up but can't answer, or one of niwa's own
checks refuses an act, the owner wants the session left alone and the record
to say "can't tell", so a stuck session is never hidden behind a reason that
looks settled. Today a failed, timed-out or undecided answer command, and a
refusal by niwa's authority check, are recorded as `leave`.

Third, the mode. Whether a session counts as interactive is moving into koto,
with a dispatch lease: a session dispatched interactive stays interactive for
its first 15 minutes and lapses to auto if nobody arrives. niwa's table reads
its own launch record first and asks the workspace's `mode` command only after
the table has already decided to act, so koto can make a session more
attended but never less, and a lapsed lease isn't something niwa reads at all.

Underneath all three sits a change of role for permission prompts. Declining
a prompt inside the session, at once, is planned separately. Once it exists
the observer is the backstop for a prompt still standing because no decline
happened, and its rule has to stay right for that case without racing the
decline.

## User Outcome

The owner, reading the session watcher's record on a host where acting is
still off, sees for every dialog the decision the agreed rule gives and why.
A question dialog in an auto session stands only when koto marks its question
blocking, and the record names which of the three cases each dialog was. In a
workspace with no koto connected, niwa's own wait record decides, as it does
now. Where koto is set up but can't answer, or niwa's own check refuses, the
record says "can't tell", the session is left alone, no attempt is counted,
and a later pass tries again. A dialog in a freshly dispatched interactive
session is never got moving before its lease lapses.

When the owner later switches acting on for a host that has passed the
record's accuracy check, the same decisions become acts, and a permission
prompt that the in-session decline missed is got moving without anything
being approved or answered.

## User Journeys

### The owner reviews the record before switching a host on

The owner, deciding whether a host's watcher is ready to act, runs
`niwa observe log` after a week of dispatched work. Every dialog that stood
past the patience window carries a decision line whose reason says which rule
row decided it: a blocking question left standing, a non-blocking question or
one koto has never heard of marked `would-act`, a person active recently, a
lease not yet lapsed. Nothing reads `leave` where the honest answer was that
niwa couldn't find out.

### A koto-connected workspace with three stuck question dialogs

A workspace whose `[session.answers]` commands are an adapter over koto has
three auto workers, each standing on a question dialog with nobody there. One
asks a question koto has no record of, one asks a question koto records as
non-blocking, and one asks a question koto records as blocking. After the
patience window the first two read `would-act` (or are got moving, on an
armed host) with the case named, and the third is left standing because the
session is in an armed wait on it. niwa's own wait record plays no part here.

### A workspace with no koto at all

A workspace with no answer commands configured dispatches an auto worker that
holds a `niwa wait set` record for one question and then asks it. The dialog
stands with reason `held`, exactly as today. The same worker later hits an
unrelated permission prompt, and that prompt is got moving.

### koto is set up but can't answer

The koto adapter in a connected workspace starts failing: its store is locked,
or the command times out. Every dialog it is asked about reads `cant-tell`
with the failing question named, no attempt is counted, and the session is
left alone. Once the adapter answers again, the next pass decides as usual.

### The in-session decline missed a prompt

An auto worker on a host where the in-session decline is installed runs a
command the runner flags. The decline doesn't fire, because the session's
mode was recorded late or the product carrying it wasn't present. The prompt
is still standing after the patience window, and the observer treats it like
any other stuck prompt: it records `would-act`, or on an armed host stops and
wakes the session with every open call declined.

## Scope Boundary

### In scope

- The standing-prompt backstop: how the observer's rule treats a permission
  prompt still standing because no in-session decline happened, including
  its timing against that decline.
- The three-way question-dialog rule in a koto-connected workspace (no
  record, non-blocking, blocking), and how niwa's own wait record decides
  when no koto is connected.
- The "can't tell" record: which refusals and unreadable facts are recorded
  as "can't tell", that none counts an attempt, and that a later pass decides
  again.
- How the mode the rule reads comes from the shared mode read, including the
  dispatch lease and its effect on the patience window.
- The changes to niwa's workspace-answers contract the above needs.
- What acting looks like once the owner switches a host on, under the
  conditions already set, and the sandboxing question for that moment.

### Out of scope

- Building anything, or switching acting on for any host.
- The in-session decline of a permission prompt itself; this work is only
  its backstop.
- Designing the mode store, the lease, the session-mode vocabulary, or the
  blocking mark on a need: those are koto's and the waiting-on-owner work's,
  and this feature reads them.
- Waking a session whose blocking question was answered, or any other wake
  path for a settled need.
- An idle session with no dialog and nothing armed to wake it, a worker whose
  parent session is gone, and alerting a person about a dialog left standing.
- A sandbox for dispatched workers. Whether coordinators may stay
  unsandboxed on a host where acting is on is a question the design puts to
  the owner, not something this feature builds.
