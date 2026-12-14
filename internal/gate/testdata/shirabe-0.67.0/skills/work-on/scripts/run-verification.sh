#!/usr/bin/env bash
# run-verification.sh -- start the verification map's commands for this head,
# bounded, without waiting for them.
# Part of the work-on skill
#
# The `verification` state's default_action runs `--start`. koto gives one
# action run 30 seconds and a test suite takes minutes, so this never runs a
# command itself: it starts a detached supervisor that does, and returns within
# a second. check-verification.sh reads the result the supervisor writes, and
# the state's `poll:` gate waits on it.
#
# The action is also a koto background action on the host pool `suite`
# (koto 0.40.0 and later), so it runs `--hold` after `--start`: see --hold.
#
#   --start --session <s> [--base-ref <ref>]
#       0. A koto key `hosted_of_record` (the hosted-of-record route's record,
#          written by verification-route.sh --record) whose head is not this
#          HEAD is removed (`koto context remove`), so a record left from an
#          earlier head never changes what a run at this head does. A key at
#          this head is kept. koto failing is exit 2; koto not on PATH skips
#          the step, since no key can exist without koto to hold it.
#       1. Resolve HEAD and the merge-base of HEAD and the default branch. With
#          koto on PATH, take the head's lock and, holding it, read the context
#          key `verification_rerun_request` (its text is the reason for a
#          re-run). Present: archive the result as --archive does (which runs
#          inside this hold rather than taking the lock again), remove the key,
#          release the lock and go on, so step 2 finds no result and a fresh
#          suite starts in the next attempt folder. A refused archive (a pass,
#          no result, a dirty tree, an empty reason, the cap spent, a ledger
#          that disagrees with the disk) removes the key all the same, says why
#          on stderr, and goes on as if there were no request, so a pass is
#          still reused. A failed read of the request, or of the ledger, keeps
#          the key and re-runs nothing: a failed read is not an empty ledger.
#          When another live process holds the lock, a suite is running at this
#          head, so a request names a result that is no longer current: the key
#          is removed without the lock and nothing is archived.
#       2. A result for this head and merge-base already on disk: exit 0.
#       3. Tracked files with uncommitted changes: write a `dirty-tree` result.
#       4. Read the map at the merge-base
#          (`git show <merge-base>:.claude/shirabe-extensions/verification-map.json`),
#          so a branch that edits the map is still verified by the map it
#          started from. Doesn't parse: `bad-map`. Absent: the repository's
#          own test entry point at the merge-base runs in the map's place, as
#          a one-command map with the id `entry-point` that selects every
#          path (the first of a Makefile `test` target, scripts/test.sh,
#          go.mod, Cargo.toml, a package.json test script; see
#          nomap_entry_point). No entry point: a `no-map` result.
#       5. Select commands for `git diff --name-only <merge-base>..HEAD`.
#          Nothing selected: the entry point as in step 4, or `no-map`
#          without one. A selected `unattended: false` command: `attended`,
#          and nothing is started.
#       5b. In a fix round, carry what the run it follows passed (below).
#       5c. Under this head's hosted-ci plan with placements, start only the
#          commands placed local_only; the hosted ones run on their twins
#          (start_placed).
#       6. A lock naming a live supervisor for this head: exit 0. A lock
#          whose process is gone is removed.
#       7. Start the supervisor held, in its own process group (job control,
#          not a new-session command, which the macOS floor lacks), standard
#          input from /dev/null, both outputs to its log, koto's tick marker
#          (KOTO_TICK_SESSION) removed from its environment. It waits on a
#          fifo before it reads anything. Take the lock in the supervisor's
#          pid, so the lock never names a process that ends before the run
#          does. Under the lock, a result for this head and merge-base that
#          appeared since step 2 (a supervisor that finished in between) stops
#          the start, with the held supervisor let go. Otherwise take the
#          next free attempt number n at this head, create attempts/<n>/,
#          record n in run.json as "attempt", release the supervisor and exit
#          0. A --start stopped before the release leaves a supervisor that
#          reads end of file, removes the lock it names and exits, having run
#          nothing. None of the koto calls in steps 0 and 1 waits on a suite,
#          so this stays fast.
#   --archive --session <s> --reason <text> [--base-ref <ref>]
#       Set the result at this head aside so the next --start runs the suite
#       again. The reason is cleaned first (verification-eligibility.sh's
#       VE_CLEAN_JQ: control characters, newlines, ANSI escape sequences and
#       Unicode format characters stripped, capped at 500 characters). Then,
#       all under the head's lock, so no supervisor starts while the attempt
#       moves: the file checks, the ledger read, the count, the cross-check
#       against the disk, the eligibility check, the ledger write and the move.
#       Refuses, exit 1, moving nothing and writing nothing, when the reason is
#       empty after cleaning, koto is not on PATH, a live supervisor holds the
#       lock, there is no result for this head and merge-base, run.json records
#       an `attempt` that isn't a whole number from 1 to 999999999, the ledger
#       can't be read or doesn't parse, the ledger's count of lines at this head
#       and merge-base disagrees with the archived attempts/*/result.json files
#       at that pair, VE_CAP (2) attempts are already archived at the pair
#       (`over-cap`), or verification-eligibility.sh doesn't call the result
#       `eligible`. Otherwise it appends one JSON line for the outgoing attempt
#       to the koto context key `verification_attempts` (the ledger), reads the
#       key back and checks the line landed, and only then moves result.json
#       and run.json into attempts/<n>/, n being the attempt run.json records
#       (the next free folder for a run.json from before attempt folders).
#       Prints one line naming the archived attempt and exits 0.
#
#       One disagreement is recovered rather than refused: an archive stopped
#       between its ledger write and its move leaves a last ledger line at this
#       head and merge-base naming folder n, one line more than the disk
#       holds, and no attempts/<n>/result.json. Then the eligibility check runs
#       against the ledger without that line, and the move finishes without a
#       second line. A ledger line:
#
#         {"attempt": <ledger lines at the pair + 1>, "folder": n, "head",
#          "merge_base", "exit", "status", "reason" (cleaned),
#          "archived_at": "<UTC ISO 8601>", "commands": [{"id" (cleaned),
#          "exit_status", "timed_out", "duration_secs",
#          "log": "attempts/<n>/<index>-<name>.log", or null for any other
#          path}]}
#
#       `exit` is the gate exit the result came through, worked out from its
#       records the way check-verification.sh ranks them
#       (verification-eligibility.sh's verification_gate_exit): 1 when a
#       command failed, beside a timed-out one or not, and 5 for a timeout
#       with nothing failed, held at the timed-out hold.
#   --hold --session <s> [--at-most <secs>] [--base-ref <ref>]
#       Wait while a supervisor of this head is running, then exit 0. Without
#       --at-most this is the action's form, and it waits
#       only when KOTO_BACKGROUND_OF names <s>, which koto sets on the command
#       of a background action: there koto's runner ends every process the
#       command started as soon as the command returns, the supervisor among
#       them, and frees the action's pool slot. So the command stays for as
#       long as the suite runs, and the slot is held for exactly that long.
#       The wait has no bound of its own: the action's timeout_secs is the
#       runner's, which stops the command and the supervisor together. With
#       the variable unset or naming another session (an action koto runs
#       inside a tick, as a koto older than pools does, a suite, a person)
#       it exits 0 at once, and the supervisor outlives --start as it always
#       has. With --at-most (a whole number from 1 to 3600) it is the
#       agent's form, run between two ticks of a session whose suite is
#       running: it waits whoever calls it, for no longer than <secs>, and
#       exits 0 when the supervisor has ended or the time is up, so one tool
#       call waits where a tick no longer does. Either form starts nothing,
#       writes nothing and never calls koto.
#   --locate --session <s> [--base-ref <ref>]
#       Print three lines: the head, the merge-base, and the result file's
#       path. check-verification.sh calls this so the path rules live here.
#   --in-flight --session <s> [--base-ref <ref>]
#       Exit 0 when a live supervisor of ours holds this head's lock, 1 when
#       none does. Starts nothing and writes nothing. check-verification.sh
#       asks it when there is no result for this head, so a head with no run
#       in flight is told apart from one whose run hasn't finished yet.
#   --launch --session <s> [--base-ref <ref>]
#       Count one launch attempt for this head, in <head dir>/launches, and
#       exit 0; at the cap of 3 counted attempts, count nothing and exit 1
#       (2 when the count can't be read or written). The verification
#       state's action runs it before --start and, on 1, exits 0 without
#       starting anything. That is the only way to bound the attempts: koto
#       skips a state's gates when its action fails and starts the action
#       again on the next tick, with no limit and no template setting for
#       one. So the launcher is tried at most 3 times, and then the action
#       succeeds without launching, the gates run, and the verdict exits 7.
#       The file lives in the head's own directory, so a new head starts at
#       0; --start removes it once it has released a supervisor, and on every
#       exit where none was needed (a result for the head stands, or a live
#       supervisor holds its lock), so the count is of launch attempts in a
#       row that launched nothing a run needed.
#   --launch-check --session <s> [--base-ref <ref>]
#       The same cap, read only: exit 0 under it, 1 at it, 2 on an error.
#       The verdict gate asks it to tell a launcher at its cap (7) from a
#       head whose run hasn't been started yet (6).
#   --plan --session <s> [--shared-branch <branch>] [--base-ref <ref>]
#       VERIFICATION=auto's resolution, the routing gate of the work-on
#       template's verification_plan state. Starts nothing and writes no
#       result. When no changed path (both sides of a rename) is in the ci,
#       security, template or engine class of review-level.sh classify
#       (with --local and the repository's own rules file at the
#       merge-base, when it has one), nor
#       under the top-level scripts/ the hosted gate runs from the branch
#       (PLAN_PLANNER_PREFIX), it places each command the run would start,
#       the first rule that holds deciding:
#         - `local_only`: its map row says `local_only: true`, or
#           `signoff_only: true` (such a row exists so that a local run
#           signs its unit off and spares the hosted run, so placement
#           leaves it here even when a job runs it);
#         - `unit`: its row names coverage units (`units`), or its argv is
#           a coverage unit's `run`; placed on its declared twin, else on a
#           pull-request job that runs every one of its units' `run` argvs,
#           directly or through the suite list the unit is an entry of;
#         - `hosted`: on its declared twin (the row's `hosted`), else on an
#           inferred one, a pull-request job of the tree at HEAD that runs
#           exactly its argv (a row that runs a suite list itself, with no
#           coverage unit, isn't found through the list and stays local)
#           (ci-argv-jobs.sh says which jobs count: Linux or macOS on a pull
#           request, no `if` but the pull_request event, no reusable
#           workflow);
#         - `local_only` otherwise: nothing hosted runs it.
#       A declared twin, a unit's or a hosted command's, is checked against
#       the workflows at HEAD (ci-argv-jobs.sh twins). When one's workflow or
#       job isn't there the plan resolves `held` (exit 5), reason `a declared
#       twin is not at the head: <check>: <workflow>/<job>[; ...]`: nothing
#       on the pull request runs that command, and running it here would
#       hide a map that names a job CI no longer has, so the run holds until
#       the map or the workflows agree. When the coverage reader can't run,
#       only the workflow file is checked: a missing one holds the same way,
#       and a present one keeps the command on its twin, the placement's
#       reason saying the job wasn't checked.
#       Nothing hosted: `local` (exit 1), reason `no hosted twin, declared
#       or inferred, for: <checks>`. Otherwise `hosted-ci`: exit 0 with the
#       reason `hosted twins cover every selected command` when nothing is
#       local_only, else exit 1, the reason naming the local-only checks,
#       which --start then runs alone. A row whose `units` or `local_only`
#       is malformed resolves local, naming it. "Would
#       start" is --start's selection after a fix round's carry (step 5b): a check the carry marks `carried` runs
#       nothing, so it needs no twin, and a round with nothing left to start
#       resolves to local, where its carried records make the result. It also
#       resolves to local, saying why, for a non-empty --shared-branch (a
#       step on /execute's shared branch, whose pull request is /execute's),
#       for a session holding `verification_twin_gone` (ci_monitor found a
#       twin gone; see --twins), and for a dirty tree, a bad map at the
#       merge-base or an attended command, all of which --start settles
#       without a run.
#
#       A repository with no map at the merge-base, or a map that selects
#       nothing for the change, is one of three cases (plan_nomap):
#         - a pull-request workflow at the merge-base reaches the change (its
#           pull_request or pull_request_target trigger admits the target
#           branch and the changed paths, and raises the default activity
#           types; a trigger it can't parse counts as reaching):
#           `hosted-ci` (exit 0), reason `no verification map: hosted CI is
#           the build of record`, the workflow in the record's `workflow`;
#         - otherwise, a test entry point (see --start step 4): `local`
#           (exit 1), the command in the record's `entry_point`;
#         - otherwise `none` (exit 3): nothing verifies the change. The
#           notice in the record's `notice` goes to stdout and stderr.
#       With the koto key `zero_checks` present (ci_monitor found no hosted
#       checks at the head after the start window), the plan never resolves
#       hosted-ci: a map's selection resolves local, and no map resolves to
#       the entry point or none, so it never exits 2 on that ground.
#
#       It first removes any `verification_plan` an earlier visit left, then,
#       either way, writes the koto key `verification_plan`:
#
#         {"schema": "shirabe-verification-plan/v1", "head", "merge_base",
#          "resolution": "hosted-ci|local|none|held", "reason", "started":
#          [{"check", "id", "hosted"}], "carried": [{"check",
#          "carried_from"}], "decided_at"}
#
#       with `workflow`, `entry_point` ({"id", "argv", "from"}), `notice`,
#       `zero_checks: true` and `placements` added only when they apply, and
#       prints `<resolution>: <reason>`, then one line a placement. A
#       placement is {"check", "place": "unit|hosted|local_only", "units",
#       "job": "<workflow file>/<job>" or null, "reason"}, with "twin":
#       "declared|inferred" on a hosted or unit one and the "argvs" an
#       inferred one was found by. A twins resolution's reason is `hosted twins
#       cover every selected command` when nothing is left here, and `hosted
#       jobs run <n> of <m> started commands; the local-only ones run here:
#       <ids>` when some are placed local_only. Without koto on PATH it resolves to
#       local and records nothing. Exit 2: usage, a koto read or write that
#       failed, or no HEAD or merge-base; the template sends that, like exit
#       3, to verification_deferred, whose --deferral records it as hosted.
#       Exit 5: `held`, the reason also on stderr; no edge leaves on it but a
#       `plan_status: blocked` submission, so the run holds, and a tick at a
#       head whose map and workflows agree decides again.
#   --resolved --session <s> [--base-ref <ref>]
#       Print `hosted-ci` when the session's `verification_plan` resolved to
#       hosted-ci, placed no command local_only (one placed so ran here, so
#       the run verified locally too) and the session holds no
#       `verification_twin_gone`, `none` when it
#       resolved none, else `local` (no record included). Exit 0, or 2 when
#       koto can't answer or the record is not one JSON object (said on
#       stderr). pr_creation's deferral record gate reads it for an
#       auto run.
#   --deferral --session <s> [--base-ref <ref>]
#       verification_deferred's deferral_reason gate, for an auto run: which
#       reason the deferral carries. 0 a twins resolution, 4 the no-map hosted
#       resolution, 3 none, 1 anything else (a plan that exited 2 or -1, or no
#       record): it writes an undecided record (resolution `hosted-ci`,
#       reason `the verification plan could not decide: hosted CI is the
#       build of record`, `undecided: true`, `replaced` naming what it
#       replaced), so the deferral and ci_monitor read the run as hosted. 2
#       koto can't answer, or the record is not one JSON object (said on
#       stderr; nothing is written over it).
#   --zero-checks --session <s> [--base-ref <ref>]
#       ci_monitor's zero_checks_route gate, for an auto run. Never exits 2:
#       a failure is said on stderr and exits 0. It reads the plan's record
#       first and the checks only when it could route: 3 is possible for a
#       hosted-ci resolution with no `zero_checks` key, 5 for none, or for
#       local with `zero_checks` recorded or an `entry_point`; anything else
#       exits 0 unread. It reads the pull request for the branch
#       (`gh pr list --head`) and its checks (pr-checks.sh --json bucket).
#       Any check: 0. None: the first read at a head records
#       `zero_checks_seen` ({"head", "at"}) and exits 0; a later one exits 0
#       inside the window (SHIRABE_ZERO_CHECKS_WINDOW seconds, 600 by
#       default) and the route past it.
#   --twins --session <s> [--base-ref <ref>]
#       ci_monitor's re-check, before its green edge. Exit 0 when the run did
#       not resolve to hosted-ci (as --resolved decides), and when the record
#       started no command: a hosted resolution with no map behind it (the
#       repository's pull-request workflow, or a plan that could not decide)
#       resolved with no twin, so none can go. Otherwise it fetches
#       the default branch when it is a remote-tracking ref (origin/<b>), reads
#       its current map, and exits 0 when each started command of the record
#       still has one of the twins it resolved with: the same workflow, job
#       and runs on the same row, with the workflow file on the default
#       branch. A record with `placements` is read by placement: a command
#       with a declared twin is checked against the map as above; a
#       local_only command ran here and has no twin to lose, so it is
#       skipped; and one with an inferred twin (hosted or unit) is looked up
#       again in the default branch's workflows, where one job must still
#       run every argv it was placed by.
#       Exit 1, naming each check on stderr, when one has none (or the
#       map is gone or isn't a map), which sends the run back to local
#       verification. Exit 2 when koto, the fetch or git can't answer.
#   --relevant --session <s> [--ci-wait <all|>] [--base-ref <ref>]
#       ci_monitor's relevant set: the checks the run waits on before its
#       green edge (ci-relevant.sh runs this on every read of ci_passing).
#       Prints `off`, writes nothing and exits 0, so the run waits on every
#       check as before, when --ci-wait is `all` (CI_WAIT=all; without the
#       flag the CI_WAIT environment variable is read), when the merge-base
#       has no map, or one that is not one JSON value, has no
#       `always_required` key, an `always_required` that is not an array of
#       {workflow, job} objects (workflow a file under .github/workflows/,
#       job the check's name), or a map --start's selection refuses, and when
#       the set comes out empty; each but CI_WAIT=all is named on stderr. An
#       empty `always_required` array counts as present. Otherwise the set is
#       the union of two reads, each the `hosted` twins of the commands
#       --start's selection (VL_SELECT_JQ, over `git diff --name-only
#       <merge-base>..HEAD`) picks plus the map's `always_required`: one of
#       the merge-base's map, and one of the current default branch's,
#       fetched first when it is a remote-tracking ref, as --twins does. A
#       current map that is absent or doesn't parse adds nothing, and says
#       so; the union never drops a merge-base entry. Each check of the set is
#       one line per display name its workflow file has at HEAD, the
#       merge-base or the default branch (`name:`, or the file's path when it
#       has none, which is what GitHub shows): `<workflow file>\t<job>\t
#       <display name>`, sorted, the format pr-checks.sh --relevant reads.
#       A non-empty set also gets one line per workflow the change edits (a
#       changed .yml or .yaml directly under .github/workflows/, still at
#       HEAD): `<workflow file>\t*\t<display name at HEAD>`, the job `*`
#       standing for every check of that workflow. Verification of such a
#       change runs locally (the ci class), so no twin covers it, and the
#       edited workflow's own checks are the ones that run the edit (#2244).
#       Each workflow of an inferred twin in the run's `verification_plan`
#       adds `<workflow file>\t*\t<display name>` the same way: its job id
#       is not its check's name, so every check of that workflow is waited
#       on. An empty set stays `off`, which already waits on every check.
#       The lines go to the koto key `relevant_checks.txt` and to stdout.
#       Exit 2: usage, koto, the fetch or git failing.
#   --await-removals
#       Check once whether a build-output removal is still running in this
#       work tree, and exit: 0 when none is (no records directory, no records,
#       or only ended or unparsable ones), 1 when one is, each live record
#       named on stderr, 2 only for a usage error. Takes no --session,
#       resolves no merge-base, starts no command and changes nothing. A
#       directory git can't answer for reads as no records directory, so this
#       exits 0 there too. work-on.md's `await_removals` gate runs it before
#       setup, whose baseline builds.
#   --supervise <dir>
#       Internal: the supervisor. Never calls koto (only --start's steps 0
#       and 1 do). Reads one line from its fd 3 before anything else and runs
#       only when --start wrote `go` there.
#
# A build-output removal (clean-build-output.sh) renames a work tree's
# declared build output into trash inside its git directory and deletes it
# in the background, recording each removal as removal-<stamp>.json in the
# directory build-output-lib.sh's bo_dir names. A build started while a delete
# is still running competes with it for the same disk, so the supervisor,
# after it takes the run's start time and before its first command, waits
# while any record there reads live (bo_record_live, the one judgement the
# cleanup's reaper uses too). The wait spends the run's own budget, so
# --start still returns at once and the run never outlives its budget
# because of it. A record that doesn't parse counts as ended and is named
# once on stderr. When the budget runs out with a record still live, the
# supervisor starts no command and writes a `removal-running` result with
# `commands: []` and a `detail` naming the record, which check-verification.sh
# holds on as it does on `supervisor-error`; --start keeps it (step 2), so a
# held tick never starts another wait. The runner only reads the records
# directory: it never deletes, renames or rewrites anything in it. Only the
# supervisor and --await-removals load build-output-lib.sh; one that can't
# load it says so and reads no record, as work-on's gate passes a plugin root
# with no runner.
#
# --base-ref names the default branch. Without it: the ref origin/HEAD points
# at, else origin/main, else main.
#
# A fix round's carry (step 4b). A session whose koto context holds
# `fix_round.json` ({from, round, base}, written by fix-round.sh) is a fix
# round, and `base` is the head the run it follows left. That run is the
# previous round (the line before this session's in the original's
# `fix_rounds.jsonl`), else `from`. Its result is found by the same path
# rules as --locate, with that session and head = base; when there is none,
# the newest result with status `done` that session wrote at an ancestor of
# base (`git merge-base --is-ancestor`) is used instead, since a run that
# reached done often committed after its verification. The head of the
# result used is the carry base, and the round's own diff is
# `git diff --name-only <carry base>..HEAD`, so commits between the parent's
# verified head and the round's base count as the round's changes. Selection
# for the result is still the merge-base diff, so the round's set of checks
# is a full run's; only what runs changes. For each selected check:
#   - the parent's record for the same check passed (`outcome` passed or
#     carried) with the same argv, and the round's diff, selected through the
#     same map, doesn't select it: it doesn't run. Its record is written with
#     `outcome: carried` and `carried_from: {session, head}` naming the
#     parent session and the carry base, exit_status 0, duration_secs 0,
#     not_started false, log and suites null;
#   - the parent passed it and the round's diff selects it: it runs, and an
#     `each` row's command (check `<row id>:<leaf>`) gets
#     SHIRABE_VERIFY_BASE=<carry base> in its environment, so check-skill.sh
#     --changed diffs against it, not the merge-base;
#   - otherwise (the parent failed it, timed out, never ran it) it runs as in
#     a full run, with no SHIRABE_VERIFY_BASE.
# A round that touches shared code reruns the full selection: when the
# round's diff holds a path outside one skill's directory (not under
# skills/<name>/) or a path no map entry matches, nothing is carried, since
# such a path selects no check for the skills whose suites may run it.
# The carry is also off, and every selected check runs, with no
# fix_round.json, with `fresh: true` in it (fix-round.sh start --fresh), with
# SHIRABE_VERIFY_FULL=1 in --start's environment, without koto on PATH, or
# when the base or no parent result at or before it can be read; each but
# the first says so on stderr. koto runs this launcher in a cleared
# environment, so SHIRABE_VERIFY_FULL=1 takes effect on a --start run by
# hand. A koto failure reading the keys is exit 2, as in step 0. A result
# already at this head stands either way: move it aside to run again.
#
# Where things go: ${XDG_STATE_HOME:-$HOME/.local/state}/shirabe/verification/
# <session>/<head>/, every directory created with mode 0700, outside every
# repository, and only the ten most recent heads per session kept. The head
# directory holds the supervisor's log, run.json, the lock and result.json, and
# one folder per attempt, attempts/<n>/, numbered from 1, holding that
# attempt's command logs (<index>-<id>.log, mode 0600, the id with every
# character outside [A-Za-z0-9._-] replaced) and, once archived, its
# result.json and run.json. A run.json from before attempt folders, with no
# "attempt", keeps its command logs in the head directory itself. result.json
# is written atomically:
#
#   {"schema": "shirabe-verification-result/v1", "head": "...",
#    "merge_base": "...", "status": "done|no-map|bad-map|attended|dirty-tree|
#    timed-out|supervisor-error|removal-running", "detail": "...", "finished_at": "<UTC
#    ISO-8601>", "commands": [{"id", "check", "argv", "exit_status",
#    "duration_secs", "timed_out", "runaway", "not_started", "pgid", "log",
#    "outcome", "suites", "carried_from", "local_ci"}]}
#
# `carried_from` ({session, head}) is on a carried record only. `local_ci` is
# on a coverage unit's record only (below).
#
# The plan log. The koto session ends and takes verification_plan with it, so
# each record --plan writes is also appended, as one JSON line, to a file per
# UTC day: ${XDG_STATE_HOME:-$HOME/.local/state}/shirabe/verification-plans/
# <YYYY-MM-DD>.jsonl (the directory mode 0700, the file 0600). A plan line is
# {"kind": "plan", "logged_at", "repository", "session", "record"}, the record
# exactly as written to koto; each result.json written for a head adds
# {"kind": "result", "logged_at", "repository", "session", "head",
# "merge_base", "status", "finished_at", "commands": [{"id", "check",
# "exit_status", "timed_out", "outcome", "local_ci"}]}. `repository` is
# <owner>/<name> read from the checkout's origin URL on github.com, else null.
# scripts/verified-once.sh reads the log to tell a head verified here
# (`once: local-only`) or by nothing (`none`). The log stays on this machine;
# a write to it that fails says so on stderr and changes no exit.
#
# Coverage units. A selected plain row (not an `each` row, not carried) whose
# id is the id of a unit in the map's `coverage` section is a coverage unit:
# --start marks it `unit: true` in run.json, and the supervisor runs it
# through the local runner, scripts/local-ci.sh beside this plugin's skills/
# (SHIRABE_LOCAL_CI_RUNNER names another program, for tests only), never in
# the working tree. Before the other commands, every such unit of the run goes
# to one runner call, `local-ci.sh --commit <head> --unpushed --unit <id>...`,
# bounded like a command (the run's remaining budget, the largest max_procs of
# the units, at least 256) and logged to attempts/<n>/local-ci.log. --unpushed
# because the run comes before the push. The runner's record, named on its
# `local-ci: record <path>` line, is copied to <head dir>/local-ci.json. Each
# unit's record then comes from the runner, with `log` the runner's log and
# `local_ci` {exit (the runner's), outcome (the unit's), reason, record (the
# copy's path, or null)}:
#   - exit 0, 1 or 13 with a record: the unit's lines in it (a per-platform
#     unit has one per leg). A failed line: outcome failed, exit_status the
#     runner's exit. Passed lines, the rest not covered: passed. Otherwise
#     (not run because of this host, such as a tool off its pin, a platform
#     the unit doesn't cover, no container runtime): the unit runs here as
#     any command does, as it did before units went through the runner, and
#     its record gets `local_ci: {fallback: <the runner's reasons>}`. The
#     one exception is a sign-off-only command (`signoff_only: true` on its
#     map row): it exists only so its unit can be signed off locally, and
#     this host can't sign it off, so it does not run here. Its record gets
#     outcome skipped-no-signoff, exit_status null and `local_ci` {exit,
#     outcome "not-run-here", reason (the runner's reasons), record}, and the
#     supervisor's log gets one line, `<id> skipped: sign-off only, and this
#     host can't sign it off (<reasons>)`. So the rule is: runner exit 0, 1
#     or 13, a readable record with lines for the unit, none of them failed
#     and not a pass (a not-run line, such as a tool off its pin or no
#     container runtime, or every line not-covered, a platform the unit's
#     class doesn't cover) means skip for a sign-off-only command and
#     fallback for any other;
#   - exit 12 (a conflict with the default branch), 16 (the commit changes a
#     unit's definition) or 17 (the drift check found the workflows and the
#     map disagree): every unit of the call failed, exit_status the runner's
#     exit, since hosted CI would fail the same way;
#   - the runner stopped at its bound: timed-out-limit, or failed for a
#     runaway, as a command;
#   - anything else (the runner missing, exit 2 such as no network to fetch
#     the default branch, 10, 11, 14, 15, a signal, no readable record, or no
#     line for the unit): the runner refused for a reason outside the change,
#     so each such unit runs here as any command does, and its record gets
#     `local_ci: {fallback: <reason>}`. A sign-off-only command falls back
#     here too: nobody knows whether this host could have signed it off.
# A unit is never run both ways. The result for the head is reused as any
# result is (step 2), so the runner runs once per head and merge-base.
#
# `id` is the map row's id; `check` names the check the record is: the row id
# for a plain row, `<row id>:<last argv>` for an `each` row (check-skill's
# `check-skill:coordinate`), so two runs of one row are told apart.
# `finished_at` is when the result was written; the hosted-of-record record's
# taken_at may not be earlier.
#
# Each command's `outcome` says how it ended, as one of six values:
#   passed            exit 0 inside its limit;
#   carried           not run: a fix round's parent passed it at the carry
#                     base and the round's diff doesn't select it (above);
#                     the verdict counts it as passed;
#   skipped-no-signoff
#                     not run: a sign-off-only coverage unit the local runner
#                     could not run on this host (above); the verdict counts
#                     it neither as a failure nor as a pass, and a fix round
#                     never carries it;
#   timed-out-limit   stopped at its timeout_secs (or the run's budget), unless
#                     its suite summary lists a finished-failed suite;
#   timed-out-inside  a nonzero exit from a row that declares `timeout_form`,
#                     where the log reports at least one failure line and every
#                     failure line matches the form;
#   failed            anything else: a nonzero exit, a stop at the limit with
#                     a finished-failed suite, a runaway, a command that never
#                     started (whose flags still say which).
# A failure line is one check-skill.sh's own report counts as one: optional
# leading space and a colour code, then FAIL or `not ok` (FAILURE_LINE_RE).
# `suites` is the summary the command left at $SHIRABE_SUITE_SUMMARY, which the
# supervisor sets to <head dir>/<index>-<id>.suites.json for each command and
# clears before it starts, so a file an earlier run left is never read: an
# object of four string arrays, passed, failed, running and not_started, or
# null when the command wrote none (or wrote something else).
# check-verification.sh ranks the verdict on outcome (its header has the
# order): a failed record exits 1, a timed-out one exits 5 when the
# hosted-of-record route is open and 4 when it isn't.
#
# The bound on each command (verification-lib.sh's verification_exec is the
# code): its own process group and its own deadline
# (timeout_secs; TERM to the group, then KILL), and a watchdog that counts the
# group's processes and kills the group when the count passes max_procs. Where
# `systemd-run --user --scope` works, the command also runs in a scope with
# TasksMax at twice max_procs plus 64: a hard ceiling for a storm between two
# watchdog polls, set well above max_procs on purpose. At the ceiling a fork
# fails, and a shell whose fork fails exits, often before the next poll; the
# watchdog then never sees the count and the runaway reads as an ordinary
# failure (exit 1). With the ceiling well above the bound, the watchdog sees
# the count pass max_procs first. (TasksMax also counts threads, which the
# watchdog doesn't, hence the fixed headroom.) The group is killed after every command, so nothing a
# command left running outlives it, and a HUP, INT or TERM that stops the supervisor stops the
# running command's group first (TERM, then KILL). A descendant that moves to its own session
# or process group escapes both; the schema reference states that residual.
#
# The bound on the whole run: the supervisor stops after BUDGET_SECS (6900,
# under the verification gate's poll timeout_secs of 7200, so the run can't
# outlive the wait for it, and 300 seconds under the verification action's
# timeout_secs of 7200, koto's default [background] max_timeout_secs, so the
# supervisor writes its result before koto's runner stops it). A command still running at the budget is killed as a timeout, the
# commands after it are not started, and the result's status is `timed-out`.
# SHIRABE_VERIFICATION_BUDGET_SECS overrides it for tests; koto's cleared
# environment never carries it.
#
# Test hook, read only from the environment, which koto's fixed environment
# never carries. Only the tests set it, to stop --start at a point and kill it
# there:
#   SHIRABE_VERIFICATION_TEST_PAUSE  a directory: at a point <p> the test
#                                    armed with `<p>.wait`, touch
#                                    `<p>.reached` and wait for `<p>.go`, as
#                                    long as test_pause's loop bound allows.
#                                    Points, all in --start: lock, held,
#                                    started
#
# Exit status: 0 the launcher did its job (a result exists, or a supervisor is
# running, or --archive archived); 1 --archive refused; 2 it could not decide
# (usage, a missing tool, no HEAD, no merge-base, no state directory). The
# verdict is never this script's exit. --await-removals has its own (above),
# and so does each mode a gate routes on (--plan, --deferral, --zero-checks,
# --twins): its exit is the route, as its entry above says.
#
# Written for the bash 3.2 floor, without `set -e`, and without the GNU-only
# time-limit and new-session commands, which the macOS floor lacks.

set -u

HERE=$(cd "$(dirname "$0")" && pwd)
SELF="$HERE/$(basename "$0")"
MAP_PATH=.claude/shirabe-extensions/verification-map.json
KEEP_HEADS=10
RESULT_SCHEMA=shirabe-verification-result/v1
BUDGET_SECS=6900
# VERIFICATION=auto's record (--plan), the key ci_monitor's demotion edge
# writes, the deferral reason a hosted resolution carries, and the path
# classes that keep a run local.
PLAN_KEY=verification_plan
PLAN_SCHEMA=shirabe-verification-plan/v1
GONE_KEY=verification_twin_gone
HOSTED_REASON="hosted twins cover every selected command"
# A repository with no map (or a map that selects nothing): the reason of its
# hosted resolution, the reason a plan that could not decide defers with
# (--deferral), the plan-time notice for none, the id of the one command
# inferred from its test entry point, and where the pull-request workflows are
# read (see plan_nomap).
NOMAP_HOSTED_REASON="no verification map: hosted CI is the build of record"
UNDECIDED_REASON="the verification plan could not decide: hosted CI is the build of record"
NONE_NOTICE="notice: nothing will verify this change. The repository has no $MAP_PATH at the merge-base, no pull-request workflow whose on: block reaches the change, and no test entry point (a Makefile test target, scripts/test.sh, go.mod, Cargo.toml, or a package.json test script). The run goes on to its pull request, whose body must say the repository has no verification. A one-line map names a command for the next run."
ENTRY_ID=entry-point
WORKFLOW_DIR=.github/workflows
# ci_monitor's zero-checks edge (--zero-checks): the key that edge writes, which
# --plan reads to stop resolving hosted, the key recording when zero checks
# were first seen at a head, and how long a head may report none before that
# counts (the start window; SHIRABE_ZERO_CHECKS_WINDOW overrides it in tests).
ZERO_KEY=zero_checks
ZERO_SEEN_KEY=zero_checks_seen
ZERO_WINDOW=${SHIRABE_ZERO_CHECKS_WINDOW:-600}
# ci_monitor's relevant set (--relevant).
REL_KEY=relevant_checks.txt
# The job of a relevant line that stands for every check of its workflow.
REL_EVERY_JOB='*'
PLAN_RISKY_CLASSES="ci security template engine"
# The repository's own review-level rules, read at the merge-base and passed to
# `review-level.sh classify --local`, so its classes count toward the risky ones.
PLAN_LOCAL_RULES=.claude/shirabe-extensions/review-level-rules.tsv
# The top-level directory a hosted twin's job runs from the branch itself: the
# skill gate plans and runs its suites with scripts/skill-gate.sh,
# scripts/check-skill.sh and scripts/lib/. A change there could make the twin
# pass without running a suite, so it keeps the run local whatever the map says.
PLAN_PLANNER_PREFIX="scripts/"
# The failure lines a timeout_form is matched against: the pattern
# check-skill.sh's show_suite_failure uses to pick a failed suite's FAIL lines,
# in jq's regex syntax (passed with --arg, so read as written).
FAILURE_LINE_RE='^[[:space:]]*(\x1b\[[0-9;]*m)?(FAIL|not ok)([^A-Za-z]|$)'

usage() {
    cat >&2 <<'EOF'
Usage: run-verification.sh --start --session <s> [--base-ref <ref>]
       run-verification.sh --hold --session <s> [--at-most <secs>] [--base-ref <ref>]
       run-verification.sh --archive --session <s> --reason <text> [--base-ref <ref>]
       run-verification.sh --locate --session <s> [--base-ref <ref>]
       run-verification.sh --in-flight --session <s> [--base-ref <ref>]
       run-verification.sh --launch --session <s> [--base-ref <ref>]
       run-verification.sh --launch-check --session <s> [--base-ref <ref>]
       run-verification.sh --plan --session <s> [--shared-branch <branch>] [--base-ref <ref>]
       run-verification.sh --resolved --session <s> [--base-ref <ref>]
       run-verification.sh --deferral --session <s> [--base-ref <ref>]
       run-verification.sh --zero-checks --session <s> [--base-ref <ref>]
       run-verification.sh --twins --session <s> [--base-ref <ref>]
       run-verification.sh --relevant --session <s> [--ci-wait <all|>] [--base-ref <ref>]
       run-verification.sh --await-removals
EOF
}

die() {
    echo "run-verification: $*" >&2
    exit 2
}

test_pause() {
    local d=${SHIRABE_VERIFICATION_TEST_PAUSE:-} i=0
    [ -n "$d" ] && [ -d "$d" ] && [ -e "$d/$1.wait" ] || return 0
    : > "$d/$1.reached"
    while [ ! -e "$d/$1.go" ] && [ "$i" -lt 300 ]; do
        sleep 0.1
        i=$((i + 1))
    done
}

# shellcheck source=SCRIPTDIR/verification-eligibility.sh
. "$HERE/verification-eligibility.sh" || die "cannot load verification-eligibility.sh"

# The map's validation and selection, and the bounded execution of one
# command, shared with any other runner of the map (verification-lib.sh's
# header). It sits beside this script. A plugin root that links this script
# alone, as a test's stand-in root does, has no library of its own, so there
# it is read from beside the file the link names.
LIB_DIR=$HERE
if [ ! -r "$LIB_DIR/verification-lib.sh" ] && [ -L "$SELF" ]; then
    LIB_TARGET=$(readlink "$SELF")
    case "$LIB_TARGET" in
        /*) ;;
        *) LIB_TARGET="$HERE/$LIB_TARGET" ;;
    esac
    LIB_DIR=$(cd "$(dirname "$LIB_TARGET")" && pwd)
fi
# shellcheck source=SCRIPTDIR/verification-lib.sh
. "$LIB_DIR/verification-lib.sh" || die "cannot load verification-lib.sh"
# The argv-to-job lookup placement reads inferred twins through (see the
# header's --plan). A root without it finds no inferred twin, so every command
# without a declared one stays local.
CIAJ_OK=0
if [ -r "$LIB_DIR/ci-argv-jobs.sh" ]; then
    # shellcheck source=SCRIPTDIR/ci-argv-jobs.sh
    . "$LIB_DIR/ci-argv-jobs.sh" && CIAJ_OK=1
fi

# --- build-output removals (see the header) ---------------------------------------

# bo_lib: load build-output-lib.sh, once, and return 0; return 1, saying so on
# stderr, when it can't be loaded. Loaded only by the two modes that read
# records, so --start, --locate and --archive run as before without it. A
# runner without the library can't read a record, and goes on as if there were
# none, as work-on's gate does for a plugin root with no runner.
BO_LIB=""
bo_lib() {
    [ "$BO_LIB" = loaded ] && return 0
    # shellcheck source=SCRIPTDIR/build-output-lib.sh
    if [ -r "$HERE/build-output-lib.sh" ] && . "$HERE/build-output-lib.sh"; then
        BO_LIB=loaded
        return 0
    fi
    echo "run-verification: cannot load $HERE/build-output-lib.sh, so no build-output removal record is read" >&2
    return 1
}

# The unparsable records already named on stderr, each between bars, so a
# wait that polls names each one once.
RV_NAMED="|"

# live_removals <dir>: set RV_LIVE to the removal records in <dir> that
# bo_record_live reads live, comma-separated, empty when none is. A record
# that doesn't parse (a symlink included) counts as ended and is named once on
# stderr. Sets a variable rather than printing, so RV_NAMED survives the call.
# Reads only.
RV_LIVE=""
live_removals() {
    local d=$1 rec
    RV_LIVE=""
    [ -d "$d" ] || return 0
    for rec in "$d"/removal-*.json; do
        [ -e "$rec" ] || [ -L "$rec" ] || continue
        if bo_record_live "$rec"; then
            RV_LIVE="${RV_LIVE:+$RV_LIVE, }$rec"
        elif ! bo_record_parses "$rec"; then
            case "$RV_NAMED" in
                *"|$rec|"*) ;;
                *)
                    echo "run-verification: the build-output removal record $rec does not parse; it counts as ended" >&2
                    RV_NAMED="$RV_NAMED$rec|"
                    ;;
            esac
        fi
    done
    return 0
}

# await_removals_once: --await-removals (see the header). Never returns.
await_removals_once() {
    local root dir
    bo_lib || exit 0
    root=$(git rev-parse --show-toplevel) || exit 0
    dir=$(bo_dir "$root") || exit 0
    live_removals "$dir"
    [ -n "$RV_LIVE" ] || exit 0
    echo "run-verification: a build-output removal is still running in this work tree ($RV_LIVE);" \
        "nothing may build here until it ends, so tick again in a minute" >&2
    exit 1
}

# --- shared: where this head's result lives ---------------------------------------

# resolve: sets ROOT, HEAD_SHA, MB, SESSION_DIR, HEAD_DIR, RESULT.
resolve() {
    for tool in git jq; do
        command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH"
    done
    ROOT=$(git rev-parse --show-toplevel) || die "not inside a git working tree"
    HEAD_SHA=$(git -C "$ROOT" rev-parse --verify -q "HEAD^{commit}") || die "HEAD does not name a commit"
    # The head names a directory that --archive moves files under and prune
    # removes, so it is checked before it forms any path (SESSION is checked
    # where the arguments are read).
    case "$HEAD_SHA" in
        ''|.|..|*[!A-Za-z0-9._-]*) die "HEAD [$HEAD_SHA] is not a head name" ;;
    esac
    local base=$BASE_REF
    if [ -z "$base" ]; then
        base=$(git -C "$ROOT" symbolic-ref -q --short refs/remotes/origin/HEAD)
        if [ -z "$base" ]; then
            if git -C "$ROOT" rev-parse --verify -q "origin/main^{commit}" >/dev/null; then
                base=origin/main
            else
                base=main
            fi
        fi
    fi
    git -C "$ROOT" rev-parse --verify -q "${base}^{commit}" >/dev/null \
        || die "the default branch [$base] does not resolve to a commit"
    BASE_RESOLVED=$base
    MB=$(git -C "$ROOT" merge-base HEAD "$base") || die "HEAD shares no history with [$base]"
    local state=${XDG_STATE_HOME:-}
    if [ -z "$state" ]; then
        [ -n "${HOME:-}" ] || die "neither XDG_STATE_HOME nor HOME is set"
        state="$HOME/.local/state"
    fi
    SESSION_DIR="$state/shirabe/verification/$SESSION"
    HEAD_DIR="$SESSION_DIR/$HEAD_SHA"
    RESULT="$HEAD_DIR/result.json"
    PLAN_LOG_DIR="$state/shirabe/verification-plans"
}

# plan_log_repository: <owner>/<name> of the checkout's origin on github.com,
# or nothing.
plan_log_repository() {
    local url
    # The URL as configured, before any insteadOf rewrite git would apply.
    url=$(git -C "$ROOT" config --get remote.origin.url) || return 0
    url=${url%.git}
    case "$url" in
        https://github.com/*/*) url=${url#https://github.com/} ;;
        git@github.com:*/*) url=${url#git@github.com:} ;;
        ssh://git@github.com/*/*) url=${url#ssh://git@github.com/} ;;
        *) return 0 ;;
    esac
    case "$url" in
        */*/*|*[!A-Za-z0-9._/-]*) return 0 ;;
    esac
    printf '%s' "$url"
}

# plan_log_append <kind> <json>: append one line to today's plan log (see the
# header). The log is a record for later reading, never an input of this run:
# any failure is said on stderr and returns 0.
plan_log_append() {
    local day file line
    [ -n "${PLAN_LOG_DIR:-}" ] || return 0
    day=$(date -u +%Y-%m-%d)
    file="$PLAN_LOG_DIR/$day.jsonl"
    if ! line=$(jq -cn --arg kind "$1" --arg at "$(now_iso)" --arg repo "$(plan_log_repository)" \
        --arg session "$SESSION" --argjson body "$2" \
        '{kind: $kind, logged_at: $at, repository: (if $repo == "" then null else $repo end), session: $session}
         + (if $kind == "plan" then {record: $body}
            else ($body | {head, merge_base, status, finished_at,
                           commands: [(.commands // [])[] | {id, check, exit_status, timed_out, outcome, local_ci}]})
            end)' 2>/dev/null); then
        echo "run-verification: the plan log line could not be built; nothing was logged" >&2
        return 0
    fi
    if [ -L "$PLAN_LOG_DIR" ] || [ -L "$file" ]; then
        echo "run-verification: $PLAN_LOG_DIR or its file is a symbolic link; nothing was logged" >&2
        return 0
    fi
    if ! (umask 077 && mkdir -p "$PLAN_LOG_DIR" && printf '%s\n' "$line" >> "$file") 2>/dev/null; then
        echo "run-verification: could not append to the plan log $file" >&2
    fi
    return 0
}

# write_result <file> <json>: atomically, through a temporary file beside it.
# A head's result also goes to the plan log, before the file is moved into
# place.
write_result() {
    local tmp
    tmp=$(mktemp "$(dirname "$1")/.result.XXXXXX") || return 1
    printf '%s\n' "$2" > "$tmp" || { rm -f "$tmp"; return 1; }
    # The log line goes first: a reader that waits for result.json and then
    # reads the plan log must find the result line already there. A failed
    # append only says so on stderr and never changes the outcome.
    [ "$1" != "${RESULT:-}" ] || plan_log_append result "$2"
    mv -f "$tmp" "$1" || return 1
    return 0
}

# now_iso: the current UTC time, as a result's finished_at.
now_iso() {
    date -u +%Y-%m-%dT%H:%M:%SZ
}

# start_settled: end --start with exit 0 when the head needs no new launch: a
# result for it stands, or a live supervisor holds its lock. The launch count
# (--launch) bounds attempts that launched nothing; these launched nothing
# because nothing was needed, so the count starts over here as well as on a
# release. Without this, a head whose result is reused on each visit, or one
# re-entered while its suite runs, builds up the count until --launch stops
# a healthy run's next --start, a pending rerun request with it. An exit that
# launched nothing and settled nothing, such as a lock that can't be created,
# keeps the count.
start_settled() {
    rm -f "$HEAD_DIR/launches"
    exit 0
}

# settle <status> <detail> [<commands json>]: write a result that needs no run.
settle() {
    write_result "$RESULT" "$(jq -cn --arg schema "$RESULT_SCHEMA" --arg head "$HEAD_SHA" --arg mb "$MB" \
        --arg status "$1" --arg detail "$2" --argjson commands "${3:-[]}" --arg fin "$(now_iso)" \
        '{schema: $schema, head: $head, merge_base: $mb, status: $status, detail: $detail, finished_at: $fin,
          commands: $commands}')" \
        || die "could not write $RESULT"
    start_settled
}

# prune: keep the KEEP_HEADS most recently modified head directories.
prune() {
    local n=0 d
    # ls -t sorts by modification time, newest first; head names are hex.
    for d in $(ls -t "$SESSION_DIR" 2>/dev/null); do
        case "$d" in *[!0-9a-f]*) continue ;; esac
        [ -d "$SESSION_DIR/$d" ] || continue
        n=$((n + 1))
        [ "$n" -le "$KEEP_HEADS" ] && continue
        [ "$SESSION_DIR/$d" = "$HEAD_DIR" ] && continue
        rm -rf "${SESSION_DIR:?}/$d"
    done
}

# lock_live <lock>: true when the lock names a running supervisor of ours.
lock_live() {
    local pid
    pid=$(readlink "$1" 2>/dev/null) || return 1
    case "$pid" in ''|*[!0-9]*) return 1 ;; esac
    kill -0 "$pid" 2>/dev/null || return 1
    # A recycled pid belongs to some other program; only ours counts.
    case "$(ps -p "$pid" -o command= 2>/dev/null)" in
        *run-verification.sh*) return 0 ;;
    esac
    return 1
}

# lock_other <lock>: true when the lock names a running supervisor of ours
# that is not this process. lock_live is true for this process too, so a step
# that asks "is someone else running?" asks this instead, and a lock this
# process holds never reads as a suite to wait for.
lock_other() {
    [ "$(readlink "$1" 2>/dev/null)" = "$$" ] && return 1
    lock_live "$1"
}

LOCK_TOOK=0
LOCK_HOLDER=""

# lock_take <lock> [<pid>]: hold the lock for <pid>, this process when it is
# not given (--start takes it for the supervisor it just launched). Returns 0
# holding it, with LOCK_TOOK=1 when this call created it and LOCK_TOOK=0 when
# it already named <pid>: --start's consume_request takes the lock and then
# calls archive_attempt, which takes it again, and the inner call must not
# release the outer hold. Returns 1 when it can't: LOCK_HOLDER is the pid of
# the live process that holds it, or empty when the lock couldn't be created at
# all. A lock whose process is gone is removed and taken.
lock_take() {
    local pid=${2:-$$}
    LOCK_TOOK=0
    LOCK_HOLDER=""
    [ "$(readlink "$1" 2>/dev/null)" = "$pid" ] && return 0
    if ln -s "$pid" "$1" 2>/dev/null; then
        LOCK_TOOK=1
        return 0
    fi
    if lock_live "$1"; then
        LOCK_HOLDER=$(readlink "$1" 2>/dev/null)
        return 1
    fi
    rm -f "$1"
    if ln -s "$pid" "$1" 2>/dev/null; then
        LOCK_TOOK=1
        return 0
    fi
    # Another start took it between the two attempts.
    lock_live "$1" && LOCK_HOLDER=$(readlink "$1" 2>/dev/null)
    return 1
}

# lock_release <lock> <took>: remove the lock when <took> is 1 (this caller's
# own lock_take created it) and it still names this process.
lock_release() {
    [ "${2:-0}" = 1 ] || return 0
    [ "$(readlink "$1" 2>/dev/null)" = "$$" ] && rm -f "$1"
    return 0
}

# --- attempts and the ledger ---------------------------------------------------------

LEDGER_KEY=verification_attempts
REQUEST_KEY=verification_rerun_request

# next_attempt: print the next free attempt number at HEAD_DIR, 1 when
# attempts/ holds no numeric folder.
next_attempt() {
    local max=0 d name
    for d in "$HEAD_DIR"/attempts/*; do
        [ -d "$d" ] || continue
        name=${d##*/}
        case "$name" in ''|*[!0-9]*) continue ;; esac
        [ "${#name}" -le 9 ] || continue
        # 10# so a leading zero never reads as octal.
        [ $((10#$name)) -gt "$max" ] && max=$((10#$name))
    done
    echo $((max + 1))
}

# ctx_read <key>: read a koto context key for SESSION. Sets CTX_PRESENT (1 or
# 0) and CTX_VALUE (empty for an absent key) and returns 0, or returns 1 when
# the read failed. An absent key is `koto context exists` exiting 1 with
# nothing on stdout; any other failure is a failed read, never an empty value.
ctx_read() {
    local out rc
    CTX_VALUE=""
    CTX_PRESENT=0
    out=$(koto context exists "$SESSION" "$1")
    rc=$?
    if [ "$rc" -eq 1 ] && [ -z "$out" ]; then
        return 0
    fi
    [ "$rc" -eq 0 ] || return 1
    CTX_VALUE=$(koto context get "$SESSION" "$1") || { CTX_VALUE=""; return 1; }
    CTX_PRESENT=1
    return 0
}

# ctx_malformed: true when the last ctx_read found the key but its value is not
# one JSON object. The plan's record is always an object, so anything else is
# a broken record, said on stderr by the caller and never read as no record.
ctx_malformed() {
    [ "$CTX_PRESENT" -eq 1 ] || return 1
    ! printf '%s' "$CTX_VALUE" | jq -R -s -e '(try fromjson catch null) | type == "object"' >/dev/null
}

# count_lines <text>: the number of non-empty lines.
count_lines() {
    printf '%s\n' "$1" | grep -c .
}

# ledger_fetch <out-file>: write the ledger's non-empty lines to <out-file>, an
# empty file for a missing key. Returns 1 on a failed read, which is never an
# empty ledger. verification-eligibility.sh reads only files, so the koto read
# stays here, with ctx_read's missing-key rule.
ledger_fetch() {
    : > "$1" || return 1
    ctx_read "$LEDGER_KEY" || return 1
    [ "$CTX_PRESENT" -eq 1 ] || return 0
    printf '%s\n' "$CTX_VALUE" | grep . > "$1"
    # grep exits 1 for a value with no non-empty line, which is an empty ledger.
    [ $? -le 1 ] || return 1
    return 0
}

# archived_at_pair: how many attempts/<n>/result.json files under HEAD_DIR are
# for this head and merge-base. A file jq can't read is not at the pair, and
# jq's error is left on stderr so the damaged file is seen.
archived_at_pair() {
    local count=0 f d name
    for f in "$HEAD_DIR"/attempts/*/result.json; do
        [ -f "$f" ] || continue
        d=${f%/result.json}
        name=${d##*/}
        case "$name" in ''|*[!0-9]*) continue ;; esac
        jq -e --arg head "$HEAD_SHA" --arg mb "$MB" '.head == $head and .merge_base == $mb' "$f" >/dev/null \
            && count=$((count + 1))
    done
    echo "$count"
}

RUN_ATTEMPT=""

# run_attempt <run.json>: set RUN_ATTEMPT to the attempt the file records and
# return 0; RUN_ATTEMPT is empty for a missing file or one with no `attempt`
# key, a run.json from before attempt folders, whose caller falls back to
# next_attempt. Returns 1 when `attempt` is present but isn't a whole number
# from 1 to 999999999, or the file doesn't parse, RUN_ATTEMPT then holding the
# value as JSON, cleaned, for the message. The number forms a path that mv
# writes to, so nothing else gets through.
run_attempt() {
    local v
    RUN_ATTEMPT=""
    [ -e "$1" ] || return 0
    v=$(jq -r "$VE_CLEAN_JQ"'
        if type != "object" then "bad " + (tojson | clean)
        elif (has("attempt") | not) then "none"
        elif (.attempt | type) == "number" and .attempt == (.attempt | floor)
             and .attempt >= 1 and .attempt <= 999999999
        then "ok \(.attempt | floor)"
        else "bad " + (.attempt | tojson | clean) end' "$1") || v="bad unreadable"
    case "$v" in
        none) return 0 ;;
        "ok "*)
            RUN_ATTEMPT=${v#ok }
            case "$RUN_ATTEMPT" in
                ''|*[!0-9]*) return 1 ;;
            esac
            return 0
            ;;
    esac
    RUN_ATTEMPT=${v#bad }
    return 1
}

ARCH_TMP=""
ARCH_LOCKED=0

# archive_done <status>: remove the temporary folder, release the lock if
# archive_attempt's own lock_take created it (not when it ran inside
# consume_request's hold), and return <status>.
archive_done() {
    [ -n "$ARCH_TMP" ] && rm -rf "$ARCH_TMP"
    ARCH_TMP=""
    lock_release "$HEAD_DIR/lock" "$ARCH_LOCKED"
    ARCH_LOCKED=0
    return "$1"
}

# archive_refuse <reason>: say why on stderr and return 1, having moved
# nothing.
archive_refuse() {
    echo "run-verification: archive refused: $*" >&2
    archive_done 1
}

# archive_attempt <reason>: archive the result at HEAD_DIR (see --archive in
# the header). Needs resolve() to have run. Returns 0 once the ledger line is
# confirmed and the files are moved (or, in recovery, the move is finished), 1
# on a refusal, and 3 when the ledger read failed, so consume_request can keep
# the request. Everything after the reason and the koto check runs under the
# head's lock. A lock this call took is released before it returns, so a
# --start that follows can take it; inside consume_request's hold it takes
# nothing and releases nothing.
archive_attempt() {
    local reason elig n adir at disk mode prior last k status gexit line back back_count back_last lcount
    reason=$(verification_clean "$1") || reason=""
    [ -n "$reason" ] || { archive_refuse "the reason is empty after cleaning"; return 1; }
    command -v koto >/dev/null || { archive_refuse "koto is not on PATH"; return 1; }
    [ -d "$HEAD_DIR" ] || { archive_refuse "there is no result for $HEAD_SHA"; return 1; }

    # The lock first, so no supervisor starts at this head while the checks
    # below run and the result moves. Its refusal comes before any file check.
    if ! lock_take "$HEAD_DIR/lock"; then
        if [ -n "$LOCK_HOLDER" ]; then
            archive_refuse "a verification run for $HEAD_SHA is still running"
        else
            archive_refuse "could not take the lock at $HEAD_SHA"
        fi
        return 1
    fi
    ARCH_LOCKED=$LOCK_TOOK

    [ -L "$RESULT" ] && { archive_refuse "$RESULT is a symlink"; return 1; }
    [ -L "$HEAD_DIR/run.json" ] && { archive_refuse "$HEAD_DIR/run.json is a symlink"; return 1; }
    [ -L "$HEAD_DIR/attempts" ] && { archive_refuse "$HEAD_DIR/attempts is a symlink"; return 1; }
    [ -f "$RESULT" ] || { archive_refuse "there is no result for $HEAD_SHA"; return 1; }
    jq -e --arg head "$HEAD_SHA" --arg mb "$MB" '.head == $head and .merge_base == $mb' "$RESULT" >/dev/null \
        || { archive_refuse "the result at $HEAD_SHA is not for merge-base $MB"; return 1; }

    if ! run_attempt "$HEAD_DIR/run.json"; then
        archive_refuse "run.json records attempt [$RUN_ATTEMPT], which is not a whole number from 1 to 999999999"
        return 1
    fi
    n=$RUN_ATTEMPT
    [ -n "$n" ] || n=$(next_attempt)
    adir="$HEAD_DIR/attempts/$n"
    [ -L "$adir" ] && { archive_refuse "$adir is a symlink"; return 1; }

    # The trap covers a signal between here and archive_done, which removes it
    # on every return.
    trap 'if [ -n "$ARCH_TMP" ]; then rm -rf "$ARCH_TMP"; fi' EXIT
    ARCH_TMP=$(mktemp -d "${TMPDIR:-/tmp}/run-verification.XXXXXX") \
        || { ARCH_TMP=""; archive_refuse "could not create a temporary folder"; return 1; }

    if ! ledger_fetch "$ARCH_TMP/ledger.old"; then
        archive_refuse "could not read $LEDGER_KEY for session $SESSION"
        return 3
    fi
    # A line that will not parse refuses the archive before any write.
    at=$(verification_attempts_at "$ARCH_TMP/ledger.old" "$HEAD_SHA" "$MB") \
        || { archive_refuse "could not count the attempts in $LEDGER_KEY for session $SESSION"; return 1; }
    disk=$(archived_at_pair)

    # The ledger and the disk must agree on how many attempts are archived at
    # this pair, so a removed key or a pruned folder can't reset the count. A
    # ledger one line ahead of the disk is an archive stopped between its
    # write and its move, and only when its last line is at this pair, names
    # this attempt's folder, and that folder holds no result yet.
    if [ "$disk" -eq "$at" ]; then
        mode=normal
        prior=$at
        cp "$ARCH_TMP/ledger.old" "$ARCH_TMP/ledger.elig" \
            || { archive_refuse "could not copy the ledger to a temporary file"; return 1; }
        [ -e "$adir/result.json" ] && { archive_refuse "$adir already holds a result.json"; return 1; }
    else
        mode=""
        if [ "$disk" -eq $((at - 1)) ] && [ ! -e "$adir/result.json" ]; then
            last=$(tail -n 1 "$ARCH_TMP/ledger.old")
            if printf '%s\n' "$last" | jq -e --arg head "$HEAD_SHA" --arg mb "$MB" --argjson n "$n" \
                    '.head == $head and .merge_base == $mb and (.folder | type) == "number" and .folder == $n' \
                    >/dev/null; then
                mode=recover
            fi
        fi
        if [ "$mode" != recover ]; then
            archive_refuse "$LEDGER_KEY records $at attempt(s) at head $HEAD_SHA and merge-base $MB," \
                "but $disk archived result(s) at that pair are on disk under attempts/; they disagree," \
                "so nothing is archived. The ways out are a real fix (a new head) or implementation_status: blocked"
            return 1
        fi
        # The eligibility check sees the ledger as it was before the stopped
        # archive wrote, so the line being finished doesn't count against it.
        prior=$((at - 1))
        lcount=$(grep -c . "$ARCH_TMP/ledger.old")
        # awk rather than head: the count is 0 for a one-line ledger, and
        # BSD head refuses `-n 0`.
        awk -v n="$((lcount - 1))" 'NR <= n' "$ARCH_TMP/ledger.old" > "$ARCH_TMP/ledger.elig" \
            || { archive_refuse "could not copy the ledger to a temporary file"; return 1; }
    fi

    elig=$(verification_eligibility "$RESULT" "$ARCH_TMP/ledger.elig")
    case "$elig" in
        eligible) ;;
        over-cap)
            archive_refuse "the cap is spent: $prior attempts are already archived at head $HEAD_SHA and" \
                "merge-base $MB, and the cap is $VE_CAP re-runs per head and merge-base." \
                "The ways out are a real fix (a new head) or implementation_status: blocked"
            return 1
            ;;
        *) archive_refuse "the result at $HEAD_SHA is $elig"; return 1 ;;
    esac

    if [ "$mode" = normal ]; then
        k=$((at + 1))
        status=$(jq -r .status "$RESULT")
        # The gate exit the result came through: 1 beside any failed command, 5
        # for a timed-out check with nothing failed, held at the timed-out hold.
        gexit=$(verification_gate_exit "$RESULT") \
            || { archive_refuse "could not build the ledger line"; return 1; }
        # Command ids get the reason's cleaning. A log path is kept only in the
        # shape this script writes, attempts/<n>/<index>-<safe id>.log, relative
        # to the head directory; anything else is stored as null.
        line=$(jq -nc --argjson attempt "$k" --argjson folder "$n" --argjson exit "$gexit" \
            --arg head "$HEAD_SHA" --arg mb "$MB" --arg status "$status" --arg reason "$reason" \
            --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --arg hd "$HEAD_DIR/" --slurpfile result "$RESULT" "$VE_CLEAN_JQ"'
            def rel: if (type == "string") and startswith($hd) then .[($hd | length):] else null end
                     | if (type == "string") and test("^attempts/[0-9]+/[0-9]+-[A-Za-z0-9._-]+\\.log$") then . else null end;
            {attempt: $attempt, folder: $folder, head: $head, merge_base: $mb, exit: $exit, status: $status,
             reason: $reason, archived_at: $at,
             commands: [$result[0].commands[] | {id: (.id | if type == "string" then clean else null end),
                                                 exit_status, timed_out, duration_secs, log: (.log | rel)}]}') \
            || { archive_refuse "could not build the ledger line"; return 1; }
        lcount=$(grep -c . "$ARCH_TMP/ledger.old")
        { cat "$ARCH_TMP/ledger.old" && printf '%s\n' "$line"; } > "$ARCH_TMP/ledger" \
            || { archive_refuse "could not write the ledger to a temporary file"; return 1; }
        [ -s "$ARCH_TMP/ledger" ] || { archive_refuse "could not write the ledger to a temporary file"; return 1; }
        koto context add "$SESSION" "$LEDGER_KEY" --from-file "$ARCH_TMP/ledger" >/dev/null \
            || { archive_refuse "could not write $LEDGER_KEY for session $SESSION"; return 1; }
        back=$(koto context get "$SESSION" "$LEDGER_KEY") \
            || { archive_refuse "could not read back $LEDGER_KEY for session $SESSION"; return 1; }
        back_count=$(count_lines "$back")
        back_last=$(printf '%s\n' "$back" | grep . | tail -n 1)
        if [ "$back_count" -ne $((lcount + 1)) ] || [ "$back_last" != "$line" ]; then
            archive_refuse "$LEDGER_KEY for session $SESSION did not take this attempt's line"
            return 1
        fi
    else
        k=$at
    fi

    # The ledger has the attempt; now, and only now, the files move.
    if [ ! -d "$adir" ]; then
        (umask 077 && mkdir -p "$adir") \
            || { archive_refuse "the ledger has attempt $k, but $adir could not be created"; return 1; }
    fi
    mv -f "$RESULT" "$adir/result.json" \
        || { archive_refuse "the ledger has attempt $k, but $RESULT could not be moved"; return 1; }
    if [ -f "$HEAD_DIR/run.json" ]; then
        mv -f "$HEAD_DIR/run.json" "$adir/run.json" \
            || { archive_refuse "attempt $k is archived, but $HEAD_DIR/run.json could not be moved"; return 1; }
    fi
    if [ "$mode" = normal ]; then
        echo "run-verification: archived attempt $k at $HEAD_SHA into attempts/$n"
    else
        echo "run-verification: finished archiving attempt $k at $HEAD_SHA into attempts/$n; its ledger line was already written"
    fi
    archive_done 0
}

CONSUME_LOCKED=0

# consume_done: release the lock if consume_request's own lock_take created
# it. Every return from consume_request past lock_take goes through here, so no
# branch leaves a lock naming this process for step 1 or step 5 to trip on.
consume_done() {
    lock_release "$HEAD_DIR/lock" "$CONSUME_LOCKED"
    CONSUME_LOCKED=0
    return 0
}

# consume_request: --start's step 1 (see the header). Never fails the start.
consume_request() {
    local rc
    command -v koto >/dev/null 2>&1 || return 0
    if ! lock_take "$HEAD_DIR/lock"; then
        if [ -z "$LOCK_HOLDER" ]; then
            echo "run-verification: could not take the lock at $HEAD_SHA; $REQUEST_KEY is kept and nothing is re-run" >&2
            return 0
        fi
        # A suite is running at this head. The result a request was judged on
        # is no longer the current one, and leaving the key would let a later
        # start archive a fresh failure nobody judged. This is the one removal
        # made without the lock, and it never archives.
        if ! ctx_read "$REQUEST_KEY"; then
            echo "run-verification: could not read $REQUEST_KEY for session $SESSION; the request is kept and nothing is re-run" >&2
            return 0
        fi
        [ "$CTX_PRESENT" -eq 1 ] || return 0
        echo "run-verification: rerun request dropped: a verification suite was running at this head (pid $LOCK_HOLDER)," \
            "so the request named a result that is no longer current; nothing was archived" >&2
        koto context remove "$SESSION" "$REQUEST_KEY" >/dev/null \
            || echo "run-verification: could not remove $REQUEST_KEY for session $SESSION" >&2
        return 0
    fi
    CONSUME_LOCKED=$LOCK_TOOK

    if ! ctx_read "$REQUEST_KEY"; then
        echo "run-verification: could not read $REQUEST_KEY for session $SESSION; the request is kept and nothing is re-run" >&2
        consume_done
        return 0
    fi
    if [ "$CTX_PRESENT" -ne 1 ]; then
        consume_done
        return 0
    fi
    archive_attempt "$CTX_VALUE" >&2
    rc=$?
    case "$rc" in
        0) ;;
        3)
            echo "run-verification: could not read $LEDGER_KEY for session $SESSION; $REQUEST_KEY is kept and nothing is re-run" >&2
            consume_done
            return 0
            ;;
        *) echo "run-verification: rerun request dropped: the archive was refused" >&2 ;;
    esac
    koto context remove "$SESSION" "$REQUEST_KEY" >/dev/null \
        || echo "run-verification: could not remove $REQUEST_KEY for session $SESSION" >&2
    consume_done
}

# --- --supervise ---------------------------------------------------------------------

# suites_of <file>: the suite summary a command left at <file>, compact, when
# it is one object of the four string arrays; null otherwise (no file, a file
# that doesn't parse, or one of another shape).
suites_of() {
    local s
    [ -f "$1" ] || { echo null; return 0; }
    s=$(jq -cs 'if length == 1 and (.[0] | type) == "object"
                   and ([.[0] as $o | ("passed", "failed", "running", "not_started") as $k
                         | ($o[$k] | type) == "array" and all($o[$k][]; type == "string")] | all)
                then .[0] | {passed, failed, running, not_started} else null end' "$1" 2>/dev/null)
    printf '%s\n' "${s:-null}"
}

# outcome_of <exit status> <timed_out> <runaway> <suites json> <timeout_form> <log>:
# the record's outcome (see the header). A stop at the limit with a
# finished-failed suite is failed: the change broke a check before the clock
# ran out. A nonzero exit counts as timed-out-inside only when the row
# declares a form and the log has at least one failure line, all of which
# match it; an empty set of failures never reads as a timeout.
outcome_of() {
    if [ "$3" = true ]; then
        echo failed
    elif [ "$2" = true ]; then
        if printf '%s' "$4" | jq -e '. != null and (.failed | length) > 0' >/dev/null; then
            echo failed
        else
            echo timed-out-limit
        fi
    elif [ "$1" -eq 0 ]; then
        echo passed
    elif [ -n "$5" ] && [ -f "$6" ] && jq -Rne --arg re "$FAILURE_LINE_RE" --arg form "$5" \
            '[inputs | select(test($re))] as $l | ($l | length) > 0 and all($l[]; test($form))' "$6" >/dev/null 2>&1; then
        echo timed-out-inside
    else
        echo failed
    fi
}

# unit_record <index> <outcome> <exit status> <local_ci json>: one coverage
# unit's record, from the runner's run (see the header), written to
# <dir>/.unit-<index>.json for the loop to take in order. Reads RUN, the
# runner's VL_ variables and LCI_LOG.
unit_record() {
    jq -cn --argjson i "$1" --slurpfile run "$RUN" --arg outcome "$2" --argjson status "$3" \
        --argjson dur "$VL_DURATION_SECS" --argjson to "$VL_TIMED_OUT" --argjson ra "$VL_RUNAWAY" \
        --argjson pgid "${VL_PID:-null}" --arg log "$LCI_LOG" --argjson lci "$4" \
        '$run[0].invocations[$i] as $inv
         | {id: $inv.id, check: $inv.check, argv: $inv.argv, exit_status: $status, duration_secs: $dur,
            timed_out: $to, runaway: $ra, not_started: false, pgid: $pgid, log: $log,
            outcome: $outcome, suites: null, local_ci: $lci}' > "$SUP_DIR/.unit-$1.json"
}

# run_units <logdir>: run every coverage unit of run.json (an invocation with
# `unit: true` and no `carried`) through the local runner, in one call, and
# leave each unit's record, or its fallback reason in .unit-<index>.fallback,
# for the loop (see the header). Uses the supervisor's sup_start and budget.
run_units() {
    local logdir=$1 idx i id runner rc rec lcirec unit outcome reason left maxp mp args ustatus
    rm -f "$SUP_DIR"/.unit-*
    idx=$(jq -r '.invocations | to_entries[] | select(.value.unit == true and .value.carried == null) | .key' "$RUN")
    [ -n "$idx" ] || return 0
    runner=${SHIRABE_LOCAL_CI_RUNNER:-$LIB_DIR/../../../scripts/local-ci.sh}
    LCI_LOG="$logdir/local-ci.log"
    (umask 077 && : > "$LCI_LOG") 2>/dev/null
    chmod 600 "$LCI_LOG" 2>/dev/null
    args=(--commit "$HEAD_SHA" --unpushed)
    maxp=256
    while IFS= read -r i; do
        id=$(jq -r --argjson i "$i" '.invocations[$i].id' "$RUN")
        args+=(--unit "$id")
        mp=$(jq -r --argjson i "$i" '.invocations[$i].max_procs // 256' "$RUN")
        case "$mp" in ''|*[!0-9]*) ;; *) [ "$mp" -gt "$maxp" ] && maxp=$mp ;; esac
    done <<EOF
$idx
EOF
    reason=""
    left=$((sup_start + budget - $(date +%s)))
    if [ "$left" -le 0 ]; then
        return 0
    elif [ ! -f "$runner" ] || [ ! -x "$runner" ]; then
        reason="the local runner $runner is not an executable file"
    else
        verification_exec "$left" "$maxp" "$LCI_LOG" "$runner" "${args[@]}"
        rc=$VL_STATUS
        rec=$(sed -n 's/^local-ci: record //p' "$LCI_LOG" | tail -n 1)
        lcirec=null
        if [ -n "$rec" ] && [ -f "$rec" ] \
            && jq -e '.schema == "shirabe-local-ci-record/v1" and (.units | type) == "array"' "$rec" >/dev/null; then
            (umask 077 && cp "$rec" "$SUP_DIR/local-ci.json") \
                && lcirec=$(jq -cn --arg p "$SUP_DIR/local-ci.json" '$p')
        else
            rec=""
        fi
        if [ "$VL_TIMED_OUT" = true ] || [ "$VL_RUNAWAY" = true ]; then
            outcome=failed
            [ "$VL_TIMED_OUT" = true ] && [ "$VL_RUNAWAY" != true ] && outcome=timed-out-limit
            while IFS= read -r i; do
                unit_record "$i" "$outcome" "$rc" "$(jq -cn --argjson e "$rc" --argjson r "$lcirec" \
                    '{exit: $e, outcome: null, reason: "the local runner was stopped", record: $r}')"
            done <<EOF
$idx
EOF
            return 0
        fi
        case "$rc" in
            12|16|17)
                case "$rc" in
                    12) reason="the commit conflicts with the default branch" ;;
                    16) reason="the commit changes a selected unit's definition" ;;
                    17) reason="the drift check found the hosted workflows and the map disagree" ;;
                esac
                while IFS= read -r i; do
                    unit_record "$i" failed "$rc" "$(jq -cn --argjson e "$rc" --arg why "$reason" --argjson r "$lcirec" \
                        '{exit: $e, outcome: null, reason: "the local runner exited \($e): \($why)", record: $r}')"
                done <<EOF
$idx
EOF
                return 0
                ;;
            0|1|13)
                if [ -z "$rec" ]; then
                    reason="the local runner exited $rc and left no readable record"
                fi
                ;;
            *) reason="the local runner exited $rc" ;;
        esac
    fi
    while IFS= read -r i; do
        if [ -n "$reason" ]; then
            printf '%s\n' "$reason" > "$SUP_DIR/.unit-$i.fallback"
            continue
        fi
        id=$(jq -r --argjson i "$i" '.invocations[$i].id' "$RUN")
        # A per-platform unit has a line per leg: one failed leg fails it, a
        # passed one with the rest not covered passes it, and a unit with no
        # leg passed was not run by the runner on this host.
        unit=$(jq -c --arg id "$id" '[.units[] | objects | select(.id == $id)] as $u
            | if ($u | length) == 0 then null
              elif any($u[]; .outcome == "failed") then {o: "failed", r: ([$u[] | select(.outcome == "failed") | .reason // empty] | join("; "))}
              elif any($u[]; .outcome == "passed") and all($u[]; .outcome == "passed" or .outcome == "not-covered")
              then {o: "passed", r: null}
              else {o: "not-run-here", r: ([$u[] | select(.outcome != "passed") | "\(.outcome): \(.reason // "no reason given")"] | join("; "))}
              end' "$rec" 2>/dev/null)
        case "$unit" in
            ''|null)
                printf 'the local runner'"'"'s record has no line for unit %s\n' "$id" > "$SUP_DIR/.unit-$i.fallback"
                continue
                ;;
        esac
        outcome=$(printf '%s' "$unit" | jq -r .o)
        # A sign-off-only unit the runner could not run on this host is
        # skipped: it exists only to be signed off, and this host can't sign
        # it off, so running it here would spend local time for nothing.
        if [ "$outcome" = not-run-here ] \
            && [ "$(jq -r --argjson i "$i" '.invocations[$i].signoff_only == true' "$RUN")" = true ]; then
            echo "run-verification: $id skipped: sign-off only, and this host can't sign it off ($(printf '%s' "$unit" | jq -r .r))" >&2
            unit_record "$i" skipped-no-signoff null "$(printf '%s' "$unit" | jq -c --argjson e "$rc" --argjson r "$lcirec" \
                '{exit: $e, outcome: .o, reason: .r, record: $r}')"
            continue
        fi
        # A unit the runner could not run on this host runs here as it did
        # before units went through the runner, so the agent keeps that check;
        # the runner's reason goes in local_ci.fallback.
        if [ "$outcome" = not-run-here ]; then
            printf 'the local runner did not run it on this host: %s\n' "$(printf '%s' "$unit" | jq -r .r)" \
                > "$SUP_DIR/.unit-$i.fallback"
            continue
        fi
        ustatus=0
        [ "$outcome" = failed ] && ustatus=$rc
        unit_record "$i" "$outcome" "$ustatus" "$(printf '%s' "$unit" | jq -c --argjson e "$rc" --argjson r "$lcirec" \
            '{exit: $e, outcome: .o, reason: .r, record: $r}')"
    done <<EOF
$idx
EOF
    return 0
}

supervise() {
    local dir=$1 go=""
    # Held until --start writes `go` on fd 3 (its step 6), so run.json is
    # read only once it is written. End of file instead means --start stopped
    # first: the lock goes if it names this process, and nothing runs.
    read -r go <&3
    exec 3<&-
    if [ "$go" != go ]; then
        [ "$(readlink "$dir/lock" 2>/dev/null)" = "$$" ] && rm -f "$dir/lock"
        echo "run-verification: --start stopped before it released the supervisor; nothing ran" >&2
        exit 0
    fi
    RUN="$dir/run.json"
    [ -r "$RUN" ] || { echo "no run.json in $dir" >&2; exit 2; }
    ROOT=$(jq -r .root "$RUN"); HEAD_SHA=$(jq -r .head "$RUN"); MB=$(jq -r .merge_base "$RUN")
    RESULT="$dir/result.json"
    # resolve didn't run in this process: the plan log and the session name
    # come from where the head directory sits, <state>/shirabe/verification/
    # <session>/<head>.
    SESSION=${dir%/*}
    SESSION=${SESSION##*/}
    PLAN_LOG_DIR="${dir%/*/*/*}/verification-plans"
    # Globals, not locals: the EXIT trap reads them after the function is gone.
    SUP_LOCK="$dir/lock"
    SUP_DIR=$dir
    SUP_ENTRIES="$dir/.entries"
    SUP_WRITTEN=0
    : > "$SUP_ENTRIES"

    # Whatever stops the supervisor, a result gets written, so the verdict
    # never waits on a supervisor that is gone.
    finish() {
        [ "$SUP_WRITTEN" -eq 1 ] && return 0
        write_result "$RESULT" "$(jq -cs --arg schema "$RESULT_SCHEMA" --arg head "$HEAD_SHA" --arg mb "$MB" --arg fin "$(now_iso)" \
            '{schema: $schema, head: $head, merge_base: $mb, status: "supervisor-error",
              detail: "the supervisor stopped before every command ran", finished_at: $fin, commands: .}' "$SUP_ENTRIES")"
        rm -f "$SUP_LOCK" "$SUP_ENTRIES" "$SUP_DIR"/.unit-*
    }
    trap finish EXIT
    # A signal that stops the supervisor stops the running command too. The
    # command has its own process group, so nothing sent to the supervisor
    # reaches it, and exiting without verification_exec_stop left it and
    # everything it started running after the supervisor was gone. It sends
    # the same TERM, then KILL, as a command past its deadline gets.
    trap 'verification_exec_stop; exit 1' HUP INT TERM

    cd "$ROOT" || exit 1

    # A transient scope, where the host can start one, is a second bound on
    # each command's process count.
    verification_exec_probe_scope

    local n i id safe limit maxp prog log pid status timed_out runaway carried vbase
    local budget sup_start left capped=0 over=0 stopped="" sumf form suites outcome attempt logdir fallback
    # The attempt's folder holds its logs; a run.json without one (written
    # before attempt folders) keeps them in the head directory.
    logdir=$dir
    attempt=$(jq -r '.attempt // empty | numbers | tostring' "$RUN")
    case "$attempt" in
        ''|*[!0-9]*) ;;
        *)
            logdir="$dir/attempts/$attempt"
            if [ ! -d "$logdir" ]; then
                (umask 077 && mkdir -p "$logdir") || { echo "could not create $logdir" >&2; exit 1; }
            fi
            ;;
    esac
    budget=$(jq -r ".budget_secs // $BUDGET_SECS" "$RUN")
    case "$budget" in ''|*[!0-9]*|0) budget=$BUDGET_SECS ;; esac
    sup_start=$(date +%s)
    # A build-output removal still running in this work tree: wait for it
    # inside the run's budget, polling once a second, so nothing builds while
    # it deletes (see the header).
    local bodir rm_detail
    if bo_lib && bodir=$(bo_dir "$ROOT"); then
        live_removals "$bodir"
        while [ -n "$RV_LIVE" ]; do
            if [ $((sup_start + budget - $(date +%s))) -le 0 ]; then
                # Built outside the substitution below: bash 3.2 misparses a
                # quote inside a double-quoted string nested in "$( )".
                rm_detail="a build-output removal was still running when the run budget of $budget seconds ran out"
                rm_detail="$rm_detail, so no command started: $RV_LIVE"
                write_result "$RESULT" "$(jq -cn --arg schema "$RESULT_SCHEMA" --arg head "$HEAD_SHA" --arg mb "$MB" \
                    --arg detail "$rm_detail" --arg fin "$(now_iso)" \
                    '{schema: $schema, head: $head, merge_base: $mb, status: "removal-running", detail: $detail,
                      finished_at: $fin, commands: []}')" \
                    && SUP_WRITTEN=1
                rm -f "$SUP_LOCK" "$SUP_ENTRIES"
                exit 0
            fi
            sleep 1
            live_removals "$bodir"
        done
    fi
    # The coverage units, all in one call of the local runner, before the
    # commands that run here.
    run_units "$logdir"
    n=$(jq '.invocations | length' "$RUN")
    i=0
    while [ "$i" -lt "$n" ]; do
        id=$(jq -r --argjson i "$i" '.invocations[$i].id' "$RUN")
        # A fix round's carried check: its record was written by --start, and
        # nothing runs.
        carried=$(jq -c --argjson i "$i" '.invocations[$i].carried // empty' "$RUN")
        if [ -n "$carried" ]; then
            printf '%s\n' "$carried" >> "$SUP_ENTRIES"
            i=$((i + 1)); continue
        fi
        # A coverage unit the runner answered for: its record, and nothing
        # runs here. One the runner could not answer for runs below, with the
        # reason in its record's local_ci.fallback.
        if [ -f "$dir/.unit-$i.json" ]; then
            cat "$dir/.unit-$i.json" >> "$SUP_ENTRIES"
            i=$((i + 1)); continue
        fi
        fallback=""
        [ -f "$dir/.unit-$i.fallback" ] && fallback=$(cat "$dir/.unit-$i.fallback")
        vbase=$(jq -r --argjson i "$i" '.invocations[$i].verify_base // empty' "$RUN")
        limit=$(jq -r --argjson i "$i" '.invocations[$i].timeout_secs' "$RUN")
        # The run's budget caps each command's own deadline.
        left=$((sup_start + budget - $(date +%s)))
        if [ "$left" -le 0 ]; then
            over=1; break
        fi
        capped=0
        if [ "$left" -lt "$limit" ]; then
            limit=$left; capped=1
        fi
        maxp=$(jq -r --argjson i "$i" '.invocations[$i].max_procs' "$RUN")
        argv=()
        while IFS= read -r -d '' a; do argv+=("$a"); done < <(jq -j --argjson i "$i" '.invocations[$i].argv[] | (., "\u0000")' "$RUN")
        safe=$(printf '%s' "$id" | tr -c 'A-Za-z0-9._-' '_')
        log="$logdir/$i-$safe.log"
        # Created 0600 here, so the redirections below only truncate it; a
        # umask for the command itself would change what it creates.
        (umask 077 && : > "$log") 2>/dev/null
        chmod 600 "$log" 2>/dev/null
        # The command's suite summary. Removed first, so a file a run before
        # this one left at the path is never read as this command's.
        sumf="$dir/$i-$safe.suites.json"
        rm -f "$sumf"
        form=$(jq -r --argjson i "$i" '.invocations[$i].timeout_form // empty' "$RUN")
        if ! prog=$(verification_exec_resolve "$ROOT" "${argv[0]}"); then
            jq -cn --arg id "$id" --argjson i "$i" --slurpfile run "$RUN" --arg log "$log" --arg fb "$fallback" \
                '{id: $id, check: $run[0].invocations[$i].check, argv: $run[0].invocations[$i].argv, exit_status: null, duration_secs: 0,
                  timed_out: false, runaway: false, not_started: true, pgid: null, log: $log,
                  outcome: "failed", suites: null}
                 + (if $fb == "" then {} else {local_ci: {fallback: $fb}} end)' >> "$SUP_ENTRIES"
            echo "not started: [${argv[0]}] is not an executable program" > "$log"
            i=$((i + 1)); continue
        fi
        argv[0]=$prog

        # The round's base, for the command the round's diff selects; no other
        # command sees one.
        if [ -n "$vbase" ]; then
            export SHIRABE_VERIFY_BASE="$vbase"
        else
            unset SHIRABE_VERIFY_BASE
        fi
        # Where the command leaves its suite summary: set for this one call,
        # so the command inherits it and the supervisor's own environment
        # stays as it was.
        SHIRABE_SUITE_SUMMARY=$sumf verification_exec "$limit" "$maxp" "$log" "${argv[@]}"
        pid=$VL_PID; status=$VL_STATUS; timed_out=$VL_TIMED_OUT; runaway=$VL_RUNAWAY
        suites=$(suites_of "$sumf")
        outcome=$(outcome_of "$status" "$timed_out" "$runaway" "$suites" "$form" "$log")
        jq -cn --arg id "$id" --argjson i "$i" --slurpfile run "$RUN" --argjson status "$status" \
            --argjson dur "$VL_DURATION_SECS" --argjson to "$timed_out" --argjson ra "$runaway" \
            --argjson pgid "$pid" --arg log "$log" --arg outcome "$outcome" --argjson suites "$suites" --arg fb "$fallback" \
            '{id: $id, check: $run[0].invocations[$i].check, argv: $run[0].invocations[$i].argv, exit_status: $status, duration_secs: $dur,
              timed_out: $to, runaway: $ra, not_started: false, pgid: $pgid, log: $log,
              outcome: $outcome, suites: $suites}
             + (if $fb == "" then {} else {local_ci: {fallback: $fb}} end)' >> "$SUP_ENTRIES"
        i=$((i + 1))
        if [ "$timed_out" = true ] && [ "$capped" -eq 1 ]; then
            over=1; stopped=$id; break
        fi
    done

    local final=done detail="" left_ids
    if [ "$over" -eq 1 ]; then
        final=timed-out
        detail="the run passed its total budget of $budget seconds"
        [ -n "$stopped" ] && detail="$detail; command $stopped was stopped"
        # A carried check after the stop needs no time: its record is kept,
        # and only the checks that would have run are counted as not started.
        jq -c --argjson i "$i" '.invocations[$i:][] | .carried // empty' "$RUN" >> "$SUP_ENTRIES"
        # So is a coverage unit's the runner already answered for.
        local k=$i unitdone=","
        while [ "$k" -lt "$n" ]; do
            if [ -f "$dir/.unit-$k.json" ]; then
                cat "$dir/.unit-$k.json" >> "$SUP_ENTRIES"
                unitdone="$unitdone$k,"
            fi
            k=$((k + 1))
        done
        left_ids=$(jq -r --argjson i "$i" --arg done "$unitdone" '[.invocations | to_entries | .[$i:][]
            | .key as $k | select(.value.carried == null and ($done | contains(",\($k),") | not)) | .value.id] | join(", ")' "$RUN")
        [ -n "$left_ids" ] && detail="$detail; $(jq -r --argjson i "$i" --arg done "$unitdone" '[.invocations | to_entries | .[$i:][]
            | .key as $k | select(.value.carried == null and ($done | contains(",\($k),") | not))] | length' "$RUN") later command(s) were not started: $left_ids"
    fi
    write_result "$RESULT" "$(jq -cs --arg schema "$RESULT_SCHEMA" --arg head "$HEAD_SHA" --arg mb "$MB" \
        --arg status "$final" --arg detail "$detail" --arg fin "$(now_iso)" \
        '{schema: $schema, head: $head, merge_base: $mb, status: $status, detail: $detail, finished_at: $fin,
          commands: .}' "$SUP_ENTRIES")" \
        && SUP_WRITTEN=1
    rm -f "$SUP_LOCK" "$SUP_ENTRIES" "$dir"/.unit-*
    exit 0
}

# --- arguments -------------------------------------------------------------------------

[ $# -ge 1 ] || { usage; exit 2; }
MODE=$1
shift
case "$MODE" in
    --supervise)
        [ $# -eq 1 ] || { usage; exit 2; }
        supervise "$1" ;;
    --await-removals)
        [ $# -eq 0 ] || { usage; exit 2; }
        await_removals_once ;;
    --start|--hold|--locate|--in-flight|--launch|--launch-check|--archive|--plan|--resolved|--deferral|--zero-checks|--twins|--relevant) ;;
    -h|--help) usage; exit 0 ;;
    *) usage; exit 2 ;;
esac

SESSION=""
BASE_REF=""
REASON=""
REASON_SET=0
SHARED_BRANCH=""
SHARED_SET=0
AT_MOST=""
CI_WAIT_ARG=${CI_WAIT:-}
CI_WAIT_SET=0
while [ $# -gt 0 ]; do
    case "$1" in
        --session)
            [ $# -ge 2 ] && [ -z "$SESSION" ] || { usage; exit 2; }
            SESSION=$2; shift 2 ;;
        --base-ref)
            [ $# -ge 2 ] && [ -z "$BASE_REF" ] || { usage; exit 2; }
            BASE_REF=$2; shift 2 ;;
        --reason)
            [ "$MODE" = --archive ] && [ $# -ge 2 ] && [ "$REASON_SET" -eq 0 ] || { usage; exit 2; }
            REASON=$2; REASON_SET=1; shift 2 ;;
        --at-most)
            [ "$MODE" = --hold ] && [ $# -ge 2 ] && [ -z "$AT_MOST" ] || { usage; exit 2; }
            case "$2" in ''|0*|*[!0-9]*|?????*) usage; exit 2 ;; esac
            [ "$2" -le 3600 ] || { usage; exit 2; }
            AT_MOST=$2; shift 2 ;;
        --shared-branch)
            # Empty is allowed: the gate passes an unset SHARED_BRANCH as "".
            [ "$MODE" = --plan ] && [ $# -ge 2 ] && [ "$SHARED_SET" -eq 0 ] || { usage; exit 2; }
            SHARED_BRANCH=$2; SHARED_SET=1; shift 2 ;;
        --ci-wait)
            # Empty is allowed: the gate passes an unset CI_WAIT as "".
            [ "$MODE" = --relevant ] && [ $# -ge 2 ] && [ "$CI_WAIT_SET" -eq 0 ] || { usage; exit 2; }
            CI_WAIT_ARG=$2; CI_WAIT_SET=1; shift 2 ;;
        *) usage; exit 2 ;;
    esac
done
[ -n "$SESSION" ] || { usage; exit 2; }
[ "$MODE" != --archive ] || [ "$REASON_SET" -eq 1 ] || { usage; exit 2; }
grep -Eq '^[A-Za-z0-9._][A-Za-z0-9._-]*$' <<<"$SESSION" && [ "$SESSION" != . ] && [ "$SESSION" != .. ] \
    || die "--session [$SESSION] is not a session name"
if [ -n "$BASE_REF" ]; then
    grep -Eq '^[A-Za-z0-9._][A-Za-z0-9._/-]*$' <<<"$BASE_REF" \
        && ! grep -q '\.\.' <<<"$BASE_REF" \
        || die "--base-ref [$BASE_REF] is not a ref name"
fi

if [ "$MODE" = --relevant ]; then
    case "$CI_WAIT_ARG" in
        ''|all) ;;
        *) die "--ci-wait [$CI_WAIT_ARG] is neither all nor empty" ;;
    esac
    if [ "$CI_WAIT_ARG" = all ]; then
        echo off
        exit 0
    fi
fi

resolve

if [ "$MODE" = --locate ]; then
    printf '%s\n%s\n%s\n' "$HEAD_SHA" "$MB" "$RESULT"
    exit 0
fi

if [ "$MODE" = --in-flight ]; then
    lock_live "$HEAD_DIR/lock" && exit 0
    exit 1
fi

# --launch and --launch-check: see the header. One line per attempt.
LAUNCH_CAP=3
if [ "$MODE" = --launch ] || [ "$MODE" = --launch-check ]; then
    [ -L "$HEAD_DIR/launches" ] && exit 2
    n=0
    if [ -e "$HEAD_DIR/launches" ]; then
        n=$(grep -c . "$HEAD_DIR/launches")
        [ -n "$n" ] || exit 2
    fi
    [ "$n" -ge "$LAUNCH_CAP" ] && exit 1
    [ "$MODE" = --launch-check ] && exit 0
    (umask 077 && mkdir -p "$HEAD_DIR") || exit 2
    printf 'launch\n' >> "$HEAD_DIR/launches" || exit 2
    exit 0
fi

# --- --hold ------------------------------------------------------------------------------

if [ "$MODE" = --hold ]; then
    [ -n "$AT_MOST" ] || [ "${KOTO_BACKGROUND_OF:-}" = "$SESSION" ] || exit 0
    HOLD_END=""
    [ -z "$AT_MOST" ] || HOLD_END=$((SECONDS + AT_MOST))
    while lock_live "$HEAD_DIR/lock"; do
        [ -z "$HOLD_END" ] || [ "$SECONDS" -lt "$HOLD_END" ] || break
        sleep 2
    done
    exit 0
fi

# --- --archive ---------------------------------------------------------------------------

if [ "$MODE" = --archive ]; then
    archive_attempt "$REASON" || exit 1
    exit 0
fi

# --- a fix round's carry ----------------------------------------------------------------
#
# Defined here, ahead of the modes, because --plan runs it as well as --start.

# The parent result's records against this selection: a passed (or carried)
# record for the same check and argv that the round's diff doesn't select is
# carried; one the round's diff selects runs, an each row's with the base.
CARRY_JQ='
($parent.commands // [] | map(select(type == "object"))) as $pc
| map(. as $inv
    | ([$pc[] | select(.check == $inv.check)][0]) as $p
    | ($p != null and ($p.outcome == "passed" or $p.outcome == "carried") and $p.argv == $inv.argv
       and $p.not_started != true and $p.runaway != true and $p.timed_out != true) as $ok
    | ($round | index([$inv.check]) != null) as $touched
    | if $ok and ($touched | not) then
        . + {carried: {id: $p.id, check: $p.check, argv: $p.argv, exit_status: 0, duration_secs: 0,
                       timed_out: false, runaway: false, not_started: false, pgid: null, log: null,
                       outcome: "carried", suites: null, carried_from: {session: $from, head: $base}}}
      elif $ok and $inv.check != $inv.id then . + {verify_base: $base}
      else . end)
'

# note <message>: why the carry is off or what it did, on stderr.
note() {
    echo "run-verification: fix round: $*" >&2
}

carry() {
    local rc fr from round fresh base prev rounds sdir cbase d h parent_result round_changed round_sel round_checks shared out
    if ! command -v koto >/dev/null 2>&1; then
        note "koto is not on PATH, so no fix_round.json can be read and nothing is carried; every selected check runs"
        return 0
    fi
    koto context exists "$SESSION" fix_round.json
    rc=$?
    case "$rc" in
        0) ;;
        1) return 0 ;;
        *) die "koto context exists $SESSION fix_round.json exited $rc" ;;
    esac
    if [ "${SHIRABE_VERIFY_FULL:-}" = 1 ]; then
        note "SHIRABE_VERIFY_FULL=1, so nothing is carried; every selected check runs"
        return 0
    fi
    fr=$(koto context get "$SESSION" fix_round.json) || die "could not read the fix_round.json key of $SESSION"
    # One line per field, each empty when the key doesn't hold it as expected.
    out=$(printf '%s' "$fr" | jq -r 'if type == "object" then . else {} end
        | (.from | if type == "string" then . else "" end),
          (.round | if type != "number" then "" elif . == floor and . >= 1 then tostring else "" end),
          (.base | if type == "string" then . else "" end),
          (if .fresh == true then "true" else "false" end)') || out=""
    from=$(sed -n 1p <<<"$out"); round=$(sed -n 2p <<<"$out")
    base=$(sed -n 3p <<<"$out"); fresh=$(sed -n 4p <<<"$out")
    if [ "$fresh" = true ]; then
        note "fix_round.json has fresh: true, so nothing is carried; every selected check runs"
        return 0
    fi
    if ! grep -Eq '^[A-Za-z0-9._][A-Za-z0-9._-]*$' <<<"$from" || [ -z "$round" ] \
        || ! grep -Eq '^[0-9a-f]{40}([0-9a-f]{24})?$' <<<"$base"; then
        note "fix_round.json of $SESSION names no run, round or base head, so nothing is carried; every selected check runs"
        return 0
    fi

    # The run this round follows: the previous round, else the original.
    prev=$from
    if [ "$round" -gt 1 ]; then
        koto context exists "$from" fix_rounds.jsonl
        rc=$?
        case "$rc" in
            0)
                rounds=$(koto context get "$from" fix_rounds.jsonl) \
                    || die "could not read the fix_rounds.jsonl key of $from"
                prev=$(printf '%s' "$rounds" | jq -rs --arg s "$SESSION" --argjson r "$round" --arg from "$from" '
                    map(select(type == "object")) as $l
                    | ($l | map(.session) | index($s)) as $i
                    | if $i == null then ([$l[] | select(.round == $r - 1) | .session][0] // $from)
                      elif $i > 0 then ($l[$i - 1].session // $from)
                      else $from end
                    | if type == "string" then . else $from end') || prev=$from
                ;;
            1) ;;
            *) die "koto context exists $from fix_rounds.jsonl exited $rc" ;;
        esac
        grep -Eq '^[A-Za-z0-9._][A-Za-z0-9._-]*$' <<<"$prev" || prev=$from
    fi

    if ! git -C "$ROOT" rev-parse --verify -q "${base}^{commit}" >/dev/null; then
        note "the round's base $base is not a commit here, so nothing is carried; every selected check runs"
        return 0
    fi

    # The carry base: the parent's result at the round's base, else the newest
    # `done` result it wrote at an ancestor of the base. A run that reached
    # done often committed after its verification (finalization, CI fixes),
    # so the exact head is often missing; the commits between the carry base
    # and the round's base then count as the round's own changes below.
    sdir="${SESSION_DIR%/*}/$prev"
    cbase=""
    if [ -f "$sdir/$base/result.json" ] && jq -e --arg schema "$RESULT_SCHEMA" --arg h "$base" \
            '.schema == $schema and .head == $h and (.commands | type) == "array"' "$sdir/$base/result.json" >/dev/null; then
        cbase=$base
    else
        for d in "$sdir"/*; do
            h=${d##*/}
            grep -Eq '^[0-9a-f]{40}([0-9a-f]{24})?$' <<<"$h" || continue
            [ "$h" != "$base" ] && [ -f "$d/result.json" ] || continue
            jq -e --arg schema "$RESULT_SCHEMA" --arg h "$h" \
                '.schema == $schema and .head == $h and .status == "done" and (.commands | type) == "array"' \
                "$d/result.json" >/dev/null || continue
            git -C "$ROOT" rev-parse --verify -q "${h}^{commit}" >/dev/null || continue
            git -C "$ROOT" merge-base --is-ancestor "$h" "$base" || continue
            # The newest by ancestry: a candidate replaces the one held when
            # the held one is its ancestor.
            if [ -z "$cbase" ] || git -C "$ROOT" merge-base --is-ancestor "$cbase" "$h"; then
                cbase=$h
            fi
        done
        if [ -z "$cbase" ]; then
            note "$prev has no verification result at the round's base $base or at a done head before it, so nothing is carried; every selected check runs"
            return 0
        fi
        note "$prev has no result at the round's base $base; carrying from its result at $cbase, an ancestor of it"
    fi
    parent_result="$sdir/$cbase/result.json"

    # The round's own diff, from the carry base, selected through the same map.
    if ! round_changed=$(set -o pipefail; git -C "$ROOT" diff --name-only -z "$cbase..HEAD" \
            | jq -Rs 'split("\u0000") | map(select(length > 0))'); then
        note "could not list the paths changed since $cbase, so nothing is carried; every selected check runs"
        return 0
    fi
    round_sel=$(verification_map_select "$MAP_JSON" "$round_changed") \
        || die "the selection program failed on the round's diff"
    round_checks=$(printf '%s' "$round_sel" | jq -c 'if has("error") then null else [.invocations[].check] end')
    if [ "$round_checks" = null ] || [ -z "$round_checks" ]; then
        note "the map does not select on the round's diff, so nothing is carried; every selected check runs"
        return 0
    fi

    # Shared code: a path outside one skill's directory, or one no map entry
    # matches, selects no check for the skills whose suites may run it, so a
    # pass carried for them would be a pass made with the old code.
    shared=$(printf '%s' "$round_sel" | jq -r --argjson changed "$round_changed" '
        ([$changed[] | select(test("^skills/[^/]+/.") | not)] + (.unmatched // [])) | unique
        | if length == 0 then "" else "\(.[0:5] | join(", "))\(if length > 5 then " and \(length - 5) more" else "" end)" end')
    if [ -n "$shared" ]; then
        note "the round's diff since $cbase touches shared code ($shared): a path outside one skill's directory or matched by no map entry. A round that touches shared code reruns the full selection, so nothing is carried"
        return 0
    fi

    INVOCATIONS=$(printf '%s' "$INVOCATIONS" | jq -c --slurpfile parent "$parent_result" \
        --argjson round "$round_checks" --arg from "$prev" --arg base "$cbase" \
        '$parent[0] as $parent | '"$CARRY_JQ") \
        || die "could not apply the carry from $parent_result"
    note "$(printf '%s' "$INVOCATIONS" | jq -r --arg p "$prev" --arg b "$cbase" '
        "carried \([.[] | select(.carried)] | length) check(s) \($p) passed at \($b); running \([.[] | select(.carried | not)] | length): \([.[] | select(.carried | not) | .check] | join(", "))"')"
}

# --- --plan, --resolved and --twins ------------------------------------------------------
#
# VERIFICATION=auto's resolution (see the header). --plan decides and records,
# --resolved reads what was decided, and --twins re-reads the twins from the
# current default branch's map at ci_monitor.

# --- a repository with no map ----------------------------------------------------
#
# No map at the merge-base, or one that selects nothing for the change, takes
# one of three cases (see the header's --plan): hosted CI when a pull-request
# workflow reaches the change, the repository's own test entry point when none
# does, and none when it has neither. --start runs the entry point the same
# way, as a one-command map.

# The on: block of one workflow file, as lines "<event>\ton\t" for each
# pull_request or pull_request_target trigger and "<event>\t<filter>\t<value>"
# for each value of its types, branches, branches-ignore, paths and
# paths-ignore filters (a filter with no value yet is "<event>\t<filter>\t").
# A shape this reader doesn't follow (a flow mapping, a tab indent, an
# indentation it can't place) prints "unparsed", which counts as reaching.
# shellcheck disable=SC2016 # an awk program: its $names are awk's
NOMAP_ON_AWK='
function trim(s) { sub(/^[ \t]+/, "", s); sub(/[ \t]+$/, "", s); return s }
function unq(s) {
    s = trim(s)
    if (length(s) >= 2 && ((substr(s, 1, 1) == "\"" && substr(s, length(s), 1) == "\"") \
                           || (substr(s, 1, 1) == q && substr(s, length(s), 1) == q)))
        s = substr(s, 2, length(s) - 2)
    return s
}
function keyof(s) { sub(/:.*$/, "", s); return unq(s) }
function valof(s) { if (index(s, ":") == 0) return ""; return trim(substr(s, index(s, ":") + 1)) }
function isev(s) { return s == "pull_request" || s == "pull_request_target" }
function flow(s, e, k,   n, a, i, v) {
    s = trim(s)
    if (substr(s, 1, 1) != "[" || substr(s, length(s), 1) != "]") { print "unparsed"; return }
    n = split(substr(s, 2, length(s) - 2), a, ",")
    for (i = 1; i <= n; i++) {
        v = unq(a[i])
        if (v == "") continue
        if (k == "") { if (isev(v)) print v "\ton\t" }
        else print e "\t" k "\t" v
    }
}
BEGIN { inon = 0; onind = -1; ev = ""; evind = -1; key = "" }
{
    line = $0
    sub(/\r$/, "", line)
    if (line ~ /^[ \t]*(#|$)/) next
    sub(/[ \t]+#.*$/, "", line)
    if (line ~ /^ *\t/) { if (inon) print "unparsed"; next }
    match(line, /^ */)
    ind = RLENGTH
    body = substr(line, ind + 1)
    if (ind == 0) {
        inon = 0; ev = ""; key = ""
        k = keyof(body)
        if (k != "on" && k != "true") next
        rest = valof(body)
        if (rest == "") { inon = 1; onind = -1; next }
        if (substr(rest, 1, 1) == "[") flow(rest, "", "")
        else if (substr(rest, 1, 1) == "{") print "unparsed"
        else if (isev(unq(rest))) print unq(rest) "\ton\t"
        next
    }
    if (!inon) next
    if (onind < 0) onind = ind
    if (ind < onind) { print "unparsed"; next }
    if (ind == onind) {
        ev = ""; key = ""
        if (substr(body, 1, 2) == "- ") {
            if (isev(unq(substr(body, 3)))) print unq(substr(body, 3)) "\ton\t"
            next
        }
        k = keyof(body)
        if (!isev(k)) next
        ev = k; evind = -1
        print ev "\ton\t"
        rest = valof(body)
        if (rest != "" && rest != "null" && rest != "~" && rest != "{}") print "unparsed"
        next
    }
    if (ev == "") next
    if (evind < 0) evind = ind
    if (ind < evind) { print "unparsed"; next }
    if (ind == evind && substr(body, 1, 2) != "- ") {
        key = ""
        k = keyof(body)
        if (k != "branches" && k != "branches-ignore" && k != "paths" && k != "paths-ignore" && k != "types") next
        print ev "\t" k "\t"
        rest = valof(body)
        if (rest == "") { key = k; next }
        if (substr(rest, 1, 1) == "[") flow(rest, ev, k)
        else print ev "\t" k "\t" unq(rest)
        next
    }
    if (key == "") next
    if (substr(body, 1, 2) == "- ") {
        v = unq(substr(body, 3))
        if (v != "") print ev "\t" key "\t" v
        next
    }
    print "unparsed"
}'

# Whether the on: lines above reach this change: a trigger with no types
# filter, or one listing an event a pull request from this run raises
# (opened, synchronize, reopened, ready_for_review), whose branches filters
# admit the target branch, and
# whose paths filters admit at least one changed path. Filter patterns are
# GitHub's: `**` crosses `/`, `*` does not, `?` and `+` act on the character
# before them, and a pattern starting `!` excludes, the last match deciding.
# shellcheck disable=SC2016 # a jq program: its $names are jq's
NOMAP_REACH_JQ='
def gh_re: "^" + (split("**")
                  | map(gsub("(?<c>[.(){}|^$\\\\])"; "\\\(.c)") | gsub("\\*"; "[^/]*"))
                  | join(".*")) + "$";
def admits($s): reduce .[] as $p (false;
    if ($p | startswith("!")) then (if ($s | test($p[1:] | gh_re)) then false else . end)
    else (if ($s | test($p | gh_re)) then true else . end) end);
def raised: ["opened", "synchronize", "reopened", "ready_for_review"];
split("\n") | map(select(length > 0) | split("\t")) as $rows
| if any($rows[]; .[0] == "unparsed") then true
  else
    ([$rows[] | select(.[1] == "on") | .[0]] | unique) as $events
    | any($events[]; . as $e
        | ([$rows[] | select(.[0] == $e and .[1] != "on")] | group_by(.[1])
           | map({key: .[0][1], value: [.[] | (.[2] // "") | select(. != "")]}) | from_entries) as $f
        | (($f | has("types") | not) or any($f.types[]; . as $t | raised | index([$t]) != null))
          and (($f | has("branches") | not) or ($f.branches | admits($target)))
          and (($f | has("branches-ignore") | not) or ($f["branches-ignore"] | admits($target) | not))
          and (($f | has("paths") | not) or any($changed[]; . as $c | $f.paths | admits($c)))
          and (($f | has("paths-ignore") | not) or any($changed[]; . as $c | $f["paths-ignore"] | admits($c) | not)))
  end'

# nomap_changed: sets CHANGED, the change's paths as a JSON array, when it is
# not set yet. Returns 1 when they can't be listed.
nomap_changed() {
    [ -n "${CHANGED:-}" ] && return 0
    CHANGED=$(git -C "$ROOT" diff --name-only -z "$MB..HEAD" | jq -Rs 'split("\u0000") | map(select(length > 0))')
}

# nomap_workflow: sets NOMAP_WF to the first workflow at the merge-base whose
# on: block reaches this change through pull_request or pull_request_target
# (NOMAP_REACH_JQ), or to "" when none does. A workflow directory that can't
# be listed, a file that can't be read and an on: block the reader doesn't
# follow all count as reaching: the route then resolves hosted, and a head that
# gets no checks comes back through ci_monitor's zero-checks edge.
nomap_workflow() {
    local list path text lines target
    NOMAP_WF=""
    target=${BASE_RESOLVED#refs/heads/}
    target=${target#refs/remotes/}
    target=${target#origin/}
    list=$(git -C "$ROOT" ls-tree --name-only "$MB" -- "$WORKFLOW_DIR/") \
        || { NOMAP_WF="$WORKFLOW_DIR (could not be listed)"; return 0; }
    nomap_changed || { NOMAP_WF="$WORKFLOW_DIR (the changed paths could not be listed)"; return 0; }
    while IFS= read -r path; do
        case "$path" in
            *.yml|*.yaml) ;;
            *) continue ;;
        esac
        text=$(git -C "$ROOT" show "$MB:$path") || { NOMAP_WF="$path (could not be read)"; return 0; }
        lines=$(printf '%s\n' "$text" | awk -v q="'" "$NOMAP_ON_AWK") || lines=unparsed
        if printf '%s' "$lines" | jq -Rse --arg target "$target" --argjson changed "$CHANGED" "$NOMAP_REACH_JQ" >/dev/null; then
            NOMAP_WF=$path
            return 0
        fi
    done <<EOF
$list
EOF
    return 0
}

# nomap_mode <path>: the git mode of <path> at the merge-base when it is a
# file, else nothing.
nomap_mode() {
    git -C "$ROOT" ls-tree "$MB" -- "$1" | awk '$2 == "blob" { print $1; exit }'
}

# nomap_entry_point: sets NOMAP_ENTRY to the argv (a JSON array) of the
# repository's own test entry point at the merge-base, and NOMAP_ENTRY_FROM to
# what it was found in, the first of: a test target in the top-level Makefile,
# scripts/test.sh, go.mod, Cargo.toml, and a test script in package.json other
# than the placeholder npm init writes. Both are "" when there is none.
nomap_entry_point() {
    local mode
    NOMAP_ENTRY=""
    NOMAP_ENTRY_FROM=""
    if [ -n "$(nomap_mode Makefile)" ] \
        && git -C "$ROOT" show "$MB:Makefile" \
            | grep -Eq '^([^[:space:]:#=]+[[:space:]]+)*test([[:space:]]+[^[:space:]:#=]+)*[[:space:]]*::?([^=:]|$)'; then
        NOMAP_ENTRY='["make","test"]'
        NOMAP_ENTRY_FROM="the test target of Makefile"
        return 0
    fi
    mode=$(nomap_mode scripts/test.sh)
    if [ -n "$mode" ]; then
        if [ "$mode" = 100755 ]; then
            NOMAP_ENTRY='["scripts/test.sh"]'
        else
            NOMAP_ENTRY='["bash","scripts/test.sh"]'
        fi
        NOMAP_ENTRY_FROM="scripts/test.sh"
        return 0
    fi
    if [ -n "$(nomap_mode go.mod)" ]; then
        NOMAP_ENTRY='["go","test","./..."]'
        NOMAP_ENTRY_FROM="go.mod"
        return 0
    fi
    if [ -n "$(nomap_mode Cargo.toml)" ]; then
        NOMAP_ENTRY='["cargo","test"]'
        NOMAP_ENTRY_FROM="Cargo.toml"
        return 0
    fi
    if [ -n "$(nomap_mode package.json)" ] \
        && git -C "$ROOT" show "$MB:package.json" \
            | jq -R -s -e '(try fromjson catch null) | (.scripts.test | type) == "string" and (.scripts.test | test("no test specified") | not)' >/dev/null; then
        NOMAP_ENTRY='["npm","test"]'
        NOMAP_ENTRY_FROM="the test script of package.json"
        return 0
    fi
    return 0
}

# nomap_map <argv>: a map whose one command, ENTRY_ID, runs <argv> as the
# default for every changed path. The library builds it, since the map's
# schema is the library's alone.
nomap_map() {
    verification_map_single "$ENTRY_ID" "$1"
}

# plan_nomap <why>: the three cases, for a plan with no map or a map that
# selects nothing (<why> says which). With zero_checks recorded (PLAN_ZERO=1)
# the head already got no hosted checks, so the hosted case is skipped.
plan_nomap() {
    local why=$1
    if [ "$PLAN_ZERO" -eq 1 ]; then
        why="$why, and the head got no hosted checks after the start window ($ZERO_KEY)"
    else
        nomap_workflow
        if [ -n "$NOMAP_WF" ]; then
            PLAN_RES=hosted-ci
            PLAN_REASON=$NOMAP_HOSTED_REASON
            PLAN_WORKFLOW=$NOMAP_WF
            return 0
        fi
        why="$why, and no pull-request workflow at the merge-base reaches the change"
    fi
    nomap_entry_point
    if [ -n "$NOMAP_ENTRY" ]; then
        PLAN_RES=local
        PLAN_REASON="$why: the repository's own test entry point runs here, from $NOMAP_ENTRY_FROM: $(printf '%s' "$NOMAP_ENTRY" | jq -r 'join(" ")')"
        PLAN_ENTRY=$(jq -nc --arg id "$ENTRY_ID" --argjson argv "$NOMAP_ENTRY" --arg from "$NOMAP_ENTRY_FROM" \
            '{id: $id, argv: $argv, from: $from}')
        PLAN_STARTED=$(jq -nc --arg id "$ENTRY_ID" '[{check: $id, id: $id, hosted: []}]')
        return 0
    fi
    PLAN_RES=none
    PLAN_REASON="$why, and the repository has no test entry point: nothing verifies this change"
    PLAN_NOTICE=$NONE_NOTICE
}

# plan_local <reason>: resolve to local, for the reason given.
plan_local() {
    PLAN_RES=local
    PLAN_REASON=$1
}

# --- placement --------------------------------------------------------------------------
#
# Where each started command's one run happens (see the header's --plan):
# local_only, unit, or hosted on a declared or an inferred twin.

# A started command's place before any job is looked up: the map's own word
# for it. Input: {inv: <invocation>, cmd: <its map row>, cov: <the map's
# coverage array>}. Output: a placement, or {check, need: [<argv>...], units,
# hosted} when a job has to be found, or {error} for a row the map got wrong.
# shellcheck disable=SC2016 # a jq program: its $names are jq's
PLACE_PRE_JQ='
def norm: if length > 0 then [(.[0] | ltrimstr("./"))] + .[1:] else . end;
def place_pre:
.inv as $inv | (.cmd // {}) as $cmd | (if (.cov | type) == "array" then .cov else [] end) as $cov
| ($inv.hosted // []) as $hosted
| ($hosted | map("\(.workflow)/\(.job)") | first // null) as $declared
| if ($cmd | has("local_only")) and (($cmd.local_only | type) != "boolean") then
    {error: "\($inv.id): local_only is not true or false"}
  elif ($cmd | has("units")) and (($cmd.units | type) != "array" or ($cmd.units | length) == 0
        or ($cmd.units | any(type != "string"))) then
    {error: "\($inv.id): units is not a non-empty list of coverage unit ids"}
  elif ($cmd | has("units")) and ($cmd.units | any(. as $u | $cov | map(.id) | index([$u]) == null)) then
    {error: "\($inv.id): units names a unit the coverage section does not have: \([$cmd.units[] | . as $u | select($cov | map(.id) | index([$u]) == null)] | join(", "))"}
  elif $cmd.local_only == true then
    {check: $inv.check, place: "local_only", units: [], job: null, reason: "the map marks it local_only"}
  elif $cmd.signoff_only == true then
    {check: $inv.check, place: "local_only", units: [], job: null,
     reason: "the map marks it signoff_only: it keeps its local sign-off"}
  else
    ((if $cmd | has("units") then $cmd.units
      else [$cov[] | select((.run | type) == "array" and (.run | norm) == ($inv.argv | norm)) | .id] end)) as $units
    | if ($units | length) > 0 then
        if $declared != null then
          {check: $inv.check, place: "unit", units: $units, job: $declared, twin: "declared",
           reason: "coverage unit \($units | join(", ")), run on a pull request by its declared twin \($declared)"}
        else
          {check: $inv.check, units: $units, hosted: [],
           need: [$units[] as $u | $cov[] | select(.id == $u) | .run | norm]}
        end
      elif $declared != null then
        {check: $inv.check, place: "hosted", units: [], job: $declared, twin: "declared",
         reason: "its declared twin \($declared) runs it on a pull request"}
      else
        {check: $inv.check, units: [], hosted: [], need: [$inv.argv | norm]}
      end
  end;'

# place_lookup <ref> <map json> <targets json> <changed json> [<twins json>]:
# the jobs a pull request against the default branch runs each target's
# argvs in, as the tree at <ref> says (ci-argv-jobs.sh). Sets PLACE_FOUND,
# one {key, jobs, missing} per target, and PLACE_TWINS, each declared twin
# {key, workflow, job} with `present` saying whether its workflow and job
# are at <ref>. Returns 1, the reason in PLACE_WHY, when the lookup can't be
# made.
place_lookup() {
    local dir rc=0 err
    PLACE_FOUND="[]"
    PLACE_TWINS="[]"
    PLACE_WHY=""
    if [ "$CIAJ_OK" -ne 1 ]; then
        PLACE_WHY="the job lookup (ci-argv-jobs.sh) is not beside this script"
        return 1
    fi
    dir=$(mktemp -d "${TMPDIR:-/tmp}/run-verification-place.XXXXXX") \
        || { PLACE_WHY="could not create a temporary directory"; return 1; }
    printf '%s\n' "$2" > "$dir/map.in.json" || rc=1
    if [ "$rc" -eq 0 ]; then
        err=$(ciaj_model "$ROOT" "$1" "$dir/map.in.json" "$dir/m" 2>&1 >/dev/null) || rc=1
        if [ "$rc" -eq 0 ]; then
            PLACE_FOUND=$(ciaj_jobs "$dir/m" "$3" "$4" "${BASE_RESOLVED#origin/}" 2>"$dir/err") \
                || { rc=1; err=$(head -n 1 "$dir/err"); }
        fi
        if [ "$rc" -eq 0 ] && [ -n "${5-}" ]; then
            PLACE_TWINS=$(ciaj_twins "$dir/m" "$5" 2>"$dir/err") \
                || { rc=1; err=$(head -n 1 "$dir/err"); }
        fi
        [ "$rc" -eq 0 ] || PLACE_WHY="the coverage reader could not read the workflows at $1: $(head -n 1 <<<"$err")"
    else
        PLACE_WHY="could not write the map for the coverage reader"
    fi
    rm -rf "$dir"
    return "$rc"
}

# place_twin_files <twins json>: each declared twin {key, workflow, job} with
# `present` false when its workflow file isn't at HEAD, and null when it is:
# without the coverage reader the file's jobs can't be read.
place_twin_files() {
    local t wf hit out="[]"
    while IFS= read -r t; do
        wf=$(jq -r '.workflow | ltrimstr("./")' <<<"$t") || return 1
        # ls-tree prints nothing for a path HEAD doesn't have; a git that
        # fails says why on stderr and fails the check. -C "$ROOT": ls-tree
        # reads the path from the current directory, and the workflow path
        # is the root's.
        hit=$(git -C "$ROOT" ls-tree --name-only HEAD -- "$wf") || return 1
        if [ "$hit" = "$wf" ]; then
            out=$(jq -c --argjson t "$t" '. + [$t + {present: null}]' <<<"$out") || return 1
        else
            out=$(jq -c --argjson t "$t" '. + [$t + {present: false}]' <<<"$out") || return 1
        fi
    done < <(jq -c '.[]' <<<"$1")
    printf '%s\n' "$out"
}

# plan_place: sets PLAN_PLACEMENTS, one placement per started command (the
# non-carried INVOCATIONS), from MAP_JSON at the merge-base and the
# workflows at HEAD, which are the merge-base's: a change that edits one is
# in the ci class and never gets here. A declared twin is checked against
# the workflows at HEAD: one whose workflow or job isn't there is listed in
# PLAN_HELD ("<check>: <workflow>/<job>" items joined by "; "), which holds the run. When
# the coverage reader can't run (no mikefarah yq v4, a workflow it can't
# read), only the workflow file is checked: a missing one still holds, and a
# present one keeps its command on the twin, the reason saying its job wasn't
# checked. Nothing checks that job later: ci_monitor's --twins re-reads only
# the map row and the workflow file. When not even the files can be listed,
# a command on a declared twin is placed local_only. Only a row's first
# `hosted` entry is checked, the one placement uses. A held plan's
# placements keep the twin they name, for the record's reader to see which
# one is missing; they place nothing, since a held run never leaves
# verification_plan. Returns 1, the reason
# in PLACE_WHY, for a map whose units or local_only can't be read.
plan_place() {
    local pre bad targets twins found checked twin_why=""
    PLAN_PLACEMENTS="[]"
    PLAN_HELD=""
    PLACE_WHY=""
    pre=$(jq -c --argjson map "$MAP_JSON" '[.[] | select(.carried == null)
            | {inv: ., cmd: ($map.commands[.id] // {}), cov: ($map.coverage // [])}]' <<<"$INVOCATIONS") \
        || { PLACE_WHY="the started commands could not be read"; return 1; }
    pre=$(jq -c "$PLACE_PRE_JQ [.[] | place_pre]" <<<"$pre") \
        || { PLACE_WHY="the map's units or local_only could not be read"; return 1; }
    bad=$(jq -r '[.[] | .error // empty] | join("; ")' <<<"$pre")
    if [ -n "$bad" ]; then
        PLACE_WHY="the map at the merge-base places a command it can't: $bad"
        return 1
    fi
    targets=$(jq -c '[.[] | select(.need != null) | {key: .check, argvs: .need}]' <<<"$pre")
    # The declared twin of each command placed on one: its row's first
    # `hosted` entry, the one place_pre named.
    twins=$(jq -c --argjson pre "$pre" '[.[] | select(.carried == null) | . as $i
            | select(any($pre[]; .check == $i.check and .twin == "declared"))
            | {key: .check, workflow: .hosted[0].workflow, job: .hosted[0].job}] | unique_by(.key)' <<<"$INVOCATIONS") \
        || { PLACE_WHY="the declared twins could not be read"; return 1; }
    found="[]"
    checked=null
    if [ "$(jq 'length' <<<"$targets")" -gt 0 ] || [ "$(jq 'length' <<<"$twins")" -gt 0 ]; then
        if place_lookup HEAD "$MAP_JSON" "$targets" "$CHANGED" "$twins"; then
            found=$PLACE_FOUND
            checked=$PLACE_TWINS
        else
            echo "run-verification: placement: $PLACE_WHY; a command without a twin found at the head stays local" >&2
            checked=$(place_twin_files "$twins") \
                || { checked=null; twin_why="the workflow files at the head could not be listed"; }
        fi
    fi
    PLAN_HELD=$(jq -r '[.[]? | select(.present == false) | "\(.key): \(.workflow)/\(.job)"] | join("; ")' <<<"$checked") \
        || { PLACE_WHY="the declared twins could not be checked"; return 1; }
    PLAN_PLACEMENTS=$(jq -c --argjson found "$found" --argjson checked "$checked" --arg why "$PLACE_WHY" --arg twhy "$twin_why" '[.[]
        | . as $p
        | if .twin == "declared" and $checked == null then
            {check, place: "local_only", units, job: null,
             reason: "its declared twin \(.job) could not be checked at the head: \($twhy)"}
          elif .twin == "declared" and any($checked[]; .key == $p.check and .present == false) then
            . + {reason: "its declared twin \(.job) is not at the head, so the run holds"}
          elif .twin == "declared" and any($checked[]; .key == $p.check and .present == null) then
            . + {reason: "\(.reason); its workflow is at the head, but its job could not be checked: \($why)"}
          elif .need == null then .
          else . as $p | (first($found[] | select(.key == $p.check)) // null) as $f
            | if $f != null and ($f.jobs | length) > 0 and ($f.missing | length) == 0 then
                ("\($f.jobs[0].workflow)/\($f.jobs[0].job)") as $job
                | {check, units, job: $job, twin: "inferred", argvs: .need}
                  + (if (.units | length) > 0
                     then {place: "unit", reason: "coverage unit \(.units | join(", ")), run on a pull request by \($job)"}
                     else {place: "hosted", reason: "inferred twin: \($job) runs this command on a pull request"} end)
              else {check, place: "local_only", units, job: null,
                    reason: (if $why != "" then "no job found: \($why)"
                             elif (.units | length) > 0 then "no pull-request job runs coverage unit \(.units | join(", "))"
                             else "no pull-request job runs it" end)}
              end
          end]' <<<"$pre") \
        || { PLACE_WHY="the placements could not be built"; return 1; }
}

# plan_decide: sets PLAN_RES, PLAN_REASON, PLAN_STARTED and PLAN_CARRIED, and
# for a repository with no map PLAN_WORKFLOW, PLAN_ENTRY or PLAN_NOTICE. Every
# question it can't answer resolves to local, which runs the map and reports
# the cause there; only a koto read that fails is exit 2.
plan_decide() {
    local rc dirty map_entry err classes risky planner started untwinned
    PLAN_STARTED="[]"
    PLAN_CARRIED="[]"
    PLAN_PLACEMENTS="[]"
    koto context exists "$SESSION" "$ZERO_KEY"
    rc=$?
    case "$rc" in
        0) PLAN_ZERO=1 ;;
        1) PLAN_ZERO=0 ;;
        *) die "koto context exists $SESSION $ZERO_KEY exited $rc" ;;
    esac
    if [ -n "$SHARED_BRANCH" ]; then
        plan_local "a step on the shared branch $SHARED_BRANCH verifies locally: its pull request is /execute's, and this run never reaches ci_monitor to re-check a twin"
        return 0
    fi
    koto context exists "$SESSION" "$GONE_KEY"
    rc=$?
    case "$rc" in
        0)
            plan_local "a hosted twin left the default branch's map while this run waited at ci_monitor ($GONE_KEY), so it verifies locally from here"
            return 0
            ;;
        1) ;;
        *) die "koto context exists $SESSION $GONE_KEY exited $rc" ;;
    esac
    dirty=$(git -C "$ROOT" status --porcelain --untracked-files=no) \
        || { plan_local "the working tree's status could not be read"; return 0; }
    if [ -n "$dirty" ]; then
        plan_local "tracked files have uncommitted changes"
        return 0
    fi
    map_entry=$(git -C "$ROOT" ls-tree "$MB" -- "$MAP_PATH") \
        || { plan_local "$MAP_PATH could not be listed at the merge-base $MB"; return 0; }
    if [ -z "$map_entry" ]; then
        plan_nomap "no $MAP_PATH at the merge-base $MB"
        return 0
    fi
    MAP_JSON=$(git -C "$ROOT" show "$MB:$MAP_PATH") \
        || { plan_local "$MAP_PATH could not be read at $MB"; return 0; }
    CHANGED=$(git -C "$ROOT" diff --name-only -z "$MB..HEAD" | jq -Rs 'split("\u0000") | map(select(length > 0))') \
        || { plan_local "the changed paths could not be listed"; return 0; }
    if ! printf '%s' "$MAP_JSON" | jq -se 'length == 1' >/dev/null; then
        plan_local "$MAP_PATH at $MB is not one valid JSON value"
        return 0
    fi
    SELECTION=$(verification_map_select "$MAP_JSON" "$CHANGED") \
        || { plan_local "the selection program failed"; return 0; }
    err=$(printf '%s' "$SELECTION" | jq -r '.error // empty')
    if [ -n "$err" ]; then
        plan_local "the map at the merge-base does not parse: $err"
        return 0
    fi
    if [ "$(printf '%s' "$SELECTION" | jq '.invocations | length')" -eq 0 ]; then
        plan_nomap "the map selects nothing for this change"
        return 0
    fi
    if [ -n "$(printf '%s' "$SELECTION" | jq -r '.attended | join(", ")')" ]; then
        plan_local "a selected command is marked unattended: false"
        return 0
    fi
    if [ "$PLAN_ZERO" -eq 1 ]; then
        plan_local "the head got no hosted checks after the start window ($ZERO_KEY), so the commands the map selects run here"
        return 0
    fi

    # The path classes, both sides of a rename: a path in the ci, security,
    # template or engine class can change what CI itself runs, or what decides
    # this run's route. The repository's own rules file, as committed at the
    # merge-base, adds its classes (shirabe's engine class lives there), so a
    # branch that edits it is still routed by the rules it started from. One
    # that can't be read, or that review-level.sh refuses, resolves local.
    local rules="" present
    present=$(git -C "$ROOT" ls-tree --name-only "$MB" -- "$PLAN_LOCAL_RULES") \
        || { plan_local "could not list $PLAN_LOCAL_RULES at the merge-base $MB"; return 0; }
    if [ -n "$present" ]; then
        rules=$(mktemp "${TMPDIR:-/tmp}/run-verification-rules.XXXXXX") \
            || { plan_local "could not create a temporary file for $PLAN_LOCAL_RULES"; return 0; }
        if ! git -C "$ROOT" show "$MB:$PLAN_LOCAL_RULES" > "$rules"; then
            rm -f "$rules"
            plan_local "could not read $PLAN_LOCAL_RULES at the merge-base $MB"
            return 0
        fi
    fi
    classes=$(set -o pipefail; git -C "$ROOT" diff --name-only --no-renames -z "$MB..HEAD" \
        | xargs -0 "$HERE/review-level.sh" classify ${rules:+--local "$rules"})
    rc=$?
    [ -z "$rules" ] || rm -f "$rules"
    [ "$rc" -eq 0 ] || { plan_local "review-level.sh classify could not classify the changed paths"; return 0; }
    risky=$(printf '%s\n' "$classes" | awk -F'\t' -v risk="$PLAN_RISKY_CLASSES" '
        BEGIN { n = split(risk, r, " "); for (i = 1; i <= n; i++) want[r[i]] = 1 }
        NF >= 2 {
            m = split($2, c, ","); hit = ""
            for (i = 1; i <= m; i++) if (c[i] in want) hit = hit (hit == "" ? "" : ",") c[i]
            if (hit != "") { count++; if (count <= 5) list = list (list == "" ? "" : ", ") $1 " (" hit ")" }
        }
        END { if (count > 5) list = list " and " (count - 5) " more"; print list }')
    if [ -n "$risky" ]; then
        plan_local "the change touches a path in the ci, security, template or engine class: $risky"
        return 0
    fi
    planner=$(set -o pipefail; git -C "$ROOT" diff --name-only --no-renames -z "$MB..HEAD" | jq -Rrs --arg p "$PLAN_PLANNER_PREFIX" '
        split("\u0000") | map(select(startswith($p))) as $hit
        | if ($hit | length) == 0 then "" else ($hit[:5] | join(", ")) + (if ($hit | length) > 5 then " and \(($hit | length) - 5) more" else "" end) end') \
        || { plan_local "the changed paths could not be listed"; return 0; }
    if [ -n "$planner" ]; then
        plan_local "the change touches the hosted gate's own scripts under $PLAN_PLANNER_PREFIX, which its job runs from the branch: $planner"
        return 0
    fi

    INVOCATIONS=$(printf '%s' "$SELECTION" | jq -c '.invocations') \
        || { plan_local "the selection could not be read"; return 0; }
    carry
    PLAN_STARTED=$(printf '%s' "$INVOCATIONS" | jq -c '[.[] | select(.carried == null) | {check, id, hosted}]') \
        || { plan_local "the started commands could not be read"; return 0; }
    PLAN_CARRIED=$(printf '%s' "$INVOCATIONS" | jq -c '[.[] | select(.carried != null) | {check, carried_from: .carried.carried_from}]') \
        || PLAN_CARRIED="[]"
    started=$(printf '%s' "$PLAN_STARTED" | jq 'length')
    if [ "$started" -eq 0 ]; then
        plan_local "every selected check is carried from the run this round follows, so nothing would start"
        return 0
    fi
    # Each started command's place: local_only, a unit, or hosted on a
    # declared or an inferred twin.
    if ! plan_place; then
        plan_local "$PLACE_WHY"
        return 0
    fi
    # A declared twin the head doesn't have runs nothing on the pull request,
    # and running the command here instead would hide a map that names a job
    # CI no longer has: the run holds until the map or the workflows agree.
    if [ -n "$PLAN_HELD" ]; then
        PLAN_RES=held
        PLAN_REASON="a declared twin is not at the head: $PLAN_HELD"
        return 0
    fi
    untwinned=$(jq -r '[.[] | select(.place == "local_only") | .check] | join(", ")' <<<"$PLAN_PLACEMENTS")
    if [ "$(jq '[.[] | select(.place != "local_only")] | length' <<<"$PLAN_PLACEMENTS")" -eq 0 ]; then
        plan_local "no hosted twin, declared or inferred, for: $untwinned"
        return 0
    fi
    PLAN_RES=hosted-ci
    if [ -n "$untwinned" ]; then
        PLAN_REASON="hosted jobs run $(jq '[.[] | select(.place != "local_only")] | length' <<<"$PLAN_PLACEMENTS") of $started started commands; the local-only ones run here: $untwinned"
    else
        PLAN_REASON=$HOSTED_REASON
    fi
}

if [ "$MODE" = --plan ]; then
    command -v koto >/dev/null 2>&1 || {
        echo "local: koto is not on PATH, so no resolution can be recorded"
        exit 1
    }
    # An earlier visit's record goes first, so a plan stopped before it writes
    # (exit 2, routed to local) never leaves a hosted resolution behind for
    # --resolved and --twins to read.
    koto context exists "$SESSION" "$PLAN_KEY"
    rc=$?
    case "$rc" in
        0) koto context remove "$SESSION" "$PLAN_KEY" >/dev/null || die "could not remove the earlier $PLAN_KEY of $SESSION" ;;
        1) ;;
        *) die "koto context exists $SESSION $PLAN_KEY exited $rc" ;;
    esac
    PLAN_RES=local
    PLAN_REASON=""
    PLAN_ZERO=0
    PLAN_WORKFLOW=""
    PLAN_ENTRY=null
    PLAN_NOTICE=""
    plan_decide
    PLAN_TMP=$(mktemp "${TMPDIR:-/tmp}/run-verification-plan.XXXXXX") || die "could not create a temporary file"
    trap 'rm -f "$PLAN_TMP"' EXIT
    # The fields a repository with no map adds appear only when set, so a
    # record with a map reads as it always has.
    jq -n --arg schema "$PLAN_SCHEMA" --arg head "$HEAD_SHA" --arg mb "$MB" --arg res "$PLAN_RES" \
        --arg reason "$PLAN_REASON" --argjson started "$PLAN_STARTED" --argjson carried "$PLAN_CARRIED" \
        --arg at "$(now_iso)" --arg workflow "$PLAN_WORKFLOW" --argjson entry "$PLAN_ENTRY" \
        --arg notice "$PLAN_NOTICE" --argjson zero "$PLAN_ZERO" --argjson placements "$PLAN_PLACEMENTS" \
        '{schema: $schema, head: $head, merge_base: $mb, resolution: $res, reason: $reason,
          started: $started, carried: $carried, decided_at: $at}
         + (if ($placements | length) > 0 then {placements: $placements} else {} end)
         + (if $workflow != "" then {workflow: $workflow} else {} end)
         + (if $entry != null then {entry_point: $entry} else {} end)
         + (if $notice != "" then {notice: $notice} else {} end)
         + (if $zero == 1 then {zero_checks: true} else {} end)' > "$PLAN_TMP" \
        || die "could not build the $PLAN_KEY record"
    koto context add "$SESSION" "$PLAN_KEY" --from-file "$PLAN_TMP" >/dev/null \
        || die "could not write $PLAN_KEY for session $SESSION"
    plan_log_append plan "$(cat "$PLAN_TMP")"
    printf '%s: %s\n' "$PLAN_RES" "$PLAN_REASON"
    # The placement list, one line a command, after the resolution line.
    jq -r '.[] | "  \(.check): \(.place)\(if .job != null then " \(.job)" else "" end) (\(.reason))"' <<<"$PLAN_PLACEMENTS"
    case "$PLAN_RES" in
        hosted-ci)
            # The exit says whether anything runs here: 1 sends the
            # local-only commands to verification, alone.
            [ "$(jq '[.[] | select(.place == "local_only")] | length' <<<"$PLAN_PLACEMENTS")" -eq 0 ] && exit 0
            exit 1
            ;;
        none)
            # Said when the plan runs, before anything else: the one case in
            # which nothing verifies the change.
            printf '%s\n' "$PLAN_NOTICE"
            printf '%s\n' "$PLAN_NOTICE" >&2
            exit 3
            ;;
        held)
            # No edge routes 5 but a blocked submission: the run holds here.
            printf '%s\n' "$PLAN_REASON" >&2
            exit 5
            ;;
    esac
    exit 1
fi

# plan_hosted: true when this run's recorded resolution is hosted-ci and no
# twin has gone since. Dies (exit 2) when koto can't answer.
plan_hosted() {
    local rc res
    command -v koto >/dev/null || die "koto is not on PATH"
    ctx_read "$PLAN_KEY" || die "could not read $PLAN_KEY for session $SESSION"
    [ "$CTX_PRESENT" -eq 1 ] || return 1
    res=$(printf '%s' "$CTX_VALUE" | jq -r 'if type == "object" and (.resolution | type) == "string" then .resolution else "" end') \
        || res=""
    [ "$res" = hosted-ci ] || return 1
    koto context exists "$SESSION" "$GONE_KEY"
    rc=$?
    case "$rc" in
        0) return 1 ;;
        1) return 0 ;;
        *) die "koto context exists $SESSION $GONE_KEY exited $rc" ;;
    esac
}

if [ "$MODE" = --resolved ]; then
    # plan_hosted read the record in this shell (and died on a koto failure),
    # so CTX_PRESENT and CTX_VALUE are its read when it returns 1.
    if plan_hosted; then
        # A hosted plan that placed a command local_only ran it here, in
        # verification: the run verified locally as well, so its body reads
        # as a local run's.
        if [ "$(printf '%s' "$CTX_VALUE" | jq '[.placements // [] | .[]? | select(.place == "local_only")] | length')" = 0 ]; then
            echo hosted-ci
        else
            echo local
        fi
    elif ctx_malformed; then
        die "$PLAN_KEY for session $SESSION is not one JSON object"
    elif [ "$CTX_PRESENT" -eq 1 ] \
        && [ "$(printf '%s' "$CTX_VALUE" | jq -R -s -r '(try fromjson catch null) | if type == "object" then .resolution // "" else "" end')" = none ]; then
        echo none
    else
        echo local
    fi
    exit 0
fi

# --deferral: the reason verification_deferred records for an auto run, from
# the plan's record (see the header). Exit 0 hosted twins, 4 hosted CI with no
# map, 3 none, 1 no hosted or none record, which it then writes as hosted CI
# with UNDECIDED_REASON, 2 koto could not answer.
if [ "$MODE" = --deferral ]; then
    # Read in this shell, never in a command substitution: a die there would
    # end only the subshell, and a koto failure would read as no record and
    # be written over.
    command -v koto >/dev/null || die "koto is not on PATH"
    ctx_read "$PLAN_KEY" || die "could not read $PLAN_KEY for session $SESSION"
    # A broken record is never written over as undecided: that would hide it.
    ctx_malformed && die "$PLAN_KEY for session $SESSION is not one JSON object; nothing was written"
    RES=""
    REASON_NOW=""
    if [ "$CTX_PRESENT" -eq 1 ]; then
        RES=$(printf '%s' "$CTX_VALUE" | jq -R -s -r '(try fromjson catch null) | if type == "object" and (.resolution | type) == "string" then .resolution else "" end')
        REASON_NOW=$(printf '%s' "$CTX_VALUE" | jq -R -s -r '(try fromjson catch null) | if type == "object" and (.reason | type) == "string" then .reason else "" end')
    fi
    case "$RES" in
        hosted-ci)
            echo "hosted-ci: $REASON_NOW"
            [ "$REASON_NOW" = "$NOMAP_HOSTED_REASON" ] && exit 4
            [ "$REASON_NOW" = "$UNDECIDED_REASON" ] && exit 1
            exit 0
            ;;
        none)
            echo "none: $REASON_NOW"
            exit 3
            ;;
    esac
    # The plan stopped before it recorded a hosted or none resolution (exit 2,
    # or koto killed it, -1), so it never said what verifies this run. It
    # defers like any other doubt: the record says hosted CI, so --resolved,
    # the deferral record gate and the zero-checks edge read it as they read a
    # hosted plan, and a head that then gets no checks comes back to plan.
    DEF_TMP=$(mktemp "${TMPDIR:-/tmp}/run-verification-plan.XXXXXX") || die "could not create a temporary file"
    trap 'rm -f "$DEF_TMP"' EXIT
    jq -n --arg schema "$PLAN_SCHEMA" --arg head "$HEAD_SHA" --arg mb "$MB" --arg reason "$UNDECIDED_REASON" \
        --arg was "$RES" --arg at "$(now_iso)" \
        '{schema: $schema, head: $head, merge_base: $mb, resolution: "hosted-ci", reason: $reason,
          started: [], carried: [], decided_at: $at, undecided: true}
         + (if $was != "" then {replaced: $was} else {} end)' > "$DEF_TMP" \
        || die "could not build the $PLAN_KEY record"
    koto context add "$SESSION" "$PLAN_KEY" --from-file "$DEF_TMP" >/dev/null \
        || die "could not write $PLAN_KEY for session $SESSION"
    plan_log_append plan "$(cat "$DEF_TMP")"
    echo "hosted-ci: $UNDECIDED_REASON"
    exit 1
fi

# --zero-checks: ci_monitor's zero-checks edge (see the header). Exit 3 sends
# the run back to verification_plan, 5 lets it past ci_monitor with nothing
# hosted to wait on, and 0 is every other answer, a failed read included, so
# the edges the agent submits on stay open.
if [ "$MODE" = --zero-checks ]; then
    case "$ZERO_WINDOW" in
        ''|*[!0-9]*) die "SHIRABE_ZERO_CHECKS_WINDOW [$ZERO_WINDOW] is not a number of seconds" ;;
    esac
    command -v koto >/dev/null || { echo "run-verification: koto is not on PATH" >&2; exit 0; }
    ctx_read "$PLAN_KEY" || { echo "run-verification: could not read $PLAN_KEY" >&2; exit 0; }
    if ctx_malformed; then
        echo "run-verification: $PLAN_KEY is not one JSON object, so the zero-checks edge does not route" >&2
        exit 0
    fi
    RES=$(printf '%s' "$CTX_VALUE" | jq -R -s -r '(try fromjson catch null) | if type == "object" and (.resolution | type) == "string" then .resolution else "" end')
    ENTRY=$(printf '%s' "$CTX_VALUE" | jq -R -s -r '(try fromjson catch null) | if type == "object" and (.entry_point | type) == "object" then "yes" else "" end')
    koto context exists "$SESSION" "$ZERO_KEY"
    rc=$?
    case "$rc" in
        0) ZERO_SET=1 ;;
        1) ZERO_SET=0 ;;
        *) echo "run-verification: koto context exists $SESSION $ZERO_KEY exited $rc" >&2; exit 0 ;;
    esac
    ROUTE=0
    if [ "$RES" = hosted-ci ] && [ "$ZERO_SET" -eq 0 ]; then
        ROUTE=3
    elif [ "$RES" = none ]; then
        ROUTE=5
    elif [ "$RES" = local ] && { [ "$ZERO_SET" -eq 1 ] || [ -n "$ENTRY" ]; }; then
        ROUTE=5
    fi
    # Nothing to route on: no read of the checks at all.
    [ "$ROUTE" -ne 0 ] || exit 0
    BRANCH=$(git -C "$ROOT" rev-parse --abbrev-ref HEAD) || exit 0
    PR=$(gh pr list --head "$BRANCH" --json number --jq '.[0].number // empty') || exit 0
    [ -n "$PR" ] || exit 0
    ZC_TMP=$(mktemp -d "${TMPDIR:-/tmp}/run-verification-zero.XXXXXX") || exit 0
    trap 'rm -rf "$ZC_TMP"' EXIT
    # gh answers an empty rollup with a `no checks reported` error, not `[]`;
    # an empty list is read the same way (ci-none-declared.sh reads it so too).
    if "$HERE/pr-checks.sh" "$PR" --json bucket </dev/null >"$ZC_TMP/checks" 2>"$ZC_TMP/err"; then
        COUNT=$(jq -R -s -r '(try fromjson catch null) | if type == "array" then length else "" end' "$ZC_TMP/checks")
    elif grep -q 'no checks reported' "$ZC_TMP/err"; then
        COUNT=0
    else
        echo "run-verification: could not read the checks of #$PR: $(head -n 1 "$ZC_TMP/err")" >&2
        exit 0
    fi
    case "$COUNT" in
        0) ;;
        ''|*[!0-9]*) echo "run-verification: the checks of #$PR did not read as a list" >&2; exit 0 ;;
        *) exit 0 ;;
    esac
    # The start window runs from the first read that found no checks at this
    # head: GitHub creates the check suites a little after a push.
    NOW=$(date +%s)
    ctx_read "$ZERO_SEEN_KEY" || { echo "run-verification: could not read $ZERO_SEEN_KEY" >&2; exit 0; }
    ctx_malformed && echo "run-verification: $ZERO_SEEN_KEY is not one JSON object; it is recorded again" >&2
    SEEN_AT=$(printf '%s' "$CTX_VALUE" | jq -R -s -r --arg h "$HEAD_SHA" \
        '(try fromjson catch null) | if type == "object" and .head == $h and (.at | type) == "number" then .at else "" end')
    if [ -z "$SEEN_AT" ]; then
        jq -n --arg h "$HEAD_SHA" --argjson at "$NOW" '{head: $h, at: $at}' > "$ZC_TMP/seen" \
            && koto context add "$SESSION" "$ZERO_SEEN_KEY" --from-file "$ZC_TMP/seen" >/dev/null \
            || echo "run-verification: could not record $ZERO_SEEN_KEY" >&2
        echo "no checks yet on $HEAD_SHA; the start window of ${ZERO_WINDOW}s runs from now"
        exit 0
    fi
    if [ $((NOW - SEEN_AT)) -lt "$ZERO_WINDOW" ]; then
        echo "no checks yet on $HEAD_SHA, $((NOW - SEEN_AT))s into the start window of ${ZERO_WINDOW}s"
        exit 0
    fi
    echo "no hosted checks on $HEAD_SHA after the start window of ${ZERO_WINDOW}s (resolution $RES)"
    exit "$ROUTE"
fi

if [ "$MODE" = --twins ]; then
    plan_hosted || exit 0
    # A hosted record that started no command has no twin to lose: the
    # no-map hosted case (a pull-request workflow reaches the change) and an
    # undecided plan both record started: []. Reading the default branch's
    # map here would find none in a repository without one and send the run
    # back to local verification, which is the route those records exist to
    # avoid.
    N_STARTED=$(printf '%s' "$CTX_VALUE" | jq -r '.started // [] | length') \
        || die "could not read the started commands from $PLAN_KEY"
    [ "$N_STARTED" -gt 0 ] || exit 0
    # The current default branch, fetched first when it is a remote-tracking
    # ref, so a twin removed on the remote since the run began is seen.
    case "$BASE_RESOLVED" in
        origin/*)
            git -C "$ROOT" fetch --quiet origin "${BASE_RESOLVED#origin/}" \
                || die "could not fetch ${BASE_RESOLVED#origin/} from origin"
            ;;
    esac
    CUR_ENTRY=$(git -C "$ROOT" ls-tree "$BASE_RESOLVED" -- "$MAP_PATH") \
        || die "could not list $MAP_PATH at $BASE_RESOLVED"
    if [ -z "$CUR_ENTRY" ]; then
        echo "run-verification: twins: $BASE_RESOLVED has no $MAP_PATH, so no hosted twin of this run's commands is left" >&2
        exit 1
    fi
    CUR_MAP=$(git -C "$ROOT" show "$BASE_RESOLVED:$MAP_PATH") || die "could not read $MAP_PATH at $BASE_RESOLVED"
    if ! CUR_MAP=$(printf '%s' "$CUR_MAP" | jq -ce 'if type == "object" and (.commands | type) == "object" then . else error("no commands object") end'); then
        echo "run-verification: twins: $MAP_PATH at $BASE_RESOLVED is not a map with a commands object, so no twin can be confirmed" >&2
        exit 1
    fi
    # Each started command keeps at least one of the twins it resolved with:
    # the same workflow, job and runs on the same row, and the workflow file
    # still on the default branch.
    GONE=""
    # A record with placements: a local_only command ran here and has no twin
    # to lose, and an inferred twin is re-read from the default branch's
    # workflows below; only a declared twin is read from the map here.
    PLACED=$(printf '%s' "$CTX_VALUE" | jq -c '.placements // [] | if type == "array" then . else [] end') \
        || die "could not read the placements from $PLAN_KEY"
    STARTED=$(printf '%s' "$CTX_VALUE" | jq -c --argjson placed "$PLACED" '.started // [] | .[]
        | . as $s | select(all($placed[]; .check != $s.check or .twin == "declared"))') \
        || die "could not read the started commands from $PLAN_KEY"
    while IFS= read -r inv; do
        [ -n "$inv" ] || continue
        check=$(printf '%s' "$inv" | jq -r '.check')
        kept=$(printf '%s' "$CUR_MAP" | jq -c --argjson inv "$inv" \
            '[(.commands[$inv.id].hosted // []) as $cur | $inv.hosted[] | select(. as $t | $cur | index([$t]) != null)]')
        ok=0
        while IFS= read -r wf; do
            [ -n "$wf" ] || continue
            if [ -n "$(git -C "$ROOT" ls-tree "$BASE_RESOLVED" -- "$wf")" ]; then
                ok=1
                break
            fi
        done <<EOF
$(printf '%s' "$kept" | jq -r '.[].workflow')
EOF
        [ "$ok" -eq 1 ] || GONE="$GONE${GONE:+, }$check"
    done <<EOF
$STARTED
EOF
    # Each inferred twin: a pull-request job on the default branch still runs
    # every argv it was placed on. A lookup that can't be made confirms none.
    TARGETS=$(jq -c '[.[] | select(.twin == "inferred" and .place != "local_only")
        | {key: .check, argvs: (.argvs // [])}]' <<<"$PLACED") || die "could not read the inferred twins from $PLAN_KEY"
    if [ "$(jq 'length' <<<"$TARGETS")" -gt 0 ]; then
        CHANGED=$(git -C "$ROOT" diff --name-only -z "$MB..HEAD" | jq -Rs 'split("\u0000") | map(select(length > 0))') \
            || die "could not list the changed paths"
        if place_lookup "$BASE_RESOLVED" "$CUR_MAP" "$TARGETS" "$CHANGED"; then
            LOST=$(jq -r '[.[] | select((.jobs | length) == 0 or (.missing | length) > 0) | .key] | join(", ")' <<<"$PLACE_FOUND")
            [ -z "$LOST" ] || GONE="$GONE${GONE:+, }$LOST"
        else
            echo "run-verification: twins: $PLACE_WHY" >&2
            GONE="$GONE${GONE:+, }$(jq -r '[.[].key] | join(", ")' <<<"$TARGETS")"
        fi
    fi
    if [ -n "$GONE" ]; then
        echo "run-verification: twins: the default branch ($BASE_RESOLVED) no longer has a hosted twin this run resolved with for: $GONE; the run goes back to local verification" >&2
        exit 1
    fi
    exit 0
fi

# --- --relevant -------------------------------------------------------------------------
#
# ci_monitor's relevant set (see the header). Never a selection of its own:
# the twins come from verification-lib.sh's selection, as --start's and
# --plan's do.

# rel_off <reason>: the filter is off for this read, and ci_monitor waits on
# every check.
rel_off() {
    echo "run-verification: relevant: $1, so ci_monitor waits on every check" >&2
    echo off
    exit 0
}

# The map's always_required, checked entry by entry: {workflow, job} each, or
# an error naming what is wrong.
REL_ALWAYS_JQ='
    if (.always_required | type) != "array" then error("always_required is not an array")
    else .always_required[]
      | if type != "object" or (.workflow | type) != "string" or (.job | type) != "string"
           or .workflow == "" or .job == ""
          then error("an always_required entry is not an object with non-empty string workflow and job")
        elif (.workflow | startswith(".github/workflows/") and (split("/") | all(. != ".." and . != "." and . != ""))) | not
          then error("always_required names a workflow outside .github/workflows/: \(.workflow)")
        elif (.workflow + .job) | test("[\\t\\n\\r]")
          then error("an always_required entry carries a tab or a line break")
        else {workflow, job} end
    end'

# rel_set <map json> <1 when always_required must be there, else 0>: sets
# REL_SET, a JSON array of {workflow, job}: the twins of the commands the
# selection picks for CHANGED, plus always_required. Returns 1, the reason in
# REL_WHY, when the map can't give one.
rel_set() {
    local sel err always twins
    REL_SET="[]"
    REL_WHY=""
    if ! printf '%s' "$1" | jq -se 'length == 1' >/dev/null; then
        REL_WHY="it is not one valid JSON value"
        return 1
    fi
    if ! printf '%s' "$1" | jq -e 'type == "object" and has("always_required")' >/dev/null; then
        if [ "$2" -eq 1 ]; then
            REL_WHY="it has no always_required"
            return 1
        fi
        always="[]"
    else
        always=$(printf '%s' "$1" | jq -c "[$REL_ALWAYS_JQ]") || { REL_WHY="its always_required is malformed"; return 1; }
    fi
    sel=$(verification_map_select "$1" "$CHANGED") \
        || { REL_WHY="the selection program failed"; return 1; }
    err=$(printf '%s' "$sel" | jq -r '.error // empty')
    if [ -n "$err" ]; then
        REL_WHY="it does not parse: $err"
        return 1
    fi
    twins=$(printf '%s' "$sel" | jq -c '[.invocations[].hosted[] | {workflow, job}
        | select((.workflow + .job) | test("[\\t\\n\\r]") | not)]') \
        || { REL_WHY="its twins could not be read"; return 1; }
    REL_SET=$(jq -cn --argjson a "$always" --argjson t "$twins" '$a + $t | unique') \
        || { REL_WHY="the set could not be built"; return 1; }
}

# wf_display <ref> <workflow file>: the workflow's display name at <ref>, the
# name gh reports a check's workflow by: its top-level `name:`, unquoted, or
# its path when it has none. Returns 1 when the file isn't at <ref>, or its
# name holds a tab.
wf_display() {
    local entry body name
    entry=$(git -C "$ROOT" ls-tree "$1" -- "$2") || return 1
    [ -n "$entry" ] || return 1
    body=$(git -C "$ROOT" show "$1:$2") || return 1
    name=$(awk -v q="'" '
        /^name:/ {
            v = $0; sub(/^name:[ \t]*/, "", v); c = substr(v, 1, 1)
            if (c == "\"" || c == q) { v = substr(v, 2); i = index(v, c); if (i) v = substr(v, 1, i - 1) }
            else { sub(/[ \t]+#.*$/, "", v); sub(/[ \t]+$/, "", v) }
            print v; exit
        }' <<<"$body")
    [ -n "$name" ] || name=$2
    case "$name" in *"	"*) return 1 ;; esac
    printf '%s\n' "$name"
}

if [ "$MODE" = --relevant ]; then
    command -v koto >/dev/null || die "koto is not on PATH, so the relevant set can't be recorded"
    MB_ENTRY=$(git -C "$ROOT" ls-tree "$MB" -- "$MAP_PATH") || die "could not list $MAP_PATH at $MB"
    [ -n "$MB_ENTRY" ] || rel_off "no $MAP_PATH at the merge-base $MB"
    MB_MAP=$(git -C "$ROOT" show "$MB:$MAP_PATH") || die "could not read $MAP_PATH at $MB"
    CHANGED=$(git -C "$ROOT" diff --name-only -z "$MB..HEAD" | jq -Rs 'split("\u0000") | map(select(length > 0))') \
        || die "could not list the changed paths"
    rel_set "$MB_MAP" 1 || rel_off "$MAP_PATH at the merge-base $MB: $REL_WHY"
    MB_SET=$REL_SET

    # The current default branch, fetched first as --twins does, so an entry
    # added there since the run began is waited on too.
    case "$BASE_RESOLVED" in
        origin/*)
            git -C "$ROOT" fetch --quiet origin "${BASE_RESOLVED#origin/}" \
                || die "could not fetch ${BASE_RESOLVED#origin/} from origin"
            ;;
    esac
    CUR_SET="[]"
    CUR_ENTRY=$(git -C "$ROOT" ls-tree "$BASE_RESOLVED" -- "$MAP_PATH") \
        || die "could not list $MAP_PATH at $BASE_RESOLVED"
    if [ -z "$CUR_ENTRY" ]; then
        echo "run-verification: relevant: $BASE_RESOLVED has no $MAP_PATH, so the merge-base's set stands alone" >&2
    else
        CUR_MAP=$(git -C "$ROOT" show "$BASE_RESOLVED:$MAP_PATH") || die "could not read $MAP_PATH at $BASE_RESOLVED"
        if rel_set "$CUR_MAP" 0; then
            CUR_SET=$REL_SET
        else
            echo "run-verification: relevant: $MAP_PATH at $BASE_RESOLVED: $REL_WHY, so it adds nothing to the merge-base's set" >&2
        fi
    fi
    # An inferred twin the plan placed a command on: its job id is not the
    # check's name (a job's `name:` or matrix renames the check), so every
    # check of its workflow is waited on.
    INFERRED="[]"
    ctx_read "$PLAN_KEY" || die "could not read $PLAN_KEY for session $SESSION"
    if [ "$CTX_PRESENT" -eq 1 ]; then
        INFERRED=$(printf '%s' "$CTX_VALUE" | jq -c --arg every "$REL_EVERY_JOB" '
            [(.placements // []) | if type == "array" then .[] else empty end
             | select(.twin == "inferred" and .place != "local_only" and (.job | type) == "string")
             | .job | capture("^(?<workflow>\\.github/workflows/[^/\\t\\n\\r]+)/") | {workflow, job: $every}] | unique' 2>/dev/null) \
            || INFERRED="[]"
    fi
    UNION=$(jq -cn --argjson a "$MB_SET" --argjson b "$CUR_SET" --argjson c "$INFERRED" '$a + $b + $c | unique') \
        || die "could not join the two reads"
    [ "$(jq 'length' <<<"$UNION")" -gt 0 ] \
        || rel_off "the relevant set is empty: no selected command has a hosted twin, and always_required is empty"

    REL_TMP=$(mktemp "${TMPDIR:-/tmp}/run-verification-relevant.XXXXXX") || die "could not create a temporary file"
    trap 'rm -f "$REL_TMP" "$REL_TMP.lines"' EXIT
    : > "$REL_TMP.lines"
    while IFS=$'\t' read -r wf job; do
        [ -n "$wf" ] || continue
        found=0
        for ref in HEAD "$MB" "$BASE_RESOLVED"; do
            if name=$(wf_display "$ref" "$wf"); then
                printf '%s\t%s\t%s\n' "$wf" "$job" "$name" >> "$REL_TMP.lines"
                found=1
            fi
        done
        if [ "$found" -eq 0 ]; then
            echo "run-verification: relevant: $wf is at none of HEAD, the merge-base and $BASE_RESOLVED; its check is matched by its path" >&2
            printf '%s\t%s\t%s\n' "$wf" "$job" "$wf" >> "$REL_TMP.lines"
        fi
    done <<EOF
$(jq -r '.[] | [.workflow, .job] | @tsv' <<<"$UNION")
EOF
    # A workflow the change edits: every check of it, under its display name
    # at HEAD, which is the file the pull request's run reads. Only a file
    # GitHub runs (directly under .github/workflows/, .yml or .yaml) and only
    # one still at HEAD; a deleted workflow has nothing left to run.
    while IFS= read -r wf; do
        [ -n "$wf" ] || continue
        name=$(wf_display HEAD "$wf") || continue
        printf '%s\t%s\t%s\n' "$wf" "$REL_EVERY_JOB" "$name" >> "$REL_TMP.lines"
    done <<EOF
$(jq -r '.[] | select(test("^\\.github/workflows/[^/\\t\\n\\r]+\\.ya?ml$"))' <<<"$CHANGED")
EOF
    LC_ALL=C sort -u "$REL_TMP.lines" > "$REL_TMP" || die "could not sort the relevant set"
    koto context add "$SESSION" "$REL_KEY" --from-file "$REL_TMP" >/dev/null \
        || die "could not write $REL_KEY for session $SESSION"
    cat "$REL_TMP"
    exit 0
fi

# --- --start -----------------------------------------------------------------------------

# 0. A hosted-of-record key from another head is no record for this one.
#    Removed before anything else, so a result reused below, or one that then
#    passes, never meets a record the head it is for didn't take.
drop_stale_record() {
    local rc key head
    command -v koto >/dev/null 2>&1 || return 0
    koto context exists "$SESSION" hosted_of_record
    rc=$?
    case "$rc" in
        0) ;;
        1) return 0 ;;
        *) die "koto context exists $SESSION hosted_of_record exited $rc" ;;
    esac
    key=$(koto context get "$SESSION" hosted_of_record) \
        || die "could not read the hosted_of_record key of $SESSION"
    # A key that doesn't parse names no head, so it is stale too; jq's
    # message stays on stderr.
    head=$(printf '%s' "$key" | jq -r 'if type == "object" and (.head | type) == "string" then .head else "" end') || head=""
    [ "$head" = "$HEAD_SHA" ] && return 0
    koto context remove "$SESSION" hosted_of_record \
        || die "could not remove the hosted_of_record key of $SESSION, recorded for [$head], not $HEAD_SHA"
    echo "run-verification: removed the hosted_of_record key recorded for [$head]; this head is $HEAD_SHA" >&2
}
drop_stale_record

(umask 077 && mkdir -p "$HEAD_DIR") || die "could not create $HEAD_DIR"
touch "$HEAD_DIR"
prune

# 0. A re-run request, read before the reuse check below so an archived
#    result is not reused.
consume_request

# 1. A result for this head and merge-base stands, except a dirty-tree one,
#    which the next start re-checks once the tree is clean.
if [ -f "$RESULT" ]; then
    if jq -e --arg mb "$MB" '.merge_base == $mb and .status != "dirty-tree"' "$RESULT" >/dev/null; then
        start_settled
    fi
    # Another process's lock, not one this process holds: consume_request
    # releases its hold, but a lock naming this pid must never stop the start.
    lock_other "$HEAD_DIR/lock" && start_settled
    rm -f "$RESULT"
fi

# 2. The paths selected on and the code tested must be the same commit.
DIRTY=$(git -C "$ROOT" status --porcelain --untracked-files=no) \
    || die "could not read the working tree's status"
if [ -n "$DIRTY" ]; then
    settle dirty-tree "tracked files have uncommitted changes: $(head -n 10 <<<"$DIRTY" | cut -c4- | tr '\n' ' ')"
fi

# 3. The map, from the merge-base.
# ls-tree prints nothing for an absent path and exits 0, so absence is read
# from its output and a failure from its status, with git's message intact.
#    With no map, or a map that selects nothing, the repository's own test
#    entry point runs in its place, as a one-command map (start_nomap); only
#    a repository with neither settles no-map.
CHANGED=$(git -C "$ROOT" diff --name-only -z "$MB..HEAD" | jq -Rs 'split("\u0000") | map(select(length > 0))') \
    || die "could not list the changed paths"
start_nomap() {
    nomap_entry_point
    if [ -z "$NOMAP_ENTRY" ]; then
        settle no-map "$1, and no test entry point at the merge-base (a Makefile test target, scripts/test.sh, go.mod, Cargo.toml, or a package.json test script)"
    fi
    MAP_JSON=$(nomap_map "$NOMAP_ENTRY") || die "could not build the entry point's map"
    SELECTION=$(verification_map_select "$MAP_JSON" "$CHANGED") \
        || die "the selection program failed on the entry point's map"
    if [ "$(printf '%s' "$SELECTION" | jq '.invocations | length')" -eq 0 ]; then
        settle no-map "$1, and the change has no paths for the test entry point to run on"
    fi
    echo "run-verification: $1: running the repository's own test entry point, from $NOMAP_ENTRY_FROM: $(printf '%s' "$NOMAP_ENTRY" | jq -r 'join(" ")')" >&2
}
MAP_ENTRY=$(git -C "$ROOT" ls-tree "$MB" -- "$MAP_PATH") \
    || die "could not list $MAP_PATH at $MB"
if [ -z "$MAP_ENTRY" ]; then
    start_nomap "no $MAP_PATH at the merge-base $MB"
else
    MAP_JSON=$(git -C "$ROOT" show "$MB:$MAP_PATH") || die "could not read $MAP_PATH at $MB"
    if ! printf '%s' "$MAP_JSON" | jq -se 'length == 1' >/dev/null; then
        settle bad-map "$MAP_PATH at $MB is not one valid JSON value"
    fi
    SELECTION=$(verification_map_select "$MAP_JSON" "$CHANGED") \
        || die "the selection program failed"
    ERR=$(printf '%s' "$SELECTION" | jq -r '.error // empty')
    [ -z "$ERR" ] || settle bad-map "$ERR"
    if [ "$(printf '%s' "$SELECTION" | jq '.invocations | length')" -eq 0 ]; then
        start_nomap "the map selects nothing for this change"
    fi
fi

# 4. What to run.
ATTENDED=$(printf '%s' "$SELECTION" | jq -r '.attended | join(", ")')
if [ -n "$ATTENDED" ]; then
    settle attended "commands marked unattended: false need a person: $ATTENDED" \
        "$(printf '%s' "$SELECTION" | jq -c '[.invocations[] | select(.unattended == false)
            | {id, check, argv, exit_status: null, duration_secs: 0, timed_out: false, runaway: false,
               not_started: true, pgid: null, log: null, outcome: "failed", suites: null}]')"
fi

# 5b. A fix round's carry (see the header). Sets INVOCATIONS: the selection's
#     invocations, each with `carried` (the record to write in place of a run)
#     or `verify_base` (SHIRABE_VERIFY_BASE for its command) where the carry
#     applies.
INVOCATIONS=$(printf '%s' "$SELECTION" | jq -c '.invocations') || die "could not read the selection"

carry

# 5c. Coverage units (see the header): a plain row whose id is a unit of the
#     map's `coverage` section, not carried, is marked `unit: true`, and the
#     supervisor runs it through the local runner instead of here.
COVERAGE_IDS=$(printf '%s' "$MAP_JSON" | jq -c '[(.coverage // []) | if type == "array" then .[] else empty end
    | objects | .id | strings]' 2>/dev/null) || COVERAGE_IDS='[]'
INVOCATIONS=$(printf '%s' "$INVOCATIONS" | jq -c --argjson units "$COVERAGE_IDS" \
    'map(.id as $i | if .carried == null and .check == $i and ($units | index([$i])) != null
                     then . + {unit: true} else . end)') \
    || die "could not mark the coverage units"

# 5d. Under a hosted plan for this head and merge-base, a command placed on a
#     hosted job runs there and not here: only the local_only ones start (a
#     carried one still writes its record). A plan with no local_only command
#     never sends the run here, so an empty set runs everything, as before.
start_placed() {
    local local_checks kept
    command -v koto >/dev/null 2>&1 || return 0
    plan_hosted || return 0
    local_checks=$(printf '%s' "$CTX_VALUE" | jq -c --arg head "$HEAD_SHA" --arg mb "$MB" '
        if .head == $head and .merge_base == $mb and (.placements | type) == "array"
        then [.placements[] | select(.place == "local_only") | .check] else [] end' 2>/dev/null) \
        || return 0
    [ "$(jq 'length' <<<"$local_checks")" -gt 0 ] || return 0
    kept=$(jq -c --argjson local "$local_checks" \
        '[.[] | select(.carried != null or (.check as $c | $local | index([$c]) != null))]' <<<"$INVOCATIONS") \
        || die "could not apply the plan's placements"
    [ "$(jq '[.[] | select(.carried == null)] | length' <<<"$kept")" -gt 0 ] || return 0
    echo "run-verification: hosted jobs run the rest of the selection; starting only the local-only commands: $(jq -r 'join(", ")' <<<"$local_checks")" >&2
    INVOCATIONS=$kept
}
start_placed

# 5. One supervisor per head. The lock is a symlink whose target is a pid:
#    creating one is atomic. It names the supervisor from the moment it is
#    taken, never this process, so a --start stopped anywhere below (koto
#    kills an action's process group past its limit) leaves no lock that
#    reads as stale while a run is live.
LOCK="$HEAD_DIR/lock"
test_pause lock
lock_other "$LOCK" && start_settled

BUDGET=${SHIRABE_VERIFICATION_BUDGET_SECS:-$BUDGET_SECS}
case "$BUDGET" in ''|*[!0-9]*|0) BUDGET=$BUDGET_SECS ;; esac

# 6. Detach, held. `set -m` gives the background job its own process group,
#    so the group kill koto applies to this action never reaches the
#    supervisor. The supervisor first reads one line from a fifo on its fd 3
#    and runs only on `go`. This process holds the fifo's only write end, so
#    if it stops before the go, the supervisor reads end of file instead,
#    removes the lock if it names it, and exits having run nothing.
HOLD="$HEAD_DIR/hold.$$"
rm -f "$HOLD"
(umask 077 && mkfifo "$HOLD") || die "could not create $HOLD"
# The read-write open first, so neither one-way open after it blocks; then
# only the write end here and the read end the supervisor takes stay open.
if ! { exec 5<>"$HOLD"; } || ! { exec 3>"$HOLD"; } || ! { exec 4<"$HOLD"; }; then
    rm -f "$HOLD"; die "could not open $HOLD"
fi
exec 5<&-
rm -f "$HOLD"
set -m
(
    # KOTO_BACKGROUND_OF is --hold's signal and this action's alone: a
    # command the supervisor runs that calls this script must not wait on it.
    unset KOTO_TICK_SESSION KOTO_BACKGROUND_OF
    # Moved by a bare exec: a redirection on the exec that runs the script
    # leaves bash 3.2's saved copies of fds 3 and 4 open in it, the write end
    # among them, and the supervisor would never read end of file.
    exec 3<&4 4<&-
    exec "$SELF" --supervise "$HEAD_DIR"
) </dev/null >>"$HEAD_DIR/supervisor.log" 2>&1 &
SUP=$!
set +m
exec 4<&-

# held_abort: stop the held supervisor: remove the lock if it names it, then
# close the write end, which the supervisor reads as end of file.
held_abort() {
    [ "$(readlink "$LOCK" 2>/dev/null)" = "$SUP" ] && rm -f "$LOCK"
    exec 3>&-
}

if ! lock_take "$LOCK" "$SUP"; then
    held_abort
    # A live holder is a run for the head; a lock that couldn't be created
    # at all launched nothing, so the count stays.
    [ -n "$LOCK_HOLDER" ] && start_settled
    exit 0
fi

# A supervisor that finished after step 1's check wrote its result before it
# removed its lock, so the check made again under the lock is exact.
if [ -f "$RESULT" ] && jq -e --arg mb "$MB" '.merge_base == $mb and .status != "dirty-tree"' "$RESULT" >/dev/null; then
    held_abort
    start_settled
fi

# This run's attempt folder: the next free number, created here under the
# lock, so two starts can't share one.
if [ -L "$HEAD_DIR/attempts" ]; then
    held_abort; die "$HEAD_DIR/attempts is a symlink"
fi
ATTEMPT=$(next_attempt)
(umask 077 && mkdir -p "$HEAD_DIR/attempts" && mkdir "$HEAD_DIR/attempts/$ATTEMPT") \
    || { held_abort; die "could not create $HEAD_DIR/attempts/$ATTEMPT"; }

# The invocations are the selection's after step 5b, a fix round's carried
# records included.
jq -cn --arg root "$ROOT" --arg head "$HEAD_SHA" --arg mb "$MB" --argjson inv "$INVOCATIONS" --argjson budget "$BUDGET" \
    --argjson attempt "$ATTEMPT" \
    '{root: $root, head: $head, merge_base: $mb, budget_secs: $budget, attempt: $attempt, invocations: $inv}' \
    > "$HEAD_DIR/run.json" \
    || { held_abort; die "could not write run.json"; }

test_pause held
printf 'go\n' >&3 || { held_abort; die "could not release the supervisor"; }
exec 3>&-
# A supervisor is out: the head's launch count (--launch) starts over. Here
# and in start_settled only, so a --start that fails, or one that launches
# nothing a run needed, never resets it.
rm -f "$HEAD_DIR/launches"
test_pause started
exit 0
