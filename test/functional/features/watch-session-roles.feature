Feature: a staged review lists as a pr-reviewer row in niwa sessions
  Each review niwa watch stages is one niwa sessions row, built from its
  staged record: session_role pr-reviewer, with a review object holding the
  request, its URL, the pull request's title, the drafted and head commits,
  whether a draft is on disk and what the review needs. The watch pass writes
  those facts; the listing only reads them, with no koto call and no network
  call. Every other row has session_role none.

  Runs offline: GitHub is a local fake, the pull requests' heads come from
  the local git server's bare repository, and Claude Code is a fake that
  records a running job per launch.

  Guide: docs/guides/program-results.md

  @critical
  Scenario: a finished review reads unavailable with koto-version, and the listing needs neither koto nor GitHub
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title                                         |
      | 7      | 2026-12-01T09:00:00Z | false | \x1b[31mFix\u200b the\u202e \x07widget\x1b[0m |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | url            | https://github.com/acme/widget/pull/7 |
      | title          | Fix the widget                        |
      | state          | fresh                                 |
      | drafted_commit | <the first head>                      |
      | head_commit    | <the first head>                      |
      | has_draft      | false                                 |
      | need           | none                                  |
      | dispatch_role  | none                                  |
      | mode.value     | auto                                  |
      | mode.set_by    | watch                                 |
    And the sessions JSON has 0 rows with session_role "none" and no review
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    And no workflow engine is on PATH
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the fake GitHub is stopped
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | has_draft      | true             |
      | need           | unavailable      |
      | need_reason    | koto-version     |
      | drafted_commit | <the first head> |
      | head_commit    | <the first head> |
    When I run "niwa sessions" from the workspace root
    Then the exit code is 0
    And the output contains "acme/widget#7 Fix the widget"

  @critical
  Scenario: a sentinel title reaches no process the pass starts
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title               |
      | 7      | 2026-12-01T09:00:00Z | false | SENTINEL-TITLE-5c1d |
    And stand-ins that log their arguments are first on PATH for "git, claude, koto, ps, lsof, gh"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    And the stand-ins logged "git, claude" and no process was given "SENTINEL-TITLE-5c1d"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | title | SENTINEL-TITLE-5c1d |

  @critical
  Scenario: a record from before review facts lists with its defaults beside a dispatched session
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch that mints a new session per launch
    When I run "niwa dispatch hello-task --detach --name helper" from the workspace root
    Then the exit code is 0
    Given a staged review record for "acme/widget#9" written before review facts were kept
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#9" with:
      | url            | https://github.com/acme/widget/pull/9    |
      | title          |                                          |
      | state          | fresh                                    |
      | drafted_commit | 0123456789abcdef0123456789abcdef01234567 |
      | head_commit    | 0123456789abcdef0123456789abcdef01234567 |
      | has_draft      | false                                    |
      | need           | none                                     |
      | mode.value     | auto                                     |
      | mode.set_by    | not-recorded                             |
    And the sessions JSON has 1 row with session_role "none" and no review

  @critical
  Scenario: --session-role lists only the reviews or only the rest, and ROLE says which row is which
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa sessions --session-role pr-reviewer --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has 0 rows in all
    Given a fake claude for dispatch that mints a new session per launch
    When I run "niwa dispatch hello-task --detach --name helper --dispatch-role manager" from the workspace root
    Then the exit code is 0
    Given a staged review record for "acme/widget#9" written before review facts were kept
    When I run "niwa sessions --session-role pr-reviewer --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has 1 row in all
    And the sessions JSON has a pr-reviewer row for "acme/widget#9" with:
      | url | https://github.com/acme/widget/pull/9 |
    When I run "niwa sessions --session-role pr-reviewer" from the workspace root
    Then the exit code is 0
    And the sessions table has 1 row
    And the sessions table row holding "acme/widget#9" has ROLE "pr-reviewer"
    When I run "niwa sessions --session-role none --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has 1 row in all
    And the sessions JSON has 1 row with session_role "none" and no review
    When I run "niwa sessions --session-role none" from the workspace root
    Then the exit code is 0
    And the sessions table has 1 row
    And the sessions table row holding "helper" has ROLE "manager"
    When I run "niwa sessions --session-role pr-reviewer --session-role none --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has 2 rows in all
    When I run "niwa sessions" from the workspace root
    Then the exit code is 0
    And the sessions table has 2 rows
    And the sessions table row holding "acme/widget#9" has ROLE "pr-reviewer"
    And the sessions table row holding "helper" has ROLE "manager"
    When I run "niwa sessions --session-role worker" from the workspace root
    Then the exit code is 2
    And the output is empty
    And the error output contains "pr-reviewer or none"
    When I run "niwa sessions --session-role pr-reviewer --session-role bogus --json" from the workspace root
    Then the exit code is 2
    And the output contains '"reason":"usage"'
    And the output does not contain "niwa.session.list"
    When I run "niwa sessions helper --session-role pr-reviewer" from the workspace root
    Then the exit code is 2
    And the output is empty

  @critical
  Scenario: a review resumed on a moved head reads stale while its resumed turn runs, then fresh once it drafts
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And the copy-rule claude stub is on PATH
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged review of "acme/widget#7" has written a draft
    And source repo "acme/widget" gains a commit on main and the fake GitHub moves every PR's head to it
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | state          | stale            |
      | drafted_commit | <the first head> |
      | head_commit    | <the moved head> |
      | title          | Fix the widget   |
    Given the staged review of "acme/widget#7" is still working on its turn
    And the staged review of "acme/widget#7" has written a draft
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | state          | stale            |
      | drafted_commit | <the first head> |
      | head_commit    | <the moved head> |
      | need           | none             |
    Given the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | state          | fresh            |
      | drafted_commit | <the moved head> |
      | head_commit    | <the moved head> |

  @critical
  Scenario: a finished review with no session id reads none while a process runs in its instance, then unavailable with no-session-id
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged record of "acme/widget#7" holds no session id
    And the staged review of "acme/widget#7" has written a draft
    And a stub process is running in the instance of the staged review of "acme/widget#7"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | has_draft   | true |
      | need        | none |
      | need_reason |      |
    Given the stub process in the review's instance has ended
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need        | unavailable   |
      | need_reason | no-session-id |

  @critical
  Scenario: a record kept before review facts gets its title and commits once a pass resumes it
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And the copy-rule claude stub is on PATH
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged record of "acme/widget#7" is rewritten as it was kept before review facts
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | title          |                  |
      | drafted_commit | <the first head> |
      | head_commit    | <the first head> |
      | mode.set_by    | not-recorded     |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | title | |
    Given the staged review of "acme/widget#7" has written a draft
    And source repo "acme/widget" gains a commit on main and the fake GitHub moves every PR's head to it
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | title          | Fix the widget   |
      | drafted_commit | <the first head> |
      | head_commit    | <the moved head> |
      | state          | stale            |

  @critical
  Scenario: a staged review gets a watch mapping that the SessionStart hook and the reap leave alone
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    Then the noted review's session mapping is a watch mapping with its reap key
    When I pipe a SessionStart hook for the noted review's session
    Then the exit code is 0
    And the noted review's session mapping is a watch mapping with its reap key
    When the noted review's session mapping is replaced by a hook mapping
    And I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the noted review's session mapping is a watch mapping with its reap key
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has 0 rows with session_role "none" and no review
    And the sessions JSON has a pr-reviewer row for "acme/widget#1" with:
      | dispatch_role | none |
    When the noted review's session is deleted from the Agent View
    And the noted review instance is aged past the backstop TTL
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the noted review instance still exists
    And the error output contains "it is the staged review for acme/widget#1"
    When the noted review's session mapping is removed
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the noted review instance still exists
    And the error output contains "it is the staged review for acme/widget#1"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has 0 rows with session_role "none" and no review
    And the sessions JSON has a pr-reviewer row for "acme/widget#1" with:
      | dispatch_role | none |

  @critical
  Scenario: the reap keeps a review instance when its staged record can't be read or is gone
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    And the noted review's staged record is replaced with garbage
    And the noted review's session is deleted from the Agent View
    And the noted review instance is aged past the backstop TTL
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the noted review instance still exists
    And the error output contains "can't be read, so niwa can't tell which review instance it names"
    When the noted review's staged record file is removed
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the noted review instance still exists
    And the error output contains "but no staged review record names that session"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has 0 rows with session_role "none" and no review

  @critical
  Scenario: niwa watch draft prints the draft cleaned, named by its handle, its session id or its short id
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged review of "acme/widget#7" has written a draft holding escape sequences, a carriage return, a bell and bidi and zero-width marks
    When I run "niwa watch draft {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output is exactly:
      """
      Looks good.
      Ship it.
      """
    When I run "niwa watch draft {session-id}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output is exactly:
      """
      Looks good.
      Ship it.
      """
    When I run "niwa watch draft {short-id}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output is exactly:
      """
      Looks good.
      Ship it.
      """
    When I run "niwa watch draft --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.watch.draft/v1"
    And the JSON field "request" is "acme/widget#7"
    And the JSON field "url" is "https://github.com/acme/widget/pull/7"
    And the JSON field "title" is "Fix the widget"
    And the JSON field "state" is "fresh"
    And the JSON field "drafted_commit" is the first head
    And the JSON field "head_commit" is the first head
    And the JSON field "has_draft" is true
    And the output contains '"text":"Looks good.\nShip it.\n"'
    And the output does not contain "owned"
    And the output does not contain "cut"

  @critical
  Scenario: niwa watch draft exits 1 for a review with no draft and 2 for a name no review has
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    When I run "niwa watch draft {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the output is empty
    And the error output contains "has no draft yet"
    When I run "niwa watch draft --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the output is one JSON document of kind "niwa.watch.draft/v1"
    And the JSON field "request" is "acme/widget#7"
    And the JSON field "has_draft" is false
    And the JSON field "text" is ""
    When I run "niwa watch draft watch_acme_widget_99" from the workspace root
    Then the exit code is 2
    And the output is empty
    And the error output contains "no review niwa watch staged in a registered workspace has this handle, session id or short id"
    When I run "niwa watch draft --json watch_acme_widget_99" from the workspace root
    Then the exit code is 2
    And the refusal reason is "unknown-target"

  @critical
  Scenario: niwa watch draft refuses a name that matches reviews in two registered workspaces
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged review of "acme/widget#7" has written a draft
    And the staged record of "acme/widget#7" is copied into a second registered workspace
    When I run "niwa watch draft {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 2
    And the output is empty
    And the error output contains "it names 2 reviews"
    And the error output names both registered workspaces
    When I run "niwa watch draft --json {session-id}" naming the staged review of "acme/widget#7"
    Then the exit code is 2
    And the refusal reason is "ambiguous-target"

  @critical
  Scenario: a draft replaced by a link out of the instance, a FIFO or a directory reads as no draft
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged review of "acme/widget#7" has written a draft
    And the draft of the staged review of "acme/widget#7" is replaced by a symlink to a file outside the instance
    When I run "niwa watch draft {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the output is empty
    And the error output contains "has no draft yet"
    And the error output does not contain "OUTSIDE-THE-INSTANCE"
    When I run "niwa watch draft --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the JSON field "has_draft" is false
    And the output does not contain "OUTSIDE-THE-INSTANCE"
    Given the draft of the staged review of "acme/widget#7" is replaced by a FIFO
    When I run "niwa watch draft {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the command finished within 10 seconds
    And the error output contains "has no draft yet"
    When I run "niwa watch draft --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the command finished within 10 seconds
    And the JSON field "has_draft" is false
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | has_draft | false |
    Given the draft of the staged review of "acme/widget#7" is replaced by a directory
    When I run "niwa watch draft {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the error output contains "has no draft yet"
    When I run "niwa watch draft --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the JSON field "has_draft" is false

  @critical
  Scenario: niwa watch draft says the draft is out of date once a pass sees the head move
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And the copy-rule claude stub is on PATH
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged review of "acme/widget#7" has written a draft
    When I run "niwa watch draft {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output is exactly:
      """
      Looks good.
      """
    Given source repo "acme/widget" gains a commit on main and the fake GitHub moves every PR's head to it
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I run "niwa watch draft {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output's first line says the draft is out of date, naming the first head and the moved head
    And the output contains "Looks good."
    When I run "niwa watch draft --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the JSON field "state" is "stale"
    And the JSON field "drafted_commit" is the first head
    And the JSON field "head_commit" is the moved head
    And the output does not contain "out of date"

  @critical
  Scenario: niwa sessions names a staged review by its handle, with the mode watch set and no last message to read
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    When I run "niwa sessions --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.session.facts/v1"
    And the JSON field "mode.value" is "auto"
    And the JSON field "mode.set_by" is "watch"
    And the JSON field "wait" is null
    And the JSON field "session.session_id" is the session id of the staged review of "acme/widget#7"
    When I run "niwa sessions {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output contains "auto"
    When I run "niwa sessions {handle} --last-message" naming the staged review of "acme/widget#7" at a terminal
    Then the exit code is 1
    And the output is empty
    And the error output contains "transcript"
    When I run "niwa sessions {handle} --last-message --json" naming the staged review of "acme/widget#7" at a terminal
    Then the exit code is 1
    And the refusal reason is "no-transcript"

  @critical
  Scenario: the listing, the review listing and the draft read the same with no network
    Given a clean niwa environment
    And a network namespace with only loopback can be made here
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged review of "acme/widget#7" has written a draft
    Then each of these commands naming the staged review of "acme/widget#7" prints the same with no network as it does normally:
      | niwa sessions                            |
      | niwa sessions --session-role pr-reviewer |
      | niwa watch draft {handle}                |
      | niwa sessions --json                     |
      | niwa watch draft --json {handle}         |
