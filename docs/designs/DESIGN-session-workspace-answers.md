---
schema: design/v1
status: Draft
problem: |
  The session watcher's decision table reads three facts that only niwa
  keeps (mode, wait record, last person activity). A workspace whose own tools
  know more has no way to feed an answer in. Adding one means running a
  workspace's command from inside the observer, unattended, as an extra input
  to the same table and the same act-path re-reads, without opening a second
  decision path, slowing a pass past its interval, or letting any failure push
  a session forward.
upstream: docs/prds/PRD-session-workspace-answers.md
---

# DESIGN: session-workspace-answers

## Status

Draft

## Context and Problem Statement

niwa's observer (`niwa observe run`) passes over dispatched sessions every 120
seconds. For a session standing on a permission prompt or a question dialog it
builds a `DecideInput` and calls `observe.Decide`, a pure function in
`internal/observe/decide.go`. The facts it decides from come through one seam:
`Config.Facts`, which package cli sets to `observerFacts`
(`internal/cli/observe.go`). That function reads the session's
`niwa.session.facts/v1` document and returns `SessionFacts{Mode, Wait,
LastPersonActivity}`. On an armed host an `act` runs `niwa retask` as the
`observe` caller; retask's `PreStop` and `PreDeliver` hooks check the armed
marker, then niwa's authority check for the point `observe-unstick`, then
`observeFactsRefusal`, which reads the facts again and hand-copies the
fact-dependent rows of `Decide`.

The PRD asks for three named questions about such a session, `mode`,
`leave-standing` and `reason-gone`, each answered by niwa as today and each
optionally pointed at a command in the workspace's `.niwa/workspace.toml`. A
command can only hold a session back or retire a reason it gave itself; it
never replaces niwa's own answer and never answers a dialog. Anything a command
can't settle (a non-zero exit, a timeout, a start failure, unreadable or
oversize output, an answer for another session or dialog, `undecided`, or an
unparseable configuration file) leaves the session standing with a named reason
word, counts no attempt, and is decided again next pass.

That creates several technical problems the code doesn't solve today:

- **Running a process from the observer.** The `internal/observe` package is
  forbidden by `import_test.go` from starting processes or importing
  `internal/cli`. The only process runner of this kind is the
  `[session.before_remove]` gate in `internal/cli/removal_gate.go`, which
  answers with its exit status alone and is tied to removal.
- **Dialog identity.** The kept state (`UnstickState` in
  `internal/observe/unstick_store.go`) knows a dialog only by its class and
  first-seen time, so two permission prompts in a row look like one dialog.
  The PRD requires a leave to cover only the dialog it was asked about, and
  the request to name that dialog's call.
- **A recorded reason that survives restart.** A command's `leave` reason must
  be kept with the session's unstick state and read back on later passes.
- **When to ask.** A command is asked only for a session niwa's own rows would
  otherwise get moving (`act` or `would-act` with reason `nobody-there`). The
  act path's re-reads before the stop and before the wake run under the
  instance lock and must ask again.
- **Time.** Passes are serial; one pass may spend at most 30 seconds on answer
  commands, each run is capped at its own limit (5 s default, 20 s maximum),
  and sessions skipped for budget go first next pass.
- **Record.** Decision lines (`DecisionLine` in `internal/observe/record.go`)
  have no field for a question or a command; the new reason words must join
  the `decisionReasons` table that renders the guide's reason table.

## Decision Drivers

- **One decision path (PRD R10).** Answers must enter the existing decision
  table and the existing act-path re-reads, so the authority check, the limits,
  the person window, the dialog wait and the armed gate all still apply in
  their current order. No second place decides a session.
- **Nothing configured means no change (R3).** With no `[session.answers]`
  table, the decision lines, reason words, timing and acts must be
  byte-for-byte today's, and no process starts. Existing tests must pass
  unchanged.
- **Additive only (R5).** A command can add `interactive` or a `leave`
  reason, or drop a reason it gave earlier. Nothing it says can drop niwa's own
  interactive or wait-record hold.
- **Fail safe (R9).** Every failure reads as "leave alone" with its own
  reason word, and never as a reason having gone.
- **Bounded time and output (R14, R15).** 5 s default, 20 s maximum per run,
  30 s per pass, process-group kill, 64 KiB read, 200-byte sanitized quote.
- **A contract an outsider can implement (R6, R12, R16).** The wire format must
  be simple enough for a shell script, versioned, and documented with a
  copyable example.
- **Package boundaries.** `internal/observe` stays free of process starts;
  command running lives in package cli, as `before_remove` does.
- **Reuse over new machinery.** The `before_remove` runner's mechanics (sh -c
  from the workspace root, fixed environment, process group, scrubbed quote)
  are already reviewed; sharing them beats a second copy.
- **Workspace trust only (R13).** Commands come only from the workspace
  configuration file, read per pass, never from a plugin.

## Considered Options

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
