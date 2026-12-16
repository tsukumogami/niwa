package workspace

import (
	"os"
	"path/filepath"
)

// InstanceClaimMarker is the file niwa create writes into a numbered instance
// directory right after claiming it with an exclusive mkdir. It records which
// process made the claim, so a later create can tell a directory whose create
// was killed before it built anything from one a running create has just
// claimed (issue #1094). The two look the same otherwise: an empty directory.
//
// CreateWith removes the marker once the directory holds the instance's
// .gitignore, so a built or half-built instance never carries it.
const InstanceClaimMarker = ".niwa-claim"

// RemoveInstanceClaimMarker removes instanceRoot's claim marker. A directory
// without one (a --name instance, or a re-run on an existing instance) is left
// as it is, and a marker that can't be removed is left too: a directory that
// holds anything besides the marker is never taken for a killed claim.
func RemoveInstanceClaimMarker(instanceRoot string) {
	_ = os.Remove(filepath.Join(instanceRoot, InstanceClaimMarker))
}
