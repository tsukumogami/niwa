package clidoc

// The words a decision line of niwa observe log carries about a dispatched
// session that stopped or stalled: its cause, and the reason of the decision
// about it. The session watcher guide explains each in full. Adding a word
// here without adding it to the "Stop causes" or the "Stop decision reasons"
// table of docs/guides/program-results.md fails the page test, and a list
// that disagrees with internal/observe fails a test there.

var stopCauses = []Reason{
	{"stopped-on-purpose", "Somebody stopped the session with niwa stop, and nobody is known to have taken it up again since"},
	{"retask-stopped", "A niwa retask stopped the session to wake it, and no turn is known to have come since"},
	{"handover", "The stop handed the session's work to a successor; no line carries it yet"},
	{"context-full", "The session ran out of context; no line carries it yet"},
	{"stalled-on-person", "A turn ended on an error while a person's answer was owed to the session"},
	{"waiting-on-person", "The session stopped while a person's answer was owed to it, and its last turn didn't end on an error"},
	{"usage-limit", "The session hit a usage limit, with a reset time niwa can read"},
	{"reset-unknown", "The session hit a usage limit, and its error gives no reset time niwa can use"},
	{"request-failed", "The session's last request failed on a server error"},
	{"needs-person", "The session's last request failed in a way only a person can fix"},
	{"host-restarted", "The host restarted while the session was working"},
	{"idle-retired", "The session was retired, or its host restarted, while it was idle"},
	{"process-died", "The session's process died with no host restart"},
	{"cause-unknown", "niwa can't tell what stopped the session, whether it stopped at all, whether somebody stopped it, or whether a person's answer is owed to it"},
}

// StopCauses returns every cause word with its meaning, in the order the
// reference page lists them.
func StopCauses() []Reason {
	return append([]Reason(nil), stopCauses...)
}

var stopReasons = []Reason{
	{"over-unreadable", "Whether the session's unit is marked over can't be read"},
	{"mode-unreadable", "The session's mode can't be read"},
	{"hold-unreadable", "Whether the session holds a wait record can't be read"},
	{"attempts-unreadable", "What the watcher keeps about the session, or the host's act history, can't be read"},
	{"activity-unreadable", "When a person was last active in the session can't be read"},
	{"unattributed-unreadable", "The time of the session's last turn that may be a person's can't be read"},
	{"over", "The session's unit is marked over"},
	{"interactive", "The session runs in interactive mode, or its launch record names no mode"},
	{"stopped-on-purpose", "Somebody stopped the session with niwa stop, and nobody has taken it up again since"},
	{"release-unknown", "Somebody stopped the session with niwa stop, and niwa can't tell whether anybody has taken it up again since"},
	{"stop-note-unreadable", "The session's stop note is there and can't be read"},
	{"retask-stopped", "A niwa retask stopped the session to wake it, and no turn is known to have come since"},
	{"stop-not-ruled-out", "The runner's record doesn't rule out that somebody stopped the session; the line's settle is its word for how the job ended, or for an earlier end niwa couldn't rule out"},
	{"cause-unknown", "niwa can't tell what stopped the session, how its last turn ended or whether a person's answer is owed to it, or the listing holds more than one row for it"},
	{"handover", "The cause of the same name; no line carries it yet"},
	{"context-full", "The cause of the same name; no line carries it yet"},
	{"stalled-on-person", "The cause of the same name"},
	{"waiting-on-person", "The cause of the same name"},
	{"needs-person", "The cause of the same name"},
	{"reset-unknown", "The session hit a usage limit, and its error gives no reset time niwa can use"},
	{"held", "The session holds a wait record"},
	{"wake-owned", "The wake pass has a wake of its own waiting for the session"},
	{"attempts-used", "The session was sent 3 bring-backs for the same cause, or may have been, with no turn ending normally since"},
	{"gave-up", "3 tries in a row ended without a delivered wake"},
	{"retry-wait", "The last try ended without a delivered wake too short a while ago"},
	{"daily-limit", "The observer sent the session 6 wakes in the last 24 hours, counting those it couldn't confirm, those for a dialog and an act still in flight"},
	{"host-limit", "The host began 12 observer acts in the last hour, those for a dialog included, and not counting one refused before it stopped or woke anything, unless a dialog's mode or case had changed"},
	{"person-active", "A person was active in the session within the last 30 minutes"},
	{"unattributed-active", "The session had a turn within the last 30 minutes that may be a person's"},
	{"before-reset", "It is earlier than 2 minutes after the usage limit's reset time"},
	{"backing-off", "The wait after a server error isn't over"},
	{"too-soon", "The session's process died, and only one pass in a row has found it dead"},
	{"no-work", "The session stopped while idle, and nothing is queued for it"},
	{"queue-unreadable", "The session stopped while idle, and whether anything is queued for it can't be read"},
	{"workspace-held", "Nothing niwa reads keeps the session down, and the workspace's mode command answered interactive; no line carries it yet"},
	{"mode-not-asked", "Nothing niwa reads keeps the session down, and the workspace has a mode command that wasn't asked, since nothing brings a session back yet; no line carries it yet"},
	{"answer-failed", "The workspace's mode command exited non-zero or couldn't be started; no line carries it yet"},
	{"answer-timeout", "The workspace's mode command ran past its time limit, or the pass had no time left for it; no line carries it yet"},
	{"answer-undecided", "The workspace's mode command answered undecided; no line carries it yet"},
	{"answer-unreadable", "The workspace's mode command gave an answer niwa can't read; no line carries it yet"},
	{"answers-config-unreadable", "The workspace's configuration can't be read, so whether it has a mode command can't be told; no line carries it yet"},
	{"holder-unreadable", "Nothing else keeps the session down, and whether another program holds it can't be read"},
	{"held-elsewhere", "Nothing else keeps the session down, and another program has it open or is driving it; no line carries it yet"},
	{"work-in-flight", "A stalled session still has work of its own running; no line carries it yet"},
	{"in-flight-unreadable", "Whether a stalled session still has work of its own running can't be read; no line carries it yet"},
	{"cause-changed", "Right before the session was to be brought back, its cause was no longer the one decided on; no line carries it yet"},
	{"usage-limit", "The session would be brought back: its usage limit has reset; no line carries it as a reason yet"},
	{"request-failed", "The session would be brought back after a server error; no line carries it yet"},
	{"host-restarted", "The session would be brought back after a host restart; no line carries it yet"},
	{"idle-retired", "The session would be brought back for work queued for it; no line carries it yet"},
	{"process-died", "The session would be brought back after its process died; no line carries it yet"},
}

// StopReasons returns every reason word a decision line about a stopped or
// stalled session can carry, with its meaning, in the order the reference
// page lists them.
func StopReasons() []Reason {
	return append([]Reason(nil), stopReasons...)
}
