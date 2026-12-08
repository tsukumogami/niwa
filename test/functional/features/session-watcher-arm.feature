Feature: a person arms the session watcher's acting, and the watcher disarms it when the record regresses
  niwa observe arm turns acting on for the host only when the record passes
  all four accuracy conditions and the person states that shirabe's question
  guard reads niwa's wake record. Once a day the watcher scores the record
  again, and when a condition no longer holds it removes the armed marker
  and records a disarmed line naming the condition.

  The record is seeded with 200 finished stops, enough to pass. Planting a
  case on a session that never stopped regresses it: the planted condition
  fails until the case is judged.

  Background:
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

  @critical
  Scenario: arm refuses a failing record and a missing guard flag, and writes no marker
    When I run "niwa observe arm --guard-reads-wake-record" from the workspace root
    Then the exit code is not 0
    And the error output contains "at least 200 stops"
    And the session watcher's armed marker is absent
    Given the session watcher's record holds 200 seeded finished stops
    When I run "niwa observe arm" from the workspace root
    Then the exit code is not 0
    And the error output contains "--guard-reads-wake-record"
    And the session watcher's armed marker is absent
    When I run "niwa observe arm --guard-reads-wake-record" from the workspace root
    Then the exit code is 0
    And the session watcher's armed marker is in place, readable by its owner only
    When I run "niwa observe disarm" from the workspace root
    Then the exit code is 0
    And the session watcher's armed marker is absent
    When I run "niwa observe disarm" from the workspace root
    Then the exit code is 0

  # Moving the check record back a day stands in for the observer's clock
  # running on for a day while it was down.
  @critical
  Scenario: the daily re-check disarms a host whose record regressed
    Given a fake claude for dispatch with session "a7a7a7a7-0000-4000-8000-000000000001"
    When I run "niwa dispatch arm-me --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "a7a7a7a7-0000-4000-8000-000000000001" as waiting on "sandbox request"
    And session "a7a7a7a7-0000-4000-8000-000000000001" left a transcript whose last turn ended on a tool call
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" from the workspace root
    Then the exit code is 0
    When I run "niwa observe plant ffffffff-0000-4000-8000-00000000ffff --class finished" from the workspace root
    Then the exit code is 0
    When the session watcher is restarted with its last arming check a day ago
    Then the session watcher's next pass records a disarmed line naming "every planted case classed as planted"
    And the session watcher's armed marker is absent
