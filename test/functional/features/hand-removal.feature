Feature: niwa destroy refuses what niwa reap keeps
  An unforced destroy of one instance runs the checks reap runs on the same
  instance, less the ones about sessions, and refuses on what they keep as well
  as on what its own scan counts. The refusal prints one line per kept check,
  "<check> check: <evidence>", which is the line reap prints when it keeps the
  instance, and removes nothing. Typing the instance name no longer confirms
  past it, and --force is named only at a terminal.

  The suite's repositories are local bare repositories reached by file URL,
  which the rule's git calls refuse outside the test build, so each scenario
  admits them with NIWA_TEST_REMOVAL_FILE_REMOTES.

  @hand-removal
  Scenario: destroy refuses an instance holding a local tag and reap keeps it with the same repository check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
    When I run "niwa dispatch tag-work --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a lightweight tag "v1" is made in repo "tools/myapp" of the dispatch instance
    And the dispatch instance's contents are recorded
    And the dispatch session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "tag v1"
    And the error output contains "nothing was destroyed"
    And the error output contains "repository check: "
    And the error output does not contain "--force"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "repository" check line of the error output
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario: destroy refuses an instance holding a unique ignored file and reap keeps it with the same repository check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [session.removal]
      ignored_files = "unique"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "a2a2a2a2-a2a2-4a2a-8a2a-a2a2a2a2a2a3"
    When I run "niwa dispatch ignored-work --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a file "tools/myapp/.git/info/exclude" is written in the dispatch instance with content ".env\n"
    And a file "tools/myapp/.env" is written in the dispatch instance with content "A=1"
    And the dispatch instance's contents are recorded
    And the dispatch session "a2a2a2a2-a2a2-4a2a-8a2a-a2a2a2a2a2a3" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains ".env"
    And the error output contains "nothing was destroyed"
    And the error output contains "repository check: "
    And the error output does not contain "--force"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "repository" check line of the error output
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario: destroy refuses an instance holding a file outside every repository and reap keeps it with the same outside check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "a3a3a3a3-a3a3-4a3a-8a3a-a3a3a3a3a3a4"
    When I run "niwa dispatch outside-work --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a file "results.csv" is written in the dispatch instance with content "1,2"
    And the dispatch instance's contents are recorded
    And the dispatch session "a3a3a3a3-a3a3-4a3a-8a3a-a3a3a3a3a3a4" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "results.csv"
    And the error output contains "nothing was destroyed"
    And the error output contains "outside check: "
    And the error output does not contain "--force"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "outside" check line of the error output
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario: destroy refuses an instance holding a hand-made skill under .codex/skills and reap keeps it with the same outside check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "b4b4b4b4-b4b4-4b4b-8b4b-b4b4b4b4b4b5"
    When I run "niwa dispatch codex-skill-work --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a file ".codex/skills/mine/SKILL.md" is written in the dispatch instance with content "mine"
    And the dispatch instance's contents are recorded
    And the dispatch session "b4b4b4b4-b4b4-4b4b-8b4b-b4b4b4b4b4b5" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains ".codex/skills/mine/SKILL.md"
    And the error output contains "nothing was destroyed"
    And the error output contains "outside check: "
    And the error output does not contain "--force"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "outside" check line of the error output
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario: destroy refuses an instance holding a skip-worktree edit and reap keeps it with the same repository check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "a4a4a4a4-a4a4-4a4a-8a4a-a4a4a4a4a4a5"
    When I run "niwa dispatch skipped-work --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When git "update-index --skip-worktree .gitkeep" is run in repo "tools/myapp" of the dispatch instance
    And a file "tools/myapp/.gitkeep" is written in the dispatch instance with content "edited"
    And the dispatch instance's contents are recorded
    And the dispatch session "a4a4a4a4-a4a4-4a4a-8a4a-a4a4a4a4a4a5" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains ".gitkeep"
    And the error output contains "nothing was destroyed"
    And the error output contains "repository check: "
    And the error output does not contain "--force"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "repository" check line of the error output
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario: the refusal under --json keeps reason unpushed-work and adds a held loss per kept check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "b1b1b1b1-b1b1-4b1b-8b1b-b1b1b1b1b1b1"
    When I run "niwa dispatch json-work --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a lightweight tag "v1" is made in repo "tools/myapp" of the dispatch instance
    And the dispatch session "b1b1b1b1-b1b1-4b1b-8b1b-b1b1b1b1b1b1" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with "--json"
    Then the exit code is 1
    And the output is one "niwa.refusal/v1" document whose "reason" is "unpushed-work"
    And the output is one "niwa.refusal/v1" document whose "command" is "destroy"
    And the JSON field "losses.0.kind" is "held"
    And the JSON field "losses.0.check" is "repository"
    And the JSON field "losses.0.paths.0" is "tools/myapp"
    And the output contains "tag v1"
    And the dispatch instance still exists

  @hand-removal
  Scenario: the scan's own kinds still refuse, and the typed name isn't asked for
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2"
    When I run "niwa dispatch scan-work --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a commit is made on branch "unpushed-work" in repo "tools/myapp" of the dispatch instance
    And a file "tools/myapp/notes.txt" is written in the dispatch instance with content "n"
    And the dispatch session "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "branch unpushed-work"
    And the error output contains "notes.txt"
    And the error output does not contain "--force"
    And the dispatch instance still exists
    And the file "tools/myapp/notes.txt" still exists in the dispatch instance

  @hand-removal
  Scenario: destroy removes an instance whose clone holds nothing
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "b3b3b3b3-b3b3-4b3b-8b3b-b3b3b3b3b3b3"
    When I run "niwa dispatch clean-work --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When the dispatch session "b3b3b3b3-b3b3-4b3b-8b3b-b3b3b3b3b3b3" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And the dispatch instance no longer exists

  @hand-removal
  Scenario: destroy from inside an instance with nothing held removes it
    Given a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    And I set env "NIWA_RESPONSE_FILE" to a temp path
    When I run "niwa destroy" from instance "myws" of workspace "myws"
    Then the exit code is 0
    And the instance "myws" of workspace "myws" does not exist

  @hand-removal
  Scenario: a review clone holding a reviewer's commit is refused with the commit named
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    When the reviewer commits in the noted review's pr-clone
    And the noted review's session is deleted from the Agent View
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "repository check: "
    And the error output contains "commits after the recorded pull-request head"
    And the error output does not contain "--force"
    And the noted review instance still exists

  @hand-removal
  Scenario: a review clone holding a stash is refused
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    When a stash is made in the noted review's pr-clone
    And the noted review's session is deleted from the Agent View
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "pr-clone"
    And the noted review instance still exists

  @hand-removal
  Scenario: a review clone holding an untracked file is refused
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    When an untracked file is made in the noted review's pr-clone
    And the noted review's session is deleted from the Agent View
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "review-notes.txt"
    And the noted review instance still exists

  @hand-removal
  Scenario: a review clone whose review-head record is deleted is refused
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    When the noted review's review-head record is deleted
    And the noted review's session is deleted from the Agent View
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "pr-clone"
    And the noted review instance still exists

  @hand-removal
  Scenario: a review clone holding only the pull request's head is removed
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "is still running"
    And the noted review instance still exists
    When the noted review's session is deleted from the Agent View
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 0
    And the noted review instance is gone

  @hand-removal
  Scenario: a released branch isn't named by destroy
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And the sandbox git config sends "https://github.com/acme/myapp" to source repo "myapp"
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "https://github.com/acme/myapp"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And the copy-rule claude stub is on PATH
    And a fake forge serves source repo "myapp" as "acme/myapp"
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And repo "tools/myapp" of the dispatch instance has its origin at source repo "myapp"
    And branch "feature" of repo "tools/myapp" in the dispatch instance is pushed and squash-merged as pull request 7
    And an https git server is running
    And the https git server serves "acme/myapp.git" holding the fake forge's branches
    And repo "tools/myapp" of the dispatch instance has remote "proof" at "https://{server}/acme/myapp.git"
    And the workspace configuration lists the proof remote prefix "https://{server}/acme/"
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0
    When I run "niwa destroy {instance}" on the worker
    Then the exit code is not 0
    And the error output contains "branch feature"
    And the worker's instance directory and session record exist
    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 7" on the worker
    Then the exit code is 0
    And the output contains "released branch feature"
    When I run "niwa destroy {instance}" on the worker
    Then the exit code is 0
    And the error output contains "lets go"
    And the error output does not contain "branch feature:"
    And the worker's instance directory is gone

  @hand-removal
  Scenario: a clean session worktree doesn't keep an instance, and a stray file beside it does
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c2"
    When I run "niwa dispatch worktree-work --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a clean session worktree "wt-one" of repo "tools/myapp" is made in the dispatch instance
    And a file ".niwa/worktrees/stray.txt" is written in the dispatch instance with content "x"
    And the dispatch session "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c2" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "outside check: files outside every repository: .niwa/worktrees/stray.txt"
    And the dispatch instance still exists
    When a file ".niwa/worktrees/stray.txt" is removed from the dispatch instance
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And the dispatch instance no longer exists

  # Step 3: cleanup refuses the same way destroy does. Each scenario below
  # shows cleanup's refusal line and reap's keep line with the same check name
  # on the same sandbox.

  @hand-removal
  Scenario: cleanup refuses an instance holding a local tag and reap keeps it with the same repository check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "d1d1d1d1-d1d1-4d1d-8d1d-d1d1d1d1d1d1"
    When I run "niwa dispatch clean-tag --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a lightweight tag "v1" is made in repo "tools/myapp" of the dispatch instance
    And the dispatch instance's contents are recorded
    And the dispatch session "d1d1d1d1-d1d1-4d1d-8d1d-d1d1d1d1d1d1" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "nothing was removed"
    And the error output contains "tag v1"
    And the error output contains "repository check: "
    And the error output does not contain "--force"
    And the error output contains "niwa cleanup --discard-unpushed"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "repository" check line of the error output
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario: cleanup refuses an instance holding a unique ignored file and reap keeps it with the same repository check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [session.removal]
      ignored_files = "unique"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "d2d2d2d2-d2d2-4d2d-8d2d-d2d2d2d2d2d2"
    When I run "niwa dispatch clean-ignored --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a file "tools/myapp/.git/info/exclude" is written in the dispatch instance with content ".env\n"
    And a file "tools/myapp/.env" is written in the dispatch instance with content "A=1"
    And the dispatch instance's contents are recorded
    And the dispatch session "d2d2d2d2-d2d2-4d2d-8d2d-d2d2d2d2d2d2" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "nothing was removed"
    And the error output contains ".env"
    And the error output contains "repository check: "
    And the error output does not contain "--force"
    And the error output contains "niwa cleanup --discard-unpushed"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "repository" check line of the error output
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario: cleanup refuses an instance holding notes.txt at its top level and reap keeps it with the same outside check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "d3d3d3d3-d3d3-4d3d-8d3d-d3d3d3d3d3d3"
    When I run "niwa dispatch clean-outside --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a file "notes.txt" is written in the dispatch instance with content "mine"
    And the dispatch instance's contents are recorded
    And the dispatch session "d3d3d3d3-d3d3-4d3d-8d3d-d3d3d3d3d3d3" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "nothing was removed"
    And the error output contains "notes.txt"
    And the error output contains "outside check: "
    And the error output does not contain "--force"
    And the error output contains "niwa cleanup --discard-unpushed"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "outside" check line of the error output
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario: cleanup refuses an instance holding a skip-worktree edit and reap keeps it with the same repository check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "d4d4d4d4-d4d4-4d4d-8d4d-d4d4d4d4d4d4"
    When I run "niwa dispatch clean-skip --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When git "update-index --skip-worktree .gitkeep" is run in repo "tools/myapp" of the dispatch instance
    And a file "tools/myapp/.gitkeep" is written in the dispatch instance with content "edited"
    And the dispatch instance's contents are recorded
    And the dispatch session "d4d4d4d4-d4d4-4d4d-8d4d-d4d4d4d4d4d4" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "nothing was removed"
    And the error output contains ".gitkeep"
    And the error output contains "repository check: "
    And the error output does not contain "--force"
    And the error output contains "niwa cleanup --discard-unpushed"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "repository" check line of the error output
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario Outline: <verb> refuses a tracked file edited under an assume-unchanged flag and reap keeps it with the same repository check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "d5d5d5d5-d5d5-4d5d-8d5d-d5d5d5d5d5d5"
    When I run "niwa dispatch assume-unchanged --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When git "update-index --assume-unchanged .gitkeep" is run in repo "tools/myapp" of the dispatch instance
    And a file "tools/myapp/.gitkeep" is written in the dispatch instance with content "edited"
    And the dispatch instance's contents are recorded
    And the dispatch session "d5d5d5d5-d5d5-4d5d-8d5d-d5d5d5d5d5d5" is deleted from the Agent View
    And I <verb> the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "nothing was <done>"
    And the error output contains ".gitkeep"
    And the error output contains "repository check: "
    And the error output does not contain "--force"
    And the error output <discard> "--discard-unpushed"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged
    When I note the "repository" check line of the error output
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

    Examples:
      | verb     | done      | discard          |
      | destroy  | destroyed | does not contain |
      | clean up | removed   | contains         |

  @hand-removal
  Scenario: cleanup prints a line for the repository check and a line for the outside check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "d6d6d6d6-d6d6-4d6d-8d6d-d6d6d6d6d6d6"
    When I run "niwa dispatch two-items --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a lightweight tag "v1" is made in repo "tools/myapp" of the dispatch instance
    And a file "notes.txt" is written in the dispatch instance with content "mine"
    And the dispatch instance's contents are recorded
    And the dispatch session "d6d6d6d6-d6d6-4d6d-8d6d-d6d6d6d6d6d6" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "tag v1"
    And the error output contains "notes.txt"
    And the error output has a line "" for each of "repository,outside"
    And the error output does not contain "--force"
    And the error output contains "niwa cleanup --discard-unpushed"
    And the dispatch instance still exists
    And the dispatch instance's contents are unchanged

  @hand-removal
  Scenario: cleanup --json refusing a local tag carries a held loss whose evidence is the rule's
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "d7d7d7d7-d7d7-4d7d-8d7d-d7d7d7d7d7d7"
    When I run "niwa dispatch json-tag --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a lightweight tag "v1" is made in repo "tools/myapp" of the dispatch instance
    And the dispatch session "d7d7d7d7-d7d7-4d7d-8d7d-d7d7d7d7d7d7" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 1
    When I note the "repository" check line of the error output
    And I clean up the dispatch instance from the workspace root with "--json"
    Then the exit code is 1
    And the output is one "niwa.refusal/v1" document whose "reason" is "unpushed-work"
    And the output is one "niwa.refusal/v1" document whose "command" is "cleanup"
    And the JSON field "losses.0.kind" is "held"
    And the JSON field "losses.0.check" is "repository"
    And the JSON field "losses.0.evidence" is the evidence of the noted check line
    And the dispatch instance still exists
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the error output has the noted check line in a kept-unit line

  @hand-removal
  Scenario: cleanup removes an instance with one clean linked worktree and refuses a stray file beside it
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "d8d8d8d8-d8d8-4d8d-8d8d-d8d8d8d8d8d8"
    When I run "niwa dispatch cleanup-wt --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a clean session worktree "wt-one" of repo "tools/myapp" is made in the dispatch instance
    And a file ".niwa/worktrees/stray.txt" is written in the dispatch instance with content "x"
    And the dispatch session "d8d8d8d8-d8d8-4d8d-8d8d-d8d8d8d8d8d8" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "outside check: files outside every repository: .niwa/worktrees/stray.txt"
    And the dispatch instance still exists
    When a file ".niwa/worktrees/stray.txt" is removed from the dispatch instance
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And the dispatch instance no longer exists

  @hand-removal
  Scenario: cleanup refuses a stray file under .niwa/worktrees when no linked worktree is there
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "d9d9d9d9-d9d9-4d9d-8d9d-d9d9d9d9d9d9"
    When I run "niwa dispatch cleanup-stray --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a file ".niwa/worktrees/stray.txt" is written in the dispatch instance with content "x"
    And the dispatch session "d9d9d9d9-d9d9-4d9d-8d9d-d9d9d9d9d9d9" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "outside check: files outside every repository: .niwa/worktrees/stray.txt"
    And the dispatch instance still exists

  @hand-removal
  Scenario: cleanup removes an instance whose clone holds nothing
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    When I run "niwa dispatch cleanup-clean --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And the dispatch instance no longer exists

  @hand-removal
  Scenario Outline: <verb> removes an instance with no launch record and nothing held
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2"
    When I run "niwa dispatch no-launch-record --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When the launch record of session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" is removed
    And the dispatch session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" is deleted from the Agent View
    And I <verb> the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And the dispatch instance no longer exists

    Examples:
      | verb     |
      | destroy  |
      | clean up |

  @hand-removal
  Scenario Outline: <verb> refuses an instance holding a dispatch-retain marker and reap keeps it with the same hold check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e3e3e3e3-e3e3-4e3e-8e3e-e3e3e3e3e3e3"
    When I run "niwa dispatch held-marker --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a file ".niwa/dispatch-retain" is written in the dispatch instance with content "keep"
    And the dispatch session "e3e3e3e3-e3e3-4e3e-8e3e-e3e3e3e3e3e3" is deleted from the Agent View
    And I <verb> the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "nothing was <done>"
    And the error output contains "hold check: "
    And the error output does not contain "--force"
    And the error output <discard> "--discard-unpushed"
    And the dispatch instance still exists
    When I note the "hold" check line of the error output
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line

    Examples:
      | verb     | done      | discard          |
      | destroy  | destroyed | does not contain |
      | clean up | removed   | contains         |

  @hand-removal
  Scenario Outline: <verb> refuses an instance whose pids path can't be read and reap keeps it with the same records check
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4"
    When I run "niwa dispatch held-records --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a file ".niwa/pids" is written in the dispatch instance with content "x"
    And the file ".niwa/pids" in the dispatch instance is made unreadable
    And the dispatch session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4" is deleted from the Agent View
    And I <verb> the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "nothing was <done>"
    And the error output contains "records check: "
    And the error output does not contain "--force"
    And the error output <discard> "--discard-unpushed"
    And the dispatch instance still exists
    When I note the "records" check line of the error output
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output has the noted check line in a kept-unit line
    When the file ".niwa/pids" in the dispatch instance is made readable again

    Examples:
      | verb     | done      | discard          |
      | destroy  | destroyed | does not contain |
      | clean up | removed   | contains         |

  @hand-removal
  Scenario Outline: <verb> refuses when the workspace's removal settings are invalid and reap removes nothing
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5"
    When I run "niwa dispatch held-settings --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When the dispatch session "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5" is deleted from the Agent View
    And the workspace configuration declares the disposable pattern "**"
    And I <verb> the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "session.removal.disposable"
    And the dispatch instance still exists
    When I run niwa reap from the workspace root
    Then the error output contains "removal settings are invalid"
    And the dispatch instance still exists

    Examples:
      | verb     |
      | destroy  |
      | clean up |

  @hand-removal
  Scenario Outline: <verb> refuses a repository whose .git can't be read and reap keeps the instance
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6"
    When I run "niwa dispatch held-git --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When the directory "tools/myapp/.git" in the dispatch instance is made unreadable
    And the dispatch session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6" is deleted from the Agent View
    And I <verb> the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "tools/myapp"
    And the error output does not contain "--force"
    And the error output contains "could not check"
    And the error output does not contain "--discard-unpushed"
    And the error output does not contain "unpushed"
    And the dispatch instance still exists
    When I run niwa reap from the workspace root
    Then the dispatch instance still exists
    When the directory "tools/myapp/.git" in the dispatch instance is made readable again

    Examples:
      | verb     |
      | destroy  |
      | clean up |

  @hand-removal @waiver
  Scenario: destroy --force removes an instance holding a tag and notes.txt, prints a waived line for each and records both
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1"
    When I run "niwa dispatch force-waiver --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a lightweight tag "v1" is made in repo "tools/myapp" of the dispatch instance
    And a file "notes.txt" is written in the dispatch instance with content "mine"
    And the dispatch session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with "--force"
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the error output has a line "waived " for each of "repository,outside"
    And the error output contains "tag v1"
    And the error output contains "notes.txt"
    And the removal record of the dispatch instance lists the waived items printed

  @hand-removal @waiver
  Scenario: cleanup --discard-unpushed removes an instance holding a tag and notes.txt, prints a waived line for each and records both
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2"
    When I run "niwa dispatch discard-waiver --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a lightweight tag "v1" is made in repo "tools/myapp" of the dispatch instance
    And a file "notes.txt" is written in the dispatch instance with content "mine"
    And the dispatch session "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with "--discard-unpushed"
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the error output has a line "waived " for each of "repository,outside"
    And the error output contains "tag v1"
    And the error output contains "notes.txt"
    And the removal record of the dispatch instance lists the waived items printed

  @hand-removal
  Scenario: destroy refuses a review clone holding a reviewer's commit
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    When the reviewer commits in the noted review's pr-clone
    And the noted review's session is deleted from the Agent View
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "repository check: "
    And the error output contains "commits after the recorded pull-request head"
    And the error output does not contain "--force"
    And the error output does not contain "--discard-unpushed"
    And the noted review instance still exists

  @hand-removal
  Scenario: destroy refuses a review clone holding a stash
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    When a stash is made in the noted review's pr-clone
    And the noted review's session is deleted from the Agent View
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "pr-clone"
    And the noted review instance still exists

  @hand-removal
  Scenario: destroy refuses a review clone holding an untracked file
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    When an untracked file is made in the noted review's pr-clone
    And the noted review's session is deleted from the Agent View
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "review-notes.txt"
    And the noted review instance still exists

  @hand-removal
  Scenario: destroy refuses a review clone whose review-head record is deleted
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    When the noted review's review-head record is deleted
    And the noted review's session is deleted from the Agent View
    And I run niwa destroy on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "pr-clone"
    And the noted review instance still exists

  @hand-removal
  Scenario: cleanup refuses a review, even one whose clone holds only the pull request's head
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
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    When I note the staged review of "acme/widget#1"
    And I run niwa cleanup on the noted review instance from the workspace root
    Then the exit code is 1
    And the error output contains "run niwa watch discard"
    And the error output does not contain "--discard-unpushed"
    And the noted review instance still exists

  # Gaps closed after step 3: an interactive session's unit, the ending lines
  # at a terminal, the picker, and destroy from inside an instance.

  @hand-removal
  Scenario Outline: <verb> removes an instance whose session is interactive, was worked in an hour ago and holds nothing
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "01a70000-0000-4000-8000-0000000000c3"
    When I run "niwa dispatch interactive-idle --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    Given the launch record of session "01a70000-0000-4000-8000-0000000000c3" has dispatch mode "interactive" and was written "1h" ago
    When the dispatch session "01a70000-0000-4000-8000-0000000000c3" is deleted from the Agent View
    When I <verb> the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And the dispatch instance no longer exists

    Examples:
      | verb     |
      | destroy  |
      | clean up |

  @hand-removal
  Scenario Outline: <verb> ends its refusal with one line naming <flag> at a terminal and names it nowhere without one
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1"
    When I run "niwa dispatch ending-line --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a lightweight tag "v1" is made in repo "tools/myapp" of the dispatch instance
    And the dispatch session "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1" is deleted from the Agent View
    And I <verb> the dispatch instance from the workspace root under a pty
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the last line of the error output contains "<flag>"
    And the dispatch instance still exists
    When I <verb> the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output does not contain "<flag>"
    And the dispatch instance still exists

    Examples:
      | verb     | flag               |
      | destroy  | --force            |

  # A dispatched session reads cleanup's refusal with no terminal, so the way
  # out is named as a command a session above it in its dispatch lineage, or a
  # person from a terminal outside any agent session, runs, and named the same
  # way at one.
  @hand-removal
  Scenario: cleanup ends its refusal with the line naming --discard-unpushed as what a session above it or a person runs
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2"
    When I run "niwa dispatch ending-line-cleanup --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a lightweight tag "v1" is made in repo "tools/myapp" of the dispatch instance
    And the dispatch session "c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root under a pty
    Then the exit code is 1
    And the error output contains "nothing was removed"
    And the last line of the error output contains "niwa cleanup --discard-unpushed"
    And the last line of the error output contains "a session above it in its dispatch lineage, or a person from a terminal outside any agent session"
    And the dispatch instance still exists

  @hand-removal
  Scenario: destroy with no argument at a terminal asks which of two instances, and the one holding an unpushed branch is refused with the branch named
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2"
    When I run "niwa dispatch picker-one --detach" from the workspace root
    Then the exit code is 0
    Given a fake claude for dispatch with session "c3c3c3c3-c3c3-4c3c-8c3c-c3c3c3c3c3c3"
    When I run "niwa dispatch picker-two --detach" from the workspace root
    Then the exit code is 0
    When the dispatch instance is the one whose name sorts first
    And a commit is made on branch "picked-work" in repo "tools/myapp" of the dispatch instance
    And the dispatch session "c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2" is deleted from the Agent View
    And the dispatch session "c3c3c3c3-c3c3-4c3c-8c3c-c3c3c3c3c3c3" is deleted from the Agent View
    And I run "niwa destroy" under a pty with input "\r"
    Then the exit code is 1
    And the error output contains "Pick an instance to destroy"
    And the error output contains "nothing was destroyed"
    And the error output contains "branch picked-work"
    And the error output does not contain "to confirm deletion"
    And the dispatch instance still exists

  @hand-removal
  Scenario: destroy from inside an instance holding an unpushed branch refuses and names the branch
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "c4c4c4c4-c4c4-4c4c-8c4c-c4c4c4c4c4c4"
    When I run "niwa dispatch inside-refusal --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a commit is made on branch "inside-work" in repo "tools/myapp" of the dispatch instance
    And the dispatch session "c4c4c4c4-c4c4-4c4c-8c4c-c4c4c4c4c4c4" is deleted from the Agent View
    And I destroy the dispatch instance from inside it
    Then the exit code is 1
    And the error output contains "nothing was destroyed"
    And the error output contains "branch inside-work"
    And the error output does not contain "process"
    And the dispatch instance still exists

  @critical @hand-removal
  Scenario: cleanup keeps a session it can't confirm until a person types the code
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [session.removal]
      confirm_session = "koto"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    When I run "niwa dispatch unconfirmed --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    Given koto has no record of any session
    When the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" is deleted from the Agent View
    And I clean up the dispatch instance from the workspace root with "--json"
    Then the exit code is 1
    And the output is one "niwa.refusal/v1" document whose "reason" is "session-unrecorded"
    And the JSON field "removal_answer" is "held"
    And the dispatch instance still exists
    When I clean up the dispatch instance with "--json --confirm" and no controlling terminal
    Then the exit code is 1
    And the output is one "niwa.refusal/v1" document whose "reason" is "no-terminal"
    And the dispatch instance still exists
    When I clean up the dispatch instance from the workspace root with "--confirm", typing the code it shows
    Then the exit code is 0
    And the dispatch instance no longer exists
