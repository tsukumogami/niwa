package cli

// The removal gate: [session.before_remove] in the workspace configuration,
// run immediately before niwa removes a path a session may still need.
//
// It is how something outside niwa -- a workflow engine that knows which runs
// are bound under a directory -- keeps that directory on disk, without niwa
// learning anything about the engine. niwa hands the command the path and the
// sessions it maps there and reads one thing back: the exit status. Exit 0
// lets the removal go ahead. Any other exit, a run past its timeout, a command
// that can't start, or a configuration that can't be read keeps the path for
// this removal, and niwa prints one line naming the instance and why. The
// mapping is left exactly as it was, so the next removal pass asks again.
//
// Every failure keeps the path on purpose. A gate that removed when it couldn't
// get an answer would delete exactly the directories it exists to keep; a gate
// that keeps on failure can at worst keep directories until it is fixed, and
// says so on every pass.
//
// The command's output never reaches niwa's own streams. Both are captured,
// bounded, and only the last non-empty line is printed, sanitized and quoted,
// so a command can't put terminal escapes or text that reads like niwa's own
// words into niwa's output.

// Step names, which the command reads as NIWA_REMOVE_STEP. One per removal
// pass that asks the gate.
const (
	removeStepDestroyWorkspace = "destroy-workspace"
	removeStepWatchDiscard     = "watch-discard"
	removeStepWorktreeSweep    = "worktree-sweep"
	// removeStepRetire is a person's retire of one unit, through
	// reapOneUnit.
	removeStepRetire = "retire"
)
