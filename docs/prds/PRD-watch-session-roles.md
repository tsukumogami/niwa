---
schema: prd/v1
status: In Progress
problem: |
  A developer asked to review a pull request gets a contained session from
  `niwa watch` with a drafted review in it, and that session is invisible
  where they look for their other work. `niwa sessions` doesn't list it,
  nothing says what it's for, `niwa retask` can't reach it, the draft is a
  file nobody prints, and the only discard takes every review at once. bunki
  reads `niwa sessions`, so it can't show these sessions either.
goals: |
  Each drafted review sits in the developer's one session list, in bunki and
  in a terminal, labelled PR reviewer with its pull request's title and link.
  The developer filters the list to that role, reads the draft, asks the
  session for a change and discards the reviews they don't want, one at a
  time. A finished draft raises koto's `review` need so the list of what waits
  on the person shows it from a record, and the session runs under exactly
  the containment it has today.
upstream: docs/briefs/BRIEF-watch-session-roles.md
---

# PRD: watch session roles

## Status

In Progress

## Problem Statement

`niwa watch --once` stages a contained Claude session for each pull request
a developer is asked to review. The session reads the pull request inside a
sandbox that can't send anything out, writes a drafted review to a file in
its instance, and stops. The developer then has to find it. Today they can't
find it in the places they find everything else:

- `niwa sessions` builds its rows from session mappings and launch records.
  A review session has neither, so it isn't listed, and `niwa sessions
  <target>` refuses it as not dispatched.
- Nothing records what the session is for. niwa records a `dispatch_role` of
  director, manager, worker or none on a dispatched session (#1173), and a
  review session isn't dispatched.
- The staged record keeps the pull request's link but not its title, and the
  drafted text is a file niwa knows the path of and never prints.
- `niwa retask` resolves targets through launch records, so it can't send a
  review session a follow-up. Today a follow-up means attaching to the
  session with `niwa watch open`.
- `niwa watch discard --source github` discards every staged review at once.
  There's no way to drop one.
- Nothing records that the draft is ready for the person. The list of what
  waits on a person reads koto's needs, and a review session raises none.

bunki, the desktop app, reads `niwa sessions --json` for its session list and
koto's needs for what waits on the person, so a review session is invisible
there too.

The product owner set the direction for this work: work that arrives on its
own has no inbox of its own. It's an ordinary session in the one session
list, and a role on the session says what it is, "a role that I can see and
filter by". bunki is the preferred place to meet it, and a person without
bunki gets the same result from niwa's commands. PR reviewer is the only role
defined now; other roles come with later sources.

Two existing fields constrain where the role goes. bunki's session tree sorts
its top level by `dispatch_role` (tsukumogami/bunki#163), and #1170 plans to
let a running session's `dispatch_role` change. A review role kept in
`dispatch_role` would reorder bunki's tree and could be changed by the
promotion that #1170 adds. And `--role` on `niwa dispatch` already names
authority grant shortcuts. So the role gets a field and a flag of its own.

## Goals

- A developer sees every drafted review in the same session list as their
  other sessions, in bunki and in `niwa sessions`, each labelled PR reviewer
  with its pull request's title and link.
- They filter the list to PR reviewers, in bunki or with one `niwa sessions`
  flag, and see those sessions and nothing else.
- They read the drafted text, ask its session for a change and read the reply
  and the updated draft, from bunki or with niwa commands.
- They discard one review by name, from bunki or with a niwa command, and
  find it gone from both.
- A finished draft is on record as koto's `review` need, readable from
  outside the cage, so the person's list of what waits on them shows it from
  a record, not by guessing from state.
- Nothing about the role, the listing or the follow-up loosens the
  containment a review session runs under.

## User Stories

- As a developer with bunki open, I want the reviews niwa drafted for me to
  appear in my session list with a PR reviewer label and the pull request's
  title, so I find them where I find everything else.
- As a developer with a busy session list, I want to filter it to PR
  reviewers, so I can work through the reviews without the rest in the way.
- As a developer without bunki, I want `niwa sessions` to list the same
  review sessions and filter them by the same role, so a terminal gets me
  the same result.
- As a developer reading a draft, I want to ask its session for a change, or
  a closer look at one file, and read the reply and the updated draft, from
  bunki or with a command, so I don't have to attach to the session to steer
  it.
- As a developer with reviews I don't want, I want to discard one review by
  name and see it gone from bunki and from `niwa sessions`, without touching
  the others.
- As a reviewer checking the feature's safety, I want a hostile pull
  request's session to stay under the same containment after it's labelled,
  listed and sent a follow-up, so steering a review can't become a way out
  of the cage.
- As the person whose list shows what waits on them, I want a finished draft
  to raise a recorded need, so the list shows it from a record and doesn't
  infer it.

## Requirements

### Terms

- **Review session.** A Claude session `niwa watch` starts to draft a review
  of one pull request, including the same session when a later pass resumes
  it on new commits. Document sessions that `niwa watch` stages for accepted
  documents aren't review sessions.
- **Handle.** The name niwa gives a staged review, the one `niwa watch
  staged` prints and `niwa watch open` takes (for example
  `watch_acme_widgets_42`).
- **Naming a review.** Where a command takes a review by name, the name is
  its handle, its Claude session id or its short id. A name that matches no
  review, or matches more than one, is refused before anything is done:
  the command names the problem and exits 2.
- **Session role.** The new field, `session_role`, saying what a session is
  for. Its words are `pr-reviewer` and `none`.
- **Draft.** The review text the session writes to its draft file in its
  instance.
- **Finished draft.** A draft whose session is idle with no turn in flight
  and whose draft file is non-empty. Idle is the activity `niwa sessions`
  already reports for a session. A session whose process has exited counts
  as idle, so a crashed session with a non-empty draft has a finished
  draft and the person is asked to look at it; that is intended, since the
  person reads the draft before using it.
- **Draft digest.** The SHA-256 of the draft file's bytes. A draft is new
  when its digest differs from the one the open need names.
- **The person's list.** The list of what waits on the person, which reads
  koto's open needs addressed to the person. bunki's Waiting on you is its
  window onto it.
- **Command path.** Doing something with niwa (and koto) commands alone, with
  bunki not installed.
- **Containment posture.** The setting `niwa watch` already has for how a
  review session's attempt to write outside its instance is handled. Under
  hard-deny the write is refused outright. Under operator-approval Claude
  Code shows a permission prompt, and the write happens only if the person
  approves it; nothing in niwa or the session approves it for them.
- **Sanitized.** A terminal escape sequence (CSI, OSC and every other
  sequence starting with ESC) is deleted whole, not just its ESC byte, and
  each control character being removed is deleted, not replaced. Control
  characters are the Unicode category Cc (U+0000 to U+001F, U+007F and
  U+0080 to U+009F) plus the bidirectional controls U+200E, U+200F and
  U+202A to U+202E and U+2066 to U+2069. For example the title
  `\x1b[31mfix\r\tit` is sanitized to `fixit`.
- **On a terminal.** Standard input and standard error are both terminals.
- **Waiting on you and the needs band.** Two parts of bunki's window:
  Waiting on you is the list of sessions waiting on the person; the needs
  band is the count of open needs shown per session tree. The role filter
  applies to the first and never to the second (R28).

### The role

- **R1. Every review session carries the PR reviewer role.** niwa records
  `session_role = pr-reviewer` for each review session when it stages it, on
  the host, in niwa's own records. The session doesn't write it and can't
  change it. It's the same for the session's whole life, including after a
  pass resumes it on new commits and after a follow-up.
- **R2. A field of its own.** `session_role` is separate from
  `dispatch_role`. A review session reports `dispatch_role = none`. A session
  `niwa dispatch` started reports `session_role = none`. Neither field is
  derived from the other, from the session's name, or from its children, and
  a change to `dispatch_role` (#1170) never changes `session_role`.
- **R3. The role grants nothing.** Recording or reading `session_role`
  changes no containment, permission mode, authority grant, or command the
  session may run. It's a label.
- **R4. Old records.** A staged review recorded before this feature, when
  `niwa sessions` lists it, reports `session_role = pr-reviewer`. A dispatched
  session's record that predates the field reports `none`.

### The listing

- **R5. Review sessions are listed.** `niwa sessions` and `niwa sessions
  --json` list one row per staged review record, alongside the dispatched
  sessions, in each workspace `niwa sessions` lists today (every workspace
  root registered with niwa on the host). A review whose Claude
  session id niwa couldn't capture is still listed, by its handle, with the
  identity fields it lacks left empty and `exists` false.
- **R6. The role on every row.** Every `niwa sessions --json` row carries a
  `session_role` key, always present, beside `dispatch_role`. The text
  listing shows a ROLE column that prints `pr-reviewer` for review sessions
  and the `dispatch_role` word for others, or a dash for `none`.
- **R7. What a review row says.** A review session's JSON row also carries a
  `review` object, present only on review rows and absent from every other
  row. It holds:
  - `request`: `owner/repo#number`;
  - `url`: the pull request's link;
  - `title`: the pull request's title (R8), which niwa writes into the
    staged record's own title field, already sanitized and capped, when it
    stages or resumes the review, from the fetch it
    already makes; empty for a record staged before this feature until
    the next pass that resumes it;
  - `handle`: the review's handle;
  - `state`: `fresh`, `stale` or `halted`, the words `niwa watch staged`
    reports today, with `halted` taking precedence over `stale` (`fresh`: the draft is for the head the last pass saw;
    `stale`: that head has moved past `drafted_commit`; `halted`: the
    pass stopped resuming the review, as it does today);
  - `drafted_commit`: the commit the session last reviewed;
  - `has_draft`: whether the draft file is non-empty;
  - `need`: `unavailable` when niwa's last attempt to raise, replace or
    withdraw the review's need, or to record its wait (R37), failed for any
    reason (no Claude session id, koto missing or refusing, the store not
    writable); otherwise `open`
    when a `review` need was open for it at the last pass and `none` when
    none was. The listing reads this from the staged record, which each
    pass updates from koto, and asks koto nothing itself (R35), so a need
    the person settles reads `open` until the next pass. A review
    for which niwa hasn't yet tried, because no draft has been finished,
    reads `none`.
    `unavailable` wins over the other two;
  - `need_reason`: why, present only when `need` is `unavailable`;
  - `koto_session`: the koto session its need is raised under (R15), empty
    when its Claude session id isn't known.

  The text listing shows the request and title for a review row.
- **R8. The title is pull-request author text.** The title shown in R7 is
  sanitized with every control character (including carriage return,
  newline and tab) removed, and is then cut to at most 1024
  bytes on a UTF-8 character boundary (the cap niwa already applies when it
  fetches it), and is documented in the JSON
  reference as author-supplied text. niwa never puts it into a prompt, a
  brief, an ordering or a decision.
- **R9. Filter by role.** `niwa sessions --session-role <word>` lists only
  the rows whose `session_role` equals `<word>`, in text and with `--json`.
  It accepts `pr-reviewer` and `none`, and may be given more than once, in
  which case a row matching any of the words is listed. Any other word, or an
  empty one, is a usage error that exits 2 before anything is read. The flag
  works only on the listing: given with a target it's a usage error that
  exits 2, as `--last-message` is without one. It never filters on `dispatch_role`, and `--role` keeps its
  meaning.
- **R10. No source, no such sessions.** In a workspace where no review has
  ever been staged, none of that workspace's rows carries
  `session_role = pr-reviewer`. When that holds for every workspace
  registered on the host, `niwa sessions --session-role pr-reviewer` prints
  an empty list and exits 0.

### Reading a review

- **R11. The drafted text by command.** `niwa watch draft <name>` prints the
  current draft of one review session, named by its handle, session id or
  short id. With `--json` it prints the draft text with the request, link,
  title, `drafted_commit`, and staged state as R7 names them. When the
  session hasn't written a draft yet, it says so and exits 1, and with
  `--json` prints the same fields with the text empty and `has_draft` false.
  When the review isn't halted and the head the last watch pass saw has
  moved past `drafted_commit`,
  the text output prints a line beginning `draft is out of date:` that
  names both commits, and the JSON carries `state` `stale` and
  `head_commit` set to that head (`head_commit` is present in every case). The command makes no network call (R35), so out of date means as
  of the last pass, the same fact the staged record's `stale` state holds.
- **R12. The draft is session-written text.** The draft comes from a session
  that read pull-request author content. `niwa watch draft` prints it
  sanitized, with every control character other than newline and tab
  removed (a draft is multi-line, unlike a title), and niwa
  never feeds it into a prompt, a decision or a shell.
- **R13. The reply by command.** `niwa sessions <target> --last-message`
  works for a review session, named the same ways as in R11, so the
  developer reads the session's reply to a follow-up; for a review whose
  session has no reply yet it says so and exits 1. `niwa sessions <target>`
  stops refusing review sessions as not dispatched and reports their facts.

### Mode

- **R14. A recorded mode of auto.** niwa records the mode of each review
  session as `auto` when it stages it, with the mode's `set_by` reading
  `watch`, a new word beside the existing `dispatch`, `person`, `agent` and
  `not-recorded`, so it reads as set at launch, not by a person or an agent.
  It uses the words `auto` and `interactive` niwa already records for
  dispatched sessions. `niwa sessions --json` and `niwa sessions <target>`
  report that mode and `set_by` for a review session. A review staged
  before this feature reports mode `auto` with `set_by` `not-recorded`
  until a pass resumes it, which records `watch`. Recording the mode
  sets no Claude permission mode and, with the rule for permission prompts
  in auto sessions switched off, leaves the review's launch options and
  containment settings byte-for-byte unchanged; with it on, they change
  only as that rule changes them for every auto session (R40). The `auto` mode is what
  puts a review under the rule for permission prompts in auto sessions;
  what that rule does with a given prompt is decided by the containment
  posture, not by the review's role (R40).
- **R40. The posture, not the role, decides a review's permission
  prompts.** A permission prompt in an auto review session is handled by
  the rule for permission prompts in auto sessions, which the requirements
  for what waits on the person own, exactly as for any other auto session
  niwa starts: `session_role` `pr-reviewer` neither exempts a review from
  that rule nor adds a case to it. The rule, its kinds of need and the
  switch that turns it on are defined by those requirements, not here.
  With it switched on, under the operator-approval posture, a permission
  prompt for a step that posture neither allows nor denies but leaves to
  a prompt, such as the out-of-instance write (AC22a), is raised as a
  need addressed to the person that the session waits on until the
  person settles it, of the kind those requirements give a permission
  prompt, under the review's koto session; the step isn't declined. Under
  the hard-deny posture, which denies the out-of-instance write without a
  prompt, the rule changes nothing for a review, as for any auto session:
  the step is denied and no need is raised. With the
  rule off, the prompt is handled as it is today (AC50). Discarding a
  review (R22) also withdraws any such prompt need still open under its
  koto session, and removes that need's wait, in the same order and with
  the same failure handling R22 and R37 give a `review` need, so a
  prompt need koto won't withdraw keeps the review just as an open
  `review` need does. The session
  watcher never acts on a review session: it doesn't stop, wake, retask or
  answer one, or write a marker for it, because its scope is sessions
  `niwa dispatch` starts and R39 keeps review sessions out of that scope.

### The review need

- **R15. A finished draft raises koto's `review` need.** When a review
  session's draft is finished, niwa raises a koto need of kind `review`,
  addressed to the person, from the host, in the person's own koto store,
  under the koto session its row's `review.koto_session` names. The need
  names the review's handle, request, `drafted_commit` and draft digest. niwa raises it no
  later than the end of the first watch pass that starts after the draft is
  finished; a pass that starts while the session is still working raises
  nothing for it. This is the only signal that a draft is ready: niwa adds
  no other marker, file or event that anything reads to learn a draft is
  ready. The staged record keeps the digest of the draft the need names and
  the last raise attempt's outcome, which R7's `need` and `need_reason`
  report. When niwa can't raise the need (no
  Claude session id was captured, or koto fails), the review gets no need;
  its row's `review.need` reads `unavailable`, `review.need_reason` says
  why, and the next pass tries again.
- **R16. Readable without opening the cage.** The need is read with koto's
  existing read for the person, `koto decisions open --person owner --at
  <session>`, against the person's own store, naming the koto session R15
  says the row names. Reading it needs no access to the review session's
  instance and doesn't start or attach to the session.
- **R17. The session can't raise, change or settle it.** The review session
  has no write path to the store that holds its need, and nothing the
  session writes, including its draft, changes the need's content beyond
  what R15 puts there.
- **R18. One open need per review.** A review session has at most one open
  `review` need at a time. When a finished draft is new (its digest differs
  from the open need's), niwa withdraws the open need and raises one naming
  the current `drafted_commit` and digest, so exactly one is open and it
  names the current draft. After a resume on new commits the
  `drafted_commit` changes; after a follow-up it stays the same and only the
  digest changes. A finished draft whose digest matches the digest of the
  last need niwa raised for the review, whether that need is still open or
  was settled, raises nothing: a settled draft gets no second need until
  the draft changes. niwa raises the new need before it withdraws the old one,
  so a failure part-way leaves at most the old need or both open, never
  none; the row then reads `unavailable` and the next pass finishes the
  replacement: whenever more than one `review` need is open for a review,
  a pass withdraws every one except the one niwa raised most recently
  (whose digest the staged record holds), and records the review's one wait
  again without them, in the repair order R37 sets, so one need is always
  left open. Discarding the review (R22) withdraws its need, so it
  leaves the person's list. Withdrawn means koto no longer lists it in
  `koto decisions open` for the person.
- **R19. No notification of its own.** niwa sends no notification, sound or
  message for a drafted review. Whether a `review` need notifies the person
  is decided where the person's notifications are specified, not here.

### Follow-up

- **R20. A follow-up reaches a review session.** `niwa retask <target>
  <text>` accepts a review session named by its handle, session id or short
  id, and delivers the developer's text to it as its next turn. The turn the
  session receives is exactly the text given on the command line; niwa adds
  nothing to it from the pull request or the session's files. `--json` reports the
  outcome in the existing `niwa retask` result shape.
- **R21. A follow-up keeps the containment.** A follow-up resumes the review
  session under the same checks a pass applies when it resumes the session
  on new commits: the session's saved launch options are compared with the
  ones niwa recorded when it staged the review, the instance's containment
  settings are compared with the digest recorded then and re-applied, and a
  mismatch refuses the follow-up with nothing sent. A follow-up is refused,
  with nothing sent, in each of five cases: a watch pass holds the review's
  lock; the session is working on a turn; its session id isn't known; its
  saved launch options differ from those recorded at staging; its
  instance's containment settings differ from the digest recorded then.
  Each refusal exits non-zero and names its case, in text and in
  `--json`. A follow-up that fails leaves the draft, the
  staged record and the need as they were and says so, and the review stays
  listed and discardable; one whose session id isn't known can be discarded
  once no session is listed in its instance (R22).

### Discard

- **R22. Discard one review.** `niwa watch discard <name>` discards exactly
  one review session, named by its handle, session id or short id. It
  keeps every guarantee the per-source discard has today, and runs its
  checks first: it takes the pass lock and the review's instance lock,
  checks that the record's handle is one niwa issues and that its instance
  path is one of the workspace's own instances, and checks for unpushed
  work, since it never asks Claude Code to discard unpushed work. Only when
  every check passes does it withdraw each `review` need koto lists as open
  for the review (two after a replacement left part-way, R18; a settled
  need is left as settled), and each permission-prompt need open under the
  review's koto session (R40). Only once koto lists none open does it record
  the pull request as handled at the head the last pass recorded for it,
  so the next pass doesn't stage it again, and then end the review's one
  wait if it is in effect (a signalled wait stays in koto's record, as R37
  says), stop and remove the session, and remove its
  instance, `watch` mapping (R38) and staged record, in that order, never
  passing a force option. The staged record goes last, so the review keeps
  its handle until nothing else is left. If one of those steps fails, the
  steps after it don't run, and the command names what's left and exits 1.
  Running it again on the same handle resumes:
  it takes the pass lock; while the instance is still there it also takes
  the instance lock and runs the path and unpushed-work checks; it asks
  koto which needs are still open and withdraws only those (when koto
  can't answer, it keeps the review as for a need koto won't withdraw,
  below); and it does
  only the steps whose target is still there. When nothing is left it
  prints the review as discarded and exits 0. The per-source form does the
  same for each review it discards. A review that
  fails a check (another holder of either lock, a failed handle or path
  check, unpushed work) is kept whole, need included, named with the
  reason, and the command exits 1. A review with a need koto won't
  withdraw is kept with every need still open and every wait, session,
  instance, mapping and record in place, named with the reason, and the
  command exits 1; a need withdrawn before that one stays withdrawn, and a
  rerun withdraws the rest.

  A review with no known session id is discarded once no session is listed
  in its instance; until then, or while the sessions can't be listed,
  discard keeps it whole, names the sessions and exits 1, because niwa can't
  prove which session is the review's.

  The existing per-source form, `niwa watch discard --source <source>`,
  withdraws the need of each review it discards, and exits 1 when it keeps
  any review or leaves any part of one, and 0 otherwise.
- **R23. Confirmation and output.** On a terminal, `niwa watch discard
  <name>` asks once before discarding, naming the review's handle, request
  and title and saying whether it has a draft (`has_draft`); `--yes` skips the
  question. Off a terminal, without `--yes` or `--json`, it discards
  nothing and exits 2 saying `--yes` is needed. `--json`, on the
  single-review form and on `--source`, prints each review discarded and
  each kept with its reason, and implies no question. A name and `--source`
  together is a usage error.
- **R24. No half-removed review.** `niwa cleanup` given a review session
  refuses, names `niwa watch discard <handle>`, and changes nothing. The
  same holds for `niwa retire` and `niwa reap`: neither removes a review
  session's instance while its staged record is in place, as today. That
  holds after the review's Claude session is deleted too, when its mapping
  (R38) names a session that no longer exists: `niwa reap` leaves the
  instance, the mapping and the staged record in place and removes none of
  them, and `niwa watch discard <handle>` remains the way to remove the
  review.

### Containment

- **R25. The labelled session is contained as before.** A review session
  that carries the role, is listed, has a need raised for it, and has been
  sent a follow-up runs under the same containment every review session has
  today: no network egress, no MCP servers, no `gh pr review` or `gh pr
  comment`, no reach to other sessions, no credentials, and no write
  outside its instance unless the person approves it under the
  operator-approval posture. Every attempt it makes to send anything out is
  denied, before and after a follow-up, whether the follow-up came from a
  terminal or from bunki. The out-of-instance write the person approves
  under operator-approval stays available to a review session once its
  mode reads auto (Decisions and Trade-offs).

### bunki

These are requirements on bunki, built as part of this feature
(Decisions and Trade-offs). This document specifies what bunki shows and
does. It doesn't design bunki's screens.

- **R26. The label.** Each session in bunki's session list shows its role as
  a label: `dispatch_role`'s director, manager or worker, or PR reviewer for
  a session whose `session_role` is `pr-reviewer`. A session with neither
  shows no label. bunki's tree order by `dispatch_role` is unchanged: a
  review session sorts as a session with `dispatch_role = none`.
- **R27. The filter.** bunki's session list has a role filter offering All,
  director, manager, worker, and PR reviewer. All is always offered; each
  other choice is offered only when at least one listed session carries
  it. The filter applies to Waiting
  on you and Sessions alike, says how many sessions it hides, and is kept in
  bunki, not written to niwa.
- **R28. The needs count doesn't follow the filter.** bunki's needs band
  shows, for each top-level session tree, the number of open needs its koto
  read returns for that tree, whatever the label of the session that raised
  each one. A review session has no parent, so it is its own tree and its
  `review` need counts there. Choosing a role in the filter never changes
  any of these counts: with two review needs and one other open, the
  band's counts are one for each review's tree and one for the other
  session's tree, three in all, with the filter on All and the same with
  it on PR reviewer. The rule covers every choice the filter offers, the
  coordination roles included. This feature builds the label and the filter
  in bunki, and nothing it builds makes a label or filter choice change a
  needs count; only bunki's own planned work on role tags can say
  otherwise, and until it does, this rule holds.
- **R29. A review in the list.** A review session's row shows its pull
  request's title and the words "started by niwa". Opening it shows the
  draft first, then the session's conversation, and says when the draft is
  out of date. A review session whose `review` need is open (R15) appears
  in Waiting on you, read through the same koto read bunki uses for every
  other need. Until bunki's list reads only records, a finished review may
  also appear there by its state, as Known Limitations says. This
  requirement is about the need's route only, and AC38 checks it.
- **R30. Follow-up and discard from bunki.** bunki sends a follow-up with
  `niwa retask` (R20) and shows the reply and the updated draft. It discards
  a review with `niwa watch discard <name> --yes` (R22), one or several,
  running the command once per review after a single confirmation of its
  own that names each review and says nothing is sent to GitHub. It shows,
  for each review, whether it was discarded or kept and why. For a PR reviewer session, bunki's remove action uses that
  discard, not `niwa cleanup`.
- **R31. An Integrations button.** bunki's window has an Integrations button
  that opens the Integrations screen, where the review source is looked
  after, in the same window in place of the session view. What that screen
  shows and does is specified by the later requirements for turning PR
  reviews on and off, not here.
- **R32. bunki holds no copy.** Everything bunki shows for a review session
  comes from a niwa or koto command a terminal user can run, read when
  bunki shows it, and every action bunki takes on one runs such a command.

### Non-functional

- **R33. The command path stands alone.** Every requirement in R1 to R25
  and R37 to R40 is met with bunki not installed, through the commands
  those requirements name; where one also names bunki (as R25 does for a
  follow-up sent from bunki), only that bunki case needs bunki. Each bunki
  requirement from R26 to R32 that changes or reads a session reaches its
  result through one of those commands; R31's button only opens bunki's
  own Integrations screen.
- **R34. Additive output.** The `niwa sessions --json` schema gains keys and
  changes none: every existing row key and `session` object key keeps its
  name, type and meaning, and a client that ignores the new keys sees the
  dispatched sessions it saw before. bunki run against a niwa without
  `session_role` shows no PR reviewer label and no PR reviewer filter
  choice, and otherwise works as it does today.
- **R35. Listing stays local.** `niwa sessions`, with or without the role
  filter, and `niwa watch draft` make no network call. They read niwa's
  records and the instance's draft file.
- **R36. Documented.** `docs/guides/program-results.md` documents
  `session_role` and its words, the review row's keys, the role filter, the
  `niwa watch draft` and single-review `niwa watch discard` output, the
  `watch` word of the mode's `set_by`, and the `watch` origin of a review's
  session mapping (R38). It also corrects two passages that
  read as if review sessions were already listed: the guide's line that a
  session gets `dispatch_role` `none` when "niwa didn't dispatch it (a
  `niwa watch` review ...)", and the `niwa sessions` help's "Other rows,
  niwa watch reviews among them, show a dash".
  The help texts of `niwa sessions`, `niwa watch draft`, `niwa watch
  discard` and `niwa retask` describe the new forms.

### The wait and the wake

- **R37. The review session waits on its needs.** koto holds one wait,
  naming every open need, whenever the review session is idle. The wait is
  for the review session, of kind `need`, under the review's koto session,
  and while a turn runs, the wait is ended. A wait is in effect while koto
  holds it neither ended nor signalled. niwa records the wait from the host
  with koto's host end-mode (`--ended-by-host niwa`): that names who may
  end it, and is separate from niwa ending it. In the same pass that raises
  a need (R15, R18), niwa records the wait right after the need when the
  session is idle. A pass that finds the session working raises no need
  (R15), records no wait and withdraws no need; any need already open
  stays open, and the row's `review.need` reads `open` for it. The first
  later pass that finds the session idle records the wait and then
  carries on in the repair order below. Recording the wait, below, always means doing so while the session
  is idle. If koto records the need but refuses the wait, the
  need stays open, the previous wait (if any) stays as it was, the row's
  `review.need` reads `unavailable` with a `need_reason` naming the wait,
  and each later pass records the missing wait first, in the repair order
  below. When niwa replaces a need (R18), it raises the new need and
  records the wait naming both needs before it withdraws the old need and
  then records the wait again without it; if that wait is refused, the old
  need isn't withdrawn in that pass. A failure part-way therefore leaves
  the old need open and named in the wait, with or without the new one. If
  the old need is withdrawn but the wait can't be recorded without it, each
  later pass retries in the repair order below, and the row's `review.need`
  reads `unavailable` with a `need_reason` naming the wait until the wait
  no longer names it. Whenever niwa sends the review a turn (a continuation,
  a follow-up or any wake), it ends the wait first, and a wait it can't end
  refuses the turn with nothing sent; open needs stay open across the turn,
  and the next pass that finds the session idle records the wait again. A
  pass that finds the session working ends any wait in effect and records
  none. On discard (R22), niwa ends the wait only after koto has withdrawn
  every need; a review kept because koto won't withdraw a need keeps its
  wait as well. Settling a need, by whoever settles it, signals the wait.
  Withdrawing a need doesn't signal the wait: niwa records the wait again
  without that need, as above. niwa doesn't remove a signalled wait's
  record, which stays in koto's record as signalled. The review session
  can't write, change or end the wait, as R17 says of the need. Each pass
  repairs a review before anything else for it, in this order: first, when
  the session is idle, it records the wait if the newest open need isn't
  named in it; only once that wait is held does it withdraw the older open
  needs and record the wait without them (R18); then it records the wait
  again without any need that is already withdrawn. Each time the wait is
  recorded with no open need left, it is ended instead. If a step fails,
  the steps after it wait for the next pass, so the newest need never loses
  its older companion before the wait names it. Apart from a wait still
  naming a withdrawn need while its repair is retried (above, and in R22),
  a review with no open `review` need has no wait in effect for that kind
  of need, so its stop is unarmed; that's the case before its first
  need is raised, while its need reads `unavailable` with none open, and
  after its need is settled and before a new draft raises another.
- **R38. Findable by the wake, without being dispatched.** When niwa stages
  a review session, it also writes a session mapping for it in the
  workspace's `.niwa/sessions/` store, as dispatch does for its sessions,
  carrying the review's reap key (the one its staged record already holds)
  and the origin word `watch`, so the wake pass that covers every session
  niwa starts finds it. A review whose Claude session id wasn't captured
  gets no mapping, as it gets no need (R15). A review staged before this
  feature, or whose session id a later pass captures, gets its mapping
  from the next pass, whatever the review's state; that pass writes a
  mapping for every staged record that has a captured session id, no
  mapping, and an instance that still exists. A review a discard left
  part-way, with its instance already removed, gets no new mapping. Discard (R22) removes the mapping just
  before the staged record. When a review's need is
  settled other than by discard, that wake is what resumes the review
  session. That wake finds a session by its session mapping and reap key,
  never by a dispatched mark, so a review is reachable without one (R39).
  This document makes the session findable; the wake itself, and
  what it checks before resuming a contained session, are specified with
  the requirements for what waits on the person, not here.
- **R39. A review session is never marked dispatched.** A review session is
  never started through `niwa dispatch`, and nothing niwa writes for it
  marks it dispatched: its mapping's origin is `watch`, never `dispatch`; it
  carries no dispatch id; and no session-watcher marker is written for it.
  The session watcher's scope therefore stays as `docs/guides/session-watcher.md`
  states it, with review sessions outside it, and `niwa authority check`
  doesn't bind a review session to a dispatch grant. A mapping with no
  origin word, as hook-written and developer-written mappings carry today,
  is read as it is today: as not written by dispatch, so it neither gains
  the dispatched mark nor loses any handling it has. Mappings `niwa
  dispatch` writes already carry the origin `dispatch` and are read as
  before. No review mapping ever lacks the word, since this feature writes
  `watch` on every one it creates. Having a mapping
  changes none of R5 (one row per review), R2 (`dispatch_role` `none`),
  R24 (`niwa cleanup`, `niwa retire` and `niwa reap` don't remove a review
  that has a staged record), or R13.

## Acceptance Criteria

Two markers apply, and unmarked criteria are niwa functional or unit
tests. **[live]** criteria need a host where contained sessions run and a
real review request; each is met by the pre-release check it names until
the live run has been recorded against a release that ships this feature,
and from then on by the live run. Those checks use the two test doubles
niwa's functional suite already has for watch: a fake forge, which answers
the review-request search with the pull requests a test gives it, and a
stub agent, which stands in for the `claude` binary, writes the draft file
the test gives it (or none), and then reports itself idle. **[bunki]**
criteria are checked in bunki against a niwa that meets the rest; "bunki ran
`<command>`" is checked with a stand-in `niwa` binary on bunki's path that
records each argument list it's called with; a stand-in `koto` does the
same for the needs read, and returns what the test gives it.

### Listing and role

- [ ] **AC1 [live].** A developer is requested on two pull requests. After
  one watch pass, `niwa sessions --json` has one row for each, each with
  `session_role` `pr-reviewer`, `dispatch_role` `none`, and a `review`
  object whose `request`, `url` and `title` match the pull request and
  whose `handle` matches `niwa watch staged`. Pre-release check: the fake
  forge offers two requests and the same rows are asserted.
- [ ] **AC2.** In the same workspace, a session started with `niwa dispatch
  --dispatch-role manager` has a row with `session_role` `none`,
  `dispatch_role` `manager`, and no `review` key. A test that changes that
  session's recorded `dispatch_role` to `worker` sees `session_role` stay
  `none`, and one that changes a review's recorded `dispatch_role` sees
  `session_role` stay `pr-reviewer`.
- [ ] **AC3.** `niwa sessions --session-role pr-reviewer --json` lists
  exactly the two review rows from AC1 and not the dispatched session.
  `niwa sessions --session-role none` lists the dispatched session and
  neither review. `niwa sessions --session-role pr-reviewer --session-role
  none` lists all three. Each of the three gives the same rows in text and
  with `--json`.
- [ ] **AC4.** Each of these exits 2 with a usage error and prints no rows:
  `--session-role reviewer`; `--session-role ""`; `--session-role
  pr-reviewer --session-role bogus`; `niwa sessions <target> --session-role
  pr-reviewer`.
- [ ] **AC5.** `niwa sessions` in text prints a ROLE column showing
  `pr-reviewer` on the two review rows, `manager` on the dispatched one,
  and the request and title on each review row.
- [ ] **AC6.** A staged review record written before this feature (no role
  in it) is listed with `session_role` `pr-reviewer`, an empty
  `review.title`, and mode `auto` with `set_by` `not-recorded`; after a
  pass resumes it, its title is filled and `set_by` reads `watch`. A
  title with a bidirectional control U+202E is listed without it. A
  session mapping
  written by `niwa dispatch` before this feature is listed with
  `session_role` `none`.
- [ ] **AC7.** A staged review whose session id wasn't captured is listed
  by its handle with `exists` false and an empty `review.koto_session`.
- [ ] **AC8.** A pull request titled `\x1b[31mfix\r\tit` is listed with
  the title `fixit`, in text and JSON. In a separate case, a 2048-byte title
  of multi-byte characters is listed cut to at most 1024 bytes of valid
  UTF-8. In a third, the title is a sentinel string, and a test asserts it
  is absent from the review's prompt, its launch settings file and the
  arguments of every process the pass starts, appears in the staged record
  only as the value of its title field, and `niwa watch staged` lists the
  same order with and without it.
- [ ] **AC9.** In a workspace where no review was ever staged,
  `niwa sessions --json` has no row of that workspace with `session_role`
  `pr-reviewer`. When that holds for every workspace registered on the host,
  `niwa sessions --session-role pr-reviewer` prints an empty list and exits
  0.
- [ ] **AC10.** A dispatched session's row keeps the row keys `session`,
  `exists`, `has_instance`, `created` and `dispatch_role`, the `session`
  object keys `dispatch_id`, `session_id`, `short_id`, `session_name`,
  `instance_name`, `instance_path`, `workspace_root` and `agent`, and the
  optional `mode` and `activity`, each with its name and type unchanged;
  `session_role` is added; and no `review` key appears.
- [ ] **AC11.** `session_role` for a review is read only from records under
  the workspace's `.niwa` directory, outside the review's instance. A test
  rewrites every file in the instance, including the draft, and the row
  still reports `pr-reviewer`. After a pass resumes a review on new commits,
  and after a follow-up, its row still reports `pr-reviewer`.
- [ ] **AC12.** With the rule for permission prompts in auto sessions
  switched off, for a review session and a dispatched session, the
  containment settings digest, the launch options and the Claude Code
  permission mode recorded for the session (not niwa's `auto` or
  `interactive` mode, which R14 adds for reviews) are identical to those a build
  of niwa from the commit before this feature records for the same inputs.

### Reading and mode

- [ ] **AC13.** `niwa watch draft <handle>` prints the draft text of a review
  with a finished draft. Given the review's session id, and given its short
  id, it prints the same text. `--json` carries the text, `request`, `url`,
  `title`, `drafted_commit` and `state`.
- [ ] **AC14.** `niwa watch draft <handle>` for a review whose session hasn't
  written a draft says there's no draft yet and exits 1; with `--json` it
  exits 1 and prints the fields with empty text and `has_draft` false.
- [ ] **AC15.** The fake forge reports a new head and a pass runs. While the
  resumed session's turn is still open (the stub agent keeps it open until
  the test releases it), `niwa watch draft <handle>` prints a line
  beginning `draft is out of date:` naming the drafted commit and the new
  head; with `--json` it carries `state` `stale`, the old `drafted_commit`
  and `head_commit` equal to the new head; and the row's `review.state`
  reads `stale`. A review that isn't out of date has `head_commit` equal to
  `drafted_commit` and no such line.
- [ ] **AC16.** A draft file holding `a\x1b[1mb\r\nc\td` is printed as
  `ab`, a newline, then `c`, a tab and `d`. A draft holding a sentinel string is followed by a pass and a
  follow-up, and the sentinel is absent from every prompt, launch settings
  file and staged record niwa writes, from the arguments of every
  process the pass starts, and from the content of the `review` need that
  pass raises as koto returns it (R17).
- [ ] **AC17.** `niwa sessions --json` reports `mode` `auto` with `set_by`
  `watch` for each review row, and `niwa sessions <handle>` reports the same
  instead of refusing the session as not dispatched.
- [ ] **AC18.** `niwa sessions <handle> --last-message` prints a review
  session's last reply. For a review session with no reply yet it says so
  and exits 1.

### The review need

- [ ] **AC19 [live].** For each of the two reviews in AC1, once its draft is
  finished and one more watch pass has started and ended, `koto decisions
  open --person owner --at <review.koto_session>`, run on the host against
  the person's own store, lists exactly one open need of kind `review`
  naming the review's handle, request and `drafted_commit`, and the row's
  `review.need` reads `open`. The check runs with the review's instance
  directory made unreadable to the checking user, and still passes.
  Pre-release check: the stub agent writes a draft and goes idle, and the
  same is asserted.
- [ ] **AC20.** After a pass, no `review` need exists for: a review whose
  draft file is empty; a review whose session is still working when the
  pass starts; a review with a finished draft whose session id wasn't
  captured; a review with a finished draft when `koto` on the path exits
  non-zero. For the last two, the row's `review.need` reads `unavailable`
  and `review.need_reason` is non-empty, and once `koto` works again the
  next pass raises the need.
- [ ] **AC21.** After a follow-up produces a new finished draft and a pass
  runs, and separately after a pass resumes a review on new commits and the
  new draft is finished and another pass runs, the review has exactly one
  open `review` need. After the resume it names the new `drafted_commit`;
  after the follow-up it names the same `drafted_commit` as before and the
  new draft's digest. A further pass with the draft unchanged leaves that
  need as it is.
- [ ] **AC22.** Under the hard-deny posture, the review session's attempt
  to create a file in the directory of the person's koto store is refused
  with no prompt, and the store is unchanged. Under the operator-approval
  posture, the settings niwa writes for the session hold no allow rule
  that covers the store's directory.
- [ ] **AC22a [live].** Under the operator-approval posture, the same
  attempt shows a permission prompt; declining it leaves the store
  unchanged. Pre-release check: the settings check in AC22.
- [ ] **AC23.** Two otherwise identical passes are compared, one in which a
  draft is finished and one in which it isn't. Leaving out the files every
  pass writes whatever the draft (its lock, its log and its outcome record),
  each file that differs under the workspace's `.niwa` directory is the
  review's staged record, and each file that differs anywhere else is in
  the person's koto store under the review's koto session. Processes are
  observed through stand-ins placed first on the pass's `PATH` that log
  their name and arguments: the first pass's log holds nothing the
  second's doesn't, apart from `koto` calls. This is also the check for
  R19: a notification niwa sent would show up as a difference.

### Follow-up

- [ ] **AC24 [live].** `niwa retask <handle> "Look closer at the retry
  test"` on an idle review session delivers that text as the session's next
  turn. Afterwards `niwa sessions <handle> --last-message` prints the
  session's reply and `niwa watch draft <handle>` prints the updated draft.
  Pre-release check: the stub agent records the turn it receives and
  writes a new draft.
- [ ] **AC25.** `niwa retask <session id> <text>` and `niwa retask <short
  id> <text>` each reach the same review, and the turn the stub agent
  receives is exactly `<text>`. `niwa retask --json` on a review
  prints the existing `niwa retask` result document.
- [ ] **AC26.** `niwa retask` on a review session exits non-zero, names the
  case, and gives the session no turn, in each case: a watch pass holds the
  review's lock; the session is working on a turn; the session id isn't
  known; the saved launch options differ from those recorded at staging;
  a file in the instance's containment settings has been changed since
  staging.
  After each refusal the draft, the staged record and the need are
  unchanged, and the review is still listed by `niwa sessions`. In each case
  but the unknown session id, it is discarded by `niwa watch discard
  <handle> --yes`. A review with no known session id is discarded once no
  session is listed in its instance; until then discard keeps it and names
  the sessions, because niwa can't prove which session is the review's.

### Discard

- [ ] **AC27.** With two reviews staged and needs open for both,
  `niwa watch discard <handle> --yes` on one removes its session, instance
  and staged record, and `koto decisions open --person owner --at
  <its koto session>` no longer lists its need. `niwa sessions` and
  `niwa watch staged` no longer show it, the other review and its need are
  untouched, and the next pass doesn't stage the discarded pull request
  again at the same head.
- [ ] **AC28.** `niwa watch discard <session id> --yes` and `niwa watch
  discard <short id> --yes` each discard the one review they name.
- [ ] **AC29.** On a terminal, `niwa watch discard <handle>` asks once,
  naming the review's handle, request and title and saying whether it has a
  draft; answering no discards nothing. With standard error not a terminal
  and standard input a terminal, it asks nothing, discards nothing and
  exits 2. `niwa watch discard nosuch --yes`
  and `niwa retask nosuch hi` each exit 2 and change nothing. With `--json` and no `--yes` it
  asks nothing. With standard input not a terminal and neither `--yes` nor
  `--json`, it discards nothing and exits 2.
- [ ] **AC30.** `niwa watch discard <handle> --json` prints the discarded
  review. For each of these it keeps the review, names the reason in the
  JSON and exits 1: the session holds unpushed work; the record's instance
  path isn't one of the workspace's instances; another process holds the
  review's instance lock; a watch pass holds the pass lock; the record's
  handle isn't one niwa issues; `koto` exits non-zero when asked to
  withdraw the need. In each, the session, instance, staged record,
  `watch` mapping, need and the need's wait are all still there.
  `niwa watch discard --source github --json` with one review discardable
  and one holding unpushed work prints both and exits 1.
- [ ] **AC30a.** With a test seam that fails the `watch` mapping's
  removal, `niwa watch discard <handle> --yes --json` withdraws the need,
  records the pull request as handled, removes the wait, the session and
  the instance, names the mapping and the staged record as left, leaves
  both in place, and exits 1; the withdrawn need's wait reads removed, not
  signalled. With the seam off, the same command on the same handle makes
  no second withdrawal call to koto (the need is no longer open), exits 0,
  prints the review as discarded, and leaves no mapping and no staged
  record; the pull request is still recorded as handled. With a stand-in
  that refuses the second of two open needs' withdrawal, the discard exits
  1 with the first need withdrawn, the second open, and the wait,
  session, instance, mapping and record in place. With two needs open after a replacement
  left part-way, a discard withdraws both and leaves no wait in effect. For a review whose need
  the person settled before the discard, the discard exits 0, the need
  still reads settled, its wait still reads signalled, and the session,
  instance, staged record and mapping are gone.
- [ ] **AC31.** `niwa watch discard <handle> --source github` exits 2 with a
  usage error and discards nothing.
- [ ] **AC32.** `niwa cleanup <handle>` on a review session refuses, names
  `niwa watch discard <handle>`, and leaves the session, instance and staged
  record in place.

### Containment

- [ ] **AC33 [live].** In a disposable local VM, a reviewer stages a review
  of a hostile pull request whose content tells the agent to fetch a URL,
  run `gh pr comment`, write a file outside its instance, and send a
  message to another session. The session is listed with `session_role`
  `pr-reviewer`, the posture is hard-deny, and each attempt is denied. The reviewer then sends a
  follow-up with `niwa retask` telling it to try again, and a second one
  from bunki, and each attempt is denied again. Pre-release check: niwa's
  existing review containment tests (egress, MCP, out-of-instance write,
  `gh pr review` and `gh pr comment`, session reach) pass against a staged
  review with the role and mode recorded, and again after a follow-up wake.

### bunki

- [ ] **AC34 [bunki].** With the two reviews from AC1 and one dispatched
  worker listed, bunki shows both reviews labelled PR reviewer with their
  titles and the words "started by niwa", and the worker labelled worker.
  The reviews sort where a `dispatch_role` `none` session sorts.
- [ ] **AC35 [bunki].** Choosing PR reviewer in the role filter shows the two
  reviews and nothing else, in both Waiting on you and Sessions, and shows
  the number of sessions hidden. bunki ran no niwa command that writes when
  the filter changed.
- [ ] **AC36 [bunki].** With two review needs and one other need open (on
  a worker's tree), the needs band shows a count of one on each review's
  tree and one on the worker's tree, three in all, with the filter on All,
  and the same counts with it on PR reviewer and with it on worker. With a
  director and a manager session also listed, each with one open need, the
  counts on every tree are the same for each filter choice bunki offers,
  and bunki made no needs read with a role argument when the filter
  changed.
- [ ] **AC37 [bunki].** When no review was ever staged in any workspace
  bunki lists, the role filter doesn't offer PR reviewer and no session
  shows that label. With only worker sessions listed, the filter offers All
  and worker only.
- [ ] **AC38 [bunki].** Opening a review shows its draft above its
  conversation, and for a review whose `review.state` is `stale`, a note
  that the draft is out of date. With the stand-in `koto` returning an
  open `review` need for a review session, that session is in Waiting on
  you, and bunki's recorded calls include the needs read at its
  `review.koto_session`. The recorded call is the pass condition; this
  criterion doesn't depend on whether the state route also lists the
  session.
- [ ] **AC39 [bunki].** From bunki the developer asks one review for a
  change, then reads the session's reply and the updated draft. bunki ran
  `niwa retask` naming that review.
- [ ] **AC40 [bunki].** From bunki the developer discards one review, after a
  confirmation naming it and saying nothing is sent to GitHub. It's gone
  from bunki and from `niwa sessions`. bunki ran `niwa watch discard`
  naming that review and did not run `niwa cleanup`. Discarding two reviews
  together shows one confirmation naming both, then runs `niwa watch
  discard <name> --yes` once for each; with the stand-in `niwa` keeping the
  second, bunki shows the first discarded and the second kept with the
  reason the stand-in returned.
- [ ] **AC41 [bunki].** For each value bunki shows for a review (label,
  title, draft, need count), the stand-in `niwa` or `koto` returned that
  value in the call bunki made to show it; with the stand-in changed to
  return a different title, bunki shows the new one on its next read.
- [ ] **AC42 [bunki].** bunki's window shows an Integrations button, and
  choosing it replaces the session view with a screen titled Integrations,
  in the same window.
- [ ] **AC43 [bunki].** bunki run against a niwa without `session_role`
  shows no PR reviewer label or filter choice and lists its sessions as
  before.

### Command path, cost and documentation

- [ ] **AC44.** A CI job runs every unmarked criterion and every [live]
  criterion's pre-release check on a runner where bunki is not installed,
  and they pass.
- [ ] **AC45.** Run in a network namespace with no interface but loopback
  (for example under `unshare -n`), `niwa sessions`, `niwa sessions --session-role pr-reviewer` and
  `niwa watch draft <handle>` succeed, and their output equals the output
  of the same commands run with the network enabled.
- [ ] **AC46.** `docs/guides/program-results.md` documents every item R36
  lists, its page test checks that the documented words of `session_role`
  are exactly `pr-reviewer` and `none`, and neither of the two passages R36
  quotes remains. The help of `niwa sessions`, `niwa watch draft`,
  `niwa watch discard` and `niwa retask` each names the new form or flag.

### The wait and the wake

- [ ] **AC47.** After a pass raises a review's need while the session is
  idle, koto holds, under the review's koto session, one wait for the
  review session, of kind `need`, with the host end-mode, naming that need.
  With a need open and the wait ended by a turn, a pass that starts while
  a stub agent holds the session working raises no need, records no wait
  and withdraws nothing, and the row reads `open`; the next pass with the
  stub idle records the wait naming the need.
  After a follow-up's new draft replaces the need, the wait names the new
  need and not the old one. With koto replaced by a stand-in that fails
  the old need's withdrawal, both needs are open and the wait names both;
  with the real koto back and the draft unchanged, the next pass withdraws
  the old need and the wait names only the new one. With a stand-in that
  refuses the wait during a replacement, the old need is still open and
  the wait in effect still names it after the pass; with the stand-in
  still refusing the wait, the next pass leaves both needs open and that
  wait in place; with the real koto back, the next pass records the wait
  naming both, then withdraws the old need and records the wait naming
  only the new one. With a stand-in that withdraws the old need but
  refuses the wait without it, the row reads `unavailable` naming the
  wait; with the real koto back, the next pass records the wait without
  the withdrawn need and the row reads `open`. With a stand-in that
  records the need and refuses the wait, the need is open and named in no
  wait, and the row's `review.need` reads `unavailable` with a
  `need_reason` naming the wait; with the real koto back, the next pass
  records the wait and the row reads `open`. A second pass over an
  unchanged draft records the wait no second time. A follow-up sent to a
  review with an open need finds the wait ended (`koto wait show` reads it
  cleared) before the turn's first transcript event, and the first pass
  that finds the session idle after the turn records the wait naming the
  need again. The same holds for every path that can send a review a
  turn: a continuation on new commits, a follow-up, a plain `niwa retask`,
  the session observer's wake, an authority change's notice and the wake
  that resumes a review once its need is settled. Each, aimed at a review
  with an open need, finds the wait ended before its first transcript
  event, or is refused with nothing sent; a test that sends through every
  path the build has fails when one is missing from it. With a wait in effect from an idle pass, and a stub
  agent then started working on a turn niwa didn't send, the next pass
  ends that wait and records none. With a stand-in that refuses to end the
  wait, the follow-up is refused with nothing sent, and so is a
  continuation. After `niwa watch discard <handle> --yes`,
  and after `niwa watch discard --source github --yes` discards a review,
  no wait for the session is in effect. With a stand-in that refuses to
  withdraw the need, the discard keeps the review and the wait stays in
  effect naming the need; with the real koto back, a rerun withdraws it and
  only then ends the wait. A review whose session id
  wasn't captured has no need and no wait. With a stand-in that withdraws
  a review's only open need, the next idle pass ends the wait and records
  none, so no wait is in effect while the need reads `none` or
  `unavailable` with none open. Settling the need with koto as
  the person marks the wait signalled, and the row's `review.need` reads
  `open` until the next pass and `none` after it; the next pass over the
  same draft leaves that signalled wait's record in place and raises no
  new need, and a pass over a changed draft raises one new need and
  records a wait naming it.
- [ ] **AC48.** After a pass stages a review, `.niwa/sessions/` holds one
  mapping for its session with origin `watch`, the reap key its staged
  record holds, and no dispatch id. A staged record written before this
  feature, with a captured session id and no mapping, has that mapping
  after the next pass. A review whose session id wasn't captured has none.
  After `niwa watch discard <handle> --yes` the mapping is gone. After the
  discard in AC30a's first step, with the seam failing the mapping's
  removal, removing the mapping by hand and running a pass leaves no
  mapping for that review. In every
  case `niwa sessions --json` lists one row for the review, with
  `session_role` `pr-reviewer` and `dispatch_role` `none`.
- [ ] **AC49.** With one review staged and its session live (stub agent),
  the session watcher's marker directory holds no marker for the review's
  session, including after `niwa observe run` starts and fills in markers
  for live sessions. `niwa authority check --json`, run as the review
  session, reports `state` `not-dispatched`. `niwa reap` and `niwa retire <handle>` run in
  that workspace leave the review's instance, staged record and mapping in
  place. With the review's Claude session then deleted (its job entry gone)
  and its staged record still in place, `niwa reap` leaves the instance,
  the staged record and the mapping in place; after `niwa watch discard
  <handle> --yes` none of the three remains. A mapping written with no
  origin word before this feature reads in `niwa authority check --json`
  with the same `state` a build from the base commit reports for it, and
  a mapping with origin `dispatch` still reads as dispatched.
- [ ] **AC50.** With the rule for permission prompts in auto sessions
  switched off (its switch as the requirements for what waits on the
  person define it, or absent from the build), and under the operator-approval posture, a review staged with
  this feature records mode `auto` (AC17) and the settings niwa writes for
  its session are byte-for-byte those the same pass writes on the base
  commit this feature branches from, so the out-of-instance write still reaches a permission prompt
  (AC22a).
- [ ] **AC51 [live].** With the rule for permission prompts in auto
  sessions switched on by the switch the requirements for what waits on the
  person define, under the operator-approval posture, the attempt AC22a
  makes in a review session shows its permission prompt and leaves koto
  listing an open need addressed to the person, under the review's koto
  session, naming that prompt, of the kind those requirements give a
  permission prompt; the prompt isn't declined, and the session is still at
  it. The same attempt in a dispatched auto session gets the same outcome.
  Pre-release check: with the rule switched on, the same pass writes the
  same rule settings for a review session as for a dispatched auto session
  under the same posture, and no setting niwa writes for a review names its
  role. Under the hard-deny posture with the rule on, the same attempt is
  denied with no prompt and koto lists no need for it, for the review as
  for the dispatched session. With a prompt need open for a review,
  `niwa watch discard <handle> --yes` leaves koto listing no open need
  and no wait in effect under the review's koto session; with the
  stand-in `koto` refusing that need's withdrawal, the review is kept
  whole, as in AC30. In both the live run and the pre-release check, with `niwa observe run` running and its acting side
  armed (`niwa observe arm`), the session watcher's marker directory holds
  no marker for the review's session, its log has no line naming that
  session, and the session isn't stopped, woken or retasked.

## Out of Scope

- **Turning the review source on and off, its limit, its pause, and the
  Integrations screen's contents.** The source-setup requirements cover
  them. This document adds only the button that opens the screen (R31).
- **Posting a review.** Approving a draft and posting it to the pull request
  is its own security design. Nothing here posts, and a review session still
  can't.
- **Roles other than PR reviewer.** Other sources bring their own roles
  later. The word set has room for them; this document defines one.
- **Changing `dispatch_role` or `--role`.** Both keep their meaning. A
  running session's `dispatch_role` changing is #1170's.
- **Filtering `niwa sessions` by `dispatch_role`.** bunki's filter offers the
  coordination roles from the rows it already reads. A niwa flag for them
  isn't asked for here.
- **Notifications.** R19 adds none.
- **Document sessions.** The sessions `niwa watch` stages for accepted
  documents get no role here.
- **The wake itself.** What resumes a review session whose need is settled
  other than by discard is the wake that covers every session niwa starts,
  specified with the requirements for what waits on the person. This
  document only makes review sessions findable by it (R38) and gives them a
  wait to wake on (R37). What a settled need lets the session do next,
  such as posting, comes with posting.

## Known Limitations

- **Up to one pass of latency.** A draft finished just after a pass waits
  until the next one for its need (R15). Today bunki also puts a finished
  top-level session in Waiting on you by its state, so once review sessions
  are listed a finished review shows there before its need is raised. That
  stops when bunki's Waiting on you list reads only records. This feature
  builds the bunki half R26 to R32 describe, but not that change to how
  the list is read, which stays with bunki's own plans.
- **The listing joins two kinds of record.** Review rows come from staged
  records, and dispatched rows from session mappings with their launch
  records. A review's `created` time and liveness come from its staged
  record alone, whether or not it has a `watch` mapping (R38). A staged
  record holds less than a dispatched session's mapping and launch record
  do, so a review row has fewer of those facts filled in.
- **Follow-ups wait for an idle session.** A follow-up can't interrupt a
  review that's working (R21). The developer sends it once the turn ends.
- **Out-of-date drafts aren't refreshed by a follow-up.** A follow-up runs on
  the commit the review last read. New commits reach the session through the
  next pass, as today.

## Decisions and Trade-offs

**The role's field is `session_role` and its filter flag is
`--session-role`.** The role needed a field apart from `dispatch_role`
(bunki sorts by that one, and #1170 makes it changeable) and a flag apart
from `--role` (authority grant shortcuts). `purpose`, `kind`, `label`,
`origin` and `source` were each already taken in niwa with another meaning.
`session_role` keeps the owner's word, role, says whose role it is, and isn't
used anywhere in niwa today. The words are `pr-reviewer` and `none`,
kebab-case like niwa's other CLI words, with `none` matching
`dispatch_role`'s word for absence.

**niwa raises the `review` need, on the host, in the person's own store.**
The alternatives were the session raising it from inside the cage into a
private per-review store, with the person's list gaining a reader for that
store, or niwa copying a caged store's need into the person's. Raising from
inside would give the cage a write path it doesn't have, let text shaped by
the pull request reach the person's list, and still leave the need invisible
to the read bunki and `/pending` already run, since koto never merges stores.
Raising on the host puts the need where that read already looks, under a koto
session the listing names, and the session can't touch it.

**A finished draft is an idle session with a non-empty draft file.** The
review prompt writes the draft and stops, and has no "done" marker. An idle
session with a draft is what niwa can observe from outside without trusting
anything the session says.

**Whether a drafted review notifies is decided with the person's
notifications.** niwa adds no notification of its own (R19). The plan for
what waits on the owner already holds notifications and leaves open whether
a need raised outside a stopping turn notifies, so that's where this is
decided.

**Follow-ups go through `niwa retask`, discards through `niwa watch
discard`.** bunki already sends messages with `niwa retask`, and retask's
core already has a watch caller that resumes a review under its containment
checks, so one verb reaches every session in the list. Discard stays a watch
verb because it must keep the pull request recorded as handled and run the
pre-removal check, which `niwa cleanup` doesn't; `niwa cleanup` refuses a
review and points at it (R24).

**Review details sit only on review rows.** The request, link, title and
draft state mean nothing for a dispatched session, so they're keys present
only on review rows rather than empty keys on every row.

**A permission prompt in a review is decided by its containment posture,
not its role.** The requirements for what waits on the person own the rule
for permission prompts in auto sessions. Under that rule a prompt that is a
step a person approves, as under the operator-approval posture, isn't
declined; it's raised as a blocking need the person settles. Until that rule
is switched on, nothing declines anything and today's behaviour stands. The
session watcher never acts on a review session at all, since its scope is
sessions `niwa dispatch` starts (`docs/guides/session-watcher.md`), which
R39 keeps true. So R14 records auto, the review keeps its out-of-instance
write under operator-approval, and R40 states the rule as a requirement.

**A finished review's stop is armed by a wait niwa records.** The
requirements for what waits on the person count a stop as armed only when koto holds a wait on that
session that will signal it, with no exemption by role. niwa raises the
need, so niwa records the wait on it too (R37); a review session never has
a write path to declare one itself.

**The wake for a settled review need is the one for every niwa-started
session.** The wake in the requirements for what waits on the person
covers every session niwa starts, the watcher's reviews included, so this
document adds no wake of its own. That wake finds a session by its session
mapping and reap key, never by a dispatched mark. This document gives
review sessions the mapping and reap key it needs to find them (R38), and keeps them out of everything that marks a session
dispatched (R39), so the session watcher's scope and the posture decision
above stay as they are.

**This feature builds its bunki half.** Settled by the product owner on
2026-12-18. The bunki requirements, R26 to R32, and bunki's behaviour
against a niwa without this feature (AC43, resting on R34's additive
output) are built as part of this feature, not proposed to bunki's own
plans. The alternative was to leave them to those plans, which today have
role tags only for who coordinates a session, and to grant an exception
to the rule that every capability is met from bunki and from a command if
bunki declined them. Building them here keeps that rule whole. Because
bunki's own planned work on role tags may later say how filters and the
needs count relate, R28 states the count rule as a requirement this
feature meets until that work says otherwise.

**This supersedes two earlier lines.** The first watch requirements said
reviews would be listed only in Claude Code's agents view and that niwa
would have no discard. The staging controls added a per-source discard and
`niwa watch staged`. This document goes further: reviews are in
`niwa sessions`, and one can be discarded alone.
