Feature: Apply and create explain an interrupted workspace configuration refresh

  Background:
    Given a clean niwa environment
    And a registered workspace "team" exists
    And an instance "alpha" of workspace "team" exists with repos ""
    And a local file "team/.niwa/instance.json" with content "{}" exists under the workspace root
    And I remove ".niwa/workspace.toml" under workspace root "team"

  @critical
  Scenario Outline: <command> names both folders and leaves them alone
    Given a local file "team/.niwa.prev/workspace.toml" with content "[workspace]" exists under the workspace root
    When I run "niwa <command>" from instance "alpha" of workspace "team"
    Then the exit code is 1
    And the error output contains ".niwa has no workspace.toml"
    And the error output contains ".niwa.prev is beside it"
    And the file ".niwa/instance.json" under workspace root "team" contains "{}"
    And the file ".niwa/workspace.toml" does not exist under workspace root "team"
    And the file ".niwa.prev/workspace.toml" under workspace root "team" contains "[workspace]"

    Examples:
      | command     |
      | apply team  |
      | create team |
      | apply       |

  @critical
  Scenario Outline: <command> keeps its usual error without a previous folder
    When I run "niwa <command>" from instance "alpha" of workspace "team"
    Then the exit code is 1
    And the error output contains "<message>"
    And the error output does not contain ".niwa.prev"

    Examples:
      | command     | message                                  |
      | apply team  | reading config:                          |
      | create team | reading config:                          |
      | apply       | could not locate workspace configuration |
