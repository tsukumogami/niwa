Feature: niwa observe: the session watcher a dispatch starts
  A dispatch of a Claude session writes a marker for it under
  $HOME/.niwa/observer/watched and starts one detached `niwa observe run` per
  host, unless one already runs. The watcher reads the runner's session
  listing every two minutes (and once at start), classifies each watched
  session, and records what it sees under $HOME/.niwa/observer/record. It
  acts on nothing. `niwa observe log` prints that record.

  The fake claude stands in for the runner: `agents` lists one row per job
  entry, with a pid and status "busy" while the job's process lives, and
  `--version` prints "2.1.332 (Claude Code)". HOME is per scenario, so each
  scenario's watcher has its own lock and record, and the After hook kills it.

  @critical
  Scenario: a dispatch starts one watcher, which records the session working
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "0b5e0b5e-0000-4000-8000-000000000001"
    When I run "niwa dispatch hello-task --detach" from the workspace root
    Then the exit code is 0
    And a dispatch-origin mapping exists for session "0b5e0b5e-0000-4000-8000-000000000001"
    And exactly 1 session watcher is running
    And the session watcher has a marker for session "0b5e0b5e-0000-4000-8000-000000000001"
    And the session watcher's log for session "0b5e0b5e-0000-4000-8000-000000000001" shows class "working" and runner "2.1.332 (Claude Code)"
    And the session watcher runs in its observer directory and holds nothing open in the workspace, the instance or the jobs directory

  @critical
  Scenario: the watcher records nothing for a session niwa didn't dispatch
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "0b5e0b5e-0000-4000-8000-000000000004"
    And a session niwa didn't dispatch, "0f0f0f0f-0000-4000-8000-000000000005", waits on a permission prompt
    When I run "niwa dispatch hello-task --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running
    And the session watcher's log for session "0b5e0b5e-0000-4000-8000-000000000004" shows class "working" and runner "2.1.332 (Claude Code)"
    And the session watcher's log has no line for session "0f0f0f0f-0000-4000-8000-000000000005" and none with watched false

  @critical
  Scenario: a session dispatched before the watcher started is watched from its first pass
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "0b5e0b5e-0000-4000-8000-000000000006"
    When I run "niwa dispatch hello-task --detach" from the workspace root
    Then the exit code is 0
    When the session watcher is stopped and its markers removed
    Then the session watcher has no marker for session "0b5e0b5e-0000-4000-8000-000000000006"
    When the session watcher is started by hand
    Then the session watcher's next pass records session "0b5e0b5e-0000-4000-8000-000000000006" as "working" with reason "busy-live-pid"
    And the session watcher has a marker for session "0b5e0b5e-0000-4000-8000-000000000006"
    And exactly 1 session watcher is running

  @critical
  Scenario: dispatches and watcher starts racing each other leave one watcher
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch that mints a new session per launch
    When I run "niwa dispatch race-task --detach" from the workspace root 6 times at once
    Then every command that ran at once exited 0
    And exactly 1 session watcher is running
    And the session watcher read the listing once per recorded pass
    When I run "niwa observe run" from the workspace root 3 times at once
    Then every command that ran at once exited 0
    And exactly 1 session watcher is running

  @critical
  Scenario: a watcher that can't start costs the dispatch one stderr line
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "0b5e0b5e-0000-4000-8000-000000000003"
    And a regular file stands where the session watcher's directory goes
    When I run "niwa dispatch hello-task --detach" from the workspace root
    Then the exit code is 0
    And a dispatch-origin mapping exists for session "0b5e0b5e-0000-4000-8000-000000000003"
    And the error output contains "niwa: the session watcher didn't start: " 1 time
    And the error output contains "session watcher" 1 time
    And exactly 0 session watchers are running
