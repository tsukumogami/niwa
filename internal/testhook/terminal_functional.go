//go:build niwa_functional

package testhook

// callerTerminalEnv makes a dispatch read its caller as having a controlling
// terminal in the test build.
const callerTerminalEnv = "NIWA_TEST_CALLER_TERMINAL"

// CallerTerminal reports whether NIWA_TEST_CALLER_TERMINAL is 1: only in the
// test build. The functional suite runs on CI with no controlling terminal,
// and sets it so its dispatches and grant changes read as run from one. Only
// the caller check niwa dispatch, niwa authority change, watch --once and
// watch discard make, and the one watch decide and watch review open and edit
// make, read it, and niwa stop and niwa cleanup for a caller they can't place:
// every other command still sees the terminal the process has.
func CallerTerminal() bool { return getenv(callerTerminalEnv) == "1" }
