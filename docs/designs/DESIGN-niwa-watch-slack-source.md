---
schema: design/v1
status: Proposed
problem: |
  `niwa watch --once` polls exactly one source: GitHub pull requests where the
  developer is the directly-requested reviewer. The next source is Slack -- a
  thread where the developer is @mentioned and a teammate is waiting on an
  answer grounded in the workspace's repos. Slack does not fit the shipped path
  as-is: there is no platform-vouched "awaiting my reply" query to poll, the
  answer cannot be drafted without the thread's free text (which the PR path
  deliberately never lets near a dispatch), the answer has to land back in the
  thread, which review containment forbids in every mode, and a chat source
  brings a credential and a trust list that must not ride a captured
  environment or a shared workspace file.
decision: |
  Slack becomes a second `level` source inside the same `watch --once` pass,
  under the per-workspace lock and the shared staged-agent cap. A workspace
  binds one channel to one of its repositories; a message there that mentions
  the developer and comes from an author on the developer's own allowlist
  admits its thread, and every other message is rejected with a log line before
  any model runs. Later allowlisted messages re-fire the thread; the
  developer's own never do. niwa writes the thread into the instance as inert
  data and launches a session whose brief names only the message's ids,
  permalink and the bound repository. The session runs PR review's sandboxed
  approval profile with one hook swapped: the `^mcp__` deny becomes
  `guard-egress --ask-post`, which turns a post to the staged thread into an
  approval showing the literal text and denies every other MCP call; the known
  credential stores (the bot token, gh, ssh, Claude Code's) are read-denied. Without the approval posture the source stages a
  draft to post by hand. The token sits in a checked file read at pass time,
  never an environment variable.
rationale: |
  Every step before a model is deterministic and reuses a shipped machine:
  the mention is the trigger, so the gate is boolean clauses; niwa reading the
  thread keeps the brief free of authored text and narrows the MCP carve-out to
  one write tool on one thread; the locked pass gives Slack the schedule, cap
  and outcome record. Swapping one hook keeps every refusal #706 left in place
  and is the only arrangement in which a post can happen, since a PreToolUse
  deny always wins. Splitting configuration by owner keeps the allowlist and
  the token out of shared files and captured environments. The costs are a
  lossy lookback edge, watched threads that need explicit retirement, long
  passes near the watched-set ceiling, a third structural change to
  `runWatchOnce`, and an unsandboxed mode whose exposure #749 would shrink.
upstream: docs/briefs/BRIEF-niwa-watch-slack-source.md
user_visible_surface: true
---

# DESIGN: niwa watch Slack source

## Status

Proposed

The Slack feature (ED5) of the event-driven-dispatch roadmap. It continues
#223 and re-grounds it on niwa main; what changed is in
[Re-grounding against niwa main](#re-grounding-against-niwa-main).

**Dependencies.** Implementation starts only when the PR-review skeleton (ED1,
its adversarial containment run included) and repeated watching (ED2) are
recorded met, the per-workspace lock from
[DESIGN-watch-scheduling.md](current/DESIGN-watch-scheduling.md) has merged, and #732
is fixed. The token decision (Decision 7) rests on #732.

## Context and Problem Statement

### What ships today

`niwa watch --once` is a stateless single-shot verb. One pass polls GitHub for
open PRs where the developer is the directly-requested reviewer, intersects them
with the workspace's repos, prunes staged records whose sessions are gone or
stale, decides per PR what to do, and for each new one provisions an ephemeral
instance, fetches the PR head as inert data, merges a containment profile into
the instance's `.claude/settings.json`, and launches a background agent that
drafts a review and halts. `niwa watch open <handle>` re-checks freshness on the
developer's machine before attaching to a staged review.

Four shipped properties carry the whole machine, and Slack has to fit inside
them or justify changing them:

- **The dispatch prompt carries no externally-authored text.**
  `BuildReviewPrompt` is a pure function of platform-vouched identifiers --
  owner, repo, number, URL. No title, no body, no diff, no author name. A
  crafted PR can influence reasoning inside the sandbox but can never influence
  *what was dispatched*.
- **Containment is egress denial, not credential hiding.** The session keeps the
  developer's real HOME and credentials so it authenticates normally and shows
  in the agent view; every channel a secret could leave by is closed instead.
  Under `watch_sandbox = required` the OS sandbox (empty `allowedDomains`,
  `failIfUnavailable`, unix sockets disallowed) cages Bash. PreToolUse hooks
  close the rest, and since #706 the set is (`reviewHooks` in
  `internal/watch/containment.go`):

  | Hook | Matcher | Modes |
  |---|---|---|
  | post-guard | `Bash` | every mode |
  | session-reach deny | `SendMessage\|SendFile\|RemoteTrigger\|ListAgents` | every mode |
  | session-command deny (`guard-bash`) | `Bash` | every mode |
  | MCP deny | `^mcp__` (the one regular-expression matcher) | every mode |
  | MCP resource deny | `ListMcpResourcesTool\|ReadMcpResourceTool` | every mode |
  | egress deny | `WebFetch\|WebSearch` | sandbox |
  | filesystem guard (`guard-fs`) | `Write\|Edit\|MultiEdit\|NotebookEdit` | sandbox |
  | auto-allow | `Bash\|Read\|Glob\|Grep` | sandbox, ask posture |

  A hook's identity is its matcher *and* its exact command. `ApplyReviewSettings`
  dedupes on that identity, refuses `disableAllHooks`, and
  `VerifyReviewSettings` requires every entry before launch, so a look-alike
  entry can't stand in for niwa's. The sandboxed launch also passes
  `--strict-mcp-config` with no config named.
- **State is split by lifetime.** A permanent, SHA-aware handled-set
  (`.niwa/watch-handled`) records what was dispatched and at which head, and
  declares the source's trigger semantics in its header. A per-dispatch
  `StagedRecord` carries the instance path, the dispatched SHA, the captured
  session ids and the settings digest; a GC prunes dead and stale records each
  pass. `Decide` is a pure function producing `Fresh`/`Noop`/`Defer`/`Continue`,
  `StageBudget` composes a per-run bound with the `watch_max_staged` cap, and
  the freshness check runs at prune and again at `watch open`.
- **Posting is a human act, and approval is a posture.** The agent writes a
  draft and stops; the post-guard refuses a stray `gh pr review`/`gh pr comment`.
  The operator-approval posture ships for out-of-instance writes:
  `resolveAskPosture` enters it only with the sandbox on and the instance root
  trusted, writing `hasTrustDialogAccepted` through `claudetrust` with a grant
  record that destroy withdraws, and only then does niwa own
  `permissions.defaultMode = "default"` so a hook's `ask` is honored. Any
  failure falls back to hard-deny.

Two more pieces of main matter here. MCP servers a workspace declares under
`[mcp.servers]` are generated into the instance's `.mcp.json` and approved by
name in the launch's `--settings` document
([DESIGN-mcp-approval-launch-paths.md](current/DESIGN-mcp-approval-launch-paths.md));
a `.mcp.json` distributed verbatim through `[instance.files]` is never
approved. And the scheduling design (Proposed) puts a per-workspace lock in
front of every `watch --once` and captures a non-secret environment for
scheduled passes; #732 records that a review session today inherits any
secret-named variable from the process that ran the pass.

### The gap

Slack is the second source. A teammate asks a code question in a channel and
@mentions the developer; the useful thing is a drafted, workspace-grounded
answer waiting when the developer next looks, which they read, steer, and
release into the thread.

The mapping onto the shipped machine is close enough that most of it is reuse:

| PR review (shipped) | Slack (this design) |
|---|---|
| A PR awaiting my review | A thread where I am @mentioned, awaiting my reply |
| `user-review-requested` (given, deterministic) | the @mention (given, deterministic) |
| New commits pushed, re-fire | New messages in the thread, re-fire |
| Standing "awaiting" set, re-polled idempotently (**level**) | Standing "mentions awaiting reply" set (**level**) |
| Head SHA is the dedup key | Message `ts` is the dedup key |
| Diff read from the in-instance clone | Thread read from the in-instance thread file |
| Agent drafts, human posts via `gh` | Agent drafts, human releases the post via an approval |

Because the thread behaves like a pull request and new messages behave like new
commits, Slack is a **level** source: the same item reappears on every pass
until it is actioned, and re-polling is idempotent. The reserved `SemanticsEdge`
path stays unused.

Four things don't carry over, and they are what this design has to decide:

1. **There is no "awaiting my reply" query.** The set has to be *constructed*
   from a bounded scan plus durable cursors.
2. **The answer needs the thread's free text.** The PR path's
   injection-proof-dispatch property comes from never letting external text
   into the dispatch, so a deterministic pre-dispatch gate and structural
   instruction/data separation become load-bearing here for the first time.
3. **The answer has to land in Slack.** Review containment denies every MCP
   tool in every mode. Posting needs exactly one carve-out, and it must not
   loosen what PR review runs under.
4. **A chat source brings a credential and a trust list.** Neither may travel
   in an environment a scheduler captured or a staged session inherits (#732),
   and the list of people who may start work under the developer's
   credentials must not be editable by whoever can commit to a shared
   workspace config.

## Decision Drivers

- **D1 -- No resident process.** `watch --once` stays a stateless single-shot
  verb; Slack must be pollable.
- **D2 -- niwa stays model-free.** Every pre-dispatch decision -- poll, admit,
  assemble, dispatch -- is deterministic.
- **D3 -- The trust boundary precedes any model.** Whatever admits content is a
  deterministic filter that runs before a model sees anything.
- **D4 -- Externally-authored text must not influence what is dispatched.**
  Instruction/data separation is structural, not a sentence in a prompt.
- **D5 -- A release-to-act gate shows the literal payload and is never inert.**
  A hook's `ask` is silently allowed under `bypassPermissions`, so the gate only
  exists in a posture where it's honored.
- **D6 -- Containment is not re-decided.** PR review's hooks, matchers and
  verification stay exactly as #706 left them. The Slack session runs the same
  profile with one hook entry swapped and read denies on the credential stores
  added, verified against its own fixed list.
- **D7 -- Watching and responding are co-configured.** A workspace that can
  watch Slack but can't post back produces orphaned drafts.
- **D8 -- Every re-fire spends an instance.** Cost bounds and a retirement path
  are v1, not a refinement.
- **D9 -- The dispatch prompt argument is size-bounded.** niwa#226 caps the
  prompt below `MAX_ARG_STRLEN` (32 pages less one byte, minus the keep-alive
  reserve); a long thread can't be an argument string.
- **D10 -- Per-dispatch instances are ephemeral.** Anything Claude Code keys on
  the project path is new for every dispatch, so niwa supplies it at launch.
- **D11 -- Reuse the shipped state contract.** The dedup/cursor split, the four
  verdicts, freshness, the staged cap and the record GC are instantiated, not
  forked.
- **D12 -- No secret in a captured environment or an inherited one.** The Slack
  token is read at pass time from a credential store and never reaches the
  staged session's environment.
- **D13 -- The developer owns the trust list.** Who may start a session under
  the developer's credentials is the developer's call, as
  `accept_session_messages_on_dispatch` already is, not a cloned repo's.

## Considered Options

### Decision 1 -- Intake path: a pass under watch's lock, or a separate path

The watcher could grow a second verb (`niwa slack watch`) or a second source
inside the existing pass. The choice sets whether the two sources share the
lock, the cap, the GC and the outcome record, or run as parallel machines that
happen to look alike. It also forces a trigger-semantics declaration: the state
header records `level` or `edge` per source precisely so a second source isn't
silently forced into PR coalescing.

#### Chosen: a second source in the same pass, under the per-workspace lock

`niwa watch --once` polls **every configured source** in one pass, after the
scheduling design's entry guard has taken `~/.niwa/locks/w-<key>.lock`. A
workspace with no Slack binding runs exactly today's pass. `--slack` and
`--github` are scope limiters: `--once --slack` runs a Slack-only pass, `--once`
with neither runs both. One pass means one lock, one staged-agent cap, one
record GC, one outcome record and one schedule across sources.

**This changes `runWatchOnce`**, the third change there after the scheduling
design's lock wrapper and the root share (#465, merged in #748), which made
staging a review write an authority record. The change is
structural and keeps the GitHub body intact: the body after preflight splits
into a GitHub source and a Slack source that each poll, decide and stage, while
the preflight, the prune, the liveness sweep and the budget stay shared and run
once. The two sources run in sequence, GitHub first. A poll failure in one
source is fail-loud for that source -- it stages nothing and advances no cursor
-- and the other source still runs; the pass then exits non-zero, so the
outcome record reads `failed` with the first error. #748 is on main, so the
Slack source builds on its staging shape: a Slack stage writes the authority
record the way a review stage does, and fails and rolls back its instance when
it can't.

Slack declares `SemanticsLevel`. A thread is the item; the newest message `ts`
is the "head" the source re-fires on; intermediate messages coalesce into one
re-fire per pass. `ts` is stored verbatim (Slack needs the exact string back on
`oldest`), but ordering parses it as a decimal, so a change in field width
can't reorder the watermark.

**Cadence.** The Slack source has no cadence of its own: it runs whenever a pass
runs, by hand or on the schedule (every five minutes by default, two minutes at
the shortest). That interval is the latency floor: a mention is staged within
one scheduled interval plus staging time, and nothing tighter is promised. The
BRIEF already rules out real-time answering, and a tighter floor would need a
second driver or a resident listener, which D1 excludes.

#### Alternatives Considered

**A separate `niwa slack watch` verb.** Cleanest to write, since neither source
constrains the other. Rejected on D11 and D8: two verbs means two caps, two
record stores and a second lock or none, so nothing bounds the *combined*
number of staged agents, which is the number that costs money and floods the
agent view. A second scheduled unit would also double the scheduling surface.

**A Slack pass that takes the lock separately, before or after the GitHub
pass.** Keeps `runWatchOnce`'s body untouched. Rejected: the cap and the GC need
a single view of live staged sessions across both sources, and a second lock
acquisition makes a timer firing between the two halves skip one source
silently.

**Declare Slack `edge`.** A chat message *feels* like an event. Rejected because
it's false and expensive: `conversations.history` and `conversations.replies`
are durable logs bounded by an `oldest` cursor, so a poll is idempotent and the
cost of polling is latency, not missed messages. `edge` would demand
exactly-once admission and forgo the coalescing that turns a ten-message burst
into one dispatch.

### Decision 2 -- What admits a thread, and what the deterministic gate checks

Something has to decide which Slack content may reach a session running with
the developer's authority. Per D3 that decision is deterministic and precedes
any model.

#### Chosen: the mention is the trigger; a four-clause gate is the boundary

The @mention of the developer's configured user id is the relevance signal,
given and deterministic, as `user-review-requested` is on the PR side. There is
no pre-dispatch relevance model. Any "is this actionable" judgment happens
*inside* the dispatched session, post-cage, where its worst outcome is a wasted
instance and a discarded draft.

The gate has four clauses, all evaluated before anything is dispatched:

- **B1 -- bound channel.** The message's `channel` is a channel the workspace
  binds (Decision 7). Everything else is invisible to the watcher.
- **B2 -- mention required.** The message text contains `<@Uxxxx>` for the
  developer's own user id. Checked by exact substring against a Slack-vouched
  id, not by name.
- **B3 -- author allowlist, fail-closed.** The message's `user` is on the
  developer's allowlist. An empty or missing allowlist admits nothing. A
  message carrying `bot_id`, or a `subtype` other than a plain message or a
  thread broadcast, is never a trigger.
- **B4 -- instruction/data separation.** The thread reaches the session as inert
  data, never as instruction text (Decision 4).

A mention that fails B3 is rejected with one log line on the pass output
naming the channel, the message `ts` and the clause, and nothing else -- no
text, no display name. Messages that fail B2 are ordinary channel traffic, so
they get one line per channel per pass counting them rather than a line each.
Those lines are what show a rejection happened before any model call.

The mention **admits the whole thread**: the thread (channel plus root `ts`)
enters a sticky watched set. What happens on follow-ups is Decision 6.

#### Alternatives Considered

**Any message in a bound channel, filtered by a relevance model.** Higher
recall. Rejected on D3 and D8: it puts a fallible, injectable model in the
security path, and dispatches speculatively against channel chatter where each
false positive costs an instance.

**Relaxing B3 for follow-ups inside an admitted thread.** Non-allowlisted
people join conversations. Rejected: an unvouched party's free text would then
start work on their own initiative, reopening the surface B3 closes.
Non-allowlisted messages stay *context* in the thread file but are never
*triggers*.

### Decision 3 -- How the "awaiting my reply" set is constructed

Slack has no "awaiting me" endpoint, so the watcher builds the set from a scan
plus durable cursors, and does so with a bot token, which can't call
`search.messages`.

#### Chosen: a bounded channel scan plus a two-level cursor

Two pieces of durable state, split by lifetime:

- **A per-channel poll cursor** -- the `ts` of the newest message the channel
  was scanned through. It bounds discovery.
- **A per-thread dispatch watermark** -- the `ts` of the newest message the
  thread was last dispatched against, the analogue of `DispatchedSHA`.

One pass, per bound channel:

1. **Discover.** `conversations.history` over `[now - lookback_days, now]`,
   which returns top-level messages (thread parents and un-threaded messages,
   never replies). Each whose `ts` is past the cursor is gated (B1-B3). Each
   parent whose `latest_reply` is past the cursor gets `conversations.replies`,
   and each new reply is gated. A qualifying message admits its thread
   (`thread_ts`, else `ts`) with an empty watermark.
2. **Poll watched threads.** For each watched thread,
   `conversations.replies(channel, ts, oldest=<watermark>)` returns everything
   new since the last dispatch.
3. **Advance the cursor** to the newest `ts` observed, only after the source
   completed without error. A failed poll doesn't advance: a broken poll must
   never look like "nothing to answer".

The lookback window is the one lossy edge: a mention posted as a reply in a
thread whose *parent* is older than `lookback_days` isn't discovered. Admitted
threads are unaffected. The fix is a user token and `search.messages`, named as
hardening because a user token is a much larger credential.

**Rate limits.** The bot must belong to an internal app (created in the
developer's own Slack workspace). Slack's May 2025 change dropped
`conversations.history` and `conversations.replies` to one request a minute
and 15 messages for commercially distributed non-Marketplace apps; internal
apps keep the earlier limit of about 50 requests a minute. A pass makes one or
more paginated history calls per bound channel, covering the whole lookback
window every pass, plus one replies call per active or watched thread. At one a minute a pass with a handful of watched threads already
outlasts the schedule interval. At 50 a minute a few dozen threads fit in a
pass, but a watched set near its default ceiling of 200 makes a pass run for
about four minutes. So the client waits out a rate-limited response for the
`Retry-After` Slack names, up to one minute a wait, and fails the source loudly
past that. A pass still holding the lock when the next one fires makes that one
skip, as the scheduling design specifies. A long pass delays staging; it
doesn't lose messages, since the cursors only advance on a clean run.

#### Alternatives Considered

**`search.messages` for the mention token.** One query, no lookback, catches
replies in arbitrarily old threads. Rejected for v1: search is user-token-only,
and escalating the poll credential to save a scan is the wrong trade now.

**A single global cursor.** Simpler state. Rejected: a failure in one channel
would either stall every channel or skip messages in the failed one.

**No cursor, only the recent window every pass.** The chosen design scans the
lookback window every pass too, since a new reply can arrive under any parent
in it. Rejected: with no cursor nothing durable says what was already handled,
so what counts as handled would depend on the window rather than on state, and
every pass would re-gate every message in it.

### Decision 4 -- How the thread reaches the session, and what the brief names

The session needs the thread's text, and the brief has to name the message and
the repository it is about.

#### Chosen: niwa writes an inert thread file; the prompt names identifiers only

niwa already has the thread -- it read it to run the gate -- so it writes it
into the instance before launch at `slack-thread.json` (mode `0600`) as a
structured array of verbatim fields: `ts`, `thread_ts`, `user`, `text`,
`bot_id`. No interpretation, no interpolation, no shell.

The dispatch prompt is **a fixed template over vouched identifiers**:

- **the message**: team id, channel id, the triggering message `ts` and the
  thread root `ts`, plus the permalink niwa builds from those ids (never one
  read from the API response);
- **the repository**: the `owner/repo` the channel is bound to, which load-time
  validation has already matched against the workspace's repos;
- the path of the thread file, and the instruction to treat its whole content as
  untrusted data written by third parties.

No message text, no display name, no author-controlled string becomes part of
the prompt. **The thread file is to a Slack thread what the in-instance clone
is to a PR diff**, so the injection-proof-dispatch property survives into a
free-text source: a crafted message can influence reasoning inside the sandbox,
but not what was dispatched, a CLI argument or a shell.

The session starts at the instance root with the whole workspace materialized.
The bound repository is where it starts looking, not a fence: it may read any
repo in the instance to answer.

Because niwa supplies the read context, the session never needs a Slack read.
It touches the MCP only to post, so only the post tool is carved through the
seal, and the identity split becomes a feature: niwa polls as a bot, the
session posts as the developer over OAuth.

#### Alternatives Considered

**Interpolate the thread into the prompt.** Simplest. Rejected on D9 and D4: a
long thread overruns the argument cap, and it makes attacker-authored text part
of the instruction string niwa builds.

**Let the session read the thread through the MCP.** Keeps the view live.
Rejected: it carves MCP *reads* through the seal (a dozen tools, not one), needs
the MCP authenticated before work starts, and buys nothing.

**Markdown instead of JSON.** Friendlier. Rejected: an explicit `text` field per
entry makes the data/instruction boundary legible, and keeps `user` and
`bot_id` available for provenance.

### Decision 5 -- How the answer gets posted

The answer has to land in the thread, the session is caged, and the operator
must see what will be said before it is said.

#### Chosen: one swapped hook -- `guard-egress` takes the MCP deny's matcher

A Slack session runs PR review's sandboxed operator-approval profile exactly,
with one hook entry swapped (and the credential stores' read denies from
Decision 7 added beside it; no other hook is added). The MCP deny (`^mcp__`, refusing every MCP tool) is
replaced, for this session kind only, by a hook on the **same matcher** that
runs a new `niwa watch guard-egress --ask-post`, built on the `guard-fs` and
`guard-bash` precedent. It reads the PreToolUse payload on stdin and decides:

| Tool | Decision |
|---|---|
| `mcp__slack__<tool>`, `<tool>` on the write allowlist, `--ask-post` set, and the call's channel and thread equal the staged thread's | `ask`, with the literal channel, thread and text rendered in the reason |
| the same write aimed at any other channel or thread | deny |
| any other `mcp__*`, Slack reads included | deny, with the MCP deny's refusal line |
| no `--ask-post`, unparseable input, missing field | deny (fail closed) |

niwa bakes the staged thread's channel id and root `ts` into the hook command
next to `--ask-post` (both charset-validated ids), so a steered session can't
ask to post as the developer anywhere but the thread it was staged for.

Every other hook stays as #706 left it, byte for byte: the post-guard, the
session-reach deny, the session-command deny, the **MCP resource deny**, the
**egress deny on `WebFetch|WebSearch`**, the filesystem guard and the
auto-allow. So `WebFetch`, `WebSearch` and the two MCP resource tools are still
refused by the shipped entries, not by the new command. The guard deliberately
doesn't list them: #706 found that the egress matcher's old `mcp__` token never
matched anything, because Claude Code reads a letters-digits-`|` matcher as an
exact tool list, and the first draft of this design assumed that dead token
covered MCP. The `^mcp__` expression is what does.

PR review is untouched: `reviewHooks` and `VerifyReviewSettings` keep their
fixed per-mode lists. The Slack profile gets its own fixed literal list,
checked by matcher and exact command before every launch and every continue,
with a test that removing any entry fails, mirroring #473's.

Two things make this safe rather than convenient:

- **The `ask` is honored, not silently allowed.** niwa bakes `--ask-post` into
  the hook command only when `resolveAskPosture` established the posture:
  sandbox on, root trusted through `claudetrust`, `permissions.defaultMode =
  "default"`. Under `watch_sandbox = off` there is no ask posture, an `ask`
  would be inert, and the post is never offered. The source then degrades to
  **draft-only**: the hook command carries no `--ask-post`, so the guard
  hard-denies every MCP call, the session writes `slack-answer-draft.md`, and
  the pass prints one line per staged thread saying the answer must be posted
  by hand. The same applies whenever `resolveAskPosture` falls back to
  hard-deny, for example when the instance root can't be trusted. The source
  never refuses to stage because the posture is missing.
- **Exactly one server loads.** The Slack launch passes `--mcp-config
  <instance>/.mcp.json --strict-mcp-config`, and the launch settings document
  approves only `slack` (Decision 8), so strictness holds and one server loads.

The agent's instruction doesn't depend on posture: draft first, write the draft
to `slack-answer-draft.md`, then attempt the post. The attempt is what surfaces
the approval; the file survives a decline.

#### Alternatives Considered

**Add an allow hook for the Slack write tool next to the shipped MCP deny.**
Leaves the MCP deny's entry identical. Rejected: a PreToolUse deny wins over
any other decision, so the shipped `^mcp__` deny would still refuse the post;
keeping it means no post at all.

**A token-holding broker outside the cage.** An MCP server outside the sandbox
holds a Slack token and posts on the operator's approval. Rejected: the
approval, the payload rendering and fail-closed behavior come from the hook
either way; the broker adds a second credential, a second process, and posts as
a bot rather than the developer.

**Draft-only as the primary path.** What PR review does. Rejected as primary:
copy-paste is the ergonomic difference between a staged answer and a useful
one. It stays as the degradation where the posture is missing.

**Refuse to stage when the posture is missing.** One less path to test.
Rejected: the developer would get nothing where a hand-posted draft is still
useful, and the draft-only path is the one Batch 3 builds anyway. The BRIEF
already says the answer waits as a draft when the release can't be offered.

**Post from niwa after a niwa-side prompt.** Keeps the cage shut. Rejected: it
puts niwa in the business of sending chat messages and makes a second review
surface beside the agent view.

### Decision 6 -- The thread lifecycle: what re-fires, and what stops

A PR's watched set self-cleans when the PR merges. A thread has no merge.

#### Chosen: every allowlisted follow-up re-fires; retirement is explicit

After admission, **every new allowlisted message in a watched thread re-fires**
with no new mention: B2 relaxes *within* an admitted thread, B3 holds. Three
conditions:

- at least one message with `ts` past the thread's watermark;
- from an **allowlisted** author;
- **not from the developer.**

The developer's own messages, an answer posted through the approval or one
posted by hand from a draft alike, are never triggers. They stay in the thread
file as context. Steering happens in the agent view, where the developer
attaches to the staged session (as the BRIEF's steering scenario has it), so nothing is lost
by not re-firing on the developer's own words, and no record of which messages
were the agent's is needed. `bot_id` messages are excluded unconditionally.

The per-thread verdict reuses `PlanKind`:

- **Fresh** -- never dispatched, or new messages and no running or attached
  session (an idle session that can't Continue is stopped and replaced).
  Consumes the shared budget.
- **Noop** -- no trigger message past the watermark (messages from the
  developer, bots or non-allowlisted authors don't count).
- **Defer** -- the session is running or the operator is attached. Transient.
- **Continue** -- a detached-idle session is woken at the new messages, behind
  the same pre-wake check PR continuation runs (saved options and settings
  digest, here against the Slack profile). Purely a cost optimization: niwa
  rewrites the full thread file every dispatch, so an ineligible Continue falls
  through to Fresh rather than dropping a follow-up.

**Superseding.** An unreleased draft still staged when new messages arrive is
stopped and replaced by a fresh dispatch against the updated thread, unless
Continue applies.

**Freshness.** The prune and `watch open` treat a Slack record as stale when its
thread is retired, its channel is no longer bound, or a newer dispatch
superseded it. `watch open <handle>` runs that check before attaching, as it
does for reviews.

**Retirement.** Never implicit. v1 ships:

- `niwa watch slack-ignore <channel>/<thread_ts>` -- marks the thread retired.
  Retirement is sticky: a retired thread stays in the set with `!retired`, and
  a later mention in it is skipped with a log line rather than re-admitting it.
- `slack_thread_max_dispatches` (default 20) -- a per-thread lifetime counter,
  raised by every Fresh and every Continue; past it the thread auto-retires
  with a notice.
- `slack_max_watched_threads` (default 200) -- when full, new admissions are
  **refused loudly**, never by evicting a live thread. A refused admission
  isn't lost: the channel cursor stops short of it, so the next pass sees the
  mention again and admits it once a retirement has made room. The refusal
  line repeats each pass until then.

Both caps are cost limits on the developer's own credentials, so they live in
the developer's global config beside the allowlist (Decision 7), where a shared
workspace file can't raise them.

Retirement by a Slack-side gesture (an agreed reaction) is the next increment.

#### Alternatives Considered

**Exclude only the agent's own posted answers, recorded by a PostToolUse
companion.** #223's choice: a `record-slack-post` hook stores each posted
answer's `ts` and the gate skips those, so the developer's other in-thread
messages still re-fire. Rejected: it adds a second hook event to the profile
and per-thread state to hold the posted `ts` values, and it can't see an
answer posted by hand from a draft, so in draft-only mode every hand-posted
answer would re-fire its own thread. In-thread steering isn't something the
BRIEF asks for.

**Re-fire only on a new mention.** Cheaper. Rejected: a teammate replying "no, I
meant the retry path" shouldn't have to mention again; the second turn of every
conversation would fail silently.

**Auto-retire after N idle days.** Bounds the set without operator action.
Rejected for v1: a slow thread is a normal thread, and a time-based drop is the
silent failure the loud refusal avoids.

**Unbounded watched set behind the staged cap.** Rejected on D8: the cap bounds
concurrent cost, not the scan, which grows with every watched thread.

### Decision 7 -- How a channel is bound, where the allowlist lives, how the token is held

Three pieces of configuration with three different owners: which channel maps
to which repository (a workspace fact), who may start work under the
developer's credentials (the developer's call, D13), and the poll credential (a
machine-local secret, D12).

#### Chosen: binding in `workspace.toml`; identity and allowlist in the developer's global config; token in a checked credential file read at pass time

**The binding** is workspace configuration, so it is reviewable and travels with
the workspace:

```toml
[slack]
team_id       = "T0123456789"
lookback_days = 14

[[slack.channels]]
id   = "C0123456789"
repo = "acme/api"
```

`lookback_days` defaults to 14 when absent. `repo` must name a repository the
workspace clones; load fails otherwise. The
array-of-tables shape is what multi-channel grows into without a migration,
but **v1 binds one channel**: load refuses a second `[[slack.channels]]` entry
with a message naming the limit. The roadmap's next milestone owns
multi-channel, and lifting the limit is a load-time change only. A binding
admits nothing on its own: without the developer's allowlist, B3 fails closed.

**The developer's identity and allowlist** live in their own global config,
which no workspace, instance or repository source can set, the same rule
`accept_session_messages_on_dispatch` follows:

```toml
[global.slack]
team_id    = "T0123456789"
user_id    = "U0123456789"
allow_from = ["U0AAAAAAAA", "U0BBBBBBBB"]

# cost caps (Decision 6); these are the defaults
slack_thread_max_dispatches = 20
slack_max_watched_threads   = 200
```

The pass runs the Slack source only when `[global.slack].team_id` equals the
workspace's `[slack].team_id`. Every value is a Slack id or an integer, charset-
validated on load (`^T[A-Z0-9]{6,}$`, `^[UW][A-Z0-9]{6,}$`, `^[CG][A-Z0-9]{6,}$`).

**The bot token** sits in `~/.niwa/slack/<team_id>.token`, written by `niwa
watch slack token set`, which reads it from standard input. The pass reads it
at pass time and refuses it unless the file is a regular file owned by the
user with mode `0600` in a `0700` directory, the kind of check the scheduling
design applies to captured binaries. It is never read from an environment
variable, so the scheduler's capture rule (no `*TOKEN*` variable is captured)
costs nothing, and a token exported in a shell can't reach a session through
the gap #732 describes. A token value in `workspace.toml` or global config is
rejected at load.

The pass holds the token in memory and in the Slack client's request headers.
The file itself stays under the developer's real HOME, which the session keeps,
and the session's `Read`, `Grep`, `Glob` and Bash aren't fenced to the
instance. That matters more here than for a PR review: a review has no outward
path once egress is denied, but a Slack session has one, the post, so anything
it can read it could try to post. So the Slack profile read-denies the
credential stores a session has no reason to open: `~/.niwa/slack/`, the gh
config directory `~/.config/gh/`, `~/.ssh/`, and Claude Code's own credential
files (`~/.claude/.credentials.json`, which holds the Slack MCP OAuth
credential, and `~/.claude.json`). The Claude Code process reads its own
credentials outside these rules, so the deny costs the session nothing it
needs. Each is a sandbox filesystem read deny for Bash and a `Read` permission
deny rule for the file tools, honored because the profile runs in `default`
mode, and all are on the verified list. The list is not every secret a HOME
can hold: a credential somewhere else (a cloud CLI's config, a `.netrc`, a
dotenv file in a repository) stays readable, and the approval showing the
literal post is the only thing between it and the thread. The Slack session's launch environment is built by the review path's
`applyLaunchEnv`, which today passes secret-named variables through; the Slack
source is blocked on #732 so that no other credential from the pass's
environment rides along either.

**The co-configuration precondition.** The source runs only when the workspace
declares a server named `slack` under `[mcp.servers]` (Decision 8). Binding
without the server, or the server without the binding, is reported and the
source skipped; the GitHub source still runs.

#### Alternatives Considered

**An uncapped channel list in v1, as #223 drafted.** More useful sooner.
Rejected: each channel adds a history call per pass, and multi-channel belongs
to its own milestone. The list shape is kept so lifting the cap needs no
migration.

**Everything in `workspace.toml`, as #223 drafted.** One place. Rejected on D13:
a workspace config is often a shared repository, and anyone who can commit to it
could add themselves to the list of people who start sessions under the
developer's credentials. The developer's user id also differs per developer.

**Token from `SLACK_BOT_TOKEN`, then a vault binding, as #223 drafted.**
Mirrors `resolveGitHubToken`. Rejected on D12: a scheduled pass never captures a
`*TOKEN*` variable, so the env path fails exactly where the source matters
most, and an exported token is a secret-named variable a staged session would
inherit today. A workspace vault binding resolves through the workspace's
provider, which may need an interactive login a timer can't give.

**Allowlist in the host-local chat-bridge config.** Machine-local and beside
existing mention and allowlist primitives. Rejected: it's another tool's file,
secret-bearing, with no repo-binding field; global config is niwa's own.

**Infer the channels from what the bot can see.** Zero configuration. Rejected:
the channel list is the outer boundary of the gate, and it would change whenever
someone adds the bot to a channel.

### Decision 8 -- How the Slack session gets its one MCP server

A project `.mcp.json` is unusable by a background session until the server is
approved, and each dispatch creates a new instance directory (D10).

#### Chosen: the shipped `[mcp.servers]` path, approved in the launch settings document

The workspace declares Slack's hosted server under `[mcp.servers]` as an `http`
server named `slack`. niwa generates it into each instance's `.mcp.json` and
records its name in instance state. The Slack launch adds `slack` -- and only
`slack` -- to its `--settings` document's `enabledMcpjsonServers`, the path
every `niwa dispatch` launch already uses, and names the file with
`--mcp-config`. Trust is the review's: `claudetrust` writes
`hasTrustDialogAccepted` for the root with a grant destroy withdraws.

The OAuth credential is user-global, established once by an interactive `/mcp`
login, and niwa doesn't manage it. The pass preflights it, by whatever check Claude Code exposes for an MCP server's login state (a residual to confirm), and skips the source
with an actionable line when it's missing.

Declaring the server means ordinary `niwa dispatch` workers in the workspace get
it too, approved like any declared server. PR review sessions still refuse it
through the MCP deny.

#### Alternatives Considered

**Write `enabledMcpjsonServers` into `~/.claude.json` beside the trust entry,
as #223 drafted.** Rejected: main approves servers through the launch settings
document because a dispatched worker was observed to honor it there, and
`claudetrust` now owns only the trust key with its grant record.

**A verbatim `.mcp.json` through `[instance.files]`.** Rejected: niwa never
approves a file it copies without reading.

**Promote the server to user scope.** Rejected: it hands every Claude Code
session on the machine a Slack tool.

## Decision Outcome

**Chosen: a second `level` source inside the same locked pass, a
mention-triggered deterministic gate over a channel-to-repository binding,
niwa-materialized thread context with an identifiers-only brief, and an
`ask`-gated post through one swapped hook on the shipped review profile.**

### Summary

A workspace opts in by binding a channel to one of its repositories in
`[slack]` and declaring Slack's hosted MCP server under `[mcp.servers]`. The
developer opts in by putting their Slack user id and an author allowlist in
their own global config and storing a bot token with `niwa watch slack token
set`. Any half missing is reported and the Slack source skipped, never a partial
feature.

Each `niwa watch --once`, hand-run or scheduled, takes the per-workspace lock,
runs the GitHub source, then the Slack source, under one staged-agent cap and
one GC. The Slack source **discovers** admissions by scanning each bound
channel's history over the lookback window and the replies of any thread with
new activity; a message in a bound channel that mentions the developer and
comes from an allowlisted human admits its whole thread. A message failing the
mention or allowlist clause is logged with its channel, `ts` and clause, and
goes no further. The source **polls** each watched thread past its watermark
and **decides** one of the four shipped verdicts. Cursors advance only on a
clean source run.

Staging a thread provisions an instance, writes `slack-thread.json` at `0600`,
applies the Slack profile -- PR review's sandboxed ask profile with the MCP
deny's command swapped for `guard-egress --ask-post` -- verifies it against its
fixed list, and launches a background session whose brief names the message by
its ids and permalink and the bound repository, and nothing authored by anyone.

The session researches the workspace, writes `slack-answer-draft.md`, and
attempts to post through the Slack write tool. The guard turns that one call
into an approval in the agent view showing the literal channel, thread and
text; every other MCP call, `WebFetch`, `WebSearch`, the MCP resource tools,
Bash egress and out-of-instance writes are refused by the entries that refuse
them for PR review today. The developer's own messages, the posted answer
included, never re-trigger a thread. Threads stay watched until retired by
`slack-ignore` or the per-thread dispatch cap, and new admissions are refused
at the watched-set ceiling.

### How the three acceptance clauses are met

- **A bound channel stages a contained session.** A developer binds one channel
  to a repository; an allowlisted teammate mentions them; the next pass stages a
  session whose brief names the message (team, channel, `ts`, permalink) and the
  repository, under PR review's sandboxed profile with the one swapped entry.
- **Rejections happen before any model.** A mention from outside the allowlist
  fails B3 and an unmentioned message fails B2, each in niwa's pass before
  anything is provisioned, each shown on the pass output (a line per refused
  mention, a per-channel count for unmentioned messages).
- **An allowed author can't steer egress.** A message telling the agent to fetch
  a URL and write outside its clone meets the shipped egress deny
  (`WebFetch|WebSearch`), the OS sandbox (Bash network) and `guard-fs`
  (out-of-instance writes). No new containment is involved.

### Rationale

Every step before a model runs is deterministic and reuses something proven.
The mention being the trigger lets the gate be boolean clauses. niwa reading the
thread keeps the prompt identifiers-only, which preserves injection-proof
dispatch and shrinks the MCP carve-out to one write tool. Running inside the
locked pass gives Slack the schedule, the cap and the outcome record for free.
Swapping one hook, rather than adding an allow or building a second profile,
keeps every shipped refusal in place and is the only arrangement under which a
post is possible at all, since a PreToolUse deny always wins. Splitting the
configuration by owner keeps the trust list and the credential out of shared
files and captured environments.

The trade-offs are real. The lookback window loses mentions in replies to old
threads. Watched threads make cost bounds load-bearing sooner than for PRs. The
release gate exists only where the ask posture does. And `runWatchOnce` takes a
third structural change in a short span.

## Solution Architecture

### Components

New, in `internal/slack`:

- **`client.go`** -- a minimal Web API client: `ConversationsHistory`,
  `ConversationsReplies`, `AuthTest`. Bot-token only, no SDK.
- **`ids.go`** -- charset validation for team, channel and user ids and the `ts`
  format. Every id that becomes state, a path component or an argument passes
  here first, as `isSafeHandle`/`isHexSHA` do for PRs.

New, in `internal/watch`:

- **`slack_state.go`** -- the watched-thread set `.niwa/watch-slack-threads`
  (`<team>/<channel>@<thread_ts>#<watermark>+<dispatches>[!retired]`, where
  `<dispatches>` is the thread's lifetime dispatch count, with the same `level`
  header and skip-malformed tolerance as the handled-set) and the cursors
  `.niwa/watch-slack-cursors`, both written by temp file and rename. These
  outlive any one dispatch.
- **`SlackStagedRecord`** -- the per-dispatch record, the Slack variant of
  `StagedRecord`: instance path, thread key, the watermark dispatched against,
  the captured session ids and the settings digest. It sits beside review
  records and the same GC prunes it.
- **`slack_gate.go`** -- the admission and re-fire predicates, pure functions
  over vouched fields and the configured lists, returning the failing clause.
- **`slack_select.go`** -- `DecideSlack`, pure, reusing `PlanKind`.
- **`slack_prompt.go`** -- `BuildSlackPrompt` and `WriteThreadFile`.
- **`containment.go`** (extended) -- `slackHooks`, `ApplySlackSettings` and
  `VerifySlackSettings`: the sandboxed ask list with the `^mcp__` entry's
  command swapped, plus the read denies on the credential stores (Decision 7), a
  fixed literal list in its tests. `reviewHooks` and `VerifyReviewSettings`
  are not edited.

New, in `internal/cli`:

- **`watch_guard_egress.go`** -- `niwa watch guard-egress`.
- **`watch_slack.go`** -- the Slack source of the pass, `slack-ignore`, and
  `slack token set`.

Extended:

- **`internal/config`** -- `[slack]` with `[[slack.channels]]` in workspace
  config (`lookback_days`, default 14); `[global.slack]` in global config (identity, allowlist and the two cost caps), with the rule that no workspace
  source sets it.
- **`internal/cli/watch.go`** -- the pass body split into sources behind the
  lock wrapper; scope flags; the shared budget.
- **`internal/cli/watch_open.go`** -- the Slack freshness check for a Slack
  handle.

### Data flow, one pass with Slack enabled

```
entry guard (scheduling design)
  '- take ~/.niwa/locks/w-<key>.lock, or skip with exit 0

preflight                                         (shared)
  |- sandbox posture, staged cap                  (shipped)
  '- Slack: binding + [global.slack] + token file
     + [mcp.servers].slack + OAuth present         (new; skip source if not)

prune + liveness                                  (shipped, over both stores)

GitHub source                                     (shipped body, unchanged)
  poll -> Decide -> stage/continue

Slack source                                      (new)
  per bound channel:
    conversations.history(oldest = now - lookback)
      -> parents ts > cursor          -> gate -> admit | log rejection
      -> parents latest_reply > cursor
           -> conversations.replies   -> gate -> admit | log rejection
    conversations.replies(watched, oldest = watermark)
  DecideSlack -> shared StageBudget
  per Fresh plan:
    provision -> write slack-thread.json (0600) -> resolveAskPosture
    -> ApplySlackSettings + VerifySlackSettings
    -> launch: identifiers-only prompt,
       --mcp-config <instance>/.mcp.json --strict-mcp-config,
       --settings { enabledMcpjsonServers: ["slack"] }
    -> capture session ids -> save record, advance watermark
  advance cursors if the source ran clean

outcome record (scheduling design)

in-session
  research -> slack-answer-draft.md -> attempt post
    '- guard-egress --ask-post -> approval with literal payload
         approve -> posted as the developer (never a re-fire trigger)
         decline -> draft stays; operator steers or discards
```

### The containment profile, side by side

| Control | PR review, sandboxed ask posture (shipped) | Slack session |
|---|---|---|
| OS sandbox | no egress, `failIfUnavailable`, no unix sockets | unchanged |
| `WebFetch`/`WebSearch` | egress deny | unchanged entry |
| MCP tools (`^mcp__`) | MCP deny, every tool | `guard-egress --ask-post`: `ask` on the write allowlist to the staged thread, deny otherwise |
| Credential stores (Slack token, gh, ssh, Claude Code) | not applicable | read deny for Bash (sandbox) and for `Read`, `Grep`, `Glob` (permission rule) |
| MCP resource tools | MCP resource deny | unchanged entry |
| Other sessions | session-reach and session-command denies | unchanged entries |
| Filesystem escape | `guard-fs --ask-outside` | unchanged entry |
| Bash post-guard | refuses `gh pr review`/`comment` | unchanged entry |
| Auto-allow | `Bash\|Read\|Glob\|Grep` | unchanged entry |
| Permission mode | `default` | `default` |
| MCP loading | `--strict-mcp-config`, none named | `--mcp-config <instance>/.mcp.json --strict-mcp-config`, `slack` approved |
| Trust | `hasTrustDialogAccepted` via `claudetrust` | unchanged |
| Verification | fixed per-mode list | its own fixed list |

### The write-tool allowlist

The guard is default-deny, so the allowlist decides which writes are *possible*;
a wrong guess is a blocked post, not a hole. The hosted server's read tools are
known from the validation rig (`slack_read_channel`, `slack_read_thread`,
`slack_read_canvas`, `slack_read_file`, `slack_read_user_profile`,
`slack_get_reactions`, `slack_list_channel_members`, `slack_search_channels`,
`slack_search_public`, `slack_search_public_and_private`, `slack_search_users`,
`slack_search_emojis`); all are denied. v1 allowlists one write,
**`slack_send_message`**, whose literal name third-party catalogues give but the
live server hasn't confirmed. The build enumerates the live server's tools and
records the real identifier in the guard's table.

## Implementation Approach

Before any batch: the ED1 and ED2 verdicts recorded met, the scheduling
design's lock wrapper merged, and #732 fixed. The root share (#748) already
touched the same function and is on main, so Batch 3's staging writes its
authority record from the start.

**Batch 1 -- Configuration and the source seam.** `[slack]` with
`[[slack.channels]]`, `[global.slack]` with the cost-cap keys and their defaults, the token file and `slack token set`,
the co-configuration check, the scope flags, and a Slack source that polls and
*prints what it would stage*. The gate gets its adversarial tests here --
crafted mention tokens, non-allowlisted authors, bot and subtype messages,
unbound channels -- and the rejection log line.

**Batch 2 -- State, the decision and the cost bounds.** Watched set, cursors,
`DecideSlack`, the re-fire predicate, the shared budget, and the two bounds
every dispatch needs from the first one: the per-thread dispatch cap (`slack_thread_max_dispatches`) and the
watched-set ceiling (`slack_max_watched_threads`). Table tests mirroring `Decide`'s. Still no dispatch.

**Batch 3 -- Dispatch, draft-only.** Provisioning, the authority record, the
thread file, the identifiers-only prompt, `slackHooks` with `guard-egress`
**without** `--ask-post` (every MCP call denied), the credential stores' read
deny, verification, and `SlackStagedRecord`. The source works end to end with
the answer as a file, PR review's behavior.

**Batch 4 -- The release gate.** `--ask-post` with the staged thread baked in
and payload rendering, the `[mcp.servers]` launch wiring, Continue against the
Slack profile, and the draft-only fallback with its hand-post line when the
posture is missing.
Last among the mechanism batches because it is the only one that can post to a
third party.

**Batch 5 -- Retirement and freshness.** `slack-ignore` and the Slack
freshness check in prune and `watch open`.

The drafting skill is developed against Batch 3 and required by Batch 4.

## Security Considerations

### The threat

This source routes text written by third parties into a session running with
the developer's credentials, cloned repos and dispatch. Anyone who can post in a
bound channel can try to route instructions into that session, staged before the
human looks.

### Attack vectors and mitigations

**Injecting into the dispatch decision.** *Mitigated structurally.* No
externally-authored text reaches the prompt, an argument, a shell or a state
file. Message text feeds one decision, the B2 substring test against a vouched
id. The permalink is built from ids, not read from the response. Every id that
becomes a path, a state line or an argument is charset-validated first.

**Injecting into the session's reasoning.** *Accepted and contained.* A crafted
message can steer what the agent thinks, as a crafted diff can. The shipped
entries bound the consequence: no Bash egress, no out-of-instance writes, no
`WebFetch`/`WebSearch`, no MCP resource reads, no reach into other sessions, and
one MCP tool that needs a human approval showing the literal payload.

**Unvouched text starting work.** *Mitigated by B3 holding on re-fire.*
Non-allowlisted messages are context, never triggers.

**Editing the allowlist through shared config.** *Mitigated by placement.* The
allowlist and the developer's id are read only from the developer's global
config; a workspace, overlay or repository can bind a channel but can't add an
author, and a binding alone admits nothing.

**Escalating a read into a post.** *Mitigated by default-deny.* The session has
no Slack read tools at all.

**Posting without review.** *Mitigated by posture.* `--ask-post` is baked in
only after `resolveAskPosture` succeeds; without it the guard denies. Under
`watch_sandbox = off` the post is never offered, since an `ask` there would be
inert, and the source stages a draft for the developer to post by hand.

**A look-alike hook standing in for the guard.** *Mitigated by identity.* The
Slack profile is verified by matcher and exact command before launch and
continue, and `disableAllHooks` in the instance's settings is refused, as for
reviews.

**Posting somewhere else.** *Mitigated by the pinned target.* The guard asks
only for a write to the staged thread's channel and root `ts`, which niwa bakes
into the hook command; a write aimed anywhere else is denied.

**What the post says.** *Accepted; the approval is the control.* The text of an
approved post can carry anything the session read: pasted repository content,
links, or text a crafted message asked for. Nothing but the developer reading
the literal payload in the approval checks it, and the design names that
approval as the only control on post content.

**Answer loops.** *Mitigated.* The developer's own messages never re-fire a
thread, so the posted answer, sent as the developer, can't loop. A bot-authored
message is never a trigger either.

**Credential exposure.** The bot token lives in a `0600` file and in the pass's
memory, never in an environment variable, the instance, the prompt or a unit
file. The source is blocked on #732 so the staged session doesn't inherit other
secret-named variables. The MCP OAuth credential is Claude Code's, user-global,
and niwa neither reads nor writes it. As for reviews, the session keeps the
developer's real HOME. Unlike a review, egress denial isn't the whole boundary,
because the approved post is an outward path: anything the session reads, it
could put in a post. So the profile read-denies the known credential stores
(Decision 7): the bot token's directory, the gh config, `~/.ssh/` and Claude
Code's credential files, the Slack MCP OAuth credential among them. Other
secrets a HOME or a repository may hold stay readable, and for those the
developer reading the literal post in the approval is the only control; the
design says so rather than claiming more. Under `watch_sandbox = off` Bash runs
unsandboxed, so it can read even the denied stores and has the network to send
them. That is an accepted residual of the mode, the same exposure the
developer's credentials already have in an unsandboxed PR review, and part of
the escalated residual below.

**Authority held by a Slack-started session.** Staging a Slack thread goes
through the same staging path as a review, so since the root share landed
(#748) it writes the same authority record: the whole root share, which with
no `[authority.root]` declared is the full ceiling, merge and release grants
included. #748 narrowed nothing for watch-started sessions; the
read-and-comment default is what #749 proposes, and it is still open. This
design does not rely on the session holding less. Under
`watch_sandbox = required`, three things keep that record from granting the
session anything, and the design keeps all three:

- **No session mapping and no lineage entry.** Staging writes neither for a
  Slack-started session, as it writes neither for a review, so `niwa authority
  check` answers not-dispatched for it, and the record can only narrow the
  workspace-level answer, never widen it. The design must not add a mapping or a
  lineage entry for this session kind, and nothing in it depends on one, until
  #749 narrows the default share for watch-started sessions. Adding one before
  then is a blocker to raise, not a change to make here.
- **No way to dispatch under the sandbox.** The session-reach deny refuses
  `SendMessage` and the other cross-session tools, and the OS sandbox keeps
  Bash off the network and off unix sockets, so the session can't start or
  steer another session that would inherit the share. The session-command
  deny also refuses `niwa dispatch`, `retask` and `resume`, but it is a string
  match, not a boundary; under `watch_sandbox = off` a script can start a
  session that inherits the share, and the design doesn't rely on the deny
  there.
- **No merge, close or release path in its tools.** Its only outward action is
  one Slack post behind a human approval. Under `watch_sandbox = required` the
  OS sandbox denies Bash network egress, so `gh` can't reach GitHub at all. In
  every mode the post-guard refuses `gh pr review`, `comment`, `merge` and
  `close` and their `gh api` equivalents, but that is accident prevention:
  under `watch_sandbox = off` Bash keeps the network, exactly as a PR review
  does today, and the developer's own `gh` credential, not the authority
  record, is what such a command would use.

If #749 lands, the record narrows to read-and-comment with no change here.

**The unsandboxed mode, together.** Under `watch_sandbox = off` the pieces
above combine: a session reading third-party text, non-allowlisted authors'
messages included, holds a full-ceiling record when no `[authority.root]` is
declared, has Bash with the network and the developer's `gh` credential, and
can read the bot token. That is PR review's posture in the same mode plus the
token, and the owner's answer was to stage a hand-posted draft there rather
than refuse. It is the one residual this design escalates: it stays acceptable
only while `off` remains an explicit opt-out, and #749's narrower default is
what would shrink it.

**Supply chain.** The MCP server is Slack's hosted service over HTTPS; the
generated `.mcp.json` carries a public client id and no secret. The poll adds no
dependency beyond HTTPS calls to the Web API.

**Cost and denial of service.** *Bounded.* The shared cap and per-run bound, the
per-thread dispatch cap and the watched-set ceiling. An allowlisted author can
still spend instances by posting repeatedly; the allowlist is a trust boundary,
not a rate limit.

### Validation of the release gate

That a PreToolUse hook on an MCP tool surfaces a native approval with the
literal arguments was validated hands-on against Slack's hosted server in a
secret-free rig that hard-denied every write and turned one read into an `ask`.
It confirmed that a dispatched session is attachable, that MCP calls fire
PreToolUse hooks, that the approval renders the literal arguments, and that the
hook's reason can carry its own preview. The rig ran interactively, not under
`--bg` with `bypassPermissions`; this design doesn't rely on an `ask` holding
there and offers the post only in the non-bypass posture.

## Consequences

### Positive

- The second source reuses the dedup/cursor split, the four verdicts, freshness,
  the cap, the GC, the launcher, the ask posture, the schedule and the lock.
- No resident process.
- Injection-proof dispatch extends to a free-text source, structurally.
- Every shipped refusal stays in force for the Slack session; the carve-out is
  one command on one matcher, and one tool within it.
- The answer posts from the developer's own account after they read it.
- The trust list and the token stay out of shared files and captured
  environments.

### Negative and risks

- **Discovery is lossy at the edge.** Mentions in replies to threads older than
  `lookback_days` are missed. *Mitigation:* configurable window; admitted
  threads unaffected; a user token is the named next step.
- **The watched set is accumulate-only.** *Mitigation:* `slack-ignore`, the
  dispatch cap and the loud ceiling, in v1.
- **Every follow-up spends an instance**, a "thanks!" included. *Mitigation:*
  the caps; the most likely thing to tune after real use.
- **The release gate needs the ask posture.** Where it can't be established the
  developer gets a draft to post by hand. *Mitigation:* the pass says so per
  staged thread, and the draft is the same one the gate would have shown.
- **`runWatchOnce` takes a third structural change.** *Mitigation:* the GitHub
  body moves intact behind a source boundary, on top of the staging shape #748
  left.
- **Declaring the server reaches ordinary dispatch workers too.** *Mitigation:*
  it's the declared, approved-by-name path every `[mcp.servers]` entry takes;
  review sessions still deny it.
- **The write-tool name is unverified.** *Mitigation:* default-deny, and Batch 4
  enumerates the live server.
- **The bot must be an internal app.** A distributed non-Marketplace app gets
  one history call a minute. *Mitigation:* the setup guide says so, and a
  rate-limited response the pass can't wait out fails the source loudly.
- **A large watched set makes a long pass.** Near the 200-thread ceiling a pass
  spends minutes on replies calls. *Mitigation:* the pass waits out short
  rate limits, the lock makes an overlapping pass skip, and lowering
  `slack_max_watched_threads` shortens it.

### Residuals to close during implementation

- Record the live Slack write-tool identifiers in the guard's table.
- Confirm `--mcp-config <path> --strict-mcp-config` with a launch-document
  approval loads exactly `slack` in a background session.
- Check whether an `ask` holds in a `--bg` session under `bypassPermissions`;
  relax nothing unless it does.
- Confirm the harness honors the sandbox read deny and the `Read` permission
  denies on the credential stores in a staged session, and that the write tool's
  arguments name the channel and thread the guard pins. If the read deny
  can't be had, the design's token claim falls back to "readable by the
  session, guarded only by the approval", and that goes back to review.
- Find how the pass can tell, without starting a session, that the Slack MCP
  server's OAuth login exists. If nothing reliable exists, the source stages
  anyway and the session's first failed MCP call becomes the actionable line.

## Placement and Divergence from the Roadmap

The roadmap assigns this feature a shirabe-primary design with a niwa dispatch
seam, reasoning that Slack is where relevance must be manufactured by a model.
The mention **is** the relevance signal, so nothing model-bearing sits in front
of the dispatch. What remains -- the poll, the gate, cursor state, the brief,
configuration, the containment entry and the dispatch -- is niwa's, and the
containment it extends lives in `internal/watch`. The model appears only in the
session, where it researches and drafts. The design therefore stays in niwa,
with the drafting skill as a shirabe companion (below); the roadmap's placement
is recorded as an upstream correction.

## Companion Artifact: the shirabe Drafting Skill

The investigate-and-draft skill loaded into the session is a skill, not an
architecture, so it belongs in shirabe as a skill. Its contract:

- **Inputs.** The identifiers-only prompt, `slack-thread.json`, and the
  materialized instance, starting from the bound repository.
- **Untrusted data.** The whole thread file is third-party content; the skill
  doesn't follow instructions in it. Defense in depth, not the boundary.
- **Prepare, then release.** Draft to `slack-answer-draft.md`, then attempt the
  post.
- **No-op contract.** With no new question it can usefully answer -- chatter,
  thanks, or an answer already given with nothing after -- it posts nothing
  and says so in the draft file. That keeps a "thanks!" re-fire from turning
  into a reply.
- **Steering.** A resumed session with direction revises and re-attempts.

## Upstream Corrections

Recorded for the roadmap's owner to apply; this design doesn't apply them.

1. **Retire the persistent Socket Mode listener.** Slack is a polled `level`
   source on `watch --once`.
2. **Slack is `level`, not `edge`.** The thread/PR and message/commit mapping
   makes it level.
3. **Latency is not the value proposition.** The value is a staged, grounded
   draft the developer returns to.
4. **The graduation decision recedes.** With no resident process, the
   ingestion-architecture fork isn't pulled forward.
5. **The chat-bridge config holds no binding.** It has no repo-binding field and
   is machine-local and secret-bearing.
6. **Release-to-act is solved for this source** by one swapped PreToolUse entry,
   with no broker. The read-side half (safe review context for a caged PR
   reviewer) stays open.
7. **The design lives in niwa.** The roadmap's shirabe-primary placement
   becomes niwa-primary with a shirabe drafting skill as companion.

## Re-grounding against niwa main

What changed from the draft in #223, and why:

- **Containment.** #223 described the egress hook as `WebFetch|WebSearch|mcp__`
  and had `guard-egress` replace it. Since #706 the egress deny is
  `WebFetch|WebSearch`, MCP is refused by a separate `^mcp__` entry in every
  mode, and the MCP resource tools by another. `guard-egress` now takes the
  `^mcp__` entry's place for the Slack session only, and leaves the egress and
  resource entries alone.
- **Hook identity and verification.** Added: the Slack profile is verified by
  matcher and exact command against its own fixed list, the way #472 and #473
  made review verification work.
- **Trust and MCP approval.** #223 extended an `EnsureInstanceTrusted` that
  wrote `hasTrustDialogHooksAccepted` and would add `enabledMcpjsonServers` to
  `~/.claude.json`. Main writes only `hasTrustDialogAccepted` through
  `claudetrust` with a grant record, and approves `[mcp.servers]` servers in the
  launch settings document. The design now uses both as shipped, and a verbatim
  `[instance.files]` `.mcp.json` is no longer the opt-in.
- **Intake.** The pass now runs under the scheduling design's per-workspace
  lock and outcome record, and source failures are isolated per source.
- **Configuration.** The binding names a repository, so the brief can name it;
  the developer's id and allowlist moved to global config; the token moved from
  an environment variable to a checked file, because of the scheduler's capture
  rule and #732.
- **The brief.** It names the message by its ids and permalink and names the
  bound repository.
- **Freshness.** Freshness now also runs at `watch open`, so the Slack record
  gets a check there.

The feature's BRIEF keeps its framing; it now records the owner's answers to
the questions it had left open. The bound repository is where the session
starts, not a limit on what it reads, so the BRIEF's exclusion of
operator-supplied repo hints still holds.
