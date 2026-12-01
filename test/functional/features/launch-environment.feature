Feature: niwa dispatch: a caller's launch environment
  `niwa dispatch --environment <file|->` reads a JSON document naming PATH
  directories and plugin directories. The PATH directories go first on the
  worker's PATH, ahead of niwa's own, in its process environment and in the
  settings document's env block. Each plugin directory is passed to Claude
  Code as its own --plugin-dir pair after the settings document. The launch
  record keeps both lists and the PATH they were put in front of, so
  `niwa resume` starts the worker with the same ones. A dispatch without
  --environment launches what it always did.

  The fake claude records the launch argv and its own PATH, and the steps
  read the settings document out of the argv.

  @launch-environment
  Scenario: a worker gets the caller's PATH and plugin directories and keeps them across a resume
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    And a launch environment naming a PATH directory and the plugin "carried"
    When I dispatch "carry-env" with the launch environment from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the fake claude's last launch carried the launch environment
    And the launch record carries the launch environment
    When the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" has exited
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And no dispatch instance remains
    Given the Claude transcript of the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" is kept
    When I run "niwa resume e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" from the workspace root
    Then the exit code is 0
    And the output contains "Resumed session e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    And the fake claude's last launch resumed session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    And the fake claude's last launch carried the launch environment
    Given a fake claude for dispatch with session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2"
    When I run "niwa dispatch plain --detach" from the workspace root
    Then the exit code is 0
    And the fake claude's last launch carried no launch environment
    And the launch record of session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" has no launch environment
