# The dispatch mode: `--interactive` and `NIWA_DISPATCH_MODE`

Every worker `niwa dispatch` launches carries one variable saying whether a
person means to talk to it. `niwa dispatch --interactive` marks the worker as
a session someone will attach to, answer and steer; without the flag the
worker is marked as one that runs on its own. Hooks inside the worker read
the mark to decide how to behave, for example whether to stop and ask or to
keep going. niwa only sets the mark and keeps it stable. What a hook does
with it is the hook's business.

## The contract

A hook reads one variable:

| Name | Value | Meaning |
|------|-------|---------|
| `NIWA_DISPATCH_MODE` | `interactive` | dispatched with `--interactive`: a person will talk to this worker |
| `NIWA_DISPATCH_MODE` | `auto` | dispatched without it: nobody is expected to answer |

The values are exactly those two lowercase words. Any other value, and the
variable being absent, mean the session isn't one niwa dispatched with a mark.
That covers a session a person started themselves, a `niwa watch` review or
continuation, and a worker dispatched by a niwa from before the mark existed.
A hook should treat all of those the same way and never guess a mode from
them. shirabe's hooks read this variable, and any other hook may read it under
the same rules.

For a Claude Code worker niwa writes the variable in two places, with the same
value:

- the `env` object of the `--settings` document the worker is launched with,
  which is where Claude Code hands a hook its environment;
- the launch's process environment.

The settings env is the copy a hook reads. Checked on Claude Code 2.1.334
with a PreToolUse hook in a `claude --bg` session: the hook saw the value from
the settings document's `env` object, and a value exported only in the
launching shell didn't reach it, even when the shell set `NIWA_DISPATCH_MODE`
to the other value. niwa still writes both copies with the same value, so
nothing that reads the process environment sees a different answer.

A Codex worker gets `auto` in its process environment. Codex takes no settings
document, so `--interactive` can't reach its hooks and is refused (see below).

## What sets it and what doesn't

Every `niwa dispatch` sets it: `interactive` with the flag, `auto` without.
The flag goes with any `--profile`, with `--no-profile`, with `--model` and
with or without `--detach`, and prints nothing a dispatch without it wouldn't.

A value the launching shell exports is never passed on. niwa removes an
inherited `NIWA_DISPATCH_MODE` from every launch it shapes, so a worker
dispatched from inside an interactive session is `auto` unless its own
dispatch said `--interactive`. `niwa watch`'s review and continuation
launches carry no mark at all.

The name is one of the names niwa writes itself, so a workspace can't list
it in `[session.dispatch_env]` `passthrough` or `unset`: the config refuses to
load.

## The refusal

`--interactive` for an agent whose launch takes no settings document stops
before anything is created:

```
niwa: error: --interactive does not apply to the "codex" agent: its launch takes no settings document, so NIWA_DISPATCH_MODE can't reach its hooks. Dispatch it without --interactive
```

The exit code is non-zero and, under `--json`, the refusal document's reason
is `failed`.

## Where it is recorded

The launch record (`.niwa-launch/`) and the session mapping
(`.niwa/sessions/`) both hold the mode as `dispatch_mode`, beside the
profile's name. A record written before the mark existed has no
`dispatch_mode` key. The launch record also names who dispatched, as an
`attribution`: a person, or the agent session niwa detected behind the
dispatch (see [Who is calling](authority-grants.md#who-is-calling)). That decides who
may later switch the session off its dispatch mode (see below). A launch
record written before niwa recorded it has none.

## Resume and retask

`niwa resume` relaunches with the recorded settings document and the
recorded environment, so the worker comes back with the mode it was
dispatched with, whatever the resuming shell exports, and the rewritten
session mapping carries it. Before anything is restored, resume checks the
record:

- a `dispatch_mode` that is neither `interactive` nor `auto` refuses;
- when the record has a mode, `NIWA_DISPATCH_MODE` must be present, with
  exactly that value, in the recorded environment and in the recorded settings
  document's `env` object, or resume refuses;
- when the record has no mode, written before the mark existed, the variable
  must be absent from both; any value refuses, so a mark planted in an old
  record never reaches a worker.

`niwa retask` wakes a worker with no flags of its own: Claude Code re-applies
the settings document it saved with the job, and retask already refuses a
wake whose saved `--settings` differs from the launch record's. The wake's
process environment is the caller's with the dispatch names removed, and
then the recorded mode is put back on top. A worker dispatched `interactive`
therefore wakes with `interactive` in both its saved settings and its process
environment, never with a value the caller exports. A worker whose record has
no mode wakes with no mark, and a record whose mode is neither value refuses
the retask as `invalid-record`.

## What it doesn't do

The mark is fixed at dispatch: `NIWA_DISPATCH_MODE` always means the mode the
worker was dispatched with, and a continuation launched by `niwa watch`
doesn't take its predecessor's. It is a label hooks read, not an authority
grant: it changes nothing about what the worker may do (see
[authority-grants.md](authority-grants.md) for that).

A later change of mode is a separate record.
`niwa mode set <interactive|auto>` records a new mode in the session's state
record in the launch store. It leaves the variable, the launch record and the
saved settings as they were, so retask and resume still accept the worker, and
it doesn't wake the session. `niwa sessions <target>` shows the mode niwa
recorded, who it recorded as setting it and how, beside the session's wait.
Like the mark, the record grants no authority. A workspace with a
[mode command](session-watcher.md#the-mode-command) has it asked once after each
switch, so a store behind it learns of the change at once.

## Who records a mode change

`niwa mode set` places its caller (see [Placing the
caller](authority-grants.md#placing-the-caller)), and the change is recorded
under whoever niwa finds. `CLAUDE_CODE_SESSION_ID` chooses neither the
session nor the setter.

- **A person** at a terminal, outside every agent session, names the session
  with `--session <target>`, which takes the forms `niwa stop` accepts. A
  person always needs `--session`: without it the call is refused with
  `usage`, since a person has no session of their own. The change is recorded
  `set_by: person`, `via: outside`, with the person's attribution.
- **An agent** whose caller key identifies its session switches its own
  session with no flag, or with `--session` any session in its dispatch
  subtree. The change is recorded `set_by: agent` under the agent's own
  session, not the target's. When an agent switches its own session in a turn
  a person typed, the record adds `via: in-session-turn`: the person asked,
  and the agent ran the command. Naming a session outside its subtree is
  refused with `session-context`.
- **Any other caller** changes nothing. An agent no caller key identifies is
  refused with `unbound-session`, and a caller niwa can't place, such as one
  with no controlling terminal, with `caller-unplaced`. That includes a
  person on a host whose `/proc` is mounted with `hidepid`. For a person's
  own script over ssh, see [Placing the
  caller](authority-grants.md#placing-the-caller).

## How sticky a mode is

A switch to `interactive` holds the session, so anyone allowed to call
`mode set` on it may make that switch. The removal rule keeps the session's
unit and the session watcher leaves it alone, whether a person or an agent
set it.

A switch back to `auto` releases that hold, and only a person may release an
`interactive` mode a person asked for. A person asked for it when:

- a person set it, whether the record carries an attribution or was written
  before niwa placed its caller (it reads as a person's, marked
  `unverified`);
- an agent set it in a turn a person typed (`via: in-session-turn`);
- an agent set it, and the record carries no attribution or names an agent niwa
  couldn't identify;
- it's the dispatch mode, and the launch record doesn't name an identified
  agent as the dispatcher. A person, a dispatcher an older niwa couldn't
  place, an agent it couldn't identify, and a launch record with no attribution or no
  recorded dispatch mode all read as a person's.

An agent's switch to `auto` off such a mode is refused with `person-set`,
and the refusal tells it to ask a person. An agent may switch a mode an
identified agent set, at dispatch or later outside a person's turn, either
way within its subtree. A person may switch any mode either way.
