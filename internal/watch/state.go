// Package watch implements niwa's `watch --once` PR-review dispatch: the
// deterministic poll/select pipeline, the hardened PR fetch, the contained
// dispatch surface, and the durable state (handled-set + staged-review
// records) the verb reads and writes. It carries no model and no resident
// process -- `watch --once` is a stateless single-shot verb.
package watch

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// handledSetRelPath is the workspace-relative location of the flat handled-set.
const handledSetRelPath = ".niwa/watch-handled"

// stagedRecordsRelDir is the workspace-relative directory holding one
// staged-review record per dispatched PR, keyed by handle.
const stagedRecordsRelDir = ".niwa/" + stagedRecordsDirName

// stagedRecordsDirName is that directory's name under .niwa.
const stagedRecordsDirName = "watch"

// TriggerSemantics declares how a source's dispatch state coalesces. The PR
// source is level-triggered: a PR has one live review that re-fires on a new
// head, coalescing intermediate pushes. A future edge-triggered source records
// SemanticsEdge so it is not forced into that PR coalescing.
type TriggerSemantics string

const (
	// SemanticsLevel is the PR source's declaration: one live review per PR,
	// re-fired on head advancement, intermediate pushes coalesced.
	SemanticsLevel TriggerSemantics = "level"
	// SemanticsEdge is reserved for a source that must react to every event
	// rather than to the latest state. No source declares it yet.
	SemanticsEdge TriggerSemantics = "edge"
)

// stateHeaderPrefix is the leading comment the handled-set carries so the
// declared trigger semantics round-trip. LoadHandledSet tolerates it (and any
// other comment line) as a non-data line.
const stateHeaderPrefix = "# niwa-watch-state v2"

// HandledKey is the SHA-aware handled-set line for a PR:
// "owner/repo#number@<sha>". An empty sha yields the bare identity
// ("owner/repo#number"), the legacy "handled at unknown SHA" shape.
func HandledKey(owner, repo string, number int, sha string) string {
	if sha == "" {
		return HandledIdentity(owner, repo, number)
	}
	return HandledIdentity(owner, repo, number) + "@" + sha
}

// HandledIdentity is the stable per-PR identity used to key the handled-set,
// independent of the last-dispatched SHA: "owner/repo#number".
func HandledIdentity(owner, repo string, number int) string {
	return fmt.Sprintf("%s/%s#%d", owner, repo, number)
}

// LoadHandledSet reads the handled-set for a workspace and returns a map from
// each PR identity ("owner/repo#number") to its last-dispatched head SHA. An
// empty SHA means "handled at unknown SHA" -- a legacy SHA-less line loaded in
// place, which the decision layer adopts to the current head without re-staging.
// A missing file is an empty set, not an error (the first run has none).
// Malformed lines are skipped, never fatal. When an identity appears more than
// once, the last occurrence wins.
func LoadHandledSet(workspaceRoot string) (map[string]string, error) {
	m, _, err := loadHandledState(workspaceRoot)
	return m, err
}

// LoadTriggerSemantics returns the trigger semantics the handled-set declares.
// A file without a declaration -- including a legacy file with no header --
// defaults to SemanticsLevel, the PR source's behavior.
func LoadTriggerSemantics(workspaceRoot string) (TriggerSemantics, error) {
	_, sem, err := loadHandledState(workspaceRoot)
	return sem, err
}

// HandledMembership projects the SHA-aware handled map onto a set-membership
// view for callers that only need "is this PR handled?" and not the SHA. It is a
// thin compatibility path over LoadHandledSet's primary SHA map.
func HandledMembership(handled map[string]string) map[string]bool {
	set := make(map[string]bool, len(handled))
	for id := range handled {
		set[id] = true
	}
	return set
}

// loadHandledState is the single-scan core behind LoadHandledSet and
// LoadTriggerSemantics: it returns the identity->last-SHA map and the declared
// trigger semantics in one pass.
func loadHandledState(workspaceRoot string) (map[string]string, TriggerSemantics, error) {
	m := map[string]string{}
	sem := SemanticsLevel
	f, err := os.Open(filepath.Join(workspaceRoot, handledSetRelPath))
	if err != nil {
		if os.IsNotExist(err) {
			return m, sem, nil
		}
		return nil, sem, fmt.Errorf("opening handled-set: %w", err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if s, ok := parseSemanticsHeader(line); ok {
				sem = s
			}
			continue // comment/header line: not data
		}
		id, sha, ok := parseHandledLine(line)
		if !ok {
			continue // malformed lines are ignored, not fatal
		}
		m[id] = sha // last occurrence per identity wins
	}
	if err := sc.Err(); err != nil {
		return nil, sem, fmt.Errorf("reading handled-set: %w", err)
	}
	return m, sem, nil
}

// AppendHandled records a PR as handled at the given head SHA. It is called
// after a successful contained dispatch, and by a failed stage whose instance
// the removal rule kept, so that head isn't staged into a second instance
// beside the kept one, or whose pull request's own files the check for stored
// logins couldn't search. Any other failed stage whose instance the rule passed
// doesn't call it, so a transient poll/dispatch failure never permanently suppresses
// a review, and a recorded head stops suppressing one once the PR's head
// moves. It is idempotent per identity: an entry
// already present has its recorded SHA moved forward to sha, and the file is
// rewritten rather than accumulating a duplicate line; re-recording the same SHA
// is a no-op. The declared trigger semantics and every other entry are preserved.
func AppendHandled(workspaceRoot, owner, repo string, number int, sha string) error {
	key := HandledKey(owner, repo, number, sha)
	if !isHandledKey(key) {
		return fmt.Errorf("refusing to append malformed handled key %q", key)
	}
	id := HandledIdentity(owner, repo, number)

	m, sem, err := loadHandledState(workspaceRoot)
	if err != nil {
		return err
	}
	if existing, ok := m[id]; ok && existing == sha {
		return nil // already recorded at this SHA
	}
	m[id] = sha
	return writeHandledState(workspaceRoot, m, sem)
}

// ForgetHandled removes a PR's entry when it is recorded at sha, so a later pass
// stages that head again. With earlier, a head handled before sha, the entry
// goes back to that one instead. An entry at any other head is another review's
// and stays; changed reports whether it was at sha. The caller holds the
// workspace's pass lock.
func ForgetHandled(workspaceRoot, owner, repo string, number int, sha, earlier string) (changed bool, err error) {
	if key := HandledKey(owner, repo, number, earlier); earlier != "" && !isHandledKey(key) {
		return false, fmt.Errorf("refusing to write malformed handled key %q", key)
	}
	m, sem, err := loadHandledState(workspaceRoot)
	if err != nil {
		return false, err
	}
	id := HandledIdentity(owner, repo, number)
	if recorded, ok := m[id]; !ok || recorded != sha {
		return false, nil
	}
	if earlier == "" {
		delete(m, id)
	} else {
		m[id] = earlier
	}
	return true, writeHandledState(workspaceRoot, m, sem)
}

// writeHandledState rewrites the handled-set atomically (temp file + rename): the
// trigger-semantics header followed by one "identity[@sha]" line per entry,
// sorted by identity for a deterministic file. A legacy unknown-SHA entry (empty
// sha) round-trips as a bare identity line, preserving its "handled at unknown
// SHA" meaning.
func writeHandledState(workspaceRoot string, m map[string]string, sem TriggerSemantics) error {
	dir := filepath.Join(workspaceRoot, ".niwa")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating .niwa dir: %w", err)
	}

	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var b strings.Builder
	fmt.Fprintf(&b, "%s semantics=%s\n", stateHeaderPrefix, sem)
	for _, id := range ids {
		if sha := m[id]; sha != "" {
			fmt.Fprintf(&b, "%s@%s\n", id, sha)
		} else {
			fmt.Fprintln(&b, id)
		}
	}

	tmp, err := os.CreateTemp(dir, "watch-handled-*.tmp")
	if err != nil {
		return fmt.Errorf("creating handled-set temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return fmt.Errorf("writing handled-set: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing handled-set temp: %w", err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return fmt.Errorf("setting handled-set mode: %w", err)
	}
	if err := os.Rename(tmpName, filepath.Join(workspaceRoot, handledSetRelPath)); err != nil {
		return fmt.Errorf("replacing handled-set: %w", err)
	}
	return nil
}

// parseHandledLine parses a handled-set data line into its PR identity and
// last-dispatched SHA. It accepts both the SHA-aware "owner/repo#number@<sha>"
// shape and the legacy SHA-less "owner/repo#number" shape (sha == ""). ok is
// false for a malformed line, which the caller skips.
func parseHandledLine(line string) (identity, sha string, ok bool) {
	if at := strings.IndexByte(line, '@'); at >= 0 {
		identity, sha = line[:at], line[at+1:]
		if !isHandledIdentity(identity) || !isHexSHA(sha) {
			return "", "", false
		}
		return identity, sha, true
	}
	if !isHandledIdentity(line) {
		return "", "", false
	}
	return line, "", true
}

// isHandledKey validates a handled-set data line -- either the SHA-aware
// "owner/repo#number@<sha>" shape or the legacy SHA-less identity. It is the
// guard AppendHandled uses to refuse writing a malformed key, and mirrors the
// tolerance parseHandledLine applies on read.
func isHandledKey(s string) bool {
	_, _, ok := parseHandledLine(s)
	return ok
}

// isHandledIdentity validates the bare "owner/repo#number" identity shape,
// preserving the shipped structural/charset checks (non-empty owner/repo, a
// numeric PR number) so a malformed or hostile line is skipped, never fatal and
// never interpolated anywhere executable.
func isHandledIdentity(s string) bool {
	slash := strings.IndexByte(s, '/')
	hash := strings.IndexByte(s, '#')
	if slash <= 0 || hash <= slash+1 {
		return false
	}
	owner := s[:slash]
	repo := s[slash+1 : hash]
	num := s[hash+1:]
	if owner == "" || repo == "" || num == "" {
		return false
	}
	for _, r := range num {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// isHexSHA reports whether s is a plausible git head SHA: 7 to 64 lowercase hex
// digits (an abbreviated SHA-1 through a full SHA-256). The charset check keeps a
// hostile SHA field from smuggling anything but hex into the permanent state.
func isHexSHA(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// parseSemanticsHeader extracts a "semantics=<value>" declaration from a comment
// line, returning the recognized TriggerSemantics. An unrecognized or absent
// value yields ok == false, so the caller keeps its default.
func parseSemanticsHeader(line string) (TriggerSemantics, bool) {
	for _, field := range strings.Fields(line) {
		v, found := strings.CutPrefix(field, "semantics=")
		if !found {
			continue
		}
		switch TriggerSemantics(v) {
		case SemanticsLevel:
			return SemanticsLevel, true
		case SemanticsEdge:
			return SemanticsEdge, true
		}
	}
	return "", false
}

// StagedRecord is discoverability metadata niwa persists at dispatch time so a
// handle can be resolved to its PR and drafted review (e.g. to find the draft a
// contained session wrote). For a pull request the handle is the review's own
// name, watch_<owner>_<repo>_<number>- and eight random hex digits, which its
// session has in the agent view too. A record from an older niwa has no digits.
// The session's short id is ShortID.
type StagedRecord struct {
	Handle    string `json:"handle"`
	Owner     string `json:"owner"`
	Repo      string `json:"repo"`
	Number    int    `json:"number"`
	URL       string `json:"url"`
	DraftPath string `json:"draft_path"`
	// InstancePath is the absolute path of the niwa instance the review session
	// was launched in. It is the liveness anchor: the re-dispatch decision maps a
	// staged record to a live/dead session by asking whether any Claude Code job
	// is rooted at this path (instanceHasLiveJob). It is niwa-generated (a
	// provisioned instance directory), never author-controlled.
	InstancePath string `json:"instance_path"`
	// DispatchedSHA is the head SHA the review was staged against. It is the base
	// for the freshness ancestry check: a still-open, still-requested PR is fresh
	// only while this SHA remains an ancestor of the PR's current head (ordinary
	// advancement); a force-push/rebase that moves the head off this SHA makes the
	// staged review stale. It is platform-vouched hex from GetPullHead, never
	// author-controlled free text.
	DispatchedSHA string `json:"dispatched_sha"`
	// DraftEpochSHA is the head the draft in the instance was asked for.
	// Staging sets it to DispatchedSHA in the same write. A continuation
	// moves DispatchedSHA and leaves this alone, so while the two differ the
	// file in the instance may hold text for the older head, and niwa won't
	// copy it out as a draft for the new one. Empty in a record written
	// before the field existed, which no draft is copied out under either.
	DraftEpochSHA string `json:"draft_epoch_sha,omitempty"`
	// SessionID is the review session's full Claude Code conversation UUID,
	// captured best-effort at stage time by the jobs-dir cwd-correlation
	// (captureSessionID). It is the id `claude --resume <SessionID>` accepts (the
	// session UUID equals the resume/conversation id and names the transcript
	// file), so it is what a Continue resumes on. Empty when capture missed: such
	// a record can never be Continued (it stays Defer). It is niwa-captured from
	// ~/.claude/jobs/*/state.json and MUST pass workspace.ValidSessionID (the
	// lowercase-UUID charset) before it becomes a CLI argument.
	SessionID string `json:"session_id,omitempty"`
	// ShortID is the review session's short id -- the jobs-dir basename shown in
	// the agent view and the handle `claude stop <ShortID>` accepts (the full
	// UUID is rejected by `claude stop`). Continuation stops the prior
	// detached-idle process by this id before resuming. Empty when capture
	// missed. It MUST pass isSafeHandle before it becomes a CLI argument.
	ShortID string `json:"short_id,omitempty"`
	// ReapKey is the NIWA_REAP_KEY value the review session was launched with,
	// minted at stage time and reused by its continuation. Each watch pass
	// copies it onto the review's watch mapping, and the discard of a review
	// whose session is gone finds the key here to hand the workspace's
	// on-reap command. Empty in a record written before the field
	// existed; the session id stands in then. It is checked against the reap
	// key pattern before any use.
	ReapKey string `json:"reap_key,omitempty"`
	// ContinuationHalted is the pending marker of a continuation: the PR head SHA
	// a wake is about to deliver the re-review prompt for. It is written under
	// the instance lock just before the wake and cleared once the wake is
	// confirmed (or refused before it ran). A record that still carries it either
	// had its prompt delivered without confirmation or started a copy, so it is
	// never continued again: watch defers it until the review session is
	// dismissed. Empty in a record written before the field existed.
	ContinuationHalted string `json:"continuation_halted,omitempty"`
	// SettingsDigest is ReviewSettingsDigest of the review instance, taken right
	// after the stage applied the review settings (and refreshed after each
	// continuation re-applies them). A continuation compares it with the
	// instance as it stands before the wake and refuses when anything Claude Code
	// loads from the instance root changed. Empty in a record written before the
	// field existed; such a record is never continued.
	SettingsDigest string `json:"settings_digest,omitempty"`
	// GuardPath is the path the guard hooks in the settings SettingsDigest
	// covers name niwa by, written whenever that digest is. An upgrade changes
	// niwa's path: watch open and watch decide accept this one while
	// .claude/settings.json is still the recorded file, and a wake replaces the
	// hooks that name it. Empty in a record written before the field existed;
	// only the running niwa's path is accepted then.
	GuardPath string `json:"guard_path,omitempty"`
	// ReadPlaces is the list of what the session may read, as its settings and
	// its launch were written from. Nil in a record written before the field
	// existed; open, decide and a wake refuse such a session.
	ReadPlaces *ReadPlaces `json:"read_places,omitempty"`
	// StagedEarlierSaid is set on a review an older niwa staged once a pass has
	// said what to do about it, so the line comes once. It changes nothing
	// else: the review stays staged and listed until it is discarded.
	StagedEarlierSaid bool `json:"staged_earlier_said,omitempty"`
	// LaunchOptionsDigest is LaunchOptionsDigest of the options Claude Code
	// saved for the review's session, read right after the stage captured its
	// ids. A follow-up through niwa retask refuses when the options saved at
	// the time digest to anything else. Empty in a record written before the
	// field existed, or when the stage couldn't read the saved options; the
	// next pass that finds the saved options passing CheckReviewSavedOptions
	// records it, and until then a follow-up refuses the review.
	LaunchOptionsDigest string `json:"launch_options_digest,omitempty"`
	// Kind is what the record stages: empty for a review (every record written
	// before the field existed is one) and RecordKindDocument for a watched
	// document's session. A document record carries Owner and Repo, no Number,
	// and the fields below.
	Kind string `json:"kind,omitempty"`
	// Path, Commit and Topic identify a document record's document: its path
	// in the repository, the commit at which it was seen Accepted, and the
	// topic its file name gives. They are the identifiers its prompt carries.
	Path   string `json:"path,omitempty"`
	Commit string `json:"commit,omitempty"`
	Topic  string `json:"topic,omitempty"`
	// KotoRoot is a document record's koto store directory,
	// ~/.niwa/w-<key>/watch-koto/<handle>/, holding the live/ store the
	// session writes (its KOTO_HOME) and, once decided, decided/. StagedSession
	// is the koto session name the session's workflow addresses its acceptance
	// question to, the value of its NIWA_STAGED_SESSION. Both are empty on a
	// review record.
	KotoRoot      string `json:"koto_root,omitempty"`
	StagedSession string `json:"staged_session,omitempty"`
	// Launched is set on a document record once its session's launch
	// returned. The record is written before the launch with it unset, so a
	// pass that finds a record without it knows a staging was cut short and
	// settles it (the document source does; prune leaves such a record alone).
	Launched bool `json:"launched,omitempty"`
	// Decided is set on a document record by niwa watch decide once the
	// decision and the answer are recorded in the store's decided/, before
	// the sessions are pinned and live/ is sealed. It is the record decide
	// prints. Empty until then. Once it is set, prune removes live/ and keeps
	// decided/; a discarded draft's record and instance go, and an accepted
	// draft's are kept until the developer removes the instance.
	Decided *DocumentDecision `json:"decided,omitempty"`
	// EligibleCoordinator is set on a document record at staging when
	// exactly one dispatched session's clone holds the merged pull request's
	// head (see FindEligibleCoordinator). Empty when none was found; then
	// only the developer may decide.
	EligibleCoordinator *EligibleCoordinator `json:"eligible_coordinator,omitempty"`
	// Source names the source the record came from, a key into the source
	// registry (see LookupSource). Empty in a record written before the field
	// existed, which reads as SourceGitHub, unless Kind marks a document
	// record, which always reads as SourceDocuments (see SourceOf).
	Source string `json:"source,omitempty"`
	// CreatedAt is when the request was opened, as the platform reported it
	// (RFC 3339): the age the staged list orders by. It is the request's age,
	// not when niwa staged it, so a PR noticed late still ranks by how long it
	// has waited. The pass refreshes it from each poll. Empty in a record
	// written before the field existed; such a record ranks last in its group.
	CreatedAt string `json:"created_at,omitempty"`
	// Draft is the pull request's draft flag from the last poll that returned
	// it. It is not DraftPath, which is the review's own draft file. A draft
	// lists after every ready request.
	Draft bool `json:"draft,omitempty"`
	// State is what the pass's prune last found for the record: StateFresh,
	// StateStale or StateHalted. The staged list makes no network call, so it
	// reports this instead of checking. Read it through RecordState.
	State string `json:"state,omitempty"`

	// The review facts below are written by the watch pass alone, the one
	// writer of a review's facts, and read by niwa sessions, which makes no
	// network call and no koto call. Each is empty in a record written before
	// it existed; the Record* readers give the value such a record reads as.

	// SessionRole is the role niwa sessions lists the review under:
	// SessionRolePRReviewer, written at staging. Read it through
	// RecordSessionRole.
	SessionRole string `json:"session_role,omitempty"`
	// Title is the pull request's title as CleanTitle left it, taken from the
	// fetch staging and each continuation already make. It is text the PR's
	// author wrote: it is never put into a prompt, a settings file or a
	// command line. Empty in an older record until a pass continues it.
	Title string `json:"title,omitempty"`
	// DraftedCommit is the head the session's last finished turn reviewed.
	// Staging sets it to the head the first turn starts on. A continuation
	// that delivers moves DispatchedSHA and leaves this alone; the pass moves
	// it to DispatchedSHA once it finds that turn finished: the session idle
	// and a draft the resumed turn wrote (DeliveredDraftDigest). Read it
	// through RecordDraftedCommit.
	DraftedCommit string `json:"drafted_commit,omitempty"`
	// HeadCommit is the pull request's head the pass's last freshness check
	// saw. Staging sets it to the staged head. Read it through
	// RecordHeadCommit.
	HeadCommit string `json:"head_commit,omitempty"`
	// DeliveredAt is when a continuation last delivered its re-review prompt
	// (RFC 3339 with nanoseconds, UTC). A draft written after it is the
	// resumed turn's. Empty until a continuation delivers.
	DeliveredAt string `json:"delivered_at,omitempty"`
	// DeliveredDraftDigest is the SHA-256 (hex) of the draft file's bytes when
	// a continuation delivered, or "" when there was no draft then. A draft
	// whose bytes hash to something else was written by the resumed turn.
	DeliveredDraftDigest string `json:"delivered_draft_digest,omitempty"`
	// Mode and ModeSetBy are the session's mode and who set it: ModeAuto and
	// ModeSetByWatch, written at staging. Read them through RecordMode and
	// RecordModeSetBy.
	Mode      string `json:"mode,omitempty"`
	ModeSetBy string `json:"mode_set_by,omitempty"`
	// Need and NeedReason are what the pass last found the review needs from
	// a person: NeedNone while its draft isn't finished, and NeedUnavailable
	// with a reason when niwa can't raise a need for it. Empty until a pass
	// writes them, which reads as NeedNone.
	Need       string `json:"need,omitempty"`
	NeedReason string `json:"need_reason,omitempty"`

	// The koto side of a review's needs, written by the watch pass alone (see
	// review_need_state.go and ValidateReviewNeedFields). Each is empty in a
	// record no pass has raised a need for.
	KotoSession  string             `json:"koto_session,omitempty"`
	Needs        []ReviewNeedRecord `json:"needs,omitempty"`
	WaitNames    []string           `json:"wait_names,omitempty"`
	WaitID       string             `json:"wait_id,omitempty"`
	PendingRaise *PendingRaise      `json:"pending_raise,omitempty"`
	LastAttempt  *NeedAttempt       `json:"last_attempt,omitempty"`
	NeedNote     *NeedNote          `json:"need_note,omitempty"`
	// AnswerNote is written by the wake when a person's answer to a need
	// isn't one niwa passes to the review (AnswerCauseOwnWords or
	// AnswerCauseMismatch); a delivered follow-up removes it.
	AnswerNote *NeedNote `json:"answer_note,omitempty"`
}

// The words of a review's facts.
const (
	// SessionRolePRReviewer is the session role of a staged review.
	SessionRolePRReviewer = "pr-reviewer"
	// ModeAuto is the mode a review session runs in.
	ModeAuto = "auto"
	// ModeSetByWatch says the watch pass set a review's mode.
	ModeSetByWatch = "watch"
	// ModeSetByNotRecorded is what an older record's mode setter reads as.
	ModeSetByNotRecorded = "not-recorded"
	// NeedNone: the review needs nothing from a person, or its draft isn't
	// finished yet.
	NeedNone = "none"
	// NeedUnavailable: niwa can't raise a need for the review; NeedReason says
	// why.
	NeedUnavailable = "unavailable"
	// NeedReasonKotoVersion: the installed koto is missing or older than
	// KotoReviewNeedMinVersion, so niwa makes no koto call for the review.
	NeedReasonKotoVersion = "koto-version"
	// NeedReasonNoSessionID: the review's session id wasn't captured, so
	// there is no session to raise a need for.
	NeedReasonNoSessionID = "no-session-id"
)

// RecordSessionRole is rec's session role, the word niwa sessions lists the
// review under. A review record written before the field existed reads
// SessionRolePRReviewer: every review is one. So does a record holding a word
// this niwa doesn't know, since the record is a file on disk and its row must
// still carry one of the documented roles.
func RecordSessionRole(rec StagedRecord) string {
	switch rec.SessionRole {
	case SessionRolePRReviewer:
		return rec.SessionRole
	default:
		return SessionRolePRReviewer
	}
}

// RecordDraftedCommit is the head rec's last finished turn reviewed. A record
// written before the field existed reads its DispatchedSHA.
func RecordDraftedCommit(rec StagedRecord) string {
	if rec.DraftedCommit != "" {
		return rec.DraftedCommit
	}
	return rec.DispatchedSHA
}

// RecordHeadCommit is the head the pass last saw for rec. A record no pass
// has written it on reads its DispatchedSHA.
func RecordHeadCommit(rec StagedRecord) string {
	if rec.HeadCommit != "" {
		return rec.HeadCommit
	}
	return rec.DispatchedSHA
}

// RecordMode is rec's mode. Watch launches every review in ModeAuto and
// nothing changes it, so that is the only word a review's mode reads: an
// older record with none, and a record edited to hold any other value, read
// ModeAuto too.
func RecordMode(rec StagedRecord) string {
	return ModeAuto
}

// RecordModeSetBy is who set rec's mode: ModeSetByWatch when the record says
// so, ModeSetByNotRecorded for an older record and for any other value.
func RecordModeSetBy(rec StagedRecord) string {
	if rec.ModeSetBy == ModeSetByWatch {
		return ModeSetByWatch
	}
	return ModeSetByNotRecorded
}

// ValidGitHubOwner reports whether s has the shape of a GitHub user or
// organization name: 1 to 39 letters, digits and hyphens.
func ValidGitHubOwner(s string) bool {
	if s == "" || len(s) > 39 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
		default:
			return false
		}
	}
	return true
}

// ValidGitHubRepo reports whether s has the shape of a GitHub repository
// name: 1 to 100 letters, digits, hyphens, underscores and dots, and not "."
// or "..".
func ValidGitHubRepo(s string) bool {
	if s == "" || len(s) > 100 || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// RecordNeed is rec's need; a record no pass has written one on reads
// NeedNone, with no reason.
func RecordNeed(rec StagedRecord) (need, reason string) {
	if rec.Need == "" {
		return NeedNone, ""
	}
	return rec.Need, rec.NeedReason
}

// ReviewRowState is the state niwa sessions lists for a review: StateHalted
// when its continuation is halted, StateStale when the head the pass last saw
// differs from the head its last finished turn reviewed, StateFresh
// otherwise. RecordState, the staged list's word, is a different reading and
// is unchanged.
func ReviewRowState(rec StagedRecord) string {
	switch {
	case rec.ContinuationHalted != "":
		return StateHalted
	case RecordHeadCommit(rec) != RecordDraftedCommit(rec):
		return StateStale
	}
	return StateFresh
}

// The review states the prune records on a staged record.
const (
	// StateFresh: the freshness check passed (or a new review was just staged).
	StateFresh = "fresh"
	// StateStale: the freshness check failed and the record is kept because its
	// session is still live.
	StateStale = "stale"
	// StateHalted: the record's continuation is halted.
	StateHalted = "halted"
)

// RecordState is the state a staged list shows for rec. The on-disk halted
// marker wins over the recorded state, so a continuation that halted after
// this pass's prune shows as halted at once rather than a pass later. A record
// written before State existed, or holding a word this version doesn't know,
// reads as fresh until the next pass writes it.
func RecordState(rec StagedRecord) string {
	if rec.ContinuationHalted != "" {
		return StateHalted
	}
	switch rec.State {
	case StateFresh, StateStale, StateHalted:
		return rec.State
	}
	return StateFresh
}

// The outcomes niwa watch decide records, in niwa's own words. koto's accept
// kind takes only accepted and rejected, so a discard is recorded in koto as
// rejected (DocumentDecision.KotoOutcome) while niwa says discarded.
const (
	DecisionAccepted  = "accepted"
	DecisionDiscarded = "discarded"
)

// DocumentDecision is what niwa watch decide recorded for a staged document:
// the document's identity from niwa's own record, the outcome and who decided
// it, and the koto ids of the decision and of the answer that ended the
// staged workflow. decide --json prints it.
type DocumentDecision struct {
	Handle     string `json:"handle"`
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Commit     string `json:"commit"`
	// Outcome is DecisionAccepted or DecisionDiscarded; KotoOutcome is the
	// outcome koto recorded, accepted or rejected.
	Outcome     string `json:"outcome"`
	KotoOutcome string `json:"koto_outcome"`
	// Decider is koto's --by value, Authority the authority the decider
	// holds and Surface where it decided from.
	Decider   string `json:"decider"`
	Authority string `json:"authority"`
	Surface   string `json:"surface"`
	// DecidedAt is the time decide took from the clock, RFC 3339 in UTC to
	// the millisecond.
	DecidedAt string `json:"decided_at"`
	// KotoSession is the staged session name the decision and the answer are
	// recorded under; Raiser is the session that asked the question.
	KotoSession      string `json:"koto_session"`
	Raiser           string `json:"raiser,omitempty"`
	QuestionIdentity string `json:"question_identity,omitempty"`
	DecisionID       string `json:"decision_id"`
	AnswerID         string `json:"answer_id,omitempty"`
	// ExportPath is where an accepted draft's docs/ tree was copied; empty
	// for a discard. DecidedDir is the store copy the decision lives in.
	ExportPath string `json:"export_path,omitempty"`
	DecidedDir string `json:"decided_dir"`
}

// RecordKindDocument is StagedRecord.Kind for a watched document's session.
const RecordKindDocument = "document"

// IsDocument reports whether the record stages a watched document rather
// than a review.
func (r StagedRecord) IsDocument() bool { return r.Kind == RecordKindDocument }

// SaveStagedRecord writes a staged-review record keyed by handle. The write is
// atomic (a temp file in the same directory, then a rename): a torn record
// would load as "no record", the PR would read as having no live review, and
// watch would stage a second review beside the one still running.
func SaveStagedRecord(workspaceRoot string, rec StagedRecord) error {
	if !isSafeHandle(rec.Handle) {
		return fmt.Errorf("refusing to save record with unsafe handle %q", rec.Handle)
	}
	if rec.Handle+".json" == documentsStateName {
		return fmt.Errorf("refusing to save record with handle %q: the name is the document source's state file", rec.Handle)
	}
	dir := filepath.Join(workspaceRoot, stagedRecordsRelDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating staged-records dir: %w", err)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding staged record: %w", err)
	}
	// The temp name has no .json suffix, so ListStagedHandles never reports a
	// half-written file as a handle.
	tmp, err := os.CreateTemp(dir, ".rec-*")
	if err != nil {
		return fmt.Errorf("writing staged record: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing staged record: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing staged record: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing staged record: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing staged record: %w", err)
	}
	if err := os.Rename(tmpName, filepath.Join(dir, rec.Handle+".json")); err != nil {
		return fmt.Errorf("writing staged record: %w", err)
	}
	committed = true
	return nil
}

// LoadStagedRecord resolves a handle to its staged-review record. The handle is
// validated against a safe charset before it becomes a path component, closing
// a traversal surface.
//
// A record that isn't there is an error that matches fs.ErrNotExist. A .niwa
// that is missing, or that a refresh doesn't put back in time, is one that
// doesn't (config.ErrConfigDirMissing, config.ErrConfigDirBusy).
func LoadStagedRecord(workspaceRoot, handle string) (StagedRecord, error) {
	var rec StagedRecord
	if !isSafeHandle(handle) {
		return rec, fmt.Errorf("unsafe handle %q", handle)
	}
	var data []byte
	err := config.ReadConfigDir(filepath.Join(workspaceRoot, workspace.StateDir), func(dir *os.Root) error {
		var err error
		data, err = dir.ReadFile(stagedRecordsDirName + "/" + handle + ".json")
		return config.AtPath(err, filepath.Join(workspaceRoot, stagedRecordsRelDir, handle+".json"))
	})
	if err != nil {
		return rec, fmt.Errorf("reading staged record for %q: %w", handle, err)
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, fmt.Errorf("decoding staged record for %q: %w", handle, err)
	}
	return rec, nil
}

// DeleteStagedRecord removes the staged-review record for a handle. It is the
// record-layer counterpart to the instance reaper: the watcher-pass GC calls it
// to prune a dead or stale record so the record store stops growing unbounded.
// The handle is validated against the safe charset before it becomes a path
// component (the traversal guard LoadStagedRecord applies). Removing a record
// that is already gone is not an error -- the prune is idempotent across passes.
func DeleteStagedRecord(workspaceRoot, handle string) error {
	if !isSafeHandle(handle) {
		return fmt.Errorf("refusing to delete record with unsafe handle %q", handle)
	}
	err := os.Remove(filepath.Join(workspaceRoot, stagedRecordsRelDir, handle+".json"))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("deleting staged record for %q: %w", handle, err)
	}
	return nil
}

// ListStagedHandles returns the handles of all staged records, sorted. No
// record store in a .niwa that is there means none. A .niwa that is missing, or
// that a refresh doesn't put back in time, is an error
// (config.ErrConfigDirMissing, config.ErrConfigDirBusy).
func ListStagedHandles(workspaceRoot string) ([]string, error) {
	var entries []fs.DirEntry
	err := config.ReadConfigDir(filepath.Join(workspaceRoot, workspace.StateDir), func(dir *os.Root) error {
		var err error
		entries, err = fs.ReadDir(dir.FS(), stagedRecordsDirName)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return config.AtPath(err, filepath.Join(workspaceRoot, stagedRecordsRelDir))
	})
	if err != nil {
		return nil, err
	}
	var handles []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == documentsStateName {
			continue // the document source's state, not a staged record
		}
		if strings.HasSuffix(name, ".json") {
			handles = append(handles, strings.TrimSuffix(name, ".json"))
		}
	}
	sort.Strings(handles)
	return handles, nil
}

// ListStagedHandlesOrNone is ListStagedHandles for a caller to whom a workspace
// without a .niwa is one without staged records, such as a look through every
// registered workspace. A .niwa a refresh doesn't put back in time stays an
// error. A caller that acts on there being no records uses ListStagedHandles.
func ListStagedHandlesOrNone(workspaceRoot string) ([]string, error) {
	handles, err := ListStagedHandles(workspaceRoot)
	if errors.Is(err, config.ErrConfigDirMissing) {
		return nil, nil
	}
	return handles, err
}

// IsSafeHandle reports whether h passes the conservative handle charset the
// staged-record store enforces. It is the exported form callers use to validate
// a captured short id (isSafeHandle precedent) before it becomes a CLI argument
// -- e.g. `claude stop <ShortID>` in the continuation path.
func IsSafeHandle(h string) bool { return isSafeHandle(h) }

// isSafeHandle allows only a conservative charset for a value that becomes a
// filename: lowercase/uppercase alphanumerics, dash, and underscore.
func isSafeHandle(h string) bool {
	if h == "" || len(h) > 128 {
		return false
	}
	for _, r := range h {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}
