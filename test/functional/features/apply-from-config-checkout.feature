Feature: niwa apply from inside a checkout of a config repository binds the instance's workspace
  A workspace can list a configuration repository among its repos, so an
  instance holds a checkout of it whose source carries its own
  .niwa/workspace.toml. `niwa apply` run from inside that checkout scopes to
  the enclosing instance and applies the workspace root's config, never the
  checkout's.

  Runs offline against the localGitServer bare-repo fake; no GitHub access.

  @critical @checkout-config
  Scenario: apply from inside a config-repo checkout applies the workspace root's config
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "decoy" exists
    And a config repo "dotniwa" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.decoy]
      url = "{repo:decoy}"
      group = "tools"
      """
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.dotniwa]
      url = "{repo:dotniwa}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    And the file "tools/dotniwa/.niwa/workspace.toml" exists in instance "myws"
    When I run "niwa apply" from directory "tools/dotniwa" under workspace "myws"
    Then the exit code is 0
    And the file "tools/decoy" does not exist in instance "myws"
    When I run "niwa apply" from directory "tools/dotniwa/.niwa" under workspace "myws"
    Then the exit code is 0
    And the file "tools/decoy" does not exist in instance "myws"
