Feature: a change niwa can't tell a session now waits for its next wake
  A change to a session that can't be told now (busy mid-turn, held for a
  person, or any other retask refusal) still stands: niwa authority change
  prints "notice pending: <word>" and exits 9, apart from a told change's 0
  and a refusal's 1, and niwa authority check answers from the new authority
  at once. The next niwa wake of that session (a retask, a
  watch or observer wake, or a resume) delivers one notice of every pending
  change, in order, exactly once. A worker whose model was switched after
  launch is told like any other.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --grant merge-pr --detach TASK-ONE"

  @critical
  Scenario: two changes to a busy worker are told once, in order, when it is resumed
    Given the retask worker is busy mid-turn
    When I run the change "niwa authority change --session {session} --add close-issue" at a terminal
    Then the exit code is 9
    And the output contains "added close-issue"
    And the output contains "notice pending: busy"
    And the error output contains "the change stands"
    And the error output contains "niwa retask --interrupt"
    And the error output contains "doesn't queue" 0 times
    And the last command woke nothing
    And the worker's authority record owes 1 notice
    When I run the check "niwa authority check --session {session} -C {instance} --point close-issue"
    Then the output contains "point close-issue: decider session"
    When I run the change "niwa authority change --session {session} --remove merge-pr --json" at a terminal
    Then the exit code is 9
    # At a terminal standard error shares the pty with standard output, so
    # the stream holds the one result document and the notice line: no
    # refusal follows the result. The unit test reads standard output alone.
    And the error output contains "niwa.authority.change/v1" 1 time
    And no output contains "niwa.refusal/v1"
    And the output contains '"notice":{"state":"pending","reason":"busy"}'
    And the last command woke nothing
    And the worker's authority record owes 2 notices
    When I run the check "niwa authority check --json --session {session} -C {instance}"
    Then the output contains '"untold_changes": 2'
    And the worker's authority record owes 2 notices
    Given the retask worker ends its turn and its job entry is gone
    When I resume the worker by instance name with "RESUME-ONE"
    Then the exit code is 0
    And the worker's last prompt holds one notice
    And the worker's last prompt holds "added close-issue" before "removed merge-pr"
    And the worker's last prompt holds "removed merge-pr" before "RESUME-ONE"
    And the worker's last prompt contains "Authorities held now: close-issue"
    And the worker's authority record owes 0 notices
    When I run the check "niwa authority check --json --session {session} -C {instance}"
    Then the output contains '"untold_changes": 0'
    When I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker's transcript ends with "FOLLOW-UP-ONE"
    And the worker's authority record owes 0 notices

  Scenario: a worker whose model was switched after launch is told of a change
    Given the retask worker's saved model is switched to "sonnet"
    When I run the change "niwa authority change --session {session} --add close-issue" at a terminal
    Then the exit code is 0
    And the output contains "notice delivered"
    And the worker's last prompt contains "added close-issue"
    And the worker's authority record owes 0 notices

  Scenario: a change to a session held for a person waits for the retask after the hold
    Given the retask worker sets a hold with reason "need the API key"
    When I run the change "niwa authority change --session {session} --add close-issue" at a terminal
    Then the exit code is 9
    And the output contains "notice pending: held-for-person"
    And the last command woke nothing
    And the worker's authority record owes 1 notice
    When I clear the retask worker's hold from outside
    Then the exit code is 0
    When I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker's last prompt holds "added close-issue" before "FOLLOW-UP-ONE"
    And the worker's authority record owes 0 notices
    When I retask the worker by instance name with "FOLLOW-UP-TWO"
    Then the exit code is 0
    And the worker's transcript ends with "FOLLOW-UP-TWO"
