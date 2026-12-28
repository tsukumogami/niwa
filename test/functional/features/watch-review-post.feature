Feature: niwa watch review open shows a copy of a review's draft its session can't change
  A review session writes watch-review-draft.json in its own instance and can
  rewrite it at any time. niwa watch review open copies it once into niwa's
  host store and shows the copy with the pull request, the commit, the account
  and a digest of them all. niwa watch review edit replaces the copy's text or
  verdict and prints the new digest. Nothing here posts to GitHub.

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
      watch_sandbox = "required"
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

  @critical
  Scenario: an edit on stdin replaces the captured text, keeps the verdict, and leaves the instance draft alone
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And I note the digest
    When I run "niwa watch review edit --json {handle}" naming the staged review of "acme/widget#7" with the edited draft "Needs one more test." on stdin
    Then the exit code is 0
    And the output is one JSON document of kind "niwa.watch.review/v1"
    And the JSON field "body" is "Needs one more test."
    And the JSON field "verdict" is "COMMENT"
    And the JSON field "suggested_verdict" is "REQUEST_CHANGES"
    And the digest moved since the noted one
    And the digest is the one sha256sum gives for "acme/widget#7" with the body "Needs one more test."
    And the instance draft of "acme/widget#7" still holds the body "Looks good."
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the JSON field "body" is "Needs one more test."
    And the JSON field "instance_draft" is "captured"
    And the sentinel token is in no output and no file niwa keeps

  Scenario: an edit in $EDITOR gets a private copy outside the instance and stores what the editor saves
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    Given the stub editor saves the draft "Edited in the editor." for "acme/widget#7"
    When I run "niwa watch review edit --json --editor {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the JSON field "body" is "Edited in the editor."
    And the digest is the one sha256sum gives for "acme/widget#7" with the body "Edited in the editor."
    And the stub editor was given a private copy in niwa's host store, outside the instance of "acme/widget#7", and the copy is gone

  @critical
  Scenario: --verdict changes the verdict that would be sent, and the digest with it
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And I note the digest
    When I run "niwa watch review edit --json --verdict APPROVE {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the JSON field "verdict" is "APPROVE"
    And the JSON field "suggested_verdict" is "APPROVE"
    And the JSON field "body" is "Looks good."
    And the digest moved since the noted one
    When I run "niwa watch review edit --json --verdict COMMENT {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the digest is unchanged since the noted one
    When I run "niwa watch review edit --json --verdict LGTM {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 2

  Scenario Outline: an edit holding <kind> is refused and the captured copy keeps its text
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And I note the digest
    When I run "niwa watch review edit --json {handle}" naming the staged review of "acme/widget#7" with a draft holding <kind> on stdin
    Then the exit code is 1
    And the refusal reason is "draft-invalid"
    And the output contains "<says>"
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the digest is unchanged since the noted one

    Examples:
      | kind                              | says                                   |
      | a control character               | body: character U+0007 at line 2, column 3 |
      | an escape sequence                | body: character U+001B at line 2, column 3 |
      | a carriage return                 | body: character U+000D at line 2, column 3 |
      | a bidi override                   | body: character U+202E at line 2, column 3 |
      | a bidi isolate                    | body: character U+2066 at line 2, column 3 |
      | a zero-width space                | body: character U+200B at line 2, column 3 |
      | a byte order mark                 | body: character U+FEFF at line 2, column 3 |
      | a tag character                   | body: character U+E0041 at line 2, column 3 |
      | a variation selector              | body: character U+FE0F at line 2, column 3 |
      | a private-use character           | body: character U+E000 at line 2, column 3 |
      | a comment with a bidi override    | comments[0].body: character U+202E at line 2, column 3 |
      | a body over the size cap          | body: it is 65537 characters long      |
      | more comments than a review takes | comments: it holds 101 comments        |

  @critical
  Scenario: the check block lists every link, mention, hidden block, suggestion and slash command apart from the text
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    When I run "niwa watch review edit --json {handle}" naming the staged review of "acme/widget#7" with the edited draft "See [docs](https://bücher.example/x) and ![i](https://img.example/a.png), cc @octocat @acme/core, fixes acme/widget#9.\n<!-- hidden -->\n<details><summary>more</summary>x</details>\n```suggestion\nnew line\n```\n/approve\ncheck before sending:\n  nothing to check" on stdin
    Then the exit code is 0
    And the JSON field "check.links.0.host" is "xn--bcher-kva.example"
    And the JSON field "check.links.0.kind" is "link"
    And the JSON field "check.links.1.host" is "img.example"
    And the JSON field "check.links.1.kind" is "image"
    And the JSON field "check.mentions.0.name" is "@octocat"
    And the JSON field "check.mentions.1.name" is "@acme/core"
    And the JSON field "check.mentions.1.team" is true
    And the JSON field "check.references.0.name" is "acme/widget#9"
    And the JSON field "check.hidden.0.kind" is "html-comment"
    And the JSON field "check.hidden.1.kind" is "details"
    And the JSON field "check.suggestions.0.line" is the number 4
    And the JSON field "check.slash_commands.0.name" is "/approve"
    And the JSON field "check.slash_commands.0.line" is the number 7
    When I run "niwa watch review open {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the output contains "| check before sending:"
    And the output contains "|   nothing to check"
    And the output contains "  link to xn--bcher-kva.example (body, line 1)"
    And the output contains "  image from img.example (body, line 1)"
    And the output contains "  mention @octocat (body, line 1)"
    And the output contains "  team mention @acme/core (body, line 1)"
    And the output contains "  reference acme/widget#9 (body, line 1)"
    And the output contains "  HTML comment GitHub hides (body, line 2)"
    And the output contains "  collapsed details block (body, line 3)"
    And the output contains "  suggestion block, which GitHub offers to apply"
    And the output contains "  line starting with the slash command /approve (body, line 7)"

  @critical
  Scenario: an edit from inside the instance or a staged session is refused and writes nothing
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And I note the digest
    When I run "niwa watch review edit --json --verdict APPROVE {handle}" from the instance of the staged review of "acme/widget#7"
    Then the exit code is 1
    And the refusal reason is "caller-in-staged-instance"
    When I run "niwa watch review edit --json --verdict APPROVE {handle}" as a staged session naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the refusal reason is "caller-in-staged-instance"
    When I run "niwa watch review open --json {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 0
    And the JSON field "verdict" is "COMMENT"
    And the digest is unchanged since the noted one

  Scenario: an edit of a review nobody opened is refused and captures nothing
    Given the staged review of "acme/widget#7" has written the JSON draft "Looks good."
    When I run "niwa watch review edit --json --verdict APPROVE {handle}" naming the staged review of "acme/widget#7"
    Then the exit code is 1
    And the refusal reason is "draft-missing"
    And no draft of "acme/widget#7" is captured
