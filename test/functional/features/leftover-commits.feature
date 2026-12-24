Feature: a commit only a clone's logs hold keeps the unit, unless it is no loss
  A commit on a deleted branch is still in the log of HEAD, and that log goes
  with the instance. A reap keeps the unit for it. A commit an amend replaced is
  in the same log and is no loss, so it goes and the removal record names it.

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
    When I run "niwa dispatch leftover --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the dispatch session "d5d5d5d5-d5d5-4d5d-8d5d-d5d5d5d5d5d5" has exited
    And the over command is a script that logs each call and exits 0

  @critical
  Scenario: a commit on a deleted branch keeps the unit until a branch or a remote holds it
    When a commit is made on branch "left-behind" in repo "tools/myapp" of the dispatch instance
    And git "checkout -q main" is run in repo "tools/myapp" of the dispatch instance
    And git "branch -q -D left-behind" is run in repo "tools/myapp" of the dispatch instance
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "work nobody pushed"
    And the error output contains "is on no branch, tag, stash or remote; to save it: git -C"
    # HEAD@{1} is where HEAD was before the checkout of main.
    When git "push -q origin HEAD@{1}:refs/heads/saved" is run in repo "tools/myapp" of the dispatch instance
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists

  @critical
  Scenario: a commit an amend replaced goes, and the removal record names it
    When a commit is made on branch "amended" in repo "tools/myapp" of the dispatch instance
    And a file "tools/myapp/unpushed-work.txt" holding "a second try" is in the dispatch instance
    And git "commit -q -a --amend -m second" is run in repo "tools/myapp" of the dispatch instance
    And git "push -q origin amended" is run in repo "tools/myapp" of the dispatch instance
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance no longer exists
    When I run "niwa release log" from the workspace root
    Then the exit code is 0
    And the output contains "tools/myapp commit "
    And the output contains "let go: it was amended"
