Feature: a dispatcher changes its own child's authority within what it holds
  A dispatched session its caller key identifies adds an authority it holds
  to a session it dispatched, and the child's next check and its next
  dispatch read it. A session changing itself or a session it didn't
  dispatch, and any change past the ceiling, past what the changer holds or
  past what the target's dispatcher holds, is refused with nothing written
  and nothing woken.

  The workspace runs at supervised under a ceiling of all three authorities.
  P is dispatched from the workspace root holding merge-pr and close-issue;
  C, G and the grandchild D are dispatched from inside their parent's
  instance, so each record names its parent dispatch. Q is a second root
  dispatch and S its child.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with authority fixture "r8a"
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given the copy-rule claude stub is on PATH
    When I dispatch with "--grant merge-pr,close-issue" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch as "P"
    When I dispatch with "--grant merge-pr" from inside the instance of "P"
    Then the exit code is 0
    Given I keep the dispatch as "C"
    And the session of "P" holds caller key "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

  @critical
  Scenario: a dispatcher adds an authority it holds to its child, and the check reads it
    When I run the change "niwa authority change --session {C.session} --add close-issue" as the session of "P"
    Then the exit code is 0
    And the output contains "added close-issue"
    And the last change to "C" was made by the session of "P" adding "close-issue"
    When I run "niwa authority check --session {C.session} -C {C.path} --point close-issue" with kept instance paths
    Then the exit code is 0
    And the output contains "close-issue (dispatch)"

  Scenario: every refused change writes nothing and wakes nothing
    Given I note the authority records of "C"
    When I run the change "niwa authority change --session {C.session} --add cut-release" as the session of "P"
    Then the exit code is 1
    And the error output contains "past-changer"
    And the noted authority records are unchanged and nothing was woken
    When I run the change "niwa authority change --session {C.session} --add cut-release" naming kept dispatches at a terminal
    Then the exit code is 1
    And the error output contains "past-dispatcher"
    And the error output contains "{P.session}" naming kept dispatches
    And the noted authority records are unchanged and nothing was woken
    When I run the change "niwa authority change --session {C.session} --level autonomous" as the session of "P"
    Then the exit code is 1
    And the error output contains "past-ceiling"
    And the error output contains "level ceiling (supervised, from workspace)"
    And the noted authority records are unchanged and nothing was woken
    When I run the change "niwa authority change --session {C.session} --level autonomous" naming kept dispatches at a terminal
    Then the exit code is 1
    And the error output contains "past-ceiling"
    And the noted authority records are unchanged and nothing was woken
    Given the session of "C" holds caller key "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
    When I run the change "niwa authority change --session {C.session} --remove merge-pr" as the session of "C"
    Then the exit code is 1
    And the error output contains "self-change"
    And the noted authority records are unchanged and nothing was woken
    When I dispatch with "" from inside the instance of "C"
    Then the exit code is 0
    Given I keep the dispatch as "D"
    And I note the authority records of "D"
    When I run the change "niwa authority change --session {D.session} --add close-issue" as the session of "P"
    Then the exit code is 1
    And the error output contains "not-dispatcher"
    And the noted authority records are unchanged and nothing was woken
    When I dispatch with "--grant merge-pr" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch as "Q"
    When I dispatch with "--grant merge-pr" from inside the instance of "Q"
    Then the exit code is 0
    Given I keep the dispatch as "S"
    And I note the authority records of "S"
    When I run the change "niwa authority change --session {S.session} --add merge-pr" as the session of "P"
    Then the exit code is 1
    And the error output contains "not-dispatcher"
    And the noted authority records are unchanged and nothing was woken

  Scenario: a grantless child dispatches with merge-pr once its dispatcher gives it merge-pr
    When I dispatch with "" from inside the instance of "P"
    Then the exit code is 0
    Given I keep the dispatch as "G"
    When I dispatch with "--grant merge-pr" from inside the instance of "G"
    Then the exit code is 1
    And the error output contains "wider than the dispatcher's grant"
    When I run the change "niwa authority change --session {G.session} --add merge-pr" as the session of "P"
    Then the exit code is 0
    And the output contains "added merge-pr"
    When I dispatch with "--grant merge-pr" from inside the instance of "G"
    Then the exit code is 0
