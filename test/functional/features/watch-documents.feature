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

      [watch.document_session]
      plugin = "fixture-flow"
      command = "next-stage"

      [[watch.document_kinds]]
      prefix = "BRIEF-"
      directories = ["docs/briefs"]
      watched = true

      [[watch.document_kinds]]
      prefix = "PRD-"
      directories = ["docs/prds"]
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

  # The scenarios that stage a document run with watch_sandbox = "required"
  # and stand-ins that pass the capability probe: a document session needs
  # the OS sandbox, and the fake claude runs nothing in it. The session's
  # prompt runs the command [watch.document_session] names, of the plugin it
  # names (a fixture here: niwa knows no plugin of its own), so the workspace
  # declares that plugin from a local marketplace repo, and the launch carries
  # the copy apply placed as a plugin directory, with no user-level plugin
  # setting.
  @critical
  Scenario: a review that fills the cap defers an accepted document, and the next pass stages it
    Given stand-ins for the OS sandbox and a koto in the document session range are on PATH
    And the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      watch_max_staged = 1
      """
    And the repo "acme/mkt" has the file ".claude-plugin/marketplace.json" with:
      """
      {"name":"wf-market","plugins":[{"name":"fixture-flow","source":"./plugins/fixture-flow"}]}
      """
    And the repo "acme/mkt" has the file "plugins/fixture-flow/.claude-plugin/plugin.json" with:
      """
      {"name":"fixture-flow","version":"0.1.0"}
      """
    And the repo "acme/mkt" has the file "plugins/fixture-flow/skills/next-stage/SKILL.md" with:
      """
      ---
      name: next-stage
      ---
      """
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [groups.tools]

      [claude]
      plugins = ["fixture-flow@wf-market"]

      [[claude.marketplaces]]
      source = "repo:mkt/.claude-plugin/marketplace.json"

      [repos.app]
      url = "{repo:acme/app}"
      group = "tools"

      [repos.mkt]
      url = "{repo:acme/mkt}"
      group = "tools"

      [watch]
      documents = true

      [watch.document_session]
      plugin = "fixture-flow"
      command = "next-stage"

      [[watch.document_kinds]]
      prefix = "BRIEF-"
      directories = ["docs/briefs"]
      watched = true

      [[watch.document_kinds]]
      prefix = "PRD-"
      directories = ["docs/prds"]
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "recorded the baseline for acme/app"
    Given a live staged review session for "acme/app#1" holds a place
    And the repo "acme/app" has the file "docs/briefs/BRIEF-alpha.md" with:
      """
      ---
      status: Accepted
      ---
      # Alpha
      """
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "niwa watch: documents: deferred acme/app:docs/briefs/BRIEF-alpha.md: the staged-agent cap and the per-pass bound leave no room this pass; left pending for a later pass"
    And 0 document sessions were staged
    And the document state records "docs/briefs/BRIEF-alpha.md" as "pending"
    Given the staged review session for "acme/app#1" has ended
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "niwa watch: staged document session for acme/app:docs/briefs/BRIEF-alpha.md"
    And 1 document session was staged
    And the document state records "docs/briefs/BRIEF-alpha.md" as "staged"
    And the fake claude's last launch passed the plugin directories "fixture-flow"

  # The staging rule isn't BRIEF-only: any kind the layout marks watched
  # stages the next stage when one of its documents is accepted and no later
  # kind's document for its topic exists.
  @critical
  Scenario: an accepted PRD stages the next stage when the layout watches the PRD kind
    Given stand-ins for the OS sandbox and a koto in the document session range are on PATH
    And the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And the repo "acme/mkt" has the file ".claude-plugin/marketplace.json" with:
      """
      {"name":"wf-market","plugins":[{"name":"fixture-flow","source":"./plugins/fixture-flow"}]}
      """
    And the repo "acme/mkt" has the file "plugins/fixture-flow/.claude-plugin/plugin.json" with:
      """
      {"name":"fixture-flow","version":"0.1.0"}
      """
    And the repo "acme/mkt" has the file "plugins/fixture-flow/skills/next-stage/SKILL.md" with:
      """
      ---
      name: next-stage
      ---
      """
    And the repo "acme/app" has the file "docs/prds/PRD-gamma.md" with:
      """
      ---
      status: Draft
      ---
      # Gamma
      """
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [groups.tools]

      [claude]
      plugins = ["fixture-flow@wf-market"]

      [[claude.marketplaces]]
      source = "repo:mkt/.claude-plugin/marketplace.json"

      [repos.app]
      url = "{repo:acme/app}"
      group = "tools"

      [repos.mkt]
      url = "{repo:acme/mkt}"
      group = "tools"

      [watch]
      documents = true

      [watch.document_session]
      plugin = "fixture-flow"
      command = "next-stage"

      [[watch.document_kinds]]
      prefix = "BRIEF-"
      directories = ["docs/briefs"]
      watched = true

      [[watch.document_kinds]]
      prefix = "PRD-"
      directories = ["docs/prds"]
      watched = true

      [[watch.document_kinds]]
      prefix = "DESIGN-"
      directories = ["docs/designs"]
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "recorded the baseline for acme/app"
    And the document state records "docs/prds/PRD-gamma.md" as "observed"
    And 0 document sessions were staged
    Given the repo "acme/app" has the file "docs/prds/PRD-gamma.md" with:
      """
      ---
      status: Accepted
      ---
      # Gamma
      """
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "niwa watch: staged document session for acme/app:docs/prds/PRD-gamma.md"
    And 1 document session was staged
    And the document state records "docs/prds/PRD-gamma.md" as "staged"
    And the fake claude's last launch passed the plugin directories "fixture-flow"

  @critical
  Scenario: a workspace that doesn't declare the workflow plugin refuses the stage, naming the plugin
    Given stand-ins for the OS sandbox and a koto in the document session range are on PATH
    And the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [groups.tools]

      [repos.app]
      url = "{repo:acme/app}"
      group = "tools"

      [watch]
      documents = true

      [watch.document_session]
      plugin = "fixture-flow"
      command = "next-stage"

      [[watch.document_kinds]]
      prefix = "BRIEF-"
      directories = ["docs/briefs"]
      watched = true

      [[watch.document_kinds]]
      prefix = "PRD-"
      directories = ["docs/prds"]
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    Given the repo "acme/app" has the file "docs/briefs/BRIEF-alpha.md" with:
      """
      ---
      status: Accepted
      ---
      # Alpha
      """
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is not 0
    And the output contains "which provides its /fixture-flow:next-stage command, but the workspace config doesn't declare it in [claude] plugins"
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

      [watch.document_session]
      plugin = "fixture-flow"
      command = "next-stage"

      [[watch.document_kinds]]
      prefix = "BRIEF-"
      directories = ["docs/briefs"]
      watched = true

      [[watch.document_kinds]]
      prefix = "PRD-"
      directories = ["docs/prds"]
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

      [watch.document_session]
      plugin = "fixture-flow"
      command = "next-stage"

      [[watch.document_kinds]]
      prefix = "BRIEF-"
      directories = ["docs/briefs"]
      watched = true

      [[watch.document_kinds]]
      prefix = "PRD-"
      directories = ["docs/prds"]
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

  # niwa holds no document layout of its own. documents = true with no
  # [watch.document_session] and [[watch.document_kinds]] leaves the source
  # off, and every pass that would have run it says why.
  @critical
  Scenario: documents on with no layout in the config is off, and each pass says why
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
      reviews = false
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "niwa watch: documents: off: [watch] documents = true, but the workspace config has no [watch.document_session] and [[watch.document_kinds]]"
    Given the repo "acme/app" has the file "docs/briefs/BRIEF-alpha.md" with:
      """
      ---
      status: Accepted
      ---
      """
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "niwa watch: documents: off: [watch] documents = true, but the workspace config has no [watch.document_session] and [[watch.document_kinds]]"
    And the fake document forge received no document requests
    And the workspace has no document state
    And 0 document sessions were staged

  # The planted draft is discarded with niwa watch decide under a stub koto,
  # which seals its live/ store. The next pass removes live/, destroys the
  # instance and deletes the record, and keeps decided/ with the decision.
  @critical
  Scenario: a discarded draft's instance and live store are gone after the next pass, and its decided copy remains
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

      [watch.document_session]
      plugin = "fixture-flow"
      command = "next-stage"

      [[watch.document_kinds]]
      prefix = "BRIEF-"
      directories = ["docs/briefs"]
      watched = true

      [[watch.document_kinds]]
      prefix = "PRD-"
      directories = ["docs/prds"]
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given a staged document session "doc_briefs_alpha-0a1b2c3d" in the workspace waits on its question under a stub koto
    When I run "niwa watch decide doc_briefs_alpha-0a1b2c3d discard" from the workspace root
    Then the exit code is 0
    And the output contains "discarded acme/app:docs/briefs/BRIEF-alpha.md"
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "niwa watch: removed the live koto store of staged document session for acme/app:docs/briefs/BRIEF-alpha.md (handle doc_briefs_alpha-0a1b2c3d)"
    And the output contains "niwa watch: discarding staged document session for acme/app:docs/briefs/BRIEF-alpha.md (handle doc_briefs_alpha-0a1b2c3d): its draft was discarded"
    And the discarded draft "doc_briefs_alpha-0a1b2c3d" in the workspace has no record, instance or live store, and its decided store remains

  # [watch] reviews turns the review source off the way documents turns the
  # document source on. Unset, it is on, as it always was, so a workspace
  # that sets only documents = true still gets reviews and documents both.
  # The forge serves the PRs below as requesting the developer's review.
  @critical @watch-reviews-switch
  Scenario: a documents-only workspace stages no review across passes with PRs requesting review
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
      reviews = false

      [watch.document_session]
      plugin = "fixture-flow"
      command = "next-stage"

      [[watch.document_kinds]]
      prefix = "BRIEF-"
      directories = ["docs/briefs"]
      watched = true
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the fake document forge also requests my review on "acme/app" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
      | 2      | 2026-12-02T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And 0 review sessions were staged
    And the output does not contain "staged review for"
    And the output contains "recorded the baseline for acme/app"
    Given the repo "acme/app" has the file "docs/briefs/BRIEF-alpha.md" with:
      """
      ---
      status: Accepted
      ---
      # Alpha
      """
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And 0 review sessions were staged
    And the output does not contain "staged review for"
    And the output contains "acme/app:docs/briefs/BRIEF-alpha.md is Accepted; not staged: a document session needs the OS sandbox"
    And the fake document forge received no review search

  @critical @watch-reviews-switch
  Scenario Outline: a workspace with documents on and reviews <reviews key> stages its reviews as before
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
      <reviews line>

      [watch.document_session]
      plugin = "fixture-flow"
      command = "next-stage"

      [[watch.document_kinds]]
      prefix = "BRIEF-"
      directories = ["docs/briefs"]
      watched = true
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the fake document forge also requests my review on "acme/app" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
      | 2      | 2026-12-02T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "recorded the baseline for acme/app"
    And the output contains "staged review for acme/app#1"
    And the output contains "staged review for acme/app#2"
    And 2 review sessions were staged

    Examples:
      | reviews key | reviews line   |
      | unset       |                |
      | true        | reviews = true |

  @critical @watch-reviews-switch
  Scenario: a workspace with reviews = true and documents off stages reviews and reads no document
    Given a config repo "ws" exists with body:
      """
      [workspace]
      name = "ws"

      [groups.tools]

      [repos.app]
      url = "{repo:acme/app}"
      group = "tools"

      [watch]
      reviews = true
      """
    When I run niwa init from config repo "ws"
    Then the exit code is 0
    Given the fake document forge also requests my review on "acme/app" PRs:
      | number | created_at           | draft |
      | 1      | 2026-12-01T09:00:00Z | false |
    When I run "niwa watch --once" from the workspace root
    Then the exit code is 0
    And the output contains "staged review for acme/app#1"
    And 1 review session was staged
    And the fake document forge received no document requests
