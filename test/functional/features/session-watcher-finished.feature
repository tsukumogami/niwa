Feature: the session watcher calls a stopped session finished only when removal's tree verdict agrees
  A session whose runner row is done, with no live process, is finished only
  when its transcript's last turn ended cleanly and no process is left
  running in its instance. The watcher asks removal for the instance's tree
  through the same reading niwa reap uses, from one process listing per pass.
  A process still running in the instance makes the session can't tell, with
  reason tree-busy, and a finished session's marker is removed.

  A pass runs when the watcher starts and then every two minutes, so these
  scenarios restart the watcher to get the next pass. The fake claude's
  listing reports a session with no pid once its running marker is gone, and
  the test run a worker leaves behind is a sleep whose working directory is
  the instance.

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
  Scenario: a stopped worker whose test run is still going is tree-busy until the run ends
    Given a fake claude for dispatch with session "f1f1f1f1-0000-4000-8000-000000000001"
    When I run "niwa dispatch run-the-tests --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running
    And the session watcher's log for session "f1f1f1f1-0000-4000-8000-000000000001" shows class "working" and runner "2.1.332 (Claude Code)"
    When a test run the worker started is still going in the dispatch instance
    And the dispatch session "f1f1f1f1-0000-4000-8000-000000000001" has exited
    And session "f1f1f1f1-0000-4000-8000-000000000001" left a transcript whose last turn ended cleanly
    And the session watcher is restarted
    Then the session watcher's next pass records session "f1f1f1f1-0000-4000-8000-000000000001" as "can't tell" with reason "tree-busy"
    When the session watcher is restarted
    Then the session watcher's next pass records session "f1f1f1f1-0000-4000-8000-000000000001" as "can't tell" with reason "tree-busy"
    And no pass of the session watcher has recorded session "f1f1f1f1-0000-4000-8000-000000000001" as finished
    And the session watcher has a marker for session "f1f1f1f1-0000-4000-8000-000000000001"
    When the test run in the dispatch instance ends
    And the session watcher is restarted
    Then the session watcher's next pass records session "f1f1f1f1-0000-4000-8000-000000000001" as "finished" with reason "done-quiet-tree"
    And the session watcher has no marker for session "f1f1f1f1-0000-4000-8000-000000000001"

  @critical
  Scenario: a stopped worker whose last turn didn't end cleanly is can't tell, not finished
    Given a fake claude for dispatch with session "f1f1f1f1-0000-4000-8000-000000000002"
    When I run "niwa dispatch stopped-mid-turn --detach" from the workspace root
    Then the exit code is 0
    When the dispatch session "f1f1f1f1-0000-4000-8000-000000000002" has exited
    And session "f1f1f1f1-0000-4000-8000-000000000002" left a transcript whose last turn ended on a tool call
    And the session watcher is restarted
    Then the session watcher's next pass records session "f1f1f1f1-0000-4000-8000-000000000002" as "can't tell" with reason "no-clean-turn-end"
    And the session watcher has a marker for session "f1f1f1f1-0000-4000-8000-000000000002"

  @critical
  Scenario: a held instance lock doesn't delay a pass
    Given a fake claude for dispatch with session "f1f1f1f1-0000-4000-8000-000000000003"
    When I run "niwa dispatch lock-held --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "f1f1f1f1-0000-4000-8000-000000000003" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "f1f1f1f1-0000-4000-8000-000000000003" has exited
    And session "f1f1f1f1-0000-4000-8000-000000000003" left a transcript whose last turn ended cleanly
    And the instance lock of the dispatch instance is held by the test
    And the session watcher is restarted
    Then the session watcher's next pass completes within 30 seconds
    And the session watcher's next pass records session "f1f1f1f1-0000-4000-8000-000000000003" as "finished" with reason "done-quiet-tree"

  @critical
  Scenario: niwa reap removes a finished unit the same way with the watcher running
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "f1f1f1f1-0000-4000-8000-000000000004"
    When I run "niwa dispatch reap-no-watcher --detach" from the workspace root
    Then the exit code is 0
    When the session watcher is stopped and its markers removed
    And the dispatch session "f1f1f1f1-0000-4000-8000-000000000004" is deleted from the Agent View
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the reap's output is kept as the output with no watcher
    Given a fake claude for dispatch with session "f1f1f1f1-0000-4000-8000-000000000005"
    When I run "niwa dispatch reap-with-watcher --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running
    And the session watcher's log for session "f1f1f1f1-0000-4000-8000-000000000005" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "f1f1f1f1-0000-4000-8000-000000000005" is deleted from the Agent View
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the reap's output is the same as with no watcher
    And exactly 1 session watcher is running
