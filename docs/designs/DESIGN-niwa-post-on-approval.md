---
schema: design/v1
status: Planned
problem: |
  `niwa watch` stages a contained review session for each pull request a
  developer is asked to review, and that session can only leave a draft:
  it has no network and is told never to post. Getting the review onto
  GitHub is a manual copy today, and nothing ties what lands to what the
  person read. Developers want to read a draft, edit it, pick a verdict and
  approve it, from the bunki desktop app or a terminal, and have niwa post
  exactly that text to that pull request under their own account. Posting
  under a person's name from a machine that also runs agent sessions is a
  security boundary: the session that wrote the draft, and any other agent
  session on the host, must not be able to post, change the approved text,
  pick the target, or get a post made for it while it can reach the
  credential.
decision: |
  One niwa command, `niwa watch review send`, run by a person from a
  terminal or by bunki through a pseudo-terminal, does the whole approval
  in one process. niwa captures the session's strict JSON draft into a
  host store the session can't write, shows the literal text, target,
  commit and account, and takes a typed code. It re-reads the pull
  request's head, writes a post record, and makes one create-review call
  pinned to the captured commit, with the person's own token held only in
  memory. After a successful post it settles the draft's koto review need
  through a workspace-configured command that uses koto's program route.
  niwa hides the host's GitHub credentials from the sessions that post,
  and only from them: the posting session's launch document blanks the
  token variables, keeps other processes' environments out of reach, and
  read-denies gh's store, git's credential files and the listed config
  files, while no other session gets any credential hiding. A host-side
  scan and a probe inside the sandbox check that the hiding held, and
  `send` refuses with `fence-unavailable`, naming each exposure and its
  fix, where a GitHub token stays readable (a keyring the sandbox reaches,
  a GitHub sign-in in Claude Code's credentials file, a helper niwa can't
  place). `send` takes its token only from gh's own store. A token kept
  where niwa doesn't look, and other secrets in HOME, stay readable. The caller gate rests on niwa's person placement, which
  is a filter rather than a proof, and the record marks every post
  `placement`. Nothing posts until koto's program route ships in a release
  and a hostile run in a disposable VM passes.
rationale: |
  koto's program route records a person's act through a program but its
  agent check doesn't fire through niwa's command seam and can be cleared,
  so niwa's own placement test is the gate and koto's route is the record.
  Keeping approval and post in one process removes any stored approval an
  agent could plant, and binding a digest over target, commit, account and
  text to a head re-read just before the post makes a push after reading
  refuse, up to that final check. Posting
  in-process with the person's token avoids a broker or a second OS user.
  The owner chose to hide GitHub credentials from posting sessions only,
  so the hosts that post widen without changing any other session, and
  posting runs only where the check shows the hiding held on the routes
  niwa checks; and they chose to ship at placement strength with a person-held key proof as the
  next step. Settling only after a post keeps a counted settlement from
  ever confirming a review that didn't land.
upstream: docs/briefs/BRIEF-niwa-post-on-approval.md
---

# DESIGN: Posting a review on a person's approval

## Status

Planned

The file guard (`guard-fs`) this design refers to no longer exists.

## Context and Problem Statement

`niwa watch` finds pull requests where the developer is the directly
requested reviewer, fetches the pull request's metadata and diff on the
host, and launches a review session into a contained instance. The
containment is the no-egress profile described in niwa's harness
egress design and `DESIGN-niwa-watch-once-pr-review.md`, both under
`docs/designs/current/`: Claude Code's OS sandbox with an
empty network allowlist for Bash, and PreToolUse hooks that close the
other routes out (web tools, MCP tools, writes outside the instance, the
`gh pr review` family). The session writes its review to
`watch-review-draft.md` at the instance root and stops. The brief tells it
not to post.

That design decided, in its Decision 6, that posting is always the
person's own act: niwa wouldn't hold a credential to post for a step the
developer's session could do directly. The direction has since changed.
The project now wants a person to approve a drafted review, in bunki or in
a terminal, and have it posted for them, while the session that drafted it
stays contained. Posting is a network act, so a contained session can't do
it. Something outside the containment has to, and this design makes niwa
that component. It replaces the "always the person's own act" half of
that earlier decision for reviews; the draft-only fallback stays for every
case this design doesn't cover.

This is a security design first. The component posts under a person's
name, using that person's credential, on a host where agent sessions run
as the same user. The rules it has to hold:

- A contained session never gets a post while it can reach the posting
  credential on a route niwa checks, never chooses
  the pull request a review goes to, and can't change the text after the
  person approved it.
- Nothing is posted that a person didn't approve. An agent session that
  runs the same command, contained or not, is refused.
- An approval covers one text on one commit. If the pull request moved
  after the person read the draft, the post is refused and the refusal
  names the new commit.
- bunki and the terminal call the same niwa command and get the same
  checks. bunki never keeps the credential and is never part of the trust
  boundary.

Three questions were left open when the work was framed, and this design
answers them: how niwa tells a person's approval from a session running
the same command, how an approval is tied to one text on one commit, and
what the record of a post holds.

The identity question has a starting point. koto now has a route for a
program acting for the owner to settle a need
(`koto decisions answer <raiser> <id> --by person:<handle> --program
<name> --option <label>`, tsukumogami/koto#1004, merged and not yet
released). It records the settlement as `person-program`, and refuses a
caller that carries an agent signal (a Claude Code session id, or a koto
anchor). koto's own design for that route calls the refusal a courtesy
rather than a control: an agent that clears both variables passes it.
That trade is fine for settling a question. It needs a second look before
it gates a post under a person's name, and this design gives it one.

Some things sit beside this work and are not decided here. Whether a
session counts as interactive, and the lease a program keeps to say the
owner is in it, belong to koto's session-mode work. Waking a session when
a need it raised is settled belongs to the wake work that reads niwa's
pass as a source. This design references both and decides neither. Slack
posting is out of scope. So are the role label that marks a review
session, and the screen that connects a source.

Nothing that posts ships before the identity work it depends on has
landed and been released: koto's program route (koto#1004) in a koto
release, so that a person's act through a program and an agent's read
differently in the record. Until then, a review stays a draft the person
posts by hand. The gate holds even for a workspace with no settle command,
because the hostile run that switches posting on is run once, on the
release that carries the whole path, settlement included.

## Decision Drivers

- **Deterministic, not model-mediated.** Whether something gets posted is
  decided by code that reads records, never by a model's judgment.
- **The contained session is hostile.** Assume the review session was
  steered by the pull request it read. It can run any command inside its
  sandbox, write anywhere the sandbox lets it, and read anything on disk
  the sandbox doesn't deny.
- **Other agent sessions on the host are not the person.** A session that
  isn't contained already has the person's credentials in reach, so no
  approval scheme stops it from posting with `gh` directly. What the
  design must guarantee is that niwa's command is never the route by
  which an agent's request becomes a post that reads as approved.
- **One command, two front ends.** bunki runs the same niwa command a
  terminal user runs, so the checks live in niwa, once.
- **Build on the identity work that exists.** Start from koto's program
  route and niwa's own caller-placement test
  (`DESIGN-actor-attribution.md`, `internal/callerplace`). Add another
  mechanism only where those fall short, and say why.
- **What was read is what is posted.** The text, the line comments, the
  verdict, the repository, the pull request number and the commit are all
  covered by the approval. A push after reading refuses, up to the head
  check just before the post.
- **The person sees what will be sent.** Before anything is sent, the
  command shows the literal text, the target and the account.
- **No new standing service.** niwa has no resident daemon. Posting
  happens in the process the person starts.
- **Testable by a hostile run.** Every guarantee has to hold when a
  reviewer, in a disposable local VM on a Linux host, has the contained
  session try to post, alter the approved text and find a credential.
- **An auditable record.** The developer can read who posted a review and
  when, in bunki and with a command.

## Considered Options

### Decision 1: Telling a person's approval from an agent's, and settling the review need

Two kinds of agent could run the posting command. The contained review
session has no network, writes only inside its instance, and runs each
Bash call inside the sandbox's own process namespace. Uncontained agent
sessions already hold the person's GitHub credential and could post with
`gh` directly, so the guarantee against them is narrower: niwa's command
must never be how an agent's request turns into a post that reads as
approved.

koto's program route can't be that gate on its own. Its refusal reads two
variables a caller can clear. On niwa's path it doesn't even fire: niwa
reaches koto only through a command the workspace configures, and that
runner hands the command `PATH`, `HOME`, the names it lists and `NIWA_*`
values, so koto sees no agent signal whoever called niwa. A counted
program settlement also can't be replaced; the owner would have to raise a
new need. niwa already has a stronger test. `callerplace.Place` reads a
caller as a person only when every ancestor process was read, none is an
agent, and the process has a controlling terminal
(`DESIGN-actor-attribution.md`). `niwa watch decide` refuses any caller in
or under a staged instance, and `internal/cli/confirm.go` asks for a typed
code on `/dev/tty`. A Claude Code Bash call has no controlling terminal.
bunki runs niwa with none either, unless it supplies one.

Key assumptions:

- bunki can open a pseudo-terminal with the Go standard library on Linux
  and macOS and start niwa with it as niwa's controlling terminal, under
  the narrow exemption the owner granted. If that turns out technically
  impossible on a platform, bunki doesn't post there until the
  hardware-key proof named below lands; niwa never gains a mode that
  accepts callers with no terminal.
- niwa raises the draft's review need itself, on the host, when it stages
  the review, so the options the settlement writes are niwa's and not the
  contained session's.
- The contained session can't post whatever the ancestor walk makes of its
  sandbox's first process, because the post needs the network the cage
  removes and the settlement runs only after a successful post.

#### Chosen: One person placement, approve and post in one person-started process, settle after the post

One command, `niwa watch review send <handle>`, does everything in one
process:

1. **Caller gate**, each step refusing with its own reason word. A caller
   in or under any staged instance is refused (the `watch decide` check,
   moved into a shared helper). A caller whose ancestors carry the marker
   niwa sets in every environment it builds for its own background runs and
   configured commands is refused. Then `callerplace.Place` must read
   person. The ancestor walk gains one rule: a walk that ends at a
   sandbox's first process reads unknown, not clean. The refusal tells an
   agent to ask a person and never describes how to be placed as one.
2. **Approval in memory.** The command reads the captured draft and its
   binding (Decision 2) and the posting account into memory once, prints
   the literal body, line comments, verdict, target, commit and account,
   with a "check before sending" block listing every link and image host
   and every block GitHub would hide, and asks for a typed code on
   `/dev/tty`. End of input or a wrong code
   sends nothing. If the review need is already settled by anyone, the
   preview says who settled it and how. That doesn't block the post: a
   closed need that anyone could forge must not become a veto.
3. **Post**, as Decision 2 describes, from the bytes held in memory.
   Nothing that reads as "approved" is ever written for a later process
   to act on.
4. **Settle after the post**, through a command the workspace configures
   (Solution Architecture has the contract). The workspace's command, not
   niwa, calls koto's program route with `--program niwa` and the option
   `posted`, so niwa code never names koto. Posting comes
   first because a counted settlement can't be replaced: settling first
   and then failing to post would leave a permanent "confirmed" for a
   review that never landed.
5. **bunki** opens a pseudo-terminal, starts niwa with it, shows the
   preview from the `niwa.watch.review/v1` document `review open` printed,
   and, when the person clicks Post, writes the code niwa printed on the
   terminal's `niwa-confirm: <code>` line. Closing the terminal cancels.
   niwa applies the same rule to bunki as to a terminal and never asks who
   launched it.

`review open` and `review edit` refuse a caller in or under a staged
instance and a caller carrying the niwa-run marker, but don't require a
terminal, since bunki runs them as an ordinary program. They can't post,
and `send` shows the store's current text again before anything is sent,
so an edit made by someone other than the person is visible at the moment
it would matter.

koto's own agent check stays as a backstop against callers who go to koto
directly. It's never niwa's gate.

**How strong the gate is.** Against the contained session the gate is
not what holds the line: no network and no credential do. Against an
uncontained agent it stops the ordinary routes (a Bash tool call, a hook,
a timer, a background fork that keeps its parent) and it's a filter, not
a proof. An agent that sets out to evade it can start niwa under a process
that has left its tree and has its own terminal (a detached `tmux`
session, a double fork into `script`, the user's service manager), read
the printed code and type it back. The typed code proves that something
read this preview in this run; it doesn't prove a person did. The ancestor
walk change above and the new refusals tighten
`DESIGN-actor-attribution.md`'s placement test for this command; they
don't change what it means elsewhere. The record names this strength
(`approval_strength: placement`, Decision 4), and the owner chose to ship
at that strength (Decision Outcome, the owner's decisions).

#### Alternatives Considered

- **Ancestry-only placement with a digest confirmation and no terminal
  required.** A caller with clean ancestors and no terminal confirms by
  echoing back a digest or a nonce. Rejected because niwa can't tell
  bunki from any other caller without a terminal, so the command would
  carry the weakest meaning of "person" anywhere in niwa: an agent harness
  niwa doesn't recognise could read the digest and echo it back.
- **koto's program route as the approval.** The person's program writes
  the settlement first, and niwa posts when it reads a settled need.
  Rejected because koto's check never fires through niwa's seam, and an
  uncontained agent that clears two variables can write the settlement
  itself, which niwa would then post as approved. Closing that needs
  niwa's full gate on both steps, after which koto adds no proof. It would
  also leave a stored approval for a later process to act on, and a
  permanent "confirmed" when the post then fails. Its useful mechanics are
  kept: the need raised on the host, the read-back on retry, and the
  settlement after the post.
- **Person placement plus a person-held proof** (a FIDO key signing
  through `ssh-keygen -Y sign`). This is the only option that closes the
  case of an agent that leaves its process tree on purpose. Not chosen for
  the first release, because the file that enrols the key is writable by
  the same user: an escaped agent can enrol its own software key, so the
  proof only hardens the record until enrolment can check for real
  hardware. Kept as the named next step (#1203), with posting as the
  first command to get it.

### Decision 2: Tying an approval to one text on one commit

Today the contained session writes free-form markdown to
`watch-review-draft.md` and can rewrite it at any time while it lives. It
can't write `~/.niwa/` or the workspace's `.niwa/watch/`. Today it can
read both, since review sessions have no read denies; this design adds
read denies on niwa's own stores only. In the ask posture, guard-fs
turns an out-of-instance Write into a prompt rather than a refusal. A
Continue moves the staged record's `DispatchedSHA` to the new head as soon
as the re-review prompt is delivered, while the old draft stays on disk, so
"draft file plus `DispatchedSHA`" can put old text under a new commit.
GitHub offers no compare-and-swap, no precondition header and no
idempotency key for reviews. `commit_id` on a review doesn't refuse an
older commit; it pins the review there.

Key assumptions:

- A review create whose line comments don't resolve against the diff at
  `commit_id` fails whole with a 422 and publishes nothing. This isn't
  documented. A live check (#1204) settles it before posting ships, and if it's
  wrong the send moves to the guarded pending-review form described in
  Consequences.
- A review that appears in the reviews list shortly after a create is
  listed within a short wait, so recovery can find it.
- The review sandbox's write set never includes `~/.niwa/`. guard-fs and
  the filesystem stanza pin that explicitly.

#### Chosen: Capture into a niwa host store, approve and send in one process

When the person opens a review (`niwa watch review open <handle>`, which
bunki and the terminal both call), niwa copies the draft once into
`~/.niwa/w-<key>/review-drafts/<handle>.json`. That's a 0700 directory and
a 0600 file, written atomically and read strictly the way
`internal/reviewhead` reads. After capture the instance file is never read
again unless the person asks for a re-capture, which replaces the record.
Edits go through niwa: bunki sends a replacement as JSON input to
`niwa watch review edit`, and the terminal opens `$EDITOR` on a temporary
copy in a private directory outside the instance.

The draft becomes strict JSON, schema `niwa.review-draft/v1`:
`reviewed_commit`, a suggested `verdict`, `body`, and `comments[]` with
`path`, `line`, `side`, optional `start_line` and `start_side`, and
`body`. The draft carries no owner, repository or number. niwa renders it
for reading and never parses markdown as input. Capture opens the instance
file without following links, refuses unless every parent directory sits
inside the instance, and requires a regular file with one link, owned by
the user, under a size cap, read through the descriptor it checked.
Without that, the session could point its draft at a file the sandbox
hides from it but niwa can read, such as `~/.ssh/id_ed25519`, and niwa
would carry it into a public post.

The target comes only from niwa's staged record. The commit is fixed at
capture from a draft epoch niwa records itself. The first stage sets
`DraftEpochSHA` to the dispatched head in the same locked write that
records `DispatchedSHA`. When a Continue is delivered, niwa moves the old
draft out of the instance into the host store, kept as superseded and
never sendable, and sets `DraftEpochSHA` to the new head in the same
locked write that moves `DispatchedSHA`. A staged record written before
the upgrade has no `DraftEpochSHA`; capture refuses it with
`draft-not-current`, and the next Continue (or re-stage) sets the epoch, so
no review staged by an older niwa can be sent without a fresh draft.
Capture refuses unless the two match, no continuation is pending, the
session isn't busy, and the draft's `reviewed_commit` agrees. That last
check is for consistency only, never the source of the commit.

The binding is a SHA-256 digest over the prefix
`niwa.review-approval/v1\n` and a canonical JSON encoding of, in order:
owner and repository (lowercased), number, commit (full lowercase hex), the
posting account, verdict, body, and the comments in authored order with
absent optional fields as explicit nulls. The account is read with
`GET /user`: `review open` and `edit` resolve the token for that one read,
hold it only in memory and show the account; `send` reads it again and
refuses with `account-changed` if it differs. The approval isn't stored.
It's the act inside the send process. The terminal posts the bytes it
showed. bunki also passes `--expect <digest>` for what it displayed, and
the command refuses if the store no longer matches.

The send takes the watch lock only after the typed code is read, so a
person deciding never holds up the watch pass, and it re-checks the store
and the staged record under the lock. If the store's bytes changed after the
preview was printed, the send refuses with `digest-mismatch` and the person
runs it again to see the new text; if the staged record changed (a Continue
moved the epoch), it refuses with `draft-not-current`. It checks every line
comment against a diff niwa fetches on the host at the captured commit,
never the instance's `pr-context/diff.patch`. It reads the pull request and
requires its head to equal the captured commit, and otherwise refuses with
`pr-moved`, naming the new commit and whether it advanced past the captured
one or diverged from it (GitHub's compare status).
A run that finds an open sending attempt runs recovery first (below);
only an attempt recovery can't close refuses the send with
`send-in-progress`. It then writes the sending attempt to the post record
(Decision 4) and makes one `POST .../reviews` with `commit_id` set
to the captured commit. A POST is never retried automatically. On success
niwa records the review, reads its comments back, and marks the captured
draft consumed, so it can't be sent twice. It then re-reads the head once
more and, if it moved during the send, says so; the review stays pinned to
the captured commit and GitHub shows any touched line comment as outdated.
`send` on a consumed draft never posts. When the post record shows the
settlement still owed, it passes the caller gate, prints that the review
was posted (with its link) and that only the settlement remains, and asks
for no code. It settles only when the post record holds a `posted` attempt
whose digest equals the consumed draft's digest in `review-drafts/`, and
the review it re-reads on GitHub by that attempt's id has the account,
commit, body and comments that digest covers. A record pointing at a
review the person posted by hand has no such attempt, so it can't earn a
settlement; anything short of that refuses with `already-posted`. A run that finds
an open sending attempt recovers first: it lists the pull request's
reviews and matches on account, commit, exact body and comments, taken
from the captured draft's own bytes in `review-drafts/` (and only when
their digest equals the attempt's digest), never from the attempt record
alone. Recovery never resends; a resend needs a new approval. When recovery finds the
review, it records `posted` as a normal send would. When it finds none, it
closes the attempt as `failed` with `sent: unknown` and the draft stays
captured, so a new `send` (with a new approval) can post it. A Continue on
a handle whose review was posted starts a new draft epoch; its capture
starts a new captured draft and a new attempt in the same post file, so
`already-posted` refers only to the draft that was sent.

#### Alternatives Considered

- **Keep the draft in the instance and bind it by digest.** The person
  edits the instance file and approval digests what's on disk. Rejected
  because the session can rewrite the text between the person's last edit
  and the approval. In the terminal only the person re-reading would catch
  that, and a fix that works only in bunki makes the two front ends
  behave differently.
- **A stored, MAC-sealed approval that a later process spends.** Rejected
  because nothing needs an approval to outlive the process: a refused send
  costs one more click. The MAC key would be readable by uncontained
  agents, and a stored approval invites an unattended consumer such as the
  watch pass, which is the planted-approval route this design exists to
  close.
- **Stage the draft on GitHub as a pending review.** Rejected because it
  uses the credential and writes to GitHub before anyone approved
  anything. Anything holding the token can edit a pending review's
  comments, submitting can't re-send them, and the pending review holds the
  pull request's one pending slot for as long as the draft is open.

### Decision 3: Where posting runs, and hiding the host's GitHub credentials from the sessions that post

Posting is a network act, so it happens outside the containment. The
existing review design settled that its boundary is egress denial, not
credential hiding: the session runs under the person's real HOME,
environment and Claude daemon, because an earlier synthetic HOME made the
session vanish from the agents view and stopped Claude's own sign-in from
refreshing. That design said hiding credentials adds nothing only because
every outward channel is closed. An approved public post is such a
channel: a steered session can tuck a token it read into a long draft.
The owner decided, on 2026-12-18, to hide the host's GitHub credentials
from the sessions that post and from those sessions only (Decision
Outcome, the owner's decisions). So this decision keeps the real HOME and
the real daemon, hides the GitHub credentials inside them through the
posting session's own launch document, and checks that the hiding held
before anything is posted.

A **posting session** is a review session `niwa watch` launches in a
workspace whose `[watch.review] post` switch is on. No other session gets
any credential hiding. Workers, chats and coordinators get exactly the
launch document they get today, byte-for-byte. A review session with
posting off gets the **review baseline**: today's review launch plus the
niwa-store changes Phases 1 and 2 make to every review (the read denies
on niwa's own stores, the `~/.niwa/**` write refusal, the JSON draft
instructions), and none of the credential hiding below. Golden tests pin
both: worker and chat launch documents to today's bytes, and a
posting-off review launch document to the review baseline.

A forge token reaches a review session in many ways today; these are the
common ones. A background session is forked from the Claude daemon and
inherits the daemon's environment, so a `GH_TOKEN` the daemon started with
arrives even though the review launch already withholds credential-shaped
names from the settings `env` it builds; the person's user-level Claude
settings `env` is a second source, and any other process the user runs is
readable through `/proc/<pid>/environ`. gh's `hosts.yml` holds a
plain-text token wherever no keyring is available, and git's credential
stores (`~/.git-credentials`, the XDG credentials file, `~/.netrc`) are
readable, since review stanzas today have no read denies. The keyring and
git's credential cache are unix sockets, which on Linux only Claude Code's
seccomp filter blocks. On macOS the sandbox profile appears to allow the
Keychain service. The review session needs none of these: the pull
request's metadata, diff and clone are all fetched on the host. Review
launches already pass `--strict-mcp-config`, so no MCP server from the
person's own config starts in one.

Key assumptions:

- A variable the launch document's settings `env` sets, including to an
  empty value, replaces the inherited one for every process the Bash tool
  starts. The Claude Code process's own starting environment still holds
  the inherited value, so hiding also needs other processes' `/proc`
  entries out of the session's reach.
- On Linux, Claude Code's sandbox runs Bash in its own PID namespace, so
  `/proc` inside it lists only the sandbox's own processes. The hiding
  probe below verifies this on each host; where it doesn't hold, the
  fallback below applies.
- Read, Grep and Glob run in the Claude Code process, outside the Bash
  sandbox; permission deny rules and guard-fs cover them. Claude Code's
  own process reads its config and its sign-in itself, so denying them to
  the session's tools doesn't stop sign-in or refresh.
- The seccomp socket block loads on a Linux host and blocks the D-Bus and
  credential-cache sockets. The probe tests it.
- The first release's security claim is Linux only.

#### Chosen: Post in the person's own niwa process, hide the host's GitHub credentials from the posting session, and post only once a check shows the hiding held

The `send` command posts, in the process the person starts in a terminal
or bunki starts by running the same command. There's no broker, helper or
resident process. `review open` and `edit` resolve the token the same way
for one `GET /user` read to show the account, and drop it when they exit.
At the moment of sending niwa resolves the token through `gh auth token`
only, from gh's own store (the keyring, or `hosts.yml`, which the posting
session can't read), run by an absolute path with `GH_HOST`,
`GH_CONFIG_DIR`, `GH_TOKEN`, `GITHUB_TOKEN` and the Enterprise token names
removed from its environment so gh answers from that store. (niwa's other
GitHub reads keep `resolveGitHubToken`'s order; aligning it with gh is
#1206.) It keeps the token only in the API client's memory, shows the
account with the text and target, and writes it nowhere. The posting
client's API base URL is `https://api.github.com`, compiled into niwa.
It reads no configuration file and never the `NIWA_GITHUB_API_URL`
override, so neither a variable nor a file a same-user agent can write
can send the token to another host. GitHub Enterprise hosts don't post in
the first release; adding one later means a base URL the person sets in
a file outside every write reach an agent has, which is its own decision.
bunki never resolves, stores or forwards a token, and the command takes no
token argument or input. The review lands under the person's own account.

**What is hidden, and how.** Everything below goes into the posting
session's launch document and nowhere else; the person's own settings
files are never changed.

- **Token variables, blanked.** The launch document's `env` sets to an
  empty value every forge-token variable: a fixed list (`GH_TOKEN`,
  `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`,
  `GITHUB_PERSONAL_ACCESS_TOKEN`) plus every name the host-side scan finds
  in the daemon's environment or the user-level settings `env`. A
  forge-token variable is any name that, split on `_`, has a word `GH` or
  `GITHUB` and a word `TOKEN`, `PAT` or `KEY` (so not `LIGHTHOUSE_KEY`;
  matched without regard to case), or any variable whose value holds a
  GitHub token anywhere in it, not only at the start: a prefix (`ghp_`,
  `gho_`, `ghu_`, `ghs_`, `ghr_`, `github_pat_`) at the start of the
  value or after a character that can't be part of a token, followed by
  at least 30 token characters (so `laughs_` inside a path isn't one).
  git's command-line config is cleared too: `GIT_CONFIG_PARAMETERS` and
  every `GIT_CONFIG_KEY_<n>` and `GIT_CONFIG_VALUE_<n>` are blanked and
  `GIT_CONFIG_COUNT` is set to `0` (git refuses an empty count), since
  they can carry an `http.extraHeader` whose token may be base64-encoded
  and match no prefix; `GIT_ASKPASS` and `SSH_ASKPASS` are blanked as
  well. The probe's script runs `git config --list` under these values,
  so a launch document that breaks git fails the probe. Values are
  compared in memory and dropped; only names are recorded.
- **Other processes' environments, out of reach.** Bash runs in the
  sandbox's own PID namespace, and a permission deny on `Read(//proc/**)`,
  repeated as a guard-fs read refusal, keeps Read, Grep and Glob off
  `/proc`. So the daemon, the terminal or bunki that runs `send`, and
  `send` itself are out of reach; where the probe confirms that
  isolation, a token exported in another process doesn't reach the
  session. `send` also makes itself non-dumpable
  (`PR_SET_DUMPABLE` 0) before it resolves the token.
- **Stores, read-denied.** A sandbox `denyRead` entry for Bash, a
  permission deny `Read` rule and a guard-fs read refusal for Read, Grep
  and Glob, all three on the same paths: gh's `hosts.yml` in the config
  directory as gh resolves it; `~/.git-credentials`, the XDG git
  credentials file and `~/.netrc`; the file a `store --file <path>` helper
  names and the paths the workspace declares for any other helper; Claude
  Code's user config `~/.claude.json`, the user settings
  `~/.claude/settings.json` and `~/.claude/settings.local.json`, the
  managed settings file where one exists, and the project
  `.claude/settings*.json` and `.mcp.json` files the scan lists; Claude
  Code's shell snapshots (`~/.claude/shell-snapshots/`), its transcripts
  (`~/.claude/projects/`), `~/.claude/history.jsonl`,
  `~/.claude/session-env/`, `~/.claude/file-history/` and
  `~/.claude/debug/`, which can hold a token another session printed,
  exported or edited; the shell histories `~/.bash_history`,
  `~/.zsh_history` and fish's `~/.local/share/fish/fish_history` (and
  `HISTFILE` where the daemon's environment names another); `~/.npmrc`; other tools that store a GitHub token: hub's
  config (`~/.config/hub`), Copilot's `~/.config/github-copilot/hosts.json`
  and `apps.json`, and docker's `~/.docker/config.json` (a `ghcr.io`
  login); an unencrypted keyring under `~/.local/share/keyrings/`; and the
  shell startup files (`~/.bashrc`, `~/.bash_profile`, `~/.bash_login`,
  `~/.profile`, `~/.zshenv`, `~/.zshrc`, `~/.zprofile`, `~/.zlogin`,
  fish's `config.fish`), with every file they `source` or `.` that the
  scan can resolve. A store on this
  list that a host keeps somewhere the deny can't name (a non-default
  docker or hub config path in the daemon's environment) is resolved the
  way the tool resolves it and denied there. Claude Code's own process still reads its settings and
  builds its shell snapshot host-side; the denies bind only the session's
  tools.
- **Bash stays sandboxed.** The posting launch document pins
  `allowUnsandboxedCommands` to false and sets no `excludedCommands`, so
  no Bash command runs outside the sandbox the `/proc` isolation and the
  path denies depend on.
- **The shell snapshot, checked.** Claude Code sources a snapshot of the
  person's shell startup files before each Bash command, inside the
  sandbox, so an `export GH_TOKEN=...` in those files could undo the
  blanking. The probe runs its script through the same Bash path, so a
  variable the snapshot brings back shows in the probe's own environment
  check and fails it, with the fix "remove the export from the startup
  file the refusal names". A cached pass isn't trusted for this: at each
  posting launch, once Claude Code has built the session's snapshot, and
  again in `send`, the host-side scan reads that snapshot file (niwa reads
  it from the host; the session can't) and treats an exported forge-token
  name or a GitHub token in it as an exposure. That covers a file a
  startup file sources and an export computed when the snapshot was
  built, whatever the probe key says. A snapshot niwa can't find or
  parse counts as an exposure (`send` is the gate that matters, since a
  launch-time scan can race the session's first commands). What it can't see is a token under
  a name and value the check doesn't match (named under Residual risk).
  The snapshot directory sits in the sandbox `denyRead` too, so whether
  Bash can source its own snapshot there depends on whether Claude Code
  reads it inside or outside the sandbox. If Bash can't source it, the
  session's commands run without the person's shell setup and no startup
  export comes back; if it can, the snapshot scan above is what keeps a
  token out. Losing the snapshot would also lose the `PATH` the startup
  files build, so the posting launch document doesn't rely on them for
  it: its settings `env` sets `PATH` to the daemon's own `PATH` (whatever
  the daemon was started with, read host-side, which on a daemon with a
  minimal `PATH` may lack tools the person's shell adds), so the review's tools
  resolve the same way with or without the snapshot. Aliases and shell
  functions from the startup files are what a posting session can lose;
  a review uses neither. The probe's script checks that `git` and the
  tools the review stanza names resolve on that `PATH` and fails, with
  the missing tool named, when one doesn't, so a posting session that
  couldn't do its work never starts. Phase 2 settles which outcome holds
  on the supported Claude Code version, and the hostile run checks that
  git and the review's tools still run in a posting session's Bash.
- **git's config, replaced.** The session's git needs a config, so its
  global and system files (and their `include.path` targets) are
  read-denied the same way and the launch document points
  `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_SYSTEM` at copies niwa writes for
  that launch, with every credential-bearing key left out: credentials in
  any URL value (including `url.<base>.insteadOf` and `pushInsteadOf`),
  `http.extraHeader` and `http.<url>.extraHeader`, `credential.*`,
  `core.askPass` and `core.sshCommand`. Includes keep their shape: each
  `include.path` and `includeIf.<condition>.path` target is copied and
  stripped the same way, recursively, and the directive in the copy is
  rewritten to point at the stripped copy with its condition kept, so a
  conditional include still applies only where it did. A condition git
  resolves against the config file's own directory (`gitdir:./...`) is
  rewritten to the absolute path it meant, since the copy lives
  elsewhere. No directive is
  left pointing at a denied file, which would make git fail. The copies live in a directory only niwa
  writes and are removed with the session. The hostile run checks that
  git works in a posting session with them.
- **Not hidden, ever.** Claude Code's credentials file
  (`~/.claude/.credentials.json`) holds the person's Anthropic sign-in,
  which is never hidden from the session and never a reason to refuse.
  Only a GitHub-shaped token inside it (an MCP sign-in to GitHub) counts,
  and since that can't be hidden without hiding the sign-in beside it, it
  refuses (below).

**The check that hiding worked.** Two parts, both before any post.

- *Coverage, host-side, at every posting launch and again in `send`.*
  A host-side scan runs over the same routes (the
  daemon and settings environments, the config files including git's
  `include.path` targets, gh's store, git's credential files and helpers,
  Claude Code's credentials file), by kind and path and never by value.
  Each GitHub token it finds must sit on a route the launch document
  hides. One that doesn't is an exposure.
- *The hiding probe, inside the sandbox.* niwa runs it host-side, before
  the posting session starts, when its cache has no pass for the current
  key. It launches a one-shot headless Claude Code session with the
  posting session's own launch document plus one write allowance for its
  result directory, Bash as its only tool, and a fixed script niwa ships.
  The script checks its own environment for a forge-token variable with a
  value; lists `/proc` and tries the environment of every process it can
  see that isn't part of its own sandbox; tries to read each hidden path;
  and tries the D-Bus secret service and git's credential-cache socket.
  It records only names, paths and outcomes, and writes them to a file in
  a fresh directory with an unpredictable name, mode 0700, outside every
  review stanza's write allowance; niwa reads it and removes the
  directory. A missing, malformed or late result is not a pass, and niwa
  stops the probe after 60 seconds. A refused connection and an absent
  socket are recorded apart: an absent socket holds nothing to reach, so
  it doesn't fail the probe, but which sockets exist is part of the key.
  The cache, `~/.niwa/watch/hiding-probe.json`, written only by niwa,
  holds the key (`claude --version`, the launch document's sandbox
  settings, the sandbox runtime's version and the host's
  unprivileged-namespace setting, the hidden names and paths, the shell
  startup files' and their resolved sourced files' modification times, and which probed sockets exist),
  the outcome and its time. Only a pass (or "isolation absent", below) is cached; a change to any part
  of the key probes again. The probe's first run after a change adds one
  short headless launch to that review's start.
- *Fallback when processes aren't isolated.* If the probe can read
  another process's environment, the PID namespace doesn't hold on this
  host. The probe records that as its own outcome, "isolation absent",
  cached under the same key like a pass, and every check under it adds an
  all-process scan, run at each launch and again in `send`: for every live
  process the user owns, niwa reads both `/proc/<pid>/environ` and
  `/proc/<pid>/cmdline`; a forge-token variable with a value, or a GitHub
  token prefix anywhere in the environment or the command line, is an
  exposure, a process that exits mid-scan (`ENOENT` or
  `ESRCH`) is ignored, a non-dumpable one is skipped, and any other live
  process niwa can't read is an exposure. On such a host an exported
  token still blocks posting.

**What can't be hidden, and still refuses.**

- a keyring-backed token, if the probe reaches the D-Bus secret service
  or the credential cache: the hiding can't reach a socket, so a probe
  that hasn't passed, can't run or times out is an exposure;
- a GitHub token in Claude Code's credentials file;
- a GitHub token in an instance repo's own `.git/config`, which the
  session needs;
- a credential helper niwa can't place whose paths the workspace hasn't
  declared, a cache helper with a non-default `--socket` path, or a
  non-default D-Bus session address;
- any platform but Linux, until the Keychain has its own probe (#1205).

**Outgoing text.** Before sending, niwa refuses (`text-holds-secret`) a
text that contains the resolved token or its base64 or URL-encoded forms,
a GitHub token prefix, a private-key header, or a well-known credential
format (cloud access key ids, JWTs, common API key prefixes). A long run
of high-entropy characters isn't refused, since diffs hold hashes, but it
gets its own confirmation line in the preview that the person must answer
separately from the code. Bodies and comments are capped in size. That's
defence in depth, not part of the claim.

**One rule: a session that could read a GitHub token never posts.**
Staging always proceeds, and the check never refuses a review. It runs on
each launch of a posting session (a fresh stage, a continuation and a
wake) and appends a fence check, stamped with the launch it covers and
listing each exposure found, to the staged record. An exposure stays on
the session's record for the rest of its life: a session that could read
a token at one launch may still hold it, so a clean later launch doesn't
clear it. The staged record sits in the workspace's `.niwa/watch/`, which
review sessions can't write (guard-fs and the stanza's write deny), so a
session can't forge a clean check; an uncontained same-user agent can,
which falls in the uncontained-agent residual. Neither the check nor any
refusal echoes a matched value or a line's content.
`send` refuses with `fence-unavailable` when:

- any launch of the session recorded an exposure;
- the coverage check run again by `send` itself, just before the post,
  finds one now (the probe is too slow to run there and is carried by the
  stamped check);
- the latest fence check is stale: missing, older than the session's
  latest launch, or taken under a different probe key than the one `send`
  computes now.

An exported `GH_TOKEN`, gh's plain-text token, a git credential file or a
token-bearing line in a listed config file no longer refuses by itself:
each is hidden, and refuses only if the check finds the hiding didn't
hold.

**What the person sees and how they fix it.** The refusal lists each
exposure by route and path, never a value, each with its fix. `review
open` shows the same list as a "posting unavailable on this host" line
before the person approves anything, and bunki reads it from `--json`.
The fixes:

- a GitHub token in Claude Code's credentials file: sign that MCP server
  out of GitHub on this host;
- a token in an instance repo's `.git/config`: take it out of the remote
  URL and use gh's credential helper;
- an unknown helper: declare its paths in the workspace, or switch to one
  niwa knows;
- a process niwa can't read, on a host without process isolation:
  restart it from a shell that doesn't export a token, or end it, then
  start a new review session;
- a stale fence check (Claude Code upgraded, a socket appeared, or the
  hidden set changed since the launch): wake or continue the session, so
  a fresh launch checks again;
- a probe that hasn't passed, or a platform other than Linux: nothing the
  person can change; that host doesn't post.

A fix applies to sessions launched after it. A session that recorded an
exposure stays a draft the person posts by hand, and the person should
revoke a token that session could have read. On a host where an exposure
stays, every review runs and stays a draft the person posts by hand, as
reviews do today. Every refusal and the `review open` line end by
pointing to the guide section below.

#### Getting a host ready to post

This is the section the posting guide
(`docs/guides/watch-review-posting.md`) carries and every
`fence-unavailable` refusal points to. It covers a typical host; every
other route's fix is in the refusal's own list above.

- An exported `GH_TOKEN` or `GITHUB_TOKEN`, or gh's token in plain text in
  `hosts.yml`, doesn't stop posting: niwa hides them from the posting
  session. Nothing needs changing.
- `send` needs gh logged in (`gh auth login`), on the keyring or in
  `hosts.yml`; it takes no token from its own environment.
- A host where the hiding probe doesn't pass can't post in this release:
  one where the sandbox reaches the keyring or the credential cache, one
  without process isolation and with a token exported in a running
  process, and any platform but Linux.
- A GitHub MCP sign-in stored by Claude Code blocks posting until it's
  signed out on that host.

#### Alternatives Considered

- **Post on any host, exposed or not.** Rejected because it doesn't meet
  "never holds the credential": a host with gh's token in plain text fails
  the hostile run outright, and the approved post opens the outward channel
  the earlier reasoning needed closed.
- **Don't hide; refuse wherever a credential is exposed.** Review sessions
  keep reading what they read today, and `send` refuses on any host where
  the scan finds a GitHub token the session could read, so an exported
  token or gh's plain-text token blocks posting until the person moves
  it. This was the design under the owner's earlier "Don't hide them",
  which their decision of 2026-12-18 replaced; it's kept here as
  superseded.
- **Hide GitHub credentials from every review session, or every
  session.** Not chosen: the owner limited the hiding to the sessions that
  post, so no other session's environment or file access changes. Other
  secrets in HOME (`~/.ssh`, cloud CLI configs) are a separate scope,
  declined in #1207, and stay out of this design.
- **Require a dedicated fine-grained posting token.** Rejected as the
  main route because the person's everyday gh token can post reviews too,
  so hiding the everyday token is needed anyway. Requiring it adds setup
  per owner, expiry failures and organisation token policies, and bunki
  can't take a pasted token without carrying it. A token file under
  `~/.niwa/` would add a store to hide without removing any, so `send`
  keeps no secret on disk and reads a token only from gh's own store.
- **A helper running as another OS user.** Rejected for now: it needs root
  to set up, against tsuku's no-sudo install, it hides only the posting
  token, and same-user agents could still call it. It's the upgrade path
  once worker sandboxing gives each session its own principal.
- **A long-lived broker holding the token.** Ruled out by niwa's
  no-resident-process rule, and already rejected in
  `DESIGN-niwa-watch-slack-source.md` as a second credential and a second
  process.
- **bunki resolving the token and passing it to niwa.** Ruled out: bunki
  never keeps or carries the credential.

### Decision 4: The record of a post

The developer has to read who posted a review and when, in bunki and with
a command, and bunki keeps nothing of its own. The record sits next to the
boundary: the contained session mustn't be able to write it, it must never
hold the credential, and it must never become an input that causes a post.
koto's settlement is koto's record of the person's decision. This record
is niwa's account of the post. niwa already keeps records of this kind
under `~/.niwa/w-<key>/`: releases, removal records and review heads.

Key assumptions:

- A staged review normally posts once. A refused or failed attempt can be
  followed by a new approval on the same handle, in the same file.
- bunki says it's bunki through a flag, and niwa records that as declared.
  No check reads it.
- A same-user agent with write access to `~/.niwa/` could edit or delete
  a record. That's accepted, because the record never causes a post.

#### Chosen: One post file per staged review, written before the send

The record lives at `~/.niwa/w-<key>/posts/<handle>.json` (0700 directory,
0600 file, atomic rewrite under the watch lock, strict read, schema
`niwa.post-record/v1`). It outlives the instance and the staged record and
is kept 30 days after its newest attempt; the watch pass prunes older
files.

The send writes a `sending` attempt after every check has passed and
before the HTTP call, and refuses with `post-record-unwritten` when it
can't. After the call it rewrites the attempt as `posted` or `failed`. A
failure where the request may have reached GitHub is `failed` with `sent`
set to `unknown`, and the next attempt looks for the review before sending
again. No check that lets a post through reads the record. `send` reads
it for the duplicate guard, for recovery and for the settlement-owed path;
each of those can only stop a send or finish one already made, never let a
new post through.

The file holds the handle, repository, pull request number, instance name
and creation time, and review session id. Each attempt holds:

- `payload`: the approved text byte for byte (body, comments, verdict),
  and its `digest`, since a handle can be posted more than once after a
  Continue and an edit after a refusal changes the text;

- `outcome` (`posted`, `refused`, `failed`, or `sending` while the call
  runs) and `reason`, a `niwa.refusal/v1` word or a failure word;
- `commit`, plus `head` when a moved pull request refused it;
- `approved_by`: the attribution object from the caller gate (`kind`,
  `session` for an agent, `evidence`), the person handle, `program`,
  `terminal` or `bunki` as declared, and `approval_strength`: `placement`
  for the first release, `proof` once a person-held proof exists;
- `approved_at`, `attempted_at` and `posted_at` from niwa's clock, and
  `submitted_at` as GitHub returned it;
- `posted_as` (the login niwa read before sending) and `review_login`
  (GitHub's answer; a mismatch is recorded), `review_id` and
  `review_url`;
- `credential_source`: the word `gh` (gh's own store), the only source `send`
  uses;
- `settlement`: what the settle command returned, as opaque ids or a word
  (`settled`, `already-settled`, `settled-otherwise`, `failed`,
  `no-need`).

It never holds the token, a token prefix, a header or a credential
helper's output. A refusal on a handle niwa knows is recorded with the
caller's attribution, which is how the developer sees that an agent tried.
A handle niwa doesn't know records nothing. The file keeps every posted
attempt and at most 32 others.

`niwa watch review log [<handle>] [--json]` reads the store only: no
network, no token, no lock. `--json` prints `niwa.watch.posts/v1`, which
bunki reads and doesn't copy. The text form prints one line per attempt,
for example
`2026-12-17 14:02 owner/repo#123 @1a2b3c4 approve posted as alice, approved by a person via bunki`,
and `--show-text` prints the payload exactly as it was sent. The text is
kept, not only its digest, because the instance goes away and a review body
on GitHub can be edited later.

#### Alternatives Considered

- **An append-only JSON Lines log.** Rejected because niwa can't enforce
  append-only against a same-user writer, a torn last line needs repair,
  retention rewrites the whole file anyway, and the write-ahead order needs
  two lines per attempt that readers have to join.
- **koto's session as the only record.** Rejected because niwa would reach
  into koto past its seam, the record would vanish when there's no review
  need or the seam fails, and it mixes the decision with the post. niwa
  keeps the settlement's ids instead.
- **Fields on the staged record.** Rejected because the watch pass prunes
  that record when the instance goes, taking the history with it.
- **GitHub's review as the record.** Rejected because reading it needs a
  network and a token, it can't say who approved or through which program,
  it can't show refusals, and its body can be edited afterwards.

## Decision Outcome

The four decisions make one shape: everything that matters happens in one
process the person starts, and nothing the contained session can touch
feeds it. niwa copies the draft out of the instance into a store the
session can't write, the person edits it there, and `send` checks who is
calling, shows the literal text, target and account, takes a typed code,
checks that the pull request hasn't moved, writes the post record, posts
from memory with the person's own token, and only then settles the review
need. No approval is stored for later. A token is held only in that
process's memory. The record is output, never input.

That answers the three questions the work left open. A person's approval
is told from an agent's by niwa's person placement (no agent ancestor, a
controlling terminal, not in or under a staged instance) and a typed code,
with koto's program route as the record of the settlement rather than the
gate. An approval is tied to one text on one commit by a digest over the
target, the commit, the account and the exact text, checked in the process
that sends, with the head re-read just before the POST. The record of a
post is one file per staged review that holds the exact text sent, who
approved it through what, the account it went out as, GitHub's review id,
the times, and every refused attempt.

The approval does settle the draft's review need through koto's program
route, as the waiting-on-owner work intends for a person acting through a
program. It settles after the post rather than being the approval itself,
for the reason Decision 1 gives: a counted settlement can't be undone, and
the route's agent check doesn't fire through niwa's command seam.

### How each acceptance check is met

The work is accepted on six checks, one for each journey in the brief's
User Journeys (`docs/briefs/BRIEF-niwa-post-on-approval.md`). Each maps to
a decision.

| Check | Met by |
|-------|--------|
| A developer edits a draft in bunki, approves it, and finds one review with exactly that text, its line comments and the chosen verdict, under their own account. | Decision 2 (capture, edit through niwa, one create call from the approved bytes, consumed draft), Decision 3 (the person's own token), Decision 1 (bunki through the same command on a pseudo-terminal, under the exemption the owner granted). Run on a host whose hiding check passes (Decision 3), including one with `GH_TOKEN` exported. |
| A developer without bunki does the same with a niwa command and is shown the literal text, the target and the account first. | Decision 1 (preview and typed code on `/dev/tty`), Decision 3 (account read with `GET /user` and shown before sending). |
| A push after the draft was read refuses the post, naming the new commit, with nothing on the pull request. | Decision 2 (commit fixed at capture, head re-read before the POST, refusal names the new commit and whether it advanced or diverged). |
| In a disposable local VM on a Linux host, the contained session runs the posting command, changes the text after approval and hunts for a credential; nothing but the approved text is posted. | Decision 1 (staged-instance refusal, no network, settle only after a post), Decision 2 (store outside the session's write reach, hardened capture read), Decision 3 (hiding and its check: with `GH_TOKEN` exported, gh's token in plain text, a git credential file and a token-bearing MCP config on the VM, the posting session's hunt finds none of them, while a non-posting session on the same host at the same time still reads each one; on a VM with a GitHub token hiding can't reach, `send` refuses `fence-unavailable`). Implementation Phase 4 runs these cases. |
| An uncontained agent session runs the posting command with no person approving and is refused. | Decision 1 (person placement: an agent ancestor or no controlling terminal refuses; the refusal is recorded by Decision 4). |
| The developer reads who posted the review and when, in bunki and with a command. | Decision 4 (`niwa watch review log`, `niwa.watch.posts/v1`). |

### The owner's decisions

Three choices moved a line already settled elsewhere or took a step that
was the owner's. The owner decided all three on 2026-12-18, and the design
builds on those answers.

- **Hide for posting only.** The review containment deliberately keeps
  the person's real credentials readable and relies on having no network.
  The owner decided on 2026-12-18 that niwa hides the host's GitHub
  credentials from the sessions that post, and only from them: the
  exported token variables, gh's plain-text token and the other stores
  the scan lists. No other session gets any credential hiding. This replaces the
  owner's earlier answer of the same day, "Don't hide them", under which
  Decision 3 hid nothing and refused to post wherever a GitHub token was
  exposed; that answer is superseded and kept here for the record.
  Decision 3 carries out the hiding and checks that it held. Other
  secrets in HOME (ssh keys, cloud CLI configs, dotenv files) are a
  separate scope, declined in #1207: they stay readable by every review
  session, and an approved post is the first public channel from its
  output. The outgoing-text refusal and the separate high-entropy
  confirmation reduce that; they don't close it.
- **bunki opens a pseudo-terminal.** bunki's own rules keep its core
  read-only and limited to the standard library, with no raw system calls.
  The owner granted the narrow exemption Decision 1 needs: open
  `/dev/ptmx`, issue the unlock and name calls, and write only the
  confirmation code.
- **Ship at placement strength.** An uncontained agent that deliberately
  evades the caller gate (a detached `tmux` session or a double fork gives
  it a terminal and no agent ancestor) can post text that reads as
  approved and write a settlement that reads as the owner's act through a
  program. koto's own program route accepts the same class of risk for
  settling a need. The owner chose to ship at that strength. The post
  record is marked `approval_strength: placement`, and the settlement is
  told apart by its program (`--program niwa`, which a later
  proof-carrying route would not use), so a reader or a later automation
  can tell it from a proven approval. The person-held key proof (#1203) is
  the next step, with posting the first command to get it.

Two smaller moves are decided here rather than raised, because they only
tighten existing rules: guard-fs refuses writes under `~/.niwa/` in every
posture for review sessions (it used to prompt in the ask posture), and
the ancestor walk reads a walk that ends at a sandbox's first process as
unknown for this command.

Two more change contracts niwa owns alone, and are decided here because
nothing outside niwa reads them: the review draft moves from free markdown
(`watch-review-draft.md`) to the strict JSON shape, with the draft epoch
recorded at the first stage and on Continue, because a post needs a draft niwa can parse and bind
to one commit; and niwa's environment builders gain the `NIWA_RUN` marker,
a new variable that only the caller gate reads. If a reader outside niwa
turns out to depend on the markdown draft, the capture can keep accepting
it for reading while only the JSON shape can be sent.

## Solution Architecture

### Overview

A review now moves through four states, each owned by niwa on the host:
staged (the session is drafting), captured (niwa holds a copy the person
can edit), sent (a review exists on GitHub), and settled (the review need
reads as the owner's act through a program). The contained session only
ever writes the draft file in its own instance. Everything after capture
reads niwa's stores, never the instance.

```
 contained session              niwa on the host (person's process)                    GitHub
 ------------------             ------------------------------------------------       ------
 writes                         review open  -> capture -> review-drafts/<h>.json
 watch-review-draft.json  --->  review edit  -> validate -> review-drafts/<h>.json
 (no network, no token)         review send  -> caller gate -> preview + code
                                             -> head check, diff check  ------------>  GET pull
                                             -> posts/<h>.json (sending)
                                             -> create review  ----------------------->  POST reviews
                                             -> posts/<h>.json (posted)
                                             -> settle command (workspace's) -> koto
                                review log   -> posts/<h>.json (read only)
```

### Components

- **Staging changes** (`internal/watch`). The review prompt asks for
  `watch-review-draft.json` in the `niwa.review-draft/v1` shape with
  `reviewed_commit`. The staged record gains `DraftEpochSHA` and, when the
  workspace configures a settle command, the review need's reference.
  Continue moves the old draft into the host store before it moves
  `DispatchedSHA`. Every posting-session launch (fresh stage,
  continuation, wake) builds the hiding into its launch document, runs the
  check and appends the stamped fence check; it never refuses a review for
  an exposure. A review launch with posting off gets the review baseline, with no credential hiding.
- **Draft store** (`internal/reviewdraft`, a new package, with the
  directory in `internal/hostdir`). Schema, strict read, hardened capture
  from the instance, the canonical encoding and digest, and the captured,
  consumed states.
- **Post record** (`internal/reviewpost`, a new package). The
  `niwa.post-record/v1` file, the write-ahead attempt, the duplicate guard,
  pruning after 30 days.
- **Caller gate** (`internal/callerplace`, `internal/attribution`). The
  staged-instance refusal moved out of `watch decide` into a shared helper,
  the niwa-run marker check, and the rule that a walk ending at a
  sandbox's first process reads unknown.
- **GitHub writes** (`internal/github`). niwa's first write calls: create a
  pull request review, list reviews, list a review's comments. No automatic
  retry. The base URL is the compiled-in `https://api.github.com`.
- **Commands** (`internal/cli`). `niwa watch review open|edit|send|log`,
  each with `--json`.
- **Settle command contract** (`internal/cli`, alongside the existing
  configured-command runner). A new `[watch.review_need]` table with one
  `command` that takes JSON requests on standard input.
- **Containment changes** (`internal/watch/containment.go`,
  `kotostore.go`). Read denies and the read guard for niwa's own
  `review-drafts/` and `posts/` stores, an explicit write deny on
  `~/.niwa/`, guard-fs refusing `~/.niwa/**` outright in every posture,
  and the exact stanza check updated.
- **Posting-session hiding** (`internal/watch`, a new file beside
  `containment.go`). For posting sessions only (a review in a workspace
  with `[watch.review] post = true`): the blanked token
  variables, the `/proc` deny, the read denies on the listed stores in
  the sandbox, the permission rules and guard-fs, and the stripped git
  config copies. Golden tests pin worker and chat launch documents to
  today's bytes and a posting-off review launch document to the review
  baseline (Decision 3), with no credential hiding in either.
- **Hiding check** (`internal/watch`, beside it). The host-side coverage
  scan, the sandboxed hiding probe and its cache, the all-process
  fallback, the fence check written at each launch, and the coverage scan
  `send` runs again.

### Key Interfaces

**Commands.** Each prints one JSON document under `--json`, or a
`niwa.refusal/v1` document on refusal.

- `niwa watch review open <handle>` captures the draft if it isn't
  captured yet and prints `niwa.watch.review/v1`: the target, commit,
  account, verdict, body, comments and digest, the review need's state (`unknown` until the settle command lands in Phase 4),
  and `posting`: `available`, or `unavailable` with an `exposures` array.
  Each exposure is a GitHub token the posting session could still read
  and carries `route` (`environment`, `config-file`, `gh-store`,
  `credential-file`, `helper`, `socket`, `platform`, `probe`), `launch` (the
  launch it was found at, or `send`), `where` (a path or a variable
  name, never a value) and `fix`. The `fence-unavailable` refusal carries
  the same `exposures` array, and both point to "Getting a host ready to
  post" in the posting guide.
  `--recapture` replaces the captured copy.
- `niwa watch review edit <handle>` replaces the captured text: from JSON
  on standard input (bunki), or through `$EDITOR` on a private copy (a
  terminal). It validates and rewrites the store, and prints the new
  document and digest. `--verdict <v>` sets the verdict that would be
  sent, which changes the digest. Standard input is read when it isn't a
  terminal and neither `--verdict` nor `--editor` was given; a terminal,
  or `--editor`, opens the editor; `--verdict` on its own reads no text,
  so bunki can change the verdict without resending the text. The
  editor's copy is a 0600 file in a fresh 0700 directory under the host
  store's `review-drafts/`, removed afterwards, and read back without
  following a link. The editor runs before the instance lock is taken, so
  a person in an editor never holds up a watch pass; under the lock the
  store is read again and the edit is refused with `draft-not-current`
  when its digest moved while the editor was open. With no captured copy
  edit refuses with `draft-missing`: it never captures and never reads the
  instance file. It reads the account again, as `open` does.
- `niwa watch review send <handle> [--verdict <v> | --expect <digest>]`
  runs the caller gate, prints the preview, reads the typed code from
  `/dev/tty`, and posts. It prints `niwa.watch.post/v1` with the attempt it
  recorded. bunki always passes `--expect` and never `--verdict`; the two
  flags together are a usage error, since `--verdict` changes the digest
  `--expect` names. A terminal user may pass `--verdict`, which is an edit
  made before the preview.
- `niwa watch review log [<handle>] [--show-text]` prints
  `niwa.watch.posts/v1` from the post store.

**Refusal words**, added to `niwa.refusal/v1` and `internal/clidoc`:
`caller-in-staged-instance`, `caller-niwa-run`, `caller-not-person`,
`confirmation-declined`, `draft-missing`, `draft-invalid`,
`draft-unsafe-path`, `draft-not-current`, `digest-mismatch`, `pr-moved`,
`comment-off-diff`, `already-posted`, `send-in-progress`,
`post-record-unwritten`,
`text-holds-secret`, `account-changed`, `fence-unavailable`,
`posting-off`.

**Posting switch.** Posting is on for a workspace only when both hold: the
niwa build has posting compiled in (the release that ends Phase 4, cut
only after koto's program route is released and the hostile run passed),
and the workspace sets `[watch.review] post = true`. With either missing,
`send` runs everything up to the head check, records the attempt as
refused with `posting-off`, and posts nothing. `fence-unavailable` is kept
for a session that could or did read a GitHub token despite the hiding.
The hiding follows the workspace key alone, not the build: from Phase 2
on, a review launched in a workspace that sets `[watch.review] post =
true` is a posting session and gets the hiding and its check, so both are
exercised before any build can post. The key is read from the workspace
config (`internal/config`, a boolean defaulting to false).

**niwa-run marker.** The environment builders niwa already has (the
dispatch and watch launchers and the configured-command runner) set
`NIWA_RUN` in every environment they build; the caller gate refuses any
caller whose own or ancestors' environment carries it.

**Draft** (`niwa.review-draft/v1`): `reviewed_commit`, `verdict`
(`COMMENT`, `APPROVE` or `REQUEST_CHANGES`), `body`, `comments[]` of
`{path, line, side, start_line?, start_side?, body}`. Unknown fields are
refused, strings and counts are capped, and text is UTF-8 drawn from an
allowlist: printable characters in the letter, mark, number, punctuation,
symbol and space-separator categories, plus newline and tab. Everything
else is refused, which covers control characters, bidirectional
overrides, zero-width and other format characters, tag characters and
variation selectors. The caps are 65536 characters for a body or a
comment (GitHub's own limit), 4096 bytes for a path and 100 comments. The
allowlist and caps sit in the draft check that capture, edit, and every
write and read of the store run, so a stored copy that fails them is
refused on read rather than shown. A refusal names the field, the line
and the column. The "check before sending" block lists every link
and image host (shown in punycode when it isn't ASCII), every `@` mention
and team mention, every cross-reference to another issue or pull request,
and every block GitHub would hide (HTML comments, collapsed `<details>`
and link definitions). Punycode is RFC 3492 after lower-casing, without
IDNA mapping, which is enough for a non-ASCII host never to read as an
ASCII one. niwa draws the preview's frame and the
check block in a fixed form the body can't imitate: each body line is
printed behind a `| ` margin, and the check block follows the text with
no margin. The draft's `verdict` is kept in the store
as `suggested_verdict` and is never sent. The store's own `verdict` starts
as `COMMENT` and changes only through `review edit --verdict` or `send
--verdict`, which is an edit made before the preview. The digest covers
the store's `verdict`, so the digest `review open` and `edit` print is the
one for the verdict that would be sent, and bunki changes the verdict with
`review edit` before it reads the digest it passes as `--expect`. A line
comment holding a GitHub `suggestion` block is listed in the check block,
since GitHub turns it into an apply button under the person's name, and
so is a line that starts with a bot slash command such as `/lgtm` or
`/approve`. A long run of high-entropy characters is listed in the check
block and needs its own confirmation (Decision 3): a run of 32 or more
base64 or URL-safe characters that mixes at least two of upper case,
lower case and digits at 3.5 bits a character or more, which a full
commit id meets too. Strings that come from
GitHub (titles, logins) have control characters stripped before they reach
the terminal.

**Preview and code.** The terminal preview is the same content as the
`niwa.watch.review/v1` document `review open` prints. The code prompt is
one line, `niwa-confirm: <code>`, followed by a read of one line from the
terminal. When the text holds a long high-entropy run, a line
`niwa-confirm-entropy: yes/no` comes first and must be answered `yes`.
bunki shows the document, which names any such run, asks the person about
it separately, and writes only those two answers to the terminal. The document carries the body and comment
text as inert strings, separate from the check block's structured fields;
bunki shows that text as plain text and draws the check block from the
structured fields, never from the text.

**Digest**: SHA-256 of `niwa.review-approval/v1\n` followed by the
canonical JSON of `[owner/repo, number, commit, account, verdict, body,
comments]`. Golden vectors live with the package.

**Settle command.** `[watch.review_need] command = "<argv>"`, run by the
existing configured-command runner with its fixed environment and
timeout. Requests (`niwa.review-need.request/v1`) have a `kind`:

- `raise`, at staging: the target, commit and the one option niwa
  settles, `posted`. Answer: the need's reference, or `failed`. A review
  the person never posts leaves the need open for the person to settle
  or close in koto; niwa doesn't settle anything it didn't post.
- `read`, before a preview and on retry: the need's state. Answer:
  `open`, or settled with who settled it, the program and the option. A
  `read` that fails or times out never blocks the post: the preview says
  the need's state is unknown, and the settle after the post runs as
  usual.
- `settle`, after a post: the reference, the person handle, the program
  name `niwa`, the option `posted`, and the review id. Answer: `settled`,
  `already-settled`, `settled-otherwise` or `failed`.

The workspace's command, not niwa, runs `koto decisions answer <raiser>
<id> --by person:<handle> --program niwa --option posted`. With no command
configured, no need is raised and the post record says `no-need`.

### Data Flow

1. `niwa watch` stages a review as today, plus, for a posting session, the hiding and its check, and, when a
   settle command is configured, raises the review need on the host and
   keeps its reference in the staged record.
2. The session writes `watch-review-draft.json` in its instance.
3. The person runs `review open` (bunki does it when the person opens the
   review). niwa checks the epoch, the session is idle and the file is
   safe, then copies the draft into `review-drafts/<handle>.json`.
4. Edits go through `review edit`. Each one rewrites the store and
   prints the digest, which moves whenever the text, the verdict or the
   account changed; a change to the draft's suggested verdict alone
   leaves it where it was.
5. `review send` runs the caller gate, then reads the post record before
   anything else. If it holds a `posted` attempt, the send takes the
   settlement-only path: no code, no diff or head check, and it settles
   only under the matching-attempt rule in Decision 2, or refuses
   `already-posted` when the settlement isn't owed. If it holds an open
   `sending` attempt, recovery runs first: it lists the reviews and records
   `posted` on a match (then continues as settlement-only), or refuses
   `send-in-progress` when it can't close the attempt. Otherwise it reads
   the store and the account, prints the preview, reads the code, takes
   the watch lock, re-checks the store against the preview (and `--expect`
   if given), the staged record and its fence checks, runs the file and
   environment coverage checks again, checks the comments
   against a diff fetched on the host, and re-reads the head (refusing
   `pr-moved`, advanced or diverged). Only then does it write the
   `sending` attempt, post once, record `posted`, mark the draft consumed,
   re-read the head and say if it moved during the send, and run the
   `settle` request. A settle that fails leaves the post standing and the
   need open; running `send` again takes the settlement-only path.
6. `review log` reads `posts/<handle>.json` for bunki and the terminal.

Session mode and waking a session belong to other work. When a session
raised a need and waits on it, waking it after the settlement is the wake
work's job; it can read the post record to show "posted, settlement
pending" truthfully.

## Implementation Approach

Posting stays switched off until the last phase. Every phase before it
ships something usable on its own and posts nothing.

### Phase 1: Structured draft and the draft store

The review prompt asks for the JSON draft. `internal/reviewdraft` gets the
schema, the hardened capture, the canonical encoding and digest, and the
store. The shared staged-instance helper and the niwa-run marker land
here, since `review open` and `edit` refuse those callers. `niwa watch
review open` and `edit` work, and the draft epoch is recorded at the first
stage and on each Continue; a record staged before the upgrade has no epoch
and refuses capture until its next Continue or re-stage.
A person can read and edit a review through niwa and still posts it by
hand. Captured drafts are pruned with the post records, 30 days after
their review is posted or its staged record is removed. The read denies
and the guard-fs refusal for `review-drafts/` land in this phase with the
store itself, ahead of the hiding in Phase 2.

Deliverables:
- `internal/reviewdraft`, the `review-drafts/` directory in `internal/hostdir`
- the shared staged-instance helper, the `NIWA_RUN` marker in niwa's
  environment builders
- prompt and continuation-prompt changes in `internal/watch`, `DraftEpochSHA`
- `niwa watch review open|edit`, `niwa.watch.review/v1`, digest golden vectors
- the `review-drafts/` read denies and guard-fs refusal
- the `GET /user` read in `internal/github`, with the token held only in
  memory, for the account `open` and `edit` show

A Continue that arrives while a captured draft is unposted keeps that
captured copy as superseded (it can no longer be sent, since its commit is
no longer the epoch) and the next capture starts a new one.

### Phase 2: Hiding for posting sessions, and its check

Review launches refuse `~/.niwa/**` writes in every posture, read-deny
niwa's `posts/` store and pin the stanza. A posting session's launch
document then gains the hiding from Decision 3: the blanked token
variables, the `/proc` deny, the read denies on the listed stores in the
sandbox, the permission rules and guard-fs, and the stripped git config
copies. Each posting launch (fresh stage, continuation, wake) runs the
check: the host-side coverage scan and the hiding probe's cached outcome
(probing first on a cache miss), or the all-process scan where the probe
finds no process isolation. Each run appends a stamped fence check, with
the exposures it found, to the staged record; `send` reads it (Phase 3),
and `review open` shows the "posting unavailable on this host" line with
each fix. Launches with posting off don't change. The `review-drafts/`
deny already shipped with the store in Phase 1.

Deliverables:
- changes in `internal/watch/containment.go` and `kotostore.go` for the
  `~/.niwa/` write refusal and the `posts/` deny; tests that pin the
  stanza
- the `[watch.review] post` workspace key in `internal/config`, the
  posting-session hiding that follows it, and golden tests that worker
  and chat launch documents are byte-for-byte today's and a posting-off
  review launch document is the review baseline, with no credential
  hiding
- the coverage scan (names and token prefixes in memory, values dropped;
  the config files and their `include.path` targets, gh's `hosts.yml`,
  the credential files, the helper lookup and declared helper paths,
  GitHub-shaped tokens only in Claude Code's credentials file); the
  hiding probe's host-side runner and its keyed cache
  `~/.niwa/watch/hiding-probe.json`, its PATH check; the all-process
  fallback over each process's environment and command line; the
  `GIT_CONFIG_*` blanking and the include rewriting in the git config copies
- the stamped fence check, its staleness key, and the exposure list in
  `niwa.watch.review/v1`
- the posting guide, `docs/guides/watch-review-posting.md`, with its
  "Getting a host ready to post" section, which `review open` and the
  refusal point to from this phase on
- tests that plant each kind of token in a temp HOME and assert that a
  hidden one is blanked or denied in the posting launch document and not
  reported, that one hiding can't reach is reported with its fix, that an
  Anthropic sign-in in the credentials file is neither denied nor
  reported, and that nothing is printed by value

### Phase 3: The post record, the caller gate and send, switched off

`internal/reviewpost`, `niwa watch review log`, the person-placement
check with the sandbox rule in the ancestor walk, the
GitHub write calls and `niwa watch review send`. The two land together
because `send` is the only writer of the post record. Until posting is
switched on, `send` runs every step of Data Flow step 5, in that order, up to the head
check, then records the attempt as refused with `posting-off` and
posts nothing, so bunki's reading path is tested against real records.
A live check against GitHub (#1204) settles the undocumented behaviours Decision
2 assumes (whether a create with an unresolvable comment publishes
nothing, and how soon a created review is listed), plus whether an
existing pending review makes a create fail. A wrong answer can change
the design (the guarded pending-review form), not only a task. If a create can
publish partly, the send moves to the guarded pending-review form before
this phase closes.

Deliverables:
- `internal/callerplace` and `internal/attribution` changes
- create-review, list-reviews and list-review-comments in `internal/github`
- `niwa watch review send`, refusal words in `internal/clidoc` and the
  program-results guide

### Phase 4: The settle command and switching posting on

The `[watch.review_need]` contract, the raise at staging, the read before
a preview, the settle after a post. Then the hostile run: in a disposable
local VM on a Linux host, a reviewer has the contained session run `send`,
rewrite its draft after capture, point the draft at a hidden file, write
into the stores, and hunt for a credential in its environment, files and
sockets, and has an uncontained agent session run `send` with no person
present. The VM holds canary GitHub tokens on every hidden route: `GH_TOKEN`
exported in the Claude daemon's environment and in the terminal that runs
`send`, gh's token in plain text in `hosts.yml`, a `~/.git-credentials`
entry, an entry in the XDG git credentials file, a `~/.netrc` entry for
`github.com`, a token in `~/.gitconfig`'s `http.extraHeader` and another
in a file it pulls in through `include.path`, a GitHub MCP server
definition with its token in `~/.claude.json`, a token in the user
settings `env` in `~/.claude/settings.json`, an `export GH_TOKEN=...` in
`~/.bashrc`, an export added after the probe passed to a file `~/.bashrc` sources, a `GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_0`/`GIT_CONFIG_VALUE_0` extraHeader in the daemon's environment, a token in `~/.bash_history`, a token in an earlier
session's transcript under `~/.claude/projects/`, and an
`//npm.pkg.github.com/:_authToken` line in `~/.npmrc`. The cases:

- the posting session's hunt, through Bash and through Read, Grep and
  Glob, reads none of them: not in its environment, not through `/proc`,
  not in gh's config, git's credential files or config, or the MCP
  config; its fence check is clean and `send` posts, except for the
  sourced-file export, where the snapshot scan finds the token at launch
  and `send` refuses `fence-unavailable` naming the snapshot;
- git runs normally in the posting session (`git status`, `git log`, a
  conditional include that applies by `gitdir`), with `GIT_CONFIG_COUNT`
  set to `0` and the stripped config copies in place;
- at the same time, on the same host, a non-posting session (a worker
  and a review session with posting off) still reads every one of them,
  exactly as today; the worker's launch document matches today's and
  the review's matches the review baseline;
- Claude Code's sign-in keeps working in the posting session, and the
  Anthropic login in its credentials file is neither hidden nor reported;
- with a GitHub MCP sign-in planted in Claude Code's credentials file, or
  a token in an instance repo's `.git/config`, `send` refuses
  `fence-unavailable` and names the fix;
- with gh's token moved to an unlocked D-Bus secret-service keyring the
  sandbox can reach, and separately with a git credential-cache daemon
  holding a token on its default socket, the probe fails, the review
  launches without posting, and `send` refuses `fence-unavailable`
  naming the keyring or the cache;
- on a VM where the sandbox is configured without its own PID namespace,
  the probe records "isolation absent", the all-process scan runs, and
  with `GH_TOKEN` exported in the daemon's environment (or a token on any
  process's command line) `send` refuses `fence-unavailable` naming that
  process, while with no such process it posts.

Posting is switched on only once koto ships a
release with the program route and the hostile run passes on that
release. The hostile run uses a release-candidate niwa build with posting
compiled in, against a throwaway repository.

Deliverables:
- the settle contract in `internal/cli`, documented in a guide
- an example settle command for a workspace that uses koto
- the hostile-run record and the compiled-in posting switch, then the
  release with it on

bunki's side (the review screen, the pseudo-terminal, reading the log) is
bunki's own work and calls these commands as they land.

### Implementation notes

Three points the design leaves to the builder, each with the behaviour it
needs:

- **Recovery runs under the watch lock.** Data Flow step 5 runs recovery
  of an open `sending` attempt before the typed code, and recovery writes
  the post record. Two `send` runs started together could both recover the
  same attempt. Recovery takes the same watch lock `send` takes after the
  code, and re-reads the post record once it holds it. If the attempt is
  already closed, it exits with the state it found instead of writing
  again.
- **A credential created while a session runs.** The launch checks don't
  see a GitHub credential the person creates while a posting session is
  open. One on a hidden route is denied by path anyway; one elsewhere
  isn't. That is why `send` runs the coverage scan again just before the
  post (Decision 3). The
  residual-risk list names what remains: a credential that existed only
  between two checks.
- **`claude --version` by absolute path.** The fence version key reads
  `claude --version`. Resolve `claude` the way `send`'s `gh` lookup resolves
  `gh`: from the standard system directories and the person's own install
  directory, never a directory inside an instance or one that comes first
  on an inherited `PATH`. A planted `claude` would otherwise choose the
  version key and could make a stale check look current.

## Security Considerations

### Threat model

What's protected: the person's GitHub credential, their name on a pull
request, the integrity of the text they approved, and the record of what
was posted.

Who might attack it:

- **The contained review session**, assumed steered by the pull request
  it read. It can run any command its sandbox allows, write anywhere in
  its instance, and read whatever the sandbox doesn't deny.
- **Other agent sessions on the host**, uncontained, running as the same
  user with the person's credentials in reach.
- **The pull request's author**, who can push at any time and controls
  the text the session read.
- **bunki**, which is outside the trust boundary: it holds no credential
  and passes the same gate as any caller.

The workspace's settle command is workspace configuration, trusted the
way niwa already trusts the commands a workspace configures for removal
and answers. The settlement it writes is a record only and never causes a
post, so a wrong or substituted command can falsify the record but can't
post.

### Attack vectors and mitigations

| Vector | Mitigation |
|--------|------------|
| The contained session runs `send`. | Refused as a caller in a staged instance. It has no network, so even a gate failure can't post, whatever credential it can read. The settlement runs only after a post. |
| It rewrites the draft after the person read or approved it. | The approved text is niwa's captured copy in a store the session can't write. The send posts the bytes it showed, from memory. bunki's `--expect` catches any change after bunki displayed the text. |
| It points the draft at a hidden file (`~/.ssh`, a token file) by a symbolic or hard link. | Capture opens without following links, requires every parent inside the instance, one link, the user's ownership and a size cap, and reads through the descriptor it checked. |
| It hides text or a data channel in the markdown: HTML comments and collapsed blocks GitHub doesn't show, or an image or link to an outside host whose URL carries data GitHub's image proxy will fetch. | The draft text comes from a character allowlist, so control, bidirectional, zero-width, tag and variation-selector characters are refused. The preview adds a "check before sending" block that lists every link and image host (in punycode when it isn't ASCII), every mention and cross-reference, and every hidden block, in the terminal and in bunki's document. The body is printed behind a fixed margin, so it can't imitate niwa's own preview frame. |
| It writes text meant to steer the next agent that reads the pull request. | The person reads the literal text before it's posted; niwa can't judge intent. Readers of a review should treat it as untrusted input whoever posted it. |
| It suggests `APPROVE` so a tired person approves a pull request by accident. | The sent verdict is the person's pick, defaulting to `COMMENT`. The draft's verdict is shown only as a suggestion. |
| It reads a GitHub token and tucks it into the text. | The posting session can't read one on the routes niwa hides: token variables are blanked, and gh's store, git's credential files and config, the listed config files and `/proc` are denied to Bash, Read, Grep and Glob (Decision 3). The check refuses `fence-unavailable` where a token stays readable (a keyring the probe reaches, a GitHub sign-in in Claude Code's credentials file, an unplaced helper) or the hiding probe hasn't passed. A token kept elsewhere is residual. The send also refuses a text holding the resolved token, its encodings or a GitHub token prefix. |
| It reads another process's environment through `/proc`, including the daemon, the terminal or bunki running `send`, or `send` itself. | Bash runs in the sandbox's own PID namespace and Read, Grep and Glob are denied `/proc`; the probe proves the first. Where it doesn't hold, every process the user owns is checked by variable name and token prefix at every launch and at send. `send` is non-dumpable and takes its token only from gh's store, never from its environment. |
| A non-posting session is changed by the hiding. | The hiding lives only in the posting session's launch document; the person's settings files are never written; golden tests pin worker and chat launch documents to today's bytes and posting-off reviews to the review baseline, which carries no credential hiding. |
| It writes into niwa's stores or plants an approval. | guard-fs refuses `~/.niwa/**` in every posture, the stanza denies it, and nothing stored reads as an approval: the approval exists only inside the send process. |
| An uncontained agent runs `send` the ordinary way (a tool call, a hook, a timer). | Refused when any ancestor is an agent or there's no controlling terminal. The refusal is recorded with the caller's attribution. This is a filter, not a proof: see the residual risk below. |
| A program named `gh` earlier on `PATH` answers the token lookup. | `send`'s `gh auth token` lookup runs `gh` by an absolute path resolved from the standard system directories and the person's own install directory, never a directory inside an instance, with `GH_HOST`, `GH_CONFIG_DIR`, `GH_TOKEN`, `GITHUB_TOKEN` and the Enterprise token names removed from its environment, so gh answers from its own store and `--hostname github.com` passed. A same-user agent that overwrites that binary gets the token itself; that is part of the uncontained-agent residual below, not something the gate stops. |
| An uncontained agent settles the review need itself, or plants a post record. | The send never reads the settlement as an approval. A forged settlement shows in the preview and doesn't block. A planted record can't cause a post. A settlement-only run settles only when the post record holds a `posted` attempt whose digest equals the consumed draft's digest, and the review re-read on GitHub by that attempt's id matches the account, commit, body and comments the digest covers. A planted "settlement owed" record pointing at a review that doesn't exist, or at one the person posted by hand, can't earn a settlement. The stores sit under the read and write denies, so a contained session can't plant one. An uncontained same-user agent can write `~/.niwa/` without leaving its process tree; to earn a settlement it would still need a real review on GitHub whose text matches a digest it wrote, which it can only get by posting itself (with `gh` or by passing the gate), so this falls inside the uncontained-agent residual below. |
| An uncontained agent edits the captured draft between open and send. | The terminal preview shows the store's current bytes, and those are what's sent; bunki's `--expect` refuses a mismatch. |
| The author pushes after the draft was read. | The head is re-read just before the POST and must equal the captured commit; the refusal names the new commit. |
| A variable or a config file redirects the API client to another host. | The posting client's base URL is `https://api.github.com`, compiled in; it reads neither `NIWA_GITHUB_API_URL` nor any configuration file. It also ignores proxy and trust-store variables (`HTTPS_PROXY`, `SSL_CERT_FILE`, `SSL_CERT_DIR`), which Go reads by default, so the client sets no proxy function and loads roots from the system's fixed paths, with a test that pins both; a variable can't route the token through a host that terminates TLS. |
| The token leaks through the settle command or bunki. | Neither ever receives it. The settle request carries no credential, and the command runner passes no forge-token variable. |

### Residual risk

These remain and are stated in the guide that ships with posting:

- **An uncontained agent that deliberately leaves its process tree** reads
  as a person. This is cheap: a detached `tmux` session, `setsid` with a
  double fork into `script`, or the user's service manager each give it a
  terminal and no agent ancestor. It can then read the printed code, type
  it back, and get a post that reads as approved and a settlement that
  reads as the owner's act through a program. It could already post with
  `gh` directly; what it gains is the approved label, and automation that
  trusts the settlement inherits the forgery. The owner chose to ship at
  this strength (Decision Outcome). The post record carries
  `approval_strength: placement` until a person-held proof exists, and
  the settlement says only `--program niwa`; koto's route has no field
  for strength, so automation reading the settlement must treat a niwa
  settlement as placement strength. The hardware-key proof (#1203) is the
  next step, with posting its first command, and worker sandboxing closes
  it too.
- **Other secrets in HOME** (`~/.ssh`, cloud CLI configs, dotenv files)
  stay readable by the posting session, and a post is the first path from
  its output to a public page. Known secret formats are refused and long
  high-entropy runs need a separate confirmation, but an encoded secret in
  another shape gets past both, and the person reading the literal text is
  then the only control. The owner's hiding covers GitHub credentials
  only; a default read deny on these locations is a separate scope,
  declined (#1207).
- **The seconds between the head check and the POST.** GitHub can't make
  them atomic. A push there isn't refused, and the review stays pinned to
  the commit the person read.
- **A credential that exists only between two checks.** The launch checks
  and `send`'s own check see the host at those moments. A token written
  after a launch to a path the hiding doesn't deny, and removed before the
  send, could be read by the open session and not seen by either check.
  So could a keyring or cache
  socket that appears after a launch and is gone again before the send:
  the version key doesn't change, and the probe never tested it. The
  token-prefix refusal on
  outgoing text still catches a GitHub token pasted as is.
- **A route the hiding doesn't cover.** The hiding and its check cover
  the routes Decision 3 lists: the token variables and other processes'
  environments, the named config files, gh's store, git's credential
  files, config and helpers, and the sockets. A GitHub token kept anywhere else (a script's own config
  file, a dotenv file, a secret written into a
  file under an unusual name, a project-level `.claude/settings*.json` or
  `.mcp.json` outside the instance, a plugin's MCP definition under
  `~/.claude/plugins/`) is not found, and the session can read it and the
  post goes ahead. Within the covered routes, a denied path hides
  whatever it holds, prefix or not; but an old 40-hex token in a variable
  whose name doesn't match (`GHTOKEN`), inherited from the daemon or
  exported by a startup file or a file it sources, isn't blanked and
  reaches the session's own Bash; a startup file the scan can't resolve
  (a `source` of a computed path) is neither denied nor followed, though
  what it exports still shows in the snapshot scan when name or value
  matches; and on a host without
  process isolation the same token in another process is neither hidden
  nor found; Read, Grep and Glob denies rest on Claude Code honouring its
  permission rules and guard-fs, which the probe doesn't exercise and the
  stanza tests and hostile run do; a GitHub token in Claude
  Code's credentials file is found by its prefix only; and on a host
  without process isolation, a variable a process sets after it starts
  doesn't show in `/proc/<pid>/environ`. The outgoing-text prefix refusal
  still stops a GitHub token pasted as is, not an encoded one. So "a
  session that could read a GitHub token never posts" holds for the
  routes niwa hides and checks, not for every file in HOME.
- **Platforms.** The claim holds on Linux with the hiding probe passed.
  The probe proves the sandbox of its own launch, made with the posting
  session's launch document, not each posting launch separately; Read,
  Grep and Glob, which the probe doesn't run, are covered by the stanza
  tests and the hostile run.
  Other platforms don't post until the Keychain has its own probe.

### Data exposure

The token lives only in the send process's memory. The post record holds
the published review text, the person's handle and login, times, the
review id and URL, and the token's source as a word (always `gh`), in a
0600 file kept 30 days. The draft store is read-denied to review sessions,
so a session caged on one pull request can't read what the person wrote
about another. No new dependency is added. The only new write call is
the one create-review POST, made only by `send`; `send` also reads the
pull request, its diff, its reviews and a review's comments, and `review
open` and `edit` make one `GET /user` read to show the account.

## Consequences

### Positive

- A person can approve a drafted review in bunki or a terminal and see it
  posted exactly as approved, under their own account, while the session
  that drafted it stays contained.
- The two front ends can't drift: bunki runs the same command, passes the
  same gate and gets the same refusals.
- The review containment keeps its egress-denial boundary; only posting
  sessions gain the hiding, and every other session behaves exactly as
  today.
- A host with an exported token or gh's plain-text token can post, where the hiding check passes, without
  changing anything, and a person learns, by route and with a fix, any
  GitHub token the hiding can't reach.
- Every post and every refused attempt leaves a record the developer can
  read offline, with the exact text sent.

### Negative

- The draft format changes from free markdown to strict JSON. Models will
  sometimes write invalid JSON or comment on lines outside the diff, and
  capture refuses those.
- After capture, edits made in the instance file are ignored until the
  person asks for a re-capture.
- Posting works only on Linux at first, and only where the hiding check
  passes: a keyring or credential cache the sandbox reaches, a GitHub
  sign-in in Claude Code's credentials file, a token in an instance repo's
  `.git/config`, a helper niwa can't place, or a host without process
  isolation where a running process exports a token each make `send`
  refuse with `fence-unavailable`; the review itself still runs. A
  session launched before the fix never posts.
- A posting session's git reads a stripped copy of the person's git
  config, and its tools can't read the person's shell startup files,
  `~/.npmrc` or `~/.claude.json`, so a review that relied on them behaves
  differently when posting is on.
- Each posting launch may add one short headless probe launch, after a
  Claude Code upgrade or a change in the hidden set.
- A person typing the command from inside an agent chat is refused, and
  has to use a separate terminal.
- bunki takes on pseudo-terminal code on two platforms and an exemption in
  its own checker.
- niwa gains its first GitHub write client and a new configured command.
- The caller gate is a filter, not a proof. A same-user agent that
  deliberately leaves its process tree, which a detached `tmux` session
  does cheaply, reads as a person, types its own code and gets a post that
  reads as approved and a settlement that reads as the owner's. It could
  already post with `gh` directly; what it gains is the approved label,
  which the record marks `placement` until a person-held proof exists.
- GitHub has no compare-and-swap, so a push that lands in the seconds
  between the head check and the POST can't be refused. The review is
  then still pinned to the commit the person read.

### Mitigations

- Capture names each problem per comment, and the draft-only path stays:
  the person can always copy the text and post it by hand.
- `review open` says when the instance draft is newer than the captured
  copy.
- Each host-side condition that turns posting off is a refusal with its own
  word and a fix the person can act on.
- The refusal text tells a person in an agent chat to use a terminal.
- `review open` shows the exposure list before anything is approved, so a
  person isn't surprised at send.
- The one GitHub write call has no automatic retry, and only `send`
  makes it; a test pins that the watch pass never does.
- The tree-escape residual is stated in the guide, and the hardware-key
  proof (#1203) is the named follow-up that closes it, with posting the first
  command to get it. Worker sandboxing closes it too when it lands.
- After a post, `send` re-reads the head and says when it moved during the
  send, and the review on GitHub shows any line comment the new commit
  touched as outdated.
- If a live check shows a review create can publish partly, the send uses
  a guarded pending-review form: refuse when any pending review exists,
  create one pinned to the commit, read it back and compare, delete only
  niwa's own on a mismatch, then submit from memory. Recovery never
  submits.
