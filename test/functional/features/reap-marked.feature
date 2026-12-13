Feature: niwa reap removes a stopped unit once the over command marks it
  A dispatched session that stopped stays listed in Claude Code, so a reap
  keeps its instance. With [session.over] configured, the reap asks the
  command whether the unit's work is over; exit 0 marks the unit. A marked
  unit goes through the same removal rule as a deleted session's, with its
  launch record required, and its session is removed with one claude rm and
  no force flag once its instance is gone. The launch record stays.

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
      command = "exit 0"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    When I run "niwa dispatch mark-and-reap --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file

  @critical
  Scenario: niwa reap marks a stopped dispatched unit and reaps it in one pass
    Given the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" has exited
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And no dispatch-origin mapping remains
    And the fake claude removed session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    And the launch record of session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" still exists

  Scenario: niwa reap keeps a marked unit with no launch record
    Given the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" has exited
    And the launch record of session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" is removed
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "no launch record"
    And the fake claude removed no session
    And the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" is still listed
