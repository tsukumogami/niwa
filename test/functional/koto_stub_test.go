package functional

import (
	"fmt"
	"os"
	"path/filepath"
)

// writeFakeKoto installs a stub `koto` executable in dir. dispatch checks
// koto's version before it creates anything, and a session start asks koto
// to correct the session's dispatcher, so without the stub every scenario
// would depend on whichever koto the machine has: an old one refuses every
// dispatch, and CI has none. The stub reports a version past any niwa
// requires and answers every other command as an infrastructure failure
// (exit 3), which niwa logs as a correction not written and never fails on.
func writeFakeKoto(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir shared-bin: %w", err)
	}
	script := `#!/bin/sh
if [ "$1" = version ]; then
  printf '{"version":"999.0.0","commit":"stub","built_at":"stub"}\n'
  exit 0
fi
echo "koto: stubbed by the functional suite" >&2
exit 3
`
	return os.WriteFile(filepath.Join(dir, "koto"), []byte(script), 0o755)
}

// writeFakeSandbox installs a bwrap and a socat that succeed in dir. niwa
// watch stages, wakes and opens a session only where its probe of the OS
// sandbox passes, and CI may have neither program. Nothing a fake claude runs
// uses them.
func writeFakeSandbox(dir string) error {
	for _, name := range []string{"bwrap", "socat"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			return err
		}
	}
	return nil
}
