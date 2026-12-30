package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/jobstate"
)

// ValidSessionID reports whether id is a syntactically valid Claude session
// id (a lowercase UUID, 8-4-4-4-12 hex). A session_id flows from untrusted
// hook stdin straight into a path component and command arguments, so callers
// validate before using it; anything that fails is rejected without touching
// the filesystem. The check itself is jobstate.ValidSessionID, kept in that
// leaf so the removal rule can apply it too. It is stricter than
// authority.ValidSessionID, which checks the looser shape (8 to 128 letters,
// digits, '_' or '-') niwa accepts for any agent's calling-session id in
// lineage and the authority record; the two aren't interchangeable.
func ValidSessionID(id string) bool {
	return jobstate.ValidSessionID(id)
}

// EphemeralSessionMode reports whether the workspace at workspaceRoot is
// opted in to per-session ephemeral instance provisioning. It reads the
// additive EphemeralSessionMode flag from the workspace-root state file
// (.niwa/instance.json). It is the master switch of the `niwa instance
// from-hook` SessionStart guard: when the workspace has no root state, or
// the flag is absent/false, this returns false and the hook is inert, so an
// ordinary workspace is never touched. A read or parse failure is treated as
// "not enabled" (false), never as an error: the guard must fail safe.
func EphemeralSessionMode(workspaceRoot string) bool {
	state, err := LoadState(workspaceRoot)
	if err != nil {
		return false
	}
	return state.EphemeralSessionMode
}

// SessionMapping records the binding between a Claude Code session and the
// ephemeral niwa instance provisioned for it. It is the single source of
// truth for session teardown and the orphan reaper. Persisted at the
// workspace root under .niwa/sessions/<session_id>.json.
type SessionMapping struct {
	SessionID      string    `json:"session_id"`
	InstanceName   string    `json:"instance_name"`
	InstancePath   string    `json:"instance_path"`
	TranscriptPath string    `json:"transcript_path"`
	Created        time.Time `json:"created"`
	Ephemeral      bool      `json:"ephemeral"`
	// Agent names the coding agent whose session this is. Every later question
	// about a session -- whether it still exists, how to step back into it --
	// is answered against that agent's own declaration, and a reader that had
	// to infer the agent from the shape of an id would be guessing. It is
	// omitempty, and an absent value reads as the zero Agent, which
	// internal/agent documents as Claude: a mapping written before this field
	// existed describes a Claude session, because that is the only kind niwa
	// wrote one for.
	Agent string `json:"agent,omitempty"`
	// Handle is the string the agent's own verbs accept for this session,
	// which is not always the session id: one agent's management verbs reject
	// the full UUID and take the name of the record directory instead. The
	// dispatch path learns both when it captures the session and records the
	// handle here, because a reader that has only the id cannot derive it --
	// and a resume command built from the wrong one fails at the binary.
	//
	// omitempty, and an absent value means the mapping predates this field or
	// was written by a path that never learned a handle. A reader then falls
	// back to the session id ONLY for an agent whose declaration says the id
	// is the handle, and otherwise offers nothing rather than a command that
	// would not work.
	Handle string `json:"handle,omitempty"`
	// Label is an optional human-friendly alias derived later from the
	// session topic. It is metadata only and is never used to rename the
	// on-disk instance directory. omitempty keeps it absent when unset.
	Label string `json:"label,omitempty"`
	// Origin records which write path produced this mapping. The dispatch
	// command sets it to "dispatch" and a niwa watch pass sets it to "watch"
	// for a staged review's session; hook-written and developer-written
	// mappings leave it absent, which decodes to "". Every behaviour reserved
	// for dispatched sessions is gated on the word "dispatch", so any other
	// origin reads as not dispatched. omitempty keeps legacy mappings
	// byte-identical.
	Origin string `json:"origin,omitempty"`
	// ReapKey is the reap key a niwa watch review was launched with, copied
	// from its staged record onto its "watch" mapping, so a reader that finds
	// the review's session through the mapping store hands the workspace's
	// on-reap command the key the session carries. Empty on every other
	// mapping, whose key is its dispatch id or session id. omitempty keeps
	// those byte-identical.
	ReapKey string `json:"reap_key,omitempty"`
	// KeepAlive records that the dispatch armed a keep-alive self-wake on
	// this session (the resolved opt-in AND remote control on, so the arming
	// actually happened). Like Origin it is informational only: it powers
	// `niwa list` observability and is NEVER read by the reaper -- keep-alive
	// must not defer or suppress reclamation, which keys purely on the job
	// entry. omitempty keeps non-opted and legacy mappings byte-identical.
	KeepAlive bool `json:"keep_alive,omitempty"`
	// AcceptsSessionMessages records that the dispatch launched this session
	// accepting messages from other Claude Code sessions without an approval
	// prompt: the flag or machine setting asked for it AND the agent could
	// receive it, so the setting actually went into the launch. Like KeepAlive
	// it is informational only: it powers `niwa list` and is NEVER read by the
	// reaper. omitempty keeps mappings where the behavior did not take effect,
	// and mappings written before this field existed, byte-identical; both
	// decode as false.
	AcceptsSessionMessages bool `json:"accepts_session_messages,omitempty"`
	// SessionName holds the display name the dispatch forwarded to the agent
	// ("<slug>-<token>", sharing the instance name's random token), empty when
	// none was: an unnamed dispatch, or an agent that declares no display-name
	// flag. It is display-only and never used to find or reclaim the session.
	// omitempty keeps unnamed and legacy mappings byte-identical.
	SessionName string `json:"session_name,omitempty"`
	// DispatchID is the dispatch's own identity, the value its worker carries
	// as a lineage resource attribute. ParentSessionID is the id of the
	// session that ran the dispatch, when it was run from one. Both power
	// `niwa list --json`. DispatchID is also the session's reap key: when niwa
	// removes the session it recomputes the key from the mapping, the dispatch
	// id when there is one and the session id otherwise, and hands it to the
	// workspace's on-reap command. Neither decides whether a session is
	// reclaimed. omitempty keeps mappings written before these fields existed,
	// and dispatches with no caller session, byte-identical.
	DispatchID      string `json:"dispatch_id,omitempty"`
	ParentSessionID string `json:"parent_session_id,omitempty"`
	// DispatchProfile is the dispatch profile the session was launched with,
	// "" for none. It is display-only and powers `niwa list`; the launch
	// record's copy is the one resume trusts. omitempty keeps mappings of
	// unprofiled dispatches byte-identical.
	DispatchProfile string `json:"dispatch_profile,omitempty"`
	// DispatchMode is the NIWA_DISPATCH_MODE value the session was launched
	// with, "interactive" or "auto", "" for a mapping written before dispatch
	// set it. Like DispatchProfile it is display-only and NEVER read by the
	// reaper; the launch record's copy is the one resume and retask trust.
	DispatchMode string `json:"dispatch_mode,omitempty"`
	// Purpose is what the dispatch is for, "delivery" or "evaluation", as
	// its lineage entry records it; "" when it has none, and for a mapping
	// written before dispatch set it. Display-only, never read by the reaper.
	Purpose string `json:"purpose,omitempty"`
	// DispatchRole is the role the dispatch was given with --dispatch-role,
	// "director", "manager" or "worker"; "" when it was given none, and for a
	// mapping written before dispatch recorded roles. Only dispatch and
	// resume (from the launch record) write it, so nothing the session does
	// after launch changes it. Display-only, never read by the reaper.
	DispatchRole string `json:"dispatch_role,omitempty"`
	// OnReapFailures counts the on-reap runs that failed, timed out or were
	// skipped for this session after it was removed. The mapping is kept while
	// the count is below the limit, so a later reap runs the command again;
	// at the limit niwa drops the mapping. A mapping written before this field
	// existed loads with a count of zero, and omitempty keeps it absent until
	// a run fails.
	OnReapFailures int `json:"on_reap_failures,omitempty"`
	// CallerKeySHA256 is the sha256, hex, of the caller key `niwa dispatch`
	// minted for this session and set as NIWA_CALLER_KEY in its launch
	// environment. A dispatch from inside an agent session at the workspace
	// root is identified as the session whose mapping its key matches. The
	// key itself is never written here. omitempty keeps mappings written
	// before dispatch minted keys byte-identical; such a session carries no
	// key.
	CallerKeySHA256 string `json:"caller_key_sha256,omitempty"`

	// PathUnread is why InstancePath couldn't be resolved, "" when it could
	// be or names nothing on disk. The readers below set it and it is never
	// written. A mapping with it set can't be matched to an instance, so
	// MayName says which instances it might still name.
	PathUnread string `json:"-"`

	// recordedPath is InstancePath as the record on disk spells it, set when
	// placeUnder gave it another spelling, and placedPath is that spelling.
	// WriteSessionMapping uses them to put the record's own back.
	recordedPath, placedPath string
	// pathlessFile is the name of the record's file when it gives no
	// InstancePath, for Pathless.
	pathlessFile string
}

// MayName reports whether m's path couldn't be resolved and m might still
// name the instance directory called name: its recorded path ends in that
// name, or its instance name is that name. Nothing may be read from m about
// such an instance, its session's state included; a removal keeps it.
func (m SessionMapping) MayName(name string) bool {
	if m.PathUnread == "" {
		return false
	}
	return strings.EqualFold(filepath.Base(filepath.Clean(m.InstancePath)), name) || strings.EqualFold(m.InstanceName, name)
}

// MappingOriginDispatch is the Origin `niwa dispatch` writes. A mapping with
// it is how `niwa authority check` binds a session to its dispatch's grant,
// and what keeps `niwa instance from-hook` from replacing the mapping, so the
// writer and every reader use this one spelling.
const MappingOriginDispatch = "dispatch"

// MappingOriginWatch is the Origin a niwa watch pass writes for a staged
// review's session. The mapping lets the review's session be found by its
// session id and reap key; it never marks the session dispatched, and
// `niwa instance from-hook` leaves it in place as it does a dispatch one.
const MappingOriginWatch = "watch"

// sessionsDirName is the directory under the config dir that holds the session
// mapping store. It is a named constant because two places must agree on it:
// this store, which writes it, and the snapshot writer, which has to carry it
// across the swap that replaces the config dir wholesale (preserveSessionMappings).
// A literal in both would let them drift apart silently, and the way that shows
// up is every dispatch handle in the workspace disappearing on the next refresh.
const sessionsDirName = "sessions"

// sessionsDir returns the workspace-root session mapping directory,
// .niwa/sessions, under workspaceRoot.
func sessionsDir(workspaceRoot string) string {
	return filepath.Join(workspaceRoot, StateDir, sessionsDirName)
}

// SessionsDir returns the session mapping store under workspaceRoot, for a
// reader that has to see each file itself (the session watcher's start-up
// fill-in reports a mapping that doesn't parse, where ListSessionMappings
// skips it).
func SessionsDir(workspaceRoot string) string {
	return sessionsDir(workspaceRoot)
}

// sessionMappingPath returns the on-disk path for a session mapping after
// validating the session id. An invalid id yields an error and no path, so
// no caller can construct a path from an unvalidated id.
func sessionMappingPath(workspaceRoot, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", fmt.Errorf("invalid session id %q: must be a lowercase UUID", sessionID)
	}
	return filepath.Join(sessionsDir(workspaceRoot), sessionID+".json"), nil
}

// LockSessionStore takes the lock that guards the session mapping store under
// workspaceRoot and returns its release. The store lives inside the workspace
// config dir (.niwa), which a config refresh copies into its staging directory
// and then swaps out whole, so the store is guarded by that config dir's
// snapshot lock, <root>/.niwa.lock. Holding it means no refresh is between its
// copy and its swap. workspaceRoot must exist.
//
// A process holding a snapshot lock must not call this (or any mapping writer)
// for the same root: the second acquisition would wait on the first.
func LockSessionStore(workspaceRoot string) (func(), error) {
	release, err := config.AcquireSnapshotLock(filepath.Join(workspaceRoot, StateDir))
	if err != nil {
		return nil, fmt.Errorf("locking the session mapping store: %w", err)
	}
	return release, nil
}

// restoreSessionStore puts .niwa back when a refresh stopped between its two
// renames, so that a change to the store lands in the folder that holds it. The
// caller holds the store's lock, so no refresh is running.
func restoreSessionStore(workspaceRoot string) error {
	configDir := filepath.Join(workspaceRoot, StateDir)
	restored, err := config.RestoreInterruptedSwap(configDir)
	if restored {
		config.ReportRestoredSwap(os.Stderr, configDir)
	}
	return err
}

// WriteSessionMapping persists m under the workspace root at
// .niwa/sessions/<session_id>.json. The session id is validated against the
// UUID format before any path is constructed; an invalid id is rejected
// without writing. The write is atomic (write-temp-then-rename). When
// m.Created is zero it is stamped to now (UTC).
//
// The write holds the session store lock (LockSessionStore), so it waits for
// a config refresh in progress and lands in the .niwa that refresh leaves.
// Where a .niwa without a workspace config has a .niwa.prev beside it, nothing
// is written and the error is config.ErrConfigAside's.
func WriteSessionMapping(workspaceRoot string, m SessionMapping) error {
	target, err := sessionMappingPath(workspaceRoot, m.SessionID)
	if err != nil {
		return err
	}
	if m.Created.IsZero() {
		m.Created = time.Now().UTC()
	}
	// A mapping that was read, changed and written back keeps the spelling it
	// was recorded under: an older niwa on this machine matches it as text.
	if m.recordedPath != "" && m.InstancePath == m.placedPath {
		m.InstancePath = m.recordedPath
	}

	// The lock file sits in workspaceRoot. Creating the root here keeps a
	// write to a root that doesn't exist yet working as before, when the
	// MkdirAll below created it.
	if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
		return fmt.Errorf("creating sessions directory: %w", err)
	}
	release, err := LockSessionStore(workspaceRoot)
	if err != nil {
		return err
	}
	defer release()

	if err := restoreSessionStore(workspaceRoot); err != nil {
		return fmt.Errorf("creating sessions directory: %w", err)
	}
	if err := config.ConfigAsideError(filepath.Join(workspaceRoot, StateDir)); err != nil {
		return fmt.Errorf("writing session mapping: %w", err)
	}
	if err := os.MkdirAll(sessionsDir(workspaceRoot), 0o700); err != nil {
		return fmt.Errorf("creating sessions directory: %w", err)
	}

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling session mapping: %w", err)
	}

	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("writing session mapping: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		return fmt.Errorf("finalizing session mapping: %w", err)
	}
	return nil
}

// configDirReader is how a store under .niwa reads it: config.ReadConfigDir,
// or config.ReadConfigDirLocked for a caller that holds the store's lock.
type configDirReader func(configDir string, read func(dir *os.Root) error) error

// ReadSessionMapping reads the mapping for sessionID from the workspace
// root. The session id is validated before any path is constructed. Returns
// an error when the id is invalid or the mapping does not exist.
//
// A mapping that does not exist is an error that matches fs.ErrNotExist. A
// .niwa that is missing, or that a refresh doesn't put back in time, is one
// that doesn't (config.ErrConfigDirMissing, config.ErrConfigDirBusy): whether
// there is a mapping isn't known then.
func ReadSessionMapping(workspaceRoot, sessionID string) (SessionMapping, error) {
	return readSessionMapping(config.ReadConfigDir, workspaceRoot, sessionID)
}

// ReadSessionMappingOrNone is ReadSessionMapping for a caller to whom a
// workspace without a .niwa is one without mappings: there the error matches
// fs.ErrNotExist. A .niwa a refresh doesn't put back in time stays an error
// that doesn't. A caller that acts on there being no mapping uses
// ReadSessionMapping.
func ReadSessionMappingOrNone(workspaceRoot, sessionID string) (SessionMapping, error) {
	return sessionMappingOrNone(ReadSessionMapping(workspaceRoot, sessionID))
}

// ReadSessionMappingLockedOrNone is ReadSessionMappingOrNone for a caller that
// holds the store's lock (LockSessionStore).
func ReadSessionMappingLockedOrNone(workspaceRoot, sessionID string) (SessionMapping, error) {
	return sessionMappingOrNone(readSessionMapping(config.ReadConfigDirLocked, workspaceRoot, sessionID))
}

func sessionMappingOrNone(m SessionMapping, err error) (SessionMapping, error) {
	if errors.Is(err, config.ErrConfigDirMissing) {
		return SessionMapping{}, fmt.Errorf("%w: %w", err, fs.ErrNotExist)
	}
	return m, err
}

func readSessionMapping(readDir configDirReader, workspaceRoot, sessionID string) (SessionMapping, error) {
	path, err := sessionMappingPath(workspaceRoot, sessionID)
	if err != nil {
		return SessionMapping{}, err
	}
	var data []byte
	err = readDir(filepath.Join(workspaceRoot, StateDir), func(dir *os.Root) error {
		var err error
		data, err = dir.ReadFile(sessionsDirName + "/" + filepath.Base(path))
		return config.AtPath(err, path)
	})
	if err != nil {
		return SessionMapping{}, fmt.Errorf("reading session mapping %s: %w", sessionID, err)
	}
	var m SessionMapping
	if err := json.Unmarshal(data, &m); err != nil {
		return SessionMapping{}, fmt.Errorf("parsing session mapping %s: %w", sessionID, err)
	}
	m.placeUnder(workspaceRoot)
	return m, nil
}

// placeUnder respells m's instance path under workspaceRoot (PathUnderRoot)
// and records why when it couldn't be resolved.
func (m *SessionMapping) placeUnder(workspaceRoot string) {
	p, err := PathUnderRoot(workspaceRoot, m.InstancePath)
	if p != m.InstancePath {
		m.recordedPath, m.placedPath = m.InstancePath, p
	}
	m.InstancePath = p
	if err != nil {
		m.PathUnread = err.Error()
	}
}

// PathUnderRoot returns a recorded instance path spelled as a child of
// workspaceRoot when it names one, whichever spelling it was recorded under (a
// symlink, another letter case where the file system finds either), and
// unchanged otherwise. A record keeps the spelling of the command that wrote
// it, while its readers match it against instances listed under the root as
// they were given it; unmatched, an instance reads as one no session owns. The
// two directories are compared by file identity, never by text.
//
// A path that names nothing on disk is no error: the instance is gone. Any
// other failure to resolve it is one, returned with the path unchanged, since
// the path may name an instance that is still there.
func PathUnderRoot(workspaceRoot, instancePath string) (string, error) {
	if instancePath == "" || !filepath.IsAbs(instancePath) {
		return instancePath, nil
	}
	root, clean := filepath.Clean(workspaceRoot), filepath.Clean(instancePath)
	if filepath.Dir(clean) == root {
		if linked, err := isLink(clean); err != nil {
			return instancePath, err
		} else if !linked {
			return childOnDisk(root, filepath.Base(clean)), nil
		}
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return instancePath, err
	}
	// The recorded parent first: it still names the root once the instance
	// is removed. Then the path's own target, for a record that reached the
	// instance through a link, beside the instance in the root or elsewhere.
	if info, err := os.Stat(filepath.Dir(clean)); err == nil && os.SameFile(info, rootInfo) {
		if linked, err := isLink(clean); err != nil {
			return instancePath, err
		} else if !linked {
			return childOnDisk(root, filepath.Base(clean)), nil
		}
	} else if err != nil && !os.IsNotExist(err) {
		return instancePath, err
	}
	real, err := filepath.EvalSymlinks(clean)
	if os.IsNotExist(err) {
		return instancePath, nil
	}
	if err != nil {
		return instancePath, err
	}
	if info, err := os.Stat(filepath.Dir(real)); err != nil {
		return instancePath, err
	} else if os.SameFile(info, rootInfo) {
		return childOnDisk(root, filepath.Base(real)), nil
	}
	return instancePath, nil
}

// isLink reports whether p is itself a symlink. A path that isn't there is not
// one.
func isLink(p string) (bool, error) {
	info, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode()&os.ModeSymlink != 0, nil
}

// childOnDisk is root's child name in the letter case the directory is stored
// under, and as given when there is none.
func childOnDisk(root, name string) string {
	if stored := filepath.Base(CanonicalPath(filepath.Join(root, name))); strings.EqualFold(stored, name) {
		name = stored
	}
	return filepath.Join(root, name)
}

// ListSessionMappings returns every session mapping recorded under the
// workspace root's .niwa/sessions store. It is the reaper's entry point for
// joining instances against their backing sessions: the reaper needs each
// mapping's session_id (the liveness key) and instance_path, which the
// list-instances surface alone does not carry.
//
// A missing store (the common case for non-ephemeral workspaces) yields an
// empty slice and no error. Malformed or unreadable individual entries are
// skipped rather than failing the whole scan, so a partially written store
// never blocks reaping the entries that are intact. The result is sorted by
// session id for deterministic iteration.
//
// Taking an instance because a returned mapping names it is safe. Taking one
// because no mapping does needs ReadSessionStore instead: a skipped record may
// name that instance.
//
// The error is ReadSessionStore's.
func ListSessionMappings(workspaceRoot string) ([]SessionMapping, error) {
	mappings, _, err := ReadSessionStore(workspaceRoot)
	return mappings, err
}

// ListSessionMappingsOrNone is ListSessionMappings with
// ReadSessionStoreOrNone's reading of a workspace without a .niwa.
func ListSessionMappingsOrNone(workspaceRoot string) ([]SessionMapping, error) {
	mappings, _, err := ReadSessionStoreOrNone(workspaceRoot)
	return mappings, err
}

// ListSessionMappingsLocked is ListSessionMappings for a caller that holds the
// store's lock (LockSessionStore).
func ListSessionMappingsLocked(workspaceRoot string) ([]SessionMapping, error) {
	mappings, _, err := readSessionStore(config.ReadConfigDirLocked, workspaceRoot)
	return mappings, err
}

// UnreadRecordError is why one session record couldn't be read or parsed. File
// is the record's file name, which niwa makes from the session's id.
// InstancePath and InstanceName are what the record says of its instance, each
// read by itself, and empty when it doesn't or that can't be read either. So is
// Created, when the record was written.
type UnreadRecordError struct {
	File                       string
	InstancePath, InstanceName string
	Created                    time.Time
	doing                      string
	Err                        error
}

// SessionID is the session the file is named for, or "" when it isn't named
// for one.
func (e *UnreadRecordError) SessionID() string {
	id := strings.TrimSuffix(e.File, ".json")
	if !ValidSessionID(id) {
		return ""
	}
	return id
}

// Pathless is m as a damaged record when it names no instance path, and nil
// otherwise. It is known only of a mapping ReadSessionStore gave.
func (m SessionMapping) Pathless() *UnreadRecordError {
	if m.pathlessFile == "" {
		return nil
	}
	return &UnreadRecordError{File: m.pathlessFile, InstanceName: m.InstanceName, Created: m.Created, doing: "reading", Err: errors.New("it gives no instance_path")}
}

// readInstance fills in what data, a record that doesn't parse as a whole,
// says of its instance.
func (e *UnreadRecordError) readInstance(data []byte) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return
	}
	// A field of another type leaves the string empty, which says nothing.
	_ = json.Unmarshal(fields["instance_path"], &e.InstancePath)
	_ = json.Unmarshal(fields["instance_name"], &e.InstanceName)
	_ = json.Unmarshal(fields["created"], &e.Created)
}

func (e *UnreadRecordError) Error() string {
	return fmt.Sprintf("%s session record %s: %v", e.doing, e.File, e.Err)
}

func (e *UnreadRecordError) Unwrap() error { return e.Err }

// ReadSessionStore is ListSessionMappings that also returns, in unread, why
// each record it skipped couldn't be read or parsed, each an
// *UnreadRecordError, and so is a folder named like a record. Which instance
// such a record is of is removalpass.UnreadMayName's to say. A record without an
// instance_path is among the mappings, and no better (Pathless). A record
// deleted between the listing and its read is in neither result.
//
// All records are read from one .niwa, also while a refresh replaces it. No
// store in a .niwa that is there means no records. A .niwa that is missing, or
// that a refresh doesn't put back in time, is an error
// (config.ErrConfigDirMissing, config.ErrConfigDirBusy), and so is a store or
// a record that is a link niwa doesn't follow (config.ErrLinkNotFollowed).
func ReadSessionStore(workspaceRoot string) (mappings []SessionMapping, unread []error, err error) {
	return readSessionStore(config.ReadConfigDir, workspaceRoot)
}

// ReadSessionStoreOrNone is ReadSessionStore for a caller to whom a workspace
// without a .niwa is one without records, such as a listing over every
// registered workspace. A .niwa a refresh doesn't put back in time stays an
// error. A caller that acts on there being no records uses ReadSessionStore.
func ReadSessionStoreOrNone(workspaceRoot string) (mappings []SessionMapping, unread []error, err error) {
	mappings, unread, err = ReadSessionStore(workspaceRoot)
	if errors.Is(err, config.ErrConfigDirMissing) {
		return nil, nil, nil
	}
	return mappings, unread, err
}

// StoredSession is one file of the session store: the record it holds, or in
// Unread why that couldn't be read or parsed.
type StoredSession struct {
	File    string
	Mapping SessionMapping
	Unread  *UnreadRecordError
}

// ReadStoredSessions reads the session store once and returns each file of it,
// in the order of their names, so that a caller can look a record up by session
// id, by caller key and by instance in one and the same answer. It reads as
// ReadSessionStore does, except that a record that is a link niwa doesn't
// follow is an unread one like any other, and doesn't make the store unread.
func ReadStoredSessions(workspaceRoot string) ([]StoredSession, error) {
	var stored []StoredSession
	err := config.ReadConfigDir(filepath.Join(workspaceRoot, StateDir), func(dir *os.Root) error {
		var err error
		stored, _, err = readStoredSessions(dir, workspaceRoot)
		return err
	})
	if err != nil {
		return nil, err
	}
	for i := range stored {
		if stored[i].Unread == nil {
			stored[i].Mapping.placeUnder(workspaceRoot)
		}
	}
	return stored, nil
}

func readSessionStore(readDir configDirReader, workspaceRoot string) (mappings []SessionMapping, unread []error, err error) {
	err = readDir(filepath.Join(workspaceRoot, StateDir), func(dir *os.Root) error {
		mappings, unread, err = readSessionRecords(dir, workspaceRoot)
		return err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("reading sessions directory: %w", err)
	}
	// After the read, which may hold the snapshot lock: placing a path looks
	// at the instance, and that can take long on a slow mount.
	for i := range mappings {
		mappings[i].placeUnder(workspaceRoot)
	}
	return mappings, unread, nil
}

// readSessionRecords reads every session record in the open config directory
// of workspaceRoot, with the instance paths as they are recorded. No sessions
// folder means no records.
func readSessionRecords(dir *os.Root, workspaceRoot string) (mappings []SessionMapping, unread []error, err error) {
	stored, folders, err := readStoredSessions(dir, workspaceRoot)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range append(stored, folders...) {
		switch {
		case s.Unread == nil:
			if s.Mapping.InstancePath == "" {
				s.Mapping.pathlessFile = s.File
			}
			mappings = append(mappings, s.Mapping)
		case config.StoreUnread(s.Unread.Err):
			return nil, nil, &fs.PathError{Op: "open", Path: filepath.Join(sessionsDir(workspaceRoot), s.File), Err: s.Unread.Err}
		default:
			unread = append(unread, s.Unread)
		}
	}

	sort.Slice(mappings, func(i, j int) bool {
		return mappings[i].SessionID < mappings[j].SessionID
	})
	return mappings, unread, nil
}

// readStoredSessions reads every file of the store in the open config directory
// of workspaceRoot, with the instance paths as they are recorded. No sessions
// folder means no files. folders are the folders in it that are named like a
// record, each an unread one.
func readStoredSessions(dir *os.Root, workspaceRoot string) (stored, folders []StoredSession, err error) {
	entries, err := fs.ReadDir(dir.FS(), sessionsDirName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, config.AtPath(err, sessionsDir(workspaceRoot))
	}

	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if entry.IsDir() {
			folders = append(folders, StoredSession{File: entry.Name(), Unread: &UnreadRecordError{File: entry.Name(), doing: "reading", Err: errors.New("it is a folder")}})
			continue
		}
		data, err := dir.ReadFile(sessionsDirName + "/" + entry.Name())
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		s := StoredSession{File: entry.Name()}
		if err != nil {
			// The file is named already, so the error's own path is dropped.
			err = config.AtPath(err, entry.Name())
			var pathErr *os.PathError
			if errors.As(err, &pathErr) {
				err = pathErr.Err
			}
			s.Unread = &UnreadRecordError{File: s.File, doing: "reading", Err: err}
		} else if err := json.Unmarshal(data, &s.Mapping); err != nil {
			s.Mapping, s.Unread = SessionMapping{}, &UnreadRecordError{File: s.File, doing: "parsing", Err: err}
			s.Unread.readInstance(data)
		}
		stored = append(stored, s)
	}
	return stored, folders, nil
}

// NewestMappingPerInstance groups mappings by the instance they name and keeps
// the newest of each, by Created, with ties broken by the first session id in
// order so the result does not depend on directory-read order.
//
// An instance can be named by several mappings: each dispatch into it writes
// one, and the older ones describe sessions that have since been replaced. The
// newest is the session currently backing the instance, which is the one a
// caller asking "whose instance is this?" means. Keys are cleaned instance
// paths, so two mappings that spell the same directory differently group
// together.
//
// Created comes from the mapping file and is therefore not trustworthy against
// a crafted store. This is a usability rule — it keeps a command off a
// superseded session — not a security control.
func NewestMappingPerInstance(mappings []SessionMapping) map[string]SessionMapping {
	newest := make(map[string]SessionMapping, len(mappings))
	for _, m := range mappings {
		key := filepath.Clean(m.InstancePath)
		cur, ok := newest[key]
		switch {
		case !ok:
			newest[key] = m
		case m.Created.After(cur.Created):
			newest[key] = m
		case m.Created.Equal(cur.Created) && m.SessionID < cur.SessionID:
			newest[key] = m
		}
	}
	return newest
}

// DeleteSessionMapping removes the mapping for sessionID from the workspace
// root. The session id is validated before any path is constructed.
// Removing a mapping that does not exist is not an error, so teardown and
// the reaper can both call it without racing on who deletes first.
//
// The delete holds the session store lock (LockSessionStore): without it, a
// mapping removed after a refresh copied the store would come back with the
// swap.
func DeleteSessionMapping(workspaceRoot, sessionID string) error {
	path, err := sessionMappingPath(workspaceRoot, sessionID)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(workspaceRoot); os.IsNotExist(err) {
		// No workspace, so no mapping and nothing a refresh could restore.
		return nil
	}
	release, err := LockSessionStore(workspaceRoot)
	if err != nil {
		return err
	}
	defer release()
	if err := restoreSessionStore(workspaceRoot); err != nil {
		return fmt.Errorf("deleting session mapping %s: %w", sessionID, err)
	}
	err = os.Remove(path)
	if os.IsNotExist(err) {
		// Not in this .niwa. With another one beside it, whether the mapping
		// is gone isn't known.
		err = config.ConfigAsideError(filepath.Join(workspaceRoot, StateDir))
	}
	if err != nil {
		return fmt.Errorf("deleting session mapping %s: %w", sessionID, err)
	}
	return nil
}
