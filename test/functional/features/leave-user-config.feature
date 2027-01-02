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

  With the setting on, a dispatched Claude Code worker gets the declared
  plugins and niwa's own as --plugin-dir pairs after the caller's, from the
  copies apply lists in the instance's .niwa/launch-plugins.json. The launch
  record keeps the merged list, so a copy removed later refuses resume and
  retask. A plugin with no copy, or a copy whose manifest names another
  plugin, refuses the dispatch and removes its instance. A Codex worker gets
  none and isn't refused for them.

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
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for plugin pre-warming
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
    When I run "niwa apply --cascade lucws"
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
    And the Claude Code configuration in HOME trusts the workspace root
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
    And I run "niwa apply --cascade lucws"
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
    And I run "niwa apply --cascade lucws"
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

  @leave-user-config
  Scenario: a Claude worker gets the declared plugins and niwa's own after the caller's, and a removed copy refuses resume and retask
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
    Given a fake claude for dispatch with session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
    And a launch environment naming a PATH directory and the plugin "carried"
    When I dispatch "decl-task" with the launch environment from the workspace root
    Then the exit code is 0
    And the dispatch instance's launch plugin list is private and lists "demo, niwa"
    And the fake claude's last launch passed the plugin directories "caller, demo, niwa"
    And the launch record of session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1" holds the plugin directories "caller, demo, niwa"
    When the dispatch instance's copy of the plugin "demo" is removed
    And the fake claude's last launch is forgotten
    And I run "niwa resume a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1 --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "plugin_dirs directory"
    And the error output contains "doesn't exist"
    And the fake claude was not launched
    When I run "niwa retask a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1 follow-up --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "plugin_dirs directory"
    And the error output contains "doesn't exist"
    And the fake claude was not launched

  @leave-user-config @critical
  Scenario: dispatch goes by the setting the new instance was made with when the config source drops it
    Given a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [claude]
      leave_user_config = true
      """
    When I run niwa init from config repo "lucws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "c3c3c3c3-c3c3-4c3c-8c3c-c3c3c3c3c3c3"
    When I run "niwa dispatch first-task --detach" from the workspace root
    Then the exit code is 0
    And the fake claude's last launch passed the plugin directories "niwa"
    Given the config repo "lucws" is re-pushed with the staged files and body:
      """
      [workspace]
      name = "lucws"
      """
    And a fake claude for dispatch with session "d4d4d4d4-d4d4-4d4d-8d4d-d4d4d4d4d4d4"
    And the fake claude's last launch is forgotten
    When I run "niwa dispatch second-task --detach" from the workspace root
    Then the exit code is 0
    And the error output does not contain "declared plugins"
    And the fake claude's last launch passed the plugin directories ""

  @leave-user-config @critical
  Scenario: a worker's edit to its copy of niwa's own plugin refuses resume and retask, and says what changed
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
    Given a fake claude for dispatch with session "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2"
    And a launch environment naming a PATH directory and the plugin "carried"
    When I dispatch "niwa-edit-task" with the launch environment from the workspace root
    Then the exit code is 0
    And the launch record of session "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2" holds the plugin directories "caller, demo, niwa"
    When the dispatch instance's copy of the plugin "niwa" has its file "skills/migrate-config/SKILL.md" rewritten
    And the fake claude's last launch is forgotten
    And I run "niwa resume b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2 --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "differs from niwa's own plugin"
    And the error output contains "skills/migrate-config/SKILL.md was changed"
    And the error output contains "niwa apply"
    And the fake claude was not launched
    When I run "niwa retask b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2 follow-up --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "differs from niwa's own plugin"
    And the error output contains "skills/migrate-config/SKILL.md was changed"
    And the error output contains "niwa apply"
    And the fake claude was not launched

  @leave-user-config
  Scenario: without --environment a Claude worker still gets the declared plugins, and a caller's plugin of the same name wins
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
    Given a fake claude for dispatch with session "a2a2a2a2-a2a2-4a2a-8a2a-a2a2a2a2a2a2"
    When I run "niwa dispatch plain-task --detach" from the workspace root
    Then the exit code is 0
    And the fake claude's last launch passed the plugin directories "demo, niwa"
    And the launch record of session "a2a2a2a2-a2a2-4a2a-8a2a-a2a2a2a2a2a2" holds the plugin directories "demo, niwa"
    Given a fake claude for dispatch with session "a3a3a3a3-a3a3-4a3a-8a3a-a3a3a3a3a3a3"
    And a launch environment naming a PATH directory and the plugin "demo"
    When I dispatch "same-name" with the launch environment from the workspace root
    Then the exit code is 0
    And the fake claude's last launch passed the plugin directories "caller, niwa"
    And the launch record of session "a3a3a3a3-a3a3-4a3a-8a3a-a3a3a3a3a3a3" holds the plugin directories "caller, niwa"

  @leave-user-config
  Scenario: a declared plugin with no copy refuses a Claude dispatch and removes its instance, and a Codex dispatch runs without it
    Given a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [groups.tools]

      [claude]
      leave_user_config = true
      plugins = ["demo@demo-market", "ghost@demo-market"]

      [[claude.marketplaces]]
      source = "repo:mkt/.claude-plugin/marketplace.json"

      [repos.mkt]
      url = "{repo:mkt}"
      group = "tools"
      """
    When I run niwa init from config repo "lucws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "a4a4a4a4-a4a4-4a4a-8a4a-a4a4a4a4a4a4"
    When I run "niwa dispatch ghost-task --detach --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "declared plugins"
    And the error output contains "no copy of the plugin"
    And the error output contains "niwa apply"
    And the error output contains "ghost"
    And the fake claude was not launched
    And no dispatch instance remains
    Given a fake codex for dispatch with session "01b00000-0000-7000-8000-0000000a4a4a"
    When I run "niwa dispatch codex-task --detach --harness codex" from the workspace root
    Then the exit code is 0
    And the dispatch mapping for session "01b00000-0000-7000-8000-0000000a4a4a" records agent "codex"

  @leave-user-config
  Scenario: a declared plugin whose copy names another plugin refuses a Claude dispatch and removes its instance
    Given a staged file ".claude-plugin/marketplace.json" with body:
      """
      {"name":"odd-market","plugins":[{"name":"odd","source":"./plugins/odd"}]}
      """
    And a staged file "plugins/odd/.claude-plugin/plugin.json" with body:
      """
      {"name":"other","version":"0.1.0"}
      """
    And a source repo "oddmkt" exists with the staged files
    And a config repo "lucws" exists with body:
      """
      [workspace]
      name = "lucws"

      [groups.tools]

      [claude]
      leave_user_config = true
      plugins = ["odd@odd-market"]

      [[claude.marketplaces]]
      source = "repo:oddmkt/.claude-plugin/marketplace.json"

      [repos.oddmkt]
      url = "{repo:oddmkt}"
      group = "tools"
      """
    When I run niwa init from config repo "lucws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "a5a5a5a5-a5a5-4a5a-8a5a-a5a5a5a5a5a5"
    When I run "niwa dispatch odd-task --detach --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "declared plugins"
    And the error output contains "names the plugin"
    And the error output contains "other"
    And the fake claude was not launched
    And no dispatch instance remains
