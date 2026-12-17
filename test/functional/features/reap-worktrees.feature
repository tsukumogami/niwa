Feature: niwa reap judges linked worktrees under .niwa/worktrees as destroy does
  The reap pass sets the linked worktrees it finds under each unit's
  .niwa/worktrees on its own copy of the policy, so a clean worktree, or an
  empty .niwa/worktrees, no longer keeps a unit, while a worktree holding
  an untracked file or a commit that isn't pushed still does, with the line
  an unforced niwa destroy of the same sandbox refuses with.

  The suite's repositories are local bare repositories reached by file URL,
  which the rule's git calls refuse outside the test build, so each scenario
  admits them with NIWA_TEST_REMOVAL_FILE_REMOTES.

  @reap-worktrees
  Scenario: reap removes an instance whose only extra content is a clean linked worktree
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
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    When I run "niwa dispatch reap-clean-wt --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a clean session worktree "wt-one" of repo "tools/myapp" is made in the dispatch instance
    And the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" is deleted from the Agent View
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the error output contains "reaped 1 unit"
    And the dispatch instance no longer exists

  @reap-worktrees
  Scenario: reap removes an instance whose .niwa/worktrees is empty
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
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2"
    When I run "niwa dispatch reap-empty-wt --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a file ".niwa/worktrees/placeholder" is written in the dispatch instance with content "x"
    And a file ".niwa/worktrees/placeholder" is removed from the dispatch instance
    And the dispatch session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" is deleted from the Agent View
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the error output contains "reaped 1 unit"
    And the dispatch instance no longer exists

  @reap-worktrees
  Scenario: reap keeps an instance whose linked worktree holds an untracked file, as destroy refuses it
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
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e3e3e3e3-e3e3-4e3e-8e3e-e3e3e3e3e3e3"
    When I run "niwa dispatch reap-untracked-wt --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a clean session worktree "wt-one" of repo "tools/myapp" is made in the dispatch instance
    And a file ".niwa/worktrees/wt-one/notes.txt" is written in the dispatch instance with content "x"
    And the dispatch session "e3e3e3e3-e3e3-4e3e-8e3e-e3e3e3e3e3e3" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "repository check: .niwa/worktrees/wt-one: untracked files: notes.txt"
    And the dispatch instance still exists
    When I note the "repository" check line of the error output
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "reaped 0 units"
    And the error output has the noted check line in a kept-unit line

  @reap-worktrees
  Scenario: reap keeps an instance whose linked worktree holds an unpushed commit, as destroy refuses it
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
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4"
    When I run "niwa dispatch reap-commit-wt --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a linked worktree ".niwa/worktrees/wt-two" of repo "tools/myapp" holds a commit on branch "worktree-work" in the dispatch instance
    And the dispatch session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4" is deleted from the Agent View
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 1
    And the error output contains "repository check: "
    And the error output contains "branch worktree-work"
    And the dispatch instance still exists
    When I note the "repository" check line of the error output
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "reaped 0 units"
    And the error output has the noted check line in a kept-unit line

  @reap-worktrees
  Scenario: reap keeps an instance whose linked worktree's .git file is unreadable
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
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5"
    When I run "niwa dispatch reap-unreadable-wt --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    When a clean session worktree "wt-one" of repo "tools/myapp" is made in the dispatch instance
    And the file ".niwa/worktrees/wt-one/.git" in the dispatch instance is made unreadable
    And the dispatch session "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5" is deleted from the Agent View
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "reaped 0 units"
    And the error output contains "niwa: kept "
    And the error output contains ".niwa/worktrees/"
    When the file ".niwa/worktrees/wt-one/.git" in the dispatch instance is made readable again
