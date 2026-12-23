---
schema: plan/v1
status: Active
execution_mode: coordinated
split_mode_source: intent
split_rationale: |
  Hard Constraint. The work lands in two repositories (tsukumogami/niwa and
  tsukumogami/shirabe), shirabe's posture work must wait for the session-id
  pull request tsukumogami/shirabe#2688 (branch fix/2622-posture-grant-read, now merged), and two items
  wait on owner decisions, so one pull request is impossible.
tracking_level: issues
upstream: docs/designs/DESIGN-session-grant-knowledge.md
milestone: "A dispatched session knows its grant and why"
issue_count: 11
---

# PLAN: Session grant knowledge

## Status

Active

## Scope Summary

niwa records a reason for each grant entry and delivers a sanitised authority
block to every dispatched session: in the launch prompt, and through the
instance-context hook on resume, clear and compact. shirabe's coordinate skill
reads its posture grant-first and fresh at each finishing step, keeps brief
lines that narrow a grant apart from inferred rows, and routes the steps a
session can't take to its escalation target. The block also names the
session's parent from niwa's recorded parent link and states the parent's
authority over it; the coordinate skill records the parent's later word over
brief rows and reports direction that isn't the parent's.

Two choices belonged to the owner: where a grant's reason is written, and how
a reason reaches a successor session. The owner made both on 2026-12-16, as
the PRD records. niwa#1028 carried the first and has landed; shirabe#2792
carries the second.

A session will also be able to start another session that has no parent (`niwa
dispatch --no-parent`). That option isn't built yet:
docs/plans/PLAN-peer-dispatch.md builds it, with the check answer and the
block's fifth `Parent:` form it needs, and its first step waits for this
plan's documents to land. No issue below is held open for it. Everything here that names a parent, an escalation target or
a dispatcher applies to a child; a parentless session's block names the
person running the sessions as its parent and escalation target, names its
launcher only as the session that started it, and takes no session's message
as its parent's word.

## Decomposition Strategy

Horizontal decomposition. The design changes existing code in two repositories
behind one stable interface, `niwa authority check --json`, so each layer lands
on its own instead of through a thin end-to-end slice. The design's decisions
force the groups:

- **niwa-block** (niwa#1024 to #1027). The reason fields and their seam come first
  because the renderer prints them (Decision 2), the renderer is shared by the
  launch prompt and the hook (Decision 1), and the guide documents all three.
- **shirabe-coordinate** (shirabe#2787, #2789, #2790 and #2791). Narrowing rows come before
  the posture read because the read consults them (Decision 4). Routing comes
  after the posture read because it relies on the own-worker teardown rule
  (Decision 5). shirabe#2789 also waited on the session-id pull request, which
  changed `posture-read.sh`; that pull request has merged.
  The parent's word (shirabe#2791, Decision 6) comes last because it extends
  shirabe#2787's rows and shirabe#2790's routing. The niwa side of the parent rule,
  the `Parent:` line and its statements, rides niwa#1025 to #1027.
- **shirabe-settled-steps** (shirabe#2788). The PRD amendment touches no code and
  can land any time.
- **niwa-reason-route** and **shirabe-successor** (niwa#1028 and shirabe#2792). Each
  waits on one owner choice; the reason seam from niwa#1024 is where niwa#1028
  plugs in, so nothing else changes when the choice is made.

The issues that touch `posture-read.sh`, `board-lib.sh`'s `bl_merge_posture`
and the teardown posture are shirabe#2789 (all three) and shirabe#2790 (the teardown
posture, through `teardown-handoff.sh`). They are sequenced, shirabe#2790 after
shirabe#2789, and both after the session-id pull request, so no two of them
overlap.

The niwa issues and the shirabe issues can run in parallel; shirabe reads
niwa only where niwa is present and never requires it.

## Implementation Issues

Each issue's goal and acceptance criteria live in the filed issue. The
session-id gate the shirabe posture work waited on (tsukumogami/shirabe#2688)
has merged, so it no longer appears below; the two owner-decision gates do.

| Issue | Dependencies | Complexity |
|-------|--------------|------------|
| [#1024: feat(authority): record a reason and its source for each grant entry](https://github.com/tsukumogami/niwa/issues/1024) | None | testable |
| _Add `reason` and `reason_source` to each grant entry of the authority record and check answer, behind a reason seam that returns `none`, and show them in `niwa authority show` and `niwa authority check`._ | | |
| ^_Repo: tsukumogami/niwa \| Group: niwa-block_ | | |
| [#1025: feat(authority): render the authority block and put it in the launch prompt](https://github.com/tsukumogami/niwa/issues/1025) | [#1024](https://github.com/tsukumogami/niwa/issues/1024) | critical |
| _Render the sanitised authority block from the check answer and permission mode, with the `Parent:` line in its four forms and the nine rule statements, and deliver it in the launch prompt for Claude and Codex. The line's fifth form, for a session started with no parent, comes with parentless dispatch (`niwa dispatch --no-parent`) from the same renderer._ | | |
| ^_Repo: tsukumogami/niwa \| Group: niwa-block_ | | |
| [#1026: feat(instance): print the authority block on resume, clear and compact](https://github.com/tsukumogami/niwa/issues/1026) | [#1025](https://github.com/tsukumogami/niwa/issues/1025) | testable |
| _Make `niwa instance context` print the block, `Parent:` line included, after its existing context on resume, clear and compact, never on startup. The re-delivered block takes the `Parent:` line's fifth form, for a session started with no parent, from the same renderer once parentless dispatch lands._ | | |
| ^_Repo: tsukumogami/niwa \| Group: niwa-block_ | | |
| [#1027: docs(guides): document the authority block and grant reasons](https://github.com/tsukumogami/niwa/issues/1027) | [#1024](https://github.com/tsukumogami/niwa/issues/1024), [#1025](https://github.com/tsukumogami/niwa/issues/1025), [#1026](https://github.com/tsukumogami/niwa/issues/1026) | simple |
| _Describe the block, its `Parent:` line and parent-authority statements, the reason fields and their sources, where the owner choices plug in, and that reasons must never hold credentials. The guide takes the `Parent:` line's fifth form, for a session started with no parent, when parentless dispatch lands._ | | |
| ^_Repo: tsukumogami/niwa \| Group: niwa-block_ | | |
| [#2787: feat(coordinate): record narrowing brief lines as their own rows](https://github.com/tsukumogami/shirabe/issues/2787) | None | testable |
| _Add a `narrowing` row type and row kinds in `state-schema.jq`, fix the citation splitter and cap, and let the start report confirm, change or retire inferred rows._ | | |
| ^_Repo: tsukumogami/shirabe \| Group: shirabe-coordinate_ | | |
| [#2789: feat(coordinate): read the posture grant-first at each finishing step](https://github.com/tsukumogami/shirabe/issues/2789) | [#2787](https://github.com/tsukumogami/shirabe/issues/2787) | critical |
| _Cover what the merged session-id pull request leaves of the grant-first posture read: hook text unread for a bound step, decider routing, the skipped-lookup note, unsealing, the own-worker teardown rule and a start-report notice._ | | |
| ^_Repo: tsukumogami/shirabe \| Group: shirabe-coordinate_ | | |
| [#2790: feat(coordinate): route steps a session can't take to its escalation target](https://github.com/tsukumogami/shirabe/issues/2790) | [#2789](https://github.com/tsukumogami/shirabe/issues/2789) | testable |
| _Fix need routing, teardown sealing, force-push routing, the progress table and report classification so held steps go to the escalation target, and state the manager's standing procedure. A session started with no parent takes a person as its escalation target._ | | |
| ^_Repo: tsukumogami/shirabe \| Group: shirabe-coordinate_ | | |
| [#2791: feat(coordinate): take the parent's word over brief rows and report other direction](https://github.com/tsukumogami/shirabe/issues/2791) | [#2787](https://github.com/tsukumogami/shirabe/issues/2787), [#2790](https://github.com/tsukumogami/shirabe/issues/2790) | critical |
| _Record a parent's message that changes a brief line as a `parent-word` row, honour and revoke a parent's naming of who directs in its place, report other direction to the parent, and report gate refusals of parent-directed steps. A session started with no parent takes a person as its target and treats no session's message as its parent's word: its launcher's messages are reported as other direction, and its questions go to the person._ | | |
| ^_Repo: tsukumogami/shirabe \| Group: shirabe-coordinate_ | | |
| [#2788: docs(coordinate): amend the settled-steps PRD to the grant-first rule](https://github.com/tsukumogami/shirabe/issues/2788) | None | simple |
| _Amend shirabe's coordinator authority-settled-steps PRD in its three conflicting rules: record rows that hold, a skipped lookup that holds, and teardown under settings silence._ | | |
| ^_Repo: tsukumogami/shirabe \| Group: shirabe-settled-steps_ | | |
| [#1028: feat(authority): take grant reasons from the route the owner picks](https://github.com/tsukumogami/niwa/issues/1028) | [#1024](https://github.com/tsukumogami/niwa/issues/1024) | testable |
| _Wire the reason seam to the input route the owner decides: a role declaration key, a dispatch flag, or the brief._ | | |
| ^_Repo: tsukumogami/niwa \| Group: niwa-reason-route_ | | |
| [#2792: feat(coordinate): carry grant reasons to a successor session](https://github.com/tsukumogami/shirabe/issues/2792) | [#1028](https://github.com/tsukumogami/niwa/issues/1028) | critical |
| _Implement the successor path the owner decides for grant reasons, when reasons don't resolve live from the role._ | | |
| ^_Repo: tsukumogami/shirabe \| Group: shirabe-successor_ | | |
| ^_Gate: owner-reason-route \| After: pr-niwa-niwa-block \| Before: pr-niwa-niwa-reason-route_ | | |
| ^_Gate: owner-successor-route \| After: pr-niwa-niwa-reason-route \| Before: pr-shirabe-shirabe-successor_ | | |

The `owner-reason-route` gate is met once the owner has chosen where a
grant's reason is written and the choice is recorded on the PRD's first
decision. The `owner-successor-route` gate is met once the owner has chosen
how a reason reaches a successor session and the choice is recorded on the
PRD's second decision. Both are met: the owner chose on 2026-12-16 (the
role's declaration, live for a successor, and a dispatch flag passed at each
dispatch for direct grants, a reason optional on both), and the PRD records
it as D1 and D2.

### Progress

niwa#1024, #1025, #1026, #1027 and #1028 are closed, their work merged to
niwa's main branch. shirabe#2787, #2789 and #2790 are closed, their work
merged to shirabe's main branch. shirabe#2788 and #2792 have merged
(shirabe#2922 and #2927). shirabe#2791 remains, in shirabe#2926, which is
open.

## Dependency Graph

```mermaid
graph TD
    I1024["#1024: Reason fields and seam"]
    I1025["#1025: Block renderer and launch delivery"]
    I1026["#1026: Block on resume, clear, compact"]
    I1027["#1027: Guide"]
    I2787["#2787: Narrowing rows"]
    I2789["#2789: Grant-first posture read"]
    I2790["#2790: Route steps to escalation target"]
    I2788["#2788: Settled-steps PRD amendment"]
    I1028["#1028: Reasons from the owner's route"]
    I2792["#2792: Reasons to a successor"]
    I2791["#2791: The parent's word"]

    I1024 --> I1025
    I1025 --> I1026
    I1024 --> I1027
    I1025 --> I1027
    I1026 --> I1027
    I2787 --> I2789
    I2789 --> I2790
    I1024 --> I1028
    I1028 --> I2792
    I2787 --> I2791
    I2790 --> I2791

    classDef done fill:#c8e6c9
    classDef ready fill:#bbdefb
    classDef blocked fill:#fff9c4
    classDef needsDecision fill:#d1c4e9

    class I1024,I1025,I1026,I1027,I1028,I2787,I2788,I2789,I2790,I2792 done
    class I2791 ready
```

**Legend**: Green = done, Blue = ready, Yellow = blocked, Purple = needsDecision

A `needsDecision` issue waits on an owner decision.

## Implementation Sequence

**Critical path:** niwa#1024, #1025, #1026, #1027 in niwa. In shirabe the
longest chain is shirabe#2787, #2789, #2790, #2791; the session-id pull request it waited on has merged.

**Done:** niwa#1024 to #1028, shirabe#2787, #2788, #2789, #2790 and #2792.

**Left:** shirabe#2791.

**After shirabe#2787 (the session-id pull request has merged):** shirabe#2789, then shirabe#2790, then shirabe#2791.

**After each owner choice:** both are made. niwa#1028 has landed the role key
and the `--grant-reason` flag. shirabe#2792 passes a direct grant's reason at
the successor's dispatch and checks that a role grant's reason resolves live,
passing nothing for it.
