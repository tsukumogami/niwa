Feature: niwa apply through a link keeps the files it writes
  A workspace can be reached through a symbolic link, and its instances record
  the files niwa manages under the path a command was given. `niwa apply` under
  the other spelling writes the same files again and must not take the earlier
  records for files it no longer produces.

  Runs offline against the localGitServer bare-repo fake; no GitHub access.

  Issue: #1936

  @critical @apply-through-link
  Scenario: applying through a link, and then at the real path, keeps every managed file
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "app" exists
    And a config repo "linkws" exists with body:
      """
      [workspace]
      name = "linkws"

      [groups.tools]

      [repos.app]
      url = "{repo:app}"
      group = "tools"

      [env.vars]
      GREETING = "hi"
      """
    When I run niwa init from config repo "linkws"
    Then the exit code is 0
    When I run "niwa create linkws"
    Then the exit code is 0
    And the file ".claude/settings.json" in instance "linkws" contains "hooks"
    And the file "tools/app/.claude/settings.local.json" exists in instance "linkws"
    And the file "tools/app/.local.env" exists in instance "linkws"
    When I run "niwa apply" from instance "linkws" through a link to the workspace root
    Then the exit code is 0
    And the file ".claude/settings.json" in instance "linkws" contains "hooks"
    And the file "tools/app/.claude/settings.local.json" exists in instance "linkws"
    And the file "tools/app/.local.env" exists in instance "linkws"
    When I run "niwa apply" from directory "linkws" under workspace "."
    Then the exit code is 0
    And the file ".claude/settings.json" in instance "linkws" contains "hooks"
    And the file "tools/app/.claude/settings.local.json" exists in instance "linkws"
    And the file "tools/app/.local.env" exists in instance "linkws"
