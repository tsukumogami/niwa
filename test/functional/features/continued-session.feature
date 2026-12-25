Feature: a session Claude Code continued under a new id is still the session niwa dispatched
  A job record can name a second session id beside its own. niwa assumes that
  Claude Code then goes on with the session under that id: the job directory,
  the short id and the first id stay as they were, and the listing shows only
  the new id. niwa's own records still name the id it dispatched.

  niwa looks for that job record under the home the user database names, never
  $HOME, so these scenarios point the test build at their own home first.
  Without that, niwa would read the real records of whoever runs the suite.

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
    Given the copy-rule claude stub is on PATH

  @critical
  Scenario: niwa stop stops a continued session, and leaves its note under the id niwa dispatched
    Given niwa looks for Claude Code's session records under the scenario's home
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And Claude Code continues the worker under session "e3e3e3e3-0000-4000-8000-000000000101"
    And I run "niwa stop {session-id} --json" on the worker at a terminal
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.stop/v1"
    And the JSON field "session.session_id" is the worker's session id
    And the JSON field "prior_state" is "idle"
    And the JSON field "stop_issued" is true
    And the claude stub has recorded exactly 1 stop call for the worker
    And niwa's stop note is under the worker's session id and not under "e3e3e3e3-0000-4000-8000-000000000101"
    When I run "niwa stop {short-id} --json" on the worker at a terminal
    Then the exit code is 0
    And the JSON field "prior_state" is "stopped"
    And the JSON field "stop_issued" is false
    And the claude stub has recorded exactly 1 stop call for the worker

  # A home the test build can't use ends the command, so that a scenario that
  # gets it wrong never reads the real session records instead.
  @critical
  Scenario: the test build refuses to run with a session records home it can't use
    When I set env "NIWA_TEST_CALLER_RECORDS_HOME" to "not/absolute"
    And I run "niwa workspace list"
    Then the exit code is 1
    And the error output contains "NIWA_TEST_CALLER_RECORDS_HOME"
