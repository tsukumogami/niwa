Feature: the session watcher's folders never come from the command that starts it
  One session watcher serves the account, and any niwa command may start or
  replace it. A program that runs niwa with folders of its own and the
  account's HOME leaves the account's watcher as it is, and says once what a
  person would run if those folders are where the account really keeps them.
  Recording them replaces the running watcher.

  @critical
  Scenario: a command with folders of its own leaves an older watcher running, and the account's next command replaces it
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
    Given a fake claude for dispatch with session "f3f3f3f3-0000-4000-8000-000000000006"
    And the niwa on PATH is release "0.70.0"
    When I run "niwa dispatch folders --detach" from the workspace root
    Then the exit code is 0
    And exactly 1 session watcher is running
    And the session watcher was given none of the temporary folders
    And the running session watcher is remembered
    Given the niwa on PATH is release "0.71.0"
    And commands run with temporary folders of their own
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the error output has exactly 1 line containing "but it wasn't replaced"
    And the error output has exactly 1 line containing "niwa observe folders set"
    And the remembered session watcher is still running
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the error output does not contain "session watcher"
    Given commands run with the account's folders
    When I run "niwa list" from the workspace root
    Then the exit code is 0
    And the error output has exactly 1 line containing "niwa: replaced the session watcher from niwa 0.70.0 with niwa 0.71.0"
    And exactly 1 session watcher is running
    And the remembered session watcher has ended
    And the session watcher was given none of the temporary folders
    And the running session watcher is remembered
    Given commands run with temporary folders of their own
    When I run "niwa observe folders set" at a terminal
    Then the exit code is 0
    And the output contains "Replaced the running session watcher"
    And exactly 1 session watcher is running
    And the remembered session watcher has ended
    And the session watcher works in the temporary folders
