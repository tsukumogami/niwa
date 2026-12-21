package cli

// The resume line heads a message sent through niwa retask. A wake reaches
// the session as an ordinary user message, the way a person's typing does, in
// a session Claude Code has just started again: its SessionStart hooks may
// have run, and its tools may still be connecting. Without a word on it the
// session can read that turn as a fresh start. The line says plainly that it
// isn't: the session was resumed in place to hand it a new message, and its
// earlier context and work carry on.
const (
	// resumeLineStopped is the line for a worker the wake stopped first.
	resumeLineStopped = "This turn resumes your session to deliver a new message: niwa stopped the session and woke it in place with the message below. It is not a fresh start; your earlier context and work carry on.\n\n"
	// resumeLineWoken is the line for a worker that was already stopped.
	resumeLineWoken = "This turn resumes your session to deliver a new message: niwa woke the stopped session in place with the message below. It is not a fresh start; your earlier context and work carry on.\n\n"
)

// withResumeLine is task with the resume line ahead of it: resumeLineStopped
// when the wake stopped a live worker first, resumeLineWoken otherwise. The
// line goes only where it fits: retask admits a prompt that, behind the
// decline block, may fill the one argument the wake travels in, and a wake
// that failed on its size would fail after the worker was stopped. A task with
// no room for the line goes alone.
func withResumeLine(stopped bool, task string) string {
	line := resumeLineWoken
	if stopped {
		line = resumeLineStopped
	}
	if len(line)+len(task) > maxArgStringBytes {
		return task
	}
	return line + task
}

// retaskSendsResumeLine reports whether a wake for caller kind opens its task
// with the resume line: only a message sent to a worker through niwa retask
// (the CLI). A review follow-up's turn is the person's text exactly, and
// niwa's own wakes (watch's continuations, the observer's and the wake pass's,
// and an authority-change notice) carry text niwa wrote, which already says
// what the turn is for.
func retaskSendsResumeLine(callerKind string) bool {
	return callerKind == retaskCallerCLI
}
