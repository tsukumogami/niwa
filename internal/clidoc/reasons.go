package clidoc

// ReasonFailed is the catch-all reason: an error that has no word of its own.
// Its refusal's detail carries the message.
const ReasonFailed = "failed"

// ReasonCheckFailed is the reason of a refusal that keeps an instance because
// a check couldn't run and holds no item.
const ReasonCheckFailed = "check-failed"

// ReasonUsage is the reason for a wrong command line; its meaning in reasons
// below lists the cases.
const ReasonUsage = "usage"

// ReasonWorkspaceUnknown is the reason for a --workspace value that names no
// registered workspace, or one whose root isn't usable.
const ReasonWorkspaceUnknown = "workspace-unknown"

// The reasons only dispatch gives, except that resume and retask also give
// ReasonEnvironmentUnusable, for a recorded launch environment whose
// directories no longer pass dispatch's checks.
const (
	ReasonDetachRequired      = "detach-required"
	ReasonSessionUnknown      = "session-unknown"
	ReasonDiskFloor           = "disk-floor"
	ReasonEnvironmentUnusable = "environment-unusable"
	ReasonWorkspaceUntrusted  = "workspace-untrusted"
)

// ReasonGitHubAPIURLInvalid is the reason a command gives when it is about to
// build a GitHub client and NIWA_GITHUB_API_URL fails niwa's check: dispatch,
// resume, workspace make and workspace retry.
const ReasonGitHubAPIURLInvalid = "github-api-url-invalid"

// The reasons niwa wait gives.
const (
	ReasonUnboundSession = "unbound-session"
	ReasonHasDependants  = "has-dependants"
	ReasonReasonInvalid  = "reason-invalid"
	ReasonSessionContext = "session-context"
)

// ReasonDraftUnreadable is the reason niwa watch draft and niwa watch review
// open give for a review whose draft file is there but can't be read.
const ReasonDraftUnreadable = "draft-unreadable"

// ReasonWaitClearFailed is the reason a follow-up to a niwa watch review gives
// when the review's koto wait couldn't be ended before its turn.
const ReasonWaitClearFailed = "wait-clear-failed"

// The reasons niwa watch review gives for a draft it won't copy out of a
// review's instance, and for a caller that may be the review's own session.
const (
	ReasonDraftMissing           = "draft-missing"
	ReasonDraftUnsafePath        = "draft-unsafe-path"
	ReasonDraftInvalid           = "draft-invalid"
	ReasonDraftNotCurrent        = "draft-not-current"
	ReasonCallerInStagedInstance = "caller-in-staged-instance"
)

// ReasonNotDispatched is the reason niwa sessions <target> and niwa mode set
// give for a session niwa dispatch didn't start.
const ReasonNotDispatched = "not-dispatched"

// The reasons niwa sessions <target> --last-message gives when it has no
// message to print.
const (
	ReasonNoTranscript = "no-transcript"
	ReasonNoMessage    = "no-message"
)

// ReasonPersonTurnRequired is the reason niwa mode set gave inside a session
// for a switch to interactive in a turn niwa couldn't tell a person typed. No
// command gives it now; it stays in the set so documents an earlier niwa
// wrote still parse.
const ReasonPersonTurnRequired = "person-turn-required"

// ReasonPersonSet is the reason niwa mode set and niwa wait clear give an
// agent that tries to release what a person asked for: an interactive mode or
// a hold.
const ReasonPersonSet = "person-set"

// The reasons the host-wide listings and the folder check give. Retask,
// resume, stop, cleanup, sessions and dispatch give ReasonNotInWorkspace too,
// and sessions ReasonMidRefresh, for the working directory.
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

// The reasons niwa workspace make and niwa workspace retry give.
const (
	ReasonReposEmpty           = "repos-empty"
	ReasonNameInvalid          = "name-invalid"
	ReasonRepoNameInvalid      = "repo-name-invalid"
	ReasonDerivedNameInvalid   = "derived-name-invalid"
	ReasonGroupNameInvalid     = "group-name-invalid"
	ReasonRepoNameDuplicate    = "repo-name-duplicate"
	ReasonDerivedNameDuplicate = "derived-name-duplicate"
	ReasonURLEmpty             = "url-empty"
	ReasonURLCredentials       = "url-credentials"
	ReasonURLInvalid           = "url-invalid"
	ReasonFolderInvalid        = "folder-invalid"
	ReasonFolderNotEmpty       = "folder-not-empty"
	ReasonFolderInWorkspace    = "folder-in-workspace"
	ReasonFolderInInstance     = "folder-in-instance"
	ReasonNameRegistered       = "name-registered"
	ReasonInstanceUnknown      = "instance-unknown"
	ReasonInstanceLocked       = "instance-locked"
	ReasonRepoUnknown          = "repo-unknown"
	ReasonRepoCloned           = "repo-cloned"
	ReasonRepoPathOccupied     = "repo-path-occupied"
)

// ReasonCallerUnplaced is the reason a command that places its caller (niwa
// mode set, niwa wait clear and niwa retire among them) gives when niwa can't
// place it: nothing marks it an agent, but an ancestor couldn't be read or it
// has no controlling terminal. niwa authority change and niwa dispatch
// --pass-on give it only for an agent session niwa can't match to one it
// dispatched, and niwa stop and niwa cleanup only when a sign of an agent is
// there or a use with no terminal can't be logged, and for niwa cleanup
// --confirm also when an ancestor couldn't be read. niwa watch review open and
// edit give it for an agent session they can't identify, and let a caller
// through whose one mark is having no terminal.
const ReasonCallerUnplaced = "caller-unplaced"

// The reasons only niwa authority change gives, in the order it checks them:
// the caller checks for a dispatcher session, then the three bounds.
const (
	ReasonSelfChange     = "self-change"
	ReasonNotDispatcher  = "not-dispatcher"
	ReasonPastCeiling    = "past-ceiling"
	ReasonPastChanger    = "past-changer"
	ReasonPastDispatcher = "past-dispatcher"
)

// ReasonPersonOnly is the reason a command only a person runs gives an agent
// session. niwa dispatch --pass-on and niwa authority change --add-pass-on give
// it to a dispatched session asking to give the pass-on right; niwa authority
// change checks it after self-change and not-dispatcher and before the three
// bounds. niwa watch --once and niwa watch discard give it to any agent
// session, one niwa can't identify included, before they read or change
// anything; only a usage error comes first.
const ReasonPersonOnly = "person-only"

// ReasonTargetUnusable is the reason niwa authority change gives when the
// session it names has no authority record it can change: no usable dispatch
// id or instance, a copy that is missing, unreadable or malformed, one a
// later niwa wrote, one that belongs to another session by now or for which
// that can't be read, or a change that would take it past the size limit.
const ReasonTargetUnusable = "target-unusable"

// Reasons that several commands and the library give. ReasonHeldByProgram is
// every command's word for an instance or a session it leaves alone because a
// program that hosts Claude Code holds it.
const (
	ReasonHeldByProgram  = "held-by-program"
	ReasonHoldUnreadable = "hold-unreadable"
	ReasonInstanceGone   = "instance-gone"
	ReasonSessionRunning = "session-running"
	ReasonStateUnknown   = "state-unknown"
	ReasonProtected      = "protected"
)

// The reasons only niwa retire gives. It gives session-running, concurrency,
// state-unknown, not-dispatched, instance-gone, caller-unplaced,
// unbound-session and session-context too.
const (
	ReasonInsideInstance = "inside-instance"
	ReasonNotOver        = "not-over"
	ReasonNoTerminal     = "no-terminal"
	ReasonNotConfirmed   = "not-confirmed"
)

// The reasons niwa cleanup gives in a workspace that has it confirm the
// session it removes. It gives session-context, caller-unplaced, no-terminal
// and not-confirmed too, for --confirm.
const (
	ReasonSessionUnrecorded  = "session-unrecorded"
	ReasonSessionUnconfirmed = "session-unconfirmed"
	ReasonSessionTwoIDs      = "session-two-ids"
)

// ReasonKeptEntryUnknown is the reason niwa kept clear gives for a name the
// kept set holds no entry for.
const ReasonKeptEntryUnknown = "kept-entry-unknown"

// The reasons niwa release add, list, withdraw and log give. The first four
// are the forge's contradictions of a proof, which internal/release names
// too.
const (
	ReasonReleaseNotMerged       = "release-not-merged"
	ReasonReleaseCommitNotInPR   = "release-commit-not-in-pr"
	ReasonReleaseWrongBase       = "release-wrong-base"
	ReasonReleaseOtherRepository = "release-other-repository"
	ReasonReleaseProofInvalid    = "release-proof-invalid"
	ReasonReleaseUnchecked       = "release-unchecked"
	ReasonReleaseItemUnknown     = "release-item-unknown"
	ReasonReleaseNotAuthorized   = "release-not-authorized"
	ReasonReleaseInsideInstance  = "release-inside-instance"
	ReasonReleaseUnwritten       = "release-unwritten"
	ReasonReleaseAPIURLInvalid   = "release-api-url-invalid"
	ReasonRemovalRecordUnwritten = "removal-record-unwritten"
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
// reverse. Each meaning is the page row's text, without its backticks and
// with a closing period; the page test compares the two, so a change to one
// is a change to both.
var reasons = []Reason{
	// Shared by the commands that take a session target.
	{"unknown-target", "No session in the workspace in scope matches the target exactly, and every launch record in the store passed its file checks. For cleanup and retire, every session record in the workspace could be read too. This includes a session's old id after niwa resume re-keyed it, unless the command finds it in a record that still holds it."},
	{"ambiguous-target", "More than one session matches the target."},
	{ReasonNotDispatched, "The session wasn't started by niwa dispatch, such as a niwa watch review session, so it has no recorded mode or facts. A reaped or destroyed session gets this too: its launch record is kept for resume, but no session record written by dispatch is left. For niwa destroy and niwa reset, no session mapping or lineage entry records the instance an agent session named, so only a person destroys or resets it. The retask core gives it when the observer or niwa authority change names a niwa watch review, which only a follow-up or the wake pass may wake."},
	{ReasonNoTranscript, "niwa sessions <target> --last-message found no transcript to read: its session record names no instance, the account's home can't be read or `HOME` or `CLAUDE_CONFIG_DIR` names another, or the transcript is missing, isn't a regular file, isn't owned by the caller or can't be read."},
	{ReasonNoMessage, "niwa sessions <target> --last-message read the transcript's last part and found no message from the session in it."},

	// Retask's other published state words.
	{"invalid-record", "The launch record or the session record fails a check, or holds an id niwa won't pass to a command. A launch record that fails its file checks (one niwa can open, not a symlink, a regular file, yours, mode 0600) is never read, so niwa names it whenever it may be the target's: the target is its dispatch id, nothing else matches, or the session matched has a session record and no launch record that passes its checks. A follow-up to a niwa watch review gets it for a staged record with no launch options digest (until a niwa watch pass records one) or one niwa didn't write, no settings digest, no list of what the session may read, a list of variables to keep from commands that lacks a name niwa now always lists or no usable instance path, or one that changed while retask read it. A review refused over either list was staged by an older niwa and has to be discarded."},
	{"instance-gone", "The instance directory is gone."},
	{"instance-occupied", "Something other than the instance occupies its path."},
	{"transcript-gone", "No transcript of the session exists that niwa can accept as this worker's; detail names the folders niwa looked in, and any file it didn't accept."},
	{"transcript-dir-gone", "The session's transcript is there, but the directory it belongs to, a worktree since removed, is gone, so a wake wouldn't find it; detail names both."},
	{"hooks-missing", "The session can only be continued in a directory, such as a worktree, where the PreToolUse hooks the workspace configuration declares aren't all in force, or where its settings can't be read to tell; detail names the directory, what is missing and what installs it."},
	{"dir-not-trusted", "The session can only be continued in a directory, such as a worktree, that Claude Code won't start in, since its user configuration trusts neither that directory nor the repository it belongs to; detail names the directory and what gets it trusted."},
	{"job-entry-gone", "Claude Code no longer lists the session."},
	{"state-unknown", "niwa can't tell what state the session is in. retask also refuses with this word, before it wakes a session that reads busy or failed with no process listed, when it finds a running process of the session or can't tell whether there is one; the error says which. For cleanup and retire, this includes an instance that a damaged session record names or may name. It's also given for an instance whose launch record names a session that Claude Code still lists and that has no session record. For unprotect, it's given to an agent's session that didn't make the entry, while a session mapping or lineage entry of the workspace can't be read; the detail names the file. The wake pass also refuses a session with this word, and stops nothing, while its state file is damaged or from a newer niwa; the line it prints then names the file, and the session watcher guide says what repairs it."},
	{"held-for-person", "The session set a hold with niwa wait set; retask leaves it alone until the hold is lifted."},
	{"hold-unreadable", "The session has a hold record that is there but can't be read, so retask can't tell whether it asked not to be woken."},
	{"busy", "For retask, the worker is in the middle of a turn, or its job state reads that way while Claude Code shows no running process for it. In the second case waiting doesn't help and there is no turn to interrupt; the error names what wakes it. For watch decide, another niwa command holds the workspace's watch lock: nothing was recorded, so try again once it finishes."},
	{"policy-tightened", "Under the permission mode current policy gives a new dispatch, the worker may not go on in its recorded one, and a wake can't give it another. The detail names both modes; continue the work with a new dispatch."},
	{"options-drift", "The options Claude Code saved for the job differ from the launch record (the model and the session name aren't compared), or hold a --model retask can't carry into the wake. For a niwa watch review, the options saved for its session can't be read, don't pass the review's saved-options check, or don't match the launch options digest its staged record holds."},
	{"review-locked", "A follow-up named a niwa watch review whose instance lock another command or program holds, or the platform has no file locking; nothing was sent and the review is as it was."},
	{"review-working", "A follow-up named a niwa watch review whose session is in the middle of a turn; a follow-up is never queued and never interrupts a review's turn."},
	{"no-session-id", "A follow-up named a niwa watch review whose staged record holds no session id, so there is no session to resume."},
	{"settings-drift", "A follow-up named a niwa watch review whose instance settings differ from the settings digest its staged record holds, or whose settings the review's gate refused when it re-applied them, or whose instance one of niwa's checks refused, as over a login stored in a git configuration."},
	{ReasonWaitClearFailed, "A follow-up named a niwa watch review whose koto wait couldn't be ended, or couldn't be read, before its turn; nothing was sent, and the text isn't queued."},
	{"stray-session", "Another session is rooted in the instance."},
	{"open-elsewhere", "Another program has the session open; closing it in that program frees it."},
	{"concurrency", "Another command or program holds the instance's lock, another niwa command holds the session's state lock, its authority record's lock or the kept set's lock, or the platform has no file locking. niwa kept clear --due also gives it when the kept set can't be read; nothing was removed. For resume, also another command that changed the session's launch record as this one started."},
	{"agent-unsupported", "The session's agent declares no way to do what was asked, or isn't one niwa knows."},
	{"build-forks", "The Claude Code build is too old to continue a session in place, or can't be read."},
	{"stop-failed", "Claude Code's stop of the session failed."},
	{"settle-timeout", "The stop didn't take effect, or the job state didn't read done or stopped, within the settle bound."},
	{"copy-started", "Claude Code started a copy instead of continuing the session; retask removed the copy."},
	{"copy-left", "Claude Code started a copy and retask couldn't remove it."},
	{"copy-kept", "retask stopped a copy Claude Code started, or resume a job it couldn't finish re-keying, and left it in place, because the job directory its removal would delete holds unsaved work or couldn't be checked for it."},
	{"wake-unconfirmed", "The wake ran but the listing never showed the same session running."},
	{"woke-with-drift", "The wake continued the session, but its saved options now differ from the launch record."},

	// Every command.
	{"usage", "The command line is wrong: a missing, empty or extra argument, an argument that starts with a dash, an unknown flag or one whose value is missing or empty, or a prompt retask or resume can't pass on."},
	{ReasonFailed, "An error with no word of its own; detail carries the message."},

	// Stop and cleanup.
	{"short-id-shared", "Another listed session shares the short id the stop or the removal would use."},

	// Cleanup, and destroy for unpushed-work.
	{"session-running", "The session is still running; stop it first with niwa stop."},
	{"instance-shared", "Another session that exists, or might, uses the same instance."},
	{"instance-in-use", "A live process is still using the instance."},
	{ReasonHeldByProgram, "A program that hosts Claude Code holds a session in the instance or the session the command names, or began to register one a moment ago, or a holder record that may name the instance can't be read. Retask and resume give it before they stop or start anything. No flag waives it. The program ends its hold when it is done, and if the program is gone, a person ends it with niwa hold end."},
	{ReasonProtected, "The workspace's list of protected instances names the instance, or niwa can't tell whether it does: the list can't be read, an older one that seems to be this workspace's hasn't been taken over, or the instance's own state can't be read while an entry matches no instance. Nothing is asked or removed. No flag waives it, for a person either."},
	{"removal-gate", "The workspace's before-removal gate refused, or its setting couldn't be read."},
	{"unpushed-work", "The instance holds unpushed work or work the removal rule keeps it for; the refusal's losses lists it; for cleanup, its detail also names niwa cleanup --discard-unpushed <target> as what a session above the worker in its dispatch lineage, or a person from a terminal outside any agent session, runs to let the work go."},
	{ReasonCheckFailed, "No item is held, but a check couldn't run, so the instance was kept; the refusal's removal_answer is could-not-check and its checks lists each check that couldn't run. Run the command again."},
	{"cleanup-incomplete", "Something is mounted in the instance, or niwa couldn't tell or couldn't begin the removal, and nothing was removed; a removal step failed partway through; or a linked worktree moved aside for Claude Code's removal of the session, by this cleanup or an earlier one, couldn't be moved or put back, or its journal can't be trusted; the refusal's records says what happened to each record, its detail names any worktree not back at both its paths, and under --discard-unpushed, once the instance's removal has started, its losses names the work the scan found."},

	// Cleanup, where the workspace sets confirm_session.
	{ReasonSessionUnrecorded, "The workspace sets confirm_session and koto has no record of the session on this computer. A person at a terminal removes it anyway with niwa cleanup --confirm <target>."},
	{ReasonSessionUnconfirmed, "The workspace sets confirm_session and niwa couldn't confirm koto's record of the session, or Claude Code's record of the session is gone, so niwa can't tell whether it has a second id. A person at a terminal removes it anyway with niwa cleanup --confirm <target>."},
	{ReasonSessionTwoIDs, "The workspace sets confirm_session and Claude Code's record gives the session two ids; detail ends with both. A person at a terminal removes it anyway with niwa cleanup --confirm <target>."},

	// Retire.
	{ReasonInsideInstance, "niwa retire was run from a reap's on-reap command, or with its working directory, or the working directory of a process it runs under, inside the instance it would remove. niwa kept clear was run from a dispatched session or a reap's on-reap command, or under a process whose working directory is inside an instance of the workspace, or niwa couldn't tell."},
	{ReasonNotOver, "The over command's last answer for the unit was not over, and --override-not-over wasn't given."},
	{ReasonNoTerminal, "--override-not-over, niwa cleanup --confirm, or niwa kept clear of an entry not yet due, needs a person to type a confirmation code, and niwa has no controlling terminal to ask on. niwa cleanup --discard-unpushed was given by a program with no controlling terminal and no agent detected; nothing was removed."},
	{ReasonKeptEntryUnknown, "niwa kept clear was given an <instance>/<entry> name the kept set holds no entry for; nothing was removed."},
	{ReasonNotConfirmed, "The code typed at the confirmation prompt didn't match, or nothing was typed; for cleanup, also a target that names another session by the time the code was typed."},

	// Release.
	{ReasonReleaseNotMerged, "The pull request the proof names isn't merged; nothing was recorded."},
	{ReasonReleaseCommitNotInPR, "The item's commit isn't in the history of the pull request's last head, the forge doesn't know it, or it was already in the pull request's base; nothing was recorded."},
	{ReasonReleaseWrongBase, "The pull request was merged into a branch other than its repository's default branch; nothing was recorded."},
	{ReasonReleaseOtherRepository, "The pull request was merged into a repository that is neither the one the workspace configuration names for the item nor its fork parent; nothing was recorded."},
	{ReasonReleaseProofInvalid, "--pr is neither a pull request URL nor a pull request number; nothing was recorded."},
	{ReasonReleaseUnchecked, "niwa couldn't check the proof (the cause is not-github, access-denied, not-found or forge-error), or the workspace configuration can't be read; nothing was recorded. --unchecked records the release as unchecked for the one item named."},
	{ReasonReleaseItemUnknown, "The target names no instance, or the instance has no such branch or detached HEAD, holds no release of it to withdraw, or records no creation time, or the item's names aren't ones niwa takes."},
	{ReasonReleaseNotAuthorized, "The release authorizer refused the caller before the forge was asked; nothing was recorded."},
	{ReasonReleaseInsideInstance, "release add or withdraw was run from inside an instance of the workspace, from a dispatched session or a reap's on-reap command, or under a process whose working directory is inside one, or niwa couldn't tell; nothing was changed."},
	{ReasonReleaseUnwritten, "The instance's release file couldn't be written; the releases it held before are as they were."},
	{ReasonReleaseAPIURLInvalid, "NIWA_GITHUB_API_URL is set but isn't an https URL naming a host, free of a user, a password, a query, a fragment and control, format and line-separator characters, so release add won't send the GitHub token there; the forge wasn't asked and nothing was recorded, --unchecked or not."},

	// Cleanup and destroy.
	{ReasonRemovalRecordUnwritten, "The removal record of what the removal lets go couldn't be written, so nothing was removed: destroy and cleanup keep the instance, and worktree destroy keeps the branch."},

	// Stop and cleanup with --workspace.
	{"workspace-unknown", "The workspace named with --workspace isn't in the registry, or its root isn't usable."},

	// Wait.
	{ReasonUnboundSession, "For niwa wait set, CLAUDE_CODE_SESSION_ID is unset, malformed or names no session that niwa dispatch mapped; for niwa instance state-path, CLAUDE_CODE_SESSION_ID is unset or malformed, so niwa can't tell which session is calling; for niwa wait clear and niwa mode set, the caller is an agent niwa can't identify by a caller key: it has none, or its key identifies no dispatched session; for niwa retire, niwa stop, niwa cleanup, niwa destroy and niwa reset, also when it has no key and its Claude Code session record names no keyless session niwa dispatch started."},
	{ReasonHasDependants, "Sessions this one dispatched are still listed, so it hands its question up instead of holding."},
	{ReasonReasonInvalid, "The hold's reason is empty, over 512 bytes, or holds a control, line-break or format character."},
	{ReasonSessionContext, "An agent session named a session outside its dispatch subtree: not itself and not one it dispatched, directly or through the sessions it dispatched; for niwa retire, also an agent that asked for --override-not-over, which only a person may give; for niwa cleanup, also an agent that asked for --confirm where there was something to confirm; for niwa destroy and niwa reset, an agent session that named an instance one of whose sessions is outside its subtree, or for niwa destroy the whole workspace, which only a person destroys; for niwa kept clear, an agent session that named an entry not yet due, which only a person clears."},
	{ReasonCallerUnplaced, "niwa can't place the caller: nothing marks it an agent, but an ancestor couldn't be read or it has no controlling terminal, so the act is refused; for niwa authority change and niwa dispatch --pass-on, only an agent session niwa can't match to one it dispatched, since a caller with no agent detected is a person there, with a terminal or without; for niwa stop and niwa cleanup, only a caller with a sign of an agent, such as CODEX_THREAD_ID, that niwa can't place, or one with no terminal whose use couldn't be recorded in ~/.niwa/unattended.log, since any other is a person there too; for niwa cleanup --confirm, also a caller at a terminal with a process above it that niwa couldn't read, where there was something to confirm; for niwa destroy and niwa reset, a caller whose one mark is that it has no terminal goes through as a person instead when the account's ~/.config/niwa/config.toml lists the command in [global] unattended_person_commands and neither HOME nor XDG_CONFIG_HOME names a directory elsewhere, and the refusal names that key; for niwa watch review open and edit, a caller that runs in an agent session, or may, and that niwa can't identify, such as an interactive chat at the workspace root or a Codex chat, while a program whose one mark is that it has no terminal goes through."},
	{ReasonTargetUnusable, "The session has no authority record niwa authority change can change: its records name no usable dispatch id or instance, the workspace root's copy is missing, unreadable or malformed, a later niwa wrote it, its instance belongs to another session by now, the record that says which session it belongs to can't be read, or the change would take it past the size limit; nothing changed."},
	{ReasonSelfChange, "A session asked niwa authority change to change its own authority, adding or removing alike; nothing changed."},
	{ReasonNotDispatcher, "A session asked niwa authority change to change a session it didn't dispatch directly, as the parent dispatch id in the target's record at the workspace root names it: a grandchild, a sibling's child or a session a person started; nothing changed."},
	{ReasonPastCeiling, "niwa authority change was asked to add an authority outside the workspace's grant ceiling, or to move a session to a level wider than the level ceiling; the detail names each and the ceiling's source, and nothing changed."},
	{ReasonPastChanger, "A dispatcher session asked niwa authority change to add an authority it doesn't hold, or to move its child to a level wider than its own; the detail names each, and nothing changed."},
	{ReasonPastDispatcher, "niwa authority change was asked to add an authority the target's dispatcher doesn't hold, or to move it to a level wider than that dispatcher's, or past the root share for a session no other session dispatched; or niwa dispatch --pass-on or niwa authority change --add-pass-on was asked to give a pass-on right the dispatcher (or the root share) doesn't hold; the detail names the dispatcher's session, and nothing changed or launched."},
	{ReasonPersonOnly, "An agent session asked for what only a person does: to give the pass-on right, or to run niwa watch --once, which a schedule runs too, or niwa watch discard, whether or not niwa can identify the session; nothing was written, launched, staged or discarded."},
	{ReasonPersonTurnRequired, "No command gives it now. An earlier niwa mode set gave it for a switch to interactive inside a session in a turn niwa couldn't tell a person typed; it stays in the set so documents from that niwa still parse."},
	{ReasonPersonSet, "An agent tried to release what a person asked for: to switch a session to auto off an interactive mode a person asked for, or to lift a hold a person asked for. A mode or hold with no record of who set it reads as a person's. Only a person can release it."},

	// Dispatch.
	{ReasonDetachRequired, "--json was given without --detach; dispatch created nothing."},
	{ReasonSessionUnknown, "The worker was launched but niwa couldn't identify its session; the refusal's session names the dispatch id and the instance, which the rollback has already removed unless it said on standard error that it kept it."},
	{ReasonDiskFloor, "Free disk on the workspace's volume is under this machine's launch floor; dispatch created nothing."},
	{ReasonEnvironmentUnusable, "The --environment document, a PATH or plugin directory it names or the launch record holds, or a declared plugin's copy can't be used, or the agent can't carry one; dispatch's rollback removes any instance it made, and resume and retask restore, launch, stop and wake nothing."},
	{ReasonWorkspaceUntrusted, "Claude Code trusts neither the workspace root nor a directory above it, and the workspace doesn't set [claude] trust_instances, so Claude Code would refuse the worker; no instance was created. The detail names the root and what a person runs to trust it."},
	{ReasonGitHubAPIURLInvalid, "NIWA_GITHUB_API_URL is set but isn't an https URL naming a host, free of a user, a password, a query, a fragment and control, format and line-separator characters, so niwa won't send GitHub a request there; nothing was made or changed."},

	// The host-wide listings.
	{ReasonGlobalConfigUnreadable, "niwa's global config can't be read."},
	{ReasonGlobalConfigInvalid, "niwa's global config doesn't parse, or it is past niwa's limits on size and nesting."},

	// The folder check, and for not-in-workspace also retask, resume and
	// dispatch, and stop and cleanup run without --workspace, from a working
	// directory outside any workspace.
	{ReasonFolderMissing, "The folder doesn't exist or isn't a directory."},
	{ReasonMidRefresh, "The workspace was left partway through a configuration refresh."},
	{ReasonNotWorkspaceRoot, "The folder is inside a workspace but isn't its root; the refusal's root names the root."},
	{ReasonNotInWorkspace, "The folder, or for the other commands the working directory, isn't in any workspace; stop and cleanup give it only when --workspace wasn't given."},
	{ReasonConfigUnreadable, "The workspace configuration can't be read."},
	{ReasonConfigSyntax, "The workspace configuration isn't valid TOML."},
	{ReasonConfigInvalid, "The workspace configuration fails niwa's checks, or it is past niwa's limits on size and nesting."},

	// Workspace make and workspace retry.
	{ReasonReposEmpty, "No --repo was given."},
	{ReasonNameInvalid, "The workspace name breaks the name grammar."},
	{ReasonRepoNameInvalid, "A name given with name=, or for a retry the repository's name in the workspace configuration, breaks the name grammar."},
	{ReasonDerivedNameInvalid, "The name derived from a URL breaks the name grammar; give one with name=."},
	{ReasonGroupNameInvalid, "A group given with group=, or for a retry the repository's group in the workspace configuration, breaks the name grammar."},
	{ReasonRepoNameDuplicate, "Two repositories are given the same name."},
	{ReasonDerivedNameDuplicate, "Two repositories end up with the same name, at least one of them derived from its URL."},
	{ReasonURLEmpty, "A --repo value has an empty URL."},
	{ReasonURLCredentials, "A URL carries a password, or an http or https URL carries user information or a query string."},
	{ReasonURLInvalid, "A URL has a shape that could make git run a command: it starts with -, uses a <helper>:: transport, holds whitespace or a control character, or names an SSH host that starts with -."},
	{ReasonFolderInvalid, "The folder path holds a control character, is a symlink, or isn't a directory."},
	{ReasonFolderNotEmpty, "The folder holds an entry, a hidden one included, or another make claimed it first."},
	{ReasonFolderInWorkspace, "The folder is inside an existing workspace."},
	{ReasonFolderInInstance, "The folder is inside an existing instance."},
	{ReasonNameRegistered, "The workspace name is registered at another root."},
	{ReasonInstanceUnknown, "No instance of the workspace has that name, or its state can't be read; pass the instance name, not a path."},
	{ReasonInstanceLocked, "Another command or program holds the instance."},
	{ReasonRepoUnknown, "The instance's configuration lists no repository of that name."},
	{ReasonRepoCloned, "The repository is already cloned."},
	{ReasonRepoPathOccupied, "The repository's directory exists and isn't empty, or it or its group directory is a symlink."},

	// niwa watch decide's words. A watcher pass holding the workspace's
	// watch lock past the wait is busy.
	{"not-eligible", "The caller isn't the developer at a terminal: it runs in a staged session or inside a staged instance, in a session a niwa launch started, or niwa can't tell."},
	{"not-waiting", "The staged session has no open question addressed to it, or koto can't read one."},
	{"stop-unconfirmed", "niwa can't confirm the staged session stopped: the process listing failed, or a process still uses its instance or koto store."},
	{"store-tampered", "The staged instance's settings changed, or its koto store holds a link, a hard-linked or non-regular file, a denied name, or a decision or answer niwa didn't record."},
	{"staged-earlier", "An older niwa staged the session, and its settings aren't the ones this niwa requires; they are as they were staged. Read the draft. Move it out of the instance if you want to keep it, or delete it. Then have a person run niwa watch discard with the session's handle, from a terminal. If it keeps the session, the line it prints says why."},
	{"copy-limit", "The koto store or the exported docs/ tree is over 4096 entries or 64 MiB."},
	{"koto-failed", "koto is missing or outside the supported versions, or a koto command failed, timed out or printed what niwa can't read."},
	{"already-decided", "The staged document was decided already; decide finished any step left undone and recorded no new decision."},

	// niwa watch draft's word for a draft it found but can't read.
	{ReasonDraftUnreadable, "The review's draft file is there but can't be read; nothing of it is printed, and the command exits 8."},
	{ReasonDraftMissing, "The review's instance holds no watch-review-draft.json yet; for edit, no copy has been captured, and edit never captures one."},
	{ReasonDraftUnsafePath, "The draft isn't a file niwa copies: a link, a hard link, a directory or other special file, a file outside the review's instance or not owned by the user, or one larger than 1 MiB; for edit, the file the editor saved is a link, a hard link or not the user's; nothing was written."},
	{ReasonDraftInvalid, "The draft isn't a niwa.review-draft/v1 document for the commit under review, holds a character outside the allowlist, or is over a cap; the detail names the field, and for a character its line and column, and nothing was written."},
	{ReasonDraftNotCurrent, "The draft or its captured copy may not be for the commit under review: the review was continued or staged by an older niwa, the copy is of an earlier commit, the review session is still working or niwa can't tell, or the copy changed while edit's editor was open; the detail says which and what to do."},
	{ReasonCallerInStagedInstance, "The command runs in a staged session, in or under a staged instance, or in a niwa watch review's own session, or niwa can't rule that out because the processes above it, the working directory or a staged record can't be read."},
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
