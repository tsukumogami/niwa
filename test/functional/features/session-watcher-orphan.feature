Feature: the watcher records what it would tell an idle worker whose coordinator is gone
  A coordinator dispatches a worker from inside its own instance, so the
  worker's lineage links to it as observed. The worker ends its turn and
  waits. Once the coordinator's session is deleted and its job entry has
  been absent for 10 minutes, the watcher asks the workspace's
  question_owner command, walks niwa's lineage above the coordinator, and
  writes a decision line only when its result changes. It never sends the
  worker anything.

  The coordinator is dispatched from the workspace root by a session with no
  job entry, so the walk above it finds nothing left. The fake claude stands
  in for every session, no workflow engine is on PATH, and a stub script
  stands in for the koto-backed question_owner command. None of these hosts
  is armed.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And no workflow engine is on PATH
    And a config repo "ws" exists with authority fixture "none"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch that mints a new session per launch
    And the dispatching session is "50505050-0000-4000-8000-505050505050"
    When I dispatch with "" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch as "coordinator"
    And the dispatching session is the session of "coordinator"
    When I dispatch with "" from inside the instance of "coordinator"
    Then the exit code is 0
    Given I keep the dispatch as "worker"
    And an executable ".niwa/answers/owner.sh" in the workspace root holds:
      """
      #!/bin/sh
      req=$(cat)
      parent=$(printf '%s' "$req" | sed -n 's/.*"parent_session_id":"\([^"]*\)".*/\1/p')
      word=$(cat .niwa/answers/word)
      case $word in
        orphaned) extra=",\"identities\":[\"$parent/d1\"]" ;;
        owned) extra=",\"owners\":[\"60606060-0000-4000-8000-606060606060\"]" ;;
        *) extra= ;;
      esac
      printf '{"schema":"niwa.session.answer/v1","question":"question-owner","session_id":"%s","answer":"%s"%s}\n' "$NIWA_SESSION_ID" "$word" "$extra"
      """
    And the runner lists the session of "worker" as idle

  @critical
  Scenario: a worker whose coordinator was removed, with nothing above it, gets a would-send line
    Given the workspace config gains:
      """
      [session.answers.question_owner]
      command = ".niwa/answers/owner.sh"
      """
    And a file ".niwa/answers/word" in the workspace root holds "orphaned"
    When the session of "coordinator" is deleted from the Agent View
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "parent-gone-waiting" for the session of "worker" on "turn ended waiting on someone, idle"
    And the newest decision for the session of "worker" names the session of "coordinator" as its parent
    When the session watcher is restarted with 10 minutes passed since the parent of "worker" was first seen gone
    Then the session watcher's next pass decides "would-act" with reason "orphaned" for the session of "worker" on "turn ended waiting on someone, idle"
    And the newest decision for the session of "worker" names the session of "coordinator" as its parent
    And the newest decision for the session of "worker" carries the message "orphan-return" and the identity "{parent}/d1"

  @critical
  Scenario: a worker whose coordinator is still running gets no line
    Given the workspace config gains:
      """
      [session.answers.question_owner]
      command = ".niwa/answers/owner.sh"
      """
    And a file ".niwa/answers/word" in the workspace root holds "orphaned"
    When the session watcher is restarted
    Then the session watcher's next pass writes no decision for the session of "worker"

  Scenario: a coordinator that handed over leaves the worker waiting on the successor
    Given the workspace config gains:
      """
      [session.answers.question_owner]
      command = ".niwa/answers/owner.sh"
      """
    And a file ".niwa/answers/word" in the workspace root holds "owned"
    When the session of "coordinator" is deleted from the Agent View
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "parent-gone-waiting" for the session of "worker" on "turn ended waiting on someone, idle"
    When the session watcher is restarted with 10 minutes passed since the parent of "worker" was first seen gone
    Then the session watcher's next pass decides "leave" with reason "owner-live" for the session of "worker" on "turn ended waiting on someone, idle"
    And the newest decision for the session of "worker" names the owner "60606060-0000-4000-8000-606060606060"

  Scenario: a worker that recorded no question is left alone
    Given the workspace config gains:
      """
      [session.answers.question_owner]
      command = ".niwa/answers/owner.sh"
      """
    And a file ".niwa/answers/word" in the workspace root holds "none"
    When the session of "coordinator" is deleted from the Agent View
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "parent-gone-waiting" for the session of "worker" on "turn ended waiting on someone, idle"
    When the session watcher is restarted with 10 minutes passed since the parent of "worker" was first seen gone
    Then the session watcher's next pass decides "leave" with reason "no-open-question" for the session of "worker" on "turn ended waiting on someone, idle"

  Scenario: a workspace with no question_owner command never records a would-send
    When the session of "coordinator" is deleted from the Agent View
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "parent-gone-waiting" for the session of "worker" on "turn ended waiting on someone, idle"
    When the session watcher is restarted with 10 minutes passed since the parent of "worker" was first seen gone
    Then the session watcher's next pass decides "leave" with reason "question-owner-unconfigured" for the session of "worker" on "turn ended waiting on someone, idle"
