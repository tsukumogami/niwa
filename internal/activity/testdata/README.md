# Transcript label fixtures

These fixtures carry the origin labels Claude Code writes on transcript
entries, copied from live sessions in December 2026 (Claude Code 2.1.300 to
2.1.332). Only the label fields and the shape of each entry were kept; every
message body, peer name and path was replaced with a placeholder.

How they were captured: the label fields (`type`, `isSidechain`,
`turnOrigin`, `promptSource`, `origin.kind`, `isMeta`, `wakeupSource`,
`sessionKind`) of every user entry in about 2,000 local transcripts were
projected with `jq` and tallied, without reading any message text.
`permission.jsonl` was captured the same way in December 2026 (below).

## What the labels show

| Fixture | Source of the turn | Labels | A person's? |
|---------|--------------------|--------|-------------|
| all | the dispatch prompt (`claude --bg -- <prompt>`) | `turnOrigin: human`, `promptSource: typed`, `origin.kind: human` | no: it's the opening turn |
| `typed.jsonl` | a person typing, including an accepted suggestion and a queued prompt | `turnOrigin: human`, `promptSource` `typed`, `suggestion_accepted` or `queued` | yes |
| `remote-control.jsonl` | typing through Remote Control, in a session with `bridge-session` entries | `turnOrigin: human`, `promptSource: typed`, `origin.kind: human` | yes |
| `self-wake.jsonl` | a keep-alive self-wake | `turnOrigin: scheduled`, with `wakeupSource` `schedule_wakeup` or `loop_wakeup` on older builds and no other label on 2.1.332 | no |
| `origins.jsonl` | another session, a task notification, the harness, the SDK, a sidechain, a tool result | `peer`, `task_notification` (or only `origin.kind: task-notification`), `system`, `sdk`, `isSidechain: true`, no labels | no |
| `permission.jsonl` | the tool result that follows a permission prompt | no origin labels; `permissionDecision.source` is `user_temporary` (a person approved, `grantScope: once`) or `user_reject` (a person refused) when a person answered, and `config` (a setting, the permission mode or the classifier) or `hook` (a PreToolUse hook) otherwise | yes for a `user_` source (an SDK entry has its own rule, below), as activity, never as a typed turn |
| none; built in `compact_summary_test.go` | the summary Claude Code writes when it compacts a conversation | `isCompactSummary: true`, with the `turnOrigin` of the turn that was running | no |

The summary's row comes from issue 1702, not from the captures above: in the
sessions it reports (Claude Code 2.1.357), each summary's `turnOrigin` matched
the latest prompt before the compaction.

A self-wake never carries `turnOrigin: human`, so `turnOrigin` alone tells it
from typing. Remote Control typing carries exactly the labels local typing
does: every human-labelled turn found right after a bridge sequence advance
read `human`/`typed`/`human`, so it counts as a person's.

`permission.jsonl` came from a second tally, of the `permissionDecision`
member's `source`, `decision`, `grantScope` and `reasonType` on every entry
that carries one, across about 30 days of local transcripts (Claude Code
2.1.312 to 2.1.337). Every entry with a `user_` source was a main-chain or
sidechain tool result with no origin label. Of roughly 103,000 decisions, 127
were `user_temporary` and 13 `user_reject`; the rest were `config` or `hook`.
No `user_` source was seen on any other kind of entry.

In an entry whose `entrypoint` starts with `sdk-`, an answer counts as a
person's when `source` is `user_temporary`, `reasonType` is absent and
`grantScope` is `once`. Entries with any other `entrypoint`, or none, go by
`source` alone. No fixture here holds an SDK entry: `sdk_answer_test.go` builds
its own.

## Slash commands and compactions

A slash command usually leaves an entry with no label that says who sent it,
and the form varies by version and by command. These forms come from issue
1744, not from the captures above:

| Form | Seen for | Claude Code |
|------|----------|-------------|
| a `user` entry with no origin label, its text starting `<command-name>`, with a `rowSource` (`local` on 2.1.357) | `/model`, `/login` | both on 2.1.357; `/model` on 2.1.346 too |
| the same, with no `rowSource` | `/model`, `/compact` | `/model` on 2.1.311 and earlier; `/compact` on 2.1.250 and 2.1.283 only |
| a `system` entry, `subtype: local_command`, the text in its top-level `content` (`isMeta: false` on 2.1.357) | `/remote-control`, `/model` | `/remote-control` on 2.1.357; `/model` on 2.1.346 |
| a `user` entry with `origin.kind: human`, its text starting `<command-message>` | a skill's command | 2.1.357 |
| a `system` entry, `subtype: compact_boundary`, `compactMetadata.trigger: auto` | a compaction Claude Code started | not recorded |

An entry with an origin label goes by its label. One without may be a
person's, and so may a boundary whose trigger is anything but `auto`, a missing
one included: niwa can't tell, and waits as long as it would for a person's
turn. One prompt niwa sent accounts for one such entry, so after `niwa resume`
with `/compact`, which may leave both the command and its boundary, the second
counts as a possible person's (`niwa retask` refuses `/compact`). The prompt
accounts for none when a turn with a person's label is dated in the 30 seconds
after niwa sent it: that turn may be the prompt itself, even when an earlier
prompt that never arrived was matched with it. Two prompts with the same first
entry after them account for that one alone.

Not measured:

- a `/compact` entry on a current version;
- the `compactMetadata.trigger` of a compaction started by hand (expected to
  be `manual`);
- a command sent through `claude -p`;
- whether `/clear` leaves a transcript that opens with a command;
- whether a `local_command` entry, or another entry with no label and none of
  the three members below, can come before the prompt of a session started with
  `niwa dispatch`. After one, that prompt counts as a person's;
- the entry of a skill the model runs by itself.

Three members of an unlabelled command's entry say Claude Code wrote it, and
then it counts as nothing new. `isMeta: true` has been seen, on caveats and on
messages from another session or the harness. `rowSource: harness` has been
seen, on the note after a restart (2.1.346). A `sourceToolUseID` is an
assumption: no entry here or in the issue shows one on a command. None of the
three has been seen on a command's own entry. A skill run by the model whose
entry has none of them counts as a possible person's.

No fixture here holds a command. `command_test.go` builds its own from the
field names.

## Delay between a wake and its transcript entry

Across 32 sessions started with `niwa dispatch`, the opening turn's
`timestamp` landed between 0.6 and 6.0 seconds after the launch record's
`written_at` (most between 5.1 and 6.0 seconds). The ledger's 120-second
claiming window covers that with a wide margin. `--resume` wakes weren't
timed separately: no record holds the time of a past retask or resume.
