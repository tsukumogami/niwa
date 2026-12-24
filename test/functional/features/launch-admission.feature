Feature: niwa dispatch: free-disk launch floor
  `niwa dispatch` reads free disk on the volume holding the workspace root and
  refuses the launch, before creating anything, when it is under the machine's
  floor. The scenarios force a refusal with a floor larger than any test disk,
  so no fake reading is needed.

  Design: docs/designs/current/DESIGN-launch-free-space-floor.md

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
    And the stderr contains "pull requests weren't checked here; run 'niwa reap --verdict-only <instance>' for every check and path of one instance."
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
    And the niwa machine config sets no launch floor
    And the niwa machine config holds no global admission disk_floor_gib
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

  # The SessionStart provisioner never refuses. Under the floor it still
  # provisions the instance and writes the mapping, and the session's context
  # carries a warning.

  @critical
  Scenario: a SessionStart hook under the floor provisions anyway and warns in the session context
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
    And a background job state exists for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I pipe a SessionStart hook for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    Then the exit code is 0
    And the instance "myws-aaaaaaaa-aaa" exists
    And the session mapping exists for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    And the output contains "free disk is under this machine's launch floor; the instance was provisioned anyway"
    And the output contains "floor:    1000000 GiB (machine)"
    And the output contains "niwa reap --verdict-only"
    And the error output does not contain "refused"

  # Each refusal and each warning leaves one line in the machine's record, which
  # holds no path.

  @critical
  Scenario: a dispatch refusal and a hook warning each leave one line in the machine record with no path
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
    And a fake claude for dispatch with session "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    When I run "niwa dispatch x --detach" from the workspace root
    Then the exit code is not 0
    And the stderr starts with "niwa: refused: free disk is under this machine's launch floor; nothing was created"
    And a background job state exists for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I pipe a SessionStart hook for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    Then the exit code is 0
    And the instance "myws-aaaaaaaa-aaa" exists
    And the admission record holds 2 lines
    And line 1 of the admission record is a "dispatch" "refused" line for disk under a floor of 1000000 GiB from "machine"
    And line 2 of the admission record is a "hook" "warned" line for disk under a floor of 1000000 GiB from "machine"
    And the admission record holds no path

  @critical
  Scenario: a SessionStart hook with the check turned off adds no warning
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
    And a background job state exists for session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I pipe a SessionStart hook for session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    Then the exit code is 0
    And the instance "myws-bbbbbbbb-bbb" exists
    And the session mapping exists for session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    And the output does not contain "launch floor"
    And the output does not contain "verdict-only"

  # Three commands stay outside the check. Under a machine floor that no
  # disk can meet, each one runs with no admission output, exits 0 and
  # leaves no line in the machine's record.

  @critical
  Scenario: niwa init under a machine floor runs with no admission output and no record line
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    And the niwa machine config global table contains:
      """
      admission.disk_floor_gib = 1000000
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    And the output does not contain "admission"
    And the output does not contain "refused"
    And the output does not contain "floor"
    And the stderr does not contain "admission"
    And the stderr does not contain "refused"
    And the stderr does not contain "floor"
    And the admission record holds no lines

  @critical
  Scenario: niwa reset under a machine floor rebuilds the instance with no admission output and no record line
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create" from workspace root
    Then the exit code is 0
    And the instance "myws" exists
    Given the niwa machine config global table contains:
      """
      admission.disk_floor_gib = 1000000
      """
    When I run "niwa reset myws" from workspace root
    Then the exit code is 0
    And the instance "myws" exists
    And the output does not contain "admission"
    And the output does not contain "refused"
    And the output does not contain "floor"
    And the stderr does not contain "admission"
    And the stderr does not contain "refused"
    And the stderr does not contain "floor"
    And the admission record holds no lines

  @critical
  Scenario: niwa resume under a machine floor restores a kept instance with no admission output and no new record line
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
    And a fake claude for dispatch with session "c9c9c9c9-c9c9-49c9-89c9-c9c9c9c9c9c9"
    When I run "niwa dispatch --skip-admission resume-me --detach" from the workspace root
    Then the exit code is 0
    And the stderr contains "niwa: admission bypassed (--skip-admission): disk "
    And a dispatch instance was created with a well-formed instance file
    When the dispatch session "c9c9c9c9-c9c9-49c9-89c9-c9c9c9c9c9c9" has exited
    And I destroy the dispatch instance from the workspace root with "--keep-session"
    Then the exit code is 0
    And no dispatch instance remains
    Given the Claude transcript of the dispatch session "c9c9c9c9-c9c9-49c9-89c9-c9c9c9c9c9c9" is kept
    When I run "niwa resume c9c9c9c9-c9c9-49c9-89c9-c9c9c9c9c9c9" from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the output contains "Resumed session c9c9c9c9-c9c9-49c9-89c9-c9c9c9c9c9c9"
    And the output does not contain "admission"
    And the output does not contain "refused"
    And the output does not contain "floor"
    And the stderr does not contain "admission"
    And the stderr does not contain "refused"
    And the stderr does not contain "floor"
    And the fake claude's last launch resumed session "c9c9c9c9-c9c9-49c9-89c9-c9c9c9c9c9c9"
    And the admission record holds 1 line
    And line 1 of the admission record is a "dispatch" "bypassed" line for disk under a floor of 1000000 GiB from "machine"
