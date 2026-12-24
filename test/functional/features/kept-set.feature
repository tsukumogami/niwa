Feature: niwa reap moves a unit's named files into the kept set
  A keep record can name files a unit holds, each with its sha256. A named
  file whose hash still matches doesn't keep the unit: the reap moves it into
  the workspace's kept set before anything in the unit is removed. A file
  that changed, went missing or was swapped for a link keeps the unit with
  the file left where it was, and nothing goes into the kept set.

  The suite's repositories are local bare repositories reached by file URL,
  which the rule's git calls refuse outside the test build, so each scenario
  admits them with NIWA_TEST_REMOVAL_FILE_REMOTES. The pre-removal command
  runs after the rule and before the move, so a scenario uses it to change a
  named file between the two.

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

      [session.before_remove]
      command = '"$HOME/before-remove"'
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5"
    When I run "niwa dispatch kept-set --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the dispatch session "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5" has exited
    And the over command is a script that logs each call and exits 0
    And the pre-removal command allows every removal
    And a file "tools/myapp/results.txt" holding "benchmark results" is in the dispatch instance
    And the dispatch instance carries a keep record naming its files "tools/myapp/results.txt"

  @critical
  Scenario: a reap moves a named untracked file from the main clone into the kept set
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the kept set holds "tools/myapp/results.txt" from the dispatch instance with its recorded sha256
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the output contains "kept set: 1 entry, 0 due (niwa list --kept)"
    When I run "niwa list --kept" from the workspace root
    Then the exit code is 0
    And the output contains "tools/myapp/results.txt"
    And the output does not contain "benchmark results"
    When I run "niwa list --kept --json" from the workspace root
    Then the exit code is 0
    And the output contains "tools/myapp/results.txt"
    And the output contains "not-due"

  @critical
  Scenario: a keep record that protects the instance is alone enough to keep it, and the same record without that lets it go
    # The sha256 and size are those of "benchmark results", the content the
    # Background gives the file: change them together, or the named file keeps
    # the unit as well. The session is deleted because reap passes over a held
    # unit whose session still exists before the removal rule judges it.
    Given the dispatch instance carries a keep record written "1h" ago with members:
      """
      {"owner": "dana", "reason": "results", "protects": ["instance", "files"],
       "files": [{"path": "tools/myapp/results.txt", "sha256": "cea785ff0603f2e63e02fcdd8b41ba60c6e58ab3c39cc5f237e47da7d037eea1", "bytes": 17}]}
      """
    When the dispatch session "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5" is deleted from the Agent View
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "held by keep record (owner dana): results"
    And the kept set holds no entry
    Given the dispatch instance carries a keep record naming its files "tools/myapp/results.txt"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists

  Scenario: a reap moves a named untracked file from a linked worktree, and another file there keeps the unit
    When a clean session worktree "wt-one" of repo "tools/myapp" is made in the dispatch instance
    And a file ".niwa/worktrees/wt-one/results.csv" is written in the dispatch instance with content "1,2"
    And a file ".niwa/worktrees/wt-one/other.csv" is written in the dispatch instance with content "3,4"
    And the dispatch instance carries a keep record naming its files "tools/myapp/results.txt, .niwa/worktrees/wt-one/results.csv"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "untracked files: other.csv"
    And the kept set holds no entry
    When a file ".niwa/worktrees/wt-one/other.csv" is removed from the dispatch instance
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the kept set holds ".niwa/worktrees/wt-one/results.csv" from the dispatch instance with its recorded sha256

  Scenario: niwa kept clear leaves an entry not yet due and refuses a name it doesn't hold
    When I run niwa reap from the workspace root
    Then the exit code is 0
    When I run "niwa kept clear --due" from the workspace root
    Then the exit code is 0
    And the output contains "Nothing in the kept set was due."
    And the kept set holds "tools/myapp/results.txt" from the dispatch instance with its recorded sha256
    When I run "niwa kept clear --json ws-1/20000101T000000Z" from the workspace root
    Then the exit code is not 0
    And the output contains "kept-entry-unknown"
    And the kept set holds "tools/myapp/results.txt" from the dispatch instance with its recorded sha256

  @critical
  Scenario: a named file changed since the record keeps the unit with nothing moved
    Given the file "tools/myapp/results.txt" in the dispatch instance now holds "other results"
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output contains "named by the keep record and changed since it was recorded"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the file "tools/myapp/results.txt" in the dispatch instance holds "other results"
    And the kept set holds no entry

  @critical
  Scenario: a named file deleted since the record keeps the unit with nothing moved
    Given the file "tools/myapp/results.txt" is removed from the dispatch instance
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "named by the keep record and missing"
    And the kept set holds no entry

  @critical
  Scenario: a named file swapped for a link before the move keeps the unit with nothing moved
    Given the pre-removal command replaces "tools/myapp/results.txt" with a link to "elsewhere.txt" under the home directory
    And a file "elsewhere.txt" is written under the home directory with content "not the unit's"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the kept set holds no entry
    And the file "elsewhere.txt" under the home directory still holds "not the unit's"

  @critical
  Scenario: a verdict-only pass writes nothing to the kept set
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the file "tools/myapp/results.txt" in the dispatch instance holds "benchmark results"
    And the kept set holds no entry

  Scenario: a reap moves a named file into a kept set on another volume
    Given the kept set of the workspace is on another volume
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the kept set holds "tools/myapp/results.txt" from the dispatch instance with its recorded sha256

  Scenario: a kept set on a volume attached read-only keeps the unit with nothing moved
    Given the kept set of the workspace is on another volume attached read-only
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "read-only file system"
    And the error output does not contain "free-disk floor"
    And the file "tools/myapp/results.txt" in the dispatch instance holds "benchmark results"
    And the kept set holds no entry

  # The volume holds a few MiB, under the sandbox's 1 GiB launch floor. The
  # floor applies to the move with admission's launch check turned off too.
  Scenario: a move that would leave the kept set's volume under the free-disk floor keeps the unit with nothing moved
    Given the kept set of the workspace is on another volume smaller than the free-disk floor
    And the niwa machine config global table contains:
      """
      [admission]
      enabled = false
      """
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "free-disk floor (launch admission's, machine), so nothing was moved"
    And the file "tools/myapp/results.txt" in the dispatch instance holds "benchmark results"
    And the kept set holds no entry
