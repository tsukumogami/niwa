Feature: niwa helper registers a background process so it doesn't keep its unit
  A live process working inside an instance keeps the unit, so a stopped
  session that left a watcher or a server running would never be reaped.
  niwa helper records such a process, the caller's own child, in
  .niwa/pids/<pid>.json with an entry in the instance's ledger. The reap
  leaves a recorded process out of its liveness check, never signals it, and
  removes the unit around it. A record with no ledger entry, as one written
  by hand, reads as absent, so its process still keeps the unit.

  The suite's repositories are local bare repositories reached by file URL,
  which the rule's git calls refuse outside the test build, so each scenario
  admits them with NIWA_TEST_REMOVAL_FILE_REMOTES.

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

      [session.over]
      command = "exit 0"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2"
    When I run "niwa dispatch helper-unit --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file

  @critical
  Scenario: niwa helper refuses a process that isn't the caller's child
    Given a background process the suite didn't start is running in the dispatch instance
    When I run niwa helper for that process from inside the dispatch instance
    Then the exit code is not 0
    And the error output says that process isn't a child of the calling process
    And the dispatch instance holds no pid record and no ledger entry for that process

  Scenario: a registered helper doesn't keep its stopped unit and is left running
    Given a background process the suite started is running in the dispatch instance
    When I run niwa helper for that process from inside the dispatch instance
    Then the exit code is 0
    And the dispatch instance holds a pid record for that process
    Given the dispatch session "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2" has exited
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And that process is still running

  Scenario: a hand-written pid record keeps the unit by liveness
    Given a background process the suite started is running in the dispatch instance
    And a pid record for that process is written by hand in the dispatch instance
    And the dispatch session "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2" has exited
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output names that process as keeping the unit
    And that process is still running
