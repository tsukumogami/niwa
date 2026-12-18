---
schema: design/v1
status: Draft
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
  pick the target or reach the credential.
---

# DESIGN: Posting a review on a person's approval

## Status

Draft

## Context and Problem Statement

`niwa watch` finds pull requests where the developer is the directly
requested reviewer, fetches the pull request's metadata and diff on the
host, and dispatches a review session into a contained instance. The
containment is the no-egress profile described in
`DESIGN-ed1-harness-egress-safe.md` and
`DESIGN-niwa-watch-once-pr-review.md`: Claude Code's OS sandbox with an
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

- A contained session never holds the posting credential, never chooses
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
release, and the approval side of bunki's window that writes through it.
Until then, a review stays a draft the person posts by hand.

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
  covered by the approval. A push after reading refuses.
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

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
