Feature: a removal asked for by name goes past a stopped session's unfinished run
  A workspace's pre-removal command can keep an instance because a workflow
  run in it isn't finished. When somebody names the instance to niwa cleanup,
  niwa retire or niwa destroy, niwa tells that command whether the sessions
  mapped to it have ended, in NIWA_REMOVE_SESSIONS_ENDED: 1 when each one is
  stopped or gone and no process is left in the instance, empty otherwise. A
  command that reads it lets the instance go and leaves the run as it was.

  A session record niwa can't parse may name any instance, so the value stays
  empty while there is one, and the run keeps the instance.

  For the same reason an instance no readable record names is kept while there
  is one, by niwa reap and the commands a person names an instance to, except
  niwa destroy --force, which warns and goes on.

  @critical
  Scenario Outline: niwa <command> removes a stopped worker's instance and leaves its unfinished run
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [session.before_remove]
      command = '"$HOME/before-remove"'
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    Given an unfinished run "fix-login" the pre-removal command keeps its worker's instance for until the sessions ended

    # The worker still runs: the instance is kept and the command names its
    # session. (A retire that marks a unit and keeps it exits 0.)
    When I run "niwa <command> {instance}" on the worker under a pty
    Then the error output contains "c0de0001"
    And the worker's instance directory and session record exist

    When I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0
    Given a session record niwa can't parse is in the workspace
    When I run "niwa <command> {instance}" on the worker under a pty
    Then the error output contains "session fix-login has an unfinished run"
    And the error output contains "parsing session record"
    And the worker's instance directory and session record exist
    And the pre-removal command last heard the sessions ended as ""

    Given the session record niwa can't parse is removed
    When I run "niwa <command> {instance}" on the worker under a pty
    Then the exit code is 0
    And the worker's instance directory and session record are gone
    And the pre-removal command last heard the sessions ended as "1"
    And the unfinished run "fix-login" is as it was

    Examples:
      | command |
      | cleanup |
      | retire  |
      | destroy |

  @critical
  Scenario: a session record niwa can't parse keeps an instance no other record names
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws" from workspace root
    Then the exit code is 0
    And the instance "myws" exists

    Given a session record niwa can't parse is in the workspace
    When I run "niwa destroy myws" under a pty
    Then the exit code is not 0
    And the error output contains "repair the file, or remove it"
    And the error output contains "dddddddd-dddd-4ddd-8ddd-dddddddddddd.json"
    And the instance "myws" exists
    When I run "niwa reset --force myws" under a pty
    Then the exit code is not 0
    And the error output contains "nothing was reset"
    And the error output contains "dddddddd-dddd-4ddd-8ddd-dddddddddddd.json"
    And the instance "myws" exists

    Given the session record niwa can't parse is removed
    When I run "niwa destroy myws" under a pty
    Then the exit code is 0
    And the instance "myws" does not exist

  @critical
  Scenario: a removal goes ahead without an optional secret this machine gives no value
    Given a clean niwa environment
    And the copy-rule claude stub is on PATH
    And a local git server is set up
    And an overlay repo "myws-overlay" exists with body:
      """
      [env.vars]
      OTHER_KEY = "x"
      """
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [env.secrets.optional]
      SPARE_KEY = "a key some machines don't have"

      [session.before_remove]
      command = 'test -z "${SPARE_KEY+set}" && test "$NIWA_REMOVE_STEP" = destroy'
      optional_secrets = ["SPARE_KEY"]

      [gate.commands]
      ask = ["unset SPARE_KEY"]
      """
    When I run niwa init from config repo "myws" with overlay "myws-overlay"
    Then the exit code is 0
    When I run "niwa create myws" from workspace root
    Then the exit code is 0
    And the instance "myws" exists

    When I run "niwa destroy myws" under a pty
    Then the exit code is 0
    And the error output contains "no value for optional secrets: SPARE_KEY"
    And the error output contains "the command runs without them"
    And the instance "myws" does not exist

  # niwa's own environment here has none of the settings, or some of them, as when
  # a plain terminal or a desktop app starts it. The command has to see the ones
  # the workspace gives its sessions, or not run.
  @critical
  Scenario: a removal command gets the store settings the workspace gives its sessions
    Given a clean niwa environment
    And the copy-rule claude stub is on PATH
    And a local git server is set up
    And an overlay repo "myws-overlay" exists with body:
      """
      [env.vars]
      OTHER_KEY = "x"
      """
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [claude.env.vars]
      STORE_KIND = "shared-kind"
      STORE_PLACE = "made-up-place"

      [session.before_remove]
      command = 'test "$STORE_KIND $STORE_PLACE" = "shared-kind made-up-place"'
      env = ["STORE_KIND", "STORE_PLACE"]
      """
    When I run niwa init from config repo "myws" with overlay "myws-overlay"
    Then the exit code is 0
    When I run "niwa create myws" from workspace root
    Then the exit code is 0
    And the instance "myws" exists

    Given I set env "STORE_KIND" to "callers-kind"
    When I run "niwa destroy myws" under a pty
    Then the exit code is not 0
    And the error output contains "not set: STORE_PLACE; another value: STORE_KIND"
    And the error output does not contain "callers-kind"
    And the error output does not contain "shared-kind"
    And the error output does not contain "made-up-place"
    And the instance "myws" exists

    Given I set env "STORE_KIND" to ""
    When I run "niwa destroy myws" under a pty
    Then the exit code is 0
    And the instance "myws" does not exist

  # A dispatch reads, and for a source like this one fetches again, the files a
  # name may stand in, and writes its instance and its session beside them. None
  # of that is a change of the configuration.
  @critical
  Scenario: dispatches going on meanwhile keep no instance for an optional secret
    Given a clean niwa environment
    And a local git server is set up
    And an overlay repo "myws-overlay" exists with body:
      """
      [env.vars]
      OTHER_KEY = "x"
      """
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [env.secrets.optional]
      SPARE_KEY = "a key some machines don't have"

      [session.before_remove]
      command = 'test -z "${SPARE_KEY+set}"'
      optional_secrets = ["SPARE_KEY"]
      """
    When I run niwa init from config repo "myws" with overlay "myws-overlay"
    Then the exit code is 0
    When I run "niwa create myws" from workspace root
    And I run "niwa create myws" from workspace root
    And I run "niwa create myws" from workspace root
    And I run "niwa create myws" from workspace root
    Then the instance "myws-4" exists
    Given a fake claude for dispatch that mints a new session per launch
    When I destroy the instances "myws myws-2 myws-3 myws-4" while 3 copies of "niwa dispatch work --detach" run at once
    Then every command that ran at once exited 0
    And every destroy exited 0 without a value for "SPARE_KEY"
    And the instance "myws-4" does not exist

  # An instance made before `niwa create` recorded the flag its workspace was set
  # up with has no such choice in its state, and an apply in it reads the layer
  # after all. The scenario takes the choice out of a new instance's state and
  # leaves the rest to niwa, so it holds only as long as niwa itself gives such an
  # instance the value.
  @critical
  Scenario Outline: a value an older instance's own apply reads past <flag> keeps the instance
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And an overlay repo "myws-overlay" exists with body:
      """
      [env.vars]
      <in overlay> = "fake-spare"
      """
    And a personal overlay exists with body:
      """
      [global.env.vars]
      <in personal> = "fake-spare"
      """
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"

      [env.secrets.optional]
      SPARE_KEY = "a key some machines don't have"

      [session.before_remove]
      command = 'true'
      optional_secrets = ["SPARE_KEY"]
      """
    When I run "niwa init --from {repo:myws} <flag>" from workspace root
    Then the exit code is 0
    When I run "niwa create myws" from workspace root
    Then the exit code is 0
    And the file "tools/myapp/.local.env" in instance "myws" does not contain "SPARE_KEY"
    Given the instance "myws" was made before create recorded "<flag>"
    When I run "niwa apply" in instance "myws"
    Then the exit code is 0
    And the file "tools/myapp/.local.env" in instance "myws" contains "SPARE_KEY=fake-spare"

    When I run "niwa destroy myws" under a pty
    Then the exit code is not 0
    And the error output contains "SPARE_KEY"
    And the error output contains "<place>, line 2"
    And the error output does not contain "fake-spare"
    And the instance "myws" exists

    Examples:
      | flag          | in overlay | in personal | place                                             |
      | --no-overlay  | SPARE_KEY  | OTHER_KEY   | the workspace overlay's workspace-overlay.toml    |
      | --skip-global | OTHER_KEY  | SPARE_KEY   | the personal config's niwa.toml                   |

  @critical
  Scenario: a key the configuration lost after the instance got it keeps the instance
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And a personal overlay exists with body:
      """
      [global.env.vars]
      SPARE_KEY = "fake-spare"
      """
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"

      [env.secrets.optional]
      SPARE_KEY = "a key some machines don't have"

      [session.before_remove]
      command = 'true'
      optional_secrets = ["SPARE_KEY"]
      """
    When I run "niwa init --from {repo:myws} --no-overlay" from workspace root
    Then the exit code is 0
    When I run "niwa create myws" from workspace root
    Then the exit code is 0
    And the file "tools/myapp/.local.env" in instance "myws" contains "SPARE_KEY=fake-spare"
    Given a personal overlay exists with body:
      """
      [global.env.vars]
      OTHER_KEY = "fake-other"
      """

    When I run "niwa destroy myws" under a pty
    Then the exit code is not 0
    And the error output contains "SPARE_KEY (a file in the instance)"
    And the error output does not contain "fake-spare"
    And the instance "myws" exists

    When I run "niwa create --name later" from the workspace root
    Then the exit code is 0
    When I run "niwa destroy myws+later" under a pty
    Then the exit code is 0
    And the instance "myws+later" does not exist

  # Only a command that provisions an instance stores the values: a list or an
  # apply at the workspace root leaves none for the removal to read.
  Scenario: a removal command gets settings from a vault that is signed out once a provisioning command stored them
    Given a clean niwa environment
    And the copy-rule claude stub is on PATH
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [vault.provider]
      kind = "infisical"
      project = "made-up-proj"

      [claude.env]
      promote = ["STORE_PLACE"]

      [claude.env.vars]
      STORE_KIND = "vault://STORE_KIND"

      [env.vars]
      STORE_PLACE = "vault://STORE_PLACE"

      [session.before_remove]
      command = 'test "$STORE_KIND $STORE_PLACE" = "vault-kind vault-place"'
      env = ["STORE_KIND", "STORE_PLACE"]
      """
    And the infisical stub holds "STORE_KIND" = "vault-kind" in project "made-up-proj" at path "/"
    And the infisical stub holds "STORE_PLACE" = "vault-place" in project "made-up-proj" at path "/"
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws" from workspace root
    Then the exit code is 0

    Given the secret store is empty
    When I run "niwa list" from workspace root
    Then the exit code is 0
    When I run "niwa apply" from workspace root
    Then the exit code is 0
    Given I set env "INFISICAL_STUB_EXPORT_FAIL" to "session-expired"
    And I set env "INFISICAL_STUB_LOGIN_STATUS" to "none"
    When I run "niwa destroy myws" from workspace root
    Then the exit code is not 0
    And the error output contains "settings whose value could not be had"
    And the error output contains "STORE_KIND"
    And the error output contains "STORE_PLACE"
    And the instance "myws" exists

    Given I set env "INFISICAL_STUB_EXPORT_FAIL" to ""
    And I set env "INFISICAL_STUB_LOGIN_STATUS" to "authenticated"
    When I run "niwa apply --instance myws" from workspace root
    Then the exit code is 0
    Given I set env "INFISICAL_STUB_EXPORT_FAIL" to "session-expired"
    And I set env "INFISICAL_STUB_LOGIN_STATUS" to "none"
    When I run "niwa destroy myws" from workspace root
    Then the exit code is 0
    And the instance "myws" does not exist
