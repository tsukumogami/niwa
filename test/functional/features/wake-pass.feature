Feature: niwa wake run gives a stopped dispatched worker its turn once its koto wait comes true
  A dispatched worker that declared a koto wait and then stopped is woken by
  `niwa wake run` once an item of that wait is met, with a fixed turn naming
  the wait, through niwa retask's path. The pass reads the wait only through
  the workspace's [session.answers.waits] command, never koto itself, so here
  a stand-in script answers in koto's place and no koto is on PATH when the
  pass runs. Each wait is woken once: the worker's wake record says which
  wait was woken, and every write to it happens under the instance's lock.

  These scenarios run the compiled binary against the copy-rule stub of
  Claude Code (internal/testutil/claudestub), as retask.feature does.

  @critical
  Scenario: niwa wake run gives a stopped worker with a met time wait one turn
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And the retask worker is stopped with its job entry kept
    Given the workspace config gains:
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
      case $(head -n 1 .niwa/answers/wait-time) in
        past) at=2026-01-01T00:00:00Z met=true ;;
        *) at=2999-01-01T00:00:00Z met=false ;;
      esac
      printf '{"v":1,"session":"work-x","armed":true,"reason":"task","wait":{"id":"w-3f9a1c2b7d4e","source":"declared","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"%s","met":%s}],"ended_at":null,"ended_reason":null},"needs":[]}\n' "$sid" "$at" "$met"
      """
    And a file ".niwa/answers/wait-time" in the workspace root holds "future"
    When I run "niwa wake on" at a terminal, typing the code it shows
    Then the exit code is 0
    Given no koto is on PATH from here on

    # The wait's time hasn't come: nothing is delivered and nothing written.
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the worker has no wake record

    # The time has come, but another niwa command holds the instance's lock:
    # the wake is refused before anything is written.
    Given a file ".niwa/answers/wait-time" in the workspace root holds "past"
    And the instance lock of the dispatch instance is held by the test
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the worker has no wake record

    # The lock is free: one turn, recorded as delivered.
    Given the test releases its locks
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 1 time
    And the worker's transcript ends with the wake turn for wait "w-3f9a1c2b7d4e" met at "2026-01-01T00:00:00Z"
    And niwa sessions --json shows the worker's wake state "delivered" for wait "w-3f9a1c2b7d4e"
    And the wake log holds 1 "delivered" line for wait "w-3f9a1c2b7d4e"

    # The same wait, still met: nothing more.
    Given the retask worker is stopped with its job entry kept
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the worker's transcript holds 1 wake turn
    And the wake log holds 1 "delivered" line for wait "w-3f9a1c2b7d4e"

  @critical
  Scenario: niwa wake run holds a due wake while the switch is off and sends it once the switch is on
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And the retask worker is stopped with its job entry kept
    Given the workspace config gains:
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
      printf '{"v":1,"session":"work-x","armed":true,"reason":"task","wait":{"id":"w-3f9a1c2b7d4e","source":"declared","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"2026-01-01T00:00:00Z","met":true}],"ended_at":null,"ended_reason":null},"needs":[]}\n' "$sid"
      """
    Given no koto is on PATH from here on

    # The switch was never turned on: the met wait is held, not sent.
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And niwa sessions --json shows the worker's wake state "held" with reason "switch-off" for wait "w-3f9a1c2b7d4e"
    And the wake log holds 1 "held" line for wait "w-3f9a1c2b7d4e"
    When I run "niwa wake status" from the workspace root
    Then the exit code is 0
    And the output contains "switch: off; nobody has turned the wake pass on for this host"
    And the output contains "held (switch-off) for wait w-3f9a1c2b7d4e"

    # A second pass with the switch still off holds again and logs nothing new.
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the wake log holds 1 "held" line for wait "w-3f9a1c2b7d4e"

    # The person turns the switch on: the next pass sends the held wake once.
    When I run "niwa wake on" at a terminal, typing the code it shows
    Then the exit code is 0
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 1 time
    And the worker's transcript holds 1 wake turn
    And niwa sessions --json shows the worker's wake state "delivered" for wait "w-3f9a1c2b7d4e"
    And the wake log holds 1 "delivered" line for wait "w-3f9a1c2b7d4e"
    When I run "niwa wake status" from the workspace root
    Then the output contains "switch: on, turned on by"
