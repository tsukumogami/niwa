Feature: on an armed host the session watcher gets a stuck auto session moving
  Where the decision table ends in acting and the host is armed, the watcher
  stops the session and wakes it in place through niwa retask's path, as the
  observer: every open call is declined, nothing is approved, and the wake
  carries one fixed message the session's ledger records as an observe
  entry. The decision line it writes once the act ends says act, with
  retask's outcome.

  These scenarios run the compiled binary against the copy-rule stub of
  Claude Code (internal/testutil/claudestub), with wrappers in front of it
  that carry the stub's state, since the watcher's environment drops it. A
  pass runs when the watcher starts, so the scenario restarts the watcher to
  get the next pass, and moves the dialog's kept first-seen time back to
  stand in for the ten minutes a dialog waits.

  @critical
  Scenario: an armed host stops and wakes a worker left on a permission prompt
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
    And the copy-rule claude stub serves the session watcher too
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And the retask worker stands on a permission prompt
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for the retask worker on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since the retask worker's dialog was first seen
    Then the session watcher's next pass decides "act" with reason "nobody-there" for the retask worker on "waiting on a permission prompt"
    And the worker's ledger holds an observe entry
    And the worker was stopped and woken in place with the observer's message
    And the worker is still one session under its dispatch handle

  @critical
  Scenario: an act the session's authority refuses isn't counted and waits before the next try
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
    And the copy-rule claude stub serves the session watcher too
    When I dispatch the retask worker with "niwa dispatch --detach --level supervised TASK-ONE"
    And the retask worker stands on a permission prompt
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for the retask worker on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since the retask worker's dialog was first seen
    Then the session watcher's next pass decides "cant-tell" with reason "no-authority" for the retask worker on "waiting on a permission prompt"
    And the retask worker was never stopped or woken
    And the session watcher counts no act in the last hour
    And the session watcher notes when the retask worker's act was refused

  # niwa reads the last 8 MiB of a transcript. When no person's turn is in
  # that part, the time of its first lines says how long nobody can have typed.
  @critical
  Scenario: an armed host acts on a long transcript nobody has typed in for more than 30 minutes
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
    And the copy-rule claude stub serves the session watcher too
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And the retask worker stands on a permission prompt in a long transcript nobody typed in for 40 minutes
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for the retask worker on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since the retask worker's dialog was first seen
    Then the session watcher's next pass decides "act" with reason "nobody-there" for the retask worker on "waiting on a permission prompt"
    And the worker's ledger holds an observe entry
    And the worker was stopped and woken in place with the observer's message

  @critical
  Scenario: an armed host stops nothing while an entry niwa can't place is a minute old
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
    And the copy-rule claude stub serves the session watcher too
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And the retask worker stands on a permission prompt in a long transcript with an undated prompt from a minute ago
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "unattributed-active" for the retask worker on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since the retask worker's dialog was first seen
    Then the session watcher's next pass decides "leave" with reason "unattributed-active" for the retask worker on "waiting on a permission prompt"
    And the retask worker was never stopped or woken
