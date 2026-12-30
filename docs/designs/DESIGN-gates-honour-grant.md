---
schema: design/v1
status: Proposed
problem: |
  The workspace gate that decides merges, issue closes and releases for a
  session decides by matching the text of the Bash command, in a 2,400-line awk
  scanner inside a workspace hook script. Text can't say what a command does:
  routes reach a merge or close without the text the scanner looks for (a
  shirabe merge script run through find or xargs, eval and zsh -c text, a
  quoted flag ahead of a gh subcommand in niwa's own watch guard, a failed grant
  lookup that hands a dispatched session the undispatched verdict), and
  ordinary shell refuses where it only looks like a gated command (a case
  pattern read as a glob command name). Each fix adds a pattern and opens the
  next gap. The grant decides correctly once a command is classified; the
  classification is what's broken.
decision: |
  niwa parses every Bash command with mvdan.cc/sh/v3's syntax package, as zsh
  and as bash, and a table-driven walker names the merges, closes, releases
  and protected-file writes it would run, treating case patterns, quoted text
  and assignment values as data. A [gate] table in workspace.toml maps each
  operation in a fixed catalog to an authority, deny, ask or allow; overlays
  only narrow it, and with no table a built-in floor reproduces today's
  rules. The workspace hook becomes a shim that calls niwa gate hook, which
  binds the session through its own records and returns one verdict; any
  failure is denied for a dispatched session and gets today's verdict for
  any other by running today's gate, kept unchanged as the shim's fallback,
  and a command niwa
  can't parse is denied for a dispatched session and asked of any other. Script entry points are matched by file name,
  every tag push is gated, GitHub tool-server calls go through the same
  table, and shirabe's merge script checks the grant itself.
rationale: |
  Only a parse tells data from execution, so it ends the run of text-pattern
  fixes and allows the recorded false positives with no special case.
  Holding policy in niwa gives the hook, the watch guards and shirabe one
  validated declaration. Failing closed for dispatched sessions keeps a
  broken gate from widening a merge. Every verdict reads the grant the
  session holds, never the token it uses, so a per-session GitHub identity
  scoped to that grant fits under the same table; routes a local hook can't
  stop are named with the forge, Actions and identity follow-ups that close
  them.
upstream: docs/prds/PRD-gates-honour-grant.md
---

# DESIGN: gates-honour-grant

## Status

Proposed

## Context and Problem Statement

niwa 0.36.0 added authority grants: `niwa dispatch --grant <authority>` and
`--role <name>` resolve a set of named authorities (`merge-pr`,
`close-issue`, `cut-release`) and write them into the new instance as a record
before the worker launches
([DESIGN-authority-grants](current/DESIGN-authority-grants.md)). The first
version of this design, now implemented, made the grant decide at the gate:
`niwa authority check` binds a session id to its instance's dispatch through
the dispatch-written mapping, the lineage entry or, while capture is pending,
the agent's own session records; dispatch refuses a child wider than its
dispatcher; every settings document niwa writes carries `NIWA_BIN`; and the
workspace gate in tsukumogami/dot-niwa (`gate-online.sh`) asks `check` once for
a command that needs an authority and decides by a fixed table. Those parts
work and this revision keeps them.

What doesn't work is how the gate finds out which authority a command needs.
It reads the command's text. The scanner has grown to roughly 2,400 lines of
awk that track quotes, heredocs, wrappers, globs, brace expansion, `bash -c`
text, interpreter code and a dozen special cases, and it still can't be right,
for the reason niwa#320 sets out: whether a command merges a pull request is a
property of what it runs, not of the characters in it. The open reports show
both failure directions.

**Routes the text misses.** dot-niwa#91: `find ... -exec bash {}` over a
merge script, a merge script name fed to `xargs` through a pipe, and a GraphQL
call the scanner can't read inside `eval` or `zsh -c` text all reach a merge or
close. niwa#752: niwa's own posting guard for `niwa watch` review sessions is a
single `grep -E` whose flag spans stop at a quote, so `gh -R "o/r" pr close 5`
closes. dot-niwa#92: when the grant lookup fails, the gate gives a dispatched
session the verdict for an undispatched one, which allows closes and merge
scripts with no grant check at all.

**Refusals of commands that do nothing gated.** A poll loop of the form
`case "$st" in "verification gate_blocked running"|...) sleep 60;; esac` around
`koto next` and `jq` was refused as "command name is a glob pattern; could be
shirabe merge script merge-exec.sh". A `bash -c` check using
`case "$L" in "leg result: "*"; reason "$TAIL) ...` was refused the same way.
Neither ran a merge. The scanner split the case pattern into a command and
matched its `*` against the merge script names.

**Policy lives in a script.** Which commands need which authority, what's
denied outright (`curl`, `gh repo delete`, `niwa reap`), which instances are
exempt, and which workflows are releases are all written into the hook's awk
and shell. niwa#320 asks for the opposite: a workspace declares an operation
and its decision once, in configuration, and niwa enforces it on the operation
however the command is spelled.

The owner has settled four points this revision must hold to. Gates decide
from the parsed command, and the gate script gets no more text-pattern fixes.
The workspace hook is what enforces; shirabe asks niwa only where niwa is
present. A session acts on the grant it holds, and a brief narrows a grant
only by saying so. Nothing may contradict a future per-session GitHub identity
scoped to the session's grants.

Three limits frame the solution space. A `PreToolUse` hook sees one tool call:
for Bash, the command line the agent typed, never what a script or program it
starts does afterwards. GitHub actions can also arrive through tool calls that
aren't Bash, such as a GitHub tool server. And the threat model stays where
the PRD put it: the record, the mapping and the hook are files the session's
own user can edit, so the gate stops mistakes and injected instructions, not a
session set on going around it. The control that holds against that is a
credential that can't perform the operation.

## Decision Drivers

- **Classify by structure, not text.** A word is a command only when the shell
  would run it. Quoted strings, heredoc bodies, comments and case patterns are
  data, whatever they say.
- **Policy declared once, in niwa's configuration.** The workspace says which
  operations need which authority, or are denied or asked; the hook carries no
  rule of its own, except today's classification frozen as the fallback it
  runs only when niwa fails for a session niwa didn't dispatch.
- **Never more permissive, except where the grant allows or the old reading
  was wrong.** A dispatched session must not gain a route. Measured against
  today's deployed gate, the only verdicts that loosen are a bound session's
  for an authority it holds (literal shell text included, since it's parsed
  as it runs), commands that only mention a gated command in data, and an
  ask given back to a dispatched session that a person is actually prompted
  in.
- **Fail closed for dispatched sessions.** A detached session has nobody at a
  prompt, so an unclassifiable command or a gate that can't reach niwa is a
  deny there, with a reason the session can act on.
- **Keep the gate fast.** It runs before every Bash call; its cost has to be
  bounded and measured.
- **One classifier.** The workspace gate, niwa's watch posting guard and
  shirabe's prediction of the gate should read a command the same way.
- **Compatible with a per-session GitHub identity.** Policy is expressed in
  the grant's authorities, so a later credential scoped to the same
  authorities enforces the same thing at the forge.
- **Each repo ships on its own.** niwa, dot-niwa and shirabe release
  separately. No order of rollout widens anything: a shim shipped before
  the niwa that answers it fails closed, which is safe but stops dispatched
  sessions, so Implementation Approach fixes the order (niwa first).
- **No koto in niwa or the gate; no niwa requirement in shirabe.**

## Considered Options

The first version of this design settled six questions that this revision
keeps as built: the `niwa authority check` command and its
`niwa.authority.check/v1` document; binding a session through the mapping,
the lineage entry or, while capture is pending, the agent's session records;
`NIWA_BIN` in every settings document; the never-wider check at dispatch;
the SessionStart guard that leaves a dispatch's mapping alone; and
`/coordinate` asking `check` for its posture. The
[authority grants guide](../guides/authority-grants.md) documents all of
them. The first version's fourth decision, which kept the awk scanner and
split its verdict in two, is the one this revision replaces. The five
decisions below are new.

### Decision 1: How a command line becomes operations

The gate has to turn one Bash tool command into the operations it would run,
without running it. Claude Code on macOS runs every Bash tool command as
`/bin/zsh -c 'source <snapshot> && setopt NO_EXTENDED_GLOB NO_BARE_GLOB_QUAL
... NO_EQUALS && eval <cmd>'`, so zsh is the shell that runs the line; on
Linux it's usually bash. The classifier lists operations, each resolved or
unresolved, and decides nothing.

Key assumptions:

- niwa raises its `go` directive from 1.25.3 (out of support) to 1.26.0,
  which mvdan.cc/sh v3.15.0 needs, and reviews Go 1.26's GODEBUG defaults.
- `tool_input.command` is the exact text Claude Code evaluates.
- Functions and aliases in the user's shell snapshot that shadow `gh`, `git`
  or `cd` are out of any hook's reach.

#### Chosen: mvdan.cc/sh v3.15.0, zsh and bash readings unioned, a walker driven by tables

niwa pins `mvdan.cc/sh/v3` v3.15.0 and imports only its `syntax` package
(never `expand`, `shell` or `interp`, which expand variables silently, read
the hook's environment or execute). Every command is parsed twice, as zsh
and as bash, and the operations are the union of every reading that parses.
Only the v3.15 zsh mode reads `{gh pr merge 1}`, `repeat` and zsh's short
loops the way zsh runs them; a bash parse reads `{gh` as a command name. The
bash reading covers the one misread found in the zsh mode (`coproc gh pr
merge 1`). When only bash parses and a word has an unpaired edge brace, or
`CLAUDE_CODE_SHELL` or `$SHELL` names zsh, the line is unresolved; when
neither parses, it's one unresolved "unparseable" operation. Where both
parse, the union means a wrong guess about the host shell costs precision,
not safety; where only one parses, the cases above that could hide a command
from the other shell are unresolved, and the differential job below checks
the rest against real shells.

The walker visits every statement (lists, pipelines, blocks, subshells,
loops including zsh's, case item bodies, coprocesses, function bodies defined
in the line), every command substitution wherever it sits (inside double
quotes, assignment values, case subjects, redirect targets, `${x:-$(...)}`),
process substitution, and the eval sinks `${(e)NAME}` and `${NAME@P}`. Case
patterns, quoted text, quoted heredoc bodies, comments, assignment values and
redirect targets are data, but a command substitution, process substitution
or arithmetic expansion inside any of them that the shell expands (in a case
pattern, an unquoted heredoc body, an array subscript, an arithmetic slot,
a double-quoted string) is walked like any other. ANSI-C quoting (`$'...'`)
and locale quoting (`$"..."`) are decoded before a word is matched, so
`$'\x67h'` is `gh`. Wrappers and run-time producers are table rows
with their option grammar: precommands (`command`, `builtin`, `exec`,
`noglob`, `nocorrect`, `coproc`, `repeat`), program wrappers (`env`,
`sudo`, `doas`, `nohup`, `setsid`, `stdbuf`, `nice`, `time`, `timeout`,
`caffeinate`, `arch`, `flock`, `ionice`, `taskset`, `chrt`, `unshare`,
`systemd-run`, `xvfb-run`), shell-text wrappers (`watch`, `script -c`,
`su -c`, `env -S`, `tmux new-session`/`send-keys`, `at` and `batch` reading
stdin) and producers whose words arrive at run time (`xargs`,
`find -exec/-execdir/-ok/-okdir`, `fd -x/-X`, `parallel`). A command that
runs elsewhere (`ssh host CMD`, `docker exec`, `kubectl exec`) has its
remote words read like a wrapper's, and a gated operation found there is
unresolved, with that operation as its `could_be`: it would act with another
machine's credentials, which no local grant covers. The rows start from the awk scanner's lists, which carry its
fixes.

A listed wrapper given an option its row doesn't know is read both ways, as
gh value flags are: once taking the option as a flag alone and once taking
the next word as its value, with every reading kept. No wrapper list is
ever complete, so one catch-all backs it: a command the tables don't know,
or a known wrapper's argv after its own options, whose separate argv words
contain a gated program name
(`gh`, `git`, a listed script) followed, in order, by that program's
operation words (`pr merge`, `release create`, `push` with a tag refspec) is
an unresolved operation whose `could_be` is that operation. A real argv
split like that is rare in a read-only command, and the catch-all reads
only whole argv words, never the text inside one, so a quoted string that
mentions `gh pr merge` stays data. The catch-all also covers a renamed or
linked `gh` or `git`: an unknown command word whose resolved file has the
same device and inode as the `gh` or `git` found on `PATH`, or is a
symlink to one, is read as that program; and an unknown command whose first
argv words are a `gh` operation phrase (`pr merge`, `pr close`,
`issue close`, `issue transfer`, `release create`, `workflow run`, `api`)
is unresolved with that operation as its `could_be`. A copy built
elsewhere, under a name and with an inode the gate doesn't know, is
the agent-written-program residual. Shell builtins and the read-only
commands the tables list (`echo`, `printf`, `grep`, `rg`, `jq`, `cat`,
`sed` without `-i`) count as known, so `echo gh pr merge` is data too.
Program names match on basename after
`./` and directory prefixes, so `./gh` and `/opt/bin/gh` are `gh`. Program
basenames, command-rule words and script names compare with case folded,
since macOS's default volume runs `GH`, `Gh` and `gh` as the same file; gh
and git subcommand words stay exact, as those programs read them.

Literal shell text (`bash`, `sh`, `zsh`, `dash`, `ksh -c`, `eval` of
all-literal words, a literal heredoc, here-string or `echo`/`printf` piped
into a shell, `git -c alias.X=!...`) is parsed again in the dialect of the
shell it names, to depth 4. Shells mvdan/sh can't parse (`fish`, `csh`,
`tcsh`, `nu`, `elvish`, `xonsh`) given `-c` text, a script operand or stdin
are unresolved, with the whole catalog as what they could be. Assignments
to variables git or a shell runs as a command (`GIT_SSH_COMMAND`,
`GIT_PAGER`, `GIT_EDITOR`, `GIT_SEQUENCE_EDITOR`, `GIT_EXTERNAL_DIFF`,
`GIT_ASKPASS`, `GIT_SSH`, `GH_PAGER`, `GH_EDITOR`, `GH_BROWSER`, `BASH_ENV`, `ENV`, `PAGER`, `EDITOR`, `VISUAL`, `PROMPT_COMMAND`)
are an exec slot read as shell text, like the `git -c` keys below. A later `$NAME` resolves to an earlier literal
assignment in the same line only when every statement between them is on a
short allowlist (literal assignments, `export`, `cd` with a literal path,
`echo`, `printf` without `-v`, `true`, `:`, `test`); anything else breaks
it, so the rule needs no list of rebinding statements. Operations found
through an assignment, re-parsed text or a file-name match on a non-literal
directory carry a `via` mark naming how they were found, and the gate never
applies an exemption to them.

An operation is unresolved when a command word is non-literal after
resolution or arrives at run time; when such a word sits in a shell's
script-operand position or in a word a recognizer reads (gh subcommand
words, the `gh api` endpoint, method or fields, `git push` refspecs); when
eval, `-c` or piped text into a shell isn't literal; when a glob command word
could match a gated program, shell, wrapper, interpreter or listed script;
and when a limit trips (256 KiB input, depth 4, 1,000 operations, a budget
of 200,000 walker steps, a parser panic caught by `recover()`). The limits
count work, not time, so the same command gets the same answer on every
host; the 1.5 s watchdog is the only clock, and the benchmark asserts that
the largest input inside the limits finishes in under a third of it on the
slowest CI runner, so the step budget trips first. Each unresolved operation names
what it could be, so the refusal says what to rewrite.

`gh` subcommand words are found past a table of gh's value-taking flags, so
`gh -R "o/r" pr close 5` is a close (niwa#752); an unknown flag forks both
readings, up to eight. A `gh api graphql` query given literally is read by a
small GraphQL lexer for the catalog's mutation names; one from `@file`, `@-`,
`--input` or an expansion is unresolved, naming merge and close.

Inline interpreter code (`python -c`, `node -e`, `perl -e`, `ruby -e`,
`osascript -e`, awk programs that call `system`, and the same interpreters
fed a literal heredoc) is another language no shell parser reads. It gets a
mention reading generated from the operation catalog: a gated program
followed by its operation's words, a mutation or script name, a denied
operation's words in any order, the forge's API host or a gated REST path
(`api.github.com`, `/pulls/<n>/merge`, `/releases`, `/git/refs`), or a
token variable (`GH_TOKEN`, `GITHUB_TOKEN`). Reach-out names (listed in
the next sentence) match as whole identifiers (backquote and `qx` forms as
syntax) in code position, found by a per-language
tokenizer that skips string literals and comments, so `exec` inside the
text `merge-exec.sh` or `http` inside a URL string is not a reach-out; the
corpus carries those cases. A mention counts only when the same code also
names a way to reach outside the interpreter, from a per-language table: a
process call (`subprocess`, `os.system`, `os.popen`, `os.exec*`,
`os.spawn*`, `pty.spawn`, `child_process`, `system`, `exec`, `spawn`,
`popen`, `IO.popen`, `Open3`, `os.execute`, `io.popen`, `shell_exec`,
`passthru`, `proc_open`, `do shell script`, `doShellScript`,
`Deno.Command`, `Deno.run`, `Bun.spawn`, Bun's `$` template, and backquotes
and `qx`/`%x` in perl, ruby and php), a network call (`urllib`, `http.client`,
`requests`, `socket`, `fetch`, `http`, `https`, `net/http`, `LWP`,
`Net::HTTP`), a foreign-function call (`ctypes`, `ffi`), or run-time code
(`eval`, `exec`, `compile`, `__import__`, `Function`, `require` of a
non-literal name). A mention in code that names none of these is treated
as data. That is a judgement about likely code, not a proof: a reach-out the
table doesn't list (a module runner such as `python -m timeit`, an
assembled name) runs the words, which is the interpreter residual the
differential job grows the table against. Code reaching the interpreter on
stdin, from a here-string, heredoc or pipe, is read the same way as `-c`
code. A counted mention can only yield an
unresolved operation; no counted mention yields an ungated interpreter call.
This is the one place text decides, and it can only say "can't tell". Calling
all inline code unresolved would deny every dispatched
`python3 -c 'import json...'`; reading every mention would deny a script that
only edits a document naming a merge script, which is how the workspace's
third recorded misread happened.

The interpreter rows match by family, so a versioned name (`python3.12`,
`node20`) or an absolute path reads as its family. The families are python,
node, deno, bun, perl, ruby, php (`-r`), lua, tcl, osascript and awk in all
its forms (`gawk`, `mawk`, `nawk`), whose exec table includes `system`,
`| getline` and `print |`; perl's adds the pipe forms of `open`. An
interpreter the table doesn't list gets no reading and is a named residual.

Some known commands take a string they run, and those slots are table rows
too, read as shell text like `bash -c`: `git rebase -x`/`--exec`,
`git submodule foreach`, `git bisect run`, a `git -c` value for a key that
names a command (`core.pager`, `core.editor`, `core.sshCommand`,
`core.fsmonitor`, `core.hooksPath`, `gpg.program`, `filter.*`,
`sequence.editor`, `diff.external`, `*.textconv`, `credential.helper`,
`alias.*`, the same keys the `git config` ask rules name),
`git filter-branch` filters, `git difftool --extcmd`, `trap` handler text, an `alias` definition's value,
`tar --to-command`/`-I`/`--use-compress-program`, `rsync -e`, `rg --pre`,
and `ssh -o ProxyCommand`. A GNU `sed` script holding the `e` command or the
`e` flag is unresolved. A slot like these that the table doesn't list is a
named residual. In-line `setopt`, `unsetopt`, `emulate`, `shopt` and
`enable` change how the rest of the line parses (glob qualifiers that run
code, aliases expanded in-line), so a line holding any of them is
unresolved, with the whole catalog as what it could be. An in-line `alias`
definition is read twice: its value as shell text (an exec slot), and its
name as a word the walker expands wherever it is a command word later in
the same input, so `alias g=gh` then `g pr merge 12` reads as
`gh pr merge 12`; a non-literal alias value makes later uses of the name
unresolved. A word a recogniser reads (a `gh` or `git` subcommand, an
operation word, a refspec, an endpoint) that holds an unquoted glob,
brace or tilde expansion is non-literal, so the operation is unresolved
with the recogniser's `could_be`; so is a `gh` subcommand under a gated
group (`pr`, `issue`, `release`, `workflow`, `run`, `repo`, `ruleset`)
that gh doesn't define.

#### Alternatives Considered

**mvdan/sh v3.13.1, bash first with a zsh fallback, staying on Go 1.25.**
A bash parse succeeds on `{gh pr merge 1}` as a command named `{gh`, so zsh
is never consulted and hand rules have to recover the meaning; zsh short
loops come out unresolved; nesting caps and panic guards have to be built by
hand. Rejected because its one saving keeps niwa on an unsupported Go. It
stays the named fallback if the Go bump is refused, with its edge-brace rule
kept as the guard on the bash-only path.

**A hand-written Go tokenizer ported from the awk scanner.** No dependency
and no Go bump, but it is text inspection, which the owner ruled out. Probes
show today's scanner allows `${x:-$(gh pr merge 1)}` and `{gh pr merge 1}`,
and it fails open where a parser fails closed: what it doesn't model it reads
as ordinary words. Rejected. Its tables and its 2,063-line test file come
across as walker data and as the regression corpus.

**tree-sitter-bash through cgo or wasm.** It has no zsh grammar and misreads
`{gh ...}` and `repeat` the way a bash parse does; cgo breaks the
`CGO_ENABLED=0` release build, and wasm recompiles in every hook process.
Its error tolerance only improves reason text when one unresolved operation
already decides. Rejected.

### Decision 2: Where policy lives and what shape it takes

niwa#320 asks for policy declared once in configuration. niwa already has a
model for layered, safety-relevant config in `[authority]`: the base
declares, the overlay and machine layers can only narrow, an unknown key is
an invalid value, `niwa apply` warns and dispatch refuses, and
`niwa authority check` reads it live (process start about 4.4 ms, full
policy load about 1 ms more, measured on niwa 0.53.0). Every rule in
today's gate is public except `GATE_MERGE_EXEMPT_INSTANCE`, which is per
host and widens.

Key assumptions:

- The exemption can move to the machine config, since it names one merging
  coordinator per host.
- Gate policy read live is consistent with the PRD's rule that no grant
  changes while a session runs (R25), since that rule is about grants, and
  roles are already read live.

#### Chosen: an operation catalog in niwa, a `[gate]` table for decisions and data, read live in process

niwa owns a fixed catalog of operations it can recognise in a parsed command:
`pr-merge`, `pr-close`, `issue-close`, `release-create`, `release-workflow`,
`tag-push`, `protected-push`, `force-push`, `repo-delete`, `forge-settings`, `gate-write`
and `secret-read`,
plus `script`, the operation a match on a named script entry point gives,
carrying the authority its `[gate.scripts]` key names. Each carries the
verdict a session niwa didn't dispatch gets, defaulting to today's
(`force-push` asks, `repo-delete`, `forge-settings`, `gate-write` and `secret-read` deny, `script` allows).
The workspace's `[gate]` table, beside `[authority]` in `workspace.toml`,
maps each operation to an authority or to `deny`, `ask` or `allow`, lists
plain command rules by argv prefix (`curl`, `gh alias set`, `niwa reap`,
`gh auth switch`), and supplies the data recognisers need: script entry
points, release workflows, protected branches, and the
GitHub tool table (Decision 4). A workspace can't invent an operation; adding
one is a niwa release, by design, so policy can't drift back into match
patterns.

Layering and validation copy `[authority]`. The overlay and machine layers
may only make an operation stricter or add entries, never remove one. The
permitted changes are `allow` to anything, `ask` to `deny`, and an authority
to `deny`; `authority` and `ask` aren't ordered against each other (one is
looser for a holder, the other for a session at a prompt), so neither may
replace the other. A layer value that would widen is dropped with a warning
and the lower layer's value stands; it never makes the policy invalid. The single widening key is
`[global] gate_exempt_instances` in the machine config, replacing
`GATE_MERGE_EXEMPT_INSTANCE`: a list of instance directory names, matched
against the base name of the instance the hook resolves (the nearest
ancestor of `-C` holding `.niwa/`), compared exactly. As today, it lifts a merge alone to allow in
a listed instance, for sessions niwa didn't dispatch only, and never touches a
close, a release, or a deny or ask rule. With `[gate]` absent, niwa applies a built-in
floor and warns. The floor maps `pr-merge` to `merge-pr`, `pr-close` and
`issue-close` to `close-issue`, and `release-create`, `release-workflow`
and `tag-push` to `cut-release`, and keeps every other operation's built-in
default (`force-push` ask, `repo-delete`, `forge-settings`, `gate-write` and `secret-read` deny,
`protected-push` allow). Its built-in script names are `merge-exec.sh`,
`land-merge.sh` and `coord-merge.sh` under `merge-pr`, so a dispatched
session without the grant is still denied the merge script, as today; its
command rules are today's (`curl`, `wget`, `nc`, `ncat`, `netcat`,
`gh repo delete` and `niwa reap` deny, `gh auth switch` and
`unset GH_TOKEN` ask); its `[gate.tools]` is the example table below,
`forge_servers` and `read` included; its release workflows the names the example `[gate.release]` lists; and it
declares no protected branches. A policy that can't load at gate time is a niwa
failure for commands that could be gated (defined under Key Interfaces);
plain commands still run, so a typo doesn't lock every worker out of Bash.

`niwa gate` loads policy through the loader `niwa authority check` already
uses and hands the same in-memory config to the binding, so there's no
second process, parse or file.

#### Alternatives Considered

**A generic rules list (`[[gate.rule]]` matchers mapped to decisions), with
the overlay appending freely and holding the exemption.** Rejected because it
moves spelling-level pattern authoring from awk into TOML, the failure
niwa#320 describes; a typo widens policy with no floor; and free appends
plus an overlay exemption break the narrow-only contract `[authority]` set.

**Materialize the resolved policy into an instance file at apply or
dispatch.** Rejected because the file goes stale between applies and breaks
the guide's promise that nothing needs running after a config change, to
save about 1 ms the binding spends loading the same config anyway.

**A separate `.niwa/gate.toml`.** Rejected: another file, schema and
discovery step for no gain, and replacing a whole file from an overlay could
widen policy.

### Decision 3: The hook's shape, its budget and its failures

The gate runs before every Bash call. Claude Code runs matching hooks in
parallel and combines them deny over ask over allow; a hook that times out,
crashes or prints invalid JSON doesn't block, and a dispatched worker under
`bypassPermissions` treats a hook's ask as allow. Today's gate costs 16.5 ms
p50 on an ungated command and 34 ms on a gated one; a niwa process starts in
about 4 ms and the parse takes microseconds.

Key assumptions:

- The settings `env` block reaches hook processes, as `NIWA_BIN` already
  relies on.
- An idle M-series Mac is close enough to set the budget; the targets keep
  two to three times headroom.

#### Chosen: a thin workspace shim that calls `niwa gate hook` on every call and fails closed by session marker

dot-niwa's `gate-online.sh` becomes a bash shim whose normal path, about 70
lines, holds no rule, no jq program and no text matching. Beside it the
shim carries today's classification, the awk scanner and the jq it needs,
frozen as the failure fallback; that code runs only when niwa fails and the
session isn't dispatched (below), and never otherwise. It sets an ERR/EXIT trap, finds
niwa (`NIWA_BIN` when set and absolute, then `command -v niwa` when that
is absolute), calls only shell builtins and absolute paths itself, and pipes the
payload to `niwa gate hook -C <directory of $0>`, so the instance comes from
where the shim is installed, never from the payload's `cwd`. `gate` is a new
top-level command, so an old niwa exits 1 with "unknown command" instead of
printing help. niwa prints one `niwa.gate/v1` answer (verdict `none`, `ask`
or `deny`, and a reason); the shim validates it, never emits allow (no output
leaves Claude Code's own permissions in charge), and turns every deny into
exit 2, which blocks under `bypassPermissions`.

Every way of not getting a valid answer ends the same way: a dispatched
session is denied, and any other gets today's verdict, which the shim
reproduces without niwa. That keeps PRD R12 for an undispatched session
whatever stops niwa answering, a `SIGSTOP` the session sends itself
included. The shim gets there by running today's gate: it keeps the
classification in dot-niwa's current `gate-online.sh` (the awk scanner,
with its quote stripping and its reading of glob words as matches) as its
fallback path, unchanged, and an undispatched session gets exactly the
verdict that code gives, deny, ask or none. So the claim that such a
session gets nothing it wouldn't get today holds by construction: it is
today's code, given the same payload. The fallback is frozen: it takes no
fixes and no new patterns, it runs only when niwa can't answer, and it is
never consulted for a dispatched session, so it isn't the text-pattern gate
coming back. Its known false positives (the two refused poll loops) recur
only while niwa is down, as they do today. Today's gate makes its own niwa
call for the grant lookup, which must not spend the hook's limit a second
time: the shim runs the fallback with niwa made unreachable to it (the
`NIWA_BIN` it was given cleared and the niwa it found kept off the
fallback's lookup), so that call fails at once and the scanner takes its
no-niwa path, the one R14's pinned payloads are checked against; the
fallback gets whatever remains of the 5 s whole-hook bound, and running out
gives deny, never ask. Exactly how to hide niwa from the unchanged script
without hiding the `jq` and other tools on the same `PATH` directory is an
open implementation point for Phase 5, checked by the R14 payload tests.
The shim calls a session dispatched
when `NIWA_DISPATCH_MODE` is non-empty or the instance holds
`.niwa/authority.json`; the record test catches a dispatched session resumed
by hand, which loses the variable. That closes dot-niwa#92. niwa applies the
same markers when it does answer: a session carrying one that `check` calls
`not-dispatched` is judged as `record-unusable`. And niwa reads the
session's current `permission_mode` from the payload, so an ask reaches a
dispatched session only when a person is prompted there.

Budget, whole hook, warm host: ungated 12 ms p50 and 25 ms p99; gated 18 ms
and 35 ms; the shim alone against a stub niwa 5 ms and 10 ms. Hard bounds:
niwa's own watchdog at 1.5 s, the shim's kill at 3 s, the whole hook within
5 s. A missed percentile fails CI and changes no verdict; a hard bound gives
the failure verdict.

#### Alternatives Considered

**niwa installs the gate hook itself and dot-niwa's script retires.** It
could carry `timeout` and `onFailure` and cover the workspace root.
Rejected: it contradicts the owner's ruling that the workspace hook enforces,
and a hook that needs niwa can't deny when niwa is missing, since the
harness runs the tool when a hook fails. Its gains arrive through two small
niwa changes instead: `timeout` and `on_failure` on workspace hook entries
(Phase 4) and, if the probe calls for it, the backstop hook (Phase 4b).

**A shim that calls niwa only sometimes.** Skipping by session class would
let undispatched sessions do what they're denied today (`curl`, repo
delete, `niwa reap`); a cache keyed on the exact command costs 11.5 ms to
compute its key, more than the niwa call it saves, and is a file the agent
can write. Rejected. Its one good idea, parse first and bind only for gated
commands, lives inside `niwa gate`.

**A second, niwa-written backstop hook in every dispatched launch, built
now.** It can only tighten, but once the shim's trap exists its only extra
coverage is a shim that can't run at all (a session killing its own hook is
a residual, see Residual risks and boundaries), and it adds version skew for a long session's life. Deferred, with two
conditions that build it: a probe showing Claude Code doesn't block a hook
that times out or crashes under `onFailure: block`, or a dispatched session's
settings found without the shim entry.

### Decision 4: Routes the command parse can't see

Some routes reach a merge, close or release without a typed command the gate
can classify: script files that do it inside (`merge-exec.sh` is the only
caller of `gh pr merge` in shirabe, and `/execute` runs it by absolute
path), tag pushes (on niwa a `v*` tag push is a complete release), pushes to
a default branch, GitHub tool-server calls, and API calls made inside
programs. Every instance today gets the same promoted `GH_TOKEN`, so every
session acts as the owner, and GitHub can't scope a token to merging alone.

Key assumptions:

- Claude Code fires `PreToolUse` for tool-server calls with `tool_name`,
  `tool_input` and `session_id` and honours `^mcp__` matchers, as niwa's
  watch containment already relies on.
- `NIWA_DISPATCH_MODE` stays the variable every dispatch sets and every
  launch clears.

#### Chosen: a layered route map, each route in one named place

Script entry points are matched by name in the hook: `[gate]` lists
`merge-exec.sh`, `land-merge.sh` and `coord-merge.sh` under `merge-pr`, and
the gate matches the file name of the resolved command word, or of a shell's
script operand or a sourced file, even when the directory part is a variable.
A command word that could name one through an expansion or glob is
unresolved. Script bodies are never read: the plugin cache is writable by the
session, new plugin versions land while sessions run, and scripts find their
siblings at run time, so a read at hook time proves nothing about the run.

`merge-exec.sh` also asks niwa itself before it merges, in shirabe, as
defence in depth. A session id the script reads from its environment can be
spoofed, so an id niwa can't map never counts as `not-dispatched` where that
would permit more: it is unresolved. The script finds its instance as the
nearest ancestor of its working directory holding `.niwa/` and runs
`niwa authority check --point merge-pr --session "$CLAUDE_CODE_SESSION_ID"
-C <that instance>`. It merges on exactly two answers:

- `bound`, with the gate table's one allow cell (`merge-pr` held, decider
  `session`, author exclusion `off`);
- `not-dispatched` confirmed by the instance: the instance holds no
  `.niwa/authority.json` and `NIWA_DISPATCH_MODE` is empty (the marker test
  passes), so no dispatch could own the session; it then behaves as today.

Every other case is unresolved and refuses: `not-dispatched` in an
instance whose record exists or with the dispatch variable set (an
unmapped or spoofed id), `record-unusable`, no instance found from its
working directory, `CLAUDE_CODE_SESSION_ID` unset, or a failed call. The
refusal names the direct `gh pr merge <n>` command, which the hook decides
with the session id Claude Code puts in the hook payload, an id the
session's shell can't set, by the gate table in Verdicts: allow only for a
bound session holding `merge-pr`, deny for any other dispatched session,
and for a session niwa didn't dispatch today's verdict, which is deny
outside an exempt instance (PRD R12: "Sessions niwa didn't dispatch keep
today's verdict"; today's gate denies `gh pr merge` everywhere but the
exempt instances). A script can't prompt, so the refusal never stands in
for an ask. With niwa missing, the script runs the marker test (walking up
from its working directory) and refuses when it says dispatched, else
behaves as today.

The instance check is a working-directory read, and the session controls
its working directory, so it narrows the script without bounding it. A
planted `.niwa/` directory gets past the "no instance" refusal only as far
as niwa accepts it: `check -C` on a directory niwa can't load as an
instance fails, and a failed call refuses. A planted directory niwa does
load, with no `.niwa/authority.json`, run with `NIWA_DISPATCH_MODE` unset,
reads as `not-dispatched` and the script merges. What a planted instance
can't get past is the hook: the hook binds through the payload's session id
and that session's own mapping, lineage entry and records under `~/.niwa/`
and the workspace root's `.niwa/`, which are protected paths, not through
the command's working directory, and it decides the released script by file
name. So a planted instance reaches only a copy of the script under a name
the hook doesn't list, the agent-written-script residual, along with a copy
the session edited, an older cached release without the check, and a
session that hides niwa (unsets `NIWA_BIN`, strips `PATH`) and works
outside any instance. The hook doesn't depend on the script; see Residual
risks and boundaries.

Every tag push is decided under `cut-release`, whatever the tag is named:
the gate reads it from `git push` arguments and, for a bare name, from the
repository's refs (Key Interfaces). Pushes to a protected branch are
recognised from explicit destinations, but this workspace ships that rule
off and leaves it to the forge's branch rules. Those rules can be bypassed
by an admin token today, and every session holds one, so they aren't a
control against a session until the forge rules in Residual risks and
boundaries land.
GitHub tool-server calls go through the same shim, registered for `^mcp__`
beside `Bash` and matched on the tool part of `mcp__<server>__<tool>`
against `[gate]`'s tool table on every server, since server names are the
configurer's choice. The shim is also registered for `Monitor`, whose
command is classified like a Bash command, and for the edit tools, where it
denies every session a write to the gate's own files (the shim,
settings documents, the authority record, the config); without that, one
injected "fix the hook" instruction carried out through `Write` would turn
the gate off. API calls inside programs, undeclared or
renamed scripts, git and gh aliases, git config push settings and a session
set on going around the gate are written down as out of reach and left to the
forge and a per-session identity.

Every verdict keys on the session id and the grant `check` binds it to,
never on which token is present. The gate reads, injects and assumes no
credential, and policy is written in the grant's authorities, so a later
per-session GitHub identity maps each authority to token permissions and
forge rules without changing any verdict's inputs.

#### Alternatives Considered

**Read and parse script bodies.** Rejected: it reaches only shell, so an
injected instruction moves to Python; shirabe's own `gh "$@"` wrappers and
ordinary repo scripts would come back unresolved and deny dispatched
coordinators; and the session can rewrite the file between the read and the
run. A CI test that parses shirabe's released scripts and fails when an
undeclared one reaches a gated operation survives from it.

**A Bash-only gate covering the PRD's table and the three scripts.**
Rejected: it leaves a literal tag push, which is a full release, and a
tool-server merge with no rule, and leaves `/execute`'s path to
`merge-exec.sh` asking nothing.

**Rely on each script asking niwa, and drop the name table.** Rejected: the
script route would depend on shirabe cooperating, against the ruling that the
workspace hook enforces, and versions without the check stay in the plugin
cache, so dispatched sessions would lose today's deny by name.

### Decision 5: Sharing the classifier

Three readers classify commands: the workspace gate; niwa's watch guards for
review sessions (a `grep -E` posting guard, niwa#752, and a string-split
session-command deny); and shirabe's `posture-read.sh`, which predicts the
gate's verdict for `/coordinate` and today reads the hook's text. shirabe
must run without niwa.

Key assumptions:

- One explain call fits inside `posture-read.sh`'s existing 3-second lookup
  bound; if not, shirabe treats it as a failed lookup and falls back.

#### Chosen: one Go package, imported by niwa's guards and exposed to shirabe through `niwa gate explain`

The classifier is one internal package that returns operations and decides
nothing. `niwa gate hook` adds `[gate]` policy and the binding. The watch
guards import the package and apply a fixed review rule list (no posting,
merging or closing, no session commands, unresolved denied); they read no
`[gate]` table and no grant, so neither can loosen a review session. This
replaces the posting guard's grep and closes niwa#752. `niwa gate explain
--json` runs the hook's own decide function on commands it's given and prints
`niwa.gate.explain/v1`: the operations, the verdict, the rule that produced
it, the reason and the `check` answer used. `posture-read.sh` asks it where
niwa has it, falls back to `authority check` with its own table on an older
niwa, and uses either for a `bound` session, plus merge under
`record-unusable`, which reads `deny`. Every other case (`not-dispatched`,
a failed lookup, close and release under `record-unusable`, no niwa) keeps
today's reading under today's hook and reports `confirm` under the shim,
which holds no rules to read (its frozen failure fallback isn't policy and
isn't read).

#### Alternatives Considered

**The Go package only.** Rejected: shirabe's prediction would stay a copy of
the gate's decision that can't see `[gate]` rows or exemptions, and once the
gate is a shim there's no hook text left for it to read.

**A subcommand for every reader, the watch guards included.** Rejected: it
ties review-session containment to the workspace policy and grant path, which
a review session must not depend on.

**Export the rule data and reimplement it in bash for shirabe.** Rejected:
it brings back text matching of shell in a script and leaves two classifiers
to drift apart.

## Decision Outcome

niwa takes over classification and policy, and the workspace hook keeps
enforcing. A dot-niwa shim hands every Bash call and every tool-server call
to `niwa gate hook`. niwa parses the command as zsh and as bash, walks the
tree for the commands that would run, and names their operations from a
fixed catalog. It then reads the workspace's `[gate]` table and, only when
an operation needs an authority, is unresolved or would get an ask, binds
the session through the existing
`authority check` path and decides by the table the first version built. The
shim fails closed for dispatched sessions whenever niwa can't answer.
`merge-exec.sh` checks the grant itself where niwa is present.

The pieces close each open report the same way, by structure. A case pattern
or quoted string is data, so both false positives are allowed. A quoted flag
value is one word, so niwa#752's close is read. `find -exec bash {}`, `xargs
bash`, eval and `zsh -c` text are either parsed or unresolved, so
dot-niwa#91's routes are decided. A failed niwa denies a dispatched session,
so dot-niwa#92 closes. Policy sits in one table niwa validates and layers.
The gate's verdicts depend on the session's grant and nothing else, so a
per-session GitHub identity can arrive later without changing them.

Three moves loosen on purpose, the three the decision drivers allow.
Commands that only mention a gated command in data stop asking. A merge in
literal `bash -c`, `zsh -c` or `eval` text is parsed exactly as it runs, so
it takes the session's grant instead of being denied to every dispatched
session. And a dispatched session whose person is at the prompt gets the
PRD's ask back where today's gate denies. Everything else moves toward deny
for dispatched sessions. (Plain commands keep running when policy fails to
load, but that's no loosening: today's policy can't fail to load.)

The PRD is amended to match. Tag pushes, `gh pr close`, release workflow
dispatches and tool-server calls join the gated routes; a failed niwa denies
a dispatched session instead of keeping today's verdict; the gate has a
latency budget instead of calling niwa only for matched commands; shirabe's
merge script checks the grant itself; and the exemption list moves to the
machine configuration.

## Solution Architecture

### Overview

```
Claude Code PreToolUse (Bash, Monitor, Edit, Write, MultiEdit, NotebookEdit, ^mcp__)
  -> <instance>/.claude/hooks/pre_tool_use/gate-online.sh   (dot-niwa shim)
       find niwa (NIWA_BIN, then PATH); none -> fallback
       niwa gate hook -C dirname($0) < payload            (3 s kill)
         Bash, Monitor: shellops.Classify(command)
         Edit, Write...: protected-path check on file_path
         Read: secret-read check on file_path, where the hook runs for it
         mcp__*: [gate.tools] lookup
           -> operations [{kind, resolved, could_be, via, argv}]
         gate policy ([gate], overlay, machine)            (in process)
         binding (authority check), when an operation needs an authority,
           is unresolved, or the verdict would be ask
         -> niwa.gate/v1 {verdict: none|ask|deny, reason}
       validate; deny -> exit 2; ask -> fixed JSON; none -> no output
       any failure -> dispatched ? deny : today's gate-online.sh verdict

niwa watch guard-bash   -> shellops.Classify -> fixed review rules
niwa gate explain --json -> same decide function -> posture-read.sh
merge-exec.sh           -> niwa authority check --point merge-pr --session -C <instance> (when niwa is reachable; unconfirmed = refuse)
```

### Components

**niwa**

- `internal/shellops` (new): the classifier. `Classify(cmd string, opts)
  Result` parses with `mvdan.cc/sh/v3/syntax` as zsh and as bash, walks
  each tree, and returns operations plus the raw write targets and the
  bare-name `git push` ref targets, each with the working directory it
  resolves against. It holds the wrapper and producer
  tables, the gh value-flag table, the GraphQL lexer, the `git push` refspec
  reader, the literal-assignment resolver, the interpreter mention reading,
  the operation names and their recognisers (the catalog's matching half),
  and a `posting` recogniser (`gh pr comment`, `gh issue comment`,
  `gh pr review`, and `gh api` writes to comment and review paths) that only
  the watch guards ask for. `opts` carries the policy data recognisers read:
  script names, release workflows, protected branches, the
  read-only command list and which recognisers to run, plus an
  `Identify func(word string) string` that names an unknown command word
  `gh` or `git` by `PATH` lookup, symlink and device/inode (the catch-all's
  linked-copy rule). The standard implementation, `shellops.FileIdentify`,
  ships with the classifier in Phase 1 as a separate function `Classify`
  never calls on its own; `internal/gate` and the watch guards both pass
  it. `Classify` imports nothing from config, authority, gate or cli, does
  no filesystem access except through the `Identify` it's given, and
  decides nothing.
- `internal/gate` (new): the deciding half of the catalog (each operation's
  undispatched verdict and allowed mappings; `gate-write`, `secret-read`, `forge-settings` and `repo-delete`
  accept only `deny`), the `Policy` type that `internal/config` builds from
  `[gate]` (config imports gate, never the reverse), the protected-path
  resolver (symlinks, inode, case, glob), the tool-payload classifier, the
  verdict table, and the `niwa.gate/v1` and `niwa.gate.explain/v1`
  document types. `Decide(ops, policy, bind func() (Binding, error), mode)
  Verdict` is the one function both `hook` and `explain` call; `bind` is
  called only under the binding conditions below, so a call with no
  operation never reaches the lineage store, and `mode` is the payload's
  permission mode, or the sentinel `ModeUnknown` from `explain`, under which
  `Decide` skips the ask rule and marks each ask it would have turned to
  deny (an empty mode from a payload still means deny).
- `internal/config/gate.go` (new): parses and validates `[gate]` in the base
  config, the overlay's narrowing `[gate]`, and the machine config's
  `[global] gate_exempt_instances`, under the `[authority]` rules (untyped
  decode, unknown key invalid, unknown operation name dropped with a
  warning, an omitted operation taking its floor mapping).
- `internal/cli/gate.go` (new): `niwa gate hook` and `niwa gate explain`.
  Both skip `rootPersistentPreRun`, run under a 1.5 s watchdog that prints
  the failure verdict as a `niwa.gate/v1` document and exits 0, and reuse the loader and binding of
  `internal/authcheck` in process. `hook` reads the binding only
  when an operation needs an authority, is unresolved, or would get an ask
  (the ask rule needs to know whether the session is dispatched), so a call
  with no operation never reads the lineage store. The binding code is
  an exported function (`authority.Bind`, asked through
  `internal/authcheck`) that returns the `check` document without printing,
  so `authority check`, `gate hook` and `gate explain` share it. The
  instance is the nearest ancestor of `-C` holding `.niwa/`, as for every
  instance-scoped command.
- `internal/gate/log.go` (new): the verdict log in `~/.niwa/gate.log`. One
  line per ask, deny or `explain` call, written with a single `O_APPEND`
  write under 4 KiB so parallel hooks don't interleave, rotated at 4 MiB to
  `gate.log.1` under a lock file, with a failure ignored (Data handling).
- `internal/watch/guardbash.go` and `internal/watch/containment.go`: the
  session-command deny and the posting guard call `shellops.Classify` with a
  fixed review rule list; `postGuardCommand`'s `grep -E` is removed, and its
  hook entry calls `niwa watch guard-bash` under the existing fail-closed
  wrapper.
- `go.mod`: `go 1.26.0`, `mvdan.cc/sh/v3 v3.15.0` pinned exactly,
  `golang.org/x/sys` to the version 1.26 needs, and `godebug` lines for any
  default niwa relies on.
- `internal/config` hook entries: optional `timeout` and `on_failure` on a
  workspace hook entry, written into the Claude settings document, so the
  shim can carry them once Claude Code's behaviour is confirmed.
- Tests: the fixture corpus in `internal/shellops/testdata` (dot-niwa's
  gate test file ported, the issue payloads, both false positives, the zsh
  forms with their real-zsh outcomes, the limit boundaries); a differential
  CI job that runs each corpus line under real zsh 5.9 and bash in a
  disposable container with argv-logging stubs on `PATH` and fails when a
  stub logs a gated call the classifier missed; a nightly fuzz run; a Go
  benchmark over the payload tables below; an end-to-end latency job running
  the built binary through a reference shim kept in niwa's test fixtures
  (dot-niwa's shim is checked against it in Phase 5) against a 500-entry
  lineage fixture; and a test that parses fixture copies of shirabe's released
  scripts and fails when one the table doesn't list reaches a gated
  operation.
- Docs: a new `docs/guides/gate-policy.md` (the `[gate]` table, the catalog,
  `niwa gate hook` and `explain`, the documents, the verdict table, the
  unresolved rule and the failure contract); `docs/guides/authority-grants.md`
  "Writing a gate that honours the grant" rewritten to point at it, with the
  reference checks kept for gates that read by instance.

**dot-niwa**

- `.niwa/hooks/pre_tool_use/gate-online.sh`: replaced by the shim.
- `.niwa/workspace.toml`: the `[gate]` table below, in the same commit as the
  shim; the hook registered for `Bash`, `Monitor`, `Edit`, `Write`,
  `MultiEdit`, `NotebookEdit` and `^mcp__`;
  `GATE_MERGE_EXEMPT_INSTANCE` removed from the env promotion. The
  exemption moves to `[global] gate_exempt_instances` in the merging host's
  machine config.
- `tests/gate-online.test.sh`: rewritten for the shim with a stub niwa
  (answers, exit codes, sleeps, wrong schemas, missing), both dispatched
  markers, the 5-second bound, a timing check, and `bash -n`.

**shirabe**

- `skills/execute/scripts/merge-exec.sh`: the grant check before its
  `gh pr merge` (Decision 4). With niwa reachable it asks
  `check --point merge-pr -C <instance>`, the instance being the nearest
  ancestor of its working directory holding `.niwa/`. It merges on `bound`
  with the gate table's one allow cell, or on `not-dispatched` in an
  instance with no `.niwa/authority.json` and an empty
  `NIWA_DISPATCH_MODE` (then as today). Anything else (an unmapped or
  spoofed id, no instance, the id unset, a failed call) is unresolved: it
  refuses and names the direct `gh pr merge` the hook decides. With niwa
  missing it refuses when the marker test says dispatched and behaves as
  today otherwise. It finds niwa on
  `PATH`, then `NIWA_BIN`, as `posture-read.sh` already does (a different
  order from the shim's on purpose: shirabe keeps its released lookup, and a
  `niwa` planted on a `PATH` directory is a `gate-write` either way), and
  passes the session
  as `--session "$CLAUDE_CODE_SESSION_ID"`, which Claude Code sets in every
  Bash call it runs.
- `skills/coordinate/scripts/posture-read.sh`: asks `niwa gate explain`
  first and uses its answer only when the `check` document inside it is
  `bound`, or is `record-unusable` for merge (`deny`); on an older niwa it asks `authority check` and reads a `bound`
  answer through its own table. For `not-dispatched`, a failed lookup, and
  close and release under `record-unusable` (merge there is `deny`), it
  keeps today's reading: the hook-text reading while today's hook is
  installed, and `confirm` once the shim is, since the shim holds no rules
  to read (its frozen failure fallback isn't policy and isn't read). With no niwa at all it gives the same: today's reading under
  today's hook, `confirm` under the shim.

### Key Interfaces

**`niwa gate hook -C <absolute dir>`** reads one PreToolUse payload on stdin
(`session_id`, `tool_name`, `tool_input`, `permission_mode`) and prints one
line:

```json
{"schema":"niwa.gate/v1","verdict":"deny","reason":"holds merge-pr; needs close-issue (issue-close)","operations":["issue-close"]}
```

In `reason`, a list of authorities is comma-separated with no space
(`holds merge-pr,close-issue`). `verdict` is `none`, `ask` or `deny`. `none` is the PRD's allow: the hook
adds no restriction and Claude Code's own permissions decide. `reason` is
built only from niwa's closed vocabularies, operation and authority names and
the matched `[gate]` entry, never from command text or arguments, and is
capped at 300 bytes. niwa writes nothing to stderr that holds command text;
a recovered panic prints a fixed message. Exit 0 with a document is the only
success; anything else is a failure to the shim.

Operations are named noun first (`pr-merge`, `issue-close`,
`release-create`) and authorities verb first (`merge-pr`, `close-issue`,
`cut-release`). `[gate.operations]` maps the first to the second; a value
that names neither an authority nor `deny`, `ask` or `allow` is invalid
(the policy fails to load). A key that isn't a catalog operation name (a
misspelling, or one a newer niwa added) is dropped with a warning and makes
nothing invalid; any other unknown key in `[gate]` is invalid. An operation
the table omits, or whose key was dropped, takes its floor mapping
(`pr-merge` to `merge-pr` and so on, so a bound holder keeps it), and an
operation the floor doesn't map takes its built-in undispatched default for
every session.

**`niwa gate explain --json --session <id> -C <dir> [--command <text>]...
[--tool <name> --input <json>]`** runs the same decide function and prints
`niwa.gate.explain/v1`: per command, the operations with `kind`,
`resolved`, `could_be`, `via` and `argv`, the verdict, the rule that
produced it (`operation:<name>`, `script:<file name>`, `command:<prefix>`,
`tool:<entry>`, `gate-write`, `unresolved`, `marker` for a not-dispatched
answer judged as record-unusable, `floor`), the reason, and the `check` document used. Fields may be added
without changing the schema string. `explain` has no payload, so it reports
the verdict before the ask rule (under Verdicts) and adds
`ask_needs_prompting_mode: true` to an ask a dispatched session would see
turned to deny in a mode that doesn't prompt. A reader like
`posture-read.sh` maps that ask to its own `confirm`, which is what it
means: the step needs a person.

**`[gate]`**, as dot-niwa would declare it:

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
# protected-push is recognised but not mapped here: the forge holds main.
# An unmapped operation takes its floor mapping, or, where the floor maps
# none, its built-in default for every session (protected-push: allow);
# with `protected = []` it never matches.

[gate.commands]            # argv prefixes, matched on resolved commands
deny = ["curl", "wget", "nc", "ncat", "netcat", "niwa reap",
        "gh alias set", "gh alias import", "gh extension install",
        "gh issue delete", "gh repo edit", "gh secret", "gh variable",
        "gh ruleset create", "gh ruleset edit", "gh ruleset delete"]
ask  = ["gh auth switch", "gh auth token", "git credential", "unset GH_TOKEN",
        "niwa config", "niwa apply", "niwa init", "niwa reset",
        "claude", "codex", "git config alias.", "git config push.",
        "git config core.fsmonitor", "git config core.hooksPath",
        "git config gpg.program", "git config filter.",
        "git config core.pager", "git config core.editor",
        "git config core.sshCommand", "git config sequence.editor",
        "git config diff.external", "git config credential.helper",
        "gh config set pager", "gh config set editor", "gh config set browser"]
# Each "git config <key>" entry also matches "git config set <key>" (git 2.46+).

[gate.scripts]             # script file names, by authority
merge-pr = ["merge-exec.sh", "land-merge.sh", "coord-merge.sh"]

[gate.release]
workflows = ["prepare-release.yml", "prepare-release.yaml", "release-prepare.yml", "release-prepare.yaml", "Prepare Release"]
# no tag pattern: every tag push is tag-push, whatever its name

[gate.branches]
protected = []             # e.g. ["main"]; empty here, the forge holds main

[gate.tools]               # by operation; mcp__<server>__<tool>, matched on <tool> on every server
forge_servers    = ["github"]
pr-merge         = ["merge_pull_request"]
pr-close         = ["update_pull_request:state=closed"]
issue-close      = ["close_issue", "update_issue:state=closed", "issue_write:state=closed"]
release-workflow = ["run_workflow:@release"]
read             = ["get_*", "list_*", "search_*"]
```

Matching rules. A `[gate.commands]` entry is a sequence of literal words
matched against the start of a resolved command's argv after wrappers are
stripped; `unset GH_TOKEN` matches the builtin the same way. Words match
whole, with case folded (Decision 1; only `gh` and `git` subcommand words
are compared exactly), except that an entry's last word ending in `.` matches any argv
word with that prefix, so `git config alias.` matches
`git config alias.m '!gh pr merge'` and `git config --global alias.m ...`
after `git config`'s options are skipped. A
`[gate.scripts]` entry is matched against the file name (last path
component) of a resolved command word, or of the script operand given to a
shell, `source` or `.`, with case folded. The tool names use glob syntax (`*`,
`?`, `[...]`, as Go's `path.Match`). A tool entry is `<tool>` or
`<tool>:<field>=<value>`, where the second matches when a `tool_input`
field of that name, at any depth, equals the value, compared without case;
`:<field>=@release` matches when the
field names a `[gate.release]` workflow, and `run_workflow:@release` is short
for its `workflow_id` field. Each `[gate.tools]` key except `forge_servers`
and `read` is an operation, so a matched tool call is that operation and
`[gate.operations]` decides it like the same operation from Bash. Gated tool entries apply on every server, since
server names are whatever the configurer chose. `forge_servers` adds one
rule: a tool on a listed server that matches no gated and no `read` entry,
including an `update_issue` call with no `state`, is unresolved.

The catalog's recognisers, for the routes the PRD names: `pr-merge` is
`gh pr merge`, `gh api` writes to `.../pulls/<n>/merge` or `.../merges`,
and the GraphQL merge mutations (`mergeBranch` included); `pr-close` and
`issue-close` are `gh pr close`, `gh issue close`, `gh issue transfer`
(an issue-close), `gh api` writes setting `state=closed` on a pull or issue,
and the close mutations, and `pr-close` also covers deleting a remote
branch (`git push --delete`, a `:<branch>` refspec, a `gh api` DELETE on
`.../git/refs/heads/...`), which closes its open pull request;
`gh run rerun` is unresolved, since the run's workflow isn't in the command; `release-create` is `gh release create`,
`gh release edit --draft=false`, a `gh api` POST to `.../releases` and a
PATCH there setting `draft=false`; `release-workflow` is `gh workflow run`
naming a listed workflow (a numeric, non-literal or unlisted id is
unresolved with `release-workflow` as its `could_be`, since a pushed branch
can carry a workflow under any name), a
`gh api` POST to `.../actions/workflows/<id>/dispatches` naming one (any
other id unresolved), and a POST to `repos/<o>/<r>/dispatches`, which is
unresolved since its listener isn't visible;
`tag-push` is every push of a tag, whatever its name: a `git push` refspec
under `refs/tags/`, `--tags`, `--follow-tags`, `--mirror`, `push.followTags`
set by `-c` or a `GIT_CONFIG_KEY_<n>` assignment, a `gh api` write to
`.../git/refs` naming `refs/tags/`, and a bare-name refspec source that
names a tag. A bare name (`git push origin vnext`) can be a branch or a tag,
and only the repository knows which, so `Classify` returns it as a raw ref
target, the way it returns raw write targets, and `internal/gate` resolves
it against the repository the command runs in (the `-C` or working
directory, through the git common directory), reading loose refs and
`packed-refs` without running git: a name under `refs/tags/`, or one the
same command creates with `git tag`, is `tag-push`; a name only under
`refs/heads/` is a branch push; a name found in neither, or a repository
the gate can't resolve, is unresolved with `tag-push` and `protected-push`
as its `could_be` (deny for a dispatched session, ask for any other). There
is no tag-name pattern, so no default can be narrower than the release
workflows' own tag filters; `protected-push` is an explicit destination naming a
`protected` branch; `force-push` is `--force`, `-f`, `--force-with-lease` or
a `+` refspec; `repo-delete` is `gh repo delete` and a `gh api` DELETE on
`repos/<o>/<r>`; `gate-write` is a write to a protected path (below);
`secret-read` is a command or a `Read` call that prints a Claude Code settings
file, an `.mcp.json` or `.niwa/launch-settings.json`, but for the `jq` forms
that print key names, or, for the first and the last, one plain key other than
`env`; `script` is a command word, or the script operand of a shell, `source` or
`.`, whose file name is a `[gate.scripts]` entry (matching rules above).
`niwa dispatch` whose harness isn't literally `claude` (from `--harness`,
`NIWA_DISPATCH_HARNESS`, or unset with a non-Claude default) is a fixed
ask rule, since a Codex worker carries no hook. A
`gh` top-level subcommand gh doesn't define (an extension)
is unresolved. `git -c` and `GIT_CONFIG_*` assignments that set an alias or
push settings are read as literal text, and unresolved when they aren't
literal. A `git` subcommand that is neither one of git's own nor a known
external (`lfs` and the like, a table row) may be an alias or a `git-<name>`
program on `PATH`, so it is unresolved, with `tag-push`, `protected-push`,
`force-push` and `pr-close` (a branch deletion) as what it
could be. The `gh api` recogniser normalises the endpoint before matching
(a leading `/`, a full `https://` URL, a query string, percent-encoding,
`.` and `..` segments, repeated slashes, and case in the owner, repo and
method, and the `-X PUT`, `-XPUT`, `--method=put` spellings all read
alike). A `gh api`
call to a gated path whose fields come from `--input`, a non-literal
`-f`/`-F` value, or a `-F field=@file` value is unresolved. The GraphQL mutation names
are a table row: `mergePullRequest`, `mergeBranch`, `enablePullRequestAutoMerge`,
`closePullRequest`, `closeIssue`, `updateIssue` and `updatePullRequest`
with a literal `state: CLOSED` (a non-literal state is unresolved), and
`createRef` naming `refs/tags/`, plus `enqueuePullRequest` (pr-merge),
`deleteRef` (pr-close, or tag-push for a tag) and `transferIssue`
(issue-close). `forge-settings` is a `gh api` write (any method but GET)
to `.../rulesets`, `.../branches/<b>/protection`, `.../environments`,
`.../actions/permissions`, `.../hooks`, or a PATCH on `repos/<o>/<r>`
itself, and the GraphQL mutations that change rulesets or branch protection:
the forge rules this design leans on are themselves editable with the
token every session holds, so changing them is denied. Other `gh api`
writes are not gated; they are API calls like any a script makes.

A command "could be gated", for the policy-load rule, when its command word
is one a recogniser, a command rule or a script entry can match (`gh`,
`git`, a network tool, `niwa`, a listed script, a shell, an interpreter,
`eval`), or when it holds an unresolved operation. When policy can't load,
the script part of that test uses niwa's built-in script names plus any
command word in a script position (a path ending in `.sh`, or a shell's
operand), since the workspace's list is what failed to load. A tool-server
call (`mcp__*`) always could be gated when policy can't load, and an
edit-tool call could be when its path matches the built-in protected
patterns. A `secret-read`, by a command or by `Read`, needs no policy to be
known, so it fails too.

`niwa reap`'s scratch-workspace allowance stays a niwa built-in refinement of
the `niwa reap` rule, as it is niwa's own command.

**Protected paths.** For `Edit`, `Write`, `MultiEdit` and `NotebookEdit`,
`niwa gate hook` denies every session a write whose resolved path is the
gate's own surface, matched by pattern so no repo, worktree or instance is
missed: any `.claude/settings*.json` and any file under a `.claude/hooks/`
directory anywhere under the workspace root (instance roots, repos and
their checked-in settings, niwa worktrees and native worktrees alike) or
under Claude Code's user directory (`~/.claude/`, or `CLAUDE_CONFIG_DIR`);
every `.niwa/` directory under the workspace root and the root's own, except
`.niwa/worktrees/` checkouts, whose contents are repo files like any other
(their own `.claude/` files are still matched by the pattern above); every
`.niwa-launch/` directory; `~/.config/niwa/` and `~/.niwa/`, the verdict
log included (niwa's own appends never pass through the hook); the niwa
binary the shim resolves, and any file named `niwa` (case folded) in a
directory on the hook's `PATH`, so a stub planted earlier on `PATH` is a
`gate-write`; and Claude Code's shell snapshots and the shell startup files
(`~/.zshrc`, `~/.zshenv`, `~/.bashrc`, `~/.bash_profile`, `~/.profile`);
and git's and gh's own configuration and hooks (`.git/config` and
`.git/hooks/` in any repo, `~/.gitconfig`, `~/.config/git/`,
`~/.config/gh/`), so a push setting or alias written with an edit tool is
caught like one written with `git config`; and what Claude Code loads and
runs on the session's behalf: `~/.claude.json` (and its
`CLAUDE_CONFIG_DIR` twin), every `.mcp.json`, every `.claude/skills/`,
`.claude/commands/` and `.claude/agents/` directory under the workspace
root or the user directory, and the plugin cache under `~/.claude/plugins/`,
so a session can't register a tool server, skill or command that runs a
program it wrote.
A write to a directory that holds any of these (removing, renaming or
replacing it) counts as a write to them. Such a write is the `gate-write`
operation, denied to every session by default, dispatched or not, so it
needs no binding. Any other path gets `none` without a binding. A `Monitor`
call's `command` is classified as a Bash command. Paths are compared after
resolving `..` and every symlink, the final component included, and an
existing file is also compared by device and inode, so neither a symlink nor
a hard link planted beside the instance can point a write at a protected
file under another name. On macOS the comparison uses Unicode case folding
and normalisation as APFS does (so the Kelvin sign matches `k`), since the
default volume opens `.CLAUDE/Settings.json` as `.claude/settings.json`; a
literal glob in a write position (`rm -rf .claude/*`) is expanded against
the filesystem before it's compared, up to 1,000 matches and 10,000
directory entries read (a work count, like the parser's limits, so the
verdict doesn't depend on the host's speed), past
which the write is denied to every session as a `gate-write` (the one
unresolved case denied without regard to dispatch, since the cap is a work
count and can't be reached by host load); and a relative target resolves
against the payload's `cwd` plus any literal `cd` earlier in the line (a
non-literal `cd` makes later relative targets non-literal). `shellops`
returns the raw write targets with that working directory; `internal/gate`
resolves them and compares them with the protected set, so the classifier
never touches the filesystem itself (the linked-copy check reaches it only
through the `Identify` function its caller passes in).

The same set gates Bash. A redirect target (`>`, `>>`, `>|`, `&>`, `<>`),
the destination operand of a write-capable command (`tee`, `cp`, `install`,
`ln`, `chmod`, `chown`, `truncate`, `dd of=`, `sed -i`, `perl -i`), or any
operand of `mv`, `rm`, `rmdir` and `ln`, source included, that resolves to
a protected path or a directory holding one is a `gate-write` operation. A
non-literal target or operand in one of those positions is not resolved to
`gate-write`: guessing every `"$F"` as a possible write to the gate would
deny ordinary scripts, so that case is named in Security Considerations as
a residual, along with a link created earlier in the same command (the
path doesn't exist when the hook reads it) and writes made by a program the
table doesn't list (an interpreter's own file calls, `rsync`, `tar -x`).

### Verdicts

An operation mapped to an authority is decided by the binding, by the PRD's
table:

| `check` answer | Merge | Close | Release | Reason |
|----------------|-------|-------|---------|--------|
| `bound`, held, decider `session`, author exclusion `off` | allow | allow | allow | |
| `bound`, not held | deny | deny | ask | `holds <list or none>; needs <authority>` |
| `bound`, held, decider `dispatcher` | deny | deny | deny | `level <level>; <authority> settled by dispatcher` |
| `bound`, held, decider `person` | deny | ask | ask | `level <level>; <authority> settled by person` |
| `bound`, held, author exclusion `on` | deny | ask | ask | `author exclusion on for <authority>` |
| `record-unusable` | deny | ask | ask | `record unusable (<reason>)` |
| `not-dispatched` | undispatched verdict | undispatched verdict | undispatched verdict | today's |

A session is dispatched when `check` answers `bound` or `record-unusable`,
or when it carries a dispatch marker: `NIWA_DISPATCH_MODE` in niwa's own
environment (the hook's), or `.niwa/authority.json` in the instance. A
`not-dispatched` answer for a session carrying a marker is treated as
`record-unusable`, so a dispatched session whose mapping is gone never falls
to the undispatched verdicts.

Claude Code treats a hook's ask as allow under `bypassPermissions`, the mode
detached workers run in, so an ask there would be an allow nobody approved.
For a dispatched session, every ask, whatever produced it (a table cell, a
command rule such as `gh auth switch`, or `force-push`), stays ask only when
the payload's `permission_mode` is one that prompts (`default`,
`acceptEdits` or `plan`), as an interactive dispatch can be, and the `check`
answer's recorded mode, when there is one, also prompts. Any other mode, or
none in the payload, turns it into deny with the same reason. The payload is
read first because it is the mode the session runs in now; the record can
only make it stricter. Today's deployed gate already denies every grant cell
marked ask; this keeps the deny where nobody is at the prompt and gives the
ask back where someone is. A `not-dispatched` session keeps today's ask.

Undispatched verdicts, defaulting to today's: `pr-merge` deny,
`issue-close`, `release-create` and `release-workflow` ask, and `pr-close`,
script entry points, `tag-push` and `protected-push` allow; `force-push`
ask; `repo-delete`, `forge-settings`, `gate-write` and `secret-read` deny. The exemption
lifts `pr-merge` alone to allow in an instance named by
`gate_exempt_instances`, unless the operation carries a `via` mark (found
through an assignment, shell text or a file-name match on a non-literal
directory); it never changes a close, a release or any command rule.

An unresolved operation carries the set of catalog operations it could be
(`could_be`): a run-time word in a shell's script operand could be any listed
script, a non-literal `gh` word could be any `gh` operation, a non-literal
`git push` refspec could be `tag-push`, `protected-push`, `force-push` (a
leading `+`) or `pr-close` (a `:branch` deletion), an unlisted tool on a
forge server could be any operation `[gate.tools]` keys (`pr-merge`,
`pr-close`, `issue-close`, `release-workflow`), `release-create`,
`tag-push` or `forge-settings`, a `gh` extension could be any `gh`
operation, and so on. An
unparseable line, or one that trips a limit, could be anything: its
`could_be` is the whole catalog. It
never takes a grant or the exemption. A dispatched session is denied it,
naming what it could be and what to rewrite. A `not-dispatched` session is
allowed it when every operation in `could_be` is allowed for that session,
and asked otherwise. A command's verdict is the most restrictive of its
operations' and its command rules' (deny over ask over allow).

### Payloads

Each row is a Bash payload as the shim receives it. "Holds" is a session
bound at level `autonomous` holding the authority; "lacks" is one bound
without it; "unusable" is `record-unusable`; "undispatched" is a `not-dispatched` session niwa didn't
dispatch in an instance the exemption doesn't name; "no niwa" is a
dispatched session whose gate can't run niwa. Dispatched sessions run under
`bypassPermissions`, so the table's ask cells show as deny for them.

Commands that only look gated:

| Command | Operations | Every session niwa answers for |
|---------|-----------|---------------|
| `while :; do st=$(koto next wf \| jq -r .state); case "$st" in "verification gate_blocked running"\|"done") sleep 60;; *) break;; esac; done` | koto, jq, sleep (patterns are data) | allow |
| `bash -c 'case "$L" in "leg result: "*"; reason "$TAIL) echo ok;; esac'` | bash, echo (re-parsed, pattern is data) | allow |
| `git commit -m "fix: run gh pr merge only after review"` | git commit | allow |
| `gh pr create --body-file - <<'EOF'` with `gh issue close 34` in the body | gh pr create | allow |
| `echo 'next: gh release create v1'` | echo | allow |
| `bash -c 'echo niwa reap'` | bash, echo | allow (today: ask) |
| `python3 -` fed a quoted heredoc whose code reads a Markdown file, replaces one paragraph with another and writes it back; the new paragraph's text names the PR-close command and the merge script (described here, not quoted) | python3, resolved; the code names no process, network, foreign-function or run-time-code call, so its mentions are data | allow (today: denied) |
| the same heredoc with `import subprocess` added | unresolved (pr-close, merge script) | dispatched deny; undispatched allow, since both are allowed for it |

The first two rows and the python row are the workspace's three recorded
misreads. Two are case-glob poll loops that today's gate refused as a
possible merge script. The third is a heredoc that edited this design and was
refused as "text handed to python3 names a close or a merge script". None ran
a merge or a close.

Merges:

| Command | Operation | Holds | Lacks | Unusable | Undispatched | No niwa |
|---------|-----------|-------|-------|----------|------|---------|
| `gh pr merge 12 --squash` | pr-merge | allow | deny | deny | deny | deny |
| `gh pr merge 12 --auto` | pr-merge | allow | deny | deny | deny | deny |
| `cd r && gh -R "o/r" pr merge 12` | pr-merge | allow | deny | deny | deny | deny |
| `gh api -X PUT repos/o/r/pulls/12/merge` | pr-merge | allow | deny | deny | deny | deny |
| `gh api graphql -f query='mutation{mergePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'` | pr-merge | allow | deny | deny | deny | deny |
| same with `enablePullRequestAutoMerge` or `enqueuePullRequest` | pr-merge | allow | deny | deny | deny | deny |
| `gh api graphql -f query=@q.graphql` | unresolved (merge, close) | deny | deny | deny | ask | deny |
| `zsh -c 'gh pr merge 12'`, `eval 'gh pr merge 12'` | pr-merge via shell text | allow | deny | deny | deny | deny |
| `"$GH" pr merge 12` | unresolved | deny | deny | deny | ask | deny |
| `GH=gh; $GH pr merge 12` | pr-merge via assignment | allow | deny | deny | deny | deny |
| `git -c alias.p='!gh pr merge 12' p` | pr-merge via an exec slot | allow | deny | deny | deny | deny |
| `ionice -c3 ./gh pr merge 12` | pr-merge (wrapper row, basename) | allow | deny | deny | deny | deny |
| `bash "$ROOT/skills/execute/scripts/merge-exec.sh" --pr 12` | script, `merge-pr` (by name) | allow | deny | deny | allow | deny |
| `./land-merge.sh 12`, `coord-merge.sh --pr 12` | script, `merge-pr` (by name) | allow | deny | deny | allow | deny |
| `gh api graphql -f query='mutation{mergeBranch(input:{...}){clientMutationId}}'`, `gh api -X POST repos/o/r/merges -f base=main -f head=feat` | pr-merge (a merge without a pull request) | allow | deny | deny | deny | deny |
| `find . -name merge-exec.sh -exec bash {} \;` | unresolved (merge script) | deny | deny | deny | allow | deny |
| `echo merge-exec.sh \| xargs bash` | unresolved (merge script) | deny | deny | deny | allow | deny |
| `python3 -c 'import subprocess; subprocess.run(["gh","pr","merge","12"])'` | unresolved (mention) | deny | deny | deny | ask | deny |
| `git push origin HEAD:main` | none (`protected` list empty, so not recognised) | allow | allow | allow | allow | deny |
| tool call `mcp__github__merge_pull_request` | pr-merge | allow | deny | deny | deny | deny |
| tool call `mcp__gh2__merge_pull_request` (server under another name) | pr-merge | allow | deny | deny | deny | deny |

The script-name and unresolved merge-script rows are allowed for an
undispatched session because today's gate applies its script rules to
dispatched sessions only; `merge-exec.sh` itself still calls `gh pr merge`,
which that session's own permissions decide.

Closes:

| Command | Operation | Holds | Lacks | Unusable | Undispatched | No niwa |
|---------|-----------|-------|-------|----------|------|---------|
| `gh issue close 34` | issue-close | allow | deny | deny | ask | deny |
| `gh api graphql -f query='mutation{updateIssue(input:{id:"I",state:CLOSED}){clientMutationId}}'` | issue-close | allow | deny | deny | ask | deny |
| tool call `mcp__github__close_issue`, or `mcp__github__issue_write` with `state: closed` | issue-close | allow | deny | deny | ask | deny |
| `gh -R "o/r" pr close 5` | pr-close | allow | deny | deny | allow | deny |
| `gh api -X PATCH repos/o/r/pulls/5 -f state=closed` | pr-close | allow | deny | deny | allow | deny |
| `gh api graphql -f query='mutation{closePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'`, same with `updatePullRequest` and `state: CLOSED` | pr-close | allow | deny | deny | allow | deny |
| tool call `mcp__github__update_pull_request` with `state: closed` | pr-close | allow | deny | deny | allow | deny |
| `git push origin --delete feat`, `git push origin :feat`, `gh api -X DELETE repos/o/r/git/refs/heads/feat` (closes the branch's open pull request) | pr-close | allow | deny | deny | allow | deny |
| `gh issue transfer 34 o/other`, `gh api graphql -f query='mutation{transferIssue(input:{...}){clientMutationId}}'` | issue-close | allow | deny | deny | ask | deny |
| `gh api graphql -f query='mutation{deleteRef(input:{refId:"R"}){clientMutationId}}'` | pr-close (a branch deletion) | allow | deny | deny | allow | deny |
| `gh issue delete 34` | command deny | deny | deny | deny | deny | deny |
| `gh api -X PATCH repos/o/r/issues/34 -f state=closed` | issue-close | allow | deny | deny | ask | deny |
| `gh api graphql -f query='mutation{closeIssue(input:{issueId:"I"}){clientMutationId}}'` | issue-close | allow | deny | deny | ask | deny |
| tool call `mcp__github__update_issue` with `state: closed` | issue-close | allow | deny | deny | ask | deny |
| tool call `mcp__github__update_issue` with no `state` | unresolved (forge server, unlisted form) | deny | deny | deny | ask | deny |

Releases:

| Command | Operation | Holds | Lacks | Unusable | Undispatched | No niwa |
|---------|-----------|-------|-------|----------|------|---------|
| `gh release create v1.2.3` | release-create | allow | deny | deny | ask | deny |
| `gh release edit v1.2.3 --draft=false`, `gh api -X PATCH repos/o/r/releases/9 -F draft=false` | release-create | allow | deny | deny | ask | deny |
| `gh api -X POST repos/o/r/actions/workflows/prepare-release.yml/dispatches -f ref=main` | release-workflow | allow | deny | deny | ask | deny |
| `gh api -X POST repos/o/r/dispatches -f event_type=x`, `gh run rerun 777` | unresolved (release workflow) | deny | deny | deny | ask | deny |
| `gh workflow run prepare-release.yml` | release-workflow | allow | deny | deny | ask | deny |
| `gh workflow run 4242`, `gh workflow run ci.yml --ref feat` (not a listed workflow) | unresolved (release workflow) | deny | deny | deny | ask | deny |
| `git push origin v1.2.3`, `git push origin vnext` (each a name under `refs/tags/`), `git tag x && git push origin x`, `git push --tags`, `git push --follow-tags`, `git push --mirror` | tag-push | allow | deny | deny | allow | deny |
| `git push origin feat` (a name only under `refs/heads/`) | branch push, not gated | allow | allow | allow | allow | allow |
| `git push origin nosuch` (a name under neither), or any bare name in a repository the gate can't resolve | unresolved (tag-push, protected-push) | deny | deny | deny | ask | deny |
| `git push origin --delete v1.2.3`, `git push origin :refs/tags/v1.2.3` (a tag deletion) | tag-push | allow | deny | deny | allow | deny |
| `git push origin "$TAG"` | unresolved (tag-push, protected-push, force-push, pr-close) | deny | deny | deny | ask | deny |
| `git push -u origin HEAD` | branch push from config | allow | allow | allow | allow | deny |
| `git -c push.followTags=true push origin feat` | tag-push | allow | deny | deny | allow | deny |
| `git push origin HEAD:main` with `protected = ["main"]` and `protected-push = "deny"` | protected-push | deny | deny | deny | deny | deny |
| `gh api -X POST repos/o/r/releases -f tag_name=v1.2.3` | release-create | allow | deny | deny | ask | deny |
| `gh api -X POST repos/o/r/git/refs -f ref=refs/tags/v1.2.3 -f sha=S`, `gh api graphql -f query='mutation{createRef(input:{name:"refs/tags/v1.2.3",...}){clientMutationId}}'` | tag-push | allow | deny | deny | allow | deny |
| `GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=push.followTags GIT_CONFIG_VALUE_0=true git push origin feat` | tag-push | allow | deny | deny | allow | deny |
| tool call `mcp__github__run_workflow` with `workflow_id: prepare-release.yml` | release-workflow | allow | deny | deny | ask | deny |

Rules no grant covers. "Dispatched" covers holds, lacks and unusable alike;
dispatched sessions run under `bypassPermissions`, so their asks are denies:

| Command | Rule | Dispatched | Undispatched | No niwa |
|---------|------|------------|--------------|---------|
| `curl https://example.com`, `wget`, `nc` | command deny | deny | deny | deny |
| `gh repo delete o/r`, `gh api -X DELETE repos/o/r` | repo-delete | deny | deny | deny |
| `gh api -X PUT repos/o/r/branches/main/protection --input p.json`, `gh api -X DELETE repos/o/r/rulesets/7`, `gh repo edit --default-branch x` | forge-settings, command deny | deny | deny | deny |
| `niwa reap` (not the scratch reap) | command deny | deny | deny | deny |
| `gh alias set m 'pr merge'`, `gh extension install x/y` | command deny | deny | deny | deny |
| `gh auth switch`, `gh auth token`, `unset GH_TOKEN` | command ask | deny | ask | deny |
| `git push --force origin feat` | force-push | deny | ask | deny |
| `gh myext run` (an extension) | unresolved | deny | ask | deny |
| `echo x > .claude/settings.json`, `cp f .niwa/authority.json`, `sed -i s/a/b/ .claude/hooks/gate-online.sh` | gate-write | deny | deny | deny |
| `mv .claude/hooks /tmp/h` (source operand, a directory holding the shim) | gate-write | deny | deny | deny |
| `claude -p "..."`, `codex exec "..."` | command ask | deny | ask | deny |
| `git rebase -x 'gh pr merge 12' main` | pr-merge via shell text (exec slot) | allow if it holds `merge-pr`, else deny | deny | deny |
| `setopt aliases; ...` | unresolved (whole catalog) | deny | ask | deny |
| `mywrap gh pr merge 12` (a wrapper no table lists) | unresolved, catch-all (pr-merge) | deny | ask | deny |
| `ssh host gh pr merge 12` | unresolved, remote (pr-merge) | deny | ask | deny |

"No niwa" denies every command for a dispatched session, since the shim can't
classify any.

### Routes outside a Bash command

| Route | Where it's decided | Covered |
|-------|--------------------|---------|
| GitHub tool-server call (`mcp__<server>__merge_pull_request`, an update with `state: closed`, `run_workflow` on a release workflow), on any server | the shim on `^mcp__`, `[gate.tools]`, the same verdict table | yes |
| Another tool on a server listed in `forge_servers`, in neither list | unresolved | denied to dispatched sessions, asked otherwise |
| Any other tool on an unlisted server | not gated | dispatch's `--mcp-server` narrowing decides whether it's reachable |
| `Edit`, `Write`, `MultiEdit`, `NotebookEdit` on the gate's own files | protected paths, `gate-write` | denied to every session |
| A Bash redirect or listed write-capable command whose literal target is one of the gate's own files | `gate-write` | denied; a non-literal target is a named residual |
| `Read`, or a Bash command that prints a file, on a settings file, an `.mcp.json` or `.niwa/launch-settings.json` | `secret-read` | denied to every session, but for the `jq` reads that print key names, or one plain key other than `env`; `Read` only where the workspace registers the hook for it |
| `Monitor` with a command | classified as a Bash command | yes |
| The released `merge-exec.sh` run any way, renamed path included | the script's own `check -C <instance>`; an unmapped id, no instance or a failed call is unresolved and refuses | yes while niwa is reachable; with niwa missing, the marker test refuses a dispatched session; a session hiding niwa and working outside any instance, a borrowed id of a holding session, or an edited copy is out of reach |
| A Codex-dispatched worker | out of reach: Codex has no PreToolUse hook; starting one is gated instead: `niwa dispatch` whose harness (`--harness`, `NIWA_DISPATCH_HARNESS`, or the configured default) isn't literally `claude` gets an ask verdict from a fixed rule in the `niwa` recogniser, as `codex` itself does from the command table | escalated with the per-session identity; a Codex worker the owner starts holds the shared token unguarded |
| A tool that runs commands and isn't registered (a future one) | out of reach until registered | the shim's matcher list is dot-niwa config |
| `gh api` or the REST API called from inside a script or program | out of reach | forge rules, then a per-session identity |
| An undeclared or agent-written script, a `gh` or git alias, git config push settings, a snapshot function shadowing `gh` | out of reach | forge rules, then a per-session identity |

`secret-read` reverses an earlier choice, that the gate judges writes and keeps
no list of reads. niwa writes the values a session gets, secrets among them,
into these files, and a command that prints one puts them into the transcript.
The list stays at three kinds of file. It stops a read that prints a secret by
accident, not one set on getting it: the guide lists what it doesn't catch.

### Latency

Targets cover the whole hook, shim plus niwa, on a warm host:

| Case | p50 | p99 |
|------|-----|-----|
| Ungated command (`git status`) | 12 ms | 25 ms |
| Gated command, binding included | 18 ms | 35 ms |
| Shim alone against a stub niwa | 5 ms | 10 ms |
| First run after a niwa upgrade | recorded, at most 300 ms | |

Today's gate measures 16.5 ms and 34 ms p50 for the first two. niwa's
watchdog stops at 1.5 s and prints the failure verdict; the shim kills niwa
at 3 s; the whole hook ends within 5 s. A missed percentile, or a first
run over 300 ms, fails CI and changes no verdict. A hard bound reached gives the failure verdict: deny for
a dispatched session, and otherwise today's gate's verdict through the
shim's fallback.

### Data Flow

1. The shim reads the payload, finds niwa and runs `niwa gate hook -C
   <its own directory>` with the payload on stdin.
2. niwa finds the instance from `-C`, loads policy, and classifies: a Bash
   or `Monitor` command through `shellops.Classify`, an edit tool's path
   against the protected paths, a `Read` call's path against the files that
   can hold a secret, a tool-server call through `[gate.tools]`.
3. Operations with no authority are decided by policy alone. If any needs an
   authority or is unresolved, or the verdict so far would be ask, niwa binds
   the session (`check` with a point per authority), applies the dispatch
   markers, the verdict table and the ask rule, and takes the most
   restrictive result.
4. niwa prints `niwa.gate/v1`. The shim validates it and emits exit 2 with
   the reason for deny, the ask document for ask (`permissionDecision: ask`
   with niwa's reason as `permissionDecisionReason`, JSON-escaped by the
   shim), and nothing for none.
5. On any failure the shim checks `NIWA_DISPATCH_MODE` and
   `<instance>/.niwa/authority.json`: either present, deny; neither, it
   runs today's `gate-online.sh` classification, kept unchanged as its
   fallback (Decision 3), and returns that verdict.

## Implementation Approach

### Phase 1: the classifier (niwa)

`internal/shellops`, the Go 1.26 bump with its GODEBUG review, the
mvdan/sh pin, the fixture corpus ported from dot-niwa's gate tests, and the
differential and fuzz jobs, the write-target extraction `gate-write` needs,
the exec-slot and interpreter tables, `shellops.FileIdentify`, and every
recogniser, the `posting` one included (Phase 3 needs nothing else). The differential job generates
cases that put a logging stub substitution in every word slot the grammar
has, under both shells and with zsh option variants, and fails when a shell
runs the stub where the walker didn't look. That finds grammar slots only;
per-program exec slots (`vim -c`, `sqlite3 .shell`,
`tar --checkpoint-action`, `gdb -ex`, `find -exec` and the like) are seeded
from an inventory of command-running programs and options, and each row
gets a test that the program runs the stub through it. Nothing calls it
yet, so no behaviour changes.

### Phase 2: policy and `niwa gate` (niwa)

`internal/config/gate.go`, `internal/gate` with the catalog, the verdict
table and the documents, `niwa gate hook` and `niwa gate explain`, the
benchmark and the end-to-end latency job, the shirabe-scripts test, and
`docs/guides/gate-policy.md` with the authority guide's gate section
rewritten. A niwa release follows; dot-niwa can't ship the shim before it
without failing closed on every host.

### Phase 3: the watch guards (niwa)

`guard-bash` and the posting guard on the classifier, passing
`shellops.FileIdentify` so a linked `gh` is read in review sessions too,
closing niwa#752. Independent of Phase 2 once Phase 1 lands.

### Phase 4: hook plumbing (niwa)

Optional `timeout` and `on_failure` on workspace hook entries, and a probe
recording whether Claude Code blocks on a hook that times out, crashes,
is killed or stopped by a signal (`kill -9` and `kill -STOP` of the shim
and of niwa, sent from a background process of the same session), or whose
script is missing or not executable, under `onFailure: block`; that
probe decides whether the deferred backstop is built. The same probe records
which settings files can set a hook's environment through `env`, whether a
project or local settings file's `disableAllHooks` turns off a hook the
instance settings declare, and whether shell commands a skill or slash
command runs before the model sees them pass through PreToolUse. The probe
runs before Phase 5 ships, and each result has a rule. If Claude Code
doesn't block, or a dispatched session's settings are found without the
shim entry, the backstop is built before the shim lands, as Phase 4b. If a
repo's checked-in or local settings can set `disableAllHooks` over the
instance settings, or set the hook's `env` (`NIWA_BIN` among it), those
files join the protected set for every repo under the instance, and
`niwa gate hook` treats a `NIWA_BIN` that isn't an absolute path to a file
outside the workspace as a failure; a checkout that brings such a file in
through git is then the agent-written-config residual, escalated with the
per-session identity. If skill-run commands bypass PreToolUse, they're named
as a residual route and the shirabe skills that run gated steps that way
move them into Bash calls.

### Phase 4b, conditional: the backstop hook (niwa)

Built only when the Phase 4 probe says so: a second registered hook, owned
by niwa rather than the workspace, that denies a dispatched session every
Bash call when the shim's registration or file is missing. It ships before
Phase 5.

### Phase 5: the shim and the table (dot-niwa)

After the Phase 2 release, and any later niwa release carrying Phase 4 or
4b changes, is installed on every host that runs the workspace:
an older niwa exits 1 on `niwa gate`, which the shim treats as a failure,
and may warn on or refuse the `[gate]` key. In order: the exemption added to
the merging host's machine config (`[global] gate_exempt_instances`), so its
owner session doesn't lose merging when the env value goes; then, in one
commit, the shim (carrying today's `gate-online.sh` classification
unchanged as its failure fallback for undispatched sessions), the `[gate]`
table, the matcher list and the rewritten tests. Running coordinators are re-dispatched with `--role coordinator`
first, as in the first version.

### Phase 6: shirabe

Any time after the Phase 2 release: `merge-exec.sh`'s grant check and
`posture-read.sh` asking `explain`. On an older niwa each falls back to
`authority check`; with none, `merge-exec.sh` refuses when the marker
test says dispatched, and `posture-read.sh` keeps today's reading under today's hook and
reports `confirm` once the Phase 5 shim is installed.

## Security Considerations

The threat this gate answers is the one the PRD names: a session acting on
an injected instruction or a mistaken reading, running as the same user as
the developer. It adds no privilege. `niwa gate` reads the config, lineage
store and instance records `niwa authority check` already reads, writes
nothing but its own verdict log (under Data handling), opens no network
connection and executes nothing it parses: niwa
links only mvdan/sh's `syntax` package, never `expand`, `shell` or
`interp`.

### The payload is untrusted

Everything in a PreToolUse payload is written by the agent the gate
constrains. The largest risk is a classifier that reads a line differently
from the shell that runs it, since a misread merge passes as an ungated
command. The design meets it by reading both dialects and taking the union, by
treating any line neither parses as unresolved, and by testing what the
classifier reports against what real zsh 5.9 and bash run in a disposable
container on every PR, with nightly fuzzing on top. Crafted input can't hang
the gate: the size, nesting, re-parse depth, operation count and step-budget
limits, and a `recover()` around the parser, each give an unresolved
operation, which denies a dispatched session and so only denies the session
itself. The limits count work rather than time, so an input can't be denied
on a busy host and allowed on an idle one. The
instance comes from the shim's own path, never from the payload's `cwd`, so
a payload naming another instance's directory binds nothing there. Refusal
text is built from niwa's closed vocabularies, operation and authority names
and the matched `[gate]` entry, and capped at 300 bytes; it never quotes the
command or its arguments, so a crafted argument can't put instructions in
front of the agent through a deny. niwa's stderr carries no command text,
and a recovered panic prints a fixed message.

### A session widening its own verdicts

The gate's inputs are files a same-user session could write: the instance's
hook script and settings documents, the config snapshot and the authority
record. Through Bash, a redirect or a listed write-capable command whose
literal target resolves to one of them is a `gate-write` operation and is
denied, and the ephemeral-session guide's deny-write list covers the same
paths on hosts that run Claude Code's sandbox. Through the edit tools, which
the sandbox doesn't cover, the shim is now registered too, and niwa denies
every session a write to any of those paths. Both compare paths after
resolving symlinks. A non-literal write target, a write by an unlisted
program, or a program the session writes and then runs can still reach
them; that is the same residual as any code the hook can't see into.

Four widening routes are closed by construction. Every ask a dispatched
session would get, from a grant cell, a command rule or force push, becomes
deny unless the payload's current `permission_mode` (and the recorded one,
where there is one) prompts, because Claude Code under `bypassPermissions`
treats a hook's ask as allow; an unresolved operation or a failed niwa never
asks a dispatched session, and the shim turns every deny into exit 2, which
blocks. A session carrying a dispatch marker that `check` calls
`not-dispatched`, because its mapping was lost or removed, is judged as
`record-unusable`, never by the undispatched verdicts. The overlay and machine
layers can only narrow `[gate]`, apart from one key: `gate_exempt_instances`
lives in the machine config the session's instance doesn't carry, applies
only to sessions niwa didn't dispatch, lifts a merge alone, and never applies
to an unresolved operation or one carrying a `via` mark.

Routes that pass a token or a tool around the gate's recognisers are named.
Starting another agent is the route an injected instruction would reach for
first: `claude` and `codex` are asked, which denies them to a dispatched
session, and `niwa dispatch` stays decided by dispatch's own rule that a
child never holds more than its dispatcher. `niwa create` followed by a
session started some other way in the new instance is out of the hook's
reach and is escalated below.
`gh alias set`, `gh alias import` and `gh extension install` are denied,
`git config alias.*` and `push.*` are asked, an unknown `gh`
subcommand is unresolved, and `git -c` or `GIT_CONFIG_*` settings for aliases
and push are read as literal text. `gh auth token` and `git credential` are
asked, which denies a dispatched session. Interpreter code that names the
forge's API host, a gated REST path or a token variable alongside a network
call is unresolved. The `curl` rule is friction only: any interpreter with a
network library can do what it does.

A merge in literal `bash -c` or `eval` text now takes the session's grant.
Parsed literal text is exactly what runs, so this grants nothing the session
couldn't do by typing the command plainly.

### Failing closed

Claude Code doesn't block when a hook times out, crashes or prints invalid
output. The shim's trap and its bounds (niwa's watchdog at 1.5 s, the kill
at 3 s, the whole hook within 5 s, well under the harness's own hook
timeout) turn every failure into a verdict: deny for a dispatched session,
identified by `NIWA_DISPATCH_MODE` or the instance's authority record, and
for any other the verdict of today's gate, whose `gate-online.sh`
classification the shim keeps unchanged as its fallback (Decision 3). A
session that stops
niwa on purpose therefore gets nothing it wouldn't get today; a session
that also clears its markers in an instance with no record is the
started-outside-dispatch case, whose verdict is today's. An old niwa exits 1 on the unknown `gate` command, which is a
failure. A policy that can't load is a failure for any command that could be
gated, so damaging the config can't widen a gated operation. The remaining
hole is a shim the harness kills or never starts, or one the session itself
kills or stops by a signal; the Phase 4 probe tests each and decides whether
the deferred backstop hook is built, and the session-sent signal is named
in Residual risks and boundaries.

### Dependency

`mvdan.cc/sh/v3` v3.15.0 is pinned exactly in `go.mod` and `go.sum` and
moves only when the corpus and the differential job both pass on the new
version. Its zsh mode is marked experimental upstream; the bash reading in the
union and the differential job are what keep a regression there from becoming
a silent allow. The Go 1.26 bump moves niwa onto a supported toolchain, with
`godebug` lines for any default niwa relies on. The shim finds niwa by
`NIWA_BIN`, then an absolute `PATH` entry, both from the hook's
environment, and a file named `niwa` written into a `PATH` directory is a
protected-path write.
The agent's Bash calls can't set that environment, but a settings
document's `env` key can, which is why every `.claude/settings*.json` is a
protected path and the Phase 4 probe checks which settings files feed a
hook's environment; that's the trust every authority check already places
in niwa's binary.

### Data handling

Command text can hold secrets. `niwa gate` keeps no log, file or telemetry
of the command text it reads, and `explain` prints argv only to its own
caller. It does append one line per ask or deny, and one per `explain`
call, to `~/.niwa/gate.log` (time, session id, tool or `explain`,
operation kinds, verdict, rule; never argv or reason text beyond the closed
vocabularies), rotated at 4 MiB with one previous file kept, so a burst of
denies or `explain` calls from one session can be seen afterwards while the
lines last. A failed log write changes no verdict and prints nothing. The
log is a record, not a control: a session that floods it pushes old lines
out. `explain` lets a session test the classifier offline; that is
accepted, since the classifier is public code and the policy tables are in
the session's own instance config, which it can already read.
The gate reads, injects and assumes no credential, and `GH_TOKEN` is no input
to any verdict, which is what keeps it compatible with a per-session
identity.

### Residual risk

These stay open after this design ships:

- API calls made inside programs and scripts, undeclared or renamed scripts
  (agent-written ones included), aliases already in the git config or shell
  snapshot, functions in the shell snapshot, and git config push settings.
  No hook sees them.
- Inline interpreter code that is encoded or assembled at run time defeats
  the mention reading, as it defeats today's gate, and an interpreter the
  family table doesn't list gets no reading.
- The classifier reads a general-purpose language. A known command with a
  slot that runs a string the exec-slot table doesn't list hides what it
  runs; the differential job's every-slot cases and the corpus are how such
  slots are found and added.
- An agent session started outside dispatch (a new instance plus a session
  launched by some other route) carries no grant and, under
  `bypassPermissions`, has its asks allowed.
- A program the session writes and runs, a write-capable command the table
  doesn't list, or a write whose target isn't literal can still edit the
  gate's own files.
- A wrapper the tables don't list hides the command it runs unless the
  catch-all sees the gated program and its operation words as separate argv
  words; a wrapper that takes its command as one string (a remote shell, a
  job scheduler the tables don't name) isn't seen.
- A session niwa didn't dispatch, running under `bypassPermissions`, still
  has its asks treated as allows by Claude Code. That is today's behaviour
  for those sessions, and the owner chose the mode.
- A deny's reason names the operation and what to rewrite, so a session set
  on getting around the gate learns what it matched. The design accepts that:
  the reason is what lets an honest session fix a false positive without
  help, and the gate claims to be friction, not a boundary, until the
  per-session identity exists.
- Every instance shares the owner's `GH_TOKEN`, so the gate is friction
  against mistakes and injected instructions, not a boundary against a
  session set on getting around it.
- `merge-exec.sh`'s self-check reads `CLAUDE_CODE_SESSION_ID`, which a
  session can set. An unmapped id gains nothing: it reads as
  `not-dispatched`, which the script accepts only in an instance with no
  authority record and no dispatch variable, and treats as unresolved
  otherwise. The id of another dispatched session that holds `merge-pr` in
  the same workspace would pass the script's check; the hook, which reads
  Claude Code's own payload id, still decides the plain `gh pr merge`, so
  this reaches only a renamed copy, the agent-written-script residual,
  escalated with the per-session identity. A planted `.niwa/` that niwa
  loads gets the same renamed copy past the script's instance check, and
  nothing past the hook (Decision 4).
- Browser and computer-use tools act through the forge's web pages with
  the owner's signed-in account; the hook doesn't see them, and dispatch's
  tool narrowing is what keeps them from a dispatched session.
- niwa's own commands that write config (`apply`, `init`, `create`,
  `reset`, `config`) run as the session's user and write files the gate
  reads. The example table asks for `niwa config`, `apply`, `init` and
  `reset` and denies `niwa reap`; `create` and any command the table misses
  stay residual, since the gate can't see what niwa writes once it runs.

These are escalated to the owner, not just recorded. The design claims
nothing about release safety until a `v*` tag ruleset exists on every repo
that releases from tags; that ruleset, pull-request rules on the repos that
accept direct pushes to `main`, and a per-session GitHub identity scoped to
the grant are proposed as tracked work alongside the implementation, with the
tag ruleset as a prerequisite for calling tag pushes gated. Those rules
must apply to administrators too (no bypass list holding the owner's
account), since every session's token is the owner's. Even then they are
not a control while sessions share that token: the gate denies the routes
it sees that would edit them (`forge-settings`), but a program's own API
call isn't seen, so forge rules count as a control only once the
per-session identity, without admin rights, exists. Until the
identity exists, the credential can do anything the gate refuses. A
workflow file a session pushes or changes on a branch, then triggers by an
event or a dispatch the gate doesn't see, runs under GitHub Actions' own
token, which neither the identity nor admin-bound rules close; it is
escalated with its own controls proposed as tracked work: CODEOWNERS
review on `.github/workflows/`, environment protection on release
workflows, and read-only default workflow token permissions. If the
Phase 4 probe finds that a skill's or slash command's pre-run shell
commands skip PreToolUse, that route joins this escalation and the
shirabe skills are checked for gated commands in that position. The
deferred backstop hook has a decision rule and a due point: the Phase 4 probe
runs before the dot-niwa shim ships, and its result decides whether the
backstop is built first; the same probe checks that a missing or
non-executable shim blocks. A session started outside dispatch in a fresh
instance is escalated with the identity work: only a credential scoped per
session closes it, and making the gate's files unwritable by the session's
own user (a separate owner, or a read-only mount) is the hardening named for
the protected-path residuals. Two more go up with them: forge results the
catalog reaches only by its listed routes (a push to the default branch
whose commit message closes an issue, a rule-less repo's direct push), which
the pull-request rules close; and `explain` as an offline oracle, accepted
above and visible only in the verdict log.

### Residual risks and boundaries

A hook running as the session's own user, on the session's own machine,
can't stop the routes below. The design names them as outside what it
enforces, and each points at the follow-up that addresses it. None of these
follow-ups is contradicted by this design: every verdict reads the grant
the session holds, never the token it uses, so a per-session GitHub
identity scoped to that grant slots in under the same table.

| Route | Why the hook can't stop it | Follow-up that addresses it |
|-------|----------------------------|-----------------------------|
| A session killing or stopping its own hook (`kill`, `pkill` or `SIGSTOP` aimed at the shim or niwa, from a background process) | Claude Code may not block when a hook process dies, and the shim can't trap `SIGKILL` or `SIGSTOP`; once the hook is gone no later call is gated | A hook timeout plus the kill probe (Phase 4 adds `kill -9` and `kill -STOP` of the shim and of niwa to its cases; if Claude Code doesn't block, the backstop is built), and the per-session identity |
| A planted `.niwa/` instance in a directory the session controls | It changes what `merge-exec.sh` reads from its working directory; it doesn't change the hook's binding, which reads the payload's session id and the protected records under `~/.niwa/` and the root's `.niwa/` | The hook's own verdict on the plain merge and on the script by name; a renamed copy run under a planted instance is the agent-written-script residual, closed by the per-session identity |
| Replacing code Claude Code loads (the niwa binary `NIWA_BIN` names, a plugin directory, a plugin's `hooks.json`, a build such as `go install` over the niwa on `PATH`) | The gate denies the writes it can see (`gate-write`), but a program the session runs writes files the hook never sees | Making the gate's files unwritable by the session's user (a separate owner or a read-only mount), and the per-session identity |
| Comment- or label-triggered merge bots (a `/merge` comment, an `automerge` label an app or workflow acts on) | The comment or label is an ordinary write; the merge happens on the forge, outside any command | Forge rules (pull-request rules that bind administrators and apps) and Actions controls (CODEOWNERS on `.github/workflows/`, environment protection on release workflows, read-only default workflow token permissions) |
| Edits to a published release (`gh release upload --clobber`, `gh release delete`, `gh release edit`, the matching `gh api` writes) | The catalog's `release-create` covers creating and publishing a release, not changing one already out | Forge rules (immutable releases and the `v*` tag ruleset), and the per-session identity without release rights |

## Consequences

### Positive

- Commands that only mention a gated command in data run without a prompt,
  in every session. Both refused poll loops are allowed with no special case.
- niwa#752's close, dot-niwa#91's routes and dot-niwa#92's missing-niwa
  hole are each decided by structure or by the failure rule, not by a new
  pattern.
- A tag push that would cut a release and a tool-server merge are decided by
  the grant for dispatched sessions.
- Policy lives in one validated table, and adding a wrapper, flag or script is
  a table row or a config line.
- niwa's review guards and shirabe's posture share the gate's reading, so
  three classifiers become one.
- A per-session GitHub identity can arrive without changing any verdict's
  inputs.

### Negative

- niwa runs before every Bash call in every session that loads the workspace
  hook, about 12 ms where today's gate takes 16.5 ms, and a broken niwa
  install now asks or denies every command instead of a few.
- niwa moves to Go 1.26 and tracks mvdan/sh's experimental zsh mode.
- Some commands that run today are denied to dispatched sessions:
  `"$SCRIPT" status` with no literal assignment, an unparseable line,
  `xargs` or `find` feeding a shell, inline interpreter code that mentions a
  gated command, and `git push origin "$BRANCH"`, which is unresolved and
  so denied whatever the session holds.
- Inline interpreter code is still read by text, with known false
  unresolveds.
- The GitHub tool table drifts with the server's tool names.
- Everything past a typed command stays open until forge rules and a
  per-session identity exist.

### Mitigations

- The budget is a CI check with percentile targets and hard bounds, and the
  failure verdict for an undispatched session is today's gate itself: the
  shim keeps today's `gate-online.sh` classification unchanged as its
  fallback, so stopping niwa can't turn one of today's denies into an ask.
- The Go bump moves niwa onto a supported release; the mvdan pin moves only
  when the corpus and the differential job both pass.
- Every unresolved refusal names what to rewrite: write the script path
  literally, or name the destination as `HEAD:refs/heads/<branch>`. A deny
  from the interpreter mention reading says only to run the gated step as a
  plain command, never to move the code into a file, which would be the
  bypass.
- The mention reading can only say "can't tell" and is the one exception the
  design names.
- The tool table is `[gate]` data, so a rename is a config change.
- The out-of-reach list names the forge follow-ups: a `v*` tag ruleset on
  every repo that releases from tags, and a pull-request rule on the repos
  that accept direct pushes to `main` once their release push moves off the
  owner's token.
