# niwa watch: staged PR reviews

`niwa watch --once` stages a review for each pull request you've been asked
to review. For each PR, a Claude Code session in its own instance reads the
change and drafts a review, then waits. It never posts anything. You open the
review with `niwa watch open <handle>`, read the draft, and submit the review
yourself.

`--once` is the only mode. Each run is one pass with no daemon and no
resident process: run it by hand, or from whatever scheduler you already
use, whenever you want new requests picked up. Run it from inside a niwa
workspace. To have your operating system run it on a timer, see
[watch-scheduling.md](watch-scheduling.md): `niwa watch schedule install`
sets that up in one command.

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
   so a broken poll never reads as "nothing to review."
3. **Prune.** It checks every staged review it already has (see
   [Pruning and keeping](#pruning-and-keeping-staged-reviews)).
4. **Decide.** It sorts the in-scope PRs oldest first and gives each one a
   verdict:

   | The PR | Verdict |
   |---|---|
   | never staged | stage a fresh review |
   | staged at the head it has now | nothing to do |
   | new head, review session live and idle | continue the review in the same session, if the head moved forward |
   | new head, review session live and busy, or attached | wait for a later pass |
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
- writes the review's Claude settings (containment hooks, plus the sandbox
  when it's required);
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
and stops. In every mode it's told not to post, comment, approve or push. A
hook in its instance also refuses the `gh` commands that post a review or
comment, merge or close. The session runs under your real `HOME`, where `gh`
and git keep their own login, so that hook is accident prevention, not a
security boundary.

The prompt also tells the session, in every mode, that network access is
off: no `gh`, `curl` or other network tool, and no web pages. It works only
from the local files, and its draft says what it couldn't check from them,
such as linked issues, CI status and existing review threads. Check those
yourself before you submit. With `watch_sandbox` required, the sandbox
enforces that; with it off, it's an instruction only.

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
niwa watch: staged review for acme/widgets#42 (handle watch_acme_widgets_42) -- out-of-instance writes are hard-denied
niwa watch: open it with niwa watch open watch_acme_widgets_42
```

A PR the launch floor turns away is deferred: nothing is created, the PR
stays unrecorded, and the pass carries on. See
[launch-admission.md](launch-admission.md).

### A refused launch

Claude Code can refuse to start the review session, for example with
`Workspace not trusted`. No session exists then, so the PR's head isn't
recorded in `.niwa/watch-handled` and a later pass stages it again. The
instance goes through the same removal rule as any failed stage. A review
instance's `pr-clone` holds the PR's commit and has no remote to check it
against, so the rule usually keeps it; its Claude trust is withdrawn and
the pass names it with the command that removes it:

```
niwa watch: Claude Code refused the review launch for acme/widgets#42 at head 4e2c6ba...: dispatch: launching claude: exit status 1: Workspace not trusted; the head stays unrecorded and the next pass retries it
niwa watch: the refused launch's instance /home/me/ws/ws+watch_acme_widgets_42-5ef21fd9 was kept; run `niwa destroy ws+watch_acme_widgets_42-5ef21fd9` once you no longer need it
```

The pass carries on to the other PRs and fails once it has tried them all,
naming each refused PR, so `niwa watch schedule status` shows the pass as
failed with a `launch refused <n>` count.

The refusal is recorded in `.niwa/watch-launch-failures.json`: the head,
how many launches were refused at it, the last refusal's first line and the
instances kept. The next pass retries the first refusal. Each retry that is
refused again leaves another kept instance, so from the second refusal at
the same head a pass waits before trying again: 15 minutes after the last
attempt, doubling with each further refusal, up to 6 hours. A pass inside
the wait provisions nothing and says when the retry is due:

```
niwa watch: acme/widgets#42: Claude Code refused its launch 2 time(s) at head 4e2c6ba... (last: dispatch: launching claude: exit status 1: Workspace not trusted); the next retry is after 2026-12-14T12:15:00Z
```

A new head on the PR starts over, a successful stage clears the record, and
a PR that's no longer requested from you drops out of it. Once you've fixed
what refused the launch, deleting the file makes the next pass retry at
once.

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

The instance state records it as a review instance, so a later `niwa apply`
there, and any worktree made in it, keep to the same allowlist. As a backstop, staging also removes every
settings env entry off the list from every settings file in the instance
before the session starts, and a continuation refuses to wake the session if
one has come back. Your ordinary instances resolve env exactly as before.

**The review instance gets no MCP servers.** A review session refuses every
MCP tool call, so niwa generates none of your `[mcp.servers]` into the review
instance: no `.mcp.json` at its root, in its repositories or in a worktree
made in it, and no `enabledMcpjsonServers` approval in its settings. Your
ordinary instances get them exactly as before. A review an older niwa staged
from such a workspace still holds its `.mcp.json`, so its continuation keeps
deferring: dismiss the session with `claude rm <short id>`, and a later pass
stages a fresh review.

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

What the rules don't cover: a credential in your own environment under a
name with none of those shapes (a `DATABASE_URL` with a password in it,
say), the login files under your `HOME` (`gh`'s own, `~/.netrc`, ssh keys),
and files a workspace distributes verbatim through `[files]` or
`[instance.files]`.

Claude Code on Amazon Bedrock or Google Vertex AI reads cloud variables
such as `AWS_PROFILE` or `GOOGLE_APPLICATION_CREDENTIALS`, which the launch
rule withholds. A review there reaches the model only through the default
credentials it finds under your `HOME`.

### When the PR moves

When the PR gets a new head and its review session is still live and idle,
the pass continues the review in that same session. It reads the PR's
refreshed metadata and diff from GitHub first, so a GitHub failure leaves
the session running and the pass tries again later. Then it stops the
session, fetches the new head into `pr-clone/`, replaces `pr-context/`
with the refreshed files, and wakes it with a fixed prompt: re-read the
updated PR from those local files and overwrite the draft with a revised
review. The
session keeps everything it learned from the earlier revision. The pass
prints the same open command after its line:

```
niwa watch: continued review for acme/widgets#42 (handle watch_acme_widgets_42)
niwa watch: open it with niwa watch open watch_acme_widgets_42
```

Before the wake, the pass checks that the review instance's settings are
unchanged since staging, and that the options Claude Code saved with the
session still fit the pass's posture. It runs these checks before it stops
the session, so a refusal leaves the session running and `pr-clone/` at
the old head, and runs them again after the stop in case something wrote
into the instance in between. A `.claude/settings.local.json` in the
instance passes only when it's the file niwa's plugin pre-warm wrote while
provisioning the instance, byte for byte as staging recorded it; one written
or changed since, and any `.mcp.json`, refuses the wake (niwa writes none
into a review instance, so one there is something else's). When a check fails,
or the session is busy or holds for a person, the pass prints one line
saying why and tries again later:

```
niwa watch: deferring continuation of acme/widgets#42: <state>: <reason>
```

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

A review whose session ids weren't captured at staging can't be continued.
Its PR waits until you dismiss the session, and then a later pass stages a
fresh review. If a wake ran but couldn't be confirmed, the review is
halted: watch won't send the prompt again, and tells you to dismiss the
session with `claude rm <short id>`. Once you do, a later pass stages a
fresh review.

## Opening a staged review

Open or resume a staged review with `niwa watch open`, passing the handle
the pass printed:

```
niwa watch open watch_acme_widgets_42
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
attaches nothing.

### When open refuses

Open never attaches to a review it couldn't check. It refuses, leaving the
review as it was, when:

- another niwa command (a watcher pass, a resume, a destroy or a reap) holds
  the review's instance; try again once it finishes,
- the review's continuation halted, which the pass keeps until you dismiss
  the session,
- GitHub can't be read, because you aren't logged in or the network is down.

### Where the check runs

The check runs in your own niwa process, never inside the review session.
With `watch_sandbox` required, the session has no network access at all, so
it couldn't reach GitHub to check anything; nothing in the session takes
part.

### Dismissing a review

When you no longer need a review, dismiss its session in `claude agents` or
with `claude rm <short id>`. The next pass cleans up after it. To dismiss
every staged review at once, see
[Discarding a source's staged reviews](#discarding-a-sources-staged-reviews).

## Listing staged reviews

`niwa watch staged` lists the workspace's staged reviews, the one to look
at first on top:

```
$ niwa watch staged
SOURCE  REQUEST          HANDLE                 STATE  REASON                              OPEN
github  acme/widgets#42  watch_acme_widgets_42  fresh  ready, opened 2026-12-02T09:00:00Z  niwa watch open watch_acme_widgets_42
github  acme/widgets#45  watch_acme_widgets_45  stale  ready, opened 2026-12-03T14:10:00Z  niwa watch open watch_acme_widgets_45
github  acme/api#7       watch_acme_api_7       fresh  draft, opened 2026-12-01T08:00:00Z  niwa watch open watch_acme_api_7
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

The list reads only the staged records in `.niwa/watch/`: it makes no
network call, needs no GitHub token and no installed schedule, and takes no
lock, so it works offline and while a pass is running. With nothing staged
it prints `nothing staged`. `--json` prints the same rows as one
`niwa.watch.staged/v1` document; see
[program results](program-results.md#niwawatchstagedv1).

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

## Discarding a source's staged reviews

`niwa watch discard --source github` removes every staged review from one
source in one action. `github` is the only source today; any other name is
refused with the list of registered sources, and nothing changes.

Discard lists the reviews in the order `niwa watch staged` shows, then asks
once. Answer `yes` to go on; any other answer changes nothing. The list
names each review that holds a review draft and each whose session is
waiting on a person, so you can see what you'd lose before you answer.
`--yes` skips the question, for scripts. Without `--yes` and with no
terminal on standard input, discard refuses and changes nothing.

```
$ niwa watch discard --source github --yes
niwa watch: 2 staged reviews from github, in the order niwa watch staged shows:
  acme/api#12  watch_acme_api_12  ready, opened 2026-12-02T09:00:00Z  (has an unsubmitted review draft)
  acme/api#7   watch_acme_api_7   draft, opened 2026-12-01T08:00:00Z
niwa watch: discarding staged review for acme/api#12 (handle watch_acme_api_12): discarded by niwa watch discard; the removal rule kept its instance
niwa watch: discarding staged review for acme/api#7 (handle watch_acme_api_7): discarded by niwa watch discard
niwa watch: discarded 2 of 2 staged reviews from github
```

For each review, in that order, discard:

1. takes the review instance's lock, so it never races a resume, destroy or
   reap acting on the instance;
2. runs the workspace's pre-removal command (`[session.before_remove]`);
3. stops the review's Claude Code session if it's running, then removes it
   from the agent view with `claude rm`, never with the option that throws
   away unpushed work;
4. destroys the instance and deletes the staged record, as a pass does for
   a review whose session is gone.

Nothing is forced. A review is kept, with its record, and reported with the
reason when another niwa command holds its instance, its record holds no
session id, the pre-removal command refuses it, or Claude Code won't stop or
remove its session; discard goes on to the rest and exits 1 at the end.
Before anything is removed, each record's handle must be a safe handle and
its instance must be one of the workspace's instances, so a hand-edited
record can't point discard at another directory; a record that fails either
is kept and reported too.

Before `claude rm` runs, niwa checks the session's job directory the way
every niwa removal of a Claude Code job does: the jobs directory and the job
directory must be yours, real directories, and not writable by group or
others. A Claude Code daemon running under umask 0002 creates job
directories with mode 775, and the check refuses them. Discard then keeps
the review, says the refusal is niwa's check, not `claude rm`'s, and after
its summary lists every session it left stopped (still listed in
`claude agents`) and one `chmod go-w` command naming each refused directory:

```
niwa watch: kept staged review for acme/api#12 (handle watch_acme_api_12): niwa's check before claude rm refused it: /home/me/.claude/jobs/<session id> is writable by group or others (mode 775)
niwa watch: discarded 1 of 2 staged reviews from github
niwa watch: left stopped, still listed in claude agents: <short id> (acme/api#12)
niwa watch: niwa removes a Claude Code job directory only when neither it nor the jobs root is writable by group or others, and a Claude Code daemon running under umask 0002 creates them that way. If nobody else has written to them, run chmod go-w /home/me/.claude/jobs/<session id> (not recursive) and run niwa watch discard --source github again
```

niwa never changes the mode itself: the check exists so niwa never
recursively removes a directory someone else could have written into, and
clearing the bits first would hide that the directory was open. You know
whether anyone else could have written there; once you've cleared the bits,
the next discard removes the session. `niwa destroy` names the same fix
when the same check stops it.

Discard's removal rule leaves out the review's `pr-clone/` as
[`niwa destroy`](#pruning-and-keeping-staged-reviews) does: niwa fetched it from the
PR with no remote, so its commits would always read as unpushed. Every other
repository and file in the instance is still checked.

When niwa's removal rule keeps an instance, the session is already gone, so
the record is still deleted and the review counts as discarded; the line
says the rule kept its instance, and the instance waits for the normal
lifecycle to reap it. A review draft in the instance is enough for the rule
to keep it, so copy anything you want from the draft before you discard.

A discarded pull request stays recorded at the head it was staged against,
so the next pass doesn't stage it again. Once it gets a new head, a pass
stages it fresh. Discard doesn't read or change the pause: a paused
workspace can still be discarded.

Discard takes the workspace's pass lock, waiting up to 60 seconds for a
running pass; if the pass still runs after that, it exits 1 naming the
pass and removes nothing. With nothing staged from the source it prints
`nothing staged from github` and exits 0.

## Containment: watch_sandbox

`watch_sandbox` in `[global]` is the one containment switch. It decides
whether the review session runs inside the OS no-egress sandbox.

| Value | What a pass does |
|---|---|
| `required` (the default, and what an unset key means) | Applies the OS no-egress sandbox to every review session, and refuses to dispatch when it can't be enforced on this host |
| `off` | Dispatches with no sandbox (the trusted path) |

Any other value stops the pass with `invalid watch_sandbox "<value>" (want
required | off)`.

Set it with `niwa config`, which refuses any other value without touching
the file:

```
niwa config set watch-sandbox off
niwa config unset watch-sandbox      # back to required
```

The sandbox is bubblewrap and socat on Linux and Seatbelt on macOS. When the
sandbox is required and can't be enforced, the pass refuses before creating
anything:

```
niwa watch: refusing to dispatch: watch_sandbox=required but the OS sandbox cannot be enforced here: ...
  run `niwa setup-sandbox` once to enable it, or set watch_sandbox=off (dispatch with no sandbox)
```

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

When the profile doesn't cover the bwrap niwa resolves (another bwrap earlier
on `PATH`, or a profile an older niwa wrote for one bubblewrap version), the
refusal names the profile, the binary it covers and the one niwa resolved.
Run `niwa setup-sandbox` again to update it. Run on a host whose profile
already covers the current bwrap, it says so and changes nothing.

With the sandbox on, a sandboxed review also gets
`--strict-mcp-config`, so fewer MCP servers load. A network request to any
host is refused outright, never asked about: the launch's settings set
`sandbox.network.strictAllowlist`, so Claude Code refuses a host off the
sandbox's (empty) allowlist instead of raising a prompt nobody is there to
answer, and the review's own settings deny `WebFetch` for every domain.
Both postures get these, and a continuation keeps them: before each wake
the pass checks that the options Claude Code saved with the session still
carry `strictAllowlist`.

A sandboxed review staged by an older niwa, whose saved options lack that
setting, can't be continued. Its pass defers it with the `saved-options`
reason every time the PR moves. Dismiss the session with
`claude rm <short id>`; the next pass discards the old review and stages a
fresh one under the new settings.

A write outside the
review instance either asks you for approval in `claude agents` or is
denied outright. The staged line says which. Approval needs Claude Code to
trust the instance, which niwa grants itself when it can.

In both modes the review session carries hooks that refuse the tools that
reach other sessions and the commands that drive sessions (`niwa retask`,
`niwa resume`, `claude --resume`, `claude rm` and others). With
`watch_sandbox = off` those hooks are accident prevention, not a boundary.
[session-message-acceptance.md](session-message-acceptance.md) has the
detail.

## The staged cap: watch_max_staged

`watch_max_staged` in `[global]` caps how many staged review sessions may be
live at once, across runs. A session counts while a Claude Code job is
still rooted in its instance. Dismissing one frees its place on the next
pass.

| Value | Cap |
|---|---|
| unset or `0` | the default, 5 |
| a positive number | that number |
| negative | refused: the pass stops with an error |

A single pass also stages at most 3 fresh reviews, whatever the cap. So a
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

## The daily staging limit: watch_daily_stage_limit

`watch_daily_stage_limit` in `[global]` caps how many new reviews passes
stage in any rolling 24 hours, across every workspace on the host. The cap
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

Each new staging writes its ledger entry before its review session starts
and removes it again if the stage fails, so a crash can only over-count.
Discarding a staged review doesn't touch the ledger: it still counts.
Continuing a review never counts.

When the limit's room is the smaller, the requests left over are held by the
limit, and the pass says when the next place frees (the oldest counted entry
plus 24 hours):

```
niwa watch: staging limit: held 1 new review(s) (limit 2, 2 staged in the last 24 hours); next place frees at 2026-12-15T09:00:00Z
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
- **Its session is live but the review is stale.** The PR was closed or
  merged, you're no longer a requested reviewer, or the head was
  force-pushed off the commit the review started from. The record and its
  instance are kept, with a line naming why, for as long as the session's
  job entry is listed. Dismissing the session is what lets the record go:
  the first pass after its job entry is gone discards it. Watch never
  continues a session whose head was force-pushed or rewound, so the record
  waits for you:

  ```
  niwa watch: kept staged review for acme/widgets#42 (handle watch_acme_widgets_42): PR was force-pushed/rebased off the dispatched head, but its review session is still live; the record is discarded only once that session's job entry is gone, so dismiss the review session with claude rm <short id>
  ```

  A head that only moved forward isn't stale. That's a continuation or a
  fresh review, as above. When GitHub can't say whether the head moved
  forward or was rewritten, the review is kept.
- **Its continuation is halted.** It's kept for as long as its session is
  live, and the line asks you to dismiss it.
- **Another niwa command holds its instance's lock.** A resume, destroy or
  reap is acting on it. It's kept this pass, and the next pass asks again.

A live, fresh review is kept as it is. Every review the pass keeps after
checking it gets the state it found (`fresh`, `stale` or `halted`) and the
pull request's current draft flag and open time written to its record, for
[`niwa watch staged`](#listing-staged-reviews). Watch never discards a review whose
session is still listed, so a pass never stages a second review beside one
you can still open.

To remove a finished review yourself, run `niwa destroy <instance>`. Its
unpushed-work check, which `niwa cleanup` shares, leaves out the review's
`pr-clone/` entirely, commits and uncommitted changes alike: niwa fetched
it from the PR with no remote, so its commits would always read as
unpushed, and what's in it is the PR's, not yours. Every other repository
in the instance is still checked. A `pr-clone/` the check can't read (one
with no work tree, say) still stops the destroy, and a `pr-clone/` in an
instance that isn't a review is checked like any other.

If a stage fails partway, its instance is destroyed and the PR stays
unrecorded, so a later pass tries again. If the removal rule keeps that
instance, the PR is recorded at that head instead and isn't staged again
until the head moves. A launch Claude Code refused is the exception: the
instance is kept or destroyed by the same rule, but the PR stays
unrecorded and a later pass retries it (see
[A refused launch](#a-refused-launch)).
