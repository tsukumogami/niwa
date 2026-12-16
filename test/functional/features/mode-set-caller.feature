Feature: niwa mode set and niwa wait clear place their caller
  niwa mode set and niwa wait clear decide who is calling from the caller's
  process tree, its caller key and its controlling terminal, never from the
  session variable. A person at a terminal switches any dispatched session's
  mode and lifts any hold, and the change is recorded as the person's. A
  caller with no terminal is unknown and is refused with caller-unplaced, and
  a caller under an agent's process, its variables removed, is an agent no
  key identifies and is refused with unbound-session.

  Each person's call runs at a terminal (a pty), under the functional suite's
  ancestry stop, so the walk ends at the suite rather than at whatever ran it.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "d6000001-0000-4000-8000-000000000001"
    When I run "niwa dispatch caller-placed --detach" from the workspace root
    Then the exit code is 0
    Given the launch record of session "d6000001-0000-4000-8000-000000000001" has dispatch mode "auto"

  @critical
  Scenario: a person at a terminal switches a session's mode and lifts its hold
    When I run "niwa mode set interactive --session d6000001-0000-4000-8000-000000000001" at a terminal
    Then the exit code is 0
    And the output contains "is now interactive (set by a person, outside"
    When I run "niwa mode set auto --session d6000001-0000-4000-8000-000000000001 --json" at a terminal
    Then the exit code is 0
    And the output's document says set_by person
    And the output's document records the caller as a person
    Given session "d6000001-0000-4000-8000-000000000001" holds a wait record with reason "needs the release token" set "1h" ago
    When I run "niwa wait clear --session d6000001-0000-4000-8000-000000000001 --json" at a terminal
    Then the exit code is 0
    And the output's document says cleared true
    And the output's document records the caller as a person

  Scenario: a caller with no terminal, or under an agent's process, is refused
    When I run "niwa mode set interactive --session d6000001-0000-4000-8000-000000000001" from the workspace root
    Then the exit code is not 0
    And the error output contains "caller-unplaced"
    When I run "niwa mode set interactive --session d6000001-0000-4000-8000-000000000001" at a terminal under an agent process with its variables removed
    Then the exit code is not 0
    And the error output contains "unbound-session"
    Given session "d6000001-0000-4000-8000-000000000001" holds a wait record with reason "needs the release token" set "1h" ago
    When I run "niwa wait clear --session d6000001-0000-4000-8000-000000000001" from the workspace root
    Then the exit code is not 0
    And the error output contains "caller-unplaced"
    When I run "niwa wait clear --session d6000001-0000-4000-8000-000000000001" at a terminal under an agent process with its variables removed
    Then the exit code is not 0
    And the error output contains "unbound-session"
