Feature: niwa dispatch: a caller's launch environment
  `niwa dispatch --environment <file|->` reads a JSON document naming PATH
  directories and plugin directories. The PATH directories go first on the
  worker's PATH, ahead of niwa's own, in its process environment and in the
  settings document's env block. Each plugin directory is passed to Claude
  Code as its own --plugin-dir pair after the settings document. The launch
  record keeps both lists and the PATH they were put in front of, so
  `niwa resume` starts the worker with the same ones. A dispatch without
  --environment launches what it always did.

  The fake claude records the launch argv and its own PATH, and the steps
  read the settings document out of the argv.

  @launch-environment
  Scenario: a worker gets the caller's PATH and plugin directories and keeps them across a resume
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    And a launch environment naming a PATH directory and the plugin "carried"
    When I dispatch "carry-env" with the launch environment from the workspace root
    Then the exit code is 0
    And a dispatch instance was created with a well-formed instance file
    And the fake claude's last launch carried the launch environment
    And the launch record carries the launch environment
    When the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" has exited
    And I destroy the dispatch instance from the workspace root with ""
    Then the exit code is 0
    And no dispatch instance remains
    Given the Claude transcript of the dispatch session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" is kept
    When I run "niwa resume e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" from the workspace root
    Then the exit code is 0
    And the output contains "Resumed session e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    And the fake claude's last launch resumed session "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    And the fake claude's last launch carried the launch environment
    Given a fake claude for dispatch with session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2"
    When I run "niwa dispatch plain --detach" from the workspace root
    Then the exit code is 0
    And the fake claude's last launch carried no launch environment
    And the launch record of session "e2e2e2e2-e2e2-4e2e-8e2e-e2e2e2e2e2e2" has no launch environment

  # Every refusal comes before dispatch creates anything, so the workspace
  # root holds what it held before and no instance is left to roll back.
  # The message names the field and the entry or directory, prints a control
  # character escaped, and never repeats a long input whole.
  @launch-environment
  Scenario Outline: a launch environment that is <kind> is refused before anything is created
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "e3e3e3e3-e3e3-4e3e-8e3e-e3e3e3e3e3e3"
    And a launch environment that is <kind>
    And I record the workspace root entries
    When I dispatch "bad-env" with the launch environment as JSON from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "<names>"
    And the error output contains "<says>"
    And the error output holds no control character
    And the error output is shorter than 2000 bytes
    And no dispatch instance remains
    And the workspace root entries are unchanged

    Examples:
      | kind                                              | names                   | says                                         |
      | a file that can't be read                         | environment.json        | permission denied                            |
      | a FIFO                                            | environment.json        | is not a regular file                        |
      | an empty file                                     | --environment           | the document is empty                        |
      | invalid JSON                                      | --environment           | must be a JSON object                        |
      | a JSON array                                      | --environment           | must be a JSON object                        |
      | a document with an unknown field                  | --environment           | hooks                                        |
      | a document with a field of the wrong type         | --environment           | list of strings                              |
      | a document over 64 KiB                            | --environment           | larger than 65536 bytes                      |
      | an empty entry                                    | path holds              | an empty entry                               |
      | a relative entry                                  | path entry              | relative/bin                                 |
      | an entry holding a colon                          | path entry              | /opt/tools/bin:/opt/more                     |
      | an entry holding a NUL byte                       | path entry              | /opt/tools\x00bin                            |
      | an entry holding an escape sequence               | plugin_dirs entry       | /opt/tools\x1b[2J                            |
      | an entry holding a DEL character                  | plugin_dirs entry       | /opt/tools\x7f                               |
      | a long entry holding a control character          | path entry              | must not contain a NUL or control character  |
      | a repeated entry                                  | path entry              | is listed more than once                     |
      | a missing directory                               | path directory          | doesn't exist                                |
      | a regular file                                    | path directory          | is not a directory                           |
      | a dangling symlink                                | path directory          | doesn't exist                                |
      | a directory writable by everyone                  | path directory          | is writable by everyone                      |
      | a directory that can't be read                    | path directory          | can't be opened                              |
      | a plugin directory with no manifest               | plugin_dirs directory   | has no .claude-plugin/plugin.json            |
      | a plugin directory whose manifest gives no name   | plugin_dirs directory   | gives no name                                |
      | a plugin directory whose manifest is a directory  | plugin_dirs directory   | is not a regular file                        |
      | two plugin directories naming one plugin          | plugin_dirs directories | both name the plugin                         |

  @launch-environment
  Scenario: an empty standard input given as "-" is refused before anything is created
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5"
    And I record the workspace root entries
    When I run "niwa dispatch bad-env --environment - --detach --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "the document is empty"
    And no dispatch instance remains
    And the workspace root entries are unchanged

  # A Codex worker has no way to carry a launch environment, so the document
  # is refused whatever it holds. A Codex dispatch without one is unchanged.
  @launch-environment
  Scenario: a Codex dispatch with a launch environment is refused, and one without runs as before
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake codex for dispatch with session "01b00000-0000-7000-8000-0000000e1e1e"
    And a launch environment naming a PATH directory and the plugin "carried"
    And I record the workspace root entries
    When I dispatch "codex-env" with the launch environment as JSON using the codex harness from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "can't carry a launch environment"
    And no dispatch instance remains
    And the workspace root entries are unchanged
    When I run "niwa dispatch some-task --detach --harness codex" from the workspace root
    Then the exit code is 0
    And the dispatch mapping for session "01b00000-0000-7000-8000-0000000e1e1e" records agent "codex"

  # Resume and retask run dispatch's directory checks again on what the
  # launch record holds, before they launch or wake anything.
  @launch-environment
  Scenario Outline: resume and retask refuse a recorded <which> directory that <change>
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4"
    And a launch environment naming a PATH directory and the plugin "carried"
    When I dispatch "carry-env" with the launch environment from the workspace root
    Then the exit code is 0
    When the launch environment's <which> directory <change>
    And the fake claude's last launch is forgotten
    And I run "niwa resume e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4 --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "<field> directory"
    And the error output contains "<says>"
    And the fake claude was not launched
    When I run "niwa retask e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4 follow-up --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "environment-unusable"
    And the error output contains "<field> directory"
    And the error output contains "<says>"
    And the fake claude was not launched

    Examples:
      | which  | change                       | field       | says                    |
      | PATH   | is removed                   | path        | doesn't exist           |
      | plugin | is removed                   | plugin_dirs | doesn't exist           |
      | PATH   | is made writable by everyone | path        | is writable by everyone |
      | plugin | is made writable by everyone | plugin_dirs | is writable by everyone |

  # Resume admits the recorded PATH only as the recorded directories, ":",
  # and the recorded base PATH, in the environment and in the settings
  # document alike.
  @launch-environment
  Scenario Outline: resume refuses a recorded PATH in its <where> changed by <change>
    Given a clean niwa environment
    And a local git server is set up
    And a config repo "myws" exists with body:
      """
      [workspace]
      name = "myws"
      """
    When I run niwa init from config repo "myws"
    Then the exit code is 0
    Given a fake claude for dispatch with session "e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6"
    And a launch environment naming a PATH directory and the plugin "carried"
    When I dispatch "carry-env" with the launch environment from the workspace root
    Then the exit code is 0
    When the launch record's PATH in its <where> is changed by <change>
    And the fake claude's last launch is forgotten
    And I run "niwa resume e6e6e6e6-e6e6-4e6e-8e6e-e6e6e6e6e6e6 --json" from the workspace root
    Then the exit code is not 0
    And the refusal reason is "invalid-record"
    And the error output contains "PATH"
    And the fake claude was not launched

    Examples:
      | where             | change        |
      | environment       | an added tail |
      | environment       | a near-match  |
      | settings document | an added tail |
      | settings document | a near-match  |
