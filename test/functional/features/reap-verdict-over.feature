Feature: niwa reap --verdict-only shows the over command's answers
  With [session.over] configured, the verdict-only mode asks the over
  command about each stopped unit with no valid mark, the way a reap would,
  and shows the answer and the mark an over answer would write. It writes
  no mark, no ledger entry and no unit record, and a mark the command
  writes during the call is removed. A unit the command answers over is
  judged on the mark it would write, so the preview's verdict is the one
  the next reap acts on.

  The suite's repositories are local bare repositories reached by file URL,
  which the rule's git calls refuse outside the test build, so each scenario
  admits them with NIWA_TEST_REMOVAL_FILE_REMOTES.

  @critical
  Scenario Outline: the preview shows the over command's answer and the next reap agrees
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

      [session.over]
      command = "<command>"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "<session>"
    When I run "niwa dispatch ask-the-over-command --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    Given the dispatch session "<session>" has exited
    When the workspace's units and records are recorded
    And I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output gives the dispatch instance the verdict "<verdict>"
    And the output contains "<line>"
    And the output contains "<mark line>"
    And the dispatch instance still exists
    And the dispatch instance carries no retire mark
    And the fake claude removed no session
    And the workspace's units and records are unchanged
    When I run "niwa reap --verdict-only --json" from the workspace root
    Then the exit code is 0
    And the verdicts document gives the dispatch instance the verdict "<verdict>" with over state "asked", answer "<answer>" and <mark> mark
    And the dispatch instance carries no retire mark
    And the workspace's units and records are unchanged
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance <after>

    Examples:
      | command                               | session                              | verdict | answer   | mark | line                                                                              | mark line                           | after             |
      | echo 'merged'; exit 0                 | c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1 | reap    | over     | a    | over command: over (exit 0): merged                                               | mark it would write: marked at      | no longer exists  |
      | echo 'pull request open'; exit 1      | c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2 | keep    | not_over | no   | over command: not over (exit 1): pull request open                                | mark it would write: none           | still exists      |
      | echo 'forge unreachable'; exit 2      | c3c3c3c3-c3c3-4c3c-8c3c-c3c3c3c3c3c3 | keep    | unknown  | no   | over command: unknown (exit 2): forge unreachable; the over command exited with status 2 | mark it would write: none | still exists      |

  Scenario: with no over command the preview asks nothing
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
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "c4c4c4c4-c4c4-4c4c-8c4c-c4c4c4c4c4c4"
    When I run "niwa dispatch no-over-command --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    Given the dispatch session "c4c4c4c4-c4c4-4c4c-8c4c-c4c4c4c4c4c4" has exited
    When the workspace's units and records are recorded
    And I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output gives the dispatch instance the verdict "keep"
    And the output contains "over command: none configured, not asked"
    When I run "niwa reap --verdict-only --json" from the workspace root
    Then the exit code is 0
    And the verdicts document gives the dispatch instance the verdict "keep" with over state "no-command", answer "no_command" and no mark
    And the workspace's units and records are unchanged

  Scenario: a mark the over command writes during the preview is removed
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

      [session.over]
      command = '''printf '{"schema":"niwa.retire/v1","marked_at":"%s"}' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$NIWA_REMOVE_PATH/.niwa/retired.json"; echo 'merged'; exit 0'''
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "c5c5c5c5-c5c5-4c5c-8c5c-c5c5c5c5c5c5"
    When I run "niwa dispatch writes-a-mark --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    Given the dispatch session "c5c5c5c5-c5c5-4c5c-8c5c-c5c5c5c5c5c5" has exited
    When the workspace's units and records are recorded
    And I run "niwa reap --verdict-only" from the workspace root
    Then the exit code is 0
    And the output gives the dispatch instance the verdict "reap"
    And the output contains "over command: over (exit 0): merged; a mark the command wrote during the call was removed"
    And the output contains "mark it would write: marked at"
    And the dispatch instance still exists
    And the dispatch instance carries no retire mark
    And the workspace's units and records are unchanged
    When I run "niwa reap --verdict-only --json" from the workspace root
    Then the exit code is 0
    And the verdicts document gives the dispatch instance the verdict "reap" with over state "asked", answer "over" and a mark
    And the dispatch instance carries no retire mark
    And the workspace's units and records are unchanged
