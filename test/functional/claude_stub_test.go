package functional

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeStandIns installs in dir the programs every scenario has on its PATH,
// whatever the machine has.
func writeStandIns(dir string) error {
	for _, write := range []func(string) error{writeFakeInfisical, writeFakeKoto, writeFakeSandbox, writeFakeClaude} {
		if err := write(dir); err != nil {
			return err
		}
	}
	return nil
}

// writeFakeClaude installs a claude that only fails in dir. A scenario that
// needs one puts its own in its pathPrefix, which comes first.
func writeFakeClaude(dir string) error {
	script := "#!/bin/sh\n" +
		"echo 'claude: stubbed by the functional suite; a scenario that needs a claude puts its own in its pathPrefix' >&2\n" +
		"exit 1\n"
	return os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755)
}

// A scenario that sets nothing up has its own home for session records, and a
// claude that fails and says so.
func TestScenariosHaveTheirOwnHomeAndClaude(t *testing.T) {
	s := &testState{homeDir: t.TempDir(), tmpDir: t.TempDir(), sharedBinDir: t.TempDir()}
	if err := writeStandIns(s.sharedBinDir); err != nil {
		t.Fatal(err)
	}
	env := s.buildEnv()
	if want := callerRecordsHomeVar + "=" + s.homeDir; !slices.Contains(env, want) {
		t.Errorf("a scenario's environment has no %s", want)
	}
	cmd := exec.Command("/bin/sh", "-c", "command -v claude && claude agents")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.HasPrefix(string(out), filepath.Join(s.sharedBinDir, "claude")+"\n") || !strings.Contains(string(out), "stubbed by the functional suite") {
		t.Errorf("a scenario's claude gave %q (error %v), want the suite's own, failing", out, err)
	}
}
