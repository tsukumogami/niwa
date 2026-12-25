# Launch admission: the free-disk floor

Before it creates anything, a launch reads the free disk on the volume that
holds the workspace root. If that's under the machine's floor, the launch is
refused and nothing is created. The check is on by default with a floor of
15 GiB. It reads the disk and nothing else, and it deletes nothing.

Design: `docs/designs/current/DESIGN-launch-free-space-floor.md`.

## The floor and its three levels

The floor comes from the first of three places that sets one:

1. The machine, in `~/.config/niwa/config.toml`.
2. The workspace, in `.niwa/workspace.toml`.
3. The built-in default, 15 GiB.

```toml
# ~/.config/niwa/config.toml
[global.admission]
enabled = true        # false turns the check off on this machine
disk_floor_gib = 20   # this machine's floor
```

```toml
# .niwa/workspace.toml
[session.admission]
disk_floor_gib = 16   # used on machines that set no floor of their own
way_out = "For caches and session transcripts, see docs/cleanup.md"   # optional
```

| Key | Machine `[global.admission]` | Workspace `[session.admission]` | Built-in |
|---|---|---|---|
| `enabled` | yes, and it wins | no | true |
| `disk_floor_gib` | yes, and it wins | yes, when the machine sets none | 15 |
| `way_out` | no | yes | none |

`disk_floor_gib` is a positive whole number of GiB. Absent or 0 means unset, so
a floor can't be turned off by setting it to 0. A negative value is refused when
the config loads, with a message naming the key and the file.

The reading is the space available to an unprivileged user on the workspace
root's volume, the figure `df -k <workspace root>` prints as Available. Only
that volume is read. Mirrors keep their own check before they seed.

## The off switch

`[global.admission] enabled = false` turns the check off for the machine. Then a
launch reads no disk, prints nothing and writes nothing to the record. It's the
only way off: a floor of 0 means unset, not off. A workspace can't turn the
check off for the machines that use it, and an `enabled` key in
`.niwa/workspace.toml` is ignored.

The switch covers launches only. A reap's move into the kept set uses the same
floor, resolved the same way, and keeps applying it with the switch off
([the kept set's free-disk floor](ephemeral-session-instances.md#the-free-disk-floor)).

## The refusal

A refused launch exits non-zero and prints to stderr:

```
niwa: refused: free disk is under this machine's launch floor; nothing was created
  resource: disk, volume holding /Users/me/ws
  reading:  9.4 GiB available
  floor:    15 GiB (built-in default; set [global.admission] disk_floor_gib to change it)
```

The `floor:` line names the level the value came from, `machine`, `workspace`
or `built-in default`, so you can tell which edit changes it. `niwa create
--json` prints no JSON document on a refusal.

## The way out

After the refusal, the command runs one verdict-only pass and prints what it
found. (The library's `PrepareInstance` runs none and prints nothing: it returns
a `*niwa.LowDiskError` with the amounts, and what to say is the program's.) The
pass removes nothing, and it runs only when a launch is refused. It asks
GitHub nothing: an instance with a branch whose pull request would have to be
looked up is listed as kept, and the block says pull requests weren't checked.
`niwa reap --verdict-only <instance>` does look them up, for that one instance.
The reap before the refusal sends no pull request lookups either: when it finds
free disk under the floor, its
[sweep of session worktrees](worktree.md#the-worktree-branch-in-git) removes
finished worktrees without asking GitHub about their branches. With
`--skip-admission` the launch isn't refused, and its sweep asks as usual.

```
way out (the opportunistic reap has already run; nothing here is removed):
  reap would remove: none
  reap keeps 2 instances:
    ws-3: liveness check: session 4f1c... is live
    ws-5: records check: branch feat/x has commits not on any remote
  pull requests weren't checked here; run 'niwa reap --verdict-only <instance>' for every check and path of one instance.
  For caches and session transcripts, see docs/cleanup.md
launch anyway: add --skip-admission
turn the check off on this machine: [global.admission] enabled = false
```

The opportunistic reap has already removed what the rule allows, so the "would
remove" list is usually empty and the useful part is what's kept and why. The
lines name instances and reasons, never sizes or paths. When the pass can't
judge, the block says so and points at `niwa reap --verdict-only <instance>`.

The `way_out` hint is the optional line before `launch anyway`. It comes from
the workspace file, so niwa treats it as untrusted: control characters are
stripped, it's cut to 200 characters and it passes the same scrub as the
verdicts. Without a hint the line is left out. The last two lines are always at
column 0.

The refusal is the first line a refused `niwa dispatch` prints, after the lines
of the reap in front of it and any skip line from a failed reading. The line every dispatch prints with the count of
stopped units nobody retired comes after the way-out block, not before the
refusal; a dispatch that goes ahead prints it before any bypass or skip line.

## The bypass

`--skip-admission` on `niwa dispatch` and `niwa create` launches anyway. The
check still reads. Under the floor the launch prints one line to stderr and goes
ahead:

```
niwa: admission bypassed (--skip-admission): disk 9.4 GiB available, floor 15 GiB
```

Over the floor the flag prints nothing. There is no environment variable that
sets it, and no machine or workspace key that forbids it. The machine can already
turn the check off, and anyone who can edit that file could lift a ban the same
way. Whoever launches can still choose never to pass the flag.

## What each combination prints

| `enabled` | `--skip-admission` | Reading | Output | Launch |
|---|---|---|---|---|
| false | either | not taken | nothing | goes ahead |
| true | no | over the floor | nothing | goes ahead |
| true | no | under the floor | refusal and way out | refused, non-zero |
| true | yes | over the floor | nothing | goes ahead |
| true | yes | under the floor | bypass line | goes ahead |
| true | either | read failed | skip line | goes ahead |

## A failed reading

If niwa can't read free space, the check fails open: it prints one line to
stderr and the launch goes ahead.

```
niwa: admission check skipped: could not read free disk on <path>: <error>
```

A failed reading leaves no line in the record.

## Entry points

| Entry point | Checked | Under the floor |
|---|---|---|
| `niwa dispatch` | yes | Refuses, non-zero, nothing created. `--skip-admission` goes ahead. |
| `niwa create` | yes | Refuses the same way, with the same flag. |
| `PrepareInstance` in the library | yes | Refuses with `disk-floor`, nothing created. It has no flag to go ahead. |
| `niwa watch --once` staging | yes | Defers: the PR stays unrecorded and the pass carries on. |
| SessionStart provisioner (`niwa instance from-hook`) | yes | Warns and provisions. |
| `niwa resume` | no | Never refused, restore included. |
| `niwa reset` | no | Never refused. |
| `niwa init` | no | Not refused. |
| `niwa watch` continuing a review | no | Not affected. |
| Session watcher | no | No restore path exists. |

**Watch defers.** A deferred PR isn't recorded, isn't counted as staged or as
failed, and gets one line on stdout, then the pass moves to the next PR. The
pass exits 0 unless something else fails, and the next pass tries again.

```
niwa watch: deferred PR #12: disk 9.4 GiB available, floor 15 GiB
```

**The SessionStart provisioner warns.** By the time the hook runs, the session
already exists, and refusing would leave it at the workspace root without an
instance. So the hook provisions as it does today, exits 0 and adds a warning to
the session's context. It doesn't run the verdict pass and takes no reap lock.

```
niwa: warning: free disk is under this machine's launch floor; the instance was provisioned anyway
  resource: disk, volume holding /Users/me/ws
  reading:  9.4 GiB available
  floor:    15 GiB (built-in default; set [global.admission] disk_floor_gib to change it)
  run 'niwa reap --verdict-only' to see what a reap would remove.
```

When the workspace sets a `way_out` hint, it's a line before the last one.

**Resume, reset, init, a continuing watch review and the session watcher are
never refused**, each for its own reason:

- A restore isn't a new launch. `niwa resume` brings back an instance that
  existed, and `niwa destroy --keep-session` plus `niwa resume` is the restore
  path.
- `niwa reset` destroys an instance and rebuilds the same one. Refusing after
  the destroy would leave no instance at all.
- `niwa init` has already written the workspace's config by the time it creates
  the first instance, so a refusal couldn't leave nothing created.
- A continuing `niwa watch` review wakes an existing session and provisions
  nothing.
- The session watcher resumes nothing, so there is no restore for it to refuse.

An automatic restore is never refused, held or deferred. Any later allowance
for recent launches would count a restore as load and never gate it.

Running these three commands under the floor prints no admission text, exits 0
and adds no line to the record. The functional scenarios in
`test/functional/features/launch-admission.feature` pin that.

## The record

Each refusal by a command, each bypass under the floor, each defer and each warning appends
one line to `~/.niwa/admission.log`. The file is one per machine, not one per
workspace, because the floor belongs to the machine and some callers have no
workspace yet. It's append-only, readable only by its owner (mode 0600, in a
`~/.niwa/` directory at 0700), opened without following a link, and written
only when it's a regular file you own. At 1 MiB it rotates to
`admission.log.1`, so there's at most one older generation.

Each line is one JSON object:

```json
{"time":"2026-11-30T21:07:09Z","command":"dispatch","event":"refused","resource":"disk","available_bytes":10093773824,"floor_gib":15,"floor_from":"built-in default"}
```

| Field | Value |
|---|---|
| `time` | UTC, RFC 3339 |
| `command` | `dispatch`, `create`, `watch` or `hook` |
| `event` | `refused`, `bypassed`, `deferred` or `warned` |
| `resource` | `disk` |
| `available_bytes` | the reading, in bytes |
| `floor_gib` | the floor, in GiB |
| `floor_from` | `machine`, `workspace` or `built-in default` |

The events go with the commands: `dispatch` and `create` write `refused` or
`bypassed`, `watch` writes `deferred`, and `hook` writes `warned`. A line holds
no path and no session id.

These leave no line: a bypass over the floor, the off switch, a failed reading,
a launch over the floor, a refusal by the library's `PrepareInstance`, and
`niwa resume`, `niwa reset` and `niwa init`. A
failed write to the record changes neither the verdict nor the launch.

## Checking by hand

You don't need a full disk. Set `disk_floor_gib` above what `df -k <workspace
root>` shows as Available, then:

- `niwa dispatch "x"` exits non-zero with the refusal, and `niwa list` shows no
  new instance.
- The same command with `--skip-admission` launches and prints the bypass line.
- With `[global.admission] enabled = false` it launches with no admission
  output.
- `niwa destroy --keep-session <instance>` on a dispatched worker, then `niwa
  resume`, brings the instance back with no admission output.
- `niwa reset` rebuilds its instance and prints no admission output.
- `tail ~/.niwa/admission.log` shows one line for each refusal and each bypass.
