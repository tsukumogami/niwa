Feature: the session watcher decides, and records, whether a dialog should be got moving
  For every dispatched session a pass classes as standing on a dialog, the
  watcher reads the session's facts (its mode, wait record and last person
  activity) from the session-facts document, keeps when it first saw the
  dialog, and writes a decision line with a decision and a reason word. It
  acts on none of them: there is no acting function in this build.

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
  # person has been active: the dialog is new, and it's too soon.
  @critical
  Scenario: an auto session's first pass on a permission prompt is left too soon
    Given a fake claude for dispatch with session "d1d1d1d1-0000-4000-8000-000000000001"
    When I run "niwa dispatch ask-first --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "d1d1d1d1-0000-4000-8000-000000000001" as waiting on "sandbox request"
    And session "d1d1d1d1-0000-4000-8000-000000000001" left a transcript whose last turn ended on a tool call
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "too-soon" for session "d1d1d1d1-0000-4000-8000-000000000001" on "waiting on a permission prompt"
    And the session watcher keeps the first-seen time of the session's first decision for session "d1d1d1d1-0000-4000-8000-000000000001", readable by its owner only

  # With no transcript the session-facts document reports activity unknown.
  @critical
  Scenario: a session whose activity can't be read is can't tell
    Given a fake claude for dispatch with session "d1d1d1d1-0000-4000-8000-000000000002"
    When I run "niwa dispatch ask-later --detach" from the workspace root
    Then the exit code is 0
    When the runner lists session "d1d1d1d1-0000-4000-8000-000000000002" as waiting on "sandbox request"
    And the session watcher is restarted
    Then the session watcher's next pass decides "cant-tell" with reason "activity-unreadable" for session "d1d1d1d1-0000-4000-8000-000000000002" on "waiting on a permission prompt"
