Feature: niwa authority change adds an authority to a running session and tells it
  A person adds an authority to a dispatched session while it runs, from a
  terminal or through a program that has none. The change is written to both copies of the session's authority
  record, the check reads it on its next call, and the same session is woken
  once with a notice of it. An agent session niwa can't match to one it
  dispatched changes nothing.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --grant merge-pr --detach TASK-ONE"

  @critical
  Scenario: a person at a terminal adds close-issue and the same session is told once
    When I run the change "niwa authority change --session {session} --add close-issue" at a terminal
    Then the exit code is 0
    And the output contains "added close-issue"
    And the output contains "notice delivered"
    When I run the check "niwa authority check --session {session} -C {instance} --point close-issue"
    Then the exit code is 0
    And the output contains "session: bound to dispatch"
    And the output contains "grant: merge-pr (dispatch), close-issue (dispatch)"
    And the output contains "point close-issue: decider session"
    When I run the check "niwa authority check --session {session} -C {instance} --point merge-pr"
    Then the output contains "point merge-pr: decider session"
    And the worker's last prompt contains "Authorities held now: merge-pr, close-issue"
    And the worker's last prompt contains "Level: autonomous"
    And the worker's last prompt contains "Roles: none"
    And the worker's last prompt contains "added close-issue"
    And the worker is still one session under its dispatch handle
    And the worker's authority record holds one change by a person adding "close-issue"
    And the worker's authority record has noticed equal to its history length
    When I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker's transcript ends with "FOLLOW-UP-ONE"
    And the worker's authority record has noticed equal to its history length

  @critical
  Scenario: a program with no terminal narrows a session's grant and widens it again
    When I run the change "niwa authority change --session {session} --remove merge-pr" with no controlling terminal
    Then the exit code is 0
    And the output contains "removed merge-pr"
    When I run the check "niwa authority check --session {session} -C {instance} --point merge-pr"
    Then the output contains "point merge-pr: decider person"
    When I run the change "niwa authority change --session {session} --add close-issue" with no controlling terminal
    Then the exit code is 0
    And the output contains "added close-issue"
    When I run the check "niwa authority check --session {session} -C {instance} --point close-issue"
    Then the output contains "point close-issue: decider session"
    And the worker's authority record holds 2 changes by a person with no terminal

  Scenario: an agent session with no caller key is refused and nothing changes
    Given I note the worker's authority records
    When I run the change "niwa authority change --session {session} --add close-issue" at a terminal under an agent process with its variables removed
    Then the exit code is 1
    And the error output contains "caller-unplaced"
    And the worker's authority records are unchanged
    And the last command woke nothing
