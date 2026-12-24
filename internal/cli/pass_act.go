package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// writeInstanceRemovalRecord is the record write cleanup and destroy make
// for the instance at dir before their first removal: the record of
// released, waived and letGo, stamped with the time of the write, through
// removalpass.WriteRemovalRecord.
func writeInstanceRemovalRecord(root, dir string, created time.Time, released []release.Release, waived []release.Waived, letGo []release.LetGo) (string, error) {
	return removalpass.WriteRemovalRecord(root, release.Removal{
		Instance:      filepath.Base(dir),
		Created:       created,
		WorkspaceRoot: root,
		RemovedAt:     time.Now(),
		Released:      released,
		Waived:        waived,
		LetGo:         letGo,
	}, dir)
}

// takeBackRemovalRecord deletes the removal record named name, for a
// removal that wrote it and then kept everything, so the log shows no
// removal that didn't happen. A record it can't delete is named in a
// warning on w. An empty name takes back nothing.
func takeBackRemovalRecord(w io.Writer, root, name string) {
	if name == "" {
		return
	}
	if err := release.DropRemoval(enginebase.HomeDir(), root, name); err != nil {
		fmt.Fprintf(w, "niwa: warning: the removal record %s couldn't be taken back: %s\n", removal.ScrubEvidence(name, 200), removal.ScrubEvidence(err.Error(), 400))
	}
}
