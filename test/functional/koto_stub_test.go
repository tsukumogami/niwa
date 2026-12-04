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
// (exit 3), which niwa reports as a correction not written and never fails
// on.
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
