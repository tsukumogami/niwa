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
      watch_sandbox = "off"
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
      watch_sandbox = "off"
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
      watch_sandbox = "off"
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
      watch_sandbox = "off"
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
      watch_sandbox = "off"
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
