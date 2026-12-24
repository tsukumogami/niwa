package watch

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// kotoSessionEnvLog names the file the stand-in koto writes to. It is set
// only in the test binary TestKotoSeesNoCallerSessionBackend starts.
const kotoSessionEnvLog = "NIWA_TEST_KOTO_SESSION_ENV_LOG"

// TestKotoSeesNoCallerSessionBackend starts this test binary again from an
// environment that names a session backend, as a developer's shell or an
// agent session can, and reads koto's version there with a stand-in koto on
// PATH. koto must see neither variable: a temporary home doesn't keep it off
// a backend the environment names.
func TestKotoSeesNoCallerSessionBackend(t *testing.T) {
	if os.Getenv(kotoSessionEnvLog) != "" {
		if err := CheckKotoVersion(context.Background()); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := `#!/bin/sh
echo "koto $*" >> "$` + kotoSessionEnvLog + `"
[ -z "${KOTO_SESSION_BACKEND+x}" ] || echo "saw KOTO_SESSION_BACKEND" >> "$` + kotoSessionEnvLog + `"
[ -z "${KOTO_SESSION_CLOUD_BUCKET+x}" ] || echo "saw KOTO_SESSION_CLOUD_BUCKET" >> "$` + kotoSessionEnvLog + `"
echo "koto ` + KotoMinVersion + ` (stub)"
`
	if err := os.WriteFile(filepath.Join(dir, "koto"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestKotoSeesNoCallerSessionBackend$", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"KOTO_SESSION_BACKEND=cloud", "KOTO_SESSION_CLOUD_BUCKET=callers-bucket",
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), kotoSessionEnvLog+"="+log)
	out, err := cmd.CombinedOutput()
	got, _ := os.ReadFile(log)
	if strings.Contains(string(got), "saw ") {
		t.Errorf("koto was started with the calling environment's session backend:\n%s", got)
	}
	if err != nil {
		t.Fatalf("the test binary, started again: %v\n%s", err, out)
	}
	if !strings.Contains(string(got), "koto version\n") {
		t.Errorf("the version read didn't reach the stand-in koto:\n%s", got)
	}
}
