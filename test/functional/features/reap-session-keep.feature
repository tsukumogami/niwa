Feature: niwa reap keeps a unit whose session is in use
  A dispatched session can still matter after its worker goes quiet: one made
  interactive at dispatch is waiting on a person. The removal rule's hold
  check reads the facts niwa records about each session mapped to a unit and
  keeps the unit for them, naming the session, the reason and the date niwa
  looks at the keep again. The preview and the pass judge the unit the same
  way.

  The Codex idle rule lets a unit go once its rollout has gone 24 hours
  without being worked in, so a backdated rollout is a unit the pass would
  otherwise remove.

  @critical
  Scenario: an idle Codex unit made interactive at dispatch is kept with a look-again date
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake codex for dispatch with session "01a70000-0000-7000-8000-0000000000a1"
    When I run "niwa dispatch kept-for-mode --detach --harness codex" from the workspace root
    Then the exit code is 0
    Given a fake codex for dispatch with session "01a70000-0000-7000-8000-0000000000b2"
    When I run "niwa dispatch no-facts --detach --harness codex" from the workspace root
    Then the exit code is 0
    Given every codex session was last worked in "48h" ago
    And the launch record of session "01a70000-0000-7000-8000-0000000000a1" has dispatch mode "interactive" and was written "24h" ago
    And the launch record of session "01a70000-0000-7000-8000-0000000000b2" has no dispatch mode
    And the workspace's units and records are recorded
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output keeps the unit of session "01a70000-0000-7000-8000-0000000000a1" for its interactive mode set by dispatch, looking again 14 days after its launch record was written
    And the output gives the unit of session "01a70000-0000-7000-8000-0000000000b2" the verdict "reap"
    And the workspace's units and records are unchanged
    # The first preview makes the empty instance lock files and the rule's
    # scratch directory under ~/.niwa, as every reap does; past that, a
    # preview leaves the niwa home directory as it found it.
    Given the niwa home directory is recorded
    When I run "niwa reap --verdict-only --json" from the workspace root
    Then the exit code is 0
    And the verdicts document keeps the unit of session "01a70000-0000-7000-8000-0000000000a1" with a hold check for its interactive mode set by dispatch, review 14 days after its launch record was written and not due
    And the verdicts document gives the unit of session "01a70000-0000-7000-8000-0000000000b2" the verdict "reap" with no hold check
    And the workspace's units and records are unchanged
    And the niwa home directory is unchanged
    Given the unit and records of session "01a70000-0000-7000-8000-0000000000a1" are recorded
    And the unit and records of session "01a70000-0000-7000-8000-0000000000b2" are recorded
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the unit of session "01a70000-0000-7000-8000-0000000000a1" still exists
    And the unit and records of session "01a70000-0000-7000-8000-0000000000a1" are unchanged
    And the error output has a kept-unit line for the unit of session "01a70000-0000-7000-8000-0000000000a1" naming its interactive mode and look-again date
    And the unit of session "01a70000-0000-7000-8000-0000000000b2" no longer exists
    Given the launch record of session "01a70000-0000-7000-8000-0000000000a1" has dispatch mode "auto"
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output gives the unit of session "01a70000-0000-7000-8000-0000000000a1" the verdict "reap"

  @critical
  Scenario: an idle Codex unit whose session waits on a person is kept until the wait is cleared
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake codex for dispatch with session "01a70000-0000-7000-8000-0000000000c3"
    When I run "niwa dispatch kept-for-wait --detach --harness codex" from the workspace root
    Then the exit code is 0
    Given every codex session was last worked in "48h" ago
    And the launch record of session "01a70000-0000-7000-8000-0000000000c3" has no dispatch mode
    And session "01a70000-0000-7000-8000-0000000000c3" holds a wait record with reason "needs the release token" set "24h" ago
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output keeps the unit of session "01a70000-0000-7000-8000-0000000000c3" for its wait record, looking again 14 days after it was set
    When I run "niwa reap --verdict-only --json" from the workspace root
    Then the exit code is 0
    And the verdicts document keeps the unit of session "01a70000-0000-7000-8000-0000000000c3" with a hold check for its wait record, review 14 days after it was set and not due
    Given the unit and records of session "01a70000-0000-7000-8000-0000000000c3" are recorded
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the unit and records of session "01a70000-0000-7000-8000-0000000000c3" are unchanged
    And the error output has a kept-unit line for the unit of session "01a70000-0000-7000-8000-0000000000c3" naming its wait record and look-again date
    # Fifteen days on, the keep is past its look-again date: it still keeps,
    # shown due, and the preview still exits 0.
    Given session "01a70000-0000-7000-8000-0000000000c3" holds a wait record with reason "needs the release token" set "360h" ago
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output keeps the unit of session "01a70000-0000-7000-8000-0000000000c3" for its wait record, looking again 14 days after it was set, due
    When I run "niwa reap --verdict-only --json" from the workspace root
    Then the exit code is 0
    And the verdicts document keeps the unit of session "01a70000-0000-7000-8000-0000000000c3" with a hold check for its wait record, review 14 days after it was set and due
    When I run "niwa wait clear --session 01a70000-0000-7000-8000-0000000000c3" from the workspace root
    Then the exit code is 0
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output gives the unit of session "01a70000-0000-7000-8000-0000000000c3" the verdict "reap"
    Given the unit and records of session "01a70000-0000-7000-8000-0000000000c3" are recorded
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the unit of session "01a70000-0000-7000-8000-0000000000c3" no longer exists
