package cli

// claudeNotTrusted is how Claude Code says it won't start a session in a
// directory, and claudeSavedTask how it says it kept the message the session
// was to be started with.
const (
	claudeNotTrusted = "Workspace not trusted"
	claudeSavedTask  = "Your message is saved"
)
