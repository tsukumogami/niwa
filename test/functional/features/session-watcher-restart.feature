Feature: niwa commands restart a killed session watcher, niwa sessions leaves it alone, and the watcher ends once nothing is left to watch
  Dispatch starts the session watcher, and most other niwa commands check
  for it too: a watched session with no watcher holding the lifetime lock gets
  a new watcher, started the way dispatch starts one, in the observer
  directory, and the command says so in one line on standard error. A command
  that finds a watcher holding the lock says nothing about it. niwa sessions
  is a plain read and doesn't check. A watcher
  whose pass leaves no watched session records a final
  pass line and exits, and with no marker left no command starts another.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0

  @critical
  Scenario: an unrelated niwa command restarts a killed watcher outside the workspace
    Given a fake claude for dispatch with session "f3f3f3f3-0000-4000-8000-000000000001"
    When I run "niwa dispatch restart-me --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running
    When the session watcher is killed
    Then exactly 0 session watchers are running
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the error output has exactly 1 line containing "niwa: started the session watcher again"
    And exactly 1 session watcher is running
    And the session watcher runs in its observer directory and holds nothing open in the workspace, the instance or the jobs directory
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the error output does not contain "session watcher"
    And exactly 1 session watcher is running

  @critical
  Scenario: listing the sessions starts no watcher, and the next niwa list does
    Given a fake claude for dispatch with session "f3f3f3f3-0000-4000-8000-000000000007"
    When I run "niwa dispatch only-listed --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running
    When the session watcher is killed
    Then exactly 0 session watchers are running
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the output contains "f3f3f3f3-0000-4000-8000-000000000007"
    And the error output does not contain "session watcher"
    And exactly 0 session watchers are running
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the error output has exactly 1 line containing "niwa: started the session watcher again"
    And exactly 1 session watcher is running

  @critical
  Scenario: a command run while another process holds the watcher's lock starts none
    Given a fake claude for dispatch with session "f3f3f3f3-0000-4000-8000-000000000004"
    When I run "niwa dispatch held-elsewhere --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running
    When the session watcher is killed
    And the session watcher's lock is held by the test
    And I run "niwa list" from the workspace root
    Then the exit code is 0
    And the error output does not contain "session watcher"
    And exactly 0 session watchers are running

  @critical
  Scenario: commands run while a watcher holds the lock start no second one
    Given a fake claude for dispatch with session "f3f3f3f3-0000-4000-8000-000000000002"
    When I run "niwa dispatch only-one --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running
    When I run "niwa list" from the workspace root 4 times at once
    Then every command that ran at once exited 0
    And exactly 1 session watcher is running

  @critical
  Scenario: the watcher ends once its last session is gone, no command starts another, and the next dispatch does
    Given a fake claude for dispatch with session "f3f3f3f3-0000-4000-8000-000000000003"
    When I run "niwa dispatch last-one --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running
    And the session watcher's log for session "f3f3f3f3-0000-4000-8000-000000000003" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "f3f3f3f3-0000-4000-8000-000000000003" is deleted from the Agent View
    And the session watcher is restarted
    Then the session watcher's next pass records session "f3f3f3f3-0000-4000-8000-000000000003" as "gone" with reason "removal-gone"
    And exactly 0 session watchers are running
    And the session watcher has no marker for session "f3f3f3f3-0000-4000-8000-000000000003"
    And the session watcher's record ends with a final pass
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the error output does not contain "session watcher"
    And exactly 0 session watchers are running
    Given a fake claude for dispatch with session "f3f3f3f3-0000-4000-8000-000000000005"
    When I run "niwa dispatch next-one --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running

  # niwa observe log starts a watcher itself where a session is watched and none
  # runs, so the count comes before it: the resume started this one.
  @critical
  Scenario: a session recorded gone is watched again once niwa resume brings it back
    Given a fake claude for dispatch with session "f3f3f3f3-0000-4000-8000-000000000008"
    When I run "niwa dispatch back-again --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "f3f3f3f3-0000-4000-8000-000000000008" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "f3f3f3f3-0000-4000-8000-000000000008" is deleted from the Agent View
    And the session watcher is restarted
    Then the session watcher's next pass records session "f3f3f3f3-0000-4000-8000-000000000008" as "gone" with reason "removal-gone"
    And exactly 0 session watchers are running
    And the session watcher has no marker for session "f3f3f3f3-0000-4000-8000-000000000008"
    Given the Claude transcript of the dispatch session "f3f3f3f3-0000-4000-8000-000000000008" is kept
    And the next launch of the fake claude runs as session "f9f9f9f9-0000-4000-8000-000000000008"
    When I run "niwa resume f3f3f3f3-0000-4000-8000-000000000008" from the workspace root
    Then the exit code is 0
    And the error output does not contain "session watcher"
    And exactly 1 session watcher is running
    And the session watcher has a marker for session "f9f9f9f9-0000-4000-8000-000000000008"
    And the session watcher's log for session "f9f9f9f9-0000-4000-8000-000000000008" shows class "working" and runner "2.1.332 (Claude Code)"
