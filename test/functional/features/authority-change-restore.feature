Feature: destroy, resume and reset keep a session's authority and its history
  An instance's authority record goes with the instance, and the copy the
  workspace root keeps outlives it. When niwa resume restores a destroyed
  instance, or niwa reset recreates one, the record is written back from that
  copy, every change, its history and a pending notice included. A copy that
  can't be used restores nothing: one warning names the dispatch, and the
  session runs without a record rather than with a guessed one.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --grant merge-pr --detach TASK-ONE"

  @critical
  Scenario: a destroyed worker resumed with a prompt gets its widened authority and one pending notice back
    Given the retask worker is busy mid-turn
    When I run the change "niwa authority change --session {session} --add close-issue" at a terminal
    Then the exit code is 9
    And the output contains "notice pending: busy"
    And the worker's authority record owes 1 notice
    Given the retask worker ends its turn and its job entry is gone
    When I destroy the worker's instance from the workspace root
    Then the exit code is 0
    And the worker's instance is gone
    When I resume the worker by instance name with "RESUME-ONE"
    Then the exit code is 0
    And the error output contains "wasn't restored" 0 times
    And the worker's instance record is byte-identical to the root copy
    And the worker's authority record holds 1 change adding "close-issue"
    And the worker's authority record owes 0 notices
    And the worker's last prompt holds one notice
    And the worker's last prompt holds "added close-issue" before "RESUME-ONE"
    When I run the check "niwa authority check --session {session} -C {instance} --point close-issue"
    Then the output contains "point close-issue: decider session"
    When I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker's transcript ends with "FOLLOW-UP-ONE"
    And the worker's authority record owes 0 notices
    Given the retask worker ends its turn and its job entry is gone
    When I destroy the worker's instance from the workspace root
    Then the exit code is 0
    When I resume the worker by instance name with "RESUME-TWO"
    Then the exit code is 0
    And the worker's instance record is byte-identical to the root copy
    And the worker's authority record holds 1 change adding "close-issue"
    And the worker's authority record owes 0 notices
    And the worker's transcript ends with "RESUME-TWO"

  Scenario: a reset instance keeps its record and the change history
    When I run the change "niwa authority change --session {session} --add close-issue" at a terminal
    Then the exit code is 0
    And the output contains "notice delivered"
    Given the retask worker ends its turn and its job entry is gone
    When I reset the worker's instance from the workspace root
    Then the exit code is 0
    And the error output contains "wasn't restored" 0 times
    And the worker's instance record is byte-identical to the root copy
    And the worker's authority record holds 1 change adding "close-issue"
    And the worker's authority record owes 0 notices
    When I run the check "niwa authority check --session {session} -C {instance} --point close-issue"
    Then the output contains "point close-issue: decider session"

  Scenario: a corrupted root copy restores nothing and says so once
    When I run the change "niwa authority change --session {session} --add close-issue" at a terminal
    Then the exit code is 0
    Given the retask worker ends its turn and its job entry is gone
    When I destroy the worker's instance from the workspace root
    Then the exit code is 0
    Given the worker's root authority copy is corrupted
    When I resume the worker by instance name with "RESUME-ONE"
    Then the exit code is 0
    And the error output contains "wasn't restored" 1 time
    And the restore warning names the worker's dispatch once
    And the worker's instance has no authority record
    And the worker's transcript ends with "RESUME-ONE"
