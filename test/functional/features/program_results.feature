Feature: session commands print one versioned document under --json
  A program that drives niwa passes --json and reads one JSON document from
  standard output: the command's own kind when it succeeds and
  niwa.refusal/v1 when it refuses (docs/guides/program-results.md). These
  scenarios run the compiled binary for niwa stop, niwa cleanup, niwa
  workspace list, niwa workspace check and niwa sessions, and for --json on
  niwa dispatch, niwa retask and niwa resume. Without --json, dispatch,
  retask and resume print what they printed before the flag existed, so the
  flagless refusals are checked against the golden files the unit tests pin.

  The worker scenarios run against the copy-rule stub of Claude Code
  (internal/testutil/claudestub), which logs every claude call and lists a
  dispatched worker as live and idle until it is stopped. The resume
  scenario uses the dispatch steps' fake claude, as the existing resume
  scenario does.

  @critical
  Scenario: dispatch --json names the worker, and stop and cleanup report what they did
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
    When I dispatch the retask worker with "niwa dispatch --detach --json TASK-ONE"
    Then the output is one JSON document of kind "niwa.dispatch/v1"
    And the document names the worker
    When I run "niwa stop {instance} --json" on the worker under a pty
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.stop/v1"
    And the JSON field "session.session_id" is the worker's session id
    And the JSON field "prior_state" is "idle"
    And the JSON field "stop_issued" is true
    And the claude stub has recorded exactly 1 stop call for the worker
    When I run "niwa stop {short-id} --json" on the worker under a pty
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.stop/v1"
    And the JSON field "prior_state" is "stopped"
    And the JSON field "stop_issued" is false
    And the claude stub has recorded exactly 1 stop call for the worker
    And the worker's instance directory and session record exist
    And the claude stub still lists the worker
    When I run "niwa cleanup {session-id} --json" on the worker at a terminal
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.cleanup/v1"
    And the JSON field "session.session_id" is the worker's session id
    And the cleanup records are:
      | name           | outcome |
      | agent-entry    | removed |
      | instance       | removed |
      | session-record | removed |
      | launch-record  | kept    |
      | lineage        | kept    |
      | authority      | kept    |
      | transcript     | kept    |
    And the worker's instance directory and session record are gone
    And the claude stub no longer lists the worker

  @critical
  Scenario: niwa stop refuses a target that names no session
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
    When I run "niwa stop rs+other-89abcdef --json" on the worker
    Then the exit code is 1
    And the refusal reason is "unknown-target"
    And the JSON field "request.target" is "rs+other-89abcdef"
    And the claude stub has recorded exactly 0 stop calls for the worker

  # The suite's ancestry walk stops at its own process, so a command run with no
  # terminal reads as a desktop app's or a scheduled job's: no agent detected.
  @critical
  Scenario: niwa stop and niwa cleanup act for the person with no terminal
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
    When I run "niwa stop {instance} --json" on the worker with no terminal
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.stop/v1"
    And the claude stub has recorded exactly 1 stop call for the worker
    And the unattended log names the worker for "stop"
    When I run "niwa cleanup {instance} --discard-unpushed --json" on the worker with no terminal
    Then the exit code is 1
    And the refusal reason is "no-terminal"
    And the worker's instance directory and session record exist
    And the unattended log names the worker for "stop"
    When I run "niwa cleanup {instance} --json" on the worker with no terminal
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.cleanup/v1"
    And the worker's instance directory and session record are gone
    And the unattended log names the worker for "stop, cleanup"

  # Codex's thread variable is a sign of an agent niwa can't place, so the
  # caller isn't taken for the person.
  @critical
  Scenario: niwa stop refuses a caller with a sign of an agent, before any stop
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
    Given I set env "CODEX_THREAD_ID" to "made-up-thread"
    When I run "niwa stop {instance} --json" on the worker with no terminal
    Then the exit code is 1
    And the refusal reason is "caller-unplaced"
    And the claude stub has recorded exactly 0 stop calls for the worker

  # Cleanup places its caller as stop does, and refuses one with a sign of an
  # agent niwa can't place before it looks at the instance, so nothing is
  # removed.
  @critical
  Scenario: niwa cleanup refuses a caller with a sign of an agent, before anything is removed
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
    Then the worker's instance directory and session record exist
    Given I set env "CODEX_THREAD_ID" to "made-up-thread"
    When I run "niwa cleanup {instance} --json" on the worker with no terminal
    Then the exit code is 1
    And the refusal reason is "caller-unplaced"
    And the worker's instance directory and session record exist
    And the claude stub has recorded no rm call

  # Every check runs before the first removal, so a cleanup that removed
  # anything before it saw the worker running fails here.
  @critical
  Scenario: niwa cleanup refuses a running session and removes nothing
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
    Then the worker's instance directory and session record exist
    When I run "niwa cleanup {instance} --json" on the worker at a terminal
    Then the exit code is 1
    And the refusal reason is "session-running"
    And the worker's instance directory and session record exist
    And the claude stub still lists the worker
    And the claude stub has recorded no rm call
    And the claude stub has recorded exactly 0 stop calls for the worker

  @critical
  Scenario: niwa retask --json prints the retask document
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
    When I run "niwa retask --json {instance} FOLLOW-UP-ONE" on the worker
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.retask/v1"
    And the JSON field "session.session_id" is the worker's session id
    And the JSON field "session.instance_name" is the worker's instance name
    And the JSON field "stopped_first" is a boolean
    And the worker's transcript holds "TASK-ONE" then "FOLLOW-UP-ONE"

  @critical
  Scenario: niwa resume --json prints the resume document
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd"
    When I run "niwa dispatch resume-me --detach" from the workspace root
    Then the exit code is 0
    When the dispatch session "cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd" has exited
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And no dispatch instance remains
    Given the Claude transcript of the dispatch session "cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd" is kept
    When I run "niwa resume --json cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd" from the workspace root
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.resume/v1"
    And the JSON field "session.session_id" is "cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd"
    And the JSON field "restored" is true
    And the dispatch instance still exists

  @critical
  Scenario: niwa dispatch --json without --detach refuses and creates nothing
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
    When I run "niwa dispatch --json TASK-NOPE" from the workspace root
    Then the exit code is 1
    And the refusal reason is "detach-required"
    And no dispatch instance remains

  @critical
  Scenario: dispatch, retask and resume refusals without --json keep their wording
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
    When I run "niwa dispatch --bogus TASK-TWO" from the workspace root
    Then the run matches the golden file "dispatch_flagless/usage_unknown_flag.golden"
    And the output is empty
    And the exit code is 1
    When I run "niwa retask rs+other-89abcdef FOLLOW-UP-ONE" from the workspace root
    Then the run matches the golden file "retask_flagless/unknown-target.golden"
    And the output is empty
    And the exit code is 1
    When I run "niwa resume rs+other-89abcdef" from the workspace root
    Then the run matches the golden file "resume_flagless/unknown-target.golden"
    And the output is empty
    And the exit code is 1

  @critical
  Scenario: niwa workspace list --json lists a stale entry with its state
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a registered workspace "gone" whose folder has been deleted
    When I run "niwa workspace list --json" on the workspace root
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.workspace.list/v1"
    And the workspace list row "myws" has state "ok"
    And the workspace list row "gone" has state "root-missing"

  @critical
  Scenario: niwa workspace check --json checks a folder
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa workspace check --json {root}" on the workspace root
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.workspace.check/v1"
    And the JSON field "folder" is the workspace root's real path
    And the JSON field "root" is the workspace root's real path
    When I run "niwa workspace check --json {root}/no-such-folder" on the workspace root
    Then the exit code is 1
    And the refusal reason is "folder-missing"

  @critical
  Scenario: niwa sessions --json lists each session once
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
    When I run "niwa dispatch --detach --name alpha TASK-ALPHA" from the workspace root
    Then the exit code is 0
    When I run "niwa dispatch --detach --name beta TASK-BETA" from the workspace root
    Then the exit code is 0
    When I run "niwa sessions --json" on the workspace root
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.session.list/v1"
    And the session listing holds each of the workspace's 2 session records exactly once
