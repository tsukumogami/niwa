---
schema: brief/v1
status: Accepted
problem: |
  A review a contained agent drafted stops at a file: posting it is a manual
  copy, and nothing ties what lands to what the developer read. On a host
  that also runs agent sessions, nothing lets a person safely approve the
  text and have it posted for them.
outcome: |
  The developer reads a drafted review, edits it, picks a verdict and
  approves it, from bunki or a terminal. Exactly that text lands on that
  pull request under their own account, or nothing does, and they can read
  afterwards who posted it and when.
motivating_context: |
  The technical design for this feature was written first, because the
  feature was routed straight to a design whose open questions were about
  identity and binding rather than requirements. This brief puts the
  framing under that design so the requirement-altitude choices it carries
  have an upstream to be checked against.
---

# BRIEF: Posting a review on a person's approval

## Status

Accepted

The technical design that picks this up records three choices the
feature's owner made: niwa hides the host's GitHub credentials from the
sessions that post and from no other session (replacing an earlier choice
not to hide them), with posting refused where a check finds the hiding
didn't hold on the routes it covers, bunki may open a
pseudo-terminal, and posting ships at the strength niwa's person check
gives. They are design-altitude choices and are not repeated here.

## Problem Statement

`niwa watch` stages a review for each pull request where the developer is
the directly requested reviewer. A contained agent session reads the change
and writes a draft, with no network and an instruction never to post. That
containment is the point: the agent can be steered by whatever the pull
request contains, so it must not be able to act on GitHub.

The cost lands on the developer at the last step. To publish the review
they copy the draft by hand, re-create the line comments one by one, and
pick a verdict in the browser. Nothing checks that what they published is
what they read, or that the pull request hasn't moved since the draft was
written. The friction pushes toward skimming, and the gap between reading
and posting is where a stale or altered review slips through.

Closing that gap means something outside the containment has to post. That
is a security boundary, not a convenience. The post goes out under the
person's name with the person's credential, on a host where agent sessions
run as the same user. Any approach has to keep the drafting session from
posting, from changing the approved text and from choosing the target,
must not post for a session that could reach the credential in any place
it knows to check, and has to refuse other agent sessions that run the
posting command. A credential kept somewhere no check looks is a residual
the design names. Without that, "approve and post" becomes a way
for an agent to speak as the developer. An uncontained agent running as
the same user can already post with the person's own tools, so against it
the feature can only refuse the ordinary route and say how strong that
refusal is, not prevent the post.

## User Outcome

The developer finds a drafted review, reads it, edits what they disagree
with, picks the verdict and approves. One review appears on the pull
request with exactly that body, those line comments and that verdict,
under their own account. If the text changed after they read it, or the
pull request moved before the last check just ahead of sending, nothing is
posted, and they're told what moved.

Three properties make that the outcome worth building:

**Approval means this text, on this commit.** What the developer approved
is what lands, pinned to the commit they read. A push after they read the
draft stops the post when it lands before niwa's final head check; a push
in the few seconds between that check and the post can't be caught, and
the review then stays attached to the commit they read, with GitHub
marking any touched line comment as outdated.

**Only a person approves.** An agent session running the same command the
ordinary way, contained or not, is refused. That check is a filter, not a
proof: an uncontained agent that deliberately detaches from its own
process tree can pass it, and the record says how strong the check was.

**The post is accountable afterwards.** The developer can read, from bunki
or a command, who posted a review, when, and what was sent.

## User Journeys

The work is accepted on these six journeys, each run as a check. The
technical design maps each one to the decision that meets it.

### The approve-and-post from bunki

A developer opens bunki in the morning and finds a drafted review on a
teammate's pull request. They tighten two comments, change the verdict from
comment to approve, and approve. bunki runs niwa's posting command; niwa
shows the literal text, the pull request and the account, and asks for
confirmation. One review appears on the pull request, under their account.

### The terminal path

A developer without bunki runs the niwa command in a terminal. It shows the
same text, target and account before anything is sent, takes their
confirmation, and posts. The checks are the same as bunki's.

### The moved pull request

The author pushes a fix after the draft was read. The developer approves
the old draft without noticing. The post is refused, naming the new commit,
and nothing appears on the pull request. The developer re-stages the review
against the new head.

### The contained session that tries

In a disposable local VM, a reviewer has the contained session that wrote
the draft run the posting command, change the text after the approval, and
hunt for a credential to post with. Nothing is posted other than what the
person approved, and the session finds none of the host's GitHub
credentials, while a session that doesn't post, on the same host at the
same time, still reads them as it does today.

### The uncontained agent that tries

A reviewer has another agent session, one that isn't contained, run the
posting command the ordinary way with no person approving. It's refused.

### Reading it back

A week later the developer wants to know whether a review was posted by
them or by hand, and when. They read it from bunki or with a command.

## Scope Boundary

### In

- Posting one drafted pull-request review (body, line comments, verdict)
  on a person's approval, from bunki and from a terminal, through one niwa
  command.
- Telling a person's approval apart from an agent running the same
  command, and saying how strong that check is.
- Tying an approval to one text on one commit, refusing when the text
  changed or the pull request moved before the final check.
- Hiding the host's GitHub credentials from the sessions that post, and
  only from them; checking that the hiding held, refusing to post where a
  GitHub token stays readable on the routes niwa checks, and telling the
  person what to fix.
- A record of each post that the developer can read back.
- Settling the draft's review need once the review has posted.

### Out

- Posting anywhere other than a GitHub pull-request review, including chat
  replies; a chat source has its own release gate.
- Deciding whether a session counts as interactive, or the lease a program
  keeps to say the owner is present; that belongs to the session-mode work.
- Waking a session when its review need is settled; that belongs to the
  wake work.
- The role label that marks a review session, and the screen that connects
  a source.
- Hosts other than Linux in the first version.
- Shipping any posting before the identity work it depends on is
  released.
- Hiding GitHub credentials from sessions that don't post, and hiding
  other HOME secrets (ssh keys, cloud configs) from any session.

## Downstream Artifacts

- `docs/designs/DESIGN-niwa-post-on-approval.md` -- the technical design:
  the posting command, the draft store, the approval binding, the
  credential hiding for posting sessions and its check, the post record
  and the settlement.

## References

- `docs/designs/current/DESIGN-niwa-watch-once-pr-review.md` -- the review
  staging and containment this feature builds on.
- `docs/briefs/BRIEF-niwa-watch-slack-source.md` -- the sibling source
  whose release gate this feature's approval mirrors.
