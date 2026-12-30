# Dispatch lineage

Every worker `niwa dispatch` launches for Claude Code carries lineage resource
attributes on its OpenTelemetry telemetry, so its metrics and events can be
traced back to the dispatch that made it. This guide says what they are, where
their values come from, how they reach the worker, and what niwa does with the
resource attributes you already set.

## The attributes

| Attribute | Value | When it's left out |
|---|---|---|
| `niwa.dispatch.id` | A fresh version-4 UUID per dispatch | Never, for a Claude worker |
| `niwa.dispatch.slug` | The `--name` slug, with `_` written as `-`; with `--throwaway` it begins with `throwaway-dont-approve-` | No `--name`, or nothing usable in it, unless `--throwaway` is given |
| `niwa.parent.session.id` | The id of the session that ran `niwa dispatch`, from its caller key when that identifies one, else from `CLAUDE_CODE_SESSION_ID` | Dispatched from a plain shell, or the value isn't id-shaped |
| `niwa.requested.skill` | The `--skill` value, `<plugin>:<name>` | No `--skill` |
| `niwa.brief.id` | `sha256:` and the hex digest of the `--brief` file's content, or of the prompt when there's no `--brief` | Never |
| `niwa.workspace` | The `name` in the workspace's `.niwa/workspace.toml` | The name doesn't match the value pattern below. A configuration that can't be read refuses the dispatch before launch, so it never reaches this point |
| `niwa.authority.level` | The dispatch's resolved authority level: `autonomous`, `supervised` or `strict` | Never, for a Claude worker |
| `niwa.authority.grant` | The granted authorities in `merge-pr`, `close-issue`, `cut-release` order, joined with `/` (`merge-pr/close-issue`), or `none` | Never, for a Claude worker |
| `niwa.dispatch.purpose` | `delivery` or `evaluation`, the dispatch's recorded purpose (see [What a dispatch is for](#what-a-dispatch-is-for)) | The dispatch has no recorded purpose |
| `niwa.host.name` | The name of the program that holds the session (see [A session a program starts](#a-session-a-program-starts)) | Always, for a worker `niwa dispatch` starts |

The two authority attributes are observability only. The record dispatch
writes into the instance before the worker starts is what anything that
decides on a grant reads; the grant joins with `/` because a comma would split
the attribute list.

An attribute that has no value is left out, never sent empty. niwa never guesses
one: with no `--skill` there is no requested skill, and the parent is never
inferred from the process tree.

Every value must match `^[A-Za-z0-9._:/@-]{1,128}$`. A value that doesn't is
dropped, and `niwa dispatch` names the attribute (never the value) on stderr;
see [When you see a warning](#when-you-see-a-warning). The parent session id
is the exception: it's left out without a warning. niwa checks it against the
session id format when it works out who is calling, before the attribute list
is built, so with no caller key to identify the session, a malformed
`CLAUDE_CODE_SESSION_ID` means the dispatch has no parent session at all,
and the lineage record says how the link was settled (see
[How each link was established](#how-each-link-was-established)).
The workspace attribute is the configured name, the same on every machine and
every instance; it isn't the instance's directory name or a local alias the
workspace was initialized under.

## The flags

- `--brief <path>` names the file holding the worker's brief. It must be a
  readable regular file of at most 1 MiB inside the workspace, symlinks
  followed; anything else refuses the dispatch before an instance is created.
  Only its content digest leaves the machine, never its path or content. The
  digest identifies the file as it was at dispatch time.
- `--skill <plugin>:<name>` names the skill the brief asks the worker to run.
  A value of another shape refuses the dispatch before an instance is created.
- `--purpose delivery|evaluation` says what the dispatch is for. Any other
  value, an empty one included, is a usage error, and nothing is created or
  launched. See [What a dispatch is for](#what-a-dispatch-is-for).

The `/dispatch` skill niwa installs at the workspace root passes `--brief` with
the brief file it writes, and `--skill` when the brief names a skill.

## How the attributes reach the worker

Claude Code reads every resource attribute from one variable,
`OTEL_RESOURCE_ATTRIBUTES`, a comma-separated `key=value` list. Whichever layer
sets it last replaces the whole list. A background worker is started by Claude
Code's background daemon, so the environment `niwa dispatch` runs in isn't a
dependable way to reach it; the settings document niwa passes with
`--settings` is.

niwa therefore composes one value and sends it twice, with identical content:
as `env.OTEL_RESOURCE_ATTRIBUTES` in the launch's `--settings` document, and in
the environment of the process it starts. Whichever of the two Claude Code lets
win, the worker ends up with the same list. The daemon keeps the settings
document with the worker's launch flags, so the attributes come back when the
daemon resumes the worker.

The same `env` object also carries `NIWA_REAP_KEY` and any names the workspace
passes through with `[session.dispatch_env]`; see
[Passing variables through to dispatched workers](session-env-passthrough.md).

The tests hold this without depending on which order Claude Code picks. The
`internal/otelprecedence` package works out the worker's value from a recorded
launch and the user settings file three ways: settings first, launch
environment first, and no launch environment. The dispatch tests and the
scenarios in `test/functional/features/dispatch-lineage.feature` require every
niwa attribute and every seeded user entry under all three, and a launch that
drops either copy fails at least one of them.

## Your own resource attributes are kept

If your Claude Code user settings (`settings.json` under `CLAUDE_CONFIG_DIR`
when it's an absolute path, or `~/.claude/settings.json`) set `env.OTEL_RESOURCE_ATTRIBUTES`, or the shell
you dispatch from exports it, niwa carries those entries forward:

1. the entries from your user settings, in their order, byte for byte;
2. then each entry from the dispatching environment whose key your settings
   don't already set;
3. with any entry in the `niwa.` namespace removed from both;
4. then niwa's own entries.

niwa reads only that one key of the settings file and never prints it. If the
inherited value can't be carried safely (the settings file can't be read,
isn't a regular file, is larger than 1 MiB or isn't valid JSON, its `env`
isn't an object, the key isn't a string, or an entry isn't a single `key=value`
pair of printable ASCII without spaces, `,`, `;`, `\` or `"`, with key and value
at most 255 characters), niwa sends no attributes at all, prints a warning that
names the reason and quotes nothing, and the dispatch still goes ahead. The
worker then gets exactly what it would have had without niwa: your attributes,
and no lineage.

What this means for what you set:

- Inherited attributes now reach the worker's command line, the background
  daemon's saved job state, and the worker's exported telemetry. They must hold
  no secret, as they already must for any telemetry.
- The slug and the workspace name are exported.
- A managed settings value for `OTEL_RESOURCE_ATTRIBUTES` wins over niwa's.
- niwa reads only your user settings file and the dispatching environment.
  Project settings in the new instance and managed settings aren't read, so
  an entry set only there isn't carried forward, and if Claude Code lets one
  of them win, its value replaces niwa's list, lineage included.

## When you see a warning

Each warning goes to stderr and quotes no value. The dispatch goes ahead
either way.

```
niwa dispatch: niwa.workspace left out: its value doesn't fit the attribute alphabet
```

The named attribute's value doesn't match `^[A-Za-z0-9._:/@-]{1,128}$`, so the
worker carries every other attribute but that one. For `niwa.workspace`,
rename `name` under `[workspace]` in `.niwa/workspace.toml` to 1 to 128 of
`A-Z a-z 0-9 . _ : / @ -`. The other attributes are checked or built before
this point, so they don't normally show up here.

```
niwa dispatch: the resource attributes in the user settings file can't be carried: the file isn't valid JSON; leaving the worker's attributes as they are, with no lineage (see docs/guides/dispatch-lineage.md#when-you-see-a-warning)
```

niwa couldn't carry your inherited resource attributes, so it sent none of
its own: the worker gets exactly what it would have had without niwa. The
source is `the user settings file` or `the dispatching environment`, and the
reason says what to fix:

| Reason | What to do |
|---|---|
| `the file can't be read` | Check the settings file's permissions. |
| `the file isn't a regular file` | Replace the directory, device, FIFO or socket at that path with the settings file. |
| `the file is larger than 1 MiB` | Trim the settings file; niwa won't read one past 1 MiB. |
| `the file isn't valid JSON` | Fix the syntax, such as a trailing comma, in the settings file. |
| `its env isn't an object` | Write `env` in the settings file as an object of names and values, `{"NAME": "value"}`. |
| `its env.OTEL_RESOURCE_ATTRIBUTES isn't a string` | Write the value as one quoted string of `key=value` entries joined with `,`. |
| `it has an entry the attribute parser rejects` | Fix the entry in the settings file's `env` or in the shell's `OTEL_RESOURCE_ATTRIBUTES`: each must be a single `key=value` pair of printable ASCII without spaces, `,`, `;`, `\` or `"`, key and value at most 255 characters. Claude Code would drop the whole list for that entry anyway. |

## Sessions niwa doesn't launch

A session you start yourself, at a workspace root or in an instance, or one a
SessionStart hook provisioned an instance for, gets no lineage attributes.
niwa has no launch argument to add to it, and writing the variable into the
instance's project settings would replace your own attributes with a copy that
goes stale when yours change.

A session you reopen yourself with plain `claude --resume`, outside the daemon,
starts a new process without niwa's settings document and doesn't carry the
attributes either.

## A session a program starts

A program that hosts Claude Code can have
[the library](library.md#starting-the-session) compose a session's launch. That
session gets the attributes above, with these differences:

- The last one is `niwa.host.name`, the name the program registered the session
  under.
- There is no parent session, requested skill or purpose. The level is `strict` and
  the grant `none`.
- `niwa.brief.id` is the digest of the session's task, and is left out when it has
  none.

The program passes the session's variables itself, and niwa writes none of their
values to a file. So your own attributes are carried by another rule than
[a dispatch's](#your-own-resource-attributes-are-kept):

- When your Claude Code settings file sets some, the session gets those and niwa's.
  Attributes that only the program's variables have are left out, and the launch
  has a warning that says so.
- When it sets none, the session gets the ones in the program's variables and
  niwa's, in its environment alone.
- When the ones to carry can't be read, nothing of niwa's is sent, as with a
  dispatch, and the launch has a warning. The program's own don't count here when
  your settings file sets some: they are left out as above.

## Seeing a dispatch's identity

`niwa list --json` shows `dispatch_id` and, when niwa recorded one,
`parent_session_id` for an instance whose dispatched session is still mapped.
Both are part of its output and keep their names and meaning. The worker
doesn't read them. `parent_session_id` names a session on this machine and is
there for local display only: `niwa list` prints it and sends it nowhere.
Once the instance is gone, the lineage record below still has both.

## The lineage record

Every dispatch that keeps its instance also writes one lineage entry, named by
its dispatch id, into `<workspace root>/.niwa-lineage/`. The store sits outside
every instance and outside the workspace's `.niwa/` configuration directory, so
nothing that tears an instance down touches it: a reap of any kind, `niwa
destroy` with or without `--keep-session`, `niwa reset`, a failing on-reap
command and `niwa apply` all leave entries as they were. Entries last until the
workspace is destroyed; `niwa destroy --workspace` removes the store with it. A
workspace that never dispatched has no store. For a program that reads an entry,
`formats/lineage-entry/v1.schema.json` defines every member (see
[Published formats](library.md#published-formats)).

An entry records the dispatcher at dispatch time, and niwa never changes it
after the worker's session id is filled in. Re-parenting a session by message,
or a coordinator handing its work to a successor, doesn't show up in it.

### How each link was established

An entry carries two parent links, each with the id niwa found and how it came
by it, and the person the dispatch acts for, as niwa recorded it:

| Source | Meaning |
|---|---|
| `observed` | it matched niwa's own records |
| `handed` | niwa recorded no check of it |
| `mapped` | niwa found it through a session mapping, with no check recorded |
| `keyed` | a caller key identified the caller: the key's hash matched the one a dispatch-written session mapping records, and that mapping named the session and, at the workspace root, its dispatch. Inside an instance only the session link is `keyed`, when the instance's newest mapping names another session, which `mapped_session_id` then records |
| `unverified` | the claimed session didn't match the mapping niwa holds for the dispatcher's instance; `mapped_session_id` names one it does hold |
| `stripped` | the caller ran in an agent session niwa couldn't verify, so the session it named isn't recorded; the link has no id |
| `none` | niwa recorded no parent |

Only `observed` counts as observed. Treat every other value as not observed,
`keyed` included, and so is a value this niwa doesn't know yet. Like the
rest, every source is advisory. `niwa lineage show` prints
`(not observed)` after each of them.

What to expect in practice:

- An agent session at the workspace root with no caller key that identifies
  it, such as a person's own interactive chat, an imported session or a
  session dispatched before niwa minted caller keys, is recorded as
  `stripped`, with no id (see
  [Who is calling](authority-grants.md#who-is-calling) for how a caller key
  identifies a session). niwa can't verify such a caller, so it holds no named
  authority and the session it dispatches can't dispatch in turn. That
  dispatch's parent dispatch is `none`. When the caller is a manager niwa
  dispatched before caller keys, placed by its Claude Code session record,
  the worker's launch record keeps that manager's dispatch id, so
  `niwa stop`, `niwa cleanup` and `niwa retire` find the worker in the
  manager's subtree; the lineage entry still records `none` (see [Sessions
  dispatched before caller
  keys](authority-grants.md#sessions-dispatched-before-caller-keys)).
- A plain terminal at the root, with no agent session above it, records the
  parent session as `none` when it names no session, and as `handed` when its
  session id variable (`CLAUDE_CODE_SESSION_ID` for Claude) names one. The
  parent dispatch is `mapped`, never `observed`, when that session's mapping
  names a dispatch, as for an imported session whose id collides with a local
  one. Otherwise it's `none`.
- A program with no terminal and no agent session detected behind it, such as
  a cron job, a CI runner or a desktop app, is recorded as a plain terminal is
  (see [Who is calling](authority-grants.md#who-is-calling)). An older niwa
  recorded it as `stripped`.
- Inside an instance, the calling session is the one its caller key
  identifies, whatever the session id variable says, and the one the variable
  or the session record names when no key identifies any. Without
  `--parent-from`, it links as `observed` when it is the instance's newest
  mapped session and as `handed` when the instance has no mapping. When
  another session is the newest mapped one, it links as `keyed` if a caller
  key identified it and as `unverified` if not. An agent session there that
  no key identifies and that names no session is `stripped`. The parent
  dispatch link is the instance's in every case.
- `--parent-from` makes the parent dispatch link `handed`, or `none` when the
  anchored instance has no record. The one exception is a coordinator at the
  workspace root that anchors its own instance, described next. The parent session is `handed` when niwa
  has a calling session id, `none` when the dispatching shell names no
  session, and `stripped` for an agent session niwa can't verify, as above.
- A worker a coordinator dispatches from the workspace root links to the
  coordinator's session and to its dispatch as `keyed`, not observed: the root
  has no record of its own, so the coordinator's caller key picks its
  session, and niwa finds its dispatch through that session's mapping, the
  one whose recorded hash the key matched. Only an actual key match gives
  `keyed`; the session id variable is ignored there and never sets it. The
  worker's authority record links the same dispatch, with
  `parent_dispatch_source: keyed`, so the two records agree on the parent
  (see [The parent link](authority-grants.md#the-parent-link-and---parent-from)
  for the cases where they can still differ, and which to trust). With
  `--parent-from` the session link is still `keyed`. The dispatch link is
  `keyed` too when the anchored instance's dispatch is the one the key's
  session mapping names, as when a coordinator anchors its own instance, so
  the coordinator can retire the workers it dispatched that way. An anchor
  naming any other dispatch stays `handed`. The authority record still says
  `parent_dispatch_source: anchor` either way, since that is where the id
  came from. An older niwa recorded that dispatch link as `handed` even when
  the coordinator anchored its own instance. Such an entry keeps saying
  `handed`, but the commands that act on a coordinator's own workers follow
  the link when the entry's session link is `keyed` and that session's
  mapping still names the same dispatch (see
  [Placing the caller](authority-grants.md#placing-the-caller)).
- `unverified` can appear with nothing wrong when no caller key identifies
  the session, since a resumed session or a Codex worker may not keep the
  session id niwa mapped. The parent dispatch link is the one to follow for
  the tree.
- A resumed Claude session that got a new session id keeps its record under
  the original id.

`observed` means the session id and working directory the caller claimed
matched niwa's records. A process running as the same user that reads the
mapping names can arrange both, so `observed` says the records agree, not who
ran the command.

`keyed` is a different check: someone held a bearer secret whose hash the
dispatch recorded. It is not a stronger `observed`, and it doesn't carry a
principal's trust as `observed` would; a principal inherited through a
`keyed` link has trust `handed`. We infer the same caveat holds for it: a
process running as the same user can arrange either an observed link or a
key match, since it can read another session's key (see
[Who is calling](authority-grants.md#who-is-calling) for where a key can be
read). So `keyed` says a key matched, not who ran the command.

### The person a dispatch acts for

The principal is empty until you set it in your personal niwa config,
`$XDG_CONFIG_HOME/niwa/config.toml` (`~/.config/niwa/config.toml` when
`XDG_CONFIG_HOME` is unset):

```toml
[global]
principal = "dana@example.com"
```

A value is 1 to 128 letters, digits, `.`, `_`, `-`, `@` or `+`; any other
value refuses every dispatch on the machine. A dispatch with no parent
dispatch records it as `declared` with trust `observed`, or `handed` when its
parent session is `stripped`. A dispatch whose parent entry can be read
inherits the parent's principal, an empty one included, as `inherited`. Its
trust stays `observed` only when the parent dispatch link is `observed`, the
parent session is the one the dispatcher's instance maps to (not
`unverified`, and not `keyed` with a `mapped_session_id`), and the parent's
own principal trust is `observed`. Anything else, such as a worker a
coordinator dispatches from the workspace root (a `keyed` or `mapped` link)
or one dispatched with `--parent-from`, gets trust `handed`. A parent link whose entry can't be read
gives the declared principal with trust `handed`. When the principal has no
name, don't read anything from its trust. A worker can read its own principal
with `niwa lineage show` or `niwa authority show` from its instance, and
passes it on by dispatching from there.

The declared principal is machine-wide: every workspace on the machine records
the same one, any process running as you can read it, and it follows whichever
personal config the environment points niwa at. Clearing it doesn't change
entries already written. niwa never derives it from a login, a token or the
operating-system account, and never adds it to the worker's telemetry.

### What a dispatch is for

Delivery runs ship work; evaluation runs exercise a skill or a workflow to see
how it behaves. Telemetry from both looks the same, so a team that wants to
count only one kind tags the dispatch:

```sh
niwa dispatch --purpose delivery "fix the cache eviction bug"
niwa dispatch --purpose evaluation --skill shirabe:work-on "run the canary issue"
```

The purpose is recorded in four places:

- the lineage entry, as `"purpose": {"value": "delivery", "source": "flag"}`;
- the worker's resource attributes, as `niwa.dispatch.purpose`;
- the worker's environment, as `NIWA_DISPATCH_PURPOSE`, in the launch
  settings document and the process environment alike, and in the launch
  record that `niwa resume` and `niwa retask` put back;
- the session mapping, which `niwa list --json` shows as `"purpose"` on the
  instance.

A dispatch with no `--purpose` and no parent dispatch records nothing: the
entry has no `purpose` member, the worker gets neither the attribute nor the
variable, and one inherited from the dispatching shell is removed rather than
passed on. A shell's own `niwa.dispatch.purpose` attribute is replaced, never
sent twice.

**Inheritance.** A dispatch made without the flag from inside a dispatched
worker takes its parent dispatch's purpose, with `source` `inherited`. The
parent is found the way the principal's is: the parent dispatch link must
resolve to an entry that can be read. A purpose this niwa doesn't know (one a
later release added) isn't inherited.

**Evaluation is kept.** Under an evaluation parent, a child stays evaluation:
`--purpose delivery` there is recorded as `evaluation` with `source`
`inherited`, and `niwa dispatch` prints a warning saying so. Under a delivery
parent, `--purpose evaluation` is taken as asked. Work started to evaluate
something can't turn its children into delivery counts.

**Child processes.** The variable and the attribute reach every process the
worker starts, not only its own session. An evaluation run started inside a
delivery worker without its own dispatch (a nested Claude session, a script
that exports the telemetry) carries `delivery` too. A consumer that needs
exact counts should treat the `session_id` the lineage entry records as the
dispatch's session and any other session under the same `niwa.dispatch.id`
as nested.

An older niwa reads an entry with a `purpose` member as it reads any member it
doesn't know: it keeps it and shows the rest of the entry.

### What the record is not

Any process running as the same user can edit the store, so every entry is
advisory: use it to understand a tree, not to decide what a session may do.
The authority record is what a gate reads (see
[Authority levels and named grants](authority-grants.md)).

Lineage never travels with a session export or import; an imported session
brings no entries with it.

Writing and reading lineage touches only local files: it makes no network
call and needs no workflow engine on `PATH`.

Keep `.niwa-lineage/` out of anything published from the workspace root. A
workspace root under version control needs this ignore line:

```
.niwa-lineage/
```

### `niwa lineage show`

```sh
niwa lineage show [<dispatch id>] [--session <id> | --instance <name> | -C <dir>] [--json]
```

`show` prints an entry and then each ancestor reached through its parent
dispatch ids, nearest first. Unlike `niwa authority show`, it takes the
dispatch id as a positional argument. At most one selector applies:

- a dispatch id, the entry with that id;
- `--session <id>`, the entries whose worker session id it is;
- `--instance <name>`, the entries for that instance name;
- with none of these, the instance holding `-C`'s directory or the working
  directory, by its authority record's dispatch id. When that instance has no
  record, or a record that exists but can't be read, `show` falls back to
  matching its instance name and prints `selected by instance name`.

`--session` and `--instance` may match more than one entry, an older entry
for a reused session id or instance name among them. The chain starts from
the latest written, ties going to the lower dispatch id, and the other matches
are listed. Neither ever matches an entry of a later version.

The walk stops at an entry with no parent (`root`), a parent with no entry
(`not-on-record`), an entry that can't be read (`unreadable`), one of a later
version (`later-version`), an id already printed (`cycle`) or 64 levels
(`depth`). A tool reading the stop treats any value it doesn't know as not
`root`.

Exit codes: 0 printed, including a selected entry of a later version; 1 no
lineage entry, an unreadable selected entry, a bad `-C`, an unreadable store or
outside a workspace; 2 usage.

`--json` prints one `niwa.lineage.chain/v1` document:

```json
{
  "schema": "niwa.lineage.chain/v1",
  "chain": [
    {
      "schema": "niwa.lineage.entry/v1",
      "dispatch_id": "6f1d1a52-3c0e-4b7e-9a3f-2f1f8d6f0a11",
      "instance": "tsuku+fix-cache-1a2b3c4d",
      "agent": "claude",
      "origin": "dispatch",
      "written_at": "2026-10-23T18:02:11Z",
      "session_id": "b0b0b0b0-1111-4111-8111-b0b0b0b0b0b0",
      "parent_session": {"id": "a0a0a0a0-1111-4111-8111-a0a0a0a0a0a0", "source": "observed"},
      "parent_dispatch": {"id": "0c5e2b44-7d1a-4f3e-8b2c-5a4d3c2b1a09", "source": "observed"},
      "principal": {"name": "dana@example.com", "source": "inherited", "trust": "observed"}
    }
  ],
  "stop": "not-on-record",
  "matched": 1,
  "matches": ["6f1d1a52-3c0e-4b7e-9a3f-2f1f8d6f0a11"],
  "instance_name_fallback": false
}
```

Each readable level is the entry exactly as stored, members this niwa doesn't
know included. A level of a later version is
`{"dispatch_id", "schema", "known": false}`; one that can't be read, or isn't
on record, is `{"dispatch_id", "error"}`. `session_id` is the worker's session
id as niwa first recorded it, so it can be missing or out of date.
`mapped_session_id` is a session id niwa's records held for the caller's
instance, and may be left out. `purpose` is absent when none was recorded.

### `niwa lineage list`

`list` prints every entry in the workspace, latest written first, one line
each: the dispatch id, the worker session id, the parent session with its
source, the principal, and the purpose (`none` when there is none). An entry that can't be read lists as its id and
error, and the rest still list. `--json` prints one `niwa.lineage.list/v1`
document, `{"schema": "niwa.lineage.list/v1", "entries": [...]}`, each entry
shaped like a chain level above.

Exit codes: 0 listed (nothing, when there's no store); 1 the store can't be
read or outside a workspace; 2 usage.

## Other agents

Codex dispatches are unchanged: a Codex launch has no settings document to
carry the attributes, and whether its telemetry reads them from the launch
environment is unverified. The capability table in `codex-agent.md` lists this
as a row niwa hasn't built. A Codex dispatch's purpose is still recorded in its
lineage entry, its session mapping and `NIWA_DISPATCH_PURPOSE` in its launch
environment, so a telemetry query that filters on `niwa.dispatch.purpose` won't
see Codex runs; read the entry or the mapping for them.

## The live check

`test/live/lineage_live_test.go` checks the delivery on a real machine. It
starts a local OTLP/HTTP listener that records attribute keys only, launches a
throwaway background worker whose settings document sends its telemetry there,
and reports each lineage key by name and your own keys as a count. An opt-in
arm stops the background daemon and resumes the worker without settings, to
check that the daemon kept them. Run it after upgrading Claude Code:

    NIWA_LIVE_PROBE_PARENT=<a directory Claude Code trusts> \
      go test -tags live -count=1 -run TestLineageAttributesReachBackgroundWorker -v ./test/live/

The check last passed on Claude Code 2.1.284, both arms, with an on-demand
daemon (no installed background service); no claim is made for an installed
service. The restart arm stops every background session on the machine.
