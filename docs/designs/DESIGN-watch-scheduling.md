---
schema: design/v1
status: Draft
problem: |
  `niwa watch --once` stages a review session for each pull request where the
  developer is the directly requested reviewer, but only when someone runs it.
  A developer who wants reviews picked up while they work has to remember to
  run it, or leave a loop running in a terminal, which is the resident process
  niwa has said it won't keep. niwa has no documented way to run the pass on a
  schedule, and nothing says what a pass started by a timer finds in its
  environment (PATH, HOME, GitHub and Claude credentials) or what happens when
  passes are missed, overlap or fail.
---

# DESIGN: Watch scheduling

## Status

Draft

## Context and Problem Statement

`niwa watch --once` is a single-shot verb. One pass polls GitHub for open pull
requests where the developer is the directly requested reviewer, intersects
them with the repos in the workspace, prunes staged records whose sessions are
gone or stale, and stages a review session (a background Claude Code session
under the developer's real HOME and daemon, contained by `watch_sandbox`) for
each pull request that needs one, up to the `watch_max_staged` cap. It then
exits. The pass must run from inside a workspace: it classifies its working
directory and refuses when there's no workspace root above it.

Nothing runs that pass unless the developer does. The value of the watcher is
that a review is drafted and waiting by the time the developer looks, and that
only holds if the pass runs without them. Today the options are running it by
hand or wrapping it in a shell loop, and the loop is a resident process that
niwa has deliberately avoided: `watch --once` was built as a stateless verb so
that a scheduler could drive it.

There is one resident niwa process on a host already: the session watcher,
`niwa observe run` (see `docs/guides/session-watcher.md`). It records sessions
`niwa dispatch` started and exits when none are left. Review sessions that
`niwa watch` stages carry no dispatch marker, so the observer neither records
nor wakes them, and it doesn't stage reviews. Every niwa command, `watch --once`
included, starts the observer when a marker exists and no observer holds its
lock. That restart is the only way a pass touches the observer.

What's missing is the piece that runs `watch --once` on an interval, and the
specification of everything around it: which scheduler drives it on macOS and
on Linux, how the developer installs, inspects and removes it, how often it
runs, what a pass started by a timer finds in its environment (a timer doesn't
inherit the developer's shell PATH, exported `GITHUB_TOKEN`, or D-Bus session),
and what happens when the host sleeps through an interval, when two passes
would overlap, and when a pass fails.

### Scope

In scope:

- The driver that runs `niwa watch --once` on an interval, on macOS and Linux.
- How scheduling is installed, inspected and removed, and how the interval is
  set.
- The environment a scheduled pass runs in and how it finds the binaries and
  credentials it needs.
- Missed intervals, sleep, overlapping passes and failed passes.
- How a scheduled pass relates to the observer.
- What a harness-scheduled routine would be, as a convenience alongside the
  default.

Out of scope:

- What a watch pass does: selection, staging, continuation, the freshness
  check, the staged cap, and containment (`watch_sandbox`) are unchanged.
- The lineage, grant and level of the review launch.
- Native Windows. The watch sandbox supports Linux, macOS and WSL2, and this
  design covers the schedulers of the first two. WSL2 is treated as Linux,
  with the caveat Solution Architecture gives.
- Notifying the developer when a review is staged, or curating the staged
  inbox.

## Decision Drivers

- **No new resident process.** Between intervals, the only niwa process on the
  host may be the observer. Whatever drives the pass must hold nothing open
  between passes.
- **Local first.** The pass reads local workspaces and starts local sessions
  under the developer's own Claude daemon, so the driver has to run on the
  developer's machine, as the developer, without a network service in the loop.
- **Containment unchanged.** A scheduled pass must refuse, contain and cap
  exactly as a hand-run pass does: `watch_sandbox`, `watch_max_staged` and the
  host-side check `niwa watch open` runs apply as they are.
- **The environment is the hard part.** A pass started by launchd, systemd or
  cron gets a minimal environment. The pass needs `claude`, `gh` and `git` on
  PATH, a GitHub token, and the developer's real HOME and Claude
  configuration, and the review session it launches inherits the pass's
  environment. Getting this wrong fails silently, every interval.
- **Inspectable and removable.** A developer must be able to see that
  scheduling is on, when it last ran and how that went, and take it out
  completely, without knowing launchd or systemd.
- **Level-triggered passes.** Each pass reads the current set of review
  requests, so a missed interval loses nothing: the next pass sees the same
  requests. Catch-up and exactly-once delivery aren't needed.
- **Credentials never land in unit files.** Unit files and crontabs are plain
  text in the developer's home; a token written there outlives its rotation
  and leaks into backups.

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
