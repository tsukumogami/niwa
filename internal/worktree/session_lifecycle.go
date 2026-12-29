package worktree

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/tsukumogami/niwa/internal/scrub"
)

// sessionIDRe matches the 8-character lowercase hex session IDs used by the
// session lifecycle registry. Validated on every read to guard against path
// traversal in caller-supplied session IDs.
var sessionIDRe = regexp.MustCompile(`^[0-9a-f]{8}$`)

// sessionFileRe matches the per-session lifecycle state filenames produced by
// newSessionLifecycleID. Used by ListSessionLifecycleStates to skip
// sessions.json and any .tmp files.
var sessionFileRe = regexp.MustCompile(`^[0-9a-f]{8}\.json$`)

// ValidSessionID reports whether id matches the 8-character lowercase hex
// session ID format. Exported so callers outside the package can reject
// malformed session IDs before constructing a filesystem path from them.
func ValidSessionID(id string) bool {
	return sessionIDRe.MatchString(id)
}

// BranchByHand names the clone and the branch a kept-branch warning asks a
// person to delete by hand (SessionLifecycleState.BranchByHand).
type BranchByHand struct {
	RepoPath string
	Branch   string
}

// SessionLifecycleState is the on-disk schema for a per-session lifecycle
// state file at <instance>/.niwa/sessions/<session-id>.json.
//
// This type is distinct from SessionEntry (the coordinator process registry).
// The two types share no fields and are written by separate code paths.
// Schema version v=1.
type SessionLifecycleState struct {
	V               int    `json:"v"`
	SessionID       string `json:"session_id"`
	ParentSessionID string `json:"parent_session_id,omitempty"`
	Repo            string `json:"repo"`
	Purpose         string `json:"purpose"`
	Status          string `json:"status"`
	CreationTime    string `json:"creation_time"`
	WorktreePath    string `json:"worktree_path"`
	// BranchName is the git branch name backing this session's worktree.
	// Added in v1.1 of the schema. Pre-v1.1 state files omit this field;
	// readers must call EffectiveBranchName() (NOT read BranchName directly)
	// to get the historic `session/<sid>` default when the field is empty.
	// Recording the branch on disk is load-bearing for the bootstrap path,
	// which uses a `niwa-bootstrap/` prefix instead of `session/`.
	BranchName           string `json:"branch_name,omitempty"`
	ClaudeConversationID string `json:"claude_conversation_id,omitempty"`
	CreatorPID           int    `json:"creator_pid"`
	CreatorStartTime     int64  `json:"creator_start_time"`
	// CreatedBy is CreatedByWorktreeHook for a worktree niwa's WorktreeCreate
	// hook made, and empty for `niwa worktree create` and for records written
	// before the field existed. Automatic teardown (the SubagentStop hook and
	// the reap sweep) only ever acts on sessions that carry it.
	CreatedBy string `json:"created_by,omitempty"`
	// BaseCommit is the commit the session branch started at. Automatic
	// teardown treats a worktree whose HEAD or branch has moved off it as
	// changed, and a record without it as never safe to remove.
	BaseCommit string `json:"base_commit,omitempty"`
	// ClaudeTranscriptPath is the transcript of the Claude Code session that
	// asked the hook for this worktree. The reap sweep reads its modification
	// time to tell whether that session has ended.
	ClaudeTranscriptPath string `json:"claude_transcript_path,omitempty"`
	// ClaudeSessionID is the Claude Code session id from the hook payload,
	// recorded only when it is a well-formed session id. Empty on a record
	// written before the field existed.
	ClaudeSessionID string `json:"claude_session_id,omitempty"`
	// ClaudeJobListed records whether that session had a Claude Code job
	// entry when the hook ran. When it did, the reap sweep keeps the worktree
	// for as long as the entry is listed, however idle the transcript; when it
	// didn't, or nothing was recorded (nil), the sweep goes by the transcript.
	ClaudeJobListed *bool `json:"claude_job_listed,omitempty"`
	// IgnoredFingerprints records the git-ignored files the worktree held once
	// niwa finished setting it up (its own materialized files and any setup
	// output), each with a fingerprint of its contents. Automatic teardown
	// treats any ignored file added, deleted or changed since as a change. nil
	// means none was recorded, which never qualifies; a baseline with no files
	// is still a recorded one, hence the pointer.
	IgnoredFingerprints *IgnoredFingerprints `json:"ignored_fingerprints,omitempty"`
	// BranchWarning is set in the destroy response when an unforced destroy
	// keeps the session branch, saying why. Never written to disk; only present in the
	// CLI response for that call. The json tag is intentionally omitted
	// so serialization cannot accidentally persist this field.
	BranchWarning string `json:"-"`
	// BranchByHand is set with BranchWarning when the warning asks a person
	// to delete the branch by hand. It names the clone and the branch the
	// command would take, and the caller prints the command: both come from a
	// record, and only the caller can tell whether they show in a terminal as
	// they are, so the warning holds no command of its own. Never written to
	// disk, like BranchWarning.
	BranchByHand *BranchByHand `json:"-"`
	// BranchDeleteError is set in the destroy response when a forced git
	// branch -D fails, with git's last line. DestroySession still returns no
	// error for it; the caller decides whether to report it. Never written to
	// disk, like BranchWarning.
	BranchDeleteError string `json:"-"`

	// Attach is a computed projection of the worktree's attach.state sentinel
	// (read at projection time, NOT persisted into <sid>.json). Set by
	// `niwa session list` when it projects lifecycle state into a response;
	// nil when no live attach lock is held. omitempty produces an absent JSON
	// key (not "null") when nil, matching the "absent, not null" contract
	// documented in the PRD.
	Attach *AttachState `json:"attach,omitempty"`
}

// IgnoredFingerprints maps each git-ignored file in a worktree, relative to
// it, to a fingerprint of what it is: "sha256:<hex> <perm>" of a regular
// file's contents and permission bits, "symlink:<hex>" of a link's target, or
// "mode:<mode>" for anything else, which records only its type. See
// WorktreeUnchanged. It is its own key rather than a reuse of an earlier
// path-only list, so a record holding only that list decodes with no
// fingerprints and never qualifies.
type IgnoredFingerprints struct {
	Files map[string]string `json:"files"`
}

// WriteSessionLifecycleState atomically persists state to
// <sessionsDir>/<state.SessionID>.json. Safe to call concurrently provided no
// two callers write the same session ID simultaneously.
func WriteSessionLifecycleState(sessionsDir string, state SessionLifecycleState) error {
	if !sessionIDRe.MatchString(state.SessionID) {
		return fmt.Errorf("invalid session ID %q: must be 8 lowercase hex characters", state.SessionID)
	}
	target := filepath.Join(sessionsDir, state.SessionID+".json")
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// ReadSessionLifecycleState reads the session lifecycle state for sessionID
// from <sessionsDir>/<sessionID>.json. sessionsDir is typically
// <instanceRoot>/.niwa/sessions/ — callers construct it to match
// WriteSessionLifecycleState's first parameter.
// The sessionID is validated against ^[0-9a-f]{8}$ before any path is
// constructed, preventing path traversal from caller-supplied values.
func ReadSessionLifecycleState(sessionsDir, sessionID string) (SessionLifecycleState, error) {
	if !sessionIDRe.MatchString(sessionID) {
		return SessionLifecycleState{}, fmt.Errorf("invalid session ID %q: must be 8 lowercase hex characters", sessionID)
	}
	path := filepath.Join(sessionsDir, sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return SessionLifecycleState{}, fmt.Errorf("reading session state %s: %w", sessionID, err)
	}
	var state SessionLifecycleState
	if err := json.Unmarshal(data, &state); err != nil {
		return SessionLifecycleState{}, fmt.Errorf("parsing session state %s: %w", sessionID, err)
	}
	return state, nil
}

// ListSessionLifecycleStates reads all per-session lifecycle state files from
// sessionsDir, skipping sessions.json and any non-matching files. Corrupt
// individual files are logged and skipped without aborting the scan.
// Callers are responsible for computing liveness via IsPIDAlive.
func ListSessionLifecycleStates(sessionsDir string) ([]SessionLifecycleState, error) {
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading sessions directory: %w", err)
	}
	var states []SessionLifecycleState
	for _, entry := range entries {
		if entry.IsDir() || !sessionFileRe.MatchString(entry.Name()) {
			continue
		}
		path := filepath.Join(sessionsDir, entry.Name())
		// The error text names the instance's path and can quote the file,
		// which the instance's agent can write, so it passes
		// scrub.ScrubEvidence, and so does the name, though it matched
		// sessionFileRe above.
		data, err := os.ReadFile(path)
		if err != nil {
			log.Printf("session_lifecycle: skipping %s: read error: %s",
				scrub.ScrubEvidence(entry.Name(), 80), scrub.ScrubEvidence(err.Error(), 400))
			continue
		}
		var state SessionLifecycleState
		if err := json.Unmarshal(data, &state); err != nil {
			log.Printf("session_lifecycle: skipping %s: parse error: %s",
				scrub.ScrubEvidence(entry.Name(), 80), scrub.ScrubEvidence(err.Error(), 400))
			continue
		}
		states = append(states, state)
	}
	return states, nil
}

// newSessionLifecycleID generates a random 8-character lowercase hex session
// ID and atomically reserves its state file with O_CREATE|O_EXCL. Retries up
// to 5 times on collision (birthday probability ~1e-9 at 20 sessions).
//
// Thin wrapper over ReserveID (atomicid.go) — the generic helper holds the
// retry loop and the O_EXCL placeholder reservation. WriteSessionLifecycleState
// later overwrites the placeholder via rename.
func newSessionLifecycleID(sessionsDir string) (string, error) {
	return ReserveID(sessionsDir, generateSessionID, func(id string) string { return id + ".json" })
}

func generateSessionID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("%08x", b), nil
}

// SessionLifecycleStatus constants for SessionLifecycleState.Status.
const (
	SessionStatusActive    = "active"
	SessionStatusEnded     = "ended"
	SessionStatusAbandoned = "abandoned"
)

// CreatedByWorktreeHook is SessionLifecycleState.CreatedBy for a session made
// by `niwa worktree from-hook` on a WorktreeCreate event.
const (
	CreatedByWorktreeHook = "worktree-create-hook"
)

// NewSessionLifecycleState creates a SessionLifecycleState with V=1 and
// CreationTime set to now (UTC, RFC3339).
//
// branchName records the git branch backing the worktree. Pass an empty
// string for the historic `session/<sid>` default; pass a fully-qualified
// branch name (e.g., `niwa-bootstrap/<sid>`) when the caller uses a
// non-default prefix. EffectiveBranchName() reads this field with the
// empty-string fallback for pre-v1.1 state files on disk.
func NewSessionLifecycleState(sessionID, repo, purpose, parentSessionID, worktreePath, branchName string) SessionLifecycleState {
	pid := os.Getpid()
	startTime, _ := PIDStartTime(pid)
	return SessionLifecycleState{
		V:                1,
		SessionID:        sessionID,
		ParentSessionID:  parentSessionID,
		Repo:             repo,
		Purpose:          purpose,
		Status:           SessionStatusActive,
		CreationTime:     time.Now().UTC().Format(time.RFC3339),
		WorktreePath:     worktreePath,
		BranchName:       branchName,
		CreatorPID:       pid,
		CreatorStartTime: startTime,
	}
}

// Terminal reports whether the record says the session is ended or abandoned. Nothing
// checks the status when a record is read, and one that is no known word isn't
// terminal: its worktree is judged as an active one's before it is removed.
func (s SessionLifecycleState) Terminal() bool {
	return s.Status == SessionStatusEnded || s.Status == SessionStatusAbandoned
}

// EffectiveBranchName returns the recorded BranchName when non-empty,
// else the historic `session/<sid>` default. Provides back-compat for
// pre-v1.1 state files written before the BranchName field existed:
// destroy and warning paths that consult this method continue to
// resolve to the correct branch on legacy state without a migration.
func (s SessionLifecycleState) EffectiveBranchName() string {
	if s.BranchName != "" {
		return s.BranchName
	}
	return "session/" + s.SessionID
}
