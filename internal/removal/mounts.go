package removal

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/mounts"
)

// noMountUnder is nil when no mount point is dir or lies below it. A folder
// mounted there from the same filesystem looks like any other to a walk that
// compares devices, but its files belong to the place it was mounted from.
//
// A mount is a WalkStop that names it. A list of mounts that can't be read is
// a VetError of the class KeepCouldNotCheck, and a dir that can't be resolved
// a change at rel, the name the caller's walk has for it.
func noMountUnder(dir, rel string) error {
	err := mounts.Under(dir)
	if err == nil {
		return nil
	}
	var mounted *mounts.MountedError
	if errors.As(err, &mounted) {
		return &WalkStop{Path: mounted.Path, Reason: mounted.Error()}
	}
	var unread *mounts.UnreadError
	if errors.As(err, &unread) {
		return &VetError{Path: dir, Reason: "whether something is mounted in it is unknown: " + unread.Err.Error(), unreadable: true}
	}
	return changed(rel)
}
