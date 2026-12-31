Feature: niwa never removes an instance on the workspace's list
  niwa protect puts an instance on a list outside every instance. While it's
  there, destroy and reset refuse it with any flag, and the workspace can't be
  removed whole.

  @critical
  Scenario: a protected instance stays, whatever flags a removal is given
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "keepws" exists with body:
      """
      [workspace]
      name = "keepws"
      """
    When I run niwa init from config repo "keepws"
    Then the exit code is 0
    When I run "niwa create keepws"
    Then the exit code is 0
    And the instance "keepws" exists

    When I run "niwa protect elsewhere --reason notes" from workspace root
    Then the exit code is not 0
    When I run "niwa protect keepws --reason notes" from workspace root
    Then the exit code is 0
    And the output contains "keepws is protected"
    When I run "niwa list" from workspace root
    Then the exit code is 0
    And the output contains "keepws (protected)"

    When I run "niwa destroy keepws --force" from workspace root
    Then the exit code is not 0
    And the error output contains "keepws is protected"
    And the instance "keepws" exists
    When I run "niwa reset keepws --force" from workspace root
    Then the exit code is not 0
    And the error output contains "keepws is protected"
    And the instance "keepws" exists
    When I run "niwa destroy --workspace --force --confirm keepws" from workspace root
    Then the exit code is not 0
    And the error output contains "keepws"
    And the instance "keepws" exists
