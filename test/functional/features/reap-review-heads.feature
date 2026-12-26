Feature: niwa judges a review clone against the pull-request head it recorded
  A watch pass writes a review-head record for the review instance before it
  fetches the pull request's head into pr-clone. The removal rule holds the
  commits that head contains and keeps the instance for anything else in the
  clone, and for a review instance whose record is missing or unreadable.
  The reap scenarios remove the staged record and watch mapping first, as a
  discard that kept the instance does, since the reap keeps any instance a
  staged review record names.

  Runs offline: GitHub is a local fake, the pull request's head comes from
  the local git server's bare repository, and Claude Code is a fake.

  @review-heads
  Scenario: a watch pass records the pull-request head before the review is staged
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
    Then the review-head record of the noted review exists with mode 0600
    And the review-head record of the noted review holds the pull-request head of "acme/widget"

  @review-heads
  Scenario: reap removes a review whose clone holds only the pull request's commit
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
    When the noted review's staged record is gone
    And the noted review's session is deleted from the Agent View
    And the noted review instance is aged past the backstop TTL
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the noted review instance is gone
    And the error output does not contain "pr-clone"

  @review-heads
  Scenario: reap keeps a review whose clone holds a reviewer's commit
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
    And the noted review's staged record is gone
    And the noted review's session is deleted from the Agent View
    And the noted review instance is aged past the backstop TTL
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the noted review instance still exists
    And the error output contains "repository"
    And the error output contains "commits after the recorded pull-request head"
    And the output names the reviewer's commit

  @review-heads
  Scenario: discard keeps a review whose clone holds a reviewer's commit and keeps its record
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
    And I run "niwa watch discard --source github --yes" from the workspace root
    Then the exit code is 1
    And the output contains "discarded 0 of 1 staged reviews from github"
    And the output names the reviewer's commit
    And the noted review instance still exists
    And the review-head record of the noted review exists with mode 0600
    When I run "niwa watch staged" from the workspace root
    Then the exit code is 0
    And the output contains "acme/widget#1"

  @review-heads
  Scenario: reap keeps a review whose review-head record is deleted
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
    And the noted review's staged record is gone
    And the noted review's session is deleted from the Agent View
    And the noted review instance is aged past the backstop TTL
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the noted review instance still exists
    And the error output contains "pr-clone"

  @review-heads
  Scenario: reap keeps a review whose review-head record is garbage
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
    When the noted review's review-head record is replaced with garbage
    And the noted review's staged record is gone
    And the noted review's session is deleted from the Agent View
    And the noted review instance is aged past the backstop TTL
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the noted review instance still exists
    And the error output contains "the review-head record can't be read"

  @review-heads
  Scenario: a failed record write stops the stage before any fetch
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
    And the workspace's review-heads path is a regular file
    When I run "niwa watch --once" from the workspace root
    Then the error output contains "recording the PR head"
    And the error output does not contain "staged review for acme/widget#1"
    And no review instance's pr-clone holds the pull-request head of "acme/widget"
