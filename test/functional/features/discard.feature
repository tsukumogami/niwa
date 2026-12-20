Feature: niwa discard lets a person release files that keep a unit
  A person at a terminal can say they are done with files in an instance. The
  files then stop keeping the unit, and a reap moves them into the kept set
  under discarded/, where they stay until the restore window ends. Only the
  code shown on the terminal writes the record, and a record niwa's ledger
  doesn't vouch for releases nothing.

  The suite's repositories are local bare repositories reached by file URL,
  which the rule's git calls refuse outside the test build, so each scenario
  admits them with NIWA_TEST_REMOVAL_FILE_REMOTES. Time passing in the kept
  set is played by moving an entry's recorded times into the past.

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
    And a fake claude for dispatch with session "d5d5d5d5-d5d5-4d5d-8d5d-d5d5d5d5d5d5"
    When I run "niwa dispatch discard --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the dispatch session "d5d5d5d5-d5d5-4d5d-8d5d-d5d5d5d5d5d5" has exited
    And the over command is a script that logs each call and exits 0
    And a file "tools/myapp/scratch.txt" holding "scratch output" is in the dispatch instance

  @critical
  Scenario: a confirmed discard lets the reap move the file and remove the instance
    Given a file "notes/work.patch" holding "a patch of it" is in the dispatch instance
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "tools/myapp: untracked files: scratch.txt"
    When I discard "--patch notes/work.patch {instance} tools/myapp/scratch.txt" at a terminal, typing the code shown
    Then the exit code is 0
    And the output contains "tools/myapp/scratch.txt 14 B"
    And the output contains "notes/work.patch 13 B (the patch)"
    And the output contains "they leave the kept set after"
    And the output contains "This covers the paths, not what is in them now"
    And the dispatch instance still exists
    And the file "tools/myapp/scratch.txt" in the dispatch instance holds "scratch output"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the kept set holds "tools/myapp/scratch.txt" from the dispatch instance as discarded
    And the kept set holds "notes/work.patch" from the dispatch instance as discarded
    And the kept set entry of the dispatch instance holds no "files" part
    When I run "niwa list --kept" from the workspace root
    Then the exit code is 0
    And the listing gives the "discarded" part as "not-due"
    And the output contains "tools/myapp/scratch.txt 14 B"
    And the output does not contain "scratch output"

  # The record is kept under the workspace's own path, the one the reap reads.
  @critical
  Scenario: a discard from a link to the workspace counts at a reap from its real path
    When I discard "{instance} tools/myapp/scratch.txt" from a link to the workspace root at a terminal, typing the code shown
    Then the exit code is 0
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the kept set holds "tools/myapp/scratch.txt" from the dispatch instance as discarded

  @critical
  Scenario: niwa discard with no controlling terminal writes nothing
    When I discard "{instance} tools/myapp/scratch.txt" with no controlling terminal
    Then the exit code is not 0
    And the error output contains "niwa: cannot discard for "
    And the error output contains ": no controlling terminal"
    And the dispatch instance has no discard record

  @critical
  Scenario: niwa discard refuses a dispatched session, even at a terminal
    When I discard "{instance} tools/myapp/scratch.txt" at a terminal as a dispatched session, typing any code shown
    Then the exit code is not 0
    And the output contains "that is a person's decision, and this runs in an agent session"
    And the dispatch instance has no discard record

  Scenario: the instance's name isn't the code, and nothing else typed is either
    When I discard "{instance} tools/myapp/scratch.txt" at a terminal, typing "{instance}"
    Then the exit code is not 0
    And the dispatch instance has no discard record
    When I discard "{instance} tools/myapp/scratch.txt" at a terminal, typing "yes"
    Then the exit code is not 0
    And the dispatch instance has no discard record

  Scenario: niwa discard refuses from inside an instance
    When I discard "{instance} tools/myapp/scratch.txt" from inside the dispatch instance at a terminal
    Then the exit code is not 0
    And the output contains "niwa: cannot discard from inside an instance; run it from a shell outside the workspace's instances"
    And the dispatch instance has no discard record

  @critical
  Scenario: a hand-written discard record releases nothing
    Given the dispatch instance carries a hand-written discard record naming "tools/myapp/scratch.txt"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "tools/myapp: untracked files: scratch.txt"
    And the file "tools/myapp/scratch.txt" in the dispatch instance holds "scratch output"
    And the kept set holds no entry

  Scenario: a discard record naming a path through a link keeps the unit and names the path
    Given a file "elsewhere/secret.txt" is written under the home directory with content "not the unit's"
    And "linked" in the dispatch instance is a link to "elsewhere" under the home directory
    And the dispatch instance carries a hand-written discard record naming "linked/secret.txt"
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output contains "discard record could not be read"
    And the output contains "linked/secret.txt"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the kept set holds no entry
    And the file "elsewhere/secret.txt" under the home directory still holds "not the unit's"

  Scenario: a discard record naming a path with a parent step keeps the unit and names the path
    Given the dispatch instance carries a hand-written discard record naming "tools/../../escape.txt"
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output contains "discard record could not be read"
    And the output contains "tools/../../escape.txt"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the kept set holds no entry

  Scenario: an unpushed commit still keeps a unit whose files were discarded
    When I discard "{instance} tools/myapp/scratch.txt" at a terminal, typing the code shown
    Then the exit code is 0
    When a commit is made on branch "unpushed-work" in repo "tools/myapp" of the dispatch instance
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "unpushed-work"
    And the kept set holds no entry

  @critical
  Scenario: kept and discarded files leave the kept set each on their own date
    Given a file "tools/myapp/results.txt" holding "benchmark results" is in the dispatch instance
    And the dispatch instance carries a keep record reviewed in 1 day naming its files "tools/myapp/results.txt"
    When I discard "{instance} tools/myapp/scratch.txt" at a terminal, typing the code shown
    Then the exit code is 0
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the kept set holds "tools/myapp/results.txt" from the dispatch instance with its recorded sha256
    And the kept set holds "tools/myapp/scratch.txt" from the dispatch instance as discarded
    # files/ is due a day ahead: shown due, then gone a day later.
    When 2 days pass for the kept set entry of the dispatch instance
    And I run niwa reap from the workspace root
    Then the kept set holds "tools/myapp/results.txt" from the dispatch instance with its recorded sha256
    When 1 day passes for the kept set entry of the dispatch instance
    And I run niwa reap from the workspace root
    Then the kept set entry of the dispatch instance holds no "files" part
    And the kept set holds "tools/myapp/scratch.txt" from the dispatch instance as discarded
    When I run "niwa list --kept" from the workspace root
    Then the listing gives the "discarded" part as "not-due"
    # discarded/ is due when the 30-day restore window ends.
    When 28 days pass for the kept set entry of the dispatch instance
    And I run "niwa list --kept" from the workspace root
    Then the exit code is 0
    And the listing gives the "discarded" part as "due"
    When I run niwa reap from the workspace root
    Then the kept set holds "tools/myapp/scratch.txt" from the dispatch instance as discarded
    When I run niwa reap from the workspace root
    Then the kept set holds "tools/myapp/scratch.txt" from the dispatch instance as discarded
    When 1 day passes for the kept set entry of the dispatch instance
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the kept set holds no entry
