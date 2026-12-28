Feature: Critical path: init, create, and apply
  End-to-end scenarios for the niwa workspace workflow using a local bare-repo
  server as a fake remote. No GitHub access required.

  Design: docs/designs/DESIGN-functional-test-critical-path.md

  # --- Happy path: full init → create → apply cycle ---

  @critical
  Scenario: happy path init, create, and apply with a source repo
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws" exists
    And the repo "tools/myapp" exists in instance "myws"
    When I run "niwa apply --cascade myws"
    Then the exit code is 0

  # --- Regression: create -2 must not fail due to missing ConfigSourceURL ---
  # Before the fix, create.go used instanceName ("myws-2") for the registry
  # lookup instead of configName ("myws"), leaving ConfigSourceURL empty on
  # second and subsequent instances.

  @critical
  Scenario: creating a second instance does not fail due to missing ConfigSourceURL
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws" exists
    When I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws-2" exists

  # --- Orphan cleanup: failed create must not leave a partial instance dir ---

  @critical
  Scenario: failed create cleans up the orphan instance directory
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.broken]
      url = "file:///nonexistent/does-not-exist.git"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is not 0
    And the instance "myws" does not exist

  # --- Overlay: convention discovery via file:// URL ---
  # DeriveOverlayURL now handles file:// URLs so that local bare-repo tests can
  # exercise the convention overlay path without a GitHub remote.

  @critical
  Scenario: init discovers overlay repo via convention URL and create applies it
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    And an overlay repo "myws-overlay" exists with body:
      """
      [env]
      [env.vars]
      NIWA_TEST_OVERLAY = "applied"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws" exists

  # --- .env.example source attribution appears in verbose status ---
  # SourceKindEnvExample sources are written into .local.env's Sources slice
  # during apply. niwa status --verbose must display ".env.example" as the
  # source label, not "vault" or "plaintext".

  @critical
  Scenario: apply with .env.example writes source attribution visible in verbose status
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    And I write "PORT=8080" to file ".env.example" in repo "tools/myapp" of instance "myws"
    When I run "niwa apply --cascade myws"
    Then the exit code is 0
    When I run "niwa status --verbose" from workspace "myws"
    Then the exit code is 0
    And the output contains ".env.example"
    And the output does not contain "vault://.env.example"
    And the output does not contain "plaintext://.env.example"

  # --- Idempotency: apply twice must both succeed ---

  @critical
  Scenario: apply is idempotent
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    When I run "niwa apply --cascade myws"
    Then the exit code is 0
    When I run "niwa apply --cascade myws"
    Then the exit code is 0

  # --- Regression: personal overlay scope must use config name, not instance name ---
  # Before the fix, runPipeline used cfg.Workspace.Name (already mutated to the
  # instance name "myws-2") for the personal overlay scope lookup, so the
  # [workspaces.myws.*] block was never found, required keys were not merged in,
  # and create failed with "required env keys not supplied".

  @critical
  Scenario: create second instance resolves personal overlay by config name not instance name
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [env.secrets.required]
      MY_KEY = "Required key supplied by personal overlay"
      """
    And a personal overlay exists with body:
      """
      [workspaces.myws.env.secrets]
      MY_KEY = "plaintext-value"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws" exists
    When I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws-2" exists

  # --- clone-output-ux: --no-progress produces clean append-only output ---
  # Ensures that when --no-progress is passed, the Reporter is constructed in
  # non-TTY mode and the resulting stderr is free of ANSI escape sequences.

  @critical
  Scenario: niwa apply --no-progress produces clean line-by-line output
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    When I run "niwa apply myws --no-progress"
    Then the exit code is 0
    And the error output does not contain an ANSI escape sequence

  # --- clone-output-ux: git error messages surface through Reporter on failure ---
  # Ensures that clone failures expose git's own diagnostic text ("fatal:") so
  # users see actionable information rather than a bare exit-status error.

  @critical
  Scenario: clone failure surfaces git diagnostic text rather than exit status
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.broken]
      url = "file:///nonexistent/does-not-exist.git"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is not 0
    And the error output contains "fatal:"

  # --- clone-output-ux: overlay sync produces no output (privacy) ---
  # The overlay repo name and URL must not appear in apply output because the
  # overlay repo name typically encodes the user's identity or organisation.

  @critical
  Scenario: overlay repo name and URL do not appear in apply output
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    And an overlay repo "myws-overlay" exists with body:
      """
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa apply myws"
    Then the exit code is 0
    And the error output does not contain "myws-overlay"

  # --- One-time notice suppression ---
  # The provider-shadow notice must appear on the first create for a workspace
  # but be suppressed on all subsequent creates in the same workspace. The
  # disclosure is stored in the workspace root state (.niwa/instance.json at
  # the workspace root), shared by all instances.

  @critical
  Scenario: provider-shadow notice appears on first create and is suppressed on subsequent creates
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [vault.provider]
      kind = "infisical"
      project = "dummy-team-project"
      """
    And a personal overlay exists with body:
      """
      [global.vault.provider]
      kind = "infisical"
      project = "dummy-personal-project"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    And the error output contains "shadowed provider"
    When I run "niwa create myws"
    Then the exit code is 0
    And the error output does not contain "shadowed provider"

  # --- Instance numbering: foreign directory is warned once, valid instances are silent ---
  # A foreign (non-niwa) directory at a numbered slot must produce exactly one
  # warning for that slot and must not produce a warning for valid instances
  # created afterwards.

  @critical
  Scenario: foreign directory at numbered slot warns once and subsequent creates are silent
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws" exists
    And a foreign directory "myws-2" exists in the workspace root
    When I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws-3" exists
    And the error output contains "myws-2: directory exists but is not a valid niwa instance"
    And the error output does not contain "myws-3: directory exists"
    When I run "niwa create myws"
    Then the exit code is 0
    And the instance "myws-4" exists
    And the error output contains "myws-2: directory exists but is not a valid niwa instance"
    And the error output does not contain "myws-3: directory exists"
    And the error output does not contain "myws-4: directory exists"

  # --- Regression: a failing setup script must explain itself (issue #239) ---
  # Setup-script output was routed through Reporter.Status, which is a no-op off
  # a TTY and transient on one, so a script that failed on every apply took its
  # explanation with it. The failure surfaced only as a deferred warning printed
  # below a summary that said the apply succeeded.

  @critical
  Scenario: a failing setup script streams its output and is counted below the summary
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    And the repo "tools/myapp" exists in instance "myws"
    When I write an executable file "scripts/setup/01-deps.sh" in repo "tools/myapp" of instance "myws" with body:
      """
      #!/bin/sh
      echo "installing dependencies"
      echo "cannot find the foo toolchain" >&2
      exit 1
      """
    And I run "niwa apply --cascade myws"
    Then the exit code is 0
    And the error output contains "running setup script myapp/01-deps.sh"
    And the error output contains "[myapp/01-deps.sh] installing dependencies"
    And the error output contains "[myapp/01-deps.sh] cannot find the foo toolchain"
    And the error output contains "setup incomplete for 1 repo: myapp"
    And the instance "myws" exists
    And the file ".niwa/instance.json" exists in instance "myws"

  # --- Regression: a failed create must not delete a setup script's work (issue #2022) ---
  # The setup script commits, then removes a file niwa wrote, so the create fails
  # after the scripts, where it hashes its own files. The folder used to go with
  # the commit in it.

  @critical
  Scenario: a create that fails after a setup script committed keeps the folder
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with the setup script:
      """
      #!/bin/sh
      set -e
      echo work > work.txt
      git add work.txt
      git -c user.name=t -c user.email=t@example.com commit -q -m "setup work"
      rm "$NIWA_INSTANCE_ROOT/workspace-context.md"
      """
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 1
    And the error output contains "niwa kept the folder"
    And the error output contains "tools/myapp"
    And the error output contains "niwa destroy myws"
    And the last commit in repo "tools/myapp" of instance "myws" is "setup work"

  @critical
  Scenario: a create that fails after a setup script that left nothing removes the folder
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with the setup script:
      """
      #!/bin/sh
      rm "$NIWA_INSTANCE_ROOT/workspace-context.md"
      """
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 1
    And the instance "myws" does not exist

  # --- Regression: apply must not delete files in a repo folder that isn't a clone ---
  # The config gains a repo whose folder already holds a person's files. Apply
  # used to clear the folder after a first failed clone and clone into it.

  @critical
  Scenario: apply keeps the files in a repo folder that isn't a git clone
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    When I run "niwa create myws"
    Then the exit code is 0
    When I write an executable file "notes/work.txt" in repo "tools/myapp" of instance "myws" with body:
      """
      my work
      """
    And the config repo "myws" is force-pushed to:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    And I run "niwa apply --cascade myws"
    Then the exit code is not 0
    And the error output contains "tools/myapp has files in it but isn't a git clone"
    And the file "tools/myapp/notes/work.txt" in instance "myws" contains "my work"
    And the file "tools/myapp/.git" does not exist in instance "myws"
