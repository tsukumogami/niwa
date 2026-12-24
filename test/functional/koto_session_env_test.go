package functional

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// kotoSessionEnvChild is set only in the test binary
// TestKotoSeesNoCallerSessionBackend starts.
const kotoSessionEnvChild = "NIWA_TEST_KOTO_SESSION_ENV_CHILD"

// TestKotoSeesNoCallerSessionBackend starts this test binary again from an
// environment that names a session backend, as a developer's shell or an
// agent session can. Neither variable may reach the environment a scenario
// runs niwa in, or the suite's own, which the scenarios that start a real
// agent or a stub directly pass on: a koto started from either would use the
// backend it names, whatever its home.
func TestKotoSeesNoCallerSessionBackend(t *testing.T) {
	if os.Getenv(kotoSessionEnvChild) != "" {
		for from, env := range map[string][]string{
			"a scenario's environment":    (&testState{homeDir: t.TempDir(), tmpDir: t.TempDir()}).buildEnv(),
			"the suite's own environment": os.Environ(),
		} {
			for _, kv := range env {
				name, _, _ := strings.Cut(kv, "=")
				if name == "KOTO_SESSION_BACKEND" || name == "KOTO_SESSION_CLOUD_BUCKET" {
					t.Errorf("%s passes on %s", from, name)
				}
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
