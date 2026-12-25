Feature: niwa watch schedule runs watcher passes on an OS timer
  `niwa watch schedule install` picks the cron driver on a host whose
  `systemctl --user` doesn't answer, runs the crontab line's own command once
  as its proof, and writes the marked block only after the proof's verdict.
  `status --json` reports the schedule, and `remove` takes the block out and
  keeps every other crontab line.

  These scenarios run the compiled binary against a fake scheduler host on
  PATH: systemctl fails, crontab reads and writes a file under the scenario's
  HOME, gh prints a token and Claude Code reports no daemon, so the first
  pass waits and install arms the block.

  @critical
  Scenario: install with cron against a fake crontab, then status and remove
    Given a clean niwa environment
    And a registered workspace "myws" exists
    And the niwa machine config global table contains:
      """
      watch_sandbox = "off"
      """
    And a fake cron-only scheduler host is on PATH
    And the fake crontab holds "MAILTO=me\n"
    When I run "niwa watch schedule install --allow-uncontained" from workspace "myws"
    Then the exit code is not 0
    And the error output contains "only in the OS sandbox"
    And the fake crontab does not contain "niwa watch schedule"
    Given the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    When I run "niwa watch schedule install" from workspace "myws"
    Then the exit code is 0
    And the output contains "reviews start once Claude Code is open"
    And the fake crontab contains "MAILTO=me"
    And the fake crontab contains "# niwa watch schedule myws-"
    And the fake crontab contains "watch --once --scheduled"
    And the fake crontab does not contain "gho_faketoken"
    When I run "niwa watch schedule status --json" from workspace "myws"
    Then the exit code is 0
    And the output contains "niwa.watch.schedule.status/v1"
    And the output contains "cron"
    And the output contains "waiting"
    When I run "niwa watch schedule remove" from workspace "myws"
    Then the exit code is 0
    And the output contains "Removed schedule myws-"
    And the fake crontab contains "MAILTO=me"
    And the fake crontab does not contain "niwa watch schedule"

  @critical
  Scenario: install refuses when Claude Code gives no readable version, and leaves the crontab as it was
    Given a clean niwa environment
    And a registered workspace "myws" exists
    And the niwa machine config global table contains:
      """
      watch_sandbox = "required"
      """
    And a fake cron-only scheduler host is on PATH
    And the fake scheduler host's claude gives no readable version
    And the fake crontab holds "MAILTO=me\n"
    When I run "niwa watch schedule install" from workspace "myws"
    Then the exit code is 1
    And the error output contains "the Claude Code version can't be read from claude --version"
    And the fake crontab contains "MAILTO=me"
    And the fake crontab does not contain "niwa"
