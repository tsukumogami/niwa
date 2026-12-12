//go:build niwa_functional

package testhook

import (
	"os"
	"strconv"
)

// ancestryStopPIDEnv names the process a dispatch's ancestry walk stops at
// in the test build.
const ancestryStopPIDEnv = "NIWA_TEST_ANCESTRY_STOP_PID"

// AncestryStopPID returns the process id NIWA_TEST_ANCESTRY_STOP_PID names,
// or 0 when it names none: only in the test build. The functional suite sets
// it to its own process, so a dispatch's ancestry walk stops at the suite and
// a run started from inside an agent session doesn't read every scenario as
// that session. The processes between the suite and niwa are still walked.
func AncestryStopPID() int {
	pid, err := strconv.Atoi(os.Getenv(ancestryStopPIDEnv))
	if err != nil || pid <= 1 {
		return 0
	}
	return pid
}
