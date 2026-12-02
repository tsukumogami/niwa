Feature: niwa workspace retry clones a repository an instance records as not cloned
  `niwa workspace retry <instance> <repo>` clones one repository into an
  existing instance that records it as not cloned, as niwa workspace make
  leaves a repository whose clone failed, and leaves every other repository
  as it is. Under --json it prints niwa.create.progress/v1 lines for the
  clone, content and state steps and one niwa.workspace.retry/v1 document
  last. A clone that fails again exits 7 with the repository listed failed,
  and a directory the retry didn't create is still there afterwards. A
  hand-edited entry make would refuse is refused before any clone, its URL
  quoted nowhere. The stream and the documents are in
  docs/guides/program-results.md.

  @critical
  Scenario: retry clones the repository a make couldn't and lists every repository cloned
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "alpha" exists with a commit
    When I run "niwa workspace make --json --repo {repo:alpha} --repo file://{root}/missing.git acme {root}/made" for workspace make
    Then the exit code is 7
    Given a bare copy of source repo "alpha" is at "missing.git" under the workspace root
    When I run "niwa workspace retry --json --workspace {root}/made acme missing" for workspace retry
    Then the exit code is 0
    And the retry stream clones "missing" in "made" instance "acme" and lists "alpha,missing" cloned
    And the clone of "missing" in "made" instance "acme" is at source repo "alpha"'s commit
    And the repos "alpha" in "made" instance "acme" are at their fixture commits

  @critical
  Scenario: retry runs nothing the retried repository ships and trusts nothing in it
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "alpha" exists with a commit
    And a source repo "shipped" exists shipping a setup script, a hook and an MCP server that touch "ran"
    When I run "niwa workspace make --json --repo {repo:alpha} --repo file://{root}/missing.git acme {root}/made" for workspace make
    Then the exit code is 7
    Given a bare copy of source repo "shipped" is at "missing.git" under the workspace root
    When I run "niwa workspace retry --json --workspace {root}/made acme missing" for workspace retry
    Then the exit code is 0
    And the retry stream clones "missing" in "made" instance "acme" and lists "alpha,missing" cloned
    And something exists at "made/acme/repos/missing/.mcp.json" under the workspace root
    And nothing exists at "made/acme/repos/missing/ran" under the workspace root
    And nothing exists at "made/acme/ran" under the workspace root
    And nothing exists at "made/ran" under the workspace root
    And repo "missing" in "made" instance "acme" is trusted nowhere and approves no MCP server

  @critical
  Scenario: a failed retry keeps a directory it didn't create and exits 7
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "alpha" exists with a commit
    When I run "niwa workspace make --json --repo {repo:alpha} --repo file://{root}/missing.git acme {root}/made" for workspace make
    Then the exit code is 7
    Given an empty folder "made/acme/repos/missing" exists under the workspace root
    When I run "niwa workspace retry --json --workspace {root}/made acme missing" for workspace retry
    Then the exit code is 7
    And the output contains "niwa.workspace.retry/v1"
    And the output contains "unreachable"
    And something exists at "made/acme/repos/missing" under the workspace root

  @critical
  Scenario: retry refuses a repository that is already cloned and changes nothing
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "alpha" exists with a commit
    When I run "niwa workspace make --json --repo {repo:alpha} --repo file://{root}/missing.git acme {root}/made" for workspace make
    Then the exit code is 7
    When I run "niwa workspace retry --json --workspace {root}/made acme alpha" for workspace retry
    Then the exit code is 1
    And the output is one JSON document of kind "niwa.refusal/v1"
    And the refusal reason is "repo-cloned"
    And the repos "alpha" in "made" instance "acme" are at their fixture commits

  @critical
  Scenario: retry refuses a hand-edited URL with a password and prints the password nowhere
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "alpha" exists with a commit
    When I run "niwa workspace make --json --repo {repo:alpha} --repo file://{root}/missing.git acme {root}/made" for workspace make
    Then the exit code is 7
    Given the URL of repo "missing" in the "made" configuration is hand-edited to "https://u:retry-pw-1234@example.invalid/o/missing.git"
    When I run "niwa workspace retry --json --workspace {root}/made acme missing" for workspace retry
    Then the exit code is 1
    And the output is one JSON document of kind "niwa.refusal/v1"
    And the refusal reason is "url-credentials"
    And the output does not contain "retry-pw-1234"
    And the error output does not contain "retry-pw-1234"
    And nothing exists at "made/acme/repos/missing" under the workspace root
