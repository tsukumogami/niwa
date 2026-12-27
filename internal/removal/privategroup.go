package removal

import (
	"os"

	"github.com/tsukumogami/niwa/internal/privategroup"
)

// GroupIsPrivate reports whether gid is a group no account but the current
// user's own can use, under privategroup.Check's rule. Both checks of a
// group-writable directory under Claude Code's jobs root use it: the vet
// before claude rm, and the presence read that decides whether a session was
// deleted. An error is a *privategroup.UnknownError.
func GroupIsPrivate(gid uint32) (bool, error) {
	return privategroup.Check(uint32(os.Getuid()), gid)
}
