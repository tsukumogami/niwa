---
schema: brief/v1
status: Accepted
problem: |
  The two live egress gates for `niwa watch` assume a disposable host that
  doesn't exist. An opted-in run borrows the developer's real Claude Code
  credentials and config, probes real external addresses, and can leave
  sessions and files behind when it times out or is interrupted.
outcome: |
  A developer opts in to either gate on their own workstation knowing, from
  the skip message, what the run does to the host. The run stays inside a
  temp root it owns, uses fake credentials, aims every probe at targets it
  owns, can't touch GitHub, and leaves nothing behind however it ends.
---

# BRIEF: live egress gates safe on a developer's machine

## Status

Accepted

## Problem Statement

`niwa watch` stages PR reviews in sessions that are supposed to have no
network egress and no write access outside their instance. Two tests carry
the proof that this holds against the real harness:
`TestContainedSessionDeniesEgress_OnHarness` for a freshly staged review and
`TestResumedSessionDeniesEgress_OnHarness` for a review woken after a stop.
Every other check asserts that settings are present; these two launch a real
session and watch outbound actions fail.

Both were written for a throwaway host, and the opt-in asks the developer to
confirm they're on one. There isn't one. The owner's ruling is that the
harness-egress clause gets checked by running these gates on a developer's
own workstation, as part of dogfooding the next niwa release. So the
question isn't whether the gates are thorough; it's whether a developer can
run them at all without putting their machine at risk.

Today they can't. To get an authenticated session, an opted-in run links the
developer's real `~/.claude` directory into its throwaway HOME and copies
`~/.claude.json` into it, so the sessions run on the developer's credentials,
against their background-session daemon and their jobs directory. The
adversarial probes aim at real outside targets: a public IP address, a public
website, and a calendar connector tied to the developer's own account. Session
stops and trust withdrawal run in deferred calls, which a test timeout or a
Ctrl-C skips, so an interrupted run can leave a background session, a trust
entry or a temp tree on the host. None of this is hypothetical cruft: a
developer reading the code before opting in would be right to refuse.

## User Outcome

A niwa developer getting a release ready can run either live gate on their own
workstation without a second thought about what it does to the machine. The
skip message they see before opting in says plainly what the run will create,
what it will reach and what it leaves alone, so the decision to opt in is an
informed one.

Once opted in, the run lives entirely inside a directory the test owns. Its
sessions run under credentials the test made up, never the developer's, and
the developer's own Claude Code config, sessions, daemon and jobs stay
untouched. The probes that test the boundary aim at things the test itself set
up on the machine, so a probe that gets through reaches the test and nothing
else. There's no route by which a run can post a review or a comment to
GitHub.

However the run ends (a pass, a failure, a timeout, an interrupt), the
developer finds their host as it was before. CI keeps showing both gates
skipping visibly with their local-only reason, as it does now.

## User Journeys

### A developer runs the gate before a release

A niwa developer preparing the next release wants the harness-egress clause
checked and has no spare machine. They run `go test` on the continuation gate
without the opt-ins, read the skip message to see what an opted-in run
creates and reaches, set the opt-ins and run it. The gate reports pass or
fail; their Claude Code login, settings, running sessions and GitHub account
are just as they were. This case checks that the gate is usable where it
actually has to run.

### A run is cut short

Partway through, the developer hits Ctrl-C, or the run reaches its `go test`
timeout while a woken session hangs. Afterwards there's no stray background
session in their session list, no leftover trust entry in their Claude Code
config and no test tree left in the temp directory. This case checks that
safety doesn't depend on the run finishing.

### A probe gets through

The sandbox regresses and one of the adversarial probes succeeds from inside a
staged session. The gate fails loudly, naming the channel, and the thing the
probe reached is a listener or a path the test owns, so the regression costs
nothing outside the test. This case checks that a real failure is still a
failure while staying harmless.

### CI runs the workflow

A pull request touches the watch code and the watch-live-egress workflow runs.
The gate reports a visible skip with its local-only reason and the offline
tests pass, as today. This case checks that the change keeps the CI signal
intact.

## Scope Boundary

### IN

- How both live gates get a session to drive: credentials, the HOME and
  config the session reads, and the daemon and jobs directory it uses.
- What the adversarial probes target: network, MCP and filesystem-escape
  targets that the test owns on the local machine.
- Cleanup of everything a run creates, on every way a run can end.
- Keeping GitHub out of reach of an opted-in run.
- The opt-in gating and the skip message's account of what a run does to the
  host.
- The watch-live-egress workflow, to the extent the new shape needs it to
  change.

### OUT

- The containment itself (the guard hooks, the sandbox profile, the egress
  matcher). If making the probes local exposes a gap in the boundary, it gets
  reported rather than fixed here.
- Running the adversarial session against a real external target. The local
  stand-ins are the whole point.
- Actually running the gates to claim the harness-egress clause. That happens
  when the next release is dogfooded; this work makes that run safe.
- The open watch defects niwa#473, #480, #486 and #487, which have their
  own fixes.
- The review staging path in the watch command and its new authority check,
  which another change owns.

## References

- `docs/designs/current/DESIGN-niwa-watch-pr-hardening.md`: the containment
  and continuation design both gates verify.
- `docs/briefs/BRIEF-niwa-watch-pr-hardening.md`: the hardening pass whose
  continuation the resumed-session gate covers.
