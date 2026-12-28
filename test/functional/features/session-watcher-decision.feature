Feature: the session watcher decides, and records, whether a dialog should be got moving
  For every dispatched session a pass classes as standing on a dialog, the
  watcher reads the session's facts (its mode, wait record and last person
  activity) from the session-facts document, keeps when it first saw the
  dialog, and writes a decision line with a decision and a reason word. None
  of these hosts is armed, so it acts on none of them
  (session-watcher-act.feature covers an armed host).

  A pass runs when the watcher starts, so these scenarios restart the
  watcher to get the next pass. Every dispatch without --interactive is an
  auto session.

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

  # The transcript holds only the opening task and the model's reply, so no
  # person has been active: the dialog is new, and it's too soon. The first
  # pass has no earlier transcript size, so Claude Code's status record is
  # what classes the session as standing on the prompt; the decision on that
  # pass is still leave.
  @critical
  Scenario: an auto session's first pass on a permission prompt is left too soon
    Given a fake claude for dispatch with session "d1d1d1d1-0000-4000-8000-000000000001"
    When I run "niwa dispatch ask-first --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "d1d1d1d1-0000-4000-8000-000000000001" as waiting on "permission prompt"
    And Claude Code's status record for session "d1d1d1d1-0000-4000-8000-000000000001" reads waiting on "permission prompt"
    And session "d1d1d1d1-0000-4000-8000-000000000001" left a transcript whose last turn ended on a tool call
    And the session watcher is restarted
    Then the session watcher's next pass records session "d1d1d1d1-0000-4000-8000-000000000001" as "waiting on a permission prompt" with reason "status-record-permission", waiting on a person
    And the session watcher's next pass decides "leave" with reason "too-soon" for session "d1d1d1d1-0000-4000-8000-000000000001" on "waiting on a permission prompt"
    And the session watcher keeps the first-seen time of the session's first decision for session "d1d1d1d1-0000-4000-8000-000000000001", readable by its owner only

  # The wait is measured from the first_seen the observer kept before it was
  # stopped. Moving that time back stands in for the observer's clock running
  # on while it was down: measured from the restart, the dialog would be new.
  @critical
  Scenario: a dialog's wait outlives an observer restart and reaches would-act after ten minutes
    Given a fake claude for dispatch with session "d1d1d1d1-0000-4000-8000-000000000003"
    When I run "niwa dispatch ask-again --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "d1d1d1d1-0000-4000-8000-000000000003" as waiting on "permission prompt"
    And Claude Code's status record for session "d1d1d1d1-0000-4000-8000-000000000003" reads waiting on "permission prompt"
    And session "d1d1d1d1-0000-4000-8000-000000000003" left a transcript whose last turn ended on a tool call
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for session "d1d1d1d1-0000-4000-8000-000000000003" on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since session "d1d1d1d1-0000-4000-8000-000000000003"'s dialog was first seen
    Then the session watcher's next pass decides "would-act" with reason "nobody-there" for session "d1d1d1d1-0000-4000-8000-000000000003" on "waiting on a permission prompt"

  # What a sandbox request is about shows in no record niwa reads, so niwa can't
  # tell one from the next and leaves them all, however long they stand.
  @critical
  Scenario: a sandbox request is left standing after ten minutes too
    Given a fake claude for dispatch with session "d1d1d1d1-0000-4000-8000-000000000004"
    When I run "niwa dispatch ask-network --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "d1d1d1d1-0000-4000-8000-000000000004" as waiting on "sandbox request"
    And session "d1d1d1d1-0000-4000-8000-000000000004" left a transcript whose last turn ended on a tool call
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "sandbox-request" for session "d1d1d1d1-0000-4000-8000-000000000004" on "waiting on a permission prompt"
    When the session watcher is restarted with 10 minutes passed since session "d1d1d1d1-0000-4000-8000-000000000004"'s dialog was first seen
    Then the session watcher's next pass decides "leave" with reason "sandbox-request" for session "d1d1d1d1-0000-4000-8000-000000000004" on "waiting on a permission prompt"

  # With no transcript the session-facts document reports activity unknown.
  @critical
  Scenario: a session whose activity can't be read is can't tell
    Given a fake claude for dispatch with session "d1d1d1d1-0000-4000-8000-000000000002"
    When I run "niwa dispatch ask-later --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "d1d1d1d1-0000-4000-8000-000000000002" as waiting on "sandbox request"
    And the session watcher is restarted
    Then the session watcher's next pass decides "cant-tell" with reason "activity-unreadable" for session "d1d1d1d1-0000-4000-8000-000000000002" on "waiting on a permission prompt"
