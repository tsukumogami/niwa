Feature: a person can give a session the right to pass an authority on without holding it
  niwa dispatch --pass-on gives the dispatched session the pass-on right: it
  may grant the named authority to the sessions it dispatches, while it
  holds nothing more itself. The right is stored as the pass_on member of the
  session's authority record. A worker that session dispatches with --grant
  records the authority with the source pass-on:dispatcher, which niwa holds
  only while the walk up the worker's lineage finds a dispatcher that still
  passes it on.

  The fake claude stands in for every worker, and no workflow engine is on
  PATH. Each check runs from a directory in no instance, so the answer comes
  from -C alone.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And no workflow engine is on PATH
    And a config repo "ws" exists with authority fixture "coordinator-lands"
    When I run niwa init from config repo "ws"
    Then the exit code is 0

  @critical @pass-on
  Scenario: a worker dispatched by a pass-on coordinator holds merge-pr while the coordinator doesn't
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --pass-on merge-pr" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    Then the first dispatch's root copy carries the pass-on right "merge-pr" and an empty grant
    Given a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I dispatch with "--grant merge-pr" from inside the first dispatch instance
    Then the exit code is 0
    When I run the check "niwa authority check --json --session bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb -C {instance} --point merge-pr"
    Then the check is bound with "merge-pr" granted from exactly "pass-on:dispatcher" and point "merge-pr" decided by "session"
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {first-instance} --point merge-pr"
    Then the check is bound with an empty grant and point "merge-pr" decided by "person" with author exclusion "on" and a source ending in "needs merge-pr"

  @pass-on
  Scenario: a coordinator dispatched without the right still can't grant merge-pr
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    And I remember the workspace before the next dispatch
    When I dispatch with "--grant merge-pr" from inside the first dispatch instance
    Then the dispatch was refused at authority resolution with "authority merge-pr (requested by --grant) is wider than the dispatcher's grant: the dispatcher holds none (dispatch "

  @pass-on
  Scenario: a session given plain --grant merge-pr holds it from dispatch as before
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance} --point merge-pr"
    Then the check is bound with "merge-pr" granted from exactly "dispatch" and point "merge-pr" decided by "session"
