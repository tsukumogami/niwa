Feature: a dispatch's share holds tool servers, and a child gets no server its dispatcher lacks
  A dispatch's share names the tool servers from [mcp.servers] its session
  may approve and start. With no dispatcher and no --mcp-server it holds
  every declared server, and the launch approves what the instance approves,
  as before. --mcp-server narrows it. Under a dispatcher, a child naming a
  server the dispatcher lacks is refused before anything exists, naming the
  share, and a child naming none holds the dispatcher's servers: its launch
  approves those and disables the rest. The dispatcher is found the way the
  grant cap finds it: from inside its instance, through the calling session's
  mapping at the workspace root, and through --parent-from.

  The workspace declares s1 and s2, and the fake claude stands in for every
  worker.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And no workflow engine is on PATH
    And a config repo "ws" exists with authority fixture "two-servers"
    When I run niwa init from config repo "ws"
    Then the exit code is 0

  @critical
  Scenario: an operator's dispatch holds and approves every declared server
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I dispatch with "" from the workspace root
    Then the exit code is 0
    And the dispatch instance's authority record holds '"mcp_servers_source": "root-share"'
    And the dispatch instance's authority record holds:
      """
        "mcp_servers": [
          "s1",
          "s2"
        ],
      """
    And the launched claude settings document approves MCP servers "s1,s2"
    And the launched claude settings document disables no MCP server

  @critical
  Scenario: a session dispatched with one server holds it, and its child neither approves nor starts the other
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I dispatch with "--mcp-server s1" from the workspace root
    Then the exit code is 0
    And the dispatch instance's authority record holds '"mcp_servers_source": "flag"'
    And the dispatch instance's authority record holds:
      """
        "mcp_servers": [
          "s1"
        ],
      """
    And the launched claude settings document approves MCP servers "s1"
    And the launched claude settings document disables MCP servers "s2"
    Given I keep the dispatch instance as the first dispatch
    And I remember the workspace before the next dispatch
    When I dispatch with "--mcp-server s2" from inside the first dispatch instance
    Then the dispatch was refused at authority resolution with "tool server s2 (requested by --mcp-server) is outside the dispatcher's share: the dispatcher's share holds the tool servers s1 (dispatch "
    Given a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I dispatch with "" from inside the first dispatch instance
    Then the exit code is 0
    And the dispatch instance's authority record holds '"mcp_servers_source": "dispatcher"'
    And the dispatch instance's authority record holds:
      """
        "mcp_servers": [
          "s1"
        ],
      """
    And the launched claude settings document approves MCP servers "s1"
    And the launched claude settings document disables MCP servers "s2"

  Scenario: at the workspace root the session's mapping and --parent-from cap the servers
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I dispatch with "--mcp-server s1" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    And the dispatching session is the first dispatch's session
    And I remember the workspace before the next dispatch
    When I dispatch with "--mcp-server s2" from the workspace root
    Then the dispatch was refused at authority resolution with "tool server s2 (requested by --mcp-server) is outside the dispatcher's share"
    Given a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I dispatch with "" from the workspace root
    Then the exit code is 0
    And the dispatch instance's authority record holds '"mcp_servers_source": "dispatcher"'
    And the launched claude settings document approves MCP servers "s1"
    And the launched claude settings document disables MCP servers "s2"

  Scenario: --parent-from names the dispatcher's instance and caps the servers
    Given a fake claude for dispatch with session "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    When I dispatch with "--mcp-server s1" from the workspace root
    Then the exit code is 0
    Given I keep the dispatch instance as the first dispatch
    And I remember the workspace before the next dispatch
    When I dispatch with "--parent-from {first-instance} --mcp-server s2" from the workspace root
    Then the dispatch was refused at authority resolution with "tool server s2 (requested by --mcp-server) is outside the dispatcher's share"
    Given a fake claude for dispatch with session "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
    When I dispatch with "--parent-from {first-instance}" from the workspace root
    Then the exit code is 0
    And the dispatch instance's authority record holds '"mcp_servers_source": "dispatcher"'
    And the launched claude settings document approves MCP servers "s1"
    And the launched claude settings document disables MCP servers "s2"

  Scenario: --mcp-server naming an undeclared server is refused
    Given I remember the workspace before the next dispatch
    When I dispatch with "--mcp-server s3" from the workspace root
    Then the dispatch was refused at authority resolution with '--mcp-server "s3"'
