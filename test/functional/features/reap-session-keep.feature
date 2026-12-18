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
    When I run "niwa wait clear --session 01a70000-0000-7000-8000-0000000000c3" at a terminal
    Then the exit code is 0
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output gives the unit of session "01a70000-0000-7000-8000-0000000000c3" the verdict "reap"
    Given the unit and records of session "01a70000-0000-7000-8000-0000000000c3" are recorded
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the unit of session "01a70000-0000-7000-8000-0000000000c3" no longer exists

  # The workspace's waits command answers in koto's place, as in
  # wake-pass.feature: a wait with a time item first, then no wait.
  @critical
  Scenario: an idle Codex unit whose session waits on koto is kept until the wait ends, and its wake record goes with it
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake codex for dispatch with session "01a70000-0000-7000-8000-0000000000d4"
    When I run "niwa dispatch kept-for-koto --detach --harness codex" from the workspace root
    Then the exit code is 0
    Given every codex session was last worked in "48h" ago
    And the launch record of session "01a70000-0000-7000-8000-0000000000d4" has no dispatch mode
    And the workspace config gains:
      """
      [session.answers.waits]
      command = ".niwa/answers/waits.sh"
      timeout = "5s"
      """
    And an executable ".niwa/answers/waits.sh" in the workspace root holds:
      """
      #!/bin/sh
      req=$(cat)
      sid=$(printf '%s' "$req" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
      case $(head -n 1 .niwa/answers/wait-state) in
        none) printf '{"v":1,"wait":null,"needs":[]}\n' ;;
        *) printf '{"v":1,"wait":{"id":"w-0123456789ab","source":"declared","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"2999-01-01T00:00:00Z","met":false}],"ended_at":null,"ended_reason":null},"needs":[]}\n' "$sid" ;;
      esac
      """
    And a file ".niwa/answers/wait-state" in the workspace root holds "waiting"
    And session "01a70000-0000-7000-8000-0000000000d4" has a held wake record for wait "w-0123456789ab"
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output keeps the unit of session "01a70000-0000-7000-8000-0000000000d4" for its koto wait "w-0123456789ab", looking again "2999-01-01T00:00:00Z"
    And session "01a70000-0000-7000-8000-0000000000d4" has a wake record
    Given the unit and records of session "01a70000-0000-7000-8000-0000000000d4" are recorded
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the unit of session "01a70000-0000-7000-8000-0000000000d4" still exists
    And the unit and records of session "01a70000-0000-7000-8000-0000000000d4" are unchanged
    And session "01a70000-0000-7000-8000-0000000000d4" has a wake record
    And the error output has a kept-unit line for the unit of session "01a70000-0000-7000-8000-0000000000d4" naming its koto wait "w-0123456789ab" and look-again "2999-01-01T00:00:00Z"
    # The wait ended: nothing keeps the unit, and its session's wake record
    # is removed with it.
    Given a file ".niwa/answers/wait-state" in the workspace root holds "none"
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output gives the unit of session "01a70000-0000-7000-8000-0000000000d4" the verdict "reap"
    Given the unit and records of session "01a70000-0000-7000-8000-0000000000d4" are recorded
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the unit of session "01a70000-0000-7000-8000-0000000000d4" no longer exists
    And session "01a70000-0000-7000-8000-0000000000d4" has no wake record

  # A stopped Claude unit stays listed in Claude Code, so it is removed only
  # once it carries a valid retire mark. These scenarios mark four of them
  # with niwa retire and check that the hold check still decides.
  #
  # niwa retire takes a unit nothing keeps through the removal at once, so
  # the workspace's before-removal command refuses the retire step: retire
  # leaves the mark in place, the preview judges the marked unit, and the
  # pass, asked with step reap, removes it. Each unit's facts are set before
  # its mark, since a session active after the mark voids it.
  @critical
  Scenario: four stopped Claude units marked over with no session facts are all removed
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [session.before_remove]
      command = 'test "$NIWA_REMOVE_STEP" != retire'
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "c5000001-0000-4000-8000-000000000001"
    When I run "niwa dispatch control-one --detach" from the workspace root
    Then the exit code is 0
    Given a fake claude for dispatch with session "c5000002-0000-4000-8000-000000000002"
    When I run "niwa dispatch control-two --detach" from the workspace root
    Then the exit code is 0
    Given a fake claude for dispatch with session "c5000003-0000-4000-8000-000000000003"
    When I run "niwa dispatch control-three --detach" from the workspace root
    Then the exit code is 0
    Given a fake claude for dispatch with session "c5000004-0000-4000-8000-000000000004"
    When I run "niwa dispatch control-four --detach" from the workspace root
    Then the exit code is 0
    Given the launch record of session "c5000001-0000-4000-8000-000000000001" has no dispatch mode
    And the launch record of session "c5000002-0000-4000-8000-000000000002" has no dispatch mode
    And the launch record of session "c5000003-0000-4000-8000-000000000003" has no dispatch mode
    And the launch record of session "c5000004-0000-4000-8000-000000000004" has no dispatch mode
    And the dispatch session "c5000001-0000-4000-8000-000000000001" has exited
    And the dispatch session "c5000002-0000-4000-8000-000000000002" has exited
    And the dispatch session "c5000003-0000-4000-8000-000000000003" has exited
    And the dispatch session "c5000004-0000-4000-8000-000000000004" has exited
    When I run "niwa retire c5000001-0000-4000-8000-000000000001" under a pty
    Then the exit code is 0
    When I run "niwa retire c5000002-0000-4000-8000-000000000002" under a pty
    Then the exit code is 0
    When I run "niwa retire c5000003-0000-4000-8000-000000000003" under a pty
    Then the exit code is 0
    When I run "niwa retire c5000004-0000-4000-8000-000000000004" under a pty
    Then the exit code is 0
    When I run "niwa reap --verdict-only --json" from the workspace root
    Then the exit code is 0
    And the verdicts document gives the unit of session "c5000001-0000-4000-8000-000000000001" the verdict "reap" with no hold check
    And the verdicts document gives the unit of session "c5000002-0000-4000-8000-000000000002" the verdict "reap" with no hold check
    And the verdicts document gives the unit of session "c5000003-0000-4000-8000-000000000003" the verdict "reap" with no hold check
    And the verdicts document gives the unit of session "c5000004-0000-4000-8000-000000000004" the verdict "reap" with no hold check
    Given the unit and records of session "c5000001-0000-4000-8000-000000000001" are recorded
    And the unit and records of session "c5000002-0000-4000-8000-000000000002" are recorded
    And the unit and records of session "c5000003-0000-4000-8000-000000000003" are recorded
    And the unit and records of session "c5000004-0000-4000-8000-000000000004" are recorded
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the unit of session "c5000001-0000-4000-8000-000000000001" no longer exists
    And the unit of session "c5000002-0000-4000-8000-000000000002" no longer exists
    And the unit of session "c5000003-0000-4000-8000-000000000003" no longer exists
    And the unit of session "c5000004-0000-4000-8000-000000000004" no longer exists

  @critical
  Scenario: of four stopped Claude units marked over, the three whose sessions are in use are kept
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [session.before_remove]
      command = 'test "$NIWA_REMOVE_STEP" != retire'
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "d5000001-0000-4000-8000-000000000001"
    When I run "niwa dispatch made-interactive --detach" from the workspace root
    Then the exit code is 0
    Given a fake claude for dispatch with session "d5000002-0000-4000-8000-000000000002"
    When I run "niwa dispatch waiting --detach" from the workspace root
    Then the exit code is 0
    Given a fake claude for dispatch with session "d5000003-0000-4000-8000-000000000003"
    When I run "niwa dispatch typed-in --detach" from the workspace root
    Then the exit code is 0
    Given a fake claude for dispatch with session "d5000004-0000-4000-8000-000000000004"
    When I run "niwa dispatch no-facts --detach" from the workspace root
    Then the exit code is 0
    # The first unit was dispatched in auto mode, which a person later
    # switches to interactive. The other three launch records record no mode:
    # such a session reads as interactive, set by not-recorded, and isn't
    # kept for it.
    Given the launch record of session "d5000001-0000-4000-8000-000000000001" has dispatch mode "auto"
    And the launch record of session "d5000002-0000-4000-8000-000000000002" has no dispatch mode
    And the launch record of session "d5000003-0000-4000-8000-000000000003" has no dispatch mode
    And the launch record of session "d5000004-0000-4000-8000-000000000004" has no dispatch mode
    And the dispatch session "d5000001-0000-4000-8000-000000000001" has exited
    And the dispatch session "d5000002-0000-4000-8000-000000000002" has exited
    And the dispatch session "d5000003-0000-4000-8000-000000000003" has exited
    And the dispatch session "d5000004-0000-4000-8000-000000000004" has exited
    # The facts, then the marks.
    When I run "niwa mode set interactive --session d5000001-0000-4000-8000-000000000001" at a terminal
    Then the exit code is 0
    And the output contains "is now interactive (set by a person"
    Given session "d5000002-0000-4000-8000-000000000002" holds a wait record with reason "needs the release token" set "1h" ago
    And session "d5000003-0000-4000-8000-000000000003" has a person's turn "1h" ago in its transcript
    When I run "niwa retire d5000001-0000-4000-8000-000000000001" under a pty
    Then the exit code is 0
    When I run "niwa retire d5000002-0000-4000-8000-000000000002" under a pty
    Then the exit code is 0
    When I run "niwa retire d5000003-0000-4000-8000-000000000003" under a pty
    Then the exit code is 0
    When I run "niwa retire d5000004-0000-4000-8000-000000000004" under a pty
    Then the exit code is 0
    And the unit of session "d5000004-0000-4000-8000-000000000004" still exists
    When I run "niwa reap --verdict-only --json" from the workspace root
    Then the exit code is 0
    And the verdicts document keeps the unit of session "d5000001-0000-4000-8000-000000000001" with one hold check, for its mode, not due
    And the verdicts document keeps the unit of session "d5000002-0000-4000-8000-000000000002" with one hold check, for its wait record, not due
    And the verdicts document keeps the unit of session "d5000003-0000-4000-8000-000000000003" with one hold check, for its person's turn, not due
    And the verdicts document gives the unit of session "d5000004-0000-4000-8000-000000000004" the verdict "reap" with no hold check
    When I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output keeps the unit of session "d5000001-0000-4000-8000-000000000001" with one hold check, for its mode, not due
    And the output keeps the unit of session "d5000002-0000-4000-8000-000000000002" with one hold check, for its wait record, not due
    And the output keeps the unit of session "d5000003-0000-4000-8000-000000000003" with one hold check, for its person's turn, not due
    And the output gives the unit of session "d5000004-0000-4000-8000-000000000004" the verdict "reap"
    Given the unit and records of session "d5000004-0000-4000-8000-000000000004" are recorded
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the unit of session "d5000001-0000-4000-8000-000000000001" still exists
    And the unit of session "d5000002-0000-4000-8000-000000000002" still exists
    And the unit of session "d5000003-0000-4000-8000-000000000003" still exists
    And the error output has one kept-unit line for the unit of session "d5000001-0000-4000-8000-000000000001", for its mode
    And the error output has one kept-unit line for the unit of session "d5000002-0000-4000-8000-000000000002", for its wait record
    And the error output has one kept-unit line for the unit of session "d5000003-0000-4000-8000-000000000003", for its person's turn
    And the unit of session "d5000004-0000-4000-8000-000000000004" no longer exists
    When I run "niwa list --json" from the workspace root
    Then the exit code is 0
    And the listing keeps the unit of session "d5000001-0000-4000-8000-000000000001" with one hold check, for its mode, not due
    And the listing keeps the unit of session "d5000002-0000-4000-8000-000000000002" with one hold check, for its wait record, not due
    And the listing keeps the unit of session "d5000003-0000-4000-8000-000000000003" with one hold check, for its person's turn, not due
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the listing text keeps the unit of session "d5000001-0000-4000-8000-000000000001" for its mode
    And the listing text keeps the unit of session "d5000002-0000-4000-8000-000000000002" for its wait record
    And the listing text keeps the unit of session "d5000003-0000-4000-8000-000000000003" for its person's turn
    # Fifteen days on, the mode and the wait record still keep, shown due.
    # Seventy-three hours after the person's turn, it no longer keeps.
    Given the mode of session "d5000001-0000-4000-8000-000000000001" was set "360h" ago
    And session "d5000002-0000-4000-8000-000000000002" holds a wait record with reason "needs the release token" set "360h" ago
    And session "d5000003-0000-4000-8000-000000000003" has a person's turn "73h" ago in its transcript
    When I run "niwa reap --verdict-only --json" from the workspace root
    Then the exit code is 0
    And the verdicts document keeps the unit of session "d5000001-0000-4000-8000-000000000001" with one hold check, for its mode, due
    And the verdicts document keeps the unit of session "d5000002-0000-4000-8000-000000000002" with one hold check, for its wait record, due
    And the verdicts document gives the unit of session "d5000003-0000-4000-8000-000000000003" the verdict "reap" with no hold check
    Given the unit and records of session "d5000003-0000-4000-8000-000000000003" are recorded
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the unit of session "d5000001-0000-4000-8000-000000000001" still exists
    And the unit of session "d5000002-0000-4000-8000-000000000002" still exists
    And the unit of session "d5000003-0000-4000-8000-000000000003" no longer exists
