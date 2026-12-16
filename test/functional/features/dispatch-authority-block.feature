Feature: niwa dispatch tells the worker its grant in its first prompt
  A dispatch renders the worker's authority block from the record it just
  wrote and puts it at the head of the first prompt, ahead of the task text:
  who it acts for, who dispatched it and how to reach them, its level and
  permission mode, each named authority it holds, and the statements on how
  to use them. The worker reads the same grant back with niwa authority check.

  The fake claude records its launch argv in HOME; the prompt is the element
  after the -- separator, and only the last launch is kept, so a scenario that
  dispatches twice checks the prompt between the dispatches.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And no workflow engine is on PATH

  @critical
  Scenario: a dispatch with no prompt text delivers the block alone
    Given a config repo "ws" exists with authority fixture "r8a-reviewer"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I dispatch with no prompt text and "--role reviewer" from the workspace root
    Then the exit code is 0
    And the launched claude prompt is the authority block alone
    And the launched claude prompt has the line "Parent: the person who ran the dispatch"
    And the launched claude prompt has the line "Level: supervised"
    And the launched claude prompt has the line "Authority: merge-pr -- reason: not given"

  @critical
  Scenario: the instance-root hook hands the block back on resume, clear and compact
    The worker's instance-root SessionStart hook is fed the payload Claude
    Code would hand it; no agent runs. A startup gets the layout alone, since
    the launch prompt carried the block.
    Given a config repo "ws" exists with authority fixture "r8a-reviewer"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I dispatch with no prompt text and "--role reviewer" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch as "W"
    When the session of "W" starts with source "startup" at its instance root
    Then the session context holds the layout and no authority block
    When the session of "W" starts with source "resume" at its instance root
    Then the session context ends with the launched claude prompt's authority block, once
    When the session of "W" starts with source "clear" at its instance root
    Then the session context ends with the launched claude prompt's authority block, once
    When the session of "W" starts with source "compact" at its instance root
    Then the session context ends with the launched claude prompt's authority block, once

  Scenario: the Parent line is the one the worker's own check gives
    Given a config repo "ws" exists with authority fixture "none"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch that mints a new session per launch
    When I dispatch with "--name mgr" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch as "M"
    And the dispatching session is the session of "M"
    When I dispatch with "" from inside the instance of "M"
    Then the exit code is 0
    Given I keep the dispatch as "W"
    Then the launched claude prompt's Parent line is the one the own check of "W" gives

  Scenario: three levels deep, each worker names its own dispatcher by its address
    Given a config repo "ws" exists with authority fixture "none"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch that mints a new session per launch
    When I dispatch with "--name mgr" from the workspace root
    Then the exit code is 0
    And the launched claude prompt has the line "Parent: the person who ran the dispatch"
    And the launched claude prompt has the line "Escalation target: the person who ran the dispatch"
    Given I keep the dispatch as "M"
    And the dispatching session is the session of "M"
    When I dispatch with "--name lead" from inside the instance of "M"
    Then the exit code is 0
    And the launched claude prompt names "M" as its parent by its address
    Given I keep the dispatch as "L"
    And the dispatching session is the session of "L"
    When I dispatch with "" from inside the instance of "L"
    Then the exit code is 0
    And the launched claude prompt names "L" as its parent by its address
    And the launched claude prompt has the line "Authority: none"
