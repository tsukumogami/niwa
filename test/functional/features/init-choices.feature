Feature: an instance keeps the layers its workspace left out left out
  `niwa init --skip-global` makes a workspace that uses no personal config, and
  `niwa init --no-overlay` one that uses no workspace overlay. The choice stands
  in the workspace root's state. Whatever makes an instance copies it into the
  instance's own state, which is the one a later apply reads.

  Each row names the key the workspace left out and the key of the other layer,
  which has to be there: without it an empty file would pass.

  Background:
    Given a clean niwa environment
    And a local git server is set up
    And a source repo "myapp" exists
    And an overlay repo "myws-overlay" exists with body:
      """
      [env.vars]
      OVERLAY_KEY = "made-up"
      """
    And a personal overlay exists with body:
      """
      [global.env.vars]
      PERSONAL_KEY = "made-up"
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

  @critical
  Scenario Outline: an apply in an instance <route> made leaves out what <flag> left out
    When I run "niwa init --from {repo:myws} <flag>" from workspace root
    Then the exit code is 0
    When <route> makes the workspace's only instance
    Then the exit code is 0
    And the only instance's file "tools/myapp/.local.env" has "<kept>" and not "<left out>"
    When I run "niwa apply" in the workspace's only instance
    Then the exit code is 0
    And the only instance's file "tools/myapp/.local.env" has "<kept>" and not "<left out>"
    And this machine has <copy> copy of a workspace overlay

    Examples:
      | route               | flag          | kept         | left out     | copy |
      | niwa create         | --skip-global | OVERLAY_KEY  | PERSONAL_KEY | a    |
      | niwa create         | --no-overlay  | PERSONAL_KEY | OVERLAY_KEY  | no   |
      | niwa dispatch       | --skip-global | OVERLAY_KEY  | PERSONAL_KEY | a    |
      | niwa dispatch       | --no-overlay  | PERSONAL_KEY | OVERLAY_KEY  | no   |
      | a SessionStart hook | --skip-global | OVERLAY_KEY  | PERSONAL_KEY | a    |
      | a SessionStart hook | --no-overlay  | PERSONAL_KEY | OVERLAY_KEY  | no   |

  # The apply writes the clone's env file under the default name, and a worktree
  # copies it from the clone. Were the two to disagree on whether the personal
  # config counts, the worktree would look for .env.local, and no apply could
  # ever put it there.
  @critical
  Scenario: a worktree in a --skip-global instance sets up after an apply
    Given a personal overlay exists with body:
      """
      [global]
      env_output = ".env.local"

      [global.env.vars]
      PERSONAL_KEY = "made-up"
      """
    When I run "niwa init --from {repo:myws} --skip-global" from workspace root
    Then the exit code is 0
    When niwa create makes the workspace's only instance
    Then the exit code is 0
    When I run "niwa apply" in the workspace's only instance
    Then the exit code is 0
    When I call niwa worktree create for repo "myapp" with purpose "try" in instance "myws"
    Then the file ".local.env" in the last worktree contains "OVERLAY_KEY"
    And the file ".local.env" in the last worktree does not contain "PERSONAL_KEY"

  # What the guide tells a person with an instance from before create recorded
  # the choice. An apply there reads the layer, and niwa changes nothing about
  # that by itself. A reset takes the choice from the workspace root, not from
  # the instance it replaces.
  @critical
  Scenario Outline: niwa reset gives an older instance the choice of <flag>
    When I run "niwa init --from {repo:myws} <flag>" from workspace root
    Then the exit code is 0
    When niwa create makes the workspace's only instance
    Then the exit code is 0
    Given the instance "myws" was made before create recorded "<flag>"
    When I run "niwa apply" in the workspace's only instance
    Then the exit code is 0
    And the file "tools/myapp/.local.env" in instance "myws" contains "<left out>"
    When I run "niwa reset myws" from workspace root
    Then the exit code is 0
    And the only instance's file "tools/myapp/.local.env" has "<kept>" and not "<left out>"
    When I run "niwa apply" in the workspace's only instance
    Then the exit code is 0
    And the only instance's file "tools/myapp/.local.env" has "<kept>" and not "<left out>"

    Examples:
      | flag          | kept         | left out     |
      | --skip-global | OVERLAY_KEY  | PERSONAL_KEY |
      | --no-overlay  | PERSONAL_KEY | OVERLAY_KEY  |
