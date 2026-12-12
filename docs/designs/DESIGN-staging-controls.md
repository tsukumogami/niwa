---
schema: design/v1
status: Draft
problem: |
  A scheduled `niwa watch --once` pass decides what to stage from the poll,
  the staged records and the staged cap, and nothing else. It has no
  per-workspace setting to stop staging, no ledger of when it staged, no
  record of a staged review's source or draft state to order by, and no
  bulk removal path. Four controls (pause, a priority list, discard by
  source, a rolling staging limit) have to be added to that pass and to
  three new commands without a resident process and without changing the
  staged cap.
upstream: docs/prds/PRD-staging-controls.md
---

# DESIGN: staging controls for scheduled watch passes

## Status

Draft

## Context and Problem Statement

`niwa watch --once` is one pass: it takes the workspace's pass lock, polls
GitHub for pull requests where the developer is a requested reviewer, prunes
staged reviews whose PR closed or whose session is gone, decides what to do
with each PR, and stages or continues reviews. `niwa watch schedule install`
runs the same pass as `niwa watch --once --scheduled` from a systemd user
timer, a crontab block or a launchd agent. Nothing runs between passes
except the session watcher (`niwa observe run`), which only records.

The pass lives in `runWatchPass` (`internal/cli/watch.go`). The order that
matters here is: prune, then a staging budget computed from the staged cap
(`StageBudget`, the smaller of the per-pass bound of three and the room
under `watch_max_staged`, default 5), then the decision from
`internal/watch` (`Decide`, which sorts PRs oldest first by creation time,
then repository and number), then a switch over each decision that stages,
continues or skips. When the budget runs out, the pass prints the cap
message and counts the rest as deferred. The schedule's outcome record
(`watch-status.json`, `PassStatus`) keeps the last pass's `staged` and
`deferred` counts, and `niwa watch schedule status` prints them in text and
in `niwa.watch.schedule.status/v1` JSON, reading local files only.

Each staged review is a `StagedRecord` in the workspace's watch state: its
handle, owner, repository, number, URL, the instance it runs in, the head it
was dispatched against, the Claude Code session id and short id, the reap
key, whether its continuation halted, and a settings digest. A record has no
source, no time it was staged, and no draft flag. Removing one goes through
`discardStagedRecord`, the path a pass uses for a dismissed review: it stops
the Claude Code session (`claude stop`), removes it (`claude rm`, never with
the option that discards unpushed work), runs the workspace's pre-removal
check and the on-reap command, and keeps the PR recorded at the head it was
staged against so the next pass doesn't stage it again.

What the controls need, then, is new state and a few new decision points in
one pass, plus three commands that read or change that state:

- **Pause** needs a per-workspace flag the pass reads before it stages or
  continues anything, a record of what paused passes saw, and a resume that
  reports from that record without a network call (PRD R1 to R7). Pause and
  resume take the pass lock with the 60-second wait the schedule commands
  already use, so a running pass finishes under the old setting.
- **The priority list** needs every staged record to carry what the order is
  computed from: the source, the request's age (for GitHub, the PR's
  creation time) and whether it's a draft, stored when the pass stages or
  continues it, since the list makes no network call (R8 to R11). The order
  is ready before draft, then oldest first, then repository and number, and
  uses no text the PR's author writes.
- **Discard by source** needs a loop over `discardStagedRecord` under the
  pass lock that never forces a removal, reports each failure with its
  reason, and exits non-zero on any (R12 to R18). It lists what it will
  remove and asks at a terminal, with `--yes` for scripts.
- **The staging limit** needs a per-user ledger of when each new staging
  happened, shared by every workspace on the host and updated one pass at a
  time, so the pass can count stagings in the last 24 hours and shrink its
  budget to what the limit has left (R19 to R24a). Continuations aren't
  counted. Held requests are attributed to the limit or to the cap, and the
  outcome record gains a `held_by_limit` count next to `deferred`.

Each of these has to be added without a resident process (R25), without
changing the cap's values or letting more sessions live than it allows
(R26), identically under every driver and in a hand-run pass (R27), by
adding fields only to the status JSON (R28), with state kept in niwa's
per-workspace and per-user directories (R29), and with the source passed
as data so a second source adds an entry rather than a command (R30).

## Decision Drivers

- **No resident process.** Every control acts when a pass or one of the new
  commands runs. A pause that ends at a set time, or a ledger that ages
  itself, would need one, so neither is allowed.
- **The staged cap stays the floor.** `watch_max_staged`, its default of 5
  and the per-pass bound of three keep their meaning. The limit and pause can
  only make a pass stage less, never more.
- **One code path for every driver.** The controls sit inside the pass, so
  systemd, cron, launchd and a hand-run pass all get them without
  driver-specific code.
- **Local reads for every report.** Resume, `niwa watch staged` and
  `niwa watch schedule status` read local files only, so they work offline
  and never block on GitHub.
- **Additive state.** New fields on the staged record and on the outcome
  record have to read back from files written by today's niwa, and today's
  readers have to keep working on files written by the new one.
- **Safe concurrency.** Passes in two workspaces can run at once, and a
  developer can run pause, resume or discard while a scheduled pass holds the
  lock. Per-workspace state is guarded by the existing pass lock; the shared
  ledger needs its own.
- **Testable without live sessions.** Contained review sessions can't run on
  the build host, so every behavior has to be reachable from tests with a
  recorded poll, a stubbed Claude Code, an injectable clock and an
  injectable lock timeout.
- **A second source plugs in.** The source is a value on the record and an
  entry in a registry the commands read, so adding one (Slack threads are the
  next) adds no command or flag, and the shared cap, lock and limit cover it.

## Considered Options

### Decision 1: where pause lives and how the pass reads it

Resolved inline.

Pause has to stop new stagings and continuations in every pass, scheduled or
hand-run, while the timer stays armed and the install's files stay untouched
(R1, R3). Resume has to report what arrived from local state alone (R5), and
schedule status has to show the pause without a network call (R6). The
state must stay out of the repositories and the workspace's shared
configuration (R29).

Key assumptions:

- The workspace key from `hostdir.WorkspaceKey` is stable for the
  workspace's life, as the schedule's install record and the pass lock
  already assume.

#### Chosen: a pause file in the workspace's host directory

`~/.niwa/w-<key>/watch-pause.json` holds `paused_since` and a `waiting` map
keyed by source and request identity, each entry with its kind (`new` or
`update`), the head seen, and when it was last seen. `niwa watch pause`
creates it and `niwa watch resume` reads and removes it, both under the
pass lock. The pass reads it after prune and before the budget: when the
file is present, the pass records every request it would have staged or
continued into `waiting`, prints the paused line, writes the file back and
stages nothing. Because the check sits after prune, prune keeps running.
Keying `waiting` by identity makes a request seen by three paused passes
count once (R4). The host directory is where the outcome record already
lives and where status already reads, so showing the pause there is a local
read.

#### Alternatives Considered

**A field in the workspace's `.niwa/watch` state.** That directory holds the
staged records and the handled file, inside the workspace root. It would
work, but status reads the host directory, not the workspace, and the
workspace directory is what a pass's review sessions can see. Rejected to
keep the pause beside the outcome record.

**A field in the schedule's install record.** Pause must work with no
schedule installed (R1), and install rewrites that record. Rejected.

**Stopping the timer** (disabling the systemd timer, editing the crontab
block, unloading the launchd agent). Changes the install's files and is
different per driver, against R1 and R27. Rejected.

### Decision 2: the staging ledger and the pass budget

Resolved inline.

The limit is the developer's own and counts new stagings from every
workspace on the host in any rolling 24 hours (R19, R20). Two passes in
different workspaces can run at once and must not exceed the limit between
them (R24a). A failed session creation doesn't count, a discarded staging
still does, and continuations never count (R24). Held requests are
attributed to one control (R23).

Key assumptions:

- Holding the ledger lock across up to three stagings, each a few seconds,
  is acceptable. A pass in another workspace waits on it with the usual
  60-second wait; if that runs out, it stages nothing new, says the ledger
  was busy, and still continues reviews.

#### Chosen: a per-user ledger under its own lock, held across staging

`~/.niwa/watch-ledger.json` lists one entry per new staging: the time, the
workspace key, the source and the request identity. A pass with a limit set
takes `~/.niwa/locks/watch-ledger.lock` just before its staging loop, drops
entries 24 hours old or older, and computes `left = limit - count`. Its
budget is `min(StageBudget, left)`. After each staging whose session was
created, it appends an entry and writes the file atomically. It releases
the lock after the loop. With no limit set, the ledger isn't read or
written and the pass does exactly what it does today. When requests are
left over, they count as `held_by_limit` if `left` was smaller than the
cap's room and as `deferred` otherwise, equal included. The next place
frees at the oldest counted entry plus 24 hours.

#### Alternatives Considered

**Counting `staged_at` on staged records across workspaces.** Discarded
records disappear, so a discard would give the place back, against the
PRD's rule that a discarded staging still counts. It also means listing
every workspace on the host. Rejected.

**Locking only around each read and append.** Two passes could both see
one place left and both stage, exceeding the limit. Rejected.

**A per-session budget passed to Claude Code at launch.** Claude Code would
enforce it, and the pass couldn't hold anything back or say why. Rejected
in the PRD and again here.

### Decision 3: what a staged record carries for ordering, and the source shape

Resolved inline.

`niwa watch staged` must list staged sessions ready before draft, oldest
first, then by repository and number, with no network call (R8 to R10), and
without using any text the PR's author writes (R11). The source has to be
data so a second source adds an entry, not a command (R30).

Key assumptions:

- The GitHub search payload carries `draft` for each PR; `PRRef` keeps
  `created_at` today and gains `Draft` with no extra GitHub call.

#### Chosen: four optional fields on the staged record and a source registry

`StagedRecord` gains `source` (absent reads as `github`), `created_at`,
`draft` and `staged_at`. The pass sets all four when it stages a review and
refreshes `created_at` and `draft` each time it continues or keeps one, so
a PR that left draft moves up on the next pass. A small registry in
`internal/watch` maps a source name to its identity, age and draft readers
and its discard steps; `github` is the only entry. `watch.Order` is a pure
function over records that `niwa watch staged` and discard both use. A
record written before this change has no `created_at`; it sorts last within
its group, with the reason `opened unknown`, until the next pass fills it
in. Title, body and labels never reach the record, so they can't affect the
order.

#### Alternatives Considered

**Fetching PR data when listing.** Needs the network, against R10.
Rejected.

**Ordering by `staged_at`.** That's when niwa noticed the PR, not how long
it has waited, and it would put a draft noticed late above an older ready
PR. Rejected.

**A separate index of order inputs.** A second file to keep in step with
the records, for no gain over fields on the record. Rejected.

### Decision 4: discard by source

Resolved inline.

Discard must remove every staged session from one source in one command,
never force a removal, report each failure with its reason, keep a failed
session's record, exit non-zero on any failure (R12, R15), keep the PR
recorded at the head it was staged against (R16), not race a pass (R17),
and ask before acting unless told not to (R13).

Key assumptions:

- `discardStagedRecord` runs the pre-removal gate and the removal rule,
  destroys the instance and deletes the record, but calls neither
  `claude stop` nor `claude rm`. Discard adds those two calls before it.
- The handled entry written when the PR was staged stays, which is what
  keeps the next pass from staging it again at the same head.

#### Chosen: a command that loops the existing discard path under the pass lock

`niwa watch discard --source <name> [--yes]` refuses an unknown source with
the registry's names, takes the pass lock (60-second wait, injectable for
tests), loads the source's staged records, and prints them in priority
order. At a terminal it asks; with `--yes` it doesn't; with neither it
refuses and changes nothing. For each record it stops the Claude Code
session (`realStopSession`), removes it from the agent view
(`realRemoveClaudeSession`, which never passes the unpushed-work option),
then calls `discardStagedRecord`. A refusal at any step (Claude Code
refuses, the record has no session id, the pre-removal check fails, another
niwa command holds the instance) is printed with its reason, the record is
kept, and the loop goes on. The command exits 1 if anything was kept.

#### Alternatives Considered

**Marking records for the next pass to discard.** Needs a pass to run,
gives the developer no result at their terminal, and can't report
failures. Rejected.

**A `--force` option.** The PRD forbids forced removal. Rejected.

### Decision 5: where the new commands live

Resolved inline. Found in review of the architecture as a choice the prose
had made without saying so.

The PRD names the commands, but they could have gone under
`niwa watch schedule` instead, since the schedule is what makes them
needed.

#### Chosen: subcommands of `niwa watch`

`pause`, `resume`, `staged` and `discard` sit beside `open` and `schedule`.
Pause, the list and discard all apply to a pass run by hand as much as to a
scheduled one, and must work with no schedule installed.

#### Alternatives Considered

**Under `niwa watch schedule`.** Ties the controls to an install they don't
need and reads as if they stop working when the schedule is removed.
Rejected.

## Decision Outcome

The four controls hang off one pass and two new pieces of state. The pass
now runs: lock, poll, prune, read the pause file (if paused: record waiting
requests, print the paused line, stop), compute the cap budget, and, when a
limit is set, take the ledger lock and shrink the budget to what the limit
has left. It then decides, stages and continues as today. Each new staging
writes the order fields on its record and an entry in the ledger. The
outcome record gains `held_by_limit` beside `deferred`, plus the pause
fields that status shows.

The three commands sit beside the pass and read the same files.
`niwa watch pause` and `resume` write and read the pause file under the
pass lock. `niwa watch staged` reads the staged records and orders them with
`watch.Order`, with no lock and no network. `niwa watch discard` takes the
pass lock and runs the dismissal path once per record. The limit is one
more `[global]` key, set with `niwa config set watch-daily-stage-limit`.

Pause wins over the limit because the pause check returns before the
budget is computed, so a paused pass reports nothing held. The staged cap is
untouched: the limit can only shrink the cap's budget and pause stages
nothing, so neither can let more sessions live than the cap allows. Every
driver runs the same `niwa watch --once --scheduled`, so all three get the
controls with no driver code. The source registry is the single place a
second source registers; staged, discard, the ledger and the waiting map
already carry the source as a value.

## Solution Architecture

### Overview

Every control runs inside `niwa watch --once` or inside one of three new
`niwa watch` subcommands. Two new files hold the state: a pause file per
workspace in its host directory, and one staging ledger per user. The
staged record gains four optional fields that `niwa watch staged` orders
by, and the outcome record gains a held count and the pause fields. A source
registry names the one source there is today, `github`, so nothing else
hard-codes it.

### Components

- **Pass (`internal/cli/watch.go`, `runWatchPass`).** Two new steps go
  between prune and the decision switch. The pause step reads the pause
  file; when it's there, it adds every request the decision would stage or
  continue to the file's `waiting` map, writes it back, prints
  `staging paused since <time>: <n> waiting`, records the pause in the
  outcome record and returns as a completed pass. The limit step runs only
  with `watch_daily_stage_limit` set: it takes the ledger lock, prunes and
  counts the ledger, and passes `min(StageBudget, left)` to the switch in
  place of `StageBudget`. The staging branch writes the order fields on the
  new record and appends to the ledger once the session exists. The
  continuation and keep branches refresh `created_at` and `draft`.
- **Pause store (`internal/watch/pause.go`, new).** `LoadPause`,
  `SavePause`, `ClearPause` over `~/.niwa/w-<key>/watch-pause.json`, written
  atomically like `watch-status.json`. A missing file means not paused; a
  file that doesn't parse is an error naming the path.
- **Ledger (`internal/watch/ledger.go`, new).** `OpenLedger(home, now)`
  takes `~/.niwa/locks/watch-ledger.lock` with the same `filelock` helper
  the pass lock uses, reads `~/.niwa/watch-ledger.json`, and drops entries
  with `now - at >= 24h`. It offers `Count()`, `Oldest()`, `Append(entry)`
  and `Close()`. A missing file is empty; one that doesn't parse fails the
  pass with the path named.
- **Order (`internal/watch/order.go`, new).** `Order(records) []Ranked`
  sorts ready before draft, then `created_at` ascending, then repository and
  number, and returns each record with its reason string.
- **Source registry (`internal/watch/source.go`, new).** A map from name to
  a `Source` value: its name, how it builds a request identity, and whether
  its records carry a draft flag. `SourceOf(rec)` returns `github` when the
  field is empty. The CLI looks up names here for `--source` and for the
  refusal message.
- **Commands (`internal/cli/watch_pause.go`, `watch_staged.go`,
  `watch_discard.go`, new).** `niwa watch pause`, `niwa watch resume`,
  `niwa watch staged [--json]` and `niwa watch discard --source <name>
  [--yes]`, registered on `watchCmd` beside `open` and `schedule`.
- **Config (`internal/cli/config_watch.go`, `internal/config`).**
  `[global].watch_daily_stage_limit`, a non-negative integer, with
  `niwa config set watch-daily-stage-limit <n>` and
  `niwa config unset watch-daily-stage-limit` built like the
  `watch-max-staged` pair.
- **Status (`internal/watch/passstatus.go`, `internal/cli/watch_schedule.go`,
  `internal/clidoc`).** `PassStatus` gains `held_by_limit`, and status gains
  a `pause` object (`paused`, `since`, `waiting`), all omitted when empty so
  today's readers are unaffected. The text form adds `held by limit <n>`
  to the last-pass line and a `paused since <time>, <n> waiting` line.

### Key Interfaces

```go
// internal/watch/state.go
type StagedRecord struct {
    // existing fields unchanged
    Source    string `json:"source,omitempty"`     // "" reads as "github"
    CreatedAt string `json:"created_at,omitempty"` // request age, RFC 3339
    Draft     bool   `json:"draft,omitempty"`
    StagedAt  string `json:"staged_at,omitempty"`
}

// internal/watch/pause.go
type Pause struct {
    Since   string                 `json:"paused_since"`
    Waiting map[string]WaitingItem `json:"waiting"` // key: source + "|" + identity
}
type WaitingItem struct {
    Kind     string `json:"kind"` // "new" or "update"
    Head     string `json:"head"`
    LastSeen string `json:"last_seen"`
}

// internal/watch/ledger.go
type LedgerEntry struct {
    At        string `json:"at"`
    Workspace string `json:"workspace"`
    Source    string `json:"source"`
    Identity  string `json:"identity"`
}

// internal/watch/order.go
type Ranked struct {
    Record StagedRecord
    Reason string // "ready, opened 2026-12-10T09:00:00Z"
}
func Order(recs []StagedRecord) []Ranked

// internal/github/pulls.go
type PRRef struct {
    // existing fields unchanged
    Draft bool // from the search payload's draft field
}
```

The status JSON stays `niwa.watch.schedule.status/v1` and only gains fields:
`last_pass.held_by_limit` and a top-level `pause` object. `niwa watch staged
--json` prints a new `niwa.watch.staged/v1` document with a `sessions` array
in priority order, each with `source`, `request`, `handle`, `state`,
`reason` and `open`, and is added to `docs/guides/program-results.md` and
`internal/clidoc`.

Resume's count reads only the pause file. `new` items are those with no
staged record; `update` items are those whose staged record's head differs
from the item's head. An item whose PR the last paused pass saw closed or
no longer requested is removed from `waiting` by that pass, and an item now
staged at the same head is skipped, so the printed count matches R5.

### Data Flow

```
timer or hand
     |
niwa watch --once [--scheduled]
     |-- pass lock (~/.niwa/locks/w-<key>.lock)
     |-- poll GitHub -> []PRRef (created_at, draft)
     |-- prune staged records
     |-- pause file present? -- yes --> update waiting, outcome {paused}, exit 0
     |-- StageBudget (cap)                      (no)
     |-- limit set? -- yes --> ledger lock, count last 24h, budget = min(cap, left)
     |-- Decide -> stage / continue / keep
     |      stage: new session, record {source, created_at, draft, staged_at},
     |             ledger append (limit set)
     |      continue/keep: refresh created_at, draft
     |-- held: attribute to limit or cap; print limit line
     |-- outcome record {staged, deferred, held_by_limit}
     '-- release ledger lock, pass lock

niwa watch pause|resume  -> pass lock -> pause file
niwa watch staged        -> staged records -> Order -> text or JSON
niwa watch discard       -> pass lock -> Order(source's records) -> confirm
                            -> per record: claude stop, claude rm, discardStagedRecord
```

### How each user-facing outcome is checked

The feature has to show three things. For each, the automated check runs in
CI with a recorded poll, a stubbed Claude Code and an injectable clock, and
the live check runs on a real host after the release, because contained
review sessions can't run on the build host.

- **A developer with scheduled watching pauses staging while heads-down and
  sees what arrived meanwhile.** Automated: a pass test with the pause file
  present and two never-staged PRs in the poll asserts no stub `claude`
  launch, the paused line with `2 waiting`, and an unchanged staged
  directory; a resume test asserts the split count line; an install test
  for each driver asserts the unit files, crontab block and plist are
  byte-for-byte unchanged around pause and resume. Live: pause, get
  requested on a PR, wait one interval, see nothing new in the agent view,
  resume, see `1 arrived while paused`, see the review staged after the
  next interval.
- **They see staged sessions in priority order and discard a source's batch
  in one action.** Automated: an `Order` table test over draft, age and tie
  cases; a `niwa watch staged` test with the GitHub endpoint unreachable;
  a discard test asserting the stub received `stop` and `rm` for each
  session and no force option, the records are gone, the handled entries
  remain, and the next pass stages none at the same heads. Live: run
  `niwa watch staged`, then `niwa watch discard --source github`, and check
  Claude Code's agent view lists none of them.
- **They hold staging inside a limit with the reason shown.** Automated:
  pass tests with the clock fixed and a seeded ledger cover limit below cap
  room, cap below limit, equal, limit 0, the exact 24-hour edge, two
  workspaces sharing one ledger, continuation with the limit reached, and
  the unset limit matching today's output; a status test reads
  `held_by_limit` back in text and JSON. Live: set a limit below the number
  of waiting requests, let a pass run, and read `staging limit` in the pass
  output and in `niwa watch schedule status`.

## Implementation Approach

The four controls ship together in this feature; the order below is the
build order, each phase one pull request that leaves `main` working.

### Phase 1: record fields, source registry and order

Add `Draft` to `PRRef` from the search payload, the four optional fields to
`StagedRecord`, the source registry and `watch.Order`. The pass writes the
fields on stage and refreshes them on continue and keep. Nothing reads them
yet except tests.

Deliverables:

- `internal/github/pulls.go`, `internal/watch/state.go`,
  `internal/watch/source.go`, `internal/watch/order.go` and their tests
- the field writes in `runWatchPass`

### Phase 2: `niwa watch staged`

The list command over `Order`, with `--json` and its schema entry. Depends
on Phase 1.

Deliverables:

- `internal/cli/watch_staged.go`, `internal/clidoc` entry,
  `docs/guides/program-results.md` section, `docs/guides/watch-reviews.md`
  section

### Phase 3: `niwa watch discard --source`

The discard loop under the pass lock, the confirmation, the failure report
and the exit code. Depends on Phases 1 and 2 (order and registry).

Deliverables:

- `internal/cli/watch_discard.go` and tests with the stubbed Claude Code
- guide section

### Phase 4: pause and resume

The pause store, the pass's pause step, the two commands, and the pause
fields in status. Depends on Phase 1 (source in waiting keys).

Deliverables:

- `internal/watch/pause.go`, `internal/cli/watch_pause.go`, the pass step,
  `PassStatus` and status printer changes, guide sections in
  `watch-reviews.md` and `watch-scheduling.md`

### Phase 5: the staging limit

The config key and its set and unset commands, the ledger and its lock,
the pass's limit step, held attribution, the limit line and
`held_by_limit` in the outcome record and status. Depends on Phase 1 and on
Phase 4's status changes.

Deliverables:

- `internal/watch/ledger.go`, `internal/cli/config_watch.go`, the pass step,
  `PassStatus` field, guide sections

### Phase 6: functional scenarios and the live check list

`@critical` Gherkin scenarios for pause, staged and discard against the
local git server and stubbed Claude Code, and the post-release live check
steps added to the watch guides.

Deliverables:

- `test/functional/features/watch-staging-controls.feature`
- the live check list in `docs/guides/watch-reviews.md`

## Security Considerations

**What the controls read from outside.** The pass already reads the GitHub
search payload; this design stores two more of its values on each staged
record, `created_at` and `draft`. A PR's author controls its draft state
but not its creation time, so the most an author can do is mark their PR
ready, which is the signal the order is meant to honor. Title, body and
labels are never stored, so no author-written text reaches the order. The
waiting map and the ledger store the owner, repository and number GitHub
returned. Those are printed by resume, `niwa watch staged` and discard, so
the printers pass them through the same control-character stripping the
pass already uses for PR fields before they reach a terminal.

**Who can write the new files.** The pause file sits in
`~/.niwa/w-<key>/`, the ledger and its lock in `~/.niwa/`, and the order
fields in the workspace's `.niwa/watch/` records. A contained review
session is denied writes to `~/.niwa/` and to the workspace root's
`.niwa/` already, so a review session can't pause its own workspace, clear
the ledger to get past the limit, or rewrite a record to move up the list.
These files are only as trustworthy as the developer's own account, as the
outcome record and the install record already are. Each is written to a
temporary file in the same directory and renamed, so a crash leaves the old
or the new file, never half of one, and a symlink planted at the final path
is replaced rather than followed.

**Bulk removal.** Discard removes several sessions at once, so it keeps
every guard a single dismissal has: the workspace's pre-removal check,
niwa's removal rule, and Claude Code's own refusal to remove a session with
unpushed work, which discard never overrides. It lists what it will remove
and asks first unless `--yes` is given, and refuses to run unattended
without `--yes`. Source names are checked against the registry, and handles
read from disk are checked with `IsSafeHandle` before they're used in a
path, as `niwa watch open` already does.

**Bounded state.** The ledger drops entries older than 24 hours on every
read. The waiting map is capped at 1,000 entries, dropping the least
recently seen, so a long pause during a flood of requests can't grow the
file without bound; resume says when the cap was reached.

**Failing closed.** A pause file or ledger that doesn't parse fails the pass
with the path named and stages nothing, so a damaged file can't turn into
"not paused" or "no limit". A missing file is the normal empty state.

**Residual risk.** Anything running as the developer can edit these files,
lift a pause or reset the limit; that's the same exposure as the existing
config and outcome record and isn't a boundary this design adds. The limit
bounds how many sessions start, not what each one spends.

## Consequences

### Positive

- The developer can stop staging for an afternoon without removing the
  schedule, and learns what arrived when they come back.
- What's staged has an order anyone can reproduce from the records, and
  one command clears a source's batch with the same safety checks a
  dismissal gets.
- A busy day stays inside a staging count the developer chose, and the pass
  output and status say which control held what.
- No driver code changes and no process runs between passes; the staged
  cap means what it meant before.

### Negative

- The ledger lock serializes staging across workspaces while a limit is
  set; a pass that waits out the 60 seconds stages nothing new that time.
- The limit counts sessions, not cost, so a few large reviews can cost more
  than many small ones under the same limit.
- Records written before this change sort last in the list until the next
  pass fills their order fields.
- Resume's count is as of the last paused pass, so a PR closed after it is
  still counted.

### Mitigations

- The ledger is untouched with no limit set, so developers who don't use
  the limit see no locking change; with one set, a pass holds the lock for
  at most three stagings, and a pass that couldn't get it says so.
- The limit's behavior and the session-count trade-off are stated in the
  guide next to the setting.
- `opened unknown` makes an unfilled record's position explicit rather than
  silently wrong.
- The resume line's wording says the requests arrived, not that they still
  need review, and the next pass prunes anything closed.
