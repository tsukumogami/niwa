package clidoc

// ReasonFailed is the catch-all reason: an error that has no word of its own.
// Its refusal's detail carries the message.
const ReasonFailed = "failed"

// ReasonUsage is the reason for a wrong command line: a missing or empty
// argument, one that starts with '-', or an unknown flag.
const ReasonUsage = "usage"

// ReasonWorkspaceUnknown is the reason for a --workspace value that names no
// registered workspace, or one whose root isn't usable.
const ReasonWorkspaceUnknown = "workspace-unknown"

// The reasons the host-wide listings and the folder check give. Stop and
// cleanup give ReasonNotInWorkspace too, for the working directory.
const (
	ReasonGlobalConfigUnreadable = "global-config-unreadable"
	ReasonGlobalConfigInvalid    = "global-config-invalid"
	ReasonFolderMissing          = "folder-missing"
	ReasonMidRefresh             = "mid-refresh"
	ReasonNotWorkspaceRoot       = "not-workspace-root"
	ReasonNotInWorkspace         = "not-in-workspace"
	ReasonConfigUnreadable       = "config-unreadable"
	ReasonConfigSyntax           = "config-syntax"
	ReasonConfigInvalid          = "config-invalid"
)

// Reason is one word of the closed reason set and what it means.
type Reason struct {
	Word    string
	Meaning string
}

// reasons is the closed set of words a niwa.refusal/v1 document's reason
// takes, in the order the reference page lists them. Retask's state words
// appear exactly as retask publishes them. Adding a word here without adding
// it to docs/guides/program-results.md fails the page test, and so does the
// reverse.
var reasons = []Reason{
	// Shared by the commands that take a session target.
	{"unknown-target", "No session in the workspace in scope matches the target exactly."},
	{"ambiguous-target", "More than one session matches the target."},

	// Retask's other published state words.
	{"invalid-record", "The launch record or the session record fails a check, or holds an id niwa won't pass to a command."},
	{"instance-gone", "The instance directory is gone."},
	{"instance-occupied", "Something other than the instance occupies its path."},
	{"transcript-gone", "The session's transcript is gone."},
	{"job-entry-gone", "Claude Code no longer lists the session."},
	{"state-unknown", "niwa can't tell what state the session is in."},
	{"awaiting-input", "The worker is waiting for an answer."},
	{"busy", "The worker is in the middle of a turn."},
	{"policy-tightened", "The recorded permission mode is looser than the one current policy gives a new dispatch."},
	{"options-drift", "The options Claude Code saved for the job differ from the launch record."},
	{"stray-session", "Another session is rooted in the instance."},
	{"concurrency", "Another niwa command holds the instance's lock, or the platform has no file locking."},
	{"agent-unsupported", "The session's agent declares no way to do what was asked, or isn't one niwa knows."},
	{"build-forks", "The Claude Code build is too old to continue a session in place, or can't be read."},
	{"stop-failed", "claude stop failed."},
	{"settle-timeout", "The stop didn't take effect within the settle bound."},
	{"copy-started", "Claude Code started a copy instead of continuing the session; retask removed the copy."},
	{"copy-left", "Claude Code started a copy and retask couldn't remove it."},
	{"wake-unconfirmed", "The wake ran but the listing never showed the same session running."},
	{"woke-with-drift", "The wake continued the session, but its saved options now differ from the launch record."},

	// Every command.
	{"usage", "The command line is wrong: a missing or empty argument, or an unknown flag."},
	{ReasonFailed, "An error with no word of its own; the detail carries the message."},

	// Stop.
	{"short-id-shared", "Another listed session shares the short id the stop would use."},

	// Cleanup.
	{"session-running", "The session is still running; stop it first."},
	{"instance-shared", "Another session that exists, or might, uses the same instance."},
	{"instance-in-use", "A live process is still using the instance."},
	{"removal-gate", "The workspace's before-removal gate refused."},
	{"unpushed-work", "The instance holds unpushed work."},
	{"cleanup-incomplete", "A removal step failed partway through."},

	// Stop and cleanup with --workspace.
	{"workspace-unknown", "The named workspace isn't in the registry, or its root isn't usable."},

	// The host-wide listings.
	{ReasonGlobalConfigUnreadable, "niwa's global config can't be read."},
	{ReasonGlobalConfigInvalid, "niwa's global config doesn't parse."},

	// The folder check, and for not-in-workspace also stop and cleanup run
	// without --workspace from a working directory outside any workspace.
	{ReasonFolderMissing, "The folder doesn't exist or isn't a directory."},
	{ReasonMidRefresh, "The workspace was left partway through a configuration refresh."},
	{ReasonNotWorkspaceRoot, "The folder is inside a workspace but isn't its root."},
	{ReasonNotInWorkspace, "The folder, or for stop and cleanup the working directory, isn't in any workspace."},
	{ReasonConfigUnreadable, "The workspace configuration can't be read."},
	{ReasonConfigSyntax, "The workspace configuration isn't valid TOML."},
	{ReasonConfigInvalid, "The workspace configuration fails niwa's checks."},
}

// Reasons returns the closed reason set, in the order the reference page
// lists it.
func Reasons() []Reason {
	return append([]Reason(nil), reasons...)
}

// ReasonWord returns word when it is in the closed set and ReasonFailed
// otherwise, so a document never carries a word a program can't look up.
func ReasonWord(word string) string {
	for _, r := range reasons {
		if r.Word == word {
			return word
		}
	}
	return ReasonFailed
}

// ReasonMeaning returns the one-line meaning of word, or failed's meaning
// when word isn't in the set.
func ReasonMeaning(word string) string {
	w := ReasonWord(word)
	for _, r := range reasons {
		if r.Word == w {
			return r.Meaning
		}
	}
	return ""
}

// The row states. A listing row carries one; they describe a row, not a
// refusal, so they are not reason words.
const (
	RowOK                 = "ok"
	RowRootMissing        = "root-missing"
	RowRootUnreadable     = "root-unreadable"
	RowMidRefresh         = "mid-refresh"
	RowNotAWorkspace      = "not-a-workspace"
	RowSessionsUnreadable = "sessions-unreadable"
)

// RowStates returns every row state, in the order the reference page lists
// them.
func RowStates() []string {
	return []string{
		RowOK,
		RowRootMissing,
		RowRootUnreadable,
		RowMidRefresh,
		RowNotAWorkspace,
		RowSessionsUnreadable,
	}
}
