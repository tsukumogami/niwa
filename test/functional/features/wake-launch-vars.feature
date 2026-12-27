Feature: every session niwa launches names niwa's wake pass as its koto wake watcher
  A dispatched worker, a watch review, a resumed session and a worker woken
  by niwa retask each run with KOTO_WAKE_WATCHER=niwa and
  KOTO_WAKE_WATCHER_ON naming ~/.niwa/wake/on, whatever the caller exported.
  A launch that writes a session mapping also leaves ~/.niwa/wake/needed.

  The fakes record the two variables each launch ran with; none of this runs
  a real Claude Code or koto.

  Scenario: dispatch, retask and resume launches carry niwa's wake watcher, not the caller's
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    And I set env "KOTO_WAKE_WATCHER" to "other"
    And I set env "KOTO_WAKE_WATCHER_ON" to "/elsewhere/on"
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    Then the copy-rule claude stub recorded 1 launches, each with KOTO_WAKE_WATCHER=niwa and the home's wake switch
    And the wake needed stamp exists
    When I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the copy-rule claude stub recorded 2 launches, each with KOTO_WAKE_WATCHER=niwa and the home's wake switch
    Given the retask worker ends its turn and its job entry is gone
    When I resume the worker by instance name with "RESUME-ONE"
    Then the exit code is 0
    And the worker's transcript ends with "RESUME-ONE"
    And the copy-rule claude stub recorded 3 launches, each with KOTO_WAKE_WATCHER=niwa and the home's wake switch

  Scenario: a watch review carries niwa's wake watcher, not the caller's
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
    And I set env "KOTO_WAKE_WATCHER" to "other"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#1"
    And the fake claude recorded 1 launch, each with KOTO_WAKE_WATCHER=niwa and the home's wake switch
