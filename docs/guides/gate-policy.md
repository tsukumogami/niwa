# Gate policy: `niwa gate` and the `[gate]` table

`niwa gate` decides whether a Claude Code session may run a command or a tool
call. It reads the command the way bash and zsh would, finds the operations
it would run (a merge, an issue close, a release, a tag push), and decides
each one from the workspace's `[gate]` table and, where an operation needs
an authority, from the grant the session's dispatch holds. A PreToolUse hook
calls `niwa gate hook` and acts on the verdict; a script or a person can ask
the same question with `niwa gate explain`. `niwa gate record` shows what the
hook decided for a session.

niwa doesn't install the hook. A workspace's own hook script (dot-niwa's
`gate-online.sh`, for example) pipes the payload to `niwa gate hook` and turns
the answer into what Claude Code expects. This guide covers niwa's side: the
policy, the two commands and their documents, how a verdict is reached, what
happens when niwa can't reach one, and the log it keeps.

Design: `docs/designs/DESIGN-gates-honour-grant.md`. The grant itself, its
levels, ceilings and `niwa authority check`, is in
[authority-grants.md](authority-grants.md).

## The `[gate]` table

The policy lives in `.niwa/workspace.toml` under `[gate]`. A workspace that
declares no `[gate]` table gets niwa's built-in floor. `niwa apply` doesn't
warn about the missing table, since most workspaces have no gate at all.

```toml
[gate.operations]          # an authority name, or "deny" | "ask" | "allow"
pr-merge         = "merge-pr"
pr-close         = "close-issue"
issue-close      = "close-issue"
release-create   = "cut-release"
release-workflow = "cut-release"
tag-push         = "cut-release"
force-push       = "ask"
repo-delete      = "deny"
forge-settings   = "deny"
gate-write       = "deny"
secret-read      = "deny"

[gate.commands]            # argv prefixes, matched on resolved commands
deny = ["curl", "wget", "nc", "ncat", "netcat", "gh repo delete", "niwa reap"]
ask  = ["gh auth switch", "unset GH_TOKEN"]

[gate.scripts]             # script file names, by the authority a run needs
merge-pr = ["merge-exec.sh", "land-merge.sh", "coord-merge.sh"]

[gate.release]
workflows = ["prepare-release.yml", "prepare-release.yaml",
             "release-prepare.yml", "release-prepare.yaml", "Prepare Release"]

[gate.branches]
protected = []             # e.g. ["main"]; a push naming one is protected-push

[gate.tools]               # by operation; mcp__<server>__<tool>, matched on <tool>
forge_servers    = ["github"]
pr-merge         = ["merge_pull_request"]
pr-close         = ["update_pull_request:state=closed"]
issue-close      = ["close_issue", "update_issue:state=closed", "issue_write:state=closed"]
release-workflow = ["run_workflow:@release"]
read             = ["get_*", "list_*", "search_*"]
```

That's the floor, written out. A workspace that declares the table gets
these values for every key it leaves out.

Two command rules are built in and apply whatever the table says:
`niwa release add` and `niwa release withdraw` are denied to every gated
session, bound or not, matched the way a `[gate.commands] deny` entry is. A
session must not release its own work past the removal checks or drop a
release; `niwa release list` and `niwa release log` only read and run. The
release store and the removal records under `~/.niwa/w-<key>/` are covered by
the `~/.niwa/` protection below.

| Key | What it holds |
|---|---|
| `[gate.operations]` | Each catalog operation mapped to an authority (`merge-pr`, `close-issue`, `cut-release`) or a fixed `deny`, `ask` or `allow` |
| `[gate.commands] deny`, `ask` | Command rules: literal word sequences matched against the start of a command's argv |
| `[gate.commands.authority]` | Command rules a grant decides, each mapped to an authority (none by default; see [Letting a grant decide a command](#letting-a-grant-decide-a-command)) |
| `[gate.scripts]` | Script entry points by the authority a run of one needs |
| `[gate.release] workflows` | The workflows, by file name or display name, that count as release workflows |
| `[gate.branches] protected` | Branches a push to which is `protected-push` |
| `[gate.tools]` | Tool-server entries by operation, plus `forge_servers` and `read` |
| `[gate] sourced_keeps_dir` | Files that only set the environment, so sourcing one keeps the directory a relative write is checked in (base config only) |

How the entries match:

- A command rule's words match whole, with case folded (only `gh` and `git`
  subcommand words compare exactly), against the command after wrappers such
  as `env`, `nice` or `timeout` are stripped. The `NAME=value` settings
  `env` and `sudo` take among their options are read as settings, so the
  command after them is the one matched, and a name such as `HOME`, `PATH`
  or `GH_REPO` counts the same behind either; after `sudo --` such a word is
  the command's name, as sudo reads it. After `sudo`, such a word that
  starts with `/` is also read as the command, since sudo may run a path
  holding `=` (`sudo /opt/a=b/tool`). A setting given through `systemd-run
  -E` (alone, attached, or at the end of a cluster such as `-qE`) or
  `--setenv`, or `run0 --setenv`, counts as one after `env` does, and a
  setting whose name isn't literal could be any name, as after `env`. With
  `sudo -s` or `-i`, sudo joins the command's words for the shell's `-c`,
  escaping everything but letters, digits, `_`, `-` and `$`; when the words
  hold a `$`, a newline or an empty word, the joined text is also read as
  that shell reads it. So `sudo -s '' gh pr merge 1` counts as the merge,
  and `sudo -s '$SHELL' -c 'gh pr merge 1'` counts as a line that could run
  anything, since `$SHELL` is known only at run time. A `$` in a plain
  argument still gets nothing (`sudo -s echo '$HOME'`), but one that lands
  in the command's name or in code another program runs is refused even
  when the line is harmless: `sudo -s 'ls $HOME'`, `sudo -i 'echo $HOME'`,
  `sudo -s bash -c 'echo $HOME'`, `sudo -s awk '{print $1}' f`. Dropping
  `-s` or `-i` reads the words as words again.
  With `run0 -i` or `--via-shell`, run0 joins the words with plain spaces
  and escapes nothing, so the joined text is always read as the shell reads
  it too: `run0 -i echo x ';' gh pr merge 1` counts as the merge.
  sudo's `-h` takes a host only attached (`-h<host>`); alone it never takes
  the next word. A last word ending in `.`
  matches any word with that prefix, so `git config alias.` matches
  `git config alias.m ...`. A rule that matches only through a word the
  shell may expand to file names is treated as unresolved.
- A `[gate.scripts]` entry matches the file name (the last path component)
  of a command word, of the script a shell, `source` or `.` is given, or of
  a script file sed reads (`-f`, `--file`), with case folded.
- A `[gate.tools]` entry is `<tool>` or `<tool>:<field>=<value>`. The tool
  part is a glob (Go's `path.Match`) matched against the part of
  `mcp__<server>__<tool>` after the server, on every server, since server
  names are whatever the configurer chose. The condition holds when a
  `tool_input` field of that name, at any depth, equals the value without
  regard to case. `@release` as the value means a listed release workflow,
  and `run_workflow:@release` is short for its `workflow_id` field. A `read`
  entry with a condition is stricter, since it lets the call through: every
  field of that name, at any depth and with case folded, must equal the
  value, so a second copy carrying the value can't stand in for the one the
  server acts on.
- A tool on a `forge_servers` server that matches no gated entry and no
  `read` entry is unresolved.

### Letting a grant decide a command

An ask from a command rule has no authority behind it, so for a dispatched
session in a mode that doesn't prompt (every detached worker) it's always a
deny, and no grant can lift it. `[gate.commands.authority]` is the opt-out:
it maps a command rule to an authority, and a command that rule matches is
then decided by the session's grant, the way an operation mapped to that
authority is (the table in [The verdicts](#the-verdicts), by the authority's
column).

```toml
[gate.commands.authority]
"niwa apply"         = "cut-release"
"claude plugin list" = "cut-release"
```

With this, a release session holding `cut-release` runs
`niwa apply --cascade --no-pull` and `claude plugin list --json` under
`bypassPermissions`. Everything else stays as it was:

- A command an authority rule matches is taken out of each `ask` rule whose
  words are the same as the authority rule's or a leading part of them, so
  `"claude"` in `ask` no longer holds `claude plugin list`, but still holds
  `claude -p ...` and `claude plugin install ...`. An `ask` rule that's
  longer or different still applies, and every `deny` rule, the built-in
  ones included, still applies.
- Only a match through literal words takes a command out of an `ask` rule.
  `claude "$X"` matches every `claude` rule, so it's still held by the
  `claude` ask. A match only through a glob word is unresolved, as for any
  rule, except that a bound session holding the rule's authority gets the
  grant's decision for it, since its grant covers the command whether or not
  it matches. It still doesn't take the command out of an `ask` rule.
- A session without the authority, a record-unusable one, and one whose
  point is settled by a person or the dispatcher get that column's cell, and
  the ask rule still turns an ask there to deny.
- A session niwa didn't dispatch is asked, as the `ask` rule would.
- The values are authority names only, never `allow`, `ask` or `deny`: the
  decision stays tied to a grant. With no table, nothing changes.

### Letting a role run an exact command

A role can carry exact command lines beside its authorities. A dispatched
session holding the role runs each of those lines without being asked, even
where an `ask` rule covers it:

```toml
[authority.roles.upkeep]
authorities = []
commands    = ["claude plugin list"]

[gate.commands]
ask = ["claude"]
```

A session dispatched with `niwa dispatch --role upkeep` runs
`claude plugin list` with no prompt, and `niwa gate explain` reports it as
`none` with rule `role:upkeep` and a reason naming the entry. Everything else
under `claude` is still asked:

| Command | Verdict | Why |
|---|---|---|
| `claude plugin list` | `none`, rule `role:upkeep` | the entry, word for word |
| `claude plugin list --json` | `ask` | an extra word |
| `claude Plugin list` | `ask` | words compare byte for byte, case included |
| `/usr/bin/claude plugin list` | `ask` | the command word must be bare, with no path |
| `X=1 claude plugin list` | `ask` | an environment assignment on the command |
| `env claude plugin list`, `sh -c 'claude plugin list'` | `ask` | a wrapper or shell text decides what runs |
| `claude plugin $X`, `claude plugin l*` | `ask` | a word known only at run time |
| `cd /tmp && claude plugin list`, `true; claude plugin list` | `ask` | something runs before the command |
| `claude plugin list` with a carriage return anywhere on the line | `ask` | a CR can hide what the line shows |
| `=claude plugin list` | `ask` | zsh expands `=cmd` to a path |

A role entry matches only the whole command line it names, and only when it
is the line's first command with nothing run before it: the leftmost command
of the first statement, reached through `&&`, `||` and the first pipeline
stage only. A command inside a loop, a function, a subshell, a `{ }` group,
an `if` or `time`, a later pipeline stage, a command after `;`, `&`, `&&` or
`||`, and a command whose statement carries a redirect that expands (such as
`> $(...)`) are asked. Whatever runs earlier on a line can change what a bare
name runs, in more ways than any list could name, so nothing earlier is
trusted. It never matches through a word the shell expands, a word `xargs`
adds, an assignment prefix or a wrapper either. `claude plugin list` and
`claude plugin list; echo done` lift the first command; `true; claude plugin
list` doesn't. The rule is about what runs before the command on the line:
it doesn't see what an earlier command in the session did to `PATH`, the
working directory or variables such as `NODE_OPTIONS`, `BASH_ENV` and `ENV`
that change what a program loads, so don't name a command whose behavior one
of those can change. In a compound line each command is decided on
its own and the most restrictive verdict wins, so
`claude plugin list && curl x` is still asked (or denied) for `curl`.

A role entry answers only an `ask` rule. A `deny` rule, the built-in deny
rules, a `[gate.commands.authority]` rule, an operation such as
`gh run rerun` or a push, and the unresolved rule decide exactly as they
would for a session with no role.
A session that doesn't hold the role, a session whose record can't be used,
and a session niwa didn't dispatch get no lift, except the one session bound
at an instance root (see below). The role's commands are read
from the current config on every call, so removing an entry takes it away
from a running session at once. Once `niwa authority change` withholds any
authority from a session, the session keeps its roles but none of their
commands: the change command can't take a role away, so withholding is how a
person narrows a running session, and the narrowing covers role commands
too.

Name only commands that read state. A lifted command still runs whatever it
runs: an entry that starts configured processes or loads code from the
working tree lets the session do that unasked. The entry's command word is a
bare name, and the gate matches the name, not a program: a lifted line runs
whatever program the session's `PATH` and working directory resolve that name
to when the line runs, the working directory counting through any relative
`PATH` entry such as `.`. A session that puts a program of that name earlier
on its `PATH`, or works in a directory a relative entry finds one in, runs
that program unasked.

niwa 0.61.0 is the first version that reads a role's `commands`. niwa 0.60.0
and older refuse a workspace config that holds the key, with
`invalid [authority.roles.<name>] key "commands"`, which refuses dispatch
rather than widening anything. niwa 0.62.0 adds the rule that a dispatcher
hands out only roles it holds, and the machine config's `[[instance_roles]]`
(see below). On 0.61.0 a session holding no role can still dispatch a worker
with any declared role, and so with its commands, so update every host to
0.62.0 before you add one. `niwa authority check` lists the roles a session
holds and the commands each gives it (see [Roles, the machine and the root
session](authority-grants.md#roles-the-machine-and-the-root-session)). A
niwa 0.61.0 `check` has none of those members; a later release adds them.

#### Entries refused at load

niwa checks every role entry once, when it loads the policy, and drops the
ones that are unsafe or would do nothing. A dropped entry never reaches a
session, and the rest of the policy still loads: a bad entry never makes a
gated command fail. Each drop is a diagnostic with a severity and a reason.
`niwa apply`, `niwa authority policy` and `niwa gate explain` print the
diagnostics on stderr, and `niwa authority policy` also lists them in its
output (`role_diagnostics` in `--json`):

```
warning: base role upkeep entry "gh pr view 1" dropped (error: authority-covered, rule "gh pr view")
```

| Reason | Severity | The entry |
|---|---|---|
| `shell-syntax` | error | holds a word outside `[A-Za-z0-9._,:=@/+-]+`, or a word starting with `~` or `#` (`echo $X`, `ls *`, `gh "pr" checks`, `cat ~/x`) |
| `apply-pipeline` | error | starts with `niwa`, in any case, and names a command that reaches the apply pipeline (`apply`, `create`, `init`, `reset`, `dispatch`, `watch`, `from-hook`, `resume`, `make`, `retry`), as any later word |
| `deny-covered` | error | is covered by a `deny` rule or a built-in deny rule (`niwa release add`) |
| `authority-covered` | error | is covered by a `[gate.commands.authority]` rule; the diagnostic names the rule |
| `not-liftable` | warning | is in an overlay role and isn't word for word a base `role_liftable` entry |
| `uncovered` | warning | is covered by no `ask` rule, so it would change nothing |
| `base-role-redefined` | warning | (a whole role) is an overlay role with a base role's name; the overlay's copy is ignored and the base role stands |
| `role-liftable-in-overlay` | warning | (a whole list) is a `role_liftable` list in an overlay, which is ignored |
| `wrong-type` | warning | (a whole role) is an overlay role with a value of the wrong type, such as `commands = 5`, or the overlay's `[authority.roles]` isn't a table; the role is ignored, the diagnostic says what was wrong, and the base roles and the overlay's other roles still load |

A command that reaches the apply pipeline fetches config someone else
controls and runs repo setup scripts, so no role may run it unasked. That
covers `niwa dispatch`, `niwa watch`, `niwa resume`, `niwa instance
from-hook`, `niwa workspace make` and `niwa workspace retry` as well as the
four apply commands, since each can provision an instance. The check reads an
annotation on niwa's own commands. A test type-checks the cli package, walks
what each command's run calls, and fails when a command that can reach the
pipeline's entry points lacks the annotation, so a new command can't slip
past it. The walk follows functions kept in struct fields, a run assigned
after the command is declared, and workspace functions that call the entry
points themselves. A second test type-checks every other package and fails
when one uses an entry point, under any import name, and a third fails when
the built-in list above names a command that doesn't carry the annotation.
The check matches the command's name as any word after `niwa`, so it
also drops an entry that only mentions one of those words; that errs on the
side of asking.

A base role of the wrong type still fails the whole policy, as any invalid
base value does; only an overlay role is dropped with a warning, so a broken
overlay can't take the workspace's own roles down.

#### Overlay roles and `role_liftable`

An overlay may add roles of its own under `[authority.roles]`, with
authorities and commands. It can't change a base role: an overlay role with a
base role's name is ignored whole. An overlay role's command entries lift
only when the base config allows them, word for word, in its
`role_liftable` list:

```toml
# workspace.toml
[gate.commands]
ask           = ["claude"]
role_liftable = ["claude mcp list", "claude doctor"]

# the overlay
[authority.roles.fleet]
authorities = []
commands    = ["claude mcp list", "claude MCP list"]
```

`fleet` lifts `claude mcp list`. `claude MCP list` is dropped as
`not-liftable`, since case counts. Only the base config may set
`role_liftable`; an overlay's list is ignored with a warning, so an overlay
can't allow its own entries. Each `role_liftable` entry gets the error checks
above, and an entry that fails one is dropped from the list. Base roles
aren't limited by the list: a base role entry an `ask` rule covers lifts
whether or not `role_liftable` names it.

Role names compare exactly: `niwa dispatch --role Upkeep` is refused when the
config declares `upkeep`. A personal config (`~/.config/niwa/config.toml`)
can't add roles or rules: an `authority`, `gate` or `instance_roles` key under
its `[global]` or `[workspaces.<name>]` is ignored with a warning naming the
key.

#### Roles for the session bound at an instance root

A session niwa didn't dispatch, such as a chat a person opened at an
instance root, holds no role. The machine config can give one such session,
and only one per instance root, the commands of roles the workspace declares.
Two things have to agree: an `[[instance_roles]]` entry in
`config.toml`, edited by hand, and a binding a person makes at a terminal.

```toml
# ~/.config/niwa/config.toml (or $XDG_CONFIG_HOME/niwa/config.toml)
[[instance_roles]]
instance         = "/home/me/ws/inst-1"
instance_created = 2026-03-04T05:06:07Z
host             = "0F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0"
roles            = ["upkeep"]
```

`instance` is the instance root. `instance_created` is the `created` time in
that root's `.niwa/instance.json`, so an instance made later at the same path
doesn't inherit the entry. `host` is this host's identity: `gethostuuid` on
macOS, `/etc/machine-id` on Linux. Elsewhere niwa reads no identity, and no
entry ever matches. To fill in `host` and `instance_created`, run `niwa
authority check --json` from a session niwa didn't dispatch at the instance
root: its `machine` member prints `identity` and `instance_created` as the
entry needs them. An answer in a dispatched instance has no `machine`.
`roles` names roles the workspace declares; a role no layer declares is
skipped with an `unknown-role` warning, and the entry's other roles stand.
Anything else wrong with the table, in any entry (a missing key,
an unknown key, a relative path, a value of the wrong type), drops the whole
table with one `instance-roles-invalid` warning, and the rest of the policy
loads as before. `niwa config set instance-roles` and `niwa config unset
instance-roles` only refuse: the table is hand-edited, and every other
`niwa config` setter keeps its entries when it rewrites the file.

Then, from the instance root, at a terminal:

```
niwa authority bind-root --session 3c9e8f1a-2b4d-4e6f-8a1b-2c3d4e5f6a7b
```

It prints the id and binds it only when you type the same id back. It needs a
terminal on standard input and output, `--session` is required (niwa never
picks the session itself), and it refuses anywhere but an instance root. The
binding is `.niwa/root-session.json`, schema `niwa.root-session/v1`, with the
session id, `bound_at` and the host identity. `niwa authority bind-root
--clear` removes it.

The bound session gets its roles' commands, lifted past `ask` rules as a
dispatched session's are, with rule `role:upkeep` and a reason naming the
machine setting. It gets the commands only, never the roles' authorities. It
gets them when every one of these holds: the hook payload's session id is the
bound id, the session carries no dispatch marker (no `NIWA_DISPATCH_MODE` and
no launch record in the instance), `CLAUDE_PROJECT_DIR` resolves to the
instance root (an unset one never falls back to the working directory), an
entry names that root, its `instance_created` and `host` match, and the
binding's host is this host. niwa reads the binding, `instance.json` and the
host identity only once the marker, project directory and entry checks pass,
so a dispatched session, or one at a root no entry names, reads none of them.
The binding is read only when `.niwa` is a real directory and the file is a
regular file, not a symlink, owned by you and at most 4 KiB.

The gate denies `niwa authority bind-root` to every session, whatever it
holds, with rule `builtin:bind-root`. It looks twice. The parsed check finds
niwa (by file name, in any case) followed by `bind-root`, or by a word that is
or could be `authority` and then one that could be `bind-root`, so
`niwa --instance x authority bind-root`, `env -i X=1 niwa ...`,
`sh -c '...'`, `xargs niwa bind-root` and `niwa $X authority bind-root` are
all denied. That search stops once a literal word fixes the subcommand path
somewhere else, since cobra picks the subcommand at the first word that isn't
a flag. A known top-level subcommand other than `authority` as niwa's first
word, or a known `authority` subcommand other than `bind-root` right after a
literal `authority`, means the line can't be `bind-root`, so
`niwa authority check --session "$SID"`, `niwa gate explain -C $I` and
`niwa sessions $X` aren't denied by it. The known words are read from niwa's
own command tree, names and aliases both. A known word after a word that could
be a flag fixes nothing, since it could be that flag's value:
`niwa --instance gate authority $Y` is still denied. The bare word `niwa`
behind a wrapper that runs its words as one program's arguments (`timeout`,
`env`, `nice`, `nohup`, `stdbuf`, `ionice`, `time`, `command`, `exec`,
`xargs`) is read the same way from there, when no `authority` comes before it
and nothing after it holds shell syntax or another `niwa`, so
`timeout 30 niwa authority check --session "$SID"` isn't denied by it. Behind
any other wrapper, or written as a path, it isn't. A command GNU `parallel`
runs gets no such reading: parallel's configuration files can make any of its
words a replace string, so every word could be anything, and
`parallel niwa authority check $Y ::: a` is denied. A `parallel` line naming
`authority` whose options can't be read is denied too, and the reason for
either says to run niwa directly or through `xargs`, not `parallel`.
parallel's options can't be read when the line sets a variable parallel
reads its options, config or shell from (`PARALLEL` or any `PARALLEL_`
name, exported or not, and `SHELL`, `XDG_CONFIG_HOME`, `XDG_CONFIG_DIRS`
and `HOME` for parallel), names a `-J` profile, gives an option parallel
doesn't have or a word starting with `+`, attaches anything but a number to
`-l` or `-H` (`-l1I`), or changes the words that start its inputs
(`--arg-sep`, `--arg-file-sep`). An option that runs code or re-runs
parallel makes the line unresolved with a hint saying so: a `{= =}`
string, `--filter`, `--limit`, `--ssh`, an `-S` or `--sshlogin` value
holding a space, `--sshloginfile`, the compress and decompress programs,
and `--shebang`. A word of the command the gate can't read (`parallel echo
$X ::: a`) may hold a `{= =}` string, so it's unresolved too, with a hint to
write it out. `--rpl` and `--parens`, which define replace strings, are
unresolved with a hint to use the built-in ones or `--plus`. The file a
`--joblog` names (with or without its leading `+`), the `--results` path
and the `--tmpdir` directory are files parallel writes, so a protected one
is `gate-write`; one the gate can't read is unresolved, and so is one
holding a replace string (`--results out/{}`), with a hint to name a plain
path. An unresolved `parallel` line still has its command read wherever the
command can be found, so a gated operation in it gets its own verdict too.

Without `-q` parallel joins its command's words with spaces and runs the
result in a shell, quoting each input itself, so the gate reads them the
same way, as shell text with each unquoted replace string standing for one
quoted input: `parallel echo 'x;gh pr merge 1' ::: a` is read as running
`gh pr merge`, and a word it can't read there makes the line unresolved. The
replace strings are parallel's own (`{}`, `{.}`, `{/}`, `{//}`, `{/.}`, the
same with an input's number, `{#}` and `{%}`), the ones `-I` and the other
replace-string options name, the ones `--plus` adds, and, with `--header`,
the columns' names. With `--header :` and only literal `:::` inputs those
are the names the line gives; otherwise any name in braces may be one. That
includes a line with `-a`, with `-C`, `--colsep` or `--csv`, which split a
header into several names, and with `-d`, `--delimiter` or a `--trim` other
than `n`, which may change them in a way parallel's manual doesn't settle.
Without `--header` the options that split inputs into columns add numbers,
not names. Any of these strings can carry a printf format, and one
an option sets can have an input's number too when it starts with `{`
(`-I '{x}'` gives `{1x}` and `{x:%s}`). A format that is one directive is
read as the string it formats, cut where a precision cuts it (`{:%.5s}`),
and a job's number is worked out (`{#:%04d}` is 0001). Two kinds make the
line unresolved: a format holding any other text (`{:x%s}`), and a `--plus`
string with an input's number when `--plus` isn't given (`{2..}`), which
parallel's manual doesn't settle. Braces that are none of these are the
command's own: `awk '{print}'`, the shell's ranges and lists (`{1..10}`,
`{2,3}`), and, after a `$`, a name the line doesn't give a column
(`"${OUT}/"`, `${1:-x}`). Under `-q`, where an input isn't quoted, a name
after a `$` may be a column too when the gate can't read the names, so the
command is read both ways: as a column, and as written. Where
braces are unresolved only because of those unread names
(`parallel --header : "awk '{print}' {a}" :::: list`), the hint also says
to leave `--header` out or give the names on the line. The gate parses
the text to see where each replace string stands. One anywhere but in an
unquoted word is unresolved: inside quotes (`parallel "echo '{}'" ::: a`,
`parallel echo "'" {} "'" ::: a`), after a backslash, in backquotes, a
here-document, a comment, or a `${...}` or arithmetic expansion. There the
input's own quoting meets the command's and the input can end it, so drop
the quotes around `{}`. `{#}` and `{%}` are numbers and can stand anywhere.
Text the shell can't parse is unresolved.

With or without `-q`, the command is also read with the literal `:::` inputs
in the replace strings' places (or at the end), so `parallel -q cp x {1} :::
<path>` writes `<path>` as `cp x <path>` does, and `cp x <dir>/{}` writes the
file the input names there. A replace string whose value the gate doesn't
work out (a column's name, most of `--plus`'s, a numbered or formatted one
an option set) is read with each input as given; a `{%jq:...%}` string, or,
where the gate can't read the names, one that isn't a plain word (`{a b}`),
makes the line unresolved. A brace list with a replace string in it still
has its other words read (`rm <dir>/{a,{}}` removes `<dir>/a`). `{#}` and `{%}` are read as the first job's
number and slot, 1. A number past the last source is filled with nothing. With `-n2`, `-N2` and the other options that give a job several
inputs, each input is also read alone, so `parallel -n2 cp ::: <protected>
out`, a copy from a protected file, is refused as a write to it: write the
copies out, or name the target directory with `cp -t`. The gate reads up to
512 literal inputs, and up to 512 combinations when a line has several
sources; a line with more is unresolved, with a hint to split it.

An option that splits an input (`-C`, `--colsep`, `--csv`, `-d`,
`--delimiter`) or trims it (`--trim`, and the first three unless `--trim n`
is given) has each piece, and the trimmed input, read as an input of its
own, so `parallel -C , rm {2} ::: 'a,<path>'` writes `<path>`. Pieces count
towards the 512. A path put together from two pieces isn't read.

A glob after `:::` is written when the command writes its input, so
`parallel rm ::: <dir>/*` is read as `rm <dir>/*` is. So are the paths a
`find` on the left of the pipe searches, and there the command is read as the
shell text it is: `find <dir> | parallel 'test -f {} && { rm {}; }'` writes
`<dir>`, as `find <dir> | xargs rm` does. In both, a target counts as the
input when it's the input's path or keeps its directory (`{}`, `{}.bak`,
`{.}`, `{//}/x`).

`{/}` or `{/.}` after a directory, with or without more path after it, is a
name in that directory, and what it may touch depends on the directory and on
the name. For the paths a `find` gives, whose names the gate doesn't know, it
counts as the input unless the directory is harmless: spelled out (no glob and
no variable the gate can't read), in a place the gate knows, and not a
protected path or a directory that holds one, with links followed. So `./{/}`
and `../{/}` count as the input at an instance root, and so does a directory
that is a link to a protected one.

In a harmless directory the name has to be harmless too, since a `.git`, a
`.claude` or a `.mcp.json` is protected in any directory. `find`'s filters
aren't read, so `find . -name '*.md' | parallel cp x out/{/}` counts as the
input, as `find . | parallel touch out/{/}` does. The name is harmless in two
cases. One is a suffix: the plain text right after `{/}` or `{/.}` in its
part of the path, when it is printable ASCII and none of those names ends in
it, case ignored. So `out/{/}.bak`, `> out/{/}.txt`, `{/.}.html` and
`logs/{/}.log` get no verdict, while `out/{/}.json` and `out/{/.}.json` count
as the input, since a name can end up as `.mcp.json`. The other is a copy of
the input itself under its own name, which writes what `cp <file> out/`
writes and gets no verdict, as that does. It counts only in this form, as
written: `cp` or `gcp` by any path or after `command`, with only
recursion, preserving, dereferencing, overwrite and verbosity options (`-r`,
`-a`, `-p`, `-L`, `-f`, `-n`, `-v` and their long forms), `{}` as its one
source, and a destination of plain text ending in `/{/}`, with no other
replace string in it. One quoted word in that form counts too. The line's
options must leave each input whole: no `-d`, `-C`, `--colsep`, `--csv`,
`--trim`, `-N`, `-X`, `-s` or other spread of inputs (`-s` and `--max-chars`
imply `-X`), no option that sets its own replace string, no `--header`, no
option that moves the jobs, no `PARALLEL` variable, and one input source.
Nothing on the line may define or export a function named `cp` or `gcp`
(`cp() { ...; }`, `export -f cp`, `declare -fx cp`), since `cp` then may be
the function. So `cp {} out/{/}`, `cp -a {} out/{/}` and
`'cp -r {} out/{/}'` get no verdict, while `cp {.} out/{/}`, `cp --parents
{} out/{/}`, `cp -S .x {} out/{/}`, `nice cp {} out/{/}`, `mkdir -p out && cp
{} out/{/}` and `cp {} out/{/}/copy` count as the input. The refusal says to
add a suffix or to make `cp {} <dir>/{/}` the whole command.

The gate knows the place of an absolute directory, and of a relative one only
while nothing but plain `cd <dir>`s have moved the line. After `cd -P`, `pushd`,
`popd` or `cd -`, with an option of parallel's that may move the jobs (`--wd`
and its other names, `-S`, `--profile`), or behind a program that may run its
command in another directory (`env`, `sudo`, `unshare`, `systemd-run`, `run0`,
`git`, and any program the gate doesn't know), the name counts as the input. Write the
directory as an absolute path there, with a suffix after the name, since a
copy under the input's own name counts only where parallel runs `cp` itself.
It counts as the input too when the path after the name goes back up
(`out/{/}/../x`).

The names a glob gives are known, so each is read in the directory as it is,
a relative one from where the line's `cd`s lead, a harmless directory
included: `parallel touch out/{/} ::: .*` writes each name `.*` matches in
`out/`. The gate matches a leading dot there, so `*` may give `.claude`. A
copy under the input's own name, in the form above, is read as for a `find`,
so `parallel cp {} out/{/} ::: *` gets no verdict, while `parallel 'mkdir -p
out && cp {} out/{/}' ::: *` is refused: run `mkdir -p out &&` before
`parallel` instead.

After a `cd` into the input (`cd {} && make > ../logs/{/}.log`, or `cd {//}`),
the directory is worked out from the one that holds the input and judged the
same way. Where it can't be worked out, the name isn't refused on that
account. For a `find`, a `{/}` with no directory before it counts as the
input. So do a name after a prefix (`out/x-{/}`) and `--plus`'s strings
(`out/{/..}`), for a glob too: write `cp {} out/` or `> logs/{#}.log` there.

Any other command whose words could become a niwa line at run
time is held to the same rule: `authority` followed by a run-time word, as
in `x authority bind-$X` or `x authority $X`, is denied. A glob operand that
could match `authority` (`[!.]*`, `a*`) counts as it only where its words
could run: not on a line whose program is one of a few that run nothing
they're given, whatever options a glob turns out to be (`cp`, `mv`, `rm`,
`ln`, `ls`, `cat`, `grep`, `head`, `tail`, `diff`, `echo` to the terminal
and the like), on a line of nothing but such programs as plain commands.
A plain `cd` with no glob of its own may stand on that line too, and any of
its statements may run in the background with `&`. A glob behind a variable
counts as the cd's own, so `cd "$D"/* && cp [!.]* "$dest"` is denied as
`cd x* && cp [!.]* "$dest"` is: either moves the line into a directory the
glob picks. A line that sets `PATH`,
`CDPATH`, zsh's `path` or any other variable (in front of the command or as
a statement of its own, `export PATH=.` included), defines a function,
writes to a process substitution (`> >(sh)`), starts a coprocess or
disowns a job with zsh's `&|` or `&!` isn't quiet, nor is one with any
other command on it, `wait` and `pushd` among them. So `cp [!.]* "$dest"`,
`cp [!.]* "$dest" &` and `cd "$D" && cp [!.]* "$dest"` aren't denied, while
`./run [!.]* "$d"`, `rsync -a [!.]* "$d"` (a glob can expand to a file
named `-e`), `PATH=. cp [!.]* "$d"`, `cd [!.]* "$d"`,
`ls -d [!.]* "$x" > >(sh)` and `ls -d [!.]* "$x" | sh` are, and the reason
names the fix: start the glob with `./` (`./[!.]*`), which can be neither
`authority` nor an option.
The word check
denies any line holding `bind-root` as a whole word in any case, which
catches wrappers the classifier doesn't see through (`script`, `timeout`,
`setsid`, `stdbuf`), and any line where `authority` is followed by a word
that's only the start of it (`bind-`, `bind-ro`), as in
`printf 'niwa authority bind-%s' root | sh`. A split shorter than that
(`printf 'niwa authority b%s' ind-root | sh`) is caught another way: text a
shell runs is unresolved when printf's format holds a `%` directive or an
escape other than `\n`, or echo's words hold a backslash, and a line that
names `authority` and runs unresolved shell text is denied by
`builtin:bind-root`. Shell text built at run time counts the same: a process
substitution (`sh <(printf 'niwa authority b%s' ind-root)`) and text `eval`
runs, on a line that names `authority`, are denied by `builtin:bind-root`
for every session, not asked as the unresolved rule would ask a session no
dispatch started. A run that could only be a script file (`sh f`,
`sh "$F"`, `. "$F"`) is denied the same way only when another command of the
line writes text naming `authority` where the line could run it: the words
of an `echo`, `print` or `printf` (after any `command`, `builtin`, `exec`,
`nocorrect` or `noglob` in front of it), or a here-document or here-string
any command reads when that command has an output redirect or an operand
(`cat > "$F" <<EOF`, `tee "$F"`, `dd of="$F"`, `cp /dev/stdin "$F"`), with
that output going to a file, another descriptor, a pipe or a substitution
(`printf ... > f; sh f`, `echo "niwa authority b$Y" > "$F"; sh "$F"`,
`echo ... >&3 3>"$F"`).
Standard error is another descriptor, so `>&2` counts: `echo "authority
check failed" >&2; sh "$SCRIPT"` is denied, and so is a message naming
`authority` sent with `>&2` on a line whose command word is a variable. The
output counts as going there when the redirect is on the writer itself, on
a `{ ...; }`, `( ... )`, `if`, `for`, `while` or `case` around it, on a
call to a function whose body writes it, or on a bare `exec >"$F"` earlier
in the same list. That text is read as
written, so a word in it that expands at run time still counts. `authority`
in any other command is prose and doesn't count: `git commit -m "fix
authority check"; "$GO" test ./...`, `echo authority; sh "$SCRIPT"` and
`gh pr view 1 --json title | grep authority; sh "$SCRIPT"` keep their
verdicts. A command word a substitution or a variable makes (`$(printf
...)`, the same in backticks, `x=$(printf ...); $x`, `$X authority b$Z`) is
denied when `authority` is a whole word of that command before a literal
word fixes its path and a later word of it is a run-time word or holds
`bind`, or when another command writes text holding `authority` as a
space-separated part, as the `printf` format does. So `$GREP authority
docs`, `$EDITOR authority` and `"$NIWA" authority check` keep their
verdicts. `authority` as a path component doesn't count either, so `"$GO"
test ./internal/authority/...` and `$EDITOR internal/authority/check.go`
keep theirs, and so does `./bin/$X test authority`, whose command word has
a literal file name. That cost is stated: a line whose command word is a
variable and that has `authority` followed by a run-time word goes from ask
to deny for a session no dispatch started, and a line that writes text
naming `authority` and runs a script goes from none to deny, since such a
line passed with no verdict before. Writes text here means any of the
forms above: to a file, a pipe, a substitution, standard error (`>&2`) or
another descriptor, or a here-document or here-string read by a command
with an operand. That includes harmless lines such as `echo "see authority
docs" > notes.txt; sh "$SCRIPT"` and `echo "authority check failed" >&2; sh
"$SCRIPT"`: they're denied because the gate can't tell the script from the
text just written. Split such a line into two Bash calls, or run the script
by a literal path. It also denies
`grep bind-root docs`, and a line that pipes formatted text naming
`authority` into a shell; that's the cost of reading the line as written.

These checks don't see every split. A split of the word `authority` itself,
with the subcommand word split too so no whole or leading part of it shows,
isn't seen. Nor is `authority` built from a run-time word's source text
(`$X "$Y"authority b$Z`), or a command word the shell splits on an `IFS` the
line sets (`IFS=/; Y=niwa/authority/b$Z; $Y`, or `IFS=:` before a
`$(printf ...)`). These fall to the unresolved rule, which denies a
dispatched session and asks one no dispatch started, so a person still
answers. A split word written into a script file by a writer the gate
doesn't read (`printf -v`, `sed`, `base64 -d`, `rev`, a split `$'...'`)
and then run as `sh "$F"` is different: the script run alone gives a
session no dispatch started no verdict at all, not an ask. A writer named by
a variable (`$ECHO`) gets the unresolved rule's ask for its command word,
but not the bind deny. The command's own placement check below is the
backstop for all of these.

The gate reads command lines. What inline interpreter code or a script file
does is outside what it reads, as it is for every command it guards. So the
denial above keeps a session from binding itself only as far as the gate can
read the line. Beyond that, the command's own caller check is what's left: it
reads the process tree and the environment, so a process detached from the
agent's tree can pass it.

bind-root stays denied while the policy can't load. None of these checks
reads the policy, so a `[gate]` table with an error still gives
`builtin:bind-root` for the command, rather than the failure verdict.

The command doesn't rely on the gate alone. It refuses a caller it places
as an agent, by an agent's session variables or the caller key, or by a
`claude` or `codex` process above it, even when standard input and output
are a terminal, as `script -q /dev/null` gives them. It refuses a caller it
can't place as a person too, such as one with an ancestor whose process or
environment couldn't be read, since that ancestor could be an agent; the
refusal names what niwa saw. The
binding, the `.niwa` directory holding it, the instance directory and the
machine config's directory are all gate-write. So are the account home's
`.config/niwa` and `.claude/sessions`, read from the user database as
dispatch reads them, even when the hook's `HOME` names somewhere else. See
[authority-grants.md](authority-grants.md) for which sessions get nothing and
what a resumed session keeps.

### Letting a role write under a repository's `.niwa`

A repository can keep a `.niwa/` directory of its own, as dot-niwa keeps the
hooks and config it ships. Every `.niwa/` is a protected path, so a session
editing that repository's checkout gets `gate-write` on each change. A role's
`writes` list lets a session holding the role write there:

```toml
[authority.roles.config-edit]
authorities = []
writes      = ["public/dot-niwa/.niwa/hooks/**"]
```

A session dispatched with `--role config-edit` (or bound at an instance root
with it through `[[instance_roles]]`) then writes
`public/dot-niwa/.niwa/hooks/pre.sh` through Bash or the edit tools, and
`niwa gate explain` reports the write as `none` with rule `role:config-edit`
and a reason naming the entry. The hook logs it too, though it logs no other
allowed call (see [The verdict log](#the-verdict-log)).

The workspace's own configuration repository, cloned in the instance, is the
usual case: with `writes = ["public/dot-niwa/.niwa/**"]` a session edits that
clone's `.niwa/workspace.toml` and adds files beside it, while the instance's
and the workspace root's own `workspace.toml` stay gate-write. That changes
nothing niwa reads until the change is merged into the workspace's config
source; after that the next apply, create, dispatch or session start picks it
up (but see the local-path source below).

An entry is a path relative to the instance root, `/`-separated. `*` stands
for one whole component and `**`, as the last component only, for any
number of them. Components compare without case, as the protected paths do.
Each entry must name a `.niwa` component with a path under it, and every
component before that `.niwa` must be literal: `public/dot-niwa/.niwa/**` is
an entry, `*/*/.niwa/**` and `public/*/.niwa/**` are refused, since a
wildcard there would reach a `.niwa` in any repository the instance clones
later. An entry starting with `~/` names a tool's configuration under the
home directory instead (see
[Letting a role write a tool's configuration under home](#letting-a-role-write-a-tools-configuration-under-home)).
An entry that's empty, absolute, starts with `~` otherwise, names `.` or `..`,
an empty component, a partial wildcard such as `h*`, the instance's own `.niwa/`, or
any name on the list below is refused at load with a warning naming the
entry and why, and the rest of the role is kept. Only the base
`workspace.toml` gives a role `writes`: an overlay role's list is dropped
with a warning saying so, and older niwa versions (0.64.0 and before) refuse
a config holding the key, which refuses dispatch rather than widening
anything.

An entry naming a repository's checkout also covers that repository's niwa
worktrees under `.niwa/worktrees/`, matched through niwa's own worktree
record (`.niwa/sessions/`, an active record whose repository is that
checkout), never by the directory's name. So the entry above lifts
`.niwa/worktrees/dot-niwa-<id>/.niwa/hooks/pre.sh` too, but not the same path
in a worktree of another repository, nor in a directory dropped into
`.niwa/worktrees/` by hand.

A writes entry lifts only a write that is protected by being under a
repository's `.niwa/` and by nothing else. These are never lifted, whatever
an entry says, and their reason says no role lifts them:

- anything an anchored protected path covers: the instance's and the
  workspace root's own `.niwa/`, the home directory's trees, the settings
  files, the niwa binaries on `PATH`;
- any `.claude`, `.mcp.json`, `.git` (its config and hooks), `.niwa-launch`,
  `.niwa-lineage` or `.niwa-lineage-authority` component, and a `.niwa`'s
  `wake`, `sessions`, `attach.state` or `attach.lock`, at any depth;
- any `.niwa` component after the first (a worktree's path mapped to its
  checkout first): a `.niwa` nested inside the lifted one, such as
  `public/dot-niwa/.niwa/hooks/d/.niwa/x`, is never lifted, and an entry that
  names one is refused at load;
- a file that is a hard link to a protected file. Under the instance's and
  the workspace root's own `.niwa/`, only `authority.json` and
  `workspace.toml` are compared, so a hard link to another file there isn't
  noticed;
- a directory holding any protected name, a symbolic link, or such a hard
  link anywhere below it, or more than 10,000 entries;
- a glob, since the shell expands it by its own rules when the line runs (a
  removal through a glob past the bounds is a `glob_writes` entry's to lift;
  see [Letting a role remove through a glob past the bounds](#letting-a-role-remove-through-a-glob-past-the-bounds));
- a path with a `..` in it or a symbolic link on its way (see below);
- an edit tool's path that starts with `~` or has space around it (a
  no-break space or a byte order mark included), wherever the session stands,
  since the tool may write somewhere other than the path as given. Where the
  path without the space is one a role could lift, the reason says to remove
  the space, and `niwa gate explain` shows it as `path-space`;
- a write the gate can't place below the instance root.

A path is lifted only when it can mean one place. No part of it below the
instance root may be a symbolic link, the last name included, and there may
be no `..` in the path, in the directory the session stands in or in one a
`cd` on the line names. The same goes for what `mv` moves and for each name a
copy into a directory creates there. The instance root itself has to be
written with its links followed. When `/home/me/ws` is a link to `/data/ws`,
write `/data/ws/inst/public/dot-niwa/.niwa/hooks/pre.sh`: the same path under
`/home/me/ws` is refused, and so is a relative path from a directory there.

So `../pre.sh` is refused, and so is any path through a link, even where the
file is one the role could write. The reason then says to write the file's
full path, with no `..` and no link on the way. A link itself is never
changed: after `ln -s pre.sh hooks/post.sh`, `rm hooks/post.sh` and a second
`ln -sf` there are refused, so a person removes or repoints it.

**Use the Write and Edit tools.** They name the one path they write, so a
role lifts them wherever its entries allow. From Bash, only a short, closed
list of forms is lifted, because the gate doesn't know every path that an
arbitrary program, or an option it hasn't listed, can write. Every path
the command writes has to be under the role's entries, even one nothing else
protects. The program goes by its plain name (`cp`, not `/bin/cp` or `gcp`):

| Command | Options | Operands |
|---------|---------|----------|
| `tee` | `-a` | paths |
| `touch` | none | paths |
| `mkdir` | `-p` | paths |
| `rm` | `-f`, `-r`, `-R` | paths |
| `rmdir` | none | paths |
| `chmod` | `-R` | an octal mode, or a symbolic one starting with `u`, `g`, `o`, `a` or `+`; then paths |
| `cp` | `-p`, `-f`, `-v`, `-r`, `-R`, `-a` | sources, then the destination |
| `mv` | `-f`, `-v` | sources, under the entries too since they're removed; then the destination |
| `install` | `-m MODE`, `-v` | sources, then the destination |
| `ln` | `-s`, `-f`, `-v` | one source, then the destination |
| a redirect (`>`, `>>` or `>\|`) | | one path, with no command, or from `echo`, `printf`, `cat`, `jq`, `head`, `tail`, `cut`, `tr` or `grep` |

- The call is that one command. Only `cd <literal directory>` may come before
  it, joined by `&&`. A second statement, a pipeline, `&`, a compound
  command, a wrapper such as `env`, a substitution or an assignment means no
  lift. Run `mkdir -p` as a call of its own first.
- Options are single letters, separate or grouped, before the operands.
  `install`'s mode is a word of its own.
- A path is one fixed word: literal or quoted text with nothing for the shell
  to expand, or that after a leading `~/`. A glob isn't lifted, as a target
  or a source: name the files. Quote a name that ends in `~`.
- The redirect is the command's only write, so `2> err.log` beside it isn't
  lifted, nor is any output redirect on the commands above it in the table.
  `2>&1`, `<` and here documents are fine.
- A variable on the line is a plain `$X` or `${X}`. `printf`'s format is
  literal text, in single or double quotes, whose only conversions are `%s`,
  `%b`, `%q` and `%%`. A shell
  may run code to work out any other form.
- A copy with one source may name it as one quoted word, such as `"$SRC"`
  (not for `mv`), when the destination is written as a file, not a directory.
  A word that starts with a variable needs a `--` before it, since the
  variable could hold an option. Several sources are each a fixed word, with
  plain ASCII names, no two the same, and without `-r`, `-R` or `-a`.
- A copy into an existing directory is judged on each path it creates there
  (the directory, then the source's name), not on the directory itself, so
  `hooks/**` covers a copy into `hooks`. A directory source written with a
  trailing slash may put its contents straight there, so then the entries
  have to name the directory too. The gate doesn't look at the names inside a
  directory being copied, or at what `"$SRC"` holds.
- A directory holding a symbolic link or a protected name isn't lifted as a
  destination, and nor is a `.niwa` itself. After `ln -s pre.sh
  hooks/post.sh`, `cp a.sh hooks/` is refused; name the destination file
  instead, as in `cp a.sh hooks/a.sh`.

With the role above, each of these is lifted as a call of its own:

```bash
echo 'exit 0' > public/dot-niwa/.niwa/hooks/pre.sh
printf '%s\n' "$LINE" >> public/dot-niwa/.niwa/hooks/pre.sh
printf "%s\n" "$X" > public/dot-niwa/.niwa/hooks/a
jq . a.json > public/dot-niwa/.niwa/hooks/a.json
tee public/dot-niwa/.niwa/hooks/a.sh < a.sh
touch public/dot-niwa/.niwa/hooks/a.sh
mkdir -p public/dot-niwa/.niwa/hooks/n
cp a.sh public/dot-niwa/.niwa/hooks/
cp a.sh b.sh public/dot-niwa/.niwa/hooks/
cp a.sh public/dot-niwa/.niwa/hooks/n/a.sh
cp -R tmpl public/dot-niwa/.niwa/hooks/new
cp -- "$SRC" public/dot-niwa/.niwa/hooks/pre.sh
install -m 755 a.sh public/dot-niwa/.niwa/hooks/a.sh
ln -s pre.sh public/dot-niwa/.niwa/hooks/post.sh
mv public/dot-niwa/.niwa/hooks/pre.sh public/dot-niwa/.niwa/hooks/old.sh
chmod +x public/dot-niwa/.niwa/hooks/pre.sh
rm public/dot-niwa/.niwa/hooks/pre.sh
cd public/dot-niwa && cp ../../a.sh .niwa/hooks/
cd public/dot-niwa/.niwa/hooks && cp ../../../../a.sh .
```

And each of these is refused:

```bash
# a glob, or mkdir on the same line
rm public/dot-niwa/.niwa/hooks/*.sh
chmod +x public/dot-niwa/.niwa/hooks/*.sh
cp *.sh public/dot-niwa/.niwa/hooks/
cp "$D"/*.sh public/dot-niwa/.niwa/hooks/
mkdir -p public/dot-niwa/.niwa/hooks/n && cp a.sh public/dot-niwa/.niwa/hooks/n/
# a variable source with no --, into a directory, or beside another
cp "$SRC" public/dot-niwa/.niwa/hooks/pre.sh
cp -- "$SRC" public/dot-niwa/.niwa/hooks/
cp -- "$A" "$B" public/dot-niwa/.niwa/hooks/
# a variable or printf format that isn't plain
echo "${X:-y}" > public/dot-niwa/.niwa/hooks/a.sh
printf '%d\n' "$N" > public/dot-niwa/.niwa/hooks/a.sh
# a name ending in ~ without quotes, and output redirected more than one way
rm public/dot-niwa/.niwa/hooks/pre.sh public/dot-niwa/.niwa/hooks/pre.sh~
echo x &> public/dot-niwa/.niwa/hooks/a.sh
echo x > public/dot-niwa/.niwa/hooks/a.sh 2> err.log
# a program or option off the list, and a move from outside the entries
python3 gen.py > public/dot-niwa/.niwa/hooks/a.sh
sed -i 's/a/b/' public/dot-niwa/.niwa/hooks/pre.sh
cp -t public/dot-niwa/.niwa/hooks/ a.sh
mv a.sh public/dot-niwa/.niwa/hooks/
```

The refusal of any other Bash write names the option, program or form that
stopped it and gives this list, the edit tools first. For a mode that starts
with a dash it names the one to write (`chmod a-x`). A write refused for
its path names what would lift it: the declared role whose entry names it, or
the base `[authority.roles.<name>] writes` key when no entry does, or that no
role lifts it. A link one command makes doesn't exist yet when the gate
decides, which is why each write is a call of its own: the gate then decides
each one against what the earlier one left.

A lifted write is a change to a working tree, not to a live config: since
each refresh (an apply, create, reset, dispatch or session start) binds the
workspace root's config from its source, a hook a session edits in a
checkout or worktree isn't installed until the change is merged into the
source and the next refresh picks it up. The exception is a config source
that is a local path or a `file://` URL: each refresh binds that checkout's
`HEAD`, so a commit there reaches the live config with no review. Don't
point a workspace's config source at a checkout a role can write. The role's entries are read from the
current config on every call, as its commands are, and a session judged
record-unusable gets no lift. A session `niwa authority change` has withheld
an authority from keeps no writes, as it keeps no role commands.

### Letting a role write a tool's configuration under home

Of the home directory's protected paths, only GNU parallel's configuration
can be lifted, and only under the hook's `HOME`. The gate keeps a short,
fixed list of these paths, and today it has one row:

| Tool | Paths an entry may name |
|------|-------------------------|
| GNU parallel | `~/.parallel/`, `~/.config/parallel/`, `~/.parallelrc` |

An entry for one of them goes in the same `writes` list and starts with `~/`:

```toml
[authority.roles.parallel-setup]
authorities = []
writes      = ["~/.parallel/**", "~/.parallelrc"]
```

The entry is literal up to the tool's directory or file; `*` and `**` stand
only below a directory, as in `~/.config/parallel/**`. Any other entry
starting with `~` is refused at load with a warning naming it, and the role's
other entries stay: `~/.claude/settings.json`, `~/.gitconfig`,
`~/.config/niwa/**` and every other home path are never lifted, nor is any
entry naming `.niwa` or a name on the never-lifted list above. As for
repository entries, only the base `workspace.toml` gives them; an overlay
role's list is dropped with a warning.

`~` means the hook's `HOME`. Parallel's configuration under the account's
home from the user database, when that differs, stays refused, and so do
`/etc/parallel/`, `/parallel/`, `$PARALLEL_HOME/`, each `$XDG_CONFIG_DIRS`
entry's `parallel/` and an `$XDG_CONFIG_HOME/parallel/` outside home. No part
of the path below the home directory may be a symbolic link, so a link that
leads out of the entry is refused, as is everything under `~/.parallel` when
`~/.parallel` itself is a link (as a dotfiles manager makes it). The same
holds for `~/.config`: when it is a link into a dotfiles checkout, nothing
under `~/.config/parallel/` is ever lifted, whatever the role's entries say,
since the write would land in that checkout rather than under home.
`~/.parallel/` and `~/.parallelrc` are unaffected by a linked `~/.config`; to
let a role set parallel up in that layout, give it those paths instead, or
change `~/.config/parallel/` from a terminal. A directory
holding a protected name, a link or a hard link to another protected file,
a hard link to one, a glob and a path with a `..` are refused as for
repository entries. The forms that lift are the same: the edit tools given the
full path, or one Bash write from the table above as its own call, where
`~/.parallelrc` and a `cd` into the home directory are read as the shell reads
them. An edit tool given a path starting with `~` isn't lifted, since the tool
may take the `~` literally; when the path written in full could be lifted, the
refusal says `a path starting with ~ (write it in full) stops a role's lift`
and names the edit tools with the full path. `niwa gate explain` reports a
lifted write as `none` with rule `role:<name>` and a reason naming the entry,
and the verdict log records it.

**A lifted write changes every later parallel run for that user, with no
review.** parallel reads these files on each run, whoever starts it, so a
profile a session writes there shapes the commands of later sessions and of
the person at their terminal. Give the role only to sessions whose job is
setting parallel up, and read what they wrote.

### Letting a role remove through a glob past the bounds

A glob over a large tree, such as `rm -rf node_modules/**/cache` in a big
dependency tree, runs past the 1,000 matches or 10,000 directory entries the
gate reads (see [Protected paths](#protected-paths)), so the gate can't see
every path it reaches and refuses it with `gate-write`. A role's
`glob_writes` list lets a session holding the role remove through such a
glob in the trees it names:

```toml
[authority.roles.deps]
authorities = []
glob_writes = ["public/*/node_modules"]
```

A session dispatched with `--role deps` (or bound at an instance root with it
through `[[instance_roles]]`) then runs `cd public/niwa/node_modules && rm -rf
**/cache`, and `niwa gate explain` reports it as `none` with rule `role:deps` and a
reason naming the entry. The verdict log records it.

An entry is a directory relative to the instance root, `/`-separated. `*`
stands for one whole component and `**`, as the last component only, for
any number of them, at least one. Components compare without case. An entry
lifts a glob whose directory, the part before its first glob character, is
the entry's directory or one below it. An entry naming a repository's
checkout covers that repository's niwa worktrees, as a `writes` entry does.
An entry that's empty, absolute, starts with `~`, names `.` or `..`, has an
empty component or a partial wildcard such as `node_*`, is made of wildcards
alone (`*`, `**`, `*/**`), or names `.niwa`, `.claude`, `.git`, `.mcp.json`,
`.niwa-launch`, `.niwa-lineage` or `.niwa-lineage-authority` anywhere is
refused at load with a warning naming the entry and why, and the rest of the
role is kept. Only the base `workspace.toml` gives a role `glob_writes`: an
overlay role's list is dropped with a warning saying so. `niwa authority
check` and `niwa authority policy` show the list beside the role's `writes`.

Only a removal is lifted: `rm`, `rmdir` and `unlink`.
A redirect, `cp`, `mv`, `tee`, `touch`, `chmod`, `sed -i` or any other write
past the bounds stays refused whatever the entries say, as does a removal
through a directory `parallel` gives. The glob's directory has to mean one
place, as for `writes` entries: no `..` and no symbolic link below the
instance root. These are never lifted either, and their reason says no role
lifts them:

- a glob whose directory is protected, lies under a protected path, is
  above one of the gate's own fixed paths, or has a protected name in it;
- a glob that could name a protected name after its directory, written out
  (`node_modules/**/.git`) or as a pattern that could match one
  (`node_modules/*/.c*/settings.json`);
- a glob whose expansion, in the part the gate read before it went over,
  met a `.niwa`, `.claude`, `.git`, `.mcp.json`, `.niwa-launch` or lineage
  name, or a symbolic link to a protected path. So with the entry
  `public/niwa`, `cd public/niwa && rm -rf **/cache` is refused, since the
  checkout's `.git` is read first. A link elsewhere that the glob's last
  name matches, such as a `.bin` entry in `node_modules`, is fine: `rm` takes
  a link at the last name away by its name. A link anywhere else stops the
  lift, by the shape and line rules below.

Only two shapes of glob are lifted. One is the directory it starts in, then
the last name, glob or literal: `node_modules/*.log` or `node_modules/**`.
The other is a `**` that is the glob's first component, then the last name,
run from the directory the entry names: `cd node_modules && rm -rf
**/cache`, or `rm -rf **/*.x` there. A `**` before the last name anywhere
else isn't lifted, `node_modules/**/cache` and `./**/cache` included: bash's
`globstar` counts a symbolic link to a directory as one of the directories
`**` matches, without going into it, and then opens it to find the last name,
which follows the link to wherever it leads. bash leaves such links out only
when every directory component of the glob is `**`. The line is read as
either shell may run it, so this holds under zsh too, whose `**/` follows no
link. So `cd` into the directory and write `**/name`. A `**` as the last
name is lifted: it matches a link without opening it, and `rm` removes the
link itself. A component before the last name that is anything else may
also stand for a link to somewhere the gate never read, so these aren't
lifted: a `*` or a literal name there (`node_modules/*/*.x`, `**/sub/cache`),
a second `**`, zsh's `***`, a `**` inside a longer word (`d**`), a trailing
`/` or `/.` (which makes `rm` follow a link at the last name), a zsh glob
qualifier (`(N)`, `(@)`) and an extended glob. Write `**/*.x` from the
directory where `node_modules/*/*.x` was meant. Where bash's `globstar` is
off, which the gate can't tell, `**` is `*`, so a `**` before the last name
is lifted only while every symbolic link directly in the directory the glob
starts in leads to a directory below it, as pnpm's links do.

Nor is a removal lifted on a line that may make a link or run another `rm`:
the line rule for reading a removal by name (under protected paths) applies.
So `ln -s ... node_modules/x/y; cd node_modules && rm -rf **/cache`, `git
checkout x && rm ...`, `tar xf a.tar; rm ...`, `cp`, `mv`, `rsync`, `unzip`, a
script, a function, `eval`, or a `set` that writes zsh's `path` array (`set
-A path ...`) or turns on an option the gate doesn't know to be harmless
(`set -o globstarshort`) on the same line keep the removal refused. `set -e`,
`set -u`, `set -x` and `set -o pipefail` don't. Run the removal on a line of
its own.

A `writes` entry never lifts a glob, and a `glob_writes` entry lifts nothing
but these removals.

**An entry vouches for the real directories below its directory that the
gate didn't read.** Past the bounds the gate stops looking, so a `.git` or
`.niwa` sitting deeper in the listed tree, past where the expansion stopped,
is removed with the rest when the glob reaches it. The shape rule above keeps
the glob from going through a link there, but not from what sits in those
directories. The gate reads `*` and `**` as the shells do by default, not
matching a name that starts with a dot, so `rm -rf **/cache` from
`node_modules` reaches no `.git` there; with bash's `dotglob` or `GLOBIGNORE` set (setting
`GLOBIGNORE` turns on dot matching as `dotglob` does), or zsh's `GLOB_DOTS`, it
can. List only trees whose contents a tool rebuilds, such as dependency or
build output directories, never a tree that may hold a checkout or a
workspace.

### Help forms

A command an `ask` rule or a `[gate.commands.authority]` rule would stop
isn't stopped when it is a help form, in every session, with or without
roles. The verdict names the rule `help-form`. Deny rules, operations (a
re-run, a push, a merge) and the unresolved rule are never lifted by one:
`curl --help` is still denied under a `curl` deny rule.

For niwa's own commands, the check reads niwa's command definitions, so it
knows which flags take a value and which subcommands exist:

- `--help` or `-h` is a help form when it's a literal word before any `--`
  and not the value of the flag before it. `niwa apply --help`, `niwa apply
  -h` and `niwa apply --instance x --help` aren't asked; `niwa apply
  --instance --help` (where `--help` is the instance name), `niwa apply --
  --help` and `niwa apply --help=x` are.
- `--dry-run` is a help form only on a command marked as having a dry run
  that writes nothing. Today that's `niwa watch schedule install`. Its dry
  run writes no file, installs no timer and skips the `gh auth token`
  check. It still does the following:
  - On Linux it runs the scheduler probe, `systemctl --user
    show-environment`. On macOS it runs nothing to pick launchd.
  - It reads the global config, the workspace and the environment it
    would capture, and looks `niwa` and `gh` up on `PATH`.
  - Like most niwa commands, it passes through niwa's start-up
    check. That check starts the session watcher (`niwa observe run`,
    detached) when a dispatched session's marker has no watcher running, and
    may print the watch failure notice. A help form doesn't, since `--help`
    is answered before that check runs.

  A `--dry-run` on any other command is decided as before.
- A line that gives the help or dry-run flag a value (`--help=`, `-h=` or
  `--dry-run=`, in any position) or names it twice (`--help --help`, `-h
  --help`, `--dry-run --dry-run`) is no help form. The flag parser keeps the
  last value it sees, so `niwa apply --help --help=false` would run `niwa
  apply` itself; the gate doesn't work the final value out.
- The subcommand is read from the words right after `niwa`. A flag before a
  subcommand word, any argument to a command that has subcommands, an
  unknown flag, a cluster of short flags (`-ji`), and a command that parses
  no flags of its own all give no help form, since cobra could run a
  different command than the one the gate read.

For any other tool, the only help form is the two-word line `<tool>
--help`: `claude --help` isn't asked, but `claude plugin --help`, `claude
-h`, `claude --model x --help` and `claude --help=x` are. After a positional
word a launcher passes `--help` on to the program it starts (`docker run img
--help`, `python x.py --help`), so that form would run the program unasked.

As with a role entry, the command has to be written plainly: a bare command
word, the first command on the line, with no prefix assignment (`X=1 niwa
...`), wrapper (`env niwa ...`), `sh -c` text, path (`./niwa`) or word known
only at run time (`niwa apply $H`). Any of those is decided as before.

Every niwa command that defines `--dry-run` carries the
`niwa.dry-run-safe` or `niwa.dry-run-unsafe` annotation, and a test fails,
naming the command, when one has neither. Another test runs each safe dry run
against a temporary home and workspace on cron, systemd and launchd, and
fails when any file there changes or an install call is made.

### The verdict-only reap

One `niwa reap` line gets past a `niwa reap` deny rule:

```sh
niwa reap --verdict-only
```

It reads every instance's removal verdict and why each one is kept, and
removes nothing, so a session can ask why instances are kept without being
able to remove any. The verdict names the rule `reap-verdict-only`. It
applies in every session, bound or not, under the floor's `niwa reap` rule
and under a workspace's own `[gate.commands] deny` entry `niwa reap` alike.

The line has to be exactly those three words, with single spaces, and
nothing else on it; only blank space before or after the line is ignored.
Each of these is still denied:

- `niwa reap` alone, or with any other flag or argument: `--json`, an
  instance name, `--no-progress`, `--help`;
- `--verdict-only` given twice, or given a value (`--verdict-only=true`,
  `--verdict-only=false`);
- a word known only at run time or a glob (`niwa reap $F`, `niwa reap
  --verdict-only *`), quoting, a comment or a line continuation;
- a second command on the line, before or after it, a pipe or a
  redirection (`niwa reap --verdict-only > out`);
- a prefix assignment, a wrapper (`env`, `sudo`, `xargs`, `parallel`,
  `bash -c`, `eval`) or a path to the binary (`./niwa`).

Only a deny rule whose words are `niwa reap` is lifted. A workspace that
denies `niwa` outright, or denies `niwa reap --verdict-only` itself, keeps
the line denied, and an `ask` rule naming `niwa reap` or `niwa` still asks.

A verdict-only reap does ask the workspace's own commands their questions:
the `[session.before_remove]` command, under the `destroy` step a destroy's
preflight uses, and the `[session.over]` command. Those are the workspace's
own commands, so "removes nothing" is a promise about niwa, not about
what a workspace's command does when asked. niwa itself writes nothing on
their answers, deletes no instance, trims no build tree and runs no
`[session.on_reap]` command. A test runs the line against a workspace an
acting reap clears and fails when niwa removes or changes anything there;
the only thing a verdict-only pass may leave behind is the empty working
directory `~/.niwa/w-<key>/scratch` it judges in. A second test runs it
against a kept unit with an idle build tree an acting reap trims, and
fails when the tree goes.

### Layers

The base table, from `workspace.toml`, declares. An overlay's `[gate]` may
only narrow: an operation can go from `allow` to anything, from `ask` to
`deny` and from an authority to `deny`, and lists only gain entries. An
overlay value that would widen is dropped with a warning and the lower
layer's value stands. The overlay's `[gate.tools] read` list is dropped with
a warning too, since a read entry lets a call through, and so is any
`[gate.commands.authority]` entry the base doesn't already map the same way,
since it would let a grant decide a command an `ask` rule holds. An
overlay's `sourced_keeps_dir` is dropped with a warning for the same reason:
the base config alone may set it (see [Protected paths](#protected-paths)).

The machine config, `~/.config/niwa/config.toml`, carries one gate key, the
exemption described below.

### What makes a table invalid

A wrong type, an operation mapped to something that's neither an authority
nor `deny`, `ask` or `allow`, a value the operation doesn't accept
(`repo-delete`, `forge-settings`, `gate-write` and `secret-read` take only
`deny`), an unknown key, an empty command rule or a tool entry that isn't a valid
pattern all make the policy fail to load. Every problem is reported at once.
An `[gate.operations]` key that isn't a catalog operation (a misspelling, or
one a newer niwa added) is the exception: it's dropped with a warning and
makes nothing invalid.

`niwa apply` prints each problem as a warning and carries on, since apply is
how a workspace pulls the fix. `niwa gate` treats a policy that can't load
as a failure for any call that could be gated (below).

The gate reads the whole `workspace.toml`, not only `[gate]`, so a problem
anywhere in the file that stops it loading fails the policy too. One kind of
problem doesn't: an unknown key in a table where `niwa apply` refuses unknown
keys only to protect another command (`[session.answers]` and the document
source's layout under `[watch]`). The gate, `niwa authority check` and
`niwa authority policy` take such a key as a warning, because a key this niwa
doesn't know can't change a verdict it decides. That keeps an instance whose
settings pin an older niwa (`NIWA_BIN`) working after the workspace config
gains a key a newer niwa added. An unknown key under `[gate]` or
`[authority]` still fails, since it may be a narrowing the older niwa can't
read.

## The operation catalog

| Operation | What it is | Floor mapping | Undispatched default |
|---|---|---|---|
| `pr-merge` | `gh pr merge`, `gh api` writes to `.../pulls/<n>/merge` or `.../merges`, the GraphQL merge, auto-merge, enqueue and `mergeBranch` mutations | `merge-pr` | deny |
| `pr-close` | `gh pr close`, a `gh api` write setting `state=closed` on a pull request, the close mutations, and deleting a remote branch (`git push --delete`, a `:<branch>` refspec, a `gh api` DELETE on `.../git/refs/heads/...`) | `close-issue` | allow |
| `issue-close` | `gh issue close`, `gh issue transfer`, a `gh api` write setting `state=closed` on an issue, the close and transfer mutations | `close-issue` | ask |
| `release-create` | `gh release create`, `gh release edit --draft=false`, a `gh api` POST to `.../releases` or a PATCH there setting `draft=false` | `cut-release` | ask |
| `release-workflow` | `gh workflow run` naming a listed release workflow, a `gh api` POST to that workflow's `dispatches` endpoint, a re-run of one of its runs (see [Re-runs](#re-runs)) | `cut-release` | ask |
| `tag-push` | any push of a tag: a `refs/tags/` refspec, `--tags`, `--follow-tags`, `--mirror`, `push.followTags`, a bare name the repository holds as a tag, a `gh api` write creating a tag ref | `cut-release` | allow |
| `protected-push` | a push naming a `[gate.branches] protected` branch as its destination | `allow` | allow |
| `force-push` | `--force`, `-f`, `--force-with-lease` or a `+` refspec | `ask` | ask |
| `repo-delete` | `gh repo delete`, a `gh api` DELETE on `repos/<o>/<r>` | `deny` (only) | deny |
| `forge-settings` | a `gh api` write to rulesets, branch protection, environments, actions permissions or hooks, a PATCH on the repository itself, and the ruleset and protection mutations | `deny` (only) | deny |
| `gate-write` | a write to the gate's own files (below) | `deny` (only) | deny |
| `secret-read` | a command or a Read call that prints a file that can hold a secret (see [Reads of files that can hold a secret](#reads-of-files-that-can-hold-a-secret)) | `deny` (only) | deny |

niwa reads joined short flags of a gh command one by one, by the rules of gh's
own flag library and with the flags of gh v2.108.0. A flag that decides the step
is refused when its value is only known once the line runs, and so is a command
that names such a flag twice, since it isn't clear which one counts. Others,
such as `--label`, may repeat, and so may `-f` and `-F` of `gh api`, each with a
field of its own. `gh api` takes a method by name from `-X` only: a header that
names one is refused. A name gh fills in, such as `{branch}`, is refused where
it may decide the step.

A script listed in `[gate.scripts]` is a `script` operation, decided by the
authority it's listed under. A session niwa didn't dispatch is allowed to run
one, since the script's own `gh` calls meet that session's own permissions.

A script's directory may be known only at run time: `sh "$D"/merge-exec.sh`
is matched by its file name, and a glob there by its file-name part, so
`sh "$D"/merge*.sh` and `"$D"/m* x` are refused as `sh merge*.sh` and
`./m* x` are. A script the line writes holds whatever the line put there, so
the run is unresolved (`written-script`), whoever holds the script's
authority: `echo ... > s.sh && sh s.sh`, and the same through a directory
known only at run time (`> "$D"/s.sh`), matched by file name. A write later
on the line counts too, so `sh s.sh; echo ... > s.sh` is refused as well. A
`cp`, `mv`, `ln`, `install` or `rsync` onto a listed script's name counts as
such a write whatever its source, as `cp x merge-exec.sh && sh merge-exec.sh`
leaves another file under the listed name. No grant lifts either. Run the
write and the script as separate commands, or name the script without glob
characters.

A copy, move or link into a directory, or into a `-t` or
`--target-directory` one, writes a listed name there when a source has it
(`cp /tmp/x/merge-exec.sh . && sh merge-exec.sh`), and so does `rsync` into a
directory. A source the gate can't name, or a glob that could match a listed
name, counts as one. A recursive copy (`-r`, `-R`, `-a`), a move or a link
brings a whole directory, so any listed name below where it lands counts
(`cp -r /tmp/x d && sh d/merge-exec.sh`), and `rsync -R` counts anywhere in
the destination. `tar -x` and `unzip` write any listed name below the
directory they extract into (`-C`, `--directory`, `-d`, or the working
directory), whatever members they name, since the gate doesn't read the
archive. One that may extract outside it (`tar -P`, `unzip -:`) or that the
gate can't read counts anywhere. `git checkout` and `git restore` of a path
write any listed name at or below it (`git checkout other -- .`); `git restore
--staged` alone writes no file. A `git checkout` word before `--` names the
branch or commit, and so does the first of several words with no `--`. A lone
word is a path when it's a listed name or a word no ref can be: `.`, `..`,
one ending in `/`, or one starting with `./`, `../` or `/`. So `git checkout .
&& sh merge-exec.sh` counts, as `git checkout -- merge-exec.sh` does, and
`git checkout main` doesn't. A `dd of=` or `sed -i` target and a zsh
redirection whose brace expansion names the script (`> "$D"/merge-exec.s{h,}`),
in a directory known only at run time, count by file name. A write through `~`
run through `"$HOME"` counts, as the two are the same directory.

A copy, move or link into a directory known only at run time that may bring a
listed name (`cp -r /tmp/x "$D"`, `rsync -a /tmp/x/ "$D"/`,
`cp /tmp/x/merge-exec.sh "$D"/`) counts for any later run of that name: one
through a directory known only at run time (`sh "$D"/merge-exec.sh`), one
after a `cd` the gate can't follow, and one by a path the gate reads, since
`$D` may be `.` or the listed name itself. The one exception is a copy of the
run's own file: `cp merge-exec.sh "$D"/ && sh merge-exec.sh` copies the script
away and stays a plain run, except after a `cd` the gate can't follow, where it
can't tell the two paths apart. The source may name the run's file through
`$PWD` too (`cp "$PWD"/merge-exec.sh "$D"/`). A directory copied before a run
of a listed name counts even when it can't overwrite the file that runs:
`cp -r scripts "$D" && sh scripts/merge-exec.sh` is refused like any other
copy into `"$D"`. To run such a script, make the copy and the run separate
commands. An unquoted destination such as `$D/` may split
into options at run time (`D='-r /tmp/e'`), so it may make the copy recursive.

Some writes onto a listed name still aren't read as writes, and the run after
them is matched as a plain run of the listed script: a branch switch (`git
checkout other`, `git switch`), `git checkout -f`, `git reset --hard`, `git
merge`, `git pull`, `git stash`, `git apply` and `patch`; and other archive
programs (`7z`, `cpio`, `ditto`, `pax`).

The undispatched default is what a session niwa didn't dispatch gets for an
operation mapped to an authority, as no grant decides for it. An operation
mapped to a fixed `deny`, `ask` or `allow` gets that verdict for every
session.

Two more rules are built in. `niwa dispatch` with a harness other than
`claude` (from `--harness`, `NIWA_DISPATCH_HARNESS`, or the configured
default) is asked, since a Codex worker runs no gate. And a `gh`
extension, a `git` subcommand that may be an alias, a run-time command word
and the like are unresolved operations, covered by the unresolved rule.

A shell reading its standard input runs that text, wherever the text comes
from. A shell inside an output process substitution reads what the command
writes into it, so `echo "$Y" > >(sh)` and `cmd | tee >(sh)` read as
`echo "$Y" | sh` does: unresolved. When the gate can read the text, as with
`echo gh pr merge 1 > >(sh)`, the line counts as that operation, and a grant
for it lifts it as it would lift the pipe form. Text sent to the
substitution from standard error or another descriptor (`2> >(sh)`), or
written there by a program given it as a file (`cp x >(sh)`), is text the
gate can't read, so the line is unresolved. A shell inside an input process
substitution reads the command's own standard input:
`echo gh pr merge 1 | cat <(sh)` counts as the merge. A substitution that
runs no shell on the text, such as `> >(tee log)`, `2> >(grep x >&2)` or
`diff <(ls a) <(ls b)`, gets nothing.

A command's own input redirect is what it reads, ahead of the pipe before
it: `tee >(sh) <<<'gh pr merge 1'` counts as the merge, and
`echo safe | tee >(sh) < x` and `tee >(sh) <&3` read a file or descriptor
the gate can't read, so they're unresolved. `/dev/null` is the exception:
it reads as empty text, which holds no command, so `sh < /dev/null`,
`sh <> /dev/null` and `{ sh; } < /dev/null` get nothing. A word whose value
the gate knows to be `/dev/null` counts too, as `N=/dev/null; sh < "$N"`
does, and a word whose value it can't know doesn't: `sh < "$N"` with `N`
unset, read or assigned from an argument is still unresolved, and so are
`/dev/nullx`, `/dev/stdin` and `/dev/fd/0`. Bash reads only the last input
redirect. zsh, whose `MULTIOS` option is on by default, reads every one in
turn, and a pipe is one of them for the command the pipe feeds, so the gate
reads them all: `sh <<<'gh pr merge 1' <<<'echo hi'` and
`echo gh pr merge 1 | sh <<<'echo hi'` count as the merge. When the pipe
feeds a group, loop or subshell, it joins that compound's own redirects
(`echo gh pr merge 1 | { sh; } <<<'echo hi'` counts as the merge), and a
command inside the body starts with its own redirect list, so its
here-string or here-document replaces what the body inherits, as in bash:
`ls | while read f; do sh <<<'echo ok'; done` reads only the here-string and
gets nothing. When one of the inputs is text the gate can't read, the
line is unresolved and counts as what the other inputs hold as well:
`echo gh pr merge 1 | tee >(sh) < x` is refused in a session no dispatch
started, as the merge's pipe form is. Only a redirect on standard input
counts: one with no number, or with a number whose value is 0 (`0`, `00`,
`000`). A number of two or more digits is standard input too everywhere but
text bash itself parses: zsh, dash, ash, posh and mksh take one digit before
a redirect and read `10<<<x` as the word `10` and a here-string on standard
input. The word is one of the command's, in its place among them, so
`cat 10<<<'echo hi' | sh` is `cat 10 <<<'echo hi' | sh` there: cat prints
the file `10`, which the gate can't read, and the line is unresolved, while
`sh 10<<<'echo hi'` runs the file `10` and reads none, as `sh 10` does. With
no other word the number is the command: `10<<<'gh pr merge 1'` calls `10`,
so after `10() { sh; }` it counts as the merge there, as
`10() { sh; }; 10 <<<'gh pr merge 1'` does, and with no such function it reads
none. A group's or loop's redirects stay redirects: `{ ls; } 10>&1` reads
none. So it
counts in the zsh reading of the line and in text zsh runs. In text sh, dash,
ash, posh, ksh, mksh or yash runs, and in text a shell the gate can't name
runs, it counts as both: the line is read as bash reads it, with the input
the command had and that redirect's text joined, and as dash reads it, with
the word, since sh is bash on some hosts and dash on others.
`sh -c "sh -s 10<<EOF ..."` and `echo .. | dash` holding `sh -s 10<<EOF`
read the here-document, `sh -c "echo gh pr merge 1 | sh -s 10<<<'echo hi'"`
still counts as the merge, and `sh -c "echo safe | cat 10<<<'gh pr merge 1'
| sh"` counts as the merge and as unresolved. The same holds for output: in
those readings `echo hi 02> f` is `echo hi 02 > f`, on standard output. A
number counts by its value on standard output as it does on input, so
`01>`, `001>`, `01>>` and `01>|` are `1>`, and `echo gh pr merge 1 01> >(sh)`
counts as the merge. A here-string, here-document
or file on another descriptor (`3<<<x`, `4<<EOF`, `{fd}< x`, and `10<<<x` in
the bash reading of the line and in `bash -c`'s text) isn't what the command
reads, so `cat <<<'gh pr merge 1' 3<<<x | sh` still counts as the merge, and
`tee >(sh) 3< x` reads nothing. A shell or interpreter that reads that
descriptor through `<&3` or `/dev/fd/3` is unresolved; xargs doesn't check
the paths in text it reads that way.

A bare `exec` with an input redirect on standard input makes that redirect
the shell's own input, so the commands after it read it as they would
their own redirect: `exec <<<'gh pr merge 1'; sh` counts as the merge, and
`exec < x; sh`, `exec <&3; sh` and `exec 0< /dev/stdin; sh` are unresolved,
as `sh < x` is. That holds for the rest of the list the `exec` is in, in a
group, a function body or `-c` text as well as on the line, and after a
group, branch, loop, `&&` or `||` list, function call or `eval` that runs
it, since those run in the same shell: `{ exec < x; }; sh` and
`f() { exec < x; }; f; sh` are unresolved too, `\exec` and `exec --` are the
same builtin, and a loop whose body runs one reads text the gate can't know
from its second round. Almost any redirect may fail, on any descriptor, and
bash outside POSIX mode then skips the whole `exec`. Opening a file, even
`/dev/null`, needs a free descriptor, which `ulimit -n` can leave none of.
A here-string or here-document is a temporary file under bash 3.2, under
any bash for a document past the pipe buffer, and under zsh, so it fails
when `TMPDIR` can't be written, and the line can set `TMPDIR`. Duplicating
a descriptor fails when it isn't open. A named descriptor (`{fd}<&-`,
`{UID}< /dev/null`) fails when the name is readonly, as `UID` and
`BASH_VERSINFO` are, or, on a close, when its value isn't a number. A
descriptor of two or more digits may be past the limit. An `exec` in a
body may not run at all. So the commands then read the input they had as
well: `echo gh pr merge 1 | { exec < x; sh; }` is refused in a session no
dispatch started, and so are
`echo gh pr merge 1 | { exec 3< /nonexistent <<<'echo hi'; sh; }`,
`echo gh pr merge 1 | { exec <<<'echo hi'; sh; }`,
`echo gh pr merge 1 | { exec < /dev/null; sh; }` and
`echo gh pr merge 1 | { exec {fd}<&- <<<'echo hi'; sh; }`. Only when every
redirect of the `exec`'s is a close (`<&-`, `3>&-`) on the default
descriptor or one of 0 to 9 can't it fail, so
`echo gh pr merge 1 | { exec <&-; sh; }` reads nothing. With nothing fed
in, an `exec` on `/dev/null` or a here-string is still read for its own
text: `exec < /dev/null; sh` and `N=/dev/null; exec < "$N"; sh` read
nothing, and `exec <<<'echo hi'; sh` reads only the here-string. An `exec`
in a subshell, a substitution or the background stays in its own process,
so `(exec < x); sh` and `exec < x & sh` get nothing, and so do an `exec` on
another descriptor (`exec 3< x`, `exec {fd}< x`, and `exec 10< x`, which
opens descriptor 10 in bash and runs a command named `10` in zsh and dash)
and an output-only one (`exec > out.txt; sh`).

Under zsh, a glob word whose qualifier runs code, `e:code:` or `+function`,
is unresolved: the code reads the command's standard input, and it can set
`reply` to replace the word's matches with any words. So
`ls -d [!.]*(e:'sh':) "$X"` and `ls [!.]*(e:x:)` are refused or asked like
any unresolved line. Code the gate can read is still read as shell text, so
`ls *(e:'gh pr merge 1':)` counts as the merge as well; because the
unresolved operation stays, a grant for the merge doesn't lift that line,
and the way out is to run the command directly. Every line zsh can parse is
read with zsh's grammar, whichever shell the hook names, so this holds under
bash too. Qualifiers that run nothing, such as `(.)`, `(/)` or `(om[1,3])`,
change nothing.

### Protected paths

A write to the gate's own surface is `gate-write`, denied to every session,
bound or not, with one exception: a write under a repository's own `.niwa/`
that a `writes` entry of a role the session holds names (see [Letting a role
write under a repository's
`.niwa`](#letting-a-role-write-under-a-repositorys-niwa)). The session's
binding is read only for a write such an entry could lift. The surface is
matched by pattern, so no repo, worktree or instance is missed:

- any `.claude/settings*.json`, Claude Code's `remote-settings.json` beside
  them, and anything under a `.claude/hooks/`,
  `.claude/skills/`, `.claude/commands/` or `.claude/agents/` directory, under
  the workspace root or Claude Code's user directory (`~/.claude/`, or
  `CLAUDE_CONFIG_DIR`), `~/.claude.json` and the `.claude.json` in
  `CLAUDE_CONFIG_DIR`, every `.mcp.json`, and the plugin cache under
  `~/.claude/plugins/`;
- every `.niwa/` directory under the workspace root, except the checkouts
  under `.niwa/worktrees/` and the briefs under `.niwa/dispatch-briefs/`,
  every `.niwa-launch/` directory, every `.niwa-lineage-authority/`
  directory (where the workspace root keeps the copy of each dispatch's
  launch record: `check` and the gate decide a bound session from it, and
  `niwa resume` and `niwa reset` restore it, so a session can't add a role
  to either), every `.niwa-lineage/` directory (the workspace root's lineage
  store, which `niwa stop`, `niwa cleanup` and `niwa retire` walk the
  dispatch subtree from and the grant resolver reads, so a session can't
  rewrite an entry to move another dispatch's sessions into its own subtree;
  niwa writes the entries itself), `~/.niwa/` (the verdict log included),
  `~/.config/niwa/` and, when `XDG_CONFIG_HOME` puts the machine config
  elsewhere, `$XDG_CONFIG_HOME/niwa/` too, and `.config/niwa/` under the
  account's home from the user database when the hook's `HOME` differs;
- the niwa binary the hook resolves and any file named `niwa` in a directory
  on the hook's `PATH`;
- git's and gh's configuration and hooks (`.git/config` and `.git/hooks/` in
  any repo, `~/.gitconfig`, `~/.config/git/`, `~/.config/gh/`), Claude Code's
  shell snapshots, its `session-env/` directory (the `*.sh` files it sources
  before each Bash command, so a write there would change how a later
  command runs after the gate decided it), Claude Code's per-process session
  records (`sessions/`, which niwa places a caller by; this and
  `session-env/` are guarded under `~/.claude/`, `CLAUDE_CONFIG_DIR` and the
  account home's `.claude/`) and the shell startup files;
- GNU parallel's configuration, since parallel puts the words there that
  aren't options before the command it runs, and an `-I` or `--rpl` there
  rewrites the command's words: `/etc/parallel/`, `~/.parallel/` (its `config` and the
  profiles `-J` names), `~/.parallelrc` and `~/.config/parallel/`, each
  under the hook's `HOME` and the account home, `$XDG_CONFIG_HOME/parallel/`,
  `/parallel/` (where parallel looks when `XDG_CONFIG_HOME` is unset), and,
  when the hook's environment sets them, `$PARALLEL_HOME/` and each
  `$XDG_CONFIG_DIRS` entry's `parallel/`. The `will-cite` marker directly
  inside one of these directories isn't protected, and neither are
  `~/.parallel/tmp/` and `~/.parallel/semaphores/` with all they hold, where
  parallel keeps its own working files; a link or a `..` that leads out of
  them is judged by where it leads. A repo's own `.parallel/`,
  `.parallelrc` or `.config/parallel/` isn't either, since parallel doesn't
  read it; those names are protected only in a relative path whose directory
  the gate can't tell, which could be the home directory.

GNU parallel's configuration is a person's to change, from a terminal outside
any agent session. The one exception is its configuration under the hook's
home (`~/.parallel/`, `~/.config/parallel/` and `~/.parallelrc`), which a
base role's `~/` writes entry lifts (see
[Letting a role write a tool's configuration under home](#letting-a-role-write-a-tools-configuration-under-home));
the refusal there names that entry or the key. Anywhere else the refusal says
nothing lifts it, instead of naming the gate's own files, and says to write
the full path of a target that isn't parallel's configuration, since a
relative path the gate can't place is matched by name. `niwa gate explain`
shows the operation's reason as `parallel-config`. The `PARALLEL_HOME`, `XDG_CONFIG_HOME` and
`XDG_CONFIG_DIRS` directories come from the environment the hook itself runs
with, which is the session's. A value that a later command sets for itself and the hook
never sees names a directory this list doesn't hold.

The paths under home come from the hook's `HOME` and the account's home in
the user database. When neither can be read, the gate can't place them, so a
write to any path named like them (a `.parallel` or `.config/parallel`
directory or what's in one, or a `.parallelrc`) is unresolved, through Bash
or an edit tool, with the reason `home-unread` and a hint to set `HOME` in
the session's launch environment (the session can't set it for itself). As
for any unresolved operation, a dispatched session is refused and one no
dispatch started is asked. Parallel's `will-cite` marker and its working
directories stay free.

To know which files a settings file links to, or shares its contents with
through a hard link, the gate lists the `.claude` folders of the instance and
the workspace root and Claude Code's user directory. A folder that isn't there
has no settings files. While one can't be listed, for example for its
permissions, the gate can't tell, so it refuses two kinds of write that it
otherwise lets through: one to a file with a second name (a hard link), with
the reason `link-unread`, and, when it is the instance's or the workspace
root's folder, one to any file with a settings file's name, such as
`.vscode/settings.json`, with the reason `settings-unread`. A few refusals then
still call such a path protected, although the gate only can't tell. Making the
folder readable again ends both.

`.niwa/dispatch-briefs/` holds the briefs `/dispatch` writes and the job
descriptions standing sessions keep current. Nothing the gate trusts reads
them, so a session may write them. The directory itself, and everything else
under `.niwa/` (`workspace.toml`, `instance.json`, `authority.json` and the
rest), stays protected, as does a brief that's a symlink to one of those
files or a hard link to `workspace.toml` or `authority.json`, and a `.claude`
or `.git` directory under it.

A write under `~/.niwa/wake/` (the wake pass's switch `on`, its records under
`sessions/` and the `needed` stamp) is `gate-write` like the rest of
`~/.niwa/`, but its reason names the wake pass's files rather than the gate's
own, and `niwa gate explain` shows the operation's reason as `wake-files`.
Only niwa writes them: a session that could write the switch would turn the
wake pass on without the person's confirmation, and one that could write a
record could mark a wait woken or held.

A write under Claude Code's `session-env/` or `sessions/` directory (under
`~/.claude/`, `CLAUDE_CONFIG_DIR` or the account home's `.claude/`) is
`gate-write` too, but neither directory is the gate's, so its reason says
what the file is: the scripts Claude Code sources before each Bash command,
or the per-process session records niwa reads to place a caller. `niwa gate
explain` shows the operation's reason as `session-env` or `session-records`.
Only Claude Code writes them, and no role lifts a write there. A glob target
gets the same reason when every match lies in one of the two directories
(`rm -f ~/.claude/sessions/*.json`). If any match lies outside that one
directory, whether in the other one or anywhere else, it keeps the gate's own
reason, and a glob past the glob limit gets the gate's reason for a glob past
the expansion bounds. Interpreter code naming one of
these paths keeps its own reason. Making a directory there (`mkdir`,
`mkdir -p`) is allowed, as `mkdir` is everywhere: an empty directory holds no
script to source and no record to read, a write into it is refused on its own,
and refusing the `mkdir` would need a lift that nothing else here has. A
target in a folder known only at run time (`> "$D/x.sh"`) isn't seen here
either, as for every protected path.

For one of Claude Code's settings files or niwa's
`.niwa/launch-settings.json`, the reason names a read that leaves out `env`,
which can hold secrets: `jq keys <file>` lists the keys, and
`jq '.<key>' <file>` prints one plain key. For an `.mcp.json` it names the two
reads that print names only. The gate refuses every other read of these files
(see [Reads of files that can hold a
secret](#reads-of-files-that-can-hold-a-secret)). Some other protected files
can hold a secret too, and for those the reason says to read only the key you
need: `config.toml` and `provider-auth.toml` in niwa's config directory,
Claude Code's `.claude.json`, and gh's configuration directory
`~/.config/gh`. For a glob the reason follows the one match it names, whatever
else matches. Interpreter code that names one of these files gets the same
advice. `niwa gate explain` shows the operation's reason as `settings-file`,
`servers-file` or `secrets-file`.

Removing, renaming or replacing a directory that holds any protected path
counts as a write to that path. Removing a name with `rm`, `rmdir` or `unlink` takes the
name and leaves what it leads to alone, so a symbolic link or a hard link to
a protected file, or a link to a protected directory, can be removed:
`rm -f build/cl` where `build/cl` is a link to `.claude`, or `rm -f backup.json`
where it is a hard link to `.niwa/authority.json`. The directories on the way
are resolved, links included, since `rm` follows them, and the name is still
judged as written, so a link named `.claude` stays protected. A path ending
in `/` or `/.`, or with a glob other than a whole `**` before its last name
(`rm -rf build/*/cl`), is read through every link as before (`rm -rf build/cl/` removes what `.claude` holds), and so is
any other write to a link's name (`echo x > build/link.json`, `cp`, `mv`, or
`ln -sf` over it). A removal is read by name only on a line whose `rm` is
the system's and which can't make the link it removes: every command on the
line has to be one niwa knows makes no link and runs nothing else (`rm`,
`rmdir`, `unlink`, `echo`, `cd`, `ls`, `cat`, `mkdir`, `touch`, `test`, `true`,
`set`, `sleep` and a few more, and the wrappers `command`, `env`, `sudo`, `nice`
and `nohup`), named bare or from `/bin`, `/usr/bin`, `/sbin` or `/usr/sbin`,
and the line must define no function or alias, set no `PATH=` word, and write
no `PATH`, zsh `path`, or zsh or bash table of functions, aliases or hashed
commands. On any other line a removal is read through the link as any write
is: `rm() { ...; }; rm build/cl`, `./build/rm build/cl`,
`PATH=./build:$PATH rm build/cl`, and `ln -sfn .claude build/cl; rm build/cl`
are refused. `command rm`, `env rm`, `sudo rm` and `/bin/rm` keep the
by-name reading. The check covers the Edit, Write, MultiEdit and NotebookEdit
tools and, in Bash, redirect targets, the destination of write-capable
commands (`tee`, `cp`, `install`, `ln`, `chmod`, `chown`, `truncate`,
`dd of=`, `sed -i`, `perl -i`) and every operand of `mv`, `rm`, `rmdir`,
`ln`, `link`, `touch` and `shred`, of `gofmt -w`, and of `git rm` unless it
has `--cached` or `-n` (`--dry-run`), which leave the work tree alone; a word
of `gofmt`'s known only at run time may be `-w`, so its literal operands
count then. The same goes for a `cp` that makes links in place of copies:
hard links (`-l` or `l` among combined short options such as `-al`,
`--link` or an abbreviation of it) or symbolic ones (`-s` or `s` among
combined short options such as `-rs`, `--symbolic-link` or an abbreviation
of it down to `--sy`), anywhere before a `--`, or any non-literal argument
before a `--`, which may expand to `-l`. Its new names then lead to its
sources, so `cp -s .claude/settings.json s.json` is refused as
`ln -s .claude/settings.json s.json` is.
`gcp` and `gln`, the names GNU coreutils installs under on macOS, count as
`cp` and `ln`. A sed script's own writes count too, with or without `-i`:
the file after a `w` or `W` command or an `s` command's `w` flag, so
`sed -n 'w .claude/settings.json' x` is refused as the in-place edit is.
GNU sed opens those files as it reads the script, so one ahead of a syntax
error still counts, and in an unquoted script word with a glob the name is
read as that glob. `r` and `R` only read a file. A script read from a file
(`-f`, `--file`) can hold any command, so the line is unresolved with reason
`sed-script-file`, and that includes a harmless `sed -f fix.sed x`. Write the
script on the line with `-e`, or list the file in `[gate.scripts]`: a
`[gate.scripts]` entry lifts running the script and using it as a `sed -f`
script, matched by the same rule, so `sed -f fix.sed x` is decided as
`sh fix.sed` is. A listed script file the line writes is unresolved as the
shell's run of it is, through a directory known only at run time too
(`echo p > "$D"/fix.sed && sed -f "$D"/fix.sed x`). Paths are compared after resolving `..` and every symlink. A
`..` after a link is read both ways, taken off by name and going up from
where the link leads, and either one reaching a protected path is enough.
After a `cd -P` through a link, a glob, or a later `cd ..`, is read by name
only. A protected name at the instance or the workspace root that is itself
a symbolic link protects where it leads as the name is protected, since a
write there writes the name: with `.claude/settings.local.json` a link to
`dot/settings.json`, `echo x > dot/settings.json` is refused, and with
`.claude` a link to `dotclaude`, so are writes to `dotclaude/settings.json`
and under `dotclaude/hooks/`, while `dotclaude/notes.md` stays open as
`.claude/notes.md` is. The names read are `.claude` and its settings files
and `hooks`, `skills`, `commands` and `agents` directories, `.niwa`'s
`authority.json` and `workspace.toml`, `.git`, `.mcp.json`, `.niwa-launch`
and the lineage directories. A link that leads nowhere yet protects the path
it names, which a write through it would create. A protected name that is a
link elsewhere (in a repository's own `.claude`) is followed when it is
written through, but a write to where it leads by another path isn't
compared with it. An existing file with more than one link is also compared by device and
inode against the protected files that exist: the settings files, the instance's
and workspace root's `authority.json` and `workspace.toml`, the niwa
binaries on `PATH` and the files in the protected trees under the home
directory, while those trees hold fewer than 2,000 files and folders, GNU
parallel's counted on their own; and, on a budget of their own (100,000
entries each), the launch record copies under `.niwa-lineage-authority/`
and the lineage entries under `.niwa-lineage/` that have more than one link, so
a workspace with many of them doesn't push the home trees past the bound. Past
either bound niwa can't tell whether a file with more than one link is one of
them, so a write to any such file is refused, with the reason `link-many` for
the protected files and `link-unread` for the copies. Past the bound of 2,000
files and folders, a file that belongs to another user and that you can't write
to, such as a program in `/usr/bin`, isn't refused for this. To write to one
that isn't protected, copy it to a new file with `cp`, remove it with `rm` (by a
path without `..`), `mv` the new file there and run the write again, each as its
own command. This separates the two names, so the other name keeps the old
content. A non-literal target (`> "$F"`) isn't treated as a gate write.

A folder removed as a whole is judged by all it holds. For `rm` with `-r`, and
for a `find` that deletes all it finds (`-delete`, or `-exec rm -r`), the gate
looks all the way through the folder, without following links, and refuses the
command as a `gate-write` when it finds a protected name: `.claude`, `.niwa`, `.niwa-launch`, the lineage
directories, `.mcp.json` or `.git`. In three kinds of place a shorter list counts
from the second level down, since a plain clone in a scratch folder or a build
folder is an everyday thing:

- in the system's temporary folder: `/tmp` and `/var/tmp`, and on macOS
  `/private/tmp` and the user's own folder under `/private/var/folders`. The gate
  doesn't read `TMPDIR`, so a temporary folder anywhere else gets the whole list.
  So does one of these with the workspace, the instance or a home folder in it;
- in the calling session's own scratch folder, for a background session of Claude
  Code: `~/.claude/jobs/<id>/tmp`, where `<id>` is the first eight characters of
  the session's id. Only what lies below it counts, not the folder itself, the job
  folder or another session's. The gate takes the id from the hook's input and the
  home from the system's user database, and reads neither `HOME` nor
  `CLAUDE_CONFIG_DIR` for it. With a link on the way, or an id of another shape, it
  doesn't count. Claude Code is seen to use this name but doesn't document it. If
  the name changes, or the session goes on under another id, folders with a clone
  in them are refused there as anywhere else, and nothing more is let through;
- inside a repository, which is where build tools keep clones of their own. A
  repository that is or holds a home folder, the workspace root or the instance
  doesn't count as one here, nor does one kept at Claude Code's configuration
  folder or its job folders.

The shorter list is: a niwa instance's record (`.niwa/instance.json`); a mount,
or a list of mounts the gate can't read; a worktree of a repository outside the
folder; a repository with a worktree outside it, gone ones left out unless they
are locked; and a submodule. A submodule passes only with the whole clone it
belongs to, or where its git folder lies in the git folder of the repository
around it and, as far as the gate can read the line, nothing else on it removes
or changes that git folder. One the gate can't read is refused. For `git clean`
with `-f` twice a submodule inside a folder it names passes only with its whole
clone.

An `mv` that takes a folder from elsewhere into one of those places, or into a
job folder's `tmp`, is looked at that way too, with the whole list.

The look ends after 300,000 files and folders, or 2 seconds, for the whole line.
A larger folder is refused, and the way on is to remove the folders in it one by
one. Out of time says nothing about the folder, so trying again may help. No
role lifts any of this. A line refused for another reason that no role lifts
isn't looked at further, and keeps that reason.

Two git commands take files git ignores along, and those are judged by what
the folder they cover holds: `git clean` with `-x` or `-X`, unless it is a dry
run (`-n`), and `git stash` with `--all` or `-a`, `push` and `save` included.
`git clean` covers the folder it runs in, or the paths it names; `git stash
--all` covers the whole repository, or the paths `push` names. A file or
folder named by itself (`git clean -fdx build`) is judged as `rm -rf` of it
is. Without a path, or with a pattern, the gate looks all the way through the
folder, without following links, for a file or folder with a protected name
(`.claude`, `.niwa`, `.niwa-launch`, the lineage directories, `.mcp.json`,
`.git`) and for the places niwa keeps its own files, and refuses the command
as a `gate-write` when it finds one. The repository's own `.git` doesn't
count, and a repository inside the folder is passed over unless `git clean`
has two `-f`, which removes it. The names decide, so a tracked `.claude`
counts as an ignored one does, and `-e` changes nothing. A path with a pattern
is looked at from the folder before the first special character (`'build/*'`
is `build`, `'*.log'` the whole folder).

The look ends after 100,000 files and folders, or 300,000 for folders named by
themselves. Both are counted apart from the 300,000 above; the 2 seconds are
shared with it. A larger folder is refused, and so is one the gate can't
read. A line whose loops name more than 256 folders for these commands, or
that names more files than the gate can check in that time, is refused too:
name fewer in each command. When the gate fails while it reads which folders
these commands cover, it refuses the line as not checked in three cases: the
reading had come to one of these commands or to a loop's limit, the words of
one of the line's commands show one, or the line names git and `clean` or
`stash` in a loop, a function or another form that isn't a plain command. git
counts in upper or lower case, and under another name of the same file, also
behind a program such as `env`. Run the line again, and split it if it's
refused again. No role lifts any of this. For `git clean`, name the files or
folders to remove; for `git stash`, use `-u`, or commit. In a function body, or
after a call to one or a sourced file, the folders looked at are the one the
line starts in and those its own `cd`s lead to. A folder or path known only at
run time (`cd "$(mktemp -d)" && git clean -fdx`) isn't looked at.

A target that starts with an unquoted `~` or `~name` is expanded the way the
shell would before the check: `~` to `HOME`, `~+` to `PWD`, and `~name` to
that account's home from the user database, up to the first `/`. The same
goes for a `cd` target, and a bare `cd` moves to `HOME`, so
`cd ~/.claude && echo x > settings.json` is checked as a write to
`~/.claude/settings.json`. `HOME` is the hook's until the command line
assigns, exports, reads, loops over or unsets `HOME`; from then on `~` and
a bare `cd` use the value the line gave it. `PWD` is the directory niwa
follows through the line's `cd`s until the line writes `PWD`. A `HOME=`
prefix on one command changes only that command, as in the shell, except
that `HOME=/x cd` with no directory leaves the directory unknown. A
variable written where niwa doesn't follow the value leaves `HOME` and
`PWD` unknown from then on: `eval` text, a trap handler, a sourced file
(`source f`, `. f`; one that only sets the environment, below, leaves `HOME`
known), and a function body, which runs with the caller's `HOME`
(`HOME=/x f`). A quoted or escaped `~`, or one that isn't the word's
first character, isn't expanded, as in the shell.

A tilde niwa can't expand (`~name` for an account the user database doesn't
know, `~-`, `~1`, a `HOME` that isn't a known absolute path, or a `~+`
after the line wrote `PWD` or lost track of its directory) makes a
write target, a write operand or a `cd` target unresolved, with the reason
`tilde`, except that a `cd ~-` goes back as `cd -` does (below); the same
word anywhere else (`ls ~-`, `cat ~name/x`) is read as
written. So is a write operand with a `~` after `NAME=` or after a `:` in
the value (`dd of=~/x`), which bash expands and zsh doesn't. Release builds
look accounts up in `/etc/passwd` only, so an account known only to a
directory service counts as unknown. Write the path out to get past either.

A plain `$HOME` or `${HOME}`, in double quotes or not, follows two rules:

- It's read as the hook's home only in a path on the line itself: a redirect
  target, an operand a command writes (one a program wrapper such as `env`,
  `sudo`, `nohup` or `nice`, or `find`, `fd` or `xargs`, runs included), and the
  directory of a `cd`, `pushd`, `env -C` or `sudo -D`, and a word bound to
  a positional parameter (`f "$HOME"/x`, `sh -c '...' sh "$HOME"/x`, `set --
  "$HOME"/x`). So `echo x >
  "$HOME/.claude/settings.json"`, `cd $HOME/.claude && echo x >
  settings.json`, `sudo rm -f "$HOME"/.claude/settings.json` and `find . -name
  x -exec rm -f "$HOME"/.claude/settings.json \;` are denied as their `~`
  spellings are. In text
  a shell or another program runs (`eval`, `bash -c`, a pipe into a shell,
  `GIT_SSH_COMMAND`, `EDITOR`, a trap handler, a function body, `ssh`), it
  stays a variable niwa doesn't know.
- Once the line may have changed `HOME`, in any way niwa sees, `$HOME` is
  read as any other variable is, and a path with one is never refused for
  it: `export HOME=$(mktemp -d) && cd "$HOME" && git init` gets no verdict.

A write to a protected path that reaches `$HOME` any other way isn't seen.
Some examples, not a full list:

- a write after the line may have changed `HOME` to a value niwa doesn't
  know, or under a `HOME=` prefix on the same command;
- one inside text a shell runs;
- one through another variable set from `$HOME`;
- one whose target is a variable, after a `cd` to a `$HOME` directory;
- one in an alias.

A plain `$PWD` or `${PWD}`, in double quotes or not, is read as the
directory the line is in, where niwa follows it, in a redirect target, an
operand a command writes, an operand of a command a program wrapper such as
`env`, `sudo`, `nohup` or `nice`, or `find`, `fd` or `xargs`, runs, the
directory a `cd`, `chdir`, `pushd`, `env -C` or `sudo -D` moves to, and a
word a function the line defines, a shell's `-c` text or `set` binds to a
positional parameter, and nowhere else. So `rm -f "$PWD"/.claude/settings.json`
and `echo x > "${PWD}/.niwa/authority.json"` are denied as the same paths
written out are, and `rm -f $PWD/.claude/*/*/*.sh` is expanded as the
written-out glob is. The shell fills in `$PWD` before the wrapper runs, so
`env rm -f "$PWD/.claude/settings.json"` and `sudo rm -rf "$PWD"` are denied
as their bare forms are, `xargs rm -f "$PWD"/.claude/settings.json` and
`find . -exec rm -f "$PWD"/.claude/settings.json \;` as the same lines with the
path written out are, and `cd "$PWD"/.claude && rm -f settings.json` and
`env -C "$PWD"/.claude rm -f settings.json` as `cd .claude && rm -f
settings.json` is. `$(pwd)` isn't read this way: a line
may define a `pwd` function that prints something else, so after
`cd "$(pwd)"/x` niwa doesn't know the directory, as after any `cd` to a value
known only at run time. It's read under the rule `~+` follows, and only while
nothing since the last `cd` niwa followed (a sourced file, `eval` text that
changes directory, a trap handler) may have moved the shell. A `PWD=` prefix
on the same command
doesn't change it: the shell expands the command's words before the prefix
takes effect, so `PWD=/tmp rm -f "$PWD"/.claude/settings.json` removes the
line's own file and is denied as that path. With no command name it's the
other way round: bash makes the assignments before it opens the redirects, so
`PWD=.claude > "$PWD"/settings.json` writes `.claude/settings.json` and is
denied as that path. zsh's manual doesn't give the order, so niwa checks the
target read with the value before the assignment too.

Where niwa doesn't follow the directory, `$PWD` is read as the relative path
at the same point: `"$PWD"/rest` and `${PWD}/rest` as `rest`, and `"$PWD"`
alone as `.`. That holds in a function body and a trap handler, after a `cd`,
a sourced file or a function call niwa can't follow, after a `cd -` with no
move of the line's to undo, and in text `eval` or a shell runs. The line then
usually gets the verdict the same line with the relative path written out
gets, whatever niwa's reading of a relative path there is: `source x.sh; rm
-f "$PWD"/main.go` is refused as `source x.sh; rm -f main.go` is, and
`bash -c 'rm -f "$PWD"/.claude/settings.json'` is denied as the written-out
form is. Only a word that starts with `$PWD`, alone or before a `/`, is read
this way.

After a `PWD=` assignment, `$PWD` is the value assigned, as for any variable,
and one niwa doesn't know (`PWD=$Y`, `read PWD`) leaves `$PWD` unknown.
`declare`, `typeset`, `export` and `readonly` with a value assign it the same
way, and `export PWD` or `readonly PWD` with no value leaves `$PWD` as the
directory. A `cd`, `pushd` or `popd` sets `PWD` to the directory it moves to,
so after an assigned value `$PWD` is read as the directory again for the rest
of the `&&` list of simple commands the move is on (`PWD=$Y; cd repo && rm -f
"$PWD"/main.go` is read as `cd repo && rm -f main.go`). After a `;`, once the
list ends, or in a list holding a pipeline, the move may have failed and left
the value as it was. So may a `cd ""`, and a move on a line that defines a
function named `cd`, `chdir`, `pushd` or `popd`, before the move or after
it: the function runs in place of the builtin and may not move. In zsh any
keyed write to the `functions` hash (`functions[cd]=:`, `functions+=(cd
:)`) counts as such a definition, whatever its key. `builtin cd`
still sets `PWD`, and so does `command cd` in bash. Once `PWD` is made
read-only, a move doesn't change it, and `$PWD` after a move is unknown. A
`PWD=` prefix on a call to a function the line defines counts as an
assignment, since it may outlast the call, and so does a call to any of the
line's functions once one of their bodies assigns `PWD`. `${PWD}x`, `x$PWD`,
`${PWD%/*}` and `$(pwd)` stay words niwa doesn't know, and so does `$OLDPWD`
everywhere. A function body is read where it's defined, so one defined before
a `PWD=$Y` and called after it still reads `$PWD` as the relative path, which
refuses at least what an unknown value would. Where niwa reads `$PWD` as the
directory, a role's `writes` entry doesn't lift the write, since it isn't one
fixed word: write the path out, relative or in full, to have the entry lift
it.

The gate expands a glob a command writes through and checks each match, up to
1,000 matches and 10,000 directory entries. Only what the whole pattern
matches counts toward the 1,000, not the directories a `*` or `**` passes on
to the next component, and a directory the pattern reads twice counts its
entries once. A name with no glob in it, after a component that has one,
matches only where it exists, as both shells read it, so
`rm -rf **/node_modules` in a checkout doesn't count a
`.git/hooks/node_modules` that isn't there. When nothing matches, the
pattern as written is checked, as the shell passes it on: `touch
*/.git/hooks/post-merge` is still refused. The expansion reads the tree as it
is when the gate judges the line, so it doesn't see a file an earlier command
on the same line would make. Making a protected path takes a write the gate
checks on its own. A redirect's glob target
(`> ~/.claude/settings.jso?`, `>> .niwa/*.json`) is expanded the same way as
a glob operand of `tee` or `rm`, since the shell writes the file the pattern
expands to, and it gets the same verdict and reason the `tee` form of the
same glob gets. So does a glob file operand of an in-place edit: `sed -i`
(and BSD sed's `-I`), `perl -i`, `ruby -i`, `gawk -i inplace` and
`gofmt -w`, so `sed -i s/a/b/ .claude/settings.js*` is refused. A glob in
the edit's script or program place counts too, since its expansion may be
the script and the files after it. So does an `rsync` destination that is a
glob (`rsync x .claude/**`), a lone glob operand, whose last word is
written, a glob source `--remove-source-files` deletes, and a glob after an
option or run-time word that could make it the destination. A glob source
rsync only reads (`rsync -a .claude/* /tmp/backup/`) doesn't count. With
`$HOME`, an rsync or in-place edit glob is expanded under the `$HOME` rules
below. A glob past that is refused, since
a protected path may be among the rest, and its reason says the glob
matches more than the gate can check. Only a removal through one can be lifted, by a role's
`glob_writes` entry (see "Letting a role remove through a glob past the
bounds"). One that only `$HOME` places
(`rm -rf "$HOME/cache/"*`, or `cd "$HOME/cache" && rm -f *.o`) is refused past
the limit only when the directory its first glob character is in is a
protected path, is under one, directly holds one, or is above one of the
gate's own fixed paths, or when a component after the glob could be a
protected name: written out (`rm -rf "$HOME/cache/"*/.git`,
`rm -f "$HOME/src/"**/.claude/settings.json`) or as a pattern that could
match one (`"$HOME/src/"**/.c*/settings.json`, `**/.g?t/config`, `**/.*`),
however deep the file sits. Past the limit it reads a pattern as the shells
do by default, so only a component starting with a dot reaches a dot name,
and `*` or `**` alone doesn't stand for `.git` or `.niwa`:
`rm -rf "$HOME/src/"**/cache` reads none there. A redirect to such a glob
(`echo x > "$HOME/src/"*/.git/hooks/pre-commit`) is expanded and checked as
the `tee` form is. A glob written with `~` or in full is refused past the
limit wherever it is.

A `**` that is a whole component of a glob a command writes through reaches
any run of directories below it, none included, as zsh reads it and bash
does with `globstar` set. The gate can't tell whether `globstar` is set, so
it reads `**` that way under both shells, and `rm -f .claude/**/*.sh` is
refused as `rm -f .claude/hooks/pre_tool_use/gate-online.sh` is. A trailing
`**` also reaches every file below, as bash's `globstar` does. Every entry
directly in the directory counts, as `*` matches it. Below that the walk goes
only through real directories and never down a link, as neither shell's
`**` follows one, but a link it passes counts as a match and is opened for
the next component, as bash's `globstar` does: with `build/a/cl` a link to
`.claude`, `rm -rf build/**/hooks` is refused as `rm -rf build/a/cl/hooks`
is. zsh's `***/` goes down a link to a directory as into a directory, at
every level, so `rm -rf build/***/hooks` reaches the same hooks and any
below a link further down. Each link is followed once, but a directory
reached through more than one followed link is read again under each path,
as the shell reads it, within the entries bound. bash reads `***` as `*`,
which that reading covers. The walk counts against the same 1,000 matches and 10,000
entries, so a `**` over a large tree (`rm -rf node_modules/**/cache` in a
big dependency tree) is refused past the limit as a wide one-level glob is.
Write the depth out, or name the directories, to keep the expansion inside
it, or list the tree in a role's `glob_writes`. A `**` past the limit is never read more narrowly than the same pattern
with each `**` as a single `*`: where that stays inside the limit, its
matches count, so `rm -f "$HOME/proj/"**/.c*/settings.json` over a large
tree is refused when a `.claude/settings.json` sits one level down. A `**`
inside a component (`a**b`) is a plain `*`.

Brackets match as bash reads them: `[!z]` is negated as `[^z]` is, so
`rm -f .niwa/[!z]uthority.json` is refused, while a quoted or escaped `!` or
`^` (`[\!s]`, `["!"s]`) is a member, so `rm -f .claude/[\!s]ettings.json` is
refused too. A quoted `*`, `?` or `[` matches only itself. A bracket holding a
POSIX class (`[[:alpha:]]`), an equivalence class or a collating symbol
matches any one character, which is wider than bash, so a line naming an
ordinary file next to a protected one can be refused; a `[:` with no closing
`:]` is an ordinary member. A negated bracket holding a letter or any range,
a range of digits (`[!0-9]`) included, also matches any one character: bash
matches it against the name's own case, so `[!S]` matches the `s` in
`settings.json`, but the gate compares names with case folded and can't tell
`[!S]` from `[!s]`, and it doesn't look inside a range. So
`rm -f .claude/[!s]ettings.json` is refused. A negated bracket of other
characters, such as `[!.]`, is matched exactly. A glob command word, and a
glob `gh api` endpoint, is matched against gated programs, shells, scripts
and command rules the same way, so `cu[!x]l` could be `curl` and `g[!I]t`
could be `git`. A glob with no match is left as written by bash, and a write
makes a file of that name, so the pattern itself is checked
as a path: `tee .niwa/zz*` is refused as `tee .niwa/zz` is, and so is
`rm -f .git/hooks/*.sample` once no sample is left. A glob is never lifted by
a role's `writes` entry, matched or not; name the files.

A group in a glob is matched as a star: bash's extended globs (`?(x)`,
`*(x)`, `+(x)`, `@(x)`, `!(x)`), a zsh group (`(a|b)`), and a trailing zsh
qualifier list (`(.)`, `(N)`, `(om[1,3])`). Within one path component a star
matches all the group could. So `gi?(.)` and `gi@(t)` could be `git`,
`./merge-exec.s*(.)` could be the listed script, and
`rm -f .claude/settings.jso?(N)` and `rm -f .claude/settings@(.json)` are
refused as the write to `.claude/settings.json` is. A qualifier list is
matched as a star rather than dropped: with zsh's default options it only
filters what the pattern before it matches, but under `NO_BARE_GLOB_QUAL`,
`KSH_GLOB` or sh emulation the same parentheses are a group, and
`GH_TOK(EN)` names `GH_TOKEN`. The star is wider than either shell, so a line
can be refused when its pattern could reach a gated name only through it:
`./run(.)` could be `run0`, and `rm .claude/setting?(.).json` is refused,
though neither shell would match `settings.json` with it. A glob command word
that could be a gated program could also be an unlisted one, so its words
are also read as an unknown command's are: `./merge-exec.s* pr merge 1` could
be the merge.

zsh's `EXTENDED_GLOB` operators, which a user's startup files may turn on,
are read the same way in the zsh reading of a line, each as a wildcard that
matches all it could. `^x` (anything but `x`) and the rest of its path
component are a star, so `rm -f .claude/^x` is refused as the write to
`.claude/settings.json` is, and `gi^x` could be `git`. `x~y` (`x` but not
`y`) is matched as `x`, so `rm -f .claude/settings.json~x` names
`.claude/settings.json`. `x#` and `x##` make the piece before them a star
(`settings.jso#n`), and `(*/)#`, any run of directories, is matched as `**/`,
as zsh's manual defines it. A globbing flag that changes what matches, such as
`(#i)` or `(#a1)`, makes the rest of the word a star in each path component:
`.claude/(#a1)settingz.json` is `.claude/*`. `(#cN,M)` repeats the piece
before it, as `#` does, and the flags that only capture or anchor are
dropped.

A word that is a glob only through these operators, such as `HEAD~1`,
`HEAD^`, `merge~x` or `out/{#}`, is read two ways. As an operand it is the
literal word it is with the option off, so `git push origin HEAD~1:main`,
`git rebase -i HEAD~3` and `parallel cp x out/{#} ::: a` read as the quoted
forms do. With the option on, zsh expands such a word to the files it matches,
and one that matches none either stops the command (`NOMATCH`, the default) or
is left as typed (`NO_NOMATCH`), so it never becomes another word unless a
file under that name exists. Two places also read the pattern. A program or
script name could be any program it reaches, so `gi^x push --force origin
main` is unresolved where the `git` line is the force push, and `git~x` is
read as `git`. A write target is also written through the pattern, expanded
against the session's directory the way a glob target is: `cp x
.claude/settings.json~bak` is refused as the write to `.claude/settings.json`
when that file exists, and `cp x repo/notes.txt~bak` names only the literal
file when `repo/notes.txt` doesn't. An editor's backup name reads the same
way: `rm -f .claude/settings.json~` is refused when `.claude/settings.json`
exists, since with the option on `settings.json~` matches that file. Quoting
the name (`rm -f '.claude/settings.json~'`) lifts it. The same goes for a
backup-name glob in a directory that holds `.claude` or `.niwa`: with the
option on, `*~` is `*`, so `rm -f *~`, `rm -f **/*~`, `rm -f *#`, `rm -f
^*.go`, `cp x *~` and `echo x > *~` reach the gate's own files and are refused
as `rm -f *` is. Escaping or quoting the operator (`rm -f *\~`, `rm -f '*~'`)
leaves a pattern that matches backup names only, and lifts it. A `^` that starts a path component
(`.claude/^x`), or an operator in a word that already holds `*`, `?` or `[`,
makes the word a glob in every place, as before.

An operand that a file under the exact name would turn into another word is
read through that file. When the directory the command runs in is known,
the gate expands each such word against it, as it expands a glob write
target, reading the operator as wide as for a write. A word that matches no
file keeps its literal reading. A word that matches is read again with the
names it matched in its place, as zsh runs it with the option set, and the
line gets what both readings give. With a file named `graphql` in the
directory, `gh api grap^x -f query=...` reads as `gh api graphql`, and
a `mergePullRequest` mutation there is refused as the merge. With a file named
`--force`, `git push --forc^x origin HEAD:refs/heads/dev` asks as the force
push. With a file at `repos/o/r/pulls/1/merge`, `gh api -X PUT
repos/o/r/pulls/1/merg^x` is refused as the merge, and with one at
`HEAD:refs/tags/v1`, `git push origin HEAD:refs/ta^x/v1` asks as the tag
push. Without those files the same lines get nothing. `zsh -c` text is read
the same way; `sh -c` and `bash -c` text has no `EXTENDED_GLOB`, so its
words stay literal. Quoting or escaping the operator (`'grap^x'`,
`grap\^x`) keeps a word literal in every reading, and lifts a refusal that
comes from a planted file.

Since the operators are read wide, a word can reach names zsh wouldn't
give it. `x#` (any run of `x`) reads as `*`, so `git push x#` is read
through every name in the directory, and with any file there it is
unresolved where the session holds nothing. `HEAD^` reads as `HEAD*`, so
with files named `HEAD` and `HEAD:refs/tags/v1` it reads as
`git push HEAD HEAD:refs/tags/v1`, a tag push, though zsh wouldn't match
`HEAD` itself. A match also ignores case, whatever the file system does,
so `head^` is read through a file named `HEAD` on a file system that tells
them apart.
zsh's own expansions are refused too: with a file named `main`,
`git push origin main~:refs/heads/dev` is `git push origin main`, which is
unresolved. Quote the operator (`'x#'`, `'HEAD^'`, `'main~:refs/heads/dev'`)
or escape it (`HEAD\^`) to lift any of these.

The expansion has limits, and they hold for the whole line, not for each
word. A line has at most 64 distinct such words, a word counted once for
each directory it's read in, so 33 words before a `cd` and the same 33
after it count as 66. Each directory is read once however many words read
it, the entries read across the line count against `MaxGlobEntries`, and
each word's names against `MaxGlobMatches`. The work of all the words
together has one budget: each name a word tests costs one, a long name
tested by a long pattern costs about the two lengths multiplied and divided
by 256, and opening a directory costs a hundred. That's 20,000 in all, such
as 64 short words over a directory of 300 names, two over one of 9,000,
about 200 directories opened, or about 70 names of 253 bytes tested by a
pattern with 250 bytes after a star. Past any of these the line is
unresolved with the reason `limit`, whether or not anything matches, so
`ls q1^x q2^x ...` with 65 different words is refused, and so is a line of
64 such words in a directory of 9,000 files. Quote the operators or split
the line to lift it. A word is read only where the directory is known, so a word in
a function body, or after a call to a function, a sourced file or a `cd` to
a directory known only at run time, keeps its literal reading: `f() { git
push --forc^x origin x; }; f` gets nothing even with `--force` planted. A
file that appears between the gate's check and the shell's expansion is out
of reach, as it is for a glob write. The gate's own expansion reads `(*/)#`
as `**/`, which walks every level of the tree within the bounds above.

A sourced file (`source f`, `. f`, standard input included) runs in the
same shell and may change directory, so after one a relative write target
or write operand is unresolved, with the reason `sourced`:
`source ./setup.sh && cmd > out` is unresolved. A few files only set the
environment, and sourcing one keeps the directory: a path whose last two
parts are `bin/activate` (a Python virtual environment's activate script),
and `~/.cargo/env`, `~/.nvm/nvm.sh`, `~/.sdkman/bin/sdkman-init.sh` and
`~/.ghcup/env`, with `~` the hook's home. Such a file keeps the directory
only in the line's leading segment: every command before it on the line is
a `cd`, `pushd` or `popd` whose words are all literal, quoted or not, or
another such source, each a plain command with no assignment or redirection,
joined by
`;`, `&&` or `||`. So `. ./venv/bin/activate && pip freeze >
requirements.txt`, `cd x && . venv/bin/activate && make > log` and
`. ~/.nvm/nvm.sh && nvm use && npm ci > log` are checked as usual. Anything
else before it (a command that writes, a redirection, an assignment, a
function definition or call, another program, or a compound command such
as `if`, `{ }`, a loop or a pipeline) leaves the source unresolved, since
the gate doesn't follow what that command may have written to the file: `rm
-rf venv && python3 -m venv venv && . venv/bin/activate && make > log` is
unresolved, and the hint says to run what comes before the source as a
separate Bash call. The same holds for a source in the text a command runs
(`sh -c '. venv/bin/activate; ...'`). A name with a `..` part keeps nothing,
since the part before it may be a link, and names compare case-folded, as
on a case-folding file system. Such a file sets the environment but not
`HOME`, so `~` and `$HOME` stay known after it: `. ~/.cargo/env && .
~/.nvm/nvm.sh && make > log` is checked as usual. Its name may start with a
plain `$HOME` in place of `~` (`. "$HOME/.cargo/env"`), but a `cd "$HOME/x"`
before it ends the leading segment, as any variable does. Any other sourced
file may set `HOME`, and neither is known after one. The base config can
list more:

```toml
[gate]
sourced_keeps_dir = ["/opt/tools/env.sh", "~/.config/dev-env.sh"]
```

Each entry is an absolute path, a `~/` path under the hook's home, or a
path relative to the root of the git repository holding the command's
starting directory, such as `.env` or `scripts/env.sh`, written out with no
glob, no variable and no `.` or `..` part. A sourced file matches an entry
when its name, read from the line's directory when it's relative, is the
same path, so with `.env` listed, `source .env; echo x > notes.txt` is
checked as usual only where the line's directory is the repository's root;
from `sub/`, `source ../.env` has a `..` part and `source .env` names
`sub/.env`, and neither matches. A listed file is also trusted not to change
`HOME`, so don't list one that does.
A listed file keeps the directory only in the leading segment too, so `set
-a; source .env; set +a; echo x > notes.txt` is unresolved. Outside a
repository a relative entry matches nothing. An overlay can't set the key:
its list is ignored with a warning, since it only ever lifts.

Eval text, a trap handler, alias text, a pipeline's last command (zsh runs
it in the current shell) and a call to a function the line defines also
run in the same shell. When that text changes directory, the later
relative write target is unresolved with the reason `moved-dir`, and when
it sources a file, with `sourced`. A function counts through every
function the line defines that its body calls, at any depth, wherever on
the line they are defined. A `cd` to an absolute directory or a known home
clears either state. Eval text niwa reads in full that neither changes
directory nor sources a file keeps the directory: `eval x; rm -f
.claude/settings.json` is checked as `x; rm -f .claude/settings.json` is.

A write in a `.niwa` directory whose name holds a part the gate can't know in
advance is refused, whatever the part turns out to be: a variable the line
never sets or sets to something the gate can't read (`cp x .niwa/$N`), a
command's output (`echo x > .niwa/$(date +%F)`), a word `read` or `xargs`
takes from its input, or a loop's variable when an item is one of these. It
counts from inside the directory too (`cd .niwa && rm "$N"`). In a `.claude`
directory only a name directly in it counts, and only one that may be a
settings file: `cp x .claude/$N` is refused, while `.claude/$N.md`,
`.claude/rules/$N` and `.claude/skills/$N/SKILL.md` aren't. The rule is
`gate-write`, no role lifts it, and the reason says what to do: write each file
name in full.

Two directories of a `.niwa` directory are left out, `worktrees` and
`dispatch-briefs`: a write to a checkout's own file (`cp x
.niwa/worktrees/repo-x/src/$N`, or `cp x src/$N` in that checkout) keeps its
answer. A `.niwa` or `.claude` directory in the checkout counts as any other.
A name known only at run time directly in the home directory (`~/$N`) isn't
refused.

The check can't see a folder that is known only at run time: `cp x
"$D/authority.json"` and `cp x "$D/.niwa/$N"` keep their answer.

The check has a short time limit and a limit on its work. When it reaches
either, a line that names one of these folders, or runs inside one, is refused
unless it's plainly read-only: nothing but commands such as `cat`, `ls`,
`grep`, `head` and `jq`, with no substitution, function, loop, `if`, subshell,
here-document or assignment and no redirect to a file other than `/dev/null`. A
folder counts here by its name on the line, so `"$D/.niwa/$N"` is refused too,
and a checkout under `.niwa/worktrees` doesn't count. The reason says to name
each file in full, or to run the part that touches the folder as a command of
its own. Every other line keeps the answer it had. When the check itself fails,
a line that may have a name known only at run time is refused too, wherever it
writes: one with a variable, a substitution or a pattern, or with a program that
fills in names, such as `xargs`, unless it's plainly read-only. That says nothing
about the files themselves, and no role lifts it. Run the line again; if it's
refused again, split it into several commands.

In a function body, after a call to a function, and after a `cd` to a
directory known only at run time (`cd "$dir"`), the gate can't tell which
directory a relative path is in. A relative path a command writes there is
refused in either of two cases. One is by its text: a part that is a pattern
counts as each protected name it matches, so `f() { rm -f .claude/set*; }; f`
is denied as `rm -f .claude/set*` is. The other is by place: the path is
judged from the directory the line starts in and from each one the line's
own `cd`s lead to, in any order, so `f() { cd .claude; rm -f settings.json;
}; f` is denied. The directory `env -C`, `sudo -D` or `git -C` names counts
as a `cd` does here. The rule is `gate-write`, the reason says the gate can't
tell the directory, and no role lifts it.

A line that starts with one function of plain commands and has one call to it,
with no arguments, before or after other plain commands, is let through when
the same line with the body in place of the call is. `f() { cd repo && rm -f
*.json; }; f` is read as `cd repo && rm -f *.json`. That holds when each `cd`
is the first command of its statement and leads to a directory that exists or
is known only at run time. A function with a loop, an `if` or a subshell in it
is judged as above, and so is a line that uses an argument of its own (`$1`,
`$@` and the like), one with a comment or a backslash in it, and one with a
`return` in the function and commands after the call.

This can refuse a harmless line. `f() { rm -rf *.json; }; f` is denied where
`rm -rf *.json` outside the function is, at the instance root for one, and so
is `for d in a b; do cd "$d"; rm -f *.json; cd ..; done`. In place of the `cd`,
write the folder in front of the path: `rm -f /path/repo/src/**/*.json`, or
`for d in a b; do rm -f "/path/repo/$d"/*.json; done`. In a worktree, a line
with a `cd` known only at run time and a `cd ..` may end up in the `.niwa`
directory the worktree is in. A plain name is refused there when its first part
is in that directory, in any letter case, when it is one niwa itself keeps
in a directory of that kind (`authority.json` and `sessions` in an instance's,
`hooks` too in a workspace root's), when the directory can't be read, and when the line
names `.niwa` or a directory in it: `for d in a b; do cd "$d"; rm -f instance.json;
cd ..; done` is denied. Write `(cd "$d" && rm -f instance.json)` or
`rm -f "$d/instance.json"` in the loop.
Where the path is `.`, write the folder instead of it: `gofmt -w "$root"`, not
`cd "$root" && gofmt -w .`. For a pattern in a folder known only at run time,
write `tmp=$(mktemp -d); rm -rf "${tmp:?}"/*`; the `:?` stops the command when
the name is empty. A pattern can be refused for taking more than 10,000
directory entries to read, so name a smaller folder in it. A line with more
than 256 moves, 64 directories to judge from or 2,048 judgments can have each
relative write of this kind refused; a full path on it is checked as usual.
For a line or a pattern past those bounds the reason says there are too many
directories or entries to check. This second reading has a short time limit;
when it runs out, or the gate itself fails, before every such write is checked,
the line is refused. That says nothing about the files themselves, and no role
lifts it. Run the line again; if it's refused again, split it into several
commands or write full paths.

A command that `env -C DIR` or `--chdir=DIR`, or `sudo -D DIR` or
`--chdir=DIR`, runs is read in `DIR`, as after `(cd DIR && ...)`, in any
spelling either program takes: a cluster (`env -iC DIR`, `sudo -nD DIR`),
the value attached (`-CDIR`) or in the next word, and an unambiguous prefix
of the long name (`--ch=DIR`). A redirect on the line is the shell's,
opened where the shell is. The command is also read where the shell is,
which is how a glob in its words is expanded: the shell expands it before
the command moves, and the command takes each name it gives in `DIR`, so
`cd src && env -C ../.claude touch *.local.json` is denied when `src` holds
`settings.local.json`. `env` and `sudo` change to the name as given, so
`env -C -` is a directory named `-`, not the previous one. A value known
only at run time, in its own word or the option's (`env -C "$D"`,
`--chdir="$D"`), leaves the directory unknown, as `cd "$D"` does; an
unquoted one (`--chdir=$D`) may split into more words, so the command after
it isn't read.

A glob as the directory of a `cd`, `chdir` or `pushd` is expanded where the
line is, as the shell expands it before the command runs. One match is the
directory the line moves to, so `cd .cl* && rm -f settings.json` is denied as
`cd .claude && rm -f settings.json` is, and `cd rep* && rm -f main.go` is
checked in `repo`. Several matches give the command several operands, which
shells read differently: recent bash refuses them, the bash 3.2 macOS ships
moves to the first, and zsh reads two as a substitution. So the line is
unresolved there (`glob-dir`), even for a write to an open file, and a
harmless line such as `cd build* && make` is refused when more than one name
matches. One with no match leaves the directory unknown, as before. The glob
is matched more widely than the shell matches it: without regard to case,
and with names that start with a dot, so `cd doc*` matches both `docs` and
`Dockerfile`, and `cd *eb*` both `web` and `.webpack`. That only ever finds
more matches, so it only refuses more. Writing the directory out (`cd
build`) is the way round. The glob is expanded within the same bounds as the
line's other pattern words. A glob that climbs with `..` gives each name
once, so `cd repo && cd ../.cl*` is one match. Through a link, `..` may
lead to a different file of the same name than the text says (`x/../h*`
with `x` a link elsewhere), and those are two matches.

The same holds for the directory `env -C` or `sudo -D` takes in a word of its
own (`env -C .cl* rm -f settings.json`). A glob written onto the option
(`env -C.cl*`, `--chdir=.cl*`, `sudo -D.cl*`) is a different case: the shell
matches the whole word, option and all, against the names where it is, so it
only expands when a file named like an option is there (`-C.claude`), and
the program then reads the names it matched as its options. The gate reads a
glob starting with `-` among `env`'s or `sudo`'s options the same way. One
match is read as written out; several, one of them naming a directory, are
unresolved (`glob-dir`), since the last one wins in the order the shell sorts
them. Several with no directory among them are read in byte order, which can
differ from the order the shell's collation sorts them in. With no such
file, bash passes the word on as written, so the program changes to a
directory with a `*` in its name, which isn't there, and zsh runs nothing.

The gate follows the previous directory and the directory stack the line
itself builds, through moves known to have succeeded. A `cd` that fails
leaves `OLDPWD` and the stack as they were, so `cd -`, `cd ~-` and `popd`
are followed only within one list of plain commands joined by `&&` alone:
the move they go back to and every move after it sit on their left in that
list, which has no `||`, no pipe, no group or subshell, no negated command
and isn't itself in a condition (an `if` or `while` condition, the left of
`&&` or `||`, a `!`). Each command there runs only once the one before it
succeeded. `cd -` and `cd ~-` then go back to the directory the list's last
`cd`, `pushd` or `popd` left, and `popd` to the one the list's own `pushd`
left, so `cd build && make && cd - && echo ok > status.txt` and
`pushd x && make && popd && echo done > status.txt` are checked in the
starting directory, and
`cd ~/.claude && cd /tmp && cd - && echo x > settings.json` is a
`gate-write`. `set -e` doesn't count: `set -e; cd build; make; cd -; echo
ok > status.txt` is unresolved, and the hint names the `&&` rewrite. Text
the list runs (eval text, alias text, a trap) isn't part of the list.

Anything else is unresolved, with `sourced` when a file that may move was
sourced earlier in the line, `moved-joined` when the move (a `cd -`, `popd`,
`cd +N` or `pushd +N`, say) is already joined by `&&` to an earlier one, and
`moved-dir` otherwise: a `cd -` or `popd` whose move is
outside its list (`cd /tmp; cd -; echo x > notes.txt`,
`cd build && make; cd - && echo ok > status.txt`), a `cd -` after the line
wrote `OLDPWD`, a `popd` with no `pushd` of its list to undo, or after a
plain `cd`, a sourced file or other text that may move came since the
`pushd`, a `popd` after the line wrote `DIRSTACK` (or zsh's `dirstack`),
whole or one element, a `popd` or `pushd` with an option or `+N` or `-N`, a
`pushd` with no directory, and zsh's `cd +N`, `cd -N` and `chdir +N`, which
go to a stack entry. Give the target as an absolute path, or, for
`moved-dir`, join the moves and the `cd -` or `popd` with `&&`. For
`moved-joined` that's already done (`pushd x && . venv/bin/activate && make
&& popd && echo ok > status.txt`, where the sourced file may have changed
the stack), so the hint names the absolute path or a separate Bash call.

An edit tool's path starting with `~` is expanded the same way, and checked
both expanded and as given against the working directory. One whose tilde
can't be expanded (no absolute `HOME` for `~/`, an unknown user, `~+` or
`~-`) is a gate write, since it may name a protected file, even when it's
an ordinary one such as `~/notes.txt`. Its reason says so rather than
calling it a write to the gate's own files: write the path out in full, or,
for `~/`, set `HOME` in the session's launch environment. `niwa gate
explain` shows it as `tilde-unexpanded`.

`rsync` (and `openrsync` and `rsync.samba`) writes its destination, its only
operand under `--read-batch`, its sources under `--remove-source-files`, the
files `--log-file`, `--write-batch` and `--only-write-batch` name, and the
`--backup-dir`, `--partial-dir` and `--temp-dir` directories, both as given
and under the destination. Its remote shell (`-e`, `--rsh`) and
`--rsync-path` are read as shell text, however `-e` is written: `-e cmd`,
`-ecmd`, or in a group of short options (`-ave cmd`).

`cp`, `mv`, `install` and `ln` write the directory their target option names:
`-t DIR` or `-tDIR`, alone or at the end of a group of short options
(`cp -rt DIR a`, `mv -ftDIR a`), and `--target-directory` or an abbreviation
of it (`--target=DIR`). With that option, `cp` and `install` don't count
their last operand as the destination. When `-t` or an abbreviation comes after an operand
(`cp a -tDIR`), both its directory and the last operand count, since not
every version of these commands reads options there.

`cp` and `install` are read both ways for every other option too. GNU's
versions take an option wherever it stands, so `cp a b -p`,
`cp a b -S .bak` and `install a b -m 644` write `b`; macOS's stop at the
first operand and write the last word. Both count as written, and the
stricter answer wins. `chmod`, `chown` and `chgrp` write every operand but
the first, which is the mode or owner, and every operand when an option gives
it: a mode that starts with a dash (`chmod -x f`, `chmod f -w`) or
`--reference`. To clear a permission on a file in a repository's own `.niwa`,
write the mode with who it's for: `chmod a-x <file>`.

`find` (and `gfind`) writes the paths it searches when its expression holds
`-delete`, or an `-exec`, `-execdir`, `-ok` or `-okdir` whose command writes
the file it's given, through a wrapper or a shell's `-c` text too, and when
it feeds `xargs`, `parallel` or a loop (`while read f; do ...; done`) that
writes the names it reads, through filter stages between them (`sort`,
`uniq`, `grep`, `head`, `tail`, `tee`, `cat`, `sed`, `cut`, `tr` and the
like); `-fprint`, `-fprint0`, `-fprintf` and `-fls` write the file they
name. A command given a match counts as writing it when it writes a name
that holds the match: the word `{}` became, a variable `read` filled, a
variable assigned a copy of any of these (`g=$f`, `f="$1"`), which stays
the match after a `read` or `shift` until a literal value without the
match replaces it in the same shell and scope, on a plain command that
surely runs (one in a subshell, a pipeline, a `$( )`, a condition, an `&&`
or `||` list, a `case` arm, a loop or a function body doesn't end the copy,
nor does a value known only at run time), a positional parameter the gate can't follow
(`$2` when `find` passes several names, or any of them after a `shift`
whose count isn't a literal number), and an expansion of any of them
such as `${1%.x}`. A write to any other name known only at run time
(`> "$OUT"`) isn't a write of the match. A word of the expression known only at run
time, other than the value of a primary such as `-name`, may be `-delete`,
so the literal paths count as written then (`find .niwa $X`); so does a
run-time word among the paths after a literal one. When only such a word
makes the `find` count, the refusal gives its place after `find`, counted
once the gate has expanded what it can, names the kind of character that
stops the word being read (an unquoted parenthesis, say) or says that the word
is known only when the line runs, and says what lifts it. An unquoted
glob or group (`( -name a -o -name b )`) is lifted by quoting or escaping
it. A word with a run-time part (`$X`, `"$X"`, `$(cmd)`) may be `-delete`
quoted too, so it has to be written out. The refusal never quotes the word,
since [the verdict log](#the-verdict-log) keeps reasons and holds no command
text. A write a role could lift keeps the reason that says how. A path `find` searches
that is known only at run time (`find "$D" -delete`) isn't a write target,
as `rm "$f"`'s operand isn't. When `find` writes and reads its paths from a
file (`-files0-from`), the command is unresolved, with the reason
`find-paths-from-file`; write the search path on the line instead.

A `for` loop whose body writes the loop variable writes its items: a
literal one, and a glob, which the gate expands (`for f in .niwa/*.json; do
rm "$f"; done`). An item counts the same where the variable is only part of
the path (`for f in a b; do cp x out/$f; done` writes `out/a` and `out/b`)
or names the directory the body works in (`for d in out; do cd "$d" && rm
x; done`), in loops inside loops too, in a function's body, and after an
earlier `cd` known only at run time. The gate fills in up to 256
such paths for a line, a loop's items times the paths its body writes through the
variable, with loops inside loops multiplied. A line past that is refused, as
the next paragraph says. An item passed to a function (`for f in a
b; do g $f; done`) isn't filled in for the function's own writes. A loop with no `in` list writes each positional parameter
a shell's `-c` text binds (`sh -c 'for f; do rm "$f"; done' sh a .niwa/x`).
Every literal word after the text is bound, past `$9` too (`${10}`), and
`${!#}` is the last of them. So is a word holding a plain `$PWD` or `$HOME`
the gate reads, as the path the shell fills in (`sh -c 'rm "$1"' sh
"$PWD"/.niwa/x` is read as `sh -c 'rm "$1"' sh .niwa/x`). A word known only at run time that is one
word whatever it holds (`"$X"`) leaves a gap the loop skips. One that may
make any number of words, or none (`$X`, `"$@"`, `"${a[@]}"`, `$(cmd)`),
leaves it and every later word without a known place, and `$#` unknown; so
does a glob. Text that only reads a parameter without a known place gets no
verdict (`xargs sh -c 'gofmt -l "$@"' _`). Text that writes one, through
`$@` or a loop with no `in` list too, may write any of the words, so each
literal or glob word after `$0` is checked in its place, so this is a
`gate-write`: `sh -c 'rm "$2"' _ $X notes.txt .niwa/x`. A glob joined to such
a parameter, or run in a directory it names, is read the same way and then
expanded: `rm "$2"/*`, `cd "$2" && rm *`. `${!#}` with `$#`
unknown is unresolved. `find`'s `{}` is one word before `;`, and before `+` it ends
the words. A `shift` by a literal count within the parameters moves them
down, gaps included; a count past `$#` leaves them as they are, as bash
does. `builtin shift` and `command shift` move them the same way. These
leave the parameters the gate had bound without a known place: a `shift`
whose count isn't a literal number, one under a condition or in an `&&` or
`||` list, and every `shift` on a line that defines a function named
`shift` anywhere, in a subshell or another shell's text included, before or
after it. Under `find -exec sh -c '...' {} +`, where the match is `$0` and
nothing binds `$@`, a loop with no `in` list writes the match.

A command that holds too many names or files to check is refused, and the
reason says so. This is a `gate-write` for every session, whatever the names
are, no role lifts it, and the reason says what to do. `niwa gate explain`
shows one of these reasons, or `link-many` for a file with another name:

- `loop-names`: the loops on the line use more than 256 paths through their
  variables, and write to one that is only partly the variable (`cp x out/$f`,
  or `cd "$f" && rm x`) or to an item that holds `$HOME` or `$PWD`. A pattern
  the body only reads (`ls "$f"/*.txt`) counts too. Split the loop into smaller
  ones, each as its own command, with at most 64 words in a brace list or
  range, or name the files. Where the body writes only the whole variable
  (`rm "$f"`), each item is judged by itself, and only the items that hold
  `$HOME` or `$PWD` count for the write. In a body that also writes another
  path through it (`rm "$f"; cp x "$f.b"`), both count for every item.
- `loop-work`: the loops together are too much work to check, for the length
  of their paths or the depth of loops inside loops. Run the line as several
  commands, each with fewer names per loop or fewer loops inside loops.
- `brace-words`: the line uses a word with a brace list or range that makes more
  than 64 words, or is over 16 KB. With a list (`{a,b,c}`) that is any command
  that gets the word and does more than print it, a redirect, `set`, a loop
  over it, or zsh's `argv=(...)`. With a range (`{1..100}`) it is a command
  whose files the gate checks, such as `rm`, `cp`, `cat` or `head`, an alias or
  a function on the line, a redirect, `set`, zsh's `argv=(...)` or the words
  after the text of `sh -c`. It is also `git clean` with `-x` or `-X` and `git
  stash` with `--all`, where the range is among the command's words, names the
  folder it runs in, or was given to a `cd` before it. Such a command is refused
  where the range is only a number or a message to it too (`for i in {1..100};
  do head -n $i x; done`). Split it into lists of up to 64 words
  (`rm f{1..64} f{65..100}`), or name the files.

A list or range given straight to the shell's own `echo`, `printf` or `test`
isn't refused for this. Nor is a loop refused for any of these three when its
body holds only such commands, called by their plain names, sets no variable
and redirects nothing to or from a file, a here-document or here-string
included (`for i in {1..100}; do echo $i; done`).

A `shift` or `set` in a loop or a pipeline leaves the parameters without a
known place after it, as the loop may not run, and so does one with a
redirect that may fail to open (`shift 2>&3`): a here-document, `/dev/null`
and a copy of standard input, output or error (`2>&1`) are taken to open,
and anything else may not. `sh -c 'for x in a b; do
shift; done; rm -f "$1"' sh a .niwa/x` checks both words. So does any
command that may change them that the gate doesn't follow: `source` and
`.`, `eval` of text known only at run time, `trap`, an alias, a command
name known only at run time, and zsh's `read` into `argv`. The words they
held are still checked after it: `set -- .claude/settings.json; . ./env.sh;
rm -f "$1"` is refused. A program can't change them, and a function the line defines gets
parameters of its own for its call, so neither moves them. The gate doesn't
check a write of a parameter once a loop's body has copied it to another
variable (`g=$f`) or a command substitution has changed it (`$(basename
"$1")`).

A call to a function the line defines binds the call's words to the body's
positional parameters the same way, so `f() { rm -f "$1"; }; f
.claude/settings.json` is denied as `rm -f .claude/settings.json` is, and
so are `"$2"`, `"$@"`, a loop with no `in` list, a `shift` and a parameter
passed on to another function the line defines (`f() { g "$1"; }`). zsh's
`noglob`, `nocorrect` and `-` in front of such a call run the function
(`noglob f .claude/settings.json` is denied as `f .claude/settings.json`
is), and under `noglob` a `*` in its words stays literal. A gap,
a word without a known place and a glob work as they do for `-c` text. The
body is read with its words only when it could write a parameter: a body
that only reads one (`die() { echo "$2" >&2; exit "$1"; }`) is read as
before, and so is a call with no literal or glob word after its name. The
gate decides that from the body and the functions it passes a parameter on
to, once for each set of variables the call sees, whatever directory it
runs in. Every call is read with its own words: a call after another, or
after a `cd` to a directory known only at run time, is checked as the first
is (`f x; f .claude/settings.json`). A variable keeps its value across a
command that can't change it: a program (`ls`, `rm`, `git`), `echo`,
`true`, `test`, `printf` without `-v`, `cd`, and a function the line
defines when neither its body nor a function it calls can assign. One the
line defines more than once counts as assigning when any of its bodies so
far can, as a later definition may not have run. So
`E=.claude/settings.json; ls; rm -f "$E"` is denied, and so is `f() { local
D=$1; rm -f "$D"; }; f x; f .claude/settings.json`. A command name is taken
as the program, so a function of that name inherited from the environment
isn't seen. Any other command, such as `read`, `unset`, `mapfile`, `kill`,
`wait` with an option or a word known only at run time (bash's `wait -p`
writes a variable), a zsh module's builtin (`strftime`, `sysread`), `stat` with `-A` or
`-H` among the options zsh's own `stat` would read, which it assigns
through (or with an option any part of which is known only at run time, a
glob included), or a function that assigns, makes the variables assigned
before it unknown, and one assigned after it holds its value again. zsh's
`stat` reads no option after `--`, an operand or a letter it doesn't have,
or after a `-f` value holding anything but blanks, signs and digits, so
`stat -f %z` and `stat -c %s` change nothing. Only a fully literal word ends
the options: most others may expand to none in zsh, and the gate doesn't
tell which. zsh's anonymous functions run
where they stand, so one that assigns does the same. After `eval`,
`source`, a `trap`, a nameref, a command whose name is known only at run
time, a function that runs one of these, or the definition of a function
zsh runs as a trap (`TRAPDEBUG`) whose body can assign, no variable resolves
for the rest of the line. Two kinds are unknown once any command but the allowed builtins has
run: a variable whose last assignment may not have run (in a branch of `if`
or `case`, on the right of `&&` or `||`, in a pipeline's
last stage), and one that a
`declare` attribute such as `-l` or `-i`, or `readonly` with a second
assignment, may keep from holding what it was assigned. A write through an
unknown variable gets no verdict, and a command named by one is unresolved.
bash runs a command in the background (`&`) and a coprocess in a subshell,
so the variables, parameters and directory of the shell that started them
stay as they were: after `E=a; E=b &`, `$E` is `a`. zsh's manual says only
that such a command (`&`, `&!` or `&|`) runs in the background, so for zsh
the gate checks the line both ways, with what the command changes kept to it
and with it made in the shell, and `$E` may be `a` or `b`. The line is
refused if either would be. Of a list joined by `&&` or `||`, bash runs all
of it in the background and zsh only its last pipeline, so after
`E=a; E=b && ls &`, `$E` is `a` in bash and `b` in zsh. bash puts a
named coprocess's descriptors in the variable of its name, but a read-only
variable keeps the value it held, so the gate checks both: after
`E=a; coproc E { ls; }`, a write through `$E` is checked as one to `a`, and a
command named by `$E` is unresolved.
`set --`, `set -` with words, and `set` with a
first word that isn't an option replace the parameters, on the line, in a
function body and in `-c` text: `set -- .claude/settings.json; rm -f "$1"`
is denied, and its new words are bound as a call's are. A `set` in literal
`eval` text, or behind `builtin`, `command`, `noglob`, `nocorrect` or `-`,
never replaces them: an error, a shell option, an alias or a function can
keep it from running, and the gate doesn't try to tell when it surely runs.
A later read is checked against both the words the parameters held before it
and the ones it gives, so `eval 'set -- .claude/settings.json'; rm -f "$1"`
is denied, and so is `set -- .claude/settings.json; eval 'set -- x'; rm -f
"$1"`. A plain `set -- x` on the line lifts the second.
zsh also sets them
by assignment: `argv=(.claude/settings.json)` and
`argv=.claude/settings.json` are read as `set -- .claude/settings.json`,
`argv+=(x)` puts `x` after them, and `argv[2]=x` and `2=x` set the second.
The line is read as bash too, where `argv` is an ordinary array and `2=x`
runs a command, so a word one of these replaces is still checked. These
leave the parameters without a known place: a `set` with an option word
known only at run time (`set $X`, `set -o "$O"`), with `-A` or `-s`, one
that isn't a plain command (in an `&&` or `||` list, a pipeline, a
condition, a loop or a subshell), one with a redirect that may fail to open
(`set -- x 2>&3`, `{ set -- x; } 2>&3`, `set -- x < f`), since the shell
then skips it, and
every `set` on a line that defines a function named `set`
anywhere, before or after it, in a function body or another shell's text
included. Two of the ones that may not run still bind their words: one
where nothing has bound the parameters yet, since they're empty there and
its words are all a read could find (`true && set -- .claude/settings.json;
rm -f "$1"` is denied, and so is the same with the `set` in an `if` or a
loop), and one whose words start with `"$@"` while every parameter has a
known place (`[ "$W" = none ] || set -- "$@" --worker "$W"`), which keeps
them and adds its own. Once every parameter has a known place, `"$@"` is
each of them in turn, a gap read as `"$2"` would be. A read of a parameter
after any of the others may be any of the words the call or the shell was
given, the words the parameters held before it, or any literal or glob
word that `set` gives, and each is checked in its place: `f() { false &&
set -- x; rm -f "$1"; }; f .claude/settings.json` is denied, and so is
`set -- .claude/settings.json; true && set -- x; rm -f "$1"`. A `shift`
the gate doesn't follow leaves the words it may have moved the same way,
and a word of unknown count among a `set`'s words leaves the words after
it (`set -- $X .claude/settings.json; rm -f "$2"`). A function
defined after such a `set` reads its call's words, not the `set`'s, so `f
notes.txt` there checks only `notes.txt`; but where the `set` left the
parameters without a known place and the line also reads one outside the
function body, the body's `"$1"` is checked against the `set`'s words too.
`command f` runs a program named `f`, not the line's function, so it
binds nothing.

So `find . -name '*.pyc' -delete` or `rsync -a src/ .` run from an instance
or workspace root is `gate-write`, as `rm -rf .` is, since `.` holds `.niwa/`.
No role lifts a write to a directory holding the gate's files, so the reason
names what the directory holds and says to name the other files or folders in
it. Where the directory is itself a repository, the reason says to leave it and
name it in the session's report; where the command may be something other than a
removal, it adds that a file to put in it is written by its full path. The one
`gate-write` a role can lift is a write under a repository's own `.niwa/` (see [Letting a
role write under a repository's
`.niwa`](#letting-a-role-write-under-a-repositorys-niwa)).

#### Interpreter code

A write made from inside an interpreter doesn't show its target on the
command line, so the gate reads the code too. Code handed to an interpreter
the gate already reads (`python -c`, `node -e`, `ruby -e`, `perl -e`, `-`
with a heredoc or piped text, and the other interpreters and code options
the unresolved rule reads) is split into words at spaces, quotes, brackets
and punctuation. Code attached to its option is read the same way
(`python3 -c"..."`, `python3 -uc"..."`, `perl -e"..."`, `ruby -e"..."`,
`php -r"..."`, `lua -e"..."`); node reads `-pe` as two options, so it is
left out. Each word that holds a slash or starts with a dot followed
by a letter is checked as a write target, as the arguments after the code,
script or `python -m` module are. awk is the exception for arguments: its
operands are files it reads, so only its program is checked (`print >`,
`getline` or `system` there can name a file), and `awk -F= '/url/{print $2}'
.git/config` gets no verdict. When awk reads its program from a file (`-f`,
`--file`, `-fprog.awk`, `--file=prog.awk`), the file's body isn't read, so
its operands are checked as a script's arguments are: `awk -f prog.awk
.claude/settings.json` is a `gate-write`. Code run through a launcher that
starts an interpreter is read the same way: `uv run`, `poetry run`,
`pipx run`, `conda run`, `mamba run`, `micromamba run` and `bundle exec`,
after their own options, as well as the package runners (`npx`, `npm exec`
and the others). Each launcher's options are read from its reference, with
their values in every spelling (`uv run -w x`, `-wx`, `--with=x`, `-qw x`),
so a value isn't taken for the command. A command uv hands to Python is read
as that python line: a `.py` or `.pyw` path, the word after `--script`, `-s`
or `--gui-script`, a module after `-m` or `--module`, and `-` for a script on
standard input, so `uv run x.py .claude/settings.json` is decided as `python
x.py .claude/settings.json` is. `pipx run` reads a `.py` path the same way.
An option the launcher's list doesn't hold might take a value or not, so
the line is read both ways, with the option as a flag and with it taking the
next word, and the command each reading finds is decided: `uv run --new-option
rm -f .claude/settings.json` and `uv run --new-option x rm -f
.claude/settings.json` are both a `gate-write`, while `uv run --new-flag pytest
-q` is decided as `pytest` is. The second reading can take the program for
the option's value and decide a word after it as the command, so `uv run
--new-flag pytest -k curl` is decided as `curl` would be; a `--` before the
command (`uv run --new-flag -- pytest -k curl`) ends the options and leaves
one reading. Such a line, and a line with another verb (`uv
pip install`, `uv tool run`), is also read as any unknown program is, so `uv
tool run gh pr merge 1` and `uv run --new-option gh pr merge 1` are unresolved.
A word that starts with `~/`, `$HOME/` or `${HOME}/` is checked
again with the home directory in place of that prefix. A word that names a
protected file, or a path inside a protected directory, matched and resolved
as any other write target is, makes the call a `gate-write`:

```
python3 -c "open('/home/me/.claude/settings.json', 'w').write('{}')"
python3 -c "import os; open(os.path.expanduser('~/.claude/settings.json'), 'w')"
python3 -c "open('.git/hooks/pre-commit', 'w')"
python3 edit.py ~/.claude/settings.json
```

A bare directory word doesn't count on its own: one ending in a slash,
naming an existing directory, naming a directory the gate protects (`.git`,
`.claude`, `~/.niwa`), or holding protected files below it (`tests/` with a
`tests/.claude/settings.json`, a repository, the instance). Code names
directories like these to list them, change into them, put them on
`sys.path` or hand them to `git -C`, and it can't change a protected file
inside one without naming the file. So `os.path.isdir('.git')`,
`print('.claude')`, `os.chdir('<repo>')`, `Dir.glob('.claude/**')` and
`python3 -m pytest tests/` get no verdict.

The exception is code that makes a qualified removal or rename call, which
would take the protected files inside along:

- Python: `os.` or `shutil.` with `remove`, `unlink`, `rmdir`, `removedirs`,
  `rename`, `renames`, `replace`, `rmtree` or `move`, under the module's own
  name, an `import ... as` alias, or a name brought in with `from os import`
  or `from shutil import`; and a pathlib `Path(...)`, or a name bound from
  one, followed by `.unlink`, `.rmdir`, `.rename` or `.replace`.
- Node: `fs.`, `fs.promises.` or `fsPromises.` with `rm`, `rmSync`, `rmdir`,
  `rmdirSync`, `unlink`, `unlinkSync`, `rename` or `renameSync`, also on
  `require('fs')` itself, a name bound from `require` or `import` of `fs`,
  or a name destructured from it.
- Ruby: `FileUtils.` with `rm`, `rm_r`, `rm_rf`, `rm_f`, `mv` or a
  `remove_` call; `File.delete`, `File.unlink` or `File.rename`;
  `Dir.rmdir`, `Dir.delete` or `Dir.unlink`.
- Perl's `unlink`, `rmdir` and `rename` and File::Path's `remove_tree` and
  `rmtree`, called with or without parentheses; PHP's `unlink()`, `rmdir()`
  and `rename()`; Lua's `os.remove` and `os.rename`.
- `rm` or `mv` as a process's first word: the first quoted element of a list
  or call (`subprocess.run(['rm', '-rf', 'repo'])`, `system('mv', ...)`),
  the start of a string handed to `system`, `os.system`, `subprocess` or
  `exec`, or the start of a backtick or `qx` string.

A name inside a string or a comment doesn't count, nor does a method or word
that only shares a call's name: `l.remove(x)`, `'x'.replace('a', 'b')`,
`h.delete(:a)`, `delete o.a`, `move = 1` or `print('do not remove')`. With a
qualified call, every directory word counts. So do quoted `.`, `..` and
quoted plain words, which name a directory under the working directory, when
the call takes one as a whole argument: an argument of the call itself or an
element of a list given as one (`shutil.rmtree('repo')`,
`shutil.move('tests', '/tmp/t')`), the string a `Path(...)` receiving the
call is made from, an element after a quoted argv `rm` or `mv`, or a word
after `rm` or `mv` in a shell line. Bash's `rm` and `mv` of the same names
are refused too. One elsewhere in the code, or nested in an expression inside
the call, doesn't count: `print('.')`, `'.'.join(...)`,
`sys.path.insert(0, '.')` or `os.rename(f, f.split('.')[0] + '.txt')`. The
call isn't tied to a directory word with a dot or a slash, so
`os.remove('/tmp/x'); os.path.isdir('.git')` is refused. The reason for
this reading says to run another file's removal as its own Bash `rm` or `mv`,
which the gate reads, or to check the directory with `test -d` or `ls`. The arguments
after a script or a `python -m` module are read with no code, so a bare
directory among them never counts.

The gate doesn't parse the language, so it can't tell a read from a write:
the name alone counts. Nothing lifts a protected write from interpreter
code: no role, not even for a repository's own `.niwa/`, and no machine
setting. The reason names the forms the gate can see instead: read the file
with `cat`, `jq` or `git config`, or, for a file a role's entry could name,
write it with the edit tools. For a file that can hold a secret it doesn't
name `cat`. It names the `jq` reads the gate lets through for one of Claude
Code's settings files, `.niwa/launch-settings.json` or an `.mcp.json`, and for
the others it says to read only the key you need. Code that
names only ordinary paths (`json.load(open('package.json'))`, a test
fixture under `tests/`) gets no verdict from this.

A name the code builds from string literals is read as the name it builds,
so these are `gate-write` too:

```
python3 -c "open('.cla' + 'ude/settings.json', 'w')"
python3 -c "import os; open(os.path.join('.claude', 'settings.json'), 'w')"
python3 -c 'open("\x2eclaude/settings.json", "w")'
node -e "require('fs').writeFileSync(['.claude', 'settings.json'].join('/'), '{}')"
perl -e 'open(my $f, ">", join("/", ".claude", "settings.json"))'
```

That covers literals joined by the language's concatenation (`+`, Perl's
and PHP's `.`, Lua's `..`, and literals side by side in Python and awk); a
path-join call whose arguments are all literals (`os.path.join`,
`Path(...)` with several arguments, Node's `path.join` and
`path.resolve`, Ruby's `File.join`, and `joinpath` when its own arguments
spell the name, as in `Path('.').joinpath('.claude', 'settings.json')`,
since the path it's called on isn't read); a separator join of a literal list
(Python's `'/'.join([...])`, `[...].join('/')` in JavaScript and Ruby,
Perl's `join`, PHP's `join` and `implode`); and a literal whose escapes
spell the name (`\x2e`, `\x{2e}`, `\u002e`, octal `\056`, Lua's decimal
`\046`). A raw string (`r"..."`) and a single-quoted Perl, Ruby or PHP
string aren't decoded, as those languages don't decode them.

Some things stay out of reach. The body of a script run by its path
(`python3 edit.py`) isn't read, only the arguments after it. A name any piece
of which is built at run time isn't seen: a variable or a call in the chain
(`os.path.join(home, '.claude', 'settings.json')`), a formatted string, a
value read from a file or the environment, or one decoded at run time
(`bytes.fromhex`, `base64`). Neither is Python's `/` operator on a `Path`,
a `joinpath` that adds to the path it's called on
(`Path('.claude').joinpath('settings.json')`), or a join whose separator is
a name rather than a literal (`os.sep.join(['.claude', 'settings.json'])`).

### Reads of files that can hold a secret

niwa writes the values a session gets into `env` in Claude Code's settings
files, and some of them are secrets. A command that prints such a file puts
them into the session's transcript. So the gate refuses a read of three kinds
of file, as `secret-read`, in every session, dispatched or not:

- Claude Code's settings files: a `settings*.json` or `remote-settings.json`
  in any `.claude` folder or in `CLAUDE_CONFIG_DIR` (see [Protected
  paths](#protected-paths));
- `.niwa/launch-settings.json`;
- any `.mcp.json`, where a server's `env`, headers, arguments and address can
  each hold a secret.

These reads pass:

| File | Reads that pass |
|---|---|
| a settings file, `.niwa/launch-settings.json` | `jq keys <file>`, `jq '.env \| keys' <file>`, and `jq '.<key>' <file>` for one plain key other than `env` |
| `.mcp.json` | `jq keys <file>` and `jq '.mcpServers \| keys' <file>` |

A plain key is letters, digits and `_`, and doesn't start with a digit. The
`jq` call is read strictly: `jq` by its bare name, then exactly one filter from
the table, then exactly one file, and nothing else. The file has to be written
out: the same read given by a pattern, or in a loop over one, is refused. The
filter can stand in quotes or not. These are refused, among others:

```
jq . <file>                      # the whole file
jq '.hooks, .env' <file>         # more than one key
jq '.[]' <file>                  # every value
jq -r .hooks <file>              # any option, --arg and --slurpfile included
jq keys <file> <file>            # more than one file
cat <file> | jq keys             # cat prints the file first
jq keys < <file>                 # the file as input
```

Any other program the gate knows to print a file is refused when it's given
one of these: `cat`, `head`, `tail`, `less`, `more`, `bat`, `nl`, `cut`,
`sort`, `sed`, `awk`, `grep`, `rg`, `strings`, `od`, `xxd`, `base64`, `diff`,
`dd if=`, `yq` and others like them, and so is an input redirect
(`< <file>`), whatever command reads it. A file attached to an option
(`diff --from-file=<file>`) or given with `-f` to `grep`, `sed` or `awk` counts
as read. A command that only says something
about the file (`ls`, `test`, `wc`, `stat`) isn't. One of the programs above is
refused even with an option that makes it print nothing of the file, such as
`grep -q` or `diff -q`. The reason names the reads
that pass for that kind of file. `niwa gate explain` shows it as
`settings-read` or `servers-read`.

The file is known by its path, whatever the case of its letters, and through a
symlink that leads to it. A pattern is judged by what a shell expands it to, so
`cat .claude/*` is refused where a settings file is in the folder. When the
line's folder isn't known, or the pattern matches more than the gate looks
through, the names alone decide.

A Read call is judged by its `file_path` in the same way, and since the tool
prints the file, it's always refused for these. This acts only where the
workspace registers the gate's hook for Read. A hook registered for Bash and
the edit tools alone never sees a Read call.

A passing `jq '.<key>'` prints that key's value whole. The rule goes by where
niwa writes the values it resolves, which in a settings file and in
`.niwa/launch-settings.json` is `env`. If a person puts a secret under another
key, `permissions` or `hooks` say, a read of that key prints it.

The rule is there to stop a read that prints a secret by accident. It doesn't
catch:

- a path built when the line runs (`cat "$(printf ...)"`), or one in a
  variable the gate can't read;
- a script that reads the file itself;
- a program the gate doesn't know as a reader, which isn't judged;
- a copy of the file under another name;
- a search or a print of a whole folder (`grep -r <word> .`);
- a reader that another program starts on files it finds itself, such as `find`
  or `xargs`;
- a tool other than Read that prints lines of a file, such as Grep;
- a Codex worker, which runs no gate;
- a workspace that doesn't run the gate's hook.

Two other places where niwa writes resolved values aren't covered: a
repository's `.local.env` and its `.codex/config.toml`. Read only the key you
need there.

## `niwa gate hook`

```
niwa gate hook -C <absolute dir>
```

The hook reads one PreToolUse payload on stdin (`session_id`, `tool_name`,
`tool_input`, `permission_mode`, `cwd`; at most 1 MiB) and prints one line:

```json
{"schema":"niwa.gate/v1","verdict":"deny","reason":"holds merge-pr; needs close-issue (issue-close)","operations":["issue-close"]}
```

The hook reads those keys exactly. A duplicate key, in the payload or in
its `tool_input`, is a payload failure, and so is a key that matches a field
the gate reads only when case is ignored, since Go's JSON decoder would
otherwise let it stand in for the field. A Bash or Monitor call's `command`
must be a string. An edit tool's path is the key that tool writes:
`notebook_path` for NotebookEdit, `file_path` for Write, Edit and MultiEdit.
A Read call's path is its `file_path`, held to the same rules.
It must be present, a string and not empty. The other key may appear only
with the same value; present with a different one, or as anything but a
string, it's a payload failure, so a decoy can't be checked in place of the
path the tool writes. Other keys Claude Code adds (`transcript_path`,
`hook_event_name` and the like) are ignored, except `agent_id`. It decides
whether the call's permission mode is kept (below), and whether the call's entry
in the [step record](#the-step-record) says that it came from an agent inside the
session. It never changes the verdict.

`-C` names a directory in the instance the hook is installed in. Pass the
hook script's own directory: the instance comes from there, never from the
payload's `cwd`, which the model controls. A Bash or Monitor command is
classified; an edit tool's path is checked against the protected paths; a Read
call is refused for a [file that can hold a
secret](#reads-of-files-that-can-hold-a-secret); an `mcp__` call is matched against `[gate.tools]`; any other tool gets `none`.
niwa binds the session to its dispatch only when an operation needs it.

| Field | Meaning |
|---|---|
| `schema` | `niwa.gate/v1` |
| `verdict` | `none`, `ask` or `deny` |
| `reason` | Built only from niwa's own vocabularies (operation and authority names, the matched entry), never from the command's text, except that a `gate-write`'s or `secret-read`'s reason shows the path it refuses, and a `gate-write`'s the program, option or mode that stopped a role's lift ([the path a refusal shows](#the-path-a-refusal-shows)); at most 300 bytes |
| `operations` | The operation kinds found, sorted |
| `failure` | Present only on a failure document: `timeout`, `panic`, `internal`, `policy`, `payload` or `bind` |
| `cause` | Present only on a `policy` or `timeout` failure. For `policy`, the error that stopped the policy loading, which names the key (and, for a load error, the file); an error for a file that isn't valid TOML names the file and the line; for `timeout`, how many milliseconds the gate waited and how many the watchdog allows. Control characters are replaced and it's at most 1 KiB |

`none` adds no restriction: Claude Code's own permissions decide. The hook
script should never answer allow for it; printing nothing leaves Claude Code
in charge. A `deny` should become exit 2, which blocks even under
`bypassPermissions`. Exit 0 with a document is the only success; exit 2 with
nothing on stdout is a usage error or a bad `-C`. Fields may be added later
without changing the schema string.

In a dispatched instance the hook also keeps the session's `permission_mode`,
which `niwa dispatch` holds the session's workers to (see [A mode switched while
the session
runs](dispatch-permission-mode.md#a-mode-switched-while-the-session-runs)). It
does so after the verdict is printed, writes only when the mode has changed or an
earlier change was missed, and waits at most 100 ms for this and the call's entry
in the [step record](#the-step-record) together. A write that fails or takes
longer changes nothing about the verdict. A payload that names no mode isn't
counted, and neither is one that carries `agent_id`, as a subagent's does. The mode
is recorded in `.niwa-launch/running-mode/` under the workspace root. The file for
the id niwa has on record for the session goes when the instance is removed. One
that no launch record names is removed by `niwa reap` 30 days after its last
change, unless a program holds the session. That is, for example, the file for the
new id when Claude Code alone resumed the session under one, and for the old id
when `niwa resume` moved the session to a new one. None is removed that way while
niwa can't read one of the launch records, while one names no valid session, or while a file
beside them has a name that is no dispatch's. Folders there, and files whose names
end in `.tmp`, don't count. Nor is any removed while niwa can't list the records of
the programs that hold sessions, or can't read one of those records whose file name
is no session id.

### The path a refusal shows

A `gate-write`'s reason names the path it is about, in double quotes. Of the
command's text, only the path is shown (and, where one stopped a role's lift,
the program, option or mode), with every part niwa can't know as `$...`, cleaned and
shortened: `cp x .niwa/$N` is refused for `".niwa/$..."`. It is the path as the
line writes it, with a loop's item filled in, and never where a link leads. For
a glob it is the match that is refused, or the glob itself where it has no
match or too many. The folder is shown with it where the unknown part is in the
folder. Where a role's entries name some of a command's files and not all, it
is the first file they don't name, from the instance's folder. `$HOME` and
`$PWD` are the only variables whose value niwa reads, so they're filled in, and
the home directory is shown as `~`. Another variable's value shows only where
the line itself gives it (`N=notes`), and a command's output never does.

A reason says that a path is protected, or what a folder holds, only where the
gate found it, but for a few refusals while a `.claude` folder can't be listed.
Where it couldn't finish looking (a pattern with too many matches, a folder known
only at run time, a hard link among too many protected files or record copies,
a settings folder it can't list), it says what it couldn't tell and that the
path may be protected.

A character that doesn't print or shows as nothing, and a double quote, is
shown as `?`. A path over 72 bytes keeps its first 20 and about its last 49,
with `...` between them, and a `$...` if it had one. `niwa gate explain` shows
the path too. [The verdict log](#the-verdict-log) says `this path` in its place,
and leaves out the name of a program from the command that stopped a role's lift,
a mode and an option's value. It may name the option's letter.

## `niwa gate explain`

```
niwa gate explain --json --session <id> -C <dir> --command '<line>' [--command '<line>']...
niwa gate explain --json --session <id> -C <dir> --tool <name> [--input '<json object>']
```

`explain` runs the same decision on the commands or the tool call it's given,
as session `<id>` in the instance holding `-C`, and prints one
`niwa.gate.explain/v1` document. Relative paths resolve against `-C`. Use it
to check what a line would get before a hook sees it, or from a script that
wants to know whether a step needs a person.

| Field | Meaning |
|---|---|
| `schema` | `niwa.gate.explain/v1` |
| `session` | The session id decided for |
| `check` | The `niwa.authority.check/v1` answer used, or `null` when no call needed the binding |
| `results[]` | One per `--command`, then one for `--tool` |
| `results[].command` or `.tool` | What was decided |
| `results[].operations[]` | `kind`, `resolved`, `could_be`, `via`, `argv` and, for an unresolved operation, its `reason` |
| `results[].verdict` | `none`, `ask` or `deny` |
| `results[].rule` | What produced it: `operation:<kind>`, `script:<file name>`, `command:<rule>`, `tool:<entry>`, `gate-write`, `builtin:bind-root`, `unresolved`, `marker` or `floor`; for a command a held role's `commands` entry let through, or a write its `writes` entry did, `role:<name>` with verdict `none` |
| `results[].reason` | As in the hook document |
| `results[].ask_needs_prompting_mode` | `true` on an ask a dispatched session would see turned to deny in a mode that doesn't prompt |
| `results[].cause` | On a `policy` failure only, as in the hook document |

In `argv`, a word only known at run time is a NUL character. `via` says how
an operation was found when it wasn't a plain command word: through an
assignment, shell text, an exec slot or a file-name match. `marker` is the
rule for a session that carries a dispatch marker but that `check` calls
`not-dispatched`; `floor` is the rule for an authority-mapped operation
decided at its undispatched default.

`explain` has no payload, so it reports the verdict before the ask rule and
flags the asks that rule would turn to deny with `ask_needs_prompting_mode`.
A reader treats such an ask as "this step needs a person".

## The verdicts

An operation mapped to an authority is decided by the session's `niwa
authority check` answer:

| `check` answer | Merge | Close | Release | Reason |
|---|---|---|---|---|
| `bound`, held, decider `session`, author exclusion `off` | none | none | none | |
| `bound`, not held | deny | deny | ask | `holds <list or none>; needs <authority>` |
| `bound`, held, decider `dispatcher` | deny | deny | deny | `level <level>; <authority> settled by dispatcher` |
| `bound`, held, decider `person` | deny | ask | ask | `level <level>; <authority> settled by person` |
| `bound`, held, author exclusion `on` | deny | ask | ask | `author exclusion on for <authority>` |
| `record-unusable` | deny | ask | ask | `record unusable (<reason>)` |
| `not-dispatched` | undispatched default | undispatched default | undispatched default | |

The column follows the authority the operation is mapped to: `merge-pr` is
the merge column, `close-issue` the close column, `cut-release` the release
column. A bound answer missing the point asked for, or with a decider or
author exclusion niwa doesn't know, is denied.

A session is dispatched when `check` answers `bound` or `record-unusable`,
or when it carries a dispatch marker: `NIWA_DISPATCH_MODE` in the hook's
environment, or `.niwa/authority.json` in the instance. A `not-dispatched`
answer for a session carrying a marker is judged as `record-unusable`, so a
dispatched session whose mapping is gone never falls to the undispatched
defaults. When the binding can't be read at all, a call that needed it gets
the failure document with `failure` set to `bind` (see
[When niwa can't decide](#when-niwa-cant-decide)), never a plain deny.

The gate reads `check`'s points only from a `bound` answer. A session with
no dispatch marker is bound without them when it isn't dispatched, so an
`[authority]` table that can't load leaves it at the undispatched verdicts:
`gh pr close 1` in such a workspace gets what it gets with no table at all.
A session carrying a marker is still asked them, so the same table fails its
binding, as it fails a bound session's grant.

A command's verdict is the most restrictive of its operations' and its
command rules' verdicts, deny over ask over none, and its `rule` and
`reason` are those of the first item that reached it.

### The exemption

The machine config may name instances whose merges a person runs by hand:

```toml
# ~/.config/niwa/config.toml
[global]
gate_exempt_instances = ["tsuku-1"]
```

Each entry is an instance directory name, with no path separator. The
exemption lifts `pr-merge` to `none` for a session niwa didn't dispatch in an
instance whose resolved directory has that base name, and only when the merge
is a plain command word. A merge found through an assignment, shell text, an
exec slot or a non-literal directory isn't lifted. It never changes a close,
a release, a command rule or any other operation, and it never applies to a
dispatched session. It's a machine key on purpose: it widens, so neither a
workspace nor an overlay can set it. The one other machine gate key is
`on_gate_policy_failure` (see [While the policy can't
load](#while-the-policy-cant-load)); any other `gate_` key under `[global]`
is invalid.

### The ask rule

Claude Code treats a hook's ask as allow under `bypassPermissions`, the mode
detached workers run in, so an ask there would be an allow nobody approved.
For a dispatched session, every ask, whatever produced it (a table cell, a
command rule such as `gh auth switch`, or `force-push`), stays an ask only
when the payload's `permission_mode` prompts (`default`, `acceptEdits` or
`plan`) and the mode recorded at launch, when there is one, prompts too.
Any other mode, or none in the payload, turns the ask into deny with the
same reason. The payload's mode is read first because it's the mode the
session runs in now; the recorded one can only make it stricter. A session
niwa didn't dispatch keeps its asks. To let a dispatched session run a
command an `ask` rule holds, map it to an authority (see
[Letting a grant decide a command](#letting-a-grant-decide-a-command)).

### The unresolved rule

Some commands can't be read for certain: `"$GH" pr merge 12`, a `gh`
extension, `git push origin "$TAG"`, a bare-name push whose name the
repository holds as neither a branch nor a tag, a `gh workflow run` naming a
workflow by number or display name, a workflow or re-run niwa couldn't look up
(see [Re-runs](#re-runs)), a wrapper no table lists, a line bash and zsh
can't both parse. Each is an unresolved operation carrying `could_be`, the
catalog operations it might be. A line that can't be parsed, or that trips
the classifier's work limits, could be anything.

An unresolved operation never takes the exemption. A dispatched session is
denied it, and the reason names what it could be and what to write instead,
unless its grant covers everything the operation could be. That holds for a
bound session when every kind in `could_be` maps to an authority it holds or
to `allow`, with at least one held authority among them. The operation is
then decided as those authorities would decide it, the most restrictive
cell winning, so a point settled by a person still asks or denies. The
reason names the grant that decided it, and `niwa gate explain` shows it
even when the verdict is `none`:

```text
unresolved (unlisted-workflow); could be release-workflow; decided by held cut-release
```

So a session holding `cut-release` can run `gh workflow run 4242`, which
could be a release workflow, and a session without it is refused as before. A
candidate mapped to `ask` or `deny`, an authority the session doesn't hold,
or a line that could be any gated operation keeps the refusal: the command
could then be something the session may not do.

The grant only decides when `could_be` is complete: it has to name every
operation the command could turn out to be, not just the likely ones. The
lists are built from the recogniser's own tables where they can be. A
GraphQL query niwa can't read (`-f query=@file`, `--input`, a variable) could
be any mutation the recogniser knows, `updateRepository` and `updateRef`
among them, so its `could_be` is every kind those tables name plus
`protected-push`, and a test fails if a table entry's kind is missing from
it. Since that list holds `forge-settings`, which only `deny` can map, such
a query is refused whatever the session holds. A ref created through
`git/refs` or `createRef` that niwa can't read could be a tag or a branch,
so it lists `tag-push` and `protected-push`. A `git push` word niwa can't
read that could expand to an option (`git push $OPT origin feat`) could be
`--force`, `--delete` or `--mirror`, so it lists every kind a push can be,
`force-push` among them, and no grant covers it.

One kind of list is deliberately not complete. Code passed to an
interpreter (`python -c`, `node -e`) or run through an unlisted wrapper
names only the operations its text mentions: code that mentions none
passes, so a session holding the authority for every operation it mentions
is decided by that grant. Code that builds a command niwa can't see in the
text is outside what the gate reads, with or without a grant.

A session niwa didn't dispatch gets `none` when every operation in
`could_be` gets `none` for it, and ask otherwise.

Formatted text piped to a shell is unresolved too, and could be any gated
operation: `printf '%s\n' 'echo hi' | sh` and `echo -e 'ls\nls' | bash`,
where printf's format holds a `%` directive or an escape other than `\n`,
or echo's words hold a backslash. No workspace config lifts it. A role's
command entry never answers the unresolved rule, and a grant can't decide a
line that could be anything, so a dispatched session is denied it whatever
it holds. Write the line literally instead, as `sh -c 'echo hi'`, or put it
in a script file and run that (a file `[gate.scripts]` lists is decided by
its entry).

### Re-runs

The release list names workflows by file or by display name, so the gate
can only tell a CI workflow from a release workflow by reading the workflow
from GitHub. `niwa gate hook` does that only for a bare `gh` command that
names the workflow or the run exactly. It reads the workflow's file path and its own name (a run's
title is its `run-name`, which a workflow can set to anything, so it isn't
used) and decides from those. The forms it reads are:

- `gh workflow run <file>.yml` (or `.yaml`), and a `gh api` POST to
  `repos/<owner>/<repo>/actions/workflows/<file>.yml/dispatches`: one GET of
  the workflow
- `gh run rerun <id>`, with or without `--failed` or `--debug`, and a
  `gh api` POST to `repos/<owner>/<repo>/actions/runs/<id>/rerun` or
  `.../rerun-failed-jobs`: a GET of the run for its workflow, then of the
  workflow
- `gh run rerun --job <id>`, and a `gh api` POST to
  `repos/<owner>/<repo>/actions/jobs/<id>/rerun`: a GET of the job for its
  run first

A workflow the list doesn't name, by file or by display name, is a plain CI
workflow: any session may dispatch it or re-run its runs. A listed one is
`release-workflow`, decided by `cut-release`. A list entry written as a path
(`.github/workflows/release.yml`) matches its file by base name. Nobody's
ownership of the pull request is checked.

This is only as good as the list. A release workflow the list names by
neither its file nor its display name is read as CI and let through, where
before the lookup any unlisted workflow was refused. List every workflow
that can publish a release, by its file. That includes a workflow whose
other jobs are CI but which has a release job: one that runs only on a tag,
say, or a `workflow_dispatch` input that publishes. A re-run or dispatch of
it is read as CI unless the list names it. List by file because GitHub
answers with the workflow as the default branch has it, while
`gh workflow run <file> --ref <branch>` runs the file as that branch has
it, so a display name can differ there and a file name can't.

A workflow given by number or display name (`gh workflow run 4242`,
`gh workflow run Nightly`) isn't looked up: it stays unresolved, so only a
session holding `cut-release` runs it.

Only a line that is one bare `gh` command is looked up. That means:

- the line is that one command, with no other command before or after it,
  no pipe, no `&&` or `;`, no subshell, no `!`, no `&` and no comment;
- its first word is `gh` as typed, with no prefix assignment
  (`HOME=/x gh ...`), no wrapper (`env`, `sudo`, `exec`, `arch` and the
  rest) and no backslash;
- every word is one literal, either plain text with no glob, `~`, `$` or
  brace, or wholly single-quoted, or wholly double-quoted with nothing
  expanded; a word mixing quoted and unquoted parts (`o/'r'`) isn't one,
  since zsh brace-expands across quotes;
- the only braces allowed are a whole `{owner}`, `{repo}` or `{branch}`
  segment of a `gh api` path, which gh fills in itself;
- a redirect either duplicates an fd (`2>&1`, `>&2`) or goes to
  `/dev/null`. Any other redirect opens its file before gh starts, so
  `> .git/HEAD` in a repository nested inside another could send git to
  the outer one; `> out.txt` is refused too. A redirect naming a variable
  (`{NAME}>`) and a here-document are refused.

A bare `gh` command runs in the directory the hook payload names, with the
session's own environment, and that's what the lookup reads. Anything around
it could move gh to another repository or host: an assignment to `HOME`, a
`GH_` or `GIT_` variable or `XDG_CONFIG_HOME`, arithmetic that writes one, a
`cd`, a wrapper that changes the directory, the user or the environment. So
every other line keeps the `unlisted-workflow` refusal it had before the
lookup, even where it's harmless: `cd sub && gh run rerun 123` and
`gh run rerun 123 -R o/r; echo done` are both refused for a session that
doesn't hold `cut-release`. Run the re-run as a command of its own to have it
looked up.

Within a bare command, the run or workflow is named exactly when an id is
literal digits, `--job` is given at most once and with no run beside it, a
file name is literal, every flag is one the command has, and the repository
is known: a literal `-R`/`--repo` (`OWNER/REPO` or `HOST/OWNER/REPO`), given
once, a literal owner and repository in the REST path (with a literal
`--hostname` if there is one), or, with neither, the repository of the
payload's directory. A REST path's `{owner}/{repo}` is that directory's
repository too. A full
`https://` endpoint isn't looked up.

The gate also keeps its earlier checks behind that rule: a line that writes
one of those variables, runs `env` with an option or runs a program that
switches user drops the target even before the shape is checked.

The lookup runs only when it could change the verdict. The gate decides the
line as it stands, with every target read as CI, and with every target read
as a release workflow; when the three agree, as for a line already refused
for something else or one a held `cut-release` grant decides whatever the
workflow is, it makes no `gh` call and keeps the `unlisted-workflow` reason.
The verdict log and `niwa gate explain` then show the operation as
unresolved.

The gate reads the repository as gh would at the moment the hook runs. It
follows `cd` but no other change a line makes before the gh call, such as
`git remote set-url` or `gh repo set-default`, so such a line can point gh
at another repository than the one the gate read. The directory and its git
configuration come from the command, so treat them as the command's own
input, not as something the gate vouches for.

The lookup runs the `gh` on `PATH`, with gh's prompts and update notice
turned off. Every lookup of one call shares a 1-second budget and at most
six `gh` calls; past it, gh's process group is killed. A lookup that fails,
whether gh is missing, isn't logged in, can't reach GitHub, answers with an
error or runs out of time, keeps the command unresolved with its own reason:

```text
unresolved (run-lookup); could be release-workflow; retry once gh can read the workflow from GitHub
```

That is the same refusal the command got before the lookup existed, so a
session holding `cut-release` is still decided by it. `niwa gate explain`
looks workflows up the same way.

## When niwa can't decide

`niwa gate` gives itself 1.5 seconds. Time spent looking through a folder that
a command removes comes on top, up to 2.7 seconds in all. When it can't answer
it prints a failure document, verdict `deny` for every session, with `failure`
naming why:

| `failure` | Cause |
|---|---|
| `timeout` | The decision ran past the watchdog's 1.5 s, or 2.7 s with a look through a folder (a stalled read, a slow disk, a busy machine); `cause` says how long the gate waited and what the watchdog allows |
| `panic` | The decision panicked; stderr gets a fixed line, never the panic's text |
| `internal` | The decision returned an error, such as a verdict it couldn't encode |
| `policy` | The `[gate]` policy can't load and the call could be gated; `cause` says why |
| `payload` | The payload is over 1 MiB, isn't a JSON object, has no `tool_name`, or its `tool_input` isn't an object; the payload or its `tool_input` repeats a key, or has a key that differs from a field the gate reads only by case (`TOOL_NAME` beside `tool_name`, `Command` beside `command`); a Bash or Monitor call's `command` is missing, null or not a string; or an edit tool's or Read's path (`notebook_path` for NotebookEdit, `file_path` for the others) is missing, empty or not a string, or the other key is present with a different value |
| `bind` | The call needed the session's binding and it failed: a `session_id` that isn't a session id, a session mapping that exists but can't be read, or an `[authority]` table that can't load for a session that is bound or carries a dispatch marker |

```json
{"schema":"niwa.gate/v1","verdict":"deny","reason":"the gate failed (timeout)","operations":[],"failure":"timeout"}
```

A policy that can't load fails only the calls that could be gated: a command
whose word a recogniser, a command rule or a script entry could match (`gh`,
`git`, a network tool, `niwa`, a script, a shell, an interpreter, `eval`), or
that holds an unresolved operation, any `mcp__` call, any write to a
protected path and any `secret-read`. Everything else gets `none`. A binding that fails likewise
fails only the calls that needed it; a call that needed no binding keeps its
verdict.

### While the policy can't load

A dispatched session sees every call that could be gated denied until the
policy loads again, apart from a fixed set of reads. Without the policy the
gate can't tell most calls apart: a `[gate.commands]` rule can gate any
command, `git` and `gh` carry recognised operations under most subcommands,
and an interpreter or `find -exec` can run anything. So it doesn't guess
which ones the broken table meant to leave alone, and the reads it does let
through are written into niwa, not read from the config.

Two commands always get through, so a blocked session can read why:
`niwa version` and `niwa gate explain ...`. Each must be the line's first
command, with nothing run before it, no assignment prefix, every word
literal, and the command word either the bare `niwa` or the `NIWA_BIN` the
gate itself runs as. Filters after it that couldn't be gated themselves are
fine (`| jq .results`, `2>&1 | head`); a line that writes a file, or that
runs anything gateable before or after, still fails. `explain` reports the
same failure with its `cause` on each result.

With the machine setting at its default, these read-only forms get through
as well:

| Program | Forms |
|---|---|
| `git` | `log`, `show`, `diff`, `status`, `rev-parse`, `ls-files`, `describe`, `merge-base`, `rev-list`, `branch --show-current` |
| `gh` | `pr view`, `pr list`, `pr checks`, `pr diff`, `pr status`, `issue view`, `issue list`, `run view`, `run list`, `repo view` |
| `niwa` | `authority check`, `authority show` |

Each form takes only the flags niwa lists for it: output and selection flags
such as `--oneline`, `-n 5`, `--format=...`, `--stat`, `--json`, `--jq`,
`--template`, `--repo`, `--state` and `--log-failed`. A value given as the
next word must not start with `-`. Operands (revisions, paths, numbers) are
free, and so is anything after a lone `--`. The same rules as the two
diagnostics hold: the form must be the line's first command, the program word
the bare `git`, `gh` or `niwa` (or `NIWA_BIN`), with no assignment prefix, no
wrapper, every word literal and no write target other than `/dev/null`
itself (`git log 2>/dev/null` gets through). git's `--no-pager` (or `-P`)
may come once before a git form (`git --no-pager log -3`); no other program
option may. Later commands on the line must be ones that couldn't be gated
(`| head`, `| jq`).

So these still fail while the policy can't load:

- any other subcommand: `git push`, `git commit`, `git config`, `gh pr merge`,
  `gh api`, `gh alias`, `niwa list`, `niwa apply`;
- a program option before the subcommand other than `--no-pager`:
  `git -c core.pager=x log`, `git --exec-path=... log`, `git -p log`, and
  `git -C dir log`, since another repository's config can name programs git
  runs;
- a flag the form doesn't list, which covers every flag that writes a file,
  runs a program or opens a browser: `git diff --output=...`, `git log
  --output=...`, `--ext-diff`, `--textconv`, `--no-index`, `gh ... --web`,
  `gh pr checks --watch`;
- an assignment prefix (`GIT_DIR=x git log`, `GH_HOST=x gh pr view 1`), a
  wrapper (`env`, `command`, `xargs`), a path as the program word
  (`/usr/bin/git`), a shell or interpreter (`sh -c 'git log'`, `python3`);
- a read after anything else on the line (`ls; git log`, `PATH=/tmp; git
  log`), since an earlier statement could change which program the word
  names;
- any write target but `/dev/null`, a redirect included (`git log > file`,
  `git log 2>/dev/null > file`), so the gate's own files, `workspace.toml`
  and the machine config stay closed;
- every edit tool call to a protected path and every `mcp__` call.

`[global] on_gate_policy_failure` in the machine config sets this:

```toml
# ~/.config/niwa/config.toml
[global]
on_gate_policy_failure = "closed"
```

`"reads"`, the default, lets the forms above through. `"closed"` fails every
call that could be gated, as niwa did before the setting existed; the two
diagnostics still get through. Any other value is invalid: it fails the
policy itself, naming the key, and the reads stay closed. It's a machine key
because the workspace config is the thing that failed to load. When the
machine config is missing, the default applies; one that exists but can't be
read or parsed closes the reads, since it may hold `"closed"`, and so does a
dangling symlink at its path or at any directory above it up to the home
directory. A misspelt key is ignored
like any other unknown `[global]` key, so the default stays without a word.
Check the spelling against this page when you set it; the setting only shows
in a verdict once a workspace policy fails to load. The key's name
starts with neither `gate_` nor `authority_`, so a niwa older than the
setting ignores it and keeps its own closed behaviour. An older niwa that
rewrites the machine config (`niwa config set`) drops keys it doesn't know,
this one included.

A policy failure's reason names the fix and stays under 120 bytes, so a hook
that shows a person only the start of the reason still shows it: `the gate
failed (policy); config didn't load (see cause): fix it, then niwa apply;
niwa gate explain '<cmd>' checks one`. The key that failed is in `cause`.

To recover, read the cause from the denial or from `~/.niwa/gate.log` (every
policy line carries it), fix the config it names, and run `niwa apply` from
the workspace root, which pulls the fix. A cause naming a key the workspace
config does declare, in a niwa older than the config, means the instance's
settings pin that older niwa through `NIWA_BIN`. Putting a niwa that knows
the key at that path restores the instance without an apply.

Denying every session never widens anything. What the hook script does with a
failure for a session niwa didn't dispatch is its own choice: dot-niwa's shim
falls back to the verdict its earlier text-match gate gives, so such a session
loses nothing while niwa is down. The script's own kill should sit above
niwa's 2.7 s (the design sets it at 3 s, inside a 5 s bound for the whole
hook) and treat a missing or invalid answer like a failure document. After its
answer niwa may take up to 100 ms more to write [the step
record](#the-step-record), so a call ends within about 2.8 s.

## The verdict log

`niwa gate` appends one JSON line to `~/.niwa/gate.log` for every hook call
whose verdict is ask or deny, failures included, for every hook call a
role's writes or glob_writes entry let through (its `rule` names the role
and its `reason` the entry), and for every `explain` call. No other `none` from the hook is
logged.

```json
{"time":"2026-12-14T10:02:11Z","call":"hook","session":"4f1c...","instance":"tsuku-3","tool":"Bash","verdict":"deny","rule":"operation:pr-merge","reason":"holds none; needs merge-pr (pr-merge)","operations":["pr-merge"]}
```

| Field | Meaning |
|---|---|
| `time` | When, in UTC |
| `call` | `hook` or `explain` |
| `session` | The payload's or `--session`'s session id |
| `instance` | The instance directory's base name |
| `tool` | The tool name; empty for an `explain` of commands only |
| `verdict`, `rule`, `reason`, `operations` | As in the documents; an `explain` line carries its most restrictive result |
| `failure` | On a failure line only |
| `cause` | On a `policy` or `timeout` failure line only, as in the hook document |

The log never holds command text or arguments: `rule` and `reason` come from
closed vocabularies (where a `gate-write`'s reason shows a path, the log's says
`this path`), and the free-form fields are capped at 128 bytes each.
In those fields a character that doesn't print or shows as nothing (a
control, a bidi mark, a zero-width character, a Hangul filler or a variation
selector) is written as `?`, and no character keeps more than 30 combining
marks. The one exception is the prepended number signs (the Arabic, Syriac
and Kaithi number signs and the Arabic pound and piastre marks): they don't
count as printing, but they show a mark over the digits after them, so they
stay as they are.
`cause` is niwa's own config error or a timeout's wait, never the command; a
config error can quote a value from the config file it names, and `cause` is
capped at 1 KiB.
Each line is under 4 KiB and goes out in a single append, so lines from hooks
running in parallel don't interleave. The file is created with mode 0600.
When it reaches 4 MiB it's renamed to `gate.log.1`, replacing the previous
one, under a lock so only one writer rotates. Every write error is ignored:
the log never changes a verdict.

The log is a record, not a control. A session that floods it pushes old lines
out, and `~/.niwa/` is a protected path, so a session can't edit it with a
tool, but anything outside the gate's view can.

## The step record

The verdict log leaves out what passed. The step record keeps, for each session,
every guarded step the hook decided, the ones that passed included, beside every
answer `niwa authority check` gave about the session. It is there to find a
mistake: a step that was refused though the session seemed to hold the
authority, or a gate and a check that read a grant differently.

```
$ niwa gate record --session 5b1e0c9a-2d7f-4e3a-9c41-7a0e8f6d2b13
2026-12-14 10:01:58  answered for this session: bound, autonomous; holds merge-pr
2026-12-14 10:02:11  pr-merge            passed the gate  holds merge-pr
2026-12-14 10:09:40  pr-merge            denied           holds none; needs merge-pr (pr-merge)   [<< disagrees: authority]

The record can have gaps: an entry that couldn't be written in time is missing, so a step that isn't listed doesn't mean nothing happened.
```

`--session` takes a lowercase UUID, and any id the session ran under. A session
resumed under a new id keeps its dispatch, so its entries are shown with those
of the id it was dispatched with, whichever you ask for. An id's
entries are brought in when at least one of them names the dispatch, and then
all of them are. `--json` prints one
[`niwa.gate.record/v1` document](program-results.md#niwagaterecordv1), and
[`ReadGateRecord`](library.md#what-the-gate-decided) gives a Go program the same.
The command exits 0 with a record, an empty one included, 1 when a record is
there and can't be read, and 2 on a usage error. When the session's
record names a dispatch, it also exits 1 when another session's record can't be
read, since niwa can't tell whether that one holds entries of the same dispatch.

### What is recorded

- **A step**: a hook call with at least one guarded step, whether the verdict is
  `none`, `ask` or `deny`. A guarded step is an operation the `[gate]` table or
  niwa's floor decides, or a match of a command rule, the workspace's or niwa's
  own. The entry has the time, the session, the call's verdict and each step's
  name, verdict, reason and the authorities it needs, held or not. It also says
  when the call came from an agent inside the session: such a call carries the
  session's own id, so nothing else tells the two apart. "Passed the gate" isn't
  "ran": the agent's own permissions still decide. An entry lists at most 8
  different steps, the refused and asked ones first, and counts the rest.
- **An answer**: each answer of `niwa authority check`, with the session's state,
  level and authorities, or `unknown` when the check couldn't give one. It was
  given *for* the session; the record doesn't say who asked. A check refused for
  its arguments, or that failed before it found the instance, leaves nothing.

A command with no guarded step leaves no entry, and neither does `niwa gate
explain`. When there is no step the command says "no step recorded". A hook call
that failed before a decision, for a `[gate]` policy or a payload niwa couldn't
read or the watchdog, isn't in the record: those are only in [the verdict
log](#the-verdict-log). A call refused because the session's grant couldn't be
read, for an `[authority]` table that can't load say, is in the record, and its
steps say so. One whose session id isn't a lowercase UUID is not: the record has
no file to put it in.

An entry holds no command text, no argument and no path. Where a refusal shows
the path it is about, the record says `this path`, and a match of a command rule
is recorded as `command-rule` without the rule's words. A match of a rule in
`[gate.tools]` is recorded under the operation it stands for.

The record can have gaps: an entry that couldn't be written in time is missing, so a step that isn't listed doesn't mean nothing happened.

### What a mark means

A step is marked `disagrees` when it read the session's state, its level, or
whether an authority it needs is held, otherwise than the last answer before it
from the same instance. An `unknown` answer is passed over. A mark means look
here, not that something is wrong: a grant that was changed between the two
gives one too. A step refused although its authority is held gives none, since
the two read the same. After an entry of a version this niwa doesn't know, a
step isn't compared until the next answer. Only the steps an entry lists are
compared, not the ones it counts.

The mark compares with an answer before the step. The gate decides a whole
command line before any of it runs, so in a line that runs `niwa authority check`
and then a merge, the merge is compared with the answer before that line, not
with the one the line itself asks for.

### How long it's kept, and how large it gets

Each session id has a file under `~/.niwa/gate-record/`, which only your account
can read. niwa keeps it for 14 days after its last entry, whether the instance is
still there or not, and removes older ones about once a day when it writes to the
record. So the entries of a session that ended are readable for days after. The
one exception is a session that was quiet for its last 13 days or more: its
entries can go within a day of its end.

A file that reaches 512 KiB is set aside and replaces the one set aside before,
so a session keeps at least its newest 512 KiB, about 1,070 long entries, and
takes at most about 1 MiB. A step is around 385 bytes, one with a long reason
around 490, a call with four steps around 790 and an answer around 300. In a
session of 400 tool calls about 64 left an entry, 31 KB in all. At 100 such
sessions a day, 14 days come to 1,400 files and about 44 MB. If every one of
them filled its record it would be about 1.5 GB.

### What it doesn't do

The entry is written after the verdict or the answer has been printed, and
changes neither. The write gives up after 100 ms, on a lock another process
holds, a full disk or a folder it can't write to, and says nothing: that entry is
one of the gaps. The record isn't a control and proves nothing, since nothing
signs it.

## What the gate doesn't cover

The gate reads the command a tool call carries. It doesn't see what a
program does once it runs: a script not listed in `[gate.scripts]` that calls
`gh pr merge` inside, an interpreter's own network calls, the files a script
run by its path writes, a name interpreter code builds at run time or joins
onto a bare directory word (see [Interpreter code](#interpreter-code)), a
program downloaded and run. The code reader also tells strings and comments
from code with a simple per-language lexer, so quoting it doesn't follow (a
Perl `q{}` or `s/'//`, a JavaScript regular expression holding a quote, a
Ruby `%q()` or heredoc, a Lua `[==[` string) can make it miss a call that
follows. What it misses of reads is listed under [Reads of files that can hold
a secret](#reads-of-files-that-can-hold-a-secret). The rest are for the forge (branch protection, required
reviewers on release environments) and the session's own identity to stop.
See the design's "Routes outside a Bash command" for the full map.
