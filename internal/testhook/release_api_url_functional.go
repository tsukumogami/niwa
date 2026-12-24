//go:build niwa_functional

package testhook

// ReleaseAPIURLAcceptsLoopbackHTTP reports whether niwa's commands may send
// the token to a plain-http NIWA_GITHUB_API_URL on a loopback address: only
// in the test build, whose functional suite's fake forge answers there.
func ReleaseAPIURLAcceptsLoopbackHTTP() bool { return enabled.Load() }
