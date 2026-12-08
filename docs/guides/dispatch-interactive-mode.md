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
`dispatch_mode` key.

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

The mode a session is in now is a separate record. `niwa mode set
<interactive|auto> --session <target>`, run from outside any session, records
a new mode in the session's state record in the launch store. It leaves the
variable, the launch record and the saved settings as they were, so retask and
resume still accept the worker, and it doesn't wake the session. `niwa
sessions <target>` shows the mode in force, who set it and how, beside the
session's wait. Inside a session, `niwa mode set` switches that session's own
mode: the agent can set `auto` in any turn, and `interactive` only in a turn a
person typed, which niwa records as the person's change. Like the mark, the
record grants no authority.
