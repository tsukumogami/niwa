Feature: a session that holds for a person is left alone by niwa retask
  A dispatched session that can't go on until a person answers records a hold
  with `niwa wait set`. `niwa retask` refuses it with held-for-person before it
  stops anything, and a person lifts the hold from outside with
  `niwa wait clear --session`, after which the session takes its follow-up.

  These scenarios run the compiled binary against the copy-rule stub of
  Claude Code (internal/testutil/claudestub). The hold record is written
  directly, because the command that sets one runs inside the worker.

  @critical
  Scenario: niwa retask refuses a held session and takes it again once the hold is cleared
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
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And the retask worker sets a hold with reason "need the API key"
    And I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 1
    And the error output contains "held-for-person"
    And the error output contains "need the API key"
    And the last retask stopped nothing
    When I clear the retask worker's hold from outside
    Then the exit code is 0
    And the retask worker's hold is gone
    When I retask the worker by instance name with "FOLLOW-UP-TWO"
    Then the exit code is 0
    And the worker's transcript ends with "FOLLOW-UP-TWO"
