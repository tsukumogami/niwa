Feature: niwa cleanup finishes a job directory whose agent entry is gone
  A removal that breaks off can drop a session's agent entry and leave its job
  directory. The next cleanup judges that directory by the same rule as any
  other: it removes it, or keeps it and names it. It never reports success
  while the directory is still there.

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
    And a fake claude for dispatch with session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2"
    When I run "niwa dispatch leftover --detach" from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file

  @critical @job-dir-left
  Scenario: niwa cleanup removes the job directory an earlier removal left
    Given a file "tmp/scratch/out.log" is written in the job directory of session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2"
    And the agent entry of session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" is gone and its job directory is left
    When I clean up the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And the job directory of session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" no longer exists
    And the dispatch instance no longer exists

  @critical @job-dir-left
  Scenario: niwa cleanup keeps a left job directory that holds an unpushed commit
    Given the job directory of session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" holds a clone of repo "tools/myapp" with an unpushed commit on branch "never-pushed"
    And the agent entry of session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" is gone and its job directory is left
    When I clean up the dispatch instance from the workspace root with ""
    Then the exit code is not 0
    And the error output contains ".claude/jobs/e2e2e2e2"
    And the error output contains "never-pushed"
    And the dispatch instance still exists
    And the job directory of session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" still holds branch "never-pushed"
