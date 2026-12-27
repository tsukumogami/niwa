# Stand-in host

Two small test programs for holding a Claude Code session as a child process
over its stream protocol: JSON lines in on standard input, JSON lines out on
standard output.

- `host` starts one child, passes it messages, can interrupt one of them, ends the
  child and reports how it ended.
- `child` is a scripted child. It needs no login, and unless a flag says otherwise
  it answers every message the same way.

Both are `package main`, so nothing here can be imported, and they aren't part
of a niwa release. They register nothing with niwa and write no niwa record.

A third program, `agent`, stands in for `claude` or `codex` where niwa starts one:
it takes the name it's run under, writes down the arguments, environment and folder
of each start in `runs.jsonl` beside itself, and leaves the session records niwa
reads. The tests that compare what niwa hands an agent start it.

## The host

```
host [--message TEXT]... [--interrupt N] [--interrupt-after 1s] [--timeout 2m] [--wait 2s] -- command [arg...]
```

The child's command is an argument, so a scripted child and a real one run
through the same code:

```bash
go build -o /tmp/host ./test/standin/host && go build -o /tmp/child ./test/standin/child
/tmp/host --message "hello" -- /tmp/child
env -u CLAUDECODE /tmp/host --wait 20s --message "hello" -- claude -p --input-format stream-json --output-format stream-json --verbose
```

The last line is one billed call on the machine's own login. It gives the session
longer to exit, and drops the variable Claude Code sets in the shells it starts,
as the real-mode test does.

Each `--message` is one turn: the host sends it and waits up to `--timeout` for
the turn's `result` line before it sends the next. Only one turn is ever open, so
the first result read during a turn is taken for that turn's (`--interrupt` checks
more, below), and one read between turns is dropped. The child gets the host's
working directory, environment and standard error. Its output lines are passed
through as they are, and the host adds one line at the end:

```json
{"type":"standin_report","pid":4242,"replies":1,"ended_by":"close","exit":"exit status 0"}
```

- `pid`: the child's process id, which is also its process group's.
- `replies`: turns that ended with a result that isn't an error. An interrupted
  turn isn't counted.
- `interrupt`: what came of `--interrupt` (below), once that message was sent.
- `ended_by`: the last step taken to empty the process group (below).
- `exit`: how the child itself ended, such as `exit status 0` or `signal: killed`.
- `error`: present when a message got no reply, the turn ended in an error, the
  interrupt didn't stop its turn, the child exited after it, or a process was left.
  The host then exits 1.

There is no report when the child's command can't be started, which exits 1, or
when the host's own arguments are wrong, which exits 2. Both say why on standard
error.

### Interrupting a turn

`--interrupt N` interrupts the turn of the Nth message, counting from 1, and then
sends the next message to the same child:

```bash
/tmp/host --interrupt 1 --message "one" --message "two" -- /tmp/child --long-turn
env -u CLAUDECODE /tmp/host --wait 20s --interrupt 1 --message "count to 500, one number a line" --message "reply with OK" -- claude -p --input-format stream-json --output-format stream-json --verbose
```

The last line is billed. The first message has to keep the turn going for longer
than `--interrupt-after`. The interrupt worked if `stopped` and `alive` are true,
`replies` is 1 and there is no `error`: the second message got its reply from the
same child.

The host waits for the child to start on the turn: the first line it prints after
the message, leaving out `system` lines other than `init`, which can come from
start-up. It gives the turn `--interrupt-after` to run, then sends:

```json
{"type":"control_request","request_id":"6f1c1f0e-7d0b-4c55-9d43-0c6a1b8f2e11","request":{"subtype":"interrupt"}}
```

It then waits for the turn's result. `--timeout` covers the whole turn, from the
message to that result. If it runs out, the host reports that the turn didn't stop
and ends the child without sending the next message. The report says what happened:

```json
"interrupt":{"message":1,"sent":true,"answer":"success","stopped":true,"alive":true,"result":"error_during_execution","terminal_reason":"aborted_streaming"}
```

- `sent`: the interrupt was written. False when the turn ended or the child exited
  first, `--timeout` ran out before the interrupt was due, or the write failed.
- `answer`: the child's answer to the request, `success` or `error: ` and a reason,
  or `none`.
- `stopped`: the turn ended with a result that says it was cut short: its
  `terminal_reason` is `aborted_streaming` or `aborted_tools`, or it has none and its
  subtype is `error_during_execution`. A turn that ran to its own end isn't stopped.
  A turn that failed for a reason of its own can have that subtype too, so without a
  `terminal_reason` read this together with `answer`.
- `alive`: the child was still running half a second after the turn's result, or
  after the host gave up on the turn.
- `result`, `terminal_reason`: the result's subtype and reason, when there was one.

With this flag each message also carries a `uuid`. A result that lists messages in
`user_message_uuids`, or names one in `user_message_uuid`, is taken only for a
message it names, so a late second result of the interrupted turn isn't taken for the
next reply. One that names no message and comes after the next message was sent can't
be told apart. A result's own `uuid` is a different id and isn't compared.

None of this has been checked against a real Claude Code. The request, its answer
and the result's fields are read from the source of the public
[Python Agent SDK](https://github.com/anthropics/claude-agent-sdk-python/tree/469aea858c5450670319a1b99127eed2899dd047/src/claude_agent_sdk)
(`_internal/query.py` and `types.py`). That an older Claude Code ends an interrupted
turn with `error_during_execution` and no `terminal_reason` is an assumption.

### How the host ends the child

The child runs in its own process group, and the host stops at the first step
that empties the group:

1. `exited`: nothing was left to end.
2. `close`: close the child's input and wait `--wait`.
3. `terminate`: send the group SIGTERM and wait `--wait`.
4. `kill`: send the group SIGKILL and wait up to five seconds. A process still
   there after that is reported in `error`.

A Ctrl-C, SIGTERM or SIGHUP to the host ends the child the same way. Two things
are out of its reach: a process that moved itself to another group, and a host
killed by any other signal, such as SIGKILL, which may leave the child running
with its input closed and nobody reading its output.

## The scripted child

A copy of the child can be written from this section.

It reads two kinds of line. One is a user message with text content, with or
without a `uuid`. Other fields are ignored:

```json
{"type":"user","message":{"role":"user","content":"hello"},"parent_tool_use_id":null}
```

It answers each one with these lines. The reply is `echo: ` and the message's
content, in both the `assistant` and the `result` line. The `system` line comes
before the first answer only, `num_turns` counts the messages so far, and
`session_id` never changes. The result's `uuid` is its own, ending in the same number
as `num_turns`. If the message had a `uuid`, every result for it, an interrupted
turn's included, also has `"user_message_uuid":"..."` and
`"user_message_uuids":["..."]` with that value.

Each line has to be written out at once, not held in a buffer, since the host waits
for it with the child's input still open:

```json
{"type":"system","subtype":"init","session_id":"00000000-0000-4000-8000-000000000000","claude_code_version":"scripted"}
{"type":"assistant","session_id":"00000000-0000-4000-8000-000000000000","parent_tool_use_id":null,"message":{"role":"assistant","content":[{"type":"text","text":"echo: hello"}]}}
{"type":"result","subtype":"success","is_error":false,"session_id":"00000000-0000-4000-8000-000000000000","uuid":"00000000-0000-4000-8000-000000000001","num_turns":1,"result":"echo: hello"}
```

The other is the interrupt shown above. It answers with the request's id and, when a
turn is running (`--long-turn`), ends that turn with a result:

```json
{"type":"control_response","response":{"subtype":"success","request_id":"6f1c1f0e-7d0b-4c55-9d43-0c6a1b8f2e11","response":{}}}
{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_streaming","session_id":"00000000-0000-4000-8000-000000000000","uuid":"00000000-0000-4000-8000-000000000001","num_turns":1}
```

A line that isn't JSON, or is any other message (another control request, content
missing or given as a list of blocks), ends it with exit status 1 and a reason on standard
error, and so does a user message sent while a turn is running. When its input closes
it exits 0.

| Flag | Effect |
|---|---|
| `--ignore-close` | stays alive after its input closes |
| `--ignore-term` | ignores SIGTERM |
| `--silent` | reads messages and interrupts and never replies |
| `--long-turn` | prints only the `system` line for the first message, whose turn then runs until an interrupt; later messages are answered as usual |
| `--ignore-interrupt` | reads interrupts and does nothing about them |
| `--leave-process` | starts a second process in its group before it reads anything; that one ignores closed input, holds none of the child's pipes and ends on SIGTERM |

These lines carry only the fields the host and its tests need. A real session
prints more fields and more kinds of line.

## Tests

`go test ./test/standin/...` builds both programs and runs the scripted cases;
pull-request checks run it as part of `go test ./...`.

The real-mode case, `TestRealExchange`, runs the same exchange against a real
`claude -p` and logs the Claude Code version. It is one billed call on the
machine's own login, so it runs only when asked for, and is skipped when there is
no `claude` or no login:

```bash
NIWA_STANDIN_REAL=1 go test -count=1 -v -run TestRealExchange ./test/standin/host
```
