Feature: [claude] leave_user_config leaves the Claude Code configuration alone
  With [claude] leave_user_config = true, in the workspace config or its
  overlay, niwa writes nothing to the developer's Claude Code configuration:
  no marketplace registration or registry update, no plugin install, record
  repair or prune, no install of niwa's own plugin, no trust entry added or
  withdrawn, and no plugin or marketplace keys in the settings it writes. A
  merged config that turns on both the setting and trust_instances is
  refused.

  Each scenario seeds the sandboxed HOME with the files niwa would otherwise
  change: a user config file with a hand-made trust entry, user settings, a
  known_marketplaces.json entry the marketplace reconcile would rewrite, and a
  plugin registry holding a dangling record the heal would remove and a
  record under the instance the destroy prune would remove. It snapshots the
  user config file, settings.json and the plugins/ tree (leaving out
  plugins/data/, which Claude Code creates itself) and compares them after
  each command. HOME is the scenario sandbox and CLAUDE_CONFIG_DIR is
  stripped, so the developer's own files are never read or written. Runs
  offline against the localGitServer bare-repo fake.

  niwa watch needs a pull request to stage, so its trust seeding and
  withdrawal are covered by the unit tests in internal/cli against a fake
  HOME instead.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a staged file ".claude-plugin/marketplace.json" with body:
      """
      {"name":"demo-market","plugins":[{"name":"demo","source":"./plugins/demo"}]}
      """
    And a staged file "plugins/demo/.claude-plugin/plugin.json" with body:
      """
      {"name":"demo","version":"0.1.0"}
      """
    And a source repo "mkt" exists with the staged files

  @critical @leave-user-config
  Scenario: create, apply, reset and destroy leave the Claude Code configuration byte-identical
    Given a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [groups.tools]

      [claude]
      leave_user_config = true
      plugins = ["demo@demo-market"]

      [[claude.marketplaces]]
      source = "repo:mkt/.claude-plugin/marketplace.json"

      [repos.mkt]
      url = "{repo:mkt}"
      group = "tools"
      """
    When I run niwa init from config repo "lucws"
    Then the exit code is 0
    Given a fake claude for plugin pre-warming
    And the Claude Code configuration in HOME holds a hand-made trust entry, settings and a stale marketplace entry
    And the plugin registry has records:
      | plugin           | projectPath                | installPath        |
      | demo@demo-market | {instance:lucws}/tools/mkt | {home}             |
      | demo@demo-market | {abs}/does/not/exist       | {abs}/gone/cache/a |
    And I snapshot the Claude Code configuration in HOME
    When I run "niwa create lucws"
    Then the exit code is 0
    And the instance "lucws" exists
    And instance "lucws" records leave_user_config
    And no settings document in instance "lucws" names a plugin or a marketplace
    And the Claude Code configuration in HOME matches its snapshot
    When I run "niwa apply lucws"
    Then the exit code is 0
    And the Claude Code configuration in HOME matches its snapshot
    When I run "niwa reset lucws" from workspace root
    Then the exit code is 0
    And instance "lucws" records leave_user_config
    And the Claude Code configuration in HOME matches its snapshot
    When I run "niwa destroy lucws" from workspace root
    Then the exit code is 0
    And the instance "lucws" does not exist
    And the Claude Code configuration in HOME matches its snapshot
    And the fake claude was never asked to change plugins

  @leave-user-config
  Scenario: the setting taken from the overlay alone takes effect
    Given a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [groups.tools]

      [claude]
      plugins = ["demo@demo-market"]

      [[claude.marketplaces]]
      source = "repo:mkt/.claude-plugin/marketplace.json"

      [repos.mkt]
      url = "{repo:mkt}"
      group = "tools"
      """
    And an overlay repo "lucws-overlay" exists with body:
      """
      [claude]
      leave_user_config = true
      """
    When I run niwa init from config repo "lucws" with overlay "lucws-overlay"
    Then the exit code is 0
    Given a fake claude for plugin pre-warming
    And the Claude Code configuration in HOME holds a hand-made trust entry, settings and a stale marketplace entry
    And the plugin registry has records:
      | plugin           | projectPath          | installPath        |
      | demo@demo-market | {abs}/does/not/exist | {abs}/gone/cache/a |
    And I snapshot the Claude Code configuration in HOME
    When I run "niwa create lucws"
    Then the exit code is 0
    And instance "lucws" records leave_user_config
    And no settings document in instance "lucws" names a plugin or a marketplace
    And the Claude Code configuration in HOME matches its snapshot
    And the fake claude was never asked to change plugins

  @critical @leave-user-config
  Scenario: dispatch leaves the Claude Code configuration byte-identical
    Given a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [groups.tools]

      [claude]
      leave_user_config = true
      plugins = ["demo@demo-market"]

      [[claude.marketplaces]]
      source = "repo:mkt/.claude-plugin/marketplace.json"

      [repos.mkt]
      url = "{repo:mkt}"
      group = "tools"
      """
    When I run niwa init from config repo "lucws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "abababab-abab-4bab-8bab-abababababab"
    And the Claude Code configuration in HOME holds a hand-made trust entry, settings and a stale marketplace entry
    And the plugin registry has records:
      | plugin           | projectPath          | installPath        |
      | demo@demo-market | {abs}/does/not/exist | {abs}/gone/cache/a |
    And I snapshot the Claude Code configuration in HOME
    When I run "niwa dispatch leave-task --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the dispatch instance records leave_user_config
    And the Claude Code configuration in HOME matches its snapshot

  @leave-user-config
  Scenario: session-start provisioning leaves the Claude Code configuration byte-identical
    Given a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [groups.tools]

      [claude]
      leave_user_config = true
      plugins = ["demo@demo-market"]

      [[claude.marketplaces]]
      source = "repo:mkt/.claude-plugin/marketplace.json"

      [repos.mkt]
      url = "{repo:mkt}"
      group = "tools"
      """
    When I run niwa init from config repo "lucws"
    Then the exit code is 0
    Given a fake claude for plugin pre-warming
    And a background job state exists for session "cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd"
    And the Claude Code configuration in HOME holds a hand-made trust entry, settings and a stale marketplace entry
    And I snapshot the Claude Code configuration in HOME
    When I pipe a SessionStart hook for session "cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd"
    Then the exit code is 0
    And the instance "lucws-cdcdcdcd-cdc" exists
    And instance "lucws-cdcdcdcd-cdc" records leave_user_config
    And the Claude Code configuration in HOME matches its snapshot
    And the fake claude was never asked to change plugins

  @leave-user-config
  Scenario: turning the setting on with trust off keeps the trust an earlier apply wrote
    Given a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [claude]
      trust_instances = true
      """
    When I run niwa init from config repo "lucws"
    Then the exit code is 0
    When I run "niwa create lucws"
    Then the exit code is 0
    And the Claude config in HOME trusts instance "lucws"
    And instance "lucws" records Claude trust with mode "created"
    When the config repo "lucws" is force-pushed to:
      """
      [workspace]
      name = "lucws"

      [claude]
      leave_user_config = true
      trust_instances = false
      """
    And I snapshot the Claude Code configuration in HOME
    And I run "niwa apply lucws"
    Then the exit code is 0
    And the Claude config in HOME trusts instance "lucws"
    And instance "lucws" records leave_user_config
    And the Claude Code configuration in HOME matches its snapshot

  @leave-user-config
  Scenario: the setting and trust_instances both on in the workspace config are refused
    Given a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [claude]
      leave_user_config = true
      """
    When I run niwa init from config repo "lucws"
    Then the exit code is 0
    When I run "niwa create lucws"
    Then the exit code is 0
    When the config repo "lucws" is force-pushed to:
      """
      [workspace]
      name = "lucws"

      [claude]
      leave_user_config = true
      trust_instances = true
      """
    And I snapshot the Claude Code configuration in HOME
    And I run "niwa apply lucws"
    Then the exit code is not 0
    And the error output contains "leave_user_config"
    And the error output contains "trust_instances"
    And the Claude Code configuration in HOME matches its snapshot

  @leave-user-config
  Scenario: the setting in the overlay and trust_instances in the workspace config are refused
    Given a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [claude]
      trust_instances = true
      """
    And an overlay repo "lucws-overlay" exists with body:
      """
      [claude]
      leave_user_config = true
      """
    When I run niwa init from config repo "lucws" with overlay "lucws-overlay"
    Then the exit code is 0
    When I run "niwa create lucws"
    Then the exit code is not 0
    And the error output contains "leave_user_config"
    And the error output contains "trust_instances"
    And the Claude config in HOME has no entry for instance "lucws"
