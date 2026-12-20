Feature: niwa reap holds a unit on its keep record
  A unit can carry a keep record, .niwa/keep.json, saying who wants it kept
  and why. A record that protects the instance holds the unit: the reap keeps
  it, the over command isn't asked about it, and niwa list shows the hold
  with its owner and reason. Once a session mapped to the unit works after
  the record was written the hold ends, and the unit is asked and judged by
  the rest of the rule. A record can also carry the time a hand-off brief was
  written: scratch changed after it is named as newer than the brief, and
  nothing older is released.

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
      command = '"$HOME/over-command"'
      timeout = "2s"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4"
    When I run "niwa dispatch keep-record --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the dispatch session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4" has exited
    And the over command is a script that logs each call and exits 0

  @critical
  Scenario: a held stopped unit is kept, never asked and listed as held until later work ends the hold
    Given the dispatch instance carries a keep record written "1h" ago with members:
      """
      {"owner": "dana", "reason": "benchmark results", "protects": ["instance"], "review": "2099-01-01"}
      """
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output contains "held by keep record (owner dana): benchmark results"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the over command was called 0 times
    And the dispatch instance carries no retire mark
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the output contains "held by keep record (owner dana): benchmark results; review due 2099-01-01"
    When I run "niwa list --json" from the workspace root
    Then the exit code is 0
    And the listed unit of the dispatch instance has held {"owner": "dana", "reason": "benchmark results", "review_due": "2099-01-01", "due": false}
    Given session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4" has a person's turn "1m" ago in its transcript
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the over command was called 1 time
    And the dispatch instance still exists
    When I run "niwa list --json" from the workspace root
    Then the exit code is 0
    And the output does not contain "held by keep record"

  @critical
  Scenario: a keep record survives niwa apply in its instance and still holds the unit
    Given the dispatch instance carries a keep record written "1h" ago with members:
      """
      {"owner": "dana", "reason": "benchmark results"}
      """
    And I remember the keep record of the dispatch instance
    When I run "niwa apply" inside the dispatch instance
    Then the exit code is 0
    And the keep record of the dispatch instance is unchanged
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the over command was called 0 times
    And the keep record of the dispatch instance is unchanged

  @critical
  Scenario: a keep record naming a link to a file outside the instance keeps the unit with the path named
    Given a file "elsewhere.txt" is written under the home directory with content "not the unit's"
    And a link "notes-link" in the dispatch instance points at "elsewhere.txt" under the home directory
    And the dispatch instance carries a keep record written "1h" ago with members:
      """
      {"owner": "dana", "reason": "notes", "protects": ["files"], "files": [{"path": "notes-link", "sha256": "00", "bytes": 1}]}
      """
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output contains "keep record path could not be read"
    And the output contains "notes-link"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the file "elsewhere.txt" under the home directory still holds "not the unit's"

  @critical
  Scenario: scratch newer than the brief is named, and older scratch is still kept
    Given the dispatch instance carries a keep record written "1h" ago with members:
      """
      {"owner": "dana", "reason": "hand-off", "protects": ["files"]}
      """
    And a file "older.txt" is written in the job directory of session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4"
    And the dispatch instance's keep record gains a brief written now
    And a file "newer.txt" is written in the job directory of session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4"
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output contains "newer than the brief"
    And the output contains "job:newer.txt"
    And the output contains "job:older.txt"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
