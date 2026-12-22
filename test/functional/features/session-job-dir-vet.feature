Feature: niwa vets a session's job directory before every claude rm
  claude rm takes a session id, and Claude Code deletes the session's job
  directory under ~/.claude/jobs by its own means, which niwa can't see. So
  right before each claude rm niwa vets that directory: the jobs root and the
  job directory must be real directories the person owns, with no group or
  other write permission, on one device, with no link on the way from the
  home directory, and nothing under the job directory may be anything but a
  regular file or a directory. A failure stops destroy with the path named,
  and no claude rm runs. Destroy vets every session it will remove before its
  first removal step.

  The reap runs no claude rm. A session Claude Code still lists, stopped or
  running, still exists, so the reap keeps its instance whatever its job
  directory holds, removes no session and touches nothing a link points at.

  These scenarios wrap the dispatch steps' fake claude: the wrapper logs every
  call with the directory it ran from, and lists a session whose job entry has
  no state record, which liveness reads as gone. A link's target lives outside
  the scenario's sandbox and is compared file by file after the run.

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
    Given I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake claude for dispatch with session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1"
    And the fake claude is wrapped
    When I run "niwa dispatch vet-me --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    Given an outside directory holds a marker
    And the claude call log is cleared

  @critical
  Scenario: niwa reap keeps a clean unit whose listed session's job directory is a link
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the job directory of session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is a link to the outside directory
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "the job directory f1f1f1f1 is a symlink"
    And the fake claude removed no session
    And the outside directory is unchanged

  Scenario: niwa reap keeps a clean unit whose jobs root is a link
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the jobs root is a link to the outside directory
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    # The kept line is cut at 200 characters. The fault and the path come
    # first, so they survive the cut; under a long temporary home the way
    # out after them doesn't, so the scenario checks only the lead.
    And the error output contains "Claude Code's jobs directory "
    And the error output contains "/.claude/jobs is a symlink; fix it"
    And the fake claude removed no session
    And the outside directory is unchanged

  Scenario: niwa reap keeps a clean unit whose config directory is a link
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the config directory is a link to the outside directory
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "Claude session f1f1f1f1 still exists"
    And the fake claude removed no session
    And the outside directory is unchanged

  Scenario: niwa reap keeps a clean unit whose CLAUDE_CONFIG_DIR is a link
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And CLAUDE_CONFIG_DIR is a link to the outside directory
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "Claude session f1f1f1f1 still exists"
    And the fake claude removed no session
    And the outside directory is unchanged

  Scenario: niwa reap keeps a clean unit whose listed session's job directory is group writable
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the job directory of session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is group writable
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "Claude session f1f1f1f1 still exists"
    And the fake claude removed no session

  Scenario: niwa reap keeps a clean unit whose listed session's job directory is on another device
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the job directory of session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is on another device
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "another filesystem at"
    And the fake claude removed no session

  Scenario: niwa reap keeps a clean unit whose listed session's job directory another uid owns
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the job directory of session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is owned by another uid
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "Claude session f1f1f1f1 still exists"
    And the fake claude removed no session

  @critical
  Scenario: niwa reap removes a unit whose deleted session the listing doesn't hold, with no claude rm
    When the dispatch session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is deleted from the Agent View
    And I run niwa reap from the workspace root
    Then the exit code is 0
    And no dispatch instance remains
    And the fake claude removed no session
    And no claude call carries an override flag or runs in the workspace

  Scenario: niwa reap keeps a unit whose listed session has no job directory
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is listed with no job directory
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "Claude session f1f1f1f1 still exists"
    And the fake claude removed no session

  @critical
  Scenario: niwa reap keeps a clean unit whose listed session holds a link to a directory outside
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has an inner link to the outside directory
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "Claude session f1f1f1f1 still exists"
    And the fake claude removed no session
    And the wrapped fake claude ran no claude rm
    And the outside directory is unchanged

  Scenario: niwa reap keeps a clean unit whose listed session holds a named pipe
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has an inner named pipe
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "Claude session f1f1f1f1 still exists"
    And the fake claude removed no session

  @critical
  Scenario: niwa reap keeps a clean unit whose stopped session Claude Code still lists, with no claude rm
    Given the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has an inner regular file
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And the dispatch instance still exists
    And the error output contains "niwa: kept"
    And the error output contains "Claude session f1f1f1f1 still exists: Claude Code lists it, stopped"
    And the fake claude removed no session
    And the wrapped fake claude ran no claude rm
    And no claude call carries an override flag or runs in the workspace

  @critical
  Scenario: niwa destroy stops when a session it would remove holds a link to a directory outside
    Given the dispatch session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has exited
    And the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has an inner link to the outside directory
    When I destroy the dispatch instance from the workspace root with "--force"
    Then the exit code is not 0
    And the error output contains "nothing was destroyed"
    And the error output contains "scratch/out"
    And the dispatch instance still exists
    And the fake claude removed no session
    And the outside directory is unchanged
    And no claude call carries an override flag or runs in the workspace

  @critical
  Scenario: niwa destroy keeps a session whose job directory holds an unpushed commit, and --force lists it
    Given the dispatch session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has exited
    And the job directory of session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" holds a clone of repo "tools/myapp" with an unpushed commit on branch "never-pushed"
    When I destroy the dispatch instance from the workspace root with ""
    Then the exit code is not 0
    And the error output contains "nothing was destroyed"
    And the error output contains "session f1f1f1f1's job directory"
    And the error output contains "never-pushed"
    And the dispatch instance still exists
    And the fake claude removed no session
    And the job directory of session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" still holds branch "never-pushed"
    When I destroy the dispatch instance from the workspace root with "--force"
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the error output contains "waived repository check: session f1f1f1f1's job directory"
    And the error output contains "never-pushed"
    And the removal record of the dispatch instance lists the waived items printed

  @critical
  Scenario: niwa cleanup keeps a session whose job directory holds an unpushed commit, and --discard-unpushed lists it
    Given the dispatch session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has exited
    And the job directory of session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" holds a clone of repo "tools/myapp" with an unpushed commit on branch "never-pushed"
    When I clean up the dispatch instance from the workspace root with ""
    Then the exit code is not 0
    And the error output contains "nothing was removed"
    And the error output contains "session f1f1f1f1's job directory"
    And the error output contains "never-pushed"
    And the dispatch instance still exists
    And the fake claude removed no session
    And the job directory of session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" still holds branch "never-pushed"
    When I clean up the dispatch instance from the workspace root with "--discard-unpushed"
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the error output contains "waived repository check: session f1f1f1f1's job directory"
    And the error output contains "never-pushed"
    And the removal record of the dispatch instance lists the waived items printed

  @critical
  Scenario: niwa cleanup removes a session that left a link and a pipe, which niwa destroy lists
    Given the dispatch session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has exited
    And the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" left a link to the outside directory and a named pipe in its tmp directory
    When I destroy the dispatch instance from the workspace root with "--force"
    Then the exit code is not 0
    And the error output contains "nothing was destroyed"
    And the error output contains "tmp/out"
    And the error output contains "tmp/pipe"
    And the error output contains "niwa cleanup f1f1f1f1"
    And the fake claude removed no session
    When I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And the dispatch instance no longer exists
    And the fake claude removed session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1"
    And the outside directory is unchanged

  @critical
  Scenario: niwa destroy stops on a group-writable job directory and names the fix
    Given the dispatch session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has exited
    And the job directory of session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is group writable
    When I destroy the dispatch instance from the workspace root with "--force"
    Then the exit code is not 0
    And the error output contains "nothing was destroyed"
    And the error output contains "is writable by group or others"
    And the error output contains "chmod go-w "
    And the error output contains "jobs/f1f1f1f1 (not recursive) and run this again"
    And the dispatch instance still exists
    And the fake claude removed no session

  Scenario: niwa reap runs no hook the instance's Claude settings declare
    Given the dispatch instance declares a marker hook on every event
    And the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" is gone but still listed
    And the session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has an inner regular file
    When I run niwa reap from the workspace root
    Then the exit code is 0
    And no hook marker was written

  Scenario: niwa destroy runs no hook the instance's Claude settings declare
    Given the dispatch instance declares a marker hook on every event
    And the dispatch session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has exited
    When I destroy the dispatch instance from the workspace root with "--force"
    Then the exit code is 0
    And no dispatch instance remains
    And the fake claude removed session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1"
    And no hook marker was written
    And no claude call carries an override flag or runs in the workspace
