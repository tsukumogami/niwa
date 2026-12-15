#!/usr/bin/env bash
# dispatch-worker.sh -- launch one worker and get its holding onto the record
# first.
#
# A worker that has launched but hasn't opened a pull request exists nowhere
# GitHub can show, so the record is the only place a restart or a successor
# can find it. This script writes the holding BEFORE it launches the worker
# (dispatch status `dispatching`), launches it, then rewrites the row as
# `dispatched` or `dispatch-failed`. A coordinator that dies at any point
# leaves either no worker or a row that names it. The dispatch state's gate,
# holding-recorded.sh, reads that row from the record, never a claim.
#
# The coordinator runs this script itself, in the dispatch state. koto can't:
# `niwa dispatch` clones an instance before it returns, which runs close to
# or past a default action's 30 seconds, and its success launches a session
# no later signal can take back. See references/default-action-conversion.md.
#
# Inputs, read from the session's context (never from arguments):
#
#   dispatch_topic     the topic pick chose; written fresh on the edge into
#                      dispatch_check and passed through to dispatch
#   brief_input.json   the brief input (see render-brief.sh); its topic must
#                      equal dispatch_topic, or report_topic under --rebrief.
#                      Its optional `grant` is what the worker is dispatched
#                      holding: the authorities for the landing steps the
#                      brief hands it (merge-pr, close-issue, cut-release),
#                      none when it hands it none, or `own`, which takes
#                      this coordinator's own grant (below) and is what the
#                      --successor mode sets for the successor it
#                      dispatches; here it is taken only for entry point
#                      coordinate, a lane, since a brief naming this run's
#                      own scope is refused (below). Anything else exits
#                      1 with nothing written. Its optional `continues` is
#                      the topic of the stranded holding this dispatch
#                      continues: that row alone is named in the brief (its
#                      branch and last pushed head) and retired once this
#                      one is dispatched. With no `continues` the dispatch
#                      takes no stranded row, whatever else is stranded on
#                      the unit. On a new dispatch, a `continues` that isn't
#                      a string, isn't a valid topic, is this topic, or
#                      names no stranded holding of the unit exits 1 with
#                      nothing written; a resumed `dispatching` run never
#                      refuses it and takes what it finds
#   coord/posture.json the coordinator's own `niwa authority check` answer,
#                      as posture-read.sh stored it under grant_check: `own`
#                      is its grant when its state is bound, and none
#                      otherwise, or when the key can't be read
#   the record's Run   its `coordinator` address (DC_RECORD_STATE --list),
#                      written into the input as reports_to, the address
#                      every brief tells its worker to report to; none
#                      exits 1 with nothing written
#   coord-log.sh       the run's scope, name and host, read only on a new
#   run-facts          dispatch whose entry point is coordinate and on a
#                      --rebrief whose input has role_change. A coordinate
#                      brief naming this run's own scope, as run-facts
#                      reports it, would start this run's successor, which
#                      only --successor dispatches, so it is refused, exit 1
#                      naming --successor, before the lock or any other read:
#                      at roadmap scope its first positional's scope slug
#                      (coord-log.sh slug, as the opener derives it) equals
#                      the one of the roadmap run-facts names; at discipline
#                      scope its entry_args hold `--discipline <name>` and
#                      `--host <owner/repo>`, the run's own, in either order.
#                      Facts that can't be read there exit 2, nothing written
#                      or launched: a run that can't tell whether a brief
#                      starts its successor doesn't launch it as a lane
#   the role           never the record's Run `role` row: the worker path
#                      reads none. The input's `role` is written over
#                      (input_role): manager for a coordinate brief on a new
#                      dispatch, a lane, and nothing for a worker or a
#                      --rebrief or --releg, so the invocation line carries
#                      `--role` only when this script set it.
#                      `held_rerender` and `role_change_by`
#                      are deleted from every input: only this script writes
#                      them (docs/designs/DESIGN-coordinator-named-roles.md,
#                      Decision 2). niwa dispatch is passed no --role of its
#                      own: the role travels in the prompt's invocation
#   role_change        --rebrief of a held coordinate lane only: the new role,
#                      manager or director, rendered as `--role <new>
#                      --role-change-by <the record's coordinator address>
#                      --role-change-source dispatcher` (PRD R5). Refused,
#                      exit 1 with nothing written, on a new dispatch, a
#                      successor, --releg, a worker holding, or any other
#                      value, or on a --rebrief of a brief naming this
#                      run's own scope
#   --session          the coordinator run itself, written into the input as
#                      dispatcher_session, over any value the input gave: the
#                      run a leg names as its requester, and the run a
#                      message-path worker records as its dispatcher
#                      (render-brief.sh), so a re-brief names the run that
#                      rendered it
#   report_topic       --rebrief: the worker whose report needs a fix;
#                      --releg: the worker whose leg was spent
#   coord/pick.json    the units pick_facts listed; the brief input's unit
#                      must be a form pick reads as covering one of them
#                      (dispatch-common.sh dc_unit_forms: a feature's tag or
#                      `<tag>: <title>`, an issue's `#<n>` or
#                      `<host>#<n>`), else exit 1 at step 3, before anything
#                      is written, naming the forms that would match. Read
#                      only for a new dispatch: a resumed one's holding
#                      already records its unit, and --rebrief writes no
#                      holding. A unit pick marked paused (its `paused`
#                      set, or `paused_all` set) exits 10 before anything is
#                      written: the dispatch check can't name a new
#                      dispatch's unit, so this is where a unit's pause holds
#                      one (docs/designs/current/DESIGN-coordinate-paused-state.md,
#                      Decision 1); so does a unit pick marked
#                      verdict_owed, a milestone whose verdict is owed
#                      (docs/designs/DESIGN-milestone-verdicts.md)
#
# The run, in order, under a per-topic lock:
#
#   1. Read the topic's holding. `dispatched`: print already-dispatched, exit
#      0. `dispatch-failed` or `stranded`: exit 3 (such a topic is
#      re-dispatched under a new topic, by the coordinator's choice).
#      `dispatching`: an earlier run
#      stopped partway. When `niwa list --json` shows the topic's session, go
#      to step 7 and confirm; otherwise re-check and re-render the brief
#      (steps 3 and 4, reusing the recorded return path, so no second leg) and
#      launch at step 6. This applies within the dispatch of the same topic
#      in the same run; once dispatch_check has seen the row, it refuses the
#      topic as duplicate-topic, and a later run's reconcile settles the row
#      instead (reconcile-settle.sh).
#   2. Refuse a topic a live session already uses (exit 5): koto session names
#      are machine-wide, so a second worker on one topic would collide.
#   3. Check the brief input (render-brief.sh), the entry point's target
#      requirement included. A refusal exits 1 with nothing written
#      anywhere; a target visibility that can't be read exits 2, also with
#      nothing written. On a resumed `dispatching` run the row and leg
#      already exist, so a refusal here (a target whose visibility changed
#      since) leaves them for the next run or reconcile. The brief itself is written after step 4, so
#      it shows the same invocation, --koto-leg included, as the prompt.
#   4. Open the leg, when references/entry-points.tsv gives the entry point
#      one: a one-leg koto request whose leg is the skill's own leg name,
#      admitting its templates and pinning the listed inputs. The return path
#      is `<request-id>:<leg>`, and `--koto-leg=<request-id>:<leg>` joins the
#      worker's invocation. Otherwise the return path is `message`.
#   5. Write ahead: the holding row with dispatch status `dispatching`, branch
#      empty (not yet known) and the pull request cell empty, the record's
#      "none yet". A run that stops between steps 4 and 5, this write failing
#      or refused included, releases the leg it opened: the request is
#      abandoned, its leg key marked `spent`, and stderr names both, so a
#      re-run of the topic starts with no leg left open (shirabe#1756). Once
#      the row is written, the topic's earlier leg keys still reading `open`
#      whose request is no longer open are marked `replaced` (shirabe#1759).
#   6. Launch: `niwa dispatch "<prompt>" --name <topic> --detach` from the
#      workspace root, under a deadline (DISPATCH_DEADLINE_SECS, default 300),
#      plus `--brief <brief> --skill shirabe:<entry point>` when the installed
#      niwa lists both flags in `niwa dispatch --help`. When it lists
#      `--grant`, the worker's grant goes on as one `--grant <authority>` per
#      authority, and none at all for a worker granted nothing; when it
#      doesn't, no grant goes on and the brief says the worker holds no named
#      authority (the grant is settled before the brief renders, so the brief
#      names exactly what the launch asks for). When it lists `--parent-from`
#      and this script runs inside a niwa instance (the first directory at or
#      above the current one holding .niwa/instance.json), `--parent-from
#      <that instance root>` goes on too, so the worker's record names this
#      coordinator's dispatch as its parent. niwa refuses a grant wider than
#      its dispatcher's; that refusal is the one this script reports as such
#      (exit 11), and nothing retries it with another grant. The input's
#      `launch` field (render-brief.sh holds each value to a fixed set, and a
#      profile to niwa's profile-name grammar) adds `--model <model>`,
#      `--permission-mode <mode>` and
#      `--accept-session-messages` (or `--accept-session-messages=false`), each
#      only when the help lists that flag; one it doesn't is left off with a
#      stderr line naming it. Every launch, a worker's or a coordinator's,
#      asks for `--purpose <purpose>`: the input's `launch.purpose`
#      (`delivery` or `evaluation`), else `delivery`. It too goes on only
#      when the help lists it, and is otherwise left off with one stderr line
#      naming it. With no `launch` the launch is otherwise as it was.
#      `--profile <name>` goes on when the help lists it: the input's
#      `launch.profile`, else `coordinator` for an entry point of coordinate
#      and nothing for any other worker. A coordinator's prompt starts with
#      its invocation on a line of its own, then `<authority> Work in
#      <owner/repo>. Stop at: <last checkpoint> Read <brief> for your
#      complete task brief, then do it.`, since under that profile the
#      leading slash command is the only way its skill loads. Any other
#      worker's prompt is `<authority> Run `<invocation>` in <owner/repo>,
#      and stop at: <last checkpoint> Read <brief> ...`, as before. When
#      niwa refuses the defaulted `coordinator` as a profile the workspace
#      doesn't declare, or one its agent can't take (it refuses before
#      provisioning anything), the launch runs once more without it; a
#      profile the input named is never dropped that way: niwa refusing it,
#      as one the workspace doesn't define, is a failed launch here (exit 4).
#   7. Confirm: on success, rewrite the row `dispatched` and print the session
#      name niwa reported, which the coordinator uses to message the worker
#      and never records. A rework Work row on the unit (a milestone a
#      confirmed changes-needed verdict or reopen sent back, whose text the brief
#      quoted) is removed then, with state-stored-set.sh --done --kind rework;
#      a failed removal is reported on stderr and the dispatch still
#      succeeds. On a failure or the deadline, look for the topic's
#      session in `niwa list --json` before concluding anything: found means
#      it launched (confirm it); not found means it didn't (rewrite the row
#      `dispatch-failed`, abandon the request, exit 4); a listing that can't be
#      read leaves `dispatching` and exits 6 for the next run or reconcile.
#      A confirmed launch also sends one `dispatched` event through
#      scripts/emit-event.sh (docs/designs/DESIGN-fleet-cost-emit.md), run as
#      a child whose output and status are ignored: the leg's request and
#      leg, the time this run opened it (none on a resumed run), the topic,
#      the scope slug the session name carries, this session, the roadmap
#      pick_facts names (a new dispatch only), the Unit's milestone tag, the
#      holding's entry point, repository and mode, the agent session id
#      niwa's `Dispatched session` line names, and the dispatch_id of the
#      listing row when the confirm came from the listing. A field the run
#      doesn't have is left out. Nothing that launches no worker (already
#      dispatched, --rebrief, --releg, --releg-imported, a sent execution)
#      sends it.
#
# A topic's session is matched by its whole name, never by prefix (see
# dc_session_matches). niwa doesn't yet report the launched handle
# machine-readably (niwa#325), so the name comes from the `session name:` line
# of its output, or from `niwa list --json`'s session_name.
#
# --rebrief re-renders a held worker's brief after a report that needs a fix.
# It reads report_topic, takes the repository, entry point and flags from that
# topic's holding row rather than from the brief input or the report, writes
# the brief over the old one, and launches nothing. A leg carries one result,
# which the report just used, so the holding moves to the message path (its
# spent request is abandoned) and its `dispatched` date, which records when
# the worker was last briefed, is updated. The leg's key keeps the session
# bound to it, stamped `rebriefed`, so the land step still reads the round
# the worker records there (stamp_rebriefed). The coordinator then sends the
# worker a message pointing at the brief. A held coordinate lane's re-brief
# carries no --role, since it isn't a new dispatch: the lane continues the
# role its record holds, so a plain re-brief never undoes a change. Its
# opener line tells it to write the invocation's tokens into a fresh args
# file first, and only an input's role_change puts a role, with the change
# flags, on its invocation line.
#
# A waiting unit is the exception (rebrief_waiting). When the holding's leg
# holds the worker's promoted result and its payload's `question` names one
# question or several (a run stopped at its waiting terminal), --rebrief
# reads each with koto decisions history. All still open: exit 9, nothing
# written, since the unit waits on them and is neither re-briefed nor redone.
# Any closed: the unit's entry point is run again under a new leg, as --releg
# replaces one: the request is opened, the brief is rendered with the new
# --koto-leg and `answered_question` naming the closed questions
# (render-brief.sh puts them in the Goal), and the holding's return path and
# date are rewritten, so the worker's next invocation continues its waiting
# run with the answer. It prints brief=, leg= and, when the listing finds the worker,
# session=. The input's own `answered_question` is never used: this script
# deletes it from every input and writes it only here, from koto.
#
# send_execution. A topic held `dispatched` at phase `scoping-ahead`, reached
# from a pick whose choice is send_execution for that topic (the latest
# `pick` evidence in the session log), is sent its execution rather than
# reported already dispatched (shirabe#553). The brief input is the
# execution's: its phase must read `executing` and its entry point must
# differ from the holding's, else exit 1 with nothing written. The brief is
# rendered from it; a new leg is opened when the execution's entry point
# takes one (the scoping leg is spent, and any request still open under the
# topic's coordinator is abandoned first), else the return path is
# `message`; and the holding is rewritten with the new entry point, mode,
# phase `executing`, return path and today's date, its unit, repository,
# branch and pull request kept. Nothing is launched: the coordinator messages
# the worker's existing session the brief, whose name is printed when the
# listing finds it. The record step then confirms the phase moved.
#
# --releg replaces a leg spent before its worker reported (shirabe#506): one
# cancelled, refused at the entry point's preflight, abandoned, or missing,
# with no promoted result on it. The holding must be `dispatched` on a leg,
# with no pull request. Its entry point, repository and flags come from the
# holding; the brief input supplies the rest of the brief, as for --rebrief.
# Every request still open under the topic's coordinator is abandoned, a new
# one-leg request is opened, the brief is rendered with the new
# --koto-leg, and the holding's return path and date are rewritten. The
# worker is not retired and nothing is launched: the coordinator messages its
# session the brief, to run its entry point again on the new leg. A leg still
# open, or one holding a promoted result (the worker reported), is not spent
# early: exit 9 with nothing written.
#
# Every leg this script opens is written to the coordinator's own session as
# the key legs/<request>/<leg> (dispatch-common.sh dc_leg_put), state `open`,
# with the worker's topic and the leg's declaration (its templates and pinned
# inputs), on either store (PRD R13). A leg a new one replaces (--releg, an
# execution sent) is marked `replaced`, and a failed launch's leg `spent`. A
# leg opened by a run that exits before any holding names it (a dispatch, a
# --releg or a sent execution whose row write fails) has its request
# abandoned and its key marked `spent` too, whatever the exit code. A plain
# dispatch, once its row names the new return path, marks the topic's earlier
# keys still reading `open` `replaced` when their request is no longer open
# (the one it abandoned, or one an earlier re-dispatch left), as --releg does
# (replace_left_legs; shirabe#1759).
#
# --releg-imported <topic> re-attaches a worker that moved here with the
# coordinator's session (`koto session import`) to a new request on this host,
# whose request store never held the old one (docs/designs/DESIGN-coordinator-
# session-record.md, Decision 7). It reads no brief input and launches
# nothing. The holding must be dispatched on a leg whose key names <topic>,
# with the bound child's session name recorded (wait-target.sh writes it), and
# that session must be on this host, bound to no open leg here, compiled from
# one of the templates the holding's entry point admits, and holding the
# pinned inputs the key declared. The leg's name, its template set and the
# names of its pinned variables are recomputed from the holding's entry
# point, never read from the key. The pinned values do come from the key,
# which recorded them at dispatch: they were taken from the brief's
# positional argument (a topic slug or a PLAN's slug), which no holding cell
# carries. The child's own variables must equal them, and koto's `request
# attach` checks the child against the new request's declaration again. The steps, each idempotent: open the new request and
# write it into the old key as `releg-pending`; attach the child; write the
# new key `open` (from the old request); rewrite the holding's return path;
# mark the old key `relegged`. A re-run finds whichever step is missing and
# finishes it, so a crash leaves no leg bound to nothing and never two
# bindings. A refusal after the new request opened abandons it and sets the
# old key back to `open`.
#
# --successor dispatches this run's own successor, the coordinator that takes
# the run over (docs/designs/DESIGN-coordinate-successor-role.md). The
# coordinator runs it from the hub, or at discipline scope from rotation_end,
# at any unit state: it reads no pick fact, no coord/pick.json, no
# dispatch_topic and no brief_input.json, so an owed verdict, a pause, a
# parked decision or an empty scope doesn't stop it. Its
# input is successor_input.json, from the session's context: a brief input
# (render-brief.sh) with its topic, authority, goal, checkpoints, acceptance
# and any of the optional fields, and no role, scope or repository to type.
# The run, in order:
#
#   1. Read the input and the run's facts: the scope, name and host from
#      coord-log.sh run-facts and, at roadmap scope, the ROADMAP variable from
#      coord-log.sh vars. Facts that can't be read, a ROADMAP, discipline name
#      or host that fails its variable's pattern or starts with `-`, an input
#      entry point other than coordinate, an input `entry_args` or `repo` that
#      differs from the derived one token for token, an input `role_change`,
#      a role word in the coordinator's own text, a record with no
#      `coordinator` address, and a record with no Run
#      `role` row (the message names `state-stored-set.sh --session <run>
#      --run role`) each exit 1 with nothing written. The input then gets the
#      derived `entry_args` (`[<ROADMAP>]`, or `["--discipline",
#      <DISCIPLINE>, "--host", <HOST_REPO>]` at discipline scope) and `repo`
#      (HOST_REPO), `role` the record's row, `successor: true`, `grant: own`
#      (resolved as above), `unit` naming the scope, `phase: executing`, an
#      empty run mode, `reports_to` and `dispatcher_session`, over anything
#      it gave.
#      The role word is `managers?` or `directors?` as a whole word in any
#      case (what `grep -iw` calls a word: letters, digits and underscores),
#      so `co-director` is one and `directory` or `task_manager` isn't. The
#      nine fields the coordinator writes are read in this order:
#      `authority`, `goal`, `checkpoints`, `acceptance`, `decisions` (each
#      `decision` and `by`), `read_first`, `out_of_scope`, `standing_rules`
#      and `surfaces` (each `surface` and `coordinator`), and the first
#      string holding one names its field and the string, cut at 80
#      characters. A successor brief names its role only on its invocation
#      line, which this script builds from the record's role row; the topic
#      isn't read.
#   2. Under the run's lock ($BRIEFS/.successor.<run>.lock), settle the Run
#      `successor` row (dc_successor_settle): a `dispatching` row whose
#      session niwa lists is written `dispatched`, and a `dispatched` row
#      whose session a listing that was read doesn't show is written
#      `stranded`, each with its entry. An unlisted `dispatching` row, and
#      any row when the listing can't be read, stays as it is. A settle
#      write the record refuses exits 8 (no open record, or a directed
#      transition) or 2.
#   3. Then the row as settled decides. A `dispatching` or `dispatched` row
#      under another topic is a successor still pending: exit 12, nothing
#      written, printing `a successor is pending: ` and
#      dc_successor_pending_msg's sentence for the row and what the listing
#      showed. A listed row names its session; an unlisted `dispatching` row
#      names the --successor command and the topic that finish it; and when
#      the listing can't be read the sentence says whether the session is
#      live isn't known, so an unread listing never reads as a live
#      successor. The reconcile report's `Successor pending:` line ends in
#      the same sentence. A re-run with the row's own
#      topic resumes that dispatch: a listing that can't be read exits 6 with
#      the row unchanged; a `dispatched` row (confirmed before, or settled
#      just now) prints `session=<name>` and exits 0 with no write or launch;
#      an unlisted `dispatching` row is launched again under the same row,
#      with no second `dispatching` write. A `dispatch-failed` or `stranded`
#      row of this topic exits 3 (a new attempt takes a new topic), and one
#      of another topic lets a new topic through. Only a dispatch that would
#      launch gets past this, a new topic or an unlisted `dispatching` row
#      of this one, and it then runs `decision-next.sh --session <run>
#      --owed dispatch`, which seals and writes nothing. When that prints
#      `unrecorded-open`, `unrecorded-answer`, `unrecorded-evidence` or
#      `unrecorded-raise`, a decision arrival the record hasn't taken yet,
#      the mode stops with code 13, naming the rule and the write that
#      records it, with nothing written beyond the settle; any other line
#      (`none`, or a rule from `withdraw` on) lets it go on, so a parked
#      decision, a proposed entry or an owed verdict still doesn't stop a
#      successor. A `decision-next.sh` that exits non-zero exits 2 naming
#      that exit, also with nothing written beyond the settle. A live
#      session using the topic exits 5. The brief input is checked
#      (render-brief.sh --stdout, no --units): a refusal exits 1 with
#      nothing written.
#   4. Write ahead: the Run `successor` row reads `dispatching <topic>
#      <date>`, set by this run (state-stored-set.sh --successor), whose entry
#      names the topic, the brief's path and the role. A refusal of the write
#      exits 8 (no open record, or a directed transition) or 2 (the row as it
#      stands doesn't allow it, named on stderr).
#   5. Render the brief and launch `niwa dispatch` as a worker's step 6 does,
#      with `--skill shirabe:coordinate` and a coordinator's profile and
#      prompt: the invocation on its own line, then `<authority> Work in
#      <owner/repo>. Stop at: <last checkpoint> Read <brief> for your
#      complete task brief, then do it.`
#   6. Confirm as a worker's step 7 does, rewriting the row `dispatched` or
#      `dispatch-failed` (exit 4, or 11 for niwa's never-wider refusal); a
#      listing that can't be read leaves it `dispatching` (exit 6). A
#      `dispatched` write the record refuses (10) because a successor took
#      the run over (coord-log.sh fence names it) is a success: the mode
#      prints `session=<name>` and `taken_over=<successor run>` and exits 0.
#      Refused with no fence, it exits 8.
#
# No Holdings row, leg or leg key is written for a successor, and no
# dispatched event is sent.
#
# Usage:
#   dispatch-worker.sh --session <koto-session> [--rebrief | --releg]
#   dispatch-worker.sh --session <koto-session> --releg-imported <topic>
#   dispatch-worker.sh --session <koto-session> --successor
#
# Output: `already-dispatched`, or `session=<name>` for a launched worker or
# successor (and `taken_over=<successor run>` after it when the successor's
# confirm met a takeover's fence), or
# `brief=<path>` for --rebrief, or `brief=<path>` and `leg=<request>:<leg>`
# (and `session=<name>` when the listing finds it) for --releg, a sent
# execution and a --rebrief of a waiting unit whose question was answered, or `leg=<request>:<leg>` and `child=<session>` for
# --releg-imported; reasons on stderr.
#
# Exit codes:
#   0  dispatched, confirmed, already dispatched, re-briefed, a leg
#      replaced (--releg), or an execution sent
#   1  brief refused, a role_change refused, a coordinate brief on the
#      worker path naming this run's own scope, as coord-log.sh run-facts
#      reports it (the message names --successor, the one route to a
#      successor), a --successor input refused, whose run records no role
#      or whose run's facts can't be read, a --successor input whose coordinator's text names
#      manager or director (names the field), a send_execution brief input that isn't the
#      execution's, a /shirabe:deliver or /shirabe:scope brief for a unit
#      whose scoping landed (pick's follow_up), or a new dispatch whose
#      `continues` names no stranded holding of its unit; nothing written
#   2  usage, mismatched topic, no workspace root, a failed read or write,
#      or, on the worker path, coord-log.sh run-facts that can't be read
#      (names its exit) where a coordinate brief or a role_change needs it
#   3  the topic already failed or is stranded; dispatch under a new topic
#   4  the launch failed; the row says dispatch-failed
#   5  a live session already uses the topic
#   6  the launch outcome is unknown; the row stays dispatching (for a
#      --successor re-run of the row's own topic, niwa list can't be read
#      to settle it, and the row stays as it was)
#   7  another run holds this topic's lock
#   8  the record refused the write (no open record, or a directed transition
#      in the run log): the run must restart before it writes again
#   9  --releg on a leg that isn't spent early (still open, holding the
#      worker's promoted result, or resolved by hand as a success), on a
#      holding that links a pull request, or for an entry point that takes no
#      leg; a send_execution whose scoping leg a worker is still bound to;
#      a --rebrief of a unit whose leg's result waits on a question koto
#      still reads open; nothing written. --releg-imported refused: the holding isn't
#      dispatched on a leg, its leg key is missing, names another worker or
#      is in no state to re-leg, its request is held on this host, no child
#      is recorded, the child's name fails the grammar, it isn't on this
#      host, it is bound to another leg, its template or pinned inputs differ
#      from the declaration, or koto refused the attach; nothing is left
#      half-done
#   10 a new dispatch of a unit a pause holds, a decision parks or whose
#      milestone verdict is owed, as pick
#      marked it; nothing written (submit `dispatched: paused`)
#   11 niwa refused the launch because the grant asked for is wider than the
#      dispatcher's (every line of its refusal contains `is wider than the
#      dispatcher's grant:`, which is printed); the row says
#      dispatch-failed and the request is abandoned. Report the refusal:
#      don't dispatch the unit again asking for more
#   12 a successor is pending (names its status and topic): the Run
#      successor row reads dispatching or dispatched under another topic;
#      nothing written. stderr is `a successor is pending: ` and
#      dc_successor_pending_msg's sentence
#   13 a decision arrival is unrecorded (names the rule and the write that
#      records it); nothing written
#
# Environment: KOTO, NIWA (the binaries), DC_RECORD_HOLDING (the record's
# script), DISPATCH_DEADLINE_SECS. bash 3.2; needs jq.
set -uo pipefail

PROG=dispatch-worker
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=dispatch-common.sh
. "$HERE/dispatch-common.sh"

KOTO="${KOTO:-koto}"
NIWA="${NIWA:-niwa}"
DEADLINE="${DISPATCH_DEADLINE_SECS:-300}"
RE_REQ="$DC_RE_REQ"
# The repository's one event helper, found from this script's own directory;
# nothing in the environment names another.
EMIT="$HERE/../../../scripts/emit-event.sh"

die() { printf '%s: %s\n' "$PROG" "$2" >&2; exit "$1"; }
usage() { die 2 "usage: $PROG --session <koto-session> [--rebrief | --releg | --releg-imported <topic> | --successor]"; }

SESSION=""
REBRIEF=0
RELEG=0
IMPORTED=""
SUCCESSOR=0
while [ $# -gt 0 ]; do
    case "$1" in
        --session) [ $# -ge 2 ] || usage; SESSION="$2"; shift 2 ;;
        --successor) SUCCESSOR=1; shift ;;
        --rebrief) REBRIEF=1; shift ;;
        --releg) RELEG=1; shift ;;
        --releg-imported) [ $# -ge 2 ] || usage; IMPORTED="$2"; shift 2 ;;
        *) usage ;;
    esac
done
[ -n "$SESSION" ] || usage
[ "$REBRIEF$RELEG" != 11 ] || usage
[ -z "$IMPORTED" ] || [ "$REBRIEF$RELEG" = 00 ] || usage
[ "$SUCCESSOR" = 0 ] || { [ "$REBRIEF$RELEG" = 00 ] && [ -z "$IMPORTED" ]; } || usage
command -v jq >/dev/null || die 2 "jq is not on PATH"

WORK=$(mktemp -d "${TMPDIR:-/tmp}/dispatch-worker.XXXXXX") || die 2 "cannot make a scratch directory"
LOCK=""
# The leg open_leg opened that no holding names yet, as <request>:<leg>. A run
# that exits before its row is written releases it (release_unclaimed), under
# the lock still, so no leg is left open with nothing to answer it.
UNCLAIMED=""
cleanup() {
    [ -n "$UNCLAIMED" ] && release_unclaimed
    rm -rf "$WORK"
    [ -n "$LOCK" ] && rm -rf "$LOCK"
}
trap cleanup EXIT

ctx() { "$KOTO" context get "$SESSION" "$1"; }

# --- inputs ------------------------------------------------------------------------

# read_inputs: the brief input, the topic and the address every brief gives.
# --releg-imported renders no brief, so it reads none of them.
read_inputs() {
    INPUT="$WORK/brief_input.json"
    ctx brief_input.json >"$INPUT" || die 2 "cannot read brief_input.json from the session's context"
    jq -e 'type == "object"' "$INPUT" >/dev/null || die 2 "brief_input.json is not a JSON object"
    IN_TOPIC=$(jq -r '.topic // "" | strings' "$INPUT")

    if [ "$REBRIEF" = 1 ] || [ "$RELEG" = 1 ]; then
        TOPIC=$(ctx report_topic) || die 2 "cannot read report_topic from the session's context"
    else
        TOPIC=$(ctx dispatch_topic) || die 2 "cannot read dispatch_topic from the session's context"
    fi
    dc_valid_topic "$TOPIC" || die 2 "the topic in context isn't a valid topic: $TOPIC"
    [ "$IN_TOPIC" = "$TOPIC" ] || die 2 "brief_input.json names topic [$IN_TOPIC], not [$TOPIC]"

    # The address the brief tells the worker to report to is the record's:
    # its Run section's `coordinator`, the address messages to this
    # coordinator reach (shirabe#610). The koto session name in
    # dispatcher_session is no address. It is written into the input every
    # brief renders from, over any value the input gave; a record that names
    # no address refuses the dispatch.
    bash "$DC_RECORD_STATE" --list --session "$SESSION" >"$WORK/state.json" 2>"$WORK/state.err" ||
        die 2 "cannot read the record's Run section: $(head -1 "$WORK/state.err")"
    ADDRESS=$(jq -r '[(.run // [])[] | select(.key == "coordinator") | .value][0] // empty' "$WORK/state.json") ||
        die 2 "the record's Run section is not state-stored-set.sh's JSON"
    if [ -z "$ADDRESS" ]; then
        printf '%s: refused: the record names no coordinator address for the brief to give the worker; set it with state-stored-set.sh --session %s --run coordinator <address> --by <who>\n' "$PROG" "$SESSION" >&2
        exit 1
    fi
    # The dispatcher a brief names is this run, the one rendering it: a
    # message-path worker records it as its dispatcher, so after a re-brief,
    # or once a carried or imported run has taken over, it names the run that
    # rendered the new brief, whatever an older input said. A new leg's
    # --requested-by is read from the same field, so it names this run too.
    # answered_question is this script's alone (rebrief_waiting, from koto),
    # so an input's own is deleted.
    jq --arg a "$ADDRESS" --arg s "$SESSION" '.reports_to = $a | .dispatcher_session = $s | del(.answered_question)' "$INPUT" >"$WORK/in.json" \
        && mv "$WORK/in.json" "$INPUT" || die 2 "jq failed"
    input_role
}

# input_role: the role of the coordinator a brief starts, written into the
# input as `role` over anything it gave, before resolve_grant
# (docs/designs/DESIGN-coordinator-named-roles.md, Decision 2). The render
# fields `held_rerender`, `role_change_by` and `successor` are this script's
# alone (`successor` only --successor's), so they are deleted from every
# input first. The worker path reads no Run `role` row. Then:
#   - an entry point other than coordinate: `role` is deleted, so a worker
#     brief has no role line, and the run's facts aren't read;
#   - coordinate on a new dispatch, naming this run's own scope (own_scope,
#     from coord-log.sh run-facts): refused, exit 1, since it would start
#     this run's successor, which only --successor dispatches;
#   - coordinate naming any other scope, on a new dispatch: a lane, `manager`;
#   - --rebrief and --releg: deleted here and settled again from the holding
#     row's entry point, in the jq that builds the re-render's input.
# The input's `role_change` (a --rebrief of a held coordinate lane only) is
# refused here on a new dispatch, a --releg, a brief naming this run's own
# scope, or with a value other than manager or director; on a worker holding
# the --rebrief refuses it. Each refusal exits 1 before anything is written
# or launched. The facts are read only for a coordinate brief on a new
# dispatch and for a role_change on a --rebrief, and when they can't be read
# there the dispatch exits 2 with nothing written. This runs inside
# read_inputs, so all of it comes before the topic's lock, the holding read,
# the live-session check and pick's unit checks.
input_role() {
    local ep change role
    ep=$(jq -r '.entry_point // "" | strings' "$INPUT") || die 2 "jq failed"
    if jq -e 'has("role_change")' "$INPUT" >/dev/null; then
        change=$(jq -r '.role_change | tojson | .[0:60]' "$INPUT")
        if ! jq -e '.role_change | IN("manager", "director")' "$INPUT" >/dev/null; then
            printf '%s: refused: role_change: manager or director, not %s\n' "$PROG" "$change" >&2
            exit 1
        elif [ "$RELEG" = 1 ]; then
            printf '%s: refused: role_change: %s goes only on a --rebrief of a held coordinate lane, never with --releg, which no coordinate holding reaches\n' "$PROG" "$change" >&2
            exit 1
        elif [ "$REBRIEF" != 1 ]; then
            printf '%s: refused: role_change: %s on a new dispatch, which starts a lane as a manager; a change goes on a --rebrief of the held lane\n' "$PROG" "$change" >&2
            exit 1
        fi
        own_scope
        case "$OWN_SCOPE" in
            roadmap\ *)
                printf "%s: refused: role_change: %s on a brief whose positional names this run's own roadmap, a successor's, and a predecessor isn't above its successor\n" "$PROG" "$change" >&2
                exit 1 ;;
            discipline\ *)
                printf "%s: refused: role_change: %s on a brief whose entry_args name this run's own %s, a successor's, and a predecessor isn't above its successor\n" "$PROG" "$change" "$OWN_SCOPE" >&2
                exit 1 ;;
        esac
    fi
    if [ "$REBRIEF" = 1 ] || [ "$RELEG" = 1 ]; then
        jq 'del(.role, .held_rerender, .role_change_by, .successor)' "$INPUT" >"$WORK/in.json" && mv "$WORK/in.json" "$INPUT" || die 2 "jq failed"
        return 0
    fi
    if [ "$ep" != coordinate ]; then
        role=""
    else
        own_scope
        if [ -n "$OWN_SCOPE" ]; then
            printf "%s: refused: this coordinate brief names this run's own %s, so it would start this run's successor; dispatch a successor with dispatch-worker.sh --session %s --successor and its input in successor_input.json\n" "$PROG" "$OWN_SCOPE" "$SESSION" >&2
            exit 1
        fi
        role=manager
    fi
    jq --arg r "$role" 'del(.role, .held_rerender, .role_change_by, .role_change, .successor) | if $r == "" then . else .role = $r end' "$INPUT" >"$WORK/in.json" \
        && mv "$WORK/in.json" "$INPUT" || die 2 "jq failed"
}

# own_scope: whether the input's entry_args name this run's own scope, as
# coord-log.sh run-facts reports it, never as the session name carries it.
# OWN_SCOPE is `roadmap <the first positional>` when that positional's
# roadmap scope slug (coord-log.sh slug, as the opener derives it) equals the
# one of the roadmap run-facts names, `discipline <name> on <owner/repo>`
# when entry_args hold `--discipline <name>` and `--host <owner/repo>`, the
# run's own, in either order, and empty otherwise. Facts that can't be read,
# or that name no scope this script knows, exit 2 with nothing written.
OWN_SCOPE=""
own_scope() {
    local facts rc scope name host pos slug run_slug
    OWN_SCOPE=""
    facts=$(bash "$DC_COORD_LOG" run-facts --session "$SESSION" 2>"$WORK/facts.err")
    rc=$?
    [ "$rc" = 0 ] || die 2 "this run's facts can't be read (coord-log.sh run-facts exit $rc: $(head -1 "$WORK/facts.err")), so whether this coordinate brief starts this run's successor can't be told; nothing is written or launched"
    scope=$(jq -r '.scope // "" | strings' <<<"$facts") || die 2 "coord-log.sh run-facts printed no JSON"
    name=$(jq -r '.name // "" | strings' <<<"$facts")
    host=$(jq -r '.repo // "" | strings' <<<"$facts")
    [ -n "$name" ] || die 2 "coord-log.sh run-facts names no scope name"
    case "$scope" in
        roadmap)
            pos=$(jq -r '(.entry_args // [])[0] // "" | strings' "$INPUT") || pos=""
            case "$pos" in '' | -*) return 0 ;; esac
            slug=$(basename -- "$pos" .md)
            slug=$(bash "$HERE/coord-log.sh" slug --scope roadmap --name "${slug#ROADMAP-}") || die 2 "cannot derive the scope slug of $pos"
            run_slug=$(bash "$HERE/coord-log.sh" slug --scope roadmap --name "$name") || die 2 "cannot derive the scope slug of this run's roadmap $name"
            [ "$slug" != "$run_slug" ] || OWN_SCOPE="roadmap $pos"
            ;;
        discipline)
            if jq -e --arg d "$name" --arg h "$host" '(.entry_args // []) as $a
                | ($a | type) == "array"
                  and any(range(0; ($a | length) - 1); $a[.] == "--discipline" and $a[. + 1] == $d)
                  and any(range(0; ($a | length) - 1); $a[.] == "--host" and $a[. + 1] == $h)' "$INPUT" >/dev/null 2>&1; then
                OWN_SCOPE="discipline $name on $host"
            fi
            ;;
        *) die 2 "coord-log.sh run-facts names no scope this script knows: [${scope:0:40}]" ;;
    esac
}

# successor_inputs: --successor's input, its scope built from the run's facts
# (the header's step 1). Every refusal exits 1 before anything is written.
# RE_ROADMAP is the template's ROADMAP variable pattern (koto-templates/
# coordinate.md) without its empty alternative; keep the patterns in step.
RE_ROADMAP='^docs/roadmaps/(([^/.][^/]*|\.[^/.][^/]*|\.\.[^/]+)/)*ROADMAP-[A-Za-z0-9._-]+\.md$'
RE_HOST='^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'
# RE_DISCIPLINE and RE_HOST are the template's DISCIPLINE and HOST_REPO
# patterns, DISCIPLINE's without its empty alternative.
RE_DISCIPLINE='^[a-z0-9][a-z0-9-]*$'
successor_refuse() { printf '%s: refused: %s\n' "$PROG" "$1" >&2; exit 1; }
# successor_role_words: the nine fields the coordinator writes, in the
# header's order, name no role; the first string that does is refused (the
# header's step 1). Oniguruma's \b is grep -w's word edge: letters, digits
# and underscores are word characters.
successor_role_words() {
    local hit
    hit=$(jq -r '
        def strs($f; v): (v | strings | [$f, .]), (v | arrays | .[] | strings | [$f, .]);
        def pairs($f; ks): (.[$f] // [] | arrays | .[] | objects | . as $o | ks[] | $o[.] | strings | [$f, .]);
        [ strs("authority"; .authority), strs("goal"; .goal),
          strs("checkpoints"; .checkpoints), strs("acceptance"; .acceptance),
          pairs("decisions"; ["decision", "by"]),
          strs("read_first"; .read_first), strs("out_of_scope"; .out_of_scope),
          strs("standing_rules"; .standing_rules),
          pairs("surfaces"; ["surface", "coordinator"]) ]
        | map(select(.[1] | test("\\b(managers?|directors?)\\b"; "i")))
        | first // empty
        | "\(.[0]): a successor brief names its role only on its invocation line, and this text names manager or director: [\(.[1][0:80])]"' "$INPUT") ||
        die 2 "cannot read successor_input.json's fields"
    [ -z "$hit" ] || successor_refuse "$hit"
}
successor_inputs() {
    local ep facts vars scope name host roadmap args role rc
    INPUT="$WORK/successor_input.json"
    ctx successor_input.json >"$INPUT" || die 2 "cannot read successor_input.json from the session's context"
    jq -e 'type == "object"' "$INPUT" >/dev/null || die 2 "successor_input.json is not a JSON object"
    TOPIC=$(jq -r '.topic // "" | strings' "$INPUT")
    dc_valid_topic "$TOPIC" || die 2 "successor_input.json names no valid topic: [${TOPIC:0:80}]; a topic is $DC_TOPIC_GRAMMAR"
    ep=$(jq -r '.entry_point // "coordinate" | tostring' "$INPUT")
    [ "$ep" = coordinate ] || successor_refuse "entry_point: a successor runs /shirabe:coordinate, not ${ep:0:60}"
    if jq -e 'has("role_change")' "$INPUT" >/dev/null; then
        successor_refuse "role_change: a successor takes the role this run's record holds, and a predecessor isn't above its successor"
    fi
    successor_role_words
    facts=$(bash "$DC_COORD_LOG" run-facts --session "$SESSION" 2>"$WORK/facts.err")
    rc=$?
    [ "$rc" = 0 ] || successor_refuse "this run's facts can't be read (coord-log.sh run-facts exit $rc: $(head -1 "$WORK/facts.err")), so its successor's scope can't be built"
    scope=$(jq -r '.scope // "" | strings' <<<"$facts") || successor_refuse "coord-log.sh run-facts printed no JSON"
    name=$(jq -r '.name // "" | strings' <<<"$facts")
    host=$(jq -r '.repo // "" | strings' <<<"$facts")
    case "$scope" in
        roadmap)
            vars=$(bash "$DC_COORD_LOG" vars --session "$SESSION" 2>"$WORK/facts.err")
            rc=$?
            [ "$rc" = 0 ] || successor_refuse "this run's variables can't be read (coord-log.sh vars exit $rc: $(head -1 "$WORK/facts.err")), so its successor's scope can't be built"
            roadmap=$(jq -r '.ROADMAP // "" | strings' <<<"$vars") || successor_refuse "coord-log.sh vars printed no JSON"
            case "$roadmap" in -*) successor_refuse "ROADMAP: this run's roadmap starts with -: [${roadmap:0:80}]" ;; esac
            [[ $roadmap =~ $RE_ROADMAP ]] || successor_refuse "ROADMAP: this run's roadmap isn't a docs/roadmaps/.../ROADMAP-<name>.md path: [${roadmap:0:80}]"
            ;;
        discipline)
            case "$name" in -*) successor_refuse "DISCIPLINE: this run's discipline starts with -: [${name:0:80}]" ;; esac
            [[ $name =~ $RE_DISCIPLINE ]] || successor_refuse "DISCIPLINE: this run's discipline isn't a name matching $RE_DISCIPLINE: [${name:0:80}]"
            ;;
        *) successor_refuse "coord-log.sh run-facts names no scope this mode knows: [${scope:0:40}]" ;;
    esac
    case "$host" in -*) successor_refuse "repo: this run's host starts with -: [${host:0:80}]" ;; esac
    [[ $host =~ $RE_HOST ]] || successor_refuse "repo: this run's host isn't owner/repo: [${host:0:80}]"
    if [ "$scope" = roadmap ]; then
        args=$(jq -nc --arg r "$roadmap" '[$r]')
    else
        args=$(jq -nc --arg d "$name" --arg h "$host" '["--discipline", $d, "--host", $h]')
    fi
    if jq -e 'has("entry_args")' "$INPUT" >/dev/null && [ "$(jq -c '.entry_args' "$INPUT")" != "$args" ]; then
        successor_refuse "entry_args: the input gives $(jq -r '.entry_args | tojson | .[0:120]' "$INPUT"), and this run's own scope is $args"
    fi
    if jq -e 'has("repo")' "$INPUT" >/dev/null && [ "$(jq -r '.repo | tostring' "$INPUT")" != "$host" ]; then
        successor_refuse "repo: the input gives $(jq -r '.repo | tojson | .[0:80]' "$INPUT"), and this run's host is $host"
    fi
    bash "$DC_RECORD_STATE" --list --session "$SESSION" >"$WORK/state.json" 2>"$WORK/state.err" ||
        die 2 "cannot read the record's Run section: $(head -1 "$WORK/state.err")"
    ADDRESS=$(jq -r '[(.run // [])[] | select(.key == "coordinator") | .value][0] // empty' "$WORK/state.json") ||
        die 2 "the record's Run section is not state-stored-set.sh's JSON"
    [ -n "$ADDRESS" ] || successor_refuse "the record names no coordinator address for the brief to give the successor; set it with state-stored-set.sh --session $SESSION --run coordinator <address> --by <who>"
    role=$(jq -r '[(.run // [])[] | select(.key == "role") | .value][0] // empty | strings' "$WORK/state.json")
    [ -n "$role" ] || successor_refuse "role: a successor takes this run's role, the record's Run role row, and the record has none; set it with state-stored-set.sh --session $SESSION --run role <manager|director> --by <who named it>"
    jq --argjson a "$args" --arg h "$host" --arg r "$role" --arg u "$scope $name" --arg addr "$ADDRESS" --arg s "$SESSION" \
        'del(.held_rerender, .role_change_by, .role_change) + {entry_point: "coordinate", entry_args: $a, repo: $h,
          run_mode: "", role: $r, successor: true, grant: "own", unit: $u, phase: "executing",
          reports_to: $addr, dispatcher_session: $s}' "$INPUT" >"$WORK/in.json" && mv "$WORK/in.json" "$INPUT" || die 2 "jq failed"
}

# resolve_grant: what the worker is dispatched holding, settled before any
# brief renders. The coordinator's own grant is the answer posture-read.sh
# stored, never a second lookup. The input's `grant` is replaced by the grant
# the launch asks for, so the brief's authority line names exactly that: none
# when niwa can't take --grant. So a worker asking for a grant has the help
# read here, before its brief renders; any other dispatch reads it only at the
# launch (launch_flags), as before, and a run that launches nothing (a refusal,
# a re-brief, a re-leg, a sent execution) makes no niwa call for it. A
# re-brief, a re-leg and a sent execution resolve the grant the same way, from
# the input, the stored posture and the help as they read now. niwa never
# changes a running session's grant, so keep the input's `grant` as it was at
# the dispatch: the line is then what the worker holds unless niwa or the
# posture changed since. --releg-imported renders no brief, so it skips this.
HELP=""
PROBED=0
GRANT='[]'
GRANT_ARGS=()
PARENT_ARGS=()
# probe_help: read `niwa dispatch --help` into HELP, once per run.
probe_help() {
    [ "$PROBED" = 1 ] && return 0
    HELP=$(dc_with_deadline 30 "$NIWA" dispatch --help 2>/dev/null) || HELP=""
    PROBED=1
}
resolve_grant() {
    local req
    req=$(jq -c '.grant // []' "$INPUT") || die 2 "jq failed"
    if [ "$req" = '"own"' ]; then
        if [ "$(jq -r '.entry_point // "" | strings' "$INPUT")" != coordinate ]; then
            printf '%s: refused: grant: own is only for a successor coordinator (entry point coordinate)\n' "$PROG" >&2
            exit 1
        fi
        # A missing or unreadable key leaves koto's or jq's own message on
        # stderr, then the line below.
        req=$(ctx coord/posture.json | jq -c '((.grant_check | objects) // {}) as $g
            | if $g.state == "bound" then [($g.grant // [])[] | select(IN("merge-pr", "close-issue", "cut-release"))] | unique
              else [] end') || req=""
        if [ -z "$req" ]; then
            printf '%s: coord/posture.json can'\''t be read, so the successor is dispatched holding no named authority\n' "$PROG" >&2
            req='[]'
        fi
    fi
    if ! jq -e 'type == "array" and all(.[]; IN("merge-pr", "close-issue", "cut-release")) and length == (unique | length)' <<<"$req" >/dev/null; then
        printf '%s: refused: grant: a list of distinct authorities from merge-pr, close-issue and cut-release, or own\n' "$PROG" >&2
        exit 1
    fi
    if [ "$req" != '[]' ]; then
        probe_help
        case "$HELP" in
            *--grant*) ;;
            *)
                printf '%s: this niwa dispatch takes no --grant, so the worker is dispatched holding no named authority\n' "$PROG" >&2
                req='[]'
                ;;
        esac
    fi
    GRANT=$req
    jq --argjson g "$req" '.grant = $g' "$INPUT" >"$WORK/in.json" && mv "$WORK/in.json" "$INPUT" || die 2 "jq failed"
}

# help_lists <flag>: the help lists <flag> as a flag of its own, at the start
# of its line, so neither a longer flag nor another flag's text naming it
# counts.
help_lists() {
    grep -Eq -- "^[[:space:]]*(-[A-Za-z], )?$1([[:space:]=]|\$)" <<<"$HELP"
}

# launch_flag <flag> <argument...>: add the arguments to LAUNCH_ARGS when the
# help lists <flag>, else say it's dropped.
launch_flag() {
    local f=$1
    shift
    if help_lists "$f"; then
        LAUNCH_ARGS+=("$@")
    else
        printf '%s: this niwa dispatch takes no %s, so the worker is launched without it\n' "$PROG" "$f" >&2
    fi
}

# launch_flags: the flags that carry the grant and the parent, from the help:
# one `--grant <authority>` per authority, and `--parent-from` with the first
# directory at or above this one holding .niwa/instance.json. Then the input's
# launch field, which render-brief.sh has already held to its fixed sets:
# `--model <model>`, `--permission-mode <mode>`, and
# `--accept-session-messages` for true or `--accept-session-messages=false`
# for false, each only when the help lists it. Every launch also asks for
# `--purpose <purpose>`, the input's launch.purpose or else `delivery`, so a
# reader can tell a coordinated dispatch from an evaluation run; it too goes on
# only when the help lists it. The profile is launch_profile's.
LAUNCH_ARGS=()
launch_flags() {
    local a d v
    probe_help
    case "$HELP" in
        *--grant*)
            while IFS= read -r a; do
                [ -n "$a" ] && GRANT_ARGS+=(--grant "$a")
            done <<EOF
$(jq -r '.[]' <<<"$GRANT")
EOF
            ;;
    esac
    case "$HELP" in
        *--parent-from*)
            d=$(pwd -P)
            while [ "$d" != / ]; do
                if [ -f "$d/.niwa/instance.json" ]; then
                    PARENT_ARGS=(--parent-from "$d")
                    break
                fi
                d=$(dirname "$d")
            done
            ;;
    esac
    v=$(jq -r '.launch.model // empty | strings' "$INPUT") || die 2 "jq failed"
    [ -n "$v" ] && launch_flag --model --model "$v"
    v=$(jq -r '.launch.permission_mode // empty | strings' "$INPUT") || die 2 "jq failed"
    [ -n "$v" ] && launch_flag --permission-mode --permission-mode "$v"
    v=$(jq -r '.launch.accept_session_messages | booleans' "$INPUT") || die 2 "jq failed"
    case "$v" in
        true) launch_flag --accept-session-messages --accept-session-messages ;;
        false) launch_flag --accept-session-messages --accept-session-messages=false ;;
    esac
    v=$(jq -r '.launch.purpose // "delivery" | strings' "$INPUT") || die 2 "jq failed"
    launch_flag --purpose --purpose "$v"
    launch_profile
}

# launch_profile: the --profile the launch asks for, in PROFILE_ARGS. The
# input's launch.profile names one for any dispatch. With none, a coordinator
# (entry point coordinate: a lane or a successor) asks for niwa's coordinator
# profile, which starts it without the tools, skill listing and connectors it
# never calls, and any other worker asks for none (niwa then applies the
# workspace's `default_dispatch_profile`). Either goes on only when
# the help lists --profile. The coordinator default is the one profile asked
# for without being named, so it alone is DEFAULT_PROFILE=1: a workspace that
# declares no coordinator profile, or a harness with no profile support, has
# niwa refuse it before anything is provisioned, and launch_niwa then
# launches again without it.
PROFILE_ARGS=()
DEFAULT_PROFILE=0
launch_profile() {
    local p
    p=$(jq -r '.launch.profile // empty | strings' "$INPUT") || die 2 "jq failed"
    if [ -z "$p" ] && [ "$(jq -r '.entry_point // "" | strings' "$INPUT")" = coordinate ]; then
        p=coordinator
        DEFAULT_PROFILE=1
    fi
    [ -n "$p" ] || return 0
    if help_lists --profile; then
        PROFILE_ARGS=(--profile "$p")
    else
        DEFAULT_PROFILE=0
        printf '%s: this niwa dispatch takes no --profile, so the worker is launched without the %s profile\n' "$PROG" "$p" >&2
    fi
}

# dispatch_prompt <invocation> <brief>: the worker's prompt. A coordinator's
# starts with its invocation, on a line of its own: under the coordinator
# profile it can't call the Skill tool, so the leading slash command is what
# loads its skill, and the lines after it point at the brief. Any other
# worker's prompt carries the authority first and the invocation inside it.
dispatch_prompt() {
    jq -r --arg inv "$1" --arg brief "$2" '
        if .entry_point == "coordinate" then
            $inv + "\n\n" + .authority + " Work in " + .repo + ". Stop at: " + (.checkpoints | last)
            + " Read " + $brief + " for your complete task brief, then do it."
        else
            .authority + " Run `" + $inv + "` in " + .repo + ", and stop at: " + (.checkpoints | last)
            + " Read " + $brief + " for your complete task brief, then do it."
        end' "$INPUT"
}

# launch_niwa <prompt> <topic> <lineage...>: run niwa dispatch from the
# workspace root under the deadline, its output in LOG and its stderr in
# $WORK/niwa.err (passed on whole), its exit status in RC. The deadline's TERM
# reaches niwa alone, not its process group (dc_tree): niwa may start the
# worker's hand-off in that group, and a TERM to it could stop the worker
# being launched. The git commands niwa runs can outlive it until niwa stops
# them on TERM itself (tsukumogami/niwa#391). niwa's stderr is kept to tell
# its never-wider refusal from any other failure. When niwa refuses the
# default coordinator profile as undeclared, or as one the harness can't
# take, the launch runs once more without it (niwa then applies the
# workspace's `default_dispatch_profile`), since niwa refuses a profile
# before it provisions anything.
LOG=""
RC=0
launch_niwa() {
    local prompt=$1 topic=$2
    shift 2
    LOG="$WORK/niwa.out"
    (cd "$ROOT" && dc_with_deadline "$DEADLINE" "$NIWA" dispatch "$prompt" --name "$topic" --detach \
        ${1+"$@"} ${GRANT_ARGS[@]+"${GRANT_ARGS[@]}"} ${PARENT_ARGS[@]+"${PARENT_ARGS[@]}"} \
        ${PROFILE_ARGS[@]+"${PROFILE_ARGS[@]}"} ${LAUNCH_ARGS[@]+"${LAUNCH_ARGS[@]}"}) >"$LOG" 2>"$WORK/niwa.err"
    RC=$?
    cat "$WORK/niwa.err" >&2
    if [ "$RC" -ne 0 ] && [ "$DEFAULT_PROFILE" = 1 ] &&
        grep -Eq 'unknown dispatch profile "coordinator"|--profile does not apply to' "$WORK/niwa.err"; then
        printf '%s: niwa refused the coordinator profile, so %s is launched without it\n' "$PROG" "$topic" >&2
        PROFILE_ARGS=()
        DEFAULT_PROFILE=0
        launch_niwa "$prompt" "$topic" ${1+"$@"}
    fi
}

if [ -n "$IMPORTED" ]; then
    TOPIC=$IMPORTED
    dc_valid_topic "$TOPIC" || die 2 "--releg-imported names no valid topic: $TOPIC"
elif [ "$SUCCESSOR" = 1 ]; then
    successor_inputs
    resolve_grant
else
    read_inputs
    resolve_grant
fi

ROOT=$(dc_workspace_root) || die 2 "no workspace root found from $(pwd)"
BRIEFS="$ROOT/.niwa/dispatch-briefs"
mkdir -p "$BRIEFS" || die 2 "cannot create $BRIEFS"

# --- the per-topic lock --------------------------------------------------------------
#
# The lock is a file holding its owner's pid, created with bash's noclobber,
# which is one open(O_CREAT|O_EXCL) bash makes itself. Not mkdir: the uutils
# mkdir Ubuntu 26.04 ships reports success when it loses a race to create the
# directory, so two runs could both take a mkdir lock. flock isn't on macOS.
# A lock whose owner is gone (its pid no longer runs) is taken over. A lock
# directory an earlier version left, its pid in `pid` inside, is read the same.
#
# A lock with no pid is one whose owner died between creating it and writing
# its pid, a window of microseconds: once it is over a minute old it's taken
# over too. Two runs that find the same dead owner at the same moment can both
# take over; the second's rm then removes the first's lock. That race needs two
# coordinators dispatching one topic at once, which the record's
# one-holding-per-topic already rules out, so it is left as is.
LOCK_OWNER=""
# A successor's lock is named for the run, so one run dispatches one
# successor at a time whatever topic it names.
LOCK_FILE="$BRIEFS/.$TOPIC.lock"
[ "$SUCCESSOR" = 0 ] || LOCK_FILE="$BRIEFS/.successor.$SESSION.lock"
take_lock() {
    local l="$LOCK_FILE"
    if (set -C && printf '%s\n' "$$" >"$l") 2>/dev/null; then
        LOCK="$l"
        return 0
    fi
    LOCK_OWNER=$(cat "$l" 2>/dev/null) || LOCK_OWNER=$(cat "$l/pid" 2>/dev/null) || LOCK_OWNER=""
    case "$LOCK_OWNER" in
        '')
            [ -n "$(find "$l" -maxdepth 0 -mmin +1)" ] || return 1
            ;;
        *[!0-9]*)
            return 1
            ;;
        *)
            kill -0 "$LOCK_OWNER" >/dev/null 2>&1 && return 1
            ;;
    esac
    rm -rf "$l"
    (set -C && printf '%s\n' "$$" >"$l") 2>/dev/null || return 1
    LOCK="$l"
}
take_lock || die 7 "another run holds the lock for $TOPIC (pid ${LOCK_OWNER:-not yet written}; the lock is $LOCK_FILE)"

# --- helpers ---------------------------------------------------------------------------

# find_session: print the topic's live session name; 0 found, 1 none, 2 the
# listing couldn't be read. A match leaves its listing row in
# $WORK/listed.json, which only the latest call's match leaves there, for the
# dispatched event's niwa dispatch id.
find_session() {
    local found
    rm -f "$WORK/listed.json"
    found=$(dc_find_session "$ROOT" "$TOPIC" "$WORK/listed.json") || return $?
    printf '%s\n' "${found%%	*}"
}

# write_row <json>: write the topic's row; maps the writer's refusal to exit 8.
write_row() {
    printf '%s\n' "$1" >"$WORK/row.json"
    dc_record_write "$SESSION" "$TOPIC" "$WORK/row.json"
    case "$?" in
        0) UNCLAIMED=""; return 0 ;;
        10) die 8 "the record refused the write for $TOPIC (no open record, or a directed transition in the run log)" ;;
        65) die 2 "the record refused the row for $TOPIC as malformed" ;;
        *) die 2 "writing the holding for $TOPIC failed" ;;
    esac
}

# with_status <row-json> <status>: the row with its dispatch status replaced.
with_status() { printf '%s' "$1" | jq -c --arg s "$2" '.dispatch_status = $s'; }

TODAY=$(date -u +%Y-%m-%d)

# --- --successor -------------------------------------------------------------------------------

# successor_write <status> [<name>]: the Run `successor` row for this topic,
# set by this run; maps the writer's refusals to this script's exit codes.
# <name> is the launched session, which a fenced `dispatched` write prints.
successor_write() {
    bash "$DC_RECORD_STATE" --session "$SESSION" --successor "$1" "$TOPIC" --by "$SESSION" >/dev/null 2>"$WORK/succ.err"
    case "$?" in
        0) return 0 ;;
        10) [ "$1" != dispatched ] || successor_fenced "${2-}"
            die 8 "the record refused the successor row for $TOPIC (no open record, or a directed transition in the run log)" ;;
        # The row landed and only its entry didn't: the dispatch goes on, since
        # the row is what a restart reads, and the warning says what's missing.
        14) printf '%s: the successor row reads %s %s, but its entry wasn'"'"'t posted: %s\n' "$PROG" "$1" "$TOPIC" "$(head -1 "$WORK/succ.err")" >&2 ;;
        65) die 2 "the record refused the successor row $1 $TOPIC: $(sed -n 's/^state-stored-set: refused: //p' "$WORK/succ.err" | head -1)" ;;
        *) die 2 "writing the successor row $1 $TOPIC failed: $(head -1 "$WORK/succ.err")" ;;
    esac
}

# successor_fenced <name>: the `dispatched` confirm write was refused (10).
# When the run is fenced, a successor took it over (koto init --supersede),
# so the launch did what it was for: print the session <name> and the run
# that took over, and exit 0. Otherwise return, and the refusal stands.
successor_fenced() {
    local fence by
    fence=$(bash "$DC_COORD_LOG" fence --session "$SESSION" 2>/dev/null) || return 0
    by=$(jq -r '.by // "" | strings' <<<"$fence" 2>/dev/null) || return 0
    [[ $by =~ $DC_RE_SESSION ]] || return 0
    printf 'session=%s\ntaken_over=%s\n' "$1" "$by"
    exit 0
}

# successor_confirm <name>: the launch confirmed.
successor_confirm() {
    successor_write dispatched "$1"
    printf 'session=%s\n' "$1"
    exit 0
}

if [ "$SUCCESSOR" = 1 ]; then
    # The row as it stands, read again under the lock and settled against
    # niwa's listing first (dc_successor_settle): a listed `dispatching` row
    # becomes `dispatched`, an unlisted `dispatched` one `stranded`.
    SETTLED=$(dc_successor_settle "$SESSION" "$ROOT" 2>"$WORK/settle.err")
    SRC=$?
    [ ! -s "$WORK/settle.err" ] || sed "s/^/$PROG: settling the successor row: /" "$WORK/settle.err" >&2
    SROW=${SETTLED%%	*}
    SLISTED=${SETTLED#*	}
    [ "$SLISTED" != "$SETTLED" ] || SLISTED=""
    SSTATUS=${SROW%% *}
    STOPIC=${SROW#* }
    STOPIC=${STOPIC%% *}
    case "$SRC" in
        0 | 3) ;;
        10)
            # The settle's write was this topic's confirm: treated as one.
            if [ "$SSTATUS:$STOPIC" = "dispatching:$TOPIC" ] && [ -n "$SLISTED" ]; then
                successor_fenced "$SLISTED"
            fi
            die 8 "the record refused settling the successor row $SROW (no open record, or a directed transition in the run log)" ;;
        2) die 2 "cannot read the record's Run section to settle the successor row" ;;
        *) die 2 "the record refused settling the successor row $SROW (exit $SRC)" ;;
    esac
    RELAUNCH=0
    case "$SSTATUS" in
        dispatching | dispatched)
            if [ "$STOPIC" != "$TOPIC" ]; then
                # The one sentence the reconcile report's Successor pending:
                # line ends in, so an unreadable listing never reads as a
                # live successor here either.
                if [ "$SRC" = 3 ]; then SLISTING=unread
                elif [ -n "$SLISTED" ]; then SLISTING=listed
                else SLISTING=unlisted; fi
                SMSG=$(dc_successor_pending_msg "$SESSION" "$SROW" "$SLISTING" "$SLISTED") ||
                    SMSG="the Run successor row reads \`$SROW\`"
                die 12 "a successor is pending: $SMSG"
            fi
            [ "$SRC" = 0 ] || die 6 "niwa list can't be read to settle the successor $TOPIC; the row stays $SSTATUS"
            if [ "$SSTATUS" = dispatched ]; then
                # Confirmed already, or settled just now: nothing to write.
                printf 'session=%s\n' "$SLISTED"
                exit 0
            fi
            # An unlisted dispatching row of this topic: launch it again under
            # the same row, with no second dispatching write.
            RELAUNCH=1 ;;
        dispatch-failed | stranded)
            [ "$STOPIC" != "$TOPIC" ] || die 3 "the successor $TOPIC is $SSTATUS; dispatch the successor under a new topic" ;;
    esac
    # Only a dispatch that would launch is here. A decision arrival the record
    # hasn't taken yet holds it (the header's step 3); --owed seals and
    # writes nothing.
    OWED=$(bash "$HERE/decision-next.sh" --session "$SESSION" --owed dispatch 2>"$WORK/owed.err")
    ORC=$?
    [ "$ORC" = 0 ] || die 2 "decision-next.sh --owed dispatch exited $ORC ($(head -1 "$WORK/owed.err")), so whether a decision arrival is unrecorded isn't known; the successor $TOPIC isn't dispatched"
    case "$OWED" in
        unrecorded-open) OWRITE="state-decision.sh --session $SESSION --open-from-report --text-file <file> at decision_open" ;;
        unrecorded-answer) OWRITE="state-decision.sh --session $SESSION --answer --outcome <outcome> at decision_answer" ;;
        unrecorded-evidence) OWRITE="state-decision.sh --session $SESSION --evidence --source <source> --text <text> at decision_evidence" ;;
        unrecorded-raise) OWRITE="state-decision.sh --session $SESSION --open --question <question> --option <option> at decision_raise, or for a unit parked from pick state-stored-set.sh --session $SESSION --work \"<unit>\" --kind decision --who \"decision <n>\"" ;;
        *) OWRITE="" ;;
    esac
    [ -z "$OWRITE" ] || die 13 "a decision arrival is unrecorded ($OWED): record it with $OWRITE, then run the dispatch again"
    NAME=$(find_session)
    case "$?" in
        0) die 5 "a live session already uses $TOPIC: $NAME" ;;
        1) ;;
        *) die 2 "niwa list can't be read to check $TOPIC is free" ;;
    esac
    bash "$HERE/render-brief.sh" --input "$INPUT" --stdout >/dev/null
    case "$?" in
        0) ;;
        1) exit 1 ;;
        *) die 2 "rendering the brief failed" ;;
    esac
    [ "$RELAUNCH" = 1 ] || successor_write dispatching
    BRIEF=$(bash "$HERE/render-brief.sh" --input "$INPUT" --workspace-root "$ROOT" --return-path message --targets-checked)
    if [ "$?" != 0 ]; then
        successor_write dispatch-failed
        die 2 "rendering the successor's brief failed; the row says dispatch-failed"
    fi
    INVOCATION=$(dc_invocation "$INPUT" message) || die 2 "building the invocation failed"
    PROMPT=$(dispatch_prompt "$INVOCATION" "$BRIEF") || die 2 "building the prompt failed"
    launch_flags
    LINEAGE=()
    case "$HELP" in
        *--brief*) case "$HELP" in *--skill*) LINEAGE=(--brief "$BRIEF" --skill shirabe:coordinate) ;; esac ;;
    esac
    launch_niwa "$PROMPT" "$TOPIC" ${LINEAGE[@]+"${LINEAGE[@]}"}
    if [ "$RC" -eq 0 ]; then
        NAME=$(sed -n 's/^[[:space:]]*session name: //p' "$LOG" | head -1)
        dc_session_matches "$TOPIC" "$NAME" && successor_confirm "$NAME"
    fi
    NAME=$(find_session)
    case "$?" in
        0) successor_confirm "$NAME" ;;
        1)
            successor_write dispatch-failed
            if [ "$RC" -ne 0 ] && grep -q "is wider than the dispatcher's grant:" "$WORK/niwa.err"; then
                die 11 "niwa refused the successor $TOPIC's grant as wider than this coordinator's own; report the refusal and don't dispatch it again asking for more"
            fi
            die 4 "niwa dispatch failed for the successor $TOPIC (exit $RC)"
            ;;
        *) die 6 "niwa dispatch exited $RC and niwa list can't be read; the successor $TOPIC stays dispatching" ;;
    esac
fi

# --- read the holding ---------------------------------------------------------------------

ROW=$(dc_record_read "$SESSION" "$TOPIC")
case "$?" in
    0) HAVE_ROW=1 ;;
    1) HAVE_ROW=0; ROW="" ;;
    10) die 8 "the record refused the read for $TOPIC (no open record, or a directed transition in the run log)" ;;
    *) die 2 "reading the holding for $TOPIC failed" ;;
esac
STATUS=""
[ "$HAVE_ROW" = 1 ] && STATUS=$(printf '%s' "$ROW" | jq -r '.dispatch_status // "" | strings')

# open_leg <entry> <positional> <why>: set RETURN_PATH for a worker on
# <entry>. When references/entry-points.tsv gives the entry point a leg, every
# request still open under the topic's coordinator is abandoned (with <why>
# as the rationale) and a one-leg request is opened, admitting the entry
# point's templates and pinning its inputs; otherwise the return path is
# `message`. OPENED_AT is the Unix time the request was opened, for the
# dispatched event; a run that opens none leaves it empty.
OPENED_AT=""
open_leg() {
    local entry=$1 pos=$2 why=$3 leg templates pinned inputs pair var src val left old data dispatcher out req
    leg=$(dc_entry_field "$entry" "$DC_F_LEG") || die 2 "no entry-point row for $entry"
    [ "$leg" = - ] || grep -Eq "$DC_RE_LEG" <<<"$leg" || die 2 "entry-points.tsv names a malformed leg for $entry: $leg"
    # /work-on answers its leg only for an issue or a task. Given a PLAN path
    # it never reaches the leg, which would then stay open with nothing to
    # resolve it, so that worker reports by message.
    if [ "$entry" = work-on ]; then
        case "$pos" in *PLAN-*.md) leg=- ;; esac
    fi
    if [ "$leg" = - ]; then
        RETURN_PATH=message
        return 0
    fi
    templates=$(dc_entry_field "$entry" "$DC_F_TEMPLATES")
    pinned=$(dc_entry_field "$entry" "$DC_F_PINNED")
    inputs='{}'
    if [ "$pinned" != - ]; then
        IFS=, read -r -a PAIRS <<EOF
$pinned
EOF
        for pair in "${PAIRS[@]}"; do
            var=${pair%%=*}
            src=${pair#*=}
            case "$src" in
                arg) val="$pos" ;;
                plan-slug)
                    val=$(basename "$pos" .md)
                    val=${val#PLAN-}
                    ;;
                *) die 2 "entry-points.tsv names an unknown input source: $src" ;;
            esac
            inputs=$(printf '%s' "$inputs" | jq -c --arg k "$var" --arg v "$val" '.[$k] = $v')
        done
    fi
    # Any request still open under this topic's coordinator is one no new
    # row will name: left by an interrupted dispatch, or the leg this one
    # replaces. Abandon it before opening the one the row will name.
    left=$("$KOTO" request list --coordinator-of-record "coordinate-$TOPIC" --state open </dev/null) ||
        die 2 "koto request list failed for $TOPIC"
    while IFS= read -r old; do
        [ -n "$old" ] || continue
        grep -Eq "$RE_REQ" <<<"$old" || continue
        "$KOTO" request abandon-request "$old" --rationale "$why" </dev/null >/dev/null ||
            die 2 "could not abandon the open request $old for $TOPIC"
    done <<EOF
$(printf '%s' "$left" | jq -r --arg c "coordinate-$TOPIC" '(.requests // [])[] | select(.coordinator_of_record == $c and .request_state == "open") | .request_id')
EOF
    data=$(jq -nc --arg leg "$leg" --arg t "$templates" --argjson in "$inputs" \
        '{legs: [{name: $leg, role: $leg, template: ($t | split(",") | if length == 1 then .[0] else . end), inputs: $in}]}')
    dispatcher=$(jq -r '.dispatcher_session' "$INPUT")
    out=$("$KOTO" request create --with-data "$data" \
        --requested-by "$dispatcher" --coordinator-of-record "coordinate-$TOPIC" </dev/null) ||
        die 2 "koto request create failed for $TOPIC"
    req=$(printf '%s' "$out" | jq -r '.request_id // "" | strings')
    grep -Eq "$RE_REQ" <<<"$req" || die 2 "koto request create printed no usable request id"
    RETURN_PATH="$req:$leg"
    UNCLAIMED=$RETURN_PATH
    OPENED_AT=$(date -u +%s)
    # The leg as a key of the coordinator's own session (PRD R13), before any
    # holding names it. From here until the row naming it is written, an exit
    # releases the leg (release_unclaimed). It also
    # holds the dispatch's unit, when its tag (the part before the first `: `)
    # has the shape the cost capture reads, so a capture after the holding is
    # gone still finds the milestone.
    local unit
    unit=$(jq -r '.unit // "" | strings | select(length <= 200 and (test("[[:cntrl:]]") | not))' "$INPUT") || unit=""
    [[ ${unit%%: *} =~ ^[A-Za-z0-9][A-Za-z0-9\ _.#/-]{0,63}$ ]] || unit=""
    # `opened` lets the land step tell a re-brief stamp on an earlier leg of
    # the topic from one this leg superseded (board-lib.sh bl_rebriefed_round).
    local newkey
    newkey=$(jq -nc --arg r "$req" --arg l "$leg" --arg t "$TOPIC" \
        --arg tp "$templates" --argjson in "$inputs" --arg u "$unit" \
        '{request: $r, leg: $l, topic: $t, state: "open", templates: ($tp | split(",")), inputs: $in}
         + (if $u == "" then {} else {unit: $u} end)') &&
        newkey=$(dc_leg_field "$newkey" opened "$(date -u +%Y-%m-%dT%H:%M:%SZ)") &&
        dc_leg_put "$SESSION" "$req" "$leg" "$newkey" ||
        die 2 "could not write the leg key for $TOPIC's leg $RETURN_PATH"
}

# mark_leg <return-path> <state>: set the state of the leg key a return path
# names, when it has one. A leg opened before leg keys existed has none, and a
# failed write is reported, never fatal: the holding already says what
# happened, and the key only adds to it.
mark_leg() {
    local rp=$1 st=$2 key
    case "$rp" in message | '') return 0 ;; esac
    key=$(dc_leg_get "$SESSION" "${rp%%:*}" "${rp#*:}")
    case "$?" in
        0) dc_leg_put "$SESSION" "${rp%%:*}" "${rp#*:}" "$(jq -c --arg s "$st" '.state = $s' <<<"$key")" && return 0 ;;
        1) return 0 ;;
    esac
    printf '%s: could not mark the leg key for %s %s\n' "$PROG" "$rp" "$st" >&2
}

# release_unclaimed: the run is exiting with the leg UNCLAIMED names open and
# no holding naming it: a holding write that failed, or any other stop between
# open_leg and the row (shirabe#1756). Nothing would ever answer that leg, so
# its request is abandoned and its key marked spent, the same end a failed
# launch's leg gets, and stderr says what was left behind. Each step is tried
# once and a failure is reported, never fatal: the run's exit code stays the
# one it was leaving with, and a request still open is abandoned by the next
# dispatch of the topic (open_leg).
release_unclaimed() {
    local rp=$UNCLAIMED req=${UNCLAIMED%%:*} leg=${UNCLAIMED#*:} key
    UNCLAIMED=""
    if "$KOTO" request abandon-request "$req" \
        --rationale "the dispatch of $TOPIC stopped before its holding was written" </dev/null >/dev/null; then
        printf '%s: released the leg %s, which no holding names: its request %s is abandoned\n' "$PROG" "$rp" "$req" >&2
    else
        printf '%s: could not abandon request %s, which no holding names: it stays open until the next dispatch of %s abandons it\n' \
            "$PROG" "$req" "$TOPIC" >&2
    fi
    key=$(dc_leg_get "$SESSION" "$req" "$leg")
    case "$?" in
        0)
            if dc_leg_put "$SESSION" "$req" "$leg" "$(jq -c '.state = "spent"' <<<"$key")"; then
                printf '%s: the leg key for %s is marked spent\n' "$PROG" "$rp" >&2
            else
                printf '%s: could not mark the leg key for %s spent: it still reads open\n' "$PROG" "$rp" >&2
            fi
            ;;
        1) printf '%s: %s has no leg key: none was written\n' "$PROG" "$rp" >&2 ;;
        *) printf '%s: could not read the leg key for %s: it may still read open\n' "$PROG" "$rp" >&2 ;;
    esac
}

# replace_left_legs: once a holding names this dispatch's return path, end
# the topic's earlier legs that still read open (shirabe#1759). open_leg
# abandons every request still open under the topic's coordinator, and an
# earlier re-dispatch may have abandoned one without marking its key, so a
# leg key of this topic can read open with nothing left to answer it. Each
# such key whose request is no longer open is marked `replaced`, the end
# --releg gives the leg it replaces. It reads only this session's leg keys
# and this host's requests: a key of another topic or in any other state is
# never touched; one whose request is still open, or that this host's store
# doesn't hold (an imported leg, which reconcile-legs.sh ends), is left as it
# is. Every failure is reported on stderr and never fatal, as in mark_leg.
replace_left_legs() {
    local keys k req leg key
    keys=$("$KOTO" context list "$SESSION" --prefix legs/ </dev/null) &&
        keys=$(jq -r '.[]? | strings | select(test("^legs/[^/]+/[^/]+$"))' <<<"$keys") || {
        printf '%s: could not list the leg keys: an earlier leg of %s may still read open\n' "$PROG" "$TOPIC" >&2
        return 0
    }
    while IFS= read -r k; do
        [ -n "$k" ] || continue
        req=${k#legs/}
        leg=${req#*/}
        req=${req%%/*}
        [ "$req:$leg" = "$RETURN_PATH" ] && continue
        grep -Eq "$RE_REQ" <<<"$req" && grep -Eq "$DC_RE_LEG" <<<"$leg" || continue
        if ! key=$(dc_leg_get "$SESSION" "$req" "$leg"); then
            printf '%s: could not read the leg key for %s:%s\n' "$PROG" "$req" "$leg" >&2
            continue
        fi
        jq -e --arg t "$TOPIC" '.topic == $t and .state == "open"' <<<"$key" >/dev/null || continue
        request_view "$req"
        case "$?" in
            0) ;;
            1)
                printf '%s: the leg key for %s:%s reads open, but this host'"'"'s store doesn'"'"'t hold request %s: left for reconcile-legs.sh\n' \
                    "$PROG" "$req" "$leg" "$req" >&2
                continue
                ;;
            *)
                printf '%s: could not read request %s: the leg key for %s:%s may still read open\n' "$PROG" "$req" "$req" "$leg" >&2
                continue
                ;;
        esac
        if jq -e --arg l "$leg" '(.request // .) as $r
            | ($r.request_state // "open") == "open" and ($r.legs[$l].disposition // "") == "open"' <<<"$VIEW" >/dev/null; then
            printf '%s: the leg key for %s:%s reads open and its request is still open: left as it is\n' "$PROG" "$req" "$leg" >&2
            continue
        fi
        if dc_leg_put "$SESSION" "$req" "$leg" "$(jq -c '.state = "replaced"' <<<"$key")"; then
            printf '%s: the leg key for %s:%s, left open by an earlier dispatch of %s, is marked replaced\n' "$PROG" "$req" "$leg" "$TOPIC" >&2
        else
            printf '%s: could not mark the leg key for %s:%s replaced: it still reads open\n' "$PROG" "$req" "$leg" >&2
        fi
    done <<EOF
$keys
EOF
}

# leg_state <request> <leg>: how koto holds a worker's leg, one word: open
# (open, nobody attached), bound (open, the worker's session attached),
# promoted (the worker's own result), succeeded (resolved by hand as a
# success), spent (resolved otherwise: cancelled, refused at preflight; or
# abandoned, or open on a closed request), or missing (the request or the leg
# is gone). koto exits 2 for a request it doesn't hold, which reconcile-check.sh
# reads the same way; any other failed read exits 2 here. It runs in a
# command substitution, so call it as `x=$(leg_state ...) || exit 2`.
leg_state() {
    local view rc
    view=$("$KOTO" request get "$1" </dev/null)
    rc=$?
    [ "$rc" = 2 ] && { printf 'missing\n'; return 0; }
    [ "$rc" = 0 ] || die 2 "cannot read request $1 for $TOPIC"
    printf '%s' "$view" | jq -r --arg l "$2" '(.request // .) as $r | ($r.legs[$l] // null) as $g
        | if $g == null then "missing"
          elif $g.disposition == "open" and (($r.request_state // "open") == "open") then
            (if $g.bound_child != null then "bound" else "open" end)
          elif $g.disposition == "resolved" and $g.result_source == "promoted" then "promoted"
          elif $g.disposition == "resolved" and (($g.result.status // "") == "success") then "succeeded"
          else "spent" end' || die 2 "koto's record of request $1 is not JSON"
}

# rebind <input> <why> <row-jq> <need-leg>: never returns. Open the worker's new
# return path for the input's entry point, render its brief with it, and
# rewrite the holding through <row-jq> (given $rp, $ep, $mode, $d). Prints
# brief=, leg= and, when the listing finds the worker, session=. Launches
# nothing: the coordinator messages the worker's session the brief.
rebind() {
    local input=$1 why=$2 rowjq=$3 needleg=$4 ep pos mode brief name
    ep=$(jq -r '.entry_point // "" | strings' "$input")
    pos=$(jq -r '.entry_args[0] // "" | strings' "$input")
    mode=$(dc_mode "$input")
    if [ "$needleg" = yes ] && [ "$(dc_entry_field "$ep" "$DC_F_LEG")" = - ]; then
        die 9 "/shirabe:$ep takes no request leg: $TOPIC has no leg to replace"
    fi
    # The brief is checked before the leg opens: a refused input opens nothing.
    bash "$HERE/render-brief.sh" --input "$input" --stdout >/dev/null
    case "$?" in
        0) ;;
        1) exit 1 ;;
        *) die 2 "rendering the brief failed" ;;
    esac
    open_leg "$ep" "$pos" "$why"
    brief=$(bash "$HERE/render-brief.sh" --input "$input" --workspace-root "$ROOT" --return-path "$RETURN_PATH" --targets-checked)
    case "$?" in
        0) ;;
        1) exit 1 ;;
        *) die 2 "rendering the brief failed" ;;
    esac
    write_row "$(printf '%s' "$ROW" | jq -c --arg rp "$(dc_rp_to_row "$RETURN_PATH")" --arg ep "$ep" --arg mode "$mode" --arg d "$TODAY" "$rowjq")"
    mark_leg "$(dc_rp_from_row "$(printf '%s' "$ROW" | jq -r '.return_path // "" | strings')")" replaced
    printf 'brief=%s\n' "$brief"
    [ "$RETURN_PATH" = message ] || printf 'leg=%s\n' "$RETURN_PATH"
    if name=$(find_session); then printf 'session=%s\n' "$name"; fi
    exit 0
}

# --- --releg-imported -------------------------------------------------------------------------

# request_view <request>: koto's record of a request on this host, into VIEW.
# Returns 0 read, 1 this host's store doesn't hold it, 2 a failed read. koto
# answers a request its store doesn't hold with exit 2 (request_not_found),
# the code reconcile-check.sh's leg read and state-handover.sh read the
# same way.
request_view() {
    local rc
    VIEW=$("$KOTO" request get "$1" </dev/null)
    rc=$?
    [ "$rc" = 0 ] && return 0
    [ "$rc" = 2 ] && return 1
    return 2
}

# stamp_rebriefed <request>:<leg>: before a --rebrief moves the holding off
# the leg, write into the leg's key the session koto bound to it (`child`,
# from the key or else from the request) and `rebriefed`, the UTC time of the
# move. board-lib.sh's bl_rebriefed_round reads the round the worker recorded
# in that session from there once the holding names only the message path,
# so a round recorded before or after the re-brief, in the same session, is
# still found without a result block in the report. Only a key of this topic
# is stamped. Nothing here is fatal: a key that can't be stamped leaves the
# report's result block as the land step's one source, and stderr says so.
stamp_rebriefed() {
    local rp=$1 req=${1%%:*} leg=${1#*:} key child rc now
    key=$(dc_leg_get "$SESSION" "$req" "$leg")
    rc=$?
    case "$rc" in
        0) ;;
        1) printf '%s: the leg %s has no leg key: the land step reads %s'"'"'s round from its report only\n' "$PROG" "$rp" "$TOPIC" >&2; return 0 ;;
        *) printf '%s: could not read the leg key for %s: the land step reads %s'"'"'s round from its report only\n' "$PROG" "$rp" "$TOPIC" >&2; return 0 ;;
    esac
    [ "$(jq -r '.topic // "" | strings' <<<"$key")" = "$TOPIC" ] || {
        printf '%s: the leg key for %s names another worker: not stamped\n' "$PROG" "$rp" >&2; return 0; }
    child=$(dc_leg_field "$key" child) || child=
    if [ -z "$child" ] && request_view "$req"; then
        child=$(jq -r --arg l "$leg" '(.request // .) | .legs[$l].bound_child // "" | strings' <<<"$VIEW") || child=
    fi
    if [ -z "$child" ]; then
        printf '%s: no session is bound to %s: the land step reads %s'"'"'s round from its report only\n' "$PROG" "$rp" "$TOPIC" >&2
        return 0
    fi
    now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    { key=$(dc_leg_field "$key" child "$child") && key=$(dc_leg_field "$key" rebriefed "$now") &&
        dc_leg_put "$SESSION" "$req" "$leg" "$key"; } ||
        printf '%s: could not stamp the leg key for %s: the land step reads %s'"'"'s round from its report only\n' "$PROG" "$rp" "$TOPIC" >&2
}

# child_facts <session>: the child session's template file and variables, from
# the header and the first initialization of its own log, as one JSON object
# {template, variables}. Returns 2 when the log can't be read.
child_facts() {
    local dir log
    dir=$("$KOTO" session dir "$1" </dev/null) || return 2
    log="$dir/koto-$1.state.jsonl"
    [ -r "$log" ] || return 2
    jq -sc '{template: (.[0].template_source_file // ""),
             variables: ([.[] | select(.type == "workflow_initialized")][0].payload.variables // {})}' "$log"
}

# bound_elsewhere <session> <pending-request> <relegged-request>: 0 when the
# session is bound to an open leg of any open request on this host other than
# this re-leg's own two (the pending new one, and the old one, which this
# host's store doesn't hold anyway). A
# request it can't read stops the run (exit 2) rather than being passed
# over: binding a session a second time is the one thing a re-leg must not do.
bound_elsewhere() {
    local list r v
    list=$("$KOTO" request list --state open </dev/null) || die 2 "koto request list failed"
    while IFS= read -r r; do
        [ -n "$r" ] && [ "$r" != "$2" ] && [ "$r" != "$3" ] || continue
        v=$("$KOTO" request get "$r" </dev/null) || die 2 "cannot read request $r to check what $1 is bound to"
        jq -e --arg c "$1" '(.request // .) | [.legs[]? | select(.disposition == "open" and .bound_child == $c)] | length > 0' <<<"$v" >/dev/null &&
            return 0
    done <<EOF
$(jq -r '(.requests // [])[] | .request_id' <<<"$list")
EOF
    return 1
}

if [ -n "$IMPORTED" ]; then
    [ "$HAVE_ROW" = 1 ] || die 9 "no holding for $TOPIC to re-leg"
    [ "$STATUS" = dispatched ] || die 9 "the holding for $TOPIC is $STATUS, not dispatched"
    RP=$(dc_rp_from_row "$(jq -r '.return_path // "" | strings' <<<"$ROW")")
    case "$RP" in message | '') die 9 "the holding for $TOPIC reports by message: it has no leg to re-leg" ;; esac
    REQ=${RP%%:*}
    LEG=${RP#*:}
    KEY=$(dc_leg_get "$SESSION" "$REQ" "$LEG")
    case "$?" in
        0) ;;
        1) die 9 "the leg $RP of $TOPIC has no leg key: no child was recorded, so it can't be re-legged" ;;
        *) die 2 "cannot read the leg key for $RP" ;;
    esac
    [ "$(jq -r '.topic // "" | strings' <<<"$KEY")" = "$TOPIC" ] ||
        die 9 "the leg key for $RP names worker [$(jq -r '.topic // ""' <<<"$KEY")], not the holding's $TOPIC"
    KSTATE=$(jq -r '.state // "" | strings' <<<"$KEY")
    CHILD=$(dc_leg_field "$KEY" child) || die 2 "the leg key for $RP is malformed"

    FROM=$(jq -r '.from // "" | strings' <<<"$KEY")
    case "$KSTATE" in
        open)
            request_view "$REQ"
            case "$?" in
                0)
                    # This host holds the leg's request. Either the holding
                    # was never moved, or a re-run finds the holding already
                    # on the new leg, whose key says where it came from: then
                    # only the old key's mark is left.
                    [ -n "$FROM" ] || die 9 "this host holds the request of $RP: $TOPIC is watched as before, not re-legged"
                    if OLD=$(dc_leg_get "$SESSION" "$FROM" "$LEG"); then
                        [ "$(jq -r '.state // ""' <<<"$OLD")" = relegged ] ||
                            dc_leg_put "$SESSION" "$FROM" "$LEG" "$(jq -c --arg n "$REQ" '.state = "relegged" | .new_request = $n' <<<"$OLD")" ||
                            die 2 "could not mark the leg key for $FROM:$LEG relegged"
                    fi
                    printf 'leg=%s\nchild=%s\n' "$RP" "$CHILD"
                    exit 0
                    ;;
                1) ;;
                *) die 2 "cannot read request $REQ" ;;
            esac
            NEW=""
            ;;
        releg-pending) NEW=$(jq -r '.new_request // "" | strings' <<<"$KEY") ;;
        *) die 9 "the leg key for $RP is $KSTATE: there is no leg to re-attach" ;;
    esac

    [ -n "$CHILD" ] || die 9 "no child session was recorded for $RP: $TOPIC can't be re-legged"
    [[ $CHILD =~ $DC_RE_SESSION ]] || die 9 "the child recorded for $RP isn't a koto session name"
    "$KOTO" session list </dev/null >"$WORK/sessions.json" || die 2 "koto session list failed"
    jq -e --arg c "$CHILD" 'any(.[]; .id == $c)' "$WORK/sessions.json" >/dev/null ||
        die 9 "the child $CHILD of $RP isn't on this host: $TOPIC can't be re-legged"

    # The declaration, recomputed from the holding's entry point: the leg it
    # answers, the templates it admits and the inputs it pins. Only the pinned
    # values come from the key, which recorded them at dispatch; the child's
    # own variables must equal them.
    EP=$(jq -r '.entry_point // "" | strings' <<<"$ROW")
    EP_LEG=$(dc_entry_field "$EP" "$DC_F_LEG") || die 9 "the holding's entry point $EP has no entry-point row"
    [ "$EP_LEG" = "$LEG" ] || die 9 "the holding's entry point $EP answers leg [$EP_LEG], not [$LEG]"
    TEMPLATES=$(dc_entry_field "$EP" "$DC_F_TEMPLATES") || die 2 "no templates for $EP"
    PINNED=$(dc_entry_field "$EP" "$DC_F_PINNED") || die 2 "no pinned inputs for $EP"
    INPUTS='{}'
    if [ "$PINNED" != - ]; then
        IFS=, read -r -a PAIRS <<<"$PINNED"
        for pair in "${PAIRS[@]}"; do
            var=${pair%%=*}
            val=$(jq -r --arg v "$var" '.inputs[$v] // "" | strings' <<<"$KEY")
            [ -n "$val" ] || die 9 "the leg key for $RP records no $var for the declaration"
            INPUTS=$(jq -c --arg k "$var" --arg v "$val" '.[$k] = $v' <<<"$INPUTS")
        done
    fi
    FACTS=$(child_facts "$CHILD") || die 2 "cannot read the log of $CHILD"
    CT=$(jq -r '.template' <<<"$FACTS")
    case ",$TEMPLATES," in
        *",$CT,"*) ;;
        *) die 9 "the child $CHILD runs template [$CT], which $EP's leg doesn't admit ($TEMPLATES)" ;;
    esac
    jq -e --argjson in "$INPUTS" '.variables as $v | all($in | to_entries[]; $v[.key] == .value)' <<<"$FACTS" >/dev/null ||
        die 9 "the child $CHILD's variables differ from the declaration $INPUTS"
    if bound_elsewhere "$CHILD" "$NEW" "$REQ"; then
        die 9 "the child $CHILD is bound to another leg on this host: $TOPIC can't be re-legged"
    fi

    # refuse_after_open <reason>: a refusal once the new request exists. The
    # request is abandoned and the old key goes back to open, so nothing is
    # left half-done and the classification can send the worker to message.
    refuse_after_open() {
        "$KOTO" request abandon-request "$NEW" --rationale "the re-leg of $TOPIC was refused" </dev/null >/dev/null ||
            printf '%s: could not abandon request %s\n' "$PROG" "$NEW" >&2
        dc_leg_put "$SESSION" "$REQ" "$LEG" "$(jq -c '.state = "open" | del(.new_request)' <<<"$KEY")" ||
            printf '%s: could not set the leg key for %s back to open\n' "$PROG" "$RP" >&2
        die 9 "$1"
    }

    # 1. The new request, written into the old key before anything is bound.
    # A pending one this host no longer holds is opened again.
    if [ -n "$NEW" ]; then
        request_view "$NEW"
        case "$?" in
            0) ;;
            1) NEW="" ;;
            *) die 2 "cannot read the pending request $NEW" ;;
        esac
    fi
    if [ -z "$NEW" ]; then
        # A request an earlier run opened under this topic and was stopped
        # before it recorded is named by no key: abandon it, so the one this
        # run opens is the topic's only open request here. The leg being
        # re-legged is never among them (this host's store doesn't hold its
        # request, which is how this run got here), and is skipped by name
        # all the same.
        LEFT=$("$KOTO" request list --coordinator-of-record "coordinate-$TOPIC" --state open </dev/null) ||
            die 2 "koto request list failed for $TOPIC"
        while IFS= read -r old; do
            [[ $old =~ $RE_REQ ]] || continue
            [ "$old" != "$REQ" ] || continue
            "$KOTO" request abandon-request "$old" --rationale "left by an interrupted re-leg of $TOPIC" </dev/null >/dev/null ||
                die 2 "could not abandon the open request $old for $TOPIC"
        done <<EOF
$(jq -r --arg c "coordinate-$TOPIC" '(.requests // [])[] | select(.coordinator_of_record == $c and .request_state == "open") | .request_id' <<<"$LEFT")
EOF
        DATA=$(jq -nc --arg leg "$LEG" --arg t "$TEMPLATES" --argjson in "$INPUTS" \
            '{legs: [{name: $leg, role: $leg, template: ($t | split(",") | if length == 1 then .[0] else . end), inputs: $in}]}')
        OUT=$("$KOTO" request create --with-data "$DATA" --requested-by "$SESSION" \
            --coordinator-of-record "coordinate-$TOPIC" </dev/null) || die 2 "koto request create failed for $TOPIC"
        NEW=$(jq -r '.request_id // "" | strings' <<<"$OUT")
        [[ $NEW =~ $RE_REQ ]] || die 2 "koto request create printed no usable request id"
        KEY=$(jq -c --arg n "$NEW" '.state = "releg-pending" | .new_request = $n' <<<"$KEY")
        dc_leg_put "$SESSION" "$REQ" "$LEG" "$KEY" || {
            "$KOTO" request abandon-request "$NEW" --rationale "the re-leg of $TOPIC could not be recorded" </dev/null >/dev/null ||
                printf '%s: could not abandon request %s\n' "$PROG" "$NEW" >&2
            die 2 "could not write the leg key for $RP"
        }
        request_view "$NEW" || die 2 "cannot read the new request $NEW"
    fi

    # 2. The child attached, unless an earlier run already did.
    BOUND=$(jq -r --arg l "$LEG" '(.request // .) | .legs[$l].bound_child // "" | strings' <<<"$VIEW")
    if [ -z "$BOUND" ]; then
        if ! "$KOTO" request attach --session "$CHILD" "$NEW" "$LEG" </dev/null >"$WORK/attach.out" 2>&1; then
            WHY=$(cut -c1-300 "$WORK/attach.out" | head -n 3)
            refuse_after_open "the attach of $CHILD to $NEW:$LEG was refused: $WHY"
        fi
    elif [ "$BOUND" != "$CHILD" ]; then
        refuse_after_open "the new request $NEW is bound to $BOUND, not $CHILD"
    fi

    # 3. The new leg's key, naming where it came from.
    NEWKEY=$(jq -c --arg n "$NEW" --arg f "$REQ" --argjson in "$INPUTS" --arg t "$TEMPLATES" \
        '{request: $n, leg, topic, state: "open", templates: ($t | split(",")), inputs: $in, from: $f}
         + (if has("unit") then {unit} else {} end)' <<<"$KEY") &&
        NEWKEY=$(dc_leg_field "$NEWKEY" child "$CHILD") &&
        NEWKEY=$(dc_leg_field "$NEWKEY" opened "$(date -u +%Y-%m-%dT%H:%M:%SZ)") &&
        dc_leg_put "$SESSION" "$NEW" "$LEG" "$NEWKEY" ||
        die 2 "could not write the leg key for $NEW:$LEG"
    # 4. The holding's return path, then 5. the old key marked.
    write_row "$(jq -c --arg rp "$(dc_rp_to_row "$NEW:$LEG")" '.return_path = $rp' <<<"$ROW")"
    dc_leg_put "$SESSION" "$REQ" "$LEG" "$(jq -c '.state = "relegged"' <<<"$KEY")" ||
        die 2 "could not mark the leg key for $RP relegged"
    printf 'leg=%s:%s\nchild=%s\n' "$NEW" "$LEG" "$CHILD"
    exit 0
fi

# --- --releg ----------------------------------------------------------------------------------

if [ "$RELEG" = 1 ]; then
    [ "$HAVE_ROW" = 1 ] || die 2 "no holding for $TOPIC to re-bind"
    [ "$STATUS" = dispatched ] || die 2 "the holding for $TOPIC is $STATUS, not dispatched"
    [ -z "$(printf '%s' "$ROW" | jq -r '.pull_request // "" | strings')" ] ||
        die 9 "the holding for $TOPIC links a pull request: its worker produced something, so its leg isn't spent early"
    OLD_RP=$(dc_rp_from_row "$(printf '%s' "$ROW" | jq -r '.return_path // "" | strings')")
    case "$OLD_RP" in
        message | '') die 9 "the holding for $TOPIC reports by message: it has no leg to replace" ;;
    esac
    OLD_REQ=${OLD_RP%%:*}
    OLD_LEG=${OLD_RP#*:}
    # The spent leg, as koto holds it: open or bound is not spent, a
    # promoted result is the worker's report, and a hand-made success means
    # the work was done another way. A leg koto no longer has is missing,
    # which counts as spent.
    SPENT=$(leg_state "$OLD_REQ" "$OLD_LEG") || exit 2
    case "$SPENT" in
        open | bound) die 9 "the leg $OLD_RP of $TOPIC is still open: nothing to replace" ;;
        promoted) die 9 "the leg $OLD_RP of $TOPIC holds the worker's promoted result: it reported, so its leg isn't spent early" ;;
        succeeded) die 9 "the leg $OLD_RP of $TOPIC was resolved as a success: the work was done, so its leg isn't spent early" ;;
    esac
    # Entry point, repository and flags from the holding, as for --rebrief.
    # Only a worker holding with a leg gets here, so no role field renders.
    jq --argjson row "$ROW" '.repo = $row.repo | .entry_point = $row.entry_point
        | .run_mode = $row.mode | .entry_args = [.entry_args[0]]
        | del(.role, .role_change_by, .held_rerender, .role_change)' "$INPUT" >"$WORK/releg.json" ||
        die 2 "cannot build the re-bound brief input"
    rebind "$WORK/releg.json" "the leg $OLD_RP of $TOPIC was spent before the worker reported; it is replaced" \
        '.return_path = $rp | .dispatched = $d' yes
fi

# --- --rebrief --------------------------------------------------------------------------------

# rebrief_waiting <request> <leg>: returns when the holding's leg holds no
# waiting result, and otherwise never returns. A waiting result is the
# worker's promoted result whose payload's `question` names one question
# identity (<raiser session id>/<decision id>) or several separated by
# spaces. koto decisions history reads each: every one open, exit 9 with
# nothing written, since the unit waits on them; any closed, the unit's entry
# point runs again on a new leg (rebind, as --releg does), its brief input
# taking the holding's repository, entry point and flags and
# `answered_question` set to the closed identities, so the brief names them.
# A request or a history koto can't read exits 2, never read as no question
# or as an answer.
rebrief_waiting() {
    local view rc q id h st closed=""
    # The one identity shape (wait-target.sh RE_ID): the session id in koto's
    # name characters, its length unbounded as in state-decision.sh's
    # RE_IDENTITY, the decision id 1 to 20 digits.
    local re_id='[A-Za-z0-9][A-Za-z0-9._-]*/[0-9]{1,20}'
    view=$("$KOTO" request get "$1" </dev/null)
    rc=$?
    [ "$rc" = 2 ] && return 0
    [ "$rc" = 0 ] || die 2 "cannot read request $1 for $TOPIC"
    q=$(jq -r --arg l "$2" '(.request // .) | (.legs[$l] // {})
        | select(.disposition == "resolved" and .result_source == "promoted")
        | (.result.payload // {}) | if type == "object" then (.question // "") else "" end | strings' <<<"$view") ||
        die 2 "koto's record of request $1 is not JSON"
    [ -n "$q" ] || return 0
    if ! grep -Eq "^$re_id( $re_id)*\$" <<<"$q"; then
        printf '%s: the result on %s:%s names a question that is not an identity; re-briefed as any other\n' "$PROG" "$1" "$2" >&2
        return 0
    fi
    for id in $q; do
        h=$("$KOTO" decisions history "$id" </dev/null) ||
            die 2 "cannot read the history of question $id, which $TOPIC's result names: nothing re-briefed"
        st=$(jq -r 'if .open == true then "open" elif .open == false then "closed" else "" end' <<<"$h") || st=""
        case "$st" in
            open) ;;
            closed) closed="${closed:+$closed }$id" ;;
            *) die 2 "the history of question $id says neither open nor closed: nothing re-briefed" ;;
        esac
    done
    [ -n "$closed" ] ||
        die 9 "$TOPIC waits on question $q, still open: nothing re-briefed (the workflow submits sent: refused and waits); wait-target.sh offers its leg again once one is closed"
    jq --argjson row "$ROW" --arg q "$closed" '.repo = $row.repo | .entry_point = ($row.entry_point // "" | ltrimstr("/shirabe:"))
        | .run_mode = $row.mode | .entry_args = [.entry_args[0]]
        | del(.role, .role_change_by, .held_rerender, .role_change)
        | .answered_question = $q' "$INPUT" >"$WORK/answered.json" ||
        die 2 "cannot build the brief input for $TOPIC's answered question"
    rebind "$WORK/answered.json" "$TOPIC's question $closed was answered; its waiting run continues on a new leg" \
        '.return_path = $rp | .dispatched = $d' yes
}

if [ "$REBRIEF" = 1 ]; then
    [ "$HAVE_ROW" = 1 ] || die 2 "no holding for $TOPIC to re-brief"
    [ "$STATUS" = dispatched ] || die 2 "the holding for $TOPIC is $STATUS, not dispatched"
    # Repository and entry point come from the row, never from the report or
    # the brief input: a report is text the worker wrote.
    # Flags too: the holding's mode is the flags the worker was launched with,
    # and they become the re-brief's run mode, whatever the brief input says.
    # The role fields are settled from the row's entry point
    # (docs/designs/DESIGN-coordinator-named-roles.md, Decision 2): a held
    # coordinate lane is re-rendered with held_rerender and no role, so its
    # invocation carries no --role and its next start continues the role
    # its record holds, unless the input has role_change, which renders
    # --role <new> with --role-change-by this run's own address (the
    # reports_to above, never the input's) and --role-change-source
    # dispatcher (PRD R5). Any other entry point renders as it always has,
    # and refuses role_change.
    if [ "$(printf '%s' "$ROW" | jq -r '.entry_point // "" | strings | ltrimstr("/shirabe:")')" != coordinate ] &&
        jq -e 'has("role_change")' "$INPUT" >/dev/null; then
        printf '%s: refused: role_change: only a held coordinate lane takes it, and %s is held on /shirabe:%s\n' "$PROG" "$TOPIC" \
            "$(printf '%s' "$ROW" | jq -r '.entry_point // "" | strings')" >&2
        exit 1
    fi
    jq --argjson row "$ROW" --arg a "$ADDRESS" '.repo = $row.repo | .entry_point = $row.entry_point
        | .run_mode = $row.mode | .entry_args = [.entry_args[0]]
        | if ($row.entry_point // "" | ltrimstr("/shirabe:")) == "coordinate" then
            del(.role, .role_change_by) | .held_rerender = true
            | if has("role_change") then .role = .role_change | .role_change_by = $a else . end
          else del(.role, .role_change_by, .held_rerender) end
        | del(.role_change)' "$INPUT" >"$WORK/rebrief.json" ||
        die 2 "cannot build the re-brief input"
    ROW_RP=$(dc_rp_from_row "$(printf '%s' "$ROW" | jq -r '.return_path // "message" | strings')")
    # A waiting run: the leg holds the worker's promoted result naming the
    # question it raised. While koto reads that question open the unit waits
    # on it and nothing is re-briefed; once it is closed the unit's skill runs
    # again under a new leg, the brief naming the answered question.
    case "$ROW_RP" in
        message | '') ;;
        *) rebrief_waiting "${ROW_RP%%:*}" "${ROW_RP#*:}" ;;
    esac
    # A worker's leg carries one result, and the fix comes after it, so a
    # re-briefed worker reports by message: the holding moves to the message
    # path and the spent request is abandoned. The brief says so by showing
    # the invocation without --koto-leg.
    BRIEF=$(bash "$HERE/render-brief.sh" --input "$WORK/rebrief.json" --workspace-root "$ROOT" --return-path message)
    case "$?" in
        0) ;;
        1) exit 1 ;;
        *) die 2 "rendering the brief failed" ;;
    esac
    # The holding no longer names the leg, so the land step finds the round
    # the worker recorded in its bound session through the leg's key
    # (board-lib.sh bl_rebriefed_round), stamped before the request goes.
    [ "$ROW_RP" = message ] || stamp_rebriefed "$ROW_RP"
    write_row "$(printf '%s' "$ROW" | jq -c --arg d "$TODAY" '.dispatched = $d | .return_path = "message"')"
    if [ "$ROW_RP" != message ]; then
        "$KOTO" request abandon-request "${ROW_RP%%:*}" \
            --rationale "$TOPIC was re-briefed and reports by message from here" </dev/null >/dev/null ||
            printf '%s: could not abandon the spent request %s\n' "$PROG" "${ROW_RP%%:*}" >&2
    fi
    printf 'brief=%s\n' "$BRIEF"
    exit 0
fi

# --- dispatch ---------------------------------------------------------------------------------

# send_execution: the pick the run came from, read from the session log. A
# log that can't be read exits 2 rather than reading as no send, which would
# print already-dispatched for a send that never happened.
pick_sends_execution() {
    local ent ev choice unit rc
    ent=$(bash "$HERE/coord-log.sh" entry --session "$SESSION" --state pick)
    rc=$?
    [ "$rc" = 1 ] && return 1
    [ "$rc" = 0 ] || die 2 "cannot read the session log for $TOPIC's pick"
    [ -n "$ent" ] || return 1
    ev=$(bash "$HERE/coord-log.sh" evidence --session "$SESSION" --state pick --after "${ent%% *}")
    rc=$?
    [ "$rc" = 1 ] && return 1
    [ "$rc" = 0 ] || die 2 "cannot read the session log for $TOPIC's pick"
    choice=$(printf '%s' "$ev" | jq -r '.fields.choice // "" | tostring')
    unit=$(printf '%s' "$ev" | jq -r '.fields.unit // "" | tostring')
    [ "$choice" = send_execution ] && [ "$unit" = "$TOPIC" ]
}

case "$STATUS" in
    dispatched)
        PHASE=$(printf '%s' "$ROW" | jq -r '.phase // "" | strings')
        if [ "$PHASE" = scoping-ahead ] && pick_sends_execution; then
            # The execution's brief input, never the scoping's again.
            [ "$(jq -r '.phase // "" | strings' "$INPUT")" = executing ] ||
                { printf '%s: send_execution for %s: brief_input.json must be the execution'"'"'s (phase executing)\n' "$PROG" "$TOPIC" >&2; exit 1; }
            [ "$(jq -r '.entry_point // "" | strings' "$INPUT")" != "$(printf '%s' "$ROW" | jq -r '.entry_point // "" | strings')" ] ||
                { printf '%s: send_execution for %s: brief_input.json names the scoping entry point again\n' "$PROG" "$TOPIC" >&2; exit 1; }
            # A worker still attached to its scoping leg is still scoping:
            # its leg would be abandoned under it.
            SRP=$(dc_rp_from_row "$(printf '%s' "$ROW" | jq -r '.return_path // "" | strings')")
            case "$SRP" in
                message | '') ;;
                *) SST=$(leg_state "${SRP%%:*}" "${SRP#*:}") || exit 2
                   [ "$SST" = bound ] &&
                       die 9 "send_execution for $TOPIC: its worker is still attached to its scoping leg $SRP" ;;
            esac
            # The holding's unit and repository stay the holding's.
            jq --argjson row "$ROW" '.unit = $row.unit | .repo = $row.repo' "$INPUT" >"$WORK/execution.json" ||
                die 2 "cannot build the execution's brief input"
            rebind "$WORK/execution.json" "$TOPIC is sent its execution; its scoping leg is done" \
                '.entry_point = $ep | .mode = $mode | .phase = "executing" | .return_path = $rp | .dispatched = $d' no
        fi
        printf 'already-dispatched\n'
        exit 0
        ;;
    dispatch-failed)
        die 3 "the dispatch of $TOPIC already failed; dispatch the unit under a new topic"
        ;;
    stranded)
        die 3 "$TOPIC is stranded; dispatch the unit under a new topic"
        ;;
esac

ENTRY=$(jq -r '.entry_point // "" | strings' "$INPUT")
REPO=$(jq -r '.repo // "" | strings' "$INPUT")

confirm() {
    write_row "$(with_status "$ROW" dispatched)"
    clear_rework "$(printf '%s' "$ROW" | jq -r '.unit // ""')"
    clear_follow_up "$(printf '%s' "$ROW" | jq -r '.unit // ""')"
    retire_stranded
    send_dispatched
    printf 'session=%s\n' "$1"
    exit 0
}
# send_dispatched: the dispatched event (the header's step 7), from what the
# run already holds: the holding row, the leg this run opened, niwa's output,
# the listing row find_session kept and coord/pick.json. It reads nothing new.
# Each field the run doesn't have is left out, and the helper runs as a child
# with no stream of this script's, its status ignored, so the confirm's output
# and exit code are the same whatever it does. A resumed run reaches confirm
# before UNITS_FILE and LOG are set.
RE_MILESTONE_TAG='^[A-Za-z0-9][A-Za-z0-9 _.#/-]{0,63}$'
RE_ISSUE_REF='^[A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_-][A-Za-z0-9_.-]*#[1-9][0-9]*$'
send_dispatched() {
    local rp unit ep repo mode req="" leg="" tag ms="" name roadmap="" ws="" wd="" slug kv f words w
    f=() words=()
    # One read of the row; a value that isn't a string, or holds a control
    # character, reads as empty.
    IFS=$'\037' read -r rp unit ep repo mode <<EOF
$(printf '%s' "$ROW" | jq -r '[.return_path, .unit, .entry_point, .repo, .mode]
    | map(if type == "string" and (test("[[:cntrl:]]") | not) then . else "" end) | join("\u001f")' 2>/dev/null)
EOF
    rp=$(dc_rp_from_row "$rp")
    case "$rp" in
        message | '') ;;
        *) req=${rp%%:*} leg=${rp#*:} ;;
    esac
    # The milestone: the Unit cut at its first `: `, when that has a tag's
    # shape and isn't an issue reference.
    tag=${unit%%: *}
    if [[ $tag =~ $RE_MILESTONE_TAG ]] && ! [[ $tag =~ $RE_ISSUE_REF ]]; then ms=$tag; fi
    if [ -n "${UNITS_FILE:-}" ] && [ -f "$UNITS_FILE" ]; then
        name=$(jq -r 'select(.scope == "roadmap") | .name // empty | strings' "$UNITS_FILE") || name=""
        [ -z "$name" ] || roadmap="ROADMAP-$name"
    fi
    if [ -n "${LOG:-}" ] && [ -f "$LOG" ]; then
        ws=$(sed -n 's/^Dispatched session //p' "$LOG" | head -1)
    fi
    if [ -f "$WORK/listed.json" ]; then
        wd=$(jq -r '.dispatch_id // "" | strings' "$WORK/listed.json") || wd=""
    fi
    slug=$(dc_scope_slug "$SESSION") || slug=""
    # The row's mode is its flags (`--auto --no-merge`); the event carries them
    # as one name, `auto:no-merge`, since a value starting `--` is dropped.
    # Plain bash: paste isn't among the tools this script may run.
    read -ra words <<<"$mode" || :
    mode=""
    for w in ${words[@]+"${words[@]}"}; do
        w=${w#"${w%%[!-]*}"}
        [ -z "$w" ] || mode=${mode:+$mode:}$w
    done
    for kv in "unit.request=$req" "unit.requested_at=$OPENED_AT" "unit.leg=$leg" "unit.topic=$TOPIC" \
        "unit.scope_slug=$slug" "unit.koto_session=$SESSION" "unit.roadmap=$roadmap" "unit.milestone=$ms" \
        "unit.entry_point=$ep" "unit.repo=$repo" "unit.mode=$mode" "unit.worker_session=$ws" "unit.worker_dispatch=$wd"; do
        [ -n "${kv#*=}" ] && f+=("$kv")
    done
    bash "$EMIT" event --scope unit-cost --kind dispatched --koto-dir "$ROOT" ${f[@]+"${f[@]}"} </dev/null >/dev/null 2>&1 || :
}
# retire_stranded: remove the stranded row this dispatch replaced, the one its
# brief input names in `continues` (STRANDED holds it, or nothing). Another
# topic's stranded row on the same unit is never touched. The new worker is
# already launched, so a failed removal is reported, not fatal: the row stays
# stranded, which nothing dispatches or watches, until it is removed with the
# command the report names.
retire_stranded() {
    local old
    [ -n "${STRANDED:-}" ] && [ "$STRANDED" != '[]' ] || return 0
    while IFS= read -r old; do
        [ -n "$old" ] || continue
        bash "$DC_RECORD_HOLDING" --session "$SESSION" --topic "$old" --retire >/dev/null 2>"$WORK/retire.err" ||
            printf '%s: %s is dispatched, but the stranded row %s stands (%s); remove it with state-holding.sh --session %s --topic %s --retire\n' \
                "$PROG" "$TOPIC" "$old" "$(head -1 "$WORK/retire.err")" "$SESSION" "$old" >&2
    done <<EOF
$(jq -r '.[].worker' <<<"$STRANDED")
EOF
}
# clear_rework <unit cell>: a milestone a changes-needed verdict or a reopen sent back
# carries a rework row until a worker is dispatched for it, whose brief
# quoted the row (render-brief.sh); the dispatch confirmed, the row goes.
# The worker is already launched, so a failed removal is reported, not
# fatal: the row stays and the next brief for the unit quotes it again.
clear_rework() {
    local item
    item=$(jq -r --arg u "$1" '[(.work // [])[] | select(.kind == "rework") | .item as $x
        | select($x == $u or ($u | startswith($x + ": ")))][0].item // empty' "$WORK/state.json") || item=""
    [ -n "$item" ] || return 0
    bash "$DC_RECORD_STATE" --session "$SESSION" --done "$item" --kind rework >/dev/null 2>"$WORK/rework.err" ||
        printf '%s: %s is dispatched, but its rework row stands (%s); remove it with state-stored-set.sh --session %s --done "%s" --kind rework\n' \
            "$PROG" "$TOPIC" "$(head -1 "$WORK/rework.err")" "$SESSION" "$item" >&2
}
# names_scope <next>: whether a follow-up row's next step is a /scope
# invocation, by its leading word (/shirabe:scope or /scope), never a
# substring anywhere in the text.
names_scope() {
    local first
    read -r first _ <<<"$1"
    [ "$first" = /shirabe:scope ] || [ "$first" = /scope ]
}
# clear_follow_up <unit cell>: a unit whose landed explore recommended /scope
# carries a follow-up row naming /scope. A holding's Work row at phase
# scoping doesn't take that row (state-stored-set.sh), so a /scope dispatch
# it names removes it here once confirmed; left standing, the record would
# still name /scope as the unit's next step after that step was dispatched,
# until the scope's own merge writes its execution follow-up. As with
# clear_rework, a failed removal is reported, not fatal.
#
# The row is found the way pick-facts.sh found the follow_up the gate let
# through: by tag_key, or by the pick's host prefixed to either side (an
# issue unit `#12` and its row `acme/widgets#12`). A narrower match would
# admit the dispatch and then leave the row standing. The host is
# coord/pick.json's, as read for the gate, or read here on a resumed
# dispatch, which skips the gate. tag_key is state-common.sh's JQ_TAG_KEY,
# taken in a subshell: sourcing that file here would reset this script's
# KOTO from KOTO_BIN.
clear_follow_up() {
    local row item host pick tag_key
    [ "$ENTRY" = scope ] || return 0
    if [ -s "$WORK/pick.json" ]; then pick=$(cat "$WORK/pick.json"); else pick=$(ctx coord/pick.json 2>/dev/null) || pick=""; fi
    host=$(printf '%s' "$pick" | jq -r '.host // "" | strings') || host=""
    tag_key=$(PROG=$PROG; . "$HERE/state-common.sh" >/dev/null 2>&1; printf '%s' "$JQ_TAG_KEY")
    row=$(jq -c --arg u "$1" --arg h "$host" "$tag_key"'
        ($u | split(": ")[0]) as $tag
        | [(.work // [])[] | select(.kind == "follow-up") | .item as $x
           | select(($x | tag_key) == ($tag | tag_key) or ($h != "" and (($h + $x) == $tag or $x == ($h + $tag))))][0] // empty' \
        "$WORK/state.json") || row=""
    [ -n "$row" ] || return 0
    names_scope "$(printf '%s' "$row" | jq -r '.next // ""')" || return 0
    item=$(printf '%s' "$row" | jq -r '.item')
    bash "$DC_RECORD_STATE" --session "$SESSION" --done "$item" --kind follow-up >/dev/null 2>"$WORK/follow-up.err" ||
        printf '%s: %s is dispatched, but its follow-up row stands (%s); remove it with state-stored-set.sh --session %s --done "%s" --kind follow-up\n' \
            "$PROG" "$TOPIC" "$(head -1 "$WORK/follow-up.err")" "$SESSION" "$item" >&2
}

# A unit whose earlier worker was stranded (state-holding.sh --strand) goes
# out again under this new topic, and the brief input names the stranded
# topic it continues in `continues`. The brief names that row's branch and
# last pushed head, so the new worker continues from what was pushed, and
# that row alone is retired once this one is dispatched (PRD R15;
# shirabe#732). A report from the retired topic then matches no holding. A
# unit can hold more than one topic, so a stranded row is taken only by the
# dispatch that names it (shirabe#1588): with no `continues`, STRANDED is
# empty and no stranded row is named or retired. On a new dispatch a
# `continues` naming no stranded holding of the unit is refused here, before
# anything is written; a resumed `dispatching` run already wrote its row, and
# may already have retired the one it continues, so it takes what it finds.
ALL_ROWS=$(dc_record_list "$SESSION")
case "$?" in
    0) ;;
    10) die 8 "the record refused the read for $TOPIC (no open record, or a directed transition in the run log)" ;;
    *) die 2 "reading the holdings failed" ;;
esac
UNIT_IN=$(jq -r '.unit // ""' "$INPUT")
CONTINUES_BAD=""
jq -e '(.continues // "") | type == "string"' "$INPUT" >/dev/null || CONTINUES_BAD=1
CONTINUES=$(jq -r '.continues // "" | strings' "$INPUT")
STRANDED='[]'
if [ -n "$CONTINUES" ]; then
    STRANDED=$(jq -c --arg u "$UNIT_IN" --arg c "$CONTINUES" \
        '[.[] | select(.dispatch_status == "stranded" and .unit == $u and .worker == $c)]' <<<"$ALL_ROWS") ||
        die 2 "the holdings are not JSON"
fi
if [ -z "$STATUS" ]; then
    [ -z "$CONTINUES_BAD" ] ||
        die 1 "refused: brief_input.json's continues is not a string; name the stranded topic this dispatch continues, or leave it out"
    if [ -n "$CONTINUES" ]; then
        dc_valid_topic "$CONTINUES" ||
            die 1 "refused: continues [$CONTINUES] is not a valid topic, so it names no stranded holding of unit [$UNIT_IN]"
        [ "$CONTINUES" != "$TOPIC" ] ||
            die 1 "refused: continues [$CONTINUES] is this dispatch's own topic; a dispatch continues the stranded holding of another topic on unit [$UNIT_IN]"
        [ "$STRANDED" != '[]' ] ||
            die 1 "refused: continues [$CONTINUES] names no stranded holding of unit [$UNIT_IN]; name a topic the record shows stranded on that unit, or leave continues out"
    fi
fi
if [ "$STRANDED" != '[]' ]; then
    jq --argjson s "$STRANDED" '.decisions = ((.decisions // []) + [$s[]
        | ((.pushed_head // "") | if . == "" then null else . end) as $p
        | ((.verified_head // "") | if . == "" then null else . end) as $v
        | {decision: ("This unit was held by worker " + .worker + ", which was stranded: continue from its branch "
            + (if (.branch // "") == "" then "(it recorded none)" else "`" + .branch + "`" end)
            + (if ($p // $v) != null then ", last pushed head `" + ($p // $v) + "`" else ", with no pushed head recorded" end)
            + ", rather than starting over."),
           by: "the coordinator'"'"'s record"}])' "$INPUT" >"$WORK/in.json" && mv "$WORK/in.json" "$INPUT" ||
        die 2 "cannot add the stranded worker's branch to the brief input"
fi

if [ "$STATUS" = dispatching ]; then
    NAME=$(find_session)
    case "$?" in
        0) confirm "$NAME" ;;
        1) RETURN_PATH=$(dc_rp_from_row "$(printf '%s' "$ROW" | jq -r '.return_path // "" | strings')") ;;
        *) die 6 "an earlier run left $TOPIC dispatching and niwa list can't be read to settle it" ;;
    esac
else
    NAME=$(find_session)
    case "$?" in
        0) die 5 "a live session already uses $TOPIC: $NAME" ;;
        1) ;;
        *) die 2 "niwa list can't be read to check $TOPIC is free" ;;
    esac
    RETURN_PATH=""
fi

# The unit becomes the holding's Unit cell, and pick finds a unit's holding
# only by the forms pick-facts.sh reads, so render-brief.sh --units refuses
# any other form against the units pick_facts listed in this pass
# (coord/pick.json, which only pick-facts.sh writes, as pick_facts' action).
# A new dispatch with no coord/pick.json exits 2. A resumed dispatch's
# holding already records its unit, so it isn't checked again.
UNITS_FILE=""
if [ "$STATUS" != dispatching ]; then
    UNITS_FILE="$WORK/pick.json"
    ctx coord/pick.json >"$UNITS_FILE" || die 2 "cannot read coord/pick.json, the units pick_facts listed"
    # The unit pick listed under one of its forms (dc_unit_forms' rule) and
    # what pick_facts said holds it; pick's `paused` already lets a go-ahead's
    # unit through a pause on all. A unit pick didn't list falls back to
    # paused_all; render-brief.sh refuses it below anyway.
    jq -c --arg u "$(jq -r '.unit // ""' "$INPUT")" '
        (.host // "") as $h
        | [.units[]? | .unit as $x | select($x == $u or ($u | startswith($x + ": ")) or ($h != "" and ($h + $x) == $u))][0] as $m
        | {paused: (if $m == null then (.paused_all // null) else ($m.paused // null) end),
           awaiting: ($m.awaiting // null), follow_up: ($m.follow_up // null), verdict_owed: ($m.verdict_owed // false)}' "$UNITS_FILE" >"$WORK/unit-facts.json" \
        || die 2 "coord/pick.json is not pick_facts' JSON"
    PAUSED=$(jq -r '.paused // empty' "$WORK/unit-facts.json")
    [ -z "$PAUSED" ] || die 10 "pause $PAUSED holds this unit, as pick_facts read it: nothing dispatched; submit dispatched: paused"
    # A milestone whose verdict is owed waits for that verdict, never a new
    # worker (docs/designs/DESIGN-milestone-verdicts.md, Decision 1).
    jq -e '.verdict_owed == true' "$WORK/unit-facts.json" >/dev/null \
        && die 10 "a verdict is owed on this milestone, as pick_facts read it: nothing dispatched until its verdict's roadmap edit is confirmed; submit dispatched: paused"
    # A unit parked on a decision waits for its answer like a pause; one
    # whose scoping landed is sent its execution, never scoped again. The
    # exception is a follow-up row that itself names /scope as the next step
    # (an explore landed and recommended it): entry scope goes through, and
    # confirm() removes the row (clear_follow_up). deliver stays refused.
    AWAITING=$(jq -r '.awaiting // empty' "$WORK/unit-facts.json")
    [ -z "$AWAITING" ] || die 10 "decision $AWAITING parks this unit until it is settled, as pick_facts read it: nothing dispatched; submit dispatched: paused"
    if jq -e '.follow_up != null' "$WORK/unit-facts.json" >/dev/null; then
        FU_ENTRY=$ENTRY # emptied below for a /scope the row names: no case arm matches ""
        [ "$ENTRY" = scope ] && names_scope "$(jq -r '.follow_up.next // ""' "$WORK/unit-facts.json")" && FU_ENTRY=""
        case "$FU_ENTRY" in
            deliver|scope)
                printf '%s: refused: this unit'\''s scoping landed as %s; brief its execution (%s), not /shirabe:%s\n' "$PROG" \
                    "$(jq -r '.follow_up.after' "$WORK/unit-facts.json")" "$(jq -r '.follow_up.next' "$WORK/unit-facts.json")" "$ENTRY" >&2
                exit 1
                ;;
        esac
    fi
fi

# Check the brief before anything else happens: a refused input opens no leg
# and writes nothing. It's rendered for real once the return path is known,
# so the brief shows the same invocation the prompt carries.
bash "$HERE/render-brief.sh" --input "$INPUT" --units "$UNITS_FILE" --stdout >/dev/null
case "$?" in
    0) ;;
    1) exit 1 ;;
    *) die 2 "rendering the brief failed" ;;
esac

# The leg, opened once: a resumed run reuses the recorded return path.
if [ -z "$RETURN_PATH" ]; then
    open_leg "$ENTRY" "$(jq -r '.entry_args[0]' "$INPUT")" "left by an interrupted dispatch of $TOPIC"
fi

# The brief, the worker's invocation and the prompt, all from the one builder.
BRIEF=$(bash "$HERE/render-brief.sh" --input "$INPUT" --units "$UNITS_FILE" --workspace-root "$ROOT" --return-path "$RETURN_PATH" --targets-checked)
case "$?" in
    0) ;;
    1) exit 1 ;;
    *) die 2 "rendering the brief failed" ;;
esac
INVOCATION=$(dc_invocation "$INPUT" "$RETURN_PATH") || die 2 "building the invocation failed"
PROMPT=$(dispatch_prompt "$INVOCATION" "$BRIEF") || die 2 "building the prompt failed"

# Write ahead, unless a resumed run's row is already there.
if [ "$STATUS" != dispatching ]; then
    ROW=$(jq -nc \
        --arg unit "$(jq -r '.unit' "$INPUT")" \
        --arg ep "$ENTRY" \
        --arg mode "$(dc_mode "$INPUT")" \
        --arg phase "$(jq -r '.phase' "$INPUT")" \
        --arg rp "$(dc_rp_to_row "$RETURN_PATH")" \
        --arg topic "$TOPIC" \
        --arg repo "$REPO" \
        --arg today "$TODAY" \
        '{unit: $unit, entry_point: $ep, mode: $mode, phase: $phase, dispatch_status: "dispatching",
          return_path: $rp, worker: $topic, repo: $repo, branch: "", verified_head: "",
          dispatched: $today, pull_request: ""}')
    write_row "$ROW"
fi

# The holding names this dispatch's return path now (or did already, on a
# resumed run): end the topic's earlier legs left open (shirabe#1759).
replace_left_legs

# The worker's lineage: the brief it runs and the skill it's asked to run, so
# niwa can put both on the worker's telemetry. niwa takes --brief and --skill
# from 0.28.0; an older niwa refuses flags it doesn't know, which would fail
# the dispatch, so they're added only when `niwa dispatch --help` lists both,
# and the launch is otherwise exactly what it was. The skill is the entry
# point's own name (the skill column of entry-points.tsv), which niwa requires
# as <plugin>:<name> in lowercase letters, digits and dashes. The help is read
# once per run (probe_help), with the grant's flags.
launch_flags
LINEAGE=()
case "$HELP" in
    *--brief*)
        case "$HELP" in
            *--skill*)
                LINEAGE=(--brief "$BRIEF")
                grep -Eq '^[a-z0-9][a-z0-9-]*$' <<<"$ENTRY" && LINEAGE+=(--skill "shirabe:$ENTRY")
                ;;
        esac
        ;;
esac

# Launch (launch_niwa).
launch_niwa "$PROMPT" "$TOPIC" ${LINEAGE[@]+"${LINEAGE[@]}"}
if [ "$RC" -eq 0 ]; then
    NAME=$(sed -n 's/^[[:space:]]*session name: //p' "$LOG" | head -1)
    if dc_session_matches "$TOPIC" "$NAME"; then
        confirm "$NAME"
    fi
    # Launched, but the name line is missing or unexpected: settle it from
    # the listing like any other unclear outcome.
fi

NAME=$(find_session)
case "$?" in
    0) confirm "$NAME" ;;
    1)
        write_row "$(with_status "$ROW" dispatch-failed)"
        case "$RETURN_PATH" in
            message) ;;
            *)
                "$KOTO" request abandon-request "${RETURN_PATH%%:*}" \
                    --rationale "the dispatch of $TOPIC failed" </dev/null >/dev/null ||
                    printf '%s: could not abandon request %s\n' "$PROG" "${RETURN_PATH%%:*}" >&2
                mark_leg "$RETURN_PATH" spent
                ;;
        esac
        if [ "$RC" -ne 0 ] && grep -q "is wider than the dispatcher's grant:" "$WORK/niwa.err"; then
            die 11 "niwa refused $TOPIC's grant as wider than this coordinator's own; report the refusal and don't dispatch it again asking for more"
        fi
        die 4 "niwa dispatch failed for $TOPIC (exit $RC)"
        ;;
    *)
        die 6 "niwa dispatch exited $RC and niwa list can't be read; $TOPIC stays dispatching"
        ;;
esac
