Feature: niwa cleanup on a stock Ubuntu host
  Ubuntu's default umask is 002 and every account has a group of its own, so
  Claude Code's job directories are writable by the person's own group.
  /etc/nsswitch.conf there names more sources than the local files. niwa
  removes a finished session whose group no other account is in, and keeps it
  when one of those sources can add a member.

  TestStockHostRemoval runs these scenarios in a container, since they read
  the host's own account files. The full suite reads features/ and never
  selects them.

  Background:
    Given a clean niwa environment
    And the process umask is 002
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
    Given the dispatch session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1" has exited

  @no-other-member
  Scenario: a finished session is removed
    When I clean up the dispatch instance from the workspace root with ""
    Then the error output does not contain "failed its check"
    And the exit code is 0
    And the dispatch instance no longer exists
    And the fake claude removed session "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1"

  @userdb-entry
  Scenario: a finished session is kept while /etc/userdb has an entry
    When I clean up the dispatch instance from the workspace root with ""
    Then the exit code is not 0
    And the error output contains "/etc/userdb has entries that can add members"
    And the error output contains "If no other account is in group alice, run chmod 700 "
    And the error output contains "nothing was removed"
    And the dispatch instance still exists
    And the fake claude removed no session
