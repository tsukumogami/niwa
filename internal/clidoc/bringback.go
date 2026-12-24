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
	{"stalled-on-person", "A turn ended on an error while a person's answer was owed to the session; no line carries it yet"},
	{"waiting-on-person", "The session stopped while a person's answer was owed to it; no line carries it yet"},
	{"usage-limit", "The session hit a usage limit, with a reset time niwa can read"},
	{"reset-unknown", "The session hit a usage limit, and its error gives no reset time niwa can use"},
	{"request-failed", "The session's last request failed on a server error; no line carries it yet"},
	{"needs-person", "The session's last request failed in a way only a person can fix; no line carries it yet"},
	{"host-restarted", "The host restarted while the session was working; no line carries it yet"},
	{"idle-retired", "The session was retired, or its host restarted, while it was idle; no line carries it yet"},
	{"process-died", "The session's process died with no host restart; no line carries it yet"},
	{"cause-unknown", "niwa can't tell what stopped the session, whether it stopped at all, or whether somebody stopped it"},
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
	{"cause-unknown", "niwa can't tell what stopped the session, or the listing holds more than one row for it"},
	{"handover", "The cause of the same name; no line carries it yet"},
	{"context-full", "The cause of the same name; no line carries it yet"},
	{"stalled-on-person", "The cause of the same name; no line carries it yet"},
	{"waiting-on-person", "The cause of the same name; no line carries it yet"},
	{"needs-person", "The cause of the same name; no line carries it yet"},
	{"reset-unknown", "The session hit a usage limit, and its error gives no reset time niwa can use"},
	{"held", "The session holds a wait record"},
	{"wake-owned", "The wake pass has a wake of its own waiting for the session; no line carries it yet"},
	{"attempts-used", "3 bring-backs for the same cause were delivered and none held; no stop's line carries it yet"},
	{"gave-up", "3 tries in a row ended without a delivered wake; no line carries it yet"},
	{"retry-wait", "The last try ended without a delivered wake too short a while ago; no line carries it yet"},
	{"daily-limit", "The session had 6 delivered wakes in the last 24 hours; no stop's line carries it yet"},
	{"host-limit", "The host began 12 acts in the last hour; no stop's line carries it yet"},
	{"person-active", "A person was active in the session within the last 30 minutes"},
	{"unattributed-active", "The session had a turn within the last 30 minutes that may be a person's"},
	{"before-reset", "It is earlier than 2 minutes after the usage limit's reset time"},
	{"backing-off", "The wait after a server error isn't over; no line carries it yet"},
	{"too-soon", "The session was first seen stopped too short a while ago; no stop's line carries it yet"},
	{"no-work", "The session stopped while idle, and nothing is queued for it; no line carries it yet"},
	{"queue-unreadable", "The session stopped while idle, and whether anything is queued for it can't be read; no line carries it yet"},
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
