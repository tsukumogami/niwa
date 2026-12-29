Feature: niwa watch discard removes one staged review by name
  niwa watch discard names a review by its handle, its session id or its
  short id, checks it, and removes its session, its instance, its session
  mapping and its staged record, in that order. A review that fails a check
  is kept whole, one another program has open included. One whose removal
  fails part way keeps its record, so the same command finishes it.

  Runs offline: GitHub is a local fake, the pull requests' heads come from
  the local git server's bare repository, and Claude Code is the copy-rule
  stub, which lists, stops and removes sessions.

  Guide: docs/guides/watch-reviews.md

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "acme/widget" exists with a commit
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [repos.widget]
      url = "{repo:acme/widget}"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And the copy-rule claude stub is on PATH
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
      | 8      | 2026-12-02T09:00:00Z | false | Paint it       |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    And the output contains "staged review for acme/widget#8"
    Given the staged review of "acme/widget#7" has finished its turn
    And the staged review of "acme/widget#8" has finished its turn
    And I note the staged review of "acme/widget#7"

  @critical
  Scenario: discard removes the review its handle names, and the next pass stages it no more
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 0
    And the output contains "niwa watch: discarded staged review for acme/widget#7"
    And nothing is left of the noted review
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I run "niwa watch staged" from the workspace root
    Then the output contains "acme/widget#8"
    And the output does not contain "acme/widget#7"
    When I run "niwa sessions" from the workspace root
    Then the output does not contain "acme/widget#7"

  @critical
  Scenario: discard keeps a review whose session another program has open until it quits
    Given another program has the noted review's session open
    When I discard the staged review of "acme/widget#7" by its handle with "--json"
    Then the exit code is 1
    And the discard document lists:
      | request       | outcome | step   | reason                   |
      | acme/widget#7 | kept    | checks | open-elsewhere: quit pid |
    And the noted review is whole
    When I discard the staged review of "acme/widget#8" by its handle with "--yes"
    Then the exit code is 0
    And the output contains "niwa watch: discarded staged review for acme/widget#8"
    Given the other program quits
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 0
    And nothing is left of the noted review

  @critical
  Scenario: a review can be cleared where Claude Code keeps no process records
    Given Claude Code keeps no process records
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 1
    And the output contains "open-elsewhere-unknown"
    And the noted review is whole
    When I run niwa stop on the noted review's instance
    Then the exit code is 0
    When I run niwa destroy on the noted review's instance
    Then the exit code is 0
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 0
    And the output contains "because its instance is gone"
    And nothing is left of the noted review

  @critical
  Scenario: an agent session runs neither a pass nor a discard
    Given I set env "CLAUDECODE" to "1"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 1
    And the error output contains "cannot watch --once: person-only: this runs in an agent session"
    And the error output contains "or by a schedule"
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 1
    And the error output contains "cannot watch discard: person-only: this runs in an agent session"
    When I discard the staged review of "acme/widget#7" by its handle with "--json"
    Then the exit code is 1
    And the output contains "person-only"
    When I run "niwa watch discard --source github --yes" from the workspace root
    Then the exit code is 1
    And the error output contains "nothing was discarded"
    And the noted review is whole

  @critical
  Scenario: a session id and a short id each name the one review
    When I discard the staged review of "acme/widget#7" by its session id with "--yes"
    Then the exit code is 0
    And nothing is left of the noted review
    Given I note the staged review of "acme/widget#8"
    When I discard the staged review of "acme/widget#8" by its short id with "--yes"
    Then the exit code is 0
    And nothing is left of the noted review

  @critical
  Scenario: a review whose instance another command holds is kept whole
    Given the instance lock of the staged review of "acme/widget#7" is held by the test
    When I discard the staged review of "acme/widget#7" by its handle with "--json"
    Then the exit code is 1
    And the discard document lists:
      | request       | outcome | step   | reason |
      | acme/widget#7 | kept    | checks | lock   |
    And the noted review is whole

  @critical
  Scenario: a record that names an instance outside the workspace is kept
    Given the staged record of "acme/widget#7" names an instance outside the workspace
    When I discard the staged review of "acme/widget#7" by its handle with "--json"
    Then the exit code is 1
    And the discard document lists:
      | request       | outcome | step   | reason                                      |
      | acme/widget#7 | kept    | checks | isn't one of this workspace's instances |
    And the noted review is whole

  @critical
  Scenario: --source discards what it can and keeps a review with unpushed work, naming both
    When the reviewer commits in the noted review's pr-clone
    And I run "niwa watch discard --source github --json" from the workspace root
    Then the exit code is 1
    And the discard document lists:
      | request       | outcome   | step   | reason                                     |
      | acme/widget#7 | kept      | checks | commits after the recorded pull-request head |
      | acme/widget#8 | discarded |        |                                            |
    And the noted review is whole

  Scenario Outline: discard keeps a review whose clone <holds>
    When <change>
    And I discard the noted review by its handle
    Then the exit code is 1
    And the output contains "<names>"
    And the noted review is whole

    Examples:
      | holds                           | change                                                   | names                                        |
      | holds a reviewer's commit       | the reviewer commits in the noted review's pr-clone      | commits after the recorded pull-request head |
      | holds a stash                   | a stash is made in the noted review's pr-clone           | stashes: stash@{0}                           |
      | holds an untracked file         | an untracked file is made in the noted review's pr-clone | review-notes.txt                             |
      | has lost its review-head record | the noted review's review-head record is deleted         | pr-clone                                     |

  @critical
  Scenario: an instance that can't be removed keeps the record, and the same command finishes it
    Given I set env "NIWA_TEST_REMOVAL_PLANT_AT" to "before-delete"
    And I set env "NIWA_TEST_REMOVAL_PLANT_CMD" to "chmod 555 $NIWA_PLANT_INSTANCE_PATH/pr-clone"
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 1
    And the output contains "its instance couldn't be destroyed, so its record stays"
    And the output contains "left: instance, mapping, record"
    And the noted review's instance, mapping and staged record are left, and its session is gone
    Given the noted review's instance can be deleted again
    When I discard the noted review by its handle
    Then the exit code is 0
    And the output contains "niwa watch: discarded staged review for acme/widget#7"
    And nothing is left of the noted review

  @critical
  Scenario: at a terminal discard asks once, and only yes goes on
    Given the staged review of "acme/widget#7" has written a draft
    When I discard the staged review of "acme/widget#7" at a terminal, answering "no"
    Then the exit code is 0
    And the output contains "for acme/widget#7, "
    And the output contains "Fix the widget"
    And the output contains "It has a draft, which goes with it."
    And the output contains "nothing was discarded"
    And the noted review is whole
    When I discard the staged review of "acme/widget#7" at a terminal, answering "yes"
    Then the exit code is 0
    And nothing is left of the noted review

  @critical
  Scenario: with no terminal to ask on, discard changes nothing and exits 2
    When I discard the staged review of "acme/widget#7" by its handle with ""
    Then the exit code is 2
    And the error output contains "--yes"
    And the noted review is whole
    When I discard the staged review of "acme/widget#7" with standard error sent to a file
    Then the exit code is 2
    And the noted review is whole

  @critical
  Scenario: cleanup refuses a review, names the discard command and changes nothing
    When I clean up the noted review by its handle
    Then the exit code is 1
    And the error output contains "run niwa watch discard"
    And the noted review is whole
    When I discard the noted review by its handle
    Then the exit code is 0
    And nothing is left of the noted review

  @critical
  Scenario: a name with --source, and a name no review has, exit 2
    When I discard the staged review of "acme/widget#7" by its handle with "--yes --source github"
    Then the exit code is 2
    And the error output contains "not both"
    When I run "niwa watch discard nosuch --yes" from the workspace root
    Then the exit code is 2
    And the error output contains "nosuch"
    And the noted review is whole

  @critical
  Scenario: a review with no recorded session id is kept until the session listed in its instance is removed
    Given the staged record of "acme/widget#7" holds no session id
    When I discard the noted review by its handle
    Then the exit code is 1
    And the output contains "its record holds no session id"
    And the output contains "no unpushed work found there"
    And the output contains "remove that session in Claude Code's agent view, then run discard again"
    And the noted review is whole
    Given the noted review's session was removed in claude agents
    When I discard the noted review by its handle
    Then the exit code is 0
    And nothing is left of the noted review
