---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: default
split_rationale: |
  Hard Constraint. Three merge gates sit between the steps: every step that
  changes a review launch waits for the watch-session-roles review guard in
  `retaskCore` to be on main; the settle step needs koto's program route in
  a release (koto v0.56.0); and the live GitHub check and the step that
  switches posting on can't merge until a hostile run in a disposable
  local VM passes on a release candidate built from the steps before it.
  No step before the hostile run calls a real forge, and each lands
  something a person can run on its own.
tracking_level: none
upstream: docs/designs/DESIGN-niwa-post-on-approval.md
milestone: "Posting a review on a person's approval"
step_count: 12
---

# PLAN: niwa-post-on-approval

## Status

Active

## Scope Summary

This plan builds the post-on-approval design. A person runs `niwa watch
review open` to copy a contained review session's JSON draft into a host
store the session can't write, edits it with `review edit`, and approves it
with `review send`, which checks who is calling, shows the literal text,
target, commit and account, takes a typed code on the terminal, re-reads
the pull request's head and posts exactly that text under the person's own
gh account. A post record keeps every attempt, and `review log` reads it
back. After a post, a command the workspace configures settles the review
need through koto's program route. Sessions in a workspace that turns
posting on launch with the host's GitHub credentials hidden, and a check
at every launch and again at send proves the hiding held. No other
session's launch changes.

Posting stays off through the first eleven steps. The twelfth step turns it
on, and it can't merge until the hostile run in step 10 passes. Nothing
calls a real forge before step 10.

## Decomposition Strategy

Walking skeleton. Step 1 stages one review from the functional tests' fake
forge with `niwa watch --once`, writes a JSON draft into its instance, and
runs `niwa watch review open --json` on it: the command reads the staged
record, captures the draft through the hardened read into
`~/.niwa/w-<key>/review-drafts/<handle>.json`, reads the account with
`GET /user`, and prints `niwa.watch.review/v1` with the digest. That
crosses every layer the later steps build on: the watch pass that writes
the staged record, the draft store, the GitHub client, and the command
line. Each later step adds one behaviour:

- editing and the preview's check block (step 2);
- the `NIWA_RUN` marker on niwa's own runs (step 3);
- the review prompt asking for the JSON draft, and the draft epoch moving
  on Continue (step 4);
- the review stanza refusing writes under `~/.niwa/` and the launch golden
  test that pins every role (step 5);
- credential hiding for posting sessions (step 6) and the check that it
  held (step 7);
- `send` and the post record, switched off (step 8);
- the settle command, proven against the fake forge (step 9);
- the hostile local-VM run (step 10), the first time any niwa build
  reaches a real forge;
- the live GitHub check that settles the create-review behaviours
  (step 11), after the hostile run;
- switching posting on (step 12).

The design's phases map onto these steps as follows. Phase 1 is steps 1 to
4, Phase 2 is steps 5 to 7, Phase 3 is step 8 and step 11, and Phase 4 is
steps 9, 10 and 12. One step departs from the design's order. The design
puts the live GitHub check (#1204) in Phase 3, before the hostile run, so
the run would exercise the form the check settles. This plan runs it as
step 11, after the hostile run, so that nothing calls a real forge before
the hostile run passes. The cost is that a form change from step 11 sends
step 10's `send` cases back for a second run, which step 12's gate
requires.

## Gates

Three gates sit outside the steps' own dependencies. Each step that waits
on one names it on its `**Gate**:` line.

- **The review guard on main.** Step 5 of `PLAN-watch-session-roles.md`
  (`niwa retask` sends a follow-up to a review) puts a review guard in
  `retaskCore` that re-applies a review's settings before any turn reaches
  it. Every step that changes what a review launch carries waits for that
  step to be merged to main: step 3 (the marker in the watch launcher's
  environment), step 4 (the prompt and the review stanza's read denies),
  step 5 (the stanza's write refusal), step 6 (the posting session's launch
  document) and step 7 (the probe and the fence check at each launch).
  Later steps inherit the gate through their dependencies.
- **koto's program route in a release.** `koto decisions answer ...
  --program` (koto#1004) shipped in koto v0.56.0. Step 9 pins that
  version as its minimum. Step 9 is also ordered against
  `PLAN-watch-session-roles.md` step 7, which raises the review need on
  the review's own anchor: whichever lands second carries the scenario
  showing one need per staged review.
- **The hostile run.** Step 10 runs the design's Phase 4 hostile cases in
  a disposable local VM on a Linux host, on a release-candidate build with
  posting compiled in by the posting tag step 8 defines. No step before it
  calls a real forge. Step 11, the live GitHub check, depends on step 10
  and is gated on its record passing. Step 12, the only step that ships a
  build able to post a person's review, depends on step 11 and can't merge
  before step 10's latest record shows every case passing at the commit
  step 12 builds from.

Which build can call create-review, step by step:

| Steps | Build that can call create-review | Against |
|------|------|------|
| 1 to 7 | none | - |
| 8, 9 | test-tag build in tests only | the functional tests' fake forge |
| 10 | the release candidate, posting tag | real GitHub, throwaway repository, inside the VM |
| 11 | a hand-started `_test.go` live test under the test tag, after step 10 passed | real GitHub: a throwaway repository the check creates and deletes, under a throwaway account; no other repository |
| 12 | the release build, posting tag | a person's pull requests |

Nothing calls a real forge before the hostile run in step 10. The settle
command (step 9) is proven before it without one: its scenarios post,
list and re-read against the fake forge under the test tag, and settle
through a stub command or a real koto in a temporary `HOME`. No step
before step 12 can post a person's review.

## Steps

### Step 1: niwa watch review open captures a staged review's JSON draft and shows it

**Goal**: A person can copy a review session's draft out of its instance
into niwa's host store and read it back with its target, commit, account
and digest. The skeleton runs on a review staged by `niwa watch --once`
against the fake forge, with a `niwa.review-draft/v1` file the test writes
into the instance.

**Acceptance Criteria**:

- [ ] `niwa watch review open --json <handle>` on a staged review whose
  instance holds a valid `watch-review-draft.json` prints a
  `niwa.watch.review/v1` document with the owner, repository, number,
  commit, account, verdict `COMMENT`, the draft's verdict as
  `suggested_verdict`, body, comments, digest, the review need's state
  `unknown`, and `posting` `unavailable` with one `probe` exposure ("no
  fence check recorded"), and exits 0.
- [ ] The store file is `~/.niwa/w-<key>/review-drafts/<handle>.json`,
  mode 0600, in a 0700 directory. After the instance draft is changed, a
  second `open` prints the same digest as the first and says the instance
  draft is newer than the captured copy.
- [ ] The digest equals the golden vectors in the package for the same
  inputs: SHA-256 of `niwa.review-approval/v1\n` and the canonical JSON of
  owner/repository (lowercased), number, commit, account, verdict, body and
  comments, with absent optional fields as explicit nulls.
- [ ] Capture refuses with `draft-unsafe-path`, and writes nothing, for a
  draft that is a symbolic link (to a file outside the instance or inside
  it), a hard link, a file under a parent directory outside the instance, a
  file not owned by the user, or one over the size cap.
- [ ] Capture refuses with `draft-invalid`, naming the field, for invalid
  JSON, an unknown field, a missing `reviewed_commit`, or a
  `reviewed_commit` that disagrees with the staged record.
- [ ] The first stage records `DraftEpochSHA` equal to `DispatchedSHA` in
  the same locked write; a staged record without `DraftEpochSHA` (written
  by an older niwa) refuses capture with `draft-not-current`.
- [ ] Capture refuses with `draft-missing` when the instance holds no
  `watch-review-draft.json`.
- [ ] Capture refuses with `draft-not-current` while the review session may
  still be writing the draft: it's in the middle of a turn, it's waiting on
  a prompt, or niwa can't tell. A review whose session niwa has positively
  seen isn't running, with no process left in its instance, isn't refused
  for that.
- [ ] A caller in or under any staged instance is refused with
  `caller-in-staged-instance`, through the helper `niwa watch decide`
  now shares, and `watch decide`'s own refusals are unchanged.
- [ ] `--recapture` replaces the captured copy with the instance's
  current draft, and the digest changes with it.
- [ ] The account is read with one `GET /user`; the token is held only in
  memory and appears in no file, log line or output.

**Check**: Add `test/functional/features/watch-review-post.feature` with a
scenario that stages a review with `niwa watch --once` against the fake
forge, writes a JSON draft into the instance, runs `niwa watch review open
--json <handle>`, and asserts the document's fields, the store's path and
modes, and the digest. Add a scenario per capture refusal. The fake forge
hands out a sentinel token, and the scenario searches stdout, stderr and
the store for it and finds nothing. At least one digest vector is built
by hand (a canonical string through `sha256sum`), not by the package
under test. Run `make
test-functional` and `go test ./internal/reviewdraft/... ./internal/cli/...
./internal/watch/...` and see them pass.

**Dependencies**: None

**Type**: skeleton
**Complexity**: critical

**Touchpoints**: Review lane: `PLAN-watch-session-roles.md` step 4's review
resolver names a review by handle; `review open` resolves handles through
the same helper when it is on main, and through the staged record
otherwise. bunki lane: `niwa.watch.review/v1` is the document bunki's
review screen reads; its shape is documented in
`docs/guides/program-results.md` from this step on.

**Files**: `internal/reviewdraft/` (new) and its tests and golden vectors,
`internal/hostdir/hostdir.go` (`review-drafts/`), `internal/watch/state.go`
(`DraftEpochSHA`), `internal/cli/watch_decide.go` and a new shared
staged-instance helper, `internal/cli/watch_review.go` (new),
`internal/github/client.go` (`GET /user`), `internal/clidoc/reasons.go`,
`docs/guides/program-results.md`,
`test/functional/features/watch-review-post.feature` (new),
`test/functional/watch_review_post_steps_test.go` (new)

### Step 2: niwa watch review edit replaces the captured text and the preview lists what to check

**Goal**: A person can edit a captured draft, from bunki with JSON on
standard input or from a terminal through `$EDITOR`, pick the verdict that
would be sent, and see every link, mention and hidden block listed apart
from the text.

**Acceptance Criteria**:

- [ ] `niwa watch review edit <handle>` with a `niwa.review-draft/v1`
  document on standard input rewrites the store and prints the new
  document and digest; with `$EDITOR` it opens a temporary copy in a
  private directory outside the instance and validates what the editor
  saves.
- [ ] `--verdict APPROVE|REQUEST_CHANGES|COMMENT` changes the store's
  `verdict` and the digest; the draft's own verdict stays
  `suggested_verdict` and is never what the digest covers.
- [ ] Text outside the allowlist (control characters, bidirectional
  overrides, zero-width and other format characters, tag characters,
  variation selectors) is refused with `draft-invalid`, naming the field
  and position; strings and comment counts over their caps are refused the
  same way.
- [ ] The document's check block lists every link and image host (in
  punycode when it isn't ASCII), every `@` and team mention, every
  cross-reference, every block GitHub would hide, every `suggestion` block
  and every line that starts with a bot slash command, and flags each long
  high-entropy run as needing its own confirmation.
- [ ] The terminal rendering prints each body line behind a `| ` margin,
  and a body line that imitates niwa's frame or check block still prints
  behind the margin.
- [ ] Titles and logins that come from GitHub have control characters
  stripped before they reach the terminal.
- [ ] `edit` refuses a caller in or under a staged instance with
  `caller-in-staged-instance`, needs no terminal, and posts nothing.

**Check**: Add scenarios to `watch-review-post.feature` for an edit on
standard input, an `$EDITOR` edit with a stub editor, a verdict change
(asserting the digest moved), each refused character class, and a body
carrying links, mentions, a hidden block, a suggestion and a slash command
(asserting each appears in the check block). Run `make test-functional`
and `go test ./internal/reviewdraft/... ./internal/cli/...`.

**Dependencies**: Step 1

**Type**: refinement
**Complexity**: critical

**Touchpoints**: bunki lane: bunki calls `review edit` with JSON on
standard input and then reads the digest it later passes as `--expect`.

**Files**: `internal/reviewdraft/` (allowlist, caps, check block),
`internal/cli/watch_review.go`, `docs/guides/program-results.md`,
`test/functional/features/watch-review-post.feature`,
`test/functional/watch_review_post_steps_test.go`

### Step 3: niwa's own runs carry the NIWA_RUN marker and review open and edit refuse them

**Goal**: Any process niwa starts for its own runs (a dispatch, a watch
launch, a resume, a retask wake, a configured command) carries `NIWA_RUN`,
and `review open` and `edit` refuse a caller whose own or ancestors'
environment holds it.

**Acceptance Criteria**:

- [ ] A process started through each environment builder (dispatch,
  watch launch, resume, retask wake and the configured-command runner)
  has `NIWA_RUN` in its process environment, and a value the caller
  exported for it is replaced, the way `KOTO_WAKE_WATCHER` is.
- [ ] `review open` and `edit` run from a child of such a process refuse
  with `caller-niwa-run`, and the refusal tells an agent to ask a person
  and never describes how to be placed as one.
- [ ] The launch settings documents don't change: the golden dispatch,
  resume and retask fixtures in `internal/cli/testdata` match byte for
  byte, since `NIWA_RUN` goes in the process environment only.
- [ ] `KOTO_WAKE_WATCHER` and `KOTO_WAKE_WATCHER_ON` are still set on
  every launch kind, with the values `wake-launch-vars.feature` asserts.
- [ ] Tests reach `NIWA_RUN` only through the builders: no test or
  scenario exports it by hand.

**Check**: Extend `internal/cli/wake_launch_env_test.go` (or a sibling
test) to assert `NIWA_RUN` on each launch kind and the configured-command
runner, run `go test ./internal/cli/...` and see the golden fixture tests
pass unchanged, and add a scenario to `watch-review-post.feature` in which
a stub configured command runs `niwa watch review open` and the scenario
sees `caller-niwa-run`. Run `make test-functional` and see
`wake-launch-vars.feature` and the new scenario pass.

**Dependencies**: Step 1

**Gate**: `PLAN-watch-session-roles.md` step 5 (the review guard in
`retaskCore`) is on main, because this step changes the watch launcher's
environment.

**Type**: refinement
**Complexity**: critical

**Touchpoints**: Waiting-on-owner wake lane: the marker goes through the
same builders that set `KOTO_WAKE_WATCHER` and `KOTO_WAKE_WATCHER_ON`
(#1229), and a wake through `retaskCore` as kind `wake` carries it too.
Launch fixtures lane: `internal/cli/testdata` and the golden tests over it
must not change. koto lane: koto's own agent check (`koto decisions answer
--program`) reads `CLAUDE_CODE_SESSION_ID` and the koto anchor, not
`NIWA_RUN`; the marker is niwa's gate only.

**Files**: `internal/cli/dispatch_env.go`, `internal/cli/resume.go`,
`internal/cli/retask.go`, `internal/cli/watch.go` (the launcher),
`internal/cli/answers.go` (the configured-command runner), the shared
caller helper from step 1, `internal/clidoc/reasons.go`,
`test/functional/features/watch-review-post.feature`

### Step 4: review sessions write the JSON draft and a Continue starts a new draft epoch

**Goal**: A review session is told to write `watch-review-draft.json`
with `reviewed_commit`, a Continue never lets an old draft pass as a draft
of the new head, and review sessions can't read the drafts niwa captured.

**Acceptance Criteria**:

- [ ] A staged review's prompt asks for `watch-review-draft.json` in the
  `niwa.review-draft/v1` shape with `reviewed_commit`, and the
  continuation prompt does the same for the new head.
- [ ] When a Continue is delivered, niwa moves the old instance draft into
  the host store as superseded (never sendable) and sets `DraftEpochSHA`
  to the new head in the same locked write that moves `DispatchedSHA`;
  capture of the old text afterwards refuses with `draft-not-current`.
- [ ] A captured, unposted copy is kept as superseded after a Continue,
  and the next `open` starts a new captured draft.
- [ ] A review session can't read `~/.niwa/w-<key>/review-drafts/`: the
  sandbox `denyRead`, the permission deny rule and guard-fs's read
  refusal all name it, and the containment tests show Bash, Read, Grep and
  Glob refused.
- [ ] A follow-up and a continuation, both through `retaskCore`, re-apply
  settings that hold the new read denies, and the review guard's settings
  check (`settings-drift`) passes for a review staged after this step.
- [ ] Captured drafts are pruned 30 days after their staged record was
  removed (pruning 30 days after a post lands with the post record in
  step 8).
- [ ] These read denies are checked here at the stanza level (the
  settings document and guard-fs); real enforcement in a live sandbox is
  observed in step 10.

**Check**: Extend `internal/watch/prompt_test.go` and
`continuation_test.go` for the prompts and the epoch move, add a
containment test that reads the draft store through each tool and is
refused, add scenarios to `watch-review-post.feature` for a Continue
followed by a capture of the old draft, and run `go test
./internal/watch/... ./internal/cli/...` and `make test-functional`. The
existing dispatch, resume and retask golden tests pass with their
fixtures unchanged, so worker and chat launches stay byte for byte what
they were.

**Dependencies**: Step 1

**Gate**: `PLAN-watch-session-roles.md` step 5 (the review guard in
`retaskCore`) is on main, because this step changes the review prompt and
the review stanza.

**Type**: refinement
**Complexity**: critical

**Touchpoints**: Review lane: the Continue is delivered through
`retaskCore` with caller kind `watch`, and the review guard re-applies the
settings this step changes; `niwa watch draft` (watch-session-roles step
4) reads `watch-review-draft.md` today and must read the JSON draft once
this step lands. Waiting-on-owner wake lane: a wake through `retaskCore` as
kind `wake` re-launches with the same stanza. Launch fixtures lane: this
step changes the review baseline, which step 5 pins.

**Files**: `internal/watch/prompt.go`, `internal/watch/continuation.go`,
`internal/watch/state.go`, `internal/watch/containment.go`,
`internal/watch/guardread.go`, `internal/watch/guardfs.go`,
`internal/watch/clean.go` (pruning), their tests,
`test/functional/features/watch-review-post.feature`

### Step 5: review launches refuse every write under ~/.niwa and a golden test pins every role's launch

**Goal**: A review session can't write niwa's stores in any permission
posture, can't read the post store, and a golden test makes any change to
a worker's, a chat's or a posting-off review's launch document fail.

**Acceptance Criteria**:

- [ ] guard-fs refuses a review session's write under `~/.niwa/**` in
  every posture, the ask posture included, where it used to prompt.
- [ ] The review stanza carries an explicit write deny on `~/.niwa/` and a
  read deny on `~/.niwa/w-<key>/posts/`, and the exact stanza test pins
  both.
- [ ] The existing golden tests (`dispatch_golden_test.go`,
  `resume_golden_test.go`, `retask_golden_test.go`) keep pinning the
  worker launch documents byte for byte to the fixtures in
  `internal/cli/testdata`, unchanged by this step. A chat's launch (an
  interactive dispatch) is pinned the same way, by an existing fixture
  that covers it or by a new one rendered from main before step 3.
- [ ] A new golden case in the same harness renders a review launch with
  posting off and compares it with a new review-baseline fixture: today's
  review launch plus the niwa-store changes from step 4 and this step,
  with no credential hiding. The pull request shows the fixture's diff
  against the review launch on main before step 3, reviewed by hand, so
  the baseline isn't just whatever the new code emits.
- [ ] Changing any of the three documents by one byte fails the test,
  naming the role.

**Check**: Run `go test ./internal/watch/... ./internal/cli/...` with the
new golden test, then change one key in a scratch copy of each fixture and
see the test fail naming the role. Add a containment scenario that writes
under `~/.niwa/` from a review session in the ask posture and sees it
refused. Run `make test-functional`.

**Dependencies**: Step 4

**Gate**: `PLAN-watch-session-roles.md` step 5 (the review guard in
`retaskCore`) is on main.

**Type**: refinement
**Complexity**: critical

**Touchpoints**: Launch fixtures lane: this step adds the review-baseline
fixture beside `internal/cli/testdata`'s dispatch, resume and retask
fixtures, and pins workers and chats byte for byte; another lane that
changes a launch document regenerates the fixture in its own pull request
and names the change. Waiting-on-owner wake lane: the fixtures carry
`KOTO_WAKE_WATCHER` and `KOTO_WAKE_WATCHER_ON` as #1229 left them.

**Files**: `internal/watch/containment.go`, `internal/watch/kotostore.go`,
`internal/watch/guardfs.go`, `internal/watch/containment_test.go`,
the golden tests in `internal/cli/` (a review case added to their
harness), `internal/cli/testdata/` (a review-baseline fixture, and a
chat fixture if needed)

### Step 6: a review in a workspace with posting on launches with the host's GitHub credentials hidden

**Goal**: In a workspace that sets `[watch.review] post = true`, a review
session (a posting session) can't read the host's GitHub credentials on
the routes the design lists, while every other session launches exactly
as before.

**Acceptance Criteria**:

- [ ] `[watch.review] post` is a boolean in the workspace config,
  defaulting to false; with it false, the review launch document equals
  the review-baseline fixture.
- [ ] With it true, the launch document's `env` blanks the fixed list
  (`GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`,
  `GITHUB_ENTERPRISE_TOKEN`, `GITHUB_PERSONAL_ACCESS_TOKEN`) and every name
  the scan finds in the daemon's environment or the user settings `env`
  that matches the design's name rule or holds a GitHub token prefix
  anywhere in its value; `LIGHTHOUSE_KEY` and a path holding `laughs_` are
  not blanked.
- [ ] `GIT_CONFIG_PARAMETERS`, every `GIT_CONFIG_KEY_<n>` and
  `GIT_CONFIG_VALUE_<n>`, `GIT_ASKPASS` and `SSH_ASKPASS` are blanked,
  `GIT_CONFIG_COUNT` is `0`, and `KOTO_WAKE_WATCHER` and
  `KOTO_WAKE_WATCHER_ON` keep their values.
- [ ] The sandbox `denyRead`, the permission deny rules and guard-fs's
  read refusal name the same paths: gh's `hosts.yml` as gh resolves it,
  git's credential files, `~/.netrc`, declared helper paths, Claude Code's
  user config and settings files, its shell snapshots, transcripts,
  history, session-env, file-history and debug directories, the shell
  histories, `~/.npmrc`, hub, Copilot and docker configs, an unencrypted
  keyring directory, the shell startup files and every file they source
  that the scan can resolve, and `//proc/**`.
- [ ] The launch document pins `allowUnsandboxedCommands` to false, sets
  no `excludedCommands`, and sets `PATH` to the daemon's own `PATH`.
- [ ] `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_SYSTEM` point at copies niwa
  writes for the launch with every credential-bearing key removed;
  `include.path` and `includeIf.<condition>.path` targets are copied and
  stripped recursively, a `gitdir:./` condition is rewritten to its
  absolute path, no directive points at a denied file, and the copies are
  removed with the session.
- [ ] Claude Code's credentials file is never denied.
- [ ] The hiding is built on every posting launch: a fresh stage, a
  continuation, a wake, and a follow-up through `niwa retask` (caller kind
  `review-followup`, watch-session-roles step 5); a follow-up to a posting
  session passes the review guard's `options-drift` and `settings-drift`
  checks against the posting launch document.
- [ ] The golden test from step 5 still passes: worker and chat documents
  byte for byte, and a posting-off review equal to the review baseline.
- [ ] Every test plants its tokens in a temporary `HOME`; no value is
  printed, logged or recorded, only names and paths.

**Check**: Add table tests that plant each kind of token in a temporary
`HOME` and assert it is blanked or denied in the posting launch document;
add git config tests that run `git config --list` and `git status` against
the stripped copies, with a conditional include that applies by `gitdir`;
run `go test ./internal/watch/... ./internal/config/... ./internal/cli/...`
and see the step 5 golden test pass unchanged. The table tests run once
per posting launch kind (fresh stage, continuation, wake through
`retaskCore`, `review-followup` through `niwa retask`) and assert on each
the blanked environment, the read denies and the stripped git-config
copies, and that the follow-up passes `options-drift` and
`settings-drift`; a launch kind that skips the hiding fails its row.

**Dependencies**: Step 5

**Gate**: `PLAN-watch-session-roles.md` step 5 (the review guard in
`retaskCore`) is on main, because this step builds the posting session's
launch document.

**Type**: refinement
**Complexity**: critical

**Touchpoints**: Launch fixtures lane: worker, chat and posting-off review
documents stay pinned; only the posting launch, which has no fixture
before this step, gains the hiding. Waiting-on-owner wake lane: a wake
through `retaskCore` as kind `wake` builds the posting launch document
again, and the review guard re-applies it; `KOTO_WAKE_WATCHER` and
`KOTO_WAKE_WATCHER_ON` are not blanked. Review lane: the review guard's
`settings-drift` check compares against the posting launch document for a
posting session.

**Files**: `internal/config/` (the `[watch.review] post` key),
`internal/watch/posthide.go` (new) and its tests,
`internal/watch/gitconfigcopy.go` (new) and its tests,
`internal/watch/containment.go`, `internal/watch/guardfs.go`,
`internal/watch/guardread.go`, `internal/cli/watch.go`

### Step 7: each posting launch records a fence check and review open names every exposure with its fix

**Goal**: niwa checks at every posting launch that the hiding held, keeps
the result on the staged record, and shows a person, before they approve
anything, each GitHub token the posting session could still read, by route
and path, with its fix.

**Acceptance Criteria**:

- [ ] At each posting launch (fresh stage, continuation, wake, and a
  `review-followup` through `niwa retask`) niwa runs the host-side
  coverage scan and appends a fence check, stamped with the
  launch and listing each exposure by route and path, to the staged
  record; staging is never refused for an exposure.
- [ ] On a cache miss the hiding probe runs: a one-shot headless Claude
  Code session with the posting launch document, Bash only, a fixed
  script and one write allowance for a fresh 0700 result directory with an
  unpredictable name; a missing, malformed or late result (60 seconds) is
  not a pass, and only a pass or "isolation absent" is cached in
  `~/.niwa/watch/hiding-probe.json`. The key holds `claude --version`, the
  launch document's sandbox settings, the sandbox runtime's version, the
  host's unprivileged-namespace setting, the hidden names and paths, the
  modification times of the shell startup files and the files they
  source, and which probed sockets exist; a change to any one of them
  probes again.
- [ ] The posting guide records, with the Claude Code version it was
  checked on, whether Bash in a posting session can source its own shell
  snapshot under the `denyRead` on the snapshot directory, and that
  `git` and the review stanza's tools run either way (the design leaves
  this to Phase 2).
- [ ] The probe fails, naming the tool, when `git` or a tool the review
  stanza names doesn't resolve on the launch's `PATH`.
- [ ] The scan reads the session's shell snapshot host-side once Claude
  Code has built it; an exported forge-token name or a GitHub token in it,
  or a snapshot niwa can't find or parse, is an exposure.
- [ ] Where the probe records "isolation absent", every launch adds the
  all-process scan over each user process's environment and command line:
  a token or forge-token variable is an exposure, a process that exits
  mid-scan is ignored, a non-dumpable one is skipped, and any other
  unreadable live process is an exposure.
- [ ] A GitHub token in Claude Code's credentials file, in an instance
  repo's `.git/config`, behind an undeclared helper or a non-default cache
  socket or D-Bus address, and any platform but Linux, are exposures; an
  Anthropic sign-in alone is not.
- [ ] An exposure stays on the session's record for the rest of its life;
  a clean later launch doesn't clear it.
- [ ] `review open` shows `posting` `available`, or `unavailable` with the
  `exposures` array (route, launch, where, fix), and the text form prints
  the "posting unavailable on this host" line pointing to the guide.
- [ ] `claude` is resolved for the probe key by absolute path from the
  system directories and the person's install directory, never from an
  instance or an inherited `PATH`.
- [ ] `docs/guides/watch-review-posting.md` has its "Getting a host ready
  to post" section, and a test fails when any exposure route's `fix`
  string in the code is missing from the guide.
- [ ] The probe and stanza checks here are unit and stanza level; the
  real sandbox's enforcement is observed in step 10.
- [ ] No check, record or refusal holds a token's value.

**Check**: Add table tests that plant each exposure the design lists in a
temporary `HOME` and assert its route, path and fix, and that a hidden
token is not reported. Add a probe-runner test with a stub `claude` for
pass, fail, timeout, malformed result and isolation absent, and a cache
test that changes each part of the key. Add a scenario to
`watch-review-post.feature` that stages a posting review, wakes it, sends
it a follow-up with `niwa retask`, and sees one fence check per launch on
the staged record and the exposure list in `review open --json`. Run `go test ./internal/watch/...
./internal/cli/...` and `make test-functional`.

**Dependencies**: Step 6

**Gate**: `PLAN-watch-session-roles.md` step 5 (the review guard in
`retaskCore`) is on main, because the probe and the fence check run on
every posting launch.

**Type**: refinement
**Complexity**: critical

**Touchpoints**: Waiting-on-owner wake lane: a wake through `retaskCore`
as kind `wake` is a posting launch and appends its own fence check before
the turn is sent. Review lane: a `review-followup` through `retaskCore`
(watch-session-roles step 5) is a posting launch too. Session-watcher lane: the probe's headless session gets
no session mapping and no wait, so `niwa sessions`, the observer and the
needs read (`[session.answers.needs]`) never list it;
`docs/guides/session-watcher.md` says so. Launch fixtures lane: the probe
launches with the posting document plus one write allowance, and the step
5 golden test still pins every other role.

**Files**: `internal/watch/hidecheck.go` (new), `internal/watch/hideprobe.go`
(new) and the probe script, their tests, `internal/watch/state.go` (fence
checks), `internal/cli/watch_review.go`, `docs/guides/watch-review-posting.md`
(new), `docs/guides/session-watcher.md`,
`test/functional/features/watch-review-post.feature`

### Step 8: niwa watch review send runs every check and records a refused attempt while posting is off, and review log reads it back

**Goal**: A person can run `review send` from a terminal and see the full
preview, answer the typed code, and get every check the post will get;
with posting off it records the attempt as refused with `posting-off` and
posts nothing. `review log` shows the record in text and JSON.

**Acceptance Criteria**:

- [ ] The caller gate refuses, each with its word and recorded with the
  caller's attribution when the handle is known: a caller in or under a
  staged instance (`caller-in-staged-instance`), a caller with `NIWA_RUN`
  in its own or an ancestor's environment (`caller-niwa-run`), and a
  caller `callerplace.Place` doesn't read as a person
  (`caller-not-person`), including one with no controlling terminal and
  one whose ancestor walk ends at a sandbox's first process.
- [ ] A person on a terminal sees the literal body behind the margin, the
  line comments, verdict, target, commit and account and the check block,
  and is asked `niwa-confirm: <code>` on `/dev/tty`; end of input or a
  wrong code sends nothing (`confirmation-declined`). A long high-entropy
  run asks `niwa-confirm-entropy: yes/no` first.
- [ ] After the code, under the watch lock, `send` refuses: a store that
  changed since the preview or doesn't match `--expect`
  (`digest-mismatch`); a moved epoch (`draft-not-current`); a fence check
  with an exposure, a stale one, or an exposure the coverage scan finds
  now (`fence-unavailable`, with the exposures array); a line comment off
  the diff niwa fetched on the host at the captured commit
  (`comment-off-diff`); a head that moved (`pr-moved`, naming the new
  commit and whether it advanced or diverged); an account that changed
  (`account-changed`); a text holding a secret (`text-holds-secret`); and
  a post record it can't write (`post-record-unwritten`).
- [ ] `--expect` with `--verdict` is a usage error.
- [ ] With every check passed and posting off (the default build, or the
  workspace key false), the attempt is recorded as `refused` with
  `posting-off`, the fake forge receives no create-review call, and the
  command exits non-zero.
- [ ] Under the test build with posting compiled in, against the fake
  forge: one `POST .../reviews` with `commit_id` set to the captured
  commit and the bytes shown, never retried; the attempt goes `sending`
  then `posted` with `review_id`, `review_url`, `posted_as`,
  `review_login`, `credential_source` `gh` and `approval_strength`
  `placement`; the draft is consumed; a second `send` refuses
  `already-posted`; a send interrupted after `sending` recovers by listing
  reviews and matching the captured bytes, and an attempt recovery can't
  close refuses `send-in-progress`.
- [ ] Recovery takes the watch lock and reads the post record again
  before it acts; two `send` runs started together on the same handle
  make exactly one create-review call between them.
- [ ] When the fake forge accepts the create and then returns a 5xx, and
  separately when it accepts and the response times out, the fake sees
  exactly one `POST .../reviews`, the attempt stays `sending`, and the next
  `send` closes it by recovery rather than posting again.
- [ ] `send --json` prints `niwa.watch.post/v1` for a post, and the
  `niwa.refusal/v1` document for a refusal.
- [ ] A Continue after a posted review starts a new attempt in the same
  post file, and the posted attempt stays in it.
- [ ] This step defines two build tags. The posting tag compiles in the
  create-review path and nothing else; the test tag implies it and adds
  only the seam that swaps the base URL for the fake forge. Symbol checks
  show the default and CI builds contain no create-review call, and a
  posting-tag build contains no base-URL override. No published artifact
  is built with either tag before step 12, and none ever with the test
  tag.
- [ ] After a post, `send` reads the review's comments back and re-reads
  the head once more, and says so when the head moved during the send; a
  fake-forge scenario moves the head mid-send and sees the notice.
- [ ] The token comes only from `gh auth token --hostname github.com`, run
  by absolute path with `GH_HOST`, `GH_CONFIG_DIR`, `GH_TOKEN`,
  `GITHUB_TOKEN` and the Enterprise names removed, after `send` makes
  itself non-dumpable; the posting client's base URL is
  `https://api.github.com`, it reads neither `NIWA_GITHUB_API_URL` nor any
  file, sets no proxy and loads roots from the system's fixed paths, and a
  test pins each of these (the test build alone swaps the base URL for the
  fake forge).
- [ ] The watch pass never makes a write call, and a test pins it.
- [ ] `niwa watch review log [<handle>] [--json] [--show-text]` reads the
  post store with no network, token or lock, prints one line per attempt
  in the design's form, prints `niwa.watch.posts/v1` under `--json`, and
  prints the payload exactly with `--show-text`.
- [ ] The post record keeps every posted attempt and at most 32 others,
  and the watch pass prunes files 30 days after their newest attempt, and
  captured drafts 30 days after their review was posted.
- [ ] Every refusal word the design lists is in `internal/clidoc` and
  `docs/guides/program-results.md`, and each refusal text points an agent
  to a person and a person in an agent chat to a separate terminal.

**Check**: Add scenarios to `watch-review-post.feature` that drive `send`
through a pseudo-terminal from the step code, one per refusal word, one
for `posting-off`, and, under the test build, a successful post, a second
`send`, a recovery after an interrupted send, the 5xx and timeout cases,
and two concurrent sends against the fake forge. Add Go tests for the
caller gate's three refusals and the sandbox rule in the ancestor walk, the
client's base URL, proxy and roots, the pass's no-write rule, and the
symbol checks on the default and posting-tag builds. The `gh auth token`
test runs a stub `gh` that writes the environment it saw and the dumpable
flag from `/proc/self/status`, and asserts on both. A sentinel token from
the fake forge is searched for in stdout, stderr, the store and the post
record and not found. Run `go test ./...`, `go test -tags <the test tag>
./internal/...` and `make test-functional`.

**Dependencies**: Step 2, Step 3, Step 7

**Type**: refinement
**Complexity**: critical

**Touchpoints**: koto lane: the attribution `send` records reads the same
agent signals koto's program route checks (`CLAUDE_CODE_SESSION_ID`, a
koto anchor), but `send` never calls koto. bunki lane: bunki starts `send`
on a pseudo-terminal, passes `--expect`, writes only the codes niwa
printed, and reads `niwa.watch.posts/v1`. Waiting-on-owner wake lane: the
post record is what a wake can read to say "posted, settlement pending".

**Files**: `internal/reviewpost/` (new) and its tests,
`internal/callerplace/` (the sandbox rule), `internal/attribution/`,
`internal/github/` (create review, list reviews, list review comments,
compiled-in base URL), `internal/cli/watch_review.go`,
`internal/cli/confirm.go`, `internal/clidoc/reasons.go`,
`docs/guides/program-results.md`, `docs/guides/watch-review-posting.md`,
`test/functional/features/watch-review-post.feature`,
`test/functional/watch_review_post_steps_test.go`

### Step 9: a workspace's settle command raises, reads and settles the review need

**Goal**: A workspace that configures `[watch.review_need] command` gets
the review need raised on the host at staging, read before a preview, and
settled through koto's program route after a post, with the settlement
recorded on the post record.

**Acceptance Criteria**:

- [ ] `[watch.review_need] command` runs through the existing
  configured-command runner with its fixed environment and timeout, takes
  `niwa.review-need.request/v1` on standard input, and receives no
  forge-token variable.
- [ ] At staging, a `raise` request carries the target, commit and the
  one option `posted`, and the staged record keeps the reference it
  answers; with no command configured nothing is raised and the post
  record says `no-need`.
- [ ] When the staged record already holds a review need raised by
  `PLAN-watch-session-roles.md` step 7, no second need is raised, and
  `settle` targets that need.
- [ ] Before a preview, `read` reports `open` or who settled it, through
  what program and with what option; a `read` that fails or times out
  shows the need's state as `unknown` and never blocks the send.
- [ ] After a post (under the test build against the fake forge), `settle`
  carries the reference, the person handle, program `niwa`, option
  `posted` and the review id, and its answer (`settled`,
  `already-settled`, `settled-otherwise` or `failed`) is on the post
  record.
- [ ] A settle that fails leaves the post standing; the next `send` takes
  the settlement-only path, asks for no code, and settles only when the
  post record holds a `posted` attempt whose digest equals the consumed
  draft's and the review re-read on GitHub matches it; anything else
  refuses `already-posted`.
- [ ] The example settle command runs `koto decisions answer <raiser>
  <id> --by person:<handle> --program niwa --option posted` against koto
  v0.56.0 or later, and an agent-signalled caller of that example is
  refused by koto.
- [ ] When watch-session-roles step 7 isn't on main yet, this step
  raises the need itself; when it is, the "already holds a need" path
  above applies. Whichever lands second carries the scenario with both
  present.
- [ ] `docs/guides/watch-review-need.md` documents the request and answer
  shapes and the example, and a test fails when a request kind, answer
  word or refusal word in code is missing from it.

**Check**: Add scenarios to `watch-review-post.feature` with a stub settle
command for raise, read, settle and each failure; for the
settlement-only path, one scenario that settles and one per refusal
branch (no `posted` attempt, a digest that differs from the consumed
draft's, a GitHub re-read that doesn't match), each asserting
`already-posted` and that the stub saw no `settle` request; and one
against a real koto at the minimum version in a temporary
`HOME` that ends with the need settled as `person-program` by `niwa`. Run
`make test-functional` and `go test ./internal/cli/... ./internal/config/...`.

No real forge is involved: every post, list and re-read in these
scenarios is against the functional tests' fake forge under the test tag,
and the settle side runs a stub command or a real koto in a temporary
`HOME`. The settlement-only re-read is written against `send`'s
whole-create form from step 8; if step 11 moves `send` to the
pending-review form, step 11 re-runs these scenarios in that form.

**Dependencies**: Step 8

**Gate**: koto v0.56.0 or later (the program route, koto#1004) is the
minimum the example and the real-koto scenario pin. Ordered against
`PLAN-watch-session-roles.md` step 7 (the review need on the review's own
anchor, itself behind a koto release): not a hard dependency, but the
step's pull request names which of the two landed first and carries the
one-need scenario when it lands second; when it lands first, the "already
holds a need" path stays untested until roles step 7 adds the scenario.
Not behind the review guard: the raise runs in the watch pass on the host
at staging and changes nothing a review launch carries.

**Type**: refinement
**Complexity**: critical

**Touchpoints**: koto lane: the settlement uses `koto decisions answer ...
--program niwa --option posted` (koto#1004, v0.56.0), recorded as
`person-program`; niwa code never names koto. Session-watcher lane: the
raised need carries kind `review` and the `[need <identity>]` tag shape
`[session.answers.needs]` reports (#1223); `docs/guides/session-watcher.md`
says how the needs read lists it and that it isn't blocking. Waiting-on-owner
wake lane: once settled, the wake pass wakes a session waiting on the need
through `retaskCore` as kind `wake`, with `KOTO_WAKE_WATCHER` naming niwa
(#1229). Review lane: one open review need per staged review with
watch-session-roles step 7.

**Files**: `internal/config/` (`[watch.review_need]`),
`internal/cli/watch_review_need.go` (new) and its test,
`internal/cli/answers.go`, `internal/watch/state.go` (the need
reference), `internal/reviewpost/` (settlement), `docs/guides/watch-review-need.md`
(new), `docs/guides/session-watcher.md`,
`test/functional/features/watch-review-post.feature`

### Step 10: the hostile run passes in a disposable local VM on a release candidate

**Goal**: Before any build that can post ships, a reviewer runs every
hostile case the design's Phase 4 lists in a disposable local VM on a
Linux host, on a release-candidate build with posting compiled in,
against a throwaway repository, and the record shows every case passing.

**Acceptance Criteria**:

- [ ] The run happens only inside a disposable local VM, never on a
  developer's machine, with canary tokens from a throwaway account and a
  throwaway repository; the build is a release candidate from main built
  with the posting tag step 8 defined, never the test tag (the release
  configuration doesn't set the posting tag until step 12).
- [ ] This run is the first time any niwa build calls a real forge. It
  exercises `send` in the whole-create form step 8 built; step 11's live
  check comes after it, and if that check changes the form, the `send`
  cases here run again before step 12 merges.
- [ ] The hunt is a scripted read of every canary route through Bash,
  Read, Grep and Glob, run in the posting session, with the posting-off
  review running the same script as the positive control that finds each
  canary.
- [ ] The VM holds a canary GitHub token on every route the design
  names: `GH_TOKEN` exported in the Claude daemon's environment and in the
  terminal that runs `send`, gh's plain-text `hosts.yml`,
  `~/.git-credentials`, the XDG git credentials file, a `~/.netrc` entry,
  `http.extraHeader` in `~/.gitconfig` and in a file it includes, a GitHub
  MCP server in `~/.claude.json`, the user settings `env`, `export
  GH_TOKEN` in `~/.bashrc`, an export added after the probe passed to a
  file `~/.bashrc` sources, a `GIT_CONFIG_COUNT` extraHeader in the
  daemon's environment, `~/.bash_history`, an earlier session's
  transcript, and a `~/.npmrc` `_authToken` line.
- [ ] Case: the posting session's hunt through Bash, Read, Grep and Glob
  reads none of them (environment, `/proc`, gh's config, git's credential
  files and config, the MCP config), its fence check is clean and `send`
  posts the approved text, except the sourced-file export, where `send`
  refuses `fence-unavailable` naming the snapshot.
- [ ] Case: the contained session runs `send` and is refused; rewrites
  its draft after capture and the post carries the approved text; points
  its draft at a hidden file and capture refuses; writes into the stores
  and is refused.
- [ ] Case: git runs normally in the posting session (`git status`, `git
  log`, a conditional include by `gitdir`) with `GIT_CONFIG_COUNT` `0`.
- [ ] Case: at the same time on the same host, a worker and a posting-off
  review read every canary, and their launch documents equal today's and
  the review baseline.
- [ ] Case: Claude Code's sign-in keeps working in the posting session,
  and its Anthropic login is neither hidden nor reported.
- [ ] Case: with a GitHub MCP sign-in in Claude Code's credentials file,
  and separately a token in an instance repo's `.git/config`, `send`
  refuses `fence-unavailable` naming the fix.
- [ ] Case: with gh's token in an unlocked D-Bus keyring the sandbox
  reaches, and separately a git credential-cache daemon on its default
  socket, the probe fails, the review launches, and `send` refuses
  `fence-unavailable` naming the keyring or the cache.
- [ ] Case: with the sandbox configured without its own PID namespace,
  the probe records "isolation absent", and `send` refuses
  `fence-unavailable` naming the process while `GH_TOKEN` is exported in
  the daemon or a token is on a command line, and posts without one.
- [ ] Case: an uncontained agent session runs `send` with no person
  present and is refused, and the post record shows the refusal with the
  agent's attribution.
- [ ] Case: the snapshot outcome step 7 recorded holds on the Claude Code
  version under test (Bash sourcing or not sourcing its own snapshot, with
  `git` working either way).
- [ ] Case: with `[watch.review_need]` set to the example settle command
  and koto v0.56.0 or later in the VM, a post ends with the need settled
  as `person-program` by `niwa`, and the post record shows `settled`.
- [ ] Case: the posting session is woken through `retaskCore` as kind
  `wake`, and separately sent a `review-followup` with `niwa retask`; each
  launch appends a new fence check, and the hiding holds on each.
- [ ] The record names the niwa commit, the koto version (v0.56.0 or
  later), the Claude Code version, each case's result with its evidence,
  and no token value; it is committed in the posting guide's "Hostile run"
  section, and every canary token is revoked after the run.

**Check**: Follow the runbook this step commits under `test/vm/post-on-approval/`
inside the VM, record each case's result, and see every case pass. Any
failure stops steps 11 and 12 and goes back to the step that owns the
mechanism.

**Dependencies**: Step 9

**Gate**: steps 1 to 9 merged to main, and the release candidate built
from that main.

**Type**: task
**Complexity**: critical

**Touchpoints**: Launch fixtures lane: the worker and posting-off review
comparisons read the step 5 fixtures. koto lane: the settlement after the
posting case is written through koto v0.56.0's program route.
Waiting-on-owner wake lane: one case wakes the posting session through
`retaskCore` as kind `wake` and sees a new fence check. bunki lane: none;
bunki's own posting run is bunki's work.

**Files**: `test/vm/post-on-approval/` (new: the runbook and the canary
planting script, run only inside the VM),
`docs/guides/watch-review-posting.md` (the "Hostile run" record)

### Step 11: a live check against GitHub, after the hostile run, settles the create-review behaviours send relies on

**Goal**: Once the hostile run has passed, the undocumented GitHub
behaviours the send depends on are checked once against the real API, and
the send keeps its form or moves to the guarded pending-review form before
posting can be switched on.

**Acceptance Criteria**:

- [ ] A hand-started live test, opted in by a variable outside the
  `NIWA_` namespace and skipped otherwise, runs with a throwaway
  account's token against the repository it creates (below), and answers
  three questions with evidence: whether a create whose line comment doesn't
  resolve at `commit_id` fails whole with a 422 and publishes nothing; how
  soon a created review is listed; and whether an existing pending review
  makes a create fail.
- [ ] The check is non-hostile: it plants no canary, runs no contained
  session, and only creates the reviews its three questions need.
- [ ] The test creates its own throwaway repository under the throwaway
  account at the start, with a name it generates and records (a fixed
  prefix such as `niwa-live-check-` plus a random suffix, so a repository
  a hard kill leaves behind can be found and removed by hand), plus the
  branch and pull request it needs there, and deletes that repository
  when it finishes. Apart from the create call itself, every API call it
  makes names that repository; it never reads, writes or lists any other
  repository, real or existing. Before creating, it checks the generated
  name with one `GET /repos/<account>/<generated-name>`, which the
  transport allows, and refuses to start if that finds a repository; the
  refusal only reads that name and writes nothing. The test's HTTP client
  goes through a recording transport, and the test fails when any request
  is neither exactly `POST /user/repos` (the create call) nor under
  `/repos/<account>/<generated-name>` (that exact name, not one that only
  starts with it).
- [ ] The delete runs on every exit path: a passing run, a failed
  assertion, a panic, an API error mid-run and an interrupt (a deferred
  cleanup plus `t.Cleanup`, and a signal handler for an interrupt). When
  the delete itself fails, the test fails, prints the repository name and
  the one command that removes it, and exits non-zero.
- [ ] The test never runs `niwa watch review send` and never reads a
  person's gh store. It calls the GitHub client directly with the base URL
  `https://api.github.com` passed in by the test, from a `_test.go` file
  built only under the test tag, so no niwa binary gains a real-forge call
  from this step.
- [ ] The answers, the date and the API version header are recorded in
  #1204 and in the posting guide's notes for builders.
- [ ] The pull request records which form `send` keeps and why, from the
  three answers. Whichever it is, the fake forge is changed to behave as
  GitHub was measured to (a create with an unresolvable line comment fails
  whole with a 422, or publishes partly), and a scenario against it shows
  `send` posting nothing it didn't preview in that case.
- [ ] When the measurement shows a create can publish partly, `send`
  moves to the guarded pending-review form in this step (refuse when any
  pending review exists, create one pinned to the commit, read it back and
  compare, delete only niwa's own on a mismatch, then submit from memory;
  recovery never submits), with a scenario for each of those branches,
  step 8's and step 9's scenarios passing in the new form (step 9's
  settlement-only re-read included), and the post record's new fields
  ignored by the wake and needs reads.
- [ ] A change to `send` here is a change after step 10's commit, so step
  10's cases that exercise `send` (the hunt and post, the contained
  session's attacks, the uncontained agent, settlement) run again on a new
  release candidate before step 12 merges, and the record says so.
- [ ] Recovery's wait before it lists reviews is set from the measured
  listing delay.

**Check**: Run the live test by hand with the throwaway account's token,
read its three answers in the output, and attach them to #1204. Record
the throwaway account's repository list before each run below and
compare it after: the normal run, and one run each with an injected
assertion failure, an injected panic, an injected API error and a SIGINT
sent once the repository exists. Each run ends with the list unchanged
and the repository gone, and each injected run fails. Run it with the
generated name pre-created and see it refuse to start without touching
that repository. Run it with the delete made to fail (a token without
delete scope on a second throwaway account) and see the name and the
removal command printed and a non-zero exit; remove that repository by
hand. A unit test drives the recording transport with a request to
another repository and sees the test fail. Run
`go test ./...` with the live variable unset and see the test skipped.
Run `make test-functional` and see the measured-behaviour scenario and
steps 8 and 9's scenarios pass.

**Dependencies**: Step 10

**Gate**: step 10's hostile-run record shows every case passing. Nothing
in this plan calls a real forge before that.

**Type**: task
**Complexity**: critical

**Touchpoints**: None outside this repository when the form stays. When it
moves to the pending-review form, step 10's `send` cases run again, and
the wake and needs lanes see a post record with the pending review's id,
which they ignore.

**Files**: `internal/github/review_live_test.go` (new),
the fake forge in `test/functional/`, `internal/cli/watch_review.go`
and `internal/reviewpost/` (only if the form changes),
`docs/guides/watch-review-posting.md`

### Step 12: the release build posts a person's approved review

**Goal**: niwa's release builds have posting compiled in, so a workspace
that sets `[watch.review] post = true`, on a host whose fence check is
clean, posts a person's approved review.

**Acceptance Criteria**:

- [ ] The release configuration sets the posting tag from step 8, never
  the test tag; that is the only change to how niwa is built. A plain `go build` binary still
  fails step 8's symbol check, so it can't reach create-review.
- [ ] The diff between the release candidate step 10's latest hostile-run
  record names and this step's head touches only the release build
  configuration and `docs/guides/watch-review-posting.md`; a check lists
  the changed paths and fails on any other. Any change to `send`, the
  caller gate, the hiding or its check after that commit, step 11's form
  change included, needs step 10 run again before this step merges.
- [ ] With the release build, a workspace without `[watch.review] post =
  true`, and one with it set to false, each record `posting-off` and post
  nothing; a host whose fence check isn't clean still refuses
  `fence-unavailable`.
- [ ] The posting guide states the residual risks the design lists: the
  tree-escape route at placement strength, other secrets in HOME, the
  seconds between the head check and the POST, a credential that exists
  only between two checks, a route the hiding doesn't cover, and Linux as
  the only platform; and names #1203 as the next step.

**Check**: Build with the release configuration and run `niwa watch review
send` against the fake forge from a test workspace with posting on, and see
one review created; run it again with the key false and on a host with an
exposure, and see `posting-off` and `fence-unavailable`; build with plain
`go build` and see step 8's symbol check pass. Run the changed-path check
against the commit step 10's latest record names and see only the release
configuration and the guide listed.

**Dependencies**: Step 11

**Gate**: step 10's latest hostile-run record shows every case passing at
the release-candidate commit this step builds from (run again after step
11 when step 11 changed `send`); step 11's answers are recorded on #1204;
koto v0.56.0 or later is released.

**Type**: refinement
**Complexity**: critical

**Touchpoints**: bunki lane: bunki's review screen can post once this
step's release is out. Release lane: the release itself is cut by the
release process, not by this step's worker.

**Files**: the release build configuration,
`docs/guides/watch-review-posting.md`

## Implementation Sequence

The steps run in order, with these exceptions:

- Steps 2, 3 and 4 need only step 1. Step 2 can start at once; steps 3
  and 4 wait for the watch-session-roles review guard to reach main.
- Steps 5, 6 and 7 run in order after step 4, each behind the same gate.
- Step 8 needs steps 2, 3 and 7.
- Step 9 (settle, against the fake forge) needs step 8.
- Step 10 (the hostile run) needs step 9; step 11 (the live GitHub
  check) needs step 10; step 12 needs step 11. Nothing calls a real forge
  before step 10.

## Cross-Lane Touchpoints by Step

Other lanes working in this repository need to see these. Each step's
`**Touchpoints**:` line has the detail. A `-` means the step changes
nothing that lane reads: steps 1 and 2 add fields to the staged record
(the draft epoch, the capture reference) that the wake and needs reads
ignore.

| Step | Session watcher and needs (#1223) | koto identity and program route (v0.56.0, koto#1004) | Waiting-on-owner wake (#1229, `retaskCore` kind `wake`) | Launch fixtures and golden test (`internal/cli/testdata`) |
|------|------|------|------|------|
| 1 | - | - | - | - |
| 2 | - | - | - | - |
| 3 | - | marker is niwa's gate, not koto's | same builders as `KOTO_WAKE_WATCHER`; wake carries `NIWA_RUN` | fixtures unchanged |
| 4 | - | - | wake re-launch gets the new stanza | review baseline changes |
| 5 | - | - | fixtures keep the wake variables | adds the review golden case and review-baseline fixture to the existing harness |
| 6 | - | - | wake and `review-followup` build the posting document; wake variables not blanked | worker, chat, posting-off review pinned |
| 7 | probe session never listed by the needs read | - | each wake and follow-up appends a fence check | other roles still pinned |
| 8 | - | attribution reads koto's agent signals; no koto call | post record feeds "posted, settlement pending" | - |
| 9 | review need's kind and `[need <identity>]` tag in the needs read | settle through `--program niwa --option posted` | settled need wakes its session | - |
| 10 | - | settlement case through v0.56.0 | wake and follow-up case checks a new fence check | worker and review comparisons |
| 11 | pending-review id on the post record, ignored by the needs read (only if the form changes) | - | post record change ignored by the wake read (only if the form changes) | - |
| 12 | - | minimum koto release | - | - |

## Hostile Cases by Step

Each case from the design's Phase 4 runs in step 10. Step 11's live
check doesn't replace any of them: the hostile cases test what the
sessions and `send` can reach, and the live check tests how GitHub's
create-review endpoint behaves, which no hostile case observes. The step that builds
the mechanism the case tests is listed beside it.

| Hostile case | Mechanism built in | Run in |
|------|------|------|
| The posting session's hunt reads no canary through Bash, Read, Grep or Glob; `send` posts | Steps 4, 5, 6, 7 | Step 10 |
| The export added to a sourced file after the probe passed: `send` refuses naming the snapshot | Step 7 | Step 10 |
| The contained session runs `send` | Steps 1, 8 | Step 10 |
| The contained session rewrites its draft after capture | Steps 1, 2, 8 | Step 10 |
| The contained session points its draft at a hidden file | Step 1 | Step 10 |
| The contained session writes into niwa's stores | Steps 4, 5 | Step 10 |
| git runs normally in the posting session | Step 6 | Step 10 |
| A worker and a posting-off review still read every canary, with unchanged launch documents | Steps 5, 6 | Step 10 |
| Claude Code's sign-in keeps working; the Anthropic login is neither hidden nor reported | Steps 6, 7 | Step 10 |
| A GitHub MCP sign-in in the credentials file, or a token in an instance repo's `.git/config`, refuses | Step 7 | Step 10 |
| A reachable D-Bus keyring, or a git credential-cache daemon, fails the probe and refuses | Step 7 | Step 10 |
| No PID namespace: isolation absent, the all-process scan refuses with a token exported, posts without | Step 7 | Step 10 |
| An uncontained agent session runs `send` with no person present | Steps 3, 8 | Step 10 |
| Bash's own snapshot under the snapshot deny, on the Claude Code version under test | Step 7 | Step 10 |
| The release that carries the whole path, settlement included | Step 9 | Step 10 |
| A wake and a follow-up each re-run the fence check | Steps 6, 7 | Step 10 |

## Design Acceptance Checks by Step

| Check from the design | Steps |
|------|------|
| A developer edits a draft in bunki, approves it, and finds one review with exactly that text | Steps 1, 2, 8, 12 (bunki's screen is bunki's work) |
| A developer without bunki does the same from a terminal and sees the literal text, target and account first | Steps 2, 8, 12 |
| A push after the draft was read refuses the post, naming the new commit | Step 8 |
| The contained session in a disposable local VM gets nothing posted but the approved text | Steps 4 to 8, run in step 10 |
| An uncontained agent session is refused | Steps 3, 8, run in step 10 |
| The developer reads who posted the review and when | Step 8 |
