package cli

import (
	"fmt"
	"io"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// writeWatchAuthorityRecordFunc writes a review's authority record in
// stageReview. It is a variable so a test can fail the write and watch the
// stage's rollback.
var writeWatchAuthorityRecordFunc = writeWatchAuthorityRecord

// writeWatchAuthorityRecord writes the authority record of a session niwa
// watch is about to start in instancePath. A review starts from an outside
// event, with no parent session, so it holds the workspace's root share:
// the policy is resolved from the workspace root as `niwa authority policy`
// resolves it, and the record carries the root share's level and grant,
// each with a source naming it, and root_share applied by watch. The record
// gets a dispatch id of its own; it has no parent links and no lineage
// entry. workspace.WriteAuthorityRecord writes it, and
// workspace.WriteAuthorityCopy writes the copy at the workspace root that the
// gate and check read, both through the rewrite helper's write path.
//
// A policy that can't be resolved (an invalid [authority] value, an
// unreadable config) fails the stage rather than launching a session with no
// record: the record is what says what the session may do.
func writeWatchAuthorityRecord(w io.Writer, root, instancePath string) error {
	policy, warnings, err := loadAuthorityPolicy(root)
	for _, warning := range warnings {
		fmt.Fprintf(w, "niwa watch: warning: %s\n", warning)
	}
	if err != nil {
		return fmt.Errorf("resolving the review's root share: %w", err)
	}
	rec := authority.RootRecord(policy)
	id, err := launchreg.NewDispatchID(provision.RandReader)
	if err != nil {
		return fmt.Errorf("generating the review's dispatch id: %w", err)
	}
	rec.DispatchID = id
	rec.ParentSessionSource = "none"
	if err := workspace.WriteAuthorityRecord(instancePath, rec); err != nil {
		return fmt.Errorf("writing the review's authority record: %w", err)
	}
	// The gate and check decide from the copy at the workspace root, which
	// the review's session can't reach, so the review gets one as a
	// dispatch does. A failure fails the stage, whose rollback removes the
	// instance.
	if err := workspace.WriteAuthorityCopy(root, rec); err != nil {
		return fmt.Errorf("writing the copy of the review's authority record: %w", err)
	}
	return nil
}
