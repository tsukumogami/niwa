package enginebase

import (
	"strings"
)

// ValidInstanceName reports whether name is one path component naming an
// instance under the workspace root, so a record can't point the transcript
// lookup anywhere else.
func ValidInstanceName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}
