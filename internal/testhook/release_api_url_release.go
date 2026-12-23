//go:build !niwa_functional

package testhook

// ReleaseAPIURLAcceptsLoopbackHTTP reports false: a release build's release
// add sends the token only to an https NIWA_GITHUB_API_URL.
func ReleaseAPIURLAcceptsLoopbackHTTP() bool { return false }
