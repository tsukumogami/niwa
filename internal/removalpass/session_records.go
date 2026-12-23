package removalpass

import (
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// descend returns every directory exactly depth levels below root; see
// removal.Descend.
func descend(root string, depth int) ([]string, error) {
	return removal.Descend(root, depth)
}

// StringAt walks a decoded document down a field path; see removal.StringAt.
func StringAt(doc map[string]any, path []string) string {
	return removal.StringAt(doc, path)
}

// instanceHasRecordedSession reports whether any agent niwa can launch has a
// session record whose working directory is at or under instancePath; see
// removal.InstanceHasRecordedSession.
func instanceHasRecordedSession(instancePath string, now time.Time, grace *sessionlist.GraceWarning) (reason string, found bool) {
	return removal.InstanceHasRecordedSession(enginebase.HomeDir(), os.Getenv, sessionlist.ReapIdleGrace(grace), instancePath, now)
}

// NormalizePath resolves symlinks then cleans path so two spellings of the same
// directory compare equal; see removal.NormalizePath.
func NormalizePath(path string) string {
	return removal.NormalizePath(path)
}
