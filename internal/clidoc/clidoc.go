// Package clidoc is the one parseable output form niwa's session commands
// print under --json: the document kinds, the session identity object, the
// shared refusal document, the closed set of reason words and the encoder.
//
// Every document is one JSON object followed by a newline, with
// "schema": "niwa.<kind>/v<n>" as its first key. docs/guides/program-results.md
// is the reference page for all of it, and a test in this package fails when
// the page and the package disagree on a kind or a word.
//
// The package imports nothing from internal/cli, so commands depend on it and
// never the other way round.
package clidoc

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// The document kinds. Each command's success is its own kind, and every
// refusal from every command is KindRefusal.
const (
	KindRetask         = "niwa.retask/v1"
	KindResume         = "niwa.resume/v1"
	KindStop           = "niwa.stop/v1"
	KindCleanup        = "niwa.cleanup/v1"
	KindWorkspaceList  = "niwa.workspace.list/v1"
	KindSessionList    = "niwa.session.list/v1"
	KindWorkspaceCheck = "niwa.workspace.check/v1"
	KindDispatch       = "niwa.dispatch/v1"
	KindWait           = "niwa.wait/v1"
	KindRefusal        = "niwa.refusal/v1"

	// KindSessionFacts is the facts of one dispatched session, printed by
	// niwa sessions <target>.
	KindSessionFacts = "niwa.session.facts/v1"

	// KindSessionMessage is the last message of one dispatched session,
	// printed by niwa sessions <target> --last-message.
	KindSessionMessage = "niwa.session.message/v1"

	// KindMode is the result of niwa mode set.
	KindMode = "niwa.mode/v1"

	// KindCreateProgress is one line of the progress stream niwa workspace
	// make and niwa workspace retry print under --json before their result.
	KindCreateProgress = "niwa.create.progress/v1"

	// KindWorkspaceMake and KindWorkspaceRetry are the results that end those
	// two commands' streams.
	KindWorkspaceMake  = "niwa.workspace.make/v1"
	KindWorkspaceRetry = "niwa.workspace.retry/v1"

	// KindWatchScheduleStatus is the result of niwa watch schedule status.
	KindWatchScheduleStatus = "niwa.watch.schedule.status/v1"

	// KindWatchStaged is the result of niwa watch staged.
	KindWatchStaged = "niwa.watch.staged/v1"

	// KindVerdicts is the removal rule's verdict on each unit, printed by
	// niwa reap --verdict-only --json.
	KindVerdicts = "niwa.verdicts/v1"

	// KindGateRecord is a session's guarded steps and authority answers,
	// printed by niwa gate record --json.
	KindGateRecord = "niwa.gate.record/v1"

	// KindRetire is the result of niwa retire: the unit was marked and either
	// removed or kept.
	KindRetire = "niwa.retire/v1"

	// KindStatePath is the session-state file a session should read, printed
	// by niwa instance state-path.
	KindStatePath = "niwa.instance.statepath/v1"

	// The results of niwa release add, list, withdraw and log.
	KindReleaseAdd      = "niwa.release.add/v1"
	KindReleaseList     = "niwa.release.list/v1"
	KindReleaseWithdraw = "niwa.release.withdraw/v1"
	KindReleaseLog      = "niwa.release.log/v1"

	// KindDestroy is the result of niwa destroy of one instance, and
	// KindWorktreeDestroy that of niwa worktree destroy of one worktree.
	KindDestroy         = "niwa.destroy/v1"
	KindWorktreeDestroy = "niwa.worktree.destroy/v1"

	// KindWatchDecide is the decision niwa watch decide --json prints.
	KindWatchDecide = "niwa.watch.decide/v1"

	// KindAuthorityChange is the result of niwa authority change: what
	// changed and whether the session was told.
	KindAuthorityChange = "niwa.authority.change/v1"

	// KindKeptClear is the result of niwa kept clear: the parts removed and
	// the ones kept.
	KindKeptClear = "niwa.kept.clear/v1"
	// KindWatchDraft is one review's draft, as niwa watch draft --json
	// prints it.
	KindWatchDraft = "niwa.watch.draft/v1"
	// KindWatchReview is a review's captured draft with its target and
	// digest, as niwa watch review open --json prints it.
	KindWatchReview = "niwa.watch.review/v1"
	// KindWatchDiscard is what niwa watch discard --json did with each
	// review it was given.
	KindWatchDiscard = "niwa.watch.discard/v1"
	// KindProtected is the workspace's list of protected instances, as niwa
	// list --protected --json prints it.
	KindProtected = "niwa.protected/v1"
)

// Kinds returns every kind the package defines, reserved ones included, in
// the order the reference page lists them.
func Kinds() []string {
	return []string{
		KindRetask,
		KindResume,
		KindStop,
		KindCleanup,
		KindWorkspaceList,
		KindSessionList,
		KindWorkspaceCheck,
		KindDispatch,
		KindWait,
		KindRefusal,
		KindSessionFacts,
		KindSessionMessage,
		KindMode,
		KindCreateProgress,
		KindWorkspaceMake,
		KindWorkspaceRetry,
		KindWatchScheduleStatus,
		KindVerdicts,
		KindGateRecord,
		KindRetire,
		KindWatchStaged,
		KindStatePath,
		KindWatchDecide,
		KindReleaseAdd,
		KindReleaseList,
		KindReleaseWithdraw,
		KindReleaseLog,
		KindDestroy,
		KindWorktreeDestroy,
		KindAuthorityChange,
		KindKeptClear,
		KindWatchDraft,
		KindWatchReview,
		KindWatchDiscard,
		KindProtected,
	}
}

// The words a niwa.session.list/v1 row's dispatch_role takes: the role the
// session was dispatched with (niwa dispatch --dispatch-role), or
// DispatchRoleNone for a session dispatched without one, one niwa didn't
// dispatch, and one whose session record was written before niwa recorded
// roles. The role is read from the session record dispatch wrote and never
// guessed from the session's name or the sessions it dispatched.
const (
	DispatchRoleDirector = "director"
	DispatchRoleManager  = "manager"
	DispatchRoleWorker   = "worker"
	DispatchRoleNone     = "none"
)

// DispatchRoles lists every word dispatch_role takes, the page test's
// reference.
func DispatchRoles() []string {
	return []string{DispatchRoleDirector, DispatchRoleManager, DispatchRoleWorker, DispatchRoleNone}
}

// ThrowawayPrefix begins the slug of a session niwa dispatch --throwaway
// started, so that a person who sees one of its permission prompts knows not to
// approve it. The recorded name is the only mark such a session has: a
// niwa.session.list/v1 row's throwaway is read from it. A recorded member of its
// own would cost more than it tells: an older niwa drops one it doesn't know
// when it rewrites a session mapping, and its removal can't read a launch record
// that holds one.
const ThrowawayPrefix = "throwaway_dont_approve_"

// The words a niwa.session.list/v1 row's session_role takes: SessionRolePRReviewer
// for a review niwa watch staged, read from its staged record, and
// SessionRoleNone for every other row.
const (
	SessionRolePRReviewer = "pr-reviewer"
	SessionRoleNone       = "none"
)

// SessionRoles lists every word session_role takes, the page test's
// reference.
func SessionRoles() []string {
	return []string{SessionRolePRReviewer, SessionRoleNone}
}

// StalePassagesAboutReviews are two passages written before reviews were
// listed, which read as if a review were a session record niwa didn't
// dispatch. The page test checks the guide for them and a test in
// internal/cli checks the niwa sessions help, so neither comes back.
var StalePassagesAboutReviews = []string{
	"niwa didn't dispatch it (a `niwa watch` review",
	"niwa watch reviews among them, show a dash",
}

// The words a review row's need takes, and the reasons an unavailable need
// gives.
const (
	ReviewNeedNone        = "none"
	ReviewNeedOpen        = "open"
	ReviewNeedUnavailable = "unavailable"

	ReviewNeedReasonKotoVersion = "koto-version"
	ReviewNeedReasonNoSessionID = "no-session-id"
	// The reasons a failed attempt on the review's koto anchor gives.
	ReviewNeedReasonAnchorForeign  = "anchor-foreign"
	ReviewNeedReasonInvalidRecord  = "invalid-record"
	ReviewNeedReasonTooManyNeeds   = "too-many-needs"
	ReviewNeedReasonRaiseFailed    = "raise-failed"
	ReviewNeedReasonWithdrawFailed = "withdraw-failed"
	ReviewNeedReasonWaitFailed     = "wait-failed"
	ReviewNeedReasonClearFailed    = "clear-failed"
	// ReviewNeedReasonUnknown: the record holds an unavailable need with a
	// reason this niwa doesn't know, so the row says the reason is unknown
	// rather than print the record's word or none.
	ReviewNeedReasonUnknown = "unknown"
)

// ReviewNeeds lists every word a review row's need takes, the page test's
// reference.
func ReviewNeeds() []string {
	return []string{ReviewNeedNone, ReviewNeedOpen, ReviewNeedUnavailable}
}

// ReviewNeedReasons lists every reason an unavailable need gives, the page
// test's reference.
func ReviewNeedReasons() []string {
	return []string{ReviewNeedReasonKotoVersion, ReviewNeedReasonNoSessionID, ReviewNeedReasonAnchorForeign,
		ReviewNeedReasonInvalidRecord, ReviewNeedReasonTooManyNeeds, ReviewNeedReasonRaiseFailed,
		ReviewNeedReasonWithdrawFailed, ReviewNeedReasonWaitFailed, ReviewNeedReasonClearFailed,
		ReviewNeedReasonUnknown}
}

// Review is the review object of a niwa.session.list/v1 row whose
// session_role is pr-reviewer. Every member is read from the review's staged
// record, which only the watch pass writes, except HasDraft and
// DraftUnreadable, which are read from the draft file. URL is built from the record's owner, repository and
// number, never copied from the record. Title passed watch.CleanTitle when
// the pass stored it, and Clean when the row was built.
type Review struct {
	Request       string `json:"request"`
	URL           string `json:"url"`
	Title         string `json:"title"`
	Handle        string `json:"handle"`
	State         string `json:"state"`
	DraftedCommit string `json:"drafted_commit,omitempty"`
	HeadCommit    string `json:"head_commit,omitempty"`
	HasDraft      bool   `json:"has_draft"`
	// DraftUnreadable is true when the draft file is there but can't be
	// read; HasDraft is false then.
	DraftUnreadable bool   `json:"draft_unreadable,omitempty"`
	Need            string `json:"need"`
	NeedReason      string `json:"need_reason,omitempty"`
	// Note says a person's answer to a need hasn't reached the review and
	// how to pass it on; empty when there is nothing to say.
	Note string `json:"note,omitempty"`
}

// WatchDraft is the niwa.watch.draft/v1 document: one review's draft and the
// facts a reader needs to judge it, the same values the review's listing row
// carries. Text is the draft as watch.CleanDraft leaves it, empty when
// HasDraft is false.
type WatchDraft struct {
	Schema        string `json:"schema"`
	Request       string `json:"request"`
	URL           string `json:"url"`
	Title         string `json:"title"`
	DraftedCommit string `json:"drafted_commit"`
	HeadCommit    string `json:"head_commit"`
	State         string `json:"state"`
	HasDraft      bool   `json:"has_draft"`
	Text          string `json:"text"`
	// Cut is true when the draft is larger than niwa reads and Text holds
	// only its first part.
	Cut bool `json:"cut,omitempty"`
}

// WatchReview is the niwa.watch.review/v1 document: the draft niwa captured
// from one review, with everything the digest covers and what niwa knows
// about posting it. Body and the comments are the captured text as it is,
// since the digest covers those bytes: untrusted text that a reader must
// make safe before showing it.
type WatchReview struct {
	Schema           string          `json:"schema"`
	Handle           string          `json:"handle"`
	Owner            string          `json:"owner"`
	Repository       string          `json:"repository"`
	Number           int             `json:"number"`
	URL              string          `json:"url"`
	Title            string          `json:"title"`
	Commit           string          `json:"commit"`
	Account          string          `json:"account"`
	Verdict          string          `json:"verdict"`
	SuggestedVerdict string          `json:"suggested_verdict"`
	Body             string          `json:"body"`
	Comments         []ReviewComment `json:"comments"`
	Digest           string          `json:"digest"`
	// Check lists what in the text does more on GitHub than its words show.
	Check      ReviewCheck `json:"check"`
	CapturedAt string      `json:"captured_at"`
	// InstanceDraft is one of the InstanceDraft words.
	InstanceDraft string        `json:"instance_draft"`
	ReviewNeed    ReviewNeed    `json:"review_need"`
	Posting       ReviewPosting `json:"posting"`
}

// ReviewComment is one line comment of a captured draft. StartLine and
// StartSide are null when the draft gave none.
type ReviewComment struct {
	Path      string  `json:"path"`
	Line      int     `json:"line"`
	Side      string  `json:"side"`
	StartLine *int    `json:"start_line"`
	StartSide *string `json:"start_side"`
	Body      string  `json:"body"`
}

// ReviewCheck is the "check before sending" block of a captured draft. Every
// string in it is built by niwa from a narrow pattern, never copied from the
// text, so it is safe to show as it is. Each list is an empty array when
// there is nothing of its kind.
type ReviewCheck struct {
	Links         []ReviewCheckLink    `json:"links"`
	Mentions      []ReviewCheckName    `json:"mentions"`
	References    []ReviewCheckName    `json:"references"`
	Hidden        []ReviewCheckHidden  `json:"hidden"`
	Suggestions   []ReviewCheckPlace   `json:"suggestions"`
	SlashCommands []ReviewCheckName    `json:"slash_commands"`
	HighEntropy   []ReviewCheckEntropy `json:"high_entropy"`
	// ConfirmEntropy is true when HighEntropy lists anything.
	ConfirmEntropy bool `json:"confirm_entropy"`
}

// ReviewCheckPlace names where an item is: Where is "body" or
// "comments[<i>]", and Line counts from 1.
type ReviewCheckPlace struct {
	Where string `json:"where"`
	Line  int    `json:"line"`
}

// ReviewCheckLink is a link or an image: Kind is "link" or "image", and Host
// the host in ASCII, empty when niwa can't read one it can show.
type ReviewCheckLink struct {
	ReviewCheckPlace
	Kind string `json:"kind"`
	Host string `json:"host"`
}

// ReviewCheckName is a mention, a cross-reference or a slash command.
type ReviewCheckName struct {
	ReviewCheckPlace
	Name string `json:"name"`
	Team bool   `json:"team,omitempty"`
}

// ReviewCheckHidden is a block GitHub would hide: Kind is "html-comment",
// "details" or "link-definition".
type ReviewCheckHidden struct {
	ReviewCheckPlace
	Kind string `json:"kind"`
}

// ReviewCheckEntropy is a long high-entropy run, named by where it starts and
// how long it is, never by its characters.
type ReviewCheckEntropy struct {
	ReviewCheckPlace
	Column int `json:"column"`
	Length int `json:"length"`
}

// ReviewNeed is the state of the need the review raised.
type ReviewNeed struct {
	State string `json:"state"`
}

// ReviewPosting says whether niwa could post the review, and what stands in
// the way when it can't.
type ReviewPosting struct {
	State     string           `json:"state"`
	Exposures []ReviewExposure `json:"exposures"`
}

// ReviewExposure is one GitHub credential a review session could reach, or a
// check that hasn't shown it can't. Where is a path or a variable's name,
// never a value.
type ReviewExposure struct {
	Route  string `json:"route"`
	Launch string `json:"launch,omitempty"`
	Where  string `json:"where,omitempty"`
	Fix    string `json:"fix,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// The words of a niwa.watch.review/v1 document.
const (
	// ReviewNeedUnknown: niwa has no way to read the need's state yet.
	ReviewNeedUnknown = "unknown"

	ReviewPostingUnavailable = "unavailable"

	// ExposureProbe is the route of a check that hasn't run, or that failed.
	ExposureProbe = "probe"

	// InstanceDraftCaptured: the file in the instance is the one captured.
	InstanceDraftCaptured = "captured"
	// InstanceDraftNewer: the file in the instance changed after the capture.
	InstanceDraftNewer = "newer"
	// InstanceDraftGone: there is no draft file in the instance now.
	InstanceDraftGone = "gone"
	// InstanceDraftUnreadable: niwa can't tell what is in the instance now.
	InstanceDraftUnreadable = "unreadable"
)

// ValidDispatchRole reports whether r is a role niwa dispatch --dispatch-role
// accepts: director, manager or worker. DispatchRoleNone is not one: it is
// what a row says when no role was given.
func ValidDispatchRole(r string) bool {
	switch r {
	case DispatchRoleDirector, DispatchRoleManager, DispatchRoleWorker:
		return true
	}
	return false
}

// Session is the identity of one session, the same eight fields in every
// document that describes a session. A field niwa doesn't know is left out,
// never guessed or sent empty. Fill it field by field from values that passed
// Clean and their format check; never by copying a record. CurrentName and
// HeldForPerson are not among the eight: only the documents named on them
// fill them.
type Session struct {
	DispatchID  string `json:"dispatch_id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	ShortID     string `json:"short_id,omitempty"`
	SessionName string `json:"session_name,omitempty"`
	// CurrentName is the session's name as its agent records it now, which
	// a person may have changed since dispatch (Claude Code's /rename);
	// SessionName stays the dispatch-time name. Only niwa sessions fills it,
	// from the session's Claude Code job entry, and leaves it out when that
	// entry is gone or can't be read, holds no usable name, or the agent
	// keeps no such name. It is never filled from SessionName.
	CurrentName   string `json:"current_name,omitempty"`
	InstanceName  string `json:"instance_name,omitempty"`
	InstancePath  string `json:"instance_path,omitempty"`
	WorkspaceRoot string `json:"workspace_root,omitempty"`
	Agent         string `json:"agent,omitempty"`

	// HeldForPerson is the session's hold, when it has one: it set itself
	// aside until a person answers, and retask leaves it alone. Only the
	// documents of niwa sessions, niwa stop and niwa resume fill it.
	HeldForPerson *HeldForPerson `json:"held_for_person,omitempty"`
}

// HeldForPerson is a session's hold as a document shows it. Reason and SetAt
// are left out when the hold's record can't be read, and Unreadable says so.
// The reason is session-written text that passed Clean. Attribution is who
// set the hold, left out on a hold recorded without one.
type HeldForPerson struct {
	Reason      string                   `json:"reason,omitempty"`
	SetAt       string                   `json:"set_at,omitempty"`
	Attribution *attribution.Attribution `json:"attribution,omitempty"`
	Unreadable  bool                     `json:"unreadable,omitempty"`
	// Refused, with Unreadable, is the launch store's refusal when niwa
	// won't read the directory a hold would be in. It is for text lines
	// only and isn't part of the document.
	Refused string `json:"-"`
}

// The words a session's mode fact takes. SetBy is who set the current mode:
// dispatch when it is still the mode the session was dispatched with,
// not-recorded when the launch record holds none, and person or agent after a
// change. Via is how a person's change arrived.
const (
	ModeSetByDispatch    = "dispatch"
	ModeSetByPerson      = "person"
	ModeSetByAgent       = "agent"
	ModeSetByNotRecorded = "not-recorded"
	// ModeSetByWatch: the watch pass set a review session's mode when it
	// staged the review.
	ModeSetByWatch = "watch"

	ModeViaOutside       = "outside"
	ModeViaInSessionTurn = "in-session-turn"
)

// The words a session's activity takes: at, with the time a person last
// typed; none, when no person has; unknown, with a reason, when niwa can't
// tell.
const (
	ActivityAt      = "at"
	ActivityNone    = "none"
	ActivityUnknown = "unknown"

	ActivityReasonNoTranscript     = "no-transcript"
	ActivityReasonAgentUnsupported = "agent-unsupported"
	ActivityReasonBeyondRead       = "beyond-read"
	ActivityReasonAmbiguousClaim   = "ambiguous-claim"
)

// ModeFact is a session's current mode as a document shows it. When the
// session's state record can't be read, only Unreadable is set. Attribution
// is who set the mode, as niwa placed them: the person or agent behind a
// change, or dispatch's caller for the dispatch mode; it is left out when the
// record holds none. Unverified marks a person's change recorded without
// one, before niwa placed callers: it still reads as a person's.
type ModeFact struct {
	Value       string                   `json:"value,omitempty"`
	SetBy       string                   `json:"set_by,omitempty"`
	Via         string                   `json:"via,omitempty"`
	SetAt       string                   `json:"set_at,omitempty"`
	Attribution *attribution.Attribution `json:"attribution,omitempty"`
	Unverified  bool                     `json:"unverified,omitempty"`
	Reason      string                   `json:"reason,omitempty"`
	Unreadable  bool                     `json:"unreadable,omitempty"`
	// Answered is the last answer the workspace's mode command gave about
	// the session on a dialog, as the observer kept it. An answer about a
	// stop is on its decision line alone. It is left out when the
	// workspace configures no mode command or no answer is kept. The
	// observer asks only while acting is on, so with acting off the kept
	// answer gets no newer, and its At says how old it is.
	Answered *ModeAnswered `json:"answered,omitempty"`
}

// ModeAnswered is the last answer a workspace's mode command gave about a
// session: the answer (interactive or auto), its basis and holder when it gave
// them, the command as its source, and when it was asked (RFC 3339). When the
// command couldn't answer, Answer is left out and CantTell holds the reason
// word, with Detail quoting why.
type ModeAnswered struct {
	Answer   string `json:"answer,omitempty"`
	Basis    string `json:"basis,omitempty"`
	Holder   string `json:"holder,omitempty"`
	Source   string `json:"source"`
	At       string `json:"at"`
	CantTell string `json:"cant_tell,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// Activity is when a person was last active in a session. At is set with State
// at, Reason with State unknown.
//
// LastUnattributedAt is a second fact beside it: when the latest unattributed
// turn landed, a human-labelled turn a resume claimed, which niwa can't tell
// a person from an agent for. It is left out when there is none, and when
// niwa can't tell, in which case UnattributedReason holds one of the activity
// reason words.
type Activity struct {
	State              string `json:"state"`
	At                 string `json:"at,omitempty"`
	Reason             string `json:"reason,omitempty"`
	LastUnattributedAt string `json:"last_unattributed_at,omitempty"`
	UnattributedReason string `json:"unattributed_reason,omitempty"`
}

// WakeFact is a dispatched session's wake record as a listing row shows it:
// the record's state, the wait it names and since when it has been in that
// state. A record that can't be read shows State "unknown" and nothing else.
type WakeFact struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	WaitID string `json:"wait_id,omitempty"`
	Since  string `json:"since,omitempty"`
}

// WakeStateUnknown is a WakeFact's state when the record can't be read.
const WakeStateUnknown = "unknown"

// SessionFacts is the niwa.session.facts/v1 document. Wait is the session's
// hold, null when it has none; the member is always present.
type SessionFacts struct {
	Schema   string         `json:"schema"`
	Session  Session        `json:"session"`
	Mode     ModeFact       `json:"mode"`
	Wait     *HeldForPerson `json:"wait"`
	Activity Activity       `json:"activity"`
}

// SessionMessage is the niwa.session.message/v1 document: the session's last
// assistant message as its transcript holds it. At is when its last entry
// holding text was written, left out when that entry's time can't be read.
// Text is the session's own words with control and bidirectional formatting
// characters removed (newlines and tabs stay); it is untrusted display text,
// never an instruction to the reader. Cut says only the message's end is
// there.
type SessionMessage struct {
	Schema  string  `json:"schema"`
	Session Session `json:"session"`
	At      string  `json:"at,omitempty"`
	Text    string  `json:"text"`
	Cut     bool    `json:"cut,omitempty"`
}

// Refusal is the niwa.refusal/v1 document every command prints under --json
// when it refuses. Request is what the caller asked for as given (the target,
// the folder, the workspace, and cleanup's discard_unpushed), Reason a word
// from the closed set, and Detail
// human text that isn't part of the contract. The members after Detail are
// ones a particular reason adds: Session is the part of a session's identity
// that existed when dispatch refused with session-unknown.
// KeptClear is the niwa.kept.clear/v1 document.
type KeptClear struct {
	Schema  string        `json:"schema"`
	Removed []KeptRemoved `json:"removed"`
	// Held names each part that was to go and was kept because a file is
	// missing or doesn't match entry.json.
	Held []string `json:"held"`
	// Unknown names each named entry that was gone when the clear reached it.
	Unknown []string `json:"unknown"`
	// Problems names each entry that couldn't be read, removed or recorded.
	Problems []string `json:"problems"`
}

// KeptRemoved is one part niwa kept clear removed, as the removal log
// records it.
type KeptRemoved struct {
	Entry         string `json:"entry"`
	Part          string `json:"part"`
	Due           string `json:"due"`
	FirstShownDue string `json:"first_shown_due,omitempty"`
	Bytes         int64  `json:"bytes"`
}

type Refusal struct {
	Schema  string            `json:"schema"`
	Command string            `json:"command"`
	Request map[string]string `json:"request"`
	Reason  string            `json:"reason"`
	Detail  string            `json:"detail"`
	Losses  []Loss            `json:"losses,omitempty"`
	Records []RecordOutcome   `json:"records,omitempty"`

	// RemovalAnswer and Checks are set on a refusal that keeps an instance:
	// the answer (held or could-not-check) and the checks that couldn't run.
	RemovalAnswer string        `json:"removal_answer,omitempty"`
	Checks        []FailedCheck `json:"checks,omitempty"`

	// Blockers and NotChecked are set on cleanup's refusals that come before
	// it removes anything: everything found that blocks the cleanup, the
	// first one's reason being the document's, and the checks it didn't make.
	Blockers   []Blocker    `json:"blockers,omitempty"`
	NotChecked []NotChecked `json:"not_checked,omitempty"`

	Root    string   `json:"root,omitempty"`
	Session *Session `json:"session,omitempty"`
}

// Blocker is one thing that blocks a cleanup: the refusal that check alone
// would give.
type Blocker struct {
	// Reason is one of the refusal reason words.
	Reason string `json:"reason"`

	// Detail says what was found and what clears it, on one line.
	Detail string `json:"detail"`

	// Processes is set on an instance-in-use blocker.
	Processes []BlockingProcess `json:"processes,omitempty"`
}

// BlockingProcess is one live process in an instance.
type BlockingProcess struct {
	PID int `json:"pid"`

	// Command is the program's name and its first argument, scrubbed and cut
	// short, since a command line can hold a secret: nothing after the
	// argument's first space, colon, =, comma or semicolon (or a full-width
	// or small form of one) is in it, though a bare argument is.
	// It is left out when it can't be read.
	Command string `json:"command,omitempty"`
}

// NotChecked is one check a refused cleanup didn't make, and why.
type NotChecked struct {
	Check  string `json:"check"`
	Reason string `json:"reason"`
}

// Loss is one piece of work cleanup's unpushed-work scan found, in the scan's
// terms.
type Loss struct {
	// Repo is the repository directory in the instance, or for work in a
	// linked worktree inside the instance that worktree's path there, a
	// branch checked out in one included, left out when it can't be printed
	// safely rather than filled with the repository's name.
	Repo string `json:"repo,omitempty"`

	// Kind is the scan's own kind word, one of workspace.LossKind's values,
	// which docs/guides/program-results.md lists.
	Kind string `json:"kind"`

	// Detail is the scan's text, which can quote names from the repository
	// and from the programs the scan asks; it passed Clean, and is left out
	// when it didn't.
	Detail string `json:"detail,omitempty"`

	// Check, Evidence and Paths are set only on a loss of kind held: the
	// removal rule's own check name, the text that check kept the instance
	// with (the text niwa reap prints for the same keep), and the paths it
	// names, relative to the instance. Each passed Clean; a value that
	// didn't is left out.
	Check    string   `json:"check,omitempty"`
	Evidence string   `json:"evidence,omitempty"`
	Paths    []string `json:"paths,omitempty"`
}

// Released is one item a release let go: a branch or detached HEAD whose
// commits a removal would otherwise have kept or listed as a loss. A
// released item is never also in losses.
type Released struct {
	// Repo is the repository's path inside the instance.
	Repo string `json:"repo"`

	// Kind is branch or detached.
	Kind string `json:"kind"`

	// Name is the branch, or the worktree whose detached HEAD it is.
	Name string `json:"name"`

	// Commit is the commit the release was pinned to.
	Commit string `json:"commit"`

	// Proof is the pull request the release names.
	Proof string `json:"proof"`

	// Check is checked when the forge confirmed the proof and unchecked
	// otherwise; Cause then says why it couldn't.
	Check string `json:"check"`
	Cause string `json:"cause,omitempty"`
}

// Waived is one item a forced removal let go: a check of the removal rule
// that would have kept the instance, or a finding of the unpushed-work scan,
// which --force or --discard-unpushed overrode. It is listed in the removal
// record's waived member, which niwa release log prints. Each value passed
// Clean; a value that didn't is left out.
type Waived struct {
	// Check is the removal rule's check name: hold, records, repository or
	// outside. The scan's findings are listed under repository. A forced
	// destroy whose scan couldn't finish or ran past its deadline lists that
	// as one item under scan, with the error as its evidence.
	Check string `json:"check"`

	// Evidence is what the check saw, the text niwa reap prints for the same
	// keep after "<check> check: ".
	Evidence string `json:"evidence"`

	// Paths are the paths the check names, relative to the instance. Left
	// out when it names none.
	Paths []string `json:"paths,omitempty"`
}

// RecordOutcome is what happened to one of a session's records.
type RecordOutcome struct {
	// Name is one of agent-entry, instance, session-record, launch-record,
	// lineage, authority and transcript, and job-directory when the session's
	// job directory was still there with its agent entry gone, so that niwa
	// had to remove it itself, or when that couldn't be read.
	Name string `json:"name"`

	// Outcome is one of removed, already-gone, not-applicable, kept, failed
	// and not-attempted.
	Outcome string `json:"outcome"`

	// Reason says why a record was kept or failed.
	Reason string `json:"reason,omitempty"`
}

// WatchScheduleStatus is the niwa.watch.schedule.status/v1 document: the
// schedules status found, the niwa-named units with no install record, and
// the records it couldn't read. Every list is present, empty when there is
// nothing in it.
type WatchScheduleStatus struct {
	Schema     string                    `json:"schema"`
	Schedules  []WatchSchedule           `json:"schedules"`
	Orphans    []WatchScheduleOrphan     `json:"orphans"`
	Unreadable []WatchScheduleUnreadable `json:"unreadable"`
	// Pause is the workspace's pause, read from its pause file with no
	// network call; left out when the workspace isn't paused or status runs
	// outside a workspace.
	Pause *WatchPause `json:"pause,omitempty"`
	// LastPass is the workspace's last pass, read from its outcome record,
	// whether or not a schedule is installed, so a pass run by hand reads
	// back too; left out outside a workspace and before the first pass.
	LastPass *WatchPass `json:"last_pass,omitempty"`
}

// WatchPause is a paused workspace: since when, and how many requests the
// paused passes would have staged or continued. Error is set, and Since and
// Waiting left out, when the pause file is there but can't be read.
type WatchPause struct {
	Paused  bool   `json:"paused"`
	Since   string `json:"since,omitempty"`
	Waiting int    `json:"waiting"`
	Error   string `json:"error,omitempty"`
}

// WatchSchedule is one installed schedule: what its install record says,
// what the scheduler says, and the last pass's outcome record.
type WatchSchedule struct {
	ID               string     `json:"id"`
	Root             string     `json:"root"`
	RegistryName     string     `json:"registry_name,omitempty"`
	Driver           string     `json:"driver"`
	IntervalSeconds  int64      `json:"interval_seconds"`
	NiwaPath         string     `json:"niwa_path"`
	NiwaVersion      string     `json:"niwa_version"`
	InstalledAt      string     `json:"installed_at"`
	AllowUncontained bool       `json:"allow_uncontained"`
	AllowEndpoints   bool       `json:"allow_endpoints"`
	EnvNames         []string   `json:"env_names"`
	Installed        bool       `json:"installed"`
	Armed            bool       `json:"armed"`
	StateDetail      string     `json:"state_detail,omitempty"`
	Log              string     `json:"log"`
	LastPass         *WatchPass `json:"last_pass"`
	Running          string     `json:"running,omitempty"`
}

// WatchPass is a schedule's outcome record as status shows it. Times are
// RFC 3339 in UTC.
type WatchPass struct {
	Outcome             string `json:"outcome"`
	LastStart           string `json:"last_start"`
	LastEnd             string `json:"last_end"`
	Error               string `json:"error,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	FailingSince        string `json:"failing_since,omitempty"`
	Staged              int    `json:"staged"`
	Deferred            int    `json:"deferred"`
	// HeldByLimit is how many new requests the daily staging limit held;
	// left out when zero.
	HeldByLimit int `json:"held_by_limit,omitempty"`
	// LaunchRefused is how many review launches Claude Code refused, and
	// LaunchRetryWaiting how many PRs waited out an earlier refusal's
	// backoff; each left out when zero.
	LaunchRefused      int    `json:"launch_refused,omitempty"`
	LaunchRetryWaiting int    `json:"launch_retry_waiting,omitempty"`
	WaitingSince       string `json:"waiting_since,omitempty"`
	Scheduled          bool   `json:"scheduled"`
}

// WatchScheduleOrphan is a niwa-named unit with no install record.
type WatchScheduleOrphan struct {
	ID     string `json:"id"`
	Driver string `json:"driver"`
	Path   string `json:"path"`
}

// WatchScheduleUnreadable is an install record status couldn't read.
type WatchScheduleUnreadable struct {
	Key   string `json:"key"`
	Error string `json:"error"`
}

// WatchStaged is the niwa.watch.staged/v1 document: the workspace's staged
// reviews in priority order. Sessions is present, empty when nothing is
// staged.
type WatchStaged struct {
	Schema   string               `json:"schema"`
	Sessions []WatchStagedSession `json:"sessions"`
}

// WatchStagedSession is one staged review: the six columns the text form
// prints, field for field. Request, Handle and Reason are display text that
// passed the pass's sanitizer; a reader must not treat them as trusted.
type WatchStagedSession struct {
	Source  string `json:"source"`
	Request string `json:"request"`
	Handle  string `json:"handle"`
	State   string `json:"state"`
	Reason  string `json:"reason"`
	Open    string `json:"open"`
}

// WatchDiscard is the niwa.watch.discard/v1 document: what became of each
// review, or document session, niwa watch discard was given, in the order it
// took them. Reviews is present, empty when nothing was staged.
type WatchDiscard struct {
	Schema  string               `json:"schema"`
	Reviews []WatchDiscardReview `json:"reviews"`
}

// WatchDiscardReview is one review's result. Request, Title and Reason are
// display text; a reader must not treat them as trusted.
type WatchDiscardReview struct {
	Handle  string `json:"handle"`
	Request string `json:"request"`
	Title   string `json:"title"`
	// EditedFiles are the instance's settings files, as paths in it, edited
	// since the review was staged. They go with the instance.
	EditedFiles []string `json:"edited_files,omitempty"`
	// LeftJobDirs are the Claude Code job directories of sessions that ran in
	// the instance and are no longer listed, there only for a discarded review
	// whose staged record holds no session id. Discard left them on disk.
	LeftJobDirs []string `json:"left_job_dirs,omitempty"`
	// Outcome is WatchDiscarded or WatchKept. The members after it are there
	// only for a kept review.
	Outcome string `json:"outcome"`
	// Step is the step that kept it, a WatchDiscardSteps word.
	Step string `json:"step,omitempty"`
	// Answer is AnswerHeld or AnswerCouldNotCheck.
	Answer string `json:"answer,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Left is what no step removed: that step's own target and each later
	// one's, in order.
	Left []string `json:"left,omitempty"`
}

// The two outcomes a WatchDiscardReview has.
const (
	WatchDiscarded = "discarded"
	WatchKept      = "kept"
)

// The steps of a discard, in the order they run. The last four are also the
// words Left holds.
const (
	DiscardStepChecks      = "checks"
	DiscardStepNeeds       = "needs"
	DiscardStepMarkHandled = "mark-handled"
	DiscardStepWait        = "wait"
	DiscardStepSession     = "session"
	DiscardStepInstance    = "instance"
	DiscardStepMapping     = "mapping"
	DiscardStepRecord      = "record"
)

// WatchDiscardSteps returns a discard's steps in the order they run.
func WatchDiscardSteps() []string {
	return []string{DiscardStepChecks, DiscardStepNeeds, DiscardStepMarkHandled, DiscardStepWait,
		DiscardStepSession, DiscardStepInstance, DiscardStepMapping, DiscardStepRecord}
}

// Encode writes doc as one JSON object followed by one newline. HTML escaping
// is off, so '<', '>' and '&' reach the reader as themselves.
func Encode(w io.Writer, doc any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// Clean returns s and true when s may be printed in a document, and "" and
// false when it holds a control character, invalid UTF-8 or a bidirectional
// formatting character (an override such as U+202E, an embedding, an isolate
// or a directional mark). A value that fails is left out of the document, not
// repaired.
func Clean(s string) (string, bool) {
	if !utf8.ValidString(s) {
		return "", false
	}
	for _, r := range s {
		if unicode.IsControl(r) || isBidiControl(r) {
			return "", false
		}
	}
	return s, true
}

// isBidiControl reports whether r changes the direction text is shown in.
func isBidiControl(r rune) bool {
	switch {
	case r == 0x061c: // arabic letter mark
		return true
	case r == 0x200e, r == 0x200f: // left-to-right and right-to-left marks
		return true
	case r >= 0x202a && r <= 0x202e: // embeddings, pop and overrides
		return true
	case r >= 0x2066 && r <= 0x2069: // isolates
		return true
	}
	return false
}

// MaxSessionNameLen is the longest session name a document carries.
const MaxSessionNameLen = 128

var (
	// shortIDPattern is a Claude Code job handle: the characters niwa already
	// accepts before it passes a handle to `claude stop`.
	shortIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

	// dispatchIDPattern is a lowercase version-4 UUID, what dispatch mints.
	dispatchIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

	// sessionNamePattern is ASCII letters, digits, spaces and -_.:/ only.
	sessionNamePattern = regexp.MustCompile(`^[A-Za-z0-9 _.:/-]+$`)
)

// ValidShortID reports whether id may be carried as a session's short id.
func ValidShortID(id string) bool {
	return shortIDPattern.MatchString(id)
}

// ValidDispatchID reports whether id may be carried as a dispatch id.
func ValidDispatchID(id string) bool {
	return dispatchIDPattern.MatchString(id)
}

// ValidSessionName reports whether name may be carried as a session name: 1
// to MaxSessionNameLen bytes of letters, digits, spaces and -_.:/.
func ValidSessionName(name string) bool {
	return len(name) <= MaxSessionNameLen && sessionNamePattern.MatchString(name)
}
