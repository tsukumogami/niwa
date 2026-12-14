@koto-integration
Feature: the over-command guide's takeover example answers from a real koto
  docs/guides/over-command.md carries an over command that answers the
  takeover key: over once every koto session of the predecessor's unit is
  anchored outside its instance and nothing unique is left there, not over
  while a takeover is in progress, and unknown with "no takeover found" for
  a unit with no koto run. These scenarios read the guide's command and its
  [session.over] table and run them the way niwa runs an over command,
  against two real instances and a real koto, never a stub. koto keeps its
  store under the scenario's sandbox.

  The default functional run leaves them out; run them with
  make test-functional-koto-integration.

  Background:
    Given a clean niwa environment
    And a real koto binary is available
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
    When I run "niwa create --name pred" from workspace root
    Then the exit code is 0
    When I run "niwa create --name succ" from workspace root
    Then the exit code is 0

  Scenario: a rebind from the successor's own checkout lands the takeover
    Given agent session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1" runs koto workflow "work" in repo "tools/myapp" of instance "myws+pred"
    When I run the guide's takeover example for instance "myws+pred" with session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
    Then the takeover example exits other than 0
    And the takeover example's reason contains "koto session work is still anchored in the instance"
    When agent session "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2" rebinds koto workflow "work" to repo "tools/myapp" of instance "myws+succ"
    And I run the guide's takeover example for instance "myws+pred" with session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
    Then the takeover example exits 0
    And the takeover example's reason is "takeover landed: every koto run moved out of the instance and nothing unpushed is left there"

  Scenario: an unpushed commit left in the predecessor keeps the takeover in progress
    Given agent session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1" runs koto workflow "work" in repo "tools/myapp" of instance "myws+pred"
    When agent session "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2" rebinds koto workflow "work" to repo "tools/myapp" of instance "myws+succ"
    And repo "tools/myapp" of instance "myws+pred" has an unpushed commit
    And I run the guide's takeover example for instance "myws+pred" with session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
    Then the takeover example exits other than 0
    And the takeover example's reason contains "tools/myapp has a commit no remote-tracking branch holds"

  Scenario: a successor that supersedes the run and finishes its carry lands the takeover
    Given agent session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1" runs koto workflow "work" in repo "tools/myapp" of instance "myws+pred"
    When agent session "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2" supersedes koto workflow "work" with "work-2" from repo "tools/myapp" of instance "myws+succ"
    And I run the guide's takeover example for instance "myws+pred" with session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
    Then the takeover example exits 0
    And the takeover example's reason contains "takeover landed"

  Scenario: a unit with no koto run answers unknown
    Given agent session "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2" runs koto workflow "elsewhere" in repo "tools/myapp" of instance "myws+succ"
    When I run the guide's takeover example for instance "myws+pred" with session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
    Then the takeover example exits 2
    And the takeover example's reason is "no takeover found"

  Scenario: a koto session no successor moved is not over
    Given agent session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1" runs koto workflow "work" in repo "tools/myapp" of instance "myws+pred"
    And agent session "b2b2b2b2-b2b2-4b2b-8b2b-b2b2b2b2b2b2" runs koto workflow "its-own" in repo "tools/myapp" of instance "myws+succ"
    When I run the guide's takeover example for instance "myws+pred" with session "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
    Then the takeover example exits other than 0
    And the takeover example's reason contains "koto session work is still anchored in the instance"
