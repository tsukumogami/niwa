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

    # The time has come, but another command or program holds the instance's lock:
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

  # A checks item names a pull request; niwa decides it from GitHub, here a
  # fake one whose token can't read check runs, so the pass takes the Actions
  # fallback. A second worker waits on a pull request outside the workspace:
  # it's logged unknown and no request is made for it.
  @critical
  Scenario: niwa wake run wakes a stopped worker once its pull request's checks finish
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
    When I dispatch the retask worker with "niwa dispatch --detach TASK-OUTSIDE"
    Given the retask worker dispatched so far is kept as the outside worker
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And the retask worker is stopped with its job entry kept
    Given the outside worker is stopped with its job entry kept
    And the outside worker's session id is written to ".niwa/answers/outside-session" in the workspace root
    And the workspace config gains:
      """
      [[sources]]
      org = "acme"
      repos = ["app"]

      [session.answers.waits]
      command = ".niwa/answers/waits.sh"
      timeout = "5s"
      """
    And an executable ".niwa/answers/waits.sh" in the workspace root holds:
      """
      #!/bin/sh
      req=$(cat)
      sid=$(printf '%s' "$req" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
      if [ "$sid" = "$(head -n 1 .niwa/answers/outside-session)" ]; then
        id=w-0a1b2c3d4e5f ref=https://github.com/other/elsewhere/pull/9
      else
        id=w-3f9a1c2b7d4e ref=https://github.com/acme/app/pull/7
      fi
      printf '{"v":1,"session":"work-x","armed":true,"reason":"task","wait":{"id":"%s","source":"declared","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"checks","ref":"%s","checks":["build"],"met":"unknown"}],"ended_at":null,"ended_reason":null},"needs":[]}\n' "$id" "$sid" "$ref"
      """
    And a fake GitHub serves pull request acme/app#7 with its build job running
    When I run "niwa wake on" at a terminal, typing the code it shows
    Then the exit code is 0
    Given no koto is on PATH from here on

    # The build job is still running: nothing is sent, and the outside
    # worker's pull request is logged unknown without a request.
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the last wake run woke the outside worker 0 times
    And the worker has no wake record
    And the fake GitHub got at least one request under "/repos/acme/app/actions/runs"
    And the wake log holds 1 "unknown" line for wait "w-0a1b2c3d4e5f" with reason "repo-outside-workspace"
    When I run "niwa wake status" from the workspace root
    Then the output contains "checks unknown (repo-outside-workspace) for wait w-0a1b2c3d4e5f"

    # The build job finishes: one turn naming the pull request.
    Given the fake GitHub's build job has finished
    And the wake pass's forge stamp is removed
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 1 time
    And the last wake run woke the outside worker 0 times
    And the worker's transcript ends with the checks wake turn for wait "w-3f9a1c2b7d4e" on "acme/app#7"
    And niwa sessions --json shows the worker's wake state "delivered" for wait "w-3f9a1c2b7d4e"
    And the wake log holds 1 "delivered" line for wait "w-3f9a1c2b7d4e"
    And the wake log holds 1 "unknown" line for wait "w-0a1b2c3d4e5f" with reason "repo-outside-workspace"
    And the fake GitHub got 2 requests under "/repos/acme/app/pulls/7"
    And the fake GitHub got 0 requests under "/repos/other/"

  # Two stopped workers wait on the same kind of wait, two time items, one
  # passed. The worker was stopped with niwa stop, so a person stopped it on
  # purpose and its wake is held; the second worker ended as claude stop
  # leaves it and is woken. When the second item comes true too, neither gets
  # another turn: one wake per wait.
  @critical
  Scenario: niwa wake run holds a worker stopped with niwa stop and wakes another once per wait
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
    When I dispatch the retask worker with "niwa dispatch --detach TASK-SECOND"
    Given the retask worker dispatched so far is kept as the second worker
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    Given the worker's turns are dated and labelled as Claude Code writes them
    When I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0
    Given the second worker is stopped with its job entry kept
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
      case $(head -n 1 .niwa/answers/wait-time) in
        past) at=2026-01-02T00:00:00Z met=true ;;
        *) at=2999-01-01T00:00:00Z met=false ;;
      esac
      printf '{"v":1,"session":"work-x","armed":true,"reason":"task","wait":{"id":"w-3f9a1c2b7d4e","source":"declared","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"2026-01-01T00:00:00Z","met":true},{"kind":"time","at":"%s","met":%s}],"ended_at":null,"ended_reason":null},"needs":[]}\n' "$sid" "$at" "$met"
      """
    And a file ".niwa/answers/wait-time" in the workspace root holds "future"
    When I run "niwa wake on" at a terminal, typing the code it shows
    Then the exit code is 0
    Given no koto is on PATH from here on

    # The first item is met for both: the worker stopped with niwa stop is
    # held, and the second worker gets its one turn.
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the last wake run woke the second worker 1 time
    And niwa sessions --json shows the worker's wake state "held" with reason "stopped-on-purpose" for wait "w-3f9a1c2b7d4e"
    And the wake log holds 1 "held" line for wait "w-3f9a1c2b7d4e"
    And the wake log holds 1 "delivered" line for wait "w-3f9a1c2b7d4e"
    When I run "niwa wake status" from the workspace root
    Then the exit code is 0
    And the output contains "held (stopped-on-purpose) for wait w-3f9a1c2b7d4e"
    And the output contains "stopped with niwa stop; a turn a person types in the session, niwa retask or niwa resume releases it"

    # The second item comes true as well: the same wait gets nothing more,
    # and the held worker stays held.
    Given the second worker is stopped with its job entry kept
    And a file ".niwa/answers/wait-time" in the workspace root holds "past"
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the last wake run woke the second worker 0 times
    And the worker's transcript holds 0 wake turns
    And the second worker's transcript holds 1 wake turn
    And the wake log holds 1 "delivered" line for wait "w-3f9a1c2b7d4e"
    And the wake log holds 1 "held" line for wait "w-3f9a1c2b7d4e"

  # niwa stop on a worker the wake pass has a met wait for keeps it down: a
  # task notification that lands in it afterwards is nobody taking it up
  # again, so no pass wakes it. niwa retask does, once a person wants it.
  @critical
  Scenario: one niwa stop keeps a worker down until niwa retask wakes it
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
      printf '{"v":1,"session":"work-x","armed":true,"reason":"task","wait":{"id":"w-3f9a1c2b7d4e","source":"declared","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"2026-01-01T00:00:00Z","met":true}],"ended_at":null,"ended_reason":null},"needs":[]}\n' "$sid"
      """
    When I run "niwa wake on" at a terminal, typing the code it shows
    Then the exit code is 0
    Given no koto is on PATH from here on
    And the worker's turns are dated and labelled as Claude Code writes them
    When I run "niwa stop {instance}" on the worker under a pty
    Then the exit code is 0
    Given a task notification lands in the worker's transcript
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And niwa sessions --json shows the worker's wake state "held" with reason "stopped-on-purpose" for wait "w-3f9a1c2b7d4e"
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the worker's transcript holds 0 wake turns

    When I retask the worker by instance name with "TASK-TWO"
    Then the exit code is 0
    And the worker's transcript ends with "TASK-TWO"

  # A worker still live and idle when its wait comes true is never stopped:
  # it's held running. Once that hold has stood six minutes it's marked
  # running-overdue and a person is alerted once, over the alert route, with
  # the text withheld.
  @critical
  Scenario: niwa wake run holds a live idle worker as running and alerts once when it runs past three passes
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
    Given the retask worker is live and idle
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
      printf '{"v":1,"session":"work-x","armed":true,"reason":"task","wait":{"id":"w-3f9a1c2b7d4e","source":"declared","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"2026-01-01T00:00:00Z","met":true}],"ended_at":null,"ended_reason":null},"needs":[]}\n' "$sid"
      """
    And an ntfy stand-in is listening
    When I set the alert route to the ntfy stand-in with "--withhold-text"
    Then the exit code is 0
    When I run "niwa wake on" at a terminal, typing the code it shows
    Then the exit code is 0
    Given no koto is on PATH from here on

    # The wait is met, but the worker is still running: no turn, held
    # running, and no alert yet.
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And niwa sessions --json shows the worker's wake state "held" with reason "running" for wait "w-3f9a1c2b7d4e"
    When I run "niwa wake status" from the workspace root
    Then the exit code is 0
    And the output contains "held (running) for wait w-3f9a1c2b7d4e"
    And the output contains "still running; woken once its process ends"
    And the ntfy stand-in has received exactly 0 alerts

    # Seven minutes later it's still running: marked running-overdue, and
    # one alert naming the session and the wait, and nothing else.
    Given the worker's wake record's held_since is moved back 7 minutes
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And niwa sessions --json shows the worker's wake state "held" with reason "running-overdue" for wait "w-3f9a1c2b7d4e"
    And the ntfy stand-in has received exactly 1 alert
    And the ntfy stand-in's alert names the worker's short session id and wait "w-3f9a1c2b7d4e", and holds neither "2026-01-01T00:00:00Z" nor the worker's session label
    When I run "niwa wake status" from the workspace root
    Then the exit code is 0
    And the output contains "held (running-overdue) for wait w-3f9a1c2b7d4e"
    And the output contains "niwa retask"
    And the output contains "niwa stop"
    And the output contains "alert sent at"

    # Another pass sends no turn and no second alert.
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the ntfy stand-in has received exactly 1 alert
    And the wake log holds 1 "alerted" line with outcome "sent"

  # A review is found through its watch mapping and its staged record. It's
  # held while its process runs and while its pull request has a commit it
  # wasn't dispatched for, and woken once, with its record left alone.
  @critical
  Scenario: niwa wake run wakes a niwa watch review once it has stopped at the head it was dispatched for
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And the copy-rule claude stub is on PATH
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft |
      | 7      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged review of "acme/widget#7" has finished its turn
    And the workspace config gains:
      """
      [[sources]]
      org = "acme"
      repos = ["widget"]

      [session.answers.waits]
      command = ".niwa/answers/waits.sh"
      timeout = "5s"
      """
    And an executable ".niwa/answers/waits.sh" in the workspace root holds:
      """
      #!/bin/sh
      req=$(cat)
      sid=$(printf '%s' "$req" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
      printf '{"v":1,"session":"review-x","armed":true,"reason":"task","wait":{"id":"w-5d2e8f1a9c3b","source":"declared","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"2026-01-01T00:00:00Z","met":true}],"ended_at":null,"ended_reason":null},"needs":[]}\n' "$sid"
      """

    When I run "niwa wake on" at a terminal, typing the code it shows
    Then the exit code is 0

    # Its turn is over and its process still runs: held, never stopped.
    When I run niwa wake run from the workspace root
    Then the output contains "not woken for wait w-5d2e8f1a9c3b: running"
    And the last wake run woke the staged review of "acme/widget#7" 0 times

    # The process ends, but the pull request has a new commit, which is
    # niwa watch's to bring to the review.
    Given the process of the staged review of "acme/widget#7" has ended with its job entry kept
    And the fake GitHub's pull requests have a new head
    And the wake pass's forge stamp is removed
    When I run niwa wake run from the workspace root
    Then the output contains "not woken for wait w-5d2e8f1a9c3b: head-moved"
    And the last wake run woke the staged review of "acme/widget#7" 0 times
    When I run "niwa wake status" from the workspace root
    Then the exit code is 0
    And the output contains "held (head-moved) for wait w-5d2e8f1a9c3b"
    And the output contains "niwa watch continues it there"

    # At the dispatched head: one turn, and none on the next pass.
    Given the fake GitHub's pull requests have their first head again
    And the wake pass's forge stamp is removed
    When I run niwa wake run from the workspace root
    Then the last wake run woke the staged review of "acme/widget#7" 1 time
    And the transcript of the staged review of "acme/widget#7" ends with the wake turn for wait "w-5d2e8f1a9c3b" met at "2026-01-01T00:00:00Z"
    And the wake log holds 1 "delivered" line for wait "w-5d2e8f1a9c3b"
    Given the process of the staged review of "acme/widget#7" has ended with its job entry kept
    And the wake pass's forge stamp is removed
    When I run niwa wake run from the workspace root
    Then the last wake run woke the staged review of "acme/widget#7" 0 times

  @critical
  Scenario: niwa wake run clears a live worker's settled need dialog only once the host is armed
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
    And the retask worker stands on a question dialog asking need "n-7c1"
    Given the workspace config gains:
      """
      [session.answers.waits]
      command = ".niwa/answers/waits.sh"
      timeout = "5s"

      [session.answers.needs]
      command = ".niwa/answers/waits.sh"
      timeout = "5s"
      """
    # The need is settled, so the wait's need item is met and, as koto does,
    # the needs list no longer holds it.
    And an executable ".niwa/answers/waits.sh" in the workspace root holds:
      """
      #!/bin/sh
      req=$(cat)
      sid=$(printf '%s' "$req" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
      printf '{"v":1,"session":"work-x","armed":true,"reason":"task","wait":{"id":"w-4a5b6c7d8e9f","source":"declared","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"need","needs":["n-7c1"],"met":true}],"ended_at":null,"ended_reason":null},"needs":[]}\n' "$sid"
      """
    When I run "niwa wake on" at a terminal, typing the code it shows
    Then the exit code is 0
    Given no koto is on PATH from here on

    # The host isn't armed: held not-armed, never stopped, nothing sent.
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the retask worker was stopped 0 times
    And niwa sessions --json shows the worker's wake state "held" with reason "not-armed" for wait "w-4a5b6c7d8e9f"
    When I run "niwa wake status" from the workspace root
    Then the exit code is 0
    And the output contains "held (not-armed) for wait w-4a5b6c7d8e9f"
    And the output contains "niwa observe arm lets the pass clear it"

    # Armed, the pass stops the worker and wakes it with the turn saying the
    # need is settled, once.
    Given the session watcher's record holds 200 seeded finished stops
    When I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 1 time
    And the retask worker was stopped 1 time
    And the worker's transcript ends with a wake turn for wait "w-4a5b6c7d8e9f" saying need "n-7c1" is settled
    And the worker's ledger holds 1 "retask" entry
    And niwa sessions --json shows the worker's wake state "delivered" for wait "w-4a5b6c7d8e9f"
    And the worker is still one session under its dispatch handle
    When I run niwa wake run from the workspace root
    Then the last wake run woke the worker 0 times
    And the worker's transcript holds 1 wake turn
