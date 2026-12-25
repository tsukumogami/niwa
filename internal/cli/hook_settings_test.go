package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// storeEnvNames are the plain settings the stand-in store below goes by, as a
// workspace lists them in a removal command's env.
var storeEnvNames = []string{"STORE_BACKEND", "STORE_BUCKET", "STORE_ENDPOINT"}

// sharedStoreDecls is a workspace that gives its sessions a shared store.
const sharedStoreDecls = `
[claude.env.vars]
STORE_BACKEND = "shared-kind"
STORE_BUCKET = "made-up-bucket"
STORE_ENDPOINT = "https://made-up.example"
`

// bareCaller is niwa started with nothing but PATH and HOME, as a plain terminal
// or a desktop app starts it: none of the store's settings, and a home of its own.
func bareCaller(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(name, "")
	}
	for _, name := range storeEnvNames {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	return home
}

// closeAnchorCommand is an on-reap command that closes a session's anchor in the
// store its environment names. A session anchored in the shared store can't be
// closed by a program that resolves another one: it refuses, as koto does, with
// store_mismatch and exit 3.
func closeAnchorCommand(t *testing.T) (command, closed string) {
	t.Helper()
	closed = filepath.Join(t.TempDir(), "closed")
	return fmt.Sprintf(`if [ "$STORE_BACKEND $STORE_BUCKET $STORE_ENDPOINT" != "shared-kind made-up-bucket https://made-up.example" ]; then echo "store_mismatch: this session is in another store" >&2; exit 3; fi; echo "$NIWA_SESSION_ID" >> '%s'`, closed), closed
}

func quotedList(names []string) string {
	return `["` + strings.Join(names, `", "`) + `"]`
}

// A session anchored in the store the workspace gives its sessions is closed
// there by a niwa that was started without the store's settings.
func TestOnReapReachesTheWorkspacesStoreFromABareStart(t *testing.T) {
	root := setupHookWorkspace(t, true)
	bareCaller(t)
	command, closed := closeAnchorCommand(t)
	appendConfigText(t, root, sharedStoreDecls)
	appendOnReapConfig(t, root, fmt.Sprintf("command = %q\nenv = %s", command, quotedList(storeEnvNames)))

	var buf bytes.Buffer
	outcome := removalpass.NewOnReapStep(root, &buf).Run(removalpass.RemovedSession{
		SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID, InstancePath: root, Mapped: true,
	})
	if outcome != removalpass.OnReapSucceeded {
		t.Errorf("outcome = %v, want the anchor closed; niwa said:\n%s", outcome, buf.String())
	}
	if data, _ := os.ReadFile(closed); strings.TrimSpace(string(data)) != reapDeadSessionID {
		t.Errorf("closed anchors = %q, want %s", data, reapDeadSessionID)
	}
}
