Feature: niwa workspace make makes a workspace from a repository list
  `niwa workspace make` writes a workspace configuration from the --repo
  values it is given, registers the workspace, and creates its first instance
  with every repository cloned. Under --json it prints niwa.create.progress/v1
  lines as it goes and one niwa.workspace.make/v1 document last; without it
  the progress goes to standard error. The stream and the documents are in
  docs/guides/program-results.md.

  Turning Create into a call to CreateWith with zero options must not change
  what niwa init, niwa create and niwa create --json print, so the last
  scenario checks them against golden files.

  @critical
  Scenario: make --json streams each step and ends with the workspace it made
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "alpha" exists with a commit
    And a source repo "beta" exists with a setup script that touches "setup-ran"
    When I run "niwa workspace make --json --repo {repo:alpha} --repo {repo:beta} acme {root}/made" for workspace make
    Then the exit code is 0
    And the make stream for repos "alpha,beta" ends with workspace "acme" in "made"
    And the repos "alpha,beta" in "made" instance "acme" are at their fixture commits
    And the configuration in "made" names "acme" and lists repos "alpha,beta" with setup off
    And nothing exists at "made/acme/repos/beta/setup-ran" under the workspace root
    When I run "niwa list" from the folder "made"
    Then the exit code is 0
    And the output contains "acme"

  @critical
  Scenario: make runs nothing a listed repository ships and trusts nothing in it
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "shipped" exists shipping a setup script, a hook and an MCP server that touch "ran"
    When I run "niwa workspace make --json --repo {repo:shipped} acme {root}/made" for workspace make
    Then the exit code is 0
    And the make stream for repos "shipped" ends with workspace "acme" in "made"
    And nothing exists at "made/acme/repos/shipped/ran" under the workspace root
    And nothing exists at "made/acme/ran" under the workspace root
    And nothing exists at "made/ran" under the workspace root
    And repo "shipped" in "made" instance "acme" is trusted nowhere and approves no MCP server

  @critical
  Scenario: make without --json uses an empty folder and prints nothing on standard output
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "alpha" exists with a commit
    And a source repo "beta" exists with a commit
    And an empty folder "made" exists under the workspace root
    When I run "niwa workspace make --repo {repo:alpha} --repo {repo:beta} acme {root}/made" for workspace make
    Then the exit code is 0
    And the output is empty
    And the error output contains "cloned alpha"
    And the error output contains "cloned beta"
    And the repos "alpha,beta" in "made" instance "acme" are at their fixture commits
    And the configuration in "made" names "acme" and lists repos "alpha,beta" with setup off

  @critical
  Scenario: make refuses a folder that isn't empty and leaves it alone
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "alpha" exists with a commit
    And an empty folder "made" exists under the workspace root
    And an empty folder "made/keep" exists under the workspace root
    When I run "niwa workspace make --json --repo {repo:alpha} acme {root}/made" for workspace make
    Then the exit code is 1
    And the output is one JSON document of kind "niwa.refusal/v1"
    And the refusal reason is "folder-not-empty"
    And nothing exists at "made/.niwa" under the workspace root

  @critical
  Scenario: a failed clone takes back what make made and leaves the registry as it was
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "alpha" exists with a commit
    And an empty folder "made" exists under the workspace root
    And the registry is kept as it is now
    When I run "niwa workspace make --json --repo {repo:alpha} --repo file://{root}/missing.git acme {root}/made" for workspace make
    Then the exit code is 1
    And the make stream ends with a failed clone and a failed refusal
    And the folder "made" under the workspace root is empty
    And the registry is as it was kept
    When I run "niwa workspace make --json --repo {repo:alpha} --repo file://{root}/missing.git acme {root}/fresh" for workspace make
    Then the exit code is 1
    And the make stream ends with a failed clone and a failed refusal
    And nothing exists at "fresh" under the workspace root
    And the registry is as it was kept

  @critical
  Scenario: init, create and create --json print what they printed before make existed
    Given a clean niwa environment
    And a local git server is set up
    When I run "niwa init acme" on the workspace root
    Then the run matches the golden file "create_goldens/init-named.golden"
    When I run "niwa create acme" on the workspace root
    Then the run matches the golden file "create_goldens/create.golden"
    When I run "niwa create --json acme" on the workspace root
    Then the run matches the golden file "create_goldens/create-json.golden"
