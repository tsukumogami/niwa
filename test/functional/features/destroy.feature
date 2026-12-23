Feature: niwa destroy contextual mode dispatch
  `niwa destroy` is a contextual command. From inside an instance, it
  destroys the enclosing instance and lands the shell at the workspace
  root via NIWA_RESPONSE_FILE. From the workspace root with a name, it
  destroys the named instance (no shell cd). From the workspace root
  with no name, it shows a picker (or destroys directly when only one
  instance exists, or deletes the empty workspace). With --workspace at the
  workspace root, it wipes the entire workspace after a non-pushed-work
  scan.

  Design: docs/designs/current/DESIGN-niwa-destroy.md

  # --- Critical paths: routing matrix and landing-path emit ---

  @critical
  Scenario: destroy from inside an instance lands at workspace root
    Given a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    And I set env "NIWA_RESPONSE_FILE" to a temp path
    When I run "niwa destroy" from instance "myws" of workspace "myws"
    Then the exit code is 0
    And the instance "myws" of workspace "myws" does not exist
    And the response file contains the path to workspace "myws"

  # Named destroy from the root, with and without --force, is the teardown form
  # scripts rely on. root-scope-safety.feature pins it alongside the refusals
  # of a bare --force and of a stray cwd.
  @critical
  Scenario: destroy by name from workspace root preserves today's flow (no cd)
    Given a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    And an instance "myws-2" of workspace "myws" exists with repos ""
    And I set env "NIWA_RESPONSE_FILE" to a temp path
    When I run "niwa destroy myws" from workspace "myws"
    Then the exit code is 0
    And the instance "myws" of workspace "myws" does not exist
    And the response file is empty

  # destroy places its caller before anything else, as cleanup does: a caller
  # with no terminal and no dispatched session is neither a person nor a
  # session with a dispatch subtree, so --force or not, nothing is removed.
  # reset holds the same caller to the same rule.
  @critical
  Scenario: destroy and reset refuse a caller they can't place, with or without --force
    Given a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    When I run "niwa destroy myws" from workspace "myws" with no terminal
    Then the exit code is not 0
    And the error output contains "niwa can't place this caller"
    And the error output contains "from a terminal outside any agent session"
    And the instance "myws" of workspace "myws" exists
    When I run "niwa destroy --force myws" from workspace "myws" with no terminal
    Then the exit code is not 0
    And the instance "myws" of workspace "myws" exists
    When I run "niwa destroy --workspace --confirm myws" from workspace "myws" with no terminal
    Then the exit code is not 0
    And the error output contains "only a person destroys a whole workspace"
    And the instance "myws" of workspace "myws" exists
    When I run "niwa reset myws" from workspace "myws" with no terminal
    Then the exit code is not 0
    And the error output contains "niwa can't place this caller"
    And the error output contains "nothing was reset"
    And the instance "myws" of workspace "myws" exists
    When I run "niwa reset --force myws" from workspace "myws" with no terminal
    Then the exit code is not 0
    And the error output contains "nothing was reset"
    And the instance "myws" of workspace "myws" exists

  @critical
  Scenario: destroy with no arg from workspace root with single instance skips picker
    Given a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    And I set env "NIWA_RESPONSE_FILE" to a temp path
    When I run "niwa destroy" from workspace "myws"
    Then the exit code is 0
    And the instance "myws" of workspace "myws" does not exist
    And the response file is empty

  @critical
  Scenario: workspace-self-destroy via --workspace on a clean workspace lands at parent
    Given a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    And I set env "NIWA_RESPONSE_FILE" to a temp path
    When I run "niwa destroy --workspace --confirm myws" from workspace "myws"
    Then the exit code is 0
    And the workspace "myws" does not exist
    And the response file contains the path to the parent of workspace "myws"

  @critical
  Scenario: workspace-self-destroy removes the workspace's registry entry and keeps the rest of the config
    Given the niwa machine config is replaced with:
      """
      # kept by hand
      [global.admission]
      disk_floor_gib = 1

      [registry.otherws]
      source = "/elsewhere/otherws/.niwa/workspace.toml"
      root = "/elsewhere/otherws"
      """
    And a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    When I run "niwa destroy --workspace --confirm myws" from workspace "myws"
    Then the exit code is 0
    And the workspace "myws" does not exist
    And the registry has no workspace "myws"
    And the niwa machine config contains the text:
      """
      # kept by hand
      [global.admission]
      disk_floor_gib = 1

      [registry.otherws]
      source = "/elsewhere/otherws/.niwa/workspace.toml"
      root = "/elsewhere/otherws"
      """
    And the error output contains "Removed registry entry: myws"

  Scenario: config unset registry removes a stale entry and keeps the rest of the config
    Given the niwa machine config is replaced with:
      """
      # kept by hand
      [global.admission]
      disk_floor_gib = 1

      [registry.gone]
      source = "/nowhere/gone/.niwa/workspace.toml"
      root = "/nowhere/gone"

      [registry.otherws]
      source = "/elsewhere/otherws/.niwa/workspace.toml"
      root = "/elsewhere/otherws"
      """
    When I run "niwa config unset registry gone"
    Then the exit code is 0
    And the registry has no workspace "gone"
    And the niwa machine config contains the text:
      """
      # kept by hand
      [global.admission]
      disk_floor_gib = 1

      [registry.otherws]
      source = "/elsewhere/otherws/.niwa/workspace.toml"
      root = "/elsewhere/otherws"
      """

  # --- Standard scenarios: rejection paths ---

  Scenario: destroy with name from inside an instance is rejected
    Given a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    When I run "niwa destroy other-name" from instance "myws" of workspace "myws"
    Then the exit code is not 0
    And the error output contains "instance name is only valid from the workspace root"
    And the instance "myws" of workspace "myws" exists

  Scenario: destroy with no arg from workspace root with multiple instances refuses without a TTY
    Given a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    And an instance "myws-2" of workspace "myws" exists with repos ""
    When I run "niwa destroy" from workspace "myws"
    Then the exit code is not 0
    And the error output contains "not running in a terminal"
    And the instance "myws" of workspace "myws" exists
    And the instance "myws-2" of workspace "myws" exists

  Scenario: destroy with unknown name from workspace root lists available instances
    Given a registered workspace "myws" exists
    And an instance "myws" of workspace "myws" exists with repos ""
    And an instance "myws-2" of workspace "myws" exists with repos ""
    When I run "niwa destroy nonexistent" from workspace "myws"
    Then the exit code is not 0
    And the error output contains "available instances:"
    And the error output contains "myws"
    And the error output contains "myws-2"
    And the instance "myws" of workspace "myws" exists
