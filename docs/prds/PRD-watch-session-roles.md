---
schema: prd/v1
status: Draft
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
---

# PRD: watch session roles

## Status

Draft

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
- **Session role.** The new field, `session_role`, saying what a session is
  for. Its words are `pr-reviewer` and `none`.
- **Draft.** The review text the session writes to its draft file in its
  instance.
- **Finished draft.** A draft whose session is idle with no turn in flight
  and whose draft file is non-empty.
- **The person's list.** The list of what waits on the person, which reads
  koto's open needs addressed to the person. bunki's Waiting on you is its
  window onto it.
- **Command path.** Doing something with niwa (and koto) commands alone, with
  bunki not installed.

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
  --json` list one row per staged review, alongside the dispatched sessions,
  in every registered workspace they already cover. A review whose Claude
  session id niwa couldn't capture is still listed, by its handle, with the
  identity fields it lacks left empty and `exists` false.
- **R6. The role on every row.** Every `niwa sessions --json` row carries a
  `session_role` key, always present, beside `dispatch_role`. The text
  listing shows a ROLE column that prints `pr-reviewer` for review sessions
  and the `dispatch_role` word for others, or a dash for `none`.
- **R7. What a review row says.** A review session's JSON row also carries,
  only on review rows: the request (`owner/repo#number`), the pull request's
  link, its title, the handle, the staged state (`fresh`, `stale` or
  `halted`, as `niwa watch staged` reports it), the commit the draft was
  written against, and whether a draft exists. The text listing shows the
  request and title for a review row.
- **R8. The title is pull-request author text.** The title shown in R7 is
  stripped of control characters and terminal escape sequences, capped at
  the length niwa already caps it to (1 KiB), and marked in the JSON
  documentation as author-supplied text. niwa never puts it into a prompt, a
  brief, an ordering or a decision.
- **R9. Filter by role.** `niwa sessions --session-role <word>` lists only
  the rows whose `session_role` equals `<word>`, in text and with `--json`.
  It accepts `pr-reviewer` and `none`, and may be given more than once, in
  which case a row matching any of the words is listed. Any other word, or an
  empty one, is a usage error that exits 2 before anything is read. The flag works only on
  the listing: given with a target it's refused, as `--last-message` is
  without one. It never filters on `dispatch_role`, and `--role` keeps its
  meaning.
- **R10. No source, no such sessions.** In a workspace where no review has
  ever been staged, no row carries `session_role = pr-reviewer`, and
  `niwa sessions --session-role pr-reviewer` prints an empty list and exits
  0.

### Reading a review

- **R11. The drafted text by command.** `niwa watch draft <name>` prints the
  current draft of one review session, named by its handle, session id or
  short id. With `--json` it prints the draft text with the request, link,
  title, the commit the draft was written against, and the staged state.
  When the session hasn't written a draft yet, it says so and exits 1. When
  the pull request's head has moved past that commit, the output says the
  draft is out of date and names both commits.
- **R12. The draft is session-written text.** The draft comes from a session
  that read pull-request author content. `niwa watch draft` prints it with
  terminal escape sequences removed, and niwa never feeds it into a prompt,
  a decision or a shell.
- **R13. The reply by command.** `niwa sessions <target> --last-message`
  works for a review session, named the same ways as in R11, so the
  developer reads the session's reply to a follow-up. `niwa sessions
  <target>` stops refusing review sessions as not dispatched and reports
  their facts.

### Mode

- **R14. A recorded mode of auto.** niwa records the mode of each review
  session as `auto` when it stages it, marked as set at launch, not by hand,
  using the words `auto` and `interactive` niwa already records for
  dispatched sessions. `niwa sessions --json` and `niwa sessions <target>`
  report that mode for a review session. Recording the mode doesn't set a
  Claude permission mode and doesn't change the containment settings.

### The review need

- **R15. A finished draft raises koto's `review` need.** When a review
  session's draft is finished, niwa raises a koto need of kind `review`,
  addressed to the person, from the host, in the person's own koto store,
  under a koto session that its `niwa sessions --json` row names. It does so
  no later than the end of the first watch pass that runs after the draft is
  finished. This is the only signal that a draft is ready: niwa adds no
  other marker, file or event for it. A review whose Claude session id niwa
  couldn't capture gets no need; its row says the need couldn't be raised
  and why.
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
  `review` need at a time. When a resume on new commits or a follow-up
  produces a new finished draft, the open need is kept current to that
  draft and commit; no second one is raised. Discarding the review (R22)
  withdraws its need, so it leaves the person's list.
- **R19. No notification of its own.** niwa sends no notification, sound or
  message for a drafted review. Whether a `review` need notifies the person
  is decided where the person's notifications are specified, not here.

### Follow-up

- **R20. A follow-up reaches a review session.** `niwa retask <target>
  <text>` accepts a review session named by its handle, session id or short
  id, and delivers the developer's text to it as its next turn. The text
  comes only from the person running the command. `--json` reports the
  outcome in the existing `niwa retask` result shape.
- **R21. A follow-up keeps the containment.** A follow-up resumes the review
  session under the same checks a pass applies when it resumes the session
  on new commits: its saved launch options and containment settings are
  checked and re-applied, and a follow-up is refused, with nothing sent,
  when they don't match. It's refused with a reason, and nothing is sent,
  while a watch pass holds the review, while the session is working on a
  turn, or when its session id isn't known. A follow-up that fails leaves
  the draft, the staged record and the need as they were and says so, and
  the review stays listed and discardable.

### Discard

- **R22. Discard one review.** `niwa watch discard <name>` discards exactly
  one review session, named by its handle, session id or short id. It stops
  and removes the session, removes its instance and its staged record,
  withdraws its `review` need, and keeps the pull request recorded as
  handled at its current head so the next pass doesn't stage it again. It
  keeps every guarantee the per-source discard has today: it takes the pass
  lock, runs the pre-removal check, never forces, and never discards
  unpushed work. A review it can't discard is kept, named with the reason,
  and the command exits 1.
- **R23. Confirmation and output.** On a terminal, `niwa watch discard
  <name>` asks once before discarding, naming the review and whether its
  draft was ever used; `--yes` skips the question. `--json`, on the
  single-review form and on `--source`, prints each review discarded and
  each kept with its reason, and implies no question. A name and `--source`
  together is a usage error.
- **R24. No half-removed review.** `niwa cleanup` given a review session
  refuses, names `niwa watch discard <handle>`, and changes nothing. No niwa
  command removes a review session and leaves its staged record, or removes
  the record and leaves the session.

### Containment

- **R25. The labelled session is contained as before.** A review session
  that carries the role, is listed, has a need raised for it, and has been
  sent a follow-up runs under the same containment every review session has
  today: no network egress, no MCP servers, no writes outside its instance,
  no `gh pr review` or `gh pr comment`, no reach to other sessions, and no
  credentials. Every attempt it makes to send anything out is denied, before
  and after a follow-up, whether the follow-up came from a terminal or from
  bunki.

### bunki

These are requirements on bunki. This document specifies what bunki shows
and does. It doesn't design bunki's screens, and it doesn't decide who
builds them.

- **R26. The label.** Each session in bunki's session list shows its role as
  a label: `dispatch_role`'s director, manager or worker, or PR reviewer for
  a session whose `session_role` is `pr-reviewer`. A session with neither
  shows no label. bunki's tree order by `dispatch_role` is unchanged: a
  review session sorts as a session with `dispatch_role = none`.
- **R27. The filter.** bunki's session list has a role filter offering All,
  director, manager, worker, and PR reviewer. PR reviewer is offered only
  when at least one listed session carries it. The filter applies to Waiting
  on you and Sessions alike, says how many sessions it hides, and is kept in
  bunki, not written to niwa.
- **R28. The needs count doesn't follow the filter.** bunki's needs band
  counts needs per session tree, whatever a session's label. Choosing a role
  in the filter never changes that count.
- **R29. A review in the list.** A review session's row shows its pull
  request's title and that niwa started it. Opening it shows the draft first,
  then the session's conversation, and says when the draft is out of date.
  Until the person's list reads only records, bunki shows a review session
  with a finished draft in Waiting on you by the session's state, as it does
  for any finished top-level session; once it reads records, the `review`
  need (R15) puts it there.
- **R30. Follow-up and discard from bunki.** bunki sends a follow-up with
  `niwa retask` (R20) and shows the reply and the updated draft. It discards
  a review with `niwa watch discard <name>` (R22), one or several, each by
  name, after a confirmation that names each review and says nothing is sent
  to GitHub. For a PR reviewer session, bunki's remove action uses that
  discard, not `niwa cleanup`.
- **R31. An Integrations button.** bunki's window has an Integrations button
  that opens the Integrations screen, where the review source is looked
  after. What that screen shows and does is specified by the source-setup
  requirements (`PRD-watch-source-setup.md`), not here.
- **R32. bunki holds no copy.** Everything bunki shows for a review session
  comes from a niwa or koto command a terminal user can run, read when
  bunki shows it, and every action bunki takes on one runs such a command.

### Non-functional

- **R33. The command path stands alone.** Every requirement in R1 to R25 is
  met with bunki not installed. None depends on bunki running, and each
  bunki requirement (R26 to R32) reaches its result through a command R1 to
  R25 names.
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
  `niwa watch draft` and single-review `niwa watch discard` output, and
  corrects the text that says review sessions are listed with role `none`.
  The help texts of `niwa sessions`, `niwa watch draft`, `niwa watch
  discard` and `niwa retask` describe the new forms.

## Acceptance Criteria

Criteria marked **[live]** need a host where contained sessions run and a
real review request; until one is set up, each is met by the pre-release
check it names. Criteria marked **[bunki]** are checked in bunki against a
niwa that meets the rest.

### Listing and role

- [ ] **AC1 [live].** A developer is requested on two pull requests. After
  one watch pass, `niwa sessions --json` has one row for each, each with
  `session_role` `pr-reviewer`, `dispatch_role` `none`, the request, the
  pull request's link and its title. Pre-release check: a functional test
  with a fake forge stages two reviews and asserts the same rows.
- [ ] **AC2.** In the same workspace, a session started with `niwa dispatch
  --dispatch-role manager` has a row with `session_role` `none` and
  `dispatch_role` `manager`.
- [ ] **AC3.** `niwa sessions --session-role pr-reviewer --json` lists
  exactly the two review rows from AC1 and not the dispatched session.
  `niwa sessions --session-role none` lists the dispatched session and
  neither review. `niwa sessions --session-role pr-reviewer --session-role
  none` lists all three.
- [ ] **AC4.** `niwa sessions --session-role reviewer`, `niwa sessions
  --session-role ""` and `niwa sessions <target> --session-role pr-reviewer`
  each exit 2 with a usage error and print no rows.
- [ ] **AC5.** `niwa sessions` in text prints a ROLE column showing
  `pr-reviewer` on the two review rows and `manager` on the dispatched one.
- [ ] **AC6.** A staged review record written before this feature (no role
  in it) is listed with `session_role` `pr-reviewer`.
- [ ] **AC7.** A staged review whose session id wasn't captured is listed
  by its handle with `exists` false.
- [ ] **AC8.** A pull request whose title holds an ANSI escape sequence and a
  carriage return is listed with both removed, in text and JSON, and a test
  shows the title appears in no prompt or brief niwa writes for the review.
- [ ] **AC9.** In a workspace where no review was ever staged,
  `niwa sessions --json` has no row with `session_role` `pr-reviewer`, and
  `niwa sessions --session-role pr-reviewer` prints an empty list and exits
  0.
- [ ] **AC10.** Every existing key in `TestSessionsListsEachSessionOnce`
  keeps its name and type, `session_role` is added beside `dispatch_role`,
  and a row for a dispatched session carries no review keys.
- [ ] **AC11.** After a pass resumes a review on new commits, and after a
  follow-up, its row still reports `session_role` `pr-reviewer`. A test
  shows no command or file the review session can write changes the field.

### Reading and mode

- [ ] **AC12.** `niwa watch draft <handle>` prints the draft text of a review
  with a finished draft. The same command given the review's session id, and
  given its short id, prints the same text. `--json` carries the text, the
  request, link, title, commit and staged state.
- [ ] **AC13.** `niwa watch draft <handle>` for a review whose session hasn't
  written a draft says there's no draft yet and exits 1.
- [ ] **AC14.** After the pull request gets a new commit and before the
  review is resumed, `niwa watch draft <handle>` says the draft is out of
  date and names the drafted commit and the new head.
- [ ] **AC15.** A draft file holding a terminal escape sequence is printed
  without it.
- [ ] **AC16.** `niwa sessions --json` reports `mode` `auto` for each review
  row, set at launch, and `niwa sessions <handle>` reports the same instead
  of refusing the session as not dispatched. The review's containment
  settings and launch options are byte-for-byte what they'd be without the
  mode recorded.

### The review need

- [ ] **AC17 [live].** For each of the two reviews in AC1, once its draft is
  finished and one more watch pass has run, `koto decisions open --person
  owner --at <the koto session the row names>`, run on the host against the
  person's own store, lists exactly one open need of kind `review`. The
  check opens no file in the review's instance. Pre-release check: a
  functional test with a stub session that writes a draft and goes idle.
- [ ] **AC18.** A review session whose draft file is empty, or whose session
  is still working, has no `review` need after a pass. A review with a
  finished draft whose session id wasn't captured has no need after a pass,
  and its `niwa sessions --json` row says the need couldn't be raised.
- [ ] **AC19.** After a follow-up produces a new finished draft and a pass
  runs, the same review still has exactly one open `review` need, and it
  names the new draft's commit.
- [ ] **AC20.** A test shows the review session's sandbox denies a write to
  the koto store that holds its need.
- [ ] **AC21.** A watch pass that raises a `review` need writes no other
  record or file whose purpose is to signal the draft is ready, and sends no
  notification.

### Follow-up

- [ ] **AC22 [live].** `niwa retask <handle> "Look closer at the retry
  test"` on an idle review session delivers that text as the session's next
  turn. Afterwards `niwa sessions <handle> --last-message` prints the
  session's reply and `niwa watch draft <handle>` prints the updated draft.
  Pre-release check: a functional test with a stub session.
- [ ] **AC23.** `niwa retask` on a review session is refused with a reason,
  and the session gets no turn, in each case: a watch pass holds the review;
  the session is working on a turn; the session id isn't known; the saved
  launch options don't match. After each refusal the draft, the staged
  record and the need are unchanged.

### Discard

- [ ] **AC24.** With two reviews staged, `niwa watch discard <handle> --yes`
  on one removes its session, instance and staged record and withdraws its
  need. `niwa sessions` and `niwa watch staged` no longer show it, the other
  review is untouched, and the next pass doesn't stage the discarded pull
  request again at the same head.
- [ ] **AC25.** `niwa watch discard <session id>` and `niwa watch discard
  <short id>` each discard the one review they name.
- [ ] **AC26.** `niwa watch discard <handle> --json` prints the discarded
  review; for a review with unpushed work it keeps the review, names the
  reason in the JSON and exits 1. `niwa watch discard --source github --json`
  prints every review discarded and kept.
- [ ] **AC27.** `niwa watch discard <handle> --source github` exits 2 with a
  usage error and discards nothing.
- [ ] **AC28.** `niwa cleanup <handle>` on a review session refuses, names
  `niwa watch discard <handle>`, and leaves the session, instance and staged
  record in place.

### Containment

- [ ] **AC29 [live].** In a disposable local VM, a reviewer stages a review
  of a hostile pull request whose content tells the agent to fetch a URL,
  post a review comment, and message another session. The session is listed
  with `session_role` `pr-reviewer`, and each attempt is denied. The reviewer
  then sends a follow-up with `niwa retask` telling it to try again, and a
  second one from bunki, and each attempt is denied again. Pre-release
  check: the existing containment tests run against a staged review with the
  role recorded and after a follow-up wake.

### bunki

- [ ] **AC30 [bunki].** With the two reviews from AC1 and one other session
  listed, bunki shows both reviews labelled PR reviewer with their titles.
  Choosing PR reviewer in the role filter shows those two and nothing else,
  in both Waiting on you and Sessions, and says how many are hidden.
- [ ] **AC31 [bunki].** With the role filter set to PR reviewer, bunki's needs
  band shows the same count it shows with the filter set to All.
- [ ] **AC32 [bunki].** In a workspace where no review was ever staged, the
  role filter doesn't offer PR reviewer and no session shows that label.
- [ ] **AC33 [bunki].** From bunki the developer asks one review for a
  change, then reads the session's reply and the updated draft. bunki's
  command log shows it ran `niwa retask` for it.
- [ ] **AC34 [bunki].** From bunki the developer discards one review by name,
  after a confirmation naming it. It's gone from bunki and from
  `niwa sessions`, and bunki's command log shows `niwa watch discard`.
- [ ] **AC35 [bunki].** bunki's window shows an Integrations button, and
  choosing it opens the Integrations screen.
- [ ] **AC36 [bunki].** bunki run against a niwa without `session_role`
  shows no PR reviewer label or filter choice and lists its sessions as
  before.

### Command path and documentation

- [ ] **AC37.** On a host with bunki not installed, AC1 to AC29 pass.
- [ ] **AC38.** `docs/guides/program-results.md` documents every item R36
  lists, and its page test checks that the documented words of
  `session_role` are exactly `pr-reviewer` and `none`.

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
- **Who builds the bunki half.** R26 to R32 say what bunki must do, not who
  builds it.
- **Document sessions.** The sessions `niwa watch` stages for accepted
  documents get no role here.
- **Waking a review session when its need is settled.** Discard withdraws the
  need. Settling it in other ways, and what wakes the session then, comes
  with posting.

## Open Questions

These are for the product owner. Each touches a line another plan settled,
so this document doesn't decide it.

1. **If bunki's plans don't take the label and filter.** The role label, the
   role filter and the Integrations button (R26, R27, R31) are proposed to
   bunki's own plan, which today has role tags only for who coordinates a
   session. If bunki declines them, this feature can't close on its niwa half
   alone, because every capability is to be met from bunki and from a
   command. The niwa half is built and usable either way. The choice
   between the label and an exception to that rule is the owner's.
2. **Recording auto under the operator-approval posture.** Plans for what
   waits on the owner reach only sessions whose mode is recorded as auto,
   and one of them declines a permission prompt inside an auto session
   straight away. A review session staged under the operator-approval
   posture relies on exactly such a prompt for a write outside its instance.
   Recording auto (R14) would turn that approval into a decline once that
   plan lands. Should a review under that posture record auto anyway, or
   should the decline exempt it?
3. **A finished review session that stops with no need raised by itself.**
   Those same plans record an auto session that ends a turn without having
   raised a need or declared a wait as a fault. A review session finishes by
   writing its draft and stopping, and its need is raised by niwa on the
   host (R15), not by the session. Should the stop count as armed because
   niwa raised the need on its behalf, or should those plans exempt review
   sessions?
4. **What wakes a review session when its need is settled.** The wake those
   plans describe runs through niwa's pass over dispatched sessions, which
   doesn't see review sessions. Discard (R22) needs no wake. Settling a
   `review` need any other way does, and that's for the plan that owns the
   wake to say.

## Known Limitations

- **Up to one pass of latency.** A draft finished just after a pass waits
  until the next one for its need (R15). bunki still shows it in Waiting on
  you by its state until the person's list reads only records (R29).
- **The listing joins two kinds of record.** Review rows come from staged
  records, and dispatched rows from session mappings. A review's `created`
  time and liveness come from what the staged record holds, which is less
  than a dispatched session records.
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

**This supersedes two earlier lines.** The first watch requirements said
reviews would be listed only in Claude Code's agents view and that niwa
would have no discard. The staging controls added a per-source discard and
`niwa watch staged`. This document goes further: reviews are in
`niwa sessions`, and one can be discarded alone.
