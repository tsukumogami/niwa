Feature: niwa observe alert: a session waiting on a person reaches the person
  `niwa observe alert set` keeps an ntfy route in
  $HOME/.niwa/observer/watched/alert-route, readable by its owner only, and
  starts a session watcher when none runs. With a route set, the watcher
  reads every live session the runner's listing shows, dispatched or not,
  records one it didn't dispatch with watched false, and sends an alert when
  a session waits on a permission prompt or a question dialog.

  The route points at a local TLS stand-in for an ntfy server, trusted
  through SSL_CERT_FILE, so no scenario reaches a real one.

  @critical
  Scenario: a route set with no dispatch alerts on an undispatched session's question
    Given a clean niwa environment
    And a fake claude for dispatch with session "0b5e0b5e-0000-4000-8000-0000000000a1"
    And an ntfy stand-in is listening
    And a session niwa didn't dispatch, "0a1e0a1e-0000-4000-8000-0000000000a2", waits on a question dialog in "/work/payments-api" asking "Deploy to staging now?"
    When I set the alert route to the ntfy stand-in with "--include-text"
    Then the exit code is 0
    And the output does not contain the ntfy stand-in's topic
    And the alert route file is readable by its owner only
    And exactly 1 session watcher is running
    And the ntfy stand-in gets an alert containing "0a1e0a1e" and "Deploy to staging now?"
    And the ntfy stand-in gets an alert containing "/work/payments-api" and "question dialog"
    And the session watcher's log records session "0a1e0a1e-0000-4000-8000-0000000000a2" with watched false

  @critical
  Scenario: a restarted watcher sends no second first alert, and a wait that ends sends one cleared message
    Given a clean niwa environment
    And a fake claude for dispatch with session "0b5e0b5e-0000-4000-8000-0000000000b1"
    And an ntfy stand-in is listening
    And a session niwa didn't dispatch, "0a1e0a1e-0000-4000-8000-0000000000b2", waits on a question dialog in "/work/billing" asking "Merge the migration?"
    When I set the alert route to the ntfy stand-in with "--withhold-text"
    Then the exit code is 0
    And the ntfy stand-in gets an alert containing "0a1e0a1e" and "question dialog"
    When the session watcher is restarted by a niwa command and makes a pass
    Then the ntfy stand-in has received exactly 1 alert
    When the fake claude stops listing session "0a1e0a1e-0000-4000-8000-0000000000b2"
    And the session watcher is restarted by a niwa command and makes a pass
    Then the ntfy stand-in has received exactly 2 alerts
    And the ntfy stand-in's last alert says the wait cleared

  @critical
  Scenario: alert test reports delivered, then refused, and never names the topic
    Given a clean niwa environment
    And an ntfy stand-in is listening
    When I set the alert route to the ntfy stand-in with "--include-text"
    Then the exit code is 0
    When I run "niwa observe alert test"
    Then the exit code is 0
    And the output contains "delivered"
    And the output does not contain the ntfy stand-in's topic
    When the ntfy stand-in answers 403
    And I run "niwa observe alert test"
    Then the exit code is not 0
    And the error output contains "refused"
    And the output does not contain the ntfy stand-in's topic

  @critical
  Scenario: the route keeps the watcher running with no dispatched session, and alert remove lets it exit
    Given a clean niwa environment
    And an ntfy stand-in is listening
    When I set the alert route to the ntfy stand-in with "--withhold-text"
    Then the exit code is 0
    When the session watcher is restarted by a niwa command and makes a pass
    Then exactly 1 session watcher is running
    When I run "niwa observe alert remove"
    Then the exit code is 0
    And the output contains "alert route removed"
    And the output does not contain the ntfy stand-in's topic
    When the session watcher is killed
    And the session watcher is started by hand
    Then exactly 0 session watchers are running
    And the session watcher's record ends with a final pass
    And the ntfy stand-in has received exactly 0 alerts

  @critical
  Scenario: a withheld route at priority 4 sends the short id, host and kind of wait only
    Given a clean niwa environment
    And an ntfy stand-in is listening
    And a fake claude for dispatch with session "0b5e0b5e-0000-4000-8000-0000000000c1"
    And a session niwa didn't dispatch, "0c1e0c1e-0000-4000-8000-0000000000c3", waits on a question dialog in "/work/payroll" asking "Rotate the signing key?"
    When I set the alert route to the ntfy stand-in with "--withhold-text --priority 4"
    Then the exit code is 0
    And the error output contains "no access token"
    And the ntfy stand-in gets an alert containing "0c1e0c1e" and "question dialog"
    And every alert the ntfy stand-in got has priority "4" and contains none of "payroll" and "signing key"

  @critical
  Scenario: a route set without choosing whether to include the text is refused
    Given a clean niwa environment
    And an ntfy stand-in is listening
    When I set the alert route to the ntfy stand-in with ""
    Then the exit code is not 0
    And the error output contains "--include-text"
    And the error output contains "--withhold-text"
    And the output does not contain the ntfy stand-in's topic
