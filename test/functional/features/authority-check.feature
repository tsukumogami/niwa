Feature: niwa authority check tells a dispatched session from any other session in its instance
  A gate knows two things about the session it guards: the session id in its
  payload and its own path, which names the instance. `niwa authority check`
  takes those two and says whether that session is the one the instance's
  dispatch launched (bound), is that session but its record can't be used
  (record-unusable), or is any other session (not-dispatched), with the grant
  and, in every state, each decision point's answer with its source, and the
  session the answer is about.

  The fake claude stands in for every worker, and no workflow engine is on
  PATH. Each check runs from a directory in no instance, so the answer comes
  from -C alone.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And no workflow engine is on PATH

  @critical
  Scenario: a dispatch's own session is bound with its grant, and another session is not
    Given a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance} --point merge-pr"
    Then the check document is:
      """
      {
        "schema": "niwa.authority.check/v1",
        "state": "bound",
        "binding": "mapping",
        "dispatch_id": "<dispatch-id>",
        "session": {
          "session_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
          "instance": "<instance>"
        },
        "grant": [
          {
            "authority": "merge-pr",
            "sources": [
              "dispatch"
            ],
            "reason": "",
            "reason_source": "none",
            "since": "<time>"
          }
        ],
        "level": "autonomous",
        "level_source": "workspace",
        "level_since": "<time>",
        "grant_ceiling_source": "workspace",
        "dispatch": "allowed",
        "dispatch_source": "root-share",
        "mcp_servers": [],
        "mcp_servers_source": "root-share",
        "permission_mode": "none",
        "permission_mode_source": "launch-record",
        "untold_changes_state": "counted",
        "untold_changes": 0,
        "points": [
          {
            "point": "merge-pr",
            "decider": "session",
            "author_exclusion": "off",
            "source": "workspace",
            "operations": [
              {
                "operation": "pr-merge",
                "decider": "session"
              }
            ]
          }
        ]
      }
      """
    When I run the check "niwa authority check --json --session bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb -C {instance} --point merge-pr"
    Then the check document is:
      """
      {
        "schema": "niwa.authority.check/v1",
        "state": "not-dispatched",
        "reason": "no-mapping",
        "session": {
          "session_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
          "instance": "<instance>"
        },
        "grant": [],
        "untold_changes_state": "unknown",
        "points": [
          {
            "point": "merge-pr",
            "decider": "session",
            "author_exclusion": "off",
            "source": "workspace (no dispatch record)"
          }
        ]
      }
      """

  Scenario: a mapping dispatch didn't write is not a binding
    Given a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    Given the worker's session mapping is rewritten without its origin
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance} --point merge-pr"
    Then the check document is:
      """
      {
        "schema": "niwa.authority.check/v1",
        "state": "not-dispatched",
        "reason": "hook-mapping",
        "session": {
          "session_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
          "instance": "<instance>"
        },
        "grant": [],
        "untold_changes_state": "unknown",
        "points": [
          {
            "point": "merge-pr",
            "decider": "session",
            "author_exclusion": "off",
            "source": "workspace (no dispatch record)"
          }
        ]
      }
      """

  Scenario: a dispatch mapping naming another instance is not a binding here
    Given a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch first-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    And a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I run "niwa dispatch second-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    Given the worker's session mapping is rewritten to name the first dispatch instance
    When I run the check "niwa authority check --json --session bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb -C {instance} --point merge-pr"
    Then the check document is:
      """
      {
        "schema": "niwa.authority.check/v1",
        "state": "not-dispatched",
        "reason": "other-instance",
        "session": {
          "session_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
          "instance": "<instance>"
        },
        "grant": [],
        "untold_changes_state": "unknown",
        "points": [
          {
            "point": "merge-pr",
            "decider": "session",
            "author_exclusion": "off",
            "source": "workspace (no dispatch record)"
          }
        ]
      }
      """

  # The check reads the copy at the workspace root of the dispatch the mapping
  # names; that dispatch has none, so the record is missing, whatever the
  # instance copy names.
  Scenario: a mapping naming another dispatch than the record makes the record unusable
    Given a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    Given the worker's session mapping is rewritten to name dispatch "99999999-9999-4999-8999-999999999999"
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance} --point merge-pr"
    Then the check document is:
      """
      {
        "schema": "niwa.authority.check/v1",
        "state": "record-unusable",
        "reason": "record-missing",
        "dispatch_id": "<dispatch-id>",
        "session": {
          "session_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
          "instance": "<instance>"
        },
        "grant": [],
        "untold_changes_state": "unknown",
        "points": [
          {
            "point": "merge-pr",
            "decider": "person",
            "author_exclusion": "on",
            "source": "record-unusable"
          }
        ]
      }
      """

  Scenario: a dispatched session whose record is deleted stays dispatched, with an unusable record
    Given a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    Given the dispatch instance's authority record is deleted
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance} --point merge-pr"
    Then the check document is:
      """
      {
        "schema": "niwa.authority.check/v1",
        "state": "record-unusable",
        "reason": "record-missing",
        "dispatch_id": "<dispatch-id>",
        "session": {
          "session_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
          "instance": "<instance>"
        },
        "grant": [],
        "untold_changes_state": "unknown",
        "points": [
          {
            "point": "merge-pr",
            "decider": "person",
            "author_exclusion": "on",
            "source": "record-unusable"
          }
        ]
      }
      """

  Scenario: a dispatched session whose record is not JSON stays dispatched, with an unusable record
    Given a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    Given the dispatch instance's authority record is replaced with '{"schema": "niwa.authority.record/v1", "record": tru'
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance} --point merge-pr"
    Then the check document is:
      """
      {
        "schema": "niwa.authority.check/v1",
        "state": "record-unusable",
        "reason": "record-malformed",
        "dispatch_id": "<dispatch-id>",
        "session": {
          "session_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
          "instance": "<instance>"
        },
        "grant": [],
        "untold_changes_state": "unknown",
        "points": [
          {
            "point": "merge-pr",
            "decider": "person",
            "author_exclusion": "on",
            "source": "record-unusable"
          }
        ]
      }
      """

  Scenario: a repo in the instance and a niwa worktree of it give the instance root's answer
    Given a staged file "README.md" with body:
      """
      app
      """
    And a source repo "app" exists with the staged files
    And a config repo "ws" exists with authority fixture "r8a-example" and repo "app"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    When I create a worktree for repo "app" with purpose "authority-check" in the dispatch instance
    Then the check prints the same for session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" from "tools/app" in the dispatch instance, from the worktree and from the instance root
    And the check prints the same for session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb" from "tools/app" in the dispatch instance, from the worktree and from the instance root

  Scenario Outline: a check that can't anchor or can't trust its session id prints nothing and exits 1
    Given a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    When I run the check "niwa authority check --json --session <session> -C <dir> --point merge-pr"
    Then the exit code is 1
    And the output is empty

    Examples:
      | session                              | dir                        |
      | aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa | relative/dir               |
      | aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa | {workspace-root}/no-such   |
      | aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa | {outside}                  |
      | AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA | {instance}                 |
      | not-a-session-id                     | {instance}                 |

  Scenario: a session reads its own binding and grant as plain text
    Given a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --grant merge-pr" from the workspace root
    Then the exit code is 0
    When I run the check "niwa authority check --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance}"
    Then the exit code is 0
    And the output contains "session: bound to dispatch "
    And the output contains " (mapping)"
    And the output contains "grant: merge-pr (dispatch)"

  Scenario: a session dispatched with no grant reads grant none
    Given a config repo "ws" exists with authority fixture "r8a-example"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach" from the workspace root
    Then the exit code is 0
    When I run the check "niwa authority check --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance}"
    Then the exit code is 0
    And the output contains " (mapping)"
    And the output contains "grant: none"
    And the output does not contain "Roles:"

  Scenario: a worker dispatched with a role reads the role and its commands back
    Given a config repo "ws" exists with authority fixture "role-commands"
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I run "niwa dispatch hello-task --detach --role upkeep" from the workspace root
    Then the exit code is 0
    When I run the check "niwa authority check --json --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance}"
    Then the exit code is 0
    And the output contains '"source": "launch record"'
    And the output contains '"claude plugin list"'
    And the output does not contain "root_session"
    When I run the check "niwa authority check --session aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa -C {instance}"
    Then the exit code is 0
    And the output contains 'Roles: upkeep from launch record: "claude plugin list"'
