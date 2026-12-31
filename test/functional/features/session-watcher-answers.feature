Feature: a workspace's answer commands can hold a session the watcher would move
  When the decision table would get a session moving, the watcher asks the
  commands in the workspace's [session.answers] tables first. A leave holds
  the session with workspace-held, a command that fails or can't be read
  never lets the act go on. While acting is off nothing is asked, and the line
  says mode-not-asked where it would have said would-act. The scenarios that
  ask arm their own throwaway home, and each ends in a line that starts no act
  (session-watcher-decision.feature has the table's own rows,
  session-watcher-act.feature the acts).

  Each scenario's first pass sees the dialog as new and too soon; restarting
  the watcher with ten minutes passed brings the table to its last row, where
  an armed host asks the commands. Dispatch refreshes the workspace configuration
  from its source, so the answer tables are added after the dispatch; the
  watcher reads them each pass.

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
  Scenario: a leave_standing command holds a session on an armed host
    Given a fake claude for dispatch with session "a5a5a5a5-0000-4000-8000-000000000001"
    When I run "niwa dispatch hold-me --detach" from the workspace root
    Then the exit code is 0
    Given the workspace config gains:
      """
      [session.answers.leave_standing]
      command = ".niwa/answers/hold.sh"

      [session.answers.reason_gone]
      command = ".niwa/answers/hold.sh"
      """
    And an executable ".niwa/answers/hold.sh" in the workspace root holds:
      """
      #!/bin/sh
      req=$(cat)
      call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
      if [ -f .niwa/answers/hold ]; then
        case $NIWA_QUESTION in leave-standing) word=leave ;; *) word=standing ;; esac
        reason=$(head -n 1 .niwa/answers/hold)
      else
        case $NIWA_QUESTION in leave-standing) word=go ;; *) word=gone ;; esac
        reason=
      fi
      printf '{"schema":"niwa.session.answer/v1","question":"%s","session_id":"%s","call_id":"%s","answer":"%s","reason":"%s"}\n' "$NIWA_QUESTION" "$NIWA_SESSION_ID" "$call" "$word" "$reason"
      """
    And a file ".niwa/answers/hold" in the workspace root holds "release review pending"
    When the runner lists session "a5a5a5a5-0000-4000-8000-000000000001" as waiting on "permission prompt"
    And Claude Code's status record for session "a5a5a5a5-0000-4000-8000-000000000001" reads waiting on "permission prompt"
    And session "a5a5a5a5-0000-4000-8000-000000000001" left a transcript whose last turn ended on a tool call
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for session "a5a5a5a5-0000-4000-8000-000000000001" on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since session "a5a5a5a5-0000-4000-8000-000000000001"'s dialog was first seen
    Then the session watcher's next pass decides "leave" with reason "workspace-held" for session "a5a5a5a5-0000-4000-8000-000000000001" on "waiting on a permission prompt"
    And the newest decision for session "a5a5a5a5-0000-4000-8000-000000000001" names the command ".niwa/answers/hold.sh" with detail "release review pending"

  @critical
  Scenario: a leave_standing command that fails can't tell and leaves the session standing
    Given a fake claude for dispatch with session "a5a5a5a5-0000-4000-8000-000000000002"
    When I run "niwa dispatch fail-me --detach" from the workspace root
    Then the exit code is 0
    Given the workspace config gains:
      """
      [session.answers.leave_standing]
      command = ".niwa/answers/down.sh"
      """
    And an executable ".niwa/answers/down.sh" in the workspace root holds:
      """
      #!/bin/sh
      echo "the engine is down" >&2
      exit 3
      """
    When the runner lists session "a5a5a5a5-0000-4000-8000-000000000002" as waiting on "permission prompt"
    And Claude Code's status record for session "a5a5a5a5-0000-4000-8000-000000000002" reads waiting on "permission prompt"
    And session "a5a5a5a5-0000-4000-8000-000000000002" left a transcript whose last turn ended on a tool call
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for session "a5a5a5a5-0000-4000-8000-000000000002" on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since session "a5a5a5a5-0000-4000-8000-000000000002"'s dialog was first seen
    Then the session watcher's next pass decides "cant-tell" with reason "answer-failed" for session "a5a5a5a5-0000-4000-8000-000000000002" on "waiting on a permission prompt"
    And the newest decision for session "a5a5a5a5-0000-4000-8000-000000000002" names the command ".niwa/answers/down.sh" with detail "the engine is down"

  Scenario: a leave_standing command whose answer can't be read is can't tell
    Given a fake claude for dispatch with session "a5a5a5a5-0000-4000-8000-000000000003"
    When I run "niwa dispatch garble-me --detach" from the workspace root
    Then the exit code is 0
    Given the workspace config gains:
      """
      [session.answers.leave_standing]
      command = "echo not an answer"
      """
    When the runner lists session "a5a5a5a5-0000-4000-8000-000000000003" as waiting on "permission prompt"
    And Claude Code's status record for session "a5a5a5a5-0000-4000-8000-000000000003" reads waiting on "permission prompt"
    And session "a5a5a5a5-0000-4000-8000-000000000003" left a transcript whose last turn ended on a tool call
    And the session watcher's record holds 200 seeded finished stops
    And I run "niwa observe arm --guard-reads-wake-record" at a terminal, typing the code it shows
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for session "a5a5a5a5-0000-4000-8000-000000000003" on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since session "a5a5a5a5-0000-4000-8000-000000000003"'s dialog was first seen
    Then the session watcher's next pass decides "cant-tell" with reason "answer-unreadable" for session "a5a5a5a5-0000-4000-8000-000000000003" on "waiting on a permission prompt"
    And the newest decision for session "a5a5a5a5-0000-4000-8000-000000000003" names the command "echo not an answer" with detail "the answer is not a JSON object"

  @critical
  Scenario: a host where acting is off starts no answer command
    Given a fake claude for dispatch with session "a5a5a5a5-0000-4000-8000-000000000004"
    When I run "niwa dispatch ask-nobody --detach" from the workspace root
    Then the exit code is 0
    Given the workspace config gains:
      """
      [session.answers.leave_standing]
      command = ".niwa/answers/trace.sh"
      """
    And an executable ".niwa/answers/trace.sh" in the workspace root holds:
      """
      #!/bin/sh
      echo asked >> .niwa/answers/asked
      exit 3
      """
    When the runner lists session "a5a5a5a5-0000-4000-8000-000000000004" as waiting on "permission prompt"
    And Claude Code's status record for session "a5a5a5a5-0000-4000-8000-000000000004" reads waiting on "permission prompt"
    And session "a5a5a5a5-0000-4000-8000-000000000004" left a transcript whose last turn ended on a tool call
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for session "a5a5a5a5-0000-4000-8000-000000000004" on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since session "a5a5a5a5-0000-4000-8000-000000000004"'s dialog was first seen
    Then the session watcher's next pass decides "leave" with reason "mode-not-asked" for session "a5a5a5a5-0000-4000-8000-000000000004" on "waiting on a permission prompt"
    And the session watcher's armed marker is absent
    And no file ".niwa/answers/asked" is in the workspace root
