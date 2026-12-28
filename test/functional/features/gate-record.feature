Feature: niwa gate record shows a session's guarded steps beside the check's answers
  The hook records every guarded step it decides, the ones that pass
  included, and niwa authority check records each answer it gives. One
  command shows both for a session. No entry holds the command's own text.

  @critical
  Scenario: a merge that passed, one that was refused and the answer before them are shown together
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    When I run the check "niwa authority check --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance} --point merge-pr"
    Then the exit code is 0
    When the gate hook decides "gh pr merge 4242" for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    Then the output contains '"verdict":"none"'
    When the gate hook decides "gh issue close 4242" for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    Then the output contains '"verdict":"deny"'
    When the gate hook decides "ls" for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    Then the output contains '"verdict":"none"'
    When I run "niwa gate record --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" from the workspace root
    Then the exit code is 0
    And the gate record shows, in this order:
      | answered for this session: bound, autonomous; holds merge-pr       |
      | pr-merge passed the gate holds merge-pr                            |
      | issue-close denied holds merge-pr; needs close-issue (issue-close) |
    And the output contains "The record can have gaps"
    And the output leaves out "4242"
