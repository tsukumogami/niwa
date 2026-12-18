Feature: a removal that stops partway is finished by running it again
  niwa cleanup, destroy and the reap pass flip an instance to removing before
  they delete anything. A removal that fails partway through its deletion
  leaves the instance behind, labeled half-removed, and running the same
  command again finishes it (docs/guides/half-made-and-half-removed.md).

  The fault is the harness's own: an env-gated test hook runs a command inside
  the scenario's temp workspace right before the directory is deleted, and the
  command makes the instance's clone directory read-only, so the delete
  stops at it. Only a directory mode changes, so the instance still reads as
  clean to the checks a rerun makes. The scenario lifts the fault before the rerun, as a person would fix
  the permission. The Claude Code side is the copy-rule stub
  (internal/testutil/claudestub).

  @critical
  Scenario: a cleanup that fails partway leaves a half-removed instance and a rerun finishes it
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
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --detach --json TASK-ONE"
    Then the output is one JSON document of kind "niwa.dispatch/v1"
    When I run "niwa stop {instance} --json" on the worker under a pty
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And I set env "NIWA_TEST_REMOVAL_PLANT_AT" to "before-delete"
    And I set env "NIWA_TEST_REMOVAL_PLANT_CMD" to "chmod 555 $NIWA_PLANT_INSTANCE_PATH/tools/myapp"
    When I run "niwa cleanup {session-id} --json" on the worker at a terminal
    Then the exit code is 1
    And the output is one JSON document of kind "niwa.refusal/v1"
    And the refusal reason is "cleanup-incomplete"
    And the worker's instance still holds a read-only directory
    When I run "niwa list" on the workspace root
    Then the exit code is 0
    And the output contains "(half-removed)"
    When I run "niwa sessions" on the workspace root
    Then the exit code is 0
    And the output names the worker's session
    When the harness lifts the read-only fault
    And I run "niwa cleanup {session-id} --json" on the worker at a terminal
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.cleanup/v1"
    And the worker's instance directory and session record are gone
    When I run "niwa list" on the workspace root
    Then the exit code is 0
    And the output does not contain "(half-removed)"
    When I run "niwa sessions" on the workspace root
    Then the exit code is 0
    And the output does not name the worker's session

  # The instance's lock is held for a second, as a removal that is still
  # running holds it. apply waits for the lock, then reads the marker under it
  # and refuses: nothing is applied to a half-removed instance, and the way out
  # is niwa destroy.
  Scenario: niwa apply waits for a running removal and then refuses a half-removed instance, naming niwa destroy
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
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --detach --json TASK-ONE"
    Then the output is one JSON document of kind "niwa.dispatch/v1"
    When I run "niwa stop {instance} --json" on the worker under a pty
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And I set env "NIWA_TEST_REMOVAL_PLANT_AT" to "before-delete"
    And I set env "NIWA_TEST_REMOVAL_PLANT_CMD" to "chmod 555 $NIWA_PLANT_INSTANCE_PATH/tools/myapp"
    When I run "niwa cleanup {session-id} --json" on the worker at a terminal
    Then the exit code is 1
    And the output is one JSON document of kind "niwa.refusal/v1"
    And the refusal reason is "cleanup-incomplete"
    And the worker's instance still holds a read-only directory
    When I run "niwa apply --instance {instance}" on the worker while a removal holds its instance lock for 1 second
    Then the exit code is 1
    And the error output contains "is half-removed"
    And the error output contains "niwa destroy"
    And the worker's instance still holds a read-only directory
