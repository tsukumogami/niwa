//go:build niwa_functional

package testhook

import "os"

// callerTerminalEnv makes a dispatch read its caller as having a controlling
// terminal in the test build.
const callerTerminalEnv = "NIWA_TEST_CALLER_TERMINAL"

// CallerTerminal reports whether NIWA_TEST_CALLER_TERMINAL is 1: only in the
// test build. The functional suite runs on CI with no controlling terminal,
// and sets it so its dispatches read as a person's. Only dispatch's own
// caller check, and the one watch decide and watch review open and edit share
// with it, read it: every other command still sees the terminal the process
// has.
func CallerTerminal() bool { return os.Getenv(callerTerminalEnv) == "1" }
