Feature: niwa retask hands a dispatched worker its next task in the same session
  The holder of a dispatch handle sends follow-ups with `niwa retask` and sees
  each one acted on in the same session: the same session id, the same job
  entry, the same short id under `niwa list`, and the same mapping, byte for
  byte.

  These scenarios run the compiled binary against the copy-rule stub of
  Claude Code (internal/testutil/claudestub). The stub starts a copy of a
  session whenever a resume carries a flag, runs before a stop settles, or
  targets a running session, and continues the same session otherwise. So a
  retask that rotates the session id, passes a flag on the wake, skips the
  settle, wakes without a stop, or leaves a second job entry fails them. The
  stub encodes Claude Code's documented copy rule; nothing here runs retask
  against a real Claude Code build.

  @critical
  Scenario: niwa retask hands a dispatched worker three follow-ups in its own session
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
    When I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker's transcript holds "TASK-ONE" then "FOLLOW-UP-ONE"
    And the worker is still one session under its dispatch handle
    When I retask the worker by instance name with "FOLLOW-UP-TWO"
    Then the exit code is 0
    And the worker's transcript ends with "FOLLOW-UP-TWO"
    And the worker is still one session under its dispatch handle
    When the retask worker is stopped with its job entry kept
    And I retask the worker by instance name with "FOLLOW-UP-THREE"
    Then the exit code is 0
    And the last retask stopped nothing
    And the worker's transcript ends with "FOLLOW-UP-THREE"
    And the worker is still one session under its dispatch handle

  # The machine gives every dispatch auto mode, so the worker is recorded in it.
  # The wake passes no flag, and the worker goes on in its own session. Once the
  # machine is set to a mode that doesn't let it keep auto, retask refuses,
  # changes nothing, names both modes and says to start a new dispatch.
  @critical
  Scenario: niwa retask wakes a worker dispatched in auto mode
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa config set dispatch-permission-mode auto"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    Then the error output contains "using --permission-mode auto"
    When the retask worker is stopped with its job entry kept
    And I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker's transcript ends with "FOLLOW-UP-ONE"
    And the worker is still one session under its dispatch handle
    When I run "niwa config set dispatch-permission-mode acceptEdits"
    Then the exit code is 0
    When I retask the worker by instance name with "FOLLOW-UP-TWO"
    Then the exit code is not 0
    And the error output contains "policy-tightened: the worker runs in permission mode auto and current policy gives a new dispatch acceptEdits"
    And the error output contains "so retask won't wake it. Continue its work with a new dispatch"
    And the worker's transcript ends with "FOLLOW-UP-ONE"
    And the worker is still one session under its dispatch handle

  # A crash of the host leaves every session that ran there listed with no
  # process and a job state that reads failed. Resume sends the caller to
  # retask, and retask wakes the worker in its own session.
  @critical
  Scenario: niwa retask wakes a worker whose host crashed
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
    And the retask worker's host crashed and left its job failed
    And I resume the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is not 0
    And the error output contains "with niwa retask"
    When I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the last retask stopped nothing
    And the worker's transcript ends with "FOLLOW-UP-ONE"
    And the worker is still one session under its dispatch handle

  # Helpers run inside the session's process. Once it is gone, the job state can
  # go on counting them, and nothing is left to run a turn.
  @critical
  Scenario: niwa retask wakes a finished worker whose job still counts helpers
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
    And the retask worker's process is gone and its job still counts 9 helpers
    And I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the last retask stopped nothing
    And the worker's transcript ends with "FOLLOW-UP-ONE"
    And the worker is still one session under its dispatch handle

  # Claude Code can move a session's transcript to a worktree's project folder,
  # and then finds the session only from that worktree. It starts no session in
  # a directory it doesn't trust, so niwa refuses until it does.
  @critical
  Scenario: niwa retask wakes a worker in the worktree its transcript moved to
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
    And the worker's transcript moves to a worktree of its instance
    And I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 1
    And the error output contains "dir-not-trusted"
    When Claude Code trusts the worker's instance
    And I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker woke in that worktree
    And the worker is still one session under its dispatch handle
    When the retask worker is stopped with its job entry kept
    And that worktree is removed
    And I retask the worker by instance name with "FOLLOW-UP-TWO"
    Then the exit code is 1
    And the error output contains "transcript-dir-gone"

  # A keep-alive-armed worker reads as working while it waits, with only its
  # session_cron self-wake in flight. It is the main case retask exists for, so
  # a classifier that read it as busy would fail here with busy.
  @critical
  Scenario: niwa retask hands a keep-alive-armed worker two follow-ups in its own session
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [claude.settings]
      remoteControlAtStartup = "true"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    And the copy-rule claude stub arms keep-alive workers
    When I dispatch the retask worker with "niwa dispatch --keep-alive --detach TASK-ONE"
    When I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker's transcript holds "TASK-ONE" then "FOLLOW-UP-ONE"
    And the worker is still one session under its dispatch handle
    And the worker's session_cron task is still listed
    When I retask the worker by instance name with "FOLLOW-UP-TWO"
    Then the exit code is 0
    And the worker's transcript ends with "FOLLOW-UP-TWO"
    And the worker is still one session under its dispatch handle
    And the worker's session_cron task is still listed

  # Claude Code fires no SessionStart hook on a retask wake, so a wake's
  # prompt carries the worker's authority block when it changed. This worker
  # still holds the block it was dispatched with, unchanged, so the wake
  # sends the resume line and the task alone. If a build does fire the hook
  # on that wake, the hook's first resume adds no second block; a later
  # resume gets it from the hook as before.
  @critical
  Scenario: a retask wake leaves out an authority block the worker already holds
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch the retask worker with "niwa dispatch --grant merge-pr --detach TASK-ONE"
    When the retask worker is stopped with its job entry kept
    And I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker's last prompt is the resume line and "FOLLOW-UP-ONE", with no authority block
    And the worker's transcript holds "TASK-ONE" then "FOLLOW-UP-ONE"
    And the worker is still one session under its dispatch handle
    And the worker's resume hook adds the authority block 0 times
    And the worker's resume hook adds the authority block 1 time

  # On a host whose umask is 002, Claude Code leaves a worker's job directory
  # and its tmp writable by group. Its worker process also outlives a stop
  # while it writes its exit hand-off, after the listing and the job state
  # have settled, and a wake before that process exits starts a copy. Retask
  # waits for it, so the worker is continued in place both times, and the
  # modes, which don't decide a copy, are left alone.
  @retask-umask
  Scenario: niwa retask waits for a stopped worker's process before the wake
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
    And the copy-rule claude stub runs workers that outlive a stop by 1 second
    And the process umask is 002
    When I dispatch the retask worker with "niwa dispatch --detach TASK-ONE"
    And the retask worker's job directory holds a tmp directory
    Then the retask worker's job directory and its tmp are mode 775
    When I retask the worker by instance name with "FOLLOW-UP-ONE"
    Then the exit code is 0
    And the worker's transcript holds "TASK-ONE" then "FOLLOW-UP-ONE"
    And the worker is still one session under its dispatch handle
    And the retask worker's job directory and its tmp are mode 775
    When I retask the worker by instance name with "FOLLOW-UP-TWO"
    Then the exit code is 0
    And the worker's transcript ends with "FOLLOW-UP-TWO"
    And the worker is still one session under its dispatch handle
