package cli

import (
	"fmt"
	"io"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// recordProvisionedSettings records the instance-root
// .claude/settings.local.json the plugin pre-warm wrote while instancePath
// was provisioned, with the hash of the bytes it holds now
// (workspace.RecordProvisionedSettings). The removal rule then counts the
// file as niwa's own while it still holds those bytes, so a rollback, a
// discard or a reap of an instance that holds nothing else removes it.
//
// Every command that provisions an instance the removal rule may later judge
// calls it right after provisioning returns, before the command writes
// anything of its own there and before any session works in the instance:
// that is the one moment only provisioning and the pre-warm have written the
// file. A failure only warns, naming command: the file stays unrecorded and
// the rule keeps the instance on it, which loses nothing.
func recordProvisionedSettings(stderr io.Writer, command, instancePath string) {
	if err := workspace.RecordProvisionedSettings(instancePath); err != nil {
		fmt.Fprintf(stderr, "niwa %s: warning: %s; the removal rule will keep this instance on that file\n", command, watch.SanitizeErrorLine(err.Error()))
	}
}
