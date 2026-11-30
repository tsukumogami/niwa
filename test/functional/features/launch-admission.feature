Feature: niwa dispatch: free-disk launch floor
  `niwa dispatch` reads free disk on the volume holding the workspace root and
  refuses the launch, before creating anything, when it is under the machine's
  floor. The scenarios force a refusal with a floor larger than any test disk,
  so no fake reading is needed.

  Design: docs/designs/DESIGN-launch-free-space-floor.md

  @critical
  Scenario: a scenario that sets no machine config launches on the sandbox floor
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    And a fake claude for dispatch with session "12121212-1212-4212-8212-121212121212"
    When I run "niwa dispatch x --detach" from the workspace root
    Then the exit code is 0
    And the stderr does not contain "admission"
    And the stderr does not contain "refused"
    And a dispatch instance was created with a well-formed instance file
    When I run "niwa create" from workspace root
    Then the exit code is 0
    And the stderr does not contain "admission"
    And the stderr does not contain "refused"
    And the instance "myws" exists

  @critical
  Scenario: dispatch under a machine floor is refused and creates nothing
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      admission.disk_floor_gib = 1000000
      """
    # The scenario's floor replaces the sandbox's seeded one: one key, no second.
    And the niwa machine config sets global admission disk_floor_gib to 1000000 once
    And a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    And I record the workspace root entries
    When I run "niwa dispatch x --detach" from the workspace root
    Then the exit code is not 0
    And the stderr starts with "niwa: refused: free disk is under this machine's launch floor; nothing was created"
    And the stderr contains "resource: disk, volume holding"
    And the stderr contains "GiB available"
    And the stderr contains "floor:    1000000 GiB (machine)"
    And no dispatch instance remains
    And the workspace root entries are unchanged

  @critical
  Scenario: a refusal ends with a way-out block and the workspace hint, and removes nothing
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [session.admission]
      way_out = "For caches and session transcripts, see docs/cleanup.md"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      admission.disk_floor_gib = 1000000
      """
    And a fake claude for dispatch with session "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    And I record the workspace root entries
    When I run "niwa dispatch x --detach" from the workspace root
    Then the exit code is not 0
    And the stderr contains "way out (the opportunistic reap has already run; nothing here is removed):"
    And the stderr contains "  reap would remove: none"
    And the stderr does not contain "(none)"
    And the stderr contains "reap keeps 0 instances:"
    And the stderr contains "run 'niwa reap --verdict-only' for every check and path."
    And the stderr contains "For caches and session transcripts, see docs/cleanup.md"
    And the stderr contains "launch anyway: add --skip-admission"
    And no dispatch instance remains
    And the workspace root entries are unchanged

  @critical
  Scenario: --skip-admission launches under the floor and says so
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      admission.disk_floor_gib = 1000000
      """
    And a fake claude for dispatch with session "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
    When I run "niwa dispatch --skip-admission x --detach" from the workspace root
    Then the exit code is 0
    And the stderr contains "niwa: admission bypassed (--skip-admission): disk "
    And the stderr contains "GiB available, floor 1000000 GiB"
    And the stderr does not contain "refused"
    And the stderr does not contain "way out"
    And a dispatch instance was created with a well-formed instance file

  @critical
  Scenario: dispatch under a workspace floor is refused and ends with the two closing lines
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [session.admission]
      disk_floor_gib = 1000000
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    And a fake claude for dispatch with session "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
    And I record the workspace root entries
    When I run "niwa dispatch x --detach" from the workspace root
    Then the exit code is not 0
    And the stderr contains "floor:    1000000 GiB (workspace)"
    And the stderr contains "  reap would remove: none"
    And the stderr contains these lines in order, each at column 0:
      """
      launch anyway: add --skip-admission
      turn the check off on this machine: [global.admission] enabled = false
      """
    And no dispatch instance remains
    And the workspace root entries are unchanged

  @critical
  Scenario: the machine off switch lets a dispatch under the floor launch with no admission output
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      admission.disk_floor_gib = 1000000
      admission.enabled = false
      """
    And a fake claude for dispatch with session "ffffffff-ffff-4fff-8fff-ffffffffffff"
    When I run "niwa dispatch x --detach" from the workspace root
    Then the exit code is 0
    And the stderr does not contain "admission"
    And the stderr does not contain "refused"
    And the stderr does not contain "floor"
    And a dispatch instance was created with a well-formed instance file

  @critical
  Scenario: create under a machine floor is refused with the dispatch block and creates nothing
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      admission.disk_floor_gib = 1000000
      """
    And I record the workspace root entries
    When I run "niwa create --json" from workspace root
    Then the exit code is not 0
    And the output is empty
    And the stderr starts with "niwa: refused: free disk is under this machine's launch floor; nothing was created"
    And the stderr contains "floor:    1000000 GiB (machine)"
    And the stderr contains "way out (the opportunistic reap has already run; nothing here is removed):"
    And the stderr contains these lines in order, each at column 0:
      """
      launch anyway: add --skip-admission
      turn the check off on this machine: [global.admission] enabled = false
      """
    And the workspace root entries are unchanged

  @critical
  Scenario: create --skip-admission under the floor creates the instance and says so
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      admission.disk_floor_gib = 1000000
      """
    When I run "niwa create --skip-admission --json" from workspace root
    Then the exit code is 0
    And the stderr contains "niwa: admission bypassed (--skip-admission): disk "
    And the stderr contains "GiB available, floor 1000000 GiB"
    And the stderr does not contain "refused"
    And the stderr does not contain "way out"
    And the output contains "myws"
    And the instance "myws" exists

  @critical
  Scenario: the machine off switch lets a create under the floor go ahead with no admission output
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      admission.disk_floor_gib = 1000000
      admission.enabled = false
      """
    When I run "niwa create" from workspace root
    Then the exit code is 0
    And the stderr does not contain "admission"
    And the stderr does not contain "refused"
    And the instance "myws" exists

  @critical
  Scenario: a negative workspace floor stops both dispatch and create with the load error
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the workspace config gains:
      """
      [session.admission]
      disk_floor_gib = -1
      """
    And a fake claude for dispatch with session "99999999-9999-4999-8999-999999999999"
    And I record the workspace root entries
    When I run "niwa dispatch x --detach" from the workspace root
    Then the exit code is not 0
    And the stderr contains "disk_floor_gib"
    And the stderr contains "workspace.toml"
    And the stderr does not contain "admission bypassed"
    And the stderr does not contain "refused: free disk"
    And the workspace root entries are unchanged
    When I run "niwa create" from workspace root
    Then the exit code is not 0
    And the stderr contains "disk_floor_gib"
    And the stderr contains "workspace.toml"
    And the stderr does not contain "admission bypassed"
    And the stderr does not contain "refused: free disk"
    And the workspace root entries are unchanged
