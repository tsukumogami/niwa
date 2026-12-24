package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// kotoSessionEnvLog names the file the stand-in koto writes to. It is set
// only in the test binary TestKotoSeesNoCallerSessionBackend starts.
const kotoSessionEnvLog = "NIWA_TEST_KOTO_SESSION_ENV_LOG"

// TestKotoSeesNoCallerSessionBackend starts this test binary again from an
// environment that names a session backend, as a developer's shell or an
// agent session can, and makes the package's koto calls that pass their
// environment on there: dispatch's version check, a command through runKoto,
// and the watch package's version read. koto must see neither variable: a
// temporary home doesn't keep it off a backend the environment names.
func TestKotoSeesNoCallerSessionBackend(t *testing.T) {
	if os.Getenv(kotoSessionEnvLog) != "" {
		bin, err := exec.LookPath(kotoBinary)
		if err != nil {
			t.Fatal(err)
		}
		prev := lookKoto
		lookKoto = func() (string, error) { return bin, nil }
		t.Cleanup(func() { lookKoto = prev })
		ctx := context.Background()
		if err := checkKotoVersion(ctx, func(w string) { t.Errorf("version check warned: %s", w) }); err != nil {
			t.Error(err)
		}
		if _, code, err := runKoto(ctx, bin, t.TempDir(), "config", "get", "session.backend"); err != nil || code != 0 {
			t.Errorf("koto config get: exit %d, %v", code, err)
		}
		if err := watch.CheckKotoVersion(ctx); err != nil {
			t.Error(err)
		}
		return
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := `#!/bin/sh
echo "koto $*" >> "$` + kotoSessionEnvLog + `"
[ -z "${KOTO_SESSION_BACKEND+x}" ] || echo "saw KOTO_SESSION_BACKEND" >> "$` + kotoSessionEnvLog + `"
[ -z "${KOTO_SESSION_CLOUD_BUCKET+x}" ] || echo "saw KOTO_SESSION_CLOUD_BUCKET" >> "$` + kotoSessionEnvLog + `"
case "$*" in
"version --json") echo '{"version":"` + watch.KotoMinVersion + `"}' ;;
version) echo "koto ` + watch.KotoMinVersion + ` (stub)" ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, kotoBinary), []byte(script), 0o755); err != nil {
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
	for _, want := range []string{"koto version --json\n", "koto config get session.backend\n", "koto version\n"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("%q didn't reach the stand-in koto:\n%s", strings.TrimSpace(want), got)
		}
	}
}
