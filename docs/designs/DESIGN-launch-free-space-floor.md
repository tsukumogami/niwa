---
schema: design/v1
status: Accepted
problem: |
  `niwa dispatch` starts a launch without reading the host first. On a
  machine that's short of disk it clones every repo in the new instance,
  starts a session, and then fails partway through or crowds out the work
  already running there. The only guard today is a free-space floor that
  people and launch tooling outside niwa check by hand before each launch,
  with a different number per machine and nothing that keeps those numbers
  in step.
decision: |
  An admission check runs on the launch path of `niwa dispatch` and
  `niwa create`, after the opportunistic reap and before the provisioner's
  first write. Its first input reads free disk with statfs on the volume that
  holds the workspace root and compares it with a floor in GiB. Under the
  floor, the launch exits non-zero having created nothing, and the message
  names the resource, the reading, the floor and where the floor came from,
  then gives the way out: the remover's verdicts (what reap would remove, and
  what it keeps and why), plus an optional hint line the workspace sets.
  `--skip-admission` launches anyway and says the floor was bypassed. The
  floor comes from `[global.admission] disk_floor_gib` on the machine, else
  `[session.admission] disk_floor_gib` in the workspace, else a built-in
  15 GiB. `[global.admission] enabled = false` turns the check off for the
  machine. `niwa resume` and `niwa reset` never call the check, so a restore
  is never refused. `niwa watch` defers a PR it can't stage, and the
  SessionStart provisioner warns instead of refusing. Each refusal, bypass
  under the floor, defer and warning appends one line to a machine-local
  record under `~/.niwa/`. The check returns one verdict per input, so memory
  joins later as a second input with its own key.
rationale: |
  Every path that creates an instance reaches `Applier.Create`, but several
  of them can't refuse the way a terminal command can: the SessionStart hook
  runs after the session already exists, a restore brings back work that was
  admitted once already, and `niwa init` has written the workspace before it
  creates the first instance. So the check is called by the callers that
  should refuse and isn't buried in the shared provisioner, and every caller
  has a stated answer. Running after the opportunistic reap means a launch
  isn't refused for space niwa was about to free anyway. The machine value
  outranks the workspace because the floor describes the machine. The way
  out reuses the keep rule's verdicts, so an instance held by a live session
  reads as kept for a reason and not as space to reclaim. A failed read lets
  the launch through, the same way the mirror's space check does, because a
  broken statfs shouldn't stop every launch on the machine.
upstream: docs/prds/PRD-launch-free-space-floor.md
user_visible_surface: true
decision_provenance: inline-resolved
---

# DESIGN: A launch under the free-space floor is refused

## Status

Accepted

The choices under Considered Options are decided. The three questions the
proposal left open are answered under Settled Questions.

## Context and Problem Statement

niwa reads nothing about the host before a launch. `niwa dispatch` mints its
ids, runs the opportunistic reap, and calls the provisioner, whose first write
is the `MkdirAll` of the instance root in `Applier.Create`
(`internal/workspace/apply.go:617`). Clones, the config snapshot, mirror
seeding and the session's own stores follow. On a machine with little free
disk that sequence fails partway, or it succeeds and leaves the work already
running on the machine short of space.

The only guard is a floor held by hand. People read free disk before a launch
and launch tooling outside niwa runs its own `df` check, with numbers that
differ by machine and that nothing keeps in step. When the check is skipped or
reads the wrong number, the launch goes ahead.

niwa already has the pieces this needs. `internal/mirror/space.go` reads free
space with `unix.Statfs` before it seeds a mirror and fails open when the read
fails. `niwa reap --verdict-only` judges every instance under the keep rule
(`removal.Evaluate`, `internal/removal/rule.go`) and removes nothing. And
`niwa watch` already holds back work it has no room for: over the
`watch_max_staged` cap, a PR stays unrecorded and the next pass tries again
(`internal/cli/watch.go:268-284`).

What's missing is a check at the point where a launch starts that refuses with
a reason and a way out, that a person can override on purpose, and that
leaves restoring existing work alone.

This design decides admission only. It deletes nothing, it doesn't change
what reap removes or when reap runs, and it adds no end rule for instances.
A floor without anything that frees space would only stop work sooner, so the
way out points at the remover's verdicts and leaves the removing to the
remover.

### What the design must make true

- On a host whose free disk is under that machine's floor, `niwa dispatch`
  refuses the launch before creating anything. The refusal says which
  resource was short, what it read, what the floor is, and how to free space.
- The way out names the remover's verdicts: what reap would remove, or what
  it is keeping and why.
- A person who needs to launch anyway can say so explicitly, and the launch
  says the floor was bypassed.
- Restoring an existing session is never refused.
- Turning the check off for a machine gives today's behavior.
- More readings, such as memory, can join the check later without a
  redesign.
- Every other way an instance gets provisioned has a stated answer.

## Decision Drivers

- **Nothing created on a refusal.** The refusal has to come before the first
  write, and dispatch's comments already promise that a refusal before the
  provisioner leaves nothing behind (`internal/cli/dispatch.go:357`, `:461`).
- **The floor belongs to the machine.** Two machines in one workspace can need
  different floors. A workspace value is a fallback, not an override.
- **A restore is not a new launch.** Bringing a session back to an instance it
  already had doesn't add load the machine never agreed to, and refusing it
  strands work that's already in flight.
- **The refusal has to be actionable.** A bare "not enough disk" sends the
  person to `du`. The keep rule already knows which instances it would remove
  and why it keeps the rest.
- **Some entry points can't refuse.** A SessionStart hook that exits non-zero
  shows the person nothing, and the session starts anyway
  (`internal/cli/instance_from_hook.go:283-292`).
- **Readings will be added.** Memory is the next likely input, and its reading
  differs by platform. A new reading should be a new input, not a new check.
- **Failing safe means not blocking.** A statfs that fails shouldn't block
  every launch on the machine.

## Considered Options

### Where the check sits

Resolved inline.

**Option A: inside `Applier.Create`.** One change covers every path that
creates an instance. Rejected: `Create` serves resume's restore, `niwa reset`
and `niwa init`, none of which should refuse, and the SessionStart hook, which
can't refuse usefully. Each would need a flag through `Create` to switch the
check off, and `Create` would end up formatting messages for callers it knows
nothing about.

**Option B: at the top of `provisionInstance`.** This covers dispatch, watch,
the hook and resume (`internal/cli/instance_from_hook.go:645`). Rejected for
the same reason as A, since resume reaches the same body through
`provisionInstanceNamedFunc`, and because `niwa create` calls `Applier.Create`
directly (`internal/cli/create.go:245`) and would be missed.

**Option C: a shared check, called by each caller that admits a new launch
(chosen).** An `internal/admission` package reads its inputs and returns a
verdict per input. Dispatch, create, watch staging and the SessionStart hook
call it at the one place that's right for each and decide what a short
verdict means there: refuse, defer or warn. Restore paths don't call it. The
cost is a call in four places in place of one, and that cost is the point,
because the entry points differ.

### Before or after the opportunistic reap

Resolved inline.

Dispatch, create and watch call `reapOpportunistically` before they provision
(`internal/cli/dispatch.go:639`, `internal/cli/create.go:185`,
`internal/cli/watch.go:836`). Checking before the reap would refuse launches
that the reap was about to make room for. **The check runs after the reap**,
so the reading is what's free once niwa has removed what its keep rule allows.
The SessionStart hook runs no reap, so there the reading is taken as it
stands.

### What a failed reading does

Resolved inline.

**Fail closed** would block every launch on a machine whose statfs breaks.
**Fail open (chosen)** lets the launch through and prints one line saying the
reading failed and the check was skipped. This matches the mirror's space
check (`internal/mirror/space.go:17-19`).

### Which level wins

Resolved inline.

The machine's value wins over the workspace's, the same direction
`dispatch_permission_mode` takes (`internal/config/registry.go:138-149`),
because the floor is a fact about the machine's disk. The workspace value is a
default for machines that haven't set one.

### On or off by default

Resolved inline.

**Off by default** protects only people who already know to turn it on, so
anyone launching on a full disk today keeps failing partway. **On at 15 GiB
(chosen)** changes behavior for every niwa user, on every machine, not just
the ones that asked for it. That's deliberate and is stated under Decision
Outcome together with the off switch.

### What the way out names

Resolved inline.

**A hint line only**, a string the workspace sets, tells the person where to
look but not what's there. **The remover's verdicts (chosen)**, plus an
optional hint line, show which instances reap would remove and which it keeps
and why. The hint covers space niwa doesn't own, such as caches and session
transcripts, and any other remover the workspace runs.

### What the SessionStart provisioner does under the floor

Resolved inline.

**Refuse**, meaning no instance gets provisioned, leaves a session that
already exists working at the workspace root with no isolation, which is worse
than the space it saves. **Skip the check** says nothing to a session that is
starting on a short disk. **Warn and provision (chosen)**, stated as an
exception below.

### How the bypass is scoped

Resolved inline.

**One flag per resource** (`--ignore-disk-floor`) gets awkward as inputs are
added. **One flag for the whole check (chosen)**: `--skip-admission` is a
plain boolean that skips refusal for every input. When a second input exists,
the change that adds it decides whether the flag also takes input names.

## Decision Outcome

### The outcome, stated

On a host whose free disk, read on the volume that holds the workspace root,
is under that machine's floor, `niwa dispatch` and `niwa create` exit non-zero
before creating anything. The message names the resource, the reading, the
floor and the level the floor came from, and gives the way out. With
`--skip-admission` the launch goes ahead and its output says the floor was
bypassed. Over the floor, nothing changes. `niwa resume` is never refused,
including when it has to restore a destroyed instance. With
`[global.admission] enabled = false` the machine behaves as it does today. The
check deletes nothing.

### On by default at 15 GiB, and the off switch

The built-in floor is on at 15 GiB, so this changes behavior for every niwa
user once it ships, on any machine whose free space is under 15 GiB at
launch. The reason it's on: a launch clones every repo in the instance and
starts a session whose stores keep growing, and under that much free space a
launch is likely to fail partway or squeeze the sessions already running. A
check people have to discover and turn on doesn't protect the people who
don't know they need it.

The off switch sits right beside it. `[global.admission] enabled = false` in
`~/.config/niwa/config.toml` turns the check off for that machine and gives
exactly today's behavior. A machine that wants a different floor sets
`[global.admission] disk_floor_gib`. The refusal message names both, so
nobody has to find this document to get unblocked. The release that ships the
check calls out the new default in its notes.

### Settings

Machine, in `~/.config/niwa/config.toml`:

```toml
[global.admission]
enabled = true        # false turns the check off on this machine: today's behavior
disk_floor_gib = 20   # this machine's free-disk floor
```

Workspace, in `.niwa/workspace.toml`:

```toml
[session.admission]
disk_floor_gib = 16   # used on machines that set no floor of their own
way_out = "For caches and session transcripts, see docs/cleanup.md"   # optional
```

| Key | Machine `[global.admission]` | Workspace `[session.admission]` | Built-in |
|---|---|---|---|
| `enabled` | yes, and it wins | no | true |
| `disk_floor_gib` | yes, and it wins | yes, when the machine sets none | 15 |
| `way_out` | no | yes | none |

The settings sit in an `admission` sub-table, not as flat keys under
`[global]`, because each later input adds its own floor key and the off switch
covers all of them. `enabled` is a `*bool`, like `keep_alive_on_dispatch`:
absent means true. A workspace can't turn the check off for the machines that
use it.

`disk_floor_gib` is a positive integer number of GiB with no upper bound.
Absent or 0 means unset, following the convention that 0 means "use the
default" (as for `watch_max_staged`), so a floor can't be turned off by setting
it to 0; `enabled = false` is the only way off. A negative value is refused
when the config loads, with a message naming the key and the file. A dispatch
profile doesn't carry admission settings.

### The reading

The disk input calls `unix.Statfs` on the workspace root, the directory new
instances are created under, and takes `Bavail * Bsize`: the space available
to an unprivileged user, the same figure `df -k <workspace root>` prints as
"Available" times 1024. On macOS the workspace sits on the data volume
(`/System/Volumes/Data`), and statfs on the path reads that volume, as `df`
does. Neither counts purgeable space as free. The comparison is in bytes and
the message rounds to one decimal GiB.

The statfs call moves out of `internal/mirror/space.go` into one small shared
helper that the mirror's check and the admission check both call, so there's
one reader and one test seam for free space.

Only the workspace root's volume is read. Mirrors under
`~/.niwa/w-<key>/mirrors/` keep their own check before seeding. Session stores
under the home directory are not read either; on a machine where the home
directory and the workspace sit on different volumes, the check sees only the
workspace's.

### What each combination prints

| `enabled` | `--skip-admission` | Reading | Output | Launch |
|---|---|---|---|---|
| false | either | not taken | nothing | goes ahead |
| true | no | over the floor | nothing | goes ahead |
| true | no | under the floor | refusal and way out | refused, non-zero |
| true | yes | over the floor | nothing | goes ahead |
| true | yes | under the floor | bypass line | goes ahead |
| true | either | read failed | skip line | goes ahead |

Every admission line goes to stderr. `niwa create --json` prints no JSON
document on a refusal, and its JSON is unchanged on a bypass or a skip.

### The refusal

```
niwa: refused: free disk is under this machine's launch floor; nothing was created
  resource: disk, volume holding /Users/me/ws
  reading:  9.4 GiB available
  floor:    15 GiB (built-in default; set [global.admission] disk_floor_gib to change it)
way out (the opportunistic reap has already run; nothing here is removed):
  reap would remove: none
  reap keeps 4 instances:
    ws-3: liveness check: session 4f1c... is live
    ws-5: records check: branch feat/x has commits not on any remote
    ws-6: hold check: held by niwa worktree
    ws-8: liveness check: session 9a02... is live
  run 'niwa reap --verdict-only' for every check and path.
  For caches and session transcripts, see docs/cleanup.md
launch anyway: add --skip-admission
turn the check off on this machine: [global.admission] enabled = false
```

The exit status is non-zero. The `floor:` line names the level the value came
from (built-in, workspace or machine), so a reader can tell which edit
changes it.

### The way out

On a refusal, the way out runs the verdict-only removal pass once, the same
pass `niwa reap --verdict-only` runs, under the same lock and checks, and
removes nothing. It prints the verdicts in the same terms: per instance,
`reap` or `keep`, and for each kept instance the checks that kept it with
their evidence, scrubbed by `removal.ScrubEvidence`. A pass that can't judge
says so and points at the command. The pass runs only on the refusing path,
so a launch over the floor pays nothing for it.

Since the opportunistic reap has just removed what the rule allows, the
"would remove" list is usually empty and the useful part is what's kept and
why. A kept instance whose session is live shows the liveness check, so it
reads as work in use and not as space to reclaim. The verdicts carry no sizes
today (the `over` field is always null), so the way out names instances and
reasons, not GiB. Sizes can join when the verdicts carry them.

`[session.admission] way_out` is optional and adds one line after the
verdicts, for space niwa doesn't own and for a workspace whose instances some
other remover handles. It comes from a workspace file that's usually cloned,
so it's treated as untrusted text: control characters are stripped, it's cut
to 200 characters, and it passes through the same scrub as the verdicts
before it's printed or injected. If the workspace sets nothing, the line is
left out.

### The bypass

`--skip-admission` on `niwa dispatch` and `niwa create`. The check still
reads, and under the floor the launch prints

```
niwa: admission bypassed (--skip-admission): disk 9.4 GiB available, floor 15 GiB
```

and goes ahead. Over the floor the flag prints nothing extra. There's no
environment variable for the bypass, so a bypass is always visible in the
command that asked for it.

### Each entry point

| Entry point | Calls the check | Under the floor | Why |
|---|---|---|---|
| `niwa dispatch` | yes | Refuses, non-zero, nothing created. `--skip-admission` goes ahead. | The launch path this design is for. |
| `niwa create` | yes | Refuses the same way, same flag. | It creates a new instance, through `Applier.Create` directly. |
| `niwa watch --once` staging | yes | Defers: the PR stays unrecorded, the pass prints one line per deferred PR and carries on, and the next pass tries again. The pass exits 0 unless something else fails. | Same shape as the `watch_max_staged` cap. A scheduled pass has nobody to read a refusal, and aborting the pass would also block PRs that need no new instance. |
| SessionStart provisioner (`niwa instance from-hook`) | yes | Warns and provisions. Exception, see below. | The session already exists. |
| `niwa resume` | no | Never refused, restore included. | A restore isn't a new launch. |
| `niwa reset` | no | Never refused. | It destroys an instance and rebuilds the same one (`internal/cli/reset.go:127`, `:155`). Refusing after the destroy would leave no instance at all. |
| `niwa init` | no | Not refused. | By the time init creates the first instance it has already written the workspace's config (`internal/cli/init.go:207-218`), so a refusal there couldn't leave nothing created. Init runs once per workspace, by a person at a terminal. |
| `niwa watch` continuing a review | no | Not affected. | `continueReview` wakes an existing session and provisions nothing (`internal/cli/watch_continue.go:132`). |
| Session watcher | no | No restore path exists. Any later automatic restore is a restore and isn't refused. | `docs/designs/DESIGN-session-watcher.md` keeps the watcher from resuming anything. |

**Watch's deferral.** `stageReview` returns a sentinel error,
`errAdmissionDeferred`, when the check comes back short. The staging loop
treats it like the cap: the PR isn't recorded, isn't counted as staged or as
failed, and gets one line, `niwa watch: deferred PR #N: disk 9.4 GiB available,
floor 15 GiB`. The pass carries on with the next plan.

**The SessionStart exception.** This is the one creating path that calls the
check and doesn't refuse on it. By the time the hook runs, the person has
already started the session. A hook that exits non-zero shows them nothing,
and the session starts at the workspace root without an instance or an
explanation (`internal/cli/instance_from_hook.go:283-292`). Refusing to
provision would save the space of one instance and cost the session its
isolation, so it would edit the shared root. The hook provisions as it does
today and exits 0. Under the floor it adds a short warning to the context
`buildSessionStartInjection` already builds: the reading, the floor, the
`way_out` line if the workspace sets one, and the command
`niwa reap --verdict-only`. It doesn't run the verdict pass itself, so the hook
takes no reap lock. So the "refused before creating anything" outcome covers
`niwa dispatch` and `niwa create`, and this path is excepted on purpose. With
`enabled = false` the hook doesn't read the disk.

### Room for a later reading

```go
package admission

type Input interface {
    Name() string                                    // "disk"; later "memory"
    Read(ctx context.Context, at string) (Reading, error)
}

type Verdict struct {
    Input     string
    Reading   Reading // value, unit, what was read (path or source)
    Floor     Reading
    FloorFrom Level   // builtin, workspace, machine
    Short     bool
    Err       error   // a failed read: Short is false, the caller prints the skip line
}

func Check(ctx context.Context, s Settings, at string) []Verdict
```

An input owns its reading, its settings key (`disk_floor_gib`, and later its
own key next to it), its built-in default and its platform code. Callers see
only verdicts and print one block per short input. A second input is one more
`Input` and one more key under `[global.admission]` and `[session.admission]`;
no caller changes shape.

This version builds nothing else for later readings. Two needs are known and
belong to the change that adds the reading that has them. A live reading
doesn't yet show a launch that started a few seconds earlier, so a reading
like memory may need an allowance for recent launches, and that allowance
would have to count restores too, since restores add load without being
refused.

### Hand-held floors outside niwa

With the check on, launch tooling outside niwa that reads free disk before
calling `niwa dispatch` has nothing left to do. The floor moves into niwa, set
once per machine. Such tooling can drop its own `df` check and its own number.

## Solution Architecture

```
niwa dispatch / niwa create
  load config, resolve agent, profile, authority      (unchanged)
  reapOpportunistically                               (unchanged)
  admission.Check(settings, workspaceRoot)            new
    short and no --skip-admission -> refusal + verdict-only pass, exit non-zero
    short with --skip-admission   -> bypass line, go on
    read failed                   -> skip line, go on
  provisionInstanceFunc / Applier.Create              (first write, unchanged)

niwa watch --once  stageReview
  reapOpportunistically
  admission.Check -> short: errAdmissionDeferred, defer line, next plan
  provisionInstanceFunc

niwa instance from-hook
  guards (unchanged)
  admission.Check -> short: warning added to buildSessionStartInjection
  provisionInstanceFunc, exit 0

niwa resume, niwa reset, niwa init
  unchanged; no admission call
```

Components:

- A shared free-space helper, moved out of `internal/mirror/space.go`, with
  the swappable read the mirror tests already use.
- `internal/admission`: the `Input` interface, the disk input, settings
  resolution, verdicts, and the text of the refusal, bypass, skip, defer and
  warning lines.
- `internal/config`: `AdmissionSettings` under `GlobalSettings` and under
  `SessionConfig`, with the load-time check on `disk_floor_gib`.
- `internal/cli`: the `--skip-admission` flag on dispatch and create, the
  call at each of the four entry points, the watch sentinel, and the way-out
  formatter, which calls the removal pass in verdict-only mode.

## Implementation Approach

1. **Free-space helper, disk input and settings.** Move the statfs read into
   the shared helper. Add `internal/admission` with the disk input, the two
   settings tables, resolution, and unit tests for each level, `enabled =
   false`, a negative floor, a failed read and rounding.
2. **Dispatch and create.** The call after the opportunistic reap, the
   refusal and the way out, `--skip-admission`, and functional scenarios. The
   scenarios force a refusal by setting a floor larger than any test disk
   (for example `disk_floor_gib = 1000000`), so no fake reading is needed.
3. **Watch and the hook.** The watch sentinel and defer line, the hook's
   warning, and a scenario for each under a floor set the same way.
4. **Guide.** `docs/guides/launch-admission.md`: the settings, the default and
   the off switch, the refusal, the bypass, and the entry point table.

### Evidence a reviewer can check

Each of these can be checked on a real machine by setting `disk_floor_gib`
above the current free space, which needs no full disk.

1. **Refusal.** With the floor above `df -k <workspace root>`'s Available,
   `niwa dispatch "x"` exits non-zero. The message names disk, the reading,
   the floor and its level, and the way out. `niwa list` shows no new instance
   and no instance directory was created.
2. **Bypass.** The same command with `--skip-admission` launches, and its
   output has the `admission bypassed` line.
3. **Over the floor.** With the floor under the free space, dispatch behaves
   as today, with no admission output and no flag needed.
4. **Reading agrees with df.** The refusal's reading matches
   `df -k <workspace root>` Available to within 0.1 GiB, allowing for whatever
   the volume changed between the two reads. On macOS, `df` names
   `/System/Volumes/Data` for that path.
5. **Resume restores.** Run `niwa destroy --keep-session <instance>` on a
   dispatched worker's instance, keep the floor above free space, then run
   `niwa resume` for that worker: the instance comes back and nothing about
   admission is printed.
6. **Off switch.** With `[global.admission] enabled = false`, the refusing
   setup from item 1 launches with no admission output.
7. **`niwa create`.** Under the floor it refuses as item 1 does, and with
   `--json` prints no JSON document.
8. **Watch staging.** Under the floor, `niwa watch --once` with a stageable PR
   prints a defer line for it, records nothing for it and exits 0. Over the
   floor, the next pass stages it.
9. **SessionStart provisioner.** Under the floor, a background session started
   at the workspace root gets an instance, and its session-start context
   carries the warning.
10. **Reset and init.** Under the floor, `niwa reset` rebuilds its instance and
    `niwa init` creates the first one, both with no admission output.

The failed-read path (the skip line) can't be forced on a real machine without
breaking statfs, so it's covered by unit tests through the helper's test seam.

## Settled Questions

The proposal left three questions open. Each is answered here, and the
answers bind the implementation.

**Does a refusal or a bypass leave a record?** Yes. Each refusal, each
bypass of a launch the floor would have refused, each defer and each warning
appends one line to a single machine-local file under `~/.niwa/`. It's one
file per machine, not one per workspace, because the floor belongs to the
machine and some callers have no workspace yet. The file is written the way
the mirror log is: append-only, readable only by its owner, rotated by size.
A line carries the time, the command, the event, the resource, the reading,
the floor and where the floor came from, and no paths or session ids. A
`--skip-admission` passed while the reading is above the floor changes
nothing and isn't recorded. A failed write to the record never changes the
verdict or the launch. Without the record nobody can tell how often the
floor binds or how often people go around it, and per-machine floors can't be
tuned from evidence. Counting from the output whoever launches keeps was
rejected: an agent that passes the flag keeps no such count.

**Can a machine or a workspace forbid the bypass?** Not in this version. The
machine can already turn the check off, and anyone who can write the machine
config can lift a ban the same way, so a ban would hold only against a caller
who can't edit that file. A forbidden bypass would also have to give a reason
the person can act on, and the record above is the evidence that would
settle what that reason is. A workspace can't forbid it either, for the same
reason it can't turn the check off: the floor belongs to the machine. Whoever
launches can still choose never to pass the flag. The settings table leaves
room for a key later.

**Does an automatic restore ever wait?** No. An automatic restore is a
restore: it's never refused, held or deferred, because a hold is a refusal
with a retry and a restore is never refused. Any later allowance for recent
launches counts a restore as load, and never gates it.

## Security Considerations

- **The bypass is visible.** `--skip-admission` is a flag in the command line
  that asked for it and is printed in the output. An agent that runs
  `niwa dispatch` can pass it, which is the main reason a bypass under the
  floor is recorded (Settled Questions).
- **Turning the check off is a machine write.** `enabled = false` lives in
  `~/.config/niwa/config.toml`. A session that can write that file can turn
  the check off. `docs/guides/ephemeral-session-instances.md` already lists
  niwa's configuration among the places to deny agent writes.
- **The way out prints paths and session ids.** It uses the verdict pass's
  existing `removal.ScrubEvidence`, so it shows nothing `niwa reap
  --verdict-only` doesn't already show the same user.
- **`way_out` is workspace text.** It reaches the terminal and, through the
  hook, a session's context. It's stripped of control characters, capped at
  200 characters and scrubbed before either.
- **The reading is a statfs on the workspace root.** It reads no file
  contents and needs no privilege.

## Consequences

### Positive

- A launch on a full disk stops before it creates anything, and says why and
  where to look.
- Each machine's floor lives in niwa's machine config, not in tooling or text
  outside niwa.
- Restores keep working under the floor, so work already in flight isn't
  stranded.
- Memory can join as a second input without changing the callers.
- One free-space reader serves both the mirror and the launch check.

### Negative

- Every niwa user gets the check on at 15 GiB. Someone who launches on a
  small disk today will hit a refusal after upgrading. The refusal names the
  off switch and the floor setting, and the release notes call it out.
- A refusal runs the verdict pass, which takes the reap lock and reads every
  instance. That's slower than today's launch on the path that refuses, and
  costs nothing on the path that doesn't.
- The way out can't say how much space each instance holds until the
  verdicts carry sizes.
- The SessionStart path warns where dispatch and create refuse, so "refused
  before creating anything" holds for `niwa dispatch` and `niwa create`, not
  for every creating path. `niwa init` and `niwa reset` aren't checked at all.
- The check reads one volume. A machine whose home directory is on another
  volume can still fill that one.
