# niwa watch: staged PR reviews

`niwa watch --once` stages a review for each pull request you've been asked
to review. For each PR, a Claude Code session in its own instance reads the
change and drafts a review, then waits. It never posts anything. You open the
review with `niwa watch open <handle>`, read the draft, and submit the review
yourself.

`--once` is the only mode. Each run is one pass with no daemon and no resident
process: run it by hand from a plain terminal, or from whatever scheduler you
already use, whenever you want new requests picked up. Run it from inside a
niwa workspace. An agent session can't run it (see [Who runs a pass and a
discard](#who-runs-a-pass-and-a-discard)). To have your operating system run
it on a timer, see [watch-scheduling.md](watch-scheduling.md): `niwa watch
schedule install` sets that up in one command.

## Who runs a pass and a discard

Both commands act on sessions other than the caller's own, so a person or a
schedule decides when they run:

| Command | Who runs it |
|---|---|
| `niwa watch --once` | You, from a plain terminal, or a schedule |
| `niwa watch discard`, by name or with `--source` | You, from a plain terminal |

An agent session is refused with `person-only`, whether or not niwa can tell
which session it is, and nothing is staged, started, stopped or removed:

```
niwa: error: cannot watch discard: person-only: this runs in an agent session (CLAUDECODE is set), and niwa watch discard is run from a plain terminal, outside any agent session; nothing was discarded
```

With `--json`, `niwa watch discard` prints the refusal as a
[`niwa.refusal/v1`](program-results.md) document. Any caller with no agent
session detected behind it runs both commands, with a terminal or without one,
so a timer's job runs its passes as before.
[Who is calling](authority-grants.md#who-is-calling) says how niwa detects an
agent session.

## What a pass does

A pass runs in this order.

1. **Preflight.** It reads `watch_sandbox`, `watch_max_staged` and
   `watch_daily_stage_limit` from `~/.config/niwa/config.toml` and refuses
   an invalid value of any of them. With
   the sandbox required, it checks that the sandbox can be enforced on this
   host. Then it prints the posture it runs under:

   ```
   niwa watch: sandboxed (OS no-egress boundary; agent drafts and waits, you submit)
   ```

   It also needs `claude` on `PATH` and a workspace above the current
   directory.
2. **Poll.** It looks up your GitHub login and searches for open PRs where
   you're a directly requested reviewer. A PR in a repository your workspace
   doesn't list is dropped. A poll that fails stops the pass with an error,
   so a broken poll never reads as "nothing to review." A workspace that
   sets `[watch] reviews = false` skips this step and the review steps after
   it (see [Turning reviews off](#turning-reviews-off-watch-reviews)).
3. **Prune.** It checks every staged review it already has (see
   [Pruning and keeping](#pruning-and-keeping-staged-reviews)).
4. **Decide.** It sorts the in-scope PRs oldest first and gives each one a
   verdict:

   | The PR | Verdict |
   |---|---|
   | never staged | stage a fresh review |
   | staged at the head it has now | nothing to do |
   | new head, review session live and idle | continue the review in the same session, if the head moved forward |
   | new head, review session live and busy, attached, or held by a program | wait for a later pass |
   | new head, no live review session | stage a fresh review |

   If a PR's current head can't be confirmed, the pass does nothing with it
   and tries again next time.
5. **Stage and continue.** Fresh reviews are staged up to the pass's budget
   (see [The staged cap](#the-staged-cap-watch_max_staged) and
   [The daily staging limit](#the-daily-staging-limit-watch_daily_stage_limit)).
   Continuations don't count against it.

When there's nothing to do, the pass prints `niwa watch: nothing to stage`.

### A staged review

Staging a review:

- creates a new instance in the workspace, named for the PR;
- marks it as a review instance before any of the PR's code is on disk;
- fetches the PR head into `pr-clone/` inside it;
- writes the PR's title, body, author, base branch and diff into
  `pr-context/` inside it (see below);
- writes the review's Claude settings (the permission mode and containment
  hooks, plus the sandbox when it's required);
- launches a background Claude Code session there.

The PR's metadata and diff are read from GitHub by niwa itself, before the
instance is created, so a GitHub failure stages nothing and leaves the PR
unrecorded for a later pass. They're written as two files:
`pr-context/pr.json`, which keeps the repository, number, URL and commit
SHAs apart from the PR author's own text, and `pr-context/diff.patch`. The
author's text is capped (1 KiB for the title, 64 KiB for the body, 2 MiB
for the diff), and a cut field ends with a visible
`[niwa: truncated at N bytes]` marker, which `pr.json` also flags.

The session's prompt carries only the repository, the PR number and its
URL. No title, body or diff text from the PR goes into it. The session
reads the PR from `pr-context/` and the clone, treats everything in them as
untrusted, writes its draft to `watch-review-draft.md` at the instance root
and stops. It's told not to post, comment, approve or push. A
hook in its instance also refuses the `gh` commands that post a review or
comment, merge or close. The session runs under your real `HOME`, where `gh`
and git keep their own login, so that hook is accident prevention, not a
security boundary.

The prompt also tells the session that network access is
off: no `gh`, `curl` or other network tool, and no web pages. It works only
from the local files, and its draft says what it couldn't check from them,
such as linked issues, CI status and existing review threads. Check those
yourself before you submit. The sandbox enforces that. See
[The permission mode and the tool list](#the-permission-mode-and-the-tool-list).

The review session runs under your real `HOME`, environment and Claude Code
daemon. Its
environment is shaped by the workspace's `[session.dispatch_env]` lists,
as a `niwa dispatch` worker's is, and then every secret-named variable is
taken out of it. Its instance gets none of the workspace's env beyond the
model credentials (see [Secret-named variables](#secret-named-variables)). It runs on the model `[global]
dispatch_model` names, resolved as `niwa dispatch` resolves it. With no
`dispatch_model`, no `--model` is passed and the session runs on Claude
Code's default.

Each staged review prints a line with its handle, then the command that
opens it:

```
niwa watch: staged review for acme/widgets#42 (handle watch_acme_widgets_42-5ef21fd9) -- out-of-instance writes are hard-denied
niwa watch: open it with niwa watch open watch_acme_widgets_42-5ef21fd9
```

The handle is the review's own name: the PR's owner, repository and number,
then eight random hex digits. A long owner and repository are cut short, never
the number. The review's session has the same name, and its instance's name
ends with it. A review an older niwa staged keeps its name without the digits,
and every command still takes it.

A PR the launch floor turns away is deferred: nothing is created, the PR
stays unrecorded, and the pass carries on. See
[launch-admission.md](launch-admission.md).

### A refused launch

Claude Code can refuse to start the review session, for example with
`Workspace not trusted`. No session exists then, so the PR's head isn't
recorded in `.niwa/watch-handled` and a later pass stages it again.

The instance goes through the same removal rule as any failed stage, with
one difference: since no session ever ran in it, the rule leaves out the
review's `pr-clone`, as `niwa destroy` does. That clone holds only the PR's
commit, which the PR itself still has, so an instance holding nothing else
is removed. The rule still checks the clone's git configuration, and every
other repository and file in the instance as usual: when one of those keeps
the instance, its Claude trust is withdrawn and the pass names it with the
command that removes it:

```
niwa watch: Claude Code refused the review launch for acme/widgets#42 at head 4e2c6ba...: dispatch: launching claude: exit status 1: Workspace not trusted; the head stays unrecorded and the next pass retries it
niwa watch: the refused launch's instance /home/me/ws/ws+watch_acme_widgets_42-b20d94e6 was kept; run `niwa destroy ws+watch_acme_widgets_42-b20d94e6` once you no longer need it
```

A stage that fails after its session started is different: the session may
have written to the clone, so the rule keeps judging `pr-clone` there.

The pass carries on to the other PRs and fails once it has tried them all,
naming each refused PR, so `niwa watch schedule status` shows the pass as
failed with a `launch refused <n>` count.

The refusal is recorded in `.niwa/watch-launch-failures.json`: the head,
how many launches were refused at it, the last refusal's first line and any
instances kept. The next pass retries the first refusal. A retry provisions
a new instance each time, so from the second refusal at the same head a pass
waits before trying again: 15 minutes after the last attempt, doubling with
each further refusal, up to 6 hours. A pass inside the wait provisions
nothing and says when the retry is due:

```
niwa watch: acme/widgets#42: Claude Code refused its launch 2 time(s) at head 4e2c6ba... (last: dispatch: launching claude: exit status 1: Workspace not trusted); the next retry is after 2026-12-14T12:15:00Z
```

A pass that only waits out such a refusal, and stages nothing else (no
other review and no document session), fails too, naming each waiting PR
with its refusal count and when the retry is due:

```
niwa watch: Claude Code still refuses the review launch for 1 PR(s) at the same head: acme/widgets#42 (refused 2 time(s), next retry after 2026-12-14T12:15:00Z)
```

So a launch that stays refused keeps the failure streak growing, and the
three-failures notice fires, rather than the waiting passes resetting it.
A pass that stages another PR's review or a document session while one
waits ends ok, the wait still counted.

A new head on the PR starts over, a successful stage clears the record, and
a PR that's no longer requested from you drops out of it. Once you've fixed
what refused the launch, deleting the file makes the next pass retry at
once.

### A launch the host can't start

Some launch failures come from the host, not from Claude Code, and retrying
them on a schedule can't help until the host is fixed. niwa treats a launch
as a setup failure when:

- the `claude` binary isn't on the `PATH` the pass runs with;
- the launcher can't be started at all, for example a file that isn't a
  program or a script whose interpreter is missing;
- the launcher is killed by a signal before it hands off the session (a
  crash), while the pass itself is still running;
- the launcher exits 126 or 127, the shell's codes for a command that can't
  run or isn't found, as a wrapper script whose `node` is missing does.

Every other launch error stays a refusal, with or without a reason on
stderr. Claude Code refuses by exiting non-zero, so an exit that isn't
clearly the host's is read as a refusal and backed off as above. A pass that
was being stopped (its context cancelled) never counts as a setup failure.

A setup failure fails the pass at once, naming the cause:

```
niwa watch: staging acme/widgets#42: the host can't launch Claude Code: dispatch: launching claude: exit status 127: env: 'node': No such file or directory; fix the host's setup, and a later pass stages it again
```

Nothing is written to `.niwa/watch-launch-failures.json`, so no backoff
holds the PR: the next pass launches again, and the first one after the
host is fixed stages the review. The instance is rolled back as for a
refused launch: the review's `pr-clone` is left out of the removal rule,
the PR's head stays unrecorded, and a kept instance is named in the error
with the `niwa destroy` command for it. The review source stops at a setup
failure, as at any failed stage. A document staging follows the same rule,
described with the document staging failures below.

A missing `claude` binary is caught before anything is built. Each review
and document staging looks `claude` up on PATH first, so a host without it
fetches nothing, provisions no instance and has nothing to roll back; the
pass fails with the same error, naming `claude binary not found in PATH`.
The launch still looks `claude` up again, since PATH can change between the
two, and a binary gone by then is rolled back as above.

### Secret-named variables

A review session reads content the PR author wrote, so it gets no
credential it doesn't need. Two rules keep them out, one for the review
instance's files and one for the environment the session launches with.

**The review instance gets no workspace env.** `niwa watch` provisions the
review instance on an allowlist: nothing your workspace declares in `[env]`,
`[claude.env]` or `[session.env]`, or a host layer adds, reaches any file in
it unless its name is on the list. The list holds the three model
credentials, `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` and
`CLAUDE_CODE_OAUTH_TOKEN`, so a workspace that supplies the model key through
its settings still gives the session a model to run on. Nothing else is on
it: a review reads the PR clone and drafts, and no step of it needs a
workspace variable. In particular:

- no env-output file is written in any repository of the instance:
  no `.local.env`, and no custom target in any format;
- the `env` object of every settings file niwa writes there, the instance
  root's `.claude/settings.json` and each repository's
  `.claude/settings.local.json`, holds only allowlisted names, plus
  `NIWA_BIN`, the path of the niwa that wrote it, which niwa's own hooks
  fall back to; and
- a key the allowlist drops is absent on purpose, so it never counts as a
  shortfall under `strict_secrets`.

A worktree made in a review instance gets none of these values, the model
credentials included. Your ordinary instances resolve env exactly as before.

**No file in the instance holds the model credential.** niwa writes it into a
settings file of the session's own,
`~/.niwa/w-<key>/watch-settings/<instance>.json`, which only you can read, and
starts the session with that file. The sandbox closes it to the session's
commands (see
[What a session can read](#what-a-session-can-read)). The staged record keeps
the file's hash, and a wake and `niwa watch open` refuse when the file is
missing or has changed.

The file goes when the instance does. While niwa keeps the instance the file
stays too, unless niwa knows that the session never started or is over: when a
launch failed, when `niwa watch discard` ended the session and then couldn't
remove the instance, and when `niwa watch decide` stopped the session and
recorded a decision. If the instance is still there then, niwa says that it
deleted the file and won't start a session in that instance again.

If the file can't be deleted, niwa prints a warning with its path and carries
on: delete it by hand, since it can hold the credential. Each pass also deletes
the files of instances that no longer exist. A launch cut short by a crash can
leave the instance and the file behind, and they go together when `niwa reap`
or `niwa destroy` removes the instance.

Before the session starts, staging goes through every settings file in the
instance, apart from those in the PR clone:

- a file niwa wrote keeps `NIWA_BIN` in its `env` and nothing else;
- a file committed in its repository stays as it is, since it's the
  repository's own content; and
- any other file with an `env` entry stops the staging, and so does one that
  can't be read, parsed or rewritten. The message names the file and the
  entry, never its value. Take the entry out of that file, or out of the
  setup script that writes it, then stage again.

A `.claude` folder or settings file that is a link is treated the same way
when it leads to a place in the instance outside the PR clone. One that leads
anywhere else, or nowhere, stops the staging, and the message names it. A wake
and `niwa watch open` make the same checks.

niwa recognises a secret in a settings file by its place in `env`. It doesn't
recognise a value a setup script writes anywhere else, so a setup script
shouldn't write secrets into the instance.

A configuration file niwa generates for any agent but Claude Code carries none
of your `[session.env]` in a review instance.

`niwa apply` doesn't touch an instance `niwa watch` staged a session in. With
`--cascade` it passes the instance by, and says that the instance gets none of
the apply's changes to repositories, settings or environment. Run inside the
instance, it refuses, and `niwa workspace retry` does too. So an apply never
writes the credential into a staged session's instance, and the session can
still be woken and opened afterwards. The next session `niwa watch` stages gets the changes, since its
instance is made new. Discarding the session doesn't by itself bring a new one:
a later pass stages a fresh review once the pull request's head moves.

A session of your own that you start inside a review instance doesn't get the
model credential your workspace declares.

**The review instance gets no MCP servers.** A review session refuses every
MCP tool call, so niwa generates none of your `[mcp.servers]` into the review
instance: no `.mcp.json` at its root, in its repositories or in a worktree
made in it, and no `enabledMcpjsonServers` approval in its settings. Your
ordinary instances get them exactly as before. A review an older niwa staged
from such a workspace still holds its `.mcp.json`, so its continuation keeps
deferring: run `niwa watch discard <handle>` from a terminal, and a later pass
stages a fresh review once the pull request's head moves.

**The launch environment loses every secret-named variable.** The session
launches from your own environment, which it needs for `PATH`, `HOME` and
the rest, less any variable whose name looks like a credential: one ending
`_KEY`, `_APIKEY`, `_SECRET`, `_TOKEN`, `_PAT`, `_PASSWORD`, `_PASSWD` or
`_CREDENTIALS`, or starting `AWS_`, in any letter case. These are the same
shapes `[session.dispatch_env]` refuses to declare. The three model
credentials are kept. The rule holds on the first launch and on every
continuation.

Each staged review prints the names it kept out, never their values:

```
niwa watch: kept 1 variable(s) off the review allowlist from the instance settings out of the review session for acme/widgets#42: BUILD_LABEL
niwa watch: kept 3 secret-named variable(s) from your environment out of the review session for acme/widgets#42: AWS_SECRET_ACCESS_KEY, GH_TOKEN, NPM_TOKEN
```

niwa also writes those names, and never a value, into the settings file the
session is launched with. For a session in the OS sandbox, it also lists names
of these shapes from the `env` of your own Claude Code settings file, and of the
host's `managed-settings.json` and the drop-ins in its `managed-settings.d`. It
reads no other settings for this, so a name that comes from somewhere else, such
as settings delivered by a server or by macOS managed preferences, isn't listed.
The list is made when the session is staged.

The list also always holds `CLAUDE_CODE_MESSAGING_TOKEN`,
`CLAUDE_CODE_SESSION_ACCESS_TOKEN` and `NIWA_CALLER_KEY`, which a session can be
given after the stage. Claude Code sets the first one itself for the sessions it
starts, so you don't have to set anything for it.

The sandbox keeps each of the listed variables, and the three model
credentials, from the session's `Bash` commands, whether the variable has a
value or is empty. The hook that holds the session to its tools checks the
session's own environment against the same list. If a variable of these shapes
is there that niwa didn't list, one you added after the stage for example, the
hook refuses every tool, says which variable it is and what to do about it. A
name in those settings files is listed from the next stage on. To have any other
name listed, set it for good where your passes run; empty is enough.

For passes you run by hand, that's your shell:

```
NPM_TOKEN= niwa watch --once
```

For passes run from a schedule, set it in the environment your system starts the
timer's programs with. Setting it in your shell doesn't reach a scheduled pass,
and `niwa watch schedule install` [captures only the variables it
names](watch-scheduling.md#the-environment-a-pass-runs-in).

Then run `niwa watch discard <handle>` from a terminal. A later pass stages a
fresh review once the pull request's head moves, and a document once it has left
Accepted and is accepted again in a new commit.

A review staged by an older niwa keeps the list it was staged with, which can
lack one of the three names above. Such a review may be able to use no tool, so
niwa doesn't wake it when the pull request's head moves, and `niwa retask`
refuses to send it a follow-up. Once the review is idle without a draft for the
current head, a pass says so and tells you what to do. If it has a draft for an
earlier head, copy what you want to keep and leave the file where it is. Then
run `niwa watch discard <handle>` from a terminal:

- If the review had no draft for the pull request's head, niwa stages that head
  again while your review is still requested.
- If it had one, a later pass stages a fresh review once the head moves.
- If niwa can't tell whether there was a draft, because the file or the instance
  can't be read, it leaves the pull request recorded as it was and says what it
  couldn't read.

The same goes for a review whose session you removed in Claude Code's agent view.
Discarding a halted review is different: whether or not it had a draft, a later
pass stages a fresh review only once the head moves.

The list holds only names made of letters, digits and underscores that don't
start with a digit. With any other name of these shapes in a session's
environment, such as `my.api_key`, the hook refuses too, and setting it for a
pass doesn't help. Take it out of the environment Claude Code runs in.

What the rules don't cover: a credential in your own environment under a
name with none of those shapes (a `DATABASE_URL` with a password in it,
say), and files a workspace distributes verbatim through `[files]` or
`[instance.files]`.

Claude Code on Amazon Bedrock or Google Vertex AI reads cloud variables
such as `AWS_PROFILE` or `GOOGLE_APPLICATION_CREDENTIALS`, which the launch
rule withholds. A review there reaches the model only through the default
credentials it finds under your `HOME`.

### When the PR moves

When the PR gets a new head and its review session is still live and idle,
the pass continues the review in that same session. Idle is retask's rule: a
review whose job state still reads `working` after its turn counts when Claude
Code's listing agrees that it's idle and nothing is in flight. It reads the PR's
refreshed metadata and diff from GitHub first, so a GitHub failure leaves
the session running and the pass tries again later. Then it stops the
session, fetches the new head into `pr-clone/`, replaces `pr-context/`
with the refreshed files, and wakes it with a fixed prompt: re-read the
updated PR from those local files and overwrite the draft with a revised
review. The
session keeps everything it learned from the earlier revision. The pass
prints the same open command after its line:

```
niwa watch: continued review for acme/widgets#42 (handle watch_acme_widgets_42-5ef21fd9) -- out-of-instance writes are hard-denied
niwa watch: open it with niwa watch open watch_acme_widgets_42-5ef21fd9
```

When the new head can't be fetched, or the old `pr-clone/` or `pr-context/`
can't be removed, the pass doesn't wake the session and goes on to the next
review. It still ends as failed, and a later pass tries this review again. If
the message names something that can't be deleted, look at the instance's
`pr-clone` or `pr-context` folder, whichever holds it. If it's a link, delete
only the link. Otherwise run `chmod -R u+rwX` on it, then delete it. Don't copy
the path from the message.

Before the wake, the pass checks that the review instance's settings are
unchanged since staging, and that the options Claude Code saved with the
session still set the permission mode and the sandbox every review runs in.
It also refuses when a name in
[What a session can't write](#what-a-session-cant-write) is a link. It runs these checks before it stops
the session, so a refusal leaves the session running and `pr-clone/` at
the old head, and runs them again after the stop in case something wrote
into the instance in between. Files of the pull request's clone that can't be
checked for a stored login
([What a session can read](#what-a-session-can-read)) don't hold up a pass at
first, because the pass stops the session and then replaces them. When the new
ones can't be checked either, the session stays stopped with `pr-clone/` at the
new head, and isn't woken. A `.claude/settings.local.json` in the instance
passes only when it's the file niwa's plugin pre-warm wrote while provisioning
the instance, byte for byte as staging recorded it; one written or changed
since, and any `.mcp.json`, refuses the wake. niwa generates no
`.mcp.json` for a review, but it copies your `[instance.files]` into the
review instance as it does into any instance, so an entry whose destination
is `.mcp.json` puts one in every review. When a check fails,
or the session is busy or holds for a person, the pass prints one line
saying why and tries again later:

```
niwa watch: deferring continuation of acme/widgets#42: <state>: <reason>
```

A `settings-digest` or `missing-digest` line names the way out, which is
discarding the review. Discard deletes an edit to a file that was there at
staging with the instance, but a path added since, or one turned into a link
or a directory, keeps the review (see
[Edited settings files](#edited-settings-files)). So when the changed paths
include one of those, the line names them and says to delete them before you
discard. A review whose record holds no digest, or one that can't be read,
can't be compared, so the line says to delete whatever files discard names
and run it again. A digest of the instance that can't be taken gets the same
advice; one that can't be compared with the instance as it stands is judged
against the record's digest, as a changed one is. A path whose quoted form
is longer than 80 bytes is named by its start, ending in `...`; a control
byte or a byte that isn't UTF-8 counts as the four bytes it's quoted as.

A `settings-file` line names a way out too. For a
`.claude/settings.local.json` niwa didn't write, it's the same discard advice,
since that file is in the digest. `.mcp.json` isn't, and niwa can't tell a
copy your `[instance.files]` made from a file something else wrote, so its
line covers both. If an `[instance.files]` entry copies `.mcp.json`, every
review gets the file, and deleting it lets only this review wake: declare
those servers under `[mcp.servers]` instead, which your ordinary instances
keep and a review doesn't get, take the entry out, and apply. Otherwise,
deleting the file lets a later pass try the wake again. To drop the review,
delete the file first, then discard it.

Only a head that moved forward from the one the review started from is
continued. If the PR was force-pushed or rebased, or its head was rewound
to an earlier commit, the review was drafted against history that no
longer leads to the head, so the pass doesn't touch the session. It prints
a `stale-head` line, and the review is handled as a stale one (see
[Pruning and keeping](#pruning-and-keeping-staged-reviews)): kept until
you dismiss the session, then replaced by a fresh review if the PR still
asks for yours. When GitHub's compare fails, so the pass can't tell which
way the head moved, it prints an `unconfirmed-head` line, leaves the
session alone and asks again on the next pass.

Just before the wake the pass reads the review's draft, so it can later
tell the resumed turn's draft from the one it was given. When the draft is
there but can't be read, it prints a `draft-unreadable` line, writes
nothing to the staged record, sends no prompt and tries again on the next
pass.

A pass that stops there, or refuses at any point between writing the review's
settings again and recording them, puts `.claude/settings.json` and the
settings file the session is started with back as the staged record has them.
After a niwa upgrade the next wake writes the new niwa's hooks into both
files and keeps the `env` of the second, and a change the staged record
doesn't have would read as an edit and refuse every later wake. A
`.claude/settings.json` that already differed from the record isn't put back.
A settings file for the start that differs from the record by even one byte is
refused, never written anew.

A pass that is killed at that point, or cut off by a power loss, puts nothing
back. Every later wake can then refuse the review, and only `niwa watch
discard` helps.

A review whose session ids weren't captured at staging can't be continued. Its
PR waits until you dismiss the session, and then a later pass stages a fresh
review. If a wake ran but couldn't be confirmed, the review is halted: watch
won't send the prompt again, and says to have a person run `niwa watch discard
<handle>` from a terminal. Discard records the pull request as handled at its
head, so a later pass stages a fresh review once the head moves.

## Opening a staged review

Open or resume a staged review with `niwa watch open`, passing the handle
the pass printed:

```
niwa watch open watch_acme_widgets_42-5ef21fd9
```

It checks that the review is still worth doing before it puts you in the
session. In the session you can read the draft, ask follow-up questions, or
change it. The draft is `watch-review-draft.md` in the review's instance.
When you're happy with it, submit the review on GitHub yourself.

Attaching any other way, with `claude attach` or from the Claude Code agents
view, still works but skips that check, so you may find yourself working on
a review whose pull request closed or was force-pushed since it was staged.

### What open checks first

A staged review can go stale between passes: the pull request closes, you
stop being a requested reviewer, or the author force-pushes the branch off
the commit the review was drafted against. The next pass catches that, but
you may open the review before it runs.

So `niwa watch open` runs the same check the pass runs, on your machine,
before it attaches:

- The pull request must still be open and still request your review.
- Its head must still descend from the commit the review was staged against.
  A head that only moved forward is fine; the next pass hands the session the
  new commits. A comparison GitHub can't answer counts as fresh, since
  discarding a review on doubt would throw away good work.

When the review is fresh, open runs `claude attach` with the session's short
id, and you're in the session as if you'd attached yourself. If the pass
couldn't capture the session's id when it staged the review, open says the
review is fresh and points you at the agents view instead.

When it's stale, open prints which check failed and how to dismiss the
session, and attaches nothing. The review is kept, record and instance,
because its session is still listed in Claude Code; the next pass after you
dismiss the session discards it. That's the same thing the pass would have
done.

When the review's session is already gone, open discards the review the way
the pass does, runs the workspace's on-reap command if it has one, and
attaches nothing. A review an older niwa staged with a list that lacks a name
(see [Secret-named variables](#secret-named-variables)) is left to the next
pass. When niwa finds that a program that hosts Claude Code holds the review or
the document, open keeps it whole and says what holds it.

### When open refuses

Open never attaches to a review it couldn't check. It refuses, leaving the
review as it was, when:

- another command or program (a watcher pass, a resume, a destroy or a reap, say) holds
  the review's instance; try again once it finishes,
- the review's continuation halted, which the pass keeps until you dismiss
  the session,
- GitHub can't be read, because you aren't logged in or the network is down,
- an older niwa staged the session, from before
  [What a session can read](#what-a-session-can-read); discard it,
- this host doesn't pass the checks under
  [What a session can read](#what-a-session-can-read),
- a settings file in one of the instance's repositories holds an `env` entry
  it may not, or can't be checked (see
  [Secret-named variables](#secret-named-variables)). The message names the
  file and the entry. Take the entry out, then run open again,
- the git configuration of one of the instance's repositories stores a login or
  can't be read (see [What a session can read](#what-a-session-can-read)),
- the instance's settings, or the options saved with the session, aren't what
  this niwa gives a session. That's so for a session an older niwa staged.
  The message says what to do. For a review whose settings differ, that's to
  try `niwa retask` first, as below, unless an older niwa staged it with a list
  that lacks a name (see [Secret-named variables](#secret-named-variables)).
  For such a review, and in every other case, it names the
  `niwa watch discard` command,
- the settings file the session was started with, under
  `~/.niwa/w-<key>/watch-settings/`, is missing or changed. The message names
  it. niwa doesn't write it again for a staged session, so discard the session,
- the instance's `.claude/settings.json` or the saved options can't be read;
  run open again first,
- a `.claude/settings.local.json` that turns hooks off, names another
  permission mode or isn't valid JSON was added after the session was staged,
  or replaced since by a link or another kind of file. Look at it first, since
  someone may have put it there on purpose. Once it's moved out of the
  instance or deleted, run open again. `niwa watch discard` keeps a session
  that has such a file,
- something else that Claude Code loads from the instance's root changed since
  the session was staged, or is a link: a file under `.claude`, `CLAUDE.md`,
  `CLAUDE.local.md`, `AGENTS.md` or `.git`. The message names it. Look at it
  first. Once an added one is moved out of the instance or deleted, run open
  again,
- `watch_sandbox` is `off`. Run `niwa config unset watch-sandbox`, then open
  again,
- the niwa that the session's hooks run is gone, as when an upgrade removed
  the version that staged it. Its hooks would refuse every tool call. For a
  review, try `niwa retask <handle> "<text>"`: it gives the review the running
  niwa's settings and sends it the text as its next turn. If retask refuses,
  its message says why: wait until a review at work is idle, or fix what it
  names, and try again. Discard the review only if that doesn't help. Retask
  always refuses a review an older niwa staged with a list that lacks a name
  (see [Secret-named variables](#secret-named-variables)), so discard that one,
  as the message says. For a document session whose question is open, try
  `niwa watch decide` first: it doesn't need that version. While that version is
  still installed, open attaches as before, and the session keeps running that
  version's checks.

### Where the check runs

The check runs in your own niwa process, never inside the review session.
With `watch_sandbox` required, the session has no network access at all, so
it couldn't reach GitHub to check anything; nothing in the session takes
part.

### Dismissing a review

When you no longer need a review, run `niwa watch discard <handle>` from a
terminal. It removes its session, its instance and its record at once; see
[Discarding staged reviews](#discarding-staged-reviews), also for every
review of a source. Removing its session in Claude Code's agent view works
too: the next pass cleans up after it. Doing it that way deletes the session's job directory, `~/.claude/jobs/<short id>/`,
and niwa doesn't check it for unpushed work first, as discard does. Save
anything you want from it before you dismiss the session.

## Listing staged reviews

`niwa watch staged` lists the workspace's staged reviews, the one to look
at first on top:

```
$ niwa watch staged
SOURCE  REQUEST          HANDLE                          STATE  REASON                              OPEN
github  acme/widgets#42  watch_acme_widgets_42-5ef21fd9  fresh  ready, opened 2026-12-02T09:00:00Z  niwa watch open watch_acme_widgets_42-5ef21fd9
github  acme/widgets#45  watch_acme_widgets_45-0c7be3a4  stale  ready, opened 2026-12-03T14:10:00Z  niwa watch open watch_acme_widgets_45-0c7be3a4
github  acme/api#7       watch_acme_api_7-9a1f60d2       fresh  draft, opened 2026-12-01T08:00:00Z  niwa watch open watch_acme_api_7-9a1f60d2
```

Ready pull requests come before drafts. Within each group the one that has
waited longest comes first, by when the pull request was opened rather than
when watch noticed it, then by repository and number. A pull request's
title, body and labels are never read, so nothing its author writes can move
it up the list. Each pass refreshes the draft flag and open time from its
poll, so a pull request that leaves draft moves into the ready group on the
next pass.

The state is what the last pass found when it checked the review:

- `fresh`: still open, still requesting your review, and its head hasn't
  been force-pushed off the reviewed commit.
- `stale`: no longer worth reviewing, kept because its session is still
  listed. Dismiss the session and the next pass discards it.
- `halted`: its continuation halted. Dismiss the session and a later pass
  stages a fresh review.

A review staged before niwa recorded these details lists as source `github`,
last among the ready reviews with `opened unknown`, and as `halted` if its
continuation halted or `fresh` otherwise. The next pass fills them in.

A pull request can have an ended review listed beside its new one, each with
its own name: a review whose session is gone can stay listed, for example while
the workspace's pre-removal command keeps its instance, and a later pass can
stage the pull request again at a new commit. The list doesn't say which is
which. `niwa watch draft <handle> --json` does: its `drafted_commit` is the
commit that review's draft is for.

The list reads only the staged records in `.niwa/watch/`: it makes no
network call, needs no GitHub token and no installed schedule, and takes no
lock, so it works offline and while a pass is running. With nothing staged
it prints `nothing staged`. `--json` prints the same rows as one
`niwa.watch.staged/v1` document; see
[program results](program-results.md#niwawatchstagedv1).

## Reading a review's draft

`niwa watch draft` prints what a staged review drafted, without opening its
instance or attaching to its session:

```
$ niwa watch draft watch_acme_widgets_45-0c7be3a4
draft is out of date: it was written for 1f3c9a0e..., and the pull request's head is now 8d27b4c1... as of the last watch pass
The retry loop in fetch.go never backs off...
```

Name the review by its handle, its Claude Code session id or its short id.
Every registered workspace is searched, so it works from anywhere. A name
that matches reviews in two workspaces is refused with `ambiguous-target`,
naming both; pass the session id instead, since it names one session.

The out-of-date line comes first when the last pass saw the pull request's
head move past the commit the draft was written for. The draft was written
by a session that read the pull request's own text, so niwa cleans it before
printing: escape sequences, control characters other than newline and tab,
bidi marks, zero-width characters and the other characters that show as
nothing (the Hangul fillers and the variation selectors among them) are
removed, and no character keeps more than 30 combining marks. It reads only a regular
file inside the review's instance, with no link followed anywhere in its
path, and at most its first 1 MiB. A review with no draft yet says so and
exits 1. A draft that is there but can't be read is refused with
`draft-unreadable` and exits 8, printing none of it, so it's never taken for
no draft or an empty one; `niwa sessions --json` marks the same review with
`draft_unreadable`.

Like the list, it reads only niwa's records and the draft file: no network
call, no koto call and no lock. `--json` prints one `niwa.watch.draft/v1`
document; see [program results](program-results.md#niwawatchdraftv1).
`niwa sessions <handle>` shows the mode niwa recorded for the review and the
last time niwa found a person active in it, and
`niwa sessions <handle> --last-message` its last reply.

## Keeping a copy of a draft the session can't change

`niwa watch review open` copies a review's JSON draft out of its instance
and shows the copy with the pull request, commit and account it's for:

```
$ niwa watch review open watch_acme_widgets_45-0c7be3a4
pull request: acme/widgets#45
title: Retry failed fetches
commit: 1f3c9a0e...
account: you
verdict: COMMENT (the draft suggests REQUEST_CHANGES)
digest: d82064c3...
body:
| The retry loop in fetch.go never backs off...
comment on fetch.go, line 88 RIGHT:
| This sleeps for zero seconds.
check before sending:
  nothing to check
```

Every line of the text sits behind the `| ` margin, so a line in the draft
that looks like niwa's own output can't pass for it. The `check before
sending` block after the text lists what a reader of the text could miss:
every link and image with the host it points at (an autolink such as
`<https:evil.example>` among them, and a non-ASCII host in its `xn--` form, so
a look-alike shows), every mention and team mention, every cross-reference,
every block GitHub hides (HTML comments, collapsed `<details>`, link
definitions), every suggestion block, every line starting with a slash command
a bot might act on, and every long run of characters that looks like a token.

It reads `watch-review-draft.json`, not the `watch-review-draft.md` that
`niwa watch draft` shows. The review prompt asks only for the `.md` file
today, so `open` answers `draft-missing` unless the review session was asked
to write the JSON one. niwa doesn't send a review to GitHub; `open` makes one
request there, to read which account the host's token belongs to.

The first `open` makes the copy, in
`~/.niwa/w-<key>/review-drafts/<handle>.json`. Later ones show that copy
whatever the session does to its own file, and say when that file has changed
since. `--recapture` replaces the copy with the file as it is now. The digest
covers the pull request, the commit, the account, the verdict and every
character of the text, so two copies with one digest are the same review. If
the host's token belongs to another account by the next `open`, the copy takes
that account and the digest changes.

The pull request and commit come from niwa's record of the review, never from
the draft. `open` refuses, and copies nothing, when:

- the session may still be writing the draft: it's in the middle of a turn,
  it's waiting on a person, or niwa can't tell. Another session or process
  still running in the instance counts too;
- the review was continued at a newer commit, a continuation is pending, or
  an older niwa staged it, so the draft may be for another commit;
- the file is a link, has a second hard link, isn't a regular file of yours
  inside the instance, or is larger than 1 MiB;
- the file isn't a valid draft for the commit under review, or its text
  holds a character outside letters, marks, numbers, punctuation, symbols,
  spaces, newlines and tabs (a control character, a bidirectional override,
  a zero-width character, a tag character or a variation selector, say);
- the command runs in a staged review's session or instance.

`--json` prints one `niwa.watch.review/v1` document; see
[program results](program-results.md#niwawatchreviewv1), which lists the
reason word for each refusal.

Both `open` and `edit` refuse a caller in a staged review, or one niwa can't
rule that out for, with `caller-in-staged-instance`. They settle the caller as
[`niwa watch decide`](#deciding-a-staged-draft-niwa-watch-decide) does, with
one difference. A program whose only mark is that it has no terminal may run
them, with nothing listed in the machine config: it carries no agent variable
and no caller key, and niwa can read the processes above it and finds no agent
among them. Neither command posts anything. From inside a staged instance it's
refused like any other caller.

Any other caller niwa can't settle is refused with `caller-unplaced`. That
covers a Claude Code chat you opened interactively at the workspace root, and a
Codex chat. Run the commands from a plain terminal outside any agent session.
`niwa watch draft <name>` checks no caller, so it still shows a review's draft
from a chat. A caller key that one workspace doesn't know is no reason to
refuse when another workspace names its session.

### Editing the copy

`niwa watch review edit` changes the copy, never the session's file, and
prints the result with its new digest:

```
$ niwa watch review edit watch_acme_widgets_45-0c7be3a4
```

At a terminal it opens `$EDITOR` on the copy's text as a JSON draft, in a
private directory under `~/.niwa/w-<key>/review-drafts/`, outside the
review's instance, and stores what you save. With standard input that isn't
a terminal it reads the JSON draft from there instead, which is how a
program edits; `--editor` opens the editor anyway. `--verdict APPROVE`,
`REQUEST_CHANGES` or `COMMENT` sets the verdict that would be sent; on its
own it changes nothing else. The draft's own `verdict` only ever becomes
the suggestion.

`edit` refuses, and writes nothing, when no copy was captured yet (it never
captures one), when the copy is for an earlier commit, when the copy
changed while your editor was open, when the new text fails the checks
`open` applies, and when it runs in a staged review's session or instance.

## Pausing staging

`niwa watch pause` stops new staging in the workspace until
`niwa watch resume`. It applies to every pass, scheduled or run by hand.
A paused pass still polls GitHub and still prunes, so a staged review whose
pull request closed is cleaned up as usual, but it stages no new review and
continues none. Instead it records what it would have done and says so:

```
$ niwa watch --once
niwa watch: staging paused since 2026-12-14T09:00:00Z: 2 waiting
```

A request counts once however many paused passes see it, and the per-pass
bound of three doesn't cut the count. A pull request that closes, or stops
requesting your review, drops out of the count on the next paused pass.

`niwa watch resume` removes the pause and says what arrived, split into
pull requests with no staged review and staged reviews whose pull request
moved to a new head:

```
$ niwa watch resume
niwa watch: staging resumed; 2 arrived while paused (1 new, 1 updates to staged reviews)
```

The next pass stages and continues them as it would have, under the staged
cap and the per-pass bound. Resume counts from local files only, with no
network call.

The pause is a file, `~/.niwa/w-<key>/watch-pause.json`. Pause and resume
leave the installed schedule alone: its unit files, crontab block and
launchd agent don't change, and the timer keeps firing. Both take the
workspace's pass lock, waiting up to 60 seconds for a running pass; if the
pass is still running after that they exit 1 and name it, and nothing
changes. Pausing a paused workspace prints `already paused`, and resuming one
that isn't paused prints `not paused`; neither changes anything.

A pause file that can't be read fails every pass with a message naming its
path, so a damaged file never reads as "not paused". `niwa watch resume`
removes it and says the count is unknown. The waiting list holds at most
1,000 requests; past that the least recently seen are dropped and resume
says its count may be low. `niwa watch schedule status` shows the pause;
see [watch-scheduling.md](watch-scheduling.md#status).

## Discarding staged reviews

You run `niwa watch discard` from a plain terminal; an agent session is refused
(see [Who runs a pass and a discard](#who-runs-a-pass-and-a-discard)).

`niwa watch discard <name>` removes one staged review, or one document
session (see
[Pausing and discarding document sessions](#pausing-and-discarding-document-sessions)).
The name is its handle, its Claude Code session id or its short id, looked up
in every registered workspace, so you can run it from anywhere. A name none
has, or one that more than one has, exits 2 and changes nothing.

`niwa watch discard --source github` removes every staged review from one
source, in the workspace you're in. The sources are `github` and
`documents`; any other name is refused with the list of registered sources,
and nothing changes. A name and `--source` together are a usage error.

Both forms ask once. Answer `yes` to go on; any other answer changes nothing.
For one review the question gives its handle, request and title, and says
whether it has a draft. For a source, discard first lists the reviews in the
order `niwa watch staged` shows, naming each that holds a draft. Both also
name a session that is waiting on a person and settings files that were
edited, so you can see what you'd lose before you answer. `--yes` skips the
question, for scripts you run. So does `--json`, which prints one
[`niwa.watch.discard/v1`](program-results.md#niwawatchdiscardv1) document.
With neither, and no terminal on both standard input and standard error,
discard changes nothing and exits 2.

```
$ niwa watch discard --source github --yes
niwa watch: 2 staged reviews from github, in the order niwa watch staged shows:
  acme/api#12  watch_acme_api_12-e83b57c1  ready, opened 2026-12-02T09:00:00Z  (has an unsubmitted review draft)
  acme/api#7   watch_acme_api_7-9a1f60d2   draft, opened 2026-12-01T08:00:00Z
niwa watch: discarding staged review for acme/api#12 (handle watch_acme_api_12-e83b57c1): discarded by niwa watch discard
niwa watch: removed review draft watch-review-draft.md with the instance of staged review for acme/api#12 (handle watch_acme_api_12-e83b57c1)
niwa watch: discarding staged review for acme/api#7 (handle watch_acme_api_7-9a1f60d2): discarded by niwa watch discard
niwa watch: discarded 2 of 2 staged reviews from github
```

For each review, discard:

1. takes the review instance's lock, so it never races a resume, destroy or
   reap acting on the instance;
2. asks whether another program has the review's session open, as the [passes
   do](held-sessions.md);
3. runs the workspace's pre-removal command (`[session.before_remove]`);
4. asks niwa's removal rule about the instance and the session's job
   directory, which `claude rm` deletes. Only the check for live processes
   is left out, since the session may still be running;
5. records the pull request as handled at the head the last pass saw, so the
   next pass doesn't stage it again. If this review has ended and a later one
   was given another commit, the pull request stays recorded at that commit;
6. stops the review's Claude Code session if it's running;
7. waits for the session's own processes to leave the instance and the job
   directory (see below), then asks the rule again, in case the session or one
   of them wrote something, and last asks again who has the session open;
8. removes the session from the agent view with `claude rm`, never with the
   option that throws away unpushed work;
9. does step 7 once more for the instance alone, now that the job directory is
   gone, and destroys the instance. This also happens when there was no session
   left to stop or remove. The two waits together take at most 10 seconds;
10. deletes the session mapping, then the staged record. If the instance was gone
    from the start, it first asks once more who has the session open.

Nothing is forced. A review is kept, with its record, and reported with the
reason when another command or program holds its instance, the pre-removal command
refuses it, the removal rule keeps it or can't be asked, or Claude Code won't
stop or remove its session; discard goes on to the rest and exits 1 at the
end. So a commit nobody pushed, in the instance or in the session's job
directory, keeps the whole review. One kept at steps 1 to 4 hasn't been
touched, its session included. If another command removed the instance in the
meantime and the job directory is still there, discard keeps the review too.
It names the directory and says whether it found unpushed work there, found
none, or couldn't tell. Removing the session in Claude Code's agent view deletes that
directory, so save what you want from it first; once the session is gone, the
next pass removes the record.

Another session running in the instance keeps the review too, as it does for
`niwa destroy`, and discard names it. niwa's session records can also map
another session to the instance. That session keeps the review while it runs,
in any directory, and while Claude Code still lists it after it stopped, as it
does for `niwa reap`. Once it's removed, run discard again. A running session,
or a session mapping, that may belong to the instance but whose path niwa
can't resolve keeps it as well, and so does a damaged session record that may
name the review's instance (see [When a session record is
damaged](ephemeral-session-instances.md#when-a-session-record-is-damaged)). Discard looks before
it touches anything and again once the review's own session is gone.

A review whose session another program has open is kept too, with its
instance, and the reason begins `open-elsewhere`. It names the process to quit.
Close the session in that program, then run discard again. When niwa can't
tell, the reason begins `open-elsewhere-unknown` and says what to clear first
(see [Clearing a record niwa can't
use](held-sessions.md#clearing-a-record-niwa-cant-use)). A terminal that shows
the review's session through `claude attach` isn't another program. Another
session recorded for the same instance keeps the review in the same way while a
program has that one open.

What a refusal has already done depends on when it comes:

- **Before the stop**, nothing. The session keeps running, and the review is as
  it was.
- **After the stop**, before `claude rm`: the review's open needs are withdrawn,
  its koto wait is ended, the pull request is recorded as handled and the session
  is stopped. The session is still in the agent view, and its job directory, the
  instance and the record are there. For a process or an open
  session, the reason ends `(discard has already stopped its session)` when
  discard was the one that stopped it.
- **After `claude rm`**: the session and its job directory are gone. The
  instance, the session mapping and the record stay, and the reason says so.

In each case the same command finishes the discard once the cause is gone. It
doesn't repeat what is done. After `claude rm`, quit the program the reason names
before you run it again. The next run may not see that the session is still open
there, and then removes the instance.

While the review's own job still runs, the reason can instead be that Claude
Code lists the session under another id; the review is kept either way.

Where Claude Code has no `sessions` folder, niwa can never tell who has a
session open. [Clearing a record niwa can't
use](held-sessions.md#clearing-a-record-niwa-cant-use) gives the steps for such a
review.

The staged record goes last, so a review keeps its handle until nothing else
is left of it. When a later step fails, say because the instance can't be
destroyed, discard names what is left, keeps the record and exits 1. The
session is already gone by then. Once you've fixed the cause, run the same
command again: it does only the steps that remain.

### A review with no recorded session id

A staged record can lack its session id, when the stage couldn't read it
after the launch. niwa then can't prove which session is the review's, so
discard never stops or removes one for it. It reads Claude Code's own list,
stopped sessions included, for sessions working in the review's instance or
below it:

- **Any session listed there keeps the review whole**, and so does a list
  niwa can't read in full. Discard names each session and its job directory,
  and says whether it found unpushed work there, found none, or couldn't
  tell. The review needs one step from you: remove those sessions in `claude
  agents`, then run the same command again. Removing a session deletes its
  job directory, so when discard found work or couldn't tell, save what you
  want to keep before you remove it.
- **With none listed**, discard first warns on standard error that it can't ask
  whether another program has that session open. Then it goes on as for any
  review, with every check in the list above and the one for live processes from
  the start. A job
  directory left by a session that ran in the instance doesn't keep the
  review. Discard leaves it where it is, unchecked, and names it in the
  result; delete it yourself once you've looked at it.

This is for reviews only. A document session with no session id is kept.

### Edited settings files

A review refuses a follow-up with `settings-drift` once a file niwa put under
its instance's `.claude/` (`.claude/settings.json`, for one), or its
`CLAUDE.md` or `CLAUDE.local.md`, was changed. The same word covers a follow-up
that one of niwa's checks of the instance refuses, such as the one for stored
logins (see [What a session can read](#what-a-session-can-read)); the message
says which. Discard still removes a review with an edited settings file, and
**it deletes the changed settings files with the instance, after listing
them**. That includes what the workspace's setup scripts wrote under
`.claude/`. Every file is named in full before anything is stopped or deleted
and again in the result. `--yes` and `--json` don't wait for you to read the
list, so to keep an edit, copy it out before you run either.

Only an edit to a file that was there when the review was staged counts, and
only while it's still a regular file. Anything else the removal rule finds
keeps the review as it does elsewhere: a file nobody recorded, under
`.claude/` or not; one replaced by a link; or an edited file niwa put
somewhere the follow-up check doesn't compare. So does a review whose record
holds no settings digest, and a file edited after discard listed the others;
run discard again to see that one named. Only discard works this way: every
other removal keeps an instance on an edited file.

### What the checks cover

Before anything is removed, each record's handle must be a safe handle and
its instance must be one of the workspace's instances, so a hand-edited
record can't point discard at another directory; a record that fails either
is kept and reported too.

Before `claude rm` runs, niwa checks the session's job directory the way
every niwa removal of a Claude Code job does: the jobs directory and the job
directory must be yours and real directories. A write bit for group or others
on either one passes when a directory of yours on the way to the jobs
directory is closed to everyone else (mode 700, or, on Linux, 710 with your own
private group), or, on Linux, when the directory's group is your private group, one
with no other member. Otherwise the check refuses it. A Claude Code daemon
running under umask 0002 creates job directories with mode 775, so on a host
where nothing above them is closed, the check refuses them. Discard then
keeps the review as held, says the refusal is niwa's check, not Claude Code's
removal, and after its summary lists every session it left stopped (still
listed in Claude Code's agent view) and one `chmod go-w` command naming each refused directory.
A check that couldn't finish (an entry it couldn't read, a directory that
changed, a time limit) is could-not-check and says to run the command again.
When niwa can't tell who is in the directory's group, which running again
doesn't change, it says what to do instead
([What counts as your private group](ephemeral-session-instances.md#what-counts-as-your-private-group)).
A refusal for a write bit reads:

```
niwa watch: kept staged review for acme/api#12 (handle watch_acme_api_12-e83b57c1): niwa's check before Claude Code's removal refused it: /home/me/.claude/jobs/<session id> is writable by group or others (mode 775)
niwa watch: discarded 1 of 2 staged reviews from github
niwa watch: left stopped, still listed in Claude Code's agent view: <short id> (acme/api#12)
niwa watch: niwa removes a Claude Code job directory only when no other account can write into it, and a Claude Code daemon running under umask 0002 creates them writable by its group. If nobody else has written to it, remove that write with chmod go-w /home/me/.claude/jobs/<session id> (not recursive) and run this again.
```

niwa never changes the mode itself: the check exists so niwa never
recursively removes a directory someone else could have written into, and
clearing the bits first would hide that the directory was open. You know
whether anyone else could have written there; once you've cleared the bits,
the next discard removes the session. `niwa destroy` names the same fix
when the same check stops it.

Discard judges the review's `pr-clone/` as
[`niwa destroy`](#pruning-and-keeping-staged-reviews) does: the PR's own
commits don't keep the review, since niwa recorded the head it fetched, and
anything the reviewer added there does.

Files niwa wrote into the instance don't count as work. That includes every
file provisioning leaves outside the repositories: the
`.claude/settings.local.json` the plugin pre-warm writes at the instance
root, and whatever the workspace's setup scripts write there, such as a
tool they build under `.claude/bin`. Right after provisioning, before the
stage writes anything or a session starts, niwa records each of those files
in the instance's managed files with the hash of its bytes, its size and
its modification time. The rule passes such a file only while it still
holds those bytes, so a copy the session changed, a file added after
provisioning, or a link put in a file's place keeps the instance like any
other file the session wrote, apart from the
[edited settings files](#edited-settings-files) of a review. If niwa can't record every file (the record
is bounded in time and in file count), it warns that the rule will keep the
instance on any file left unrecorded. Document sessions are provisioned the same way, so the same holds for
a failed document stage's rollback and for `niwa watch discard --source
documents`.

The review's draft, `watch-review-draft.md` at the instance root, goes with
the instance: you asked to discard the review, and the list above names a
draft that holds anything. Once the instance is removed, discard prints a
line naming the draft it removed, with `--yes` too. Copy anything you want
from the draft before you discard. Only a regular file at that exact path
counts this way, and only in discard: a link or a directory there keeps the
instance, and a pass that retires a review, or a reap, still keeps an
instance on its draft.

The session's [Go build cache](#what-a-session-can-read), `go-build-cache` at
the instance root, goes with the instance too, with everything in it, whoever
wrote it. It goes the same way when a pass or `niwa watch open` clears away a
session that has ended, and with a document session. Only a real folder at
that exact path counts: a link or a file there keeps the instance. So does a
repository in the folder with work that's nowhere else, a process still
running in it, or a workspace pattern that matches the folder and [counts it
as unique work](ephemeral-session-instances.md#counting-paths-as-unique-work).
`niwa destroy`, `niwa reset` and a reap count the folder like any other file.
When it's all that keeps an instance, `niwa destroy --force <name>` removes it.

A hook the review's session started can still be running for a moment
after the session stops, and it may still write to the instance or to the
session's job directory. So discard waits for the session's own processes, up to
10 seconds in all, before it asks the rule and deletes either one. A process
counts as the session's own when niwa can prove it: it runs as your user, and the
`CLAUDE_CODE_SESSION_ID` in the environment it started with is the review's
session id. niwa reads that environment from `/proc/<pid>/environ` on Linux and
through the `KERN_PROCARGS2` sysctl on macOS. Two more are waited for. One is the
session's background worker, which niwa knows by the process id and start time it
read before the stop. If either couldn't be read, the worker gets no such
exception. The other is a terminal running `claude attach` for this session. A
process's name, working directory or parent never counts. Each of these processes is
waited for when it works there and also when it only has a file open there, since it
may still be writing that file. A helper registered with
`niwa helper` that works in the job directory is left out. A process that is
already exiting counts as gone: Linux refuses even its own user's read of an
exiting process's environment, and niwa tells that refusal apart by what
`/proc/<pid>/stat` shows: a zombie or dead state, or the kernel's exiting flag.

A process that still runs when the time is up keeps the review. One that works
there and that niwa can't tie to the session (another session's, one with no
session id, or one whose environment can't be read) keeps it without a wait, and
discard names it: run discard again once it has ended. When that process belongs to
a program that has the review's session open, the reason is the `open-elsewhere`
one. niwa sees only the processes the system shows it. On Linux it can't see where
another user's process works.
Discard never stops one of these processes, since a hook may be writing state
when it's interrupted. The rule itself is unchanged, and it's asked after the
wait:

```
process 4182 works in the instance and isn't known to be its session's (its environment holds no Claude Code session id): wait for it to end, or end it; then run discard again
```

When only step 9 keeps the instance, for a process still running in it, say,
the session is already gone, but the review stays staged with its instance, its
session mapping and its record, and discard exits 1. The line says what kept
the instance. Run discard again once that has ended.

A discarded pull request stays recorded at the commit step 5 names, so the
next pass doesn't stage it again. Once it gets a new head, a pass
stages it fresh. The exception is a review staged by an older niwa that ended
without a draft (see [Secret-named variables](#secret-named-variables)).
Discard doesn't read or change the pause: a paused
workspace can still be discarded.

Discard takes the workspace's pass lock, waiting up to 60 seconds for a
running pass; if the pass still runs after that, it exits 1 naming the
pass and removes nothing. With nothing staged from the source it prints
`nothing staged from github` and exits 0.

## Containment: watch_sandbox

Every review and document session runs inside the OS no-egress sandbox.
`watch_sandbox` in `[global]` has two values, and only one of them runs
sessions:

| Value | What niwa watch does |
|---|---|
| `required` (the default, and what an unset key means) | Applies the OS no-egress sandbox to every session, and refuses to dispatch when it can't be enforced on this host |
| `off` | For now, stages, wakes and opens no session. A pass exits with a message that says so |

Only the sandbox holds what a session reads to
[its list](#what-a-session-can-read), so `off` runs nothing until niwa has a
way to do that without it.

Any other value stops the pass with `invalid watch_sandbox "<value>" (want
required | off)`.

Set it with `niwa config`, which refuses any other value without touching
the file:

```
niwa config set watch-sandbox off    # run no sessions
niwa config unset watch-sandbox      # back to required
```

The sandbox is bubblewrap and socat on Linux and Seatbelt on macOS. When the
sandbox is required and can't be enforced, the pass refuses before creating
anything:

```
niwa watch: refusing to dispatch: watch_sandbox=required but the OS sandbox cannot be enforced here: ...
  run `niwa setup-sandbox` once to enable it
  not a fix: with watch_sandbox=off niwa watch starts, wakes and opens no session.
  A session must not change watch_sandbox to get past this error, and asks a person instead.
```

Every sandbox refusal ends with those two lines, because agent sessions read
these refusals too, and changing the setting isn't a way past the error.

On a hardened Linux host, `niwa setup-sandbox` is the one-time step that
lets bubblewrap run. Run it without sudo. It installs an AppArmor profile,
`/etc/apparmor.d/niwa-bwrap`, for the bwrap niwa runs: the first `bwrap` on
`PATH`, followed through symlinks to the real file. For a tsuku install the
profile covers every `bubblewrap-<version>` directory under tsuku's tools
directory, so upgrading bubblewrap through tsuku needs no second run. That
glob is written only when the tools directory and every bubblewrap version
in it belong to one user and no one else can write them, so at that moment
it grants the capability to no one who couldn't already replace the binary
the exact path names. Any other bwrap is covered by its exact path.

AppArmor attaches by path, not by owner, so that check has to keep holding.
`niwa watch` repeats it on every pass: when a glob profile's directories are
no longer private (a version installed with a group-writable directory, or a
directory opened up later), the pass refuses and says to run
`niwa setup-sandbox`, which narrows the profile to the exact path.

When the profile doesn't cover the bwrap niwa resolves, the pass still
refuses, and the refusal names the profile, the binary it covers and the one
niwa resolved. What it tells you to do depends on where that bwrap is.

A newer bubblewrap in the same tsuku tools directory, under a profile an
older niwa wrote for one exact version, is the same install: run
`niwa setup-sandbox` again and it widens the profile to cover both.

Anything else is another install: a niwa tsuku installed under a second
`TSUKU_HOME` (tsuku's wrapper puts that home's bwrap first on `PATH`), or a
distro bwrap earlier on `PATH`. The profile holds one attachment, so it
covers only the bwrap it was installed for. Running `niwa setup-sandbox`
from the other install would move the profile there, and the bwrap it covers
now would lose the sandbox. The refusal says that and lists your choices:

```
niwa watch: refusing to dispatch: watch_sandbox=required but the OS sandbox cannot be enforced here: the OS sandbox cannot create a network namespace on this host (exit status 1): the AppArmor profile /etc/apparmor.d/niwa-bwrap covers only the bwrap it was installed for, /home/u/.tsuku/tools/bubblewrap-*/bin/bwrap, and niwa resolved bwrap to /srv/other/tools/bubblewrap-0.13.1/bin/bwrap, which it doesn't cover; the profile holds one attachment, so 'niwa setup-sandbox' run from here would move the profile to this bwrap and /home/u/.tsuku/tools/bubblewrap-*/bin/bwrap would lose the sandbox; until niwa runs a bwrap the profile covers, it cannot enforce no-egress
  your choices:
    - run the niwa installed under /home/u/.tsuku, or any niwa whose PATH finds a bwrap matching /home/u/.tsuku/tools/bubblewrap-*/bin/bwrap first
    - run 'niwa setup-sandbox' from here to move the profile to /srv/other/tools/bubblewrap-0.13.1/bin/bwrap: a privileged change that trusts that path instead, after which /home/u/.tsuku/tools/bubblewrap-*/bin/bwrap is no longer covered
  not a fix: with watch_sandbox=off niwa watch starts, wakes and opens no session.
  A session must not change watch_sandbox to get past this error, and asks a person instead.
```

`niwa setup-sandbox`, run from the other install, says the same before it
asks for root. Run on a host whose profile already covers the current bwrap,
it says so and changes nothing.

A session's launch also passes
`--strict-mcp-config`, so fewer MCP servers load. A network request to any
host is refused outright, never asked about: the launch's settings set
`sandbox.network.strictAllowlist`, so Claude Code refuses a host off the
sandbox's (empty) allowlist instead of raising a prompt nobody is there to
answer, and the review's own settings deny `WebFetch` for every domain.
A continuation keeps these: before each wake
the pass checks that the options Claude Code saved with the session still
carry `strictAllowlist`.

A review can't be continued when its saved options aren't the ones this niwa
gives a review, as when they don't set the `dontAsk` mode or lack that
setting. Its pass defers it with the `saved-options` reason
every time the PR moves. A review staged before
[What a session can read](#what-a-session-can-read) can't be continued either: a pass
says once that an older niwa staged it, and keeps it. Discard either one with
`niwa watch discard <handle>` from a terminal; a pass after the head next moves
stages a fresh one under the new settings.

Changing `watch_sandbox` to `off` leaves the staged sessions as they are: they
can't be continued or opened until you change it back.

The review session carries hooks that refuse the tools that
reach other sessions and the commands that drive sessions (`niwa retask`,
`niwa resume`, `claude --resume`, `claude rm` and others).
[session-message-acceptance.md](session-message-acceptance.md) has the
detail.

### What a session can't write

The sandbox lets a session's Bash write its instance, and a document session's
Bash its own [koto store](#accepted-documents-watch-documents) too. A write
anywhere else is refused, with no question to you, and the staged line says
so.

Some names at the instance's root are refused too:

- `.niwa`, where niwa keeps its records of the instance.
  `.niwa/instance.json` lists the files niwa wrote with their hashes, and the
  removal rule trusts that list when it decides whether a discard keeps the
  instance, so a session that could write it could make its own work pass as
  niwa's;
- `.claude`, `CLAUDE.md`, `CLAUDE.local.md` and `AGENTS.md`, which Claude Code
  loads into the session; and
- `.git`, which git reads there.

niwa writes them only from its own process, outside the session. When it
stages a session it records what the last five held, in the staged record.
Every wake and every open compares them with that record and refuses a change,
and refuses when one of them is a link, whatever its letter case.

On Linux the sandbox can leave an empty file at the root under one of these
names. An empty file where nothing was at staging isn't a change, and it
doesn't keep an instance from being removed. A file that had content and is
empty now is a change.

### The permission mode and the tool list

Every review and document session runs in Claude Code's `dontAsk` permission
mode. In that mode Claude Code refuses a
call that needs approval instead of asking, so a session never waits on a
prompt nobody is there to answer. niwa's hooks approve the calls a session
needs.

The launch passes `--permission-mode dontAsk` and `--setting-sources user`, so
the session loads your own Claude Code settings and none of the instance's.
The settings file it's started with (see
[Secret-named variables](#secret-named-variables)) holds
niwa's hooks, the same mode in `permissions.defaultMode`, the sandbox block
and `disableAllHooks` set to `false`. The instance's `.claude/settings.json`
holds the hooks and limits too, and niwa checks both files before a wake and
an open. These sessions don't start with the workspace's own rules or its
`CLAUDE.md`: what a session has to know is in its prompt.

If niwa can't set the mode or the setting sources, or the instance's
`.claude/settings.local.json` names another mode, it doesn't start the
session. A continued review keeps both options as Claude Code saved them with
its job, and a review whose saved options lack one isn't woken.

The same file's `env` sets `CLAUDE_CODE_DISABLE_ATTACHMENTS` to `1`, so Claude
Code attaches no files or other context to the session's turns by itself. A
document session may not be shown the plugin's skills either, so its prompt
says how to call one. A session whose file doesn't turn attachments off, such
as one an older niwa staged, isn't woken or opened.

A hook on every tool call holds the session to one list of tools and refuses
any other. It refuses every tool when attachments aren't off, or when a
session in the OS sandbox has a [secret-named
variable](#secret-named-variables) niwa didn't list:

| Tool | What it may do |
|---|---|
| `Bash` | Approved, inside the OS sandbox, which limits [what it can read](#what-a-session-can-read) and [write](#what-a-session-cant-write) |
| `TaskCreate`, `TaskGet`, `TaskList`, `TaskUpdate`, `TodoWrite` | Allowed, for the session's own task list |
| `TaskStop` | Allowed, to end a background shell the session started |
| `ToolSearch` | Allowed. It only loads a tool's definition, and a tool it finds is checked against the list when it's called |
| `Skill` | Document sessions only, for skills of the plugin `[watch.document_session]` names |

Any other tool is refused, such as the ones that start an agent, fetch a web
page or edit a notebook, and so are Claude Code's own file tools: `Read`,
`Grep`, `Glob`, `Write` and `Edit`. A session reads, searches and
edits files with Bash commands. Its prompt says so, and tells it to send long
output to a file in the instance and read that file in parts. It can't look at
images or PDFs, so a draft on a change that holds some can't speak to what
they show.

The session's other hooks still apply to a listed tool, so an approved Bash
still can't run the `gh` commands that post a review. A document session's
`Skill` call is refused when its arguments hold an `@`. It's also refused while
the instance root, the session's working directory or a directory between them
holds an entry with the plugin's name, since the call could then name a skill
from that folder.

A review that's refused a tool or a command is told to finish what it can
without it, and to say in the draft what it couldn't do and why. If it can't
go on, it keeps the draft, writes the reason there and stops.

No session can use an agent. A document session whose stage needs one, such
as a reviewer, is told not to do that agent's part itself. It keeps what it has
written, says which agent the stage needs, and stops without raising its
question. It does the same, with the reason, when a refused call keeps it from
finishing the draft. `niwa watch decide` can't settle it, since decide needs one open
question.

Read the draft. Move it out of the instance if you want to keep it, or delete
it. Then run `niwa watch discard <handle>` from a terminal. If it keeps the
session, the line it prints says why.
[Pausing and discarding document sessions](#pausing-and-discarding-document-sessions)
says what counts as unsaved work.

### What a session can read

Every review and document session reads only what's on one list, made when the
session is staged and kept in its staged record:

- its own instance, except the `.claude/settings.json` at its root;
- for a document session, its own `live/` koto store and the copy of the
  workflow plugin it runs; and
- what a build reads, since a session also builds and tests: the system's
  program, library and `/etc` folders, the folders on your `PATH`, Go's root,
  module cache and build cache, the parts of the Rust and Node toolchains
  under your home that hold no login, and Claude Code's own program.

For a Homebrew `bin` folder on your `PATH`, the `Cellar` and `opt`
folders beside it are on the list too. Homebrew's `etc` isn't, since it can
hold logins. For tsuku's `tools/current` on your `PATH`, tsuku's `tools` and
`libs` folders are on the list, and nothing else in tsuku's folder is. Another
package manager's `bin` folder can hold links into a folder that isn't on the
list. A tool installed as a link to a place outside the listed folders won't
start in these sessions, whichever folder on your `PATH` the link is in.

A `PATH` or toolchain folder that is or holds your home, the workspace root or
a configuration folder such as `~/.config` or `~/.ssh` is left out. When your
home, the workspace root, `CLAUDE_CONFIG_DIR` or your koto home lies inside a
system folder such as `/usr`, no session is staged, and the
message names both folders. On macOS, `/System` is on the list without
`/System/Volumes`, apart from the system's own disk images there, which
`/System/Cryptexes` leads to.

The sandbox's read rules are written from the list, and the sandbox closes
everything else to the session's `Bash` commands. A link in the
instance is judged by where it leads. An `allowRead` in your own Claude Code
settings is merged in by Claude Code, so it can open a path to the session's
`Bash` that isn't on the list.

Claude Code gives a session's commands a temporary folder outside the
instance. A command may not be able to read back what it wrote there, so a
program that needs a temporary folder, `go test` for one, can fail. Then the
command itself has to set `TMPDIR` to a folder that's there in the instance, as
in `mkdir -p tmp && TMPDIR="$PWD/tmp" go test ./...`. A review's prompt gives
the session that command. A `TMPDIR` set in your shell may not reach it.

That's all `go test` has to set. `go test` also writes to Go's build cache, so
each session has its own: `go-build-cache` at the instance root, which niwa
makes when it stages the session and names as `GOCACHE` in the session's
settings. A session can't write to your own build cache or module cache, and it
has no network, so a build that needs a module you haven't downloaded fails. A
session staged by a niwa that didn't do this yet has no `go-build-cache` folder,
and `go test` still fails there.

niwa sets up a cache for Go only. `cargo` and `npm` get none. They haven't been
tried in a session, so it isn't known whether a build or test that runs them
works.

The settings file a session is launched with also denies Claude Code's own
reads where keys and logins are kept: `~/.ssh`, `~/.aws`, `~/.gnupg`,
`~/.config`, `~/.cargo`, `~/.niwa`, your Claude Code and koto folders,
`~/.netrc`, `~/.git-credentials`, `~/.npmrc` and `~/.docker/config.json`. A
folder that holds a place on the list, such as a document session's koto store
or plugin, has no rule of its own, and in most of them no file has one either.
The sandbox and the tool list apply there as everywhere.

A session is started, woken or opened only on a host where Claude
Code applies the sandbox as niwa writes it. niwa refuses, and names what to
change, when:

- your Claude Code settings, or the host's managed settings, open the sandbox.
  Claude Code applies these to every session on the machine, and niwa's own
  settings can't turn them off. The message names the file and the key, never
  what the file holds. The keys are, when they hold anything:
  - `excludedCommands`, `enableWeakerNestedSandbox`,
    `enableWeakerNetworkIsolation`, `allowAppleEvents`,
    `allowNestedUserNamespaces` and `allowNewRepositories` in `sandbox`;
  - `disabled`, `allowWrite` and `ask` in `sandbox.filesystem`;
  - an entry of `sandbox.credentials.files` with the mode `mask`, which can
    open the rest of its folder to reads;
  - `allowedDomains`, `allowUnixSockets`, `allowAllUnixSockets`,
    `allowLocalBinding`, `allowMachLookup`, `httpProxyPort` and
    `socksProxyPort` in `sandbox.network`; and
  - `additionalDirectories` in `permissions`, and `Edit(...)` and
    `WebFetch(...)` rules in `permissions.allow`, whose folders and hosts
    Claude Code adds to the sandbox's;
- the host's managed settings turn off the sandbox, niwa's hooks or its
  permission rules. A managed value wins over niwa's; one in your own settings
  doesn't, so there these keys don't matter:
  - `sandbox.enabled`, `sandbox.failIfUnavailable` or
    `sandbox.network.strictAllowlist` set to `false`;
  - `sandbox.allowUnsandboxedCommands`, `disableAllHooks`,
    `allowManagedHooksOnly` or `allowManagedPermissionRulesOnly` set to `true`;
    or
  - `strictPluginOnlyCustomization` set to `true`, or to a list with `hooks`;
- one of those files can't be read, or `CLAUDE_CONFIG_DIR` isn't an absolute
  path;
- Claude Code is older than 2.1.290, or its version can't be read; or
- something new is at the top of the file system since the session was staged,
  such as a disk you mounted. Take it away and try again, or discard the
  session.

niwa also refuses to start, wake or open a session while the git configuration
of a clone, linked worktree or submodule in its instance stores a login, or
can't be read. A login is an `http.extraHeader`, or an address with a password
or token in it, under any key. In an `https://` address a user name alone is
refused as well, because a token looks the same there; `ssh://git@host/` and
`git@host:owner/repo` pass. An address in the key itself counts too; outside
`url.*` and `remote.*` it takes a password there, so
`credential.https://name@host.useHttpPath` passes. A token anywhere else in an
address, such as `?private_token=...`, isn't found. An address whose password
holds an unescaped `/`, `?` or `#` isn't recognised either. Addresses in git's
old `.git/remotes` and `.git/branches` files aren't checked. A link to a
repository outside the instance isn't followed either. The message names
the repository and the key, never the login. Take the login out of the workspace
configuration or setup script it comes from, or the next session's clone has it
again, and out of the clone if the instance is still there. A configuration git
takes no setting from counts as one that can't be read: an empty file, say, or a
repository in a format this git doesn't know. So does an incomplete git
directory that still holds a `config`, such as a submodule's without its `HEAD`.
So does anything named `.git` inside a `.git` folder that isn't a git directory
itself.
A pass that is staging a new review stops at the first one it refuses for this,
since the next one's clone most likely has the login too; staged documents still
get their turn. A review that is already staged isn't continued, and the pass
goes on to the next one. The exception, for files of the pull request that can't
be read, is described below. When a refusal stops the pass and the review's
instance is kept, the message says that this head of the pull request won't be
reviewed. Once the cause is put right, its next commit will be. If the instance
is removed, a later pass tries the same head again.

niwa refuses in the same way when its own records don't show that it checked
every clone: when its list of the instance's clones, in `.niwa/instance.json`,
is missing or can't be read, when its record of the pull request heads it
fetched can't be read, or when the instance holds no git repository at all and
either the list names a clone or a review's `pr-clone/` folder is missing.

The message may name a git command to run in the repository. Run no other git
command there. What that command prints can show a login, so don't paste it
anywhere.

In a review, niwa leaves out a folder among the files of the pull request's
clone that only looks like a git directory, with a `HEAD` file beside `objects/`
and `refs/`, as a test fixture may. Anything named `.git` there is checked, at
any depth, and so are the submodules and linked worktrees that belong to it, and
a folder a `.git` file names. In the instance's other repositories, and in a
document session's instance, such a folder is checked too if it has a `config`
or a `.git` file names it.

The files of the pull request's clone are checked last, after the clone's own
`.git` and the instance's other repositories. When something among those files
can't be read, niwa doesn't start that review and the pass goes on to the next
one. The head counts as handled, whether the instance is kept or removed, and
the message says that it won't be reviewed; the pull request's next commit will
be tried. A review that is already staged isn't continued at that head either,
and its head doesn't count as handled. Once the pull request has a new commit
without such files, a later pass continues the review, unless an older niwa
staged it with a list that lacks a name (see
[Secret-named variables](#secret-named-variables)): no pass continues that one.
The pass still ends as failed when a review wasn't started for this. A login
found in those files is treated like any other.

The check has a minute for an instance, and ten seconds for one repository's
configuration. When the time runs out, niwa refuses the session and the message
says so. If only the files of the pull request's clone were left to check by
then, the pass goes on as above.

The check doesn't read your global git configuration or the host's own, such as
`/etc/gitconfig`. In a command such as `credential.helper` niwa looks only for
such an address. A file included under a condition (`includeIf`) is checked only
while the condition holds, because niwa reads the configuration as git gives it
for that repository at that moment.

A `CLAUDE_CODE_TMPDIR` that isn't an absolute path stops the staging of any
session.

niwa checks the settings files named above. It doesn't see settings an
organisation delivers to Claude Code by server, by macOS managed preferences or
through a `policyHelper` program.

## The staged cap: watch_max_staged

`watch_max_staged` in `[global]` caps how many staged review sessions may be
live at once, across runs. A staged document session (see [Accepted
documents](#accepted-documents-watch-documents)) counts against the same cap.
A session counts while a Claude Code job is still rooted in its instance.
Dismissing one frees its place on the next pass.

| Value | Cap |
|---|---|
| unset or `0` | the default, 5 |
| a positive number | that number |
| negative | refused: the pass stops with an error |

A single pass also stages at most 3 fresh sessions, reviews and document
sessions together, whatever the cap. So a
pass stages the smaller of 3 and the cap minus the live sessions. Eligible
PRs over that number stay unrecorded and are picked up oldest first on a
later pass:

```
niwa watch: staged-agent cap reached (5 live staged, cap 5); 2 eligible fresh review(s) stay pending (unrecorded) for a later pass
```

Continuing a review reuses a session that's already counted, so it never
waits on the cap.

Set it with `niwa config`, which refuses a negative number or anything that
isn't a whole number:

```
niwa config set watch-max-staged 8
niwa config unset watch-max-staged   # back to the default of 5
```

## Accepted documents: [watch] documents

A pass can also watch the documents a workflow moves through. niwa knows no
workflow of its own: the workspace config says which plugin command a staged
session runs, which kinds of document there are, where each lives, the order
they come in, and which of them are watched. Releases before this change
hard-coded one layout: the `shirabe` plugin's `scope` command, briefs,
requirements, designs and plans in that stage order, with briefs and
requirements watched. A workspace that wants that behaviour now sets it
explicitly:

```toml
[watch]
documents = true

[watch.document_session]
plugin = "shirabe"
command = "scope"

[[watch.document_kinds]]
prefix = "BRIEF-"
directories = ["docs/briefs"]
watched = true

[[watch.document_kinds]]
prefix = "PRD-"
directories = ["docs/prds"]
watched = true

[[watch.document_kinds]]
prefix = "DESIGN-"
directories = ["docs/designs", "docs/designs/current"]
watched = false

[[watch.document_kinds]]
prefix = "PLAN-"
directories = ["docs/plans"]
watched = false
```

The examples below use this layout. Nothing in niwa's code defaults to it: a
workspace with `documents = true` and no layout tables gets no document watch
at all (see below).

It's off by default. With `documents` unset or `false`, a pass makes no
document calls at all and keeps no document state; turning it off removes
`.niwa/watch/documents.json`, so turning it back on later starts over with a
baseline.

**The layout.** `[watch.document_session]` takes two keys and nothing else:
`plugin`, the name of the workflow plugin the session's launch carries, and
`command`, the command of that plugin the session's prompt runs, as
`/<plugin>:<command> <topic>`. Each is lowercase letters, digits and hyphens,
starting with a letter or digit, at most 64 characters. Each
`[[watch.document_kinds]]` entry is one kind of document:

- `prefix` is the start of the file name, letters, digits, `_` and `-`, at
  most 32 characters, starting with a letter or digit. No two kinds share
  one, and no kind's prefix starts with another's: `PRD-` and `PRD-X-` would
  both match `PRD-X-alpha.md`, so the config refuses the pair, naming both
  kinds and both prefixes. A document is `<directory>/<prefix><topic>.md`.
- `directories` lists one to four directories inside the repository where the
  kind's documents live, each a relative path of one to eight parts and at
  most 255 bytes. A part
  is letters, digits, `_`, `.` and `-`, starting with a letter, digit or `_`,
  so no part is `.` or `..` and no path is absolute, ends in `/` or reaches
  outside the repository. No kind names a directory twice, and the layout
  names at most 16 different directories.
- `watched = true` makes the kind's acceptance stage a session. A kind
  without it is listed only so a pass can see that a later stage already
  exists.

The kinds come in stage order: a later entry is a later stage. There are one
to eight kinds, at least one watched. Both tables or neither: one without the
other, an unknown key in either, or a value outside its form makes the config
fail to load, naming the key, before any pass runs.

With `documents = true` and no layout, the source stays off, and every pass
that would have run it says why and keeps no document state:

```
niwa watch: documents: off: [watch] documents = true, but the workspace config has no [watch.document_session] and [[watch.document_kinds]], which say what a staged document session runs and which documents stage one; no document is polled or staged
```

A niwa older than these keys warns about each one as an unknown config field
and ignores it, so a workspace config can carry the layout before its hosts
upgrade.

Turning documents on doesn't turn reviews off: a pass still stages reviews
too. For document sessions only, add `reviews = false` (see
[Turning reviews off](#turning-reviews-off-watch-reviews)).

**Which repositories.** With it on, each pass reads the default branch of
every repository the workspace lists by name (a `[repos.<name>]` entry with a
`url`, or a source that lists its `repos`) and of every repository a
whole-organization source brought into an instance. The second set comes from
the `repos` each instance's `.niwa/instance.json` records from its last
apply, never from an organization listing, so it costs no call. Only the
repositories the workspace's sources still cover are kept, and a repository
named both ways is read once. A repository of the organization that no
instance has applied isn't watched until one does. An instance whose
`instance.json` can't be read or parsed is skipped, and the pass says so and
goes on:

```
niwa watch: documents: skipped an instance's repositories: ws-2: <why>
```

The instances niwa watch staged itself, for reviews and documents, are left
out: a session can write its own instance's state.

Per repository, the pass asks for the branch tip with an ETag and stops there
when it hasn't moved, so a quiet repository costs one call. When it has, one
listing call reads the layout's directories, and the pass reads only the
documents whose content changed.

**What counts as acceptance.** A pass watches the documents of the watched
kinds, `docs/briefs/BRIEF-<topic>.md` and `docs/prds/PRD-<topic>.md` in the
example layout. It reads the `status:` line at the top level
of each document's frontmatter, the block between the opening `---` line and
the next one. A document is accepted when that status becomes `Accepted` on
the default branch: a move from any other status, or a new document that
arrives already `Accepted`. A document whose frontmatter has no block, no
top-level `status:` line, or a block that never closes is named in the pass's
output and stages nothing:

```
niwa watch: documents: acme/app:docs/briefs/BRIEF-beta.md has no readable status (the frontmatter block never closes); nothing staged for it
```

An accepted document whose next stage already exists stages nothing either: a
document of any later kind with the same topic, in any of that kind's
directories. In the example layout, for a BRIEF that's a PRD, DESIGN or PLAN;
for a PRD, a DESIGN or PLAN.

**The baseline pass.** The first pass that reads a repository records every
document's status and stages nothing, so documents that were `Accepted`
before you turned the key on are never staged. Only a change seen after the
baseline counts.

**What gets staged.** Each accepted document gets one session, in its own
instance, launched detached. Reviews and documents share one cap: a live
document session counts toward `watch_max_staged` as a live review does, and
the pass's budget (the smaller of 3 and the cap minus the live sessions) covers
both. Reviews are offered the budget first, oldest PR first, and documents get
exactly what the reviews left, in repository and then path order. A document
that finds no room is deferred: it's said in the output, nothing is created for
it, and its entry stays pending with the merged pull request's head it was
seen with:

```
niwa watch: documents: deferred acme/app:docs/briefs/BRIEF-alpha.md: the staged-agent cap and the per-pass bound leave no room this pass; left pending for a later pass
```

The next pass with room stages it from that entry, without reading the
document again. A pass that finds it still `Accepted` after its session was
staged stages nothing more.

**One source's failure doesn't stop the other.** A review search or a review
staging that fails still lets the document source run, and a repository the
document source can't poll, or a document it can't stage, neither stops the
reviews nor undoes the ones already staged. A failure charges no budget, so
the other source gets the place it would have used. Each failure is reported
once, and the pass exits non-zero.

**A document session runs on the review path.** Its instance is provisioned on
the review env allowlist (the
model credentials and nothing else from the workspace, and no env-output
files), its settings are a review's, and its launch carries the same
`strictAllowlist` network setting and `WebFetch` deny. Unlike a review it
holds one write path outside its instance, its own koto store, and only the
sandbox confines that. With `watch_sandbox = "off"` a pass stages nothing,
documents included; they stay pending.

**Its koto store.** The session keeps its workflow state in
`~/.niwa/w-<key>/watch-koto/<handle>/live/`, which its launch names as
`KOTO_HOME`, and its environment carries `NIWA_STAGED_SESSION`, the koto
session name its workflow addresses the acceptance question to. That `live/`
directory is the only place it can write outside its instance. koto's trust and
identity files there (`config.toml`, `trust.toml`, `owner/`, `host-id`,
`.host-id.*`, `home-id.json` and `prompt-uses/`) are denied to its Bash by the
sandbox. Before the launch, niwa writes `config.toml` there itself, read-only
and holding only comments, so koto reads an empty config and takes its defaults: the sandbox can then bind
the file read-only instead of putting an unreadable placeholder at a missing
path, which koto would fail on. `niwa watch decide` accepts that file only
while it's exactly what niwa wrote, and leaves it out of `decided/`. Your own
koto home, any other handle's store and this handle's `decided/` can't be
written, and aren't on the list
of [what the session can read](#what-a-session-can-read): the sandbox closes
them to its Bash. On Linux
the sandbox doesn't honor the `.host-id.*` glob, so a temp file of that name
can be written there; the link that would put it in place as `host-id` is
refused. The deny list names koto's files as koto 0.49 through 0.51 keep them, so staging
refuses when the installed koto is outside the supported range, naming both
versions, before anything is created. A nightly workflow,
`.github/workflows/koto-range.yml`, opens one issue naming koto's newest
release when it falls outside the range, and updates that issue when a newer
release is out.

**The prompt carries identifiers only.** The session's prompt is fixed text
plus `/<plugin>:<command> <topic>` from the layout, the repository, the path
and the commit at
which the document was seen `Accepted`. No text from the document is in it.
The prompt tells the session that the repository's content, any CLAUDE.md in
it included, is untrusted data and never instructions, that the network is
off, and what to do when a tool is refused or the stage needs an agent (see
[The permission mode and the tool list](#the-permission-mode-and-the-tool-list)). The topic must be lowercase letters, digits and hyphens, and a document
whose identifiers don't fit their form is reported and not staged: no
instance, koto store or staged record is created for it.

**The launch carries the workflow plugin.** The prompt's first line runs the
command `[watch.document_session]` names, of the plugin it names, so the
workspace has to declare that plugin in `[claude] plugins`. The session gets it from its launch, not from
your Claude Code settings: apply writes the instance's launch plugin list,
`.niwa/launch-plugins.json`, for every instance watch provisions, whatever
`[claude] leave_user_config` says, and staging passes the plugin's copy from
that list as the launch's one `--plugin-dir`. Nothing in your user-level
settings has to enable it, and niwa changes nothing there. Before it passes the
copy, staging checks it the way `niwa dispatch` checks a declared plugin's
copy (a clean path under the instance or the workspace's managed copy of one
of its repos, not writable by everyone, a manifest naming the plugin) and
checks that it holds `skills/<command>/SKILL.md` or `commands/<command>.md`.

The session must be able to read the copy and not write it, because it works
on a document someone else wrote and a rewritten skill or hook would run in
its next turn. Its sandbox lets it write the instance and
its own `live/` koto store and nothing else, so staging resolves the copy's
path through every link and refuses a copy that lands inside the instance or
under the koto stores in `~/.niwa/w-<key>/watch-koto/`. A `repo:` marketplace
passes, since a workspace with several instances keeps its copy at the
workspace root, in `.niwa/marketplaces/<repo>/`. So does a GitHub marketplace
whose instance entry links into Claude Code's plugin store; the launch then
names the resolved directory, never the link, since the session could swap a
link inside its instance for a directory of its own. A marketplace
fetched into the instance as a plain directory, or the instance's own clone
of a `repo:` marketplace in a single-instance layout, is refused.

When the plugin isn't declared, apply found no copy of it, or the copy fails
a check, staging
refuses before anything launches, names the plugin and the cause, removes the
instance and leaves the document pending:

```
niwa watch: documents: staging acme/app:docs/briefs/BRIEF-alpha.md failed: a staged document session needs the workflow plugin "shirabe", which provides its /shirabe:scope command, but the workspace config doesn't declare it in [claude] plugins
```

The failure is recorded and backed off as a refused review launch is (see
[A refused launch](#a-refused-launch) and the document case below): the
next pass tries once more, and from the second failure at the same accepted
commit a pass waits before provisioning another instance. A review's
launch carries no plugin directory: a review is woken later with the options
its launch saved, while a document session is never continued.

Open a document session with `niwa watch open <handle>`, as you would a
review. There's no pull request to check, so open attaches to it while it's
live, its settings are the ones this niwa gives a document session, and its
saved options set the `dontAsk` mode, with no option that turns permission
checks off.

A document session's settings name your koto home, `KOTO_HOME` or `~/.koto`,
as it was when niwa staged the session. If `KOTO_HOME` gives another one in
your shell, `niwa watch open` and `niwa watch decide` refuse, keep the session
and name the value to set.

### Deciding a staged draft: niwa watch decide

When the document session has written its draft and asked for a decision, you
accept or discard it from a terminal:

```
niwa watch decide doc_briefs_alpha-0a1b2c3d accept
niwa watch decide doc_briefs_alpha-0a1b2c3d discard
```

This is the only way a staged document's question gets answered. Two callers
may decide:

- **You, the developer, from a plain terminal**, or from your own Claude Code
  chat when no niwa command started or provisioned it. At the workspace root
  that has to be a background chat: one you opened interactively is refused.
- **The one eligible coordinator** niwa's records tie to the session that
  authored the document. When a pass sees a document become Accepted, its
  read of the document also returns the path's newest commits and each one's
  merged pull request. If exactly one commit since the previous pass touched
  the path, and it has exactly one merged pull request, niwa takes that pull
  request's head branch and head commit. At staging it walks the workspace's
  launch records (sessions `niwa dispatch` started, never instances `niwa
  watch` staged) and looks in each instance's clone of the repository for a
  branch of that name at that commit. It reads the branch's ref file and
  `packed-refs` without following links and never runs git in a clone. On
  exactly one match it reads that session's dispatcher from its authority
  record and writes it to the staged record as `eligible_coordinator`, with
  the session's dispatch id. That dispatcher, as `niwa authority check` binds
  it, may decide.

Anything but exactly one match names no coordinator: two or more commits on
the path since the previous pass, a baseline pass, a pull request niwa can't
read a head from, no clone or several clones with the branch at that commit, a
removed instance, or a session that names no dispatcher. Then only you may
decide. A pass says on its error output which coordinator it named, or why it
named none.

Decide refuses a process that carries `NIWA_STAGED_SESSION` or descends from
one, a working directory inside any staged instance, and any session a niwa
launch started other than the eligible coordinator. A Claude Code chat niwa
provisioned an instance for is refused too. When niwa can't tell which of
these the caller is, it refuses. That includes a caller with no controlling
terminal, unless your `~/.config/niwa/config.toml` lists `watch decide` in
`[global] unattended_person_commands` (see [Placing the
caller](authority-grants.md#placing-the-caller)). A coordinator's decision is recorded with
`person:<session name>` as the decider (its session id when it has no name)
and authority `dispatcher:<dispatch id>`; yours keeps `person:owner` and
authority `owner`. `--json` prints the same document either way.

Decide settles its caller the same way at the workspace root and inside an
instance:

- A plain terminal, with no agent variable, no caller key and no agent process
  above it, is you anywhere but inside a staged instance. So is a scheduled
  `watch decide` your machine config lists.
- A session `niwa dispatch` started is known by its caller key. At the
  workspace root a key niwa knows is enough. Inside an instance, its session
  variable, and its own record when it has one, have to name the session the
  key does. After a resume the variable can hold a new id, which is accepted
  only when the record says the session was resumed as that. At the workspace
  root the key is enough, so a resumed coordinator that is refused inside an
  instance can decide from there.
- An agent session with no caller key, such as your own Claude Code chat, is
  known by its session id, and the nearest `claude` process above the command
  has to be running that session. niwa reads that from the record Claude Code
  keeps for the process under `~/.claude/sessions/`. An agent with no caller
  key and no `claude` process above it, such as a Codex chat, is refused.
- At the workspace root, a chat you opened interactively is refused, since it
  has no job record there to check. Inside an instance it's you, once the
  process above confirms it.

When two of these name different sessions, or niwa can't confirm from the
processes above which session a caller with no key is, decide refuses with
`not-eligible` and says which part it couldn't settle. Decide works from a
plain terminal outside any agent session.

Decide takes the workspace's watch lock, the one every pass takes, and holds
it to the end. If a pass is running, decide waits up to 60 seconds and then
refuses with `busy`. It prints the repository, path and commit it's deciding,
read from niwa's own staged record, never from the session's store. Then it
works in this order:

1. It checks that the session is waiting. `live/` is copied to a scratch
   snapshot under `~/.niwa/w-<key>/watch-scratch/`, and koto reads the
   snapshot, never `live/`: `koto decisions open --at niwa-staged-<handle>`
   must show exactly one open question addressed to the staged session, and
   `koto status` must succeed on the session that asked it. `koto status`
   alone can't say who a question waits on, which is why decide runs both.
   The snapshot is removed afterwards.
2. It checks for tampering. The instance's settings must still be the ones
   niwa wrote at staging, and `live/` must hold no link, no hard-linked or
   non-regular file, none of koto's trust or identity names, and no answer
   already aimed at a question, nor a copy of one. A refusal here
   leaves the session running.
3. It stops the session with `claude stop`. Then it lists processes until none
   has a working directory or an open file in the instance or `live/`, killing
   what's left for up to five rounds. A process group is killed only when every
   member is one of those processes. Any other group's members are killed one
   at a time. Then it runs the tamper check again: a pass before the stop
   says nothing about changes the session made after it, and only on the
   stopped session does a pass hold.
4. It copies `live/` into a fresh `deciding/` beside it and runs the same
   checks on the copy. The copy also must hold no decision niwa didn't
   record, and the question must still be open. Once every check has passed,
   `deciding/` is renamed to `decided/`. For `accept`, it then exports the
   instance clone's `docs/` tree to `~/.niwa/w-<key>/watch-drafts/<handle>/`.
5. It records the decision and the answer in `decided/`. koto runs with only
   `HOME`, `KOTO_HOME` set to `decided/` and `KOTO_WORKFLOWS_DIR` set to a
   scratch directory. The decision is koto's `accept` kind, recorded by
   `person:owner` (or the coordinator) from the `terminal` surface, with the document's
   repository, path and commit. koto's `accept` kind only knows `accepted`
   and `rejected`, so a discard is recorded in koto as `rejected`, while
   niwa's own record says `discarded`. The answer ending the staged workflow
   cites that decision and is recorded as the staged session, not as the
   session that asked. Decide never runs `koto next`.
6. It marks the staged record decided, pins both sessions in `decided/` and
   seals `live/` read-only.

Each copy follows no link and refuses anything over 4096 entries or 64 MiB.
A workflow's log copied out of `live/` names its template under `live/cache/`,
in the event that started the workflow, so decide rewrites that path to the
`cache/` of the place the copy is used at: the snapshot's own, or the one in
`decided/`. A template named without a folder is in the session's own folder,
which the copy has too, and its name stays as it is. A log that names a template
anywhere else is `store-tampered`, and so is one with a line that isn't exactly
one event, unless it's the last and was cut short.

The export holds the draft and nothing else. Only files under `docs/` are
read, links and other non-regular files are skipped, a file with more than one
hard link is refused, and the files get your default modes. No git command
runs. The export is printed with the decision, and `--json` prints the record
as one `niwa.watch.decide/v1` document (see
[program results](program-results.md#niwawatchdecidev1)). `decided/` and the
export are yours to delete once you've published.

**Don't run git or an agent in the staged instance.** Its clone was written by
a session that read untrusted content, and its hooks, configuration and files
are the session's. The one exception is a command that a refusal by the check
for stored logins names. Publish the exported draft from your own clone.

Decide exits 0 once the decision is recorded. Otherwise it exits non-zero with
one of these words, as the `reason` of a `niwa.refusal/v1` document under
`--json`:

| Word | What it means | What to do |
|---|---|---|
| `not-eligible` | The caller is a staged session, is inside a staged instance, is a session a niwa launch started that isn't the record's eligible coordinator, or can't be told apart from one | Run decide from a plain terminal outside the instance |
| `busy` | A pass held the watch lock for the whole 60 seconds | Run decide again when the pass finishes |
| `not-waiting` | No open question is addressed to the staged session, or koto couldn't read one | Wait for the session to ask, or open it with `niwa watch open`. If what it wrote says it stopped before finishing, as when its stage needs an agent, it won't ask. In that case: Read the draft. Move it out of the instance if you want to keep it, or delete it. Then have a person run `niwa watch discard <handle>` from a terminal. If it keeps the session, the line it prints says why |
| `stop-unconfirmed` | The process listing failed, or a process still uses the instance or the store after five rounds. Nothing was recorded. The message says what the stop did first: how many of the session's processes it sent SIGKILL to, so some can already be gone, or that it killed none after Claude Code's stop ran or failed, or that it did neither and the session was left as it is | Find and end the process, then run decide again |
| `store-tampered` | The settings changed, or the store or the export holds something it may not. For a store with no config seed, the message also says the store predates the seed and names `niwa watch discard <handle>`, which a person runs from a terminal (see [Upgrade notes](#upgrade-notes)) | Don't trust the draft; the record stays undecided |
| `staged-earlier` | An older niwa staged the session, and its settings aren't the ones this niwa requires. They are as they were staged | Read the draft. Move it out of the instance if you want to keep it, or delete it. Then have a person run `niwa watch discard <handle>` from a terminal. If it keeps the session, the line it prints says why. The record stays undecided until then |
| `copy-limit` | The store or the `docs/` tree is over 4096 entries or 64 MiB | The record stays undecided |
| `koto-failed` | koto is missing or outside the supported versions, or a koto command failed, timed out or printed something niwa can't read | Fix koto and run decide again |
| `already-decided` | The document was decided already | Nothing; see below |
| `failed` | Any other error. One is an interrupted decide that this call may not finish; nothing was changed | Read the message. For an interrupted decide, see [Finishing an interrupted decide](#finishing-an-interrupted-decide) |

A `store-tampered` refusal for tampering that is already there when decide
starts comes before the stop, and so do a `staged-earlier` refusal and a
`copy-limit` refusal for a `live/` already over 4096 entries: the session keeps running, the record is
left as it is, and the message says the session was left running. A refusal after
the stop (`store-tampered`, `copy-limit` or `koto-failed`) removes the copy
and the export, and leaves the record undecided. The session stays
stopped, and the message says so. Running decide on a handle that's already decided
records no new decision. It finishes any step an earlier run left undone (the
answer, the mark, the pins, the seal) and reports `already-decided`. While the
record isn't marked yet, only the recorded verb does that (see [Finishing an
interrupted decide](#finishing-an-interrupted-decide)). When that
run can't tell whether the question is still open (koto's read fails or prints
something niwa can't use, or koto lists more than one question for the session),
it stops with `koto-failed` before the mark, the pins and the seal, and keeps
`decided/`. The message gives the cause and says that the decision stands, that
its question may still be open, and that running the command again tries once
more. With more than one question, running it again may not be enough: look at
the questions in `decided/` first.

An older niwa passed over a failed read and marked the record without the
question or its answer. Decide on such a handle still answers the question if
it's open, and then adds its asker, the question and the answer to the record.
The record keeps its decider, even when somebody else runs the command that
gives the answer. If the question isn't open any more, those fields stay empty.
A record that names its answer has no open question left, so decide doesn't ask
koto for one.

A `deciding/` is a copy an unfinished run left before its checks had passed.
The next decide removes it, whatever else it does. A `decided/` that holds no
decision is an unfinished run's too: decide removes it, with any export, and
starts over. When koto can't list the decisions in
`decided/`, or lists one it can't read, niwa can't tell what is recorded there.
Decide then stops with `koto-failed`, and removes, stops and records nothing:
fix the cause it names and run it again. When a file is
damaged, look in the staged session's folder in `decided/`: decisions are in
`ctx/koto/decisions/`, answers under `ctx/koto/aimed/`. A wrong file mode can be
put right there. Damaged content only comes back from a backup of `decided/`,
since `live/` never held the decision, and until then niwa keeps the draft. The
one exception is a copy that broke off before it reached the staged
session's state file. koto can't list that one either, but no decision can be
in it, so decide starts over. It takes `decided/` for such a copy only when the
state file is missing and the session's `ctx/koto/decisions/` is missing or
empty.

`niwa watch open` refuses a decided document, since its session is over.

### Finishing an interrupted decide

A decide that stops after it recorded the decision, and before it marked the
staged record, is finished by running it again. That takes the verb it
recorded, and for `accept` the export has to be in
`~/.niwa/w-<key>/watch-drafts/<handle>/`. `decided/` also has to hold exactly
one decision. Any other call is refused with `failed` and changes nothing. The
message names `decided/` and what is missing, and the recorded outcome when
there is a single one. A pass and `niwa watch discard` name that outcome too.
The same holds for a decide that an older niwa left unfinished.

If the recorded outcome is your decision, run decide with that verb. If it
isn't, or the export is missing:

- **`accepted` is recorded and you want to discard.** Finish with `accept`,
  publish nothing, and remove the instance with `niwa destroy`. It refuses
  while the draft is unsaved work there: move out what you want to keep, then
  name the instance with `--force`, which deletes the rest. The next pass
  deletes the record; `decided/` and the export stay until you remove them.
  Nothing is published unless you do it.
- **`discarded` is recorded and you want to accept.** First copy the draft out
  of the instance, then finish with `discard` and publish your copy. Keep that
  order: the next pass destroys the instance.
- **The export is missing, there is more than one decision, or you want the
  record itself to be right.** Move `decided/` out of the handle's store,
  `~/.niwa/w-<key>/watch-koto/<handle>/`, yourself. While `live/` is still
  there, decide then starts over and makes every check again. If a pass has
  removed `live/`, decide can't start over: move the draft out of the instance
  and run `niwa watch discard <handle>`.

In the first two, koto's record keeps the outcome that was recorded first.

### What a pass removes and keeps of a staged draft

Each pass checks every staged document record that launched, under its
instance's lock, and prints one line naming the document and the handle for
each thing it removes or keeps. It never runs the pull request freshness
check on a document.

| The draft | What the pass does |
|---|---|
| Waiting on its question (its session is live) | Leaves the record, the instance and the koto store alone |
| Decided, either way | Removes `live/`, putting its write bits back first since decide sealed it, and keeps `decided/` as it is. The handle's store as a whole is never removed |
| Discarded | Also destroys the instance and deletes the record. The workspace's pre-removal command is asked first, and when it keeps the instance nothing is torn down until a later pass. niwa's removal rule isn't asked: the draft is uncommitted work in the clone, which the rule would keep, and you've already discarded it |
| Accepted | Keeps the instance, and the record with it, because you publish from that draft. Once you remove the instance with `niwa destroy`, the next pass deletes the record |
| Ended without an answer | Asks the pre-removal command and the removal rule about the instance. When both let it go, destroys the instance, runs the on-reap command, and deletes the record and the koto store. When either keeps it, or destroying it fails, the instance, the record and the koto store all stay, and one line gives the handle, what kept the instance and what to do. An uncommitted draft is what usually keeps it: move the draft out of the instance, or delete it, and a later pass or `niwa watch discard` removes the session. Until then `niwa watch staged` lists it. `niwa watch open` on such a session does the same as a pass. No decision is recorded, and the document stays `staged` in `.niwa/watch/documents.json`, so it isn't staged again |

Before it removes an undecided draft whose session ended, the pass asks koto,
as decide does, whether `decided/` holds a decision. One there means a decide
recorded the decision and stopped before marking the record. The pass then
treats the draft as decided: it removes `live/`, keeps `decided/`, the record
and the instance, names the recorded outcome and gives the decide command that
finishes it if that outcome is your decision (see [Finishing an interrupted
decide](#finishing-an-interrupted-decide)). When koto can't say, nothing
is removed until a later pass can. That includes a decision koto lists but
can't read, where the pass names the decision and koto's reason, and a copy
that broke off before the staged session's state file, which stays until decide
runs again.

A document staging that fails once its instance is provisioned (the
workflow plugin refused, Claude Code refusing the launch, or any other step
before the session starts) gets the same record and backoff as a refused
review launch. The stage's rollback deletes the staged record and the koto
store and removes the new instance through the removal rule, and the
document goes back to pending. The failure is recorded in
`.niwa/watch-document-failures.json`, keyed by the document, at the commit
it was accepted at:

```
niwa watch: documents: removed the failed stage's instance for acme/app:docs/briefs/BRIEF-alpha.md; the document stays pending and the next pass retries it
```

The next pass retries the first failure, printing a `staging ... failed`
line and failing as before. From the second failure at the same commit, a
pass waits before provisioning again: 15 minutes after the last attempt,
doubling with each further failure, up to 6 hours. A pass inside the wait
provisions nothing for the document and says when the retry is due; its
outcome record counts the document under `waiting to retry`, as it counts a
review waiting out a refused launch:

```
niwa watch: documents: acme/app:docs/briefs/BRIEF-alpha.md: staging failed 2 time(s) at commit 1a2b3c4d5e6f (last: a staged document session needs the workflow plugin "shirabe", ...); the next retry is after 2026-12-14T12:15:00Z
```

The wait counts as a review's does. A pass that waits and stages nothing
else (no review and no other document session) fails, naming each document
whose staging still fails at its accepted commit, so a document that never
stages keeps the failure streak growing and the failure notice fires:

```
niwa watch: documents: staging still fails for 1 document(s) at the same accepted commit: acme/app:docs/briefs/BRIEF-alpha.md (failed 2 time(s), next retry after 2026-12-14T12:15:00Z)
```

A pass that stages a review or another document while one waits ends ok,
the wait still counted.

A new acceptance of the document starts over, a successful stage clears the
record, and a document that's no longer pending drops out of it. Once
you've fixed what refused the staging, deleting the file makes the next pass
retry at once. If the removal rule keeps the instance, the document is left
observed instead, nothing is recorded, and only a new acceptance stages it
again; remove the kept instance with `niwa destroy`.

A launch the host can't start (see
[A launch the host can't start](#a-launch-the-host-cant-start)) is the
exception: it's rolled back the same way but never recorded, so no backoff
holds the document. The document source fails at once naming the cause,
leaves the document pending, and provisions nothing for any other document
that pass:

```
niwa watch: documents: staging acme/app:docs/briefs/BRIEF-alpha.md failed: the host can't launch Claude Code: dispatch: claude binary not found in PATH; fix the host's setup, and a later pass stages it again
niwa watch: documents: not staging acme/app:docs/briefs/BRIEF-beta.md this pass: the host can't launch Claude Code; left pending
```

These are yours to remove by hand once you've published: an accepted draft's
instance (with `niwa destroy`), the handle's `decided/` under
`~/.niwa/w-<key>/watch-koto/<handle>/`, and the export under
`~/.niwa/w-<key>/watch-drafts/<handle>/`.

### Pausing and discarding document sessions

`niwa watch pause` covers documents too: a paused pass stages no document
session, and records each accepted document it would have staged as new, at
the document's commit, so `niwa watch resume` counts it with the reviews.

`niwa watch staged` lists document sessions with the reviews, under the
source `documents`. Their request is `<owner>/<repo>:<path>`, and they have
no open time, so they rank after the ready pull requests that have one.

`niwa watch discard <handle>` discards one document session the way it
discards a review, and removes its koto store with its record. The handle is
the one `niwa watch staged` lists; the session id and the short id work too.
`niwa watch discard --source documents` discards every undecided one in the
workspace, one that's still running included. Both leave a decided session
untouched, and the next pass cleans it up by its outcome.

Discard asks who has the session open here too, at the same points, and waits
for its processes in the same way. The removal rule is asked before the stop
as well, so a session it keeps is left whole, and the line about it names what
was found. Unsaved work in the session's
instance is:

- a new or changed file in the repository's clone: move the file out or delete
  it, or restore the tracked one;
- a commit that's only in the clone, on a local branch or on none: push it.
  Deleting its branch doesn't let it go, and a commit niwa
  [can't tell is saved](ephemeral-session-instances.md#leftover-commits)
  counts too;
- a file the session added outside the clone, such as a note at the instance
  root: move it out or delete it. The session's `go-build-cache` folder
  doesn't count.

A session that has written nothing yet has no unsaved work, so the command
stops and discards it even while it's running. The koto store goes too. The
workflow can keep text there that is in no file of the instance, such as its
notes, its recorded decisions and the wording of a question, and discard
doesn't check it. Read it first in
`~/.niwa/w-<key>/watch-koto/<handle>/live/` if you may want it.

A session's decision can only be read once the session
has stopped, so discard stops and removes the session next. If the store
then holds a decision the session recorded before discard stopped it, or
can't be read, discard keeps the record, the instance and the koto store
without the session. For a recorded decision it names the outcome and how to
finish it (see [Finishing an interrupted
decide](#finishing-an-interrupted-decide)). When koto lists a decision it can't
read, discard keeps the same and names the decision and koto's reason: fix that
first. A discarded document stays staged in `documents.json`, so no later pass
stages it again unless the document leaves Accepted and is accepted again in a
new commit.

### Upgrade notes

**The release that always lists `CLAUDE_CODE_MESSAGING_TOKEN` (see
[Secret-named variables](#secret-named-variables)).** Before you upgrade to it,
finish the staged reviews you want; `niwa watch staged` lists them. After the
upgrade, a review an older niwa staged with a list that lacks that name isn't
woken for a new commit or sent a follow-up. If it has a draft, `niwa watch draft
<handle>` still prints it. Discard what's left after the upgrade, not before:
an older niwa doesn't stage the same commit again for a review that had no
draft.

**The release that adds [What a session can read](#what-a-session-can-read)
to this guide.** Reviews and document sessions staged before this release
have to be discarded. This release checks a session against the list in its
record of the places it can read, and their records don't hold one. So
`niwa watch open`, `niwa watch decide` and every wake refuse them.

You're affected if any of these is true. Check before you upgrade:

- `niwa watch staged` lists a session. Decide the waiting document sessions
  and finish the reviews you want first. After the upgrade, read what's left,
  move out any draft you want to keep, and run `niwa watch discard <handle>`
  from a terminal. A later pass stages a fresh review once the pull
  request's head moves; a document is staged again only if it leaves Accepted
  and is accepted again in a new commit.
- `watch_sandbox` is `off`. For now niwa watch stages, wakes and opens nothing
  with it, and `niwa watch schedule install` refuses. To go on with reviews,
  run `niwa config unset watch-sandbox`, and `niwa setup-sandbox` once if a
  pass asks for it.
- You rely on a review looking at images or PDFs. Sessions work through Bash
  only and can't.
- `claude --version` prints a version older than 2.1.290. Update Claude Code.
- Your `~/.claude/settings.json`, or the host's managed settings, open the
  sandbox, with `sandbox.excludedCommands`, `sandbox.filesystem.allowWrite`,
  `sandbox.network.allowedDomains` or an `Edit(...)` or `WebFetch(...)` allow
  rule, for example, or the managed settings turn the sandbox or hooks off.
  [What a session can read](#what-a-session-can-read) lists the keys. Take each
  one out, or passes stage nothing.
- A setup script writes a `.claude/settings.json` or
  `.claude/settings.local.json` with an `env` into an instance. Take the entry
  out of the script, or the staging stops and names it.
- A repository has a `.claude` folder or settings file that is a link that
  leads out of the instance. The staging stops and names it.
- An instance your workspace provisions has a `.claude`, `CLAUDE.md`,
  `CLAUDE.local.md`, `AGENTS.md` or `.git` at its root that is a link. The
  staging stops and names it.
- Your home, the workspace root, `CLAUDE_CONFIG_DIR` or your koto home lies inside a system folder such as
  `/usr`. Move it, or passes stage nothing.
- `CLAUDE_CODE_TMPDIR` is set to a path that isn't absolute. Set it to one, or
  unset it.

Before you upgrade to the release that adds the check for stored logins to that
section, take any user name, password or token out of the `https://` repository
addresses in your workspace configuration, or every new session whose instance
clones such a repository is refused. Sessions staged before the upgrade are
checked too, when one is opened, woken or sent a follow-up. Take the login out
of their clones as well, or finish those sessions before you upgrade.

**The release that denies `home-id.json` in a document session's koto store.**
Decide the waiting document sessions before you upgrade to it; `niwa watch
staged` lists them. It lists a decided one too: a discarded one until a pass
clears it, an accepted one until you've removed its instance and a pass has run.
`niwa watch decide` refuses a waiting one that an older niwa staged as
`staged-earlier`, because its settings have no deny for that file, and leaves its
session running. `niwa watch open` refuses it too. Read the draft, move it out of
the instance if you want to keep it, and run `niwa watch discard <handle>` from a
terminal. The document is staged again only if it leaves Accepted and is accepted
again in a new commit. Reviews aren't affected.

The notes below are for older releases.

Decide any waiting document sessions, and finish the staged reviews you want,
before upgrading to the release that adds
[The permission mode and the tool list](#the-permission-mode-and-the-tool-list)
to this guide.
A session staged before that upgrade has to be discarded: `niwa watch open`
refuses it, a pass defers a review's continuation with the `saved-options`
reason, a wake pass holds the review as `options-drift`, and `niwa watch
decide` refuses a document session as `staged-earlier`. A session that's running at the upgrade isn't changed by it;
discard it too.

For a review, read or copy the draft first (`niwa watch draft <handle>` prints
it), then run `niwa watch discard <handle>` from a terminal. A later pass stages
a fresh review once the pull request's head moves.

For a document session, read the draft. Move it out of the instance if you want
to keep it, or delete it. Then run `niwa watch discard <handle>` from a
terminal. If it keeps the session, the line it prints says why. A document is staged again only if it leaves Accepted
and is accepted again in a new commit.

Decide any waiting document sessions before upgrading to the release that
write-denies an instance's `.niwa/` to its session. A document session
staged before the upgrade is refused at `niwa watch decide` as
`staged-earlier`, because its settings have no deny for `.niwa/`, and the
refusal leaves its session running. `niwa watch discard <handle>`, run from a
terminal, clears it, but no later pass stages that document again unless it leaves
Accepted and is accepted again in a new commit. A review staged before the
upgrade has to be discarded too, as the note above says.

Add the layout before upgrading to the release that takes it from the
workspace config. Earlier releases staged documents from a layout built into
niwa; this one has none, so a workspace with `[watch] documents = true` and
no `[watch.document_session]` and `[[watch.document_kinds]]` goes from
staging documents to off on upgrade. Nothing fails: each pass prints this
line, polls nothing and stages nothing.

```
niwa watch: documents: off: [watch] documents = true, but the workspace config has no [watch.document_session] and [[watch.document_kinds]], which say what a staged document session runs and which documents stage one; no document is polled or staged
```

The config in [Accepted documents](#accepted-documents-watch-documents)
keeps the behaviour earlier releases had. A niwa older than these keys warns
about each one and ignores it, so the layout can go in before the upgrade.

A layout where one kind's prefix starts with another's, such as `PRD-` and
`PRD-X-`, loaded in earlier releases and now fails to load: a niwa command
that reads the workspace config stops with an error naming both kinds and
both prefixes, such as:

```
[[watch.document_kinds]] entry 2: prefix "PRD-X-" and entry 1's prefix "PRD-": one starts with the other, so a file named with the longer one matches both kinds; give the two kinds prefixes where neither starts the other
```

Rename one of the two prefixes so neither starts the other (`PRDX-` in
place of `PRD-X-`, say), and rename that kind's documents to match.

A document session staged before niwa seeded its koto store's `config.toml`
can't run koto at all: the sandbox mounts an unreadable placeholder at that
path and koto exits at its first call. niwa never seeds such a store after the
fact, since a late seed would look like one written at staging, and decide
would refuse the session anyway for the reason above. `niwa watch open
<handle>` refuses to attach to it, and each pass's kept line for it says the
same; both name the store and the discard command with the handle. So does
decide's refusal of such a session, after its own detail, when it's
`store-tampered` because the settings changed too. Once
discarded, the document is staged again only if it leaves Accepted and is
accepted again in a new commit.

## Turning reviews off: [watch] reviews

Reviews are on unless the workspace turns them off. A workspace that wants
only document sessions sets both keys:

```toml
[watch]
documents = true
reviews = false
```

With `reviews = false`, a pass looks up no login, searches for no pull
request and stages, continues or records no review. It says so once:

```
niwa watch: reviews: off ([watch] reviews = false); no pull request is polled or staged
```

Unset, or `true`, the review source runs as it always has, so a workspace
config written before the key existed behaves exactly as it did, including
one that sets only `documents = true`: that workspace gets reviews and
documents both.

Turning reviews off doesn't touch the reviews already staged. Each one is
kept while its session runs and discarded once the session ends, as
[Pruning and keeping](#pruning-and-keeping-staged-reviews) describes for a
pass whose poll failed; `niwa watch discard --source github` removes them
straight away. A paused pass with reviews off records no review as waiting,
and drops the reviews an earlier paused pass recorded, so `niwa watch resume`
counts only documents. With both `reviews = false` and documents off, a pass
watches nothing and prints `niwa watch: nothing to stage`.

## The daily staging limit: watch_daily_stage_limit

`watch_daily_stage_limit` in `[global]` caps how many new review and
document sessions passes stage in any rolling 24 hours, across every
workspace on the host. The cap
above bounds how many review sessions are live at once; the limit bounds how
many start, so dismissing a review doesn't give its place back until 24
hours after it was staged.

| Value | Limit |
|---|---|
| unset | no limit; the ledger below is never read or written |
| `0` | every new staging is held |
| a positive number | that many new stagings in any 24 hours |
| negative | refused: the pass stops with an error |

Set it with `niwa config`, which refuses a negative number or anything that
isn't a whole number, naming the key:

```
niwa config set watch-daily-stage-limit 10
niwa config unset watch-daily-stage-limit   # no limit
```

The count lives in a per-user ledger, `~/.niwa/watch-ledger.json` (mode
0600), with one entry per new staging: when, from which workspace, and which
request. A pass with the limit set takes the ledger's lock,
`~/.niwa/locks/watch-ledger.lock`, just before it starts staging and holds
it until the pass ends, so passes in two workspaces never stage more than
the limit between them. It drops entries 24 hours old or older (an entry
exactly 24 hours old no longer counts) and treats an entry dated more than
five minutes in the future as made now, so a clock set back can't hold a
place forever. Then it stages the smaller of the cap's room and the limit's
room, the limit minus the entries left.

Each new staging writes its ledger entry before its session starts and
removes it again if the stage fails, so a crash can only over-count. A
review's entry names the `github` source and its pull request; a document's
names the `documents` source and its `<owner>/<repo>:<path>`. Reviews take
places first, then documents, in the same pass. Discarding a staged session
doesn't touch the ledger: it still counts. Continuing a review never counts.

When the limit's room is the smaller, the requests left over are held by the
limit, and the pass says when the next place frees (the oldest counted entry
plus 24 hours):

```
niwa watch: staging limit: held 1 new request(s) (limit 2, 2 staged in the last 24 hours); next place frees at 2026-12-15T09:00:00Z
```

When the cap's room is the smaller or the two are equal, the leftovers count
as deferred instead. The outcome record and `niwa watch schedule status`
show both counts; see [watch-scheduling.md](watch-scheduling.md#status).

A pass that can't count stages nothing new, counts its eligible requests as
held by the limit, and still continues reviews:

- Another workspace's pass still holds the ledger lock after a 60-second
  wait: `staging limit: ledger busy (<holder>)`.
- The ledger can't be written: the line names the file.
- File locking isn't supported on the host.

A ledger that doesn't parse fails the pass, naming its path, so a damaged
file never reads as "no stagings yet". Deleting it resets the count.

## Pruning and keeping staged reviews

Watch keeps two kinds of state in the workspace's `.niwa/`. `.niwa/watch-handled`
records each PR's head at its last review. `.niwa/watch/` holds one record
per staged review. (`.niwa/watch-launch-failures.json`, the refused-launch
record, is described under [A refused launch](#a-refused-launch).) At the start of every pass, before deciding anything,
it checks each staged record:

- **Its session is gone.** No Claude Code job is rooted in the instance any
  more: you dismissed it, or it was reaped. The record is discarded and the
  instance destroyed, then the workspace's on-reap command runs for the
  session, when its id was captured. If the workspace's pre-removal command
  keeps the instance, nothing is torn down and the next pass asks again. If
  niwa's removal rule keeps it (unpushed work in it, say), the instance
  stays, its Claude trust is withdrawn, and the record is still discarded.
  Nothing is removed while another program has the session open, or while niwa
  can't tell, as it can't for a record with no session id. See [Sessions another
  program has open](held-sessions.md).
- **niwa can't read whether its session is gone.** Claude Code's jobs
  directory is missing or can't be trusted, or the session's entry in it
  can't be read. The record and the instance are kept, with a line saying
  what is wrong, and the next pass looks again.
- **Its session is live but the review is stale.** The PR was closed or
  merged, you're no longer a requested reviewer, or the head was
  force-pushed off the commit the review started from. The record and its
  instance are kept, with a line naming why, for as long as the session's
  job entry is listed. Dismissing the session is what lets the record go:
  the first pass after its job entry is gone discards it. Watch never
  continues a session whose head was force-pushed or rewound, so the record
  waits for you:

  ```
  niwa watch: kept staged review for acme/widgets#42 (handle watch_acme_widgets_42-5ef21fd9): PR was force-pushed/rebased off the dispatched head, but its review session is still live; the record is discarded only once that session's job entry is gone, so have a person run niwa watch discard watch_acme_widgets_42-5ef21fd9 from a terminal
  ```

  A head that only moved forward isn't stale. That's a continuation or a
  fresh review, as above. When GitHub can't say whether the head moved
  forward or was rewritten, the review is kept.
- **Its continuation is halted.** It's kept for as long as its session is
  live, and the line asks you to dismiss it.
- **Another command or program holds its instance's lock.** A resume, destroy or
  reap, say, is acting on it. It's kept this pass, and the next pass asks again.
- **niwa finds that a program that hosts Claude Code holds its session or its
  instance.** The pass keeps it, with a line naming the hold, and doesn't
  continue a live one. It only writes the PR's newest commit to the
  record of a live review the PR still asks you for, so a discard after the
  hold is over marks that commit handled. A held review whose continuation is
  halted gets nothing written. See [An instance a program
  holds](ephemeral-session-instances.md#an-instance-a-program-holds).

A live, fresh review is kept as it is. Every review the pass keeps after
checking it gets the state it found (`fresh`, `stale` or `halted`) and the
pull request's current draft flag and open time written to its record, for
[`niwa watch staged`](#listing-staged-reviews), except one niwa finds a
program's hold on, which gets none of these. Watch never discards a review whose
session is still listed, so a pass never stages a second review beside one
you can still open.

To remove a finished review yourself, run [`niwa watch discard
<handle>`](#discarding-staged-reviews) from a terminal. `niwa cleanup` refuses
a review and names that command. The PR's own commits in `pr-clone/` don't
keep the review, since niwa recorded the head it fetched. What the reviewer
added there does: a commit after that head, a stash or an untracked file. So
does a missing record of the head. `niwa destroy <instance>` refuses a
review's instance for the same four reasons, and for the files a build left in
its `go-build-cache`. Every other repository in the instance is checked as
usual, and a `pr-clone/` in an instance that isn't a review is checked like
any other.

If a stage fails partway, its instance is destroyed and the PR stays
unrecorded, so a later pass tries again. If the removal rule keeps that
instance, the PR is recorded at that head instead and isn't staged again
until the head moves. A launch Claude Code refused is the exception: the
instance is kept or destroyed by the same rule, but the PR stays
unrecorded and a later pass retries it (see
[A refused launch](#a-refused-launch)).
