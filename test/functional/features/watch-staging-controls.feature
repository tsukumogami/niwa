Feature: staging controls for niwa watch
  A watch pass records each staged review's source, draft flag, open time
  and state on its staged record, and niwa watch staged lists the records
  in priority order without a network call: ready before draft, oldest
  first, then by repository and number.

  Runs offline: GitHub is a local fake, the pull requests' heads come from
  the local git server's bare repository, and Claude Code is a fake that
  records a running job per launch.

  @critical
  Scenario: a pass stages a ready and a draft PR and niwa watch staged lists the ready one first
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
      | 1      | 2026-12-01T09:00:00Z | true  |
      | 2      | 2026-12-02T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    And the output contains "staged review for acme/widget#2"
    When I run "niwa watch staged" from the workspace root
    Then the exit code is 0
    And the output contains "github"
    And the output lists "acme/widget#2" before "acme/widget#1"
    And the output contains "ready, opened 2026-12-02T09:00:00Z"
    And the output contains "draft, opened 2026-12-01T09:00:00Z"
    And the output contains "niwa watch open "
    When I run "niwa watch staged --json" from the workspace root
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.watch.staged/v1"
    And the staged JSON lists "acme/widget#2" then "acme/widget#1"

  @critical
  Scenario: pause stops staging until resume, and schedule status shows the pause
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
    And the scheduler host on PATH has no schedules
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch pause" from the workspace root
    Then the exit code is 0
    And the output contains "staging paused since "
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staging paused since "
    And the output contains ": 1 waiting"
    And the output does not contain "staged review for"
    When I run "niwa watch staged" from the workspace root
    Then the exit code is 0
    And the output contains "nothing staged"
    When I run "niwa watch schedule status --json" from the workspace root
    Then the exit code is 0
    And the schedule status JSON shows the workspace paused with 1 waiting
    When I run "niwa watch resume" from the workspace root
    Then the exit code is 0
    And the output contains "1 arrived while paused (1 new, 0 updates to staged reviews)"
    When I run "niwa watch schedule status --json" from the workspace root
    Then the exit code is 0
    And the schedule status JSON shows no pause
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"

  @critical
  Scenario: discard removes every staged review from a source and the next pass stages none again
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
      | 1      | 2026-12-01T09:00:00Z | true  |
      | 2      | 2026-12-02T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#2"
    When I run "niwa watch discard --source gitlab --yes" from the workspace root
    Then the exit code is not 0
    And the error output contains "the registered sources are documents, github"
    When I run "niwa watch discard --source github" from the workspace root
    Then the exit code is not 0
    And the error output contains "--yes"
    When I run "niwa watch discard --source github --yes" from the workspace root
    Then the exit code is 0
    And the output lists "discarding staged review for acme/widget#2" before "discarding staged review for acme/widget#1"
    And the output contains "discarded 2 of 2 staged reviews from github"
    And the output does not contain "the removal rule kept its instance"
    And the output does not contain "pr-clone"
    When I run "niwa watch staged" from the workspace root
    Then the exit code is 0
    And the output contains "nothing staged"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output does not contain "staged review for"
    When I run "niwa watch staged" from the workspace root
    Then the exit code is 0
    And the output contains "nothing staged"

  @critical
  Scenario: a daily staging limit of one stages one review and holds the other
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
    And the scheduler host on PATH has no schedules
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
      | 2      | 2026-12-02T09:00:00Z | false |
    When I run "niwa config set watch-daily-stage-limit two" from the workspace root
    Then the exit code is not 0
    And the error output contains "watch_daily_stage_limit"
    When I run "niwa config set watch-daily-stage-limit 1" from the workspace root
    Then the exit code is 0
    And the output contains "watch_daily_stage_limit set to 1"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    And the output does not contain "staged review for acme/widget#2"
    And the output contains "staging limit: held 1 new request(s) (limit 1, 1 staged in the last 24 hours); next place frees at "
    When I run "niwa watch schedule status --json" from the workspace root
    Then the exit code is 0
    And the schedule status JSON shows the last pass held 1 by the limit

  @critical
  Scenario: a refused review launch leaves its PR for the next pass and the pass stages the others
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
    And a fake claude that refuses launches in directories containing "watch_acme_widget_1-"
    And the scheduler host on PATH has no schedules
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
      | 2      | 2026-12-02T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is not 0
    And the output contains "staged review for acme/widget#2"
    And the output does not contain "staged review for acme/widget#1"
    And the error output contains "Claude Code refused the review launch for acme/widget#1 at head "
    And the error output contains "Workspace not trusted; the head stays unrecorded and the next pass retries it"
    And the error output contains "Claude Code refused 1 review launch(es): acme/widget#1"
    And the error output does not contain "won't be staged again"
    And the error output does not contain "the refused launch's instance"
    When I run "niwa watch schedule status --json" from the workspace root
    Then the exit code is 0
    And the schedule status JSON shows the last pass failed with 1 refused launch and 1 staged, naming "acme/widget#1"
    Given a fake claude for dispatch that mints a new session per launch
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
