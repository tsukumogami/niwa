Feature: a person arms the session watcher's acting, and the watcher disarms it when the record regresses
  niwa observe arm turns acting on for the host only when niwa places its
  caller as a person at a terminal, the record passes all four accuracy
  conditions, the person states that shirabe's question guard reads niwa's
  wake record, and the person types the code arm shows. The marker records
  that a person armed the host. Once a day the watcher scores the record
  again, and when a condition no longer holds it removes the armed marker
  and records a disarmed line naming the condition. disarm is open to every
  caller.

  Every arm runs at a terminal (a pty), since niwa places a caller with no
  controlling terminal as unknown, never as a person. disarm needs none.

  The record is seeded with 200 finished stops, enough to pass. Planting a
  case on a session that never stopped regresses it: the planted condition
  fails until the case is judged.

  Background:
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

  @critical
  Scenario: a person at a terminal arms and disarms, and arm refuses a failing record and a missing guard flag without writing a marker
    When I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is not 0
    And the error output contains "at least 200 stops"
    And the session watcher's armed marker is absent
    Given the session watcher's record holds 200 seeded finished stops
    When I run "niwa observe arm" at a terminal, typing the code it shows
    Then the exit code is not 0
    And the error output contains "--guard-reads-wake-record"
    And the session watcher's armed marker is absent
    When I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    And the output contains "arm the session watcher"
    And the session watcher's armed marker is in place, readable by its owner only
    And the session watcher's armed marker records a person as who armed it
    # disarm runs without a terminal: it is open to every caller.
    When I run "niwa observe disarm" from the workspace root
    Then the exit code is 0
    And the session watcher's armed marker is absent
    When I run "niwa observe disarm" at a terminal, typing any code it shows
    Then the exit code is 0

  # A dispatched session carries a caller key; the agent process stands for
  # an agent whose caller removed every identity variable, as the suite's
  # environment has none, so only the process above niwa marks the agent.
  @critical
  Scenario: arm is refused from a dispatched session and from an agent's process tree, and disarm is open to both
    Given the session watcher's record holds 200 seeded finished stops
    When I run "niwa observe arm --guard-reads-wake-record" at a terminal as a dispatched session, typing any code it shows
    Then the exit code is not 0
    And the error output contains "agent session"
    And the error output contains "ask a person"
    And the error output does not contain "to arm the session watcher"
    And the session watcher's armed marker is absent
    When I run "niwa observe arm --guard-reads-wake-record" at a terminal under an agent process with its variables removed, typing any code it shows
    Then the exit code is not 0
    And the error output contains "agent session"
    And the error output contains " is claude)"
    And the error output does not contain "to arm the session watcher"
    And the session watcher's armed marker is absent
    When I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    And the session watcher's armed marker records a person as who armed it
    When I run "niwa observe disarm" at a terminal as a dispatched session, typing any code it shows
    Then the exit code is 0
    And the session watcher's armed marker is absent
    When I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When I run "niwa observe disarm" at a terminal under an agent process with its variables removed, typing any code it shows
    Then the exit code is 0
    And the session watcher's armed marker is absent

  # Moving the check record back a day stands in for the observer's clock
  # running on for a day while it was down.
  @critical
  Scenario: the daily re-check disarms a host whose record regressed
    Given a fake claude for dispatch with session "a7a7a7a7-0000-4000-8000-000000000001"
    When I run "niwa dispatch arm-me --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "a7a7a7a7-0000-4000-8000-000000000001" as waiting on "sandbox request"
    And session "a7a7a7a7-0000-4000-8000-000000000001" left a transcript whose last turn ended on a tool call
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When I run "niwa observe plant ffffffff-0000-4000-8000-00000000ffff --class finished" from the workspace root
    Then the exit code is 0
    When the session watcher is restarted with its last arming check a day ago
    Then the session watcher's next pass records a disarmed line naming "every planted case classed as planted"
    And the session watcher's armed marker is absent
