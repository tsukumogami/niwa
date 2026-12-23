Feature: niwa reap trims idle build trees in units that stay
  A unit the removal rule keeps still holds its build output. When its
  session is stopped, reap removes each idle build tree in it: a git-ignored
  directory carrying a CACHEDIR.TAG with the standard signature, or one the
  repository declares in build_trees, that no process uses and nothing wrote
  within trim_after. The instance, its clone, every other file and the
  session stay.

  The suite's repositories are local bare repositories reached by file URL,
  which the rule's git calls refuse outside the test build, so each scenario
  admits them with NIWA_TEST_REMOVAL_FILE_REMOTES.

  @critical
  Scenario: a stopped unit that isn't over loses its tagged idle build tree and keeps everything else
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
      command = "echo 'pull request open'; exit 1"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "71717171-7171-4717-8717-717171717171"
    When I run "niwa dispatch trim-my-target --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    Given repo "tools/myapp" of the dispatch instance holds an idle tagged build tree "target/"
    And repo "tools/myapp" of the dispatch instance holds an idle untagged build tree "scratch/"
    And the dispatch session "71717171-7171-4717-8717-717171717171" has exited
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output contains "trim: tools/myapp/target/ (idle build tree)"
    And the output does not contain "tools/myapp/scratch/ (idle build tree)"
    And the build tree "target/" of repo "tools/myapp" in the dispatch instance is still there in full
    When the dispatch instance's contents apart from its build trees are recorded
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the build tree "target/" of repo "tools/myapp" in the dispatch instance is gone
    And the build tree "scratch/" of repo "tools/myapp" in the dispatch instance is still there in full
    And the dispatch instance's contents apart from its build trees are unchanged
    And the error output contains "niwa: trimmed tools/myapp/target/ in "
    And the error output contains "niwa: reaped 0 units, trimmed 1 build tree, kept 0 (0 held, 0 could not check);"
    And a dispatch-origin mapping exists for session "71717171-7171-4717-8717-717171717171"

  @critical
  Scenario: a directory declared in build_trees is trimmed when idle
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
      build_trees = ["dist/"]

      [session.over]
      command = "echo 'pull request open'; exit 1"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "72727272-7272-4727-8727-727272727272"
    When I run "niwa dispatch trim-my-dist --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    Given repo "tools/myapp" of the dispatch instance holds an idle untagged build tree "dist/"
    And the dispatch session "72727272-7272-4727-8727-727272727272" has exited
    When the dispatch instance's contents apart from its build trees are recorded
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the build tree "dist/" of repo "tools/myapp" in the dispatch instance is gone
    And the dispatch instance's contents apart from its build trees are unchanged
    And the error output contains "trimmed 1 build tree,"

  Scenario: with trim off, reap trims nothing and reports 0 trimmed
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

      [session.removal]
      trim = false

      [session.over]
      command = "echo 'pull request open'; exit 1"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "73737373-7373-4737-8737-737373737373"
    When I run "niwa dispatch keep-my-target --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    Given repo "tools/myapp" of the dispatch instance holds an idle tagged build tree "target/"
    And the dispatch session "73737373-7373-4737-8737-737373737373" has exited
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the build tree "target/" of repo "tools/myapp" in the dispatch instance is still there in full
    And the error output contains "niwa: reaped 0 units, trimmed 0 build trees, kept 0 (0 held, 0 could not check);"
