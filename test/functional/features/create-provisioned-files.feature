@create-provisioned-files
Feature: niwa create records the files provisioning leaves outside the repositories
  niwa create's plugin pre-warm writes .claude/settings.local.json at the
  instance root. create records it as niwa's own file, with its hash, so the
  removal rule doesn't keep an instance that holds nothing else. The record
  doesn't loosen the rule: the file once changed, or a file added after
  provisioning, still keeps the instance.

  The suite's fake claude stands in for the pre-warm. The repository's remote
  is a file URL on the local git server, which the removal rule refuses
  unless NIWA_TEST_REMOVAL_FILE_REMOTES is set.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a fake claude for plugin pre-warming
    And the GitHub marketplace "acme/skills" publishes release "v1.0.0"
    And a source repo "app" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [groups.tools]

      [claude]
      plugins = ["skills-kit@skills"]

      [[claude.marketplaces]]
      source = "acme/skills"

      [repos.app]
      url = "{repo:app}"
      group = "tools"
      """
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa create ws"
    Then the exit code is 0
    And the file ".claude/settings.local.json" exists in instance "ws"

  @critical
  Scenario: An untouched instance from niwa create is destroyed without --force
    When I run "niwa destroy ws" from workspace root
    Then the exit code is 0
    And the instance "ws" does not exist

  @critical
  Scenario: A changed pre-warm file keeps the instance
    When I append "{}" to file ".claude/settings.local.json" in instance "ws"
    And I run "niwa destroy ws" from workspace root
    Then the exit code is not 0
    And the error output contains "files outside every repository: .claude/settings.local.json"
    And the instance "ws" exists

  @critical
  Scenario: A file added after provisioning keeps the instance
    Given a file "notes.md" is written under workspace root "ws" with content "the person's notes"
    When I run "niwa destroy ws" from workspace root
    Then the exit code is not 0
    And the error output contains "files outside every repository: notes.md"
    And the instance "ws" exists
