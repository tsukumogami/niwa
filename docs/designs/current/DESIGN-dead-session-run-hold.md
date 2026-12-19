---
schema: design/v1
status: Current
problem: |
  niwa asks the workspace's `[session.before_remove]` command before it
  removes an instance, and this workspace's command asks `koto session
  needed`. koto keeps any path holding a run that hasn't reached a terminal
  state, because it has no way to know whether anyone will drive that run
  again. A worker that ended partway through a run therefore keeps its
  instance forever, even after niwa's own removal rule has read its session
  as gone on all three liveness facts. Teardowns of finished units need
  force, and drains of finished workers leave directories behind.
decision: |
  niwa hands its liveness answer to the removal gate. When a removal step
  has read every session mapped to a path as gone on all three liveness
  facts, niwa sets NIWA_REMOVE_SESSIONS_ENDED=1 in the gate's environment,
  ahead of any workspace-listed name and refused in the workspace's env
  list. dot-niwa's command turns exactly that value into `koto session
  needed --owner-ended`, under which a readable unfinished run no longer
  keeps the path while every unreadable case still does. The removed
  instance's run stays in koto's store, listed and with its log.
rationale: |
  niwa already reads whether a session ended, and koto already reads
  whether a run is finished and readable, so each answers the part it owns
  and nothing new is read. Dropping koto from the gate would lose the
  unreadable keep and the continued-elsewhere release; teaching koto who
  owns a run would need links most runs don't carry and a second liveness
  reading. koto's and niwa's parts are inert alone, and the koto pin orders
  dot-niwa's.
upstream: docs/prds/PRD-dead-session-run-hold.md
decision_provenance: inline-resolved
---

# DESIGN: dead-session-run-hold

## Status

Current

## Context and Problem Statement

niwa removes an instance in several steps: the reap pass and its age
backstop, a person's retire of one unit, cleanup, destroy, the worktree sweep
and the discard of a staged review. Before any of them deletes a path, it
runs the command the workspace declares under `[session.before_remove]`. The
command gets `NIWA_REMOVE_PATH`, `NIWA_REMOVE_STEP`, `NIWA_SESSION_IDS`,
`PATH`, `HOME` and each name the workspace lists in `env` that is set in
niwa's own environment. Exit 0 lets the removal go ahead; anything else
keeps the path and prints the command's last line as the reason.

This workspace's command (dot-niwa's `.niwa/workspace.toml`) runs `koto
session needed "$NIWA_REMOVE_PATH"`. koto answers "needed" when any run whose
execution directory is under the path hasn't reached a terminal state and no
later member of its lineage continued it elsewhere. It also answers
"needed" when it can't read what it would have to read: the store, a run's
log or header, a template, a continues relation, or the bucket. Those keeps
are the reason the gate exists.

The first keep is the problem koto#921 reports. "Not terminal" is the only
thing koto can see, and it reads as "still running". When the worker that
was driving the run has ended, nothing will ever tick it from that
directory: `koto next` refuses to run outside a run's execution directory,
and a run whose directory is gone refuses with a rebind as the only repair.
On the host where this was measured, more than twenty instances answered
"session X is running" for runs whose workers had ended hours before.

niwa does know whether the worker ended. Its removal rule
(`internal/removal`) reads three facts before it lets any unit go: the
agent's own record of the session, whether a worker is rooted in the
instance, and the instance's process tree. A unit reaches the gate only
when the rule has already let it go. So the answer the gate is missing
exists one call frame above it, and is thrown away.

The PRD fixes what has to change. This design picks who answers the gate's
question, the form the answer takes, and what becomes of a removed
instance's run.

## Decision Drivers

- The unreadable keep stays exactly as it is. A koto that can't be read
  keeps the path, with the same line, whatever niwa knows.
- No new liveness fact, and no change to how the three existing facts are
  read. "Ended" means all three read gone.
- A quiet but resumable session is live, and keeps its run.
- Only niwa's own removal rule can say a session ended. The session being
  removed, and anything it can write, can't forge the answer.
- A missing, malformed or unrecognized answer reads as today's behavior.
- An older koto, or a gate command that doesn't pass the answer on, keeps
  today's behavior.
- The run survives removal with the same state and log.
- The change spans three repos that release separately, so each piece has
  to be safe on its own.
- The on-reap command and the koto version pin belong to a separate change
  to session authority. This design doesn't touch either.

## Considered Options

### Decision 1: Who answers whether an ended session's run still needs its instance

Resolved inline. The gate asks one question, "does anything still need this path?", and gets
one answer. Today koto supplies all of it. Three parties could supply the
part koto can't see: the gate's own command could stop asking koto about
runs, koto could learn which session owns each run, or niwa could hand the
gate what its removal rule already read. The choice decides which repo owns
the liveness judgment and whether the unreadable keep survives.

#### Chosen: niwa hands its liveness answer to the gate

When niwa's removal rule has read every session mapped to the path as gone
on all three facts, niwa sets one new value in the gate's environment. The
workspace's command passes it to koto as a flag. Under that flag, koto
stops counting a run that isn't terminal as a reason to keep the path; every
unreadable case still keeps. Without the flag, koto answers as today, with
wording that says "unfinished" instead of "running" and names the command
that releases the run.

This puts each judgment where the facts are. niwa owns liveness and already
computes it; koto owns run state and readability and keeps both. Nothing
new is read, so nothing new can be wrong, and the unreadable keep and the
continued-elsewhere release keep working unchanged. niwa's and koto's parts are
safe alone: a niwa that sets the value with an old command changes nothing,
and a koto with the flag is never given it until the command passes it.
The reverse isn't safe on its own: the new command run against a koto
without the flag fails on an unknown argument. That keeps the path, so no
data is at risk, but the reason line becomes a usage error. The workspace's
koto pin is the only guard, so dot-niwa's command lands only after the pin
carries the flag.

The cost is a three-repo change with an ordering, and a new piece of
contract in the gate's environment that has to be made unforgeable. The
Security Considerations section covers the second.

#### Alternatives Considered

**The gate stops asking koto about runs**: the workspace's command would
drop the `koto session needed` call, or ignore its "running" answer, and
rely on niwa's removal rule alone. Rejected because it loses the two things
koto's answer is for. A koto that can't be read would no longer keep the
path, and a run continued elsewhere would no longer be told apart from one
that wasn't. Telling "running" from "unreadable" in the command's output
would mean parsing koto's prose, which is not a contract.

**koto learns who owns a run**: koto would read the `held-by` links it
writes from each run to its agent session's anchor, and answer "not
needed" when the owning session is closed. Rejected because the links
aren't there to read. Sampling five held runs on the measured host, two
carried a `held-by` link and three didn't; runs started before anchors
existed, and runs started outside a dispatched session, have none. koto
would also need its own reading of whether a session is alive, which is
the new liveness fact the PRD rules out, and would disagree with niwa's
whenever the two readings drift.

### Decision 2: The form of the finding

Resolved inline. niwa has to carry one bit across a shell command to koto, in a way the
session being removed can't set. The gate's command already receives
niwa-built environment values, so the question is the name, the value, how
the command passes it on, and what koto accepts.

#### Chosen: a niwa-owned environment value and a koto flag

niwa sets `NIWA_REMOVE_SESSIONS_ENDED` in every gate environment it builds.
Its value is exactly `1` when the step read every mapped session as ended
on all three facts, and empty otherwise. niwa sets it itself before it adds
any workspace-listed name, so a value in niwa's own environment can never
reach the command under that name. Config loading also gains a check that
refuses `NIWA_REMOVE_SESSIONS_ENDED` in `[session.before_remove].env`, so a
workspace that lists it learns at load time that the listing can't work.

koto adds `--owner-ended` to `koto session needed`. dot-niwa's command
passes it only when the value is exactly `1`:

```sh
if [ "${NIWA_REMOVE_SESSIONS_ENDED-}" = 1 ]; then set -- --owner-ended; else set --; fi
exec koto session needed "$@" "$NIWA_REMOVE_PATH"
```

Any other value, including a missing one, gives no flag, so koto answers as
today.

#### Alternatives Considered

**Reuse `NIWA_REMOVE_STEP`**: koto would treat steps like `reap` as proof
the session ended. Rejected because a step name says who is removing, not
what was read; cleanup and destroy run whether or not every fact was read,
and the worktree sweep never reads them.

**A koto environment variable read directly**: koto would read
`NIWA_REMOVE_SESSIONS_ENDED` itself instead of a flag. Rejected because koto
would then act on a value any caller's environment could carry, including
a person's shell. A flag the workspace command adds on purpose keeps the
decision visible in one line of configuration.

### Decision 3: What becomes of a removed instance's run

Resolved inline. Once the path is gone, the run's execution directory no longer exists. The
run could be closed by niwa, closed by koto, or left alone.

#### Chosen: leave the run alone

The run stays in koto's store with its state and log. koto still lists it
and still returns its log, `koto next` refuses it because its directory is
gone (with a rebind as the repair, as today), and the on-reap command keeps
closing the session's anchor exactly as it does now. Someone who wants the
run back can rebind it or continue it elsewhere; someone who wants it gone
cancels it.

#### Alternatives Considered

**niwa cancels the run on removal**: rejected because it destroys the one
record of what the worker did, and because what the on-reap command runs
belongs to the session-authority change, not this one.

**koto marks the run abandoned when `--owner-ended` releases it**:
rejected because `koto session needed` is a read. A read that writes would
change state on every refused removal too, and a mistaken flag would then
lose data instead of just a directory.

## Decision Outcome

niwa hands its liveness answer to the gate. After its removal rule lets a
unit go, the two steps whose evaluation reads all three facts for a
mapped session before the gate (reap and retire) set `NIWA_REMOVE_SESSIONS_ENDED=1` in the
gate's environment when every mapped session reads gone. With no mapped
session, a mixed set, or a session whose state can't be read, the value is
empty. Every other step always passes it empty: the age backstop, which
only takes instances no mapping names; cleanup and destroy, which ask the
gate before their own process listing; and the worktree sweep and the
discard of a staged review, which read none of the facts. Those steps keep
today's answer, so the change adds no read and reorders nothing.

dot-niwa's command turns exactly `1` into `koto session needed
--owner-ended`. Under that flag koto doesn't keep a path for a run that
isn't terminal, and still keeps it for every unreadable case with the same
line. Without the flag koto answers as today, saying "has an unfinished
run" instead of "is running" and naming `koto cancel` as the release.

The removed instance's run stays in koto's store, listed and with its log.
Nothing is cancelled or rewritten.

Related issues stay outside this change. niwa#688 (a stopped resume copy
counted as working) and niwa#769 (a Spotlight indexer counted as a process
in the instance) each change how one of the three facts is read, which this
change rules out; each keeps its own issue.

## Solution Architecture

### niwa

**The finding.** `removalGateEnv` gains one argument, `sessionsEnded bool`.
It adds `NIWA_REMOVE_SESSIONS_ENDED` right after `NIWA_SESSION_IDS`, with
value `1` or empty, before the workspace-listed names. The existing
first-wins `add` means a listed name can't override it. Config validation
gains a new refusal for the name in `[session.before_remove].env`; no such
refusal exists today.

**Where the bit comes from.** `removal.Evaluate` reads no sessions: the
caller reads them with `ReadLiveness` and hands the rule one
`Unit.Liveness` verdict, plus `Unit.Sessions`. `Unit.Sessions` is not the
mapped set: `unitSessionFacts` keeps only dispatch-origin mappings, drops
watch reviews, and is empty on a store read error. So the bit doesn't key
on it. It is derived in one helper the callers share,
`sessionsEnded(liveness, ids)` in `internal/cli/pass_act.go`, from the
unit's `Unit.Liveness` and the session ids the caller already hands the
gate (`steps.sessionIDs[path]`, from `sessionIDsByInstance`, which lists
every mapping that names the path whatever its origin): true only when
`ids` is non-empty and `liveness` is `LivenessGone`. The helper is called
only after `Evaluate` returned a reap verdict for the unit, because
`rereadLiveness` passes no process listing and the process tree is read
by `Evaluate`'s own liveness check; `LivenessGone` covers all three facts
only once that verdict is in. For a mapped unit the verdict already
covers every mapped session:
`rereadLiveness` reads the target session with `ReadLiveness`, then reads
every other mapping that names the instance through `otherMappingsState`,
and returns `LivenessLive` or `LivenessUnreadable` if any of them is still
there or can't be read. So `LivenessGone` means every mapped session
ended. A unit let go as `LivenessStopped` on a
valid mark (a stopped session that is still listed, which a person's
retire of a marked unit goes through) is not ended under the three facts,
so it gets false and its gate answers as today; that keeps R5 intact. `removalGate.check`
and `ask` take the bit from their caller. Each caller passes `true` only from a value its own
liveness read produced in the same call:

| Step | Source of the bit |
|------|-------------------|
| reap (`pass_act.go`, the gate calls at lines 381 and 384) | `sessionsEnded` on the unit that evaluation let go |
| reap-backstop (`pass_act.go`) | always false: the backstop takes only instances no mapping names, and reads two of the facts through `guardLiveness` |
| retire (`reapOneUnit`) | `sessionsEnded`: true for a unit whose session reads gone, false for a marked unit let go as `LivenessStopped` |
| cleanup (`cleanup.go`) | always false: the gate is asked at line 538, before the process listing at line 551 |
| destroy, destroy-workspace (`destroy_preflight.go`) | always false: the preflight reads only whether Claude lists a session as running, the mapped one or another working in an instance that has a mapped one |
| worktree-sweep (`reap_worktrees.go`), watch-discard (`watch_discard.go`, `watch_open.go`, and the two `watch.go` callers, including the rollback through `discardStagedRecord`) | always false |

A unit with no mapped session gets false. So does any unit where one
mapped session reads live, quiet-but-resumable, or unreadable.

**Refusal by name.** A live session is refused before the gate is ever
asked, by the existing liveness check, and its message names the session.
That path doesn't change.

### koto

**`koto session needed --owner-ended <path>`.** The flag changes one case
in `session::needed`. A run that is non-terminal and readable, whose
lineage is fully read, stops counting as needed. Every other case is
unchanged: `Why::Unreadable`, `Why::RelationUnreadable` and
`Why::BucketUnchecked` still answer needed with their current line, and a
configuration that can't be loaded still exits 2.

**Wording.** Without the flag, `Why::Running` reads `has an unfinished run;
release it with koto cancel <name>`. The two compound cases keep their
unreadable half and replace "is running" the same way. The exit codes are
unchanged.

### dot-niwa

`[session.before_remove].command` becomes the two-line form in Decision 2.
`env` and `timeout` are unchanged. `[session.on_reap]` isn't touched.

### Data flow

```
ReadLiveness -> Unit.Liveness; Evaluate returns reap -> sessionsEnded(Unit.Liveness, steps.sessionIDs[path])
gate env: NIWA_REMOVE_SESSIONS_ENDED = "1" | ""
dot-niwa command: "1" -> --owner-ended
koto session needed [--owner-ended] PATH -> exit 0 | 1 | 2
niwa: 0 removes; else keeps with the last line
```

## Implementation Approach

The pieces land in an order where each is inert until the next arrives.

1. **koto: the flag and the wording** (`src/session/needed.rs`,
   `src/cli/session.rs`, the flag's declaration in `src/cli/mod.rs`, the
   CLI usage guide). Add `--owner-ended`, change the
   running wording, and test every case in the PRD's unreadable list with
   and without the flag. Released alone, nothing passes the flag.
2. **niwa: the finding** (`internal/cli/removal_gate.go`
   and its callers, the refusal in `internal/config/session.go`, the
   session-hooks guide). Add the environment value, the refused name, and
   the per-step source of the bit. Test that only the steps listed above
   set it, that a listed or inherited value never reaches the command, and
   that cleanup and destroy always pass it empty.
   Released alone, the current command ignores the value.
3. **dot-niwa: the command.** Pass the flag, once the koto pin carries a
   koto with it. The pin belongs to the session-authority change, so this
   step waits for that change to move it rather than moving it here.
4. **End-to-end check in a scratch workspace.** The milestone's three
   outcomes, run with niwa's test doubles: an ended session's instance
   holding a stopped run is removed and koto still lists the run with its
   log; a live session's removal is refused naming it; an unreadable koto
   keeps the instance with the unreadable line.

## Security Considerations

**Forging the finding.** The finding lets a removal through that koto
would have refused, so anyone who can set it can delete a directory with
an unfinished run in it. Four paths could carry a forged value:

- niwa's own environment, if the session being removed (or anything else)
  started niwa with `NIWA_REMOVE_SESSIONS_ENDED=1` set. The gate's
  environment is built from an allow-list, not copied from niwa's: only
  `PATH`, `HOME`, niwa's own values and listed names reach it, and niwa sets
  the new name before any listed one, so an inherited value never reaches
  the command. A test pins the allow-list.
- The workspace's `env` list. First-wins insertion already drops a listed
  value, and the new load-time check refuses the listing outright.
- The instance's own files. niwa reads none of them to compute the bit; it
  comes from the removal rule's in-memory result in the same call.
- The command line of a person running koto. The flag is a deliberate
  argument, not an ambient value, and it only releases runs. A person who
  can run koto by hand can already cancel the run.

**Mistaken or stale finding.** Under the flag, koto no longer backs up
niwa's liveness reading for an unfinished run, so niwa's removal rule
becomes the only guard for it. If the bit were wrong, the instance would be
deleted, and with it the working tree and any uncommitted work. The run's
record survives in koto's store, but a rebind needs a directory, so the
work in the tree is what's lost. Two things bound this. The bit comes from
the same evaluation that already decides removal for every instance
without an unfinished run, and the rule's repository check still keeps an
instance whose repositories hold work it can't prove is on a remote,
whatever the gate answers. And
the window between reading the facts and deleting is the one every
removal already has: the rule re-reads before removal, and `niwa resume`
takes the same instance lock the removal steps hold. Step 2 of the plan
confirms the lock in a test. What remains is the residual risk the owner
accepts with this design: a session that comes back between the re-read
and the delete, through a path that doesn't take the lock.

**Unreadable koto.** Every unreadable case keeps the path with or without
the flag, so a broken or tampered store can't turn the flag into a release.

**Trusted configuration.** The gate's command comes from the workspace's
configuration, which is trusted input today; an overlay that drops or adds
the flag changes only what koto is asked, as editing the command already
can. Replacing `koto` on `PATH` is a risk the gate already has and this
change doesn't widen.

**Output.** koto's new wording names a run; niwa already scrubs the
command's last line for control characters, bidi overrides and credentials
before printing it.

**Supply chain and secrets.** No new dependency, download or credential.

## Consequences

### Positive

- Reaps and retires of finished workers remove their instances without
  force, and the run they left stays readable. Cleanup and destroy keep
  today's answer.
- The unreadable keep and the continued-elsewhere release are unchanged.
- koto's answer stops calling an unfinished run "running" and tells the
  reader how to release it.

### Negative

- A three-repo change with an ordering, and one release step that waits on
  another change's koto pin.
- The gate's environment gains a value every workspace's command can see,
  and that other workspaces may start depending on.
- Runs left behind accumulate in koto's store until someone cancels them.

### Mitigations

- Each piece is inert alone, so the order can slip without harm.
- The value is documented with the other gate values, and its only valid
  value is `1`.
- koto's new wording names `koto cancel`, and the runs stay listed, so
  they're easy to find and release.
