Feature: an armed session watcher leaves a permission prompt another owner holds
  A worker dispatched with `niwa dispatch --environment` plugin_dirs loads
  those plugins, and a plugin that installs a PermissionRequest hook gets every
  permission request the worker raises, question dialogs included. A tool
  that dispatches workers this way may hold each request open until a person
  answers it elsewhere, so the watcher never stops such a worker for its
  dialog. It still records the
  worker as waiting on a permission prompt, and its decision line says why it
  left it: leave with prompt-owned, carrying would leave-alone. When the
  launch record or a plugin directory can't be read, the watcher can't tell
  whether the prompt has an owner and leaves the worker alone the same way.

  These scenarios run the compiled binary against the copy-rule stub of
  Claude Code, as session-watcher-act.feature does, in a sandboxed home: the
  host they arm is the sandbox's.

  @critical
  Scenario: an armed host never stops a worker whose plugin holds a PermissionRequest hook
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    And the copy-rule claude stub serves the session watcher too
    And a worker plugin directory with a PermissionRequest hook
    When I dispatch the retask worker with the worker plugin directory
    And the retask worker stands on a permission prompt
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "prompt-owned" for the retask worker on "waiting on a permission prompt"
    And the session watcher's latest decision for the retask worker carries would "leave-alone"
    When the session watcher is restarted with 10 minutes passed since the retask worker's dialog was first seen
    Then the session watcher's next pass decides "leave" with reason "prompt-owned" for the retask worker on "waiting on a permission prompt"
    And the session watcher's latest decision for the retask worker carries would "leave-alone"
    And the session watcher's last reading of the retask worker is class "waiting on a permission prompt" and would have done "unstick-dialog"
    And the retask worker was never stopped or woken
    And the worker is still one session under its dispatch handle

  @critical
  Scenario: an armed host never stops a worker on a question dialog whose plugin holds a PermissionRequest hook
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    And the copy-rule claude stub serves the session watcher too
    And a worker plugin directory with a PermissionRequest hook
    When I dispatch the retask worker with the worker plugin directory
    And the retask worker stands on a question dialog
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "prompt-owned" for the retask worker on "waiting on a question dialog"
    And the session watcher's latest decision for the retask worker carries would "leave-alone"
    When the session watcher is restarted with 10 minutes passed since the retask worker's dialog was first seen
    Then the session watcher's next pass decides "leave" with reason "prompt-owned" for the retask worker on "waiting on a question dialog"
    And the session watcher's latest decision for the retask worker carries would "leave-alone"
    And the session watcher's last reading of the retask worker is class "waiting on a question dialog" and would have done "unstick-dialog"
    And the retask worker was never stopped or woken
    And the worker is still one session under its dispatch handle

  @critical
  Scenario: an armed host still unsticks a worker whose plugin holds no PermissionRequest hook
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    And the copy-rule claude stub serves the session watcher too
    And a worker plugin directory without a PermissionRequest hook
    When I dispatch the retask worker with the worker plugin directory
    And the retask worker stands on a permission prompt
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for the retask worker on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since the retask worker's dialog was first seen
    Then the session watcher's next pass decides "act" with reason "nobody-there" for the retask worker on "waiting on a permission prompt"
    And the worker's ledger holds an observe entry
    And the worker was stopped and woken in place with the observer's message
    And the worker is still one session under its dispatch handle

  Scenario Outline: an armed host leaves a worker alone when <what> can't be read
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    And the copy-rule claude stub serves the session watcher too
    And a worker plugin directory without a PermissionRequest hook
    When I dispatch the retask worker with the worker plugin directory
    And the retask worker stands on a permission prompt
    And <break>
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "cant-tell" with reason "prompt-owner-unreadable" for the retask worker on "waiting on a permission prompt"
    And the session watcher's latest decision for the retask worker carries would "leave-alone"
    And the session watcher's last reading of the retask worker is class "waiting on a permission prompt" and would have done "unstick-dialog"
    And the retask worker was never stopped or woken

    Examples:
      | what                       | break                                                     |
      | the plugin's hooks file    | the worker plugin directory's hooks file stops parsing    |
      | the plugin directory       | the worker plugin directory's directory is removed        |
      | the worker's launch record | the retask worker's launch record is removed              |
