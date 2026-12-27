Feature: niwa retask sends a follow-up turn to a staged review
  niwa retask names a review niwa watch staged by its handle, its session id
  or its short id, and sends the review session the text as its next turn,
  under the containment a continuation runs under. A follow-up writes nothing
  to the staged record, so its drafted and dispatched commits stay. A review
  instance another command holds, a review mid-turn, a record with no session
  id or no launch options digest, saved options that changed and instance
  settings that changed each refuse, sending nothing and leaving the review
  as it was.

  Runs offline: GitHub is a local fake, the pull requests' heads come from
  the local git server's bare repository, and Claude Code is the copy-rule
  stub, which keeps a job's saved options across a stop and a wake.

  Guide: docs/guides/program-results.md

  Background:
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
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    And the staged record of "acme/widget#7" holds a launch options digest
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn

  @critical
  Scenario: a follow-up named by its handle reaches the review as its next turn and leaves the record alone
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Also check the error path in widget.go."
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.retask/v1"
    And the JSON field "session.session_id" is the session id of the staged review of "acme/widget#7"
    And the transcript of the staged review of "acme/widget#7" ends with "Also check the error path in widget.go."
    And the staged record of "acme/widget#7" is byte for byte what it was before the retask
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | title     | Fix the widget |
      | has_draft | true           |

  @critical
  Scenario: a follow-up named by its short id prints the hints to read the review
    When I retask the staged review of "acme/widget#7" by its short id with "One more thing."
    Then the exit code is 0
    And the output contains "Sent a follow-up to review session"
    And the output contains "niwa watch draft"
    And the transcript of the staged review of "acme/widget#7" ends with "One more thing."

  @critical
  Scenario: a follow-up refuses review-locked while another command holds the review's instance
    Given the instance lock of the staged review of "acme/widget#7" is held by the test
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the output is one JSON document of kind "niwa.refusal/v1"
    And the JSON field "reason" is "review-locked"
    And the error output contains ": review-locked: "
    And the error output contains "The review's draft, its staged record and its need are as they were."
    And the last command woke nothing
    And the staged record of "acme/widget#7" is byte for byte what it was before the retask

  @critical
  Scenario: a follow-up refuses review-working while the review is mid-turn
    Given the staged review of "acme/widget#7" is still working on its turn
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the JSON field "reason" is "review-working"
    And the error output contains ": review-working: "
    And the error output contains "The review's draft, its staged record and its need are as they were."
    And the last command woke nothing
    And the staged record of "acme/widget#7" is byte for byte what it was before the retask

  @critical
  Scenario: a follow-up refuses no-session-id for a record with no session to resume
    Given the staged record of "acme/widget#7" holds no session id
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the JSON field "reason" is "no-session-id"
    And the error output contains ": no-session-id: "
    And the last command woke nothing
    And the staged record of "acme/widget#7" is byte for byte what it was before the retask

  @critical
  Scenario: a follow-up refuses options-drift once the saved options change
    Given the options Claude Code saved for the staged review of "acme/widget#7" gain "--verbose"
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the JSON field "reason" is "options-drift"
    And the error output contains ": options-drift: "
    And the last command woke nothing
    And the staged record of "acme/widget#7" is byte for byte what it was before the retask

  @critical
  Scenario: a review is launched in niwa's permission mode, and isn't woken without it
    Then the staged review of "acme/widget#7" was launched in the mode "dontAsk" and its settings name it
    Given the options Claude Code saved for the staged review of "acme/widget#7" lose the permission mode
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the JSON field "reason" is "options-drift"
    And the last command woke nothing
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the last command woke nothing

  @critical
  Scenario: a follow-up refuses settings-drift once the instance settings change
    Given the settings of the staged review of "acme/widget#7" are edited
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the JSON field "reason" is "settings-drift"
    And the error output contains ": settings-drift: "
    And the error output contains ".claude/settings.json"
    And the last command woke nothing
    And the staged record of "acme/widget#7" is byte for byte what it was before the retask

  @critical
  Scenario Outline: a review that refused a follow-up is still listed, and is discarded by name
    Given I note the staged review of "acme/widget#7"
    And <what changed>
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the JSON field "reason" is "<reason>"
    When I run "niwa sessions" from the workspace root
    Then the output contains "acme/widget#7"
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 0
    And nothing is left of the noted review

    Examples:
      | reason         | what changed                                                                                |
      | review-working | the staged review of "acme/widget#7" is still working on its turn                           |
      | options-drift  | the options Claude Code saved for the staged review of "acme/widget#7" gain "--verbose" |
      | settings-drift | the settings of the staged review of "acme/widget#7" are edited                             |

  @critical
  Scenario: a review refused for no session id is discarded once no session is listed in its instance
    Given I note the staged review of "acme/widget#7"
    And the staged record of "acme/widget#7" holds no session id
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the JSON field "reason" is "no-session-id"
    When I run "niwa sessions" from the workspace root
    Then the output contains "acme/widget#7"
    When I discard the noted review by its handle
    Then the exit code is 1
    And the noted review is whole
    Given the noted review's session was removed in claude agents
    When I discard the noted review by its handle
    Then the exit code is 0
    And nothing is left of the noted review

  @critical
  Scenario: a review another command held is discarded once that command is done
    Given I note the staged review of "acme/widget#7"
    And the instance lock of the staged review of "acme/widget#7" is held by the test
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the JSON field "reason" is "review-locked"
    Given the test releases its locks
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 0
    And nothing is left of the noted review

  @critical
  Scenario: a record with no launch options digest refuses invalid-record until a pass records one
    Given the staged record of "acme/widget#7" holds no launch options digest
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Hello."
    Then the exit code is 1
    And the JSON field "reason" is "invalid-record"
    And the error output contains "launch options digest"
    And the last command woke nothing
    And the staged record of "acme/widget#7" is byte for byte what it was before the retask
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | title | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the staged record of "acme/widget#7" holds a launch options digest
    When I retask the staged review of "acme/widget#7" by its session id with "Hello."
    Then the exit code is 0
    And the transcript of the staged review of "acme/widget#7" ends with "Hello."
