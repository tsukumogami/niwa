Feature: niwa list shows what the last removal pass found for each unit
  The removal pass leaves a unit record in every unit it reached and didn't
  remove. niwa list reads it back: a line under the instance's name, and a
  unit object on the instance in --json. niwa reap and niwa dispatch print
  the counts the records add up to on standard error.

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
      command = "echo 'pull request open'; exit 1"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2"
    When I run "niwa dispatch list-unit --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the error output contains "stopped units not retired"

  @critical
  Scenario: a stopped unit the over command says isn't over is listed with its reason
    Given the dispatch session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" has exited
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: reaped 0 units, trimmed 0 build trees, kept 0 (0 held, 0 could not check); 1 stopped unit not retired"
    And the error output contains "0 kept-set entries due; 0 units not reached (niwa list)"
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the output contains "not over: pull request open"
    When I run "niwa list --json" from the workspace root
    Then the exit code is 0
    And the output contains "not-over"
    And the output contains "not_over"
    And the output contains "kept_by"
