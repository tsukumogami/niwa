Feature: niwa observe at-login starts the session watcher at login
  `niwa observe at-login on` installs one login item for the user, which runs
  `niwa observe ensure` once at login. These scenarios run the compiled
  binary against a fake cron-only host on PATH, so the item is an @reboot
  line in a marked block of a crontab kept under the scenario's HOME, and its
  first run is the line's own command. No session is watched, so that run
  starts no watcher.

  @critical
  Scenario: on, status and off with cron, beside a watch schedule
    Given a clean niwa environment
    And a registered workspace "myws" exists
    And the niwa machine config global table contains:
      """
      watch_sandbox = "off"
      """
    And a fake cron-only scheduler host is on PATH
    And the fake crontab holds "MAILTO=me\n"
    When I run "niwa observe at-login off" at a terminal
    Then the exit code is 0
    And the output contains "already off"
    When I run "niwa observe at-login on" at a terminal
    Then the exit code is 0
    And the output contains "The login item is on (cron)"
    And the fake crontab contains "MAILTO=me"
    And the fake crontab contains "# niwa observe at-login begin"
    And the fake crontab contains "@reboot "
    And the fake crontab contains "observe ensure --at-login"
    And the session watcher's armed marker is absent
    When I run "niwa watch schedule install --allow-uncontained" from workspace "myws"
    Then the exit code is 0
    When I run "niwa watch schedule status" from workspace "myws"
    Then the exit code is 0
    And the output contains "Schedule myws-"
    And the output does not contain "at-login"
    When I run "niwa watch schedule remove" from workspace "myws"
    Then the exit code is 0
    And the fake crontab does not contain "niwa watch schedule"
    When I run "niwa observe at-login status" from workspace "myws"
    Then the exit code is 0
    And the output contains "The login item is on (cron)"
    When I run "niwa observe at-login off" at a terminal
    Then the exit code is 0
    And the output contains "The login item is off"
    And the fake crontab contains "MAILTO=me"
    And the fake crontab does not contain "niwa observe at-login"

  @critical
  Scenario: a dispatched session can't turn the login item on or off
    Given a clean niwa environment
    And a registered workspace "myws" exists
    And a fake cron-only scheduler host is on PATH
    When I run "niwa observe at-login on" at a terminal as a dispatched session, typing any code it shows
    Then the exit code is 1
    And the output contains "agent session"
    And the fake crontab does not contain "niwa observe at-login"
    When I run "niwa observe at-login off" at a terminal as a dispatched session, typing any code it shows
    Then the exit code is 1
    And the output contains "agent session"

  @critical
  Scenario: ensure with nothing watched does nothing
    Given a clean niwa environment
    When I run "niwa observe ensure"
    Then the exit code is 0
    And the output does not contain "session watcher"
