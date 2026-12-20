Feature: niwa watch review open shows a copy of a review's draft its session can't change
  A review session writes watch-review-draft.json in its own instance and can
  rewrite it at any time. niwa watch review open copies it once into niwa's
  host store and shows the copy with the pull request, the commit, the account
  and a digest of them all. Nothing here posts to GitHub.

  Runs offline: GitHub is a local fake, the pull requests' heads come from
  the local git server's bare repository, and Claude Code is a fake that
  records a running job per launch. The review prompt doesn't ask for the JSON
  draft yet, so the steps write it.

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
      watch_sandbox = "off"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake GitHub requests my review on "acme/widget" PRs:
      | number | created_at           | draft | title          |
      | 7      | 2026-12-01T09:00:00Z | false | Fix the widget |
    And the GitHub token is a sentinel
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/widget#7"
    Given the staged review of "acme/widget#7" has finished its turn
    And Claude Code lists the session of the staged review of "acme/widget#7" as not running

  @critical
  Scenario: the first open captures the draft, and later ones show that copy until --recapture
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.watch.review/v1"
    And the JSON field "owner" is "acme"
    And the JSON field "repository" is "widget"
    And the JSON field "number" is the number 7
    And the JSON field "title" is "Fix the widget"
    And the JSON field "commit" is the first head
    And the JSON field "account" is "reviewer"
    And the JSON field "verdict" is "COMMENT"
    And the JSON field "suggested_verdict" is "APPROVE"
    And the JSON field "body" is "Looks good."
    And the JSON field "comments.0.path" is "README.md"
    And the JSON field "comments.0.start_line" is null
    And the JSON field "review_need.state" is "unknown"
    And the JSON field "posting.state" is "unavailable"
    And the JSON field "posting.exposures.0.route" is "probe"
    And the JSON field "posting.exposures.0.detail" is "no fence check recorded"
    And the JSON field "instance_draft" is "captured"
    And the digest is the one sha256sum gives for "acme/widget#7" with the body "Looks good."
    And the captured draft of "acme/widget#7" is a 0600 file in a 0700 directory of niwa's host store
    And the sentinel token is in no output and no file niwa keeps
    Given the staged review of "acme/widget#7" has written the JSON draft "Changed after the capture."
    When I run "niwa watch review open --json {session-id}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the JSON field "body" is "Looks good."
    And the JSON field "instance_draft" is "newer"
    And the digest is the one sha256sum gives for "acme/widget#7" with the body "Looks good."
    When I run "niwa watch review open {short-id}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output contains "the instance draft is newer than the captured copy"
    And the output contains "| Looks good."
    And the sentinel token is in no output and no file niwa keeps
    When I run "niwa watch review open --json --recapture {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the JSON field "body" is "Changed after the capture."
    And the JSON field "instance_draft" is "captured"
    And the digest is the one sha256sum gives for "acme/widget#7" with the body "Changed after the capture."

  Scenario Outline: a draft that is <kind> is refused and nothing is captured
    Given the JSON draft of the staged review of "acme/widget#7" is <kind>
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the refusal reason is "<reason>"
    And the output contains "<says>"
    And no draft of "acme/widget#7" is captured

    Examples:
      | kind                                       | reason            | says                  |
      | missing                                    | draft-missing     | watch-review-draft    |
      | a symlink to a file outside the instance   | draft-unsafe-path | is a link             |
      | a symlink to a file inside the instance    | draft-unsafe-path | is a link             |
      | a hard link                                | draft-unsafe-path | hard link             |
      | a FIFO                                     | draft-unsafe-path | isn't a regular file  |
      | a directory                                | draft-unsafe-path | isn't a regular file  |
      | under an instance that is a symlink        | draft-unsafe-path | instance              |
      | over the size cap                          | draft-unsafe-path | larger than 1 MiB     |
      | not JSON                                   | draft-invalid     | isn't valid JSON      |
      | a document with an unknown field           | draft-invalid     | approved_by           |
      | a document with no reviewed_commit         | draft-invalid     | reviewed_commit       |
      | a document for another commit              | draft-invalid     | reviewed_commit       |

  Scenario Outline: a review whose staged record <change> is refused
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    And the staged record of "acme/widget#7" <change>
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the refusal reason is "draft-not-current"
    And the output contains "staged again"
    And the output does not contain "recapture"
    And no draft of "acme/widget#7" is captured

    Examples:
      | change                           |
      | records no commit for its draft  |
      | moved on to a newer commit       |
      | has a continuation pending       |

  Scenario: a review still in the middle of its turn is refused, and one whose process is gone isn't
    Given the staged review of "acme/widget#7" has written the JSON draft "Half a dra"
    And the staged review of "acme/widget#7" is still working on its turn
    And Claude Code lists the session of the staged review of "acme/widget#7" as busy
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the refusal reason is "draft-not-current"
    And the output contains "in the middle of a turn"
    And no draft of "acme/widget#7" is captured
    Given Claude Code lists the session of the staged review of "acme/widget#7" as not running
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the JSON field "body" is "Half a dra"

  Scenario: a review whose session isn't listed but still has a process in its instance is refused
    Given the staged review of "acme/widget#7" has written the JSON draft "Half a dra"
    And the staged review of "acme/widget#7" is still working on its turn
    And a stub process is running in the instance of the staged review of "acme/widget#7"
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the refusal reason is "draft-not-current"
    And the output contains "still runs in the instance"
    And no draft of "acme/widget#7" is captured

  @critical
  Scenario: a caller inside the review's instance, or in a staged session, is refused
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    When I run "niwa watch review open --json {handle}" from the instance of the staged review of "acme/widget#7"
    Then the exit code is 1
    And the refusal reason is "caller-in-staged-instance"
    When I run "niwa watch review open --json {handle}" as a staged session naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the refusal reason is "caller-in-staged-instance"
    And no draft of "acme/widget#7" is captured
