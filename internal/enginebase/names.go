package enginebase

import (
	"strings"

	"github.com/tsukumogami/niwa/internal/jobstate"
)

// ValidInstanceName reports whether name is one path component naming an
// instance under the workspace root, so a record can't point the transcript
// lookup anywhere else.
func ValidInstanceName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

// ValidSessionID reports whether id has the form of a session id, a lowercase
// UUID, so no id can name a path outside the store it is looked up in.
func ValidSessionID(id string) bool { return jobstate.ValidSessionID(id) }
