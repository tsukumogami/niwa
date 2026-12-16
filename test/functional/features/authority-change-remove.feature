Feature: niwa authority change removes an authority and moves the level
  A person at a terminal moves a running session's level and removes an
  authority it holds through a role. The check reads each change on its next
  call, a removal holds after the config gives the authority to another role
  the session holds, and niwa authority show lists every change.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with authority fixture "change-two-roles"
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --role reviewer --role closer --level strict --detach TASK-ONE"

  Scenario: a person moves the level both ways and removes a role's authority for good
    When I run the check "niwa authority check --session {session} -C {instance} --point merge-pr"
    Then the exit code is 0
    And the output contains "point merge-pr: decider person"
    When I run the change "niwa authority change --session {session} --level autonomous" at a terminal
    Then the exit code is 0
    And the output contains "level strict -> autonomous"
    And the output contains "notice delivered"
    When I run the check "niwa authority check --session {session} -C {instance} --point merge-pr"
    Then the output contains "level: autonomous from change"
    And the output contains "point merge-pr: decider session"
    When I run the change "niwa authority change --session {session} --level strict" at a terminal
    Then the exit code is 0
    And the output contains "level autonomous -> strict"
    When I run the check "niwa authority check --session {session} -C {instance} --point merge-pr"
    Then the output contains "point merge-pr: decider person, author exclusion on (change)"
    When I run the change "niwa authority change --session {session} --level autonomous" at a terminal
    Then the exit code is 0
    When I run the change "niwa authority change --session {session} --remove merge-pr --reason handed-to-the-coordinator" at a terminal
    Then the exit code is 0
    And the output contains "removed merge-pr"
    And the output contains "doesn't cancel an action the session already started"
    And the output contains "notice delivered"
    And the worker's last prompt contains "removed merge-pr; your next attempt at it will be refused"
    And the worker's last prompt contains "Authorities held now: close-issue"
    And the worker's last prompt contains "Roles: closer, reviewer"
    When I run the check "niwa authority check --session {session} -C {instance} --point merge-pr --point close-issue"
    Then the output contains "grant: close-issue (role closer)"
    And the output contains "point merge-pr: decider person, author exclusion on (holds close-issue; needs merge-pr)"
    And the output contains "point close-issue: decider session"
    Given the workspace root's config becomes "change-two-roles-moved"
    When I run the check "niwa authority check --session {session} -C {instance} --point merge-pr --point close-issue"
    Then the output contains "point merge-pr: decider person, author exclusion on (holds close-issue; needs merge-pr)"
    And the output contains "point close-issue: decider session"
    Given I note the worker's authority records
    When I run the change "niwa authority change --session {session} --remove merge-pr" at a terminal
    Then the exit code is 0
    And the output contains "no change"
    And the worker's authority records are unchanged
    And the last command woke nothing
    When I run the check "niwa authority show -C {instance}"
    Then the exit code is 0
    And the output contains "held now: close-issue (role closer, role reviewer)"
    And the output contains "roles held: closer, reviewer"
    And the output contains "withheld: merge-pr"
    And the output contains "by a person via terminal: level strict -> autonomous"
    And the output contains "by a person via terminal: level autonomous -> strict"
    And the output contains 'by a person via terminal: removed merge-pr; reason "handed-to-the-coordinator"'
    When I run the check "niwa authority show --json -C {instance}"
    Then the exit code is 0
    And the output contains '"level_source": "change"'
    And the output contains '"withheld": ['
    And the output contains '"to": "strict"'
