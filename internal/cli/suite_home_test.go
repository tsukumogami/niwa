package cli

import (
	"os"
	"os/exec"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// A test's home is where niwa looks for session records and for the machine
// configuration a dispatch reads, with nothing else set.
func TestSuiteUsesTheTestsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := removalpass.CallerRecordsHome(); got != home {
		t.Errorf("session records are looked for under %q, want %q", got, home)
	}
	if got, err := dispatchAccountHome(); got != home || err != nil {
		t.Errorf("a dispatch reads the configuration under %q (%v), want %q", got, err, home)
	}
}

// The suite, started from a background session, doesn't run as that session.
func TestSuiteDropsTheCallersJobDirectory(t *testing.T) {
	const child = "NIWA_TEST_CLI_JOB_DIR_CHILD"
	if os.Getenv(child) != "" {
		if dir, set := os.LookupEnv(claudeJobDirEnv); set {
			t.Errorf("%s is still %q", claudeJobDirEnv, dir)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), child+"=1", claudeJobDirEnv+"="+t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("the suite, started with a job directory: %v\n%s", err, out)
	}
}
