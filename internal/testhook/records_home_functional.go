//go:build niwa_functional

package testhook

import (
	"fmt"
	"os"
	"path/filepath"
)

// callerRecordsHomeEnv names the home the agent's session records are under
// in the test build.
const callerRecordsHomeEnv = "NIWA_TEST_CALLER_RECORDS_HOME"

// CallerRecordsHome returns the home NIWA_TEST_CALLER_RECORDS_HOME names, and
// whether the variable is set: only in the test build. niwa finds the agent's
// session records under the home the user database names, so a scenario about
// a session that goes on under a new id would otherwise read the real records
// of whoever runs the suite. Only such a scenario sets it. A value that isn't
// the absolute path of an existing directory is an error, the empty one
// included, never a fall back to that home.
func CallerRecordsHome() (home string, set bool, err error) {
	home, set = lookupenv(callerRecordsHomeEnv)
	if !set {
		return "", false, nil
	}
	if !filepath.IsAbs(home) {
		return "", true, fmt.Errorf("%s is %q, not an absolute path", callerRecordsHomeEnv, home)
	}
	info, err := os.Stat(home)
	if err != nil {
		return "", true, fmt.Errorf("%s: %w", callerRecordsHomeEnv, err)
	}
	if !info.IsDir() {
		return "", true, fmt.Errorf("%s: %s isn't a directory", callerRecordsHomeEnv, home)
	}
	return home, true, nil
}
