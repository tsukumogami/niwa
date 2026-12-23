Feature: niwa reap holds the over command to its contract
  With [session.over] configured, the reap asks the command whether each
  stopped unit's work is over. Exit 0 is over and niwa writes the retire
  mark itself; exit 1 is not over; anything else, a command that can't be
  found or one its deadline ends, is unknown and keeps the unit. A mark the
  command writes itself doesn't stand. The command here is a small sh
  script each scenario writes, so the contract is tested with nothing but
  /bin/sh. list-unit.feature covers exit 1 with its reason, and
  reap-marked.feature an exit 0 that lets a clean unit be reaped.

  The suite's repositories are local bare repositories reached by file URL,
  which the rule's git calls refuse outside the test build, so each scenario
  admits them with NIWA_TEST_REMOVAL_FILE_REMOTES.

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

      [session.over]
      command = '"$HOME/over-command"'
      timeout = "2s"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e3e3e3e3-e3e3-4e3e-8e3e-e3e3e3e3e3e3"
    When I run "niwa dispatch over-contract --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the dispatch session "e3e3e3e3-e3e3-4e3e-8e3e-e3e3e3e3e3e3" has exited

  Scenario: an over answer writes niwa's mark and keeps the reason, and the rule still keeps unpushed work
    Given the over command is a script that runs:
      """
      echo "some progress"
      echo "merged upstream"
      exit 0
      """
    And repo "tools/myapp" of the dispatch instance has an unpushed commit
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the dispatch instance carries a retire mark
    When I run "niwa list --json" from the workspace root
    Then the exit code is 0
    And the listed unit of the dispatch instance has answer "over"
    And the listed unit of the dispatch instance has exit 0
    And the listed unit of the dispatch instance has reason "merged upstream"
    And the listed unit of the dispatch instance has retired true
    And the output does not contain "some progress"

  Scenario: another exit code is unknown and keeps the unit without a mark
    Given the over command is a script that runs:
      """
      echo "can't tell"
      exit 2
      """
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the dispatch instance carries no retire mark
    When I run "niwa list --json" from the workspace root
    Then the exit code is 0
    And the listed unit of the dispatch instance has answer "unknown"
    And the listed unit of the dispatch instance has exit 2
    And the listed unit of the dispatch instance has reason "can't tell"
    And the listed unit of the dispatch instance has retired false

  Scenario: a mark the command writes itself is removed when it doesn't answer over
    Given the over command is a script that runs:
      """
      printf '{"schema":"niwa.retire/v1","marked_at":"%s"}\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$NIWA_REMOVE_PATH/.niwa/retired.json" || exit 3
      test -s "$NIWA_REMOVE_PATH/.niwa/retired.json" || exit 3
      echo "wrote my own mark"
      exit 1
      """
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the dispatch instance carries no retire mark
    When I run "niwa list --json" from the workspace root
    Then the exit code is 0
    And the listed unit of the dispatch instance has answer "not_over"
    And the listed unit of the dispatch instance has reason "wrote my own mark"
    And the listed unit of the dispatch instance has retired false

  Scenario: a command that doesn't exist answers unknown and keeps the unit
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the dispatch instance carries no retire mark
    When I run "niwa list --json" from the workspace root
    Then the exit code is 0
    And the listed unit of the dispatch instance has answer "unknown"
    And the listed unit of the dispatch instance has exit 127
    And the listed unit of the dispatch instance has note "the over command exited with status 127"
    And the listed unit of the dispatch instance has retired false

  Scenario: a command its deadline ends answers unknown, and the pass goes on to the next unit
    Given I remember the dispatch instance as "slow"
    And a fake claude for dispatch with session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4"
    When I run "niwa dispatch over-contract-2 --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the dispatch session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4" has exited
    And I remember the dispatch instance as "done"
    Given the over command is a script that runs:
      """
      case $NIWA_SESSION_IDS in
      *e3e3e3e3-e3e3-4e3e-8e3e-e3e3e3e3e3e3*) sleep 30 ;;
      esac
      echo "work landed"
      exit 0
      """
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the instance remembered as "slow" still exists
    And the instance remembered as "slow" carries no retire mark
    And the instance remembered as "done" no longer exists
    When I run "niwa list --json" from the workspace root
    Then the exit code is 0
    And the listed unit of the instance remembered as "slow" has answer "unknown"
    And the listed unit of the instance remembered as "slow" has note "the over command timed out after 2s"
    And the listed unit of the instance remembered as "slow" leaves out exit
    And the listed unit of the instance remembered as "slow" has retired false
