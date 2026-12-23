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
    And an https git server is running
    And the https git server serves "acme/myapp.git" holding the fake forge's branches
    And repo "tools/myapp" of the dispatch instance has remote "proof" at "https://{server}/acme/myapp.git"
    And the workspace configuration lists the proof remote prefix "https://{server}/acme/"
    And pull request 8 is open with branch "feature" of repo "tools/myapp" in the dispatch instance as its head
    And a commit is made on branch "unreleased" in repo "tools/myapp" of the dispatch instance
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0

    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output contains "branch feature"
    And the error output contains "pushed but not matched by content"
    And the error output contains "niwa release add"
    And the error output contains "branch unreleased"
    And the worker's instance directory and session record exist

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 8" on the worker
    Then the exit code is 1
    And the error output contains "release-not-merged"
    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the worker's instance directory and session record exist

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr https://github.com/acme/myapp/pull/7" on the worker
    Then the exit code is 0
    And the output contains "released branch feature"
    And the fake forge saw a read of pull request 7 and 2 compare calls

    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output contains "branch unreleased"
    And the error output contains "would let go branch feature"
    And the worker's instance directory and session record exist

    # Deleting the branch doesn't let its commit go: the clone's log still has
    # it. Its change on a remote branch does, one apart from feature, so that
    # only the release lets feature go.
    When branch "unreleased" of repo "tools/myapp" in the dispatch instance is deleted, with "feature" checked out
    And I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output contains "work nobody pushed"
    And the error output contains "is on no branch, tag, stash or remote"
    And the worker's instance directory and session record exist
    When the change of the lost commit "work nobody pushed" in repo "tools/myapp" of the dispatch instance is pushed as branch "saved", with "feature" checked out after
    And I run "niwa cleanup {instance} --json" on the worker at a terminal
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

  # The clone's origin is the source repository's file URL, which no proof
  # remote prefix may name, so the rule proves against an https copy of the
  # forge's branches under a proof_remotes prefix instead. The copy leaves
  # out the forge's refs/pull/ refs, which would hold the squash-merged
  # branch by ancestry.
  @critical
  Scenario: a released branch lets retire remove the instance, and a moved one keeps it again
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
    And an https git server is running
    And the https git server serves "acme/myapp.git" holding the fake forge's branches
    And repo "tools/myapp" of the dispatch instance has remote "proof" at "https://{server}/acme/myapp.git"
    And the workspace configuration lists the proof remote prefix "https://{server}/acme/"
    And a commit is made on branch "unreleased" in repo "tools/myapp" of the dispatch instance
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0

    When I run "niwa retire {instance}" on the worker under a pty
    Then the exit code is 0
    And the output contains "pushed but not matched by content: branch feature"
    And the output contains "niwa release add"
    And the output contains "branch unreleased (isn't pushed)"
    And the worker's instance directory and session record exist

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 7" on the worker
    Then the exit code is 0
    When I note the commit of branch "feature" of repo "tools/myapp" in the dispatch instance
    When branch "unreleased" of repo "tools/myapp" in the dispatch instance is deleted, with "feature" checked out
    And I run "niwa retire {instance}" on the worker under a pty
    Then the exit code is 0
    And the output contains "work nobody pushed"
    And the output contains "is on no branch, tag, stash or remote"
    And the worker's instance directory and session record exist
    When the change of the lost commit "work nobody pushed" in repo "tools/myapp" of the dispatch instance is pushed as branch "saved", with "feature" checked out after
    And branch "feature" of repo "tools/myapp" in the dispatch instance moves on by one commit
    And I run "niwa retire {instance}" on the worker under a pty
    Then the exit code is 0
    And the output contains "pushed but not matched by content: branch feature"
    And the worker's instance directory and session record exist

    # Back at the released commit the release applies again. The commit reset
    # away is lost work of its own until its change is on the remote.
    When branch "feature" of repo "tools/myapp" in the dispatch instance moves back one commit
    And I run "niwa retire {instance}" on the worker under a pty
    Then the exit code is 0
    And the output contains "later work"
    And the output contains "is on no branch, tag, stash or remote"
    And the output does not contain "pushed but not matched by content"
    And the worker's instance directory and session record exist
    When the change of the lost commit "later work" in repo "tools/myapp" of the dispatch instance is pushed as branch "saved-later", with "feature" checked out after
    And I run "niwa retire {instance}" on the worker under a pty
    Then the exit code is 0
    And the output contains "and removed it"
    And the worker's instance directory and session record are gone
    When I run "niwa release log" on the worker
    Then the exit code is 0
    And the output names the worker's instance
    And the output contains "tools/myapp branch feature"
    And the output contains the noted commit
    And the output contains "https://github.com/acme/myapp/pull/7"

  Scenario: a retire that keeps the instance after claude rm ran leaves the removal record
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
    And an https git server is running
    And the https git server serves "acme/myapp.git" holding the fake forge's branches
    And repo "tools/myapp" of the dispatch instance has remote "proof" at "https://{server}/acme/myapp.git"
    And the workspace configuration lists the proof remote prefix "https://{server}/acme/"
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0
    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 7" on the worker
    Then the exit code is 0

    # The plant makes the tombstone read as a workspace root, which the
    # destroy refuses before it removes anything.
    Given I set env "NIWA_TEST_REMOVAL_PLANT_AT" to "removal-record"
    And I set env "NIWA_TEST_REMOVAL_PLANT_CMD" to "touch $NIWA_PLANT_INSTANCE_PATH/.niwa/workspace.toml"
    When I run "niwa retire {instance}" on the worker under a pty
    Then the exit code is 0
    And the output contains "removing it failed"
    And the worker's instance directory and session record exist
    # claude rm can delete a session's own directory, so once it has run what
    # the record lists may be gone, and the record stays.
    When I run "niwa release log" on the worker
    Then the exit code is 0
    And the output contains "tools/myapp branch feature"

  # Each proof the forge contradicts is refused with its own word, and
  # nothing is recorded: the release log stays empty and cleanup still keeps
  # the instance. The commit-not-in-pull-request word covers a head that
  # doesn't hold the branch's commit and a compare the forge answers 422
  # because it doesn't know the commit at all.
  Scenario: a proof the forge contradicts is refused with its word and records nothing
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
    And pull request 9 is merged into branch "release" with branch "feature" of repo "tools/myapp" in the dispatch instance as its head
    And pull request 10 is merged into main with main as its head
    And a commit is made on branch "unreleased" in repo "tools/myapp" of the dispatch instance
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 8" on the worker
    Then the exit code is 1
    And the error output contains "release-not-merged"
    And the error output contains "https://github.com/acme/myapp/pull/8"
    And the error output contains "nothing was recorded"

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 9" on the worker
    Then the exit code is 1
    And the error output contains "release-wrong-base"
    And the error output contains "https://github.com/acme/myapp/pull/9"
    And the error output contains "nothing was recorded"

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 10" on the worker
    Then the exit code is 1
    And the error output contains "release-commit-not-in-pr"
    And the error output contains "https://github.com/acme/myapp/pull/10"
    And the error output contains "nothing was recorded"

    Given the fake forge answers a compare naming a commit it doesn't know with 422
    When I run "niwa release add {instance} --repo tools/myapp --branch unreleased --pr 7" on the worker
    Then the exit code is 1
    And the error output contains "release-commit-not-in-pr"
    And the error output contains "doesn't know commit"
    And the error output contains "nothing was recorded"

    When I run "niwa release log" on the worker
    Then the exit code is 0
    And the output contains "no removal let released work go"
    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output contains "branch feature"
    And the error output does not contain "would let go"
    And the worker's instance directory and session record exist

  # A proof niwa can't check is refused with release-unchecked and its
  # cause, and records nothing, until --unchecked acknowledges it for the one
  # branch named. Pull request 11 doesn't exist, so the forge answers 404;
  # pull request 12 is answered 500. --unchecked never turns a proof the
  # forge contradicts into a release.
  Scenario: an uncheckable proof is refused unless acknowledged for the one branch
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
    And an https git server is running
    And the https git server serves "acme/myapp.git" holding the fake forge's branches
    And repo "tools/myapp" of the dispatch instance has remote "proof" at "https://{server}/acme/myapp.git"
    And the workspace configuration lists the proof remote prefix "https://{server}/acme/"
    And pull request 8 is open with branch "feature" of repo "tools/myapp" in the dispatch instance as its head
    And the fake forge answers a read of pull request 12 with status 500
    And a commit is made on branch "unreleased" in repo "tools/myapp" of the dispatch instance
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 11" on the worker
    Then the exit code is 1
    And the error output contains "release-unchecked"
    And the error output contains "not-found"
    And the error output contains "https://github.com/acme/myapp/pull/11"
    And the error output contains "nothing was recorded"
    And the error output contains "--unchecked"

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 12" on the worker
    Then the exit code is 1
    And the error output contains "release-unchecked"
    And the error output contains "forge-error"
    And the error output contains "https://github.com/acme/myapp/pull/12"
    And the error output contains "nothing was recorded"
    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output does not contain "would let go"

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 8 --unchecked" on the worker
    Then the exit code is 1
    And the error output contains "release-not-merged"
    And the error output contains "nothing was recorded"

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 12 --unchecked" on the worker
    Then the exit code is 0
    And the output contains "unchecked (forge-error)"
    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 11 --unchecked" on the worker
    Then the exit code is 0
    And the output contains "released branch feature"
    And the output contains "unchecked (not-found)"

    # The acknowledgement held for feature alone.
    When I run "niwa release add {instance} --repo tools/myapp --branch unreleased --pr 11" on the worker
    Then the exit code is 1
    And the error output contains "release-unchecked"
    And the error output contains "not-found"

    # Deleting the branch doesn't let its commit go: the clone's log still has
    # it. Its change on a remote branch does, one apart from feature, so that
    # only the release lets feature go.
    When branch "unreleased" of repo "tools/myapp" in the dispatch instance is deleted, with "feature" checked out
    And I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output contains "work nobody pushed"
    And the error output contains "is on no branch, tag, stash or remote"
    And the worker's instance directory and session record exist
    When the change of the lost commit "work nobody pushed" in repo "tools/myapp" of the dispatch instance is pushed as branch "saved", with "feature" checked out after
    And I run "niwa cleanup {instance} --json" on the worker at a terminal
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.cleanup/v1"
    And the JSON field "released.0.name" is "feature"
    And the JSON field "released.0.check" is "unchecked"
    And the JSON field "released.0.cause" is "not-found"
    And the JSON field "released.0.proof" is "https://github.com/acme/myapp/pull/11"
    And the worker's instance directory and session record are gone

    When I run "niwa release log" on the worker
    Then the exit code is 0
    And the output names the worker's instance
    And the output contains "tools/myapp branch feature"
    And the output contains "https://github.com/acme/myapp/pull/11"
    And the output contains "unchecked (not-found)"

  # list and withdraw ask the forge nothing. A release applies only while the
  # branch points at the commit it was pinned to: a branch that moved on or
  # was deleted lists as not applying, and a second release add for the same
  # branch replaces the first. Pull request 13's head is the moved branch's
  # tip.
  Scenario: releases are listed, replaced and withdrawn, and stop applying when the branch moves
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
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0

    When I run "niwa release list {instance}" on the worker
    Then the exit code is 0
    And the output contains "holds no release"

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 7" on the worker
    Then the exit code is 0
    And the fake forge saw a read of pull request 7 and 2 compare calls
    When I note the commit of branch "feature" of repo "tools/myapp" in the dispatch instance
    And I run "niwa release list {instance}" on the worker
    Then the exit code is 0
    And the output contains "tools/myapp branch feature at"
    And the output contains the noted commit
    # The fake forge isn't GitHub's own API, so the list names it.
    And the output contains "https://github.com/acme/myapp/pull/7 via http://"
    And the output contains "  checked  applies"

    When branch "feature" of repo "tools/myapp" in the dispatch instance moves on by one commit
    And I run "niwa release list {instance}" on the worker
    Then the exit code is 0
    And the output contains "https://github.com/acme/myapp/pull/7 via http://"
    And the output contains "  checked  doesn't apply"
    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output contains "branch feature"
    And the error output does not contain "would let go"
    And the worker's instance directory and session record exist

    When pull request 13 is merged into main with branch "feature" of repo "tools/myapp" in the dispatch instance as its head, pushed to the forge
    And I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 13" on the worker
    Then the exit code is 0
    And the fake forge saw a read of pull request 13 and 2 compare calls
    When I run "niwa release list {instance}" on the worker
    Then the exit code is 0
    And the output contains "https://github.com/acme/myapp/pull/13 via http://"
    And the output contains "  checked  applies"
    And the output does not contain "pull/7"

    # Withdrawing the release that applies puts the branch back under the
    # unpushed-work check.
    When I run "niwa release withdraw {instance} --repo tools/myapp --branch feature" on the worker
    Then the exit code is 0
    And the output contains "withdrew the release of branch feature"
    When I run "niwa release list {instance}" on the worker
    Then the exit code is 0
    And the output contains "holds no release"
    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output contains "branch feature"
    And the error output does not contain "would let go"

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 13" on the worker
    Then the exit code is 0
    And the fake forge saw a read of pull request 13 and 2 compare calls
    When branch "feature" of repo "tools/myapp" in the dispatch instance is deleted, with "main" checked out
    And I run "niwa release list {instance}" on the worker
    Then the exit code is 0
    And the output contains "https://github.com/acme/myapp/pull/13 via http://"
    And the output contains "  checked  doesn't apply"
    When I run "niwa release withdraw {instance} --repo tools/myapp --branch feature" on the worker
    Then the exit code is 0
    When I run "niwa release withdraw {instance} --repo tools/myapp --branch feature" on the worker
    Then the exit code is 1
    And the error output contains "release-item-unknown"
    And the error output contains "nothing was changed"
    When I run "niwa release list {instance}" on the worker
    Then the exit code is 0
    And the output contains "holds no release"
    And the fake forge saw no request

  # A session can't release its own work or drop a release: release add and
  # withdraw run from the worker's instance, or with the worker's
  # NIWA_DISPATCH_ID set, are refused with release-inside-instance before the
  # forge is asked anything, and the release already in place is left as it
  # was. The other scenarios run niwa release from the workspace root with the
  # dispatch variables stripped, which is outside the instance.
  Scenario: release add and withdraw are refused from inside the worker's instance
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
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0
    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 7" on the worker
    Then the exit code is 0
    And the fake forge saw a read of pull request 7 and 2 compare calls

    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 7" in the worker's instance
    Then the exit code is 1
    And the error output contains "release-inside-instance"
    And the error output contains "the working directory is inside instance"
    When I run "niwa release withdraw {instance} --repo tools/myapp --branch feature" in the worker's instance
    Then the exit code is 1
    And the error output contains "release-inside-instance"
    When I run "niwa release add {instance} --repo tools/myapp --branch feature --pr 7 --unchecked" on the worker with "NIWA_DISPATCH_ID" set to "{dispatch-id}"
    Then the exit code is 1
    And the error output contains "release-inside-instance"
    And the error output contains "NIWA_DISPATCH_ID is set"
    When I run "niwa release withdraw {instance} --repo tools/myapp --branch feature" on the worker with "NIWA_DISPATCH_ID" set to "{dispatch-id}"
    Then the exit code is 1
    And the error output contains "release-inside-instance"
    And the fake forge saw no request

    # list reads only, so it runs from inside the instance too.
    When I run "niwa release list {instance}" in the worker's instance
    Then the exit code is 0
    And the output contains "https://github.com/acme/myapp/pull/7 via http://"
    And the output contains "  checked  applies"
    When I run "niwa release list {instance}" on the worker
    Then the exit code is 0
    And the output contains "https://github.com/acme/myapp/pull/7 via http://"
    And the output contains "  checked  applies"
    And the fake forge saw no request

  # A squash-merged commit can be left on a worktree's detached HEAD alone,
  # with its branch deleted. release add --detached names the worktree by its
  # path inside the instance and pins the release to its HEAD. A removal
  # record that can't be written keeps the instance with
  # removal-record-unwritten and leaves no record; once it can, cleanup lets
  # the detached HEAD go and the log names it.
  @critical
  Scenario: a released detached HEAD lets cleanup remove the instance, and an unwritten record keeps it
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
    And an https git server is running
    And the https git server serves "acme/myapp.git" holding the fake forge's branches
    And repo "tools/myapp" of the dispatch instance has remote "proof" at "https://{server}/acme/myapp.git"
    And the workspace configuration lists the proof remote prefix "https://{server}/acme/"
    And branch "feature" of repo "tools/myapp" in the dispatch instance is left only on the detached HEADs of worktrees "myapp-wt" and "myapp-wt2"
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0

    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the worker's instance directory and session record exist

    When I run "niwa release add {instance} --repo tools/myapp --detached myapp-wt --branch feature --pr 7" on the worker
    Then the exit code is not 0
    And the error output contains "one of --branch or --detached"
    When I run "niwa release add {instance} --repo tools/myapp --detached myapp-wt --pr 7" on the worker
    Then the exit code is 0
    And the output contains "released the detached HEAD of worktree myapp-wt in tools/myapp"
    And the fake forge saw a read of pull request 7 and 2 compare calls
    When I run "niwa release list {instance}" on the worker
    Then the exit code is 0
    And the output contains "tools/myapp detached myapp-wt at"
    And the output contains "https://github.com/acme/myapp/pull/7 via http://"
    And the output contains "  checked  applies"
    When I run "niwa release list {instance} --json" on the worker
    Then the exit code is 0
    And the output is one "niwa.release.list/v1" document whose "releases.0.kind" is "detached"
    And the output is one "niwa.release.list/v1" document whose "releases.0.name" is "myapp-wt"
    And the output is one "niwa.release.list/v1" document whose "releases.0.check" is "checked"
    And the output is one "niwa.release.list/v1" document whose "releases.0.applies" is "true"

    # The release names myapp-wt only: myapp-wt2, detached at the same
    # commit, still keeps the instance until it is released too.
    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output contains "myapp-wt2"
    And the worker's instance directory and session record exist
    When I run "niwa release add {instance} --repo tools/myapp --detached myapp-wt2 --pr 7" on the worker
    Then the exit code is 0
    And the fake forge saw a read of pull request 7 and 2 compare calls

    Given I set env "NIWA_TEST_REMOVAL_PLANT_AT" to "removal-record"
    And I set env "NIWA_TEST_REMOVAL_PLANT_CMD" to "exit 1"
    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 1
    And the error output contains "removal-record-unwritten"
    And the worker's instance directory and session record exist
    When I run "niwa cleanup {instance} --json" on the worker at a terminal
    Then the exit code is 1
    And the output is one "niwa.refusal/v1" document whose "reason" is "removal-record-unwritten"
    And the output is one "niwa.refusal/v1" document whose "command" is "cleanup"
    And the worker's instance directory and session record exist
    When I run "niwa release log" on the worker
    Then the exit code is 0
    And the output contains "no removal let released work go"

    Given I set env "NIWA_TEST_REMOVAL_PLANT_AT" to ""
    And I set env "NIWA_TEST_REMOVAL_PLANT_CMD" to ""
    When I run "niwa cleanup {instance}" on the worker under a pty
    Then the exit code is 0
    And the worker's instance directory and session record are gone
    When I run "niwa release log" on the worker
    Then the exit code is 0
    And the output names the worker's instance
    And the output contains "tools/myapp detached myapp-wt"
    And the output contains "https://github.com/acme/myapp/pull/7"

  # A session's worktree whose directory is already gone is judged by its
  # branch before a forced destroy deletes it: a branch only a release holds
  # is deleted, with the removal record written first. The branch is judged
  # against an https copy of the forge's branches under a proof_remotes
  # prefix, as the retire scenario does. niwa destroy honours the instance's
  # releases the same way.
  Scenario: the gone-worktree destroy and niwa destroy honour a release and log the removal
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
    And a worktree of repo "myapp" in the dispatch instance is made at the tip of branch "feature" of repo "tools/myapp" and its directory removed
    And an https git server is running
    And the https git server serves "acme/myapp.git" holding the fake forge's branches
    And repo "tools/myapp" of the dispatch instance has remote "proof" at "https://{server}/acme/myapp.git"
    And the workspace configuration lists the proof remote prefix "https://{server}/acme/"
    And I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0

    When I run "niwa worktree destroy {worktree-id} --force" in the worker's instance, naming the gone worktree
    Then the exit code is 1
    And the error output contains "is already gone; keeping branch"
    When I run "niwa release add {instance} --repo tools/myapp --branch {worktree-branch} --pr 7" on the worker, naming the gone worktree
    Then the exit code is 0
    And the fake forge saw a read of pull request 7 and 2 compare calls
    When I run "niwa worktree destroy {worktree-id} --force" in the worker's instance, naming the gone worktree
    Then the exit code is 0
    And the error output contains "is already gone; released branch"
    And the output contains "session: destroyed"
    When I run "niwa release log" on the worker
    Then the exit code is 0
    And the output names the worker's instance
    And the output contains "tools/myapp branch session/"

    Given branch "feature" of repo "tools/myapp" in the dispatch instance is left only on the detached HEAD of worktree "myapp-wt"
    When I run "niwa destroy {instance}" on the worker
    Then the exit code is not 0
    And the worker's instance directory and session record exist
    When I run "niwa release add {instance} --repo tools/myapp --detached myapp-wt --pr 7" on the worker
    Then the exit code is 0
    When I run "niwa destroy {instance}" on the worker
    Then the exit code is 0
    And the error output contains "lets go"
    And the worker's instance directory is gone
    When I run "niwa release log" on the worker
    Then the exit code is 0
    And the output contains "tools/myapp detached myapp-wt"

  # A release file an earlier instance of the same name left is bound to that
  # instance's creation time and never applies to a new one; niwa create
  # removes it, so the new instance starts with no release.
  Scenario: niwa create removes the release file a removed instance of the same name left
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
    Given a stale release file is left for instance "myws+fresh"
    When I run "niwa create --name fresh" from the workspace root
    Then the exit code is 0
    And the release file of instance "myws+fresh" is gone
    And the error output does not contain "couldn't be removed"
