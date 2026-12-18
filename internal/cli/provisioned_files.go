package cli

import (
	"fmt"
	"io"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// recordProvisionedFiles records every file provisioning left outside the
// repositories of instancePath (the plugin pre-warm's
// .claude/settings.local.json and whatever the workspace's setup scripts
// wrote there), each with the hash of the bytes it holds now
// (workspace.RecordProvisionedFiles). The removal rule then counts those
// files as niwa's own while they still hold those bytes, so a rollback, a
// discard or a reap of an instance that holds nothing else removes it.
//
// Every command that provisions an instance the removal rule may later judge
// calls it right after provisioning returns, before the command writes
// anything of its own there and before any session works in the instance:
// that is the one moment only provisioning has written there. A failure only
// warns, naming command: a file left unrecorded keeps the instance, which
// loses nothing.
func recordProvisionedFiles(stderr io.Writer, command, instancePath string) {
	if err := workspace.RecordProvisionedFiles(instancePath); err != nil {
		fmt.Fprintf(stderr, "niwa %s: warning: %s; the removal rule will keep this instance on any file left unrecorded\n", command, watch.SanitizeErrorLine(err.Error()))
	}
}
