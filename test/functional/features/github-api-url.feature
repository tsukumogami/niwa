Feature: The GitHub API address is checked before it's used
  NIWA_GITHUB_API_URL says where niwa sends its GitHub requests, and the
  token with them. A command that is about to use an address the check
  refuses stops before it asks or writes anything, and doesn't print the
  address.

  @critical
  Scenario: create refuses a bad GitHub API address and makes nothing
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I set env "NIWA_GITHUB_API_URL" to "https://someone:hunter2@ghe.example/api/v3"
    And I run "niwa create myws"
    Then the exit code is not 0
    And the error output contains "NIWA_GITHUB_API_URL must not carry a user or password"
    And the error output does not contain "hunter2"
    And the error output does not contain "ghe.example"
    And the instance "myws" does not exist
    When I set env "NIWA_GITHUB_API_URL" to ""
    And I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws" exists
