package removalpass

import (
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// heldByProgram reports whether a launch record is of a session a program
// registered and holds: such a session may not have started yet, so its
// missing conversation says nothing. A holder record niwa can't read counts
// as one.
func heldByProgram(root string, rec workspace.LaunchRecord) bool {
	h, err := launchreg.ReadHolder(root, rec.SessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	held, _ := removal.DispatchRetained(filepath.Join(root, rec.InstanceName))
	return held && h.Finished() && h.DispatchID == rec.DispatchID
}
