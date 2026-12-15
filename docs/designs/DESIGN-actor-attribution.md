---
schema: design/v1
status: Planned
problem: |
  niwa records whether a person or an agent did something by looking at
  environment variables the caller controls. An agent that unsets them is
  recorded as a person: `niwa mode set` writes "set by a person, outside" once
  CLAUDE_CODE_SESSION_ID is gone, `niwa retire` goes ahead once the NIWA_*
  variables are gone, `niwa wait clear --session` lifts another session's hold
  the same way, a turn an agent starts with `claude --resume <id> "<prompt>"`
  reads as a person's activity, and NIWA_RESUMED_FROM points a session at any
  state file whose id it names. Because an agent is refused when it asks
  honestly, it is pushed toward dropping its identity, and the removal rule
  and the session watcher then read facts nobody can trust.
decision: |
  niwa places its caller with the ancestor walk and caller key #498 built
  for dispatch, plus a controlling-terminal check, moved into one shared
  package: a person only when every ancestor was read, none is an agent and
  the process has a terminal; otherwise an identified agent, an
  unidentified agent or unknown. An identified agent runs mode set, retire
  and wait clear on its own session and its dispatch subtree (built over
  keyed or observed lineage links), recorded under its own session. Every
  fact carries an attribution. The removal rule and the watcher honour any
  fact that holds, whoever set it, and only a person may release what a
  person asked for. Resumes are claimed by a niwa-owned SessionStart hook
  and read as unattributed, which holds but grants nothing.
  NIWA_RESUMED_FROM is honoured only with the caller key behind it, and only
  for reading. observe arm uses the same person test. Session state moves
  to v2 across two releases so a downgrade holds.
rationale: |
  Reusing #498's walk and key keeps one notion of who is calling. The
  terminal check makes timers, hooks and detached processes unknown rather
  than people. Giving an honest agent a scoped route removes the reason to
  strip its identity. Every attribution error is made to fail toward
  holding, because keeping a unit or leaving a session alone is always
  recoverable and removing or waking it isn't. The test doesn't stop a
  same-user process that deliberately leaves its tree. The design says so,
  and says that route stays open until worker sandboxing (#908, moved to
  the backlog on 2026-12-14) lands, rather than adding a person-held secret
  whose setup cost is out of proportion to facts that mostly hold.
---

# DESIGN: Person and agent attribution that a caller's environment can't fake

## Status

Planned

## Context and Problem Statement

Several niwa decisions depend on who did something: a person or an agent.
Issue #920 lists where that's decided today, and every case rests on the
caller's own environment.

- `niwa mode set` acts on the calling session when `CLAUDE_CODE_SESSION_ID`
  is set. With the variable unset, it takes `--session`, acts on any
  dispatched session in the workspace and records the change as
  `set_by: person, via: outside` (`modeSet` in `internal/cli/mode.go`).
- `niwa retire` refuses "inside an instance" when `NIWA_DISPATCH_ID` or
  `NIWA_REAP_KEY` is set, or when the working directory or an ancestor's
  working directory is inside any instance (`insideInstance` in
  `internal/cli/guard.go`). The check passes when the instances can't be
  enumerated or the process listing can't be read. Unset the variables,
  `cd` to the workspace root, and an agent can retire whatever it can name.
- `niwa wait clear --session <id>` lifts another session's hold. It refuses
  only when the session variable is set, so it has the same gap. A hold
  keeps the unit in the removal rule and keeps the watcher off a question
  dialog.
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
  (#917). niwa itself never reads it. A reader's only documented check is
  that the fallback file's `session_id` equals the variable, so a session
  can claim any state file whose id it names.

The same class of gap was closed for dispatch grants in #422 and #498. There
the fix stopped trusting the session variables and the job directory
variable, and added two signals the caller didn't choose. The first is the
caller key: dispatch mints a random 256-bit `NIWA_CALLER_KEY` for each
worker, carries it in the launch settings document and records only its
sha256 in the session mapping. The second is an ancestor walk
(`internal/cli/dispatch_ancestry.go`) that reads `/proc` on Linux and
`sysctl` on macOS and treats a caller as in an agent session when any
ancestor is an agent binary or started with an agent variable set.
Ancestors that can't be read count as an agent session too. The
authority-grants guide lists what that leaves open: a same-user process
that reads another session's key, one that leaves the agent's process tree,
and one that writes niwa's own state.

On 2026-12-14 the owner decided that niwa changes rather than holding the
line with refusals. Agents may run the removal and mode steps under their
own name, recorded as an agent. Only the parts that a person alone may do
rest on a person test. This design works that decision out.

Scope. In: `niwa mode set`, `niwa retire`, `niwa wait clear --session`, the
person-activity fact and the in-session person-turn check,
`NIWA_RESUMED_FROM`, and how the removal rule and the session watcher read
the facts these produce. The `niwa observe arm` check (#922) is in scope as
a second user of the same person test.

Out: dispatch's cap, which #498 settled and this design leaves alone. Also
out: `niwa stop`, `niwa retask` and `niwa resume`. They record no person
fact today, so they aren't attribution bugs, but they don't check who calls
them either, and any session can stop or wake any other. Scoping them to
the dispatch subtree is a natural follow-up on the subtree this design
builds, and is listed as one. Finally, no defence against a process that
reads another session's secrets, writes niwa's own state or runs a modified
niwa. A same-user process can do all three, and nothing local stops it.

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
  woken. That includes mixed-version hosts and rollbacks.
- **Reuse what #498 built.** The caller key and the ancestor walk are
  already reviewed, tested and documented. A second notion of "who is
  calling" would drift.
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
   `NIWA_CALLER_KEY` or an agent variable is set in its own environment, an
   ancestor is an agent binary, or an ancestor started with one of those
   variables set. This is the same set dispatch uses today. If the key
   matches exactly one dispatch-written mapping, the agent is *identified*
   as that session. Otherwise it is an *unidentified* agent.
2. **Unknown.** Nothing marks an agent, but some ancestor couldn't be read,
   or the process has no controlling terminal.
3. **Person.** Every ancestor was read and none is an agent, and the process
   has a controlling terminal: `/proc/self/stat`'s `tty_nr` (on macOS,
   `e_tdev` from `sysctl`) is non-zero, and `/dev/tty` opens.

Unsetting variables leaves the caller an agent, because the walk reads its
ancestors and not the caller's own environment. The `claude` process above
an agent's tool shell is still `claude`. The terminal condition adds a
second, independent requirement: a timer, a hook, a `nohup`'d process or a
detached fork has no controlling terminal and reads as unknown.

The walk gets three hardening changes, all inside the shared code. A
same-user ancestor whose environment can't be read is treated as
unreadable rather than skipped, so it gives unknown. The walk checks that
each parent started no later than its child (the start time in
`/proc/<pid>/stat`, and `p_starttime` on macOS) and that the caller's
parent pid is unchanged at the end, so a reused pid can't splice two
processes together. And an ancestor whose executable path sits under
Claude Code's versioned install directory counts as an agent binary even
when its `argv[0]` has been rewritten. Today the native install's binary
name is a version number, and only `argv[0]` matches.

One kind of same-user ancestor is skipped, not read as unreadable: one the
kernel withholds from every process of the user. On Linux that's a
non-dumpable process, whose `/proc` files the kernel shows as root's (sshd's
per-user session process is one), and a process holding a capability the
caller lacks (the user's own `systemd --user` is one). These sit above
every SSH and desktop terminal, so reading them as unknown would leave no
person at a terminal placed as a person, and dispatch would hold a person's
root dispatch to none. A withheld process is skipped only after its
command name and `argv[0]` are checked against the agent binaries, so one
that looks like an agent places as an agent. One whose command name and
line are hidden too (`hidepid`) gives unknown. Skipping never ends the
walk: every ancestor above a skipped one is still read, so a `claude`
further up still places the caller as an agent.

**What this test is, and isn't.** It catches an agent that strips its
variables where it stands, which is what #920 reproduced, and any honest
mistake. It doesn't stop a deliberate same-user adversary. A process can
leave the agent's tree in one line: a background subshell reparented to
`systemd --user`, run with `env -i`, under `script` for a terminal. That
process reads as a person. `systemd-run --user --pty`, `at` and a person's
own multiplexer server do the same. The only boundary against that is the
agent's sandbox: Claude Code's sandbox can deny process escape and writes
to niwa's state, which niwa can't. niwa doesn't sandbox its workers yet.
The owner moved worker sandboxing (#908) to the backlog on 2026-12-14, so
until it lands, this route is open, not covered. The guides say so rather
than presenting the test as more than it is. Refusal text addressed to an
agent tells it to ask a person, and doesn't describe how a caller reads as
one.

Alternatives considered:

- **Environment variables alone (today).** Rejected. This is the bug.
- **The agent runner's own listing.** Claude Code's job listing says which
  sessions exist and whether they are running. It says nothing about which
  process is calling niwa. A caller running outside every listed session is
  exactly the case that needs placing, and the listing can't place it.
  Rejected as a person test. It stays a source of session state.
- **A typed confirmation code on every person action**, as `retire
  --override-not-over` already asks. The code proves a reader and a typist
  at a terminal the caller owns. A process that drives its own
  pseudo-terminal can do both, so on its own it proves no more than the
  terminal check. It's also too heavy for `mode set` and ordinary `retire`.
  It stays where it is, on top of the person placement, for the two rare,
  high-impact actions: overriding an over command's answer, and arming the
  watcher (Decision 6). There it stops a person from confirming by habit,
  not an adversary.
- **Only the controlling terminal.** Rejected. An agent gets a terminal by
  running niwa under `script`. The ancestor walk catches that, because the
  agent is still above `script`.
- **Require the walk to reach a known terminal host** (sshd, a terminal
  emulator). Rejected. The list of hosts is open-ended, and an escaped
  process can start under one of them too.
- **A secret only a person holds** (a passphrase, a hardware key). This
  would close the escape, but it adds setup every user has to do and a
  store niwa doesn't have. That's out of proportion for facts whose wrong
  value mostly fails toward holding (Decision 4). It's a possible
  follow-up.

### Decision 2: Letting an agent act under its own name

The owner's decision is that an agent may run `retire` and `mode set`,
recorded as the agent. The open question is which sessions it may act on.

**Chosen: an identified agent may act on its own session and on every
session in the dispatch subtree below it.** The subtree is built over
dispatch ids, which survive resumes. Session ids don't: `niwa resume`
re-keys a mapping to the new id while the children still name the old one.
Starting from the caller's mapping's `dispatch_id`, the subtree takes each
mapping whose lineage entry names that dispatch as its `parent_dispatch`,
then repeats. A link is followed only when the lineage entry's parent
source is `keyed` or `observed`, the two sources niwa verified. `handed`,
`mapped` and `unverified` are caller-claimed and aren't followed. A missing
or unreadable lineage entry isn't followed either. The walk reads the same
links as `liveDependants` in `internal/cli/wait.go`, which backs `wait
set`'s has-dependants refusal, but the two don't count the same children.
The refusal counts the union: every mapping whose `parent_session_id` names
the session, whatever its lineage link says, plus every child reached
through a `keyed` or `observed` link. A live child linked only by a
caller-claimed source must still block its parent's hold, or it's stranded
behind a hold that retask leaves alone. The subtree grants authority, so it
follows `keyed` and `observed` links only.

A coordinator therefore manages the workers it dispatched and their
workers. A worker can't reach its siblings, its coordinator, or sessions a
person dispatched from a terminal. One limit applies: "identified as S"
means "holds S's key". The key is in the starting environment of every
process in S's session, and any process S starts inherits it. A worker that
reads its coordinator's key acts as the coordinator over the coordinator's
whole subtree.

- An **unidentified agent** acts on nothing. That covers a session
  dispatched before caller keys existed, an interactive chat at the root,
  and a Codex worker after a resume. Each now loses in-session `mode set`,
  which today works on the session variable alone. The refusal says to
  dispatch the session again so it carries a key, or to ask a person.
- An **unknown** caller acts on nothing. Until now, a timer or script
  outside any session was recorded as a person. Now it is refused. No
  niwa-installed timer runs these commands today, so this changes no
  shipped flow.
- A **person** acts on any dispatched session in the workspace, as today.

`niwa wait clear --session` follows the same table. A session lifting its
own hold (no `--session`) is placed too. Today that path finds its session
through `CLAUDE_CODE_SESSION_ID` alone, so an agent that sets the variable
to another session's id lifts that session's hold, a person's included.
After this design the caller must be an identified agent whose caller key's
session is the session it clears, and a hold a person asked for is refused
with `person-set` there as well. The variable no longer chooses the
session.

Alternatives considered:

- **Any agent acts on any session.** Rejected. A worker that can retire its
  coordinator's other workers shouldn't exist. Before #920 that was
  possible only by dropping identity, and making it legitimate would widen
  what an agent can do.
- **Its own session only.** Rejected. `retire` only runs on a stopped
  session, so an agent could never retire anything. The coordinator, which
  is the reason the owner opened this route, needs to reach its workers.
- **Mappings' `parent_session_id`.** Rejected. It doesn't carry the link's
  source, and it breaks on the first resume of the parent.
- **Scope by grant** (a new `retire` authority). Rejected for now. Grants
  gate merges and issue closes, and nothing in a grant holds the subtree
  relation this needs. A later design can add a grant on top of the subtree
  rule if the subtree turns out too wide.

### Decision 3: What each record says about who acted

**Chosen: every fact a command writes carries an attribution object, taken
from the placement in Decision 1.** It has a `kind` (`person`, `agent` or
`unknown`), the identified `session` for an agent, and one short `evidence`
phrase naming what placed it. Examples: "controlling terminal, no agent
ancestor", "caller key", "ancestor 4211 is claude".

- **Mode.** The mode fact gains an `attribution` object. `set_by` keeps its
  meaning (`person` or `agent`). Unknown callers are refused, so `unknown`
  never appears in a mode fact.
- **In-session turns.** The process running `niwa mode set` inside a
  session is the agent, even when a person typed the turn that asked for
  it. So that change is recorded with `set_by: agent`, `via:
  in-session-turn` and the agent's attribution. It no longer records a
  person. The person's request is still visible in `via`, and Decision 4
  gives it the same protection as a person's own change.
- **Dispatch-time mode.** Dispatch records its caller's placement in the
  launch record next to `dispatch_mode`. A mode a person chose with
  `--interactive` then carries a person's protection too.
- **Retire.** The removal mark gains the attribution. `niwa retire --json`
  and the kept lines print it, so the ledger shows who marked a unit over.
- **Wait clear.** The wait document gains the attribution of whoever
  cleared it.
- **Facts from before this change.** A `person`/`outside` mode fact written
  by an older niwa is read as it reads today, as a person's, and keeps a
  person's protection. It is shown with the word "unverified" so a reader
  knows it predates the test. It isn't rewritten.

The type is named `Attribution` and lives in a small package with no
dependencies (`internal/attribution`). That way the removal and observe
packages can embed it without importing the workspace and lineage code that
`Place` needs, and it isn't a third type called `Actor` next to
`observe.Actor` and `workspace.LedgerActor`.

Alternative considered: **an `unattributed` setter for every legacy and
in-session fact.** Rejected. It would demote a person's real, older choice
to something an agent may overwrite, which fails in the direction this
design must avoid.

### Decision 4: What the removal rule and the watcher do with agent and unknown facts

The two readers can only go wrong in one harmful direction: removing a
unit, or waking or stopping a session, that a person still needs. Keeping
or leaving alone is always recoverable. So the rule is:

**A fact that holds is honoured whoever recorded it. A fact that releases a
hold a person asked for needs a person.**

"A person asked for" covers four cases. A mode fact with `set_by: person`,
whether verified or not. A mode fact with `via: in-session-turn`. A
dispatch-time interactive mode whose launch record shows a person
dispatcher. And a hold set in a turn labelled a person's. All of these
become sticky against agents.

- **Mode set by an agent to interactive** holds the session exactly as a
  person's would. The removal rule keeps the unit, and the watcher leaves
  the session alone. The keep line names the agent's session ("mode
  interactive, set by agent <id>"). As for every mode keep, the review
  window only marks it due: past 14 days it still keeps, shown due, until a
  person acts. A coordinator can hold its subtree this way. That is
  holding, it names its source, and a person can release it.
- **A switch to auto** is refused with a new reason word, `person-set`,
  when an agent tries it on a mode a person asked for. The refusal tells
  the agent to ask a person. An agent can switch a mode that dispatch (for
  a dispatcher recorded as an identified agent) or an agent set, in either
  direction, within its subtree. A dispatcher recorded any other way (a
  person, kind `unknown`, an agent with no identified session, or no
  attribution at all) reads as an unverified person's, so its interactive
  mode is refused with `person-set` too. This is the one place agent and person facts differ in force:
  the difference is who may undo them, not whether they hold.
- **`wait clear --session`** by an agent within its subtree is allowed for
  holds the target set in an agent turn, and refused with `person-set` for
  a hold a person asked for.
- **Retire by an agent** goes through the same removal rule, launch-record
  check, before-removal gate and session vet as a person's. Every keep
  applies. `--override-not-over` requires the person placement explicitly,
  before the typed code is asked for. Asking for a terminal alone isn't
  enough, because an identified agent can give itself one inside its own
  tree.
- **Person activity** gains a second fact beside it, the last unattributed
  turn (Decision 5). The removal rule keeps for an unattributed turn as it
  does for a person's, for the 72-hour activity window, with a keep line
  that says "an unattributed turn". It also voids a mark the way a person's
  later activity does. The watcher leaves a session with an unattributed
  turn in the last 30 minutes alone, with a new reason word,
  `unattributed-active`. An unattributed fact that can't be read gives
  `cant-tell`, as an unreadable person fact does. Turns niwa or an observer
  started stay as they are: not a person's, holding nothing.

Alternatives considered:

- **Agent facts hold nothing.** Rejected. A coordinator marking a worker
  interactive because it needs a person is a real signal. Ignoring it would
  let the watcher wake a session that is waiting on someone, which is the
  harmful direction.
- **Unattributed activity holds nothing.** Rejected for the same reason. A
  person who resumed a background job from a terminal produces exactly such
  a turn, and the watcher must not wake their session within 30 minutes of
  it.

### Decision 5: Telling a resumed turn an agent started from a person's

Claude Code labels the prompt on `claude --resume <id> "<prompt>"` as
`human`. niwa can't see who ran that command. A background resume starts
the job under Claude Code's daemon rather than under the caller.

The important half of the fix comes from Decision 3, not from here: after
this design, no person authority rests on a transcript label. The in-session
interactive switch is recorded as the agent's, and the label only decides
how sticky it is. What's left is keeping the activity record honest.

**Chosen: claim resumes through a hook niwa owns, and read the claimed turn
as unattributed.** Dispatch adds a `SessionStart` hook with matcher
`resume` to the settings document it already sends each Claude Code
worker. The hook goes into the same `hooks` key the first-read guard uses,
and is invoked through the PATH-first `GuardedNiwaHookCommand`, because it
must outlive niwa upgrades. It runs a new hidden subcommand, `niwa instance
resumed-hook`. That's under `instance`, where `from-hook` and
`first-read-guard` live, because `niwa session` is the deprecated alias of
`niwa worktree`.

The hook resolves the payload's session id to the id the session's state
lives under. It takes the mapped id if there is one, or the recorded id
through the #850 resume tie, which is where a prompted `niwa resume` writes
its entry before the move. It never creates a state file under an id that
has no mapping, so it can't block `MoveSessionState`. If neither id
resolves, it writes nothing. Under the state lock it appends a ledger entry
of a new kind, `outside-resume`. It writes unconditionally, even right
after niwa's own retask, watch continuation, observer wake or resume, all
of which relaunch through `claude --bg --resume` and so fire the hook too.

The activity reader's claim logic becomes kind-aware, and handles the
pairing:

- An `outside-resume` entry within the claim window of an earlier entry of
  any kind doesn't claim a turn of its own. It marks that window's claimed
  turn unattributed instead of niwa's. Two entries for one relaunch
  therefore claim one turn and never produce `ambiguous-claim`.
- An `outside-resume` entry on its own claims the next human-labelled turn
  as unattributed.

The cost is that niwa's own relaunches now read unattributed rather than
niwa's. Unattributed holds, so that's the safe direction. It also covers
the case where niwa's entry was written but its turn never landed and a
person's resume follows: the person's turn reads unattributed and holds,
where today it would be claimed as niwa's and hold nothing. Any caller can
invoke `resumed-hook` with any payload. The worst it can do is relabel a
turn as unattributed, which holds.

**Unverified assumptions.** This decision relies on two Claude Code
behaviours that nothing in niwa checks today: that a background job's
resume re-applies the `hooks` from the saved settings document (the guides
confirm only that it re-applies `env`), and that a daemon-hosted `--bg`
resume fires `SessionStart` with source `resume`. Issue 8 verifies both,
on a disposable VM, before issue 9 builds on them. Where the hook doesn't
run, the turn reads exactly as it does today: as a person's. That covers a foreground `claude -p --resume`
with no niwa settings (the exact command in #920), an agent passing its own
settings, and a session dispatched before the hook existed (whose saved
settings the wake's drift check keeps unchanged). Each reads as a person's
turn, which holds but, after Decision 3, grants nothing. An agent can also
resume any session it can name, outside its subtree, and niwa sees none of
it. That's listed as a residual.

Alternatives considered:

- **A `UserPromptSubmit` hook that places every turn's typist.** Rejected.
  A turn typed in Agent View reaches the daemon-hosted session with no
  caller to place, so every such turn would read unknown and the activity
  fact would stop meaning anything.
- **Reading the job record's `resumeSessionId`.** Rejected as the claim
  source. It says a resume happened, not when or which turn it carried.
- **Skip the hook when niwa's own entry is recent.** Rejected. Deciding by
  time lets a niwa entry whose turn never landed claim a person's turn as
  niwa's, which holds nothing.
- **Do nothing for activity, since labels no longer carry authority.**
  Rejected. An agent resuming itself would keep reading as a person who's
  still there, in the record people review.

### Decision 6: `NIWA_RESUMED_FROM` and the `niwa observe arm` check

**`NIWA_RESUMED_FROM`.** A resumed worker re-runs with the same settings
document and so carries the same caller key. **Chosen: a new `niwa instance
state-path [--json]` prints the state file the calling session should read.
It honours `NIWA_RESUMED_FROM` only when the caller's `NIWA_CALLER_KEY`
hashes to the `caller_key_sha256` in the mapping of the session the
variable names.** Without that, the variable is ignored and the caller's
own file is the answer. That's the window #917 started from, not a wrong
answer.

A keyless session (dispatched before caller keys existed) gets no
fallback. The #850 resume tie isn't a binding here: the reader's "own id"
comes from `CLAUDE_CODE_SESSION_ID`, which the caller sets, and job records
are readable, so any caller can name a real resumed pair.

The check proves the caller holds that session's key. Any process started
from that session does too, so this is as strong as the key and no
stronger. The basis for accepting that is that the path is read-only: the
same user can read the file anyway. So the design adds one rule: **no
writer resolves its target through `NIWA_RESUMED_FROM` or `state-path`.**
Ledger appends, mode writes and the resume hook resolve through mappings
and the resume tie only.

The read order in `docs/guides/program-results.md` points readers at
`state-path`. A reader outside niwa that keeps its own implementation is
told to apply the same key check. Its "accepted only when" holds only for
readers that do. niwa calls no reader.

Alternative considered: **drop the variable and write the entry under the
new id before launch.** Ruled out in #917, because the new id doesn't exist
until Claude Code mints it.

**`niwa observe arm` (#922).** Arming is a person's decision, so it uses the
same test. **Chosen: `arm` requires the person placement and then the typed
code, and the marker records the attribution under `armed_by`.** The
observer's strict read requires `armed_by.attribution.kind` to be `person`.
A host armed before the upgrade has no attribution, so it reads as
disarmed until a person arms it again. That fails toward holding, and the
upgrade note says so. `disarm` stays open to every caller, because
disarming holds. A same-user process can still write a marker claiming a
person to `~/.niwa/observer/armed`. And because `stop` and `retask` check
no caller, arming isn't the cheapest way for an agent to stop or wake a
session anyway. The arm check makes arming consistent with the other person
actions. It isn't what protects sessions.

### Decision 7: Where the code lives and how records change shape

**Code.** `internal/attribution` holds the plain `Attribution` type and
nothing else. The placement code exposes three primitives, so each caller
reads what it needs:

```go
// Ancestry walks the caller's ancestors: none, agent, or unreadable, with
// the detail dispatch prints today.
func Ancestry() AncestryVerdict

// KeySession is the session whose dispatch-written mapping records the
// caller key's hash, or "" with the reason dispatch prints today.
func KeySession(root, key string) (id, reason string)

// Terminal reports whether the process has a controlling terminal.
func Terminal() bool

// Place composes the three into an Attribution.
func Place(root string) attribution.Attribution

// Subtree is every session in the dispatch subtree under session.
func Subtree(root, session string) (map[string]bool, error)
```

Dispatch keeps reading `Ancestry` and `KeySession` directly. Its rules,
where unreadable ancestors count as an agent session and no terminal is
required, and its warning texts stay as they are. The walk moves to a
package of its own (`internal/callerplace`), so the cli test binary's
`readCallerAncestry` seam moves with it. Dispatch's tests change only the
seam they set, not what they assert.

**Records.** Adding the attribution to the session state could break older
niwa versions on the same host. An older niwa doesn't just fail to read a
file with fields or ledger kinds it doesn't know. Its next write, including
every ledger append from retask, resume, watch and the observer, sets that
file aside and starts a fresh one. That would wipe a person's interactive
mode, which fails toward release. So the change ships in two releases:

1. **Release A** reads both shapes and never sets aside a file whose schema
   is newer than its own. It refuses that write with a clear error instead.
   Release A writes nothing new.
2. **Release B** writes `niwa.session-state/v2` whenever a fact needs it: an
   attribution, `via` on an agent's change, or an `outside-resume` entry.
   So in practice most resumed sessions move to v2.

Rolling back from B to A holds: A refuses the write and leaves the file
alone. Rolling back to a version before A still sets files aside. The
release notes for B say so, and that A is the floor for a downgrade.
Outside programs that append `observe` entries are told about v2 in the
program-results guide.

The launch record, the removal mark, the hold (the wait record), the wait
document, `niwa.mode/v1` and `niwa.retire/v1` each gain an optional
`attribution` object. The armed marker is the exception (Decision 6).

The session state is the only record the two releases protect. Release A
still rewrites two other records from its own types, which drops any field
it doesn't know, including `attribution`. Measured against release A's code
(0.55.0):

| Record | Rewritten by release A | What release A does |
|---|---|---|
| Launch record | `niwa resume` (`internal/cli/resume.go`), when Claude Code reports the session under a new id and when the resume lowers the permission mode | Reads it with a decode that ignores unknown fields, sets the new session id or permission mode, and writes the whole record back. The dispatcher's attribution is gone. |
| Hold (wait record) | `niwa resume` moving the hold to the new id (`workspace.MoveHold`), only on a re-key; `niwa wait set` (`workspace.WriteHold`) | The move reads the hold into its own type and writes it under the new id. The attribution is gone, and so is any later field such as whether the turn that set it was a person's. `wait set` replaces any earlier hold with a fresh one that has no attribution. |
| Session state | `niwa mode set`, every ledger append, the activity checkpoint and the move on resume | Refuses every write to a v2 file and leaves it alone, so nothing is dropped. A v1 file never holds an attribution. |
| Removal mark | Not rewritten. `niwa retire` and the over command each write a fresh mark of their own | Its strict read takes a mark with `attribution` as not niwa's, so the mark doesn't count and the unit is kept. |
| `niwa.mode/v1`, `niwa.wait/v1`, `niwa.retire/v1` | Not stored | Printed and never read back. |

Release A also reads the launch record strictly in one place: the removal
pass on a marked unit (`internal/cli/pass_marked.go`) and `niwa retire`.
There a record carrying `attribution` doesn't parse, so the unit is kept
with the record's parse error as the reason. Resume, retask and every
other reader take the record as before.

So a downgrade to release A and back can leave a launch record or a hold
without the attribution release B wrote, and every record written before
release B has none. The rule for every record whose attribution can go
missing is that a missing one reads in the direction that holds:

- **Dispatch-time mode.** An interactive mode whose launch record doesn't
  name an identified agent as its dispatcher holds as an unverified
  person's would. That covers no attribution, kind `unknown` (what dispatch
  records when it can't place its caller), an agent with no identified
  session, and a person. The unit is kept, the watcher leaves the session
  alone, and an agent's switch to auto is refused with `person-set`. Only a
  dispatcher recorded as an identified agent gives a mode an agent in the
  subtree may release.
- **Hold.** A hold with no attribution, or with no record of whether a
  person's turn set it, reads as one a person asked for. An agent's `wait
  clear`, on its own session or with `--session`, is refused with
  `person-set`.
- **Mode fact.** A person's fact with no attribution reads as an unverified
  person's (Decision 3). An agent's fact never loses its attribution,
  because release A never rewrites a v2 file.
- **Removal mark.** The attribution is shown and decides nothing, so a
  missing one changes no verdict.

None of these readings removes a unit, wakes a session or lets an agent act
as a person. The cost falls on agent-set facts. A session an agent
dispatched interactive, whose launch record lost the dispatcher's
attribution or predates it, needs a person to change its mode. A hold that
lost its attribution, or predates the upgrade, needs a person to clear it.
That changes legacy behaviour: today a session clears its own hold with
`niwa wait clear`, and after the upgrade it can't clear a hold it set
before the upgrade without a person. A pre-upgrade hold and one release A
rewrote can't be told apart, so no narrower rule fails closed. It's the
same cost a legacy person fact has, and it buys a downgrade that can't turn
a person's protection into an agent's.

## Decision Outcome

niwa places its caller with the walk and the caller key that #498
introduced for dispatch, plus a controlling terminal, in one shared place.
A caller is a person only when every ancestor was read, none is an agent
and the process has a terminal. An identified agent runs `mode set`,
`retire` and `wait clear --session` on its own session and its dispatch
subtree, recorded under its own session. Every fact names who set it. The
removal rule and the watcher honour any fact that holds, whoever set it.
The one asymmetry is that only a person may release what a person asked
for. Resumes are claimed through a niwa-owned hook and read as
unattributed, which holds but grants nothing. `NIWA_RESUMED_FROM` is
honoured only with the caller key behind it, and only for reading.
`niwa observe arm` uses the same person test. The session state moves to v2
across two releases so a downgrade holds. No part of this depends on koto
or shirabe. The test stops an agent stripping its identity where it
stands. It doesn't stop one that deliberately leaves its process tree.
Worker sandboxing (#908) would close that route, but it's in the backlog,
so the route stays open, and the guides say so.

## Solution Architecture

### Overview

```
     niwa command (mode set, retire, wait clear, observe arm, dispatch)
                                  |
      Ancestry()         KeySession(root, key)          Terminal()
      (/proc, sysctl)    (mapping hash match)           (tty_nr, /dev/tty)
           \                     |                          /
            +------------ Place(root) ---------------------+
                                  |
          Attribution{kind: person|agent|unknown, session, evidence}
                                  |
        +-------------------------+--------------------------+
        |                         |                          |
  permission: Subtree,      record: mode fact, mark,   readers: removal rule,
  person-set, override      wait doc, armed marker     watcher (+unattributed)
```

### Components

**`internal/attribution`** (new): the `Attribution` type and its three
kinds. No imports beyond the standard library.

**`internal/callerplace`** (new): the walk (moved from
`internal/cli/dispatch_ancestry*.go`, hardened as in Decision 1), the key
lookup (moved from `dispatch_caller_key.go`), `Terminal`, `Place` and
`Subtree`. Placement never reads a value from an ancestor's environment,
only variable names. Any failure gives unknown or an unidentified agent,
never a person.

**`niwa mode set`** (`internal/cli/mode.go`). It no longer branches on
`CLAUDE_CODE_SESSION_ID`. It places the caller first:

| Caller | Target | Result |
|--------|--------|--------|
| person | any dispatched session, `--session` required | recorded `person`, `via: outside` |
| identified agent | own session (the default) or `--session` in its subtree | recorded `agent`; `via: in-session-turn` when the target is its own session and the current turn is person-labelled and unclaimed |
| identified agent | a session outside its subtree | refused `session-context` |
| identified agent | away from a mode a person asked for | refused `person-set` |
| unidentified agent | any | refused `unbound-session` |
| unknown | any | refused `caller-unplaced` |

`mode set` no longer returns `person-turn-required`. The word stays in the
closed set so existing readers still parse it.

**`niwa retire`** (`internal/cli/retire.go`, `internal/cli/guard.go`).
`insideInstance` splits into two checks. The first is placement, with the
same caller rows as `mode set`. The second is "not under the target": the
caller's working directory and each ancestor's must not be inside the
*target* instance. That check only protects the caller's own working
directory. Who may retire is placement's job. An agent's own instance is no
longer a reason to refuse, since it isn't the target, and the
`NIWA_DISPATCH_ID` refusal goes away with that. The check now refuses with
`state-unknown` when the instances can't be enumerated or the listing can't
be read, where today it passes. The `NIWA_REAP_KEY` refusal stays: it only
narrows, and an on-reap command has no reason to retire.
`--override-not-over` requires a person placement. The mark records the
attribution.

**`niwa wait clear`** (`internal/cli/wait.go`). `--session` uses the same
caller rows, with `person-set` for a hold a person asked for. Without
`--session`, only the clear path stops finding its session through
`waitBoundSession`'s `CLAUDE_CODE_SESSION_ID` lookup: the caller must be an
identified agent whose key's session is the one it clears, and a hold a
person asked for is refused with `person-set`. `niwa wait set` keeps the
lookup on purpose, because adding a hold is the safe direction. Either
way, a hold's attribution always comes from `Place`, never from the
looked-up id. The wait set
records whether the turn that set it was person-labelled.

**Activity** (`internal/activity`, `internal/cli/session_activity.go`).
`Resolve` takes ledger entries with their kinds, not bare times, and
applies the pairing rule from Decision 5. Activity is reported as two facts
in the sessions document: the person's last turn, as today, and a new
`last_unattributed_at`. Both are additions under the guide's versioning
rule. The activity checkpoint gains `last_unattributed_at`, so a long
transcript doesn't lose it to `beyond-read`. `sessionPersonTyped` returns
false on a claimed turn.

**Resume hook** (`internal/cli`, `niwa instance resumed-hook`, hidden): the
id resolution and the unconditional append from Decision 5. Dispatch's
settings rendering adds the hook to the shared `hooks` key, with the
exception noted where `renderLaunchSettings` says which keys it writes.

**Removal rule** (`internal/removal/session_keep.go`, `mark.go`).
`SessionFacts` gains `UnattributedActivity`, which keeps for
`ActivityWindow` with its own line and voids a mark like a person's later
activity. The mode keep line names the agent session for an agent's mode,
and says "unverified" for a legacy person fact.

**Watcher** (`internal/observe`). `SessionFacts` gains
`LastUnattributedActivity`. `Decide` gets a new row after `person-active`:
`unattributed-active` (leave). An unreadable fact gives `cant-tell`. The
class table and the guide's reason table are rendered from the code, so
the test that checks them picks the row up.

**State path** (`niwa instance state-path`): the key check from Decision 6.

**Arm** (`internal/cli/observe.go`, `internal/observe/armed.go`). Arming
requires a person placement and the typed code. The marker records
`armed_by.attribution`, and the strict read requires `kind: person`.

### Key Interfaces

```go
package attribution

type Kind string

const (
    Person  Kind = "person"
    Agent   Kind = "agent"
    Unknown Kind = "unknown"
)

type Attribution struct {
    Kind     Kind   `json:"kind"`
    Session  string `json:"session,omitempty"` // identified agent only
    Evidence string `json:"evidence"`          // one phrase, no values
}
```

The same three-field object appears in the session state's mode fact, the
launch record (dispatch's caller), the removal mark, the wait record and
document, `niwa.mode/v1`, `niwa.retire/v1` and the armed marker.

### Data Flow

An honest coordinator retiring a stopped worker runs `niwa retire
<worker>`. `Place` matches `NIWA_CALLER_KEY` to the coordinator's mapping
and returns an identified agent. `Subtree` finds the worker through its
lineage entry's `keyed` parent dispatch. The not-under-target check passes,
because the coordinator runs from its own instance. The mark is written
with the coordinator's attribution, and the removal rule runs as it does
for a person.

The same coordinator strips its identity variables and runs `niwa retire`
on a session outside its subtree. `Ancestry` still finds `claude` above it.
With no key, it is an unidentified agent and is refused. It gains nothing
by stripping.

A person types into a worker's chat in Agent View: "switch yourself to
interactive". The agent runs `niwa mode set interactive`. It is recorded as
the agent's, `via: in-session-turn`. A coordinator above it that later
tries `mode set auto --session <worker>` is refused with `person-set`, and
told to ask a person.

## Implementation Approach

The work splits into eleven issues. They're listed here and not filed yet;
`/plan` files them once this design is accepted.

1. **Shared placement.** Add `internal/attribution` and
   `internal/callerplace`. Move the walk and key lookup, add the hardening
   from Decision 1 (unreadable same-user environment, start-time check,
   versioned-path match), and add `Terminal`, `Place` and `Subtree` (the
   lineage join over dispatch ids, `keyed` and `observed` only). Dispatch
   reads `Ancestry` and `KeySession` and keeps its rules and texts.
   `liveDependants` reads the same links but counts the union: each
   mapping whose `parent_session_id` names the session, as today, plus each
   child reached through a `keyed` or `observed` link, so a child survives
   its parent's resume. An unverified live child still blocks the hold,
   since a hold over it would strand it; only the subtree, which grants
   authority, is limited to verified links. Tests: every placement row;
   unreadable ancestors and no terminal give unknown; a stripped agent and
   `exec env -i` in the tool shell give agent; pid reuse; subtree across a
   resumed parent; links that aren't `keyed` or `observed` aren't followed
   by the subtree; `wait set` still refuses over an unverified child and
   over a child of a resumed parent.
2. **Session-state reader for v2 (release A).** Read v1 and v2, and never
   set aside a newer schema. Writes are unchanged. This must ship in a
   release before issue 3 merges.
3. **Attribution in records (release B).** The schema and write path for
   every record: v2 writes and their triggers, and the attribution in the
   mode fact, launch record, removal mark, wait record and documents. The
   "unverified" legacy reading and the agent keep line ("mode interactive,
   set by agent <id>"), clidoc and `program-results.md`. Issues 4 to 10 only
   choose what attribution to pass. The v2 shape is tested at unit level,
   since `via` and `outside-resume` entries come from issues 4 and 9.
   Release B's notes say release A is the downgrade floor. Depends on 1
   and 2.
4. **`niwa mode set` and `niwa wait clear` on placement.** The table above,
   subtree scope, `person-set` (including in-session and person-dispatched
   modes), `caller-unplaced`, and refusal texts that tell an agent to ask a
   person. `wait clear` without `--session` places the caller too, as
   Decision 2 says. Tests from #920: with the session variables removed,
   from an agent's tree, the change isn't recorded as a person's. An
   identified agent switches a worker in its subtree, recorded as the
   agent. A coordinator can't move a worker off an in-session interactive.
   An agent that sets `CLAUDE_CODE_SESSION_ID` to another session's id
   can't lift that session's hold. A person at a terminal is still a
   person. Depends on 3.
5. **`niwa retire` on placement.** Placement and subtree, the
   not-under-target check that fails closed, `--override-not-over` needing
   a person, and the attribution in `retire --json` and the kept lines.
   Tests from #920: with `NIWA_*` unset, from an agent's tree, retire is
   refused or recorded as the agent, never as a person. A coordinator
   retires its stopped worker. An identified agent with a pseudo-terminal
   can't override. A person at a terminal retires as before. Depends on 3.
6. **`niwa instance state-path`.** The key check, the program-results read
   order, and the no-writer rule written into the guide. Tests: a forged
   variable naming another mapped session is ignored, and a keyless caller
   gets its own file. Depends on 1.
7. **`niwa observe arm` uses the person test (#922).** Placement, then the
   typed code, the attribution in the marker, and the strict read. Tests
   from #922: arm from a dispatched session is refused and writes no
   marker. Arm with identity variables removed, from an agent's tree, is
   refused. A marker without a person attribution doesn't arm, including
   one written before the upgrade. A person at a terminal can still arm and
   disarm. The release notes for the release carrying it tell a person to
   arm again after the upgrade. Depends on 1.
8. **Verify the two Claude Code behaviours in Decision 5.** It starts and
   resumes real background sessions, so it runs only on a disposable VM,
   never on a developer's machine. It records whether a background job's
   resume re-applies `hooks` from the saved settings document, and whether
   a daemon-hosted `--bg` resume fires `SessionStart` with source
   `resume`. No code.
9. **Resume claims.** The hook in the dispatch settings document, `niwa
   instance resumed-hook` with its id resolution, the `outside-resume`
   kind, kind-aware `Resolve` with the pairing rule, and the
   `last_unattributed_at` fact and checkpoint field. Tests from #920: a
   resumed turn an agent starts reads unattributed, not as a person's.
   niwa's own relaunch claims one turn and never reads `ambiguous-claim`.
   A hook firing before a prompted `niwa resume` moves the state doesn't
   block the move, and in a test fixture standing in for a prompted
   resume, `state-path` reads the entry before the move. Depends on 3, 6
   and 8, and stops if issue 8 found either behaviour missing.
10. **Removal and watcher readers of unattributed activity.** The removal
    keep and mark voiding, and the watcher fact and `unattributed-active`
    row. Tests: an unattributed turn keeps the unit for `ActivityWindow`,
    voids a mark, and leaves the session. Depends on 9.
11. **Guides.** `ephemeral-session-instances.md` (retire's refusals and
    the agent route), `session-watcher.md` (the new row, arm and the re-arm
    after upgrade), `authority-grants.md` ("Who is calling" points at the
    shared test and lists one set of residuals, including that a person on
    a `hidepid` host is placed unknown and that `ssh -t` gives a scripted
    call a terminal), `dispatch-interactive-mode.md` (who records a mode
    change, and stickiness), and `program-results.md`. Each code issue
    updates its own section. This one checks they agree, and adds the
    residuals, saying the tree escape stays open until worker sandboxing
    (#908) lands. Depends on 4 to 7, 9 and 10.

Issues 4, 5 and 7 each carry a functional scenario for the person-at-a-
terminal path, run under the functional suite's ancestry stop
(`testhook.AncestryStopPID`) with a pseudo-terminal. None needs a live
host. Issue 8 does, and runs only on a disposable VM.

A follow-up outside this design: scope `niwa stop`, `niwa retask` and
`niwa resume` to the caller's subtree using `Subtree`.

## Security Considerations

**What changes for an attacker.** Before this design, removing an
environment variable turned an agent into a person for `mode set`,
`retire` and `wait clear`. After it, an agent that strips its variables
where it stands stays an agent. Becoming a person takes leaving its process
tree. And an honest agent can already do most of what it wants inside its
own subtree, so there's less reason to try.

**Residual routes.** All of these are open to a process running as the same
user, and most are also open against #498's dispatch cap:

- **Leave the tree.** A background subshell reparented to `systemd --user`,
  with `env -i` and `script` for a terminal, reads as a person in one line.
  `systemd-run --user --pty` and `at` work too. Such a process can override
  a person's mode, retire outside its subtree, override an over command and
  arm the watcher by driving its own terminal. niwa can't stop this. Only
  a sandbox that denies the escape can, and niwa doesn't sandbox its
  workers: the owner moved worker sandboxing (#908) to the backlog on
  2026-12-14. Until it lands, this route is open, not covered.
- **Hide behind a withheld process.** Skipping a withheld ancestor widens
  this residual. An agent that makes a process of its own non-dumpable,
  and also renames its command name and `argv[0]`, is skipped, and its
  variable names go unread. That's the same class as leaving the tree:
  the rule stops accidental and lazy impersonation, not a determined agent,
  and only a sandbox (#908) closes it.
- **Stand under a withheld process for retire's not-under-target check.**
  The check walks the caller's ancestors for a working directory inside the
  target, and reads past an ancestor the process listing leaves out when
  that ancestor is withheld from this user, as placement does; without the
  skip, every person over ssh or under `systemd --user` would be refused.
  Any process can make itself non-dumpable with no privilege, so an agent
  can put such a process between itself and an ancestor inside the target,
  or run one from inside the target, and the walk won't see its working
  directory. It's the same residual as placement's withheld skip, and only
  a sandbox (#908) closes it. The removal rule's tree reading still keeps
  the unit while a process it can read has its working directory there.
- **Read another session's caller key** from any process in that session,
  its job record, its launch record or its command line, then act as that
  session over its subtree, siblings included.
- **Write niwa's state directly:** a mode fact, a ledger entry, a mapping,
  a lineage entry, a removal mark or the armed marker. The write-deny list
  in the ephemeral-session guide is the defence, and it sits outside niwa.
- **Run a modified niwa.** An agent with the source and a Go toolchain can
  build a niwa whose `Place` always answers person. This is the same class
  as writing niwa's state.
- **Resume outside niwa's hook,** with `claude -p --resume` or its own
  settings. The turn then reads as a person's, which holds and, after
  Decision 3, grants nothing. Also, any agent can resume any session it can
  name, outside its subtree.
- **Unchecked commands.** `stop`, `retask` and `resume` check no caller, so
  any session can stop or wake any other. That's the listed follow-up.

**Information exposure.** Placement reads only variable names from
ancestors, never values, as #498's walk does. The evidence phrase holds a
pid and a binary or variable name, never a value or a key. Caller keys stay
hashed in mappings. Refusal texts addressed to an agent don't describe how
to be placed as a person.

**Failure modes.** Every read that fails gives unknown or an unidentified
agent, and both are refused from every command here. `retire`'s
not-under-target check refuses on a listing or enumeration failure. A v2
state file is left alone by release A and later. Only a downgrade below A
can set it aside, and the release notes name A as the floor. On a host
whose `/proc` is mounted with `hidepid`, root-owned ancestors such as sshd
can't be read, so a person over ssh is placed unknown and refused. The
guide names this.

**Denial of removal.** An agent can hold its own units, and its subtree's,
by marking them interactive or by producing turns. Mode keeps don't expire:
they show as due after 14 days and keep until a person acts. Activity keeps
end with the 72-hour window. Every such keep names its source in the line a
person reviews.

## Consequences

### Positive

- An agent has no reason to strip its identity. The honest route succeeds
  for its subtree and is recorded under its name.
- "Set by a person" now means a placed person, and every fact says who set
  it and why niwa believed it.
- `mode set`, `retire`, `wait clear`, `observe arm` and dispatch share one
  walk and one key lookup, so a fix to either lands everywhere.
- Within niwa's own records, each attribution error holds: none removes a
  unit or wakes a session that would otherwise have been kept. A downgrade
  to release A or later can drop the launch record's and the hold's
  attribution (see Records), and a missing one reads as a person's, so that
  holds too. The cost is that a person must release what an agent set
  there.

### Negative

- A person typing `! niwa retire` inside a Claude Code chat is placed as an
  agent, because its ancestor is `claude`, and is refused when the chat is
  unidentified. They have to use a separate terminal.
- A scripted `mode set`, `retire` or `wait clear --session` from a timer, or
  from an ssh session without a terminal, was recorded as a person until
  now. It's now refused as unknown. So is a person on a `hidepid` host.
- Keyless sessions (dispatched before caller keys, or a Codex worker after
  resume) lose in-session `mode set`.
- The in-session interactive switch now shows as the agent's in `niwa
  sessions`, with `via: in-session-turn`.
- niwa's own relaunches read unattributed rather than niwa's. They now hold
  for 30 minutes in the watcher and 72 hours in removal, where today they
  hold nothing.
- Hosts armed before the upgrade read as disarmed until a person arms them
  again.
- The state change needs two releases, and a downgrade below release A
  still loses v2 state.

### Mitigations

- Every refusal names a way through: dispatch the session again so it
  carries a key, or ask a person.
- `ssh -t` gives a scripted call a terminal, and the guide says so.
- An unattributed turn holds exactly as a person's would, so the only
  visible difference for a person's own resume is the word.
- The upgrade note for arming and the downgrade floor are in the release
  notes for the releases that change them.
- The residuals are listed in the guides next to the ones #498 already
  lists, so a reader sees one set rather than two.
