# Dispatch permission mode

How much a worker launched by `niwa dispatch` may do without asking is a
decision about the machine it runs on, not about the workspace. A developer who
runs the same workspaces on a corporate laptop and on a personal machine may
want auto mode on the first and bypass on the second. The machine setting
described here records that answer once per machine, and every dispatch there
follows it from any workspace, with no flag and no change to the shared
workspace config. A session that dispatches a worker of its own also [limits
that worker's mode](#held-within-the-dispatchers-mode) to its own.

## The key and where it lives

The setting is `dispatch_permission_mode` under `[global]` in your personal
niwa config, `~/.config/niwa/config.toml` (or
`$XDG_CONFIG_HOME/niwa/config.toml` when `XDG_CONFIG_HOME` is set):

```toml
[global]
dispatch_permission_mode = "auto"
```

That file is yours and local. A workspace's `.niwa/` directory is often a
snapshot replaced on the next refresh, and it's shared with everyone who clones
the workspace, so it's the wrong place for a per-machine answer.

A missing key, an empty string, and a string of only whitespace all mean no
machine setting. With none, the flag or the workspace posture decides (see
[Precedence](#precedence)).

## Accepted values

The value is one of Claude Code's own permission modes, spelled the way Claude
Code's `--permission-mode` flag spells them:

| Value | What the worker does |
|-------|----------------------|
| `default` | Asks before acting, as an interactive session does |
| `acceptEdits` | Accepts file edits without asking; asks for the rest |
| `plan` | Plans without making changes |
| `auto` | Decides for itself which actions need a prompt |
| `dontAsk` | Doesn't ask; denies what isn't already allowed |
| `bypassPermissions` | Skips permission checks entirely |

See Claude Code's own documentation for the exact behavior of each mode; niwa
forwards the value and doesn't interpret it.

Surrounding whitespace is trimmed, then the value has to match one of the six
exactly, case included. `Auto` and `bypass` are both rejected.

## Precedence

For a Claude dispatch, the forwarded `--permission-mode` is the first of:

1. `niwa dispatch --permission-mode <mode>`, for one command.
2. `[global] dispatch_permission_mode`, for this machine.
3. `bypassPermissions`, when the instance's workspace posture
   (`[claude.settings] permissions`) is `bypass`.
4. Nothing. The worker starts in Claude Code's default mode.

When the dispatch has a dispatcher, the result is then held within the
dispatcher's own mode: see [Held within the dispatcher's
mode](#held-within-the-dispatchers-mode).

The machine setting outranks the workspace posture in both directions. A
stricter value (`auto`, `default`) replaces a `bypass` posture, and a looser one
(`bypassPermissions`) applies where the workspace declares `ask` or nothing.

That order is deliberately the reverse of `default_dispatch_harness`, where a
workspace's `[workspace].default_agent` wins over the machine-wide default (see
`docs/guides/codex-agent.md`). Which agent a workspace runs is the workspace's
business. How much that agent may do unattended on your machine is yours, and a
cloned workspace config shouldn't be able to loosen it or keep it loose.

Dispatch says on stderr where the mode came from. A mode taken from the
machine setting prints one line naming the file:

```
niwa dispatch: using --permission-mode auto from [global] dispatch_permission_mode in /home/you/.config/niwa/config.toml
```

A mode derived from a `bypass` posture prints the line it always has:

```
niwa dispatch: derived --permission-mode bypassPermissions from the workspace's declared permissions posture
```

A mode from the flag prints nothing, since you typed it, and so does a dispatch
that forwards no mode. A mode narrowed to the dispatcher's prints the line in
the next section instead.

## Held within the dispatcher's mode

A session that runs `niwa dispatch` is the new worker's dispatcher, and the
worker's mode is held within the one the dispatcher was last launched with, as
its launch record has it (`niwa resume` can change that one), and within the one
it was last seen running in (see [A mode switched while the session
runs](#a-mode-switched-while-the-session-runs)):

| Dispatcher's mode | Modes its worker may have |
|-------------------|---------------------------|
| `plan` | `plan` |
| `default`, or none passed | `plan`, `default` |
| `acceptEdits` | `plan`, `default`, `acceptEdits` |
| `auto` | `plan`, `auto` |
| `dontAsk` | `plan`, `dontAsk` |
| `bypassPermissions` | any |

`auto` and `dontAsk` each allow and refuse things the others don't, so niwa
doesn't rank them against `default` or `acceptEdits`.

**A setting that's wider is narrowed.** When the machine setting or the
workspace posture gives a mode the dispatcher's doesn't allow, the worker gets
the dispatcher's mode, and one line names both modes and the source:

```
niwa dispatch: the worker launches with --permission-mode auto, not in bypassPermissions from [global] dispatch_permission_mode in /home/you/.config/niwa/config.toml, because a worker's mode is held within its dispatcher's: dispatch 3c803591-4c01-486f-a927-f96ec399d6a7 runs in auto. A session can't change this for itself; a person can run this dispatch from a terminal outside any agent session, at the workspace root, with --permission-mode bypassPermissions
```

**A flag that's wider is refused**, before anything is created:

```
niwa: error: --permission-mode "bypassPermissions" isn't within the dispatcher's own permission mode, and a worker's never goes past it: dispatch 3c803591-4c01-486f-a927-f96ec399d6a7 runs in auto. A session can't change this for itself; a person can run this dispatch from a terminal outside any agent session, at the workspace root, with --permission-mode bypassPermissions
```

**No mode from any source counts as `default`.** Under a dispatcher in
`plan`, `auto` or `dontAsk` the worker launches in the dispatcher's mode. Under
one in `default` or `acceptEdits`, or one whose mode is unknown, niwa passes
`--permission-mode default`: with no flag, Claude Code would take the
`permissions.defaultMode` your own settings name, which can be wider than the
dispatcher's. It prints a line about that only when the dispatcher was launched
in `bypassPermissions` and a mode seen since is the reason. A dispatcher in
`bypassPermissions` changes nothing.

**Two dispatchers both apply.** The calling session's dispatch and the
instance's can differ. The worker is held within both modes, and two that
don't compare, such as `auto` and `acceptEdits`, leave `plan`.

### A mode switched while the session runs

A person can switch a Claude Code session to another permission mode while it
runs. The gate hook ([`niwa gate hook`](gate-policy.md#niwa-gate-hook)) sees the
mode on every tool call of a dispatched session that the workspace runs it for,
and niwa keeps the last one. A dispatch holds the worker within that mode and
the launch mode both:

- After a switch to a stricter mode, the worker is held to the stricter one,
  and the message names both: `dispatch 3c803591-4c01-486f-a927-f96ec399d6a7
  was launched in bypassPermissions, and niwa last saw it in default`.
- After a switch to a wider mode than the session was launched in, nothing
  widens: the launch mode still limits the worker.
- After a switch back, the next dispatch sees the mode the session is in again.

`auto` and `dontAsk` don't compare with `default` or `acceptEdits`. For a session
launched in one of those two, with no mode, or in a mode niwa doesn't know, a
later `auto` or `dontAsk` counts as `default`: the only mode within both would be
`plan`, though nobody chose a stricter mode. Other pairs that don't compare
leave `plan`, as with two dispatchers. A mode niwa doesn't know counts as
`default`.

For a session launched in `bypassPermissions`, a later `auto` or `dontAsk` holds
the worker as a launch in that mode does. With a machine setting of `default` or
`acceptEdits`, the worker launches in `auto` or `dontAsk`, and
`--permission-mode default` is refused.

When niwa can't tell which mode the session runs in now, it holds the worker to
the modes it does know, the launch mode and the mode it last saw, if any, and
says so. A worker that isn't narrowed gets a line of its own:

```
niwa dispatch: niwa can't tell which permission mode dispatch 3c803591-4c01-486f-a927-f96ec399d6a7 runs in now (its gate hook has recorded none), so dispatch went by the one it was launched with, acceptEdits
```

When niwa can't name the calling session's dispatch, has seen no mode for the
session and prints no such line for another dispatcher, the line is about the
calling session, and dispatch went by `default`:

```
niwa dispatch: niwa can't tell which permission mode the calling session runs in now (this workspace has no record of its mode), so dispatch went by default, since its dispatcher has no permission mode on record (no Claude Code session record names the calling session)
```

With more than one dispatcher, the last of these lines also names the modes of
each one that has no line of its own.

You'll see one of these when the workspace doesn't install the gate hook, when the
session was resumed under a new id and hasn't called a tool since, when niwa
can't tell which id the session has now, when another program registered the
session and hasn't composed its launch with [`ComposeLaunch`](library.md), when
the record can't be read, and when a change couldn't be written but niwa could
still mark that.

A session can go on under a new id that niwa can't tie to its dispatch, as after
`/clear`. The mode the calling session was last seen in then counts beside the
others, and the message names it: `niwa last saw the calling session in
default`. The mode last seen under the old id still counts too, so after a
switch to a wider mode the worker is still held to the stricter one.

### When the dispatcher's mode is unknown

When something ties the caller to a dispatch but niwa has no usable mode for
it, the mode counts as `default`. The refusal or the narrowing line says why,
and what a person can do about it. The causes include:

- a launch record that's missing or fails its checks;
- session variables that disagree with Claude Code's own records, or a process
  above the caller that niwa can't read;
- a chat running in an instance `niwa dispatch` made;
- a dispatched Codex session, which has no Claude Code permission mode;
- a session mapping or launch record niwa can't read in any workspace on this
  machine, since it may be the caller's. The message gives the file's path;
- an account machine config niwa can't read, since it names the workspaces to
  look in.

The usual way out is to run the dispatch from a terminal outside any agent
session, or to dispatch the calling session's work again, to Claude Code, so
its mode is recorded.

### Scheduled jobs

A dispatch from a program with no terminal (cron, a systemd unit, a CI runner,
a desktop app) is yours unless niwa detects an agent session behind it, so its
workers start in the mode the same dispatch would give them from your
terminal: [Precedence](#precedence) alone decides. No machine setting is
needed. See [Who is calling](authority-grants.md#who-is-calling).

A scheduled job's workers now start in the permission mode your own dispatches
use, which can be wider than the `default` they got before. To keep a job's
workers narrower, name the mode in the job's own command, for example
`niwa dispatch --permission-mode default`.

### Which dispatches have no dispatcher

A person outside any agent session has none, with a terminal or without, and
neither does an interactive chat a person opened there with no dispatched
session above it.
Those dispatches follow [Precedence](#precedence) alone, and with no mode from
any source niwa passes none. Two cases still have one:

- a dispatch run from inside a dispatched instance, or tied to one with
  `--parent-from`, is held to that instance's mode, whoever runs it;
- a chat that holds a variable from another agent session that started it, or
  that runs under a different agent, counts as `default`.

### What the limit doesn't reach

- **A chat niwa can't tie to a dispatch.** Nothing records which session
  started a Claude Code background session or a Codex session. With no sign of
  a dispatch, it dispatches with no limit, and one line says so:

  ```
  niwa dispatch: no limit was applied to the worker's permission mode, because niwa can't tell who started the calling session: it is a background session, or runs under one, and nothing records which session started it
  ```
- **A mode switched inside a session.** Covered from the session's next tool
  call on, where the workspace installs the gate hook: see [A mode switched
  while the session runs](#a-mode-switched-while-the-session-runs). Not covered:
  - A switch made since the session's last tool call.
  - A switch the hook had no time to record. The hook waits at most 100 ms, and
    when it is cut off before it writes anything, dispatch can't tell that the
    mode it finds is old. The same goes for a change the hook could neither
    write nor mark, as when the launch store can't be written.
  - Tool calls that overlap, for a moment. A slow call can put back the mode the
    session was in when it began, until the next call.
  - A session with no gate hook. Its worker is held to the launch mode, and
    dispatch says so. If the hook is removed after it recorded a mode, that
    mode still counts, and dispatch can't tell that it may be old.
  - A subagent's or teammate's own mode. It can differ from the session's, so
    niwa doesn't count their calls.
- **A session another program registered.** Until the program composes its launch
  with [`ComposeLaunch`](library.md), it has no launch record, so niwa doesn't
  know its mode. A worker it dispatches is held to `default` at most,
  even if the session itself runs in `plan`. The gate hook doesn't keep that mode
  either: it keeps one only for a session whose instance has an authority record
  or that has `NIWA_DISPATCH_MODE` set, as a dispatch leaves both. A composed
  launch leaves all three, so niwa knows that session's mode as it knows a
  dispatched one's. The authority it is composed with has no right to dispatch.
- **`niwa resume`, `niwa retask` and `niwa watch`.** None of them applies the
  limit. `niwa dispatch` does, and so does `PrepareInstance` of niwa's Go library,
  for a program [inside a dispatch's
  instance](library.md#a-program-inside-a-dispatchs-instance). Whoever wakes a
  session, `niwa resume` and `niwa retask` compare its recorded mode with the one
  current settings give, as [the next section](#when-a-worker-is-woken) says.
  `niwa watch` sets the mode of its own sessions, whoever runs it.

## When a worker is woken

`niwa retask` and `niwa resume` compare the mode a worker was launched in with
the mode a new dispatch would get now. A wake never makes a worker looser than
the mode it was launched in or than current policy, with the two exceptions named
below.

The two commands differ in what they can do about it. A retask continues the
worker with the options Claude Code saved for it, so it keeps the recorded mode
or refuses with `policy-tightened`. A resume launches the session again and can
give it another mode.

Each row is a recorded mode, each column the mode current policy gives. "Wakes"
means that both commands wake the worker in its recorded mode. Any other cell is
the mode `niwa resume` brings the worker back in, and there `niwa retask`
refuses.

| Recorded | none | `default` | `plan` | `acceptEdits` | `auto` | `dontAsk` | `bypassPermissions` |
|---|---|---|---|---|---|---|---|
| none | wakes | wakes | `plan` | wakes | wakes | `dontAsk` | wakes |
| `default` | wakes | wakes | `plan` | wakes | wakes | `dontAsk` | wakes |
| `plan` | wakes | wakes | wakes | wakes | wakes | wakes | wakes |
| `acceptEdits` | `default` | `default` | `plan` | wakes | `default` | `dontAsk` | wakes |
| `auto` | `default` | `default` | `plan` | `default` | wakes | `dontAsk` | wakes |
| `dontAsk` | wakes | wakes | `plan` | wakes | wakes | wakes | wakes |
| `bypassPermissions` | `default` | `default` | `plan` | `acceptEdits` | `auto` | `dontAsk` | wakes |

- **`auto` and `acceptEdits`** can't be ranked: each runs steps without asking
  that the other doesn't. A worker recorded in one, under a policy that gives the
  other, comes back in `default`.
- **`dontAsk`** denies whatever `default` would ask about, so a worker recorded in
  it keeps it under every policy but `plan`. On a machine set to `dontAsk`, a
  worker recorded in any mode but `plan` comes back in `dontAsk`, since there may
  be nobody to answer a prompt.
- **On a machine set to `auto`**, a worker in `default` or `dontAsk` keeps its
  mode, and one in `acceptEdits` comes back in `default`. This is the first
  exception: `auto` ignores broad allow rules in Claude Code's settings, such as
  one for every Bash command, and in `default` and `dontAsk` those rules count
  again. The same goes for a worker recorded in `auto` that a resume brings back
  in `default` or `dontAsk`.
- **A worker with no recorded mode** is the second exception. A retask passes no
  mode, so the worker takes the one Claude Code's own settings name, and niwa
  doesn't know which that is. `niwa resume` does pass one when policy gives
  `auto`, `plan` or `dontAsk`: `default` for `auto`, else policy's own. Under any
  other policy it passes none either.

The refusal names both modes, the mode a resume would use and the commands for
it. Claude Code still lists the worker's job at that point, and resume doesn't
start a session that is listed, so the job comes out first.

If the worker is still running, stop it, so that it writes nothing more:

```
niwa stop <instance>
```

Then save its work. `claude rm` deletes the worker's job directory,
`jobs/<short id>/` in Claude Code's configuration directory (`~/.claude` unless
you moved it), and doesn't look for unsaved work there. Copy or push anything
you need from it, then run:

```
claude rm <short id>
niwa resume <instance> "<prompt>"
```

Claude Code keeps the job while the worktree it recorded for the session is still
there, and `niwa resume` then refuses because the job is listed. In that case
rename the worktree, usually `.niwa/worktrees/<repo>-<id>` in the instance, run
`claude rm` again, and give the worktree its old name back before the resume.

A dispatch that narrows a worker to a mode it couldn't be retasked in says so at
the end of its line.

## Codex

The machine setting holds Claude Code modes, and only reaches an agent whose
permission flag is Claude's `--permission-mode`. A Codex dispatch forwards
nothing from it: no `--sandbox`, no `--permission-mode`, and the same argv it
would have with the setting removed. Codex workers already get their trust
through the workdir grant, and Codex's `--sandbox` takes an unrelated set of
values, so routing a Claude mode there would be wrong.

The explicit flag still reaches Codex: `niwa dispatch --harness codex
--permission-mode workspace-write` becomes `--sandbox workspace-write`,
unvalidated, whatever the machine setting says.

niwa can't compare a Codex sandbox with a permission mode, so a dispatcher
starts a Codex worker only when it was launched in `bypassPermissions` and wasn't
last seen in another mode. Any other is refused before anything is created, with
or without the flag:

```
niwa: error: only a dispatcher in bypassPermissions can start a codex worker, since niwa can't compare that agent's sandbox with a permission mode: dispatch 3c803591-4c01-486f-a927-f96ec399d6a7 runs in auto. A session can't change this for itself; a person can run this dispatch from a terminal outside any agent session, at the workspace root
```

A dispatched Codex session has no permission mode of its own, so it counts as
`default`: its Claude workers are held to `default` or `plan`, and it can't
start a Codex one. A Codex chat with no sign of a dispatch [isn't
limited](#what-the-limit-doesnt-reach).

One thing does reach a Codex dispatch: a value outside the accepted set stops
it, the same as a Claude one. See below.

## Setting it from the command line

```
niwa config set dispatch-permission-mode auto
```

prints

```
Dispatch permission mode set to auto in /home/you/.config/niwa/config.toml
```

The command trims the value, checks it against the accepted set before touching
the file, and writes it under `[global]`. It replaces an earlier value, keeps
the other keys in the file, and creates the file when it doesn't exist. A value
outside the set exits non-zero with the error dispatch would give, naming the
key, the value, and the six accepted values, and leaves the file as it was. An empty argument is rejected too, so a setup script
that passes an unset variable fails loudly instead of reporting success.

To remove the setting:

```
niwa config unset dispatch-permission-mode
```

prints `Dispatch permission mode removed.`, or `No dispatch permission mode
set.` when there was nothing to remove. Either way it exits zero.

The TOML spelling works as the subcommand name too:
`niwa config set dispatch_permission_mode auto`. Both commands rewrite the
config file through its parsed form, so comments in it aren't kept, as with
`niwa config set default-dispatch-harness`.

## A bad machine config stops every dispatch

A setting meant to restrict a machine must not quietly stop restricting it. So
when the machine config can't be trusted, dispatch refuses to run instead of
falling through to a workspace `bypass` posture.

A value outside the accepted set stops every dispatch, for every agent, whether
or not `--permission-mode` was given:

```
niwa: error: invalid [global] dispatch_permission_mode "atuo"; accepted values are default, acceptEdits, plan, auto, dontAsk, bypassPermissions (in /home/you/.config/niwa/config.toml)
```

A config file that exists but can't be read, or isn't valid TOML (a
`dispatch_permission_mode` that isn't a string included), stops dispatch with
an error naming the file and the read or parse error:

```
niwa: error: loading /home/you/.config/niwa/config.toml: <read or parse error>
```

Both checks run right after the machine config is loaded, before the workspace
config is read and before any instance is created, so a refused dispatch leaves
nothing behind. A missing config file isn't an error; it means no machine
setting.

Fix the value, or run `niwa config unset dispatch-permission-mode`, which works
even while the stored value is invalid.

## The workspace posture is deprecated

The workspace posture, `permissions = "bypass"` or `"ask"` in
`[claude.settings]` or `[instance.claude.settings]`, is on its way out as the
source of a dispatched worker's mode. A workspace config that declares it now
gets a warning, printed once per run of `niwa apply`, `niwa create` and
`niwa reset` along with their other config warnings:

```
warning: [claude.settings] permissions is deprecated for dispatch; set [global] dispatch_permission_mode in ~/.config/niwa/config.toml instead (niwa config set dispatch-permission-mode <mode>). The workspace value still applies until it is removed
```

Nothing else changes yet. A `bypass` posture still derives
`bypassPermissions` for dispatch when nothing outranks it, and an `ask` posture
still writes `permissions.defaultMode: "default"` into the generated settings
files of the instance root, each repo, and the workspace root. Moving a shared
workspace off the key is its maintainers' call; each developer who wants bypass
on their own machine sets `dispatch_permission_mode` there.

## Claude Code may start in its default mode anyway

Claude Code doesn't fail when told to start in a mode it won't use. If the
requested mode is disallowed on the machine (by managed policy, for example) or
isn't supported by the model the worker runs, Claude Code starts the worker in
its default mode without saying so to niwa. niwa forwards the mode you asked
for, prints where it came from, and can't tell that the worker didn't get it.

That fallback errs toward more prompting, not less. If a worker keeps stopping
to ask when you expected it not to, check what your machine's Claude Code
policy allows and whether the dispatched model supports the mode.

## What it doesn't cover

The setting is read by `niwa dispatch`, and by `PrepareInstance` of niwa's [Go
library](library.md#preparing-an-instance). `niwa watch` sets the permission
mode of its own review and document sessions (see
[watch-reviews.md](watch-reviews.md)), and ephemeral sessions provisioned by the
SessionStart hook aren't launched by dispatch, so neither is affected.

The limit a dispatcher sets has gaps of its own: see [What the limit doesn't
reach](#what-the-limit-doesnt-reach).

## Upgrading

A niwa older than this limit let a session start a worker in any mode.

- Before you upgrade, for each long-running session that dispatches, run
  `niwa authority check --session <full session id> -C <instance folder>`.
  `niwa sessions --json` lists both, as `session_id` and `instance_path`. If it
  prints `permission mode: unknown from unrecorded` or `none from
  launch-record`, the session counts as `default`, and a wider setting is
  narrowed to that for its workers. An older niwa also prints `unknown` for a
  session launched in `auto` or `dontAsk`; the new one reads that mode from the
  same record. To get a wider mode, dispatch the session's work again with that
  mode, or dispatch the worker yourself from a terminal at the workspace root.
- With no mode from any source, a worker started by a dispatched session, or by
  an agent session niwa can't identify, now starts in `default`, or in the
  dispatcher's mode when `default` isn't within it, rather than in the mode your
  own Claude Code settings name, `plan` included.
  A dispatcher in `bypassPermissions` changes nothing.
- Scheduled jobs and other programs with no terminal get workers in the mode
  your own dispatches give, which can be wider than the `default` some earlier
  releases held them to. To keep a job's workers narrower, add
  `--permission-mode` with the mode you want to the job's own command. See
  [Scheduled jobs](#scheduled-jobs).
- A session dispatched in `auto` or `dontAsk` now has that mode on record. If a
  person later switches it to a mode that prompts, the gate denies a step it
  would have asked about before (see [The ask
  rule](gate-policy.md#the-ask-rule)).
