# Stand-in host

Two small test programs for holding a Claude Code session as a child process
over its stream protocol: JSON lines in on standard input, JSON lines out on
standard output.

- `host` starts one child, passes it messages, ends it and reports how it ended.
- `child` is a scripted child. It needs no login and answers every message the
  same way.

Both are `package main`, so nothing here can be imported, and they aren't part
of a niwa release. They register nothing with niwa and write no niwa record.

## The host

```
host [--message TEXT]... [--timeout 2m] [--wait 2s] -- command [arg...]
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
the turn's `result` line before it sends the next. A result doesn't name the
message it answers, so the host takes the next one it reads as the reply. The
child gets the host's working directory, environment and standard error. Its
output lines are passed through as they are, and the host adds one line at the
end:

```json
{"type":"standin_report","pid":4242,"replies":1,"ended_by":"close","exit":"exit status 0"}
```

- `pid`: the child's process id, which is also its process group's.
- `replies`: turns that ended with a result that isn't an error.
- `ended_by`: the last step taken to empty the process group (below).
- `exit`: how the child itself ended, such as `exit status 0` or `signal: killed`.
- `error`: present when a message got no reply, the turn ended in an error, or a
  process was left. The host then exits 1.

There is no report when the child's command can't be started, which exits 1, or
when the host's own arguments are wrong, which exits 2. Both say why on standard
error.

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
killed by any other signal, such as SIGKILL, which leaves the child running with
its input closed and nobody reading its output.

## The scripted child

A copy of the child can be written from this section.

It reads one kind of line, a user message with text content. Other fields are
ignored:

```json
{"type":"user","message":{"role":"user","content":"hello"},"parent_tool_use_id":null}
```

It answers each one with these lines. The reply is `echo: ` and the message's
content, in both the `assistant` and the `result` line. The `system` line comes
before the first answer only, `num_turns` counts the messages so far, and
`session_id` never changes. Each line has to be written out at once, not held in
a buffer, since the host waits for it with the child's input still open:

```json
{"type":"system","subtype":"init","session_id":"00000000-0000-4000-8000-000000000000","claude_code_version":"scripted"}
{"type":"assistant","session_id":"00000000-0000-4000-8000-000000000000","parent_tool_use_id":null,"message":{"role":"assistant","content":[{"type":"text","text":"echo: hello"}]}}
{"type":"result","subtype":"success","is_error":false,"session_id":"00000000-0000-4000-8000-000000000000","num_turns":1,"result":"echo: hello"}
```

A line that isn't JSON, or is any other message (a control request, content
missing or given as a list of blocks), ends it with exit status 1 and a reason on standard
error. When its input closes it exits 0.

| Flag | Effect |
|---|---|
| `--ignore-close` | stays alive after its input closes |
| `--ignore-term` | ignores SIGTERM |
| `--silent` | reads messages and never replies |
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
