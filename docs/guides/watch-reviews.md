# Opening a staged review

Open a staged review with `niwa watch open`, passing the review's handle:

```
niwa watch open watch_acme_api_7
```

That's the way to open or resume one. It checks that the review is still worth
doing before it puts you in the session. Opening the session any other way,
with `claude attach` or from the Claude Code agents view, skips that check, and
you may find yourself working on a review whose pull request closed or was
force-pushed since it was staged.

`niwa watch --once` stages a review session for each pull request where you're
the directly requested reviewer. The session drafts a review and waits. For
each review it stages, the pass prints the handle and the command that opens
it:

```
niwa watch: staged review for acme/api#7 (handle watch_acme_api_7)
niwa watch: open it with niwa watch open watch_acme_api_7
```

A later pass that continues the review at the pull request's new head prints
the same command after its line:

```
niwa watch: continued review for acme/api#7 (handle watch_acme_api_7)
niwa watch: open it with niwa watch open watch_acme_api_7
```

## What open checks first

A staged review can go stale between watcher passes: the pull request closes,
you stop being a requested reviewer, or the author force-pushes the branch off
the commit the review was drafted against. The watcher pass catches that on its
next run, but you may open the review before it does.

So `niwa watch open` runs the same check the pass runs, on your machine, before
it attaches:

- The pull request must still be open and still request your review.
- Its head must still descend from the commit the review was staged against. A
  head that only moved forward is fine; the next pass hands the session the new
  commits. A comparison GitHub can't answer counts as fresh, since discarding a
  review on doubt would throw away good work.

When the review is fresh, open runs `claude attach` with the session's short id,
and you're in the session as if you'd attached yourself. If the pass couldn't
capture the session's id when it staged the review, open says the review is
fresh and points you at the agents view instead.

When it's stale, open prints which check failed and how to dismiss the session,
and attaches nothing. The review is kept, record and instance, because its
session is still listed in Claude Code; the next watcher pass after you dismiss
the session discards it. That's the same thing the pass would have done.

When the review's session is already gone, open discards the review the way the
pass does, runs the workspace's on-reap command if it has one, and attaches
nothing.

## When open refuses

Open never attaches to a review it couldn't check. It refuses, leaving the
review as it was, when:

- another niwa command (a watcher pass, a resume, a destroy or a reap) holds the
  review's instance; try again once it finishes,
- the review's continuation halted, which the pass keeps until you dismiss the
  session,
- GitHub can't be read, because you aren't logged in or the network is down.

## Where the check runs

The check runs in your own niwa process, never inside the review session. With
`watch_sandbox` required, the session has no network access at all, so it
couldn't reach GitHub to check anything; nothing in the session takes part.

Attaching through Claude Code directly (`claude attach`, or the agents view)
still works, but it skips this check. Open is the path that catches a stale
review before you act on it.
