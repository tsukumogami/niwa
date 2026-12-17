Feature: a person can give a session the right to pass an authority on without holding it
  niwa dispatch --pass-on gives the dispatched session the pass-on right: it
  may grant the named authority to the sessions it dispatches, while it
  holds nothing more itself. The right is stored as the pass_on member of the
  session's authority record. A worker that session dispatches with --grant
  records the authority with the source pass-on:dispatcher, which niwa holds
  only while the walk up the worker's lineage finds a dispatcher that still
  passes it on.

  Only a person at a terminal gives the right, at dispatch or in place, and
  only inside the grant ceiling and what the dispatcher holds itself: a
  dispatched session asking is refused with person-only, a caller niwa
  can't place with caller-unplaced, and a right past a bound with the
  ceiling's refusal or past-dispatcher, with nothing written or launched.

  The fake claude stands in for every worker, and no workflow engine is on
  PATH. Each check runs from a directory in no instance, so the answer comes
  from -C alone. The refusal scenarios use the copy-rule claude stub, so a
  kept dispatch can be bound to a caller key.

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
    When I run the dispatch "niwa dispatch hello-task --detach --pass-on merge-pr" at a terminal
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

  @critical @pass-on
  Scenario: a person gives a running coordinator the right in place and takes it away again
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    When I run "niwa authority change --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa --add-pass-on merge-pr" at a terminal
    Then the exit code is 0
    And the output contains "pass-on added merge-pr"
    And the first dispatch's root copy carries the pass-on right "merge-pr" and an empty grant
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {first-instance} --point merge-pr"
    Then the check is bound with an empty grant and point "merge-pr" decided by "person" with author exclusion "on" and a source ending in "needs merge-pr"
    Given a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I dispatch with "--grant merge-pr" from inside the first dispatch instance
    Then the exit code is 0
    When I run the check "niwa authority check --json --session bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb -C {instance} --point merge-pr"
    Then the check is bound with "merge-pr" granted from exactly "pass-on:dispatcher" and point "merge-pr" decided by "session"
    Given I note the last dispatch's authority record files
    When I run "niwa authority change --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa --remove-pass-on merge-pr" at a terminal
    Then the exit code is 0
    And the output contains "pass-on removed merge-pr"
    When I run the check "niwa authority check --json --session bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb -C {instance} --point merge-pr"
    Then the check is bound with an empty grant and point "merge-pr" decided by "person" with author exclusion "on" and a source ending in "needs merge-pr"
    And the last dispatch's authority record files are unchanged
    When I run "niwa authority change --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa --remove-pass-on merge-pr" at a terminal
    Then the exit code is 0
    And the output contains "no change"
    When I run the check "niwa authority check --json --session bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb -C {instance} --point merge-pr"
    Then the check is bound with an empty grant and point "merge-pr" decided by "person" with author exclusion "on" and a source ending in "needs merge-pr"
    And the last dispatch's authority record files are unchanged
    When I run the check "niwa authority show --json -C {first-instance}"
    Then the shown history is a person giving the pass-on right "merge-pr" and then taking it away

  @pass-on
  Scenario: a right only the coordinator's instance copy carries lets it pass nothing on
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    And the pass-on right "merge-pr" is written into the first dispatch's instance copy only
    And I remember the workspace before the next dispatch
    Given a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I dispatch with "--grant merge-pr" from inside the first dispatch instance
    Then the dispatch was refused at authority resolution with "authority merge-pr (requested by --grant) is wider than the dispatcher's grant: the dispatcher holds none (dispatch "

  @pass-on
  Scenario: a worker stops holding merge-pr once only the coordinator's instance copy carries the right
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run the dispatch "niwa dispatch hello-task --detach --pass-on merge-pr" at a terminal
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    Given a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I dispatch with "--grant merge-pr" from inside the first dispatch instance
    Then the exit code is 0
    Given the first dispatch's root copy loses its pass-on right
    When I run the check "niwa authority check --json --session bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb -C {instance} --point merge-pr"
    Then the check is bound with an empty grant and point "merge-pr" decided by "person" with author exclusion "on" and a source ending in "needs merge-pr"

  @pass-on
  Scenario: a worker whose dispatchers can't be walked doesn't hold a passed authority
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run the dispatch "niwa dispatch hello-task --detach --pass-on merge-pr" at a terminal
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    Given a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I dispatch with "--grant merge-pr" from inside the first dispatch instance
    Then the exit code is 0
    Given the last dispatch's lineage entry can't be read
    When I run the check "niwa authority check --json --session bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb -C {instance} --point merge-pr"
    Then the check is bound with an empty grant and point "merge-pr" decided by "person" with author exclusion "on" and a source ending in "needs merge-pr"

  @critical @pass-on
  Scenario: a dispatched session can't give the pass-on right, at dispatch or in place
    Given the copy-rule claude stub is on PATH
    When I dispatch with "--grant merge-pr" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch as "P"
    When I dispatch with "" from inside the instance of "P"
    Then the exit code is 0
    Given I keep the dispatch as "C"
    And the session of "P" holds caller key "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    And I note the authority records of "C"
    When I run the change "niwa authority change --session {C.session} --add-pass-on merge-pr" as the session of "P"
    Then the exit code is 1
    And the error output contains "person-only"
    And the noted authority records are unchanged and nothing was woken
    When I run the change "niwa authority change --session {C.session} --add merge-pr --add-pass-on merge-pr" as the session of "P"
    Then the exit code is 1
    And the error output contains "person-only"
    And the noted authority records are unchanged and nothing was woken
    Given the session of "C" holds caller key "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
    When I run the change "niwa authority change --session {C.session} --add-pass-on merge-pr" as the session of "C"
    Then the exit code is 1
    And the error output contains "self-change"
    And the noted authority records are unchanged and nothing was woken
    Given I remember the workspace before the next dispatch
    When I run the change "niwa dispatch hello-task --detach --pass-on merge-pr" as the session of "P"
    Then the dispatch was refused at authority resolution with "niwa: error: person-only: "
    Given I remember the workspace before the next dispatch
    When I run "niwa dispatch hello-task --detach --pass-on merge-pr" from workspace root
    Then the dispatch was refused at authority resolution with "niwa: error: caller-unplaced: "

  @pass-on
  Scenario: the dispatcher takes the right away from its child, and a person gives it
    Given the copy-rule claude stub is on PATH
    When I dispatch with "--grant merge-pr" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch as "P"
    When I dispatch with "" from inside the instance of "P"
    Then the exit code is 0
    Given I keep the dispatch as "C"
    And the session of "P" holds caller key "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    When I run the change "niwa authority change --session {C.session} --add-pass-on merge-pr" naming kept dispatches at a terminal
    Then the exit code is 0
    And the output contains "pass-on added merge-pr"
    When I run the change "niwa authority change --session {C.session} --remove-pass-on merge-pr" as the session of "P"
    Then the exit code is 0
    And the output contains "pass-on removed merge-pr"

  @pass-on
  Scenario: a person's right past the ceiling or past what the dispatcher holds is refused
    Given the copy-rule claude stub is on PATH
    And the niwa machine config global table holds 'authority_ceiling = ["merge-pr", "close-issue"]'
    When I dispatch with "--grant merge-pr" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch as "P"
    When I dispatch with "" from inside the instance of "P"
    Then the exit code is 0
    Given I keep the dispatch as "C"
    And I note the authority records of "C"
    When I run the change "niwa authority change --session {C.session} --add-pass-on cut-release" naming kept dispatches at a terminal
    Then the exit code is 1
    And the error output contains "past-ceiling"
    And the error output contains "the right to pass on cut-release is outside the grant ceiling (merge-pr, close-issue, from machine)"
    And the noted authority records are unchanged and nothing was woken
    When I run the change "niwa authority change --session {C.session} --add-pass-on close-issue" naming kept dispatches at a terminal
    Then the exit code is 1
    And the error output contains "past-dispatcher"
    And the error output contains "the right to pass on close-issue is past what" naming kept dispatches
    And the error output contains "{P.session}" naming kept dispatches
    And the noted authority records are unchanged and nothing was woken
    When I run the change "niwa authority change --session {C.session} --add-pass-on close-issue,cut-release" naming kept dispatches at a terminal
    Then the exit code is 1
    And the error output contains "past-ceiling"
    And the noted authority records are unchanged and nothing was woken
    Given I remember the workspace before the next dispatch
    When I run the dispatch "niwa dispatch hello-task --detach --pass-on cut-release" at a terminal
    Then the dispatch was refused at authority resolution with "authority cut-release (requested by --pass-on) is outside the grant ceiling: the grant ceiling is merge-pr, close-issue from machine"

  @pass-on
  Scenario: the right is one hop: a carrier that doesn't hold merge-pr can't have it passed to its child
    Given the copy-rule claude stub is on PATH
    When I run the dispatch "niwa dispatch hello-task --detach --pass-on merge-pr" at a terminal
    Then the exit code is 0
    Given I keep the dispatch as "K"
    When I dispatch with "" from inside the instance of "K"
    Then the exit code is 0
    Given I keep the dispatch as "W"
    And I note the authority records of "W"
    When I run the change "niwa authority change --session {W.session} --add-pass-on merge-pr" naming kept dispatches at a terminal
    Then the exit code is 1
    And the error output contains "past-dispatcher"
    And the error output contains "holds (none)"
    And the noted authority records are unchanged and nothing was woken

  @critical @pass-on
  Scenario: check and show say what a carrier may pass on, and a worker's held-now line follows the carrier's right
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run the dispatch "niwa dispatch hello-task --detach --pass-on merge-pr" at a terminal
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {first-instance} --point merge-pr"
    Then the check is bound with an empty grant and point "merge-pr" decided by "person" with author exclusion "on" and a source ending in "needs merge-pr"
    And the check may pass on exactly "merge-pr" with point "merge-pr" marked
    When I run the check "niwa authority check --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {first-instance} --point merge-pr"
    Then the exit code is 0
    And the output contains "point merge-pr: may pass merge-pr on to the sessions it dispatches, and doesn't hold it"
    When I run the check "niwa authority show -C {first-instance}"
    Then the exit code is 0
    And the output contains "grant: none"
    And the output contains "May pass on: merge-pr"
    Given a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I dispatch with "--grant merge-pr" from inside the first dispatch instance
    Then the exit code is 0
    When I run the check "niwa authority show -C {instance}"
    Then the exit code is 0
    And the output contains "held now: merge-pr (pass-on dispatcher)"
    And the output does not contain "May pass on"
    Given the first dispatch's root copy loses its pass-on right
    When I run the check "niwa authority show -C {instance}"
    Then the exit code is 0
    And the output contains "held now: none"
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {first-instance} --point merge-pr"
    Then the check may pass on nothing and marks no point
    When I run the check "niwa authority show -C {first-instance}"
    Then the exit code is 0
    And the output does not contain "May pass on"
