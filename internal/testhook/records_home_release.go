//go:build !niwa_functional

package testhook

// CallerRecordsHome names no home: a release build finds the agent's session
// records under the home the user database names, whatever the environment
// says.
func CallerRecordsHome() (home string, set bool, err error) { return "", false, nil }
