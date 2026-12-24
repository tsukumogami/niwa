package main

import (
	"os"
	"os/exec"
	"testing"
)

// kotoSessionEnvChild is set only in the test binary
// TestKotoSeesNoCallerSessionBackend starts.
const kotoSessionEnvChild = "NIWA_TEST_KOTO_SESSION_ENV_CHILD"

// TestKotoSeesNoCallerSessionBackend starts this test binary again from an
// environment that names a session backend. Neither variable may be left in
// the environment the tests hand the host, which a real session's hooks, and
// a koto they run, would inherit.
func TestKotoSeesNoCallerSessionBackend(t *testing.T) {
	if os.Getenv(kotoSessionEnvChild) != "" {
		for _, name := range []string{"KOTO_SESSION_BACKEND", "KOTO_SESSION_CLOUD_BUCKET"} {
			if _, set := os.LookupEnv(name); set {
				t.Errorf("the tests' environment passes on %s", name)
			}
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestKotoSeesNoCallerSessionBackend$", "-test.count=1")
	cmd.Env = append(os.Environ(), "KOTO_SESSION_BACKEND=cloud", "KOTO_SESSION_CLOUD_BUCKET=callers-bucket", kotoSessionEnvChild+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the test binary, started again: %v\n%s", err, out)
	}
}
