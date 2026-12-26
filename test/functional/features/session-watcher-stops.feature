Feature: the session watcher records why a session stopped, and leaves alone one somebody may have stopped
  For every dispatched session a pass finds stopped, the watcher works out
  what stopped it and writes a decision line with the cause, the decision and
  the reason. It only records: nothing is woken, resumed or stopped, which
  each scenario checks against the calls the fake runner got.

  A pass runs when the watcher starts, so these scenarios restart the watcher
  to get the next pass. Each waits for the first pass before it changes
  anything, since a decision that hasn't changed gets no second line. Every
  dispatch without --interactive is an auto session.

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

  # Nothing reads yet whether another program holds the session, so one whose
  # limit has reset is as far as a session gets.
  @critical
  Scenario: a session that hit its usage limit waits for the reset, and is then left for want of a holder read
    Given a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000001"
    When I run "niwa dispatch hit-the-limit --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000001" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "e3e3e3e3-0000-4000-8000-000000000001" has exited
    And session "e3e3e3e3-0000-4000-8000-000000000001" left a transcript whose last turn is a usage limit that resets in an hour
    And the runner lists session "e3e3e3e3-0000-4000-8000-000000000001" as failed with no process
    And the daemon log shows session "e3e3e3e3-0000-4000-8000-000000000001" being given a process
    And the daemon log settles session "e3e3e3e3-0000-4000-8000-000000000001" as "crashed"
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "before-reset" for session "e3e3e3e3-0000-4000-8000-000000000001", stopped by "usage-limit"
    And that line about session "e3e3e3e3-0000-4000-8000-000000000001" carries limit type "five_hour" and its reset time
    When session "e3e3e3e3-0000-4000-8000-000000000001" left a transcript whose last turn is a usage limit that reset an hour ago
    And the session watcher is restarted
    Then the session watcher's next pass decides "cant-tell" with reason "holder-unreadable" for session "e3e3e3e3-0000-4000-8000-000000000001", stopped by "usage-limit"
    And the fake runner was asked for 0 stops and no wake or resume

  # The transcript still ends on the usage limit, and its reset is long past.
  # The runner's own stop leaves no note, so niwa can't tell who made it.
  @critical
  Scenario: a session stopped with the runner's own stop is left alone though its usage limit has reset
    Given a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000002"
    When I run "niwa dispatch hit-the-limit --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000002" shows class "working" and runner "2.1.332 (Claude Code)"
    When session "e3e3e3e3-0000-4000-8000-000000000002" left a transcript whose last turn is a usage limit that reset an hour ago
    And the runner lists session "e3e3e3e3-0000-4000-8000-000000000002" as failed with no process
    And the daemon log shows session "e3e3e3e3-0000-4000-8000-000000000002" being given a process
    And the runner's own stop is run on session "e3e3e3e3-0000-4000-8000-000000000002"
    And the session watcher is restarted
    Then the session watcher's next pass decides "cant-tell" with reason "stop-not-ruled-out" for session "e3e3e3e3-0000-4000-8000-000000000002", stopped by "cause-unknown"
    And that line about session "e3e3e3e3-0000-4000-8000-000000000002" carries the settle word "killed"
    And the fake runner was asked for 1 stop and no wake or resume

  # The session is already down when niwa stop is run on it, which is how to
  # keep one down that the watcher could otherwise have brought back.
  @critical
  Scenario: niwa stop on a session already down on its usage limit keeps it down
    Given a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000003"
    When I run "niwa dispatch hit-the-limit --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000003" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "e3e3e3e3-0000-4000-8000-000000000003" has exited
    And session "e3e3e3e3-0000-4000-8000-000000000003" left a transcript whose last turn is a usage limit that reset an hour ago
    And the runner lists session "e3e3e3e3-0000-4000-8000-000000000003" as failed with no process
    And the daemon log shows session "e3e3e3e3-0000-4000-8000-000000000003" being given a process
    And the daemon log settles session "e3e3e3e3-0000-4000-8000-000000000003" as "crashed"
    And the session watcher is restarted
    Then the session watcher's next pass decides "cant-tell" with reason "holder-unreadable" for session "e3e3e3e3-0000-4000-8000-000000000003", stopped by "usage-limit"
    When I run "niwa stop e3e3e3e3-0000-4000-8000-000000000003" at a terminal
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "stopped-on-purpose" for session "e3e3e3e3-0000-4000-8000-000000000003", stopped by "stopped-on-purpose"
    And the fake runner was asked for 0 stops and no wake or resume

  @critical
  Scenario: a session that died on a server error waits before it is tried again
    Given a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000004"
    When I run "niwa dispatch hit-an-error --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000004" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "e3e3e3e3-0000-4000-8000-000000000004" has exited
    And session "e3e3e3e3-0000-4000-8000-000000000004" left a transcript whose last turn is a server error
    And the runner lists session "e3e3e3e3-0000-4000-8000-000000000004" as failed with no process
    And the daemon log shows session "e3e3e3e3-0000-4000-8000-000000000004" being given a process
    And the daemon log settles session "e3e3e3e3-0000-4000-8000-000000000004" as "crashed"
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "backing-off" for session "e3e3e3e3-0000-4000-8000-000000000004", stopped by "request-failed"
    And the fake runner was asked for 0 stops and no wake or resume

  # The question was asked while the session was last seen at work, so only
  # the runner's job record says that somebody's answer is owed.
  @critical
  Scenario: a session that died with a question open waits for the person it asked
    Given a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000005"
    When I run "niwa dispatch ask-something --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000005" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "e3e3e3e3-0000-4000-8000-000000000005" has exited
    And session "e3e3e3e3-0000-4000-8000-000000000005" left a transcript whose last turn ended normally
    And session "e3e3e3e3-0000-4000-8000-000000000005" has a question open in its job record
    And the runner lists session "e3e3e3e3-0000-4000-8000-000000000005" as failed with no process
    And the daemon log shows session "e3e3e3e3-0000-4000-8000-000000000005" being given a process
    And the daemon log settles session "e3e3e3e3-0000-4000-8000-000000000005" as "crashed"
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "waiting-on-person" for session "e3e3e3e3-0000-4000-8000-000000000005", stopped by "waiting-on-person"
    And the fake runner was asked for 0 stops and no wake or resume

  # The error the session stalled on is still its last line. The runner's own
  # stop leaves no note, so niwa can't tell who made it.
  @critical
  Scenario: a session that stalled on a server error and was then stopped with the runner's own stop is left alone
    Given a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000006"
    When I run "niwa dispatch hit-an-error --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000006" shows class "working" and runner "2.1.332 (Claude Code)"
    When session "e3e3e3e3-0000-4000-8000-000000000006" left a transcript whose last turn is a server error
    And the runner lists session "e3e3e3e3-0000-4000-8000-000000000006" as idle with a live process
    And the daemon log shows session "e3e3e3e3-0000-4000-8000-000000000006" being given a process
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "backing-off" for session "e3e3e3e3-0000-4000-8000-000000000006", stopped by "request-failed"
    When the runner's own stop is run on session "e3e3e3e3-0000-4000-8000-000000000006"
    And the session watcher is restarted
    Then the session watcher's next pass decides "cant-tell" with reason "stop-not-ruled-out" for session "e3e3e3e3-0000-4000-8000-000000000006", stopped by "cause-unknown"
    And that line about session "e3e3e3e3-0000-4000-8000-000000000006" carries the settle word "killed"
    And the fake runner was asked for 1 stop and no wake or resume

  # The runner keeps one job entry for the session, filed under its first id.
  @critical
  Scenario: a session the runner continued under a new id is still watched
    Given a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000007"
    When I run "niwa dispatch hit-the-limit --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000007" shows class "working" and runner "2.1.332 (Claude Code)"
    When the runner continues session "e3e3e3e3-0000-4000-8000-000000000007" as "f7f7f7f7-0000-4000-8000-000000000007"
    And the session watcher is restarted
    Then the session watcher's next pass records session "f7f7f7f7-0000-4000-8000-000000000007" as "working", known before as "e3e3e3e3-0000-4000-8000-000000000007"
    When the session watcher is restarted
    Then the session watcher's next pass records session "f7f7f7f7-0000-4000-8000-000000000007" as "working" and names no earlier id
    And no pass recorded session "e3e3e3e3-0000-4000-8000-000000000007" as gone
    And the fake runner was asked for 0 stops and no wake or resume

  # Its job record, its mode and the runner's own log lines are under the first
  # id, and its transcript is under the second.
  @critical
  Scenario: a session the runner continued under a new id then hits its usage limit
    Given a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000008"
    When I run "niwa dispatch hit-the-limit --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000008" shows class "working" and runner "2.1.332 (Claude Code)"
    When the runner continues session "e3e3e3e3-0000-4000-8000-000000000008" as "f7f7f7f7-0000-4000-8000-000000000008"
    And the session watcher is restarted
    Then the session watcher's next pass records session "f7f7f7f7-0000-4000-8000-000000000008" as "working", known before as "e3e3e3e3-0000-4000-8000-000000000008"
    When the dispatch session "e3e3e3e3-0000-4000-8000-000000000008" has exited
    And session "f7f7f7f7-0000-4000-8000-000000000008" left a transcript whose last turn is a usage limit that reset an hour ago
    And the runner lists session "e3e3e3e3-0000-4000-8000-000000000008" as failed with no process
    And the daemon log shows session "e3e3e3e3-0000-4000-8000-000000000008" being given a process
    And the daemon log settles session "e3e3e3e3-0000-4000-8000-000000000008" as "crashed"
    And the session watcher is restarted
    Then the session watcher's next pass decides "cant-tell" with reason "holder-unreadable" for session "f7f7f7f7-0000-4000-8000-000000000008", stopped by "usage-limit"
    And no pass recorded session "e3e3e3e3-0000-4000-8000-000000000008" as gone
    And the fake runner was asked for 0 stops and no wake or resume

  # niwa's records keep the first id, so niwa stop takes the session under it
  # and leaves its note there, while the watcher follows the second. niwa stop
  # looks for the job record under the user's own home, never $HOME, so the
  # scenario points the test build at its home before anything runs.
  @critical
  Scenario: niwa stop keeps down a session the runner continued under a new id
    Given niwa looks for Claude Code's session records under the scenario's home
    And a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000010"
    When I run "niwa dispatch hit-the-limit --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000010" shows class "working" and runner "2.1.332 (Claude Code)"
    When the runner continues session "e3e3e3e3-0000-4000-8000-000000000010" as "f7f7f7f7-0000-4000-8000-000000000010"
    And the session watcher is restarted
    Then the session watcher's next pass records session "f7f7f7f7-0000-4000-8000-000000000010" as "working", known before as "e3e3e3e3-0000-4000-8000-000000000010"
    When the dispatch session "e3e3e3e3-0000-4000-8000-000000000010" has exited
    And session "f7f7f7f7-0000-4000-8000-000000000010" left a transcript whose last turn is a usage limit that reset an hour ago
    And the runner lists session "e3e3e3e3-0000-4000-8000-000000000010" as failed with no process
    And the daemon log shows session "e3e3e3e3-0000-4000-8000-000000000010" being given a process
    And the daemon log settles session "e3e3e3e3-0000-4000-8000-000000000010" as "crashed"
    And I run "niwa stop e3e3e3e3-0000-4000-8000-000000000010" at a terminal
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "stopped-on-purpose" for session "f7f7f7f7-0000-4000-8000-000000000010", stopped by "stopped-on-purpose"
    And no pass recorded session "e3e3e3e3-0000-4000-8000-000000000010" as gone
    And the fake runner was asked for 0 stops and no wake or resume

  # niwa resume moves niwa's own records to the new id, so niwa stop takes the
  # session under it. The job entry goes while the watcher is between passes.
  # The fake's calls are logged from its first listed row on, after the resume.
  # The session just left its first id, so for 30 minutes the watcher leaves it
  # alone, as somebody may have typed there. A niwa stop is decided before that.
  @critical
  Scenario: niwa stop keeps down a session niwa resume brought back under a new id
    Given a fake claude for dispatch with session "e3e3e3e3-0000-4000-8000-000000000009"
    When I run "niwa dispatch hit-the-limit --detach" from the workspace root
    Then the exit code is 0
    And the session watcher's log for session "e3e3e3e3-0000-4000-8000-000000000009" shows class "working" and runner "2.1.332 (Claude Code)"
    When the dispatch session "e3e3e3e3-0000-4000-8000-000000000009" is deleted from the Agent View
    And the Claude transcript of the dispatch session "e3e3e3e3-0000-4000-8000-000000000009" is kept
    And the next launch of the fake claude runs as session "f7f7f7f7-0000-4000-8000-000000000009"
    And I run "niwa resume e3e3e3e3-0000-4000-8000-000000000009" from the workspace root
    Then the exit code is 0
    And the fake claude's last launch resumed session "e3e3e3e3-0000-4000-8000-000000000009"
    When the session watcher is restarted
    Then the session watcher's next pass records session "f7f7f7f7-0000-4000-8000-000000000009" as "working", known before as "e3e3e3e3-0000-4000-8000-000000000009"
    When the dispatch session "f7f7f7f7-0000-4000-8000-000000000009" has exited
    And session "f7f7f7f7-0000-4000-8000-000000000009" left a transcript whose last turn is a usage limit that reset an hour ago
    And the runner lists session "f7f7f7f7-0000-4000-8000-000000000009" as failed with no process
    And the daemon log shows session "f7f7f7f7-0000-4000-8000-000000000009" being given a process
    And the daemon log settles session "f7f7f7f7-0000-4000-8000-000000000009" as "crashed"
    And the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "unattributed-active" for session "f7f7f7f7-0000-4000-8000-000000000009", stopped by "usage-limit"
    When I run "niwa stop f7f7f7f7-0000-4000-8000-000000000009" at a terminal
    Then the exit code is 0
    When the session watcher is restarted
    Then the session watcher's next pass decides "leave" with reason "stopped-on-purpose" for session "f7f7f7f7-0000-4000-8000-000000000009", stopped by "stopped-on-purpose"
    And no pass recorded session "e3e3e3e3-0000-4000-8000-000000000009" as gone
    And the fake runner was asked for 0 stops and no wake or resume
