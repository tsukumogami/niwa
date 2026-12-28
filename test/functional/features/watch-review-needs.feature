Feature: a staged review's need and its host-attested wait
  Once a review's draft is finished and the review is idle, the watch pass
  raises a need to the person on the review's own koto anchor and records
  one wait, ended by niwa, with one item per open need. Every turn niwa
  sends the review ends that wait first, or is refused with nothing sent; a
  pass that finds the review working on a turn niwa didn't send ends it. A
  newer draft replaces the open need, a discard withdraws it and then ends
  the wait, and a person's answer is left for the turn that ends its wait.

  Runs offline: GitHub is a local fake, the pull requests' heads come from
  the local git server's bare repository, Claude Code is the copy-rule stub,
  and koto is a stand-in that keeps needs and waits in files under the
  scenario's HOME. CI has no koto, and a person's answer must never be made
  in a real koto store, so every need here lives in the stand-in, which
  answers the calls niwa makes as koto 0.58.0 does and refuses the verbs a
  scenario names. "The koto stand-in refuses nothing" is koto back to
  normal.

  Guide: docs/guides/session-watcher.md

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
    And a koto stand-in that keeps review needs is first on PATH
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the koto stand-in counts the transcript of the staged review of "acme/widget#7"

  @critical
  Scenario: a pass over an idle review's finished draft raises one need and records one wait naming it
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto lists 1 need for the staged review of "acme/widget#7"
    And koto lists need 1 of the staged review of "acme/widget#7" as "open"
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need | open |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the waits niwa set for the staged review of "acme/widget#7" were "1"
    And the koto stand-in took 1 "escalate" call for the staged review of "acme/widget#7"

  @critical
  Scenario: a pass over a working review raises nothing and records no wait, and the next idle pass records the wait
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    When I retask the staged review of "acme/widget#7" by its handle with "Also check the error path."
    Then the exit code is 0
    And koto holds no wait for the staged review of "acme/widget#7"
    Given the staged review of "acme/widget#7" is still working on its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto holds no wait for the staged review of "acme/widget#7"
    And koto lists 1 need for the staged review of "acme/widget#7"
    And the koto stand-in took 0 "decisions answer" calls for the staged review of "acme/widget#7"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need | open |
    Given the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    And the waits niwa set for the staged review of "acme/widget#7" were "1 then 1"

  @critical
  Scenario: a newer draft replaces the open need, and the wait names the new need only
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the staged review of "acme/widget#7" has written the draft "Looks good after all."
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "withdrawn"
    And koto lists need 2 of the staged review of "acme/widget#7" as "open"
    And koto's wait for the staged review of "acme/widget#7" names need "2"
    And the waits niwa set for the staged review of "acme/widget#7" were "1 then 1,2 then 2"

  @critical
  Scenario: a replacement whose withdrawal koto refuses leaves both needs open in one wait, and the next pass finishes it
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the staged review of "acme/widget#7" has written the draft "Looks good after all."
    And the koto stand-in refuses every "decisions answer"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "open"
    And koto lists need 2 of the staged review of "acme/widget#7" as "open"
    And koto's wait for the staged review of "acme/widget#7" names needs "1,2"
    Given the koto stand-in refuses nothing
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "withdrawn"
    And koto's wait for the staged review of "acme/widget#7" names need "2"
    And koto lists 2 needs for the staged review of "acme/widget#7"

  @critical
  Scenario: a replacement whose shared wait koto refuses keeps the old wait, and the pass after records both then the new one
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the staged review of "acme/widget#7" has written the draft "Looks good after all."
    And the koto stand-in refuses every "wait set"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "open"
    And koto lists need 2 of the staged review of "acme/widget#7" as "open"
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "open"
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    And koto lists 2 needs for the staged review of "acme/widget#7"
    Given the koto stand-in refuses nothing
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the waits niwa set for the staged review of "acme/widget#7" were "1 then 1,2 then 2"
    And koto lists need 1 of the staged review of "acme/widget#7" as "withdrawn"
    And koto's wait for the staged review of "acme/widget#7" names need "2"

  @critical
  Scenario: a replacement that withdraws the old need but can't record the wait without it reads unavailable until the next pass
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the staged review of "acme/widget#7" has written the draft "Looks good after all."
    And the koto stand-in takes the next "wait set" and refuses every one after it
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "withdrawn"
    And koto's wait for the staged review of "acme/widget#7" names needs "1,2"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need        | unavailable |
      | need_reason | wait-failed |
    Given the koto stand-in refuses nothing
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "2"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need | open |

  @critical
  Scenario: a raise whose wait koto refuses leaves the need open in no wait, and the next pass records it
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    And the koto stand-in refuses every "wait set"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "open"
    And koto holds no wait for the staged review of "acme/widget#7"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need        | unavailable |
      | need_reason | wait-failed |
    Given the koto stand-in refuses nothing
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    And the koto stand-in took 1 "escalate" call for the staged review of "acme/widget#7"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need | open |

  @critical
  Scenario: a follow-up ends the wait before its turn reaches the transcript, and the next idle pass records it again
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    When I retask the staged review of "acme/widget#7" by its handle with "Also check the error path."
    Then the exit code is 0
    And the transcript of the staged review of "acme/widget#7" ends with "Also check the error path."
    And koto holds no wait for the staged review of "acme/widget#7"
    And koto's last wait clear for the staged review of "acme/widget#7" came before its last turn
    Given the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    And the koto stand-in took 1 "escalate" call for the staged review of "acme/widget#7"

  @critical
  Scenario: a continuation on new commits ends the wait before its turn reaches the transcript
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    Given source repo "acme/widget" gains a commit on main and the fake GitHub moves every PR's head to it
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "niwa watch: continued review for acme/widget#7"
    And koto holds no wait for the staged review of "acme/widget#7"
    And koto's last wait clear for the staged review of "acme/widget#7" came before its last turn

  @critical
  Scenario: a follow-up whose clear koto refuses is refused with nothing sent and the wait kept
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the koto stand-in refuses every "wait clear"
    When I retask the staged review of "acme/widget#7" by its handle with --json and "Also check the error path."
    Then the exit code is 1
    And the output is one JSON document of kind "niwa.refusal/v1"
    And the JSON field "reason" is "wait-clear-failed"
    And no session was woken since the note
    And koto's wait for the staged review of "acme/widget#7" names need "1"

  @critical
  Scenario: a continuation whose clear koto refuses is deferred with nothing sent and the wait kept
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the koto stand-in refuses every "wait clear"
    And source repo "acme/widget" gains a commit on main and the fake GitHub moves every PR's head to it
    And I note the claude stub's calls
    When I run "niwa watch --once" from the workspace root
    Then the output contains "niwa watch: deferring continuation of acme/widget#7: wait-clear-failed: "
    And no session was woken since the note
    And koto's wait for the staged review of "acme/widget#7" names need "1"

  @critical
  Scenario: a pass that finds the review working on a turn niwa didn't send ends the wait and records none
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    Given the staged review of "acme/widget#7" is still working on its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto holds no wait for the staged review of "acme/widget#7"
    And koto lists need 1 of the staged review of "acme/widget#7" as "open"
    And the waits niwa set for the staged review of "acme/widget#7" were "1"

  @critical
  Scenario: a discard withdraws the review's need and then ends its wait
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "withdrawn"
    And koto holds no wait for the staged review of "acme/widget#7"
    And koto's last withdrawal for the staged review of "acme/widget#7" came before its last wait clear

  @critical
  Scenario: a discard whose withdrawal koto refuses keeps the review and its wait, and a rerun withdraws and then ends it
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    Given the koto stand-in refuses every "decisions answer"
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is not 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "open"
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    And the koto stand-in took 0 "wait clear" calls for the staged review of "acme/widget#7"
    Given the koto stand-in refuses nothing
    When I discard the staged review of "acme/widget#7" by its handle with "--yes"
    Then the exit code is 0
    And koto lists need 1 of the staged review of "acme/widget#7" as "withdrawn"
    And koto holds no wait for the staged review of "acme/widget#7"
    And koto's last withdrawal for the staged review of "acme/widget#7" came before its last wait clear

  # A pass leaves a wait that names a settled need for the turn that ends
  # it, and raises nothing beside it, so a changed draft raises its need on
  # the first idle pass after that turn.
  @critical
  Scenario: settling the need signals the wait, the pass leaves it, and a changed draft after the next turn raises one new need
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given a person settles need 1 of the staged review of "acme/widget#7" with "Ready"
    Then koto's wait for the staged review of "acme/widget#7" is signalled
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need | open |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need | none |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    And koto lists 1 need for the staged review of "acme/widget#7"
    When I retask the staged review of "acme/widget#7" by its handle with "Thanks, that is settled."
    Then the exit code is 0
    And koto holds no wait for the staged review of "acme/widget#7"
    Given the staged review of "acme/widget#7" has written the draft "Looks good after all."
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto lists 2 needs for the staged review of "acme/widget#7"
    And koto lists need 2 of the staged review of "acme/widget#7" as "open"
    And koto's wait for the staged review of "acme/widget#7" names need "2"

  @critical
  Scenario: a pass ends the wait once no need is open, and records none
    Given the staged review of "acme/widget#7" has written a draft
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given need 1 of the staged review of "acme/widget#7" is withdrawn outside niwa
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto holds no wait for the staged review of "acme/widget#7"
    And the koto stand-in took 1 "escalate" call for the staged review of "acme/widget#7"
    When I run "niwa sessions --json" from the workspace root
    Then the exit code is 0
    And the sessions JSON has a pr-reviewer row for "acme/widget#7" with:
      | need | none |

  @critical
  Scenario: a sentinel in the draft reaches no file, prompt, argument or need niwa writes
    Given stand-ins that log their arguments are first on PATH for "git,ps,lsof,gh,koto,claude"
    And the staged review of "acme/widget#7" has written the draft "SENTINEL-9b1f4c-draft-text"
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And koto's wait for the staged review of "acme/widget#7" names need "1"
    When I retask the staged review of "acme/widget#7" by its handle with "Also check the error path."
    Then the exit code is 0
    And the stand-ins logged "koto,claude" and no process was given "SENTINEL-9b1f4c-draft-text"
    And no file under the sandbox but the draft of the staged review of "acme/widget#7" holds "SENTINEL-9b1f4c-draft-text"

  @critical
  Scenario: a pass over a finished draft differs from one over no draft only in the staged record and koto's store
    Given stand-ins that log their arguments are first on PATH for "git,ps,lsof,gh,koto,claude"
    And the staged review of "acme/widget#7" has finished its turn
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given I snapshot the sandbox as "before the no-draft pass"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given I snapshot the sandbox as "after the no-draft pass"
    And the staged review of "acme/widget#7" has written a draft
    And I snapshot the sandbox as "before the draft pass"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given I snapshot the sandbox as "after the draft pass"
    Then koto's wait for the staged review of "acme/widget#7" names need "1"
    And the pass between "before the draft pass" and "after the draft pass" changed the files the pass between "before the no-draft pass" and "after the no-draft pass" did, but the staged record of "acme/widget#7" and the koto stand-in's store
    And the pass between "before the draft pass" and "after the draft pass" started no process the pass between "before the no-draft pass" and "after the no-draft pass" didn't, apart from koto
