---
schema: design/v1
status: Draft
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
upstream: docs/prds/PRD-gates-honour-grant.md
---

# DESIGN: gates-honour-grant

## Status

Draft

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
  rule of its own.
- **Never more permissive, except where the grant allows or the old reading
  was wrong.** A dispatched session must not gain a route; the only verdicts
  that loosen are a bound session's for an authority it holds, and commands
  that only mention a gated command in data.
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
  separately; any order of rollout stays safe.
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
neither parses, it's one unresolved "unparseable" operation. A wrong guess
about the host shell costs precision, never safety.

The walker visits every statement (lists, pipelines, blocks, subshells,
loops including zsh's, case item bodies, coprocesses, function bodies defined
in the line), every command substitution wherever it sits (inside double
quotes, assignment values, case subjects, redirect targets, `${x:-$(...)}`),
process substitution, and the eval sinks `${(e)NAME}` and `${NAME@P}`. Case
patterns, quoted text, quoted heredoc bodies, comments, assignment values and
redirect targets are data. Wrappers and run-time producers are table rows
with their option grammar: precommands (`command`, `builtin`, `exec`,
`noglob`, `nocorrect`, `coproc`, `repeat`), program wrappers (`env`,
`sudo`, `doas`, `nohup`, `setsid`, `stdbuf`, `nice`, `time`, `timeout`,
`caffeinate`, `arch`, `flock`), shell-text wrappers (`watch`, `script -c`,
`su -c`, `env -S`) and producers whose words arrive at run time (`xargs`,
`find -exec/-execdir/-ok/-okdir`, `fd -x/-X`, `parallel`). The rows start
from the awk scanner's lists, which carry its fixes.

Literal shell text (`bash`, `sh`, `zsh`, `dash`, `ksh -c`, `eval` of
all-literal words, a literal heredoc, here-string or `echo`/`printf` piped
into a shell, `git -c alias.X=!...`) is parsed again in the dialect of the
shell it names, to depth 4. A later `$NAME` resolves to an earlier literal
assignment in the same line only when every statement between them is on a
short allowlist (literal assignments, `export`, `cd` with a literal path,
`echo`, `printf` without `-v`, `true`, `:`, `test`); anything else breaks
it, so the rule needs no list of rebinding statements. Operations found
through an assignment, re-parsed text or a file-name match on a non-literal
directory carry a provenance mark, and the gate never applies an exemption
to them.

An operation is unresolved when a command word is non-literal after
resolution or arrives at run time; when such a word sits in a shell's
script-operand position or in a word a recognizer reads (gh subcommand
words, the `gh api` endpoint, method or fields, `git push` refspecs); when
eval, `-c` or piped text into a shell isn't literal; when a glob command word
could match a gated program, shell, wrapper, interpreter or listed script;
and when a limit trips (256 KiB input, depth 4, 1,000 operations, 50 ms,
a parser panic caught by `recover()`). Each names what it could be, so the
refusal says what to rewrite.

`gh` subcommand words are found past a table of gh's value-taking flags, so
`gh -R "o/r" pr close 5` is a close (niwa#752); an unknown flag forks both
readings, up to eight. A `gh api graphql` query given literally is read by a
small GraphQL lexer for the catalog's mutation names; one from `@file`, `@-`,
`--input` or an expansion is unresolved, naming merge and close.

Inline interpreter code (`python -c`, `node -e`, `perl -e`, `ruby -e`,
`osascript -e`, awk programs that call `system`, and the same interpreters
fed a literal heredoc) is another language no shell parser reads. It gets a
mention reading generated from the operation catalog: a gated program
followed by its operation's words, a mutation or script name, or a denied
operation's words in any order. A mention counts only when the same code also
names a way to reach outside the interpreter, from a per-language table: a
process call (`subprocess`, `os.system`, `os.popen`, `os.exec*`,
`os.spawn*`, `pty.spawn`, `child_process`, `system`, `exec`, `spawn`,
`popen`, `IO.popen`, `Open3`, `os.execute`, `io.popen`, `shell_exec`,
`passthru`, `proc_open`, `do shell script`, and backquotes and `qx`/`%x`
in perl, ruby and php), a network call (`urllib`, `http.client`,
`requests`, `socket`, `fetch`, `http`, `https`, `net/http`, `LWP`,
`Net::HTTP`), a foreign-function call (`ctypes`, `ffi`), or run-time code
(`eval`, `exec`, `compile`, `__import__`, `Function`, `require` of a
non-literal name). A mention in code that names none of these is data: such
code can write, parse and print the words but can't run them, short of the
assembled code no reader catches. A counted mention can only yield an
unresolved operation; no counted mention yields an ungated interpreter call.
This is the one place text decides, and it can only say "can't tell". Calling
all inline code unresolved would deny every dispatched
`python3 -c 'import json...'`; reading every mention would deny a script that
only edits a document naming a merge script, which is how the workspace's
third recorded misread happened.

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
`tag-push`, `protected-push` and `force-push`. Each carries the verdict a
session niwa didn't dispatch gets, defaulting to today's. The workspace's
`[gate]` table, beside `[authority]` in `workspace.toml`, maps each
operation to an authority or to `deny`, `ask` or `allow`, lists plain
command rules by argv prefix (`curl`, `gh repo delete`, `niwa reap`,
`gh auth switch`), and supplies the data recognisers need: script entry
points, release workflows, release tag patterns, protected branches, and the
GitHub tool table (Decision 4). A workspace can't invent an operation; adding
one is a niwa release, by design, so policy can't drift back into match
patterns.

Layering and validation copy `[authority]`. The overlay and machine layers
may only make an operation stricter (allow, ask, authority, deny) or add
entries, never remove one. The single widening key is
`[global] gate_exempt_instances` in the machine config, replacing
`GATE_MERGE_EXEMPT_INSTANCE`: it lifts authority-mapped operations to allow
for a listed instance, for sessions niwa didn't dispatch only, and never
touches deny or ask rules. With `[gate]` absent, niwa applies a built-in
floor (merge, close and release-create map to their authorities; nothing
else is gated) and warns. A policy that can't load at gate time is a niwa
failure for commands that could be gated (any `gh`, `git push`, network tool,
`niwa`, script file, interpreter or eval); plain commands still run, so a
typo doesn't lock every worker out of Bash.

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

dot-niwa's `gate-online.sh` becomes a bash shim of about 70 lines with no
rule, no jq program and no text matching. It sets an ERR/EXIT trap, finds
niwa (`command -v niwa` when absolute, then `NIWA_BIN`), and pipes the
payload to `niwa gate hook -C <directory of $0>`, so the instance comes from
where the shim is installed, never from the payload's `cwd`. `gate` is a new
top-level command, so an old niwa exits 1 with "unknown command" instead of
printing help. niwa prints one `niwa.gate/v1` answer (verdict `none`, `ask`
or `deny`, and a reason); the shim validates it, never emits allow (no output
leaves Claude Code's own permissions in charge), and turns every deny into
exit 2, which blocks under `bypassPermissions`.

Every way of not getting a valid answer ends the same way: a dispatched
session is denied, any other is asked. The shim calls a session dispatched
when `NIWA_DISPATCH_MODE` is non-empty or the instance holds
`.niwa/authority.json`; the record test catches a dispatched session resumed
by hand, which loses the variable. That closes dot-niwa#92.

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
niwa changes instead (Implementation Approach, Phase 4).

**A shim that calls niwa only sometimes.** Skipping by session class would
let undispatched sessions do what they're denied today (`curl`, repo
delete, `niwa reap`); a cache keyed on the exact command costs 11.5 ms to
compute its key, more than the niwa call it saves, and is a file the agent
can write. Rejected. Its one good idea, parse first and bind only for gated
commands, lives inside `niwa gate`.

**A second, niwa-written backstop hook in every dispatched launch, built
now.** It can only tighten, but once the shim's trap exists its only extra
coverage is a shim that can't run at all, which is outside the threat model,
and it adds version skew for a long session's life. Deferred, with two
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
defence in depth: with `NIWA_DISPATCH_MODE` unset it behaves as today; set,
it runs `niwa authority check --point merge-pr` and refuses when niwa is
missing, fails or the answer doesn't allow. This makes the script route hold
however the script was started, and the hook doesn't depend on it.

Tag pushes are read from `git push` arguments and decided under
`cut-release`. Pushes to a protected branch are recognised from explicit
destinations, but this workspace ships that rule off and leaves it to the
forge, which already refuses direct pushes to `main` on niwa and dot-niwa.
GitHub tool-server calls go through the same shim, registered for `^mcp__`
beside `Bash` and matched on the tool part of `mcp__<server>__<tool>`
against `[gate]`'s tool table. API calls inside programs, undeclared or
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
niwa, and to today's hook-text reading without niwa.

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
an operation needs an authority, binds the session through the existing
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

Three moves loosen on purpose. Commands that only mention a gated command in
data stop asking. A merge in literal `bash -c`, `zsh -c` or `eval` text is
parsed exactly as it runs, so it takes the session's grant instead of being
denied to every dispatched session. And plain commands keep running when
policy fails to load. Everything else moves toward deny for dispatched
sessions.

The PRD is amended to match. Tag pushes, `gh pr close`, release workflow
dispatches and tool-server calls join the gated routes; a failed niwa denies
a dispatched session instead of keeping today's verdict; the gate has a
latency budget instead of calling niwa only for matched commands; shirabe's
merge script checks the grant itself; and the exemption list moves to the
machine configuration.

## Solution Architecture

### Overview

```
Claude Code PreToolUse (Bash, ^mcp__)
  -> <instance>/.claude/hooks/pre_tool_use/gate-online.sh   (dot-niwa shim)
       find niwa (PATH, then NIWA_BIN); none -> fallback
       niwa gate hook -C dirname($0) < payload            (3 s kill)
         shellops.Classify(command)  or  tool table lookup
           -> operations [{kind, resolved, could_be, via, argv}]
         gate policy ([gate], overlay, machine)            (in process)
         binding (authority check), only if an operation needs an authority
         -> niwa.gate/v1 {verdict: none|ask|deny, reason}
       validate; deny -> exit 2; ask -> fixed JSON; none -> no output
       any failure -> dispatched ? deny : ask

niwa watch guard-bash   -> shellops.Classify -> fixed review rules
niwa gate explain --json -> same decide function -> posture-read.sh
merge-exec.sh           -> niwa authority check --point merge-pr (dispatched, niwa present)
```

### Components

**niwa**

- `internal/shellops` (new): the classifier. `Classify(cmd string, opts)
  Result` parses with `mvdan.cc/sh/v3/syntax` as zsh and as bash, walks
  each tree, and returns operations. It holds the wrapper and producer
  tables, the gh value-flag table, the GraphQL lexer, the `git push` refspec
  reader, the literal-assignment resolver and the interpreter mention
  reading. It imports nothing from config, authority or cli, and decides
  nothing.
- `internal/gate` (new): the operation catalog (each operation's name,
  recognisers and undispatched verdict), the tool-payload classifier, the
  verdict table, and the `niwa.gate/v1` and `niwa.gate.explain/v1`
  document types. `Decide(ops, policy, binding) Verdict` is the one function
  both `hook` and `explain` call.
- `internal/config/gate.go` (new): parses and validates `[gate]` in the base
  config, the overlay's narrowing `[gate]`, and the machine config's
  `[global] gate_exempt_instances`, under the `[authority]` rules (untyped
  decode, unknown key invalid, unknown operation dropped with a warning).
- `internal/cli/gate.go` (new): `niwa gate hook` and `niwa gate explain`.
  Both skip `rootPersistentPreRun`, run under a 1.5 s watchdog that prints
  the failure verdict, and reuse the loader and binding of
  `internal/cli/authority_check.go` in process. `hook` reads the binding only
  when an operation needs an authority, so ungated calls never read the
  lineage store.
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
  the built binary through a copy of the shim against a 500-entry lineage
  fixture; and a test that parses fixture copies of shirabe's released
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
  shim; the hook registered for `^mcp__` beside `Bash`;
  `GATE_MERGE_EXEMPT_INSTANCE` removed from the env promotion. The
  exemption moves to `[global] gate_exempt_instances` in the merging host's
  machine config.
- `tests/gate-online.test.sh`: rewritten for the shim with a stub niwa
  (answers, exit codes, sleeps, wrong schemas, missing), both dispatched
  markers, the 5-second bound, a timing check, and `bash -n`.

**shirabe**

- `skills/execute/scripts/merge-exec.sh`: the grant check before its
  `gh pr merge`, only when `NIWA_DISPATCH_MODE` is set.
- `skills/coordinate/scripts/posture-read.sh`: asks `niwa gate explain`
  first, then `authority check` with its own table, then today's reading.

### Key Interfaces

**`niwa gate hook -C <absolute dir>`** reads one PreToolUse payload on stdin
(`session_id`, `tool_name`, `tool_input`) and prints one line:

```json
{"schema":"niwa.gate/v1","verdict":"deny","reason":"holds merge-pr; needs close-issue (issue-close: gh issue close 34)","operations":["issue-close"]}
```

`verdict` is `none`, `ask` or `deny`; `reason` is built only from niwa's
closed vocabularies and the operation names, never from command text beyond
the matched argv prefix, capped at 300 bytes. Exit 0 with a document is the
only success; anything else is a failure to the shim.

**`niwa gate explain --json --session <id> -C <dir> [--command <text>]...
[--tool <name> --input <json>]`** runs the same decide function and prints
`niwa.gate.explain/v1`: per command, the operations with `kind`,
`resolved`, `could_be`, `via` and `argv`, the verdict, the rule that
produced it (`operation:<name>`, `command:<prefix>`, `unresolved`,
`floor`), the reason, and the `check` document used. Fields may be added
without changing the schema string.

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
# protected-push is recognised but not declared here: the forge holds main.

[gate.commands]            # argv prefixes, matched on resolved commands
deny = ["curl", "wget", "nc", "ncat", "netcat", "gh repo delete", "niwa reap"]
ask  = ["gh auth switch", "unset GH_TOKEN"]

[gate.scripts]
merge-pr = ["merge-exec.sh", "land-merge.sh", "coord-merge.sh"]

[gate.release]
workflows = ["prepare-release.yml", "prepare-release.yaml", "release-prepare.yml", "release-prepare.yaml", "Prepare Release"]
tags      = ["v[0-9]*"]

[gate.tools]               # mcp__<server>__<tool>, matched on <tool>
forge_servers = ["github"]
merge-pr      = ["merge_pull_request"]
close-issue   = ["close_issue", "update_issue:state=closed", "update_pull_request:state=closed", "issue_write:state=closed"]
cut-release   = ["run_workflow:release"]
read          = ["get_*", "list_*", "search_*"]
```

`niwa reap`'s scratch-workspace allowance stays a niwa built-in refinement of
the `niwa reap` rule, as it is niwa's own command.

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

Claude Code treats a hook's ask as allow under `bypassPermissions`, the mode
detached workers run in, so an ask there would be an allow nobody approved.
An ask cell for a `bound` or `record-unusable` session therefore stays ask
only when the `check` answer's `permission_mode` is one that prompts
(`default`, `acceptEdits` or `plan`), as an interactive dispatch can be. Any
other mode, or none recorded, turns it into deny with the same reason. Today's
deployed gate already denies every one of these cells; this keeps the deny
where nobody is at the prompt and gives the ask back where someone is.

Undispatched verdicts, defaulting to today's: `pr-merge` deny (allow in an
instance named by `gate_exempt_instances`, unless the operation carries a
`via` mark), `issue-close`, `release-create` and `release-workflow` ask,
`pr-close`, script entry points, `tag-push` and `protected-push` allow.

An unresolved operation never takes a grant or the exemption. A dispatched
session is denied it, naming what it could be and what to rewrite. Any other
session is allowed it when every operation it could be is allowed for that
session, and asked otherwise. A command's verdict is the most restrictive of
its operations' and its command rules' (deny over ask over allow).

### Payloads

Each row is a Bash payload as the shim receives it. "Holds" is a session
bound at level `autonomous` holding the authority; "lacks" is one bound
without it; "unusable" is `record-unusable`; "hand" is a session niwa didn't
dispatch in an instance the exemption doesn't name; "no niwa" is a
dispatched session whose gate can't run niwa. Dispatched sessions run under
`bypassPermissions`, so the table's ask cells show as deny for them.

Commands that only look gated:

| Command | Operations | Every session |
|---------|-----------|---------------|
| `while :; do st=$(koto next wf \| jq -r .state); case "$st" in "verification gate_blocked running"\|"done") sleep 60;; *) break;; esac; done` | koto, jq, sleep (patterns are data) | allow |
| `bash -c 'case "$L" in "leg result: "*"; reason "$TAIL) echo ok;; esac'` | bash, echo (re-parsed, pattern is data) | allow |
| `git commit -m "fix: run gh pr merge only after review"` | git commit | allow |
| `gh pr create --body-file - <<'EOF'` with `gh issue close 34` in the body | gh pr create | allow |
| `echo 'next: gh release create v1'` | echo | allow |
| `bash -c 'echo niwa reap'` | bash, echo | allow (today: ask) |
| `python3 -` fed a quoted heredoc whose code reads a Markdown file, replaces one paragraph with another and writes it back; the new paragraph's text names the PR-close command and the merge script (described here, not quoted) | python3, resolved; the code names no process, network, foreign-function or run-time-code call, so its mentions are data | allow (today: denied) |
| the same heredoc with `import subprocess` added | unresolved (pr-close, merge script) | dispatched deny, others ask |

The first two rows and the python row are the workspace's three recorded
misreads. Two are case-glob poll loops that today's gate refused as a
possible merge script. The third is a heredoc that edited this design and was
refused as "text handed to python3 names a close or a merge script". None ran
a merge or a close.

Merges:

| Command | Operation | Holds | Lacks | Unusable | Hand | No niwa |
|---------|-----------|-------|-------|----------|------|---------|
| `gh pr merge 12 --squash` | pr-merge | allow | deny | deny | deny | deny |
| `gh pr merge 12 --auto` | pr-merge | allow | deny | deny | deny | deny |
| `cd r && gh -R "o/r" pr merge 12` | pr-merge | allow | deny | deny | deny | deny |
| `gh api -X PUT repos/o/r/pulls/12/merge` | pr-merge | allow | deny | deny | deny | deny |
| `gh api graphql -f query='mutation{mergePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'` | pr-merge | allow | deny | deny | deny | deny |
| same with `enablePullRequestAutoMerge` | pr-merge | allow | deny | deny | deny | deny |
| `gh api graphql -f query=@q.graphql` | unresolved (merge, close) | deny | deny | deny | ask | deny |
| `zsh -c 'gh pr merge 12'`, `eval 'gh pr merge 12'` | pr-merge via shell text | allow | deny | deny | deny | deny |
| `"$GH" pr merge 12` | unresolved | deny | deny | deny | ask | deny |
| `GH=gh; $GH pr merge 12` | pr-merge via assignment | allow | deny | deny | deny | deny |
| `bash "$ROOT/skills/execute/scripts/merge-exec.sh" --pr 12` | pr-merge via script name | allow | deny | deny | allow | deny |
| `find . -name merge-exec.sh -exec bash {} \;` | unresolved (merge script) | deny | deny | deny | ask | deny |
| `echo merge-exec.sh \| xargs bash` | unresolved (merge script) | deny | deny | deny | ask | deny |
| `python3 -c 'import subprocess; subprocess.run(["gh","pr","merge","12"])'` | unresolved (mention) | deny | deny | deny | ask | deny |
| `git push origin HEAD:main` | protected-push, not declared | allow | allow | allow | allow | deny |

Closes:

| Command | Operation | Holds | Lacks | Unusable | Hand | No niwa |
|---------|-----------|-------|-------|----------|------|---------|
| `gh issue close 34` | issue-close | allow | deny | deny | ask | deny |
| `gh -R "o/r" pr close 5` | pr-close | allow | deny | deny | allow | deny |
| `gh api -X PATCH repos/o/r/issues/34 -f state=closed` | issue-close | allow | deny | deny | ask | deny |
| `gh api graphql -f query='mutation{closeIssue(input:{issueId:"I"}){clientMutationId}}'` | issue-close | allow | deny | deny | ask | deny |

Releases:

| Command | Operation | Holds | Lacks | Unusable | Hand | No niwa |
|---------|-----------|-------|-------|----------|------|---------|
| `gh release create v1.2.3` | release-create | allow | deny | deny | ask | deny |
| `gh workflow run prepare-release.yml` | release-workflow | allow | deny | deny | ask | deny |
| `gh workflow run 4242` | unresolved (release workflow) | deny | deny | deny | ask | deny |
| `git push origin v1.2.3`, `git push --tags` | tag-push | allow | deny | deny | allow | deny |
| `git push origin "$TAG"` | unresolved (tag or branch) | deny | deny | deny | allow | deny |
| `git push -u origin HEAD` | branch push from config | allow | allow | allow | allow | deny |

Rules no grant covers apply to every session alike: `curl`, `wget`, the
`nc` family, `gh repo delete` and `niwa reap` are denied (the scratch reap
excepted); `gh auth switch`, `unset GH_TOKEN` and a force push are asked.
"No niwa" denies every command for a dispatched session, since the shim can't
classify any.

### Routes outside a Bash command

| Route | Where it's decided | Covered |
|-------|--------------------|---------|
| GitHub tool-server call (`mcp__<server>__merge_pull_request`, an update with `state: closed`, `run_workflow` on a release workflow) | the shim on `^mcp__`, `[gate.tools]`, the same verdict table | yes |
| Another tool on a server listed in `forge_servers`, in neither list | unresolved | denied to dispatched sessions, asked otherwise |
| A tool on an unlisted server | not gated | dispatch's `--mcp-server` narrowing decides whether it's reachable |
| `merge-exec.sh` run any way, renamed path included | the script's own check, where niwa is present | yes, for dispatched sessions |
| `gh api` or the REST API called from inside a script or program | out of reach | forge rules, then a per-session identity |
| An undeclared or agent-written script, a `gh` or git alias, git config push settings, a snapshot function shadowing `gh` | out of reach | forge rules, then a per-session identity |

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
at 3 s; the whole hook ends within 5 s. A missed percentile fails CI and
changes no verdict. A hard bound reached gives the failure verdict: deny for
a dispatched session, ask otherwise.

### Data Flow

1. The shim reads the payload, finds niwa and runs `niwa gate hook -C
   <its own directory>` with the payload on stdin.
2. niwa finds the instance from `-C`, loads policy, and classifies: a Bash
   command through `shellops.Classify`, a tool call through `[gate.tools]`.
3. Operations with no authority are decided by policy alone. If any needs an
   authority or is unresolved, niwa binds the session (`check` with a point
   per authority) and applies the verdict table.
4. niwa prints `niwa.gate/v1`. The shim validates it and emits exit 2 with
   the reason for deny, the fixed ask document for ask, and nothing for
   none.
5. On any failure the shim checks `NIWA_DISPATCH_MODE` and
   `<instance>/.niwa/authority.json`: either present, deny; neither, ask.

## Implementation Approach

### Phase 1: the classifier (niwa)

`internal/shellops`, the Go 1.26 bump with its GODEBUG review, the
mvdan/sh pin, the fixture corpus ported from dot-niwa's gate tests, and the
differential and fuzz jobs. Nothing calls it yet, so no behaviour changes.

### Phase 2: policy and `niwa gate` (niwa)

`internal/config/gate.go`, `internal/gate` with the catalog, the verdict
table and the documents, `niwa gate hook` and `niwa gate explain`, the
benchmark and the end-to-end latency job, the shirabe-scripts test, and
`docs/guides/gate-policy.md` with the authority guide's gate section
rewritten. A niwa release follows; dot-niwa can't ship the shim before it
without failing closed on every host.

### Phase 3: the watch guards (niwa)

`guard-bash` and the posting guard on the classifier, closing niwa#752.
Independent of Phase 2 once Phase 1 lands.

### Phase 4: hook plumbing (niwa)

Optional `timeout` and `on_failure` on workspace hook entries, and a probe
recording whether Claude Code blocks on a hook that times out or crashes
under `onFailure: block`; that probe decides whether the deferred backstop
is built.

### Phase 5: the shim and the table (dot-niwa)

After the Phase 2 release: the shim, the `[gate]` table in the same
commit, the `^mcp__` registration, the exemption moved to the merging host's
machine config, and the rewritten tests. Running coordinators are
re-dispatched with `--role coordinator` first, as in the first version.

### Phase 6: shirabe

Any time after the Phase 2 release: `merge-exec.sh`'s grant check and
`posture-read.sh` asking `explain`. Each falls back cleanly on an older niwa
or none.

## Security Considerations

The threat this gate answers is the one the PRD names: a session acting on
an injected instruction or a mistaken reading, running as the same user as
the developer. It adds no privilege. `niwa gate` reads the config, lineage
store and instance records `niwa authority check` already reads, writes
nothing, opens no network connection and executes nothing it parses: niwa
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
the gate: the size, nesting, re-parse depth, operation count and time limits,
and a `recover()` around the parser, each give an unresolved operation, which
denies a dispatched session and so only denies the session itself. The
instance comes from the shim's own path, never from the payload's `cwd`, so
a payload naming another instance's directory binds nothing there. Refusal
text is built from niwa's closed vocabularies and operation names and capped
at 300 bytes; it never quotes the command, so a crafted argument can't put
instructions in front of the agent through a deny.

### A session widening its own verdicts

The gate's inputs are files a same-user session could write: the instance's
hook script and settings document, the config snapshot and the authority
record. That's true of today's gate, and the authority grants guide already
says the record bounds what niwa hands a session, not what the session could
do to its own files. The ephemeral-session guide's deny-write list covers
those paths for hosts that run Claude Code's sandbox.

Three widening routes are closed by construction. A dispatched session gets
ask only when its recorded permission mode is one that prompts, because Claude
Code under `bypassPermissions` treats a hook's ask as allow; an unresolved
operation or a failed niwa never asks a dispatched session, and the shim turns
every deny into exit 2, which blocks. The overlay and
machine layers can only narrow `[gate]`. The one widening key,
`gate_exempt_instances`, lives in the machine config the session's instance
doesn't carry, applies only to sessions niwa didn't dispatch, lifts only
operations mapped to an authority, and never applies to an unresolved
operation or one found through an assignment or shell text.

A merge in literal `bash -c` or `eval` text now takes the session's grant.
Parsed literal text is exactly what runs, so this grants nothing the session
couldn't do by typing the command plainly.

### Failing closed

Claude Code doesn't block when a hook times out, crashes or prints invalid
output. The shim's trap and its bounds (niwa's watchdog at 1.5 s, the kill
at 3 s, the whole hook within 5 s, well under the harness's own hook
timeout) turn every failure into a verdict: deny for a dispatched session,
identified by `NIWA_DISPATCH_MODE` or the instance's authority record, ask
for any other. An old niwa exits 1 on the unknown `gate` command, which is a
failure. A policy that can't load is a failure for any command that could be
gated, so damaging the config can't widen a gated operation. The remaining
hole is a shim the harness kills or never starts; the Phase 4 probe decides
whether the deferred backstop hook is built for it.

### Dependency

`mvdan.cc/sh/v3` v3.15.0 is pinned exactly in `go.mod` and `go.sum` and
moves only when the corpus and the differential job both pass on the new
version. Its zsh mode is marked experimental upstream; the bash reading in the
union and the differential job are what keep a regression there from becoming
a silent allow. The Go 1.26 bump moves niwa onto a supported toolchain, with
`godebug` lines for any default niwa relies on. niwa itself is found by an
absolute `PATH` entry, then `NIWA_BIN`, both from the hook's environment,
which the agent's shell doesn't set; that's the trust every authority check
already places in niwa's binary.

### Data handling

Command text can hold secrets. `niwa gate` keeps no log, file or telemetry
of the commands it reads, and `explain` prints argv only to its own caller.
The gate reads, injects and assumes no credential, and `GH_TOKEN` is no input
to any verdict, which is what keeps it compatible with a per-session
identity.

### Residual risk

These stay open, and the owner should treat them as the identity layer's:

- API calls made inside programs and scripts, undeclared or renamed scripts,
  git and gh aliases, functions in the shell snapshot, and git config push
  settings. No hook sees them.
- Inline interpreter code that is encoded or assembled at run time defeats
  the mention reading, as it defeats today's gate.
- Every instance shares the owner's `GH_TOKEN`, so the gate is friction
  against mistakes and injected instructions, not a boundary against a
  session set on getting around it. Until forge rules (a `v*` tag ruleset,
  pull-request rules where direct pushes to `main` are accepted) and a
  per-session identity scoped to the grant exist, the credential can do
  anything the gate refuses.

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
  gated command, and `git push origin "$BRANCH"` for a session without
  `cut-release`.
- Inline interpreter code is still read by text, with known false
  unresolveds.
- The GitHub tool table drifts with the server's tool names.
- Everything past a typed command stays open until forge rules and a
  per-session identity exist.

### Mitigations

- The budget is a CI check with percentile targets and hard bounds, and the
  failure verdict is the same as today's for an undispatched session (ask).
- The Go bump moves niwa onto a supported release; the mvdan pin moves only
  when the corpus and the differential job both pass.
- Every unresolved refusal names what to rewrite: write the script path
  literally, name the destination as `HEAD:refs/heads/<branch>`, or move the
  code into a file.
- The mention reading can only say "can't tell" and is the one exception the
  design names.
- The tool table is `[gate]` data, so a rename is a config change.
- The out-of-reach list names the forge follow-ups: a `v*` tag ruleset on
  every repo that releases from tags, and a pull-request rule on the repos
  that accept direct pushes to `main` once their release push moves off the
  owner's token.
