Feature: niwa hold end lets a person end the hold of a program that is gone
  A program that hosts Claude Code holds the instance its session is in, and
  niwa keeps that instance whole meanwhile. When the program is gone, a person
  at a terminal ends the hold with the code shown there. The instance is then
  judged by the ordinary rules.

  No niwa command makes a hold, since only the library does, so each scenario
  writes the program's record itself. The instance is one a reap would remove:
  its session has ended and the over command says its work is over.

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
    And a fake claude for dispatch with session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6"
    When I run "niwa dispatch hold --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the dispatch session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6" has exited
    And the over command is a script that logs each call and exits 0

  @critical
  Scenario: a held instance stays until a person ends the hold
    Given the program "example.host" holds session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6" in the dispatch instance
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "a program that hosts Claude Code holds session e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6"
    When I end the hold on session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6" at a terminal, typing "something else"
    Then the exit code is not 0
    And the output contains "the code typed didn't match"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    When I end the hold on session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6" at a terminal, typing the code shown
    Then the exit code is 0
    And the output contains "Program example.host (copy copy-1) holds session"
    And the output contains "niwa: ended the hold on session e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6"
    And the dispatch instance still exists
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists

  @critical
  Scenario: a record niwa can't read keeps the instance until a person ends that hold
    Given the holder record of session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6" can't be read
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    When I end the hold on session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6" at a terminal, typing the code shown
    Then the exit code is 0
    And the output contains "niwa can't read the holder record of session"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
