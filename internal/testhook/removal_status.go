package testhook

// The points on the removal path RemovalBeforeStatus is called at: between
// a repository's configuration read and the git status after it.
const (
	// StageScan is the unpushed-work scan's status in a repository, after the
	// scan's own configuration read right before it.
	StageScan = "scan"
	// StageRule is the rule's own status in a repository, after the pass's
	// first configuration read there.
	StageRule = "rule"
	// StageReread is a snapshot's status (the re-read before removal and
	// the check after the flip), after the snapshot's own configuration
	// read.
	StageReread = "reread"
	// StageTombstoneLock is the point after the pass's re-read and right
	// before it flips the instance's marker to removing. The stage keeps the
	// name it had when the pass renamed the instance to a tombstone here. The
	// command gets the instance's own path as NIWA_PLANT_INSTANCE_PATH.
	StageTombstoneLock = "tombstone-lock"
	// StageRemovalRecord is a removal right after it wrote the removal
	// record of a unit's released items and before anything is removed: the
	// pass, on the instance's own path, which the command gets as
	// NIWA_PLANT_INSTANCE_PATH, and cleanup, destroy and the gone-worktree
	// destroy, which pass the instance's own path. A command that exits
	// non-zero makes the write count as failed.
	StageRemovalRecord = "removal-record"
	// StageBeforeDelete is cleanup and destroy right before they delete the
	// instance's directory, after the flip, the removal record, claude rm and
	// the worktree walk, and niwa watch discard right before it has a
	// review's instance destroyed, after claude rm. The command gets the instance's own path as
	// NIWA_PLANT_INSTANCE_PATH; what it prints and how it exits are ignored.
	StageBeforeDelete = "before-delete"
)
