@release
Feature: a released squash-merged branch lets cleanup remove its instance
  A squash merge lands a branch's changes as a new commit. The branch's own
  commits are then in no remote branch, and when a later commit on the pull
  request rewrote the same lines the default branch doesn't hold them by
  content either, so cleanup keeps the instance. niwa release add names the
  pull request that holds them; niwa asks the forge whether it merged into
  the default branch with the branch's commit in its history, and records
  the release only when it did. A later cleanup lets the released branch go
  and writes a removal record niwa release log prints.

  The forge is a fake GitHub API answering from the local bare repository,
  and the clone's origin is pointed at that bare repository by file URL,
  which the removal check admits under NIWA_TEST_REMOVAL_FILE_REMOTES.

  @critical
  Scenario: a released branch lets cleanup remove the instance and the removal is logged
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And the sandbox git config sends "https://github.com/acme/myapp" to source repo "myapp"
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "https://github.com/acme/myapp"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And the copy-rule claude stub is on PATH
    And a fake forge serves source repo "myapp" as "acme/myapp"
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And repo "tools/myapp" of the dispatch instance has its origin at source repo "myapp"
    And branch "feature" of repo "tools/myapp" in the dispatch instance is pushed and squash-merged as pull request 7
    And pull request 8 is open with branch "feature" of repo "tools/myapp" in the dispatch instance as its head
    And a commit is made on branch "unreleased" in repo "tools/myapp" of the dispatch instance
    And I run "niwa stop {instance}" on the worker
    Then the exit code is 0

    When I run "niwa cleanup {instance}" on the worker
    Then the exit code is 1
    And the error output contains "branch feature"
    And the error output contains "pushed but not matched by content"
    And the error output contains "niwa release add"
    And the error output contains "branch unreleased"
    And the worker's instance directory and session record exist

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 8" on the worker
    Then the exit code is 1
    And the error output contains "release-not-merged"
    When I run "niwa cleanup {instance}" on the worker
    Then the exit code is 1
    And the worker's instance directory and session record exist

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr https://github.com/acme/myapp/pull/7" on the worker
    Then the exit code is 0
    And the output contains "released branch feature"
    And the fake forge saw a read of pull request 7 and 2 compare calls

    When I run "niwa cleanup {instance}" on the worker
    Then the exit code is 1
    And the error output contains "branch unreleased"
    And the error output contains "would let go branch feature"
    And the worker's instance directory and session record exist

    When branch "unreleased" of repo "tools/myapp" in the dispatch instance is deleted, with "feature" checked out
    And I run "niwa cleanup {instance} --json" on the worker
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.cleanup/v1"
    And the JSON field "released.0.name" is "feature"
    And the JSON field "released.0.repo" is "tools/myapp"
    And the JSON field "released.0.check" is "checked"
    And the JSON field "released.0.proof" is "https://github.com/acme/myapp/pull/7"
    And the worker's instance directory and session record are gone

    When I run "niwa release log" on the worker
    Then the exit code is 0
    And the output names the worker's instance
    And the output contains "tools/myapp branch feature"
    And the output contains "https://github.com/acme/myapp/pull/7"
    And the output contains "checked"
