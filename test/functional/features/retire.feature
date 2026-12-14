Feature: niwa retire marks a stopped dispatched unit over and removes it
  A person who knows a stopped dispatched session's work is done runs niwa
  retire from outside the workspace's instances. It writes the unit's mark and
  takes the unit through the same removal a reap pass gives a marked unit, the
  launch record required. A removed unit's launch record stays; a kept unit
  keeps its mark and retire says what kept it.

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
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    When I run "niwa dispatch retire-me --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file

  @critical
  Scenario: niwa retire removes a stopped, clean dispatched unit
    Given the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" has exited
    When I run "niwa retire e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" from the workspace root
    Then the exit code is 0
    And the output contains "niwa: retired"
    And the output contains "and removed it"
    And the dispatch instance no longer exists
    And no dispatch-origin mapping remains
    And the fake claude removed session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    And the launch record of session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" still exists

  Scenario: niwa retire keeps a unit with no launch record and says why
    Given the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" has exited
    And the launch record of session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" is removed
    When I run "niwa retire e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" from the workspace root
    Then the exit code is 0
    And the output contains "kept by records: no launch record"
    And the dispatch instance still exists
    And the fake claude removed no session
    And the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" is still listed
