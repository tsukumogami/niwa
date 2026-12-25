package live

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These two are set only in the test binary TestKotoSeesNoCallerSessionBackend
// starts: the niwa it runs, and the workspace it runs it in.
const (
	kotoSessionEnvNiwa      = "NIWA_TEST_KOTO_SESSION_ENV_NIWA"
	kotoSessionEnvWorkspace = "NIWA_TEST_KOTO_SESSION_ENV_WORKSPACE"
)

// oldKotoVersion is what the stand-in koto reports. niwa dispatch refuses a
// koto this old before it creates an instance or starts a worker.
const oldKotoVersion = "0.0.1"

// TestKotoSeesNoCallerSessionBackend starts this test binary again from an
// environment that names a session backend, as a developer's shell or an
// agent session can, and dispatches there with a real niwa and a stand-in
// koto. koto must see neither variable: the live tests keep the real home, and
// no home keeps koto off a backend the environment names.
//
// It needs no claude and can't reach a real one, or a real koto: PATH holds
// the stand-ins alone, and every home is below the test's own folder. It has no
// `live` build tag, so `go test ./...` runs it.
func TestKotoSeesNoCallerSessionBackend(t *testing.T) {
	if niwaBin := os.Getenv(kotoSessionEnvNiwa); niwaBin != "" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		out, err := niwaCommand(ctx, niwaBin, os.Getenv(kotoSessionEnvWorkspace), "dispatch", "no worker starts", "--detach").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "koto "+oldKotoVersion+" is installed") {
			t.Errorf("niwa dispatch: %v, want it refused over koto %s\n%s", err, oldKotoVersion, out)
		}
		return
	}

	dir := t.TempDir()
	mkdir := func(elem ...string) string {
		t.Helper()
		p := filepath.Join(append([]string{dir}, elem...)...)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write := func(path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	bin, home, workspace := mkdir("bin"), mkdir("home"), mkdir("workspace")
	write(filepath.Join(mkdir("workspace", ".niwa"), "workspace.toml"), "[workspace]\nname = \"live-env\"\n", 0o644)

	// The stand-ins use nothing but the shell's own commands, so PATH needs no
	// other folder. They log variable names, never values.
	log := filepath.Join(dir, "log")
	write(filepath.Join(bin, "koto"), `#!/bin/sh
echo "koto $*" >> '`+log+`'
[ -z "${KOTO_SESSION_BACKEND+x}" ] || echo "saw KOTO_SESSION_BACKEND" >> '`+log+`'
[ -z "${KOTO_SESSION_CLOUD_BUCKET+x}" ] || echo "saw KOTO_SESSION_CLOUD_BUCKET" >> '`+log+`'
echo '{"version":"`+oldKotoVersion+`"}'
`, 0o755)
	write(filepath.Join(bin, "claude"), `#!/bin/sh
echo "claude was started" >> '`+log+`'
exit 1
`, 0o755)

	cmd := exec.Command(os.Args[0], "-test.run=^TestKotoSeesNoCallerSessionBackend$", "-test.count=1")
	cmd.Env = []string{
		"KOTO_SESSION_BACKEND=cloud",
		"KOTO_SESSION_CLOUD_BUCKET=callers-bucket",
		"PATH=" + bin,
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + mkdir("home", ".config"),
		"XDG_STATE_HOME=" + mkdir("home", ".local", "state"),
		"KOTO_HOME=" + mkdir("home", ".koto"),
		"TMPDIR=" + mkdir("tmp"),
		kotoSessionEnvNiwa + "=" + buildNiwa(t),
		kotoSessionEnvWorkspace + "=" + workspace,
	}
	out, err := cmd.CombinedOutput()
	got, _ := os.ReadFile(log)
	if strings.Contains(string(got), "saw ") {
		t.Errorf("koto was started with the calling environment's session backend:\n%s", got)
	}
	if strings.Contains(string(got), "claude was started") {
		t.Errorf("niwa dispatch went on to start claude:\n%s", got)
	}
	if err != nil {
		t.Fatalf("the test binary, started again: %v\n%s", err, out)
	}
	// Without this the test would pass when the binary ran no test, or when
	// niwa stopped before it reached koto.
	if !strings.Contains(string(got), "koto version --json\n") {
		t.Errorf("niwa dispatch didn't read the stand-in koto's version; it logged:\n%s\nand the test binary printed:\n%s", got, out)
	}
}
