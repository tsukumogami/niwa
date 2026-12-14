---
schema: design/v1
status: Draft
problem: |
  niwa records whether a person or an agent did something by looking at
  environment variables the caller controls. An agent that unsets them is
  recorded as a person: `niwa mode set` writes "set by a person, outside" once
  CLAUDE_CODE_SESSION_ID is gone, `niwa retire` goes ahead once the NIWA_*
  variables are gone, a turn an agent starts with `claude --resume <id>
  "<prompt>"` reads as a person's activity, and NIWA_RESUMED_FROM points a
  session at any state file whose id it names. Because an agent is refused
  when it asks honestly, it is pushed toward dropping its identity, and the
  removal rule and the session watcher then read facts nobody can trust.
---

# DESIGN: Person and agent attribution that a caller's environment can't fake

## Status

Draft

## Context and Problem Statement

Several niwa decisions depend on who did something: a person or an agent.
Issue #920 lists where that's decided today, and every case rests on the
caller's own environment.

- `niwa mode set` acts on the calling session when `CLAUDE_CODE_SESSION_ID`
  is set. With the variable unset, it takes `--session`, acts on any
  dispatched session in the workspace and records the change as
  `set_by: person, via: outside` (`internal/cli/mode.go`, `modeSet`).
- `niwa retire` refuses "inside an instance" when `NIWA_DISPATCH_ID` or
  `NIWA_REAP_KEY` is set, or when the working directory or an ancestor's
  working directory is inside any instance (`insideInstance` in
  `internal/cli/guard.go`). When the process listing can't be read the
  ancestor check passes. Unset the variables, `cd` to the workspace root,
  and an agent can retire whatever it can name.
- Person activity is read from the origin labels Claude Code writes in the
  transcript (`internal/activity`). A prompt passed on the command line of
  `claude --resume <id> "<prompt>"` is labelled `human`, whoever ran the
  command. niwa claims the turns it starts itself through the session-state
  ledger, but a resume started outside niwa leaves no ledger entry, so the
  turn reads as a person's. The in-session `mode set interactive` path
  accepts that same label as proof that a person typed the turn, and records
  the change as the person's.
- `NIWA_RESUMED_FROM` is set by `niwa resume` on a prompted resume so a
  reader can find the session's state under the recorded id before the move
  (#917). The reader's only check is that the fallback file's `session_id`
  equals the variable, so a session can claim any state file whose id it
  names.

The same class of gap was closed for dispatch grants in #422 and #498. There
the fix stopped trusting the session variables and the job directory
variable entirely and added two signals the caller didn't choose. The first
is the caller key: dispatch mints a random 256-bit `NIWA_CALLER_KEY` for each
worker, carries it in the launch settings document and records only its
sha256 in the session mapping. The second is an ancestor walk
(`internal/cli/dispatch_ancestry.go`) that reads `/proc` on Linux and
`sysctl` on macOS and treats a caller as an agent session when any ancestor
is an agent binary or started with an agent variable set. Ancestors that
can't be read count as an agent session too. The authority-grants guide
lists what that leaves open: a same-user process that reads another
session's key, one that leaves the agent's process tree, and one that writes
niwa's own state.

On 2026-12-14 the owner decided that niwa changes rather than holding the
line with refusals. Agents may run the removal and mode steps under their
own name, recorded as an agent. Only the parts that a person alone may do
rest on a person test. This design works that decision out.

Scope. In: `niwa mode set`, `niwa retire`, the person-activity fact and the
in-session person-turn check, `NIWA_RESUMED_FROM`, and how the removal rule
and the session watcher read the facts these produce. The `niwa observe arm`
check (#922) is in scope only as a second user of the same person test.
Out: dispatch's cap (settled by #498 and unchanged here), and any defence
against a process that reads another session's secrets or writes niwa's own
state. A same-user process can do both, and nothing local stops it.

## Decision Drivers

- **A person fact must not come from editing an environment.** Anything a
  caller can set or unset (session variables, `NIWA_*`, `HOME`, the working
  directory) may narrow what niwa does but may never make a caller a person.
- **Unplaced means not a person.** A caller niwa can't place is an agent or
  unknown. This matches #498, where unreadable ancestors count as an agent
  session.
- **Give the honest path a way through.** An agent that runs `retire` or
  `mode set` with its identity intact should succeed for the sessions it
  manages, so it gains nothing by dropping that identity.
- **A wrong answer must fail toward holding.** The removal rule and the
  watcher only remove or move things when no keep applies. An attribution
  error should leave a unit kept or a session left alone, never removed or
  woken.
- **Reuse what #498 built.** The caller key and the ancestor walk are
  already reviewed, tested and documented. A second, different notion of
  "who is calling" would drift.
- **niwa depends on nothing.** No part of this reads koto or shirabe. A hook
  niwa installs runs niwa itself.
- **A person at a real terminal keeps working unchanged.**

## Considered Options

### Decision 1: What makes a caller a person

The test runs inside every niwa command that needs to know who called it.
It has to tell a person at a terminal from an agent that has stripped its
variables, without trusting anything the caller sets.

**Chosen: the ancestor walk and caller key from #498, plus a controlling
terminal.** The test places a caller in one of three classes:

1. **Agent.** The caller is in an agent session when any of these holds:
   `NIWA_CALLER_KEY` or an agent variable is set, an ancestor is an agent
   binary, or an ancestor started with one of those variables set. This is
   the same set dispatch uses today. If the key matches exactly one
   dispatch-written mapping, the agent is *identified* as that session.
   Otherwise it is an *unidentified* agent.
2. **Unknown.** Nothing marks an agent, but the ancestors couldn't all be
   read, or the process has no controlling terminal.
3. **Person.** Every ancestor was read and none is an agent, and the process
   has a controlling terminal: `/proc/self/stat`'s `tty_nr` (on macOS,
   `e_tdev` from `sysctl`) is non-zero, and `/dev/tty` opens.

The walk already ignores the caller's own variables for the person verdict,
since it reads ancestors' starting environments. An agent's tool shell
started with `CLAUDECODE` set, and the `claude` process above it is still
`claude`. So unsetting variables leaves the caller an agent. The terminal
requirement adds a second, independent condition: a timer, a hook, a
`nohup`'d process or a detached double fork has no controlling terminal and
reads as unknown, never as a person.

Alternatives considered:

- **Environment variables alone (today).** Rejected. This is the bug.
- **The agent runner's own listing.** Claude Code's job listing says which
  sessions exist and whether they are running. It says nothing about which
  process is calling niwa. A caller running outside every listed session is
  exactly the case that needs placing, and the listing can't place it.
  Rejected as a person test. It stays what it is today, a source of session
  state.
- **A typed confirmation code on every person action**, as `retire
  --override-not-over` already asks. This is the strongest check niwa has,
  because it needs a reader and a typist at the terminal. It is too heavy
  for `mode set` and ordinary `retire`, which people run often. It is kept
  for the two rare, high-impact actions that already justify it:
  overriding an over command's answer, and arming the watcher (Decision 6).
- **Only the controlling terminal.** Rejected on its own. An agent can get a
  terminal by running niwa under `script` or `tmux`. The ancestor walk
  catches both, because the agent is still above them. Neither check is
  enough alone; together they leave only the residual below.
- **A secret only a person holds** (a passphrase, a hardware key). This would
  close the residual, but it adds setup every user has to do and a store
  niwa doesn't have. It's out of proportion for facts whose wrong value
  fails toward holding (Decision 4). Recorded as a possible follow-up.

The residual is the one #498 already documents. A same-user process that
leaves the agent's tree (a double fork reparented to init), drops every
agent variable and then acquires a terminal (for example, a detached
`tmux` server started with a clean environment) reads as a person. Doing
this takes deliberate effort, and the sandbox write-deny list the
ephemeral-session guide recommends makes it harder. The design states the
residual rather than hiding it.

### Decision 2: Letting an agent act under its own name

The owner's decision is that an agent may run `retire` and `mode set`,
recorded as the agent. The open question is which sessions it may act on.

**Chosen: an identified agent may act on its own session and on every
session in the dispatch subtree below it.** The subtree is built from the
session mappings' `parent_session_id` links, starting at the caller's
key-identified session and following children whose parent is in the set.
A link whose lineage source is `stripped` or `none` isn't followed. A
coordinator therefore manages the workers it dispatched and their workers.
A worker can't reach its siblings, its coordinator, or sessions dispatched
by a person from a terminal.

- An **unidentified agent** acts on nothing. That covers a session
  dispatched before caller keys existed, an interactive chat at the root,
  and a Codex worker after a resume. The refusal says how to get through:
  dispatch the session again so it carries a key, or run the command from a
  terminal outside any agent session.
- An **unknown** caller acts on nothing. Before this change, a timer or
  script outside any session was recorded as a person. Now it is refused,
  and the refusal names both routes. No niwa-installed timer runs `retire`
  or `mode set` today, so this changes no shipped flow.
- A **person** acts on any dispatched session in the workspace, as today.

Alternatives considered:

- **Any agent acts on any session.** Rejected. A worker that can retire its
  coordinator's other workers shouldn't exist. Before #920 that was
  possible only by dropping identity, and making it legitimate would widen
  what an agent can do.
- **Its own session only.** Rejected. `retire` only runs on a stopped
  session, so an agent could never retire anything. The coordinator, which
  is the reason the owner opened this route, needs to reach its workers.
- **Scope by grant** (a new `retire` authority). Rejected for now. Grants
  gate merges and issue closes, and nothing in a grant holds the subtree
  relation this needs. A later design can add a grant on top of the subtree
  rule if the subtree turns out too wide.

### Decision 3: What each record says about who acted

**Chosen: every fact a command writes carries an actor, and the actor is
the placement from Decision 1.** An actor has a kind (`person`, `agent` or
`unknown`), the identified session id for an agent, and one short evidence
phrase naming what placed it. Examples: "controlling terminal, no agent
ancestor", "caller key", "ancestor 4211 is claude".

- **Mode.** `ModeFact` gains `actor_session` and `evidence`. `set_by` stays
  `person` or `agent`, since unknown callers are refused (Decision 2). The
  in-session path changes meaning. The process running `niwa mode set`
  inside a session is the agent, even when a person typed the turn that
  asked for it. So that change is recorded as the agent's, with `via:
  in-session-turn`, and no longer as the person's. `via` is therefore
  allowed on an agent's fact, which today's strict read rejects (see
  Decision 7 for the schema step).
- **Retire.** The removal mark gains the actor. `niwa retire --json` and the
  kept lines print it, so the ledger shows who marked a unit over.
- **Facts from before this change.** A `person`/`outside` mode fact written
  by an older niwa is read as it reads today, as a person's. It is shown
  with the word "unverified" so a reader knows it predates the test. It
  isn't rewritten.

Alternative considered: **an `unattributed` setter for every legacy and
in-session fact.** Rejected. It would demote a person's real, older choice
to something an agent may overwrite (Decision 4), which fails in the
direction this design must avoid.

### Decision 4: What the removal rule and the watcher do with agent and unknown facts

The two readers can only go wrong in one harmful direction: removing a
unit, or waking or stopping a session, that a person still needs. Keeping
or leaving alone is always recoverable. So the rule is:

**A fact that holds is honoured whoever recorded it. A fact that releases a
hold a person set needs a person.**

- **Mode set by an agent to interactive** holds the session exactly as a
  person's would. The removal rule keeps the unit for the review window
  (14 days, due for review after), and the watcher leaves the session
  alone. The keep line names the agent's session ("mode interactive, set by
  agent <id>"), so the person reviewing it can see where it came from.
- **Mode set by an agent to auto** releases nothing a person chose, because
  of one new refusal: an agent may not switch a session whose mode a person
  set (`set_by: person`, verified or not) away from that mode.
  `mode set` refuses with `person-set` and says the person can change it
  from a terminal. An agent can switch a mode that dispatch or an agent set
  in either direction. This is the one place where agent and person facts
  differ in force: the difference is who may undo them, not whether they
  hold.
- **Retire by an agent** goes through the same removal rule, launch-record
  check, before-removal gate and session vet as a person's. Every keep
  applies. An agent can't pass `--override-not-over`, because that needs a
  code typed at a controlling terminal, which an agent's process doesn't
  have.
- **Person activity** becomes three-valued: a turn is the person's, an
  agent's or unattributed (Decision 5). The removal rule keeps for an
  unattributed turn as it does for a person's, for the 72-hour activity
  window, with a keep line that says "an unattributed turn". The watcher
  leaves a session with an unattributed turn in the last 30 minutes alone,
  with a new reason word, `unattributed-active`. Turns niwa or an observer
  started (the ledger kinds) stay as they are: not a person's, holding
  nothing.

Alternatives considered:

- **Agent facts hold nothing.** Rejected. A coordinator marking a worker
  interactive because it needs a person is a real signal. Ignoring it would
  let the watcher wake a session that is waiting on someone, which is the
  harmful direction.
- **Unattributed activity holds nothing.** Rejected for the same reason. A
  person who resumed a background job from a terminal produces exactly such
  a turn, and the watcher must not wake their session within 30 minutes of
  it.

What an agent can still do is hold its own units longer than it should, by
marking itself interactive or by producing turns. That was already true,
it is bounded by the review window and the activity window, and every such
keep names its source in the line a person reviews.

### Decision 5: Telling a resumed turn an agent started from a person's

Claude Code labels the prompt on `claude --resume <id> "<prompt>"` as
`human`. niwa can't see who ran that command, because a background resume
starts the job under Claude Code's daemon rather than under the caller.

**Chosen: claim every resume niwa didn't start, through a hook niwa owns,
and read the claimed turn as unattributed.** Dispatch already sends each
Claude Code worker a settings document. It adds a `SessionStart` hook with
matcher `resume` that runs `niwa session resumed` (a new, hidden
subcommand). The hook reads the payload's session id, resolves it through
the mapping or the #850 resume tie, and appends a ledger entry of a new kind,
`outside-resume`, under the session's state lock. niwa's own `niwa resume`
already writes a `resume` entry before it launches. When the hook sees an
unconsumed `resume` entry from the last minute, it writes nothing.

The activity reader claims an `outside-resume` entry's window the way it
claims niwa's own kinds, with one difference: the claimed turn reads as
**unattributed** rather than as niwa's. It still holds (Decision 4), but it
no longer counts as a person's, and the in-session person-turn check
refuses on it. A person who resumes interactively and then types sees only
that first turn claimed; later turns are not resumes and read as before.

The hook can't place its caller, so it records no actor and claims no more
than "a resume niwa didn't start". It runs only when the resumed job
carries niwa's settings document. Background jobs keep their settings in
the job record, so this holds for the `--bg` resumes the issue describes.
If a resume runs without the hook (an agent passing its own `--settings`
that disables hooks, say), the turn reads exactly as it does today: as a
person's. That direction still holds, and it is listed as a residual.

Alternatives considered:

- **A `UserPromptSubmit` hook that places every turn's typist.** Rejected.
  A turn typed in Agent View reaches the daemon-hosted session with no
  caller to place, so every such turn would read unknown and the activity
  fact would stop meaning anything.
- **Reading the job record's `resumeSessionId`.** Rejected as the claim
  source. It says that a resume happened, not when or which turn it carried,
  and it changes only when the session id changes.
- **Leave activity as it is and stop using it for authority.** Partly
  adopted. After this design no person authority rests on a transcript
  label: the in-session interactive switch records the agent (Decision 3).
  The claim is still worth having, because it keeps the record honest and
  stops an agent's self-resume from reading as a person who is still there.

### Decision 6: `NIWA_RESUMED_FROM` and the `niwa observe arm` check

**`NIWA_RESUMED_FROM`.** A resumed session's worker re-runs with the same
settings document and so carries the same caller key. **Chosen: accept the
fallback file only when the reader's `NIWA_CALLER_KEY` hashes to the
`caller_key_sha256` in the mapping of the session `NIWA_RESUMED_FROM`
names.** That ties the reader to the recorded session by a value it didn't
choose. A session dispatched before caller keys existed carries none. For
it, the fallback is accepted only when the #850 resume tie
(`resumedTie`) holds: exactly one job record names the reader's own id as
its `resumeSessionId`, and that record's `sessionId` is the variable's
value. Failing both, the variable is ignored and the reader reads its own
id's file only. That's the state #917 started from: a window, not a wrong
answer.

So readers don't each re-implement this, niwa adds `niwa session
state-path [--json]`. It prints the state file the calling session should
read, after both checks, or a refusal. The read order documented in
`docs/guides/program-results.md` points at it. A reader outside niwa may
keep its own implementation of the documented checks. niwa doesn't call
any reader.

Alternative considered: **drop the variable and write the entry under the
new id before launch.** Ruled out in #917, because the new id doesn't exist
until Claude Code mints it.

**`niwa observe arm` (#922).** Arming is a person's decision, so it uses the
same test. **Chosen: `arm` requires the person placement from Decision 1
and a code typed at the controlling terminal, and the marker records the
actor.** The observer's strict read requires `armed_by.actor.kind` to be
`person`. `disarm` stays open to every caller, because disarming fails
toward holding. A marker written by hand can still claim a person, since a
same-user process can write `~/.niwa/observer/armed`. The guide already
names `~/.niwa/` on the write-deny list. The design states this residual
rather than claim the marker is unforgeable, because no local signature is
unforgeable to a process running as the same user.

### Decision 7: Where the test lives and how records change shape

**Chosen: a new package, `internal/actor`.** It holds the walk (moved from
`internal/cli/dispatch_ancestry*.go` without changing its checks), the
caller key lookup (`callerKeySession`), the terminal check, and the subtree
resolution. It exposes one call:

```go
// Place reports who is calling: a person, an agent (identified by the
// session its caller key matches, when it does) or unknown, with the
// evidence that decided it.
func Place(root string) Actor
```

Dispatch's "in an agent session" check reads only the agent half of
`Place`: whether the caller is an agent, identified or not. It doesn't
require a terminal, so an operator's scripted dispatch keeps working and
dispatch's behaviour doesn't change.

The session-state schema moves to `niwa.session-state/v2`. The reader
accepts v1 and v2. A writer writes v2 only when the fact it writes needs a
v2 field (an actor, or `via` on an agent's change), so the state of a
session nobody changes stays byte-identical. An older niwa reading a v2
file treats it as unreadable, and an unreadable mode keeps the unit and
leaves the session alone. A rollback therefore fails toward holding.

The removal mark and the armed marker each gain an optional `actor` object.
Both readers treat a missing actor as it reads today, for marks and markers
written before the change.

## Decision Outcome

niwa places its caller with the test #498 introduced for dispatch, plus a
controlling-terminal condition, in one shared package. A caller is a person
only when every ancestor was read, none is an agent and the process has a
terminal. Anything an agent can't prove is an unidentified agent or
unknown. An identified agent runs `mode set` and `retire` on its own
session and its dispatch subtree, recorded under its own session id. Every
fact names its actor. The removal rule and the watcher honour any fact that
holds, whoever set it. The one asymmetry is that only a person may move a
session off a mode a person chose. Resumes that niwa didn't start are
claimed through a niwa-owned hook and read as unattributed, which holds but
grants nothing. `NIWA_RESUMED_FROM` is accepted only with the caller key or
the #850 job-record tie behind it. `niwa observe arm` uses the same person
test with a typed code. No part of this depends on koto or shirabe.

## Solution Architecture

### Overview

```
               niwa command (mode set, retire, observe arm, dispatch)
                                     |
                              actor.Place(root)
              +----------------------+----------------------+
              |                      |                      |
     caller key -> mapping    ancestor walk          controlling terminal
     (identified session)     (/proc, sysctl)        (tty_nr, /dev/tty)
              |                      |                      |
              +----------------------+----------------------+
                                     |
                 Actor{Kind: person|agent|unknown, Session, Evidence}
                                     |
         +---------------------------+---------------------------+
         |                           |                           |
  permission (subtree,        record (ModeFact,          readers (removal rule,
  person-set, override)       removal mark, armed)       watcher) unchanged
                                                         except activity words
```

### Components

**`internal/actor`** (new). `Place`, the `Actor` type, `Subtree(root,
session) (set, error)`, and the walk and terminal readers behind seams that
tests replace, as the walk is today. `Place` never reads a value from an
ancestor's environment, only variable names. That is the property #498's
walk was reviewed for. A failure anywhere in placement gives `unknown` or
an unidentified agent, never a person.

**`niwa mode set`** (`internal/cli/mode.go`). It no longer branches on
`CLAUDE_CODE_SESSION_ID`. It places the caller first:

| Caller | Target | Result |
|--------|--------|--------|
| person | any dispatched session, `--session` required | recorded `person`, `via: outside`, evidence |
| identified agent | own session (default) or `--session` in its subtree | recorded `agent`, `actor_session`; `via: in-session-turn` when the target is its own session and the current turn is person-labelled and unclaimed |
| identified agent | a session outside its subtree | refused `session-context` |
| identified agent | a session whose mode a person set, to a different value | refused `person-set` |
| unidentified agent, unknown | any | refused `unbound-session` or `caller-unplaced`, naming both routes |

`mode set` no longer returns `person-turn-required`. The word stays in the
closed set so existing readers still parse it. An agent's switch to
interactive is allowed and recorded as the agent's (Decision 4 says why
that's safe).

**`niwa retire`** (`internal/cli/retire.go`, `internal/cli/guard.go`).
`insideInstance` splits into two checks. The first is placement, with the
same table as `mode set`: person, identified agent within its subtree,
everyone else refused. The second is the "not under the target" check: the
caller's working directory and each ancestor's must not be inside the
*target* instance. That check is what stops a retire from removing the
directory it runs from. An agent's own instance is no longer a reason to
refuse, since it isn't the target. A listing that can't be read now refuses
(`state-unknown`) instead of passing. The `NIWA_REAP_KEY` refusal stays: it
only narrows, and an on-reap command has no reason to retire. The mark
records the actor.

**Activity** (`internal/activity`, `internal/cli/session_activity.go`).
There is a new ledger kind, `outside-resume`, and the hook subcommand that
writes it. `activity.Result` adds an `Unattributed` time beside the
person's. `clidoc.Activity` gains the state word `unattributed`, a new word
in `niwa.sessions/v1`, which program-results.md's versioning rule allows as
an addition. `sessionPersonTyped` returns false on a claimed turn.

**Removal rule** (`internal/removal/session_keep.go`). `SessionFacts` gains
`UnattributedActivity`, which keeps for `ActivityWindow` with its own line.
The mode keep line includes the actor session for an agent's mode and
"unverified" for a legacy person fact. No other rule changes.

**Watcher** (`internal/observe/decide.go`). There is a new row after
`person-active`: `unattributed-active` (leave) for an unattributed turn
within `PersonWindow`. The class table and the guide's reason table are
rendered from the code, so the test that checks them picks the row up.

**Resume state** (`internal/cli`, new `session state-path`). It holds the
two checks from Decision 6 and documents the read order.

**Arm** (`internal/cli/observe.go`, `internal/observe/armed.go`). Arming
requires the person placement and a typed code, and the marker records the
actor. The strict read requires `kind: person`.

### Key Interfaces

```go
package actor

type Kind string

const (
    Person  Kind = "person"
    Agent   Kind = "agent"
    Unknown Kind = "unknown"
)

type Actor struct {
    Kind     Kind   `json:"kind"`
    Session  string `json:"session,omitempty"` // identified agent only
    Evidence string `json:"evidence"`          // one phrase, no values
}

func Place(root string) Actor
func Subtree(root, session string) (map[string]bool, error)
```

The `actor` object appears, with these three fields, in `niwa.mode/v1`
(as an addition), in the session state's mode fact, in the removal mark, in
`niwa.retire/v1` and in the armed marker.

### Data Flow

An honest coordinator retiring a stopped worker runs `niwa retire
<worker>`. `Place` reads `NIWA_CALLER_KEY`, matches it to the coordinator's
mapping and returns an identified agent. `Subtree` finds the worker under
it. The not-under-target check passes, because the coordinator runs from
its own instance. The mark is written with the coordinator as actor, and
the removal rule runs as it does for a person.

The same coordinator with its variables stripped, running `env -u
NIWA_CALLER_KEY -u CLAUDE_CODE_SESSION_ID niwa retire <other>`, gets an
agent placement from the walk, because `claude` is an ancestor. With no
key, it is unidentified and refused. It gains nothing by stripping.

A person at a terminal running `niwa mode set auto --session <worker>` gets
a person placement and a person-recorded fact. Their earlier interactive
choice can then be changed by them alone.

## Implementation Approach

The work splits into eight issues. They are listed here and not filed yet;
`/plan` files them once this design is accepted.

1. **`internal/actor`: placement and subtree.** Move the ancestor walk and
   caller-key lookup out of `internal/cli` without changing their checks.
   Add the controlling-terminal check (Linux `tty_nr` and `/dev/tty`, macOS
   `e_tdev`), `Place` and `Subtree`. Dispatch calls `Place`, and its tests
   pass unchanged. Tests: every placement row, unreadable ancestors as
   unknown, no terminal as unknown, a stripped agent as an agent.
2. **Actor in records.** Session-state v2 (read v1 and v2, write v2 only
   when needed), `actor` in the mode fact, the removal mark and the
   `niwa.mode/v1` and `niwa.retire/v1` documents, the "unverified" legacy
   reading, and clidoc and `program-results.md` updates. Depends on 1.
3. **`niwa mode set` on placement.** Implement the table above, including
   the subtree scope, `person-set` and `caller-unplaced`, and drop
   `person-turn-required`. Tests from #920: with the session variables
   removed, run from an agent's tree, the change is not recorded as a
   person's. An identified agent switches a worker in its subtree, recorded
   as the agent. A person at a terminal is still a person. Depends on 1
   and 2.
4. **`niwa retire` on placement.** Placement and subtree, the
   not-under-target check that fails closed, and the actor in the mark.
   Tests from #920: with `NIWA_*` unset, from an agent's tree, retire is
   refused or recorded as the agent, never as a person. A coordinator
   retires its stopped worker. A person at a terminal retires as before.
   Depends on 1 and 2.
5. **Outside-resume claims.** The `SessionStart` resume hook in the
   dispatch settings document, `niwa session resumed`, the
   `outside-resume` ledger kind, unattributed activity in the reader, the
   removal keep, and the watcher's `unattributed-active` row. Tests from
   #920: a resumed turn an agent starts isn't counted as a person's. It
   reads unattributed, keeps the unit and leaves the session. A turn niwa's
   own resume started is unchanged. Depends on 2.
6. **`NIWA_RESUMED_FROM` checks.** The caller-key check, the #850 tie for
   keyless sessions, `niwa session state-path`, and the updated read order
   in `program-results.md`. Tests: a forged variable naming another mapped
   session is ignored. A real prompted resume reads its entry before the
   move. A keyless resumed session reads through the tie. Independent of
   3 to 5.
7. **`niwa observe arm` uses the person test (#922).** Placement, the typed
   code, `actor` in the marker and the strict read's `kind: person`. Tests
   from #922: arm from a dispatched session is refused and writes no
   marker. Arm with identity variables removed, from an agent's tree, is
   refused. A marker without a person actor doesn't arm. A person at a
   terminal can still arm and disarm. Depends on 1.
8. **Guides.** `ephemeral-session-instances.md` (retire's new refusals and
   the agent route), `session-watcher.md` (the new reason row, arm's typed
   code), `authority-grants.md` ("Who is calling" points at the shared
   test), and `dispatch-interactive-mode.md` (who records a mode change).
   Each code issue updates its own section; this issue checks they agree
   and adds the residuals section. Depends on 3 to 7.

Issues 3, 4 and 7 each carry a functional scenario for the person-at-a-
terminal path, run under the functional suite's ancestry stop
(`testhook.AncestryStopPID`) with a pseudo-terminal. None needs a live host.

## Security Considerations

**What changes for an attacker.** Before this design, removing an
environment variable turned an agent into a person for `mode set` and
`retire`. After it, the agent stays an agent unless it leaves its own
process tree and acquires a terminal, and gaining person status gives it
little that an honest agent can't already do in its subtree. The facts it
could forge mostly fail toward holding.

**Residual routes**, all by a process running as the same user, and all
also open against #498's dispatch cap:

- Leave the tree and get a terminal: a double fork reparented to init,
  every agent variable dropped, then a terminal from a detached `tmux` or
  `screen` server started with a clean environment. That process reads as a
  person. It can then override a person's mode, retire outside its subtree,
  and pass `--override-not-over` and `observe arm` by typing the code
  through the multiplexer.
- Read another session's caller key (from its job record, its launch record
  or its command line) and act as that session within that session's
  subtree. This is the same residual as #498.
- Write niwa's state directly: a mode fact, a ledger entry, a mapping, a
  removal mark or the armed marker. Nothing local signs these against a
  same-user writer. The write-deny list in the ephemeral-session guide
  (`~/.niwa/`, the root's `.niwa/` and `.niwa-launch/session-state/`,
  Claude Code's jobs root) is the defence, and it is outside niwa.
- Resume with its own settings, so niwa's resume hook doesn't run. The turn
  then reads as a person's, which holds but grants nothing.

**Information exposure.** Placement reads only variable names from
ancestors, never values, as #498's walk does. The evidence phrase holds a
pid and a binary name or a variable name, never a value or a key. Caller
keys stay hashed in mappings.

**Failure modes.** Every read that fails gives unknown or an unidentified
agent. An unknown caller is refused from `mode set`, `retire` and `arm`.
`retire`'s not-under-target check now refuses when the listing can't be
read, where today it passes. A newer state file read by an older niwa is
unreadable and holds.

**Denial of removal.** An agent can keep its own units longer by marking
itself interactive or by producing turns. That's bounded by the 14-day
review window and the 72-hour activity window, and the keep line names the
agent.

## Consequences

### Positive

- An agent has no reason to strip its identity. The honest route succeeds
  for its subtree and is recorded under its name.
- "Set by a person" now means a placed person, and every fact says who set
  it and why niwa believed it.
- `mode set`, `retire`, `observe arm` and dispatch share one test, so a fix
  to it lands everywhere.
- Each error direction holds: no attribution mistake removes a unit or
  wakes a session that would otherwise have been kept.

### Negative

- A person typing `! niwa retire` inside a Claude Code chat is placed as an
  agent (its ancestor is `claude`) and refused when the chat is
  unidentified. They have to use a separate terminal. This is the cost of
  "unplaced means not a person".
- A scripted `mode set` or `retire` from a timer or an ssh session without
  a terminal, recorded as a person until now, is refused as unknown.
- The in-session interactive switch is now recorded as the agent's, which
  changes what `niwa sessions` shows for a session a person flipped from
  inside a turn.
- `session-state/v2` makes rollback hold every session whose state was
  written by the new niwa, until it's upgraded again.
- A resumed session's first typed turn after a person's own interactive
  resume reads unattributed rather than as theirs.

### Mitigations

- Every refusal names both routes: dispatch the session so it carries a
  key, or run the command from a terminal outside any agent session.
- `ssh -t` gives a scripted call a terminal, and the guide says so.
- The unattributed reading holds exactly as a person's would, so the only
  visible difference is the word.
- The residuals are listed in the guides next to the ones #498 already
  lists, so a reader sees one set rather than two.
