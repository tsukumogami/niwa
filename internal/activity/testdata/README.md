# Transcript label fixtures

These fixtures carry the origin labels Claude Code writes on transcript
entries, copied from live sessions in December 2026 (Claude Code 2.1.300 to
2.1.332). Only the label fields and the shape of each entry were kept; every
message body, peer name and path was replaced with a placeholder.

How they were captured: the label fields (`type`, `isSidechain`,
`turnOrigin`, `promptSource`, `origin.kind`, `isMeta`, `wakeupSource`,
`sessionKind`) of every user entry in about 2,000 local transcripts were
projected with `jq` and tallied, without reading any message text.

## What the labels show

| Fixture | Source of the turn | Labels | A person's? |
|---------|--------------------|--------|-------------|
| all | the dispatch prompt (`claude --bg -- <prompt>`) | `turnOrigin: human`, `promptSource: typed`, `origin.kind: human` | no: it's the opening turn |
| `typed.jsonl` | a person typing, including an accepted suggestion and a queued prompt | `turnOrigin: human`, `promptSource` `typed`, `suggestion_accepted` or `queued` | yes |
| `remote-control.jsonl` | typing through Remote Control, in a session with `bridge-session` entries | `turnOrigin: human`, `promptSource: typed`, `origin.kind: human` | yes |
| `self-wake.jsonl` | a keep-alive self-wake | `turnOrigin: scheduled`, with `wakeupSource` `schedule_wakeup` or `loop_wakeup` on older builds and no other label on 2.1.332 | no |
| `origins.jsonl` | another session, a task notification, the harness, the SDK, a sidechain, a tool result | `peer`, `task_notification` (or only `origin.kind: task-notification`), `system`, `sdk`, `isSidechain: true`, no labels | no |

A self-wake never carries `turnOrigin: human`, so `turnOrigin` alone tells it
from typing. Remote Control typing carries exactly the labels local typing
does: every human-labelled turn found right after a bridge sequence advance
read `human`/`typed`/`human`, so it counts as a person's.

## Delay between a wake and its transcript entry

Across 32 sessions started with `niwa dispatch`, the opening turn's
`timestamp` landed between 0.6 and 6.0 seconds after the launch record's
`written_at` (most between 5.1 and 6.0 seconds). The ledger's 120-second
claiming window covers that with a wide margin. `--resume` wakes weren't
timed separately: no record holds the time of a past retask or resume.
