package removalpass

import (
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// preparedLately reports whether a program had the instance prepared and its
// wait isn't over at now. A prepare writes the marker again when it ends, so the
// answer is good only under the instance's lock.
func preparedLately(instance string, now time.Time) bool {
	at, _, ok := removal.ReadPrepared(instance)
	return ok && now.Sub(at) < DispatchBackstopTTL
}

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
