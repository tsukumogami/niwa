---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: intent
split_rationale: |
  Hard Constraint. The work lands in three repositories (tsukumogami/koto,
  tsukumogami/niwa, tsukumogami/dot-niwa), and dot-niwa may pass the new
  flag only after a koto release carries it and the workspace's koto pin
  moves to that release, so the units can't share one pull request.
tracking_level: none
upstream: docs/designs/DESIGN-dead-session-run-hold.md
milestone: "An ended session's unfinished run stops keeping its instance"
step_count: 4
---

# PLAN: An ended session's unfinished run stops keeping its instance

## Status

Active

## Scope Summary

niwa tells the removal gate when every session mapped to a path has ended
on its three liveness facts, koto stops keeping a path for an unfinished run
when told so while still keeping it for anything it can't read, and dot-niwa
connects the two. The removed instance's run stays in koto's store with its
log. This answers koto#921. niwa#688 and niwa#769 stay outside it, because each
changes how one of the three liveness facts is read, which this work rules
out. The run's anchor is left alone, and the after-removal hook keeps
closing it as today.

## Decomposition Strategy

Layered by repository, each layer inert until the next arrives. koto's flag
(step 1) and niwa's finding (step 2) can be built and released in either
order, because neither does anything until dot-niwa's command joins them
(step 3). Step 4 checks the milestone's three outcomes end to end in a
scratch workspace once all three are released.

## Steps

### Step 1: `koto session needed --owner-ended` releases a path held only by an unfinished run, and the plain answer stops saying "running"

**Goal**: In tsukumogami/koto, `koto session needed` gains an `--owner-ended` flag. Under it, a readable run that isn't terminal, whose lineage is fully read, no longer makes the path needed; every unreadable case answers as it does today. Without the flag, the running answer reads `has an unfinished run; release it with koto cancel <name>` instead of `is running`, and the two compound cases replace their "is running" half the same way. Exit codes don't change and nothing is written.

**Acceptance Criteria**:

- [ ] A path holding one readable non-terminal run exits 1 without the flag, printing a line that says the run is unfinished, names `koto cancel` and doesn't contain `is running`; with `--owner-ended` it exits 0.
- [ ] Without the flag, a non-terminal run whose continues relation can't be read, and one whose bucket successors can't be checked, each print a line that doesn't contain `is running` and whose unreadable half is unchanged.
- [ ] With `--owner-ended`, each of these still exits 1 (or 2 where it does today) with the same line as without the flag: an unreadable store, an unreadable run log, an unreadable header, an unreadable template, an unreadable continues relation, and successors the bucket can't be asked about.
- [ ] A terminal run and a run continued elsewhere answer the same with and without the flag.
- [ ] Hashing the store before and after a run with the flag shows no change.
- [ ] `koto session needed --help` and the CLI usage guide describe the flag.

**Check**: koto's hosted CI is the build of record. Every test builds its runs as fixtures under a scratch `KOTO_HOME` with every `KOTO_SESSION_*` name, `KOTO_SESSIONS_BASE` and `CLAUDE_CODE_SESSION_ID` unset; no test reads or writes a real store.

**Dependencies**: None

**Type**: feature

**Complexity**: testable

**Files**: `src/session/needed.rs`, `src/cli/session.rs`, `src/cli/mod.rs`, `docs/guides/cli-usage.md`

### Step 2: niwa tells the removal gate when every mapped session has ended

**Goal**: In tsukumogami/niwa, every gate environment carries `NIWA_REMOVE_SESSIONS_ENDED`, set by niwa before any workspace-listed name: `1` when the step's own liveness read found every mapped session gone on all three facts, empty otherwise. Reap and retire pass `1` only from that read; the age backstop (which only takes instances no mapping names), cleanup, destroy, destroy-workspace (which ask the gate before reading all three facts), the worktree sweep and the staged-review discard always pass it empty. Config loading refuses the name in `[session.before_remove].env`.

**Acceptance Criteria**:

- [ ] A shared helper, `sessionsEnded(liveness, ids)` in `internal/cli/pass_act.go`, called only after `Evaluate` returned a reap verdict, derives the bit from the unit's `Unit.Liveness` and the session ids the caller hands the gate (every mapping naming the path, any origin): true only when `ids` is non-empty and `liveness` is `LivenessGone`; a marked unit let go as `LivenessStopped` gets false.
- [ ] An instance whose only mapping came from the SessionStart hook (not dispatch), whose session reads gone, gets `1` on reap.
- [ ] A stub gate that dumps its environment shows `NIWA_REMOVE_SESSIONS_ENDED=1` for reap and retire of an instance whose one mapped session reads gone on all three facts, and an empty value for an instance with no mapped session, with two sessions of which one is live, and with a session whose state can't be read.
- [ ] Cleanup, destroy and destroy-workspace pass it empty in every case, and their order of reads and refusals is unchanged.
- [ ] A reap makes the same number of process listings and session reads with and without the change.
- [ ] The age backstop, the worktree sweep, the staged-review discard and the discard's rollback in `watch.go` pass it empty in every case.
- [ ] A test pins the gate's environment to its allow-list: with extra variables set in niwa's own environment, a stub gate that dumps its environment sees only `PATH`, `HOME`, niwa's own values and the listed names that are set.
- [ ] With `NIWA_REMOVE_SESSIONS_ENDED=1` in niwa's own environment and the name listed nowhere, an instance whose session is live is refused before the gate with a message naming the session, and the stub gate records no invocation.
- [ ] With `NIWA_REMOVE_SESSIONS_ENDED=1` in niwa's own environment, a stub gate called for an instance with no mapped session records an empty value.
- [ ] A configuration listing `NIWA_REMOVE_SESSIONS_ENDED` in `[session.before_remove].env` fails to load with an error naming the field.
- [ ] A live session's removal is still refused before the gate, naming the session.
- [ ] A test shows `niwa resume` can't reopen an instance while a removal step holds its lock, and that the removal re-reads the session's facts after taking it.
- [ ] `go test ./...` passes with no `koto` binary on `PATH`.

**Check**: In a scratch workspace under a temporary directory, with niwa's test doubles for the agent's records and the process listing, run each step against stub gates that record their environment. Never touch a real session or instance.

**Dependencies**: None

**Type**: feature

**Complexity**: critical

**Files**: `internal/cli/removal_gate.go`, `internal/cli/pass_act.go`, `internal/cli/pass.go`, `internal/cli/pass_marked.go`, `internal/cli/reap_worktrees.go`, `internal/cli/watch_discard.go`, `internal/cli/watch_open.go`, `internal/cli/watch.go`, `internal/cli/cleanup.go`, `internal/cli/destroy_preflight.go`, `internal/config/session.go`, `docs/guides/session-hooks.md`

### Step 3: dot-niwa passes the finding to koto

In tsukumogami/dot-niwa, `[session.before_remove].command` becomes the two-line form in the design's Decision 2 and passes `--owner-ended` to `koto session needed` only when `NIWA_REMOVE_SESSIONS_ENDED` is exactly `1`, once niwa and koto releases carry steps 1 and 2 and the workspace's koto pin, which the session-authority change owns, has moved to a koto carrying step 1. `[session.on_reap]` is untouched.

### Step 4: the milestone's three outcomes hold end to end

With all three released, a scratch workspace under a temporary directory, using niwa's test doubles, shows an ended session's instance holding a run stopped partway removed while koto still lists the run and returns its log, a live session's removal refused naming it, and an unreadable koto, or one slower than the gate's timeout, keeping the instance with that reason. It lands as a test script and its recorded output in tsukumogami/dot-niwa.

## Implementation Sequence

Each step lands as its own pull request in the repository named below;
step 4's pull request adds the end-to-end check, not a behavior change.

| Step | Repository | Depends on |
|------|------------|------------|
| 1 | tsukumogami/koto | none |
| 2 | tsukumogami/niwa | none |
| 3 | tsukumogami/dot-niwa | Steps 1 and 2, released, and the koto pin moved by the session-authority change |
| 4 | tsukumogami/dot-niwa | Step 3 |

Steps 1 and 2 can run beside each other. Step 3 must not land before the
pinned koto carries the flag: an older koto refuses an unknown flag, which
would keep every path, safe but noisy.
