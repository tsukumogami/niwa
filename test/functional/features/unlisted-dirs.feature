@root-scope
Feature: a whole-workspace destroy judges the directories niwa doesn't list
  niwa destroy --workspace, and niwa destroy at the root of a workspace with no
  instances, used to remove every directory under the root that wasn't an
  instance without reading it. They now judge each such directory, as they
  judge each instance, and refuse when one holds a repository's unpushed work or
  a file niwa didn't write. A refusal removes nothing, puts every directory back
  under its own name, names each kept directory and offers no --force and no
  --discard-unpushed. A symlink is never followed.

  The suite's repositories are local bare repositories reached by file URL,
  which the rule's git calls refuse outside the test build, so each scenario
  admits them with NIWA_TEST_REMOVAL_FILE_REMOTES.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists with a commit
    And a config repo "cfg" exists with body:
      """
      [workspace]
      name = "myws"

      [groups.tools]

      [repos.myapp]
      url = "{repo:myapp}"
      group = "tools"
      """
    And I set env "NIWA_TEST_REMOVAL_FILE_REMOTES" to "1"
    When I run niwa init "team" from config repo "cfg"
    Then the exit code is 0

  @critical
  Scenario: an unlisted directory holding an unpushed commit keeps the whole workspace
    When I run "niwa create" from directory "." under workspace "team"
    Then the exit code is 0
    When a clone of repo "myapp" is made at "loose/myapp" under workspace root "team"
    And a commit nothing else holds is made in the clone at "loose/myapp" under workspace root "team"
    And I run "niwa destroy --workspace --confirm team" from directory "." under workspace "team"
    Then the exit code is 1
    And the error output contains "directory loose has no instance record"
    And the error output contains "nothing was destroyed"
    And the error output contains "remove it by hand"
    And the error output does not contain "--force"
    And the error output does not contain "--discard-unpushed"
    And the error output does not contain ".niwa-holding-"
    And the file "team/tools/myapp" exists under workspace root "team"
    And the file "loose/myapp/work.txt" exists under workspace root "team"
    And the workspace root "team" has a workspace.toml
    And no entry under workspace root "team" has a holding name

  @critical
  Scenario: a dot-named directory holding an unpushed commit keeps the whole workspace
    When I run "niwa create" from directory "." under workspace "team"
    Then the exit code is 0
    When a clone of repo "myapp" is made at ".scratch/myapp" under workspace root "team"
    And a commit nothing else holds is made in the clone at ".scratch/myapp" under workspace root "team"
    And I run "niwa destroy --workspace --confirm team" from directory "." under workspace "team"
    Then the exit code is 1
    And the error output contains "directory .scratch has no instance record"
    And the error output contains "nothing was destroyed"
    And the error output does not contain ".niwa-holding-"
    And the file "team/tools/myapp" exists under workspace root "team"
    And the file ".scratch/myapp/work.txt" exists under workspace root "team"
    And the workspace root "team" has a workspace.toml
    And no entry under workspace root "team" has a holding name

  @critical
  Scenario: a clean pushed clone with provisioning output goes with the workspace
    When I run "niwa create" from directory "." under workspace "team"
    Then the exit code is 0
    When a clone of repo "myapp" is made at "loose/myapp" under workspace root "team"
    And a file "loose/CLAUDE.md" is written under workspace root "team" with content "# context"
    And a file "loose/workspace-context.md" is written under workspace root "team" with content "context"
    And I run "niwa destroy --workspace --confirm team" from directory "." under workspace "team"
    Then the exit code is 0
    And the workspace "team" does not exist

  Scenario: a file outside provisioning in an unlisted directory keeps the workspace and is named
    When I run "niwa create" from directory "." under workspace "team"
    Then the exit code is 0
    When a clone of repo "myapp" is made at "loose/myapp" under workspace root "team"
    And a file "loose/CLAUDE.md" is written under workspace root "team" with content "# context"
    And a file "loose/notes.txt" is written under workspace root "team" with content "mine"
    And I run "niwa destroy --workspace --confirm team" from directory "." under workspace "team"
    Then the exit code is 1
    And the error output contains "notes.txt"
    And the error output contains "outside check"
    And the error output does not contain "--force"
    And the file "loose/notes.txt" exists under workspace root "team"
    And the file "team/tools/myapp" exists under workspace root "team"
    And no entry under workspace root "team" has a holding name

  Scenario: the empty-root destroy judges an unlisted directory too
    When a clone of repo "myapp" is made at "loose/myapp" under workspace root "team"
    And a commit nothing else holds is made in the clone at "loose/myapp" under workspace root "team"
    And I run "niwa destroy" from directory "." under workspace "team"
    Then the exit code is 1
    And the error output contains "directory loose has no instance record"
    And the error output contains "nothing was destroyed"
    And the error output does not contain "--force"
    And the file "loose/myapp/work.txt" exists under workspace root "team"
    And the workspace root "team" has a workspace.toml
    And no entry under workspace root "team" has a holding name

  Scenario: the empty-root destroy removes a root whose directories are clean
    When a clone of repo "myapp" is made at "loose/myapp" under workspace root "team"
    And I run "niwa destroy" from directory "." under workspace "team"
    Then the exit code is 0
    And the workspace "team" does not exist

  Scenario: a symlink under the root is not followed
    When I run "niwa create" from directory "." under workspace "team"
    Then the exit code is 0
    When a clone of repo "myapp" holding an unpushed commit is made outside the workspace and linked at "link" under workspace root "team"
    And I run "niwa destroy --workspace --confirm team" from directory "." under workspace "team"
    Then the exit code is 0
    And the workspace "team" does not exist
    And the clone made outside the workspace still holds its unpushed commit

  Scenario: a kept instance and a kept directory are both named and nothing is removed
    When I run "niwa create" from directory "." under workspace "team"
    Then the exit code is 0
    When a commit nothing else holds is made in the clone at "team/tools/myapp" under workspace root "team"
    And a clone of repo "myapp" is made at "loose/myapp" under workspace root "team"
    And a commit nothing else holds is made in the clone at "loose/myapp" under workspace root "team"
    And I run "niwa destroy --workspace --confirm team" from directory "." under workspace "team"
    Then the exit code is 1
    And the error output contains "instance team holds work"
    And the error output contains "directory loose has no instance record"
    And the error output does not contain "--force"
    And the error output does not contain "--discard-unpushed"
    And the file "team/tools/myapp/work.txt" exists under workspace root "team"
    And the file "loose/myapp/work.txt" exists under workspace root "team"

  Scenario: destroy --workspace still refuses --force
    When I run "niwa create" from directory "." under workspace "team"
    Then the exit code is 0
    When I run "niwa destroy --workspace --force" from directory "." under workspace "team"
    Then the exit code is not 0
    And the file "team/tools/myapp" exists under workspace root "team"
