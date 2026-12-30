Feature: niwa watch decide accepts or discards a staged document's draft
  A staged document session ends with a question addressed to its staged
  session name. `niwa watch decide <handle> accept` checks the session is
  waiting, stops it, copies its koto store into decided/, exports the
  instance clone's docs/ tree and records the decision and the answer there,
  then marks the staged record and seals live/. A second decide on the same
  handle records nothing new and refuses with already-decided.

  The scenario plants the staged record, the instance and the koto store
  itself, and puts a stub koto on PATH that answers the reads and writes
  decide makes. No Claude Code process exists, so the stop confirms on the
  process listing.

  @critical
  Scenario: an accept is recorded once, and a second decide refuses already-decided
    Given a clean niwa environment
    And a registered workspace "ws" exists
    And a staged document session "doc_briefs_alpha-0a1b2c3d" in workspace "ws" waits on its question under a stub koto
    When I run "niwa watch decide doc_briefs_alpha-0a1b2c3d accept" from workspace "ws"
    Then the exit code is 0
    And the output contains "accept acme/app:docs/briefs/BRIEF-alpha.md at 0123456789abcdef0123456789abcdef01234567"
    And the output contains "accepted acme/app:docs/briefs/BRIEF-alpha.md"
    And the output contains "watch-drafts/doc_briefs_alpha-0a1b2c3d"
    And the output contains "don't run git or an agent in"
    And the staged document "doc_briefs_alpha-0a1b2c3d" in workspace "ws" is marked "accepted"
    And the decided store of "doc_briefs_alpha-0a1b2c3d" in workspace "ws" holds the stub decision and answer
    And the draft export of "doc_briefs_alpha-0a1b2c3d" in workspace "ws" holds "briefs/BRIEF-alpha.md"
    And the live store of "doc_briefs_alpha-0a1b2c3d" in workspace "ws" is read-only
    And the stub koto recorded 1 decision
    When I run "niwa watch decide doc_briefs_alpha-0a1b2c3d accept" from workspace "ws"
    Then the exit code is not 0
    And the error output contains "niwa watch decide: already-decided:"
    When I run "niwa watch decide doc_briefs_alpha-0a1b2c3d discard --json" from workspace "ws"
    Then the exit code is not 0
    And the output contains "niwa.refusal/v1"
    And the output contains "already-decided"
    And the staged document "doc_briefs_alpha-0a1b2c3d" in workspace "ws" is marked "accepted"
    And the stub koto recorded 1 decision

  @critical
  Scenario: a decide killed after it recorded is finished by the verb it recorded
    Given a clean niwa environment
    And a registered workspace "ws" exists
    And a staged document session "doc_briefs_alpha-0a1b2c3d" in workspace "ws" waits on its question under a stub koto
    And niwa is killed when it next asks the stub koto to record an answer
    When I run "niwa watch decide doc_briefs_alpha-0a1b2c3d accept" from workspace "ws"
    Then the exit code is not 0
    And the staged document "doc_briefs_alpha-0a1b2c3d" in workspace "ws" isn't marked
    And the stub koto recorded 1 decision
    When I run "niwa watch decide doc_briefs_alpha-0a1b2c3d discard" from workspace "ws"
    Then the exit code is not 0
    And the error output contains "niwa watch decide: failed:"
    And the error output contains "niwa watch decide doc_briefs_alpha-0a1b2c3d accept"
    And the staged document "doc_briefs_alpha-0a1b2c3d" in workspace "ws" isn't marked
    When I run "niwa watch decide doc_briefs_alpha-0a1b2c3d accept" from workspace "ws"
    Then the exit code is not 0
    And the error output contains "niwa watch decide: already-decided:"
    And the staged document "doc_briefs_alpha-0a1b2c3d" in workspace "ws" is marked "accepted"
    And the decided store of "doc_briefs_alpha-0a1b2c3d" in workspace "ws" holds the stub decision and answer
    And the draft export of "doc_briefs_alpha-0a1b2c3d" in workspace "ws" holds "briefs/BRIEF-alpha.md"
    And the live store of "doc_briefs_alpha-0a1b2c3d" in workspace "ws" is read-only
    And the stub koto recorded 1 decision

  # The staged record names an eligible coordinator. Each session is bound
  # the way niwa dispatch binds one: a dispatch mapping holding the hash of
  # the caller key the command runs with.
  @critical
  Scenario: the eligible coordinator accepts with dispatcher authority, and another session is refused
    Given a clean niwa environment
    And a registered workspace "ws" exists
    And a staged document session "doc_briefs_alpha-0a1b2c3d" in workspace "ws" waits on its question under a stub koto
    And the staged document "doc_briefs_alpha-0a1b2c3d" in workspace "ws" names session "c3c3c3c3-3333-4333-8333-c3c3c3c3c3c3" of dispatch "3c803591-4c01-486f-a927-f96ec399d6a7" as its eligible coordinator
    And session "c3c3c3c3-3333-4333-8333-c3c3c3c3c3c3" in workspace "ws" was dispatched holding caller key "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
    And session "d4d4d4d4-4444-4444-8444-d4d4d4d4d4d4" in workspace "ws" was dispatched holding caller key "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
    When I run "niwa watch decide doc_briefs_alpha-0a1b2c3d accept" from workspace "ws" holding caller key "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
    Then the exit code is not 0
    And the error output contains "niwa watch decide: not-eligible:"
    And the stub koto recorded 0 decisions
    When I run "niwa watch decide doc_briefs_alpha-0a1b2c3d accept" from workspace "ws" holding caller key "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
    Then the exit code is 0
    And the output contains "accepted acme/app:docs/briefs/BRIEF-alpha.md"
    And the staged document "doc_briefs_alpha-0a1b2c3d" in workspace "ws" is marked "accepted"
    And the staged document "doc_briefs_alpha-0a1b2c3d" in workspace "ws" was decided by "person:c3c3c3c3-3333-4333-8333-c3c3c3c3c3c3" with authority "dispatcher:3c803591-4c01-486f-a927-f96ec399d6a7"
    And the stub koto recorded 1 decision
