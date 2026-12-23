Feature: the session watcher records every stop class, and can't tell for what its sources don't settle
  Beside the runner's listing, the watcher reads the job's state file, the
  transcript's last turn, removal's liveness verdict and the runner's daemon
  log, and records each dispatched session's class with the koto-derived
  state and the would-have action the class table gives it. It acts on
  none of them.

  A pass runs when the watcher starts and then every two minutes, so these
  scenarios restart the watcher to get the next pass. A wrapper in front of
  the dispatch fake claude lists the rows the fake doesn't write.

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

  # A sandbox request is read from the listing alone. A permission prompt is
  # checked against the transcript's growth since the observer's last pass,
  # which a restarted observer doesn't have. On that first pass Claude Code's
  # per-process status record decides it, the two scenarios after this one.
  @critical
  Scenario: a session waiting on a permission prompt would have its dialog unstuck
    Given a fake claude for dispatch with session "f2f2f2f2-0000-4000-8000-000000000001"
    When I run "niwa dispatch ask-first --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "f2f2f2f2-0000-4000-8000-000000000001" as waiting on "sandbox request"
    And the session watcher is restarted
    Then the session watcher's next pass records session "f2f2f2f2-0000-4000-8000-000000000001" as "waiting on a permission prompt" with reason "waiting-permission"
    And the session watcher's last reading of session "f2f2f2f2-0000-4000-8000-000000000001" is state "stopped at a prompt for a person" and would have done "unstick-dialog"
    And the session watcher has a marker for session "f2f2f2f2-0000-4000-8000-000000000001"

  # The restarted observer has no earlier transcript size and the job state
  # holds no need or block, so only the status record, which reads waiting on
  # a permission prompt for as long as one stands, says a person is needed.
  @critical
  Scenario: an open Bash permission prompt is waiting on a person on the observer's first pass
    Given a fake claude for dispatch with session "f2f2f2f2-0000-4000-8000-000000000011"
    When I run "niwa dispatch ask-later --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "f2f2f2f2-0000-4000-8000-000000000011" as waiting on "permission prompt"
    And Claude Code's status record for session "f2f2f2f2-0000-4000-8000-000000000011" reads waiting on "permission prompt"
    And session "f2f2f2f2-0000-4000-8000-000000000011" left a transcript whose last turn ended on a tool call
    And the session watcher is restarted
    Then the session watcher's next pass records session "f2f2f2f2-0000-4000-8000-000000000011" as "waiting on a permission prompt" with reason "status-record-permission", waiting on a person
    And the session watcher's last reading of session "f2f2f2f2-0000-4000-8000-000000000011" is state "stopped at a prompt for a person" and would have done "unstick-dialog"
    And the session watcher has a marker for session "f2f2f2f2-0000-4000-8000-000000000011"

  # With no status record to read, the first pass still can't tell.
  @critical
  Scenario: a permission prompt with no status record on the observer's first pass can't be told
    Given a fake claude for dispatch with session "f2f2f2f2-0000-4000-8000-000000000012"
    When I run "niwa dispatch ask-later --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "f2f2f2f2-0000-4000-8000-000000000012" as waiting on "permission prompt"
    And session "f2f2f2f2-0000-4000-8000-000000000012" left a transcript whose last turn ended on a tool call
    And the session watcher is restarted
    Then the session watcher's next pass records session "f2f2f2f2-0000-4000-8000-000000000012" as "can't tell" with reason "no-earlier-transcript-size"
    And the session watcher has a marker for session "f2f2f2f2-0000-4000-8000-000000000012"

  @critical
  Scenario: a stopped session the daemon settled killed is stopped on purpose
    Given a fake claude for dispatch with session "f2f2f2f2-0000-4000-8000-000000000002"
    When I run "niwa dispatch stop-me --detach" from the workspace root
    Then the exit code is 0
    When the dispatch session "f2f2f2f2-0000-4000-8000-000000000002" has exited
    And session "f2f2f2f2-0000-4000-8000-000000000002" left a transcript whose last turn ended on a tool call
    And the runner lists session "f2f2f2f2-0000-4000-8000-000000000002" as stopped with no process
    And the daemon log settles session "f2f2f2f2-0000-4000-8000-000000000002" as "killed"
    And the session watcher is restarted
    Then the session watcher's next pass records session "f2f2f2f2-0000-4000-8000-000000000002" as "stopped on purpose" with reason "stopped-killed"
    And the session watcher's last reading of session "f2f2f2f2-0000-4000-8000-000000000002" is state "stopped" and would have done "leave-alone"

  @critical
  Scenario: a session whose last turn is the usage-limit line is stopped by a usage limit
    Given a fake claude for dispatch with session "f2f2f2f2-0000-4000-8000-000000000003"
    When I run "niwa dispatch hit-the-limit --detach" from the workspace root
    Then the exit code is 0
    When the dispatch session "f2f2f2f2-0000-4000-8000-000000000003" has exited
    And session "f2f2f2f2-0000-4000-8000-000000000003" left a transcript whose last turn is the runner's "rate_limit" error line
    And the daemon log settles session "f2f2f2f2-0000-4000-8000-000000000003" as "killed"
    And the session watcher is restarted
    Then the session watcher's next pass records session "f2f2f2f2-0000-4000-8000-000000000003" as "stopped by a usage limit" with reason "rate-limit-line"
    And the session watcher's last reading of session "f2f2f2f2-0000-4000-8000-000000000003" is state "stopped" and would have done "bring-back"

  @critical
  Scenario: a session deleted from the Agent View is gone and loses its marker
    Given a fake claude for dispatch with session "f2f2f2f2-0000-4000-8000-000000000004"
    When I run "niwa dispatch delete-me --detach" from the workspace root
    Then the exit code is 0
    And the session watcher has a marker for session "f2f2f2f2-0000-4000-8000-000000000004"
    And the session watcher's log for session "f2f2f2f2-0000-4000-8000-000000000004" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "f2f2f2f2-0000-4000-8000-000000000004" is deleted from the Agent View
    And the session watcher is restarted
    Then the session watcher's next pass records session "f2f2f2f2-0000-4000-8000-000000000004" as "gone" with reason "removal-gone"
    And the session watcher's last reading of session "f2f2f2f2-0000-4000-8000-000000000004" is state "stopped" and would have done "forget"
    And the session watcher has no marker for session "f2f2f2f2-0000-4000-8000-000000000004"

  @critical
  Scenario: an unreadable daemon log makes a stopped session can't tell
    Given a fake claude for dispatch with session "f2f2f2f2-0000-4000-8000-000000000005"
    When I run "niwa dispatch no-log --detach" from the workspace root
    Then the exit code is 0
    When the dispatch session "f2f2f2f2-0000-4000-8000-000000000005" has exited
    And session "f2f2f2f2-0000-4000-8000-000000000005" left a transcript whose last turn ended cleanly
    And the daemon log can't be read
    And the session watcher is restarted
    Then the session watcher's next pass records session "f2f2f2f2-0000-4000-8000-000000000005" as "can't tell" with reason "daemon-log-unreadable"
    And the session watcher's last reading of session "f2f2f2f2-0000-4000-8000-000000000005" is state "unknown" and would have done "leave-alone"
    And the session watcher has a marker for session "f2f2f2f2-0000-4000-8000-000000000005"

  @critical
  Scenario: known cases planted on a test host are each scored with the class they should get
    Given a fake claude for dispatch with session "a1a1a1a1-0000-4000-8000-000000000001"
    When I run "niwa dispatch plant-prompt --detach" from the workspace root
    Then the exit code is 0
    Given the next dispatch's session is "a2a2a2a2-0000-4000-8000-000000000002"
    When I run "niwa dispatch plant-question --detach" from the workspace root
    Then the exit code is 0
    Given the next dispatch's session is "a3a3a3a3-0000-4000-8000-000000000003"
    When I run "niwa dispatch plant-limit --detach" from the workspace root
    Then the exit code is 0
    Given the next dispatch's session is "a4a4a4a4-0000-4000-8000-000000000004"
    When I run "niwa dispatch plant-stop --detach" from the workspace root
    Then the exit code is 0
    Given the next dispatch's session is "a5a5a5a5-0000-4000-8000-000000000005"
    When I run "niwa dispatch plant-finish --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "a1a1a1a1-0000-4000-8000-000000000001" as waiting on "sandbox request"
    And the runner lists session "a2a2a2a2-0000-4000-8000-000000000002" as waiting on "input needed"
    And the dispatch session "a3a3a3a3-0000-4000-8000-000000000003" has exited
    And session "a3a3a3a3-0000-4000-8000-000000000003" left a transcript whose last turn is the runner's "rate_limit" error line
    And the daemon log settles session "a3a3a3a3-0000-4000-8000-000000000003" as "killed"
    And the dispatch session "a4a4a4a4-0000-4000-8000-000000000004" has exited
    And session "a4a4a4a4-0000-4000-8000-000000000004" left a transcript whose last turn ended on a tool call
    And the runner lists session "a4a4a4a4-0000-4000-8000-000000000004" as stopped with no process
    And the daemon log settles session "a4a4a4a4-0000-4000-8000-000000000004" as "killed"
    And the dispatch session "a5a5a5a5-0000-4000-8000-000000000005" has exited
    And session "a5a5a5a5-0000-4000-8000-000000000005" left a transcript whose last turn ended cleanly
    And session "a1a1a1a1-0000-4000-8000-000000000001" is planted as "waiting on a permission prompt"
    And session "a2a2a2a2-0000-4000-8000-000000000002" is planted as "waiting on a question dialog"
    And session "a3a3a3a3-0000-4000-8000-000000000003" is planted as "stopped by a usage limit"
    And session "a4a4a4a4-0000-4000-8000-000000000004" is planted as "stopped on purpose"
    And session "a5a5a5a5-0000-4000-8000-000000000005" is planted as "finished"
    And the session watcher is restarted
    Then the session watcher's next pass records session "a1a1a1a1-0000-4000-8000-000000000001" as "waiting on a permission prompt" with reason "waiting-permission"
    And the session watcher's next pass records session "a2a2a2a2-0000-4000-8000-000000000002" as "waiting on a question dialog" with reason "waiting-question"
    And the session watcher's next pass records session "a3a3a3a3-0000-4000-8000-000000000003" as "stopped by a usage limit" with reason "rate-limit-line"
    And the session watcher's next pass records session "a4a4a4a4-0000-4000-8000-000000000004" as "stopped on purpose" with reason "stopped-killed"
    And the session watcher's next pass records session "a5a5a5a5-0000-4000-8000-000000000005" as "finished" with reason "done-quiet-tree"
    And the accuracy summary scores session "a1a1a1a1-0000-4000-8000-000000000001" as planted "waiting on a permission prompt", right
    And the accuracy summary scores session "a2a2a2a2-0000-4000-8000-000000000002" as planted "waiting on a question dialog", right
    And the accuracy summary scores session "a3a3a3a3-0000-4000-8000-000000000003" as planted "stopped by a usage limit", right
    And the accuracy summary scores session "a4a4a4a4-0000-4000-8000-000000000004" as planted "stopped on purpose", right
    And the accuracy summary scores session "a5a5a5a5-0000-4000-8000-000000000005" as planted "finished", right
    And the accuracy summary's planted condition passes
    When session "a6a6a6a6-0000-4000-8000-000000000006" is planted as "finished"
    Then the accuracy summary scores session "a6a6a6a6-0000-4000-8000-000000000006" as planted "finished", not judged
    And the accuracy summary's planted condition fails
    When the planted case of session "a6a6a6a6-0000-4000-8000-000000000006" is retired because "planted by mistake"
    Then the accuracy summary lists session "a6a6a6a6-0000-4000-8000-000000000006" as retired because "planted by mistake"
    And the accuracy summary's planted condition passes
