Feature: Ephemeral per-session instances: provision, keep-while-resumable, and delete-only reaping
  End-to-end scenarios for the "one Claude Code session == one ephemeral niwa
  instance" workflow using a local bare-repo server as a fake remote. No GitHub
  access required.

  niwa init (from a config repo) opts the workspace root into ephemeral-session
  mode by default. A dispatched background session fires the workspace-root
  SessionStart hook, which niwa routes to `niwa instance from-hook`: it
  provisions a dedicated instance, records a session->instance mapping, and
  injects context.

  Teardown is delete-only and reaper-driven. SessionEnd is NOT a teardown
  trigger (it fires on idle-suspend, not uniquely on delete), so the instance
  survives task completion, idle, and suspension. `niwa reap` reclaims an
  instance only once its session's job entry is gone -- the proxy for the
  developer deleting the session from the Agent View.

  The SessionStart guard and the reaper read the session's Claude Code job
  state from ~/.claude/jobs/<session-id>/state.json. The functional sandbox
  points HOME into a per-scenario directory, so the job-state fixture is
  hermetic and never touches the developer's real ~/.claude.

  Design: docs/designs/current/DESIGN-ephemeral-session-instances.md

  # --- A finished/idle session keeps its instance ---
  # A dispatched background session (template "bg") passes the SessionStart
  # guard, so niwa provisions "myws-<session-prefix>" and writes the mapping.
  # SessionEnd is a no-op -- it does NOT reclaim the instance -- and `niwa reap`
  # spares the instance while its job entry is still present (the session is
  # idle-but-resumable). This is the regression guard for the reaped-on-
  # completion / reaped-on-idle bug.

  @critical
  Scenario: SessionEnd and reap keep a still-resumable session's instance
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a background job state exists for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I pipe a SessionStart hook for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    Then the exit code is 0
    And the instance "myws-aaaaaaaa-aaa" exists
    And the session mapping exists for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I pipe a SessionEnd hook for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    Then the exit code is 0
    And the instance "myws-aaaaaaaa-aaa" exists
    And the session mapping exists for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the instance "myws-aaaaaaaa-aaa" exists
    And the session mapping exists for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

  # --- A session's second start leaves its instance alone ---
  # The same session starts again at the workspace root (a resume does) while a
  # create would fail, since the config now names a repository that can't be
  # cloned. The hook makes nothing, so there is no failure to clean up after:
  # the uncommitted file stays and the session is told where its instance is.
  # The last start is a new session's: its failed create leaves nothing behind.

  @critical
  Scenario: a session's second start keeps its instance and the uncommitted work in it
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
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
    Given a background job state exists for session "17151715-1715-4715-8715-171517151715"
    When I pipe a SessionStart hook for session "17151715-1715-4715-8715-171517151715"
    Then the exit code is 0
    And the instance "myws-17151715-171" exists
    When I write "uncommitted work" to file "work.txt" in repo "tools/myapp" of instance "myws-17151715-171"
    And the config repo "myws" is force-pushed to:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.broken]
      url = "file:///nonexistent/does-not-exist.git"
      group = "tools"
      """
    And I pipe a SessionStart hook for session "17151715-1715-4715-8715-171517151715"
    Then the exit code is 0
    And the output contains "myws-17151715-171"
    And the file "tools/myapp/work.txt" in instance "myws-17151715-171" contains "uncommitted work"
    Given a background job state exists for session "27152715-2715-4715-8715-271527152715"
    When I pipe a SessionStart hook for session "27152715-2715-4715-8715-271527152715"
    Then the exit code is not 0
    And the instance "myws-27152715-271" does not exist

  # --- Reaper reclaims an instance whose session was deleted ---
  # The session is provisioned, then deleted from the Agent View (its job entry
  # disappears). The instance and mapping linger until `niwa reap` runs, which
  # finds the gone job entry by the liveness rule and reclaims the orphan.

  @critical
  Scenario: niwa reap reclaims an ephemeral instance whose session was deleted
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a background job state exists for session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I pipe a SessionStart hook for session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    Then the exit code is 0
    And the instance "myws-bbbbbbbb-bbb" exists
    When the session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb" is deleted from the Agent View
    And a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the instance "myws-bbbbbbbb-bbb" does not exist
    And the session mapping does not exist for session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

  @critical
  Scenario: niwa reap keeps a deleted session's instance its keep record holds and lists it as held
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a background job state exists for session "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1"
    When I pipe a SessionStart hook for session "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1"
    Then the exit code is 0
    And the instance "myws-c1c1c1c1-c1c" exists
    Given a background job state exists for session "c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2"
    When I pipe a SessionStart hook for session "c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2"
    Then the exit code is 0
    And the instance "myws-c2c2c2c2-c2c" exists
    Given instance "myws-c1c1c1c1-c1c" carries a keep record written "1h" ago with members:
      """
      {"owner": "dana", "reason": "benchmark results", "protects": ["instance"]}
      """
    When the session "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1" is deleted from the Agent View
    And the session "c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2" is deleted from the Agent View
    And a fake claude for dispatch with session "c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2"
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And the instance "myws-c1c1c1c1-c1c" exists
    And the instance "myws-c2c2c2c2-c2c" does not exist
    And the error output contains "held by keep record (owner dana): benchmark results"
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the output contains "held by keep record (owner dana): benchmark results"
