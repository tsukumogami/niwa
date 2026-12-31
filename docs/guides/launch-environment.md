# A worker's launch environment

A program that asks niwa for a session often has tools and plugins of its own
that the worker should use: a directory of helper commands, a plugin that
carries the skills the task needs. `niwa dispatch --environment` hands them
over. The worker gets the program's directories first on its `PATH` and its
plugin directories loaded, and `niwa resume` and `niwa retask` keep both for
as long as the session lives.

```bash
niwa dispatch "Review the open change" --detach --json \
  --environment /run/caller/environment.json
```

A dispatch without `--environment` launches exactly what it launched before
the flag existed, and its launch record doesn't change either.

## The document

`--environment` takes a file, or `-` for standard input, holding one JSON
object. Dispatch reads standard input to its end, so use `-` with
`--detach`: a foreground dispatch would attach the worker to input that's
already used up.

```json
{
  "path": ["/opt/caller/bin"],
  "plugin_dirs": ["/opt/caller/plugins/review"]
}
```

`path` lists directories that go first on the worker's `PATH`, in the order
given, ahead of the `PATH` niwa itself started with. The worker gets that
`PATH` in its process environment and in the `env` object of its settings
document, so Claude Code's own subprocesses see it too. niwa's lookups, the
one that finds `claude` included, still use the `PATH` niwa started with.

`plugin_dirs` lists plugin directories. Each is passed to Claude Code as its
own `--plugin-dir <dir>` pair, after the settings document, in the order
given. Each one has to hold `.claude-plugin/plugin.json` with a `name`, and no
two may give the same name.

Both fields are optional lists of strings, and the document may hold nothing
else. Each key must be spelled exactly as shown, in lower case, and appear at
most once. A document whose two lists are both empty is the same as no flag,
except for an agent that can't carry an environment, which is refused
whatever the document holds (see the refusals below). The
document can be at most 64 KiB. Each entry has to be an absolute path with no
`:` and no control character, and appear once in its list. niwa keeps every
entry exactly as written: a symlink to a directory stays a symlink, and
nothing is copied.

## What the launch record keeps

The launch record dispatch writes under `.niwa-launch/` gets an `environment`
object: `path_dirs` and `plugin_dirs` as the caller wrote them, and
`base_path`, the `PATH` the worker would have had without them. A record from
a dispatch without `--environment` has no such object, unless the workspace
sets `[claude] leave_user_config`: then `plugin_dirs` also hold the declared
plugins (see [Leaving the Claude Code configuration
alone](#leaving-the-claude-code-configuration-alone)).

`niwa resume` starts the worker again with the same `--plugin-dir` pairs and
the same `PATH`. It admits the recorded `PATH`, in the record's environment
and in its settings document alike, only as the recorded directories joined
by `:`, then `:`, then the recorded base `PATH`. Anything else, a directory
added at the end or one that only looks like a recorded one, is refused as a
record that fails a check.

`niwa retask` wakes the worker with no flags, and Claude Code puts back the
options it saved for the session. Retask checks that the saved `--plugin-dir`
values are the recorded plugin directories, in the recorded order, before it
stops or wakes anything, and again after the wake.

Both commands run dispatch's directory and plugin checks again on what the
record names, before anything is restored, launched, stopped or woken. A
directory that was removed, replaced, made writable by everyone or closed to
you since the dispatch refuses the command, and the standard-error line names
the directory; under `--json` the refusal document carries the reason word
but, like the other launch record checks, no recorded value. Put it back as
it was, or dispatch again.

A record written before the `environment` object existed resumes and
retasks as it always did.

## Refusals and their reason words

Every refusal of the caller's `--environment` document comes before niwa
creates anything: no instance, no session record, no launch record, and the
workspace root is left as it was. (The declared-plugin refusals described
below come after the instance exists.) The message starts with `niwa: error: --environment:` and names the field and
the entry or directory at fault. An entry is quoted with its control
characters escaped and cut to its last 80 characters, so a long path still
ends with the directory's own name, and the message never repeats
the document. With `--detach --json`, dispatch prints one `niwa.refusal/v1`
document whose `reason` is `environment-unusable` (see
[program results](program-results.md)).

Dispatch refuses, with `environment-unusable`:

- a document file that can't be read, or that isn't a regular file (a FIFO,
  for instance, is refused rather than waited on);
- an empty document, from a file or from standard input given as `-`;
- a document over 64 KiB;
- anything but one JSON object: invalid JSON, an array or another value, or
  more than one value;
- a field other than `path` and `plugin_dirs`, a field given twice or
  spelled in another case, or a field that isn't a list of strings;
- an entry that is empty, relative, holds `:`, a NUL byte or a character
  from U+0001 to U+001F, U+007F or U+0080 to U+009F, or repeats an earlier entry in its list;
- a directory that doesn't exist (a dangling symlink included), isn't a
  directory, is writable by everyone, or can't be opened and listed;
- a plugin directory with no `.claude-plugin/plugin.json`, with a manifest
  that can't be read, isn't a regular file, is over 64 KiB or isn't a JSON
  object, or with a manifest that gives no `name`;
- two plugin directories whose manifests give the same name;
- a worker whose agent has no way to carry a launch environment. Codex is one:
  `--environment` with `--harness codex` is refused whatever the document
  holds, and a Codex dispatch without it runs as before.

After a dispatch with an environment, resume and retask refuse with:

| Reason | Given by | When |
|---|---|---|
| `environment-unusable` | resume, retask | A recorded PATH or plugin directory no longer passes the checks above, or niwa's own plugin copy differs from the tree this niwa carries (see below). Nothing is restored, launched, stopped or woken, except a retask whose second check, after the stop, refuses: that worker stays stopped. |
| `invalid-record` | resume, retask | A recorded PATH or plugin directory is one dispatch would have refused by its shape (empty, relative, holding `:` or a control character, or repeated in its list), the recorded `PATH` isn't exactly the recorded directories, `:`, and the recorded base `PATH`, or a record with no `environment` object carries a `PATH` the workspace's `[session.dispatch_env]` doesn't pass. |
| `options-drift` | retask | Before the stop, the saved `--plugin-dir` values carry one more directory than the record, one fewer, a different one, or the recorded ones in another order, or a record with no `environment` object has a saved `--plugin-dir`. |
| `woke-with-drift` | retask | The same mismatch, found in the options the wake saved. The worker is stopped again. |

## Leaving the Claude Code configuration alone

A program that supplies its own plugins may not want niwa touching the
person's Claude Code configuration at all. `[claude] leave_user_config` says
so:

```toml
[claude]
leave_user_config = true
```

It takes a TOML boolean and can go in `workspace.toml` or in the workspace
overlay. When both set it, the workspace config wins. It's off by default,
and a workspace that doesn't set it behaves as it always did.

With it on, init, create, apply, reset, destroy, dispatch, session-start
provisioning and `niwa watch` write nothing to the Claude Code user config
file, its `settings.json` or its `plugins/` directory. `niwa init` from a
legacy config repo (a `workspace.toml` at the repository root) installs
niwa's own plugin before it fetches the overlay, so there it reads the
setting from `workspace.toml` alone, and a setting only in the overlay
doesn't stop that install. In practice that means niwa doesn't:

- register a marketplace or rewrite a registered one's entry;
- install the plugins the workspace declares;
- install its own plugin for Claude Code;
- repair dangling plugin-install records on create and apply, or prune an
  instance's records on destroy;
- add or withdraw a trusted-folder entry, and that includes the review
  instance `niwa watch` stages: it isn't trusted, and watch prints a note
  saying why;
- put `enabledPlugins` or `extraKnownMarketplaces` in the settings documents
  it writes into the instance.

Three writes stay outside the setting. `niwa plugins install` exists to
install niwa's plugin, so it still does when you run it. Removing a dispatched
session's instance runs `claude rm` for that session, which deletes its job
under `~/.claude/jobs/`: session state, not configuration. And destroy reads
the setting from the instance's own state. When that state can't be read, it
reads `workspace.toml` instead: with the setting on there, it leaves the
plugin-install records alone and prints a line saying you can remove the ones
pointing into the instance by hand. Only when `workspace.toml` can't be read
either, or sets the setting only through the overlay, does it still prune the
records that point into the directory it removes.

Declared plugins are therefore neither installed nor enabled in Claude Code.
A Claude Code worker gets them as plugin directories instead, along with
niwa's own plugin. Apply finds the copy of each declared plugin that skill
delivery uses: in the instance, or for a `repo:` marketplace in a workspace
with several instances, in the copy niwa keeps at the workspace root (see
below). It puts niwa's own plugin under
`.niwa/plugin/niwa`, and writes the list to `.niwa/launch-plugins.json`:

```json
{
  "schema": "niwa.launch-plugins/v1",
  "plugins": [
    {"name": "demo", "root": "/path/to/instance/tools/mkt/plugins/demo"},
    {"name": "niwa", "root": "/path/to/instance/.niwa/plugin/niwa"}
  ],
  "unresolved": []
}
```

The plugins come in the order the config declares them, with niwa's own last.
A declared plugin apply couldn't find a copy of goes under `unresolved`, and
apply warns about it. The file is written atomically with mode 0600, and an
apply with the setting off removes it, except in an instance `niwa watch`
provisioned: there apply writes the list whatever the setting says, since a
staged document session takes its workflow plugin from it (see "The launch
carries the workflow plugin" in `watch-reviews.md`). Dispatch never targets
such an instance.

Dispatch decides whether to read the list from the setting the instance's
state records, the one the instance was made with, not from whether the file
is there. The one exception is an instance state file dispatch can't read: the
recorded setting is then unknown, so the setting counts as on when
`workspace.toml` had it on as the dispatch started, or when the list is there.
For a Claude Code worker it adds a `--plugin-dir` pair for each listed plugin
after the caller's `plugin_dirs`. When the caller's
`plugin_dirs` already hold a plugin with the same name, niwa's own included,
the caller's copy wins and the listed one is left out. Each listed copy gets
the checks a caller's plugin directory gets: a directory that isn't writable
by everyone, with a manifest naming that plugin. Its path has to be written
clean, with no `.` or `..` element and no doubled or trailing `/`. It also
has to sit under the instance, or in the one copy of a `repo:` marketplace that niwa keeps at the
workspace root for every instance to share. That second place is exact: the
path has to be `.niwa/marketplaces/<repo>/current` under the workspace root
or below it, `<repo>` has to be one of
the instance's repos, and with its links resolved the path has to land inside
that repo's own `checkouts` directory there. Without a readable instance
state, only the instance itself counts. A copy
that reaches the host plugin store under `~/.niwa` through a link, as a shared
marketplace does, still counts as under the instance.

Then every link in the path is resolved. A copy under the instance that is
reached through a link has to land in the workspace's host plugin store,
`~/.niwa/w-<key>/plugins`, the one place apply links a shared marketplace to.
A link from the instance to somewhere else in it is refused, since the worker
runs there and can rewrite a skill or hook it would load, and so is a link
that leads anywhere else outside the store. A copy that is a real directory at
the listed path inside the instance still passes, as it did before links were
resolved: the instance's own clone of a `repo:` marketplace (a single-instance
layout, or a workspace whose managed copy was never fetched) and a marketplace
fetched into the instance as a real directory. A plugin named `niwa` is held to
more: inside the instance it passes only as niwa's own tree, the real
directory apply extracts at `.niwa/plugin/niwa`, so a `niwa` copy anywhere
else in the instance, or that tree replaced by a link, is refused. The checks
after that run on the resolved directory.

niwa's own tree is also compared, file for file, with the tree the running
niwa binary carries. The worker can write its instance, so the tree's place
says nothing about what's in it; and a manifest, hash or second copy kept on
disk would be the worker's to rewrite along with the tree, since a worker with
its permissions bypassed can write the home directory too. What the binary
carries is the one reference the worker can't change. Every file the binary
carries has to be there as a regular file with the same bytes and no execute
bit, every directory a real directory, with no link anywhere in the tree and
nothing the binary doesn't carry. No link is followed while comparing. An
edited skill, a removed file, an added skill, script or hooks file, a link
added or swapped in for a file or directory, a FIFO, a file made executable, or
a file with a second hard link (another path to the same bytes) all refuse
with `environment-unusable`. Only the execute bit is compared, not the whole
mode, since the umask apply runs under decides the rest.

The comparison holds at the moment it runs, and nothing locks the tree after
it. The agent reads the tree when the worker starts, a moment later, and may
read a skill's text only when the skill is used, so a process that can write
the instance can change the tree after the check passed: before the worker
starts, or while it runs. Resume launches a worker that isn't running, and
retask checks again after its stop for that reason; a process the worker left
behind is the case the check can't rule out.

niwa can't close that gap. The worker runs as you, so any place niwa could put
a tree for it to read, in the instance or outside it, is one the worker or a
process it started can write, and a file niwa made read-only the same user can
make writable again. Extracting a fresh tree for each launch doesn't help
either, since a retask wake reuses the path the first launch loaded. Only
isolation from outside, such as a separate user or a sandbox that denies the
worker writes to the tree, keeps a process the worker started from changing
it. What the check does guarantee is that a tree changed before the launch is
refused, so a change has to happen in that short window, or during the
session, to reach the agent.

The message names what differs, the first three paths and a count of the rest, for
example:

```text
plugin "niwa": its copy "/path/to/instance/.niwa/plugin/niwa" differs from niwa's own plugin as this niwa carries it: skills/migrate-config/SKILL.md was changed. Something changed it after apply placed it there, or a different niwa placed it; niwa apply in the instance puts niwa's own copy back
```

Apply leaves a tree that matches alone and extracts the tree again, in place,
when anything in it differs, so `niwa apply` is the way back. The same message
appears after a niwa upgrade for an instance not applied since: the tree is
the old niwa's, and resume and retask refuse until apply puts the new one in
place. A staged `niwa watch` document
session's plugin copy goes through the same check, with its koto stores
counted as writable too and a real directory in the instance refused as well;
that session is launched with the resolved directory.

The list itself is read without following a symlink, and it has to be a
regular file you own with mode 0600. Dispatch refuses with
`environment-unusable` when the list is missing, fails those checks, isn't
valid JSON, is over its size limit or names another schema, when
it holds an `unresolved` plugin the caller's `plugin_dirs` don't supply, a plugin with no name or a name listed
twice, or when a listed copy is gone, sits outside both places above, is
reached through a link that leads into the instance or outside the host plugin
store, fails a check or has a manifest naming another plugin. The message starts with
`niwa: error: declared plugins:` and names the plugin. This check comes after
the instance is created, so the dispatch removes the instance on the way out,
as it does for any launch that fails.

The launch record's `plugin_dirs` hold the merged list: the caller's first,
then the declared plugins, then niwa's own, each declared copy by the path
apply listed, not where it resolves. For the managed copy of a `repo:`
marketplace that's the `current` link, so a worker resumed or retasked after
apply has moved it to a new checkout gets the new one. Such a dispatch writes
the `environment` object even without `--environment`. Resume and retask check
that list as they check a caller's directories, and every recorded directory
under the instance or the workspace root's managed copies gets the declared
copy check above again, on wherever it resolves at that moment. So a declared
copy removed after the dispatch, or one whose link now leads into the instance
or out of the host plugin store, refuses them with `environment-unusable`
before anything is stopped or woken, and so does niwa's own copy once it
differs from the tree this niwa carries. A live worker can still write its
instance until it is stopped, so retask runs the same check again after the
stop settles and before the wake; a change made in between refuses the wake,
and the message says the worker was stopped. niwa's own copy lives in the
instance, so a resume of a destroyed instance is refused the same way.

A Codex worker and a `niwa watch` review session get no declared plugins and
aren't refused over them. A Codex worker does read niwa's own plugin, and a
Codex dispatch checks it; see the next section.

Turning the setting on doesn't undo what niwa wrote before. Trusted-folder
entries and plugin records from earlier runs stay where they are, and the
instance state keeps the trust it recorded. Turn the setting off and apply to
have niwa settle them again. The instance state records the setting at each
create and apply, and destroy goes by that record.

The setting can't be on together with `[claude] trust_instances`, since trust
is a write to the user config. A config where both end up on, counting the
overlay, is refused with the `config-invalid` reason, and the message names
both settings.

So under the setting, trust is yours to give. Claude Code won't start a
background session in a directory it doesn't trust, so dispatch refuses with
the reason `workspace-untrusted` before it creates an instance (see
[instance trust](instance-trust.md#when-dispatch-refuses-an-untrusted-workspace)).
When the user config is missing or can't be read, dispatch goes on, and if
Claude Code refuses the launch, niwa removes the instance it created. Trust the
workspace root once, by starting `claude` there and accepting the trust prompt.
Outside a git repository Claude Code doesn't ask again beneath a directory
you've trusted (see [instance trust](instance-trust.md)), and an instance root
isn't a git repository, so that one answer covers every instance niwa creates
under the root. niwa's warning that a directory is untrusted in Claude Code is
the sign you haven't done it yet. It's printed at init, create and apply, and at
a dispatch that goes on although nothing from the root up is trusted.

The workspace root's own settings document follows `workspace.toml` alone, as
its other settings do. Set only in the overlay, the setting covers every
instance but not the document at the workspace root.

## niwa's own plugin and a Codex worker

Apply delivers niwa's own plugin to Codex in every instance, whatever
`leave_user_config` says. It extracts the tree at `.niwa/plugin/niwa`, the same
tree a Claude Code worker gets above, and places a link to it at
`.codex/skills/niwa` at the instance root, which is where a Codex worker
started there reads its skills. Where it can't make the link (a filesystem
that refuses it), it copies the tree there instead and adds one file,
`.niwa-delivered-tree`, the sentinel by which apply knows the copy is its own.
Either way a Codex worker reads a tree a worker can write.

A Codex dispatch checks that delivery just before it starts `codex`, after
every other step dispatch takes, so as little time as possible passes between
the check and the launch:

- A link at `.codex/skills/niwa` has to lead to niwa's own tree in the
  instance. A link that leads anywhere else is refused, even when what it
  leads to holds the right files, since nothing vouches for that tree when
  Codex reads it. The tree it leads to gets the comparison above with the tree
  the running niwa carries, file for file.
- A real directory at `.codex/skills/niwa` has to be apply's copy: reached
  through no link inside the instance and carrying the sentinel apply writes.
  It gets the same comparison with the tree the running niwa carries, the
  sentinel being the one file allowed beside it, holding exactly what apply
  writes there. The copy is never compared with the extracted tree, which a
  worker could change along with it.
- Anything else there is refused.

A refusal has the reason `environment-unusable`, starts with
`niwa: error: niwa's own plugin:`, names what differs, and names what fixes it.
`niwa apply` in the instance replaces its own link or copy, so that is the
advice for a tree that differs. A directory without apply's sentinel, or
anything else apply didn't put there, is left alone by apply, so the advice is
to remove it first and then run `niwa apply`. For example:

```text
niwa: error: niwa's own plugin: plugin "niwa": its copy "/path/to/instance/.niwa/plugin/niwa" differs from niwa's own plugin as this niwa carries it: skills/migrate-config/SKILL.md was changed. Something changed it after apply placed it there, or a different niwa placed it; niwa apply in the instance puts niwa's own copy back
```

The dispatch removes the instance it created, and `codex` isn't started. An
instance with nothing at `.codex/skills/niwa` passes, since Codex then reads no
copy of niwa's plugin from it. A Claude Code dispatch doesn't read this
delivery and isn't refused over it.

The check is dispatch's alone. niwa doesn't resume or retask a Codex worker,
so what comes after a dispatch, `codex resume` with the id dispatch prints or a
`codex` you start in the instance yourself, is started by you, and nothing
checks the tree before it reads it. If you aren't sure what the tree holds, run
`niwa apply` in the instance first: apply puts niwa's copy back when it
differs. The limits above hold here too: the check covers the tree as it is
when it runs, not what a process the worker left behind does to it after.

## Trust the directories as code

Everything on the worker's `PATH` runs when the worker runs a command by
name, and a plugin can bring hooks, commands and MCP servers that run with
the worker's permissions. Passing a directory in `--environment` is the same
as running the code in it.

niwa's checks only catch the plain mistakes: a directory that's missing,
that anyone on the machine can write to, or whose plugin has no name. They
don't look at who owns a directory or what's in it, and niwa records paths,
not contents. Whatever the directories hold when the worker runs, or when
it's resumed or retasked later, is what the worker gets.

So the program that builds the document should name only directories it
would trust the way it trusts code it runs itself: ones it owns, that nobody
else can write to, holding what it put there. Don't name a directory that
another user, a download or a repository checkout can change.

## Upgrade notes

From the release that compares niwa's own plugin with the copy the binary
carries, upgrading niwa makes every resume and retask refuse in an instance
that hasn't been applied since the upgrade. The instance's copy of the plugin
is still the old niwa's, so it differs from what the new binary carries, and
the launch is refused with `environment-unusable` before any worker starts.
`niwa resume` and `niwa retask` print a message like this one, naming the
files that differ:

```text
plugin "niwa": its copy "/path/to/instance/.niwa/plugin/niwa" differs from niwa's own plugin as this niwa carries it: skills/migrate-config/SKILL.md was changed. Something changed it after apply placed it there, or a different niwa placed it; niwa apply in the instance puts niwa's own copy back
```

Run `niwa apply` in each instance you resume or retask in. Apply puts the new
niwa's copy in place, at the same path, and the next resume or retask goes
ahead. A retask refused this way has already stopped the worker only when the
message says it was stopped; resume launches nothing. A new dispatch isn't
affected, since it applies its new instance first.
