Feature: niwa watch stages a session for a newly accepted BRIEF
  With [watch] documents = true, each `niwa watch --once` pass also reads the
  default branch of every repository the workspace lists. The first pass
  records a baseline and stages nothing. A BRIEF that later moves from Draft
  to Accepted gets one contained session, but only under the OS sandbox: a
  document session holds a write path outside its instance, its koto store,
  so a pass with watch_sandbox = "off" reports it as needing the sandbox,
  launches nothing and leaves it pending for a sandboxed pass. A BRIEF whose
  next-stage document already exists, whose frontmatter can't be read, or
  whose file name isn't a topic, stages nothing.

  These scenarios run the compiled binary against a local bare repository, a
  fake forge that serves it over the GitHub API shapes the pass reads, and a
  fake claude on PATH. No network and no real Claude Code are needed, and no
  OS sandbox, so the passes run with watch_sandbox = "off". The sandboxed
  staging itself (its settings, its koto store and its launch) is covered by
  the internal/cli and internal/watch tests.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And the niwa machine config global table contains:
      """
      watch_sandbox = "off"
      """
    And a fake claude for dispatch that mints a new session per launch
    And a fake document forge serves the local git server
    And the repo "acme/app" has the file "docs/briefs/BRIEF-alpha.md" with:
      """
      ---
      status: Draft
      ---
      # Alpha
      MARKER-DO-NOT-FORWARD
      """
    And the repo "acme/app" has the file "docs/briefs/BRIEF-old.md" with:
      """
      ---
      status: Accepted
      ---
      # Old
      """

  @critical
  Scenario: baseline, then a Draft to Accepted move under watch_sandbox off is reported and left pending
    Given a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [groups.tools]

      [repos.app]
      url = "{repo:acme/app}"
      group = "tools"

      [watch]
      documents = true
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "recorded the baseline for acme/app"
    And the document state records "docs/briefs/BRIEF-alpha.md" as "observed"
    And the document state records "docs/briefs/BRIEF-old.md" as "observed"
    And 0 document sessions were staged
    Given the repo "acme/app" has the file "docs/briefs/BRIEF-alpha.md" with:
      """
      ---
      status: Accepted
      ---
      # Alpha
      MARKER-DO-NOT-FORWARD
      """
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "acme/app:docs/briefs/BRIEF-alpha.md is Accepted; not staged: a document session needs the OS sandbox"
    And 0 document sessions were staged
    And the document state records "docs/briefs/BRIEF-alpha.md" as "pending"
    And the document state records "docs/briefs/BRIEF-old.md" as "observed"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "acme/app:docs/briefs/BRIEF-alpha.md is Accepted; not staged: a document session needs the OS sandbox"
    And 0 document sessions were staged
    And the document state records "docs/briefs/BRIEF-alpha.md" as "pending"

  @critical
  Scenario: a document whose file name isn't a topic is reported and not staged
    Given a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [groups.tools]

      [repos.app]
      url = "{repo:acme/app}"
      group = "tools"

      [watch]
      documents = true
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the repo "acme/app" has the file "docs/briefs/BRIEF-Bad_Name.md" with:
      """
      ---
      status: Accepted
      ---
      """
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "acme/app:docs/briefs/BRIEF-Bad_Name.md is Accepted; not staged: the topic in its file name doesn't match"
    And the document state records "docs/briefs/BRIEF-Bad_Name.md" as "observed"
    And 0 document sessions were staged

  @critical
  Scenario: an existing PRD and unreadable frontmatter stage nothing
    Given a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [groups.tools]

      [repos.app]
      url = "{repo:acme/app}"
      group = "tools"

      [watch]
      documents = true
      """
    And the repo "acme/app" has the file "docs/briefs/BRIEF-beta.md" with:
      """
      ---
      status: Draft
      ---
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the repo "acme/app" has the file "docs/prds/PRD-alpha.md" with:
      """
      ---
      status: Draft
      ---
      """
    And the repo "acme/app" has the file "docs/briefs/BRIEF-alpha.md" with:
      """
      ---
      status: Accepted
      ---
      """
    And the repo "acme/app" has the file "docs/briefs/BRIEF-beta.md" with:
      """
      ---
      status: Accepted
      """
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "a later stage's document for this topic already exists"
    And the output contains "docs/briefs/BRIEF-beta.md has no readable status"
    And the document state records "docs/briefs/BRIEF-alpha.md" as "observed"
    And the document state records "docs/briefs/BRIEF-beta.md" as "observed"
    And 0 document sessions were staged

  @critical
  Scenario: with documents off, a pass makes no document calls and keeps no document state
    Given a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [groups.tools]

      [repos.app]
      url = "{repo:acme/app}"
      group = "tools"
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "nothing to stage"
    And the fake document forge received no document requests
    And the workspace has no document state
    And 0 document sessions were staged
