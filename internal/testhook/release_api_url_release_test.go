//go:build !niwa_functional

package testhook

import "testing"

// TestRelease_ReleaseAPIURLRefusesLoopbackHTTP checks the untagged build
// never lets release add send the token over plain http, whatever the
// environment says.
func TestRelease_ReleaseAPIURLRefusesLoopbackHTTP(t *testing.T) {
	t.Setenv("NIWA_GITHUB_API_URL", "http://127.0.0.1:8080")
	if ReleaseAPIURLAcceptsLoopbackHTTP() {
		t.Fatal("ReleaseAPIURLAcceptsLoopbackHTTP() = true in a release build")
	}
}
