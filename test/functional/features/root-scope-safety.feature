@root-scope
Feature: apply and destroy never take the whole workspace's scope by accident
  destroy acts on every instance when run at the workspace root, and so does
  apply when asked with --cascade. They used to get that scope from any
  directory under the root that isn't an instance, such as the
  half-provisioned directory an interrupted create leaves behind (issue #344),
  and a bare `destroy --force` at the root wiped every instance when its
  instance name went missing (issue #342). Both now refuse. At the root
  itself, a plain `niwa apply` refreshes the root only (issue #655), and
  `niwa apply --cascade` converges every instance.

  Runs offline against the localGitServer bare-repo fake; no GitHub access.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And a config repo "cfg" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    When I run niwa init "team" from config repo "cfg"
    Then the exit code is 0
    When I run "niwa create" from directory "." under workspace "team"
    Then the exit code is 0
    When I run "niwa create" from directory "." under workspace "team"
    Then the exit code is 0
    And the file "team/tools/myapp" exists under workspace root "team"
    And the file "team-2/tools/myapp" exists under workspace root "team"
    # What an interrupted create leaves: a directory with the instance's
    # .gitignore and shape and no .niwa/instance.json.
    Given an interrupted create left "team/team+-0000beef" in the workspace root

  @critical
  Scenario: apply from a stray directory under the root refuses and converges nothing
    When I remove "team/tools/myapp" under workspace root "team"
    And I remove "team-2/tools/myapp" under workspace root "team"
    And I run "niwa apply" from directory "team+-0000beef" under workspace "team"
    Then the exit code is not 0
    And the error output contains "is not an instance, a worktree, or the workspace root"
    And the error output contains "interrupted"
    When I run "niwa apply --instance team" from directory "team+-0000beef/tools" under workspace "team"
    Then the exit code is not 0
    And the error output contains "is not an instance, a worktree, or the workspace root"
    And the file "team/tools/myapp" does not exist under workspace root "team"
    And the file "team-2/tools/myapp" does not exist under workspace root "team"
    # --cascade from the root itself converges every instance.
    When I run "niwa apply --cascade" from directory "." under workspace "team"
    Then the exit code is 0
    And the file "team/tools/myapp" exists under workspace root "team"
    And the file "team-2/tools/myapp" exists under workspace root "team"

  @critical
  Scenario: root apply refreshes the root and skips instances
    When I remove "team/tools/myapp" under workspace root "team"
    And I remove "team-2/tools/myapp" under workspace root "team"
    And I run "niwa apply" from directory "." under workspace "team"
    Then the exit code is 0
    And the file ".claude/settings.json" exists under workspace root "team"
    And the file "team/tools/myapp" does not exist under workspace root "team"
    And the file "team-2/tools/myapp" does not exist under workspace root "team"
    And the error output contains "refreshed the workspace root only; 2 instances were not re-converged"
    And the error output contains "--cascade"
    When I run "niwa apply --no-cascade" from directory "." under workspace "team"
    Then the exit code is 0
    And the file "team/tools/myapp" does not exist under workspace root "team"
    And the error output does not contain "not re-converged"
    When I run "niwa apply --cascade --no-cascade" from directory "." under workspace "team"
    Then the exit code is not 0
    And the error output contains "cascade"
    And the error output contains "no-cascade"
    When I run "niwa apply --cascade" from directory "." under workspace "team"
    Then the exit code is 0
    And the file "team/tools/myapp" exists under workspace root "team"
    And the file "team-2/tools/myapp" exists under workspace root "team"
    And the error output does not contain "not re-converged"

  Scenario: a directory that was never an instance is refused without the interrupted-create hint
    Given a foreign directory "team/scratch/notes" exists in the workspace root
    When I run "niwa apply" from directory "scratch/notes" under workspace "team"
    Then the exit code is not 0
    And the error output contains "is not an instance, a worktree, or the workspace root"
    And the error output does not contain "interrupted"

  @critical
  Scenario: destroy from a stray directory under the root refuses, with or without --force
    When I run "niwa destroy" from directory "team+-0000beef" under workspace "team"
    Then the exit code is not 0
    And the error output contains "is not an instance, a worktree, or the workspace root"
    When I run "niwa destroy --force" from directory "team+-0000beef" under workspace "team"
    Then the exit code is not 0
    And the error output contains "is not an instance, a worktree, or the workspace root"
    When I run "niwa destroy --workspace --confirm team" from directory "team+-0000beef/tools" under workspace "team"
    Then the exit code is not 0
    And the file "team/tools/myapp" exists under workspace root "team"
    And the file "team-2/tools/myapp" exists under workspace root "team"

  @critical
  Scenario: a bare destroy --force at the root refuses and names the explicit form
    When I run "niwa destroy --force" from directory "." under workspace "team"
    Then the exit code is not 0
    And the error output contains "niwa destroy --workspace"
    And the file "team/tools/myapp" exists under workspace root "team"
    And the file "team-2/tools/myapp" exists under workspace root "team"
    And the workspace root "team" has a workspace.toml

  # The name --confirm checks is the workspace's effective name. `niwa init
  # "team"` overrides the config's name ("myws"), so the effective name here is
  # "team", and "myws" is the wrong one.
  @critical
  Scenario: destroy --workspace needs the workspace name before it removes anything
    When I run "niwa destroy --workspace" from directory "." under workspace "team"
    Then the exit code is not 0
    And the error output contains "--confirm team"
    When I run "niwa destroy --workspace --confirm myws" from directory "." under workspace "team"
    Then the exit code is not 0
    And the error output contains "does not match"
    And the file "team/tools/myapp" exists under workspace root "team"
    When I run "niwa destroy --workspace --confirm team" from directory "." under workspace "team"
    Then the exit code is 0
    And the workspace "team" does not exist

  # The teardown form scripts and coordinators rely on is unchanged: a named
  # instance destroyed from the workspace root, with or without --force.
  @critical
  Scenario: destroy of a named instance from the workspace root works unchanged, with and without --force
    When I run "niwa destroy --force team-2" from directory "." under workspace "team"
    Then the exit code is 0
    And the file "team-2" does not exist under workspace root "team"
    And the file "team/tools/myapp" exists under workspace root "team"
    When I run "niwa destroy team" from directory "." under workspace "team"
    Then the exit code is 0
    And the file "team" does not exist under workspace root "team"
    And the workspace root "team" has a workspace.toml
